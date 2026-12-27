package bots

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	ScopeAll                = "*"
	blockHMACDomain         = "aura-bot-block-v1"
	minBlockPepperBytes     = 32
	DefaultExtraMessages    = 10
	DefaultExtraSpendMicros = int64(1_000_000)
	DefaultUnpricedExtra    = 250
)

type BlockPepperProvider interface {
	GetOrCreateBotBlockPepper(ctx context.Context) ([]byte, error)
}

type Person struct {
	BotID             string
	PrincipalID       string
	Account           string
	DisplayName       string
	Username          string
	FirstSeenAt       time.Time
	LastSeenAt        time.Time
	AssistantNotified bool
}

type PersonUpsert struct {
	BotID       string
	PrincipalID string
	Account     string
	DisplayName string
	Username    string
	SeenAt      time.Time
}

type DayState struct {
	BotID            string
	PrincipalID      string
	Day              string
	Messages         int
	ExtraAllowed     int
	ExtraSpendMicros int64
	LimitTextSent    bool
	SpendTextSent    bool
	AwayTextSent     bool
	SilentUntil      time.Time
}

type AdmitDailyResult struct {
	Allowed         bool
	Exceeded        bool
	Silent          bool
	SendLimitNotice bool
	Messages        int
	Limit           int
	SilentUntil     time.Time
}

type Store struct {
	db             *sql.DB
	pepperProvider BlockPepperProvider
	pepperMu       sync.Mutex
	pepper         []byte
	now            func() time.Time
}

func NewStore(db *sql.DB, pepper BlockPepperProvider, now func() time.Time) (*Store, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "bots database must not be nil")
	}
	if now == nil {
		now = time.Now
	}
	return &Store{
		db:             db,
		pepperProvider: pepper,
		now:            now,
	}, nil
}

func (s *Store) loadPepper(ctx context.Context) ([]byte, error) {
	if s == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	s.pepperMu.Lock()
	defer s.pepperMu.Unlock()
	if len(s.pepper) >= minBlockPepperBytes {
		return s.pepper, nil
	}
	if s.pepperProvider == nil {
		return nil, errorf(ErrorCodeUnavailable, "bot block pepper provider is not configured")
	}
	raw, err := s.pepperProvider.GetOrCreateBotBlockPepper(ctx)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "load bot block pepper", err)
	}
	if len(raw) < minBlockPepperBytes {
		return nil, errorf(ErrorCodeUnavailable, "bot block pepper must be at least %d bytes", minBlockPepperBytes)
	}
	s.pepper = append([]byte(nil), raw...)
	return s.pepper, nil
}

func ComputeBlockHMAC(pepper []byte, scope, principalID string) (string, error) {
	if len(pepper) < minBlockPepperBytes {
		return "", errorf(ErrorCodeUnavailable, "bot block pepper must be at least %d bytes", minBlockPepperBytes)
	}
	trimmedScope := strings.TrimSpace(scope)
	trimmedPrincipal := strings.TrimSpace(principalID)
	if trimmedScope == "" || trimmedPrincipal == "" {
		return "", errorf(ErrorCodeInvalidArgument, "block scope and principal id are required")
	}
	mac := hmac.New(sha256.New, pepper)
	_, _ = mac.Write([]byte(blockHMACDomain))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(trimmedScope))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(trimmedPrincipal))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func (s *Store) Block(ctx context.Context, scope, principalID, blockedBy string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	trimmedScope := strings.TrimSpace(scope)
	trimmedPrincipal := strings.TrimSpace(principalID)
	if trimmedScope == "" || trimmedPrincipal == "" {
		return errorf(ErrorCodeInvalidArgument, "block scope and principal id are required")
	}
	by := strings.TrimSpace(blockedBy)
	if by == "" {
		by = "owner"
	}
	pepper, err := s.loadPepper(ctx)
	if err != nil {
		return err
	}
	digest, err := ComputeBlockHMAC(pepper, trimmedScope, trimmedPrincipal)
	if err != nil {
		return err
	}
	now := sqlite.FormatTime(s.now().UTC())
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO bot_block (scope, principal_hmac, blocked_at, blocked_by)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(scope, principal_hmac) DO UPDATE SET
			blocked_at = excluded.blocked_at,
			blocked_by = excluded.blocked_by`,
		trimmedScope, digest, now, by,
	)
	if err != nil {
		return fmt.Errorf("record bot block: %w", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) Unblock(ctx context.Context, scope, principalID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	trimmedScope := strings.TrimSpace(scope)
	trimmedPrincipal := strings.TrimSpace(principalID)
	if trimmedScope == "" || trimmedPrincipal == "" {
		return false, errorf(ErrorCodeInvalidArgument, "unblock scope and principal id are required")
	}
	pepper, err := s.loadPepper(ctx)
	if err != nil {
		return false, err
	}
	digest, err := ComputeBlockHMAC(pepper, trimmedScope, trimmedPrincipal)
	if err != nil {
		return false, err
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`DELETE FROM bot_block WHERE scope = ? AND principal_hmac = ?`,
		trimmedScope, digest,
	)
	if err != nil {
		return false, fmt.Errorf("delete bot block: %w", sqlite.Classify(err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read unblocked count: %w", err)
	}
	return n > 0, nil
}

func (s *Store) IsBlocked(ctx context.Context, botID, principalID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	trimmedBot := strings.TrimSpace(botID)
	trimmedPrincipal := strings.TrimSpace(principalID)
	if trimmedPrincipal == "" {
		return false, errorf(ErrorCodeInvalidArgument, "principal id is required")
	}
	pepper, err := s.loadPepper(ctx)
	if err != nil {
		return false, err
	}
	globalDigest, err := ComputeBlockHMAC(pepper, ScopeAll, trimmedPrincipal)
	if err != nil {
		return false, err
	}
	var found int
	if trimmedBot == "" || trimmedBot == ScopeAll {
		err = sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
			`SELECT 1 FROM bot_block WHERE scope = ? AND principal_hmac = ? LIMIT 1`,
			ScopeAll, globalDigest,
		).Scan(&found)
	} else {
		botDigest, dErr := ComputeBlockHMAC(pepper, trimmedBot, trimmedPrincipal)
		if dErr != nil {
			return false, dErr
		}
		err = sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
			`SELECT 1 FROM bot_block WHERE (scope = ? AND principal_hmac = ?) OR (scope = ? AND principal_hmac = ?) LIMIT 1`,
			trimmedBot, botDigest, ScopeAll, globalDigest,
		).Scan(&found)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check bot block: %w", sqlite.Classify(err))
	}
	return true, nil
}

func (s *Store) UpsertPerson(ctx context.Context, in *PersonUpsert) (Person, error) {
	if s == nil || s.db == nil {
		return Person{}, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	if in == nil {
		return Person{}, errorf(ErrorCodeInvalidArgument, "person upsert must not be nil")
	}
	botID := strings.TrimSpace(in.BotID)
	principalID := strings.TrimSpace(in.PrincipalID)
	if botID == "" || principalID == "" {
		return Person{}, errorf(ErrorCodeInvalidArgument, "bot id and principal id are required")
	}
	displayName := principal.SanitizeDisplayName(in.DisplayName)
	username := principal.SanitizeUsername(in.Username)
	account := strings.TrimSpace(in.Account)
	seenAt := in.SeenAt.UTC()
	if seenAt.IsZero() {
		seenAt = s.now().UTC()
	}
	at := sqlite.FormatTime(seenAt)
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO bot_person (bot_id, principal_id, account, display_name, username, first_seen_at, last_seen_at, assistant_notified)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0)
		ON CONFLICT(bot_id, principal_id) DO UPDATE SET
			account = CASE WHEN excluded.account <> '' THEN excluded.account ELSE bot_person.account END,
			display_name = CASE WHEN excluded.display_name <> '' THEN excluded.display_name ELSE bot_person.display_name END,
			username = CASE WHEN excluded.username <> '' THEN excluded.username ELSE bot_person.username END,
			last_seen_at = excluded.last_seen_at`,
		botID, principalID, account, displayName, username, at, at,
	)
	if err != nil {
		return Person{}, fmt.Errorf("upsert bot person: %w", sqlite.Classify(err))
	}
	person, _, err := s.GetPerson(ctx, botID, principalID)
	return person, err
}

func (s *Store) GetPerson(ctx context.Context, botID, principalID string) (Person, bool, error) {
	if s == nil || s.db == nil {
		return Person{}, false, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT bot_id, principal_id, account, display_name, username, first_seen_at, last_seen_at, assistant_notified
		FROM bot_person WHERE bot_id = ? AND principal_id = ?`,
		strings.TrimSpace(botID), strings.TrimSpace(principalID),
	)
	person, err := scanPerson(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Person{}, false, nil
	}
	if err != nil {
		return Person{}, false, fmt.Errorf("get bot person: %w", sqlite.Classify(err))
	}
	return person, true, nil
}

func (s *Store) LatestPersonByPrincipal(ctx context.Context, principalID string) (Person, bool, error) {
	if s == nil || s.db == nil {
		return Person{}, false, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT bot_id, principal_id, account, display_name, username, first_seen_at, last_seen_at, assistant_notified
		FROM bot_person WHERE principal_id = ? ORDER BY last_seen_at DESC LIMIT 1`,
		strings.TrimSpace(principalID),
	)
	person, err := scanPerson(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Person{}, false, nil
	}
	if err != nil {
		return Person{}, false, fmt.Errorf("lookup bot person: %w", sqlite.Classify(err))
	}
	return person, true, nil
}

func (s *Store) ListPeople(ctx context.Context, botID string, limit int) ([]Person, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 200
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT bot_id, principal_id, account, display_name, username, first_seen_at, last_seen_at, assistant_notified
		FROM bot_person WHERE bot_id = ? ORDER BY last_seen_at DESC, principal_id ASC LIMIT ?`,
		strings.TrimSpace(botID), limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list bot people: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var people []Person
	for rows.Next() {
		person, scanErr := scanPerson(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan bot person: %w", scanErr)
		}
		people = append(people, person)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate bot people: %w", sqlite.Classify(err))
	}
	return people, nil
}

func (s *Store) ClaimAssistantDisclosure(ctx context.Context, botID, principalID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE bot_person SET assistant_notified = 1
		WHERE bot_id = ? AND principal_id = ? AND assistant_notified = 0`,
		strings.TrimSpace(botID), strings.TrimSpace(principalID),
	)
	if err != nil {
		return false, fmt.Errorf("claim assistant disclosure: %w", sqlite.Classify(err))
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read disclosure rows affected: %w", err)
	}
	return n > 0, nil
}

func (s *Store) IsSilent(ctx context.Context, botID, principalID string, now time.Time) (bool, time.Time, error) {
	if s == nil || s.db == nil {
		return false, time.Time{}, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	return isSilentQuery(ctx, sqlite.Conn(ctx, s.db), strings.TrimSpace(botID), strings.TrimSpace(principalID), now.UTC())
}

func isSilentQuery(ctx context.Context, q sqlite.Querier, botID, principalID string, now time.Time) (bool, time.Time, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT silent_until FROM bot_day
		WHERE bot_id = ? AND principal_id = ? AND silent_until IS NOT NULL`,
		botID, principalID,
	)
	if err != nil {
		return false, time.Time{}, fmt.Errorf("check bot silence: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var latest time.Time
	for rows.Next() {
		var raw string
		if scanErr := rows.Scan(&raw); scanErr != nil {
			return false, time.Time{}, fmt.Errorf("scan bot silence: %w", scanErr)
		}
		until, pErr := sqlite.ParseTime(raw)
		if pErr != nil {
			continue
		}
		if until.After(latest) {
			latest = until
		}
	}
	if err := rows.Err(); err != nil {
		return false, time.Time{}, fmt.Errorf("iterate bot silence: %w", sqlite.Classify(err))
	}
	if !latest.IsZero() && now.Before(latest) {
		return true, latest, nil
	}
	return false, time.Time{}, nil
}

func (s *Store) SetSilentUntil(ctx context.Context, botID, principalID, day string, until time.Time) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	botID = strings.TrimSpace(botID)
	principalID = strings.TrimSpace(principalID)
	day = strings.TrimSpace(day)
	if botID == "" || principalID == "" || day == "" {
		return errorf(ErrorCodeInvalidArgument, "bot id, principal id, and day are required")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO bot_day (bot_id, principal_id, day, silent_until)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(bot_id, principal_id, day) DO UPDATE SET silent_until = excluded.silent_until`,
		botID, principalID, day, sqlite.FormatTime(until.UTC()),
	)
	if err != nil {
		return fmt.Errorf("set bot silence: %w", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) ClearSilence(ctx context.Context, botID, principalID string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE bot_day SET silent_until = NULL
		WHERE bot_id = ? AND principal_id = ? AND silent_until IS NOT NULL`,
		strings.TrimSpace(botID), strings.TrimSpace(principalID),
	)
	if err != nil {
		return fmt.Errorf("clear bot silence: %w", sqlite.Classify(err))
	}
	return nil
}

func (s *Store) AdmitDailyMessage(ctx context.Context, botID, principalID, day string, baseLimit int, now time.Time) (AdmitDailyResult, error) {
	if s == nil || s.db == nil {
		return AdmitDailyResult{}, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	botID = strings.TrimSpace(botID)
	principalID = strings.TrimSpace(principalID)
	day = strings.TrimSpace(day)
	if botID == "" || principalID == "" || day == "" {
		return AdmitDailyResult{}, errorf(ErrorCodeInvalidArgument, "bot id, principal id, and day are required")
	}
	if baseLimit < 0 {
		return AdmitDailyResult{}, errorf(ErrorCodeInvalidArgument, "base limit must not be negative")
	}
	var out AdmitDailyResult
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		silent, until, sErr := isSilentQuery(ctx, q, botID, principalID, now.UTC())
		if sErr != nil {
			return sErr
		}
		if silent {
			out = AdmitDailyResult{Silent: true, SilentUntil: until}
			return nil
		}
		var messages, extraAllowed, limitSent int
		qErr := q.QueryRowContext(ctx, `
			SELECT messages, extra_allowed, limit_text_sent
			FROM bot_day WHERE bot_id = ? AND principal_id = ? AND day = ?`,
			botID, principalID, day,
		).Scan(&messages, &extraAllowed, &limitSent)
		if qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
			return fmt.Errorf("read bot day state: %w", sqlite.Classify(qErr))
		}
		effectiveLimit := addIntSaturated(baseLimit, extraAllowed)
		if baseLimit > 0 && messages >= effectiveLimit {
			sendNotice := limitSent == 0
			if sendNotice {
				if _, uErr := q.ExecContext(ctx, `
					INSERT INTO bot_day (bot_id, principal_id, day, limit_text_sent)
					VALUES (?, ?, ?, 1)
					ON CONFLICT(bot_id, principal_id, day) DO UPDATE SET limit_text_sent = 1`,
					botID, principalID, day,
				); uErr != nil {
					return fmt.Errorf("mark limit text sent: %w", sqlite.Classify(uErr))
				}
			}
			out = AdmitDailyResult{
				Exceeded:        true,
				SendLimitNotice: sendNotice,
				Messages:        messages,
				Limit:           effectiveLimit,
			}
			return nil
		}
		if _, uErr := q.ExecContext(ctx, `
			INSERT INTO bot_day (bot_id, principal_id, day, messages)
			VALUES (?, ?, ?, 1)
			ON CONFLICT(bot_id, principal_id, day) DO UPDATE SET messages = bot_day.messages + 1`,
			botID, principalID, day,
		); uErr != nil {
			return fmt.Errorf("increment bot daily messages: %w", sqlite.Classify(uErr))
		}
		out = AdmitDailyResult{
			Allowed:  true,
			Messages: messages + 1,
			Limit:    effectiveLimit,
		}
		return nil
	})
	return out, err
}

func (s *Store) ClaimSpendNotice(ctx context.Context, botID, principalID, day string) (bool, error) {
	return s.claimDayFlag(ctx, botID, principalID, day, "spend_text_sent")
}

func (s *Store) ClaimBotSpendAlert(ctx context.Context, botID, day string) (bool, error) {
	return s.claimDayFlag(ctx, botID, "", day, "spend_text_sent")
}

func (s *Store) ClaimAwayNotice(ctx context.Context, botID, principalID, day string) (bool, error) {
	return s.claimDayFlag(ctx, botID, principalID, day, "away_text_sent")
}

func (s *Store) claimDayFlag(ctx context.Context, botID, principalID, day, column string) (bool, error) {
	if s == nil || s.db == nil {
		return false, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	botID = strings.TrimSpace(botID)
	principalID = strings.TrimSpace(principalID)
	day = strings.TrimSpace(day)
	if botID == "" || day == "" {
		return false, errorf(ErrorCodeInvalidArgument, "bot id and day are required")
	}
	var selectSQL, upsertSQL string
	switch column {
	case "spend_text_sent":
		selectSQL = `SELECT spend_text_sent FROM bot_day WHERE bot_id = ? AND principal_id = ? AND day = ?`
		upsertSQL = `INSERT INTO bot_day (bot_id, principal_id, day, spend_text_sent) VALUES (?, ?, ?, 1) ON CONFLICT(bot_id, principal_id, day) DO UPDATE SET spend_text_sent = 1`
	case "away_text_sent":
		selectSQL = `SELECT away_text_sent FROM bot_day WHERE bot_id = ? AND principal_id = ? AND day = ?`
		upsertSQL = `INSERT INTO bot_day (bot_id, principal_id, day, away_text_sent) VALUES (?, ?, ?, 1) ON CONFLICT(bot_id, principal_id, day) DO UPDATE SET away_text_sent = 1`
	default:
		return false, errorf(ErrorCodeInvalidArgument, "unsupported bot day flag %q", column)
	}
	var claimed bool
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		var already int
		qErr := q.QueryRowContext(ctx, selectSQL, botID, principalID, day).Scan(&already)
		if qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
			return fmt.Errorf("read bot day flag: %w", sqlite.Classify(qErr))
		}
		if already != 0 {
			return nil
		}
		if _, uErr := q.ExecContext(ctx, upsertSQL, botID, principalID, day); uErr != nil {
			return fmt.Errorf("set bot day flag: %w", sqlite.Classify(uErr))
		}
		claimed = true
		return nil
	})
	return claimed, err
}

func (s *Store) AllowExtraMessages(ctx context.Context, botID, principalID, day string, delta int) (int, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	botID = strings.TrimSpace(botID)
	principalID = strings.TrimSpace(principalID)
	day = strings.TrimSpace(day)
	if botID == "" || principalID == "" || day == "" {
		return 0, errorf(ErrorCodeInvalidArgument, "bot id, principal id, and day are required")
	}
	if delta < 0 {
		return 0, errorf(ErrorCodeInvalidArgument, "extra messages delta must not be negative")
	}
	if delta == 0 {
		delta = DefaultExtraMessages
	}
	var totalExtra int
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		var current int
		cErr := q.QueryRowContext(ctx,
			`SELECT extra_allowed FROM bot_day WHERE bot_id = ? AND principal_id = ? AND day = ?`,
			botID, principalID, day,
		).Scan(&current)
		if cErr != nil && !errors.Is(cErr, sql.ErrNoRows) {
			return fmt.Errorf("read extra bot messages: %w", sqlite.Classify(cErr))
		}
		if current < 0 || delta > math.MaxInt-current {
			return errorf(ErrorCodeInvalidArgument, "extra messages total exceeds supported range")
		}
		if _, err := q.ExecContext(ctx, `
			INSERT INTO bot_day (bot_id, principal_id, day, extra_allowed, limit_text_sent)
			VALUES (?, ?, ?, ?, 0)
			ON CONFLICT(bot_id, principal_id, day) DO UPDATE SET
				extra_allowed = bot_day.extra_allowed + excluded.extra_allowed,
				limit_text_sent = 0`,
			botID, principalID, day, delta,
		); err != nil {
			return fmt.Errorf("allow extra bot messages: %w", sqlite.Classify(err))
		}
		return q.QueryRowContext(ctx,
			`SELECT extra_allowed FROM bot_day WHERE bot_id = ? AND principal_id = ? AND day = ?`,
			botID, principalID, day,
		).Scan(&totalExtra)
	})
	return totalExtra, err
}

func (s *Store) AllowExtraSpend(ctx context.Context, botID, day string, deltaMicros int64) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	botID = strings.TrimSpace(botID)
	day = strings.TrimSpace(day)
	if botID == "" || day == "" {
		return 0, errorf(ErrorCodeInvalidArgument, "bot id and day are required")
	}
	if deltaMicros < 0 {
		return 0, errorf(ErrorCodeInvalidArgument, "extra spend delta must not be negative")
	}
	if deltaMicros == 0 {
		deltaMicros = DefaultExtraSpendMicros
	}
	var totalExtra int64
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		var current int64
		cErr := q.QueryRowContext(ctx,
			`SELECT extra_spend_micros FROM bot_day WHERE bot_id = ? AND principal_id = '' AND day = ?`,
			botID, day,
		).Scan(&current)
		if cErr != nil && !errors.Is(cErr, sql.ErrNoRows) {
			return fmt.Errorf("read extra bot spend: %w", sqlite.Classify(cErr))
		}
		if current < 0 || deltaMicros > math.MaxInt64-current {
			return errorf(ErrorCodeInvalidArgument, "extra spend total exceeds supported range")
		}
		if _, err := q.ExecContext(ctx, `
			INSERT INTO bot_day (bot_id, principal_id, day, extra_spend_micros, spend_text_sent)
			VALUES (?, '', ?, ?, 0)
			ON CONFLICT(bot_id, principal_id, day) DO UPDATE SET
				extra_spend_micros = bot_day.extra_spend_micros + excluded.extra_spend_micros,
				spend_text_sent = 0`,
			botID, day, deltaMicros,
		); err != nil {
			return fmt.Errorf("allow extra bot spend: %w", sqlite.Classify(err))
		}
		if _, err := q.ExecContext(ctx, `
			UPDATE bot_day SET spend_text_sent = 0 WHERE bot_id = ? AND day = ? AND spend_text_sent = 1`,
			botID, day,
		); err != nil {
			return fmt.Errorf("reset bot spend notices: %w", sqlite.Classify(err))
		}
		return q.QueryRowContext(ctx,
			`SELECT extra_spend_micros FROM bot_day WHERE bot_id = ? AND principal_id = '' AND day = ?`,
			botID, day,
		).Scan(&totalExtra)
	})
	return totalExtra, err
}

func addIntSaturated(a, b int) int {
	if b > 0 && a > math.MaxInt-b {
		return math.MaxInt
	}
	if b < 0 && a < math.MinInt-b {
		return math.MinInt
	}
	return a + b
}

func (s *Store) ExtraSpendMicros(ctx context.Context, botID, day string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	var extra int64
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT extra_spend_micros FROM bot_day WHERE bot_id = ? AND principal_id = '' AND day = ?`,
		strings.TrimSpace(botID), strings.TrimSpace(day),
	).Scan(&extra)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read extra bot spend: %w", sqlite.Classify(err))
	}
	return extra, nil
}

func (s *Store) DayStatus(ctx context.Context, botID, principalID, day string) (DayState, error) {
	if s == nil || s.db == nil {
		return DayState{}, errorf(ErrorCodeUnavailable, "bots store is unavailable")
	}
	st := DayState{
		BotID:       strings.TrimSpace(botID),
		PrincipalID: strings.TrimSpace(principalID),
		Day:         strings.TrimSpace(day),
	}
	var limitSent, spendSent, awaySent int
	var silentRaw sql.NullString
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT messages, extra_allowed, extra_spend_micros, limit_text_sent, spend_text_sent, away_text_sent, silent_until
		FROM bot_day WHERE bot_id = ? AND principal_id = ? AND day = ?`,
		st.BotID, st.PrincipalID, st.Day,
	).Scan(&st.Messages, &st.ExtraAllowed, &st.ExtraSpendMicros, &limitSent, &spendSent, &awaySent, &silentRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return DayState{}, fmt.Errorf("read bot day status: %w", sqlite.Classify(err))
	}
	st.LimitTextSent = limitSent != 0
	st.SpendTextSent = spendSent != 0
	st.AwayTextSent = awaySent != 0
	if silentRaw.Valid && silentRaw.String != "" {
		if t, pErr := sqlite.ParseTime(silentRaw.String); pErr == nil {
			st.SilentUntil = t
		}
	}
	return st, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanPerson(row rowScanner) (Person, error) {
	var p Person
	var firstRaw, lastRaw string
	var notified int
	if err := row.Scan(&p.BotID, &p.PrincipalID, &p.Account, &p.DisplayName, &p.Username, &firstRaw, &lastRaw, &notified); err != nil {
		return Person{}, err
	}
	first, err := sqlite.ParseTime(firstRaw)
	if err != nil {
		return Person{}, fmt.Errorf("parse bot person first_seen_at: %w", err)
	}
	last, err := sqlite.ParseTime(lastRaw)
	if err != nil {
		return Person{}, fmt.Errorf("parse bot person last_seen_at: %w", err)
	}
	p.FirstSeenAt = first
	p.LastSeenAt = last
	p.AssistantNotified = notified != 0
	return p, nil
}
