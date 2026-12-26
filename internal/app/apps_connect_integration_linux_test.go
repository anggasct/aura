//go:build linux && integration

package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
)

func TestIntegrationServerAppsConnectInRealSandbox(t *testing.T) {
	restoreDefaultLogger(t)
	ctx := t.Context()

	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("AURA_STORAGE_PATH", dataDir)
	t.Setenv("AURA_BOOTSTRAP_LISTEN", reserveLoopbackAddr(t))
	t.Setenv("AURA_HEALTH_LISTEN", reserveLoopbackAddr(t))
	seedStorageIfAbsent(t, dataDir)

	loaded, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	loaded.Config.Skills = nil
	built, addr, stop := startLifecycleServer(t, &loaded)
	defer stop()
	if built.plugins == nil {
		t.Fatal("SurfaceServer left plugins service nil")
	}

	baseURL := "http://" + addr
	client := &http.Client{}
	ccStore, err := configcontrol.NewStore(built.db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	setupToken, _, err := ccStore.IssueSetupToken(ctx)
	if err != nil {
		t.Fatalf("IssueSetupToken: %v", err)
	}
	ownerPub, ownerPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	claimResp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/setup/claim", "", appchannel.SetupClaimRequest{
		SetupToken:   setupToken,
		DeviceName:   "Integration Owner Web",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(ownerPub),
	})
	if claimResp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/setup/claim = %d body=%s", claimResp.Status, claimResp.Body)
	}
	var claimBody appchannel.SetupClaimResponse
	if err := json.Unmarshal(claimResp.Body, &claimBody); err != nil {
		t.Fatalf("decode claim: %v", err)
	}

	appsResp := doE2EJSON(t, client, http.MethodGet, baseURL+"/v1/app/apps", claimBody.Credential, nil)
	if appsResp.Status != http.StatusOK {
		t.Fatalf("GET /v1/app/apps = %d body=%s", appsResp.Status, appsResp.Body)
	}
	var appsList appchannel.AppsListResponse
	if err := json.Unmarshal(appsResp.Body, &appsList); err != nil {
		t.Fatalf("decode apps list: %v", err)
	}
	if !appsList.Host.LinuxSandbox {
		t.Fatalf("integration suite requires Host.LinuxSandbox=true, got %+v", appsList.Host)
	}

	getRev := func() int64 {
		t.Helper()
		resp := doE2EJSON(t, client, http.MethodGet, baseURL+"/v1/app/config", claimBody.Credential, nil)
		var doc appchannel.ConfigDocumentResponse
		if err := json.Unmarshal(resp.Body, &doc); err != nil {
			t.Fatalf("decode config doc: %v", err)
		}
		return doc.ActiveRevision
	}
	putSecret := func(name, value string) {
		t.Helper()
		rev := getRev()
		proof := signConfigUnlockProofHTTP(t, client, baseURL, claimBody.Credential, claimBody.DeviceID, ownerPriv, configcontrol.ActionSecretWrite, rev, map[string]any{
			"name":       name,
			"mesh_scope": configcontrol.MeshScopeGlobal,
		})
		resp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/secrets", claimBody.Credential, appchannel.SecretWriteRequest{
			Name:        name,
			Value:       value,
			MeshScope:   configcontrol.MeshScopeGlobal,
			UnlockProof: proof,
		})
		if resp.Status != http.StatusOK {
			t.Fatalf("POST /v1/app/secrets(%s) = %d body=%s", name, resp.Status, resp.Body)
		}
	}
	putSecret("aura_google_client_id", "1234567890-int.apps.googleusercontent.com")
	putSecret("aura_google_client_secret", "GOCSPX-integration-secret")

	connectApp := func(appID string) appchannel.AppConnectResponse {
		t.Helper()
		req := appchannel.AppConnectRequest{AppID: appID, Kind: "connector"}
		digest := appchannel.AppsConnectDigest(&req)
		chResp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/operations/apps.connect/challenge", claimBody.Credential, map[string]any{
			"request_digest": digest,
			"preview_digest": digest,
		})
		if chResp.Status != http.StatusOK {
			t.Fatalf("challenge apps.connect(%s) = %d body=%s", appID, chResp.Status, chResp.Body)
		}
		var ch struct {
			Nonce string `json:"nonce"`
		}
		if err := json.Unmarshal(chResp.Body, &ch); err != nil || ch.Nonce == "" {
			t.Fatalf("decode challenge: err=%v body=%s", err, chResp.Body)
		}
		msg, err := appdevice.BuildOperationUnlockMessage("apps.connect", claimBody.DeviceID, digest, digest, ch.Nonce)
		if err != nil {
			t.Fatalf("BuildOperationUnlockMessage: %v", err)
		}
		req.UnlockProof = &durable.ApprovalUnlockProof{
			Nonce:        ch.Nonce,
			SigFormat:    appdevice.SigFormatEd25519,
			SignatureB64: base64.StdEncoding.EncodeToString(ed25519.Sign(ownerPriv, msg)),
		}
		resp := doE2EJSON(t, client, http.MethodPost, baseURL+"/v1/app/apps/connect", claimBody.Credential, req)
		if resp.Status != http.StatusOK {
			t.Fatalf("POST /v1/app/apps/connect(%s) = %d body=%s", appID, resp.Status, resp.Body)
		}
		var out appchannel.AppConnectResponse
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			t.Fatalf("decode connect(%s): %v", appID, err)
		}
		return out
	}

	gmailConn := connectApp("gmail")
	if !gmailConn.App.Installed || gmailConn.OAuthStart == nil || !strings.Contains(gmailConn.OAuthStart.AuthorizeURL, "code_challenge_method=S256") {
		t.Fatalf("unexpected gmail connect result: %+v", gmailConn)
	}
	ghConn := connectApp("github")
	if !ghConn.App.Installed {
		t.Fatalf("unexpected github connect result: %+v", ghConn)
	}
}
