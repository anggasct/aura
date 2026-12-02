package httpchat

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type approvalKeyStore struct {
	keys map[string]Key
}

func (s *approvalKeyStore) GetByID(_ context.Context, id string) (Key, bool, error) {
	key, ok := s.keys[id]
	return key, ok, nil
}

type httpApprovalCloserFunc func(ctx context.Context, card *durable.ApprovalCard) error

func (f httpApprovalCloserFunc) CloseCard(ctx context.Context, card *durable.ApprovalCard) error {
	return f(ctx, card)
}

type blockingChatHandler struct {
	entered chan struct{}
	release chan struct{}
}

func (b *blockingChatHandler) ServeChat(w http.ResponseWriter, r *http.Request, _ *Call) {
	close(b.entered)
	select {
	case <-b.release:
	case <-r.Context().Done():
	}
	w.WriteHeader(http.StatusOK)
}

type approvalTestRig struct {
	handler    *Handler
	store      *durablesqlite.ApprovalCardStore
	rt         *durablesqlite.Runtime
	clock      *durabletest.ManualClock
	ownerKey   string
	trustedKey string
	publicKey  string
	closeCount *atomic.Int32
}

func newHTTPApprovalRig(t *testing.T, chat ChatHandler, maxConcurrent int) *approvalTestRig {
	t.Helper()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(now)
	dbPath := filepath.Join(t.TempDir(), "http-approvals.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema())
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	rt, err := durablesqlite.New(&durablesqlite.Options{
		DB:           db,
		Logger:       slog.New(slog.DiscardHandler),
		Clock:        clock,
		PollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("durablesqlite.New: %v", err)
	}
	rt.DeclareHandlers("turn")

	store := durablesqlite.NewApprovalCardStore(db)
	var closeCount atomic.Int32
	resolver := durablesqlite.NewApprovalResolver(db, rt, clock, nil, nil, httpApprovalCloserFunc(func(_ context.Context, _ *durable.ApprovalCard) error {
		closeCount.Add(1)
		return nil
	}))
	approvals, err := NewDurableApprovals(&DurableApprovalsOptions{
		Store:        store,
		Resolver:     resolver,
		MaxBodyBytes: 1 << 20,
		Logger:       slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewDurableApprovals: %v", err)
	}

	keys := &approvalKeyStore{keys: map[string]Key{}}
	ownerPlain := addRigKey(t, keys, "main", principal.ClassOwner)
	trustedPlain := addRigKey(t, keys, "main", principal.ClassTrusted)
	publicPlain := addRigKey(t, keys, "main", principal.ClassPublic)

	h, err := NewHandler(&Options{
		Keys:                keys,
		Chat:                chat,
		DurableApprovals:    approvals,
		MaxBodyBytes:        1 << 20,
		RequestsPerMinute:   600,
		MaxConcurrentPerKey: maxConcurrent,
		Logger:              slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	return &approvalTestRig{
		handler:    h,
		store:      store,
		rt:         rt,
		clock:      clock,
		ownerKey:   ownerPlain,
		trustedKey: trustedPlain,
		publicKey:  publicPlain,
		closeCount: &closeCount,
	}
}

func addRigKey(t *testing.T, keys *approvalKeyStore, persona string, class principal.Class) string {
	t.Helper()
	issued, err := NewKey()
	if err != nil {
		t.Fatalf("NewKey: %v", err)
	}
	keys.keys[issued.ID] = Key{
		ID:        issued.ID,
		Digest:    issued.Digest,
		PersonaID: persona,
		Class:     class,
		CreatedAt: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC),
	}
	return issued.Plaintext
}

func seedHTTPCard(t *testing.T, rig *approvalTestRig, runKey, sessionID, channel, deliveryMsgID string, fullArgs *string) *durable.ApprovalCard {
	t.Helper()
	if _, err := rig.rt.Start(t.Context(), durable.StartRequest{Handler: "turn", Key: runKey, Payload: []byte(`{}`)}); err != nil {
		t.Fatalf("rt.Start(%s): %v", runKey, err)
	}
	tokenID, err := approval.NewDurableTokenID()
	if err != nil {
		t.Fatalf("NewDurableTokenID: %v", err)
	}
	card := &durable.ApprovalCard{
		TokenID:           tokenID,
		ApprovalID:        durable.FormatApprovalAddr(runKey, "appr-call-1-0"),
		RunKey:            runKey,
		SignalName:        "appr-call-1-0",
		SessionID:         sessionID,
		TurnID:            runKey,
		ToolName:          "exec",
		ToolVersion:       "v1",
		ArgumentsDigest:   strings.Repeat("a", 64),
		Requester:         principal.OwnerID,
		RequesterClass:    string(principal.ClassOwner),
		PersonaID:         "main",
		Channel:           channel,
		AccountName:       "main",
		OwnerActor:        principal.OwnerID,
		DeliveryChannel:   "chan-1",
		DeliveryMessageID: deliveryMsgID,
		DeliveryClosed:    deliveryMsgID == "",
		CardText:          `{"command":"ls"}`,
		FullArgumentsText: fullArgs,
		ReasonCode:        "require_approval",
		State:             durable.ApprovalCardStatePending,
		CreatedAt:         rig.clock.Now(),
		ExpiresAt:         rig.clock.Now().Add(30 * time.Minute),
	}
	if err := rig.store.CreateCard(t.Context(), card); err != nil {
		t.Fatalf("CreateCard: %v", err)
	}
	return card
}

func doApprovalReq(ctx context.Context, h http.Handler, method, path, key, body string) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body != "" {
		reader = bytes.NewReader([]byte(body))
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequestWithContext(ctx, method, path, reader)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHTTPApprovalsOwnerLifecycleAndSecurity(t *testing.T) {
	rig := newHTTPApprovalRig(t, nil, 4)
	full := `{"command":"echo very-long-full-args"}`
	card := seedHTTPCard(t, rig, "turn-h1", "sess-h1", durable.ApprovalChannelDiscord, "msg-123", &full)

	for _, nonOwner := range []string{rig.trustedKey, rig.publicKey} {
		for _, tc := range []struct{ method, path, body string }{
			{http.MethodGet, "/v1/approvals", ""},
			{http.MethodGet, "/v1/approvals/" + card.TokenID, ""},
			{http.MethodGet, "/v1/approvals/not-a-valid-token", ""},
			{http.MethodPost, "/v1/approvals/" + card.TokenID + "/resolve", `{"decision":"approve","arguments_digest":"` + card.ArgumentsDigest + `"}`},
		} {
			rec := doApprovalReq(t.Context(), rig.handler, tc.method, tc.path, nonOwner, tc.body)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("non-owner %s %s = %d (%s), want 403", tc.method, tc.path, rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), `"policy_denied"`) {
				t.Fatalf("non-owner body = %s, want policy_denied", rec.Body.String())
			}
		}
	}

	listRec := doApprovalReq(t.Context(), rig.handler, http.MethodGet, "/v1/approvals?session_id=sess-h1&limit=10", rig.ownerKey, "")
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/approvals = %d (%s), want 200", listRec.Code, listRec.Body.String())
	}
	if strings.Contains(listRec.Body.String(), "very-long-full-args") {
		t.Fatalf("list response leaked full_arguments: %s", listRec.Body.String())
	}
	var listResp approvalListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if listResp.Object != "list" || len(listResp.Data) != 1 || listResp.Data[0].TokenID != card.TokenID || !listResp.Data[0].FullViewRequired {
		t.Fatalf("listResp = %+v", listResp)
	}

	badTok := doApprovalReq(t.Context(), rig.handler, http.MethodGet, "/v1/approvals/bad-token", rig.ownerKey, "")
	if badTok.Code != http.StatusBadRequest {
		t.Fatalf("GET bad token = %d, want 400", badTok.Code)
	}

	missingTok, _ := approval.NewDurableTokenID()
	notFound := doApprovalReq(t.Context(), rig.handler, http.MethodGet, "/v1/approvals/"+missingTok, rig.ownerKey, "")
	if notFound.Code != http.StatusNotFound || !strings.Contains(notFound.Body.String(), `"approval_not_found"`) {
		t.Fatalf("GET missing = %d (%s), want 404 approval_not_found", notFound.Code, notFound.Body.String())
	}

	showRec := doApprovalReq(t.Context(), rig.handler, http.MethodGet, "/v1/approvals/"+card.TokenID, rig.ownerKey, "")
	if showRec.Code != http.StatusOK {
		t.Fatalf("GET show = %d (%s), want 200", showRec.Code, showRec.Body.String())
	}
	var showResp approvalDetailResponse
	if err := json.Unmarshal(showRec.Body.Bytes(), &showResp); err != nil {
		t.Fatalf("decode show: %v", err)
	}
	if showResp.FullArguments == nil || *showResp.FullArguments != full {
		t.Fatalf("showResp.FullArguments = %v, want %q", showResp.FullArguments, full)
	}

	unknownField := doApprovalReq(t.Context(), rig.handler, http.MethodPost, "/v1/approvals/"+card.TokenID+"/resolve", rig.ownerKey, `{"decision":"approve","arguments_digest":"`+card.ArgumentsDigest+`","extra":true}`)
	if unknownField.Code != http.StatusBadRequest {
		t.Fatalf("resolve unknown field = %d, want 400", unknownField.Code)
	}

	mismatch := doApprovalReq(t.Context(), rig.handler, http.MethodPost, "/v1/approvals/"+card.TokenID+"/resolve", rig.ownerKey, `{"decision":"approve","arguments_digest":"`+strings.Repeat("f", 64)+`"}`)
	if mismatch.Code != http.StatusConflict || !strings.Contains(mismatch.Body.String(), `"approval_digest_mismatch"`) {
		t.Fatalf("resolve mismatch = %d (%s), want 409 approval_digest_mismatch", mismatch.Code, mismatch.Body.String())
	}

	disallowed := doApprovalReq(t.Context(), rig.handler, http.MethodPost, "/v1/approvals/"+card.TokenID+"/resolve", rig.ownerKey, `{"decision":"allow_standing","arguments_digest":"`+card.ArgumentsDigest+`"}`)
	if disallowed.Code != http.StatusForbidden {
		t.Fatalf("resolve disallowed standing = %d (%s), want 403", disallowed.Code, disallowed.Body.String())
	}

	resolved := doApprovalReq(t.Context(), rig.handler, http.MethodPost, "/v1/approvals/"+card.TokenID+"/resolve", rig.ownerKey, `{"decision":"approve","arguments_digest":"`+card.ArgumentsDigest+`"}`)
	if resolved.Code != http.StatusOK {
		t.Fatalf("resolve approve = %d (%s), want 200", resolved.Code, resolved.Body.String())
	}
	if rig.closeCount.Load() != 1 {
		t.Fatalf("cross-channel CloseCard calls = %d, want 1", rig.closeCount.Load())
	}

	double := doApprovalReq(t.Context(), rig.handler, http.MethodPost, "/v1/approvals/"+card.TokenID+"/resolve", rig.ownerKey, `{"decision":"approve","arguments_digest":"`+card.ArgumentsDigest+`"}`)
	if double.Code != http.StatusConflict || !strings.Contains(double.Body.String(), `"approval_consumed"`) {
		t.Fatalf("double resolve = %d (%s), want 409 approval_consumed", double.Code, double.Body.String())
	}
}

func TestHTTPApprovalsExemptFromMaxConcurrentPerKeySlots(t *testing.T) {
	chat := &blockingChatHandler{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	rig := newHTTPApprovalRig(t, chat, 1)
	card := seedHTTPCard(t, rig, "turn-slot", "sess-slot", durable.ApprovalChannelHTTP, "", nil)

	chatDone := make(chan int, 1)
	go func() {
		rec := doApprovalReq(t.Context(), rig.handler, http.MethodPost, "/v1/chat/completions", rig.ownerKey, `{"model":"main","messages":[{"role":"user","content":"hi"}]}`)
		chatDone <- rec.Code
	}()
	<-chat.entered

	secondChat := doApprovalReq(t.Context(), rig.handler, http.MethodPost, "/v1/chat/completions", rig.ownerKey, `{"model":"main","messages":[{"role":"user","content":"blocked"}]}`)
	if secondChat.Code != http.StatusServiceUnavailable {
		t.Fatalf("concurrent second chat = %d, want 503", secondChat.Code)
	}

	listRec := doApprovalReq(t.Context(), rig.handler, http.MethodGet, "/v1/approvals", rig.ownerKey, "")
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/approvals while chat slot full = %d, want 200", listRec.Code)
	}
	showRec := doApprovalReq(t.Context(), rig.handler, http.MethodGet, "/v1/approvals/"+card.TokenID, rig.ownerKey, "")
	if showRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/approvals/{id} while chat slot full = %d, want 200", showRec.Code)
	}
	resRec := doApprovalReq(t.Context(), rig.handler, http.MethodPost, "/v1/approvals/"+card.TokenID+"/resolve", rig.ownerKey, `{"decision":"approve","arguments_digest":"`+card.ArgumentsDigest+`"}`)
	if resRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/approvals/{id}/resolve while chat slot full = %d (%s), want 200", resRec.Code, resRec.Body.String())
	}
	stored, found, err := rig.store.GetCardByToken(t.Context(), card.TokenID)
	if err != nil || !found {
		t.Fatalf("GetCardByToken after HTTP resolve: found=%v err=%v", found, err)
	}
	wantScrubbed := durable.ScrubbedApprovalCardText(card.ToolName, card.ToolVersion, durable.ApprovalCardStateResolved, durable.ApprovalDecisionApproved, card.ArgumentsDigest, card.PreviewDigest)
	if !stored.DeliveryClosed || stored.CardText != wantScrubbed || stored.CardEntitiesJSON != "" || strings.Contains(stored.CardText, `"command":"ls"`) {
		t.Fatalf("HTTP resolved card not scrubbed: closed=%v text=%q entities=%q want=%q", stored.DeliveryClosed, stored.CardText, stored.CardEntitiesJSON, wantScrubbed)
	}

	close(chat.release)
	if code := <-chatDone; code != http.StatusOK {
		t.Fatalf("first chat status = %d, want 200", code)
	}
}
