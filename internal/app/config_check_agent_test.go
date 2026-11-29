package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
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
