package harness

import (
	"context"
	"encoding/json"
	"maps"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/turn"
)

type MicroCompactSpillRecord struct {
	ArtifactID string `json:"artifact_id,omitempty"`
	SHA256     string `json:"sha256"`
}

type MicroCompactState struct {
	MaskedThroughStep int                                `json:"masked_through_step"`
	SpilledArtifacts  map[string]MicroCompactSpillRecord `json:"spilled_artifacts,omitempty"`
}

func (s *MicroCompactState) Clone() *MicroCompactState {
	if s == nil {
		return &MicroCompactState{}
	}
	cp := &MicroCompactState{
		MaskedThroughStep: s.MaskedThroughStep,
	}
	if len(s.SpilledArtifacts) > 0 {
		cp.SpilledArtifacts = make(map[string]MicroCompactSpillRecord, len(s.SpilledArtifacts))
		maps.Copy(cp.SpilledArtifacts, s.SpilledArtifacts)
	}
	return cp
}

type MicroCompactRequest struct {
	SessionID           string
	TurnStartContentIdx int
	SystemText          string
	ToolText            string
	EffectiveBudget     int
	Contents            []*llm.Content
	State               *MicroCompactState
}

type MicroCompactResult struct {
	Contents     []*llm.Content
	State        *MicroCompactState
	Advanced     bool
	Trigger      string
	MaskedParts  int
	SavedBytes   int64
	NewWatermark int
}

type MicroCompactor interface {
	ShouldAdvance(req *MicroCompactRequest) (advance bool, trigger string, err error)
	MicroCompact(ctx context.Context, req *MicroCompactRequest) (*MicroCompactResult, error)
}

type MicroCompactObserver interface {
	RecordMicroCompact(ctx context.Context, trigger string, maskedParts int, savedBytes int64)
}

func WithMicroCompactor(compactor MicroCompactor) ExecutorOption {
	return func(e *Executor) error {
		if compactor == nil {
			return invalidArgument("micro compactor must not be nil")
		}
		e.microCompactor = compactor
		return nil
	}
}

func WithMicroCompactObserver(observer MicroCompactObserver) ExecutorOption {
	return func(e *Executor) error {
		e.microCompactObserver = observer
		return nil
	}
}

func requestSystemText(cfg *llm.GenerateContentConfig) string {
	if cfg == nil || cfg.SystemInstruction == nil {
		return ""
	}
	var sb strings.Builder
	for _, p := range cfg.SystemInstruction.Parts {
		if p != nil && p.Text != "" {
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

func requestToolText(cfg *llm.GenerateContentConfig) string {
	if cfg == nil || len(cfg.Tools) == 0 {
		return ""
	}
	raw, err := json.Marshal(cfg.Tools)
	if err != nil {
		return ""
	}
	return string(raw)
}

func findTurnAnchorIndex(contents []*llm.Content, anchorPart *llm.Part, anchorContent *llm.Content) int {
	for i, c := range contents {
		if c == nil {
			continue
		}
		if anchorPart != nil {
			for _, p := range c.Parts {
				if p == anchorPart {
					return i
				}
			}
		} else if anchorContent != nil && c == anchorContent {
			return i
		}
	}
	return -1
}

func withMicroCompaction(
	mc MicroCompactor,
	observer MicroCompactObserver,
	effectiveBudget int,
	sessionID string,
) BeforeModelCallback {
	if mc == nil {
		return nil
	}
	state := &MicroCompactState{}
	modelStep := 0
	var anchorPart *llm.Part
	var anchorContent *llm.Content
	anchored := false
	return func(ctx context.Context, meta *CallMeta, req *llm.LLMRequest) (*llm.LLMResponse, error) {
		if req == nil || len(req.Contents) == 0 {
			return nil, nil
		}
		modelStep++
		if !anchored {
			idx := latestUserTurnIndex(req.Contents)
			if idx < len(req.Contents) && req.Contents[idx] != nil {
				anchorContent = req.Contents[idx]
				for _, p := range anchorContent.Parts {
					if p != nil {
						anchorPart = p
						break
					}
				}
				anchored = true
			}
		}
		startIdx := 0
		if anchored {
			if idx := findTurnAnchorIndex(req.Contents, anchorPart, anchorContent); idx >= 0 {
				startIdx = idx
			}
		} else {
			startIdx = latestUserTurnIndex(req.Contents)
			if startIdx >= len(req.Contents) {
				startIdx = 0
			}
		}
		sid := sessionID
		if sid == "" && meta != nil {
			sid = meta.SessionID
		}
		mcReq := &MicroCompactRequest{
			SessionID:           sid,
			TurnStartContentIdx: startIdx,
			SystemText:          requestSystemText(req.Config),
			ToolText:            requestToolText(req.Config),
			EffectiveBudget:     effectiveBudget,
			Contents:            req.Contents,
			State:               state.Clone(),
		}
		shouldAdvance, _, err := mc.ShouldAdvance(mcReq)
		if err != nil {
			return nil, err
		}
		if scope, ok := durable.TurnScopeFrom(ctx); ok && scope.Invocation() != nil && shouldAdvance {
			key := scope.Prefix() + "micro-compact-" + strconv.Itoa(modelStep)
			var freshRes *MicroCompactResult
			raw, err := scope.Invocation().RunAction(ctx, key, func(actionCtx context.Context) ([]byte, error) {
				res, merr := mc.MicroCompact(actionCtx, mcReq)
				if merr != nil {
					return nil, merr
				}
				freshRes = res
				return json.Marshal(res.State)
			})
			if err != nil {
				return nil, err
			}
			var restored MicroCompactState
			if err := json.Unmarshal(raw, &restored); err != nil {
				return nil, codedError(turn.ErrorCodeRuntimeInternal, "decode journaled micro-compact state", err)
			}
			state = restored.Clone()
			if freshRes != nil {
				req.Contents = freshRes.Contents
				if freshRes.Advanced && observer != nil {
					observer.RecordMicroCompact(ctx, freshRes.Trigger, freshRes.MaskedParts, freshRes.SavedBytes)
				}
				return nil, nil
			}
			mcReq.State = state.Clone()
			res, err := mc.MicroCompact(ctx, mcReq)
			if err != nil {
				return nil, err
			}
			req.Contents = res.Contents
			return nil, nil
		}
		res, err := mc.MicroCompact(ctx, mcReq)
		if err != nil {
			return nil, err
		}
		state = res.State.Clone()
		req.Contents = res.Contents
		if res.Advanced && observer != nil {
			observer.RecordMicroCompact(ctx, res.Trigger, res.MaskedParts, res.SavedBytes)
		}
		return nil, nil
	}
}
