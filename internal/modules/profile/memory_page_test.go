package profile

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func openMemoryPageProfileDB(t *testing.T) (*SQLiteStore, *Service) {
	t.Helper()
	migrations, err := sqlite.History(turnstore.Schema(), Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	db := sqlitetest.OpenMigrations(t, migrations)
	store, err := NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	svc, err := NewService(store, ServiceOptions{
		MinConfidence: 0.7,
		Scanner:       neverSecretScanner{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return store, svc
}

func seedProfileTestEvents(t *testing.T, store *SQLiteStore, sessionID string, eventIDs []string, now time.Time) {
	t.Helper()
	ctx := t.Context()
	ss := turnstore.NewSessionService(store.db)
	ts := turnstore.NewTurnStore(store.db)
	if err := ss.Create(ctx, &turn.Session{
		ID: sessionID, OwnerID: principal.OwnerID, AgentID: DefaultAgentID, Origin: "app",
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session %s: %v", sessionID, err)
	}
	for i, evID := range eventIDs {
		if err := ts.AppendEvent(ctx, &turn.Event{
			ID: evID, SessionID: sessionID, Sequence: uint64(i + 1), TurnID: "turn-" + evID,
			Author: "user", Kind: turnstore.EventKindMessage, SchemaVersion: 1,
			Payload:   json.RawMessage(`{"content":{"role":"user","parts":[{"text":"test"}]}}`),
			CreatedAt: now.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatalf("append event %s: %v", evID, err)
		}
	}
}

type neverSecretScanner struct{}

func (neverSecretScanner) Contains(string) bool { return false }

type stubLearnChecker struct {
	enabled map[string]bool
}

func (s stubLearnChecker) IsSessionLearnEnabled(_ context.Context, sessionID string) (bool, error) {
	if v, ok := s.enabled[sessionID]; ok {
		return v, nil
	}
	return true, nil
}

type noopModelCaller struct{}

func (noopModelCaller) Extract(_ context.Context, _ *ExtractRequest) (*ExtractResult, error) {
	return &ExtractResult{Text: "[]", Producer: ModelProducer{Provider: "test", Model: "m"}}, nil
}

func TestValidateSentenceAndFallback(t *testing.T) {
	t.Parallel()

	s, ok := ValidateSentence("city", "Jakarta", "You live in Jakarta.", "")
	if !ok || s != "You live in Jakarta." {
		t.Fatalf("ValidateSentence(en) = (%q, %v), want valid sentence", s, ok)
	}

	s, ok = ValidateSentence("city", "Jakarta", "Kamu tinggal di Jakarta.", "")
	if !ok || s != "Kamu tinggal di Jakarta." {
		t.Fatalf("ValidateSentence(id) = (%q, %v), want valid sentence", s, ok)
	}

	s, ok = ValidateSentence("drink", "black coffee", "Kamu suka kopi hitam.", "kopi hitam")
	if !ok || s != "Kamu suka kopi hitam." {
		t.Fatalf("ValidateSentence(translation) = (%q, %v), want valid sentence", s, ok)
	}

	s, ok = ValidateSentence("city", "Jakarta", "You live in Bandung.", "")
	if ok || s != "City: Jakarta" {
		t.Fatalf("ValidateSentence(mismatch) = (%q, %v), want fallback City: Jakarta", s, ok)
	}

	tooLong := "You live in Jakarta " + strings.Repeat("a", 160)
	s, ok = ValidateSentence("city", "Jakarta", tooLong, "")
	if ok || s != "City: Jakarta" {
		t.Fatalf("ValidateSentence(too long) = (%q, %v), want fallback", s, ok)
	}

	if got := FallbackSentence("home_city", "Jakarta"); got != "Home city: Jakarta" {
		t.Fatalf("FallbackSentence = %q, want Home city: Jakarta", got)
	}
}

func TestDirectOwnerOriginAndSessionLearnGate(t *testing.T) {
	t.Parallel()

	allowed := []turn.Origin{
		turn.OriginApp,
		turn.OriginTerminal,
		turn.Origin("discord:owner"),
		turn.Origin("telegram:owner"),
		turn.Origin("email:owner"),
	}
	for _, o := range allowed {
		if !directOwnerOrigin(o) {
			t.Errorf("directOwnerOrigin(%q) = false, want true", o)
		}
	}

	excluded := []turn.Origin{
		turn.OriginSchedule,
		turn.OriginWorkflow,
		turn.OriginChild,
		turn.OriginWebhook,
		turn.OriginProactive,
		turn.OriginHTTP,
		turn.OriginSelfImprove,
	}
	for _, o := range excluded {
		if directOwnerOrigin(o) {
			t.Errorf("directOwnerOrigin(%q) = true, want false", o)
		}
	}

	_, svc := openMemoryPageProfileDB(t)
	ext, err := NewExtractor(svc, noopModelCaller{}, neverSecretScanner{}, "profiling", CurrentPromptVersion, 512, 8, nil)
	if err != nil {
		t.Fatalf("NewExtractor: %v", err)
	}
	mod := &Module{
		service:      svc,
		extractor:    ext,
		learnChecker: stubLearnChecker{enabled: map[string]bool{"sess-off": false, "sess-on": true}},
	}
	type part struct {
		Text string `json:"text"`
	}
	type content struct {
		Role  string `json:"role"`
		Parts []part `json:"parts"`
	}
	type envelope struct {
		Content content `json:"content"`
	}
	payload, err := json.Marshal(envelope{
		Content: content{
			Role:  "user",
			Parts: []part{{Text: "I live in Jakarta"}},
		},
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	events := []turn.Event{{ID: "ev-1", Sequence: 1, Kind: userEventKind, Author: userAuthor, Payload: payload}}

	if err := mod.AfterTurn(t.Context(), &turn.TurnRequest{
		SessionID:      "sess-off",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
	}, events); err != nil {
		t.Fatalf("AfterTurn(learn=0): %v", err)
	}
	if ext.QueueDepth() != 0 {
		t.Fatalf("QueueDepth(learn=0) = %d, want 0", ext.QueueDepth())
	}

	if err := mod.AfterTurn(t.Context(), &turn.TurnRequest{
		SessionID:      "sess-on",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginApp,
	}, events); err != nil {
		t.Fatalf("AfterTurn(OriginApp, learn=1): %v", err)
	}
	if ext.QueueDepth() != 1 {
		t.Fatalf("QueueDepth(OriginApp, learn=1) = %d, want 1", ext.QueueDepth())
	}
}

func TestProofFreeKeepPredicate(t *testing.T) {
	t.Parallel()

	cleanFact := &Fact{ID: "f1", Origin: OriginDerived, TaintSource: ""}
	cleanEv := []Evidence{{SourceEventID: "ev-1", SourceDocID: "", TaintSource: ""}}
	cleanCheck := map[string]KeepEvidenceCheck{
		"ev-1": {SessionExists: true, SessionOrigin: "app"},
	}

	for _, origin := range []string{"app", "terminal", "discord", "discord:123", "telegram", "telegram:456"} {
		chk := map[string]KeepEvidenceCheck{"ev-1": {SessionExists: true, SessionOrigin: origin}}
		if !IsProofFreeKeepEligible(cleanFact, cleanEv, chk) {
			t.Errorf("origin %q should be proof-free eligible", origin)
		}
	}

	cases := []struct {
		name string
		fact *Fact
		ev   []Evidence
		chk  map[string]KeepEvidenceCheck
	}{
		{
			name: "non-derived origin",
			fact: &Fact{ID: "f2", Origin: OriginAgent},
			ev:   cleanEv,
			chk:  cleanCheck,
		},
		{
			name: "tainted fact",
			fact: &Fact{ID: "f3", Origin: OriginDerived, TaintSource: "web_fetch"},
			ev:   cleanEv,
			chk:  cleanCheck,
		},
		{
			name: "empty evidence",
			fact: cleanFact,
			ev:   nil,
			chk:  cleanCheck,
		},
		{
			name: "source doc evidence",
			fact: cleanFact,
			ev:   []Evidence{{SourceEventID: "ev-1", SourceDocID: "doc-1"}},
			chk:  cleanCheck,
		},
		{
			name: "mixed clean and tainted evidence",
			fact: cleanFact,
			ev: []Evidence{
				{SourceEventID: "ev-1"},
				{SourceEventID: "ev-2", TaintSource: "email"},
			},
			chk: map[string]KeepEvidenceCheck{
				"ev-1": {SessionExists: true, SessionOrigin: "app"},
				"ev-2": {SessionExists: true, SessionOrigin: "app"},
			},
		},
		{
			name: "email origin",
			fact: cleanFact,
			ev:   cleanEv,
			chk:  map[string]KeepEvidenceCheck{"ev-1": {SessionExists: true, SessionOrigin: "email"}},
		},
		{
			name: "webhook origin",
			fact: cleanFact,
			ev:   cleanEv,
			chk:  map[string]KeepEvidenceCheck{"ev-1": {SessionExists: true, SessionOrigin: "webhook"}},
		},
		{
			name: "schedule origin",
			fact: cleanFact,
			ev:   cleanEv,
			chk:  map[string]KeepEvidenceCheck{"ev-1": {SessionExists: true, SessionOrigin: "schedule"}},
		},
		{
			name: "http origin",
			fact: cleanFact,
			ev:   cleanEv,
			chk:  map[string]KeepEvidenceCheck{"ev-1": {SessionExists: true, SessionOrigin: "http"}},
		},
		{
			name: "input tainted turn",
			fact: cleanFact,
			ev:   cleanEv,
			chk:  map[string]KeepEvidenceCheck{"ev-1": {SessionExists: true, SessionOrigin: "app", TurnInputTainted: true}},
		},
		{
			name: "attachment turn",
			fact: cleanFact,
			ev:   cleanEv,
			chk:  map[string]KeepEvidenceCheck{"ev-1": {SessionExists: true, SessionOrigin: "app", HasAttachments: true}},
		},
		{
			name: "forwarded message turn",
			fact: cleanFact,
			ev:   cleanEv,
			chk:  map[string]KeepEvidenceCheck{"ev-1": {SessionExists: true, SessionOrigin: "telegram", HasForwardedMessage: true}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if IsProofFreeKeepEligible(tc.fact, tc.ev, tc.chk) {
				t.Errorf("%s: got proof-free eligible, want requires proof", tc.name)
			}
		})
	}
}

func TestCandidateIsolationForgetUndoSweepAndContradiction(t *testing.T) {
	ctx := t.Context()
	store, svc := openMemoryPageProfileDB(t)
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	seedProfileTestEvents(t, store, "main/app/cand00000000000000000000001", []string{"ev-1", "ev-2", "ev-old", "ev-fresh"}, t0)

	cand, err := svc.ProposeTemporalFact(ctx, &TemporalProposal{
		OwnerID:      principal.OwnerID,
		AgentID:      DefaultAgentID,
		Category:     "identity",
		Key:          "city",
		Value:        "Jakarta",
		Sentence:     "You live in Jakarta.",
		SentenceLang: "en",
		Evidence: &Evidence{
			SourceEventID: "ev-1",
			SourceDigest:  ValueDigest("I live in Jakarta"),
			Provider:      "test",
			Model:         "m1",
			PromptVersion: CurrentPromptVersion,
			PromptDigest:  ValueDigest("p"),
			ObservedAt:    t0,
		},
	}, t0)
	if err != nil {
		t.Fatalf("ProposeTemporalFact: %v", err)
	}

	part, err := svc.Retrieve(ctx, &RetrieveQuery{
		OwnerID:      principal.OwnerID,
		MaxFacts:     10,
		MaxTokens:    1000,
		VerifiedOnly: true,
	}, t0)
	if err != nil {
		t.Fatalf("Retrieve before keep: %v", err)
	}
	if len(part.Facts) != 0 {
		t.Fatalf("unverified candidate leaked into Retrieve: %+v", part.Facts)
	}

	accepted, err := svc.AcceptFact(ctx, principal.OwnerID, cand.ID, t0.Add(time.Minute))
	if err != nil {
		t.Fatalf("AcceptFact: %v", err)
	}

	changed, err := svc.ChangeFactBySentence(ctx, principal.OwnerID, accepted.ID, "You live in Bandung now.", t0.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("ChangeFactBySentence: %v", err)
	}
	if changed.Origin != OriginOwner || !changed.OwnerVerified || changed.Sentence != "You live in Bandung now." {
		t.Fatalf("changed fact = %+v", changed)
	}

	conflict, err := svc.ProposeTemporalFact(ctx, &TemporalProposal{
		OwnerID:      principal.OwnerID,
		AgentID:      DefaultAgentID,
		Category:     "identity",
		Key:          "city",
		Value:        "Surabaya",
		Sentence:     "You live in Surabaya.",
		SentenceLang: "en",
		Evidence: &Evidence{
			SourceEventID: "ev-2",
			SourceDigest:  ValueDigest("Actually Surabaya"),
			Provider:      "test",
			Model:         "m1",
			PromptVersion: CurrentPromptVersion,
			PromptDigest:  ValueDigest("p"),
			ObservedAt:    t0.Add(3 * time.Minute),
		},
	}, t0.Add(3*time.Minute))
	if err != nil {
		t.Fatalf("ProposeTemporalFact conflict: %v", err)
	}
	if conflict.Status != StatusCandidate || conflict.ConflictsWithID != changed.ID {
		t.Fatalf("conflict = %+v, want candidate conflicting with %s", conflict, changed.ID)
	}

	forgetAt := t0.Add(time.Hour)
	if _, err := svc.Forget(ctx, &ForgetRequest{OwnerID: principal.OwnerID, FactID: changed.ID}, forgetAt); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	partAfterForget, err := svc.Retrieve(ctx, &RetrieveQuery{
		OwnerID:      principal.OwnerID,
		MaxFacts:     10,
		MaxTokens:    1000,
		VerifiedOnly: true,
	}, forgetAt.Add(time.Minute))
	if err != nil {
		t.Fatalf("Retrieve after forget: %v", err)
	}
	if len(partAfterForget.Facts) != 0 {
		t.Fatalf("forgotten fact still returned: %+v", partAfterForget.Facts)
	}

	restored, err := store.RestoreDeletedFact(ctx, principal.OwnerID, changed.ID, forgetAt.Add(24*time.Hour))
	if err != nil {
		t.Fatalf("RestoreDeletedFact within 30d: %v", err)
	}
	if restored.Status != StatusActive || restored.Origin != OriginOwner || !restored.CreatedAt.Equal(changed.CreatedAt) {
		t.Fatalf("restored = %+v", restored)
	}

	forgetAgainAt := forgetAt.Add(48 * time.Hour)
	if _, err := svc.Forget(ctx, &ForgetRequest{OwnerID: principal.OwnerID, FactID: changed.ID}, forgetAgainAt); err != nil {
		t.Fatalf("Forget again: %v", err)
	}
	if _, err := svc.ProposeTemporalFact(ctx, &TemporalProposal{
		OwnerID:  principal.OwnerID,
		AgentID:  DefaultAgentID,
		Category: "identity",
		Key:      "city",
		Value:    changed.Value,
		Evidence: &Evidence{
			SourceEventID: "ev-old",
			SourceDigest:  ValueDigest("old chat"),
			Provider:      "test",
			Model:         "m1",
			PromptVersion: CurrentPromptVersion,
			PromptDigest:  ValueDigest("p"),
			ObservedAt:    forgetAgainAt.Add(-time.Hour),
		},
	}, forgetAgainAt.Add(time.Minute)); err == nil {
		t.Fatal("expected tombstone to block re-learning from older chat")
	}

	purged, err := store.SweepExpiredDeletedFacts(ctx, forgetAgainAt.Add(31*24*time.Hour))
	if err != nil {
		t.Fatalf("SweepExpiredDeletedFacts: %v", err)
	}
	if purged != 1 {
		t.Fatalf("purged = %d, want 1", purged)
	}
	if _, found, err := store.GetFact(ctx, changed.ID); err != nil || found {
		t.Fatalf("hard-deleted fact still found: %v %v", found, err)
	}

	var ftsRows int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_fact_fts WHERE profile_fact_fts MATCH '"bandung"'`).Scan(&ftsRows); err != nil {
		t.Fatalf("check fts after sweep: %v", err)
	}
	if ftsRows != 0 {
		t.Fatalf("plaintext still in profile_fact_fts after 30d sweep: %d", ftsRows)
	}

	var tombstoneCount int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_forget_tombstone WHERE owner_id = ?`, principal.OwnerID).Scan(&tombstoneCount); err != nil {
		t.Fatalf("check tombstone count: %v", err)
	}
	if tombstoneCount == 0 {
		t.Fatal("digest-only tombstone missing after 30d sweep")
	}

	newCand, err := svc.ProposeTemporalFact(ctx, &TemporalProposal{
		OwnerID:  principal.OwnerID,
		AgentID:  DefaultAgentID,
		Category: "identity",
		Key:      "city",
		Value:    changed.Value,
		Evidence: &Evidence{
			SourceEventID: "ev-fresh",
			SourceDigest:  ValueDigest("fresh restatement"),
			Provider:      "test",
			Model:         "m1",
			PromptVersion: CurrentPromptVersion,
			PromptDigest:  ValueDigest("p"),
			ObservedAt:    forgetAgainAt.Add(32 * 24 * time.Hour),
		},
	}, forgetAgainAt.Add(32*24*time.Hour))
	if err != nil {
		t.Fatalf("restatement after source_cutoff_at failed: %v", err)
	}
	if newCand.Status != StatusCandidate {
		t.Fatalf("new candidate status = %q, want candidate", newCand.Status)
	}
}

func TestOwnerAboutAndRememberedPaginationAndExpiry(t *testing.T) {
	ctx := t.Context()
	store, svc := openMemoryPageProfileDB(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	if _, err := store.SetOwnerAbout(ctx, principal.OwnerID, strings.Repeat("x", MaxOwnerAboutRunes+1), now); err == nil {
		t.Fatal("expected error for owner_about > 2000 runes")
	}
	about, err := store.SetOwnerAbout(ctx, principal.OwnerID, "Software engineer in Jakarta.", now)
	if err != nil || about.Body != "Software engineer in Jakarta." {
		t.Fatalf("SetOwnerAbout = %+v, %v", about, err)
	}

	f1, err := svc.SetTemporalFact(ctx, &SetFactInput{
		OwnerID: principal.OwnerID, Category: "identity", Key: "city", Value: "Jakarta", Sentence: "You live in Jakarta.", Origin: OriginOwner,
	}, now)
	if err != nil {
		t.Fatalf("SetTemporalFact f1: %v", err)
	}
	f2, err := svc.SetTemporalFact(ctx, &SetFactInput{
		OwnerID: principal.OwnerID, Category: "preference", Key: "drink", Value: "Coffee", Sentence: "You drink coffee.", Origin: OriginOwner,
	}, now.Add(time.Second))
	if err != nil {
		t.Fatalf("SetTemporalFact f2: %v", err)
	}
	if err := store.TouchFactsLastUsed(ctx, []string{f1.ID}, now.Add(time.Hour)); err != nil {
		t.Fatalf("TouchFactsLastUsed: %v", err)
	}

	page1, err := store.ListRememberedPage(ctx, principal.OwnerID, "", "", 1, now.Add(2*time.Hour))
	if err != nil || len(page1.Facts) != 1 || page1.Facts[0].ID != f1.ID || !page1.HasMore {
		t.Fatalf("page1 = %+v, %v (want f1 first by last_used_at DESC)", page1, err)
	}
	page2, err := store.ListRememberedPage(ctx, principal.OwnerID, "", page1.NextCursor, 1, now.Add(2*time.Hour))
	if err != nil || len(page2.Facts) != 1 || page2.Facts[0].ID != f2.ID || page2.HasMore {
		t.Fatalf("page2 = %+v, %v", page2, err)
	}
	if _, err := store.ListRememberedPage(ctx, principal.OwnerID, "", "not-valid-base64!", 1, now); err == nil {
		t.Fatal("expected invalid cursor error")
	}

	oldTime := now.Add(-61 * 24 * time.Hour)
	seedProfileTestEvents(t, store, "main/app/old000000000000000000000001", []string{"ev-61d"}, oldTime)
	if _, err := svc.ProposeTemporalFact(ctx, &TemporalProposal{
		OwnerID: principal.OwnerID, Category: "preference", Key: "color", Value: "Blue",
		Evidence: &Evidence{
			SourceEventID: "ev-61d", SourceDigest: ValueDigest("blue"), Provider: "test", Model: "m",
			PromptVersion: CurrentPromptVersion, PromptDigest: ValueDigest("p"), ObservedAt: oldTime,
		},
	}, oldTime); err != nil {
		t.Fatalf("ProposeTemporalFact old: %v", err)
	}
	activeCands, err := store.ListActiveCandidates(ctx, principal.OwnerID, 20, now)
	if err != nil {
		t.Fatalf("ListActiveCandidates: %v", err)
	}
	if len(activeCands) != 0 {
		t.Fatalf("stale 61d candidate was not expired: %+v", activeCands)
	}
}

func TestDisplaySentencePreservesTranslatedSentenceAndPromoteUpdatesSentence(t *testing.T) {
	ctx := t.Context()
	store, svc := openMemoryPageProfileDB(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	seedProfileTestEvents(t, store, "main/app/id000000000000000000000001", []string{"ev-id-1"}, now)

	cand, err := svc.ProposeTemporalFact(ctx, &TemporalProposal{
		OwnerID:      principal.OwnerID,
		AgentID:      DefaultAgentID,
		Category:     "preference",
		Key:          "drink",
		Value:        "black coffee",
		Sentence:     "Kamu suka kopi hitam.",
		SentenceLang: "id",
		Evidence: &Evidence{
			SourceEventID: "ev-id-1",
			SourceDigest:  ValueDigest("kopi hitam"),
			Provider:      "test",
			Model:         "m1",
			PromptVersion: CurrentPromptVersion,
			PromptDigest:  ValueDigest("p"),
			ObservedAt:    now,
		},
	}, now)
	if err != nil {
		t.Fatalf("ProposeTemporalFact(id): %v", err)
	}
	if got := DisplaySentence(&cand); got != "Kamu suka kopi hitam." {
		t.Fatalf("DisplaySentence(translated) = %q, want %q", got, "Kamu suka kopi hitam.")
	}

	promoted, err := svc.SetTemporalFact(ctx, &SetFactInput{
		OwnerID:      principal.OwnerID,
		AgentID:      DefaultAgentID,
		Category:     "preference",
		Key:          "drink",
		Value:        "black coffee",
		Sentence:     "Kamu selalu minum kopi hitam di pagi hari.",
		SentenceLang: "id",
		Origin:       OriginOwner,
	}, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("SetTemporalFact promote: %v", err)
	}
	if promoted.Sentence != "Kamu selalu minum kopi hitam di pagi hari." || promoted.SentenceLang != "id" {
		t.Fatalf("promoted sentence = (%q, %q), want updated Indonesian sentence", promoted.Sentence, promoted.SentenceLang)
	}
}
