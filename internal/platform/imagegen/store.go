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

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, errNilArgument("database")
	}
	return &SQLiteStore{db: db}, nil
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
			id, artifact_id, owner_id, session_id, turn_id, operation,
			provider, protocol, model_definition_id, output_sha256, prompt_sha256, prompt_text,
			mime, width, height, encoded_bytes, params_json,
			parent_artifact_id, mask_artifact_id, reference_artifact_ids_json,
			c2pa_status, provenance_sig_ed25519, cost_micros, reservation_id, created_at, deleted_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '')`,
		rec.ID, rec.ArtifactID, rec.OwnerID, rec.SessionID, rec.TurnID, string(rec.Operation),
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
		SELECT
			id, artifact_id, owner_id, session_id, turn_id, operation,
			provider, protocol, model_definition_id, output_sha256, prompt_sha256, prompt_text,
			mime, width, height, encoded_bytes, params_json,
			parent_artifact_id, mask_artifact_id, reference_artifact_ids_json,
			c2pa_status, provenance_sig_ed25519, cost_micros, reservation_id, created_at
		FROM generated_image
		WHERE owner_id = ? AND deleted_at = '' AND (id = ? OR artifact_id = ?)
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

func (s *SQLiteStore) List(ctx context.Context, filter ListFilter) ([]ProvenanceRecord, string, error) {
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
		where []string
		args  []any
	)
	where = append(where, "owner_id = ?", "deleted_at = ''")
	args = append(args, filter.OwnerID)
	if sid := strings.TrimSpace(filter.SessionID); sid != "" {
		where = append(where, "session_id = ?")
		args = append(args, sid)
	}
	if parent := strings.TrimSpace(filter.ParentArtifactID); parent != "" {
		where = append(where, "parent_artifact_id = ?")
		args = append(args, parent)
	}
	if cursor := strings.TrimSpace(filter.Cursor); cursor != "" {
		curTime, curID, err := decodeListCursor(cursor)
		if err != nil {
			return nil, "", errorf(ErrorCodeInvalidArgument, "invalid list cursor")
		}
		where = append(where, "(created_at < ? OR (created_at = ? AND id < ?))")
		args = append(args, curTime, curTime, curID)
	}
	args = append(args, limit+1)

	query := `
		SELECT
			id, artifact_id, owner_id, session_id, turn_id, operation,
			provider, protocol, model_definition_id, output_sha256, prompt_sha256, prompt_text,
			mime, width, height, encoded_bytes, params_json,
			parent_artifact_id, mask_artifact_id, reference_artifact_ids_json,
			c2pa_status, provenance_sig_ed25519, cost_micros, reservation_id, created_at
		FROM generated_image
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY created_at DESC, id DESC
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
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT
			id, artifact_id, owner_id, session_id, turn_id, operation,
			provider, protocol, model_definition_id, output_sha256, prompt_sha256, prompt_text,
			mime, width, height, encoded_bytes, params_json,
			parent_artifact_id, mask_artifact_id, reference_artifact_ids_json,
			c2pa_status, provenance_sig_ed25519, cost_micros, reservation_id, created_at
		FROM generated_image
		WHERE owner_id = ? AND deleted_at = '' AND parent_artifact_id = ?
		ORDER BY created_at DESC, id DESC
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
		SET deleted_at = ?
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
		op         string
		proto      string
		paramsRaw  string
		refsRaw    string
		createdRaw string
	)
	if err := row.Scan(
		&rec.ID, &rec.ArtifactID, &rec.OwnerID, &rec.SessionID, &rec.TurnID, &op,
		&rec.Provider, &proto, &rec.ModelDefinitionID, &rec.OutputSHA256, &rec.PromptSHA256, &rec.PromptText,
		&rec.MIME, &rec.Width, &rec.Height, &rec.EncodedBytes, &paramsRaw,
		&rec.ParentArtifactID, &rec.MaskArtifactID, &refsRaw,
		&rec.C2PAStatus, &rec.ProvenanceSigEd25519, &rec.CostMicros, &rec.ReservationID, &createdRaw,
	); err != nil {
		return ProvenanceRecord{}, err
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
