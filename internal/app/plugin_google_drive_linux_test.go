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
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	gdriveconnector "github.com/anggasct/aura/plugins/google-drive/connector"
)

const (
	googleDriveManifestSource = "../../plugins/google-drive/plugin.yaml"
	googleDriveBearer         = "ya29_test_google_drive_token_67890"
	googleDrivePlanted        = "PLANTED_GOOGLE_DRIVE_UPSTREAM_BODY"
)

type gdriveBearerStrategy struct{}

func (gdriveBearerStrategy) Ready(context.Context) error { return nil }

func (gdriveBearerStrategy) Authorize(_ context.Context, req *http.Request) error {
	req.Header.Set("Authorization", "Bearer "+googleDriveBearer)
	return nil
}

var cachedGoogleDriveBinary = sync.OnceValues(func() ([]byte, error) {
	goBinary, err := exec.LookPath("go")
	if err != nil {
		return nil, fmt.Errorf("find go: %w", err)
	}
	tmpDir, err := os.MkdirTemp("", "aura-google-drive-connector-*")
	if err != nil {
		return nil, fmt.Errorf("mkdir temp: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	outPath := filepath.Join(tmpDir, "aura-connector-google-drive")
	build := exec.CommandContext(context.Background(), goBinary, "build", "-trimpath", "-o", outPath, "github.com/anggasct/aura/cmd/aura-connector-google-drive")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("build google-drive connector: %w\n%s", err, output)
	}
	return os.ReadFile(outPath)
})

func buildGoogleDriveBundle(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	manifest, err := os.ReadFile(googleDriveManifestSource)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, plugin.ManifestFile), manifest, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	binary, err := cachedGoogleDriveBinary()
	if err != nil {
		t.Fatalf("%v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "aura-connector-google-drive"), binary, 0o700); err != nil {
		t.Fatalf("write connector binary: %v", err)
	}
	return dir
}

func TestGoogleDriveManifestAndExactDisplaySchema(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(googleDriveManifestSource)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	manifest, err := plugin.ParseManifest(data)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if manifest.ID != "google-drive" || manifest.Backend.Kind != plugin.BackendConnector {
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
	wantScopes := []string{
		"https://www.googleapis.com/auth/drive.readonly",
		"https://www.googleapis.com/auth/drive.file",
	}
	if !slices.Equal(manifest.Auth.Scopes, wantScopes) {
		t.Fatalf("scopes = %v, want %v", manifest.Auth.Scopes, wantScopes)
	}

	liveTools := gdriveconnector.New().Tools()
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

func TestGoogleDriveConnectorEndToEndWithHostBrokerAndApprovalCards(t *testing.T) {
	t.Parallel()
	bundle := buildGoogleDriveBundle(t)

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
	if _, err := svc.Approve(t.Context(), "google-drive", installed.Digest); err != nil {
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
		case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files":
			_, _ = w.Write([]byte(`{"files":[{"id":"doc-1","name":"Notes","mimeType":"application/vnd.google-apps.document"},{"id":"txt-1","name":"readme.txt","mimeType":"text/plain","size":"4096"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files/doc-1":
			_, _ = w.Write([]byte(`{"id":"doc-1","name":"Notes","mimeType":"application/vnd.google-apps.document","trashed":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files/doc-1/export":
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			_, _ = w.Write([]byte("# Notes\nAll good."))
		case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files/env-1":
			_, _ = w.Write([]byte(`{"id":"env-1","name":".env","mimeType":"text/plain","size":"64","trashed":false}`))
		case r.Method == http.MethodPost && r.URL.Path == "/drive/v3/files":
			_, _ = w.Write([]byte(`{"id":"fld-1","name":"Reports","mimeType":"application/vnd.google-apps.folder","parents":["root"]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files/trashed-1":
			_, _ = w.Write([]byte(`{"id":"trashed-1","parents":["root"],"trashed":true}`))
		case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files/noop-1":
			_, _ = w.Write([]byte(`{"id":"noop-1","parents":["fld-1"],"trashed":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files/move-1":
			_, _ = w.Write([]byte(`{"id":"move-1","parents":["root"],"trashed":false}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/drive/v3/files/move-1":
			_, _ = w.Write([]byte(`{"id":"move-1","name":"Final.txt","mimeType":"text/plain","parents":["fld-1"]}`))
		default:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"` + googleDrivePlanted + `"}`))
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
	h.executor.Broker().RegisterSecret(googleDriveBearer)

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
		Auth:            gdriveBearerStrategy{},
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
			ToolName:        "plugin_google-drive_" + tool,
			ToolVersion:     "v1",
			Arguments:       raw,
			Trust:           string(approval.TrustDerivedUntrusted),
			IdempotencyKey:  "key-" + id,
			EventInvocation: "inv-" + id,
			EventBranch:     "main",
			EventAuthor:     "agent",
		})
	}

	res, err := invoke("search_files", "sf1", map[string]any{"name_contains": "Notes"})
	if err != nil {
		t.Fatalf("search_files: %v", err)
	}
	if !res.Untrusted || !strings.Contains(string(res.Output), `"size_bytes":4096`) {
		t.Fatalf("search_files result = %+v", res)
	}
	if len(h.prompts) != 0 {
		t.Fatalf("read tool raised %d prompts, want 0", len(h.prompts))
	}

	docRes, err := invoke("read_text_file", "rt1", map[string]any{"file_id": "doc-1"})
	if err != nil || !docRes.Untrusted || !strings.Contains(string(docRes.Output), "All good.") {
		t.Fatalf("read_text_file doc = %+v, %v", docRes, err)
	}

	_, err = invoke("read_text_file", "rt-env", map[string]any{"file_id": "env-1"})
	if err == nil || !strings.Contains(err.Error(), "sensitive_file_blocked") {
		t.Fatalf("read_text_file .env = %v, want sensitive_file_blocked", err)
	}

	if _, err := invoke("create_folder", "cf1", map[string]any{
		"name":      "Reports",
		"parent_id": "root",
	}); err != nil {
		t.Fatalf("create_folder: %v", err)
	}
	if len(h.prompts) != 1 || h.prompts[0] != "plugin_google-drive_create_folder" {
		t.Fatalf("prompts = %+v, want [plugin_google-drive_create_folder]", h.prompts)
	}
	if len(h.shown) != 1 || !strings.HasPrefix(h.shown[0], "name: Reports\nparent_id: root") {
		t.Fatalf("card arguments = %q, want target-first display", h.shown)
	}
	if def, ok := h.executor.Broker().Definition("plugin_google-drive_create_folder", "v1"); !ok || !def.ExactDisplay || !def.NoStandingGrant {
		t.Fatalf("definition = %+v, ok=%v; want ExactDisplay && NoStandingGrant", def, ok)
	}

	_, err = invoke("move_rename", "mr-trashed", map[string]any{
		"file_id":  "trashed-1",
		"new_name": "Nope.txt",
	})
	if err == nil || !strings.Contains(err.Error(), "not_found") {
		t.Fatalf("trashed move_rename = %v, want not_found", err)
	}

	_, err = invoke("move_rename", "mr-noop", map[string]any{
		"file_id":       "noop-1",
		"new_parent_id": "fld-1",
	})
	if err == nil || !strings.Contains(err.Error(), "invalid_arguments") {
		t.Fatalf("noop move_rename = %v, want invalid_arguments", err)
	}

	if _, err := invoke("move_rename", "mr-ok", map[string]any{
		"file_id":       "move-1",
		"new_name":      "Final.txt",
		"new_parent_id": "fld-1",
	}); err != nil {
		t.Fatalf("move_rename: %v", err)
	}

	_, err = invoke("get_file_metadata", "gm-403", map[string]any{"file_id": "forbidden-1"})
	if err == nil || strings.Contains(err.Error(), googleDrivePlanted) {
		t.Fatalf("403 get_file_metadata = %v, must fail without leaking upstream body", err)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, c := range calls {
		if c.auth != "Bearer "+googleDriveBearer {
			t.Fatalf("missing host-injected bearer on %s %s: %q", c.method, c.path, c.auth)
		}
	}
}
