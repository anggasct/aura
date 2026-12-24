package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
)

func TestAppDesktopServiceAdapterNilServiceSafety(t *testing.T) {
	t.Parallel()
	cfg := appconfig.Default()
	adapter := newAppDesktopServiceAdapter(nil, nil, &cfg, nil, nil)
	if adapter == nil {
		t.Fatal("adapter should remain available for astral profile and probe when desktop.enabled is false")
	}
	dev := &appdevice.Device{ID: "dev_1", OwnerID: "owner_1", Capabilities: []string{appdevice.CapabilityConfigAdmin, appdevice.CapabilityDesktopUse}}

	if _, err := adapter.AbortSession(t.Context(), dev, "ds_1", "owner", "stop"); !fault.HasCode(err, desktop.ErrorCodeCapabilityUnavailable) {
		t.Fatalf("AbortSession with nil svc = %v, want desktop_capability_unavailable", err)
	}
	if _, err := adapter.PauseSession(t.Context(), dev, "ds_1"); !fault.HasCode(err, desktop.ErrorCodeCapabilityUnavailable) {
		t.Fatalf("PauseSession with nil svc = %v, want desktop_capability_unavailable", err)
	}
	if _, err := adapter.ResumeSession(t.Context(), dev, "ds_1"); !fault.HasCode(err, desktop.ErrorCodeCapabilityUnavailable) {
		t.Fatalf("ResumeSession with nil svc = %v, want desktop_capability_unavailable", err)
	}
	if _, _, err := adapter.TransitionSessionMode(t.Context(), dev, "ds_1", "copilot"); !fault.HasCode(err, desktop.ErrorCodeCapabilityUnavailable) {
		t.Fatalf("TransitionSessionMode with nil svc = %v, want desktop_capability_unavailable", err)
	}
	if err := adapter.RelayOwnerInput(t.Context(), dev, "ds_1", &appchannel.DesktopInputRelay{ActionKind: "click"}); !fault.HasCode(err, desktop.ErrorCodeCapabilityUnavailable) {
		t.Fatalf("RelayOwnerInput with nil svc = %v, want desktop_capability_unavailable", err)
	}
	if _, err := adapter.ListAudit(t.Context(), dev, "ds_1", 10); !fault.HasCode(err, desktop.ErrorCodeCapabilityUnavailable) {
		t.Fatalf("ListAudit with nil svc = %v, want desktop_capability_unavailable", err)
	}
	if _, err := adapter.RequestPolicyUpdate(t.Context(), dev, "dev_1", &appchannel.DesktopPolicyRequest{AllowedApps: []string{"com.figma.Desktop"}}); !fault.HasCode(err, desktop.ErrorCodeCapabilityUnavailable) {
		t.Fatalf("RequestPolicyUpdate with nil svc = %v, want desktop_capability_unavailable", err)
	}
	if err := adapter.RevokePolicy(t.Context(), dev, "dev_1"); !fault.HasCode(err, desktop.ErrorCodeCapabilityUnavailable) {
		t.Fatalf("RevokePolicy with nil svc = %v, want desktop_capability_unavailable", err)
	}

	rawProf, err := adapter.ResolveAstralProfile(t.Context(), dev)
	if err != nil || len(rawProf) == 0 {
		t.Fatalf("ResolveAstralProfile must still work with nil svc: err=%v raw=%s", err, string(rawProf))
	}
}

func TestAppDesktopServiceAdapterProbeRejectsFileAndEnvRefs(t *testing.T) {
	t.Parallel()
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"id": "qwen3-vl:8b"}},
		})
	}))
	defer srv.Close()

	vault := secret.New()
	vault.Set("homelab_key", "vault-secret-value")

	cfg := appconfig.Default()
	adapter := newAppDesktopServiceAdapter(nil, nil, &cfg, vault, nil)
	dev := &appdevice.Device{ID: "dev_1", OwnerID: "owner_1", Capabilities: []string{appdevice.CapabilityConfigAdmin}}

	for _, badRef := range []string{"file:///etc/passwd", "env://HOME"} {
		if _, err := adapter.ProbeLocalGrounder(t.Context(), dev, &appchannel.DesktopGrounderProbeRequest{
			EndpointURL: srv.URL + "/v1",
			APIKeyRef:   badRef,
		}); !fault.HasCode(err, desktop.ErrorCodeInvalidArgument) {
			t.Fatalf("ProbeLocalGrounder(%q) = %v, want invalid_argument", badRef, err)
		}
	}

	raw, err := adapter.ProbeLocalGrounder(t.Context(), dev, &appchannel.DesktopGrounderProbeRequest{
		EndpointURL: srv.URL + "/v1",
		APIKeyRef:   "vault://homelab_key",
	})
	if err != nil {
		t.Fatalf("ProbeLocalGrounder vault ref: %v", err)
	}
	if gotAuth != "Bearer vault-secret-value" {
		t.Fatalf("expected resolved vault bearer header, got %q", gotAuth)
	}
	if strings.Contains(string(raw), "vault-secret-value") {
		t.Fatalf("probe response must never echo raw secret: %s", string(raw))
	}
}
