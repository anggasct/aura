package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/spf13/cobra"
)

func runConfigCheck(t *testing.T, yamlContent string) (string, error) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("AURA_CONFIG", "")
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	var out, errOut bytes.Buffer
	cmd := &cobra.Command{Use: "check"}
	cmd.SetContext(t.Context())
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := ConfigCheck(cmd, &GlobalFlags{ConfigPath: cfgPath})
	return out.String(), err
}

func TestConfigCheckRejectsUnknownPersonaTool(t *testing.T) {
	cfg := `version: 1
agents:
  definitions:
    - id: custom
      description: "Custom persona."
      instructions: "Be helpful."
      tools:
        - read_file
        - nonexistent_tool
`
	out, err := runConfigCheck(t, cfg)
	if err == nil {
		t.Fatalf("ConfigCheck() succeeded with output %q, want %s", out, auraagent.ErrorCodeUnknownTool)
	}
	if !fault.HasCode(err, auraagent.ErrorCodeUnknownTool) {
		t.Fatalf("ConfigCheck() error = %v, want code %s", err, auraagent.ErrorCodeUnknownTool)
	}
	if out != "" {
		t.Errorf("ConfigCheck() stdout = %q, want empty on failure", out)
	}
}

func TestConfigCheckValidatesAgentRegistryAndRouter(t *testing.T) {
	t.Run("accepts builtin and operation persona tools", func(t *testing.T) {
		cfg := `version: 1
agents:
  definitions:
    - id: custom
      description: "Custom persona."
      instructions: "Be helpful."
      tools:
        - read_file
        - aura_cron_list
`
		out, err := runConfigCheck(t, cfg)
		if err != nil {
			t.Fatalf("ConfigCheck() error = %v", err)
		}
		if !strings.Contains(out, "config ok: config.yaml\n") {
			t.Errorf("ConfigCheck() stdout = %q, want config ok", out)
		}
	})

	t.Run("accepts configured mcp server tool", func(t *testing.T) {
		cfg := `version: 1
mcp:
  servers:
    - name: docs
      transport: stdio
      command: /bin/echo
agents:
  definitions:
    - id: main
      tools:
        - read_file
        - mcp_docs
`
		out, err := runConfigCheck(t, cfg)
		if err != nil {
			t.Fatalf("ConfigCheck() error = %v", err)
		}
		if !strings.Contains(out, "config ok: config.yaml\n") {
			t.Errorf("ConfigCheck() stdout = %q, want config ok", out)
		}
	})

	t.Run("rejects invalid eval behavior schedule", func(t *testing.T) {
		cfg := `version: 1
models:
  definitions:
    auxiliary:
      provider: gemini
      model: gemini-2.5-flash
      api_key_ref: env://TEST_GEMINI_KEY
      capabilities:
        context_tokens: 128000
        tokenizer: sentencepiece
agents:
  definitions:
    - id: custom
      description: "Custom persona."
      instructions: "Be helpful."
      evals:
        behavior:
          schedule: "not a cron"
`
		out, err := runConfigCheck(t, cfg)
		if !fault.HasCode(err, auraagent.ErrorCodeDefinitionInvalid) {
			t.Fatalf("ConfigCheck() error = %v, want code %s", err, auraagent.ErrorCodeDefinitionInvalid)
		}
		if out != "" {
			t.Errorf("ConfigCheck() stdout = %q, want empty on failure", out)
		}
	})

	t.Run("rejects binding to unknown persona", func(t *testing.T) {
		cfg := `version: 1
owner:
  identities:
    - telegram:123456
channels:
  telegram:
    enabled: true
    accounts:
      - name: main
        bot_token_ref: env://TEST_TG_TOKEN
bindings:
  - persona: ghost
    channel: telegram
    account: main
    user_id: "123456"
`
		out, err := runConfigCheck(t, cfg)
		if !fault.HasCode(err, auraagent.ErrorCodeBindingInvalid) || !strings.Contains(err.Error(), "is not a registered persona") {
			t.Fatalf("ConfigCheck() error = %v, want %s mentioning unregistered persona", err, auraagent.ErrorCodeBindingInvalid)
		}
		if out != "" {
			t.Errorf("ConfigCheck() stdout = %q, want empty on failure", out)
		}
	})
}

func TestConfigCheckJSONOfflineAndRejectsInvalidBindings(t *testing.T) {
	t.Run("valid config succeeds without creating live database", func(t *testing.T) {
		dataRoot := t.TempDir()
		cfgPath := writeStorageConfig(t, dataRoot)
		out, err := execute(t, "config", "check", "--config", cfgPath, "--json")
		if err != nil {
			t.Fatalf("config check --json: %v", err)
		}
		var payload struct {
			OK   bool   `json:"ok"`
			File string `json:"file"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("unmarshal json %q: %v", out, err)
		}
		if !payload.OK || payload.File != "config.yaml" {
			t.Fatalf("payload = %+v, want ok=true file=config.yaml", payload)
		}
		if _, err := os.Stat(filepath.Join(dataRoot, liveDatabaseFilename)); !os.IsNotExist(err) {
			t.Fatalf("config check --json must not create live database (stat err = %v)", err)
		}
	})

	t.Run("invalid binding config fails without creating live database", func(t *testing.T) {
		dataRoot := t.TempDir()
		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		content := "version: 1\nstorage:\n  path: " + dataRoot + "\nowner:\n  identities:\n    - telegram:123456\nchannels:\n  telegram:\n    enabled: true\n    accounts:\n      - name: main\n        bot_token_ref: env://TEST_TG_TOKEN\nbindings:\n  - persona: ghost\n    channel: telegram\n    account: main\n    user_id: \"123456\"\n"
		if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		_, err := execute(t, "config", "check", "--config", cfgPath, "--json")
		if err == nil {
			t.Fatal("config check --json with invalid binding: expected error, got nil")
		}
		if !fault.HasCode(err, auraagent.ErrorCodeBindingInvalid) {
			t.Fatalf("error = %v, want %s", err, auraagent.ErrorCodeBindingInvalid)
		}
		if _, statErr := os.Stat(filepath.Join(dataRoot, liveDatabaseFilename)); !os.IsNotExist(statErr) {
			t.Fatalf("config check --json must not create live database on failure (stat err = %v)", statErr)
		}
	})

	t.Run("resolves AURA_CONFIG without --config flag", func(t *testing.T) {
		dataRoot := t.TempDir()
		cfgPath := filepath.Join(t.TempDir(), "env-config.yaml")
		content := "version: 1\nstorage:\n  path: " + dataRoot + "\nowner:\n  identities:\n    - telegram:123456\nchannels:\n  telegram:\n    enabled: true\n    accounts:\n      - name: main\n        bot_token_ref: env://TEST_TG_TOKEN\nbindings:\n  - persona: ghost\n    channel: telegram\n    account: main\n    user_id: \"123456\"\n"
		if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		t.Setenv("AURA_CONFIG", cfgPath)
		_, err := execute(t, "config", "check", "--json")
		if err == nil {
			t.Fatal("config check --json via AURA_CONFIG with invalid binding: expected error, got nil")
		}
		if !fault.HasCode(err, auraagent.ErrorCodeBindingInvalid) {
			t.Fatalf("error = %v, want %s", err, auraagent.ErrorCodeBindingInvalid)
		}
		if _, statErr := os.Stat(filepath.Join(dataRoot, liveDatabaseFilename)); !os.IsNotExist(statErr) {
			t.Fatalf("config check --json via AURA_CONFIG must not create live database (stat err = %v)", statErr)
		}
	})
}

func TestDoctorJSONOutputsStructuredFindings(t *testing.T) {
	dataRoot := t.TempDir()
	cfgPath := writeStorageConfig(t, dataRoot)
	out, _ := execute(t, "doctor", "--config", cfgPath, "--json")
	var payload struct {
		Status   string           `json:"status"`
		Findings []health.Finding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("doctor --json output is not valid JSON (%v):\n%s", err, out)
	}
	if payload.Status == "" {
		t.Fatalf("doctor --json returned empty status: %s", out)
	}
	if len(payload.Findings) == 0 {
		t.Fatalf("doctor --json returned no findings: %s", out)
	}
}
