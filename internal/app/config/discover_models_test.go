package config

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func newDiscoveryTestService(t *testing.T, baseYAML string) (*ControlService, *configcontrol.SecretStore, *secret.Vault) {
	t.Helper()
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "config.db")
	sqlitetest.Seed(t, dbPath, configcontrol.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	kek, err := identity.DeriveSecretVaultKEK()
	if err != nil {
		t.Fatalf("DeriveSecretVaultKEK: %v", err)
	}
	memVault := secret.New()
	secretStore, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{
		KEK:   kek,
		Vault: memVault,
	})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	svc, err := NewControlService(&ControlServiceOptions{
		BaseYAMLBytes: []byte(baseYAML),
		Store:         store,
		Secrets:       secretStore,
		Vault:         memVault,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}
	return svc, secretStore, memVault
}

func TestDiscoverModelsOpenAICompatAndRouter9Preset(t *testing.T) {
	var gotPath, gotAuth, gotCustomHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotCustomHeader = r.Header.Get("X-Router-Tenant")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": [
				{"id": "z-model", "name": "Z Model", "context_length": 64000, "owned_by": "router9"},
				{"id": "a-model", "name": "A Model", "context_length": 128000, "owned_by": "openai"},
				{"id": "a-model", "name": "", "context_length": 0, "owned_by": ""}
			]
		}`))
	}))
	defer srv.Close()

	baseYAML := `version: 1
models:
  providers:
    router9:
      protocol: openai_chat_compat
      base_url: ` + srv.URL + `/v1/
      auth_scheme: bearer
      session_behavior: none
      headers:
        X-Router-Tenant: acme
  definitions:
    primary:
      provider: router9
      model: a-model
      api_key_ref: vault://router9_key
      capabilities:
        context_tokens: 128000
        tokenizer: cl100k_base
        egress_zone: local
    auxiliary:
      provider: router9
      model: a-model
      api_key_ref: vault://router9_key
      capabilities:
        context_tokens: 128000
        tokenizer: cl100k_base
        egress_zone: local
`
	svc, secretStore, _ := newDiscoveryTestService(t, baseYAML)
	if _, err := secretStore.Put(t.Context(), "router9_key", "sk-router9-secret-value", "global", "owner"); err != nil {
		t.Fatalf("put secret: %v", err)
	}

	res, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Provider: "router9",
	})
	if err != nil {
		t.Fatalf("DiscoverModels(router9): %v", err)
	}
	if !res.OK {
		t.Fatalf("res.OK = false, error=%q", res.Error)
	}
	if gotPath != "/v1/models" {
		t.Fatalf("path = %q, want /v1/models", gotPath)
	}
	if gotAuth != "Bearer sk-router9-secret-value" {
		t.Fatalf("Authorization = %q, want Bearer secret", gotAuth)
	}
	if gotCustomHeader != "acme" {
		t.Fatalf("X-Router-Tenant = %q, want acme", gotCustomHeader)
	}
	if len(res.Models) != 2 {
		t.Fatalf("len(models) = %d, want 2 (deduplicated)", len(res.Models))
	}
	if res.Models[0].ID != "a-model" || res.Models[0].ContextTokens != 128000 || res.Models[0].DisplayName != "A Model" || res.Models[0].OwnedBy != "openai" {
		t.Fatalf("models[0] = %+v", res.Models[0])
	}
	if res.Models[1].ID != "z-model" || res.Models[1].ContextTokens != 64000 {
		t.Fatalf("models[1] = %+v", res.Models[1])
	}

	t.Setenv("AURA_DISCOVER_TEST_KEY", "sk-env-override")
	resOverride, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Provider:      "router9",
		CredentialRef: "env://AURA_DISCOVER_TEST_KEY",
	})
	if err != nil || !resOverride.OK {
		t.Fatalf("DiscoverModels(env override): err=%v res=%+v", err, resOverride)
	}
	if gotAuth != "Bearer sk-env-override" {
		t.Fatalf("Authorization with env:// = %q, want Bearer sk-env-override", gotAuth)
	}

	keyFile := filepath.Join(t.TempDir(), "api.key")
	if err := os.WriteFile(keyFile, []byte("sk-file-key\n"), 0o600); err != nil {
		t.Fatalf("write key file: %v", err)
	}
	resFile, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Protocol:      "openai_responses",
		BaseURL:       srv.URL + "/v1",
		CredentialRef: "file://" + keyFile,
	})
	if err != nil || !resFile.OK {
		t.Fatalf("DiscoverModels(file://): err=%v res=%+v", err, resFile)
	}
	if gotAuth != "Bearer sk-file-key" {
		t.Fatalf("Authorization with file:// = %q, want Bearer sk-file-key", gotAuth)
	}
}

func TestDiscoverModelsAnthropicNoDoubleV1(t *testing.T) {
	var paths []string
	var gotKey, gotVersion string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		gotKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": [
				{"id": "claude-sonnet-4-5", "display_name": "Claude Sonnet 4.5"},
				{"id": "claude-haiku-4-5", "display_name": "Claude Haiku 4.5"}
			]
		}`))
	}))
	defer srv.Close()

	svc, _, _ := newDiscoveryTestService(t, "version: 1\n")

	for _, baseURL := range []string{srv.URL, srv.URL + "/v1", srv.URL + "/v1/", srv.URL + "/v1/models"} {
		res, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
			Protocol:            "anthropic_messages",
			BaseURL:             baseURL,
			TransientCredential: "sk-ant-test",
		})
		if err != nil || !res.OK {
			t.Fatalf("DiscoverModels(anthropic, %q): err=%v res=%+v", baseURL, err, res)
		}
		if len(res.Models) != 2 || res.Models[0].ID != "claude-haiku-4-5" || res.Models[1].ID != "claude-sonnet-4-5" {
			t.Fatalf("unexpected models: %+v", res.Models)
		}
	}
	if gotKey != "sk-ant-test" {
		t.Fatalf("x-api-key = %q, want sk-ant-test", gotKey)
	}
	if gotVersion != "2023-06-01" {
		t.Fatalf("anthropic-version = %q, want 2023-06-01", gotVersion)
	}
	for _, p := range paths {
		if p != "/v1/models" {
			t.Fatalf("anthropic path = %q, want /v1/models (no /v1/v1 doubling)", p)
		}
	}
}

func TestDiscoverModelsGeminiHeaderAuthFilterAndStripPrefix(t *testing.T) {
	var paths []string
	var gotHeaderKey, gotRawQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		gotHeaderKey = r.Header.Get("x-goog-api-key")
		gotRawQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"models": [
				{
					"name": "models/gemini-2.5-pro",
					"displayName": "Gemini 2.5 Pro",
					"inputTokenLimit": 1048576,
					"supportedGenerationMethods": ["generateContent", "countTokens"]
				},
				{
					"name": "models/text-embedding-004",
					"displayName": "Text Embedding 004",
					"inputTokenLimit": 2048,
					"supportedGenerationMethods": ["embedContent"]
				},
				{
					"name": "models/gemini-2.5-flash",
					"displayName": "Gemini 2.5 Flash",
					"inputTokenLimit": 1048576,
					"supportedGenerationMethods": ["generateContent"]
				}
			]
		}`))
	}))
	defer srv.Close()

	svc, _, _ := newDiscoveryTestService(t, "version: 1\n")

	for _, baseURL := range []string{srv.URL, srv.URL + "/v1beta", srv.URL + "/v1beta/", srv.URL + "/v1beta/models"} {
		res, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
			Protocol:            "gemini_native",
			BaseURL:             baseURL,
			TransientCredential: "AIza-test-gemini-key",
		})
		if err != nil || !res.OK {
			t.Fatalf("DiscoverModels(gemini, %q): err=%v res=%+v", baseURL, err, res)
		}
		if len(res.Models) != 2 {
			t.Fatalf("len(models) = %d, want 2 (embedding model filtered out)", len(res.Models))
		}
		if res.Models[0].ID != "gemini-2.5-flash" || res.Models[1].ID != "gemini-2.5-pro" {
			t.Fatalf("unexpected gemini models: %+v", res.Models)
		}
		if res.Models[1].ContextTokens != 1048576 || res.Models[1].DisplayName != "Gemini 2.5 Pro" {
			t.Fatalf("unexpected gemini metadata: %+v", res.Models[1])
		}
	}
	if gotHeaderKey != "AIza-test-gemini-key" {
		t.Fatalf("x-goog-api-key = %q, want AIza-test-gemini-key", gotHeaderKey)
	}
	if gotRawQuery != "" {
		t.Fatalf("raw query = %q, must NEVER pass API key in query string", gotRawQuery)
	}
	for _, p := range paths {
		if p != "/v1beta/models" {
			t.Fatalf("gemini path = %q, want /v1beta/models (no /v1beta/v1beta doubling)", p)
		}
	}
}

func TestDiscoverModelsOllamaV1FallbackToApiTags(t *testing.T) {
	var seenPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		switch r.URL.Path {
		case "/v1/models":
			http.NotFound(w, r)
		case "/api/tags":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models": [{"name": "qwen2.5:14b"}, {"name": "llama3.3:latest"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc, _, _ := newDiscoveryTestService(t, "version: 1\n")

	res, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Provider: "ollama",
		BaseURL:  srv.URL,
	})
	if err != nil || !res.OK {
		t.Fatalf("DiscoverModels(ollama): err=%v res=%+v", err, res)
	}
	if len(res.Models) != 2 || res.Models[0].ID != "llama3.3:latest" || res.Models[1].ID != "qwen2.5:14b" {
		t.Fatalf("unexpected ollama models: %+v", res.Models)
	}
	if len(seenPaths) != 2 || seenPaths[0] != "/v1/models" || seenPaths[1] != "/api/tags" {
		t.Fatalf("seenPaths = %v, want [/v1/models /api/tags]", seenPaths)
	}

	seenPaths = nil
	resOpenAI, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Protocol: "openai_chat_compat",
		BaseURL:  srv.URL + "/v1",
	})
	if err != nil || !resOpenAI.OK {
		t.Fatalf("DiscoverModels(openai loopback fallback): err=%v res=%+v", err, resOpenAI)
	}
	if len(resOpenAI.Models) != 2 || resOpenAI.Models[0].ID != "llama3.3:latest" {
		t.Fatalf("unexpected loopback fallback models: %+v", resOpenAI.Models)
	}
}

func TestDiscoverModelsSecretRedaction(t *testing.T) {
	const rawSecret = "sk-super-secret-canary-998877"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error": {"message": "invalid API key ` + rawSecret + ` provided"}}`))
	}))
	defer srv.Close()

	svc, _, memVault := newDiscoveryTestService(t, "version: 1\n")
	memVault.Set("vault_canary", "sk-vault-canary-112233")

	res, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Protocol:            "openai_chat_compat",
		BaseURL:             srv.URL + "/v1",
		TransientCredential: rawSecret,
	})
	if err != nil {
		t.Fatalf("DiscoverModels returned unexpected err: %v", err)
	}
	if res.OK {
		t.Fatal("expected res.OK = false on 401")
	}
	if res.Status != http.StatusUnauthorized {
		t.Fatalf("res.Status = %d, want 401", res.Status)
	}
	if strings.Contains(res.Error, rawSecret) {
		t.Fatalf("raw secret leaked in error: %q", res.Error)
	}
	if !strings.Contains(res.Error, "[redacted]") {
		t.Fatalf("expected [redacted] in sanitized error, got %q", res.Error)
	}
}

func TestDiscoverModelsSSRFAndMetadataIPRejection(t *testing.T) {
	svc, _, _ := newDiscoveryTestService(t, "version: 1\n")

	blockedURLs := []string{
		"http://169.254.169.254/latest/meta-data",
		"https://169.254.169.254/v1",
		"https://169.254.169.253/v1",
		"https://[fd00:ec2::254]/v1",
		"https://10.0.0.1/v1",
		"http://example.com/v1",
		"https://user:pass@api.openai.com/v1",
	}
	for _, target := range blockedURLs {
		_, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
			Protocol: "openai_chat_compat",
			BaseURL:  target,
		})
		if err == nil {
			t.Fatalf("expected SSRF/egress rejection for %q, got nil", target)
		}
		if !fault.HasCode(err, configcontrol.ErrorCodeInvalidArgument) {
			t.Fatalf("err for %q = %v, want config_invalid_argument", target, err)
		}
	}
}

func TestDiscoverModelsOversizedBodyRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"big","name":"`))
		chunk := strings.Repeat("a", 64*1024)
		for range 34 {
			_, _ = w.Write([]byte(chunk))
		}
		_, _ = w.Write([]byte(`"}]}`))
	}))
	defer srv.Close()

	svc, _, _ := newDiscoveryTestService(t, "version: 1\n")
	res, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Protocol: "openai_chat_compat",
		BaseURL:  srv.URL + "/v1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.OK {
		t.Fatal("expected res.OK = false for oversized >2 MiB body")
	}
	if !strings.Contains(res.Error, "2 MiB") {
		t.Fatalf("unexpected error message: %q", res.Error)
	}
}
