package mesh

import (
	"context"
	"database/sql"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type ModuleDeps struct {
	Config       Config
	DataRoot     string
	DB           *sql.DB
	Identity     *NodeIdentity
	Crypto       *CryptoRegistry
	Relay        RelayClient
	Applier      StateApplier
	IndexRefresh DerivedIndexRefresher
	Now          func() time.Time
	NowMono      func() time.Duration
	Logger       *slog.Logger
}

type Module struct {
	store      *SQLiteStore
	service    *Service
	operations *Operations
}

var _ operation.Provider = (*Module)(nil)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "mesh module deps must not be nil")
	}
	cfg := deps.Config
	def := Default()
	if strings.TrimSpace(cfg.NodeName) == "" {
		cfg.NodeName = def.NodeName
	}
	if strings.TrimSpace(cfg.Role) == "" {
		cfg.Role = def.Role
	}
	if cfg.SyncInterval <= 0 {
		cfg.SyncInterval = def.SyncInterval
	}
	if cfg.LeaderLeaseTTL <= 0 {
		cfg.LeaderLeaseTTL = def.LeaderLeaseTTL
	}
	if cfg.ClockSkewMargin <= 0 {
		cfg.ClockSkewMargin = def.ClockSkewMargin
	}
	if cfg.MaxClockSkew <= 0 {
		cfg.MaxClockSkew = def.MaxClockSkew
	}
	if cfg.MaxHLCDrift <= 0 {
		cfg.MaxHLCDrift = def.MaxHLCDrift
	}
	if cfg.WithholdingGrace <= 0 {
		cfg.WithholdingGrace = def.WithholdingGrace
	}
	if cfg.MaxPendingEntries <= 0 {
		cfg.MaxPendingEntries = def.MaxPendingEntries
	}
	if cfg.MaxFrameBytes <= 0 {
		cfg.MaxFrameBytes = def.MaxFrameBytes
	}
	if cfg.PadBucketBytes <= 0 {
		cfg.PadBucketBytes = def.PadBucketBytes
	}
	if cfg.Enabled {
		if err := cfg.Validate(); err != nil {
			return nil, wrapError(ErrorCodeInvalidArgument, "invalid mesh configuration", err)
		}
	}

	cryptoReg := deps.Crypto
	if cryptoReg == nil {
		cryptoReg = NewDefaultCryptoRegistry()
	}
	store, err := NewSQLiteStore(deps.DB, deps.Now)
	if err != nil {
		return nil, err
	}
	identity := deps.Identity
	if identity == nil {
		keyDir := ""
		if strings.TrimSpace(deps.DataRoot) != "" {
			keyDir = filepath.Join(deps.DataRoot, "mesh-keys")
		}
		identity, err = LoadOrCreateIdentity(keyDir, principal.OwnerID, cfg.NodeName, cryptoReg)
		if err != nil {
			return nil, err
		}
	}
	relay := deps.Relay
	if relay == nil && strings.TrimSpace(cfg.RelayURL) != "" {
		relay = NewHTTPRelayClient(cfg.RelayURL, cfg.MaxFrameBytes, nil)
	}
	service, err := NewService(&ServiceDeps{
		Config:       cfg,
		Store:        store,
		Identity:     identity,
		Crypto:       cryptoReg,
		Relay:        relay,
		Applier:      deps.Applier,
		IndexRefresh: deps.IndexRefresh,
		Now:          deps.Now,
		NowMono:      deps.NowMono,
		Logger:       deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	ops, err := NewOperations(service)
	if err != nil {
		return nil, err
	}
	return &Module{
		store:      store,
		service:    service,
		operations: ops,
	}, nil
}

func (m *Module) Store() *SQLiteStore {
	if m == nil {
		return nil
	}
	return m.store
}

func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.service
}

func (m *Module) LeaderGate() durable.LeaderGate {
	if m == nil || m.service == nil || !m.service.cfg.Enabled {
		return nil
	}
	return m.service
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) Bootstrap(ctx context.Context) error {
	if m == nil || m.service == nil {
		return errorf(ErrorCodeUnavailable, "mesh module is unavailable")
	}
	if !m.service.cfg.Enabled {
		return nil
	}
	if err := m.service.ensureHydratedWithError(ctx); err != nil {
		return err
	}
	if err := m.service.EnsureLocalPeer(ctx); err != nil {
		return err
	}
	if err := m.service.EnsureInitialKeyEpoch(ctx); err != nil {
		return err
	}
	return m.service.EnsureLeaderLease(ctx)
}

func (m *Module) Run(ctx context.Context) {
	if m == nil || m.service == nil || !m.service.cfg.Enabled {
		return
	}
	if err := m.Bootstrap(ctx); err != nil && ctx.Err() == nil {
		m.service.logger.WarnContext(ctx, "mesh bootstrap failed", "component", "mesh", "error", err)
	}
	interval := time.Duration(m.service.cfg.SyncInterval)
	if interval <= 0 {
		interval = DefaultSyncInterval
	}
	renewInterval := time.Duration(m.service.cfg.LeaderLeaseTTL) / 3
	if renewInterval <= 0 {
		renewInterval = DefaultLeaderLeaseTTL / 3
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	renewTicker := time.NewTicker(renewInterval)
	defer renewTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-renewTicker.C:
			if err := m.service.RenewLeaderLeaseIfHeld(ctx); err != nil && ctx.Err() == nil {
				m.service.logger.WarnContext(ctx, "mesh leader lease renewal failed", "component", "mesh", "error", err)
			}
		case <-ticker.C:
			if _, err := m.service.SyncNow(ctx, m.service.identity.OwnerID); err != nil && ctx.Err() == nil {
				m.service.logger.WarnContext(ctx, "mesh sync tick failed", "component", "mesh", "error", err)
			}
		}
	}
}
