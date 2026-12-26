package consolidation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	platformusage "github.com/anggasct/aura/internal/platform/usage"
)

var errGenerationSuperseded = errors.New("consolidation generation superseded")

type scopeKey struct {
	ownerID string
	agentID string
}

type activeScope struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type ServiceDeps struct {
	Config              Config
	Store               *SQLiteStore
	Episodes            EpisodeReader
	LearnChecker        SessionLearnChecker
	Entities            EntityStore
	ProfileConsolidator ProfileConsolidator
	Budget              BudgetStatusReader
	TaintSpan           TaintSpanReader
	Caller              ModelCaller
	Secrets             SecretScanner
	Benchmark           BenchmarkVerifier
	Idle                IdleTracker
	Now                 func() time.Time
	Logger              *slog.Logger
}

type Service struct {
	cfg                 Config
	store               *SQLiteStore
	episodes            EpisodeReader
	learnChecker        SessionLearnChecker
	entities            EntityStore
	profileConsolidator ProfileConsolidator
	budget              BudgetStatusReader
	taintSpan           TaintSpanReader
	caller              ModelCaller
	secrets             SecretScanner
	benchmark           BenchmarkVerifier
	idle                IdleTracker
	now                 func() time.Time
	logger              *slog.Logger

	scopeMu      sync.Mutex
	activeScopes map[scopeKey]*activeScope
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil || deps.Store == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "consolidation service requires a store")
	}
	cfg := deps.Config
	if cfg.BatchSize <= 0 {
		cfg = Default()
	}
	now := deps.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Service{
		cfg:                 cfg,
		store:               deps.Store,
		episodes:            deps.Episodes,
		learnChecker:        deps.LearnChecker,
		entities:            deps.Entities,
		profileConsolidator: deps.ProfileConsolidator,
		budget:              deps.Budget,
		taintSpan:           deps.TaintSpan,
		caller:              deps.Caller,
		secrets:             deps.Secrets,
		benchmark:           deps.Benchmark,
		idle:                deps.Idle,
		now:                 now,
		logger:              logger,
		activeScopes:        make(map[scopeKey]*activeScope),
	}, nil
}

func (s *Service) Store() *SQLiteStore {
	if s == nil {
		return nil
	}
	return s.store
}

func (s *Service) Config() Config {
	if s == nil {
		return Default()
	}
	return s.cfg
}

func (s *Service) Now() time.Time {
	if s == nil || s.now == nil {
		return time.Now().UTC()
	}
	return s.now().UTC()
}

func (s *Service) VerifyPlaybookBenchmark(ctx context.Context, pb *Playbook) (string, error) {
	if s == nil || pb == nil {
		return "", fault.New(ErrorCodeInvalidArgument, "playbook must not be nil")
	}
	if s.benchmark == nil {
		return pb.BenchmarkRunID, nil
	}
	runID, passed, berr := s.benchmark.VerifyPlaybook(ctx, pb)
	if berr != nil {
		return "", fault.Wrap(ErrorCodeBenchmarkFailed, "playbook benchmark verification failed", berr)
	}
	if !passed {
		return "", fault.New(ErrorCodeBenchmarkFailed, "playbook did not pass replay trajectory benchmark gate")
	}
	return runID, nil
}

type RunRequest struct {
	OwnerID     string
	Agents      []string
	TriggerKind string
	IgnoreIdle  bool
}

type RunSummary struct {
	SkippedIdle            bool        `json:"skipped_idle"`
	BudgetPaused           bool        `json:"budget_paused"`
	Superseded             bool        `json:"superseded"`
	DocsScanned            int         `json:"docs_scanned"`
	EntitiesUpserted       int         `json:"entities_upserted"`
	RelationsUpserted      int         `json:"relations_upserted"`
	ContradictionsResolved int         `json:"contradictions_resolved"`
	PlaybooksProposed      int         `json:"playbooks_proposed"`
	Runs                   []RunRecord `json:"runs"`
}

func (s *Service) Run(ctx context.Context) {
	if s == nil || !s.cfg.Enabled {
		return
	}
	interval := time.Duration(s.cfg.PollInterval)
	if interval <= 0 {
		interval = time.Duration(Default().PollInterval)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := s.RunOnce(ctx, &RunRequest{
				OwnerID:     principal.OwnerID,
				TriggerKind: TriggerIdle,
			}); err != nil && !errors.Is(err, context.Canceled) {
				s.logger.WarnContext(ctx, "sleep-time consolidation pass failed", "component", "memory_consolidation", "error", err)
			}
		}
	}
}

func (s *Service) RunOnce(ctx context.Context, req *RunRequest) (RunSummary, error) {
	if s == nil || s.store == nil {
		return RunSummary{}, fault.New(ErrorCodeInvalidArgument, "consolidation service must not be nil")
	}
	if ctx == nil {
		return RunSummary{}, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if req == nil {
		req = &RunRequest{OwnerID: principal.OwnerID, TriggerKind: TriggerManual}
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	if ownerID == "" {
		ownerID = principal.OwnerID
	}
	trigger := strings.TrimSpace(req.TriggerKind)
	if trigger == "" {
		trigger = TriggerManual
	}
	now := s.now().UTC()
	if trigger == TriggerIdle && !req.IgnoreIdle && s.idle != nil {
		if lastTurn, ok := s.idle.LastInteractiveTurn(ctx, ownerID); ok {
			if now.Sub(lastTurn.UTC()) < time.Duration(s.cfg.IdleWindow) {
				return RunSummary{SkippedIdle: true}, nil
			}
		}
	}

	scopes, err := s.resolveScopes(ctx, ownerID, req.Agents)
	if err != nil {
		return RunSummary{}, err
	}
	if len(scopes) == 0 {
		return RunSummary{}, nil
	}

	exhausted, err := s.isConsolidationBudgetExhausted(ctx)
	if err != nil {
		return RunSummary{}, err
	}
	if exhausted {
		return s.recordBudgetPaused(ctx, ownerID, scopes[0], trigger, now)
	}

	if s.profileConsolidator != nil && trigger != TriggerRebuild {
		stage1Ctx := platformusage.WithAttribution(ctx, &platformusage.Attribution{
			PrincipalID:    ownerID,
			PrincipalClass: string(principal.ClassOwner),
			BudgetPool:     platformusage.PoolConsolidation,
		})
		if err := s.profileConsolidator.ConsolidateStage1(stage1Ctx, ownerID, scopes); err != nil {
			if fault.HasCode(err, platformusage.ErrorCodePoolBudgetExceeded) || fault.HasCode(err, platformusage.ErrorCodeBudgetExceeded) {
				return s.recordBudgetPaused(ctx, ownerID, scopes[0], trigger, now)
			}
			return RunSummary{}, err
		}
	}

	var summary RunSummary
	for _, agentID := range scopes {
		rec, stopBudget, err := s.runScopeBatch(ctx, ownerID, agentID, trigger)
		if err != nil {
			return summary, err
		}
		summary.Runs = append(summary.Runs, rec)
		summary.DocsScanned += rec.DocsScanned
		summary.EntitiesUpserted += rec.EntitiesUpserted
		summary.RelationsUpserted += rec.RelationsUpserted
		summary.ContradictionsResolved += rec.ContradictionsResolved
		summary.PlaybooksProposed += rec.PlaybooksProposed
		if rec.Status == RunStatusSuperseded {
			summary.Superseded = true
		}
		if stopBudget || rec.Status == RunStatusBudgetPaused {
			summary.BudgetPaused = true
			break
		}
	}
	return summary, nil
}

func (s *Service) RebuildGraph(ctx context.Context, ownerID string, agents []string) (RunSummary, error) {
	if s == nil || s.store == nil {
		return RunSummary{}, fault.New(ErrorCodeInvalidArgument, "consolidation service must not be nil")
	}
	if ctx == nil {
		return RunSummary{}, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		owner = principal.OwnerID
	}
	scopes, err := s.resolveScopes(ctx, owner, agents)
	if err != nil {
		return RunSummary{}, err
	}
	if len(scopes) == 0 {
		scopes = []string{DefaultAgentID}
	}
	now := s.now().UTC()
	for _, agentID := range scopes {
		if err := s.cancelActiveScope(ctx, owner, agentID); err != nil {
			return RunSummary{}, err
		}
		if _, err := s.store.BeginRebuildScope(ctx, owner, agentID, now); err != nil {
			return RunSummary{}, err
		}
	}
	var total RunSummary
	for _, agentID := range scopes {
		for {
			rec, stopBudget, err := s.runScopeBatch(ctx, owner, agentID, TriggerRebuild)
			if err != nil {
				return total, err
			}
			total.Runs = append(total.Runs, rec)
			total.DocsScanned += rec.DocsScanned
			total.EntitiesUpserted += rec.EntitiesUpserted
			total.RelationsUpserted += rec.RelationsUpserted
			total.ContradictionsResolved += rec.ContradictionsResolved
			total.PlaybooksProposed += rec.PlaybooksProposed
			if rec.Status == RunStatusSuperseded {
				total.Superseded = true
				break
			}
			if stopBudget || rec.Status == RunStatusBudgetPaused {
				total.BudgetPaused = true
				return total, nil
			}
			if rec.DocsScanned < s.cfg.BatchSize {
				break
			}
		}
	}
	return total, nil
}

func (s *Service) resolveScopes(ctx context.Context, ownerID string, requested []string) ([]string, error) {
	if len(requested) > 0 {
		out := make([]string, 0, len(requested))
		for _, a := range requested {
			norm := normalizeAgentID(a)
			if !slices.Contains(out, norm) {
				out = append(out, norm)
			}
		}
		slices.Sort(out)
		return out, nil
	}
	if s.episodes == nil {
		return []string{}, nil
	}
	return s.episodes.ListEpisodeScopes(ctx, ownerID)
}

func (s *Service) isConsolidationBudgetExhausted(ctx context.Context) (bool, error) {
	if s.budget == nil {
		return false, nil
	}
	st, err := s.budget.PoolStatus(ctx, platformusage.PoolConsolidation)
	if err != nil {
		return false, err
	}
	if st == nil {
		return false, nil
	}
	if st.DailyCapMicros > 0 {
		if rem := st.DayRemainingMicros(); rem != nil && *rem <= 0 {
			return true, nil
		}
	}
	if st.MonthlyCapMicros > 0 {
		if rem := st.MonthRemainingMicros(); rem != nil && *rem <= 0 {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) recordBudgetPaused(ctx context.Context, ownerID, agentID, trigger string, now time.Time) (RunSummary, error) {
	cur, err := s.store.EnsureCursor(ctx, ownerID, agentID, now)
	if err != nil {
		return RunSummary{}, err
	}
	finished := now
	rec := RunRecord{
		OwnerID:     ownerID,
		AgentID:     agentID,
		TriggerKind: trigger,
		Generation:  cur.Generation,
		Status:      RunStatusBudgetPaused,
		StartedAt:   now,
		FinishedAt:  &finished,
		ErrorCode:   string(ErrorCodeBudgetPaused),
	}
	if err := s.store.InsertRun(ctx, &rec); err != nil {
		return RunSummary{}, err
	}
	return RunSummary{BudgetPaused: true, Runs: []RunRecord{rec}}, nil
}

func (s *Service) acquireScope(ctx context.Context, ownerID, agentID string) (context.Context, func(), bool) {
	key := scopeKey{ownerID: ownerID, agentID: agentID}
	s.scopeMu.Lock()
	defer s.scopeMu.Unlock()
	if _, busy := s.activeScopes[key]; busy {
		return nil, nil, false
	}
	runCtx, cancel := context.WithCancel(ctx)
	entry := &activeScope{cancel: cancel, done: make(chan struct{})}
	s.activeScopes[key] = entry
	release := func() {
		cancel()
		s.scopeMu.Lock()
		if s.activeScopes[key] == entry {
			delete(s.activeScopes, key)
		}
		s.scopeMu.Unlock()
		close(entry.done)
	}
	return runCtx, release, true
}

func (s *Service) cancelActiveScope(ctx context.Context, ownerID, agentID string) error {
	key := scopeKey{ownerID: ownerID, agentID: agentID}
	s.scopeMu.Lock()
	entry, ok := s.activeScopes[key]
	s.scopeMu.Unlock()
	if !ok || entry == nil {
		return nil
	}
	entry.cancel()
	select {
	case <-entry.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) runScopeBatch(ctx context.Context, ownerID, agentID, trigger string) (RunRecord, bool, error) {
	now := s.now().UTC()
	runCtx, release, acquired := s.acquireScope(ctx, ownerID, agentID)
	if !acquired {
		cur, err := s.store.EnsureCursor(ctx, ownerID, agentID, now)
		if err != nil {
			return RunRecord{}, false, err
		}
		finished := now
		rec := RunRecord{
			OwnerID:     ownerID,
			AgentID:     agentID,
			TriggerKind: trigger,
			Generation:  cur.Generation,
			Status:      RunStatusSuperseded,
			StartedAt:   now,
			FinishedAt:  &finished,
			ErrorCode:   string(ErrorCodeSuperseded),
		}
		if err := s.store.InsertRun(ctx, &rec); err != nil {
			return RunRecord{}, false, err
		}
		return rec, false, nil
	}
	defer release()

	cur, err := s.store.EnsureCursor(runCtx, ownerID, agentID, now)
	if err != nil {
		return RunRecord{}, false, err
	}
	rec := RunRecord{
		OwnerID:     ownerID,
		AgentID:     agentID,
		TriggerKind: trigger,
		Generation:  cur.Generation,
		Status:      RunStatusRunning,
		StartedAt:   now,
	}
	if err := s.store.InsertRun(runCtx, &rec); err != nil {
		return RunRecord{}, false, err
	}

	exhausted, err := s.isConsolidationBudgetExhausted(runCtx)
	if err != nil {
		rec.Status = RunStatusFailed
		rec.ErrorCode = "budget_check_failed"
		_ = s.store.FinishRun(context.WithoutCancel(ctx), &rec)
		return rec, false, err
	}
	if exhausted {
		rec.Status = RunStatusBudgetPaused
		rec.ErrorCode = string(ErrorCodeBudgetPaused)
		_ = s.store.FinishRun(context.WithoutCancel(ctx), &rec)
		return rec, true, nil
	}

	if s.episodes == nil {
		rec.Status = RunStatusSucceeded
		_ = s.store.FinishRun(runCtx, &rec)
		return rec, false, nil
	}
	episodes, err := s.episodes.ListEpisodesSince(runCtx, ownerID, agentID, cur.LastDocCreatedAt, cur.LastDocID, s.cfg.BatchSize)
	if err != nil {
		rec.Status = RunStatusFailed
		rec.ErrorCode = "episodes_read_failed"
		_ = s.store.FinishRun(context.WithoutCancel(ctx), &rec)
		return rec, false, err
	}
	episodes = filterLearnEnabledEpisodes(runCtx, s.learnChecker, episodes)
	rec.DocsScanned = len(episodes)
	if len(episodes) == 0 {
		rec.Status = RunStatusSucceeded
		_ = s.store.FinishRun(runCtx, &rec)
		return rec, false, nil
	}

	var existingEntities []Entity
	if s.entities != nil {
		existingEntities, err = s.entities.ListEntities(runCtx, ownerID, []string{agentID}, "", "", 100)
		if err != nil {
			rec.Status = RunStatusFailed
			rec.ErrorCode = "entities_read_failed"
			_ = s.store.FinishRun(context.WithoutCancel(ctx), &rec)
			return rec, false, err
		}
	}

	if s.caller == nil {
		rec.Status = RunStatusFailed
		rec.ErrorCode = string(ErrorCodeUnavailable)
		_ = s.store.FinishRun(context.WithoutCancel(ctx), &rec)
		return rec, false, fault.New(ErrorCodeUnavailable, "consolidation model caller is not configured")
	}
	extractCtx := platformusage.WithAttribution(runCtx, &platformusage.Attribution{
		AgentID:        agentID,
		PrincipalID:    ownerID,
		PrincipalClass: string(principal.ClassOwner),
		BudgetPool:     platformusage.PoolConsolidation,
	})
	extracted, err := s.caller.Extract(extractCtx, &ExtractionInput{
		OwnerID:          ownerID,
		AgentID:          agentID,
		Episodes:         episodes,
		ExistingEntities: existingEntities,
		ExtractPlaybooks: s.cfg.ExtractPlaybooks && trigger != TriggerRebuild,
	})
	if err != nil {
		if fault.HasCode(err, platformusage.ErrorCodePoolBudgetExceeded) || fault.HasCode(err, platformusage.ErrorCodeBudgetExceeded) {
			rec.Status = RunStatusBudgetPaused
			rec.ErrorCode = string(ErrorCodeBudgetPaused)
			_ = s.store.FinishRun(context.WithoutCancel(ctx), &rec)
			return rec, true, nil
		}
		if errors.Is(err, context.Canceled) && ctx.Err() == nil {
			rec.Status = RunStatusSuperseded
			rec.ErrorCode = string(ErrorCodeSuperseded)
			_ = s.store.FinishRun(context.WithoutCancel(ctx), &rec)
			return rec, false, nil
		}
		rec.Status = RunStatusFailed
		rec.ErrorCode = "extraction_failed"
		_ = s.store.FinishRun(context.WithoutCancel(ctx), &rec)
		return rec, false, err
	}

	rec.TokensUsed = extracted.TokensUsed
	rec.CostMicros = extracted.CostMicros
	lastEp := episodes[len(episodes)-1]
	rec.WatermarkDocCreatedAt = sqlite.FormatTime(lastEp.CreatedAt.UTC())
	rec.WatermarkDocID = lastEp.ID

	epByID := make(map[string]Episode, len(episodes))
	batchHasTainted := false
	taintedSessions := make(map[string]bool)
	sessionSpans := make(map[string][2]int64)
	for i := range episodes {
		ep := episodes[i]
		epByID[ep.ID] = ep
		if ep.Tainted {
			batchHasTainted = true
			taintedSessions[ep.SessionID] = true
		}
		if ep.SessionID != "" {
			span, ok := sessionSpans[ep.SessionID]
			if !ok {
				sessionSpans[ep.SessionID] = [2]int64{ep.FromSequence, ep.ToSequence}
			} else {
				if ep.FromSequence > 0 && (span[0] == 0 || ep.FromSequence < span[0]) {
					span[0] = ep.FromSequence
				}
				if ep.ToSequence > span[1] {
					span[1] = ep.ToSequence
				}
				sessionSpans[ep.SessionID] = span
			}
		}
	}

	commitErr := sqlite.RunInTx(runCtx, s.store.DB(), func(txCtx context.Context) error {
		curNow, found, gerr := s.store.GetCursor(txCtx, ownerID, agentID)
		if gerr != nil {
			return gerr
		}
		if !found || curNow.Generation != cur.Generation {
			return errGenerationSuperseded
		}
		if s.entities != nil {
			for i := range extracted.Relations {
				er := extracted.Relations[i]
				if strings.TrimSpace(er.SubjectName) == "" || strings.TrimSpace(er.Predicate) == "" {
					continue
				}
				relTainted := false
				sourceIDs := dedupeStrings(er.SourceDocIDs)
				if len(sourceIDs) == 0 {
					sourceIDs = []string{lastEp.ID}
					if batchHasTainted {
						relTainted = true
					}
				}
				for _, docID := range sourceIDs {
					ep, ok := epByID[docID]
					if !ok || ep.Tainted {
						relTainted = true
					}
				}
				taintSource := ""
				if relTainted {
					taintSource = "consolidation_untrusted"
				}
				subjKind := normalizeEntityKind(er.SubjectKind)
				subjEnt, uerr := s.entities.UpsertEntity(txCtx, ownerID, agentID, &EntityInput{
					Kind:        subjKind,
					Name:        er.SubjectName,
					TaintSource: taintSource,
				})
				if uerr != nil {
					return uerr
				}
				rec.EntitiesUpserted++

				objEntityID := ""
				if strings.TrimSpace(er.ObjectName) != "" {
					objEnt, oerr := s.entities.UpsertEntity(txCtx, ownerID, agentID, &EntityInput{
						Kind:        normalizeEntityKind(er.ObjectKind),
						Name:        er.ObjectName,
						TaintSource: taintSource,
					})
					if oerr != nil {
						return oerr
					}
					objEntityID = objEnt.ID
					rec.EntitiesUpserted++
				}
				objLiteral := strings.TrimSpace(er.ObjectLiteral)
				if objEntityID == "" && objLiteral == "" {
					continue
				}
				validFrom := lastEp.CreatedAt.UTC()
				if er.ValidFrom != nil && !er.ValidFrom.IsZero() {
					validFrom = er.ValidFrom.UTC()
				}
				conf := er.Confidence
				if conf <= 0 {
					conf = 0.8
				}
				if conf > 1 {
					conf = 1
				}
				_, contradicted, rerr := s.store.UpsertRelation(txCtx, &Relation{
					OwnerID:         ownerID,
					AgentID:         agentID,
					SubjectEntityID: subjEnt.ID,
					Predicate:       strings.TrimSpace(er.Predicate),
					ObjectEntityID:  objEntityID,
					ObjectLiteral:   objLiteral,
					Confidence:      conf,
					Tainted:         relTainted,
					ValidFrom:       validFrom,
					SourceDocIDs:    sourceIDs,
				}, now)
				if rerr != nil {
					return rerr
				}
				rec.RelationsUpserted++
				rec.ContradictionsResolved += contradicted
			}
		}

		if s.cfg.ExtractPlaybooks && trigger != TriggerRebuild {
			for i := range extracted.Playbooks {
				epb := extracted.Playbooks[i]
				sessions := dedupeStrings(epb.SourceSessionIDs)
				if len(sessions) < 2 || len(epb.Steps) == 0 ||
					strings.TrimSpace(epb.Slug) == "" ||
					strings.TrimSpace(epb.Title) == "" ||
					strings.TrimSpace(epb.TriggerPattern) == "" {
					continue
				}
				pbTainted, terr := s.isTrajectoryTainted(txCtx, ownerID, sessions, taintedSessions, sessionSpans, epb.FromSequence, epb.ToSequence)
				if terr != nil {
					return terr
				}
				_, created, perr := s.store.UpsertPlaybook(txCtx, &Playbook{
					OwnerID:          ownerID,
					AgentID:          agentID,
					Slug:             epb.Slug,
					Title:            epb.Title,
					TriggerPattern:   epb.TriggerPattern,
					Steps:            epb.Steps,
					Status:           PlaybookStatusQuarantined,
					Tainted:          pbTainted,
					SourceSessionIDs: sessions,
				}, now)
				if perr != nil {
					if fault.HasCode(perr, ErrorCodeInvalidArgument) {
						continue
					}
					return perr
				}
				if created {
					rec.PlaybooksProposed++
				}
			}
		}

		advanced, aerr := s.store.AdvanceCursorIfGeneration(txCtx, ownerID, agentID, cur.Generation, lastEp.CreatedAt, lastEp.ID, now)
		if aerr != nil {
			return aerr
		}
		if !advanced {
			return errGenerationSuperseded
		}
		return nil
	})
	if commitErr != nil {
		if errors.Is(commitErr, errGenerationSuperseded) || (errors.Is(commitErr, context.Canceled) && ctx.Err() == nil) {
			rec.Status = RunStatusSuperseded
			rec.ErrorCode = string(ErrorCodeSuperseded)
			_ = s.store.FinishRun(context.WithoutCancel(ctx), &rec)
			return rec, false, nil
		}
		rec.Status = RunStatusFailed
		rec.ErrorCode = "commit_failed"
		_ = s.store.FinishRun(context.WithoutCancel(ctx), &rec)
		return rec, false, commitErr
	}

	rec.Status = RunStatusSucceeded
	if err := s.store.FinishRun(runCtx, &rec); err != nil {
		return rec, false, err
	}
	return rec, false, nil
}

func (s *Service) isTrajectoryTainted(
	ctx context.Context,
	ownerID string,
	sessions []string,
	taintedSessions map[string]bool,
	sessionSpans map[string][2]int64,
	explicitFrom, explicitTo int64,
) (bool, error) {
	for _, sid := range sessions {
		if taintedSessions[sid] {
			return true, nil
		}
		if s.taintSpan != nil {
			fromSeq, toSeq := explicitFrom, explicitTo
			if span, ok := sessionSpans[sid]; ok {
				if fromSeq <= 0 {
					fromSeq = span[0]
				}
				if toSeq <= 0 {
					toSeq = span[1]
				}
			}
			if fromSeq <= 0 {
				fromSeq = 1
			}
			if toSeq <= 0 {
				toSeq = math.MaxInt64
			} else if toSeq < fromSeq {
				toSeq = fromSeq
			}
			tainted, err := s.taintSpan.HasTaintInSpan(ctx, ownerID, sid, fromSeq, toSeq)
			if err != nil {
				return true, err
			}
			if tainted {
				return true, nil
			}
		}
	}
	return false, nil
}

func normalizeEntityKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "person", "place", "project", "thing", "organization", "concept", "commitment", "preference":
		return strings.ToLower(strings.TrimSpace(kind))
	default:
		return "concept"
	}
}

type GraphSearchRequest struct {
	OwnerID           string
	AgentIDs          []string
	Query             string
	Kind              string
	Predicate         string
	IncludeHistorical bool
	CleanOnly         bool
	Limit             int
}

type GraphSearchResult struct {
	Entities  []Entity   `json:"entities"`
	Relations []Relation `json:"relations"`
}

func (s *Service) SearchGraph(ctx context.Context, req *GraphSearchRequest) (GraphSearchResult, error) {
	if s == nil || s.store == nil {
		return GraphSearchResult{}, fault.New(ErrorCodeInvalidArgument, "consolidation service must not be nil")
	}
	if req == nil {
		return GraphSearchResult{}, fault.New(ErrorCodeInvalidArgument, "graph search request must not be nil")
	}
	owner := strings.TrimSpace(req.OwnerID)
	if owner == "" {
		owner = principal.OwnerID
	}
	limit := req.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var entities []Entity
	var entityIDs []string
	if s.entities != nil {
		var err error
		entities, err = s.entities.ListEntities(ctx, owner, req.AgentIDs, strings.TrimSpace(req.Kind), strings.TrimSpace(req.Query), limit)
		if err != nil {
			return GraphSearchResult{}, err
		}
		if req.CleanOnly {
			clean := make([]Entity, 0, len(entities))
			for i := range entities {
				if strings.TrimSpace(entities[i].TaintSource) == "" {
					clean = append(clean, entities[i])
				}
			}
			entities = clean
		}
		for i := range entities {
			entityIDs = append(entityIDs, entities[i].ID)
		}
	}
	if strings.TrimSpace(req.Query) != "" && len(entityIDs) == 0 && strings.TrimSpace(req.Predicate) == "" {
		return GraphSearchResult{Entities: []Entity{}, Relations: []Relation{}}, nil
	}
	relations, err := s.store.ListRelations(ctx, &RelationFilter{
		OwnerID:           owner,
		AgentIDs:          req.AgentIDs,
		EntityIDs:         entityIDs,
		Predicate:         strings.TrimSpace(req.Predicate),
		IncludeHistorical: req.IncludeHistorical,
		CleanOnly:         req.CleanOnly,
		Limit:             limit,
	})
	if err != nil {
		return GraphSearchResult{}, err
	}
	if entities == nil {
		entities = []Entity{}
	}
	if relations == nil {
		relations = []Relation{}
	}
	return GraphSearchResult{Entities: entities, Relations: relations}, nil
}

func (s *Service) ListPlaybooks(ctx context.Context, filter *PlaybookFilter) ([]Playbook, error) {
	if s == nil || s.store == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "consolidation service must not be nil")
	}
	return s.store.ListPlaybooks(ctx, filter)
}

func (s *Service) ApprovePlaybook(ctx context.Context, ownerID, idOrSlug, verifiedBy string) (Playbook, error) {
	if s == nil || s.store == nil {
		return Playbook{}, fault.New(ErrorCodeInvalidArgument, "consolidation service must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		owner = principal.OwnerID
	}
	pb, found, err := s.store.GetPlaybook(ctx, owner, idOrSlug)
	if err != nil {
		return Playbook{}, err
	}
	if !found {
		return Playbook{}, fault.New(ErrorCodeNotFound, "playbook not found")
	}
	if pb.Tainted {
		return Playbook{}, fault.New(ErrorCodePlaybookTainted, "cannot approve a tainted playbook")
	}
	if PlaybookContainsSecret(&pb, s.secrets) {
		return Playbook{}, fault.New(ErrorCodePlaybookSecretDetected, "cannot approve a playbook containing secret or credential material")
	}
	benchmarkRunID := pb.BenchmarkRunID
	if s.benchmark != nil {
		runID, passed, berr := s.benchmark.VerifyPlaybook(ctx, &pb)
		if berr != nil {
			return Playbook{}, fault.Wrap(ErrorCodeBenchmarkFailed, "playbook benchmark verification failed", berr)
		}
		if !passed {
			return Playbook{}, fault.New(ErrorCodeBenchmarkFailed, "playbook did not pass replay trajectory benchmark gate")
		}
		benchmarkRunID = runID
	}
	if strings.TrimSpace(verifiedBy) == "" {
		verifiedBy = owner
	}
	return s.store.SetPlaybookActive(ctx, owner, pb.ID, benchmarkRunID, verifiedBy, s.now().UTC())
}

func (s *Service) RetirePlaybook(ctx context.Context, ownerID, idOrSlug string) (Playbook, error) {
	if s == nil || s.store == nil {
		return Playbook{}, fault.New(ErrorCodeInvalidArgument, "consolidation service must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		owner = principal.OwnerID
	}
	return s.store.RetirePlaybook(ctx, owner, idOrSlug, s.now().UTC())
}

func (s *Service) CascadeForget(ctx context.Context, ownerID string, docIDs, sessionIDs []string) (ForgetResult, error) {
	if s == nil || s.store == nil {
		return ForgetResult{}, fault.New(ErrorCodeInvalidArgument, "consolidation service must not be nil")
	}
	now := s.now().UTC()
	var total ForgetResult
	err := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		docRes, err := s.store.CascadeForgetDocuments(txCtx, ownerID, docIDs, now)
		if err != nil {
			return err
		}
		sessRes, err := s.store.CascadeForgetSessions(txCtx, ownerID, sessionIDs, now)
		if err != nil {
			return err
		}
		total = ForgetResult{
			RelationsDeleted:    docRes.RelationsDeleted,
			RelationsReverified: docRes.RelationsReverified,
			PlaybooksDeleted:    sessRes.PlaybooksDeleted,
			PlaybooksRetired:    sessRes.PlaybooksRetired,
			PlaybooksUpdated:    sessRes.PlaybooksUpdated,
		}
		return nil
	})
	if err != nil {
		return ForgetResult{}, fmt.Errorf("cascade forget consolidation artifacts: %w", err)
	}
	return total, nil
}
