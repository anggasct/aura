package app

import (
	"context"
	"encoding/json"
	"iter"
	"log/slog"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnops "github.com/anggasct/aura/internal/platform/turn/ops"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestSessionsModeAvailableEvenWhenReplayDisabled(t *testing.T) {
	t.Parallel()
	cfg := appconfig.Default()
	cfg.Replay.Enabled = false

	catalogs := enabledOperationCatalogs(&cfg)
	var sessionsCatalog *operation.Catalog
	for i := range catalogs {
		if catalogs[i].Group.Name == turnops.GroupName {
			sessionsCatalog = &catalogs[i]
			break
		}
	}
	if sessionsCatalog == nil {
		t.Fatal("sessions group missing when replay.enabled=false")
	}
	found := map[string]bool{}
	for _, d := range sessionsCatalog.Descriptors {
		found[d.ID] = true
	}
	if !found[turnops.OperationMode] {
		t.Fatalf("sessions.mode missing when replay.enabled=false: %v", found)
	}
	for _, hidden := range []string{turnops.OperationFork, turnops.OperationReplay, turnops.OperationTranscript, turnops.OperationExport} {
		if found[hidden] {
			t.Fatalf("%s must be filtered out when replay.enabled=false", hidden)
		}
	}
}

func TestSessionsModeCommandOperationsE2E(t *testing.T) {
	t.Parallel()
	cfg := appconfig.Default()
	cfg.Runtime.DeliveryMode = turn.DeliveryModeQueue
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Now().UTC().Truncate(time.Millisecond)
	sessID := "main/discord:owner/dm:42"
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID:        sessID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}

	cliApp := &App{
		result: &appconfig.LoadResult{Config: &cfg},
		db:     db,
	}
	reg, err := cliApp.commandOperations(t.Context())
	if err != nil {
		t.Fatalf("commandOperations: %v", err)
	}

	caller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		SessionID:   sessID,
		Direct:      true,
	}
	res, err := reg.Invoke(t.Context(), turnops.OperationMode, &operation.Call{
		Caller: caller,
		Input:  json.RawMessage(`{"mode":"steer"}`),
	})
	if err != nil {
		t.Fatalf("sessions.mode steer: %v", err)
	}
	var modeRes turnops.ModeResult
	if err := json.Unmarshal(res.Data, &modeRes); err != nil {
		t.Fatalf("decode mode result: %v", err)
	}
	if modeRes.EffectiveMode != turn.DeliveryModeSteer || !modeRes.Updated {
		t.Fatalf("modeRes = %+v, want steer updated", modeRes)
	}
	stored, err := turnstore.NewTurnStore(db).SessionDeliveryMode(t.Context(), sessID)
	if err != nil || stored != turn.DeliveryModeSteer {
		t.Fatalf("stored delivery mode = (%q, %v), want steer", stored, err)
	}
}

type steerGateExecutor struct {
	entered  chan struct{}
	release  chan struct{}
	consumed chan []turn.SteerInput
}

func (e *steerGateExecutor) Execute(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(yield func(turn.Event, error) bool) {
		close(e.entered)
		select {
		case <-e.release:
		case <-ctx.Done():
			yield(turn.Event{}, ctx.Err())
			return
		}
		if src := turn.SteerSourceFrom(ctx); src != nil {
			items, err := src.ConsumePending(ctx, req.SessionID, req.TurnID, 1, 16)
			if err == nil {
				e.consumed <- items
			}
		}
		yield(turn.Event{
			Kind:    turn.EventKindMessageCompleted,
			Payload: json.RawMessage(`{"text":"done"}`),
		}, nil)
	}
}

func TestAppTurnSubmitterSteerAndLiveHubE2E(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	now := time.Now().UTC().Truncate(time.Millisecond)
	sessID := "main/app:owner/dm:live-steer"
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{
		ID:        sessID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	ts := turnstore.NewTurnStore(db)
	if err := ts.SetSessionDeliveryMode(t.Context(), sessID, turn.DeliveryModeSteer); err != nil {
		t.Fatalf("SetSessionDeliveryMode: %v", err)
	}

	rt, err := durablesqlite.New(&durablesqlite.Options{
		DB:           db,
		Logger:       slog.New(slog.DiscardHandler),
		PollInterval: 10 * time.Millisecond,
		HostTTL:      time.Second,
		StopGrace:    2 * time.Second,
	})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	sessionStore, err := durablesqlite.NewSessionStore(&durablesqlite.SessionStoreOptions{DB: db, Turns: ts})
	if err != nil {
		t.Fatalf("durablesqlite.NewSessionStore: %v", err)
	}

	liveEvents := turn.NewEventBus(slog.New(slog.DiscardHandler))
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	_ = liveEvents.Subscribe(func(ev *turn.Event) {
		if ev == nil || ev.SessionID == "" {
			return
		}
		hub.Publish(principal.OwnerID, &turn.HubFrame{
			Stream:     turn.HubStreamChat,
			Type:       ev.Kind,
			SessionID:  ev.SessionID,
			SessionSeq: ev.Sequence,
			TurnID:     ev.TurnID,
			Payload:    ev.Payload,
		})
	})

	exec := &steerGateExecutor{
		entered:  make(chan struct{}),
		release:  make(chan struct{}),
		consumed: make(chan []turn.SteerInput, 1),
	}
	eng, err := runtimeengine.New(&runtimeengine.Deps{
		Config:   appconfig.Default().Runtime,
		Events:   turnstore.NewEventStore(db),
		Dedupe:   turnstore.NewDedupeStore(db),
		Executor: exec,
		Durable: &runtimeengine.DurableConfig{
			Sessions: sessionStore,
			Runtime:  rt,
		},
		LiveEvents: liveEvents,
	})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}

	hostCtx, stopHost := context.WithCancel(context.WithoutCancel(t.Context()))
	hostDone := make(chan error, 1)
	go func() { hostDone <- rt.Run(hostCtx) }()
	t.Cleanup(func() {
		stopHost()
		<-hostDone
	})

	sub := hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	defer sub.Close()

	submitter := &appTurnSubmitter{engine: eng, hub: hub, logger: slog.New(slog.DiscardHandler)}
	first, err := submitter.Submit(t.Context(), &turn.TurnRequest{
		TurnID:         "turn-live-1",
		SessionID:      sessID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		Parts:          []runtimeingress.InputPart{{Text: "first"}},
	})
	if err != nil {
		t.Fatalf("Submit first: %v", err)
	}
	if first.Steered || first.TurnID != "turn-live-1" {
		t.Fatalf("first submit = %+v, want non-steered turn-live-1", first)
	}
	<-exec.entered

	second, err := submitter.Submit(t.Context(), &turn.TurnRequest{
		TurnID:         "turn-live-2",
		SessionID:      sessID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
		Parts:          []runtimeingress.InputPart{{Text: "pivot now"}},
	})
	if err != nil {
		t.Fatalf("Submit steer: %v", err)
	}
	if !second.Steered || second.SteerID == "" || second.TurnID != "turn-live-1" {
		t.Fatalf("second submit = %+v, want steered against turn-live-1", second)
	}

	var sawSteeredFrame bool
	deadline := time.After(3 * time.Second)
	for !sawSteeredFrame {
		select {
		case frame := <-sub.Frames():
			if frame.Type == turn.EventKindTurnSteered && frame.SessionID == sessID && frame.TurnID == "turn-live-1" {
				if sp, ok := turn.DecodeSteerPayload(frame.Payload); ok && sp.SteerID == second.SteerID && sp.TargetTurnID == "turn-live-1" {
					sawSteeredFrame = true
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for live turn.steered frame on SessionHub")
		}
	}

	close(exec.release)
	select {
	case items := <-exec.consumed:
		if len(items) != 1 || items[0].SteerID != second.SteerID {
			t.Fatalf("consumed steers = %+v, want steer %q", items, second.SteerID)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for active turn to consume pending steer")
	}

	completeDeadline := time.After(3 * time.Second)
	for {
		select {
		case frame := <-sub.Frames():
			if frame.Type == turn.EventKindTurnCompleted && frame.TurnID == "turn-live-1" {
				if err := eng.Shutdown(t.Context()); err != nil {
					t.Fatalf("engine Shutdown: %v", err)
				}
				return
			}
		case <-completeDeadline:
			t.Fatal("timed out waiting for turn-live-1 completion")
		}
	}
}
