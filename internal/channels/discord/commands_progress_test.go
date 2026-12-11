package discord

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

type slowDiscordOps struct {
	started       chan struct{}
	release       chan struct{}
	emitProgress  bool
	progressDelay time.Duration
	runCount      atomic.Int32
}

func (s *slowDiscordOps) Plan(group string, tokens []string) command.OperationPlan {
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

func (s *slowDiscordOps) Run(ctx context.Context, run *command.OperationRun) command.OperationReply {
	if run.Plan.Operation == "sessions.compact" {
		s.runCount.Add(1)
		if s.emitProgress {
			operation.ReportProgress(ctx, operation.ProgressUpdate{Message: "Compacting session (scanning history)..."})
			operation.ReportProgress(ctx, operation.ProgressUpdate{Message: "Compacting session (1/2 chunks)...", Done: 1, Total: 2})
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
			operation.ReportProgress(ctx, operation.ProgressUpdate{Message: "Compacting session (2/2 chunks)...", Done: 2, Total: 2})
		}
		return command.OperationReply{Lines: []string{"compacted: true", "summaries_written: 2"}}
	}
	return command.OperationReply{Lines: []string{"effective_mode: steer"}}
}

func (f *commandFixture) withSessionOperations(t *testing.T, ops command.Operations, minEdit time.Duration) {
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
	dispatcher, err := command.NewDispatcher(registry, &command.Ports{
		Sessions:   f.ports,
		Turns:      f.ports,
		Skills:     f.ports,
		Operations: ops,
	}, f.recorder)
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	f.adapter.commands = dispatcher
	f.adapter.cfg.MinEditInterval = configkit.Duration(minEdit)
}

func TestDiscordLongRunningCommandDoesNotBlockFastCommandsAndStreamsProgress(t *testing.T) {
	ops := &slowDiscordOps{
		started:       make(chan struct{}, 2),
		release:       make(chan struct{}),
		emitProgress:  true,
		progressDelay: 25 * time.Millisecond,
	}
	f := newCommandFixture(t)
	f.withSessionOperations(t, ops, 15*time.Millisecond)

	f.admit(t, dmMessage("9500", "111", "/sessions compact"))

	select {
	case <-ops.started:
	case <-time.After(3 * time.Second):
		t.Fatal("discord long-running command did not start")
	}

	fastDone := make(chan struct{})
	go func() {
		defer close(fastDone)
		f.admit(t, dmMessage("9501", "111", "/sessions mode steer"))
	}()
	select {
	case <-fastDone:
	case <-time.After(2 * time.Second):
		t.Fatal("discord fast command blocked behind long-running compact")
	}

	replies := f.replies(t)
	foundFast := false
	foundProgress := false
	for _, r := range replies {
		if strings.Contains(r.content, "effective_mode: steer") {
			foundFast = true
		}
		if strings.Contains(r.content, "Compacting session") {
			foundProgress = true
		}
	}
	if !foundFast {
		t.Fatalf("expected immediate fast reply, got %+v", replies)
	}
	if !foundProgress {
		t.Fatalf("expected lazy progress status post, got %+v", replies)
	}

	close(ops.release)
	f.adapter.WaitCommands()

	f.effects.mu.Lock()
	var editCount, deleteCount int
	for _, req := range f.effects.requests {
		switch req.Operation {
		case opEditMessage:
			editCount++
		case opDeleteMessage:
			deleteCount++
		}
	}
	f.effects.mu.Unlock()

	if editCount < 1 {
		t.Fatalf("expected at least 1 throttled progress edit, got %d", editCount)
	}
	if deleteCount != 1 {
		t.Fatalf("expected temporary status message deleted once, got %d", deleteCount)
	}

	allReplies := f.replies(t)
	foundFinal := false
	for _, r := range allReplies {
		if strings.Contains(r.content, "compacted: true") {
			foundFinal = true
		}
	}
	if !foundFinal {
		t.Fatalf("expected final compact reply, got %+v", allReplies)
	}
}

func TestDiscordFastCommandEmitsZeroStatusFlickerAndSerializesDuplicateLongRunning(t *testing.T) {
	ops := &slowDiscordOps{
		started:      make(chan struct{}, 2),
		release:      make(chan struct{}),
		emitProgress: false,
	}
	f := newCommandFixture(t)
	f.withSessionOperations(t, ops, 2*time.Second)

	f.admit(t, dmMessage("9600", "111", "/sessions mode steer"))
	if replies := f.replies(t); len(replies) != 1 {
		t.Fatalf("fast command replies = %+v, want 1", replies)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		f.admit(t, dmMessage("9601", "111", "/sessions compact"))
	}()
	select {
	case <-ops.started:
	case <-time.After(3 * time.Second):
		t.Fatal("first duplicate compact did not start")
	}
	go func() {
		defer wg.Done()
		f.admit(t, dmMessage("9601", "111", "/sessions compact"))
	}()
	wg.Wait()
	close(ops.release)
	f.adapter.WaitCommands()

	if ops.runCount.Load() != 1 {
		t.Fatalf("duplicate redelivery ran %d times, want 1", ops.runCount.Load())
	}

	f.adapter.beginCommandDrain()
	if f.adapter.spawnLongRunningCommand(t.Context(), func(context.Context) {}) {
		t.Fatalf("expected spawnLongRunningCommand to refuse new commands while draining")
	}
	f.adapter.clearCommandStop()
}
