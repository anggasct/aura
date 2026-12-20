package diagnostics

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

const (
	sentryQueueSize      = 64
	sentryRequestTimeout = 5 * time.Second
	sentryMaxRespBytes   = 4096
)

type ParsedSentryDSN struct {
	Endpoint    egress.ServiceEndpoint
	PublicKey   string
	ProjectID   string
	EnvelopeURL string
}

func ParseSentryDSN(raw string) (ParsedSentryDSN, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ParsedSentryDSN{}, newError(ErrorCodeDSNInvalid, "sentry dsn must not be empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ParsedSentryDSN{}, newError(ErrorCodeDSNInvalid, "sentry dsn is not a valid URL")
	}
	if u.User == nil {
		return ParsedSentryDSN{}, newError(ErrorCodeDSNInvalid, "sentry dsn must include a public key")
	}
	publicKey := strings.TrimSpace(u.User.Username())
	if publicKey == "" {
		return ParsedSentryDSN{}, newError(ErrorCodeDSNInvalid, "sentry dsn public key must not be empty")
	}
	cleanPath := strings.TrimRight(u.EscapedPath(), "/")
	if cleanPath == "" || cleanPath == "/" {
		return ParsedSentryDSN{}, newError(ErrorCodeDSNInvalid, "sentry dsn must include a project id path segment")
	}
	projectID := path.Base(cleanPath)
	if projectID == "" || projectID == "." || projectID == "/" {
		return ParsedSentryDSN{}, newError(ErrorCodeDSNInvalid, "sentry dsn project id is invalid")
	}
	prefix := strings.TrimRight(path.Dir(cleanPath), "/")
	if prefix == "." || prefix == "/" {
		prefix = ""
	}

	sanitized := url.URL{
		Scheme: u.Scheme,
		Host:   u.Host,
		Path:   prefix,
	}
	endpoint, err := egress.ParseServiceEndpoint(sanitized.String())
	if err != nil {
		return ParsedSentryDSN{}, wrapError(ErrorCodeDSNInvalid, "sentry dsn endpoint rejected by egress policy", err)
	}
	envelopeURL := endpoint.URL() + "/api/" + projectID + "/envelope/"
	return ParsedSentryDSN{
		Endpoint:    endpoint,
		PublicKey:   publicKey,
		ProjectID:   projectID,
		EnvelopeURL: envelopeURL,
	}, nil
}

type SentryForwarderOptions struct {
	Config   Config
	Scrubber *Scrubber
	Resolver egress.Resolver
	Clock    func() time.Time
	Logger   *slog.Logger
}

type sentryQueueItem struct {
	group ErrorGroup
	event ErrorEvent
}

type SentryForwarder struct {
	scrubber *Scrubber
	resolver egress.Resolver
	clock    func() time.Time
	logger   *slog.Logger

	mu     sync.RWMutex
	dsn    *ParsedSentryDSN
	client *http.Client

	queueMu sync.Mutex
	queue   chan sentryQueueItem
}

func NewSentryForwarder(opts *SentryForwarderOptions) (*SentryForwarder, error) {
	var cfg Config
	var scrubber *Scrubber
	var resolver egress.Resolver
	clock := func() time.Time { return time.Now().UTC() }
	logger := slog.New(slog.DiscardHandler)
	if opts != nil {
		cfg = opts.Config
		scrubber = opts.Scrubber
		resolver = opts.Resolver
		if opts.Clock != nil {
			clock = opts.Clock
		}
		if opts.Logger != nil {
			logger = opts.Logger
		}
	}
	if scrubber == nil {
		scrubber = NewScrubber(nil)
	}
	f := &SentryForwarder{
		scrubber: scrubber,
		resolver: resolver,
		clock:    clock,
		logger:   logger,
		queue:    make(chan sentryQueueItem, sentryQueueSize),
	}
	if err := f.UpdateConfig(cfg); err != nil {
		return nil, err
	}
	return f, nil
}

func (f *SentryForwarder) UpdateConfig(cfg Config) error {
	if f == nil {
		return newError(ErrorCodeInvalidArgument, "sentry forwarder is not initialized")
	}
	if !cfg.Enabled || cfg.SentryDSNRef.IsZero() {
		f.mu.Lock()
		f.dsn = nil
		f.client = nil
		f.mu.Unlock()
		return nil
	}
	rawDSN, err := cfg.SentryDSNRef.Reference().Resolve()
	if err != nil {
		return wrapError(ErrorCodeDSNInvalid, "resolve diagnostics sentry_dsn_ref", err)
	}
	if strings.TrimSpace(rawDSN) == "" {
		f.mu.Lock()
		f.dsn = nil
		f.client = nil
		f.mu.Unlock()
		return nil
	}
	parsed, err := ParseSentryDSN(rawDSN)
	if err != nil {
		return err
	}
	var client *http.Client
	if parsed.Endpoint.Loopback {
		client, err = egress.NewLoopbackClient(parsed.Endpoint.Authority())
		if err != nil {
			return wrapError(ErrorCodeDSNInvalid, "build loopback sentry client", err)
		}
	} else {
		client = egress.NewAPIClient(f.resolver)
	}
	f.mu.Lock()
	f.dsn = &parsed
	f.client = client
	f.mu.Unlock()
	return nil
}

func (f *SentryForwarder) Enabled() bool {
	if f == nil {
		return false
	}
	f.mu.RLock()
	enabled := f.dsn != nil && f.client != nil
	f.mu.RUnlock()
	return enabled
}

func (f *SentryForwarder) Enqueue(group *ErrorGroup, event *ErrorEvent) {
	if f == nil || group == nil || event == nil || !f.Enabled() {
		return
	}
	item := sentryQueueItem{
		group: *group,
		event: *event,
	}
	f.queueMu.Lock()
	defer f.queueMu.Unlock()
	select {
	case f.queue <- item:
	default:
		select {
		case <-f.queue:
		default:
		}
		select {
		case f.queue <- item:
		default:
		}
	}
}

func (f *SentryForwarder) Run(ctx context.Context) error {
	if f == nil {
		return newError(ErrorCodeInvalidArgument, "sentry forwarder is not initialized")
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case item := <-f.queue:
			if err := f.deliver(ctx, &item.group, &item.event); err != nil {
				f.logger.WarnContext(ctx, "diagnostics sentry forwarding failed", "component", "diagnostics", "error", err.Error())
			}
		}
	}
}

func (f *SentryForwarder) deliver(ctx context.Context, group *ErrorGroup, event *ErrorEvent) error {
	f.mu.RLock()
	dsn := f.dsn
	client := f.client
	f.mu.RUnlock()
	if dsn == nil || client == nil {
		return nil
	}
	payload, err := f.buildEnvelope(group, event)
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithTimeout(ctx, sentryRequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, dsn.EnvelopeURL, bytes.NewReader(payload))
	if err != nil {
		return wrapError(ErrorCodeDSNInvalid, "create sentry envelope request", err)
	}
	req.Header.Set("Content-Type", "application/x-sentry-envelope")
	req.Header.Set("X-Sentry-Auth", "Sentry sentry_version=7, sentry_client=aura-diagnostics/1.0, sentry_key="+dsn.PublicKey)

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, sentryMaxRespBytes))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errorf(ErrorCodeStorage, "sentry envelope intake returned status %d", resp.StatusCode)
	}
	return nil
}

type sentryEnvelopeHeader struct {
	EventID string `json:"event_id"`
	SentAt  string `json:"sent_at"`
}

type sentryItemHeader struct {
	Type        string `json:"type"`
	ContentType string `json:"content_type"`
}

type sentryMessage struct {
	Formatted string `json:"formatted"`
}

type sentryBreadcrumbs struct {
	Values []Breadcrumb `json:"values"`
}

type sentryEventPayload struct {
	EventID     string            `json:"event_id"`
	Timestamp   string            `json:"timestamp"`
	Platform    string            `json:"platform"`
	Level       string            `json:"level"`
	Release     string            `json:"release,omitempty"`
	Logger      string            `json:"logger,omitempty"`
	Message     sentryMessage     `json:"message"`
	Tags        map[string]string `json:"tags"`
	Fingerprint []string          `json:"fingerprint"`
	Extra       map[string]any    `json:"extra,omitempty"`
	Breadcrumbs sentryBreadcrumbs `json:"breadcrumbs"`
}

func (f *SentryForwarder) buildEnvelope(group *ErrorGroup, event *ErrorEvent) ([]byte, error) {
	var rawID [16]byte
	if _, err := rand.Read(rawID[:]); err != nil {
		return nil, wrapError(ErrorCodeStorage, "generate sentry event id", err)
	}
	eventID := hex.EncodeToString(rawID[:])
	nowStr := f.clock().UTC().Format(time.RFC3339)

	level := "error"
	switch event.Severity {
	case SeverityWarn:
		level = "warning"
	case SeverityFatal:
		level = "fatal"
	}

	scrubTitle := f.scrubber.ScrubText(group.Title, MaxTitleBytes, false)
	scrubMsg := f.scrubber.ScrubText(event.Message, MaxMessageBytes, true)
	scrubStack := f.scrubber.ScrubText(event.StackTrace, MaxStackBytes, true)
	scrubRoute := f.scrubber.ScrubRoute(event.RouteOrScreen)
	scrubBreadcrumbs, _, err := f.scrubber.ScrubBreadcrumbs(event.Breadcrumbs)
	if err != nil {
		return nil, err
	}

	formatted := scrubTitle
	if scrubMsg != "" && scrubMsg != scrubTitle {
		formatted = scrubTitle + ": " + scrubMsg
	}

	envHeader, err := json.Marshal(sentryEnvelopeHeader{
		EventID: eventID,
		SentAt:  nowStr,
	})
	if err != nil {
		return nil, wrapError(ErrorCodeStorage, "marshal sentry envelope header", err)
	}
	itemHeader, err := json.Marshal(sentryItemHeader{
		Type:        "event",
		ContentType: "application/json",
	})
	if err != nil {
		return nil, wrapError(ErrorCodeStorage, "marshal sentry item header", err)
	}
	body, err := json.Marshal(sentryEventPayload{
		EventID:   eventID,
		Timestamp: event.CreatedAt,
		Platform:  "other",
		Level:     level,
		Release:   f.scrubber.ScrubText(event.AppVersion, MaxVersionBytes, false),
		Logger:    "aura.client." + event.ClientPlatform,
		Message:   sentryMessage{Formatted: formatted},
		Tags: map[string]string{
			"client_platform": event.ClientPlatform,
			"kind":            event.Kind,
			"component":       f.scrubber.ScrubText(group.Component, MaxComponentBytes, false),
			"error_code":      f.scrubber.ScrubText(event.ErrorCode, MaxErrorCodeBytes, false),
			"group_id":        group.ID,
		},
		Fingerprint: []string{group.Fingerprint},
		Extra: map[string]any{
			"route_or_screen": scrubRoute,
			"stack_trace":     scrubStack,
			"http_status":     event.HTTPStatus,
			"operation_id":    f.scrubber.ScrubText(event.OperationID, MaxOperationIDBytes, false),
			"os_version":      f.scrubber.ScrubText(event.OSVersion, MaxVersionBytes, false),
		},
		Breadcrumbs: sentryBreadcrumbs{Values: scrubBreadcrumbs},
	})
	if err != nil {
		return nil, wrapError(ErrorCodeStorage, "marshal sentry event payload", err)
	}

	var buf bytes.Buffer
	buf.Grow(len(envHeader) + len(itemHeader) + len(body) + 3)
	buf.Write(envHeader)
	buf.WriteByte('\n')
	buf.Write(itemHeader)
	buf.WriteByte('\n')
	buf.Write(body)
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}
