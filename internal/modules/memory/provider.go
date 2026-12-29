package memory

import (
	"cmp"
	"context"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/anggasct/aura/internal/modules/memory/consolidation"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/textsearch"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const SpanMemoryRecall = "memory_recall"

const (
	AttrRecallOutcome        = "aura.recall.outcome"
	AttrRecallMode           = "aura.recall.mode"
	AttrRecallSummarized     = "aura.recall.summarized"
	AttrRecallDocuments      = "aura.recall.documents"
	AttrRecallScreened       = "aura.recall.screened"
	AttrRecallScores         = "aura.recall.scores"
	AttrRecallSources        = "aura.recall.sources"
	AttrRecallModelSystem    = "aura.recall.model_system"
	AttrRecallModelName      = "aura.recall.model_name"
	AttrRecallSummaryVersion = "aura.recall.summary_version"
)

type RecallScopes interface {
	RecallScope(agentID string) ([]string, bool)
}

type LiveWindowLookup interface {
	CompactedUpTo(ctx context.Context, sessionID string) (endSequence uint64, compacted bool, err error)
}

type ProviderConfig struct {
	Scopes         RecallScopes
	Model          *SummaryModel
	Summarizer     Summarizer
	LiveWindow     LiveWindowLookup
	Consolidation  *consolidation.Service
	Logger         *slog.Logger
	TracerProvider trace.TracerProvider
	Now            func() time.Time
}

type Provider struct {
	service       *Service
	scopes        RecallScopes
	model         *SummaryModel
	summarizer    Summarizer
	liveWindow    LiveWindowLookup
	consolidation *consolidation.Service
	sessionDedupe *sessionRecallTracker
	logger        *slog.Logger
	tracer        trace.Tracer
	now           func() time.Time
}

func NewProvider(service *Service, config *ProviderConfig) (*Provider, error) {
	if service == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory service must not be nil")
	}
	if config == nil || config.Scopes == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory recall scopes must not be nil")
	}
	tp := config.TracerProvider
	if tp == nil {
		tp = otel.GetTracerProvider()
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}
	logger := config.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Provider{
		service:       service,
		scopes:        config.Scopes,
		model:         config.Model,
		summarizer:    config.Summarizer,
		liveWindow:    config.LiveWindow,
		consolidation: config.Consolidation,
		sessionDedupe: newSessionRecallTracker(),
		logger:        logger,
		tracer:        tp.Tracer(SpanMemoryRecall),
		now:           now,
	}, nil
}

func (p *Provider) TurnContext(ctx context.Context, req *turn.TurnRequest) ([]turn.ContextBlock, error) {
	if req != nil && req.UntrustedContext != nil {
		return nil, nil
	}
	evidence, err := p.RecallTurn(ctx, req)
	if err != nil {
		return nil, err
	}
	var blocks []turn.ContextBlock
	if evidence != nil {
		content := turn.RenderUntrustedRecallBounded(evidence, recallRenderByteBudget(p.service.tokens))
		if content != "" {
			var docIDs []string
			for i := range evidence.Documents {
				if id := strings.TrimSpace(evidence.Documents[i].ID); id != "" {
					docIDs = append(docIDs, id)
				}
			}
			var used *turn.ContextUsed
			if len(docIDs) > 0 {
				used = &turn.ContextUsed{MemoryDocIDs: docIDs}
			}
			block := turn.ContextBlock{
				Order:     turn.ContextOrderRecall,
				Placement: turn.ContextPlacementEphemeral,
				Content:   content,
				Caveat:    turn.RecallEvidenceCaveat,
				Used:      used,
			}
			if evidence.Tainted {
				block.Taint = &turn.TaintMark{Source: turn.TaintSourceRecall}
			}
			blocks = append(blocks, block)
		}
	}
	if p.consolidation != nil && req != nil {
		agents, known := p.scopes.RecallScope(req.AgentID)
		if known && len(agents) > 0 {
			extra, cerr := p.consolidation.BuildTurnContext(ctx, req, agents)
			if cerr != nil {
				return nil, cerr
			}
			blocks = append(blocks, extra...)
		}
	}
	if len(blocks) == 0 {
		return nil, nil
	}
	return blocks, nil
}

func isNoiseRecallQuery(query string) bool {
	return textsearch.IsNoiseQuery(query)
}

func (p *Provider) Required(req *turn.TurnRequest) bool {
	return req != nil && req.RequireRecall
}

func (p *Provider) RecallTurn(ctx context.Context, req *turn.TurnRequest) (*turn.UntrustedRecall, error) {
	if ctx == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	start := p.now().UTC()
	evidence, observation, err := p.recall(ctx, req)
	observation.Duration = p.now().UTC().Sub(start)
	p.service.observe(ctx, observation)
	p.emitSpan(ctx, observation)
	if err != nil {
		return nil, err
	}
	return evidence, nil
}

func (p *Provider) sessionAlreadyTainted(ctx context.Context, req *turn.TurnRequest) bool {
	if req == nil {
		return false
	}
	if req.PrincipalClass != "" && req.PrincipalClass != principal.ClassOwner {
		return true
	}
	if req.PrincipalID != "" && principal.ClassForPrincipal(req.PrincipalID) != principal.ClassOwner {
		return true
	}
	if _, tainted := req.AdmissionTaint(); tainted {
		return true
	}
	if p == nil || p.service == nil || p.service.taintMarks == nil || req.SessionID == "" {
		return false
	}
	marks, err := p.service.taintMarks.SessionMarks(ctx, []string{req.SessionID})
	if err != nil {
		if p.logger != nil {
			p.logger.DebugContext(ctx, "memory session taint lookup failed", "component", "memory", "session_id", req.SessionID, "error", err)
		}
		return false
	}
	_, marked := marks[req.SessionID]
	return marked
}

func (p *Provider) recall(ctx context.Context, req *turn.TurnRequest) (*turn.UntrustedRecall, *Observation, error) {
	observation := &Observation{}
	if req != nil && req.AgentID == auraagent.GeneralID {
		observation.Outcome = OutcomeEmpty
		return nil, observation, nil
	}
	if req == nil {
		observation.Outcome = string(ErrorCodeInvalidArgument)
		return nil, observation, fault.New(ErrorCodeInvalidArgument, "turn request must not be nil")
	}
	if strings.TrimSpace(req.PrincipalID) == "" || strings.TrimSpace(req.SessionID) == "" {
		observation.Outcome = string(ErrorCodeInvalidArgument)
		return nil, observation, fault.New(ErrorCodeInvalidArgument, "recall owner and session must not be empty")
	}
	query := runtimeingress.QueryText(req.Parts)
	if query == "" || isNoiseRecallQuery(query) {
		observation.Outcome = OutcomeEmpty
		return nil, observation, nil
	}
	readable, known := p.scopes.RecallScope(req.AgentID)
	if !known {
		observation.Outcome = string(ErrorCodeQueryInvalid)
		return nil, observation, fault.New(ErrorCodeQueryInvalid, "recall persona is not registered")
	}
	var activeMaxSeq uint64
	excludeActiveWindow := false
	if p.liveWindow != nil {
		excludeActiveWindow = true
		endSeq, compacted, err := p.liveWindow.CompactedUpTo(ctx, req.SessionID)
		if err != nil {
			p.logger.DebugContext(ctx, "memory live window lookup failed", "component", "memory", "session_id", req.SessionID, "error", err)
		} else if compacted {
			activeMaxSeq = endSeq
		}
	}
	now := p.now().UTC()
	excludeTainted := !p.sessionAlreadyTainted(ctx, req)
	result, err := p.service.RecallWithSummary(ctx, &RecallRequest{
		OwnerID:                  req.PrincipalID,
		PrincipalClass:           req.PrincipalClass,
		AgentIDs:                 readable,
		SessionID:                req.SessionID,
		Query:                    query,
		Before:                   now,
		Now:                      now,
		ExcludeActiveWindow:      excludeActiveWindow,
		ActiveSessionMaxSequence: activeMaxSeq,
		ExcludeTainted:           excludeTainted,
		SkipDocument:             p.sessionDedupe.skipFunc(req.SessionID, req.TurnID, activeMaxSeq),
	}, p.model, p.summarizer)
	if err != nil {
		observation.Outcome = string(ErrorCodeUnavailable)
		if code, ok := fault.CodeOf[ErrorCode](err); ok {
			observation.Outcome = string(code)
		}
		return nil, observation, err
	}
	observation.Mode = cmp.Or(result.Mode, ModeLexical)
	summaryTainted := result.Tainted
	screened := p.screen(&result)
	observation.Screened = screened
	p.sessionDedupe.filter(req.SessionID, req.TurnID, activeMaxSeq, now, &result)
	if len(result.Documents) > 0 || result.Summary != "" {
		rendered, includedDocs, includedSummary := turn.FitUntrustedRecall(result.Evidence(), recallRenderByteBudget(p.service.tokens))
		if rendered == "" {
			result.Documents = nil
			result.Summary = ""
		} else {
			if includedDocs < len(result.Documents) {
				result.Documents = result.Documents[:includedDocs]
			}
			if !includedSummary {
				result.Summary = ""
			}
		}
	}
	p.sessionDedupe.record(req.SessionID, req.TurnID, activeMaxSeq, now, &result)
	observation.Summarized = result.Summary != ""
	if p.model != nil {
		observation.ModelProtocol = p.model.Protocol
		observation.ModelName = p.model.Name
	}
	if result.Summary != "" {
		observation.SummaryVersion = defaultSummaryPromptVersion
	}
	for i := range result.Documents {
		if len(observation.Scores) < maxObservedScores {
			observation.Scores = append(observation.Scores, result.Documents[i].Score)
		}
		if len(observation.SourceIDs) < maxObservedSources {
			observation.SourceIDs = append(observation.SourceIDs, result.Documents[i].ID)
		}
	}
	if len(result.Documents) == 0 && result.Summary == "" {
		observation.Outcome = OutcomeEmpty
		return nil, observation, nil
	}
	anyKeptTainted := false
	for i := range result.Documents {
		if result.Documents[i].Tainted {
			anyKeptTainted = true
			break
		}
	}
	result.Tainted = anyKeptTainted || (result.Summary != "" && summaryTainted)
	observation.Documents = len(result.Documents)
	observation.Outcome = OutcomeOK
	return result.Evidence(), observation, nil
}

func (p *Provider) screen(result *RecallContext) int {
	if p.service.secrets == nil {
		return 0
	}
	screened := 0
	kept := result.Documents[:0]
	for i := range result.Documents {
		if p.service.secrets.Contains(result.Documents[i].Content) {
			screened++
			continue
		}
		kept = append(kept, result.Documents[i])
	}
	for i := len(kept); i < len(result.Documents); i++ {
		result.Documents[i] = RecallDocument{}
	}
	result.Documents = kept
	result.Provenance = provenanceFor(kept)
	if result.Summary != "" && p.service.secrets.Contains(result.Summary) {
		result.Summary = ""
		screened++
	}
	return screened
}

func (p *Provider) emitSpan(ctx context.Context, observation *Observation) {
	if p.tracer == nil {
		return
	}
	_, span := p.tracer.Start(ctx, SpanMemoryRecall)
	defer span.End()
	span.SetAttributes(
		attribute.String(AttrRecallOutcome, observation.Outcome),
		attribute.Bool(AttrRecallSummarized, observation.Summarized),
		attribute.Int(AttrRecallDocuments, observation.Documents),
		attribute.Int(AttrRecallScreened, observation.Screened),
	)
	if observation.Mode != "" {
		span.SetAttributes(attribute.String(AttrRecallMode, observation.Mode))
	}
	if len(observation.Scores) > 0 {
		span.SetAttributes(attribute.Float64Slice(AttrRecallScores, observation.Scores))
	}
	if len(observation.SourceIDs) > 0 {
		span.SetAttributes(attribute.StringSlice(AttrRecallSources, observation.SourceIDs))
	}
	if observation.ModelProtocol != "" {
		span.SetAttributes(attribute.String(AttrRecallModelSystem, observation.ModelProtocol))
	}
	if observation.ModelName != "" {
		span.SetAttributes(attribute.String(AttrRecallModelName, observation.ModelName))
	}
	if observation.SummaryVersion != "" {
		span.SetAttributes(attribute.String(AttrRecallSummaryVersion, observation.SummaryVersion))
	}
	if observation.Outcome != OutcomeOK && observation.Outcome != OutcomeEmpty {
		span.SetStatus(codes.Error, "")
	} else {
		span.SetStatus(codes.Ok, "")
	}
}
