package broadcast

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if fn == nil {
		return fault.New(ErrorCodeInvalidArgument, "transaction function must not be nil")
	}
	return sqlite.RunInTx(ctx, s.db, fn)
}

type rowScanner interface {
	Scan(dest ...any) error
}

func isConstraintUnique(classified error) bool {
	return fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintPrimaryKey)
}

func wrapTxError(op string, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := fault.CodeOf[ErrorCode](err); ok {
		return err
	}
	return fault.Wrap(ErrorCodeUnavailable, op, err)
}

func validBroadcastState(state string) bool {
	switch state {
	case StateHeld, StateScheduled, StateStarted,
		StateSucceeded, StateFailed, StateUnknown,
		StateCancelled:
		return true
	default:
		return false
	}
}

func validSettleState(state string) bool {
	switch state {
	case StateSucceeded, StateFailed, StateUnknown, StateCancelled:
		return true
	default:
		return false
	}
}

func validTerminalSettleState(state string) bool {
	switch state {
	case StateSucceeded, StateFailed, StateCancelled:
		return true
	default:
		return false
	}
}

func nullableText(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func toFullItem(record *ItemRecord) FullItem {
	return FullItem{
		Item:           recordToItem(record),
		AttemptCount:   record.AttemptCount,
		EffectID:       record.EffectID,
		DigestParentID: record.DigestParentID,
	}
}

const selectBroadcastItemColumns = `
	id, producer, idempotency_key, content_digest, priority, destination_alias,
	content_json, state, not_before, attempt_count, effect_id, digest_parent_id,
	created_at, updated_at, tainted
`

func (s *SQLiteStore) Insert(ctx context.Context, record *ItemRecord) (ItemRecord, bool, error) {
	if s == nil || s.db == nil {
		return ItemRecord{}, false, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if record == nil {
		return ItemRecord{}, false, fault.New(ErrorCodeInvalidArgument, "item must not be nil")
	}
	if record.ID == "" || record.Producer == "" || record.IdempotencyKey == "" {
		return ItemRecord{}, false, fault.New(ErrorCodeInvalidArgument, "broadcast identity must not be empty")
	}
	if !validPriority(record.Priority) {
		return ItemRecord{}, false, fault.New(ErrorCodeInvalidArgument, "broadcast priority is not valid")
	}
	if record.DestinationAlias == "" {
		return ItemRecord{}, false, fault.New(ErrorCodeInvalidArgument, "broadcast destination must not be empty")
	}
	if !json.Valid([]byte(record.ContentJSON)) {
		return ItemRecord{}, false, fault.New(ErrorCodeInvalidArgument, "broadcast content is not valid JSON")
	}
	if !validBroadcastState(record.State) {
		return ItemRecord{}, false, fault.New(ErrorCodeInvalidArgument, "broadcast state is not valid")
	}
	if record.AttemptCount < 0 {
		return ItemRecord{}, false, fault.New(ErrorCodeInvalidArgument, "broadcast attempt count must not be negative")
	}

	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`INSERT INTO broadcast_item (
			id, producer, idempotency_key, content_digest, priority, destination_alias,
			content_json, state, not_before, attempt_count, effect_id, digest_parent_id,
			created_at, updated_at, tainted
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.ID,
		record.Producer,
		record.IdempotencyKey,
		record.ContentDigest,
		record.Priority,
		record.DestinationAlias,
		record.ContentJSON,
		record.State,
		sqlite.FormatTime(record.NotBefore.UTC()),
		record.AttemptCount,
		nullableText(record.EffectID),
		nullableText(record.DigestParentID),
		sqlite.FormatTime(record.CreatedAt.UTC()),
		sqlite.FormatTime(record.UpdatedAt.UTC()),
		record.Tainted,
	)
	if err == nil {
		return *record, false, nil
	}
	classified := sqlite.Classify(err)
	if !isConstraintUnique(classified) {
		return ItemRecord{}, false, fault.Wrap(ErrorCodeUnavailable, "insert broadcast item", classified)
	}
	existing, found, findErr := s.ItemByKey(ctx, record.Producer, record.IdempotencyKey)
	if findErr != nil {
		return ItemRecord{}, false, findErr
	}
	if !found {
		return ItemRecord{}, false, fault.Wrap(ErrorCodeUnavailable, "insert broadcast item", classified)
	}
	if existing.ContentDigest != record.ContentDigest || existing.Tainted != record.Tainted {
		return ItemRecord{}, false, fault.New(
			ErrorCodeConflict,
			fmt.Sprintf("idempotency key %q is already claimed with different content", record.IdempotencyKey),
		)
	}
	return existing, true, nil
}

func (s *SQLiteStore) Item(ctx context.Context, id string) (ItemRecord, error) {
	if s == nil || s.db == nil {
		return ItemRecord{}, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	item, found, err := s.findItem(ctx,
		`SELECT `+selectBroadcastItemColumns+` FROM broadcast_item WHERE id = ?`, id)
	if err != nil {
		return ItemRecord{}, err
	}
	if !found {
		return ItemRecord{}, fault.New(ErrorCodeNotFound, "broadcast item not found")
	}
	return item, nil
}

func (s *SQLiteStore) Load(ctx context.Context, id string) (FullItem, bool, error) {
	if s == nil || s.db == nil {
		return FullItem{}, false, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	item, found, err := s.findItem(ctx,
		`SELECT `+selectBroadcastItemColumns+` FROM broadcast_item WHERE id = ?`, id)
	if err != nil {
		return FullItem{}, false, err
	}
	if !found {
		return FullItem{}, false, nil
	}
	return toFullItem(&item), true, nil
}

func (s *SQLiteStore) ItemByKey(ctx context.Context, producer, key string) (ItemRecord, bool, error) {
	if s == nil || s.db == nil {
		return ItemRecord{}, false, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	return s.findItem(ctx,
		`SELECT `+selectBroadcastItemColumns+` FROM broadcast_item WHERE producer = ? AND idempotency_key = ?`,
		producer, key)
}

type WindowReleaseRequest struct {
	Alias          string
	Priority       string
	NotBefore      time.Time
	MaxDigestItems int
	MaxDigestBytes int64
	Limit          int
	Now            time.Time
}

type ReleasedDigest struct {
	Parent      Item
	MemberCount int
}

type ReleasedWindow struct {
	Digests []ReleasedDigest
	Singles []string
}

func validateWindowReleaseRequest(req *WindowReleaseRequest) error {
	if req == nil {
		return fault.New(ErrorCodeInvalidArgument, "window release request must not be nil")
	}
	if req.Alias == "" {
		return fault.New(ErrorCodeInvalidArgument, "destination alias must not be empty")
	}
	if req.Priority == "" || !validPriority(req.Priority) {
		return fault.New(ErrorCodeInvalidArgument, "broadcast priority is not valid")
	}
	if req.NotBefore.IsZero() {
		return fault.New(ErrorCodeInvalidArgument, "window release time must not be zero")
	}
	if req.MaxDigestItems <= 0 || req.MaxDigestBytes <= 0 {
		return fault.New(ErrorCodeInvalidArgument, "digest bounds must be positive")
	}
	if req.Limit <= 0 {
		return fault.New(ErrorCodeInvalidArgument, "release limit must be positive")
	}
	return nil
}

func recordsToItems(records []ItemRecord) []Item {
	items := make([]Item, 0, len(records))
	for i := range records {
		items = append(items, recordToItem(&records[i]))
	}
	return items
}

func (s *SQLiteStore) ReleaseWindow(ctx context.Context, req *WindowReleaseRequest) (ReleasedWindow, error) {
	if s == nil || s.db == nil {
		return ReleasedWindow{}, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if err := validateWindowReleaseRequest(req); err != nil {
		return ReleasedWindow{}, err
	}
	now := req.Now.UTC()
	if req.Now.IsZero() {
		now = time.Now().UTC()
	}
	var out ReleasedWindow
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		records, err := s.listBroadcastItems(ctx,
			`SELECT `+selectBroadcastItemColumns+` FROM broadcast_item
			WHERE state = '`+StateHeld+`' AND not_before = ? AND priority = ? AND destination_alias = ?
			ORDER BY created_at, id LIMIT ?`,
			sqlite.FormatTime(req.NotBefore.UTC()), req.Priority, req.Alias, req.Limit)
		if err != nil {
			return err
		}
		if len(records) == 0 {
			return nil
		}
		if req.Priority == PriorityUrgent {
			singles := make([]string, 0, len(records))
			for i := range records {
				singles = append(singles, records[i].ID)
			}
			if err := s.promoteHeldSingles(ctx, singles, now); err != nil {
				return err
			}
			out.Singles = singles
			return nil
		}
		groups := GroupDigests(recordsToItems(records), req.MaxDigestItems, req.MaxDigestBytes)
		var singles []string
		for index := range groups {
			group := groups[index]
			if len(group) == 0 {
				continue
			}
			if len(group) == 1 {
				singles = append(singles, group[0].ID)
				continue
			}
			parent, err := s.insertReleasedDigest(ctx, &digestParentSpec{
				group:    group,
				index:    index,
				maxBytes: req.MaxDigestBytes,
				now:      now,
			})
			if err != nil {
				return err
			}
			out.Digests = append(out.Digests, ReleasedDigest{Parent: parent, MemberCount: len(group)})
		}
		if len(singles) > 0 {
			if err := s.promoteHeldSingles(ctx, singles, now); err != nil {
				return err
			}
			out.Singles = singles
		}
		return nil
	})
	if err != nil {
		return ReleasedWindow{}, wrapTxError("release window", err)
	}
	return out, nil
}

func (s *SQLiteStore) promoteHeldSingles(ctx context.Context, ids []string, now time.Time) error {
	conn := sqlite.Conn(ctx, s.db)
	stmt, err := conn.PrepareContext(ctx,
		`UPDATE broadcast_item SET state = ?, updated_at = ? WHERE id = ? AND state = ?`)
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "prepare promote held item", sqlite.Classify(err))
	}
	defer func() { _ = stmt.Close() }()
	stamp := sqlite.FormatTime(now.UTC())
	for _, id := range ids {
		result, err := stmt.ExecContext(ctx, StateScheduled, stamp, id, StateHeld)
		if err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "promote held item", sqlite.Classify(err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "promote held item", sqlite.Classify(err))
		}
		if affected != 1 {
			return fault.New(ErrorCodeConflict, "held item is no longer held")
		}
	}
	return nil
}

func (s *SQLiteStore) insertReleasedDigest(ctx context.Context, spec *digestParentSpec) (Item, error) {
	parent, err := buildDigestParent(spec)
	if err != nil {
		return Item{}, err
	}
	conn := sqlite.Conn(ctx, s.db)
	_, err = conn.ExecContext(ctx,
		`INSERT INTO broadcast_item (
			id, producer, idempotency_key, content_digest, priority, destination_alias,
			content_json, state, not_before, attempt_count, effect_id, digest_parent_id,
			created_at, updated_at, tainted
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		parent.ID,
		parent.Producer,
		parent.IdempotencyKey,
		parent.ContentDigest,
		parent.Priority,
		parent.DestinationAlias,
		parent.ContentJSON,
		parent.State,
		sqlite.FormatTime(parent.NotBefore.UTC()),
		parent.AttemptCount,
		nullableText(parent.EffectID),
		nullableText(parent.DigestParentID),
		sqlite.FormatTime(parent.CreatedAt.UTC()),
		sqlite.FormatTime(parent.UpdatedAt.UTC()),
		parent.Tainted,
	)
	if err != nil {
		classified := sqlite.Classify(err)
		if isConstraintUnique(classified) {
			return Item{}, fault.New(ErrorCodeConflict, "digest parent already exists")
		}
		return Item{}, fault.Wrap(ErrorCodeUnavailable, "insert digest parent", classified)
	}
	link, err := conn.PrepareContext(ctx,
		`UPDATE broadcast_item SET state = ?, digest_parent_id = ?, updated_at = ? WHERE id = ? AND state = ?`)
	if err != nil {
		return Item{}, fault.Wrap(ErrorCodeUnavailable, "prepare digest link", sqlite.Classify(err))
	}
	defer func() { _ = link.Close() }()
	var linked int64
	stamp := sqlite.FormatTime(parent.UpdatedAt.UTC())
	for i := range spec.group {
		result, err := link.ExecContext(ctx, StateCancelled, parent.ID, stamp, spec.group[i].ID, StateHeld)
		if err != nil {
			return Item{}, fault.Wrap(ErrorCodeUnavailable, "link digest children", sqlite.Classify(err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return Item{}, fault.Wrap(ErrorCodeUnavailable, "link digest children", sqlite.Classify(err))
		}
		linked += affected
	}
	if linked != int64(len(spec.group)) {
		return Item{}, fault.New(ErrorCodeConflict, "digest children are not all held")
	}
	return recordToItem(parent), nil
}

func (s *SQLiteStore) CreateDigest(ctx context.Context, parent *ItemRecord, childIDs []string) (ItemRecord, bool, error) {
	if s == nil || s.db == nil {
		return ItemRecord{}, false, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if parent == nil {
		return ItemRecord{}, false, fault.New(ErrorCodeInvalidArgument, "parent must not be nil")
	}
	if len(childIDs) == 0 {
		return ItemRecord{}, false, fault.New(ErrorCodeInvalidArgument, "digest children must not be empty")
	}
	var out ItemRecord
	var replayed bool
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		conn := sqlite.Conn(ctx, s.db)
		_, err := conn.ExecContext(ctx,
			`INSERT INTO broadcast_item (
				id, producer, idempotency_key, content_digest, priority, destination_alias,
				content_json, state, not_before, attempt_count, effect_id, digest_parent_id,
				created_at, updated_at, tainted
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			parent.ID,
			parent.Producer,
			parent.IdempotencyKey,
			parent.ContentDigest,
			parent.Priority,
			parent.DestinationAlias,
			parent.ContentJSON,
			parent.State,
			sqlite.FormatTime(parent.NotBefore.UTC()),
			parent.AttemptCount,
			nullableText(parent.EffectID),
			nullableText(parent.DigestParentID),
			sqlite.FormatTime(parent.CreatedAt.UTC()),
			sqlite.FormatTime(parent.UpdatedAt.UTC()),
			parent.Tainted,
		)
		if err != nil {
			classified := sqlite.Classify(err)
			if !isConstraintUnique(classified) {
				return fault.Wrap(ErrorCodeUnavailable, "insert digest parent", classified)
			}
			existing, found, findErr := s.ItemByKey(ctx, parent.Producer, parent.IdempotencyKey)
			if findErr != nil {
				return findErr
			}
			if !found {
				return fault.Wrap(ErrorCodeUnavailable, "insert digest parent", classified)
			}
			out = existing
			replayed = true
			return nil
		}
		link, err := conn.PrepareContext(ctx,
			`UPDATE broadcast_item SET state = ?, digest_parent_id = ?, updated_at = ? WHERE id = ? AND state = ?`)
		if err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "prepare digest link", sqlite.Classify(err))
		}
		defer func() { _ = link.Close() }()
		var linked int64
		for _, id := range childIDs {
			result, err := link.ExecContext(ctx,
				StateCancelled, parent.ID, sqlite.FormatTime(parent.UpdatedAt.UTC()), id, StateHeld)
			if err != nil {
				return fault.Wrap(ErrorCodeUnavailable, "link digest children", sqlite.Classify(err))
			}
			affected, err := result.RowsAffected()
			if err != nil {
				return fault.Wrap(ErrorCodeUnavailable, "link digest children", sqlite.Classify(err))
			}
			linked += affected
		}
		if linked != int64(len(childIDs)) {
			return fault.New(ErrorCodeConflict, "digest children are not all held")
		}
		out = *parent
		return nil
	})
	if err != nil {
		return ItemRecord{}, false, wrapTxError("create digest", err)
	}
	return out, replayed, nil
}

func (s *SQLiteStore) findItem(ctx context.Context, query string, args ...any) (ItemRecord, bool, error) {
	item, found, err := scanOneBroadcastItem(sqlite.Conn(ctx, s.db).QueryRowContext(ctx, query, args...))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ItemRecord{}, false, nil
		}
		if _, ok := fault.CodeOf[ErrorCode](err); ok {
			return ItemRecord{}, false, err
		}
		return ItemRecord{}, false, fault.Wrap(ErrorCodeUnavailable, "load broadcast item", sqlite.Classify(err))
	}
	return item, found, nil
}

func scanOneBroadcastItem(row rowScanner) (ItemRecord, bool, error) {
	var item ItemRecord
	var notBeforeRaw, createdAtRaw, updatedAtRaw string
	var effectID, digestParentID sql.NullString
	err := row.Scan(
		&item.ID,
		&item.Producer,
		&item.IdempotencyKey,
		&item.ContentDigest,
		&item.Priority,
		&item.DestinationAlias,
		&item.ContentJSON,
		&item.State,
		&notBeforeRaw,
		&item.AttemptCount,
		&effectID,
		&digestParentID,
		&createdAtRaw,
		&updatedAtRaw,
		&item.Tainted,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ItemRecord{}, false, nil
	}
	if err != nil {
		return ItemRecord{}, false, err
	}
	return finishBroadcastItemScan(&item, notBeforeRaw, createdAtRaw, updatedAtRaw, effectID, digestParentID)
}

func scanBroadcastItem(rows *sql.Rows) (ItemRecord, error) {
	var item ItemRecord
	var notBeforeRaw, createdAtRaw, updatedAtRaw string
	var effectID, digestParentID sql.NullString
	if err := rows.Scan(
		&item.ID,
		&item.Producer,
		&item.IdempotencyKey,
		&item.ContentDigest,
		&item.Priority,
		&item.DestinationAlias,
		&item.ContentJSON,
		&item.State,
		&notBeforeRaw,
		&item.AttemptCount,
		&effectID,
		&digestParentID,
		&createdAtRaw,
		&updatedAtRaw,
		&item.Tainted,
	); err != nil {
		return ItemRecord{}, fault.Wrap(ErrorCodeUnavailable, "scan broadcast item", sqlite.Classify(err))
	}
	finished, _, err := finishBroadcastItemScan(&item, notBeforeRaw, createdAtRaw, updatedAtRaw, effectID, digestParentID)
	return finished, err
}

func finishBroadcastItemScan(item *ItemRecord, notBeforeRaw, createdAtRaw, updatedAtRaw string, effectID, digestParentID sql.NullString) (ItemRecord, bool, error) {
	if !validPriority(item.Priority) || !validBroadcastState(item.State) {
		return ItemRecord{}, false, fault.New(ErrorCodeUnavailable, "broadcast row carries an invalid priority or state")
	}
	notBefore, err := sqlite.ParseTime(notBeforeRaw)
	if err != nil {
		return ItemRecord{}, false, fault.New(ErrorCodeUnavailable, "broadcast not_before is not a valid timestamp")
	}
	createdAt, err := sqlite.ParseTime(createdAtRaw)
	if err != nil {
		return ItemRecord{}, false, fault.New(ErrorCodeUnavailable, "broadcast created_at is not a valid timestamp")
	}
	updatedAt, err := sqlite.ParseTime(updatedAtRaw)
	if err != nil {
		return ItemRecord{}, false, fault.New(ErrorCodeUnavailable, "broadcast updated_at is not a valid timestamp")
	}
	item.NotBefore = notBefore
	item.CreatedAt = createdAt
	item.UpdatedAt = updatedAt
	item.EffectID = effectID.String
	item.DigestParentID = digestParentID.String
	return *item, true, nil
}

func (s *SQLiteStore) DestinationCursor(ctx context.Context, alias string) (time.Time, bool, error) {
	if s == nil || s.db == nil {
		return time.Time{}, false, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if alias == "" {
		return time.Time{}, false, fault.New(ErrorCodeInvalidArgument, "destination alias must not be empty")
	}
	var raw string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT next_eligible_at FROM broadcast_destination WHERE alias = ?`, alias).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fault.Wrap(ErrorCodeUnavailable, "load destination cursor", sqlite.Classify(err))
	}
	cursor, err := sqlite.ParseTime(raw)
	if err != nil {
		return time.Time{}, false, fault.New(ErrorCodeUnavailable, "destination cursor is not a valid timestamp")
	}
	return cursor, true, nil
}

func (s *SQLiteStore) ClaimDispatchSlot(ctx context.Context, alias string, now time.Time, gap time.Duration) (time.Time, error) {
	if s == nil || s.db == nil {
		return time.Time{}, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if alias == "" {
		return time.Time{}, fault.New(ErrorCodeInvalidArgument, "destination alias must not be empty")
	}
	if gap < 0 {
		return time.Time{}, fault.New(ErrorCodeInvalidArgument, "dispatch gap must not be negative")
	}
	var slot time.Time
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		conn := sqlite.Conn(ctx, s.db)
		var raw string
		err := conn.QueryRowContext(ctx,
			`SELECT next_eligible_at FROM broadcast_destination WHERE alias = ?`, alias).Scan(&raw)
		slot = now.UTC()
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return fault.Wrap(ErrorCodeUnavailable, "load destination cursor", sqlite.Classify(err))
		default:
			cursor, parseErr := sqlite.ParseTime(raw)
			if parseErr != nil {
				return fault.New(ErrorCodeUnavailable, "destination cursor is not a valid timestamp")
			}
			slot = cursor.UTC()
			if slot.Before(now.UTC()) {
				slot = now.UTC()
			}
		}
		next := slot.Add(gap)
		_, err = conn.ExecContext(ctx,
			`INSERT INTO broadcast_destination (alias, next_eligible_at, updated_at) VALUES (?, ?, ?)
			ON CONFLICT(alias) DO UPDATE SET next_eligible_at = excluded.next_eligible_at, updated_at = excluded.updated_at`,
			alias, sqlite.FormatTime(next), sqlite.FormatTime(now.UTC()),
		)
		if err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "advance destination cursor", sqlite.Classify(err))
		}
		return nil
	})
	if err != nil {
		return time.Time{}, wrapTxError("claim dispatch slot", err)
	}
	return slot, nil
}

func (s *SQLiteStore) DeferDestination(ctx context.Context, alias string, until time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if alias == "" {
		return fault.New(ErrorCodeInvalidArgument, "destination alias must not be empty")
	}
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		conn := sqlite.Conn(ctx, s.db)
		var raw string
		err := conn.QueryRowContext(ctx,
			`SELECT next_eligible_at FROM broadcast_destination WHERE alias = ?`, alias).Scan(&raw)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return fault.Wrap(ErrorCodeUnavailable, "load destination cursor", sqlite.Classify(err))
		default:
			cursor, parseErr := sqlite.ParseTime(raw)
			if parseErr != nil {
				return fault.New(ErrorCodeUnavailable, "destination cursor is not a valid timestamp")
			}
			if !cursor.Before(until.UTC()) {
				return nil
			}
		}
		_, err = conn.ExecContext(ctx,
			`INSERT INTO broadcast_destination (alias, next_eligible_at, updated_at) VALUES (?, ?, ?)
			ON CONFLICT(alias) DO UPDATE SET next_eligible_at = excluded.next_eligible_at, updated_at = excluded.updated_at`,
			alias, sqlite.FormatTime(until.UTC()), sqlite.FormatTime(time.Now().UTC()),
		)
		if err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "defer destination cursor", sqlite.Classify(err))
		}
		return nil
	})
	return wrapTxError("defer destination", err)
}

func (s *SQLiteStore) ListHeld(ctx context.Context, alias, priority string, notBefore time.Time, limit int) ([]FullItem, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if alias == "" || priority == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "destination alias and priority must not be empty")
	}
	if limit <= 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "list limit must be positive")
	}
	records, err := s.listBroadcastItems(ctx,
		`SELECT `+selectBroadcastItemColumns+` FROM broadcast_item
		WHERE state = '`+StateHeld+`' AND destination_alias = ? AND priority = ? AND not_before <= ?
		ORDER BY created_at, id LIMIT ?`,
		alias, priority, sqlite.FormatTime(notBefore.UTC()), limit)
	if err != nil {
		return nil, err
	}
	out := make([]FullItem, 0, len(records))
	for i := range records {
		out = append(out, toFullItem(&records[i]))
	}
	return out, nil
}

func (s *SQLiteStore) ListActive(ctx context.Context, limit int) ([]FullItem, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if limit <= 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "list limit must be positive")
	}
	records, err := s.listBroadcastItems(ctx,
		`SELECT `+selectBroadcastItemColumns+` FROM broadcast_item
		WHERE state IN ('`+StateHeld+`','`+StateScheduled+`','`+StateStarted+`')
		ORDER BY not_before, created_at, id LIMIT ?`,
		limit)
	if err != nil {
		return nil, err
	}
	out := make([]FullItem, 0, len(records))
	for i := range records {
		out = append(out, toFullItem(&records[i]))
	}
	return out, nil
}

func (s *SQLiteStore) Settle(ctx context.Context, id, state, effectID string, now time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if id == "" {
		return fault.New(ErrorCodeInvalidArgument, "broadcast id must not be empty")
	}
	if !validSettleState(state) {
		return fault.New(ErrorCodeInvalidArgument, "settle state is not terminal")
	}
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE broadcast_item SET state = ?, effect_id = ?, updated_at = ?
		WHERE id = ? AND state IN ('`+StateHeld+`','`+StateScheduled+`','`+StateStarted+`','`+StateUnknown+`')`,
		state, nullableText(effectID), sqlite.FormatTime(now.UTC()), id)
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "settle broadcast item", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "settle broadcast item", sqlite.Classify(err))
	}
	if affected == 0 {
		if _, findErr := s.Item(ctx, id); findErr != nil {
			return findErr
		}
		return fault.New(ErrorCodeConflict, "broadcast item is already terminal")
	}
	return nil
}

func (s *SQLiteStore) SettleFromUnknown(ctx context.Context, id, state, effectID string, now time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if id == "" {
		return fault.New(ErrorCodeInvalidArgument, "broadcast id must not be empty")
	}
	if !validTerminalSettleState(state) {
		return fault.New(ErrorCodeInvalidArgument, "settle state must be terminal")
	}
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE broadcast_item SET state = ?, effect_id = ?, updated_at = ?
		WHERE id = ? AND state = '`+StateUnknown+`'`,
		state, nullableText(effectID), sqlite.FormatTime(now.UTC()), id)
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "settle unknown broadcast item", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "settle unknown broadcast item", sqlite.Classify(err))
	}
	if affected == 0 {
		if _, findErr := s.Item(ctx, id); findErr != nil {
			return findErr
		}
		return fault.New(ErrorCodeConflict, "broadcast item is no longer unknown")
	}
	return nil
}

func (s *SQLiteStore) NoteAttempt(ctx context.Context, id string, attempt int64, now time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if id == "" {
		return fault.New(ErrorCodeInvalidArgument, "broadcast id must not be empty")
	}
	if attempt < 0 {
		return fault.New(ErrorCodeInvalidArgument, "attempt count must not be negative")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE broadcast_item SET attempt_count = CASE WHEN attempt_count < ? THEN ? ELSE attempt_count END,
		updated_at = ? WHERE id = ?`,
		attempt, attempt, sqlite.FormatTime(now.UTC()), id)
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "note broadcast attempt", sqlite.Classify(err))
	}
	return nil
}

func (s *SQLiteStore) ListItems(ctx context.Context, states []string, limit int) ([]ItemRecord, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if limit <= 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "list limit must be positive")
	}
	for _, state := range states {
		if !validBroadcastState(state) {
			return nil, fault.New(ErrorCodeInvalidArgument, "broadcast state filter is not valid")
		}
	}
	if len(states) == 0 {
		return s.listBroadcastItems(ctx,
			`SELECT `+selectBroadcastItemColumns+` FROM broadcast_item ORDER BY created_at DESC, id DESC LIMIT ?`,
			limit)
	}
	merged := []ItemRecord{}
	for _, state := range states {
		items, err := s.listBroadcastItems(ctx,
			`SELECT `+selectBroadcastItemColumns+` FROM broadcast_item WHERE state = ? ORDER BY created_at DESC, id DESC LIMIT ?`,
			state, limit)
		if err != nil {
			return nil, err
		}
		merged = append(merged, items...)
	}
	slices.SortFunc(merged, func(a, b ItemRecord) int {
		if a.CreatedAt.Equal(b.CreatedAt) {
			return strings.Compare(b.ID, a.ID)
		}
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	if len(merged) > limit {
		merged = merged[:limit]
	}
	return merged, nil
}

func (s *SQLiteStore) listBroadcastItems(ctx context.Context, query string, args ...any) ([]ItemRecord, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list broadcast items", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	items := []ItemRecord{}
	for rows.Next() {
		item, err := scanBroadcastItem(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list broadcast items", sqlite.Classify(err))
	}
	return items, nil
}

type AgentNoticeEntry struct {
	Producer       string
	IdempotencyKey string
	CreatedAt      time.Time
}

func escapeLikePrefix(prefix string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
}

const maxAgentNoticeScan = 256

func (s *SQLiteStore) ListAgentNoticesSince(ctx context.Context, prefix string, since time.Time) ([]AgentNoticeEntry, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	floor := since.UTC().Add(-2 * time.Second).Truncate(time.Second).Format(time.RFC3339)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT producer, idempotency_key, created_at FROM broadcast_item WHERE producer LIKE ? ESCAPE '\' AND created_at >= ? ORDER BY created_at DESC LIMIT ?`,
		escapeLikePrefix(prefix)+"%", floor, maxAgentNoticeScan)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "count agent notices", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var entries []AgentNoticeEntry
	for rows.Next() {
		var producer, key, createdRaw string
		if err := rows.Scan(&producer, &key, &createdRaw); err != nil {
			return nil, fault.Wrap(ErrorCodeUnavailable, "count agent notices", sqlite.Classify(err))
		}
		createdAt, err := sqlite.ParseTime(createdRaw)
		if err != nil {
			return nil, fault.New(ErrorCodeUnavailable, "broadcast created_at is not a valid timestamp")
		}
		if createdAt.After(since) {
			entries = append(entries, AgentNoticeEntry{Producer: producer, IdempotencyKey: key, CreatedAt: createdAt})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "count agent notices", sqlite.Classify(err))
	}
	return entries, nil
}

const digestMemberBatchSize = 500

func (s *SQLiteStore) DigestMemberIDsByParents(ctx context.Context, parentIDs []string) (map[string][]string, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	members := make(map[string][]string)
	if len(parentIDs) == 0 {
		return members, nil
	}
	for start := 0; start < len(parentIDs); start += digestMemberBatchSize {
		end := min(start+digestMemberBatchSize, len(parentIDs))
		if err := s.digestMembersBatch(ctx, parentIDs[start:end], members); err != nil {
			return nil, err
		}
	}
	return members, nil
}

func (s *SQLiteStore) digestMembersBatch(ctx context.Context, batch []string, out map[string][]string) error {
	encoded, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("broadcast digest members: encode batch: %w", err)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT digest_parent_id, id FROM broadcast_item WHERE digest_parent_id IN (SELECT value FROM json_each(?))`,
		string(encoded),
	)
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "read broadcast digest members", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var parentID, memberID string
		if err := rows.Scan(&parentID, &memberID); err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "read broadcast digest members", sqlite.Classify(err))
		}
		out[parentID] = append(out[parentID], memberID)
	}
	if err := rows.Err(); err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "read broadcast digest members", sqlite.Classify(err))
	}
	return nil
}

func (s *SQLiteStore) ReferencedEffectIDs(ctx context.Context, intentIDs []string) (map[string]bool, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	referenced := make(map[string]bool)
	if len(intentIDs) == 0 {
		return referenced, nil
	}
	for start := 0; start < len(intentIDs); start += digestMemberBatchSize {
		end := min(start+digestMemberBatchSize, len(intentIDs))
		if err := s.referencedEffectIDsBatch(ctx, intentIDs[start:end], referenced); err != nil {
			return nil, err
		}
	}
	return referenced, nil
}

func (s *SQLiteStore) referencedEffectIDsBatch(ctx context.Context, batch []string, out map[string]bool) error {
	encoded, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("broadcast referenced effects: encode batch: %w", err)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT DISTINCT effect_id FROM broadcast_item WHERE effect_id IS NOT NULL AND effect_id IN (SELECT value FROM json_each(?))`,
		string(encoded),
	)
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "read broadcast referenced effects", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var effectID string
		if err := rows.Scan(&effectID); err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "read broadcast referenced effects", sqlite.Classify(err))
		}
		out[effectID] = true
	}
	if err := rows.Err(); err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "read broadcast referenced effects", sqlite.Classify(err))
	}
	return nil
}

func (s *SQLiteStore) LookupTextByKeys(ctx context.Context, producer string, keys []string) (map[string]string, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast store must not be nil")
	}
	if strings.TrimSpace(producer) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "broadcast producer must not be empty")
	}
	out := make(map[string]string, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	for start := 0; start < len(keys); start += digestMemberBatchSize {
		end := min(start+digestMemberBatchSize, len(keys))
		if err := s.lookupTextByKeysBatch(ctx, producer, keys[start:end], out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *SQLiteStore) lookupTextByKeysBatch(ctx context.Context, producer string, batch []string, out map[string]string) error {
	encoded, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("broadcast lookup by keys: encode batch: %w", err)
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT idempotency_key, content_json FROM broadcast_item WHERE producer = ? AND idempotency_key IN (SELECT value FROM json_each(?))`,
		producer, string(encoded),
	)
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "read broadcast texts", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var key, contentJSON string
		if err := rows.Scan(&key, &contentJSON); err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "read broadcast texts", sqlite.Classify(err))
		}
		if rendered := strings.TrimSpace(RenderText(contentJSON)); rendered != "" {
			out[key] = rendered
		}
	}
	if err := rows.Err(); err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "read broadcast texts", sqlite.Classify(err))
	}
	return nil
}
