package staff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	maxCheckOutputRunes      = 4096
	maxCheckDiffBytesPerWT   = 64 * 1024
	maxCheckDiffBytesTotal   = 160 * 1024
	maxCheckSummaryRunes     = 600
	maxCheckFindingLocRunes  = 160
	maxCheckFindingIssueRune = 400
	maxCheckFindings         = 20
	maxCheckVerdictBytes     = 32 * 1024
)

type CheckFailureReason string

const (
	CheckFailureNone            CheckFailureReason = ""
	CheckFailureInvalidFormat   CheckFailureReason = "invalid_format"
	CheckFailureOversized       CheckFailureReason = "oversized"
	CheckFailureTrailingData    CheckFailureReason = "trailing_data"
	CheckFailureAmbiguousOutput CheckFailureReason = "ambiguous_output"
	CheckFailureInvalidSchema   CheckFailureReason = "invalid_schema"
	CheckFailureWorkerFailed    CheckFailureReason = "worker_failed"
	CheckFailureWorkerTimeout   CheckFailureReason = "worker_timeout"
	CheckFailureWorkerCancelled CheckFailureReason = "worker_cancelled"
	CheckFailureDiffTruncated   CheckFailureReason = "diff_truncated"
	CheckFailureLocalOnlyRoute  CheckFailureReason = "local_only_unavailable"
	CheckFailureExhausted       CheckFailureReason = "max_checks_exhausted"
)

type CheckFinding struct {
	Severity   string `json:"severity"`
	Location   string `json:"location,omitempty"`
	Issue      string `json:"issue"`
	Suggestion string `json:"suggestion,omitempty"`
}

type CheckVerdict struct {
	Status      string         `json:"status"`
	Summary     string         `json:"summary"`
	Findings    []CheckFinding `json:"findings,omitempty"`
	Round       int            `json:"round"`
	CheckerID   string         `json:"checker_id,omitempty"`
	CompletedAt string         `json:"completed_at,omitempty"`
	ReasonCode  string         `json:"reason_code,omitempty"`
}

func FilterReadOnlyDefinitions(defs []tools.Definition, allowedNames, activeCapabilities []string) []string {
	if len(allowedNames) == 0 {
		return nil
	}
	allowed := make(map[string]bool, len(allowedNames))
	for _, n := range allowedNames {
		allowed[n] = true
	}
	active := make(map[string]bool, len(activeCapabilities))
	for _, capName := range activeCapabilities {
		if trimmed := strings.TrimSpace(capName); trimmed != "" {
			active[trimmed] = true
		}
	}
	out := make([]string, 0, len(defs))
	for i := range defs {
		d := &defs[i]
		if !allowed[d.Name] {
			continue
		}
		isReadOnlyCodeMode := d.Name == "code_mode_run"
		if d.Effectful || d.StateChanging || d.IsExternalSink() ||
			d.ReachesNetwork || d.RequiresApproval ||
			d.DurableWait || d.NoStandingGrant || d.FreshApproval || d.PreviewUntilApply ||
			(!isReadOnlyCodeMode && (d.Orchestration || d.OptIn || d.OwnerOptIn)) ||
			d.Operation != "" || d.Risk != "" || strings.HasPrefix(d.Name, "cc_") ||
			tools.IsOperationEntry(d.Name) || tools.IsMCPEntry(d.Name) || tools.IsPluginEntry(d.Name) {
			continue
		}
		if !hasAllCapabilities(d.RequiredCapabilities, active) {
			continue
		}
		out = append(out, d.Name)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func hasAllCapabilities(required []string, active map[string]bool) bool {
	for _, capName := range required {
		if !active[strings.TrimSpace(capName)] {
			return false
		}
	}
	return true
}

func IsActingToolDefinition(def *tools.Definition) bool {
	return tools.IsActingTool(def)
}

func ComputeWorktreeCheckDigest(ctx context.Context, generation int, repoRoot, worktreePath, branchName string) (string, error) {
	headCommit, dirtyDigest, err := workspace.WorktreeDigestState(ctx, repoRoot, worktreePath, branchName)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%d\x00%s\x00%s", max(generation, 1), headCommit, dirtyDigest)
	return hex.EncodeToString(h.Sum(nil)), nil
}

type rawCheckVerdictJSON struct {
	Verdict  string         `json:"verdict"`
	Summary  string         `json:"summary"`
	Findings []CheckFinding `json:"findings"`
}

func ParseCheckVerdict(rawOutput string, round int, checkerID string, completedAt time.Time) (CheckVerdict, CheckFailureReason) {
	if len(rawOutput) > maxCheckVerdictBytes {
		return unavailableVerdict(round, checkerID, completedAt, CheckFailureOversized, "checker output exceeded maximum verdict size"), CheckFailureOversized
	}
	normalized := strings.ReplaceAll(rawOutput, "\r\n", "\n")
	trimmed := strings.TrimSpace(normalized)
	if trimmed == "" {
		return unavailableVerdict(round, checkerID, completedAt, CheckFailureInvalidFormat, "checker did not produce a valid structured verdict"), CheckFailureInvalidFormat
	}
	candidate, failureMsg, extractReason := extractCheckVerdictCandidate(trimmed)
	if extractReason != CheckFailureNone {
		return unavailableVerdict(round, checkerID, completedAt, extractReason, failureMsg), extractReason
	}
	return parseStrictCheckVerdict(candidate, round, checkerID, completedAt)
}

func unavailableVerdict(round int, checkerID string, completedAt time.Time, reason CheckFailureReason, summary string) CheckVerdict {
	ts := ""
	if !completedAt.IsZero() {
		ts = completedAt.UTC().Format(time.RFC3339Nano)
	}
	return CheckVerdict{
		Status:      CheckStateUnavailable,
		Summary:     summary,
		Round:       round,
		CheckerID:   checkerID,
		CompletedAt: ts,
		ReasonCode:  string(reason),
	}
}

func extractCheckVerdictCandidate(trimmed string) (candidate, failureMsg string, reason CheckFailureReason) {
	if strings.HasPrefix(trimmed, "{") {
		dec := json.NewDecoder(strings.NewReader(trimmed))
		var generic map[string]any
		if err := dec.Decode(&generic); err == nil && generic != nil {
			if err := dec.Decode(&struct{}{}); errors.Is(err, io.EOF) {
				return trimmed, "", CheckFailureNone
			}
			rem := trimmed[dec.InputOffset():]
			if preambleHasCheckVerdictJSON(rem) {
				return "", "checker output contained multiple ambiguous verdict blocks", CheckFailureAmbiguousOutput
			}
			return "", "checker output contained trailing data after verdict JSON", CheckFailureTrailingData
		}
		if !strings.Contains(trimmed, "\n") {
			return "", "checker did not produce a valid structured verdict", CheckFailureInvalidFormat
		}
	}

	lines := strings.Split(trimmed, "\n")
	if strings.HasPrefix(trimmed, "```") && isCheckJSONFenceOpen(lines[0]) {
		closeIdx := findCheckClosingFenceLine(lines, 1)
		if closeIdx < 0 {
			return "", "checker did not produce a valid structured verdict", CheckFailureInvalidFormat
		}
		if closeIdx == len(lines)-1 {
			body := strings.TrimSpace(strings.Join(lines[1:closeIdx], "\n"))
			if !strings.HasPrefix(body, "{") {
				return "", "checker did not produce a valid structured verdict", CheckFailureInvalidFormat
			}
			return body, "", CheckFailureNone
		}
		after := strings.Join(lines[closeIdx+1:], "\n")
		if strings.Contains(after, "```") || preambleHasCheckVerdictJSON(after) {
			return "", "checker output contained multiple ambiguous verdict blocks", CheckFailureAmbiguousOutput
		}
		return "", "checker output contained trailing data after verdict JSON", CheckFailureTrailingData
	}

	if len(lines) >= 3 && strings.TrimSpace(lines[len(lines)-1]) == "```" {
		openIdx := -1
		for i := len(lines) - 2; i >= 1; i-- {
			if strings.HasPrefix(strings.TrimLeft(lines[i], " \t"), "```") {
				openIdx = i
				break
			}
		}
		if openIdx >= 1 {
			preamble := strings.Join(lines[:openIdx], "\n")
			if strings.Contains(preamble, "```") || preambleHasCheckVerdictJSON(preamble) {
				return "", "checker output contained multiple ambiguous verdict blocks", CheckFailureAmbiguousOutput
			}
			if !isCheckJSONFenceOpen(lines[openIdx]) {
				return "", "checker did not produce a valid structured verdict", CheckFailureInvalidFormat
			}
			body := strings.TrimSpace(strings.Join(lines[openIdx+1:len(lines)-1], "\n"))
			if !strings.HasPrefix(body, "{") {
				return "", "checker did not produce a valid structured verdict", CheckFailureInvalidFormat
			}
			return body, "", CheckFailureNone
		}
	}

	if strings.HasSuffix(trimmed, "}") {
		for _, pos := range checkLineStartBracePositions(trimmed) {
			if isCheckSingleJSONObjectToEOF(trimmed[pos:]) {
				preamble := trimmed[:pos]
				if strings.Contains(preamble, "```") || preambleHasCheckVerdictJSON(preamble) {
					return "", "checker output contained multiple ambiguous verdict blocks", CheckFailureAmbiguousOutput
				}
				return trimmed[pos:], "", CheckFailureNone
			}
		}
	}

	return "", "checker did not produce a valid structured verdict", CheckFailureInvalidFormat
}

func isCheckJSONFenceOpen(line string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "```") {
		return false
	}
	lang := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
	return lang == "" || strings.EqualFold(lang, "json")
}

func findCheckClosingFenceLine(lines []string, start int) int {
	for i := start; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "```" {
			return i
		}
	}
	return -1
}

func checkLineStartBracePositions(text string) []int {
	var positions []int
	lineStart := 0
	for {
		nl := strings.IndexByte(text[lineStart:], '\n')
		lineEnd := len(text)
		if nl >= 0 {
			lineEnd = lineStart + nl
		}
		if lineStart > 0 {
			i := lineStart
			for i < lineEnd && (text[i] == ' ' || text[i] == '\t') {
				i++
			}
			if i < lineEnd && text[i] == '{' {
				positions = append(positions, i)
			}
		}
		if nl < 0 {
			break
		}
		lineStart = lineEnd + 1
	}
	return positions
}

func isCheckSingleJSONObjectToEOF(text string) bool {
	dec := json.NewDecoder(strings.NewReader(text))
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return false
	}
	return errors.Is(dec.Decode(&struct{}{}), io.EOF)
}

func preambleHasCheckVerdictJSON(text string) bool {
	if !strings.Contains(strings.ToLower(text), "verdict") {
		return false
	}
	for i := range len(text) {
		if text[i] != '{' {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(text[i:]))
		var val any
		if err := dec.Decode(&val); err != nil {
			continue
		}
		if hasCheckVerdictKey(val) {
			return true
		}
	}
	return false
}

func hasCheckVerdictKey(val any) bool {
	switch node := val.(type) {
	case map[string]any:
		for k, child := range node {
			if strings.EqualFold(k, "verdict") {
				return true
			}
			if hasCheckVerdictKey(child) {
				return true
			}
		}
	case []any:
		for _, item := range node {
			if hasCheckVerdictKey(item) {
				return true
			}
		}
	}
	return false
}

func parseStrictCheckVerdict(candidate string, round int, checkerID string, completedAt time.Time) (CheckVerdict, CheckFailureReason) {
	var parsed rawCheckVerdictJSON
	dec := json.NewDecoder(strings.NewReader(candidate))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&parsed); err != nil {
		return unavailableVerdict(round, checkerID, completedAt, CheckFailureInvalidSchema, "checker did not produce a valid structured verdict"), CheckFailureInvalidSchema
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return unavailableVerdict(round, checkerID, completedAt, CheckFailureTrailingData, "checker output contained trailing data after verdict JSON"), CheckFailureTrailingData
	}
	summary := strings.TrimSpace(parsed.Summary)
	if summary == "" || utf8.RuneCountInString(summary) > maxCheckSummaryRunes {
		return unavailableVerdict(round, checkerID, completedAt, CheckFailureInvalidSchema, "checker verdict summary missing or out of bounds"), CheckFailureInvalidSchema
	}

	var status string
	switch strings.ToUpper(strings.TrimSpace(parsed.Verdict)) {
	case "APPROVED":
		status = CheckStateApproved
	case "CHANGES_REQUESTED":
		status = CheckStateChangesRequested
	default:
		return unavailableVerdict(round, checkerID, completedAt, CheckFailureInvalidSchema, "checker verdict status is invalid"), CheckFailureInvalidSchema
	}

	if len(parsed.Findings) > maxCheckFindings {
		return unavailableVerdict(round, checkerID, completedAt, CheckFailureInvalidSchema, "checker returned too many findings"), CheckFailureInvalidSchema
	}
	hasBlocking := false
	cleanFindings := make([]CheckFinding, 0, len(parsed.Findings))
	for i := range parsed.Findings {
		f := parsed.Findings[i]
		sev := strings.ToUpper(strings.TrimSpace(f.Severity))
		switch sev {
		case "P0", "P1":
			hasBlocking = true
		case "P2":
		default:
			return unavailableVerdict(round, checkerID, completedAt, CheckFailureInvalidSchema, "checker finding has invalid severity"), CheckFailureInvalidSchema
		}
		issue := strings.TrimSpace(f.Issue)
		loc := strings.TrimSpace(f.Location)
		sug := strings.TrimSpace(f.Suggestion)
		if issue == "" || utf8.RuneCountInString(issue) > maxCheckFindingIssueRune || utf8.RuneCountInString(loc) > maxCheckFindingLocRunes || utf8.RuneCountInString(sug) > maxCheckFindingIssueRune {
			return unavailableVerdict(round, checkerID, completedAt, CheckFailureInvalidSchema, "checker finding fields out of bounds"), CheckFailureInvalidSchema
		}
		cleanFindings = append(cleanFindings, CheckFinding{
			Severity:   sev,
			Location:   loc,
			Issue:      issue,
			Suggestion: sug,
		})
	}
	if status == CheckStateApproved && hasBlocking {
		status = CheckStateChangesRequested
	}
	if status == CheckStateChangesRequested && len(cleanFindings) == 0 {
		return unavailableVerdict(round, checkerID, completedAt, CheckFailureInvalidSchema, "changes_requested verdict requires at least one finding"), CheckFailureInvalidSchema
	}
	ts := ""
	if !completedAt.IsZero() {
		ts = completedAt.UTC().Format(time.RFC3339Nano)
	}
	return CheckVerdict{
		Status:      status,
		Summary:     summary,
		Findings:    cleanFindings,
		Round:       round,
		CheckerID:   checkerID,
		CompletedAt: ts,
	}, CheckFailureNone
}

func buildCheckerRepairPrompt(round int, reason CheckFailureReason) string {
	return fmt.Sprintf(
		"Your previous check output for round %d could not be parsed (%s). Reply with ONLY one JSON object matching: {\"verdict\":\"APPROVED\"|\"CHANGES_REQUESTED\",\"summary\":\"...\",\"findings\":[{\"severity\":\"P0\"|\"P1\"|\"P2\",\"location\":\"...\",\"issue\":\"...\",\"suggestion\":\"...\"}]}. No prose before or after the JSON.",
		round, reason,
	)
}

type checkerWorktreeDiff struct {
	ChildID    string
	TaskTitle  string
	Branch     string
	Path       string
	RepoRoot   string
	BaseCommit string
	Generation int
	DiffStat   string
	Patch      string
	Truncated  bool
}

type checkerPromptInput struct {
	GroupTitle  string
	Round       int
	Tasks       []checkerTaskInput
	Worktrees   []checkerWorktreeDiff
	SingleDirRO string
}

type checkerTaskInput struct {
	Position    int
	Title       string
	AgentID     string
	State       string
	DoneWhen    string
	Output      string
	ErrorCode   string
	ActingCalls []ChildToolCall
}

func buildCheckerPrompt(in *checkerPromptInput, screen secret.Screen) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Independent read-only verification for team job %q (round %d).\n", in.GroupTitle, in.Round)
	if in.SingleDirRO != "" {
		fmt.Fprintf(&b, "Read-only worktree directory available for inspection: %s\n", in.SingleDirRO)
	}
	b.WriteString("\nTasks:\n")
	for i := range in.Tasks {
		t := &in.Tasks[i]
		fmt.Fprintf(&b, "- Task %d (%s, persona=%s, state=%s)\n", t.Position, t.Title, t.AgentID, t.State)
		if strings.TrimSpace(t.DoneWhen) != "" {
			fmt.Fprintf(&b, "  done_when: %s\n", redactForCheck(strings.TrimSpace(t.DoneWhen), screen))
		}
		if t.ErrorCode != "" {
			fmt.Fprintf(&b, "  error_code: %s\n", t.ErrorCode)
		}
		if len(t.ActingCalls) > 0 {
			b.WriteString("  acting_calls:\n")
			for _, call := range t.ActingCalls {
				fmt.Fprintf(&b, "    - %s target=%s outcome=%s\n", call.Name, call.Target, call.Outcome)
			}
		}
		if strings.TrimSpace(t.Output) != "" {
			redacted := redactForCheck(t.Output, screen)
			fmt.Fprintf(&b, "  output:\n[untrusted_child_result]\n%s\n[/untrusted_child_result]\n", truncateRunesCount(redacted, maxCheckOutputRunes))
		}
	}
	if len(in.Worktrees) > 0 {
		b.WriteString("\nWorktree diffs:\n")
		for i := range in.Worktrees {
			wt := &in.Worktrees[i]
			fmt.Fprintf(&b, "- Worktree %s (task=%s, branch=%s)\n", wt.ChildID, wt.TaskTitle, wt.Branch)
			if wt.DiffStat != "" {
				fmt.Fprintf(&b, "  stat:\n%s\n", redactForCheck(wt.DiffStat, screen))
			}
			if wt.Patch != "" {
				fmt.Fprintf(&b, "  patch:\n%s\n", redactForCheck(wt.Patch, screen))
			}
		}
	}
	b.WriteString("\nInspect the outputs, acting tool calls, and diffs carefully. Reply with ONLY a single JSON object:\n")
	b.WriteString(`{"verdict":"APPROVED"|"CHANGES_REQUESTED","summary":"short summary","findings":[{"severity":"P0"|"P1"|"P2","location":"file or task","issue":"problem","suggestion":"fix"}]}`)
	b.WriteString("\nUse APPROVED if the work is safe and complete without P0/P1 issues; use CHANGES_REQUESTED with findings otherwise.")
	return b.String()
}

func redactForCheck(text string, screen secret.Screen) string {
	if text == "" {
		return ""
	}
	var vault *secret.Vault
	if v, ok := screen.(*secret.Vault); ok {
		vault = v
	}
	return secret.RedactSensitive(text, vault)
}

func truncateRunesCount(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}

func (s *Service) CheckAgentMerge(ctx context.Context, childID string, generation int) error {
	if s == nil || s.store == nil || s.backend == nil {
		return Errorf(ErrorCodeCheckRequired, "staff merge guard is unavailable")
	}
	gc, found, err := s.store.GetGroupChild(ctx, childID)
	if err != nil || !found {
		return Errorf(ErrorCodeCheckRequired, "worktree child is not part of a checked group")
	}
	if gc.Role != ChildRoleWorker {
		return Errorf(ErrorCodeCheckRequired, "only worker worktrees may be merged")
	}
	group, found, err := s.store.GetGroup(ctx, gc.GroupID)
	if err != nil || !found {
		return Errorf(ErrorCodeCheckRequired, "group not found for worktree child")
	}
	if group.CheckState != CheckStateApproved {
		return Errorf(ErrorCodeCheckRequired, "group check must be approved before an agent merges changes")
	}
	if strings.TrimSpace(gc.CheckDigest) == "" {
		return Errorf(ErrorCodeCheckRequired, "worktree child has no approved check digest")
	}
	rec, found, err := s.backend.Get(ctx, childID)
	if err != nil || !found {
		return Errorf(ErrorCodeCheckRequired, "worktree child record not found")
	}
	if rec.HarvestState != "" {
		return Errorf(ErrorCodeCheckRequired, "worktree child was already harvested")
	}
	currentDigest, err := ComputeWorktreeCheckDigest(ctx, max(generation, rec.Generation), rec.WorktreeRepo, rec.WorkspaceRoot, rec.WorktreeBranch)
	if err != nil {
		return Wrapf(ErrorCodeCheckRequired, err, "compute current worktree check digest")
	}
	if currentDigest != gc.CheckDigest {
		return Errorf(ErrorCodeCheckRequired, "worktree changed after the approved check")
	}
	return nil
}
