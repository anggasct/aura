package approval

import (
	"context"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type Channel interface {
	HoldsApprovalTarget(sessionID string) bool
	Decide(ctx context.Context, prompt *Prompt) (bool, error)
}

type FullViewChannel interface {
	ApprovalFullViewLimit(sessionID string) int
}

func Decider(channels []Channel) toolbroker.ApprovalDecider {
	if len(channels) == 0 {
		return nil
	}
	return func(ctx context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
		if prompt == nil {
			return false, fault.New(ErrorCodeInvalidArgument, "approval prompt must not be nil")
		}
		for _, channel := range channels {
			if !channel.HoldsApprovalTarget(prompt.SessionID) {
				continue
			}
			return channel.Decide(ctx, &Prompt{
				ToolName:             prompt.ToolName,
				ToolVersion:          prompt.ToolVersion,
				SessionID:            prompt.SessionID,
				TurnID:               prompt.TurnID,
				PrincipalID:          prompt.PrincipalID,
				Arguments:            prompt.Arguments,
				ArgumentsDigest:      prompt.ArgumentsDigest,
				PreviewDigest:        prompt.PreviewDigest,
				FullArguments:        prompt.FullArguments,
				FullViewRequired:     prompt.FullViewRequired,
				Network:              prompt.Network,
				Timeout:              prompt.Timeout,
				MaxOutputBytes:       prompt.MaxOutputBytes,
				PolicyVersion:        prompt.PolicyVersion,
				ReasonCode:           prompt.ReasonCode,
				TaintSource:          prompt.TaintSource,
				ExpiresAt:            prompt.ExpiresAt,
				StandingGrantAllowed: prompt.StandingGrantAllowed,
				ScopedGrantKey:       prompt.ScopedGrantKey,
				ScopedGrantLabel:     prompt.ScopedGrantLabel,
				Delegation:           prompt.Delegation.Clone(),
				ReviewerAssessment:   FromToolBrokerAssessment(prompt.ReviewerAssessment),
				Ask:                  prompt.Ask.Clone(),
			})
		}
		return false, nil
	}
}

func FullViewLimit(channels []Channel) func(sessionID string) int {
	if len(channels) == 0 {
		return nil
	}
	return func(sessionID string) int {
		for _, channel := range channels {
			if !channel.HoldsApprovalTarget(sessionID) {
				continue
			}
			if fvc, ok := channel.(FullViewChannel); ok {
				return fvc.ApprovalFullViewLimit(sessionID)
			}
			return 0
		}
		return 0
	}
}

func Reachable(channels []Channel) func(sessionID string) bool {
	if len(channels) == 0 {
		return nil
	}
	return func(sessionID string) bool {
		for _, channel := range channels {
			if channel.HoldsApprovalTarget(sessionID) {
				return true
			}
		}
		return false
	}
}
