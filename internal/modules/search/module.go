package search

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

const (
	defaultTimeout      = 30 * time.Second
	defaultMaxBodyBytes = 8 * 1024 * 1024
)

type Deps struct {
	Config       *Config
	Timeout      time.Duration
	MaxBodyBytes int64
	Resolver     egress.Resolver
	Logger       *slog.Logger
	Telemetry    TelemetryRecorder
	Now          func() time.Time
}

type Module struct {
	adapter toolbroker.Adapter
	config  Config
}

func New(deps *Deps) (*Module, error) {
	if deps == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "search module dependencies must not be nil")
	}
	cfg := Default()
	if deps.Config != nil {
		cfg = *deps.Config
	}
	timeout := deps.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	maxBodyBytes := deps.MaxBodyBytes
	if maxBodyBytes == 0 {
		maxBodyBytes = defaultMaxBodyBytes
	}
	effective := cfg.EffectiveProviders()
	providerOpts := make([]ProviderOptions, 0, len(effective))
	for i := range effective {
		entry := effective[i]
		item := ProviderOptions{
			Provider:             entry.Provider,
			CredentialRef:        entry.CredentialRef,
			AllowPrivateEndpoint: entry.AllowPrivateEndpoint,
			Timeout:              time.Duration(entry.Timeout),
		}
		if entry.Endpoint != "" {
			endpoint, err := entry.SearchEndpoint()
			if err != nil {
				return nil, fmt.Errorf("web search endpoint: %w", err)
			}
			item.Endpoint = endpoint.URL()
			if endpoint.Loopback {
				item.LoopbackAuthority = endpoint.Authority()
			}
		}
		providerOpts = append(providerOpts, item)
	}
	options := &Options{
		Providers:    providerOpts,
		Circuit:      cfg.Circuit,
		Timeout:      timeout,
		MaxResults:   cfg.MaxResults,
		MaxBodyBytes: maxBodyBytes,
		Resolver:     deps.Resolver,
		Logger:       deps.Logger,
		Telemetry:    deps.Telemetry,
		Now:          deps.Now,
	}
	adapter, err := NewAdapter(options)
	if err != nil {
		return nil, err
	}
	return &Module{adapter: adapter, config: cfg}, nil
}

func (m *Module) Tools() []toolbroker.ToolRegistration {
	if m == nil || m.adapter == nil {
		return nil
	}
	return []toolbroker.ToolRegistration{{
		Definition: ToolDefinition(),
		Adapter:    m.adapter,
		Rule:       ToolRule(),
	}}
}

func (m *Module) Adapter() toolbroker.Adapter {
	if m == nil {
		return nil
	}
	return m.adapter
}

func (m *Module) Secrets() []string {
	if m == nil {
		return nil
	}
	return m.config.ConfiguredSecrets()
}
