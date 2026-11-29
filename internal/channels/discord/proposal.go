package discord

import (
	"cmp"
	"context"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/server"
)

const proposalCommandQuote = "`"

func proposalContent(card *approval.ProposalCard, persona *auraagent.Definition) string {
	return approval.ProposalHeading(card, approval.CardOptions{Persona: persona, Clean: neutralizeMentions}) + "\n" + fenceBlock(card.Plan)
}

func (a *Adapter) OfferProposal(ctx context.Context, card approval.ProposalCard, decide approval.ProposalDecider) error {
	if decide == nil {
		return fault.New(ErrorCodeInvalidArgument, "proposal decider must not be nil")
	}
	owners := a.owners.OwnerExternalIDs(principal.ChannelDiscord)
	if len(owners) == 0 {
		return approvalUnavailable("owner has no discord identity")
	}
	token, err := a.tokenRef.Resolve()
	if err != nil {
		return approvalUnavailable("bot token is unavailable")
	}
	dmChannel, err := a.ownerDMChannel(ctx, token, owners[0])
	if err != nil {
		return approvalUnavailable("owner dm channel is unavailable")
	}
	definition := a.cardPersona(card.AgentID)
	content := proposalContent(&card, &definition)
	longest := approval.LongestProposalOutcomeLine(&approval.ProposalOutcomeLineInput{
		Persona:  &definition,
		Location: a.ownerLoc,
		Clean:    neutralizeMentions,
	}, utf8.RuneCountInString)
	if utf8.RuneCountInString(content)+1+longest > discordMessageLimit {
		notice := approval.ProposalTooLongNotice(&card, proposalCommandQuote, approval.CardOptions{Persona: &definition, Clean: neutralizeMentions})
		if err := sendText(ctx, a.httpClient, a.restBase, token, dmChannel, notice); err != nil {
			return approvalUnavailable("proposal notice delivery failed")
		}
		return nil
	}
	expiresAt := time.Now().Add(cmp.Or(a.proposalTTL, approval.ProposalCardTTL))
	binding := approvalBinding{
		principal: principal.Namespaced(principal.ChannelDiscord, owners[0]),
		class:     principal.ClassOwner,
		persona:   definition.ID,
		actor:     owners[0],
		channelID: dmChannel,
	}
	tokenID, pending, err := a.approvals.Issue(binding.shared(), expiresAt)
	if err != nil {
		return approvalUnavailable("approval token mint failed")
	}
	cardID, err := a.postApprovalCard(ctx, &cardPostRequest{
		token:     token,
		channelID: dmChannel,
		content:   content,
		tokenID:   tokenID,
		pending:   pending,
		buttons:   approval.RenderButtons(&definition, 0),
	})
	if err != nil {
		a.approvals.Drop(tokenID, pending)
		return approvalUnavailable("proposal card delivery failed")
	}
	go a.awaitProposal(ctx, &openedCard{
		token:   token,
		tokenID: tokenID,
		pending: pending,
		ref:     cardRef{channel: dmChannel, message: cardID},
		content: content,
		persona: definition,
	}, card.ID, decide)
	return nil
}

func (a *Adapter) awaitProposal(ctx context.Context, card *openedCard, proposalID string, decide approval.ProposalDecider) {
	if a.proposalSettled != nil {
		defer a.proposalSettled()
	}
	outcome, timedOut, err := a.approvals.Await(ctx, card.tokenID, card.pending)
	if err != nil && server.IsShutdown(ctx) {
		return
	}
	notify := context.WithoutCancel(ctx)
	if timedOut || errors.Is(err, context.DeadlineExceeded) {
		a.finishProposalCard(notify, card, approval.CardOutcomeExpired, "")
		return
	}
	if err != nil {
		a.finishProposalCard(notify, card, approval.CardOutcomeCancelled, "")
		return
	}
	decision, decideErr := decide(ctx, outcome.Accepted)
	if decideErr != nil {
		if server.IsShutdown(ctx) {
			return
		}
		a.finishProposalCard(notify, card, approval.CardOutcomeUndecided, "")
		a.postNotice(notify, card.token, card.ref.channel, "proposal "+proposalID+" could not be decided: "+decideErr.Error())
		return
	}
	if decision.Approved {
		a.finishProposalCard(notify, card, approval.CardOutcomeApproved, decision.RunID)
		return
	}
	a.finishProposalCard(notify, card, approval.CardOutcomeRejected, "")
}

func (a *Adapter) finishProposalCard(ctx context.Context, card *openedCard, outcome approval.CardOutcome, runID string) {
	line := approval.RenderProposalOutcomeLine(&approval.ProposalOutcomeLineInput{
		Persona:  &card.persona,
		Outcome:  outcome,
		RunID:    runID,
		At:       a.clockNow(),
		Location: a.ownerLoc,
		Clean:    neutralizeMentions,
	})
	a.finishCard(ctx, card, line)
}
