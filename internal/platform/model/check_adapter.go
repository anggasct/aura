package model

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
)

type CheckAdapterOptions struct {
	Logger          *slog.Logger
	Protocol        string
	Model           string
	BaseURL         string
	APIKey          string
	ProviderName    string
	Headers         map[string]string
	SessionBehavior string
	Capabilities    Capabilities
	HTTPClient      *http.Client
	IdleTimeout     time.Duration
}

func NewCheckAdapter(opts *CheckAdapterOptions) (llm.LLM, error) {
	if opts == nil {
		return nil, newError(ErrorCodeInvalidArgument, "", "", "check adapter options must not be nil")
	}
	if opts.HTTPClient == nil {
		return nil, newError(ErrorCodeInvalidArgument, "", "", "check adapter http client must not be nil")
	}
	modelName := strings.TrimSpace(opts.Model)
	if modelName == "" {
		return nil, newError(ErrorCodeInvalidArgument, "", "", "check adapter model is required")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if baseURL == "" {
		return nil, newError(ErrorCodeInvalidArgument, "", "", "check adapter base_url is required")
	}
	idleTimeout := opts.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = 180 * time.Second
	}
	caps := opts.Capabilities
	resolved := ResolvedDefinition{
		Protocol:        opts.Protocol,
		BaseURL:         baseURL,
		Headers:         copyProviderHeaders(opts.Headers),
		SessionBehavior: opts.SessionBehavior,
		ProviderName:    opts.ProviderName,
	}

	var core *coreClient
	switch opts.Protocol {
	case ProtocolOpenAIChatCompat:
		codec := openaiCodec{
			structuredOutput: caps.StructuredOutput,
			reasoning:        caps.Reasoning,
			promptCaching:    caps.PromptCaching,
			providerName:     opts.ProviderName,
			baseURL:          baseURL,
			capSet:           true,
		}
		core = newCoreClient(opts.Logger, modelName, baseURL, opts.APIKey, idleTimeout, idleTimeout, codec)
		core.withProvider(&resolved)
		configureCheckCore(core, opts.HTTPClient, &caps)
		return &OpenAIAdapter{core: core}, nil
	case ProtocolOpenAIResponses:
		codec := openAIResponsesCodec{
			deferredTools:    caps.DeferredTools,
			structuredOutput: caps.StructuredOutput,
			reasoning:        caps.Reasoning,
			promptCaching:    caps.PromptCaching,
			providerName:     opts.ProviderName,
			baseURL:          baseURL,
			capSet:           true,
		}
		core = newCoreClient(opts.Logger, modelName, baseURL, opts.APIKey, idleTimeout, idleTimeout, codec)
		core.withProvider(&resolved)
		configureCheckCore(core, opts.HTTPClient, &caps)
		return &OpenAIResponsesAdapter{core: core}, nil
	case ProtocolAnthropicMessages:
		codec := anthropicCodec{
			deferredTools: caps.DeferredTools,
			reasoning:     caps.Reasoning,
			promptCaching: caps.PromptCaching,
			providerName:  opts.ProviderName,
			baseURL:       baseURL,
			capSet:        true,
		}
		core = newCoreClient(opts.Logger, modelName, baseURL, opts.APIKey, idleTimeout, idleTimeout, codec)
		core.withProvider(&resolved)
		configureCheckCore(core, opts.HTTPClient, &caps)
		return &AnthropicAdapter{core: core}, nil
	case ProtocolGeminiNative:
		codec := geminiCodec{
			structuredOutput: caps.StructuredOutput,
			reasoning:        caps.Reasoning,
			capSet:           true,
		}
		core = newCoreClient(opts.Logger, modelName, baseURL, opts.APIKey, idleTimeout, idleTimeout, codec)
		core.withProvider(&resolved)
		configureCheckCore(core, opts.HTTPClient, &caps)
		return &GeminiAdapter{core: core}, nil
	default:
		return nil, newError(ErrorCodeProtocolInvalid, modelName, "", fmt.Sprintf("unsupported protocol %q", opts.Protocol))
	}
}

func configureCheckCore(core *coreClient, client *http.Client, caps *Capabilities) {
	core.httpClient = client
	core.streamClient = client
	core.retry = RetryConfig{MaxRetries: 0}
	core.streamingSupported = caps.Streaming
	core.capabilities = *caps
	core.capabilitiesSet = true
	core.visionCapSet = true
	core.visionSupported = caps.Vision
}
