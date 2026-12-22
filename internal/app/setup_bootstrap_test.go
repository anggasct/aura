package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/secret"
)

func attachTestPrimaryModel(t *testing.T, cfg *appconfig.Config) {
	t.Helper()
	t.Setenv("AURA_TEST_BOOTSTRAP_KEY", "test-bootstrap-key")
	ref, err := secret.ParseRef("env://AURA_TEST_BOOTSTRAP_KEY")
	if err != nil {
		t.Fatalf("ParseRef: %v", err)
	}
	if cfg.Models.Definitions == nil {
		cfg.Models.Definitions = map[string]model.Definition{}
	}
	cfg.Skills = nil
	cfg.Models.Definitions["primary"] = model.Definition{
		Provider:  "openai",
		Model:     "gpt-4o",
		APIKeyRef: ref,
		Capabilities: model.Capabilities{
			ContextTokens: 128000,
			Tokenizer:     "o200k_base",
		},
	}
}

func TestUnclaimedSetupModePreservesExplicitDesktopLoopbackListenAddress(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Build(SurfaceServer) requires Linux: the filesystem adapters refuse other systems")
	}
	ctx := t.Context()
	home := t.TempDir()
	dataDir := filepath.Join(home, "data")

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("AURA_STORAGE_PATH", dataDir)
	t.Setenv("AURA_CHANNELS_APP_ENABLED", "true")
	t.Setenv("AURA_CHANNELS_APP_LISTEN_ADDRESS", "127.0.0.1:49152")
	t.Setenv("AURA_CHANNELS_APP_PUBLIC_BASE_URL", "http://127.0.0.1:49152")
	t.Setenv("AURA_HEALTH_LISTEN", "127.0.0.1:49153")

	loaded, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	if !loaded.DefaultGenerated {
		t.Fatal("DefaultGenerated = false, want true")
	}
	attachTestPrimaryModel(t, loaded.Config)

	built, err := Build(ctx, &Options{
		Surface:   SurfaceServer,
		Config:    &loaded,
		LogLevel:  "warn",
		LogFormat: "text",
		LogOutput: io.Discard,
	})
	if err != nil {
		t.Fatalf("Build(SurfaceServer): %v", err)
	}
	t.Cleanup(func() { _ = built.Close(ctx) })

	if !loaded.Config.Channels.App.Enabled {
		t.Fatal("Channels.App.Enabled = false, want true")
	}
	if got, want := loaded.Config.Channels.App.ListenAddress, "127.0.0.1:49152"; got != want {
		t.Fatalf("Channels.App.ListenAddress = %q, want preserved %q", got, want)
	}
	if !slices.Contains(built.group.Names(), "app_activity") {
		t.Fatalf("lifecycle entries = %v, want app_activity registered", built.group.Names())
	}
}

func TestUnclaimedSetupModeFallsBackToBootstrapListenWhenNotExplicitlyEnabled(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	dataDir := filepath.Join(home, "data")

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("AURA_STORAGE_PATH", dataDir)
	t.Setenv("AURA_BOOTSTRAP_LISTEN", "127.0.0.1:49200")

	loaded, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	db, err := openStorage(ctx, loaded.Config)
	if err != nil {
		t.Fatalf("openStorage: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	unclaimed := applyAppChannelBootstrapPolicy(ctx, db, &loaded, loaded.Config)
	if !unclaimed {
		t.Fatal("applyAppChannelBootstrapPolicy = false, want true")
	}
	if !loaded.Config.Channels.App.Enabled {
		t.Fatal("Channels.App.Enabled = false, want true")
	}
	if got, want := loaded.Config.Channels.App.ListenAddress, "127.0.0.1:49200"; got != want {
		t.Fatalf("Channels.App.ListenAddress = %q, want %q", got, want)
	}

	loadedEmpty := loaded
	cfgEmpty := *loaded.Config
	cfgEmpty.Channels.App.Enabled = true
	cfgEmpty.Channels.App.ListenAddress = ""
	if !applyAppChannelBootstrapPolicy(ctx, db, &loadedEmpty, &cfgEmpty) {
		t.Fatal("applyAppChannelBootstrapPolicy(empty listen) = false, want true")
	}
	if got, want := cfgEmpty.Channels.App.ListenAddress, "127.0.0.1:49200"; got != want {
		t.Fatalf("empty ListenAddress fallback = %q, want %q", got, want)
	}
}

func TestYAMLFreeSetupClaimPersistsAppChannelAcrossRestart(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	dataDir := filepath.Join(home, "data")

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("AURA_STORAGE_PATH", dataDir)

	firstLoad, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("first appconfig.Load: %v", err)
	}
	db, err := openStorage(ctx, firstLoad.Config)
	if err != nil {
		t.Fatalf("openStorage: %v", err)
	}

	if !applyAppChannelBootstrapPolicy(ctx, db, &firstLoad, firstLoad.Config) {
		t.Fatal("expected unclaimed setup mode on initial boot")
	}
	if !firstLoad.Config.Channels.App.Enabled {
		t.Fatal("Channels.App.Enabled = false on initial boot, want true")
	}

	identity, err := appdevice.LoadOrCreateIdentity(dataDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	deviceStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:       db,
		Identity: identity,
	})
	ccStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	token, _, err := ccStore.IssueSetupToken(ctx)
	if err != nil {
		t.Fatalf("IssueSetupToken: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if _, err := ccStore.ClaimSetupOwner(ctx, deviceStore, &configcontrol.SetupClaimInput{
		SetupToken:   token,
		DeviceName:   "Owner Laptop",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
	}); err != nil {
		t.Fatalf("ClaimSetupOwner: %v", err)
	}

	ctrlSvc, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{Store: ccStore})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}
	docResp, err := ctrlSvc.GetConfig(ctx, "channels")
	if err != nil {
		t.Fatalf("GetConfig(channels): %v", err)
	}
	cfgPayload, ok := docResp.Config.(map[string]any)
	if !ok {
		t.Fatalf("Config payload type = %T, want map[string]any", docResp.Config)
	}
	channelsMap, _ := cfgPayload["channels"].(map[string]any)
	appMap, _ := channelsMap["app"].(map[string]any)
	if enabled, _ := appMap["enabled"].(bool); !enabled {
		t.Fatalf("GET /v1/app/config channels.app.enabled = %v, want true", appMap["enabled"])
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close first db: %v", err)
	}

	restartedLoad, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("restarted appconfig.Load: %v", err)
	}
	cleanup, err := applyStartupConfigOverlay(ctx, &restartedLoad, false)
	if err != nil {
		t.Fatalf("applyStartupConfigOverlay: %v", err)
	}
	defer cleanup()

	if !restartedLoad.Config.Channels.App.Enabled {
		t.Fatal("restarted Channels.App.Enabled = false after overlay, want true")
	}
	attachTestPrimaryModel(t, restartedLoad.Config)

	if runtime.GOOS != "linux" {
		t.Skip("Build(SurfaceServer) requires Linux: the filesystem adapters refuse other systems")
	}
	built, err := Build(ctx, &Options{
		Surface:   SurfaceServer,
		Config:    &restartedLoad,
		LogLevel:  "warn",
		LogFormat: "text",
		LogOutput: io.Discard,
	})
	if err != nil {
		t.Fatalf("Build(SurfaceServer) after restart: %v", err)
	}
	t.Cleanup(func() { _ = built.Close(ctx) })

	if !slices.Contains(built.group.Names(), "app_activity") {
		t.Fatalf("restarted lifecycle entries = %v, want app_activity registered", built.group.Names())
	}
}

func TestYAMLFreeClaimedBootFallbackAndExplicitDisable(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	dataDir := filepath.Join(home, "data")

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("AURA_STORAGE_PATH", dataDir)

	loaded, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	db, err := openStorage(ctx, loaded.Config)
	if err != nil {
		t.Fatalf("openStorage: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(dataDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	deviceStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:       db,
		Identity: identity,
	})
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if _, _, err := deviceStore.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      "owner",
		DeviceName:   "Legacy Claimed Device",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
	}); err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice: %v", err)
	}

	t.Run("keeps app channel enabled when owner is claimed with empty config_active", func(t *testing.T) {
		if err := os.Unsetenv("AURA_CHANNELS_APP_ENABLED"); err != nil {
			t.Fatalf("Unsetenv: %v", err)
		}
		fresh, loadErr := appconfig.Load("")
		if loadErr != nil {
			t.Fatalf("appconfig.Load: %v", loadErr)
		}
		if fresh.Config.Channels.App.Enabled {
			t.Fatal("default Channels.App.Enabled = true, want false before bootstrap policy")
		}
		if applyAppChannelBootstrapPolicy(ctx, db, &fresh, fresh.Config) {
			t.Fatal("unclaimedSetupMode = true for claimed DB, want false")
		}
		if !fresh.Config.Channels.App.Enabled {
			t.Fatal("Channels.App.Enabled = false on claimed YAML-free boot, want true")
		}
	})

	t.Run("respects explicit AURA_CHANNELS_APP_ENABLED=false", func(t *testing.T) {
		t.Setenv("AURA_CHANNELS_APP_ENABLED", "false")
		fresh, loadErr := appconfig.Load("")
		if loadErr != nil {
			t.Fatalf("appconfig.Load: %v", loadErr)
		}
		if applyAppChannelBootstrapPolicy(ctx, db, &fresh, fresh.Config) {
			t.Fatal("unclaimedSetupMode = true, want false")
		}
		if fresh.Config.Channels.App.Enabled {
			t.Fatal("Channels.App.Enabled = true despite AURA_CHANNELS_APP_ENABLED=false")
		}
	})

	t.Run("respects explicit SQLite overlay channels.app.enabled=false", func(t *testing.T) {
		if err := os.Unsetenv("AURA_CHANNELS_APP_ENABLED"); err != nil {
			t.Fatalf("Unsetenv: %v", err)
		}
		ccStore, storeErr := configcontrol.NewStore(db, configcontrol.StoreOptions{})
		if storeErr != nil {
			t.Fatalf("configcontrol.NewStore: %v", storeErr)
		}
		ctrlSvc, svcErr := appconfig.NewControlService(&appconfig.ControlServiceOptions{Store: ccStore})
		if svcErr != nil {
			t.Fatalf("NewControlService: %v", svcErr)
		}
		if _, applyErr := ctrlSvc.Apply(ctx, nil, appchannel.ConfigApplyRequest{
			BaseRevision: 0,
			Patch: map[string]any{
				"channels": map[string]any{
					"app": map[string]any{
						"enabled": false,
					},
				},
			},
			Reason: "explicitly disable app channel",
		}); applyErr != nil {
			t.Fatalf("ControlService.Apply: %v", applyErr)
		}

		fresh, loadErr := appconfig.Load("")
		if loadErr != nil {
			t.Fatalf("appconfig.Load: %v", loadErr)
		}
		if applyAppChannelBootstrapPolicy(ctx, db, &fresh, fresh.Config) {
			t.Fatal("unclaimedSetupMode = true, want false")
		}
		if fresh.Config.Channels.App.Enabled {
			t.Fatal("Channels.App.Enabled = true despite explicit SQLite channels.app.enabled=false")
		}
	})
}

func TestBuildSetupControlServiceEmitsLocalhostCardURLForLoopback(t *testing.T) {
	ctx := t.Context()
	home := t.TempDir()
	dataDir := filepath.Join(home, "data")

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("AURA_STORAGE_PATH", dataDir)

	loaded, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	loaded.Config.Channels.App.ListenAddress = "127.0.0.1:8285"
	loaded.Config.Channels.App.PublicBaseURL = ""

	db, err := openStorage(ctx, loaded.Config)
	if err != nil {
		t.Fatalf("openStorage: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(dataDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	appStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db, Identity: identity})

	origStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	t.Cleanup(func() {
		os.Stderr = origStderr
		_ = r.Close()
		_ = w.Close()
	})

	clock := func() time.Time { return time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC) }
	svc, err := buildSetupControlService(ctx, loaded.Config, db, appStore, identity, clock, slog.New(slog.DiscardHandler))
	_ = w.Close()
	os.Stderr = origStderr
	if err != nil {
		t.Fatalf("buildSetupControlService: %v", err)
	}
	if svc == nil {
		t.Fatal("buildSetupControlService returned nil service")
	}
	cardBytes, readErr := io.ReadAll(r)
	if readErr != nil {
		t.Fatalf("read captured stderr: %v", readErr)
	}
	card := string(cardBytes)
	if !strings.Contains(card, "http://localhost:8285/setup?token=") {
		t.Fatalf("setup card missing localhost URL for loopback bind:\n%s", card)
	}
	if strings.Contains(card, "http://127.0.0.1:8285/setup") {
		t.Fatalf("setup card must not emit raw 127.0.0.1 URL:\n%s", card)
	}
}
