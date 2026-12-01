package runtimeadk

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/turn"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

type contextLayerMetrics struct {
	systemBytes    int
	toolsCount     int
	toolsBytes     int
	historyBytes   int
	recallBytes    int
	profileBytes   int
	skillsBytes    int
	knowledgeBytes int
	userBytes      int
}

func (m contextLayerMetrics) totalBytes() int {
	return m.systemBytes + m.toolsBytes + m.historyBytes + m.recallBytes + m.profileBytes + m.skillsBytes + m.knowledgeBytes + m.userBytes
}

type contextLayerObserver struct {
	ephemeral      []string
	recallBytes    int
	profileBytes   int
	skillsBytes    int
	knowledgeBytes int
	logger         *slog.Logger
	turnID         string
	sessionID      string
	recorded       atomic.Bool
	budgetProvider func(ctx context.Context, metrics contextLayerMetrics) string
	budgetOnce     sync.Once
	budgetLine     string
}

func withUntrustedContextAndTelemetry(blocks []turn.ContextBlock, logger *slog.Logger, turnID, sessionID string) llmagent.BeforeModelCallback {
	return withUntrustedContextAndBudget(blocks, logger, turnID, sessionID, nil)
}

func withUntrustedContextAndBudget(
	blocks []turn.ContextBlock,
	logger *slog.Logger,
	turnID, sessionID string,
	budgetProvider func(ctx context.Context, metrics contextLayerMetrics) string,
) llmagent.BeforeModelCallback {
	recallBytes, profileBytes, skillsBytes, knowledgeBytes := measureContextBlocks(blocks)
	obs := &contextLayerObserver{
		ephemeral:      collectEphemeralContents(blocks),
		recallBytes:    recallBytes,
		profileBytes:   profileBytes,
		skillsBytes:    skillsBytes,
		knowledgeBytes: knowledgeBytes,
		logger:         logger,
		turnID:         turnID,
		sessionID:      sessionID,
		budgetProvider: budgetProvider,
	}
	return obs.beforeModel
}

func (o *contextLayerObserver) beforeModel(actx agent.Context, req *adkmodel.LLMRequest) (resp *adkmodel.LLMResponse, err error) {
	if req == nil {
		return resp, err
	}
	insertIdx := latestUserTurnIndex(req.Contents)
	historyBytes := measureContentsBytes(req.Contents[:insertIdx])
	userBytes := measureContentsBytes(req.Contents[insertIdx:])

	var metrics contextLayerMetrics
	metricsComputed := false
	computeMetrics := func() contextLayerMetrics {
		if !metricsComputed {
			toolsCount, toolsBytes := measureTools(req.Config)
			metrics = contextLayerMetrics{
				systemBytes:    measureSystemBytes(req.Config),
				toolsCount:     toolsCount,
				toolsBytes:     toolsBytes,
				historyBytes:   historyBytes,
				recallBytes:    o.recallBytes,
				profileBytes:   o.profileBytes,
				skillsBytes:    o.skillsBytes,
				knowledgeBytes: o.knowledgeBytes,
				userBytes:      userBytes,
			}
			metricsComputed = true
		}
		return metrics
	}

	if o.budgetProvider != nil {
		o.budgetOnce.Do(func() {
			var ctx context.Context
			if actx != nil {
				ctx = actx
			}
			o.budgetLine = strings.TrimSpace(o.budgetProvider(ctx, computeMetrics()))
		})
	}

	extraCount := len(o.ephemeral)
	if o.budgetLine != "" {
		extraCount++
	}
	if extraCount > 0 {
		updated := make([]*genai.Content, 0, len(req.Contents)+extraCount)
		updated = append(updated, req.Contents[:insertIdx]...)
		for _, block := range o.ephemeral {
			updated = append(updated, &genai.Content{
				Role:  genai.RoleUser,
				Parts: []*genai.Part{{Text: block}},
			})
		}
		if o.budgetLine != "" {
			updated = append(updated, &genai.Content{
				Role:  genai.RoleUser,
				Parts: []*genai.Part{{Text: o.budgetLine}},
			})
		}
		updated = append(updated, req.Contents[insertIdx:]...)
		req.Contents = updated
	}
	if o.recorded.CompareAndSwap(false, true) {
		recordContextLayerMetrics(actx, o.logger, o.turnID, o.sessionID, computeMetrics())
	}
	return resp, err
}

func collectEphemeralContents(blocks []turn.ContextBlock) []string {
	var out []string
	for i := range blocks {
		if blocks[i].Placement != turn.ContextPlacementEphemeral {
			continue
		}
		if content := strings.TrimSpace(blocks[i].Content); content != "" {
			out = append(out, content)
		}
	}
	return out
}

func latestUserTurnIndex(contents []*genai.Content) int {
	for i := len(contents) - 1; i >= 0; i-- {
		c := contents[i]
		if c == nil {
			continue
		}
		if c.Role != "" && c.Role != genai.RoleUser {
			continue
		}
		if hasFunctionResponse(c) {
			continue
		}
		return i
	}
	return len(contents)
}

func hasFunctionResponse(c *genai.Content) bool {
	if c == nil {
		return false
	}
	for _, p := range c.Parts {
		if p != nil && p.FunctionResponse != nil {
			return true
		}
	}
	return false
}

func measureContextBlocks(blocks []turn.ContextBlock) (recallBytes, profileBytes, skillsBytes, knowledgeBytes int) {
	for i := range blocks {
		size := len(strings.TrimSpace(blocks[i].Content))
		if size == 0 {
			continue
		}
		switch blocks[i].Order {
		case turn.ContextOrderRecall:
			recallBytes += size
		case turn.ContextOrderProfile:
			profileBytes += size
		case turn.ContextOrderSkills:
			skillsBytes += size
		case turn.ContextOrderKnowledge:
			knowledgeBytes += size
		}
	}
	return recallBytes, profileBytes, skillsBytes, knowledgeBytes
}

func measureSystemBytes(cfg *genai.GenerateContentConfig) int {
	if cfg == nil || cfg.SystemInstruction == nil {
		return 0
	}
	total := 0
	for _, p := range cfg.SystemInstruction.Parts {
		if p != nil {
			total += len(p.Text)
		}
	}
	return total
}

func measureTools(cfg *genai.GenerateContentConfig) (count, totalBytes int) {
	if cfg == nil {
		return 0, 0
	}
	for _, toolSet := range cfg.Tools {
		if toolSet == nil {
			continue
		}
		for _, fd := range toolSet.FunctionDeclarations {
			if fd == nil {
				continue
			}
			count++
			totalBytes += len(fd.Name) + len(fd.Description)
			if fd.ParametersJsonSchema != nil {
				if raw, err := json.Marshal(fd.ParametersJsonSchema); err == nil {
					totalBytes += len(raw)
				}
			} else if fd.Parameters != nil {
				if raw, err := json.Marshal(fd.Parameters); err == nil {
					totalBytes += len(raw)
				}
			}
		}
	}
	return count, totalBytes
}

func measureContentsBytes(contents []*genai.Content) int {
	total := 0
	for _, c := range contents {
		if c == nil {
			continue
		}
		for _, p := range c.Parts {
			if p == nil {
				continue
			}
			total += len(p.Text)
			if p.FunctionCall != nil {
				total += len(p.FunctionCall.Name)
				if raw, err := json.Marshal(p.FunctionCall.Args); err == nil {
					total += len(raw)
				}
			}
			if p.FunctionResponse != nil {
				total += len(p.FunctionResponse.Name)
				if raw, err := json.Marshal(p.FunctionResponse.Response); err == nil {
					total += len(raw)
				}
			}
		}
	}
	return total
}

func recordContextLayerMetrics(ctx context.Context, logger *slog.Logger, turnID, sessionID string, m contextLayerMetrics) {
	if ctx != nil {
		if span := trace.SpanFromContext(ctx); span.IsRecording() {
			span.SetAttributes(
				attribute.Int(telemetry.AttrTurnSystemBytes, m.systemBytes),
				attribute.Int(telemetry.AttrTurnToolsCount, m.toolsCount),
				attribute.Int(telemetry.AttrTurnToolsBytes, m.toolsBytes),
				attribute.Int(telemetry.AttrTurnHistoryBytes, m.historyBytes),
				attribute.Int(telemetry.AttrTurnRecallBytes, m.recallBytes),
				attribute.Int(telemetry.AttrTurnFactsBytes, m.profileBytes),
				attribute.Int(telemetry.AttrTurnSkillsBytes, m.skillsBytes),
				attribute.Int(telemetry.AttrTurnKnowledgeBytes, m.knowledgeBytes),
				attribute.Int(telemetry.AttrTurnUserBytes, m.userBytes),
			)
		}
	}
	if logger == nil {
		return
	}
	total := m.totalBytes()
	args := []any{
		"component", "turn",
		"turn_id", turnID,
		"session_id", sessionID,
		"system_bytes", m.systemBytes,
		"tools_count", m.toolsCount,
		"tools_bytes", m.toolsBytes,
		"history_bytes", m.historyBytes,
		"recall_bytes", m.recallBytes,
		"profile_bytes", m.profileBytes,
		"skills_bytes", m.skillsBytes,
		"knowledge_bytes", m.knowledgeBytes,
		"user_bytes", m.userBytes,
		"total_bytes", total,
		"estimated_tokens", total / 4,
	}
	if ctx == nil {
		return
	}
	logger.InfoContext(ctx, "turn context layers", args...)
}
