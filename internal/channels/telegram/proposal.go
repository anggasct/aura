package telegram

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/server"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

const entityPre = "pre"

type proposalFlow struct {
	card       openedCard
	proposalID string
	decide     approval.ProposalDecider
}

func proposalCardText(card *approval.ProposalCard, persona *auraagent.Definition) (string, []messageEntity) {
	head := approval.ProposalHeading(card, approval.CardOptions{Persona: persona}) + "\n"
	return head + card.Plan, []messageEntity{{Type: entityPre, Offset: utf16Len(head), Length: utf16Len(card.Plan)}}
}

func (a *Adapter) OfferProposal(ctx context.Context, card approval.ProposalCard, decide approval.ProposalDecider) error {
	if decide == nil {
		return fault.New(ErrorCodeInvalidArgument, "proposal decider must not be nil")
	}
	ownerChat, ok := a.ownerChatID()
	if !ok {
		return approvalUnavailable("owner has no telegram identity")
	}
	token, ok := a.botToken()
	if !ok {
		return approvalUnavailable("bot token is unavailable")
	}
	dest := destination{chatID: ownerChat}
	definition := a.cardPersona(card.AgentID)
	text, entities := proposalCardText(&card, &definition)
	longest := approval.LongestProposalOutcomeLine(&approval.ProposalOutcomeLineInput{
		Persona:  &definition,
		Location: a.ownerLoc,
	}, utf16Len)
	if utf16Len(text)+1+longest > messageLimit {
		notice := approval.ProposalTooLongNotice(&card, "", approval.CardOptions{Persona: &definition})
		if err := sendPlainText(ctx, a.bot, token, dest, notice); err != nil {
			return approvalUnavailable("proposal notice delivery failed")
		}
		return nil
	}
	actor := strconv.FormatInt(ownerChat, 10)
	expiresAt := time.Now().Add(a.proposalTTL)
	binding := approval.Binding{
		Principal: principal.Namespaced(principal.ChannelTelegram, actor),
		Class:     principal.ClassOwner,
		Persona:   definition.ID,
		Actor:     actor,
		Scope:     scopeOf(dest),
	}
	opened, err := a.openCard(ctx, token, &cardRequest{
		binding:   &binding,
		dest:      dest,
		text:      text,
		entities:  entities,
		buttons:   approval.RenderButtons(&definition, 0),
		persona:   definition,
		expiresAt: expiresAt,
	})
	if errors.Is(err, runtimechannelhost.ErrDeliveryAmbiguous) {
		return err
	}
	if err != nil {
		return approvalUnavailable("proposal card delivery failed")
	}
	go a.settleProposal(ctx, token, &proposalFlow{card: opened, proposalID: card.ID, decide: decide})
	return nil
}

func (a *Adapter) settleProposal(ctx context.Context, token string, flow *proposalFlow) {
	outcome, timedOut, err := a.approvals.Await(ctx, flow.card.tokenID, flow.card.pending)
	if err != nil && server.IsShutdown(ctx) {
		return
	}
	notify := context.WithoutCancel(ctx)
	if timedOut || errors.Is(err, context.DeadlineExceeded) {
		a.finishProposalCard(notify, token, &flow.card, approval.CardOutcomeExpired, "")
		return
	}
	if err != nil {
		a.finishProposalCard(notify, token, &flow.card, approval.CardOutcomeCancelled, "")
		return
	}
	decision, decideErr := flow.decide(ctx, outcome.Accepted)
	if decideErr != nil {
		if server.IsShutdown(ctx) && errors.Is(decideErr, context.Canceled) {
			return
		}
		a.finishProposalCard(notify, token, &flow.card, approval.CardOutcomeUndecided, "")
		a.postNotice(notify, flow.card.dest, "proposal "+flow.proposalID+" could not be decided: "+decideErr.Error())
		return
	}
	if decision.Approved {
		a.finishProposalCard(notify, token, &flow.card, approval.CardOutcomeApproved, decision.RunID)
		return
	}
	a.finishProposalCard(notify, token, &flow.card, approval.CardOutcomeRejected, "")
}

func (a *Adapter) finishProposalCard(ctx context.Context, token string, card *openedCard, outcome approval.CardOutcome, runID string) {
	line := approval.RenderProposalOutcomeLine(&approval.ProposalOutcomeLineInput{
		Persona:  &card.persona,
		Outcome:  outcome,
		RunID:    runID,
		At:       time.Now(),
		Location: a.ownerLoc,
	})
	a.finishCard(ctx, token, card, line)
}
