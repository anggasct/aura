package access

import (
	"context"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/approval"
)

type Settings struct {
	ApprovalTimeout  time.Duration
	StandingGrantTTL time.Duration
	Grants           approval.StandingGrantRecorder
	ScopedGrants     approval.ScopedGrantRecorder
	Pairing          PairingService
	Budgets          BudgetGate
	Erasure          PrincipalEraser
	Handoffs         HandoffGate
	HandoffMessages  HandoffMessageStore
	Bots             BotGate
	Evals            EvalGate
	Denied           func(ctx context.Context, reason string)
	ApprovalRouted   func(ctx context.Context, result string)
}
