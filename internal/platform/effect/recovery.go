package effect

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	DefaultSweepBatch    = 100
	maxSweepBatch        = 500
	DefaultSweepInterval = 30 * time.Second
	maxSweepPages        = 1000
)

type ActiveIntentCheck func(ctx context.Context, candidates []Intent) (map[string]bool, error)

type SweepOptions struct {
	BatchSize   int
	Interval    time.Duration
	ActiveCheck ActiveIntentCheck
	Logger      *slog.Logger
}

func (j *Journal) ClaimViaTakeover(ctx context.Context, id string) (bool, error) {
	taken, err := j.takeOver(ctx, id)
	if err != nil {
		if fault.HasCode(err, ErrorCodeInProgress) || fault.HasCode(err, ErrorCodeTransitionInvalid) || fault.HasCode(err, ErrorCodeNotFound) {
			return false, nil
		}
		return false, err
	}
	intent, err := j.MarkUnknown(ctx, taken.ID, taken.LeaseToken)
	if err != nil {
		return false, err
	}
	j.observe(ctx, intent, "recovered_unknown")
	return true, nil
}

type expiredIntentRow struct {
	intent        Intent
	leaseExpires  string
	updatedAtText string
}

const selectExpiredStartedSQL = `
SELECT id, session_id, turn_id, tool_call_id, idempotency_key, provider, operation,
       classification, state, request_digest, request_json, request_redacted, provider_receipt_json,
       safe_error_code, retry_of, prepared_at, started_at, finished_at, reconciled_at, updated_at,
       reviewer_decision_id, reviewer_rule_id, fencing_epoch,
       COALESCE(lease_expires_at, '')
FROM effect_intent
WHERE state = ?
  AND (lease_expires_at IS NULL OR lease_expires_at < ?)
  AND (? = 0 OR (COALESCE(lease_expires_at, ''), updated_at, id) > (?, ?, ?))
ORDER BY COALESCE(lease_expires_at, '') ASC, updated_at ASC, id ASC
LIMIT ?`

func (j *Journal) listExpiredStartedBatch(ctx context.Context, cutoff string, hasCursor int, cursorLease, cursorUpdated, cursorID string, limit int) ([]expiredIntentRow, error) {
	rows, err := sqlite.Conn(ctx, j.db).QueryContext(
		ctx, selectExpiredStartedSQL,
		string(StateStarted), cutoff, hasCursor, cursorLease, cursorUpdated, cursorID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("effect: list expired started intents: %w", err)
	}
	defer func() { _ = rows.Close() }()
	batch := make([]expiredIntentRow, 0, limit)
	for rows.Next() {
		row, err := scanExpiredIntentRow(rows)
		if err != nil {
			return nil, fmt.Errorf("effect: scan expired started intent: %w", err)
		}
		batch = append(batch, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("effect: list expired started intents: %w", err)
	}
	return batch, nil
}

func scanExpiredIntentRow(s scanner) (expiredIntentRow, error) {
	var row expiredIntentRow
	var i Intent
	var turnID, toolCallID, requestJSON, receiptJSON, safeErrorCode, retryOf sql.NullString
	var reviewerDecisionID, reviewerRuleID sql.NullString
	var requestRedacted int
	var startedAt, finishedAt, reconciledAt sql.NullString
	var preparedAt, updatedAt string
	err := s.Scan(
		&i.ID, &i.SessionID, &turnID, &toolCallID, &i.IdempotencyKey, &i.Provider, &i.Operation,
		&i.Classification, &i.State, &i.RequestDigest, &requestJSON, &requestRedacted, &receiptJSON,
		&safeErrorCode, &retryOf, &preparedAt, &startedAt, &finishedAt, &reconciledAt, &updatedAt,
		&reviewerDecisionID, &reviewerRuleID, &i.FencingEpoch,
		&row.leaseExpires,
	)
	if err != nil {
		return expiredIntentRow{}, err
	}
	i.TurnID = turnID.String
	i.ToolCallID = toolCallID.String
	i.RequestRedacted = requestRedacted != 0
	i.SafeErrorCode = safeErrorCode.String
	i.RetryOf = retryOf.String
	i.ReviewerDecisionID = reviewerDecisionID.String
	i.ReviewerRuleID = reviewerRuleID.String
	if requestJSON.Valid {
		i.RequestJSON = json.RawMessage(requestJSON.String)
	}
	if receiptJSON.Valid {
		i.ProviderReceipt = json.RawMessage(receiptJSON.String)
	}
	if i.PreparedAt, err = parseTime(preparedAt, "prepared_at"); err != nil {
		return expiredIntentRow{}, err
	}
	if i.UpdatedAt, err = parseTime(updatedAt, "updated_at"); err != nil {
		return expiredIntentRow{}, err
	}
	if err := assignNullableTime(&i.StartedAt, startedAt, "started_at"); err != nil {
		return expiredIntentRow{}, err
	}
	if err := assignNullableTime(&i.FinishedAt, finishedAt, "finished_at"); err != nil {
		return expiredIntentRow{}, err
	}
	if err := assignNullableTime(&i.ReconciledAt, reconciledAt, "reconciled_at"); err != nil {
		return expiredIntentRow{}, err
	}
	row.intent = i
	row.updatedAtText = updatedAt
	return row, nil
}

func (j *Journal) SweepExpired(ctx context.Context, opts SweepOptions) (RecoveryReport, error) {
	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = DefaultSweepBatch
	}
	batchSize = min(batchSize, maxSweepBatch)
	cutoff := FormatFixedWidthTime(j.clock.Now())
	var report RecoveryReport
	hasCursor := 0
	var cursorLease, cursorUpdated, cursorID string
	for range maxSweepPages {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		batch, err := j.listExpiredStartedBatch(ctx, cutoff, hasCursor, cursorLease, cursorUpdated, cursorID, batchSize)
		if err != nil {
			return report, err
		}
		if len(batch) == 0 {
			break
		}
		candidates := make([]Intent, len(batch))
		for i := range batch {
			candidates[i] = batch[i].intent
		}
		report.Scanned += len(candidates)
		var active map[string]bool
		if opts.ActiveCheck != nil {
			active, err = opts.ActiveCheck(ctx, candidates)
			if err != nil {
				return report, err
			}
		}
		for i := range candidates {
			if active[candidates[i].ID] {
				continue
			}
			claimed, err := j.ClaimViaTakeover(ctx, candidates[i].ID)
			if err != nil {
				return report, err
			}
			if claimed {
				report.Claimed++
			}
		}
		last := &batch[len(batch)-1]
		hasCursor = 1
		cursorLease = last.leaseExpires
		cursorUpdated = last.updatedAtText
		cursorID = last.intent.ID
		if len(batch) < batchSize {
			break
		}
	}
	return report, nil
}

type Sweeper struct {
	journal  *Journal
	opts     SweepOptions
	interval time.Duration
	logger   *slog.Logger
}

func NewSweeper(journal *Journal, opts SweepOptions) (*Sweeper, error) {
	if journal == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "effect: sweeper requires a journal", nil)
	}
	interval := opts.Interval
	if interval <= 0 {
		interval = DefaultSweepInterval
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Sweeper{
		journal:  journal,
		opts:     opts,
		interval: interval,
		logger:   logger,
	}, nil
}

func (s *Sweeper) SweepOnce(ctx context.Context) (RecoveryReport, error) {
	report, err := s.journal.SweepExpired(ctx, s.opts)
	if err != nil {
		return report, err
	}
	if report.Scanned > 0 {
		s.logger.InfoContext(ctx, "effect started sweep", "component", "effect", "scanned", report.Scanned, "claimed", report.Claimed)
	}
	return report, nil
}

func (s *Sweeper) Run(ctx context.Context) {
	for {
		timer := s.journal.clock.Timer(s.interval)
		select {
		case <-ctx.Done():
			return
		case <-timer:
			if _, err := s.SweepOnce(ctx); err != nil && ctx.Err() == nil {
				s.logger.WarnContext(ctx, "effect started sweep failed", "component", "effect", "error", err)
			}
		}
	}
}

func (j *Journal) Claim(ctx context.Context, id string) (bool, error) {
	if id == "" {
		return false, codedError(ErrorCodeInvalidArgument, "effect: id must not be empty", nil)
	}
	now := j.clock.Now()
	res, err := sqlite.Conn(ctx, j.db).ExecContext(ctx, `
		UPDATE effect_intent
		SET state = ?, updated_at = ?
		WHERE id = ? AND state = ? AND (lease_expires_at IS NULL OR lease_expires_at < ?)`,
		string(StateUnknown), fmtTime(now), id, string(StateStarted), FormatFixedWidthTime(now),
	)
	if err != nil {
		return false, fmt.Errorf("effect: claim intent %s: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("effect: read claim rows affected: %w", err)
	}
	if affected != 1 {
		return false, nil
	}
	intent, err := j.Get(ctx, id)
	if err != nil {
		return false, err
	}
	j.observe(ctx, intent, "recovered_unknown")
	return true, nil
}

type RecoveryReport struct {
	Scanned int
	Claimed int
	RetryAt time.Time
	Pending []string
}

func (j *Journal) Recover(ctx context.Context) (RecoveryReport, error) {
	return j.recoverStarted(ctx, "")
}

func (j *Journal) RecoverProvider(ctx context.Context, provider string) (RecoveryReport, error) {
	if provider == "" {
		return RecoveryReport{}, codedError(ErrorCodeInvalidArgument, "effect: provider must not be empty", nil)
	}
	return j.recoverStarted(ctx, provider)
}

func (j *Journal) RecoverIntents(ctx context.Context, ids []string) (RecoveryReport, error) {
	if slices.Contains(ids, "") {
		return RecoveryReport{}, codedError(ErrorCodeInvalidArgument, "effect: intent id must not be empty", nil)
	}
	return j.claimExpired(ctx, ids)
}

func (j *Journal) recoverStarted(ctx context.Context, provider string) (RecoveryReport, error) {
	started, err := j.ListByState(ctx, StateStarted, 0)
	if err != nil {
		return RecoveryReport{}, err
	}
	ids := make([]string, 0, len(started))
	for i := range started {
		if provider == "" || started[i].Provider == provider {
			ids = append(ids, started[i].ID)
		}
	}
	return j.claimExpired(ctx, ids)
}

func (j *Journal) claimExpired(ctx context.Context, ids []string) (RecoveryReport, error) {
	report := RecoveryReport{Scanned: len(ids)}
	for _, id := range ids {
		claimed, err := j.Claim(ctx, id)
		if err != nil {
			return report, err
		}
		if claimed {
			report.Claimed++
			continue
		}
		expiresAt, live, err := j.liveLeaseExpiry(ctx, id)
		if err != nil {
			return report, err
		}
		if !live {
			continue
		}
		report.Pending = append(report.Pending, id)
		if expiresAt.After(report.RetryAt) {
			report.RetryAt = expiresAt
		}
	}
	return report, nil
}

func (j *Journal) ValidateResumeEffects(ctx context.Context, sessionID, turnID string, toolCallIDs []string) error {
	if sessionID == "" || turnID == "" {
		return codedError(ErrorCodeInvalidArgument, "effect: session and turn must not be empty", nil)
	}
	if len(toolCallIDs) > 128 {
		return codedError(ErrorCodeInvalidArgument, "effect: too many pending tool calls", nil)
	}
	if len(toolCallIDs) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(toolCallIDs))
	for _, id := range toolCallIDs {
		if id == "" {
			return codedError(ErrorCodeInvalidArgument, "effect: pending tool call id must not be empty", nil)
		}
		if _, exists := seen[id]; exists {
			return codedError(ErrorCodeInvalidArgument, "effect: duplicate pending tool call id", nil)
		}
		seen[id] = struct{}{}
	}

	query := `
	SELECT id, session_id, turn_id, tool_call_id, idempotency_key, provider, operation,
	       classification, state, request_digest, request_json, request_redacted, provider_receipt_json,
	       safe_error_code, retry_of, prepared_at, started_at, finished_at, reconciled_at, updated_at,
	       reviewer_decision_id, reviewer_rule_id, fencing_epoch
	FROM effect_intent
	WHERE session_id = ? AND turn_id = ?
	  AND tool_call_id IN (SELECT value FROM json_each(?))`
	idsJSON, err := json.Marshal(toolCallIDs)
	if err != nil {
		return fmt.Errorf("effect: encode pending tool calls: %w", err)
	}
	rows, err := sqlite.Conn(ctx, j.db).QueryContext(ctx, query, sessionID, turnID, string(idsJSON))
	if err != nil {
		return fmt.Errorf("effect: list pending resume effects: %w", err)
	}
	defer func() { _ = rows.Close() }()
	found := make(map[string]struct{}, len(toolCallIDs))
	var intents []Intent
	for rows.Next() {
		intent, err := scanIntent(rows)
		if err != nil {
			return fmt.Errorf("effect: scan pending resume effect: %w", err)
		}
		found[intent.ToolCallID] = struct{}{}
		intents = append(intents, *intent)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("effect: list pending resume effects: %w", err)
	}
	for _, id := range toolCallIDs {
		if _, exists := found[id]; !exists {
			return codedError(ErrorCodeNotFound, fmt.Sprintf("effect: pending tool call %s not found", id), nil)
		}
	}
	for i := range intents {
		switch intents[i].State {
		case StatePrepared:
			continue
		case StateUnknown:
			return codedError(ErrorCodeUnknown, fmt.Sprintf("effect: pending tool call %s requires reconciliation before resume", intents[i].ToolCallID), nil)
		case StateStarted:
			claimed, err := j.Claim(ctx, intents[i].ID)
			if err != nil {
				return err
			}
			if claimed {
				return codedError(ErrorCodeUnknown, fmt.Sprintf("effect: pending tool call %s requires reconciliation before resume", intents[i].ToolCallID), nil)
			}
			current, err := j.Get(ctx, intents[i].ID)
			if err != nil {
				return err
			}
			if current.State == StateUnknown {
				return codedError(ErrorCodeUnknown, fmt.Sprintf("effect: pending tool call %s requires reconciliation before resume", intents[i].ToolCallID), nil)
			}
			if current.State == StateStarted {
				return codedError(ErrorCodeInProgress, fmt.Sprintf("effect: pending tool call %s is held under a live lease", intents[i].ToolCallID), nil)
			}
			return codedError(ErrorCodeTransitionInvalid, fmt.Sprintf("effect: pending tool call %s changed to %s during recovery", intents[i].ToolCallID, current.State), nil)
		case StateSucceeded, StateFailed:
			return codedError(ErrorCodeTransitionInvalid, fmt.Sprintf("effect: pending tool call %s is already terminal (%s)", intents[i].ToolCallID, intents[i].State), nil)
		default:
			return codedError(ErrorCodeTransitionInvalid, fmt.Sprintf("effect: pending tool call %s has unsupported state %s", intents[i].ToolCallID, intents[i].State), nil)
		}
	}
	return nil
}
