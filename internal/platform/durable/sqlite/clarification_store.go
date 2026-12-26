package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

type ClarificationStore struct {
	db *sql.DB
}

func NewClarificationStore(db *sql.DB) *ClarificationStore {
	return &ClarificationStore{db: db}
}

const clarificationColumns = `
	token_id, clarification_id, run_key, signal_name, session_id, turn_id, persona_id,
	channel, account_name, owner_actor, scope_a, scope_b,
	delivery_channel, delivery_message_id, delivery_closed,
	questions_json, draft_answers_json, current_index, awaiting_free_text,
	state, resolution_json, resolved_by, resolved_surface, resolved_device_label,
	created_at, expires_at, resolved_at`

func scanClarification(scanner interface{ Scan(dest ...any) error }) (*durable.PendingClarification, error) {
	var c durable.PendingClarification
	var deliveryClosed, awaitingFreeText int
	var createdAt, expiresAt, resolvedAt string
	err := scanner.Scan(
		&c.TokenID, &c.ClarificationID, &c.RunKey, &c.SignalName, &c.SessionID, &c.TurnID, &c.PersonaID,
		&c.Channel, &c.AccountName, &c.OwnerActor, &c.ScopeA, &c.ScopeB,
		&c.DeliveryChannel, &c.DeliveryMessageID, &deliveryClosed,
		&c.QuestionsJSON, &c.DraftAnswersJSON, &c.CurrentIndex, &awaitingFreeText,
		&c.State, &c.ResolutionJSON, &c.ResolvedBy, &c.ResolvedSurface, &c.ResolvedDeviceLabel,
		&createdAt, &expiresAt, &resolvedAt,
	)
	if err != nil {
		return nil, err
	}
	c.DeliveryClosed = deliveryClosed != 0
	c.AwaitingFreeText = awaitingFreeText != 0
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

func (s *ClarificationStore) GetByToken(ctx context.Context, tokenID string) (*durable.PendingClarification, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, invalidArgument("clarification store requires a database")
	}
	row := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+clarificationColumns+` FROM pending_clarification WHERE token_id = ?`, tokenID)
	rec, err := scanClarification(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read clarification by token: %w", err)
	}
	return rec, true, nil
}

func (s *ClarificationStore) GetByClarificationID(ctx context.Context, clarificationID string) (*durable.PendingClarification, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, invalidArgument("clarification store requires a database")
	}
	row := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+clarificationColumns+` FROM pending_clarification WHERE clarification_id = ?`, clarificationID)
	rec, err := scanClarification(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read clarification by clarification_id: %w", err)
	}
	return rec, true, nil
}

func (s *ClarificationStore) GetActiveBySession(ctx context.Context, sessionID string) (*durable.PendingClarification, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, invalidArgument("clarification store requires a database")
	}
	row := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+clarificationColumns+` FROM pending_clarification WHERE session_id = ? AND state IN ('opening', 'pending') LIMIT 1`, sessionID)
	rec, err := scanClarification(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read active clarification by session: %w", err)
	}
	return rec, true, nil
}

func (s *ClarificationStore) Create(ctx context.Context, rec *durable.PendingClarification) error {
	if s == nil || s.db == nil {
		return invalidArgument("clarification store requires a database")
	}
	if rec == nil || rec.TokenID == "" || rec.ClarificationID == "" || rec.RunKey == "" || rec.SignalName == "" {
		return invalidArgument("clarification requires token_id, clarification_id, run_key, and signal_name")
	}
	if rec.QuestionsJSON == "" || len(rec.QuestionsJSON) > durable.MaxClarificationQuestionsBytes {
		return invalidArgument("clarification questions_json must be between 1 and 16384 bytes")
	}
	draftJSON := rec.DraftAnswersJSON
	if draftJSON == "" {
		draftJSON = "{}"
	}
	if len(draftJSON) > durable.MaxClarificationDraftBytes {
		return invalidArgument("clarification draft_answers_json exceeds 32768 bytes")
	}
	state := rec.State
	if state == "" {
		state = durable.ClarificationStateOpening
	}
	resolvedAt := ""
	if !rec.ResolvedAt.IsZero() {
		resolvedAt = rec.ResolvedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO pending_clarification (
			token_id, clarification_id, run_key, signal_name, session_id, turn_id, persona_id,
			channel, account_name, owner_actor, scope_a, scope_b,
			delivery_channel, delivery_message_id, delivery_closed,
			questions_json, draft_answers_json, current_index, awaiting_free_text,
			state, resolution_json, resolved_by, resolved_surface, resolved_device_label,
			created_at, expires_at, resolved_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.TokenID, rec.ClarificationID, rec.RunKey, rec.SignalName, rec.SessionID, rec.TurnID, rec.PersonaID,
		rec.Channel, rec.AccountName, rec.OwnerActor, rec.ScopeA, rec.ScopeB,
		rec.DeliveryChannel, rec.DeliveryMessageID, boolToInt(rec.DeliveryClosed),
		rec.QuestionsJSON, draftJSON, rec.CurrentIndex, boolToInt(rec.AwaitingFreeText),
		state, rec.ResolutionJSON, rec.ResolvedBy, rec.ResolvedSurface, rec.ResolvedDeviceLabel,
		rec.CreatedAt.UTC().Format(time.RFC3339Nano),
		rec.ExpiresAt.UTC().Format(time.RFC3339Nano),
		resolvedAt,
	)
	if err != nil {
		classified := dbsqlite.Classify(err)
		if fault.HasCode(classified, dbsqlite.ErrorCodeConstraintUnique) {
			if _, activeExists, checkErr := s.GetActiveBySession(ctx, rec.SessionID); checkErr == nil && activeExists {
				return fault.New(ErrorCodeClarificationAlreadyPending, "another clarification is already active for this session")
			}
		}
		return fmt.Errorf("create clarification: %w", classified)
	}
	return nil
}

func (s *ClarificationStore) MarkPending(ctx context.Context, tokenID, deliveryChannel, deliveryMessageID string) error {
	if s == nil || s.db == nil {
		return invalidArgument("clarification store requires a database")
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
		UPDATE pending_clarification
		SET state = 'pending',
		    delivery_channel = ?,
		    delivery_message_id = ?,
		    delivery_closed = ?
		WHERE token_id = ? AND state = 'opening'`,
		deliveryChannel, deliveryMessageID, closedVal, tokenID)
	if err != nil {
		return fmt.Errorf("mark clarification pending: %w", err)
	}
	return nil
}

func (s *ClarificationStore) DeleteOpening(ctx context.Context, tokenID string) error {
	if s == nil || s.db == nil {
		return invalidArgument("clarification store requires a database")
	}
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx,
		`DELETE FROM pending_clarification WHERE token_id = ? AND state = 'opening'`, tokenID)
	if err != nil {
		return fmt.Errorf("delete opening clarification: %w", err)
	}
	return nil
}

func (s *ClarificationStore) TransitionTerminal(ctx context.Context, tokenID, state, resolvedBy string, resolvedAt time.Time) (bool, *durable.PendingClarification, error) {
	if s == nil || s.db == nil {
		return false, nil, invalidArgument("clarification store requires a database")
	}
	if state != durable.ClarificationStateExpired && state != durable.ClarificationStateCancelled {
		return false, nil, invalidArgument("terminal transition state must be expired or cancelled")
	}
	if state == durable.ClarificationStateExpired {
		resolvedBy = ""
	}
	var transitioned bool
	var rec *durable.PendingClarification
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		hasUnclosed, unclosedErr := s.HasUnclosedDeliveries(txCtx, tokenID)
		if unclosedErr != nil {
			return unclosedErr
		}
		var res sql.Result
		var execErr error
		if hasUnclosed {
			res, execErr = dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
				UPDATE pending_clarification
				SET state = ?,
				    resolved_by = ?,
				    resolved_at = ?,
				    awaiting_free_text = 0,
				    delivery_closed = 0
				WHERE token_id = ? AND state IN ('opening', 'pending')`,
				state, resolvedBy, resolvedAt.UTC().Format(time.RFC3339Nano), tokenID)
		} else {
			res, execErr = dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
				UPDATE pending_clarification
				SET state = ?,
				    resolved_by = ?,
				    resolved_at = ?,
				    awaiting_free_text = 0,
				    delivery_closed = CASE WHEN delivery_message_id = '' THEN 1 ELSE delivery_closed END
				WHERE token_id = ? AND state IN ('opening', 'pending')`,
				state, resolvedBy, resolvedAt.UTC().Format(time.RFC3339Nano), tokenID)
		}
		if execErr != nil {
			return fmt.Errorf("transition clarification terminal: %w", execErr)
		}
		affected, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return fmt.Errorf("transition clarification rows affected: %w", rowsErr)
		}
		transitioned = affected > 0
		loaded, found, getErr := s.GetByToken(txCtx, tokenID)
		if getErr != nil {
			return getErr
		}
		if found {
			rec = loaded
		}
		return nil
	})
	if err != nil {
		return false, nil, err
	}
	return transitioned, rec, nil
}

func (s *ClarificationStore) MarkDeliveryClosed(ctx context.Context, tokenID string) error {
	if s == nil || s.db == nil {
		return invalidArgument("clarification store requires a database")
	}
	return dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		closedAt := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE pending_clarification_delivery
			SET closed = 1,
			    closed_at = CASE WHEN closed_at = '' THEN ? ELSE closed_at END
			WHERE token_id = ? AND closed = 0`,
			closedAt, tokenID); err != nil {
			return fmt.Errorf("mark clarification delivery rows closed: %w", err)
		}
		if _, err := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx,
			`UPDATE pending_clarification SET delivery_closed = 1 WHERE token_id = ?`, tokenID); err != nil {
			return fmt.Errorf("mark clarification delivery closed: %w", err)
		}
		return nil
	})
}

func (s *ClarificationStore) UpsertDelivery(ctx context.Context, delivery *durable.ClarificationDelivery) error {
	if s == nil || s.db == nil {
		return invalidArgument("clarification store requires a database")
	}
	if delivery == nil || strings.TrimSpace(delivery.ID) == "" || strings.TrimSpace(delivery.TokenID) == "" {
		return invalidArgument("clarification delivery requires id and token_id")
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
		INSERT INTO pending_clarification_delivery (
			id, token_id, surface, account_name, owner_actor, scope_a, scope_b,
			message_id, closed, created_at, closed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(token_id, surface, account_name, scope_a, scope_b) DO UPDATE SET
			owner_actor = excluded.owner_actor,
			message_id = CASE WHEN excluded.message_id <> '' THEN excluded.message_id ELSE pending_clarification_delivery.message_id END,
			closed = excluded.closed,
			closed_at = CASE WHEN excluded.closed = 1 AND excluded.closed_at <> '' THEN excluded.closed_at ELSE pending_clarification_delivery.closed_at END`,
		delivery.ID, delivery.TokenID, delivery.Surface, delivery.AccountName, delivery.OwnerActor,
		delivery.ScopeA, delivery.ScopeB, delivery.MessageID, boolToInt(delivery.Closed),
		createdAt.UTC().Format(time.RFC3339Nano), closedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert clarification delivery: %w", err)
	}
	return nil
}

func (s *ClarificationStore) ListDeliveries(ctx context.Context, tokenID string) ([]durable.ClarificationDelivery, error) {
	return s.queryDeliveries(ctx, `
		SELECT id, token_id, surface, account_name, owner_actor, scope_a, scope_b, message_id, closed, created_at, closed_at
		FROM pending_clarification_delivery
		WHERE token_id = ?
		ORDER BY created_at ASC, id ASC`, tokenID)
}

func (s *ClarificationStore) ListUnclosedDeliveries(ctx context.Context, tokenID string) ([]durable.ClarificationDelivery, error) {
	return s.queryDeliveries(ctx, `
		SELECT id, token_id, surface, account_name, owner_actor, scope_a, scope_b, message_id, closed, created_at, closed_at
		FROM pending_clarification_delivery
		WHERE token_id = ? AND closed = 0
		ORDER BY created_at ASC, id ASC`, tokenID)
}

func (s *ClarificationStore) MarkDeliveryRowClosed(ctx context.Context, deliveryID string, closedAt time.Time) error {
	if s == nil || s.db == nil {
		return invalidArgument("clarification store requires a database")
	}
	if closedAt.IsZero() {
		closedAt = time.Now().UTC()
	}
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE pending_clarification_delivery
		SET closed = 1,
		    closed_at = CASE WHEN closed_at = '' THEN ? ELSE closed_at END
		WHERE id = ?`,
		closedAt.UTC().Format(time.RFC3339Nano), deliveryID)
	if err != nil {
		return fmt.Errorf("mark clarification delivery row closed: %w", err)
	}
	return nil
}

func (s *ClarificationStore) HasUnclosedDeliveries(ctx context.Context, tokenID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, invalidArgument("clarification store requires a database")
	}
	var exists bool
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM pending_clarification_delivery WHERE token_id = ? AND closed = 0)`,
		tokenID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check unclosed clarification deliveries: %w", err)
	}
	return exists, nil
}

func (s *ClarificationStore) hasAuthorizedDelivery(ctx context.Context, tokenID, surface, accountName, actor, scopeA, scopeB string) (bool, error) {
	var exists bool
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM pending_clarification_delivery
			WHERE token_id = ?
			  AND surface = ?
			  AND account_name = ?
			  AND owner_actor = ?
			  AND scope_a = ?
			  AND scope_b = ?
		)`,
		tokenID, surface, accountName, actor, scopeA, scopeB).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check clarification delivery auth: %w", err)
	}
	return exists, nil
}

func (s *ClarificationStore) queryDeliveries(ctx context.Context, query string, args ...any) ([]durable.ClarificationDelivery, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("clarification store requires a database")
	}
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query clarification deliveries: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []durable.ClarificationDelivery
	for rows.Next() {
		var d durable.ClarificationDelivery
		var closed int
		var createdAt, closedAt string
		if err := rows.Scan(
			&d.ID, &d.TokenID, &d.Surface, &d.AccountName, &d.OwnerActor,
			&d.ScopeA, &d.ScopeB, &d.MessageID, &closed, &createdAt, &closedAt,
		); err != nil {
			return nil, fmt.Errorf("scan clarification delivery: %w", err)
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
		return nil, fmt.Errorf("iterate clarification deliveries: %w", err)
	}
	return out, nil
}

func (s *ClarificationStore) HasPendingForRun(ctx context.Context, runKey string) (bool, error) {
	if s == nil || s.db == nil {
		return false, invalidArgument("clarification store requires a database")
	}
	var exists bool
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM pending_clarification WHERE run_key = ? AND state IN ('opening', 'pending'))`,
		runKey).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check pending clarifications: %w", err)
	}
	return exists, nil
}

func (s *ClarificationStore) CompletedWaitIntervals(ctx context.Context, runKey string) ([]durable.ApprovalWaitInterval, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("clarification store requires a database")
	}
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT created_at, resolved_at
		FROM pending_clarification
		WHERE run_key = ? AND state IN ('answered', 'free_text', 'cancelled', 'expired') AND resolved_at <> ''
		ORDER BY created_at ASC`, runKey)
	if err != nil {
		return nil, fmt.Errorf("list completed clarification wait intervals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []durable.ApprovalWaitInterval
	for rows.Next() {
		var openedRaw, endedRaw string
		if err := rows.Scan(&openedRaw, &endedRaw); err != nil {
			return nil, fmt.Errorf("scan completed clarification wait interval: %w", err)
		}
		opened, err := time.Parse(time.RFC3339Nano, openedRaw)
		if err != nil {
			return nil, fmt.Errorf("parse clarification wait opened_at: %w", err)
		}
		ended, err := time.Parse(time.RFC3339Nano, endedRaw)
		if err != nil {
			return nil, fmt.Errorf("parse clarification wait ended_at: %w", err)
		}
		out = append(out, durable.ApprovalWaitInterval{OpenedAt: opened.UTC(), EndedAt: ended.UTC()})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate completed clarification wait intervals: %w", err)
	}
	return out, nil
}

func (s *ClarificationStore) ListOpen(ctx context.Context, sessionID string, limit int) ([]durable.PendingClarification, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("clarification store requires a database")
	}
	if limit <= 0 {
		limit = 50
	}
	query := `SELECT ` + clarificationColumns + ` FROM pending_clarification WHERE state IN ('opening', 'pending')`
	args := []any{}
	if sessionID != "" {
		query += ` AND session_id = ?`
		args = append(args, sessionID)
	}
	query += ` ORDER BY created_at ASC LIMIT ?`
	args = append(args, limit)
	return s.queryRows(ctx, query, args...)
}

func (s *ClarificationStore) ListAllOpen(ctx context.Context) ([]durable.PendingClarification, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("clarification store requires a database")
	}
	query := `SELECT ` + clarificationColumns + ` FROM pending_clarification WHERE state IN ('opening', 'pending') ORDER BY created_at ASC, token_id ASC`
	return s.queryRows(ctx, query)
}

func (s *ClarificationStore) ListSettledSince(ctx context.Context, since time.Time) ([]durable.PendingClarification, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("clarification store requires a database")
	}
	query := `SELECT ` + clarificationColumns + ` FROM pending_clarification WHERE state IN ('answered', 'free_text', 'cancelled', 'expired') AND COALESCE(resolved_at, created_at) >= ? ORDER BY COALESCE(resolved_at, created_at) DESC, token_id ASC`
	return s.queryRows(ctx, query, since.UTC().Format(time.RFC3339Nano))
}

func (s *ClarificationStore) ListUnclosedTerminal(ctx context.Context, limit int) ([]durable.PendingClarification, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("clarification store requires a database")
	}
	if limit <= 0 {
		limit = 100
	}
	query := `SELECT ` + clarificationColumns + `
		FROM pending_clarification
		WHERE state IN ('answered', 'free_text', 'cancelled', 'expired')
		  AND (
		      (delivery_closed = 0 AND delivery_message_id <> '')
		      OR EXISTS (
		          SELECT 1 FROM pending_clarification_delivery d
		          WHERE d.token_id = pending_clarification.token_id AND d.closed = 0
		      )
		  )
		ORDER BY resolved_at ASC
		LIMIT ?`
	return s.queryRows(ctx, query, limit)
}

func (s *ClarificationStore) ListOrphanedOpen(ctx context.Context, now time.Time, limit int) ([]durable.PendingClarification, error) {
	if s == nil || s.db == nil {
		return nil, invalidArgument("clarification store requires a database")
	}
	if limit <= 0 {
		limit = 100
	}
	nowUTC := now.UTC()
	query := `SELECT
		c.token_id, c.clarification_id, c.run_key, c.signal_name, c.session_id, c.turn_id, c.persona_id,
		c.channel, c.account_name, c.owner_actor, c.scope_a, c.scope_b,
		c.delivery_channel, c.delivery_message_id, c.delivery_closed,
		c.questions_json, c.draft_answers_json, c.current_index, c.awaiting_free_text,
		c.state, c.resolution_json, c.resolved_by, c.resolved_surface, c.resolved_device_label,
		c.created_at, c.expires_at, c.resolved_at,
		COALESCE(r.state, ''), COALESCE(r.cancel_requested, 0), COALESCE(w.outcome, '')
		FROM pending_clarification c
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
		return nil, fmt.Errorf("query orphaned clarifications: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []durable.PendingClarification
	for rows.Next() {
		var c durable.PendingClarification
		var deliveryClosed, awaitingFreeText, cancelRequested int
		var createdAt, expiresAt, resolvedAt, runState, waitOutcome string
		if err := rows.Scan(
			&c.TokenID, &c.ClarificationID, &c.RunKey, &c.SignalName, &c.SessionID, &c.TurnID, &c.PersonaID,
			&c.Channel, &c.AccountName, &c.OwnerActor, &c.ScopeA, &c.ScopeB,
			&c.DeliveryChannel, &c.DeliveryMessageID, &deliveryClosed,
			&c.QuestionsJSON, &c.DraftAnswersJSON, &c.CurrentIndex, &awaitingFreeText,
			&c.State, &c.ResolutionJSON, &c.ResolvedBy, &c.ResolvedSurface, &c.ResolvedDeviceLabel,
			&createdAt, &expiresAt, &resolvedAt,
			&runState, &cancelRequested, &waitOutcome,
		); err != nil {
			return nil, fmt.Errorf("scan orphaned clarification: %w", err)
		}
		c.DeliveryClosed = deliveryClosed != 0
		c.AwaitingFreeText = awaitingFreeText != 0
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
		runGone := runState == "" || durable.RunState(runState) != durable.RunRunning || cancelRequested != 0
		expired := !nowUTC.Before(c.ExpiresAt) && (waitOutcome == waitTimedOut || waitOutcome == "")
		if !runGone && !expired {
			continue
		}
		out = append(out, c)
		if len(out) >= limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate orphaned clarifications: %w", err)
	}
	return out, nil
}

func (s *ClarificationStore) queryRows(ctx context.Context, query string, args ...any) ([]durable.PendingClarification, error) {
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query clarifications: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []durable.PendingClarification
	for rows.Next() {
		rec, scanErr := scanClarification(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan clarification: %w", scanErr)
		}
		out = append(out, *rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate clarifications: %w", err)
	}
	return out, nil
}
