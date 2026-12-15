package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

func TestProbeListenerServesLivezAndReadyz(t *testing.T) {
	t.Parallel()
	dataRoot := t.TempDir()
	sqlitetest.Seed(t, filepath.Join(dataRoot, "aura.db"), Schemas()...)
	db, err := sqlite.Open(t.Context(), filepath.Join(dataRoot, "aura.db"), sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := mkdirBackup(t, dataRoot); err != nil {
		t.Fatalf("seed backup: %v", err)
	}
	cfg := appconfig.Default()
	cfg.Storage.Path = dataRoot
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {Protocol: "anthropic", Model: "claude-sonnet-4"},
	}
	cfg.Health.Listen = "127.0.0.1:0"
	listener, err := buildProbeServer(&cfg, db, nil, turnstore.NewEventStore(db), turnstore.NewSessionService(db))
	if err != nil {
		t.Fatalf("buildProbeServer: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- listener.Start(ctx) }()
	addr := awaitBoundAddr(t, listener)
	waitForProbe(t, addr, "/livez")

	liveBody := probeBody(t, addr, "/livez")
	if liveBody.Status != health.ProbeStatusAlive {
		t.Errorf("livez status = %q", liveBody.Status)
	}
	primitives, _ := sandbox.Negotiate()
	supported := len(sandbox.MissingMandatory(primitives)) == 0
	readyCode, readyStatus := rawProbeStatus(t, addr, "/readyz")
	if supported {
		if readyStatus != http.StatusOK || readyCode != health.ProbeStatusReady {
			t.Errorf("readyz on capable host = %d %q", readyStatus, readyCode)
		}
	} else {
		if readyStatus != http.StatusServiceUnavailable ||
			readyCode != "sandbox.sandbox_unavailable" {
			t.Errorf("readyz on host without sandbox = %d %q, want 503 sandbox.sandbox_unavailable", readyStatus, readyCode)
		}
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Start returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("probe listener did not stop on cancellation")
	}
}

func TestProbeListenerRejectsNilConfig(t *testing.T) {
	t.Parallel()
	if _, err := buildProbeServer(nil, nil, nil, nil, nil); err == nil {
		t.Fatal("nil config must be rejected")
	}
}

type boundAddrProvider interface {
	BoundAddr(ctx context.Context) (string, error)
}

func awaitBoundAddr(t *testing.T, listener boundAddrProvider) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	addr, err := listener.BoundAddr(ctx)
	if err != nil {
		t.Fatalf("BoundAddr: %v", err)
	}
	return addr
}

func probeReady(ctx context.Context, addr, path string) (ready bool, status int, err error) {
	response, err := probeGet(ctx, addr, path)
	if err != nil {
		return false, 0, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return false, response.StatusCode, nil
	}
	var body health.ProbeBody
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		return false, response.StatusCode, err
	}
	if path == "/livez" {
		return body.Status == health.ProbeStatusAlive, response.StatusCode, nil
	}
	return body.Status != "", response.StatusCode, nil
}

func waitForProbe(t *testing.T, addr, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var lastStatus int
	var lastErr error
	for time.Now().Before(deadline) {
		ok, status, err := probeReady(t.Context(), addr, path)
		if ok {
			return
		}
		lastStatus, lastErr = status, err
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("probe %s never became ready (last status=%d, err=%v)", path, lastStatus, lastErr)
}

func TestProbeReadyRejectsNonProbeResponses(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		handler http.HandlerFunc
		want    bool
	}{
		"404 from unrelated server": {
			handler: http.NotFound,
			want:    false,
		},
		"200 with non-json body": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("not json"))
			},
			want: false,
		},
		"200 with wrong status": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"status":"degraded"}`))
			},
			want: false,
		},
		"200 with alive probe payload": {
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"status":"alive"}`))
			},
			want: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			t.Cleanup(srv.Close)
			got, _, _ := probeReady(t.Context(), srv.Listener.Addr().String(), "/livez")
			if got != tc.want {
				t.Fatalf("probeReady() = %v, want %v", got, tc.want)
			}
		})
	}
}

func probeGet(ctx context.Context, addr, path string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, http.NoBody)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(request)
}

func probeBody(t *testing.T, addr, path string) health.ProbeBody {
	t.Helper()
	response, err := probeGet(t.Context(), addr, path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", path, response.StatusCode)
	}
	var body health.ProbeBody
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatalf("decode %s body: %v", path, err)
	}
	return body
}

func rawProbeStatus(t *testing.T, addr, path string) (code string, status int) {
	t.Helper()
	response, err := probeGet(t.Context(), addr, path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = response.Body.Close() }()
	var body health.ProbeBody
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatalf("decode %s body: %v", path, err)
	}
	return body.Code, response.StatusCode
}

func mkdirBackup(t *testing.T, dataRoot string) error {
	t.Helper()
	return os.MkdirAll(filepath.Join(dataRoot, "backups", strconv.FormatInt(time.Now().Unix(), 10)), 0o700)
}

func waitReadyzState(t *testing.T, addr string, wantHTTP int, wantCode string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var lastCode string
	var lastStatus int
	for time.Now().Before(deadline) {
		lastCode, lastStatus = rawProbeStatus(t, addr, "/readyz")
		if lastStatus == wantHTTP && lastCode == wantCode {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("/readyz = %d %q, want %d %q", lastStatus, lastCode, wantHTTP, wantCode)
}

func TestProbeServerReadyzReflectsDurableHostLeaseLossAndRecovery(t *testing.T) {
	t.Parallel()
	dataRoot := t.TempDir()
	dbPath := filepath.Join(dataRoot, "aura.db")
	sqlitetest.Seed(t, dbPath, Schemas()...)
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := mkdirBackup(t, dataRoot); err != nil {
		t.Fatalf("seed backup: %v", err)
	}

	rt, err := durablesqlite.New(&durablesqlite.Options{
		DB:           db,
		Logger:       slog.New(slog.DiscardHandler),
		HostTTL:      90 * time.Millisecond,
		PollInterval: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	hostCtx, hostCancel := context.WithCancel(t.Context())
	defer hostCancel()
	if err := rt.Acquire(hostCtx); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	hostDone := make(chan error, 1)
	go func() { hostDone <- rt.Run(hostCtx) }()
	t.Cleanup(func() {
		hostCancel()
		<-hostDone
	})

	cfg := appconfig.Default()
	check, ok := durableHostHealthCheck(rt, time.Duration(cfg.Health.CheckTimeout))
	if !ok {
		t.Fatal("durableHostHealthCheck returned ok=false for durablesqlite.Runtime")
	}
	registry, err := health.NewRegistry(check)
	if err != nil {
		t.Fatalf("health.NewRegistry: %v", err)
	}

	bind, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("bind: %v", err)
	}
	addr := bind.Addr().String()
	_ = bind.Close()
	listener, err := health.NewProbeServer(&health.ProbeServerOptions{
		Listen:       addr,
		Version:      version,
		Registry:     registry,
		CheckTimeout: time.Duration(cfg.Health.CheckTimeout),
	})
	if err != nil {
		t.Fatalf("NewProbeServer: %v", err)
	}

	probeCtx, probeCancel := context.WithCancel(t.Context())
	probeDone := make(chan error, 1)
	go func() { probeDone <- listener.Start(probeCtx) }()
	t.Cleanup(func() {
		probeCancel()
		<-probeDone
	})
	waitForProbe(t, addr, "/livez")

	waitReadyzState(t, addr, http.StatusOK, health.ProbeCodeReady)

	if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER block_readyz_durable_host BEFORE INSERT ON durable_host BEGIN SELECT RAISE(ABORT, 'lease blocked'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `DELETE FROM durable_host`); err != nil {
		t.Fatalf("delete lease: %v", err)
	}
	waitReadyzState(t, addr, http.StatusServiceUnavailable, "durable_host.lease_lost")

	if _, err := db.ExecContext(t.Context(), `DROP TRIGGER block_readyz_durable_host`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	waitReadyzState(t, addr, http.StatusOK, health.ProbeCodeReady)
}

func TestProbeServerReusesLiveDBWithoutTempCopy(t *testing.T) {
	dataRoot := t.TempDir()
	dbPath := filepath.Join(dataRoot, "aura.db")
	sqlitetest.Seed(t, dbPath, Schemas()...)
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{MaxOpenConnections: 4})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(t.Context(), `INSERT OR REPLACE INTO durable_host (owner, expires_at, created_at) VALUES ('probe-test', 9999999999999, '2026-12-08T00:00:00Z')`); err != nil {
		t.Fatalf("seed wal write: %v", err)
	}
	if err := mkdirBackup(t, dataRoot); err != nil {
		t.Fatalf("seed backup: %v", err)
	}

	probeTmp := t.TempDir()
	t.Setenv("TMPDIR", probeTmp)

	cfg := appconfig.Default()
	cfg.Storage.Path = dataRoot
	cfg.Health.Listen = "127.0.0.1:0"
	cfg.Models.Definitions = map[string]model.Definition{
		"primary": {Protocol: "anthropic", Model: "claude-sonnet-4"},
	}

	listener, err := buildProbeServer(&cfg, db, nil, turnstore.NewEventStore(db), turnstore.NewSessionService(db))
	if err != nil {
		t.Fatalf("buildProbeServer: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- listener.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		if runErr := <-done; runErr != nil {
			t.Errorf("probe server stopped with error: %v", runErr)
		}
	})
	addr := awaitBoundAddr(t, listener)
	waitForProbe(t, addr, "/livez")

	resp, err := probeGet(t.Context(), addr, "/findings")
	if err != nil {
		t.Fatalf("GET /findings: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /findings status = %d, want 200", resp.StatusCode)
	}
	var payload health.FindingsBody
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode findings: %v", err)
	}
	var migrationOK bool
	for _, f := range payload.Findings {
		if f.Component == "migration" && f.Status == health.StatusUp && f.Code == "ok" {
			migrationOK = true
		}
	}
	if !migrationOK {
		t.Fatalf("migration finding not ok: %+v", payload.Findings)
	}
	entries, err := os.ReadDir(probeTmp)
	if err != nil {
		t.Fatalf("readdir probeTmp: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("probe server created temp files in TMPDIR: %v", entries)
	}
	var integrity string
	if err := db.QueryRowContext(t.Context(), `PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("integrity_check = %q, %v; want ok", integrity, err)
	}
}
