package turnops

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/command"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

func TestSessionsRewindEndToEndAndSlashCommand(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), operation.Schema(), workspace.Schema())
	now := time.Now().UTC().Truncate(time.Millisecond)
	sessID := "main/terminal/default"
	convKey := "terminal:default"

	if err := turnstore.NewSessionService(db).Create(ctx, &turn.Session{
		ID:        sessID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	if err := turnstore.NewConversationSessionStore(db).Point(ctx, convKey, sessID); err != nil {
		t.Fatalf("Point conversation: %v", err)
	}

	taintPayload, err := turn.EncodeTaintMark(turn.TaintMark{
		Source:     turn.TaintSourceParentChild,
		AtSequence: 2,
	})
	if err != nil {
		t.Fatalf("EncodeTaintMark: %v", err)
	}
	events := []*turn.Event{
		{
			ID: "ev-1", SessionID: sessID, Sequence: 1, TurnID: "turn-1",
			Author: "user", Kind: turnstore.EventKindMessage, SchemaVersion: 1,
			Payload: json.RawMessage(`{"content":{"role":"user","parts":[{"text":"hi"}]}}`), CreatedAt: now,
		},
		{
			ID: "ev-2", SessionID: sessID, Sequence: 2, TurnID: "turn-1",
			Author: "system", Kind: turn.EventKindSessionTainted, SchemaVersion: 1,
			Payload: taintPayload, CreatedAt: now.Add(time.Second),
		},
		{
			ID: "ev-3", SessionID: sessID, Sequence: 3, TurnID: "turn-2",
			Author: "user", Kind: turn.EventKindTurnAccepted, SchemaVersion: 1,
			Payload: json.RawMessage(`{"turn_id":"turn-2"}`), CreatedAt: now.Add(2 * time.Second),
		},
		{
			ID: "ev-4", SessionID: sessID, Sequence: 4, TurnID: "turn-2",
			Author: "model", Kind: turnstore.EventKindMessage, SchemaVersion: 1,
			Payload: json.RawMessage(`{"content":{"role":"model","parts":[{"text":"edited files"}]}}`), CreatedAt: now.Add(3 * time.Second),
		},
	}
	for _, ev := range events {
		if err := turnstore.NewTurnStore(db).AppendEvent(ctx, ev); err != nil {
			t.Fatalf("AppendEvent %s: %v", ev.ID, err)
		}
	}

	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\n// v1\n"), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws, "keep.txt"), []byte("keep\n"), 0o600); err != nil {
		t.Fatalf("write keep.txt: %v", err)
	}

	chkMgr, err := workspace.NewCheckpointManager(&workspace.CheckpointManagerDeps{
		DB:                  db,
		DataRoot:            t.TempDir(),
		Config:              workspace.DefaultCheckpointConfig(),
		LatestEventSequence: turnstore.NewEventStore(db).LastSequence,
	})
	if err != nil {
		t.Fatalf("NewCheckpointManager: %v", err)
	}
	chk, err := chkMgr.Capture(ctx, &workspace.CaptureCheckpointRequest{
		SessionID:     sessID,
		TurnID:        "turn-2",
		EventSequence: 3,
		Kind:          workspace.CheckpointKindPreTurn,
		WorkspaceRoot: ws,
		Label:         "before turn-2",
	})
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}

	if err := os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\n// broken\n"), 0o600); err != nil {
		t.Fatalf("modify main.go: %v", err)
	}
	if err := os.Remove(filepath.Join(ws, "keep.txt")); err != nil {
		t.Fatalf("remove keep.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ws, "extra.txt"), []byte("post-turn\n"), 0o600); err != nil {
		t.Fatalf("write extra.txt: %v", err)
	}

	var activeTurn atomic.Bool
	ops := NewOperations(&OperationDeps{
		DB:          db,
		Checkpoints: chkMgr,
		HasActiveTurn: func(_ context.Context, _ string) (bool, error) {
			return activeTurn.Load(), nil
		},
	})
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return ops.Bindings()
		},
	})
	reg := rig.Registry

	ownerCaller := operation.Caller{
		Surface:     operation.SurfaceChat,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		SessionID:   sessID,
		Direct:      true,
	}

	listRes, err := reg.Invoke(ctx, OperationRewind, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("list checkpoints: %v", err)
	}
	var listed RewindResult
	if err := json.Unmarshal(listRes.Data, &listed); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listed.Checkpoints) != 1 || listed.Checkpoints[0].ID != chk.ID {
		t.Fatalf("listed checkpoints = %+v, want [%s]", listed.Checkpoints, chk.ID)
	}

	activeTurn.Store(true)
	if _, err := reg.Invoke(ctx, OperationRewind, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"target":"1"}`),
	}); !fault.HasCode(err, ErrorCodeRewindConflict) {
		t.Fatalf("active turn rewind err = %v, want command_conflict", err)
	}
	activeTurn.Store(false)

	for _, reserved := range []string{"wf-1", "cron:job-1", "child/c1", "broadcast:b1"} {
		if _, err := reg.Invoke(ctx, OperationRewind, &operation.Call{
			Caller: ownerCaller,
			Input:  json.RawMessage(`{"session":"` + reserved + `","target":"1"}`),
		}); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
			t.Fatalf("reserved session %q err = %v, want input_invalid", reserved, err)
		}
	}

	dryRes, err := reg.Invoke(ctx, OperationRewind, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"target":"1","dry_run":true}`),
	})
	if err != nil {
		t.Fatalf("dry-run rewind: %v", err)
	}
	var dryOut RewindResult
	if err := json.Unmarshal(dryRes.Data, &dryOut); err != nil {
		t.Fatalf("decode dry-run: %v", err)
	}
	if !dryOut.DryRun || dryOut.WorkspaceDiff == nil || dryOut.WorkspaceDiff.TotalChanges != 3 {
		t.Fatalf("dry-run = %+v, want 3 changes", dryOut)
	}
	if !slices.Contains(dryOut.WorkspaceDiff.Modified, "main.go") || !slices.Contains(dryOut.WorkspaceDiff.Deleted, "keep.txt") || !slices.Contains(dryOut.WorkspaceDiff.Added, "extra.txt") {
		t.Fatalf("unexpected dry-run diff: %+v", dryOut.WorkspaceDiff)
	}

	rwRes, err := reg.Invoke(ctx, OperationRewind, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"target":"1","mode":"both"}`),
	})
	if err != nil {
		t.Fatalf("rewind both: %v", err)
	}
	var rwOut RewindResult
	if err := json.Unmarshal(rwRes.Data, &rwOut); err != nil {
		t.Fatalf("decode rewind: %v", err)
	}
	if rwOut.NewSessionID == "" || rwOut.ForkID == "" || rwOut.SafetyCheckpointID == "" || !rwOut.Tainted {
		t.Fatalf("rewind output incomplete: %+v", rwOut)
	}

	gotMain, err := os.ReadFile(filepath.Join(ws, "main.go"))
	if err != nil || string(gotMain) != "package main\n// v1\n" {
		t.Fatalf("main.go after rewind = %q (err=%v), want v1", string(gotMain), err)
	}
	if _, err := os.Stat(filepath.Join(ws, "keep.txt")); err != nil {
		t.Fatalf("keep.txt should be restored: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, "extra.txt")); !os.IsNotExist(err) {
		t.Fatalf("extra.txt should be removed after rewind")
	}

	pointed, found, err := turnstore.NewConversationSessionStore(db).Resolve(ctx, convKey)
	if err != nil || !found || pointed != rwOut.NewSessionID {
		t.Fatalf("conversation_session = %q (found=%v, err=%v), want %q", pointed, found, err, rwOut.NewSessionID)
	}

	origEvents, err := turnstore.NewSessionService(db).ListEvents(ctx, sessID, 0, 100)
	if err != nil || len(origEvents) != 4 {
		t.Fatalf("original session events must remain append-only (len=%d, err=%v)", len(origEvents), err)
	}

	rep, err := ReplaySession(ctx, db, nil, &ReplayRequest{
		SessionID:     rwOut.NewSessionID,
		CallerOwnerID: principal.OwnerID,
	})
	if err != nil {
		t.Fatalf("ReplaySession rewound child: %v", err)
	}
	if rep.UnrecognizedEventCount != 0 {
		t.Fatalf("ReplaySession unrecognized_event_count = %d, want 0", rep.UnrecognizedEventCount)
	}
	if !rep.Tainted {
		t.Fatalf("ReplaySession tainted = false, want true (lineage taint preserved)")
	}

	chatOps, err := operation.NewChat(&operation.ChatDeps{Registry: reg})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	cmdReg, err := command.New(command.Binding{
		Channel:     command.ChannelTerminal,
		Style:       command.StyleTerminal,
		Interactive: true,
		Names:       []string{"help", "rewind"},
	})
	if err != nil {
		t.Fatalf("command.New: %v", err)
	}
	disp, err := command.NewDispatcher(cmdReg, &command.Ports{
		Sessions:   stubCommandSessions{},
		Operations: chatOps,
	}, nil)
	if err != nil {
		t.Fatalf("command.NewDispatcher: %v", err)
	}
	cmdCaller := &command.Caller{
		Channel:     command.ChannelTerminal,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
		SessionID:   sessID,
		Direct:      true,
	}
	slashRes := disp.Execute(ctx, cmdCaller, &command.Invocation{
		Name:  "rewind",
		Token: "/rewind",
		Text:  "/rewind " + rwOut.SafetyCheckpointID + " --mode workspace",
	})
	if slashRes.Code != command.ErrorCodeOK {
		t.Fatalf("/rewind safety checkpoint failed: code=%s lines=%v", slashRes.Code, slashRes.Lines)
	}
	gotMain2, err := os.ReadFile(filepath.Join(ws, "main.go"))
	if err != nil || string(gotMain2) != "package main\n// broken\n" {
		t.Fatalf("main.go after reversing rewind = %q (err=%v), want broken", string(gotMain2), err)
	}

	zeroChk, err := chkMgr.Capture(ctx, &workspace.CaptureCheckpointRequest{
		SessionID:     sessID,
		EventSequence: 0,
		Kind:          workspace.CheckpointKindPreHarvest,
		WorkspaceRoot: ws,
	})
	if err != nil {
		t.Fatalf("Capture zero-seq checkpoint: %v", err)
	}
	if _, err := reg.Invoke(ctx, OperationRewind, &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"target":"` + zeroChk.ID + `","mode":"both"}`),
	}); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("zero event_sequence chat rewind err = %v, want input_invalid", err)
	}
}

type stubCommandSessions struct{}

func (stubCommandSessions) EventCount(context.Context, string) (int, error) { return 0, nil }
func (stubCommandSessions) Create(context.Context, *command.Caller) (command.Session, error) {
	return command.Session{}, nil
}
func (stubCommandSessions) Switch(context.Context, *command.Caller, string) (command.Session, error) {
	return command.Session{}, nil
}
