package runtimesessions

import (
	"cmp"
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	sessionTitlerQueueSize = 64
	sessionTitlerTimeout   = 10 * time.Second
	sessionTitlerMaxInput  = 600
	sessionTitlerMaxTokens = 32
	sessionTitlerPrompt    = "Generate a concise 3 to 6 word title for this conversation in the same language as the user's message. Output only the plain title text without quotes, markdown, or trailing punctuation."
)

type SessionTitleStore interface {
	Get(ctx context.Context, sessionID string) (turn.Session, error)
	SetSessionTitle(ctx context.Context, sessionID, title string, manual bool) (updated bool, saved string, err error)
}

type SessionTitlerDeps struct {
	Store        SessionTitleStore
	ResolveModel func(ctx context.Context) (llm.LLM, error)
	WrapContext  func(ctx context.Context, sessionID string) context.Context
	OnTitled     func(ownerID, sessionID, title string)
	Logger       *slog.Logger
	Timeout      time.Duration
}

type titleJob struct {
	SessionID     string
	OwnerID       string
	UserText      string
	AssistantText string
}

type SessionTitler struct {
	store        SessionTitleStore
	resolveModel func(ctx context.Context) (llm.LLM, error)
	wrapContext  func(ctx context.Context, sessionID string) context.Context
	onTitled     func(ownerID, sessionID, title string)
	logger       *slog.Logger
	timeout      time.Duration
	queue        chan titleJob
	mu           sync.Mutex
	inFlight     map[string]struct{}
}

func NewSessionTitler(deps SessionTitlerDeps) (*SessionTitler, error) {
	if deps.Store == nil {
		return nil, fault.New(turn.ErrorCodeInvalidArgument, "session title store must not be nil")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	timeout := deps.Timeout
	if timeout <= 0 {
		timeout = sessionTitlerTimeout
	}
	return &SessionTitler{
		store:        deps.Store,
		resolveModel: deps.ResolveModel,
		wrapContext:  deps.WrapContext,
		onTitled:     deps.OnTitled,
		logger:       logger,
		timeout:      timeout,
		queue:        make(chan titleJob, sessionTitlerQueueSize),
		inFlight:     make(map[string]struct{}),
	}, nil
}

func (t *SessionTitler) AfterTurn(ctx context.Context, req *turn.TurnRequest, events []turn.Event) error {
	if t == nil {
		return fault.New(turn.ErrorCodeInvalidArgument, "session titler must not be nil")
	}
	if req == nil {
		return nil
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" || turn.IsReservedSessionID(sessionID) || !req.Origin.InteractiveSteerable() {
		return nil
	}
	sess, err := t.store.Get(ctx, sessionID)
	if err != nil {
		return err
	}
	if sess.Title != "" || sess.TitleLocked {
		return nil
	}
	userText := extractUserTextForTitle(req, events)
	assistantText := extractAssistantTextForTitle(events)
	if userText == "" && assistantText == "" {
		return nil
	}
	t.enqueue(titleJob{
		SessionID:     sess.ID,
		OwnerID:       sess.OwnerID,
		UserText:      truncateTitleSource(userText, sessionTitlerMaxInput),
		AssistantText: truncateTitleSource(assistantText, sessionTitlerMaxInput),
	})
	return nil
}

func (t *SessionTitler) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-t.queue:
			t.processJob(ctx, job)
		}
	}
}

func (t *SessionTitler) enqueue(job titleJob) {
	t.mu.Lock()
	if _, exists := t.inFlight[job.SessionID]; exists {
		t.mu.Unlock()
		return
	}
	t.inFlight[job.SessionID] = struct{}{}
	t.mu.Unlock()

	select {
	case t.queue <- job:
	default:
		t.mu.Lock()
		delete(t.inFlight, job.SessionID)
		t.mu.Unlock()
	}
}

func (t *SessionTitler) processJob(parent context.Context, job titleJob) {
	defer func() {
		t.mu.Lock()
		delete(t.inFlight, job.SessionID)
		t.mu.Unlock()
	}()

	jobCtx, cancel := context.WithTimeout(parent, t.timeout)
	defer cancel()

	title := t.generateTitle(jobCtx, job)
	if title == "" {
		return
	}
	updated, saved, err := t.store.SetSessionTitle(jobCtx, job.SessionID, title, false)
	if err != nil {
		t.logger.WarnContext(jobCtx, "persist auto session title failed", "component", "session_titler", "session_id", job.SessionID, "error", err)
		return
	}
	if updated && t.onTitled != nil {
		t.onTitled(job.OwnerID, job.SessionID, saved)
	}
}

func (t *SessionTitler) generateTitle(ctx context.Context, job titleJob) string {
	if t.resolveModel != nil {
		if model, err := t.resolveModel(ctx); err == nil && model != nil {
			if generated := t.generateWithModel(ctx, model, job); generated != "" {
				return generated
			}
		}
	}
	fallbackSource := job.UserText
	if fallbackSource == "" {
		fallbackSource = job.AssistantText
	}
	return turnstore.FallbackSessionTitle(fallbackSource)
}

func (t *SessionTitler) generateWithModel(ctx context.Context, model llm.LLM, job titleJob) string {
	var prompt strings.Builder
	if job.UserText != "" {
		prompt.WriteString("User: ")
		prompt.WriteString(job.UserText)
		prompt.WriteByte('\n')
	}
	if job.AssistantText != "" {
		prompt.WriteString("Assistant: ")
		prompt.WriteString(job.AssistantText)
		prompt.WriteByte('\n')
	}
	temp := float32(0.2)
	req := &llm.LLMRequest{
		Model:    model.Name(),
		Contents: []*llm.Content{llm.NewContentFromText(prompt.String(), llm.RoleUser)},
		Config: &llm.GenerateContentConfig{
			SystemInstruction: llm.NewContentFromText(sessionTitlerPrompt, ""),
			Temperature:       &temp,
			MaxOutputTokens:   sessionTitlerMaxTokens,
			ThinkingConfig: &llm.ThinkingConfig{
				IncludeThoughts: false,
				ThinkingLevel:   "off",
			},
		},
	}
	ctx = llm.EnsureSessionID(ctx, cmp.Or(job.SessionID, "bg:session-title"))
	if t.wrapContext != nil {
		ctx = t.wrapContext(ctx, job.SessionID)
	}
	var out strings.Builder
	for resp, err := range model.GenerateContent(ctx, req, false) {
		if err != nil {
			t.logger.WarnContext(ctx, "auto session title model failed", "component", "session_titler", "session_id", job.SessionID, "error", err)
			return ""
		}
		if resp == nil || resp.Content == nil {
			continue
		}
		for _, part := range resp.Content.Parts {
			if part != nil && !part.Thought && part.Text != "" {
				out.WriteString(part.Text)
			}
		}
	}
	return turnstore.SanitizeSessionTitle(out.String())
}

func extractUserTextForTitle(req *turn.TurnRequest, events []turn.Event) string {
	if req != nil {
		var parts []string
		for _, p := range req.Parts {
			if trimmed := strings.TrimSpace(p.Text); trimmed != "" {
				parts = append(parts, trimmed)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	for i := range events {
		ev := &events[i]
		if ev.Kind != turnstore.EventKindMessage || !strings.EqualFold(ev.Author, "user") {
			continue
		}
		decoded, err := turnstore.RuntimeEventToLLM(ev)
		if err != nil || decoded.Content == nil {
			continue
		}
		var chunks []string
		for _, p := range decoded.Content.Parts {
			if p != nil && strings.TrimSpace(p.Text) != "" {
				chunks = append(chunks, strings.TrimSpace(p.Text))
			}
		}
		if len(chunks) > 0 {
			return strings.Join(chunks, "\n")
		}
	}
	return ""
}

func extractAssistantTextForTitle(events []turn.Event) string {
	for i := len(events) - 1; i >= 0; i-- {
		ev := &events[i]
		if ev.Kind != turnstore.EventKindMessage {
			continue
		}
		if text := strings.TrimSpace(turnstore.ModelText(ev.Payload, false)); text != "" {
			return text
		}
	}
	return ""
}

func truncateTitleSource(s string, maxRunes int) string {
	trimmed := strings.TrimSpace(s)
	runes := []rune(trimmed)
	if len(runes) <= maxRunes {
		return trimmed
	}
	return string(runes[:maxRunes])
}
