package knowledge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/knowledge/knowledgetest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

type captureHandler struct {
	mu      sync.Mutex
	records []string
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	r.Attrs(func(a slog.Attr) bool {
		fmt.Fprintf(&b, " %s=%v", a.Key, a.Value.Any())
		return true
	})
	h.mu.Lock()
	h.records = append(h.records, b.String())
	h.mu.Unlock()
	return nil
}

func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *captureHandler) WithGroup(string) slog.Handler { return h }

func (h *captureHandler) all() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.records, "\n")
}

type canarySecretVault struct {
	secret string
}

type canaryScreen struct {
	secret string
}

func (s canaryScreen) Contains(text string) bool { return strings.Contains(text, s.secret) }

func (v canarySecretVault) Snapshot(context.Context) (knowledge.SecretScreen, error) {
	return canaryScreen(v), nil
}

func TestFolderSyncRespectsConfinementIgnoreCapsDeletionsAndVouching(t *testing.T) {
	ctx := t.Context()
	db := operationtest.OpenDatabase(t, knowledge.Schema())
	store, err := knowledge.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	index, err := knowledge.NewSQLiteIndex(db)
	if err != nil {
		t.Fatalf("NewSQLiteIndex: %v", err)
	}
	provider := &knowledgetest.Provider{}
	ledger := &knowledgetest.Ledger{}
	clockMu := sync.Mutex{}
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advanceNow := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	const secretCanary = "sk-folder-secret-canary-445566"
	logs := &captureHandler{}
	logger := slog.New(logs)
	svc, err := knowledge.NewService(&knowledge.Deps{
		Store:     store,
		Secrets:   canarySecretVault{secret: secretCanary},
		Reducer:   func(_ context.Context, src []byte, _ int64) (string, bool, error) { return string(src), false, nil },
		HTTP:      knowledgetest.NewSite("text/plain", "ok"),
		Actions:   ledger,
		Vectors:   store,
		Embedder:  provider,
		Embedding: knowledgetest.Settings(),
		Now:       getNow,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ops, err := knowledge.NewOperations(&knowledge.OperationDeps{Service: svc, Logger: logger})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{knowledge.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	cliCaller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, Direct: true}
	agentCaller := operation.Caller{Surface: operation.SurfaceAgent, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, SessionID: operationtest.SessionID, Direct: true}
	chatCaller := operation.Caller{Surface: operation.SurfaceChat, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, SessionID: operationtest.SessionID, Direct: true}

	t.Run("folder operations are host CLI-only and refused on agent and chat", func(t *testing.T) {
		for _, id := range []string{"kb.folder.add", "kb.folder.list", "kb.folder.sync", "kb.folder.remove"} {
			desc, ok := rig.Registry.Descriptor(id)
			if !ok {
				t.Fatalf("missing descriptor %s", id)
			}
			if desc.Exposure != operation.ExposureHost {
				t.Errorf("%s exposure = %s, want host", id, desc.Exposure)
			}
			if desc.GeneratesTool() {
				t.Errorf("%s must not generate an agent tool", id)
			}
			if _, err := rig.Registry.Invoke(ctx, id, &operation.Call{Caller: agentCaller, Input: json.RawMessage(`{}`)}); !fault.HasCode(err, operation.ErrorCodeNotExposed) {
				t.Errorf("agent invoke %s = %v, want %s", id, err, operation.ErrorCodeNotExposed)
			}
			if _, err := rig.Registry.Invoke(ctx, id, &operation.Call{Caller: chatCaller, Input: json.RawMessage(`{}`)}); !fault.HasCode(err, operation.ErrorCodeNotExposed) {
				t.Errorf("chat invoke %s = %v, want %s", id, err, operation.ErrorCodeNotExposed)
			}
		}
	})

	outsideDir := t.TempDir()
	outsideSecretFile := filepath.Join(outsideDir, "outside.md")
	if err := os.WriteFile(outsideSecretFile, []byte("# Outside\nOUTSIDE_SYMLINK_ESCAPE_TOKEN\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	rootDir := t.TempDir()
	mustWrite := func(rel, body string) {
		t.Helper()
		full := filepath.Join(rootDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("a-guide.md", "# Guide\nAlpha folder guide content.\n")
	mustWrite("b-table.csv", "col1,col2\nval1,val2\n")
	mustWrite("c-secret.md", "Leaks "+secretCanary+" here\n")
	mustWrite(".hidden.md", "# Hidden\nHIDDEN_FILE_TOKEN\n")
	mustWrite(".git/config", "GIT_HIDDEN_DIR_TOKEN\n")
	mustWrite("sub/d-notes.txt", "Nested text notes.\n")
	mustWrite("ignored.bin", "BINARY_UNSUPPORTED\n")
	if err := os.Symlink(outsideSecretFile, filepath.Join(rootDir, "escape-link.md")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(rootDir, "escape-dir")); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}

	symlinkRoot := filepath.Join(t.TempDir(), "root-link")
	if err := os.Symlink(rootDir, symlinkRoot); err != nil {
		t.Fatalf("symlink root: %v", err)
	}

	t.Run("validates symlink leaf interval bounds and overlapping folders", func(t *testing.T) {
		if _, err := rig.Registry.Invoke(ctx, "kb.folder.add", &operation.Call{
			Caller: cliCaller,
			Input:  json.RawMessage(`{"collection":"notes","dir":` + quote(symlinkRoot) + `}`),
		}); !fault.HasCode(err, knowledge.ErrorCodeFolderInvalid) {
			t.Fatalf("symlink leaf = %v, want %s", err, knowledge.ErrorCodeFolderInvalid)
		}

		for _, badInterval := range []string{"1m", "25h", "5m500ms"} {
			if _, err := rig.Registry.Invoke(ctx, "kb.folder.add", &operation.Call{
				Caller: cliCaller,
				Input:  json.RawMessage(`{"collection":"notes","dir":` + quote(rootDir) + `,"interval":"` + badInterval + `"}`),
			}); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
				t.Fatalf("interval %q = %v, want %s", badInterval, err, operation.ErrorCodeInputInvalid)
			}
		}
	})

	var folderID string
	t.Run("kb.folder.add registers on brand-new collection syncs confined files isolates errors and logs safely", func(t *testing.T) {
		res, err := rig.Registry.Invoke(ctx, "kb.folder.add", &operation.Call{
			Caller: cliCaller,
			Input:  json.RawMessage(`{"collection":"notes","dir":` + quote(rootDir) + `,"interval":"10m","max_files":50}`),
		})
		if err != nil {
			t.Fatalf("kb.folder.add: %v", err)
		}
		var payload struct {
			FolderID string `json:"folder_id"`
			Added    int    `json:"added"`
			Failed   int    `json:"failed"`
		}
		if err := json.Unmarshal(res.Data, &payload); err != nil {
			t.Fatalf("decode add result: %v", err)
		}
		folderID = payload.FolderID
		if folderID == "" || payload.Added != 3 || payload.Failed != 1 {
			t.Fatalf("add payload = %+v, want folder_id, added=3, failed=1", payload)
		}

		if _, err := rig.Registry.Invoke(ctx, "kb.folder.add", &operation.Call{
			Caller: cliCaller,
			Input:  json.RawMessage(`{"collection":"notes","dir":` + quote(filepath.Join(rootDir, "sub")) + `}`),
		}); !fault.HasCode(err, knowledge.ErrorCodeFolderExists) {
			t.Fatalf("overlapping subfolder = %v, want %s", err, knowledge.ErrorCodeFolderExists)
		}

		sources, err := store.ListSources(ctx, "notes")
		if err != nil {
			t.Fatalf("ListSources: %v", err)
		}
		if len(sources) != 3 {
			t.Fatalf("sources count = %d, want 3 (hidden, symlinks, secret, unsupported skipped): %+v", len(sources), sources)
		}
		for _, s := range sources {
			if s.FolderID != folderID {
				t.Errorf("source %s folder_id = %q, want %q", s.Label, s.FolderID, folderID)
			}
		}

		hits, err := index.Search(ctx, []string{"notes"}, []string{"OUTSIDE_SYMLINK_ESCAPE_TOKEN"}, 10)
		if err != nil {
			t.Fatalf("Search symlink escape: %v", err)
		}
		if len(hits) != 0 {
			t.Fatalf("symlink target was ingested: %+v", hits)
		}
		hits, err = index.Search(ctx, []string{"notes"}, []string{"HIDDEN_FILE_TOKEN"}, 10)
		if err != nil {
			t.Fatalf("Search hidden: %v", err)
		}
		if len(hits) != 0 {
			t.Fatalf("hidden file was ingested: %+v", hits)
		}

		if logText := logs.all(); strings.Contains(logText, rootDir) || strings.Contains(logText, "a-guide.md") {
			t.Errorf("logs leaked host path:\n%s", logText)
		}
	})

	t.Run("vouching invariant: synced edits and additions stay untrusted until kb.trust", func(t *testing.T) {
		if _, err := svc.Trust(ctx, "notes"); err != nil {
			t.Fatalf("Trust: %v", err)
		}
		hitsBefore, err := index.Search(ctx, []string{"notes"}, []string{"Alpha"}, 5)
		if err != nil || len(hitsBefore) == 0 || !hitsBefore[0].Trusted {
			t.Fatalf("expected trusted hit after kb.trust, got %+v, %v", hitsBefore, err)
		}

		mustWrite("a-guide.md", "# Guide\nModified alpha folder guide content.\n")
		mustWrite("e-new.md", "# Fresh\nBrand new synced file content.\n")

		if _, err := rig.Registry.Invoke(ctx, "kb.folder.sync", &operation.Call{
			Caller: cliCaller,
			Input:  json.RawMessage(`{"collection":"notes","folder_id":` + quote(folderID) + `}`),
		}); err != nil {
			t.Fatalf("kb.folder.sync: %v", err)
		}

		hitsModified, err := index.Search(ctx, []string{"notes"}, []string{"Modified"}, 5)
		if err != nil || len(hitsModified) == 0 {
			t.Fatalf("Search modified: %+v, %v", hitsModified, err)
		}
		if hitsModified[0].Trusted {
			t.Fatal("modified synced file returned Trusted=true without re-vouching")
		}
		hitsNew, err := index.Search(ctx, []string{"notes"}, []string{"Fresh"}, 5)
		if err != nil || len(hitsNew) == 0 {
			t.Fatalf("Search new: %+v, %v", hitsNew, err)
		}
		if hitsNew[0].Trusted {
			t.Fatal("newly synced file returned Trusted=true without vouching")
		}
	})

	t.Run("preserves manual folder_id IS NULL source and prunes deleted files safely", func(t *testing.T) {
		manualPath := filepath.Join(t.TempDir(), "manual.md")
		if err := os.WriteFile(manualPath, []byte("# Manual\nManually added document.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		prep, err := svc.PrepareStream(ctx, "notes", &knowledge.Stream{
			URI: manualPath, Name: "manual.md", Size: 34, Reader: bytes.NewReader([]byte("# Manual\nManually added document.\n")),
		})
		if err != nil {
			t.Fatalf("PrepareStream manual: %v", err)
		}
		if _, err := svc.Write(ctx, knowledge.ActionAdd, prep); err != nil {
			t.Fatalf("Write manual: %v", err)
		}

		if err := os.Remove(filepath.Join(rootDir, "e-new.md")); err != nil {
			t.Fatal(err)
		}
		if _, err := rig.Registry.Invoke(ctx, "kb.folder.sync", &operation.Call{
			Caller: cliCaller,
			Input:  json.RawMessage(`{"collection":"notes"}`),
		}); err != nil {
			t.Fatalf("kb.folder.sync prune: %v", err)
		}

		if _, found, err := store.GetSource(ctx, "notes", filepath.Join(canonicalOf(t, rootDir), "e-new.md")); err != nil || found {
			t.Errorf("removed file still in store: found=%v err=%v", found, err)
		}
		manualRec, found, err := store.GetSource(ctx, "notes", manualPath)
		if err != nil || !found || manualRec.FolderID != "" {
			t.Fatalf("manual source disturbed: found=%v rec=%+v err=%v", found, manualRec, err)
		}
	})

	t.Run("truncated walk at max_files preserves live unseen files on disk", func(t *testing.T) {
		capDir := t.TempDir()
		for _, name := range []string{"01.md", "02.md", "03.md"} {
			if err := os.WriteFile(filepath.Join(capDir, name), []byte("# "+name+"\nBody "+name+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		folder, err := svc.AddFolder(ctx, "capped", capDir, 0, 3)
		if err != nil {
			t.Fatalf("AddFolder capped: %v", err)
		}
		res1, err := svc.SyncFolder(ctx, &folder)
		if err != nil || res1.Added != 3 || res1.Truncated {
			t.Fatalf("initial sync = %+v, %v", res1, err)
		}
		if err := os.WriteFile(filepath.Join(capDir, "00.md"), []byte("# 00\nEarlier file.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		res2, err := svc.SyncFolder(ctx, &folder)
		if err != nil || !res2.Truncated || res2.Removed != 0 {
			t.Fatalf("truncated sync = %+v, %v (must not prune live 03.md)", res2, err)
		}
		if _, found, err := store.GetSource(ctx, "capped", filepath.Join(folder.RootPath, "03.md")); err != nil || !found {
			t.Fatalf("live truncated file 03.md was wrongly pruned: found=%v err=%v", found, err)
		}
	})

	t.Run("periodic FolderSyncer syncs due folders embeds and exits on context cancel", func(t *testing.T) {
		if _, err := svc.Embed(ctx, "notes"); err != nil {
			t.Fatalf("Embed notes: %v", err)
		}
		embedBefore := provider.Sent()
		mustWrite("f-scheduled.md", "# Scheduled\nPicked up by background folder syncer.\n")
		advanceNow(15 * time.Minute)

		syncer, err := knowledge.NewFolderSyncer(&knowledge.FolderSyncerDeps{
			Service:      svc,
			Logger:       logger,
			PollInterval: 5 * time.Millisecond,
		})
		if err != nil {
			t.Fatalf("NewFolderSyncer: %v", err)
		}
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			syncer.Run(runCtx)
		}()

		deadline := time.After(5 * time.Second)
		for {
			_, found, err := store.GetSource(ctx, "notes", filepath.Join(canonicalOf(t, rootDir), "f-scheduled.md"))
			if err == nil && found && provider.Sent() > embedBefore {
				break
			}
			select {
			case <-deadline:
				cancel()
				t.Fatalf("FolderSyncer did not sync and embed due folder in time (found=%v sent=%d vs %d)", found, provider.Sent(), embedBefore)
			case <-time.After(10 * time.Millisecond):
			}
		}
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("FolderSyncer.Run did not exit on cancel")
		}
	})

	t.Run("kb.folder.list shows folders and kb.folder.remove checks digest deletes sources before folder and keeps manual sources", func(t *testing.T) {
		listRes, err := rig.Registry.Invoke(ctx, "kb.folder.list", &operation.Call{
			Caller: cliCaller,
			Input:  json.RawMessage(`{"collection":"notes"}`),
		})
		if err != nil {
			t.Fatalf("kb.folder.list: %v", err)
		}
		if !strings.Contains(string(listRes.Data), folderID) {
			t.Fatalf("list output missing %s: %s", folderID, listRes.Data)
		}

		removeInput := json.RawMessage(`{"collection":"notes","folder_id":` + quote(folderID) + `}`)
		preview, err := rig.Registry.Preview(ctx, "kb.folder.remove", &operation.Call{Caller: cliCaller, Input: removeInput})
		if err != nil || preview.Digest == "" {
			t.Fatalf("Preview(kb.folder.remove) = %+v, %v", preview, err)
		}

		if _, err := rig.Registry.Invoke(ctx, "kb.folder.remove", &operation.Call{
			Caller:        cliCaller,
			Input:         removeInput,
			PreviewDigest: "stale-digest",
		}); !fault.HasCode(err, operation.ErrorCodePreviewStale) {
			t.Fatalf("stale remove = %v, want %s", err, operation.ErrorCodePreviewStale)
		}

		if _, err := rig.Registry.Invoke(ctx, "kb.folder.remove", &operation.Call{
			Caller:        cliCaller,
			Input:         removeInput,
			PreviewDigest: preview.Digest,
		}); err != nil {
			t.Fatalf("kb.folder.remove: %v", err)
		}

		remaining, err := store.ListSources(ctx, "notes")
		if err != nil {
			t.Fatalf("ListSources after remove: %v", err)
		}
		if len(remaining) != 1 || remaining[0].FolderID != "" {
			t.Fatalf("expected only manual source remaining after folder remove, got %+v", remaining)
		}
	})

	t.Run("handles symlink root swap and concurrent folder deletion cleanly", func(t *testing.T) {
		swapParent := t.TempDir()
		realSub := filepath.Join(swapParent, "real")
		if err := os.Mkdir(realSub, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(realSub, "a.md"), []byte("# A\nContent A\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		folder, err := svc.AddFolder(ctx, "swapcol", realSub, 0, 10)
		if err != nil {
			t.Fatalf("AddFolder swap: %v", err)
		}
		if _, err := svc.SyncFolder(ctx, &folder); err != nil {
			t.Fatalf("SyncFolder before swap: %v", err)
		}
		if err := os.RemoveAll(folder.RootPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideDir, folder.RootPath); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.SyncFolder(ctx, &folder); !fault.HasCode(err, knowledge.ErrorCodeFolderInvalid) {
			t.Fatalf("SyncFolder after root symlink swap = %v, want %s", err, knowledge.ErrorCodeFolderInvalid)
		}

		delDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(delDir, "b.md"), []byte("# B\nContent B\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		deletedFolder, err := svc.AddFolder(ctx, "delcol", delDir, 0, 10)
		if err != nil {
			t.Fatalf("AddFolder delcol: %v", err)
		}
		if _, err := db.ExecContext(ctx, `DELETE FROM kb_folder WHERE id = ?`, deletedFolder.ID); err != nil {
			t.Fatalf("simulate concurrent folder delete: %v", err)
		}
		if _, err := svc.SyncFolder(ctx, &deletedFolder); err != nil {
			t.Fatalf("SyncFolder after concurrent delete = %v, want nil clean abort", err)
		}

		if os.Geteuid() != 0 {
			permDir := t.TempDir()
			subDir := filepath.Join(permDir, "restricted")
			if err := os.Mkdir(subDir, 0o700); err != nil {
				t.Fatal(err)
			}
			liveFile := filepath.Join(subDir, "keep.md")
			if err := os.WriteFile(liveFile, []byte("# Keep\nMust survive temporary unreadable subdir.\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			permFolder, err := svc.AddFolder(ctx, "permcol", permDir, 0, 10)
			if err != nil {
				t.Fatalf("AddFolder permcol: %v", err)
			}
			if _, err := svc.SyncFolder(ctx, &permFolder); err != nil {
				t.Fatalf("initial SyncFolder permcol: %v", err)
			}
			if err := os.Chmod(subDir, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(subDir, 0o700) })

			res, err := svc.SyncFolder(ctx, &permFolder)
			if err != nil {
				t.Fatalf("SyncFolder with unreadable subdir: %v", err)
			}
			if res.Failed == 0 || res.Removed != 0 {
				t.Fatalf("unreadable subdir sync = %+v, want failed>0 and removed=0", res)
			}
			if _, found, err := store.GetSource(ctx, "permcol", filepath.Join(permFolder.RootPath, "restricted", "keep.md")); err != nil || !found {
				t.Fatalf("source under temporarily unreadable subdir was pruned: found=%v err=%v", found, err)
			}
			if err := os.Chmod(subDir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func canonicalOf(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	return resolved
}
