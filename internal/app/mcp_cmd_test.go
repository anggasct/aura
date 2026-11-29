package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	mcpSecretArg = "sekrit-arg-value"
	mcpSecretEnv = "sekrit-env-value"
	mcpRemoteURL = "https://mcp.example.com/private/path"
)

func mcpServersYAML(args string) string {
	return `mcp:
  servers:
    - name: docs
      transport: stdio
      command: /usr/local/bin/docs-mcp
      args: ["` + args + `"]
      environment:
        API_KEY: ` + mcpSecretEnv + `
      capabilities: ["fs.read"]
    - name: remote
      transport: streamable_http
      url: ` + mcpRemoteURL + `
`
}

func writeMCPConfig(t *testing.T, dataRoot, args, extra string) string {
	t.Helper()
	cfg := writeAgentsConfig(t, "storage:\n  path: "+dataRoot+"\n"+mcpServersYAML(args)+extra)
	if _, err := os.Stat(filepath.Join(dataRoot, "aura.db")); os.IsNotExist(err) {
		seedConfiguredStorage(t, cfg)
	}
	return cfg
}

type mcpListJSON struct {
	Rows []struct {
		Name         string `json:"name"`
		Transport    string `json:"transport"`
		State        string `json:"state"`
		DigestPrefix string `json:"digest_prefix"`
		Tools        string `json:"tools"`
	} `json:"rows"`
}

func runMCPCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	restoreDefaultLogger(t)
	cmd := NewRootCommand()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func approveMCPCLI(t *testing.T, cfg, server string) (string, error) {
	t.Helper()
	preview, err := runMCPCommand(t, "mcp", "trust", "approve", server, "--config", cfg)
	if err != nil {
		return preview, err
	}
	code := extractConfirmCode(t, preview, "confirm with: aura mcp trust approve "+server+" --apply ")
	return runMCPCommand(t, "mcp", "trust", "approve", server, "--apply", code, "--config", cfg)
}

func openMCPTrustRegistryForTest(t *testing.T, dataRoot string) *mcp.SQLiteTrustRegistry {
	t.Helper()
	db, err := sqlite.Open(t.Context(), filepath.Join(dataRoot, "aura.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	registry, err := mcp.NewSQLiteTrustRegistry(db)
	if err != nil {
		t.Fatalf("NewSQLiteTrustRegistry: %v", err)
	}
	return registry
}

func listMCPJSON(t *testing.T, cfg string) mcpListJSON {
	t.Helper()
	out, err := runMCPCommand(t, "mcp", "list", "--json", "--config", cfg)
	if err != nil {
		t.Fatalf("mcp list --json: %v", err)
	}
	var decoded mcpListJSON
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	return decoded
}

func TestMCPListShowsStateWithoutSecrets(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := writeMCPConfig(t, dataRoot, "--token="+mcpSecretArg, "")

	text, err := runMCPCommand(t, "mcp", "list", "--config", cfg)
	if err != nil {
		t.Fatalf("mcp list: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != 3 {
		t.Fatalf("list output = %q", text)
	}
	for _, want := range []string{"docs", "stdio", "trust_required", "remote", "streamable_http"} {
		if !strings.Contains(text, want) {
			t.Errorf("list output lacks %q:\n%s", want, text)
		}
	}
	jsonOut, err := runMCPCommand(t, "mcp", "list", "--json", "--config", cfg)
	if err != nil {
		t.Fatalf("mcp list --json: %v", err)
	}
	for _, out := range []string{text, jsonOut} {
		for _, forbidden := range []string{mcpSecretArg, mcpSecretEnv, "mcp.example.com", "private/path", "https://", "/usr/local/bin", "API_KEY", "fs.read"} {
			if strings.Contains(out, forbidden) {
				t.Errorf("output leaks %q:\n%s", forbidden, out)
			}
		}
	}
	decoded := listMCPJSON(t, cfg)
	if len(decoded.Rows) != 2 {
		t.Fatalf("servers = %+v", decoded.Rows)
	}
	for _, server := range decoded.Rows {
		if server.State != "trust_required" || len(server.DigestPrefix) != 12 || server.Tools != "-" {
			t.Errorf("server = %+v", server)
		}
	}
	registry := openMCPTrustRegistryForTest(t, dataRoot)
	if _, err := registry.GetTrust(t.Context(), "docs"); err == nil {
		t.Error("listing wrote trust state")
	}
}

func TestMCPListWithoutServers(t *testing.T) {
	cfg := writeAgentsConfig(t, "storage:\n  path: "+t.TempDir()+"\n")
	seedConfiguredStorage(t, cfg)
	text, err := runMCPCommand(t, "mcp", "list", "--config", cfg)
	if err != nil || len(strings.Split(strings.TrimSpace(text), "\n")) != 1 {
		t.Fatalf("list = %q, %v", text, err)
	}
	if decoded := listMCPJSON(t, cfg); decoded.Rows == nil || len(decoded.Rows) != 0 {
		t.Fatalf("json servers = %#v, want an empty list", decoded.Rows)
	}
}

func TestMCPTrustApproveBindsToCurrentDigestAndRequiresCode(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := writeMCPConfig(t, dataRoot, "--token="+mcpSecretArg, "")

	preview, err := runMCPCommand(t, "mcp", "trust", "approve", "docs", "--config", cfg)
	if err != nil {
		t.Fatalf("approve preview: %v", err)
	}
	code := extractConfirmCode(t, preview, "confirm with: aura mcp trust approve docs --apply ")
	if _, err := runMCPCommand(t, "mcp", "trust", "approve", "docs", "--apply", "AAAA-BBBB", "--config", cfg); !fault.HasCode(err, operation.ErrorCodeConfirmation) {
		t.Fatalf("wrong code = %v, want %s", err, operation.ErrorCodeConfirmation)
	}
	if states := listMCPJSON(t, cfg).Rows; states[0].State != "trust_required" {
		t.Fatalf("state after wrong code = %q, want trust_required", states[0].State)
	}

	out, err := runMCPCommand(t, "mcp", "trust", "approve", "docs", "--apply", code, "--config", cfg)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	for _, want := range []string{"server: docs", "transport: stdio", "change: approved", "takes effect at the next server start"} {
		if !strings.Contains(out, want) {
			t.Errorf("approve output lacks %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{mcpSecretArg, mcpSecretEnv, "/usr/local/bin"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("approve output leaks %q", forbidden)
		}
	}
	states := map[string]string{}
	for _, server := range listMCPJSON(t, cfg).Rows {
		states[server.Name] = server.State
	}
	if states["docs"] != "approved" || states["remote"] != "trust_required" {
		t.Fatalf("states after approve = %v", states)
	}

	again, err := approveMCPCLI(t, cfg, "docs")
	if err != nil || !strings.Contains(again, "change: already_approved") || !strings.Contains(again, "no change") {
		t.Fatalf("repeat approve = %q, %v", again, err)
	}

	edited := writeMCPConfig(t, dataRoot, "--token=other", "")
	states = map[string]string{}
	for _, server := range listMCPJSON(t, edited).Rows {
		states[server.Name] = server.State
	}
	if states["docs"] != "digest_changed" {
		t.Fatalf("state after edit = %v", states)
	}
	if _, err := approveMCPCLI(t, edited, "docs"); err != nil {
		t.Fatalf("approve after edit: %v", err)
	}
	if got := listMCPJSON(t, edited).Rows[0].State; got != "approved" {
		t.Fatalf("state after re-approval = %q", got)
	}
}

func TestMCPTrustStoredInSQLiteWithoutSecrets(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := writeMCPConfig(t, dataRoot, "--x", "")
	for _, name := range []string{"docs", "remote"} {
		if _, err := approveMCPCLI(t, cfg, name); err != nil {
			t.Fatalf("approve %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dataRoot, "mcp", "trust.json")); !os.IsNotExist(err) {
		t.Errorf("unexpected legacy trust.json file created: %v", err)
	}
	registry := openMCPTrustRegistryForTest(t, dataRoot)
	for _, name := range []string{"docs", "remote"} {
		rec, err := registry.GetTrust(t.Context(), name)
		if err != nil {
			t.Fatalf("GetTrust(%s): %v", name, err)
		}
		raw, err := json.Marshal(rec)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		for _, forbidden := range []string{mcpSecretEnv, mcpRemoteURL, "/usr/local/bin/docs-mcp", "API_KEY"} {
			if strings.Contains(string(raw), forbidden) {
				t.Errorf("trust row stores %q", forbidden)
			}
		}
	}
}

func TestMCPTrustApprovesChangedToolSurface(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := writeMCPConfig(t, dataRoot, "--x", "")
	if _, err := approveMCPCLI(t, cfg, "docs"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	registry := openMCPTrustRegistryForTest(t, dataRoot)
	if err := registry.SaveSessionTrust(t.Context(), "docs", "surface-2", nil, []string{"write", "read"}); err != nil {
		t.Fatalf("SaveSessionTrust: %v", err)
	}
	if got := listMCPJSON(t, cfg).Rows[0].State; got != "digest_changed" {
		t.Fatalf("state with a pending tool surface = %q", got)
	}
	out, err := approveMCPCLI(t, cfg, "docs")
	if err != nil || !strings.Contains(out, "change: tool_surface_approved") || !strings.Contains(out, "read") || !strings.Contains(out, "write") {
		t.Fatalf("approve = %q, %v", out, err)
	}
	if got := listMCPJSON(t, cfg).Rows[0].State; got != "approved" {
		t.Fatalf("state after tool surface approval = %q", got)
	}
}

func TestMCPListShowsOnlyThePinnedToolSurface(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := writeMCPConfig(t, dataRoot, "--x", "")
	if _, err := approveMCPCLI(t, cfg, "docs"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	registry := openMCPTrustRegistryForTest(t, dataRoot)
	if err := registry.SaveSessionTrust(t.Context(), "docs", "surface-1", nil, []string{"write", "read"}); err != nil {
		t.Fatalf("SaveSessionTrust: %v", err)
	}
	if got := listMCPJSON(t, cfg).Rows[0]; got.Tools != "-" {
		t.Fatalf("tools of an unpinned surface = %q, want -", got.Tools)
	}
	if err := registry.Approve(t.Context(), "docs", "surface-1"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	decoded := listMCPJSON(t, cfg)
	if got := decoded.Rows[0].Tools; got != "read,write" {
		t.Fatalf("pinned tools = %q, want read,write", got)
	}
	if got := decoded.Rows[1].Tools; got != "-" {
		t.Fatalf("tools of a server without a record = %q, want -", got)
	}
	text, err := execute(t, "mcp", "list", "--config", cfg)
	if err != nil {
		t.Fatalf("mcp list: %v", err)
	}
	if !strings.Contains(text, "read,write") || !strings.Contains(text, "trust_required") {
		t.Fatalf("list output = %q", text)
	}
	if err := registry.SaveSessionTrust(t.Context(), "docs", "surface-2", nil, []string{"read", "write", "delete"}); err != nil {
		t.Fatalf("SaveSessionTrust drift: %v", err)
	}
	if got := listMCPJSON(t, cfg).Rows[0]; got.State != "digest_changed" || got.Tools != "-" {
		t.Fatalf("drifted server = %+v, want digest_changed with no pinned tools", got)
	}
}

func TestMCPTrustRevoke(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := writeMCPConfig(t, dataRoot, "--x", "")
	if _, err := approveMCPCLI(t, cfg, "docs"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	out, err := execute(t, "mcp", "trust", "revoke", "docs", "--config", cfg)
	if err != nil || !strings.Contains(out, "removed: true") || !strings.Contains(out, "takes effect at the next server start") {
		t.Fatalf("revoke = %q, %v", out, err)
	}
	if got := listMCPJSON(t, cfg).Rows[0].State; got != "trust_required" {
		t.Fatalf("state after revoke = %q", got)
	}
	out, err = execute(t, "mcp", "trust", "revoke", "docs", "--config", cfg)
	if err != nil || !strings.Contains(out, "removed: false") || !strings.Contains(out, "no change") {
		t.Fatalf("second revoke = %q, %v", out, err)
	}
}

func TestMCPTrustRevokeCleansRecordsOfRemovedServers(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := writeMCPConfig(t, dataRoot, "--x", "")
	if _, err := approveMCPCLI(t, cfg, "docs"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	without := writeAgentsConfig(t, "storage:\n  path: "+dataRoot+"\n")
	if out, err := execute(t, "mcp", "trust", "revoke", "docs", "--config", without); err != nil || !strings.Contains(out, "removed: true") {
		t.Fatalf("revoke of a removed server = %q, %v", out, err)
	}
}

func TestMCPTrustUnknownServersFailWithStableCode(t *testing.T) {
	cfg := writeMCPConfig(t, t.TempDir(), "--x", "")
	for _, args := range [][]string{
		{"mcp", "trust", "approve", "ghost", "--config", cfg},
		{"mcp", "trust", "revoke", "ghost", "--config", cfg},
	} {
		_, err := execute(t, args...)
		if err == nil || !strings.Contains(err.Error(), string(mcp.ErrConfigInvalid)) {
			t.Errorf("%v error = %v, want %s", args[2:4], err, mcp.ErrConfigInvalid)
		}
	}
	if _, err := execute(t, "mcp", "trust", "approve", "--config", cfg); err == nil {
		t.Error("approve without a server name accepted")
	}
}
