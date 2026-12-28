package turnstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

type SessionDeleteHook func(ctx context.Context, ownerID string, deletedSessionIDs []string) error

type TurnStore struct {
	db             *sql.DB
	hooksMu        sync.RWMutex
	preDeleteHooks []SessionDeleteHook
	deleteHooks    []SessionDeleteHook
}

func NewTurnStore(db *sql.DB) *TurnStore {
	return &TurnStore{db: db}
}

func (s *TurnStore) RegisterPreSessionDeleteHook(hook SessionDeleteHook) {
	if s == nil || hook == nil {
		return
	}
	s.hooksMu.Lock()
	s.preDeleteHooks = append(s.preDeleteHooks, hook)
	s.hooksMu.Unlock()
}

func (s *TurnStore) snapshotPreSessionDeleteHooks() []SessionDeleteHook {
	if s == nil {
		return nil
	}
	s.hooksMu.RLock()
	defer s.hooksMu.RUnlock()
	if len(s.preDeleteHooks) == 0 {
		return nil
	}
	hooks := make([]SessionDeleteHook, len(s.preDeleteHooks))
	copy(hooks, s.preDeleteHooks)
	return hooks
}

func (s *TurnStore) RegisterSessionDeleteHook(hook SessionDeleteHook) {
	if s == nil || hook == nil {
		return
	}
	s.hooksMu.Lock()
	s.deleteHooks = append(s.deleteHooks, hook)
	s.hooksMu.Unlock()
}

func (s *TurnStore) snapshotSessionDeleteHooks() []SessionDeleteHook {
	if s == nil {
		return nil
	}
	s.hooksMu.RLock()
	defer s.hooksMu.RUnlock()
	if len(s.deleteHooks) == 0 {
		return nil
	}
	hooks := make([]SessionDeleteHook, len(s.deleteHooks))
	copy(hooks, s.deleteHooks)
	return hooks
}

func (s *TurnStore) ListSessionEvents(ctx context.Context, sessionID string, filter turn.EventFilter) ([]turn.Event, error) {
	if filter.Limit < 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	after, err := sequenceToDB(filter.AfterSequence)
	if err != nil {
		return nil, err
	}
	query := `SELECT ` + selectRuntimeEventColumns + ` FROM runtime_event WHERE session_id = ? AND sequence > ?`
	args := []any{sessionID, after}
	if filter.Kind != "" {
		query += ` AND kind = ?`
		args = append(args, filter.Kind)
	}
	if filter.IDPrefix != "" {
		query += ` AND substr(id, 1, ?) = ?`
		args = append(args, utf8.RuneCountInString(filter.IDPrefix), filter.IDPrefix)
	}
	if filter.Tail && filter.Limit > 0 {
		query += ` ORDER BY sequence DESC LIMIT ?`
		args = append(args, filter.Limit)
	} else {
		query += ` ORDER BY sequence ASC`
		if filter.Limit > 0 {
			query += ` LIMIT ?`
			args = append(args, filter.Limit)
		}
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classify(fmt.Errorf("list events for session %s: %w", sessionID, err))
	}
	defer func() { _ = rows.Close() }()

	var events []turn.Event
	for rows.Next() {
		e, err := scanRuntimeEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("list events for session %s: %w", sessionID, err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("list events for session %s: %w", sessionID, err))
	}
	if filter.Tail && filter.Limit > 0 {
		slices.Reverse(events)
	}
	return events, nil
}

func (s *TurnStore) CreateSession(ctx context.Context, sess *turn.Session) error {
	return createSession(ctx, sqlite.Conn(ctx, s.db), sess)
}

func (s *TurnStore) Get(ctx context.Context, sessionID string) (turn.Session, error) {
	return NewSessionService(s.db).Get(ctx, sessionID)
}

func (s *TurnStore) AllocateSequence(ctx context.Context, sessionID string) (uint64, error) {
	if sessionID == "" {
		return 0, fault.New(ErrorCodeInvalidArgument, "session id must not be empty")
	}
	q := sqlite.Conn(ctx, s.db)
	if !rowExists(ctx, q, `SELECT 1 FROM session WHERE id = ?`, sessionID) {
		return 0, fault.New(ErrorCodeSessionNotFound, "session does not exist")
	}
	sequence, err := assignNextSequence(ctx, q, sessionID)
	if err != nil {
		return 0, classify(fmt.Errorf("allocate sequence: %w", err))
	}
	return sequence, nil
}

func (s *TurnStore) AppendEvent(ctx context.Context, e *turn.Event) error {
	if e == nil {
		return errNilArgument("event")
	}
	return appendEvent(ctx, sqlite.Conn(ctx, s.db), e)
}

func (s *TurnStore) ClaimDedupe(ctx context.Context, claim *turn.DedupeClaim) (originalTurnID string, created bool, err error) {
	return claimDedupe(ctx, sqlite.Conn(ctx, s.db), claim)
}

func (s *TurnStore) TurnUsed(ctx context.Context, turnID string) (bool, error) {
	var used bool
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM runtime_event WHERE turn_id = ?)`, turnID,
	).Scan(&used); err != nil {
		return false, classify(fmt.Errorf("read turn use %s: %w", turnID, err))
	}
	return used, nil
}

func (s *TurnStore) SessionOwner(ctx context.Context, sessionID string) (string, error) {
	if s == nil || s.db == nil {
		return "", fault.New(ErrorCodeInvalidArgument, "turn store requires a database")
	}
	var ownerID string
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT owner_id FROM session WHERE id = ?`, sessionID,
	).Scan(&ownerID); err != nil {
		return "", classify(fmt.Errorf("read session %s owner: %w", sessionID, err))
	}
	return ownerID, nil
}

type SessionMeta struct {
	ID        string
	OwnerID   string
	AgentID   string
	Title     string
	ProjectID string
	Origin    string
}

func (s *TurnStore) SessionMetaByIDs(ctx context.Context, ownerID string, ids []string) (map[string]SessionMeta, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "turn store requires a database")
	}
	if len(ids) == 0 {
		return map[string]SessionMeta{}, nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("encode session ids: %w", err)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id, owner_id, agent_id, COALESCE(title, ''), COALESCE(project_id, ''), origin
		 FROM session
		 WHERE owner_id = ? AND id IN (SELECT value FROM json_each(?))`,
		ownerID, string(encoded),
	)
	if err != nil {
		return nil, classify(fmt.Errorf("read session meta: %w", err))
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]SessionMeta, len(ids))
	for rows.Next() {
		var m SessionMeta
		if err := rows.Scan(&m.ID, &m.OwnerID, &m.AgentID, &m.Title, &m.ProjectID, &m.Origin); err != nil {
			return nil, classify(fmt.Errorf("scan session meta: %w", err))
		}
		out[m.ID] = m
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("iterate session meta: %w", err))
	}
	return out, nil
}

func (s *TurnStore) SessionIDs(ctx context.Context, ownerID string, runSessions bool) ([]string, error) {
	query := `SELECT id FROM session WHERE owner_id = ? AND NOT ` + runSessionPredicate
	if runSessions {
		query = `SELECT id FROM session WHERE owner_id = ? AND ` + runSessionPredicate
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, ownerID)
	if err != nil {
		return nil, classify(fmt.Errorf("read session ids: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, classify(fmt.Errorf("scan session id: %w", err))
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("read session ids: %w", err))
	}
	return ids, nil
}

func (s *TurnStore) FilterSessions(ctx context.Context, ownerID string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("encode session ids: %w", err)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id FROM session WHERE owner_id = ? AND id IN (SELECT value FROM json_each(?))`,
		ownerID, string(encoded),
	)
	if err != nil {
		return nil, classify(fmt.Errorf("filter sessions: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var found []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, classify(fmt.Errorf("scan filtered session: %w", err))
		}
		found = append(found, id)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("filter sessions: %w", err))
	}
	return found, nil
}

func (s *TurnStore) DeleteSessionsByID(ctx context.Context, ownerID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return fmt.Errorf("encode session ids: %w", err)
	}
	hooks := s.snapshotSessionDeleteHooks()
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var matched []string
		if err := func() error {
			rows, qErr := conn.QueryContext(txCtx,
				`SELECT id FROM session WHERE owner_id = ? AND id IN (SELECT value FROM json_each(?))`,
				ownerID, string(encoded),
			)
			if qErr != nil {
				return classify(fmt.Errorf("select sessions for delete: %w", qErr))
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var id string
				if sErr := rows.Scan(&id); sErr != nil {
					return classify(fmt.Errorf("scan session for delete: %w", sErr))
				}
				matched = append(matched, id)
			}
			if rErr := rows.Err(); rErr != nil {
				return classify(fmt.Errorf("iterate sessions for delete: %w", rErr))
			}
			return nil
		}(); err != nil {
			return err
		}
		if len(matched) == 0 {
			return nil
		}
		if _, err := conn.ExecContext(txCtx,
			`DELETE FROM session WHERE owner_id = ? AND id IN (SELECT value FROM json_each(?))`,
			ownerID, string(encoded),
		); err != nil {
			return classify(fmt.Errorf("delete sessions: %w", err))
		}
		for _, hook := range hooks {
			if err := hook(txCtx, ownerID, matched); err != nil {
				return err
			}
		}
		return nil
	})
}

type acceptedTurnPair struct {
	SessionID string `json:"session_id"`
	TurnID    string `json:"turn_id"`
}

func (s *TurnStore) AcceptedTurns(ctx context.Context, turns []turn.SessionTurn) ([]turn.SessionTurn, error) {
	if len(turns) == 0 {
		return nil, nil
	}
	pairs := make([]acceptedTurnPair, len(turns))
	for i, t := range turns {
		pairs[i] = acceptedTurnPair{SessionID: t.SessionID, TurnID: t.TurnID}
	}
	encoded, err := json.Marshal(pairs)
	if err != nil {
		return nil, fmt.Errorf("encode accepted turn pairs: %w", err)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT DISTINCT runtime_event.session_id, runtime_event.turn_id
		FROM runtime_event
		JOIN json_each(?) AS wanted
		  ON runtime_event.session_id = json_extract(wanted.value, '$.session_id')
		 AND runtime_event.turn_id = json_extract(wanted.value, '$.turn_id')
		WHERE runtime_event.kind = ?`,
		string(encoded), turn.EventKindTurnAccepted,
	)
	if err != nil {
		return nil, classify(fmt.Errorf("read accepted turns: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var accepted []turn.SessionTurn
	for rows.Next() {
		var pair turn.SessionTurn
		if err := rows.Scan(&pair.SessionID, &pair.TurnID); err != nil {
			return nil, classify(fmt.Errorf("scan accepted turn: %w", err))
		}
		accepted = append(accepted, pair)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("read accepted turns: %w", err))
	}
	return accepted, nil
}

func (s *TurnStore) TurnAcceptedSequence(ctx context.Context, sessionID, turnID string) (sequence uint64, found bool, err error) {
	if s == nil || s.db == nil {
		return 0, false, errNilArgument("db")
	}
	if sessionID == "" || turnID == "" {
		return 0, false, fault.New(ErrorCodeInvalidArgument, "session_id and turn_id must not be empty")
	}
	var seq int64
	err = sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT sequence FROM runtime_event
		WHERE session_id = ? AND turn_id = ? AND kind = ?
		ORDER BY sequence ASC LIMIT 1`,
		sessionID, turnID, turn.EventKindTurnAccepted,
	).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, classify(fmt.Errorf("read turn accepted sequence: %w", err))
	}
	if seq < 0 {
		return 0, false, fault.New(ErrorCodeEventBoundaryInvalid, "negative event sequence")
	}
	return uint64(seq), true, nil
}

func (s *TurnStore) SessionDeliveryMode(ctx context.Context, sessionID string) (turn.DeliveryMode, error) {
	if s == nil || s.db == nil {
		return turn.DeliveryModeDefault, errNilArgument("db")
	}
	var mode string
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT delivery_mode FROM session WHERE id = ?`, sessionID,
	).Scan(&mode); err != nil {
		return turn.DeliveryModeDefault, classify(fmt.Errorf("read delivery mode for session %s: %w", sessionID, err))
	}
	return turn.DeliveryMode(mode), nil
}

func (s *TurnStore) SetSessionDeliveryMode(ctx context.Context, sessionID string, mode turn.DeliveryMode) error {
	if s == nil || s.db == nil {
		return errNilArgument("db")
	}
	if !turn.IsValidSessionDeliveryMode(mode) {
		return fault.New(ErrorCodeInvalidArgument, fmt.Sprintf("invalid session delivery mode %q", mode))
	}
	now := sqlite.FormatTime(time.Now().UTC())
	return sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
			`UPDATE session SET delivery_mode = ?, updated_at = ? WHERE id = ?`,
			string(mode), now, sessionID,
		)
		if err != nil {
			return classify(fmt.Errorf("set delivery mode for session %s: %w", sessionID, err))
		}
		rows, err := res.RowsAffected()
		if err != nil {
			return classify(fmt.Errorf("set delivery mode rows affected %s: %w", sessionID, err))
		}
		if rows == 0 {
			return fault.New(ErrorCodeSessionNotFound, fmt.Sprintf("session %s not found", sessionID))
		}
		return nil
	})
}
