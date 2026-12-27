package principal

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const AccessOwnerActionEventKind = "access.owner_action.v1"

const AccessActionPairingInvalid = "pairing_invalid"

const (
	PairingIssued  = "issued"
	PairingPending = "pending"
)

type PairingRequest struct {
	ID           string
	PrincipalID  string
	Account      string
	BotID        string
	DisplayName  string
	Username     string
	FirstMessage string
	ReplyContext string
	CreatedAt    time.Time
	ExpiresAt    time.Time
}

type PairingIssue struct {
	ID            string
	CodeSHA256    string
	PrincipalID   string
	Account       string
	BotID         string
	DisplayName   string
	Username      string
	FirstMessage  string
	ReplyContext  string
	Now           time.Time
	TTL           time.Duration
	Cooldown      time.Duration
	MaxPerAccount int
	MaxPerBot     int
}

const MaxPairingReplyContextBytes = 4096

func NewPairingRequestID() string {
	return "pr_" + strings.ToLower(rand.Text())
}

type PrincipalGrant struct {
	PrincipalID string
	Account     string
	Class       string
	GrantedBy   string
	GrantedAt   time.Time
}

type PairingStore interface {
	Issue(ctx context.Context, issue *PairingIssue) (string, error)
	Approve(ctx context.Context, channel, codeSHA256, grantedBy string, now time.Time) (PairingRequest, bool, error)
	ApproveByID(ctx context.Context, id, grantedBy string, now time.Time) (PairingRequest, bool, error)
	DenyByID(ctx context.Context, id string) (PairingRequest, bool, error)
	GetByID(ctx context.Context, id string) (PairingRequest, bool, error)
	Pending(ctx context.Context, now time.Time) ([]PairingRequest, error)
	ClearPending(ctx context.Context) (int64, error)
	ClearPendingForPrincipal(ctx context.Context, principalID string) (int64, error)
	FailedApprovals(ctx context.Context, channel string, since time.Time) ([]time.Time, error)
}

type PrincipalGrantStore interface {
	Active(ctx context.Context, principalID, account string) (bool, error)
	List(ctx context.Context) ([]PrincipalGrant, error)
	Revoke(ctx context.Context, principalID string, at time.Time) ([]string, error)
}

type accessActionReader interface {
	AccessActionTimes(ctx context.Context, kind, action, channel string) ([]time.Time, error)
}

type sqlitePairingStore struct {
	db      *sql.DB
	actions accessActionReader
}

func NewPairingStore(db *sql.DB, actions accessActionReader) (PairingStore, error) {
	if db == nil {
		return nil, errNilArgument("database")
	}
	if actions == nil {
		return nil, errNilArgument("access action reader")
	}
	return &sqlitePairingStore{db: db, actions: actions}, nil
}

func NewPrincipalGrantStore(db *sql.DB) PrincipalGrantStore {
	return &sqlitePairingStore{db: db}
}

const pairingSelectColumns = `id, principal_id, account, bot_id, display_name, username, first_message, reply_context_json, created_at, expires_at, code_sha256`

func (s *sqlitePairingStore) Issue(ctx context.Context, issue *PairingIssue) (string, error) {
	if issue == nil || issue.CodeSHA256 == "" || issue.PrincipalID == "" || issue.Account == "" || issue.TTL <= 0 || (issue.MaxPerAccount <= 0 && issue.MaxPerBot <= 0) {
		return "", fault.New(ErrorCodeInvalidArgument, "pairing issue needs code, principal, account, lifetime and cap")
	}
	now := issue.Now.UTC()
	id := strings.TrimSpace(issue.ID)
	if id == "" {
		id = NewPairingRequestID()
		issue.ID = id
	}
	botID := strings.TrimSpace(issue.BotID)
	displayName := SanitizeDisplayName(issue.DisplayName)
	username := SanitizeUsername(issue.Username)
	firstMessage := SanitizeFirstMessage(issue.FirstMessage)
	replyContext := strings.TrimSpace(issue.ReplyContext)
	if len(replyContext) > MaxPairingReplyContextBytes {
		replyContext = ""
	}
	capLimit := issue.MaxPerAccount
	byBot := false
	if botID != "" && issue.MaxPerBot > 0 {
		capLimit = issue.MaxPerBot
		byBot = true
	} else if capLimit <= 0 {
		capLimit = issue.MaxPerBot
	}
	var outcome string
	if err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		pending, err := scanPairingRequests(ctx, q, `SELECT `+pairingSelectColumns+` FROM pairing_request`)
		if err != nil {
			return err
		}
		var stale []string
		open := 0
		for i := range pending {
			row := &pending[i]
			if !row.ExpiresAt.After(now) {
				stale = append(stale, row.code)
				continue
			}
			sameScope := row.Account == issue.Account
			if byBot {
				sameScope = row.BotID == botID
			}
			if !sameScope {
				continue
			}
			if row.PrincipalID == issue.PrincipalID && row.Account == issue.Account {
				if now.Sub(row.CreatedAt) < issue.Cooldown {
					issue.ID = row.ID
					outcome = PairingPending
					return nil
				}
				stale = append(stale, row.code)
				continue
			}
			open++
		}
		if open >= capLimit {
			outcome = PairingPending
			return nil
		}
		for _, code := range stale {
			if _, err := q.ExecContext(ctx, `DELETE FROM pairing_request WHERE code_sha256 = ?`, code); err != nil {
				return classify(fmt.Errorf("drop stale pairing request: %w", err))
			}
		}
		if _, err := q.ExecContext(ctx, `
INSERT INTO pairing_request (code_sha256, id, principal_id, account, bot_id, display_name, username, first_message, reply_context_json, created_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			issue.CodeSHA256, id, issue.PrincipalID, issue.Account, botID, displayName, username, firstMessage, replyContext, sqlite.FormatTime(now), sqlite.FormatTime(now.Add(issue.TTL)),
		); err != nil {
			return classify(fmt.Errorf("record pairing request: %w", err))
		}
		outcome = PairingIssued
		return nil
	}); err != nil {
		return "", err
	}
	return outcome, nil
}

func (s *sqlitePairingStore) Approve(ctx context.Context, channel, codeSHA256, grantedBy string, now time.Time) (PairingRequest, bool, error) {
	if channel == "" {
		return PairingRequest{}, false, fault.New(ErrorCodeInvalidArgument, "pairing approval needs a channel")
	}
	return s.approve(ctx, channel+":", codeSHA256, grantedBy, now)
}

func (s *sqlitePairingStore) approve(ctx context.Context, principalPrefix, codeSHA256, grantedBy string, now time.Time) (PairingRequest, bool, error) {
	if codeSHA256 == "" || grantedBy == "" {
		return PairingRequest{}, false, fault.New(ErrorCodeInvalidArgument, "pairing approval needs a code and a granter")
	}
	var request PairingRequest
	var found bool
	if err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		rows, err := scanPairingRequests(ctx, q, `SELECT `+pairingSelectColumns+` FROM pairing_request WHERE code_sha256 = ?`, codeSHA256)
		if err != nil {
			return err
		}
		if len(rows) == 0 || !rows[0].ExpiresAt.After(now) || !strings.HasPrefix(rows[0].PrincipalID, principalPrefix) {
			return nil
		}
		request = rows[0].PairingRequest
		if err := grantApprovedPairing(ctx, q, rows[0].code, &request, grantedBy, now); err != nil {
			return err
		}
		found = true
		return nil
	}); err != nil {
		return PairingRequest{}, false, err
	}
	return request, found, nil
}

func (s *sqlitePairingStore) ApproveByID(ctx context.Context, id, grantedBy string, now time.Time) (PairingRequest, bool, error) {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" || strings.TrimSpace(grantedBy) == "" {
		return PairingRequest{}, false, fault.New(ErrorCodeInvalidArgument, "pairing approval needs an id and a granter")
	}
	var request PairingRequest
	var found bool
	if err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		rows, err := scanPairingRequests(ctx, q, `SELECT `+pairingSelectColumns+` FROM pairing_request WHERE id = ?`, trimmedID)
		if err != nil {
			return err
		}
		if len(rows) == 0 || !rows[0].ExpiresAt.After(now) {
			return nil
		}
		request = rows[0].PairingRequest
		if err := grantApprovedPairing(ctx, q, rows[0].code, &request, grantedBy, now); err != nil {
			return err
		}
		found = true
		return nil
	}); err != nil {
		return PairingRequest{}, false, err
	}
	return request, found, nil
}

func (s *sqlitePairingStore) DenyByID(ctx context.Context, id string) (PairingRequest, bool, error) {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return PairingRequest{}, false, fault.New(ErrorCodeInvalidArgument, "pairing deny needs an id")
	}
	var request PairingRequest
	var found bool
	if err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		rows, err := scanPairingRequests(ctx, q, `SELECT `+pairingSelectColumns+` FROM pairing_request WHERE id = ?`, trimmedID)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		request = rows[0].PairingRequest
		if _, err := q.ExecContext(ctx, `DELETE FROM pairing_request WHERE code_sha256 = ?`, rows[0].code); err != nil {
			return classify(fmt.Errorf("deny pairing request: %w", err))
		}
		found = true
		return nil
	}); err != nil {
		return PairingRequest{}, false, err
	}
	return request, found, nil
}

func (s *sqlitePairingStore) GetByID(ctx context.Context, id string) (PairingRequest, bool, error) {
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return PairingRequest{}, false, fault.New(ErrorCodeInvalidArgument, "pairing lookup needs an id")
	}
	rows, err := scanPairingRequests(ctx, sqlite.Conn(ctx, s.db), `SELECT `+pairingSelectColumns+` FROM pairing_request WHERE id = ?`, trimmedID)
	if err != nil {
		return PairingRequest{}, false, err
	}
	if len(rows) == 0 {
		return PairingRequest{}, false, nil
	}
	return rows[0].PairingRequest, true, nil
}

func grantApprovedPairing(ctx context.Context, q sqlite.Querier, codeSHA256 string, request *PairingRequest, grantedBy string, now time.Time) error {
	at := sqlite.FormatTime(now.UTC())
	if _, err := q.ExecContext(ctx, `DELETE FROM pairing_request WHERE code_sha256 = ?`, codeSHA256); err != nil {
		return classify(fmt.Errorf("consume pairing request: %w", err))
	}
	if _, err := q.ExecContext(ctx, `
INSERT INTO principal_grant (principal_id, account, class, granted_at, granted_by)
VALUES (?, ?, 'trusted', ?, ?)
ON CONFLICT(principal_id, account) DO UPDATE SET
    granted_at = excluded.granted_at,
    granted_by = excluded.granted_by,
    revoked_at = NULL`,
		request.PrincipalID, request.Account, at, grantedBy,
	); err != nil {
		return classify(fmt.Errorf("record principal grant: %w", err))
	}
	return nil
}

func (s *sqlitePairingStore) Pending(ctx context.Context, now time.Time) ([]PairingRequest, error) {
	rows, err := scanPairingRequests(ctx, sqlite.Conn(ctx, s.db), `SELECT `+pairingSelectColumns+` FROM pairing_request`)
	if err != nil {
		return nil, err
	}
	pending := make([]PairingRequest, 0, len(rows))
	for i := range rows {
		if rows[i].ExpiresAt.After(now) {
			pending = append(pending, rows[i].PairingRequest)
		}
	}
	slices.SortFunc(pending, func(a, b PairingRequest) int {
		if c := strings.Compare(a.Account, b.Account); c != 0 {
			return c
		}
		return a.ExpiresAt.Compare(b.ExpiresAt)
	})
	return pending, nil
}

func (s *sqlitePairingStore) ClearPending(ctx context.Context) (int64, error) {
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `DELETE FROM pairing_request`)
	if err != nil {
		return 0, classify(fmt.Errorf("clear pairing requests: %w", err))
	}
	return result.RowsAffected()
}

func (s *sqlitePairingStore) ClearPendingForPrincipal(ctx context.Context, principalID string) (int64, error) {
	trimmed := strings.TrimSpace(principalID)
	if trimmed == "" {
		return 0, fault.New(ErrorCodeInvalidArgument, "principal id must not be empty")
	}
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `DELETE FROM pairing_request WHERE principal_id = ?`, trimmed)
	if err != nil {
		return 0, classify(fmt.Errorf("clear pairing requests for principal: %w", err))
	}
	return result.RowsAffected()
}

func (s *sqlitePairingStore) ClearPendingForPrincipalAndBot(ctx context.Context, principalID, botID string) (int64, error) {
	trimmed := strings.TrimSpace(principalID)
	if trimmed == "" {
		return 0, fault.New(ErrorCodeInvalidArgument, "principal id must not be empty")
	}
	trimmedBot := strings.TrimSpace(botID)
	if trimmedBot == "" || trimmedBot == "*" {
		return s.ClearPendingForPrincipal(ctx, trimmed)
	}
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`DELETE FROM pairing_request WHERE principal_id = ? AND (bot_id = ? OR bot_id = '')`,
		trimmed, trimmedBot,
	)
	if err != nil {
		return 0, classify(fmt.Errorf("clear pairing requests for principal and bot: %w", err))
	}
	return result.RowsAffected()
}

func (s *sqlitePairingStore) FailedApprovals(ctx context.Context, channel string, since time.Time) ([]time.Time, error) {
	times, err := s.actions.AccessActionTimes(ctx, AccessOwnerActionEventKind, AccessActionPairingInvalid, channel)
	if err != nil {
		return nil, err
	}
	var failures []time.Time
	for _, at := range times {
		if !at.Before(since) {
			failures = append(failures, at)
		}
	}
	slices.SortFunc(failures, time.Time.Compare)
	return failures, nil
}

func (s *sqlitePairingStore) Active(ctx context.Context, principalID, account string) (bool, error) {
	var found int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT 1 FROM principal_grant WHERE principal_id = ? AND account = ? AND revoked_at IS NULL`, principalID, account).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, classify(fmt.Errorf("read principal grant: %w", err))
	}
	return true, nil
}

func (s *sqlitePairingStore) List(ctx context.Context) ([]PrincipalGrant, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
SELECT principal_id, account, class, granted_by, granted_at FROM principal_grant
WHERE revoked_at IS NULL ORDER BY principal_id, account`)
	if err != nil {
		return nil, classify(fmt.Errorf("read principal grants: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var grants []PrincipalGrant
	for rows.Next() {
		var grant PrincipalGrant
		var grantedAt string
		if err := rows.Scan(&grant.PrincipalID, &grant.Account, &grant.Class, &grant.GrantedBy, &grantedAt); err != nil {
			return nil, classify(fmt.Errorf("scan principal grant: %w", err))
		}
		if grant.GrantedAt, err = sqlite.ParseTime(grantedAt); err != nil {
			return nil, fmt.Errorf("parse principal grant time: %w", err)
		}
		grants = append(grants, grant)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("read principal grants: %w", err))
	}
	return grants, nil
}

func (s *sqlitePairingStore) Revoke(ctx context.Context, principalID string, at time.Time) ([]string, error) {
	var accounts []string
	if err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		var err error
		accounts, err = activeGrantAccounts(ctx, q, principalID)
		if err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx, `UPDATE principal_grant SET revoked_at = ? WHERE principal_id = ? AND revoked_at IS NULL`, sqlite.FormatTime(at.UTC()), principalID); err != nil {
			return classify(fmt.Errorf("revoke principal grant: %w", err))
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return accounts, nil
}

func activeGrantAccounts(ctx context.Context, q sqlite.Querier, principalID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT account FROM principal_grant WHERE principal_id = ? AND revoked_at IS NULL ORDER BY account`, principalID)
	if err != nil {
		return nil, classify(fmt.Errorf("read principal grants: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var accounts []string
	for rows.Next() {
		var account string
		if err := rows.Scan(&account); err != nil {
			return nil, classify(fmt.Errorf("scan principal grant: %w", err))
		}
		accounts = append(accounts, account)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("read principal grants: %w", err))
	}
	return accounts, nil
}

type pairingRow struct {
	PairingRequest
	code string
}

func scanPairingRequests(ctx context.Context, q sqlite.Querier, query string, args ...any) ([]pairingRow, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classify(fmt.Errorf("read pairing requests: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var requests []pairingRow
	for rows.Next() {
		var row pairingRow
		var createdAt, expiresAt string
		if err := rows.Scan(&row.ID, &row.PrincipalID, &row.Account, &row.BotID, &row.DisplayName, &row.Username, &row.FirstMessage, &row.ReplyContext, &createdAt, &expiresAt, &row.code); err != nil {
			return nil, classify(fmt.Errorf("scan pairing request: %w", err))
		}
		if row.CreatedAt, err = sqlite.ParseTime(createdAt); err != nil {
			return nil, fmt.Errorf("parse pairing request time: %w", err)
		}
		if row.ExpiresAt, err = sqlite.ParseTime(expiresAt); err != nil {
			return nil, fmt.Errorf("parse pairing request expiry: %w", err)
		}
		requests = append(requests, row)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("read pairing requests: %w", err))
	}
	return requests, nil
}
