package child

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	SpawnToolName   = "spawn_child"
	WaitToolName    = "wait_children"
	MessageToolName = "message_child"

	spawnToolVersion = "v1"

	maxIdempotencyKeyRunes = 128
	maxAgentIDRunes        = 64
	defaultChildTokens     = 64000
	maxChildTokens         = 500000
	defaultChildTools      = 20
	maxChildTools          = 100
	maxWaitChildIDs        = 8
)

const spawnToolSchema = `{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/spawn_child/v1","type":"object","properties":{"idempotency_key":{"type":"string","minLength":1,"maxLength":128},"task":{"type":"string","minLength":1,"maxLength":16000},"agent_id":{"type":"string","minLength":1,"maxLength":64},"tools":{"type":"array","items":{"type":"string","minLength":1},"maxItems":64},"references":{"type":"array","items":{"type":"object","properties":{"kind":{"type":"string","minLength":1},"id":{"type":"string","minLength":1,"maxLength":512}},"required":["kind","id"],"additionalProperties":false},"maxItems":32},"budget_tokens":{"type":"integer","minimum":0,"maximum":500000},"budget_cost":{"type":"integer","minimum":0},"budget_tools":{"type":"integer","minimum":0,"maximum":100},"timeout_seconds":{"type":"integer","minimum":0,"maximum":86400},"background":{"type":"boolean"},"workspace_mode":{"type":"string","enum":["shared","worktree"]},"repo_path":{"type":"string","minLength":1,"maxLength":512},"base_ref":{"type":"string","minLength":1,"maxLength":256}},"required":["idempotency_key","task"],"additionalProperties":false}`

const waitToolSchema = `{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/wait_children/v1","type":"object","properties":{"child_ids":{"type":"array","items":{"type":"string","minLength":1},"minItems":1,"maxItems":8,"uniqueItems":true},"timeout_seconds":{"type":"integer","minimum":1,"maximum":86400}},"required":["child_ids"],"additionalProperties":false}`

const messageToolSchema = `{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/message_child/v1","type":"object","properties":{"child_id":{"type":"string","minLength":1},"idempotency_key":{"type":"string","minLength":1,"maxLength":128},"message":{"type":"string","minLength":1,"maxLength":16000},"interrupt":{"type":"boolean"},"background":{"type":"boolean"},"timeout_seconds":{"type":"integer","minimum":0,"maximum":86400},"additional_tokens":{"type":"integer","minimum":0,"maximum":500000},"additional_cost":{"type":"integer","minimum":0}},"required":["child_id","idempotency_key","message"],"additionalProperties":false}`

type MessageArgs struct {
	ChildID          string `json:"child_id"`
	IdempotencyKey   string `json:"idempotency_key"`
	Message          string `json:"message"`
	Interrupt        bool   `json:"interrupt,omitempty"`
	Background       bool   `json:"background,omitempty"`
	TimeoutSeconds   int64  `json:"timeout_seconds,omitempty"`
	AdditionalTokens int64  `json:"additional_tokens,omitempty"`
	AdditionalCost   int64  `json:"additional_cost,omitempty"`
}

type SpawnArgs struct {
	Task           string      `json:"task"`
	AgentID        string      `json:"agent_id,omitempty"`
	Tools          []string    `json:"tools,omitempty"`
	BudgetTokens   int64       `json:"budget_tokens,omitempty"`
	BudgetCost     int64       `json:"budget_cost,omitempty"`
	BudgetTools    int         `json:"budget_tools,omitempty"`
	TimeoutSeconds int64       `json:"timeout_seconds,omitempty"`
	IdempotencyKey string      `json:"idempotency_key"`
	Background     bool        `json:"background,omitempty"`
	WorkspaceMode  string      `json:"workspace_mode,omitempty"`
	RepoPath       string      `json:"repo_path,omitempty"`
	BaseRef        string      `json:"base_ref,omitempty"`
	References     []Reference `json:"references,omitempty"`
}

type WaitArgs struct {
	ChildIDs       []string `json:"child_ids"`
	TimeoutSeconds *int64   `json:"timeout_seconds,omitempty"`
}

func SpawnToolDefinition() (name, version string, schema []byte) {
	return SpawnToolName, spawnToolVersion, []byte(spawnToolSchema)
}

func ParseSpawnArgs(raw []byte) (SpawnArgs, error) {
	if len(raw) == 0 {
		return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child arguments are empty")
	}
	if len(raw) > 1<<20 {
		return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child arguments exceed the bound")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var args SpawnArgs
	if err := decoder.Decode(&args); err != nil {
		return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child arguments are not valid: %v", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child arguments contain trailing data")
	}
	if strings.TrimSpace(args.Task) == "" {
		return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child task must not be empty")
	}
	if utf8.RuneCountInString(args.Task) > maxTaskChars {
		return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child task length is out of range")
	}
	if strings.TrimSpace(args.IdempotencyKey) == "" {
		return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child idempotency key must not be empty")
	}
	if utf8.RuneCountInString(args.IdempotencyKey) > maxIdempotencyKeyRunes {
		return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child idempotency key length is out of range")
	}
	if args.AgentID != "" {
		if strings.TrimSpace(args.AgentID) == "" || utf8.RuneCountInString(args.AgentID) > maxAgentIDRunes {
			return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child agent_id is out of range")
		}
	}
	if len(args.Tools) > maxGrants {
		return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child tools exceed the maximum")
	}
	for _, toolName := range args.Tools {
		if strings.TrimSpace(toolName) == "" {
			return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child tool must not be empty")
		}
		if isForbiddenChildCapability(toolName) {
			return SpawnArgs{}, Errorf(ErrorCodeChildSpawnDenied, "child catalogs cannot carry orchestration or operation tools")
		}
	}
	if len(args.References) > maxReferences {
		return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child references exceed the maximum")
	}
	for _, ref := range args.References {
		if strings.TrimSpace(ref.Kind) == "" || strings.TrimSpace(ref.ID) == "" {
			return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child reference must carry kind and id")
		}
		if utf8.RuneCountInString(ref.ID) > maxReferenceChars {
			return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child reference id length is out of range")
		}
	}
	if args.BudgetTokens < 0 || args.BudgetTokens > maxChildTokens || args.BudgetCost < 0 || args.BudgetTools < 0 || args.BudgetTools > maxChildTools {
		return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child budget is out of range")
	}
	if args.TimeoutSeconds < 0 || args.TimeoutSeconds > 86400 {
		return SpawnArgs{}, Errorf(ErrorCodeChildInvalid, "spawn_child timeout is out of range")
	}
	if err := ValidateWorkspaceModeArgs(args.WorkspaceMode, args.RepoPath, args.BaseRef); err != nil {
		return SpawnArgs{}, err
	}
	return args, nil
}

func ParseWaitArgs(raw []byte) (WaitArgs, error) {
	if len(raw) == 0 {
		return WaitArgs{}, Errorf(ErrorCodeChildInvalid, "wait_children arguments are empty")
	}
	if len(raw) > 1<<20 {
		return WaitArgs{}, Errorf(ErrorCodeChildInvalid, "wait_children arguments exceed the bound")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var args WaitArgs
	if err := decoder.Decode(&args); err != nil {
		return WaitArgs{}, Errorf(ErrorCodeChildInvalid, "wait_children arguments are not valid: %v", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return WaitArgs{}, Errorf(ErrorCodeChildInvalid, "wait_children arguments contain trailing data")
	}
	if len(args.ChildIDs) == 0 || len(args.ChildIDs) > maxWaitChildIDs {
		return WaitArgs{}, Errorf(ErrorCodeChildInvalid, "wait_children requires between 1 and %d child_ids", maxWaitChildIDs)
	}
	seen := make(map[string]struct{}, len(args.ChildIDs))
	for _, id := range args.ChildIDs {
		if strings.TrimSpace(id) == "" {
			return WaitArgs{}, Errorf(ErrorCodeChildInvalid, "wait_children child_id must not be empty")
		}
		if _, dup := seen[id]; dup {
			return WaitArgs{}, Errorf(ErrorCodeChildInvalid, "wait_children child_ids must be unique")
		}
		seen[id] = struct{}{}
	}
	if args.TimeoutSeconds != nil && (*args.TimeoutSeconds < 1 || *args.TimeoutSeconds > 86400) {
		return WaitArgs{}, Errorf(ErrorCodeChildInvalid, "wait_children timeout is out of range")
	}
	return args, nil
}

func ParseMessageArgs(raw []byte) (MessageArgs, error) {
	if len(raw) == 0 {
		return MessageArgs{}, Errorf(ErrorCodeChildInvalid, "message_child arguments are empty")
	}
	if len(raw) > 1<<20 {
		return MessageArgs{}, Errorf(ErrorCodeChildInvalid, "message_child arguments exceed the bound")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var args MessageArgs
	if err := decoder.Decode(&args); err != nil {
		return MessageArgs{}, Errorf(ErrorCodeChildInvalid, "message_child arguments are not valid: %v", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return MessageArgs{}, Errorf(ErrorCodeChildInvalid, "message_child arguments contain trailing data")
	}
	if strings.TrimSpace(args.ChildID) == "" {
		return MessageArgs{}, Errorf(ErrorCodeChildInvalid, "message_child child_id must not be empty")
	}
	if strings.TrimSpace(args.IdempotencyKey) == "" || utf8.RuneCountInString(args.IdempotencyKey) > maxIdempotencyKeyRunes {
		return MessageArgs{}, Errorf(ErrorCodeChildInvalid, "message_child idempotency_key is out of range")
	}
	if strings.TrimSpace(args.Message) == "" || utf8.RuneCountInString(args.Message) > maxTaskChars {
		return MessageArgs{}, Errorf(ErrorCodeChildInvalid, "message_child message length is out of range")
	}
	if args.AdditionalTokens < 0 || args.AdditionalTokens > maxChildTokens || args.AdditionalCost < 0 {
		return MessageArgs{}, Errorf(ErrorCodeChildInvalid, "message_child additional budget is out of range")
	}
	if args.TimeoutSeconds < 0 || args.TimeoutSeconds > 86400 {
		return MessageArgs{}, Errorf(ErrorCodeChildInvalid, "message_child timeout is out of range")
	}
	return args, nil
}

func SpawnArgsErrorDetail(err error) string {
	if err == nil {
		return ""
	}
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return fmt.Sprintf("%s: %s", code, err.Error())
	}
	return err.Error()
}
