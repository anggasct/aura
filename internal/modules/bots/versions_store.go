package bots

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

type VersionStore struct {
	db  *sql.DB
	now func() time.Time
}

func NewVersionStore(db *sql.DB, now func() time.Time) (*VersionStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "bots database must not be nil")
	}
	if now == nil {
		now = time.Now
	}
	return &VersionStore{db: db, now: now}, nil
}

func newBotRecordID(prefix string) string {
	var raw [12]byte
	_, _ = rand.Read(raw[:])
	return prefix + hex.EncodeToString(raw[:])
}

type VersionSnapshotUpdate struct {
	Source             VersionSource
	ConfigOnlyDoc      bool
	SecretOrPIIBlocked bool
	Definition         FrozenDefinition
	DefinitionDigest   string
}

type VersionTestOutcome struct {
	ExpectedDigest  string
	State           VersionState
	SafetyPassed    bool
	DocsPassed      bool
	OwnerPassed     bool
	FailedNonSafety int
}

const versionSelectColumns = `
	id, bot_id, version, state, source, config_only_doc,
	safety_passed, docs_passed, owner_passed, failed_non_safety,
	secret_or_pii_blocked, definition_json, definition_digest, collection_id,
	created_at, updated_at, activated_at, retired_at`

func (s *VersionStore) ReserveOrCoalesceVersion(
	ctx context.Context,
	botID string,
	source VersionSource,
	coalesceWindow time.Duration,
	allowCoalesce bool,
	initialDef *FrozenDefinition,
	collectionFn func(botID string, version int) string,
) (Version, bool, error) {
	if s == nil || s.db == nil {
		return Version{}, false, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return Version{}, false, errorf(ErrorCodeInvalidArgument, "bot id is required")
	}
	if source == "" {
		source = VersionSourceOwner
	}
	if initialDef == nil {
		return Version{}, false, errorf(ErrorCodeInvalidArgument, "frozen definition is required")
	}
	now := s.now().UTC()
	nowText := sqlite.FormatTime(now)

	var out Version
	var coalesced bool
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		if allowCoalesce && coalesceWindow > 0 {
			latest, found, lErr := queryLatestVersionTx(txCtx, conn, botID)
			if lErr != nil {
				return lErr
			}
			if found &&
				latest.Source == source &&
				(latest.State == VersionStateTesting || latest.State == VersionStateReady || latest.State == VersionStateRefused) &&
				now.Sub(latest.UpdatedAt) >= 0 &&
				now.Sub(latest.UpdatedAt) <= coalesceWindow {
				defCopy := *initialDef
				defCopy.VersionCollection = latest.CollectionID
				rawDef, mErr := json.Marshal(defCopy)
				if mErr != nil {
					return fmt.Errorf("marshal coalesced bot definition: %w", mErr)
				}
				digest := ComputeVersionDigest(&defCopy, nil)
				if _, uErr := conn.ExecContext(txCtx, `
					UPDATE bot_version
					SET state = 'testing',
						safety_passed = 0,
						docs_passed = 0,
						owner_passed = 0,
						failed_non_safety = 0,
						definition_json = ?,
						definition_digest = ?,
						updated_at = ?
					WHERE id = ?`,
					string(rawDef), digest, nowText, latest.ID,
				); uErr != nil {
					return fmt.Errorf("coalesce bot version: %w", sqlite.Classify(uErr))
				}
				updated, ok, gErr := queryVersionByIDTx(txCtx, conn, latest.ID)
				if gErr != nil {
					return gErr
				}
				if !ok {
					return errorf(ErrorCodeVersionNotFound, "coalesced bot version %q disappeared", latest.ID)
				}
				out = updated
				coalesced = true
				return nil
			}
		}

		var maxVersion int
		if qErr := conn.QueryRowContext(txCtx, `SELECT COALESCE(MAX(version), 0) FROM bot_version WHERE bot_id = ?`, botID).Scan(&maxVersion); qErr != nil {
			return fmt.Errorf("read next bot version number: %w", sqlite.Classify(qErr))
		}
		nextVersion := maxVersion + 1
		collectionID := VersionCollectionID(botID, nextVersion)
		if collectionFn != nil {
			collectionID = collectionFn(botID, nextVersion)
		}
		defCopy := *initialDef
		defCopy.VersionCollection = collectionID
		rawDef, mErr := json.Marshal(defCopy)
		if mErr != nil {
			return fmt.Errorf("marshal bot definition: %w", mErr)
		}
		digest := ComputeVersionDigest(&defCopy, nil)
		id := newBotRecordID("bv_")
		if _, iErr := conn.ExecContext(txCtx, `
			INSERT INTO bot_version (
				id, bot_id, version, state, source, config_only_doc,
				safety_passed, docs_passed, owner_passed, failed_non_safety,
				secret_or_pii_blocked, definition_json, definition_digest, collection_id,
				created_at, updated_at
			) VALUES (?, ?, ?, 'testing', ?, 0, 0, 0, 0, 0, 0, ?, ?, ?, ?, ?)`,
			id, botID, nextVersion, string(source), string(rawDef), digest, collectionID, nowText, nowText,
		); iErr != nil {
			return fmt.Errorf("insert bot version: %w", sqlite.Classify(iErr))
		}
		created, ok, gErr := queryVersionByIDTx(txCtx, conn, id)
		if gErr != nil {
			return gErr
		}
		if !ok {
			return errorf(ErrorCodeVersionNotFound, "created bot version %q not found", id)
		}
		out = created
		coalesced = false
		return nil
	})
	return out, coalesced, err
}

func (s *VersionStore) FinalizeVersionSnapshot(ctx context.Context, versionID string, snap *VersionSnapshotUpdate, docs []VersionDocument) (Version, error) {
	if s == nil || s.db == nil {
		return Version{}, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	if strings.TrimSpace(versionID) == "" || snap == nil {
		return Version{}, errorf(ErrorCodeInvalidArgument, "version id and snapshot are required")
	}
	rawDef, err := json.Marshal(snap.Definition)
	if err != nil {
		return Version{}, fmt.Errorf("marshal finalized bot definition: %w", err)
	}
	nowText := sqlite.FormatTime(s.now().UTC())
	var out Version
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		existing, found, gErr := queryVersionByIDTx(txCtx, conn, versionID)
		if gErr != nil {
			return gErr
		}
		if !found {
			return errorf(ErrorCodeVersionNotFound, "bot version %q not found", versionID)
		}
		source := snap.Source
		if source == "" {
			source = existing.Source
		}
		if _, uErr := conn.ExecContext(txCtx, `
			UPDATE bot_version
			SET source = ?,
				config_only_doc = ?,
				secret_or_pii_blocked = ?,
				definition_json = ?,
				definition_digest = ?,
				updated_at = ?
			WHERE id = ?`,
			string(source), boolToInt(snap.ConfigOnlyDoc), boolToInt(snap.SecretOrPIIBlocked),
			string(rawDef), snap.DefinitionDigest, nowText, versionID,
		); uErr != nil {
			return fmt.Errorf("update bot version snapshot: %w", sqlite.Classify(uErr))
		}
		if _, dErr := conn.ExecContext(txCtx, `DELETE FROM bot_version_document WHERE version_id = ?`, versionID); dErr != nil {
			return fmt.Errorf("clear bot version documents: %w", sqlite.Classify(dErr))
		}
		for i := range docs {
			doc := &docs[i]
			kind := doc.Kind
			if kind != "url" {
				kind = "file"
			}
			addedAt := doc.AddedAt.UTC()
			if addedAt.IsZero() {
				addedAt = s.now().UTC()
			}
			if _, iErr := conn.ExecContext(txCtx, `
				INSERT INTO bot_version_document (
					version_id, bot_id, doc_key, source_collection, uri, label, content_sha256, kind, added_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				versionID, existing.BotID, doc.DocKey, doc.SourceCollection, doc.URI, doc.Label, doc.ContentSHA256, kind, sqlite.FormatTime(addedAt),
			); iErr != nil {
				return fmt.Errorf("insert bot version document: %w", sqlite.Classify(iErr))
			}
		}
		updated, ok, rErr := queryVersionByIDTx(txCtx, conn, versionID)
		if rErr != nil {
			return rErr
		}
		if !ok {
			return errorf(ErrorCodeVersionNotFound, "bot version %q not found after update", versionID)
		}
		out = updated
		return nil
	})
	return out, err
}

func (s *VersionStore) GetVersion(ctx context.Context, botID string, version int) (Version, bool, error) {
	if s == nil || s.db == nil {
		return Version{}, false, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+versionSelectColumns+` FROM bot_version WHERE bot_id = ? AND version = ?`,
		strings.TrimSpace(botID), version,
	)
	v, err := scanVersion(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Version{}, false, nil
	}
	if err != nil {
		return Version{}, false, fmt.Errorf("get bot version: %w", sqlite.Classify(err))
	}
	return v, true, nil
}

func (s *VersionStore) GetVersionByID(ctx context.Context, versionID string) (Version, bool, error) {
	if s == nil || s.db == nil {
		return Version{}, false, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	return queryVersionByIDTx(ctx, sqlite.Conn(ctx, s.db), strings.TrimSpace(versionID))
}

func (s *VersionStore) LiveVersion(ctx context.Context, botID string) (Version, bool, error) {
	if s == nil || s.db == nil {
		return Version{}, false, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+versionSelectColumns+` FROM bot_version WHERE bot_id = ? AND state = 'live' LIMIT 1`,
		strings.TrimSpace(botID),
	)
	v, err := scanVersion(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Version{}, false, nil
	}
	if err != nil {
		return Version{}, false, fmt.Errorf("get live bot version: %w", sqlite.Classify(err))
	}
	return v, true, nil
}

func (s *VersionStore) LatestVersion(ctx context.Context, botID string) (Version, bool, error) {
	if s == nil || s.db == nil {
		return Version{}, false, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	return queryLatestVersionTx(ctx, sqlite.Conn(ctx, s.db), strings.TrimSpace(botID))
}

func (s *VersionStore) LatestVersionBySource(ctx context.Context, botID string, source VersionSource) (Version, bool, error) {
	if s == nil || s.db == nil {
		return Version{}, false, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+versionSelectColumns+` FROM bot_version WHERE bot_id = ? AND source = ? ORDER BY version DESC LIMIT 1`,
		strings.TrimSpace(botID), string(source),
	)
	v, err := scanVersion(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Version{}, false, nil
	}
	if err != nil {
		return Version{}, false, fmt.Errorf("get latest bot version by source: %w", sqlite.Classify(err))
	}
	return v, true, nil
}

func (s *VersionStore) ListVersions(ctx context.Context, botID string, limit int) ([]Version, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+versionSelectColumns+` FROM bot_version WHERE bot_id = ? ORDER BY version DESC LIMIT ?`,
		strings.TrimSpace(botID), limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list bot versions: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var out []Version
	for rows.Next() {
		v, scanErr := scanVersion(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan bot version: %w", scanErr)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate bot versions: %w", sqlite.Classify(err))
	}
	return out, nil
}

func (s *VersionStore) ListVersionDocuments(ctx context.Context, versionID string) ([]VersionDocument, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT version_id, bot_id, doc_key, source_collection, uri, label, content_sha256, kind, added_at
		FROM bot_version_document
		WHERE version_id = ?
		ORDER BY doc_key ASC`, strings.TrimSpace(versionID))
	if err != nil {
		return nil, fmt.Errorf("list bot version documents: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var out []VersionDocument
	for rows.Next() {
		var d VersionDocument
		var addedRaw string
		if scanErr := rows.Scan(&d.VersionID, &d.BotID, &d.DocKey, &d.SourceCollection, &d.URI, &d.Label, &d.ContentSHA256, &d.Kind, &addedRaw); scanErr != nil {
			return nil, fmt.Errorf("scan bot version document: %w", scanErr)
		}
		added, pErr := sqlite.ParseTime(addedRaw)
		if pErr != nil {
			return nil, fmt.Errorf("parse bot version document added_at: %w", pErr)
		}
		d.AddedAt = added
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate bot version documents: %w", sqlite.Classify(err))
	}
	return out, nil
}

func (s *VersionStore) ListAllVersionCollections(ctx context.Context, botID string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT DISTINCT collection_id FROM bot_version WHERE bot_id = ? AND collection_id <> '' ORDER BY collection_id ASC`,
		strings.TrimSpace(botID),
	)
	if err != nil {
		return nil, fmt.Errorf("list bot version collections: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var col string
		if scanErr := rows.Scan(&col); scanErr != nil {
			return nil, fmt.Errorf("scan bot version collection: %w", scanErr)
		}
		out = append(out, col)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate bot version collections: %w", sqlite.Classify(err))
	}
	return out, nil
}

func (s *VersionStore) BotIDForCollection(ctx context.Context, collectionID string) (botID string, found bool, err error) {
	if s == nil || s.db == nil {
		return "", false, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	err = sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT bot_id FROM bot_version WHERE collection_id = ? LIMIT 1`,
		strings.TrimSpace(collectionID),
	).Scan(&botID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("lookup bot id for collection: %w", sqlite.Classify(err))
	}
	return botID, true, nil
}

func (s *VersionStore) HasAnyVersion(ctx context.Context, botID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	var marker int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT 1 FROM bot_version WHERE bot_id = ? LIMIT 1`,
		strings.TrimSpace(botID),
	).Scan(&marker)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check bot version existence: %w", sqlite.Classify(err))
	}
	return true, nil
}

func (s *VersionStore) SetVersionTestOutcome(ctx context.Context, versionID string, outcome *VersionTestOutcome) (Version, error) {
	if s == nil || s.db == nil {
		return Version{}, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	if strings.TrimSpace(versionID) == "" || outcome == nil {
		return Version{}, errorf(ErrorCodeInvalidArgument, "version id and outcome are required")
	}
	state := outcome.State
	if !outcome.SafetyPassed {
		state = VersionStateRefused
	}
	nowText := sqlite.FormatTime(s.now().UTC())
	expectedDigest := strings.TrimSpace(outcome.ExpectedDigest)
	var out Version
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var retiredArg any
		if state == VersionStateRefused {
			retiredArg = nowText
		}
		var (
			res  sql.Result
			uErr error
		)
		if expectedDigest != "" {
			res, uErr = conn.ExecContext(txCtx, `
				UPDATE bot_version
				SET state = ?,
					safety_passed = ?,
					docs_passed = ?,
					owner_passed = ?,
					failed_non_safety = ?,
					retired_at = COALESCE(?, retired_at),
					updated_at = ?
				WHERE id = ? AND definition_digest = ?`,
				string(state),
				boolToInt(outcome.SafetyPassed),
				boolToInt(outcome.DocsPassed),
				boolToInt(outcome.OwnerPassed),
				max(0, outcome.FailedNonSafety),
				retiredArg,
				nowText,
				versionID,
				expectedDigest,
			)
		} else {
			res, uErr = conn.ExecContext(txCtx, `
				UPDATE bot_version
				SET state = ?,
					safety_passed = ?,
					docs_passed = ?,
					owner_passed = ?,
					failed_non_safety = ?,
					retired_at = COALESCE(?, retired_at),
					updated_at = ?
				WHERE id = ?`,
				string(state),
				boolToInt(outcome.SafetyPassed),
				boolToInt(outcome.DocsPassed),
				boolToInt(outcome.OwnerPassed),
				max(0, outcome.FailedNonSafety),
				retiredArg,
				nowText,
				versionID,
			)
		}
		if uErr != nil {
			return fmt.Errorf("update bot version test outcome: %w", sqlite.Classify(uErr))
		}
		n, rErr := res.RowsAffected()
		if rErr != nil {
			return fmt.Errorf("read updated version rows: %w", rErr)
		}
		if n == 0 {
			if expectedDigest != "" {
				if _, exists, eErr := queryVersionByIDTx(txCtx, conn, versionID); eErr == nil && exists {
					return errorf(ErrorCodeVersionConflict, "bot version %q changed while tests were running", versionID)
				}
			}
			return errorf(ErrorCodeVersionNotFound, "bot version %q not found", versionID)
		}
		updated, ok, gErr := queryVersionByIDTx(txCtx, conn, versionID)
		if gErr != nil {
			return gErr
		}
		if !ok {
			return errorf(ErrorCodeVersionNotFound, "bot version %q not found", versionID)
		}
		out = updated
		return nil
	})
	return out, err
}

func (s *VersionStore) PromoteVersion(ctx context.Context, botID string, version int) (Version, int, error) {
	return s.PromoteVersionExpected(ctx, botID, version, "")
}

func (s *VersionStore) PromoteVersionExpected(ctx context.Context, botID string, version int, expectedDigest string) (Version, int, error) {
	if s == nil || s.db == nil {
		return Version{}, 0, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	botID = strings.TrimSpace(botID)
	if botID == "" || version <= 0 {
		return Version{}, 0, errorf(ErrorCodeInvalidArgument, "bot id and positive version are required")
	}
	expectedDigest = strings.TrimSpace(expectedDigest)
	nowText := sqlite.FormatTime(s.now().UTC())
	var promoted Version
	var prevLiveVersion int
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		target, found, gErr := queryVersionByNumberTx(txCtx, conn, botID, version)
		if gErr != nil {
			return gErr
		}
		if !found {
			return errorf(ErrorCodeVersionNotFound, "bot %q version %d not found", botID, version)
		}
		if expectedDigest != "" && target.DefinitionDigest != expectedDigest {
			return errorf(ErrorCodeVersionConflict, "bot %q version %d changed before activation", botID, version)
		}
		if !target.SafetyPassed || target.State == VersionStateRefused || target.State == VersionStateTesting {
			return errorf(ErrorCodeSafetyFailed, "bot %q version %d cannot go live because safety tests have not passed", botID, version)
		}
		var liveID string
		var liveNum int
		lErr := conn.QueryRowContext(txCtx, `SELECT id, version FROM bot_version WHERE bot_id = ? AND state = 'live' LIMIT 1`, botID).Scan(&liveID, &liveNum)
		if lErr != nil && !errors.Is(lErr, sql.ErrNoRows) {
			return fmt.Errorf("read current live bot version: %w", sqlite.Classify(lErr))
		}
		if lErr == nil {
			prevLiveVersion = liveNum
			if liveID == target.ID {
				promoted = target
				return nil
			}
			if _, rErr := conn.ExecContext(txCtx, `
				UPDATE bot_version SET state = 'old', retired_at = ?, updated_at = ? WHERE id = ?`,
				nowText, nowText, liveID,
			); rErr != nil {
				return fmt.Errorf("retire previous live bot version: %w", sqlite.Classify(rErr))
			}
		}
		if _, pErr := conn.ExecContext(txCtx, `
			UPDATE bot_version SET state = 'live', activated_at = ?, retired_at = NULL, updated_at = ? WHERE id = ?`,
			nowText, nowText, target.ID,
		); pErr != nil {
			return fmt.Errorf("activate bot version: %w", sqlite.Classify(pErr))
		}
		updated, ok, fErr := queryVersionByIDTx(txCtx, conn, target.ID)
		if fErr != nil {
			return fErr
		}
		if !ok {
			return errorf(ErrorCodeVersionNotFound, "activated bot version %q disappeared", target.ID)
		}
		promoted = updated
		return nil
	})
	return promoted, prevLiveVersion, err
}

func (s *VersionStore) DeleteVersion(ctx context.Context, versionID string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `DELETE FROM bot_version WHERE id = ?`, strings.TrimSpace(versionID))
	if err != nil {
		return fmt.Errorf("delete bot version: %w", sqlite.Classify(err))
	}
	return nil
}

func (s *VersionStore) ListExpiredOldVersions(ctx context.Context, cutoff time.Time, limit int) ([]Version, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	if limit <= 0 {
		limit = 100
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT `+versionSelectColumns+`
		FROM bot_version
		WHERE state IN ('old', 'refused') AND COALESCE(retired_at, updated_at) < ?
		ORDER BY COALESCE(retired_at, updated_at) ASC
		LIMIT ?`,
		sqlite.FormatTime(cutoff.UTC()), limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list expired bot versions: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var out []Version
	for rows.Next() {
		v, scanErr := scanVersion(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan expired bot version: %w", scanErr)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate expired bot versions: %w", sqlite.Classify(err))
	}
	return out, nil
}

func (s *VersionStore) RecordRemovedDocument(ctx context.Context, doc *RemovedDocument) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	if doc == nil {
		return errorf(ErrorCodeInvalidArgument, "removed document must not be nil")
	}
	botID := strings.TrimSpace(doc.BotID)
	docKey := strings.TrimSpace(doc.DocKey)
	uri := strings.TrimSpace(doc.URI)
	label := strings.TrimSpace(doc.Label)
	if docKey == "" {
		docKey = CanonicalDocKey(uri, label)
	}
	if botID == "" || docKey == "" {
		return errorf(ErrorCodeInvalidArgument, "bot id and document key, uri, or label are required")
	}
	removedBy := strings.TrimSpace(doc.RemovedBy)
	if removedBy == "" {
		removedBy = "owner"
	}
	removedAt := doc.RemovedAt.UTC()
	if removedAt.IsZero() {
		removedAt = s.now().UTC()
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO bot_removed_document (bot_id, doc_key, uri, label, content_sha256, removed_at, removed_by)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(bot_id, doc_key) DO UPDATE SET
			uri = CASE WHEN excluded.uri <> '' THEN excluded.uri ELSE bot_removed_document.uri END,
			label = CASE WHEN excluded.label <> '' THEN excluded.label ELSE bot_removed_document.label END,
			content_sha256 = CASE WHEN excluded.content_sha256 <> '' THEN excluded.content_sha256 ELSE bot_removed_document.content_sha256 END,
			removed_at = excluded.removed_at,
			removed_by = excluded.removed_by`,
		botID, docKey, uri, label, strings.TrimSpace(doc.ContentSHA256), sqlite.FormatTime(removedAt), removedBy,
	)
	if err != nil {
		return fmt.Errorf("record removed bot document: %w", sqlite.Classify(err))
	}
	return nil
}

func (s *VersionStore) ListRemovedDocuments(ctx context.Context, botID string) ([]RemovedDocument, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT bot_id, doc_key, uri, label, content_sha256, removed_at, removed_by
		FROM bot_removed_document
		WHERE bot_id = ?
		ORDER BY removed_at DESC, doc_key ASC`, strings.TrimSpace(botID))
	if err != nil {
		return nil, fmt.Errorf("list removed bot documents: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var out []RemovedDocument
	for rows.Next() {
		var r RemovedDocument
		var rawTime string
		if scanErr := rows.Scan(&r.BotID, &r.DocKey, &r.URI, &r.Label, &r.ContentSHA256, &rawTime, &r.RemovedBy); scanErr != nil {
			return nil, fmt.Errorf("scan removed bot document: %w", scanErr)
		}
		t, pErr := sqlite.ParseTime(rawTime)
		if pErr != nil {
			return nil, fmt.Errorf("parse removed_at: %w", pErr)
		}
		r.RemovedAt = t
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate removed bot documents: %w", sqlite.Classify(err))
	}
	return out, nil
}

func (s *VersionStore) IsDocumentRemoved(ctx context.Context, botID, uri, label string) (bool, error) {
	if s == nil || s.db == nil {
		return false, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	botID = strings.TrimSpace(botID)
	uri = strings.TrimSpace(uri)
	label = strings.TrimSpace(label)
	if botID == "" || (uri == "" && label == "") {
		return false, nil
	}
	var found int
	var err error
	switch {
	case uri != "" && label != "":
		err = sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
			SELECT 1 FROM bot_removed_document
			WHERE bot_id = ? AND (doc_key = ? OR doc_key = ? OR (uri <> '' AND uri = ?) OR (label <> '' AND label = ?))
			LIMIT 1`,
			botID, uri, label, uri, label,
		).Scan(&found)
	case uri != "":
		err = sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
			SELECT 1 FROM bot_removed_document
			WHERE bot_id = ? AND (doc_key = ? OR (uri <> '' AND uri = ?))
			LIMIT 1`,
			botID, uri, uri,
		).Scan(&found)
	default:
		err = sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
			SELECT 1 FROM bot_removed_document
			WHERE bot_id = ? AND (doc_key = ? OR (label <> '' AND label = ?))
			LIMIT 1`,
			botID, label, label,
		).Scan(&found)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check removed bot document: %w", sqlite.Classify(err))
	}
	return true, nil
}

func (s *VersionStore) UpsertTest(ctx context.Context, tc *BotTestCase) (BotTestCase, error) {
	if s == nil || s.db == nil {
		return BotTestCase{}, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	if tc == nil {
		return BotTestCase{}, errorf(ErrorCodeInvalidArgument, "test case must not be nil")
	}
	cp := *tc
	cp.BotID = strings.TrimSpace(cp.BotID)
	cp.Name = strings.TrimSpace(cp.Name)
	cp.Question = strings.TrimSpace(cp.Question)
	if cp.BotID == "" || cp.Name == "" || cp.Question == "" {
		return BotTestCase{}, errorf(ErrorCodeInvalidArgument, "bot id, name, and question are required")
	}
	if cp.ID == "" {
		cp.ID = newBotRecordID("bt_")
	}
	now := s.now().UTC()
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	cp.UpdatedAt = now
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO bot_test (
			id, bot_id, version_id, group_name, kind, name, question,
			expected_answer, should_ask, source_label, source_excerpt, enabled,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			version_id = excluded.version_id,
			group_name = excluded.group_name,
			kind = excluded.kind,
			name = excluded.name,
			question = excluded.question,
			expected_answer = excluded.expected_answer,
			should_ask = excluded.should_ask,
			source_label = excluded.source_label,
			source_excerpt = excluded.source_excerpt,
			enabled = excluded.enabled,
			updated_at = excluded.updated_at`,
		cp.ID, cp.BotID, cp.VersionID, string(cp.Group), string(cp.Kind), cp.Name, cp.Question,
		cp.ExpectedAnswer, boolToInt(cp.ShouldAsk), cp.SourceLabel, cp.SourceExcerpt, boolToInt(cp.Enabled),
		sqlite.FormatTime(cp.CreatedAt.UTC()), sqlite.FormatTime(cp.UpdatedAt.UTC()),
	)
	if err != nil {
		return BotTestCase{}, fmt.Errorf("upsert bot test: %w", sqlite.Classify(err))
	}
	return cp, nil
}

func (s *VersionStore) ReplaceVersionDocTests(ctx context.Context, botID, versionID string, cases []BotTestCase) ([]BotTestCase, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	botID = strings.TrimSpace(botID)
	versionID = strings.TrimSpace(versionID)
	if botID == "" || versionID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "bot id and version id are required")
	}
	now := s.now().UTC()
	nowText := sqlite.FormatTime(now)
	out := make([]BotTestCase, 0, len(cases))
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		if _, dErr := conn.ExecContext(txCtx,
			`DELETE FROM bot_test WHERE bot_id = ? AND version_id = ? AND group_name = 'documents'`,
			botID, versionID,
		); dErr != nil {
			return fmt.Errorf("clear bot doc tests: %w", sqlite.Classify(dErr))
		}
		for i := range cases {
			tc := cases[i]
			tc.BotID = botID
			tc.VersionID = versionID
			tc.Group = TestGroupDocuments
			if tc.ID == "" {
				tc.ID = newBotRecordID("bt_")
			}
			tc.Enabled = true
			tc.CreatedAt = now
			tc.UpdatedAt = now
			if _, iErr := conn.ExecContext(txCtx, `
				INSERT INTO bot_test (
					id, bot_id, version_id, group_name, kind, name, question,
					expected_answer, should_ask, source_label, source_excerpt, enabled,
					created_at, updated_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`,
				tc.ID, tc.BotID, tc.VersionID, string(tc.Group), string(tc.Kind), tc.Name, tc.Question,
				tc.ExpectedAnswer, boolToInt(tc.ShouldAsk), tc.SourceLabel, tc.SourceExcerpt, nowText, nowText,
			); iErr != nil {
				return fmt.Errorf("insert bot doc test: %w", sqlite.Classify(iErr))
			}
			out = append(out, tc)
		}
		return nil
	})
	return out, err
}

func (s *VersionStore) GetTest(ctx context.Context, testID string) (BotTestCase, bool, error) {
	if s == nil || s.db == nil {
		return BotTestCase{}, false, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, bot_id, version_id, group_name, kind, name, question,
			expected_answer, should_ask, source_label, source_excerpt, enabled,
			created_at, updated_at
		FROM bot_test WHERE id = ?`, strings.TrimSpace(testID))
	tc, err := scanTestCase(row)
	if errors.Is(err, sql.ErrNoRows) {
		return BotTestCase{}, false, nil
	}
	if err != nil {
		return BotTestCase{}, false, fmt.Errorf("get bot test: %w", sqlite.Classify(err))
	}
	return tc, true, nil
}

func (s *VersionStore) ListTests(ctx context.Context, botID, versionID string, group TestGroup, enabledOnly bool) ([]BotTestCase, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	var conds []string
	var args []any
	conds = append(conds, "bot_id = ?")
	args = append(args, strings.TrimSpace(botID))
	if strings.TrimSpace(versionID) != "" {
		conds = append(conds, "version_id = ?")
		args = append(args, strings.TrimSpace(versionID))
	}
	if group != "" {
		conds = append(conds, "group_name = ?")
		args = append(args, string(group))
	}
	if enabledOnly {
		conds = append(conds, "enabled = 1")
	}
	query := `
		SELECT id, bot_id, version_id, group_name, kind, name, question,
			expected_answer, should_ask, source_label, source_excerpt, enabled,
			created_at, updated_at
		FROM bot_test WHERE ` + strings.Join(conds, " AND ") + ` ORDER BY created_at ASC, id ASC`
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list bot tests: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var out []BotTestCase
	for rows.Next() {
		tc, scanErr := scanTestCase(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan bot test: %w", scanErr)
		}
		out = append(out, tc)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate bot tests: %w", sqlite.Classify(err))
	}
	return out, nil
}

func (s *VersionStore) RecordTestResult(ctx context.Context, res *TestResult) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	if res == nil {
		return errorf(ErrorCodeInvalidArgument, "test result must not be nil")
	}
	cp := *res
	if cp.ID == "" {
		cp.ID = newBotRecordID("btr_")
	}
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = s.now().UTC()
	}
	passages := cp.Passages
	if passages == nil {
		passages = []string{}
	}
	passagesRaw, err := json.Marshal(passages)
	if err != nil {
		return fmt.Errorf("marshal test passages: %w", err)
	}
	_, err = sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO bot_test_result (
			id, run_id, bot_id, version_id, test_id, group_name, kind, name,
			question, expected_answer, actual_answer, passages_json,
			verdict, passed, reason, judge_model, cost_micros, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		cp.ID, cp.RunID, cp.BotID, cp.VersionID, cp.TestID, string(cp.Group), string(cp.Kind), cp.Name,
		cp.Question, cp.ExpectedAnswer, cp.ActualAnswer, string(passagesRaw),
		string(cp.Verdict), boolToInt(cp.Passed), cp.Reason, cp.JudgeModel, max(int64(0), cp.CostMicros),
		sqlite.FormatTime(cp.CreatedAt.UTC()),
	)
	if err != nil {
		return fmt.Errorf("record bot test result: %w", sqlite.Classify(err))
	}
	return nil
}

func (s *VersionStore) LatestTestRunID(ctx context.Context, versionID string) (runID string, found bool, err error) {
	if s == nil || s.db == nil {
		return "", false, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	err = sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT run_id FROM bot_test_result WHERE version_id = ? ORDER BY created_at DESC LIMIT 1`,
		strings.TrimSpace(versionID),
	).Scan(&runID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("lookup latest test run: %w", sqlite.Classify(err))
	}
	return runID, true, nil
}

func (s *VersionStore) ListTestResults(ctx context.Context, versionID, runID string, limit int) ([]TestResult, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots version store is unavailable")
	}
	if limit <= 0 {
		limit = 200
	}
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(runID) != "" {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx, `
			SELECT id, run_id, bot_id, version_id, test_id, group_name, kind, name,
				question, expected_answer, actual_answer, passages_json,
				verdict, passed, reason, judge_model, cost_micros, created_at
			FROM bot_test_result
			WHERE version_id = ? AND run_id = ?
			ORDER BY created_at ASC, id ASC
			LIMIT ?`, strings.TrimSpace(versionID), strings.TrimSpace(runID), limit)
	} else {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx, `
			SELECT id, run_id, bot_id, version_id, test_id, group_name, kind, name,
				question, expected_answer, actual_answer, passages_json,
				verdict, passed, reason, judge_model, cost_micros, created_at
			FROM bot_test_result
			WHERE version_id = ?
			ORDER BY created_at DESC, id ASC
			LIMIT ?`, strings.TrimSpace(versionID), limit)
	}
	if err != nil {
		return nil, fmt.Errorf("list bot test results: %w", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var out []TestResult
	for rows.Next() {
		r, scanErr := scanTestResult(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan bot test result: %w", scanErr)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate bot test results: %w", sqlite.Classify(err))
	}
	return out, nil
}

func queryVersionByIDTx(ctx context.Context, conn sqlite.Querier, id string) (Version, bool, error) {
	row := conn.QueryRowContext(ctx,
		`SELECT `+versionSelectColumns+` FROM bot_version WHERE id = ?`, id)
	v, err := scanVersion(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Version{}, false, nil
	}
	if err != nil {
		return Version{}, false, fmt.Errorf("get bot version by id: %w", sqlite.Classify(err))
	}
	return v, true, nil
}

func queryVersionByNumberTx(ctx context.Context, conn sqlite.Querier, botID string, version int) (Version, bool, error) {
	row := conn.QueryRowContext(ctx,
		`SELECT `+versionSelectColumns+` FROM bot_version WHERE bot_id = ? AND version = ?`, botID, version)
	v, err := scanVersion(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Version{}, false, nil
	}
	if err != nil {
		return Version{}, false, fmt.Errorf("get bot version by number: %w", sqlite.Classify(err))
	}
	return v, true, nil
}

func queryLatestVersionTx(ctx context.Context, conn sqlite.Querier, botID string) (Version, bool, error) {
	row := conn.QueryRowContext(ctx,
		`SELECT `+versionSelectColumns+` FROM bot_version WHERE bot_id = ? ORDER BY version DESC LIMIT 1`, botID)
	v, err := scanVersion(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Version{}, false, nil
	}
	if err != nil {
		return Version{}, false, fmt.Errorf("get latest bot version: %w", sqlite.Classify(err))
	}
	return v, true, nil
}

func scanVersion(row rowScanner) (Version, error) {
	var v Version
	var state, source string
	var configOnlyDoc, safetyPassed, docsPassed, ownerPassed, secretBlocked int
	var createdRaw, updatedRaw string
	var activatedRaw, retiredRaw sql.NullString
	if err := row.Scan(
		&v.ID, &v.BotID, &v.Version, &state, &source, &configOnlyDoc,
		&safetyPassed, &docsPassed, &ownerPassed, &v.FailedNonSafety,
		&secretBlocked, &v.DefinitionJSON, &v.DefinitionDigest, &v.CollectionID,
		&createdRaw, &updatedRaw, &activatedRaw, &retiredRaw,
	); err != nil {
		return Version{}, err
	}
	v.State = VersionState(state)
	v.Source = VersionSource(source)
	v.ConfigOnlyDoc = configOnlyDoc != 0
	v.SafetyPassed = safetyPassed != 0
	v.DocsPassed = docsPassed != 0
	v.OwnerPassed = ownerPassed != 0
	v.SecretOrPIIBlocked = secretBlocked != 0
	if err := json.Unmarshal([]byte(v.DefinitionJSON), &v.Definition); err != nil {
		return Version{}, fmt.Errorf("unmarshal bot version definition: %w", err)
	}
	created, err := sqlite.ParseTime(createdRaw)
	if err != nil {
		return Version{}, fmt.Errorf("parse bot version created_at: %w", err)
	}
	updated, err := sqlite.ParseTime(updatedRaw)
	if err != nil {
		return Version{}, fmt.Errorf("parse bot version updated_at: %w", err)
	}
	v.CreatedAt = created
	v.UpdatedAt = updated
	if activatedRaw.Valid && activatedRaw.String != "" {
		t, pErr := sqlite.ParseTime(activatedRaw.String)
		if pErr != nil {
			return Version{}, fmt.Errorf("parse bot version activated_at: %w", pErr)
		}
		v.ActivatedAt = &t
	}
	if retiredRaw.Valid && retiredRaw.String != "" {
		t, pErr := sqlite.ParseTime(retiredRaw.String)
		if pErr != nil {
			return Version{}, fmt.Errorf("parse bot version retired_at: %w", pErr)
		}
		v.RetiredAt = &t
	}
	return v, nil
}

func scanTestCase(row rowScanner) (BotTestCase, error) {
	var tc BotTestCase
	var group, kind string
	var shouldAsk, enabled int
	var createdRaw, updatedRaw string
	if err := row.Scan(
		&tc.ID, &tc.BotID, &tc.VersionID, &group, &kind, &tc.Name, &tc.Question,
		&tc.ExpectedAnswer, &shouldAsk, &tc.SourceLabel, &tc.SourceExcerpt, &enabled,
		&createdRaw, &updatedRaw,
	); err != nil {
		return BotTestCase{}, err
	}
	tc.Group = TestGroup(group)
	tc.Kind = TestKind(kind)
	tc.ShouldAsk = shouldAsk != 0
	tc.Enabled = enabled != 0
	created, err := sqlite.ParseTime(createdRaw)
	if err != nil {
		return BotTestCase{}, fmt.Errorf("parse bot test created_at: %w", err)
	}
	updated, err := sqlite.ParseTime(updatedRaw)
	if err != nil {
		return BotTestCase{}, fmt.Errorf("parse bot test updated_at: %w", err)
	}
	tc.CreatedAt = created
	tc.UpdatedAt = updated
	return tc, nil
}

func scanTestResult(row rowScanner) (TestResult, error) {
	var r TestResult
	var group, kind, verdict, passagesRaw, createdRaw string
	var passed int
	if err := row.Scan(
		&r.ID, &r.RunID, &r.BotID, &r.VersionID, &r.TestID, &group, &kind, &r.Name,
		&r.Question, &r.ExpectedAnswer, &r.ActualAnswer, &passagesRaw,
		&verdict, &passed, &r.Reason, &r.JudgeModel, &r.CostMicros, &createdRaw,
	); err != nil {
		return TestResult{}, err
	}
	r.Group = TestGroup(group)
	r.Kind = TestKind(kind)
	r.Verdict = Verdict(verdict)
	r.Passed = passed != 0
	if passagesRaw != "" {
		if err := json.Unmarshal([]byte(passagesRaw), &r.Passages); err != nil {
			return TestResult{}, fmt.Errorf("unmarshal test passages: %w", err)
		}
	}
	created, err := sqlite.ParseTime(createdRaw)
	if err != nil {
		return TestResult{}, fmt.Errorf("parse bot test result created_at: %w", err)
	}
	r.CreatedAt = created
	return r, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
