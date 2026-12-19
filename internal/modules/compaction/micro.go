package compaction

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	MicroCompactTriggerStride   = "stride"
	MicroCompactTriggerPressure = "pressure"
)

type SpillRecord struct {
	ArtifactID string `json:"artifact_id,omitempty"`
	SHA256     string `json:"sha256"`
}

type MicroCompactState struct {
	MaskedThroughStep int                    `json:"masked_through_step"`
	SpilledArtifacts  map[string]SpillRecord `json:"spilled_artifacts,omitempty"`
}

func (s *MicroCompactState) Clone() *MicroCompactState {
	if s == nil {
		return &MicroCompactState{}
	}
	cp := &MicroCompactState{
		MaskedThroughStep: s.MaskedThroughStep,
	}
	if len(s.SpilledArtifacts) > 0 {
		cp.SpilledArtifacts = make(map[string]SpillRecord, len(s.SpilledArtifacts))
		maps.Copy(cp.SpilledArtifacts, s.SpilledArtifacts)
	}
	return cp
}

type ArtifactSpiller interface {
	SpillToolOutput(ctx context.Context, sessionID, toolName, callID string, payload []byte, untrusted bool) (artifactID string, sha256Hex string, err error)
}

type MicroCompactInput struct {
	SessionID           string
	TurnStartContentIdx int
	SystemText          string
	ToolText            string
	EffectiveBudget     int
	Contents            []*aurallm.Content
	State               *MicroCompactState
	Spiller             ArtifactSpiller
}

type MicroCompactResult struct {
	Contents     []*aurallm.Content
	State        *MicroCompactState
	Advanced     bool
	Trigger      string
	MaskedParts  int
	SavedBytes   int64
	NewWatermark int
}

type MicroCompactor struct {
	cfg     MicroCompactConfig
	counter TokenCounter
}

func NewMicroCompactor(cfg MicroCompactConfig, counter TokenCounter) (*MicroCompactor, error) {
	full := Default()
	full.MicroCompact = cfg
	if err := full.Validate(); err != nil {
		return nil, err
	}
	if counter == nil {
		counter = ConservativeEstimator{}
	}
	return &MicroCompactor{
		cfg:     cfg,
		counter: counter,
	}, nil
}

func (m *MicroCompactor) Config() MicroCompactConfig {
	if m == nil {
		return MicroCompactConfig{}
	}
	return m.cfg
}

func isMicroCompactExemptTool(name string) bool {
	switch name {
	case "plan_submit", "plan_step", "plan_status", "todo_write", "todo_update":
		return true
	}
	return false
}

func hasFunctionResponse(c *aurallm.Content) bool {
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

func (m *MicroCompactor) ShouldAdvance(in *MicroCompactInput) (advance bool, trigger string, err error) {
	if m == nil {
		return false, "", fault.New(ErrorCodeInvalidArgument, "micro compactor must not be nil")
	}
	if in == nil {
		return false, "", fault.New(ErrorCodeInvalidArgument, "micro compact input must not be nil")
	}
	if !m.cfg.Enabled || len(in.Contents) == 0 {
		return false, "", nil
	}
	startIdx := max(in.TurnStartContentIdx, 0)
	if startIdx >= len(in.Contents) {
		return false, "", nil
	}
	state := in.State.Clone()
	stepIndices := make([]int, 0)
	for i := startIdx; i < len(in.Contents); i++ {
		if hasFunctionResponse(in.Contents[i]) {
			stepIndices = append(stepIndices, i)
		}
	}
	eligibleThrough := max(len(stepIndices)-m.cfg.KeepRecentToolSteps, 0)
	if eligibleThrough <= state.MaskedThroughStep {
		return false, "", nil
	}
	unmaskedEligibleBytes, err := m.measureEligibleBytes(in.Contents, stepIndices, state.MaskedThroughStep, eligibleThrough)
	if err != nil {
		return false, "", err
	}
	if unmaskedEligibleBytes < m.cfg.MinMaskBytes {
		return false, "", nil
	}
	if in.EffectiveBudget > 0 {
		estimated, err := m.estimateRequestTokens(in, stepIndices, state)
		if err != nil {
			return false, "", err
		}
		if float64(estimated) > m.cfg.TriggerRatio*float64(in.EffectiveBudget) {
			return true, MicroCompactTriggerPressure, nil
		}
	}
	if eligibleThrough-state.MaskedThroughStep >= m.cfg.BatchStride {
		return true, MicroCompactTriggerStride, nil
	}
	return false, "", nil
}

func (m *MicroCompactor) Apply(ctx context.Context, in *MicroCompactInput) (*MicroCompactResult, error) {
	if m == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "micro compactor must not be nil")
	}
	if ctx == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if in == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "micro compact input must not be nil")
	}
	state := in.State.Clone()
	if !m.cfg.Enabled || len(in.Contents) == 0 {
		return &MicroCompactResult{
			Contents:     in.Contents,
			State:        state,
			NewWatermark: state.MaskedThroughStep,
		}, nil
	}

	startIdx := max(in.TurnStartContentIdx, 0)
	if startIdx >= len(in.Contents) {
		return &MicroCompactResult{
			Contents:     in.Contents,
			State:        state,
			NewWatermark: state.MaskedThroughStep,
		}, nil
	}

	stepIndices := make([]int, 0)
	for i := startIdx; i < len(in.Contents); i++ {
		if hasFunctionResponse(in.Contents[i]) {
			stepIndices = append(stepIndices, i)
		}
	}
	totalToolSteps := len(stepIndices)
	eligibleThrough := max(totalToolSteps-m.cfg.KeepRecentToolSteps, 0)

	prevWatermark := state.MaskedThroughStep
	newWatermark := prevWatermark
	trigger := ""
	advanced := false

	if eligibleThrough > prevWatermark {
		unmaskedEligibleBytes, err := m.measureEligibleBytes(in.Contents, stepIndices, prevWatermark, eligibleThrough)
		if err != nil {
			return nil, err
		}
		if unmaskedEligibleBytes >= m.cfg.MinMaskBytes {
			pressureHit := false
			if in.EffectiveBudget > 0 {
				estimated, err := m.estimateRequestTokens(in, stepIndices, state)
				if err != nil {
					return nil, err
				}
				if float64(estimated) > m.cfg.TriggerRatio*float64(in.EffectiveBudget) {
					pressureHit = true
				}
			}
			if pressureHit {
				newWatermark = eligibleThrough
				trigger = MicroCompactTriggerPressure
				advanced = true
			} else if eligibleThrough-prevWatermark >= m.cfg.BatchStride {
				newWatermark = eligibleThrough
				trigger = MicroCompactTriggerStride
				advanced = true
			}
		}
	}

	if newWatermark == 0 {
		return &MicroCompactResult{
			Contents:     in.Contents,
			State:        state,
			NewWatermark: 0,
		}, nil
	}

	outContents := make([]*aurallm.Content, len(in.Contents))
	copy(outContents, in.Contents)

	maskedParts := 0
	var savedBytes int64
	applyLimit := min(newWatermark, len(stepIndices))

	for stepIdx := range applyLimit {
		stepNum := stepIdx + 1
		contentIdx := stepIndices[stepIdx]
		orig := in.Contents[contentIdx]
		if orig == nil {
			continue
		}
		clonedContent, stepMasked, stepSaved, err := m.maskContent(ctx, orig, stepNum, prevWatermark, in.SessionID, state, in.Spiller)
		if err != nil {
			return nil, err
		}
		outContents[contentIdx] = clonedContent
		if stepNum > prevWatermark {
			maskedParts += stepMasked
			savedBytes += stepSaved
		}
	}

	state.MaskedThroughStep = newWatermark
	return &MicroCompactResult{
		Contents:     outContents,
		State:        state,
		Advanced:     advanced,
		Trigger:      trigger,
		MaskedParts:  maskedParts,
		SavedBytes:   savedBytes,
		NewWatermark: newWatermark,
	}, nil
}

func (m *MicroCompactor) measureEligibleBytes(contents []*aurallm.Content, stepIndices []int, fromExclusive, toInclusive int) (int, error) {
	total := 0
	for stepIdx := fromExclusive; stepIdx < toInclusive && stepIdx < len(stepIndices); stepIdx++ {
		c := contents[stepIndices[stepIdx]]
		if c == nil {
			continue
		}
		for _, p := range c.Parts {
			if p == nil || p.FunctionResponse == nil {
				continue
			}
			fr := p.FunctionResponse
			if isMicroCompactExemptTool(fr.Name) || isAlreadyMicroCompacted(fr.Response) {
				continue
			}
			raw, err := json.Marshal(fr.Response)
			if err != nil {
				return 0, fmt.Errorf("marshal tool response for micro-compact sizing: %w", err)
			}
			if len(raw) >= m.cfg.MinMaskBytes {
				total += len(raw)
			}
		}
	}
	return total, nil
}

func (m *MicroCompactor) estimateRequestTokens(in *MicroCompactInput, stepIndices []int, state *MicroCompactState) (int, error) {
	maskedSet := make(map[int]int, state.MaskedThroughStep)
	for stepIdx := range min(state.MaskedThroughStep, len(stepIndices)) {
		maskedSet[stepIndices[stepIdx]] = stepIdx + 1
	}

	texts := make([]string, 0, len(in.Contents)+2)
	if in.SystemText != "" {
		texts = append(texts, in.SystemText)
	}
	if in.ToolText != "" {
		texts = append(texts, in.ToolText)
	}
	for i, c := range in.Contents {
		if c == nil {
			continue
		}
		if stepNum, masked := maskedSet[i]; masked {
			for partIdx, p := range c.Parts {
				if p == nil {
					continue
				}
				if p.FunctionResponse != nil {
					text, err := m.previewMaskedPartText(p.FunctionResponse, stepNum, partIdx, state)
					if err != nil {
						return 0, err
					}
					texts = append(texts, text)
					continue
				}
				texts = append(texts, contentPartText(p))
			}
			continue
		}
		for _, p := range c.Parts {
			if p == nil {
				continue
			}
			texts = append(texts, contentPartText(p))
		}
	}
	return sumCounts(m.counter, texts)
}

func (m *MicroCompactor) previewMaskedPartText(fr *aurallm.FunctionResponse, stepNum, partIdx int, state *MicroCompactState) (string, error) {
	if isMicroCompactExemptTool(fr.Name) || isAlreadyMicroCompacted(fr.Response) {
		raw, err := json.Marshal(fr.Response)
		if err != nil {
			return "", err
		}
		return string(raw), nil
	}
	raw, err := json.Marshal(fr.Response)
	if err != nil {
		return "", err
	}
	if len(raw) < m.cfg.MinMaskBytes {
		return string(raw), nil
	}
	key := spillKey(fr, stepNum, partIdx)
	rec := state.SpilledArtifacts[key]
	stub := m.buildStub(fr.Name, rec.ArtifactID, rec.SHA256, raw)
	encoded, err := json.Marshal(stub)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func contentPartText(p *aurallm.Part) string {
	if p == nil {
		return ""
	}
	if p.Text != "" {
		return p.Text
	}
	if p.FunctionCall != nil {
		raw, err := json.Marshal(p.FunctionCall)
		if err == nil {
			return string(raw)
		}
	}
	if p.FunctionResponse != nil {
		raw, err := json.Marshal(p.FunctionResponse.Response)
		if err == nil {
			return string(raw)
		}
	}
	return ""
}

func (m *MicroCompactor) maskContent(
	ctx context.Context,
	orig *aurallm.Content,
	stepNum, prevWatermark int,
	sessionID string,
	state *MicroCompactState,
	spiller ArtifactSpiller,
) (masked *aurallm.Content, maskedCount int, savedBytes int64, err error) {
	modified := false
	partsCopy := make([]*aurallm.Part, len(orig.Parts))
	copy(partsCopy, orig.Parts)

	for partIdx, p := range orig.Parts {
		if p == nil || p.FunctionResponse == nil {
			continue
		}
		fr := p.FunctionResponse
		if isMicroCompactExemptTool(fr.Name) || isAlreadyMicroCompacted(fr.Response) {
			continue
		}
		raw, err := json.Marshal(fr.Response)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("marshal tool response for micro-compaction: %w", err)
		}
		if len(raw) < m.cfg.MinMaskBytes {
			continue
		}

		key := spillKey(fr, stepNum, partIdx)
		rec, ok := state.SpilledArtifacts[key]
		if !ok {
			rec, err = resolveOrSpillRecord(ctx, sessionID, fr, key, raw, spiller)
			if err != nil {
				return nil, 0, 0, err
			}
			if state.SpilledArtifacts == nil {
				state.SpilledArtifacts = make(map[string]SpillRecord)
			}
			state.SpilledArtifacts[key] = rec
		}

		stub := m.buildStub(fr.Name, rec.ArtifactID, rec.SHA256, raw)
		stubBytes, err := json.Marshal(stub)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("marshal micro-compact stub: %w", err)
		}

		partCopy := *p
		frCopy := *fr
		frCopy.Response = stub
		partCopy.FunctionResponse = &frCopy
		partsCopy[partIdx] = &partCopy
		modified = true
		if stepNum > prevWatermark {
			maskedCount++
			if delta := int64(len(raw)) - int64(len(stubBytes)); delta > 0 {
				savedBytes += delta
			}
		}
	}

	if !modified {
		return orig, 0, 0, nil
	}
	contentCopy := *orig
	contentCopy.Parts = partsCopy
	return &contentCopy, maskedCount, savedBytes, nil
}

func resolveOrSpillRecord(
	ctx context.Context,
	sessionID string,
	fr *aurallm.FunctionResponse,
	key string,
	raw []byte,
	spiller ArtifactSpiller,
) (SpillRecord, error) {
	sum := sha256.Sum256(raw)
	sha16 := hex.EncodeToString(sum[:])[:16]

	if existingID, ok := fr.Response["artifact_id"].(string); ok && strings.TrimSpace(existingID) != "" {
		if existingDigest, ok := fr.Response["digest"].(string); ok && len(existingDigest) >= 16 {
			sha16 = existingDigest[:16]
		}
		return SpillRecord{ArtifactID: existingID, SHA256: sha16}, nil
	}

	if spiller != nil && strings.TrimSpace(sessionID) != "" {
		artID, digestHex, err := spiller.SpillToolOutput(ctx, sessionID, fr.Name, key, raw, true)
		if err != nil {
			if ctx.Err() != nil {
				return SpillRecord{}, ctx.Err()
			}
			return SpillRecord{SHA256: sha16}, nil
		}
		if len(digestHex) >= 16 {
			sha16 = digestHex[:16]
		}
		return SpillRecord{ArtifactID: artID, SHA256: sha16}, nil
	}

	return SpillRecord{SHA256: sha16}, nil
}

func (m *MicroCompactor) buildStub(toolName, artifactID, sha16 string, raw []byte) map[string]any {
	if sha16 == "" {
		sum := sha256.Sum256(raw)
		sha16 = hex.EncodeToString(sum[:])[:16]
	}
	preview := utf8HeadPreview(string(raw), m.cfg.HeadPreviewBytes)
	stub := map[string]any{
		"micro_compacted": true,
		"tool_name":       toolName,
		"sha256":          sha16,
		"original_bytes":  len(raw),
		"head_preview":    turn.NeutralizeUntrustedMarkers(preview),
		"hint":            "Output masked to preserve context budget. Call artifact_read or artifact_grep with artifact_id if needed.",
	}
	if artifactID != "" {
		stub["artifact_id"] = artifactID
	}
	return stub
}

func utf8HeadPreview(s string, maxBytes int) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func spillKey(fr *aurallm.FunctionResponse, stepNum, partIdx int) string {
	if fr != nil && strings.TrimSpace(fr.ID) != "" {
		return fr.ID
	}
	return fmt.Sprintf("step:%d:part:%d", stepNum, partIdx)
}

func isAlreadyMicroCompacted(resp map[string]any) bool {
	if resp == nil {
		return false
	}
	v, ok := resp["micro_compacted"].(bool)
	return ok && v
}
