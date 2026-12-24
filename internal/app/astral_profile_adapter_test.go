package app

import (
	"encoding/json"
	"sync/atomic"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/secret"
)

func TestAppDesktopServiceAdapterResolveAstralProfileWhenDesktopDisabledAndHotReloaded(t *testing.T) {
	t.Parallel()
	initialCfg := appconfig.Default()
	initialCfg.Desktop.Enabled = false

	var liveCfg atomic.Pointer[appconfig.Config]
	liveCfg.Store(&initialCfg)

	adapter := newAppDesktopServiceAdapter(nil, &liveCfg, &initialCfg, nil, nil)
	if adapter == nil {
		t.Fatal("adapter must not be nil when desktop.enabled is false so astral/profile works during onboarding")
	}

	dev := &appdevice.Device{ID: "dev-1", OwnerID: "owner-1"}

	if _, err := adapter.PauseSession(t.Context(), dev, "dsess_1"); !fault.HasCode(err, desktop.ErrorCodeCapabilityUnavailable) {
		t.Fatalf("svc-backed PauseSession with nil desktopSvc must return capability_unavailable, got %v", err)
	}

	raw, err := adapter.ResolveAstralProfile(t.Context(), dev)
	if err != nil {
		t.Fatalf("ResolveAstralProfile initial: %v", err)
	}
	var prof desktop.AstralProfile
	if err := json.Unmarshal(raw, &prof); err != nil {
		t.Fatalf("unmarshal initial profile: %v", err)
	}
	if prof.Transport != "unavailable" || prof.Remediation == "" {
		t.Fatalf("expected unavailable profile before API key configured, got %+v", prof)
	}

	gemKey, err := secret.ParseRef("env://GEMINI_API_KEY")
	if err != nil {
		t.Fatalf("ParseRef: %v", err)
	}
	reloadedCfg := appconfig.Default()
	reloadedCfg.Models.Definitions = map[string]model.Definition{
		"primary": {
			Provider:  "gemini",
			Model:     "gemini-2.5-flash",
			APIKeyRef: gemKey,
		},
	}
	liveCfg.Store(&reloadedCfg)

	raw2, err := adapter.ResolveAstralProfile(t.Context(), dev)
	if err != nil {
		t.Fatalf("ResolveAstralProfile reloaded: %v", err)
	}
	var prof2 desktop.AstralProfile
	if err := json.Unmarshal(raw2, &prof2); err != nil {
		t.Fatalf("unmarshal reloaded profile: %v", err)
	}
	if prof2.Transport != multimodal.AdapterGeminiLive || !prof2.ZeroGPUReady {
		t.Fatalf("expected gemini_live after hot-reload, got %+v", prof2)
	}
}
