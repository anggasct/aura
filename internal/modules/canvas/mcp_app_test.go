package canvas_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubMCPAppProvider struct {
	res canvas.MCPAppResource
	err error
}

func (p *stubMCPAppProvider) ReadUIResource(_ context.Context, _, _ string) (canvas.MCPAppResource, error) {
	if p.err != nil {
		return canvas.MCPAppResource{}, p.err
	}
	return p.res, nil
}

func TestPresentMCPAppRequiresAllowUIAndTrust(t *testing.T) {
	ctx := t.Context()

	disabledCfg := canvas.DefaultConfig()
	disabledCfg.MCPAppsEnabled = false
	svcDisabled, _ := openCanvasInteractService(t, &recordingTurnSubmitter{}, nil, &stubMCPAppProvider{
		res: canvas.MCPAppResource{ServerName: "demo", URI: "ui://demo/widget", HTML: "<div>ok</div>"},
	}, &disabledCfg)

	if _, err := svcDisabled.PresentMCPApp(ctx, &canvas.PresentMCPAppInput{
		OwnerID:     "owner",
		SessionID:   "sess_1",
		Title:       "MCP Widget",
		MCPServer:   "demo",
		ResourceURI: "ui://demo/widget",
	}); !fault.HasCode(err, canvas.ErrorCodeForbidden) {
		t.Fatalf("expected forbidden when mcp_apps_enabled=false, got %v", err)
	}

	enabledCfg := canvas.DefaultConfig()
	enabledCfg.MCPAppsEnabled = true
	svcDenied, _ := openCanvasInteractService(t, &recordingTurnSubmitter{}, nil, &stubMCPAppProvider{
		err: fault.New(canvas.ErrorCodeForbidden, "server does not allow ui or lacks approved trust"),
	}, &enabledCfg)

	if _, err := svcDenied.PresentMCPApp(ctx, &canvas.PresentMCPAppInput{
		OwnerID:     "owner",
		SessionID:   "sess_1",
		Title:       "MCP Widget",
		MCPServer:   "untrusted_srv",
		ResourceURI: "ui://untrusted/widget",
	}); !fault.HasCode(err, canvas.ErrorCodeForbidden) {
		t.Fatalf("expected forbidden when allow_ui/trust denied, got %v", err)
	}
}

func TestMCPAppSanitizerEmitsNonceCSPAndStripsExternalScripts(t *testing.T) {
	rawHTML := `<html><head>
		<script src="https://evil.example/steal.js"></script>
		<link rel="stylesheet" href="https://evil.example/a.css">
		<meta http-equiv="refresh" content="0;url=https://evil.example">
	</head><body>
		<iframe src="https://evil.example/frame"></iframe>
		<object data="https://evil.example/obj"></object>
		<a href="javascript:alert(1)">click</a>
		<script>window.auraReady = true;</script>
	</body></html>`

	desc, err := canvas.SanitizeMCPAppHTML("demo", "ui://demo/app", rawHTML, []string{"submit_filter", "approve_tool"}, 262144)
	if err != nil {
		t.Fatalf("SanitizeMCPAppHTML: %v", err)
	}
	if desc.Sandbox != "allow-scripts" {
		t.Fatalf("sandbox = %q, want allow-scripts", desc.Sandbox)
	}
	if len(desc.CSPNonce) != 32 || len(desc.BridgeNonce) != 32 {
		t.Fatalf("expected 128-bit hex nonces, got csp=%d bridge=%d", len(desc.CSPNonce), len(desc.BridgeNonce))
	}
	wantCSP := "script-src 'nonce-" + desc.CSPNonce + "'"
	if !strings.Contains(desc.CSP, wantCSP) || !strings.Contains(desc.CSP, "connect-src 'none'") {
		t.Fatalf("unexpected CSP: %q", desc.CSP)
	}
	if strings.Contains(desc.HTML, "steal.js") || strings.Contains(desc.HTML, "<iframe") || strings.Contains(desc.HTML, "<object") {
		t.Fatalf("sanitizer failed to strip dangerous tags: %s", desc.HTML)
	}
	if !strings.Contains(desc.HTML, `nonce="`+desc.CSPNonce+`"`) {
		t.Fatalf("inline script missing ephemeral nonce: %s", desc.HTML)
	}
	if len(desc.AllowedActions) != 1 || desc.AllowedActions[0] != "submit_filter" {
		t.Fatalf("expected reserved action stripped from allowed_actions, got %v", desc.AllowedActions)
	}

	nestedBypass := `<div><scr<script src="https://evil.example/a.js"></script>ipt src="https://evil.example/b.js"></script><meta http-equiv="content-security-policy" content="default-src *"></div>`
	bypassDesc, err := canvas.SanitizeMCPAppHTML("demo", "ui://demo/nested", nestedBypass, nil, 262144)
	if err != nil {
		t.Fatalf("SanitizeMCPAppHTML nested: %v", err)
	}
	if strings.Contains(bypassDesc.HTML, "evil.example/a.js") || strings.Contains(bypassDesc.HTML, "content-security-policy") {
		t.Fatalf("AST sanitizer leaked dangerous tag: %s", bypassDesc.HTML)
	}
	if strings.Contains(bypassDesc.HTML, `src="https://evil.example/b.js"`) && strings.Contains(bypassDesc.HTML, bypassDesc.CSPNonce) {
		t.Fatalf("AST sanitizer stamped CSP nonce onto external script: %s", bypassDesc.HTML)
	}

	if _, err := canvas.SanitizeMCPAppHTML("demo", "ui://demo/big", strings.Repeat("x", 2048), nil, 1024); !fault.HasCode(err, canvas.ErrorCodeInvalidSpec) {
		t.Fatalf("expected max html bytes enforcement, got %v", err)
	}
}

func TestMCPAppBridgeForcesTaintSourceMCPApp(t *testing.T) {
	ctx := t.Context()
	turns := &recordingTurnSubmitter{}
	cfg := canvas.DefaultConfig()
	cfg.MCPAppsEnabled = true
	svc, _ := openCanvasInteractService(t, turns, nil, &stubMCPAppProvider{
		res: canvas.MCPAppResource{
			ServerName:     "analytics",
			URI:            "ui://analytics/chart",
			HTML:           "<div><script>console.log('hi')</script></div>",
			AllowedActions: []string{"drilldown"},
		},
	}, &cfg)

	panel, err := svc.PresentMCPApp(ctx, &canvas.PresentMCPAppInput{
		OwnerID:     "owner",
		SessionID:   "sess_1",
		Title:       "Analytics Widget",
		MCPServer:   "analytics",
		ResourceURI: "ui://analytics/chart",
	})
	if err != nil {
		t.Fatalf("PresentMCPApp: %v", err)
	}
	if !panel.Tainted || panel.SchemaVersion != canvas.SchemaVersionMCPApp || panel.MCPApp == nil || len(panel.Blueprint) != 0 {
		t.Fatalf("expected tainted mcp_app.v1 panel without duplicate blueprint, got %+v", panel)
	}

	if _, err := svc.Interact(ctx, "owner", panel.ID, &canvas.InteractRequest{
		PanelVersion: panel.Version,
		ActionID:     "drilldown",
		Payload:      json.RawMessage(`{"bucket":"q4"}`),
	}); !fault.HasCode(err, canvas.ErrorCodeForbidden) {
		t.Fatalf("expected forbidden when bridge_nonce is omitted, got %v", err)
	}

	if _, err := svc.Interact(ctx, "owner", panel.ID, &canvas.InteractRequest{
		PanelVersion: panel.Version,
		ActionID:     "drilldown",
		OperationID:  "status.read",
		Payload:      json.RawMessage(`{"bucket":"q4"}`),
	}); !fault.HasCode(err, canvas.ErrorCodeTaintedOpDenied) {
		t.Fatalf("expected tainted_panel_operation_denied on mcp_app operation_id, got %v", err)
	}

	if _, err := svc.Interact(ctx, "owner", panel.ID, &canvas.InteractRequest{
		PanelVersion: panel.Version,
		ActionID:     "drilldown",
		BridgeNonce:  "wrong-nonce",
		Payload:      json.RawMessage(`{"bucket":"q4"}`),
	}); !fault.HasCode(err, canvas.ErrorCodeForbidden) {
		t.Fatalf("expected forbidden on invalid bridge_nonce, got %v", err)
	}

	res, err := svc.Interact(ctx, "owner", panel.ID, &canvas.InteractRequest{
		PanelVersion: panel.Version,
		ActionID:     "drilldown",
		BridgeNonce:  panel.MCPApp.BridgeNonce,
		Payload:      json.RawMessage(`{"bucket":"q4"}`),
	})
	if err != nil {
		t.Fatalf("Interact mcp_app: %v", err)
	}
	if !res.Tainted || res.TaintSource != turn.TaintSourceMCPApp || !res.SubmittedTurn {
		t.Fatalf("expected TaintSourceMCPApp turn submission, got %+v", res)
	}
	if len(turns.reqs) != 1 || turns.reqs[0].InputTaintSource != turn.TaintSourceMCPApp {
		t.Fatalf("turn submitter missing TaintSourceMCPApp: %+v", turns.reqs)
	}
}
