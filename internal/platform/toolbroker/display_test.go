package toolbroker

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestExactDisplayRefusesArgumentsThatHoldASecret(t *testing.T) {
	const secret = "s3cr3t-token"
	run := func(body string) (*probeRig, error) {
		definition := tools.Definition{ExactDisplay: true, Display: []string{"body"}}
		rig := newProbeRig(t, &definition, nil, false, secret)
		_, err := rig.broker.Execute(t.Context(), classifiedRequest(probeToolName, `{"body":"`+body+`"}`, principal.ClassTrusted))
		return rig, err
	}
	rig, err := run("posting " + secret)
	if classOf(err) != ResultPolicyDenied || err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("Execute error = %v, want policy_denied without the secret", err)
	}
	want := `tool "probe_effect" arguments hold a configured secret, so the approval card cannot show them`
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("Execute error = %v, want the detail %q", err, want)
	}
	if len(rig.prompts) != 0 {
		t.Fatalf("prompts = %d, want the decider never asked", len(rig.prompts))
	}
	rig, err = run("looks good")
	if err != nil || len(rig.prompts) != 1 {
		t.Fatalf("Execute = %v with %d prompts, want one prompt", err, len(rig.prompts))
	}
}

func TestCanonicalArgumentsDigestIsOrderAndWhitespaceIndependent(t *testing.T) {
	a, err := canonicalArgumentsDigest(json.RawMessage(`{ "b": 1, "a": "hello" }`))
	if err != nil {
		t.Fatalf("canonicalArgumentsDigest(a): %v", err)
	}
	b, err := canonicalArgumentsDigest(json.RawMessage(`{"a":"hello","b":1}`))
	if err != nil {
		t.Fatalf("canonicalArgumentsDigest(b): %v", err)
	}
	if len(a) != 64 || a != b {
		t.Fatalf("digests = %q vs %q, want equal 64-hex", a, b)
	}
}

func TestBrokerFullViewPromptAndFailClosedLimits(t *testing.T) {
	const secret = "s3cr3t-full-view"
	newFullViewBroker := func(t *testing.T, def tools.Definition, limit int) (*Broker, *[]ApprovalPrompt) {
		t.Helper()
		var prompts []ApprovalPrompt
		var hook func(string) int
		if limit > 0 {
			hook = func(string) int { return limit }
		}
		broker, err := New(&Options{
			Secrets: []string{secret},
			ApprovalDecider: func(_ context.Context, p *ApprovalPrompt) (bool, error) {
				prompts = append(prompts, *p)
				return true, nil
			},
			ApprovalReachable:     func(string) bool { return true },
			ApprovalFullViewLimit: hook,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		rule := DefaultRule(&def)
		adapter := func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
			return ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
		}
		if err := broker.RegisterTool(&def, adapter, &rule); err != nil {
			t.Fatalf("RegisterTool: %v", err)
		}
		return broker, &prompts
	}

	def := tools.Definition{
		Name:             "write_file",
		Version:          tools.Version,
		RequiresApproval: true,
		ExactDisplay:     true,
		Display:          []string{"path", "content"},
		Schema:           json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"additionalProperties":false}`),
		Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}

	reqFor := func(args string) *ToolRequest {
		return &ToolRequest{
			RequestID:      "req-1",
			TurnID:         "turn-1",
			SessionID:      "session-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			ToolName:       def.Name,
			ToolVersion:    def.Version,
			Arguments:      json.RawMessage(args),
			Trust:          approval.TrustOwnerInput,
		}
	}

	longBody := strings.Repeat("x", 3000)
	longArgs := `{"content":"` + longBody + `","path":"notes.txt"}`

	t.Run("without full-view hook refuses >1200B", func(t *testing.T) {
		broker, prompts := newFullViewBroker(t, def, 0)
		_, err := broker.Execute(t.Context(), reqFor(longArgs))
		if !fault.HasCode(err, ResultApprovalDisplayTooLarge) || len(*prompts) != 0 {
			t.Fatalf("err = %v prompts = %d, want %s and 0 prompts", err, len(*prompts), ResultApprovalDisplayTooLarge)
		}
	})

	t.Run("with full-view hook delivers bounded summary, full escaped text, and digest", func(t *testing.T) {
		broker, prompts := newFullViewBroker(t, def, 8192)
		if _, err := broker.Execute(t.Context(), reqFor(longArgs)); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if len(*prompts) != 1 {
			t.Fatalf("prompts = %d, want 1", len(*prompts))
		}
		p := (*prompts)[0]
		if !p.FullViewRequired || len(p.Arguments) > tools.ApprovalDisplayLimit || !strings.HasPrefix(p.Arguments, "path: notes.txt\ncontent: ") || !strings.HasSuffix(p.Arguments, "...[see full view]") {
			t.Fatalf("summary = %q (len=%d, fullView=%v)", p.Arguments, len(p.Arguments), p.FullViewRequired)
		}
		if p.FullArguments != "path: notes.txt\ncontent: "+longBody {
			t.Fatalf("FullArguments len = %d, want %d", len(p.FullArguments), len("path: notes.txt\ncontent: "+longBody))
		}
		wantDigest, _ := canonicalArgumentsDigest(json.RawMessage(longArgs))
		if p.ArgumentsDigest != wantDigest || len(p.ArgumentsDigest) != 64 {
			t.Fatalf("ArgumentsDigest = %q, want %q", p.ArgumentsDigest, wantDigest)
		}
	})

	t.Run("small call stays inline with FullViewRequired false", func(t *testing.T) {
		broker, prompts := newFullViewBroker(t, def, 8192)
		if _, err := broker.Execute(t.Context(), reqFor(`{"path":"notes.txt","content":"hi"}`)); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		p := (*prompts)[0]
		if p.FullViewRequired || p.FullArguments != "" || p.Arguments != "path: notes.txt\ncontent: hi" || len(p.ArgumentsDigest) != 64 {
			t.Fatalf("prompt = %+v", p)
		}
	})

	t.Run("exceeding full-view limit fails closed", func(t *testing.T) {
		broker, prompts := newFullViewBroker(t, def, 2000)
		_, err := broker.Execute(t.Context(), reqFor(longArgs))
		if !fault.HasCode(err, ResultApprovalDisplayTooLarge) || len(*prompts) != 0 {
			t.Fatalf("err = %v prompts = %d, want %s and 0 prompts", err, len(*prompts), ResultApprovalDisplayTooLarge)
		}
	})

	t.Run("secret inside >1200B full-view call fails closed with policy_denied", func(t *testing.T) {
		broker, prompts := newFullViewBroker(t, def, 8192)
		_, err := broker.Execute(t.Context(), reqFor(`{"path":"notes.txt","content":"`+longBody+secret+`"}`))
		if !fault.HasCode(err, ResultPolicyDenied) || len(*prompts) != 0 || strings.Contains(err.Error(), secret) {
			t.Fatalf("err = %v prompts = %d, want policy_denied and 0 prompts", err, len(*prompts))
		}
	})

	t.Run("ExactCallText remains capped at 1200 bytes", func(t *testing.T) {
		broker, _ := newFullViewBroker(t, def, 8192)
		_, err := broker.ExactCallText(def.Name, json.RawMessage(longArgs))
		if !fault.HasCode(err, ResultApprovalDisplayTooLarge) {
			t.Fatalf("ExactCallText err = %v, want %s", err, ResultApprovalDisplayTooLarge)
		}
	})

	t.Run("preview-bearing exact-display call exceeding 1200B delivers full view and PreviewDigest", func(t *testing.T) {
		db := openOperationDatabase(t)
		journal, err := effect.NewJournal(db, effect.Options{Logger: slog.New(slog.DiscardHandler), Turns: turnstore.NewTurnStore(db)})
		if err != nil {
			t.Fatalf("NewJournal: %v", err)
		}
		executor, err := effect.NewExecutor(journal)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		var prompts []ApprovalPrompt
		broker, err := New(&Options{
			HostCapabilities: capabilitytest.Host(t),
			Effects:          executor,
			ApprovalDecider: func(_ context.Context, prompt *ApprovalPrompt) (bool, error) {
				prompts = append(prompts, *prompt)
				return true, nil
			},
			ApprovalReachable:     func(string) bool { return true },
			ApprovalFullViewLimit: func(string) int { return 8192 },
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		previewDef := tools.Definition{
			Name:             "aura_schedule_purge",
			Version:          tools.Version,
			Operation:        "schedule.purge",
			Risk:             tools.RiskTrustGrant,
			OptIn:            true,
			OwnerOptIn:       true,
			RequiresApproval: true,
			FreshApproval:    true,
			NoStandingGrant:  true,
			Effectful:        true,
			ExactDisplay:     true,
			Display:          []string{"target"},
			Schema:           json.RawMessage(`{"type":"object","properties":{"target":{"type":"string"}},"required":["target"],"additionalProperties":false}`),
			Validator:        func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
		}
		previewLine := "will delete: " + strings.Repeat("item-", 300) + "TAIL"
		wantPreviewDigest := strings.Repeat("c", 64)
		reg := ToolRegistration{
			Definition: previewDef,
			Rule:       DefaultRule(&previewDef),
			Adapter: func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				return ToolResult{Class: ResultOK, Output: json.RawMessage(`{"deleted":300}`)}, nil
			},
			Preview: func(context.Context, *ToolRequest) (Preview, error) {
				return Preview{Lines: []string{previewLine}, Digest: wantPreviewDigest}, nil
			},
		}
		if err := broker.RegisterProvider(stubOperations{reg}); err != nil {
			t.Fatalf("RegisterProvider: %v", err)
		}
		previewArgs := `{"target":"stale-jobs"}`
		req := &ToolRequest{
			RequestID:       "req-preview-1",
			TurnID:          "turn-1",
			SessionID:       "session-1",
			PrincipalID:     "owner-1",
			PrincipalClass:  principal.ClassOwner,
			Origin:          turn.OriginTerminal,
			ToolName:        previewDef.Name,
			ToolVersion:     previewDef.Version,
			Arguments:       json.RawMessage(previewArgs),
			Trust:           approval.TrustOwnerInput,
			IdempotencyKey:  "idem-preview-1",
			EventSequence:   1,
			EventInvocation: "inv-preview-1",
			EventBranch:     "main",
			EventAuthor:     "agent",
		}
		if _, err := broker.Execute(t.Context(), req); err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if len(prompts) != 1 {
			t.Fatalf("prompts = %d, want 1", len(prompts))
		}
		p := prompts[0]
		if !p.FullViewRequired || len(p.Arguments) > tools.ApprovalDisplayLimit || !strings.HasPrefix(p.Arguments, "target: stale-jobs\n") || !strings.HasSuffix(p.Arguments, "...[see full view]") {
			t.Fatalf("summary = %q (len=%d, fullView=%v)", p.Arguments, len(p.Arguments), p.FullViewRequired)
		}
		wantFull, err := previewDef.PreviewApprovalTextWithLimit(json.RawMessage(previewArgs), []string{previewLine}, nil, 8192)
		if err != nil {
			t.Fatalf("PreviewApprovalTextWithLimit: %v", err)
		}
		if p.FullArguments != wantFull || !strings.Contains(p.FullArguments, "TAIL") {
			t.Fatalf("FullArguments len = %d, want %d", len(p.FullArguments), len(wantFull))
		}
		wantArgsDigest, err := canonicalArgumentsDigest(json.RawMessage(previewArgs))
		if err != nil {
			t.Fatalf("canonicalArgumentsDigest: %v", err)
		}
		if p.ArgumentsDigest != wantArgsDigest || len(p.ArgumentsDigest) != 64 {
			t.Fatalf("ArgumentsDigest = %q, want %q", p.ArgumentsDigest, wantArgsDigest)
		}
		if p.PreviewDigest != wantPreviewDigest {
			t.Fatalf("PreviewDigest = %q, want %q", p.PreviewDigest, wantPreviewDigest)
		}
	})
}
