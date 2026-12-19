package omniws

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/vision"
	"github.com/coder/websocket"
)

const (
	DefaultConnectTimeout         = 10 * time.Second
	DefaultReconnectMaxAttempts   = 3
	DefaultReconnectBackoffBase   = 500 * time.Millisecond
	DefaultCircuitBreakerFailures = 5
	DefaultCircuitBreakerCooldown = 60 * time.Second

	wsReadLimitBytes = 2 * 1024 * 1024
	eventQueueSize   = 128
)

type Config struct {
	Profile                string
	EndpointURL            string
	Model                  string
	APIKeyRef              secret.Ref
	ConnectTimeout         time.Duration
	ReconnectMaxAttempts   int
	ReconnectBackoffBase   time.Duration
	CircuitBreakerFailures int
	CircuitBreakerCooldown time.Duration
	AllowLoopback          bool
	Resolver               egress.Resolver
	HTTPClient             *http.Client
	MaxVisionBytes         int64
	MaxVisionDim           int
	Now                    func() time.Time
	Logger                 *slog.Logger
}

type circuitBreaker struct {
	mu           sync.Mutex
	maxFailures  int
	cooldown     time.Duration
	now          func() time.Time
	failures     int
	openedAt     time.Time
	state        string
	halfOpenUsed bool
}

func newCircuitBreaker(maxFailures int, cooldown time.Duration, now func() time.Time) *circuitBreaker {
	if maxFailures <= 0 {
		maxFailures = DefaultCircuitBreakerFailures
	}
	if cooldown <= 0 {
		cooldown = DefaultCircuitBreakerCooldown
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &circuitBreaker{
		maxFailures: maxFailures,
		cooldown:    cooldown,
		now:         now,
		state:       "closed",
	}
}

func (cb *circuitBreaker) Allow() error {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	switch cb.state {
	case "open":
		if cb.now().Sub(cb.openedAt) >= cb.cooldown {
			cb.state = "half_open"
			cb.halfOpenUsed = true
			return nil
		}
		return multimodal.Errorf(multimodal.ErrorCodeCircuitOpen, "multimodal omni_ws circuit breaker is open")
	case "half_open":
		if cb.halfOpenUsed {
			return multimodal.Errorf(multimodal.ErrorCodeCircuitOpen, "multimodal omni_ws circuit breaker probe in flight")
		}
		cb.halfOpenUsed = true
		return nil
	default:
		return nil
	}
}

func (cb *circuitBreaker) RecordSuccess() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.failures = 0
	cb.state = "closed"
	cb.halfOpenUsed = false
	cb.openedAt = time.Time{}
}

func (cb *circuitBreaker) RecordFailure() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.failures++
	if cb.state == "half_open" || cb.failures >= cb.maxFailures {
		cb.state = "open"
		cb.openedAt = cb.now()
		cb.halfOpenUsed = false
	}
}

func (cb *circuitBreaker) State() string {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.state
}

type Adapter struct {
	profile              string
	endpointURL          string
	model                string
	apiKeyRef            secret.Ref
	connectTimeout       time.Duration
	reconnectMaxAttempts int
	reconnectBackoffBase time.Duration
	allowLoopback        bool
	resolver             egress.Resolver
	httpClient           *http.Client
	maxVisionBytes       int64
	maxVisionDim         int
	breaker              *circuitBreaker
	logger               *slog.Logger
}

var _ multimodal.RealtimeMultimodalPort = (*Adapter)(nil)

func New(cfg *Config) (*Adapter, error) {
	if cfg == nil {
		return nil, multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "omni_ws config must not be nil")
	}
	profile := cmp.Or(strings.TrimSpace(cfg.Profile), multimodal.AdapterGenericOmniWS)
	switch profile {
	case multimodal.AdapterOpenAIWS, multimodal.AdapterGeminiLive, multimodal.AdapterGenericOmniWS:
	default:
		return nil, multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "unsupported omni_ws profile %q", profile)
	}
	endpoint := strings.TrimSpace(cfg.EndpointURL)
	if endpoint == "" {
		return nil, multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "omni_ws endpoint_url is required")
	}
	if _, err := normalizeEndpointForEgress(endpoint, cfg.AllowLoopback); err != nil {
		return nil, err
	}
	connectTimeout := cfg.ConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = DefaultConnectTimeout
	}
	reconnectMax := cfg.ReconnectMaxAttempts
	if reconnectMax < 0 {
		reconnectMax = DefaultReconnectMaxAttempts
	}
	backoff := cfg.ReconnectBackoffBase
	if backoff <= 0 {
		backoff = DefaultReconnectBackoffBase
	}
	maxBytes := cfg.MaxVisionBytes
	if maxBytes <= 0 {
		maxBytes = vision.DefaultLiveVisionMaxBytes
	}
	maxDim := cfg.MaxVisionDim
	if maxDim <= 0 {
		maxDim = vision.DefaultLiveVisionMaxDimension
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Adapter{
		profile:              profile,
		endpointURL:          endpoint,
		model:                strings.TrimSpace(cfg.Model),
		apiKeyRef:            cfg.APIKeyRef,
		connectTimeout:       connectTimeout,
		reconnectMaxAttempts: reconnectMax,
		reconnectBackoffBase: backoff,
		allowLoopback:        cfg.AllowLoopback,
		resolver:             cfg.Resolver,
		httpClient:           cfg.HTTPClient,
		maxVisionBytes:       maxBytes,
		maxVisionDim:         maxDim,
		breaker:              newCircuitBreaker(cfg.CircuitBreakerFailures, cfg.CircuitBreakerCooldown, cfg.Now),
		logger:               logger,
	}, nil
}

func (a *Adapter) Name() string {
	return a.profile
}

func (a *Adapter) CircuitState() string {
	return a.breaker.State()
}

func (a *Adapter) OpenSession(ctx context.Context, cfg *multimodal.SessionConfig) (multimodal.LiveSession, error) {
	if ctx == nil {
		return nil, multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg == nil {
		return nil, multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "session config must not be nil")
	}
	if err := a.breaker.Allow(); err != nil {
		return nil, err
	}

	if err := a.validateEndpoint(ctx); err != nil {
		a.breaker.RecordFailure()
		return nil, err
	}

	apiKey, err := a.resolveAPIKey()
	if err != nil {
		return nil, err
	}

	conn, dialErr := a.dialWithRetries(ctx, apiKey)
	if dialErr != nil {
		a.breaker.RecordFailure()
		return nil, dialErr
	}
	a.breaker.RecordSuccess()

	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s := &omniWSSession{
		adapter:      a,
		cfg:          *cfg,
		apiKey:       apiKey,
		conn:         conn,
		runCancel:    cancel,
		events:       make(chan multimodal.LiveEvent, eventQueueSize),
		generationID: 1,
	}
	s.wg.Add(1)
	go s.readLoop(runCtx)
	return s, nil
}

func (a *Adapter) validateEndpoint(ctx context.Context) error {
	normalized, err := normalizeEndpointForEgress(a.endpointURL, a.allowLoopback)
	if err != nil {
		return err
	}
	if normalized.isLoopback && a.allowLoopback {
		return nil
	}
	if _, err := egress.Validate(ctx, normalized.httpsURL, a.resolver); err != nil {
		return multimodal.Wrap(multimodal.ErrorCodeEgressDenied, "omni_ws endpoint failed egress validation", err)
	}
	return nil
}

type normalizedEndpoint struct {
	httpsURL   string
	isLoopback bool
}

func normalizeEndpointForEgress(raw string, allowLoopback bool) (normalizedEndpoint, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return normalizedEndpoint{}, multimodal.Errorf(multimodal.ErrorCodeEgressDenied, "invalid omni_ws endpoint url")
	}
	if u.User != nil {
		return normalizedEndpoint{}, multimodal.Errorf(multimodal.ErrorCodeEgressDenied, "credentials in omni_ws endpoint url are not allowed")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return normalizedEndpoint{}, multimodal.Errorf(multimodal.ErrorCodeEgressDenied, "query and fragment are not allowed in omni_ws endpoint url")
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return normalizedEndpoint{}, multimodal.Errorf(multimodal.ErrorCodeEgressDenied, "omni_ws endpoint url requires a host")
	}
	loopback := isLoopbackHost(host)
	switch u.Scheme {
	case "wss", "https":
	case "ws", "http":
		if !allowLoopback || !loopback {
			return normalizedEndpoint{}, multimodal.Errorf(multimodal.ErrorCodeEgressDenied, "omni_ws endpoint requires wss:// scheme")
		}
	default:
		return normalizedEndpoint{}, multimodal.Errorf(multimodal.ErrorCodeEgressDenied, "omni_ws endpoint requires wss:// scheme")
	}
	cloned := *u
	cloned.Scheme = "https"
	return normalizedEndpoint{
		httpsURL:   cloned.String(),
		isLoopback: loopback,
	}, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (a *Adapter) resolveAPIKey() (string, error) {
	if a.apiKeyRef.IsZero() {
		return "", nil
	}
	val, err := a.apiKeyRef.Reference().Resolve()
	if err != nil {
		return "", multimodal.Wrap(multimodal.ErrorCodeSecretUnavailable, "failed to resolve omni_ws api_key_ref", err)
	}
	return val, nil
}

func (a *Adapter) buildHTTPClient() *http.Client {
	var baseTransport http.RoundTripper
	if a.httpClient != nil && a.httpClient.Transport != nil {
		baseTransport = a.httpClient.Transport
	} else {
		baseTransport = http.DefaultTransport
	}
	return &http.Client{
		Transport: baseTransport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return multimodal.Errorf(multimodal.ErrorCodeEgressDenied, "redirects are not allowed for omni_ws endpoints")
		},
	}
}

func (a *Adapter) dialOnce(ctx context.Context, apiKey string) (*websocket.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, a.connectTimeout)
	defer cancel()

	headers := http.Header{}
	if apiKey != "" {
		switch a.profile {
		case multimodal.AdapterGeminiLive:
			headers.Set("x-goog-api-key", apiKey)
		default:
			headers.Set("Authorization", "Bearer "+apiKey)
		}
	}
	conn, resp, err := websocket.Dial(dialCtx, a.endpointURL, &websocket.DialOptions{
		HTTPClient: a.buildHTTPClient(),
		HTTPHeader: headers,
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		if fault.HasCode(err, multimodal.ErrorCodeEgressDenied) {
			return nil, err
		}
		if resp != nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return nil, multimodal.Errorf(multimodal.ErrorCodeEgressDenied, "redirects are not allowed for omni_ws endpoints")
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, multimodal.Errorf(multimodal.ErrorCodeAdapterUnavailable, "omni_ws dial failed")
	}
	conn.SetReadLimit(wsReadLimitBytes)
	return conn, nil
}

func (a *Adapter) dialWithRetries(ctx context.Context, apiKey string) (*websocket.Conn, error) {
	attempts := a.reconnectMaxAttempts + 1
	var lastErr error
	for attempt := range attempts {
		conn, err := a.dialOnce(ctx, apiKey)
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if isNonRetryableDialError(err) || attempt == attempts-1 {
			return nil, err
		}
		delay := a.reconnectBackoffBase << min(attempt, 5)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, lastErr
}

func isNonRetryableDialError(err error) bool {
	return fault.HasCode(err, multimodal.ErrorCodeEgressDenied)
}

type omniWSSession struct {
	adapter   *Adapter
	cfg       multimodal.SessionConfig
	apiKey    string
	runCancel context.CancelFunc

	events chan multimodal.LiveEvent

	mu           sync.Mutex
	conn         *websocket.Conn
	closed       bool
	generationID uint64
	audioSeq     uint32
	writeMu      sync.Mutex
	closeOnce    sync.Once
	wg           sync.WaitGroup
}

type wireEnvelope struct {
	Type          string          `json:"type"`
	GenerationID  uint64          `json:"generation_id,omitempty"`
	Role          string          `json:"role,omitempty"`
	Text          string          `json:"text,omitempty"`
	Final         bool            `json:"final,omitempty"`
	AudioB64      string          `json:"audio_b64,omitempty"`
	SampleRate    int             `json:"sample_rate,omitempty"`
	Channels      int             `json:"channels,omitempty"`
	Seq           uint32          `json:"seq,omitempty"`
	EndOfSpeech   bool            `json:"end_of_utterance,omitempty"`
	ImageB64      string          `json:"image_b64,omitempty"`
	Width         int             `json:"width,omitempty"`
	Height        int             `json:"height,omitempty"`
	CallID        string          `json:"call_id,omitempty"`
	ToolName      string          `json:"tool_name,omitempty"`
	ArgumentsJSON json.RawMessage `json:"arguments_json,omitempty"`
	OutputJSON    json.RawMessage `json:"output_json,omitempty"`
	Error         string          `json:"error,omitempty"`
	Stale         bool            `json:"stale,omitempty"`
	Usage         *wireUsage      `json:"usage,omitempty"`
	Code          string          `json:"code,omitempty"`
	Message       string          `json:"message,omitempty"`
}

type wireUsage struct {
	InputTokens   int64 `json:"input_tokens,omitempty"`
	OutputTokens  int64 `json:"output_tokens,omitempty"`
	AudioSeconds  int64 `json:"audio_seconds,omitempty"`
	TTSCharacters int64 `json:"tts_characters,omitempty"`
	VisionFrames  int64 `json:"vision_frames,omitempty"`
}

func (s *omniWSSession) writeEnvelope(ctx context.Context, env *wireEnvelope) error {
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed || s.conn == nil {
		s.mu.Unlock()
		return multimodal.Errorf(multimodal.ErrorCodeSessionClosed, "multimodal session is closed")
	}
	conn := s.conn
	s.mu.Unlock()

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return conn.Write(ctx, websocket.MessageText, raw)
}

func (s *omniWSSession) SendAudio(ctx context.Context, frame multimodal.PCM16Frame) error {
	if ctx == nil {
		return multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.writeEnvelope(ctx, &wireEnvelope{
		Type:        "audio_in",
		AudioB64:    base64.StdEncoding.EncodeToString(frame.PCM16),
		SampleRate:  cmp.Or(frame.SampleRate, multimodal.DefaultSampleRate),
		Channels:    cmp.Or(frame.Channels, multimodal.DefaultChannels),
		Seq:         frame.Seq,
		EndOfSpeech: frame.EndOfUtterance,
	})
}

func (s *omniWSSession) SendVideoFrame(ctx context.Context, frame multimodal.BoundedJPEGFrame) error {
	if ctx == nil {
		return multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.cfg.VisionEnabled {
		return multimodal.Errorf(multimodal.ErrorCodeFrameInvalid, "vision is not enabled for this session")
	}
	sanitized, err := vision.ValidateEphemeralJPEG(ctx, frame.JPEG, s.adapter.maxVisionBytes, s.adapter.maxVisionDim)
	if err != nil {
		return multimodal.Wrap(multimodal.ErrorCodeFrameInvalid, "invalid live vision frame", err)
	}
	return s.writeEnvelope(ctx, &wireEnvelope{
		Type:     "video_in",
		ImageB64: base64.StdEncoding.EncodeToString(sanitized.JPEG),
		Width:    sanitized.Width,
		Height:   sanitized.Height,
		Seq:      frame.Seq,
	})
}

func (s *omniWSSession) SendToolResult(ctx context.Context, resp *multimodal.ToolResponse) error {
	if ctx == nil {
		return multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "context must not be nil")
	}
	if resp == nil {
		return multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "tool response must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.writeEnvelope(ctx, &wireEnvelope{
		Type:         "tool_result",
		CallID:       resp.CallID,
		GenerationID: resp.GenerationID,
		ToolName:     resp.ToolName,
		OutputJSON:   resp.OutputJSON,
		Error:        resp.Error,
		Stale:        resp.Stale,
	})
}

func (s *omniWSSession) Interrupt(ctx context.Context) (uint64, error) {
	if ctx == nil {
		return 0, multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, multimodal.Errorf(multimodal.ErrorCodeSessionClosed, "multimodal session is closed")
	}
	s.generationID++
	gen := s.generationID
	s.drainEventsLocked()
	s.mu.Unlock()

	_ = s.writeEnvelope(ctx, &wireEnvelope{
		Type:         "interrupt",
		GenerationID: gen,
	})
	return gen, nil
}

func (s *omniWSSession) Events() <-chan multimodal.LiveEvent {
	return s.events
}

func (s *omniWSSession) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		conn := s.conn
		s.conn = nil
		s.mu.Unlock()
		s.runCancel()
		if conn != nil {
			_ = conn.Close(websocket.StatusNormalClosure, "session_closed")
		}
		s.wg.Wait()
		close(s.events)
	})
	return nil
}

func (s *omniWSSession) drainEventsLocked() {
	for {
		select {
		case <-s.events:
		default:
			return
		}
	}
}

func (s *omniWSSession) readLoop(runCtx context.Context) {
	defer s.wg.Done()
	for {
		s.mu.Lock()
		conn := s.conn
		closed := s.closed
		s.mu.Unlock()
		if closed || conn == nil {
			return
		}
		_, data, err := conn.Read(runCtx)
		if err != nil {
			return
		}
		var env wireEnvelope
		if uErr := json.Unmarshal(data, &env); uErr != nil {
			continue
		}
		s.mu.Lock()
		gen := s.generationID
		s.mu.Unlock()
		if env.GenerationID > 0 && env.GenerationID < gen {
			continue
		}
		if ev, ok := s.decodeWireEvent(&env, gen); ok {
			select {
			case s.events <- ev:
			case <-runCtx.Done():
				return
			}
		}
	}
}

func (s *omniWSSession) decodeWireEvent(env *wireEnvelope, gen uint64) (multimodal.LiveEvent, bool) {
	evGen := gen
	if env.GenerationID > 0 {
		evGen = env.GenerationID
	}
	switch env.Type {
	case "transcript_delta":
		return multimodal.LiveEvent{
			Kind:         multimodal.LiveEventTranscriptDelta,
			GenerationID: evGen,
			Role:         cmp.Or(env.Role, "assistant"),
			Text:         env.Text,
			Final:        env.Final,
		}, true
	case "audio_out":
		pcm, err := base64.StdEncoding.DecodeString(env.AudioB64)
		if err != nil {
			return multimodal.LiveEvent{}, false
		}
		s.mu.Lock()
		s.audioSeq++
		seq := env.Seq
		if seq == 0 {
			seq = s.audioSeq
		}
		s.mu.Unlock()
		return multimodal.LiveEvent{
			Kind:         multimodal.LiveEventAudioOut,
			GenerationID: evGen,
			Audio: &multimodal.PCM16Frame{
				PCM16:      pcm,
				SampleRate: cmp.Or(env.SampleRate, multimodal.DefaultSampleRate),
				Channels:   cmp.Or(env.Channels, multimodal.DefaultChannels),
				Seq:        seq,
			},
		}, true
	case "tool_dispatch":
		return multimodal.LiveEvent{
			Kind:         multimodal.LiveEventToolDispatch,
			GenerationID: evGen,
			ToolDispatch: &multimodal.ToolDispatchEvent{
				CallID:        env.CallID,
				GenerationID:  evGen,
				ToolName:      env.ToolName,
				ArgumentsJSON: env.ArgumentsJSON,
			},
		}, true
	case "turn_complete":
		return multimodal.LiveEvent{
			Kind:         multimodal.LiveEventTurnComplete,
			GenerationID: evGen,
		}, true
	case "usage_delta":
		if env.Usage == nil {
			return multimodal.LiveEvent{}, false
		}
		return multimodal.LiveEvent{
			Kind:         multimodal.LiveEventUsageDelta,
			GenerationID: evGen,
			Usage: &multimodal.UsageDeltaEvent{
				InputTokens:   env.Usage.InputTokens,
				OutputTokens:  env.Usage.OutputTokens,
				AudioSeconds:  env.Usage.AudioSeconds,
				TTSCharacters: env.Usage.TTSCharacters,
				VisionFrames:  env.Usage.VisionFrames,
			},
		}, true
	case "error":
		return multimodal.LiveEvent{
			Kind:         multimodal.LiveEventError,
			GenerationID: evGen,
			ErrCode:      cmp.Or(env.Code, string(multimodal.ErrorCodeProtocolError)),
			ErrMessage:   env.Message,
		}, true
	default:
		return multimodal.LiveEvent{}, false
	}
}
