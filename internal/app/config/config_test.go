package config

import (
	"bytes"
	"encoding"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
)

const testdataDir = "../../../testdata"

const (
	invalidCode    = ErrorCode(configkit.ErrorCodeInvalid)
	unknownKeyCode = ErrorCode(configkit.ErrorCodeUnknownKey)
	malformedCode  = ErrorCode(configkit.ErrorCodeMalformed)

	personaInvalidCode = ErrorCode(auraagent.ErrorCodePersonaInvalid)
	personaSecretCode  = ErrorCode(auraagent.ErrorCodePersonaSecret)
	bindingInvalidCode = ErrorCode(auraagent.ErrorCodeBindingInvalid)

	modelProtocolInvalidCode       = ErrorCode(model.ErrorCodeProtocolInvalid)
	modelCapabilityUnsupportedCode = ErrorCode(model.ErrorCodeCapabilityUnsupported)
	modelProviderInvalidCode       = ErrorCode(model.ErrorCodeProviderInvalid)
)

func unknownKeyText(path, position string) string {
	return path + " (" + position + "): config_unknown_key: unknown key"
}

func invalidText(path, position, detail string) string {
	return path + " (" + position + "): config_invalid: " + detail
}

func problemText(err error, want string) string {
	if strings.Contains(want, " (line ") || strings.Contains(want, " (env ") {
		return err.Error()
	}
	return stripPositions(err.Error())
}

func requireProblemText(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("Load succeeded, want the problem %q", want)
	}
	if !slices.Contains(strings.Split(strings.TrimPrefix(err.Error(), "config: "), "\n"), want) {
		t.Fatalf("Load error = %v, want the problem %q", err, want)
	}
}

func codeOf(err error) (ErrorCode, bool) {
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return code, true
	}
	if code, ok := fault.CodeOf[configkit.ErrorCode](err); ok {
		return ErrorCode(code), true
	}
	if code, ok := fault.CodeOf[model.ErrorCode](err); ok {
		return ErrorCode(code), true
	}
	if code, ok := fault.CodeOf[auraagent.ErrorCode](err); ok {
		return ErrorCode(code), true
	}
	if code, ok := fault.CodeOf[principal.ErrorCode](err); ok {
		return ErrorCode(code), true
	}
	return "", false
}

var updateGolden = flag.Bool("update", false, "rewrite golden files")

func fixture(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join(testdataDir, "config", name)
}

func TestMarshalDefault_GoldenFile(t *testing.T) {
	defaults := Default()
	got, err := Marshal(&defaults)
	if err != nil {
		t.Fatalf("Marshal(Default()): %v", err)
	}
	goldenPath := filepath.Join(testdataDir, "golden", "config.yaml")
	if *updateGolden {
		if err := os.WriteFile(goldenPath, got, 0o600); err != nil {
			t.Fatalf("rewrite golden: %v", err)
		}
		return
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("golden mismatch\n--- got ---\n%s--- want ---\n%s", got, want)
	}
}

func TestLoad_ValidFile(t *testing.T) {
	res, err := Load(fixture(t, "valid.yaml"))
	if err != nil {
		t.Fatalf("Load(valid): %v", err)
	}
	cfg := res.Config
	if cfg.Version != 1 {
		t.Errorf("Version = %d, want 1", cfg.Version)
	}
	if cfg.Server.Host != "0.0.0.0" || cfg.Server.Port != 9090 {
		t.Errorf("Server = %+v, want host 0.0.0.0 port 9090", cfg.Server)
	}
	if got := time.Duration(cfg.Runtime.ShutdownTimeout); got != 10*time.Second {
		t.Errorf("ShutdownTimeout = %v, want 10s", got)
	}
	if cfg.Runtime.MaxActiveTurns != 8 || cfg.Runtime.MaxPendingTurns != 128 {
		t.Errorf("Runtime limits = %+v, want 8 active and 128 pending", cfg.Runtime)
	}
	if cfg.Logging.Level != "debug" || cfg.Logging.Format != "json" {
		t.Errorf("Logging = %+v, want debug/json", cfg.Logging)
	}
	if res.DefaultGenerated {
		t.Error("DefaultGenerated = true for an existing file")
	}
}

func TestLoad_EnvOverride(t *testing.T) {
	t.Setenv("AURA_SERVER_PORT", "7777")
	t.Setenv("AURA_RUNTIME_SHUTDOWN_TIMEOUT", "45s")
	t.Setenv("AURA_LOGGING_LEVEL", "warn")

	res, err := Load(fixture(t, "valid.yaml"))
	if err != nil {
		t.Fatalf("Load with env: %v", err)
	}
	cfg := res.Config
	if cfg.Server.Port != 7777 {
		t.Errorf("Port = %d, want 7777 (env override)", cfg.Server.Port)
	}
	if got := time.Duration(cfg.Runtime.ShutdownTimeout); got != 45*time.Second {
		t.Errorf("ShutdownTimeout = %v, want 45s (env override)", got)
	}
	if cfg.Logging.Level != "warn" {
		t.Errorf("Level = %q, want warn (env override)", cfg.Logging.Level)
	}
	if cfg.Logging.Format != "json" {
		t.Errorf("Format = %q, want json (unchanged from file)", cfg.Logging.Format)
	}
}

func TestLoad_EnvOverrideDoesNotPersist(t *testing.T) {
	src := fixture(t, "valid.yaml")
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	dst := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(dst, data, 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}

	t.Setenv("AURA_SERVER_PORT", "5555")
	if _, err := Load(dst); err != nil {
		t.Fatalf("Load: %v", err)
	}
	after, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("re-read: %v", err)
	}
	if !bytes.Equal(after, data) {
		t.Fatalf("config file was modified by env override\nbefore:\n%s\nafter:\n%s", data, after)
	}
}

func TestLoad_NoExplicitConfigBootsInMemoryWithoutWritingOrScanningYAML(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("AURA_CONFIG", "")

	t.Run("in_memory_defaults_and_env_overrides", func(t *testing.T) {
		t.Setenv("AURA_SERVER_PORT", "8388")
		t.Setenv("AURA_STORAGE_ARTIFACT_QUOTA", "4MiB")

		res, err := Load("")
		if err != nil {
			t.Fatalf("Load default: %v", err)
		}
		cfg := res.Config
		if cfg.Server.Port != 8388 {
			t.Errorf("Port = %d, want env override 8388", cfg.Server.Port)
		}
		if int64(cfg.Replay.MaxTranscriptBytes) != 4*1024*1024 {
			t.Errorf("Replay.MaxTranscriptBytes = %d, want clamped 4MiB", cfg.Replay.MaxTranscriptBytes)
		}
		if !res.DefaultGenerated {
			t.Error("DefaultGenerated = false, want true when no explicit config is provided")
		}
		if res.Path != "" {
			t.Errorf("Path = %q, want empty string for in-memory defaults", res.Path)
		}

		auraDir := filepath.Join(dir, "aura")
		if _, err := os.Stat(auraDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected zero config directory/files created under %s, got stat err: %v", auraDir, err)
		}
	})

	auraDir := filepath.Join(dir, "aura")
	if err := os.MkdirAll(auraDir, 0o700); err != nil {
		t.Fatalf("mkdir aura dir: %v", err)
	}
	for _, legacyName := range []string{"config.yaml", "aura.yaml"} {
		legacyPath := filepath.Join(auraDir, legacyName)
		if err := os.WriteFile(legacyPath, []byte("version: 1\nserver:\n  port: 9999\n"), 0o600); err != nil {
			t.Fatalf("write legacy %s: %v", legacyName, err)
		}
	}

	t.Run("ignores_legacy_yaml_without_explicit_flag", func(t *testing.T) {
		resIgnoreLegacy, err := Load("")
		if err != nil {
			t.Fatalf("Load without explicit flag when legacy YAML exists: %v", err)
		}
		if resIgnoreLegacy.Path != "" || !resIgnoreLegacy.DefaultGenerated {
			t.Fatalf("unexpected load result = (Path=%q, DefaultGenerated=%v), want empty Path and DefaultGenerated=true", resIgnoreLegacy.Path, resIgnoreLegacy.DefaultGenerated)
		}
		if resIgnoreLegacy.Config.Server.Port != 8280 {
			t.Fatalf("Port = %d, want 8280 (must not auto-scan legacy YAML)", resIgnoreLegacy.Config.Server.Port)
		}
	})

	explicitPath := filepath.Join(auraDir, "aura.yaml")
	t.Run("explicit_flag_path", func(t *testing.T) {
		resExplicit, err := Load(explicitPath)
		if err != nil {
			t.Fatalf("Load explicit path: %v", err)
		}
		if resExplicit.Path != explicitPath || resExplicit.DefaultGenerated || resExplicit.Config.Server.Port != 9999 {
			t.Fatalf("explicit Load = (Path=%q, DefaultGenerated=%v, Port=%d)", resExplicit.Path, resExplicit.DefaultGenerated, resExplicit.Config.Server.Port)
		}
	})

	t.Run("explicit_env_path", func(t *testing.T) {
		t.Setenv("AURA_CONFIG", explicitPath)
		resEnvExplicit, err := Load("")
		if err != nil {
			t.Fatalf("Load via AURA_CONFIG: %v", err)
		}
		if resEnvExplicit.Path != explicitPath || resEnvExplicit.DefaultGenerated || resEnvExplicit.Config.Server.Port != 9999 {
			t.Fatalf("AURA_CONFIG Load = (Path=%q, DefaultGenerated=%v, Port=%d)", resEnvExplicit.Path, resEnvExplicit.DefaultGenerated, resEnvExplicit.Config.Server.Port)
		}
	})

	t.Run("missing_explicit_path_fails_closed", func(t *testing.T) {
		missingPath := filepath.Join(dir, "missing.yaml")
		t.Setenv("AURA_CONFIG", missingPath)
		if _, err := Load(""); err == nil || !strings.Contains(err.Error(), "file not found") {
			t.Fatalf("Load missing AURA_CONFIG = %v, want file not found", err)
		}
	})
}

func TestMarshalWritesNilValuesByTheirKind(t *testing.T) {
	defaults := Default()
	defaults.Capabilities.Enabled = nil
	defaults.Broadcast.Destinations = nil
	defaults.Tools = nil
	data, err := Marshal(&defaults)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	text := string(data)
	cases := []struct {
		name string
		line string
	}{
		{"nil list", "  enabled: []\n"},
		{"nil map", "  destinations: {}\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(text, tc.line) {
				t.Errorf("marshalled config lacks %q:\n%s", tc.line, text)
			}
		})
	}
	t.Run("nil section", func(t *testing.T) {
		if strings.HasPrefix(text, "tools:") || strings.Contains(text, "\ntools:") {
			t.Errorf("marshalled config carries a tools key:\n%s", text)
		}
	})
}

var tagKeyPattern = regexp.MustCompile(`(?:^|\s)([A-Za-z0-9_]+):"`)

func TestConfigFieldsCarryOneJSONTag(t *testing.T) {
	seen := map[reflect.Type]bool{}
	modulePrefix := strings.TrimSuffix(reflect.TypeFor[Config]().PkgPath(), "app/config")
	var walk func(path string, typ reflect.Type)
	walk = func(path string, typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || !strings.HasPrefix(typ.PkgPath(), modulePrefix) || reflect.PointerTo(typ).Implements(reflect.TypeFor[encoding.TextUnmarshaler]()) || seen[typ] {
			return
		}
		seen[typ] = true
		for field := range typ.Fields() {
			fieldPath := path + "." + field.Name
			var keys []string
			for _, match := range tagKeyPattern.FindAllStringSubmatch(string(field.Tag), -1) {
				keys = append(keys, match[1])
			}
			if !slices.Equal(keys, []string{"json"}) {
				t.Errorf("%s has tag keys %v, want only json", fieldPath, keys)
			}
			walk(fieldPath, field.Type)
		}
	}
	walk("Config", reflect.TypeFor[Config]())
	if len(seen) < 2 {
		t.Fatalf("walk visited %d struct types, want the whole config tree", len(seen))
	}
}

func TestLoad_MalformedYAML(t *testing.T) {
	_, err := Load(fixture(t, "invalid.yaml"))
	if err == nil {
		t.Fatal("expected error for malformed YAML, got nil")
	}
	if !strings.HasPrefix(err.Error(), "config: ") {
		t.Errorf("error %q missing config component prefix", err)
	}
	if !strings.Contains(err.Error(), "invalid YAML") {
		t.Errorf("error %q does not mention invalid YAML", err)
	}
	if !strings.Contains(err.Error(), "line") {
		t.Errorf("error %q does not specify a line", err)
	}
}

func TestLoad_UnknownKey(t *testing.T) {
	_, err := Load(fixture(t, "unknown_keys.yaml"))
	if err == nil {
		t.Fatal("expected error for unknown key, got nil")
	}
	if !strings.HasPrefix(err.Error(), "config: ") {
		t.Errorf("error %q missing config component prefix", err)
	}
	wantCode(t, err, unknownKeyCode)
	if !strings.Contains(err.Error(), unknownKeyText("server.typo", "line 4, column 3")) {
		t.Errorf("error %q does not name the offending key and its position", err)
	}
}

func TestLoad_RemovedSyncKeysAreUnknown(t *testing.T) {
	contents := map[string]string{
		"profiles":            "version: 1\nsync:\n  profiles: foo\n",
		"conflict_strategy":   "version: 1\nsync:\n  conflict_strategy: theirs\n",
		"include_db_snapshot": "version: 1\nsync:\n  include_db_snapshot: true\n",
	}
	for key, content := range contents {
		t.Run(key, func(t *testing.T) {
			_, err := Load(writeTempConfig(t, content))
			wantCode(t, err, unknownKeyCode)
			if want := unknownKeyText("sync."+key, "line 3, column 3"); !strings.Contains(err.Error(), want) {
				t.Errorf("Load error = %v, want %q", err, want)
			}
			if strings.Contains(err.Error(), "removed") {
				t.Errorf("Load error = %v, want no removal hint", err)
			}
		})
	}
}

func TestLoad_ExplicitPathMissing(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	if err == nil {
		t.Fatal("expected error for missing explicit path, got nil")
	}
	if !strings.Contains(err.Error(), "config: file not found") {
		t.Errorf("error %q does not report file not found under config prefix", err)
	}
}

func TestLoad_WrongVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("version: 2\nserver:\n  host: 127.0.0.1\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, err := Load(path)
	if err == nil {
		t.Fatal("expected error for unsupported version, got nil")
	}
	if code, ok := codeOf(err); !ok || code != ErrorCodeVersionUnsupported {
		t.Errorf("codeOf(%v) = %q, %v; want %q, true", err, code, ok, ErrorCodeVersionUnsupported)
	}
	if !strings.Contains(err.Error(), `unsupported version 2 (supported: 1)`) {
		t.Errorf("error %q does not report unsupported version", err)
	}
}

func TestLoad_EnvironmentCannotUpgradeSchemaVersion(t *testing.T) {
	path := writeTempConfig(t, "version: 1\nserver:\n  host: 127.0.0.1\n")
	t.Setenv("AURA_VERSION", "2")
	_, err := Load(path)
	if code, ok := codeOf(err); !ok || code != ErrorCodeVersionUnsupported {
		t.Fatalf("codeOf(%v) = %q, %v; want %q, true", err, code, ok, ErrorCodeVersionUnsupported)
	}
}

func TestLoad_StrictRuntimeAndCapabilityShapes(t *testing.T) {
	tests := []struct {
		name     string
		content  string
		path     string
		position string
		detail   string
	}{
		{
			name:     "capability scalar",
			content:  "version: 1\ncapabilities:\n  enabled: sample\n",
			path:     "capabilities.enabled",
			position: "line 3, column 12",
			detail:   "source data must be an array or slice, got string",
		},
		{
			name:     "runtime quoted integer",
			content:  "version: 1\nruntime:\n  max_active_turns: \"4\"\n",
			path:     "runtime.max_active_turns",
			position: "line 3, column 21",
			detail:   "must be an integer",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeTempConfig(t, tt.content))
			requireProblemText(t, err, invalidText(tt.path, tt.position, tt.detail))
		})
	}
}

func TestLoad_ExplicitZeroRuntimeValuesRejected(t *testing.T) {
	path := writeTempConfig(t, "version: 1\nruntime:\n  max_active_turns: 0\n")
	_, err := Load(path)
	if err == nil || !strings.Contains(stripPositions(err.Error()), "runtime.max_active_turns: config_invalid: must be positive") {
		t.Fatalf("Load error = %v, want explicit zero to be rejected", err)
	}
}

func TestRuntimeRunRetentionDefaultsAndValidates(t *testing.T) {
	loads := []struct {
		name    string
		content string
		env     string
		want    time.Duration
	}{
		{name: "absent key", content: "version: 1\n", want: 720 * time.Hour},
		{name: "explicit value", content: "version: 1\nruntime:\n  run_retention: 48h\n", want: 48 * time.Hour},
		{name: "environment override", content: "version: 1\nruntime:\n  run_retention: 48h\n", env: "96h", want: 96 * time.Hour},
	}
	for _, tc := range loads {
		t.Run(tc.name, func(t *testing.T) {
			if tc.env != "" {
				t.Setenv("AURA_RUNTIME_RUN_RETENTION", tc.env)
			}
			res, err := Load(writeTempConfig(t, tc.content))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := time.Duration(res.Config.Runtime.RunRetention); got != tc.want {
				t.Fatalf("run_retention = %v, want %v", got, tc.want)
			}
		})
	}
	for _, value := range []string{"23h", "0s", "-48h"} {
		t.Run("below the floor "+value, func(t *testing.T) {
			_, err := Load(writeTempConfig(t, "version: 1\nruntime:\n  run_retention: "+value+"\n"))
			if code, ok := codeOf(err); !ok || code != invalidCode {
				t.Fatalf("Load error = %v, want %s", err, invalidCode)
			}
			if !strings.Contains(stripPositions(err.Error()), "runtime.run_retention: config_invalid: must be at least 24h") {
				t.Fatalf("Load error = %v, want the floor named", err)
			}
		})
	}
	t.Run("not a duration string", func(t *testing.T) {
		_, err := Load(writeTempConfig(t, "version: 1\nruntime:\n  run_retention: 720\n"))
		requireProblemText(t, err, invalidText("runtime.run_retention", "line 3, column 18", "must be a duration written as a string"))
	})
}

func TestLoad_PathIsDirectory(t *testing.T) {
	_, err := Load(t.TempDir())
	if err == nil {
		t.Fatal("expected error when config path is a directory, got nil")
	}
	if !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("error %q does not report directory", err)
	}
}

func TestLoad_AuraConfigEnvPath(t *testing.T) {
	t.Setenv("AURA_CONFIG", fixture(t, "valid.yaml"))
	res, err := Load("")
	if err != nil {
		t.Fatalf("Load with AURA_CONFIG: %v", err)
	}
	if res.Config.Server.Port != 9090 {
		t.Errorf("Port = %d, want 9090 from AURA_CONFIG file", res.Config.Server.Port)
	}
}

func TestLoad_AuraConfigEnvMissingErrors(t *testing.T) {
	t.Setenv("AURA_CONFIG", filepath.Join(t.TempDir(), "absent.yaml"))
	_, err := Load("")
	if err == nil {
		t.Fatal("expected error for missing AURA_CONFIG path, got nil")
	}
	if !strings.Contains(err.Error(), "config: file not found") {
		t.Errorf("error %q does not report file not found under config prefix", err)
	}
}

func TestLoad_WithModelsSection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := `version: 1
server:
  host: 127.0.0.1
models:
  definitions:
    primary:
      protocol: anthropic_messages
      model: claude-sonnet-4-20250514
      base_url: https://api.anthropic.com
      api_key_ref: env://ANTHROPIC_API_KEY
      capabilities:
        streaming: true
        tools: true
        structured_output: false
        vision: true
        audio: false
        reasoning: true
        context_tokens: 200000
        tokenizer: anthropic
        usage_reporting: true
  routing:
    summarize: primary
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	res, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg := res.Config
	primary := cfg.Models.Definitions["primary"]
	if primary.Protocol != "anthropic_messages" || primary.Model != "claude-sonnet-4-20250514" || primary.APIKeyRef.String() != "env://ANTHROPIC_API_KEY" {
		t.Errorf("primary = %+v", primary)
	}
	if cfg.Models.Routing["summarize"] != "primary" {
		t.Errorf("routing.summarize = %q, want primary", cfg.Models.Routing["summarize"])
	}
	if cfg.Models.RequestTimeout != configkit.Duration(120*time.Second) {
		t.Errorf("RequestTimeout = %v, want the 120s default", cfg.Models.RequestTimeout)
	}
	if cfg.Models.StreamingIdleTimeout != configkit.Duration(60*time.Second) {
		t.Errorf("StreamingIdleTimeout = %v, want the 60s default", cfg.Models.StreamingIdleTimeout)
	}
	if cfg.Server.Host != "127.0.0.1" || cfg.Server.Port != 8280 {
		t.Errorf("Server defaults = %+v", cfg.Server)
	}
	if cfg.Runtime.MaxActiveTurns != 4 || cfg.Runtime.MaxPendingTurns != 64 {
		t.Errorf("Runtime defaults = %+v", cfg.Runtime)
	}
	if cfg.Logging.Level != "info" || cfg.Logging.Format != "text" {
		t.Errorf("Logging defaults = %+v", cfg.Logging)
	}
}

func TestLoad_UnknownKeyInsideAgentDefinitionsRejected(t *testing.T) {
	tests := []struct {
		name    string
		item    string
		wantErr string
	}{
		{
			name:    "unknown item key",
			item:    "      typo_key: oops",
			wantErr: unknownKeyText("agents.definitions[0].typo_key", "line 10, column 7"),
		},
		{
			name:    "legacy capabilities key rejected",
			item:    "      capabilities: [code.review]",
			wantErr: unknownKeyText("agents.definitions[0].capabilities", "line 10, column 7"),
		},
		{
			name:    "misspelled routing_tags key",
			item:    "      routing_tagz: [code.review]",
			wantErr: unknownKeyText("agents.definitions[0].routing_tagz", "line 10, column 7"),
		},
		{
			name:    "unknown key inside limits",
			item:    "      limits:\n        turn_timeot: 30s",
			wantErr: unknownKeyText("agents.definitions[0].limits.turn_timeot", "line 11, column 9"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content := `version: 1
agents:
  definitions:
    - id: reviewer
      description: Reviews changes
      instructions: Review carefully.
      tools: [read_files]
      routing_tags: [code.review]
      model_route: fast
` + tt.item + `
`
			_, err := Load(writeTempConfig(t, content))
			if err == nil {
				t.Fatal("expected unknown key error inside agents.definitions item")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error %q does not name the offending key", err)
			}
		})
	}
}

func TestLoad_AgentDefinitionsKnownFieldsAccepted(t *testing.T) {
	content := `version: 1
agents:
  definitions:
    - id: reviewer
      description: Reviews changes
      instructions: Review carefully.
      tools: [read_files]
      routing_tags: [code.review]
      model_route: fast
      limits:
        turn_timeout: 30s
`
	res, err := Load(writeTempConfig(t, content))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defs := res.Config.Agents.Definitions
	if len(defs) != 1 {
		t.Fatalf("got %d definitions, want 1", len(defs))
	}
	d := defs[0]
	if d.ID != "reviewer" || d.Description != "Reviews changes" || d.Instructions != "Review carefully." {
		t.Errorf("scalar fields = %+v", d)
	}
	if len(d.Tools) != 1 || d.Tools[0] != "read_files" {
		t.Errorf("Tools = %v", d.Tools)
	}
	if len(d.RoutingTags) != 1 || d.RoutingTags[0] != "code.review" {
		t.Errorf("RoutingTags = %v", d.RoutingTags)
	}
	if d.ModelRoute != "fast" {
		t.Errorf("ModelRoute = %q", d.ModelRoute)
	}
	if d.Limits.TurnTimeout != configkit.Duration(30*time.Second) {
		t.Errorf("Limits.TurnTimeout = %v", d.Limits.TurnTimeout)
	}
}

func TestLoad_UnknownKeyInsideModelsRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	content := `version: 1
models:
  definitions:
    primary:
      protocol: anthropic_messages
      model: claude-sonnet-4-20250514
      api_key_ref: env://ANTHROPIC_API_KEY
      capabilities:
        streaming: true
        tools: true
        structured_output: false
        vision: true
        audio: false
        reasoning: true
        context_tokens: 200000
        tokenizer: anthropic
        usage_reporting: true
      typo_key: nope
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, err := Load(path)
	if err == nil {
		t.Fatal("expected unknown key error inside models")
	}
	wantCode(t, err, unknownKeyCode)
	if !strings.Contains(err.Error(), unknownKeyText("models.definitions.primary.typo_key", "line 18, column 7")) {
		t.Errorf("error %q does not name the offending key and its position", err)
	}
}

func TestLoad_ModelProtocolAndCapabilityValidation(t *testing.T) {
	valid := `version: 1
models:
  definitions:
    primary:
      protocol: anthropic_messages
      model: claude-sonnet
      base_url: https://api.anthropic.com
      api_key_ref: env://ANTHROPIC_API_KEY
      capabilities:
        streaming: true
        tools: true
        structured_output: false
        vision: true
        audio: false
        reasoning: true
        context_tokens: 200000
        tokenizer: anthropic
        usage_reporting: true
`
	tests := []struct {
		name    string
		content string
		code    ErrorCode
		want    string
	}{
		{
			name:    "unknown protocol",
			content: strings.Replace(valid, "anthropic_messages", "unknown_protocol", 1),
			code:    modelProtocolInvalidCode,
			want:    "unsupported protocol",
		},
		{
			name:    "missing capabilities",
			content: strings.Replace(valid, "      capabilities:\n        streaming: true\n        tools: true\n        structured_output: false\n        vision: true\n        audio: false\n        reasoning: true\n        context_tokens: 200000\n        tokenizer: anthropic\n        usage_reporting: true\n", "", 1),
			code:    modelCapabilityUnsupportedCode,
			want:    "requires positive context_tokens and a tokenizer",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeTempConfig(t, tt.content))
			if code, ok := codeOf(err); !ok || code != tt.code {
				t.Fatalf("codeOf(%v) = %q, %v; want %q, true", err, code, ok, tt.code)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q does not contain %q", err, tt.want)
			}
		})
	}
}

func TestLoad_InvalidDefinitionNameReportsKeyPosition(t *testing.T) {
	content := `version: 1
models:
  definitions:
    Bad Name:
      protocol: openai_chat_compat
      model: m
      base_url: https://x.example.com
      api_key_ref: env://K
      capabilities:
        context_tokens: 1000
        tokenizer: t
`
	_, err := Load(writeTempConfig(t, content))
	if err == nil {
		t.Fatal("expected the invalid definition name to be rejected")
	}
	want := "models.definitions[Bad Name] (line 4, column 5): config_invalid: has an invalid name"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error %q does not contain %q", err, want)
	}
}

func TestLoad_InlineModelAPIKeyRejected(t *testing.T) {
	content := `version: 1
models:
  definitions:
    primary:
      protocol: anthropic_messages
      model: claude-sonnet
      base_url: https://api.anthropic.com
      api_key_ref: env://ANTHROPIC_API_KEY
      api_key: inline-secret
      capabilities:
        streaming: true
        tools: true
        structured_output: false
        vision: true
        audio: false
        reasoning: true
        context_tokens: 200000
        tokenizer: anthropic
        usage_reporting: true
`
	_, err := Load(writeTempConfig(t, content))
	wantCode(t, err, unknownKeyCode)
	if !strings.Contains(err.Error(), unknownKeyText("models.definitions.primary.api_key", "line 9, column 7")) {
		t.Fatalf("Load error = %v, want inline API key rejection", err)
	}
}

func TestLoad_ModelSecretReferencesAndLoopback(t *testing.T) {
	content := `version: 1
models:
  definitions:
    primary:
      protocol: anthropic_messages
      model: claude-sonnet
      base_url: https://api.anthropic.com
      api_key_ref: env://ANTHROPIC_API_KEY
      capabilities:
        streaming: true
        tools: true
        structured_output: false
        vision: true
        audio: false
        reasoning: true
        context_tokens: 200000
        tokenizer: anthropic
        usage_reporting: true
    auxiliary:
      protocol: openai_chat_compat
      model: local-model
      base_url: http://127.0.0.1:11434/v1
      capabilities:
        streaming: true
        tools: false
        structured_output: false
        vision: false
        audio: false
        reasoning: false
        context_tokens: 32768
        tokenizer: unknown
        usage_reporting: false
`
	result, err := Load(writeTempConfig(t, content))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	primary := result.Config.Models.Definitions["primary"]
	if primary.APIKeyRef.String() != "env://ANTHROPIC_API_KEY" {
		t.Errorf("primary secret reference = %+v", primary)
	}
	if auxiliary := result.Config.Models.Definitions["auxiliary"]; !auxiliary.APIKeyRef.IsZero() {
		t.Errorf("loopback secret reference = %+v", auxiliary)
	}
}

func TestLoad_ModelDefinitionEnvironmentOverride(t *testing.T) {
	content := `version: 1
models:
  definitions:
    primary:
      protocol: anthropic_messages
      model: claude-sonnet
      base_url: https://api.anthropic.com
      api_key_ref: env://ANTHROPIC_API_KEY
      capabilities:
        streaming: true
        tools: true
        structured_output: false
        vision: true
        audio: false
        reasoning: true
        context_tokens: 200000
        tokenizer: anthropic
        usage_reporting: true
`
	t.Setenv("AURA_MODELS_DEFINITIONS_PRIMARY_MODEL", "claude-opus")
	result, err := Load(writeTempConfig(t, content))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := result.Config.Models.Definitions["primary"].Model; got != "claude-opus" {
		t.Errorf("model = %q, want claude-opus", got)
	}
}

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestLoad_DuplicateKeyInArbitrarySection(t *testing.T) {
	content := `version: 1
server:
  host: 127.0.0.1
  port: 8280
  port: 9000
`
	_, err := Load(writeTempConfig(t, content))
	wantCode(t, err, malformedCode)
	if !strings.Contains(err.Error(), "server.port (line 5, column 3): config_malformed: duplicate key") {
		t.Fatalf("Load error = %v, want duplicate key rejection", err)
	}
}

func TestLoad_UnknownEnvKeyWarns(t *testing.T) {
	t.Setenv("AURA_BOGUS_OVERRIDE", "1")
	t.Setenv(envConfigVar, fixture(t, "valid.yaml"))
	res, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	found := false
	for _, key := range res.Warnings {
		if key == "AURA_BOGUS_OVERRIDE" {
			found = true
		}
		if key == envConfigVar {
			t.Errorf("AURA_CONFIG itself must not warn")
		}
	}
	if !found {
		t.Errorf("Warnings = %v, want AURA_BOGUS_OVERRIDE listed", res.Warnings)
	}
}

func TestLoad_QuotedPortRejected(t *testing.T) {
	content := `version: 1
server:
  host: 127.0.0.1
  port: "9090"
`
	_, err := Load(writeTempConfig(t, content))
	requireProblemText(t, err, invalidText("server.port", "line 4, column 9", "must be an integer"))
}

func TestLoad_PortOutOfRange(t *testing.T) {
	for _, port := range []string{"99999", "-1"} {
		content := "version: 1\nserver:\n  host: 127.0.0.1\n  port: " + port + "\n"
		_, err := Load(writeTempConfig(t, content))
		wantCode(t, err, invalidCode)
	}
}

func TestLoad_EmptyRoutingMapLoads(t *testing.T) {
	content := `version: 1
models:
  routing: {}
`
	res, err := Load(writeTempConfig(t, content))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(res.Config.Models.Routing) != 0 {
		t.Errorf("Routing = %v, want empty (explicitly cleared)", res.Config.Models.Routing)
	}
}

func TestLoad_RoutingUndefinedModelRejected(t *testing.T) {
	content := `version: 1
models:
  definitions:
    primary:
      protocol: anthropic_messages
      model: claude-sonnet
      base_url: https://api.anthropic.com
      api_key_ref: env://ANTHROPIC_API_KEY
      capabilities:
        streaming: true
        tools: true
        structured_output: false
        vision: true
        audio: false
        reasoning: true
        context_tokens: 200000
        tokenizer: anthropic
        usage_reporting: true
  routing:
    summarize: auxiliary
`
	_, err := Load(writeTempConfig(t, content))
	wantCode(t, err, invalidCode)
}

func TestLoad_NonDurationTimeoutRejected(t *testing.T) {
	content := `version: 1
models:
  request_timeout: 120
`
	_, err := Load(writeTempConfig(t, content))
	requireProblemText(t, err, invalidText("models.request_timeout", "line 3, column 20", "must be a duration written as a string"))
}

func TestLoad_StorageSectionDefaultsAndOverrides(t *testing.T) {
	content := `version: 1
storage:
  path: /data/aura
  busy_timeout: 10s
  max_open_connections: 8
  artifact_quota: 2GiB
  backup_directory: /data/backups
  backup_at: "04:30"
  backup_every: weekly
  backup_retention: 3
`
	res, err := Load(writeTempConfig(t, content))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	s := res.Config.Storage
	if s.Path != "/data/aura" || s.BackupDirectory != "/data/backups" {
		t.Errorf("paths = %q / %q", s.Path, s.BackupDirectory)
	}
	if s.BusyTimeout != configkit.Duration(10*time.Second) {
		t.Errorf("BusyTimeout = %v, want 10s", s.BusyTimeout)
	}
	if s.MaxOpenConnections != 8 {
		t.Errorf("MaxOpenConnections = %d, want 8", s.MaxOpenConnections)
	}
	if s.ArtifactQuota != configkit.ByteSize(2<<30) {
		t.Errorf("ArtifactQuota = %v, want 2GiB", s.ArtifactQuota)
	}
	if s.BackupAt != "04:30" {
		t.Errorf("BackupAt = %q, want 04:30", s.BackupAt)
	}
	if s.BackupEvery != "weekly" {
		t.Errorf("BackupEvery = %q, want weekly", s.BackupEvery)
	}
	if s.BackupRetention != 3 {
		t.Errorf("BackupRetention = %d, want 3", s.BackupRetention)
	}
}

func TestLoad_StorageDefaultsApplied(t *testing.T) {
	res, err := Load(writeTempConfig(t, "version: 1\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	s := res.Config.Storage
	if s.BusyTimeout != configkit.Duration(5*time.Second) {
		t.Errorf("BusyTimeout = %v, want default 5s", s.BusyTimeout)
	}
	if s.MaxOpenConnections != 4 {
		t.Errorf("MaxOpenConnections = %d, want default 4", s.MaxOpenConnections)
	}
	if s.ArtifactQuota != configkit.ByteSize(5<<30) {
		t.Errorf("ArtifactQuota = %v, want default 5GiB", s.ArtifactQuota)
	}
	if s.BackupAt != "03:00" {
		t.Errorf("BackupAt = %q, want default 03:00", s.BackupAt)
	}
	if s.BackupEvery != "daily" {
		t.Errorf("BackupEvery = %q, want default daily", s.BackupEvery)
	}
	if s.BackupRetention != 7 {
		t.Errorf("BackupRetention = %d, want default 7", s.BackupRetention)
	}
}

func TestLoad_StorageValidation(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{name: "connections too low", content: "storage:\n  max_open_connections: 0\n", want: "storage.max_open_connections: config_invalid: 0 is out of range (1-16)"},
		{name: "connections too high", content: "storage:\n  max_open_connections: 17\n", want: "storage.max_open_connections: config_invalid: 17 is out of range (1-16)"},
		{name: "zero quota", content: "storage:\n  artifact_quota: \"0\"\n", want: "storage.artifact_quota: config_invalid: must be positive"},
		{name: "zero busy timeout", content: "storage:\n  busy_timeout: 0s\n", want: "storage.busy_timeout: config_invalid: must be positive"},
		{name: "invalid backup at", content: "storage:\n  backup_at: \"99:00\"\n", want: "storage.backup_at: config_invalid: hour must be between 00 and 23"},
		{name: "invalid backup every", content: "storage:\n  backup_every: hourly\n", want: "storage.backup_every: config_invalid: must be daily or weekly"},
		{name: "retention too low", content: "storage:\n  backup_retention: 2\n", want: "storage.backup_retention: config_invalid: must be between 3 and 30"},
		{name: "retention too high", content: "storage:\n  backup_retention: 31\n", want: "storage.backup_retention: config_invalid: must be between 3 and 30"},
		{name: "quota not a size", content: "storage:\n  artifact_quota: [1, 2]\n", want: "storage.artifact_quota: config_invalid: must be a byte size written as a string"},
		{name: "quota invalid size", content: "storage:\n  artifact_quota: 5XB\n", want: "invalid size"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTempConfig(t, "version: 1\n"+tc.content))
			if err == nil || !strings.Contains(stripPositions(err.Error()), tc.want) {
				t.Fatalf("Load error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestLoad_StorageEnvOverride(t *testing.T) {
	t.Setenv("AURA_STORAGE_MAX_OPEN_CONNECTIONS", "2")
	t.Setenv("AURA_STORAGE_ARTIFACT_QUOTA", "1GiB")
	t.Setenv("AURA_STORAGE_BUSY_TIMEOUT", "3s")
	res, err := Load(writeTempConfig(t, "version: 1\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	s := res.Config.Storage
	if s.MaxOpenConnections != 2 {
		t.Errorf("MaxOpenConnections = %d, want 2 from env", s.MaxOpenConnections)
	}
	if s.ArtifactQuota != configkit.ByteSize(1<<30) {
		t.Errorf("ArtifactQuota = %v, want 1GiB from env", s.ArtifactQuota)
	}
	if s.BusyTimeout != configkit.Duration(3*time.Second) {
		t.Errorf("BusyTimeout = %v, want 3s from env", s.BusyTimeout)
	}
}

func TestLoad_EnvOnlyModelDefinitionValidated(t *testing.T) {
	t.Setenv("AURA_MODELS_DEFINITIONS_SECONDARY_PROTOCOL", "anthropic_messages")
	t.Setenv("AURA_MODELS_DEFINITIONS_SECONDARY_MODEL", "claude-sonnet")
	t.Setenv("AURA_MODELS_DEFINITIONS_SECONDARY_BASE_URL", "https://api.anthropic.com")
	t.Setenv("AURA_MODELS_DEFINITIONS_SECONDARY_API_KEY_REF", "env://ANTHROPIC_API_KEY")
	content := `version: 1
`
	_, err := Load(writeTempConfig(t, content))
	wantCode(t, err, modelCapabilityUnsupportedCode)
}

func TestDurationYAMLRoundTrip(t *testing.T) {
	cfg := Default()
	data, err := Marshal(&cfg)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	loaded, err := Load(writeTempConfig(t, string(data)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	decoded := loaded.Config
	if decoded.Runtime.TurnTimeout != cfg.Runtime.TurnTimeout {
		t.Errorf("TurnTimeout round trip = %v, want %v", decoded.Runtime.TurnTimeout, cfg.Runtime.TurnTimeout)
	}
	if decoded.Models.RequestTimeout != cfg.Models.RequestTimeout {
		t.Errorf("RequestTimeout round trip = %v, want %v", decoded.Models.RequestTimeout, cfg.Models.RequestTimeout)
	}
}

func wantCode(t *testing.T, err error, want ErrorCode) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %s, got nil", want)
	}
	got, ok := codeOf(err)
	if !ok {
		t.Fatalf("error %v carries no config code, want %s", err, want)
	}
	if got != want {
		t.Errorf("error code = %s, want %s", got, want)
	}
}

func mustRegistry(t *testing.T, definitions ...capability.Definition) capability.Registry {
	t.Helper()
	registry, err := capability.NewRegistry(definitions...)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	return registry
}

func TestLoad_DuplicateCapabilitiesRejected(t *testing.T) {
	path := writeTempConfig(t, "version: 1\ncapabilities:\n  enabled: [sample, sample]\n")
	_, err := Load(path)
	requireProblemText(t, err, invalidText("capabilities.enabled[1]", "line 3, column 21", "is listed more than once"))
	if strings.Contains(err.Error(), "sample") {
		t.Fatalf("Load error = %v, want the capability name left out", err)
	}
}

func TestLoad_NegativeMaxConcurrentStepsRejected(t *testing.T) {
	content := "version: 1\nworkflows:\n  max_concurrent_steps: -4\n"
	_, err := Load(writeTempConfig(t, content))
	if err == nil || !strings.Contains(stripPositions(err.Error()), "workflows.max_concurrent_steps: config_invalid: must be at least 1") {
		t.Fatalf("Load error = %v, want negative max_concurrent_steps rejection", err)
	}
}

func TestLoad_UnknownCapability(t *testing.T) {
	path := writeTempConfig(t, "version: 1\ncapabilities:\n  enabled: [unknown-test]\n")
	_, err := Load(path)
	if !fault.HasCode(err, capability.ErrorCodeCapabilityUnknown) {
		t.Fatalf("error = %v, want code %s", err, capability.ErrorCodeCapabilityUnknown)
	}
}

func TestLoad_EnabledCapabilityAbsentFromBuild(t *testing.T) {
	registry := mustRegistry(t, capability.Definition{
		Name:     "sample",
		Profiles: []capability.Profile{capability.ProfileCore},
	})
	build, err := capability.NewBuild(string(capability.ProfileCore), nil, "linux")
	if err != nil {
		t.Fatalf("NewBuild: %v", err)
	}
	path := writeTempConfig(t, "version: 1\ncapabilities:\n  enabled: [sample]\n")
	result, err := LoadWithOptions(path, LoadOptions{Build: build, Registry: registry})
	if err != nil {
		t.Fatalf("absent capability state must load, not fail: %v", err)
	}
	if !fault.HasCode(result.CapabilityStateError, capability.ErrorCodeCapabilityUnavailable) {
		t.Fatalf("error = %v, want code %s", result.CapabilityStateError, capability.ErrorCodeCapabilityUnavailable)
	}
	status, ok := result.CapabilityReport.Status("sample")
	if !ok || status.Compiled || !status.Enabled {
		t.Fatalf("absent capability status = %+v, %v", status, ok)
	}
}

func TestLoad_MissingDependencyState(t *testing.T) {
	registry := mustRegistry(t, capability.Definition{
		Name:       "sample-runtime",
		Effectful:  true,
		Profiles:   []capability.Profile{capability.ProfileExecLinux},
		Dependency: "sample-host-runtime",
	})
	build, err := capability.NewBuild(string(capability.ProfileExecLinux), []string{"sample-runtime"}, "linux")
	if err != nil {
		t.Fatalf("NewBuild: %v", err)
	}
	options := LoadOptions{Build: build, Registry: registry}

	disabledPath := writeTempConfig(t, "version: 1\ntools: {}\nskills:\n  roots: [/tmp/aura/skills]\ncontext:\n  recent_complete_turns: 5\nprofile: {}\nchildren:\n  recovery: interrupt\nvision: {}\ncapabilities:\n  enabled: []\n")
	result, err := LoadWithOptions(disabledPath, options)
	if err != nil {
		t.Fatalf("LoadWithOptions disabled missing dependency: %v", err)
	}
	status, ok := result.CapabilityReport.Status("sample-runtime")
	if !ok || status.State != capability.StateMissing || status.MissingDependency != "sample-host-runtime" {
		t.Fatalf("missing dependency status = %+v, %v", status, ok)
	}

	enabledPath := writeTempConfig(t, "version: 1\ntools: {}\nskills:\n  roots: [/tmp/aura/skills]\ncontext:\n  recent_complete_turns: 5\nprofile: {}\nchildren:\n  recovery: interrupt\nvision: {}\ncapabilities:\n  enabled: [sample-runtime]\n")
	result, err = LoadWithOptions(enabledPath, options)
	if err != nil {
		t.Fatalf("missing dependency state must load, not fail: %v", err)
	}
	if !fault.HasCode(result.CapabilityStateError, capability.ErrorCodeDependencyMissing) {
		t.Fatalf("error = %v, want code %s", result.CapabilityStateError, capability.ErrorCodeDependencyMissing)
	}
}

func TestLoad_CapabilitiesEnvironmentOverride(t *testing.T) {
	registry := mustRegistry(t, capability.Definition{
		Name:     "sample",
		Profiles: []capability.Profile{capability.ProfileCore},
	})
	build, err := capability.NewBuild(string(capability.ProfileCore), []string{"sample"}, "linux")
	if err != nil {
		t.Fatalf("NewBuild: %v", err)
	}
	t.Setenv("AURA_CAPABILITIES_ENABLED", "sample")
	path := writeTempConfig(t, "version: 1\ncapabilities:\n  enabled: []\n")
	result, err := LoadWithOptions(path, LoadOptions{Build: build, Registry: registry})
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}
	status, ok := result.CapabilityReport.Status("sample")
	if !ok || status.State != capability.StateEnabled {
		t.Fatalf("enabled status = %+v, %v", status, ok)
	}
}

func TestResolvePath_XDGEmptyFallsBack(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("AURA_CONFIG", "")
	home := t.TempDir()
	t.Setenv("HOME", home)

	path, explicit, err := resolvePath("")
	if err != nil {
		t.Fatalf("resolvePath: %v", err)
	}
	if explicit {
		t.Error("explicit = true, want false for default resolution")
	}
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatalf("UserConfigDir: %v", err)
	}
	want := filepath.Join(base, "aura", "config.yaml")
	if path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
}

func TestLoad_ModelRoutesValidation(t *testing.T) {
	validModels := `
version: 1
models:
  definitions:
    primary-model:
      protocol: openai_responses
      model: gpt-5
      base_url: https://api.openai.com
      api_key_ref: env://TEST_API_KEY
      capabilities:
        context_tokens: 128000
        tokenizer: o200k
    backup-model:
      protocol: anthropic_messages
      model: claude-3-7
      base_url: https://api.anthropic.com
      api_key_ref: env://TEST_API_KEY
      capabilities:
        context_tokens: 200000
        tokenizer: anthropic
`
	cases := []struct {
		name      string
		yaml      string
		wantError string
	}{
		{
			name: "valid_routes",
			yaml: validModels + `
model_routes:
  primary:
    candidates: ["primary-model", "backup-model"]
    max_provider_attempts: 4
    retry_delay_budget: 20s
    cost_budget_usd: 1.00
    circuit:
      failure_threshold: 3
      open_duration: 5m
      max_open_duration: 1h
`,
		},
		{
			name: "zero_candidates_rejected",
			yaml: validModels + `
model_routes:
  primary:
    candidates: []
`,
			wantError: "requires at least one candidate",
		},
		{
			name: "too_many_candidates_rejected",
			yaml: validModels + `
model_routes:
  primary:
    candidates: ["primary-model", "backup-model", "primary-model", "backup-model", "extra"]
`,
			wantError: "exceeds maximum chain depth of 4 candidates",
		},
		{
			name: "duplicate_candidates_rejected",
			yaml: validModels + `
model_routes:
  primary:
    candidates: ["primary-model", "primary-model"]
`,
			wantError: "duplicate candidate",
		},
		{
			name: "unknown_definition_rejected",
			yaml: validModels + `
model_routes:
  primary:
    candidates: ["nonexistent-model"]
`,
			wantError: "references unknown model definition",
		},
		{
			name: "negative_attempts_rejected",
			yaml: validModels + `
model_routes:
  primary:
    candidates: ["primary-model"]
    max_provider_attempts: -1
`,
			wantError: "max_provider_attempts: config_invalid: must not be negative",
		},
		{
			name: "unknown_key_in_route_rejected",
			yaml: validModels + `
model_routes:
  primary:
    candidates: ["primary-model"]
    api_key: secret
`,
			wantError: "unknown key",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TEST_API_KEY", "secret-token")
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			res, err := Load(path)
			if tc.wantError != "" {
				if err == nil {
					t.Fatalf("Load() succeeded, want error containing %q", tc.wantError)
				}
				if !strings.Contains(stripPositions(err.Error()), tc.wantError) {
					t.Fatalf("Load() error = %v, want substring %q", err, tc.wantError)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() unexpected error: %v", err)
			}
			r, ok := res.Config.ModelRoutes["primary"]
			if !ok {
				t.Fatal("expected primary route to be present")
			}
			if len(r.Candidates) != 2 || r.Candidates[0] != "primary-model" || r.Candidates[1] != "backup-model" {
				t.Errorf("Candidates = %v, want [primary-model backup-model]", r.Candidates)
			}
			if r.MaxProviderAttempts != 4 {
				t.Errorf("MaxProviderAttempts = %d, want 4", r.MaxProviderAttempts)
			}
			if time.Duration(r.RetryDelayBudget) != 20*time.Second {
				t.Errorf("RetryDelayBudget = %v, want 20s", r.RetryDelayBudget)
			}
			if r.CostBudgetUSD != 1.00 {
				t.Errorf("CostBudgetUSD = %f, want 1.00", r.CostBudgetUSD)
			}
			if r.Circuit.FailureThreshold != 3 {
				t.Errorf("Circuit.FailureThreshold = %d, want 3", r.Circuit.FailureThreshold)
			}
		})
	}
}

func TestLoad_ModelRoutesDefaultsAndEnv(t *testing.T) {
	rawYAML := `
version: 1
models:
  definitions:
    primary:
      protocol: openai_responses
      model: gpt-5
      base_url: https://api.openai.com
      api_key_ref: env://TEST_API_KEY
      capabilities:
        context_tokens: 128000
        tokenizer: o200k
    auxiliary:
      protocol: anthropic_messages
      model: claude-3-7
      base_url: https://api.anthropic.com
      api_key_ref: env://TEST_API_KEY
      capabilities:
        context_tokens: 200000
        tokenizer: anthropic
`
	t.Setenv("TEST_API_KEY", "secret-token")
	t.Setenv("AURA_MODEL_ROUTES_PRIMARY_MAX_PROVIDER_ATTEMPTS", "6")
	t.Setenv("AURA_MODEL_ROUTES_PRIMARY_COST_BUDGET_USD", "2.50")

	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(rawYAML), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	res, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	r, ok := res.Config.ModelRoutes["primary"]
	if !ok {
		t.Fatal("expected primary route to be present in defaults")
	}
	if len(r.Candidates) != 1 || r.Candidates[0] != "primary" {
		t.Errorf("Candidates = %v, want [primary]", r.Candidates)
	}
	if r.MaxProviderAttempts != 6 {
		t.Errorf("MaxProviderAttempts = %d, want 6 (from env)", r.MaxProviderAttempts)
	}
	if r.CostBudgetUSD != 2.50 {
		t.Errorf("CostBudgetUSD = %f, want 2.50 (from env)", r.CostBudgetUSD)
	}
}

func TestLoad_RejectsTheRemovedDurableSection(t *testing.T) {
	t.Run("a durable section is refused as an unknown key", func(t *testing.T) {
		_, err := Load(writeTempConfig(t, "version: 1\ndurable:\n  enabled: false\n"))
		if err == nil {
			t.Fatal("expected error for the removed durable section, got nil")
		}
		if !strings.HasPrefix(err.Error(), "config: ") {
			t.Errorf("error %q missing config component prefix", err)
		}
		wantCode(t, err, unknownKeyCode)
		if !strings.Contains(err.Error(), unknownKeyText("durable", "line 2, column 1")) {
			t.Errorf("error %q does not name the durable key and its position", err)
		}
	})
	t.Run("a durable environment variable is reported, not applied", func(t *testing.T) {
		t.Setenv("AURA_DURABLE_ENABLED", "true")
		res, err := Load(writeTempConfig(t, "version: 1\n"))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !slices.Contains(res.Warnings, "AURA_DURABLE_ENABLED") {
			t.Errorf("Warnings = %v, want AURA_DURABLE_ENABLED listed", res.Warnings)
		}
	})
}

func TestModelAPIKeyIsAReference(t *testing.T) {
	for _, tc := range []struct {
		text string
		want secret.Reference
	}{
		{"env://K", secret.Reference{Env: "K"}},
		{"file:///run/secrets/model-key", secret.Reference{File: "/run/secrets/model-key"}},
	} {
		t.Run(tc.text, func(t *testing.T) {
			result, err := Load(writeTempConfig(t, "version: 1\n"+testModelDefinition+"      api_key_ref: "+tc.text+"\n"+providerTestCapabilities))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := result.Config.Models.Definitions["primary"].APIKeyRef.Reference(); got != tc.want {
				t.Errorf("api_key_ref resolves to %+v, want %+v", got, tc.want)
			}
		})
	}
	for _, key := range []string{"api_key_env: K", "api_key_file: /run/secrets/model-key"} {
		t.Run("old key "+key, func(t *testing.T) {
			_, err := Load(writeTempConfig(t, "version: 1\n"+testModelDefinition+"      "+key+"\n"+providerTestCapabilities))
			want := unknownKeyText("models.definitions.primary."+strings.Split(key, ":")[0], "line 8, column 7")
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("error = %v, want %q", err, want)
			}
		})
	}
}

func TestLoad_RuntimeToolBudgetEnvOverrides(t *testing.T) {
	t.Run("valid overrides", func(t *testing.T) {
		t.Setenv("AURA_RUNTIME_ANSWER_RESERVE", "15s")
		t.Setenv("AURA_RUNTIME_MAX_CONSECUTIVE_TOOL_ERRORS", "2")
		t.Setenv("AURA_RUNTIME_MAX_TOOL_ERRORS_PER_TURN", "6")
		t.Setenv("AURA_RUNTIME_MAX_REPEATED_TOOL_CALLS", "4")
		t.Setenv("AURA_RUNTIME_LOOP_OSCILLATION_CYCLES", "3")
		t.Setenv("AURA_RUNTIME_MAX_LOOP_NUDGES", "2")

		res, err := Load(fixture(t, "valid.yaml"))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if got := time.Duration(res.Config.Runtime.AnswerReserve); got != 15*time.Second {
			t.Errorf("AnswerReserve = %v, want 15s", got)
		}
		if got := res.Config.Runtime.MaxConsecutiveToolErrors; got != 2 {
			t.Errorf("MaxConsecutiveToolErrors = %d, want 2", got)
		}
		if got := res.Config.Runtime.MaxToolErrorsPerTurn; got != 6 {
			t.Errorf("MaxToolErrorsPerTurn = %d, want 6", got)
		}
		if got := res.Config.Runtime.MaxRepeatedToolCalls; got != 4 {
			t.Errorf("MaxRepeatedToolCalls = %d, want 4", got)
		}
		if got := res.Config.Runtime.LoopOscillationCycles; got != 3 {
			t.Errorf("LoopOscillationCycles = %d, want 3", got)
		}
		if got := res.Config.Runtime.MaxLoopNudges; got != 2 {
			t.Errorf("MaxLoopNudges = %d, want 2", got)
		}
	})
	t.Run("answer reserve at or above turn timeout is refused", func(t *testing.T) {
		t.Setenv("AURA_RUNTIME_TURN_TIMEOUT", "20s")
		t.Setenv("AURA_RUNTIME_ANSWER_RESERVE", "20s")
		_, err := Load(fixture(t, "valid.yaml"))
		requireProblemText(t, err, invalidText("runtime.answer_reserve", "env AURA_RUNTIME_ANSWER_RESERVE", "must be less than runtime.turn_timeout"))
	})
	t.Run("total errors below consecutive errors is refused", func(t *testing.T) {
		t.Setenv("AURA_RUNTIME_MAX_CONSECUTIVE_TOOL_ERRORS", "5")
		t.Setenv("AURA_RUNTIME_MAX_TOOL_ERRORS_PER_TURN", "4")
		_, err := Load(fixture(t, "valid.yaml"))
		requireProblemText(t, err, invalidText("runtime.max_tool_errors_per_turn", "env AURA_RUNTIME_MAX_TOOL_ERRORS_PER_TURN", "must be at least runtime.max_consecutive_tool_errors"))
	})
	t.Run("repeated tool calls of 1 is refused", func(t *testing.T) {
		t.Setenv("AURA_RUNTIME_MAX_REPEATED_TOOL_CALLS", "1")
		_, err := Load(fixture(t, "valid.yaml"))
		requireProblemText(t, err, invalidText("runtime.max_repeated_tool_calls", "env AURA_RUNTIME_MAX_REPEATED_TOOL_CALLS", "must be 0 or at least 2"))
	})
	t.Run("loop oscillation cycles of 1 is refused", func(t *testing.T) {
		t.Setenv("AURA_RUNTIME_LOOP_OSCILLATION_CYCLES", "1")
		_, err := Load(fixture(t, "valid.yaml"))
		requireProblemText(t, err, invalidText("runtime.loop_oscillation_cycles", "env AURA_RUNTIME_LOOP_OSCILLATION_CYCLES", "must be 0 or at least 2"))
	})
	t.Run("max loop nudges above 3 is refused", func(t *testing.T) {
		t.Setenv("AURA_RUNTIME_MAX_LOOP_NUDGES", "4")
		_, err := Load(fixture(t, "valid.yaml"))
		requireProblemText(t, err, invalidText("runtime.max_loop_nudges", "env AURA_RUNTIME_MAX_LOOP_NUDGES", "must be between 0 and 3"))
	})
}
