package connector

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	toolVersion      = "v1"
	startConcurrency = 4
	defaultSchema    = `{"type":"object"}`
)

type SchemaValidator func(schema json.RawMessage, maxBytes int64) func(json.RawMessage) (json.RawMessage, error)

type ManagerOptions struct {
	Plugins           []Config
	Broker            *toolbroker.Broker
	Starter           Starter
	HTTPClient        *http.Client
	BrowserOpener     BrowserOpener
	Validator         SchemaValidator
	CapabilityChecker func([]string) error
	Logger            *slog.Logger
	TaintTracker      *workspace.Tracker
	Circuit           *resilience.CircuitConfig
	Now               func() time.Time
	OnTransition      func(resilience.TransitionEvent)
}

type Status struct {
	ID               string
	Code             ErrorCode
	Connected        bool
	Tools            []string
	Drift            []string
	CircuitState     resilience.CircuitState
	Quarantined      bool
	QuarantineReason string
	NextProbeAt      time.Time
}

type entry struct {
	cfg        Config
	host       *host
	registered []string
	drift      []string
	code       ErrorCode
	started    bool
}

type Manager struct {
	broker        *toolbroker.Broker
	starter       Starter
	client        *http.Client
	browserOpener BrowserOpener
	validator     SchemaValidator
	capability    func([]string) error
	logger        *slog.Logger
	taintTracker  *workspace.Tracker
	circuit       *resilience.CircuitConfig
	now           func() time.Time
	onTransition  func(resilience.TransitionEvent)

	mu       sync.Mutex
	entries  []*entry
	pluginMu map[string]*sync.Mutex
	closed   bool
}

func NewManager(opts *ManagerOptions) (*Manager, error) {
	if opts == nil || opts.Broker == nil || opts.Starter == nil || opts.HTTPClient == nil || opts.Validator == nil {
		return nil, Errorf(ErrConfigInvalid, "a broker, a session starter, an http client and a schema validator are required")
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	manager := &Manager{
		broker: opts.Broker, starter: opts.Starter, client: opts.HTTPClient, browserOpener: opts.BrowserOpener, validator: opts.Validator,
		capability: opts.CapabilityChecker, logger: logger, taintTracker: opts.TaintTracker,
		pluginMu: make(map[string]*sync.Mutex),
		circuit:  opts.Circuit, now: opts.Now, onTransition: opts.OnTransition,
	}
	seen := make(map[string]bool, len(opts.Plugins))
	for i := range opts.Plugins {
		cfg := &opts.Plugins[i]
		if err := validateConfig(cfg); err != nil || seen[cfg.ID] {
			return nil, Errorf(ErrConfigInvalid, "a connector plugin configuration is not valid")
		}
		seen[cfg.ID] = true
		manager.entries = append(manager.entries, &entry{cfg: cloneConfig(cfg)})
	}
	return manager, nil
}

func validateConfig(cfg *Config) error {
	if !auraagent.ValidPluginID(cfg.ID) || cfg.Executable == "" || cfg.WorkingDir == "" || cfg.Auth == nil {
		return errors.New("identity, executable, working directory and auth are required")
	}
	if cfg.StartupTimeout <= 0 || cfg.RequestTimeout <= 0 || cfg.MaxMessageBytes <= 0 {
		return errors.New("timeouts and the message bound must be positive")
	}
	if cfg.Kind == BackendKindBrowser && len(cfg.Egress) == 0 {
		return errors.New("browser backend requires at least one approved egress host")
	}
	names := make(map[string]bool, len(cfg.Tools))
	for i := range cfg.Tools {
		if !toolNamePattern.MatchString(cfg.Tools[i].Name) || names[cfg.Tools[i].Name] || tools.ValidateDisplayNames(cfg.Tools[i].Display) != nil {
			return errors.New("tool names must be valid and unique")
		}
		names[cfg.Tools[i].Name] = true
	}
	return nil
}

func cloneConfig(cfg *Config) Config {
	clone := *cfg
	clone.Arguments = slices.Clone(cfg.Arguments)
	clone.ReadOnlyPaths = slices.Clone(cfg.ReadOnlyPaths)
	clone.Capabilities = slices.Clone(cfg.Capabilities)
	clone.Egress = slices.Clone(cfg.Egress)
	clone.AuthHosts = slices.Clone(cfg.AuthHosts)
	clone.Tools = slices.Clone(cfg.Tools)
	for i := range clone.Tools {
		clone.Tools[i].Display = slices.Clone(clone.Tools[i].Display)
	}
	return clone
}

func (m *Manager) Start(ctx context.Context) error {
	if ctx == nil {
		return Errorf(ErrConfigInvalid, "a context is required")
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Errorf(ErrBackendUnavailable, "the manager is closed")
	}
	entries := slices.Clone(m.entries)
	m.mu.Unlock()
	errs := make([]error, len(entries))
	var group errgroup.Group
	group.SetLimit(startConcurrency)
	for i := range entries {
		group.Go(func() error {
			if fail := m.startPlugin(ctx, entries[i]); fail != nil {
				errs[i] = fail
			}
			return nil
		})
	}
	_ = group.Wait()
	return errors.Join(errs...)
}

func (m *Manager) startPlugin(ctx context.Context, e *entry) error {
	fail := m.bringUp(ctx, e)
	if fail == nil {
		return nil
	}
	m.mu.Lock()
	e.code = ErrBackendUnavailable
	m.mu.Unlock()
	m.logger.WarnContext(ctx, "connector plugin start failed", "component", "plugin_connector", "plugin", e.cfg.ID, "code", string(fail.code))
	return Wrap(ErrBackendUnavailable, fail, "the plugin could not start")
}

func (m *Manager) bringUp(ctx context.Context, e *entry) *callFailure {
	if m.capability != nil && len(e.cfg.Capabilities) > 0 {
		if err := m.capability(e.cfg.Capabilities); err != nil {
			return wrapFailure(ErrBackendUnavailable, err, "a required capability is unavailable")
		}
	}
	runner := newHostWithOptions(&e.cfg, m.starter, m.client, m.browserOpener, m.logger, m.circuit, m.now, m.onTransition)
	described, fail := runner.describe(ctx)
	if fail != nil {
		_ = runner.close(ctx)
		return fail
	}
	exposed, drift := splitApproved(described, e.cfg.Tools)
	registered, err := m.register(runner, &e.cfg, exposed)
	if err != nil {
		_ = runner.close(ctx)
		return wrapFailure(ErrBackendUnavailable, err, "the tools could not be registered")
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.unregister(registered)
		_ = runner.close(ctx)
		return failf(ErrBackendUnavailable, "the manager is closed")
	}
	e.host, e.registered, e.drift, e.started, e.code = runner, registered, drift, true, ""
	m.mu.Unlock()
	m.logger.InfoContext(ctx, "connector tools registered", "component", "plugin_connector", "plugin", e.cfg.ID, "tool_count", len(registered), "hidden_count", len(drift))
	return nil
}

func splitApproved(described []describedTool, approved []Tool) (exposed []describedTool, drift []string) {
	for i := range described {
		index := slices.IndexFunc(approved, func(tool Tool) bool { return tool.Name == described[i].Name })
		if index >= 0 && tools.CheckExactDisplaySchema(approved[index].Display, approved[index].ExactDisplay, described[i].InputSchema) == nil {
			exposed = append(exposed, described[i])
			continue
		}
		drift = append(drift, described[i].Name)
	}
	return exposed, drift
}

func (m *Manager) register(runner *host, cfg *Config, exposed []describedTool) ([]string, error) {
	regs := make([]toolbroker.ToolRegistration, 0, len(exposed))
	registered := make([]string, 0, len(exposed))
	for i := range exposed {
		approved := cfg.Tools[slices.IndexFunc(cfg.Tools, func(tool Tool) bool { return tool.Name == exposed[i].Name })]
		wire := tools.PluginToolWireName(cfg.ID, approved.Name)
		if len(wire) > tools.MaxPluginToolWireLen {
			return nil, errors.New("a tool name is too long")
		}
		schema := exposed[i].InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(defaultSchema)
		}
		actionCat := approved.ActionCategory
		if actionCat == tools.ActionCategoryNone {
			actionCat = tools.InferPluginActionCategory(cfg.ID, approved.Name, approved.Effect)
		}
		definition := tools.Definition{
			Name:                 wire,
			Version:              toolVersion,
			Plugin:               &tools.PluginRef{ID: cfg.ID, Description: approved.Description},
			Display:              slices.Clone(approved.Display),
			ExactDisplay:         approved.ExactDisplay,
			NoStandingGrant:      approved.NoStandingGrant,
			Schema:               schema,
			RequiredCapabilities: slices.Clone(cfg.Capabilities),
			RequiresApproval:     approved.Effect,
			Effectful:            approved.Effect,
			ActionCategory:       actionCat,
			SafetyGroup:          tools.SafetyGroupAppTool,
			Validator:            m.validator(schema, cfg.MaxMessageBytes),
		}
		rule := approval.Rule{
			ToolName:             wire,
			ToolVersion:          toolVersion,
			RequiresApproval:     approved.Effect,
			RequiredCapabilities: slices.Clone(cfg.Capabilities),
			AllowedTrust: []approval.TrustLabel{
				approval.TrustOwnerInput,
				approval.TrustTrustedConfiguration,
				approval.TrustDerivedUntrusted,
			},
			Constraints: approval.Constraints{MaxOutputBytes: cfg.MaxMessageBytes, Timeout: cfg.RequestTimeout},
		}
		regs = append(regs, toolbroker.ToolRegistration{
			Definition: definition,
			Adapter:    adapter(runner, &approved, m.taintTracker),
			Rule:       rule,
		})
		registered = append(registered, wire)
	}
	if err := m.broker.ReplacePluginTools(cfg.ID, regs); err != nil {
		return nil, err
	}
	return registered, nil
}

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

func (m *Manager) UpsertPlugin(ctx context.Context, cfg *Config, drainGrace time.Duration) error {
	if ctx == nil {
		return Errorf(ErrConfigInvalid, "a context is required")
	}
	if cfg == nil || validateConfig(cfg) != nil {
		return Errorf(ErrConfigInvalid, "a connector plugin configuration is not valid")
	}
	if drainGrace <= 0 {
		drainGrace = defaultDrainGrace
	}
	cloned := cloneConfig(cfg)

	lock := m.pluginLock(cloned.ID)
	lock.Lock()
	defer lock.Unlock()

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Errorf(ErrBackendUnavailable, "the manager is closed")
	}
	var target *entry
	var oldHost *host
	for _, e := range m.entries {
		if e.cfg.ID != cloned.ID {
			continue
		}
		target = e
		oldHost = e.host
		e.host = nil
		e.started = false
		e.registered = nil
		e.drift = nil
		break
	}
	if target == nil {
		target = &entry{cfg: cloned}
		m.entries = append(m.entries, target)
	} else {
		target.cfg = cloned
	}
	m.mu.Unlock()

	_ = m.broker.ReplacePluginTools(cloned.ID, nil)
	if oldHost != nil {
		_ = oldHost.drainAndClose(ctx, drainGrace)
	}

	if fail := m.bringUp(ctx, target); fail != nil {
		_ = m.broker.ReplacePluginTools(cloned.ID, nil)
		m.mu.Lock()
		target.code = ErrBackendUnavailable
		target.started = false
		target.host = nil
		m.mu.Unlock()
		m.logger.WarnContext(ctx, "connector plugin upsert failed", "component", "plugin_connector", "plugin", cloned.ID, "code", string(fail.code))
		return Wrap(ErrBackendUnavailable, fail, "the plugin could not start")
	}
	return nil
}

func (m *Manager) RemovePlugin(ctx context.Context, id string, drainGrace time.Duration) error {
	if ctx == nil {
		return Errorf(ErrConfigInvalid, "a context is required")
	}
	if !auraagent.ValidPluginID(id) {
		return Errorf(ErrConfigInvalid, "a valid plugin id is required")
	}
	if drainGrace <= 0 {
		drainGrace = defaultDrainGrace
	}

	lock := m.pluginLock(id)
	lock.Lock()
	defer lock.Unlock()

	_ = m.broker.ReplacePluginTools(id, nil)

	m.mu.Lock()
	var oldHost *host
	m.entries = slices.DeleteFunc(m.entries, func(e *entry) bool {
		if e.cfg.ID == id {
			oldHost = e.host
			return true
		}
		return false
	})
	m.mu.Unlock()

	if oldHost != nil {
		return oldHost.drainAndClose(ctx, drainGrace)
	}
	return nil
}

func (m *Manager) unregister(names []string) {
	for _, name := range names {
		m.broker.UnregisterTool(name, toolVersion)
	}
}

func adapter(runner *host, tool *Tool, tracker *workspace.Tracker) toolbroker.Adapter {
	return func(ctx context.Context, request *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
		var effectScope workspace.EffectScope
		if tool.Effect {
			effectScope = tracker.BeginEffect(ctx, request.Tainted, request.TaintSource, request.SessionID)
		}
		output, fail := runner.invoke(ctx, &call{tool: tool, arguments: request.Arguments, idempotencyKey: request.IdempotencyKey})
		if tool.Effect {
			tracker.EndEffect(context.WithoutCancel(ctx), &effectScope)
		}
		if fail != nil {
			return toolbroker.ToolResult{}, toolFailure(tool, fail)
		}
		return toolbroker.ToolResult{
			ToolName: request.ToolName, ToolVersion: request.ToolVersion, Class: toolbroker.ResultOK, Untrusted: true, Output: output,
		}, nil
	}
}

func contextCause(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	}
	return nil
}

func toolFailure(tool *Tool, fail *callFailure) error {
	if tool.Effect && fail.requestSent {
		return fault.Wrap(toolbroker.ResultExecutionFailed, "plugin tool outcome is unknown and the request was not retried: "+fail.Public(), contextCause(fail.cause))
	}
	if fail.code == ErrCircuitOpen {
		npCode := string(resilience.ErrCircuitOpen)
		causeCode := resilience.ErrCircuitOpen
		if fault.HasCode(fail.cause, resilience.ErrQuarantined) {
			npCode = string(resilience.ErrQuarantined)
			causeCode = resilience.ErrQuarantined
		}
		failure := fault.Wrap(toolbroker.ResultExecutionFailed, "plugin tool failed: "+fail.Public(), fault.New(causeCode, string(causeCode)))
		return toolbroker.NotPerformed(npCode, failure)
	}
	cause := contextCause(fail.cause)
	if cause == nil {
		var he resilience.HTTPStatusError
		if errors.As(fail.cause, &he) {
			if ok, _ := resilience.IsTransientHTTPStatus(he.HTTPStatusCode()); ok {
				cause = transientHTTPStatusFault{status: he.HTTPStatusCode()}
			}
		} else if fail.code == ErrBackendUnavailable {
			cause = transientBackendFault{}
		}
	}
	failure := fault.Wrap(toolbroker.ResultExecutionFailed, "plugin tool failed: "+fail.Public(), cause)
	if tool.Effect {
		return toolbroker.NotPerformed(string(fail.code), failure)
	}
	return failure
}

func (m *Manager) Statuses() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	statuses := make([]Status, 0, len(m.entries))
	for _, e := range m.entries {
		status := Status{ID: e.cfg.ID, Code: e.code}
		if e.started {
			status.Connected = e.host.alive.Load()
			status.Tools = slices.Clone(e.registered)
			status.Drift = slices.Clone(e.drift)
			if e.host != nil && e.host.supervisor != nil {
				snap := e.host.supervisor.Snapshot()
				status.CircuitState = snap.State
				status.Quarantined = snap.Quarantined
				status.QuarantineReason = snap.QuarantineReason
				status.NextProbeAt = snap.OpenUntil
			}
		} else if e.code == "" {
			status.Code = ErrBackendUnavailable
		}
		statuses = append(statuses, status)
	}
	return statuses
}

func (m *Manager) ResetDependency(id string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	var target *host
	for _, e := range m.entries {
		if e.cfg.ID == id && e.host != nil {
			target = e.host
			break
		}
	}
	m.mu.Unlock()
	if target == nil || target.supervisor == nil {
		return false
	}
	target.supervisor.Reset()
	return true
}

func (m *Manager) Close(ctx context.Context) error {
	if ctx == nil {
		return Errorf(ErrConfigInvalid, "a context is required")
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	type running struct {
		host       *host
		registered []string
	}
	var stop []running
	for _, e := range m.entries {
		if e.started {
			stop = append(stop, running{host: e.host, registered: slices.Clone(e.registered)})
		}
	}
	m.mu.Unlock()
	var errs []error
	for _, item := range stop {
		m.unregister(item.registered)
		if err := item.host.close(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
