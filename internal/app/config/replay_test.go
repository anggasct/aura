package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	turnops "github.com/anggasct/aura/internal/platform/turn/ops"
)

func TestReplayConfigDefaultsAndValidation(t *testing.T) {
	cfg := Default()
	if !cfg.Replay.Enabled || cfg.Replay.MaxEvents != turnops.DefaultMaxEvents || cfg.Replay.MaxTranscriptBytes != turnops.DefaultMaxTranscriptBytes {
		t.Fatalf("default Replay config = %+v", cfg.Replay)
	}
	if err := cfg.Replay.Validate(cfg.Storage.ArtifactQuota); err != nil {
		t.Fatalf("default Replay.Validate: %v", err)
	}

	cases := []struct {
		name string
		cfg  turnops.Config
	}{
		{name: "zero max_events", cfg: turnops.Config{Enabled: true, MaxEvents: 0, MaxTranscriptBytes: 1024}},
		{name: "too large max_events", cfg: turnops.Config{Enabled: true, MaxEvents: turnops.MaxAllowedEvents + 1, MaxTranscriptBytes: 1024}},
		{name: "zero max_transcript_bytes", cfg: turnops.Config{Enabled: true, MaxEvents: 100, MaxTranscriptBytes: 0}},
		{name: "exceeds artifact_quota", cfg: turnops.Config{Enabled: true, MaxEvents: 100, MaxTranscriptBytes: cfg.Storage.ArtifactQuota + 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(cfg.Storage.ArtifactQuota); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestReplayLiveModeRejectedAsUnknownKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	content := "version: 1\nreplay:\n  enabled: true\n  live_mode: false\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "live_mode") {
		t.Fatalf("Load with replay.live_mode = %v, want unknown key error mentioning live_mode", err)
	}
	if !fault.HasCode(err, configkit.ErrorCodeUnknownKey) {
		t.Fatalf("Load with replay.live_mode error code != %s: %v", configkit.ErrorCodeUnknownKey, err)
	}
}
