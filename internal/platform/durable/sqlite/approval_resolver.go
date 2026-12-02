package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

type ApprovalResolver struct {
	db             *sql.DB
	store          *ApprovalCardStore
	rt             durable.Runtime
	clock          durable.Clock
	standingGrants durable.ApprovalStandingGrantRecorder
	scopedGrants   durable.ApprovalScopedGrantRecorder
	closer         durable.ApprovalCardCloser
}

func NewApprovalResolver(
	db *sql.DB,
	rt durable.Runtime,
	clock durable.Clock,
	standingGrants durable.ApprovalStandingGrantRecorder,
	scopedGrants durable.ApprovalScopedGrantRecorder,
	closer durable.ApprovalCardCloser,
) *ApprovalResolver {
	if clock == nil {
		clock = durable.RealClock()
	}
	return &ApprovalResolver{
		db:             db,
		store:          NewApprovalCardStore(db),
		rt:             rt,
		clock:          clock,
		standingGrants: standingGrants,
		scopedGrants:   scopedGrants,
		closer:         closer,
	}
}

func (r *ApprovalResolver) Store() *ApprovalCardStore {
	if r == nil {
		return nil
	}
	return r.store
}

func (r *ApprovalResolver) Resolve(ctx context.Context, req *durable.ResolveApprovalCardRequest) (durable.ResolveApprovalCardResult, error) {
	if r == nil || r.db == nil || r.rt == nil {
		return durable.ResolveApprovalCardResult{}, invalidArgument("approval resolver is not configured")
	}
	if req == nil || req.TokenID == "" {
		return durable.ResolveApprovalCardResult{}, fault.New(ErrorCodeApprovalNotFound, "approval token is required")
	}

	var result durable.ResolveApprovalCardResult
	var terminalErr error
	txErr := dbsqlite.RunInTx(ctx, r.db, func(txCtx context.Context) error {
		card, found, err := r.store.GetCardByToken(txCtx, req.TokenID)
		if err != nil {
			return err
		}
		if !found {
			return fault.New(ErrorCodeApprovalNotFound, "approval card not found")
		}
		if req.CheckChannelAuth {
			if card.Channel != req.Channel ||
				card.AccountName != req.AccountName ||
				card.OwnerActor != req.Actor ||
				card.ScopeA != req.Scope[0] ||
				card.ScopeB != req.Scope[1] {
				return fault.New(ErrorCodeApprovalDenied, "approval action denied")
			}
		}
		if req.CheckDigest {
			if req.ArgumentsDigest != card.ArgumentsDigest || req.PreviewDigest != card.PreviewDigest {
				return fault.New(ErrorCodeApprovalDigestMismatch, "approval digest mismatch")
			}
		}

		switch card.State {
		case durable.ApprovalCardStateResolved:
			return fault.New(ErrorCodeApprovalConsumed, "approval was already resolved")
		case durable.ApprovalCardStateExpired:
			return fault.New(ErrorCodeApprovalExpired, "approval has expired")
		case durable.ApprovalCardStateCancelled:
			return fault.New(ErrorCodeRunTerminal, "approval request was cancelled")
		}

		now := r.clock.Now().UTC()
		if !now.Before(card.ExpiresAt) {
			if err := r.markCardTerminalTx(txCtx, card, req.DeliveryMessageID, durable.ApprovalCardStateExpired, now); err != nil {
				return err
			}
			terminalErr = fault.New(ErrorCodeApprovalExpired, "approval has expired")
			return nil
		}

		var runState string
		var cancelRequested int
		err = dbsqlite.Conn(txCtx, r.db).QueryRowContext(txCtx,
			`SELECT state, cancel_requested FROM durable_run WHERE key = ?`, card.RunKey).
			Scan(&runState, &cancelRequested)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (durable.RunState(runState) != durable.RunRunning || cancelRequested != 0)) {
			if markErr := r.markCardTerminalTx(txCtx, card, req.DeliveryMessageID, durable.ApprovalCardStateCancelled, now); markErr != nil {
				return markErr
			}
			terminalErr = fault.New(ErrorCodeRunTerminal, "approval run is no longer active")
			return nil
		}
		if err != nil {
			return fmt.Errorf("read durable_run for approval: %w", err)
		}

		var waitOutcome string
		err = dbsqlite.Conn(txCtx, r.db).QueryRowContext(txCtx,
			`SELECT outcome FROM durable_wait WHERE run_key = ? AND name = ? AND seq = 0`,
			card.RunKey, card.SignalName).Scan(&waitOutcome)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read durable_wait for approval: %w", err)
		}
		if err == nil {
			switch waitOutcome {
			case waitTimedOut:
				if markErr := r.markCardTerminalTx(txCtx, card, req.DeliveryMessageID, durable.ApprovalCardStateExpired, now); markErr != nil {
					return markErr
				}
				terminalErr = fault.New(ErrorCodeApprovalExpired, "approval wait has timed out")
				return nil
			case waitSignalled:
				return fault.New(ErrorCodeApprovalConsumed, "approval wait was already signalled")
			}
		}

		decision, degraded, err := r.applyActionTx(txCtx, card, req, now)
		if err != nil {
			return err
		}

		resolvedBy := req.ResolvedBy
		if resolvedBy == "" {
			resolvedBy = req.Actor
		}
		scrubbed := durable.ScrubbedApprovalCardText(
			card.ToolName, card.ToolVersion, durable.ApprovalCardStateResolved, decision,
			card.ArgumentsDigest, card.PreviewDigest,
		)
		res, err := dbsqlite.Conn(txCtx, r.db).ExecContext(txCtx, `
			UPDATE durable_approval_card
			SET state = 'resolved',
			    decision = ?,
			    resolved_by = ?,
			    resolved_at = ?,
			    delivery_message_id = COALESCE(NULLIF(delivery_message_id, ''), ?),
			    delivery_closed = CASE WHEN COALESCE(NULLIF(delivery_message_id, ''), ?) = '' THEN 1 ELSE 0 END,
			    card_text = CASE WHEN COALESCE(NULLIF(delivery_message_id, ''), ?) = '' THEN ? ELSE card_text END,
			    card_entities_json = CASE WHEN COALESCE(NULLIF(delivery_message_id, ''), ?) = '' THEN '' ELSE card_entities_json END,
			    full_arguments_text = NULL
			WHERE token_id = ? AND state IN ('opening', 'pending')`,
			decision, resolvedBy, now.Format(time.RFC3339Nano),
			req.DeliveryMessageID, req.DeliveryMessageID, req.DeliveryMessageID, scrubbed, req.DeliveryMessageID, card.TokenID)
		if err != nil {
			return fmt.Errorf("update resolved approval card: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("resolved approval card rows affected: %w", err)
		}
		if affected == 0 {
			return fault.New(ErrorCodeApprovalConsumed, "approval was already resolved")
		}

		decisionPayload := durable.ApprovalDecisionPayload{
			Decision:        decision,
			ArgumentsDigest: card.ArgumentsDigest,
			PreviewDigest:   card.PreviewDigest,
			ResolvedBy:      resolvedBy,
			ResolvedAt:      now,
		}
		payload, err := decisionPayload.Encode()
		if err != nil {
			return fmt.Errorf("encode approval decision payload: %w", err)
		}
		if err := r.rt.ResolveApproval(txCtx, durable.ResolveApprovalRequest{
			ApprovalID: card.ApprovalID,
			Payload:    payload,
		}); err != nil {
			return err
		}

		resolvedCard := *card
		resolvedCard.State = durable.ApprovalCardStateResolved
		resolvedCard.Decision = decision
		resolvedCard.ResolvedBy = resolvedBy
		resolvedCard.ResolvedAt = now
		resolvedCard.FullArgumentsText = nil
		if resolvedCard.DeliveryMessageID == "" && req.DeliveryMessageID != "" {
			resolvedCard.DeliveryMessageID = req.DeliveryMessageID
		}
		resolvedCard.DeliveryClosed = resolvedCard.DeliveryMessageID == ""
		if resolvedCard.DeliveryClosed {
			resolvedCard.CardText = scrubbed
			resolvedCard.CardEntitiesJSON = ""
		}

		result = durable.ResolveApprovalCardResult{
			Card:       &resolvedCard,
			Decision:   decision,
			ResolvedAt: now,
			Degraded:   degraded,
		}

		if r.closer != nil && resolvedCard.DeliveryMessageID != "" {
			cardCopy := resolvedCard
			dbsqlite.AfterCommit(txCtx, r.db, func() {
				notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
				defer cancel()
				if closeErr := r.closer.CloseCard(notifyCtx, &cardCopy); closeErr == nil {
					_ = r.store.MarkDeliveryClosed(notifyCtx, cardCopy.TokenID)
				}
			})
		}
		return nil
	})
	if txErr != nil {
		return durable.ResolveApprovalCardResult{}, txErr
	}
	if terminalErr != nil {
		return durable.ResolveApprovalCardResult{}, terminalErr
	}
	return result, nil
}

func (r *ApprovalResolver) applyActionTx(txCtx context.Context, card *durable.ApprovalCard, req *durable.ResolveApprovalCardRequest, now time.Time) (decision string, degraded bool, err error) {
	switch req.Action {
	case durable.ApprovalActionApprove:
		return durable.ApprovalDecisionApproved, false, nil
	case durable.ApprovalActionReject:
		return durable.ApprovalDecisionRejected, false, nil
	case durable.ApprovalActionAllowScoped:
		if card.ScopedGrantKey == "" || !approval.OffersScopedReason(card.ReasonCode) || r.scopedGrants == nil {
			return "", false, fault.New(ErrorCodeApprovalDenied, "scoped grant is not allowed for this approval")
		}
		if !r.recordScopedGrant(txCtx, card) {
			return durable.ApprovalDecisionApproved, true, nil
		}
		return durable.ApprovalDecisionAllowedScoped, false, nil
	case durable.ApprovalActionAllowStanding:
		if !card.StandingAllowed || card.StandingTTL <= 0 || r.standingGrants == nil {
			return "", false, fault.New(ErrorCodeApprovalDenied, "standing grant is not allowed for this approval")
		}
		ownerID := req.ResolvedBy
		if ownerID == "" {
			ownerID = req.Actor
		}
		if err := r.standingGrants.RecordStandingGrant(txCtx, &durable.StandingGrantRecordRequest{
			SessionID:  card.SessionID,
			AgentID:    card.PersonaID,
			ToolName:   card.ToolName,
			Principal:  card.Requester,
			OwnerID:    ownerID,
			TTL:        card.StandingTTL,
			ExpiresAt:  now.Add(card.StandingTTL),
			ReasonCode: card.ReasonCode,
		}); err != nil {
			return "", false, err
		}
		return durable.ApprovalDecisionAllowedFor, false, nil
	default:
		return "", false, fault.New(ErrorCodeApprovalDenied, "unsupported approval action")
	}
}

func (r *ApprovalResolver) recordScopedGrant(txCtx context.Context, card *durable.ApprovalCard) bool {
	return dbsqlite.RunInSavepoint(txCtx, r.db, func(spCtx context.Context) error {
		return r.scopedGrants.RecordScopedGrant(spCtx, durable.ScopedGrantRecordRequest{Card: card})
	}) == nil
}

func (r *ApprovalResolver) markCardTerminalTx(txCtx context.Context, card *durable.ApprovalCard, deliveryMessageID, state string, now time.Time) error {
	if card == nil {
		return invalidArgument("approval card must not be nil")
	}
	scrubbed := durable.ScrubbedApprovalCardText(
		card.ToolName, card.ToolVersion, state, card.Decision,
		card.ArgumentsDigest, card.PreviewDigest,
	)
	_, err := dbsqlite.Conn(txCtx, r.db).ExecContext(txCtx, `
		UPDATE durable_approval_card
		SET state = ?,
		    resolved_at = ?,
		    full_arguments_text = NULL,
		    delivery_message_id = COALESCE(NULLIF(delivery_message_id, ''), ?),
		    delivery_closed = CASE WHEN COALESCE(NULLIF(delivery_message_id, ''), ?) = '' THEN 1 ELSE delivery_closed END,
		    card_text = CASE WHEN COALESCE(NULLIF(delivery_message_id, ''), ?) = '' OR delivery_closed = 1 THEN ? ELSE card_text END,
		    card_entities_json = CASE WHEN COALESCE(NULLIF(delivery_message_id, ''), ?) = '' OR delivery_closed = 1 THEN '' ELSE card_entities_json END
		WHERE token_id = ? AND state IN ('opening', 'pending')`,
		state, now.Format(time.RFC3339Nano),
		deliveryMessageID, deliveryMessageID, deliveryMessageID, scrubbed, deliveryMessageID, card.TokenID)
	if err != nil {
		return fmt.Errorf("mark approval card %s: %w", state, err)
	}
	return nil
}
