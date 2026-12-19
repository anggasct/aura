package benchmark

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

var idBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

type SQLiteStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewSQLiteStore(db *sql.DB, now func() time.Time) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "db must not be nil")
	}
	if now == nil {
		now = time.Now
	}
	return &SQLiteStore{db: db, now: now}, nil
}

func newID(prefix string) (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", wrapError(ErrorCodeStorageFailed, "generate identifier", err)
	}
	return prefix + strings.ToLower(idBase32.EncodeToString(raw[:]))[:26], nil
}

type ListFilter struct {
	Status       string
	Category     string
	AgentID      string
	LimitationID string
	Limit        int
}

type ActivateInput struct {
	ID             string
	ExpectedDigest string
	Surface        string
	Reason         string
}

type RetireInput struct {
	ID             string
	ExpectedDigest string
	Surface        string
	Reason         string
}

const selectFixtureColumns = `id, slug, title, category, agent_id, limitation_id, source_session_hash,
	source_sequence, source_event_digest, source_tainted, status, origin, fixture_json,
	content_digest, retired_reason, version, created_at, updated_at, activated_at, retired_at`

func (s *SQLiteStore) Capture(ctx context.Context, in *CapturedFixtureInput) (Fixture, error) {
	if in == nil {
		return Fixture{}, errorf(ErrorCodeInvalidArgument, "capture input must not be nil")
	}
	return s.createFixture(ctx, in, StatusProposed, ActionCaptured)
}

func (s *SQLiteStore) CreateActive(ctx context.Context, in *CapturedFixtureInput) (Fixture, error) {
	if in == nil {
		return Fixture{}, errorf(ErrorCodeInvalidArgument, "fixture input must not be nil")
	}
	return s.createFixture(ctx, in, StatusActive, ActionActivated)
}

func (s *SQLiteStore) createFixture(ctx context.Context, in *CapturedFixtureInput, status, auditAction string) (Fixture, error) {
	if !slugPattern.MatchString(in.Slug) {
		return Fixture{}, errorf(ErrorCodeInvalidArgument, "invalid fixture slug %q", in.Slug)
	}
	if in.Title == "" || len(in.Title) > MaxTitleBytes || containsForbiddenRune(in.Title, false) {
		return Fixture{}, errorf(ErrorCodeInvalidArgument, "invalid fixture title")
	}
	if !IsValidCategory(in.Category) {
		return Fixture{}, errorf(ErrorCodeInvalidArgument, "invalid fixture category %q", in.Category)
	}
	agentID := in.AgentID
	if agentID == "" {
		agentID = "main"
	}
	if !agentPattern.MatchString(agentID) {
		return Fixture{}, errorf(ErrorCodeInvalidArgument, "invalid agent_id %q", agentID)
	}
	if len(in.ContentDigest) != 64 {
		return Fixture{}, errorf(ErrorCodeInvalidArgument, "invalid content_digest")
	}
	origin := in.Origin
	if origin == "" {
		origin = OriginCapture
	}
	if origin != OriginCapture && origin != OriginOwner {
		return Fixture{}, errorf(ErrorCodeInvalidArgument, "invalid origin %q", origin)
	}
	surface := in.Surface
	if surface == "" {
		surface = "cli"
	}

	fixtureID, err := newID("bmf_")
	if err != nil {
		return Fixture{}, err
	}
	auditID, err := newID("bfa_")
	if err != nil {
		return Fixture{}, err
	}
	now := s.now().UTC()
	nowText := sqlite.FormatTime(now)
	var activatedAt any
	if status == StatusActive {
		activatedAt = nowText
	}
	taintedInt := 0
	if in.SourceTainted {
		taintedInt = 1
	}
	if in.SourceSequence > math.MaxInt64 {
		return Fixture{}, errorf(ErrorCodeInvalidArgument, "source_sequence out of range")
	}
	seqDB := int64(in.SourceSequence)

	var created Fixture
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		_, execErr := q.ExecContext(txCtx,
			`INSERT INTO benchmark_fixture (
				id, slug, title, category, agent_id, limitation_id, source_session_hash,
				source_sequence, source_event_digest, source_tainted, status, origin,
				fixture_json, content_digest, retired_reason, version, created_at, updated_at, activated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 1, ?, ?, ?)`,
			fixtureID, in.Slug, in.Title, in.Category, agentID, in.LimitationID, in.SourceSessionHash,
			seqDB, in.SourceEventDigest, taintedInt, status, origin,
			string(in.FixtureJSON), in.ContentDigest, nowText, nowText, activatedAt,
		)
		if execErr != nil {
			return mapSQLiteError(execErr, "insert benchmark fixture")
		}
		_, execErr = q.ExecContext(txCtx,
			`INSERT INTO benchmark_fixture_audit (
				id, fixture_id, action, surface, from_digest, to_digest, reason, created_at
			) VALUES (?, ?, ?, ?, '', ?, ?, ?)`,
			auditID, fixtureID, auditAction, surface, in.ContentDigest, in.Reason, nowText,
		)
		if execErr != nil {
			return mapSQLiteError(execErr, "insert benchmark fixture audit")
		}
		loaded, loadErr := getFixtureByIDOrSlug(txCtx, q, fixtureID)
		if loadErr != nil {
			return loadErr
		}
		created = loaded
		return nil
	})
	if err != nil {
		return Fixture{}, err
	}
	return created, nil
}

func (s *SQLiteStore) GetByIDOrSlug(ctx context.Context, idOrSlug string) (Fixture, error) {
	idOrSlug = strings.TrimSpace(idOrSlug)
	if idOrSlug == "" {
		return Fixture{}, errorf(ErrorCodeInvalidArgument, "fixture id or slug is required")
	}
	return getFixtureByIDOrSlug(ctx, sqlite.Conn(ctx, s.db), idOrSlug)
}

func getFixtureByIDOrSlug(ctx context.Context, q sqlite.Querier, idOrSlug string) (Fixture, error) {
	row := q.QueryRowContext(ctx,
		`SELECT `+selectFixtureColumns+`
		 FROM benchmark_fixture
		 WHERE id = ? OR slug = ?
		 LIMIT 1`,
		idOrSlug, idOrSlug,
	)
	f, err := scanFixture(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Fixture{}, errorf(ErrorCodeNotFound, "benchmark fixture %q not found", idOrSlug)
	}
	if err != nil {
		return Fixture{}, mapSQLiteError(err, "load benchmark fixture")
	}
	return f, nil
}

func (s *SQLiteStore) List(ctx context.Context, filter *ListFilter) ([]Fixture, error) {
	if filter == nil {
		filter = &ListFilter{}
	}
	limit := filter.Limit
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	var clauses []string
	var args []any
	if filter.Status != "" && filter.Status != "all" {
		if !IsValidStatus(filter.Status) {
			return nil, errorf(ErrorCodeInvalidArgument, "invalid status %q", filter.Status)
		}
		clauses = append(clauses, "status = ?")
		args = append(args, filter.Status)
	}
	if filter.Category != "" {
		if !IsValidCategory(filter.Category) {
			return nil, errorf(ErrorCodeInvalidArgument, "invalid category %q", filter.Category)
		}
		clauses = append(clauses, "category = ?")
		args = append(args, filter.Category)
	}
	if filter.AgentID != "" {
		clauses = append(clauses, "agent_id = ?")
		args = append(args, filter.AgentID)
	}
	if filter.LimitationID != "" {
		clauses = append(clauses, "limitation_id = ?")
		args = append(args, filter.LimitationID)
	}

	query := `SELECT ` + selectFixtureColumns + ` FROM benchmark_fixture`
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, " AND ")
	}
	query += ` ORDER BY slug ASC LIMIT ?`
	args = append(args, limit)

	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapSQLiteError(err, "list benchmark fixtures")
	}
	defer func() { _ = rows.Close() }()

	var out []Fixture
	for rows.Next() {
		f, scanErr := scanFixture(rows)
		if scanErr != nil {
			return nil, mapSQLiteError(scanErr, "scan benchmark fixture")
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, mapSQLiteError(err, "iterate benchmark fixtures")
	}
	return out, nil
}

func (s *SQLiteStore) Activate(ctx context.Context, in *ActivateInput) (Fixture, error) {
	if in == nil || strings.TrimSpace(in.ID) == "" {
		return Fixture{}, errorf(ErrorCodeInvalidArgument, "fixture id is required")
	}
	surface := strings.TrimSpace(in.Surface)
	if surface == "" {
		surface = "cli"
	}
	auditID, err := newID("bfa_")
	if err != nil {
		return Fixture{}, err
	}
	now := sqlite.FormatTime(s.now().UTC())

	var updated Fixture
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		cur, loadErr := getFixtureByIDOrSlug(txCtx, q, in.ID)
		if loadErr != nil {
			return loadErr
		}
		if cur.Status != StatusProposed {
			return errorf(ErrorCodeInvalidState, "fixture %q cannot be activated from status %q", cur.Slug, cur.Status)
		}
		if in.ExpectedDigest != "" && cur.ContentDigest != in.ExpectedDigest {
			return errorf(ErrorCodeConflict, "fixture %q digest changed before activation", cur.Slug)
		}
		res, execErr := q.ExecContext(txCtx,
			`UPDATE benchmark_fixture
			 SET status = ?, version = version + 1, updated_at = ?, activated_at = ?
			 WHERE id = ? AND status = ? AND version = ?`,
			StatusActive, now, now, cur.ID, StatusProposed, cur.Version,
		)
		if execErr != nil {
			return mapSQLiteError(execErr, "activate benchmark fixture")
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return errorf(ErrorCodeConflict, "fixture %q changed concurrently", cur.Slug)
		}
		_, execErr = q.ExecContext(txCtx,
			`INSERT INTO benchmark_fixture_audit (
				id, fixture_id, action, surface, from_digest, to_digest, reason, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			auditID, cur.ID, ActionActivated, surface, cur.ContentDigest, cur.ContentDigest, in.Reason, now,
		)
		if execErr != nil {
			return mapSQLiteError(execErr, "insert activation audit")
		}
		loaded, loadErr := getFixtureByIDOrSlug(txCtx, q, cur.ID)
		if loadErr != nil {
			return loadErr
		}
		updated = loaded
		return nil
	})
	if err != nil {
		return Fixture{}, err
	}
	return updated, nil
}

func (s *SQLiteStore) Retire(ctx context.Context, in *RetireInput) (Fixture, error) {
	if in == nil || strings.TrimSpace(in.ID) == "" {
		return Fixture{}, errorf(ErrorCodeInvalidArgument, "fixture id is required")
	}
	reason := strings.TrimSpace(in.Reason)
	if len(reason) > MaxReasonBytes || containsForbiddenRune(reason, false) {
		return Fixture{}, errorf(ErrorCodeInvalidArgument, "invalid retirement reason")
	}
	surface := strings.TrimSpace(in.Surface)
	if surface == "" {
		surface = "cli"
	}
	auditID, err := newID("bfa_")
	if err != nil {
		return Fixture{}, err
	}
	now := sqlite.FormatTime(s.now().UTC())

	var updated Fixture
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		cur, loadErr := getFixtureByIDOrSlug(txCtx, q, in.ID)
		if loadErr != nil {
			return loadErr
		}
		if cur.Status == StatusRetired {
			return errorf(ErrorCodeInvalidState, "fixture %q is already retired", cur.Slug)
		}
		if in.ExpectedDigest != "" && cur.ContentDigest != in.ExpectedDigest {
			return errorf(ErrorCodeConflict, "fixture %q digest changed before retirement", cur.Slug)
		}
		res, execErr := q.ExecContext(txCtx,
			`UPDATE benchmark_fixture
			 SET status = ?, retired_reason = ?, version = version + 1, updated_at = ?, retired_at = ?
			 WHERE id = ? AND version = ?`,
			StatusRetired, reason, now, now, cur.ID, cur.Version,
		)
		if execErr != nil {
			return mapSQLiteError(execErr, "retire benchmark fixture")
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return errorf(ErrorCodeConflict, "fixture %q changed concurrently", cur.Slug)
		}
		_, execErr = q.ExecContext(txCtx,
			`INSERT INTO benchmark_fixture_audit (
				id, fixture_id, action, surface, from_digest, to_digest, reason, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			auditID, cur.ID, ActionRetired, surface, cur.ContentDigest, cur.ContentDigest, reason, now,
		)
		if execErr != nil {
			return mapSQLiteError(execErr, "insert retirement audit")
		}
		loaded, loadErr := getFixtureByIDOrSlug(txCtx, q, cur.ID)
		if loadErr != nil {
			return loadErr
		}
		updated = loaded
		return nil
	})
	if err != nil {
		return Fixture{}, err
	}
	return updated, nil
}

func (s *SQLiteStore) ListAudits(ctx context.Context, fixtureID string, limit int) ([]FixtureAudit, error) {
	if limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	if limit == 0 {
		limit = 20
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id, fixture_id, action, surface, from_digest, to_digest, reason, created_at
		 FROM benchmark_fixture_audit
		 WHERE fixture_id = ?
		 ORDER BY created_at DESC
		 LIMIT ?`,
		fixtureID, limit,
	)
	if err != nil {
		return nil, mapSQLiteError(err, "list benchmark fixture audits")
	}
	defer func() { _ = rows.Close() }()

	var out []FixtureAudit
	for rows.Next() {
		var a FixtureAudit
		var createdAtText string
		if scanErr := rows.Scan(&a.ID, &a.FixtureID, &a.Action, &a.Surface, &a.FromDigest, &a.ToDigest, &a.Reason, &createdAtText); scanErr != nil {
			return nil, mapSQLiteError(scanErr, "scan benchmark fixture audit")
		}
		t, parseErr := sqlite.ParseTime(createdAtText)
		if parseErr != nil {
			return nil, wrapError(ErrorCodeStorageFailed, "parse audit created_at", parseErr)
		}
		a.CreatedAt = t
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, mapSQLiteError(err, "iterate benchmark fixture audits")
	}
	return out, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanFixture(row rowScanner) (Fixture, error) {
	var f Fixture
	var sourceSeq int64
	var sourceTainted int
	var fixtureJSON string
	var createdAtText, updatedAtText string
	var activatedAtText, retiredAtText sql.NullString

	err := row.Scan(
		&f.ID, &f.Slug, &f.Title, &f.Category, &f.AgentID, &f.LimitationID,
		&f.SourceSessionHash, &sourceSeq, &f.SourceEventDigest, &sourceTainted,
		&f.Status, &f.Origin, &fixtureJSON, &f.ContentDigest, &f.RetiredReason,
		&f.Version, &createdAtText, &updatedAtText, &activatedAtText, &retiredAtText,
	)
	if err != nil {
		return Fixture{}, err
	}
	if sourceSeq < 0 {
		return Fixture{}, errorf(ErrorCodeStorageFailed, "negative source_sequence %d", sourceSeq)
	}
	f.SourceSequence = uint64(sourceSeq)
	f.SourceTainted = sourceTainted == 1
	f.FixtureJSON = json.RawMessage(fixtureJSON)

	createdAt, err := sqlite.ParseTime(createdAtText)
	if err != nil {
		return Fixture{}, wrapError(ErrorCodeStorageFailed, "parse fixture created_at", err)
	}
	updatedAt, err := sqlite.ParseTime(updatedAtText)
	if err != nil {
		return Fixture{}, wrapError(ErrorCodeStorageFailed, "parse fixture updated_at", err)
	}
	f.CreatedAt = createdAt
	f.UpdatedAt = updatedAt

	if activatedAtText.Valid && activatedAtText.String != "" {
		t, err := sqlite.ParseTime(activatedAtText.String)
		if err != nil {
			return Fixture{}, wrapError(ErrorCodeStorageFailed, "parse fixture activated_at", err)
		}
		f.ActivatedAt = &t
	}
	if retiredAtText.Valid && retiredAtText.String != "" {
		t, err := sqlite.ParseTime(retiredAtText.String)
		if err != nil {
			return Fixture{}, wrapError(ErrorCodeStorageFailed, "parse fixture retired_at", err)
		}
		f.RetiredAt = &t
	}
	return f, nil
}

func mapSQLiteError(err error, contextMsg string) error {
	if err == nil {
		return nil
	}
	classified := sqlite.Classify(err)
	switch {
	case fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique):
		return wrapError(ErrorCodeConflict, contextMsg+": duplicate key", err)
	case fault.HasCode(classified, sqlite.ErrorCodeConstraintForeignKey),
		fault.HasCode(classified, sqlite.ErrorCodeConstraintCheck),
		fault.HasCode(classified, sqlite.ErrorCodeConstraintNotNull):
		return wrapError(ErrorCodeInvalidArgument, contextMsg+": constraint violation", err)
	default:
		return wrapError(ErrorCodeStorageFailed, contextMsg, err)
	}
}
