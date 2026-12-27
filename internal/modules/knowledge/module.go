package knowledge

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	readPoolConns   = 4
	loaderPoolConns = 1
)

type ModuleDeps struct {
	Config            *Config
	DBPath            string
	DB                *sql.DB
	Scopes            []PersonaScope
	Secrets           SecretSource
	Resolver          egress.Resolver
	DocumentExclusion DocumentExclusion
	CheckTimeout      time.Duration
	Logger            *slog.Logger
}

type Module struct {
	cfg          *Config
	scopesMu     sync.RWMutex
	scopes       []PersonaScope
	dbPath       string
	db           *sql.DB
	checkTimeout time.Duration

	pool      *sql.DB
	loader    *sql.DB
	vectors   *MemoryIndex
	retriever *Retriever
	provider  *ContextProvider

	closeOnce sync.Once
	closeErr  error
}

func clonePersonaScopes(in []PersonaScope) []PersonaScope {
	scopes := make([]PersonaScope, len(in))
	for i := range in {
		scopes[i] = PersonaScope{
			Persona:     in[i].Persona,
			Class:       in[i].Class,
			Collections: slices.Clone(in[i].Collections),
		}
	}
	return scopes
}

func New(ctx context.Context, deps *ModuleDeps) (*Module, error) {
	if deps == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "knowledge module dependencies must not be nil")
	}
	if deps.DBPath == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "knowledge database path must not be empty")
	}
	if deps.Secrets == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "knowledge secret source must not be nil")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}

	scopes := clonePersonaScopes(deps.Scopes)

	mod := &Module{
		cfg:          deps.Config,
		scopes:       scopes,
		dbPath:       deps.DBPath,
		db:           deps.DB,
		checkTimeout: deps.CheckTimeout,
	}

	pool, err := sqlite.OpenReadOnly(ctx, deps.DBPath)
	if err != nil {
		return nil, err
	}
	pool.SetMaxOpenConns(readPoolConns)
	pool.SetMaxIdleConns(readPoolConns)
	mod.pool = pool

	var retrieverOpts []RetrieverOption
	wiring, err := NewEmbeddingWiring(deps.Config, deps.Resolver)
	if err != nil {
		_ = mod.Close()
		return nil, err
	}
	if wiring.Settings != nil && wiring.Embedder != nil {
		reader, err := NewSQLiteVectorSource(pool)
		if err != nil {
			_ = mod.Close()
			return nil, err
		}
		loader, err := sqlite.OpenReadOnly(ctx, deps.DBPath)
		if err != nil {
			_ = mod.Close()
			return nil, err
		}
		loader.SetMaxOpenConns(loaderPoolConns)
		mod.loader = loader

		loaderSource, err := NewSQLiteVectorSource(loader)
		if err != nil {
			_ = mod.Close()
			return nil, err
		}
		vectors, err := NewMemoryIndex(&MemoryIndexConfig{
			Reader:      reader,
			Loader:      loaderSource,
			Fingerprint: wiring.Settings.Fingerprint,
			Dimensions:  wiring.Settings.Dimensions,
			MaxMemory:   wiring.Settings.MaxMemory,
		})
		if err != nil {
			_ = mod.Close()
			return nil, err
		}
		mod.vectors = vectors
		retrieverOpts = append(retrieverOpts, WithVectors(&VectorConfig{
			Index:    vectors,
			Embedder: wiring.Embedder,
			Settings: wiring.Settings,
			Logger:   logger,
		}))
	}

	rerankWiring, err := NewRerankWiring(deps.Config, deps.Resolver)
	if err != nil {
		_ = mod.Close()
		return nil, err
	}
	if rerankWiring.Settings != nil && rerankWiring.Reranker != nil {
		retrieverOpts = append(retrieverOpts, WithReranker(&RerankWiringConfig{
			Reranker: rerankWiring.Reranker,
			Settings: rerankWiring.Settings,
		}))
	}

	if deps.DocumentExclusion != nil {
		retrieverOpts = append(retrieverOpts, WithDocumentExclusion(deps.DocumentExclusion))
	}

	index, err := NewSQLiteIndex(pool)
	if err != nil {
		_ = mod.Close()
		return nil, err
	}
	retriever, err := NewRetriever(index, deps.Secrets, retrieverOpts...)
	if err != nil {
		_ = mod.Close()
		return nil, err
	}
	provider, err := NewContextProvider(retriever, logger, WithContextMode(deps.Config.EffectiveContextMode()))
	if err != nil {
		_ = mod.Close()
		return nil, err
	}
	mod.retriever = retriever
	mod.provider = provider
	return mod, nil
}

func (m *Module) Tools() []toolbroker.ToolRegistration {
	if m == nil || m.retriever == nil {
		return nil
	}
	return NewToolProvider(m.retriever).Tools()
}

func (m *Module) TurnContext(ctx context.Context, req *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if m == nil || m.provider == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "knowledge module is not initialized")
	}
	return m.provider.TurnContext(ctx, req)
}

func (m *Module) Required(req *turn.TurnRequest) bool {
	if m == nil || m.provider == nil {
		return false
	}
	return m.provider.Required(req)
}

func (m *Module) ApplyScopes(scopes []PersonaScope) {
	if m == nil {
		return
	}
	cloned := clonePersonaScopes(scopes)
	m.scopesMu.Lock()
	m.scopes = cloned
	m.scopesMu.Unlock()
}

func (m *Module) Scopes() []PersonaScope {
	if m == nil {
		return nil
	}
	m.scopesMu.RLock()
	cloned := clonePersonaScopes(m.scopes)
	m.scopesMu.RUnlock()
	return cloned
}

func (m *Module) HealthChecks() []health.RegisteredCheck {
	if m == nil {
		return nil
	}
	return HealthChecksWithLiveScopes(m.cfg, m.Scopes, m.dbPath, cmp.Or(m.pool, m.db), m.checkTimeout)
}

func (m *Module) VectorLoader() func(context.Context) {
	if m == nil || m.vectors == nil {
		return nil
	}
	return m.vectors.Run
}

func (m *Module) VectorIndex() *MemoryIndex {
	if m == nil {
		return nil
	}
	return m.vectors
}

func (m *Module) Retriever() *Retriever {
	if m == nil {
		return nil
	}
	return m.retriever
}

func (m *Module) Close() error {
	if m == nil {
		return nil
	}
	m.closeOnce.Do(func() {
		var errs []error
		if m.loader != nil {
			errs = append(errs, m.loader.Close())
		}
		if m.pool != nil {
			errs = append(errs, m.pool.Close())
		}
		m.closeErr = errors.Join(errs...)
	})
	return m.closeErr
}

var (
	_ toolbroker.ToolProvider = (*Module)(nil)
	_ turn.ContextProvider    = (*Module)(nil)
	_ health.HealthProvider   = (*Module)(nil)
	_ io.Closer               = (*Module)(nil)
)
