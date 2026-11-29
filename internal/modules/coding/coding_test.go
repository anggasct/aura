package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubPersonas struct {
	defs map[string]auraagent.Definition
}

func (s stubPersonas) Lookup(id string) (auraagent.Definition, bool) {
	def, ok := s.defs[id]
	return def, ok
}

type stubScreen struct {
	values []string
}

func (s stubScreen) Contains(text string) bool {
	for _, v := range s.values {
		if v != "" && strings.Contains(text, v) {
			return true
		}
	}
	return false
}

type stubSecretSource struct {
	values []string
	err    error
}

func (s stubSecretSource) Snapshot(context.Context) (secret.Screen, error) {
	if s.err != nil {
		return nil, s.err
	}
	return stubScreen{values: s.values}, nil
}

func writeRepoFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", rel, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

func newTestModule(t *testing.T, cfg *Config, personas map[string]auraagent.Definition, secrets secret.Source) *Module {
	t.Helper()
	mod, err := New(&Deps{
		Config:   cfg,
		Personas: stubPersonas{defs: personas},
		Secrets:  secrets,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return mod
}

func ownerReq(t *testing.T, toolName string, args map[string]any) *toolbroker.ToolRequest {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	return &toolbroker.ToolRequest{
		RequestID:      "req-1",
		TurnID:         "turn-1",
		SessionID:      "sess-1",
		AgentID:        "main",
		PrincipalClass: principal.ClassOwner,
		ToolName:       toolName,
		ToolVersion:    tools.Version,
		Arguments:      raw,
	}
}

func TestRepoReadFileAndListDirBoundsAndLineRanges(t *testing.T) {
	repoDir := t.TempDir()
	writeRepoFile(t, repoDir, "hello.txt", "line1\nline2\nline3\nline4\nline5\n")
	writeRepoFile(t, repoDir, "bin.dat", "abc\x00def")
	writeRepoFile(t, repoDir, "badutf8.txt", string([]byte{0xff, 0xfe, 0xfd}))
	writeRepoFile(t, repoDir, "sub/a.txt", "a")
	writeRepoFile(t, repoDir, "sub/b.txt", "b")
	writeRepoFile(t, repoDir, "sub/c.txt", "c")
	writeRepoFile(t, repoDir, "big.txt", strings.Repeat("abcdefghij\n", (maxReadScanBytes/11)+50))
	if err := os.Symlink(filepath.Join(repoDir, "hello.txt"), filepath.Join(repoDir, "sub", "link.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	cfg := Default()
	cfg.Repos = []RepoConfig{{Alias: "demo", Path: repoDir, Description: "demo repo"}}
	mod := newTestModule(t, cfg, map[string]auraagent.Definition{
		"main": {ID: "main", Audience: auraagent.AudienceOwner, Repos: []string{"demo"}},
	}, stubSecretSource{})

	res, err := mod.handleReadFile(t.Context(), ownerReq(t, ReadFileToolName, map[string]any{
		"repo": "demo", "path": "hello.txt", "start_line": 2, "end_line": 4,
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("read line range: %v", err)
	}
	if !res.Untrusted {
		t.Fatal("read result must be marked Untrusted")
	}
	var out ReadFileResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Content != "line2\nline3\nline4\n" || out.StartLine != 2 || out.EndLine != 4 || out.TotalLines != 5 || out.Truncated {
		t.Fatalf("unexpected read result: %+v", out)
	}

	res, err = mod.handleReadFile(t.Context(), ownerReq(t, ReadFileToolName, map[string]any{
		"repo": "demo", "path": "hello.txt", "max_bytes": 10,
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("read max_bytes: %v", err)
	}
	out = ReadFileResult{}
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !out.Truncated || len(out.Content) > 10 {
		t.Fatalf("expected truncated <=10 bytes, got %+v", out)
	}

	res, err = mod.handleReadFile(t.Context(), ownerReq(t, ReadFileToolName, map[string]any{
		"repo": "demo", "path": "big.txt",
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("read big.txt: %v", err)
	}
	out = ReadFileResult{}
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !out.Truncated {
		t.Fatalf("expected big.txt to be truncated, got %+v", out)
	}

	for _, bad := range []string{"bin.dat", "badutf8.txt", "sub"} {
		_, err := mod.handleReadFile(t.Context(), ownerReq(t, ReadFileToolName, map[string]any{
			"repo": "demo", "path": bad,
		}), approval.Constraints{})
		if !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
			t.Fatalf("read %q err = %v, want invalid_argument", bad, err)
		}
	}

	listRes, err := mod.handleListDir(t.Context(), ownerReq(t, ListDirToolName, map[string]any{
		"repo": "demo", "path": "sub", "max_entries": 2,
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("list_dir: %v", err)
	}
	var listOut ListDirResult
	if err := json.Unmarshal(listRes.Output, &listOut); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !listOut.Truncated || len(listOut.Entries) != 2 || listOut.Entries[0].Name >= listOut.Entries[1].Name {
		t.Fatalf("unexpected bounded list: %+v", listOut)
	}

	fullListRes, err := mod.handleListDir(t.Context(), ownerReq(t, ListDirToolName, map[string]any{
		"repo": "demo", "path": "sub",
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("list_dir full: %v", err)
	}
	listOut = ListDirResult{}
	if err := json.Unmarshal(fullListRes.Output, &listOut); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	foundSymlink := false
	for _, entry := range listOut.Entries {
		if entry.Name == "link.txt" && entry.Kind == "symlink" && entry.Size == 0 {
			foundSymlink = true
		}
	}
	if !foundSymlink {
		t.Fatalf("expected link.txt reported as symlink without following, got %+v", listOut.Entries)
	}

	splitUTF8 := append([]byte("hello "), []byte("é")[:1]...)
	if got := string(trimIncompleteUTF8Tail(splitUTF8)); got != "hello " {
		t.Fatalf("trimIncompleteUTF8Tail(split rune) = %q, want %q", got, "hello ")
	}
	if !isBinaryOrInvalidUTF8(trimIncompleteUTF8Tail([]byte{0xff, 'a', 'b', 'c', 'd'})) {
		t.Fatal("invalid UTF-8 earlier in buffer must still be rejected")
	}
}

func TestListDirBoundsLargeDirectoryWithoutFullListing(t *testing.T) {
	repoDir := t.TempDir()
	for i := range 200 {
		writeRepoFile(t, repoDir, fmt.Sprintf("many/file-%03d.txt", i), "x")
	}
	writeRepoFile(t, repoDir, "many/.env", "SECRET=1")

	cfg := Default()
	cfg.MaxDirEntries = 15
	cfg.Repos = []RepoConfig{{Alias: "demo", Path: repoDir}}
	mod := newTestModule(t, cfg, map[string]auraagent.Definition{
		"main": {ID: "main", Audience: auraagent.AudienceOwner, Repos: []string{"demo"}},
	}, stubSecretSource{})

	res, err := mod.handleListDir(t.Context(), ownerReq(t, ListDirToolName, map[string]any{
		"repo": "demo", "path": "many", "max_entries": 100,
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("list_dir: %v", err)
	}
	var out ListDirResult
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !out.Truncated || len(out.Entries) != 15 {
		t.Fatalf("expected truncated list of 15 entries, got len=%d truncated=%t", len(out.Entries), out.Truncated)
	}
	for i, entry := range out.Entries {
		if IsDeniedPath(entry.Path) {
			t.Fatalf("denied entry leaked: %+v", entry)
		}
		if i > 0 && out.Entries[i-1].Name >= entry.Name {
			t.Fatalf("entries not sorted at %d: %q >= %q", i, out.Entries[i-1].Name, entry.Name)
		}
	}
}

func TestRepoGrepSearchAndFindFilesBoundedAndPureGo(t *testing.T) {
	repoDir := t.TempDir()
	writeRepoFile(t, repoDir, "a.go", "package a\nfunc OpenRoot() {}\nfunc openroot() {}\n")
	writeRepoFile(t, repoDir, "b.txt", "OpenRoot in text\n")
	writeRepoFile(t, repoDir, "deep/one/two/c.go", "package two\nfunc OpenRoot() {}\n")
	writeRepoFile(t, repoDir, "bin.go", "OpenRoot\x00binary")
	writeRepoFile(t, repoDir, ".git/config", "OpenRoot inside git\n")

	cfg := Default()
	cfg.Repos = []RepoConfig{{Alias: "demo", Path: repoDir}}
	mod := newTestModule(t, cfg, map[string]auraagent.Definition{
		"main": {ID: "main", Audience: auraagent.AudienceOwner, Repos: []string{"demo"}},
	}, stubSecretSource{})

	res, err := mod.handleGrep(t.Context(), ownerReq(t, GrepToolName, map[string]any{
		"repo": "demo", "query": "OpenRoot", "include": "*.go",
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("grep literal: %v", err)
	}
	var grepOut GrepResult
	if err := json.Unmarshal(res.Output, &grepOut); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(grepOut.Matches) != 2 || grepOut.Truncated {
		t.Fatalf("grep *.go = %+v, want 2 matches", grepOut)
	}

	res, err = mod.handleGrep(t.Context(), ownerReq(t, GrepToolName, map[string]any{
		"repo": "demo", "query": "open[A-Z]oot", "regex": true, "case_sensitive": false, "max_matches": 2,
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("grep regex: %v", err)
	}
	grepOut = GrepResult{}
	if err := json.Unmarshal(res.Output, &grepOut); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !grepOut.Truncated || grepOut.TruncatedReason != "max_matches" || len(grepOut.Matches) != 2 {
		t.Fatalf("grep max_matches = %+v", grepOut)
	}

	findRes, err := mod.handleFindFiles(t.Context(), ownerReq(t, FindToolName, map[string]any{
		"repo": "demo", "pattern": "*.go", "max_depth": 2,
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("find_files: %v", err)
	}
	var findOut FindFilesResult
	if err := json.Unmarshal(findRes.Output, &findOut); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(findOut.Files) != 2 {
		t.Fatalf("find depth 2 = %+v, want a.go and bin.go only", findOut)
	}

	cfgSmall := Default()
	cfgSmall.MaxSearchFiles = 1
	cfgSmall.Repos = []RepoConfig{{Alias: "demo", Path: repoDir}}
	modSmall := newTestModule(t, cfgSmall, map[string]auraagent.Definition{
		"main": {ID: "main", Audience: auraagent.AudienceOwner, Repos: []string{"demo"}},
	}, stubSecretSource{})
	res, err = modSmall.handleGrep(t.Context(), ownerReq(t, GrepToolName, map[string]any{
		"repo": "demo", "query": "OpenRoot",
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("grep max_files: %v", err)
	}
	grepOut = GrepResult{}
	if err := json.Unmarshal(res.Output, &grepOut); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !grepOut.Truncated || grepOut.TruncatedReason != "max_files" {
		t.Fatalf("expected max_files truncation, got %+v", grepOut)
	}

	cancelledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	res, err = mod.handleGrep(cancelledCtx, ownerReq(t, GrepToolName, map[string]any{
		"repo": "demo", "query": "OpenRoot",
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("grep timeout: %v", err)
	}
	grepOut = GrepResult{}
	if err := json.Unmarshal(res.Output, &grepOut); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !grepOut.Truncated || grepOut.TruncatedReason != "timeout" {
		t.Fatalf("expected timeout truncation, got %+v", grepOut)
	}

	cfgBytes := Default()
	cfgBytes.MaxSearchBytes = MinMaxSearchBytes
	cfgBytes.SearchTimeout = configkit.Duration(5 * time.Second)
	cfgBytes.Repos = []RepoConfig{{Alias: "demo", Path: repoDir}}
	writeRepoFile(t, repoDir, "huge1.txt", strings.Repeat("x", int(MinMaxSearchBytes)+10))
	modBytes := newTestModule(t, cfgBytes, map[string]auraagent.Definition{
		"main": {ID: "main", Audience: auraagent.AudienceOwner, Repos: []string{"demo"}},
	}, stubSecretSource{})
	res, err = modBytes.handleGrep(t.Context(), ownerReq(t, GrepToolName, map[string]any{
		"repo": "demo", "query": "zzzzzz",
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("grep max_bytes: %v", err)
	}
	grepOut = GrepResult{}
	if err := json.Unmarshal(res.Output, &grepOut); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !grepOut.Truncated || grepOut.TruncatedReason != "max_bytes" {
		t.Fatalf("expected max_bytes truncation, got %+v", grepOut)
	}
}

func TestRepoConfinementRefusesSymlinkEscapeAndIntraRepoDenyBypass(t *testing.T) {
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("OUTSIDE_MARKER"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}

	repoDir := t.TempDir()
	writeRepoFile(t, repoDir, ".env", "ENV_MARKER=1\n")
	writeRepoFile(t, repoDir, ".git/config", "GIT_MARKER=1\n")
	writeRepoFile(t, repoDir, "docs/ok.txt", "safe\n")
	if err := os.Symlink(outsideFile, filepath.Join(repoDir, "escape.txt")); err != nil {
		t.Fatalf("symlink outside: %v", err)
	}
	if err := os.Symlink(filepath.Join("..", ".env"), filepath.Join(repoDir, "docs", "safe.txt")); err != nil {
		t.Fatalf("symlink intra-repo .env: %v", err)
	}
	if err := os.Symlink(filepath.Join("..", ".git", "config"), filepath.Join(repoDir, "docs", "gitcfg.txt")); err != nil {
		t.Fatalf("symlink intra-repo .git/config: %v", err)
	}

	symlinkRoot := filepath.Join(t.TempDir(), "linked-repo")
	if err := os.Symlink(repoDir, symlinkRoot); err != nil {
		t.Fatalf("symlink root: %v", err)
	}

	cfg := Default()
	cfg.Repos = []RepoConfig{
		{Alias: "demo", Path: repoDir},
		{Alias: "linked", Path: symlinkRoot},
	}
	mod := newTestModule(t, cfg, map[string]auraagent.Definition{
		"main": {ID: "main", Audience: auraagent.AudienceOwner, Repos: []string{"demo", "linked"}},
	}, stubSecretSource{})

	for _, badPath := range []string{
		"escape.txt",
		"docs/safe.txt",
		"docs/gitcfg.txt",
		"../outside.txt",
		"docs/../../outside.txt",
		"/etc/passwd",
		`docs\ok.txt`,
		"docs/ok\x00.txt",
	} {
		_, err := mod.handleReadFile(t.Context(), ownerReq(t, ReadFileToolName, map[string]any{
			"repo": "demo", "path": badPath,
		}), approval.Constraints{})
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("read %q err = %v, want policy_denied", badPath, err)
		}
		if strings.Contains(err.Error(), repoDir) || strings.Contains(err.Error(), outsideDir) {
			t.Fatalf("error leaked host path: %v", err)
		}
	}

	_, err := mod.handleReadFile(t.Context(), ownerReq(t, ReadFileToolName, map[string]any{
		"repo": "linked", "path": "docs/ok.txt",
	}), approval.Constraints{})
	if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("symlinked repo root err = %v, want policy_denied", err)
	}

	res, err := mod.handleGrep(t.Context(), ownerReq(t, GrepToolName, map[string]any{
		"repo": "demo", "query": "MARKER",
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	var grepOut GrepResult
	if err := json.Unmarshal(res.Output, &grepOut); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(grepOut.Matches) != 0 {
		t.Fatalf("grep followed symlink or denied path: %+v", grepOut.Matches)
	}
}

func TestRepoHardDenyListAndSecretScreening(t *testing.T) {
	repoDir := t.TempDir()
	deniedPaths := []string{
		".env",
		".ENV.local",
		"sub/.env.production",
		".envrc",
		".envrc.local",
		"certs/server.pem",
		"tls/private.key",
		"certs/auth.p8",
		"secrets/token.txt",
		"SECRETS/db.yaml",
		".git/config",
		".git/HEAD",
		"id_rsa",
		"kubeconfig",
		".npmrc",
		"terraform.tfvars",
		"service-account-prod.json",
	}
	for _, rel := range deniedPaths {
		writeRepoFile(t, repoDir, rel, "DENIED_CONTENT\n")
	}
	writeRepoFile(t, repoDir, "clean.go", "package main\nfunc Hello() {}\n")
	writeRepoFile(t, repoDir, "leaked_pattern.go", "package main\nconst key = \"-----BEGIN RSA PRIVATE KEY-----\"\n")
	writeRepoFile(t, repoDir, "leaked_vault.go", "package main\nconst secretVal = \"SUPER_SECRET_BOT_TOKEN_987654\"\n")
	writeRepoFile(t, repoDir, "notes_SUPER_SECRET_BOT_TOKEN_987654.go", "package main\nfunc NamedAfterSecret() {}\n")

	cfg := Default()
	cfg.Repos = []RepoConfig{{Alias: "demo", Path: repoDir}}
	mod := newTestModule(t, cfg, map[string]auraagent.Definition{
		"main": {ID: "main", Audience: auraagent.AudienceOwner, Repos: []string{"demo"}},
	}, stubSecretSource{values: []string{"SUPER_SECRET_BOT_TOKEN_987654"}})

	for _, rel := range append(deniedPaths, "nonexistent/.env") {
		_, err := mod.handleReadFile(t.Context(), ownerReq(t, ReadFileToolName, map[string]any{
			"repo": "demo", "path": rel,
		}), approval.Constraints{})
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("read denied %q err = %v, want policy_denied", rel, err)
		}
	}

	findRes, err := mod.handleFindFiles(t.Context(), ownerReq(t, FindToolName, map[string]any{
		"repo": "demo",
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("find_files: %v", err)
	}
	var findOut FindFilesResult
	if err := json.Unmarshal(findRes.Output, &findOut); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, f := range findOut.Files {
		if IsDeniedPath(f.Path) {
			t.Fatalf("find_files exposed denied path %q", f.Path)
		}
	}

	for _, secretFile := range []string{"leaked_pattern.go", "leaked_vault.go"} {
		_, err := mod.handleReadFile(t.Context(), ownerReq(t, ReadFileToolName, map[string]any{
			"repo": "demo", "path": secretFile,
		}), approval.Constraints{})
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("read %q err = %v, want policy_denied", secretFile, err)
		}
	}

	grepRes, err := mod.handleGrep(t.Context(), ownerReq(t, GrepToolName, map[string]any{
		"repo": "demo", "query": "package main",
	}), approval.Constraints{})
	if err != nil {
		t.Fatalf("grep: %v", err)
	}
	var grepOut GrepResult
	if err := json.Unmarshal(grepRes.Output, &grepOut); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if grepOut.ScreenedFiles != 3 || len(grepOut.Matches) != 1 || grepOut.Matches[0].Path != "clean.go" {
		t.Fatalf("expected 3 screened files and only clean.go match, got %+v", grepOut)
	}

	failMod := newTestModule(t, cfg, map[string]auraagent.Definition{
		"main": {ID: "main", Audience: auraagent.AudienceOwner, Repos: []string{"demo"}},
	}, stubSecretSource{err: errors.New("vault broken")})
	_, err = failMod.handleReadFile(t.Context(), ownerReq(t, ReadFileToolName, map[string]any{
		"repo": "demo", "path": "clean.go",
	}), approval.Constraints{})
	if !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
		t.Fatalf("failing snapshot err = %v, want capability_unavailable", err)
	}
}

func TestRepoToolsAudiencePersonaIsolationAndContext(t *testing.T) {
	repoA := t.TempDir()
	repoB := t.TempDir()
	writeRepoFile(t, repoA, "a.txt", "alpha")
	writeRepoFile(t, repoB, "b.txt", "beta")

	cfg := Default()
	cfg.Repos = []RepoConfig{
		{Alias: "alpha", Path: repoA, Description: "Alpha repository"},
		{Alias: "beta", Path: repoB, Description: "Beta repository"},
	}
	mod := newTestModule(t, cfg, map[string]auraagent.Definition{
		"main":    {ID: "main", Audience: auraagent.AudienceOwner, Repos: []string{"alpha"}},
		"trusted": {ID: "trusted", Audience: auraagent.AudienceTrusted},
		"norepo":  {ID: "norepo", Audience: auraagent.AudienceOwner},
	}, stubSecretSource{})

	deniedReqs := []*toolbroker.ToolRequest{
		{AgentID: "main", PrincipalClass: principal.ClassTrusted, Arguments: json.RawMessage(`{"repo":"alpha","path":"a.txt"}`)},
		{AgentID: "main", PrincipalClass: principal.ClassPublic, Arguments: json.RawMessage(`{"repo":"alpha","path":"a.txt"}`)},
		{AgentID: "main", PrincipalClass: "", Arguments: json.RawMessage(`{"repo":"alpha","path":"a.txt"}`)},
		{AgentID: "unknown", PrincipalClass: principal.ClassOwner, Arguments: json.RawMessage(`{"repo":"alpha","path":"a.txt"}`)},
		{AgentID: "trusted", PrincipalClass: principal.ClassOwner, Arguments: json.RawMessage(`{"repo":"alpha","path":"a.txt"}`)},
		{AgentID: "main", PrincipalClass: principal.ClassOwner, Arguments: json.RawMessage(`{"repo":"beta","path":"b.txt"}`)},
	}
	for i, req := range deniedReqs {
		_, err := mod.handleReadFile(t.Context(), req, approval.Constraints{})
		if !fault.HasCode(err, toolbroker.ResultToolTierDenied) {
			t.Fatalf("case %d err = %v, want tool_tier_denied", i, err)
		}
		if strings.Contains(err.Error(), repoA) || strings.Contains(err.Error(), repoB) {
			t.Fatalf("case %d leaked host path: %v", i, err)
		}
	}

	blocks, err := mod.TurnContext(t.Context(), &turn.TurnRequest{
		AgentID: "main", PrincipalClass: principal.ClassOwner,
	})
	if err != nil || len(blocks) != 1 {
		t.Fatalf("TurnContext(main) = %+v, %v; want 1 block", blocks, err)
	}
	content := blocks[0].Content
	if !strings.Contains(content, "alpha: Alpha repository") || strings.Contains(content, "beta") || strings.Contains(content, repoA) || strings.Contains(content, repoB) {
		t.Fatalf("unexpected context content: %q", content)
	}

	for _, req := range []*turn.TurnRequest{
		{AgentID: "main", PrincipalClass: principal.ClassTrusted},
		{AgentID: "norepo", PrincipalClass: principal.ClassOwner},
		{AgentID: "trusted", PrincipalClass: principal.ClassOwner},
	} {
		got, err := mod.TurnContext(t.Context(), req)
		if err != nil || len(got) != 0 {
			t.Fatalf("TurnContext(%+v) = %+v, %v; want empty", req, got, err)
		}
	}
}

func TestRepoToolCallsTaintTurnAndSession(t *testing.T) {
	for _, def := range ToolDefinitions() {
		if !def.UntrustedOutput || !def.ResultMayTaint() {
			t.Fatalf("tool %q must declare UntrustedOutput=true and ResultMayTaint()=true", def.Name)
		}
	}
	repoDir := t.TempDir()
	writeRepoFile(t, repoDir, "main.go", "package main\n")
	cfg := Default()
	cfg.Repos = []RepoConfig{{Alias: "demo", Path: repoDir}}
	mod := newTestModule(t, cfg, map[string]auraagent.Definition{
		"main": {ID: "main", Audience: auraagent.AudienceOwner, Repos: []string{"demo"}},
	}, stubSecretSource{})

	for _, tc := range []struct {
		name string
		call func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error)
		args map[string]any
	}{
		{ReadFileToolName, mod.handleReadFile, map[string]any{"repo": "demo", "path": "main.go"}},
		{ListDirToolName, mod.handleListDir, map[string]any{"repo": "demo"}},
		{GrepToolName, mod.handleGrep, map[string]any{"repo": "demo", "query": "package"}},
		{FindToolName, mod.handleFindFiles, map[string]any{"repo": "demo"}},
	} {
		res, err := tc.call(t.Context(), ownerReq(t, tc.name, tc.args), approval.Constraints{})
		if err != nil {
			t.Fatalf("%s failed: %v", tc.name, err)
		}
		if !res.Untrusted {
			t.Fatalf("%s result Untrusted = false, want true", tc.name)
		}
	}
}
