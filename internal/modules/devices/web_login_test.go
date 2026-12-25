package devices_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/devices"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

func TestWebLoginCLIOperationAndRedemption(t *testing.T) {
	t.Parallel()
	rig := newTestDevicesRig(t)
	opRig := operationtest.NewRig(t, &operationtest.Options{
		DB:       rig.db,
		Catalogs: []operation.Catalog{devices.Catalog(), devices.WebCatalog(), devices.SetupCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return rig.mod.Bindings() },
	})

	cliCaller := operation.Caller{
		Surface:     operation.SurfaceCLI,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}
	chatCaller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		Direct:      true,
	}

	if _, err := opRig.Registry.Invoke(t.Context(), "web.login", &operation.Call{
		Caller: chatCaller,
		Input:  json.RawMessage(`{}`),
	}); err == nil {
		t.Fatalf("expected web.login to be rejected on SurfaceChat")
	}

	res, err := opRig.Registry.Invoke(t.Context(), "web.login", &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("Invoke(web.login): %v", err)
	}
	var payload struct {
		Code      string `json:"code"`
		LoginURL  string `json:"login_url"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(res.Data, &payload); err != nil {
		t.Fatalf("unmarshal web.login result: %v", err)
	}
	if len(payload.Code) != 17 || payload.Code[8] != '-' {
		t.Fatalf("unexpected recovery code format: %q", payload.Code)
	}
	if !strings.HasSuffix(payload.LoginURL, "/login?mode=recovery") {
		t.Fatalf("unexpected login_url: %q", payload.LoginURL)
	}
	if strings.Contains(payload.LoginURL, payload.Code) {
		t.Fatalf("login_url must never embed the recovery code: %q", payload.LoginURL)
	}
	if _, err := time.Parse(time.RFC3339, payload.ExpiresAt); err != nil {
		t.Fatalf("invalid expires_at %q: %v", payload.ExpiresAt, err)
	}

	redeemed, err := rig.store.RedeemWebCLILoginCode(t.Context(), &appdevice.RedeemWebCLILoginRequest{
		Code:       payload.Code,
		UserAgent:  "Chrome/125.0 Linux",
		RemoteAddr: "127.0.0.1:4444",
	})
	if err != nil {
		t.Fatalf("RedeemWebCLILoginCode: %v", err)
	}
	if redeemed.Device.Platform != appdevice.PlatformWeb || redeemed.Device.HasCapability(appdevice.CapabilityNodes) {
		t.Fatalf("unexpected redeemed device: %+v", redeemed.Device)
	}
	if redeemed.CreatedSession.Session.LoginMethod != appdevice.WebLoginMethodCLI {
		t.Fatalf("login_method = %q, want cli", redeemed.CreatedSession.Session.LoginMethod)
	}

	rendered := runDevicesCLI(t, opRig.Registry, "web", "login")
	if !strings.Contains(rendered, "/login?mode=recovery") {
		t.Fatalf("CLI `aura web login` output missing login_url: %q", rendered)
	}
}

func TestWebLoginBaseURLResolution(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		status devices.StatusInfo
		want   string
	}{
		{
			name:   "explicit public base url",
			status: devices.StatusInfo{Enabled: true, ListenAddress: "127.0.0.1:8285", PublicBaseURL: "https://aura.kirana.dev/"},
			want:   "https://aura.kirana.dev/login?mode=recovery",
		},
		{
			name:   "loopback listen address normalizes to localhost",
			status: devices.StatusInfo{Enabled: true, ListenAddress: "127.0.0.1:41987"},
			want:   "http://localhost:41987/login?mode=recovery",
		},
		{
			name:   "empty status falls back to relative path",
			status: devices.StatusInfo{},
			want:   "/login?mode=recovery",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := newTestDevicesRig(t)
			mod, err := devices.New(&devices.ModuleDeps{
				Store:            rig.store,
				Identity:         rig.identity,
				ApprovalCards:    rig.cards,
				ApprovalResolver: rig.resolver,
				Status:           tc.status,
				Clock:            rig.clock.Now,
			})
			if err != nil {
				t.Fatalf("devices.New: %v", err)
			}
			opRig := operationtest.NewRig(t, &operationtest.Options{
				DB:       rig.db,
				Catalogs: []operation.Catalog{devices.Catalog(), devices.WebCatalog(), devices.SetupCatalog()},
				Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
			})
			res, err := opRig.Registry.Invoke(t.Context(), "web.login", &operation.Call{
				Caller: operation.Caller{
					Surface:     operation.SurfaceCLI,
					PrincipalID: principal.OwnerID,
					Class:       principal.ClassOwner,
					Direct:      true,
				},
				Input: json.RawMessage(`{}`),
			})
			if err != nil {
				t.Fatalf("Invoke(web.login): %v", err)
			}
			var payload struct {
				LoginURL string `json:"login_url"`
			}
			if err := json.Unmarshal(res.Data, &payload); err != nil {
				t.Fatalf("unmarshal web.login result: %v", err)
			}
			if payload.LoginURL != tc.want {
				t.Fatalf("login_url = %q, want %q", payload.LoginURL, tc.want)
			}
		})
	}
}
