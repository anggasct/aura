package commandcenter

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	StartRunToolName       = "cc_start_run"
	SpawnWorkerToolName    = "cc_spawn_worker"
	UpdateStepsToolName    = "cc_update_steps"
	VerifyProposalToolName = "cc_verify_proposal"
	FinishRunToolName      = "cc_finish_run"
	PostMessageToolName    = "cc_post_message"
	ReadBoardToolName      = "cc_read_board"

	toolRuleMaxOutputBytes = 64 * 1024
	toolRuleTimeout        = 30 * time.Minute
	maxListedAllowedTools  = 24
)

const (
	startRunSchema       = `{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/cc_start_run/v1","type":"object","properties":{"title":{"type":"string","minLength":1,"maxLength":120},"focus":{"type":"string","maxLength":100},"steps":{"type":"array","maxItems":24,"items":{"type":"object","properties":{"title":{"type":"string","minLength":1,"maxLength":80},"status":{"type":"string","enum":["pending","in_progress","done","skipped","failed"]},"owner_worker":{"type":"string","maxLength":32}},"required":["title","status"],"additionalProperties":false}},"max_workers":{"type":"integer","minimum":1,"maximum":12},"max_messages":{"type":"integer","minimum":8,"maximum":512},"max_tokens":{"type":"integer","minimum":1000,"maximum":10000000},"timeout_seconds":{"type":"integer","minimum":60,"maximum":14400}},"required":["title"],"additionalProperties":false}`
	spawnWorkerSchema    = `{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/cc_spawn_worker/v1","type":"object","properties":{"run_id":{"type":"string","minLength":1,"maxLength":64},"worker_name":{"type":"string","minLength":1,"maxLength":24},"agent_id":{"type":"string","maxLength":64},"task":{"type":"string","minLength":1,"maxLength":4000},"tools":{"type":"array","items":{"type":"string","minLength":1,"maxLength":64}},"budget_tokens":{"type":"integer","minimum":1000},"timeout_seconds":{"type":"integer","minimum":10},"workspace_mode":{"type":"string","enum":["shared","worktree"]},"repo_path":{"type":"string","minLength":1,"maxLength":512},"base_ref":{"type":"string","minLength":1,"maxLength":256}},"required":["run_id","worker_name","task"],"additionalProperties":false}`
	updateStepsSchema    = `{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/cc_update_steps/v1","type":"object","properties":{"run_id":{"type":"string","minLength":1,"maxLength":64},"focus":{"type":"string","maxLength":100},"steps":{"type":"array","minItems":1,"maxItems":24,"items":{"type":"object","properties":{"title":{"type":"string","minLength":1,"maxLength":80},"status":{"type":"string","enum":["pending","in_progress","done","skipped","failed"]},"owner_worker":{"type":"string","maxLength":32}},"required":["title","status"],"additionalProperties":false}}},"required":["run_id","steps"],"additionalProperties":false}`
	verifyProposalSchema = `{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/cc_verify_proposal/v1","type":"object","properties":{"run_id":{"type":"string","minLength":1,"maxLength":64},"proposal_summary":{"type":"string","minLength":1,"maxLength":4000},"artifact_refs":{"type":"array","maxItems":16,"items":{"type":"string","minLength":1,"maxLength":256}},"acceptance_criteria":{"type":"array","maxItems":16,"items":{"type":"string","minLength":1,"maxLength":400}},"timeout_seconds":{"type":"integer","minimum":10}},"required":["run_id","proposal_summary"],"additionalProperties":false}`
	finishRunSchema      = `{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/cc_finish_run/v1","type":"object","properties":{"run_id":{"type":"string","minLength":1,"maxLength":64},"state":{"type":"string","enum":["succeeded","failed","cancelled"]}},"required":["run_id","state"],"additionalProperties":false}`
	postMessageSchema    = `{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/cc_post_message/v1","type":"object","properties":{"run_id":{"type":"string","minLength":1,"maxLength":64},"body":{"type":"string","minLength":1,"maxLength":4096}},"required":["run_id","body"],"additionalProperties":false}`
	readBoardSchema      = `{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/cc_read_board/v1","type":"object","properties":{"run_id":{"type":"string","minLength":1,"maxLength":64},"since":{"type":"integer","minimum":0},"limit":{"type":"integer","minimum":1,"maximum":100}},"required":["run_id"],"additionalProperties":false}`
)

type AgentToolResolver interface {
	EffectiveOwnerTools(agentID string) (toolNames []string, ok bool)
	EffectiveDelegatedTools(parentAgentID, targetAgentID string) (toolNames []string, allowed bool)
}

func ToolDefinitions() []tools.Definition {
	return []tools.Definition{
		{
			Name:          StartRunToolName,
			Version:       tools.Version,
			Schema:        json.RawMessage(startRunSchema),
			Description:   "Start a durable Command Center orchestration run with a title, initial checklist steps, and bounded budget.",
			OptIn:         true,
			OwnerOptIn:    true,
			Orchestration: true,
			Validator:     validateStartRunArgs,
		},
		{
			Name:          SpawnWorkerToolName,
			Version:       tools.Version,
			Schema:        json.RawMessage(spawnWorkerSchema),
			Description:   "Spawn a named specialist worker bound to a Command Center run with strictly attenuated tools.",
			OptIn:         true,
			OwnerOptIn:    true,
			Orchestration: true,
			ExternalSink:  true,
			ExactDisplay:  true,
			SafetyGroup:   tools.SafetyGroupCommands,
			Display:       []string{"run_id", "worker_name", "agent_id", "workspace_mode", "repo_path", "base_ref", "tools", "budget_tokens", "timeout_seconds", "task"},
			OutputTaint:   outputTaints,
			Validator:     validateSpawnWorkerArgs,
		},
		{
			Name:          UpdateStepsToolName,
			Version:       tools.Version,
			Schema:        json.RawMessage(updateStepsSchema),
			Description:   "Atomically replace a Command Center run's parallel progress checklist steps and live focus summary.",
			OptIn:         true,
			OwnerOptIn:    true,
			Orchestration: true,
			Validator:     validateUpdateStepsArgs,
		},
		{
			Name:          VerifyProposalToolName,
			Version:       tools.Version,
			Schema:        json.RawMessage(verifyProposalSchema),
			Description:   "Dispatch an independent read-only adversarial verifier to audit a proposal and return a structured APPROVED or CHANGES_REQUESTED verdict.",
			OptIn:         true,
			OwnerOptIn:    true,
			Orchestration: true,
			OutputTaint:   outputTaints,
			Validator:     validateVerifyProposalArgs,
		},
		{
			Name:          FinishRunToolName,
			Version:       tools.Version,
			Schema:        json.RawMessage(finishRunSchema),
			Description:   "Close a Command Center run with a terminal state (succeeded, failed, or cancelled) and cascade-cancel any active workers.",
			OptIn:         true,
			OwnerOptIn:    true,
			Orchestration: true,
			Validator:     validateFinishRunArgs,
		},
		{
			Name:          PostMessageToolName,
			Version:       tools.Version,
			Schema:        json.RawMessage(postMessageSchema),
			Description:   "Append a message to a Command Center run's shared coordination board and wake @mentioned targets.",
			OptIn:         true,
			OwnerOptIn:    true,
			Orchestration: false,
			OutputTaint:   outputTaints,
			Validator:     validatePostMessageArgs,
		},
		{
			Name:          ReadBoardToolName,
			Version:       tools.Version,
			Schema:        json.RawMessage(readBoardSchema),
			Description:   "Read bounded coordination board messages since a sequence cursor along with current roster and step summary.",
			OptIn:         true,
			OwnerOptIn:    true,
			Orchestration: false,
			OutputTaint:   outputTaints,
			Validator:     validateReadBoardArgs,
		},
	}
}

func ToolRule(def *tools.Definition) approval.Rule {
	rule := toolbroker.DefaultRule(def)
	rule.AllowedTrust = []approval.TrustLabel{
		approval.TrustOwnerInput,
		approval.TrustTrustedConfiguration,
		approval.TrustDerivedUntrusted,
	}
	rule.Constraints.Timeout = toolRuleTimeout
	rule.Constraints.MaxOutputBytes = toolRuleMaxOutputBytes
	return rule
}

func outputTaints(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return true
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return true
	}
	taintedRaw, ok := payload["tainted"]
	if !ok {
		return true
	}
	var tainted bool
	if err := json.Unmarshal(taintedRaw, &tainted); err != nil {
		return true
	}
	return tainted
}

type toolProvider struct {
	mgr        *Manager
	verifier   *VerifierService
	agentTools AgentToolResolver
}

func NewToolProvider(mgr *Manager, verifier *VerifierService, agentTools AgentToolResolver) toolbroker.ToolProvider {
	return &toolProvider{
		mgr:        mgr,
		verifier:   verifier,
		agentTools: agentTools,
	}
}

func (p *toolProvider) Tools() []toolbroker.ToolRegistration {
	defs := ToolDefinitions()
	regs := make([]toolbroker.ToolRegistration, 0, len(defs))
	for i := range defs {
		def := defs[i]
		var adapter toolbroker.Adapter
		switch def.Name {
		case StartRunToolName:
			adapter = p.execStartRun
		case SpawnWorkerToolName:
			adapter = p.execSpawnWorker
		case UpdateStepsToolName:
			adapter = p.execUpdateSteps
		case VerifyProposalToolName:
			adapter = p.execVerifyProposal
		case FinishRunToolName:
			adapter = p.execFinishRun
		case PostMessageToolName:
			adapter = p.execPostMessage
		case ReadBoardToolName:
			adapter = p.execReadBoard
		}
		regs = append(regs, toolbroker.ToolRegistration{
			Definition: def,
			Rule:       ToolRule(&def),
			Adapter:    adapter,
		})
	}
	return regs
}

func requireCoordinatorRequest(req *toolbroker.ToolRequest) error {
	if req == nil || req.PrincipalClass != principal.ClassOwner {
		return toolbroker.Errorf(toolbroker.ResultToolTierDenied, "command center coordinator tools require owner principal")
	}
	if req.Origin == turn.OriginChild || req.Origin == turn.OriginWorkflow {
		return toolbroker.Errorf(toolbroker.ResultToolTierDenied, "command center coordinator tools are forbidden on child or workflow turns")
	}
	return nil
}

func (p *toolProvider) execStartRun(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	if err := requireCoordinatorRequest(req); err != nil {
		return toolbroker.ToolResult{}, err
	}
	if p.mgr == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "command center is unavailable")
	}
	var args struct {
		Title          string       `json:"title"`
		Focus          string       `json:"focus"`
		Steps          []cc.RunStep `json:"steps"`
		MaxWorkers     int          `json:"max_workers"`
		MaxMessages    int          `json:"max_messages"`
		MaxTokens      int64        `json:"max_tokens"`
		TimeoutSeconds int          `json:"timeout_seconds"`
	}
	if err := json.Unmarshal(req.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "decode arguments: %v", err)
	}
	snap, err := p.mgr.StartRun(ctx, &StartRunInput{
		SessionID:              req.SessionID,
		ParentTurnID:           req.TurnID,
		ParentAgentID:          req.AgentID,
		ParentOrigin:           req.Origin,
		ParentReplyContextJSON: string(req.ReplyContext),
		ParentWakeupDepth:      req.WakeupDepth,
		Title:                  args.Title,
		Focus:                  args.Focus,
		Steps:                  args.Steps,
		MaxWorkers:             args.MaxWorkers,
		MaxMessages:            args.MaxMessages,
		MaxTokens:              args.MaxTokens,
		Duration:               time.Duration(args.TimeoutSeconds) * time.Second,
		Tainted:                req.Tainted,
		TaintSource:            req.TaintSource,
	})
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return marshalToolResult(snap, snap.Tainted)
}

func isForbiddenWorkerTool(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "spawn_child", "wait_children", "message_child",
		StartRunToolName, SpawnWorkerToolName, UpdateStepsToolName, VerifyProposalToolName, FinishRunToolName:
		return true
	}
	return strings.HasPrefix(lower, "workflow_") || strings.HasPrefix(lower, "aura_")
}

func filterAllowedWorkerTools(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	out := make([]string, 0, len(names))
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		trimmed := strings.TrimSpace(name)
		lower := strings.ToLower(trimmed)
		if lower == "" || isForbiddenWorkerTool(lower) {
			continue
		}
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, trimmed)
	}
	slices.Sort(out)
	return out
}

func intersectAllowedWorkerTools(a, b []string) []string {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	allowed := make(map[string]struct{}, len(b))
	for _, name := range b {
		lower := strings.ToLower(strings.TrimSpace(name))
		if lower != "" && !isForbiddenWorkerTool(lower) {
			allowed[lower] = struct{}{}
		}
	}
	out := make([]string, 0, min(len(a), len(b)))
	seen := make(map[string]struct{}, min(len(a), len(b)))
	for _, name := range a {
		trimmed := strings.TrimSpace(name)
		lower := strings.ToLower(trimmed)
		if lower == "" || isForbiddenWorkerTool(lower) {
			continue
		}
		if _, ok := allowed[lower]; !ok {
			continue
		}
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, trimmed)
	}
	slices.Sort(out)
	return out
}

func formatAllowedWorkerTools(allowed []string) string {
	if len(allowed) == 0 {
		return "allowed tools: none"
	}
	if len(allowed) <= maxListedAllowedTools {
		return "allowed tools: " + strings.Join(allowed, ", ")
	}
	return fmt.Sprintf("allowed tools: %s, ... (%d total)", strings.Join(allowed[:maxListedAllowedTools], ", "), len(allowed))
}

func validateRequestedWorkerTools(requested, allowed []string) error {
	if len(requested) == 0 {
		return nil
	}
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, name := range allowed {
		allowedSet[strings.ToLower(strings.TrimSpace(name))] = struct{}{}
	}
	for _, reqTool := range requested {
		lower := strings.ToLower(strings.TrimSpace(reqTool))
		if _, ok := allowedSet[lower]; !ok {
			return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "requested tool %q is not allowed for worker spawn (%s)", reqTool, formatAllowedWorkerTools(allowed))
		}
	}
	return nil
}

func (p *toolProvider) execSpawnWorker(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	if err := requireCoordinatorRequest(req); err != nil {
		return toolbroker.ToolResult{}, err
	}
	if p.mgr == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "command center is unavailable")
	}
	var args struct {
		RunID          string   `json:"run_id"`
		WorkerName     string   `json:"worker_name"`
		AgentID        string   `json:"agent_id"`
		Task           string   `json:"task"`
		Tools          []string `json:"tools"`
		BudgetTokens   int64    `json:"budget_tokens"`
		TimeoutSeconds int      `json:"timeout_seconds"`
		WorkspaceMode  string   `json:"workspace_mode"`
		RepoPath       string   `json:"repo_path"`
		BaseRef        string   `json:"base_ref"`
	}
	if err := json.Unmarshal(req.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "decode arguments: %v", err)
	}
	if p.agentTools == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "agent tool resolver is unavailable")
	}
	parentAgent := strings.TrimSpace(req.AgentID)
	targetAgent := cmp.Or(strings.TrimSpace(args.AgentID), parentAgent)
	delegatedTools, allowed := p.agentTools.EffectiveDelegatedTools(parentAgent, targetAgent)
	if !allowed {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultToolTierDenied, "delegation from parent %q to target %q is not permitted", parentAgent, targetAgent)
	}
	effectiveParentTools := filterAllowedWorkerTools(delegatedTools)
	if err := validateRequestedWorkerTools(args.Tools, effectiveParentTools); err != nil {
		return toolbroker.ToolResult{}, err
	}
	parentInvocation := strings.TrimSpace(req.EventInvocation)
	if parentInvocation == "" {
		parentInvocation = strings.TrimSpace(req.TurnID)
	}
	if parentInvocation == "" {
		parentInvocation = strings.TrimSpace(req.RequestID)
	}
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		idemKey = fmt.Sprintf("cc:%s:%s:%s", req.SessionID, parentInvocation, args.WorkerName)
	}
	rec, err := p.mgr.SpawnWorker(ctx, &SpawnWorkerInput{
		RunID:                 args.RunID,
		WorkerName:            args.WorkerName,
		Role:                  cc.WorkerRoleSpecialist,
		SessionID:             req.SessionID,
		ParentInvocation:      parentInvocation,
		IdempotencyKey:        idemKey,
		OwnerID:               req.PrincipalID,
		TargetAgentID:         targetAgent,
		Task:                  args.Task,
		RequestedCapabilities: args.Tools,
		ParentCapabilities:    effectiveParentTools,
		BudgetTokens:          args.BudgetTokens,
		Timeout:               time.Duration(args.TimeoutSeconds) * time.Second,
		WakeupDepth:           req.WakeupDepth,
		ParentTainted:         req.Tainted,
		ParentTaintSource:     req.TaintSource,
		WorkspaceMode:         args.WorkspaceMode,
		RepoPath:              args.RepoPath,
		BaseRef:               args.BaseRef,
		PrincipalClass:        req.PrincipalClass,
	})
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	payload := map[string]any{
		"run_id":           rec.RunID,
		"worker_name":      rec.WorkerName,
		"child_id":         rec.ChildID,
		"child_session_id": rec.ChildSessionID,
		"state":            rec.State,
		"tainted":          rec.Tainted,
	}
	if rec.WorkspaceRoot != "" {
		payload["workspace_root"] = rec.WorkspaceRoot
	}
	if rec.WorktreeBranch != "" {
		payload["worktree_branch"] = rec.WorktreeBranch
	}
	return marshalToolResult(payload, rec.Tainted)
}

func (p *toolProvider) execUpdateSteps(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	if err := requireCoordinatorRequest(req); err != nil {
		return toolbroker.ToolResult{}, err
	}
	if p.mgr == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "command center is unavailable")
	}
	var args struct {
		RunID string       `json:"run_id"`
		Focus string       `json:"focus"`
		Steps []cc.RunStep `json:"steps"`
	}
	if err := json.Unmarshal(req.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "decode arguments: %v", err)
	}
	snap, err := p.mgr.UpdateSteps(ctx, args.RunID, req.SessionID, args.Focus, args.Steps)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return marshalToolResult(snap, snap.Tainted)
}

func (p *toolProvider) execVerifyProposal(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	if err := requireCoordinatorRequest(req); err != nil {
		return toolbroker.ToolResult{}, err
	}
	if p.verifier == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "command center verifier is unavailable")
	}
	var args struct {
		RunID              string   `json:"run_id"`
		ProposalSummary    string   `json:"proposal_summary"`
		ArtifactRefs       []string `json:"artifact_refs"`
		AcceptanceCriteria []string `json:"acceptance_criteria"`
		TimeoutSeconds     int      `json:"timeout_seconds"`
	}
	if err := json.Unmarshal(req.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "decode arguments: %v", err)
	}
	if p.agentTools == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "agent tool resolver is unavailable")
	}
	parentCaps, ok := p.agentTools.EffectiveOwnerTools(strings.TrimSpace(req.AgentID))
	if !ok {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultToolTierDenied, "parent agent %q is not eligible", req.AgentID)
	}
	parentInvocation := strings.TrimSpace(req.EventInvocation)
	if parentInvocation == "" {
		parentInvocation = strings.TrimSpace(req.TurnID)
	}
	if parentInvocation == "" {
		parentInvocation = strings.TrimSpace(req.RequestID)
	}
	res, err := p.verifier.VerifyProposal(ctx, &VerifyProposalInput{
		RunID:              args.RunID,
		SessionID:          req.SessionID,
		ParentInvocation:   parentInvocation,
		OwnerID:            req.PrincipalID,
		IdempotencyKey:     strings.TrimSpace(req.IdempotencyKey),
		ProposalSummary:    args.ProposalSummary,
		ArtifactRefs:       args.ArtifactRefs,
		AcceptanceCriteria: args.AcceptanceCriteria,
		ParentCapabilities: parentCaps,
		ParentTainted:      req.Tainted,
		ParentTaintSource:  req.TaintSource,
		Timeout:            time.Duration(args.TimeoutSeconds) * time.Second,
	})
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return marshalToolResult(res, res.RunTainted)
}

func (p *toolProvider) execFinishRun(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	if err := requireCoordinatorRequest(req); err != nil {
		return toolbroker.ToolResult{}, err
	}
	if p.mgr == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "command center is unavailable")
	}
	var args struct {
		RunID string      `json:"run_id"`
		State cc.RunState `json:"state"`
	}
	if err := json.Unmarshal(req.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "decode arguments: %v", err)
	}
	snap, err := p.mgr.FinishRun(ctx, args.RunID, req.SessionID, args.State)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return marshalToolResult(snap, snap.Tainted)
}

func (p *toolProvider) execPostMessage(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	if req == nil || req.PrincipalClass != principal.ClassOwner {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultToolTierDenied, "cc_post_message requires owner principal")
	}
	if req.Origin == turn.OriginWorkflow {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultToolTierDenied, "cc_post_message is forbidden on workflow turns")
	}
	if p.mgr == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "command center is unavailable")
	}
	var args struct {
		RunID string `json:"run_id"`
		Body  string `json:"body"`
	}
	if err := json.Unmarshal(req.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "decode arguments: %v", err)
	}
	msg, err := p.mgr.Board().PostMessage(ctx, &PostMessageInput{
		RunID:         args.RunID,
		SessionID:     req.SessionID,
		IsChildOrigin: req.Origin == turn.OriginChild,
		WakeupDepth:   req.WakeupDepth,
		Body:          args.Body,
		Tainted:       req.Tainted,
		TaintSource:   req.TaintSource,
	})
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	return marshalToolResult(msg, msg.Tainted)
}

func (p *toolProvider) execReadBoard(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
	if req == nil || req.PrincipalClass != principal.ClassOwner {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultToolTierDenied, "cc_read_board requires owner principal")
	}
	if req.Origin == turn.OriginWorkflow {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultToolTierDenied, "cc_read_board is forbidden on workflow turns")
	}
	if p.mgr == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "command center is unavailable")
	}
	var args struct {
		RunID string `json:"run_id"`
		Since int64  `json:"since"`
		Limit int    `json:"limit"`
	}
	if err := json.Unmarshal(req.Arguments, &args); err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "decode arguments: %v", err)
	}
	msgs, err := p.mgr.Board().ReadBoard(ctx, args.RunID, req.SessionID, req.Origin == turn.OriginChild, false, args.Since, args.Limit)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	snap, err := p.mgr.GetSnapshot(ctx, args.RunID, false)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	tainted := snap.Tainted
	for i := range msgs {
		if msgs[i].Tainted {
			tainted = true
			break
		}
	}
	payload := map[string]any{
		"run_id":   snap.RunID,
		"state":    snap.State,
		"focus":    snap.Focus,
		"tainted":  tainted,
		"steps":    snap.Steps,
		"workers":  snap.Workers,
		"messages": msgs,
	}
	return marshalToolResult(payload, tainted)
}

func marshalToolResult(v any, untrusted bool) (toolbroker.ToolResult, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "encode command center result: %v", err)
	}
	return toolbroker.ToolResult{
		Class:     toolbroker.ResultOK,
		Untrusted: untrusted,
		Output:    raw,
	}, nil
}

func validateStrictArgs(raw json.RawMessage, allowed ...string) (map[string]any, error) {
	fields, err := tools.DecodeObject(raw)
	if err != nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "%v", err)
	}
	if err := tools.RejectUnknown(fields, allowed...); err != nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "%v", err)
	}
	return fields, nil
}

func validateOptionalIntRange(fields map[string]any, key string, minVal, maxVal int64) error {
	raw, exists := fields[key]
	if !exists {
		return nil
	}
	num, ok := raw.(json.Number)
	if !ok {
		return Errorf(ErrorCodeInvalidArgument, "%s must be an integer", key)
	}
	val, err := num.Int64()
	if err != nil {
		return Errorf(ErrorCodeInvalidArgument, "%s must be an integer", key)
	}
	if val < minVal || (maxVal > 0 && val > maxVal) {
		return Errorf(ErrorCodeInvalidArgument, "%s out of bounds", key)
	}
	return nil
}

func validateOptionalStringArray(fields map[string]any, key string, maxItems, maxRunes int) error {
	raw, exists := fields[key]
	if !exists {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return Errorf(ErrorCodeInvalidArgument, "%s must be an array", key)
	}
	if maxItems > 0 && len(arr) > maxItems {
		return Errorf(ErrorCodeInvalidArgument, "%s exceeds %d items", key, maxItems)
	}
	for _, item := range arr {
		s, ok := item.(string)
		if !ok || strings.TrimSpace(s) == "" || len([]rune(s)) > maxRunes {
			return Errorf(ErrorCodeInvalidArgument, "%s items must be non-empty strings <= %d runes", key, maxRunes)
		}
	}
	return nil
}

func validateStartRunArgs(raw json.RawMessage) (json.RawMessage, error) {
	fields, err := validateStrictArgs(raw, "title", "focus", "steps", "max_workers", "max_messages", "max_tokens", "timeout_seconds")
	if err != nil {
		return nil, err
	}
	if err := tools.ValidateString(fields, "title"); err != nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "%v", err)
	}
	if err := validateOptionalIntRange(fields, "max_workers", 1, 12); err != nil {
		return nil, err
	}
	if err := validateOptionalIntRange(fields, "max_messages", 8, 512); err != nil {
		return nil, err
	}
	if err := validateOptionalIntRange(fields, "max_tokens", 1000, 10000000); err != nil {
		return nil, err
	}
	if err := validateOptionalIntRange(fields, "timeout_seconds", 60, 14400); err != nil {
		return nil, err
	}
	if rawSteps, exists := fields["steps"]; exists {
		steps, ok := rawSteps.([]any)
		if !ok || len(steps) > 24 {
			return nil, Errorf(ErrorCodeInvalidArgument, "steps must be an array of at most 24 items")
		}
	}
	return raw, nil
}

func validateSpawnWorkerArgs(raw json.RawMessage) (json.RawMessage, error) {
	fields, err := validateStrictArgs(raw, "run_id", "worker_name", "agent_id", "task", "tools", "budget_tokens", "timeout_seconds", "workspace_mode", "repo_path", "base_ref")
	if err != nil {
		return nil, err
	}
	for _, k := range []string{"run_id", "worker_name", "task"} {
		if err := tools.ValidateString(fields, k); err != nil {
			return nil, Errorf(ErrorCodeInvalidArgument, "%v", err)
		}
	}
	if name, ok := fields["worker_name"].(string); !ok || !ValidWorkerName(name) {
		return nil, Errorf(ErrorCodeInvalidArgument, "invalid worker_name")
	}
	if err := validateOptionalStringArray(fields, "tools", 64, 64); err != nil {
		return nil, err
	}
	if err := validateOptionalIntRange(fields, "budget_tokens", 1000, 0); err != nil {
		return nil, err
	}
	if err := validateOptionalIntRange(fields, "timeout_seconds", 10, 0); err != nil {
		return nil, err
	}
	var wsMode, repoPath, baseRef string
	if rawMode, ok := fields["workspace_mode"]; ok {
		s, ok := rawMode.(string)
		if !ok || (s != "shared" && s != "worktree") {
			return nil, Errorf(ErrorCodeInvalidArgument, `workspace_mode must be "shared" or "worktree"`)
		}
		wsMode = s
	}
	if rawRepo, ok := fields["repo_path"]; ok {
		s, ok := rawRepo.(string)
		if !ok || strings.TrimSpace(s) == "" || len(s) > 512 || strings.ContainsRune(s, 0) {
			return nil, Errorf(ErrorCodeInvalidArgument, "repo_path must be a valid non-empty string")
		}
		repoPath = s
	}
	if rawRef, ok := fields["base_ref"]; ok {
		s, ok := rawRef.(string)
		if !ok || strings.TrimSpace(s) == "" || len(s) > 256 {
			return nil, Errorf(ErrorCodeInvalidArgument, "base_ref must be a valid non-empty string")
		}
		if err := workspace.ValidateWorktreeBaseRef(s); err != nil {
			return nil, Errorf(ErrorCodeInvalidArgument, "%v", err)
		}
		baseRef = s
	}
	if wsMode != "worktree" && (repoPath != "" || baseRef != "") {
		return nil, Errorf(ErrorCodeInvalidArgument, `arguments "repo_path" and "base_ref" require workspace_mode="worktree"`)
	}
	return raw, nil
}

func validateUpdateStepsArgs(raw json.RawMessage) (json.RawMessage, error) {
	fields, err := validateStrictArgs(raw, "run_id", "focus", "steps")
	if err != nil {
		return nil, err
	}
	if err := tools.ValidateString(fields, "run_id"); err != nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "%v", err)
	}
	steps, ok := fields["steps"].([]any)
	if !ok || len(steps) == 0 || len(steps) > 24 {
		return nil, Errorf(ErrorCodeInvalidArgument, "steps must be a non-empty array of at most 24 items")
	}
	return raw, nil
}

func validateVerifyProposalArgs(raw json.RawMessage) (json.RawMessage, error) {
	fields, err := validateStrictArgs(raw, "run_id", "proposal_summary", "artifact_refs", "acceptance_criteria", "timeout_seconds")
	if err != nil {
		return nil, err
	}
	for _, k := range []string{"run_id", "proposal_summary"} {
		if err := tools.ValidateString(fields, k); err != nil {
			return nil, Errorf(ErrorCodeInvalidArgument, "%v", err)
		}
	}
	if err := validateOptionalStringArray(fields, "artifact_refs", maxArtifactRefs, maxArtifactRefRunes); err != nil {
		return nil, err
	}
	if err := validateOptionalStringArray(fields, "acceptance_criteria", maxAcceptanceCriteria, maxAcceptanceCriterionRunes); err != nil {
		return nil, err
	}
	if err := validateOptionalIntRange(fields, "timeout_seconds", 10, 0); err != nil {
		return nil, err
	}
	return raw, nil
}

func validateFinishRunArgs(raw json.RawMessage) (json.RawMessage, error) {
	fields, err := validateStrictArgs(raw, "run_id", "state")
	if err != nil {
		return nil, err
	}
	if err := tools.ValidateString(fields, "run_id"); err != nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "%v", err)
	}
	state, _ := fields["state"].(string)
	switch strings.TrimSpace(state) {
	case string(cc.RunStateSucceeded), string(cc.RunStateFailed), string(cc.RunStateCancelled):
		return raw, nil
	default:
		return nil, Errorf(ErrorCodeInvalidArgument, "state must be succeeded, failed, or cancelled")
	}
}

func validatePostMessageArgs(raw json.RawMessage) (json.RawMessage, error) {
	fields, err := validateStrictArgs(raw, "run_id", "body")
	if err != nil {
		return nil, err
	}
	for _, k := range []string{"run_id", "body"} {
		if err := tools.ValidateString(fields, k); err != nil {
			return nil, Errorf(ErrorCodeInvalidArgument, "%v", err)
		}
	}
	if body, _ := fields["body"].(string); len([]rune(body)) > 4096 {
		return nil, Errorf(ErrorCodeInvalidArgument, "body exceeds 4096 runes")
	}
	return raw, nil
}

func validateReadBoardArgs(raw json.RawMessage) (json.RawMessage, error) {
	fields, err := validateStrictArgs(raw, "run_id", "since", "limit")
	if err != nil {
		return nil, err
	}
	if err := tools.ValidateString(fields, "run_id"); err != nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "%v", err)
	}
	if err := validateOptionalIntRange(fields, "since", 0, 0); err != nil {
		return nil, err
	}
	if err := validateOptionalIntRange(fields, "limit", 1, 100); err != nil {
		return nil, err
	}
	return raw, nil
}
