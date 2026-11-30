//go:build durable

package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/toolbroker/toolbrokertest"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeadk "github.com/anggasct/aura/internal/platform/turn/adk"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const durableApprovalFirstLifeEnv = "AURA_DURABLE_APPROVAL_FIRST_LIFE"

type durableApprovalLifePlan struct {
	Database string `json:"database"`
	Ledger   string `json:"ledger"`
	Life     int    `json:"life"`
}

func openDurableApprovalLife(t *testing.T, plan durableApprovalLifePlan) (*sql.DB, *durablesqlite.Runtime, *runtimeengine.Engine, *turnLedger) {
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
	bridge := newDurableApprovalBridge(cardStore, nil, nil, nil, events, durable.RealClock(), logger)
	bridge.httpEnabled = true

	journal, err := effect.NewJournal(db, effect.Options{Logger: logger, Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("effect.NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect.NewExecutor: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		Effects:          effects,
		DurableApprovals: bridge,
		HostCapabilities: capabilitytest.Host(t),
		Clock:            durable.RealClock(),
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	schema := json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`)
	toolbrokertest.Register(t, broker, toolbrokertest.Stub{
		Name:             "durable-tool",
		RequiresApproval: true,
		Effectful:        true,
		Run: func(_ context.Context, _ *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
			if _, recErr := ledger.record(executions("durable-tool"), "ran"); recErr != nil {
				return toolbroker.ToolResult{}, recErr
			}
			return toolbroker.ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
		},
	})

	builtin := &ledgerTools{
		broker: broker,
		ledger: ledger,
		defs: []runtimeadk.BuiltinToolDefinition{{
			Name:    "durable-tool",
			Version: stubToolVersion,
			Schema:  schema,
		}},
	}
	model := &scriptedModel{
		ledger: ledger,
		steps:  []string{"durable-tool", textStep},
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
	return db, rt, engine, ledger
}

func TestDurableApprovalFirstLife(t *testing.T) {
	raw := os.Getenv(durableApprovalFirstLifeEnv)
	if raw == "" {
		return
	}
	var plan durableApprovalLifePlan
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		t.Fatalf("decode durableApprovalLifePlan: %v", err)
	}
	plan.Life = 1
	_, _, engine, _ := openDurableApprovalLife(t, plan)
	go func() {
		for range engine.Run(context.WithoutCancel(t.Context()), &turn.TurnRequest{
			TurnID:         "turn-appr-1",
			SessionID:      suiteSession,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.Origin(principal.ChannelHTTP),
			Parts:          []runtimeingress.InputPart{{Text: "run durable tool"}},
		}) {
		}
	}()
	<-t.Context().Done()
}

func TestDurableApprovalSurvivesKilledProcess(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "durable-approval-killed.db")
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

	plan := durableApprovalLifePlan{Database: dbPath, Ledger: ledgerDir, Life: 1}
	encoded, err := json.Marshal(plan)
	if err != nil {
		t.Fatalf("marshal plan: %v", err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.v", "-test.run=^TestDurableApprovalFirstLife$")
	cmd.Env = append(os.Environ(), durableApprovalFirstLifeEnv+"="+string(encoded))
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

	cardStore := durablesqlite.NewApprovalCardStore(db)
	var pendingCard durable.ApprovalCard
	waitDeadline := time.Now().Add(10 * time.Second)
	for {
		cards, listErr := cardStore.ListOpenCards(t.Context(), suiteSession, 10)
		var waitCount int
		_ = db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM durable_wait WHERE run_key = ? AND outcome = 'pending'`, "turn-appr-1").Scan(&waitCount)
		if listErr == nil && len(cards) == 1 && waitCount == 1 {
			pendingCard = cards[0]
			break
		}
		if time.Now().After(waitDeadline) {
			events := turnEvents(t, db, "turn-appr-1")
			var kinds []string
			for i := range events {
				kinds = append(kinds, events[i].Kind+":"+string(events[i].Payload))
			}
			t.Fatalf("timed out waiting for pending durable approval card (cards=%d, waits=%d, events=%v)", len(cards), waitCount, kinds)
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

	ledger := &turnLedger{dir: ledgerDir}
	ledger.requireCount(t, executions("durable-tool"), 0)

	if pendingCard.Channel != durable.ApprovalChannelHTTP || pendingCard.State != durable.ApprovalCardStatePending {
		t.Fatalf("pendingCard = %+v, want channel=http state=pending", pendingCard)
	}
	if len(pendingCard.ArgumentsDigest) != 64 {
		sum := sha256.Sum256([]byte(pendingCard.CardText))
		t.Fatalf("invalid ArgumentsDigest %q (example %s)", pendingCard.ArgumentsDigest, hex.EncodeToString(sum[:]))
	}

	plan.Life = 2
	db2, rt2, engine2, _ := openDurableApprovalLife(t, plan)
	resolver := durablesqlite.NewApprovalResolver(db2, rt2, durable.RealClock(), nil, nil, nil)
	if _, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
		TokenID:         pendingCard.TokenID,
		Action:          durable.ApprovalActionApprove,
		ArgumentsDigest: pendingCard.ArgumentsDigest,
		PreviewDigest:   pendingCard.PreviewDigest,
		ResolvedBy:      principal.OwnerID,
		CheckDigest:     true,
	}); err != nil {
		t.Fatalf("resolver.Resolve: %v", err)
	}
	if err := engine2.RecoverTurns(t.Context()); err != nil {
		t.Fatalf("RecoverTurns: %v", err)
	}

	events := waitTerminal(t, db2, "turn-appr-1")
	requireCompletedOnce(t, events)
	if n := countKind(events, turn.EventKindApprovalRequired); n != 1 {
		t.Errorf("approval.required events = %d, want 1", n)
	}

	execs := ledger.records(t, executions("durable-tool"))
	if len(execs) != 1 || execs[0].Life != 2 {
		t.Fatalf("durable-tool executions = %+v, want 1 execution in life 2", execs)
	}

	var cardCount int
	if err := db2.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM durable_approval_card`).Scan(&cardCount); err != nil {
		t.Fatalf("count durable_approval_card: %v", err)
	}
	if cardCount != 1 {
		t.Fatalf("durable_approval_card count = %d, want 1 (zero duplicate cards on replay)", cardCount)
	}
}
