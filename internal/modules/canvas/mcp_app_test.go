package canvas_test

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/net/html"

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
	parsedBypass, err := html.Parse(strings.NewReader(bypassDesc.HTML))
	if err != nil {
		t.Fatalf("parse sanitized nested bypass html: %v", err)
	}
	var walkScripts func(*html.Node)
	walkScripts = func(n *html.Node) {
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, "script") {
			for _, attr := range n.Attr {
				if strings.EqualFold(attr.Key, "src") {
					t.Fatalf("AST sanitizer kept external script src=%q: %s", attr.Val, bypassDesc.HTML)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walkScripts(c)
		}
	}
	walkScripts(parsedBypass)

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

func TestMCPAppBootstrapInjectsBridgeNonceInDocumentHeadAndFragment(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		rawHTML        string
		allowedActions []string
		expectDoc      bool
	}{
		{
			name:           "full doctype document injects bootstrap first in head",
			rawHTML:        `<!DOCTYPE html><html lang="en"><head><title>Widget</title><style>body{margin:0}</style></head><body><button data-aura-mcp-bridge="1">Run</button><script data-aura-mcp-bridge="1">window.appReady=true;</script></body></html>`,
			allowedActions: []string{"drilldown", "approve_tool", `safe</script><script>alert(1)`},
			expectDoc:      true,
		},
		{
			name:           "html document without explicit head synthesizes head for bootstrap",
			rawHTML:        `<html><body><main><script>window.noHead=true;</script></main></body></html>`,
			allowedActions: []string{"filter"},
			expectDoc:      true,
		},
		{
			name:           "html fragment prepends bootstrap before app script",
			rawHTML:        `<div class="panel"><button>Go</button><script>window.fragReady=true;</script></div>`,
			allowedActions: []string{"apply"},
			expectDoc:      false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			desc, err := canvas.SanitizeMCPAppHTML("demo", "ui://demo/widget", tc.rawHTML, tc.allowedActions, 262144)
			if err != nil {
				t.Fatalf("SanitizeMCPAppHTML: %v", err)
			}

			expectedTag := `<script nonce="` + desc.CSPNonce + `" ` + canvas.MCPAppBridgeMarkerAttr + `="` + canvas.MCPAppBridgeMarkerValue + `">`
			if !strings.Contains(desc.HTML, expectedTag) {
				t.Fatalf("expected CSP-nonced bootstrap tag %q in %s", expectedTag, desc.HTML)
			}
			if !strings.Contains(desc.HTML, desc.BridgeNonce) {
				t.Fatalf("expected bridge_nonce %q in bootstrap script: %s", desc.BridgeNonce, desc.HTML)
			}
			if !strings.Contains(desc.HTML, "__AURA_MCP_BRIDGE__") {
				t.Fatalf("expected __AURA_MCP_BRIDGE__ bootstrap in %s", desc.HTML)
			}
			if strings.Count(desc.HTML, canvas.MCPAppBridgeMarkerAttr+`="`) != 1 {
				t.Fatalf("expected untrusted bridge markers stripped and exactly one trusted bootstrap marker: %s", desc.HTML)
			}
			if strings.Contains(desc.HTML, `safe</script>`) {
				t.Fatalf("expected </script> escaped in allowedActions payload: %s", desc.HTML)
			}

			doc, err := html.Parse(strings.NewReader(desc.HTML))
			if err != nil {
				t.Fatalf("html.Parse rendered output: %v", err)
			}
			var scripts []*html.Node
			var headNode *html.Node
			var htmlCount int
			var walk func(*html.Node)
			walk = func(n *html.Node) {
				if n.Type == html.ElementNode {
					switch strings.ToLower(n.Data) {
					case "html":
						htmlCount++
					case "head":
						if headNode == nil {
							headNode = n
						}
					case "script":
						scripts = append(scripts, n)
					}
				}
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					walk(c)
				}
			}
			walk(doc)

			if htmlCount != 1 {
				t.Fatalf("expected single <html> element, got %d in %s", htmlCount, desc.HTML)
			}
			if len(scripts) < 2 {
				t.Fatalf("expected bootstrap + app script, got %d", len(scripts))
			}
			firstScript := scripts[0]
			var hasCSPNonce, hasBridgeMarker bool
			for _, attr := range firstScript.Attr {
				if attr.Key == "nonce" && attr.Val == desc.CSPNonce {
					hasCSPNonce = true
				}
				if attr.Key == canvas.MCPAppBridgeMarkerAttr && attr.Val == canvas.MCPAppBridgeMarkerValue {
					hasBridgeMarker = true
				}
			}
			if !hasCSPNonce || !hasBridgeMarker {
				t.Fatalf("first script missing expected csp nonce or bridge marker: %+v", firstScript.Attr)
			}
			if headNode == nil || headNode.FirstChild == nil || !strings.EqualFold(headNode.FirstChild.Data, "meta") {
				t.Fatalf("expected CSP <meta> as first child of <head>: %s", desc.HTML)
			}
			if headNode.FirstChild.NextSibling != firstScript {
				t.Fatalf("expected bootstrap script immediately after CSP <meta> in <head>: %s", desc.HTML)
			}
		})
	}

	if _, err := canvas.BuildMCPAppBootstrapScript("", nil); !fault.HasCode(err, canvas.ErrorCodeInvalidSpec) {
		t.Fatalf("expected canvas_invalid_spec for empty bridge_nonce, got %v", err)
	}
}

func TestMCPAppBootstrapBridgeNonceRoundTripAgainstService(t *testing.T) {
	ctx := t.Context()
	turns := &recordingTurnSubmitter{}
	cfg := canvas.DefaultConfig()
	cfg.MCPAppsEnabled = true
	svc, _ := openCanvasInteractService(t, turns, nil, &stubMCPAppProvider{
		res: canvas.MCPAppResource{
			ServerName:     "metrics",
			URI:            "ui://metrics/overview",
			HTML:           `<!DOCTYPE html><html><head><title>Metrics</title></head><body><button id="go">Drill</button><script>window.__AURA_MCP_BRIDGE__.postAction("drilldown", {window:"24h"});</script></body></html>`,
			AllowedActions: []string{"drilldown"},
		},
	}, &cfg)

	panel, err := svc.PresentMCPApp(ctx, &canvas.PresentMCPAppInput{
		OwnerID:     "owner",
		SessionID:   "sess_roundtrip",
		Title:       "Metrics Overview",
		MCPServer:   "metrics",
		ResourceURI: "ui://metrics/overview",
	})
	if err != nil {
		t.Fatalf("PresentMCPApp: %v", err)
	}
	if panel.MCPApp == nil {
		t.Fatalf("expected non-nil mcp_app descriptor")
	}

	nonceRe := regexp.MustCompile(`var n="([0-9a-f]{32})"`)
	match := nonceRe.FindStringSubmatch(panel.MCPApp.HTML)
	if len(match) != 2 {
		t.Fatalf("failed to extract injected bridge_nonce from bootstrap HTML: %s", panel.MCPApp.HTML)
	}
	extractedNonce := match[1]
	if extractedNonce != panel.MCPApp.BridgeNonce {
		t.Fatalf("injected bridge_nonce = %q, want %q", extractedNonce, panel.MCPApp.BridgeNonce)
	}

	if _, err := svc.Interact(ctx, "owner", panel.ID, &canvas.InteractRequest{
		PanelVersion: panel.Version,
		ActionID:     "drilldown",
		Payload:      json.RawMessage(`{"window":"24h"}`),
	}); !fault.HasCode(err, canvas.ErrorCodeForbidden) {
		t.Fatalf("expected forbidden when bridge_nonce missing, got %v", err)
	}
	if _, err := svc.Interact(ctx, "owner", panel.ID, &canvas.InteractRequest{
		PanelVersion: panel.Version,
		ActionID:     "drilldown",
		BridgeNonce:  "deadbeefdeadbeefdeadbeefdeadbeef",
		Payload:      json.RawMessage(`{"window":"24h"}`),
	}); !fault.HasCode(err, canvas.ErrorCodeForbidden) {
		t.Fatalf("expected forbidden when bridge_nonce wrong, got %v", err)
	}

	res, err := svc.Interact(ctx, "owner", panel.ID, &canvas.InteractRequest{
		PanelVersion: panel.Version,
		ActionID:     "drilldown",
		BridgeNonce:  extractedNonce,
		Payload:      json.RawMessage(`{"window":"24h"}`),
	})
	if err != nil {
		t.Fatalf("Interact with extracted bridge_nonce: %v", err)
	}
	if !res.SubmittedTurn || !res.Tainted || res.TaintSource != turn.TaintSourceMCPApp {
		t.Fatalf("unexpected interact result: %+v", res)
	}
}
