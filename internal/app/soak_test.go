//go:build soak

package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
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

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/logging"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/coder/websocket"
)

type soakSessionStore struct {
	db *sql.DB
	ss turnstore.SessionService
	ts *turnstore.TurnStore
}

func (s *soakSessionStore) Create(ctx context.Context, sess *turn.Session) error {
	return s.ss.Create(ctx, sess)
}

func (s *soakSessionStore) Get(ctx context.Context, sessionID string) (turn.Session, error) {
	return s.ss.Get(ctx, sessionID)
}

func (s *soakSessionStore) ListEvents(ctx context.Context, sessionID string, afterSequence uint64, limit int) ([]turn.Event, error) {
	return s.ss.ListEvents(ctx, sessionID, afterSequence, limit)
}

func (s *soakSessionStore) ListEventsPage(ctx context.Context, filter turnstore.ListEventsFilter) (turnstore.ListEventsPage, error) {
	return s.ts.ListEventsPage(ctx, filter)
}

func (s *soakSessionStore) ListOwnerSessions(ctx context.Context, filter *turnstore.ListSessionsFilter) (turnstore.ListSessionsPage, error) {
	return s.ts.ListOwnerSessions(ctx, filter)
}

func (s *soakSessionStore) LatestSessionSequence(ctx context.Context, sessionID string) (uint64, error) {
	return s.ts.LatestSessionSequence(ctx, sessionID)
}

func (s *soakSessionStore) ForkSession(ctx context.Context, req *turnstore.ForkRequest) (*turnstore.ForkResult, error) {
	return turnstore.ForkSession(ctx, s.db, req)
}

func (s *soakSessionStore) SetSessionDeliveryMode(ctx context.Context, sessionID string, mode turn.DeliveryMode) error {
	return s.ts.SetSessionDeliveryMode(ctx, sessionID, mode)
}

func (s *soakSessionStore) SetSessionTitle(ctx context.Context, sessionID, title string, manual bool) (updated bool, saved string, err error) {
	return s.ts.SetSessionTitle(ctx, sessionID, title, manual)
}

func (s *soakSessionStore) SetSessionProject(ctx context.Context, ownerID, sessionID, projectID string) error {
	return s.ts.SetSessionProject(ctx, ownerID, sessionID, projectID)
}

func (s *soakSessionStore) SetSessionSecurityModes(ctx context.Context, req *turnstore.SetSessionSecurityModesRequest) (turnstore.SessionSecurityModes, error) {
	return s.ts.SetSessionSecurityModes(ctx, req)
}

func (s *soakSessionStore) SetSessionOptions(ctx context.Context, req *turnstore.SetSessionOptionsRequest) (turn.SessionOptions, error) {
	return s.ts.SetSessionOptions(ctx, req)
}

func (s *soakSessionStore) DeleteOwnerSession(ctx context.Context, req *turnstore.DeleteSessionRequest) (turnstore.DeleteSessionResult, error) {
	return s.ts.DeleteOwnerSession(ctx, req)
}

type soakTurnSubmitter struct {
	events turnstore.EventStore
	seq    atomic.Uint64
}

func (s *soakTurnSubmitter) Submit(ctx context.Context, req *turn.TurnRequest) (appchannel.SubmitResult, error) {
	n := s.seq.Add(1)
	turnID := fmt.Sprintf("turn-soak-%d", n)
	ev := turn.Event{
		ID:        fmt.Sprintf("ev-soak-%d", n),
		SessionID: req.SessionID,
		Sequence:  n,
		TurnID:    turnID,
		Kind:      turn.EventKindTurnAccepted,
		Payload:   json.RawMessage(`{"text":"soak"}`),
		CreatedAt: time.Now().UTC(),
	}
	_ = s.events.Append(ctx, &ev)
	return appchannel.SubmitResult{TurnID: turnID}, nil
}

func (s *soakTurnSubmitter) Cancel(context.Context, string) (bool, error) {
	return true, nil
}

func (s *soakTurnSubmitter) HasActiveTurn(context.Context, string) (bool, error) {
	return false, nil
}

type soakSample struct {
	elapsedSec float64
	heapBytes  float64
	goroutines int
	fds        int
	walBytes   int64
}

func linearSlopeRelativeGrowth(samples []soakSample) (relativeGrowth, baseline float64) {
	if len(samples) < 2 {
		return 0, 0
	}
	var sumX, sumY, sumXX, sumXY float64
	n := float64(len(samples))
	for _, s := range samples {
		sumX += s.elapsedSec
		sumY += s.heapBytes
		sumXX += s.elapsedSec * s.elapsedSec
		sumXY += s.elapsedSec * s.heapBytes
	}
	denom := n*sumXX - sumX*sumX
	if denom == 0 {
		return 0, samples[0].heapBytes
	}
	slope := (n*sumXY - sumX*sumY) / denom
	window := samples[len(samples)-1].elapsedSec - samples[0].elapsedSec
	meanY := sumY / n
	if meanY <= 0 {
		return 0, 0
	}
	return (slope * window) / meanY, meanY
}

func soakSessionID(n int64) string {
	var buf [26]byte
	v := uint64(n)
	for i := len(buf) - 1; i >= 0; i-- {
		buf[i] = byte('a' + (v % 26))
		v /= 26
	}
	return "main/app/" + string(buf[:])
}

func soakDurationFromEnv(t *testing.T) time.Duration {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("AURA_SOAK_DURATION"))
	if raw == "" {
		return 15 * time.Second
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		t.Fatalf("invalid AURA_SOAK_DURATION %q: %v", raw, err)
	}
	return d
}

func soakHTTPRequest(ctx context.Context, client *http.Client, method, url, bearer string, body any) (int, error) {
	var reader io.Reader = http.NoBody
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, nil
}

func TestSoakBoundedGrowthAndRestoreDrill(t *testing.T) {
	duration := soakDurationFromEnv(t)
	ctx := t.Context()

	root := t.TempDir()
	dbPath := filepath.Join(root, "aura.db")
	artifactRoot := filepath.Join(root, "artifacts")
	backupDir := filepath.Join(root, "backups")

	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{MaxOpenConnections: 4})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := dbsqlite.Migrate(ctx, db, Migrations()); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}

	identity, err := appdevice.LoadOrCreateIdentity(root)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	kek, err := identity.DeriveSecretVaultKEK()
	if err != nil {
		t.Fatalf("DeriveSecretVaultKEK: %v", err)
	}
	defer clear(kek)

	memVault := secret.New()
	secretStore, err := configcontrol.NewSecretStore(db, configcontrol.SecretStoreOptions{
		KEK:   kek,
		Vault: memVault,
	})
	if err != nil {
		t.Fatalf("NewSecretStore: %v", err)
	}
	if _, err := secretStore.Put(ctx, "soak_primary_key", "sk-soak-initial-value-9999", configcontrol.MeshScopeGlobal, "owner"); err != nil {
		t.Fatalf("seed vault secret: %v", err)
	}

	ccStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	logCtrl, err := logging.NewController("info", "text", io.Discard)
	if err != nil {
		t.Fatalf("logging.NewController: %v", err)
	}
	reloadCoord := appconfig.NewReloadCoordinator(loggingReloadHook{ctrl: logCtrl})
	controlSvc, err := appconfig.NewControlService(&appconfig.ControlServiceOptions{
		BaseYAMLBytes: []byte("version: 1\nlogging:\n  level: info\n  format: text\n"),
		Store:         ccStore,
		Secrets:       secretStore,
		Reload:        reloadCoord,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}

	sessionSvc := turnstore.NewSessionService(db)
	seedSess := &turn.Session{
		ID:        "main/app/soakseed000000000000000001",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    "app",
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}
	if err := sessionSvc.Create(ctx, seedSess); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	artifacts := storage.NewArtifactStore(db, artifactRoot, storage.DefaultArtifactQuotaBytes)
	if _, err := artifacts.Put(ctx, strings.NewReader("soak durable artifact content"), &storage.ArtifactMetadata{
		ID:        "art-soak-seed",
		SessionID: seedSess.ID,
		Filename:  "seed.txt",
		MediaType: "text/plain",
	}); err != nil {
		t.Fatalf("seed artifact: %v", err)
	}

	approvalStore := durablesqlite.NewApprovalCardStore(db)
	deviceStore := appdevice.NewStore(&appdevice.StoreOptions{
		DB:            db,
		Identity:      identity,
		ApprovalCards: approvalStore,
	})
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		UnlockVerifier: deviceStore,
		SettlementHook: deviceStore,
	})
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	turns := &soakTurnSubmitter{events: turnstore.NewEventStore(db)}

	appCfg := appchannel.Default()
	appCfg.Enabled = true
	appCfg.RequestsPerMinute = 100000
	appCfg.MaxWSPerDevice = 4

	handler, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:           &appCfg,
		Identity:         identity,
		Store:            deviceStore,
		Sessions:         &soakSessionStore{db: db, ss: sessionSvc, ts: turnstore.NewTurnStore(db)},
		Turns:            turns,
		Hub:              hub,
		ApprovalCards:    approvalStore,
		ApprovalResolver: resolver,
		ConfigControl:    controlSvc,
		Logger:           slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	token, pairedDev := soakPairOwnerDevice(t, srv.URL, deviceStore, approvalStore, resolver)

	hygieneRunner, err := storage.NewHygieneRunner(&storage.HygieneOptions{
		DB:                 db,
		DBPath:             dbPath,
		ArtifactRoot:       artifactRoot,
		BackupDir:          backupDir,
		VaultVerifier:      secretStore.VerifyRestoredDB,
		Logger:             slog.New(slog.DiscardHandler),
		CheckpointInterval: max(duration/4, time.Second),
	})
	if err != nil {
		t.Fatalf("NewHygieneRunner: %v", err)
	}

	httpTransport := &http.Transport{MaxIdleConnsPerHost: 8}
	httpClient := &http.Client{Transport: httpTransport, Timeout: 5 * time.Second}
	defer httpTransport.CloseIdleConnections()

	soakCtx, cancelSoak := context.WithTimeout(ctx, duration)
	defer cancelSoak()

	var (
		wg             sync.WaitGroup
		sessionOps     atomic.Int64
		wsCycles       atomic.Int64
		vaultReloadOps atomic.Int64
		hygienePasses  atomic.Int64
		workerErrMu    sync.Mutex
		workerErrMsgs  []string
	)
	recordWorkerErr := func(worker string, err error) {
		if soakCtx.Err() != nil {
			return
		}
		workerErrMu.Lock()
		workerErrMsgs = append(workerErrMsgs, fmt.Sprintf("%s: %v", worker, err))
		workerErrMu.Unlock()
	}

	pingBytes, err := json.Marshal(turn.HubFrame{Stream: turn.HubStreamSystem, Type: "ping"})
	if err != nil {
		t.Fatalf("marshal ping frame: %v", err)
	}

	wg.Add(4)
	go func() {
		defer wg.Done()
		var n int64
		for soakCtx.Err() == nil {
			n++
			sessID := soakSessionID(n)
			status, reqErr := soakHTTPRequest(soakCtx, httpClient, http.MethodPost, srv.URL+"/v1/app/sessions/"+sessID+"/messages", token, map[string]any{"text": "soak turn"})
			if reqErr != nil {
				recordWorkerErr("sessions.post", reqErr)
				return
			}
			if status != http.StatusAccepted {
				recordWorkerErr("sessions.post", fmt.Errorf("status %d", status))
				return
			}
			if _, err := soakHTTPRequest(soakCtx, httpClient, http.MethodGet, srv.URL+"/v1/app/sessions", token, nil); err != nil {
				recordWorkerErr("sessions.list", err)
				return
			}
			if _, err := soakHTTPRequest(soakCtx, httpClient, http.MethodDelete, srv.URL+"/v1/app/sessions/"+sessID, token, nil); err != nil {
				recordWorkerErr("sessions.delete", err)
				return
			}
			sessionOps.Add(1)
		}
	}()

	go func() {
		defer wg.Done()
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1/app/realtime"
		for soakCtx.Err() == nil {
			dialCtx, dialCancel := context.WithTimeout(soakCtx, 3*time.Second)
			conn, resp, dialErr := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
				HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
			})
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			dialCancel()
			if dialErr != nil {
				recordWorkerErr("ws.dial", dialErr)
				return
			}

			hub.Publish(principal.OwnerID, &turn.HubFrame{
				Stream:    turn.HubStreamChat,
				Type:      "model.delta",
				SessionID: seedSess.ID,
				Payload:   json.RawMessage(`{"text":"chunk"}`),
			})
			rwCtx, rwCancel := context.WithTimeout(soakCtx, 2*time.Second)
			if writeErr := conn.Write(rwCtx, websocket.MessageText, pingBytes); writeErr == nil {
				_, _, _ = conn.Read(rwCtx)
			}
			rwCancel()
			_ = conn.Close(websocket.StatusNormalClosure, "soak_cycle")
			wsCycles.Add(1)
		}
	}()

	go func() {
		defer wg.Done()
		var n int64
		for soakCtx.Err() == nil {
			n++
			if _, err := secretStore.Put(soakCtx, "soak_rotating_key", fmt.Sprintf("sk-soak-val-%d", n), configcontrol.MeshScopeGlobal, "owner"); err != nil {
				recordWorkerErr("vault.put", err)
				return
			}
			if _, err := secretStore.Get(soakCtx, "soak_rotating_key"); err != nil {
				recordWorkerErr("vault.get", err)
				return
			}
			doc, err := controlSvc.GetConfig(soakCtx, "")
			if err != nil {
				recordWorkerErr("config.get", err)
				return
			}
			level := "info"
			if n%2 == 1 {
				level = "debug"
			}
			if _, err := controlSvc.Apply(soakCtx, pairedDev, appchannel.ConfigApplyRequest{
				BaseRevision: doc.ActiveRevision,
				Patch:        map[string]any{"logging": map[string]any{"level": level}},
				Reason:       "soak hot reload",
			}); err != nil {
				recordWorkerErr("config.apply", err)
				return
			}
			vaultReloadOps.Add(1)
			timer := time.NewTimer(25 * time.Millisecond)
			select {
			case <-soakCtx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
	}()

	go func() {
		defer wg.Done()
		interval := max(duration/5, time.Second)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-soakCtx.Done():
				return
			case <-ticker.C:
				if _, err := hygieneRunner.RunOnce(soakCtx); err == nil {
					hygienePasses.Add(1)
				}
			}
		}
	}()

	warmupDuration := max(duration/5, 2*time.Second)
	if warmupDuration >= duration {
		warmupDuration = duration / 3
	}
	sampleInterval := max((duration-warmupDuration)/8, 250*time.Millisecond)

	start := time.Now()
	warmupPeakGoroutines := runtime.NumGoroutine()
	warmupPeakFDs, hasFDs := soakOpenFDCount()
	var steadySamples []soakSample

	sampleTicker := time.NewTicker(sampleInterval)
	defer sampleTicker.Stop()

	for {
		select {
		case <-soakCtx.Done():
			goto soakFinished
		case <-sampleTicker.C:
			elapsed := time.Since(start)
			g := runtime.NumGoroutine()
			fds, _ := soakOpenFDCount()
			if elapsed < warmupDuration {
				if g > warmupPeakGoroutines {
					warmupPeakGoroutines = g
				}
				if fds > warmupPeakFDs {
					warmupPeakFDs = fds
				}
				continue
			}
			if g > warmupPeakGoroutines && len(steadySamples) == 0 {
				warmupPeakGoroutines = g
			}
			if fds > warmupPeakFDs && len(steadySamples) == 0 {
				warmupPeakFDs = fds
			}
			runtime.GC()
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			walSize, _ := dbsqlite.WALSizeBytes(dbPath)
			steadySamples = append(steadySamples, soakSample{
				elapsedSec: elapsed.Seconds(),
				heapBytes:  float64(ms.HeapInuse),
				goroutines: g,
				fds:        fds,
				walBytes:   walSize,
			})
		}
	}

soakFinished:
	cancelSoak()
	wg.Wait()
	httpTransport.CloseIdleConnections()
	srv.CloseClientConnections()

	settleDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(settleDeadline) {
		if runtime.NumGoroutine() <= warmupPeakGoroutines+10 {
			break
		}
		runtime.Gosched()
	}

	finalGoroutines := runtime.NumGoroutine()
	finalFDs, _ := soakOpenFDCount()

	workerErrMu.Lock()
	errs := append([]string(nil), workerErrMsgs...)
	workerErrMu.Unlock()
	if len(errs) != 0 {
		t.Fatalf("soak workers encountered %d unexpected errors: %v", len(errs), errs)
	}
	if sessionOps.Load() == 0 || wsCycles.Load() == 0 || vaultReloadOps.Load() == 0 {
		t.Fatalf("soak did not exercise all subsystems: sessions=%d ws=%d vault=%d", sessionOps.Load(), wsCycles.Load(), vaultReloadOps.Load())
	}

	if finalGoroutines > warmupPeakGoroutines+10 {
		t.Fatalf("goroutine leak detected: final=%d > warmup_peak+10 (%d)", finalGoroutines, warmupPeakGoroutines+10)
	}
	if hasFDs && finalFDs > warmupPeakFDs+8 {
		t.Fatalf("file descriptor leak detected: final=%d > warmup_peak+8 (%d)", finalFDs, warmupPeakFDs+8)
	}

	relGrowth, meanHeap := linearSlopeRelativeGrowth(steadySamples)
	if len(steadySamples) < 3 {
		t.Fatalf("insufficient steady-state samples: got %d, want >= 3", len(steadySamples))
	}
	if relGrowth > 0.05 {
		t.Fatalf("steady-state HeapInuse slope %.2f%% exceeded 5%% bound (mean=%.1f MiB, samples=%d)", relGrowth*100, meanHeap/(1<<20), len(steadySamples))
	}

	cpRes, err := dbsqlite.CheckpointWAL(ctx, db, dbPath, dbsqlite.CheckpointModeTruncate)
	if err != nil {
		t.Fatalf("final CheckpointWAL: %v", err)
	}
	if cpRes.WALBytesAfter > dbsqlite.DefaultJournalSizeLimitBytes {
		t.Fatalf("post-checkpoint WAL size %d exceeded 64 MiB limit", cpRes.WALBytesAfter)
	}

	drillRec, err := storage.RunRestoreDrill(ctx, &storage.RestoreDrillOptions{
		DB:            db,
		ArtifactRoot:  artifactRoot,
		BackupDir:     backupDir,
		VaultVerifier: secretStore.VerifyRestoredDB,
	})
	if err != nil {
		t.Fatalf("final RunRestoreDrill: %v", err)
	}
	if !drillRec.IntegrityOK || !drillRec.ForeignKeysOK || drillRec.BlobCount < 1 || drillRec.VaultSecretsVerified < 2 {
		t.Fatalf("unexpected final restore drill record: %+v", drillRec)
	}

	t.Logf("soak complete: duration=%s sessions=%d ws_cycles=%d vault_ops=%d hygiene=%d goroutines=%d/%d fds=%d/%d heap_slope=%.2f%% mean_heap=%.1fMiB wal_after=%dB drill_ms=%d",
		duration, sessionOps.Load(), wsCycles.Load(), vaultReloadOps.Load(), hygienePasses.Load(),
		finalGoroutines, warmupPeakGoroutines, finalFDs, warmupPeakFDs,
		relGrowth*100, meanHeap/(1<<20), cpRes.WALBytesAfter, drillRec.DurationMS,
	)
}

func soakPairOwnerDevice(t *testing.T, baseURL string, store *appdevice.Store, cardsStore durable.ApprovalCardStore, resolver durable.ApprovalResolver) (string, *appdevice.Device) {
	t.Helper()
	ctx := t.Context()
	setupCode, _, err := store.CreatePairingCode(ctx, principal.OwnerID, "cli:soak")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	redeemBody, err := json.Marshal(struct {
		SetupCode             string   `json:"setup_code"`
		DeviceName            string   `json:"device_name"`
		Platform              string   `json:"platform"`
		PublicKeyAlg          string   `json:"public_key_alg"`
		PublicKeyB64          string   `json:"public_key_b64"`
		RequestedCapabilities []string `json:"requested_capabilities"`
		Match                 int      `json:"match"`
	}{
		SetupCode:             setupCode,
		DeviceName:            "soak-client",
		Platform:              appdevice.PlatformIOS,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin},
		Match:                 1,
	})
	if err != nil {
		t.Fatalf("marshal redeem: %v", err)
	}
	redeemReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/app/pair/redeem", bytes.NewReader(redeemBody))
	if err != nil {
		t.Fatalf("new redeem req: %v", err)
	}
	redeemReq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(redeemReq)
	if err != nil {
		t.Fatalf("POST pair/redeem: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusAccepted {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		t.Fatalf("pair/redeem status=%d body=%s", resp.StatusCode, string(raw))
	}
	var redeemOut struct {
		RequestID string `json:"request_id"`
		PollToken string `json:"poll_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&redeemOut); err != nil {
		t.Fatalf("decode redeemOut: %v", err)
	}

	cards, err := cardsStore.ListOpenCards(ctx, "", 10)
	if err != nil || len(cards) == 0 {
		t.Fatalf("ListOpenCards: %v len=%d", err, len(cards))
	}
	var pairCard *durable.ApprovalCard
	for i := range cards {
		if cards[i].TurnID == redeemOut.RequestID {
			pairCard = &cards[i]
			break
		}
	}
	if pairCard == nil {
		t.Fatalf("pairing card for %s not found", redeemOut.RequestID)
	}
	if _, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         pairCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         durable.ApprovalChannelDiscord,
		Actor:           principal.OwnerID,
		ArgumentsDigest: pairCard.ArgumentsDigest,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("approve pairing card: %v", err)
	}

	statusReq, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/app/pair/status/"+redeemOut.RequestID, http.NoBody)
	if err != nil {
		t.Fatalf("new pair/status req: %v", err)
	}
	statusReq.Header.Set("Authorization", "Bearer "+redeemOut.PollToken)
	statusResp, err := http.DefaultClient.Do(statusReq)
	if err != nil {
		t.Fatalf("GET pair/status: %v", err)
	}
	defer func() { _ = statusResp.Body.Close() }()
	if statusResp.StatusCode != http.StatusOK {
		t.Fatalf("pair/status = %d", statusResp.StatusCode)
	}
	var statusOut appdevice.PairingStatusResult
	if err := json.NewDecoder(statusResp.Body).Decode(&statusOut); err != nil {
		t.Fatalf("decode pair/status: %v", err)
	}
	dev, err := store.AuthenticateDevice(ctx, statusOut.Credential)
	if err != nil {
		t.Fatalf("AuthenticateDevice: %v", err)
	}
	return statusOut.Credential, dev
}

func (s *soakTurnSubmitter) ActiveSessionIDs(context.Context) ([]string, error) { return nil, nil }
