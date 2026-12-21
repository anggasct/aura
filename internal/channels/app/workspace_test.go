package appchannel_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type stubCheckpointReader struct {
	list []workspace.Checkpoint
	diff workspace.CheckpointDiff
}

func (s *stubCheckpointReader) Get(_ context.Context, checkpointID string) (workspace.Checkpoint, bool, error) {
	for i := range s.list {
		if s.list[i].ID == checkpointID {
			return s.list[i], true, nil
		}
	}
	return workspace.Checkpoint{}, false, nil
}

func (s *stubCheckpointReader) List(_ context.Context, _ string, _ int) ([]workspace.Checkpoint, error) {
	return s.list, nil
}

func (s *stubCheckpointReader) Diff(_ context.Context, checkpointID string) (workspace.CheckpointDiff, error) {
	if checkpointID == "missing" {
		return workspace.CheckpointDiff{}, fault.New(workspace.ErrorCodeCheckpointNotFound, "not found")
	}
	return s.diff, nil
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "core.hooksPath=/dev/null"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestWorkspaceInspectionJailDenyListBoundsAndVaultRedaction(t *testing.T) {
	_, devStore, _ := openWebAdminTestDB(t)
	_, ownerChatToken := registerTestWebDevice(t, devStore, appdevice.PlatformWeb, []string{
		appdevice.CapabilityChat,
	})
	_, noChatToken := registerTestWebDevice(t, devStore, appdevice.PlatformWeb, []string{
		appdevice.CapabilityApprovals,
	})

	wsDir := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret-outside"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	const secretVal = "sk-live-super-secret-value-987654321"
	vault := secret.New()
	vault.Set("api_key", secretVal)

	if err := os.MkdirAll(filepath.Join(wsDir, "src"), 0o700); err != nil {
		t.Fatalf("mkdir src: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "src", "main.go"), []byte("package main\nconst key = \""+secretVal+"\"\n"), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "binary.bin"), []byte{0x89, 'P', 'N', 'G', 0x00, 0x01, 0x02}, 0o600); err != nil {
		t.Fatalf("write binary.bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "large.txt"), []byte(strings.Repeat("a", 300*1024)), 0o600); err != nil {
		t.Fatalf("write large.txt: %v", err)
	}
	for _, denied := range []string{".env", ".env.local", ".envrc", "server.key", "cert.pem", "id_rsa", "id_ed25519", "aura.db", "aura.db-wal", "app-identity.key"} {
		if err := os.WriteFile(filepath.Join(wsDir, denied), []byte("secret"), 0o600); err != nil {
			t.Fatalf("write %s: %v", denied, err)
		}
	}
	if err := os.Symlink(outsideFile, filepath.Join(wsDir, "escape.txt")); err != nil {
		t.Fatalf("symlink escape: %v", err)
	}

	runGit(t, wsDir, "init")
	runGit(t, wsDir, "config", "user.email", "test@aura.local")
	runGit(t, wsDir, "config", "user.name", "Aura Test")
	runGit(t, wsDir, "add", "src/main.go", ".env", "server.key")
	runGit(t, wsDir, "commit", "-m", "init")
	if err := os.WriteFile(filepath.Join(wsDir, "src", "main.go"), []byte("package main\nconst key = \""+secretVal+"\"\nconst next = 2\n"), 0o600); err != nil {
		t.Fatalf("modify main.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, ".env"), []byte("UNREGISTERED_DB_PASS=super-leaked-env-val\n"), 0o600); err != nil {
		t.Fatalf("modify .env: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "server.key"), []byte("PRIVATE_KEY_UNREGISTERED_MATERIAL\n"), 0o600); err != nil {
		t.Fatalf("modify server.key: %v", err)
	}

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "http://127.0.0.1:8285"
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:        &cfg,
		Store:         devStore,
		WorkspaceRoot: wsDir,
		WorkspaceCheckpoints: &stubCheckpointReader{
			list: []workspace.Checkpoint{
				{
					ID:            "chk-1",
					SessionID:     "sess-1",
					EventSequence: 4,
					Kind:          workspace.CheckpointKindPreTurn,
					FileCount:     2,
					Label:         "before refactor",
					CreatedAt:     time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC),
				},
			},
			diff: workspace.CheckpointDiff{
				Modified: []string{"src/main.go"},
				DiffStat: "src/main.go | " + secretVal,
			},
		},
		SecretRedactor: vault,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	noCapReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/workspace/tree", http.NoBody)
	noCapReq.Header.Set("Authorization", "Bearer "+noChatToken)
	noCapRec := httptest.NewRecorder()
	h.ServeHTTP(noCapRec, noCapReq)
	if noCapRec.Code != http.StatusForbidden {
		t.Fatalf("missing chat capability status = %d, want 403", noCapRec.Code)
	}

	treeReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/workspace/tree?depth=3", http.NoBody)
	treeReq.Header.Set("Authorization", "Bearer "+ownerChatToken)
	treeRec := httptest.NewRecorder()
	h.ServeHTTP(treeRec, treeReq)
	if treeRec.Code != http.StatusOK {
		t.Fatalf("tree status = %d body=%s", treeRec.Code, treeRec.Body.String())
	}
	treeBody := treeRec.Body.String()
	for _, hidden := range []string{".env", "server.key", "cert.pem", "id_rsa", "id_ed25519", "aura.db", "app-identity.key", ".git", "escape.txt"} {
		if strings.Contains(treeBody, `"`+hidden+`"`) {
			t.Fatalf("tree unexpectedly exposed denied/symlink entry %q: %s", hidden, treeBody)
		}
	}
	if !strings.Contains(treeBody, `"src/main.go"`) {
		t.Fatalf("tree missing src/main.go: %s", treeBody)
	}

	for _, deniedPath := range []string{
		"../outside.txt",
		"/etc/passwd",
		"escape.txt",
		".env",
		".env.local",
		".envrc",
		"server.key",
		"cert.pem",
		"id_rsa",
		"id_ed25519",
		".git/config",
		"aura.db",
		"aura.db-wal",
		"app-identity.key",
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/workspace/file?path="+deniedPath, http.NoBody)
		req.Header.Set("Authorization", "Bearer "+ownerChatToken)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("file path=%q status = %d, want 403; body=%s", deniedPath, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), string(appchannel.ErrorCodeWorkspacePathDenied)) {
			t.Fatalf("file path=%q expected workspace_path_denied, got %s", deniedPath, rec.Body.String())
		}
	}

	fileReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/workspace/file?path=src/main.go", http.NoBody)
	fileReq.Header.Set("Authorization", "Bearer "+ownerChatToken)
	fileRec := httptest.NewRecorder()
	h.ServeHTTP(fileRec, fileReq)
	if fileRec.Code != http.StatusOK {
		t.Fatalf("file src/main.go status = %d body=%s", fileRec.Code, fileRec.Body.String())
	}
	if strings.Contains(fileRec.Body.String(), secretVal) {
		t.Fatalf("vault secret leaked in workspace file response")
	}

	largeReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/workspace/file?path=large.txt", http.NoBody)
	largeReq.Header.Set("Authorization", "Bearer "+ownerChatToken)
	largeRec := httptest.NewRecorder()
	h.ServeHTTP(largeRec, largeReq)
	if largeRec.Code != http.StatusOK {
		t.Fatalf("large.txt status = %d", largeRec.Code)
	}
	var largeResp struct {
		Truncated bool   `json:"truncated"`
		Content   string `json:"content"`
	}
	_ = json.Unmarshal(largeRec.Body.Bytes(), &largeResp)
	if !largeResp.Truncated || len(largeResp.Content) != 256*1024 {
		t.Fatalf("expected truncated=true and len=262144, got truncated=%v len=%d", largeResp.Truncated, len(largeResp.Content))
	}

	binReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/workspace/file?path=binary.bin", http.NoBody)
	binReq.Header.Set("Authorization", "Bearer "+ownerChatToken)
	binRec := httptest.NewRecorder()
	h.ServeHTTP(binRec, binReq)
	if binRec.Code != http.StatusOK {
		t.Fatalf("binary.bin status = %d", binRec.Code)
	}
	var binResp struct {
		Binary  bool   `json:"binary"`
		Content string `json:"content"`
	}
	_ = json.Unmarshal(binRec.Body.Bytes(), &binResp)
	if !binResp.Binary || binResp.Content != "" {
		t.Fatalf("expected binary=true with empty content, got %+v", binResp)
	}

	diffReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/workspace/diff", http.NoBody)
	diffReq.Header.Set("Authorization", "Bearer "+ownerChatToken)
	diffRec := httptest.NewRecorder()
	h.ServeHTTP(diffRec, diffReq)
	if diffRec.Code != http.StatusOK {
		t.Fatalf("diff status = %d body=%s", diffRec.Code, diffRec.Body.String())
	}
	if strings.Contains(diffRec.Body.String(), secretVal) {
		t.Fatalf("vault secret leaked in workspace diff response")
	}
	if strings.Contains(diffRec.Body.String(), "UNREGISTERED_DB_PASS") || strings.Contains(diffRec.Body.String(), "PRIVATE_KEY_UNREGISTERED_MATERIAL") {
		t.Fatalf("denied secret file diff leaked in workspace diff response: %s", diffRec.Body.String())
	}
	if !strings.Contains(diffRec.Body.String(), "const next = 2") {
		t.Fatalf("expected working tree diff content, got %s", diffRec.Body.String())
	}

	chkDiffReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/workspace/diff?checkpoint_id=chk-1", http.NoBody)
	chkDiffReq.Header.Set("Authorization", "Bearer "+ownerChatToken)
	chkDiffRec := httptest.NewRecorder()
	h.ServeHTTP(chkDiffRec, chkDiffReq)
	if chkDiffRec.Code != http.StatusOK || strings.Contains(chkDiffRec.Body.String(), secretVal) {
		t.Fatalf("checkpoint diff failed or leaked secret: status=%d body=%s", chkDiffRec.Code, chkDiffRec.Body.String())
	}

	missingChkReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/workspace/diff?checkpoint_id=missing", http.NoBody)
	missingChkReq.Header.Set("Authorization", "Bearer "+ownerChatToken)
	missingChkRec := httptest.NewRecorder()
	h.ServeHTTP(missingChkRec, missingChkReq)
	if missingChkRec.Code != http.StatusNotFound {
		t.Fatalf("missing checkpoint status = %d, want 404", missingChkRec.Code)
	}

	chksReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/workspace/checkpoints?session_id=sess-1", http.NoBody)
	chksReq.Header.Set("Authorization", "Bearer "+ownerChatToken)
	chksRec := httptest.NewRecorder()
	h.ServeHTTP(chksRec, chksReq)
	if chksRec.Code != http.StatusOK || !strings.Contains(chksRec.Body.String(), `"chk-1"`) {
		t.Fatalf("checkpoints status = %d body=%s", chksRec.Code, chksRec.Body.String())
	}

	manyDir := filepath.Join(wsDir, "many")
	if err := os.MkdirAll(manyDir, 0o700); err != nil {
		t.Fatalf("mkdir many: %v", err)
	}
	for i := range 520 {
		if err := os.WriteFile(filepath.Join(manyDir, fmt.Sprintf("f_%03d.txt", i)), []byte("x"), 0o600); err != nil {
			t.Fatalf("write many file: %v", err)
		}
	}
	manyReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/workspace/tree?path=many&depth=1", http.NoBody)
	manyReq.Header.Set("Authorization", "Bearer "+ownerChatToken)
	manyRec := httptest.NewRecorder()
	h.ServeHTTP(manyRec, manyReq)
	if manyRec.Code != http.StatusOK {
		t.Fatalf("many tree status = %d", manyRec.Code)
	}
	var manyResp struct {
		Entries   []any `json:"entries"`
		Truncated bool  `json:"truncated"`
	}
	_ = json.Unmarshal(manyRec.Body.Bytes(), &manyResp)
	if !manyResp.Truncated || len(manyResp.Entries) != 500 {
		t.Fatalf("expected truncated=true and 500 entries, got truncated=%v len=%d", manyResp.Truncated, len(manyResp.Entries))
	}
}
