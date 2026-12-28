package canvas

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	defaultSavedViewListLimit = 200
	maxSavedViewListLimit     = 200
)

const savedViewColumns = `
	id, owner_id, title, subtitle, schema_version, current_version,
	project_id, origin_session_id, source_label, state, tainted, taint_source,
	recipe_json, pending_proposal_json, pending_proposal_summary,
	mcp_server, resource_uri, mcp_consented_at, mcp_last_snapshot_html,
	updating_occurrence_id, max_monthly_cost_micros, consecutive_failures,
	last_error_code, last_error_message, last_refreshed_at, created_at, updated_at`

func nullableSessionID(v string) any {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return strings.TrimSpace(v)
}

func (s *SQLiteStore) CountSavedViews(ctx context.Context, ownerID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	var count int
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT COUNT(*) FROM saved_view WHERE owner_id = ?`, strings.TrimSpace(ownerID)).Scan(&count); err != nil {
		return 0, storageErr("count saved views", err)
	}
	return count, nil
}

func (s *SQLiteStore) CreateSavedView(ctx context.Context, view *SavedViewRecord, ver *SavedViewVersion, maxViews int) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if view == nil || ver == nil {
		return errorf(ErrorCodeInvalidArgument, "saved view and version must not be nil")
	}
	if maxViews <= 0 {
		maxViews = DefaultMaxViewsPerOwner
	}
	return sqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var count int
		if err := conn.QueryRowContext(txCtx, `SELECT COUNT(*) FROM saved_view WHERE owner_id = ?`, view.OwnerID).Scan(&count); err != nil {
			return storageErr("count saved views", err)
		}
		if count >= maxViews {
			return errorf(ErrorCodeViewLimitReached, "saved view limit of %d reached", maxViews)
		}
		recipeStr := "{}"
		if len(view.RecipeJSON) > 0 {
			recipeStr = string(view.RecipeJSON)
		}
		pendingStr := ""
		if len(view.PendingProposalJSON) > 0 {
			pendingStr = string(view.PendingProposalJSON)
		}
		if _, err := conn.ExecContext(txCtx, `
			INSERT INTO saved_view (
				id, owner_id, title, subtitle, schema_version, current_version,
				project_id, origin_session_id, source_label, state, tainted, taint_source,
				recipe_json, pending_proposal_json, pending_proposal_summary,
				mcp_server, resource_uri, mcp_consented_at, mcp_last_snapshot_html,
				updating_occurrence_id, max_monthly_cost_micros, consecutive_failures,
				last_error_code, last_error_message, last_refreshed_at, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			view.ID, view.OwnerID, view.Title, view.Subtitle, string(view.SchemaVersion), view.CurrentVersion,
			view.ProjectID, nullableSessionID(view.OriginSessionID), view.SourceLabel, string(view.State),
			boolToInt(view.Tainted), view.TaintSource, recipeStr, pendingStr, view.PendingProposalSummary,
			view.MCPServer, view.ResourceURI, view.MCPConsentedAt, view.MCPLastSnapshotHTML,
			view.UpdatingOccurrenceID, view.MaxMonthlyCostMicros, view.ConsecutiveFailures,
			view.LastErrorCode, view.LastErrorMessage, view.LastRefreshedAt,
			formatTime(view.CreatedAt), formatTime(view.UpdatedAt),
		); err != nil {
			return storageErr("insert saved view", err)
		}
		skeletonStr := "{}"
		if len(ver.StructuralSkeletonJSON) > 0 {
			skeletonStr = string(ver.StructuralSkeletonJSON)
		}
		if _, err := conn.ExecContext(txCtx, `
			INSERT INTO saved_view_version (
				id, view_id, version, blueprint_json, structural_skeleton_json,
				summary, source_kind, tainted, taint_source, cost_micros, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ver.ID, ver.ViewID, ver.Version, string(ver.Blueprint), skeletonStr,
			ver.Summary, string(ver.SourceKind), boolToInt(ver.Tainted), ver.TaintSource,
			ver.CostMicros, formatTime(ver.CreatedAt),
		); err != nil {
			return storageErr("insert saved view version", err)
		}
		return nil
	})
}

func (s *SQLiteStore) GetSavedView(ctx context.Context, ownerID, viewID string) (SavedViewRecord, error) {
	if s == nil || s.db == nil {
		return SavedViewRecord{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(viewID) == "" {
		return SavedViewRecord{}, errorf(ErrorCodeInvalidArgument, "owner_id and view_id are required")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT `+savedViewColumns+`
		FROM saved_view
		WHERE id = ?`, strings.TrimSpace(viewID))
	rec, err := scanSavedViewRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return SavedViewRecord{}, errorf(ErrorCodeViewNotFound, "saved view %q not found", viewID)
	}
	if err != nil {
		return SavedViewRecord{}, storageErr("load saved view", err)
	}
	if rec.OwnerID != strings.TrimSpace(ownerID) {
		return SavedViewRecord{}, errorf(ErrorCodeViewNotFound, "saved view %q not found", viewID)
	}
	return rec, nil
}

func (s *SQLiteStore) GetSavedViewByID(ctx context.Context, viewID string) (SavedViewRecord, error) {
	if s == nil || s.db == nil {
		return SavedViewRecord{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT `+savedViewColumns+`
		FROM saved_view
		WHERE id = ?`, strings.TrimSpace(viewID))
	rec, err := scanSavedViewRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return SavedViewRecord{}, errorf(ErrorCodeViewNotFound, "saved view %q not found", viewID)
	}
	if err != nil {
		return SavedViewRecord{}, storageErr("load saved view by id", err)
	}
	return rec, nil
}

func (s *SQLiteStore) ListSavedViews(ctx context.Context, filter SavedViewListFilter) ([]SavedViewRecord, string, error) {
	if s == nil || s.db == nil {
		return nil, "", errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if strings.TrimSpace(filter.OwnerID) == "" {
		return nil, "", errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	limit := filter.Limit
	if limit == 0 {
		limit = defaultSavedViewListLimit
	}
	if limit < 0 || limit > maxSavedViewListLimit {
		return nil, "", errorf(ErrorCodeInvalidArgument, "limit must be between 1 and %d", maxSavedViewListLimit)
	}
	where := []string{"owner_id = ?"}
	args := []any{strings.TrimSpace(filter.OwnerID)}
	if pid := strings.TrimSpace(filter.ProjectID); pid != "" {
		where = append(where, "project_id = ?")
		args = append(args, pid)
	}
	if q := strings.TrimSpace(filter.Query); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		where = append(where, "(lower(title) LIKE ? OR lower(subtitle) LIKE ? OR lower(source_label) LIKE ?)")
		args = append(args, like, like, like)
	}
	if cursor := strings.TrimSpace(filter.Cursor); cursor != "" {
		curTime, curID, cErr := decodeViewListCursor(cursor)
		if cErr != nil {
			return nil, "", errorf(ErrorCodeInvalidArgument, "invalid list cursor")
		}
		where = append(where, "(updated_at < ? OR (updated_at = ? AND id < ?))")
		args = append(args, curTime, curTime, curID)
	}
	args = append(args, limit+1)

	query := `SELECT ` + savedViewColumns + ` FROM saved_view WHERE ` + strings.Join(where, " AND ") + ` ORDER BY updated_at DESC, id DESC LIMIT ?`
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", storageErr("list saved views", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]SavedViewRecord, 0, min(limit, 32))
	for rows.Next() {
		rec, scanErr := scanSavedViewRow(rows)
		if scanErr != nil {
			return nil, "", storageErr("scan saved view row", scanErr)
		}
		items = append(items, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, "", storageErr("iterate saved view rows", err)
	}
	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1]
		nextCursor = encodeViewListCursor(formatTime(last.UpdatedAt), last.ID)
	}
	return items, nextCursor, nil
}

func (s *SQLiteStore) GetSavedViewVersion(ctx context.Context, viewID string, version int64) (SavedViewVersion, error) {
	if s == nil || s.db == nil {
		return SavedViewVersion{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	row := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, view_id, version, blueprint_json, structural_skeleton_json,
		       summary, source_kind, tainted, taint_source, cost_micros, created_at
		FROM saved_view_version
		WHERE view_id = ? AND version = ?`,
		strings.TrimSpace(viewID), version,
	)
	ver, err := scanSavedViewVersionRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return SavedViewVersion{}, errorf(ErrorCodeViewNotFound, "saved view version %d not found", version)
	}
	if err != nil {
		return SavedViewVersion{}, storageErr("load saved view version", err)
	}
	return ver, nil
}

func (s *SQLiteStore) ListSavedViewVersions(ctx context.Context, viewID string, limit int) ([]SavedViewVersion, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if limit <= 0 || limit > 100 {
		limit = DefaultMaxVersionsPerView
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT id, view_id, version, blueprint_json, structural_skeleton_json,
		       summary, source_kind, tainted, taint_source, cost_micros, created_at
		FROM saved_view_version
		WHERE view_id = ?
		ORDER BY version DESC
		LIMIT ?`,
		strings.TrimSpace(viewID), limit,
	)
	if err != nil {
		return nil, storageErr("list saved view versions", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]SavedViewVersion, 0)
	for rows.Next() {
		ver, scanErr := scanSavedViewVersionRow(rows)
		if scanErr != nil {
			return nil, storageErr("scan saved view version row", scanErr)
		}
		out = append(out, ver)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate saved view version rows", err)
	}
	return out, nil
}

func (s *SQLiteStore) CommitSavedViewVersion(
	ctx context.Context,
	viewID string,
	ver *SavedViewVersion,
	maxVersions int,
	clearProposal bool,
	mcpSnapshotHTML *string,
	lastRefreshedAt string,
	now time.Time,
) (SavedViewRecord, error) {
	if s == nil || s.db == nil {
		return SavedViewRecord{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if ver == nil {
		return SavedViewRecord{}, errorf(ErrorCodeInvalidArgument, "saved view version must not be nil")
	}
	if maxVersions <= 0 {
		maxVersions = DefaultMaxVersionsPerView
	}
	var updated SavedViewRecord
	err := sqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		rec, err := s.GetSavedViewByID(txCtx, viewID)
		if err != nil {
			return err
		}
		nextVersion := rec.CurrentVersion + 1
		ver.ViewID = rec.ID
		ver.Version = nextVersion
		skeletonStr := "{}"
		if len(ver.StructuralSkeletonJSON) > 0 {
			skeletonStr = string(ver.StructuralSkeletonJSON)
		}
		if _, err := conn.ExecContext(txCtx, `
			INSERT INTO saved_view_version (
				id, view_id, version, blueprint_json, structural_skeleton_json,
				summary, source_kind, tainted, taint_source, cost_micros, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ver.ID, ver.ViewID, ver.Version, string(ver.Blueprint), skeletonStr,
			ver.Summary, string(ver.SourceKind), boolToInt(ver.Tainted), ver.TaintSource,
			ver.CostMicros, formatTime(now),
		); err != nil {
			return storageErr("insert new saved view version", err)
		}

		if _, err := conn.ExecContext(txCtx, `
			DELETE FROM saved_view_version
			WHERE view_id = ?
			  AND id NOT IN (
				SELECT id FROM saved_view_version
				WHERE view_id = ?
				ORDER BY version DESC
				LIMIT ?
			  )`, rec.ID, rec.ID, maxVersions); err != nil {
			return storageErr("prune old saved view versions", err)
		}

		nextState := rec.State
		if nextState == SavedViewStateUpdating || nextState == SavedViewStateError {
			nextState = SavedViewStateActive
		}
		pendingJSON := string(rec.PendingProposalJSON)
		pendingSummary := rec.PendingProposalSummary
		if clearProposal {
			pendingJSON = ""
			pendingSummary = ""
		}
		snapshotHTML := rec.MCPLastSnapshotHTML
		if mcpSnapshotHTML != nil {
			snapshotHTML = *mcpSnapshotHTML
		}
		refreshed := rec.LastRefreshedAt
		if lastRefreshedAt != "" {
			refreshed = lastRefreshedAt
		}
		tainted := rec.Tainted || ver.Tainted
		taintSrc := rec.TaintSource
		if tainted && taintSrc == "" {
			taintSrc = ver.TaintSource
			if taintSrc == "" {
				taintSrc = "content from outside your control"
			}
		}
		if _, err := conn.ExecContext(txCtx, `
			UPDATE saved_view
			SET current_version = ?, state = ?, tainted = ?, taint_source = ?,
			    pending_proposal_json = ?, pending_proposal_summary = ?,
			    mcp_last_snapshot_html = ?, updating_occurrence_id = '',
			    consecutive_failures = 0, last_error_code = '', last_error_message = '',
			    last_refreshed_at = ?, updated_at = ?
			WHERE id = ?`,
			nextVersion, string(nextState), boolToInt(tainted), taintSrc,
			pendingJSON, pendingSummary, snapshotHTML,
			refreshed, formatTime(now), rec.ID,
		); err != nil {
			return storageErr("update saved view on version commit", err)
		}
		rec.CurrentVersion = nextVersion
		rec.State = nextState
		rec.Tainted = tainted
		rec.TaintSource = taintSrc
		rec.PendingProposalJSON = json.RawMessage(pendingJSON)
		rec.PendingProposalSummary = pendingSummary
		rec.MCPLastSnapshotHTML = snapshotHTML
		rec.UpdatingOccurrenceID = ""
		rec.ConsecutiveFailures = 0
		rec.LastErrorCode = ""
		rec.LastErrorMessage = ""
		rec.LastRefreshedAt = refreshed
		rec.UpdatedAt = now.UTC()
		updated = rec
		return nil
	})
	if err != nil {
		return SavedViewRecord{}, err
	}
	return updated, nil
}

func (s *SQLiteStore) UpdateSavedViewMeta(ctx context.Context, ownerID, viewID string, title, projectID *string, maxMonthlyCost *int64, now time.Time) (SavedViewRecord, error) {
	if s == nil || s.db == nil {
		return SavedViewRecord{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	var updated SavedViewRecord
	err := sqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		rec, err := s.GetSavedView(txCtx, ownerID, viewID)
		if err != nil {
			return err
		}
		if title != nil {
			t := strings.TrimSpace(*title)
			if t == "" {
				return errorf(ErrorCodeViewInvalidSpec, "title must not be empty")
			}
			if err := ValidateAntiSpoofingTitle(t, rec.Subtitle); err != nil {
				return wrapError(ErrorCodeViewInvalidSpec, "invalid saved view title", err)
			}
			rec.Title = t
		}
		if projectID != nil {
			rec.ProjectID = strings.TrimSpace(*projectID)
		}
		if maxMonthlyCost != nil {
			if *maxMonthlyCost <= 0 {
				return errorf(ErrorCodeInvalidArgument, "max_monthly_cost_micros must be positive")
			}
			rec.MaxMonthlyCostMicros = *maxMonthlyCost
			if rec.State == SavedViewStatePausedBudget {
				rec.State = SavedViewStateActive
				rec.LastErrorCode = ""
				rec.LastErrorMessage = ""
			}
		}
		rec.UpdatedAt = now.UTC()
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE saved_view
			SET title = ?, project_id = ?, max_monthly_cost_micros = ?, state = ?,
			    last_error_code = ?, last_error_message = ?, updated_at = ?
			WHERE id = ? AND owner_id = ?`,
			rec.Title, rec.ProjectID, rec.MaxMonthlyCostMicros, string(rec.State),
			rec.LastErrorCode, rec.LastErrorMessage, formatTime(rec.UpdatedAt),
			rec.ID, rec.OwnerID,
		); err != nil {
			return storageErr("update saved view metadata", err)
		}
		updated = rec
		return nil
	})
	if err != nil {
		return SavedViewRecord{}, err
	}
	return updated, nil
}

func (s *SQLiteStore) UpdateRecipe(ctx context.Context, viewID string, recipe []byte, now time.Time) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `UPDATE saved_view SET recipe_json = ?, updated_at = ? WHERE id = ?`,
		string(recipe), formatTime(now), strings.TrimSpace(viewID),
	); err != nil {
		return storageErr("update saved view recipe", err)
	}
	return nil
}

func (s *SQLiteStore) DeleteSavedViewTx(ctx context.Context, ownerID, viewID string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `DELETE FROM saved_view WHERE id = ? AND owner_id = ?`, strings.TrimSpace(viewID), strings.TrimSpace(ownerID))
	if err != nil {
		return storageErr("delete saved view", err)
	}
	affected, affErr := res.RowsAffected()
	if affErr != nil {
		return storageErr("check deleted saved view rows", affErr)
	}
	if affected == 0 {
		return errorf(ErrorCodeViewNotFound, "saved view %q not found", viewID)
	}
	return nil
}

func (s *SQLiteStore) AcquireRenewalLock(ctx context.Context, viewID, occurrenceID string, now time.Time) (SavedViewRecord, error) {
	if s == nil || s.db == nil {
		return SavedViewRecord{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	var acquired SavedViewRecord
	err := sqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		rec, err := s.GetSavedViewByID(txCtx, viewID)
		if err != nil {
			return err
		}
		switch rec.State {
		case SavedViewStateNeedsCheck:
			return errorf(ErrorCodeViewNeedsCheck, "saved view requires confirmation before renewing")
		case SavedViewStatePausedBudget:
			return errorf(ErrorCodeViewPausedBudget, "saved view is paused because monthly budget was reached")
		case SavedViewStateUpdating:
			return errorf(ErrorCodeViewUpdating, "saved view is already updating")
		case SavedViewStateActive, SavedViewStateError:
		}
		if rec.State == SavedViewStateUpdating || rec.UpdatingOccurrenceID != "" {
			return errorf(ErrorCodeViewUpdating, "saved view is already updating")
		}
		res, execErr := conn.ExecContext(txCtx, `
			UPDATE saved_view
			SET state = 'updating', updating_occurrence_id = ?, updated_at = ?
			WHERE id = ?
			  AND updating_occurrence_id = ''
			  AND state NOT IN ('paused_budget', 'needs_check')`,
			strings.TrimSpace(occurrenceID), formatTime(now), rec.ID,
		)
		if execErr != nil {
			return storageErr("acquire saved view renewal lock", execErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return storageErr("check saved view renewal lock rows", affErr)
		}
		if affected == 0 {
			return errorf(ErrorCodeViewUpdating, "saved view is already updating")
		}
		rec.State = SavedViewStateUpdating
		rec.UpdatingOccurrenceID = strings.TrimSpace(occurrenceID)
		rec.UpdatedAt = now.UTC()
		acquired = rec
		return nil
	})
	if err != nil {
		return SavedViewRecord{}, err
	}
	return acquired, nil
}

// ReleaseRenewalLockFor releases the lock only while this occurrence still holds it.
func (s *SQLiteStore) ReleaseRenewalLockFor(ctx context.Context, viewID, occurrenceID string, nextState SavedViewState, errCode, errMsg string, incrFailures, resetFailures bool, now time.Time) (rec SavedViewRecord, released bool, err error) {
	if s == nil || s.db == nil {
		return SavedViewRecord{}, false, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	err = sqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		current, gErr := s.GetSavedViewByID(txCtx, viewID)
		if gErr != nil {
			return gErr
		}
		if current.UpdatingOccurrenceID == "" || current.UpdatingOccurrenceID != occurrenceID {
			rec = current
			return nil
		}
		next, rErr := s.ReleaseRenewalLock(txCtx, viewID, nextState, errCode, errMsg, incrFailures, resetFailures, now)
		if rErr != nil {
			return rErr
		}
		rec, released = next, true
		return nil
	})
	if err != nil {
		return SavedViewRecord{}, false, err
	}
	return rec, released, nil
}

func (s *SQLiteStore) ReleaseRenewalLock(ctx context.Context, viewID string, nextState SavedViewState, errCode, errMsg string, incrFailures, resetFailures bool, now time.Time) (SavedViewRecord, error) {
	if s == nil || s.db == nil {
		return SavedViewRecord{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	var out SavedViewRecord
	err := sqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		rec, err := s.GetSavedViewByID(txCtx, viewID)
		if err != nil {
			return err
		}
		if nextState == "" {
			nextState = SavedViewStateActive
		}
		rec.State = nextState
		rec.UpdatingOccurrenceID = ""
		if resetFailures {
			rec.ConsecutiveFailures = 0
		} else if incrFailures {
			rec.ConsecutiveFailures++
		}
		rec.LastErrorCode = errCode
		rec.LastErrorMessage = errMsg
		rec.UpdatedAt = now.UTC()
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE saved_view
			SET state = ?, updating_occurrence_id = '', consecutive_failures = ?,
			    last_error_code = ?, last_error_message = ?, updated_at = ?
			WHERE id = ?`,
			string(rec.State), rec.ConsecutiveFailures, rec.LastErrorCode, rec.LastErrorMessage,
			formatTime(rec.UpdatedAt), rec.ID,
		); err != nil {
			return storageErr("release saved view renewal lock", err)
		}
		out = rec
		return nil
	})
	if err != nil {
		return SavedViewRecord{}, err
	}
	return out, nil
}

func (s *SQLiteStore) StorePendingProposal(ctx context.Context, viewID string, proposal *ViewPendingProposal, now time.Time) (SavedViewRecord, error) {
	if s == nil || s.db == nil {
		return SavedViewRecord{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if proposal == nil {
		return SavedViewRecord{}, errorf(ErrorCodeInvalidArgument, "proposal must not be nil")
	}
	raw, err := json.Marshal(proposal)
	if err != nil {
		return SavedViewRecord{}, wrapError(ErrorCodeViewInvalidSpec, "marshal pending proposal", err)
	}
	var out SavedViewRecord
	txErr := sqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		rec, err := s.GetSavedViewByID(txCtx, viewID)
		if err != nil {
			return err
		}
		rec.PendingProposalJSON = raw
		rec.PendingProposalSummary = proposal.DiffSummary
		if rec.State == SavedViewStateUpdating {
			rec.State = SavedViewStateActive
		}
		rec.UpdatingOccurrenceID = ""
		rec.UpdatedAt = now.UTC()
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE saved_view
			SET state = ?, updating_occurrence_id = '', pending_proposal_json = ?,
			    pending_proposal_summary = ?, updated_at = ?
			WHERE id = ?`,
			string(rec.State), string(raw), rec.PendingProposalSummary, formatTime(rec.UpdatedAt), rec.ID,
		); err != nil {
			return storageErr("store saved view pending proposal", err)
		}
		out = rec
		return nil
	})
	if txErr != nil {
		return SavedViewRecord{}, txErr
	}
	return out, nil
}

func (s *SQLiteStore) ClearPendingProposal(ctx context.Context, ownerID, viewID string, now time.Time) (SavedViewRecord, error) {
	if s == nil || s.db == nil {
		return SavedViewRecord{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	var out SavedViewRecord
	err := sqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		rec, err := s.GetSavedView(txCtx, ownerID, viewID)
		if err != nil {
			return err
		}
		rec.PendingProposalJSON = nil
		rec.PendingProposalSummary = ""
		rec.UpdatedAt = now.UTC()
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE saved_view
			SET pending_proposal_json = '', pending_proposal_summary = ?, updated_at = ?
			WHERE id = ? AND owner_id = ?`,
			"", formatTime(rec.UpdatedAt), rec.ID, rec.OwnerID,
		); err != nil {
			return storageErr("clear saved view pending proposal", err)
		}
		out = rec
		return nil
	})
	if err != nil {
		return SavedViewRecord{}, err
	}
	return out, nil
}

func (s *SQLiteStore) ConfirmSavedView(ctx context.Context, ownerID, viewID string, now time.Time) (SavedViewRecord, error) {
	if s == nil || s.db == nil {
		return SavedViewRecord{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	var out SavedViewRecord
	err := sqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		rec, err := s.GetSavedView(txCtx, ownerID, viewID)
		if err != nil {
			return err
		}
		if rec.State == SavedViewStateNeedsCheck {
			rec.State = SavedViewStateActive
		}
		rec.UpdatedAt = now.UTC()
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE saved_view
			SET state = ?, updated_at = ?
			WHERE id = ? AND owner_id = ?`,
			string(rec.State), formatTime(rec.UpdatedAt), rec.ID, rec.OwnerID,
		); err != nil {
			return storageErr("confirm saved view", err)
		}
		out = rec
		return nil
	})
	if err != nil {
		return SavedViewRecord{}, err
	}
	return out, nil
}

func (s *SQLiteStore) RecordMCPAppConsent(ctx context.Context, ownerID, viewID string, now time.Time) (string, error) {
	if s == nil || s.db == nil {
		return "", errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	ts := formatTime(now.UTC())
	err := sqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		rec, err := s.GetSavedView(txCtx, ownerID, viewID)
		if err != nil {
			return err
		}
		if rec.SchemaVersion != SchemaVersionMCPApp {
			return errorf(ErrorCodeViewInvalidSpec, "saved view is not an mcp_app.v1 view")
		}
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE saved_view
			SET mcp_consented_at = ?, updated_at = ?
			WHERE id = ? AND owner_id = ?`,
			ts, ts, rec.ID, rec.OwnerID,
		); err != nil {
			return storageErr("record mcp app consent", err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return ts, nil
}

func (s *SQLiteStore) UpsertFormDraft(ctx context.Context, ownerID, viewID, formActionID string, baseVersion int64, values json.RawMessage, now time.Time) (SavedViewFormDraft, error) {
	if s == nil || s.db == nil {
		return SavedViewFormDraft{}, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if _, err := s.GetSavedView(ctx, ownerID, viewID); err != nil {
		return SavedViewFormDraft{}, err
	}
	canonical, err := canonicalizePayload(values)
	if err != nil {
		return SavedViewFormDraft{}, wrapError(ErrorCodeViewInvalidSpec, "invalid form draft values", err)
	}
	ts := now.UTC()
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO saved_view_form_draft (view_id, owner_id, form_action_id, base_version, values_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(view_id, owner_id, form_action_id) DO UPDATE SET
			base_version = excluded.base_version,
			values_json = excluded.values_json,
			updated_at = excluded.updated_at`,
		strings.TrimSpace(viewID), strings.TrimSpace(ownerID), strings.TrimSpace(formActionID),
		baseVersion, string(canonical), formatTime(ts),
	); err != nil {
		return SavedViewFormDraft{}, storageErr("upsert saved view form draft", err)
	}
	return SavedViewFormDraft{
		ViewID:       strings.TrimSpace(viewID),
		FormActionID: strings.TrimSpace(formActionID),
		BaseVersion:  baseVersion,
		Values:       canonical,
		UpdatedAt:    ts,
	}, nil
}

func (s *SQLiteStore) ListFormDrafts(ctx context.Context, ownerID, viewID string) ([]SavedViewFormDraft, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT view_id, form_action_id, base_version, values_json, updated_at
		FROM saved_view_form_draft
		WHERE view_id = ? AND owner_id = ?
		ORDER BY form_action_id ASC`,
		strings.TrimSpace(viewID), strings.TrimSpace(ownerID),
	)
	if err != nil {
		return nil, storageErr("list saved view form drafts", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]SavedViewFormDraft, 0)
	for rows.Next() {
		var (
			d          SavedViewFormDraft
			valuesRaw  string
			updatedRaw string
		)
		if scanErr := rows.Scan(&d.ViewID, &d.FormActionID, &d.BaseVersion, &valuesRaw, &updatedRaw); scanErr != nil {
			return nil, storageErr("scan saved view form draft", scanErr)
		}
		ts, pErr := parseTime(updatedRaw)
		if pErr != nil {
			return nil, storageErr("parse saved view form draft updated_at", pErr)
		}
		d.Values = json.RawMessage(valuesRaw)
		d.UpdatedAt = ts
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, storageErr("iterate saved view form drafts", err)
	}
	return out, nil
}

func (s *SQLiteStore) DeleteFormDraftTx(ctx context.Context, ownerID, viewID, formActionID string) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		DELETE FROM saved_view_form_draft
		WHERE view_id = ? AND owner_id = ? AND form_action_id = ?`,
		strings.TrimSpace(viewID), strings.TrimSpace(ownerID), strings.TrimSpace(formActionID),
	); err != nil {
		return storageErr("delete saved view form draft", err)
	}
	return nil
}

func (s *SQLiteStore) RecordRenewalCost(ctx context.Context, viewID, occurrenceID string, costMicros int64, now time.Time) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO saved_view_run (occurrence_id, view_id, cost_micros, created_at)
		SELECT ?, id, ?, ? FROM saved_view WHERE id = ?
		ON CONFLICT(occurrence_id) DO UPDATE SET cost_micros = MAX(cost_micros, excluded.cost_micros)`,
		strings.TrimSpace(occurrenceID), max(int64(0), costMicros), formatTime(now), strings.TrimSpace(viewID),
	); err != nil {
		return storageErr("record saved view renewal cost", err)
	}
	return nil
}

func (s *SQLiteStore) SetVersionCost(ctx context.Context, viewID string, version, costMicros int64) error {
	if s == nil || s.db == nil {
		return errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE saved_view_version SET cost_micros = ? WHERE view_id = ? AND version = ?`,
		max(int64(0), costMicros), strings.TrimSpace(viewID), version,
	); err != nil {
		return storageErr("set saved view version cost", err)
	}
	return nil
}

func (s *SQLiteStore) SumRenewalCostMicros(ctx context.Context, viewID string, monthStartUTC, monthEndUTC time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	var total int64
	if err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT COALESCE(SUM(cost_micros), 0)
		FROM saved_view_run
		WHERE view_id = ? AND created_at >= ? AND created_at < ?`,
		strings.TrimSpace(viewID), formatTime(monthStartUTC), formatTime(monthEndUTC),
	).Scan(&total); err != nil {
		return 0, storageErr("sum saved view renewal cost", err)
	}
	return total, nil
}

func (s *SQLiteStore) LastRunCostMicros(ctx context.Context, viewID string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	var cost int64
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT cost_micros FROM saved_view_run
		WHERE view_id = ? AND cost_micros > 0
		ORDER BY created_at DESC, occurrence_id DESC
		LIMIT 1`,
		strings.TrimSpace(viewID),
	).Scan(&cost)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, storageErr("read saved view last run cost", err)
	}
	return cost, nil
}

func (s *SQLiteStore) ReconcileStuckUpdatingViews(ctx context.Context, now time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE saved_view
		SET state = 'active',
		    updating_occurrence_id = '',
		    last_error_code = 'server_restarted',
		    last_error_message = 'Update stopped when the server restarted',
		    updated_at = ?
		WHERE state = 'updating' OR updating_occurrence_id <> ''`,
		formatTime(now.UTC()),
	)
	if err != nil {
		return 0, storageErr("reconcile stuck updating saved views", err)
	}
	affected, affErr := res.RowsAffected()
	if affErr != nil {
		return 0, storageErr("check reconciled saved view count", affErr)
	}
	return affected, nil
}

func (s *SQLiteStore) NormalizeMigratedPinnedViews(ctx context.Context, cfg *Config, now time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, errorf(ErrorCodeUnavailable, "canvas store is unavailable")
	}
	type pendingRow struct {
		versionID     string
		viewID        string
		schemaVersion SchemaVersion
		blueprintRaw  string
		snapshotHTML  string
	}
	toNormalize, err := func() ([]pendingRow, error) {
		rows, qErr := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
			SELECT v.id, v.view_id, sv.schema_version, v.blueprint_json, sv.mcp_last_snapshot_html
			FROM saved_view_version v
			JOIN saved_view sv ON sv.id = v.view_id
			WHERE v.source_kind = 'migrated_pin'
			  AND v.structural_skeleton_json = '{}'`)
		if qErr != nil {
			return nil, storageErr("query migrated pinned saved views", qErr)
		}
		defer func() { _ = rows.Close() }()
		var out []pendingRow
		for rows.Next() {
			var r pendingRow
			var sv string
			if scanErr := rows.Scan(&r.versionID, &r.viewID, &sv, &r.blueprintRaw, &r.snapshotHTML); scanErr != nil {
				return nil, storageErr("scan migrated pinned saved view", scanErr)
			}
			r.schemaVersion = SchemaVersion(sv)
			out = append(out, r)
		}
		if rErr := rows.Err(); rErr != nil {
			return nil, storageErr("iterate migrated pinned saved views", rErr)
		}
		return out, nil
	}()
	if err != nil {
		return 0, err
	}

	normalized := 0
	for _, item := range toNormalize {
		if item.schemaVersion == SchemaVersionMCPApp {
			var desc MCPAppDescriptor
			snapshot := item.snapshotHTML
			if json.Unmarshal([]byte(item.blueprintRaw), &desc) == nil && snapshot == "" && desc.HTML != "" {
				if snap, sErr := SanitizeMCPAppSnapshotHTML(desc.HTML); sErr == nil {
					snapshot = snap
				}
			}
			err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
				conn := sqlite.Conn(txCtx, s.db)
				if _, eErr := conn.ExecContext(txCtx, `
					UPDATE saved_view_version
					SET structural_skeleton_json = '{"version":1,"nodes":[]}'
					WHERE id = ?`, item.versionID); eErr != nil {
					return storageErr("mark migrated mcp view normalized", eErr)
				}
				if snapshot != "" {
					if _, eErr := conn.ExecContext(txCtx, `
						UPDATE saved_view
						SET mcp_last_snapshot_html = ?, updated_at = ?
						WHERE id = ?`, snapshot, formatTime(now.UTC()), item.viewID); eErr != nil {
						return storageErr("update migrated mcp snapshot", eErr)
					}
				}
				return nil
			})
			if err != nil {
				return normalized, err
			}
			normalized++
			continue
		}

		var head struct {
			SchemaVersion string          `json:"schema_version"`
			Components    json.RawMessage `json:"components"`
		}
		var bp A2UIBlueprint
		if json.Unmarshal([]byte(item.blueprintRaw), &head) == nil && head.SchemaVersion == string(SchemaVersionLegacy) {
			var comps []Component
			if len(head.Components) > 0 {
				_ = json.Unmarshal(head.Components, &comps)
			}
			bp = ConvertLegacyComponentsToA2UI(comps)
		} else if parsed, pErr := ParseA2UIBlueprint([]byte(item.blueprintRaw)); pErr == nil {
			bp = parsed
		} else {
			bp = A2UIBlueprint{
				SchemaVersion: SchemaVersionA2UI,
				Root:          &A2UINode{Type: A2UINodeText, Text: "Migrated view"},
			}
		}
		StripOperationIDs(&bp)
		rawBP, mErr := json.Marshal(bp)
		if mErr != nil {
			return normalized, wrapError(ErrorCodeViewInvalidSpec, "marshal migrated saved view", mErr)
		}
		canonicalBP, validBP, vErr := ValidateSavedViewBlueprint(rawBP, cfg)
		if vErr != nil {
			canonicalBP, validBP, vErr = salvageMigratedBlueprint(bp, cfg)
		}
		if vErr != nil {
			fallback := A2UIBlueprint{
				SchemaVersion: SchemaVersionA2UI,
				Root:          &A2UINode{Type: A2UINodeText, Text: "Migrated view"},
			}
			fbRaw, fbErr := json.Marshal(fallback)
			if fbErr != nil {
				return normalized, wrapError(ErrorCodeViewInvalidSpec, "marshal fallback migrated view", fbErr)
			}
			canonicalBP = fbRaw
			validBP = fallback
		}
		skeleton, sErr := ComputeStructuralSkeleton(&validBP)
		if sErr != nil {
			return normalized, sErr
		}
		if _, uErr := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
			UPDATE saved_view_version
			SET blueprint_json = ?, structural_skeleton_json = ?
			WHERE id = ?`,
			string(canonicalBP), string(skeleton), item.versionID,
		); uErr != nil {
			return normalized, storageErr("update normalized migrated saved view", uErr)
		}
		normalized++
	}
	return normalized, nil
}

type viewRowScanner interface {
	Scan(dest ...any) error
}

func scanSavedViewRow(row viewRowScanner) (SavedViewRecord, error) {
	var (
		rec        SavedViewRecord
		schemaVer  string
		originSess sql.NullString
		state      string
		taintedInt int
		recipeRaw  string
		pendingRaw string
		createdRaw string
		updatedRaw string
	)
	if err := row.Scan(
		&rec.ID, &rec.OwnerID, &rec.Title, &rec.Subtitle, &schemaVer, &rec.CurrentVersion,
		&rec.ProjectID, &originSess, &rec.SourceLabel, &state, &taintedInt, &rec.TaintSource,
		&recipeRaw, &pendingRaw, &rec.PendingProposalSummary,
		&rec.MCPServer, &rec.ResourceURI, &rec.MCPConsentedAt, &rec.MCPLastSnapshotHTML,
		&rec.UpdatingOccurrenceID, &rec.MaxMonthlyCostMicros, &rec.ConsecutiveFailures,
		&rec.LastErrorCode, &rec.LastErrorMessage, &rec.LastRefreshedAt, &createdRaw, &updatedRaw,
	); err != nil {
		return SavedViewRecord{}, err
	}
	rec.SchemaVersion = SchemaVersion(schemaVer)
	if originSess.Valid {
		rec.OriginSessionID = originSess.String
	}
	rec.State = SavedViewState(state)
	rec.Tainted = taintedInt != 0
	if strings.TrimSpace(recipeRaw) != "" {
		rec.RecipeJSON = json.RawMessage(recipeRaw)
	}
	if strings.TrimSpace(pendingRaw) != "" {
		rec.PendingProposalJSON = json.RawMessage(pendingRaw)
	}
	createdAt, err := parseTime(createdRaw)
	if err != nil {
		return SavedViewRecord{}, err
	}
	updatedAt, err := parseTime(updatedRaw)
	if err != nil {
		return SavedViewRecord{}, err
	}
	rec.CreatedAt = createdAt
	rec.UpdatedAt = updatedAt
	return rec, nil
}

func scanSavedViewVersionRow(row viewRowScanner) (SavedViewVersion, error) {
	var (
		ver          SavedViewVersion
		blueprintRaw string
		skeletonRaw  string
		sourceKind   string
		taintedInt   int
		createdRaw   string
	)
	if err := row.Scan(
		&ver.ID, &ver.ViewID, &ver.Version, &blueprintRaw, &skeletonRaw,
		&ver.Summary, &sourceKind, &taintedInt, &ver.TaintSource, &ver.CostMicros, &createdRaw,
	); err != nil {
		return SavedViewVersion{}, err
	}
	ver.Blueprint = json.RawMessage(blueprintRaw)
	ver.StructuralSkeletonJSON = json.RawMessage(skeletonRaw)
	ver.SourceKind = SavedViewSourceKind(sourceKind)
	ver.Tainted = taintedInt != 0
	createdAt, err := parseTime(createdRaw)
	if err != nil {
		return SavedViewVersion{}, err
	}
	ver.CreatedAt = createdAt
	return ver, nil
}

func encodeViewListCursor(updatedAt, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(updatedAt + "\x00" + id))
}

func decodeViewListCursor(cursor string) (updatedAt, id string, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", "", err
	}
	parts := strings.Split(string(raw), "\x00")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", errors.New("malformed cursor")
	}
	if _, err := parseTime(parts[0]); err != nil {
		return "", "", err
	}
	return parts[0], parts[1], nil
}

// salvageMigratedBlueprint keeps what can be kept of an old panel: ids that are reserved or repeated are
// renamed, and only the parts that still cannot be saved are left out, with a line saying so.
func salvageMigratedBlueprint(bp A2UIBlueprint, cfg *Config) ([]byte, A2UIBlueprint, error) {
	seen := map[string]int{}
	rename := func(id string) string {
		id = strings.TrimSpace(id)
		if id == "" {
			return id
		}
		if isReservedActionID(id) {
			id = "view_" + id
		}
		seen[id]++
		if n := seen[id]; n > 1 {
			id = fmt.Sprintf("%s-%d", id, n)
		}
		return id
	}
	var walk func(node *A2UINode)
	walk = func(node *A2UINode) {
		node.ID = rename(node.ID)
		node.ActionID = rename(node.ActionID)
		for i := range node.Items {
			if isReservedActionID(node.Items[i].ID) {
				node.Items[i].ID = "view_" + node.Items[i].ID
			}
		}
		for i := range node.Children {
			walk(&node.Children[i])
		}
	}
	var parts []A2UINode
	for _, root := range bp.effectiveRoots() {
		walk(root)
		if root.Type == A2UINodeContainer && root.Direction != "horizontal" {
			parts = append(parts, root.Children...)
			continue
		}
		parts = append(parts, *root)
	}
	kept := make([]A2UINode, 0, len(parts)+1)
	dropped := 0
	for i := range parts {
		single := A2UIBlueprint{SchemaVersion: SchemaVersionA2UI, Root: &parts[i]}
		raw, err := json.Marshal(single)
		if err != nil {
			return nil, A2UIBlueprint{}, wrapError(ErrorCodeViewInvalidSpec, "marshal migrated part", err)
		}
		if _, _, err := ValidateSavedViewBlueprint(raw, cfg); err != nil {
			dropped++
			continue
		}
		kept = append(kept, parts[i])
	}
	if dropped > 0 {
		kept = append(kept, A2UINode{Type: A2UINodeText, Text: fmt.Sprintf("%d part(s) of the old panel could not be kept.", dropped)})
	}
	if len(kept) == 0 {
		return nil, A2UIBlueprint{}, errorf(ErrorCodeViewInvalidSpec, "nothing of the panel can be kept")
	}
	raw, err := json.Marshal(A2UIBlueprint{
		SchemaVersion: SchemaVersionA2UI,
		Root:          &A2UINode{Type: A2UINodeContainer, Direction: "vertical", Children: kept},
	})
	if err != nil {
		return nil, A2UIBlueprint{}, wrapError(ErrorCodeViewInvalidSpec, "marshal migrated view", err)
	}
	return ValidateSavedViewBlueprint(raw, cfg)
}
