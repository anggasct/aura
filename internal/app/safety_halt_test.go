package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/httpchat"
	gatewaywebhook "github.com/anggasct/aura/internal/channels/webhook"
	"github.com/anggasct/aura/internal/modules/smarthome"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	platformwebhook "github.com/anggasct/aura/internal/platform/webhook"
)

func openAppHaltTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlite.Open(t.Context(), ":memory:", sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, Migrations()); err != nil {
		_ = db.Close()
		t.Fatalf("sqlite.Migrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type noopSmartHomeBridge struct {
	calls int
}

func (b *noopSmartHomeBridge) Probe(_ context.Context) (smarthome.BridgeInfo, error) {
	return smarthome.BridgeInfo{Version: "test"}, nil
}

func (b *noopSmartHomeBridge) ListEntities(_ context.Context) ([]smarthome.EntitySnapshot, error) {
	return []smarthome.EntitySnapshot{{
		EntityID:     "light.kitchen",
		Domain:       "light",
		FriendlyName: "Kitchen Light",
		State:        "off",
	}}, nil
}

func (b *noopSmartHomeBridge) GetEntityState(_ context.Context, _ string) (smarthome.EntitySnapshot, error) {
	return smarthome.EntitySnapshot{
		EntityID:     "light.kitchen",
		Domain:       "light",
		FriendlyName: "Kitchen Light",
		State:        "off",
	}, nil
}

func (b *noopSmartHomeBridge) CallService(_ context.Context, _ *smarthome.ServiceCall) ([]smarthome.EntitySnapshot, error) {
	b.calls++
	return nil, nil
}

func (b *noopSmartHomeBridge) Subscribe(ctx context.Context, _ func(context.Context, *smarthome.StateChangeEvent), _ func(bool, string)) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestOwnerHaltWorksWithoutConstitutionBlocksSmarthomeAndClosesOpenItems(t *testing.T) {
	ctx := t.Context()
	db := openAppHaltTestDB(t)
	now := time.Date(2026, 12, 26, 13, 0, 0, 0, time.UTC)

	haltStore := halt.NewStore(db, func() time.Time { return now })
	haltGate := halt.NewCompositeGate(haltStore, nil)
	lateHaltGate := &lateConstitutionHaltGate{ownerHalt: haltGate, required: false}
	latePreGate := &lateConstitutionPreGate{ownerHalt: haltGate, required: false}

	cards := durablesqlite.NewApprovalCardStore(db)
	clarifications := durablesqlite.NewClarificationStore(db)
	if err := turnstore.NewSessionService(db).Create(ctx, &turn.Session{
		ID:        "sess-halt-1",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	nowStr := now.UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(ctx, `INSERT INTO durable_run (key, handler, payload, state, created_at, updated_at) VALUES (?, 'turn', ?, 'running', ?, ?)`, "run-halt-1", []byte(`{}`), nowStr, nowStr); err != nil {
		t.Fatalf("insert durable_run: %v", err)
	}

	if err := cards.CreateCard(ctx, &durable.ApprovalCard{
		TokenID:           "tok-halt-1",
		ApprovalID:        "apr-halt-1",
		Kind:              durable.ApprovalKindTurn,
		RiskClass:         "change",
		RunKey:            "run-halt-1",
		SignalName:        "approval:apr-halt-1",
		SessionID:         "sess-halt-1",
		TurnID:            "turn-halt-1",
		ToolName:          "exec",
		ToolVersion:       "1",
		ArgumentsDigest:   strings.Repeat("a", 64),
		PreviewDigest:     strings.Repeat("b", 64),
		Requester:         principal.OwnerID,
		RequesterClass:    string(principal.ClassOwner),
		PersonaID:         "main",
		Channel:           "app",
		AccountName:       "app",
		State:             durable.ApprovalCardStatePending,
		CreatedAt:         now,
		ExpiresAt:         now.Add(time.Hour),
		DeliveryChannel:   "app",
		DeliveryMessageID: "msg-1",
	}); err != nil {
		t.Fatalf("CreateCard: %v", err)
	}
	if err := clarifications.Create(ctx, &durable.PendingClarification{
		TokenID:           "ctok-halt-1",
		ClarificationID:   "clr-halt-1",
		RunKey:            "run-halt-1",
		SignalName:        "clarification:clr-halt-1",
		SessionID:         "sess-halt-1",
		TurnID:            "turn-halt-1",
		PersonaID:         "main",
		Channel:           "app",
		AccountName:       "app",
		OwnerActor:        principal.OwnerID,
		QuestionsJSON:     `[{"id":"q1","text":"Which room?"}]`,
		DraftAnswersJSON:  `{}`,
		State:             durable.ClarificationStatePending,
		CreatedAt:         now,
		ExpiresAt:         now.Add(time.Hour),
		DeliveryChannel:   "app",
		DeliveryMessageID: "cmsg-1",
	}); err != nil {
		t.Fatalf("Create clarification: %v", err)
	}

	canceller := &appHaltCanceller{
		db:                 db,
		approvalCards:      func() durable.ApprovalCardStore { return cards },
		clarificationStore: func() durable.ClarificationStore { return clarifications },
		now:                func() time.Time { return now },
	}
	haltSvc, err := halt.NewService(&halt.ServiceOptions{
		Store:     haltStore,
		Gate:      haltGate,
		Canceller: canceller,
	})
	if err != nil {
		t.Fatalf("halt.NewService: %v", err)
	}

	bridge := &noopSmartHomeBridge{}
	shCfg := smarthome.Default()
	shCfg.Enabled = true
	shMod, err := smarthome.New(&smarthome.ModuleDeps{
		DB:       db,
		Config:   shCfg,
		Bridge:   bridge,
		HaltGate: lateHaltGate,
	})
	if err != nil {
		t.Fatalf("smarthome.New: %v", err)
	}

	res, err := haltSvc.Stop(ctx, principal.OwnerID, "web", "owner_stop")
	if err != nil {
		t.Fatalf("haltSvc.Stop: %v", err)
	}
	if len(res.Ended) < 2 {
		t.Fatalf("expected approvals & clarifications to be closed by Stop, got ended=%+v", res.Ended)
	}

	if openCards, err := cards.ListOpenCards(ctx, "", 10); err != nil || len(openCards) != 0 {
		t.Fatalf("open approval cards after Stop = %d (err=%v), want 0", len(openCards), err)
	}
	if openClars, err := clarifications.ListOpen(ctx, "", 10); err != nil || len(openClars) != 0 {
		t.Fatalf("open clarifications after Stop = %d (err=%v), want 0", len(openClars), err)
	}

	dec, err := latePreGate.EvaluatePreGate(ctx, &toolbroker.ToolRequest{ToolName: "exec"}, &tools.Definition{Name: "exec"})
	if err != nil {
		t.Fatalf("EvaluatePreGate: %v", err)
	}
	if dec.Outcome != toolbroker.PreGateDeny || dec.ReasonCode != string(halt.ErrorCodeAuraStopped) {
		t.Fatalf("lateConstitutionPreGate when owner halted without constitution = %+v, want deny/%s", dec, halt.ErrorCodeAuraStopped)
	}

	if _, actErr := shMod.Service().Actuate(ctx, "idem-halt-1", principal.OwnerID, &smarthome.ServiceCall{
		Domain:   "light",
		Service:  "turn_on",
		EntityID: "light.kitchen",
	}); actErr == nil {
		t.Fatal("smarthome Actuate succeeded while owner_halt is active; expected block using principal.OwnerID")
	}
	if bridge.calls != 0 {
		t.Fatalf("smarthome bridge calls while halted = %d, want 0", bridge.calls)
	}

	if halted, err := lateHaltGate.IsHalted(ctx, principal.OwnerID); err != nil || !halted {
		t.Fatalf("lateConstitutionHaltGate.IsHalted = (%v, %v), want (true, nil)", halted, err)
	}

	issued, err := httpchat.NewKey()
	if err != nil {
		t.Fatalf("httpchat.NewKey: %v", err)
	}
	chatHandler := &noopChatHandler{}
	httpHandler, err := httpchat.NewHandler(&httpchat.Options{
		Keys: staticHTTPKeyStore{key: httpchat.Key{
			ID:        issued.ID,
			Digest:    issued.Digest,
			PersonaID: "main",
			Class:     principal.ClassOwner,
			CreatedAt: now,
		}},
		Chat:                chatHandler,
		HaltGate:            lateHaltGate,
		MaxBodyBytes:        4096,
		RequestsPerMinute:   60,
		MaxConcurrentPerKey: 4,
		Logger:              slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("httpchat.NewHandler: %v", err)
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+issued.Plaintext)
	rec := httptest.NewRecorder()
	httpHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusLocked {
		t.Fatalf("POST /v1/chat/completions while halted status = %d, want 423 (body=%s)", rec.Code, rec.Body.String())
	}
	var errResp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil || errResp.Error.Code != string(halt.ErrorCodeAuraStopped) {
		t.Fatalf("httpchat 423 body = %s, want code %q", rec.Body.String(), halt.ErrorCodeAuraStopped)
	}
	if chatHandler.calls != 0 {
		t.Fatalf("httpchat handler called %d times while halted, want 0", chatHandler.calls)
	}

	ring, err := gatewaywebhook.NewKeyRing([]gatewaywebhook.KeyEntry{{ID: "k1", SecretEnv: "WH_SECRET"}}, func(string) (string, error) {
		return "super-secret", nil
	})
	if err != nil {
		t.Fatalf("NewKeyRing: %v", err)
	}
	limiter, err := gatewaywebhook.NewRateLimiter(60, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewRateLimiter: %v", err)
	}
	whHandler, err := gatewaywebhook.NewHandler(gatewaywebhook.Settings{
		MaxBodySize:        1024,
		TimestampTolerance: time.Minute,
		HaltGate:           lateHaltGate,
	}, ring, limiter, func() time.Time { return now }, slog.New(slog.DiscardHandler), noopWebhookDispatcher{})
	if err != nil {
		t.Fatalf("webhook.NewHandler: %v", err)
	}
	whReq := httptest.NewRequestWithContext(ctx, http.MethodPost, "/webhook/event", http.NoBody)
	whRec := httptest.NewRecorder()
	whHandler.ServeHTTP(whRec, whReq)
	if whRec.Code != http.StatusLocked {
		t.Fatalf("POST /webhook/event while halted status = %d, want 423 (body=%s)", whRec.Code, whRec.Body.String())
	}

	if _, err := haltSvc.Resume(ctx, principal.OwnerID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if halted, err := lateHaltGate.IsHalted(ctx, principal.OwnerID); err != nil || halted {
		t.Fatalf("lateConstitutionHaltGate after resume = (%v, %v), want (false, nil)", halted, err)
	}
}

type staticHTTPKeyStore struct {
	key httpchat.Key
}

func (s staticHTTPKeyStore) GetByID(_ context.Context, id string) (httpchat.Key, bool, error) {
	if id == s.key.ID {
		return s.key, true, nil
	}
	return httpchat.Key{}, false, nil
}

type noopChatHandler struct {
	calls int
}

func (c *noopChatHandler) ServeChat(_ http.ResponseWriter, _ *http.Request, _ *httpchat.Call) {
	c.calls++
}

type noopWebhookDispatcher struct{}

func (noopWebhookDispatcher) Dispatch(_ context.Context, _ *platformwebhook.AcceptedEvent) (platformwebhook.ExecutionRef, error) {
	return platformwebhook.ExecutionRef{}, fault.New(halt.ErrorCodeAuraStopped, "should not be called while halted")
}
