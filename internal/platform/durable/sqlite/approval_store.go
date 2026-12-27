package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

type ApprovalCardStore struct {
	db *sql.DB
}

func NewApprovalCardStore(db *sql.DB) *ApprovalCardStore {
	return &ApprovalCardStore{db: db}
}

const approvalCardColumns = `
	token_id, approval_id, kind, risk_class, fresh_approval, run_key, signal_name, session_id, turn_id,
	tool_name, tool_version, arguments_digest, preview_digest,
	requester_principal, requester_class, persona_id,
	channel, account_name, owner_actor, scope_a, scope_b,
	requester_dest_json, delivery_channel, delivery_message_id,
	delivery_closed, is_document, card_text, card_entities_json,
	full_arguments_text, reason_code, taint_source,
	standing_allowed, standing_ttl_ns, scoped_grant_key, scoped_grant_label,
	state, decision, resolved_by, resolved_surface, resolved_device_label,
	reviewer_assessment_json, purchase_payload_json, pairing_payload_json, ask_json, created_at, expires_at, resolved_at`

func scanApprovalCard(scanner interface{ Scan(dest ...any) error }) (*durable.ApprovalCard, error) {
	var c durable.ApprovalCard
	var freshApproval, deliveryClosed, isDocument, standingAllowed int
	var standingTTLNS int64
	var runKey, fullArgs sql.NullString
	var createdAt, expiresAt, resolvedAt string
	err := scanner.Scan(
		&c.TokenID, &c.ApprovalID, &c.Kind, &c.RiskClass, &freshApproval, &runKey, &c.SignalName, &c.SessionID, &c.TurnID,
		&c.ToolName, &c.ToolVersion, &c.ArgumentsDigest, &c.PreviewDigest,
		&c.Requester, &c.RequesterClass, &c.PersonaID,
		&c.Channel, &c.AccountName, &c.OwnerActor, &c.ScopeA, &c.ScopeB,
		&c.RequesterDestJSON, &c.DeliveryChannel, &c.DeliveryMessageID,
		&deliveryClosed, &isDocument, &c.CardText, &c.CardEntitiesJSON,
		&fullArgs, &c.ReasonCode, &c.TaintSource,
		&standingAllowed, &standingTTLNS, &c.ScopedGrantKey, &c.ScopedGrantLabel,
		&c.State, &c.Decision, &c.ResolvedBy, &c.ResolvedSurface, &c.ResolvedDeviceLabel,
		&c.ReviewerAssessmentJSON, &c.PurchasePayloadJSON, &c.PairingPayloadJSON, &c.AskJSON, &createdAt, &expiresAt, &resolvedAt,
	)
	if err != nil {
		return nil, err
	}
	if runKey.Valid {
		c.RunKey = runKey.String
	}
	c.FreshApproval = freshApproval != 0
	c.DeliveryClosed = deliveryClosed != 0
	c.IsDocument = isDocument != 0
	c.StandingAllowed = standingAllowed != 0
	c.StandingTTL = time.Duration(standingTTLNS)
	if fullArgs.Valid {
		v := fullArgs.String
		c.FullArgumentsText = &v
	}
	if createdAt != "" {
		parsed, pErr := time.Parse(time.RFC3339Nano, createdAt)
		if pErr != nil {
			return nil, fmt.Errorf("parse created_at: %w", pErr)
		}
		c.CreatedAt = parsed.UTC()
	}
	if expiresAt != "" {
		parsed, pErr := time.Parse(time.RFC3339Nano, expiresAt)
		if pErr != nil {
			return nil, fmt.Errorf("parse expires_at: %w", pErr)
		}
		c.ExpiresAt = parsed.UTC()
	}
	if resolvedAt != "" {
		parsed, pErr := time.Parse(time.RFC3339Nano, resolvedAt)
		if pErr != nil {
			return nil, fmt.Errorf("parse resolved_at: %w", pErr)
		}
		c.ResolvedAt = parsed.UTC()
	}
	return &c, nil
}

func (s *ApprovalCardStore) GetCardByToken(ctx context.Context, tokenID string) (*durable.ApprovalCard, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, invalidArgument("approval card store requires a database")
	}
	row := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+approvalCardColumns+` FROM durable_approval_card WHERE token_id = ?`, tokenID)
	card, err := scanApprovalCard(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read approval card by token: %w", err)
	}
	return card, true, nil
}

func (s *ApprovalCardStore) GetCardByApprovalID(ctx context.Context, approvalID string) (*durable.ApprovalCard, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, invalidArgument("approval card store requires a database")
	}
	row := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+approvalCardColumns+` FROM durable_approval_card WHERE approval_id = ?`, approvalID)
	card, err := scanApprovalCard(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read approval card by approval_id: %w", err)
	}
	return card, true, nil
}

func (s *ApprovalCardStore) CreateCard(ctx context.Context, card *durable.ApprovalCard) error {
	if s == nil || s.db == nil {
		return invalidArgument("approval card store requires a database")
	}
	if card == nil || card.TokenID == "" || card.ApprovalID == "" {
		return invalidArgument("approval card requires token_id and approval_id")
	}
	kind := card.EffectiveKind()
	switch kind {
	case durable.ApprovalKindTurn:
		if card.RunKey == "" || card.SignalName == "" {
			return invalidArgument("turn approval card requires run_key and signal_name")
		}
	case durable.ApprovalKindPairing, durable.ApprovalKindDeviceGrant, durable.ApprovalKindSelfImprove:
		if card.RunKey != "" {
			return invalidArgument("out-of-turn approval card must not set run_key")
		}
	case durable.ApprovalKindPurchase:
		if card.StandingAllowed || card.ScopedGrantKey != "" {
			return invalidArgument("purchase approval card must not allow standing or scoped grants")
		}
	default:
		return invalidArgument("invalid approval card kind")
	}
	switch card.RiskClass {
	case "", durable.ApprovalRiskRead, durable.ApprovalRiskChange, durable.ApprovalRiskTrustGrant, durable.ApprovalRiskDestructive:
	default:
		return invalidArgument("invalid approval card risk_class")
	}
	if len(card.ArgumentsDigest) != 64 {
		return invalidArgument("approval card arguments_digest must be 64 hex chars")
	}
	if card.PreviewDigest != "" && len(card.PreviewDigest) != 64 {
		return invalidArgument("approval card preview_digest must be empty or 64 hex chars")
	}
	if card.StandingAllowed && card.ScopedGrantKey != "" {
		return invalidArgument("approval card standing_allowed and scoped_grant_key are mutually exclusive")
	}
	if card.ReviewerAssessmentJSON != "" && !json.Valid([]byte(card.ReviewerAssessmentJSON)) {
		return invalidArgument("approval card reviewer_assessment_json must be valid JSON")
	}
	if card.PurchasePayloadJSON != "" && !json.Valid([]byte(card.PurchasePayloadJSON)) {
		return invalidArgument("approval card purchase_payload_json must be valid JSON")
	}
	if card.PairingPayloadJSON != "" && !json.Valid([]byte(card.PairingPayloadJSON)) {
		return invalidArgument("approval card pairing_payload_json must be valid JSON")
	}
	if card.AskJSON != "" {
		if !json.Valid([]byte(card.AskJSON)) {
			return invalidArgument("approval card ask_json must be valid JSON")
		}
		if len(card.AskJSON) > durable.MaxApprovalAskJSONBytes {
			return invalidArgument("approval card ask_json exceeds 32768 bytes")
		}
	}
	var runKey sql.NullString
	if card.RunKey != "" {
		runKey = sql.NullString{String: card.RunKey, Valid: true}
	}
	var fullArgs sql.NullString
	if card.FullArgumentsText != nil {
		if len(*card.FullArgumentsText) > durable.MaxApprovalFullArgumentsBytes {
			return invalidArgument("approval card full_arguments_text exceeds 262144 bytes")
		}
		fullArgs = sql.NullString{String: *card.FullArgumentsText, Valid: true}
	}
	state := card.State
	if state == "" {
		state = durable.ApprovalCardStateOpening
	}
	resolvedAt := ""
	if !card.ResolvedAt.IsZero() {
		resolvedAt = card.ResolvedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO durable_approval_card (
			token_id, approval_id, kind, risk_class, fresh_approval, run_key, signal_name, session_id, turn_id,
			tool_name, tool_version, arguments_digest, preview_digest,
			requester_principal, requester_class, persona_id,
			channel, account_name, owner_actor, scope_a, scope_b,
			requester_dest_json, delivery_channel, delivery_message_id,
			delivery_closed, is_document, card_text, card_entities_json,
			full_arguments_text, reason_code, taint_source,
			standing_allowed, standing_ttl_ns, scoped_grant_key, scoped_grant_label,
			state, decision, resolved_by, resolved_surface, resolved_device_label,
			reviewer_assessment_json, purchase_payload_json, pairing_payload_json, ask_json, created_at, expires_at, resolved_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		card.TokenID, card.ApprovalID, kind, card.RiskClass, boolToInt(card.FreshApproval), runKey, card.SignalName, card.SessionID, card.TurnID,
		card.ToolName, card.ToolVersion, card.ArgumentsDigest, card.PreviewDigest,
		card.Requester, card.RequesterClass, card.PersonaID,
		card.Channel, card.AccountName, card.OwnerActor, card.ScopeA, card.ScopeB,
		card.RequesterDestJSON, card.DeliveryChannel, card.DeliveryMessageID,
		boolToInt(card.DeliveryClosed), boolToInt(card.IsDocument), card.CardText, card.CardEntitiesJSON,
		fullArgs, card.ReasonCode, card.TaintSource,
		boolToInt(card.StandingAllowed), int64(card.StandingTTL), card.ScopedGrantKey, card.ScopedGrantLabel,
		state, card.Decision, card.ResolvedBy, card.ResolvedSurface, card.ResolvedDeviceLabel,
		card.ReviewerAssessmentJSON, card.PurchasePayloadJSON, card.PairingPayloadJSON, card.AskJSON,
		card.CreatedAt.UTC().Format(time.RFC3339Nano),
		card.ExpiresAt.UTC().Format(time.RFC3339Nano),
		resolvedAt,
	)
	if err != nil {
		return fmt.Errorf("create approval card: %w", err)
	}
	return nil
}

func (s *ApprovalCardStore) CreateCardWithParkedLimit(ctx context.Context, card *durable.ApprovalCard, maxParked int) error {
	if s == nil || s.db == nil {
		return invalidArgument("approval card store requires a database")
	}
	if card == nil {
		return invalidArgument("approval card is required")
	}
	if maxParked <= 0 || !strings.HasPrefix(card.SessionID, "cron:") {
		return s.CreateCard(ctx, card)
	}
	return dbsqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		var existing int
		if err := dbsqlite.Conn(txCtx, s.db).QueryRowContext(txCtx, `
			SELECT COUNT(*)
			FROM durable_approval_card
			WHERE state IN (?, ?)
			  AND session_id LIKE 'cron:%'
			  AND approval_id != ?
			  AND (requester_principal = ? OR requester_class = 'owner')`,
			durable.ApprovalCardStateOpening, durable.ApprovalCardStatePending,
			card.ApprovalID, card.Requester,
		).Scan(&existing); err != nil {
			return fmt.Errorf("count parked approval cards: %w", err)
		}
		if existing >= maxParked {
			return fault.New(ErrorCodeParkedLimitReached, "too many automations are already waiting for your approval")
		}
		return s.CreateCard(txCtx, card)
	})
}

func (s *ApprovalCardStore) MarkCardPending(ctx context.Context, tokenID, deliveryChannel, deliveryMessageID string) error {
	if s == nil || s.db == nil {
		return invalidArgument("approval card store requires a database")
	}
	hasUnclosed, err := s.HasUnclosedDeliveries(ctx, tokenID)
	if err != nil {
		return err
	}
	closedVal := 0
	if deliveryMessageID == "" && !hasUnclosed {
		closedVal = 1
	}
	_, err = dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE durable_approval_card
		SET state = 'pending',
		    delivery_channel = ?,
		    delivery_message_id = ?,
		    delivery_closed = ?
		WHERE token_id = ? AND state = 'opening'`,
		deliveryChannel, deliveryMessageID, closedVal, tokenID)
	if err != nil {
		return fmt.Errorf("mark approval card pending: %w", err)
	}
	return nil
}

func (s *ApprovalCardStore) DeleteOpeningCard(ctx context.Context, tokenID string) error {
	if s == nil || s.db == nil {
		return invalidArgument("approval card store requires a database")
	}
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx,
		`DELETE FROM durable_approval_card WHERE token_id = ? AND state = 'opening'`, tokenID)
	if err != nil {
		return fmt.Errorf("delete opening approval card: %w", err)
	}
	return nil
}

func (s *ApprovalCardStore) TransitionCardTerminal(ctx context.Context, tokenID, state string, resolvedAt time.Time) (bool, *durable.ApprovalCard, error) {
	if s == nil || s.db == nil {
		return false, nil, invalidArgument("approval card store requires a database")
	}
	if state != durable.ApprovalCardStateExpired && state != durable.ApprovalCardStateCancelled {
		return false, nil, invalidArgument("terminal transition state must be expired or cancelled")
	}
	var transitioned bool
	var card *durable.ApprovalCard
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		existing, found, getErr := s.GetCardByToken(txCtx, tokenID)
		if getErr != nil {
			return getErr
		}
		if !found {
			return nil
		}
		if existing.State != durable.ApprovalCardStateOpening && existing.State != durable.ApprovalCardStatePending {
			card = existing
			return nil
		}
		hasUnclosed, unclosedErr := s.HasUnclosedDeliveries(txCtx, tokenID)
		if unclosedErr != nil {
			return unclosedErr
		}
		scrubbed := durable.ScrubbedApprovalCardText(
			existing.ToolName, existing.ToolVersion, state, existing.Decision,
			existing.ArgumentsDigest, existing.PreviewDigest,
		)
		canCloseNow := existing.DeliveryMessageID == "" && !hasUnclosed
		var execErr error
		var res sql.Result
		if canCloseNow {
			res, execErr = dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
				UPDATE durable_approval_card
				SET state = ?,
				    resolved_at = ?,
				    full_arguments_text = NULL,
				    delivery_closed = 1,
				    card_text = ?,
				    card_entities_json = ''
				WHERE token_id = ? AND state IN ('opening', 'pending')`,
				state, resolvedAt.UTC().Format(time.RFC3339Nano), scrubbed, tokenID)
		} else {
			res, execErr = dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
				UPDATE durable_approval_card
				SET state = ?,
				    resolved_at = ?,
				    full_arguments_text = NULL,
				    delivery_closed = 0
				WHERE token_id = ? AND state IN ('opening', 'pending')`,
				state, resolvedAt.UTC().Format(time.RFC3339Nano), tokenID)
		}
		if execErr != nil {
			return fmt.Errorf("transition approval card terminal: %w", execErr)
		}
		affected, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return fmt.Errorf("transition approval card rows affected: %w", rowsErr)
		}
		transitioned = affected > 0
		loaded, found, getErr := s.GetCardByToken(txCtx, tokenID)
		if getErr != nil {
			return getErr
		}
		if found {
			card = loaded
		}
		return nil
	})
	if err != nil {
		return false, nil, err
	}
	return transitioned, card, nil
}

func (s *ApprovalCardStore) MarkDeliveryClosed(ctx context.Context, tokenID string) error {
	if s == nil || s.db == nil {
		return invalidArgument("approval card store requires a database")
	}
	return dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		card, found, err := s.GetCardByToken(txCtx, tokenID)
		if err != nil {
			return err
		}
		if !found {
			return nil
		}
		closedAt := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE durable_approval_delivery
			SET closed = 1,
			    closed_at = CASE WHEN closed_at = '' THEN ? ELSE closed_at END
			WHERE token_id = ? AND closed = 0`,
			closedAt, tokenID); err != nil {
			return fmt.Errorf("mark approval delivery rows closed: %w", err)
		}
		if durable.IsTerminalApprovalCardState(card.State) {
			scrubbed := durable.ScrubbedApprovalCardText(
				card.ToolName, card.ToolVersion, card.State, card.Decision,
				card.ArgumentsDigest, card.PreviewDigest,
			)
			if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
				UPDATE durable_approval_card
				SET delivery_closed = 1,
				    card_text = ?,
				    card_entities_json = ''
				WHERE token_id = ?`, scrubbed, tokenID); execErr != nil {
				return fmt.Errorf("mark approval card delivery closed: %w", execErr)
			}
			return nil
		}
		if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx,
			`UPDATE durable_approval_card SET delivery_closed = 1 WHERE token_id = ?`, tokenID); execErr != nil {
			return fmt.Errorf("mark approval card delivery closed: %w", execErr)
		}
		return nil
	})
}

func (s *ApprovalCardStore) UpsertDelivery(ctx context.Context, delivery *durable.ApprovalDelivery) error {
	if s == nil || s.db == nil {
		return invalidArgument("approval card store requires a database")
	}
	if delivery == nil || strings.TrimSpace(delivery.ID) == "" || strings.TrimSpace(delivery.TokenID) == "" {
		return invalidArgument("approval delivery requires id and token_id")
	}
	createdAt := delivery.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	closedAt := ""
	if !delivery.ClosedAt.IsZero() {
		closedAt = delivery.ClosedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO durable_approval_delivery (
			id, token_id, surface, account_name, owner_actor, scope_a, scope_b,
			message_id, closed, created_at, closed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(token_id, surface, account_name, scope_a, scope_b) DO UPDATE SET
			owner_actor = excluded.owner_actor,
			message_id = CASE WHEN excluded.message_id <> '' THEN excluded.message_id ELSE durable_approval_delivery.message_id END,
			closed = excluded.closed,
			closed_at = CASE WHEN excluded.closed = 1 AND excluded.closed_at <> '' THEN excluded.closed_at ELSE durable_approval_delivery.closed_at END`,
		delivery.ID, delivery.TokenID, delivery.Surface, delivery.AccountName, delivery.OwnerActor,
		delivery.ScopeA, delivery.ScopeB, delivery.MessageID, boolToInt(delivery.Closed),
		createdAt.UTC().Format(time.RFC3339Nano), closedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert approval delivery: %w", err)
	}
	return nil
}

func (s *ApprovalCardStore) ListDeliveries(ctx context.Context, tokenID string) ([]durable.ApprovalDelivery, error) {
	return s.queryDeliveries(ctx, `
		SELECT id, token_id, surface, account_name, owner_actor, scope_a, scope_b, message_id, closed, created_at, closed_at
		FROM durable_approval_delivery
		WHERE token_id = ?
		ORDER BY created_at ASC, id ASC`, tokenID)
}

func (s *ApprovalCardStore) ListUnclosedDeliveries(ctx context.Context, tokenID string) ([]durable.ApprovalDelivery, error) {
	return s.queryDeliveries(ctx, `
		SELECT id, token_id, surface, account_name, owner_actor, scope_a, scope_b, message_id, closed, created_at, closed_at
		FROM durable_approval_delivery
		WHERE token_id = ? AND closed = 0
		ORDER BY created_at ASC, id ASC`, tokenID)
}

func (s *ApprovalCardStore) MarkDeliveryRowClosed(ctx context.Context, deliveryID string, closedAt time.Time) error {
	if s == nil || s.db == nil {
		return invalidArgument("approval card store requires a database")
	}
	if closedAt.IsZero() {
		closedAt = time.Now().UTC()
	}
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE durable_approval_delivery
		SET closed = 1,
		    closed_at = CASE WHEN closed_at = '' THEN ? ELSE closed_at END
		WHERE id = ?`,
		closedAt.UTC().Format(time.RFC3339Nano), deliveryID)
	if err != nil {
		return fmt.Errorf("mark approval delivery row closed: %w", err)
	}
	return nil
}

func (s *ApprovalCardStore) HasUnclosedDeliveries(ctx context.Context, tokenID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, invalidArgument("approval card store requires a database")
	}
	var exists bool
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM durable_approval_delivery WHERE token_id = ? AND closed = 0)`,
		tokenID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check unclosed approval deliveries: %w", err)
	}
	return exists, nil
}

func (s *ApprovalCardStore) hasAuthorizedDelivery(ctx context.Context, tokenID, surface, accountName, actor, scopeA, scopeB string) (bool, error) {
	var exists bool
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM durable_approval_delivery
			WHERE token_id = ?
			  AND surface = ?
			  AND account_name = ?
			  AND owner_actor = ?
			  AND scope_a = ?
			  AND scope_b = ?
		)`,
		tokenID, surface, accountName, actor, scopeA, scopeB).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check approval delivery auth: %w", err)
	}
	return exists, nil
}

func (s *ApprovalCardStore) queryDeliveries(ctx context.Context, query string, args ...any) ([]durable.ApprovalDelivery, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("approval card store requires a database")
	}
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query approval deliveries: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []durable.ApprovalDelivery
	for rows.Next() {
		var d durable.ApprovalDelivery
		var closed int
		var createdAt, closedAt string
		if err := rows.Scan(
			&d.ID, &d.TokenID, &d.Surface, &d.AccountName, &d.OwnerActor,
			&d.ScopeA, &d.ScopeB, &d.MessageID, &closed, &createdAt, &closedAt,
		); err != nil {
			return nil, fmt.Errorf("scan approval delivery: %w", err)
		}
		d.Closed = closed != 0
		if createdAt != "" {
			parsed, pErr := time.Parse(time.RFC3339Nano, createdAt)
			if pErr != nil {
				return nil, fmt.Errorf("parse delivery created_at: %w", pErr)
			}
			d.CreatedAt = parsed.UTC()
		}
		if closedAt != "" {
			parsed, pErr := time.Parse(time.RFC3339Nano, closedAt)
			if pErr != nil {
				return nil, fmt.Errorf("parse delivery closed_at: %w", pErr)
			}
			d.ClosedAt = parsed.UTC()
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate approval deliveries: %w", err)
	}
	return out, nil
}

func (s *ApprovalCardStore) HasPendingForRun(ctx context.Context, runKey string) (bool, error) {
	if s == nil || s.db == nil {
		return false, invalidArgument("approval card store requires a database")
	}
	var exists bool
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM durable_approval_card WHERE run_key = ? AND state IN ('opening', 'pending'))`,
		runKey).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check pending approval cards: %w", err)
	}
	return exists, nil
}

func (s *ApprovalCardStore) CompletedWaitIntervals(ctx context.Context, runKey string) ([]durable.ApprovalWaitInterval, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("approval card store requires a database")
	}
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT created_at, resolved_at
		FROM durable_approval_card
		WHERE run_key = ? AND state IN ('resolved', 'expired', 'cancelled') AND resolved_at <> ''
		ORDER BY created_at ASC`, runKey)
	if err != nil {
		return nil, fmt.Errorf("list completed wait intervals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []durable.ApprovalWaitInterval
	for rows.Next() {
		var openedRaw, endedRaw string
		if err := rows.Scan(&openedRaw, &endedRaw); err != nil {
			return nil, fmt.Errorf("scan completed wait interval: %w", err)
		}
		opened, err := time.Parse(time.RFC3339Nano, openedRaw)
		if err != nil {
			return nil, fmt.Errorf("parse wait opened_at: %w", err)
		}
		ended, err := time.Parse(time.RFC3339Nano, endedRaw)
		if err != nil {
			return nil, fmt.Errorf("parse wait ended_at: %w", err)
		}
		if ended.After(opened) {
			out = append(out, durable.ApprovalWaitInterval{OpenedAt: opened.UTC(), EndedAt: ended.UTC()})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate completed wait intervals: %w", err)
	}
	return out, nil
}

func (s *ApprovalCardStore) ListOpenCards(ctx context.Context, sessionID string, limit int) ([]durable.ApprovalCard, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("approval card store requires a database")
	}
	if limit <= 0 {
		limit = 50
	}
	query := `SELECT ` + approvalCardColumns + ` FROM durable_approval_card WHERE state IN ('opening', 'pending')`
	args := []any{}
	if sessionID != "" {
		query += ` AND session_id = ?`
		args = append(args, sessionID)
	}
	query += ` ORDER BY created_at ASC LIMIT ?`
	args = append(args, limit)
	return s.queryCards(ctx, query, args...)
}

func (s *ApprovalCardStore) ListAllOpenCards(ctx context.Context) ([]durable.ApprovalCard, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("approval card store requires a database")
	}
	query := `SELECT ` + approvalCardColumns + ` FROM durable_approval_card WHERE state IN ('opening', 'pending') ORDER BY created_at ASC, token_id ASC`
	return s.queryCards(ctx, query)
}

func (s *ApprovalCardStore) ListSettledCardsSince(ctx context.Context, since time.Time) ([]durable.ApprovalCard, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("approval card store requires a database")
	}
	query := `SELECT ` + approvalCardColumns + ` FROM durable_approval_card WHERE state IN ('resolved', 'expired', 'cancelled') AND COALESCE(resolved_at, created_at) >= ? ORDER BY COALESCE(resolved_at, created_at) DESC, token_id ASC`
	return s.queryCards(ctx, query, since.UTC().Format(time.RFC3339Nano))
}

func (s *ApprovalCardStore) ListUnclosedTerminalCards(ctx context.Context, limit int) ([]durable.ApprovalCard, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("approval card store requires a database")
	}
	if limit <= 0 {
		limit = 100
	}
	query := `SELECT ` + approvalCardColumns + `
		FROM durable_approval_card
		WHERE state IN ('resolved', 'expired', 'cancelled')
		  AND (
		      (delivery_closed = 0 AND delivery_message_id <> '')
		      OR EXISTS (
		          SELECT 1 FROM durable_approval_delivery d
		          WHERE d.token_id = durable_approval_card.token_id AND d.closed = 0
		      )
		  )
		ORDER BY resolved_at ASC
		LIMIT ?`
	return s.queryCards(ctx, query, limit)
}

func (s *ApprovalCardStore) ListOrphanedOpenCards(ctx context.Context, now time.Time, limit int) ([]durable.ApprovalCard, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("approval card store requires a database")
	}
	if limit <= 0 {
		limit = 100
	}
	nowUTC := now.UTC()
	cutoff := nowUTC.Add(time.Second).Format(time.RFC3339Nano)
	query := `SELECT
		c.token_id, c.approval_id, c.kind, c.risk_class, c.fresh_approval, c.run_key, c.signal_name, c.session_id, c.turn_id,
		c.tool_name, c.tool_version, c.arguments_digest, c.preview_digest,
		c.requester_principal, c.requester_class, c.persona_id,
		c.channel, c.account_name, c.owner_actor, c.scope_a, c.scope_b,
		c.requester_dest_json, c.delivery_channel, c.delivery_message_id,
		c.delivery_closed, c.is_document, c.card_text, c.card_entities_json,
		c.full_arguments_text, c.reason_code, c.taint_source,
		c.standing_allowed, c.standing_ttl_ns, c.scoped_grant_key, c.scoped_grant_label,
		c.state, c.decision, c.resolved_by, c.resolved_surface, c.resolved_device_label,
		c.ask_json,
		c.created_at, c.expires_at, c.resolved_at,
		COALESCE(r.state, ''), COALESCE(r.cancel_requested, 0), COALESCE(w.outcome, '')
		FROM durable_approval_card c
		LEFT JOIN durable_run r ON r.key = c.run_key
		LEFT JOIN durable_wait w ON w.run_key = c.run_key AND w.name = c.signal_name AND w.seq = 0
		WHERE c.state IN ('opening', 'pending')
		  AND (
		      (c.kind = 'turn' AND (
		          r.key IS NULL
		          OR r.state <> 'running'
		          OR r.cancel_requested = 1
		          OR (c.expires_at <= ? AND (w.outcome = 'timeout' OR w.outcome IS NULL))
		      ))
		      OR (c.kind <> 'turn' AND c.expires_at <= ?)
		  )
		ORDER BY c.created_at ASC`
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, query, cutoff, cutoff)
	if err != nil {
		return nil, fmt.Errorf("query orphaned approval cards: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []durable.ApprovalCard
	for rows.Next() {
		var c durable.ApprovalCard
		var freshApproval, deliveryClosed, isDocument, standingAllowed, cancelRequested int
		var standingTTLNS int64
		var runKey, fullArgs sql.NullString
		var createdAt, expiresAt, resolvedAt, runState, waitOutcome string
		if err := rows.Scan(
			&c.TokenID, &c.ApprovalID, &c.Kind, &c.RiskClass, &freshApproval, &runKey, &c.SignalName, &c.SessionID, &c.TurnID,
			&c.ToolName, &c.ToolVersion, &c.ArgumentsDigest, &c.PreviewDigest,
			&c.Requester, &c.RequesterClass, &c.PersonaID,
			&c.Channel, &c.AccountName, &c.OwnerActor, &c.ScopeA, &c.ScopeB,
			&c.RequesterDestJSON, &c.DeliveryChannel, &c.DeliveryMessageID,
			&deliveryClosed, &isDocument, &c.CardText, &c.CardEntitiesJSON,
			&fullArgs, &c.ReasonCode, &c.TaintSource,
			&standingAllowed, &standingTTLNS, &c.ScopedGrantKey, &c.ScopedGrantLabel,
			&c.State, &c.Decision, &c.ResolvedBy, &c.ResolvedSurface, &c.ResolvedDeviceLabel,
			&c.AskJSON,
			&createdAt, &expiresAt, &resolvedAt,
			&runState, &cancelRequested, &waitOutcome,
		); err != nil {
			return nil, fmt.Errorf("scan orphaned approval card: %w", err)
		}
		if runKey.Valid {
			c.RunKey = runKey.String
		}
		c.FreshApproval = freshApproval != 0
		c.DeliveryClosed = deliveryClosed != 0
		c.IsDocument = isDocument != 0
		c.StandingAllowed = standingAllowed != 0
		c.StandingTTL = time.Duration(standingTTLNS)
		if fullArgs.Valid {
			v := fullArgs.String
			c.FullArgumentsText = &v
		}
		if createdAt != "" {
			parsed, pErr := time.Parse(time.RFC3339Nano, createdAt)
			if pErr != nil {
				return nil, fmt.Errorf("parse created_at: %w", pErr)
			}
			c.CreatedAt = parsed.UTC()
		}
		if expiresAt != "" {
			parsed, pErr := time.Parse(time.RFC3339Nano, expiresAt)
			if pErr != nil {
				return nil, fmt.Errorf("parse expires_at: %w", pErr)
			}
			c.ExpiresAt = parsed.UTC()
		}
		if resolvedAt != "" {
			parsed, pErr := time.Parse(time.RFC3339Nano, resolvedAt)
			if pErr != nil {
				return nil, fmt.Errorf("parse resolved_at: %w", pErr)
			}
			c.ResolvedAt = parsed.UTC()
		}
		if c.EffectiveKind() == durable.ApprovalKindTurn {
			runInactive := durable.RunState(runState) != durable.RunRunning || cancelRequested != 0
			expired := !nowUTC.Before(c.ExpiresAt) && (waitOutcome == waitTimedOut || waitOutcome == "")
			if !runInactive && !expired {
				continue
			}
		} else if nowUTC.Before(c.ExpiresAt) {
			continue
		}
		out = append(out, c)
		if len(out) >= limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate orphaned approval cards: %w", err)
	}
	return out, nil
}

func (s *ApprovalCardStore) queryCards(ctx context.Context, query string, args ...any) ([]durable.ApprovalCard, error) {
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query approval cards: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []durable.ApprovalCard
	for rows.Next() {
		card, scanErr := scanApprovalCard(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan approval card: %w", scanErr)
		}
		out = append(out, *card)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate approval cards: %w", err)
	}
	return out, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
