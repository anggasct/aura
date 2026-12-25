package devices_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/devices"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestSetupLinkOperationRunningMismatchClaimedAndSurface(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, appdevice.Schema(), configcontrol.Schema())
	appStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db})
	cfgStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	otherIdentity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity(other): %v", err)
	}

	var serveFP string
	serveFP = identity.Fingerprint()
	idSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/app/identity" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(appdevice.IdentityProof{
			ProtocolVersion: appdevice.ProtocolVersion,
			Fingerprint:     serveFP,
			Nonce:           r.URL.Query().Get("nonce"),
		})
	}))
	defer idSrv.Close()

	listenAddr := strings.TrimPrefix(idSrv.URL, "http://")
	mod, err := devices.New(&devices.ModuleDeps{
		Store:                  appStore,
		ConfigStore:            cfgStore,
		Identity:               identity,
		BootstrapListenAddress: listenAddr,
		Status:                 devices.StatusInfo{ListenAddress: listenAddr},
	})
	if err != nil {
		t.Fatalf("devices.New: %v", err)
	}

	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{devices.Catalog(), devices.WebCatalog(), devices.SetupCatalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})

	if _, err := rig.Registry.Invoke(ctx, "setup.link", &operation.Call{
		Caller: operation.Caller{Surface: operation.SurfaceChat, PrincipalID: "owner", Class: principal.ClassOwner, Direct: true},
	}); err == nil {
		t.Fatal("expected setup.link to be rejected on SurfaceChat")
	}

	res, err := rig.Registry.Invoke(ctx, "setup.link", &operation.Call{
		Input:  json.RawMessage(`{}`),
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: "owner", Class: principal.ClassOwner, Direct: true},
	})
	if err != nil {
		t.Fatalf("Invoke(setup.link): %v", err)
	}
	var out struct {
		URL       string `json:"url"`
		DeepLink  string `json:"deep_link"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("unmarshal setup.link output: %v", err)
	}
	if !strings.Contains(out.URL, "/setup?token=") || !strings.HasPrefix(out.DeepLink, "aura://setup?") {
		t.Fatalf("unexpected setup.link output: %+v", out)
	}
	if _, err := time.Parse(time.RFC3339, out.ExpiresAt); err != nil {
		t.Fatalf("invalid expires_at %q: %v", out.ExpiresAt, err)
	}
	parsedURL, err := url.Parse(out.URL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	token := parsedURL.Query().Get("token")
	if len(token) != 64 {
		t.Fatalf("token length = %d, want 64", len(token))
	}

	serveFP = otherIdentity.Fingerprint()
	if _, err := rig.Registry.Invoke(ctx, "setup.link", &operation.Call{
		Input:  json.RawMessage(`{}`),
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: "owner", Class: principal.ClassOwner, Direct: true},
	}); err == nil || !strings.Contains(err.Error(), "This is not the Aura that is running") || !strings.Contains(err.Error(), "--config") {
		t.Fatalf("expected mismatch error naming --config, got %v", err)
	}

	idSrv.Close()
	if _, err := rig.Registry.Invoke(ctx, "setup.link", &operation.Call{
		Input:  json.RawMessage(`{}`),
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: "owner", Class: principal.ClassOwner, Direct: true},
	}); err == nil || !strings.Contains(err.Error(), "This is not the Aura that is running") || !strings.Contains(err.Error(), "--config") {
		t.Fatalf("expected stopped-server error naming --config, got %v", err)
	}

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if _, err := cfgStore.ClaimSetupOwner(ctx, appStore, &configcontrol.SetupClaimInput{
		SetupToken:    token,
		DeviceName:    "Owner Laptop",
		Platform:      appdevice.PlatformWeb,
		PublicKeyAlg:  appdevice.KeyAlgEd25519,
		PublicKeyB64:  base64.StdEncoding.EncodeToString(pub),
		ListenAddress: listenAddr,
	}); err != nil {
		t.Fatalf("ClaimSetupOwner with issued setup.link token: %v", err)
	}

	if _, err := rig.Registry.Invoke(ctx, "setup.link", &operation.Call{
		Input:  json.RawMessage(`{}`),
		Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: "owner", Class: principal.ClassOwner, Direct: true},
	}); err == nil || !strings.Contains(err.Error(), "aura web login") {
		t.Fatalf("expected claimed-server error naming aura web login, got %v", err)
	}
}
