package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	webhookHeaderTimeout = 5 * time.Second
	webhookReadTimeout   = 30 * time.Second
	webhookIdleTimeout   = time.Minute
	webhookCancelGrace   = 5 * time.Second
	webhookMaxInflight   = 16
)

func (a *Adapter) httpLoop(ctx context.Context) {
	attempt := 0
	for {
		if ctx.Err() != nil {
			return
		}
		err := a.refreshIdentity(ctx)
		if err == nil {
			a.markLive()
			break
		}
		if ctx.Err() != nil {
			return
		}
		a.markDegraded(classifySocketFault(err))
		a.logger.WarnContext(ctx, "slack http identity check failed", "component", "slack", "instance", a.cfg.Instance, "error", err)
		if !a.sleep(ctx, a.backoffDelay(attempt)) {
			return
		}
		attempt++
	}
	<-ctx.Done()
}

func (a *Adapter) serveWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.Method != http.MethodPost {
		a.rejectHTTP(ctx, w, http.StatusMethodNotAllowed, "method")
		return
	}
	if strings.TrimSpace(r.Header.Get("Content-Encoding")) != "" {
		a.rejectHTTP(ctx, w, http.StatusUnsupportedMediaType, "content_encoding")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || (mediaType != "application/json" && mediaType != "application/x-www-form-urlencoded") {
		a.rejectHTTP(ctx, w, http.StatusUnsupportedMediaType, "content_type")
		return
	}
	secretValue, ok := a.signingSecret()
	if !ok {
		a.rejectHTTP(ctx, w, http.StatusServiceUnavailable, "signing_secret_unavailable")
		return
	}
	select {
	case a.webhookSlots <- struct{}{}:
		defer func() { <-a.webhookSlots }()
	default:
		a.rejectHTTP(ctx, w, http.StatusServiceUnavailable, "busy")
		return
	}
	limit := a.cfg.MaxBodyBytes
	if r.ContentLength > limit {
		a.rejectHTTP(ctx, w, http.StatusRequestEntityTooLarge, "body_too_large")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			a.rejectHTTP(ctx, w, http.StatusRequestEntityTooLarge, "body_too_large")
			return
		}
		a.rejectHTTP(ctx, w, http.StatusBadRequest, "body_unreadable")
		return
	}
	if err := VerifyRequestSignature(r.Header, raw, secretValue, a.now()); err != nil {
		a.rejectHTTP(ctx, w, http.StatusUnauthorized, "signature_invalid")
		return
	}
	if retryNum := strings.TrimSpace(r.Header.Get(headerRetryNum)); retryNum != "" {
		a.logger.InfoContext(ctx, "slack http retry received", "component", "slack", "instance", a.cfg.Instance, "retry_num", retryNum, "retry_reason", strings.TrimSpace(r.Header.Get(headerRetryReason)))
	}
	if mediaType == "application/x-www-form-urlencoded" {
		a.serveInteractiveHTTP(ctx, w, raw)
		return
	}
	a.serveEventsAPIHTTP(ctx, w, raw)
}

func (a *Adapter) serveEventsAPIHTTP(ctx context.Context, w http.ResponseWriter, raw []byte) {
	var header httpEventHeader
	if err := decodeStrictJSON(raw, &header); err != nil {
		a.rejectHTTP(ctx, w, http.StatusBadRequest, "malformed_json")
		return
	}
	switch header.Type {
	case "url_verification":
		if strings.TrimSpace(header.Challenge) == "" {
			a.rejectHTTP(ctx, w, http.StatusBadRequest, "missing_challenge")
			return
		}
		respBody, err := json.Marshal(map[string]string{"challenge": header.Challenge})
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(respBody)
		return
	case "event_callback":
		var cb eventCallback
		if err := decodeStrictJSON(raw, &cb); err != nil {
			a.rejectHTTP(ctx, w, http.StatusBadRequest, "malformed_event")
			return
		}
		if err := a.handleEventCallback(ctx, &cb); err != nil {
			a.logger.WarnContext(ctx, "slack http event handling failed", "component", "slack", "instance", a.cfg.Instance, "error", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	default:
		a.rejectHTTP(ctx, w, http.StatusBadRequest, "unsupported_type")
	}
}

func (a *Adapter) serveInteractiveHTTP(ctx context.Context, w http.ResponseWriter, raw []byte) {
	values, err := url.ParseQuery(string(raw))
	if err != nil {
		a.rejectHTTP(ctx, w, http.StatusBadRequest, "malformed_form")
		return
	}
	payloadRaw := values.Get("payload")
	if strings.TrimSpace(payloadRaw) == "" {
		a.rejectHTTP(ctx, w, http.StatusBadRequest, "missing_payload")
		return
	}
	var payload interactivePayload
	if err := decodeStrictJSON([]byte(payloadRaw), &payload); err != nil {
		a.rejectHTTP(ctx, w, http.StatusBadRequest, "malformed_interactive")
		return
	}
	if err := a.handleInteractive(ctx, &payload); err != nil {
		switch {
		case fault.HasCode(err, ErrorCodeUnauthorized):
			a.rejectHTTP(ctx, w, http.StatusForbidden, "unauthorized")
		case fault.HasCode(err, ErrorCodeApprovalRejected):
			a.rejectHTTP(ctx, w, http.StatusConflict, "approval_rejected")
		case fault.HasCode(err, ErrorCodeProtocolInvalid):
			a.rejectHTTP(ctx, w, http.StatusBadRequest, "protocol_invalid")
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
		return
	}
	w.WriteHeader(http.StatusOK)
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	return nil
}

func (a *Adapter) rejectHTTP(ctx context.Context, w http.ResponseWriter, status int, reason string) {
	a.logger.WarnContext(ctx, "slack http request rejected", "component", "slack", "instance", a.cfg.Instance, "reason", reason, "status", status)
	switch status {
	case http.StatusMethodNotAllowed:
		w.Header().Set("Allow", http.MethodPost)
	case http.StatusServiceUnavailable:
		w.Header().Set("Retry-After", "1")
	}
	w.WriteHeader(status)
}

type WebhookHandler struct {
	route    string
	adapter  *Adapter
	mu       sync.Mutex
	draining bool
	inflight sync.WaitGroup
}

func NewWebhookHandler(adapter *Adapter) (*WebhookHandler, error) {
	if adapter == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "slack adapter must not be nil")
	}
	if !adapter.cfg.HTTPMode() {
		return nil, fault.New(ErrorCodeInvalidArgument, "slack adapter is not configured for http mode")
	}
	return &WebhookHandler{
		route:   adapter.cfg.WebhookRoute,
		adapter: adapter,
	}, nil
}

func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != h.route {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !h.enter() {
		h.adapter.rejectHTTP(r.Context(), w, http.StatusServiceUnavailable, "draining")
		return
	}
	defer h.inflight.Done()
	h.adapter.serveWebhook(w, r)
}

func (h *WebhookHandler) enter() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.draining {
		return false
	}
	h.inflight.Add(1)
	return true
}

func (h *WebhookHandler) drain() {
	h.mu.Lock()
	h.draining = true
	h.mu.Unlock()
	h.inflight.Wait()
}

type WebhookServer struct {
	handler *WebhookHandler
	listen  string
	grace   time.Duration
}

func NewWebhookServer(handler *WebhookHandler, listen string, grace time.Duration) (*WebhookServer, error) {
	if handler == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "webhook handler must not be nil")
	}
	if listen == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "webhook listen address must not be empty")
	}
	if grace <= 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "webhook shutdown grace must be positive")
	}
	return &WebhookServer{handler: handler, listen: listen, grace: grace}, nil
}

func (s *WebhookServer) Name() string { return "slack-webhook" }

func (s *WebhookServer) Start(ctx context.Context) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", s.listen)
	if err != nil {
		return fault.Wrap(ErrorCodeConnectionFailed, "slack webhook listener is not bindable", err)
	}
	return s.Serve(ctx, listener)
}

func (s *WebhookServer) Serve(ctx context.Context, listener net.Listener) error {
	deliveries, cancelDeliveries := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelDeliveries()
	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: webhookHeaderTimeout,
		ReadTimeout:       webhookReadTimeout,
		IdleTimeout:       webhookIdleTimeout,
		BaseContext:       func(net.Listener) context.Context { return deliveries },
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(listener) }()
	var serveErr error
	select {
	case serveErr = <-served:
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.grace)
	defer cancel()
	shutdownErr := srv.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		cancelDeliveries()
		cancelCtx, cancelGrace := context.WithTimeout(context.WithoutCancel(ctx), webhookCancelGrace)
		defer cancelGrace()
		if srv.Shutdown(cancelCtx) != nil {
			_ = srv.Close()
		}
	}
	if serveErr == nil {
		serveErr = <-served
	}
	s.handler.drain()
	switch {
	case shutdownErr != nil:
		return fault.Wrap(ErrorCodeConnectionFailed, "slack webhook listener did not drain in time", shutdownErr)
	case serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed):
		return fault.Wrap(ErrorCodeConnectionFailed, "slack webhook listener stopped", serveErr)
	default:
		return nil
	}
}
