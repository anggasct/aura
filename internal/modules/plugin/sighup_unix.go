//go:build unix

package plugin

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

func (r *PluginReconciler) startSignalRelay(ctx context.Context) func() {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-ch:
				r.TriggerWake()
			}
		}
	}()
	return func() {
		signal.Stop(ch)
		close(stop)
		<-done
	}
}
