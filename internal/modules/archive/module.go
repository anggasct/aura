package archive

import (
	"database/sql"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
)

type ModuleDeps struct {
	Config        Config
	DataRoot      string
	DB            *sql.DB
	Crypto        *CryptoRegistry
	Sessions      SessionPort
	Memory        MemoryPort
	Profile       ProfilePort
	Goals         GoalPort
	Playbooks     PlaybookPort
	Consolidation ConsolidationErasurePort
	Artifacts     ArtifactPort
	Knowledge     KnowledgeRebuildPort
	Secrets       secret.Screen
	Now           func() time.Time
	Logger        *slog.Logger
}

type Module struct {
	store      *SQLiteStore
	keys       *KeyStore
	service    *Service
	operations *Operations
}

var _ operation.Provider = (*Module)(nil)

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "archive module deps must not be nil")
	}
	cfg := deps.Config
	if cfg.DefaultSigAlg == "" {
		cfg.DefaultSigAlg = DefaultSigAlg
	}
	if cfg.DefaultEncAlg == "" {
		cfg.DefaultEncAlg = DefaultEncAlg
	}
	if cfg.ChunkSize <= 0 {
		cfg.ChunkSize = DefaultConfigChunkSize
	}
	if cfg.RebuildBatchSize <= 0 {
		cfg.RebuildBatchSize = DefaultRebuildBatchSize
	}
	if strings.TrimSpace(cfg.Directory) == "" && strings.TrimSpace(deps.DataRoot) != "" {
		cfg.Directory = filepath.Join(deps.DataRoot, "archives")
	}
	if strings.TrimSpace(cfg.KeyPath) == "" && strings.TrimSpace(deps.DataRoot) != "" {
		cfg.KeyPath = filepath.Join(deps.DataRoot, "archive-keys")
	}

	cryptoReg := deps.Crypto
	if cryptoReg == nil {
		cryptoReg = NewDefaultCryptoRegistry()
	}
	store, err := NewSQLiteStore(deps.DB, deps.Now)
	if err != nil {
		return nil, err
	}
	keys, err := NewKeyStore(cfg.KeyPath, cryptoReg, deps.Now)
	if err != nil {
		return nil, err
	}
	service, err := NewService(&ServiceDeps{
		Config:        cfg,
		Store:         store,
		Keys:          keys,
		Crypto:        cryptoReg,
		Sessions:      deps.Sessions,
		Memory:        deps.Memory,
		Profile:       deps.Profile,
		Goals:         deps.Goals,
		Playbooks:     deps.Playbooks,
		Consolidation: deps.Consolidation,
		Artifacts:     deps.Artifacts,
		Knowledge:     deps.Knowledge,
		Secrets:       deps.Secrets,
		Now:           deps.Now,
		Logger:        deps.Logger,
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
		keys:       keys,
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

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}
