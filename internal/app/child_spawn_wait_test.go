package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"iter"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/child"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type scriptChildTurnRunner struct {
	mu      sync.Mutex
	handler func(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error]
	reqs    []*turn.TurnRequest
}

func (r *scriptChildTurnRunner) Execute(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	fn := r.handler
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return func(yield func(turn.Event, error) bool) {
		yield(turn.Event{
			ID:        "ev-ok",
			SessionID: req.SessionID,
			TurnID:    req.TurnID,
			Author:    "aura",
			Kind:      turnstore.EventKindMessage,
			Payload:   json.RawMessage(`{"content":{"role":"model","parts":[{"text":"child done"}]}}`),
		}, nil)
	}
}

type childToolHarness struct {
	db     *sql.DB
	broker *toolbroker.Broker
	mod    *child.Module
	runner *scriptChildTurnRunner
	stop   func()
}

func newChildToolHarness(t *testing.T, cfg *child.Config, decider toolbroker.ApprovalDecider, fn func(ctx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error]) *childToolHarness {
	t.Helper()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "aura.db")
	sqlitetest.Seed(t, dbPath, Schemas()...)
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	rt, err := durablesqlite.New(&durablesqlite.Options{DB: db, PollInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	brokerOpts := &toolbroker.Options{ApprovalDecider: decider}
	if decider != nil {
		brokerOpts.ApprovalReachable = func(string) bool { return true }
	}
	broker, err := toolbroker.New(brokerOpts)
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	noop := func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
	}
	readDef := tools.Definition{
		Name:      "read_file",
		Version:   tools.Version,
		Schema:    json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object"}`),
		Validator: func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil },
	}
	readRule := toolbroker.DefaultRule(&readDef)
	if err := broker.RegisterTool(&readDef, noop, &readRule); err != nil {
		t.Fatalf("RegisterTool(read_file): %v", err)
	}

	reg, err := auraagent.Build([]auraagent.Persona{
		{ID: "main", Name: "Main", Description: "Main persona.", Instructions: "Main instructions.", Audience: auraagent.AudienceOwner, Tools: []string{"read_file", "spawn_child", "wait_children"}},
		{ID: "specialist", Name: "Specialist", Description: "Specialist persona.", Instructions: "Specialist instructions.", Audience: auraagent.AudienceOwner, Tools: []string{"read_file"}},
		{ID: "public-bot", Name: "Public", Description: "Public persona.", Instructions: "Public instructions.", Audience: auraagent.AudiencePublic, Tools: []string{"read_file"}},
	}, []string{"read_file", "spawn_child", "wait_children"}, appconfig.BuiltinToolDefinitions(), nil, "en")
	if err != nil {
		t.Fatalf("auraagent.Build: %v", err)
	}

	runner := &scriptChildTurnRunner{handler: fn}
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	mod, err := child.New(&child.ModuleDeps{
		DB:          db,
		Config:      cfg,
		Sessions:    sessions,
		Events:      events,
		Runtime:     rt,
		TaintReader: turnstore.NewTaintReader(db),
		AgentTools:  childAgentToolResolver{registry: reg, broker: broker},
		Personas:    auraagent.RegistryPersonas{Registry: reg},
		ModelName:   "test-model",
	})
	if err != nil {
		t.Fatalf("child.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider(child): %v", err)
	}
	if err := mod.BindTurns(runner); err != nil {
		t.Fatalf("BindTurns: %v", err)
	}
	if err := mod.Register(rt); err != nil {
		t.Fatalf("mod.Register: %v", err)
	}
	stage := durablesqlite.NewHostStage(rt, []string{child.HandlerName}, nil)
	if err := stage.Start(ctx); err != nil {
		t.Fatalf("stage.Start: %v", err)
	}
	stop := func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = stage.Stop(stopCtx)
	}
	t.Cleanup(stop)

	for _, sid := range []string{"parent-sess-1", "parent-sess-2"} {
		if err := sessions.Create(ctx, &turn.Session{
			ID:      sid,
			OwnerID: principal.OwnerID,
		}); err != nil {
			t.Fatalf("seed session %s: %v", sid, err)
		}
	}
	return &childToolHarness{db: db, broker: broker, mod: mod, runner: runner, stop: stop}
}

func TestSpawnChildSyncAndParallelWaitChildren(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	releaseSlow := make(chan struct{})
	var closeSlowOnce sync.Once
	t.Cleanup(func() { closeSlowOnce.Do(func() { close(releaseSlow) }) })

	h := newChildToolHarness(t, child.Default(), nil, func(execCtx context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
		if strings.Contains(req.Parts[0].Text, "SLOW") {
			select {
			case <-releaseSlow:
			case <-execCtx.Done():
			}
		}
		return func(yield func(turn.Event, error) bool) {
			yield(turn.Event{
				ID:        "ev-" + req.TurnID,
				SessionID: req.SessionID,
				TurnID:    req.TurnID,
				Author:    "aura",
				Kind:      turnstore.EventKindMessage,
				Payload:   json.RawMessage(`{"content":{"role":"model","parts":[{"text":"result for ` + req.Parts[0].Text + `"}]}}`),
			}, nil)
		}
	})

	callSpawn := func(req *toolbroker.ToolRequest) toolbroker.ToolResult {
		res, err := h.broker.Execute(ctx, req)
		if err != nil {
			t.Fatalf("broker.Execute(%s): %v", req.ToolName, err)
		}
		return res
	}

	syncRes := callSpawn(&toolbroker.ToolRequest{
		RequestID:       "req-1",
		TurnID:          "turn-sync-1",
		EventInvocation: "ephemeral-inv-1",
		SessionID:       "parent-sess-1",
		PrincipalID:     principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
		AgentID:         "main",
		Origin:          turn.OriginTerminal,
		ToolName:        child.SpawnToolName,
		ToolVersion:     tools.Version,
		Trust:           approval.TrustOwnerInput,
		Arguments:       json.RawMessage(`{"idempotency_key":"sync-1","task":"analyze alpha","agent_id":"specialist","tools":["read_file"]}`),
	})
	var syncOut struct {
		ChildID    string `json:"child_id"`
		SessionID  string `json:"session_id"`
		AgentID    string `json:"agent_id"`
		Generation int    `json:"generation"`
		State      string `json:"state"`
		Output     string `json:"output"`
		Tainted    bool   `json:"tainted"`
	}
	if err := json.Unmarshal(syncRes.Output, &syncOut); err != nil {
		t.Fatalf("unmarshal sync output: %v", err)
	}
	if syncOut.State != child.StatusSucceeded || syncOut.AgentID != "specialist" || syncOut.Generation != 1 || syncOut.Tainted {
		t.Fatalf("unexpected sync output: %+v", syncOut)
	}
	if !strings.Contains(syncOut.Output, "analyze alpha") {
		t.Fatalf("sync output = %q, want task echo", syncOut.Output)
	}
	var syncRaw map[string]any
	if err := json.Unmarshal(syncRes.Output, &syncRaw); err != nil {
		t.Fatalf("unmarshal sync raw map: %v", err)
	}
	for _, key := range []string{"tokens_used", "cost_micros"} {
		if _, ok := syncRaw[key]; !ok {
			t.Fatalf("sync output %s missing required key %q", string(syncRes.Output), key)
		}
	}

	replayRes := callSpawn(&toolbroker.ToolRequest{
		RequestID:       "req-2",
		TurnID:          "turn-sync-1",
		EventInvocation: "ephemeral-inv-2-replayed",
		SessionID:       "parent-sess-1",
		PrincipalID:     principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
		AgentID:         "main",
		Origin:          turn.OriginTerminal,
		ToolName:        child.SpawnToolName,
		ToolVersion:     tools.Version,
		Trust:           approval.TrustOwnerInput,
		Arguments:       json.RawMessage(`{"idempotency_key":"sync-1","task":"analyze alpha","agent_id":"specialist","tools":["read_file"]}`),
	})
	var replayOut struct {
		ChildID string `json:"child_id"`
		State   string `json:"state"`
	}
	if err := json.Unmarshal(replayRes.Output, &replayOut); err != nil {
		t.Fatalf("unmarshal replay output: %v", err)
	}
	if replayOut.ChildID != syncOut.ChildID || replayOut.State != child.StatusSucceeded {
		t.Fatalf("replay = %+v, want same settled child %q", replayOut, syncOut.ChildID)
	}

	if _, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-3",
		TurnID:         "turn-sync-1",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.SpawnToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"idempotency_key":"sync-1","task":"DIFFERENT TASK"}`),
	}); !fault.HasCode(err, toolbroker.ResultInvalidArgument) || !strings.Contains(err.Error(), string(child.ErrorCodeChildConflict)) {
		t.Fatalf("conflict err = %v, want %s", err, child.ErrorCodeChildConflict)
	}

	bg1Res := callSpawn(&toolbroker.ToolRequest{
		RequestID:      "req-bg-1",
		TurnID:         "turn-bg-1",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.SpawnToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"idempotency_key":"bg-1","task":"SLOW task one","background":true}`),
	})
	bg2Res := callSpawn(&toolbroker.ToolRequest{
		RequestID:      "req-bg-2",
		TurnID:         "turn-bg-1",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.SpawnToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"idempotency_key":"bg-2","task":"SLOW task two","background":true}`),
	})
	var bg1, bg2 struct {
		ChildID string `json:"child_id"`
		State   string `json:"state"`
		Tainted bool   `json:"tainted"`
	}
	if err := json.Unmarshal(bg1Res.Output, &bg1); err != nil {
		t.Fatalf("unmarshal bg1: %v", err)
	}
	if err := json.Unmarshal(bg2Res.Output, &bg2); err != nil {
		t.Fatalf("unmarshal bg2: %v", err)
	}
	if bg1.State != child.StatusQueued || bg2.State != child.StatusQueued || bg1.Tainted || bg2.Tainted {
		t.Fatalf("background spawns = (%+v, %+v), want queued clean", bg1, bg2)
	}

	if _, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-foreign",
		TurnID:         "turn-foreign",
		SessionID:      "parent-sess-2",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.WaitToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"child_ids":["` + bg1.ChildID + `"]}`),
	}); !fault.HasCode(err, toolbroker.ResultInvalidArgument) || !strings.Contains(err.Error(), string(child.ErrorCodeChildNotFound)) {
		t.Fatalf("foreign wait_children err = %v, want %s", err, child.ErrorCodeChildNotFound)
	}

	timeoutWaitRes := callSpawn(&toolbroker.ToolRequest{
		RequestID:      "req-wait-timeout",
		TurnID:         "turn-bg-1",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.WaitToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Deadline:       time.Now().UTC().Add(150 * time.Millisecond),
		Arguments:      json.RawMessage(`{"child_ids":["` + bg1.ChildID + `"]}`),
	})
	var timeoutOut struct {
		TimedOut bool `json:"timed_out"`
	}
	if err := json.Unmarshal(timeoutWaitRes.Output, &timeoutOut); err != nil {
		t.Fatalf("unmarshal timeout wait: %v", err)
	}
	if !timeoutOut.TimedOut {
		t.Fatal("expected wait_children timed_out=true before slow child settled")
	}

	closeSlowOnce.Do(func() { close(releaseSlow) })

	waitRes := callSpawn(&toolbroker.ToolRequest{
		RequestID:      "req-wait-both",
		TurnID:         "turn-bg-1",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.WaitToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"child_ids":["` + bg1.ChildID + `","` + bg2.ChildID + `"],"timeout_seconds":30}`),
	})
	var waitOut struct {
		Children []struct {
			ChildID string `json:"child_id"`
			State   string `json:"state"`
			Tainted bool   `json:"tainted"`
		} `json:"children"`
		TimedOut bool `json:"timed_out"`
		Tainted  bool `json:"tainted"`
	}
	if err := json.Unmarshal(waitRes.Output, &waitOut); err != nil {
		t.Fatalf("unmarshal wait output: %v", err)
	}
	if waitOut.TimedOut || waitOut.Tainted || len(waitOut.Children) != 2 {
		t.Fatalf("wait output = %+v, want 2 clean settled children", waitOut)
	}
	for _, c := range waitOut.Children {
		if c.State != child.StatusSucceeded {
			t.Fatalf("child %s state = %q, want succeeded", c.ChildID, c.State)
		}
	}
}

func TestSpawnChildOwnerOnlyAndDepthOne(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newChildToolHarness(t, child.Default(), nil, nil)

	cases := []struct {
		name      string
		class     principal.Class
		orig      turn.Origin
		args      string
		wantClass toolbroker.ResultClass
		wantSub   string
	}{
		{
			name:      "trusted principal denied",
			class:     principal.ClassTrusted,
			orig:      turn.OriginTerminal,
			args:      `{"idempotency_key":"k1","task":"hi"}`,
			wantClass: toolbroker.ResultToolTierDenied,
			wantSub:   "trusted",
		},
		{
			name:      "public principal denied",
			class:     principal.ClassPublic,
			orig:      turn.OriginTerminal,
			args:      `{"idempotency_key":"k2","task":"hi"}`,
			wantClass: toolbroker.ResultToolTierDenied,
			wantSub:   "public",
		},
		{
			name:      "child origin denied depth 1",
			class:     principal.ClassOwner,
			orig:      turn.OriginChild,
			args:      `{"idempotency_key":"k3","task":"hi"}`,
			wantClass: toolbroker.ResultPolicyDenied,
			wantSub:   string(child.ErrorCodeChildDepthExceeded),
		},
		{
			name:      "workflow origin denied",
			class:     principal.ClassOwner,
			orig:      turn.OriginWorkflow,
			args:      `{"idempotency_key":"k4","task":"hi"}`,
			wantClass: toolbroker.ResultPolicyDenied,
			wantSub:   string(child.ErrorCodeChildSpawnDenied),
		},
		{
			name:      "non-owner target persona denied",
			class:     principal.ClassOwner,
			orig:      turn.OriginTerminal,
			args:      `{"idempotency_key":"k5","task":"hi","agent_id":"public-bot"}`,
			wantClass: toolbroker.ResultPolicyDenied,
			wantSub:   string(child.ErrorCodeChildSpawnDenied),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
				RequestID:      "req-" + tc.name,
				TurnID:         "turn-" + tc.name,
				SessionID:      "parent-sess-1",
				PrincipalID:    principal.OwnerID,
				PrincipalClass: tc.class,
				AgentID:        "main",
				Origin:         tc.orig,
				ToolName:       child.SpawnToolName,
				ToolVersion:    tools.Version,
				Trust:          approval.TrustOwnerInput,
				Arguments:      json.RawMessage(tc.args),
			})
			if !fault.HasCode(err, tc.wantClass) || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %v, want %s (%s)", err, tc.wantClass, tc.wantSub)
			}
		})
	}
}

func TestChildTaintInheritanceAndOutputTaint(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	h := newChildToolHarness(t, child.Default(), nil, func(_ context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
		return func(yield func(turn.Event, error) bool) {
			if strings.Contains(req.Parts[0].Text, "TAINT_ME") {
				yield(turn.Event{
					ID:        "ev-taint-" + req.TurnID,
					SessionID: req.SessionID,
					TurnID:    req.TurnID,
					Author:    "system",
					Kind:      turn.EventKindSessionTainted,
					Payload:   json.RawMessage(`{"source":"web_fetch"}`),
				}, nil)
			}
			yield(turn.Event{
				ID:        "ev-out-" + req.TurnID,
				SessionID: req.SessionID,
				TurnID:    req.TurnID,
				Author:    "aura",
				Kind:      turnstore.EventKindMessage,
				Payload:   json.RawMessage(`{"content":{"role":"model","parts":[{"text":"done"}]}}`),
			}, nil)
		}
	})

	cleanRes, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-clean",
		TurnID:         "turn-clean",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.SpawnToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"idempotency_key":"clean-1","task":"stay clean"}`),
	})
	if err != nil {
		t.Fatalf("clean spawn_child: %v", err)
	}
	if cleanRes.Untrusted {
		t.Fatalf("clean child result marked Untrusted=true, want false: %s", string(cleanRes.Output))
	}

	taintedChildRes, err := h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-taint-child",
		TurnID:         "turn-taint-child",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		ToolName:       child.SpawnToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustOwnerInput,
		Arguments:      json.RawMessage(`{"idempotency_key":"taint-1","task":"TAINT_ME web read"}`),
	})
	if err != nil {
		t.Fatalf("tainted child spawn_child: %v", err)
	}
	if !taintedChildRes.Untrusted {
		t.Fatalf("tainted child result marked Untrusted=false, want true (Rule 5 OutputTaint): %s", string(taintedChildRes.Output))
	}

	_, err = h.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-tainted-parent-no-approval",
		TurnID:         "turn-tainted-parent",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		Tainted:        true,
		TaintSource:    "web_fetch",
		ToolName:       child.SpawnToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustDerivedUntrusted,
		Arguments:      json.RawMessage(`{"idempotency_key":"tp-1","task":"short task"}`),
	})
	if !fault.HasCode(err, toolbroker.ResultUntrustedInputNoApprover) {
		t.Fatalf("tainted parent without approval err = %v, want %s", err, toolbroker.ResultUntrustedInputNoApprover)
	}

	approvedHarness := newChildToolHarness(t, child.Default(), func(_ context.Context, _ *toolbroker.ApprovalPrompt) (bool, error) {
		return true, nil
	}, nil)

	oversizedTask := strings.Repeat("x", 1500)
	_, err = approvedHarness.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-tainted-parent-too-large",
		TurnID:         "turn-tainted-parent-big",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		Tainted:        true,
		TaintSource:    "web_fetch",
		ToolName:       child.SpawnToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustDerivedUntrusted,
		Arguments:      json.RawMessage(`{"idempotency_key":"tp-big","task":"` + oversizedTask + `"}`),
	})
	if !fault.HasCode(err, toolbroker.ResultApprovalDisplayTooLarge) {
		t.Fatalf("tainted parent >1200B task err = %v, want %s", err, toolbroker.ResultApprovalDisplayTooLarge)
	}

	approvedRes, err := approvedHarness.broker.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-tainted-parent-approved",
		TurnID:         "turn-tainted-parent-ok",
		SessionID:      "parent-sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		Tainted:        true,
		TaintSource:    "web_fetch",
		ToolName:       child.SpawnToolName,
		ToolVersion:    tools.Version,
		Trust:          approval.TrustDerivedUntrusted,
		Arguments:      json.RawMessage(`{"idempotency_key":"tp-ok","task":"concise task"}`),
	})
	if err != nil {
		t.Fatalf("approved tainted parent spawn_child: %v", err)
	}
	var approvedOut struct {
		ChildID string `json:"child_id"`
		State   string `json:"state"`
	}
	if err := json.Unmarshal(approvedRes.Output, &approvedOut); err != nil {
		t.Fatalf("unmarshal approved output: %v", err)
	}
	if approvedOut.State != child.StatusSucceeded {
		t.Fatalf("approved tainted child state = %q, want succeeded", approvedOut.State)
	}
	approvedHarness.runner.mu.Lock()
	gotReqs := append([]*turn.TurnRequest(nil), approvedHarness.runner.reqs...)
	approvedHarness.runner.mu.Unlock()
	if len(gotReqs) != 1 || !gotReqs[0].InputTainted {
		t.Fatalf("approved tainted child TurnRequest InputTainted = %v, want true", gotReqs)
	}
	var parentTainted int
	if err := approvedHarness.db.QueryRowContext(ctx, `SELECT parent_tainted FROM child_run WHERE id = ?`, approvedOut.ChildID).Scan(&parentTainted); err != nil {
		t.Fatalf("query parent_tainted: %v", err)
	}
	if parentTainted != 1 {
		t.Fatalf("parent_tainted = %d, want 1", parentTainted)
	}
}
