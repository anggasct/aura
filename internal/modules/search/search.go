package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

const (
	userAgent = "Aura (+https://github.com/anggasct/aura)"

	detailBlocked       = "search provider blocked the request"
	detailNoReadable    = "search provider returned no readable results"
	detailUnreadable    = "search provider returned an unreadable response"
	detailEnginesFailed = "search engines did not respond"
	detailRequestFailed = "search provider request failed"
	detailRefused       = "search provider refused the request"
	detailRejected      = "search provider rejected the query"
	detailRateLimited   = "search provider rate or usage limit reached"
)

type TelemetryRecorder interface {
	RecordSearchRequest(ctx context.Context, provider, outcome, fallbackCount string)
	RecordSearchAttempt(ctx context.Context, provider, outcome string, duration time.Duration)
}

type ProviderOptions struct {
	Provider             string
	CredentialRef        secret.Ref
	Endpoint             string
	LoopbackAuthority    string
	AllowPrivateEndpoint bool
	Timeout              time.Duration

	client *http.Client
}

type Options struct {
	Provider             string
	CredentialRef        secret.Ref
	Endpoint             string
	LoopbackAuthority    string
	AllowPrivateEndpoint bool
	Providers            []ProviderOptions
	Circuit              *CircuitConfig
	Timeout              time.Duration
	MaxResults           int
	MaxBodyBytes         int64
	Resolver             egress.Resolver
	Logger               *slog.Logger
	Telemetry            TelemetryRecorder
	Now                  func() time.Time

	client *http.Client
}

type provider interface {
	newRequest(ctx context.Context, query string, limit int, credential string) (*http.Request, error)
	parse(body []byte) ([]searchResult, error)
}

type credentialMode int

const (
	credentialNever credentialMode = iota
	credentialRequired
	credentialOptional
)

type arguments struct {
	Query      string `json:"query"`
	MaxResults int    `json:"max_results"`
}

type result struct {
	Results []searchResult `json:"results"`
}

type searchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

type providerSlot struct {
	index          int
	name           string
	impl           provider
	credentialMode credentialMode
	credentialRef  secret.Ref
	timeout        time.Duration
	client         *http.Client
	breaker        *resilience.Supervisor
}

type searcher struct {
	slots        []providerSlot
	timeout      time.Duration
	maxResults   int
	maxBodyBytes int64
	logger       *slog.Logger
	telemetry    TelemetryRecorder
	now          func() time.Time
}

func NewAdapter(options *Options) (toolbroker.Adapter, error) {
	if options == nil {
		return nil, errors.New("search: options must not be nil")
	}
	if options.Timeout <= 0 {
		return nil, errors.New("search: timeout must be positive")
	}
	if options.MaxResults < 1 || options.MaxResults > 20 {
		return nil, errors.New("search: max results must be between 1 and 20")
	}
	if options.MaxBodyBytes <= 0 {
		return nil, errors.New("search: body limit must be positive")
	}

	entries := options.Providers
	if len(entries) == 0 {
		entries = []ProviderOptions{{
			Provider:             options.Provider,
			CredentialRef:        options.CredentialRef,
			Endpoint:             options.Endpoint,
			LoopbackAuthority:    options.LoopbackAuthority,
			AllowPrivateEndpoint: options.AllowPrivateEndpoint,
			client:               options.client,
		}}
	}
	if len(entries) > MaxProviders {
		return nil, fmt.Errorf("search: at most %d providers are supported", MaxProviders)
	}

	circuitCfg := DefaultCircuitConfig()
	if options.Circuit != nil {
		if err := options.Circuit.Validate(); err != nil {
			return nil, fmt.Errorf("search: invalid circuit config: %w", err)
		}
		circuitCfg = *options.Circuit
	}
	resCfg := resilience.DefaultCircuitConfig()
	resCfg.FailureThreshold = circuitCfg.FailureThreshold
	resCfg.OpenDuration = circuitCfg.OpenDuration
	resCfg.MaxOpenDuration = circuitCfg.MaxOpenDuration

	nowFn := options.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	logger := options.Logger
	if logger == nil {
		logger = slog.Default()
	}

	slots := make([]providerSlot, 0, len(entries))
	for i := range entries {
		entry := entries[i]
		selected, mode, err := selectProvider(&entry)
		if err != nil {
			return nil, err
		}
		client, err := buildSlotClient(&entry, options.Resolver)
		if err != nil {
			return nil, err
		}
		slotTimeout := entry.Timeout
		if slotTimeout <= 0 {
			if len(entries) > 1 {
				slotTimeout = min(DefaultProviderTimeout, options.Timeout)
			} else {
				slotTimeout = options.Timeout
			}
		}
		breaker := resilience.NewSupervisor(
			resilience.DependencySearch,
			fmt.Sprintf("%d:%s", i, entry.Provider),
			resCfg,
			nowFn,
			nil,
		)
		slots = append(slots, providerSlot{
			index:          i,
			name:           entry.Provider,
			impl:           selected,
			credentialMode: mode,
			credentialRef:  entry.CredentialRef,
			timeout:        slotTimeout,
			client:         client,
			breaker:        breaker,
		})
	}

	instance := &searcher{
		slots:        slots,
		timeout:      options.Timeout,
		maxResults:   options.MaxResults,
		maxBodyBytes: options.MaxBodyBytes,
		logger:       logger,
		telemetry:    options.Telemetry,
		now:          nowFn,
	}
	return instance.run, nil
}

func selectProvider(entry *ProviderOptions) (provider, credentialMode, error) {
	switch entry.Provider {
	case ProviderDuckDuckGo:
		if !entry.CredentialRef.IsZero() {
			return nil, credentialNever, errors.New("search: provider duckduckgo does not take a credential")
		}
		if entry.AllowPrivateEndpoint {
			return nil, credentialNever, errors.New("search: provider duckduckgo does not accept private endpoints")
		}
		return duckDuckGo{}, credentialNever, rejectEndpoint(entry)
	case ProviderBrave:
		if entry.AllowPrivateEndpoint {
			return nil, credentialNever, errors.New("search: provider brave does not accept private endpoints")
		}
		return brave{}, credentialRequired, rejectEndpoint(entry)
	case ProviderTavily:
		if entry.AllowPrivateEndpoint {
			return nil, credentialNever, errors.New("search: provider tavily does not accept private endpoints")
		}
		return tavily{}, credentialRequired, rejectEndpoint(entry)
	case ProviderSearXNG:
		if entry.Endpoint == "" {
			return nil, credentialNever, errors.New("search: provider searxng requires an endpoint")
		}
		return searXNG{endpoint: entry.Endpoint}, credentialOptional, nil
	}
	return nil, credentialNever, errors.New("search: unsupported provider")
}

func rejectEndpoint(entry *ProviderOptions) error {
	if entry.Endpoint != "" || entry.LoopbackAuthority != "" {
		return fmt.Errorf("search: provider %s does not accept an endpoint", entry.Provider)
	}
	return nil
}

func refuseRedirect(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}

func buildClient(options *Options) (*http.Client, error) {
	entry := ProviderOptions{
		Provider:             options.Provider,
		CredentialRef:        options.CredentialRef,
		Endpoint:             options.Endpoint,
		LoopbackAuthority:    options.LoopbackAuthority,
		AllowPrivateEndpoint: options.AllowPrivateEndpoint,
		client:               options.client,
	}
	return buildSlotClient(&entry, options.Resolver)
}

func buildSlotClient(entry *ProviderOptions, resolver egress.Resolver) (*http.Client, error) {
	var client *http.Client
	switch {
	case entry.client != nil:
		copied := *entry.client
		client = &copied
	case entry.AllowPrivateEndpoint:
		parsed, err := egress.ParsePrivateServiceEndpoint(entry.Endpoint)
		if err != nil {
			return nil, fmt.Errorf("search: private endpoint: %w", err)
		}
		privateClient, err := egress.NewPrivateServiceClient(parsed, resolver)
		if err != nil {
			return nil, fmt.Errorf("search: private service client: %w", err)
		}
		client = privateClient
	case entry.LoopbackAuthority != "":
		if err := validateLoopbackEndpoint(entry.Endpoint, entry.LoopbackAuthority); err != nil {
			return nil, err
		}
		loopback, err := egress.NewLoopbackClient(entry.LoopbackAuthority)
		if err != nil {
			return nil, fmt.Errorf("search: loopback client: %w", err)
		}
		client = loopback
	default:
		if entry.Endpoint != "" {
			if err := egress.ValidateDestinationShape(entry.Endpoint); err != nil {
				return nil, fmt.Errorf("search: endpoint is not a permitted destination: %w", err)
			}
		}
		client = egress.NewAPIClient(resolver)
	}
	client.CheckRedirect = refuseRedirect
	return client, nil
}

func validateLoopbackEndpoint(raw, authority string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" || parsed.Host != authority || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return errors.New("search: loopback endpoint must be an http URL on the loopback authority without credentials, query or fragment")
	}
	return nil
}

func (s *searcher) run(ctx context.Context, request *toolbroker.ToolRequest, constraints approval.Constraints) (toolbroker.ToolResult, error) {
	if request == nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "request must not be nil")
	}
	var args arguments
	if err := json.Unmarshal(request.Arguments, &args); err != nil || strings.TrimSpace(args.Query) == "" {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "query must be a non-empty string")
	}
	topN := s.maxResults
	if args.MaxResults > 0 && args.MaxResults < topN {
		topN = args.MaxResults
	}

	overallTimeout := s.timeout
	if constraints.Timeout > 0 && constraints.Timeout < overallTimeout {
		overallTimeout = constraints.Timeout
	}
	runCtx, cancel := context.WithTimeout(ctx, overallTimeout)
	defer cancel()
	if !request.Deadline.IsZero() {
		deadlineCtx, deadlineCancel := context.WithDeadline(runCtx, request.Deadline)
		defer deadlineCancel()
		runCtx = deadlineCtx
	}

	vault := secret.New()
	fallbackCount := 0
	circuitOpenCount := 0
	var lastErr error

	for i := range s.slots {
		slot := &s.slots[i]
		if ctx.Err() != nil {
			s.recordRequest(ctx, "none", contextOutcome(ctx.Err()), fallbackBucket(fallbackCount))
			return toolbroker.ToolResult{}, transportError(ctx.Err())
		}
		if runCtx.Err() != nil {
			s.recordRequest(ctx, "none", "timeout", fallbackBucket(fallbackCount))
			if len(s.slots) == 1 {
				if lastErr != nil {
					return toolbroker.ToolResult{}, lastErr
				}
				return toolbroker.ToolResult{}, context.DeadlineExceeded
			}
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "all configured search providers failed")
		}

		permit, err := slot.breaker.AllowCall()
		if err != nil {
			circuitOpenCount++
			s.recordAttempt(ctx, slot.name, "circuit_open", 0)
			s.logger.WarnContext(ctx, "web search provider skipped",
				"component", "search",
				"provider", slot.name,
				"reason", "circuit_open",
				"slot_index", slot.index,
			)
			if len(s.slots) == 1 {
				lastErr = toolbroker.Errorf(toolbroker.ResultExecutionFailed, "search provider circuit is open")
			}
			fallbackCount++
			continue
		}

		start := s.now()
		credential, credErr := slot.resolveCredential()
		if credErr != nil {
			elapsed := s.elapsed(start)
			permit.Complete(resilience.ProbeFailure, "credential_unavailable")
			s.recordAttempt(ctx, slot.name, "credential_unavailable", elapsed)
			s.logger.WarnContext(ctx, "web search provider failed",
				"component", "search",
				"provider", slot.name,
				"reason", "credential_unavailable",
				"slot_index", slot.index,
				"latency_ms", elapsed.Milliseconds(),
			)
			lastErr = toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "search credential is unavailable")
			fallbackCount++
			continue
		}
		if credential != "" {
			vault.Set(fmt.Sprintf("provider_%d", slot.index), credential)
		}

		attemptCtx, attemptCancel := context.WithTimeout(runCtx, slot.timeout)
		parsed, attemptErr := s.executeSlot(attemptCtx, slot, args.Query, topN, credential)
		attemptCancel()
		elapsed := s.elapsed(start)

		if attemptErr == nil {
			permit.Complete(resilience.ProbeSuccess, "")
			s.recordAttempt(ctx, slot.name, "ok", elapsed)
			s.seedVaultWithConfiguredSecrets(vault)
			results := make([]searchResult, 0, min(topN, len(parsed)))
			for _, item := range parsed {
				if len(results) == topN {
					break
				}
				if item.URL == "" {
					continue
				}
				results = append(results, searchResult{
					Title:   secret.RedactSensitive(vault.Redact(item.Title), nil),
					URL:     secret.RedactSensitive(vault.Redact(item.URL), nil),
					Snippet: secret.RedactSensitive(vault.Redact(item.Snippet), nil),
				})
			}
			encoded, err := json.Marshal(result{Results: results})
			if err != nil {
				return toolbroker.ToolResult{}, fmt.Errorf("search: encode result: %w", err)
			}
			reqOutcome := "ok"
			if fallbackCount > 0 {
				reqOutcome = "fallback_ok"
			}
			s.recordRequest(ctx, slot.name, reqOutcome, fallbackBucket(fallbackCount))
			s.logger.InfoContext(ctx, "web search completed",
				"component", "search",
				"provider", slot.name,
				"status", reqOutcome,
				"fallback_count", fallbackCount,
				"latency_ms", elapsed.Milliseconds(),
			)
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: encoded}, nil
		}

		if ctx.Err() != nil {
			permit.Complete(resilience.ProbeNeutral, "")
			outcome := contextOutcome(ctx.Err())
			s.recordAttempt(ctx, slot.name, outcome, elapsed)
			s.recordRequest(ctx, "none", outcome, fallbackBucket(fallbackCount))
			return toolbroker.ToolResult{}, transportError(ctx.Err())
		}

		if isNonFailoverRejection(attemptErr) {
			permit.Complete(resilience.ProbeNeutral, "")
			s.recordAttempt(ctx, slot.name, "rejected", elapsed)
			s.recordRequest(ctx, slot.name, "rejected", fallbackBucket(fallbackCount))
			return toolbroker.ToolResult{}, attemptErr
		}

		reason := classifyFailureReason(attemptErr)
		permit.Complete(resilience.ProbeFailure, reason)
		s.recordAttempt(ctx, slot.name, reason, elapsed)
		s.logger.WarnContext(ctx, "web search provider failed",
			"component", "search",
			"provider", slot.name,
			"reason", reason,
			"slot_index", slot.index,
			"latency_ms", elapsed.Milliseconds(),
		)
		lastErr = attemptErr
		fallbackCount++
	}

	reqOutcome := "failed"
	if circuitOpenCount == len(s.slots) {
		reqOutcome = "circuit_open"
	}
	s.recordRequest(ctx, "none", reqOutcome, fallbackBucket(fallbackCount))
	if len(s.slots) == 1 {
		return toolbroker.ToolResult{}, lastErr
	}
	return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "all configured search providers failed")
}

func (s *searcher) executeSlot(ctx context.Context, slot *providerSlot, query string, topN int, credential string) ([]searchResult, error) {
	httpRequest, err := slot.impl.newRequest(ctx, query, topN, credential)
	if err != nil {
		return nil, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "build search request")
	}
	response, err := slot.client.Do(httpRequest)
	if err != nil {
		return nil, transportError(err)
	}
	defer func() { _ = response.Body.Close() }()
	if err := statusError(response.StatusCode); err != nil {
		return nil, err
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, s.maxBodyBytes+1))
	if err != nil {
		return nil, transportError(err)
	}
	if int64(len(body)) > s.maxBodyBytes {
		return nil, classifiedFailure("response_too_large", toolbroker.Errorf(toolbroker.ResultExecutionFailed, "search provider response exceeds limit"))
	}
	return slot.impl.parse(body)
}

func (s *searcher) seedVaultWithConfiguredSecrets(vault *secret.Vault) {
	for i := range s.slots {
		slot := &s.slots[i]
		if slot.credentialRef.IsZero() {
			continue
		}
		if value, err := slot.credentialRef.Reference().Resolve(); err == nil && strings.TrimSpace(value) != "" {
			vault.Set(fmt.Sprintf("configured_%d", slot.index), value)
		}
	}
}

func (s *searcher) elapsed(start time.Time) time.Duration {
	d := s.now().Sub(start)
	if d < 0 {
		return 0
	}
	return d
}

func (s *searcher) recordRequest(ctx context.Context, provider, outcome, fallbackCount string) {
	if s.telemetry != nil {
		s.telemetry.RecordSearchRequest(ctx, provider, outcome, fallbackCount)
	}
}

func (s *searcher) recordAttempt(ctx context.Context, provider, outcome string, duration time.Duration) {
	if s.telemetry != nil {
		s.telemetry.RecordSearchAttempt(ctx, provider, outcome, duration)
	}
}

func (slot *providerSlot) resolveCredential() (string, error) {
	if slot.credentialMode == credentialNever {
		return "", nil
	}
	if slot.credentialRef.IsZero() {
		if slot.credentialMode == credentialOptional {
			return "", nil
		}
		return "", errors.New("credential reference is empty")
	}
	value, err := slot.credentialRef.Reference().Resolve()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(value) == "" {
		return "", errors.New("credential is empty")
	}
	return value, nil
}

func fallbackBucket(count int) string {
	switch {
	case count <= 0:
		return "0"
	case count == 1:
		return "1"
	case count == 2:
		return "2"
	default:
		return "3+"
	}
}

func contextOutcome(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "canceled"
}

func isNonFailoverRejection(err error) bool {
	var statusErr *httpStatusFault
	if errors.As(err, &statusErr) {
		return statusErr.status == http.StatusBadRequest || statusErr.status == http.StatusUnprocessableEntity
	}
	return fault.HasCode(err, toolbroker.ResultInvalidArgument)
}

func classifyFailureReason(err error) string {
	var classified *classifiedError
	if errors.As(err, &classified) {
		return classified.reason
	}
	if fault.HasCode(err, egress.ErrorCodeEgressDenied) {
		return "egress_denied"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var statusErr *httpStatusFault
	if errors.As(err, &statusErr) {
		switch {
		case statusErr.status == http.StatusTooManyRequests || statusErr.status == 432 || statusErr.status == 433:
			return "rate_limited"
		case statusErr.status == http.StatusUnauthorized || statusErr.status == http.StatusForbidden:
			return "auth_refused"
		case statusErr.status == http.StatusRequestTimeout || statusErr.status == http.StatusTooEarly:
			return "timeout"
		case statusErr.status >= 500:
			return "upstream_5xx"
		default:
			return "http_error"
		}
	}
	return "transport_error"
}

type classifiedError struct {
	reason string
	err    error
}

func (e *classifiedError) Error() string {
	return e.err.Error()
}

func (e *classifiedError) Unwrap() error {
	return e.err
}

func classifiedFailure(reason string, err error) error {
	return &classifiedError{reason: reason, err: err}
}

func transportError(err error) error {
	var denied *fault.Error[egress.ErrorCode]
	if errors.As(err, &denied) {
		return denied
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	case errors.Is(err, context.Canceled):
		return context.Canceled
	}
	return toolbroker.Errorf(toolbroker.ResultExecutionFailed, detailRequestFailed)
}

type httpStatusFault struct {
	status int
	err    error
}

func (e *httpStatusFault) Error() string {
	return e.err.Error()
}

func (e *httpStatusFault) Unwrap() error {
	return e.err
}

func (e *httpStatusFault) HTTPStatusCode() int {
	return e.status
}

func statusError(status int) error {
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return &httpStatusFault{status: status, err: toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, detailRefused)}
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		return &httpStatusFault{status: status, err: toolbroker.Errorf(toolbroker.ResultInvalidArgument, detailRejected)}
	case status == http.StatusTooManyRequests || status == 432 || status == 433:
		return &httpStatusFault{status: status, err: toolbroker.Errorf(toolbroker.ResultExecutionFailed, detailRateLimited)}
	}
	return &httpStatusFault{status: status, err: toolbroker.Errorf(toolbroker.ResultExecutionFailed, "search provider returned status %d", status)}
}

func newProviderRequest(ctx context.Context, method, target string, body io.Reader, accept string) (*http.Request, error) {
	request, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, fmt.Errorf("search: build request: %w", err)
	}
	request.Header.Set("Accept", accept)
	request.Header.Set("User-Agent", userAgent)
	return request, nil
}

func unreadableResponse() error {
	return classifiedFailure("unreadable", toolbroker.Errorf(toolbroker.ResultExecutionFailed, detailUnreadable))
}
