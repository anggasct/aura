package mcp

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"go.opentelemetry.io/otel/metric"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const HealthCheckID = "mcp"

type ModuleDeps struct {
	Config         *Config
	Plugins        []PluginServer
	Broker         *toolbroker.Broker
	DB             *sql.DB
	Resolver       egress.Resolver
	HTTPClient     *http.Client
	Vault          VaultStore
	SessionStarter SessionStarter
	Meters         metric.MeterProvider
	Capabilities   capability.Report
	Personas       []auraagent.Definition
	CheckTimeout   time.Duration
	TaintTracker   *workspace.Tracker
	AllowEmpty     bool
	Circuit        *resilience.CircuitConfig
	OnTransition   func(resilience.TransitionEvent)
	Logger         *slog.Logger
}

type Module struct {
	manager      *Manager
	servers      []ServerConfig
	operations   *Operations
	checkTimeout time.Duration
	logger       *slog.Logger
}

var _ operation.Provider = (*Module)(nil)

func New(ctx context.Context, deps *ModuleDeps) (*Module, error) {
	if deps == nil || deps.Broker == nil {
		return nil, Errorf(ErrConfigInvalid, "mcp module requires a tool broker")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	var servers []ServerConfig
	if deps.Config != nil {
		servers = deps.Config.Servers
	}
	if !deps.AllowEmpty && len(servers) == 0 && len(deps.Plugins) == 0 {
		return nil, Errorf(ErrConfigInvalid, "no mcp servers or plugins are configured")
	}
	mcpConfig := deps.Config
	if mcpConfig == nil {
		mcpConfig = &Config{}
	}
	var registry TrustRegistry
	if len(servers) > 0 || deps.DB != nil {
		sqliteRegistry, err := NewSQLiteTrustRegistry(deps.DB)
		if err != nil {
			return nil, err
		}
		registry = sqliteRegistry
	}
	httpClient := deps.HTTPClient
	if httpClient == nil {
		httpClient = NewHTTPClient(deps.Resolver)
	}
	starter := deps.SessionStarter
	if starter == nil {
		starter = NewSandboxSessionStarter(sandbox.Start)
	}
	var observer Observer
	if deps.Meters != nil {
		recorder, err := telemetry.NewMCPRecorder(deps.Meters)
		if err != nil {
			return nil, err
		}
		observer = NewTelemetryObserver(recorder)
	}
	manager, err := NewManager(&ManagerOptions{
		Config:            mcpConfig,
		Plugins:           deps.Plugins,
		Broker:            deps.Broker,
		TrustRegistry:     registry,
		HTTPClient:        httpClient,
		EndpointPolicy:    NewEndpointPolicy(deps.Resolver),
		SecretResolver:    NewSecretResolver(),
		Vault:             deps.Vault,
		SessionStarter:    starter,
		Observer:          observer,
		Logger:            logger,
		CapabilityChecker: deps.Capabilities.Require,
		TaintTracker:      deps.TaintTracker,
		Circuit:           deps.Circuit,
		OnTransition:      deps.OnTransition,
	})
	if err != nil {
		return nil, err
	}
	_ = manager.Start(ctx)
	running := 0
	statuses := manager.Statuses()
	for i := range statuses {
		if statuses[i].Code == "" {
			running++
		}
	}
	logger.InfoContext(ctx, "mcp servers started",
		"component", "mcp",
		"configured", len(statuses),
		"running", running,
		"degraded", len(statuses)-running,
	)
	var operations *Operations
	if registry != nil {
		operations, err = NewOperations(&OperationDeps{
			Servers:  servers,
			Registry: registry,
		})
		if err != nil {
			return nil, err
		}
	}
	mod := &Module{
		manager:      manager,
		servers:      slices.Clone(servers),
		operations:   operations,
		checkTimeout: deps.CheckTimeout,
		logger:       logger,
	}
	mod.WarnUnexposedPersonaTools(ctx, deps.Personas)
	return mod, nil
}

func (m *Module) HealthChecks() []health.RegisteredCheck {
	if m == nil || len(m.servers) == 0 {
		return nil
	}
	return []health.RegisteredCheck{
		{
			ID:          HealthCheckID,
			Checker:     NewServerChecker(m.servers, m.manager.Statuses),
			Timeout:     m.checkTimeout,
			Remediation: RemediationReviewServer,
		},
	}
}

func (m *Module) UpsertServer(ctx context.Context, srv *ServerConfig) error {
	if m == nil || m.manager == nil {
		return Errorf(ErrServerUnavailable, "mcp module is not available")
	}
	if err := m.manager.UpsertServer(ctx, srv); err != nil {
		return err
	}
	replaced := false
	for i := range m.servers {
		if m.servers[i].Name == srv.Name {
			m.servers[i] = *srv
			replaced = true
			break
		}
	}
	if !replaced {
		m.servers = append(m.servers, *srv)
	}
	return nil
}

func (m *Module) UpsertPlugin(ctx context.Context, srv *PluginServer, drainGrace time.Duration) error {
	if m == nil || m.manager == nil {
		return Errorf(ErrServerUnavailable, "mcp manager is not configured")
	}
	return m.manager.UpsertPlugin(ctx, srv, drainGrace)
}

func (m *Module) RemovePlugin(ctx context.Context, id string, drainGrace time.Duration) error {
	if m == nil || m.manager == nil {
		return Errorf(ErrServerUnavailable, "mcp manager is not configured")
	}
	return m.manager.RemovePlugin(ctx, id, drainGrace)
}

func (m *Module) Close(ctx context.Context) error {
	if m == nil || m.manager == nil {
		return nil
	}
	return m.manager.Close(ctx)
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) Manager() *Manager {
	if m == nil {
		return nil
	}
	return m.manager
}

func (m *Module) PluginStatuses() []PluginStatus {
	if m == nil || m.manager == nil {
		return nil
	}
	return m.manager.PluginStatuses()
}

func (m *Module) WarnUnexposedPersonaTools(ctx context.Context, personas []auraagent.Definition) {
	if m == nil || m.manager == nil {
		return
	}
	for i := range personas {
		persona := &personas[i]
		for _, entry := range m.manager.UnexposedEntries(persona.Tools) {
			m.logger.WarnContext(ctx, "persona lists an mcp tool its server does not expose",
				"component", "mcp",
				"persona", persona.ID,
				"tool", entry,
			)
		}
	}
}

var _ health.HealthProvider = (*Module)(nil)
