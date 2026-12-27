package plugin

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/modules/plugin/auth"
	"github.com/anggasct/aura/internal/modules/plugin/connector"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/registry"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	pluginsDirName = "plugins"
	secretsDirName = "plugin-secrets"
)

type discardRedactor struct{}

func (discardRedactor) RegisterSecret(string) {}

type ModuleDeps struct {
	Config              *Config
	DB                  *sql.DB
	DataRoot            string
	BuiltInManifests    map[string][]byte
	ExecutablePath      string
	Vault               auth.VaultStore
	AccountResolver     auth.AccountResolver
	GrantedScopesLookup func(ctx context.Context, pluginID string) []string
	Broker              *toolbroker.Broker
	Redactor            auth.Redactor
	Capabilities        capability.Report
	Validator           connector.SchemaValidator
	AuthHTTPClient      *http.Client
	ConnectorHTTPClient *http.Client
	BrowserOpener       connector.BrowserOpener
	Starter             connector.Starter
	TaintTracker        *workspace.Tracker
	Audit               AuditRecorder
	Circuit             *resilience.CircuitConfig
	OnTransition        func(resilience.TransitionEvent)
	Registry            *registry.Client
	Logger              *slog.Logger
}

type Module struct {
	cfg        *Config
	hotReload  HotReloadConfig
	registry   *SQLiteStore
	service    *Service
	operations *Operations
	plan       *Plan
	installed  int
	connectors *connector.Manager
	secretsDir string
	logger     *slog.Logger

	mu         sync.RWMutex
	active     map[string]Active
	held       map[string]Held
	backends   map[string]string
	reconciler *PluginReconciler
}

var _ operation.Provider = (*Module)(nil)

func OpenService(db *sql.DB, dataRoot string, redactor auth.Redactor, authClient *http.Client) (*Service, error) {
	service, _, err := openServiceWithStore(db, dataRoot, redactor, authClient, nil, "", nil, nil, nil)
	return service, err
}

func openServiceWithStore(db *sql.DB, dataRoot string, redactor auth.Redactor, authClient *http.Client, builtIn map[string][]byte, exePath string, vault auth.VaultStore, accountResolver auth.AccountResolver, scopesLookup func(context.Context, string) []string) (*Service, *SQLiteStore, error) {
	if db == nil {
		return nil, nil, fault.New(ErrInvalidArgument, "database must not be nil")
	}
	if strings.TrimSpace(dataRoot) == "" {
		return nil, nil, fault.New(ErrInvalidArgument, "data root must not be empty")
	}
	absolute, err := filepath.Abs(dataRoot)
	if err != nil {
		return nil, nil, fault.New(ErrStorage, "the data directory cannot be resolved")
	}
	store, err := NewSQLiteStore(db)
	if err != nil {
		return nil, nil, err
	}
	if redactor == nil {
		redactor = discardRedactor{}
	}
	if authClient == nil {
		authClient = auth.NewHTTPClient(nil)
	}
	authRegistry, err := auth.NewRegistry(&auth.Options{
		Dir:                  filepath.Join(absolute, secretsDirName),
		Secrets:              auth.NewSecretResolver(),
		Vault:                vault,
		AllowLegacyFileStore: vault == nil && len(builtIn) == 0,
		AccountResolver:      accountResolver,
		HTTPClient:           authClient,
		Redactor:             redactor,
	})
	if err != nil {
		return nil, nil, err
	}
	service, err := NewService(&Options{
		Registry:            store,
		Auth:                authRegistry,
		Dir:                 filepath.Join(absolute, pluginsDirName),
		BuiltInManifests:    builtIn,
		ExecutablePath:      exePath,
		EmptyWorkDir:        filepath.Join(absolute, connectorEmptyRelDir),
		GrantedScopesLookup: scopesLookup,
	})
	if err != nil {
		return nil, nil, err
	}
	return service, store, nil
}

func New(ctx context.Context, deps *ModuleDeps) (*Module, error) {
	if ctx == nil || deps == nil {
		return nil, fault.New(ErrInvalidArgument, "context and module dependencies are required")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	redactor := deps.Redactor
	if redactor == nil && deps.Broker != nil {
		redactor = deps.Broker
	}
	authClient := deps.AuthHTTPClient
	if authClient == nil {
		authClient = auth.NewHTTPClient(nil)
	}
	connectorClient := deps.ConnectorHTTPClient
	if connectorClient == nil {
		connectorClient = egress.NewAPIClient(nil)
	}
	service, store, err := openServiceWithStore(deps.DB, deps.DataRoot, redactor, authClient, deps.BuiltInManifests, deps.ExecutablePath, deps.Vault, deps.AccountResolver, deps.GrantedScopesLookup)
	if err != nil {
		return nil, err
	}
	if len(deps.BuiltInManifests) > 0 {
		if syncErr := service.SyncBuiltInUpgrades(ctx); syncErr != nil {
			logger.WarnContext(ctx, "built-in connector upgrade sync failed", "component", "plugin", "error", syncErr)
		}
	}
	summaries, err := service.List(ctx)
	if err != nil {
		return nil, err
	}
	plan, err := service.Plan(ctx)
	if err != nil {
		return nil, err
	}
	hotReload := EffectiveHotReload(deps.Config)
	absDataRoot, err := filepath.Abs(deps.DataRoot)
	if err != nil {
		return nil, fault.New(ErrStorage, "the data directory cannot be resolved")
	}
	mod := &Module{
		cfg:        deps.Config,
		hotReload:  hotReload,
		registry:   store,
		service:    service,
		plan:       plan,
		installed:  len(summaries),
		secretsDir: filepath.Join(absDataRoot, secretsDirName),
		logger:     logger,
		active:     make(map[string]Active, len(plan.Active)),
		held:       make(map[string]Held, len(plan.Held)),
		backends:   make(map[string]string, len(plan.Active)),
	}
	for i := range plan.Active {
		a := plan.Active[i]
		mod.active[a.ID] = a
		mod.backends[a.ID] = a.Kind
	}
	for i := range plan.Held {
		h := plan.Held[i]
		mod.held[h.ID] = h
	}
	operations, err := NewOperations(&OperationDeps{
		Service:           service,
		Audit:             deps.Audit,
		Registry:          deps.Registry,
		HotReloadDisabled: !hotReload.Enabled,
		OnMutate: func(mctx context.Context, pluginID string) error {
			return mod.reconcileMutation(mctx, pluginID)
		},
		OnReload: func(rctx context.Context) (ReconcileSummary, error) {
			return mod.reconcileAllNow(rctx)
		},
	})
	if err != nil {
		return nil, err
	}
	mod.operations = operations
	connectorConfigs := connectorConfigsFromPlan(plan)
	if (len(connectorConfigs) > 0 || hotReload.Enabled) && deps.Broker != nil {
		starter := deps.Starter
		if starter == nil {
			starter = connector.NewSandboxStarter(sandbox.Start)
		}
		manager, err := connector.NewManager(&connector.ManagerOptions{
			Plugins:           connectorConfigs,
			Broker:            deps.Broker,
			Starter:           starter,
			HTTPClient:        connectorClient,
			BrowserOpener:     deps.BrowserOpener,
			Validator:         deps.Validator,
			CapabilityChecker: requireActiveCapabilities(deps.Capabilities),
			TaintTracker:      deps.TaintTracker,
			Circuit:           deps.Circuit,
			OnTransition:      deps.OnTransition,
			Logger:            logger,
		})
		if err != nil {
			return nil, err
		}
		if len(connectorConfigs) > 0 {
			_ = manager.Start(ctx)
			running := 0
			statuses := manager.Statuses()
			for i := range statuses {
				if statuses[i].Code == "" {
					running++
				}
			}
			logger.InfoContext(ctx, "connector plugins started",
				"component", "plugin_connector",
				"configured", len(statuses),
				"running", running,
				"degraded", len(statuses)-running,
			)
		}
		mod.connectors = manager
	}
	return mod, nil
}

func requireActiveCapabilities(report capability.Report) func([]string) error {
	return func(names []string) error {
		if err := report.Require(names); err != nil {
			return err
		}
		for _, name := range names {
			status, ok := report.Status(name)
			if !ok || !status.Enabled || !status.Available {
				return fault.New(capability.ErrorCodeCapabilityUnavailable, name+": capability is not enabled or available")
			}
		}
		return nil
	}
}

func connectorConfigFromActive(active *Active) connector.Config {
	caps := append([]string(nil), active.Server.Capabilities...)
	if active.Kind == BackendBrowser && !slices.Contains(caps, browserCapabilityName) {
		caps = append(caps, browserCapabilityName)
		slices.Sort(caps)
	}
	cfg := connector.Config{
		ID:              active.ID,
		Kind:            active.Kind,
		Executable:      active.Server.Command,
		Arguments:       append([]string(nil), active.Server.Args...),
		WorkingDir:      filepath.Clean(active.Root),
		ReadOnlyPaths:   slices.Clone(active.ReadOnlyPaths),
		StartupTimeout:  time.Duration(active.Server.StartupTimeout),
		RequestTimeout:  time.Duration(active.Server.RequestTimeout),
		MaxMessageBytes: int64(active.Server.MaxMessageSize),
		Capabilities:    caps,
		Egress:          append([]string(nil), active.Egress...),
		Auth:            active.Auth,
		AuthHosts:       slices.Clone(active.AuthHosts),
	}
	for _, tool := range active.Tools {
		actionCat := tool.ActionCategory
		if actionCat == tools.ActionCategoryNone {
			actionCat = tools.InferPluginActionCategory(active.ID, tool.Name, tool.Tier == TierEffect)
		}
		cfg.Tools = append(cfg.Tools, connector.Tool{
			Name:            tool.Name,
			Description:     tool.Description,
			Effect:          tool.Tier == TierEffect,
			ActionCategory:  actionCat,
			Display:         slices.Clone(tool.Display),
			ExactDisplay:    tool.ExactDisplay,
			NoStandingGrant: tool.NoStandingGrant,
		})
	}
	return cfg
}

func connectorConfigsFromPlan(plan *Plan) []connector.Config {
	if plan == nil {
		return nil
	}
	configs := make([]connector.Config, 0, len(plan.Active))
	for i := range plan.Active {
		active := &plan.Active[i]
		if active.Kind != BackendConnector && active.Kind != BackendBrowser {
			continue
		}
		configs = append(configs, connectorConfigFromActive(active))
	}
	return configs
}

func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.service
}

func (m *Module) Plan() *Plan {
	if m == nil {
		return nil
	}
	return m.plan
}

func (m *Module) MCPBackends() []Active {
	if m == nil || m.plan == nil {
		return nil
	}
	var out []Active
	for i := range m.plan.Active {
		if m.plan.Active[i].Kind == BackendMCP {
			out = append(out, m.plan.Active[i])
		}
	}
	return out
}

func (m *Module) ConnectorStatuses() []connector.Status {
	if m == nil || m.connectors == nil {
		return nil
	}
	return m.connectors.Statuses()
}

func (m *Module) HasConnectors() bool {
	return m != nil && m.connectors != nil
}

func (m *Module) HotReloadEnabled() bool {
	return m != nil && m.hotReload.Enabled
}

func (m *Module) HeldSnapshot() []Held {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Held, 0, len(m.held))
	for _, h := range m.held {
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b Held) int { return strings.Compare(a.ID, b.ID) })
	return out
}

func (m *Module) ReconcilePlugin(ctx context.Context, pluginID string) (bool, error) {
	if m == nil {
		return false, Errorf(ErrInvalidArgument, "plugin module is not initialized")
	}
	if !m.hotReload.Enabled {
		return false, nil
	}
	m.mu.RLock()
	r := m.reconciler
	m.mu.RUnlock()
	if r == nil {
		return false, nil
	}
	summary, err := r.ReconcilePlugin(ctx, pluginID)
	if err != nil {
		return false, err
	}
	return len(summary.Reloaded) > 0, nil
}

func (m *Module) reconcileMutation(ctx context.Context, pluginID string) error {
	if m == nil || !m.hotReload.Enabled {
		return errHotReloadDisabled
	}
	m.mu.RLock()
	r := m.reconciler
	m.mu.RUnlock()
	if r == nil {
		return nil
	}
	_, err := r.ReconcilePlugin(ctx, pluginID)
	return err
}

func (m *Module) reconcileAllNow(ctx context.Context) (ReconcileSummary, error) {
	if m == nil || !m.hotReload.Enabled {
		return ReconcileSummary{}, errHotReloadDisabled
	}
	m.mu.RLock()
	r := m.reconciler
	m.mu.RUnlock()
	if r == nil {
		return ReconcileSummary{}, errNoLiveReconciler
	}
	return r.ReconcileAll(ctx)
}

func (m *Module) AuthStatus(ctx context.Context, id string) ErrorCode {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	active, ok := m.active[id]
	m.mu.RUnlock()
	if !ok {
		return ""
	}
	return active.AuthStatus(ctx)
}

func (m *Module) authKind(id string) string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	active, ok := m.active[id]
	m.mu.RUnlock()
	if !ok {
		return ""
	}
	return active.AuthKind
}

func (m *Module) HealthCheck(mcpStatus func() []RuntimeStatus, checkTimeout time.Duration) (health.RegisteredCheck, bool, error) {
	if m == nil {
		return health.RegisteredCheck{}, false, Errorf(ErrInvalidArgument, "plugin module is not initialized")
	}
	if !m.hotReload.Enabled && (m.cfg == nil || len(m.cfg.Desired) == 0) && m.installed == 0 {
		return health.RegisteredCheck{}, false, nil
	}
	var source func(context.Context) []RuntimeStatus
	if mcpStatus != nil || m.connectors != nil {
		source = func(ctx context.Context) []RuntimeStatus {
			var out []RuntimeStatus
			if mcpStatus != nil {
				statuses := mcpStatus()
				for i := range statuses {
					status := statuses[i]
					if status.Auth == "" {
						status.Auth = m.AuthStatus(ctx, status.ID)
					}
					if status.AuthKind == "" {
						status.AuthKind = m.authKind(status.ID)
					}
					out = append(out, status)
				}
			}
			if m.connectors != nil {
				statuses := m.connectors.Statuses()
				for i := range statuses {
					status := &statuses[i]
					out = append(out, RuntimeStatus{
						ID:               status.ID,
						Running:          status.Code == "",
						Drift:            status.Drift,
						Auth:             m.AuthStatus(ctx, status.ID),
						AuthKind:         m.authKind(status.ID),
						Backend:          ErrorCode(status.Code),
						CircuitState:     status.CircuitState,
						Quarantined:      status.Quarantined,
						QuarantineReason: status.QuarantineReason,
						NextProbeAt:      status.NextProbeAt,
					})
				}
			}
			return out
		}
	}
	checker, err := NewChecker(&CheckerOptions{
		Registry:   m.registry,
		Desired:    m.cfg,
		HeldSource: m.HeldSnapshot,
		Runtime:    source,
	})
	if err != nil {
		return health.RegisteredCheck{}, false, err
	}
	return health.RegisteredCheck{
		ID:          HealthCheckID,
		Checker:     checker,
		Timeout:     checkTimeout,
		Remediation: RemediationReview,
	}, true, nil
}

func (m *Module) WarnUnavailable(ctx context.Context, personas []auraagent.Definition) {
	if m == nil || m.plan == nil {
		return
	}
	running := make([]string, 0, len(m.plan.Active))
	for i := range m.plan.Active {
		running = append(running, m.plan.Active[i].ID)
	}
	for i := range personas {
		for _, id := range personas[i].Plugins {
			if !slices.Contains(running, id) {
				m.logger.WarnContext(ctx, "persona lists a plugin that is not running", "component", "plugin", "persona", personas[i].ID, "plugin", id)
			}
		}
	}
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) Close(ctx context.Context) error {
	if m == nil || m.connectors == nil {
		return nil
	}
	return m.connectors.Close(ctx)
}
