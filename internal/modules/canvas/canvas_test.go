package canvas_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type recordingBroadcaster struct {
	mu     sync.Mutex
	frames []publishedFrame
}

type publishedFrame struct {
	ownerID string
	frame   turn.HubFrame
}

func (b *recordingBroadcaster) Publish(ownerID string, frame *turn.HubFrame) turn.HubFrame {
	b.mu.Lock()
	defer b.mu.Unlock()
	cp := *frame
	b.frames = append(b.frames, publishedFrame{ownerID: ownerID, frame: cp})
	return cp
}

func (b *recordingBroadcaster) snapshot() []publishedFrame {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]publishedFrame, len(b.frames))
	copy(out, b.frames)
	return out
}

type recordingPromptSubmitter struct {
	mu       sync.Mutex
	requests []canvas.PromptTurnRequest
	resolved string
	err      error
}

func (s *recordingPromptSubmitter) SubmitPrompt(_ context.Context, req *canvas.PromptTurnRequest) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return "", s.err
	}
	s.requests = append(s.requests, *req)
	if s.resolved != "" {
		return s.resolved, nil
	}
	if req.SessionID != "" {
		return req.SessionID, nil
	}
	return "app/main/canvas_generated", nil
}

func openCanvasDB(t *testing.T) *canvas.SQLiteStore {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "canvas.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), canvas.Schema())
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := canvas.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	return store
}

func allNineComponents() []canvas.Component {
	cur := 3.0
	tot := 5.0
	return []canvas.Component{
		{
			Type: canvas.ComponentMetricRow,
			MetricItems: []canvas.MetricItem{
				{Label: "Tests", Value: "32/32", Delta: "100%", Tone: canvas.ToneOK},
			},
		},
		{
			Type:    canvas.ComponentProgress,
			Label:   "Build pipeline",
			Current: &cur,
			Total:   &tot,
			Detail:  "Running integration tests",
			Tone:    canvas.ToneNeutral,
		},
		{
			Type:        canvas.ComponentChecklist,
			ID:          "steps",
			Title:       "Steps",
			Interactive: true,
			ChecklistItems: []canvas.ChecklistItem{
				{ID: "s1", Label: "Run static-check", Checked: true, Status: canvas.ChecklistItemStatusDone, Detail: "0 issues"},
				{ID: "s2", Label: "Build APK", Checked: false, Status: canvas.ChecklistItemStatusRunning},
			},
		},
		{
			Type: canvas.ComponentKeyValue,
			KeyValueRows: []canvas.KeyValueRow{
				{Key: "Commit", Value: "10fe2005f", Mono: true, Tone: canvas.ToneNeutral},
			},
		},
		{
			Type:      canvas.ComponentTable,
			Caption:   "Service Health",
			Headers:   []string{"Service", "Status"},
			TableRows: [][]string{{"aura", "ready"}},
		},
		{
			Type:  canvas.ComponentCallout,
			Title: "Heads up",
			Body:  "Live binary restart takes ~3 seconds.",
			Tone:  canvas.ToneWarn,
		},
		{
			Type:     canvas.ComponentText,
			Markdown: "All checks passed.",
		},
		{
			Type: canvas.ComponentDivider,
		},
		{
			Type: canvas.ComponentActions,
			Buttons: []canvas.ActionButton{
				{ID: "deploy", Label: "Deploy Now", Style: canvas.ButtonStylePrimary, ActionType: canvas.ButtonActionPrompt, Prompt: "Proceed with deploying Aura now."},
				{ID: "logs", Label: "View CI", Style: canvas.ButtonStyleSecondary, ActionType: canvas.ButtonActionOpenURL, URL: "https://github.com/anggasct/aura/actions"},
				{ID: "close", Label: "Dismiss", Style: canvas.ButtonStyleSecondary, ActionType: canvas.ButtonActionDismiss},
			},
		},
	}
}

func TestValidateAllNineComponentsAndWireJSONRoundTrip(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 19, 0, 0, 0, time.UTC)
	panel := canvas.Panel{
		ID:         "pnl_deploy_1",
		OwnerID:    principal.OwnerID,
		SessionID:  "app/main/s1",
		AgentID:    "engineer",
		Kind:       canvas.PanelKindPlan,
		Title:      "Release Checklist",
		Subtitle:   "PR #552 rollout",
		Status:     canvas.PanelStatusRunning,
		Pinned:     true,
		Version:    1,
		Components: allNineComponents(),
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	rawComps, err := canvas.ValidatePanel(&panel)
	if err != nil {
		t.Fatalf("ValidatePanel: %v", err)
	}
	if panel.Components[1].Percent == nil || *panel.Components[1].Percent != 60 {
		t.Fatalf("expected auto-derived progress percent=60, got %v", panel.Components[1].Percent)
	}

	var decodedRaw []map[string]any
	if err := json.Unmarshal(rawComps, &decodedRaw); err != nil {
		t.Fatalf("unmarshal raw components: %v", err)
	}
	if len(decodedRaw) != 9 {
		t.Fatalf("expected 9 components, got %d", len(decodedRaw))
	}
	if _, ok := decodedRaw[0]["items"]; !ok {
		t.Fatalf("metric_row missing wire key 'items': %v", decodedRaw[0])
	}
	if _, ok := decodedRaw[2]["items"]; !ok {
		t.Fatalf("checklist missing wire key 'items': %v", decodedRaw[2])
	}
	if _, ok := decodedRaw[3]["rows"]; !ok {
		t.Fatalf("key_value missing wire key 'rows': %v", decodedRaw[3])
	}
	if _, ok := decodedRaw[4]["rows"]; !ok {
		t.Fatalf("table missing wire key 'rows': %v", decodedRaw[4])
	}

	wirePanelBytes, err := json.Marshal(panel)
	if err != nil {
		t.Fatalf("marshal value panel: %v", err)
	}
	var roundTripped canvas.Panel
	if err := json.Unmarshal(wirePanelBytes, &roundTripped); err != nil {
		t.Fatalf("unmarshal panel: %v", err)
	}
	if len(roundTripped.Components) != 9 {
		t.Fatalf("round-trip components len = %d, want 9", len(roundTripped.Components))
	}
	if len(roundTripped.Components[0].MetricItems) != 1 || roundTripped.Components[0].MetricItems[0].Value != "32/32" {
		t.Fatalf("metric_row round-trip mismatch: %+v", roundTripped.Components[0].MetricItems)
	}
	if len(roundTripped.Components[2].ChecklistItems) != 2 || roundTripped.Components[2].ChecklistItems[0].ID != "s1" {
		t.Fatalf("checklist round-trip mismatch: %+v", roundTripped.Components[2].ChecklistItems)
	}
	if len(roundTripped.Components[3].KeyValueRows) != 1 || !roundTripped.Components[3].KeyValueRows[0].Mono {
		t.Fatalf("key_value round-trip mismatch: %+v", roundTripped.Components[3].KeyValueRows)
	}
	if len(roundTripped.Components[4].TableRows) != 1 || roundTripped.Components[4].TableRows[0][0] != "aura" {
		t.Fatalf("table round-trip mismatch: %+v", roundTripped.Components[4].TableRows)
	}
}

func TestValidationFailClosedRejections(t *testing.T) {
	t.Parallel()
	over40 := make([]canvas.Component, 41)
	for i := range over40 {
		over40[i] = canvas.Component{Type: canvas.ComponentDivider}
	}
	badPercent := 101

	cases := []struct {
		name  string
		panel canvas.Panel
	}{
		{
			name: "empty title",
			panel: canvas.Panel{
				OwnerID:    principal.OwnerID,
				Kind:       canvas.PanelKindStatus,
				Title:      "   ",
				Status:     canvas.PanelStatusActive,
				Components: []canvas.Component{{Type: canvas.ComponentDivider}},
			},
		},
		{
			name: "title over 120 runes",
			panel: canvas.Panel{
				OwnerID:    principal.OwnerID,
				Kind:       canvas.PanelKindStatus,
				Title:      strings.Repeat("a", 121),
				Status:     canvas.PanelStatusActive,
				Components: []canvas.Component{{Type: canvas.ComponentDivider}},
			},
		},
		{
			name: "invalid panel id",
			panel: canvas.Panel{
				ID:         "bad id with spaces!",
				OwnerID:    principal.OwnerID,
				Kind:       canvas.PanelKindStatus,
				Title:      "Valid",
				Status:     canvas.PanelStatusActive,
				Components: []canvas.Component{{Type: canvas.ComponentDivider}},
			},
		},
		{
			name: "zero components",
			panel: canvas.Panel{
				OwnerID:    principal.OwnerID,
				Kind:       canvas.PanelKindStatus,
				Title:      "Valid",
				Status:     canvas.PanelStatusActive,
				Components: []canvas.Component{},
			},
		},
		{
			name: "over 40 components",
			panel: canvas.Panel{
				OwnerID:    principal.OwnerID,
				Kind:       canvas.PanelKindStatus,
				Title:      "Valid",
				Status:     canvas.PanelStatusActive,
				Components: over40,
			},
		},
		{
			name: "over 32KiB components payload",
			panel: canvas.Panel{
				OwnerID: principal.OwnerID,
				Kind:    canvas.PanelKindStatus,
				Title:   "Huge",
				Status:  canvas.PanelStatusActive,
				Components: []canvas.Component{
					{Type: canvas.ComponentText, Markdown: strings.Repeat("x", canvas.MaxComponentsBytes+1)},
				},
			},
		},
		{
			name: "unknown component type",
			panel: canvas.Panel{
				OwnerID:    principal.OwnerID,
				Kind:       canvas.PanelKindStatus,
				Title:      "Unknown",
				Status:     canvas.PanelStatusActive,
				Components: []canvas.Component{{Type: "webview"}},
			},
		},
		{
			name: "javascript URL rejected",
			panel: canvas.Panel{
				OwnerID: principal.OwnerID,
				Kind:    canvas.PanelKindStatus,
				Title:   "XSS",
				Status:  canvas.PanelStatusActive,
				Components: []canvas.Component{{
					Type: canvas.ComponentActions,
					Buttons: []canvas.ActionButton{
						{ID: "bad", Label: "Click", ActionType: canvas.ButtonActionOpenURL, URL: "javascript:alert(1)"},
					},
				}},
			},
		},
		{
			name: "file URL rejected",
			panel: canvas.Panel{
				OwnerID: principal.OwnerID,
				Kind:    canvas.PanelKindStatus,
				Title:   "File",
				Status:  canvas.PanelStatusActive,
				Components: []canvas.Component{{
					Type: canvas.ComponentActions,
					Buttons: []canvas.ActionButton{
						{ID: "bad", Label: "Open", ActionType: canvas.ButtonActionOpenURL, URL: "file:///etc/passwd"},
					},
				}},
			},
		},
		{
			name: "duplicate checklist item IDs",
			panel: canvas.Panel{
				OwnerID: principal.OwnerID,
				Kind:    canvas.PanelKindPlan,
				Title:   "Dup Items",
				Status:  canvas.PanelStatusActive,
				Components: []canvas.Component{{
					Type: canvas.ComponentChecklist,
					ID:   "c1",
					ChecklistItems: []canvas.ChecklistItem{
						{ID: "i1", Label: "One"},
						{ID: "i1", Label: "Two"},
					},
				}},
			},
		},
		{
			name: "duplicate checklist IDs",
			panel: canvas.Panel{
				OwnerID: principal.OwnerID,
				Kind:    canvas.PanelKindPlan,
				Title:   "Dup Checklists",
				Status:  canvas.PanelStatusActive,
				Components: []canvas.Component{
					{Type: canvas.ComponentChecklist, ID: "c1", ChecklistItems: []canvas.ChecklistItem{{ID: "i1", Label: "One"}}},
					{Type: canvas.ComponentChecklist, ID: "c1", ChecklistItems: []canvas.ChecklistItem{{ID: "i2", Label: "Two"}}},
				},
			},
		},
		{
			name: "duplicate action button IDs across blocks",
			panel: canvas.Panel{
				OwnerID: principal.OwnerID,
				Kind:    canvas.PanelKindStatus,
				Title:   "Dup Buttons",
				Status:  canvas.PanelStatusActive,
				Components: []canvas.Component{
					{Type: canvas.ComponentActions, Buttons: []canvas.ActionButton{{ID: "b1", Label: "A", ActionType: canvas.ButtonActionDismiss}}},
					{Type: canvas.ComponentActions, Buttons: []canvas.ActionButton{{ID: "b1", Label: "B", ActionType: canvas.ButtonActionDismiss}}},
				},
			},
		},
		{
			name: "progress percent out of range",
			panel: canvas.Panel{
				OwnerID:    principal.OwnerID,
				Kind:       canvas.PanelKindProgress,
				Title:      "Bad Percent",
				Status:     canvas.PanelStatusRunning,
				Components: []canvas.Component{{Type: canvas.ComponentProgress, Label: "Job", Percent: &badPercent}},
			},
		},
		{
			name: "metric_row over 4 items",
			panel: canvas.Panel{
				OwnerID: principal.OwnerID,
				Kind:    canvas.PanelKindDashboard,
				Title:   "Too many metrics",
				Status:  canvas.PanelStatusActive,
				Components: []canvas.Component{{
					Type: canvas.ComponentMetricRow,
					MetricItems: []canvas.MetricItem{
						{Label: "1", Value: "1"},
						{Label: "2", Value: "2"},
						{Label: "3", Value: "3"},
						{Label: "4", Value: "4"},
						{Label: "5", Value: "5"},
					},
				}},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := tc.panel
			_, err := canvas.ValidatePanel(&p)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !fault.HasCode(err, canvas.ErrorCodeInvalidSpec) {
				t.Fatalf("expected %s, got %v", canvas.ErrorCodeInvalidSpec, err)
			}
		})
	}
}

func TestStoreCRUDOrderingFilteringAndToggle(t *testing.T) {
	t.Parallel()
	store := openCanvasDB(t)
	ctx := t.Context()
	t0 := time.Date(2026, 12, 17, 19, 0, 0, 0, time.UTC)

	pGlobal, err := store.Upsert(ctx, &canvas.Panel{
		ID:         "pnl_global",
		OwnerID:    principal.OwnerID,
		SessionID:  "",
		Kind:       canvas.PanelKindDashboard,
		Title:      "Global Status",
		Status:     canvas.PanelStatusActive,
		Pinned:     false,
		Components: []canvas.Component{{Type: canvas.ComponentText, Markdown: "Global"}},
		CreatedAt:  t0,
		UpdatedAt:  t0,
	})
	if err != nil {
		t.Fatalf("Upsert global: %v", err)
	}
	if pGlobal.Version != 1 {
		t.Fatalf("global version = %d, want 1", pGlobal.Version)
	}

	pSessA, err := store.Upsert(ctx, &canvas.Panel{
		ID:         "pnl_s1",
		OwnerID:    principal.OwnerID,
		SessionID:  "app/main/s1",
		Kind:       canvas.PanelKindPlan,
		Title:      "Session 1 Plan",
		Status:     canvas.PanelStatusRunning,
		Pinned:     true,
		Components: allNineComponents(),
		CreatedAt:  t0.Add(time.Minute),
		UpdatedAt:  t0.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("Upsert s1: %v", err)
	}

	if _, err := store.Upsert(ctx, &canvas.Panel{
		ID:         "pnl_s2",
		OwnerID:    principal.OwnerID,
		SessionID:  "app/main/s2",
		Kind:       canvas.PanelKindResult,
		Title:      "Session 2 Result",
		Status:     canvas.PanelStatusSuccess,
		Pinned:     false,
		Components: []canvas.Component{{Type: canvas.ComponentText, Markdown: "Other"}},
		CreatedAt:  t0.Add(2 * time.Minute),
		UpdatedAt:  t0.Add(2 * time.Minute),
	}); err != nil {
		t.Fatalf("Upsert s2: %v", err)
	}

	listS1, err := store.List(ctx, canvas.ListFilter{OwnerID: principal.OwnerID, SessionID: "app/main/s1"})
	if err != nil {
		t.Fatalf("List s1: %v", err)
	}
	if len(listS1) != 2 || listS1[0].ID != "pnl_s1" || listS1[1].ID != "pnl_global" {
		t.Fatalf("List(s1) = %+v, want [pnl_s1 (pinned), pnl_global]", listS1)
	}

	pSessA.Title = "Session 1 Plan v2"
	pSessA.UpdatedAt = t0.Add(3 * time.Minute)
	v2, err := store.Upsert(ctx, &pSessA)
	if err != nil {
		t.Fatalf("Upsert v2: %v", err)
	}
	if v2.Version != 2 || !v2.CreatedAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("v2 version=%d createdAt=%v", v2.Version, v2.CreatedAt)
	}

	toggled, err := store.ToggleChecklistItem(ctx, principal.OwnerID, "pnl_s1", "steps", "s2", true, t0.Add(4*time.Minute))
	if err != nil {
		t.Fatalf("ToggleChecklistItem: %v", err)
	}
	if toggled.Version != 3 {
		t.Fatalf("toggled version = %d, want 3", toggled.Version)
	}
	item := toggled.Components[2].ChecklistItems[1]
	if !item.Checked || item.Status != canvas.ChecklistItemStatusDone {
		t.Fatalf("toggled item = %+v, want checked=true status=done", item)
	}

	if _, err := store.Get(ctx, "other-owner", "pnl_s1"); !fault.HasCode(err, canvas.ErrorCodeForbidden) {
		t.Fatalf("cross-owner Get err = %v, want canvas_forbidden", err)
	}

	dismissed, err := store.Dismiss(ctx, principal.OwnerID, "pnl_s1", t0.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("Dismiss: %v", err)
	}
	if dismissed.Status != canvas.PanelStatusDismissed || dismissed.Version != 4 {
		t.Fatalf("dismissed = %+v", dismissed)
	}
	afterDismiss, err := store.List(ctx, canvas.ListFilter{OwnerID: principal.OwnerID, SessionID: "app/main/s1"})
	if err != nil {
		t.Fatalf("List after dismiss: %v", err)
	}
	if len(afterDismiss) != 1 || afterDismiss[0].ID != "pnl_global" {
		t.Fatalf("afterDismiss = %+v, want [pnl_global]", afterDismiss)
	}
	withDismissed, err := store.List(ctx, canvas.ListFilter{OwnerID: principal.OwnerID, SessionID: "app/main/s1", IncludeDismissed: true})
	if err != nil {
		t.Fatalf("List include dismissed: %v", err)
	}
	if len(withDismissed) != 2 {
		t.Fatalf("withDismissed len = %d, want 2", len(withDismissed))
	}
}

func TestServiceBroadcastAndActions(t *testing.T) {
	t.Parallel()
	store := openCanvasDB(t)
	broadcaster := &recordingBroadcaster{}
	submitter := &recordingPromptSubmitter{resolved: "app/main/s1"}
	now := time.Date(2026, 12, 17, 19, 0, 0, 0, time.UTC)

	svc, err := canvas.NewService(&canvas.ServiceDeps{
		Store:       store,
		Broadcaster: broadcaster,
		Turns:       submitter,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	panel, err := svc.Present(t.Context(), &canvas.PresentInput{
		OwnerID:    principal.OwnerID,
		SessionID:  "app/main/s1",
		AgentID:    "engineer",
		Kind:       canvas.PanelKindPlan,
		Title:      "Rollout",
		Status:     canvas.PanelStatusRunning,
		Pinned:     true,
		Components: allNineComponents(),
	})
	if err != nil {
		t.Fatalf("Present: %v", err)
	}
	if !strings.HasPrefix(panel.ID, "pnl_") {
		t.Fatalf("auto panel id = %q, want pnl_*", panel.ID)
	}

	resToggle, err := svc.HandleAction(t.Context(), principal.OwnerID, panel.ID, &canvas.ActionRequest{
		ActionType:  canvas.ActionToggleChecklist,
		ChecklistID: "steps",
		ItemID:      "s2",
		Checked:     true,
	})
	if err != nil {
		t.Fatalf("HandleAction toggle: %v", err)
	}
	if resToggle.SubmittedTurn || resToggle.Panel.Version != 2 {
		t.Fatalf("toggle result = %+v", resToggle)
	}

	if _, err := svc.HandleAction(t.Context(), principal.OwnerID, panel.ID, &canvas.ActionRequest{
		ActionType: canvas.ActionPrompt,
		ButtonID:   "nonexistent",
	}); !fault.HasCode(err, canvas.ErrorCodeNotFound) {
		t.Fatalf("unknown button prompt err = %v, want canvas_not_found", err)
	}
	if _, err := svc.HandleAction(t.Context(), principal.OwnerID, panel.ID, &canvas.ActionRequest{
		ActionType: canvas.ActionPrompt,
		ButtonID:   "logs",
	}); !fault.HasCode(err, canvas.ErrorCodeInvalidSpec) {
		t.Fatalf("non-prompt button err = %v, want canvas_invalid_spec", err)
	}

	resPrompt, err := svc.HandleAction(t.Context(), principal.OwnerID, panel.ID, &canvas.ActionRequest{
		ActionType: canvas.ActionPrompt,
		ButtonID:   "deploy",
	})
	if err != nil {
		t.Fatalf("HandleAction prompt: %v", err)
	}
	if !resPrompt.SubmittedTurn || resPrompt.SessionID != "app/main/s1" {
		t.Fatalf("prompt result = %+v", resPrompt)
	}
	if len(submitter.requests) != 1 || submitter.requests[0].Prompt != "Proceed with deploying Aura now." || submitter.requests[0].AgentID != "engineer" {
		t.Fatalf("submitted prompt requests = %+v", submitter.requests)
	}

	resDismiss, err := svc.HandleAction(t.Context(), principal.OwnerID, panel.ID, &canvas.ActionRequest{
		ActionType: canvas.ActionDismiss,
	})
	if err != nil {
		t.Fatalf("HandleAction dismiss: %v", err)
	}
	if resDismiss.Panel.Status != canvas.PanelStatusDismissed || resDismiss.Panel.Version != 3 {
		t.Fatalf("dismiss result = %+v", resDismiss)
	}

	frames := broadcaster.snapshot()
	if len(frames) != 3 {
		t.Fatalf("published frames = %d, want 3", len(frames))
	}
	if frames[0].frame.Stream != turn.HubStreamCanvas || frames[0].frame.Type != canvas.FrameTypePanelUpserted {
		t.Fatalf("frame[0] = %+v", frames[0])
	}
	if frames[1].frame.Type != canvas.FrameTypePanelUpserted {
		t.Fatalf("frame[1] = %+v", frames[1])
	}
	if frames[2].frame.Type != canvas.FrameTypePanelDismissed {
		t.Fatalf("frame[2] = %+v", frames[2])
	}
	var dismissedPayload struct {
		PanelID   string `json:"panel_id"`
		SessionID string `json:"session_id"`
		Version   int64  `json:"version"`
	}
	if err := json.Unmarshal(frames[2].frame.Payload, &dismissedPayload); err != nil {
		t.Fatalf("unmarshal dismissed payload: %v", err)
	}
	if dismissedPayload.PanelID != panel.ID || dismissedPayload.Version != 3 {
		t.Fatalf("dismissed payload = %+v", dismissedPayload)
	}
}

func TestOperationsCatalogAndBindings(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, canvas.Schema())
	broadcaster := &recordingBroadcaster{}
	mod, err := canvas.New(&canvas.ModuleDeps{
		DB:          db,
		Broadcaster: broadcaster,
	})
	if err != nil {
		t.Fatalf("canvas.New: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{canvas.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return mod.Bindings()
		},
	})

	ownerCall := func(input string) *operation.Call {
		return &operation.Call{
			Caller: operation.Caller{
				Surface:     operation.SurfaceChat,
				PrincipalID: principal.OwnerID,
				Class:       principal.ClassOwner,
				SessionID:   "app/main/s1",
				AgentID:     "main",
				Direct:      true,
			},
			Input: json.RawMessage(input),
		}
	}

	presentRes, err := rig.Registry.Invoke(t.Context(), "canvas.present", ownerCall(`{
		"panel_id":"pnl_ops_1",
		"title":"Deploy Status",
		"kind":"plan",
		"status":"running",
		"pinned":true,
		"components":[
			{"type":"checklist","id":"c1","interactive":true,"items":[{"id":"i1","label":"Build","checked":false,"status":"todo"}]}
		]
	}`))
	if err != nil {
		t.Fatalf("canvas.present: %v", err)
	}
	var presentOut map[string]any
	if err := json.Unmarshal(presentRes.Data, &presentOut); err != nil {
		t.Fatalf("unmarshal presentOut: %v", err)
	}
	if presentOut["id"] != "pnl_ops_1" || presentOut["version"] != float64(1) {
		t.Fatalf("presentOut = %+v", presentOut)
	}

	updateRes, err := rig.Registry.Invoke(t.Context(), "canvas.update", ownerCall(`{
		"panel_id":"pnl_ops_1",
		"status":"success",
		"checklist_updates":[{"checklist_id":"c1","item_id":"i1","checked":true,"detail":"done"}]
	}`))
	if err != nil {
		t.Fatalf("canvas.update: %v", err)
	}
	var updateOut map[string]any
	if err := json.Unmarshal(updateRes.Data, &updateOut); err != nil {
		t.Fatalf("unmarshal updateOut: %v", err)
	}
	if updateOut["status"] != "success" || updateOut["version"] != float64(2) {
		t.Fatalf("updateOut = %+v", updateOut)
	}

	listRes, err := rig.Registry.Invoke(t.Context(), "canvas.list", ownerCall(`{"session_id":"app/main/s1"}`))
	if err != nil {
		t.Fatalf("canvas.list: %v", err)
	}
	var listOut struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(listRes.Data, &listOut); err != nil {
		t.Fatalf("unmarshal listOut: %v", err)
	}
	if len(listOut.Rows) != 1 || listOut.Rows[0]["id"] != "pnl_ops_1" {
		t.Fatalf("listOut = %+v", listOut)
	}

	dismissRes, err := rig.Registry.Invoke(t.Context(), "canvas.dismiss", ownerCall(`{"panel_id":"pnl_ops_1"}`))
	if err != nil {
		t.Fatalf("canvas.dismiss: %v", err)
	}
	var dismissOut map[string]any
	if err := json.Unmarshal(dismissRes.Data, &dismissOut); err != nil {
		t.Fatalf("unmarshal dismissOut: %v", err)
	}
	if dismissOut["status"] != "dismissed" || dismissOut["version"] != float64(3) {
		t.Fatalf("dismissOut = %+v", dismissOut)
	}

	if frames := broadcaster.snapshot(); len(frames) != 3 {
		t.Fatalf("broadcaster frames = %d, want 3", len(frames))
	}

	guestCall := &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceChat,
			PrincipalID: "trusted-1",
			Class:       principal.ClassTrusted,
			Direct:      true,
		},
		Input: json.RawMessage(`{}`),
	}
	if _, err := rig.Registry.Invoke(t.Context(), "canvas.list", guestCall); err == nil {
		t.Fatal("expected non-owner canvas.list to be denied")
	}
}
