package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/mcp"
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
	if _, err := os.Stat(filepath.Join(dataRoot, "mcp", "trust.json")); !os.IsNotExist(err) {
		t.Errorf("listing wrote trust state: %v", err)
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

func TestMCPTrustApproveBindsToCurrentDigest(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := writeMCPConfig(t, dataRoot, "--token="+mcpSecretArg, "")

	out, err := runMCPCommand(t, "mcp", "trust", "approve", "docs", "--config", cfg)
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

	again, err := runMCPCommand(t, "mcp", "trust", "approve", "docs", "--config", cfg)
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
	if _, err := runMCPCommand(t, "mcp", "trust", "approve", "docs", "--config", edited); err != nil {
		t.Fatalf("approve after edit: %v", err)
	}
	if got := listMCPJSON(t, edited).Rows[0].State; got != "approved" {
		t.Fatalf("state after re-approval = %q", got)
	}
}

func TestMCPTrustFileIsOwnerOnlyAndAtomic(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := writeMCPConfig(t, dataRoot, "--x", "")
	for _, name := range []string{"docs", "remote"} {
		if _, err := execute(t, "mcp", "trust", "approve", name, "--config", cfg); err != nil {
			t.Fatalf("approve %s: %v", name, err)
		}
	}
	dir := filepath.Join(dataRoot, "mcp")
	info, err := os.Stat(filepath.Join(dir, "trust.json"))
	if err != nil {
		t.Fatalf("trust file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("trust file mode = %o, want 600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("trust dir: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("trust dir mode = %o, want 700", dirInfo.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Errorf("trust dir entries = %v, %v, want only trust.json", entries, err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "trust.json"))
	if err != nil {
		t.Fatalf("read trust file: %v", err)
	}
	for _, forbidden := range []string{mcpSecretEnv, mcpRemoteURL, "/usr/local/bin/docs-mcp", "API_KEY"} {
		if strings.Contains(string(raw), forbidden) {
			t.Errorf("trust file stores %q", forbidden)
		}
	}
}

func TestMCPTrustApprovesChangedToolSurface(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := writeMCPConfig(t, dataRoot, "--x", "")
	if _, err := execute(t, "mcp", "trust", "approve", "docs", "--config", cfg); err != nil {
		t.Fatalf("approve: %v", err)
	}
	registry, err := mcp.NewFileTrustRegistry(filepath.Join(dataRoot, "mcp", "trust.json"))
	if err != nil {
		t.Fatalf("NewFileTrustRegistry: %v", err)
	}
	if err := registry.SaveSessionTrust(t.Context(), "docs", "surface-2", nil, []string{"write", "read"}); err != nil {
		t.Fatalf("SaveSessionTrust: %v", err)
	}
	if got := listMCPJSON(t, cfg).Rows[0].State; got != "digest_changed" {
		t.Fatalf("state with a pending tool surface = %q", got)
	}
	out, err := execute(t, "mcp", "trust", "approve", "docs", "--config", cfg)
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
	if _, err := execute(t, "mcp", "trust", "approve", "docs", "--config", cfg); err != nil {
		t.Fatalf("approve: %v", err)
	}
	registry, err := mcp.NewFileTrustRegistry(filepath.Join(dataRoot, "mcp", "trust.json"))
	if err != nil {
		t.Fatalf("NewFileTrustRegistry: %v", err)
	}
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
	if _, err := execute(t, "mcp", "trust", "approve", "docs", "--config", cfg); err != nil {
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
	if _, err := execute(t, "mcp", "trust", "approve", "docs", "--config", cfg); err != nil {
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

func TestMCPListFailsOnCorruptTrustFile(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := writeMCPConfig(t, dataRoot, "--x", "")
	if err := os.MkdirAll(filepath.Join(dataRoot, "mcp"), 0o700); err != nil {
		t.Fatal(err)
	}
	corrupt := []byte("{broken")
	path := filepath.Join(dataRoot, "mcp", "trust.json")
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := execute(t, "mcp", "list", "--config", cfg); err == nil {
		t.Fatal("corrupt trust file listed as if empty")
	}
	if _, err := execute(t, "mcp", "trust", "approve", "docs", "--config", cfg); err == nil {
		t.Fatal("approval written over a corrupt trust file")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, corrupt) {
		t.Fatalf("corrupt trust file was modified: %q, %v", after, err)
	}
}
