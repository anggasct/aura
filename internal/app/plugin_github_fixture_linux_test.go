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
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn/harness"
)

const (
	githubManifestSource = "../../plugins/github/plugin.yaml"
	githubPluginBearer   = "ghp_test_plugin_secret_token_987654"
	githubPlanted        = "PLANTED upstream github error text"
)

var cachedGitHubConnectorBytes = sync.OnceValues(func() ([]byte, error) {
	goBinary, err := exec.LookPath("go")
	if err != nil {
		return nil, fmt.Errorf("find go toolchain: %w", err)
	}
	tmpDir, err := os.MkdirTemp("", "aura-github-connector-*")
	if err != nil {
		return nil, fmt.Errorf("create connector build dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	outPath := filepath.Join(tmpDir, "aura-connector-github")
	build := exec.CommandContext(context.Background(), goBinary, "build", "-trimpath", "-o", outPath, "github.com/anggasct/aura/cmd/aura-connector-github")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("build github connector: %w\n%s", err, output)
	}
	return os.ReadFile(outPath)
})

func buildGitHubBundle(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	manifest, err := os.ReadFile(githubManifestSource)
	if err != nil {
		t.Fatalf("read github manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, plugin.ManifestFile), manifest, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	binary, err := cachedGitHubConnectorBytes()
	if err != nil {
		t.Fatalf("%v", err)
	}
	binPath := filepath.Join(dir, "bin", "aura-connector-github")
	if err := os.WriteFile(binPath, binary, 0o600); err != nil {
		t.Fatalf("write github connector: %v", err)
	}
	if err := os.Chmod(binPath, 0o700); err != nil {
		t.Fatalf("chmod github connector: %v", err)
	}
	return dir
}

type githubAPICall struct {
	Method        string
	Path          string
	Query         string
	Accept        string
	APIVersion    string
	Authorization string
	RequestID     string
	Body          []byte
}

type githubPluginAPI struct {
	server  *httptest.Server
	mu      sync.Mutex
	calls   []githubAPICall
	handler func(w http.ResponseWriter, r *http.Request)
}

func newGitHubPluginAPI(t *testing.T) *githubPluginAPI {
	t.Helper()
	api := &githubPluginAPI{}
	api.server = httptest.NewTLSServer(http.HandlerFunc(api.serve))
	t.Cleanup(api.server.Close)
	return api
}

func (a *githubPluginAPI) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	a.mu.Lock()
	a.calls = append(a.calls, githubAPICall{
		Method:        r.Method,
		Path:          r.URL.Path,
		Query:         r.URL.RawQuery,
		Accept:        r.Header.Get("Accept"),
		APIVersion:    r.Header.Get("X-GitHub-Api-Version"),
		Authorization: r.Header.Get("Authorization"),
		RequestID:     r.Header.Get("X-Request-Id"),
		Body:          body,
	})
	handler := a.handler
	a.mu.Unlock()
	if handler != nil {
		handler(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/pulls":
		_, _ = w.Write([]byte(`[{"number":42,"title":"Fix race","state":"open","draft":false,"user":{"login":"alice"},"head":{"ref":"feat","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"base":{"ref":"main","sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},"html_url":"https://github.com/octo/repo/pull/42"}]`))
	case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/pulls/42" && r.Header.Get("Accept") == "application/vnd.github.diff":
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("diff --git a/a.go b/a.go\n+ok\n"))
	case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/pulls/42":
		_, _ = w.Write([]byte(`{"number":42,"title":"Fix race","state":"open","draft":false,"merged":false,"mergeable":true,"mergeable_state":"clean","user":{"login":"alice"},"head":{"ref":"feat","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"base":{"ref":"main","sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},"labels":[{"name":"bug"}],"body":"PR body","additions":5,"deletions":1,"changed_files":1,"commits":1,"html_url":"https://github.com/octo/repo/pull/42"}`))
	case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/pulls/42/files":
		_, _ = w.Write([]byte(`[{"filename":"a.go","status":"modified","additions":5,"deletions":1,"changes":6,"patch":"@@ -1 +1 @@\n+ok"}]`))
	case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/pulls/42/reviews":
		_, _ = w.Write([]byte(`[{"id":10,"user":{"login":"bob"},"state":"APPROVED","commit_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","body":"LGTM","html_url":"https://github.com/octo/repo/pull/42#pullrequestreview-10"}]`))
	case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/issues":
		_, _ = w.Write([]byte(`[{"number":5,"title":"Bug","state":"open","user":{"login":"alice"}},{"number":42,"title":"PR","state":"open","pull_request":{"url":"x"},"user":{"login":"alice"}}]`))
	case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/issues/5":
		_, _ = w.Write([]byte(`{"number":5,"title":"Bug","state":"open","body":"details","comments":1,"user":{"login":"alice"}}`))
	case r.Method == http.MethodGet && r.URL.Path == "/repos/octo/repo/issues/5/comments":
		_, _ = w.Write([]byte(`[{"id":101,"user":{"login":"bob"},"body":"investigating"}]`))
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/check-runs"):
		_, _ = w.Write([]byte(`{"total_count":1,"check_runs":[{"id":1,"name":"ci/test","status":"completed","conclusion":"success","app":{"name":"GitHub Actions"},"output":{"title":"OK","summary":"all passed"}}]}`))
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/status"):
		_, _ = w.Write([]byte(`{"state":"success","statuses":[{"context":"lint","state":"success","description":"0 issues"}]}`))
	case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/pulls":
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"number":42,"draft":false,"head":{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"html_url":"https://github.com/octo/repo/pull/42"}`))
	case r.Method == http.MethodPost && r.URL.Path == "/repos/octo/repo/issues/42/comments":
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":777,"html_url":"https://github.com/octo/repo/issues/42#issuecomment-777"}`))
	case r.Method == http.MethodPut && r.URL.Path == "/repos/octo/repo/pulls/42/merge":
		_, _ = w.Write([]byte(`{"merged":true,"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"` + githubPlanted + `"}`))
	}
}

func (a *githubPluginAPI) setHandler(fn func(w http.ResponseWriter, r *http.Request)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.handler = fn
}

func (a *githubPluginAPI) recorded() []githubAPICall {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]githubAPICall(nil), a.calls...)
}

func (a *githubPluginAPI) resetCalls() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = nil
}

func (a *githubPluginAPI) client() *http.Client {
	transport, ok := a.server.Client().Transport.(*http.Transport)
	if !ok {
		return a.server.Client()
	}
	clone := transport.Clone()
	address := a.server.Listener.Addr().String()
	dialer := &net.Dialer{}
	clone.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, address)
	}
	clone.TLSClientConfig.ServerName = "example.com"
	return &http.Client{Transport: clone}
}

type githubBearerStrategy struct{}

func (githubBearerStrategy) Ready(context.Context) error { return nil }

func (githubBearerStrategy) Authorize(_ context.Context, req *http.Request) error {
	req.Header.Set("Authorization", "Bearer "+githubPluginBearer)
	return nil
}

type githubPluginFixture struct {
	h       *mcpHarness
	api     *githubPluginAPI
	starter connector.Starter
	process *processStarter
	manager *connector.Manager
	bundle  string
}

func githubConnectorConfig(t *testing.T, bundle string) connector.Config {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(bundle, plugin.ManifestFile))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	manifest, err := plugin.ParseManifest(data)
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
		Auth:            githubBearerStrategy{},
		AuthHosts:       manifest.Auth.Hosts,
	}
	for i := range manifest.Tools {
		tool := &manifest.Tools[i]
		cfg.Tools = append(cfg.Tools, connector.Tool{
			Name:            tool.Name,
			Description:     tool.Description,
			Effect:          tool.Tier == plugin.TierEffect,
			Display:         tool.Display,
			ExactDisplay:    tool.ExactDisplay,
			NoStandingGrant: tool.NoStandingGrant,
		})
	}
	return cfg
}

func registerGitHubPluginOnBroker(t *testing.T, broker *toolbroker.Broker, api *githubPluginAPI) *connector.Manager {
	t.Helper()
	if api == nil {
		api = newGitHubPluginAPI(t)
	}
	broker.RegisterSecret(githubPluginBearer)
	bundle := buildGitHubBundle(t)
	manager, err := connector.NewManager(&connector.ManagerOptions{
		Broker:     broker,
		Logger:     slog.New(slog.DiscardHandler),
		Starter:    &processStarter{},
		HTTPClient: api.client(),
		Validator:  mcp.MakeValidator,
		Plugins:    []connector.Config{githubConnectorConfig(t, bundle)},
	})
	if err != nil {
		t.Fatalf("connector.NewManager: %v", err)
	}
	_ = manager.Start(t.Context())
	t.Cleanup(func() { _ = manager.Close(context.WithoutCancel(t.Context())) })
	if statuses := manager.Statuses(); len(statuses) != 1 || statuses[0].Code != "" || !statuses[0].Connected || len(statuses[0].Drift) != 0 {
		t.Fatalf("statuses = %+v", statuses)
	}
	return manager
}

func newGitHubPluginFixture(t *testing.T, starter connector.Starter) *githubPluginFixture {
	t.Helper()
	f := &githubPluginFixture{h: newMCPHarness(t, nil), api: newGitHubPluginAPI(t), process: &processStarter{}}
	f.starter = starter
	if f.starter == nil {
		f.starter = f.process
	}
	f.h.executor.Broker().RegisterSecret(githubPluginBearer)
	f.bundle = buildGitHubBundle(t)
	manager, err := connector.NewManager(&connector.ManagerOptions{
		Broker:     f.h.executor.Broker(),
		Logger:     slog.New(slog.DiscardHandler),
		Starter:    f.starter,
		HTTPClient: f.api.client(),
		Validator:  mcp.MakeValidator,
		Plugins:    []connector.Config{githubConnectorConfig(t, f.bundle)},
	})
	if err != nil {
		t.Fatalf("connector.NewManager: %v", err)
	}
	_ = manager.Start(t.Context())
	f.manager = manager
	t.Cleanup(func() { _ = manager.Close(context.WithoutCancel(t.Context())) })
	if statuses := manager.Statuses(); len(statuses) != 1 || statuses[0].Code != "" || !statuses[0].Connected || len(statuses[0].Drift) != 0 {
		t.Fatalf("statuses = %+v", statuses)
	}
	names := f.h.toolNames()
	for _, tool := range []string{"list_prs", "get_pr", "get_pr_diff", "list_pr_files", "list_pr_reviews", "list_issues", "get_issue", "get_ci_status", "create_pr", "comment", "merge"} {
		if !slices.Contains(names, "plugin_github_"+tool) {
			t.Fatalf("tool %s is not registered: %v", tool, names)
		}
	}
	return f
}

type githubCallReq struct {
	tool  string
	id    string
	class principal.Class
	args  any
}

func (f *githubPluginFixture) invoke(t *testing.T, req *githubCallReq) (harness.BuiltinToolResult, error) {
	t.Helper()
	raw, err := json.Marshal(req.args)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	class := req.class
	if class == "" {
		class = principal.ClassOwner
	}
	return f.h.executor.Execute(t.Context(), &harness.BuiltinToolRequest{
		RequestID:       req.id,
		TurnID:          "turn-" + req.id,
		SessionID:       "session-1",
		PrincipalID:     "owner-1",
		PrincipalClass:  class,
		ToolName:        "plugin_github_" + req.tool,
		ToolVersion:     "v1",
		Arguments:       raw,
		Trust:           string(approval.TrustDerivedUntrusted),
		IdempotencyKey:  "key-" + req.id,
		EventInvocation: "inv-" + req.id,
		EventBranch:     "main",
		EventAuthor:     "agent",
	})
}
