package profile

import (
	"cmp"
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/anggasct/aura/internal/platform/fault"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/telemetry"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	platformusage "github.com/anggasct/aura/internal/platform/usage"
)

type Deps struct {
	Config              Config
	DB                  *sql.DB
	Sessions            SessionStore
	Events              EventStore
	TaintReader         SessionTaintAtReader
	Scopes              RecallScopes
	Episodes            EpisodeReader
	Budget              ProactiveBudget
	UsageLedger         *platformusage.Ledger
	ConsolidationCaller ConsolidationCaller
	Models              ModelSource
	ModelConfig         model.Config
	ModelRoutes         model.Routes
	LiveModelConfig     func() (model.Config, model.Routes)
	Scanner             SecretScanner
	SecretSource        SecretSource
	Embedder            Embedder
	Embedding           *EmbeddingSettings
	Owner               *principal.Owner
	Meters              metric.MeterProvider
	CheckTimeout        time.Duration
	Logger              *slog.Logger
}

var _ operation.Provider = (*Module)(nil)

type Module struct {
	cfg          Config
	store        *SQLiteStore
	service      *Service
	scopes       RecallScopes
	operations   *Operations
	extractor    *Extractor
	consolidator *Consolidator
	health       *profileHealth
	embedding    *EmbeddingSettings
	logger       *slog.Logger
	checkTimeout time.Duration
	maxFacts     int
	maxTokens    int
	stated       []string
}

func New(ctx context.Context, deps *Deps) (*Module, error) {
	if deps == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "profile dependencies must not be nil")
	}
	if deps.DB == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "profile database must not be nil")
	}
	if deps.Scanner == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "profile scanner must not be nil")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	var embedOpts *EmbeddingOptions
	if deps.Config.EmbeddingEnabled {
		embedOpts = &EmbeddingOptions{
			Enabled:      true,
			Embedder:     deps.Embedder,
			Settings:     deps.Embedding,
			Scanner:      deps.Scanner,
			SecretSource: deps.SecretSource,
			Logger:       logger,
		}
	}
	store, err := NewSQLiteStoreWithEmbedding(deps.DB, embedOpts)
	if err != nil {
		return nil, err
	}
	if repaired, repairErr := store.RepairVerifiedConfidence(ctx); repairErr != nil {
		logger.WarnContext(ctx, "profile verified confidence repair failed", "component", "profile", "error", repairErr)
	} else if repaired > 0 {
		logger.InfoContext(ctx, "repaired verified profile fact confidence", "component", "profile", "repaired_confidence", repaired)
	}
	var actions ActionSink
	if deps.Sessions != nil && deps.Events != nil {
		sink, err := NewActionSink(deps.Sessions, deps.Events)
		if err != nil {
			return nil, err
		}
		actions = sink
	}
	mod := &Module{
		cfg:          deps.Config,
		store:        store,
		scopes:       deps.Scopes,
		health:       &profileHealth{},
		embedding:    deps.Embedding,
		logger:       logger,
		checkTimeout: deps.CheckTimeout,
		maxFacts:     deps.Config.MaxContextFacts,
		maxTokens:    deps.Config.MaxContextTokens,
		stated:       StatedOwnerKeys(deps.Owner),
	}
	recorder, err := telemetry.NewProfileRecorder(deps.Meters, telemetryCallbacks(store, func() int64 {
		if mod.extractor == nil {
			return 0
		}
		return int64(mod.extractor.QueueDepth())
	}))
	if err != nil {
		return nil, err
	}
	record := recorderObserver(recorder)
	observer := func(ctx context.Context, observation *Observation) {
		record(ctx, observation)
		mod.health.observe(observation)
	}
	mod.service, err = NewService(store, ServiceOptions{
		MinConfidence: deps.Config.CandidateMinConfidence,
		Scanner:       deps.Scanner,
		Actions:       actions,
		Observer:      observer,
	})
	if err != nil {
		return nil, err
	}
	llm, producer, defID, err := resolveProfilingLLM(ctx, deps.ModelConfig, deps.ModelRoutes, deps.Models)
	if err != nil {
		logger.WarnContext(ctx, "profile extraction unavailable", "component", "profile", "error", err)
	}
	budget := deps.Budget
	if budget == nil && deps.UsageLedger != nil {
		budget = deps.UsageLedger
	}
	consCaller := deps.ConsolidationCaller
	var consCallerResolver func(ctx context.Context) (ConsolidationCaller, bool, error)
	if consCaller == nil {
		if deps.LiveModelConfig != nil && deps.Models != nil {
			liveCfg := deps.LiveModelConfig
			models := deps.Models
			ledger := deps.UsageLedger
			consCallerResolver = func(rCtx context.Context) (ConsolidationCaller, bool, error) {
				mc, mr := liveCfg()
				return ResolveConsolidationCaller(rCtx, mc, mr, models, ledger, logger)
			}
		} else if llm != nil {
			wrapped, ok, wrapErr := wrapConsolidationCaller(llm, producer, defID, deps.ModelConfig, deps.UsageLedger, logger)
			if wrapErr != nil {
				return nil, wrapErr
			}
			if ok {
				consCaller = wrapped
			}
		}
	}
	mod.consolidator, err = NewConsolidator(&ConsolidatorDeps{
		Config:         deps.Config,
		Store:          store,
		Service:        mod.service,
		Episodes:       deps.Episodes,
		Budget:         budget,
		Caller:         consCaller,
		CallerResolver: consCallerResolver,
		Scanner:        deps.Scanner,
		Logger:         logger,
	})
	if err != nil {
		return nil, err
	}
	mod.operations, err = NewOperations(&OperationDeps{Service: mod.service, Scopes: deps.Scopes, Consolidator: mod.consolidator})
	if err != nil {
		return nil, err
	}
	var extractCaller ModelCaller
	if deps.LiveModelConfig != nil && deps.Models != nil {
		if llm == nil {
			mod.health.unavailable.Store(true)
		}
		extractCaller = &liveProfileModelCaller{
			liveConfig: deps.LiveModelConfig,
			models:     deps.Models,
			maxTokens:  extractMaxOutputTokens,
			health:     mod.health,
		}
	} else {
		if llm == nil {
			mod.health.unavailable.Store(true)
			return mod, nil
		}
		extractCaller = NewModelCaller(llm, producer, extractMaxOutputTokens)
	}
	taintReader := deps.TaintReader
	if taintReader == nil {
		taintReader = turnstore.NewTaintReader(deps.DB)
	}
	mod.extractor, err = NewExtractor(
		mod.service,
		extractCaller,
		deps.Scanner,
		"profiling",
		CurrentPromptVersion,
		extractMaxOutputTokens,
		deps.Config.ExtractionQueueCapacity,
		logger,
		WithObserver(observer),
		WithTaintReader(taintReader),
	)
	if err != nil {
		return nil, err
	}
	return mod, nil
}

type liveProfileModelCaller struct {
	liveConfig func() (model.Config, model.Routes)
	models     ModelSource
	maxTokens  int
	health     *profileHealth
}

func (c *liveProfileModelCaller) Extract(ctx context.Context, req *ExtractRequest) (*ExtractResult, error) {
	if c == nil || c.liveConfig == nil || c.models == nil {
		return nil, fault.New(ErrorCodeProfileUnavailable, "extractor has no live model source")
	}
	mc, mr := c.liveConfig()
	llm, producer, _, err := resolveProfilingLLM(ctx, mc, mr, c.models)
	if err != nil || llm == nil {
		if c.health != nil {
			c.health.unavailable.Store(true)
		}
		if err != nil {
			return nil, err
		}
		return nil, fault.New(ErrorCodeProfileUnavailable, "extractor has no model")
	}
	if c.health != nil {
		c.health.unavailable.Store(false)
	}
	return NewModelCaller(llm, producer, c.maxTokens).Extract(ctx, req)
}

func resolveProfilingLLM(ctx context.Context, models model.Config, routes model.Routes, source ModelSource) (aurallm.LLM, ModelProducer, string, error) {
	if source == nil {
		return nil, ModelProducer{}, "", nil
	}
	producer, defID, err := ResolveProducerAndDefinition(models, routes)
	if err != nil {
		return nil, ModelProducer{}, "", err
	}
	llm, err := source.LLM(ctx, ProfilingRole(models))
	if err != nil {
		return nil, ModelProducer{}, "", err
	}
	return llm, producer, defID, nil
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

func (m *Module) Extractor() *Extractor {
	if m == nil {
		return nil
	}
	return m.extractor
}

func (m *Module) Consolidator() *Consolidator {
	if m == nil {
		return nil
	}
	return m.consolidator
}

func (m *Module) RunConsolidator(ctx context.Context) {
	if m == nil || m.consolidator == nil {
		return
	}
	m.consolidator.Run(ctx)
}

func (m *Module) runStartupHygiene(ctx context.Context) {
	if m == nil || ctx == nil || ctx.Err() != nil {
		return
	}
	logger := m.logger
	if logger == nil {
		logger = slog.Default()
	}
	if m.store != nil {
		repaired, err := m.store.RepairVerifiedConfidence(ctx)
		if err != nil {
			logger.WarnContext(ctx, "profile verified confidence repair failed", "component", "profile", "error", err)
		} else if repaired > 0 {
			logger.InfoContext(ctx, "repaired verified profile fact confidence", "component", "profile", "repaired_confidence", repaired)
		}
	}
	if m.service != nil {
		result, err := m.service.DeduplicateActiveFacts(ctx, principal.OwnerID, time.Now().UTC())
		if err != nil {
			logger.WarnContext(ctx, "profile duplicate fact reconciliation failed", "component", "profile", "error", err)
		} else if result.Rejected > 0 {
			logger.InfoContext(ctx, "reconciled duplicate profile facts", "component", "profile", "deduplicated_facts", result.Rejected)
		}
	}
}

func (m *Module) Run(ctx context.Context) {
	if m == nil {
		return
	}
	m.runStartupHygiene(ctx)
	runExtractor := m.extractor != nil
	runBackfill := m.cfg.EmbeddingEnabled && m.store != nil && m.store.EmbeddingActive()
	switch {
	case runExtractor && runBackfill:
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			m.extractor.Run(ctx)
		}()
		go func() {
			defer wg.Done()
			m.store.RunEmbeddingBackfill(ctx, defaultBackfillInterval)
		}()
		wg.Wait()
	case runExtractor:
		m.extractor.Run(ctx)
	case runBackfill:
		m.store.RunEmbeddingBackfill(ctx, defaultBackfillInterval)
	}
}

func ResolveConsolidationCaller(
	ctx context.Context,
	modelCfg model.Config,
	routes model.Routes,
	models ModelSource,
	ledger *platformusage.Ledger,
	logger *slog.Logger,
) (ConsolidationCaller, bool, error) {
	if models == nil {
		return nil, false, nil
	}
	llm, producer, defID, err := resolveProfilingLLM(ctx, modelCfg, routes, models)
	if err != nil {
		return nil, false, err
	}
	if llm == nil {
		return nil, false, nil
	}
	return wrapConsolidationCaller(llm, producer, defID, modelCfg, ledger, logger)
}

func wrapConsolidationCaller(
	llm aurallm.LLM,
	producer ModelProducer,
	defID string,
	modelCfg model.Config,
	ledger *platformusage.Ledger,
	logger *slog.Logger,
) (ConsolidationCaller, bool, error) {
	if llm == nil {
		return nil, false, nil
	}
	consLLM := llm
	if ledger != nil {
		budgeted, err := platformusage.NewBudgeted(llm, ledger, cmp.Or(defID, ProfilingRole(modelCfg)), &platformusage.Attribution{
			BudgetPool:     platformusage.PoolProactive,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: string(principal.ClassOwner),
		}, logger)
		if err != nil {
			return nil, false, err
		}
		consLLM = budgeted
	}
	return NewModelConsolidationCaller(consLLM, producer), true, nil
}

func recorderObserver(recorder *telemetry.ProfileRecorder) Observer {
	return func(ctx context.Context, observation *Observation) {
		if observation == nil {
			return
		}
		recorder.Record(ctx, &telemetry.ProfileObservation{
			Kind:       observation.Kind,
			Result:     observation.Result,
			QueueAge:   observation.QueueAge,
			Lag:        observation.Lag,
			Accepted:   observation.Accepted,
			Screened:   observation.Screened,
			Skipped:    observation.Skipped,
			Facts:      observation.Facts,
			Tokens:     observation.Tokens,
			Overridden: observation.Overridden,
		})
	}
}

func telemetryCallbacks(store *SQLiteStore, queueDepth func() int64) telemetry.ProfileCallbacks {
	callbacks := telemetry.ProfileCallbacks{QueueDepth: queueDepth}
	if store != nil {
		callbacks.FactCounts = func(ctx context.Context) []telemetry.ProfileFactCount {
			rows, err := store.FactCounts(ctx)
			if err != nil {
				return nil
			}
			counts := make([]telemetry.ProfileFactCount, 0, len(rows))
			for i := range rows {
				counts = append(counts, telemetry.ProfileFactCount{
					Status:   rows[i].Status,
					Category: rows[i].Category,
					Count:    rows[i].Count,
				})
			}
			return counts
		}
	}
	return callbacks
}
