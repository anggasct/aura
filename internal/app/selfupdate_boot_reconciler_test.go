package app

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/selfupdate"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestSelfUpdateBootReconcilerWaitsForReadyzAndPublishesCompleted(t *testing.T) {
	t.Parallel()
	storageDir := t.TempDir()
	now := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	completedAt := now.Add(-5 * time.Second)
	initial := &selfupdate.JobState{
		JobID:           "job-boot-1",
		Action:          selfupdate.ActionApply,
		State:           selfupdate.JobPhaseSucceeded,
		PreviousVersion: "v0.4.0",
		TargetVersion:   "v0.5.0",
		ExpectedVersion: "v0.5.0",
		StartedAt:       now.Add(-30 * time.Second),
		UpdatedAt:       completedAt,
		CompletedAt:     &completedAt,
	}
	if err := selfupdate.WriteJobStateAtomic(storageDir, initial); err != nil {
		t.Fatalf("WriteJobStateAtomic: %v", err)
	}

	probe, err := health.NewProbeServer(&health.ProbeServerOptions{
		Listen:  "127.0.0.1:0",
		Version: "v0.5.0",
		Commit:  "bbbb2222",
		Evaluate: func(context.Context) []health.Finding {
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewProbeServer: %v", err)
	}

	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	sub := hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	defer sub.Close()

	reconciler := &selfUpdateBootReconciler{
		storagePath: storageDir,
		probe:       probe,
		hub:         hub,
		now:         func() time.Time { return now },
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	reconcileDone := make(chan struct{})
	go func() {
		defer close(reconcileDone)
		reconciler.Run(ctx)
	}()

	select {
	case <-reconcileDone:
		t.Fatal("reconciler exited before probe listener bound")
	case <-time.After(40 * time.Millisecond):
	}

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	probeDone := make(chan error, 1)
	go func() {
		probeDone <- probe.Serve(ctx, ln)
	}()

	select {
	case <-reconcileDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for boot reconciler to complete after probe bound")
	}

	var gotCompleted bool
	drainTimer := time.NewTimer(2 * time.Second)
	defer drainTimer.Stop()
	for !gotCompleted {
		select {
		case fr := <-sub.Frames():
			if fr.Stream == turn.HubStreamSystem && fr.Type == "system.update.completed" {
				var payload struct {
					JobID          string `json:"job_id"`
					State          string `json:"state"`
					CurrentVersion string `json:"current_version"`
				}
				if err := json.Unmarshal(fr.Payload, &payload); err != nil {
					t.Fatalf("decode completed payload: %v", err)
				}
				if payload.JobID == "job-boot-1" && payload.State == "succeeded" {
					gotCompleted = true
				}
			}
		case <-drainTimer.C:
			t.Fatal("timed out waiting for system.update.completed frame on HubStreamSystem")
		}
	}

	updated, exists, err := selfupdate.ReadJobStateVerified(storageDir)
	if err != nil || !exists {
		t.Fatalf("ReadJobStateVerified: exists=%v err=%v", exists, err)
	}
	if updated.NotifiedAt == nil {
		t.Fatal("expected notified_at to be stamped in state.json")
	}

	cancel()
	if err := <-probeDone; err != nil {
		t.Fatalf("probe.Serve error: %v", err)
	}
}

func TestResolveLoopbackProbeURLNormalizesLocalhost(t *testing.T) {
	t.Parallel()
	cases := []struct {
		listen string
		want   string
	}{
		{listen: "localhost:8281", want: "http://127.0.0.1:8281/readyz"},
		{listen: "LOCALHOST:9090", want: "http://127.0.0.1:9090/readyz"},
		{listen: "0.0.0.0:8281", want: "http://127.0.0.1:8281/readyz"},
		{listen: ":8281", want: "http://127.0.0.1:8281/readyz"},
		{listen: "[::]:8281", want: "http://[::1]:8281/readyz"},
		{listen: "127.0.0.1:8281", want: "http://127.0.0.1:8281/readyz"},
		{listen: "[::1]:8281", want: "http://[::1]:8281/readyz"},
	}
	for _, tc := range cases {
		got := resolveLoopbackProbeURL(tc.listen)
		if got != tc.want {
			t.Errorf("resolveLoopbackProbeURL(%q) = %q, want %q", tc.listen, got, tc.want)
		}
		if err := selfupdate.ValidateLoopbackReadyzURL(got); err != nil {
			t.Errorf("ValidateLoopbackReadyzURL(%q) failed: %v", got, err)
		}
	}
}
