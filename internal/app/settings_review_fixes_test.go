package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/channels/httpchat"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestAppAPIKeyManagerExpiresAtValidationAuthAndProofBinding(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	dbPath := filepath.Join(t.TempDir(), "apikeys.db")
	sqlitetest.Seed(t, dbPath, durablesqlite.Schema(), appdevice.Schema(), configcontrol.Schema(), principal.Schema())
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	configStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{Clock: clock})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	reg, err := auraagent.Build([]auraagent.Persona{
		{ID: auraagent.DefaultID, Name: "Aura", Description: "Default", Instructions: "Assist the owner.", Audience: auraagent.AudienceOwner, ToolsPolicy: auraagent.ToolsPolicyNone},
		{ID: "helper", Name: "Helper", Description: "Helper", Instructions: "Assist with helper tasks.", Audience: auraagent.AudienceOwner, ToolsPolicy: auraagent.ToolsPolicyNone},
	}, nil, nil, nil, "")
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}

	mgr := &appAPIKeyManager{
		db:          db,
		configStore: configStore,
		registry:    reg,
		clock:       clock,
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dev := &appdevice.Device{
		ID:             "devapikey001",
		OwnerID:        principal.OwnerID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		PublicKeyAlg:   appdevice.KeyAlgEd25519,
		PublicKeyB64:   base64.StdEncoding.EncodeToString(pub),
		Capabilities:   []string{appdevice.CapabilityConfigAdmin},
	}

	signCreate := func(spec configcontrol.APIKeyCreateSpec) *configcontrol.UnlockProof {
		t.Helper()
		norm, nErr := configcontrol.NormalizeAPIKeyCreateSpec(&spec, auraagent.DefaultID, now)
		if nErr != nil {
			t.Fatalf("NormalizeAPIKeyCreateSpec: %v", nErr)
		}
		sha, sErr := configcontrol.BuildAPIKeyCreatePayloadSHA256(&norm)
		if sErr != nil {
			t.Fatalf("BuildAPIKeyCreatePayloadSHA256: %v", sErr)
		}
		ch, cErr := configStore.IssueChallenge(ctx, dev.ID, dev.OwnerID, configcontrol.ActionAPIKeyManage, 0, sha)
		if cErr != nil {
			t.Fatalf("IssueChallenge: %v", cErr)
		}
		msg, mErr := configcontrol.BuildConfigApplyMessage(dev.ID, ch.Nonce, 0, sha)
		if mErr != nil {
			t.Fatalf("BuildConfigApplyMessage: %v", mErr)
		}
		return &configcontrol.UnlockProof{
			Nonce:     ch.Nonce,
			SigFormat: appdevice.SigFormatEd25519,
			Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)),
		}
	}

	if _, err := mgr.CreateAPIKey(ctx, dev, &appchannel.APIKeyCreateRequest{
		Name:      "bad-date",
		ExpiresAt: "not-a-timestamp",
	}); !fault.HasCode(err, configcontrol.ErrorCodeInvalidArgument) {
		t.Fatalf("invalid expires_at = %v, want %s", err, configcontrol.ErrorCodeInvalidArgument)
	}

	if _, err := mgr.CreateAPIKey(ctx, dev, &appchannel.APIKeyCreateRequest{
		Name:      "past-date",
		ExpiresAt: now.Add(-time.Minute).Format(time.RFC3339),
	}); !fault.HasCode(err, configcontrol.ErrorCodeInvalidArgument) {
		t.Fatalf("past expires_at = %v, want %s", err, configcontrol.ErrorCodeInvalidArgument)
	}

	futureExp := now.Add(time.Hour).Format(time.RFC3339)
	signedTrusted := signCreate(configcontrol.APIKeyCreateSpec{
		Name:           "ci-bot",
		PrincipalClass: "trusted",
		AgentID:        "helper",
		Scopes:         []string{"chat:read"},
		ExpiresAt:      futureExp,
	})
	if _, err := mgr.CreateAPIKey(ctx, dev, &appchannel.APIKeyCreateRequest{
		Name:           "ci-bot",
		PrincipalClass: "owner",
		AgentID:        "helper",
		Scopes:         []string{"chat:read"},
		ExpiresAt:      futureExp,
		UnlockProof:    signedTrusted,
	}); !fault.HasCode(err, configcontrol.ErrorCodeUnlockInvalid) {
		t.Fatalf("tampered principal_class = %v, want %s", err, configcontrol.ErrorCodeUnlockInvalid)
	}

	signedAgent := signCreate(configcontrol.APIKeyCreateSpec{
		Name:           "ci-bot",
		PrincipalClass: "trusted",
		AgentID:        "helper",
		Scopes:         []string{"chat:read"},
		ExpiresAt:      futureExp,
	})
	if _, err := mgr.CreateAPIKey(ctx, dev, &appchannel.APIKeyCreateRequest{
		Name:           "ci-bot",
		PrincipalClass: "trusted",
		AgentID:        auraagent.DefaultID,
		Scopes:         []string{"chat:read"},
		ExpiresAt:      futureExp,
		UnlockProof:    signedAgent,
	}); !fault.HasCode(err, configcontrol.ErrorCodeUnlockInvalid) {
		t.Fatalf("tampered agent_id = %v, want %s", err, configcontrol.ErrorCodeUnlockInvalid)
	}

	validProof := signCreate(configcontrol.APIKeyCreateSpec{
		Name:           "ci-bot",
		PrincipalClass: "trusted",
		AgentID:        "helper",
		Scopes:         []string{"chat:read"},
		ExpiresAt:      futureExp,
	})
	created, err := mgr.CreateAPIKey(ctx, dev, &appchannel.APIKeyCreateRequest{
		Name:           "ci-bot",
		PrincipalClass: "trusted",
		AgentID:        "helper",
		Scopes:         []string{"chat:read"},
		ExpiresAt:      futureExp,
		UnlockProof:    validProof,
	})
	if err != nil {
		t.Fatalf("CreateAPIKey valid: %v", err)
	}
	if created.Key.ExpiresAt != futureExp || created.Key.Status != "active" {
		t.Fatalf("created key = %+v, want expires_at=%s status=active", created.Key, futureExp)
	}

	noExpProof := signCreate(configcontrol.APIKeyCreateSpec{
		Name:           "permanent-bot",
		PrincipalClass: "trusted",
		AgentID:        auraagent.DefaultID,
	})
	permanent, err := mgr.CreateAPIKey(ctx, dev, &appchannel.APIKeyCreateRequest{
		Name:           "permanent-bot",
		PrincipalClass: "trusted",
		UnlockProof:    noExpProof,
	})
	if err != nil {
		t.Fatalf("CreateAPIKey permanent: %v", err)
	}

	httpHandler, err := httpchat.NewHandler(&httpchat.Options{
		Keys:                &apiKeyDirectory{keys: principal.NewAPIKeyStore(db)},
		MaxBodyBytes:        1024 * 1024,
		RequestsPerMinute:   60,
		MaxConcurrentPerKey: 4,
		Now:                 clock,
		Logger:              slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("httpchat.NewHandler: %v", err)
	}

	callModels := func(token string) int {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/models", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		httpHandler.ServeHTTP(rec, req)
		return rec.Code
	}

	if code := callModels(created.Token); code != http.StatusOK {
		t.Fatalf("future key before expiry HTTP status = %d, want 200", code)
	}
	if code := callModels(permanent.Token); code != http.StatusOK {
		t.Fatalf("non-expiring key HTTP status = %d, want 200", code)
	}

	now = now.Add(time.Hour)
	if code := callModels(created.Token); code != http.StatusUnauthorized {
		t.Fatalf("expired key HTTP status = %d, want 401", code)
	}
	if code := callModels(permanent.Token); code != http.StatusOK {
		t.Fatalf("non-expiring key after time advance HTTP status = %d, want 200", code)
	}

	listed, err := mgr.ListAPIKeys(ctx)
	if err != nil {
		t.Fatalf("ListAPIKeys: %v", err)
	}
	foundExpired := false
	for _, k := range listed {
		if k.ID == created.Key.ID {
			if k.Status != "expired" || k.ExpiresAt != futureExp {
				t.Fatalf("expired listed key = %+v, want status=expired expires_at=%s", k, futureExp)
			}
			foundExpired = true
		}
	}
	if !foundExpired {
		t.Fatalf("created key %s not found in ListAPIKeys", created.Key.ID)
	}
}

func TestStartupAndReadOnlyOverlayDoNotStampLastUsedDay(t *testing.T) {
	ctx := t.Context()

	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "aura.db")
	sqlitetest.Seed(t, dbPath, Schemas()...)

	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}

	identity, err := appdevice.LoadOrCreateIdentity(dataDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	kek, err := identity.DeriveSecretVaultKEK()
	if err != nil {
		t.Fatalf("DeriveSecretVaultKEK: %v", err)
	}
	ss, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{KEK: kek})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}
	if _, err := ss.Put(ctx, "used_key", "sk-used-secret", configcontrol.MeshScopeGlobal, "owner"); err != nil {
		t.Fatalf("Put used_key: %v", err)
	}
	if _, err := ss.Put(ctx, "unused_key", "sk-unused-secret", configcontrol.MeshScopeGlobal, "owner"); err != nil {
		t.Fatalf("Put unused_key: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close seeded db: %v", err)
	}

	cfg := appconfig.Default()
	cfg.Storage.Path = dataDir
	cfgPath := filepath.Join(dataDir, "aura.yaml")
	if err := os.WriteFile(cfgPath, []byte("version: 1\nstorage:\n  path: "+dataDir+"\n"), 0o600); err != nil {
		t.Fatalf("write aura.yaml: %v", err)
	}
	loaded := &appconfig.LoadResult{Config: &cfg, Path: cfgPath}

	cleanupStartup, err := applyStartupConfigOverlay(ctx, loaded, false)
	if err != nil {
		t.Fatalf("applyStartupConfigOverlay: %v", err)
	}
	cleanupStartup()

	cleanupRO := applyReadOnlyConfigOverlay(ctx, loaded)
	cleanupRO()

	db2, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("reopen sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db2.Close() })

	ss2, err := configcontrol.NewSecretStore(db2, configcontrol.SecretStoreOptions{KEK: kek, Vault: secret.New()})
	if err != nil {
		t.Fatalf("NewSecretStore reopen: %v", err)
	}
	metas, err := ss2.List(ctx)
	if err != nil {
		t.Fatalf("List after overlays: %v", err)
	}
	for _, m := range metas {
		if m.LastUsedDay != "" {
			t.Fatalf("secret %q had last_used_day=%q stamped during startup/read-only overlay, want empty", m.Name, m.LastUsedDay)
		}
	}

	if _, err := ss2.Get(ctx, "used_key"); err != nil {
		t.Fatalf("Get used_key: %v", err)
	}
	metas, err = ss2.List(ctx)
	if err != nil {
		t.Fatalf("List after live Get: %v", err)
	}
	byName := map[string]configcontrol.SecretMeta{}
	for _, m := range metas {
		byName[m.Name] = m
	}
	if byName["used_key"].LastUsedDay == "" {
		t.Fatal("used_key should have last_used_day stamped after live Get")
	}
	if byName["unused_key"].LastUsedDay != "" {
		t.Fatalf("unused_key should still have empty last_used_day, got %q", byName["unused_key"].LastUsedDay)
	}
}
