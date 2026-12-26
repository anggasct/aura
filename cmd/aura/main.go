package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/anggasct/aura/internal/cli"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/server"
)

func main() {
	if sandbox.IsChild(os.Args) {
		os.Exit(sandbox.RunChild())
		return
	}
	if isConnectorDispatch(os.Args) {
		os.Exit(runBuiltInConnector(os.Args[2:]))
		return
	}
	execPath, execErr := server.ResolveExecutablePath()
	ctx, cancel := context.WithCancelCause(context.Background())
	terms := make(chan os.Signal, 1)
	termsDone := make(chan struct{})
	signal.Notify(terms, syscall.SIGTERM)
	go func() {
		defer close(termsDone)
		if sig, ok := <-terms; ok {
			cancel(&server.SignalCause{Signal: sig})
		}
	}()
	interrupts := make(chan os.Signal, 2)
	signal.Notify(interrupts, os.Interrupt)
	code := cli.ExecuteContext(ctx, interrupts)
	signal.Stop(terms)
	close(terms)
	<-termsDone
	signal.Stop(interrupts)
	externalSignal := ctx.Err() != nil || hasPendingSignal(interrupts)
	cancel(nil)
	if code == server.ExitCodeRestartRequested {
		if externalSignal {
			os.Exit(0)
			return
		}
		code = server.PerformRestart(execPath, execErr, os.Args, os.Environ(), os.Getenv("AURA_UPDATE_MODE"), nil)
	}
	os.Exit(code)
}

func hasPendingSignal(channels ...<-chan os.Signal) bool {
	for _, ch := range channels {
		select {
		case <-ch:
			return true
		default:
		}
	}
	return false
}
