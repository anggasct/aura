package toolbroker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

type slowArtifactStore struct {
	storage.ArtifactStore
	delay time.Duration
}

func (s *slowArtifactStore) Put(ctx context.Context, _ io.Reader, _ *storage.ArtifactMetadata) (storage.ArtifactRef, error) {
	select {
	case <-time.After(s.delay):
		return storage.ArtifactRef{ID: "art-slow", SizeBytes: 1024}, nil
	case <-ctx.Done():
		return storage.ArtifactRef{}, ctx.Err()
	}
}

type blockingArtifactStore struct {
	storage.ArtifactStore
	started chan struct{}
}

func (s *blockingArtifactStore) Put(ctx context.Context, _ io.Reader, _ *storage.ArtifactMetadata) (storage.ArtifactRef, error) {
	close(s.started)
	<-ctx.Done()
	return storage.ArtifactRef{}, ctx.Err()
}

func TestFinalizationTimeoutFallsBackToInlineAndParentCancelStopsWithoutFallback(t *testing.T) {
	t.Run("finalization sub-timeout falls back to inline truncation", func(t *testing.T) {
		clock := durabletest.NewManualClock(time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC))
		db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema())
		now := clock.Now()
		if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{ID: "session-1", OwnerID: principal.OwnerID, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("create session: %v", err)
		}
		journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db), Clock: clock})
		if err != nil {
			t.Fatalf("NewJournal: %v", err)
		}
		exec, err := effect.NewExecutor(journal)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		artifacts := &blockingArtifactStore{started: make(chan struct{})}
		broker, err := New(&Options{
			HostCapabilities:     capabilitytest.Host(t),
			Effects:              exec,
			Artifacts:            artifacts,
			MaxInlineResultBytes: 256,
			Clock:                clock,
			FinalizationTimeout:  5 * time.Second,
			ApprovalDecider:      func(context.Context, *ApprovalPrompt) (bool, error) { return true, nil },
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		def := tools.Definition{
			Name: "big_effect", Version: "v1", Schema: json.RawMessage(`{"type":"object"}`),
			RequiresApproval: true, Effectful: true, Validator: strictObjectValidator,
		}
		rule := DefaultRule(&def)
		big := json.RawMessage(`{"payload":"` + strings.Repeat("a", 1024) + `"}`)
		if err := broker.RegisterTool(&def, func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
			return ToolResult{Class: ResultOK, Output: big}, nil
		}, &rule); err != nil {
			t.Fatalf("RegisterTool: %v", err)
		}

		done := make(chan struct{})
		var res ToolResult
		var execErr error
		go func() {
			defer close(done)
			req := &ToolRequest{
				RequestID: "req-1", TurnID: "turn-1", SessionID: "session-1",
				PrincipalID: principal.OwnerID, PrincipalClass: principal.ClassOwner,
				ToolName: "big_effect", ToolVersion: "v1", Arguments: json.RawMessage(`{}`),
				Trust: approval.TrustOwnerInput, IdempotencyKey: "fin-timeout-1", EventSequence: 1,
			}
			res, execErr = broker.Execute(t.Context(), req)
		}()

		<-artifacts.started
		clock.Advance(5*time.Second + time.Millisecond)
		<-done

		if execErr != nil || res.Class != ResultOK || !res.Truncated {
			t.Fatalf("Execute = %+v, %v; want truncated ResultOK after finalization timeout", res, execErr)
		}
		intents, err := journal.ListByState(t.Context(), effect.StateSucceeded, 0)
		if err != nil || len(intents) != 1 {
			t.Fatalf("succeeded intents = %+v, %v; want 1", intents, err)
		}
	})

	t.Run("parent cancel during artifact put stops without inline fallback", func(t *testing.T) {
		artifacts := &blockingArtifactStore{started: make(chan struct{})}
		broker, err := New(&Options{
			HostCapabilities:     capabilitytest.Host(t),
			Artifacts:            artifacts,
			MaxInlineResultBytes: 256,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		parentCtx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := broker.boundOutput(parentCtx, &ToolRequest{
				RequestID: "req-2", SessionID: "session-1", ToolName: "big_effect",
			}, &ToolResult{Output: json.RawMessage(`{"payload":"` + strings.Repeat("b", 1024) + `"}`)}, 256)
			done <- err
		}()
		<-artifacts.started
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("boundOutput after parent cancel = %v, want context.Canceled", err)
		}
	})
}

func TestFinalizationSlowLeaseRenewalWithSynctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := durable.RealClock()
		db := sqlitetest.OpenMigrated(t, turnstore.Schema(), effect.Schema())
		now := clock.Now()
		if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{ID: "session-1", OwnerID: principal.OwnerID, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("create session: %v", err)
		}
		journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db), Clock: clock})
		if err != nil {
			t.Fatalf("NewJournal: %v", err)
		}
		exec, err := effect.NewExecutor(journal)
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		broker, err := New(&Options{
			HostCapabilities:     capabilitytest.Host(t),
			Effects:              exec,
			Artifacts:            &slowArtifactStore{delay: 25 * time.Second},
			MaxInlineResultBytes: 256,
			Clock:                clock,
			FinalizationTimeout:  defaultFinalizationTimeout,
			ApprovalDecider:      func(context.Context, *ApprovalPrompt) (bool, error) { return true, nil },
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		def := tools.Definition{
			Name: "slow_fin", Version: "v1", Schema: json.RawMessage(`{"type":"object"}`),
			RequiresApproval: true, Effectful: true, Validator: strictObjectValidator,
		}
		rule := DefaultRule(&def)
		big := json.RawMessage(`{"payload":"` + strings.Repeat("x", 1024) + `"}`)
		if err := broker.RegisterTool(&def, func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
			return ToolResult{Class: ResultOK, Output: big}, nil
		}, &rule); err != nil {
			t.Fatalf("RegisterTool: %v", err)
		}

		res, err := broker.Execute(t.Context(), &ToolRequest{
			RequestID: "req-slow", TurnID: "turn-slow", SessionID: "session-1",
			PrincipalID: principal.OwnerID, PrincipalClass: principal.ClassOwner,
			ToolName: "slow_fin", ToolVersion: "v1", Arguments: json.RawMessage(`{}`),
			Trust: approval.TrustOwnerInput, IdempotencyKey: "fin-slow-1", EventSequence: 1,
		})
		if err != nil || res.Class != ResultOK || !strings.Contains(string(res.Output), "art-slow") {
			t.Fatalf("Execute = %+v, %v; want ResultOK referencing art-slow", res, err)
		}
		intents, err := journal.ListByState(t.Context(), effect.StateSucceeded, 0)
		if err != nil || len(intents) != 1 {
			t.Fatalf("succeeded intents = %+v, %v; want 1", intents, err)
		}
	})
}
