package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestAWorkersTraceIsItsLastStepsWithoutSecrets(t *testing.T) {
	ctx := t.Context()
	db := openFullMigratedDB(t)
	now := time.Date(2026, 12, 19, 14, 0, 0, 0, time.UTC)
	turns := turnstore.NewTurnStore(db)
	if err := turns.CreateSession(ctx, &turn.Session{ID: "child:ch-1", OwnerID: principal.OwnerID, AgentID: "main", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	for seq := uint64(1); seq <= 5; seq++ {
		if err := turns.AppendEvent(ctx, &turn.Event{
			ID: fmt.Sprintf("ev-%d", seq), SessionID: "child:ch-1", Sequence: seq, TurnID: "t", InvocationID: "i", Author: "model",
			Kind: turnstore.EventKindMessage, SchemaVersion: 1, CreatedAt: now,
			Payload: json.RawMessage(fmt.Sprintf(`{"content":{"role":"model","parts":[{"text":"step %d super-secret-xyz987"}]}}`, seq)),
		}); err != nil {
			t.Fatalf("AppendEvent(%d): %v", seq, err)
		}
	}
	vault := secret.New()
	vault.Set("key", "super-secret-xyz987")
	svc := newAppTeamService(db, nil, nil, nil, nil, nil, vault, func() time.Time { return now })

	events := svc.childTraceEvents(ctx, "child:ch-1", 2)
	if len(events) != 2 || events[0].Sequence != 4 || events[1].Sequence != 5 {
		t.Fatalf("events = %+v, want the steps 4 and 5", events)
	}
	for i := range events {
		if strings.Contains(events[i].Summary, "super-secret-xyz987") || !strings.Contains(events[i].Summary, "step") {
			t.Errorf("summary = %q, want the step without the secret", events[i].Summary)
		}
		if !events[i].Untrusted {
			t.Errorf("step %d is shown as trusted", events[i].Sequence)
		}
	}
}
