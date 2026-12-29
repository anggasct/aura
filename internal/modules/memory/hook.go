package memory

import (
	"cmp"
	"context"
	"log/slog"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

func runAfterTurnProjection(ctx context.Context, service *Service, logger *slog.Logger, req *turn.TurnRequest, events []turn.Event) error {
	if service == nil {
		return fault.New(ErrorCodeInvalidArgument, "memory service must not be nil")
	}
	if req == nil {
		return fault.New(ErrorCodeInvalidArgument, "turn request must not be nil")
	}
	if !service.isSessionLearnEnabled(ctx, req.SessionID) {
		return nil
	}
	converted := make([]*Event, 0, len(events))
	for i := range events {
		converted = append(converted, &Event{
			ID:        events[i].ID,
			SessionID: events[i].SessionID,
			Sequence:  events[i].Sequence,
			TurnID:    events[i].TurnID,
			Author:    events[i].Author,
			Kind:      events[i].Kind,
			Payload:   events[i].Payload,
			CreatedAt: events[i].CreatedAt,
		})
	}
	result, err := projectTurn(ctx, &turnProjection{service: service, req: req, events: converted})
	if result.Dropped > 0 && logger != nil {
		logger.DebugContext(ctx, "memory projection dropped secrets", "dropped", result.Dropped, "turn_id", req.TurnID)
	}
	if _, purgeErr := service.PurgeExpired(ctx, time.Now().UTC(), 100); purgeErr != nil && logger != nil {
		logger.WarnContext(ctx, "memory expiry failed", "error", purgeErr, "turn_id", req.TurnID)
	}
	return err
}

func isOwnerTurn(req *turn.TurnRequest) bool {
	if req == nil {
		return false
	}
	return req.PrincipalClass == principal.ClassOwner && principal.ClassForPrincipal(req.PrincipalID) == principal.ClassOwner
}

// isGeneralTurn reports a turn of the built-in worker, which keeps no memory.
func isGeneralTurn(req *turn.TurnRequest) bool {
	return req != nil && req.AgentID == auraagent.GeneralID
}

func runAfterTurn(ctx context.Context, service *Service, summaryModel *SummaryModel, summarizer Summarizer, logger *slog.Logger, req *turn.TurnRequest, events []turn.Event) error {
	if isGeneralTurn(req) {
		return nil
	}
	err := runAfterTurnProjection(ctx, service, logger, req, events)
	if isOwnerTurn(req) && summaryModel != nil && summarizer != nil {
		summaryCtx := model.EnsureSessionID(ctx, cmp.Or(req.SessionID, "bg:memory-summary"))
		if _, _, summaryErr := service.SummarizeClosedRange(summaryCtx, req.PrincipalID, req.SessionID, summaryModel, summarizer); summaryErr != nil && logger != nil {
			logger.WarnContext(ctx, "memory range summary failed", "error", summaryErr, "turn_id", req.TurnID)
		}
	}
	return err
}

func runAfterTurnAsync(ctx context.Context, service *Service, enqueuer SummaryEnqueuer, logger *slog.Logger, req *turn.TurnRequest, events []turn.Event) error {
	if isGeneralTurn(req) {
		return nil
	}
	if req != nil && !service.isSessionLearnEnabled(ctx, req.SessionID) {
		return nil
	}
	err := runAfterTurnProjection(ctx, service, logger, req, events)
	if isOwnerTurn(req) && enqueuer != nil {
		if !enqueuer.Enqueue(req.PrincipalID, req.SessionID) && logger != nil {
			logger.DebugContext(ctx, "memory range summary queue full", "component", "memory", "session_id", req.SessionID, "turn_id", req.TurnID)
		}
	}
	return err
}

type turnProjection struct {
	service *Service
	req     *turn.TurnRequest
	events  []*Event
}

func projectTurn(ctx context.Context, p *turnProjection) (BatchResult, error) {
	service, req, events := p.service, p.req, p.events
	if req.Origin != turn.OriginSchedule {
		return service.ProjectTurnBatch(ctx, req, events)
	}
	return service.ProjectRunOutputForTurn(ctx, req, events)
}

func (m *Module) AfterTurn(ctx context.Context, req *turn.TurnRequest, events []turn.Event) error {
	if m == nil {
		return fault.New(ErrorCodeInvalidArgument, "memory module must not be nil")
	}
	if isGeneralTurn(req) {
		return nil
	}
	if m.messageIndex != nil && req != nil && len(events) > 0 {
		if err := m.messageIndex.IndexTurnEvents(ctx, req.PrincipalID, req.SessionID, events); err != nil && m.logger != nil {
			m.logger.WarnContext(ctx, "message search index update failed", "component", "memory", "error", err)
		}
	}
	var enqueuer SummaryEnqueuer
	if m.summaryWorker != nil {
		enqueuer = m.summaryWorker
	}
	return runAfterTurnAsync(ctx, m.service, enqueuer, m.logger, req, events)
}

func NewTurnHook(service *Service, summaryModel *SummaryModel, summarizer Summarizer, logger *slog.Logger) turn.TurnHook {
	return &turnHook{
		service:      service,
		summaryModel: summaryModel,
		summarizer:   summarizer,
		logger:       logger,
	}
}

func NewAsyncTurnHook(service *Service, enqueuer SummaryEnqueuer, logger *slog.Logger) turn.TurnHook {
	return &asyncTurnHook{
		service:  service,
		enqueuer: enqueuer,
		logger:   logger,
	}
}

type turnHook struct {
	service      *Service
	summaryModel *SummaryModel
	summarizer   Summarizer
	logger       *slog.Logger
}

func (h *turnHook) AfterTurn(ctx context.Context, req *turn.TurnRequest, events []turn.Event) error {
	return runAfterTurn(ctx, h.service, h.summaryModel, h.summarizer, h.logger, req, events)
}

type asyncTurnHook struct {
	service  *Service
	enqueuer SummaryEnqueuer
	logger   *slog.Logger
}

func (h *asyncTurnHook) AfterTurn(ctx context.Context, req *turn.TurnRequest, events []turn.Event) error {
	return runAfterTurnAsync(ctx, h.service, h.enqueuer, h.logger, req, events)
}
