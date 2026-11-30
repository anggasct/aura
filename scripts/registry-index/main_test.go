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

	"github.com/anggasct/aura/internal/platform/registry"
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
