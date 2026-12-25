package cli

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"

	"github.com/spf13/cobra"

	"github.com/anggasct/aura/internal/app"
	"github.com/anggasct/aura/internal/platform/logging"
)

func ExecuteContext(ctx context.Context, interrupts <-chan os.Signal, args ...string) int {
	effective := args
	if len(effective) == 0 {
		effective = os.Args[1:]
	}
	root := NewRootCommand()
	root.SetArgs(effective)
	ctx = app.WithInterrupts(ctx, interrupts)
	executionCtx, interrupted, stopInterrupts := contextForCommand(ctx, root, effective, interrupts)
	err := root.ExecuteContext(executionCtx)
	stopInterrupts()
	if app.IsRestartRequested(err) && (ctx.Err() != nil || interrupted()) {
		err = app.NonRestartError(err)
	}
	if msgErr := app.NonRestartError(err); msgErr != nil {
		fmt.Fprintln(os.Stderr, "aura:", logging.SanitizeText(msgErr.Error()))
	}
	return app.ExitCode(root, effective, err)
}

func contextForCommand(ctx context.Context, root *cobra.Command, args []string, signals <-chan os.Signal) (executionCtx context.Context, interrupted func() bool, stop func()) {
	never := func() bool { return false }
	command, _, err := root.Find(args)
	if err != nil || command.Name() == "chat" {
		return ctx, never, func() {}
	}
	if signals == nil {
		return ctx, never, func() {}
	}
	interruptCtx, cancel := context.WithCancelCause(ctx)
	var gotInterrupt atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case sig, ok := <-signals:
			if ok {
				gotInterrupt.Store(true)
				cancel(app.SignalCause(sig))
			}
		case <-interruptCtx.Done():
		}
	}()
	return interruptCtx, gotInterrupt.Load, func() {
		cancel(nil)
		<-done
	}
}
