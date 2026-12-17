//go:build e2e

package terminal_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"iter"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/terminal"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	"github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/turn/turntest"
	"github.com/anggasct/aura/internal/platform/usage"
)

type e2eBrokerExecutor struct {
	broker   *toolbroker.Broker
	toolName string
	args     json.RawMessage
	answer   string
}

func (e *e2eBrokerExecutor) Execute(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(yield func(turn.Event, error) bool) {
		_, err := e.broker.Execute(ctx, &toolbroker.ToolRequest{
			RequestID:             "call-e2e-1",
			TurnID:                req.TurnID,
			SessionID:             req.SessionID,
			PrincipalID:           req.PrincipalID,
			ToolName:              e.toolName,
			ToolVersion:           auratools.Version,
			Arguments:             e.args,
			Capabilities:          []string{"exec-linux"},
			Trust:                 approval.TrustOwnerInput,
			Deadline:              time.Now().Add(time.Minute),
			IdempotencyKey:        req.TurnID + ":call-e2e-1",
			AllocateEventSequence: true,
			EventInvocation:       req.TurnID,
			EventBranch:           "main",
			EventAuthor:           "aura",
		})
		if err != nil && !fault.HasCode(err, toolbroker.ResultApprovalRequired) {
			yield(turn.Event{}, err)
			return
		}
		payload, err := json.Marshal(map[string]any{
			"content": map[string]any{
				"role":  "model",
				"parts": []map[string]any{{"text": e.answer}},
			},
			"partial": false,
		})
		if err != nil {
			yield(turn.Event{}, err)
			return
		}
		yield(turn.Event{
			ID:            req.TurnID + "-answer",
			TurnID:        req.TurnID,
			Author:        "aura",
			Kind:          turnstore.EventKindMessage,
			SchemaVersion: 1,
			Payload:       payload,
			CreatedAt:     time.Now().UTC(),
		}, nil)
	}
}

type approvalE2EStack struct {
	engine   turn.AgentRuntime
	sessions turnstore.SessionService
	calls    *atomic.Int32
}

func newApprovalE2EStack(t *testing.T, decider toolbroker.ApprovalDecider, answer string) *approvalE2EStack {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), effect.Schema(), usage.Schema(), principal.Schema(), auramodel.Schema(), storage.Schema())
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	liveEvents := turn.NewEventBus(nil)
	journal, err := effect.NewJournal(db, effect.Options{Events: liveEvents, Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("journal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("effect executor: %v", err)
	}
	calls := &atomic.Int32{}
	broker, err := toolbroker.New(&toolbroker.Options{
		Effects:          effects,
		HostCapabilities: []string{"exec-linux"},
		ApprovalDecider:  decider,
	})
	if err != nil {
		t.Fatalf("broker: %v", err)
	}
	execDef := &auratools.Definition{
		Name:                 "exec",
		Version:              auratools.Version,
		Schema:               json.RawMessage(`{"type":"object","properties":{"command":{"type":"array","items":{"type":"string"}}},"required":["command"]}`),
		RequiredCapabilities: []string{"exec-linux"},
		RequiresApproval:     true,
		Effectful:            true,
		Validator:            func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	execRule := toolbroker.DefaultRule(execDef)
	if err := broker.RegisterTool(execDef, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		calls.Add(1)
		return toolbroker.ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
	}, &execRule); err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}
	executor := &e2eBrokerExecutor{
		broker:   broker,
		toolName: "exec",
		args:     json.RawMessage(`{"command":["echo","e2e"]}`),
		answer:   answer,
	}
	engine, err := runtimeengine.New(&runtimeengine.Deps{Events: events, Dedupe: turnstore.NewDedupeStore(db), Executor: executor, Config: runtimeengine.Default(), LiveEvents: liveEvents})
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	return &approvalE2EStack{engine: engine, sessions: sessions, calls: calls}
}

func newApprovalE2EConsole(t *testing.T, stack *approvalE2EStack, bridge *terminal.ApprovalBridge, input string) (out, diag *bytes.Buffer, console *terminal.Console) {
	t.Helper()
	out = &bytes.Buffer{}
	diag = &bytes.Buffer{}
	var err error
	console, err = terminal.New(&terminal.Deps{
		Runner:    e2eRunner{engine: stack.engine},
		Sessions:  e2eSessions{sessions: stack.sessions},
		Renderer:  terminal.PlainRenderer{},
		In:        bytes.NewBufferString(input),
		Out:       out,
		Diag:      diag,
		Config:    terminal.Config{MaxInputBytes: 4096, InMemoryHistory: 100, SecondInterruptTime: configkit.Duration(time.Second)},
		Principal: "e2e-owner",
		TTY: terminal.NewTTYRenderer(terminal.TTYOptions{
			Out:     e2eWriteCloser{Writer: out},
			Width:   func() int { return 80 },
			Hz:      500,
			Styling: false,
		}),
		Approvals: bridge,
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	return out, diag, console
}

func TestTerminalApprovalAcceptVerticalSlice(t *testing.T) {
	bridge := terminal.NewApprovalBridge()
	stack := newApprovalE2EStack(t, terminal.ApprovalDecider(bridge), "tool phase done")
	out, _, console := newApprovalE2EConsole(t, stack, bridge, "run it\ny\n")
	if err := console.Run(context.Background()); err != nil {
		t.Fatalf("console run: %v", err)
	}
	rendered := out.String()
	if !strings.Contains(rendered, "approval required: exec@v1") {
		t.Errorf("output = %q, want the approval card", rendered)
	}
	if !strings.Contains(rendered, `arguments: {"command":["echo","e2e"]}`) {
		t.Errorf("output = %q, want canonical arguments on the card", rendered)
	}
	if !strings.Contains(rendered, "approval accepted: exec@v1") {
		t.Errorf("output = %q, want accepted outcome", rendered)
	}
	if !strings.Contains(rendered, "tool phase done") {
		t.Errorf("output = %q, want the final assistant answer", rendered)
	}
	if stack.calls.Load() != 1 {
		t.Fatalf("adapter calls = %d, want 1", stack.calls.Load())
	}
	stored, err := stack.sessions.ListEvents(context.Background(), "e2e-session", 0, 1000)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	var toolRequested bool
	for _, ev := range stored {
		if ev.Kind == "tool.requested" {
			toolRequested = true
		}
	}
	if !toolRequested {
		t.Errorf("durable events lack tool.requested: %+v", stored)
	}
}

func TestTerminalApprovalRejectVerticalSlice(t *testing.T) {
	bridge := terminal.NewApprovalBridge()
	stack := newApprovalE2EStack(t, terminal.ApprovalDecider(bridge), "rejected then done")
	out, _, console := newApprovalE2EConsole(t, stack, bridge, "run it\nn\n")
	if err := console.Run(context.Background()); err != nil {
		t.Fatalf("console run: %v", err)
	}
	rendered := out.String()
	if !strings.Contains(rendered, "approval required: exec@v1") {
		t.Errorf("output = %q, want the approval card", rendered)
	}
	if !strings.Contains(rendered, "approval rejected: exec@v1") {
		t.Errorf("output = %q, want rejected outcome", rendered)
	}
	if stack.calls.Load() != 0 {
		t.Fatalf("adapter calls = %d, want 0 after rejection", stack.calls.Load())
	}
}

func TestTerminalApprovalDefaultRejectVerticalSlice(t *testing.T) {
	bridge := terminal.NewApprovalBridge()
	stack := newApprovalE2EStack(t, terminal.ApprovalDecider(bridge), "default denied")
	out, _, console := newApprovalE2EConsole(t, stack, bridge, "run it\n\n")
	if err := console.Run(context.Background()); err != nil {
		t.Fatalf("console run: %v", err)
	}
	rendered := out.String()
	if !strings.Contains(rendered, "approval rejected: exec@v1") {
		t.Errorf("output = %q, want default rejection", rendered)
	}
	if strings.Contains(rendered, "approval accepted") {
		t.Errorf("output = %q, empty answer must never accept", rendered)
	}
	if stack.calls.Load() != 0 {
		t.Fatalf("adapter calls = %d, want 0 after default rejection", stack.calls.Load())
	}
}

type blockingExecutor struct {
	started  chan struct{}
	release  chan struct{}
	once     sync.Once
	failText string
}

func (b *blockingExecutor) Execute(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(yield func(turn.Event, error) bool) {
		b.once.Do(func() { close(b.started) })
		select {
		case <-b.release:
		case <-ctx.Done():
			yield(turn.Event{}, ctx.Err())
			return
		}
		payload, err := json.Marshal(map[string]any{"text": b.failText})
		if err != nil {
			yield(turn.Event{}, err)
			return
		}
		if !yield(turn.Event{Kind: turnstore.EventKindMessage, Payload: payload}, nil) {
			return
		}
		yield(turn.Event{Kind: turn.EventKindTurnCompleted}, nil)
	}
}

func TestTerminalOverloadSurfacesError(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), effect.Schema(), usage.Schema(), principal.Schema(), auramodel.Schema(), storage.Schema())
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	now := time.Now().UTC()
	for _, id := range []string{"seed-a", "seed-b"} {
		if err := sessions.Create(context.Background(), &turn.Session{ID: id, OwnerID: "e2e-owner", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("seed session %s: %v", id, err)
		}
	}
	blocker := &blockingExecutor{started: make(chan struct{}), release: make(chan struct{})}
	limits := runtimeengine.Default()
	limits.MaxActiveTurns, limits.MaxPendingTurns = 1, 1
	engine, err := runtimeengine.New(&runtimeengine.Deps{Events: events, Dedupe: turnstore.NewDedupeStore(db), Executor: blocker, Config: limits})
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	seedDone := make(chan struct{})
	go func() {
		defer close(seedDone)
		for _, err := range engine.Run(context.Background(), &turn.TurnRequest{SessionID: "seed-a", PrincipalID: "e2e-owner", Origin: turn.OriginTerminal, Parts: []runtimeingress.InputPart{{Text: "one"}}}) {
			if err != nil {
				return
			}
		}
	}()
	<-blocker.started
	queuedDone := make(chan struct{})
	go func() {
		defer close(queuedDone)
		for _, err := range engine.Run(context.Background(), &turn.TurnRequest{SessionID: "seed-b", PrincipalID: "e2e-owner", Origin: turn.OriginTerminal, Parts: []runtimeingress.InputPart{{Text: "two"}}}) {
			if err != nil {
				return
			}
		}
	}()
	e2eWaitFor(t, func() bool {
		var count int
		if err := db.QueryRowContext(context.Background(),
			`SELECT COUNT(*) FROM runtime_event WHERE session_id = ? AND kind = ?`,
			"seed-b", turn.EventKindTurnAccepted).Scan(&count); err != nil {
			return false
		}
		return count >= 1
	})

	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}
	console, err := terminal.New(&terminal.Deps{
		Runner:    e2eRunner{engine: engine},
		Sessions:  e2eSessions{sessions: sessions},
		Renderer:  terminal.PlainRenderer{},
		In:        bytes.NewBufferString("hi\n"),
		Out:       out,
		Diag:      diag,
		Config:    terminal.Config{MaxInputBytes: 1024, InMemoryHistory: 100, SecondInterruptTime: configkit.Duration(time.Second)},
		Principal: "e2e-owner",
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	err = console.Run(context.Background())
	if err == nil {
		t.Fatal("overloaded submission must surface an error")
	}
	if !fault.HasCode(err, turn.ErrorCodeRuntimeOverloaded) {
		t.Fatalf("error = %v, want runtime_overloaded", err)
	}
	if !strings.Contains(diag.String(), "aura:") {
		t.Errorf("diag = %q, want the runtime diagnostic", diag.String())
	}
	close(blocker.release)
	<-seedDone
	<-queuedDone
}

func e2eWaitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("e2eWaitFor: condition not met within 5s")
}

func TestTerminalRestartResume(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")

	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), effect.Schema(), usage.Schema(), principal.Schema(), auramodel.Schema(), storage.Schema())
	db1, err := sqlite.Open(context.Background(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	sessions1 := turnstore.NewSessionService(db1)
	events1 := turnstore.NewEventStore(db1)
	executor1 := turntest.NewFakeExecutor([]turntest.FakeStep{
		{Kind: turnstore.EventKindMessage, Payload: json.RawMessage(`{"content":{"role":"model","parts":[{"text":"first durable answer"}]},"partial":false}`)},
	})
	engine1, err := runtimeengine.New(&runtimeengine.Deps{Events: events1, Dedupe: turnstore.NewDedupeStore(db1), Executor: executor1, Config: runtimeengine.Default()})
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	out1 := &bytes.Buffer{}
	console1, err := terminal.New(&terminal.Deps{
		Runner:    e2eRunner{engine: engine1},
		Sessions:  e2eSessions{sessions: sessions1},
		Renderer:  terminal.PlainRenderer{},
		In:        bytes.NewBufferString("hello\n"),
		Out:       out1,
		Diag:      &bytes.Buffer{},
		Config:    terminal.Config{MaxInputBytes: 1024, InMemoryHistory: 100, SecondInterruptTime: configkit.Duration(time.Second)},
		Principal: "e2e-owner",
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	if err := console1.Run(context.Background()); err != nil {
		t.Fatalf("first process run: %v", err)
	}
	if !strings.Contains(out1.String(), "first durable answer") {
		t.Fatalf("first process output = %q", out1.String())
	}
	if err := db1.Close(); err != nil {
		t.Fatalf("close first process: %v", err)
	}

	db2, err := sqlite.Open(context.Background(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open second process store: %v", err)
	}
	t.Cleanup(func() { _ = db2.Close() })
	sessions2 := turnstore.NewSessionService(db2)
	events2 := turnstore.NewEventStore(db2)
	executor2 := turntest.NewFakeExecutor([]turntest.FakeStep{
		{Kind: turnstore.EventKindMessage, Payload: json.RawMessage(`{"content":{"role":"model","parts":[{"text":"second durable answer"}]},"partial":false}`)},
	})
	engine2, err := runtimeengine.New(&runtimeengine.Deps{Events: events2, Dedupe: turnstore.NewDedupeStore(db2), Executor: executor2, Config: runtimeengine.Default()})
	if err != nil {
		t.Fatalf("second engine: %v", err)
	}
	out2 := &bytes.Buffer{}
	console2, err := terminal.New(&terminal.Deps{
		Runner:    e2eRunner{engine: engine2},
		Sessions:  e2eSessions{sessions: sessions2},
		Renderer:  terminal.PlainRenderer{},
		In:        bytes.NewBufferString("again\n"),
		Out:       out2,
		Diag:      &bytes.Buffer{},
		Config:    terminal.Config{MaxInputBytes: 1024, InMemoryHistory: 100, SecondInterruptTime: configkit.Duration(time.Second)},
		Principal: "e2e-owner",
		SessionID: "e2e-session",
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	if err := console2.Run(context.Background()); err != nil {
		t.Fatalf("resumed process run: %v", err)
	}
	if !strings.Contains(out2.String(), "second durable answer") {
		t.Fatalf("resumed output = %q, want the second durable answer", out2.String())
	}
	stored, err := sessions2.ListEvents(context.Background(), "e2e-session", 0, 1000)
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	var texts int
	last := uint64(0)
	for _, ev := range stored {
		if ev.Sequence <= last {
			t.Fatalf("sequence %d does not increase after %d", ev.Sequence, last)
		}
		last = ev.Sequence
		if strings.Contains(string(ev.Payload), "durable answer") {
			texts++
		}
	}
	if texts != 2 {
		t.Fatalf("durable answers across restart = %d, want 2", texts)
	}
}

func TestTerminalPrivacyNoPlaintextHistory(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), effect.Schema(), usage.Schema(), principal.Schema(), auramodel.Schema(), storage.Schema())
	db, err := sqlite.Open(context.Background(), dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	executor := turntest.NewFakeExecutor([]turntest.FakeStep{
		{Kind: turnstore.EventKindMessage, Payload: json.RawMessage(`{"content":{"role":"model","parts":[{"text":"canary-output-7b1c"}]},"partial":false}`)},
	})
	logBuf := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logBuf, nil))
	engine, err := runtimeengine.New(&runtimeengine.Deps{Events: events, Dedupe: turnstore.NewDedupeStore(db), Executor: executor, Logger: logger, Config: runtimeengine.Default()})
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}
	console, err := terminal.New(&terminal.Deps{
		Runner:    e2eRunner{engine: engine},
		Sessions:  e2eSessions{sessions: sessions},
		Renderer:  terminal.PlainRenderer{},
		In:        bytes.NewBufferString("canary-prompt-9f2a\n"),
		Out:       out,
		Diag:      diag,
		Config:    terminal.Config{MaxInputBytes: 1024, InMemoryHistory: 100, SecondInterruptTime: configkit.Duration(time.Second)},
		Principal: "e2e-owner",
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	if err := console.Run(context.Background()); err != nil {
		t.Fatalf("console run: %v", err)
	}
	if strings.Contains(logBuf.String(), "canary-prompt-9f2a") || strings.Contains(logBuf.String(), "canary-output-7b1c") {
		t.Errorf("logs leak content: %q", logBuf.String())
	}
	if strings.Contains(diag.String(), "canary-prompt-9f2a") {
		t.Errorf("diagnostics leak the prompt: %q", diag.String())
	}
	allowed := map[string]bool{dbPath: true, dbPath + "-wal": true, dbPath + "-shm": true}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !allowed[path] {
			t.Errorf("unexpected file created beside the store: %s", path)
			return nil
		}
		info, statErr := d.Info()
		if statErr != nil {
			return statErr
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("file %s has mode %v, want 0600", path, info.Mode().Perm())
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk storage dir: %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat storage dir: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("storage dir mode = %v, want 0700", info.Mode().Perm())
	}
}
