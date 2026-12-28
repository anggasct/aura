package imagegen

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	defaultListLimit = 20
	maxListLimit     = 50
	maxAncestorDepth = 32
)

const provenanceSelectColumns = `
	gi.id, gi.artifact_id, gi.owner_id, gi.session_id, gi.project_id, gi.turn_id, gi.operation,
	gi.provider, gi.protocol, gi.model_definition_id, gi.output_sha256, gi.prompt_sha256, gi.prompt_text,
	gi.mime, gi.width, gi.height, gi.encoded_bytes, gi.params_json,
	gi.parent_artifact_id, gi.mask_artifact_id, gi.reference_artifact_ids_json,
	gi.c2pa_status, gi.provenance_sig_ed25519, gi.cost_micros, gi.reservation_id, gi.created_at`

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, errNilArgument("database")
	}
	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

func nullableText(v string) any {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return v
}

func (s *SQLiteStore) Create(ctx context.Context, rec *ProvenanceRecord) error {
	if s == nil {
		return errNilArgument("store")
	}
	if rec == nil {
		return errNilArgument("provenance record")
	}
	refs := rec.ReferenceArtifactIDs
	if refs == nil {
		refs = []string{}
	}
	refsJSON, err := json.Marshal(refs)
	if err != nil {
		return fmt.Errorf("imagegen: marshal reference artifact ids: %w", err)
	}
	paramsJSON := rec.ParamsJSON
	if len(paramsJSON) == 0 {
		paramsJSON = json.RawMessage(`{}`)
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO generated_image (
			id, artifact_id, owner_id, session_id, project_id, turn_id, operation,
			provider, protocol, model_definition_id, output_sha256, prompt_sha256, prompt_text,
			mime, width, height, encoded_bytes, params_json,
			parent_artifact_id, mask_artifact_id, reference_artifact_ids_json,
			c2pa_status, provenance_sig_ed25519, cost_micros, reservation_id, created_at, deleted_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '')`,
		rec.ID, nullableText(rec.ArtifactID), rec.OwnerID, nullableText(rec.SessionID), strings.TrimSpace(rec.ProjectID), rec.TurnID, string(rec.Operation),
		rec.Provider, string(rec.Protocol), rec.ModelDefinitionID, rec.OutputSHA256, rec.PromptSHA256, rec.PromptText,
		rec.MIME, rec.Width, rec.Height, rec.EncodedBytes, string(paramsJSON),
		rec.ParentArtifactID, rec.MaskArtifactID, string(refsJSON),
		rec.C2PAStatus, rec.ProvenanceSigEd25519, rec.CostMicros, rec.ReservationID, rec.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		classified := sqlite.Classify(err)
		if fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) || fault.HasCode(classified, sqlite.ErrorCodeConstraintCheck) || fault.HasCode(classified, sqlite.ErrorCodeConstraintForeignKey) {
			return wrapError(ErrorCodeInvalidArgument, "generated image record violates storage constraint", classified)
		}
		return fmt.Errorf("imagegen: insert generated image: %w", classified)
	}
	return nil
}

func (s *SQLiteStore) Get(ctx context.Context, ownerID, idOrArtifactID string) (*ProvenanceRecord, error) {
	if s == nil {
		return nil, errNilArgument("store")
	}
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(idOrArtifactID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "owner_id and image id are required")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT `+provenanceSelectColumns+`
		FROM generated_image gi
		WHERE gi.owner_id = ? AND gi.deleted_at = '' AND (gi.id = ? OR gi.artifact_id = ?)
		LIMIT 1`,
		ownerID, idOrArtifactID, idOrArtifactID,
	)
	rec, err := scanProvenanceRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeNotFound, "generated image not found")
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func (s *SQLiteStore) GetByArtifactID(ctx context.Context, ownerID, artifactID string) (*ProvenanceRecord, error) {
	if s == nil {
		return nil, errNilArgument("store")
	}
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(artifactID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "owner_id and artifact_id are required")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT `+provenanceSelectColumns+`
		FROM generated_image gi
		WHERE gi.owner_id = ? AND gi.deleted_at = '' AND gi.artifact_id = ?
		LIMIT 1`,
		ownerID, artifactID,
	)
	rec, err := scanProvenanceRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errorf(ErrorCodeNotFound, "generated image not found")
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func buildFTSMatchQuery(raw string) string {
	tokens := strings.Fields(strings.TrimSpace(raw))
	if len(tokens) == 0 {
		return ""
	}
	quoted := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		cleaned := strings.ReplaceAll(tok, `"`, `""`)
		if cleaned != "" {
			quoted = append(quoted, `"`+cleaned+`"*`)
		}
	}
	return strings.Join(quoted, " AND ")
}

func (s *SQLiteStore) List(ctx context.Context, filter *ListFilter) (records []ProvenanceRecord, cursor string, retErr error) {
	if filter == nil {
		filter = &ListFilter{}
	}
	if s == nil {
		return nil, "", errNilArgument("store")
	}
	if strings.TrimSpace(filter.OwnerID) == "" {
		return nil, "", errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	limit := filter.Limit
	if limit == 0 {
		limit = defaultListLimit
	}
	if limit < 0 || limit > maxListLimit {
		return nil, "", errorf(ErrorCodeInvalidArgument, "limit must be between 1 and %d", maxListLimit)
	}

	var (
		fromClause = "generated_image gi"
		where      []string
		args       []any
	)
	if ftsQuery := buildFTSMatchQuery(filter.Query); ftsQuery != "" {
		fromClause = "generated_image gi JOIN generated_image_fts fts ON fts.rowid = gi.rowid"
		where = append(where, "generated_image_fts MATCH ?")
		args = append(args, ftsQuery)
	}
	where = append(where, "gi.owner_id = ?", "gi.deleted_at = ''")
	args = append(args, filter.OwnerID)
	if sid := strings.TrimSpace(filter.SessionID); sid != "" {
		where = append(where, "gi.session_id = ?")
		args = append(args, sid)
	}
	if pid := strings.TrimSpace(filter.ProjectID); pid != "" {
		where = append(where, "gi.project_id = ?")
		args = append(args, pid)
	}
	if parent := strings.TrimSpace(filter.ParentArtifactID); parent != "" {
		where = append(where, "gi.parent_artifact_id = ?")
		args = append(args, parent)
	}
	if cursor := strings.TrimSpace(filter.Cursor); cursor != "" {
		curTime, curID, err := decodeListCursor(cursor)
		if err != nil {
			return nil, "", errorf(ErrorCodeInvalidArgument, "invalid list cursor")
		}
		where = append(where, "(gi.created_at < ? OR (gi.created_at = ? AND gi.id < ?))")
		args = append(args, curTime, curTime, curID)
	}
	args = append(args, limit+1)

	query := `
		SELECT ` + provenanceSelectColumns + `
		FROM ` + fromClause + `
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY gi.created_at DESC, gi.id DESC
		LIMIT ?`

	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("imagegen: list generated images: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]ProvenanceRecord, 0, limit)
	for rows.Next() {
		rec, scanErr := scanProvenanceRow(rows)
		if scanErr != nil {
			return nil, "", scanErr
		}
		items = append(items, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("imagegen: iterate generated images: %w", err)
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		nextCursor = encodeListCursor(last.CreatedAt.UTC().Format(time.RFC3339Nano), last.ID)
	}
	return items, nextCursor, nil
}

func (s *SQLiteStore) Ancestors(ctx context.Context, ownerID, startParentArtifactID string) ([]ProvenanceRecord, error) {
	if s == nil {
		return nil, errNilArgument("store")
	}
	var chain []ProvenanceRecord
	seen := make(map[string]bool)
	current := strings.TrimSpace(startParentArtifactID)
	for range maxAncestorDepth {
		if current == "" || seen[current] {
			break
		}
		seen[current] = true
		rec, err := s.Get(ctx, ownerID, current)
		if err != nil {
			if fault.HasCode(err, ErrorCodeNotFound) {
				break
			}
			return nil, err
		}
		chain = append(chain, *rec)
		current = strings.TrimSpace(rec.ParentArtifactID)
	}
	return chain, nil
}

func (s *SQLiteStore) Children(ctx context.Context, ownerID, artifactID string) ([]ProvenanceRecord, error) {
	if s == nil {
		return nil, errNilArgument("store")
	}
	if strings.TrimSpace(artifactID) == "" {
		return []ProvenanceRecord{}, nil
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT `+provenanceSelectColumns+`
		FROM generated_image gi
		WHERE gi.owner_id = ? AND gi.deleted_at = '' AND gi.parent_artifact_id = ?
		ORDER BY gi.created_at DESC, gi.id DESC
		LIMIT ?`,
		ownerID, artifactID, maxListLimit,
	)
	if err != nil {
		return nil, fmt.Errorf("imagegen: list child images: %w", err)
	}
	defer func() { _ = rows.Close() }()

	children := make([]ProvenanceRecord, 0)
	for rows.Next() {
		rec, scanErr := scanProvenanceRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		children = append(children, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("imagegen: iterate child images: %w", err)
	}
	return children, nil
}

func (s *SQLiteStore) SoftDelete(ctx context.Context, ownerID, idOrArtifactID string, deletedAt time.Time) (*ProvenanceRecord, error) {
	if s == nil {
		return nil, errNilArgument("store")
	}
	rec, err := s.Get(ctx, ownerID, idOrArtifactID)
	if err != nil {
		return nil, err
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE generated_image
		SET deleted_at = ?, artifact_id = NULL
		WHERE owner_id = ? AND id = ? AND deleted_at = ''`,
		deletedAt.UTC().Format(time.RFC3339Nano), ownerID, rec.ID,
	)
	if err != nil {
		return nil, fmt.Errorf("imagegen: soft delete generated image: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("imagegen: check soft delete rows: %w", err)
	}
	if affected == 0 {
		return nil, errorf(ErrorCodeNotFound, "generated image not found")
	}
	return rec, nil
}

func (s *SQLiteStore) IsArtifactReferencedByLiveImage(ctx context.Context, artifactID string) (bool, error) {
	if s == nil {
		return false, errNilArgument("store")
	}
	artID := strings.TrimSpace(artifactID)
	if artID == "" {
		return false, nil
	}
	var count int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM generated_image
		WHERE deleted_at = ''
		  AND (
			artifact_id = ?
			OR parent_artifact_id = ?
			OR mask_artifact_id = ?
			OR EXISTS (
				SELECT 1 FROM json_each(reference_artifact_ids_json) WHERE value = ?
			)
		  )`,
		artID, artID, artID, artID,
	).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("imagegen: check artifact references: %w", err)
	}
	return count > 0, nil
}

func (s *SQLiteStore) LiveArtifactIDsForSessions(ctx context.Context, ownerID string, sessionIDs []string) ([]string, error) {
	if s == nil {
		return nil, errNilArgument("store")
	}
	filtered := make([]string, 0, len(sessionIDs))
	for _, id := range sessionIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			filtered = append(filtered, trimmed)
		}
	}
	if len(filtered) == 0 {
		return nil, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(filtered)), ",")
	args := make([]any, 0, len(filtered)+1)
	args = append(args, strings.TrimSpace(ownerID))
	for _, id := range filtered {
		args = append(args, id)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT artifact_id
		FROM generated_image
		WHERE owner_id = ?
		  AND deleted_at = ''
		  AND artifact_id IS NOT NULL
		  AND session_id IN (`+placeholders+`)`,
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("imagegen: list live gallery artifact ids: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var ids []string
	for rows.Next() {
		var artID string
		if scanErr := rows.Scan(&artID); scanErr != nil {
			return nil, fmt.Errorf("imagegen: scan live gallery artifact id: %w", scanErr)
		}
		if artID != "" {
			ids = append(ids, artID)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("imagegen: iterate live gallery artifact ids: %w", err)
	}
	return ids, nil
}

func (s *SQLiteStore) HardDeleteByIDs(ctx context.Context, ids []string) {
	if s == nil || len(ids) == 0 {
		return
	}
	q := sqlite.Conn(ctx, s.db)
	for _, id := range ids {
		_, _ = q.ExecContext(ctx, `DELETE FROM generated_image WHERE id = ?`, id)
	}
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanProvenanceRow(row rowScanner) (ProvenanceRecord, error) {
	var (
		rec        ProvenanceRecord
		artifactID sql.NullString
		sessionID  sql.NullString
		op         string
		proto      string
		paramsRaw  string
		refsRaw    string
		createdRaw string
	)
	if err := row.Scan(
		&rec.ID, &artifactID, &rec.OwnerID, &sessionID, &rec.ProjectID, &rec.TurnID, &op,
		&rec.Provider, &proto, &rec.ModelDefinitionID, &rec.OutputSHA256, &rec.PromptSHA256, &rec.PromptText,
		&rec.MIME, &rec.Width, &rec.Height, &rec.EncodedBytes, &paramsRaw,
		&rec.ParentArtifactID, &rec.MaskArtifactID, &refsRaw,
		&rec.C2PAStatus, &rec.ProvenanceSigEd25519, &rec.CostMicros, &rec.ReservationID, &createdRaw,
	); err != nil {
		return ProvenanceRecord{}, err
	}
	if artifactID.Valid {
		rec.ArtifactID = artifactID.String
	}
	if sessionID.Valid {
		rec.SessionID = sessionID.String
	}
	rec.Operation = OperationKind(op)
	rec.Protocol = Protocol(proto)
	rec.ParamsJSON = json.RawMessage(paramsRaw)
	if refsRaw != "" && refsRaw != "[]" {
		var refs []string
		if err := json.Unmarshal([]byte(refsRaw), &refs); err != nil {
			return ProvenanceRecord{}, fmt.Errorf("imagegen: decode reference_artifact_ids: %w", err)
		}
		rec.ReferenceArtifactIDs = refs
	}
	parsedTime, err := time.Parse(time.RFC3339Nano, createdRaw)
	if err != nil {
		return ProvenanceRecord{}, fmt.Errorf("imagegen: parse created_at: %w", err)
	}
	rec.CreatedAt = parsedTime.UTC()
	return rec, nil
}

func encodeListCursor(createdAt, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(createdAt + "\x00" + id))
}

func decodeListCursor(cursor string) (createdAt, id string, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", "", err
	}
	parts := strings.Split(string(raw), "\x00")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", errors.New("malformed cursor")
	}
	if _, err := time.Parse(time.RFC3339Nano, parts[0]); err != nil {
		return "", "", err
	}
	return parts[0], parts[1], nil
}
