package appdevice

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type PushDeliveryEraser struct {
	db *sql.DB
}

func NewPushDeliveryEraser(db *sql.DB) *PushDeliveryEraser {
	return &PushDeliveryEraser{db: db}
}

func (e *PushDeliveryEraser) ErasePrincipal(ctx context.Context, state *principal.ErasureState) error {
	if e == nil || e.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "push delivery eraser database must not be nil")
	}
	if state == nil {
		return fault.New(ErrorCodeInvalidArgument, "erasure state must not be nil")
	}
	scope := state.Scope()
	conn := sqlite.Conn(ctx, e.db)
	hasPushTable, err := sqliteTableExists(ctx, conn, "app_push_delivery")
	if err != nil {
		return err
	}
	if !hasPushTable {
		return state.Record(principal.ErasureLinePushDeliveries, 0)
	}

	matchIDs, err := collectPrincipalPushRefIDs(ctx, conn, scope.PrincipalID)
	if err != nil {
		return err
	}
	if err := state.Record(principal.ErasureLinePushDeliveries, len(matchIDs)); err != nil {
		return err
	}
	if !scope.Apply || len(matchIDs) == 0 {
		return nil
	}
	for _, id := range matchIDs {
		if _, err := conn.ExecContext(ctx, `DELETE FROM app_push_delivery WHERE id = ?`, id); err != nil {
			return fmt.Errorf("erase app_push_delivery row %s: %w", id, sqlite.Classify(err))
		}
	}
	return nil
}

func collectPrincipalPushRefIDs(ctx context.Context, q sqlite.Querier, principalID string) ([]string, error) {
	needles := []string{principalID}
	extraQueries := []struct {
		table string
		query string
	}{
		{table: "session", query: `SELECT id FROM session WHERE owner_id = ?`},
		{table: "session_handoff", query: `SELECT session_id FROM session_handoff WHERE principal_id = ?`},
		{table: "pairing_request", query: `SELECT id FROM pairing_request WHERE principal_id = ? AND id != ''`},
	}
	seenNeedles := map[string]struct{}{principalID: {}}
	for _, spec := range extraQueries {
		exists, err := sqliteTableExists(ctx, q, spec.table)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		vals, err := queryStringList(ctx, q, spec.query, principalID)
		if err != nil {
			return nil, err
		}
		for _, v := range vals {
			if v == "" {
				continue
			}
			if _, ok := seenNeedles[v]; !ok {
				seenNeedles[v] = struct{}{}
				needles = append(needles, v)
			}
		}
	}

	rows, err := q.QueryContext(ctx, `SELECT id, ref_id, collapse_key, title, text FROM app_push_delivery`)
	if err != nil {
		return nil, fmt.Errorf("scan app_push_delivery for erasure: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()

	var matched []string
	for rows.Next() {
		var id, refID, collapseKey, title, text string
		if err := rows.Scan(&id, &refID, &collapseKey, &title, &text); err != nil {
			return nil, fmt.Errorf("scan app_push_delivery row: %w", sqlite.Classify(err))
		}
		if pushRowMatchesPrincipal(refID, collapseKey, title, text, principalID, needles) {
			matched = append(matched, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate app_push_delivery for erasure: %w", sqlite.Classify(err))
	}
	return matched, nil
}

func pushRowMatchesPrincipal(refID, collapseKey, title, text, principalID string, needles []string) bool {
	if principalID != "" && (containsBoundedToken(title, principalID) || containsBoundedToken(text, principalID)) {
		return true
	}
	for _, needle := range needles {
		if needle == "" {
			continue
		}
		if matchesDelimitedRef(refID, needle) || matchesDelimitedRef(collapseKey, needle) {
			return true
		}
	}
	return false
}

func matchesDelimitedRef(val, needle string) bool {
	return val == needle ||
		strings.HasSuffix(val, ":"+needle) ||
		strings.HasPrefix(val, needle+":") ||
		strings.Contains(val, ":"+needle+":")
}

func containsBoundedToken(s, token string) bool {
	if s == "" || token == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(s[offset:], token)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(token)
		leftOK := start == 0
		if !leftOK {
			r, _ := utf8.DecodeLastRuneInString(s[:start])
			leftOK = !isTokenChar(r)
		}
		rightOK := end == len(s)
		if !rightOK {
			r, _ := utf8.DecodeRuneInString(s[end:])
			rightOK = !isTokenChar(r)
		}
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isTokenChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == ':'
}

func sqliteTableExists(ctx context.Context, q sqlite.Querier, name string) (bool, error) {
	var found int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check table %s: %w", name, sqlite.Classify(err))
	}
	return true, nil
}

func queryStringList(ctx context.Context, q sqlite.Querier, query, arg string) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, arg)
	if err != nil {
		return nil, fmt.Errorf("query push erasure ids: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("scan push erasure id: %w", sqlite.Classify(err))
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate push erasure ids: %w", sqlite.Classify(err))
	}
	return out, nil
}
