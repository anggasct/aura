package turnstore

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	EventKindSessionForked  = "session.forked.v1"
	DefaultForkMaxEvents    = 10000
	cronSessionPrefix       = "cron:"
	childSessionPrefix      = "child/"
	childColonSessionPrefix = "child:"
)

var (
	forkBase32                = base32.StdEncoding.WithPadding(base32.NoPadding)
	errIdempotentForkConflict = errors.New("idempotent fork conflict")
)

type ForkRequest struct {
	SourceSessionID string
	SourceSequence  uint64
	CallerOwnerID   string
	ExpectedDigest  string
	IdempotencyKey  string
	ChildOrigin     string
	MaxEvents       int
	Now             time.Time
}

type ForkResult struct {
	ForkID            string
	SourceSessionID   string
	ChildSessionID    string
	SourceSequence    uint64
	SourceEventDigest string
	Tainted           bool
	CreatedAt         time.Time
}

type sessionForkedPayload struct {
	ForkID            string `json:"fork_id"`
	SourceSessionID   string `json:"source_session_id"`
	SourceSequence    uint64 `json:"source_sequence"`
	SourceEventDigest string `json:"source_event_digest"`
	Tainted           bool   `json:"tainted"`
}

func isRunSessionID(id string) bool {
	return strings.HasPrefix(id, workflowSessionPrefix) ||
		strings.HasPrefix(id, cronSessionPrefix) ||
		strings.HasPrefix(id, childColonSessionPrefix) ||
		strings.HasPrefix(id, childSessionPrefix)
}

func randomForkToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate fork id: %w", err)
	}
	return strings.ToLower(forkBase32.EncodeToString(raw[:]))[:26], nil
}

func ForkSession(ctx context.Context, db *sql.DB, req *ForkRequest) (*ForkResult, error) {
	if db == nil {
		return nil, errNilArgument("db")
	}
	if req == nil {
		return nil, errNilArgument("request")
	}
	var out *ForkResult
	err := sqlite.RunInTx(ctx, db, func(txCtx context.Context) error {
		var txErr error
		out, txErr = forkSessionInTx(txCtx, sqlite.Conn(txCtx, db), req, false)
		return txErr
	})
	if errors.Is(err, errIdempotentForkConflict) {
		existing, found, lookupErr := lookupIdempotentFork(ctx, sqlite.Conn(ctx, db), req)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if found {
			return existing, nil
		}
		return nil, classify(fmt.Errorf("insert session_fork: %w", err))
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func ForkSessionInTx(ctx context.Context, q sqlite.Querier, req *ForkRequest) (*ForkResult, error) {
	return forkSessionInTx(ctx, q, req, true)
}

func forkSessionInTx(ctx context.Context, q sqlite.Querier, req *ForkRequest, inlineIdempotentFallback bool) (*ForkResult, error) {
	if req == nil {
		return nil, errNilArgument("request")
	}
	if req.CallerOwnerID == "" {
		return nil, errorf(ErrorCodePolicyDenied, "caller owner id is required")
	}
	if req.IdempotencyKey != "" {
		existing, found, err := lookupIdempotentFork(ctx, q, req)
		if err != nil {
			return nil, err
		}
		if found {
			return existing, nil
		}
	}
	if req.SourceSessionID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "source_session_id must not be empty")
	}
	source, err := loadSessionInTx(ctx, q, req.SourceSessionID)
	if err != nil {
		return nil, err
	}
	if source.OwnerID != req.CallerOwnerID {
		return nil, errorf(ErrorCodePolicyDenied, "session access denied")
	}
	if isRunSessionID(source.ID) {
		return nil, errorf(ErrorCodeEventBoundaryInvalid, "run sessions cannot be forked")
	}
	if req.SourceSequence == 0 {
		return nil, errorf(ErrorCodeEventBoundaryInvalid, "source_sequence must be positive")
	}

	segments, err := resolveLineage(ctx, q, source.ID)
	if err != nil {
		return nil, err
	}
	if len(segments)-1 >= MaxForkDepth {
		return nil, errorf(ErrorCodeReplayTooLarge, "fork lineage depth exceeds maximum")
	}
	ancestorEvents, parentCutoff, err := verifyAncestorPrefix(ctx, q, segments)
	if err != nil {
		return nil, err
	}

	maxEvents := req.MaxEvents
	if maxEvents <= 0 {
		maxEvents = DefaultForkMaxEvents
	}
	var prefixEvents []turn.Event
	for i := range ancestorEvents {
		if ancestorEvents[i].Sequence <= req.SourceSequence {
			prefixEvents = append(prefixEvents, ancestorEvents[i])
		}
	}
	if req.SourceSequence > parentCutoff {
		sourceEvents, err := querySegmentEvents(ctx, q, source.ID, parentCutoff, req.SourceSequence)
		if err != nil {
			return nil, err
		}
		prefixEvents = append(prefixEvents, sourceEvents...)
	}
	if len(prefixEvents) == 0 || prefixEvents[len(prefixEvents)-1].Sequence != req.SourceSequence {
		return nil, errorf(ErrorCodeEventBoundaryInvalid, "source_sequence does not exist on source session lineage")
	}
	if len(prefixEvents) > maxEvents {
		return nil, errorf(ErrorCodeReplayTooLarge, "source lineage prefix exceeds max_events")
	}

	sourceDigest, err := ComputeEventRangeDigest(prefixEvents)
	if err != nil {
		return nil, err
	}
	if req.ExpectedDigest != "" && req.ExpectedDigest != sourceDigest {
		return nil, errorf(ErrorCodeReplaySourceChanged, "source session event digest does not match expected digest")
	}

	now := req.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	childToken, err := randomForkToken()
	if err != nil {
		return nil, err
	}
	forkToken, err := randomForkToken()
	if err != nil {
		return nil, err
	}
	childID := forkSessionPrefix + childToken
	forkID := "frk_" + forkToken

	childOrigin := strings.TrimSpace(req.ChildOrigin)
	if childOrigin == "" {
		childOrigin = source.Origin
	}
	childSess := &turn.Session{
		ID:           childID,
		OwnerID:      source.OwnerID,
		AgentID:      source.AgentID,
		Origin:       childOrigin,
		DeliveryMode: source.DeliveryMode,
		ProjectID:    source.ProjectID,
		Metadata:     json.RawMessage(`{}`),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := createSession(ctx, q, childSess); err != nil {
		return nil, err
	}

	sourceSeqDB, err := sequenceToDB(req.SourceSequence)
	if err != nil {
		return nil, err
	}
	var idempArg any
	if req.IdempotencyKey != "" {
		idempArg = req.IdempotencyKey
	}
	_, err = q.ExecContext(ctx,
		`INSERT INTO session_fork (id, source_session_id, child_session_id, source_sequence, source_event_digest, idempotency_key, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		forkID, source.ID, childID, sourceSeqDB, sourceDigest, idempArg, sqlite.FormatTime(now),
	)
	if err != nil {
		if req.IdempotencyKey != "" && isConstraintUnique(err) {
			if !inlineIdempotentFallback {
				return nil, fmt.Errorf("%w: %w", errIdempotentForkConflict, err)
			}
			if _, delErr := q.ExecContext(ctx, `DELETE FROM session WHERE id = ?`, childID); delErr != nil {
				return nil, classify(fmt.Errorf("cleanup speculative fork session %s: %w", childID, delErr))
			}
			existing, found, lookupErr := lookupIdempotentFork(ctx, q, req)
			if lookupErr != nil {
				return nil, lookupErr
			}
			if found {
				return existing, nil
			}
		}
		return nil, classify(fmt.Errorf("insert session_fork: %w", err))
	}

	taintMark, tainted, err := resolveLineageTaint(ctx, q, segments, req.SourceSequence, source.OwnerID)
	if err != nil {
		return nil, err
	}

	nextSeq := req.SourceSequence + 1
	if tainted {
		nextSeqDB, err := sequenceToDB(nextSeq)
		if err != nil {
			return nil, err
		}
		propagated := taintMark
		propagated.AtSequence = nextSeqDB
		markPayload, err := turn.EncodeTaintMark(propagated)
		if err != nil {
			return nil, fmt.Errorf("encode propagated taint mark: %w", err)
		}
		taintEvID, err := randomForkToken()
		if err != nil {
			return nil, err
		}
		if err := appendEvent(ctx, q, &turn.Event{
			ID:            "ev_" + taintEvID,
			SessionID:     childID,
			Sequence:      nextSeq,
			TurnID:        "",
			InvocationID:  forkID,
			Author:        "system",
			Kind:          turn.EventKindSessionTainted,
			SchemaVersion: 1,
			Payload:       markPayload,
			CreatedAt:     now,
		}); err != nil {
			return nil, err
		}
		nextSeq++
	}

	forkedPayload, err := json.Marshal(sessionForkedPayload{
		ForkID:            forkID,
		SourceSessionID:   source.ID,
		SourceSequence:    req.SourceSequence,
		SourceEventDigest: sourceDigest,
		Tainted:           tainted,
	})
	if err != nil {
		return nil, fmt.Errorf("encode session.forked.v1 payload: %w", err)
	}
	forkEvID, err := randomForkToken()
	if err != nil {
		return nil, err
	}
	if err := appendEvent(ctx, q, &turn.Event{
		ID:            "ev_" + forkEvID,
		SessionID:     childID,
		Sequence:      nextSeq,
		TurnID:        "",
		InvocationID:  forkID,
		Author:        "system",
		Kind:          EventKindSessionForked,
		SchemaVersion: 1,
		Payload:       forkedPayload,
		CreatedAt:     now,
	}); err != nil {
		return nil, err
	}

	return &ForkResult{
		ForkID:            forkID,
		SourceSessionID:   source.ID,
		ChildSessionID:    childID,
		SourceSequence:    req.SourceSequence,
		SourceEventDigest: sourceDigest,
		Tainted:           tainted,
		CreatedAt:         now,
	}, nil
}

func resolveLineageTaint(ctx context.Context, q sqlite.Querier, segments []LineageSegment, sourceSeq uint64, ownerID string) (turn.TaintMark, bool, error) {
	if len(segments) == 0 {
		return turn.TaintMark{}, false, nil
	}
	cutoffs := make([]uint64, len(segments))
	cutoffs[len(segments)-1] = sourceSeq
	for i := len(segments) - 2; i >= 0; i-- {
		cutoffs[i] = min(cutoffs[i+1], segments[i].MaxSequence)
	}
	var best turn.TaintMark
	found := false
	for i := range segments {
		mark, ok, err := querySessionTaintAt(ctx, q, segments[i].SessionID, cutoffs[i], ownerID)
		if err != nil {
			return turn.TaintMark{}, false, err
		}
		if ok && !found {
			best = mark
			found = true
		}
	}
	return best, found, nil
}

func loadSessionInTx(ctx context.Context, q sqlite.Querier, id string) (turn.Session, error) {
	var sess turn.Session
	var deliveryMode, metadata, createdAt, updatedAt string
	var projectID sql.NullString
	err := q.QueryRowContext(ctx,
		`SELECT id, owner_id, agent_id, origin, delivery_mode, project_id, metadata_json, created_at, updated_at FROM session WHERE id = ?`, id,
	).Scan(&sess.ID, &sess.OwnerID, &sess.AgentID, &sess.Origin, &deliveryMode, &projectID, &metadata, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return turn.Session{}, errorf(ErrorCodeSessionNotFound, "session not found")
	}
	if err != nil {
		return turn.Session{}, classify(fmt.Errorf("get session %s: %w", id, err))
	}
	sess.DeliveryMode = turn.DeliveryMode(deliveryMode)
	if projectID.Valid {
		sess.ProjectID = projectID.String
	}
	sess.Metadata = json.RawMessage(metadata)
	if sess.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt); err != nil {
		return turn.Session{}, fmt.Errorf("parse created_at for session %s: %w", id, err)
	}
	if sess.UpdatedAt, err = time.Parse(time.RFC3339Nano, updatedAt); err != nil {
		return turn.Session{}, fmt.Errorf("parse updated_at for session %s: %w", id, err)
	}
	return sess, nil
}

func lookupIdempotentFork(ctx context.Context, q sqlite.Querier, req *ForkRequest) (*ForkResult, bool, error) {
	var forkID, sourceID, childID, digest, createdAtRaw string
	var sourceSeqDB int64
	err := q.QueryRowContext(ctx,
		`SELECT id, source_session_id, child_session_id, source_sequence, source_event_digest, created_at
		 FROM session_fork
		 WHERE idempotency_key = ?`,
		req.IdempotencyKey,
	).Scan(&forkID, &sourceID, &childID, &sourceSeqDB, &digest, &createdAtRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, classify(fmt.Errorf("lookup idempotent fork: %w", err))
	}
	existingSource, err := loadSessionInTx(ctx, q, sourceID)
	if err != nil {
		return nil, false, err
	}
	if existingSource.OwnerID != req.CallerOwnerID {
		return nil, false, errorf(ErrorCodePolicyDenied, "session access denied")
	}
	sourceSeq, err := sequenceFromDB(sourceSeqDB)
	if err != nil {
		return nil, false, errorf(ErrorCodeReplayEventInvalid, "invalid source_sequence in session_fork")
	}
	if sourceID != req.SourceSessionID || sourceSeq != req.SourceSequence || (req.ExpectedDigest != "" && req.ExpectedDigest != digest) {
		return nil, false, errorf(ErrorCodeReplaySourceChanged, "idempotency_key already used for a different fork boundary")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, createdAtRaw)
	if err != nil {
		return nil, false, fmt.Errorf("parse fork created_at: %w", err)
	}
	nextSeqDB, err := sequenceToDB(sourceSeq + 1)
	if err != nil {
		return nil, false, err
	}
	tainted := rowExists(ctx, q,
		`SELECT 1 FROM runtime_event WHERE session_id = ? AND kind = ? AND sequence = ? LIMIT 1`,
		childID, turn.EventKindSessionTainted, nextSeqDB,
	)
	return &ForkResult{
		ForkID:            forkID,
		SourceSessionID:   sourceID,
		ChildSessionID:    childID,
		SourceSequence:    sourceSeq,
		SourceEventDigest: digest,
		Tainted:           tainted,
		CreatedAt:         createdAt,
	}, true, nil
}
