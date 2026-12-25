package broadcast_test

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/broadcast"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type hotReloadSender struct {
	mu       sync.Mutex
	requests []broadcast.SendRequest
}

func (s *hotReloadSender) Send(_ context.Context, req *broadcast.SendRequest) (broadcast.SendOutcome, error) {
	s.mu.Lock()
	s.requests = append(s.requests, *req)
	s.mu.Unlock()
	return broadcast.SendOutcome{
		Succeeded: true,
	}, nil
}

func (s *hotReloadSender) Requests() []broadcast.SendRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]broadcast.SendRequest, len(s.requests))
	copy(out, s.requests)
	return out
}

func TestModuleHotReloadUpdatesRunnerRoutesAndOwnerDestination(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "broadcast.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), effect.Schema(), broadcast.Schema())
	db, err := dbsqlite.Open(ctx, dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer func() { _ = db.Close() }()

	clock := durable.RealClock()
	rtOpts := durablesqlite.HostOptions(db, slog.New(slog.DiscardHandler), time.Second)
	rtOpts.Clock = clock
	rtOpts.PollInterval = 15 * time.Millisecond
	rt, err := durablesqlite.New(rtOpts)
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	rt.DeclareHandlers(broadcast.HandlerName)

	sender := &hotReloadSender{}
	initCfg := broadcast.Default()
	initCfg.Timezone = "UTC"
	initCfg.QuietHours.Enabled = false
	initCfg.MinDispatchGap = configkit.Duration(0)
	initCfg.Destinations = map[string]string{}
	initCfg.OwnerDestination = ""

	mod, err := broadcast.New(&broadcast.ModuleDeps{
		Config:  initCfg,
		DB:      db,
		Senders: map[string]broadcast.Sender{"app": sender},
		Runtime: rt,
		Clock:   clock,
		Logger:  slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("broadcast.New: %v", err)
	}
	rt.RegisterHandler(broadcast.HandlerName, mod.Handle)
	if err := rt.Acquire(ctx); err != nil {
		t.Fatalf("rt.Acquire: %v", err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		done <- rt.Run(runCtx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	if got := mod.Broadcaster().OwnerDestination(); got != "" {
		t.Fatalf("initial OwnerDestination = %q, want empty", got)
	}
	if alias, route := mod.Broadcaster().OwnerRoute(); alias != "" || route != "" {
		t.Fatalf("initial OwnerRoute = (%q, %q), want empty", alias, route)
	}

	nextCfg := initCfg
	nextCfg.Destinations = map[string]string{"ops": "app"}
	nextCfg.OwnerDestination = "ops"
	if err := mod.ApplyConfig(&nextCfg); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}

	if got := mod.Broadcaster().OwnerDestination(); got != "ops" {
		t.Fatalf("reloaded OwnerDestination = %q, want ops", got)
	}
	if alias, route := mod.Broadcaster().OwnerRoute(); alias != "ops" || route != "app" {
		t.Fatalf("reloaded OwnerRoute = (%q, %q), want (ops, app)", alias, route)
	}

	item, _, err := mod.Broadcaster().Submit(ctx, &broadcast.Notification{
		Producer:         "test",
		IdempotencyKey:   "hotreload-item-1",
		Priority:         broadcast.PriorityUrgent,
		DestinationAlias: "ops",
		ContentJSON:      `{"text":"hello after reload"}`,
		CreatedAt:        time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("Submit after reload: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var loaded broadcast.FullItem
	for time.Now().Before(deadline) {
		var found bool
		loaded, found, err = mod.Store().Load(ctx, item.ID)
		if err != nil {
			t.Fatalf("Store.Load: %v", err)
		}
		if found && loaded.State == broadcast.StateSucceeded {
			break
		}
		if found && loaded.State == broadcast.StateFailed {
			t.Fatalf("item settled failed after hot reload: %+v", loaded)
		}
		time.Sleep(25 * time.Millisecond)
	}

	if loaded.State != broadcast.StateSucceeded {
		st, stErr := rt.Status(ctx, durable.RunRef{Key: item.ID})
		t.Fatalf("final item state = %q, want %q (durable status=%+v err=%v)", loaded.State, broadcast.StateSucceeded, st, stErr)
	}
	reqs := sender.Requests()
	if len(reqs) != 1 || reqs[0].DestinationAlias != "ops" || reqs[0].Text != "hello after reload" {
		t.Fatalf("unexpected delivered requests: %+v", reqs)
	}
}
