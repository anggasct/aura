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

func (cb *circuitBreaker) ReleaseProbe() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	if cb.state == "half_open" {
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
		a.breaker.ReleaseProbe()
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
		conn:         conn,
		runCancel:    cancel,
		done:         make(chan struct{}),
		events:       make(chan multimodal.LiveEvent, eventQueueSize),
		generationID: 1,
	}
	if initErr := s.sendSessionInit(ctx); initErr != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "init_failed")
		cancel()
		return nil, initErr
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

func (a *Adapter) dialLoopbackPinned(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, multimodal.Wrap(multimodal.ErrorCodeEgressDenied, "invalid loopback address", err)
	}
	if !isLoopbackHost(host) {
		return nil, multimodal.Errorf(multimodal.ErrorCodeEgressDenied, "loopback dialer rejected non-loopback host")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !ip.IsLoopback() {
			return nil, multimodal.Errorf(multimodal.ErrorCodeEgressDenied, "loopback dialer rejected non-loopback IP")
		}
		var d net.Dialer
		return d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	var ips []net.IP
	if a.resolver != nil {
		ips, err = a.resolver.LookupIP(ctx, host)
	} else {
		ips, err = net.DefaultResolver.LookupIP(ctx, "ip", host)
	}
	if err != nil || len(ips) == 0 {
		return nil, multimodal.Errorf(multimodal.ErrorCodeEgressDenied, "loopback host did not resolve")
	}
	for _, ip := range ips {
		if !ip.IsLoopback() {
			return nil, multimodal.Errorf(multimodal.ErrorCodeEgressDenied, "loopback host resolved to non-loopback IP")
		}
	}
	var d net.Dialer
	return d.DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
}

func (a *Adapter) buildHTTPClient() *http.Client {
	var tr *http.Transport
	if a.httpClient != nil {
		if existing, ok := a.httpClient.Transport.(*http.Transport); ok && existing != nil {
			tr = existing.Clone()
		}
	}
	if tr == nil {
		if def, ok := http.DefaultTransport.(*http.Transport); ok && def != nil {
			tr = def.Clone()
		} else {
			tr = &http.Transport{}
		}
	}
	tr.Proxy = nil
	normalized, normErr := normalizeEndpointForEgress(a.endpointURL, a.allowLoopback)
	if normErr == nil && normalized.isLoopback && a.allowLoopback {
		tr.DialContext = a.dialLoopbackPinned
	} else {
		pinned := egress.PinnedDialer{Resolver: a.resolver}
		tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := pinned.DialContext(ctx, network, address)
			if err != nil && fault.HasCode(err, egress.ErrorCodeEgressDenied) {
				return nil, multimodal.Wrap(multimodal.ErrorCodeEgressDenied, "omni_ws dial rejected by egress policy", err)
			}
			return conn, err
		}
	}
	return &http.Client{
		Transport: tr,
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
		if fault.HasCode(err, multimodal.ErrorCodeEgressDenied) || fault.HasCode(err, egress.ErrorCodeEgressDenied) {
			return nil, multimodal.Wrap(multimodal.ErrorCodeEgressDenied, "omni_ws egress denied", err)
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
	return fault.HasCode(err, multimodal.ErrorCodeEgressDenied) || fault.HasCode(err, egress.ErrorCodeEgressDenied)
}

type omniWSSession struct {
	adapter   *Adapter
	cfg       multimodal.SessionConfig
	runCancel context.CancelFunc
	done      chan struct{}

	eventsMu     sync.RWMutex
	eventsClosed bool
	events       chan multimodal.LiveEvent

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
	Model         string          `json:"model,omitempty"`
	Voice         string          `json:"voice,omitempty"`
	Language      string          `json:"language,omitempty"`
	SystemPrompt  string          `json:"system_prompt,omitempty"`
}

type wireUsage struct {
	InputTokens   int64 `json:"input_tokens,omitempty"`
	OutputTokens  int64 `json:"output_tokens,omitempty"`
	AudioSeconds  int64 `json:"audio_seconds,omitempty"`
	TTSCharacters int64 `json:"tts_characters,omitempty"`
	VisionFrames  int64 `json:"vision_frames,omitempty"`
}

func (s *omniWSSession) writeRawJSON(ctx context.Context, payload any) error {
	raw, err := json.Marshal(payload)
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

func (s *omniWSSession) sendSessionInit(ctx context.Context) error {
	model := cmp.Or(strings.TrimSpace(s.cfg.Model), s.adapter.model)
	switch s.adapter.profile {
	case multimodal.AdapterOpenAIWS:
		sessionCfg := map[string]any{
			"modalities":          []string{"audio", "text"},
			"input_audio_format":  "pcm16",
			"output_audio_format": "pcm16",
		}
		if model != "" {
			sessionCfg["model"] = model
		}
		if s.cfg.Voice != "" {
			sessionCfg["voice"] = s.cfg.Voice
		}
		if s.cfg.SystemPrompt != "" {
			sessionCfg["instructions"] = s.cfg.SystemPrompt
		}
		return s.writeRawJSON(ctx, map[string]any{
			"type":    "session.update",
			"session": sessionCfg,
		})

	case multimodal.AdapterGeminiLive:
		setup := map[string]any{
			"model": cmp.Or(model, "models/gemini-2.0-flash-live"),
			"generationConfig": map[string]any{
				"responseModalities": []string{"AUDIO"},
			},
		}
		if s.cfg.Voice != "" {
			setup["generationConfig"] = map[string]any{
				"responseModalities": []string{"AUDIO"},
				"speechConfig": map[string]any{
					"voiceConfig": map[string]any{
						"prebuiltVoiceConfig": map[string]any{
							"voiceName": s.cfg.Voice,
						},
					},
				},
			}
		}
		if s.cfg.SystemPrompt != "" {
			setup["systemInstruction"] = map[string]any{
				"parts": []map[string]any{{"text": s.cfg.SystemPrompt}},
			}
		}
		return s.writeRawJSON(ctx, map[string]any{"setup": setup})

	default:
		return s.writeRawJSON(ctx, &wireEnvelope{
			Type:         "session.init",
			Model:        model,
			Voice:        s.cfg.Voice,
			Language:     s.cfg.Language,
			SystemPrompt: s.cfg.SystemPrompt,
		})
	}
}

func (s *omniWSSession) SendAudio(ctx context.Context, frame multimodal.PCM16Frame) error {
	if ctx == nil {
		return multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	b64 := base64.StdEncoding.EncodeToString(frame.PCM16)
	switch s.adapter.profile {
	case multimodal.AdapterOpenAIWS:
		if err := s.writeRawJSON(ctx, map[string]any{
			"type":  "input_audio_buffer.append",
			"audio": b64,
		}); err != nil {
			return err
		}
		if frame.EndOfUtterance {
			if err := s.writeRawJSON(ctx, map[string]any{"type": "input_audio_buffer.commit"}); err != nil {
				return err
			}
			return s.writeRawJSON(ctx, map[string]any{"type": "response.create"})
		}
		return nil

	case multimodal.AdapterGeminiLive:
		return s.writeRawJSON(ctx, map[string]any{
			"realtimeInput": map[string]any{
				"mediaChunks": []map[string]any{
					{
						"mimeType": "audio/pcm;rate=16000",
						"data":     b64,
					},
				},
				"endOfTurn": frame.EndOfUtterance,
			},
		})

	default:
		return s.writeRawJSON(ctx, &wireEnvelope{
			Type:        "audio_in",
			AudioB64:    b64,
			SampleRate:  cmp.Or(frame.SampleRate, multimodal.DefaultSampleRate),
			Channels:    cmp.Or(frame.Channels, multimodal.DefaultChannels),
			Seq:         frame.Seq,
			EndOfSpeech: frame.EndOfUtterance,
		})
	}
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

	var sanitized vision.EphemeralJPEG
	if frame.Sanitized && len(frame.JPEG) > 0 && int64(len(frame.JPEG)) <= s.adapter.maxVisionBytes && frame.Width > 0 && frame.Height > 0 {
		sanitized = vision.EphemeralJPEG{
			JPEG:   append([]byte(nil), frame.JPEG...),
			Width:  frame.Width,
			Height: frame.Height,
		}
	} else {
		validated, err := vision.ValidateEphemeralJPEG(ctx, frame.JPEG, s.adapter.maxVisionBytes, s.adapter.maxVisionDim)
		if err != nil {
			return multimodal.Wrap(multimodal.ErrorCodeFrameInvalid, "invalid live vision frame", err)
		}
		sanitized = validated
	}

	b64 := base64.StdEncoding.EncodeToString(sanitized.JPEG)
	var sendErr error
	switch s.adapter.profile {
	case multimodal.AdapterOpenAIWS:
		sendErr = s.writeRawJSON(ctx, map[string]any{
			"type": "conversation.item.create",
			"item": map[string]any{
				"type": "message",
				"role": "user",
				"content": []map[string]any{
					{
						"type":      "input_image",
						"image_url": "data:image/jpeg;base64," + b64,
					},
				},
			},
		})
	case multimodal.AdapterGeminiLive:
		sendErr = s.writeRawJSON(ctx, map[string]any{
			"realtimeInput": map[string]any{
				"mediaChunks": []map[string]any{
					{
						"mimeType": "image/jpeg",
						"data":     b64,
					},
				},
			},
		})
	default:
		sendErr = s.writeRawJSON(ctx, &wireEnvelope{
			Type:     "video_in",
			ImageB64: b64,
			Width:    sanitized.Width,
			Height:   sanitized.Height,
			Seq:      frame.Seq,
		})
	}
	if sendErr != nil {
		return sendErr
	}

	s.mu.Lock()
	gen := s.generationID
	s.mu.Unlock()
	s.emitEvent(&multimodal.LiveEvent{
		Kind:         multimodal.LiveEventUsageDelta,
		GenerationID: gen,
		Usage:        &multimodal.UsageDeltaEvent{VisionFrames: 1},
	})
	return nil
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
	switch s.adapter.profile {
	case multimodal.AdapterOpenAIWS:
		output := string(resp.OutputJSON)
		if resp.Error != "" {
			output = resp.Error
		}
		return s.writeRawJSON(ctx, map[string]any{
			"type": "conversation.item.create",
			"item": map[string]any{
				"type":    "function_call_output",
				"call_id": resp.CallID,
				"output":  output,
			},
		})
	case multimodal.AdapterGeminiLive:
		return s.writeRawJSON(ctx, map[string]any{
			"toolResponse": map[string]any{
				"functionResponses": []map[string]any{
					{
						"id":   resp.CallID,
						"name": resp.ToolName,
						"response": map[string]any{
							"output": string(resp.OutputJSON),
							"error":  resp.Error,
							"stale":  resp.Stale,
						},
					},
				},
			},
		})
	default:
		return s.writeRawJSON(ctx, &wireEnvelope{
			Type:         "tool_result",
			CallID:       resp.CallID,
			GenerationID: resp.GenerationID,
			ToolName:     resp.ToolName,
			OutputJSON:   resp.OutputJSON,
			Error:        resp.Error,
			Stale:        resp.Stale,
		})
	}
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
	s.mu.Unlock()

	s.drainInterruptibleEvents()

	switch s.adapter.profile {
	case multimodal.AdapterOpenAIWS:
		_ = s.writeRawJSON(ctx, map[string]any{"type": "response.cancel"})
	case multimodal.AdapterGeminiLive:
		_ = s.writeRawJSON(ctx, map[string]any{"clientContent": map[string]any{"interrupted": true}})
	default:
		_ = s.writeRawJSON(ctx, &wireEnvelope{
			Type:         "interrupt",
			GenerationID: gen,
		})
	}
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
		close(s.done)
		s.runCancel()
		if conn != nil {
			_ = conn.Close(websocket.StatusNormalClosure, "session_closed")
		}
		s.wg.Wait()
		s.eventsMu.Lock()
		s.eventsClosed = true
		close(s.events)
		s.eventsMu.Unlock()
	})
	return nil
}

func (s *omniWSSession) emitEvent(ev *multimodal.LiveEvent) {
	if ev == nil {
		return
	}
	s.eventsMu.RLock()
	defer s.eventsMu.RUnlock()
	if s.eventsClosed {
		return
	}
	select {
	case s.events <- *ev:
	case <-s.done:
	}
}

func (s *omniWSSession) drainInterruptibleEvents() {
	s.eventsMu.RLock()
	defer s.eventsMu.RUnlock()
	if s.eventsClosed {
		return
	}
	var kept []multimodal.LiveEvent
	for {
		select {
		case ev := <-s.events:
			switch ev.Kind {
			case multimodal.LiveEventAudioOut, multimodal.LiveEventTranscriptDelta, multimodal.LiveEventTurnComplete:
			default:
				kept = append(kept, ev)
			}
		default:
			for i := range kept {
				select {
				case s.events <- kept[i]:
				case <-s.done:
					return
				default:
				}
			}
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
			if runCtx.Err() != nil {
				return
			}
			s.mu.Lock()
			isClosed := s.closed
			s.mu.Unlock()
			if isClosed {
				return
			}
			if reconnErr := s.reconnect(runCtx); reconnErr != nil {
				s.mu.Lock()
				gen := s.generationID
				s.mu.Unlock()
				s.emitEvent(&multimodal.LiveEvent{
					Kind:         multimodal.LiveEventError,
					GenerationID: gen,
					ErrCode:      string(multimodal.ErrorCodeAdapterUnavailable),
					ErrMessage:   reconnErr.Error(),
				})
				return
			}
			continue
		}
		s.mu.Lock()
		gen := s.generationID
		s.mu.Unlock()
		for _, ev := range s.decodeProfileEvents(data, gen) {
			if ev.GenerationID > 0 && ev.GenerationID < gen && (ev.Kind == multimodal.LiveEventAudioOut || ev.Kind == multimodal.LiveEventTranscriptDelta) {
				continue
			}
			s.emitEvent(&ev)
		}
	}
}

func (s *omniWSSession) reconnect(runCtx context.Context) error {
	if s.adapter.reconnectMaxAttempts <= 0 {
		return multimodal.Errorf(multimodal.ErrorCodeAdapterUnavailable, "omni_ws connection dropped")
	}
	apiKey, err := s.adapter.resolveAPIKey()
	if err != nil {
		return err
	}
	newConn, dialErr := s.adapter.dialWithRetries(runCtx, apiKey)
	if dialErr != nil {
		s.adapter.breaker.RecordFailure()
		return dialErr
	}
	s.adapter.breaker.RecordSuccess()

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = newConn.Close(websocket.StatusNormalClosure, "session_closed")
		return multimodal.Errorf(multimodal.ErrorCodeSessionClosed, "session closed during reconnect")
	}
	oldConn := s.conn
	s.conn = newConn
	s.mu.Unlock()
	if oldConn != nil {
		_ = oldConn.Close(websocket.StatusGoingAway, "reconnected")
	}
	return s.sendSessionInit(runCtx)
}

func (s *omniWSSession) decodeProfileEvents(data []byte, gen uint64) []multimodal.LiveEvent {
	switch s.adapter.profile {
	case multimodal.AdapterOpenAIWS:
		return s.decodeOpenAIEvent(data, gen)
	case multimodal.AdapterGeminiLive:
		return s.decodeGeminiEvent(data, gen)
	default:
		var env wireEnvelope
		if json.Unmarshal(data, &env) != nil {
			return nil
		}
		if ev, ok := s.decodeWireEvent(&env, gen); ok {
			return []multimodal.LiveEvent{ev}
		}
		return nil
	}
}

func (s *omniWSSession) decodeOpenAIEvent(data []byte, gen uint64) []multimodal.LiveEvent {
	var raw struct {
		Type       string `json:"type"`
		Delta      string `json:"delta"`
		Transcript string `json:"transcript"`
		CallID     string `json:"call_id"`
		Name       string `json:"name"`
		Arguments  string `json:"arguments"`
		Error      *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Response *struct {
			Usage *struct {
				InputTokens  int64 `json:"input_tokens"`
				OutputTokens int64 `json:"output_tokens"`
			} `json:"usage"`
		} `json:"response"`
	}
	if json.Unmarshal(data, &raw) != nil {
		return nil
	}
	switch raw.Type {
	case "response.audio.delta":
		pcm, err := base64.StdEncoding.DecodeString(raw.Delta)
		if err != nil || len(pcm) == 0 {
			return nil
		}
		s.mu.Lock()
		s.audioSeq++
		seq := s.audioSeq
		s.mu.Unlock()
		return []multimodal.LiveEvent{{
			Kind:         multimodal.LiveEventAudioOut,
			GenerationID: gen,
			Audio: &multimodal.PCM16Frame{
				PCM16:      pcm,
				SampleRate: multimodal.DefaultSampleRate,
				Channels:   multimodal.DefaultChannels,
				Seq:        seq,
			},
		}}
	case "response.audio_transcript.delta":
		if raw.Delta == "" {
			return nil
		}
		return []multimodal.LiveEvent{{
			Kind:         multimodal.LiveEventTranscriptDelta,
			GenerationID: gen,
			Role:         "assistant",
			Text:         raw.Delta,
		}}
	case "conversation.item.input_audio_transcription.completed":
		if raw.Transcript == "" {
			return nil
		}
		return []multimodal.LiveEvent{{
			Kind:         multimodal.LiveEventTranscriptDelta,
			GenerationID: gen,
			Role:         "user",
			Text:         raw.Transcript,
			Final:        true,
		}}
	case "response.function_call_arguments.done":
		args := json.RawMessage(raw.Arguments)
		if !json.Valid(args) {
			args = json.RawMessage(`{}`)
		}
		return []multimodal.LiveEvent{{
			Kind:         multimodal.LiveEventToolDispatch,
			GenerationID: gen,
			ToolDispatch: &multimodal.ToolDispatchEvent{
				CallID:        raw.CallID,
				GenerationID:  gen,
				ToolName:      raw.Name,
				ArgumentsJSON: args,
			},
		}}
	case "response.done":
		var out []multimodal.LiveEvent
		if raw.Response != nil && raw.Response.Usage != nil {
			out = append(out, multimodal.LiveEvent{
				Kind:         multimodal.LiveEventUsageDelta,
				GenerationID: gen,
				Usage: &multimodal.UsageDeltaEvent{
					InputTokens:  raw.Response.Usage.InputTokens,
					OutputTokens: raw.Response.Usage.OutputTokens,
				},
			})
		}
		out = append(out, multimodal.LiveEvent{
			Kind:         multimodal.LiveEventTurnComplete,
			GenerationID: gen,
		})
		return out
	case "error":
		code := string(multimodal.ErrorCodeProtocolError)
		msg := "openai realtime error"
		if raw.Error != nil {
			code = cmp.Or(raw.Error.Code, code)
			msg = cmp.Or(raw.Error.Message, msg)
		}
		return []multimodal.LiveEvent{{
			Kind:         multimodal.LiveEventError,
			GenerationID: gen,
			ErrCode:      code,
			ErrMessage:   msg,
		}}
	default:
		return nil
	}
}

func (s *omniWSSession) decodeGeminiEvent(data []byte, gen uint64) []multimodal.LiveEvent {
	var raw struct {
		ServerContent *struct {
			ModelTurn *struct {
				Parts []struct {
					Text       string `json:"text"`
					InlineData *struct {
						MIMEType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"modelTurn"`
			TurnComplete bool `json:"turnComplete"`
		} `json:"serverContent"`
		ToolCall *struct {
			FunctionCalls []struct {
				ID   string         `json:"id"`
				Name string         `json:"name"`
				Args map[string]any `json:"args"`
			} `json:"functionCalls"`
		} `json:"toolCall"`
		UsageMetadata *struct {
			PromptTokenCount     int64 `json:"promptTokenCount"`
			CandidatesTokenCount int64 `json:"candidatesTokenCount"`
		} `json:"usageMetadata"`
	}
	if json.Unmarshal(data, &raw) != nil {
		return nil
	}
	var out []multimodal.LiveEvent
	if raw.ServerContent != nil && raw.ServerContent.ModelTurn != nil {
		for _, part := range raw.ServerContent.ModelTurn.Parts {
			if part.Text != "" {
				out = append(out, multimodal.LiveEvent{
					Kind:         multimodal.LiveEventTranscriptDelta,
					GenerationID: gen,
					Role:         "assistant",
					Text:         part.Text,
					Final:        raw.ServerContent.TurnComplete,
				})
			}
			if part.InlineData != nil && strings.HasPrefix(part.InlineData.MIMEType, "audio/") {
				if pcm, err := base64.StdEncoding.DecodeString(part.InlineData.Data); err == nil && len(pcm) > 0 {
					s.mu.Lock()
					s.audioSeq++
					seq := s.audioSeq
					s.mu.Unlock()
					out = append(out, multimodal.LiveEvent{
						Kind:         multimodal.LiveEventAudioOut,
						GenerationID: gen,
						Audio: &multimodal.PCM16Frame{
							PCM16:      pcm,
							SampleRate: multimodal.DefaultSampleRate,
							Channels:   multimodal.DefaultChannels,
							Seq:        seq,
						},
					})
				}
			}
		}
	}
	if raw.ToolCall != nil {
		for _, fc := range raw.ToolCall.FunctionCalls {
			argsJSON, err := json.Marshal(fc.Args)
			if err != nil {
				argsJSON = json.RawMessage(`{}`)
			}
			out = append(out, multimodal.LiveEvent{
				Kind:         multimodal.LiveEventToolDispatch,
				GenerationID: gen,
				ToolDispatch: &multimodal.ToolDispatchEvent{
					CallID:        fc.ID,
					GenerationID:  gen,
					ToolName:      fc.Name,
					ArgumentsJSON: argsJSON,
				},
			})
		}
	}
	if raw.UsageMetadata != nil {
		out = append(out, multimodal.LiveEvent{
			Kind:         multimodal.LiveEventUsageDelta,
			GenerationID: gen,
			Usage: &multimodal.UsageDeltaEvent{
				InputTokens:  raw.UsageMetadata.PromptTokenCount,
				OutputTokens: raw.UsageMetadata.CandidatesTokenCount,
			},
		})
	}
	if raw.ServerContent != nil && raw.ServerContent.TurnComplete {
		out = append(out, multimodal.LiveEvent{
			Kind:         multimodal.LiveEventTurnComplete,
			GenerationID: gen,
		})
	}
	return out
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
