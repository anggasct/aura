package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

func writeCanaryInspectConfig(t *testing.T, dataRoot string) (cfgPath string, canaries []string) {
	t.Helper()
	workspaceDir := filepath.Join(t.TempDir(), "canary-workspace-secret")
	cfgPath = filepath.Join(t.TempDir(), "canary-config-path.yaml")

	canaries = []string{
		"CANARY_CLI_OPENAI_KEY",
		"CANARY_CLI_CUSTOM_KEY",
		"canary-custom-llm.internal",
		"canary_custom_hdr_val",
		"CANARY_CLI_TG_BOT_TOKEN",
		"98765432101",
		"-1009876543202",
		"CANARY_CLI_EMBED_KEY",
		"canary-embed-host.internal",
		"CANARY_CLI_RERANK_KEY",
		"canary-rerank-host.internal",
		"canary_mcp_secret_flag",
		"CANARY_MCP_SECRET_ENV",
		"canary-workspace-secret",
		"canary-config-path.yaml",
		dataRoot,
	}

	content := strings.Join([]string{
		"version: 1",
		"storage:",
		"  path: " + dataRoot,
		"tools:",
		"  workspace: " + workspaceDir,
		"models:",
		"  definitions:",
		"    primary:",
		"      provider: openai",
		"      model: gpt-5",
		"      api_key_ref: env://CANARY_CLI_OPENAI_KEY",
		"      capabilities:",
		"        streaming: true",
		"        tools: true",
		"        context_tokens: 128000",
		"        tokenizer: o200k_base",
		"    auxiliary:",
		"      model: aux-custom",
		"      api_key_ref: env://CANARY_CLI_CUSTOM_KEY",
		"      custom:",
		"        protocol: openai_chat_compat",
		"        base_url: https://canary-custom-llm.internal/v1",
		"        auth_scheme: bearer",
		"        headers:",
		"          X-Custom-Auth: canary_custom_hdr_val",
		"        session_behavior: none",
		"      capabilities:",
		"        streaming: true",
		"        context_tokens: 64000",
		"        tokenizer: cl100k_base",
		"channels:",
		"  telegram:",
		"    enabled: true",
		"    accounts:",
		"      - name: main",
		"        bot_token_ref: env://CANARY_CLI_TG_BOT_TOKEN",
		"        allowed_user_ids:",
		"          - \"98765432101\"",
		"        allowed_chat_ids:",
		"          - \"-1009876543202\"",
		"knowledge:",
		"  context_mode: on_demand",
		"  embedding:",
		"    base_url: https://canary-embed-host.internal/v1",
		"    model: text-embedding-3-small",
		"    dimensions: 1536",
		"    credential_ref: env://CANARY_CLI_EMBED_KEY",
		"  rerank:",
		"    base_url: https://canary-rerank-host.internal/v1",
		"    model: rerank-v3",
		"    credential_ref: env://CANARY_CLI_RERANK_KEY",
		"    collections:",
		"      - docs",
		"mcp:",
		"  servers:",
		"    - name: local_tools",
		"      transport: stdio",
		"      command: /bin/echo",
		"      args:",
		"        - canary_mcp_secret_flag",
		"      environment:",
		"        API_SECRET: CANARY_MCP_SECRET_ENV",
		"",
	}, "\n")

	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return cfgPath, canaries
}

func assertNoCanaries(t *testing.T, label, output string, canaries []string) {
	t.Helper()
	lower := strings.ToLower(output)
	for _, canary := range canaries {
		if strings.Contains(output, canary) || strings.Contains(lower, strings.ToLower(canary)) {
			t.Fatalf("%s leaked canary %q:\n%s", label, canary, output)
		}
	}
}

func TestConfigInspectOfflineCLIAndZeroLeak(t *testing.T) {
	dataRoot := t.TempDir()
	cfgPath, canaries := writeCanaryInspectConfig(t, dataRoot)

	firstJSON, err := execute(t, "config", "inspect", "--config", cfgPath, "--json")
	if err != nil {
		t.Fatalf("config inspect --json: %v", err)
	}
	assertNoCanaries(t, "cli all --json", firstJSON, canaries)

	var snap appconfig.InspectSnapshot
	if err := json.Unmarshal([]byte(firstJSON), &snap); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, firstJSON)
	}
	if snap.Memory == nil || snap.Profile == nil || snap.Compaction == nil || snap.Models == nil ||
		snap.Modules == nil || snap.Channels == nil || snap.Plugins == nil || snap.Sandbox == nil ||
		snap.Embeddings == nil || snap.Usage == nil {
		t.Fatalf("expected all 10 sections populated, got: %s", firstJSON)
	}
	if snap.Embeddings.KnowledgeEmbeddingModel != "text-embedding-3-small" || !snap.Embeddings.KnowledgeEmbeddingConfigured || !snap.Embeddings.KnowledgeRerankConfigured {
		t.Errorf("unexpected embeddings: %+v", snap.Embeddings)
	}
	if snap.Channels.Telegram.AccountsCount != 1 || !snap.Channels.Telegram.Enabled {
		t.Errorf("unexpected telegram channel: %+v", snap.Channels.Telegram)
	}

	secondJSON, err := execute(t, "config", "inspect", "--config", cfgPath, "--json")
	if err != nil {
		t.Fatalf("config inspect --json repeat: %v", err)
	}
	if firstJSON != secondJSON {
		t.Fatalf("non-deterministic CLI JSON output:\nfirst:\n%s\nsecond:\n%s", firstJSON, secondJSON)
	}

	textOut, err := execute(t, "config", "inspect", "--config", cfgPath)
	if err != nil {
		t.Fatalf("config inspect text: %v", err)
	}
	assertNoCanaries(t, "cli all text", textOut, canaries)
	if !strings.Contains(textOut, "models:") || !strings.Contains(textOut, "sandbox:") {
		t.Errorf("unexpected text output:\n%s", textOut)
	}

	for _, section := range appconfig.InspectSections() {
		if section == appconfig.InspectSectionAll {
			continue
		}
		secJSON, err := execute(t, "config", "inspect", "--config", cfgPath, "--section", section, "--json")
		if err != nil {
			t.Fatalf("config inspect --section %s --json: %v", section, err)
		}
		assertNoCanaries(t, "cli section "+section+" --json", secJSON, canaries)

		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(secJSON), &obj); err != nil {
			t.Fatalf("unmarshal section %s: %v", section, err)
		}
		if len(obj) != 1 || obj[section] == nil {
			t.Errorf("section %s JSON has unexpected keys: %s", section, secJSON)
		}

		secText, err := execute(t, "config", "inspect", "--config", cfgPath, "--section", section)
		if err != nil {
			t.Fatalf("config inspect --section %s text: %v", section, err)
		}
		assertNoCanaries(t, "cli section "+section+" text", secText, canaries)
	}

	if _, err := os.Stat(filepath.Join(dataRoot, liveDatabaseFilename)); !os.IsNotExist(err) {
		t.Fatalf("config inspect must not create live database (stat err = %v)", err)
	}
}

func TestConfigInspectRejectsInvalidSection(t *testing.T) {
	dataRoot := t.TempDir()
	cfgPath := writeStorageConfig(t, dataRoot)

	_, err := execute(t, "config", "inspect", "--config", cfgPath, "--section", "secrets", "--json")
	if err == nil {
		t.Fatal("expected error for invalid section, got nil")
	}
	if !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("err = %v, want %s", err, operation.ErrorCodeInputInvalid)
	}
	if code := ExitCode(nil, nil, err); code != 2 {
		t.Fatalf("ExitCode = %d, want 2", code)
	}
}

func TestConfigInspectAgentAndChatSurfaces(t *testing.T) {
	t.Parallel()
	dataRoot := t.TempDir()
	cfgPath, canaries := writeCanaryInspectConfig(t, dataRoot)

	loaded, err := appconfig.Load(cfgPath)
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}

	catalog := configCatalog()
	var desc *operation.Descriptor
	for i := range catalog.Descriptors {
		if catalog.Descriptors[i].ID == "config.inspect" {
			desc = &catalog.Descriptors[i]
			break
		}
	}
	if desc == nil {
		t.Fatal("config.inspect descriptor not found")
	}
	if desc.Exposure != operation.ExposureAgent || desc.Risk != operation.RiskRead || desc.Commit != operation.CommitNone || desc.UntrustedOutput {
		t.Fatalf("unexpected descriptor metadata: %+v", desc)
	}

	invoker, err := operation.NewOfflineInvoker(
		[]operation.Catalog{catalog},
		configBindings(loaded.Config, loaded.Path, loaded.CapabilityReport),
	)
	if err != nil {
		t.Fatalf("NewOfflineInvoker: %v", err)
	}

	agentRes, err := invoker.Invoke(t.Context(), "config.inspect", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceAgent},
		Input:  json.RawMessage(`{"section":"models"}`),
	})
	if err != nil {
		t.Fatalf("agent invoke: %v", err)
	}
	assertNoCanaries(t, "agent tool response", string(agentRes.Data), canaries)
	if !bytes.Contains(agentRes.Data, []byte(`"prompt_caching"`)) {
		t.Errorf("agent response missing prompt_caching: %s", agentRes.Data)
	}

	chatRes, err := invoker.Invoke(t.Context(), "config.inspect", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat},
		Input:  json.RawMessage(`{"section":"all"}`),
	})
	if err != nil {
		t.Fatalf("chat invoke: %v", err)
	}
	assertNoCanaries(t, "chat response", string(chatRes.Data), canaries)
	if !bytes.Contains(chatRes.Data, []byte(`"embeddings"`)) {
		t.Errorf("chat response missing embeddings: %s", chatRes.Data)
	}
}
