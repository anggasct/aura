package canvas_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type recordingTurnSubmitter struct {
	reqs []canvas.PromptTurnRequest
}

func (r *recordingTurnSubmitter) SubmitPrompt(_ context.Context, req *canvas.PromptTurnRequest) (string, error) {
	if req != nil {
		r.reqs = append(r.reqs, *req)
	}
	if req != nil && req.SessionID != "" {
		return req.SessionID, nil
	}
	return "sess_default", nil
}

type stubOperationInspector struct {
	policies map[string]canvas.OperationPolicy
	executed []string
}

func (s *stubOperationInspector) InspectOperation(operationID string) canvas.OperationPolicy {
	return s.policies[operationID]
}

func (s *stubOperationInspector) ExecuteChatOperation(_ context.Context, _, _, _, operationID string, _ json.RawMessage) (json.RawMessage, error) {
	s.executed = append(s.executed, operationID)
	return json.RawMessage(`{"ok":true}`), nil
}

type interactBroadcaster struct {
	frames []turn.HubFrame
}

func (b *interactBroadcaster) Publish(_ string, frame *turn.HubFrame) turn.HubFrame {
	if frame != nil {
		b.frames = append(b.frames, *frame)
		return *frame
	}
	return turn.HubFrame{}
}

func openCanvasInteractService(t *testing.T, turns canvas.TurnSubmitter, ops canvas.OperationInspector, mcpApps canvas.MCPAppProvider, cfg *canvas.Config) (*canvas.Service, *interactBroadcaster) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "canvas.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), canvas.Schema(), operation.Schema())
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	bc := &interactBroadcaster{}
	svc, err := canvas.NewService(&canvas.ServiceDeps{
		Store:       store,
		Config:      cfg,
		Broadcaster: bc,
		Turns:       turns,
		Operations:  ops,
		MCPApps:     mcpApps,
		Now:         func() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, bc
}

func sampleA2UIFormBlueprint(opID string) json.RawMessage {
	opField := ""
	if opID != "" {
		opField = `,"operation_id":"` + opID + `"`
	}
	return json.RawMessage(`{
		"schema_version": "a2ui.v1",
		"root": {
			"type": "form",
			"action_id": "apply_settings",
			"submit_label": "Apply"` + opField + `,
			"callback_schema": {
				"type": "object",
				"properties": {
					"limit": {"type": "integer", "minimum": 1, "maximum": 100}
				},
				"required": ["limit"]
			},
			"children": [
				{"type": "input", "name": "limit", "label": "Limit", "input_kind": "number"}
			]
		}
	}`)
}

func TestServiceInteractValidationAndTaint(t *testing.T) {
	turns := &recordingTurnSubmitter{}
	svc, bc := openCanvasInteractService(t, turns, nil, nil, nil)
	ctx := t.Context()

	panel, err := svc.PresentA2UI(ctx, &canvas.PresentA2UIInput{
		OwnerID:   "owner",
		SessionID: "sess_1",
		Title:     "Tuning Controls",
		Blueprint: sampleA2UIFormBlueprint(""),
	})
	if err != nil {
		t.Fatalf("PresentA2UI: %v", err)
	}

	if _, err := svc.Interact(ctx, "owner", panel.ID, &canvas.InteractRequest{
		PanelVersion: panel.Version,
		ActionID:     "apply_settings",
		Payload:      json.RawMessage(`{"limit": 500}`),
	}); !fault.HasCode(err, canvas.ErrorCodeInvalidSpec) {
		t.Fatalf("expected schema validation failure, got %v", err)
	}

	res, err := svc.Interact(ctx, "owner", panel.ID, &canvas.InteractRequest{
		PanelVersion: panel.Version,
		ActionID:     "apply_settings",
		Payload:      json.RawMessage(`{"limit": 42}`),
	})
	if err != nil {
		t.Fatalf("Interact valid: %v", err)
	}
	if !res.SubmittedTurn || !res.Tainted || res.TaintSource != turn.TaintSourceCanvasInteraction {
		t.Fatalf("expected tainted turn with TaintSourceCanvasInteraction, got %+v", res)
	}
	if len(turns.reqs) != 1 || !turns.reqs[0].InputTainted || turns.reqs[0].InputTaintSource != turn.TaintSourceCanvasInteraction {
		t.Fatalf("turn submitter did not receive taint metadata: %+v", turns.reqs)
	}
	foundRecorded := false
	for _, f := range bc.frames {
		if f.Type == canvas.FrameTypeInteractionRecorded {
			foundRecorded = true
		}
	}
	if !foundRecorded {
		t.Fatalf("expected canvas.interaction.recorded broadcast frame")
	}
}

func TestServiceInteractOptimisticVersionAndIdempotency(t *testing.T) {
	turns := &recordingTurnSubmitter{}
	svc, _ := openCanvasInteractService(t, turns, nil, nil, nil)
	ctx := t.Context()

	panel, err := svc.PresentA2UI(ctx, &canvas.PresentA2UIInput{
		OwnerID:   "owner",
		SessionID: "sess_1",
		Title:     "Versioned Panel",
		Blueprint: sampleA2UIFormBlueprint(""),
	})
	if err != nil {
		t.Fatalf("PresentA2UI: %v", err)
	}

	if _, err := svc.Interact(ctx, "owner", panel.ID, &canvas.InteractRequest{
		PanelVersion: panel.Version + 1,
		ActionID:     "apply_settings",
		Payload:      json.RawMessage(`{"limit": 10}`),
	}); !fault.HasCode(err, canvas.ErrorCodeVersionConflict) {
		t.Fatalf("expected canvas_version_conflict, got %v", err)
	}

	first, err := svc.Interact(ctx, "owner", panel.ID, &canvas.InteractRequest{
		PanelVersion:   panel.Version,
		ActionID:       "apply_settings",
		Payload:        json.RawMessage(`{"limit": 10}`),
		IdempotencyKey: "idem-key-1",
	})
	if err != nil {
		t.Fatalf("first Interact: %v", err)
	}
	second, err := svc.Interact(ctx, "owner", panel.ID, &canvas.InteractRequest{
		PanelVersion:   panel.Version,
		ActionID:       "apply_settings",
		Payload:        json.RawMessage(`{"limit": 10}`),
		IdempotencyKey: "idem-key-1",
	})
	if err != nil {
		t.Fatalf("second Interact: %v", err)
	}
	if first.InteractionID != second.InteractionID || len(turns.reqs) != 1 {
		t.Fatalf("expected idempotent replay without second turn, got %s vs %s (turns=%d)", first.InteractionID, second.InteractionID, len(turns.reqs))
	}

	if _, err := svc.Interact(ctx, "owner", panel.ID, &canvas.InteractRequest{
		PanelVersion:   panel.Version,
		ActionID:       "apply_settings",
		Payload:        json.RawMessage(`{"limit": 20}`),
		IdempotencyKey: "idem-key-1",
	}); !fault.HasCode(err, canvas.ErrorCodeIdempotencyConflict) {
		t.Fatalf("expected idempotency_conflict on digest mismatch, got %v", err)
	}
}

func TestServiceInteractBlocksTaintedAndHighRiskOperationBypass(t *testing.T) {
	turns := &recordingTurnSubmitter{}
	ops := &stubOperationInspector{
		policies: map[string]canvas.OperationPolicy{
			"security.rotate": {Exists: true, ExposedOnChat: true, RequiresUnlock: true},
			"status.read":     {Exists: true, ExposedOnChat: true, RequiresUnlock: false},
		},
	}
	svc, _ := openCanvasInteractService(t, turns, ops, nil, nil)
	ctx := t.Context()

	taintedPanel, err := svc.PresentA2UI(ctx, &canvas.PresentA2UIInput{
		OwnerID:   "owner",
		SessionID: "sess_1",
		Title:     "Tainted Panel",
		Tainted:   true,
		Blueprint: sampleA2UIFormBlueprint("status.read"),
	})
	if err != nil {
		t.Fatalf("PresentA2UI tainted: %v", err)
	}
	if _, err := svc.Interact(ctx, "owner", taintedPanel.ID, &canvas.InteractRequest{
		PanelVersion: taintedPanel.Version,
		ActionID:     "apply_settings",
		Payload:      json.RawMessage(`{"limit": 5}`),
	}); !fault.HasCode(err, canvas.ErrorCodeTaintedOpDenied) {
		t.Fatalf("expected tainted_panel_operation_denied, got %v", err)
	}
	if len(ops.executed) != 0 {
		t.Fatalf("tainted panel must never execute direct operation")
	}

	highRiskPanel, err := svc.PresentA2UI(ctx, &canvas.PresentA2UIInput{
		OwnerID:   "owner",
		SessionID: "sess_1",
		Title:     "Untainted High Risk",
		Tainted:   false,
		Blueprint: sampleA2UIFormBlueprint("security.rotate"),
	})
	if err != nil {
		t.Fatalf("PresentA2UI high risk: %v", err)
	}
	res, err := svc.Interact(ctx, "owner", highRiskPanel.ID, &canvas.InteractRequest{
		PanelVersion: highRiskPanel.Version,
		ActionID:     "apply_settings",
		Payload:      json.RawMessage(`{"limit": 7}`),
	})
	if err != nil {
		t.Fatalf("Interact high risk: %v", err)
	}
	if !res.UnlockRequired || res.OperationID != "security.rotate" || len(ops.executed) != 0 {
		t.Fatalf("expected unlock_required handoff without direct execution, got %+v (executed=%v)", res, ops.executed)
	}

	plainPanel, err := svc.PresentA2UI(ctx, &canvas.PresentA2UIInput{
		OwnerID:   "owner",
		SessionID: "sess_1",
		Title:     "No Op Panel",
		Tainted:   false,
		Blueprint: sampleA2UIFormBlueprint(""),
	})
	if err != nil {
		t.Fatalf("PresentA2UI plain: %v", err)
	}
	if _, err := svc.Interact(ctx, "owner", plainPanel.ID, &canvas.InteractRequest{
		PanelVersion: plainPanel.Version,
		ActionID:     "apply_settings",
		OperationID:  "status.read",
		Payload:      json.RawMessage(`{"limit": 7}`),
	}); !fault.HasCode(err, canvas.ErrorCodeForbidden) {
		t.Fatalf("expected undeclared req.OperationID rejection, got %v", err)
	}
}

func TestPresentA2UIPropagatesCallerTaintAndConcurrentIdempotency(t *testing.T) {
	ctx := t.Context()
	turns := &recordingTurnSubmitter{}
	opsInspector := &stubOperationInspector{
		policies: map[string]canvas.OperationPolicy{
			"status.read": {Exists: true, ExposedOnChat: true, RequiresUnlock: false},
		},
	}
	db := operationtest.OpenDatabase(t, canvas.Schema())
	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	svc, err := canvas.NewService(&canvas.ServiceDeps{
		Store:      store,
		Turns:      turns,
		Operations: opsInspector,
		Now:        func() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	canvasOps, err := canvas.NewOperations(svc)
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{canvas.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return canvasOps.Bindings() },
	})
	res, err := rig.Registry.Invoke(ctx, "canvas.present-a2ui", &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceChat,
			PrincipalID: "owner",
			Class:       principal.ClassOwner,
			SessionID:   "sess_tainted",
			AgentID:     "main",
			Direct:      true,
			Tainted:     true,
		},
		Input: json.RawMessage(`{"panel_id":"pnl_from_tainted","title":"Tainted Form","blueprint":` + string(sampleA2UIFormBlueprint("status.read")) + `}`),
	})
	if err != nil {
		t.Fatalf("present-a2ui from tainted caller: %v", err)
	}
	var out struct {
		ID      string `json:"id"`
		Tainted bool   `json:"tainted"`
		Version int64  `json:"version"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("decode present-a2ui output: %v", err)
	}
	if !out.Tainted {
		t.Fatalf("expected tainted=true when presented by tainted caller")
	}
	if _, err := svc.Interact(ctx, "owner", out.ID, &canvas.InteractRequest{
		PanelVersion: out.Version,
		ActionID:     "apply_settings",
		Payload:      json.RawMessage(`{"limit": 10}`),
	}); !fault.HasCode(err, canvas.ErrorCodeTaintedOpDenied) {
		t.Fatalf("expected tainted_panel_operation_denied for tainted-caller panel, got %v", err)
	}

	cleanPanel, err := svc.PresentA2UI(ctx, &canvas.PresentA2UIInput{
		OwnerID:   "owner",
		SessionID: "sess_conc",
		Title:     "Concurrent Idempotency",
		Blueprint: sampleA2UIFormBlueprint(""),
	})
	if err != nil {
		t.Fatalf("PresentA2UI concurrent: %v", err)
	}
	var wg sync.WaitGroup
	ids := make([]string, 4)
	errs := make([]error, 4)
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r, iErr := svc.Interact(ctx, "owner", cleanPanel.ID, &canvas.InteractRequest{
				PanelVersion:   cleanPanel.Version,
				ActionID:       "apply_settings",
				Payload:        json.RawMessage(`{"limit": 15}`),
				IdempotencyKey: "concurrent-key-1",
			})
			ids[idx] = r.InteractionID
			errs[idx] = iErr
		}(i)
	}
	wg.Wait()
	for i := range 4 {
		if errs[i] != nil {
			t.Fatalf("concurrent interact[%d] failed: %v", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Fatalf("expected identical cached interaction id, got %q vs %q", ids[i], ids[0])
		}
	}
	if len(turns.reqs) != 1 {
		t.Fatalf("expected exactly 1 submitted turn under concurrent idempotency, got %d", len(turns.reqs))
	}
}
