//go:build linux

package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/plugin/connector"
	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	gcalconnector "github.com/anggasct/aura/plugins/google-calendar/connector"
	gdriveconnector "github.com/anggasct/aura/plugins/google-drive/connector"
	gsheetsconnector "github.com/anggasct/aura/plugins/google-sheets/connector"
)

const (
	wsCalendarToken = "ya29_ws_calendar_token_alpha"
	wsSheetsToken   = "ya29_ws_sheets_token_beta"
	wsDriveToken    = "ya29_ws_drive_token_gamma"
	wsPlantedBody   = "PLANTED_GOOGLE_WORKSPACE_UPSTREAM_BODY"
)

type workspaceBearerStrategy struct {
	token string
}

func (workspaceBearerStrategy) Ready(context.Context) error { return nil }

func (s workspaceBearerStrategy) Authorize(_ context.Context, req *http.Request) error {
	req.Header.Set("Authorization", "Bearer "+s.token)
	return nil
}

func TestGoogleWorkspacePlugins(t *testing.T) {
	t.Parallel()
	type bundleSpec struct {
		id        string
		bundleDir string
		token     string
		liveTools []wire.Tool
	}
	specs := []bundleSpec{
		{
			id:        "google-calendar",
			bundleDir: buildGoogleCalendarBundle(t),
			token:     wsCalendarToken,
			liveTools: gcalconnector.New().Tools(),
		},
		{
			id:        "google-sheets",
			bundleDir: buildGoogleSheetsBundle(t),
			token:     wsSheetsToken,
			liveTools: gsheetsconnector.New().Tools(),
		},
		{
			id:        "google-drive",
			bundleDir: buildGoogleDriveBundle(t),
			token:     wsDriveToken,
			liveTools: gdriveconnector.New().Tools(),
		},
	}

	dataRoot := t.TempDir()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	svc, err := plugin.OpenService(db, dataRoot, nil, nil)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}

	var configs []connector.Config
	expectedTools := 0
	for _, spec := range specs {
		installed, installErr := svc.Install(t.Context(), spec.bundleDir)
		if installErr != nil {
			t.Fatalf("Install(%s): %v", spec.id, installErr)
		}
		review, reviewErr := svc.Review(t.Context(), spec.id)
		if reviewErr != nil || review.Digest != installed.Digest {
			t.Fatalf("Review(%s) = %+v, %v", spec.id, review, reviewErr)
		}
		if _, approveErr := svc.Approve(t.Context(), spec.id, installed.Digest); approveErr != nil {
			t.Fatalf("Approve(%s): %v", spec.id, approveErr)
		}

		manifestData, readErr := os.ReadFile(filepath.Join(spec.bundleDir, plugin.ManifestFile))
		if readErr != nil {
			t.Fatalf("read manifest %s: %v", spec.id, readErr)
		}
		manifest, parseErr := plugin.ParseManifest(manifestData)
		if parseErr != nil {
			t.Fatalf("ParseManifest(%s): %v", spec.id, parseErr)
		}

		byName := make(map[string]json.RawMessage, len(spec.liveTools))
		for _, lt := range spec.liveTools {
			byName[lt.Name] = lt.InputSchema
		}
		for i := range manifest.Tools {
			mt := &manifest.Tools[i]
			if mt.Tier == plugin.TierEffect {
				if !mt.ExactDisplay || !mt.NoStandingGrant {
					t.Fatalf("%s.%s must set exact_display and no_standing_grant", spec.id, mt.Name)
				}
				if checkErr := tools.CheckExactDisplaySchema(mt.Display, mt.ExactDisplay, byName[mt.Name]); checkErr != nil {
					t.Fatalf("CheckExactDisplaySchema(%s.%s): %v", spec.id, mt.Name, checkErr)
				}
			}
		}

		server := manifest.ServerConfig(spec.bundleDir)
		cfg := connector.Config{
			ID:              manifest.ID,
			Executable:      server.Command,
			Arguments:       server.Args,
			WorkingDir:      spec.bundleDir,
			StartupTimeout:  time.Duration(server.StartupTimeout),
			RequestTimeout:  time.Duration(server.RequestTimeout),
			MaxMessageBytes: int64(server.MaxMessageSize),
			Capabilities:    server.Capabilities,
			Egress:          manifest.Egress,
			Auth:            workspaceBearerStrategy{token: spec.token},
			AuthHosts:       manifest.Auth.Hosts,
		}
		for i := range manifest.Tools {
			mt := &manifest.Tools[i]
			cfg.Tools = append(cfg.Tools, connector.Tool{
				Name:            mt.Name,
				Description:     mt.Description,
				Effect:          mt.Tier == plugin.TierEffect,
				Display:         mt.Display,
				ExactDisplay:    mt.ExactDisplay,
				NoStandingGrant: mt.NoStandingGrant,
			})
			expectedTools++
		}
		configureBuiltInConnectorLaunch(t, &cfg)
		configs = append(configs, cfg)
	}

	type apiRecord struct {
		host   string
		method string
		path   string
		auth   string
	}
	var mu sync.Mutex
	var calls []apiRecord
	apiServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, apiRecord{
			host:   r.Host,
			method: r.Method,
			path:   r.URL.Path,
			auth:   r.Header.Get("Authorization"),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/calendar/v3/users/me/calendarList":
			_, _ = w.Write([]byte(`{"items":[{"id":"primary","summary":"Main","timeZone":"UTC","primary":true,"accessRole":"owner"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/calendar/v3/calendars/primary/events":
			_, _ = w.Write([]byte(`{"id":"evt-ws-1","etag":"\"e1\"","status":"confirmed","summary":"Standup","start":{"dateTime":"2026-11-30T10:00:00Z"},"end":{"dateTime":"2026-11-30T10:30:00Z"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v4/spreadsheets/sheet_ws_12345":
			_, _ = w.Write([]byte(`{"spreadsheetId":"sheet_ws_12345","spreadsheetUrl":"https://docs.google.com/spreadsheets/d/sheet_ws_12345","properties":{"title":"Budget","locale":"en_US","timeZone":"UTC"},"sheets":[{"properties":{"sheetId":0,"title":"Sheet1","index":0,"sheetType":"GRID","gridProperties":{"rowCount":100,"columnCount":10}}}]}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v4/spreadsheets/sheet_ws_12345/values/") && strings.HasSuffix(r.URL.Path, ":clear"):
			_, _ = w.Write([]byte(`{"spreadsheetId":"sheet_ws_12345","clearedRange":"Sheet1!A1:B2"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files":
			_, _ = w.Write([]byte(`{"files":[{"id":"drv-1","name":"notes.txt","mimeType":"text/plain","size":"128"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/drive/v3/files":
			_, _ = w.Write([]byte(`{"id":"fld-ws-1","name":"Archive","mimeType":"application/vnd.google-apps.folder","parents":["root"]}`))
		default:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"` + wsPlantedBody + `"}`))
		}
	}))
	t.Cleanup(apiServer.Close)

	baseTransport, ok := apiServer.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport is %T, want *http.Transport", apiServer.Client().Transport)
	}
	transport := baseTransport.Clone()
	addr := apiServer.Listener.Addr().String()
	dialer := &net.Dialer{}
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, addr)
	}
	transport.TLSClientConfig.ServerName = "example.com"

	h := newMCPHarness(t, nil)
	h.executor.Broker().RegisterSecret(wsCalendarToken)
	h.executor.Broker().RegisterSecret(wsSheetsToken)
	h.executor.Broker().RegisterSecret(wsDriveToken)

	manager, err := connector.NewManager(&connector.ManagerOptions{
		Broker:     h.executor.Broker(),
		Logger:     slog.New(slog.DiscardHandler),
		Starter:    newCountingSandboxStarter(),
		HTTPClient: &http.Client{Transport: transport},
		Validator:  mcp.MakeValidator,
		Plugins:    configs,
	})
	if err != nil {
		t.Fatalf("connector.NewManager: %v", err)
	}
	_ = manager.Start(t.Context())
	t.Cleanup(func() { _ = manager.Close(context.WithoutCancel(t.Context())) })

	registered := 0
	for _, def := range h.executor.Broker().Definitions() {
		if strings.HasPrefix(def.Name, "plugin_google-") {
			registered++
		}
	}
	if registered != expectedTools {
		t.Fatalf("registered google workspace tools = %d, want %d", registered, expectedTools)
	}

	invoke := func(fullTool, id string, args any) (harness.BuiltinToolResult, error) {
		raw, marshalErr := json.Marshal(args)
		if marshalErr != nil {
			t.Fatalf("marshal: %v", marshalErr)
		}
		return h.executor.Execute(t.Context(), &harness.BuiltinToolRequest{
			RequestID:       id,
			TurnID:          "turn-" + id,
			SessionID:       "session-1",
			PrincipalID:     "owner-1",
			PrincipalClass:  principal.ClassOwner,
			ToolName:        fullTool,
			ToolVersion:     "v1",
			Arguments:       raw,
			Trust:           string(approval.TrustDerivedUntrusted),
			IdempotencyKey:  "key-" + id,
			EventInvocation: "inv-" + id,
			EventBranch:     "main",
			EventAuthor:     "agent",
		})
	}

	for _, rc := range []struct {
		tool string
		id   string
		args any
	}{
		{"plugin_google-calendar_list_calendars", "ws-r1", map[string]any{}},
		{"plugin_google-sheets_get_spreadsheet", "ws-r2", map[string]any{"spreadsheet_id": "sheet_ws_12345"}},
		{"plugin_google-drive_search_files", "ws-r3", map[string]any{"name_contains": "notes"}},
	} {
		res, callErr := invoke(rc.tool, rc.id, rc.args)
		if callErr != nil || !res.Untrusted {
			t.Fatalf("read %s = %+v, %v; want Untrusted=true", rc.tool, res, callErr)
		}
	}
	if len(h.prompts) != 0 {
		t.Fatalf("read tools raised %d approval prompts, want 0", len(h.prompts))
	}

	for _, ec := range []struct {
		tool string
		id   string
		args any
	}{
		{"plugin_google-calendar_create_event", "ws-e1", map[string]any{
			"calendar_id": "primary", "summary": "Standup",
			"start": "2026-11-30T10:00:00Z", "end": "2026-11-30T10:30:00Z",
		}},
		{"plugin_google-sheets_clear_range", "ws-e2", map[string]any{
			"spreadsheet_id": "sheet_ws_12345", "range": "Sheet1!A1:B2",
		}},
		{"plugin_google-drive_create_folder", "ws-e3", map[string]any{
			"name": "Archive", "parent_id": "root",
		}},
	} {
		if _, callErr := invoke(ec.tool, ec.id, ec.args); callErr != nil {
			t.Fatalf("effect %s: %v", ec.tool, callErr)
		}
		if def, ok := h.executor.Broker().Definition(ec.tool, "v1"); !ok || !def.ExactDisplay || !def.NoStandingGrant {
			t.Fatalf("definition %s = %+v, ok=%v; want ExactDisplay && NoStandingGrant", ec.tool, def, ok)
		}
	}
	if len(h.prompts) != 3 {
		t.Fatalf("effect tools raised %d approval prompts, want 3", len(h.prompts))
	}

	mu.Lock()
	beforeOversized := len(calls)
	mu.Unlock()
	_, err = invoke("plugin_google-calendar_create_event", "ws-big", map[string]any{
		"summary":     "Oversized",
		"start":       "2026-11-30T10:00:00Z",
		"end":         "2026-11-30T10:30:00Z",
		"description": strings.Repeat("x", 1500),
	})
	if !fault.HasCode(err, toolbroker.ResultApprovalDisplayTooLarge) {
		t.Fatalf("oversized create_event = %v, want %s", err, toolbroker.ResultApprovalDisplayTooLarge)
	}
	mu.Lock()
	if len(calls) != beforeOversized {
		mu.Unlock()
		t.Fatal("oversized effect call hit upstream API")
	}
	mu.Unlock()

	for _, fc := range []struct {
		tool string
		id   string
		args any
	}{
		{"plugin_google-calendar_get_event", "ws-f1", map[string]any{"event_id": "forbidden_evt"}},
		{"plugin_google-sheets_get_spreadsheet", "ws-f2", map[string]any{"spreadsheet_id": "forbidden_sheet_123"}},
		{"plugin_google-drive_get_file_metadata", "ws-f3", map[string]any{"file_id": "forbidden_file"}},
	} {
		_, callErr := invoke(fc.tool, fc.id, fc.args)
		if callErr == nil || strings.Contains(callErr.Error(), wsPlantedBody) {
			t.Fatalf("403 %s = %v; must fail without leaking upstream body", fc.tool, callErr)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	var seenCal, seenSheets, seenDrive bool
	for _, c := range calls {
		switch {
		case c.host == "sheets.googleapis.com":
			seenSheets = true
			if c.auth != "Bearer "+wsSheetsToken {
				t.Fatalf("sheets host received wrong auth header: %q", c.auth)
			}
		case c.host == "www.googleapis.com" && strings.HasPrefix(c.path, "/calendar/v3/"):
			seenCal = true
			if c.auth != "Bearer "+wsCalendarToken {
				t.Fatalf("calendar path received wrong auth header: %q", c.auth)
			}
		case c.host == "www.googleapis.com" && strings.HasPrefix(c.path, "/drive/v3/"):
			seenDrive = true
			if c.auth != "Bearer "+wsDriveToken {
				t.Fatalf("drive path received wrong auth header: %q", c.auth)
			}
		default:
			t.Fatalf("unexpected upstream request: %+v", c)
		}
	}
	if !seenCal || !seenSheets || !seenDrive {
		t.Fatalf("expected calls to all 3 services: cal=%v sheets=%v drive=%v", seenCal, seenSheets, seenDrive)
	}
}
