package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"iter"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/anggasct/aura/internal/channels/discord"
	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/channels/kit/media"
	"github.com/anggasct/aura/internal/channels/telegram"
	"github.com/anggasct/aura/internal/channels/terminal"
	"github.com/anggasct/aura/internal/modules/filesystem"
	approvalpolicy "github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type noopIngressSink struct{}

func (noopIngressSink) Accept(context.Context, *runtimeingress.IngressEnvelope) (runtimeingress.TurnRef, error) {
	return runtimeingress.TurnRef{}, nil
}

type nopWriteCloser struct {
	io.Writer
}

func (w nopWriteCloser) WriteContext(_ context.Context, p []byte) (int, error) {
	return w.Write(p)
}

func (nopWriteCloser) Close() error { return nil }

type terminalBrokerRunner struct {
	run func(ctx context.Context) error
}

func (r terminalBrokerRunner) Run(ctx context.Context, _ *terminal.Request) iter.Seq2[terminal.Event, error] {
	return func(yield func(terminal.Event, error) bool) {
		if err := r.run(ctx); err != nil {
			yield(terminal.Event{}, err)
			return
		}
		yield(terminal.Event{Kind: string(turn.EventKindTurnCompleted)}, nil)
	}
}

func jsonHTTPResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func canonicalSHA256(t *testing.T, args map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func newFullViewEffectBroker(
	t *testing.T,
	decider toolbroker.ApprovalDecider,
	fullViewLimit func(string) int,
	secrets []string,
	executed *atomic.Int32,
) (broker *toolbroker.Broker, sessionID string) {
	t.Helper()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	session := turn.Session{ID: "session-full-view", OwnerID: principal.OwnerID}
	if err := turnstore.NewSessionService(db).Create(ctx, &session); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	broker, err = toolbroker.New(&toolbroker.Options{
		HostCapabilities:      capabilitytest.Host(t),
		Effects:               effects,
		Secrets:               secrets,
		ApprovalReachable:     func(string) bool { return true },
		ApprovalDecider:       decider,
		ApprovalFullViewLimit: fullViewLimit,
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	adapter := func(context.Context, *toolbroker.ToolRequest, approvalpolicy.Constraints) (toolbroker.ToolResult, error) {
		executed.Add(1)
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"written":true}`)}, nil
	}
	if err := broker.RegisterProvider(filesystem.NewToolProvider(map[string]toolbroker.Adapter{
		filesystem.WriteFileToolName + "@" + tools.Version: adapter,
	})); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	return broker, session.ID
}

func writeFileRequest(t *testing.T, sessionID, idempotencyKey, path, content string) (req *toolbroker.ToolRequest, digest string) {
	t.Helper()
	payload := map[string]any{
		"path":      path,
		"overwrite": true,
		"content":   content,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	req = &toolbroker.ToolRequest{
		RequestID:       "req-" + idempotencyKey,
		SessionID:       sessionID,
		TurnID:          "turn-1",
		PrincipalID:     principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
		ToolName:        filesystem.WriteFileToolName,
		ToolVersion:     tools.Version,
		Arguments:       raw,
		Trust:           approvalpolicy.TrustOwnerInput,
		Tainted:         true,
		IdempotencyKey:  idempotencyKey,
		EventSequence:   1,
		EventInvocation: "inv-" + idempotencyKey,
		EventBranch:     "main",
		EventAuthor:     "agent",
	}
	return req, canonicalSHA256(t, payload)
}

func TestFullViewApprovalEndToEndTerminal(t *testing.T) {
	t.Parallel()
	const configuredSecret = "sk-live-terminal-fullview-secret-987654321"

	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	sessionsService := turnstore.NewSessionService(db)
	session := turn.Session{ID: "session-term-full-view", OwnerID: principal.OwnerID}
	if err := sessionsService.Create(ctx, &session); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	termSessions, err := terminal.NewTurnSessions(sessionsService, "agent-1")
	if err != nil {
		t.Fatalf("NewTurnSessions: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	bridge := terminal.NewApprovalBridge()
	var executed atomic.Int32
	broker, err := toolbroker.New(&toolbroker.Options{
		HostCapabilities:      capabilitytest.Host(t),
		Effects:               effects,
		Secrets:               []string{configuredSecret},
		ApprovalReachable:     func(string) bool { return true },
		ApprovalDecider:       terminal.ApprovalDecider(bridge),
		ApprovalFullViewLimit: terminal.ApprovalFullViewLimit(bridge),
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	adapter := func(context.Context, *toolbroker.ToolRequest, approvalpolicy.Constraints) (toolbroker.ToolResult, error) {
		executed.Add(1)
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"written":true}`)}, nil
	}
	if err := broker.RegisterProvider(filesystem.NewToolProvider(map[string]toolbroker.Adapter{
		filesystem.WriteFileToolName + "@" + tools.Version: adapter,
	})); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}

	longContent := strings.Repeat("alpha-line-", 200) + "TAIL_MARKER_TERM"
	req, wantDigest := writeFileRequest(t, session.ID, "idem-term-1", "report.txt", longContent)
	secretReq, _ := writeFileRequest(t, session.ID, "idem-term-2", "secret.txt", longContent+configuredSecret)

	var secretErr error
	var out, diag bytes.Buffer
	console, err := terminal.New(&terminal.Deps{
		Runner: terminalBrokerRunner{run: func(runCtx context.Context) error {
			res, err := broker.Execute(runCtx, req)
			if err != nil {
				return err
			}
			if res.Class != toolbroker.ResultOK {
				t.Errorf("result class = %s, want ok", res.Class)
			}
			_, secretErr = broker.Execute(runCtx, secretReq)
			return nil
		}},
		Sessions:  termSessions,
		Renderer:  terminal.PlainRenderer{},
		Config:    terminal.Default(),
		In:        strings.NewReader("run\ny\n"),
		Out:       &out,
		Diag:      &diag,
		Principal: principal.OwnerID,
		SessionID: session.ID,
		AgentID:   "agent-1",
		TTY: terminal.NewTTYRenderer(terminal.TTYOptions{
			Out:     nopWriteCloser{Writer: &out},
			Width:   func() int { return 120 },
			Hz:      500,
			Styling: false,
		}),
		Approvals: bridge,
	})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	if err := console.Run(ctx); err != nil {
		t.Fatalf("console.Run: %v", err)
	}
	if executed.Load() != 1 {
		t.Fatalf("executed = %d, want 1", executed.Load())
	}
	rendered := out.String() + diag.String()
	if !strings.Contains(rendered, "TAIL_MARKER_TERM") || !strings.Contains(rendered, wantDigest) {
		t.Fatalf("terminal output missing full content or digest:\n%s", rendered)
	}
	if !fault.HasCode(secretErr, toolbroker.ResultPolicyDenied) || strings.Contains(secretErr.Error(), configuredSecret) {
		t.Fatalf("secret Execute err = %v, want %s without secret", secretErr, toolbroker.ResultPolicyDenied)
	}
	if strings.Contains(rendered, configuredSecret) {
		t.Fatal("configured secret leaked to terminal output")
	}
}

func TestFullViewApprovalEndToEndTelegram(t *testing.T) {
	t.Setenv("AURA_TEST_TG_FULLVIEW_TOKEN", "test-tg-token")
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	cursors, err := telegram.NewSQLiteCursorStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteCursorStore: %v", err)
	}
	ensurer, err := access.NewSessionEnsurer(turnstore.NewSessionService(db))
	if err != nil {
		t.Fatalf("NewSessionEnsurer: %v", err)
	}
	owners, err := principal.NewResolver([]string{"telegram:100"})
	if err != nil {
		t.Fatalf("principal.NewResolver: %v", err)
	}

	type docCapture struct {
		caption      string
		attachment   string
		callbackData string
	}
	capturedCh := make(chan docCapture, 1)
	updateCh := make(chan string, 1)

	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/getMe"):
			return jsonHTTPResponse(http.StatusOK, `{"ok":true,"result":{"id":999,"is_bot":true,"username":"aura_test_bot"}}`), nil
		case strings.HasSuffix(req.URL.Path, "/getUpdates"):
			select {
			case cb := <-updateCh:
				body := `{"ok":true,"result":[{"update_id":1,"callback_query":{"id":"cb-1","from":{"id":100,"username":"owner"},"message":{"message_id":77,"chat":{"id":100,"type":"private"}},"data":` + mustJSONQuote(t, cb) + `}}]}`
				return jsonHTTPResponse(http.StatusOK, body), nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		case strings.HasSuffix(req.URL.Path, "/sendDocument"):
			mediaType, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
			if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
				t.Errorf("sendDocument Content-Type = %q err = %v", req.Header.Get("Content-Type"), err)
				return jsonHTTPResponse(http.StatusBadRequest, `{"ok":false}`), nil
			}
			reader := multipart.NewReader(req.Body, params["boundary"])
			var capDoc docCapture
			var markupRaw string
			for {
				part, err := reader.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Errorf("NextPart: %v", err)
					break
				}
				data, _ := io.ReadAll(part)
				switch part.FormName() {
				case "caption":
					capDoc.caption = string(data)
				case "document":
					capDoc.attachment = string(data)
				case "reply_markup":
					markupRaw = string(data)
				}
			}
			var markup struct {
				InlineKeyboard [][]struct {
					Text         string `json:"text"`
					CallbackData string `json:"callback_data"`
				} `json:"inline_keyboard"`
			}
			if err := json.Unmarshal([]byte(markupRaw), &markup); err != nil {
				t.Errorf("unmarshal reply_markup: %v", err)
			} else if len(markup.InlineKeyboard) > 0 && len(markup.InlineKeyboard[0]) > 0 {
				capDoc.callbackData = markup.InlineKeyboard[0][0].CallbackData
			}
			capturedCh <- capDoc
			updateCh <- capDoc.callbackData
			return jsonHTTPResponse(http.StatusOK, `{"ok":true,"result":{"message_id":77}}`), nil
		case strings.HasSuffix(req.URL.Path, "/answerCallbackQuery"), strings.HasSuffix(req.URL.Path, "/editMessageCaption"):
			return jsonHTTPResponse(http.StatusOK, `{"ok":true,"result":true}`), nil
		default:
			return jsonHTTPResponse(http.StatusOK, `{"ok":true,"result":{}}`), nil
		}
	})

	cfg := telegram.Default()
	cfg.Enabled = true
	account := telegram.Account{
		Name:           "pocket",
		BotTokenRef:    secrettest.Ref("env://AURA_TEST_TG_FULLVIEW_TOKEN"),
		AllowedUserIDs: []string{"100"},
	}
	cfg.Accounts = []telegram.Account{account}
	adapter, err := telegram.New(&telegram.Deps{
		Config:            &cfg,
		Account:           &account,
		Cursors:           cursors,
		Effects:           effects,
		Sessions:          ensurer,
		PrincipalResolver: owners,
		Logger:            slog.New(slog.DiscardHandler),
		Transport:         transport,
	})
	if err != nil {
		t.Fatalf("telegram.New: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- adapter.Start(ctx, noopIngressSink{})
	}()

	approvals, err := newOwnerRoute([]approvalAdapter{adapter}, nil)
	if err != nil {
		t.Fatalf("newOwnerRoute: %v", err)
	}
	targets := approvalChannels([]approvalAdapter{adapter}, approvals)

	var executed atomic.Int32
	broker, sessionID := newFullViewEffectBroker(
		t,
		approval.Decider(targets),
		approval.FullViewLimit(targets),
		nil,
		&executed,
	)
	approvals.Remember(sessionID, &approval.Requester{Principal: principal.OwnerID, Class: principal.ClassOwner})

	longContent := strings.Repeat("telegram-body-", 150) + "TAIL_MARKER_TG"
	req, wantDigest := writeFileRequest(t, sessionID, "idem-tg-1", "tg-note.txt", longContent)
	res, err := broker.Execute(ctx, req)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Class != toolbroker.ResultOK || executed.Load() != 1 {
		t.Fatalf("result = %+v executed = %d, want ok and 1", res, executed.Load())
	}
	doc := <-capturedCh
	if !strings.Contains(doc.attachment, "arguments_sha256: "+wantDigest) || !strings.Contains(doc.attachment, "TAIL_MARKER_TG") {
		t.Fatalf("telegram attachment missing digest or tail: %q", doc.attachment)
	}
	shortDigest, ok := approval.ShortDigest(wantDigest)
	if !ok || !strings.Contains(doc.caption, shortDigest) {
		t.Fatalf("telegram caption missing short digest %q: %q", shortDigest, doc.caption)
	}

	cancel()
	<-doneCh
}

func TestFullViewApprovalEndToEndDiscord(t *testing.T) {
	t.Setenv("AURA_TEST_DC_FULLVIEW_TOKEN", "test-dc-token")
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	effects, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	resumes, err := discord.NewSQLiteResumeStore(db, "home")
	if err != nil {
		t.Fatalf("NewSQLiteResumeStore: %v", err)
	}
	mediaStore, err := media.NewArtifactStore(storage.NewArtifactStore(db, filepath.Join(t.TempDir(), "artifacts"), 1<<20))
	if err != nil {
		t.Fatalf("NewArtifactStore: %v", err)
	}
	ensurer, err := access.NewSessionEnsurer(turnstore.NewSessionService(db))
	if err != nil {
		t.Fatalf("NewSessionEnsurer: %v", err)
	}
	owners, err := principal.NewResolver([]string{"discord:100"})
	if err != nil {
		t.Fatalf("principal.NewResolver: %v", err)
	}

	type dcCapture struct {
		content    string
		attachment string
		customID   string
	}
	capturedCh := make(chan dcCapture, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/users/@me/channels"):
			return jsonHTTPResponse(http.StatusOK, `{"id":"100000000000000001"}`), nil
		case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/channels/100000000000000001/messages"):
			mediaType, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
			if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
				t.Errorf("discord message Content-Type = %q err = %v", req.Header.Get("Content-Type"), err)
				return jsonHTTPResponse(http.StatusBadRequest, `{}`), nil
			}
			reader := multipart.NewReader(req.Body, params["boundary"])
			var capMsg dcCapture
			var payloadRaw string
			for {
				part, err := reader.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Errorf("NextPart: %v", err)
					break
				}
				data, _ := io.ReadAll(part)
				switch part.FormName() {
				case "payload_json":
					payloadRaw = string(data)
				case "files[0]":
					capMsg.attachment = string(data)
				}
			}
			var payload struct {
				Content    string `json:"content"`
				Components []struct {
					Components []struct {
						CustomID string `json:"custom_id"`
					} `json:"components"`
				} `json:"components"`
			}
			if err := json.Unmarshal([]byte(payloadRaw), &payload); err != nil {
				t.Errorf("unmarshal payload_json: %v", err)
			} else {
				capMsg.content = payload.Content
				if len(payload.Components) > 0 && len(payload.Components[0].Components) > 0 {
					capMsg.customID = payload.Components[0].Components[0].CustomID
				}
			}
			capturedCh <- capMsg
			cancel()
			return jsonHTTPResponse(http.StatusOK, `{"id":"100000000000000055"}`), nil
		default:
			return jsonHTTPResponse(http.StatusOK, `{}`), nil
		}
	})

	cfg := discord.Default()
	cfg.Enabled = true
	account := discord.Account{
		Name:           "home",
		BotTokenRef:    secrettest.Ref("env://AURA_TEST_DC_FULLVIEW_TOKEN"),
		AllowedUserIDs: []string{"100"},
	}
	cfg.Accounts = []discord.Account{account}
	adapter, err := discord.New(&discord.Deps{
		Config:            &cfg,
		Account:           &account,
		Resumes:           resumes,
		Effects:           effects,
		Media:             mediaStore,
		Sessions:          ensurer,
		PrincipalResolver: owners,
		Logger:            slog.New(slog.DiscardHandler),
		Transport:         transport,
	})
	if err != nil {
		t.Fatalf("discord.New: %v", err)
	}

	approvals, err := newOwnerRoute([]approvalAdapter{adapter}, nil)
	if err != nil {
		t.Fatalf("newOwnerRoute: %v", err)
	}
	targets := approvalChannels([]approvalAdapter{adapter}, approvals)

	var executed atomic.Int32
	broker, sessionID := newFullViewEffectBroker(
		t,
		approval.Decider(targets),
		approval.FullViewLimit(targets),
		nil,
		&executed,
	)
	approvals.Remember(sessionID, &approval.Requester{Principal: principal.OwnerID, Class: principal.ClassOwner})

	longContent := strings.Repeat("discord-body-", 150) + "TAIL_MARKER_DC"
	req, wantDigest := writeFileRequest(t, sessionID, "idem-dc-1", "dc-note.txt", longContent)
	_, execErr := broker.Execute(ctx, req)

	select {
	case dcMsg := <-capturedCh:
		if !strings.Contains(dcMsg.attachment, "arguments_sha256: "+wantDigest) || !strings.Contains(dcMsg.attachment, "TAIL_MARKER_DC") {
			t.Fatalf("discord attachment missing digest or tail: %q", dcMsg.attachment)
		}
		shortDigest, ok := approval.ShortDigest(wantDigest)
		if !ok || !strings.Contains(dcMsg.content, shortDigest) || dcMsg.customID == "" {
			t.Fatalf("discord card missing short digest %q or button: %+v", shortDigest, dcMsg)
		}
	default:
		t.Fatalf("discord multipart message was not posted; Execute err = %v", execErr)
	}
}

func mustJSONQuote(t *testing.T, value string) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(raw)
}
