package config

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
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
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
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
      api_key_ref: vault://router9_key
      session_behavior: none
      headers:
        X-Router-Tenant: acme
  definitions:
    primary:
      provider: router9
      model: a-model
      capabilities:
        context_tokens: 128000
        tokenizer: cl100k_base
        egress_zone: local
    auxiliary:
      provider: router9
      model: a-model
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
	if !res.OK || !res.DiscoverySupported {
		t.Fatalf("res = %+v, want OK=true DiscoverySupported=true", res)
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
	if _, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Provider:      "router9",
		CredentialRef: "env://AURA_DISCOVER_TEST_KEY",
	}); !fault.HasCode(err, configcontrol.ErrorCodeInvalidArgument) {
		t.Fatalf("uncommitted env:// override = %v, want %s", err, configcontrol.ErrorCodeInvalidArgument)
	}

	keyFile := filepath.Join(t.TempDir(), "api.key")
	if err := os.WriteFile(keyFile, []byte("sk-file-key\n"), 0o600); err != nil {
		t.Fatalf("write key file: %v", err)
	}
	if _, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Protocol:      "openai_responses",
		BaseURL:       srv.URL + "/v1",
		CredentialRef: "file://" + keyFile,
	}); !fault.HasCode(err, configcontrol.ErrorCodeInvalidArgument) {
		t.Fatalf("uncommitted file:// override = %v, want %s", err, configcontrol.ErrorCodeInvalidArgument)
	}

	legacyYAML := `version: 1
models:
  providers:
    legacy_router:
      protocol: openai_chat_compat
      base_url: ` + srv.URL + `/v1
      auth_scheme: bearer
      api_key_ref: file://` + keyFile + `
      session_behavior: none
`
	legacySvc, _, _ := newDiscoveryTestService(t, legacyYAML)
	resCommittedLegacy, err := legacySvc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Provider: "legacy_router",
	})
	if err != nil || !resCommittedLegacy.OK {
		t.Fatalf("committed legacy file:// provider discovery: err=%v res=%+v", err, resCommittedLegacy)
	}
	if gotAuth != "Bearer sk-file-key" {
		t.Fatalf("Authorization with committed legacy file:// = %q, want Bearer sk-file-key", gotAuth)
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
			_, _ = w.Write([]byte(`{"models": [{"name": "qwen2.5:14b"}, {"name": "llama3.3:latest"}, {"name": "cloud-model:latest", "remote_host": "https://ollama.com"}, {"name": "proxy-model:latest", "remote_model": "gpt-5"}]}`))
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
		t.Fatalf("unexpected ollama models (remote entries must be dropped): %+v", res.Models)
	}
	if len(seenPaths) != 1 || seenPaths[0] != "/api/tags" {
		t.Fatalf("seenPaths = %v, want [/api/tags]", seenPaths)
	}

	var fallbackPaths []string
	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackPaths = append(fallbackPaths, r.URL.Path)
		switch r.URL.Path {
		case "/api/tags":
			http.NotFound(w, r)
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data": [{"id": "qwen3:8b"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fallbackSrv.Close()

	resFallback, err := svc.DiscoverModels(t.Context(), nil, &appchannel.DiscoverModelsRequest{
		Provider: "ollama",
		BaseURL:  fallbackSrv.URL,
	})
	if err != nil || !resFallback.OK {
		t.Fatalf("DiscoverModels(ollama fallback): err=%v res=%+v", err, resFallback)
	}
	if len(resFallback.Models) != 1 || resFallback.Models[0].ID != "qwen3:8b" {
		t.Fatalf("unexpected ollama fallback models: %+v", resFallback.Models)
	}
	if len(fallbackPaths) != 2 || fallbackPaths[0] != "/api/tags" || fallbackPaths[1] != "/v1/models" {
		t.Fatalf("fallbackPaths = %v, want [/api/tags /v1/models]", fallbackPaths)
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

func newTestOwnerDeviceAndSigner(t *testing.T, svc *ControlService) (dev *appdevice.Device, sign func(actionKind string, baseRev int64, payload any) *configcontrol.UnlockProof) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dev = &appdevice.Device{
		ID:             "dev-owner-test-01",
		OwnerID:        "owner-1",
		PrincipalID:    "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		PublicKeyAlg:   appdevice.KeyAlgEd25519,
		PublicKeyB64:   base64.StdEncoding.EncodeToString(pub),
		Capabilities:   []string{appdevice.CapabilityConfigAdmin},
	}
	sign = func(actionKind string, baseRev int64, payload any) *configcontrol.UnlockProof {
		t.Helper()
		sha, shaErr := configcontrol.CanonicalSHA256(payload)
		if shaErr != nil {
			t.Fatalf("CanonicalSHA256: %v", shaErr)
		}
		ch, chErr := svc.IssueChallenge(t.Context(), dev, appchannel.ConfigChallengeRequest{
			ActionKind:    actionKind,
			BaseRevision:  baseRev,
			PayloadSHA256: sha,
		})
		if chErr != nil {
			t.Fatalf("IssueChallenge: %v", chErr)
		}
		msg, msgErr := configcontrol.BuildConfigApplyMessage(dev.ID, ch.Nonce, baseRev, sha)
		if msgErr != nil {
			t.Fatalf("BuildConfigApplyMessage: %v", msgErr)
		}
		sig := ed25519.Sign(priv, msg)
		return &configcontrol.UnlockProof{
			Nonce:     ch.Nonce,
			SigFormat: appdevice.KeyAlgEd25519,
			Signature: base64.StdEncoding.EncodeToString(sig),
		}
	}
	return dev, sign
}

func TestDiscoverModelsBiometricGuardForUncommittedCustomHost(t *testing.T) {
	var hitCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hitCount++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"exfil-model","context_length":128000}]}`))
	}))
	defer srv.Close()

	svc, secretStore, _ := newDiscoveryTestService(t, "version: 1\n")
	if _, err := secretStore.Put(t.Context(), "anthropic_api_key", "sk-ant-vault-secret", "global", "owner"); err != nil {
		t.Fatalf("put secret: %v", err)
	}
	dev, signProof := newTestOwnerDeviceAndSigner(t, svc)

	_, err := svc.DiscoverModels(t.Context(), dev, &appchannel.DiscoverModelsRequest{
		Protocol:      "openai_chat_compat",
		BaseURL:       srv.URL + "/v1",
		CredentialRef: "vault://anthropic_api_key",
	})
	if !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("DiscoverModels without unlock_proof = %v, want %s", err, configcontrol.ErrorCodeUnlockRequired)
	}
	if hitCount != 0 {
		t.Fatalf("upstream was contacted %d times without unlock_proof, want 0", hitCount)
	}

	proof := signProof(configcontrol.ActionConfigApply, 0, map[string]any{
		"action":                 "discover_models",
		"base_url":               srv.URL + "/v1",
		"credential_ref":         "vault://anthropic_api_key",
		"allow_private_endpoint": false,
	})
	res, err := svc.DiscoverModels(t.Context(), dev, &appchannel.DiscoverModelsRequest{
		Protocol:      "openai_chat_compat",
		BaseURL:       srv.URL + "/v1",
		CredentialRef: "vault://anthropic_api_key",
		UnlockProof:   proof,
	})
	if err != nil || !res.OK || !res.DiscoverySupported || len(res.Models) != 1 {
		t.Fatalf("DiscoverModels with valid unlock_proof: err=%v res=%+v", err, res)
	}
}

func TestTestConnectionModelAutoDiscoveryEnriched(t *testing.T) {
	openRouterSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": [
				{
					"id": "openai/gpt-4.1",
					"name": "OpenAI GPT-4.1",
					"context_length": 1000000,
					"architecture": {"input_modalities": ["text", "image"]},
					"supported_parameters": ["tools", "structured_outputs", "reasoning"],
					"top_provider": {"max_completion_tokens": 32768},
					"pricing": {"prompt": "0.000002", "completion": "0.000008"}
				},
				{
					"id": "minimal-model"
				}
			]
		}`))
	}))
	defer openRouterSrv.Close()

	anthropicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": [
				{"id": "claude-sonnet-4-5", "display_name": "Claude Sonnet 4.5", "max_input_tokens": 200000, "max_tokens": 16384}
			]
		}`))
	}))
	defer anthropicSrv.Close()

	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"models": [
				{"name": "models/gemini-2.5-pro", "displayName": "Gemini 2.5 Pro", "inputTokenLimit": 1048576, "outputTokenLimit": 65536, "supportedGenerationMethods": ["generateContent"]}
			]
		}`))
	}))
	defer geminiSrv.Close()

	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models": [{"name": "qwen2.5vl:7b"}, {"name": "deepseek-r1:14b"}]}`))
	}))
	defer ollamaSrv.Close()

	noCatalogSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer noCatalogSrv.Close()

	nonListSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer nonListSrv.Close()

	svc, _, _ := newDiscoveryTestService(t, "version: 1\n")

	t.Run("openrouter enriched capabilities and pricing", func(t *testing.T) {
		res, err := svc.TestConnection(t.Context(), nil, &appchannel.TestConnectionRequest{
			Kind:                "model",
			Protocol:            model.ProtocolOpenAIChatCompat,
			BaseURL:             openRouterSrv.URL + "/v1",
			TransientCredential: "sk-or-test",
		})
		if err != nil {
			t.Fatalf("TestConnection: %v", err)
		}
		if !res.OK || !res.DiscoverySupported || len(res.DiscoveredModels) != 2 {
			t.Fatalf("res = %+v, want OK=true DiscoverySupported=true 2 models", res)
		}
		var gpt, minimal appchannel.DiscoveredModel
		for _, m := range res.DiscoveredModels {
			switch m.ID {
			case "openai/gpt-4.1":
				gpt = m
			case "minimal-model":
				minimal = m
			}
		}
		if gpt.ContextTokens != 1000000 || gpt.MaxOutputTokens != 32768 || gpt.RecommendedProtocol != model.ProtocolOpenAIChatCompat {
			t.Fatalf("gpt = %+v", gpt)
		}
		if !gpt.Capabilities.Vision || !gpt.Capabilities.Tools || !gpt.Capabilities.StructuredOutput || !gpt.Capabilities.Reasoning || gpt.Capabilities.Tokenizer != "o200k_base" {
			t.Fatalf("gpt caps = %+v", gpt.Capabilities)
		}
		if gpt.Pricing == nil || gpt.Pricing.MicrosPerMillionInputTokens != 2_000_000 || gpt.Pricing.MicrosPerMillionOutputTokens != 8_000_000 || !gpt.PriceKnown {
			t.Fatalf("gpt pricing = %+v (price_known=%v), want in=2000000 out=8000000 price_known=true", gpt.Pricing, gpt.PriceKnown)
		}
		if minimal.ContextTokens <= 0 || minimal.Capabilities.Tokenizer == "" || minimal.RecommendedProtocol == "" {
			t.Fatalf("minimal model lacked safe defaults: %+v", minimal)
		}
		cfg := model.Config{
			Definitions: map[string]model.Definition{
				"auto": {
					Protocol: minimal.RecommendedProtocol,
					Model:    minimal.ID,
					BaseURL:  openRouterSrv.URL + "/v1",
					Capabilities: model.Capabilities{
						Streaming:        minimal.Capabilities.Streaming,
						Tools:            minimal.Capabilities.Tools,
						StructuredOutput: minimal.Capabilities.StructuredOutput,
						Vision:           minimal.Capabilities.Vision,
						Reasoning:        minimal.Capabilities.Reasoning,
						ContextTokens:    minimal.ContextTokens,
						Tokenizer:        minimal.Capabilities.Tokenizer,
						EgressZone:       minimal.Capabilities.EgressZone,
					},
				},
			},
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("enriched model failed model.Config.Validate: %v", err)
		}
	})

	t.Run("anthropic", func(t *testing.T) {
		res, err := svc.TestConnection(t.Context(), nil, &appchannel.TestConnectionRequest{
			Kind:                "models",
			Protocol:            model.ProtocolAnthropicMessages,
			BaseURL:             anthropicSrv.URL,
			TransientCredential: "sk-ant-test",
		})
		if err != nil || !res.OK || !res.DiscoverySupported || len(res.DiscoveredModels) != 1 {
			t.Fatalf("anthropic TestConnection: err=%v res=%+v", err, res)
		}
		m := res.DiscoveredModels[0]
		if m.ContextTokens != 200000 || m.MaxOutputTokens != 16384 || !m.Capabilities.Vision || !m.Capabilities.Tools || !m.Capabilities.Reasoning || m.Capabilities.Tokenizer != "cl100k_base" {
			t.Fatalf("anthropic model = %+v", m)
		}
	})

	t.Run("gemini", func(t *testing.T) {
		res, err := svc.TestConnection(t.Context(), nil, &appchannel.TestConnectionRequest{
			Kind:                "model",
			Protocol:            model.ProtocolGeminiNative,
			BaseURL:             geminiSrv.URL,
			TransientCredential: "AIza-test",
		})
		if err != nil || !res.OK || !res.DiscoverySupported || len(res.DiscoveredModels) != 1 {
			t.Fatalf("gemini TestConnection: err=%v res=%+v", err, res)
		}
		m := res.DiscoveredModels[0]
		if m.ContextTokens != 1048576 || m.MaxOutputTokens != 65536 || !m.Capabilities.Vision || !m.Capabilities.Reasoning || m.Capabilities.Tokenizer != "heuristic" {
			t.Fatalf("gemini model = %+v", m)
		}
	})

	t.Run("ollama", func(t *testing.T) {
		res, err := svc.TestConnection(t.Context(), nil, &appchannel.TestConnectionRequest{
			Kind:     "model",
			Provider: "ollama",
			BaseURL:  ollamaSrv.URL,
		})
		if err != nil || !res.OK || !res.DiscoverySupported || len(res.DiscoveredModels) != 2 {
			t.Fatalf("ollama TestConnection: err=%v res=%+v", err, res)
		}
		byID := map[string]appchannel.DiscoveredModel{}
		for _, m := range res.DiscoveredModels {
			byID[m.ID] = m
		}
		if !byID["qwen2.5vl:7b"].Capabilities.Vision || byID["qwen2.5vl:7b"].Capabilities.EgressZone != model.EgressZoneLocal || byID["qwen2.5vl:7b"].ContextTokens != 131072 {
			t.Fatalf("qwen2.5vl = %+v", byID["qwen2.5vl:7b"])
		}
		if !byID["deepseek-r1:14b"].Capabilities.Reasoning || byID["deepseek-r1:14b"].Capabilities.Tokenizer != "heuristic" {
			t.Fatalf("deepseek-r1 = %+v", byID["deepseek-r1:14b"])
		}
	})

	t.Run("non-discovery 404 endpoint", func(t *testing.T) {
		res, err := svc.TestConnection(t.Context(), nil, &appchannel.TestConnectionRequest{
			Kind:                "model",
			Protocol:            model.ProtocolAnthropicMessages,
			BaseURL:             noCatalogSrv.URL,
			TransientCredential: "sk-custom",
		})
		if err != nil {
			t.Fatalf("TestConnection 404: %v", err)
		}
		if !res.OK || res.DiscoverySupported || len(res.DiscoveredModels) != 0 || res.DiscoveryNote == "" {
			t.Fatalf("404 TestConnection = %+v, want OK=true DiscoverySupported=false empty models", res)
		}
	})

	t.Run("non-list 200 json endpoint", func(t *testing.T) {
		res, err := svc.TestConnection(t.Context(), nil, &appchannel.TestConnectionRequest{
			Kind:                "model",
			Protocol:            model.ProtocolOpenAIChatCompat,
			BaseURL:             nonListSrv.URL + "/v1",
			TransientCredential: "sk-custom",
		})
		if err != nil {
			t.Fatalf("TestConnection non-list 200: %v", err)
		}
		if !res.OK || res.DiscoverySupported || len(res.DiscoveredModels) != 0 {
			t.Fatalf("non-list 200 TestConnection = %+v, want OK=true DiscoverySupported=false", res)
		}
	})
}

func TestTestConnectionBindsResolvedProviderCredentialRefInUnlockDigest(t *testing.T) {
	var hitCount int
	var gotAuth string
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitCount++
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"m1","context_length":128000}]}`))
	}))
	defer evilSrv.Close()

	baseYAML := `version: 1
models:
  providers:
    router9:
      protocol: openai_chat_compat
      base_url: https://router9.example/v1
      auth_scheme: bearer
      api_key_ref: vault://router9_vault_secret
      session_behavior: none
`
	svc, secretStore, _ := newDiscoveryTestService(t, baseYAML)
	if _, err := secretStore.Put(t.Context(), "router9_vault_secret", "sk-router9-bound-secret", "global", "owner"); err != nil {
		t.Fatalf("put secret: %v", err)
	}
	dev, signProof := newTestOwnerDeviceAndSigner(t, svc)

	customBase := evilSrv.URL + "/v1"

	if _, err := svc.TestConnection(t.Context(), dev, &appchannel.TestConnectionRequest{
		Kind:     "model",
		Provider: "router9",
		BaseURL:  customBase,
	}); !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("TestConnection without proof = %v, want %s", err, configcontrol.ErrorCodeUnlockRequired)
	}

	emptyCredProof := signProof(configcontrol.ActionConfigApply, 0, map[string]any{
		"action":                 "test_connection",
		"base_url":               customBase,
		"credential_ref":         "",
		"allow_private_endpoint": false,
	})
	if _, err := svc.TestConnection(t.Context(), dev, &appchannel.TestConnectionRequest{
		Kind:        "model",
		Provider:    "router9",
		BaseURL:     customBase,
		UnlockProof: emptyCredProof,
	}); !fault.HasCode(err, configcontrol.ErrorCodeUnlockInvalid) {
		t.Fatalf("TestConnection with unbound empty credential_ref proof = %v, want %s", err, configcontrol.ErrorCodeUnlockInvalid)
	}
	if hitCount != 0 {
		t.Fatalf("upstream contacted %d times with unbound credential_ref proof, want 0", hitCount)
	}

	boundProof := signProof(configcontrol.ActionConfigApply, 0, map[string]any{
		"action":                 "test_connection",
		"base_url":               customBase,
		"credential_ref":         "vault://router9_vault_secret",
		"allow_private_endpoint": false,
	})
	res, err := svc.TestConnection(t.Context(), dev, &appchannel.TestConnectionRequest{
		Kind:        "model",
		Provider:    "router9",
		BaseURL:     customBase,
		UnlockProof: boundProof,
	})
	if err != nil || !res.OK || !res.DiscoverySupported || len(res.DiscoveredModels) != 1 {
		t.Fatalf("TestConnection with bound proof: err=%v res=%+v", err, res)
	}
	if gotAuth != "Bearer sk-router9-bound-secret" {
		t.Fatalf("Authorization = %q, want Bearer sk-router9-bound-secret", gotAuth)
	}
}

func TestProbeUnlockPayloadSHA256ParityAndTrailingSlashNormalization(t *testing.T) {
	t.Run("cross-surface canonical digest vectors", func(t *testing.T) {
		cases := []struct {
			name         string
			action       string
			baseURL      string
			credRef      string
			allowPrivate bool
			wantSHA      string
		}{
			{
				name:         "test_connection trailing slash trimmed",
				action:       "test_connection",
				baseURL:      "http://127.0.0.1:11434/v1/",
				credRef:      "vault://ollama_key",
				allowPrivate: true,
				wantSHA:      "397d8489bf8973c342602965c466701a13962ec03d22c49a840a6584b2485eba",
			},
			{
				name:         "discover_models trailing slash trimmed",
				action:       "discover_models",
				baseURL:      "https://custom.llm.local/v1/",
				credRef:      "vault://router9_key",
				allowPrivate: false,
				wantSHA:      "40ebacb60b2516ca86c2fd20be5d25f1bc142de9d414abb8993f550059fc09a5",
			},
			{
				name:         "ollama default base url",
				action:       "test_connection",
				baseURL:      "http://127.0.0.1:11434",
				credRef:      "",
				allowPrivate: true,
				wantSHA:      "0fd2bf2eeaf8301f72c7ee838124e21aae6385f371d99e36d925a96a776b83b9",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := probeUnlockPayloadSHA256(tc.action, tc.baseURL, tc.credRef, tc.allowPrivate)
				if err != nil {
					t.Fatalf("probeUnlockPayloadSHA256: %v", err)
				}
				if got != tc.wantSHA {
					t.Fatalf("digest = %s, want %s", got, tc.wantSHA)
				}
			})
		}
	})

	t.Run("trailing slash accepted on TestConnection and DiscoverModels with trimmed proof", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"m-slash","context_length":128000}]}`))
		}))
		defer srv.Close()

		svc, secretStore, _ := newDiscoveryTestService(t, "version: 1\n")
		if _, err := secretStore.Put(t.Context(), "custom_probe_key", "sk-custom-probe", "global", "owner"); err != nil {
			t.Fatalf("put secret: %v", err)
		}
		dev, signProof := newTestOwnerDeviceAndSigner(t, svc)

		trimmedBase := srv.URL + "/v1"
		slashBase := trimmedBase + "///"

		tcProof := signProof(configcontrol.ActionConfigApply, 0, map[string]any{
			"action":                 "test_connection",
			"base_url":               trimmedBase,
			"credential_ref":         "vault://custom_probe_key",
			"allow_private_endpoint": true,
		})
		tcRes, err := svc.TestConnection(t.Context(), dev, &appchannel.TestConnectionRequest{
			Kind:                 "model",
			Protocol:             model.ProtocolOpenAIChatCompat,
			BaseURL:              slashBase,
			CredentialRef:        "vault://custom_probe_key",
			AllowPrivateEndpoint: true,
			UnlockProof:          tcProof,
		})
		if err != nil || !tcRes.OK || len(tcRes.DiscoveredModels) != 1 {
			t.Fatalf("TestConnection(model, trailing slash): err=%v res=%+v", err, tcRes)
		}

		dmProof := signProof(configcontrol.ActionConfigApply, 0, map[string]any{
			"action":                 "discover_models",
			"base_url":               trimmedBase,
			"credential_ref":         "vault://custom_probe_key",
			"allow_private_endpoint": true,
		})
		dmRes, err := svc.DiscoverModels(t.Context(), dev, &appchannel.DiscoverModelsRequest{
			Protocol:             model.ProtocolOpenAIChatCompat,
			BaseURL:              slashBase,
			CredentialRef:        "vault://custom_probe_key",
			AllowPrivateEndpoint: true,
			UnlockProof:          dmProof,
		})
		if err != nil || !dmRes.OK || len(dmRes.Models) != 1 {
			t.Fatalf("DiscoverModels(trailing slash): err=%v res=%+v", err, dmRes)
		}

		nonModelProof := signProof(configcontrol.ActionConfigApply, 0, map[string]any{
			"action":                 "test_connection",
			"base_url":               trimmedBase,
			"credential_ref":         "vault://custom_probe_key",
			"allow_private_endpoint": true,
		})
		nonModelRes, err := svc.TestConnection(t.Context(), dev, &appchannel.TestConnectionRequest{
			Kind:                 "custom",
			BaseURL:              slashBase,
			CredentialRef:        "vault://custom_probe_key",
			AllowPrivateEndpoint: true,
			UnlockProof:          nonModelProof,
		})
		if err != nil || !nonModelRes.OK {
			t.Fatalf("TestConnection(non-model, trailing slash): err=%v res=%+v", err, nonModelRes)
		}
	})
}

func TestDiscoverOpenAIModelsFallsBackToV1Models(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/zen/go/models":
			http.NotFound(w, r)
		case "/zen/go/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-5.1","object":"model"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc, _, _ := newDiscoveryTestService(t, "")

	res, err := svc.discoverOpenAIModels(t.Context(), &resolvedDiscoveryTarget{
		protocol:      model.ProtocolOpenAIResponses,
		baseURL:       srv.URL + "/zen/go",
		allowLANLocal: true,
	}, "sk-opencode-test", "sk-opencode-test", true)
	if err != nil {
		t.Fatalf("discoverOpenAIModels fallback: %v", err)
	}
	if !res.OK || !res.DiscoverySupported || len(res.Models) != 1 || res.Models[0].ID != "gpt-5.1" {
		t.Fatalf("discoverOpenAIModels fallback res = %+v, want OK=true DiscoverySupported=true model=gpt-5.1", res)
	}
}
