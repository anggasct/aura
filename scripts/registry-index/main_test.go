package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/platform/registry"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestBuildAndWriteDeterministicIndex(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	pluginDir := t.TempDir()
	const pluginManifest = `api_version: aura.plugin/v1
id: sample-conn
version: 1.2.3
name: Sample Connector
description: Sample plugin for registry index generation.
capabilities: []
tools:
  - name: ping
    description: Ping the remote service.
    tier: read
egress:
  - api.example.com
backend:
  kind: connector
  command: ./bin/sample-conn
auth:
  kind: none
`
	if err := os.MkdirAll(filepath.Join(pluginDir, "bin"), 0o700); err != nil {
		t.Fatalf("mkdir plugin bin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.yaml"), []byte(pluginManifest), 0o600); err != nil {
		t.Fatalf("write plugin.yaml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "bin", "sample-conn"), []byte("#!/bin/sh\necho ok\n"), 0o700); err != nil {
		t.Fatalf("write plugin bin: %v", err)
	}

	skillDir := t.TempDir()
	const skillFile = `---
name: sample-skill
description: Sample skill for registry index generation.
license: Apache-2.0
metadata:
  version: "1.0.0"
---
Follow the instructions carefully.
`
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillFile), 0o600); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}

	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	outA := t.TempDir()
	outB := t.TempDir()

	baseOpts := options{
		registryID: "aura-official",
		serial:     5,
		ttl:        30 * 24 * time.Hour,
		baseURL:    "https://github.com/anggasct/aura/releases/download/v1.0.0",
		keyID:      "aura-official-2026-01",
		trustTier:  "official",
		plugins:    []string{"linux-amd64=" + pluginDir},
		skills:     []string{skillDir},
		sign:       true,
		signingKey: base64.StdEncoding.EncodeToString(priv),
	}

	optsA := baseOpts
	optsA.outDir = outA
	idxA, rawA, sigA, err := buildAndWrite(t.Context(), &optsA, now)
	if err != nil {
		t.Fatalf("buildAndWrite A: %v", err)
	}

	optsB := baseOpts
	optsB.outDir = outB
	_, rawB, sigB, err := buildAndWrite(t.Context(), &optsB, now)
	if err != nil {
		t.Fatalf("buildAndWrite B: %v", err)
	}

	if !bytes.Equal(rawA, rawB) {
		t.Fatalf("index.json is not deterministic across runs")
	}
	if !bytes.Equal(sigA, sigB) {
		t.Fatalf("index.json.sig is not deterministic across runs")
	}
	if len(idxA.Plugins) != 1 || len(idxA.Skills) != 1 {
		t.Fatalf("unexpected counts: plugins=%d skills=%d", len(idxA.Plugins), len(idxA.Skills))
	}

	cfg := registry.Default()
	verified, err := registry.VerifyAndParseIndex(
		rawA,
		sigA,
		map[string]ed25519.PublicKey{"aura-official-2026-01": pub},
		[]string{"github.com"},
		cfg.MaxArchiveBytes,
		now.Add(time.Hour),
	)
	if err != nil {
		t.Fatalf("VerifyAndParseIndex: %v", err)
	}
	if verified.Serial != 5 || verified.Plugins[0].ID != "sample-conn" || verified.Skills[0].ID != "sample-skill" {
		t.Fatalf("unexpected verified index: %+v", verified)
	}
}

func TestMultiPlatformPluginDigestResolution(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	const manifest = `api_version: aura.plugin/v1
id: multi-conn
version: 1.0.0
name: Multi-Platform Connector
description: Connector with distinct OS/arch binaries.
capabilities: []
tools:
  - name: ping
    description: Ping remote service.
    tier: read
egress:
  - api.example.com
backend:
  kind: connector
  command: ./bin/multi-conn
auth:
  kind: none
`
	makeBundle := func(binContent string) string {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o700); err != nil {
			t.Fatalf("mkdir bin: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(manifest), 0o600); err != nil {
			t.Fatalf("write plugin.yaml: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "bin", "multi-conn"), []byte(binContent), 0o700); err != nil {
			t.Fatalf("write bin: %v", err)
		}
		return dir
	}

	linuxDir := makeBundle("#!/bin/sh\necho linux-amd64-binary\n")
	darwinDir := makeBundle("#!/bin/sh\necho darwin-arm64-binary\n")
	outDir := t.TempDir()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	opts := options{
		registryID: "aura-official",
		serial:     1,
		ttl:        30 * 24 * time.Hour,
		baseURL:    "https://github.com/anggasct/aura/releases/download/v1.0.0",
		keyID:      "aura-official-2026-01",
		trustTier:  "official",
		plugins: []string{
			"linux-amd64=" + linuxDir,
			"darwin-arm64=" + darwinDir,
		},
		sign:       true,
		signingKey: base64.StdEncoding.EncodeToString(priv),
		outDir:     outDir,
	}
	idx, _, _, err := buildAndWrite(t.Context(), &opts, now)
	if err != nil {
		t.Fatalf("buildAndWrite: %v", err)
	}

	resLinux, err := registry.ResolvePlugin(idx, "multi-conn@1.0.0", "linux", "amd64")
	if err != nil {
		t.Fatalf("ResolvePlugin linux-amd64: %v", err)
	}
	resDarwin, err := registry.ResolvePlugin(idx, "multi-conn@1.0.0", "darwin", "arm64")
	if err != nil {
		t.Fatalf("ResolvePlugin darwin-arm64: %v", err)
	}
	if resLinux.ExpectedContentDigest() == resDarwin.ExpectedContentDigest() {
		t.Fatalf("expected distinct content_digest per platform, both got %s", resLinux.ExpectedContentDigest())
	}

	verifyInstall := func(label string, resolved *registry.ResolvedPlugin, archiveFile string) {
		t.Helper()
		db := sqlitetest.OpenMigrated(t, plugin.Schema())
		svc, err := plugin.OpenService(db, t.TempDir(), nil, nil)
		if err != nil {
			t.Fatalf("OpenService: %v", err)
		}
		extractDir := t.TempDir()
		stageRoot, err := os.OpenRoot(extractDir)
		if err != nil {
			t.Fatalf("open stage root: %v", err)
		}
		defer func() { _ = stageRoot.Close() }()
		f, err := os.Open(filepath.Join(outDir, archiveFile))
		if err != nil {
			t.Fatalf("open archive %s: %v", archiveFile, err)
		}
		defer func() { _ = f.Close() }()
		if err := registry.ExtractTarGz(t.Context(), f, stageRoot, registry.ExtractLimits{
			MaxCompressedBytes: plugin.MaxBundleFileBytes,
			MaxExpandedBytes:   plugin.MaxBundleBytes,
			MaxFileBytes:       plugin.MaxBundleFileBytes,
			MaxEntries:         plugin.MaxBundleEntries,
			MaxDepth:           16,
			MaxPathBytes:       512,
		}); err != nil {
			t.Fatalf("ExtractTarGz %s: %v", label, err)
		}
		res, err := svc.InstallFromRegistry(t.Context(), stageRoot, resolved.Entry.ID, resolved.Version.Version, resolved.ExpectedContentDigest())
		if err != nil {
			t.Fatalf("InstallFromRegistry %s: %v", label, err)
		}
		if res.ID != "multi-conn" || res.Version != "1.0.0" || res.State != plugin.StateQuarantined {
			t.Fatalf("unexpected install result for %s: %+v", label, res)
		}
	}

	verifyInstall("linux-amd64", resLinux, "aura-registry-plugin-multi-conn_1.0.0_linux_amd64.tar.gz")
	verifyInstall("darwin-arm64", resDarwin, "aura-registry-plugin-multi-conn_1.0.0_darwin_arm64.tar.gz")
}

func TestSkillMetadataVersionValidationAndDefault(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	badSkillDir := t.TempDir()
	const badSkillFile = `---
name: bad-ver-skill
description: Skill with malformed metadata version.
metadata:
  version: "banana"
---
Body.
`
	if err := os.WriteFile(filepath.Join(badSkillDir, "SKILL.md"), []byte(badSkillFile), 0o600); err != nil {
		t.Fatalf("write bad SKILL.md: %v", err)
	}
	badOpts := options{
		registryID: "aura-official",
		serial:     1,
		ttl:        24 * time.Hour,
		baseURL:    "https://github.com/anggasct/aura/releases/download/v1.0.0",
		keyID:      "aura-official-2026-01",
		trustTier:  "official",
		skills:     []string{badSkillDir},
		sign:       true,
		signingKey: base64.StdEncoding.EncodeToString(priv),
		outDir:     t.TempDir(),
	}
	if _, _, _, err := buildAndWrite(t.Context(), &badOpts, now); err == nil {
		t.Fatalf("expected error for invalid metadata.version \"banana\", got nil")
	}

	defaultSkillDir := t.TempDir()
	const defaultSkillFile = `---
name: default-ver-skill
description: Skill without metadata version.
---
Body.
`
	if err := os.WriteFile(filepath.Join(defaultSkillDir, "SKILL.md"), []byte(defaultSkillFile), 0o600); err != nil {
		t.Fatalf("write default SKILL.md: %v", err)
	}
	defaultOpts := badOpts
	defaultOpts.skills = []string{defaultSkillDir}
	defaultOpts.outDir = t.TempDir()
	idx, _, _, err := buildAndWrite(t.Context(), &defaultOpts, now)
	if err != nil {
		t.Fatalf("buildAndWrite default version: %v", err)
	}
	if len(idx.Skills) != 1 || len(idx.Skills[0].Versions) != 1 || idx.Skills[0].Versions[0].Version != "1.0.0" {
		t.Fatalf("expected default version 1.0.0, got %+v", idx.Skills)
	}
}
