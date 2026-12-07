package app

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/browser"
	"github.com/anggasct/aura/internal/modules/browser/cdp"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/plugin/auth"
	"github.com/anggasct/aura/internal/modules/plugin/connector"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type pluginBrowserAppLauncher struct {
	mu               sync.Mutex
	allowedHostPorts []string
	cookiesSet       []cdp.Cookie
	downloadDenied   bool
}

func (l *pluginBrowserAppLauncher) Launch(_ context.Context, req *browser.LaunchRequest) (*browser.LaunchedBrowser, error) {
	l.mu.Lock()
	l.allowedHostPorts = append([]string(nil), req.AllowedHostPorts...)
	l.mu.Unlock()

	toSrvR, toSrvW := io.Pipe()
	toCliR, toCliW := io.Pipe()
	client, err := cdp.NewClient(toSrvW, toCliR)
	if err != nil {
		return nil, err
	}
	done := make(chan struct{})
	var writeMu sync.Mutex
	send := func(v any) {
		raw, err := json.Marshal(v)
		if err != nil {
			return
		}
		writeMu.Lock()
		_, _ = toCliW.Write(append(raw, 0))
		writeMu.Unlock()
	}
	var currentURL string
	go func() {
		defer close(done)
		br := bufio.NewReader(toSrvR)
		for {
			line, readErr := br.ReadBytes(0)
			if readErr != nil {
				return
			}
			line = line[:len(line)-1]
			var msg struct {
				ID        int64           `json:"id"`
				SessionID string          `json:"sessionId"`
				Method    string          `json:"method"`
				Params    json.RawMessage `json:"params"`
			}
			if json.Unmarshal(line, &msg) != nil {
				return
			}
			var result any = map[string]any{}
			switch msg.Method {
			case "Target.createBrowserContext":
				result = map[string]any{"browserContextId": "ctx-iso"}
			case "Target.createTarget":
				result = map[string]any{"targetId": "tgt-iso"}
			case "Target.attachToTarget":
				result = map[string]any{"sessionId": "cdp-iso"}
			case "Browser.setDownloadBehavior":
				var p struct {
					Behavior string `json:"behavior"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				if p.Behavior == "deny" {
					l.mu.Lock()
					l.downloadDenied = true
					l.mu.Unlock()
				}
			case "Network.setCookies":
				var p struct {
					Cookies []cdp.Cookie `json:"cookies"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				l.mu.Lock()
				l.cookiesSet = append(l.cookiesSet, p.Cookies...)
				l.mu.Unlock()
			case "Page.navigate":
				var p struct {
					URL string `json:"url"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				currentURL = p.URL
				go send(cdp.Event{SessionID: msg.SessionID, Method: "Page.loadEventFired", Params: json.RawMessage(`{}`)})
				result = map[string]any{"frameId": "f1"}
			case "Runtime.evaluate":
				var p struct {
					Expression string `json:"expression"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				switch {
				case strings.Contains(p.Expression, "innerText"):
					result = map[string]any{"result": map[string]any{"value": map[string]any{
						"url": currentURL, "title": "Isolated Portal", "text": "Portal Status OK", "truncated": false,
					}}}
				case strings.Contains(p.Expression, "elementFromPoint"):
					result = map[string]any{"result": map[string]any{"value": map[string]any{
						"ok": true, "current_url": currentURL, "count": 1, "x": 10, "y": 10,
					}}}
				}
			}
			send(map[string]any{"id": msg.ID, "result": result})
		}
	}()
	return &browser.LaunchedBrowser{
		Client: client,
		Done:   done,
		Close: func() error {
			_ = client.Close()
			_ = toSrvR.Close()
			_ = toCliW.Close()
			<-done
			return nil
		},
	}, nil
}

type scriptedPluginBrowserStarter struct{}

type scriptedPluginBrowserConn struct {
	step   int
	callID string
	tool   string
}

func (c *scriptedPluginBrowserConn) Request(_ context.Context, payload []byte) ([]byte, error) {
	if strings.Contains(string(payload), `"describe"`) {
		return []byte(`{"v":"aura.connector/v1","type":"tools","tools":[` +
			`{"name":"read_status","description":"Read status","input_schema":{"type":"object","additionalProperties":false}},` +
			`{"name":"approve_item","description":"Approve item","input_schema":{"type":"object","properties":{"item_id":{"type":"string"}},"required":["item_id"],"additionalProperties":false}}` +
			`],"capabilities":["browser_v1"]}`), nil
	}
	if strings.Contains(string(payload), `"type":"invoke"`) {
		var inv struct {
			Call string `json:"call"`
			Tool string `json:"tool"`
		}
		_ = json.Unmarshal(payload, &inv)
		c.callID = inv.Call
		c.tool = inv.Tool
		c.step = 1
		return []byte(`{"v":"aura.connector/v1","type":"browser","call":"` + c.callID + `","action":"navigate","url":"https://app.example.com/status"}`), nil
	}
	if c.tool == "approve_item" && c.step == 1 {
		c.step = 2
		return []byte(`{"v":"aura.connector/v1","type":"browser","call":"` + c.callID + `","action":"click","selector":"#confirm","expected_url":"https://app.example.com/status"}`), nil
	}
	return []byte(`{"v":"aura.connector/v1","type":"result","call":"` + c.callID + `","output":{"status":"ok"}}`), nil
}

func (c *scriptedPluginBrowserConn) Close(context.Context) error { return nil }

func (scriptedPluginBrowserStarter) StartSession(context.Context, *connector.SessionRequest) (connector.Session, error) {
	return &scriptedPluginBrowserConn{}, nil
}

func TestPluginBrowserBackendEndToEndAdapterHostOnlyCookiesAndApproval(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	browserStore, archivePath := makeAppTestBrowserBundle(t, "2026-12-01", now)
	archiveFile, err := os.Open(archivePath)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	_, installErr := browserStore.InstallFromReader(t.Context(), "chrome-headless-shell", archiveFile)
	_ = archiveFile.Close()
	if installErr != nil {
		t.Fatalf("InstallFromReader: %v", installErr)
	}

	launcher := &pluginBrowserAppLauncher{}
	browserMod, err := browser.New(&browser.Deps{
		Config:           browser.Default(),
		Store:            browserStore,
		Launcher:         launcher,
		CapabilityActive: true,
		Logger:           slog.New(slog.DiscardHandler),
		Now:              func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("browser.New: %v", err)
	}
	defer func() { _ = browserMod.Close() }()

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema(), plugin.Schema())
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID:        "sess-pb",
		OwnerID:   "owner-1",
		CreatedAt: now,
		UpdatedAt: now,
		Metadata:  json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	approve := false
	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
		Effects:          executor,
		ApprovalDecider: func(_ context.Context, _ *toolbroker.ApprovalPrompt) (bool, error) {
			return approve, nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}

	dataRoot := t.TempDir()
	bundleDir := t.TempDir()
	manifestYAML := `api_version: aura.plugin/v1
id: portal-e2e
version: 1.0.0
name: Portal E2E
description: Browser backend E2E test plugin
capabilities: []
tools:
  - name: read_status
    description: Read portal status
    tier: read
  - name: approve_item
    description: Approve portal item
    tier: effect
    display: [item_id]
egress:
  - app.example.com
secrets: []
auth:
  kind: browser_session
  hosts:
    - app.example.com
  login_url: https://app.example.com/login
backend:
  kind: browser
  command: bin/portal
`
	if err := os.WriteFile(filepath.Join(bundleDir, plugin.ManifestFile), []byte(manifestYAML), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(bundleDir, "bin"), 0o700); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "bin", "portal"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write bin: %v", err)
	}

	svc, err := plugin.OpenService(db, dataRoot, broker, nil)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	inst, err := svc.Install(t.Context(), bundleDir)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if _, err := svc.Approve(t.Context(), inst.ID, inst.Digest); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if err := svc.Login(t.Context(), inst.ID, &auth.LoginOptions{
		Paste: true,
		Input: strings.NewReader(`[{"name":"sid","value":"e2e-session-secret-0001","domain":"app.example.com","path":"/","secure":true,"http_only":true,"same_site":"Strict"}]`),
	}); err != nil {
		t.Fatalf("Login: %v", err)
	}

	capReg, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry: %v", err)
	}
	build, err := capability.NewBuild(string(capability.ProfileNativeLinux), []string{browser.CapabilityName}, "linux")
	if err != nil {
		t.Fatalf("NewBuild: %v", err)
	}
	report, err := capReg.Resolve(build, []string{browser.CapabilityName}, capability.Dependencies{
		capability.DependencyProcessContainment: true,
		capability.DependencyBrowserRuntime:     true,
	})
	if err != nil {
		t.Fatalf("Resolve capabilities: %v", err)
	}

	pluginMod, err := plugin.New(t.Context(), &plugin.ModuleDeps{
		DB:            db,
		DataRoot:      dataRoot,
		Broker:        broker,
		Capabilities:  report,
		BrowserOpener: newBrowserOpenerAdapter(browserMod),
		Starter:       scriptedPluginBrowserStarter{},
		Validator: func(_ json.RawMessage, _ int64) func(json.RawMessage) (json.RawMessage, error) {
			return func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }
		},
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("plugin.New: %v", err)
	}
	defer func() { _ = pluginMod.Close(context.Background()) }()

	readRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-pb-read",
		TurnID:         "turn-1",
		SessionID:      "sess-pb",
		PrincipalID:    "owner-1",
		ToolName:       tools.PluginToolWireName(inst.ID, "read_status"),
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{}`),
		Capabilities:   []string{browser.CapabilityName},
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-pb-read",
		EventSequence:  1,
	})
	if err != nil || readRes.Class != toolbroker.ResultOK {
		t.Fatalf("read_status = (%+v, %v), want ok", readRes, err)
	}

	launcher.mu.Lock()
	gotHostPorts := slices.Clone(launcher.allowedHostPorts)
	gotCookies := slices.Clone(launcher.cookiesSet)
	gotDeniedDL := launcher.downloadDenied
	launcher.mu.Unlock()
	if !gotDeniedDL {
		t.Fatal("expected SetDownloadBehavior(deny) on isolated context")
	}
	if !slices.Equal(gotHostPorts, []string{"app.example.com"}) {
		t.Fatalf("AllowedHostPorts = %v, want [app.example.com]", gotHostPorts)
	}
	if len(gotCookies) != 1 || gotCookies[0].Domain != "" || gotCookies[0].URL != "https://app.example.com/" {
		t.Fatalf("injected cookies = %+v, want strictly host-only URL https://app.example.com/ with empty Domain", gotCookies)
	}

	if _, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-pb-eff-deny",
		TurnID:         "turn-1",
		SessionID:      "sess-pb",
		PrincipalID:    "owner-1",
		ToolName:       tools.PluginToolWireName(inst.ID, "approve_item"),
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"item_id":"42"}`),
		Capabilities:   []string{browser.CapabilityName},
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-pb-eff-deny",
		EventSequence:  2,
	}); !fault.HasCode(err, toolbroker.ResultApprovalRequired) {
		t.Fatalf("unapproved effect tool err = %v, want %s", err, toolbroker.ResultApprovalRequired)
	}

	approve = true
	effRes, err := broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-pb-eff-ok",
		TurnID:         "turn-1",
		SessionID:      "sess-pb",
		PrincipalID:    "owner-1",
		ToolName:       tools.PluginToolWireName(inst.ID, "approve_item"),
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(`{"item_id":"42"}`),
		Capabilities:   []string{browser.CapabilityName},
		Trust:          approval.TrustOwnerInput,
		IdempotencyKey: "idem-pb-eff-ok",
		EventSequence:  3,
	})
	if err != nil || effRes.Class != toolbroker.ResultOK {
		t.Fatalf("approved effect tool = (%+v, %v), want ok", effRes, err)
	}
}
