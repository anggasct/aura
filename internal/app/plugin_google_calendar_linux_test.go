package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/plugin/connector"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	gcalconnector "github.com/anggasct/aura/plugins/google-calendar/connector"
)

const (
	googleCalendarManifestSource = "../../plugins/google-calendar/plugin.yaml"
	googleCalendarBearer         = "ya29_test_google_calendar_token_12345"
	googleCalendarPlanted        = "PLANTED_GOOGLE_CALENDAR_UPSTREAM_BODY"
)

type gcalBearerStrategy struct{}

func (gcalBearerStrategy) Ready(context.Context) error { return nil }

func (gcalBearerStrategy) Authorize(_ context.Context, req *http.Request) error {
	req.Header.Set("Authorization", "Bearer "+googleCalendarBearer)
	return nil
}

var cachedGoogleCalendarConnectorBytes = sync.OnceValues(func() ([]byte, error) {
	goBinary, err := exec.LookPath("go")
	if err != nil {
		return nil, fmt.Errorf("find go: %w", err)
	}
	tmpDir, err := os.MkdirTemp("", "aura-google-calendar-connector-*")
	if err != nil {
		return nil, fmt.Errorf("create connector build dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	outPath := filepath.Join(tmpDir, "aura-connector-google-calendar")
	build := exec.CommandContext(context.Background(), goBinary, "build", "-trimpath", "-o", outPath, "github.com/anggasct/aura/cmd/aura-connector-google-calendar")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("build google-calendar connector: %w\n%s", err, output)
	}
	return os.ReadFile(outPath)
})

func buildGoogleCalendarBundle(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	manifest, err := os.ReadFile(googleCalendarManifestSource)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, plugin.ManifestFile), manifest, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	binary, err := cachedGoogleCalendarConnectorBytes()
	if err != nil {
		t.Fatalf("%v", err)
	}
	binPath := filepath.Join(dir, "bin", "aura-connector-google-calendar")
	if err := os.WriteFile(binPath, binary, 0o600); err != nil {
		t.Fatalf("write google-calendar connector: %v", err)
	}
	if err := os.Chmod(binPath, 0o700); err != nil {
		t.Fatalf("chmod google-calendar connector: %v", err)
	}
	return dir
}

func TestGoogleCalendarManifestAndExactDisplaySchema(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(googleCalendarManifestSource)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	manifest, err := plugin.ParseManifest(data)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if manifest.ID != "google-calendar" || manifest.Backend.Kind != plugin.BackendConnector {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.Auth.Kind != plugin.AuthOAuth2 || manifest.Auth.RedirectURI != "http://127.0.0.1/callback" {
		t.Fatalf("auth = %+v", manifest.Auth)
	}
	if !slices.Equal(manifest.Egress, []string{"www.googleapis.com", "oauth2.googleapis.com"}) {
		t.Fatalf("egress = %v", manifest.Egress)
	}
	if !slices.Equal(manifest.Auth.Hosts, []string{"www.googleapis.com"}) {
		t.Fatalf("auth.hosts = %v", manifest.Auth.Hosts)
	}

	liveTools := gcalconnector.New().Tools()
	byName := make(map[string]json.RawMessage, len(liveTools))
	for _, lt := range liveTools {
		byName[lt.Name] = lt.InputSchema
	}
	if len(manifest.Tools) != len(liveTools) {
		t.Fatalf("manifest tools = %d, live tools = %d", len(manifest.Tools), len(liveTools))
	}
	for i := range manifest.Tools {
		mt := &manifest.Tools[i]
		schema, ok := byName[mt.Name]
		if !ok {
			t.Fatalf("manifest tool %q missing from connector.Tools()", mt.Name)
		}
		wireName := tools.PluginToolWireName(manifest.ID, mt.Name)
		if len(wireName) > tools.MaxPluginToolWireLen {
			t.Fatalf("wire name %q exceeds %d chars", wireName, tools.MaxPluginToolWireLen)
		}
		if mt.Tier == plugin.TierEffect {
			if !mt.ExactDisplay || !mt.NoStandingGrant {
				t.Fatalf("effect tool %q must set exact_display and no_standing_grant", mt.Name)
			}
			if err := tools.CheckExactDisplaySchema(mt.Display, mt.ExactDisplay, schema); err != nil {
				t.Fatalf("CheckExactDisplaySchema(%q): %v", mt.Name, err)
			}
		}
	}
}

func TestGoogleCalendarConnectorEndToEndWithHostBrokerAndApprovalCards(t *testing.T) {
	t.Parallel()
	bundle := buildGoogleCalendarBundle(t)

	dataRoot := t.TempDir()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	svc, err := plugin.OpenService(db, dataRoot, nil, nil)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	installed, err := svc.Install(t.Context(), bundle)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if _, err := svc.Approve(t.Context(), "google-calendar", installed.Digest); err != nil {
		t.Fatalf("Approve: %v", err)
	}

	type apiRecord struct {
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
			method: r.Method,
			path:   r.URL.Path,
			auth:   r.Header.Get("Authorization"),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/calendar/v3/users/me/calendarList":
			_, _ = w.Write([]byte(`{"items":[{"id":"primary","summary":"Main","timeZone":"UTC","primary":true,"accessRole":"owner"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/calendar/v3/calendars/primary/events":
			_, _ = w.Write([]byte(`{"items":[{"start":{"dateTime":"2026-11-30T10:00:00Z"},"end":{"dateTime":"2026-11-30T11:00:00Z"},"status":"confirmed"}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/calendar/v3/calendars/primary/events":
			_, _ = w.Write([]byte(`{"id":"evt-9","etag":"\"e9\"","status":"confirmed","summary":"Demo","start":{"dateTime":"2026-11-30T12:00:00Z"},"end":{"dateTime":"2026-11-30T13:00:00Z"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/calendar/v3/calendars/primary/events/evt-stale":
			_, _ = w.Write([]byte(`{"id":"evt-stale","etag":"\"etag-new\""}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/calendar/v3/calendars/primary/events/evt-9":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"` + googleCalendarPlanted + `"}`))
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
	h.executor.Broker().RegisterSecret(googleCalendarBearer)

	manifestData, err := os.ReadFile(filepath.Join(bundle, plugin.ManifestFile))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	manifest, err := plugin.ParseManifest(manifestData)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	server := manifest.ServerConfig(bundle)
	cfg := connector.Config{
		ID:              manifest.ID,
		Executable:      server.Command,
		Arguments:       server.Args,
		WorkingDir:      bundle,
		StartupTimeout:  time.Duration(server.StartupTimeout),
		RequestTimeout:  time.Duration(server.RequestTimeout),
		MaxMessageBytes: int64(server.MaxMessageSize),
		Capabilities:    server.Capabilities,
		Egress:          manifest.Egress,
		Auth:            gcalBearerStrategy{},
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
	}
	manager, err := connector.NewManager(&connector.ManagerOptions{
		Broker:     h.executor.Broker(),
		Logger:     slog.New(slog.DiscardHandler),
		Starter:    &processStarter{},
		HTTPClient: &http.Client{Transport: transport},
		Validator:  mcp.MakeValidator,
		Plugins:    []connector.Config{cfg},
	})
	if err != nil {
		t.Fatalf("connector.NewManager: %v", err)
	}
	_ = manager.Start(t.Context())
	t.Cleanup(func() { _ = manager.Close(context.WithoutCancel(t.Context())) })

	invoke := func(tool, id string, args any) (harness.BuiltinToolResult, error) {
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return h.executor.Execute(t.Context(), &harness.BuiltinToolRequest{
			RequestID:       id,
			TurnID:          "turn-" + id,
			SessionID:       "session-1",
			PrincipalID:     "owner-1",
			PrincipalClass:  principal.ClassOwner,
			ToolName:        "plugin_google-calendar_" + tool,
			ToolVersion:     "v1",
			Arguments:       raw,
			Trust:           string(approval.TrustDerivedUntrusted),
			IdempotencyKey:  "key-" + id,
			EventInvocation: "inv-" + id,
			EventBranch:     "main",
			EventAuthor:     "agent",
		})
	}

	res, err := invoke("freebusy", "fb1", map[string]any{
		"time_min": "2026-11-30T09:00:00Z",
		"time_max": "2026-11-30T12:00:00Z",
	})
	if err != nil {
		t.Fatalf("freebusy: %v", err)
	}
	if !res.Untrusted {
		t.Fatal("freebusy result must be marked Untrusted")
	}
	if len(h.prompts) != 0 {
		t.Fatalf("read tool raised %d prompts, want 0", len(h.prompts))
	}

	if _, err := invoke("create_event", "ce1", map[string]any{
		"calendar_id": "primary",
		"summary":     "Demo",
		"start":       "2026-11-30T12:00:00Z",
		"end":         "2026-11-30T13:00:00Z",
	}); err != nil {
		t.Fatalf("create_event: %v", err)
	}
	if len(h.prompts) != 1 || h.prompts[0] != "plugin_google-calendar_create_event" {
		t.Fatalf("prompts = %+v, want [plugin_google-calendar_create_event]", h.prompts)
	}
	if len(h.shown) != 1 || !strings.HasPrefix(h.shown[0], "calendar_id: primary\nsummary: Demo\n") {
		t.Fatalf("card arguments = %q, want target-first display", h.shown)
	}
	if def, ok := h.executor.Broker().Definition("plugin_google-calendar_create_event", "v1"); !ok || !def.ExactDisplay || !def.NoStandingGrant {
		t.Fatalf("definition = %+v, ok=%v; want ExactDisplay && NoStandingGrant", def, ok)
	}

	beforeCalls := len(calls)
	_, err = invoke("create_event", "ce-large", map[string]any{
		"summary":     "Large",
		"start":       "2026-11-30T12:00:00Z",
		"end":         "2026-11-30T13:00:00Z",
		"description": strings.Repeat("d", 1500),
	})
	if !fault.HasCode(err, toolbroker.ResultApprovalDisplayTooLarge) {
		t.Fatalf("oversized create_event = %v, want %s", err, toolbroker.ResultApprovalDisplayTooLarge)
	}
	if len(calls) != beforeCalls {
		t.Fatalf("oversized create_event hit upstream API")
	}

	_, err = invoke("update_event", "ue-stale", map[string]any{
		"event_id":      "evt-stale",
		"expected_etag": `"etag-old"`,
		"summary":       "Updated",
	})
	if err == nil || !strings.Contains(err.Error(), "etag_mismatch") {
		t.Fatalf("stale update_event = %v, want etag_mismatch", err)
	}

	if _, err := invoke("delete_event", "de1", map[string]any{"event_id": "evt-9"}); err != nil {
		t.Fatalf("delete_event: %v", err)
	}

	_, err = invoke("get_event", "ge-403", map[string]any{"event_id": "forbidden_evt"})
	if err == nil || strings.Contains(err.Error(), googleCalendarPlanted) {
		t.Fatalf("403 get_event = %v, must fail without leaking upstream body", err)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, c := range calls {
		if c.auth != "Bearer "+googleCalendarBearer {
			t.Fatalf("missing host-injected bearer on %s %s: %q", c.method, c.path, c.auth)
		}
	}
}
