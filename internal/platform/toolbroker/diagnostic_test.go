package toolbroker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestDiagnosticPropagationAndRedaction(t *testing.T) {
	const configuredSecret = "sk-live-toolbroker-diag-secret-12345"
	var observed []Observation
	broker, err := New(&Options{
		HostCapabilities: capabilitytest.Host(t),
		Secrets:          []string{configuredSecret},
		Observer: func(_ context.Context, obs Observation) {
			observed = append(observed, obs)
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	def := tools.Definition{
		Name:      "diag_probe",
		Version:   tools.Version,
		Schema:    json.RawMessage(`{"type":"object","properties":{"mode":{"type":"string"}},"additionalProperties":false}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	rule := DefaultRule(&def)
	adapter := func(_ context.Context, req *ToolRequest, _ approval.Constraints) (ToolResult, error) {
		var args struct {
			Mode string `json:"mode"`
		}
		_ = json.Unmarshal(req.Arguments, &args)
		switch args.Mode {
		case "ok":
			return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"ok":true}`), Diagnostic: "should be ignored on ok"}, nil
		case "non_ok":
			return ToolResult{
				Class:      ResultExecutionFailed,
				Output:     json.RawMessage(`{"exit_code":137}`),
				ErrorCode:  "exec_oom_killed",
				Diagnostic: "killed by OOM with leaked " + configuredSecret + "\n" + strings.Repeat("é", 200),
			}, nil
		default:
			return ToolResult{}, Errorf(ResultExecutionFailed, "adapter failed with %s", configuredSecret)
		}
	}
	if err := broker.RegisterTool(&def, adapter, &rule); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	call := func(mode string) (ToolResult, error) {
		return broker.Execute(t.Context(), &ToolRequest{
			RequestID:      "req-" + mode,
			TurnID:         "turn-1",
			SessionID:      "session-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			ToolName:       def.Name,
			ToolVersion:    def.Version,
			Arguments:      json.RawMessage(`{"mode":"` + mode + `"}`),
			Trust:          approval.TrustOwnerInput,
		})
	}

	if _, err := call("ok"); err != nil {
		t.Fatalf("ok Execute: %v", err)
	}
	if last := observed[len(observed)-1]; last.Diagnostic != "" || last.Class != ResultOK {
		t.Fatalf("ok observation = %+v, want empty diagnostic and ResultOK", last)
	}

	res, err := call("non_ok")
	if err != nil {
		t.Fatalf("non_ok Execute: %v", err)
	}
	if strings.Contains(res.Diagnostic, configuredSecret) || len(res.Diagnostic) > maxDiagnosticBytes || !utf8.ValidString(res.Diagnostic) {
		t.Fatalf("result diagnostic invalid: %q (len=%d)", res.Diagnostic, len(res.Diagnostic))
	}
	last := observed[len(observed)-1]
	if last.ErrorCode != "exec_oom_killed" || last.Diagnostic != res.Diagnostic || strings.Contains(last.Diagnostic, "\n") {
		t.Fatalf("non_ok observation = %+v, want error_code=exec_oom_killed and single-line diagnostic", last)
	}

	if _, err := call("err"); err == nil {
		t.Fatal("err mode unexpectedly succeeded")
	}
	last = observed[len(observed)-1]
	if last.Diagnostic == "" || strings.Contains(last.Diagnostic, configuredSecret) || !strings.Contains(last.Diagnostic, "[REDACTED]") {
		t.Fatalf("err observation diagnostic = %q, want redacted detail", last.Diagnostic)
	}
}

func TestDiagnosticNonDurableStateFailedReplayPreservesSafeErrorCode(t *testing.T) {
	db := openOperationDatabase(t)
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	var observed []Observation
	broker, err := New(&Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          executor,
		ApprovalDecider:  func(context.Context, *ApprovalPrompt) (bool, error) { return true, nil },
		Observer: func(_ context.Context, obs Observation) {
			observed = append(observed, obs)
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	def := tools.Definition{
		Name:             "effect_probe",
		Version:          tools.Version,
		Effectful:        true,
		RequiresApproval: true,
		Schema:           json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"additionalProperties":false}`),
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	rule := DefaultRule(&def)
	calls := 0
	adapter := func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
		calls++
		return ToolResult{}, NotPerformed("file_exists", Errorf(ResultExecutionFailed, "file already exists"))
	}
	if err := broker.RegisterTool(&def, adapter, &rule); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	req := &ToolRequest{
		RequestID:       "req-replay-1",
		TurnID:          "turn-1",
		SessionID:       "session-1",
		PrincipalID:     "owner-1",
		PrincipalClass:  principal.ClassOwner,
		ToolName:        def.Name,
		ToolVersion:     def.Version,
		Arguments:       json.RawMessage(`{"path":"a.txt"}`),
		Trust:           approval.TrustOwnerInput,
		IdempotencyKey:  "idem-failed-replay",
		EventSequence:   1,
		EventInvocation: "inv-1",
		EventBranch:     "main",
		EventAuthor:     "agent",
	}
	if _, err := broker.Execute(t.Context(), req); err == nil {
		t.Fatal("first Execute unexpectedly succeeded")
	}
	_, replayErr := broker.Execute(t.Context(), req)
	if replayErr == nil {
		t.Fatal("replay Execute unexpectedly succeeded")
	}
	if !fault.HasCode(replayErr, ResultExecutionFailed) || !strings.Contains(replayErr.Error(), "file_exists") {
		t.Fatalf("replay err = %v, want execution_failed with file_exists", replayErr)
	}
	if calls != 1 {
		t.Fatalf("adapter calls = %d, want 1", calls)
	}
	if last := observed[len(observed)-1]; last.ErrorCode != "file_exists" || !strings.Contains(last.Diagnostic, "file_exists") {
		t.Fatalf("replay observation = %+v, want error_code=file_exists", last)
	}
}
