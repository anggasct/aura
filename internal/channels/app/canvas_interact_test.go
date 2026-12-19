package appchannel_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
)

func TestAppCanvasInteractRouteAndCapabilityGate(t *testing.T) {
	t.Parallel()
	canvasSvc := &fakeCanvasService{
		interactResp: appchannel.CanvasInteractResponse{
			InteractionID: "int_01",
			Panel:         json.RawMessage(`{"id":"pnl_a2ui","schema_version":"a2ui.v1","version":2}`),
			PanelVersion:  2,
			ActionID:      "apply_filters",
			SubmittedTurn: true,
			SessionID:     "app/main/s1",
			Tainted:       true,
			TaintSource:   "canvas_interaction",
		},
	}
	rig := newCanvasTestRig(t, canvasSvc, nil)

	ctx := t.Context()
	devID, token, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/canvas/panels/pnl_a2ui/interact", bytes.NewBufferString(`{"panel_version":2,"action_id":"apply_filters","payload":{"limit":10}}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("interact without capability: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("without CapabilityCanvas status = %d, want 403", resp.StatusCode)
	}

	grantCanvasCapability(t, rig, devID)
	req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/canvas/panels/pnl_a2ui/interact", bytes.NewBufferString(`{"panel_version":2,"action_id":"apply_filters","payload":{"limit":10}}`))
	req2.Header.Set("Authorization", "Bearer "+token)
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Idempotency-Key", "hdr-idem-42")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("interact with capability: %v", err)
	}
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("with CapabilityCanvas status = %d, want 200", resp2.StatusCode)
	}
	if canvasSvc.lastInteract == nil || canvasSvc.lastInteract.IdempotencyKey != "hdr-idem-42" || canvasSvc.lastInteract.PanelVersion != 2 {
		t.Fatalf("unexpected forwarded interact input: %+v", canvasSvc.lastInteract)
	}

	canvasSvc.interactErr = fault.New(canvasErrCode("canvas_version_conflict"), "stale version")
	req3, _ := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/canvas/panels/pnl_a2ui/interact", bytes.NewBufferString(`{"panel_version":1,"action_id":"apply_filters","payload":{}}`))
	req3.Header.Set("Authorization", "Bearer "+token)
	req3.Header.Set("Content-Type", "application/json")
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatalf("interact version conflict: %v", err)
	}
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusConflict {
		t.Fatalf("canvas_version_conflict status = %d, want 409", resp3.StatusCode)
	}

	canvasSvc.interactErr = fault.New(canvasErrCode("tainted_panel_operation_denied"), "tainted op denied")
	req4, _ := http.NewRequestWithContext(ctx, http.MethodPost, rig.server.URL+"/v1/app/canvas/panels/pnl_a2ui/interact", bytes.NewBufferString(`{"panel_version":2,"action_id":"apply_filters","payload":{}}`))
	req4.Header.Set("Authorization", "Bearer "+token)
	req4.Header.Set("Content-Type", "application/json")
	resp4, err := http.DefaultClient.Do(req4)
	if err != nil {
		t.Fatalf("interact tainted denied: %v", err)
	}
	_ = resp4.Body.Close()
	if resp4.StatusCode != http.StatusForbidden {
		t.Fatalf("tainted_panel_operation_denied status = %d, want 403", resp4.StatusCode)
	}
}
