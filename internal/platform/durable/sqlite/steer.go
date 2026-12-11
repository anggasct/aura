package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	runtimesessions "github.com/anggasct/aura/internal/platform/turn/sessions"
)

const (
	steerStatePending   = "pending"
	steerStateConsumed  = "consumed"
	steerStatePromoted  = "promoted"
	steerStateCancelled = "cancelled"
)

func generateSteerID() string {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("steer-%d", time.Now().UTC().UnixNano())
	}
	return "steer-" + hex.EncodeToString(buf[:])
}

func normalizeSteerID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > turn.MaxSteerIDLength {
		return generateSteerID()
	}
	return trimmed
}

func readSessionDeliveryMode(ctx context.Context, q dbsqlite.Querier, sessionID string) (turn.DeliveryMode, error) {
	var raw string
	err := q.QueryRowContext(ctx, `SELECT delivery_mode FROM session WHERE id = ?`, sessionID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return turn.DeliveryModeDefault, nil
	}
	if err != nil {
		return turn.DeliveryModeDefault, fmt.Errorf("durable session admit: read delivery mode: %w", err)
	}
	return turn.DeliveryMode(raw), nil
}

type heldTurnRow struct {
	turnID        string
	state         string
	sequence      uint64
	grantSequence uint64
	desc          runtimesessions.Descriptor
}

func loadHeldTurnRows(ctx context.Context, q dbsqlite.Querier, sessionID string) (active *heldTurnRow, queued []heldTurnRow, err error) {
	rows, err := q.QueryContext(ctx, `SELECT turn_id, state, sequence, grant_sequence, descriptor_json
FROM durable_session_turn
WHERE session_id = ?
ORDER BY CASE state WHEN 'active' THEN 0 ELSE 1 END, CASE WHEN grant_sequence > 0 THEN grant_sequence ELSE sequence END ASC, sequence ASC`, sessionID)
	if err != nil {
		return nil, nil, fmt.Errorf("durable session admit: read held turns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var row heldTurnRow
		var descriptorJSON string
		if err := rows.Scan(&row.turnID, &row.state, &row.sequence, &row.grantSequence, &descriptorJSON); err != nil {
			return nil, nil, fmt.Errorf("durable session admit: scan held turn: %w", err)
		}
		desc, err := decodeDescriptor(descriptorJSON)
		if err != nil {
			return nil, nil, fmt.Errorf("durable session admit: %w", err)
		}
		row.desc = desc
		if row.state == turnStateActive {
			copied := row
			active = &copied
		} else {
			queued = append(queued, row)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("durable session admit: iterate held turns: %w", err)
	}
	return active, queued, nil
}

func lookupSteerReplay(ctx context.Context, q dbsqlite.Querier, sessionID, originalID string) (runtimesessions.AdmitResult, bool, error) {
	var id, targetTurnID, state, promotedTurnID string
	var seq uint64
	err := q.QueryRowContext(ctx,
		`SELECT id, target_turn_id, sequence, state, promoted_turn_id
FROM durable_session_steer WHERE id = ? AND session_id = ?`, originalID, sessionID,
	).Scan(&id, &targetTurnID, &seq, &state, &promotedTurnID)
	if errors.Is(err, sql.ErrNoRows) {
		return runtimesessions.AdmitResult{}, false, nil
	}
	if err != nil {
		return runtimesessions.AdmitResult{}, false, fmt.Errorf("durable session admit: read steer replay: %w", err)
	}
	if state == steerStatePromoted && promotedTurnID != "" {
		return runtimesessions.AdmitResult{Replayed: true, OriginalTurnID: promotedTurnID}, true, nil
	}
	var evID, author, payloadJSON, createdAt string
	err = q.QueryRowContext(ctx,
		`SELECT id, author, payload_json, created_at FROM runtime_event WHERE session_id = ? AND sequence = ?`, sessionID, seq,
	).Scan(&evID, &author, &payloadJSON, &createdAt)
	if err != nil {
		return runtimesessions.AdmitResult{}, false, fmt.Errorf("durable session admit: read steer event: %w", err)
	}
	return runtimesessions.AdmitResult{
		Replayed:         true,
		Steered:          true,
		SteerID:          id,
		SteerEventID:     evID,
		SteerEventAuthor: author,
		TargetTurnID:     targetTurnID,
		Sequence:         seq,
		EventPayload:     json.RawMessage(payloadJSON),
		EventCreatedAt:   createdAt,
	}, true, nil
}

func countPendingSteers(ctx context.Context, q dbsqlite.Querier, sessionID, targetTurnID string) (int, error) {
	var count int
	if err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM durable_session_steer WHERE session_id = ? AND target_turn_id = ? AND state = ?`,
		sessionID, targetTurnID, steerStatePending,
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("durable session admit: count pending steers: %w", err)
	}
	return count, nil
}

func descriptorInputParts(parts []runtimesessions.Part) []runtimeingress.InputPart {
	out := make([]runtimeingress.InputPart, len(parts))
	for i := range parts {
		out[i] = runtimeingress.InputPart{
			Text:   parts[i].Text,
			Image:  parts[i].Image,
			Audio:  parts[i].Audio,
			Source: runtimeingress.PartSource(parts[i].Source),
			Detail: parts[i].Detail,
		}
	}
	return out
}

func (a *admission) admitSteer(ctx context.Context, active *heldTurnRow, steerID string) (runtimesessions.AdmitResult, bool, error) {
	desc := &a.req.Turn
	maxSteers := a.req.MaxPendingSteers
	if maxSteers <= 0 {
		maxSteers = turn.DefaultMaxPendingSteers
	}
	pending, err := countPendingSteers(ctx, a.q, desc.SessionID, active.turnID)
	if err != nil {
		return runtimesessions.AdmitResult{}, false, err
	}
	if pending >= maxSteers {
		return runtimesessions.AdmitResult{Overloaded: true}, false, nil
	}
	sequence, err := a.turns.AllocateSequence(ctx, desc.SessionID)
	if err != nil {
		return runtimesessions.AdmitResult{}, false, fmt.Errorf("durable session admit: %w", err)
	}
	payload, err := turn.EncodeSteerPayload(&turn.SteerPayload{
		SteerID:        steerID,
		TargetTurnID:   active.turnID,
		PrincipalID:    desc.PrincipalID,
		Origin:         desc.Origin,
		IdempotencyKey: desc.IdempotencyKey,
		TextPreview:    turn.SteerTextPreview(descriptorInputParts(desc.Parts)),
		PartCount:      len(desc.Parts),
		InputTainted:   desc.InputTainted,
	})
	if err != nil {
		return runtimesessions.AdmitResult{}, false, fmt.Errorf("durable session admit: encode steer payload: %w", err)
	}
	eventID := strings.TrimSpace(a.req.SteerEventID)
	if eventID == "" {
		eventID = a.req.AcceptedEventID
	}
	ev := &turn.Event{
		ID:            eventID,
		SessionID:     desc.SessionID,
		Sequence:      sequence,
		TurnID:        active.turnID,
		Author:        desc.PrincipalID,
		Kind:          turn.EventKindTurnSteered,
		SchemaVersion: acceptedEventSchemaVersion,
		Payload:       payload,
		CreatedAt:     a.now,
	}
	if err := a.turns.AppendEvent(ctx, ev); err != nil {
		return runtimesessions.AdmitResult{}, false, fmt.Errorf("durable session admit: %w", err)
	}
	descriptorJSON, err := json.Marshal(desc)
	if err != nil {
		return runtimesessions.AdmitResult{}, false, fmt.Errorf("durable session admit: encode steer descriptor: %w", err)
	}
	stamp := a.now.Format(time.RFC3339Nano)
	if _, err := a.q.ExecContext(ctx,
		`INSERT INTO durable_session_steer (id, session_id, target_turn_id, sequence, state, descriptor_json, consumed_step, promoted_turn_id, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, 0, '', ?, ?)`,
		steerID, desc.SessionID, active.turnID, sequence, steerStatePending, string(descriptorJSON), stamp, stamp,
	); err != nil {
		return runtimesessions.AdmitResult{}, false, fmt.Errorf("durable session admit: write steer: %w", err)
	}
	return runtimesessions.AdmitResult{
		Steered:        true,
		SteerID:        steerID,
		TargetTurnID:   active.turnID,
		Sequence:       sequence,
		EventPayload:   payload,
		EventCreatedAt: stamp,
	}, true, nil
}

func cancelPendingSteersForTurn(ctx context.Context, q dbsqlite.Querier, sessionID, targetTurnID string, now time.Time) error {
	_, err := q.ExecContext(ctx,
		`UPDATE durable_session_steer SET state = ?, updated_at = ?
WHERE session_id = ? AND target_turn_id = ? AND state = ?`,
		steerStateCancelled, now.UTC().Format(time.RFC3339Nano), sessionID, targetTurnID, steerStatePending,
	)
	if err != nil {
		return fmt.Errorf("cancel pending steers: %w", err)
	}
	return nil
}

func cancelPendingSteersForSession(ctx context.Context, q dbsqlite.Querier, sessionID string, now time.Time) error {
	_, err := q.ExecContext(ctx,
		`UPDATE durable_session_steer SET state = ?, updated_at = ?
WHERE session_id = ? AND state = ?`,
		steerStateCancelled, now.UTC().Format(time.RFC3339Nano), sessionID, steerStatePending,
	)
	if err != nil {
		return fmt.Errorf("cancel session pending steers: %w", err)
	}
	return nil
}

func (a *admission) cancelInterruptibleQueued(ctx context.Context, queued []heldTurnRow) ([]runtimesessions.CancelledTurn, int, error) {
	desc := &a.req.Turn
	var cancelled []runtimesessions.CancelledTurn
	for i := range queued {
		row := queued[i]
		if !runtimesessions.CanInterrupt(&row.desc, desc) {
			continue
		}
		if _, err := a.q.ExecContext(ctx, `DELETE FROM durable_session_turn WHERE turn_id = ?`, row.turnID); err != nil {
			return nil, 0, fmt.Errorf("durable session admit: delete interrupted queued turn: %w", err)
		}
		if err := cancelPendingSteersForTurn(ctx, a.q, desc.SessionID, row.turnID, a.now); err != nil {
			return nil, 0, fmt.Errorf("durable session admit: %w", err)
		}
		seq, err := a.turns.AllocateSequence(ctx, desc.SessionID)
		if err != nil {
			return nil, 0, fmt.Errorf("durable session admit: %w", err)
		}
		cancelPayload, mErr := json.Marshal(struct {
			Reason  string `json:"reason"`
			AgentID string `json:"agent_id,omitempty"`
		}{
			Reason:  "turn interrupted",
			AgentID: desc.AgentID,
		})
		if mErr != nil {
			cancelPayload = json.RawMessage(`{"reason":"turn interrupted"}`)
		}
		ev := turn.Event{
			ID:            row.turnID + "-cancel",
			SessionID:     desc.SessionID,
			Sequence:      seq,
			TurnID:        row.turnID,
			Author:        turn.AuthorSystem,
			Kind:          turn.EventKindTurnCancelled,
			SchemaVersion: acceptedEventSchemaVersion,
			Payload:       cancelPayload,
			CreatedAt:     a.now,
		}
		if err := a.turns.AppendEvent(ctx, &ev); err != nil {
			return nil, 0, fmt.Errorf("durable session admit: %w", err)
		}
		cancelled = append(cancelled, runtimesessions.CancelledTurn{
			TurnID: row.turnID,
			Event:  ev,
		})
	}
	return cancelled, len(cancelled), nil
}

func (s *SessionStore) ConsumePendingSteers(ctx context.Context, sessionID, targetTurnID string, step, limit int) ([]runtimesessions.SteerMessage, error) {
	if sessionID == "" {
		return nil, invalidArgument("consume pending steers requires a session id")
	}
	if targetTurnID == "" {
		return nil, invalidArgument("consume pending steers requires a target turn id")
	}
	if step <= 0 {
		return nil, invalidArgument("consume pending steers requires a positive step")
	}
	if limit <= 0 {
		return nil, invalidArgument("consume pending steers requires a positive limit")
	}
	var out []runtimesessions.SteerMessage
	err := s.inTx(ctx, func(ctx context.Context, q dbsqlite.Querier) (bool, error) {
		existing, err := loadSteersForStep(ctx, q, sessionID, targetTurnID, step)
		if err != nil {
			return false, err
		}
		if len(existing) > 0 {
			out = existing
			return false, nil
		}
		var activeExists bool
		if err := q.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM durable_session_turn WHERE session_id = ? AND turn_id = ? AND state = ?)`,
			sessionID, targetTurnID, turnStateActive,
		).Scan(&activeExists); err != nil {
			return false, fmt.Errorf("consume pending steers: check active turn: %w", err)
		}
		if !activeExists {
			return false, nil
		}
		pending, err := loadPendingSteers(ctx, q, sessionID, targetTurnID, limit)
		if err != nil {
			return false, err
		}
		if len(pending) == 0 {
			return false, nil
		}
		stamp := s.clock.Now().UTC().Format(time.RFC3339Nano)
		for i := range pending {
			if _, err := q.ExecContext(ctx,
				`UPDATE durable_session_steer SET state = ?, consumed_step = ?, updated_at = ? WHERE id = ? AND state = ?`,
				steerStateConsumed, step, stamp, pending[i].SteerID, steerStatePending,
			); err != nil {
				return false, fmt.Errorf("consume pending steers: mark consumed: %w", err)
			}
		}
		out = pending
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func loadSteersForStep(ctx context.Context, q dbsqlite.Querier, sessionID, targetTurnID string, step int) ([]runtimesessions.SteerMessage, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT id, sequence, descriptor_json, created_at FROM durable_session_steer
WHERE session_id = ? AND target_turn_id = ? AND state = ? AND consumed_step = ?
ORDER BY sequence ASC`,
		sessionID, targetTurnID, steerStateConsumed, step,
	)
	if err != nil {
		return nil, fmt.Errorf("consume pending steers: read consumed step: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanSteerRows(rows)
}

func loadPendingSteers(ctx context.Context, q dbsqlite.Querier, sessionID, targetTurnID string, limit int) ([]runtimesessions.SteerMessage, error) {
	query := `SELECT id, sequence, descriptor_json, created_at FROM durable_session_steer
WHERE session_id = ? AND target_turn_id = ? AND state = ?
ORDER BY sequence ASC`
	args := []any{sessionID, targetTurnID, steerStatePending}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read pending steers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	return scanSteerRows(rows)
}

func scanSteerRows(rows *sql.Rows) ([]runtimesessions.SteerMessage, error) {
	var out []runtimesessions.SteerMessage
	for rows.Next() {
		var msg runtimesessions.SteerMessage
		var rawDesc string
		if err := rows.Scan(&msg.SteerID, &msg.Sequence, &rawDesc, &msg.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan steer row: %w", err)
		}
		desc, err := decodeDescriptor(rawDesc)
		if err != nil {
			return nil, fmt.Errorf("decode steer descriptor: %w", err)
		}
		msg.Descriptor = desc
		out = append(out, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate steer rows: %w", err)
	}
	return out, nil
}

type steerGroupKey struct {
	principalID    string
	principalClass string
	origin         string
	agentID        string
}

func groupKeyOf(d *runtimesessions.Descriptor) steerGroupKey {
	agentID := strings.TrimSpace(d.AgentID)
	if agentID == "" {
		agentID = "main"
	}
	return steerGroupKey{
		principalID:    d.PrincipalID,
		principalClass: d.PrincipalClass,
		origin:         d.Origin,
		agentID:        agentID,
	}
}

func (s *SessionStore) promotePendingSteers(ctx context.Context, q dbsqlite.Querier, sessionID, targetTurnID string, now time.Time) error {
	pending, err := loadPendingSteers(ctx, q, sessionID, targetTurnID, 0)
	if err != nil {
		return fmt.Errorf("durable session release: %w", err)
	}
	if len(pending) == 0 {
		return nil
	}
	var groups [][]runtimesessions.SteerMessage
	for i := range pending {
		key := groupKeyOf(&pending[i].Descriptor)
		if len(groups) == 0 || groupKeyOf(&groups[len(groups)-1][0].Descriptor) != key {
			groups = append(groups, []runtimesessions.SteerMessage{pending[i]})
		} else {
			groups[len(groups)-1] = append(groups[len(groups)-1], pending[i])
		}
	}
	stamp := now.UTC().Format(time.RFC3339Nano)
	for _, group := range groups {
		first := group[0]
		last := group[len(group)-1]
		promotedTurnID := "steer-turn-" + first.SteerID
		desc := first.Descriptor
		desc.TurnID = promotedTurnID
		desc.SessionID = sessionID
		desc.IdempotencyKey = ""
		if len(last.Descriptor.ReplyContext) > 0 {
			desc.ReplyContext = append(json.RawMessage(nil), last.Descriptor.ReplyContext...)
		}
		if last.Descriptor.TraceParent != "" {
			desc.TraceParent = last.Descriptor.TraceParent
		}
		var parts []runtimesessions.Part
		for i := range group {
			parts = append(parts, group[i].Descriptor.Parts...)
			if group[i].Descriptor.InputTainted {
				desc.InputTainted = true
				if desc.InputTaintSource == "" && group[i].Descriptor.InputTaintSource != "" {
					desc.InputTaintSource = group[i].Descriptor.InputTaintSource
				}
			}
			if desc.UntrustedContext == nil && group[i].Descriptor.UntrustedContext != nil {
				desc.UntrustedContext = group[i].Descriptor.UntrustedContext
			}
			if group[i].Descriptor.RequireRecall {
				desc.RequireRecall = true
			}
		}
		desc.Parts = parts

		payload, err := turn.AcceptedPayload(desc.Origin, desc.PrincipalID, desc.AgentID, desc.Persona)
		if err != nil {
			return fmt.Errorf("durable session release: encode promoted accepted payload: %w", err)
		}
		seq, err := s.turns.AllocateSequence(ctx, sessionID)
		if err != nil {
			return fmt.Errorf("durable session release: %w", err)
		}
		accepted := &turn.Event{
			ID:            promotedTurnID + "-accepted",
			SessionID:     sessionID,
			Sequence:      seq,
			TurnID:        promotedTurnID,
			Author:        desc.PrincipalID,
			Kind:          turn.EventKindTurnAccepted,
			SchemaVersion: acceptedEventSchemaVersion,
			Payload:       payload,
			CreatedAt:     now.UTC(),
		}
		if err := s.turns.AppendEvent(ctx, accepted); err != nil {
			return fmt.Errorf("durable session release: %w", err)
		}
		descJSON, err := json.Marshal(&desc)
		if err != nil {
			return fmt.Errorf("durable session release: encode promoted descriptor: %w", err)
		}
		if _, err := q.ExecContext(ctx,
			`INSERT INTO durable_session_turn (turn_id, session_id, sequence, grant_sequence, state, descriptor_json, deadline, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			promotedTurnID, sessionID, seq, first.Sequence, turnStateQueued, string(descJSON), deadlineColumn(desc.Deadline), stamp, stamp,
		); err != nil {
			return fmt.Errorf("durable session release: insert promoted turn: %w", err)
		}
		for i := range group {
			if _, err := q.ExecContext(ctx,
				`UPDATE durable_session_steer SET state = ?, promoted_turn_id = ?, updated_at = ? WHERE id = ? AND state = ?`,
				steerStatePromoted, promotedTurnID, stamp, group[i].SteerID, steerStatePending,
			); err != nil {
				return fmt.Errorf("durable session release: mark steer promoted: %w", err)
			}
		}
	}
	return nil
}
