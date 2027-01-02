package telegram

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/access"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/configkit"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	"github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	testToken    = "123456:tok-secret-probe-9f8e7d"
	testTokenEnv = "AURA_TEST_TELEGRAM_TOKEN"
	ownerUserID  = 424242
	strangerID   = 999001
	testPersona  = "main"
	testBotID    = 8100200
	testBotName  = "aura_test_bot"
)

type botCall struct {
	method string
	body   map[string]any
	at     time.Time
}

type scriptedReply struct {
	method string
	reply  func(w http.ResponseWriter) bool
}

type fakeBotAPI struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	batches [][]update
	calls   []botCall
	replies []scriptedReply
	nextID  int64
	polled  chan int64
	hold    bool
	meDown  bool
	meName  string
	files   map[string]*fakeFile
	fetches []string
	hook    webhookReply
}

// nextBatch keeps a batch until a poll asks for a later offset, as Telegram
// does. A poll whose client has already gone can therefore not take updates
// away from the next one, and a failed batch comes back by itself.
func (f *fakeBotAPI) nextBatch(offset int64) []update {
	for len(f.batches) > 0 {
		var open []update
		for i := range f.batches[0] {
			if f.batches[0][i].UpdateID >= offset {
				open = append(open, f.batches[0][i])
			}
		}
		if len(open) > 0 {
			return open
		}
		f.batches = f.batches[1:]
	}
	return nil
}

func newFakeBotAPI(t *testing.T) *fakeBotAPI {
	t.Helper()
	api := &fakeBotAPI{t: t, nextID: 700, polled: make(chan int64, 4096), meName: testBotName, files: map[string]*fakeFile{}}
	api.srv = httptest.NewServer(http.HandlerFunc(api.serve))
	t.Cleanup(api.srv.Close)
	return api
}

func (f *fakeBotAPI) serve(w http.ResponseWriter, r *http.Request) {
	if path, ok := strings.CutPrefix(r.URL.Path, "/file/bot"+testToken+"/"); ok {
		f.serveFile(w, path)
		return
	}
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+testToken+"/")
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":404,"description":"Not Found"}`)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.calls = append(f.calls, botCall{method: method, body: body, at: time.Now()})
	var reply func(w http.ResponseWriter) bool
	for i, scripted := range f.replies {
		if scripted.method == "" || scripted.method == method {
			reply = scripted.reply
			f.replies = append(f.replies[:i:i], f.replies[i+1:]...)
			break
		}
	}
	f.mu.Unlock()
	if reply != nil && reply(w) {
		return
	}
	switch method {
	case "getUpdates":
		offset, _ := body["offset"].(float64)
		select {
		case f.polled <- int64(offset):
		case <-r.Context().Done():
			return
		}
		f.mu.Lock()
		batch := f.nextBatch(int64(offset))
		hold := f.hold && batch == nil
		f.mu.Unlock()
		if hold {
			<-r.Context().Done()
			return
		}
		if batch == nil {
			select {
			case <-time.After(20 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
			batch = []update{}
		}
		writeOK(w, batch)
	case "getFile":
		f.serveGetFile(w, body)
	case "getMe":
		f.mu.Lock()
		down, name := f.meDown, f.meName
		f.mu.Unlock()
		if down {
			writeFailure(w, http.StatusInternalServerError, "unavailable", 0)
			return
		}
		writeOK(w, map[string]any{"id": testBotID, "is_bot": true, "username": name})
	case "sendMessage":
		if rejection := htmlRejection(body); rejection != "" {
			writeFailure(w, http.StatusBadRequest, rejection, 0)
			return
		}
		f.mu.Lock()
		f.nextID++
		id := f.nextID
		f.mu.Unlock()
		writeOK(w, map[string]any{"message_id": id})
	case "editMessageText":
		id, _ := body["message_id"].(float64)
		writeOK(w, map[string]any{"message_id": int64(id)})
	case "sendChatAction", "answerCallbackQuery", "editMessageReplyMarkup", "setMyCommands", "deleteMessage":
		writeOK(w, true)
	case "setWebhook", "getWebhookInfo":
		f.serveWebhookCall(w, method)
	default:
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"unknown method"}`)
	}
}

func writeOK(w http.ResponseWriter, result any) {
	raw, err := json.Marshal(map[string]any{"ok": true, "result": result})
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}

type failurePayload struct {
	OK          bool   `json:"ok"`
	ErrorCode   int    `json:"error_code"`
	Description string `json:"description"`
	Parameters  *struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters,omitempty"`
}

func apiFailure(status, retryAfter int) func(w http.ResponseWriter) bool {
	return describedFailure(status, "failure", retryAfter)
}

func describedFailure(status int, description string, retryAfter int) func(w http.ResponseWriter) bool {
	return func(w http.ResponseWriter) bool {
		writeFailure(w, status, description, retryAfter)
		return true
	}
}

func writeFailure(w http.ResponseWriter, status int, description string, retryAfter int) {
	payload := failurePayload{ErrorCode: status, Description: description}
	if retryAfter > 0 {
		payload.Parameters = &struct {
			RetryAfter int `json:"retry_after"`
		}{RetryAfter: retryAfter}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

const entityParseFailure = "Bad Request: can't parse entities: unsupported start tag"

func htmlRejection(body map[string]any) string {
	text, _ := body["text"].(string)
	mode, _ := body["parse_mode"].(string)
	if mode == "" {
		if utf16Len(text) > messageLimit {
			return "Bad Request: message is too long"
		}
		return ""
	}
	if mode != parseModeHTML {
		return "Bad Request: unsupported parse_mode"
	}
	visible, err := visibleHTMLText(text)
	if err != nil {
		return entityParseFailure
	}
	if utf16Len(visible) > messageLimit {
		return "Bad Request: message is too long"
	}
	return ""
}

func xmlSafeRune(r rune) rune {
	if r == '\t' || r == '\n' || r == '\r' || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || r >= 0x10000 {
		return r
	}
	return ' '
}

var telegramTags = map[string]bool{"b": true, "i": true, "s": true, "code": true, "pre": true, "a": true}

func visibleHTMLText(markup string) (string, error) {
	decoder := xml.NewDecoder(strings.NewReader("<root>" + strings.Map(xmlSafeRune, markup) + "</root>"))
	decoder.Strict = true
	var visible strings.Builder
	var open []string
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		switch element := token.(type) {
		case xml.StartElement:
			name := element.Name.Local
			if name == "root" {
				continue
			}
			if !telegramTags[name] {
				return "", errors.New("unsupported tag " + name)
			}
			for _, attr := range element.Attr {
				switch {
				case name == "a" && attr.Name.Local == "href":
				case name == "code" && attr.Name.Local == "class" && strings.HasPrefix(attr.Value, "language-") && len(open) > 0 && open[len(open)-1] == "pre":
				default:
					return "", errors.New("unsupported attribute " + attr.Name.Local)
				}
			}
			open = append(open, name)
		case xml.EndElement:
			if element.Name.Local != "root" {
				open = open[:len(open)-1]
			}
		case xml.CharData:
			visible.Write(element)
		}
	}
	return visible.String(), nil
}

func (f *fakeBotAPI) queue(batch ...update) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batches = append(f.batches, batch)
}

func (f *fakeBotAPI) setMe(down bool, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.meDown, f.meName = down, name
}

func (f *fakeBotAPI) failNext(reply func(w http.ResponseWriter) bool) {
	f.failNextOn("", reply)
}

func (f *fakeBotAPI) failNextOn(method string, reply func(w http.ResponseWriter) bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies = append(f.replies, scriptedReply{method: method, reply: reply})
}

func (f *fakeBotAPI) sends() []map[string]any {
	return f.bodies("sendMessage")
}

func (f *fakeBotAPI) bodies(method string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]any
	for _, call := range f.calls {
		if call.method == method {
			out = append(out, call.body)
		}
	}
	return out
}

func (f *fakeBotAPI) callsOf(method string) []botCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []botCall
	for _, call := range f.calls {
		if call.method == method {
			out = append(out, call)
		}
	}
	return out
}

func (f *fakeBotAPI) count(method string) int {
	return len(f.callsOf(method))
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen within 20s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (f *fakeBotAPI) awaitPoll(t *testing.T) int64 {
	t.Helper()
	select {
	case offset := <-f.polled:
		return offset
	case <-time.After(5 * time.Second):
		t.Fatal("no getUpdates call within 5s")
		return 0
	}
}

func privateText(updateID, userID int64, text string) update {
	return update{UpdateID: updateID, Message: &message{
		MessageID: updateID * 10,
		From:      &user{ID: userID},
		Chat:      chat{ID: userID, Type: chatTypePrivate},
		Text:      text,
	}}
}

type memorySink struct {
	mu        sync.Mutex
	calls     map[string]int
	turns     map[string]int
	envelopes []*runtimeingress.IngressEnvelope
	fail      map[string]error
}

func newMemorySink() *memorySink {
	return &memorySink{calls: map[string]int{}, turns: map[string]int{}, fail: map[string]error{}}
}

func (s *memorySink) Accept(_ context.Context, env *runtimeingress.IngressEnvelope) (runtimeingress.TurnRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[env.ExternalID]++
	if err, ok := s.fail[env.ExternalID]; ok {
		delete(s.fail, env.ExternalID)
		return runtimeingress.TurnRef{}, err
	}
	if s.turns[env.ExternalID] > 0 {
		return runtimeingress.TurnRef{TurnID: "turn-" + env.ExternalID, SessionID: env.ConversationID, Replayed: true}, nil
	}
	s.turns[env.ExternalID] = 1
	s.envelopes = append(s.envelopes, env)
	return runtimeingress.TurnRef{TurnID: "turn-" + env.ExternalID, SessionID: env.ConversationID}, nil
}

func (s *memorySink) failOnce(externalID string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fail[externalID] = err
}

func (s *memorySink) stats(externalID string) (calls, turns int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[externalID], s.turns[externalID]
}

func (s *memorySink) accepted() []*runtimeingress.IngressEnvelope {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*runtimeingress.IngressEnvelope(nil), s.envelopes...)
}

type fixedRouter struct{}

func (fixedRouter) Resolve(scope *auraagent.RouteScope) (auraagent.RouteMatch, bool) {
	if scope.Channel != auraagent.BindingChannelTelegram || scope.Account != "pocket" {
		return auraagent.RouteMatch{}, false
	}
	return auraagent.RouteMatch{Persona: testPersona, Score: auraagent.ScoreAccountDefault, Binding: auraagent.AccountDefaultBinding}, true
}

func (fixedRouter) Persona(id string) (auraagent.Definition, bool) {
	return auraagent.Definition{ID: id, Audience: auraagent.AudienceOwner}, id == testPersona
}

func (fixedRouter) ServesPublic(string, string) bool {
	return false
}

func (fixedRouter) ServesPersona(channel, account, persona string) bool {
	return channel == auraagent.BindingChannelTelegram && account == "pocket" && persona == testPersona
}

type storeSessions struct {
	sessions turnstore.SessionService
}

func (s storeSessions) EnsureSession(ctx context.Context, sessionID, ownerID, agentID string) error {
	if _, err := s.sessions.Get(ctx, sessionID); err == nil {
		return nil
	}
	now := time.Now().UTC()
	err := s.sessions.Create(ctx, &turn.Session{ID: sessionID, OwnerID: ownerID, AgentID: agentID, Metadata: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now})
	if code, ok := fault.CodeOf[turnstore.ErrorCode](err); ok && code == turnstore.ErrorCodeSessionIDConflict {
		return nil
	}
	return err
}

type failingCursors struct {
	CursorStore
	mu      sync.Mutex
	failing bool
}

func (c *failingCursors) Advance(ctx context.Context, source string, next int64, at time.Time) error {
	c.mu.Lock()
	failing := c.failing
	c.mu.Unlock()
	if failing {
		return fault.New(ErrorCodeInvalidArgument, "cursor write blocked")
	}
	return c.CursorStore.Advance(ctx, source, next, at)
}

type logCapture struct {
	mu sync.Mutex
	sb strings.Builder
}

func (c *logCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sb.Write(p)
}

func (c *logCapture) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sb.String()
}

type harness struct {
	db       *sql.DB
	api      *fakeBotAPI
	cursors  CursorStore
	effects  *effect.Executor
	sessions storeSessions
	logs     *logCapture
	denials  []string
	mu       sync.Mutex
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	t.Setenv(testTokenEnv, testToken)
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), effect.Schema(), usage.Schema(), principal.Schema(), storage.Schema(), Schema())
	journal, err := effect.NewJournal(db, effect.Options{Logger: slog.New(slog.DiscardHandler), Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	executor, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	cursors, err := NewSQLiteCursorStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteCursorStore: %v", err)
	}
	return &harness{
		db:       db,
		api:      newFakeBotAPI(t),
		cursors:  cursors,
		effects:  executor,
		sessions: storeSessions{sessions: turnstore.NewSessionService(db)},
		logs:     &logCapture{},
	}
}

func (h *harness) adapter(t *testing.T, cursors CursorStore) *Adapter {
	t.Helper()
	return h.adapterWith(t, cursors, nil)
}

func (h *harness) adapterWith(t *testing.T, cursors CursorStore, configure func(*Config, *Account)) *Adapter {
	t.Helper()
	return h.adapterWithDeps(t, cursors, configure, nil)
}

func (h *harness) adapterWithDeps(t *testing.T, cursors CursorStore, configure func(*Config, *Account), configureDeps func(*Deps)) *Adapter {
	t.Helper()
	if cursors == nil {
		cursors = h.cursors
	}
	cfg := &Config{
		Enabled:            true,
		Polling:            PollingConfig{Timeout: configkit.Duration(time.Second), MaxBackoff: configkit.Duration(time.Second)},
		MaxAttachmentBytes: MaxAttachmentBytes,
	}
	account := &Account{Name: "pocket", BotTokenRef: secrettest.Ref("env://" + testTokenEnv)}
	if configure != nil {
		configure(cfg, account)
	}
	logger := slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	owners, err := principal.NewResolver([]string{"telegram:424242"})
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	deps := &Deps{
		Config:            cfg,
		Account:           account,
		Cursors:           cursors,
		Effects:           h.effects,
		Sessions:          h.sessions,
		Logger:            logger,
		PrincipalResolver: owners,
		PersonaRouter:     fixedRouter{},
		Access: &access.Settings{
			Denied: func(_ context.Context, reason string) {
				h.mu.Lock()
				defer h.mu.Unlock()
				h.denials = append(h.denials, reason)
			},
		},
	}
	if configureDeps != nil {
		configureDeps(deps)
	}
	adapter, err := New(deps)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	adapter.bot.base = h.api.srv.URL
	adapter.retryBase = 10 * time.Millisecond
	adapter.rateCap = 50 * time.Millisecond
	return adapter
}

func (h *harness) denied() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.denials...)
}

func startAdapter(t *testing.T, adapter *Adapter, sink runtimeingress.IngressSink) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- adapter.Start(ctx, sink) }()
	return func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Start(): %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Start() did not return after cancel")
		}
	}
}

func overloaded() error {
	return fault.New(turn.ErrorCodeRuntimeOverloaded, "queue full")
}
