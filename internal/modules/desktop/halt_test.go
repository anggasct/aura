package desktop_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/anggasct/aura/internal/modules/desktop"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type toggleDesktopHaltGate struct {
	halted atomic.Bool
}

func (g *toggleDesktopHaltGate) IsHalted(_ context.Context, _ string) (bool, error) {
	return g.halted.Load(), nil
}

func TestDesktopServiceHaltGateBlocksStartAndActions(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(ctx, ":memory:", sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	history, err := sqlite.History(desktop.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	if err := sqlite.Migrate(ctx, db, history); err != nil {
		t.Fatalf("sqlite.Migrate: %v", err)
	}

	gate := &toggleDesktopHaltGate{}
	gate.halted.Store(true)
	cfg := desktop.Default()
	cfg.Enabled = true
	mod, err := desktop.New(&desktop.Deps{
		Config:   cfg,
		DB:       db,
		HaltGate: gate,
	})
	if err != nil {
		t.Fatalf("desktop.New: %v", err)
	}
	_, startErr := mod.Service().StartSession(ctx, &desktop.StartSessionInput{
		OwnerID:               principal.OwnerID,
		ConversationSessionID: "sess-1",
		Origin:                "app",
		IsOwnerPersona:        true,
		Target:                desktop.TargetVirtual,
	})
	if !fault.HasCode(startErr, halt.ErrorCodeAuraStopped) {
		t.Fatalf("StartSession while halted err = %v, want %q", startErr, halt.ErrorCodeAuraStopped)
	}
}
