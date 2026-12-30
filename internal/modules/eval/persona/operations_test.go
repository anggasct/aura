package personaeval_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestPersonaOperationsListAndResults(t *testing.T) {
	db := operationtest.OpenDatabase(t, personaeval.Schema())
	reg, err := auraagent.Build(nil, []string{"read_file", "write_file", "list_dir", "exec", "web_fetch", "web_search"}, nil, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	store, err := personaeval.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	svc, err := personaeval.NewService(&personaeval.ServiceDeps{
		Store:   store,
		Catalog: []tools.Definition{{Name: "read_file"}},
		Capturer: func(context.Context, *auraagent.Definition, principal.Class) (personaeval.Capture, error) {
			return personaeval.Capture{}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ops, err := personaeval.NewOperations(&personaeval.OperationDeps{
		Registry:   reg,
		ConfigPath: t.TempDir() + "/config.yaml",
		Service:    svc,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{personaeval.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})
	caller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}

	listRes, err := rig.Registry.Invoke(t.Context(), "persona.list", &operation.Call{Caller: caller, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("persona.list: %v", err)
	}
	var listed struct {
		Rows []struct {
			ID string `json:"id"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(listRes.Data, &listed); err != nil {
		t.Fatalf("decode persona.list: %v", err)
	}
	if len(listed.Rows) != 2 {
		t.Fatalf("persona.list rows = %d, want main and general", len(listed.Rows))
	}

	if _, err := rig.Registry.Invoke(t.Context(), "persona.eval-results", &operation.Call{Caller: caller, Input: json.RawMessage(`{"id":"main"}`)}); err != nil {
		t.Fatalf("persona.eval-results: %v", err)
	}

	if _, err := rig.Registry.Invoke(t.Context(), "persona.eval", &operation.Call{Caller: caller, Input: json.RawMessage(`{"id":"missing"}`)}); !fault.HasCode(err, auraagent.ErrorCodeNotFound) {
		t.Fatalf("persona.eval(missing) = %v, want %s", err, auraagent.ErrorCodeNotFound)
	}
	if _, err := rig.Registry.Invoke(t.Context(), "persona.eval", &operation.Call{Caller: caller, Input: json.RawMessage(`{"id":"main","behavior":true}`)}); !fault.HasCode(err, personaeval.ErrorCodeInvalid) {
		t.Fatalf("persona.eval(behavior unset) = %v, want %s", err, personaeval.ErrorCodeInvalid)
	}
}

func TestPersonaEvalAgentPreEffectRefusalSettlesFailedNotUnknown(t *testing.T) {
	db := operationtest.OpenDatabase(t, personaeval.Schema())
	reg, err := auraagent.Build(nil, []string{"read_file", "write_file", "list_dir", "exec", "web_fetch", "web_search"}, nil, []string{"primary"}, "en")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	store, err := personaeval.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	svc, err := personaeval.NewService(&personaeval.ServiceDeps{
		Store:   store,
		Catalog: []tools.Definition{{Name: "read_file"}},
		Capturer: func(context.Context, *auraagent.Definition, principal.Class) (personaeval.Capture, error) {
			return personaeval.Capture{}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	dir := t.TempDir()
	ops, err := personaeval.NewOperations(&personaeval.OperationDeps{
		Registry:   reg,
		ConfigPath: filepath.Join(dir, "config.yaml"),
		Service:    svc,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:          db,
		Catalogs:    []operation.Catalog{personaeval.Catalog()},
		Bindings:    func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
		AnswerCards: func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) { return true, nil },
	})

	req := operationtest.RequestFor("aura_persona_eval", json.RawMessage(`{"id":"main","behavior":true}`), "eval-pre-1")
	out := rig.Execute(t.Context(), req)
	if out.Class == toolbroker.ResultOK {
		t.Fatal("expected pre-effect refusal for unset evals.behavior")
	}
	unknown, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateUnknown, 10)
	if err != nil {
		t.Fatalf("ListByState(unknown): %v", err)
	}
	if len(unknown) != 0 {
		t.Fatalf("unknown intents = %d, want 0", len(unknown))
	}
	failed, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateFailed, 10)
	if err != nil {
		t.Fatalf("ListByState(failed): %v", err)
	}
	if len(failed) != 1 {
		t.Fatalf("failed intents = %d, want 1", len(failed))
	}

	evalDir := filepath.Join(dir, "evals", "main")
	if err := os.MkdirAll(evalDir, 0o700); err != nil {
		t.Fatalf("mkdir evals: %v", err)
	}
	if err := os.WriteFile(filepath.Join(evalDir, "cases.yaml"), []byte("cases:\n  - name: wrong\n    kind: tool_exposure\n    class: public\n    want: [read_file]\n"), 0o600); err != nil {
		t.Fatalf("write cases.yaml: %v", err)
	}
	failReq := operationtest.RequestFor("aura_persona_eval", json.RawMessage(`{"id":"main"}`), "eval-fail-verdict-1")
	failOut := rig.Execute(t.Context(), failReq)
	if failOut.Class != toolbroker.ResultOK || !strings.Contains(failOut.Output, `"result":"fail"`) {
		t.Fatalf("failing eval verdict = %+v, want ResultOK with result:fail", failOut)
	}
	unknown, err = rig.Executor.Journal().ListByState(t.Context(), effect.StateUnknown, 10)
	if err != nil {
		t.Fatalf("ListByState(unknown): %v", err)
	}
	if len(unknown) != 0 {
		t.Fatalf("unknown intents after failed verdict = %d, want 0", len(unknown))
	}
}
