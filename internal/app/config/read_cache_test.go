package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeReadCacheConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func TestLoad_ToolsReadCacheValidation(t *testing.T) {
	t.Run("disabled read_cache skips bounds validation", func(t *testing.T) {
		path := writeReadCacheConfig(t, `version: 1
tools:
  read_cache:
    enabled: false
    default_ttl: -5s
    max_entries: -1
`)
		res, err := Load(path)
		if err != nil {
			t.Fatalf("disabled read_cache rejected: %v", err)
		}
		if res.Config.Tools.ReadCache == nil || res.Config.Tools.ReadCache.Enabled {
			t.Fatalf("read_cache = %+v", res.Config.Tools.ReadCache)
		}
	})

	t.Run("enabled read_cache accepts valid configuration", func(t *testing.T) {
		path := writeReadCacheConfig(t, `version: 1
tools:
  read_cache:
    enabled: true
    default_ttl: 20s
    max_ttl: 120s
    max_entries: 128
    max_bytes: 1048576
    max_entry_bytes: 65536
    per_tool_ttl:
      read_file: 10s
      web_fetch: 0s
    allow_external_tools:
      - mcp_docs_search
`)
		res, err := Load(path)
		if err != nil {
			t.Fatalf("valid read_cache rejected: %v", err)
		}
		rc := res.Config.Tools.ReadCache
		if rc == nil || !rc.Enabled || time.Duration(rc.DefaultTTL) != 20*time.Second || time.Duration(rc.MaxTTL) != 120*time.Second {
			t.Fatalf("read_cache = %+v", rc)
		}
		if time.Duration(rc.PerToolTTL["web_fetch"]) != 0 {
			t.Fatalf("per_tool_ttl[web_fetch] = %v, want 0", rc.PerToolTTL["web_fetch"])
		}
	})

	t.Run("enabled read_cache rejects out-of-bounds values", func(t *testing.T) {
		cases := []struct {
			name    string
			yaml    string
			wantErr string
		}{
			{
				name: "default_ttl exceeds max_ttl",
				yaml: `version: 1
tools:
  read_cache:
    enabled: true
    default_ttl: 90s
    max_ttl: 30s
`,
				wantErr: "max_ttl",
			},
			{
				name: "max_ttl exceeds ceiling",
				yaml: `version: 1
tools:
  read_cache:
    enabled: true
    max_ttl: 11m
`,
				wantErr: "max_ttl",
			},
			{
				name: "negative per_tool_ttl",
				yaml: `version: 1
tools:
  read_cache:
    enabled: true
    per_tool_ttl:
      read_file: -1s
`,
				wantErr: "per_tool_ttl",
			},
			{
				name: "max_entry_bytes exceeds max_bytes",
				yaml: `version: 1
tools:
  read_cache:
    enabled: true
    max_bytes: 1024
    max_entry_bytes: 2048
`,
				wantErr: "max_entry_bytes",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				path := writeReadCacheConfig(t, tc.yaml)
				_, err := Load(path)
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
			})
		}
	})
}
