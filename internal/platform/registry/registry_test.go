package registry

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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func testKeyPair(t *testing.T) (pub ed25519.PublicKey, priv ed25519.PrivateKey, cfg PublicKey) {
	t.Helper()
	var err error
	pub, priv, err = ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	cfg = PublicKey{
		ID:        "test-key-1",
		Algorithm: AlgorithmEd25519,
		PublicKey: base64.StdEncoding.EncodeToString(pub),
	}
	return pub, priv, cfg
}

func makeTarGz(t *testing.T, entries []struct {
	hdr  tar.Header
	body []byte
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for i := range entries {
		hdr := entries[i].hdr
		if hdr.Typeflag == tar.TypeReg && hdr.Size == 0 {
			hdr.Size = int64(len(entries[i].body))
		}
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatalf("WriteHeader: %v", err)
		}
		if len(entries[i].body) > 0 {
			if _, err := tw.Write(entries[i].body); err != nil {
				t.Fatalf("Write: %v", err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tw.Close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gz.Close: %v", err)
	}
	return buf.Bytes()
}

func TestConfigDefaultAndValidation(t *testing.T) {
	cfg := Default()
	if cfg.Enabled {
		t.Fatal("Default().Enabled must be false when no default registry URL ships")
	}
	if cfg.IndexURL != "" {
		t.Fatalf("Default().IndexURL = %q, want empty", cfg.IndexURL)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate() failed offline: %v", err)
	}

	disabled := &Config{Enabled: false}
	if err := disabled.Validate(); err != nil {
		t.Fatalf("disabled config should pass with empty index_url: %v", err)
	}

	enabledValid := Default()
	enabledValid.Enabled = true
	enabledValid.IndexURL = "https://raw.githubusercontent.com/example/registry/main/index.json"
	if err := enabledValid.Validate(); err != nil {
		t.Fatalf("enabled config with valid URL failed: %v", err)
	}

	badHost := Default()
	badHost.Enabled = true
	badHost.IndexURL = "https://raw.githubusercontent.com/example/registry/main/index.json"
	badHost.AllowedDownloadHosts = []string{"*.github.com"}
	if err := badHost.Validate(); err == nil {
		t.Fatal("wildcard host must be rejected")
	}

	ipHost := Default()
	ipHost.Enabled = true
	ipHost.IndexURL = "https://raw.githubusercontent.com/example/registry/main/index.json"
	ipHost.AllowedDownloadHosts = []string{"1.2.3.4"}
	if err := ipHost.Validate(); err == nil {
		t.Fatal("IP literal host must be rejected")
	}

	unlistedURL := Default()
	unlistedURL.Enabled = true
	unlistedURL.IndexURL = "https://evil.example/index.json"
	if err := unlistedURL.Validate(); err == nil {
		t.Fatal("index_url host outside allowed_download_hosts must be rejected")
	}

	badKey := Default()
	badKey.Enabled = true
	badKey.IndexURL = "https://raw.githubusercontent.com/example/registry/main/index.json"
	badKey.PublicKeys = []PublicKey{{ID: "k1", Algorithm: "ed25519", PublicKey: "not-32-bytes"}}
	if err := badKey.Validate(); err == nil {
		t.Fatal("malformed public key must be rejected")
	}
}

func TestSemVerAndRefParsing(t *testing.T) {
	id, ver, err := ParseRef("gmail@1.2.3-rc.1", KindPlugin)
	if err != nil || id != "gmail" || ver != "1.2.3-rc.1" {
		t.Fatalf("ParseRef = (%q, %q, %v)", id, ver, err)
	}
	if _, _, err := ParseRef("gmail@bad..ver", KindPlugin); !fault.HasCode(err, ErrorCodeRefInvalid) {
		t.Fatalf("bad version = %v, want %s", err, ErrorCodeRefInvalid)
	}
	if _, _, err := ParseRef("gmail@", KindPlugin); !fault.HasCode(err, ErrorCodeRefInvalid) {
		t.Fatalf("empty version = %v, want %s", err, ErrorCodeRefInvalid)
	}
	if !ValidSkillID("pdf-extract") || ValidSkillID("bad--skill") {
		t.Fatal("ValidSkillID check failed")
	}

	order := []string{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.1.0", "2.0.0"}
	for i := range len(order) - 1 {
		cmp, err := CompareSemVer(order[i], order[i+1])
		if err != nil || cmp >= 0 {
			t.Fatalf("CompareSemVer(%q, %q) = (%d, %v), want < 0", order[i], order[i+1], cmp, err)
		}
	}
}

func TestVerifyAndParseIndexAndResolution(t *testing.T) {
	pub, priv, keyCfg := testKeyPair(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	digest := strings.Repeat("a", 64)
	contentDigest := strings.Repeat("b", 64)

	idx := Index{
		SchemaVersion: IndexSchemaVersion,
		RegistryID:    "aura-official",
		Serial:        10,
		GeneratedAt:   now.Add(-time.Hour),
		ExpiresAt:     now.Add(24 * time.Hour),
		Plugins: []PluginEntry{{
			ID:          "gmail",
			Name:        "Gmail",
			Description: "Gmail connector",
			TrustTier:   "official",
			BackendKind: "connector",
			Versions: []VersionEntry{
				{
					Version:       "1.0.0",
					ReleasedAt:    now.Add(-2 * time.Hour),
					ContentDigest: contentDigest,
					Artifacts: map[string]Artifact{
						"linux-amd64": {URL: "https://github.com/org/repo/releases/download/v1/gmail.tar.gz", SHA256: digest, SizeBytes: 1024},
					},
				},
				{
					Version:       "1.1.0",
					ReleasedAt:    now.Add(-time.Hour),
					Yanked:        true,
					ContentDigest: contentDigest,
					Artifacts: map[string]Artifact{
						"linux-amd64": {URL: "https://github.com/org/repo/releases/download/v1.1/gmail.tar.gz", SHA256: digest, SizeBytes: 1024},
					},
				},
			},
		}},
		Skills: []SkillEntry{{
			ID:          "pdf-extract",
			Name:        "pdf-extract",
			Description: "Extract PDFs",
			TrustTier:   "verified",
			Versions: []VersionEntry{{
				Version:       "1.0.0",
				ReleasedAt:    now.Add(-time.Hour),
				ContentDigest: contentDigest,
				Artifacts: map[string]Artifact{
					"any": {URL: "https://github.com/org/repo/releases/download/v1/pdf.tar.gz", SHA256: digest, SizeBytes: 512},
				},
			}},
		}},
	}
	rawIndex, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	rawSig, err := SignIndex(rawIndex, keyCfg.ID, priv)
	if err != nil {
		t.Fatal(err)
	}

	keys := map[string]ed25519.PublicKey{keyCfg.ID: pub}
	hosts := []string{"github.com"}

	parsed, err := VerifyAndParseIndex(rawIndex, rawSig, keys, hosts, DefaultMaxArchiveBytes, now)
	if err != nil {
		t.Fatalf("VerifyAndParseIndex: %v", err)
	}

	resolved, err := ResolvePlugin(parsed, "gmail", "linux", "amd64")
	if err != nil || resolved.Version.Version != "1.0.0" {
		t.Fatalf("ResolvePlugin(latest non-yanked) = %+v (%v), want 1.0.0", resolved, err)
	}
	if _, err := ResolvePlugin(parsed, "gmail@1.1.0", "linux", "amd64"); !fault.HasCode(err, ErrorCodeArtifactYanked) {
		t.Fatalf("ResolvePlugin(yanked) = %v, want %s", err, ErrorCodeArtifactYanked)
	}
	if _, err := ResolvePlugin(parsed, "gmail@1.0.0", "darwin", "arm64"); !fault.HasCode(err, ErrorCodePlatformUnsupported) {
		t.Fatalf("ResolvePlugin(unsupported platform) = %v, want %s", err, ErrorCodePlatformUnsupported)
	}
	skillRes, err := ResolveSkill(parsed, "pdf-extract", "darwin", "arm64")
	if err != nil || skillRes.Platform != "any" {
		t.Fatalf("ResolveSkill(any fallback) = %+v (%v)", skillRes, err)
	}

	tampered := append([]byte(nil), rawIndex...)
	tampered[0] = ' '
	if _, err := VerifyAndParseIndex(tampered, rawSig, keys, hosts, DefaultMaxArchiveBytes, now); !fault.HasCode(err, ErrorCodeSignatureInvalid) {
		t.Fatalf("tampered index = %v, want %s", err, ErrorCodeSignatureInvalid)
	}
	if _, err := VerifyAndParseIndex(rawIndex, rawSig, map[string]ed25519.PublicKey{}, hosts, DefaultMaxArchiveBytes, now); !fault.HasCode(err, ErrorCodeKeyUnknown) {
		t.Fatalf("unknown key = %v, want %s", err, ErrorCodeKeyUnknown)
	}
	if _, err := VerifyAndParseIndex(rawIndex, rawSig, keys, hosts, DefaultMaxArchiveBytes, now.Add(48*time.Hour)); !fault.HasCode(err, ErrorCodeIndexExpired) {
		t.Fatalf("expired index = %v, want %s", err, ErrorCodeIndexExpired)
	}
}

func TestExtractTarGzHardening(t *testing.T) {
	goodArchive := makeTarGz(t, []struct {
		hdr  tar.Header
		body []byte
	}{
		{hdr: tar.Header{Name: "bin/", Typeflag: tar.TypeDir, Mode: 0o755}},
		{hdr: tar.Header{Name: "bin/run", Typeflag: tar.TypeReg, Mode: 0o755}, body: []byte("#!/bin/sh\n")},
		{hdr: tar.Header{Name: "plugin.yaml", Typeflag: tar.TypeReg, Mode: 0o644}, body: []byte("id: test\n")},
	})
	dstDir := t.TempDir()
	dstRoot, err := os.OpenRoot(dstDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dstRoot.Close() })
	if err := ExtractTarGz(t.Context(), bytes.NewReader(goodArchive), dstRoot, PluginExtractLimits()); err != nil {
		t.Fatalf("ExtractTarGz(good): %v", err)
	}
	runInfo, err := os.Stat(filepath.Join(dstDir, "bin", "run"))
	if err != nil || runInfo.Mode().Perm() != 0o700 {
		t.Fatalf("executable perm = %v (%v), want 0700", runInfo.Mode().Perm(), err)
	}
	yamlInfo, err := os.Stat(filepath.Join(dstDir, "plugin.yaml"))
	if err != nil || yamlInfo.Mode().Perm() != 0o600 {
		t.Fatalf("file perm = %v (%v), want 0600", yamlInfo.Mode().Perm(), err)
	}

	badCases := []struct {
		name    string
		entries []struct {
			hdr  tar.Header
			body []byte
		}
		limits ExtractLimits
	}{
		{
			name: "path traversal",
			entries: []struct {
				hdr  tar.Header
				body []byte
			}{{hdr: tar.Header{Name: "../escape.txt", Typeflag: tar.TypeReg, Mode: 0o600}, body: []byte("x")}},
			limits: SkillExtractLimits(),
		},
		{
			name: "absolute path",
			entries: []struct {
				hdr  tar.Header
				body []byte
			}{{hdr: tar.Header{Name: "/etc/passwd", Typeflag: tar.TypeReg, Mode: 0o600}, body: []byte("x")}},
			limits: SkillExtractLimits(),
		},
		{
			name: "symlink entry",
			entries: []struct {
				hdr  tar.Header
				body []byte
			}{{hdr: tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd", Mode: 0o777}}},
			limits: SkillExtractLimits(),
		},
		{
			name: "hardlink entry",
			entries: []struct {
				hdr  tar.Header
				body []byte
			}{{hdr: tar.Header{Name: "hard", Typeflag: tar.TypeLink, Linkname: "a", Mode: 0o600}}},
			limits: SkillExtractLimits(),
		},
		{
			name: "setuid bit",
			entries: []struct {
				hdr  tar.Header
				body []byte
			}{{hdr: tar.Header{Name: "suid", Typeflag: tar.TypeReg, Mode: 0o4755}, body: []byte("x")}},
			limits: SkillExtractLimits(),
		},
		{
			name: "case collision",
			entries: []struct {
				hdr  tar.Header
				body []byte
			}{
				{hdr: tar.Header{Name: "README.md", Typeflag: tar.TypeReg, Mode: 0o600}, body: []byte("a")},
				{hdr: tar.Header{Name: "readme.md", Typeflag: tar.TypeReg, Mode: 0o600}, body: []byte("b")},
			},
			limits: SkillExtractLimits(),
		},
		{
			name: "implicit dir case collision",
			entries: []struct {
				hdr  tar.Header
				body []byte
			}{
				{hdr: tar.Header{Name: "bin/a", Typeflag: tar.TypeReg, Mode: 0o600}, body: []byte("a")},
				{hdr: tar.Header{Name: "BIN/b", Typeflag: tar.TypeReg, Mode: 0o600}, body: []byte("b")},
			},
			limits: SkillExtractLimits(),
		},
		{
			name: "bidi rune in path",
			entries: []struct {
				hdr  tar.Header
				body []byte
			}{{hdr: tar.Header{Name: "bad\u202ename.txt", Typeflag: tar.TypeReg, Mode: 0o600}, body: []byte("x")}},
			limits: SkillExtractLimits(),
		},
		{
			name: "expanded size limit",
			entries: []struct {
				hdr  tar.Header
				body []byte
			}{{hdr: tar.Header{Name: "big.bin", Typeflag: tar.TypeReg, Mode: 0o600}, body: bytes.Repeat([]byte("A"), 2048)}},
			limits: ExtractLimits{MaxCompressedBytes: 1 << 20, MaxExpandedBytes: 1024, MaxFileBytes: 1024, MaxEntries: 10, MaxDepth: 4, MaxPathBytes: 256},
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			archive := makeTarGz(t, tc.entries)
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			if err := ExtractTarGz(t.Context(), bytes.NewReader(archive), root, tc.limits); err == nil {
				t.Fatalf("ExtractTarGz(%s) succeeded, want fail-closed error", tc.name)
			}
		})
	}

	compLimited := ExtractLimits{MaxCompressedBytes: 16, MaxExpandedBytes: 1 << 20, MaxFileBytes: 1 << 20, MaxEntries: 10, MaxDepth: 4, MaxPathBytes: 256}
	compRoot, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = compRoot.Close() }()
	if err := ExtractTarGz(t.Context(), bytes.NewReader(goodArchive), compRoot, compLimited); !fault.HasCode(err, ErrorCodeArchiveTooLarge) {
		t.Fatalf("compressed limit exceeded = %v, want %s", err, ErrorCodeArchiveTooLarge)
	}
}

func TestClientLoadIndexRollbackCacheAndFetchAndExtract(t *testing.T) {
	_, priv, keyCfg := testKeyPair(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	archiveBytes := makeTarGz(t, []struct {
		hdr  tar.Header
		body []byte
	}{{hdr: tar.Header{Name: "SKILL.md", Typeflag: tar.TypeReg, Mode: 0o600}, body: []byte("# Skill\n")}})
	archSum := sha256.Sum256(archiveBytes)
	archSHA := hex.EncodeToString(archSum[:])

	makeSignedFor := func(registryID string, serial uint64) ([]byte, []byte) {
		raw, err := json.Marshal(Index{
			SchemaVersion: IndexSchemaVersion,
			RegistryID:    registryID,
			Serial:        serial,
			GeneratedAt:   now.Add(-time.Hour),
			ExpiresAt:     now.Add(24 * time.Hour),
			Skills: []SkillEntry{{
				ID:          "demo-skill",
				Name:        "demo-skill",
				Description: "Demo",
				TrustTier:   "official",
				Versions: []VersionEntry{{
					Version:       "1.0.0",
					ReleasedAt:    now.Add(-time.Hour),
					ContentDigest: strings.Repeat("c", 64),
					Artifacts: map[string]Artifact{
						"any": {URL: "https://github.com/org/repo/demo.tar.gz", SHA256: archSHA, SizeBytes: int64(len(archiveBytes))},
					},
				}},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		sig, err := SignIndex(raw, keyCfg.ID, priv)
		if err != nil {
			t.Fatal(err)
		}
		return raw, sig
	}
	makeSigned := func(serial uint64) ([]byte, []byte) {
		return makeSignedFor("aura-official", serial)
	}

	var mu sync.Mutex
	curIndex, curSig := makeSigned(5)
	fetches := 0
	mockHTTP := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			defer mu.Unlock()
			switch req.URL.Path {
			case "/index.json", "/alt/index.json":
				fetches++
				return &http.Response{StatusCode: http.StatusOK, Body: ioNopCloser(curIndex), Request: req}, nil
			case "/index.json.sig", "/alt/index.json.sig":
				return &http.Response{StatusCode: http.StatusOK, Body: ioNopCloser(curSig), Request: req}, nil
			case "/org/repo/demo.tar.gz":
				return &http.Response{StatusCode: http.StatusOK, Body: ioNopCloser(archiveBytes), Request: req}, nil
			default:
				return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Request: req}, nil
			}
		}),
	}

	dataRoot := t.TempDir()
	curTime := now
	cfg := &Config{
		Enabled:              true,
		IndexURL:             "https://raw.githubusercontent.com/index.json",
		PublicKeys:           []PublicKey{keyCfg},
		AllowedDownloadHosts: []string{"raw.githubusercontent.com", "github.com"},
		CacheTTL:             configkit.Duration(10 * time.Minute),
		RequestTimeout:       DefaultRequestTimeout,
		MaxIndexBytes:        DefaultMaxIndexBytes,
		MaxArchiveBytes:      DefaultMaxArchiveBytes,
	}
	client, err := NewClient(cfg, dataRoot, &ClientOptions{
		HTTPClient: mockHTTP,
		Now:        func() time.Time { return curTime },
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	idx1, err := client.LoadIndex(t.Context())
	if err != nil || idx1.Serial != 5 {
		t.Fatalf("LoadIndex 1 = %+v (%v)", idx1, err)
	}
	idx2, err := client.LoadIndex(t.Context())
	if err != nil || idx2.Serial != 5 || fetches != 1 {
		t.Fatalf("expected TTL cache hit (fetches=%d): %v", fetches, err)
	}

	curTime = curTime.Add(15 * time.Minute)
	mu.Lock()
	curIndex, curSig = makeSigned(4)
	mu.Unlock()
	if _, err := client.LoadIndex(t.Context()); !fault.HasCode(err, ErrorCodeIndexRollback) {
		t.Fatalf("rollback index = %v, want %s", err, ErrorCodeIndexRollback)
	}

	resolved, err := ResolveSkill(idx1, "demo-skill", "linux", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	stageDir := t.TempDir()
	stageRoot, err := os.OpenRoot(stageDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stageRoot.Close() }()
	if err := client.FetchAndExtract(t.Context(), resolved.Artifact, stageRoot, SkillExtractLimits()); err != nil {
		t.Fatalf("FetchAndExtract: %v", err)
	}
	gotSkill, err := os.ReadFile(filepath.Join(stageDir, "SKILL.md"))
	if err != nil || string(gotSkill) != "# Skill\n" {
		t.Fatalf("extracted SKILL.md = %q (%v)", string(gotSkill), err)
	}

	badArt := resolved.Artifact
	badArt.SHA256 = strings.Repeat("0", 64)
	badStage, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = badStage.Close() }()
	if err := client.FetchAndExtract(t.Context(), badArt, badStage, SkillExtractLimits()); !fault.HasCode(err, ErrorCodeDigestMismatch) {
		t.Fatalf("digest mismatch = %v, want %s", err, ErrorCodeDigestMismatch)
	}
	tmpEntries, err := os.ReadDir(filepath.Join(dataRoot, registryDirName, tmpDirName))
	if err != nil || len(tmpEntries) != 0 {
		t.Fatalf("leftover temp files after digest mismatch: %v (err=%v)", tmpEntries, err)
	}

	curTime = now.Add(-5 * time.Minute)
	mu.Lock()
	curIndex, curSig = makeSigned(5)
	mu.Unlock()
	if _, err := client.LoadIndex(t.Context()); err != nil {
		t.Fatalf("backward clock skew refetch failed: %v", err)
	}
	if fetches < 3 {
		t.Fatalf("backward clock skew should bypass cache, fetches=%d", fetches)
	}

	altCfg := *cfg
	altCfg.IndexURL = "https://raw.githubusercontent.com/alt/index.json"
	altClient, err := NewClient(&altCfg, dataRoot, &ClientOptions{
		HTTPClient: mockHTTP,
		Now:        func() time.Time { return curTime },
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	curIndex, curSig = makeSignedFor("other-registry", 1)
	mu.Unlock()
	prevFetches := fetches
	if _, err := altClient.LoadIndex(t.Context()); err != nil {
		t.Fatalf("alt IndexURL load failed: %v", err)
	}
	if fetches != prevFetches+1 {
		t.Fatalf("IndexURL change should bypass cache")
	}

	curTime = curTime.Add(20 * time.Minute)
	mu.Lock()
	curIndex, curSig = makeSignedFor("aura-official", 4)
	mu.Unlock()
	if _, err := client.LoadIndex(t.Context()); !fault.HasCode(err, ErrorCodeIndexRollback) {
		t.Fatalf("per-registry rollback after other-registry = %v, want %s", err, ErrorCodeIndexRollback)
	}

	deniedClient, err := NewClient(cfg, dataRoot, &ClientOptions{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return nil, egress.Errorf(egress.ErrorCodeEgressDenied, "blocked by egress")
			}),
		},
		Now: func() time.Time { return curTime.Add(time.Hour) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deniedClient.LoadIndex(t.Context()); !fault.HasCode(err, egress.ErrorCodeEgressDenied) {
		t.Fatalf("egress denied propagation = %v, want %s", err, egress.ErrorCodeEgressDenied)
	}

	disabledClient, err := NewClient(&Config{Enabled: false}, dataRoot, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := disabledClient.LoadIndex(t.Context()); !fault.HasCode(err, ErrorCodeRegistryDisabled) {
		t.Fatalf("disabled LoadIndex = %v, want %s", err, ErrorCodeRegistryDisabled)
	}
}

type nopCloser struct {
	*bytes.Reader
}

func (nopCloser) Close() error { return nil }

func ioNopCloser(b []byte) nopCloser {
	return nopCloser{Reader: bytes.NewReader(b)}
}
