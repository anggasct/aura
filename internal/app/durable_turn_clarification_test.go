//go:build durable

package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/clarify"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/toolcall"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeadk "github.com/anggasct/aura/internal/platform/turn/adk"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type countingClarifyChannel struct {
	runtimechannelhost.ChannelPort
	name  string
	opens atomic.Int32
}

func (c *countingClarifyChannel) ChannelName() string { return c.name }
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

const durableClarificationFirstLifeEnv = "AURA_DURABLE_CLARIFICATION_FIRST_LIFE"

type durableClarificationLifePlan struct {
	Database string `json:"database"`
	Ledger   string `json:"ledger"`
	Life     int    `json:"life"`
}

func openDurableClarificationLife(t *testing.T, plan durableClarificationLifePlan) (*sql.DB, *durablesqlite.Runtime, *runtimeengine.Engine) {
	t.Helper()
	db, err := sqlite.Open(t.Context(), plan.Database, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	logger := slog.New(slog.DiscardHandler)
	ledger := &turnLedger{dir: plan.Ledger, life: plan.Life}
	rt := newSuiteRuntime(t, db)
	sessions, err := durablesqlite.NewSessionStore(&durablesqlite.SessionStoreOptions{DB: db, Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewSessionStore: %v", err)
	}
	events := turnstore.NewEventStore(db)
	cardStore := durablesqlite.NewApprovalCardStore(db)
	clarifyStore := durablesqlite.NewClarificationStore(db)
	bridge := newDurableClarificationBridge(nil)

	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities: capabilitytest.Host(t),
		Clock:            durable.RealClock(),
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	adapter := clarify.NewAdapter(&clarify.AdapterDeps{
		Store:         clarifyStore,
		Opener:        bridge,
		Closer:        bridge,
		Clock:         durable.RealClock(),
		ScopeResolver: resolveClarificationScope,
	})
	if err := broker.RegisterProvider(clarify.NewToolProvider(adapter)); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	def := clarify.ToolDefinition()
	builtin := &ledgerTools{
		broker: broker,
		ledger: ledger,
		defs: []runtimeadk.BuiltinToolDefinition{{
			Name:        def.Name,
			Version:     def.Version,
			Description: def.Description,
			Schema:      def.Schema,
		}},
	}
	model := &scriptedModel{
		ledger: ledger,
		steps:  []string{clarify.ToolName, textStep},
		args: map[string]map[string]any{
			clarify.ToolName: {
				"questions": []any{
					map[string]any{
						"id":     "q1",
						"prompt": "Which repository should I target?",
						"options": []any{
							map[string]any{"label": "aura", "recommended": true},
							map[string]any{"label": "vault"},
						},
					},
				},
			},
		},
	}
	executor, err := runtimeadk.NewADKExecutor(
		"aura",
		model.Name(),
		auramodel.Set{model.Name(): model},
		turnstore.NewSessionService(db),
		builtin,
		nil,
		logger,
		runtimeadk.WithBuiltinToolExecutor(builtin),
	)
	if err != nil {
		t.Fatalf("NewADKExecutor: %v", err)
	}
	engine, err := runtimeengine.New(&runtimeengine.Deps{
		Events:         events,
		Dedupe:         turnstore.NewDedupeStore(db),
		Executor:       executor,
		Logger:         logger,
		Config:         engineLimits(4, 16),
		DefaultAgentID: "main",
		Durable: &runtimeengine.DurableConfig{
			Sessions:      sessions,
			Runtime:       rt,
			ApprovalCards: cardStore,
			PendingWaits:  durable.CompositePendingWaitSource(cardStore, clarifyStore),
		},
		LiveEvents: turn.NewEventBus(logger),
	})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}
	serveRuntime(t, rt)
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), suiteStopBound)
		defer cancel()
		if err := engine.Shutdown(shutdownCtx); err != nil {
			t.Errorf("engine.Shutdown: %v", err)
		}
	})
	return db, rt, engine
}

func TestDurableClarificationFirstLife(t *testing.T) {
	raw := os.Getenv(durableClarificationFirstLifeEnv)
	if raw == "" {
		return
	}
	var plan durableClarificationLifePlan
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		t.Fatalf("decode durableClarificationLifePlan: %v", err)
	}
	plan.Life = 1
	_, _, engine := openDurableClarificationLife(t, plan)
	go func() {
		for range engine.Run(context.WithoutCancel(t.Context()), &turn.TurnRequest{
			TurnID:         "turn-clrf-killed-1",
			SessionID:      suiteSession,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginHTTP,
			Parts:          []runtimeingress.InputPart{{Text: "clarify target repo"}},
		}) {
		}
	}()
	<-t.Context().Done()
}

func TestDurableClarificationSurvivesKilledProcess(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "durable-clarification-killed.db")
	ledgerDir := filepath.Join(dir, "ledger")
	if err := os.MkdirAll(ledgerDir, 0o700); err != nil {
		t.Fatalf("MkdirAll ledger: %v", err)
	}
	sqlitetest.Seed(t, dbPath, Schemas()...)
	db, err := sqlite.Open(t.Context(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{ID: suiteSession, OwnerID: principal.OwnerID}); err != nil {
		t.Fatalf("Create session: %v", err)
	}

	plan := durableClarificationLifePlan{Database: dbPath, Ledger: ledgerDir, Life: 1}
	encoded, err := json.Marshal(plan)
	if err != nil {
		t.Fatalf("marshal plan: %v", err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.v", "-test.run=^TestDurableClarificationFirstLife$")
	cmd.Env = append(os.Environ(), durableClarificationFirstLifeEnv+"="+string(encoded))
	var childOut bytes.Buffer
	cmd.Stdout = &childOut
	cmd.Stderr = &childOut
	if err := cmd.Start(); err != nil {
		t.Fatalf("start first life: %v", err)
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("first life output:\n%s", childOut.String())
		}
	})

	clarifyStore := durablesqlite.NewClarificationStore(db)
	var pending durable.PendingClarification
	waitDeadline := time.Now().Add(10 * time.Second)
	for {
		items, listErr := clarifyStore.ListOpen(t.Context(), suiteSession, 10)
		var waitCount int
		_ = db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM durable_wait WHERE run_key = ? AND outcome = 'pending'`, "turn-clrf-killed-1").Scan(&waitCount)
		if listErr == nil && len(items) == 1 && waitCount == 1 {
			pending = items[0]
			break
		}
		if time.Now().After(waitDeadline) {
			events := turnEvents(t, db, "turn-clrf-killed-1")
			var kinds []string
			for i := range events {
				kinds = append(kinds, events[i].Kind+":"+string(events[i].Payload))
			}
			t.Fatalf("timed out waiting for pending clarification (items=%d, waits=%d, events=%v)", len(items), waitCount, kinds)
		}
		select {
		case <-t.Context().Done():
			t.Fatalf("context cancelled: %v", t.Context().Err())
		case <-time.After(suiteTick):
		}
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("SIGKILL first life: %v", err)
	}
	_ = cmd.Wait()
	status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("first life exited with %v, want SIGKILL", cmd.ProcessState)
	}

	if pending.Channel != durable.ClarificationChannelHTTP || pending.State != durable.ClarificationStatePending {
		t.Fatalf("pending = %+v, want channel=http state=pending", pending)
	}

	plan.Life = 2
	db2, rt2, engine2 := openDurableClarificationLife(t, plan)
	resolver := durablesqlite.NewClarificationResolver(db2, rt2, durable.RealClock(), nil, nil)
	if _, err := resolver.ResolveComplete(t.Context(), &durable.ResolveClarificationRequest{
		TokenID:    pending.TokenID,
		Status:     durable.ClarificationStateAnswered,
		Answers:    []durable.ClarificationAnswer{{ID: "q1", Selected: []string{"aura"}}},
		ResolvedBy: principal.OwnerID,
	}); err != nil {
		t.Fatalf("resolver.ResolveComplete: %v", err)
	}
	if err := engine2.RecoverTurns(t.Context()); err != nil {
		t.Fatalf("RecoverTurns: %v", err)
	}

	events := waitTerminal(t, db2, "turn-clrf-killed-1")
	requireCompletedOnce(t, events)

	var clarifyCount int
	if err := db2.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM pending_clarification`).Scan(&clarifyCount); err != nil {
		t.Fatalf("count pending_clarification: %v", err)
	}
	if clarifyCount != 1 {
		t.Fatalf("pending_clarification count = %d, want 1 (zero duplicate prompts on replay)", clarifyCount)
	}
}
