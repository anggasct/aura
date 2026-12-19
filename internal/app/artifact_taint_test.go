package app

import (
	"context"
	"encoding/json"
	"iter"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	artifactsmod "github.com/anggasct/aura/internal/modules/artifacts"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type artifactTaintTestModel struct {
	artifactID string
	calls      int
}

func (m *artifactTaintTestModel) Name() string { return "taint-test" }

func (m *artifactTaintTestModel) GenerateContent(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		m.calls++
		if m.calls == 1 {
			yield(&llm.LLMResponse{
				Content: &llm.Content{
					Role: llm.RoleModel,
					Parts: []*llm.Part{
						{
							FunctionCall: &llm.FunctionCall{
								ID:   "call-art-1",
								Name: artifactsmod.ArtifactReadToolName,
								Args: map[string]any{"artifact_id": m.artifactID},
							},
						},
					},
				},
			}, nil)
			return
		}
		yield(&llm.LLMResponse{
			Content: llm.NewContentFromText("done", llm.RoleModel),
		}, nil)
	}
}

type artifactTaintModelSource struct {
	m llm.LLM
}

func (s artifactTaintModelSource) LLM(context.Context, string) (llm.LLM, error) {
	return s.m, nil
}

type artifactTaintAllowAllBroker struct{}

func (artifactTaintAllowAllBroker) Evaluate(context.Context, *approval.ToolRequest) (approval.PolicyDecision, error) {
	return approval.PolicyDecision{Outcome: approval.OutcomeAllow}, nil
}

func TestArtifactReadUntrustedTaintsHarnessTurn(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), principal.Schema(), storage.Schema())
	sessions := turnstore.NewSessionService(db)
	now := time.Now().UTC()
	if err := sessions.Create(t.Context(), &turn.Session{
		ID:        "sess-taint-1",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    "terminal",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}

	store := storage.NewArtifactStore(db, filepath.Join(t.TempDir(), "artifacts"), 10<<20)
	ref, err := store.Put(t.Context(), strings.NewReader("untrusted web body\n"), &storage.ArtifactMetadata{
		ID:        "art-untrusted-turn",
		SessionID: "sess-taint-1",
		Filename:  "web.txt",
		MediaType: "text/plain",
		Metadata:  json.RawMessage(`{"tool_name":"web_fetch","untrusted":true}`),
	})
	if err != nil {
		t.Fatalf("Put: %v", err)
	}

	mod, err := artifactsmod.New(&artifactsmod.Deps{
		Artifacts: store,
		Access:    artifactSessionAccess{db: db, sessions: sessions},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	host := capabilitytest.Host(t)
	broker, err := toolbroker.New(&toolbroker.Options{
		Artifacts:        store,
		HostCapabilities: host,
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	builtinExec, err := harness.NewBrokerExecutor(broker, host)
	if err != nil {
		t.Fatalf("NewBrokerExecutor: %v", err)
	}
	exec, err := harness.NewExecutor(
		"aura",
		"taint-test",
		artifactTaintModelSource{m: &artifactTaintTestModel{artifactID: ref.ID}},
		sessions,
		artifactTaintAllowAllBroker{},
		nil,
		slog.New(slog.DiscardHandler),
		harness.WithBuiltinToolExecutor(builtinExec),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	sawTaint := false
	for ev, err := range exec.Execute(t.Context(), &turn.TurnRequest{
		SessionID:      "sess-taint-1",
		TurnID:         "turn-taint-1",
		AgentID:        "main",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Parts:          []runtimeingress.InputPart{{Text: "inspect artifact"}},
	}) {
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if ev.Kind == turn.EventKindSessionTainted {
			sawTaint = true
		}
	}
	if !sawTaint {
		t.Fatal("reading an untrusted artifact via harness did not emit session.tainted event")
	}
}
