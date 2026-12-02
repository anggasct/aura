package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

type ApprovalCardStore struct {
	db *sql.DB
}

func NewApprovalCardStore(db *sql.DB) *ApprovalCardStore {
	return &ApprovalCardStore{db: db}
}

const approvalCardColumns = `
	token_id, approval_id, run_key, signal_name, session_id, turn_id,
	tool_name, tool_version, arguments_digest, preview_digest,
	requester_principal, requester_class, persona_id,
	channel, account_name, owner_actor, scope_a, scope_b,
	requester_dest_json, delivery_channel, delivery_message_id,
	delivery_closed, is_document, card_text, card_entities_json,
	full_arguments_text, reason_code, taint_source,
	standing_allowed, standing_ttl_ns, scoped_grant_key, scoped_grant_label,
	state, decision, resolved_by, created_at, expires_at, resolved_at`

func scanApprovalCard(scanner interface{ Scan(dest ...any) error }) (*durable.ApprovalCard, error) {
	var c durable.ApprovalCard
	var deliveryClosed, isDocument, standingAllowed int
	var standingTTLNS int64
	var fullArgs sql.NullString
	var createdAt, expiresAt, resolvedAt string
	err := scanner.Scan(
		&c.TokenID, &c.ApprovalID, &c.RunKey, &c.SignalName, &c.SessionID, &c.TurnID,
		&c.ToolName, &c.ToolVersion, &c.ArgumentsDigest, &c.PreviewDigest,
		&c.Requester, &c.RequesterClass, &c.PersonaID,
		&c.Channel, &c.AccountName, &c.OwnerActor, &c.ScopeA, &c.ScopeB,
		&c.RequesterDestJSON, &c.DeliveryChannel, &c.DeliveryMessageID,
		&deliveryClosed, &isDocument, &c.CardText, &c.CardEntitiesJSON,
		&fullArgs, &c.ReasonCode, &c.TaintSource,
		&standingAllowed, &standingTTLNS, &c.ScopedGrantKey, &c.ScopedGrantLabel,
		&c.State, &c.Decision, &c.ResolvedBy, &createdAt, &expiresAt, &resolvedAt,
	)
	if err != nil {
		return nil, err
	}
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
	if card == nil || card.TokenID == "" || card.ApprovalID == "" || card.RunKey == "" || card.SignalName == "" {
		return invalidArgument("approval card requires token_id, approval_id, run_key, and signal_name")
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
			token_id, approval_id, run_key, signal_name, session_id, turn_id,
			tool_name, tool_version, arguments_digest, preview_digest,
			requester_principal, requester_class, persona_id,
			channel, account_name, owner_actor, scope_a, scope_b,
			requester_dest_json, delivery_channel, delivery_message_id,
			delivery_closed, is_document, card_text, card_entities_json,
			full_arguments_text, reason_code, taint_source,
			standing_allowed, standing_ttl_ns, scoped_grant_key, scoped_grant_label,
			state, decision, resolved_by, created_at, expires_at, resolved_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		card.TokenID, card.ApprovalID, card.RunKey, card.SignalName, card.SessionID, card.TurnID,
		card.ToolName, card.ToolVersion, card.ArgumentsDigest, card.PreviewDigest,
		card.Requester, card.RequesterClass, card.PersonaID,
		card.Channel, card.AccountName, card.OwnerActor, card.ScopeA, card.ScopeB,
		card.RequesterDestJSON, card.DeliveryChannel, card.DeliveryMessageID,
		boolToInt(card.DeliveryClosed), boolToInt(card.IsDocument), card.CardText, card.CardEntitiesJSON,
		fullArgs, card.ReasonCode, card.TaintSource,
		boolToInt(card.StandingAllowed), int64(card.StandingTTL), card.ScopedGrantKey, card.ScopedGrantLabel,
		state, card.Decision, card.ResolvedBy,
		card.CreatedAt.UTC().Format(time.RFC3339Nano),
		card.ExpiresAt.UTC().Format(time.RFC3339Nano),
		resolvedAt,
	)
	if err != nil {
		return fmt.Errorf("create approval card: %w", err)
	}
	return nil
}

func (s *ApprovalCardStore) MarkCardPending(ctx context.Context, tokenID, deliveryChannel, deliveryMessageID string) error {
	if s == nil || s.db == nil {
		return invalidArgument("approval card store requires a database")
	}
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE durable_approval_card
		SET state = 'pending',
		    delivery_channel = ?,
		    delivery_message_id = ?,
		    delivery_closed = CASE WHEN ? = '' THEN 1 ELSE 0 END
		WHERE token_id = ? AND state = 'opening'`,
		deliveryChannel, deliveryMessageID, deliveryMessageID, tokenID)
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
		scrubbed := durable.ScrubbedApprovalCardText(
			existing.ToolName, existing.ToolVersion, state, existing.Decision,
			existing.ArgumentsDigest, existing.PreviewDigest,
		)
		res, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE durable_approval_card
			SET state = ?,
			    resolved_at = ?,
			    full_arguments_text = NULL,
			    delivery_closed = CASE WHEN delivery_message_id = '' THEN 1 ELSE delivery_closed END,
			    card_text = CASE WHEN delivery_message_id = '' OR delivery_closed = 1 THEN ? ELSE card_text END,
			    card_entities_json = CASE WHEN delivery_message_id = '' OR delivery_closed = 1 THEN '' ELSE card_entities_json END
			WHERE token_id = ? AND state IN ('opening', 'pending')`,
			state, resolvedAt.UTC().Format(time.RFC3339Nano), scrubbed, tokenID)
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

func (s *ApprovalCardStore) HasPendingForRun(ctx context.Context, runKey string) (bool, error) {
	if s == nil || s.db == nil {
		return false, nil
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
		return nil, nil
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

func (s *ApprovalCardStore) ListUnclosedTerminalCards(ctx context.Context, limit int) ([]durable.ApprovalCard, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("approval card store requires a database")
	}
	if limit <= 0 {
		limit = 100
	}
	query := `SELECT ` + approvalCardColumns + `
		FROM durable_approval_card
		WHERE delivery_closed = 0
		  AND state IN ('resolved', 'expired', 'cancelled')
		  AND delivery_message_id <> ''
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
	query := `SELECT
		c.token_id, c.approval_id, c.run_key, c.signal_name, c.session_id, c.turn_id,
		c.tool_name, c.tool_version, c.arguments_digest, c.preview_digest,
		c.requester_principal, c.requester_class, c.persona_id,
		c.channel, c.account_name, c.owner_actor, c.scope_a, c.scope_b,
		c.requester_dest_json, c.delivery_channel, c.delivery_message_id,
		c.delivery_closed, c.is_document, c.card_text, c.card_entities_json,
		c.full_arguments_text, c.reason_code, c.taint_source,
		c.standing_allowed, c.standing_ttl_ns, c.scoped_grant_key, c.scoped_grant_label,
		c.state, c.decision, c.resolved_by, c.created_at, c.expires_at, c.resolved_at,
		COALESCE(r.state, ''), COALESCE(r.cancel_requested, 0), COALESCE(w.outcome, '')
		FROM durable_approval_card c
		LEFT JOIN durable_run r ON r.key = c.run_key
		LEFT JOIN durable_wait w ON w.run_key = c.run_key AND w.name = c.signal_name AND w.seq = 0
		WHERE c.state IN ('opening', 'pending')
		  AND (
		      r.key IS NULL
		      OR r.state <> 'running'
		      OR r.cancel_requested = 1
		      OR (c.expires_at <= ? AND (w.outcome = 'timeout' OR w.outcome IS NULL))
		  )
		ORDER BY c.created_at ASC`
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, query, nowUTC.Add(time.Second).Format(time.RFC3339Nano))
	if err != nil {
		return nil, fmt.Errorf("query orphaned approval cards: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []durable.ApprovalCard
	for rows.Next() {
		var c durable.ApprovalCard
		var deliveryClosed, isDocument, standingAllowed, cancelRequested int
		var standingTTLNS int64
		var fullArgs sql.NullString
		var createdAt, expiresAt, resolvedAt, runState, waitOutcome string
		if err := rows.Scan(
			&c.TokenID, &c.ApprovalID, &c.RunKey, &c.SignalName, &c.SessionID, &c.TurnID,
			&c.ToolName, &c.ToolVersion, &c.ArgumentsDigest, &c.PreviewDigest,
			&c.Requester, &c.RequesterClass, &c.PersonaID,
			&c.Channel, &c.AccountName, &c.OwnerActor, &c.ScopeA, &c.ScopeB,
			&c.RequesterDestJSON, &c.DeliveryChannel, &c.DeliveryMessageID,
			&deliveryClosed, &isDocument, &c.CardText, &c.CardEntitiesJSON,
			&fullArgs, &c.ReasonCode, &c.TaintSource,
			&standingAllowed, &standingTTLNS, &c.ScopedGrantKey, &c.ScopedGrantLabel,
			&c.State, &c.Decision, &c.ResolvedBy, &createdAt, &expiresAt, &resolvedAt,
			&runState, &cancelRequested, &waitOutcome,
		); err != nil {
			return nil, fmt.Errorf("scan orphaned approval card: %w", err)
		}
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
		runInactive := durable.RunState(runState) != durable.RunRunning || cancelRequested != 0
		expired := !nowUTC.Before(c.ExpiresAt) && (waitOutcome == waitTimedOut || waitOutcome == "")
		if !runInactive && !expired {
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
