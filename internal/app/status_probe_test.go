package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/clikit"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/sandbox"
)

func processProbeOutput(t *testing.T, listen, probe string) (string, error) {
	t.Helper()
	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(t.Context())
	var out bytes.Buffer
	cmd.SetOut(&out)
	err := runProcessProbe(cmd, listen, probe)
	return out.String(), err
}

func TestStatusProbeFollowsTheRunningProcess(t *testing.T) {
	t.Parallel()
	var ready atomic.Int32
	ready.Store(http.StatusOK)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/livez":
			w.WriteHeader(http.StatusOK)
		case "/readyz":
			w.WriteHeader(int(ready.Load()))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	listen := strings.TrimPrefix(server.URL, "http://")

	if out, err := processProbeOutput(t, listen, "ready"); err != nil || !strings.Contains(out, "ready: yes") {
		t.Fatalf("ready probe = %q, %v", out, err)
	}
	ready.Store(http.StatusServiceUnavailable)
	if out, err := processProbeOutput(t, listen, "ready"); func() bool { code, ok := clikit.ExitCodeOf(err); return !ok || code != exitCritical }() || !strings.Contains(out, "ready: no") {
		t.Fatalf("not-ready probe = %q, %v", out, err)
	}
	if out, err := processProbeOutput(t, listen, "live"); err != nil || !strings.Contains(out, "live: yes") {
		t.Fatalf("live probe while not ready = %q, %v", out, err)
	}
	server.Close()
	if out, err := processProbeOutput(t, listen, "live"); func() bool { code, ok := clikit.ExitCodeOf(err); return !ok || code != exitCritical }() || !strings.Contains(out, "live: unreachable") {
		t.Fatalf("stopped probe = %q, %v", out, err)
	}
}

func TestStatusProbeRejectsAnUnknownProbe(t *testing.T) {
	t.Parallel()
	_, err := processProbeOutput(t, "127.0.0.1:1", "startup")
	if code, ok := clikit.ExitCodeOf(err); !ok || code != exitCommand {
		t.Fatalf("unknown probe = %v", err)
	}
}

func TestStatusProbeReadyUsesSQLiteOverlayHealthListen(t *testing.T) {
	ctx := t.Context()
	var readyHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			readyHits.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(server.Close)
	overriddenListen := strings.TrimPrefix(server.URL, "http://")

	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("AURA_STORAGE_PATH", dataDir)

	loaded, err := appconfig.Load("")
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	db, err := openStorage(ctx, loaded.Config)
	if err != nil {
		t.Fatalf("openStorage: %v", err)
	}
	ccStore, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	overlayJSON, err := json.Marshal(map[string]any{
		"health": map[string]any{
			"listen": overriddenListen,
		},
	})
	if err != nil {
		t.Fatalf("marshal overlay: %v", err)
	}
	if _, _, err := ccStore.CommitRevision(ctx, &configcontrol.CommitRequest{
		BaseRevision:     0,
		MeshScope:        configcontrol.MeshScopeNodeLocal,
		PatchJSON:        string(overlayJSON),
		SnapshotJSON:     string(overlayJSON),
		TierApplied:      2,
		ActorPrincipalID: "owner",
		Reason:           "override health listen in sqlite overlay",
	}); err != nil {
		t.Fatalf("CommitRevision: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(ctx)
	var out bytes.Buffer
	cmd.SetOut(&out)
	err = runStatusCommand(cmd, &GlobalFlags{}, StatusCommandFlags{Probe: "ready"}, func() (sandbox.Primitives, error) {
		return sandbox.Primitives{}, nil
	})
	if err != nil {
		t.Fatalf("runStatusCommand(--probe ready): %v (out=%q)", err, out.String())
	}
	if !strings.Contains(out.String(), "ready: yes") {
		t.Fatalf("probe output = %q, want ready: yes", out.String())
	}
	if readyHits.Load() < 1 {
		t.Fatalf("readyz hits = %d, want >= 1 against SQLite-overridden health.listen %s", readyHits.Load(), overriddenListen)
	}
}
