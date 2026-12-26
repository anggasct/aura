package skills

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/registry"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func packSkillTarGz(t *testing.T, files map[string][]byte) (raw []byte, sha256Hex string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, data := range files {
		mode := int64(0o644)
		if filepath.Dir(name) == "scripts" {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Typeflag: tar.TypeReg,
			Mode:     mode,
			Size:     int64(len(data)),
		}); err != nil {
			t.Fatalf("tar header %s: %v", name, err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatalf("tar write %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	raw = buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

func computeSkillDigest(t *testing.T, files map[string][]byte, scope string) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, data, 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	res := ScanDir(t.Context(), dir, scope)
	if res.Err != nil || len(res.Findings) > 0 || res.Scanned == nil {
		t.Fatalf("ScanDir failed: err=%v findings=%v", res.Err, res.Findings)
	}
	return res.Scanned.Digest
}

func TestSkillsRegistrySearchInstallUpgradeEvictionRetentionAndAirGap(t *testing.T) {
	ctx := t.Context()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	rootDir := t.TempDir()
	store := mustNewSQLiteStore(t)
	engine, err := NewEngine(store, &EngineConfig{
		Dirs:                 []string{rootDir},
		MaxIndexed:           32,
		MaxInstructionRunes:  16000,
		MaxResourceBytes:     64 << 10,
		ScriptToolName:       "exec",
		ScriptToolCapability: "shell.execute",
		QuarantineRetention:  time.Hour,
		PolicyVersion:        PolicyVersion,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	scope, ok := engine.scopeForRoot(rootDir)
	if !ok {
		t.Fatalf("scopeForRoot failed")
	}

	filesV1 := map[string][]byte{
		"SKILL.md": []byte("---\nname: pdf-extract\ndescription: Extract text v1.\n---\nVersion 1 instructions.\n"),
	}
	filesV2 := map[string][]byte{
		"SKILL.md": []byte("---\nname: pdf-extract\ndescription: Extract text v2.\n---\nVersion 2 instructions.\n"),
	}
	filesReject := map[string][]byte{
		"SKILL.md": []byte("---\nname: prune-me\ndescription: Skill to reject and prune.\n---\nBody.\n"),
	}
	archiveV1, shaV1 := packSkillTarGz(t, filesV1)
	digestV1 := computeSkillDigest(t, filesV1, scope)
	archiveV2, shaV2 := packSkillTarGz(t, filesV2)
	digestV2 := computeSkillDigest(t, filesV2, scope)
	archiveReject, shaReject := packSkillTarGz(t, filesReject)
	digestReject := computeSkillDigest(t, filesReject, scope)

	var (
		rawIndex []byte
		rawSig   []byte
		hits     atomic.Int64
	)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/index.json":
			_, _ = w.Write(rawIndex)
		case "/index.json.sig":
			_, _ = w.Write(rawSig)
		case "/pdf-1.0.0.tar.gz":
			_, _ = w.Write(archiveV1)
		case "/pdf-1.1.0.tar.gz":
			_, _ = w.Write(archiveV2)
		case "/prune-1.0.0.tar.gz":
			_, _ = w.Write(archiveReject)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	parsedURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	const registryHost = "registry.example.test"
	baseURL := "https://" + registryHost
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	idx := registry.Index{
		SchemaVersion: registry.IndexSchemaVersion,
		RegistryID:    "test-official",
		Serial:        1,
		GeneratedAt:   now.Add(-time.Hour),
		ExpiresAt:     now.Add(24 * time.Hour),
		Skills: []registry.SkillEntry{
			{
				ID:          "pdf-extract",
				Name:        "pdf-extract",
				Description: "Extract text from PDFs.",
				TrustTier:   "official",
				Versions: []registry.VersionEntry{
					{
						Version:       "1.0.0",
						ReleasedAt:    now,
						ContentDigest: digestV1,
						Artifacts: map[string]registry.Artifact{
							"any": {URL: baseURL + "/pdf-1.0.0.tar.gz", SHA256: shaV1, SizeBytes: int64(len(archiveV1))},
						},
					},
					{
						Version:       "1.1.0",
						ReleasedAt:    now.Add(time.Minute),
						ContentDigest: digestV2,
						Artifacts: map[string]registry.Artifact{
							"any": {URL: baseURL + "/pdf-1.1.0.tar.gz", SHA256: shaV2, SizeBytes: int64(len(archiveV2))},
						},
					},
					{
						Version:       "2.0.0",
						ReleasedAt:    now.Add(2 * time.Minute),
						ContentDigest: digestV2,
						Artifacts: map[string]registry.Artifact{
							"plan9-386": {URL: baseURL + "/pdf-2.0.0-plan9.tar.gz", SHA256: shaV2, SizeBytes: int64(len(archiveV2))},
						},
					},
				},
			},
			{
				ID:          "plan9-pdf",
				Name:        "plan9-pdf",
				Description: "PDF tool only on plan9.",
				TrustTier:   "official",
				Versions: []registry.VersionEntry{
					{
						Version:       "1.0.0",
						ReleasedAt:    now,
						ContentDigest: digestV1,
						Artifacts: map[string]registry.Artifact{
							"plan9-386": {URL: baseURL + "/plan9-pdf.tar.gz", SHA256: shaV1, SizeBytes: int64(len(archiveV1))},
						},
					},
				},
			},
			{
				ID:          "prune-me",
				Name:        "prune-me",
				Description: "Skill to reject and prune.",
				TrustTier:   "official",
				Versions: []registry.VersionEntry{
					{
						Version:       "1.0.0",
						ReleasedAt:    now,
						ContentDigest: digestReject,
						Artifacts: map[string]registry.Artifact{
							"any": {URL: baseURL + "/prune-1.0.0.tar.gz", SHA256: shaReject, SizeBytes: int64(len(archiveReject))},
						},
					},
				},
			},
		},
	}
	rawIndex, err = json.Marshal(idx)
	if err != nil {
		t.Fatalf("marshal index: %v", err)
	}
	rawSig, err = registry.SignIndex(rawIndex, "test-key", priv)
	if err != nil {
		t.Fatalf("sign index: %v", err)
	}

	httpClient := &http.Client{
		Transport: skillHostRewriteTransport{base: srv.Client().Transport, targetHost: parsedURL.Host},
	}
	cfg := registry.Default()
	cfg.Enabled = true
	cfg.IndexURL = baseURL + "/index.json"
	cfg.SignatureURL = baseURL + "/index.json.sig"
	cfg.AllowedDownloadHosts = []string{registryHost}
	cfg.PublicKeys = []registry.PublicKey{{
		ID:        "test-key",
		Algorithm: "ed25519",
		PublicKey: base64.StdEncoding.EncodeToString(pub),
	}}
	regClient, err := registry.NewClient(cfg, t.TempDir(), &registry.ClientOptions{
		HTTPClient: httpClient,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("registry.NewClient: %v", err)
	}

	ops, err := NewOperations(&OperationDeps{
		Engine:      engine,
		DefaultRoot: rootDir,
		Registry:    regClient,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}

	searchRes, err := ops.search(ctx, &operation.Call{Input: json.RawMessage(`{"query":"pdf"}`)})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	var searchOut struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(searchRes.Data, &searchOut); err != nil {
		t.Fatalf("unmarshal search: %v", err)
	}
	if len(searchOut.Rows) != 1 || searchOut.Rows[0]["id"] != "pdf-extract" || searchOut.Rows[0]["latest_version"] != "1.1.0" {
		t.Fatalf("unexpected search rows: %+v", searchOut.Rows)
	}

	instV1Res, err := ops.install(ctx, &operation.Call{Input: json.RawMessage(`{"ref":"pdf-extract@1.0.0"}`)})
	if err != nil {
		t.Fatalf("install v1.0.0: %v", err)
	}
	var instV1 map[string]any
	if err := json.Unmarshal(instV1Res.Data, &instV1); err != nil {
		t.Fatalf("unmarshal install v1: %v", err)
	}
	idV1, ok := instV1["id"].(string)
	if !ok {
		t.Fatalf("missing v1 id: %+v", instV1)
	}
	if instV1["state"] != StateQuarantined || instV1["source"] != "registry" || instV1["unchanged"] != false {
		t.Fatalf("unexpected v1 install: %+v", instV1)
	}

	reinstV1Res, err := ops.install(ctx, &operation.Call{Input: json.RawMessage(`{"ref":"pdf-extract@1.0.0"}`)})
	if err != nil {
		t.Fatalf("reinstall v1.0.0: %v", err)
	}
	var reinstV1 map[string]any
	if err := json.Unmarshal(reinstV1Res.Data, &reinstV1); err != nil {
		t.Fatalf("unmarshal reinstall: %v", err)
	}
	if reinstV1["unchanged"] != true {
		t.Fatalf("expected unchanged=true on exact reinstall, got %+v", reinstV1)
	}

	if _, err := engine.Accept(ctx, idV1, digestV1, nil); err != nil {
		t.Fatalf("accept v1.0.0: %v", err)
	}
	actV1, err := engine.Activate(ctx, "pdf-extract", "test")
	if err != nil || actV1.SkillID != idV1 {
		t.Fatalf("activate v1.0.0: act=%+v err=%v", actV1, err)
	}

	conflictResolved := &registry.ResolvedSkill{
		Entry: registry.SkillEntry{ID: "pdf-extract", Name: "pdf-extract"},
		Version: registry.VersionEntry{
			Version:       "1.0.0",
			ContentDigest: digestV2,
		},
		Artifact: registry.Artifact{
			URL:           baseURL + "/pdf-1.1.0.tar.gz",
			SHA256:        shaV2,
			SizeBytes:     int64(len(archiveV2)),
			ContentDigest: digestV2,
		},
		Platform: "any",
	}
	if _, err := engine.InstallFromRegistry(ctx, conflictResolved, regClient, rootDir); !fault.HasCode(err, ErrorCodeSkillDigestChanged) {
		t.Fatalf("expected ErrorCodeSkillDigestChanged when overwriting registered version dir, got %v", err)
	}
	diskCheck := ScanDir(ctx, filepath.Join(rootDir, registryDirName, "pdf-extract", "1.0.0"), scope)
	if diskCheck.Err != nil || diskCheck.Scanned == nil || diskCheck.Scanned.Digest != digestV1 {
		t.Fatalf("active v1.0.0 directory on disk was mutated on conflict: %+v", diskCheck)
	}

	orphanDir := filepath.Join(rootDir, registryDirName, "pdf-extract", "1.1.0")
	if err := os.MkdirAll(orphanDir, 0o700); err != nil {
		t.Fatalf("mkdir orphan: %v", err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, "stale.txt"), []byte("orphan"), 0o600); err != nil {
		t.Fatalf("write orphan: %v", err)
	}

	instV2Res, err := ops.install(ctx, &operation.Call{Input: json.RawMessage(`{"ref":"pdf-extract@1.1.0"}`)})
	if err != nil {
		t.Fatalf("install v1.1.0 over orphan: %v", err)
	}
	var instV2 map[string]any
	if err := json.Unmarshal(instV2Res.Data, &instV2); err != nil {
		t.Fatalf("unmarshal install v2: %v", err)
	}
	idV2, ok := instV2["id"].(string)
	if !ok {
		t.Fatalf("missing v2 id: %+v", instV2)
	}
	if _, err := os.Stat(filepath.Join(orphanDir, "stale.txt")); !os.IsNotExist(err) {
		t.Fatalf("orphan file was not replaced: %v", err)
	}

	if _, err := engine.Accept(ctx, idV2, digestV2, nil); err != nil {
		t.Fatalf("accept v1.1.0: %v", err)
	}
	recV1, err := store.Get(ctx, idV1)
	if err != nil {
		t.Fatalf("get v1: %v", err)
	}
	if recV1.State != StateDisabled {
		t.Fatalf("v1 state = %q, want %q after v2 accept", recV1.State, StateDisabled)
	}
	actV2, err := engine.Activate(ctx, "pdf-extract", "test")
	if err != nil || actV2.SkillID != idV2 {
		t.Fatalf("activate v1.1.0 after supersede eviction failed: act=%+v err=%v", actV2, err)
	}

	engineReloaded, err := NewEngine(store, &EngineConfig{
		Dirs:                 []string{rootDir},
		MaxIndexed:           32,
		MaxInstructionRunes:  16000,
		MaxResourceBytes:     64 << 10,
		ScriptToolName:       "exec",
		ScriptToolCapability: "shell.execute",
		QuarantineRetention:  time.Hour,
		PolicyVersion:        PolicyVersion,
	})
	if err != nil {
		t.Fatalf("reloaded NewEngine: %v", err)
	}
	if err := engineReloaded.Refresh(ctx); err != nil {
		t.Fatalf("reloaded Refresh: %v", err)
	}
	actReloaded, err := engineReloaded.Activate(ctx, "pdf-extract", "after-restart")
	if err != nil || actReloaded.SkillID != idV2 {
		t.Fatalf("activate after restart: act=%+v err=%v", actReloaded, err)
	}

	instPruneRes, err := ops.install(ctx, &operation.Call{Input: json.RawMessage(`{"ref":"prune-me@1.0.0"}`)})
	if err != nil {
		t.Fatalf("install prune-me: %v", err)
	}
	var instPrune map[string]any
	if err := json.Unmarshal(instPruneRes.Data, &instPrune); err != nil {
		t.Fatalf("unmarshal prune-me: %v", err)
	}
	pruneID, ok := instPrune["id"].(string)
	if !ok {
		t.Fatalf("missing prune-me id: %+v", instPrune)
	}
	if _, err := engine.Reject(ctx, pruneID, "not needed"); err != nil {
		t.Fatalf("reject prune-me: %v", err)
	}
	oldTime := sqlite.FormatTime(time.Now().UTC().Add(-2 * time.Hour))
	if _, err := store.db.ExecContext(ctx, `UPDATE skill_package SET reviewed_at = ? WHERE id = ?`, oldTime, pruneID); err != nil {
		t.Fatalf("backdate reviewed_at: %v", err)
	}
	if err := engine.Refresh(ctx); err != nil {
		t.Fatalf("refresh for retention sweep: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rootDir, registryDirName, "prune-me")); !os.IsNotExist(err) {
		t.Fatalf("expected pruned parent dir prune-me to be removed, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(rootDir, registryDirName)); err != nil {
		t.Fatalf("expected registry/ root dir to remain intact: %v", err)
	}

	if _, err := ops.install(ctx, &operation.Call{Input: json.RawMessage(`{"ref":"pdf-extract@bad..ver"}`)}); !fault.HasCode(err, registry.ErrorCodeRefInvalid) {
		t.Fatalf("expected registry_ref_invalid, got %v", err)
	}

	disabledCfg := registry.Default()
	disabledCfg.Enabled = false
	disabledCfg.IndexURL = ""
	disabledClient, err := registry.NewClient(disabledCfg, t.TempDir(), &registry.ClientOptions{HTTPClient: srv.Client()})
	if err != nil {
		t.Fatalf("disabled NewClient: %v", err)
	}
	disabledOps, err := NewOperations(&OperationDeps{
		Engine:      engine,
		DefaultRoot: rootDir,
		Registry:    disabledClient,
	})
	if err != nil {
		t.Fatalf("disabled NewOperations: %v", err)
	}
	hitsBefore := hits.Load()
	if _, err := disabledOps.search(ctx, &operation.Call{Input: json.RawMessage(`{}`)}); !fault.HasCode(err, registry.ErrorCodeRegistryDisabled) {
		t.Fatalf("expected registry_disabled on search, got %v", err)
	}
	if _, err := disabledOps.install(ctx, &operation.Call{Input: json.RawMessage(`{"ref":"pdf-extract"}`)}); !fault.HasCode(err, registry.ErrorCodeRegistryDisabled) {
		t.Fatalf("expected registry_disabled on registry install, got %v", err)
	}
	if hits.Load() != hitsBefore {
		t.Fatalf("disabled registry made %d network calls", hits.Load()-hitsBefore)
	}

	localSkillDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(localSkillDir, "SKILL.md"), []byte("---\nname: offline-local\ndescription: Offline local skill.\n---\nOffline body.\n"), 0o600); err != nil {
		t.Fatalf("write offline local skill: %v", err)
	}
	localRoot, err := os.OpenRoot(localSkillDir)
	if err != nil {
		t.Fatalf("open local skill root: %v", err)
	}
	defer func() { _ = localRoot.Close() }()
	localRes, err := engine.InstallLocalDir(ctx, localRoot, "offline-local", rootDir)
	if err != nil {
		t.Fatalf("InstallLocalDir offline: %v", err)
	}
	if localRes.Source != "local" || localRes.State != StateQuarantined || localRes.Unchanged {
		t.Fatalf("unexpected local install result: %+v", localRes)
	}
	localRes2, err := engine.InstallLocalDir(ctx, localRoot, "offline-local", rootDir)
	if err != nil {
		t.Fatalf("InstallLocalDir second run: %v", err)
	}
	if !localRes2.Unchanged {
		t.Fatalf("expected unchanged=true on duplicate local install")
	}
}

type skillHostRewriteTransport struct {
	base       http.RoundTripper
	targetHost string
}

func (t skillHostRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Host = t.targetHost
	clone.Host = t.targetHost
	return t.base.RoundTrip(clone)
}
