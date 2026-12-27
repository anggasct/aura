package usage

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"log/slog"
	"strings"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/vision"
)

const (
	defaultMaxOutputBound    = 4096
	artifactURIScheme        = "artifact://"
	minVisionImageTokens     = 256
	defaultVisionImageTokens = 2048
	maxVisionImageTokens     = 4096
	visionPixelsPerToken     = 750
	maxVisionEstimatedPixels = int64(maxVisionImageTokens) * visionPixelsPerToken
	charsPerEstimatedToken   = 4
)

type Attribution struct {
	AgentID              string
	PrincipalID          string
	PrincipalClass       string
	BudgetPool           string
	ScopeKey             string
	ScopeCapMicros       int64
	ScopeUnpricedMaxRuns int
	GroupKey             string
	SessionID            string
}

type attributionContextKey struct{}

func WithAttribution(ctx context.Context, attr *Attribution) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if attr == nil {
		return ctx
	}
	return context.WithValue(ctx, attributionContextKey{}, *attr)
}

func AttributionFromContext(ctx context.Context) (Attribution, bool) {
	if ctx == nil {
		return Attribution{}, false
	}
	attr, ok := ctx.Value(attributionContextKey{}).(Attribution)
	return attr, ok
}

func mergeAttribution(ctx context.Context, base *Attribution) Attribution {
	var out Attribution
	if base != nil {
		out = *base
	}
	override, ok := AttributionFromContext(ctx)
	if !ok {
		return out
	}
	if override.AgentID != "" {
		out.AgentID = override.AgentID
	}
	if override.PrincipalID != "" {
		out.PrincipalID = override.PrincipalID
	}
	if override.PrincipalClass != "" {
		out.PrincipalClass = override.PrincipalClass
	}
	if override.BudgetPool != "" {
		out.BudgetPool = override.BudgetPool
	}
	if override.ScopeKey != "" {
		out.ScopeKey = override.ScopeKey
	}
	if override.ScopeCapMicros > 0 {
		out.ScopeCapMicros = override.ScopeCapMicros
	}
	if override.ScopeUnpricedMaxRuns > 0 {
		out.ScopeUnpricedMaxRuns = override.ScopeUnpricedMaxRuns
	}
	if override.GroupKey != "" {
		out.GroupKey = override.GroupKey
	}
	if override.SessionID != "" {
		out.SessionID = override.SessionID
	}
	return out
}

type Budgeted struct {
	inner             llm.LLM
	ledger            *Ledger
	modelDefinitionID string
	attribution       Attribution
	logger            *slog.Logger
}

func NewBudgeted(inner llm.LLM, ledger *Ledger, modelDefinitionID string, attribution *Attribution, logger *slog.Logger) (llm.LLM, error) {
	if inner == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: inner model must not be nil", nil)
	}
	if ledger == nil {
		return inner, nil
	}
	if modelDefinitionID == "" {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: model definition id must not be empty", nil)
	}
	if logger == nil {
		logger = slog.Default()
	}
	var attr Attribution
	if attribution != nil {
		attr = *attribution
	}
	return &Budgeted{inner: inner, ledger: ledger, modelDefinitionID: modelDefinitionID, attribution: attr, logger: logger}, nil
}

func (b *Budgeted) Name() string {
	return b.inner.Name()
}

func (b *Budgeted) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		invocationID, attempt, err := b.resolveInvocation(ctx)
		if err != nil {
			yield(nil, err)
			return
		}
		attr := mergeAttribution(ctx, &b.attribution)
		inputTokens, err := estimateInputTokens(req, b.ledger.capsEnabledForScope(ctx, attr.BudgetPool, attr.ScopeKey, attr.ScopeCapMicros))
		if err != nil {
			yield(nil, err)
			return
		}
		reservation, err := b.ledger.Reserve(ctx, &ReserveRequest{
			InvocationID:             invocationID,
			Attempt:                  attempt,
			ModelDefinitionID:        b.modelDefinitionID,
			AgentID:                  attr.AgentID,
			PrincipalID:              attr.PrincipalID,
			PrincipalClass:           attr.PrincipalClass,
			BudgetPool:               attr.BudgetPool,
			ScopeKey:                 attr.ScopeKey,
			ScopeCapMicros:           attr.ScopeCapMicros,
			ScopeUnpricedMaxRuns:     attr.ScopeUnpricedMaxRuns,
			GroupKey:                 attr.GroupKey,
			SessionID:                attr.SessionID,
			KnownInputTokens:         inputTokens,
			RequestedMaxOutputTokens: requestedMaxOutput(req),
		})
		if err != nil {
			yield(nil, err)
			return
		}

		var final *llm.LLMResponse
		for resp, err := range b.inner.GenerateContent(ctx, req, stream) {
			if err != nil {
				last := resp
				if last == nil {
					last = final
				}
				if _, settleErr := b.ledger.Settle(ctx, &SettleRequest{ReservationID: reservation.ID}); settleErr != nil {
					yield(last, errors.Join(err, settleErr))
				} else {
					yield(last, err)
				}
				return
			}
			if resp != nil {
				final = resp
			}
			if !yield(resp, nil) {
				if _, settleErr := b.ledger.Settle(ctx, &SettleRequest{ReservationID: reservation.ID}); settleErr != nil {
					b.logger.WarnContext(ctx, "usage settlement failed after consumer stop",
						"component", "usage", "reservation_id", reservation.ID, "error", settleErr)
				}
				return
			}
		}
		settleReq := &SettleRequest{ReservationID: reservation.ID}
		if final != nil && final.TurnComplete {
			settleReq = settleForResponse(reservation.ID, final)
		}
		if _, settleErr := b.ledger.Settle(ctx, settleReq); settleErr != nil {
			yield(final, settleErr)
		}
	}
}

func settleForResponse(reservationID string, resp *llm.LLMResponse) *SettleRequest {
	if resp == nil {
		return &SettleRequest{ReservationID: reservationID}
	}
	usage := Usage{}
	if resp.UsageMetadata != nil {
		usage.InputTokens = int64(resp.UsageMetadata.PromptTokenCount)
		usage.OutputTokens = int64(resp.UsageMetadata.CandidatesTokenCount)
		usage.CacheTokens = int64(resp.UsageMetadata.CachedContentTokenCount)
		usage.CacheWriteTokens = int64(resp.UsageMetadata.CacheCreationTokenCount)
		usage.ReasoningTokens = int64(resp.UsageMetadata.ThoughtsTokenCount)
	}
	payload, err := json.Marshal(resp.UsageMetadata)
	if err != nil {
		payload = []byte("{}")
	}
	var actualModelDefinitionID string
	if resp.CustomMetadata != nil {
		if raw, ok := resp.CustomMetadata["model_definition_id"].(string); ok {
			actualModelDefinitionID = strings.TrimSpace(raw)
		}
	}
	return &SettleRequest{
		ReservationID:           reservationID,
		ActualModelDefinitionID: actualModelDefinitionID,
		Usage:                   usage,
		UsageJSON:               payload,
	}
}

func (b *Budgeted) resolveInvocation(ctx context.Context) (invocationID string, attempt int, err error) {
	if id, attempt, ok := invocationFrom(ctx); ok {
		return id, attempt, nil
	}
	id, err := randomID()
	if err != nil {
		return "", 0, err
	}
	return id, 0, nil
}

func estimateInputTokens(req *llm.LLMRequest, strict bool) (int64, error) {
	if req == nil {
		return 0, nil
	}
	chars := 0
	if req.Config != nil {
		if req.Config.SystemInstruction != nil {
			for _, part := range req.Config.SystemInstruction.Parts {
				n, err := partSize(part, strict)
				if err != nil {
					return 0, err
				}
				chars += n
			}
		}
		for _, tool := range req.Config.Tools {
			if tool == nil {
				continue
			}
			for _, fd := range tool.FunctionDeclarations {
				if fd == nil {
					continue
				}
				chars += jsonSize(fd)
			}
		}
	}
	for _, content := range req.Contents {
		if content == nil {
			continue
		}
		for _, part := range content.Parts {
			n, err := partSize(part, strict)
			if err != nil {
				return 0, err
			}
			chars += n
		}
	}
	return int64((chars + charsPerEstimatedToken - 1) / charsPerEstimatedToken), nil
}

type visionImageEstimateMeta struct {
	Width        int   `json:"width"`
	Height       int   `json:"height"`
	EncodedBytes int64 `json:"encoded_bytes"`
}

func estimateArtifactImageTokens(part *llm.Part) int {
	if part != nil && part.PartMetadata != nil {
		if raw, ok := part.PartMetadata[vision.PartMetadataKey].(string); ok && raw != "" {
			var meta visionImageEstimateMeta
			if err := json.Unmarshal([]byte(raw), &meta); err == nil && meta.Width > 0 && meta.Height > 0 {
				if int64(meta.Width) > maxVisionEstimatedPixels/int64(meta.Height) {
					return maxVisionImageTokens
				}
				pixels := int64(meta.Width) * int64(meta.Height)
				tokens := (pixels + visionPixelsPerToken - 1) / visionPixelsPerToken
				if tokens < minVisionImageTokens {
					return minVisionImageTokens
				}
				if tokens > maxVisionImageTokens {
					return maxVisionImageTokens
				}
				return int(tokens)
			}
		}
	}
	return defaultVisionImageTokens
}

func partSize(part *llm.Part, strict bool) (int, error) {
	if part == nil {
		return 0, nil
	}
	size := len(part.Text)
	if part.FunctionCall != nil {
		size += jsonSize(part.FunctionCall)
	}
	if part.FunctionResponse != nil {
		size += jsonSize(part.FunctionResponse)
	}
	if part.InlineData != nil {
		size += len(part.InlineData.Data)
	}
	size += len(part.ThoughtSignature)
	if part.PartMetadata != nil {
		size += jsonSize(part.PartMetadata)
	}
	if part.FileData != nil {
		uri := part.FileData.FileURI
		if strings.HasPrefix(uri, artifactURIScheme) && len(uri) > len(artifactURIScheme) {
			size += estimateArtifactImageTokens(part) * charsPerEstimatedToken
		} else if strict {
			return 0, codedError(ErrorCodeInvalidArgument,
				"usage: file_data input cannot be conservatively reserved; its size is unknown at reserve time", nil)
		}
	}
	return size, nil
}

func jsonSize(v any) int {
	if data, err := json.Marshal(v); err == nil {
		return len(data)
	}
	return 0
}

func requestedMaxOutput(req *llm.LLMRequest) int64 {
	if req != nil && req.Config != nil && req.Config.MaxOutputTokens > 0 {
		return int64(req.Config.MaxOutputTokens)
	}
	return defaultMaxOutputBound
}
