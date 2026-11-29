package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

func TestProbeListenerServesLivezAndReadyz(t *testing.T) {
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
	listener, err := buildProbeServer(&cfg, nil, turnstore.NewEventStore(db), turnstore.NewSessionService(db))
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
	if _, err := buildProbeServer(nil, nil, nil, nil); err == nil {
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
