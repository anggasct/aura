package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

type ApprovalResolverOptions struct {
	DB                          *sql.DB
	Runtime                     durable.Runtime
	Clock                       durable.Clock
	StandingGrants              durable.ApprovalStandingGrantRecorder
	ScopedGrants                durable.ApprovalScopedGrantRecorder
	Closer                      durable.ApprovalCardCloser
	UnlockVerifier              durable.ApprovalUnlockVerifier
	SettlementHook              durable.ApprovalSettlementHook
	RequireBiometricForPurchase *bool
}

type ApprovalResolver struct {
	db                          *sql.DB
	store                       *ApprovalCardStore
	rt                          durable.Runtime
	clock                       durable.Clock
	standingGrants              durable.ApprovalStandingGrantRecorder
	scopedGrants                durable.ApprovalScopedGrantRecorder
	closer                      durable.ApprovalCardCloser
	unlockVerifier              durable.ApprovalUnlockVerifier
	settlementHook              durable.ApprovalSettlementHook
	requireBiometricForPurchase bool
}

func NewApprovalResolver(
	db *sql.DB,
	rt durable.Runtime,
	clock durable.Clock,
	standingGrants durable.ApprovalStandingGrantRecorder,
	scopedGrants durable.ApprovalScopedGrantRecorder,
	closer durable.ApprovalCardCloser,
) *ApprovalResolver {
	return NewApprovalResolverWithOptions(&ApprovalResolverOptions{
		DB:             db,
		Runtime:        rt,
		Clock:          clock,
		StandingGrants: standingGrants,
		ScopedGrants:   scopedGrants,
		Closer:         closer,
	})
}

func NewApprovalResolverWithOptions(opts *ApprovalResolverOptions) *ApprovalResolver {
	if opts == nil {
		return &ApprovalResolver{clock: durable.RealClock(), requireBiometricForPurchase: true}
	}
	clock := opts.Clock
	if clock == nil {
		clock = durable.RealClock()
	}
	requireBiometric := true
	if opts.RequireBiometricForPurchase != nil {
		requireBiometric = *opts.RequireBiometricForPurchase
	}
	return &ApprovalResolver{
		db:                          opts.DB,
		store:                       NewApprovalCardStore(opts.DB),
		rt:                          opts.Runtime,
		clock:                       clock,
		standingGrants:              opts.StandingGrants,
		scopedGrants:                opts.ScopedGrants,
		closer:                      opts.Closer,
		unlockVerifier:              opts.UnlockVerifier,
		settlementHook:              opts.SettlementHook,
		requireBiometricForPurchase: requireBiometric,
	}
}

func (r *ApprovalResolver) Store() *ApprovalCardStore {
	if r == nil {
		return nil
	}
	return r.store
}

func (r *ApprovalResolver) Resolve(ctx context.Context, req *durable.ResolveApprovalCardRequest) (durable.ResolveApprovalCardResult, error) {
	if r == nil || r.db == nil {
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
			ok, authErr := r.checkChannelAuthTx(txCtx, card, req)
			if authErr != nil {
				return authErr
			}
			if !ok {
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
			if err := r.markCardTerminalTx(ctx, txCtx, card, req.DeliveryMessageID, durable.ApprovalCardStateExpired, now); err != nil {
				return err
			}
			terminalErr = fault.New(ErrorCodeApprovalExpired, "approval has expired")
			return nil
		}

		isTurnBound := card.EffectiveKind() == durable.ApprovalKindTurn || (card.EffectiveKind() == durable.ApprovalKindPurchase && card.RunKey != "")
		if isTurnBound {
			if r.rt == nil {
				return invalidArgument("approval resolver runtime is not configured")
			}
			var runState string
			var cancelRequested int
			err = dbsqlite.Conn(txCtx, r.db).QueryRowContext(txCtx,
				`SELECT state, cancel_requested FROM durable_run WHERE key = ?`, card.RunKey).
				Scan(&runState, &cancelRequested)
			if errors.Is(err, sql.ErrNoRows) || (err == nil && (durable.RunState(runState) != durable.RunRunning || cancelRequested != 0)) {
				if markErr := r.markCardTerminalTx(ctx, txCtx, card, req.DeliveryMessageID, durable.ApprovalCardStateCancelled, now); markErr != nil {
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
					if markErr := r.markCardTerminalTx(ctx, txCtx, card, req.DeliveryMessageID, durable.ApprovalCardStateExpired, now); markErr != nil {
						return markErr
					}
					terminalErr = fault.New(ErrorCodeApprovalExpired, "approval wait has timed out")
					return nil
				case waitSignalled:
					return fault.New(ErrorCodeApprovalConsumed, "approval wait was already signalled")
				}
			}
		}

		if card.EffectiveKind() == durable.ApprovalKindPurchase && req.Action != durable.ApprovalActionReject {
			if req.Action != durable.ApprovalActionApprove {
				return fault.New(ErrorCodeApprovalDenied, "purchase approvals cannot create standing or scoped grants")
			}
			if r.requireBiometricForPurchase {
				if req.Channel != durable.ApprovalChannelApp {
					return fault.New(ErrorCodePurchaseBiometricRequired, "biometric approval in the Aura app is required for purchases")
				}
				if r.unlockVerifier == nil || req.UnlockProof == nil {
					return fault.New(ErrorCodePurchaseBiometricRequired, "hardware biometric unlock proof is required for purchase approval")
				}
				if err := r.unlockVerifier.VerifyAndConsume(txCtx, &durable.ApprovalUnlockVerifyRequest{
					TokenID:         card.TokenID,
					DeviceID:        req.DeviceID,
					Action:          req.Action,
					ArgumentsDigest: card.ArgumentsDigest,
					PreviewDigest:   card.PreviewDigest,
					Proof:           req.UnlockProof,
				}); err != nil {
					return err
				}
			}
		} else if req.Channel == durable.ApprovalChannelApp && req.Action != durable.ApprovalActionReject && card.RequiresAppUnlock() {
			if r.unlockVerifier == nil || req.UnlockProof == nil {
				return fault.New(ErrorCodeUnlockProofInvalid, "hardware unlock proof is required for high-risk approval")
			}
			if err := r.unlockVerifier.VerifyAndConsume(txCtx, &durable.ApprovalUnlockVerifyRequest{
				TokenID:         card.TokenID,
				DeviceID:        req.DeviceID,
				Action:          req.Action,
				ArgumentsDigest: card.ArgumentsDigest,
				PreviewDigest:   card.PreviewDigest,
				Proof:           req.UnlockProof,
			}); err != nil {
				return err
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
		resolvedSurface := req.Channel
		if resolvedSurface == "" {
			resolvedSurface = card.Channel
		}
		hasUnclosed, err := r.store.HasUnclosedDeliveries(txCtx, card.TokenID)
		if err != nil {
			return err
		}
		effectiveMsgID := card.DeliveryMessageID
		if effectiveMsgID == "" {
			effectiveMsgID = req.DeliveryMessageID
		}
		needsClose := effectiveMsgID != "" || hasUnclosed || (r.closer != nil && (card.Channel == durable.ApprovalChannelApp || req.Channel == durable.ApprovalChannelApp))
		scrubbed := durable.ScrubbedApprovalCardText(
			card.ToolName, card.ToolVersion, durable.ApprovalCardStateResolved, decision,
			card.ArgumentsDigest, card.PreviewDigest,
		)
		var res sql.Result
		if needsClose {
			res, err = dbsqlite.Conn(txCtx, r.db).ExecContext(txCtx, `
				UPDATE durable_approval_card
				SET state = 'resolved',
				    decision = ?,
				    resolved_by = ?,
				    resolved_surface = ?,
				    resolved_device_label = ?,
				    resolved_at = ?,
				    delivery_message_id = COALESCE(NULLIF(delivery_message_id, ''), ?),
				    delivery_closed = 0,
				    full_arguments_text = NULL
				WHERE token_id = ? AND state IN ('opening', 'pending')`,
				decision, resolvedBy, resolvedSurface, req.DeviceLabel, now.Format(time.RFC3339Nano),
				req.DeliveryMessageID, card.TokenID)
		} else {
			res, err = dbsqlite.Conn(txCtx, r.db).ExecContext(txCtx, `
				UPDATE durable_approval_card
				SET state = 'resolved',
				    decision = ?,
				    resolved_by = ?,
				    resolved_surface = ?,
				    resolved_device_label = ?,
				    resolved_at = ?,
				    delivery_message_id = COALESCE(NULLIF(delivery_message_id, ''), ?),
				    delivery_closed = 1,
				    card_text = ?,
				    card_entities_json = '',
				    full_arguments_text = NULL
				WHERE token_id = ? AND state IN ('opening', 'pending')`,
				decision, resolvedBy, resolvedSurface, req.DeviceLabel, now.Format(time.RFC3339Nano),
				req.DeliveryMessageID, scrubbed, card.TokenID)
		}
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

		resolvedCard := *card
		resolvedCard.State = durable.ApprovalCardStateResolved
		resolvedCard.Decision = decision
		resolvedCard.ResolvedBy = resolvedBy
		resolvedCard.ResolvedSurface = resolvedSurface
		resolvedCard.ResolvedDeviceLabel = req.DeviceLabel
		resolvedCard.ResolvedAt = now
		resolvedCard.FullArgumentsText = nil
		if resolvedCard.DeliveryMessageID == "" && req.DeliveryMessageID != "" {
			resolvedCard.DeliveryMessageID = req.DeliveryMessageID
		}
		resolvedCard.DeliveryClosed = !needsClose
		if resolvedCard.DeliveryClosed {
			resolvedCard.CardText = scrubbed
			resolvedCard.CardEntitiesJSON = ""
		}

		if isTurnBound {
			note := strings.TrimSpace(req.Note)
			if len(note) > 1000 {
				note = note[:1000]
			}
			decisionPayload := durable.ApprovalDecisionPayload{
				Decision:        decision,
				ArgumentsDigest: card.ArgumentsDigest,
				PreviewDigest:   card.PreviewDigest,
				ResolvedBy:      resolvedBy,
				ResolvedAt:      now,
				Note:            note,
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
		} else if r.settlementHook != nil {
			if err := r.settlementHook.OnResolved(txCtx, &resolvedCard, decision); err != nil {
				return err
			}
		}

		result = durable.ResolveApprovalCardResult{
			Card:       &resolvedCard,
			Decision:   decision,
			ResolvedAt: now,
			Degraded:   degraded,
		}

		if r.closer != nil && needsClose {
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

func (r *ApprovalResolver) ExpireOrCancel(ctx context.Context, tokenID, state string, now time.Time) (bool, *durable.ApprovalCard, error) {
	if r == nil || r.db == nil {
		return false, nil, invalidArgument("approval resolver is not configured")
	}
	if state != durable.ApprovalCardStateExpired && state != durable.ApprovalCardStateCancelled {
		return false, nil, invalidArgument("terminal transition state must be expired or cancelled")
	}
	if now.IsZero() {
		now = r.clock.Now().UTC()
	}
	var transitioned bool
	var out *durable.ApprovalCard
	err := dbsqlite.RunInTx(ctx, r.db, func(txCtx context.Context) error {
		card, found, getErr := r.store.GetCardByToken(txCtx, tokenID)
		if getErr != nil {
			return getErr
		}
		if !found {
			return nil
		}
		if card.State != durable.ApprovalCardStateOpening && card.State != durable.ApprovalCardStatePending {
			out = card
			return nil
		}
		if markErr := r.markCardTerminalTx(ctx, txCtx, card, "", state, now); markErr != nil {
			return markErr
		}
		transitioned = true
		loaded, found, loadErr := r.store.GetCardByToken(txCtx, tokenID)
		if loadErr != nil {
			return loadErr
		}
		if found {
			out = loaded
		}
		return nil
	})
	if err != nil {
		return false, nil, err
	}
	return transitioned, out, nil
}

func (r *ApprovalResolver) checkChannelAuthTx(txCtx context.Context, card *durable.ApprovalCard, req *durable.ResolveApprovalCardRequest) (bool, error) {
	matched, err := r.store.hasAuthorizedDelivery(txCtx, card.TokenID, req.Channel, req.AccountName, req.Actor, req.Scope[0], req.Scope[1])
	if err != nil {
		return false, err
	}
	if matched {
		return true, nil
	}
	return card.Channel == req.Channel &&
		card.AccountName == req.AccountName &&
		card.OwnerActor == req.Actor &&
		card.ScopeA == req.Scope[0] &&
		card.ScopeB == req.Scope[1], nil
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
		if !card.StandingAllowed || card.StandingTTL <= 0 || card.RequesterClass != string(principal.ClassTrusted) || r.standingGrants == nil {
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

func (r *ApprovalResolver) markCardTerminalTx(outerCtx, txCtx context.Context, card *durable.ApprovalCard, deliveryMessageID, state string, now time.Time) error {
	if card == nil {
		return invalidArgument("approval card must not be nil")
	}
	hasUnclosed, err := r.store.HasUnclosedDeliveries(txCtx, card.TokenID)
	if err != nil {
		return err
	}
	effectiveMsgID := card.DeliveryMessageID
	if effectiveMsgID == "" {
		effectiveMsgID = deliveryMessageID
	}
	needsClose := effectiveMsgID != "" || hasUnclosed || (r.closer != nil && card.Channel == durable.ApprovalChannelApp)
	scrubbed := durable.ScrubbedApprovalCardText(
		card.ToolName, card.ToolVersion, state, card.Decision,
		card.ArgumentsDigest, card.PreviewDigest,
	)
	if needsClose {
		_, err = dbsqlite.Conn(txCtx, r.db).ExecContext(txCtx, `
			UPDATE durable_approval_card
			SET state = ?,
			    resolved_at = ?,
			    full_arguments_text = NULL,
			    delivery_message_id = COALESCE(NULLIF(delivery_message_id, ''), ?),
			    delivery_closed = 0
			WHERE token_id = ? AND state IN ('opening', 'pending')`,
			state, now.Format(time.RFC3339Nano), deliveryMessageID, card.TokenID)
	} else {
		_, err = dbsqlite.Conn(txCtx, r.db).ExecContext(txCtx, `
			UPDATE durable_approval_card
			SET state = ?,
			    resolved_at = ?,
			    full_arguments_text = NULL,
			    delivery_message_id = COALESCE(NULLIF(delivery_message_id, ''), ?),
			    delivery_closed = 1,
			    card_text = ?,
			    card_entities_json = ''
			WHERE token_id = ? AND state IN ('opening', 'pending')`,
			state, now.Format(time.RFC3339Nano), deliveryMessageID, scrubbed, card.TokenID)
	}
	if err != nil {
		return fmt.Errorf("mark approval card %s: %w", state, err)
	}
	updated := *card
	updated.State = state
	updated.ResolvedAt = now
	updated.FullArgumentsText = nil
	if updated.DeliveryMessageID == "" && deliveryMessageID != "" {
		updated.DeliveryMessageID = deliveryMessageID
	}
	updated.DeliveryClosed = !needsClose
	if card.EffectiveKind() != durable.ApprovalKindTurn && r.settlementHook != nil {
		if err := r.settlementHook.OnTerminal(txCtx, &updated, state); err != nil {
			return err
		}
	}
	if r.closer != nil && needsClose {
		cardCopy := updated
		dbsqlite.AfterCommit(txCtx, r.db, func() {
			notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(outerCtx), 10*time.Second)
			defer cancel()
			if closeErr := r.closer.CloseCard(notifyCtx, &cardCopy); closeErr == nil {
				_ = r.store.MarkDeliveryClosed(notifyCtx, cardCopy.TokenID)
			}
		})
	}
	return nil
}
