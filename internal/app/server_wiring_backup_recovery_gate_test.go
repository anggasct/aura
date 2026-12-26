package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/storage"
)

func TestServerWiringBackupRecoveryAndZeroRestartGate(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Build(SurfaceServer) requires Linux: the filesystem adapters refuse other systems")
	}
	restoreDefaultLogger(t)
	ctx := t.Context()

	sttStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"wiring backup recovery gate transcript"}`))
	}))
	t.Cleanup(sttStub.Close)

	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	bootstrapAddr := reserveLoopbackAddr(t)
	healthAddr := reserveLoopbackAddr(t)

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("AURA_STORAGE_PATH", dataDir)
	t.Setenv("AURA_BOOTSTRAP_LISTEN", bootstrapAddr)
	t.Setenv("AURA_HEALTH_LISTEN", healthAddr)
	t.Setenv("AURA_TEST_WIRING_GATE_KEY", "wiring-gate-placeholder-key")
	seedStorageIfAbsent(t, dataDir)

	loaded1, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	loaded1.Config.Skills = nil
	bootstrapRef, err := secret.ParseRef("env://AURA_TEST_WIRING_GATE_KEY")
	if err != nil {
		t.Fatalf("ParseRef: %v", err)
	}
	loaded1.Config.Models.Definitions["primary"] = model.Definition{
		Protocol:  model.ProtocolOpenAIChatCompat,
		Model:     "gate-model",
		BaseURL:   sttStub.URL,
		APIKeyRef: bootstrapRef,
		Capabilities: model.Capabilities{
			Streaming:     true,
			Tools:         true,
			ContextTokens: 128000,
			Tokenizer:     "o200k_base",
			EgressZone:    model.EgressZoneLocal,
		},
	}

	built1, addr1, stop1 := startLifecycleServer(t, &loaded1)
	if built1.plugins == nil {
		t.Fatal("SurfaceServer left plugins service nil")
	}
	baseURL1 := "http://" + addr1
	client := &http.Client{}

	ccStore, err := configcontrol.NewStore(built1.db, configcontrol.StoreOptions{})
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
	ownerPubB64 := base64.StdEncoding.EncodeToString(ownerPub)

	badWebNodesResp := doE2EJSON(t, client, http.MethodPost, baseURL1+"/v1/app/setup/claim", "", appchannel.SetupClaimRequest{
		SetupToken:            setupToken,
		DeviceName:            "Bad Web Node",
		Platform:              appdevice.PlatformWeb,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          ownerPubB64,
		RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityNodes},
	})
	if badWebNodesResp.Status != http.StatusForbidden {
		t.Fatalf("web setup claim with nodes = %d body=%s, want 403", badWebNodesResp.Status, badWebNodesResp.Body)
	}

	claimResp := doE2EJSON(t, client, http.MethodPost, baseURL1+"/v1/app/setup/claim", "", appchannel.SetupClaimRequest{
		SetupToken:   setupToken,
		DeviceName:   "Gate Owner Web",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: ownerPubB64,
	})
	if claimResp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/setup/claim = %d body=%s", claimResp.Status, claimResp.Body)
	}
	var claimBody appchannel.SetupClaimResponse
	if err := json.Unmarshal(claimResp.Body, &claimBody); err != nil {
		t.Fatalf("decode claim response: %v", err)
	}
	for _, wantCap := range []string{appdevice.CapabilityVoice, appdevice.CapabilityCanvas, appdevice.CapabilityConfigAdmin} {
		if !slices.Contains(claimBody.Capabilities, wantCap) {
			t.Fatalf("default setup claim missing %q: %v", wantCap, claimBody.Capabilities)
		}
	}
	if slices.Contains(claimBody.Capabilities, appdevice.CapabilityNodes) {
		t.Fatalf("web setup claim must never include nodes: %v", claimBody.Capabilities)
	}

	getRev := func(url string) int64 {
		t.Helper()
		resp := doE2EJSON(t, client, http.MethodGet, url+"/v1/app/config", claimBody.Credential, nil)
		if resp.Status != http.StatusOK {
			t.Fatalf("GET /v1/app/config = %d body=%s", resp.Status, resp.Body)
		}
		var doc appchannel.ConfigDocumentResponse
		if err := json.Unmarshal(resp.Body, &doc); err != nil {
			t.Fatalf("decode config doc: %v", err)
		}
		return doc.ActiveRevision
	}

	ghSecretRev := getRev(baseURL1)
	ghSecretProof := signConfigUnlockProofHTTP(t, client, baseURL1, claimBody.Credential, claimBody.DeviceID, ownerPriv, configcontrol.ActionSecretWrite, ghSecretRev, map[string]any{
		"name":       "plugin_github_token",
		"mesh_scope": configcontrol.MeshScopeGlobal,
	})
	secretResp := doE2EJSON(t, client, http.MethodPost, baseURL1+"/v1/app/secrets", claimBody.Credential, appchannel.SecretWriteRequest{
		Name:        "plugin_github_token",
		Value:       "ghp_wiring_gate_secret_token",
		MeshScope:   configcontrol.MeshScopeGlobal,
		UnlockProof: ghSecretProof,
	})
	if secretResp.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/secrets = %d body=%s", secretResp.Status, secretResp.Body)
	}

	signOpUnlock := func(url, opName, argsDigest, previewDigest string) *durable.ApprovalUnlockProof {
		t.Helper()
		chResp := doE2EJSON(t, client, http.MethodPost, url+"/v1/app/operations/"+opName+"/challenge", claimBody.Credential, map[string]any{
			"request_digest": argsDigest,
			"preview_digest": previewDigest,
		})
		if chResp.Status != http.StatusOK {
			t.Fatalf("POST /v1/app/operations/%s/challenge = %d body=%s", opName, chResp.Status, chResp.Body)
		}
		var ch struct {
			Nonce string `json:"nonce"`
		}
		if err := json.Unmarshal(chResp.Body, &ch); err != nil || ch.Nonce == "" {
			t.Fatalf("decode op challenge: err=%v body=%s", err, chResp.Body)
		}
		msg, err := appdevice.BuildOperationUnlockMessage(opName, claimBody.DeviceID, argsDigest, previewDigest, ch.Nonce)
		if err != nil {
			t.Fatalf("BuildOperationUnlockMessage: %v", err)
		}
		return &durable.ApprovalUnlockProof{
			Nonce:        ch.Nonce,
			SigFormat:    appdevice.SigFormatEd25519,
			SignatureB64: base64.StdEncoding.EncodeToString(ed25519.Sign(ownerPriv, msg)),
		}
	}

	appsListResp := doE2EJSON(t, client, http.MethodGet, baseURL1+"/v1/app/apps", claimBody.Credential, nil)
	if appsListResp.Status != http.StatusOK {
		t.Fatalf("GET /v1/app/apps = %d body=%s", appsListResp.Status, appsListResp.Body)
	}
	var appsList appchannel.AppsListResponse
	if err := json.Unmarshal(appsListResp.Body, &appsList); err != nil {
		t.Fatalf("decode apps list: %v", err)
	}
	builtInFound := map[string]bool{}
	for _, a := range appsList.Apps {
		if a.BuiltIn {
			builtInFound[a.ID] = true
		}
	}
	for _, wantID := range []string{"gmail", "github", "google-calendar", "google-drive", "google-sheets", "google-contacts", "google-tasks", "caldav", "carddav"} {
		if !builtInFound[wantID] {
			t.Fatalf("GET /v1/app/apps missing built-in app %q: %v", wantID, builtInFound)
		}
	}

	ghConnectReq := appchannel.AppConnectRequest{
		AppID: "github",
		Kind:  "connector",
	}
	ghDigest := appchannel.AppsConnectDigest(&ghConnectReq)
	ghConnectReq.UnlockProof = signOpUnlock(baseURL1, "apps.connect", ghDigest, ghDigest)
	connectResp := doE2EJSON(t, client, http.MethodPost, baseURL1+"/v1/app/apps/connect", claimBody.Credential, ghConnectReq)
	if appsList.Host.LinuxSandbox {
		if connectResp.Status != http.StatusOK {
			t.Fatalf("POST /v1/app/apps/connect(github) = %d body=%s, want 200", connectResp.Status, connectResp.Body)
		}
		var ghConn appchannel.AppConnectResponse
		if err := json.Unmarshal(connectResp.Body, &ghConn); err != nil || !ghConn.App.Installed {
			t.Fatalf("unexpected github connect response: err=%v body=%s", err, connectResp.Body)
		}
	} else if connectResp.Status != http.StatusUnprocessableEntity || !strings.Contains(string(connectResp.Body), "app_unavailable") {
		t.Fatalf("POST /v1/app/apps/connect(github) without cgroup sandbox = %d body=%s, want 422 app_unavailable (never 404)", connectResp.Status, connectResp.Body)
	}

	stopAPI := doE2EJSON(t, client, http.MethodPost, baseURL1+"/v1/app/safety/stop", claimBody.Credential, map[string]any{"reason": "gate_stop"})
	if stopAPI.Status != http.StatusOK {
		t.Fatalf("POST /v1/app/safety/stop = %d body=%s", stopAPI.Status, stopAPI.Body)
	}
	safetyStopped := doE2EJSON(t, client, http.MethodGet, baseURL1+"/v1/app/safety", claimBody.Credential, nil)
	if safetyStopped.Status != http.StatusOK || !strings.Contains(string(safetyStopped.Body), `"on":true`) {
		t.Fatalf("GET /v1/app/safety while stopped = %d body=%s", safetyStopped.Status, safetyStopped.Body)
	}

	if _, err := openCLIHaltService(nil, nil); err == nil {
		t.Fatal("openCLIHaltService(nil, nil) must fail closed")
	}
	cliHalt, err := openCLIHaltService(loaded1.Config, built1.db)
	if err != nil {
		t.Fatalf("openCLIHaltService: %v", err)
	}
	cliResume, err := cliHalt.Resume(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("CLI halt Resume: %v", err)
	}
	if cliResume.ConstitutionStillHalted {
		t.Fatal("CLI resume left constitution halt active on default server")
	}
	safetyAfterCLIResume := doE2EJSON(t, client, http.MethodGet, baseURL1+"/v1/app/safety", claimBody.Credential, nil)
	if safetyAfterCLIResume.Status != http.StatusOK || !strings.Contains(string(safetyAfterCLIResume.Body), `"on":false`) {
		t.Fatalf("GET /v1/app/safety after CLI resume = %d body=%s", safetyAfterCLIResume.Status, safetyAfterCLIResume.Body)
	}

	cmdReg, err := built1.commandOperations(ctx)
	if err != nil {
		t.Fatalf("commandOperations: %v", err)
	}
	cliCaller := operation.Caller{
		Surface:     operation.SurfaceCLI,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
	}
	if _, err := cmdReg.Invoke(ctx, halt.OperationSafetyStop, &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{"scope":"all","reason":"gate_op_stop"}`),
	}); err != nil {
		t.Fatalf("Invoke(safety.stop): %v", err)
	}
	safetyAfterCLIStop := doE2EJSON(t, client, http.MethodGet, baseURL1+"/v1/app/safety", claimBody.Credential, nil)
	if safetyAfterCLIStop.Status != http.StatusOK || !strings.Contains(string(safetyAfterCLIStop.Body), `"on":true`) {
		t.Fatalf("GET /v1/app/safety after safety.stop = %d body=%s", safetyAfterCLIStop.Status, safetyAfterCLIStop.Body)
	}
	resumeOpRes, err := cmdReg.Invoke(ctx, halt.OperationSafetyResume, &operation.Call{
		Caller: cliCaller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("Invoke(safety.resume): %v", err)
	}
	if strings.Contains(string(resumeOpRes.Data), `"constitution_still_halted":true`) {
		t.Fatalf("safety.resume left constitution halted: %s", resumeOpRes.Data)
	}
	safetyAfterOpResume := doE2EJSON(t, client, http.MethodGet, baseURL1+"/v1/app/safety", claimBody.Credential, nil)
	if safetyAfterOpResume.Status != http.StatusOK || !strings.Contains(string(safetyAfterOpResume.Body), `"on":false`) {
		t.Fatalf("GET /v1/app/safety after safety.resume = %d body=%s", safetyAfterOpResume.Status, safetyAfterOpResume.Body)
	}

	for _, leaked := range []string{"constitution-anchor.json", "constitution-keys", "archive-keys", "matrix_e2ee.db", "tmp", "certs"} {
		if _, err := os.Lstat(filepath.Join(home, leaked)); err == nil {
			t.Fatalf("state escaped dataDir into parent %s: %s", home, leaked)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "constitution-keys", "keys.json")); err != nil {
		t.Fatalf("expected constitution-keys/keys.json inside dataDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "constitution-anchor.json")); err != nil {
		t.Fatalf("expected constitution-anchor.json inside dataDir: %v", err)
	}

	speechPatch := map[string]any{
		"speech": map[string]any{
			"providers": map[string]any{
				"gate_stt": map[string]any{
					"protocol":               speech.ProtocolOpenAIAudioCompat,
					"base_url":               sttStub.URL + "/v1",
					"stt_model":              "whisper-1",
					"auth":                   speech.AuthNone,
					"allow_private_endpoint": true,
				},
			},
		},
	}
	speechRev := getRev(baseURL1)
	speechApply := doE2EJSON(t, client, http.MethodPost, baseURL1+"/v1/app/config/apply", claimBody.Credential, appchannel.ConfigApplyRequest{
		BaseRevision: speechRev,
		Patch:        speechPatch,
		Reason:       "register local speech provider before backup",
		UnlockProof:  signConfigUnlockProofHTTP(t, client, baseURL1, claimBody.Credential, claimBody.DeviceID, ownerPriv, configcontrol.ActionConfigApply, speechRev, speechPatch),
	})
	if speechApply.Status != http.StatusOK {
		t.Fatalf("apply speech provider = %d body=%s", speechApply.Status, speechApply.Body)
	}

	backupDir := filepath.Join(t.TempDir(), "backup-wiring-gate")
	if _, err := storage.BackupV2(ctx, built1.db, backupDir, &storage.BackupOptions{
		Kind:              storage.BackupKindManual,
		DataRoot:          dataDir,
		KEKSource:         storage.BackupKEKSourceIdentity,
		SkipDiskPreflight: true,
	}); err != nil {
		t.Fatalf("storage.BackupV2: %v", err)
	}
	if _, err := os.Stat(filepath.Join(backupDir, "keys", "constitution-keys", "keys.json")); err != nil {
		t.Fatalf("backup missing keys/constitution-keys/keys.json: %v", err)
	}

	stop1()

	restoredHome := t.TempDir()
	restoredDataDir := filepath.Join(restoredHome, "data")
	if err := os.MkdirAll(restoredDataDir, 0o700); err != nil {
		t.Fatalf("mkdir restoredDataDir: %v", err)
	}
	restoredDBPath := filepath.Join(restoredDataDir, storage.LiveDatabaseFilename)
	if _, err := storage.Restore(ctx, backupDir, restoredDataDir, restoredDBPath, storage.RestoreOptions{Exact: true}); err != nil {
		t.Fatalf("storage.Restore(--exact): %v", err)
	}

	t.Setenv("HOME", restoredHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(restoredHome, "config"))
	t.Setenv("AURA_STORAGE_PATH", restoredDataDir)
	t.Setenv("AURA_BOOTSTRAP_LISTEN", reserveLoopbackAddr(t))
	t.Setenv("AURA_HEALTH_LISTEN", reserveLoopbackAddr(t))

	loaded2, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("restored appconfig.Load: %v", err)
	}
	overlayCleanup, err := applyStartupConfigOverlay(ctx, &loaded2, false)
	if err != nil {
		t.Fatalf("restored applyStartupConfigOverlay: %v", err)
	}
	t.Cleanup(overlayCleanup)
	loaded2.Config.Skills = nil
	loaded2.Config.Channels.App.ListenAddress = "127.0.0.1:0"
	loaded2.Config.Health.Listen = "127.0.0.1:0"

	_, addr2, stop2 := startLifecycleServer(t, &loaded2)
	defer stop2()
	baseURL2 := "http://" + addr2

	restoredSafety := doE2EJSON(t, client, http.MethodGet, baseURL2+"/v1/app/safety", claimBody.Credential, nil)
	if restoredSafety.Status != http.StatusOK || !strings.Contains(string(restoredSafety.Body), `"on":false`) {
		t.Fatalf("restored server locked or unhealthy: status=%d body=%s", restoredSafety.Status, restoredSafety.Body)
	}

	meetingsPatch := map[string]any{
		"meetings": map[string]any{
			"enabled":            true,
			"local_stt_provider": "gate_stt",
		},
	}
	rev2 := getRev(baseURL2)
	meetingsProof := signConfigUnlockProofHTTP(t, client, baseURL2, claimBody.Credential, claimBody.DeviceID, ownerPriv, configcontrol.ActionConfigApply, rev2, meetingsPatch)
	applyMtg := doE2EJSON(t, client, http.MethodPost, baseURL2+"/v1/app/config/apply", claimBody.Credential, appchannel.ConfigApplyRequest{
		BaseRevision: rev2,
		Patch:        meetingsPatch,
		Reason:       "enable meetings without restart",
		UnlockProof:  meetingsProof,
	})
	if applyMtg.Status != http.StatusOK {
		t.Fatalf("apply meetings patch = %d body=%s", applyMtg.Status, applyMtg.Body)
	}
	var mtgApplyOut appchannel.ConfigApplyResponse
	if err := json.Unmarshal(applyMtg.Body, &mtgApplyOut); err != nil {
		t.Fatalf("decode meetings apply: %v", err)
	}
	if len(mtgApplyOut.PendingRestartFields) != 0 {
		t.Fatalf("enabling meetings required restart: %v", mtgApplyOut.PendingRestartFields)
	}

	discResp := doE2EJSON(t, client, http.MethodGet, baseURL2+"/v1/app/meetings/disclosure?private=false&locale=en", claimBody.Credential, nil)
	if discResp.Status != http.StatusOK {
		t.Fatalf("GET disclosure = %d body=%s", discResp.Status, discResp.Body)
	}
	var disc struct {
		DisclosureHash string `json:"disclosure_hash"`
	}
	if err := json.Unmarshal(discResp.Body, &disc); err != nil || disc.DisclosureHash == "" {
		t.Fatalf("decode disclosure: %v body=%s", err, discResp.Body)
	}
	startMtg := doE2EJSON(t, client, http.MethodPost, baseURL2+"/v1/app/meetings", claimBody.Credential, map[string]any{
		"title":              "Gate Live Meeting",
		"capture_mode":       "local_device",
		"listener_kind":      "browser",
		"listener_device_id": claimBody.DeviceID,
		"consent": map[string]any{
			"jurisdiction_mode":     "all_party",
			"participants_notified": true,
			"all_party_confirmed":   true,
			"disclosure_method":     "verbal_room",
			"disclosure_hash":       disc.DisclosureHash,
			"disclosure_locale":     "en",
		},
	})
	if startMtg.Status != http.StatusCreated {
		t.Fatalf("POST /v1/app/meetings after live enable = %d body=%s", startMtg.Status, startMtg.Body)
	}
}
