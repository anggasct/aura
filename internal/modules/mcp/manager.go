package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/workspace"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const toolVersion = "v1"

type ManagerOptions struct {
	Config            *Config
	Broker            *toolbroker.Broker
	TrustRegistry     TrustRegistry
	HTTPClient        *http.Client
	EndpointPolicy    EndpointPolicy
	SecretResolver    SecretResolver
	Vault             VaultStore
	SessionStarter    SessionStarter
	Observer          Observer
	Logger            *slog.Logger
	CapabilityChecker func([]string) error
	Plugins           []PluginServer
	TaintTracker      *workspace.Tracker
	Circuit           *resilience.CircuitConfig
	OnTransition      func(resilience.TransitionEvent)
}

type Manager struct {
	cfg               *Config
	broker            *toolbroker.Broker
	trustRegistry     TrustRegistry
	httpClient        *http.Client
	endpointPolicy    EndpointPolicy
	secretResolver    SecretResolver
	vault             VaultStore
	sessionStarter    SessionStarter
	observer          Observer
	logger            *slog.Logger
	capabilityChecker func([]string) error
	clients           map[string]*Client
	registeredTools   map[string][]string
	toolOwners        map[string]string
	failures          map[string]ErrorCode
	customTransports  map[string]sdk.Transport
	plugins           []PluginServer
	pluginDrift       map[string][]string
	pluginMu          map[string]*sync.Mutex
	taintTracker      *workspace.Tracker
	circuit           *resilience.CircuitConfig
	onTransition      func(resilience.TransitionEvent)
	mu                sync.Mutex
	closed            bool
}

type ServerStatus struct {
	Name             string
	Transport        string
	Code             ErrorCode
	Connected        bool
	Tools            []string
	CircuitState     resilience.CircuitState
	Quarantined      bool
	QuarantineReason string
	NextProbeAt      time.Time
}

const (
	startConcurrency       = 4
	maxExposedToolNameSize = 64
	defaultToolSchema      = `{"type":"object"}`
)

func NewManager(opts *ManagerOptions) (*Manager, error) {
	if opts == nil {
		return nil, Errorf(ErrConfigInvalid, "manager options are required")
	}
	if opts.Config == nil {
		return nil, Errorf(ErrConfigInvalid, "mcp configuration is required")
	}
	if opts.Broker == nil {
		return nil, Errorf(ErrConfigInvalid, "tool broker is required")
	}
	registry := opts.TrustRegistry
	if registry == nil {
		registry = NewMemoryTrustRegistry()
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if err := validatePluginServers(opts.Plugins, opts.Config); err != nil {
		return nil, err
	}

	return &Manager{
		cfg:               opts.Config,
		broker:            opts.Broker,
		trustRegistry:     registry,
		httpClient:        opts.HTTPClient,
		endpointPolicy:    opts.EndpointPolicy,
		secretResolver:    opts.SecretResolver,
		vault:             opts.Vault,
		sessionStarter:    opts.SessionStarter,
		observer:          opts.Observer,
		logger:            opts.Logger,
		capabilityChecker: opts.CapabilityChecker,
		taintTracker:      opts.TaintTracker,
		circuit:           opts.Circuit,
		onTransition:      opts.OnTransition,
		clients:           make(map[string]*Client),
		registeredTools:   make(map[string][]string),
		toolOwners:        make(map[string]string),
		failures:          make(map[string]ErrorCode),
		customTransports:  make(map[string]sdk.Transport),
		plugins:           clonePluginServers(opts.Plugins),
		pluginDrift:       make(map[string][]string),
		pluginMu:          make(map[string]*sync.Mutex),
	}, nil
}

func (m *Manager) SetCustomTransport(serverName string, transport sdk.Transport) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.customTransports[serverName] = transport
}

func (m *Manager) Statuses() []ServerStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	statuses := make([]ServerStatus, 0, len(m.cfg.Servers))
	for i := range m.cfg.Servers {
		server := &m.cfg.Servers[i]
		status := ServerStatus{Name: server.Name, Transport: server.Transport, Code: ErrServerUnavailable}
		if client, running := m.clients[server.Name]; running {
			status.Code = ""
			status.Connected = client.Connected()
			status.Tools = slices.Clone(m.registeredTools[server.Name])
			snap := client.CircuitSnapshot()
			status.CircuitState = snap.State
			status.Quarantined = snap.Quarantined
			status.QuarantineReason = snap.QuarantineReason
			status.NextProbeAt = snap.OpenUntil
		} else if code, failed := m.failures[server.Name]; failed {
			status.Code = code
		}
		statuses = append(statuses, status)
	}
	return statuses
}

func (m *Manager) ResetDependency(key string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	client, ok := m.clients[key]
	m.mu.Unlock()
	if !ok || client == nil {
		return false
	}
	client.ResetCircuit()
	return true
}

func (m *Manager) UnexposedEntries(entries []string) []string {
	statuses := m.Statuses()
	registered := make(map[string]bool)
	running := make(map[string]bool)
	for i := range statuses {
		if statuses[i].Code != "" {
			continue
		}
		running[statuses[i].Name] = true
		for _, name := range statuses[i].Tools {
			registered[name] = true
		}
	}
	var unexposed []string
	for _, entry := range entries {
		if !tools.IsMCPEntry(entry) || registered[entry] {
			continue
		}
		namesServer, namesTool := false, false
		for server := range running {
			serverEntry := tools.MCPServerEntry(server)
			if entry == serverEntry {
				namesServer = true
			} else if strings.HasPrefix(entry, serverEntry+"_") {
				namesTool = true
			}
		}
		if namesTool && !namesServer {
			unexposed = append(unexposed, entry)
		}
	}
	return unexposed
}

func (m *Manager) Start(ctx context.Context) error {
	if ctx == nil {
		return Errorf(ErrConfigInvalid, "context must not be nil")
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Errorf(ErrServerUnavailable, "manager is closed")
	}
	targets := make([]startTarget, 0, len(m.cfg.Servers)+len(m.plugins))
	for i := range m.cfg.Servers {
		server := m.cfg.Servers[i]
		targets = append(targets, startTarget{key: server.Name, server: &server})
	}
	for i := range m.plugins {
		plugin := clonePluginServer(&m.plugins[i])
		server := plugin.Server
		server.Name = pluginServerName(plugin.ID)
		targets = append(targets, startTarget{key: pluginKey(plugin.ID), server: &server, plugin: &plugin})
	}
	transports := maps.Clone(m.customTransports)
	m.mu.Unlock()

	errs := make([]error, len(targets))
	var group errgroup.Group
	group.SetLimit(startConcurrency)
	for i := range targets {
		group.Go(func() error {
			target := &targets[i]
			err := m.startServer(ctx, target, transports[target.key])
			m.recordOutcome(ctx, target.key, err)
			errs[i] = err
			return nil
		})
	}
	_ = group.Wait()
	return errors.Join(errs...)
}

func (m *Manager) recordOutcome(ctx context.Context, serverName string, err error) {
	if err == nil {
		return
	}
	code, ok := fault.CodeOf[ErrorCode](err)
	if !ok {
		code = ErrServerUnavailable
	}
	m.mu.Lock()
	m.failures[serverName] = code
	m.mu.Unlock()
	m.logger.WarnContext(ctx, "server start failed",
		"component", "mcp_manager",
		"server", serverName,
		"code", string(code),
	)
}

func (m *Manager) startServer(ctx context.Context, target *startTarget, transport sdk.Transport) error {
	serverCfg := target.server
	if m.capabilityChecker != nil && len(serverCfg.Capabilities) > 0 {
		if err := m.capabilityChecker(serverCfg.Capabilities); err != nil {
			return Wrap(ErrCapabilityUnavailable, err, "server "+serverCfg.Name+": required capabilities unavailable")
		}
	}

	if target.plugin == nil {
		if err := m.requireConfigTrust(ctx, serverCfg); err != nil {
			return err
		}
	}

	options := []ClientOption{
		WithHTTPClient(m.httpClient),
		WithEndpointPolicy(m.endpointPolicy),
		WithSecretResolver(m.secretResolver),
		WithVaultStore(m.vault),
		WithSessionStarter(m.sessionStarter),
		WithObserver(m.observer),
	}
	kind := resilience.DependencyMCP
	depID := serverCfg.Name
	if target.plugin != nil {
		kind = resilience.DependencyPlugin
		depID = target.plugin.ID
		options = append(options, WithRequestAuthorizer(target.plugin.Authorizer))
	}
	circuitCfg := effectiveServerCircuitConfig(serverCfg, m.circuit)
	options = append(options, WithCircuitConfig(kind, depID, circuitCfg, nil, m.onTransition))
	client, err := NewClient(serverCfg, m.logger, options...)
	if err != nil {
		return err
	}
	if err := client.Connect(ctx, transport); err != nil {
		_ = client.Close(ctx)
		return err
	}
	discovered, err := client.DiscoverTools(ctx)
	if err != nil {
		_ = client.Close(ctx)
		return err
	}
	var drift []string
	if target.plugin != nil {
		discovered, drift = splitApprovedTools(discovered, target.plugin.Tools)
	} else if err := m.pinToolSurface(ctx, serverCfg, discovered); err != nil {
		_ = client.Close(ctx)
		return err
	}

	registered, err := m.registerTools(ctx, client, target, discovered)
	if err != nil {
		_ = client.Close(ctx)
		return err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.unregister(registered)
		_ = client.Close(ctx)
		return Errorf(ErrServerUnavailable, "manager is closed")
	}
	previous := m.clients[target.key]
	previousTools := m.registeredTools[target.key]
	m.clients[target.key] = client
	m.registeredTools[target.key] = registered
	delete(m.failures, target.key)
	if target.plugin != nil {
		m.pluginDrift[target.plugin.ID] = drift
	}
	m.mu.Unlock()
	if previous != nil {
		m.unregisterStale(previousTools, registered)
		_ = previous.Close(ctx)
	}

	m.logger.InfoContext(ctx, "server tools registered",
		"component", "mcp_manager",
		"server", target.key,
		"tool_count", len(registered),
	)
	if len(drift) > 0 {
		m.logger.WarnContext(ctx, "plugin offers tools it was not approved for",
			"component", "mcp_manager",
			"server", target.key,
			"hidden_count", len(drift),
		)
	}
	return nil
}

func (m *Manager) requireConfigTrust(ctx context.Context, serverCfg *ServerConfig) error {
	configDigest, err := ComputeConfigDigest(serverCfg)
	if err != nil {
		return err
	}
	approved, err := m.trustRegistry.IsConfigTrusted(ctx, serverCfg.Name, configDigest)
	if err != nil {
		return Errorf(ErrTrustRequired, "server %q trust registry is unavailable", serverCfg.Name)
	}
	if !approved {
		return Errorf(ErrTrustRequired, "server %q requires owner approval before it is started", serverCfg.Name)
	}
	return nil
}

func (m *Manager) pinToolSurface(ctx context.Context, serverCfg *ServerConfig, discovered []DiscoveredTool) error {
	digest, err := ComputeTrustDigest(serverCfg, discovered)
	if err != nil {
		return err
	}
	trusted, err := m.trustRegistry.IsTrusted(ctx, serverCfg.Name, digest)
	if err != nil {
		return Errorf(ErrTrustRequired, "server %q trust registry is unavailable", serverCfg.Name)
	}
	if trusted {
		return nil
	}
	record, err := m.trustRegistry.GetTrust(ctx, serverCfg.Name)
	if err != nil && !errors.Is(err, ErrTrustNotFound) {
		return Errorf(ErrTrustRequired, "server %q trust registry is unavailable", serverCfg.Name)
	}
	firstDiscovery := err != nil || record.Digest == ""
	toolNames := make([]string, 0, len(discovered))
	for i := range discovered {
		toolNames = append(toolNames, discovered[i].Name)
	}
	if err := m.trustRegistry.SaveSessionTrust(ctx, serverCfg.Name, digest, serverCfg.Capabilities, toolNames); err != nil {
		return Errorf(ErrTrustRequired, "server %q could not record its tool surface", serverCfg.Name)
	}
	if !firstDiscovery {
		return Errorf(ErrTrustRequired, "server %q tool surface changed since approval", serverCfg.Name)
	}
	if err := m.trustRegistry.Approve(ctx, serverCfg.Name, digest); err != nil {
		return Errorf(ErrTrustRequired, "server %q could not pin its tool surface", serverCfg.Name)
	}
	return nil
}

func (m *Manager) registerTools(ctx context.Context, client *Client, target *startTarget, discovered []DiscoveredTool) ([]string, error) {
	serverCfg := target.server
	registered := make([]string, 0, len(discovered))
	var pluginRegs []toolbroker.ToolRegistration
	if target.plugin != nil {
		pluginRegs = make([]toolbroker.ToolRegistration, 0, len(discovered))
	}
	for i := range discovered {
		tool := &discovered[i]
		namespaced := FormatToolName(serverCfg.Name, tool.Name)
		var pluginRef *tools.PluginRef
		var display []string
		exactDisplay := true
		var noStandingGrant bool
		if target.plugin != nil {
			namespaced = tools.PluginToolWireName(target.plugin.ID, tool.Name)
			approved, _ := target.plugin.approvedTool(tool.Name)
			pluginRef = &tools.PluginRef{ID: target.plugin.ID, Description: approved.Description}
			display = slices.Clone(approved.Display)
			exactDisplay = approved.ExactDisplay
			noStandingGrant = approved.NoStandingGrant
		}
		if len(namespaced) > maxExposedToolNameSize {
			m.logger.WarnContext(ctx, "tool skipped because its exposed name is too long",
				"component", "mcp_manager",
				"server", target.key,
				"tool", tool.Name,
			)
			continue
		}
		if !m.claimToolName(namespaced, target.key) {
			m.logger.WarnContext(ctx, "tool skipped because another server provides the same exposed name",
				"component", "mcp_manager",
				"server", target.key,
				"tool", tool.Name,
			)
			continue
		}
		schema := tool.InputSchema
		if !hasToolSchema(schema) {
			schema = json.RawMessage(defaultToolSchema)
		}
		def := tools.Definition{
			Name:                 namespaced,
			Version:              toolVersion,
			Server:               serverNameFor(target),
			Plugin:               pluginRef,
			Display:              display,
			ExactDisplay:         exactDisplay,
			NoStandingGrant:      noStandingGrant,
			Schema:               schema,
			RequiredCapabilities: slices.Clone(serverCfg.Capabilities),
			RequiresApproval:     true,
			Effectful:            true,
			SafetyGroup:          tools.SafetyGroupAppTool,
			Validator:            MakeValidator(tool.InputSchema, int64(serverCfg.MaxMessageSize)),
		}
		rule := approval.Rule{
			ToolName:             namespaced,
			ToolVersion:          toolVersion,
			RequiresApproval:     true,
			RequiredCapabilities: slices.Clone(serverCfg.Capabilities),
			AllowedTrust: []approval.TrustLabel{
				approval.TrustOwnerInput,
				approval.TrustTrustedConfiguration,
				approval.TrustDerivedUntrusted,
			},
			Constraints: approval.Constraints{
				MaxOutputBytes: int64(serverCfg.MaxMessageSize),
				Timeout:        time.Duration(serverCfg.RequestTimeout),
			},
		}
		adapter := NewAdapterWithTracker(client, tool.Name, int64(serverCfg.MaxMessageSize), m.taintTracker)
		if target.plugin != nil {
			pluginRegs = append(pluginRegs, toolbroker.ToolRegistration{
				Definition: def,
				Adapter:    adapter,
				Rule:       rule,
			})
			registered = append(registered, namespaced)
			continue
		}
		if err := m.broker.RegisterTool(&def, adapter, &rule); err != nil {
			m.releaseToolName(namespaced)
			m.unregister(registered)
			return nil, Wrap(ErrServerUnavailable, err, "failed to register tool in broker")
		}
		registered = append(registered, namespaced)
	}
	if target.plugin != nil {
		if err := m.broker.ReplacePluginTools(target.plugin.ID, pluginRegs); err != nil {
			for _, name := range registered {
				m.releaseToolName(name)
			}
			return nil, Wrap(ErrServerUnavailable, err, "failed to register plugin tools in broker")
		}
	}
	return registered, nil
}

const defaultMCPDrainGrace = 15 * time.Second

func (m *Manager) pluginLock(id string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.pluginMu == nil {
		m.pluginMu = make(map[string]*sync.Mutex)
	}
	lock, ok := m.pluginMu[id]
	if !ok {
		lock = &sync.Mutex{}
		m.pluginMu[id] = lock
	}
	return lock
}

func (m *Manager) UpsertServer(ctx context.Context, srv *ServerConfig) error {
	if ctx == nil {
		return Errorf(ErrConfigInvalid, "context must not be nil")
	}
	if srv == nil || strings.TrimSpace(srv.Name) == "" {
		return Errorf(ErrConfigInvalid, "server config with name is required")
	}
	if err := ValidateServer(srv, srv.Name); err != nil {
		return err
	}
	cloned := *srv
	cloned.Args = slices.Clone(srv.Args)
	cloned.ReadOnlyPaths = slices.Clone(srv.ReadOnlyPaths)
	cloned.EgressHosts = slices.Clone(srv.EgressHosts)
	cloned.Capabilities = slices.Clone(srv.Capabilities)
	if srv.Environment != nil {
		cloned.Environment = maps.Clone(srv.Environment)
	}
	key := cloned.Name

	lock := m.pluginLock("mcp:" + key)
	lock.Lock()
	defer lock.Unlock()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Errorf(ErrServerUnavailable, "manager is closed")
	}
	oldClient := m.clients[key]
	oldTools := slices.Clone(m.registeredTools[key])
	delete(m.clients, key)
	delete(m.registeredTools, key)
	delete(m.failures, key)
	for _, name := range oldTools {
		delete(m.toolOwners, name)
	}
	replaced := false
	for i := range m.cfg.Servers {
		if m.cfg.Servers[i].Name == cloned.Name {
			m.cfg.Servers[i] = cloned
			replaced = true
			break
		}
	}
	if !replaced {
		m.cfg.Servers = append(m.cfg.Servers, cloned)
	}
	transport := m.customTransports[key]
	m.mu.Unlock()

	if oldClient != nil {
		_ = oldClient.DrainAndClose(ctx, defaultMCPDrainGrace)
	}
	if m.trustRegistry != nil {
		if digest, dErr := ComputeConfigDigest(&cloned); dErr == nil {
			_ = m.trustRegistry.ApproveConfig(ctx, cloned.Name, digest)
		}
	}
	target := startTarget{key: key, server: &cloned}
	err := m.startServer(ctx, &target, transport)
	if err != nil {
		m.recordOutcome(ctx, key, err)
		return err
	}
	return nil
}

func (m *Manager) UpsertPlugin(ctx context.Context, srv *PluginServer, drainGrace time.Duration) error {
	if ctx == nil {
		return Errorf(ErrConfigInvalid, "context must not be nil")
	}
	if srv == nil {
		return Errorf(ErrConfigInvalid, "plugin server is required")
	}
	if err := validatePluginServers([]PluginServer{*srv}, m.cfg); err != nil {
		return err
	}
	if drainGrace <= 0 {
		drainGrace = defaultMCPDrainGrace
	}
	cloned := clonePluginServer(srv)
	key := pluginKey(cloned.ID)

	lock := m.pluginLock(cloned.ID)
	lock.Lock()
	defer lock.Unlock()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Errorf(ErrServerUnavailable, "manager is closed")
	}
	oldClient := m.clients[key]
	oldTools := slices.Clone(m.registeredTools[key])
	delete(m.clients, key)
	delete(m.registeredTools, key)
	delete(m.failures, key)
	delete(m.pluginDrift, cloned.ID)
	for _, name := range oldTools {
		delete(m.toolOwners, name)
	}
	replaced := false
	for i := range m.plugins {
		if m.plugins[i].ID == cloned.ID {
			m.plugins[i] = cloned
			replaced = true
			break
		}
	}
	if !replaced {
		m.plugins = append(m.plugins, cloned)
	}
	transport := m.customTransports[key]
	m.mu.Unlock()

	_ = m.broker.ReplacePluginTools(cloned.ID, nil)
	if oldClient != nil {
		_ = oldClient.DrainAndClose(ctx, drainGrace)
	}

	server := cloned.Server
	server.Name = pluginServerName(cloned.ID)
	target := startTarget{key: key, server: &server, plugin: &cloned}
	err := m.startServer(ctx, &target, transport)
	if err != nil {
		_ = m.broker.ReplacePluginTools(cloned.ID, nil)
		m.recordOutcome(ctx, key, err)
		return err
	}
	return nil
}

func (m *Manager) RemovePlugin(ctx context.Context, id string, drainGrace time.Duration) error {
	if ctx == nil {
		return Errorf(ErrConfigInvalid, "context must not be nil")
	}
	if strings.TrimSpace(id) == "" {
		return Errorf(ErrConfigInvalid, "plugin id is required")
	}
	if drainGrace <= 0 {
		drainGrace = defaultMCPDrainGrace
	}
	key := pluginKey(id)

	lock := m.pluginLock(id)
	lock.Lock()
	defer lock.Unlock()

	_ = m.broker.ReplacePluginTools(id, nil)

	m.mu.Lock()
	oldClient := m.clients[key]
	oldTools := slices.Clone(m.registeredTools[key])
	delete(m.clients, key)
	delete(m.registeredTools, key)
	delete(m.failures, key)
	delete(m.pluginDrift, id)
	for _, name := range oldTools {
		delete(m.toolOwners, name)
	}
	m.plugins = slices.DeleteFunc(m.plugins, func(p PluginServer) bool {
		return p.ID == id
	})
	m.mu.Unlock()

	if oldClient != nil {
		return oldClient.DrainAndClose(ctx, drainGrace)
	}
	return nil
}

func serverNameFor(target *startTarget) string {
	if target.plugin != nil {
		return ""
	}
	return target.server.Name
}

func (m *Manager) claimToolName(namespaced, serverName string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if owner, taken := m.toolOwners[namespaced]; taken && owner != serverName {
		return false
	}
	m.toolOwners[namespaced] = serverName
	return true
}

func (m *Manager) releaseToolName(namespaced string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.toolOwners, namespaced)
}

func (m *Manager) unregister(names []string) {
	for _, name := range names {
		m.broker.UnregisterTool(name, toolVersion)
		m.releaseToolName(name)
	}
}

func (m *Manager) unregisterStale(previous, current []string) {
	for _, name := range previous {
		if slices.Contains(current, name) {
			continue
		}
		m.broker.UnregisterTool(name, toolVersion)
		m.releaseToolName(name)
	}
}

func (m *Manager) Close(ctx context.Context) error {
	if ctx == nil {
		return Errorf(ErrConfigInvalid, "context must not be nil")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true

	var errs []error
	for serverName, toolNames := range m.registeredTools {
		for _, name := range toolNames {
			m.broker.UnregisterTool(name, toolVersion)
			delete(m.toolOwners, name)
		}
		delete(m.registeredTools, serverName)
	}

	for serverName, client := range m.clients {
		if err := client.Close(ctx); err != nil {
			errs = append(errs, err)
		}
		delete(m.clients, serverName)
	}

	return errors.Join(errs...)
}
