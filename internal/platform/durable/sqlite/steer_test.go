package sqlite

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	runtimesessions "github.com/anggasct/aura/internal/platform/turn/sessions"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func interactiveDesc(sessionID, turnID, principalID string, class principal.Class, text string) runtimesessions.Descriptor {
	return runtimesessions.Descriptor{
		TurnID:         turnID,
		SessionID:      sessionID,
		PrincipalID:    principalID,
		PrincipalClass: string(class),
		Origin:         "discord:owner",
		AgentID:        "main",
		Parts:          []runtimesessions.Part{{Text: text}},
	}
}

func TestSessionStoreDeliveryModes_SteerConsumeIdempotentReplay(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t)
	ctx := t.Context()
	turns := turnstore.NewTurnStore(f.db)
	if err := turns.SetSessionDeliveryMode(ctx, testSessionID, turn.DeliveryModeSteer); err != nil {
		t.Fatalf("SetSessionDeliveryMode: %v", err)
	}

	activeReq := &runtimesessions.AdmitRequest{
		Turn:            interactiveDesc(testSessionID, "turn-1", principal.OwnerID, principal.ClassOwner, "start"),
		AcceptedEventID: "ev-1",
		MaxPending:      8,
	}
	res1, err := f.sessions.Admit(ctx, activeReq)
	if err != nil || res1.ToStart == nil {
		t.Fatalf("admit active = (%+v, %v)", res1, err)
	}

	steerReq := &runtimesessions.AdmitRequest{
		Turn:             interactiveDesc(testSessionID, "turn-2", principal.OwnerID, principal.ClassOwner, "pivot now"),
		AcceptedEventID:  "ev-2",
		SteerID:          "steer-abc",
		SteerEventID:     "ev-steer-1",
		MaxPending:       8,
		MaxPendingSteers: 4,
	}
	steerReq.Turn.IdempotencyKey = "idem-steer-1"
	res2, err := f.sessions.Admit(ctx, steerReq)
	if err != nil || !res2.Steered || res2.TargetTurnID != "turn-1" || res2.SteerID != "steer-abc" {
		t.Fatalf("admit steer = (%+v, %v), want Steered=true TargetTurnID=turn-1", res2, err)
	}

	replayRes, err := f.sessions.Admit(ctx, steerReq)
	if err != nil || !replayRes.Replayed || !replayRes.Steered || replayRes.TargetTurnID != "turn-1" || replayRes.SteerID != "steer-abc" {
		t.Fatalf("replayed steer = (%+v, %v), want Replayed=true Steered=true", replayRes, err)
	}

	if _, err := f.sessions.ConsumePendingSteers(ctx, testSessionID, "turn-1", 0, 4); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("step=0 err = %v, want invalid_argument", err)
	}
	first, err := f.sessions.ConsumePendingSteers(ctx, testSessionID, "turn-1", 1, 4)
	if err != nil || len(first) != 1 || first[0].SteerID != "steer-abc" {
		t.Fatalf("ConsumePendingSteers(1) = (%+v, %v), want 1 steer-abc", first, err)
	}
	retry, err := f.sessions.ConsumePendingSteers(ctx, testSessionID, "turn-1", 1, 4)
	if err != nil || len(retry) != 1 || retry[0].SteerID != "steer-abc" {
		t.Fatalf("idempotent retry ConsumePendingSteers(1) = (%+v, %v), want exact same steer", retry, err)
	}
	secondStep, err := f.sessions.ConsumePendingSteers(ctx, testSessionID, "turn-1", 2, 4)
	if err != nil || len(secondStep) != 0 {
		t.Fatalf("ConsumePendingSteers(2) = (%+v, %v), want empty", secondStep, err)
	}
}

func TestSessionStoreDeliveryModes_FallbackPromotionOrderingAndPrincipalIsolation(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t)
	ctx := t.Context()
	turns := turnstore.NewTurnStore(f.db)
	if err := turns.SetSessionDeliveryMode(ctx, testSessionID, turn.DeliveryModeSteer); err != nil {
		t.Fatalf("SetSessionDeliveryMode: %v", err)
	}

	d1 := interactiveDesc(testSessionID, "turn-active", "trusted-user", principal.ClassTrusted, "work")
	if res, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{Turn: d1, AcceptedEventID: "ev-a", MaxPending: 8}); err != nil || res.ToStart == nil {
		t.Fatalf("admit active: %+v %v", res, err)
	}

	s1 := interactiveDesc(testSessionID, "t-s1", "trusted-user", principal.ClassTrusted, "trusted steer")
	s1.IdempotencyKey = "idem-late-steer"
	rS1, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{
		Turn: s1, AcceptedEventID: "ev-s1", SteerID: "steer-late-1", SteerEventID: "ev-st-1", MaxPending: 8, MaxPendingSteers: 4,
	})
	if err != nil || !rS1.Steered {
		t.Fatalf("admit trusted steer: %+v %v", rS1, err)
	}

	s2 := interactiveDesc(testSessionID, "t-s2", principal.OwnerID, principal.ClassOwner, "owner steer")
	rS2, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{
		Turn: s2, AcceptedEventID: "ev-s2", SteerID: "steer-late-2", SteerEventID: "ev-st-2", MaxPending: 8, MaxPendingSteers: 4,
	})
	if err != nil || !rS2.Steered {
		t.Fatalf("admit owner steer: %+v %v", rS2, err)
	}

	newerQueued := interactiveDesc(testSessionID, "turn-newer-queued", principal.OwnerID, principal.ClassOwner, "newer queued")
	newerQueued.Origin = string(turn.OriginSchedule)
	rQ, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{Turn: newerQueued, AcceptedEventID: "ev-q", MaxPending: 8})
	if err != nil || rQ.Steered || rQ.ToStart != nil {
		t.Fatalf("admit newer schedule queued: %+v %v", rQ, err)
	}

	rel1, err := f.sessions.Release(ctx, testSessionID, "turn-active", runtimesessions.ReleaseOptions{CancelSteers: false})
	if err != nil || rel1.ToStart == nil {
		t.Fatalf("Release active: %+v %v", rel1, err)
	}
	if rel1.ToStart.Descriptor.TurnID != "steer-turn-steer-late-1" || rel1.ToStart.Descriptor.PrincipalClass != string(principal.ClassTrusted) {
		t.Fatalf("first promoted turn = %+v, want steer-turn-steer-late-1 (trusted, not escalated)", rel1.ToStart.Descriptor)
	}

	replayAfterPromote, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{
		Turn: s1, AcceptedEventID: "ev-s1-retry", SteerID: "steer-late-retry", MaxPending: 8, MaxPendingSteers: 4,
	})
	if err != nil || !replayAfterPromote.Replayed || replayAfterPromote.Steered || replayAfterPromote.OriginalTurnID != "steer-turn-steer-late-1" {
		t.Fatalf("replay after promote = (%+v, %v), want OriginalTurnID=steer-turn-steer-late-1", replayAfterPromote, err)
	}

	rel2, err := f.sessions.Release(ctx, testSessionID, "steer-turn-steer-late-1", runtimesessions.ReleaseOptions{CancelSteers: false})
	if err != nil || rel2.ToStart == nil || rel2.ToStart.Descriptor.TurnID != "steer-turn-steer-late-2" || rel2.ToStart.Descriptor.PrincipalClass != string(principal.ClassOwner) {
		t.Fatalf("second promoted turn = %+v, want steer-turn-steer-late-2 (owner)", rel2)
	}

	rel3, err := f.sessions.Release(ctx, testSessionID, "steer-turn-steer-late-2", runtimesessions.ReleaseOptions{CancelSteers: false})
	if err != nil || rel3.ToStart == nil || rel3.ToStart.Descriptor.TurnID != "turn-newer-queued" {
		t.Fatalf("third turn = %+v, want turn-newer-queued after promoted steers", rel3)
	}
}

func TestSessionStoreDeliveryModes_InterruptCancelsSteersAndQueuedTurns(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t)
	ctx := t.Context()
	turns := turnstore.NewTurnStore(f.db)

	if err := turns.SetSessionDeliveryMode(ctx, testSessionID, turn.DeliveryModeSteer); err != nil {
		t.Fatalf("SetSessionDeliveryMode(steer): %v", err)
	}
	d1 := interactiveDesc(testSessionID, "turn-1", principal.OwnerID, principal.ClassOwner, "first")
	if _, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{Turn: d1, AcceptedEventID: "ev-1", MaxPending: 2}); err != nil {
		t.Fatalf("admit 1: %v", err)
	}
	s1 := interactiveDesc(testSessionID, "t-s", principal.OwnerID, principal.ClassOwner, "pending steer")
	if res, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{Turn: s1, AcceptedEventID: "ev-s", SteerID: "steer-cancel-me", MaxPending: 2}); err != nil || !res.Steered {
		t.Fatalf("admit steer: %+v %v", res, err)
	}

	if err := turns.SetSessionDeliveryMode(ctx, testSessionID, turn.DeliveryModeInterrupt); err != nil {
		t.Fatalf("SetSessionDeliveryMode(interrupt): %v", err)
	}
	d2 := interactiveDesc(testSessionID, "turn-2", principal.OwnerID, principal.ClassOwner, "interrupt 1")
	r2, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{Turn: d2, AcceptedEventID: "ev-2", MaxPending: 2})
	if err != nil || r2.InterruptTurnID != "turn-1" || r2.Overloaded {
		t.Fatalf("admit interrupt 1 = (%+v, %v)", r2, err)
	}
	var steerState string
	if err := f.db.QueryRowContext(ctx, `SELECT state FROM durable_session_steer WHERE id = 'steer-cancel-me'`).Scan(&steerState); err != nil || steerState != steerStateCancelled {
		t.Fatalf("steer state after interrupt = (%q, %v), want cancelled", steerState, err)
	}

	d3 := interactiveDesc(testSessionID, "turn-3", principal.OwnerID, principal.ClassOwner, "interrupt 2 rapid")
	r3, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{Turn: d3, AcceptedEventID: "ev-3", MaxPending: 2})
	if err != nil || r3.Overloaded || r3.InterruptTurnID != "turn-1" || len(r3.CancelledQueued) != 1 || r3.CancelledQueued[0].TurnID != "turn-2" {
		t.Fatalf("rapid double interrupt = (%+v, %v), want turn-2 cancelled & no overload", r3, err)
	}
}

func TestSessionStoreDeliveryModes_SecurityGuardsAndOverload(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t)
	ctx := t.Context()
	turns := turnstore.NewTurnStore(f.db)
	if err := turns.SetSessionDeliveryMode(ctx, testSessionID, turn.DeliveryModeSteer); err != nil {
		t.Fatalf("SetSessionDeliveryMode: %v", err)
	}
	d1 := interactiveDesc(testSessionID, "turn-owner", principal.OwnerID, principal.ClassOwner, "owner task")
	if _, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{Turn: d1, AcceptedEventID: "ev-1", MaxPending: 8}); err != nil {
		t.Fatalf("admit owner: %v", err)
	}

	guest := interactiveDesc(testSessionID, "turn-guest", "guest-1", principal.ClassPublic, "hijack")
	rGuest, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{Turn: guest, AcceptedEventID: "ev-g", MaxPending: 8})
	if err != nil || rGuest.Steered || rGuest.InterruptTurnID != "" {
		t.Fatalf("guest must fall back to queue, got %+v %v", rGuest, err)
	}

	if _, err := f.sessions.Abort(ctx, testSessionID); err != nil {
		t.Fatalf("Abort: %v", err)
	}
	if _, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{Turn: interactiveDesc(testSessionID, "turn-owner-2", principal.OwnerID, principal.ClassOwner, "owner task 2"), AcceptedEventID: "ev-2", MaxPending: 8}); err != nil {
		t.Fatalf("admit owner 2: %v", err)
	}

	tierOverride := interactiveDesc(testSessionID, "turn-deep", principal.OwnerID, principal.ClassOwner, "deep")
	tierOverride.TierHint = runtimeingress.TierHintDeep
	rTier, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{Turn: tierOverride, AcceptedEventID: "ev-tier", MaxPending: 8})
	if err != nil || rTier.Steered {
		t.Fatalf("TierHint mismatch must fall back to queue, got %+v %v", rTier, err)
	}

	if _, err := f.sessions.Abort(ctx, testSessionID); err != nil {
		t.Fatalf("Abort: %v", err)
	}
	if _, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{Turn: interactiveDesc(testSessionID, "turn-owner-3", principal.OwnerID, principal.ClassOwner, "owner task 3"), AcceptedEventID: "ev-3", MaxPending: 8}); err != nil {
		t.Fatalf("admit owner 3: %v", err)
	}
	s1 := interactiveDesc(testSessionID, "t-lim-1", principal.OwnerID, principal.ClassOwner, "first")
	if res, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{Turn: s1, AcceptedEventID: "ev-c1", SteerID: "steer-lim-1", MaxPending: 8, MaxPendingSteers: 1}); err != nil || !res.Steered {
		t.Fatalf("steer 1: %+v %v", res, err)
	}
	s2 := interactiveDesc(testSessionID, "t-lim-2", principal.OwnerID, principal.ClassOwner, "second")
	resOver, err := f.sessions.Admit(ctx, &runtimesessions.AdmitRequest{Turn: s2, AcceptedEventID: "ev-c2", SteerID: "steer-lim-2", MaxPending: 8, MaxPendingSteers: 1})
	if err != nil || !resOver.Overloaded {
		t.Fatalf("steer 2 over cap = (%+v, %v), want Overloaded=true", resOver, err)
	}

	if err := turns.DeleteSessionsByID(ctx, testSessionOwner, []string{testSessionID}); err != nil {
		t.Fatalf("DeleteSessionsByID: %v", err)
	}
	var remaining int
	if err := f.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM durable_session_steer WHERE session_id = ?`, testSessionID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("remaining steers after cascade = (%d, %v), want 0", remaining, err)
	}
	_ = turnstore.ErrorCodeSessionNotFound
}
