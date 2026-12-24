package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/app"
)

func execute(t *testing.T, args ...string) (stdout string, err error) {
	t.Helper()
	root := NewRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	err = root.Execute()
	return out.String(), err
}

func exitCodeOf(t *testing.T, args ...string) int {
	t.Helper()
	root := NewRootCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(args)
	return app.ExitCode(root, args, root.Execute())
}

func TestVersionCommand(t *testing.T) {
	out, err := execute(t, "version")
	if err != nil {
		t.Fatalf("version: %v", err)
	}
	wantProfile := "profile:  core"
	wantCaps := "capabilities: provider-search, public-web"
	if runtime.GOOS == "linux" {
		wantProfile = "profile:  native-linux"
		wantCaps = "capabilities: browser-linux, code-interpreter, desktop-linux, exec-linux, matrix-native, provider-search, public-web, voice-native, workspace-read, workspace-write"
	}
	for _, want := range []string{"aura dev", "commit:", "built:", "go:", "platform:", wantProfile, wantCaps} {
		if !strings.Contains(out, want) {
			t.Errorf("version output missing %q:\n%s", want, out)
		}
	}
}

func TestChatWithoutModelFailsLoudly(t *testing.T) {
	_, err := execute(t, "chat", "--config", "../../testdata/config/does-not-exist.yaml")
	if err == nil {
		t.Fatal("expected chat to fail loudly, got nil")
	}
	if strings.Contains(err.Error(), "not yet implemented") {
		t.Errorf("chat is implemented; got stale stub message: %v", err)
	}
	if !strings.Contains(err.Error(), "file not found") {
		t.Errorf("expected chat to fail at config load, got: %v", err)
	}
}

func TestRootExecCommandMountsAllowlistSubcommands(t *testing.T) {
	out, err := execute(t, "exec", "--help")
	if err != nil {
		t.Fatalf("exec --help: %v", err)
	}
	for _, sub := range []string{"allow-list", "allow-add", "allow-revoke"} {
		if !strings.Contains(out, sub) {
			t.Errorf("exec --help missing %q:\n%s", sub, out)
		}
	}
}

func TestUnknownCommand(t *testing.T) {
	if _, err := execute(t, "bogus"); err == nil {
		t.Fatal("expected error for unknown command, got nil")
	}
}

func TestRootHasNoDurableCommand(t *testing.T) {
	_, err := execute(t, "durable", "status")
	if err == nil {
		t.Fatal("expected error for the removed durable command, got nil")
	}
	if !strings.Contains(err.Error(), `unknown command "durable"`) {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestServerInvalidConfig(t *testing.T) {
	_, err := execute(t, "server", "--config", "../../testdata/config/unknown_keys.yaml")
	if err == nil {
		t.Fatal("expected config error from server, got nil")
	}
	if !strings.Contains(err.Error(), "server.typo (line 4, column 3): config_unknown_key: unknown key") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestServerMissingExplicitConfig(t *testing.T) {
	_, err := execute(t, "server", "--config", "../../testdata/config/does-not-exist.yaml")
	if err == nil {
		t.Fatal("expected file-not-found error from server, got nil")
	}
	if !strings.Contains(err.Error(), "file not found") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestUpdateCommandCheckAndFlags(t *testing.T) {
	helpOut, err := execute(t, "update", "--help")
	if err != nil {
		t.Fatalf("update --help: %v", err)
	}
	for _, flag := range []string{"--check", "--rollback", "--no-restart", "--ready-timeout", "--keep-backups", "--json"} {
		if !strings.Contains(helpOut, flag) {
			t.Errorf("update --help missing %q:\n%s", flag, helpOut)
		}
	}

	if code := exitCodeOf(t, "update", "--ready-timeout", "not-a-duration"); code != 2 {
		t.Fatalf("invalid --ready-timeout exit code = %d, want 2", code)
	}
	if code := exitCodeOf(t, "update", "--ready-timeout", ""); code != 2 {
		t.Fatalf("empty --ready-timeout exit code = %d, want 2", code)
	}
	if code := exitCodeOf(t, "update", "--check", "--rollback"); code != 2 {
		t.Fatalf("--check --rollback exit code = %d, want 2", code)
	}
	if code := exitCodeOf(t, "update", "--finalize-job", "--check"); code != 2 {
		t.Fatalf("--finalize-job --check exit code = %d, want 2", code)
	}
	if code := exitCodeOf(t, "update", "--finalize-job", "--rollback"); code != 2 {
		t.Fatalf("--finalize-job --rollback exit code = %d, want 2", code)
	}
	if !strings.Contains(helpOut, "--finalize-job") {
		t.Errorf("update --help missing --finalize-job:\n%s", helpOut)
	}

	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		return
	}
	asset := "aura-" + runtime.GOOS + "-" + runtime.GOARCH + ".tar.gz"
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/anggasct/aura/releases/latest":
			http.NotFound(w, r)
		case "/repos/anggasct/aura/releases/tags/server-latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":         "server-latest",
				"target_commitish": "fc1d09f75dd6464c795d5c4128bf6e0bb22acce9",
				"assets": []map[string]any{
					{"name": asset, "browser_download_url": srv.URL + "/" + asset},
					{"name": "SHA256SUMS.txt", "browser_download_url": srv.URL + "/SHA256SUMS.txt"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("AURA_API_BASE_URL", srv.URL)

	if _, err := execute(t, "update", "--check", "--json"); err == nil || !strings.Contains(err.Error(), "selfupdate_signature_invalid") {
		t.Fatalf("expected unsigned update --check to fail closed with selfupdate_signature_invalid, got %v", err)
	}
}
