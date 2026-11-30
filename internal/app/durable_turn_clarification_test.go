//go:build durable

package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/clarify"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/toolcall"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

type countingClarifyChannel struct {
	runtimechannelhost.ChannelPort
	name  string
	opens atomic.Int32
}

func (c *countingClarifyChannel) Name() string { return c.name }
func (c *countingClarifyChannel) SetClarification(durable.ClarificationStore, durable.ClarificationResolver) {
}
func (c *countingClarifyChannel) OpenPrompt(context.Context, *durable.PendingClarification) (deliveryChannel, deliveryMessageID string, err error) {
	c.opens.Add(1)
	return durable.ClarificationChannelTelegram, "901", nil
}
func (c *countingClarifyChannel) EditPrompt(context.Context, *durable.PendingClarification) error {
	return nil
}
func (c *countingClarifyChannel) ClosePrompt(context.Context, *durable.PendingClarification) error {
	return nil
}

func TestDurableTurnClarificationRestartNoDuplicateAndServerExposesAskQuestion(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "durable-app-clarify.db")
	sqlitetest.Seed(t, path, durablesqlite.Schema())
	db, err := sqlite.Open(t.Context(), path, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	now := time.Now().UTC()
	clock := durabletest.NewManualClock(now)
	rt1, err := durablesqlite.New(&durablesqlite.Options{
		DB:           db,
		Logger:       slog.New(slog.DiscardHandler),
		Clock:        clock,
		PollInterval: 5 * time.Millisecond,
		StopGrace:    2 * time.Second,
	})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}

	ch := &countingClarifyChannel{name: "telegram:main"}
	bridge := newDurableClarificationBridge([]runtimechannelhost.ChannelPort{ch})
	store := durablesqlite.NewClarificationStore(db)
	resolver := durablesqlite.NewClarificationResolver(db, rt1, clock, bridge, bridge)
	bridge.bind(store, resolver)

	adapter := clarify.NewAdapter(&clarify.AdapterDeps{
		Store:         store,
		Opener:        bridge,
		Closer:        bridge,
		Clock:         clock,
		ScopeResolver: resolveClarificationScope,
	})
	broker, err := toolbroker.New(&toolbroker.Options{Clock: clock})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(clarify.NewToolProvider(adapter)); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	defNames := make([]string, 0, len(broker.Definitions()))
	for _, d := range broker.Definitions() {
		defNames = append(defNames, d.Name)
	}
	if !slices.Contains(defNames, clarify.ToolName) {
		t.Fatalf("broker definitions %v missing %s", defNames, clarify.ToolName)
	}

	parkedCh := make(chan struct{}, 4)
	resultCh := make(chan toolbroker.ToolResult, 1)
	errCh := make(chan error, 1)

	handler := func(ctx context.Context, inv durable.Invocation) error {
		scope := durable.NewTurnScope(inv)
		execCtx, ctrl := turn.NewDeadlineController(durable.WithTurnScope(ctx, scope), &turn.DeadlineControllerOptions{
			StartedAt:   now,
			TurnTimeout: 5 * time.Minute,
			Clock:       clock.Now,
			OnPark: func() {
				select {
				case parkedCh <- struct{}{}:
				default:
				}
			},
		})
		defer ctrl.Close()

		slot := toolcall.NewBatch(1, 1).Slot(0)
		defer slot.Close()
		res, execErr := broker.Execute(toolcall.With(execCtx, slot), &toolbroker.ToolRequest{
			RequestID:      "req-durable-clarify",
			TurnID:         inv.Run().Key,
			SessionID:      "sess-restart-1",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.Origin("telegram:main"),
			ReplyContext:   json.RawMessage(`{"chat_id":100,"message_thread_id":55,"from_id":42}`),
			ToolName:       clarify.ToolName,
			ToolVersion:    "v1",
			Arguments:      json.RawMessage(`{"questions":[{"prompt":"Which repo?","options":[{"label":"aura","recommended":true},{"label":"vault"}]}]}`),
			Trust:          approval.TrustOwnerInput,
		})
		if execErr != nil {
			if !durable.Preempted(ctx) {
				errCh <- execErr
			}
			return execErr
		}
		resultCh <- res
		return nil
	}

	rt1.RegisterHandler("clarify-restart", handler)
	if _, err := rt1.Start(t.Context(), durable.StartRequest{Handler: "clarify-restart", Key: "turn-restart-1", Payload: []byte(`{}`)}); err != nil {
		t.Fatalf("rt1.Start: %v", err)
	}
	host1Ctx, cancelHost1 := context.WithCancel(t.Context())
	host1Done := make(chan error, 1)
	go func() { host1Done <- rt1.Run(host1Ctx) }()

	select {
	case <-parkedCh:
	case runErr := <-errCh:
		cancelHost1()
		t.Fatalf("run failed before parking: %v", runErr)
	case <-time.After(5 * time.Second):
		cancelHost1()
		t.Fatalf("timed out waiting for clarification to park")
	}

	cancelHost1()
	<-host1Done

	openRec, found, err := store.GetActiveBySession(t.Context(), "sess-restart-1")
	if err != nil || !found || openRec.ScopeB != "55" {
		t.Fatalf("active clarification after stop = %+v (found=%v, err=%v), want ScopeB=55", openRec, found, err)
	}
	if ch.opens.Load() != 1 {
		t.Fatalf("OpenPrompt calls before restart = %d, want 1", ch.opens.Load())
	}

	clock.Advance(4 * time.Minute)
	if _, err := resolver.ResolveComplete(t.Context(), &durable.ResolveClarificationRequest{
		TokenID:    openRec.TokenID,
		Status:     durable.ClarificationStateAnswered,
		Answers:    []durable.ClarificationAnswer{{ID: "q1", Selected: []string{"aura"}}},
		ResolvedBy: principal.OwnerID,
	}); err != nil {
		t.Fatalf("ResolveComplete: %v", err)
	}

	rt2, err := durablesqlite.New(&durablesqlite.Options{
		DB:           db,
		Logger:       slog.New(slog.DiscardHandler),
		Clock:        clock,
		PollInterval: 5 * time.Millisecond,
		StopGrace:    2 * time.Second,
	})
	if err != nil {
		t.Fatalf("durablesqlite.New (rt2): %v", err)
	}
	rt2.RegisterHandler("clarify-restart", handler)
	host2Ctx, cancelHost2 := context.WithCancel(t.Context())
	defer cancelHost2()
	host2Done := make(chan error, 1)
	go func() { host2Done <- rt2.Run(host2Ctx) }()
	t.Cleanup(func() {
		cancelHost2()
		<-host2Done
	})

	select {
	case res := <-resultCh:
		if res.Class != toolbroker.ResultOK || !strings.Contains(string(res.Output), `"aura"`) {
			t.Fatalf("resumed result = %+v (%s)", res, res.Output)
		}
	case runErr := <-errCh:
		t.Fatalf("resumed run error: %v", runErr)
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for resumed clarification result")
	}
	if ch.opens.Load() != 1 {
		t.Fatalf("OpenPrompt calls after restart = %d, want 1 (zero duplicates)", ch.opens.Load())
	}
}
