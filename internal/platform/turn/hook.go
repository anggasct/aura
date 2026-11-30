package turn

import "context"

type TurnHook interface {
	AfterTurn(ctx context.Context, req *TurnRequest, events []Event) error
}

type Outcome struct {
	TerminalKind string
	ErrorCode    ErrorCode
}

type OutcomeHook interface {
	AfterTurnOutcome(ctx context.Context, req *TurnRequest, outcome Outcome, events []Event) error
}
