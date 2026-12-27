package approval

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	policy "github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	workflowSessionPrefix   = "wf-"
	AttachmentHeaderReserve = 512
	digestHexLen            = 64
	shortDigestLen          = 12
)

func IsValidDigest(digest string) bool {
	return len(digest) == digestHexLen && isHex(digest)
}

func ShortDigest(digest string) (string, bool) {
	if !IsValidDigest(digest) {
		return "", false
	}
	return digest[:shortDigestLen], true
}

func FullArgumentsAttachment(toolName, toolVersion, digest, previewDigest, fullArguments string) (filename string, body []byte, ok bool) {
	short, valid := ShortDigest(digest)
	if !valid || fullArguments == "" {
		return "", nil, false
	}
	if previewDigest != "" && !IsValidDigest(previewDigest) {
		return "", nil, false
	}
	filename = "approval-args-" + short + ".txt"
	toolLine := tools.EscapeDisplayText(toolName)
	if toolVersion != "" {
		toolLine += "@" + tools.EscapeDisplayText(toolVersion)
	}
	var out strings.Builder
	out.WriteString("tool: ")
	out.WriteString(toolLine)
	out.WriteString("\narguments_sha256: ")
	out.WriteString(digest)
	if previewDigest != "" {
		out.WriteString("\npreview_sha256: ")
		out.WriteString(previewDigest)
	}
	out.WriteString("\n---\n")
	out.WriteString(fullArguments)
	return filename, []byte(out.String()), true
}

func FullViewNotice(filename, digest string) string {
	short, ok := ShortDigest(digest)
	if !ok {
		return ""
	}
	return "Full arguments attached: " + filename + " (sha256:" + short + ")"
}

func FullViewCap(maxAttachmentBytes int64) int {
	if maxAttachmentBytes <= int64(tools.ApprovalDisplayLimit+AttachmentHeaderReserve) {
		return 0
	}
	return int(min(int64(tools.ApprovalFullViewLimit), maxAttachmentBytes-int64(AttachmentHeaderReserve)))
}

var toolActionMessageKeys = map[string]string{
	"exec":                    auraagent.MessageApprovalActionExec,
	"code_execute":            auraagent.MessageApprovalActionCodeExecute,
	"write_file":              auraagent.MessageApprovalActionWriteFile,
	"edit_file":               auraagent.MessageApprovalActionEditFile,
	"plugin_github_create_pr": auraagent.MessageApprovalActionGitHubCreate,
	"plugin_github_merge":     auraagent.MessageApprovalActionGitHubMerge,
	"plugin_github_comment":   auraagent.MessageApprovalActionGitHubComment,
	"email_send":              auraagent.MessageApprovalActionEmailSend,
	"browser_click":           auraagent.MessageApprovalActionBrowserClick,
	"browser_fill":            auraagent.MessageApprovalActionBrowserFill,
}

type CardOptions struct {
	Persona        *auraagent.Definition
	FallbackName   string
	InlineCodeTool bool
	ShowStanding   bool
	Clean          func(string) string
}

type RenderedCard struct {
	Header  string
	Details string
	Text    string
}

type CardButtons struct {
	Approve  string
	Reject   string
	Standing string
}

type CardOutcome string

const (
	CardOutcomeApproved      CardOutcome = "approved"
	CardOutcomeAllowedFor    CardOutcome = "allowed_for"
	CardOutcomeAllowedScoped CardOutcome = "allowed_scoped"
	CardOutcomeRejected      CardOutcome = "rejected"
	CardOutcomeExpired       CardOutcome = "expired"
	CardOutcomeCancelled     CardOutcome = "cancelled"
	CardOutcomeUndecided     CardOutcome = "undecided"
)

const (
	maxButtonLabelRunes    = 80
	maxOutcomeSurfaceRunes = 80
)

type OutcomeLineInput struct {
	Persona             *auraagent.Definition
	Outcome             CardOutcome
	StandingTTL         time.Duration
	ScopedGrantLabel    string
	At                  time.Time
	Location            *time.Location
	ResolvedSurface     string
	ResolvedDeviceLabel string
	Clean               func(string) string
}

func RenderCard(prompt *Prompt, opts CardOptions) RenderedCard {
	if prompt == nil {
		return RenderedCard{}
	}
	var def auraagent.Definition
	if opts.Persona != nil {
		def = *opts.Persona
	}
	clean := opts.Clean
	if clean == nil {
		clean = func(text string) string { return text }
	}
	escape := func(text string) string { return clean(tools.EscapeDisplayText(text)) }
	personaName := cmp.Or(def.Name, def.ID, opts.FallbackName, auraagent.DefaultName)

	lines := make([]string, 0, 9)
	hasAsk := prompt.Ask != nil && strings.TrimSpace(prompt.Ask.Title) != ""
	if hasAsk {
		lines = append(lines, clean(strings.TrimSpace(prompt.Ask.Title)))
		if !prompt.Ask.Outside && strings.TrimSpace(prompt.Ask.Says) != "" {
			lines = append(lines, clean("Aura says: '"+strings.TrimSpace(prompt.Ask.Says)+"'"))
		}
		if opts.ShowStanding && strings.TrimSpace(prompt.Ask.Every) != "" {
			lines = append(lines, clean(strings.TrimSpace(prompt.Ask.Every)))
		}
	} else {
		var action string
		if key, known := toolActionMessageKeys[prompt.ToolName]; known {
			action = clean(def.Message(key))
		} else {
			tool := escape(prompt.ToolName)
			if opts.InlineCodeTool {
				tool = inlineCode(tool)
			}
			action = clean(def.FormatMessage(auraagent.MessageApprovalActionGeneric, auraagent.ToolPlaceholder, tool))
		}
		lines = append(lines, clean(def.FormatMessage(
			auraagent.MessageApprovalSummary,
			auraagent.PersonaPlaceholder, escape(personaName),
			auraagent.ActionPlaceholder, action,
		)))
	}
	if prompt.Delegation != nil {
		specName := cmp.Or(strings.TrimSpace(prompt.Delegation.SpecialistName), strings.TrimSpace(prompt.Delegation.SpecialistAgentID))
		specID := strings.TrimSpace(prompt.Delegation.SpecialistAgentID)
		if specName != "" {
			if specID != "" && specID != specName {
				lines = append(lines, clean("Specialist: "+escape(specName)+" ("+escape(specID)+")"))
			} else {
				lines = append(lines, clean("Specialist: "+escape(specName)))
			}
		}
		if summary := strings.TrimSpace(prompt.Delegation.TaskSummary); summary != "" {
			label := "Delegated task"
			if childID := strings.TrimSpace(prompt.Delegation.ChildID); childID != "" {
				label += " (" + escape(childID) + ")"
			}
			lines = append(lines, clean(label+": "+escape(summary)))
		}
	}
	if prompt.PrincipalID != "" && prompt.PrincipalID != principal.OwnerID {
		lines = append(lines, clean(def.FormatMessage(
			auraagent.MessageApprovalRequestedBy,
			auraagent.RequesterPlaceholder, escape(prompt.PrincipalID),
		)))
	}
	if runID, ok := strings.CutPrefix(prompt.SessionID, workflowSessionPrefix); ok && runID != "" {
		lines = append(lines, clean(def.FormatMessage(
			auraagent.MessageApprovalWorkflowRun,
			auraagent.RunPlaceholder, escape(runID),
		)))
	}
	switch prompt.ReasonCode {
	case policy.ReasonUntrustedTrustGrant:
		lines = append(lines, clean(policy.UntrustedTrustGrantNotice))
	case policy.ReasonUntrustedInput:
		lines = append(lines, clean(def.Message(auraagent.MessageApprovalUntrustedInput)))
	case policy.ReasonContentUnverified:
		lines = append(lines, clean(policy.ContentUnverifiedNotice))
	case policy.ReasonReadModeExfiltration:
		lines = append(lines, clean(policy.ReadModeExfiltrationNotice))
	}
	if prompt.TaintSource != "" {
		lines = append(lines, clean("came in through: "+escape(prompt.TaintSource)))
	}
	if prompt.ReviewerAssessment != nil && strings.TrimSpace(prompt.ReviewerAssessment.Summary) != "" {
		signal := strings.TrimSpace(prompt.ReviewerAssessment.Signal)
		note := "Reviewer note"
		if signal != "" {
			note += " (" + escape(signal) + ")"
		}
		lines = append(lines, clean(note+": "+escape(strings.TrimSpace(prompt.ReviewerAssessment.Summary))))
	}

	toolLine := escape(prompt.ToolName)
	if prompt.ToolVersion != "" {
		toolLine += "@" + escape(prompt.ToolVersion)
	}
	arguments := clean(strings.TrimSpace(prompt.Arguments))
	if arguments == "" {
		arguments = "{}"
	}
	details := toolLine + "\n" + arguments
	if hasAsk && strings.TrimSpace(prompt.Ask.Detail) != "" {
		details = clean(strings.TrimSpace(prompt.Ask.Detail))
		if more := strings.TrimSpace(prompt.Ask.More); more != "" {
			details += "\n" + clean(more)
		}
	}
	header := strings.Join(lines, "\n")
	return RenderedCard{
		Header:  header,
		Details: details,
		Text:    header + "\n" + details,
	}
}

func inlineCode(text string) string {
	if !strings.Contains(text, "`") {
		return "`" + text + "`"
	}
	return "`` " + strings.ReplaceAll(text, "`", "`\u200b") + " ``"
}

func FormatDuration(persona *auraagent.Definition, ttl time.Duration) string {
	var def auraagent.Definition
	if persona != nil {
		def = *persona
	}
	switch {
	case ttl == 24*time.Hour:
		return def.Message(auraagent.MessageDurationDay)
	case ttl > 0 && ttl%(24*time.Hour) == 0:
		return def.FormatMessage(auraagent.MessageDurationDays, auraagent.NumberPlaceholder, strconv.FormatInt(int64(ttl/(24*time.Hour)), 10))
	case ttl > 0 && ttl%time.Hour == 0:
		return def.FormatMessage(auraagent.MessageDurationHours, auraagent.NumberPlaceholder, strconv.FormatInt(int64(ttl/time.Hour), 10))
	default:
		return ttl.String()
	}
}

func RenderButtons(persona *auraagent.Definition, standingTTL time.Duration) CardButtons {
	return RenderScopedButtons(persona, standingTTL, "")
}

func RenderScopedButtons(persona *auraagent.Definition, standingTTL time.Duration, scopedGrantLabel string) CardButtons {
	var def auraagent.Definition
	if persona != nil {
		def = *persona
	}
	buttons := CardButtons{
		Approve: def.Message(auraagent.MessageButtonApprove),
		Reject:  def.Message(auraagent.MessageButtonReject),
	}
	switch {
	case scopedGrantLabel != "":
		label := tools.EscapeDisplayText(scopedGrantLabel)
		formatted := def.FormatMessage(auraagent.MessageButtonAlwaysAllow, auraagent.ScopePlaceholder, label)
		buttons.Standing = capButtonRunes(formatted)
	case standingTTL > 0:
		duration := tools.EscapeDisplayText(FormatDuration(&def, standingTTL))
		buttons.Standing = capButtonRunes(def.FormatMessage(auraagent.MessageButtonAllowFor, auraagent.DurationPlaceholder, duration))
	}
	return buttons
}

func capButtonRunes(text string) string {
	if utf8.RuneCountInString(text) <= maxButtonLabelRunes {
		return text
	}
	runes := []rune(text)
	return string(runes[:maxButtonLabelRunes-1]) + "…"
}

func FormatCardTime(at time.Time, loc *time.Location) string {
	if loc == nil {
		return at.UTC().Format("15:04") + " UTC"
	}
	return at.In(loc).Format("15:04")
}

func FormatCardDateTime(at time.Time, loc *time.Location) string {
	if loc == nil {
		return at.UTC().Format("2006-01-02 15:04") + " UTC"
	}
	return at.In(loc).Format("2006-01-02 15:04")
}

func outcomeSurfaceLabel(surface, deviceLabel string) string {
	normSurface := strings.ToLower(strings.TrimSpace(surface))
	if label := strings.TrimSpace(deviceLabel); label != "" {
		if normSurface == "app" {
			return capButtonRunes("App (" + label + ")")
		}
		return capButtonRunes(label)
	}
	switch normSurface {
	case "":
		return ""
	case "discord":
		return "Discord"
	case "telegram":
		return "Telegram"
	case "http":
		return "HTTP"
	case "app":
		return "App"
	default:
		return capButtonRunes(strings.TrimSpace(surface))
	}
}

func RenderOutcomeLine(in *OutcomeLineInput) string {
	if in == nil {
		return ""
	}
	var def auraagent.Definition
	if in.Persona != nil {
		def = *in.Persona
	}
	clean := in.Clean
	if clean == nil {
		clean = func(text string) string { return text }
	}
	timeText := tools.EscapeDisplayText(FormatCardTime(in.At, in.Location))
	var base string
	decided := false
	switch in.Outcome {
	case CardOutcomeAllowedScoped:
		scope := tools.EscapeDisplayText(in.ScopedGrantLabel)
		base = clean(def.FormatMessage(
			auraagent.MessageCardAllowedScoped,
			auraagent.ScopePlaceholder, scope,
			auraagent.TimePlaceholder, timeText,
		))
		decided = true
	case CardOutcomeAllowedFor:
		duration := tools.EscapeDisplayText(FormatDuration(&def, in.StandingTTL))
		base = clean(def.FormatMessage(
			auraagent.MessageCardAllowedFor,
			auraagent.DurationPlaceholder, duration,
			auraagent.TimePlaceholder, timeText,
		))
		decided = true
	case CardOutcomeApproved:
		base = clean(def.FormatMessage(auraagent.MessageCardApproved, auraagent.TimePlaceholder, timeText))
		decided = true
	case CardOutcomeRejected:
		base = clean(def.FormatMessage(auraagent.MessageCardRejected, auraagent.TimePlaceholder, timeText))
		decided = true
	case CardOutcomeExpired:
		base = clean(def.FormatMessage(auraagent.MessageCardExpired, auraagent.TimePlaceholder, timeText))
	default:
		base = clean(def.FormatMessage(auraagent.MessageCardCancelled, auraagent.TimePlaceholder, timeText))
	}
	if decided {
		if label := outcomeSurfaceLabel(in.ResolvedSurface, in.ResolvedDeviceLabel); label != "" {
			suffix := clean(def.FormatMessage(
				auraagent.MessageCardViaSurface,
				auraagent.SurfacePlaceholder, tools.EscapeDisplayText(label),
			))
			return base + " · " + suffix
		}
	}
	return base
}

func CardOutcomeOf(outcome Outcome, timedOut bool, err error) CardOutcome {
	switch {
	case timedOut || errors.Is(err, context.DeadlineExceeded):
		return CardOutcomeExpired
	case err != nil:
		return CardOutcomeCancelled
	case outcome.Standing:
		return CardOutcomeAllowedFor
	case outcome.Accepted:
		return CardOutcomeApproved
	default:
		return CardOutcomeRejected
	}
}

func LongestOutcomeLine(in *OutcomeLineInput, includeStanding bool, measure func(string) int) int {
	if in == nil || measure == nil {
		return 0
	}
	sample := *in
	sample.At = time.Date(2000, 1, 1, 23, 59, 0, 0, time.UTC)
	if sample.ResolvedSurface == "" && sample.ResolvedDeviceLabel == "" {
		sample.ResolvedDeviceLabel = strings.Repeat("W", maxOutcomeSurfaceRunes)
	}
	outcomes := []CardOutcome{
		CardOutcomeApproved,
		CardOutcomeRejected,
		CardOutcomeExpired,
		CardOutcomeCancelled,
	}
	if includeStanding {
		if in.ScopedGrantLabel != "" {
			outcomes = append(outcomes, CardOutcomeAllowedScoped)
		} else {
			outcomes = append(outcomes, CardOutcomeAllowedFor)
		}
	}
	longest := 0
	for _, outcome := range outcomes {
		sample.Outcome = outcome
		longest = max(longest, measure(RenderOutcomeLine(&sample)))
	}
	return longest
}
