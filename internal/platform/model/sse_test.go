package model

import (
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"
)

func TestScanSSE_IdleTimerResetsOnlyOnPayloadLines(t *testing.T) {
	t.Parallel()

	t.Run("keepalive comments alone do not prevent idle timeout", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			pr, pw := io.Pipe()
			defer func() { _ = pr.Close() }()

			done := make(chan struct{})
			go func() {
				defer close(done)
				defer func() { _ = pw.Close() }()
				ticker := time.NewTicker(15 * time.Millisecond)
				defer ticker.Stop()
				for range 10 {
					<-ticker.C
					if _, err := io.WriteString(pw, ": keepalive\n\n"); err != nil {
						return
					}
				}
			}()

			err := scanSSE(t.Context(), pr, 50*time.Millisecond, func(_ []byte) error {
				return nil
			})
			if !errors.Is(err, ErrStreamIdle) {
				t.Fatalf("scanSSE err = %v, want ErrStreamIdle", err)
			}
			_ = pw.Close()
			<-done
		})
	})

	t.Run("data lines reset idle timer and allow stream to complete", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			pr, pw := io.Pipe()
			defer func() { _ = pr.Close() }()

			go func() {
				defer func() { _ = pw.Close() }()
				for range 4 {
					time.Sleep(30 * time.Millisecond)
					if _, err := io.WriteString(pw, "data: chunk\n\n"); err != nil {
						return
					}
				}
			}()

			var got []string
			err := scanSSE(t.Context(), pr, 60*time.Millisecond, func(data []byte) error {
				got = append(got, string(data))
				return nil
			})
			if err != nil {
				t.Fatalf("scanSSE err = %v, want nil", err)
			}
			if len(got) != 4 {
				t.Fatalf("events = %d, want 4", len(got))
			}
		})
	})

	t.Run("event lines reset idle timer", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			pr, pw := io.Pipe()
			defer func() { _ = pr.Close() }()

			go func() {
				defer func() { _ = pw.Close() }()
				for range 3 {
					time.Sleep(30 * time.Millisecond)
					if _, err := io.WriteString(pw, "event: content_block_delta\n"); err != nil {
						return
					}
				}
				time.Sleep(30 * time.Millisecond)
				_, _ = io.WriteString(pw, "data: done\n\n")
			}()

			var got []string
			err := scanSSE(t.Context(), pr, 60*time.Millisecond, func(data []byte) error {
				got = append(got, string(data))
				return nil
			})
			if err != nil {
				t.Fatalf("scanSSE err = %v, want nil", err)
			}
			if len(got) != 1 || got[0] != "done" {
				t.Fatalf("events = %v, want [done]", got)
			}
		})
	})
}
