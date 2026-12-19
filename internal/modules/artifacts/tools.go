package artifacts

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	ArtifactReadToolName = "artifact_read"
	ArtifactGrepToolName = "artifact_grep"

	maxArtifactIDBytes    = 128
	defaultReadLimit      = 200
	minReadLimit          = 1
	maxReadLimit          = 500
	defaultReadMaxBytes   = 16384
	minReadMaxBytes       = 512
	maxReadMaxBytes       = 32768
	maxReadMarshaledBytes = 65535
	maxLineLengthBytes    = 8192
	lineTruncatedSuffix   = "... [line truncated]"
	mediaSniffBytes       = 4096
	maxPatternBytes       = 256
	defaultContextLines   = 2
	maxContextLines       = 5
	defaultMaxMatches     = 30
	maxAllowedMatches     = 100
	maxGrepOutputBytes    = 32768
	maxArtifactScanBytes  = 16 * 1024 * 1024
)

var jsonInspectKeys = []string{
	"stdout",
	"stderr",
	"content",
	"output",
	"diff",
	"patch",
	"body",
}

func ToolDefinitions() []tools.Definition {
	return []tools.Definition{
		{
			Name:             ArtifactReadToolName,
			Version:          tools.Version,
			Description:      "Read a bounded line range or tail from an offloaded tool-output artifact in the current session lineage.",
			Effectful:        false,
			StateChanging:    false,
			RequiresApproval: false,
			Schema:           []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/artifact_read/v1","type":"object","properties":{"artifact_id":{"type":"string","minLength":1,"maxLength":128},"offset_line":{"type":"integer","minimum":1},"limit_lines":{"type":"integer","minimum":1,"maximum":500},"tail_lines":{"type":"integer","minimum":1,"maximum":500},"max_bytes":{"type":"integer","minimum":512,"maximum":32768}},"required":["artifact_id"],"additionalProperties":false}`),
			Validator:        validateArtifactReadArgs,
		},
		{
			Name:             ArtifactGrepToolName,
			Version:          tools.Version,
			Description:      "Search an offloaded tool-output artifact in the current session lineage using a literal string or RE2 regular expression with bounded context lines.",
			Effectful:        false,
			StateChanging:    false,
			RequiresApproval: false,
			Schema:           []byte(`{"$schema":"https://json-schema.org/draft/2020-12/schema","$id":"aura://tools/artifact_grep/v1","type":"object","properties":{"artifact_id":{"type":"string","minLength":1,"maxLength":128},"pattern":{"type":"string","minLength":1,"maxLength":256},"regex":{"type":"boolean"},"case_sensitive":{"type":"boolean"},"context_lines":{"type":"integer","minimum":0,"maximum":5},"max_matches":{"type":"integer","minimum":1,"maximum":100}},"required":["artifact_id","pattern"],"additionalProperties":false}`),
			Validator:        validateArtifactGrepArgs,
		},
	}
}

func newToolRegistrations(m *Module) []toolbroker.ToolRegistration {
	defs := ToolDefinitions()
	regs := make([]toolbroker.ToolRegistration, 0, len(defs))
	for i := range defs {
		def := defs[i]
		var adapter toolbroker.Adapter
		switch def.Name {
		case ArtifactReadToolName:
			adapter = func(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
				return m.runRead(ctx, req)
			}
		case ArtifactGrepToolName:
			adapter = func(ctx context.Context, req *toolbroker.ToolRequest, _ approval.Constraints) (toolbroker.ToolResult, error) {
				return m.runGrep(ctx, req)
			}
		default:
			continue
		}
		regs = append(regs, toolbroker.ToolRegistration{
			Definition: def,
			Adapter:    adapter,
			Rule:       toolbroker.DefaultRule(&def),
		})
	}
	return regs
}

type artifactReadArgs struct {
	ArtifactID string `json:"artifact_id"`
	OffsetLine *int   `json:"offset_line,omitempty"`
	LimitLines *int   `json:"limit_lines,omitempty"`
	TailLines  *int   `json:"tail_lines,omitempty"`
	MaxBytes   *int   `json:"max_bytes,omitempty"`
}

type artifactGrepArgs struct {
	ArtifactID    string `json:"artifact_id"`
	Pattern       string `json:"pattern"`
	Regex         bool   `json:"regex,omitempty"`
	CaseSensitive bool   `json:"case_sensitive,omitempty"`
	ContextLines  *int   `json:"context_lines,omitempty"`
	MaxMatches    *int   `json:"max_matches,omitempty"`
}

type storedSpillMeta struct {
	ToolName         string `json:"tool_name"`
	Untrusted        *bool  `json:"untrusted"`
	WorkspaceTainted bool   `json:"workspace_tainted"`
}

type artifactReadResponse struct {
	ArtifactID     string `json:"artifact_id"`
	ToolName       string `json:"tool_name,omitempty"`
	MediaType      string `json:"media_type"`
	TotalBytes     int64  `json:"total_bytes"`
	TotalLines     int    `json:"total_lines"`
	StartLine      int    `json:"start_line"`
	EndLine        int    `json:"end_line"`
	HasMore        bool   `json:"has_more"`
	TruncatedBytes bool   `json:"truncated_bytes"`
	Content        string `json:"content"`
}

type artifactGrepMatch struct {
	Line   int      `json:"line"`
	Text   string   `json:"text"`
	Before []string `json:"before,omitempty"`
	After  []string `json:"after,omitempty"`
}

type artifactGrepResponse struct {
	ArtifactID        string              `json:"artifact_id"`
	Pattern           string              `json:"pattern"`
	MatchCount        int                 `json:"match_count"`
	TotalLinesScanned int                 `json:"total_lines_scanned"`
	Truncated         bool                `json:"truncated"`
	Matches           []artifactGrepMatch `json:"matches"`
}

func decodeStrictJSON(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing tokens")
	}
	return nil
}

func validateArtifactReadArgs(raw json.RawMessage) (json.RawMessage, error) {
	var args artifactReadArgs
	if err := decodeStrictJSON(raw, &args); err != nil {
		return nil, invalidArgument("invalid artifact_read arguments")
	}
	if args.ArtifactID == "" || len(args.ArtifactID) > maxArtifactIDBytes || strings.TrimSpace(args.ArtifactID) == "" {
		return nil, invalidArgument("artifact_id must be 1..128 bytes")
	}
	if args.OffsetLine != nil && *args.OffsetLine < 1 {
		return nil, invalidArgument("offset_line must be >= 1")
	}
	if args.LimitLines != nil && (*args.LimitLines < minReadLimit || *args.LimitLines > maxReadLimit) {
		return nil, invalidArgument("limit_lines must be between 1 and 500")
	}
	if args.TailLines != nil {
		if *args.TailLines < minReadLimit || *args.TailLines > maxReadLimit {
			return nil, invalidArgument("tail_lines must be between 1 and 500")
		}
		if args.OffsetLine != nil && *args.OffsetLine > 1 {
			return nil, invalidArgument("tail_lines is mutually exclusive with offset_line > 1")
		}
	}
	if args.MaxBytes != nil && (*args.MaxBytes < minReadMaxBytes || *args.MaxBytes > maxReadMaxBytes) {
		return nil, invalidArgument("max_bytes must be between 512 and 32768")
	}
	canonical, err := json.Marshal(args)
	if err != nil {
		return nil, invalidArgument("encode artifact_read arguments")
	}
	return canonical, nil
}

func validateArtifactGrepArgs(raw json.RawMessage) (json.RawMessage, error) {
	var args artifactGrepArgs
	if err := decodeStrictJSON(raw, &args); err != nil {
		return nil, invalidArgument("invalid artifact_grep arguments")
	}
	if args.ArtifactID == "" || len(args.ArtifactID) > maxArtifactIDBytes || strings.TrimSpace(args.ArtifactID) == "" {
		return nil, invalidArgument("artifact_id must be 1..128 bytes")
	}
	if args.Pattern == "" || len(args.Pattern) > maxPatternBytes {
		return nil, invalidArgument("pattern must be 1..256 bytes")
	}
	if args.ContextLines != nil && (*args.ContextLines < 0 || *args.ContextLines > maxContextLines) {
		return nil, invalidArgument("context_lines must be between 0 and 5")
	}
	if args.MaxMatches != nil && (*args.MaxMatches < 1 || *args.MaxMatches > maxAllowedMatches) {
		return nil, invalidArgument("max_matches must be between 1 and 100")
	}
	canonical, err := json.Marshal(args)
	if err != nil {
		return nil, invalidArgument("encode artifact_grep arguments")
	}
	return canonical, nil
}

func parseSpillMeta(raw json.RawMessage) (toolName string, untrusted, workspaceTainted bool) {
	untrusted = true
	if len(raw) == 0 {
		return "", true, false
	}
	var parsed storedSpillMeta
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", true, false
	}
	if parsed.Untrusted != nil {
		untrusted = *parsed.Untrusted
	}
	workspaceTainted = parsed.WorkspaceTainted
	if workspaceTainted {
		untrusted = true
	}
	return parsed.ToolName, untrusted, workspaceTainted
}

func unsupportedMediaTypeError() error {
	return toolbroker.NotPerformed(
		string(ErrorCodeUnsupportedMediaType),
		fault.Wrap(
			toolbroker.ResultInvalidArgument,
			"artifact media type is binary or non-UTF-8; use inspect_image or a document tool instead",
			fault.New(ErrorCodeUnsupportedMediaType, "unsupported media type"),
		),
	)
}

func normalizedMediaType(mediaType string) string {
	if strings.TrimSpace(mediaType) == "" {
		return ""
	}
	base, _, err := mime.ParseMediaType(mediaType)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(mediaType))
	}
	return strings.ToLower(base)
}

func isExplicitlyBinaryMediaType(mediaType string) bool {
	base := normalizedMediaType(mediaType)
	if base == "" {
		return false
	}
	if strings.HasPrefix(base, "image/") ||
		strings.HasPrefix(base, "audio/") ||
		strings.HasPrefix(base, "video/") ||
		strings.HasPrefix(base, "font/") {
		return true
	}
	switch base {
	case "application/pdf", "application/octet-stream", "application/zip",
		"application/gzip", "application/x-tar", "application/wasm":
		return true
	}
	return false
}

func isAllowedTextMediaType(mediaType string) bool {
	base := normalizedMediaType(mediaType)
	if base == "" || strings.HasPrefix(base, "text/") {
		return true
	}
	switch base {
	case "application/json", "application/xml", "application/yaml",
		"application/x-yaml", "application/x-ndjson", "application/ndjson":
		return true
	}
	return strings.HasSuffix(base, "+json") || strings.HasSuffix(base, "+xml")
}

func isJSONMediaType(mediaType string) bool {
	base := normalizedMediaType(mediaType)
	return base == "application/json" || strings.HasSuffix(base, "+json")
}

func isValidUTF8Prefix(sample []byte, eof bool) bool {
	if bytes.IndexByte(sample, 0) >= 0 {
		return false
	}
	if eof {
		return utf8.Valid(sample)
	}
	limit := len(sample)
	for limit > 0 && limit > len(sample)-utf8.UTFMax && !utf8.RuneStart(sample[limit-1]) {
		limit--
	}
	if limit > 0 && limit > len(sample)-utf8.UTFMax {
		r, size := utf8.DecodeRune(sample[limit-1:])
		if r == utf8.RuneError && size == 1 && len(sample)-(limit-1) < utf8.UTFMax {
			limit--
		}
	}
	return utf8.Valid(sample[:limit])
}

func openTextReader(r io.Reader, mediaType string) (*bufio.Reader, error) {
	if isExplicitlyBinaryMediaType(mediaType) || !isAllowedTextMediaType(mediaType) {
		return nil, unsupportedMediaTypeError()
	}
	br := bufio.NewReaderSize(r, 32*1024)
	peeked, err := br.Peek(mediaSniffBytes)
	eof := errors.Is(err, io.EOF)
	if err != nil && !eof {
		return nil, err
	}
	if !isValidUTF8Prefix(peeked, eof) {
		return nil, unsupportedMediaTypeError()
	}
	return br, nil
}

func extractJSONInspectText(raw []byte) (string, bool) {
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err == nil && len(fields) > 0 {
		var sections []string
		for _, key := range jsonInspectKeys {
			val, ok := fields[key]
			if !ok {
				continue
			}
			str, ok := val.(string)
			if !ok || str == "" {
				continue
			}
			sections = append(sections, key+":\n"+str)
		}
		if len(sections) > 0 {
			return strings.Join(sections, "\n"), true
		}
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, raw, "", "  "); err == nil && pretty.Len() > 0 {
		return pretty.String(), true
	}
	return "", false
}

func openInspectReader(r io.Reader, mediaType string) (br *bufio.Reader, rawTotalBytes int64, err error) {
	br, err = openTextReader(r, mediaType)
	if err != nil {
		return nil, 0, err
	}
	if !isJSONMediaType(mediaType) {
		return br, 0, nil
	}
	raw, err := io.ReadAll(io.LimitReader(br, maxArtifactScanBytes+1))
	if err != nil {
		return nil, 0, err
	}
	if len(raw) <= maxArtifactScanBytes {
		if extracted, ok := extractJSONInspectText(raw); ok {
			return bufio.NewReader(strings.NewReader(extracted)), int64(len(raw)), nil
		}
	}
	return bufio.NewReaderSize(io.MultiReader(bytes.NewReader(raw), br), 32*1024), 0, nil
}

func readBoundedLine(br *bufio.Reader) (line string, rawBytes int64, hasLine bool, err error) {
	var buf bytes.Buffer
	truncated := false
	for {
		chunk, rerr := br.ReadSlice('\n')
		rawBytes += int64(len(chunk))
		if len(chunk) > 0 {
			hasLine = true
			if !truncated {
				remaining := maxLineLengthBytes - buf.Len()
				if remaining > 0 {
					if len(chunk) <= remaining {
						buf.Write(chunk)
					} else {
						buf.Write(chunk[:remaining])
						truncated = true
					}
				} else {
					truncated = true
				}
			}
		}
		if errors.Is(rerr, bufio.ErrBufferFull) {
			continue
		}
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return "", rawBytes, hasLine, rerr
		}
		if !hasLine {
			return "", rawBytes, false, io.EOF
		}
		text := buf.String()
		text = strings.TrimSuffix(text, "\n")
		text = strings.TrimSuffix(text, "\r")
		if truncated {
			text = trimValidUTF8(text, maxLineLengthBytes) + lineTruncatedSuffix
		}
		return text, rawBytes, true, rerr
	}
}

func readFullLineUpTo(br *bufio.Reader, maxBytes int64) (line string, rawBytes int64, hasLine, limitHit bool, err error) {
	var buf bytes.Buffer
	for {
		chunk, rerr := br.ReadSlice('\n')
		if len(chunk) > 0 {
			hasLine = true
			if rawBytes+int64(len(chunk)) > maxBytes {
				avail := maxBytes - rawBytes
				if avail > 0 {
					buf.Write(chunk[:avail])
					rawBytes += avail
				}
				limitHit = true
				break
			}
			buf.Write(chunk)
			rawBytes += int64(len(chunk))
		}
		if errors.Is(rerr, bufio.ErrBufferFull) {
			continue
		}
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return "", rawBytes, hasLine, false, rerr
		}
		if !hasLine {
			return "", rawBytes, false, false, io.EOF
		}
		text := buf.String()
		text = strings.TrimSuffix(text, "\n")
		text = strings.TrimSuffix(text, "\r")
		return text, rawBytes, true, false, rerr
	}
	text := buf.String()
	text = strings.TrimSuffix(text, "\n")
	text = strings.TrimSuffix(text, "\r")
	return text, rawBytes, hasLine, limitHit, nil
}

func boundDisplayLine(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return trimValidUTF8(s, maxBytes) + lineTruncatedSuffix
}

func trimValidUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		for s != "" && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func (m *Module) runRead(ctx context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
	var args artifactReadArgs
	if err := decodeStrictJSON(req.Arguments, &args); err != nil {
		m.recordOutcome(ctx, ArtifactReadToolName, "invalid")
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "invalid artifact_read arguments")
	}
	if _, err := validateArtifactReadArgs(req.Arguments); err != nil {
		m.recordOutcome(ctx, ArtifactReadToolName, "invalid")
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s", err.Error())
	}

	rc, meta, err := m.artifacts.Open(ctx, args.ArtifactID)
	if err != nil {
		m.recordOutcome(ctx, ArtifactReadToolName, "denied")
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "artifact not found")
	}
	defer func() { _ = rc.Close() }()

	if err := authorizeArtifactAccess(ctx, m.access, req, meta.SessionID); err != nil {
		m.recordOutcome(ctx, ArtifactReadToolName, "denied")
		return toolbroker.ToolResult{}, err
	}

	br, rawTotalBytes, err := openInspectReader(rc, meta.MediaType)
	if err != nil {
		if fault.HasCode(err, ErrorCodeUnsupportedMediaType) {
			m.recordOutcome(ctx, ArtifactReadToolName, "unsupported")
			return toolbroker.ToolResult{}, err
		}
		m.recordOutcome(ctx, ArtifactReadToolName, "invalid")
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "read artifact failed")
	}

	offsetLine := 1
	if args.OffsetLine != nil {
		offsetLine = *args.OffsetLine
	}
	limitLines := defaultReadLimit
	if args.LimitLines != nil {
		limitLines = *args.LimitLines
	}
	maxBytes := defaultReadMaxBytes
	if args.MaxBytes != nil {
		maxBytes = *args.MaxBytes
	}

	type numberedLine struct {
		num  int
		text string
	}

	var totalBytes int64
	totalLines := 0
	var selected []numberedLine
	truncatedBytes := false
	hasMore := false

	if args.TailLines != nil {
		tailCount := *args.TailLines
		ring := make([]numberedLine, 0, tailCount)
		ringPos := 0
		for {
			if err := ctx.Err(); err != nil {
				return toolbroker.ToolResult{}, err
			}
			line, n, ok, rerr := readBoundedLine(br)
			totalBytes += n
			if ok {
				totalLines++
				entry := numberedLine{num: totalLines, text: line}
				if len(ring) < tailCount {
					ring = append(ring, entry)
				} else {
					ring[ringPos] = entry
					ringPos = (ringPos + 1) % tailCount
				}
			}
			if errors.Is(rerr, io.EOF) {
				break
			}
			if rerr != nil {
				m.recordOutcome(ctx, ArtifactReadToolName, "invalid")
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "read artifact failed")
			}
		}
		ordered := make([]numberedLine, 0, len(ring))
		if len(ring) == tailCount && ringPos > 0 {
			ordered = append(ordered, ring[ringPos:]...)
			ordered = append(ordered, ring[:ringPos]...)
		} else {
			ordered = append(ordered, ring...)
		}
		used := 0
		for i := len(ordered) - 1; i >= 0; i-- {
			add := len(ordered[i].text)
			if len(selected) > 0 {
				add++
			}
			if used+add > maxBytes {
				if len(selected) == 0 {
					selected = append(selected, numberedLine{
						num:  ordered[i].num,
						text: trimValidUTF8(ordered[i].text, maxBytes),
					})
				}
				truncatedBytes = true
				hasMore = true
				break
			}
			used += add
			selected = append(selected, ordered[i])
		}
		for i, j := 0, len(selected)-1; i < j; i, j = i+1, j-1 {
			selected[i], selected[j] = selected[j], selected[i]
		}
	} else {
		used := 0
		endTarget := math.MaxInt
		if offsetLine <= math.MaxInt-(limitLines-1) {
			endTarget = offsetLine + limitLines - 1
		}
		for {
			if err := ctx.Err(); err != nil {
				return toolbroker.ToolResult{}, err
			}
			line, n, ok, rerr := readBoundedLine(br)
			totalBytes += n
			if ok {
				totalLines++
				if totalLines >= offsetLine && totalLines <= endTarget && !truncatedBytes {
					add := len(line)
					if len(selected) > 0 {
						add++
					}
					if used+add <= maxBytes {
						selected = append(selected, numberedLine{num: totalLines, text: line})
						used += add
					} else {
						if len(selected) == 0 {
							selected = append(selected, numberedLine{
								num:  totalLines,
								text: trimValidUTF8(line, maxBytes),
							})
						}
						truncatedBytes = true
						hasMore = true
					}
				} else if totalLines > endTarget {
					hasMore = true
				}
			}
			if errors.Is(rerr, io.EOF) {
				break
			}
			if rerr != nil {
				m.recordOutcome(ctx, ArtifactReadToolName, "invalid")
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "read artifact failed")
			}
		}
	}

	if rawTotalBytes > 0 {
		totalBytes = rawTotalBytes
	}

	var contentBuilder strings.Builder
	startLine, endLine := 0, 0
	for i, entry := range selected {
		if i == 0 {
			startLine = entry.num
		} else {
			contentBuilder.WriteByte('\n')
		}
		endLine = entry.num
		contentBuilder.WriteString(entry.text)
	}

	toolName, untrusted, workspaceTainted := parseSpillMeta(meta.Metadata)
	resp := artifactReadResponse{
		ArtifactID:     args.ArtifactID,
		ToolName:       toolName,
		MediaType:      meta.MediaType,
		TotalBytes:     totalBytes,
		TotalLines:     totalLines,
		StartLine:      startLine,
		EndLine:        endLine,
		HasMore:        hasMore,
		TruncatedBytes: truncatedBytes,
		Content:        turn.NeutralizeUntrustedMarkers(contentBuilder.String()),
	}
	encoded, err := encodeBoundedReadResponse(&resp)
	if err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "encode artifact_read response")
	}
	m.recordOutcome(ctx, ArtifactReadToolName, "ok")
	return toolbroker.ToolResult{
		Output:           encoded,
		Untrusted:        untrusted,
		WorkspaceTainted: workspaceTainted,
	}, nil
}

func encodeBoundedReadResponse(resp *artifactReadResponse) (json.RawMessage, error) {
	encoded, err := json.Marshal(resp)
	if err != nil {
		return nil, err
	}
	if len(encoded) <= maxReadMarshaledBytes {
		return encoded, nil
	}
	full := resp.Content
	resp.TruncatedBytes = true
	resp.HasMore = true
	low, high := 0, len(full)
	var best json.RawMessage
	for low < high {
		mid := low + (high-low+1)/2
		resp.Content = trimValidUTF8(full, mid)
		cand, err := json.Marshal(resp)
		if err != nil {
			return nil, err
		}
		if len(cand) <= maxReadMarshaledBytes {
			low = mid
			best = cand
		} else {
			high = mid - 1
		}
	}
	if len(best) > 0 {
		return best, nil
	}
	resp.Content = ""
	return json.Marshal(resp)
}

func compileMatcher(pattern string, useRegex, caseSensitive bool) (func(string) bool, error) {
	if useRegex {
		expr := pattern
		if !caseSensitive {
			expr = "(?i)" + expr
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, err
		}
		return re.MatchString, nil
	}
	if caseSensitive {
		return func(line string) bool {
			return strings.Contains(line, pattern)
		}, nil
	}
	lowerPattern := strings.ToLower(pattern)
	return func(line string) bool {
		return strings.Contains(strings.ToLower(line), lowerPattern)
	}, nil
}

func (m *Module) runGrep(ctx context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
	var args artifactGrepArgs
	if err := decodeStrictJSON(req.Arguments, &args); err != nil {
		m.recordOutcome(ctx, ArtifactGrepToolName, "invalid")
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "invalid artifact_grep arguments")
	}
	if _, err := validateArtifactGrepArgs(req.Arguments); err != nil {
		m.recordOutcome(ctx, ArtifactGrepToolName, "invalid")
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s", err.Error())
	}

	matcher, err := compileMatcher(args.Pattern, args.Regex, args.CaseSensitive)
	if err != nil {
		m.recordOutcome(ctx, ArtifactGrepToolName, "invalid")
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "invalid regular expression: %v", err)
	}

	rc, meta, err := m.artifacts.Open(ctx, args.ArtifactID)
	if err != nil {
		m.recordOutcome(ctx, ArtifactGrepToolName, "denied")
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "artifact not found")
	}
	defer func() { _ = rc.Close() }()

	if err := authorizeArtifactAccess(ctx, m.access, req, meta.SessionID); err != nil {
		m.recordOutcome(ctx, ArtifactGrepToolName, "denied")
		return toolbroker.ToolResult{}, err
	}

	limited := io.LimitReader(rc, maxArtifactScanBytes+1)
	br, _, err := openInspectReader(limited, meta.MediaType)
	if err != nil {
		if fault.HasCode(err, ErrorCodeUnsupportedMediaType) {
			m.recordOutcome(ctx, ArtifactGrepToolName, "unsupported")
			return toolbroker.ToolResult{}, err
		}
		m.recordOutcome(ctx, ArtifactGrepToolName, "invalid")
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "read artifact failed")
	}

	contextLines := defaultContextLines
	if args.ContextLines != nil {
		contextLines = *args.ContextLines
	}
	maxMatches := defaultMaxMatches
	if args.MaxMatches != nil {
		maxMatches = *args.MaxMatches
	}

	beforeRing := make([]string, 0, contextLines)
	matches := make([]artifactGrepMatch, 0)
	pendingAfter := make([]int, 0)
	var scannedBytes int64
	linesScanned := 0
	truncated := false
	stoppedAdding := false

	for {
		if err := ctx.Err(); err != nil {
			return toolbroker.ToolResult{}, err
		}
		remaining := maxArtifactScanBytes - scannedBytes
		if remaining <= 0 {
			truncated = true
			break
		}
		fullLine, n, ok, limitHit, rerr := readFullLineUpTo(br, remaining)
		if limitHit {
			truncated = true
			if !ok {
				break
			}
		}
		if ok {
			scannedBytes += n
			linesScanned++
			displayLine := turn.NeutralizeUntrustedMarkers(boundDisplayLine(fullLine, maxLineLengthBytes))

			if len(pendingAfter) > 0 {
				nextPending := pendingAfter[:0]
				for _, idx := range pendingAfter {
					matches[idx].After = append(matches[idx].After, displayLine)
					if len(matches[idx].After) < contextLines {
						nextPending = append(nextPending, idx)
					}
				}
				pendingAfter = nextPending
			}

			if !stoppedAdding && matcher(fullLine) {
				if len(matches) >= maxMatches {
					truncated = true
					stoppedAdding = true
				} else {
					var before []string
					if len(beforeRing) > 0 {
						before = append([]string(nil), beforeRing...)
					}
					matches = append(matches, artifactGrepMatch{
						Line:   linesScanned,
						Text:   displayLine,
						Before: before,
					})
					if contextLines > 0 {
						pendingAfter = append(pendingAfter, len(matches)-1)
					}
				}
			}

			if contextLines > 0 {
				if len(beforeRing) < contextLines {
					beforeRing = append(beforeRing, displayLine)
				} else {
					copy(beforeRing, beforeRing[1:])
					beforeRing[len(beforeRing)-1] = displayLine
				}
			}
		}
		if limitHit {
			break
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			m.recordOutcome(ctx, ArtifactGrepToolName, "invalid")
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "read artifact failed")
		}
		if stoppedAdding && len(pendingAfter) == 0 {
			break
		}
	}

	resp := artifactGrepResponse{
		ArtifactID:        args.ArtifactID,
		Pattern:           args.Pattern,
		MatchCount:        len(matches),
		TotalLinesScanned: linesScanned,
		Truncated:         truncated,
		Matches:           matches,
	}
	encoded, err := encodeBoundedGrepResponse(&resp)
	if err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "encode artifact_grep response")
	}

	_, untrusted, workspaceTainted := parseSpillMeta(meta.Metadata)
	m.recordOutcome(ctx, ArtifactGrepToolName, "ok")
	return toolbroker.ToolResult{
		Output:           encoded,
		Untrusted:        untrusted,
		WorkspaceTainted: workspaceTainted,
	}, nil
}

func encodeBoundedGrepResponse(resp *artifactGrepResponse) (json.RawMessage, error) {
	if resp.Matches == nil {
		resp.Matches = []artifactGrepMatch{}
	}
	encoded, err := json.Marshal(resp)
	if err != nil {
		return nil, err
	}
	if len(encoded) <= maxGrepOutputBytes {
		return encoded, nil
	}
	resp.Truncated = true
	for len(resp.Matches) > 0 {
		resp.Matches = resp.Matches[:len(resp.Matches)-1]
		resp.MatchCount = len(resp.Matches)
		encoded, err = json.Marshal(resp)
		if err != nil {
			return nil, err
		}
		if len(encoded) <= maxGrepOutputBytes {
			return encoded, nil
		}
	}
	return encoded, nil
}
