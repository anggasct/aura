package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/llm"
	"io"
	"iter"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	partMetaProviderProtocol  = "provider_protocol"
	partMetaProviderBlockType = "provider_block_type"
	partMetaReasoningID       = "provider_reasoning_id"

	blockTypeThinking         = "thinking"
	blockTypeRedactedThinking = "redacted_thinking"
	blockTypeOpenAIReasoning  = "openai_reasoning"
)

func partMetaString(meta map[string]any, key string) string {
	if meta == nil {
		return ""
	}
	v, _ := meta[key].(string)
	return v
}

func partMatchesProtocol(meta map[string]any, protocol string) bool {
	p := partMetaString(meta, partMetaProviderProtocol)
	return p == "" || p == protocol
}

func PromptCachingEnabled(protocol, providerName, baseURL string, explicit *bool) bool {
	if explicit != nil {
		return *explicit
	}
	switch protocol {
	case ProtocolAnthropicMessages:
		return true
	case ProtocolOpenAIResponses, ProtocolOpenAIChatCompat:
		return strings.EqualFold(strings.TrimSpace(providerName), "openai") || isOpenAIHost(baseURL)
	default:
		return false
	}
}

func isOpenAIHost(baseURL string) bool {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), "api.openai.com")
}

var errStopYield = errors.New("model: stream iterator stopped")

const maxResponseBytes = 64 << 20

type providerCodec interface {
	protocol() string
	endpoint(baseURL string, req *llm.LLMRequest, stream bool) string
	buildRequest(ctx context.Context, req *llm.LLMRequest, stream bool) ([]byte, error)
	decodeResponse(ctx context.Context, body []byte) (*llm.LLMResponse, error)
	decodeStreamEvent(ctx context.Context, data []byte) ([]streamOp, bool, error)
	setAuthHeaders(req *http.Request, apiKey string)
}

type streamOpKind int

const (
	opModel streamOpKind = iota
	opText
	opThoughtStart
	opThought
	opThoughtSignature
	opRedactedThought
	opToolStart
	opToolArgs
	opUsage
	opStop
	opDone
)

type streamOp struct {
	kind               streamOpKind
	idx                int
	text               string
	signature          []byte
	protocol           string
	model              string
	toolID             string
	toolName           string
	toolArgs           string
	usageIn            int32
	usageOut           int32
	usageCached        int32
	usageCacheCreation int32
	usageThoughts      int32
	usageReplace       bool
	finish             llm.FinishReason
	final              *llm.LLMResponse
}

type coreClient struct {
	name               string
	baseURL            string
	unixSocketPath     string
	apiKey             string
	httpClient         *http.Client
	streamClient       *http.Client
	timeout            time.Duration
	retry              RetryConfig
	idleTimeout        time.Duration
	codec              providerCodec
	logger             *slog.Logger
	vision             *VisionPolicy
	visionBlobs        VisionBlobReader
	visionCapSet       bool
	visionSupported    bool
	streamingSupported bool
	capabilities       Capabilities
	capabilitiesSet    bool
	extraHeaders       map[string]string
	sessionBehavior    string
	providerName       string
}

const auraUserAgent = "aura"

type visionWiring struct {
	policy          *VisionPolicy
	blobs           VisionBlobReader
	detail          string
	capSet          bool
	visionSupported bool
}

func (c *coreClient) withVision(w visionWiring) *coreClient {
	c.vision = w.policy
	c.visionBlobs = w.blobs
	c.visionCapSet = w.capSet
	c.visionSupported = w.visionSupported
	return c
}

func (c *coreClient) withStreaming(supported bool) {
	c.streamingSupported = supported
}

func (c *coreClient) withCapabilities(caps *Capabilities) {
	if caps == nil {
		return
	}
	c.capabilities = *caps
	c.capabilitiesSet = true
	if caps.EffectiveEgressZone() == EgressZoneLocal {
		c.configureLocalTransport(caps.AllowLANLocalHTTP, nil)
	}
}

func (c *coreClient) configureLocalTransport(allowLAN bool, resolver egress.Resolver) {
	var dialContext func(ctx context.Context, network, address string) (net.Conn, error)
	if c.unixSocketPath == "" {
		if sockPath, isUnix := egress.UnixSocketPath(c.baseURL); isUnix {
			c.unixSocketPath = sockPath
			c.baseURL = UnixBaseURL(c.codec.protocol())
		}
	}
	if c.unixSocketPath != "" {
		dialContext = egress.NewUnixDialContext(c.unixSocketPath)
	} else {
		isHTTPS := false
		if parsed, parseErr := url.Parse(c.baseURL); parseErr == nil && strings.EqualFold(parsed.Scheme, "https") {
			isHTTPS = true
		}
		dialContext = egress.NewLocalDialContext(allowLAN || isHTTPS, resolver)
	}
	blockRedirects := func(_ *http.Request, _ []*http.Request) error {
		return newError(ErrorCodePrivacyLocalRedirectBlock, c.name, "", "HTTP redirects are blocked for local egress_zone models")
	}
	baseTransport := newStreamTransport(c.timeout)
	baseTransport.Proxy = nil
	baseTransport.DialContext = dialContext
	streamTransport := newStreamTransport(max(c.timeout, c.idleTimeout))
	streamTransport.Proxy = nil
	streamTransport.DialContext = dialContext
	c.httpClient = &http.Client{Timeout: c.timeout, Transport: baseTransport, CheckRedirect: blockRedirects}
	c.streamClient = &http.Client{Transport: streamTransport, CheckRedirect: blockRedirects}
}

func (c *coreClient) withLocalResolver(resolver egress.Resolver) {
	if c == nil || c.capabilities.EffectiveEgressZone() != EgressZoneLocal {
		return
	}
	c.configureLocalTransport(c.capabilities.AllowLANLocalHTTP, resolver)
}

func (c *coreClient) withProvider(resolved *ResolvedDefinition) {
	if resolved == nil {
		return
	}
	c.extraHeaders = resolved.Headers
	c.sessionBehavior = resolved.SessionBehavior
	c.providerName = resolved.ProviderName
}

func newStreamTransport(headerTimeout time.Duration) *http.Transport {
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		cloned := base.Clone()
		cloned.ResponseHeaderTimeout = headerTimeout
		return cloned
	}
	return &http.Transport{ResponseHeaderTimeout: headerTimeout}
}

func newCoreClient(logger *slog.Logger, name, baseURL, apiKey string, timeout, idleTimeout time.Duration, codec providerCodec) *coreClient {
	if logger == nil {
		logger = slog.Default()
	}
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	if idleTimeout <= 0 {
		idleTimeout = defaultStreamingIdleTimeout
	}
	checkRedirect := rejectCrossOriginRedirect
	return &coreClient{
		name:         name,
		baseURL:      strings.TrimRight(baseURL, "/"),
		apiKey:       apiKey,
		httpClient:   &http.Client{Timeout: timeout, CheckRedirect: checkRedirect},
		streamClient: &http.Client{Transport: newStreamTransport(max(timeout, idleTimeout)), CheckRedirect: checkRedirect},
		timeout:      timeout,
		retry:        defaultRetryConfig(),
		idleTimeout:  idleTimeout,
		codec:        codec,
		logger:       logger,
	}
}

func (c *coreClient) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		wireStream := stream || c.streamingSupported
		telemetry := newModelTelemetry(c.logger, c.codec.protocol(), c.name, c.providerName)
		resp, retries, err := c.do(ctx, req, wireStream)
		telemetry.retries = retries
		if err != nil {
			telemetry.finish(ctx, nil, err)
			yield(nil, err)
			return
		}
		defer func() { _ = resp.Body.Close() }()

		if cErr := classifyHTTPResponse(resp, c.codec.protocol()); cErr != nil {
			telemetry.finish(ctx, nil, cErr)
			yield(nil, cErr)
			return
		}
		if cErr := validateContentType(resp.Header.Get("Content-Type"), wireStream, c.codec.protocol()); cErr != nil {
			telemetry.finish(ctx, nil, cErr)
			yield(nil, cErr)
			return
		}

		if wireStream {
			c.stream(ctx, resp.Body, telemetry, stream, yield)
			return
		}
		payload, err := readCapped(resp.Body)
		if err != nil {
			telemetry.finish(ctx, nil, err)
			yield(nil, fmt.Errorf("model: failed to read %s response: %w", c.codec.protocol(), err))
			return
		}
		out, err := c.codec.decodeResponse(ctx, payload)
		if err != nil {
			telemetry.finish(ctx, nil, err)
			yield(nil, err)
			return
		}
		if budget := BudgetFromContext(ctx); budget != nil && out != nil && out.UsageMetadata != nil {
			if bErr := budget.RecordTokens(ctx, int(out.UsageMetadata.CandidatesTokenCount)+int(out.UsageMetadata.ThoughtsTokenCount)); bErr != nil {
				telemetry.finish(ctx, nil, bErr)
				yield(nil, bErr)
				return
			}
		}
		telemetry.finish(ctx, out, nil)
		yield(out, nil)
	}
}

func (c *coreClient) do(ctx context.Context, req *llm.LLMRequest, stream bool) (*http.Response, int, error) {
	retryCount := 0
	if req != nil && hasVisionInput(req.Contents) {
		if c.visionCapSet && !c.visionSupported {
			return nil, retryCount, newError(ErrorCodeCapabilityUnsupported, c.name, "vision", "model does not support vision input")
		}
		req = CloneCanonicalRequest(req)
		if err := c.resolveVisionImages(ctx, req); err != nil {
			return nil, retryCount, err
		}
	}
	body, err := c.codec.buildRequest(ctx, req, stream)
	if err != nil {
		return nil, retryCount, err
	}
	if !stream {
		if _, hasDeadline := ctx.Deadline(); !hasDeadline {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, c.timeout)
			defer cancel()
		}
	}
	client := c.httpClient
	if stream {
		client = c.streamClient
	}
	retry := c.retry
	if budget := BudgetFromContext(ctx); budget != nil {
		retry.Budget = budget
	}
	retry.RetryCount = &retryCount
	resp, err := retryHTTP(ctx, retry, func() (*http.Response, error) {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.codec.endpoint(c.baseURL, req, stream), bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("model: failed to create %s request: %w", c.codec.protocol(), err)
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if c.apiKey != "" {
			c.codec.setAuthHeaders(httpReq, c.apiKey)
		}
		for name, value := range c.extraHeaders {
			httpReq.Header.Set(name, value)
		}
		if c.sessionBehavior == ProviderSessionOpencode {
			sessionID := SessionIDFromContext(ctx)
			if sessionID == "" {
				return nil, newError(ErrorCodeProtocolInvalid, c.name, "", "model: session-routed request is missing its conversation identity")
			}
			httpReq.Header.Set(SessionHeaderName, sessionID)
			httpReq.Header.Set("User-Agent", auraUserAgent)
		}
		resp, err := client.Do(httpReq)
		if err != nil {
			return nil, classifyRequestError(err)
		}
		return resp, nil
	})
	return resp, retryCount, err
}

func (c *coreClient) stream(ctx context.Context, body io.ReadCloser, telemetry *modelTelemetry, emitPartials bool, yield func(*llm.LLMResponse, error) bool) {
	acc := &streamAccumulator{}
	completed := false
	terminalSeen := false
	var terminalResponse *llm.LLMResponse
	budget := BudgetFromContext(ctx)
	err := scanSSE(ctx, body, c.idleTimeout, func(data []byte) error {
		if budget != nil {
			if bErr := budget.CheckActive(ctx); bErr != nil {
				return bErr
			}
		}
		ops, terminal, err := c.codec.decodeStreamEvent(ctx, data)
		if err != nil {
			return err
		}
		for i := range ops {
			op := &ops[i]
			switch op.kind {
			case opModel:
				if op.model != "" {
					acc.model = op.model
				}
			case opText:
				acc.appendText(op.text, op.signature, op.protocol)
				if emitPartials && op.text != "" {
					partial := &llm.LLMResponse{
						Content: &llm.Content{Role: "model", Parts: []*llm.Part{{Text: op.text}}},
						Partial: true,
					}
					if !yield(partial, nil) {
						return errStopYield
					}
				}
			case opThoughtStart:
				acc.startThought(op.protocol)
			case opThought:
				acc.appendThought(op.text, op.signature, op.protocol)
			case opThoughtSignature:
				acc.appendThoughtSignature(op.signature, op.protocol)
			case opRedactedThought:
				acc.addRedactedThought(op.signature, op.protocol)
			case opToolStart:
				acc.startToolAt(op.idx, op.toolID, op.toolName, op.signature, op.protocol)
			case opToolArgs:
				acc.appendToolArgsAt(op.idx, op.toolArgs)
			case opUsage:
				acc.setUsage(op.usageIn, op.usageOut, op.usageCached, op.usageCacheCreation, op.usageThoughts, op.usageReplace)
			case opStop:
				acc.finishReason = op.finish
			case opDone:
				completed = true
				terminalSeen = true
				terminalResponse = op.final
			}
		}
		if terminal {
			completed = true
		}
		return nil
	})
	if err == nil && terminalSeen {
		resp := terminalResponse
		if resp == nil {
			var finalErr error
			resp, finalErr = acc.final()
			if finalErr != nil {
				err = finalErr
			}
		}
		if err == nil && budget != nil && resp != nil && resp.UsageMetadata != nil {
			if bErr := budget.RecordTokens(ctx, int(resp.UsageMetadata.CandidatesTokenCount)+int(resp.UsageMetadata.ThoughtsTokenCount)); bErr != nil {
				telemetry.finish(ctx, nil, bErr)
				yield(nil, bErr)
				return
			}
		}
		if err == nil {
			telemetry.finish(ctx, resp, nil)
			if !yield(resp, nil) {
				return
			}
		}
	}
	if err != nil && !errors.Is(err, errStopYield) {
		if errors.Is(err, bufio.ErrTooLong) {
			err = codedError(ErrorCodeStreamInvalid, bufio.ErrTooLong, c.codec.protocol()+": stream line exceeds the buffer cap")
		}
		telemetry.finish(ctx, nil, err)
		yield(nil, err)
		return
	}
	if !completed && !errors.Is(err, errStopYield) {
		truncErr := codedError(ErrorCodeStreamInvalid, ErrStreamTruncated, c.codec.protocol()+": stream ended before the terminal event")
		telemetry.finish(ctx, nil, truncErr)
		yield(nil, truncErr)
		return
	}
	telemetry.finishIfNeeded(ctx)
}

func readCapped(body io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxResponseBytes {
		return nil, newError(ErrorCodeProtocolInvalid, "", "", "model: response exceeds the size limit")
	}
	return data, nil
}

func validateContentType(contentType string, stream bool, provider string) error {
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if stream {
		if mediaType != "text/event-stream" {
			return codedError(ErrorCodeStreamInvalid, nil, provider+": unexpected stream content type "+strconv.Quote(contentType))
		}
		return nil
	}
	if mediaType != "application/json" {
		return codedError(ErrorCodeProtocolInvalid, nil, provider+": unexpected content type "+strconv.Quote(contentType))
	}
	return nil
}

type streamPartKind int

const (
	partText streamPartKind = iota
	partThought
	partRedactedThought
	partTool
)

type streamPart struct {
	kind      streamPartKind
	text      strings.Builder
	signature []byte
	protocol  string
	tool      *toolCallAccum
}

type toolCallAccum struct {
	id        string
	name      string
	args      strings.Builder
	signature []byte
	protocol  string
}

type streamAccumulator struct {
	model               string
	parts               []*streamPart
	toolsByIndex        map[int]*toolCallAccum
	inputTokens         int32
	outputTokens        int32
	cachedTokens        int32
	cacheCreationTokens int32
	thoughtsTokens      int32
	finishReason        llm.FinishReason
}

func (a *streamAccumulator) startThought(protocol string) {
	a.parts = append(a.parts, &streamPart{kind: partThought, protocol: protocol})
}

func (a *streamAccumulator) appendThought(s string, signature []byte, protocol string) {
	if len(a.parts) == 0 || a.parts[len(a.parts)-1].kind != partThought {
		a.parts = append(a.parts, &streamPart{kind: partThought, protocol: protocol})
	}
	last := a.parts[len(a.parts)-1]
	last.text.WriteString(s)
	if len(signature) > 0 {
		last.signature = slices.Clone(signature)
	}
	if last.protocol == "" {
		last.protocol = protocol
	}
}

func (a *streamAccumulator) appendThoughtSignature(signature []byte, protocol string) {
	if len(signature) == 0 {
		return
	}
	if len(a.parts) == 0 || a.parts[len(a.parts)-1].kind != partThought {
		a.parts = append(a.parts, &streamPart{kind: partThought, protocol: protocol})
	}
	last := a.parts[len(a.parts)-1]
	last.signature = append(last.signature, signature...)
	if last.protocol == "" {
		last.protocol = protocol
	}
}

func (a *streamAccumulator) addRedactedThought(signature []byte, protocol string) {
	a.parts = append(a.parts, &streamPart{
		kind:      partRedactedThought,
		signature: slices.Clone(signature),
		protocol:  protocol,
	})
}

func (a *streamAccumulator) appendText(s string, signature []byte, protocol string) {
	if len(a.parts) == 0 || a.parts[len(a.parts)-1].kind != partText {
		a.parts = append(a.parts, &streamPart{kind: partText, protocol: protocol})
	}
	last := a.parts[len(a.parts)-1]
	last.text.WriteString(s)
	if len(signature) > 0 {
		last.signature = slices.Clone(signature)
	}
	if last.protocol == "" {
		last.protocol = protocol
	}
}

func (a *streamAccumulator) startToolAt(idx int, id, name string, signature []byte, protocol string) {
	tool := &toolCallAccum{id: id, name: name, signature: slices.Clone(signature), protocol: protocol}
	if idx >= 0 {
		if a.toolsByIndex == nil {
			a.toolsByIndex = map[int]*toolCallAccum{}
		}
		if existing, ok := a.toolsByIndex[idx]; ok {
			if id != "" {
				existing.id = id
			}
			if name != "" {
				existing.name = name
			}
			if len(signature) > 0 {
				existing.signature = slices.Clone(signature)
			}
			if existing.protocol == "" {
				existing.protocol = protocol
			}
			return
		}
		a.toolsByIndex[idx] = tool
	}
	a.parts = append(a.parts, &streamPart{kind: partTool, tool: tool})
}

func (a *streamAccumulator) appendToolArgsAt(idx int, s string) {
	if idx >= 0 {
		if a.toolsByIndex == nil {
			a.toolsByIndex = map[int]*toolCallAccum{}
		}
		tool, ok := a.toolsByIndex[idx]
		if !ok {
			tool = &toolCallAccum{}
			a.toolsByIndex[idx] = tool
			a.parts = append(a.parts, &streamPart{kind: partTool, tool: tool})
		}
		tool.args.WriteString(s)
		return
	}
	if len(a.parts) == 0 || a.parts[len(a.parts)-1].kind != partTool {
		a.parts = append(a.parts, &streamPart{kind: partTool, tool: &toolCallAccum{}})
	}
	a.parts[len(a.parts)-1].tool.args.WriteString(s)
}

func (a *streamAccumulator) setUsage(input, output, cached, cacheCreation, thoughts int32, replace bool) {
	input = max(0, input)
	output = max(0, output)
	cached = max(0, cached)
	cacheCreation = max(0, cacheCreation)
	thoughts = max(0, thoughts)
	if replace {
		a.inputTokens = input
		a.outputTokens = output
		a.cachedTokens = cached
		a.cacheCreationTokens = cacheCreation
		a.thoughtsTokens = thoughts
		return
	}
	if input != 0 {
		a.inputTokens = input
	}
	if output != 0 {
		a.outputTokens = output
	}
	if cached != 0 {
		a.cachedTokens = cached
	}
	if cacheCreation != 0 {
		a.cacheCreationTokens = cacheCreation
	}
	if thoughts != 0 {
		a.thoughtsTokens = thoughts
	}
}

func (a *streamAccumulator) final() (*llm.LLMResponse, error) {
	content := &llm.Content{Role: "model"}
	for _, part := range a.parts {
		switch part.kind {
		case partThought:
			if part.text.Len() == 0 && len(part.signature) == 0 {
				continue
			}
			out := &llm.Part{
				Text:             part.text.String(),
				Thought:          true,
				ThoughtSignature: slices.Clone(part.signature),
			}
			if part.protocol != "" {
				meta := map[string]any{partMetaProviderProtocol: part.protocol}
				if part.protocol == ProtocolAnthropicMessages {
					meta[partMetaProviderBlockType] = blockTypeThinking
				}
				out.PartMetadata = meta
			}
			content.Parts = append(content.Parts, out)
		case partRedactedThought:
			if len(part.signature) == 0 {
				continue
			}
			out := &llm.Part{
				Thought:          true,
				ThoughtSignature: slices.Clone(part.signature),
			}
			if part.protocol != "" {
				out.PartMetadata = map[string]any{
					partMetaProviderProtocol:  part.protocol,
					partMetaProviderBlockType: blockTypeRedactedThinking,
				}
			}
			content.Parts = append(content.Parts, out)
		case partText:
			if part.text.Len() == 0 && len(part.signature) == 0 {
				continue
			}
			out := &llm.Part{
				Text:             part.text.String(),
				ThoughtSignature: slices.Clone(part.signature),
			}
			if len(part.signature) > 0 && part.protocol != "" {
				out.PartMetadata = map[string]any{partMetaProviderProtocol: part.protocol}
			}
			content.Parts = append(content.Parts, out)
		case partTool:
			args := json.RawMessage(part.tool.args.String())
			if len(bytes.TrimSpace(args)) == 0 {
				args = json.RawMessage("{}")
			}
			if !json.Valid(args) {
				return nil, fmt.Errorf("model: invalid tool call %q: %w", part.tool.name, ErrInvalidToolCall)
			}
			toolCall := ToolCall{ID: part.tool.id, Name: part.tool.name, Arguments: args}
			fc, err := canonicalToFunctionCall(toolCall)
			if err != nil {
				return nil, err
			}
			out := &llm.Part{
				FunctionCall:     fc,
				ThoughtSignature: slices.Clone(part.tool.signature),
			}
			if len(part.tool.signature) > 0 && part.tool.protocol != "" {
				out.PartMetadata = map[string]any{partMetaProviderProtocol: part.tool.protocol}
			}
			content.Parts = append(content.Parts, out)
		}
	}
	return &llm.LLMResponse{
		Content:       content,
		ModelVersion:  a.model,
		TurnComplete:  true,
		FinishReason:  a.finishReason,
		UsageMetadata: usageMetadata(a.inputTokens, a.outputTokens, a.cachedTokens, a.cacheCreationTokens, a.thoughtsTokens),
	}, nil
}

func usageMetadata(input, output, cached, cacheCreation, thoughts int32) *llm.UsageMetadata {
	return &llm.UsageMetadata{
		PromptTokenCount:        input,
		CandidatesTokenCount:    output,
		CachedContentTokenCount: cached,
		CacheCreationTokenCount: cacheCreation,
		ThoughtsTokenCount:      thoughts,
		TotalTokenCount:         input + cached + cacheCreation + output + thoughts,
	}
}

func requestMentionsJSON(req *llm.LLMRequest) bool {
	if req == nil {
		return false
	}
	if req.Config != nil && req.Config.SystemInstruction != nil {
		if strings.Contains(strings.ToLower(contentText(req.Config.SystemInstruction)), "json") {
			return true
		}
	}
	for _, content := range req.Contents {
		if content == nil {
			continue
		}
		for _, part := range content.Parts {
			if part != nil && !part.Thought && part.Text != "" && strings.Contains(strings.ToLower(part.Text), "json") {
				return true
			}
		}
	}
	return false
}

func normalizedReasoningEffort(tc *llm.ThinkingConfig) string {
	if tc == nil {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(tc.ThinkingLevel)) {
	case string(EffortOff):
		return ""
	case string(EffortLow), string(EffortMedium), string(EffortHigh):
		return strings.ToLower(strings.TrimSpace(tc.ThinkingLevel))
	case string(EffortMax):
		return string(EffortHigh)
	default:
		return ""
	}
}
