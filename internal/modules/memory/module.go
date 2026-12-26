package memory

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/health"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type Deps struct {
	Config          Config
	DB              *sql.DB
	Sessions        SessionReader
	TaintMarks      TaintMarksReader
	LearnChecker    SessionLearnChecker
	LiveWindow      LiveWindowLookup
	Scopes          RecallScopes
	Secrets         Secrets
	SecretSource    SecretSource
	Embedder        Embedder
	Embedding       *EmbeddingSettings
	Models          ModelSource
	ModelConfig     *model.Config
	ModelRoutes     map[string]model.ModelRoute
	LiveModelConfig func() (model.Config, map[string]model.ModelRoute)
	Observer        Observer
	Consolidation   *consolidation.Service
	CheckTimeout    time.Duration
	Logger          *slog.Logger
}

var (
	_ operation.BehaviorProvider = (*Module)(nil)
	_ operation.Provider         = (*Module)(nil)
	_ health.HealthProvider      = (*Module)(nil)
)

type Module struct {
	cfg           Config
	store         *SQLiteStore
	messageIndex  *MessageIndex
	service       *Service
	provider      *Provider
	summaryModel  *SummaryModel
	summarizer    Summarizer
	summaryWorker *SummaryWorker
	operations    *Operations
	consolidation *consolidation.Service
	embedding     *EmbeddingSettings
	checkTimeout  time.Duration
	logger        *slog.Logger
}

func New(ctx context.Context, deps *Deps) (*Module, error) {
	if deps == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory deps must not be nil")
	}
	if deps.DB == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory database must not be nil")
	}
	if deps.Sessions == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory sessions must not be nil")
	}
	if deps.Scopes == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory recall scopes must not be nil")
	}
	if deps.Secrets == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory secrets must not be nil")
	}
	store, err := NewSQLiteStore(deps.DB, deps.Sessions)
	if err != nil {
		return nil, err
	}
	taintMarks := deps.TaintMarks
	if taintMarks == nil {
		taintMarks = turnstore.NewTaintReader(deps.DB)
	}
	var onForget func(ctx context.Context, ownerID string, docIDs, sessionIDs []string) error
	if deps.Consolidation != nil {
		consSvc := deps.Consolidation
		onForget = func(ctx context.Context, ownerID string, docIDs, sessionIDs []string) error {
			_, err := consSvc.CascadeForget(ctx, ownerID, docIDs, sessionIDs)
			return err
		}
	}
	service, err := NewService(store, deps.Secrets, &ServiceOptions{
		MaxDocuments:     deps.Config.MaxDocuments,
		TokenBudget:      deps.Config.RecallTokenBudget,
		SummaryTTL:       time.Duration(deps.Config.SummaryTTL),
		SummaryTTLSet:    true,
		EventTTL:         time.Duration(deps.Config.EventTTL),
		RangeThreshold:   deps.Config.RangeThreshold,
		RangeLiveWindow:  deps.Config.RangeLiveWindow,
		TaintMarks:       taintMarks,
		LearnChecker:     deps.LearnChecker,
		Observer:         deps.Observer,
		EmbeddingEnabled: deps.Config.EmbeddingEnabled,
		Embedder:         deps.Embedder,
		Embedding:        deps.Embedding,
		SecretSource:     deps.SecretSource,
		Vectors:          store,
		OnForget:         onForget,
		Sessions:         deps.Sessions,
		Logger:           deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	var summaryModel *SummaryModel
	var summarizer Summarizer
	var summaryWorker *SummaryWorker
	if deps.LiveModelConfig != nil && deps.Models != nil {
		liveConfig := deps.LiveModelConfig
		models := deps.Models
		logger := deps.Logger
		observer := deps.Observer
		summaryWorker, err = NewDynamicSummaryWorker(service, func(rCtx context.Context) (*SummaryModel, Summarizer) {
			mc, mr := liveConfig()
			return BuildSummary(rCtx, &mc, mr, models, logger, observer)
		}, deps.Logger)
		if err != nil {
			return nil, err
		}
	} else {
		summaryModel, summarizer = BuildSummary(ctx, deps.ModelConfig, deps.ModelRoutes, deps.Models, deps.Logger, deps.Observer)
		if summaryModel != nil && summarizer != nil {
			summaryWorker, err = NewSummaryWorker(service, summaryModel, summarizer, deps.Logger)
			if err != nil {
				return nil, err
			}
		}
	}
	provider, err := NewProvider(service, &ProviderConfig{
		Scopes:        deps.Scopes,
		LiveWindow:    deps.LiveWindow,
		Consolidation: deps.Consolidation,
		Logger:        deps.Logger,
	})
	if err != nil {
		return nil, err
	}
	var consOps *consolidation.Operations
	if deps.Consolidation != nil {
		consOps, err = consolidation.NewOperations(&consolidation.OperationDeps{
			Service: deps.Consolidation,
			Scopes:  deps.Scopes,
		})
		if err != nil {
			return nil, err
		}
	}
	operations, err := NewOperations(&OperationDeps{Service: service, Scopes: deps.Scopes, Consolidation: consOps, Logger: deps.Logger})
	if err != nil {
		return nil, err
	}
	msgIndex, err := NewMessageIndex(deps.DB, deps.Secrets, deps.Logger)
	if err != nil {
		return nil, err
	}
	return &Module{
		cfg:           deps.Config,
		store:         store,
		messageIndex:  msgIndex,
		service:       service,
		provider:      provider,
		summaryModel:  summaryModel,
		summarizer:    summarizer,
		summaryWorker: summaryWorker,
		operations:    operations,
		consolidation: deps.Consolidation,
		embedding:     deps.Embedding,
		checkTimeout:  deps.CheckTimeout,
		logger:        deps.Logger,
	}, nil
}

func (*Module) Behaviors() []operation.Behavior {
	return []operation.Behavior{{ID: "memory", Group: "memory", Summary: "past conversations are recalled into your context when they match"}}
}

func (m *Module) Bindings() []operation.Binding {
	if m == nil || m.operations == nil {
		return nil
	}
	return m.operations.Bindings()
}

func (m *Module) Service() *Service {
	if m == nil {
		return nil
	}
	return m.service
}

func (m *Module) Store() *SQLiteStore {
	if m == nil {
		return nil
	}
	return m.store
}

func (m *Module) MessageIndex() *MessageIndex {
	if m == nil {
		return nil
	}
	return m.messageIndex
}

func (m *Module) MessageIndexBackfillLoop() func(context.Context) {
	if m == nil || m.messageIndex == nil {
		return nil
	}
	idx := m.messageIndex
	return func(ctx context.Context) {
		idx.RunBackfillLoop(ctx)
	}
}

func (m *Module) TurnContext(ctx context.Context, req *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if m == nil || m.provider == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory module must not be nil")
	}
	return m.provider.TurnContext(ctx, req)
}

func (m *Module) Required(req *turn.TurnRequest) bool {
	if m == nil || m.provider == nil {
		return false
	}
	return m.provider.Required(req)
}

func (m *Module) PurgeLoop() func(context.Context) {
	if m == nil || m.service == nil || m.cfg.PurgeInterval <= 0 || m.cfg.PurgeLimit <= 0 {
		return nil
	}
	interval := time.Duration(m.cfg.PurgeInterval)
	limit := m.cfg.PurgeLimit
	service := m.service
	return func(ctx context.Context) {
		service.RunPurgeLoop(ctx, interval, limit)
	}
}

func (m *Module) EmbedLoop() func(context.Context) {
	if m == nil || !m.cfg.EmbeddingEnabled || m.service == nil || !m.service.EmbeddingActive() {
		return nil
	}
	service := m.service
	return func(ctx context.Context) {
		service.RunEmbeddingBackfill(ctx, defaultBackfillInterval)
	}
}

func (m *Module) ConsolidationLoop() func(context.Context) {
	if m == nil || !m.cfg.Consolidation.Enabled || m.consolidation == nil {
		return nil
	}
	cons := m.consolidation
	return func(ctx context.Context) {
		cons.Run(ctx)
	}
}

func (m *Module) SummaryLoop() func(context.Context) {
	if m == nil || m.summaryWorker == nil {
		return nil
	}
	worker := m.summaryWorker
	return func(ctx context.Context) {
		_ = worker.Run(ctx)
	}
}
