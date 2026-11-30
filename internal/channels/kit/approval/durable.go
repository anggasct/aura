package approval

import (
	"crypto/rand"
	"encoding/base32"
	"strings"

	"github.com/anggasct/aura/internal/platform/durable"
)

const (
	DurableCallbackPrefix = "ad"
	ActionFullView        = "v"
	DurableTokenLength    = 26
	durableTokenBytes     = 16
	FullViewButtonLabel   = "Show full arguments"
)

var durableBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func NewDurableTokenID() (string, error) {
	var raw [durableTokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return strings.ToLower(durableBase32.EncodeToString(raw[:])), nil
}

func IsValidDurableTokenID(tokenID string) bool {
	if len(tokenID) != DurableTokenLength {
		return false
	}
	for i := range len(tokenID) {
		c := tokenID[i]
		if (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return false
		}
	}
	return true
}

func DurableCallbackData(tokenID, action string) string {
	return DurableCallbackPrefix + ":" + tokenID + ":" + action
}

func ParseDurableCallbackData(raw string) (tokenID, action string, ok bool) {
	parts := strings.Split(raw, ":")
	if len(parts) != 3 || parts[0] != DurableCallbackPrefix {
		return "", "", false
	}
	if !IsValidDurableTokenID(parts[1]) {
		return "", "", false
	}
	switch parts[2] {
	case ActionApprove, ActionReject, ActionStanding, ActionFullView:
		return parts[1], parts[2], true
	default:
		return "", "", false
	}
}

func DurableActionForCallback(action string, card *durable.ApprovalCard) (string, bool) {
	switch action {
	case ActionApprove:
		return durable.ApprovalActionApprove, true
	case ActionReject:
		return durable.ApprovalActionReject, true
	case ActionStanding:
		if card == nil {
			return "", false
		}
		if card.ScopedGrantKey != "" {
			return durable.ApprovalActionAllowScoped, true
		}
		if card.StandingAllowed {
			return durable.ApprovalActionAllowStanding, true
		}
		return "", false
	default:
		return "", false
	}
}

func DurableCardOutcome(state, decision string) CardOutcome {
	switch state {
	case durable.ApprovalCardStateResolved:
		switch decision {
		case durable.ApprovalDecisionApproved:
			return CardOutcomeApproved
		case durable.ApprovalDecisionAllowedFor:
			return CardOutcomeAllowedFor
		case durable.ApprovalDecisionAllowedScoped:
			return CardOutcomeAllowedScoped
		case durable.ApprovalDecisionRejected:
			return CardOutcomeRejected
		default:
			return CardOutcomeUndecided
		}
	case durable.ApprovalCardStateExpired:
		return CardOutcomeExpired
	case durable.ApprovalCardStateCancelled:
		return CardOutcomeCancelled
	default:
		return CardOutcomeUndecided
	}
}
