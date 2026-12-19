package toolbroker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	DefaultSpillPreviewHeadBytes = 2048
	DefaultSpillPreviewTailBytes = 2048
	MinSpillPreviewBytes         = 256
	MaxSpillPreviewBytes         = 16384
	spillNewlineSnapWindow       = 128
)

var spillPreviewJSONKeys = []string{
	"stdout",
	"stderr",
	"content",
	"output",
	"diff",
	"patch",
	"body",
}

type SpillPreviewConfig struct {
	HeadBytes int `json:"head_bytes,omitempty"`
	TailBytes int `json:"tail_bytes,omitempty"`
}

func DefaultSpillPreviewConfig() SpillPreviewConfig {
	return SpillPreviewConfig{
		HeadBytes: DefaultSpillPreviewHeadBytes,
		TailBytes: DefaultSpillPreviewTailBytes,
	}
}

func (c *SpillPreviewConfig) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if c.HeadBytes != 0 && (c.HeadBytes < MinSpillPreviewBytes || c.HeadBytes > MaxSpillPreviewBytes) {
		problems = append(problems, configkit.Invalid("head_bytes", "must be between 256 and 16384"))
	}
	if c.TailBytes != 0 && (c.TailBytes < MinSpillPreviewBytes || c.TailBytes > MaxSpillPreviewBytes) {
		problems = append(problems, configkit.Invalid("tail_bytes", "must be between 256 and 16384"))
	}
	return errors.Join(problems...)
}

func (c *SpillPreviewConfig) resolved() (headBytes, tailBytes int) {
	headBytes = DefaultSpillPreviewHeadBytes
	tailBytes = DefaultSpillPreviewTailBytes
	if c == nil {
		return headBytes, tailBytes
	}
	if c.HeadBytes > 0 {
		headBytes = c.HeadBytes
	}
	if c.TailBytes > 0 {
		tailBytes = c.TailBytes
	}
	return headBytes, tailBytes
}

type spillMetadata struct {
	Kind             string `json:"kind"`
	ToolName         string `json:"tool_name"`
	RequestID        string `json:"request_id"`
	TurnID           string `json:"turn_id"`
	Untrusted        bool   `json:"untrusted"`
	WorkspaceTainted bool   `json:"workspace_tainted"`
	SizeBytes        int64  `json:"size_bytes"`
	LineCount        int    `json:"line_count"`
	SHA256           string `json:"sha256"`
}

type boundedOutput struct {
	ArtifactID   string `json:"artifact_id,omitempty"`
	Digest       string `json:"digest"`
	SizeBytes    int64  `json:"size_bytes"`
	LineCount    int    `json:"line_count"`
	Offloaded    bool   `json:"offloaded"`
	Truncated    bool   `json:"truncated"`
	HeadPreview  string `json:"head_preview,omitempty"`
	TailPreview  string `json:"tail_preview,omitempty"`
	OmittedBytes int64  `json:"omitted_bytes,omitempty"`
	OmittedLines int    `json:"omitted_lines,omitempty"`
	InspectHint  string `json:"inspect_hint,omitempty"`
	Body         string `json:"body,omitempty"`
}

func isArtifactInspectTool(toolName string) bool {
	return toolName == "artifact_read" || toolName == "artifact_grep"
}

func (b *Broker) boundOutput(ctx context.Context, canonical *ToolRequest, result *ToolResult, maxOutputBytes int64) (json.RawMessage, error) {
	output := result.Output
	digest := sha256.Sum256(output)
	digestHex := hex.EncodeToString(digest[:])
	previewText := extractPreviewText(output)
	if !utf8.ValidString(previewText) {
		previewText = strings.ToValidUTF8(previewText, "\uFFFD")
	}
	lineCount := countLines(previewText)

	envelope := boundedOutput{
		Digest:    digestHex,
		SizeBytes: int64(len(output)),
		LineCount: lineCount,
		Truncated: true,
	}

	if b.artifacts != nil && canonical.SessionID != "" {
		artifactID, err := randomArtifactID()
		if err != nil {
			return nil, errorf(ResultExecutionFailed, "generate artifact id: %v", err)
		}
		metaBytes, err := json.Marshal(spillMetadata{
			Kind:             "tool_output",
			ToolName:         canonical.ToolName,
			RequestID:        canonical.RequestID,
			TurnID:           canonical.TurnID,
			Untrusted:        result.Untrusted,
			WorkspaceTainted: result.WorkspaceTainted,
			SizeBytes:        int64(len(output)),
			LineCount:        lineCount,
			SHA256:           digestHex,
		})
		if err != nil {
			return nil, errorf(ResultExecutionFailed, "encode artifact metadata: %v", err)
		}
		ref, err := b.artifacts.Put(ctx, strings.NewReader(string(output)), &storage.ArtifactMetadata{
			ID:        artifactID,
			SessionID: canonical.SessionID,
			Filename:  canonical.ToolName + "-" + canonical.RequestID + ".json",
			MediaType: "application/json",
			Metadata:  metaBytes,
		})
		if err == nil {
			envelope.ArtifactID = ref.ID
			envelope.Digest = ref.BlobDigest
			envelope.Offloaded = true
			envelope.InspectHint = "Full output stored in artifact " + ref.ID + ". Use artifact_read or artifact_grep to inspect omitted sections."
		} else if ctx.Err() != nil && !errors.Is(context.Cause(ctx), errFinalizationTimeout) {
			return nil, ctx.Err()
		}
	}

	if b.observeOutputOffloaded != nil {
		b.observeOutputOffloaded(ctx, canonical.ToolName, envelope.Offloaded)
	}

	headBudget, tailBudget := b.spillPreview.resolved()
	encoded, err := fitBoundedEnvelope(&envelope, previewText, headBudget, tailBudget, maxOutputBytes)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

func extractPreviewText(output json.RawMessage) string {
	var fields map[string]any
	if err := json.Unmarshal(output, &fields); err == nil && len(fields) > 0 {
		var sections []string
		for _, key := range spillPreviewJSONKeys {
			raw, ok := fields[key]
			if !ok {
				continue
			}
			val, ok := raw.(string)
			if !ok || val == "" {
				continue
			}
			sections = append(sections, key+":\n"+val)
		}
		if len(sections) > 0 {
			return strings.Join(sections, "\n")
		}
	}
	return string(output)
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n") + 1
	if strings.HasSuffix(s, "\n") {
		n--
	}
	return n
}

func utf8TruncateEnd(s string, maxBytes int) int {
	if maxBytes <= 0 {
		return 0
	}
	if maxBytes >= len(s) {
		return len(s)
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return end
}

func utf8TruncateStart(s string, start int) int {
	if start <= 0 {
		return 0
	}
	if start >= len(s) {
		return len(s)
	}
	idx := start
	for idx < len(s) && !utf8.RuneStart(s[idx]) {
		idx++
	}
	return idx
}

func sliceHeadTail(text string, maxHead, maxTail int) (head, tail string, omittedBytes int64, omittedLines int) {
	if maxHead <= 0 && maxTail <= 0 {
		return "", "", int64(len(text)), countLines(text)
	}
	if len(text) <= maxHead {
		return text, "", 0, 0
	}
	if len(text) <= maxHead+maxTail {
		cut := utf8TruncateEnd(text, maxHead)
		return text[:cut], text[cut:], 0, 0
	}

	headEnd := utf8TruncateEnd(text, maxHead)
	if headEnd > 0 {
		if idx := strings.LastIndexByte(text[:headEnd], '\n'); idx >= 0 && headEnd-(idx+1) <= spillNewlineSnapWindow {
			headEnd = idx + 1
		}
	}

	tailStart := utf8TruncateStart(text, len(text)-maxTail)
	if tailStart < headEnd {
		tailStart = headEnd
	}
	if tailStart < len(text) {
		if idx := strings.IndexByte(text[tailStart:], '\n'); idx >= 0 && idx+1 <= spillNewlineSnapWindow && tailStart+idx+1 < len(text) {
			tailStart += idx + 1
		}
	}

	head = text[:headEnd]
	tail = text[tailStart:]
	middle := text[headEnd:tailStart]
	return head, tail, int64(len(middle)), countLines(middle)
}

func buildPreviewEnvelope(base *boundedOutput, previewText string, headBudget, tailBudget int) (json.RawMessage, error) {
	candidate := *base
	head, tail, omittedBytes, omittedLines := sliceHeadTail(previewText, headBudget, tailBudget)
	candidate.HeadPreview = turn.NeutralizeUntrustedMarkers(head)
	candidate.TailPreview = turn.NeutralizeUntrustedMarkers(tail)
	candidate.OmittedBytes = omittedBytes
	candidate.OmittedLines = omittedLines
	encoded, err := json.Marshal(candidate)
	if err != nil {
		return nil, errorf(ResultExecutionFailed, "encode bounded result: %v", err)
	}
	return encoded, nil
}

func fitBoundedEnvelope(base *boundedOutput, previewText string, headBudget, tailBudget int, maxOutputBytes int64) (json.RawMessage, error) {
	working := *base
	encoded, err := buildPreviewEnvelope(&working, previewText, headBudget, tailBudget)
	if err != nil {
		return nil, err
	}
	if int64(len(encoded)) <= maxOutputBytes {
		return encoded, nil
	}

	emptyEncoded, err := buildPreviewEnvelope(&working, previewText, 0, 0)
	if err != nil {
		return nil, err
	}
	if int64(len(emptyEncoded)) > maxOutputBytes {
		working.InspectHint = ""
		emptyEncoded, err = buildPreviewEnvelope(&working, previewText, 0, 0)
		if err != nil {
			return nil, err
		}
		if int64(len(emptyEncoded)) > maxOutputBytes {
			return nil, errorf(ResultExecutionFailed, "bounded result envelope exceeds output limit")
		}
	}

	totalMax := min(headBudget+tailBudget, len(previewText))
	if totalMax <= 0 {
		return emptyEncoded, nil
	}

	best := emptyEncoded
	low, high := 0, totalMax
	for low < high {
		mid := low + (high-low+1)/2
		h := mid * headBudget / (headBudget + tailBudget)
		t := mid - h
		candEncoded, err := buildPreviewEnvelope(&working, previewText, h, t)
		if err != nil {
			return nil, err
		}
		if int64(len(candEncoded)) <= maxOutputBytes {
			low = mid
			best = candEncoded
		} else {
			high = mid - 1
		}
	}
	return best, nil
}
