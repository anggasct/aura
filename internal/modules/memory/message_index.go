package memory

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/textsearch"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	MessageIndexBatchSize    = 500
	MaxIndexedMessageBytes   = 32 * 1024
	messageBackfillSleep     = 50 * time.Millisecond
	messageSearchDefaultLim  = 5
	messageSearchMaxLim      = 50
	messageSearchSnippetCols = 5
)

type MessageIndexProgress struct {
	IndexedCount  int64 `json:"indexed_count"`
	TotalEstimate int64 `json:"total_estimate"`
	Percent       int   `json:"percent"`
	Completed     bool  `json:"completed"`
}

type MessageSearchHit struct {
	EventID      string    `json:"event_id"`
	SessionID    string    `json:"session_id"`
	SessionTitle string    `json:"session_title"`
	Author       string    `json:"author"`
	Snippet      string    `json:"snippet"`
	CreatedAt    time.Time `json:"created_at"`
}

type MessageSearchPage struct {
	Hits       []MessageSearchHit
	NextCursor string
	HasMore    bool
}

type messageSearchCursor struct {
	Version   int    `json:"v"`
	CreatedAt string `json:"c"`
	EventID   string `json:"e"`
}

func encodeMessageSearchCursor(createdAt, eventID string) string {
	raw, err := json.Marshal(messageSearchCursor{
		Version:   1,
		CreatedAt: createdAt,
		EventID:   eventID,
	})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeMessageSearchCursor(cursor string) (messageSearchCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return messageSearchCursor{}, fault.New(ErrorCodeInvalidArgument, "invalid search cursor")
	}
	var c messageSearchCursor
	if err := json.Unmarshal(raw, &c); err != nil || c.Version != 1 || strings.TrimSpace(c.CreatedAt) == "" || strings.TrimSpace(c.EventID) == "" {
		return messageSearchCursor{}, fault.New(ErrorCodeInvalidArgument, "invalid search cursor")
	}
	if _, err := time.Parse(time.RFC3339Nano, c.CreatedAt); err != nil {
		return messageSearchCursor{}, fault.New(ErrorCodeInvalidArgument, "invalid search cursor")
	}
	return c, nil
}

type MessageIndex struct {
	db      *sql.DB
	secrets Secrets
	logger  *slog.Logger
}

func NewMessageIndex(db *sql.DB, secrets Secrets, logger *slog.Logger) (*MessageIndex, error) {
	if db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "message index database must not be nil")
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &MessageIndex{
		db:      db,
		secrets: secrets,
		logger:  logger,
	}, nil
}

func isExcludedSearchSessionID(sessionID string) bool {
	s := strings.TrimSpace(sessionID)
	if s == "" || turn.IsReservedSessionID(s) {
		return true
	}
	for _, prefix := range []string{"cron:", "wf-", "child:", "child/", "broadcast:", "staff:", "bg:"} {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func extractIndexableMessageText(author string, payload []byte, secrets Secrets) (normalizedAuthor, body string, ok bool) {
	trimmedAuthor := strings.TrimSpace(author)
	if strings.EqualFold(trimmedAuthor, turn.AuthorSystem) || strings.EqualFold(trimmedAuthor, "tool") {
		return "", "", false
	}
	if turnstore.HasToolActivity(payload) {
		return "", "", false
	}
	var envelope struct {
		Content *struct {
			Role  string `json:"role"`
			Parts []struct {
				Text    string `json:"text"`
				Thought bool   `json:"thought"`
			} `json:"parts"`
		} `json:"content"`
		Partial bool `json:"partial"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil || envelope.Partial || envelope.Content == nil {
		return "", "", false
	}
	switch {
	case trimmedAuthor == "user":
		normalizedAuthor = "user"
	case trimmedAuthor == "assistant":
		normalizedAuthor = "assistant"
	case strings.EqualFold(envelope.Content.Role, "model") || strings.EqualFold(envelope.Content.Role, "assistant"):
		normalizedAuthor = "assistant"
	default:
		return "", "", false
	}
	var parts []string
	for _, p := range envelope.Content.Parts {
		if p.Thought {
			continue
		}
		cleaned := stripIndexedBlocks(p.Text)
		if cleaned == "" {
			continue
		}
		parts = append(parts, cleaned)
	}
	body = strings.TrimSpace(strings.Join(parts, "\n"))
	if body == "" {
		return "", "", false
	}
	if secrets != nil && secrets.Contains(body) {
		return "", "", false
	}
	body = truncateUTF8Bytes(body, MaxIndexedMessageBytes)
	body = strings.TrimSpace(body)
	if body == "" {
		return "", "", false
	}
	return normalizedAuthor, body, true
}

func stripIndexedBlocks(text string) string {
	cleaned := strings.TrimSpace(text)
	if cleaned == "" {
		return ""
	}
	blockPairs := [][2]string{
		{turn.RecallEvidenceStart, turn.RecallEvidenceEnd},
		{turn.ProfileEvidenceStart, turn.ProfileEvidenceEnd},
		{turn.SkillContextStart, turn.SkillContextEnd},
		{"[untrusted_knowledge", "[/untrusted_knowledge]"},
		{"[owner_about]", "[/owner_about]"},
	}
	for _, pair := range blockPairs {
		for {
			start := strings.Index(cleaned, pair[0])
			if start < 0 {
				break
			}
			end := strings.Index(cleaned[start:], pair[1])
			if end < 0 {
				cleaned = strings.TrimSpace(cleaned[:start])
				break
			}
			after := start + end + len(pair[1])
			cleaned = strings.TrimSpace(cleaned[:start] + "\n" + cleaned[after:])
		}
	}
	return strings.TrimSpace(cleaned)
}

func (idx *MessageIndex) IndexTurnEvents(ctx context.Context, ownerID, sessionID string, events []turn.Event) error {
	if idx == nil || idx.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "message index database must not be nil")
	}
	if len(events) == 0 {
		return nil
	}
	if strings.TrimSpace(ownerID) != principal.OwnerID || isExcludedSearchSessionID(sessionID) {
		return nil
	}
	type row struct {
		eventID   string
		author    string
		createdAt string
		body      string
	}
	var batch []row
	for i := range events {
		ev := &events[i]
		if ev.Kind != turnstore.EventKindMessage || strings.TrimSpace(ev.ID) == "" {
			continue
		}
		normAuthor, body, ok := extractIndexableMessageText(ev.Author, ev.Payload, idx.secrets)
		if !ok {
			continue
		}
		ts := ev.CreatedAt.UTC()
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		batch = append(batch, row{
			eventID:   ev.ID,
			author:    normAuthor,
			createdAt: sqlite.FormatTime(ts),
			body:      body,
		})
	}
	if len(batch) == 0 {
		return nil
	}
	return sqlite.RunInTx(ctx, idx.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, idx.db)
		var sessOwner string
		err := conn.QueryRowContext(txCtx, `SELECT owner_id FROM session WHERE id = ?`, sessionID).Scan(&sessOwner)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && sessOwner != principal.OwnerID) {
			return nil
		}
		if err != nil {
			return sqlite.Classify(fmt.Errorf("verify session owner for message_fts: %w", err))
		}
		for i := range batch {
			item := &batch[i]
			if _, err := conn.ExecContext(txCtx, `DELETE FROM message_fts WHERE event_id = ?`, item.eventID); err != nil {
				return sqlite.Classify(fmt.Errorf("replace message_fts row: %w", err))
			}
			if _, err := conn.ExecContext(txCtx, `
				INSERT INTO message_fts (event_id, session_id, owner_id, author, created_at, body)
				VALUES (?, ?, ?, ?, ?, ?)
			`, item.eventID, sessionID, principal.OwnerID, item.author, item.createdAt, item.body); err != nil {
				return sqlite.Classify(fmt.Errorf("insert message_fts row: %w", err))
			}
		}
		return nil
	})
}

func (idx *MessageIndex) RunBackfillBatch(ctx context.Context, batchSize int) (processed int, done bool, err error) {
	if idx == nil || idx.db == nil {
		return 0, true, fault.New(ErrorCodeInvalidArgument, "message index database must not be nil")
	}
	if batchSize <= 0 {
		batchSize = MessageIndexBatchSize
	}
	nowStr := sqlite.FormatTime(time.Now().UTC())
	err = sqlite.RunInTx(ctx, idx.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, idx.db)
		var lastRowID, indexedCount, totalEst int64
		var completedAt sql.NullString
		qErr := conn.QueryRowContext(txCtx, `
			SELECT last_event_rowid, indexed_count, total_estimate, completed_at
			FROM message_index_state
			WHERE id = 1
		`).Scan(&lastRowID, &indexedCount, &totalEst, &completedAt)
		if errors.Is(qErr, sql.ErrNoRows) {
			if err := conn.QueryRowContext(txCtx, `
				SELECT COUNT(*)
				FROM runtime_event e
				JOIN session s ON s.id = e.session_id
				WHERE s.owner_id = ? AND e.kind = ?
			`, principal.OwnerID, turnstore.EventKindMessage).Scan(&totalEst); err != nil {
				return sqlite.Classify(fmt.Errorf("estimate message_fts backfill total: %w", err))
			}
			if _, err := conn.ExecContext(txCtx, `
				INSERT INTO message_index_state (id, last_event_rowid, indexed_count, total_estimate, completed_at, updated_at)
				VALUES (1, 0, 0, ?, NULL, ?)
			`, totalEst, nowStr); err != nil {
				return sqlite.Classify(fmt.Errorf("init message_index_state: %w", err))
			}
		} else if qErr != nil {
			return sqlite.Classify(fmt.Errorf("read message_index_state: %w", qErr))
		}
		if completedAt.Valid && strings.TrimSpace(completedAt.String) != "" {
			done = true
			return nil
		}

		type candidate struct {
			rowID     int64
			eventID   string
			sessionID string
			ownerID   string
			author    string
			payload   string
			createdAt string
		}
		var batch []candidate
		if err := func() error {
			rows, err := conn.QueryContext(txCtx, `
				SELECT e.rowid, e.id, e.session_id, s.owner_id, e.author, e.payload_json, e.created_at
				FROM runtime_event e
				JOIN session s ON s.id = e.session_id
				WHERE e.rowid > ? AND e.kind = ?
				ORDER BY e.rowid ASC
				LIMIT ?
			`, lastRowID, turnstore.EventKindMessage, batchSize)
			if err != nil {
				return sqlite.Classify(fmt.Errorf("query message_fts backfill batch: %w", err))
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var c candidate
				if sErr := rows.Scan(&c.rowID, &c.eventID, &c.sessionID, &c.ownerID, &c.author, &c.payload, &c.createdAt); sErr != nil {
					return sqlite.Classify(fmt.Errorf("scan message_fts backfill row: %w", sErr))
				}
				batch = append(batch, c)
			}
			if err := rows.Err(); err != nil {
				return sqlite.Classify(fmt.Errorf("iterate message_fts backfill rows: %w", err))
			}
			return nil
		}(); err != nil {
			return err
		}

		if len(batch) == 0 {
			done = true
			if _, err := conn.ExecContext(txCtx, `
				UPDATE message_index_state
				SET completed_at = ?, updated_at = ?
				WHERE id = 1
			`, nowStr, nowStr); err != nil {
				return sqlite.Classify(fmt.Errorf("complete message_index_state: %w", err))
			}
			return nil
		}

		maxRowID := lastRowID
		newlyIndexed := int64(0)
		for i := range batch {
			c := &batch[i]
			if c.rowID > maxRowID {
				maxRowID = c.rowID
			}
			processed++
			if c.ownerID != principal.OwnerID || isExcludedSearchSessionID(c.sessionID) {
				continue
			}
			normAuthor, body, ok := extractIndexableMessageText(c.author, []byte(c.payload), idx.secrets)
			if !ok {
				continue
			}
			if _, err := conn.ExecContext(txCtx, `DELETE FROM message_fts WHERE event_id = ?`, c.eventID); err != nil {
				return sqlite.Classify(fmt.Errorf("dedupe message_fts backfill row: %w", err))
			}
			if _, err := conn.ExecContext(txCtx, `
				INSERT INTO message_fts (event_id, session_id, owner_id, author, created_at, body)
				VALUES (?, ?, ?, ?, ?, ?)
			`, c.eventID, c.sessionID, principal.OwnerID, normAuthor, c.createdAt, body); err != nil {
				return sqlite.Classify(fmt.Errorf("insert message_fts backfill row: %w", err))
			}
			newlyIndexed++
		}

		var completedArg any
		if len(batch) < batchSize {
			done = true
			completedArg = nowStr
		}
		if _, err := conn.ExecContext(txCtx, `
			UPDATE message_index_state
			SET last_event_rowid = ?, indexed_count = indexed_count + ?, completed_at = ?, updated_at = ?
			WHERE id = 1
		`, maxRowID, newlyIndexed, completedArg, nowStr); err != nil {
			return sqlite.Classify(fmt.Errorf("advance message_index_state: %w", err))
		}
		return nil
	})
	return processed, done, err
}

func (idx *MessageIndex) RunBackfillLoop(ctx context.Context) {
	if idx == nil || ctx == nil {
		return
	}
	for {
		if ctx.Err() != nil {
			return
		}
		_, done, err := idx.RunBackfillBatch(ctx, MessageIndexBatchSize)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			idx.logger.WarnContext(ctx, "message search backfill batch failed", "component", "memory", "error", err)
			timer := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		if done {
			return
		}
		timer := time.NewTimer(messageBackfillSleep)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (idx *MessageIndex) IndexProgress(ctx context.Context) (MessageIndexProgress, error) {
	if idx == nil || idx.db == nil {
		return MessageIndexProgress{}, fault.New(ErrorCodeInvalidArgument, "message index database must not be nil")
	}
	var indexedCount, totalEst int64
	var completedAt sql.NullString
	err := sqlite.Conn(ctx, idx.db).QueryRowContext(ctx, `
		SELECT indexed_count, total_estimate, completed_at
		FROM message_index_state
		WHERE id = 1
	`).Scan(&indexedCount, &totalEst, &completedAt)
	if errors.Is(err, sql.ErrNoRows) {
		var total int64
		if cErr := sqlite.Conn(ctx, idx.db).QueryRowContext(ctx, `
			SELECT COUNT(*)
			FROM runtime_event e
			JOIN session s ON s.id = e.session_id
			WHERE e.kind = ? AND s.owner_id = ?
		`, turnstore.EventKindMessage, principal.OwnerID).Scan(&total); cErr != nil {
			return MessageIndexProgress{}, sqlite.Classify(fmt.Errorf("count unindexed owner messages: %w", cErr))
		}
		if total == 0 {
			return MessageIndexProgress{Completed: true, Percent: 100}, nil
		}
		return MessageIndexProgress{
			IndexedCount:  0,
			TotalEstimate: total,
			Percent:       0,
			Completed:     false,
		}, nil
	}
	if err != nil {
		return MessageIndexProgress{}, sqlite.Classify(fmt.Errorf("read message index progress: %w", err))
	}
	completed := completedAt.Valid && strings.TrimSpace(completedAt.String) != ""
	pct := 100
	if !completed {
		if totalEst > 0 {
			pct = int(min((indexedCount*100)/totalEst, 99))
		} else {
			pct = 0
		}
	}
	return MessageIndexProgress{
		IndexedCount:  indexedCount,
		TotalEstimate: totalEst,
		Percent:       pct,
		Completed:     completed,
	}, nil
}

func (idx *MessageIndex) DeleteSessionMessages(ctx context.Context, sessionIDs []string) error {
	if idx == nil || idx.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "message index database must not be nil")
	}
	if len(sessionIDs) == 0 {
		return nil
	}
	placeholders := strings.Repeat("?,", len(sessionIDs))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, len(sessionIDs))
	for i, id := range sessionIDs {
		args[i] = id
	}
	if _, err := sqlite.Conn(ctx, idx.db).ExecContext(ctx,
		`DELETE FROM message_fts WHERE session_id IN (`+placeholders+`)`,
		args...,
	); err != nil {
		return sqlite.Classify(fmt.Errorf("delete session messages from message_fts: %w", err))
	}
	return nil
}

func (idx *MessageIndex) DeleteEventMessages(ctx context.Context, eventIDs []string) error {
	if idx == nil || idx.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "message index database must not be nil")
	}
	if len(eventIDs) == 0 {
		return nil
	}
	placeholders := strings.Repeat("?,", len(eventIDs))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, len(eventIDs))
	for i, id := range eventIDs {
		args[i] = id
	}
	if _, err := sqlite.Conn(ctx, idx.db).ExecContext(ctx,
		`DELETE FROM message_fts WHERE event_id IN (`+placeholders+`)`,
		args...,
	); err != nil {
		return sqlite.Classify(fmt.Errorf("delete event messages from message_fts: %w", err))
	}
	return nil
}

func ValidateMessageSearchCursor(cursor string) error {
	if strings.TrimSpace(cursor) == "" {
		return nil
	}
	_, err := decodeMessageSearchCursor(strings.TrimSpace(cursor))
	return err
}

func (idx *MessageIndex) SearchMessages(ctx context.Context, ownerID, rawQuery, cursor string, limit int) (MessageSearchPage, error) {
	if idx == nil || idx.db == nil {
		return MessageSearchPage{}, fault.New(ErrorCodeInvalidArgument, "message index database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return MessageSearchPage{}, fault.New(ErrorCodeInvalidArgument, "owner_id is required")
	}
	parsed, ok := textsearch.BuildSafeFTS5Query(rawQuery)
	if !ok {
		return MessageSearchPage{}, fault.New(ErrorCodeInvalidArgument, "search query must be between 2 and 200 characters")
	}
	if limit <= 0 {
		limit = messageSearchDefaultLim
	}
	if limit > messageSearchMaxLim {
		limit = messageSearchMaxLim
	}
	const createdExpr = "strftime('%Y-%m-%dT%H:%M:%fZ', m.created_at)"
	var conds []string
	var args []any
	conds = append(conds, "message_fts MATCH ?", "m.owner_id = ?", "s.owner_id = ?")
	args = append(args, parsed.MatchExpr, ownerID, ownerID)

	if strings.TrimSpace(cursor) != "" {
		cur, err := decodeMessageSearchCursor(strings.TrimSpace(cursor))
		if err != nil {
			return MessageSearchPage{}, err
		}
		conds = append(conds, "("+createdExpr+" < ? OR ("+createdExpr+" = ? AND m.event_id < ?))")
		args = append(args, cur.CreatedAt, cur.CreatedAt, cur.EventID)
	}
	args = append(args, limit+1)

	query := `
		SELECT m.event_id, m.session_id, COALESCE(s.title, ''), m.author,
		       snippet(message_fts, 5, '', '', '…', 20), m.created_at, ` + createdExpr + `
		FROM message_fts m
		JOIN session s ON s.id = m.session_id
		WHERE ` + strings.Join(conds, " AND ") + `
		ORDER BY ` + createdExpr + ` DESC, m.event_id DESC
		LIMIT ?
	`
	rows, err := sqlite.Conn(ctx, idx.db).QueryContext(ctx, query, args...)
	if err != nil {
		return MessageSearchPage{}, sqlite.Classify(fmt.Errorf("search message_fts: %w", err))
	}
	defer func() { _ = rows.Close() }()

	hits := make([]MessageSearchHit, 0, limit)
	var lastCreatedKey string
	hasMore := false
	for rows.Next() {
		var hit MessageSearchHit
		var createdRaw, createdKey string
		if sErr := rows.Scan(&hit.EventID, &hit.SessionID, &hit.SessionTitle, &hit.Author, &hit.Snippet, &createdRaw, &createdKey); sErr != nil {
			return MessageSearchPage{}, sqlite.Classify(fmt.Errorf("scan message_fts hit: %w", sErr))
		}
		if len(hits) == limit {
			hasMore = true
			break
		}
		if ts, pErr := sqlite.ParseTime(createdRaw); pErr == nil {
			hit.CreatedAt = ts.UTC()
		}
		hits = append(hits, hit)
		lastCreatedKey = createdKey
	}
	if err := rows.Err(); err != nil {
		return MessageSearchPage{}, sqlite.Classify(fmt.Errorf("iterate message_fts hits: %w", err))
	}
	page := MessageSearchPage{Hits: hits, HasMore: hasMore}
	if hasMore && len(hits) > 0 {
		last := hits[len(hits)-1]
		page.NextCursor = encodeMessageSearchCursor(lastCreatedKey, last.EventID)
	}
	return page, nil
}
