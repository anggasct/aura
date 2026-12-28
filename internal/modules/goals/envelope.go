package goals

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/wallclock"
)

var hardBannedEnvelopeTools = map[string]string{
	"exec":          "arbitrary shell execution is banned from goal envelopes",
	"code_execute":  "arbitrary code execution is banned from goal envelopes",
	"code_mode_run": "code mode execution is banned from goal envelopes",
	"write_file":    "workspace writes are banned from goal envelopes",
	"edit_file":     "workspace edits are banned from goal envelopes",
	"delete_file":   "workspace deletes are banned from goal envelopes",
	"apply_patch":   "workspace patching is banned from goal envelopes",
	"spawn_child":   "orchestration child spawning is banned from goal envelopes",
	"send_child":    "orchestration child messaging is banned from goal envelopes",
	"cancel_child":  "orchestration child cancellation is banned from goal envelopes",
	"wait_children": "orchestration child waiting is banned from goal envelopes",
}

func isHardBannedEnvelopeTool(name string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return "tool name must not be empty", true
	}
	if auratools.IsOperationEntry(lower) {
		return "operation tools are banned from goal envelopes", true
	}
	if strings.HasPrefix(lower, "purchase_") || strings.HasPrefix(lower, "aura_purchases_") {
		return "purchase tools are banned from goal envelopes", true
	}
	if reason, banned := hardBannedEnvelopeTools[lower]; banned {
		return reason, true
	}
	return "", false
}

func isRecipientBearingTool(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return lower == "email_send" ||
		strings.HasPrefix(lower, "email_") ||
		strings.HasPrefix(lower, "gmail_") ||
		strings.HasPrefix(lower, "plugin_gmail_") ||
		strings.HasPrefix(lower, "broadcast_") ||
		strings.Contains(lower, "_email_") ||
		strings.HasSuffix(lower, "_email")
}

func isDomainBearingTool(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return lower == "web_fetch" ||
		lower == "browser_navigate" ||
		strings.HasPrefix(lower, "http_") ||
		strings.HasPrefix(lower, "fetch_") ||
		strings.HasPrefix(lower, "plugin_web_") ||
		strings.HasPrefix(lower, "plugin_http_")
}

func CompileProposedEnvelope(cfg *Config, goal *Goal, raw *ProposedEnvelope, validations []WorkflowValidation, inspector ToolRiskInspector) (ProposedEnvelope, error) {
	if goal == nil {
		return ProposedEnvelope{}, errorf(ErrorCodeInvalidArgument, "goal must not be nil")
	}
	var env ProposedEnvelope
	if raw != nil {
		env = *raw
	}
	if env.MaxBudgetMicros <= 0 {
		env.MaxBudgetMicros = goal.BudgetMicros
	}
	minBudget := minGoalBudgetMicros
	maxBudget := defaultMaxBudgetMicro
	if cfg != nil && cfg.MaxGoalBudgetMicros > 0 {
		maxBudget = cfg.MaxGoalBudgetMicros
	}
	if env.MaxBudgetMicros < minBudget || env.MaxBudgetMicros > maxBudget {
		return ProposedEnvelope{}, errorf(ErrorCodeBudgetInvalid, "envelope max_budget_micros must be between %d and %d", minBudget, maxBudget)
	}
	if env.MaxRuns <= 0 {
		env.MaxRuns = max(len(validations), 1)
	}
	if env.MaxRuns > maxEnvelopeRuns {
		return ProposedEnvelope{}, errorf(ErrorCodeGoalInvalid, "envelope max_runs must be between 1 and %d", maxEnvelopeRuns)
	}
	if env.MaxStepsPerRun <= 0 {
		env.MaxStepsPerRun = 10
	}
	if env.MaxStepsPerRun > maxEnvelopeSteps {
		return ProposedEnvelope{}, errorf(ErrorCodeGoalInvalid, "envelope max_steps_per_run must be between 1 and %d", maxEnvelopeSteps)
	}
	if env.ExpiresAt.IsZero() && !goal.DeadlineAt.IsZero() {
		env.ExpiresAt = goal.DeadlineAt
	}

	toolSet := make(map[string]struct{})
	for _, t := range env.AllowedTools {
		trimmed := strings.TrimSpace(t)
		if trimmed != "" {
			toolSet[trimmed] = struct{}{}
		}
	}
	for i := range validations {
		for _, t := range validations[i].UsedTools {
			trimmed := strings.TrimSpace(t)
			if trimmed != "" {
				toolSet[trimmed] = struct{}{}
			}
		}
	}
	allowedTools := make([]string, 0, len(toolSet))
	for name := range toolSet {
		allowedTools = append(allowedTools, name)
	}
	slices.Sort(allowedTools)

	recipients, err := turn.NormalizeRecipients(env.AllowedRecipients)
	if err != nil {
		return ProposedEnvelope{}, errorf(ErrorCodeGoalInvalid, "invalid allowed_recipients: %v", err)
	}
	domains := turn.NormalizeDomains(env.AllowedDomains)
	for _, rawDomain := range env.AllowedDomains {
		trimmed := strings.TrimSpace(rawDomain)
		if trimmed == "" {
			continue
		}
		if len(turn.NormalizeDomains([]string{trimmed})) == 0 {
			return ProposedEnvelope{}, errorf(ErrorCodeGoalInvalid, "invalid allowed_domains entry %q", rawDomain)
		}
	}

	for _, name := range allowedTools {
		if reason, banned := isHardBannedEnvelopeTool(name); banned {
			return ProposedEnvelope{}, errorf(ErrorCodeEnvelopeForbidden, "tool %q cannot be added to a goal envelope: %s", name, reason)
		}
		if inspector != nil {
			info, ok := inspector.InspectToolRisk(name)
			if !ok || !info.Exists {
				return ProposedEnvelope{}, errorf(ErrorCodeEnvelopeForbidden, "tool %q is not registered", name)
			}
			if info.ActionCategory == auratools.ActionCategoryPurchase {
				return ProposedEnvelope{}, errorf(ErrorCodeEnvelopeForbidden, "tool %q cannot be added to a goal envelope: purchase tools are banned from goal envelopes", name)
			}
			if info.BannedFromEnvelope {
				reason := info.BanReason
				if reason == "" {
					reason = "tool risk class is forbidden in autonomous goal envelopes"
				}
				return ProposedEnvelope{}, errorf(ErrorCodeEnvelopeForbidden, "tool %q cannot be added to a goal envelope: %s", name, reason)
			}
			if info.RequiresRecipients && len(recipients) == 0 {
				return ProposedEnvelope{}, errorf(ErrorCodeEnvelopeForbidden, "tool %q requires non-empty allowed_recipients in the goal envelope", name)
			}
			if info.RequiresDomains && len(domains) == 0 {
				return ProposedEnvelope{}, errorf(ErrorCodeEnvelopeForbidden, "tool %q requires non-empty allowed_domains in the goal envelope", name)
			}
		} else if isRecipientBearingTool(name) && len(recipients) == 0 {
			return ProposedEnvelope{}, errorf(ErrorCodeEnvelopeForbidden, "tool %q requires non-empty allowed_recipients in the goal envelope", name)
		}
	}

	for i := range validations {
		if validations[i].StepCount > env.MaxStepsPerRun {
			return ProposedEnvelope{}, errorf(ErrorCodeGoalInvalid, "workflow %d has %d steps exceeding envelope max_steps_per_run %d", i+1, validations[i].StepCount, env.MaxStepsPerRun)
		}
		for _, r := range validations[i].UsedRecipients {
			norm, rerr := turn.NormalizeRecipients([]string{r})
			if rerr != nil || len(norm) == 0 || !slices.Contains(recipients, norm[0]) {
				return ProposedEnvelope{}, errorf(ErrorCodeEnvelopeForbidden, "workflow recipient %q is outside proposed allowed_recipients", r)
			}
		}
		for _, d := range validations[i].UsedDomains {
			if len(domains) > 0 && !turn.DomainAllowed(d, domains) {
				return ProposedEnvelope{}, errorf(ErrorCodeEnvelopeForbidden, "workflow domain %q is outside proposed allowed_domains", d)
			}
		}
	}

	env.AllowedTools = allowedTools
	env.AllowedRecipients = recipients
	env.AllowedDomains = domains
	return env, nil
}

func ComputeEnvelopeDigest(env *ProposedEnvelope) string {
	canonical := struct {
		AllowedTools      []string `json:"allowed_tools"`
		AllowedRecipients []string `json:"allowed_recipients"`
		AllowedDomains    []string `json:"allowed_domains"`
		MaxBudgetMicros   int64    `json:"max_budget_micros"`
		MaxRuns           int      `json:"max_runs"`
		MaxStepsPerRun    int      `json:"max_steps_per_run"`
		ExpiresAt         string   `json:"expires_at"`
	}{
		AllowedTools:      []string{},
		AllowedRecipients: []string{},
		AllowedDomains:    []string{},
	}
	if env != nil {
		tools := make([]string, 0, len(env.AllowedTools))
		for _, t := range env.AllowedTools {
			if trimmed := strings.TrimSpace(t); trimmed != "" {
				tools = append(tools, trimmed)
			}
		}
		slices.Sort(tools)
		canonical.AllowedTools = slices.Compact(tools)

		if norm, err := turn.NormalizeRecipients(env.AllowedRecipients); err == nil {
			canonical.AllowedRecipients = norm
		} else {
			recs := slices.Clone(env.AllowedRecipients)
			slices.Sort(recs)
			canonical.AllowedRecipients = slices.Compact(recs)
		}
		if canonical.AllowedRecipients == nil {
			canonical.AllowedRecipients = []string{}
		}

		domains := turn.NormalizeDomains(env.AllowedDomains)
		if domains == nil {
			domains = []string{}
		}
		canonical.AllowedDomains = domains

		canonical.MaxBudgetMicros = env.MaxBudgetMicros
		canonical.MaxRuns = env.MaxRuns
		canonical.MaxStepsPerRun = env.MaxStepsPerRun
		canonical.ExpiresAt = formatOptionalTime(env.ExpiresAt)
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func canonicalJSON(raw json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return json.RawMessage(`{}`)
	}
	var decoded any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return json.RawMessage(trimmed)
	}
	encoded, err := json.Marshal(decoded)
	if err != nil {
		return json.RawMessage(trimmed)
	}
	return json.RawMessage(encoded)
}

func ComputePlanDigest(summary string, steps []PlanStep, workflows []WorkflowSpecRef, watchers []WatcherSpec, env *ProposedEnvelope) string {
	normSteps := steps
	if normSteps == nil {
		normSteps = []PlanStep{}
	}
	normWorkflows := make([]WorkflowSpecRef, len(workflows))
	for i := range workflows {
		normWorkflows[i] = WorkflowSpecRef{
			SlotName:  strings.TrimSpace(workflows[i].SlotName),
			Objective: strings.TrimSpace(workflows[i].Objective),
			SpecJSON:  canonicalJSON(workflows[i].SpecJSON),
		}
	}
	normWatchers := make([]WatcherSpec, len(watchers))
	for i := range watchers {
		normWatchers[i] = watchers[i]
		normWatchers[i].ConditionJSON = canonicalJSON(watchers[i].ConditionJSON)
	}
	payload := struct {
		Summary        string            `json:"summary"`
		Steps          []PlanStep        `json:"steps"`
		Workflows      []WorkflowSpecRef `json:"workflows"`
		Watchers       []WatcherSpec     `json:"watchers"`
		EnvelopeDigest string            `json:"envelope_digest"`
	}{
		Summary:        strings.TrimSpace(summary),
		Steps:          normSteps,
		Workflows:      normWorkflows,
		Watchers:       normWatchers,
		EnvelopeDigest: ComputeEnvelopeDigest(env),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func EvaluateEnvelopeExpansion(active *Envelope, proposed *ProposedEnvelope, validations []WorkflowValidation, currentRunCount int, tainted bool, inspector ToolRiskInspector, now time.Time) (inside bool, reasons []string) {
	if active == nil || !active.ActiveAt(now) {
		return false, []string{"no active approved goal envelope"}
	}
	if proposed == nil {
		return false, []string{"proposed envelope is missing"}
	}
	for _, t := range proposed.AllowedTools {
		if !slices.Contains(active.AllowedTools, t) {
			reasons = append(reasons, fmt.Sprintf("tool %q is outside active envelope", t))
		}
	}
	for i := range validations {
		for _, t := range validations[i].UsedTools {
			if !slices.Contains(active.AllowedTools, t) {
				reasons = append(reasons, fmt.Sprintf("workflow tool %q is outside active envelope", t))
			}
		}
		for _, r := range validations[i].UsedRecipients {
			norm, err := turn.NormalizeRecipients([]string{r})
			if err != nil || len(norm) == 0 || !slices.Contains(active.AllowedRecipients, norm[0]) {
				reasons = append(reasons, fmt.Sprintf("workflow recipient %q is outside active envelope", r))
			}
		}
		for _, d := range validations[i].UsedDomains {
			if len(active.AllowedDomains) > 0 && !turn.DomainAllowed(d, active.AllowedDomains) {
				reasons = append(reasons, fmt.Sprintf("workflow domain %q is outside active envelope", d))
			}
		}
		if validations[i].StepCount > active.MaxStepsPerRun {
			reasons = append(reasons, fmt.Sprintf("workflow step count %d exceeds active max_steps_per_run %d", validations[i].StepCount, active.MaxStepsPerRun))
		}
		if tainted && validations[i].HasExternalSink {
			if len(validations[i].UnrestrictedSinks) > 0 {
				reasons = append(reasons, "tainted replan invokes external sink(s) without explicit target constraints: "+strings.Join(validations[i].UnrestrictedSinks, ", "))
			}
			for _, t := range validations[i].UsedTools {
				if !isExternalSinkTool(t, inspector) {
					continue
				}
				lower := strings.ToLower(strings.TrimSpace(t))
				switch {
				case lower == "web_search":
					reasons = append(reasons, "tainted replan invokes web_search as an external sink")
				case isRecipientBearingTool(t):
					if len(active.AllowedRecipients) == 0 {
						reasons = append(reasons, fmt.Sprintf("tainted replan invokes external sink %q without pre-approved recipients", t))
					}
				case isDomainBearingTool(t):
					if len(active.AllowedDomains) == 0 {
						reasons = append(reasons, fmt.Sprintf("tainted replan invokes external sink %q without pre-approved domains", t))
					}
				default:
					reasons = append(reasons, fmt.Sprintf("tainted replan invokes ungoverned external sink %q", t))
				}
			}
		}
	}
	for _, r := range proposed.AllowedRecipients {
		if !slices.Contains(active.AllowedRecipients, r) {
			reasons = append(reasons, fmt.Sprintf("recipient %q is outside active envelope", r))
		}
	}
	if len(active.AllowedDomains) > 0 {
		if len(proposed.AllowedDomains) == 0 {
			reasons = append(reasons, "proposed envelope removes active allowed_domains restriction")
		}
		for _, d := range proposed.AllowedDomains {
			if !turn.DomainAllowed(d, active.AllowedDomains) {
				reasons = append(reasons, fmt.Sprintf("domain %q is outside active envelope", d))
			}
		}
	}
	if proposed.MaxBudgetMicros > active.MaxBudgetMicros {
		reasons = append(reasons, fmt.Sprintf("proposed budget %s exceeds active envelope %s", formatUSD(proposed.MaxBudgetMicros), formatUSD(active.MaxBudgetMicros)))
	}
	if proposed.MaxStepsPerRun > active.MaxStepsPerRun {
		reasons = append(reasons, fmt.Sprintf("proposed max_steps_per_run %d exceeds active envelope %d", proposed.MaxStepsPerRun, active.MaxStepsPerRun))
	}
	if !active.ExpiresAt.IsZero() && (proposed.ExpiresAt.IsZero() || proposed.ExpiresAt.After(active.ExpiresAt)) {
		reasons = append(reasons, "proposed envelope extends expiry beyond active envelope")
	}
	if currentRunCount+len(validations) > active.MaxRuns {
		reasons = append(reasons, fmt.Sprintf("run count %d exceeds active max_runs %d", currentRunCount+len(validations), active.MaxRuns))
	}
	if len(reasons) > 0 {
		slices.Sort(reasons)
		reasons = slices.Compact(reasons)
		return false, reasons
	}
	return true, nil
}

func watcherMinInterval(w *WatcherSpec) (time.Duration, bool) {
	if w == nil {
		return 0, false
	}
	if len(w.When) > 0 && strings.TrimSpace(string(w.When)) != "" && strings.TrimSpace(string(w.When)) != "null" {
		if d, err := wallclock.MinIntervalFromWhenJSON(string(w.When)); err == nil && d > 0 {
			return d, true
		}
	}
	if strings.TrimSpace(w.ScheduleExpr) != "" {
		return wallclock.MinIntervalFromScheduleExpr(w.ScheduleExpr)
	}
	return 0, false
}

func minIntervalAcrossWatchers(watchers []WatcherSpec) time.Duration {
	var best time.Duration
	for i := range watchers {
		d, ok := watcherMinInterval(&watchers[i])
		if !ok || d <= 0 {
			continue
		}
		if best == 0 || d < best {
			best = d
		}
	}
	return best
}

func EvaluateWatcherCadenceExpansion(activeWatchers, proposedWatchers []WatcherSpec) []string {
	approvedMin := minIntervalAcrossWatchers(activeWatchers)
	if approvedMin <= 0 {
		return nil
	}
	proposedMin := minIntervalAcrossWatchers(proposedWatchers)
	if proposedMin > 0 && proposedMin < approvedMin {
		return []string{fmt.Sprintf("proposed check cadence (%s) is more frequent than approved cadence (%s)", proposedMin, approvedMin)}
	}
	return nil
}

func isExternalSinkTool(name string, inspector ToolRiskInspector) bool {
	if inspector != nil {
		if info, ok := inspector.InspectToolRisk(name); ok {
			return info.ExternalSink
		}
	}
	return isRecipientBearingTool(name)
}

func RenderPlan(goal *Goal, rev int, summary string, steps []PlanStep, workflows []WorkflowSpecRef, watchers []WatcherSpec, env *ProposedEnvelope, expansionReasons []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Goal: %s (%s) — Plan Revision %d\n", goal.Title, goal.ID, rev)
	fmt.Fprintf(&b, "Summary: %s\n", strings.TrimSpace(summary))
	if len(steps) > 0 {
		b.WriteString("Steps:\n")
		for i, s := range steps {
			fmt.Fprintf(&b, "  %d. %s", i+1, strings.TrimSpace(s.Title))
			if strings.TrimSpace(s.Slot) != "" {
				fmt.Fprintf(&b, " [slot:%s]", strings.TrimSpace(s.Slot))
			}
			b.WriteByte('\n')
		}
	}
	fmt.Fprintf(&b, "Workflows: %d | Watchers: %d\n", len(workflows), len(watchers))
	if env != nil {
		fmt.Fprintf(&b, "Envelope: budget=%s max_runs=%d max_steps=%d\n", formatUSD(env.MaxBudgetMicros), env.MaxRuns, env.MaxStepsPerRun)
		fmt.Fprintf(&b, "  Tools: %s\n", joinOrNone(env.AllowedTools))
		fmt.Fprintf(&b, "  Recipients: %s\n", joinOrNone(env.AllowedRecipients))
		fmt.Fprintf(&b, "  Domains: %s\n", joinOrNone(env.AllowedDomains))
		if !env.ExpiresAt.IsZero() {
			fmt.Fprintf(&b, "  Expires: %s\n", env.ExpiresAt.UTC().Format(time.RFC3339))
		}
	}
	if len(expansionReasons) > 0 {
		fmt.Fprintf(&b, "Approval required: %s\n", strings.Join(expansionReasons, "; "))
	}
	return strings.TrimSpace(b.String())
}

func formatUSD(micros int64) string {
	dollars := float64(micros) / 1_000_000.0
	return fmt.Sprintf("$%.2f", dollars)
}

func joinOrNone(items []string) string {
	if len(items) == 0 {
		return "(none)"
	}
	return strings.Join(items, ", ")
}
