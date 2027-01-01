package profile

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/textsearch"
)

const (
	MaxSentenceRunes   = 160
	MaxOwnerAboutRunes = 2000
	CandidateExpiryTTL = 60 * 24 * time.Hour
	ForgetUndoWindow   = 30 * 24 * time.Hour

	GroupAboutYou     = "about_you"
	GroupHowYouLikeIt = "how_you_like_it"
	GroupPeople       = "people"
	GroupProjects     = "projects"
	GroupRules        = "rules"
)

type OwnerAbout struct {
	OwnerID   string    `json:"owner_id"`
	Body      string    `json:"body"`
	UpdatedAt time.Time `json:"updated_at"`
}

type RememberedPage struct {
	Facts      []Fact
	NextCursor string
	HasMore    bool
}

type rememberedCursor struct {
	Version  int    `json:"v"`
	LastUsed string `json:"l"`
	Updated  string `json:"u"`
	ID       string `json:"i"`
}

func GroupCategories(group string) ([]string, bool) {
	switch strings.ToLower(strings.TrimSpace(group)) {
	case "":
		return nil, true
	case GroupAboutYou:
		return []string{"identity", "skill", "goal"}, true
	case GroupHowYouLikeIt:
		return []string{"communication", "preference", "workflow", "routine"}, true
	case GroupPeople:
		return []string{"person"}, true
	case GroupProjects:
		return []string{"project"}, true
	case GroupRules:
		return []string{"constraint"}, true
	default:
		return nil, false
	}
}

func CategoryGroup(category string) string {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case "identity", "skill", "goal":
		return GroupAboutYou
	case "communication", "preference", "workflow", "routine":
		return GroupHowYouLikeIt
	case "person":
		return GroupPeople
	case "project":
		return GroupProjects
	case "constraint":
		return GroupRules
	default:
		return GroupHowYouLikeIt
	}
}

func normalizeSentenceLang(raw string) string {
	cleaned := strings.ToLower(strings.TrimSpace(raw))
	if len(cleaned) > 16 {
		cleaned = cleaned[:16]
	}
	for _, r := range cleaned {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' {
			return ""
		}
	}
	return cleaned
}

func sanitizeSentenceText(raw string) (string, bool) {
	cleaned := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if cleaned == "" {
		return "", false
	}
	for _, r := range cleaned {
		if unicode.IsControl(r) || r == '\u202e' || r == '\u202d' || r == '\u200f' || r == '\u200e' {
			return "", false
		}
	}
	if utf8.RuneCountInString(cleaned) > MaxSentenceRunes {
		return "", false
	}
	return cleaned, true
}

func FallbackSentence(key, value string) string {
	humanKey := strings.TrimSpace(strings.NewReplacer("_", " ", "-", " ").Replace(key))
	if humanKey != "" {
		runes := []rune(humanKey)
		runes[0] = unicode.ToUpper(runes[0])
		humanKey = string(runes)
	}
	val := strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	out := humanKey + ": " + val
	if humanKey == "" {
		out = val
	}
	if utf8.RuneCountInString(out) > MaxSentenceRunes {
		runes := []rune(out)
		out = strings.TrimSpace(string(runes[:MaxSentenceRunes]))
	}
	return out
}

func containsValueMatch(sentence, candidate string) bool {
	trimmed := strings.TrimSpace(candidate)
	if trimmed == "" {
		return false
	}
	lowerSentence := strings.ToLower(sentence)
	lowerCandidate := strings.ToLower(trimmed)
	if strings.Contains(lowerSentence, lowerCandidate) {
		return true
	}
	candTokens := extractWordTokens(trimmed)
	if len(candTokens) == 0 {
		return false
	}
	sentTokens := extractWordTokens(sentence)
	if len(sentTokens) == 0 {
		return false
	}
	sentSet := make(map[string]bool, len(sentTokens))
	for _, tok := range sentTokens {
		sentSet[tok] = true
	}
	matched := 0
	for _, tok := range candTokens {
		if sentSet[tok] {
			matched++
		}
	}
	return matched == len(candTokens)
}

func ValidateSentence(key, value, sentence, valueTranslation string) (string, bool) {
	cleaned, ok := sanitizeSentenceText(sentence)
	if !ok {
		return FallbackSentence(key, value), false
	}
	if containsValueMatch(cleaned, value) {
		return cleaned, true
	}
	if strings.TrimSpace(valueTranslation) != "" && containsValueMatch(cleaned, valueTranslation) {
		return cleaned, true
	}
	return FallbackSentence(key, value), false
}

func DisplaySentence(f *Fact) string {
	if f == nil {
		return ""
	}
	if strings.TrimSpace(f.Sentence) != "" {
		if cleaned, ok := sanitizeSentenceText(f.Sentence); ok {
			return cleaned
		}
	}
	return FallbackSentence(f.Key, f.Value)
}

func encodeRememberedCursor(lastUsed, updated, id string) string {
	raw, err := json.Marshal(rememberedCursor{
		Version:  1,
		LastUsed: lastUsed,
		Updated:  updated,
		ID:       id,
	})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeRememberedCursor(cursor string) (rememberedCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return rememberedCursor{}, fault.New(ErrorCodeInvalidArgument, "invalid memory cursor")
	}
	var c rememberedCursor
	if err := json.Unmarshal(raw, &c); err != nil || c.Version != 1 || strings.TrimSpace(c.Updated) == "" || strings.TrimSpace(c.ID) == "" {
		return rememberedCursor{}, fault.New(ErrorCodeInvalidArgument, "invalid memory cursor")
	}
	if _, err := time.Parse(time.RFC3339Nano, c.Updated); err != nil {
		return rememberedCursor{}, fault.New(ErrorCodeInvalidArgument, "invalid memory cursor")
	}
	if c.LastUsed != "" {
		if _, err := time.Parse(time.RFC3339Nano, c.LastUsed); err != nil {
			return rememberedCursor{}, fault.New(ErrorCodeInvalidArgument, "invalid memory cursor")
		}
	}
	return c, nil
}

func (s *SQLiteStore) GetOwnerAbout(ctx context.Context, ownerID string) (OwnerAbout, bool, error) {
	if s == nil || s.db == nil {
		return OwnerAbout{}, false, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return OwnerAbout{}, false, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	var about OwnerAbout
	var updatedRaw string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT owner_id, body, updated_at FROM owner_about WHERE owner_id = ?`, ownerID,
	).Scan(&about.OwnerID, &about.Body, &updatedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return OwnerAbout{}, false, nil
	}
	if err != nil {
		return OwnerAbout{}, false, sqlite.Classify(fmt.Errorf("read owner about: %w", err))
	}
	ts, err := sqlite.ParseTime(updatedRaw)
	if err != nil {
		return OwnerAbout{}, false, fmt.Errorf("parse owner about updated_at: %w", err)
	}
	about.UpdatedAt = ts.UTC()
	return about, true, nil
}

func (s *SQLiteStore) SetOwnerAbout(ctx context.Context, ownerID, body string, now time.Time) (OwnerAbout, error) {
	if s == nil || s.db == nil {
		return OwnerAbout{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return OwnerAbout{}, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	if utf8.RuneCountInString(body) > MaxOwnerAboutRunes {
		return OwnerAbout{}, fault.New(ErrorCodeInvalidArgument, "about text exceeds 2000 characters")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowUTC := now.UTC()
	formatted := sqlite.FormatTime(nowUTC)
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO owner_about (owner_id, body, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(owner_id) DO UPDATE SET body = excluded.body, updated_at = excluded.updated_at
	`, ownerID, body, formatted)
	if err != nil {
		return OwnerAbout{}, sqlite.Classify(fmt.Errorf("upsert owner about: %w", err))
	}
	return OwnerAbout{OwnerID: ownerID, Body: body, UpdatedAt: nowUTC}, nil
}

func (s *SQLiteStore) TouchFactsLastUsed(ctx context.Context, factIDs []string, now time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if len(factIDs) == 0 {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	formatted := sqlite.FormatTime(now.UTC())
	placeholders := strings.Repeat("?,", len(factIDs))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, 0, len(factIDs)+1)
	args = append(args, formatted)
	for _, id := range factIDs {
		args = append(args, id)
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE profile_fact SET last_used_at = ? WHERE id IN (`+placeholders+`)`,
		args...,
	)
	if err != nil {
		return sqlite.Classify(fmt.Errorf("touch fact last_used_at: %w", err))
	}
	return nil
}

func (s *SQLiteStore) ExpireStaleCandidates(ctx context.Context, ownerID string, now time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cutoff := sqlite.FormatTime(now.UTC().Add(-CandidateExpiryTTL))
	formattedNow := sqlite.FormatTime(now.UTC())
	query := `UPDATE profile_fact
		SET status = 'expired', updated_at = ?
		WHERE status = 'candidate' AND owner_verified = 0
		  AND strftime('%Y-%m-%dT%H:%M:%fZ', created_at) <= strftime('%Y-%m-%dT%H:%M:%fZ', ?)`
	args := []any{formattedNow, cutoff}
	if strings.TrimSpace(ownerID) != "" {
		query += ` AND owner_id = ?`
		args = append(args, strings.TrimSpace(ownerID))
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, query, args...)
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("expire stale candidate facts: %w", err))
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, sqlite.Classify(fmt.Errorf("expire stale candidate facts rows: %w", err))
	}
	return int(affected), nil
}

func (s *SQLiteStore) ListRememberedPage(ctx context.Context, ownerID, group, cursor string, limit int, now time.Time) (RememberedPage, error) {
	if s == nil || s.db == nil {
		return RememberedPage{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return RememberedPage{}, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	categories, ok := GroupCategories(group)
	if !ok {
		return RememberedPage{}, fault.New(ErrorCodeInvalidArgument, "unknown memory group")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.activateBeforeRead(ctx, now)
	formattedNow := sqlite.FormatTime(now.UTC())
	var conds []string
	var args []any
	conds = append(conds,
		"owner_id = ?",
		"status IN ('active', 'scheduled')",
		"owner_verified = 1",
		"faded_at IS NULL",
		"(valid_until IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', valid_until) > strftime('%Y-%m-%dT%H:%M:%fZ', ?))",
	)
	args = append(args, ownerID, formattedNow)
	if len(categories) > 0 {
		placeholders := strings.Repeat("?,", len(categories))
		placeholders = placeholders[:len(placeholders)-1]
		conds = append(conds, "category IN ("+placeholders+")")
		for _, cat := range categories {
			args = append(args, cat)
		}
	}
	const (
		lastUsedExpr = "CASE WHEN last_used_at IS NULL OR trim(last_used_at) = '' THEN '' ELSE strftime('%Y-%m-%dT%H:%M:%fZ', last_used_at) END"
		updatedExpr  = "strftime('%Y-%m-%dT%H:%M:%fZ', updated_at)"
	)
	if strings.TrimSpace(cursor) != "" {
		cur, err := decodeRememberedCursor(strings.TrimSpace(cursor))
		if err != nil {
			return RememberedPage{}, err
		}
		conds = append(conds, `(`+lastUsedExpr+` < ? OR (`+lastUsedExpr+` = ? AND (`+updatedExpr+` < ? OR (`+updatedExpr+` = ? AND id < ?))))`)
		args = append(args, cur.LastUsed, cur.LastUsed, cur.Updated, cur.Updated, cur.ID)
	}
	args = append(args, limit+1)
	sqlQuery := `SELECT ` + selectProfileFactColumns + `, ` + lastUsedExpr + `, ` + updatedExpr + `
		FROM profile_fact
		WHERE ` + strings.Join(conds, " AND ") + `
		ORDER BY ` + lastUsedExpr + ` DESC, ` + updatedExpr + ` DESC, id DESC
		LIMIT ?`
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return RememberedPage{}, sqlite.Classify(fmt.Errorf("list remembered profile facts: %w", err))
	}
	defer func() { _ = rows.Close() }()

	items := make([]Fact, 0, limit)
	var lastUsedKey, updatedKey string
	hasMore := false
	for rows.Next() {
		var curLastUsed, curUpdated string
		fact, sErr := scanProfileFactWithExtra(rows, &curLastUsed, &curUpdated)
		if sErr != nil {
			return RememberedPage{}, sErr
		}
		if len(items) == limit {
			hasMore = true
			break
		}
		items = append(items, fact)
		lastUsedKey = curLastUsed
		updatedKey = curUpdated
	}
	if err := rows.Err(); err != nil {
		return RememberedPage{}, sqlite.Classify(fmt.Errorf("iterate remembered profile facts: %w", err))
	}
	page := RememberedPage{Facts: items, HasMore: hasMore}
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		page.NextCursor = encodeRememberedCursor(lastUsedKey, updatedKey, last.ID)
	}
	return page, nil
}

func (s *SQLiteStore) ListActiveCandidates(ctx context.Context, ownerID string, limit int, now time.Time) ([]Fact, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if _, err := s.ExpireStaleCandidates(ctx, ownerID, now); err != nil {
		return nil, err
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+selectProfileFactColumns+`
		 FROM profile_fact
		 WHERE owner_id = ? AND status = 'candidate' AND owner_verified = 0
		 ORDER BY created_at DESC, id DESC
		 LIMIT ?`,
		ownerID, limit,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list candidate profile facts: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []Fact
	for rows.Next() {
		fact, sErr := scanProfileFact(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, fact)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate candidate profile facts: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) ListEarlierVersions(ctx context.Context, fact *Fact, limit int) ([]Fact, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if fact == nil {
		return nil, nil
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+selectProfileFactColumns+`
		 FROM profile_fact
		 WHERE owner_id = ? AND agent_id = ? AND category = ? AND fact_key = ?
		   AND id <> ?
		   AND (status IN ('superseded', 'expired') OR faded_at IS NOT NULL)
		   AND (valid_from IS NULL OR valid_until IS NULL OR valid_from <> valid_until)
		 ORDER BY updated_at DESC, id DESC
		 LIMIT ?`,
		fact.OwnerID, fact.NormalizedAgentID(), fact.Category, fact.Key, fact.ID, limit,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list earlier fact versions: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []Fact
	for rows.Next() {
		item, sErr := scanProfileFact(rows)
		if sErr != nil {
			return nil, sErr
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate earlier fact versions: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) RestoreDeletedFact(ctx context.Context, ownerID, factID string, now time.Time) (Fact, error) {
	if s == nil || s.db == nil {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	factID = strings.TrimSpace(factID)
	if ownerID == "" || factID == "" {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "owner and fact id are required")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowUTC := now.UTC()
	var restored Fact
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		fact, found, err := s.GetFact(txCtx, factID)
		if err != nil {
			return err
		}
		if !found || fact.OwnerID != ownerID {
			return fault.New(ErrorCodeProfileNotFound, "fact does not exist")
		}
		if fact.Status != StatusDeleted {
			return fault.New(ErrorCodeProfileConflict, "fact is not deleted")
		}
		if nowUTC.Sub(fact.UpdatedAt.UTC()) > ForgetUndoWindow {
			return fault.New(ErrorCodeProfileConflict, "undo window has expired")
		}
		nextStatus := StatusCandidate
		if fact.OwnerVerified {
			nextStatus = StatusActive
		}
		// A plan that was forgotten before its start comes back as one.
		if nextStatus == StatusActive && startsLater(fact.ValidFrom, fact.UpdatedAt) {
			nextStatus = StatusScheduled
		}
		// One that had been replaced before it started goes back to history.
		replaced := fact.ValidFrom != nil && fact.ValidUntil != nil && !fact.ValidFrom.Before(*fact.ValidUntil)
		if replaced {
			nextStatus = StatusSuperseded
		}
		conn := sqlite.Conn(txCtx, s.db)
		if _, err := conn.ExecContext(txCtx,
			`UPDATE profile_fact SET status = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
			nextStatus, sqlite.FormatTime(nowUTC), factID, ownerID,
		); err != nil {
			if isUniqueConstraint(err) {
				return fault.New(ErrorCodeProfileConflict, "a live fact with the same value already exists")
			}
			return sqlite.Classify(fmt.Errorf("restore deleted fact: %w", err))
		}
		if _, err := conn.ExecContext(txCtx,
			`DELETE FROM profile_forget_tombstone
			 WHERE owner_id = ? AND scope_kind = 'fact' AND category = ? AND fact_key = ? AND value_digest = ?`,
			ownerID, fact.Category, fact.Key, fact.ValueDigest,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("remove restored fact tombstone: %w", err))
		}
		if err := s.ActivateDue(txCtx, nowUTC); err != nil {
			return err
		}
		var rFound bool
		restored, rFound, err = s.GetFact(txCtx, factID)
		if err != nil {
			return err
		}
		if !rFound {
			return fault.New(ErrorCodeProfileNotFound, "fact does not exist")
		}
		taken := restored.Status == StatusSuperseded && !replaced
		if restored.Status == StatusActive {
			holders, err := s.slotFacts(txCtx, ownerID, restored.AgentID, restored.Category, restored.Key, StatusActive)
			if err != nil {
				return err
			}
			next, err := s.resumptionOf(txCtx, restored.ID)
			if err != nil {
				return err
			}
			if err := s.setResumption(txCtx, restored.ID, resumption{}); err != nil {
				return err
			}
			for i := range holders {
				switch {
				case holders[i].ID == restored.ID:
				case holders[i].OwnerVerified && holders[i].ID != next.factID:
					taken = true
				default:
					// What held again because of the removal gives way, and so
					// does what Aura guessed in the meantime.
					if err := s.takeOver(txCtx, &holders[i], restored.ID, restored.ValidUntil, nowUTC, nowUTC); err != nil {
						return err
					}
				}
			}
		}
		if taken {
			return fault.New(ErrorCodeProfileConflict, "a newer value has taken its place")
		}
		return nil
	})
	if err != nil {
		return Fact{}, err
	}
	return restored, nil
}

func (s *SQLiteStore) SweepExpiredDeletedFacts(ctx context.Context, now time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cutoff := sqlite.FormatTime(now.UTC().Add(-ForgetUndoWindow))
	purged := 0
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var ids []string
		if err := func() error {
			rows, err := conn.QueryContext(txCtx, `
				SELECT id FROM profile_fact
				WHERE status = 'deleted'
				  AND strftime('%Y-%m-%dT%H:%M:%fZ', updated_at) <= strftime('%Y-%m-%dT%H:%M:%fZ', ?)
			`, cutoff)
			if err != nil {
				return sqlite.Classify(fmt.Errorf("list expired deleted facts: %w", err))
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var id string
				if sErr := rows.Scan(&id); sErr != nil {
					return sqlite.Classify(fmt.Errorf("scan expired deleted fact: %w", sErr))
				}
				ids = append(ids, id)
			}
			if err := rows.Err(); err != nil {
				return sqlite.Classify(fmt.Errorf("iterate expired deleted facts: %w", err))
			}
			return nil
		}(); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		const batchSize = 250
		for start := 0; start < len(ids); start += batchSize {
			batch := ids[start:min(start+batchSize, len(ids))]
			if err := s.bypass(txCtx, batch); err != nil {
				return err
			}
			placeholders := strings.Repeat("?,", len(batch))
			placeholders = placeholders[:len(placeholders)-1]
			args := make([]any, len(batch))
			for i, id := range batch {
				args[i] = id
			}
			for _, stmt := range []string{
				`UPDATE profile_fact SET conflicts_with_id = NULL WHERE conflicts_with_id IN (` + placeholders + `)`,
				`UPDATE profile_fact SET superseded_by_id = NULL WHERE superseded_by_id IN (` + placeholders + `)`,
				`DELETE FROM profile_evidence WHERE fact_id IN (` + placeholders + `)`,
				`DELETE FROM profile_embedding WHERE fact_id IN (` + placeholders + `)`,
				`DELETE FROM profile_fact_entity WHERE fact_id IN (` + placeholders + `)`,
			} {
				if _, err := conn.ExecContext(txCtx, stmt, args...); err != nil {
					return sqlite.Classify(fmt.Errorf("purge expired deleted fact dependents: %w", err))
				}
			}
			res, err := conn.ExecContext(txCtx, `DELETE FROM profile_fact WHERE id IN (`+placeholders+`)`, args...)
			if err != nil {
				return sqlite.Classify(fmt.Errorf("hard delete expired profile facts: %w", err))
			}
			affected, err := res.RowsAffected()
			if err != nil {
				return sqlite.Classify(fmt.Errorf("hard delete expired profile facts rows: %w", err))
			}
			purged += int(affected)
		}
		return nil
	})
	return purged, err
}

func (s *SQLiteStore) ListOrphanedEntityIDs(ctx context.Context, ownerID string, candidateIDs []string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" || len(candidateIDs) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(candidateIDs))
	unique := make([]string, 0, len(candidateIDs))
	for _, id := range candidateIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return nil, nil
	}
	live := make(map[string]struct{}, len(unique))
	const batchSize = 250
	for start := 0; start < len(unique); start += batchSize {
		batch := unique[start:min(start+batchSize, len(unique))]
		placeholders := strings.Repeat("?,", len(batch))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, 0, len(batch)+1)
		args = append(args, ownerID)
		for _, id := range batch {
			args = append(args, id)
		}
		if err := func() error {
			rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
				SELECT DISTINCT pfe.entity_id
				FROM profile_fact_entity pfe
				JOIN profile_fact pf ON pf.id = pfe.fact_id
				WHERE pf.owner_id = ?
				  AND (pf.status IN ('active', 'scheduled')
				    OR pf.id IN (SELECT resumes_id FROM profile_fact WHERE status = 'active' AND resumes_id IS NOT NULL))
				  AND pfe.entity_id IN (`+placeholders+`)
			`, args...)
			if err != nil {
				return sqlite.Classify(fmt.Errorf("list live entity links: %w", err))
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var eid string
				if sErr := rows.Scan(&eid); sErr != nil {
					return sqlite.Classify(fmt.Errorf("scan live entity link: %w", sErr))
				}
				live[eid] = struct{}{}
			}
			return rows.Err()
		}(); err != nil {
			return nil, err
		}
	}
	orphaned := make([]string, 0, len(unique))
	for _, id := range unique {
		if _, stillLive := live[id]; !stillLive {
			orphaned = append(orphaned, id)
		}
	}
	return orphaned, nil
}

type EraseProfileResult struct {
	FactsDeleted      int
	EntitiesDeleted   int
	TombstonesDeleted int
}

func (s *SQLiteStore) HardEraseOwnerProfile(ctx context.Context, ownerID string, eraseMarks bool) (EraseProfileResult, error) {
	if s == nil || s.db == nil {
		return EraseProfileResult{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return EraseProfileResult{}, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	var out EraseProfileResult
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		for _, stmt := range []string{
			`UPDATE profile_fact SET conflicts_with_id = NULL, superseded_by_id = NULL WHERE owner_id = ?`,
			`DELETE FROM profile_evidence WHERE fact_id IN (SELECT id FROM profile_fact WHERE owner_id = ?)`,
			`DELETE FROM profile_embedding WHERE fact_id IN (SELECT id FROM profile_fact WHERE owner_id = ?)`,
			`DELETE FROM profile_fact_entity WHERE fact_id IN (SELECT id FROM profile_fact WHERE owner_id = ?)`,
		} {
			if _, err := conn.ExecContext(txCtx, stmt, ownerID); err != nil {
				return sqlite.Classify(fmt.Errorf("erase profile dependents: %w", err))
			}
		}
		fRes, err := conn.ExecContext(txCtx, `DELETE FROM profile_fact WHERE owner_id = ?`, ownerID)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("erase profile facts: %w", err))
		}
		if n, nErr := fRes.RowsAffected(); nErr == nil {
			out.FactsDeleted = int(n)
		}
		eRes, err := conn.ExecContext(txCtx, `DELETE FROM profile_entity WHERE owner_id = ?`, ownerID)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("erase profile entities: %w", err))
		}
		if n, nErr := eRes.RowsAffected(); nErr == nil {
			out.EntitiesDeleted = int(n)
		}
		if eraseMarks {
			tRes, err := conn.ExecContext(txCtx, `DELETE FROM profile_forget_tombstone WHERE owner_id = ?`, ownerID)
			if err != nil {
				return sqlite.Classify(fmt.Errorf("erase profile tombstones: %w", err))
			}
			if n, nErr := tRes.RowsAffected(); nErr == nil {
				out.TombstonesDeleted = int(n)
			}
		}
		if _, err := conn.ExecContext(txCtx, `DELETE FROM profile_consolidation_cursor WHERE owner_id = ?`, ownerID); err != nil {
			return sqlite.Classify(fmt.Errorf("erase profile consolidation cursor: %w", err))
		}
		if _, err := conn.ExecContext(txCtx, `INSERT INTO profile_fact_fts(profile_fact_fts) VALUES ('rebuild')`); err != nil {
			return sqlite.Classify(fmt.Errorf("rebuild profile fact fts: %w", err))
		}
		if _, err := conn.ExecContext(txCtx, `INSERT INTO profile_entity_fts(profile_entity_fts) VALUES ('rebuild')`); err != nil {
			return sqlite.Classify(fmt.Errorf("rebuild profile entity fts: %w", err))
		}
		return nil
	})
	return out, err
}

func (s *SQLiteStore) DeleteSingleSourceSessionFacts(ctx context.Context, ownerID, sessionID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	sessionID = strings.TrimSpace(sessionID)
	if ownerID == "" || sessionID == "" {
		return 0, fault.New(ErrorCodeInvalidArgument, "owner and session id are required")
	}
	deleted := 0
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		now := time.Now().UTC()
		if err := s.ActivateDue(txCtx, now); err != nil {
			return err
		}
		conn := sqlite.Conn(txCtx, s.db)
		var factIDs []string
		if err := func() error {
			rows, err := conn.QueryContext(txCtx, `
				SELECT f.id
				FROM profile_fact f
				WHERE f.owner_id = ?
				  AND f.origin = 'derived'
				  AND EXISTS (
					SELECT 1 FROM profile_evidence pe
					LEFT JOIN runtime_event re ON re.id = pe.source_event_id
					LEFT JOIN memory_document md ON md.id = pe.source_doc_id
					WHERE pe.fact_id = f.id
					  AND (re.session_id = ? OR md.session_id = ?)
				  )
				  AND NOT EXISTS (
					SELECT 1 FROM profile_evidence pe
					LEFT JOIN runtime_event re ON re.id = pe.source_event_id
					LEFT JOIN memory_document md ON md.id = pe.source_doc_id
					WHERE pe.fact_id = f.id
					  AND COALESCE(re.session_id, md.session_id, '') <> ?
				  )
			`, ownerID, sessionID, sessionID, sessionID)
			if err != nil {
				return sqlite.Classify(fmt.Errorf("find single-source session facts: %w", err))
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var id string
				if sErr := rows.Scan(&id); sErr != nil {
					return sqlite.Classify(fmt.Errorf("scan single-source session fact: %w", sErr))
				}
				factIDs = append(factIDs, id)
			}
			if err := rows.Err(); err != nil {
				return sqlite.Classify(fmt.Errorf("iterate single-source session facts: %w", err))
			}
			return nil
		}(); err != nil {
			return err
		}
		if _, err := conn.ExecContext(txCtx, `
			DELETE FROM profile_evidence
			WHERE fact_id IN (SELECT id FROM profile_fact WHERE owner_id = ?)
			  AND (
				source_event_id IN (SELECT id FROM runtime_event WHERE session_id = ?)
				OR source_doc_id IN (SELECT id FROM memory_document WHERE session_id = ?)
			  )
		`, ownerID, sessionID, sessionID); err != nil {
			return sqlite.Classify(fmt.Errorf("delete session profile evidence: %w", err))
		}
		if len(factIDs) == 0 {
			return nil
		}
		withdrawn, err := s.withdrawn(txCtx, factIDs)
		if err != nil {
			return err
		}
		if err := s.bypass(txCtx, factIDs); err != nil {
			return err
		}
		next := make([]resumption, len(withdrawn))
		for i := range withdrawn {
			if next[i], err = s.resumptionOf(txCtx, withdrawn[i].ID); err != nil {
				return err
			}
		}
		placeholders := strings.Repeat("?,", len(factIDs))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, len(factIDs))
		for i, id := range factIDs {
			args[i] = id
		}
		for _, stmt := range []string{
			`UPDATE profile_fact SET conflicts_with_id = NULL WHERE conflicts_with_id IN (` + placeholders + `)`,
			`UPDATE profile_fact SET superseded_by_id = NULL WHERE superseded_by_id IN (` + placeholders + `)`,
			`DELETE FROM profile_embedding WHERE fact_id IN (` + placeholders + `)`,
			`DELETE FROM profile_fact_entity WHERE fact_id IN (` + placeholders + `)`,
		} {
			if _, err := conn.ExecContext(txCtx, stmt, args...); err != nil {
				return sqlite.Classify(fmt.Errorf("cleanup single-source session fact links: %w", err))
			}
		}
		res, err := conn.ExecContext(txCtx, `DELETE FROM profile_fact WHERE id IN (`+placeholders+`)`, args...)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("delete single-source session facts: %w", err))
		}
		if n, nErr := res.RowsAffected(); nErr == nil {
			deleted = int(n)
		}
		for i := range withdrawn {
			if _, err := s.continueAfter(txCtx, &withdrawn[i], next[i], now, now); err != nil {
				return err
			}
		}
		return nil
	})
	return deleted, err
}

func (s *SQLiteStore) SearchOwnerFactsSafe(ctx context.Context, ownerID, rawQuery string, limit int, now time.Time) ([]Fact, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	parsed, ok := textsearch.BuildSafeFTS5Query(rawQuery)
	if !ok {
		return nil, fault.New(ErrorCodeInvalidArgument, "search query must be between 2 and 200 characters")
	}
	if limit <= 0 || limit > 50 {
		limit = 5
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.activateBeforeRead(ctx, now)
	formattedNow := sqlite.FormatTime(now.UTC())
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, `
		SELECT f.id, f.owner_id, f.agent_id, f.category, f.fact_key, f.fact_value, f.value_digest, f.status, f.origin,
		       f.owner_verified, f.confidence, f.confidence_policy_version, f.conflicts_with_id,
		       f.superseded_by_id, f.valid_from, f.valid_until, f.faded_at, f.created_at, f.updated_at, f.taint_source,
		       f.sentence, f.sentence_lang, f.last_used_at
		FROM profile_fact_fts
		JOIN profile_fact f ON f.rowid = profile_fact_fts.rowid
		WHERE profile_fact_fts MATCH ?
		  AND f.owner_id = ?
		  AND f.status IN ('active', 'scheduled')
		  AND f.owner_verified = 1
		  AND f.faded_at IS NULL
		  AND (f.valid_until IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', f.valid_until) > strftime('%Y-%m-%dT%H:%M:%fZ', ?))
		ORDER BY bm25(profile_fact_fts), COALESCE(f.last_used_at, '') DESC, f.id ASC
		LIMIT ?
	`, parsed.MatchExpr, ownerID, formattedNow, limit)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("search owner facts: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []Fact
	seen := make(map[string]struct{}, limit)
	for rows.Next() {
		fact, sErr := scanProfileFact(rows)
		if sErr != nil {
			return nil, sErr
		}
		seen[fact.ID] = struct{}{}
		out = append(out, fact)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate owner fact search: %w", err))
	}
	if len(out) < limit {
		likePattern := "%" + strings.ToLower(parsed.Raw) + "%"
		sRows, err := conn.QueryContext(ctx, `
			SELECT `+selectProfileFactColumns+`
			FROM profile_fact
			WHERE owner_id = ?
			  AND status IN ('active', 'scheduled')
			  AND owner_verified = 1
			  AND faded_at IS NULL
			  AND lower(sentence) LIKE ?
			  AND (valid_until IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', valid_until) > strftime('%Y-%m-%dT%H:%M:%fZ', ?))
			ORDER BY COALESCE(last_used_at, '') DESC, updated_at DESC, id DESC
			LIMIT ?
		`, ownerID, likePattern, formattedNow, limit-len(out))
		if err != nil {
			return nil, sqlite.Classify(fmt.Errorf("search owner fact sentences: %w", err))
		}
		defer func() { _ = sRows.Close() }()
		for sRows.Next() {
			fact, sErr := scanProfileFact(sRows)
			if sErr != nil {
				return nil, sErr
			}
			if _, ok := seen[fact.ID]; ok {
				continue
			}
			out = append(out, fact)
		}
		if err := sRows.Err(); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("iterate owner fact sentence search: %w", err))
		}
	}
	return out, nil
}

func (s *SQLiteStore) GetFactsByIDs(ctx context.Context, ownerID string, ids []string) ([]Fact, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := strings.Repeat("?,", len(ids))
	placeholders = placeholders[:len(placeholders)-1]
	args := make([]any, 0, len(ids)+1)
	args = append(args, strings.TrimSpace(ownerID))
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+selectProfileFactColumns+` FROM profile_fact WHERE owner_id = ? AND id IN (`+placeholders+`)`,
		args...,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("get facts by ids: %w", err))
	}
	defer func() { _ = rows.Close() }()
	byID := make(map[string]Fact, len(ids))
	for rows.Next() {
		fact, sErr := scanProfileFact(rows)
		if sErr != nil {
			return nil, sErr
		}
		byID[fact.ID] = fact
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("iterate facts by ids: %w", err))
	}
	out := make([]Fact, 0, len(byID))
	for _, id := range ids {
		if f, ok := byID[id]; ok {
			out = append(out, f)
		}
	}
	return out, nil
}

func (s *Service) ChangeFactBySentence(ctx context.Context, ownerID, factID, sentence string, now time.Time) (Fact, error) {
	if ctx == nil {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	cleaned, ok := sanitizeSentenceText(sentence)
	if !ok {
		return Fact{}, fault.New(ErrorCodeProfileInvalid, "sentence must be non-empty and at most 160 characters")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	existing, found, err := s.registry.Get(ctx, factID)
	if err != nil {
		return Fact{}, err
	}
	if !found || existing.OwnerID != ownerID {
		return Fact{}, fault.New(ErrorCodeProfileNotFound, "fact does not exist")
	}
	category := existing.Category
	key := existing.Key
	if category == "" {
		category = "preference"
	}
	if key == "" {
		key = "owner_note"
	}
	// Rewording keeps the dates that are still ahead.
	var validFrom, validUntil *time.Time
	if startsLater(existing.ValidFrom, now) {
		validFrom = existing.ValidFrom
	}
	if existing.ValidUntil != nil && existing.ValidUntil.After(now) {
		validUntil = existing.ValidUntil
	}
	updated, err := s.SetTemporalFact(ctx, &SetFactInput{
		ValidFrom:    validFrom,
		ValidUntil:   validUntil,
		OwnerID:      ownerID,
		AgentID:      existing.NormalizedAgentID(),
		Category:     category,
		Key:          key,
		Value:        cleaned,
		Sentence:     cleaned,
		SentenceLang: existing.SentenceLang,
		Origin:       OriginOwner,
	}, now)
	if err != nil {
		return Fact{}, err
	}
	return updated, nil
}

func (s *SQLiteStore) BackfillMissingSentences(ctx context.Context, ownerID string, batchSize int) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if batchSize <= 0 || batchSize > 100 {
		batchSize = 20
	}
	var pending []Fact
	if err := func() error {
		rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
			`SELECT `+selectProfileFactColumns+`
			 FROM profile_fact
			 WHERE owner_id = ? AND status IN ('active', 'candidate') AND trim(sentence) = ''
			 ORDER BY updated_at DESC, id DESC
			 LIMIT ?`,
			strings.TrimSpace(ownerID), batchSize,
		)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("list facts missing sentences: %w", err))
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			fact, sErr := scanProfileFact(rows)
			if sErr != nil {
				return sErr
			}
			pending = append(pending, fact)
		}
		if err := rows.Err(); err != nil {
			return sqlite.Classify(fmt.Errorf("iterate facts missing sentences: %w", err))
		}
		return nil
	}(); err != nil {
		return 0, err
	}
	updated := 0
	for i := range pending {
		fallback := FallbackSentence(pending[i].Key, pending[i].Value)
		if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
			`UPDATE profile_fact SET sentence = ? WHERE id = ? AND trim(sentence) = ''`,
			fallback, pending[i].ID,
		); err != nil {
			return updated, sqlite.Classify(fmt.Errorf("backfill fact sentence: %w", err))
		}
		updated++
	}
	return updated, nil
}

type KeepEvidenceCheck struct {
	SessionExists       bool
	SessionOrigin       string
	TurnInputTainted    bool
	HasAttachments      bool
	HasForwardedMessage bool
}

var allowedProofFreeSessionOrigins = []string{"app", "terminal", "discord", "telegram"}

func IsProofFreeKeepEligible(fact *Fact, evidence []Evidence, eventChecks map[string]KeepEvidenceCheck) bool {
	if fact == nil {
		return false
	}
	if fact.Origin != OriginDerived || strings.TrimSpace(fact.TaintSource) != "" {
		return false
	}
	if len(evidence) == 0 {
		return false
	}
	for i := range evidence {
		ev := &evidence[i]
		eventID := strings.TrimSpace(ev.SourceEventID)
		if eventID == "" || strings.TrimSpace(ev.SourceDocID) != "" || strings.TrimSpace(ev.TaintSource) != "" {
			return false
		}
		chk, ok := eventChecks[eventID]
		if !ok || !chk.SessionExists {
			return false
		}
		originBase, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(chk.SessionOrigin)), ":")
		if !slices.Contains(allowedProofFreeSessionOrigins, originBase) {
			return false
		}
		if chk.TurnInputTainted || chk.HasAttachments || chk.HasForwardedMessage {
			return false
		}
	}
	return true
}
