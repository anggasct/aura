package hooks

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()
	validDigest := sha256Hex([]byte("#!/bin/sh\necho '{}'\n"))
	boolTrue := true

	tests := []struct {
		name    string
		cfg     Config
		wantErr bool
	}{
		{
			name:    "default config is valid",
			cfg:     Default(),
			wantErr: false,
		},
		{
			name: "valid builtin guard and script rules",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 3,
				DefaultTimeout: configkit.Duration(5 * time.Second),
				Rules: []Rule{
					{
						ID:    "deny-prod-deploy",
						Event: EventPreToolUse,
						Mode:  ModeBuiltinGuard,
						Match: Matcher{
							Tools:     []string{"write_file", "edit_file"},
							PathGlobs: []string{"deploy/prod/**"},
						},
						Guard: &BuiltinGuard{
							Action:          DecisionDeny,
							DenyPathGlobs:   []string{"deploy/prod/**"},
							DenyArgPatterns: []string{`rm\s+-rf`},
							Reason:          "production manifests are protected",
						},
					},
					{
						ID:                "lint-go",
						Event:             EventPostToolUse,
						Mode:              ModeScript,
						Match:             Matcher{Tools: []string{"edit_file"}},
						WorkspaceReadOnly: true,
						Script: &ScriptSpec{
							SkillID: "dev/linter",
							Path:    "scripts/lint.sh",
							SHA256:  validDigest,
						},
					},
					{
						ID:            "verify-tests",
						Event:         EventStop,
						Mode:          ModeScript,
						OnlyIfMutated: &boolTrue,
						Script: &ScriptSpec{
							Path:   "/opt/aura/hooks/verify.sh",
							SHA256: validDigest,
						},
					},
				},
			},
			wantErr: false,
		},
		{
			name: "invalid rule id",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(10 * time.Second),
				Rules: []Rule{
					{
						ID:    "BAD ID!",
						Event: EventPreToolUse,
						Mode:  ModeBuiltinGuard,
						Guard: &BuiltinGuard{Action: DecisionDeny, Reason: "blocked"},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "duplicate rule id",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(10 * time.Second),
				Rules: []Rule{
					{
						ID:    "dup-rule",
						Event: EventPreToolUse,
						Mode:  ModeBuiltinGuard,
						Guard: &BuiltinGuard{Action: DecisionDeny, Reason: "blocked"},
					},
					{
						ID:    "dup-rule",
						Event: EventPreToolUse,
						Mode:  ModeBuiltinGuard,
						Guard: &BuiltinGuard{Action: DecisionRequireApproval, Reason: "approve"},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "invalid RE2 pattern",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(10 * time.Second),
				Rules: []Rule{
					{
						ID:    "bad-regex",
						Event: EventPreToolUse,
						Mode:  ModeBuiltinGuard,
						Guard: &BuiltinGuard{
							Action:          DecisionDeny,
							DenyArgPatterns: []string{"(?P<unclosed"},
							Reason:          "blocked",
						},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "builtin_guard on post_tool_use rejected",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(10 * time.Second),
				Rules: []Rule{
					{
						ID:    "bad-event-guard",
						Event: EventPostToolUse,
						Mode:  ModeBuiltinGuard,
						Guard: &BuiltinGuard{Action: DecisionDeny, Reason: "blocked"},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "builtin_guard on stop rejected",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(10 * time.Second),
				Rules: []Rule{
					{
						ID:    "bad-stop-guard",
						Event: EventStop,
						Mode:  ModeBuiltinGuard,
						Guard: &BuiltinGuard{Action: DecisionDeny, Reason: "blocked"},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "missing sha256 pin rejected",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(10 * time.Second),
				Rules: []Rule{
					{
						ID:    "missing-sha",
						Event: EventPostToolUse,
						Mode:  ModeScript,
						Script: &ScriptSpec{
							Path: "/opt/aura/hooks/check.sh",
						},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "malformed sha256 pin rejected",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(10 * time.Second),
				Rules: []Rule{
					{
						ID:    "bad-sha",
						Event: EventPostToolUse,
						Mode:  ModeScript,
						Script: &ScriptSpec{
							Path:   "/opt/aura/hooks/check.sh",
							SHA256: strings.ToUpper(validDigest),
						},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "relative host script path rejected",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(10 * time.Second),
				Rules: []Rule{
					{
						ID:    "rel-host-path",
						Event: EventStop,
						Mode:  ModeScript,
						Script: &ScriptSpec{
							Path:   "hooks/check.sh",
							SHA256: validDigest,
						},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "traversal host script path rejected",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(10 * time.Second),
				Rules: []Rule{
					{
						ID:    "dotdot-host-path",
						Event: EventStop,
						Mode:  ModeScript,
						Script: &ScriptSpec{
							Path:   "/opt/aura/../etc/check.sh",
							SHA256: validDigest,
						},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "max_stop_retries above ceiling rejected",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 6,
				DefaultTimeout: configkit.Duration(10 * time.Second),
			},
			wantErr: true,
		},
		{
			name: "negative max_stop_retries rejected",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: -1,
				DefaultTimeout: configkit.Duration(10 * time.Second),
			},
			wantErr: true,
		},
		{
			name: "default_timeout below minimum rejected",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(100 * time.Millisecond),
			},
			wantErr: true,
		},
		{
			name: "workspace_read_only on builtin_guard rejected",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(10 * time.Second),
				Rules: []Rule{
					{
						ID:                "ws-guard",
						Event:             EventPreToolUse,
						Mode:              ModeBuiltinGuard,
						WorkspaceReadOnly: true,
						Guard:             &BuiltinGuard{Action: DecisionDeny, Reason: "blocked"},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "rule timeout above maximum rejected",
			cfg: Config{
				Enabled:        true,
				MaxStopRetries: 2,
				DefaultTimeout: configkit.Duration(10 * time.Second),
				Rules: []Rule{
					{
						ID:      "slow-rule",
						Event:   EventPreToolUse,
						Mode:    ModeBuiltinGuard,
						Timeout: configkit.Duration(90 * time.Second),
						Guard:   &BuiltinGuard{Action: DecisionDeny, Reason: "blocked"},
					},
				},
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.cfg.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("Validate() = nil, want error")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Validate() unexpected error: %v", err)
			}
		})
	}
}

func TestMatchGlobAndExtractArgumentPaths(t *testing.T) {
	t.Parallel()

	args := map[string]any{
		"path":        "./deploy/prod/app.yaml",
		"target_path": "db/migrations/001.sql",
		"source":      "tmp/draft.yaml",
		"destination": "deploy/prod/moved.yaml",
		"file":        "configs/service.yaml",
		"paths":       []any{"git/a.go", "git/b.go"},
		"edits": []any{
			map[string]any{"path": "internal/app/app.go"},
		},
	}
	got := ExtractArgumentPaths(args)
	want := []string{
		"configs/service.yaml",
		"db/migrations/001.sql",
		"deploy/prod/app.yaml",
		"deploy/prod/moved.yaml",
		"git/a.go",
		"git/b.go",
		"internal/app/app.go",
		"tmp/draft.yaml",
	}
	if len(got) != len(want) {
		t.Fatalf("ExtractArgumentPaths = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ExtractArgumentPaths[%d] = %q, want %q", i, got[i], want[i])
		}
	}

	multiline := ExtractArgumentPaths(map[string]any{"source": "print('hello')\nprint('world')"})
	if len(multiline) != 0 {
		t.Fatalf("multiline source should not be extracted as path, got %v", multiline)
	}

	ws := t.TempDir()
	absPaths := ExtractArgumentPathsInWorkspace(map[string]any{
		"destination": filepath.Join(ws, "deploy", "prod", "app.yaml"),
	}, ws)
	if len(absPaths) != 1 || absPaths[0] != "deploy/prod/app.yaml" {
		t.Fatalf("ExtractArgumentPathsInWorkspace = %v, want [deploy/prod/app.yaml]", absPaths)
	}

	realWS := filepath.Join(ws, "real-ws")
	if err := os.MkdirAll(realWS, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	linkWS := filepath.Join(ws, "link-ws")
	if err := os.Symlink(realWS, linkWS); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	symlinkedPaths := ExtractArgumentPathsInWorkspace(map[string]any{
		"destination": filepath.Join(linkWS, "deploy", "prod", "new.yaml"),
	}, linkWS)
	if len(symlinkedPaths) != 1 || symlinkedPaths[0] != "deploy/prod/new.yaml" {
		t.Fatalf("ExtractArgumentPathsInWorkspace(symlinked non-existent) = %v, want [deploy/prod/new.yaml]", symlinkedPaths)
	}

	cases := []struct {
		pattern string
		target  string
		want    bool
	}{
		{"deploy/prod/**", "deploy/prod/app.yaml", true},
		{"deploy/prod/**", "deploy/prod/sub/k8s.yaml", true},
		{"deploy/prod/**", "deploy/staging/app.yaml", false},
		{"**/*.sql", "001.sql", true},
		{"**/*.sql", "db/migrations/001.sql", true},
		{"*.go", "main.go", true},
		{"*.go", "cmd/main.go", false},
	}
	for _, tc := range cases {
		if got := MatchGlob(tc.pattern, tc.target); got != tc.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", tc.pattern, tc.target, got, tc.want)
		}
	}
}
