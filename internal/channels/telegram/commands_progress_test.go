package telegram

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/operation"
)

type slowCompactionOps struct {
	started       chan struct{}
	release       chan struct{}
	emitProgress  bool
	progressDelay time.Duration
	runCount      atomic.Int32
}

func (s *slowCompactionOps) Plan(group string, tokens []string) command.OperationPlan {
	if group == "sessions" && len(tokens) > 0 && tokens[0] == "compact" {
		return command.OperationPlan{
			Operation:   "sessions.compact",
			Input:       json.RawMessage(`{}`),
			LongRunning: true,
		}
	}
	return command.OperationPlan{
		Operation: "sessions.mode",
		Input:     json.RawMessage(`{"mode":"steer"}`),
	}
}

func (s *slowCompactionOps) Run(ctx context.Context, run *command.OperationRun) command.OperationReply {
	if run.Plan.Operation == "sessions.compact" {
		s.runCount.Add(1)
		if s.emitProgress {
			operation.ReportProgress(ctx, operation.ProgressUpdate{Message: "Compacting session (scanning history)..."})
			operation.ReportProgress(ctx, operation.ProgressUpdate{Message: "Compacting session (1/3 chunks)...", Done: 1, Total: 3})
		}
		select {
		case s.started <- struct{}{}:
		default:
		}
		select {
		case <-s.release:
		case <-ctx.Done():
			return command.OperationReply{Lines: []string{"cancelled"}, Code: command.ErrorCodeFailed}
		}
		if s.emitProgress {
			if s.progressDelay > 0 {
				time.Sleep(s.progressDelay)
			}
			operation.ReportProgress(ctx, operation.ProgressUpdate{Message: "Compacting session (3/3 chunks)...", Done: 3, Total: 3})
		}
		return command.OperationReply{Lines: []string{"compacted: true", "summaries_written: 3"}}
	}
	return command.OperationReply{Lines: []string{"effective_mode: steer"}}
}

func newLongRunningCommandRig(t *testing.T, ops command.Operations, minEdit time.Duration) *commandRig {
	t.Helper()
	binding := CommandBinding()
	binding.Names = append(binding.Names, "sessions")
	group := command.Definition{
		Name:     "sessions",
		Usage:    "<verb> [arguments]",
		Summary:  "Manage sessions",
		Audience: command.AudienceOwner,
		Kind:     command.KindOperation,
		MinArgs:  1,
		MaxArgs:  command.Variadic,
	}
	registry, err := command.NewRegistry(append(command.Catalog(), group), binding)
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	sessions := &commandSessions{}
	dispatcher, err := command.NewDispatcher(registry, &command.Ports{
		Sessions:   sessions,
		Skills:     pinningSkills{},
		Operations: ops,
	}, nil)
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	rig := newAccessRig(t, accessOpts{commands: dispatcher})
	rig.adapter.cfg.MinEditInterval = configkit.Duration(minEdit)
	rig.adapter.sink = rig.sink
	return &commandRig{accessRig: rig, sessions: sessions}
}

func TestTelegramLongRunningCommandDoesNotBlockFastCommandsAndStreamsProgress(t *testing.T) {
	ops := &slowCompactionOps{
		started:       make(chan struct{}, 2),
		release:       make(chan struct{}),
		emitProgress:  true,
		progressDelay: 25 * time.Millisecond,
	}
	rig := newLongRunningCommandRig(t, ops, 15*time.Millisecond)

	rig.handle(t, privateText(100, ownerUserID, "/sessions compact"))

	select {
	case <-ops.started:
	case <-time.After(3 * time.Second):
		t.Fatal("long-running command did not start")
	}

	fastDone := make(chan struct{})
	go func() {
		defer close(fastDone)
		rig.handle(t, privateText(101, ownerUserID, "/sessions mode steer"))
	}()
	select {
	case <-fastDone:
	case <-time.After(2 * time.Second):
		t.Fatal("fast command blocked behind long-running compact command")
	}

	repliesWhileBlocked := sentTo(rig.h.api, ownerUserID)
	foundFast := false
	foundProgress := false
	for _, msg := range repliesWhileBlocked {
		if strings.Contains(msg, "effective_mode: steer") {
			foundFast = true
		}
		if strings.Contains(msg, "Compacting session") {
			foundProgress = true
		}
	}
	if !foundFast {
		t.Fatalf("expected fast command reply immediately, got %q", repliesWhileBlocked)
	}
	if !foundProgress {
		t.Fatalf("expected lazy progress message posted, got %q", repliesWhileBlocked)
	}

	close(ops.release)
	rig.adapter.WaitCommands()

	if edits := rig.h.api.count("editMessageText"); edits < 1 {
		t.Fatalf("expected throttled progress edit, got editMessageText=%d", edits)
	}
	if deletes := rig.h.api.count("deleteMessage"); deletes != 1 {
		t.Fatalf("expected temporary progress status deleted once, got deleteMessage=%d", deletes)
	}
	finalReplies := sentTo(rig.h.api, ownerUserID)
	foundFinal := false
	for _, msg := range finalReplies {
		if strings.Contains(msg, "compacted: true") {
			foundFinal = true
		}
	}
	if !foundFinal {
		t.Fatalf("expected final compact reply after completion, got %q", finalReplies)
	}
}

func TestTelegramFastCommandEmitsZeroStatusFlickerAndSerializesDuplicateLongRunning(t *testing.T) {
	ops := &slowCompactionOps{
		started:      make(chan struct{}, 2),
		release:      make(chan struct{}),
		emitProgress: false,
	}
	rig := newLongRunningCommandRig(t, ops, 2*time.Second)

	rig.handle(t, privateText(200, ownerUserID, "/sessions mode steer"))
	if got := len(sentTo(rig.h.api, ownerUserID)); got != 1 {
		t.Fatalf("fast command sent %d messages, want 1", got)
	}
	if rig.h.api.count("editMessageText") != 0 || rig.h.api.count("deleteMessage") != 0 {
		t.Fatalf("fast command should not edit or delete status messages")
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		rig.handle(t, privateText(201, ownerUserID, "/sessions compact"))
	}()
	select {
	case <-ops.started:
	case <-time.After(3 * time.Second):
		t.Fatal("first duplicate compact did not start")
	}
	go func() {
		defer wg.Done()
		rig.handle(t, privateText(201, ownerUserID, "/sessions compact"))
	}()
	wg.Wait()
	close(ops.release)
	rig.adapter.WaitCommands()

	if ops.runCount.Load() != 1 {
		t.Fatalf("duplicate redelivery executed operation %d times, want 1", ops.runCount.Load())
	}
	if rig.h.api.count("deleteMessage") != 0 {
		t.Fatalf("no progress posted so expected 0 deleteMessage calls, got %d", rig.h.api.count("deleteMessage"))
	}

	rig.adapter.beginCommandDrain()
	if rig.adapter.spawnLongRunningCommand(t.Context(), func(context.Context) {}) {
		t.Fatalf("expected spawnLongRunningCommand to refuse new commands while draining")
	}
	rig.adapter.clearCommandStop()
}
