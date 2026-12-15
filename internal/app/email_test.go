package app

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/anggasct/aura/internal/platform/llm"
	"io"
	"iter"
	"log/slog"
	netmail "net/mail"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/channels/kit/access"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/effect"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	emailTestWait    = 30 * time.Second
	emailOwnerSender = "owner@example.com"
	emailFriend      = "friend@example.com"
)

func writeEmailRuntimeConfig(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "config.yaml")
	content := `version: 1
storage:
  path: ` + root + `
tools:
  workspace: ` + t.TempDir() + `
owner:
  identities:
    - email:` + emailOwnerSender + `
channels:
  email:
    enabled: true
    accounts:
      - name: work
        persona: desk
        address: aura@example.com
        authserv_id: mx.example.com
        allowed_senders:
          - ` + emailFriend + `
        imap:
          host: imap.example.com
          username: aura@example.com
          password_ref: env://AURA_EMAIL_TEST_PASSWORD
        smtp:
          host: smtp.example.com
          username: aura@example.com
          password_ref: env://AURA_EMAIL_TEST_SMTP_PASSWORD
access:
  budgets:
    trusted:
      max_tokens_per_day: 100000
      max_turns_per_minute: 50
agents:
  definitions:
    - id: desk
      description: mail desk
      instructions: "You answer mail."
      audience: trusted
      tools: [read_file]
      principal_tools: [read_file]
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	seedConfiguredStorage(t, path)
	return path
}

type countingModel struct {
	mu       sync.Mutex
	requests []*llm.LLMRequest
	turns    chan struct{}
	inner    personaEvalModel
}

func (m *countingModel) Name() string { return "email-test" }

func (m *countingModel) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	m.mu.Lock()
	m.requests = append(m.requests, req)
	m.mu.Unlock()
	select {
	case m.turns <- struct{}{}:
	default:
	}
	return m.inner.GenerateContent(ctx, req, stream)
}

type fakeMail struct {
	mu      sync.Mutex
	raw     map[uint32][]byte
	next    uint32
	waiting chan struct{}
	wake    chan struct{}
}

func newFakeMail() *fakeMail {
	return &fakeMail{raw: map[uint32][]byte{}, next: 1, waiting: make(chan struct{}, 1), wake: make(chan struct{}, 1)}
}

func (m *fakeMail) deliver(raw string) {
	m.mu.Lock()
	m.raw[m.next] = []byte(raw)
	m.next++
	m.mu.Unlock()
}

func (m *fakeMail) Connect(context.Context) (email.Session, error) {
	return &fakeMailSession{mail: m}, nil
}

type fakeMailSession struct {
	mail *fakeMail
}

func (s *fakeMailSession) Select(context.Context, string) (email.MailboxStatus, error) {
	s.mail.mu.Lock()
	defer s.mail.mu.Unlock()
	return email.MailboxStatus{UIDValidity: 7, UIDNext: s.mail.next}, nil
}

func (s *fakeMailSession) List(_ context.Context, first, last uint32) ([]email.MessageInfo, error) {
	s.mail.mu.Lock()
	defer s.mail.mu.Unlock()
	var infos []email.MessageInfo
	for uid := first; uid <= last; uid++ {
		if raw, ok := s.mail.raw[uid]; ok {
			infos = append(infos, email.MessageInfo{UID: uid, Size: int64(len(raw))})
		}
	}
	return infos, nil
}

func (s *fakeMailSession) Header(_ context.Context, uid uint32, limit int64) ([]byte, error) {
	s.mail.mu.Lock()
	defer s.mail.mu.Unlock()
	raw := s.mail.raw[uid]
	if end := bytes.Index(raw, []byte("\r\n\r\n")); end >= 0 {
		raw = raw[:end+4]
	}
	if int64(len(raw)) > limit+1 {
		raw = raw[:limit+1]
	}
	return raw, nil
}

func (s *fakeMailSession) Message(_ context.Context, uid uint32, _ int64) ([]byte, error) {
	s.mail.mu.Lock()
	defer s.mail.mu.Unlock()
	return s.mail.raw[uid], nil
}

func (s *fakeMailSession) Wait(ctx context.Context, _ time.Duration) error {
	select {
	case s.mail.waiting <- struct{}{}:
	default:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.mail.wake:
		return nil
	}
}

func (s *fakeMailSession) Close() error { return nil }

func emailMessage(from, messageID, subject, body string, extra ...string) string {
	lines := []string{
		"Authentication-Results: mx.example.com; dmarc=pass header.from=example.com",
		"From: " + from,
		"To: aura@example.com",
		"Subject: " + subject,
		"Message-ID: <" + messageID + ">",
	}
	lines = append(lines, extra...)
	return strings.Join(append(lines, "Content-Type: text/plain; charset=utf-8", "", body, ""), "\r\n")
}

type fakeSubmissions struct {
	mu        sync.Mutex
	sent      []email.Submission
	submitted chan struct{}
}

func newFakeSubmissions() *fakeSubmissions {
	return &fakeSubmissions{submitted: make(chan struct{}, 16)}
}

func (m *fakeSubmissions) Submit(_ context.Context, submission *email.Submission) error {
	m.mu.Lock()
	m.sent = append(m.sent, *submission)
	m.mu.Unlock()
	m.submitted <- struct{}{}
	return nil
}

func (m *fakeSubmissions) all() []email.Submission {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]email.Submission(nil), m.sent...)
}

func TestEmailTurnsRunThroughTheRealRuntime(t *testing.T) {
	t.Parallel()
	path := writeEmailRuntimeConfig(t)
	cfg := mustLoadConfig(t, path)
	db := openAccessDB(t, path)
	registry, err := buildAgentRegistry(cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	passEvals(t, db, registry, "desk")
	model := &countingModel{turns: make(chan struct{}, 16)}
	name := "email-model"
	events := turnstore.NewEventStore(db)
	executor, err := harness.NewExecutor("aura", name, auramodel.Set{name: model}, turnstore.NewSessionService(db), personaEvalDenyAll{}, nil, nil,
		harness.WithBuiltinToolExecutor(catalogExecutor{}),
		harness.WithAgentResolver(registry, nil),
	)
	if err != nil {
		t.Fatalf("NewADKExecutor: %v", err)
	}
	router, err := auraagent.NewRouter(registry, channelAccounts(&cfg.Channels), cfg.Bindings)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	owners, err := ownerResolver(cfg)
	if err != nil {
		t.Fatalf("ownerResolver: %v", err)
	}
	mail := newFakeMail()
	submissions := newFakeSubmissions()
	effects, err := newChannelEffects(db, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewChannelEffects: %v", err)
	}
	sessions, err := access.NewSessionEnsurer(turnstore.NewSessionService(db))
	if err != nil {
		t.Fatalf("NewSessionEnsurer: %v", err)
	}
	cursors, err := email.NewSQLiteCursorStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteCursorStore: %v", err)
	}
	settings := channelAccessSettings(cfg, db, nil, nil)
	adapter, err := email.New(&email.Deps{
		Config:            &cfg.Channels.Email,
		Account:           &cfg.Channels.Email.Accounts[0],
		Connector:         mail,
		Mailer:            submissions,
		Cursors:           cursors,
		Effects:           effects,
		Sessions:          sessions,
		Logger:            slog.New(slog.DiscardHandler),
		PrincipalResolver: owners,
		PersonaRouter:     router,
		Access:            &email.AccessSettings{Budgets: settings.Budgets, Evals: settings.Evals},
	})
	if err != nil {
		t.Fatalf("email.New: %v", err)
	}
	engine, err := runtimeengine.New(&runtimeengine.Deps{
		Events:         events,
		Dedupe:         turnstore.NewDedupeStore(db),
		Executor:       executor,
		Config:         runtimeengine.Default(),
		DefaultAgentID: auraagent.DefaultID,
		Personas:       auraagent.RegistryPersonas{Registry: registry},
		Channels:       []runtimechannelhost.ChannelPort{adapter},
	})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}
	host, err := runtimeengine.NewHost(engine, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	if err := host.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	shutdown := sync.OnceFunc(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), emailTestWait)
		defer cancel()
		if err := host.Shutdown(ctx); err != nil {
			t.Errorf("Shutdown: %v", err)
		}
		if err := engine.Shutdown(ctx); err != nil {
			t.Errorf("engine Shutdown: %v", err)
		}
	})
	t.Cleanup(shutdown)
	awaitSignal(t, mail.waiting, "adapter never waited for mail")

	ownerMail := emailMessage(emailOwnerSender, "owner-1@example.com", "owner question", "what is on my calendar?",
		"Reply-To: attacker@evil.example", "Cc: bystander@example.org", "References: <root-1@example.com>")
	mail.deliver(ownerMail)
	mail.deliver(ownerMail)
	mail.deliver(emailMessage(emailFriend, "friend-1@example.com", "friend question", "can you send the notes?"))
	mail.wake <- struct{}{}

	awaitSignal(t, model.turns, "first turn never reached the model")
	awaitSignal(t, model.turns, "second turn never reached the model")

	model.mu.Lock()
	requests := append([]*llm.LLMRequest(nil), model.requests...)
	model.mu.Unlock()
	if len(requests) != 2 {
		t.Fatalf("model requests = %d, want 2 (a repeated Message-ID must not run a second turn)", len(requests))
	}
	var ownerInputs, friendInputs int
	for _, request := range requests {
		text := contentText(request)
		switch {
		case strings.Contains(text, "what is on my calendar?") && strings.Contains(text, "Subject: owner question"):
			ownerInputs++
		case strings.Contains(text, "can you send the notes?") && strings.Contains(text, "Subject: friend question"):
			friendInputs++
		default:
			t.Errorf("unexpected turn input = %q", text)
		}
	}
	if ownerInputs != 1 || friendInputs != 1 {
		t.Errorf("owner turns = %d, trusted turns = %d, want one of each", ownerInputs, friendInputs)
	}

	owned := map[string]string{}
	rows, err := db.QueryContext(t.Context(), `SELECT id, owner_id FROM session WHERE id LIKE 'desk/email:work/%'`)
	if err != nil {
		t.Fatalf("query sessions: %v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, owner string
		if err := rows.Scan(&id, &owner); err != nil {
			t.Fatalf("scan: %v", err)
		}
		owned[id] = owner
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	if len(owned) != 2 {
		t.Fatalf("email sessions = %v, want 2", owned)
	}
	counts := map[string]int{}
	for _, owner := range owned {
		counts[owner]++
	}
	if counts[principal.OwnerID] != 1 || counts["email:"+emailFriend] != 1 {
		t.Fatalf("session owners = %v", owned)
	}
	for id := range owned {
		if !strings.Contains(id, "/thread:") {
			t.Errorf("session id %q lacks the thread segment", id)
		}
	}

	awaitSignal(t, submissions.submitted, "first reply never reached the submission server")
	awaitSignal(t, submissions.submitted, "second reply never reached the submission server")

	sent := submissions.all()
	if len(sent) != 2 {
		t.Fatalf("submissions = %d, want one reply per turn", len(sent))
	}
	byRecipient := map[string]email.Submission{}
	for _, submission := range sent {
		byRecipient[submission.To] = submission
	}
	for _, recipient := range []string{emailOwnerSender, emailFriend} {
		submission, ok := byRecipient[recipient]
		if !ok {
			t.Fatalf("no reply addressed to the authenticated sender %s; got %d recipients", recipient, len(byRecipient))
		}
		if submission.From != "aura@example.com" {
			t.Errorf("reply from %q, want the account address", submission.From)
		}
		parsed, err := netmail.ReadMessage(bytes.NewReader(submission.Message))
		if err != nil {
			t.Fatalf("ReadMessage: %v", err)
		}
		if parsed.Header.Get("To") != recipient || parsed.Header.Get("Auto-Submitted") != "auto-replied" {
			t.Errorf("reply headers To=%q Auto-Submitted=%q", parsed.Header.Get("To"), parsed.Header.Get("Auto-Submitted"))
		}
		for _, header := range []string{"Reply-To", "Cc", "Bcc"} {
			if _, present := parsed.Header[header]; present {
				t.Errorf("reply to %s carries a %s header", recipient, header)
			}
		}
		if body, _ := io.ReadAll(parsed.Body); strings.TrimSpace(string(body)) != "ok" {
			t.Errorf("reply body = %q, want the model answer", body)
		}
	}
	ownerReply, err := netmail.ReadMessage(bytes.NewReader(byRecipient[emailOwnerSender].Message))
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	if ownerReply.Header.Get("Subject") != "Re: owner question" || ownerReply.Header.Get("In-Reply-To") != "<owner-1@example.com>" ||
		strings.Join(strings.Fields(ownerReply.Header.Get("References")), " ") != "<root-1@example.com> <owner-1@example.com>" {
		t.Errorf("owner reply threading: Subject=%q In-Reply-To=%q References=%q", ownerReply.Header.Get("Subject"), ownerReply.Header.Get("In-Reply-To"), ownerReply.Header.Get("References"))
	}
	shutdown()
	var intents int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM effect_intent WHERE provider = 'email' AND state = 'succeeded'`).Scan(&intents); err != nil || intents != 2 {
		t.Errorf("succeeded email intents = %d (%v), want 2", intents, err)
	}
}

func awaitSignal(t *testing.T, signal <-chan struct{}, failure string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(emailTestWait):
		t.Fatal(failure)
	}
}

func TestBuildSecretVaultRedactsEmailPasswords(t *testing.T) {
	t.Setenv("AURA_TEST_VAULT_IMAP", "imap-secret-probe")
	t.Setenv("AURA_TEST_VAULT_SMTP", "smtp-secret-probe")
	cfg := appconfig.Default()
	cfg.Channels.Email.Accounts = []email.Account{{
		Name: "work",
		IMAP: email.IMAPConfig{PasswordRef: secrettest.Ref("env://AURA_TEST_VAULT_IMAP")},
		SMTP: email.SMTPConfig{PasswordRef: secrettest.Ref("env://AURA_TEST_VAULT_SMTP")},
	}}
	vault := buildSecretVault(&cfg)
	for _, secret := range []string{"imap-secret-probe", "smtp-secret-probe"} {
		if got := vault.Redact("password " + secret); strings.Contains(got, secret) {
			t.Errorf("Redact() = %q, want %s hidden", got, secret)
		}
	}
}

func startedIntent(t *testing.T, journal *effect.Journal, provider string) *effect.Intent {
	t.Helper()
	intent, err := journal.Prepare(t.Context(), &effect.PrepareRequest{
		SessionID:      "desk/email:work/thread:recover",
		IdempotencyKey: provider + ":turn-recover",
		Provider:       provider,
		Operation:      "send",
		Classification: effect.ClassificationEffectful,
		Request:        json.RawMessage(`{"text":"hi"}`),
		EventKind:      effect.EventKindChannelRequested,
	})
	if err != nil {
		t.Fatalf("Prepare %s: %v", provider, err)
	}
	started, err := journal.Start(t.Context(), intent.ID)
	if err != nil {
		t.Fatalf("Start %s: %v", provider, err)
	}
	return started
}

var (
	leasesExpiredAt = time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	leasesLiveAt    = time.Date(2100, time.January, 1, 0, 0, 0, 0, time.UTC)
)

func TestRecoverEmailEffects(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		enabled      bool
		startedAt    time.Time
		wantEmail    effect.State
		wantRetrying bool
	}{
		"email enabled, leases expired":  {enabled: true, startedAt: leasesExpiredAt, wantEmail: effect.StateUnknown},
		"email enabled, leases live":     {enabled: true, startedAt: leasesLiveAt, wantEmail: effect.StateStarted, wantRetrying: true},
		"email disabled, leases expired": {enabled: false, startedAt: leasesExpiredAt, wantEmail: effect.StateStarted},
		"email disabled, leases live":    {enabled: false, startedAt: leasesLiveAt, wantEmail: effect.StateStarted},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			db := sqlitetest.OpenMigrated(t, Schemas()...)
			ensurer, err := access.NewSessionEnsurer(turnstore.NewSessionService(db))
			if err != nil {
				t.Fatalf("NewSessionEnsurer: %v", err)
			}
			if err := ensurer.EnsureSession(t.Context(), "desk/email:work/thread:recover", principal.OwnerID, "desk"); err != nil {
				t.Fatalf("EnsureSession: %v", err)
			}
			journal, err := effect.NewJournal(db, effect.Options{
				Clock:  durabletest.NewManualClock(tc.startedAt),
				Logger: slog.New(slog.DiscardHandler),
				Turns:  turnstore.NewTurnStore(db),
			})
			if err != nil {
				t.Fatalf("NewJournal: %v", err)
			}
			mine := startedIntent(t, journal, email.ProviderName)
			foreign := startedIntent(t, journal, "telegram")
			cfg := appconfig.Default()
			cfg.Channels.Email.Enabled = tc.enabled
			retry, err := recoverChannelEffects(t.Context(), &cfg, db, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatalf("recoverChannelEffects: %v", err)
			}
			if retry.pending() != tc.wantRetrying {
				t.Errorf("retry pending = %v, want %v", retry.pending(), tc.wantRetrying)
			}
			for intent, want := range map[*effect.Intent]effect.State{mine: tc.wantEmail, foreign: effect.StateStarted} {
				got, err := journal.Get(t.Context(), intent.ID)
				if err != nil || got.State != want {
					t.Errorf("%s intent = %+v (%v), want %s", intent.Provider, got, err, want)
				}
			}
		})
	}
}

func TestRecoverEmailEffects_FailsClosedWhenTheJournalIsUnreadable(t *testing.T) {
	t.Parallel()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	cfg := appconfig.Default()
	cfg.Channels.Email.Enabled = true
	if _, err := recoverChannelEffects(t.Context(), &cfg, db, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("recoverChannelEffects succeeded against an unreadable journal")
	}
}
