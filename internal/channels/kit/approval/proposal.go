package approval

import (
	"cmp"
	"context"
	"strings"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	policy "github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	ProposalCardTTL     = 24 * time.Hour
	proposalRunIDPrefix = "run-"
)

var sampleProposalRunID = proposalRunIDPrefix + strings.Repeat("0", policy.MaxWorkflowRunIDLen-len(proposalRunIDPrefix))

type ProposalDecision struct {
	Approved bool
	RunID    string
}

type ProposalDecider func(ctx context.Context, approved bool) (ProposalDecision, error)

type ProposalCard struct {
	ID      string
	AgentID string
	Plan    string
	Tainted bool
}

type ProposalOutcomeLineInput struct {
	Persona  *auraagent.Definition
	Outcome  CardOutcome
	RunID    string
	At       time.Time
	Location *time.Location
	Clean    func(string) string
}

func ProposalHeading(card *ProposalCard, opts CardOptions) string {
	if card == nil {
		return ""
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
	personaName := cmp.Or(def.Name, def.ID, card.AgentID, opts.FallbackName, auraagent.DefaultName)
	heading := clean(def.FormatMessage(
		auraagent.MessageProposalSummary,
		auraagent.PersonaPlaceholder, escape(personaName),
		auraagent.IDPlaceholder, escape(card.ID),
	))
	if card.Tainted {
		heading += "\n" + clean(def.Message(auraagent.MessageApprovalUntrustedInput))
	}
	return heading
}

func ProposalTooLongNotice(card *ProposalCard, commandQuote string, opts CardOptions) string {
	if card == nil {
		return ""
	}
	var def auraagent.Definition
	if opts.Persona != nil {
		def = *opts.Persona
	}
	clean := opts.Clean
	if clean == nil {
		clean = func(text string) string { return text }
	}
	id := clean(tools.EscapeDisplayText(card.ID))
	command := commandQuote + "aura workflow proposal show " + id + commandQuote
	notice := clean(def.FormatMessage(
		auraagent.MessageProposalTooLong,
		auraagent.IDPlaceholder, id,
		auraagent.CommandPlaceholder, command,
	))
	if card.Tainted {
		notice += "\n" + clean(def.Message(auraagent.MessageApprovalUntrustedInput))
	}
	return notice
}

func RenderProposalOutcomeLine(in *ProposalOutcomeLineInput) string {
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
	dateTime := clean(tools.EscapeDisplayText(FormatCardDateTime(in.At, in.Location)))
	switch in.Outcome {
	case CardOutcomeApproved:
		runID := clean(tools.EscapeDisplayText(in.RunID))
		return clean(def.FormatMessage(
			auraagent.MessageCardApprovedRun,
			auraagent.RunPlaceholder, runID,
			auraagent.DateTimePlaceholder, dateTime,
		))
	case CardOutcomeRejected:
		return clean(def.FormatMessage(auraagent.MessageCardRejected, auraagent.TimePlaceholder, dateTime))
	case CardOutcomeExpired:
		return clean(def.FormatMessage(auraagent.MessageCardExpired, auraagent.TimePlaceholder, dateTime))
	case CardOutcomeUndecided:
		return clean(def.FormatMessage(auraagent.MessageCardUndecided, auraagent.DateTimePlaceholder, dateTime))
	default:
		return clean(def.FormatMessage(auraagent.MessageCardCancelled, auraagent.TimePlaceholder, dateTime))
	}
}

func LongestProposalOutcomeLine(in *ProposalOutcomeLineInput, measure func(string) int) int {
	if in == nil || measure == nil {
		return 0
	}
	sample := *in
	sample.At = time.Date(2000, 12, 31, 23, 59, 0, 0, time.UTC)
	sample.RunID = sampleProposalRunID
	outcomes := []CardOutcome{
		CardOutcomeApproved,
		CardOutcomeRejected,
		CardOutcomeExpired,
		CardOutcomeCancelled,
		CardOutcomeUndecided,
	}
	longest := 0
	for _, outcome := range outcomes {
		sample.Outcome = outcome
		longest = max(longest, measure(RenderProposalOutcomeLine(&sample)))
	}
	return longest
}
