package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

type fakeStandingRecorder struct {
	mu    sync.Mutex
	calls []durable.StandingGrantRecordRequest
	db    *sql.DB
	err   error
}

func (f *fakeStandingRecorder) RecordStandingGrant(ctx context.Context, req *durable.StandingGrantRecordRequest) error {
	f.mu.Lock()
	f.calls = append(f.calls, *req)
	f.mu.Unlock()
	if f.db != nil {
		if _, err := dbsqlite.Conn(ctx, f.db).ExecContext(ctx, `INSERT INTO test_grants (id) VALUES (?)`, req.ToolName+":"+req.SessionID); err != nil {
			return err
		}
	}
	return f.err
}

type fakeScopedRecorder struct {
	mu    sync.Mutex
	calls int
	db    *sql.DB
	err   error
}

func (f *fakeScopedRecorder) RecordScopedGrant(ctx context.Context, req durable.ScopedGrantRecordRequest) error {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	return dbsqlite.RunInTx(ctx, f.db, func(txCtx context.Context) error {
		if f.db != nil {
			if _, err := dbsqlite.Conn(txCtx, f.db).ExecContext(txCtx, `INSERT INTO test_grants (id) VALUES (?)`, req.Card.ScopedGrantKey); err != nil {
				return err
			}
		}
		return f.err
	})
}

type fakeCardCloser struct {
	mu     sync.Mutex
	closed []durable.ApprovalCard
	inTx   bool
	db     *sql.DB
	err    error
}

func (f *fakeCardCloser) CloseCard(ctx context.Context, card *durable.ApprovalCard) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.db != nil && dbsqlite.InTx(ctx, f.db) {
		f.inTx = true
	}
	f.closed = append(f.closed, *card)
	return f.err
}

func newApprovalTestRuntime(t *testing.T, clock durable.Clock) (*Runtime, *sql.DB) {
	t.Helper()
	db := openDB(t, newDatabaseFile(t))
	rt := newRuntime(t, db, func(opts *Options) {
		opts.Clock = clock
	})
	return rt, db
}

func seedApprovalTestRun(t *testing.T, db *sql.DB, rt *Runtime, key string) {
	t.Helper()
	rt.DeclareHandlers("turn")
	if _, err := rt.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: key, Payload: []byte(`{}`)}); err != nil {
		t.Fatalf("Start run %s: %v", key, err)
	}
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE IF NOT EXISTS test_grants (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatalf("create test_grants: %v", err)
	}
}

func sampleApprovalCard(runKey, tokenID, signal string, now time.Time) *durable.ApprovalCard {
	full := "full secret-free args"
	return &durable.ApprovalCard{
		TokenID:           tokenID,
		ApprovalID:        durable.FormatApprovalAddr(runKey, signal),
		RunKey:            runKey,
		SignalName:        signal,
		SessionID:         "sess-1",
		TurnID:            runKey,
		ToolName:          "exec",
		ToolVersion:       "1",
		ArgumentsDigest:   strings.Repeat("a", 64),
		PreviewDigest:     "",
		Requester:         "owner",
		RequesterClass:    "owner",
		PersonaID:         "main",
		Channel:           durable.ApprovalChannelDiscord,
		AccountName:       "main",
		OwnerActor:        "discord-owner",
		ScopeA:            "guild-1",
		ScopeB:            "chan-1",
		DeliveryChannel:   "chan-1",
		DeliveryMessageID: "msg-1",
		CardText:          "Run exec?",
		FullArgumentsText: &full,
		ReasonCode:        "require_approval",
		StandingAllowed:   false,
		ScopedGrantKey:    "exec:git status",
		ScopedGrantLabel:  "git status",
		State:             durable.ApprovalCardStatePending,
		CreatedAt:         now,
		ExpiresAt:         now.Add(30 * time.Minute),
	}
}

func TestApprovalCardStoreAndResolver(t *testing.T) {
	t.Run("scoped grant limit error degrades cleanly via savepoint without poisoning outer tx", func(t *testing.T) {
		clock := durabletest.NewManualClock(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
		rt, db := newApprovalTestRuntime(t, clock)
		seedApprovalTestRun(t, db, rt, "turn-sp")

		store := NewApprovalCardStore(db)
		card := sampleApprovalCard("turn-sp", "abcdefghijklmnopqrstuvwxyz", "appr-call-1-0", clock.Now())
		if err := store.CreateCard(t.Context(), card); err != nil {
			t.Fatalf("CreateCard: %v", err)
		}

		scoped := &fakeScopedRecorder{db: db, err: errors.New("allow_limit_exceeded")}
		closer := &fakeCardCloser{db: db}
		resolver := NewApprovalResolver(db, rt, clock, nil, scoped, closer)

		res, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
			TokenID:          card.TokenID,
			Action:           durable.ApprovalActionAllowScoped,
			Channel:          durable.ApprovalChannelDiscord,
			AccountName:      "main",
			Actor:            "discord-owner",
			Scope:            [2]string{"guild-1", "chan-1"},
			CheckChannelAuth: true,
		})
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if res.Decision != durable.ApprovalDecisionApproved || !res.Degraded {
			t.Fatalf("decision=%q degraded=%v, want approved & degraded=true", res.Decision, res.Degraded)
		}

		var grantCount int
		if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM test_grants`).Scan(&grantCount); err != nil {
			t.Fatalf("count grants: %v", err)
		}
		if grantCount != 0 {
			t.Fatalf("test_grants count = %d, want 0 (rolled back by savepoint)", grantCount)
		}

		stored, found, err := store.GetCardByToken(t.Context(), card.TokenID)
		if err != nil || !found {
			t.Fatalf("GetCardByToken: found=%v err=%v", found, err)
		}
		if stored.State != durable.ApprovalCardStateResolved || stored.FullArgumentsText != nil || !stored.DeliveryClosed {
			t.Fatalf("stored card = %+v, want resolved, nil full_arguments_text, delivery_closed=true", stored)
		}
		if closer.inTx {
			t.Fatal("CloseCard ran inside SQLite transaction, want AfterCommit")
		}
		if len(closer.closed) != 1 {
			t.Fatalf("CloseCard calls = %d, want 1", len(closer.closed))
		}
	})

	t.Run("resolve rolls back standing grant if ResolveApproval fails", func(t *testing.T) {
		clock := durabletest.NewManualClock(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
		rt, db := newApprovalTestRuntime(t, clock)
		seedApprovalTestRun(t, db, rt, "turn-rb")

		store := NewApprovalCardStore(db)
		card := sampleApprovalCard("turn-rb", "bbbbbbbbbbbbbbbbbbbbbbbbbb", "appr-call-1-0", clock.Now())
		card.RequesterClass = "trusted"
		card.StandingAllowed = true
		card.StandingTTL = 10 * time.Minute
		card.ScopedGrantKey = ""
		card.ScopedGrantLabel = ""
		if err := store.CreateCard(t.Context(), card); err != nil {
			t.Fatalf("CreateCard: %v", err)
		}
		if err := rt.ResolveApproval(t.Context(), durable.ResolveApprovalRequest{
			ApprovalID: card.ApprovalID,
			Payload:    []byte(`{"pre":"consumed"}`),
		}); err != nil {
			t.Fatalf("pre-consume approval: %v", err)
		}

		standing := &fakeStandingRecorder{db: db}
		resolver := NewApprovalResolver(db, rt, clock, standing, nil, nil)
		_, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
			TokenID:         card.TokenID,
			Action:          durable.ApprovalActionAllowStanding,
			ArgumentsDigest: card.ArgumentsDigest,
			CheckDigest:     true,
		})
		if !fault.HasCode(err, ErrorCodeApprovalConsumed) {
			t.Fatalf("Resolve err = %v, want %s", err, ErrorCodeApprovalConsumed)
		}
		var grantCount int
		if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM test_grants`).Scan(&grantCount); err != nil {
			t.Fatalf("count grants: %v", err)
		}
		if grantCount != 0 {
			t.Fatalf("test_grants count = %d, want 0 (rolled back with ResolveApproval failure)", grantCount)
		}
	})

	t.Run("channel auth and digest mismatch fail closed before state disclosure", func(t *testing.T) {
		clock := durabletest.NewManualClock(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
		rt, db := newApprovalTestRuntime(t, clock)
		seedApprovalTestRun(t, db, rt, "turn-auth")

		store := NewApprovalCardStore(db)
		card := sampleApprovalCard("turn-auth", "cccccccccccccccccccccccccc", "appr-call-1-0", clock.Now())
		if err := store.CreateCard(t.Context(), card); err != nil {
			t.Fatalf("CreateCard: %v", err)
		}
		resolver := NewApprovalResolver(db, rt, clock, nil, nil, nil)

		_, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
			TokenID:          card.TokenID,
			Action:           durable.ApprovalActionApprove,
			Channel:          durable.ApprovalChannelDiscord,
			AccountName:      "main",
			Actor:            "intruder",
			Scope:            [2]string{"guild-1", "chan-1"},
			CheckChannelAuth: true,
		})
		if !fault.HasCode(err, ErrorCodeApprovalDenied) {
			t.Fatalf("wrong actor err = %v, want %s", err, ErrorCodeApprovalDenied)
		}

		_, err = resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
			TokenID:         card.TokenID,
			Action:          durable.ApprovalActionApprove,
			ArgumentsDigest: strings.Repeat("b", 64),
			CheckDigest:     true,
		})
		if !fault.HasCode(err, ErrorCodeApprovalDigestMismatch) {
			t.Fatalf("wrong digest err = %v, want %s", err, ErrorCodeApprovalDigestMismatch)
		}
	})

	t.Run("expired card transitions to expired and clears full_arguments_text", func(t *testing.T) {
		clock := durabletest.NewManualClock(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
		rt, db := newApprovalTestRuntime(t, clock)
		seedApprovalTestRun(t, db, rt, "turn-exp")

		store := NewApprovalCardStore(db)
		card := sampleApprovalCard("turn-exp", "dddddddddddddddddddddddddd", "appr-call-1-0", clock.Now())
		if err := store.CreateCard(t.Context(), card); err != nil {
			t.Fatalf("CreateCard: %v", err)
		}
		clock.Advance(31 * time.Minute)
		resolver := NewApprovalResolver(db, rt, clock, nil, nil, nil)
		_, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
			TokenID:         card.TokenID,
			Action:          durable.ApprovalActionApprove,
			ArgumentsDigest: card.ArgumentsDigest,
			CheckDigest:     true,
		})
		if !fault.HasCode(err, ErrorCodeApprovalExpired) {
			t.Fatalf("expired err = %v, want %s", err, ErrorCodeApprovalExpired)
		}
		stored, found, err := store.GetCardByToken(t.Context(), card.TokenID)
		if err != nil || !found {
			t.Fatalf("GetCardByToken: found=%v err=%v", found, err)
		}
		if stored.State != durable.ApprovalCardStateExpired || stored.FullArgumentsText != nil {
			t.Fatalf("stored = %+v, want expired with nil full_arguments_text", stored)
		}
	})

	t.Run("cascade delete removes approval cards when durable_run is deleted", func(t *testing.T) {
		clock := durabletest.NewManualClock(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
		rt, db := newApprovalTestRuntime(t, clock)
		seedApprovalTestRun(t, db, rt, "turn-cascade")

		store := NewApprovalCardStore(db)
		card := sampleApprovalCard("turn-cascade", "eeeeeeeeeeeeeeeeeeeeeeeeee", "appr-call-1-0", clock.Now())
		if err := store.CreateCard(t.Context(), card); err != nil {
			t.Fatalf("CreateCard: %v", err)
		}
		if _, err := db.ExecContext(t.Context(), `DELETE FROM durable_run WHERE key = 'turn-cascade'`); err != nil {
			t.Fatalf("delete durable_run: %v", err)
		}
		_, found, err := store.GetCardByToken(t.Context(), card.TokenID)
		if err != nil {
			t.Fatalf("GetCardByToken: %v", err)
		}
		if found {
			t.Fatal("approval card survived durable_run cascade delete")
		}
	})

	t.Run("concurrent double-clicks resolve exactly once", func(t *testing.T) {
		clock := durabletest.NewManualClock(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
		rt, db := newApprovalTestRuntime(t, clock)
		seedApprovalTestRun(t, db, rt, "turn-race")

		store := NewApprovalCardStore(db)
		card := sampleApprovalCard("turn-race", "ffffffffffffffffffffffffff", "appr-call-1-0", clock.Now())
		if err := store.CreateCard(t.Context(), card); err != nil {
			t.Fatalf("CreateCard: %v", err)
		}
		resolver := NewApprovalResolver(db, rt, clock, nil, nil, nil)
		var wins, consumed atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
					TokenID:         card.TokenID,
					Action:          durable.ApprovalActionApprove,
					ArgumentsDigest: card.ArgumentsDigest,
					CheckDigest:     true,
				})
				if err == nil {
					wins.Add(1)
				} else if fault.HasCode(err, ErrorCodeApprovalConsumed) {
					consumed.Add(1)
				}
			}()
		}
		wg.Wait()
		if wins.Load() != 1 || consumed.Load() != 7 {
			t.Fatalf("wins=%d consumed=%d, want 1 and 7", wins.Load(), consumed.Load())
		}
	})
}

func TestPrefixedInvocationApprovalSignalIsSlashFree(t *testing.T) {
	clock := durabletest.NewManualClock(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC))
	rt, _ := newApprovalTestRuntime(t, clock)
	rt.RegisterHandler("prefixed", func(ctx context.Context, inv durable.Invocation) error {
		scope := durable.NewTurnScopeWithin(inv, "step/1/")
		sig := scope.ApprovalSignal("call-1-0")
		if strings.Contains(sig, "/") {
			t.Errorf("ApprovalSignal(%q) contains slash: %q", "call-1-0", sig)
		}
		addr := durable.FormatApprovalAddr(inv.Run().Key, sig)
		runKey, parsedSig, err := durable.ParseApprovalAddr(addr)
		if err != nil || runKey != inv.Run().Key || parsedSig != sig {
			t.Errorf("ParseApprovalAddr(%q) = (%q, %q, %v)", addr, runKey, parsedSig, err)
		}
		payload, timedOut, ok := scope.Invocation().WaitUntil(ctx, sig, clock.Now().Add(time.Minute))
		if !ok || timedOut || string(payload) != "ok" {
			t.Errorf("WaitUntil = (%q, %v, %v), want (ok, false, true)", string(payload), timedOut, ok)
		}
		return nil
	})
	_ = startHost(t, rt)

	ref, err := rt.Start(t.Context(), durable.StartRequest{Handler: "prefixed", Key: "run-prefixed", Payload: []byte(`{}`)})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitUntil(t, "approval resolves", func() bool {
		err := rt.ResolveApproval(t.Context(), durable.ResolveApprovalRequest{
			ApprovalID: durable.FormatApprovalAddr(ref.Key, "appr-step-1-call-1-0"),
			Payload:    []byte("ok"),
		})
		return err == nil
	})
	waitUntil(t, "prefixed run succeeds", func() bool {
		st, err := rt.Status(t.Context(), ref)
		return err == nil && st.State == durable.RunSucceeded
	})
}

func TestListOrphanedOpenCardsFractionalSecondBoundary(t *testing.T) {
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(base)
	rt, db := newApprovalTestRuntime(t, clock)
	seedApprovalTestRun(t, db, rt, "turn-frac")

	store := NewApprovalCardStore(db)
	card := sampleApprovalCard("turn-frac", "gggggggggggggggggggggggggg", "appr-call-1-0", base)
	card.ExpiresAt = base.Add(500 * time.Millisecond)
	if err := store.CreateCard(t.Context(), card); err != nil {
		t.Fatalf("CreateCard: %v", err)
	}

	orphans, err := store.ListOrphanedOpenCards(t.Context(), base, 10)
	if err != nil {
		t.Fatalf("ListOrphanedOpenCards at T: %v", err)
	}
	if len(orphans) != 0 {
		t.Fatalf("orphans at T = %d, want 0 (card expires at T+500ms)", len(orphans))
	}

	orphans, err = store.ListOrphanedOpenCards(t.Context(), base.Add(500*time.Millisecond), 10)
	if err != nil {
		t.Fatalf("ListOrphanedOpenCards at T+500ms: %v", err)
	}
	if len(orphans) != 1 || orphans[0].TokenID != card.TokenID {
		t.Fatalf("orphans at T+500ms = %+v, want [%s]", orphans, card.TokenID)
	}
}

func TestApprovalCardScrubbingAcrossTerminalAndClosurePaths(t *testing.T) {
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	t.Run("resolve without delivery message scrubs card text and entities immediately", func(t *testing.T) {
		clock := durabletest.NewManualClock(base)
		rt, db := newApprovalTestRuntime(t, clock)
		seedApprovalTestRun(t, db, rt, "turn-http-scrub")

		store := NewApprovalCardStore(db)
		card := sampleApprovalCard("turn-http-scrub", "hhhhhhhhhhhhhhhhhhhhhhhhhh", "appr-call-1-0", base)
		card.Channel = durable.ApprovalChannelHTTP
		card.DeliveryMessageID = ""
		card.DeliveryClosed = true
		card.CardText = "Run secret-http-command?"
		card.CardEntitiesJSON = `[{"type":"code","offset":0,"length":5}]`
		card.PreviewDigest = strings.Repeat("b", 64)
		if err := store.CreateCard(t.Context(), card); err != nil {
			t.Fatalf("CreateCard: %v", err)
		}

		resolver := NewApprovalResolver(db, rt, clock, nil, nil, nil)
		res, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
			TokenID:    card.TokenID,
			Action:     durable.ApprovalActionApprove,
			ResolvedBy: "owner",
		})
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		wantScrubbed := durable.ScrubbedApprovalCardText(card.ToolName, card.ToolVersion, durable.ApprovalCardStateResolved, durable.ApprovalDecisionApproved, card.ArgumentsDigest, card.PreviewDigest)
		if res.Card.CardText != wantScrubbed || res.Card.CardEntitiesJSON != "" || !res.Card.DeliveryClosed {
			t.Fatalf("returned card = (text=%q entities=%q closed=%v), want (%q, \"\", true)", res.Card.CardText, res.Card.CardEntitiesJSON, res.Card.DeliveryClosed, wantScrubbed)
		}
		stored, found, err := store.GetCardByToken(t.Context(), card.TokenID)
		if err != nil || !found {
			t.Fatalf("GetCardByToken: found=%v err=%v", found, err)
		}
		if stored.CardText != wantScrubbed || stored.CardEntitiesJSON != "" || strings.Contains(stored.CardText, "secret-http-command") {
			t.Fatalf("stored card = (text=%q entities=%q)", stored.CardText, stored.CardEntitiesJSON)
		}
	})

	t.Run("resolve with channel message keeps card text for CloseCard then scrubs on MarkDeliveryClosed", func(t *testing.T) {
		clock := durabletest.NewManualClock(base)
		rt, db := newApprovalTestRuntime(t, clock)
		seedApprovalTestRun(t, db, rt, "turn-chan-scrub")

		store := NewApprovalCardStore(db)
		card := sampleApprovalCard("turn-chan-scrub", "iiiiiiiiiiiiiiiiiiiiiiiiii", "appr-call-1-0", base)
		card.DeliveryMessageID = "msg-chan-1"
		card.CardText = "Run secret-chan-command?"
		card.CardEntitiesJSON = `[{"type":"bold","offset":0,"length":3}]`
		if err := store.CreateCard(t.Context(), card); err != nil {
			t.Fatalf("CreateCard: %v", err)
		}

		closer := &fakeCardCloser{db: db}
		resolver := NewApprovalResolver(db, rt, clock, nil, nil, closer)
		res, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
			TokenID:    card.TokenID,
			Action:     durable.ApprovalActionApprove,
			ResolvedBy: "owner",
		})
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if len(closer.closed) != 1 || closer.closed[0].CardText != "Run secret-chan-command?" || closer.closed[0].CardEntitiesJSON != `[{"type":"bold","offset":0,"length":3}]` {
			t.Fatalf("CloseCard saw %+v, want 1 call with intact card text and entities", closer.closed)
		}
		if res.Card.CardText != "Run secret-chan-command?" {
			t.Fatalf("returned card text = %q, want intact before delivery close", res.Card.CardText)
		}
		stored, found, err := store.GetCardByToken(t.Context(), card.TokenID)
		if err != nil || !found {
			t.Fatalf("GetCardByToken: found=%v err=%v", found, err)
		}
		wantScrubbed := durable.ScrubbedApprovalCardText(card.ToolName, card.ToolVersion, durable.ApprovalCardStateResolved, durable.ApprovalDecisionApproved, card.ArgumentsDigest, card.PreviewDigest)
		if !stored.DeliveryClosed || stored.CardText != wantScrubbed || stored.CardEntitiesJSON != "" {
			t.Fatalf("stored after close = (closed=%v text=%q entities=%q), want (true, %q, \"\")", stored.DeliveryClosed, stored.CardText, stored.CardEntitiesJSON, wantScrubbed)
		}
	})

	t.Run("TransitionCardTerminal and MarkDeliveryClosed scrub only when terminal and closed", func(t *testing.T) {
		clock := durabletest.NewManualClock(base)
		rt, db := newApprovalTestRuntime(t, clock)
		seedApprovalTestRun(t, db, rt, "turn-trans-1")
		seedApprovalTestRun(t, db, rt, "turn-trans-2")
		seedApprovalTestRun(t, db, rt, "turn-trans-3")

		store := NewApprovalCardStore(db)
		noMsg := sampleApprovalCard("turn-trans-1", "jjjjjjjjjjjjjjjjjjjjjjjjjj", "appr-call-1-0", base)
		noMsg.DeliveryMessageID = ""
		noMsg.CardText = "secret-no-msg"
		noMsg.CardEntitiesJSON = `[{"type":"code"}]`
		if err := store.CreateCard(t.Context(), noMsg); err != nil {
			t.Fatalf("CreateCard noMsg: %v", err)
		}
		ok, updated, err := store.TransitionCardTerminal(t.Context(), noMsg.TokenID, durable.ApprovalCardStateExpired, base.Add(time.Minute))
		if err != nil || !ok {
			t.Fatalf("TransitionCardTerminal noMsg: ok=%v err=%v", ok, err)
		}
		wantNoMsg := durable.ScrubbedApprovalCardText(noMsg.ToolName, noMsg.ToolVersion, durable.ApprovalCardStateExpired, "", noMsg.ArgumentsDigest, noMsg.PreviewDigest)
		if !updated.DeliveryClosed || updated.CardText != wantNoMsg || updated.CardEntitiesJSON != "" {
			t.Fatalf("noMsg after transition = (closed=%v text=%q entities=%q)", updated.DeliveryClosed, updated.CardText, updated.CardEntitiesJSON)
		}

		withMsg := sampleApprovalCard("turn-trans-2", "kkkkkkkkkkkkkkkkkkkkkkkkkk", "appr-call-1-0", base)
		withMsg.DeliveryMessageID = "msg-2"
		withMsg.CardText = "secret-with-msg"
		withMsg.CardEntitiesJSON = `[{"type":"code"}]`
		if err := store.CreateCard(t.Context(), withMsg); err != nil {
			t.Fatalf("CreateCard withMsg: %v", err)
		}
		ok, updated, err = store.TransitionCardTerminal(t.Context(), withMsg.TokenID, durable.ApprovalCardStateCancelled, base.Add(time.Minute))
		if err != nil || !ok {
			t.Fatalf("TransitionCardTerminal withMsg: ok=%v err=%v", ok, err)
		}
		if updated.DeliveryClosed || updated.CardText != "secret-with-msg" || updated.CardEntitiesJSON != `[{"type":"code"}]` {
			t.Fatalf("withMsg before close = (closed=%v text=%q entities=%q), want intact", updated.DeliveryClosed, updated.CardText, updated.CardEntitiesJSON)
		}
		if err := store.MarkDeliveryClosed(t.Context(), withMsg.TokenID); err != nil {
			t.Fatalf("MarkDeliveryClosed withMsg: %v", err)
		}
		closedCard, _, _ := store.GetCardByToken(t.Context(), withMsg.TokenID)
		wantWithMsg := durable.ScrubbedApprovalCardText(withMsg.ToolName, withMsg.ToolVersion, durable.ApprovalCardStateCancelled, "", withMsg.ArgumentsDigest, withMsg.PreviewDigest)
		if !closedCard.DeliveryClosed || closedCard.CardText != wantWithMsg || closedCard.CardEntitiesJSON != "" {
			t.Fatalf("withMsg after MarkDeliveryClosed = (closed=%v text=%q entities=%q)", closedCard.DeliveryClosed, closedCard.CardText, closedCard.CardEntitiesJSON)
		}

		openCard := sampleApprovalCard("turn-trans-3", "llllllllllllllllllllllllll", "appr-call-1-0", base)
		openCard.CardText = "still-pending-text"
		openCard.CardEntitiesJSON = `[{"type":"code"}]`
		if err := store.CreateCard(t.Context(), openCard); err != nil {
			t.Fatalf("CreateCard openCard: %v", err)
		}
		if err := store.MarkDeliveryClosed(t.Context(), openCard.TokenID); err != nil {
			t.Fatalf("MarkDeliveryClosed openCard: %v", err)
		}
		reloadedOpen, _, _ := store.GetCardByToken(t.Context(), openCard.TokenID)
		if !reloadedOpen.DeliveryClosed || reloadedOpen.CardText != "still-pending-text" || reloadedOpen.CardEntitiesJSON != `[{"type":"code"}]` {
			t.Fatalf("non-terminal MarkDeliveryClosed mutated card text: %+v", reloadedOpen)
		}
	})

	t.Run("markCardTerminalTx handles opening race with DeliveryMessageID and scrubs when message id empty", func(t *testing.T) {
		clock := durabletest.NewManualClock(base)
		rt, db := newApprovalTestRuntime(t, clock)
		seedApprovalTestRun(t, db, rt, "turn-open-race")
		seedApprovalTestRun(t, db, rt, "turn-open-empty")

		store := NewApprovalCardStore(db)
		openingRace := sampleApprovalCard("turn-open-race", "mmmmmmmmmmmmmmmmmmmmmmmmmm", "appr-call-1-0", base)
		openingRace.State = durable.ApprovalCardStateOpening
		openingRace.DeliveryMessageID = ""
		openingRace.DeliveryClosed = false
		openingRace.CardText = "secret-opening-race"
		openingRace.CardEntitiesJSON = `[{"type":"code"}]`
		if err := store.CreateCard(t.Context(), openingRace); err != nil {
			t.Fatalf("CreateCard openingRace: %v", err)
		}

		openingEmpty := sampleApprovalCard("turn-open-empty", "nnnnnnnnnnnnnnnnnnnnnnnnnn", "appr-call-1-0", base)
		openingEmpty.State = durable.ApprovalCardStateOpening
		openingEmpty.DeliveryMessageID = ""
		openingEmpty.DeliveryClosed = false
		openingEmpty.CardText = "secret-opening-empty"
		openingEmpty.CardEntitiesJSON = `[{"type":"code"}]`
		if err := store.CreateCard(t.Context(), openingEmpty); err != nil {
			t.Fatalf("CreateCard openingEmpty: %v", err)
		}

		clock.Advance(31 * time.Minute)
		resolver := NewApprovalResolver(db, rt, clock, nil, nil, nil)

		if _, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
			TokenID:           openingRace.TokenID,
			Action:            durable.ApprovalActionApprove,
			DeliveryMessageID: "msg-from-click",
		}); !fault.HasCode(err, ErrorCodeApprovalExpired) {
			t.Fatalf("Resolve expired openingRace err = %v, want %s", err, ErrorCodeApprovalExpired)
		}
		raced, _, _ := store.GetCardByToken(t.Context(), openingRace.TokenID)
		if raced.State != durable.ApprovalCardStateExpired || raced.DeliveryMessageID != "msg-from-click" || raced.DeliveryClosed || raced.CardText != "secret-opening-race" {
			t.Fatalf("openingRace after expired Resolve = (state=%q msgID=%q closed=%v text=%q)", raced.State, raced.DeliveryMessageID, raced.DeliveryClosed, raced.CardText)
		}

		if _, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
			TokenID: openingEmpty.TokenID,
			Action:  durable.ApprovalActionApprove,
		}); !fault.HasCode(err, ErrorCodeApprovalExpired) {
			t.Fatalf("Resolve expired openingEmpty err = %v, want %s", err, ErrorCodeApprovalExpired)
		}
		emptied, _, _ := store.GetCardByToken(t.Context(), openingEmpty.TokenID)
		wantEmpty := durable.ScrubbedApprovalCardText(openingEmpty.ToolName, openingEmpty.ToolVersion, durable.ApprovalCardStateExpired, "", openingEmpty.ArgumentsDigest, openingEmpty.PreviewDigest)
		if emptied.State != durable.ApprovalCardStateExpired || !emptied.DeliveryClosed || emptied.CardText != wantEmpty || emptied.CardEntitiesJSON != "" {
			t.Fatalf("openingEmpty after expired Resolve = (state=%q closed=%v text=%q entities=%q)", emptied.State, emptied.DeliveryClosed, emptied.CardText, emptied.CardEntitiesJSON)
		}
	})
}

type acceptAllUnlockVerifier struct{}

func (acceptAllUnlockVerifier) VerifyAndConsume(context.Context, *durable.ApprovalUnlockVerifyRequest) error {
	return nil
}

func TestApprovalResolverClosesAppChannelCardWithoutDeliveryRows(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	t.Run("resolve invokes CloseCard for app channel card with empty delivery message id", func(t *testing.T) {
		clock := durabletest.NewManualClock(base)
		rt, db := newApprovalTestRuntime(t, clock)
		store := NewApprovalCardStore(db)
		closer := &fakeCardCloser{db: db}
		resolver := NewApprovalResolverWithOptions(&ApprovalResolverOptions{
			DB:             db,
			Runtime:        rt,
			Clock:          clock,
			Closer:         closer,
			UnlockVerifier: acceptAllUnlockVerifier{},
		})

		card := &durable.ApprovalCard{
			TokenID:         "app-ext-resolve-1",
			ApprovalID:      "self_improve:prop-1",
			Kind:            durable.ApprovalKindSelfImprove,
			RiskClass:       durable.ApprovalRiskTrustGrant,
			FreshApproval:   true,
			SessionID:       "self_improve:prop-1",
			TurnID:          "prop-1",
			ToolName:        "improve.decide",
			ToolVersion:     "v1",
			ArgumentsDigest: strings.Repeat("b", 64),
			Requester:       "owner",
			RequesterClass:  "owner",
			PersonaID:       "main",
			Channel:         durable.ApprovalChannelApp,
			OwnerActor:      "owner",
			CardText:        "Approve self-improvement",
			State:           durable.ApprovalCardStatePending,
			CreatedAt:       base,
			ExpiresAt:       base.Add(30 * time.Minute),
		}
		if err := store.CreateCard(t.Context(), card); err != nil {
			t.Fatalf("CreateCard: %v", err)
		}

		res, err := resolver.Resolve(t.Context(), &durable.ResolveApprovalCardRequest{
			TokenID:     card.TokenID,
			Action:      durable.ApprovalActionApprove,
			Channel:     durable.ApprovalChannelApp,
			Actor:       "owner",
			DeviceID:    "dev-owner-1",
			UnlockProof: &durable.ApprovalUnlockProof{Nonce: "n1", SigFormat: "ed25519", SignatureB64: "sig"},
		})
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if res.Decision != durable.ApprovalDecisionApproved {
			t.Fatalf("decision = %q, want approved", res.Decision)
		}
		closer.mu.Lock()
		closedCount := len(closer.closed)
		var closedCard durable.ApprovalCard
		if closedCount > 0 {
			closedCard = closer.closed[0]
		}
		closer.mu.Unlock()
		if closedCount != 1 || closedCard.TokenID != card.TokenID || closedCard.State != durable.ApprovalCardStateResolved {
			t.Fatalf("closer.closed = %d (%+v), want 1 resolved card", closedCount, closedCard)
		}
	})

	t.Run("expire invokes CloseCard for app channel card with empty delivery message id", func(t *testing.T) {
		clock := durabletest.NewManualClock(base)
		rt, db := newApprovalTestRuntime(t, clock)
		store := NewApprovalCardStore(db)
		closer := &fakeCardCloser{db: db}
		resolver := NewApprovalResolver(db, rt, clock, nil, nil, closer)

		card := &durable.ApprovalCard{
			TokenID:         "app-ext-expire-1",
			ApprovalID:      "desktop_policy:dev-1",
			Kind:            durable.ApprovalKindDeviceGrant,
			RiskClass:       durable.ApprovalRiskTrustGrant,
			FreshApproval:   true,
			SessionID:       "system/desktop_policy/req-1",
			TurnID:          "req-1",
			ToolName:        "desktop.policy.dev-1",
			ToolVersion:     "v1",
			ArgumentsDigest: strings.Repeat("c", 64),
			Requester:       "owner",
			RequesterClass:  "owner",
			PersonaID:       "main",
			Channel:         durable.ApprovalChannelApp,
			OwnerActor:      "owner",
			CardText:        "Enable desktop policy",
			State:           durable.ApprovalCardStatePending,
			CreatedAt:       base,
			ExpiresAt:       base.Add(10 * time.Minute),
		}
		if err := store.CreateCard(t.Context(), card); err != nil {
			t.Fatalf("CreateCard: %v", err)
		}

		transitioned, updated, err := resolver.ExpireOrCancel(t.Context(), card.TokenID, durable.ApprovalCardStateExpired, base.Add(15*time.Minute))
		if err != nil || !transitioned || updated == nil {
			t.Fatalf("ExpireOrCancel = (%v, %+v, %v)", transitioned, updated, err)
		}
		closer.mu.Lock()
		closedCount := len(closer.closed)
		var closedCard durable.ApprovalCard
		if closedCount > 0 {
			closedCard = closer.closed[0]
		}
		closer.mu.Unlock()
		if closedCount != 1 || closedCard.TokenID != card.TokenID || closedCard.State != durable.ApprovalCardStateExpired {
			t.Fatalf("closer.closed = %d (%+v), want 1 expired card", closedCount, closedCard)
		}
	})
}
