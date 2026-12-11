package turnops

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestSessionsModeOperationAndReplayValidation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), operation.Schema())
	now := time.Now().UTC().Truncate(time.Millisecond)
	sessID := "main/discord:owner/dm:1"
	if err := turnstore.NewSessionService(db).Create(ctx, &turn.Session{
		ID:        sessID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}

	ops := NewOperations(&OperationDeps{
		DB:                  db,
		DefaultDeliveryMode: turn.DeliveryModeQueue,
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

	res, err := reg.Invoke(ctx, OperationMode, &operation.Call{Caller: ownerCaller, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("inspect mode: %v", err)
	}
	var inspected ModeResult
	if err := json.Unmarshal(res.Data, &inspected); err != nil {
		t.Fatalf("decode inspect: %v", err)
	}
	if inspected.EffectiveMode != turn.DeliveryModeQueue || inspected.SessionOverride != "" || inspected.Updated {
		t.Fatalf("inspect = %+v, want effective=queue override='' updated=false", inspected)
	}

	res, err = reg.Invoke(ctx, OperationMode, &operation.Call{Caller: ownerCaller, Input: json.RawMessage(`{"mode":"steer"}`)})
	if err != nil {
		t.Fatalf("set mode steer: %v", err)
	}
	var updated ModeResult
	if err := json.Unmarshal(res.Data, &updated); err != nil {
		t.Fatalf("decode set: %v", err)
	}
	if updated.EffectiveMode != turn.DeliveryModeSteer || updated.SessionOverride != turn.DeliveryModeSteer || !updated.Updated {
		t.Fatalf("set steer = %+v", updated)
	}

	res, err = reg.Invoke(ctx, OperationMode, &operation.Call{Caller: ownerCaller, Input: json.RawMessage(`{"mode":"default"}`)})
	if err != nil {
		t.Fatalf("reset mode default: %v", err)
	}
	if err := json.Unmarshal(res.Data, &updated); err != nil {
		t.Fatalf("decode reset: %v", err)
	}
	if updated.EffectiveMode != turn.DeliveryModeQueue || updated.SessionOverride != "" || !updated.Updated {
		t.Fatalf("reset = %+v", updated)
	}

	guestCaller := ownerCaller
	guestCaller.PrincipalID = "guest-1"
	guestCaller.Class = principal.ClassPublic
	if _, err := reg.Invoke(ctx, OperationMode, &operation.Call{Caller: guestCaller, Input: json.RawMessage(`{"mode":"steer"}`)}); !fault.HasCode(err, operation.ErrorCodeDenied) {
		t.Fatalf("guest mode set err = %v, want operation_denied", err)
	}

	if _, err := reg.Invoke(ctx, OperationMode, &operation.Call{Caller: ownerCaller, Input: json.RawMessage(`{"session":"wf-run-1","mode":"steer"}`)}); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("reserved session prefix err = %v, want input_invalid", err)
	}

	validSteerEv := &turn.Event{
		ID:            "ev-steer-1",
		SessionID:     sessID,
		Sequence:      1,
		TurnID:        "turn-1",
		Author:        principal.OwnerID,
		Kind:          turn.EventKindTurnSteered,
		SchemaVersion: 1,
		Payload:       json.RawMessage(`{"steer_id":"steer-1","target_turn_id":"turn-1","principal_id":"local-owner","origin":"discord:owner","part_count":1}`),
		CreatedAt:     now,
	}
	if err := turnstore.NewTurnStore(db).AppendEvent(ctx, validSteerEv); err != nil {
		t.Fatalf("AppendEvent steer: %v", err)
	}
	rep, err := ReplaySession(ctx, db, nil, &ReplayRequest{
		SessionID:     sessID,
		CallerOwnerID: principal.OwnerID,
	})
	if err != nil {
		t.Fatalf("ReplaySession with turn.steered: %v", err)
	}
	if rep.UnrecognizedEventCount != 0 || rep.EventCount != 1 {
		t.Fatalf("ReplaySession = %+v, want unrecognized=0 event_count=1", rep)
	}
}
