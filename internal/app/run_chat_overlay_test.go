package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func TestRunChatAppliesStoredSettingsAndVaultWithoutYAML(t *testing.T) {
	ctx := t.Context()
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "aura.db")

	var gotPath string
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-1\",\"model\":\"gpt-4.1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hello from stored settings\"},\"finish_reason\":null}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-1\",\"model\":\"gpt-4.1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":4,\"total_tokens\":9}}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{BusyTimeout: 5 * time.Second, MaxOpenConnections: 1})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	if err := sqlite.Migrate(ctx, db, Migrations()); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}

	identity, err := appdevice.LoadOrCreateIdentity(dataDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	kek, err := secret.ResolveMasterKEKWithDefault(secret.Ref{}, identity.DeriveSecretVaultKEK)
	if err != nil {
		t.Fatalf("ResolveMasterKEKWithDefault: %v", err)
	}
	secretStore, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{KEK: kek})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}
	if _, err := secretStore.Put(ctx, "openai_api_key", "sk-stored-chat-key", "global", "owner"); err != nil {
		t.Fatalf("secretStore.Put: %v", err)
	}

	overlay := map[string]any{
		"models": map[string]any{
			"definitions": map[string]any{
				"openai_gpt_4_1": map[string]any{
					"protocol":    "openai_chat_compat",
					"model":       "gpt-4.1",
					"base_url":    srv.URL + "/v1",
					"api_key_ref": "vault://openai_api_key",
					"capabilities": map[string]any{
						"context_tokens":                   128000,
						"tokenizer":                        "o200k_base",
						"egress_zone":                      "local",
						"micros_per_million_input_tokens":  2000000,
						"micros_per_million_output_tokens": 8000000,
					},
				},
			},
		},
		"model_routes": map[string]any{
			"default":   map[string]any{"candidates": []any{"openai_gpt_4_1"}},
			"primary":   map[string]any{"candidates": []any{"openai_gpt_4_1"}},
			"auxiliary": map[string]any{"candidates": []any{"openai_gpt_4_1"}},
		},
	}
	snapshotBytes, err := json.Marshal(overlay)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	cfgStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	if _, _, err := cfgStore.CommitRevision(ctx, &configcontrol.CommitRequest{
		BaseRevision:     0,
		PatchJSON:        string(snapshotBytes),
		SnapshotJSON:     string(snapshotBytes),
		TierApplied:      2,
		Reason:           "setup",
		ActorPrincipalID: "owner",
		ActorDeviceID:    "owner",
	}); err != nil {
		t.Fatalf("CommitRevision: %v", err)
	}
	_ = db.Close()

	t.Setenv("AURA_STORAGE_PATH", dataDir)
	loaded, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	cleanup, err := applyStartupConfigOverlay(ctx, &loaded, false)
	if err != nil {
		t.Fatalf("applyStartupConfigOverlay: %v", err)
	}
	defer cleanup()

	var out bytes.Buffer
	built, err := Build(ctx, &Options{
		Surface:   SurfaceChat,
		Config:    &loaded,
		LogLevel:  "error",
		LogFormat: "text",
		LogOutput: io.Discard,
		Chat: ChatOptions{
			In:      strings.NewReader("hi\n/quit\n"),
			Out:     &out,
			Diag:    io.Discard,
			Plain:   true,
			NoColor: true,
		},
	})
	if err != nil {
		t.Fatalf("Build(SurfaceChat): %v", err)
	}
	if _, err := built.models.LLM(ctx, "openai_gpt_4_1"); err != nil {
		t.Fatalf("models.LLM(slugged defID): %v", err)
	}
	if err := runAndClose(ctx, built); err != nil {
		t.Fatalf("runAndClose: %v", err)
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("provider path = %q, want /v1/chat/completions", gotPath)
	}
	if gotAuth != "Bearer sk-stored-chat-key" {
		t.Fatalf("Authorization = %q, want Bearer sk-stored-chat-key", gotAuth)
	}
}
