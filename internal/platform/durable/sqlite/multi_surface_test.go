package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type fixedClock struct {
	now time.Time
}

func (c fixedClock) Now() time.Time { return c.now }

func (c fixedClock) Timer(_ time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.now
	return ch
}

type stubUnlockVerifier struct {
	mu      sync.Mutex
	calls   int
	lastReq *durable.ApprovalUnlockVerifyRequest
	err     error
}

func (v *stubUnlockVerifier) VerifyAndConsume(_ context.Context, req *durable.ApprovalUnlockVerifyRequest) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls++
	cp := *req
	v.lastReq = &cp
	return v.err
}

type stubSettlementHook struct {
	mu           sync.Mutex
	resolved     []string
	terminal     []string
	resolvedErr  error
	terminalErr  error
	verifyInTxDB *sql.DB
}

func (h *stubSettlementHook) OnResolved(ctx context.Context, card *durable.ApprovalCard, decision string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.verifyInTxDB != nil {
		var state string
		if err := dbsqlite.Conn(ctx, h.verifyInTxDB).QueryRowContext(ctx,
			`SELECT state FROM durable_approval_card WHERE token_id = ?`, card.TokenID).Scan(&state); err != nil {
			return err
		}
		if state != durable.ApprovalCardStateResolved {
			return errors.New("expected resolved state inside settlement tx")
		}
	}
	if h.resolvedErr != nil {
		return h.resolvedErr
	}
	h.resolved = append(h.resolved, card.TokenID+":"+decision)
	return nil
}

func (h *stubSettlementHook) OnTerminal(_ context.Context, card *durable.ApprovalCard, state string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.terminalErr != nil {
		return h.terminalErr
	}
	h.terminal = append(h.terminal, card.TokenID+":"+state)
	return nil
}

type recordingCloser struct {
	mu     sync.Mutex
	closed []*durable.ApprovalCard
	done   chan struct{}
}

func (c *recordingCloser) CloseCard(_ context.Context, card *durable.ApprovalCard) error {
	c.mu.Lock()
	cp := *card
	c.closed = append(c.closed, &cp)
	ch := c.done
	c.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return nil
}

func openMultiSurfaceDB(t *testing.T) *sql.DB {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "durable.db")
	sqlitetest.Seed(t, path, turnstore.Schema(), durablesqlite.Schema())
	db, err := dbsqlite.Open(ctx, path, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestOutOfTurnPairingCard_LifecycleSettlementAndUnlockProof(t *testing.T) {
	ctx := t.Context()
	db := openMultiSurfaceDB(t)
	now := time.Date(2026, 12, 9, 3, 0, 0, 0, time.UTC)
	clock := fixedClock{now: now}

	store := durablesqlite.NewApprovalCardStore(db)
	verifier := &stubUnlockVerifier{}
	hook := &stubSettlementHook{verifyInTxDB: db}
	closer := &recordingCloser{done: make(chan struct{}, 2)}
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clock,
		Closer:         closer,
		UnlockVerifier: verifier,
		SettlementHook: hook,
	})

	digest := strings.Repeat("a", 64)
	card := &durable.ApprovalCard{
		TokenID:         "tok-pair-1",
		ApprovalID:      "apr-pair-1",
		Kind:            durable.ApprovalKindPairing,
		RiskClass:       durable.ApprovalRiskTrustGrant,
		FreshApproval:   true,
		SignalName:      "pairing:req1",
		SessionID:       "system/pairing/req1",
		TurnID:          "pair-req1",
		ToolName:        "devices.pair",
		ToolVersion:     "v1",
		ArgumentsDigest: digest,
		Requester:       "owner",
		RequesterClass:  "owner",
		PersonaID:       "main",
		Channel:         durable.ApprovalChannelApp,
		CardText:        "Pair iPhone 16 Pro",
		State:           durable.ApprovalCardStatePending,
		CreatedAt:       now,
		ExpiresAt:       now.Add(5 * time.Minute),
	}
	if err := store.CreateCard(ctx, card); err != nil {
		t.Fatalf("CreateCard pairing: %v", err)
	}
	if err := store.UpsertDelivery(ctx, &durable.ApprovalDelivery{
		ID:         "del-app-1",
		TokenID:    card.TokenID,
		Surface:    durable.ApprovalChannelApp,
		OwnerActor: "owner",
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("UpsertDelivery app: %v", err)
	}
	if err := store.UpsertDelivery(ctx, &durable.ApprovalDelivery{
		ID:          "del-discord-1",
		TokenID:     card.TokenID,
		Surface:     durable.ApprovalChannelDiscord,
		AccountName: "bot1",
		OwnerActor:  "111",
		ScopeA:      "guild1",
		ScopeB:      "chan1",
		MessageID:   "msg-1",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("UpsertDelivery discord: %v", err)
	}

	orphans, err := store.ListOrphanedOpenCards(ctx, now.Add(time.Minute), 10)
	if err != nil {
		t.Fatalf("ListOrphanedOpenCards unexpired: %v", err)
	}
	if len(orphans) != 0 {
		t.Fatalf("unexpired pairing card falsely orphaned: %+v", orphans)
	}

	orphansExpired, err := store.ListOrphanedOpenCards(ctx, now.Add(6*time.Minute), 10)
	if err != nil {
		t.Fatalf("ListOrphanedOpenCards expired: %v", err)
	}
	if len(orphansExpired) != 1 || orphansExpired[0].TokenID != card.TokenID {
		t.Fatalf("expired pairing card not orphaned: %+v", orphansExpired)
	}

	_, err = resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         card.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         durable.ApprovalChannelApp,
		Actor:           "owner",
		DeviceID:        "dev123456789",
		DeviceLabel:     "iPhone 16 Pro",
		ArgumentsDigest: digest,
		CheckDigest:     true,
	})
	if !fault.HasCode(err, durablesqlite.ErrorCodeUnlockProofInvalid) {
		t.Fatalf("missing unlock proof err = %v, want unlock_proof_invalid", err)
	}

	hook.resolvedErr = errors.New("boom")
	_, err = resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         card.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         durable.ApprovalChannelApp,
		Actor:           "owner",
		DeviceID:        "dev123456789",
		DeviceLabel:     "iPhone 16 Pro",
		ArgumentsDigest: digest,
		CheckDigest:     true,
		UnlockProof:     &durable.ApprovalUnlockProof{Nonce: strings.Repeat("n", 32), SigFormat: "ed25519", SignatureB64: "sig"},
	})
	if err == nil {
		t.Fatal("expected rollback when settlement hook fails")
	}
	stillPending, _, err := store.GetCardByToken(ctx, card.TokenID)
	if err != nil || stillPending.State != durable.ApprovalCardStatePending {
		t.Fatalf("card state after hook rollback = %+v, err=%v", stillPending, err)
	}

	hook.resolvedErr = nil
	res, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:         card.TokenID,
		Action:          durable.ApprovalActionApprove,
		Channel:         durable.ApprovalChannelApp,
		Actor:           "owner",
		DeviceID:        "dev123456789",
		DeviceLabel:     "iPhone 16 Pro",
		ArgumentsDigest: digest,
		CheckDigest:     true,
		UnlockProof:     &durable.ApprovalUnlockProof{Nonce: strings.Repeat("n", 32), SigFormat: "ed25519", SignatureB64: "sig"},
	})
	if err != nil {
		t.Fatalf("Resolve pairing: %v", err)
	}
	if res.Decision != durable.ApprovalDecisionApproved || res.Card.ResolvedSurface != durable.ApprovalChannelApp || res.Card.ResolvedDeviceLabel != "iPhone 16 Pro" {
		t.Fatalf("unexpected resolve result: %+v", res.Card)
	}
	if len(hook.resolved) != 1 || hook.resolved[0] != "tok-pair-1:approved" {
		t.Fatalf("hook resolved = %v", hook.resolved)
	}
	select {
	case <-closer.done:
	case <-time.After(2 * time.Second):
		t.Fatal("expected AfterCommit closer to run even when parent DeliveryMessageID is empty")
	}

	_, err = resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:          card.TokenID,
		Action:           durable.ApprovalActionReject,
		Channel:          durable.ApprovalChannelDiscord,
		AccountName:      "bot1",
		Actor:            "111",
		Scope:            [2]string{"guild1", "chan1"},
		CheckChannelAuth: true,
	})
	if !fault.HasCode(err, durablesqlite.ErrorCodeApprovalConsumed) {
		t.Fatalf("second resolve err = %v, want approval_consumed", err)
	}
}

func TestHighRiskCard_RejectDoesNotRequireUnlockProof(t *testing.T) {
	ctx := t.Context()
	db := openMultiSurfaceDB(t)
	now := time.Date(2026, 12, 9, 3, 0, 0, 0, time.UTC)
	clock := fixedClock{now: now}

	store := durablesqlite.NewApprovalCardStore(db)
	verifier := &stubUnlockVerifier{err: fault.New(durablesqlite.ErrorCodeUnlockProofInvalid, "should not be called")}
	resolver := durablesqlite.NewApprovalResolverWithOptions(&durablesqlite.ApprovalResolverOptions{
		DB:             db,
		Clock:          clock,
		UnlockVerifier: verifier,
	})

	card := &durable.ApprovalCard{
		TokenID:         "tok-grant-reject",
		ApprovalID:      "apr-grant-reject",
		Kind:            durable.ApprovalKindDeviceGrant,
		RiskClass:       durable.ApprovalRiskTrustGrant,
		FreshApproval:   true,
		SignalName:      "grant:g1",
		SessionID:       "system/grant/g1",
		TurnID:          "grant-g1",
		ToolName:        "devices.grant",
		ToolVersion:     "v1",
		ArgumentsDigest: strings.Repeat("b", 64),
		Requester:       "owner",
		RequesterClass:  "owner",
		PersonaID:       "main",
		Channel:         durable.ApprovalChannelApp,
		CardText:        "Grant voice",
		State:           durable.ApprovalCardStatePending,
		CreatedAt:       now,
		ExpiresAt:       now.Add(5 * time.Minute),
	}
	if err := store.CreateCard(ctx, card); err != nil {
		t.Fatalf("CreateCard: %v", err)
	}
	res, err := resolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
		TokenID:     card.TokenID,
		Action:      durable.ApprovalActionReject,
		Channel:     durable.ApprovalChannelApp,
		Actor:       "owner",
		DeviceID:    "dev123456789",
		DeviceLabel: "iPad Pro",
	})
	if err != nil {
		t.Fatalf("reject without unlock proof failed: %v", err)
	}
	if res.Decision != durable.ApprovalDecisionRejected || verifier.calls != 0 {
		t.Fatalf("decision=%q verifier.calls=%d", res.Decision, verifier.calls)
	}
}
