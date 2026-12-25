package server

import (
	"context"
	"errors"
	"log/slog"
	"syscall"
	"testing"
	"time"
)

func TestIsShutdownRecognizesErrRestartRequested(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(ErrRestartRequested)
	if !IsShutdown(ctx) {
		t.Fatal("IsShutdown = false for ErrRestartRequested, want true")
	}
}

func TestRunReturnsErrRestartRequestedWithoutSelfSignal(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	var stopCause error
	listener := &mockListener{
		name: "http",
		start: func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			stopCause = context.Cause(ctx)
			close(stopped)
			return nil
		},
	}

	srv := New(Options{Logger: discardLogger(), ShutdownTimeout: 2 * time.Second})
	if err := srv.Add(listener); err != nil {
		t.Fatalf("Add: %v", err)
	}

	result := make(chan error, 1)
	go func() { result <- srv.Run(t.Context()) }()
	<-started

	srv.RequestRestart()

	select {
	case err := <-result:
		if !errors.Is(err, ErrRestartRequested) {
			t.Fatalf("Run error = %v, want ErrRestartRequested", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after RequestRestart")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("listener did not stop cleanly")
	}
	if !errors.Is(stopCause, ErrRestartRequested) {
		t.Fatalf("listener stop cause = %v, want ErrRestartRequested", stopCause)
	}
}

func TestRunExternalSIGTERMOverridesRestartDuringDrain(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	exitCh := make(chan int, 1)
	buf := &syncBuffer{}
	srv := New(Options{Logger: slog.New(slog.NewTextHandler(buf, nil)), ShutdownTimeout: 5 * time.Second})
	srv.exitFunc = func(code int) { exitCh <- code }

	listener := &mockListener{
		name: "slow",
		start: func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			<-release
			return nil
		},
	}
	if err := srv.Add(listener); err != nil {
		t.Fatalf("Add: %v", err)
	}

	result := make(chan error, 1)
	go func() { result <- srv.Run(t.Context()) }()
	<-started

	srv.RequestRestart()
	waitForLog(t, buf, "server restart requested")
	signalSelf(t, syscall.SIGTERM)
	waitForLog(t, buf, "received shutdown signal during restart")
	close(release)

	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("Run error = %v, want nil after external SIGTERM during restart", err)
		}
	case code := <-exitCh:
		t.Fatalf("first external SIGTERM during restart forced exit %d instead of draining cleanly", code)
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after drain")
	}
}

func TestRunExternalDoubleSIGTERMDuringRestartDrainForcesExit(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	exitCh := make(chan int, 1)
	buf := &syncBuffer{}
	srv := New(Options{Logger: slog.New(slog.NewTextHandler(buf, nil)), ShutdownTimeout: 5 * time.Second})
	srv.exitFunc = func(code int) { exitCh <- code }

	listener := &mockListener{
		name: "slow",
		start: func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			<-release
			return nil
		},
	}
	if err := srv.Add(listener); err != nil {
		t.Fatalf("Add: %v", err)
	}

	go func() { _ = srv.Run(t.Context()) }()
	<-started

	srv.RequestRestart()
	waitForLog(t, buf, "server restart requested")
	signalSelf(t, syscall.SIGTERM)
	waitForLog(t, buf, "received shutdown signal during restart")
	signalSelf(t, syscall.SIGTERM)

	select {
	case code := <-exitCh:
		if code != 143 {
			t.Fatalf("forced exit code = %d, want 143", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("second external SIGTERM during restart drain did not force exit")
	}
}

func TestPerformRestartDesktopSidecarAlwaysExits75(t *testing.T) {
	replaceCalled := false
	code := performRestartWith(
		"/usr/local/bin/aura",
		nil,
		[]string{"aura", "server"},
		[]string{"AURA_UPDATE_MODE=desktop_sidecar"},
		"desktop_sidecar",
		discardLogger(),
		func(string, error, []string, []string, *slog.Logger) int {
			replaceCalled = true
			return 0
		},
	)
	if code != ExitCodeRestartRequested {
		t.Fatalf("code = %d, want %d", code, ExitCodeRestartRequested)
	}
	if replaceCalled {
		t.Fatal("replace callback must not run in desktop_sidecar mode")
	}
}
