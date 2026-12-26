package plugin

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
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/registry"
)

func packTarGzMap(t *testing.T, files map[string]struct {
	data []byte
	mode int64
}) (raw []byte, sha256Hex string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, entry := range files {
		mode := entry.mode
		if mode == 0 {
			mode = 0o644
		}
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Typeflag: tar.TypeReg,
			Mode:     mode,
			Size:     int64(len(entry.data)),
		}); err != nil {
			t.Fatalf("tar header %s: %v", name, err)
		}
		if _, err := tw.Write(entry.data); err != nil {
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

func inspectBundleBytes(t *testing.T, files map[string]struct {
	data []byte
	mode int64
}) string {
	t.Helper()
	dir := t.TempDir()
	for name, entry := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		mode := os.FileMode(0o600)
		if entry.mode&0o111 != 0 {
			mode = 0o700
		}
		if err := os.WriteFile(full, entry.data, mode); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("open root: %v", err)
	}
	defer func() { _ = root.Close() }()
	insp, err := Inspect(root)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	return insp.Digest
}

func makeRegistryPluginFiles(version string, withExtraTool bool) map[string]struct {
	data []byte
	mode int64
} {
	extra := ""
	if withExtraTool {
		extra = `  - name: extra
    description: Extra read tool.
    tier: read
`
	}
	manifest := `api_version: aura.plugin/v1
id: sample-reg
version: ` + version + `
name: Sample Registry Plugin
description: Curated plugin for end-to-end tests.
capabilities: []
tools:
  - name: ping
    description: Ping the remote service.
    tier: read
` + extra + `egress:
  - api.example.com
backend:
  kind: connector
  command: ./bin/sample-reg
auth:
  kind: none
`
	return map[string]struct {
		data []byte
		mode int64
	}{
		"plugin.yaml":    {data: []byte(manifest), mode: 0o644},
		"bin/sample-reg": {data: []byte("#!/bin/sh\necho " + version + "\n"), mode: 0o755},
	}
}

func TestPluginRegistrySearchInstallUpgradeQuarantineAndAirGap(t *testing.T) {
	ctx := t.Context()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	filesV1 := makeRegistryPluginFiles("1.0.0", true)
	archiveV1, shaV1 := packTarGzMap(t, filesV1)
	digestV1 := inspectBundleBytes(t, filesV1)

	filesV2 := makeRegistryPluginFiles("1.1.0", false)
	archiveV2, shaV2 := packTarGzMap(t, filesV2)
	digestV2 := inspectBundleBytes(t, filesV2)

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
		case "/sample-reg-1.0.0.tar.gz":
			_, _ = w.Write(archiveV1)
		case "/sample-reg-1.1.0.tar.gz":
			_, _ = w.Write(archiveV2)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	parsedURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	const registryHost = "registry.example.test"
	baseURL := "https://" + registryHost
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	platformKey := runtime.GOOS + "-" + runtime.GOARCH

	idx := registry.Index{
		SchemaVersion: registry.IndexSchemaVersion,
		RegistryID:    "test-official",
		Serial:        1,
		GeneratedAt:   now.Add(-time.Hour),
		ExpiresAt:     now.Add(24 * time.Hour),
		Plugins: []registry.PluginEntry{
			{
				ID:          "sample-reg",
				Name:        "Sample Registry Plugin",
				Description: "Curated plugin for end-to-end tests.",
				TrustTier:   "official",
				BackendKind: "connector",
				AuthKind:    "none",
				Egress:      []string{"api.example.com"},
				Tools:       []registry.PluginToolSummary{{Name: "ping", Tier: "read"}},
				Versions: []registry.VersionEntry{
					{
						Version:       "1.0.0",
						ReleasedAt:    now,
						ContentDigest: digestV1,
						Artifacts: map[string]registry.Artifact{
							platformKey: {
								URL:       baseURL + "/sample-reg-1.0.0.tar.gz",
								SHA256:    shaV1,
								SizeBytes: int64(len(archiveV1)),
							},
						},
					},
					{
						Version:       "1.1.0",
						ReleasedAt:    now.Add(time.Minute),
						ContentDigest: digestV2,
						Artifacts: map[string]registry.Artifact{
							platformKey: {
								URL:       baseURL + "/sample-reg-1.1.0.tar.gz",
								SHA256:    shaV2,
								SizeBytes: int64(len(archiveV2)),
							},
						},
					},
					{
						Version:       "2.0.0",
						ReleasedAt:    now.Add(2 * time.Minute),
						ContentDigest: digestV2,
						Artifacts: map[string]registry.Artifact{
							"plan9-386": {
								URL:       baseURL + "/sample-reg-2.0.0-plan9.tar.gz",
								SHA256:    shaV2,
								SizeBytes: int64(len(archiveV2)),
							},
						},
					},
				},
			},
			{
				ID:          "plan9-only",
				Name:        "Plan9 Only Plugin",
				Description: "Ping tool only on plan9.",
				TrustTier:   "official",
				BackendKind: "connector",
				AuthKind:    "none",
				Tools:       []registry.PluginToolSummary{{Name: "ping", Tier: "read"}},
				Versions: []registry.VersionEntry{
					{
						Version:       "1.0.0",
						ReleasedAt:    now,
						ContentDigest: digestV1,
						Artifacts: map[string]registry.Artifact{
							"plan9-386": {
								URL:       baseURL + "/plan9-only.tar.gz",
								SHA256:    shaV1,
								SizeBytes: int64(len(archiveV1)),
							},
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
		Transport: hostRewriteTransport{base: srv.Client().Transport, targetHost: parsedURL.Host},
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

	svc := newTestEnv(t).service
	ops, err := NewOperations(&OperationDeps{Service: svc, Registry: regClient})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}

	searchRes, err := ops.search(ctx, &operation.Call{Input: json.RawMessage(`{"query":"ping","kind":"connector"}`)})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	var searchOut struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(searchRes.Data, &searchOut); err != nil {
		t.Fatalf("unmarshal search: %v", err)
	}
	if len(searchOut.Rows) != 1 || searchOut.Rows[0]["id"] != "sample-reg" || searchOut.Rows[0]["latest_version"] != "1.1.0" {
		t.Fatalf("unexpected search rows: %+v", searchOut.Rows)
	}

	installRes, err := ops.install(ctx, &operation.Call{Input: json.RawMessage(`{"ref":"sample-reg@1.0.0"}`)})
	if err != nil {
		t.Fatalf("install v1.0.0: %v", err)
	}
	var instOut map[string]any
	if err := json.Unmarshal(installRes.Data, &instOut); err != nil {
		t.Fatalf("unmarshal install: %v", err)
	}
	if instOut["state"] != StateQuarantined || instOut["source"] != "registry" || instOut["unchanged"] != false {
		t.Fatalf("unexpected install v1.0.0 output: %+v", instOut)
	}

	reinstallRes, err := ops.install(ctx, &operation.Call{Input: json.RawMessage(`{"ref":"sample-reg@1.0.0"}`)})
	if err != nil {
		t.Fatalf("reinstall v1.0.0: %v", err)
	}
	var reinstOut map[string]any
	if err := json.Unmarshal(reinstallRes.Data, &reinstOut); err != nil {
		t.Fatalf("unmarshal reinstall: %v", err)
	}
	if reinstOut["unchanged"] != true {
		t.Fatalf("expected unchanged=true on exact reinstall, got %+v", reinstOut)
	}

	if _, err := svc.Approve(ctx, "sample-reg", digestV1[:MinDigestPrefix]); err != nil {
		t.Fatalf("approve v1.0.0: %v", err)
	}

	upgradeRes, err := ops.install(ctx, &operation.Call{Input: json.RawMessage(`{"ref":"sample-reg@1.1.0"}`)})
	if err != nil {
		t.Fatalf("upgrade v1.1.0: %v", err)
	}
	var upgOut map[string]any
	if err := json.Unmarshal(upgradeRes.Data, &upgOut); err != nil {
		t.Fatalf("unmarshal upgrade: %v", err)
	}
	if upgOut["state"] != StateQuarantined || upgOut["accepted"] != false {
		t.Fatalf("registry upgrade MUST re-quarantine even when surface shrinks, got %+v", upgOut)
	}
	rev, err := svc.Review(ctx, "sample-reg")
	if err != nil {
		t.Fatalf("review after upgrade: %v", err)
	}
	if rev.ApprovedVersion != "1.0.0" || rev.Version != "1.1.0" {
		t.Fatalf("unexpected review versions: approved=%q version=%q", rev.ApprovedVersion, rev.Version)
	}

	if _, err := ops.install(ctx, &operation.Call{Input: json.RawMessage(`{"ref":"sample-reg@bad..ver"}`)}); !fault.HasCode(err, registry.ErrorCodeRefInvalid) {
		t.Fatalf("expected registry_ref_invalid, got %v", err)
	}

	disabledCfg := registry.Default()
	disabledCfg.Enabled = false
	disabledCfg.IndexURL = ""
	disabledClient, err := registry.NewClient(disabledCfg, t.TempDir(), &registry.ClientOptions{HTTPClient: srv.Client()})
	if err != nil {
		t.Fatalf("disabled NewClient: %v", err)
	}
	disabledOps, err := NewOperations(&OperationDeps{Service: svc, Registry: disabledClient})
	if err != nil {
		t.Fatalf("disabled NewOperations: %v", err)
	}
	hitsBefore := hits.Load()
	if _, err := disabledOps.search(ctx, &operation.Call{Input: json.RawMessage(`{}`)}); !fault.HasCode(err, registry.ErrorCodeRegistryDisabled) {
		t.Fatalf("expected registry_disabled on search, got %v", err)
	}
	if _, err := disabledOps.install(ctx, &operation.Call{Input: json.RawMessage(`{"ref":"sample-reg"}`)}); !fault.HasCode(err, registry.ErrorCodeRegistryDisabled) {
		t.Fatalf("expected registry_disabled on install, got %v", err)
	}
	if hits.Load() != hitsBefore {
		t.Fatalf("disabled registry made %d network calls", hits.Load()-hitsBefore)
	}
}

func TestPluginInstallFromRegistryRejectsTamperedContentDigest(t *testing.T) {
	ctx := t.Context()
	svc := newTestEnv(t).service
	dir := t.TempDir()
	files := makeRegistryPluginFiles("1.0.0", false)
	for name, entry := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		mode := os.FileMode(0o600)
		if entry.mode&0o111 != 0 {
			mode = 0o700
		}
		if err := os.WriteFile(full, entry.data, mode); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("open root: %v", err)
	}
	defer func() { _ = root.Close() }()

	_, err = svc.InstallFromRegistry(ctx, root, "sample-reg", "1.0.0", "0000000000000000000000000000000000000000000000000000000000000000")
	if !fault.HasCode(err, ErrTampered) {
		t.Fatalf("expected ErrTampered on content_digest mismatch, got %v", err)
	}
	digest := inspectBundleBytes(t, files)
	if _, err := svc.InstallFromRegistry(ctx, root, "other-plugin", "1.0.0", digest); !fault.HasCode(err, ErrTampered) {
		t.Fatalf("expected ErrTampered on manifest id mismatch, got %v", err)
	}
	if _, err := svc.InstallFromRegistry(ctx, root, "sample-reg", "9.9.9", digest); !fault.HasCode(err, ErrTampered) {
		t.Fatalf("expected ErrTampered on manifest version mismatch, got %v", err)
	}
}

type hostRewriteTransport struct {
	base       http.RoundTripper
	targetHost string
}

func (t hostRewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Host = t.targetHost
	clone.Host = t.targetHost
	return t.base.RoundTrip(clone)
}
