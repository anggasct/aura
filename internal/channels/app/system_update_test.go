package appchannel_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/selfupdate"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
	"github.com/coder/websocket"
	"golang.org/x/crypto/blake2b"
)

type testMinisignKey struct {
	keyID  [8]byte
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
	pubB64 string
}

func newTestMinisignKey(t *testing.T) testMinisignKey {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate minisign key: %v", err)
	}
	var keyID [8]byte
	if _, err := rand.Read(keyID[:]); err != nil {
		t.Fatalf("generate key id: %v", err)
	}
	rawPub := make([]byte, 0, 2+8+32)
	rawPub = append(rawPub, 'E', 'd')
	rawPub = append(rawPub, keyID[:]...)
	rawPub = append(rawPub, pub...)
	return testMinisignKey{
		keyID:  keyID,
		pub:    pub,
		priv:   priv,
		pubB64: base64.StdEncoding.EncodeToString(rawPub),
	}
}

func (k testMinisignKey) sign(t *testing.T, data []byte, trustedComment string) string {
	t.Helper()
	prehash := blake2b.Sum512(data)
	sig := ed25519.Sign(k.priv, prehash[:])
	sigLineRaw := make([]byte, 0, 2+8+64)
	sigLineRaw = append(sigLineRaw, 'E', 'D')
	sigLineRaw = append(sigLineRaw, k.keyID[:]...)
	sigLineRaw = append(sigLineRaw, sig...)

	globalMsg := append(append([]byte(nil), sig...), []byte(trustedComment)...)
	globalSig := ed25519.Sign(k.priv, globalMsg)
	return fmt.Sprintf(
		"untrusted comment: signature from test key\n%s\ntrusted comment: %s\n%s\n",
		base64.StdEncoding.EncodeToString(sigLineRaw),
		trustedComment,
		base64.StdEncoding.EncodeToString(globalSig),
	)
}

func buildTestTarGz(t *testing.T, content []byte) (archive []byte, shaHex string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name: "aura",
		Mode: 0o755,
		Size: int64(len(content)),
	}); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

type fakeLifecycleService struct {
	mu            sync.Mutex
	watchdogUnits []string
	watchdogCh    chan string
	spawnErr      error
}

func (f *fakeLifecycleService) IsActive(_ context.Context, _ string) (bool, error) { return true, nil }
func (f *fakeLifecycleService) Restart(_ context.Context, _ string) error          { return nil }
func (f *fakeLifecycleService) WaitReady(_ context.Context, _ string, _ time.Duration) error {
	return nil
}
func (f *fakeLifecycleService) Stop(_ context.Context, _ string) error { return nil }
func (f *fakeLifecycleService) WaitInactive(_ context.Context, _ string, _ time.Duration) error {
	return nil
}
func (f *fakeLifecycleService) ResetFailed(_ context.Context, _ string) error { return nil }
func (f *fakeLifecycleService) Start(_ context.Context, _ string) error       { return nil }
func (f *fakeLifecycleService) WaitReadyMatch(_ context.Context, _ string, _ time.Duration, _, _ string) (health.ProbeBody, error) {
	return health.ProbeBody{Version: "v0.5.0", Commit: "bbbb2222"}, nil
}
func (f *fakeLifecycleService) SpawnWatchdog(_ context.Context, unitName, _, _ string) error {
	f.mu.Lock()
	if f.spawnErr != nil {
		err := f.spawnErr
		f.mu.Unlock()
		return err
	}
	f.watchdogUnits = append(f.watchdogUnits, unitName)
	ch := f.watchdogCh
	f.mu.Unlock()
	if ch != nil {
		select {
		case ch <- unitName:
		default:
		}
	}
	return nil
}

type fakeBinaryVerifier struct {
	mu    sync.Mutex
	metas map[string]selfupdate.BuildMeta
	def   selfupdate.BuildMeta
}

func (v *fakeBinaryVerifier) Verify(_ context.Context, binaryPath string) (selfupdate.BuildMeta, error) {
	raw, err := os.ReadFile(binaryPath)
	if err != nil {
		return selfupdate.BuildMeta{}, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if meta, ok := v.metas[string(raw)]; ok {
		return meta, nil
	}
	return v.def, nil
}

type testSystemUpdateAdapter struct {
	jobMgr *selfupdate.JobManager
	store  *configcontrol.Store
}

func (a *testSystemUpdateAdapter) HostingStatus(ctx context.Context) selfupdate.HostingStatus {
	return a.jobMgr.HostingStatus(ctx)
}
func (a *testSystemUpdateAdapter) Check(ctx context.Context, req *selfupdate.CheckRequest) (selfupdate.CheckResult, error) {
	return a.jobMgr.Check(ctx, req)
}
func (a *testSystemUpdateAdapter) AvailableBackups(ctx context.Context) []selfupdate.BackupInfo {
	return a.jobMgr.AvailableBackups(ctx)
}
func (a *testSystemUpdateAdapter) IssueChallenge(ctx context.Context, dev *appdevice.Device, action, targetVersion, targetSHA256 string) (*configcontrol.SystemUpdateChallenge, error) {
	return a.store.IssueSystemUpdateChallenge(ctx, dev.ID, dev.OwnerID, action, targetVersion, targetSHA256)
}
func (a *testSystemUpdateAdapter) VerifyAndConsumeChallenge(ctx context.Context, dev *appdevice.Device, action, targetVersion, targetSHA256 string, proof *configcontrol.UnlockProof) error {
	return a.store.VerifyAndConsumeSystemUpdateChallenge(ctx, dev, action, targetVersion, targetSHA256, proof)
}
func (a *testSystemUpdateAdapter) StartApply(ctx context.Context, req *selfupdate.ApplyJobRequest) (selfupdate.JobState, error) {
	return a.jobMgr.StartApply(ctx, req)
}
func (a *testSystemUpdateAdapter) StartRollback(ctx context.Context, req *selfupdate.RollbackJobRequest) (selfupdate.JobState, error) {
	return a.jobMgr.StartRollback(ctx, req)
}
func (a *testSystemUpdateAdapter) ReadStatus(_ context.Context) (selfupdate.JobState, error) {
	return a.jobMgr.ReadStatus()
}

type systemUpdateTestRig struct {
	server         *httptest.Server
	db             *sql.DB
	appStore       *appdevice.Store
	resolver       *durablesqlite.ApprovalResolver
	configStore    *configcontrol.Store
	jobMgr         *selfupdate.JobManager
	hub            *turn.SessionHub
	storagePath    string
	binaryPath     string
	backupSHA      string
	releaseTag     string
	releaseVer     string
	releaseSHA     string
	releaseFetches *atomic.Int32
	hostingMu      sync.Mutex
	hosting        selfupdate.HostingStatus
	badSig         atomic.Bool
	shiftArchive   atomic.Bool
	downgrade      atomic.Bool
	badProfile     atomic.Bool
	downloadGateMu sync.Mutex
	downloadGate   chan struct{}
	clockMu        sync.Mutex
	now            time.Time
	svc            *fakeLifecycleService
}

func (r *systemUpdateTestRig) setDownloadGate(ch chan struct{}) {
	r.downloadGateMu.Lock()
	r.downloadGate = ch
	r.downloadGateMu.Unlock()
}

func (r *systemUpdateTestRig) waitDownloadGate(ctx context.Context) {
	r.downloadGateMu.Lock()
	ch := r.downloadGate
	r.downloadGateMu.Unlock()
	if ch == nil {
		return
	}
	select {
	case <-ch:
	case <-ctx.Done():
	}
}

func (r *systemUpdateTestRig) setHosting(st selfupdate.HostingStatus) {
	r.hostingMu.Lock()
	r.hosting = st
	r.hostingMu.Unlock()
}

func (r *systemUpdateTestRig) getHosting() selfupdate.HostingStatus {
	r.hostingMu.Lock()
	defer r.hostingMu.Unlock()
	return r.hosting
}

func (r *systemUpdateTestRig) pairDevice(t *testing.T, caps []string) (deviceID, token string, priv ed25519.PrivateKey) {
	t.Helper()
	ctx := t.Context()
	setupCode, _, err := r.appStore.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	reqBody, err := json.Marshal(map[string]any{
		"setup_code":             setupCode,
		"device_name":            "Owner Phone",
		"platform":               appdevice.PlatformAndroid,
		"public_key_alg":         appdevice.KeyAlgEd25519,
		"public_key_b64":         base64.StdEncoding.EncodeToString(pub),
		"requested_capabilities": caps,
		"match":                  1,
	})
	if err != nil {
		t.Fatalf("marshal pair redeem: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.server.URL+"/v1/app/pair/redeem", bytes.NewReader(reqBody))
	if err != nil {
		t.Fatalf("new pair redeem req: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("pair redeem: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("pair redeem status=%d body=%s", resp.StatusCode, string(raw))
	}
	var redeemed struct {
		RequestID string `json:"request_id"`
		PollToken string `json:"poll_token"`
	}
	if err := json.Unmarshal(raw, &redeemed); err != nil {
		t.Fatalf("decode redeem: %v", err)
	}
	cards, err := r.resolver.Store().ListOpenCards(ctx, "", 20)
	if err != nil {
		t.Fatalf("ListOpenCards: %v", err)
	}
	var pairCard *durable.ApprovalCard
	for i := range cards {
		if cards[i].TurnID == redeemed.RequestID {
			pairCard = &cards[i]
			break
		}
	}
	if pairCard == nil {
		t.Fatalf("pairing card for %s not found", redeemed.RequestID)
	}
	if _, err := r.resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         pairCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         durable.ApprovalChannelDiscord,
		Actor:           principal.OwnerID,
		ArgumentsDigest: pairCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("approve pairing card: %v", err)
	}
	stReq, err := http.NewRequestWithContext(ctx, http.MethodGet, r.server.URL+"/v1/app/pair/status/"+redeemed.RequestID, http.NoBody)
	if err != nil {
		t.Fatalf("new pair status req: %v", err)
	}
	stReq.Header.Set("Authorization", "Bearer "+redeemed.PollToken)
	stResp, err := http.DefaultClient.Do(stReq)
	if err != nil {
		t.Fatalf("pair status: %v", err)
	}
	stRaw, _ := io.ReadAll(stResp.Body)
	_ = stResp.Body.Close()
	if stResp.StatusCode != http.StatusOK {
		t.Fatalf("pair status=%d body=%s", stResp.StatusCode, string(stRaw))
	}
	var claimed appdevice.PairingStatusResult
	if err := json.Unmarshal(stRaw, &claimed); err != nil {
		t.Fatalf("decode pair status: %v", err)
	}
	return claimed.DeviceID, claimed.Credential, priv
}

func newSystemUpdateTestRig(t *testing.T) *systemUpdateTestRig {
	t.Helper()
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, storage.LiveDatabaseFilename)
	sqlitetest.Seed(t, dbPath, workspace.Schema(), turnstore.Schema(), durablesqlite.Schema(), storage.Schema(), appdevice.Schema(), configcontrol.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	approvalStore := durablesqlite.NewApprovalCardStore(db)
	appStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: approvalStore,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		UnlockVerifier: appStore,
		SettlementHook: appStore,
	})
	hub := turn.NewSessionHub(turn.SessionHubOptions{})

	binDir := filepath.Join(tmpDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin: %v", err)
	}
	binPath := filepath.Join(binDir, "aura")
	if err := os.WriteFile(binPath, []byte("aura-bin-v0.4.0"), 0o755); err != nil {
		t.Fatalf("write current bin: %v", err)
	}
	backupContent := []byte("aura-bin-v0.3.0")
	backupSum := sha256.Sum256(backupContent)
	backupSHA := hex.EncodeToString(backupSum[:])
	backupPath := fmt.Sprintf("%s.bak.%s", binPath, backupSHA[:12])
	if err := os.WriteFile(backupPath, backupContent, 0o755); err != nil {
		t.Fatalf("write backup bin: %v", err)
	}

	msKey := newTestMinisignKey(t)
	newBinBytes := []byte("aura-bin-v0.5.0")
	archiveV5, shaV5 := buildTestTarGz(t, newBinBytes)
	shiftedBytes := []byte("aura-bin-v0.5.0-shifted")
	archiveShifted, shaShifted := buildTestTarGz(t, shiftedBytes)
	downgradeBytes := []byte("aura-bin-v0.2.0")
	archiveDowngrade, shaDowngrade := buildTestTarGz(t, downgradeBytes)
	badProfileBytes := []byte("aura-bin-v0.5.0-core")
	archiveBadProfile, shaBadProfile := buildTestTarGz(t, badProfileBytes)

	assetName := fmt.Sprintf("aura-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	var fetches atomic.Int32
	rig := &systemUpdateTestRig{
		db:             db,
		appStore:       appStore,
		resolver:       resolver,
		hub:            hub,
		storagePath:    tmpDir,
		binaryPath:     binPath,
		backupSHA:      backupSHA,
		releaseTag:     "v0.5.0",
		releaseVer:     "v0.5.0",
		releaseSHA:     shaV5,
		releaseFetches: &fetches,
		hosting: selfupdate.HostingStatus{
			Mode:            selfupdate.HostingModeSystemdBinary,
			UpdateSupported: true,
		},
		now: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC),
		svc: &fakeLifecycleService{watchdogCh: make(chan string, 8)},
	}

	var ghServer *httptest.Server
	ghServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/anggasct/aura/releases/latest", "/repos/anggasct/aura/releases/tags/v0.5.0":
			fetches.Add(1)
			tag := "v0.5.0"
			ver := "v0.5.0"
			etag := `"etag-v0.5.0"`
			switch {
			case rig.downgrade.Load():
				tag = "v0.2.0"
				ver = "v0.2.0"
				etag = `"etag-v0.2.0"`
			case rig.shiftArchive.Load():
				etag = `"etag-shifted"`
			case rig.badProfile.Load():
				etag = `"etag-badprofile"`
			}
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":         tag,
				"target_commitish": "bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222",
				"body":             "Release " + ver + " notes",
				"published_at":     "2026-12-24T09:00:00Z",
				"assets": []map[string]any{
					{"name": assetName, "browser_download_url": ghServer.URL + "/download/" + assetName},
					{"name": "SHA256SUMS.txt", "browser_download_url": ghServer.URL + "/download/SHA256SUMS.txt"},
					{"name": "SHA256SUMS.txt.minisig", "browser_download_url": ghServer.URL + "/download/SHA256SUMS.txt.minisig"},
				},
			})
		case "/download/SHA256SUMS.txt":
			hash := shaV5
			switch {
			case rig.shiftArchive.Load():
				hash = shaShifted
			case rig.downgrade.Load():
				hash = shaDowngrade
			case rig.badProfile.Load():
				hash = shaBadProfile
			}
			_, _ = fmt.Fprintf(w, "%s  %s\n", hash, assetName)
		case "/download/SHA256SUMS.txt.minisig":
			hash := shaV5
			tag := "v0.5.0"
			ver := "v0.5.0"
			switch {
			case rig.shiftArchive.Load():
				hash = shaShifted
			case rig.downgrade.Load():
				hash = shaDowngrade
				tag = "v0.2.0"
				ver = "v0.2.0"
			case rig.badProfile.Load():
				hash = shaBadProfile
			}
			checksums := fmt.Sprintf("%s  %s\n", hash, assetName)
			tc := fmt.Sprintf("aura-release-v1 repo=anggasct/aura tag=%s version=%s commit=bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222 profile=native-linux timestamp=1800000000", tag, ver)
			sig := msKey.sign(t, []byte(checksums), tc)
			if rig.badSig.Load() {
				sig = "untrusted comment: bad\nINVALID\ntrusted comment: bad\nINVALID\n"
			}
			_, _ = w.Write([]byte(sig))
		case "/download/" + assetName:
			rig.waitDownloadGate(r.Context())
			switch {
			case rig.shiftArchive.Load():
				_, _ = w.Write(archiveShifted)
			case rig.downgrade.Load():
				_, _ = w.Write(archiveDowngrade)
			case rig.badProfile.Load():
				_, _ = w.Write(archiveBadProfile)
			default:
				_, _ = w.Write(archiveV5)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ghServer.Close)

	nowFn := func() time.Time {
		rig.clockMu.Lock()
		defer rig.clockMu.Unlock()
		return rig.now
	}

	configStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{
		Clock: nowFn,
		WebAuthn: &configcontrol.WebAuthnOptions{
			RPID:    "aura.example.com",
			Origins: []string{"https://aura.example.com"},
		},
	})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	rig.configStore = configStore

	verifier := &fakeBinaryVerifier{
		metas: map[string]selfupdate.BuildMeta{
			string(backupContent):   {Version: "v0.3.0", Commit: "00003333", Profile: "native-linux"},
			string(newBinBytes):     {Version: "v0.5.0", Commit: "bbbb2222", Profile: "native-linux"},
			string(shiftedBytes):    {Version: "v0.5.0", Commit: "bbbb2222", Profile: "native-linux"},
			string(downgradeBytes):  {Version: "v0.2.0", Commit: "00002222", Profile: "native-linux"},
			string(badProfileBytes): {Version: "v0.5.0", Commit: "bbbb2222", Profile: "core"},
		},
		def: selfupdate.BuildMeta{Version: "v0.4.0", Commit: "aaaa1111", Profile: "native-linux"},
	}

	updater, err := selfupdate.New(&selfupdate.Deps{
		APIBaseURL:      ghServer.URL,
		PinnedPublicKey: msKey.pubB64,
		Verifier:        verifier,
		BinaryPath:      binPath,
		GOOS:            runtime.GOOS,
		GOARCH:          runtime.GOARCH,
		Current: selfupdate.BuildMeta{
			Version:  "v0.4.0",
			Commit:   "aaaa1111",
			Built:    "2026-12-20T00:00:00Z",
			Platform: runtime.GOOS + "/" + runtime.GOARCH,
			Profile:  "native-linux",
		},
		Now: nowFn,
	})
	if err != nil {
		t.Fatalf("selfupdate.New: %v", err)
	}

	jobMgr, err := selfupdate.NewJobManager(&selfupdate.JobManagerDeps{
		Updater:      updater,
		DB:           db,
		StoragePath:  tmpDir,
		ServiceName:  "aura.service",
		ProbeURL:     "http://127.0.0.1:8281/readyz",
		Service:      rig.svc,
		Now:          nowFn,
		HostingCheck: func(context.Context) selfupdate.HostingStatus { return rig.getHosting() },
		OnProgress: func(_ context.Context, evt selfupdate.JobProgressEvent) {
			appchannel.PublishSystemUpdateProgress(hub, principal.OwnerID, &evt)
		},
		OnComplete: func(_ context.Context, state selfupdate.JobState) {
			appchannel.PublishSystemUpdateCompleted(hub, principal.OwnerID, "v0.4.0", &state)
		},
	})
	if err != nil {
		t.Fatalf("NewJobManager: %v", err)
	}
	rig.jobMgr = jobMgr
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = jobMgr.Close(closeCtx)
	})

	cfg := appchannel.Default()
	cfg.Enabled = true
	cfg.PublicBaseURL = "https://aura.example.com"
	cfg.MaxWSPerDevice = 2

	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:       &cfg,
		Identity:     identity,
		Store:        appStore,
		Hub:          hub,
		Clock:        nowFn,
		WebAuthn:     configStore,
		SystemUpdate: &testSystemUpdateAdapter{jobMgr: jobMgr, store: configStore},
		RuntimeMeta: &compatStubRuntimeMeta{
			meta: appchannel.ServerRuntimeMeta{
				Profile:       "native-linux",
				ServerVersion: "v0.4.0",
				ServerCommit:  "aaaa1111",
				ServerBuilt:   "2026-12-20T00:00:00Z",
			},
		},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	rig.server = srv
	return rig
}

func doUpdateJSON(t *testing.T, method, targetURL, bearer string, body any, headers map[string]string) (status int, rawBody []byte) {
	t.Helper()
	var rdr io.Reader = http.NoBody
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, targetURL, rdr)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("http %s %s: %v", method, targetURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, raw
}

func issueAndSignUpdateProof(t *testing.T, rig *systemUpdateTestRig, token, devID string, priv ed25519.PrivateKey, action, version, sha string) *configcontrol.UnlockProof {
	t.Helper()
	st, raw := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/challenge", token, map[string]any{
		"action":         action,
		"target_version": version,
		"sha256":         sha,
	}, nil)
	if st != http.StatusOK {
		t.Fatalf("challenge status = %d, body = %s", st, string(raw))
	}
	var ch configcontrol.SystemUpdateChallenge
	if err := json.Unmarshal(raw, &ch); err != nil {
		t.Fatalf("decode challenge: %v", err)
	}
	if ch.Domain != configcontrol.SystemUpdateDomain {
		t.Fatalf("challenge domain = %q, want %q", ch.Domain, configcontrol.SystemUpdateDomain)
	}
	msg, err := configcontrol.BuildSystemUpdateMessage(devID, ch.Nonce, action, version, sha)
	if err != nil {
		t.Fatalf("BuildSystemUpdateMessage: %v", err)
	}
	return &configcontrol.UnlockProof{
		Nonce:     ch.Nonce,
		SigFormat: appdevice.SigFormatEd25519,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)),
	}
}

func TestSystemUpdateCheckCachingRateLimitAndHostingModes(t *testing.T) {
	t.Parallel()
	rig := newSystemUpdateTestRig(t)
	_, chatOnlyToken, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	_, adminToken, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})

	if st, _ := doUpdateJSON(t, http.MethodGet, rig.server.URL+"/v1/app/system/update/check", chatOnlyToken, nil, nil); st != http.StatusForbidden {
		t.Fatalf("chat-only device check status = %d, want 403", st)
	}

	st, raw := doUpdateJSON(t, http.MethodGet, rig.server.URL+"/v1/app/system/update/check", adminToken, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("check status = %d, body = %s", st, string(raw))
	}
	var checked appchannel.SystemUpdateCheckResponse
	if err := json.Unmarshal(raw, &checked); err != nil {
		t.Fatalf("decode check: %v", err)
	}
	if !checked.UpdateAvailable || !checked.SignatureVerified || checked.LatestVersion != "v0.5.0" || checked.SHA256 != rig.releaseSHA {
		t.Fatalf("unexpected check response: %+v", checked)
	}
	if !checked.RollbackAvailable || checked.RollbackTargetVersion != "v0.3.0" || checked.RollbackTargetSHA256 != rig.backupSHA || len(checked.AvailableBackups) != 1 {
		t.Fatalf("unexpected backup summary in check response: %+v", checked)
	}

	st2, _ := doUpdateJSON(t, http.MethodGet, rig.server.URL+"/v1/app/system/update/check", adminToken, nil, nil)
	if st2 != http.StatusOK {
		t.Fatalf("cached check status = %d", st2)
	}
	if got := rig.releaseFetches.Load(); got != 1 {
		t.Fatalf("expected 5-min cache hit (1 upstream fetch), got %d", got)
	}

	stRefresh1, _ := doUpdateJSON(t, http.MethodGet, rig.server.URL+"/v1/app/system/update/check?refresh=true", adminToken, nil, nil)
	stRefresh2, _ := doUpdateJSON(t, http.MethodGet, rig.server.URL+"/v1/app/system/update/check?refresh=true", adminToken, nil, nil)
	if stRefresh1 != http.StatusOK || stRefresh2 != http.StatusOK {
		t.Fatalf("refresh statuses = %d, %d", stRefresh1, stRefresh2)
	}
	if got := rig.releaseFetches.Load(); got != 2 {
		t.Fatalf("expected second refresh within 30s throttled (2 fetches total), got %d", got)
	}

	rig.setHosting(selfupdate.HostingStatus{
		Mode:            selfupdate.HostingModeDesktopSidecar,
		UpdateSupported: false,
		Guidance:        "Use Aura Desktop updater.",
	})
	stSidecar, rawSidecar := doUpdateJSON(t, http.MethodGet, rig.server.URL+"/v1/app/system/update/check", adminToken, nil, nil)
	if stSidecar != http.StatusOK {
		t.Fatalf("desktop_sidecar read-only check status = %d, want 200", stSidecar)
	}
	var sidecarCheck appchannel.SystemUpdateCheckResponse
	if err := json.Unmarshal(rawSidecar, &sidecarCheck); err != nil {
		t.Fatalf("decode sidecar check: %v", err)
	}
	if sidecarCheck.UpdateMode != string(selfupdate.HostingModeDesktopSidecar) || sidecarCheck.UpdateSupported {
		t.Fatalf("unexpected sidecar check: %+v", sidecarCheck)
	}

	stChal, rawChal := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/challenge", adminToken, map[string]any{
		"action":         "apply",
		"target_version": "v0.5.0",
		"sha256":         rig.releaseSHA,
	}, nil)
	if stChal != http.StatusConflict || !strings.Contains(string(rawChal), string(selfupdate.ErrorCodeModeUnsupported)) {
		t.Fatalf("desktop_sidecar challenge got %d %s, want 409 selfupdate_mode_unsupported", stChal, string(rawChal))
	}

	stApply, rawApply := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", adminToken, map[string]any{
		"target_version": "v0.5.0",
		"sha256":         rig.releaseSHA,
	}, map[string]string{"Idempotency-Key": "k-sidecar"})
	if stApply != http.StatusConflict || !strings.Contains(string(rawApply), string(selfupdate.ErrorCodeModeUnsupported)) {
		t.Fatalf("desktop_sidecar apply got %d %s, want 409 selfupdate_mode_unsupported", stApply, string(rawApply))
	}

	for range 5 {
		_, _ = doUpdateJSON(t, http.MethodGet, rig.server.URL+"/v1/app/system/update/check", adminToken, nil, nil)
	}
	stRate, rawRate := doUpdateJSON(t, http.MethodGet, rig.server.URL+"/v1/app/system/update/check", adminToken, nil, nil)
	if stRate != http.StatusTooManyRequests || !strings.Contains(string(rawRate), string(appchannel.ErrorCodeRateLimited)) {
		t.Fatalf("11th check in 1 min got %d %s, want 429 rate_limited", stRate, string(rawRate))
	}
}

func TestSystemUpdateApplyAuthValidationDomainIsolationAndErrors(t *testing.T) {
	t.Parallel()
	rig := newSystemUpdateTestRig(t)
	devID, token, priv := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})

	stNoProof, rawNoProof := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", token, map[string]any{
		"target_version": "v0.5.0",
		"sha256":         rig.releaseSHA,
	}, map[string]string{"Idempotency-Key": "k-no-proof"})
	if stNoProof != http.StatusForbidden || !strings.Contains(string(rawNoProof), string(configcontrol.ErrorCodeUnlockRequired)) {
		t.Fatalf("missing proof got %d %s, want 403 config_unlock_required", stNoProof, string(rawNoProof))
	}

	cfgCh, err := rig.configStore.IssueChallenge(t.Context(), devID, principal.OwnerID, configcontrol.ActionSystemRestart, 0, rig.releaseSHA)
	if err != nil {
		t.Fatalf("IssueChallenge config: %v", err)
	}
	cfgMsg, err := configcontrol.BuildConfigApplyMessage(devID, cfgCh.Nonce, 0, rig.releaseSHA)
	if err != nil {
		t.Fatalf("BuildConfigApplyMessage: %v", err)
	}
	cfgProof := &configcontrol.UnlockProof{
		Nonce:     cfgCh.Nonce,
		SigFormat: appdevice.SigFormatEd25519,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, cfgMsg)),
	}
	stCross, rawCross := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", token, map[string]any{
		"target_version": "v0.5.0",
		"sha256":         rig.releaseSHA,
		"unlock_proof":   cfgProof,
	}, map[string]string{"Idempotency-Key": "k-cross-domain"})
	if stCross != http.StatusForbidden || !strings.Contains(string(rawCross), string(configcontrol.ErrorCodeUnlockInvalid)) {
		t.Fatalf("cross-domain config proof got %d %s, want 403 config_unlock_invalid", stCross, string(rawCross))
	}

	proofNoIdemp := issueAndSignUpdateProof(t, rig, token, devID, priv, "apply", "v0.5.0", rig.releaseSHA)
	stNoIdemp, rawNoIdemp := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", token, map[string]any{
		"target_version": "v0.5.0",
		"sha256":         rig.releaseSHA,
		"unlock_proof":   proofNoIdemp,
	}, nil)
	if stNoIdemp != http.StatusBadRequest {
		t.Fatalf("missing Idempotency-Key got %d %s, want 400", stNoIdemp, string(rawNoIdemp))
	}

	rig.badSig.Store(true)
	proofBadSig := issueAndSignUpdateProof(t, rig, token, devID, priv, "apply", "v0.5.0", rig.releaseSHA)
	stBadSig, rawBadSig := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", token, map[string]any{
		"target_version": "v0.5.0",
		"sha256":         rig.releaseSHA,
		"unlock_proof":   proofBadSig,
	}, map[string]string{"Idempotency-Key": "k-badsig"})
	rig.badSig.Store(false)
	if stBadSig != http.StatusBadGateway || !strings.Contains(string(rawBadSig), string(selfupdate.ErrorCodeSignatureInvalid)) {
		t.Fatalf("bad minisign got %d %s, want 502 selfupdate_signature_invalid", stBadSig, string(rawBadSig))
	}

	rig.shiftArchive.Store(true)
	proofShift := issueAndSignUpdateProof(t, rig, token, devID, priv, "apply", "v0.5.0", rig.releaseSHA)
	stShift, rawShift := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", token, map[string]any{
		"target_version": "v0.5.0",
		"sha256":         rig.releaseSHA,
		"unlock_proof":   proofShift,
	}, map[string]string{"Idempotency-Key": "k-shift"})
	rig.shiftArchive.Store(false)
	if stShift != http.StatusConflict || !strings.Contains(string(rawShift), string(selfupdate.ErrorCodeTargetChanged)) {
		t.Fatalf("shifted archive got %d %s, want 409 selfupdate_target_changed", stShift, string(rawShift))
	}

	rig.downgrade.Store(true)
	proofDown := issueAndSignUpdateProof(t, rig, token, devID, priv, "apply", "v0.2.0", rig.releaseSHA)
	stDown, rawDown := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", token, map[string]any{
		"target_version": "v0.2.0",
		"sha256":         rig.releaseSHA,
		"unlock_proof":   proofDown,
	}, map[string]string{"Idempotency-Key": "k-downgrade"})
	rig.downgrade.Store(false)
	if stDown != http.StatusBadRequest || !strings.Contains(string(rawDown), string(selfupdate.ErrorCodeDowngradeRejected)) {
		t.Fatalf("downgrade apply got %d %s, want 400 selfupdate_downgrade_rejected", stDown, string(rawDown))
	}

	rig.badProfile.Store(true)
	_, shaBadProf := buildTestTarGz(t, []byte("aura-bin-v0.5.0-core"))
	sub := rig.hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	defer sub.Close()
	proofProf := issueAndSignUpdateProof(t, rig, token, devID, priv, "apply", "v0.5.0", shaBadProf)
	stProf, rawProf := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", token, map[string]any{
		"target_version": "v0.5.0",
		"sha256":         shaBadProf,
		"unlock_proof":   proofProf,
	}, map[string]string{"Idempotency-Key": "k-badprofile"})
	if stProf != http.StatusAccepted {
		t.Fatalf("profile mismatch apply got %d %s, want 202 Accepted", stProf, string(rawProf))
	}
	sawFailed := false
	failTimer := time.NewTimer(5 * time.Second)
	defer failTimer.Stop()
	for !sawFailed {
		select {
		case fr := <-sub.Frames():
			if fr.Stream == turn.HubStreamSystem && fr.Type == "system.update.completed" {
				var c appchannel.SystemUpdateCompletedPayload
				if json.Unmarshal(fr.Payload, &c) == nil && c.State == "failed" && c.FailureCode == string(selfupdate.ErrorCodeProfileMismatch) {
					sawFailed = true
				}
			}
		case <-failTimer.C:
			t.Fatal("timed out waiting for background profile mismatch failure event")
		}
	}
	rig.badProfile.Store(false)
}

func TestSystemUpdateApplyProgressWSIdempotencyStatusAndRollback(t *testing.T) {
	t.Parallel()
	rig := newSystemUpdateTestRig(t)
	devID, token, priv := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})

	stIdle, rawIdle := doUpdateJSON(t, http.MethodGet, rig.server.URL+"/v1/app/system/update/status", token, nil, nil)
	if stIdle != http.StatusOK {
		t.Fatalf("idle status = %d %s", stIdle, string(rawIdle))
	}
	var idleResp appchannel.SystemUpdateStatusResponse
	if err := json.Unmarshal(rawIdle, &idleResp); err != nil {
		t.Fatalf("decode idle status: %v", err)
	}
	if idleResp.State != string(selfupdate.JobPhaseIdle) || !idleResp.RollbackAvailable || idleResp.RollbackTargetSHA256 != rig.backupSHA {
		t.Fatalf("unexpected idle status: %+v", idleResp)
	}

	wsURL := "ws" + strings.TrimPrefix(rig.server.URL, "http") + "/v1/app/realtime"
	wsCtx, wsCancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer wsCancel()
	conn, resp, err := websocket.Dial(wsCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "done") }()
	awaitSubscribed(t, conn)

	framesCh := make(chan turn.HubFrame, 32)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			_, data, readErr := conn.Read(wsCtx)
			if readErr != nil {
				return
			}
			var fr turn.HubFrame
			if json.Unmarshal(data, &fr) == nil {
				select {
				case framesCh <- fr:
				case <-wsCtx.Done():
					return
				}
			}
		}
	}()

	gate := make(chan struct{})
	rig.setDownloadGate(gate)

	proof := issueAndSignUpdateProof(t, rig, token, devID, priv, "apply", "v0.5.0", rig.releaseSHA)
	reqCtx, reqCancel := context.WithCancel(t.Context())
	reqBodyRaw, err := json.Marshal(map[string]any{
		"target_version": "v0.5.0",
		"target_tag":     "v0.5.0",
		"sha256":         rig.releaseSHA,
		"unlock_proof":   proof,
	})
	if err != nil {
		t.Fatalf("marshal apply req: %v", err)
	}
	applyReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", bytes.NewReader(reqBodyRaw))
	if err != nil {
		t.Fatalf("new apply req: %v", err)
	}
	applyReq.Header.Set("Content-Type", "application/json")
	applyReq.Header.Set("Authorization", "Bearer "+token)
	applyReq.Header.Set("Idempotency-Key", "apply-idem-1")
	applyResp, err := http.DefaultClient.Do(applyReq)
	if err != nil {
		t.Fatalf("do apply req: %v", err)
	}
	rawApply, _ := io.ReadAll(applyResp.Body)
	_ = applyResp.Body.Close()
	if applyResp.StatusCode != http.StatusAccepted {
		t.Fatalf("apply status = %d, body = %s", applyResp.StatusCode, string(rawApply))
	}
	var accepted appchannel.SystemUpdateJobAcceptedResponse
	if err := json.Unmarshal(rawApply, &accepted); err != nil {
		t.Fatalf("decode accepted: %v", err)
	}
	if accepted.JobID == "" || accepted.Action != "apply" || accepted.State != string(selfupdate.JobPhaseDownloading) {
		t.Fatalf("expected immediate 202 with state downloading, got %+v", accepted)
	}

	reqCancel()
	close(gate)

	select {
	case <-rig.svc.watchdogCh:
	case <-time.After(30 * time.Second):
		t.Fatal("background apply did not complete after HTTP request context cancelled")
	}

	stRetry, rawRetry := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", token, map[string]any{
		"target_version": "v0.5.0",
		"target_tag":     "v0.5.0",
		"sha256":         rig.releaseSHA,
		"unlock_proof":   proof,
	}, map[string]string{"Idempotency-Key": "apply-idem-1"})
	if stRetry != http.StatusAccepted {
		t.Fatalf("idempotent retry status = %d, body = %s", stRetry, string(rawRetry))
	}
	var retried appchannel.SystemUpdateJobAcceptedResponse
	if err := json.Unmarshal(rawRetry, &retried); err != nil {
		t.Fatalf("decode retry: %v", err)
	}
	if retried.JobID != accepted.JobID {
		t.Fatalf("idempotent retry returned job_id %q, want %q", retried.JobID, accepted.JobID)
	}

	fabricatedNonce := strings.Repeat("9", 64)
	fabMsg, err := configcontrol.BuildSystemUpdateMessage(devID, fabricatedNonce, "apply", "v0.5.0", rig.releaseSHA)
	if err != nil {
		t.Fatalf("BuildSystemUpdateMessage fabricated: %v", err)
	}
	fabProof := &configcontrol.UnlockProof{
		Nonce:     fabricatedNonce,
		SigFormat: appdevice.SigFormatEd25519,
		Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, fabMsg)),
	}
	stFab, rawFab := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", token, map[string]any{
		"target_version": "v0.5.0",
		"target_tag":     "v0.5.0",
		"sha256":         rig.releaseSHA,
		"unlock_proof":   fabProof,
	}, map[string]string{"Idempotency-Key": "apply-idem-1"})
	if stFab != http.StatusForbidden || !strings.Contains(string(rawFab), string(configcontrol.ErrorCodeUnlockInvalid)) {
		t.Fatalf("fabricated unissued nonce retry got %d %s, want 403 config_unlock_invalid", stFab, string(rawFab))
	}

	_, otherToken, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})
	stCrossDev, rawCrossDev := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", otherToken, map[string]any{
		"target_version": "v0.5.0",
		"target_tag":     "v0.5.0",
		"sha256":         rig.releaseSHA,
		"unlock_proof":   proof,
	}, map[string]string{"Idempotency-Key": "apply-idem-1"})
	if stCrossDev != http.StatusForbidden || !strings.Contains(string(rawCrossDev), string(configcontrol.ErrorCodeUnlockInvalid)) {
		t.Fatalf("cross-device idempotency retry got %d %s, want 403 config_unlock_invalid", stCrossDev, string(rawCrossDev))
	}

	stReplay, rawReplay := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", token, map[string]any{
		"target_version": "v0.5.0",
		"target_tag":     "v0.5.0",
		"sha256":         rig.releaseSHA,
		"unlock_proof":   proof,
	}, map[string]string{"Idempotency-Key": "apply-idem-new-replay"})
	if stReplay != http.StatusForbidden || !strings.Contains(string(rawReplay), string(configcontrol.ErrorCodeUnlockInvalid)) {
		t.Fatalf("replayed proof with new key got %d %s, want 403 config_unlock_invalid", stReplay, string(rawReplay))
	}

	stAfter, rawAfter := doUpdateJSON(t, http.MethodGet, rig.server.URL+"/v1/app/system/update/status", token, nil, nil)
	if stAfter != http.StatusOK {
		t.Fatalf("status after apply = %d", stAfter)
	}
	var afterResp appchannel.SystemUpdateStatusResponse
	if err := json.Unmarshal(rawAfter, &afterResp); err != nil {
		t.Fatalf("decode status after apply: %v", err)
	}
	if afterResp.JobID != accepted.JobID || afterResp.State != string(selfupdate.JobPhaseRestarting) || afterResp.ExpectedVersion != "v0.5.0" {
		t.Fatalf("unexpected status after apply: %+v", afterResp)
	}

	appchannel.PublishSystemUpdateCompleted(rig.hub, principal.OwnerID, "v0.5.0", &selfupdate.JobState{
		JobID:           accepted.JobID,
		Action:          selfupdate.ActionApply,
		State:           selfupdate.JobPhaseSucceeded,
		PreviousVersion: "v0.4.0",
		ExpectedVersion: "v0.5.0",
	})

	sawProgress := make(map[string]bool)
	sawCompleted := false
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for !sawCompleted {
		select {
		case fr := <-framesCh:
			if fr.Stream != turn.HubStreamSystem {
				continue
			}
			switch fr.Type {
			case "system.update.progress":
				var p appchannel.SystemUpdateProgressPayload
				if err := json.Unmarshal(fr.Payload, &p); err == nil {
					sawProgress[p.State] = true
				}
			case "system.update.completed":
				var c appchannel.SystemUpdateCompletedPayload
				if err := json.Unmarshal(fr.Payload, &c); err == nil && c.JobID == accepted.JobID && c.State == "succeeded" {
					sawCompleted = true
				}
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for system.update WS frames; progress=%v completed=%v", sawProgress, sawCompleted)
		}
	}
	for _, wantPhase := range []string{"downloading", "verifying", "backing_up", "swapping", "restarting"} {
		if !sawProgress[wantPhase] {
			t.Fatalf("missing system.update.progress phase %q; got %v", wantPhase, sawProgress)
		}
	}

	wsCancel()
	<-readerDone

	unknownSHA := strings.Repeat("f", 64)
	badRBProof := issueAndSignUpdateProof(t, rig, token, devID, priv, "rollback", "v0.3.0", unknownSHA)
	stBadRB, rawBadRB := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/rollback", token, map[string]any{
		"target_version": "v0.3.0",
		"sha256":         unknownSHA,
		"unlock_proof":   badRBProof,
	}, map[string]string{"Idempotency-Key": "rb-bad-sha"})
	if stBadRB != http.StatusConflict || !strings.Contains(string(rawBadRB), string(selfupdate.ErrorCodeRollbackUnavailable)) {
		t.Fatalf("unmatched rollback sha got %d %s, want 409 selfupdate_rollback_unavailable", stBadRB, string(rawBadRB))
	}

	rbProof := issueAndSignUpdateProof(t, rig, token, devID, priv, "rollback", "v0.3.0", rig.backupSHA)
	stRB, rawRB := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/rollback", token, map[string]any{
		"target_version": "v0.3.0",
		"sha256":         rig.backupSHA,
		"unlock_proof":   rbProof,
	}, nil)
	if stRB != http.StatusAccepted {
		t.Fatalf("rollback status = %d, body = %s", stRB, string(rawRB))
	}
	var rbAccepted appchannel.SystemUpdateJobAcceptedResponse
	if err := json.Unmarshal(rawRB, &rbAccepted); err != nil {
		t.Fatalf("decode rollback accepted: %v", err)
	}
	if rbAccepted.Action != "rollback" || rbAccepted.State != string(selfupdate.JobPhaseBackingUp) {
		t.Fatalf("expected immediate 202 with state backing_up, got %+v", rbAccepted)
	}
	select {
	case <-rig.svc.watchdogCh:
	case <-time.After(30 * time.Second):
		t.Fatal("background rollback did not spawn watchdog")
	}
}

type fakeConflictSystemUpdate struct {
	*testSystemUpdateAdapter
	err error
}

func (f *fakeConflictSystemUpdate) StartApply(_ context.Context, _ *selfupdate.ApplyJobRequest) (selfupdate.JobState, error) {
	return selfupdate.JobState{}, f.err
}

func TestSystemUpdateConcurrentLockConflictReturns409(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, storage.LiveDatabaseFilename)
	sqlitetest.Seed(t, dbPath, workspace.Schema(), turnstore.Schema(), durablesqlite.Schema(), storage.Schema(), appdevice.Schema(), configcontrol.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	identity, err := appdevice.LoadOrCreateIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	approvalStore := durablesqlite.NewApprovalCardStore(db)
	appStore := appdevice.NewStore(&appdevice.StoreOptions{DB: db, Identity: identity, ApprovalCards: approvalStore})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		UnlockVerifier: appStore,
		SettlementHook: appStore,
	})
	configStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	updater, err := selfupdate.New(&selfupdate.Deps{
		BinaryPath: filepath.Join(tmpDir, "aura"),
		Current:    selfupdate.BuildMeta{Version: "v0.4.0", Commit: "aaaa1111", Profile: "native-linux"},
	})
	if err != nil {
		t.Fatalf("selfupdate.New: %v", err)
	}
	jobMgr, err := selfupdate.NewJobManager(&selfupdate.JobManagerDeps{
		Updater:     updater,
		DB:          db,
		StoragePath: tmpDir,
		HostingCheck: func(context.Context) selfupdate.HostingStatus {
			return selfupdate.HostingStatus{Mode: selfupdate.HostingModeSystemdBinary, UpdateSupported: true}
		},
	})
	if err != nil {
		t.Fatalf("NewJobManager: %v", err)
	}
	cfg := appchannel.Default()
	cfg.Enabled = true
	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:   &cfg,
		Identity: identity,
		Store:    appStore,
		SystemUpdate: &fakeConflictSystemUpdate{
			testSystemUpdateAdapter: &testSystemUpdateAdapter{jobMgr: jobMgr, store: configStore},
			err:                     fault.New(selfupdate.ErrorCodeInProgress, "another update is already running"),
		},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	rig := &systemUpdateTestRig{server: srv, appStore: appStore, resolver: resolver, configStore: configStore}
	devID, token, priv := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})
	sha := strings.Repeat("d", 64)
	proof := issueAndSignUpdateProof(t, rig, token, devID, priv, "apply", "v0.5.0", sha)
	st, raw := doUpdateJSON(t, http.MethodPost, srv.URL+"/v1/app/system/update/apply", token, map[string]any{
		"target_version": "v0.5.0",
		"sha256":         sha,
		"unlock_proof":   proof,
	}, map[string]string{"Idempotency-Key": "conflict-1"})
	if st != http.StatusConflict || !strings.Contains(string(raw), string(selfupdate.ErrorCodeInProgress)) {
		t.Fatalf("in-progress conflict got %d %s, want 409 selfupdate_in_progress", st, string(raw))
	}
}

func TestSystemUpdateWebAuthnChallengeFlowOverHTTP(t *testing.T) {
	t.Parallel()
	rig := newSystemUpdateTestRig(t)
	ctx := t.Context()

	setupTok, _, err := rig.configStore.IssueSetupToken(ctx)
	if err != nil {
		t.Fatalf("IssueSetupToken: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	claimed, err := rig.configStore.ClaimSetupOwner(ctx, rig.appStore, &configcontrol.SetupClaimInput{
		SetupToken:   setupTok,
		DeviceName:   "Owner Web",
		Platform:     appdevice.PlatformWeb,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
	})
	if err != nil {
		t.Fatalf("ClaimSetupOwner: %v", err)
	}

	credPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey p256: %v", err)
	}
	uncompressed, err := credPriv.PublicKey.Bytes()
	if err != nil || len(uncompressed) != 65 {
		t.Fatalf("ecdsa public key bytes: len=%d err=%v", len(uncompressed), err)
	}
	coseKey := append(append([]byte{0xa5, 0x01, 0x02, 0x03, 0x26, 0x20, 0x01, 0x21, 0x58, 0x20}, uncompressed[1:33]...), 0x22, 0x58, 0x20)
	coseKey = append(coseKey, uncompressed[33:65]...)

	credID := base64.RawURLEncoding.EncodeToString([]byte("web-passkey-update-1"))
	if _, err := rig.db.ExecContext(ctx, `
		INSERT INTO app_webauthn_credential (credential_id_b64, device_id, owner_id, public_key_cose, aaguid, sign_count, transports_json, created_at, last_used_at)
		VALUES (?, ?, ?, ?, '', 1, '["internal"]', ?, '')`,
		credID, claimed.Device.ID, claimed.Device.OwnerID, coseKey, rig.now.Format("2006-01-02T15:04:05.000000000Z"),
	); err != nil {
		t.Fatalf("insert webauthn credential: %v", err)
	}

	stChal, rawChal := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/challenge", claimed.Credential, map[string]any{
		"action":         "apply",
		"target_version": "v0.5.0",
		"target_sha256":  rig.releaseSHA,
	}, nil)
	if stChal != http.StatusOK {
		t.Fatalf("webauthn challenge status = %d, body = %s", stChal, string(rawChal))
	}
	var ch configcontrol.SystemUpdateChallenge
	if err := json.Unmarshal(rawChal, &ch); err != nil {
		t.Fatalf("decode webauthn challenge: %v", err)
	}
	if ch.WebAuthnOptions == nil || ch.WebAuthnOptions.Challenge == "" {
		t.Fatalf("expected webauthn_options in challenge response: %+v", ch)
	}

	clientDataJSON, err := json.Marshal(map[string]any{
		"type":      "webauthn.get",
		"challenge": ch.WebAuthnOptions.Challenge,
		"origin":    "https://aura.example.com",
	})
	if err != nil {
		t.Fatalf("marshal clientDataJSON: %v", err)
	}
	rpHash := sha256.Sum256([]byte("aura.example.com"))
	authData := make([]byte, 37)
	copy(authData[:32], rpHash[:])
	authData[32] = 0x05
	binary.BigEndian.PutUint32(authData[33:37], 2)
	clientDataHash := sha256.Sum256(clientDataJSON)
	signedPayload := append(append([]byte(nil), authData...), clientDataHash[:]...)
	digest := sha256.Sum256(signedPayload)
	sig, err := ecdsa.SignASN1(rand.Reader, credPriv, digest[:])
	if err != nil {
		t.Fatalf("SignASN1: %v", err)
	}

	webAuthnProof := &configcontrol.UnlockProof{
		Nonce: ch.Nonce,
		WebAuthn: &configcontrol.WebAuthnAssertion{
			CredentialID:      credID,
			ClientDataJSON:    base64.RawURLEncoding.EncodeToString(clientDataJSON),
			AuthenticatorData: base64.RawURLEncoding.EncodeToString(authData),
			Signature:         base64.RawURLEncoding.EncodeToString(sig),
		},
	}

	stApply, rawApply := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", claimed.Credential, map[string]any{
		"target_version": "v0.5.0",
		"target_tag":     "v0.5.0",
		"target_sha256":  rig.releaseSHA,
		"unlock_proof":   webAuthnProof,
	}, map[string]string{"Idempotency-Key": "webauthn-apply-1"})
	if stApply != http.StatusAccepted {
		t.Fatalf("webauthn apply status = %d, body = %s", stApply, string(rawApply))
	}
	var firstWebJob appchannel.SystemUpdateJobAcceptedResponse
	if err := json.Unmarshal(rawApply, &firstWebJob); err != nil {
		t.Fatalf("decode first webauthn job: %v", err)
	}

	select {
	case <-rig.svc.watchdogCh:
	case <-time.After(30 * time.Second):
		t.Fatal("webauthn background apply did not spawn watchdog")
	}

	stRetry, rawRetry := doUpdateJSON(t, http.MethodPost, rig.server.URL+"/v1/app/system/update/apply", claimed.Credential, map[string]any{
		"target_version": "v0.5.0",
		"target_tag":     "v0.5.0",
		"target_sha256":  rig.releaseSHA,
		"unlock_proof":   webAuthnProof,
	}, map[string]string{"Idempotency-Key": "webauthn-apply-1"})
	if stRetry != http.StatusAccepted {
		t.Fatalf("webauthn idempotent retry status = %d, body = %s", stRetry, string(rawRetry))
	}
	var retryWebJob appchannel.SystemUpdateJobAcceptedResponse
	if err := json.Unmarshal(rawRetry, &retryWebJob); err != nil {
		t.Fatalf("decode retry webauthn job: %v", err)
	}
	if retryWebJob.JobID != firstWebJob.JobID {
		t.Fatalf("webauthn retry job_id = %q, want %q", retryWebJob.JobID, firstWebJob.JobID)
	}
}
