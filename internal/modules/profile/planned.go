package profile

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

// A value planned for later is stored beside the one that holds until then.
// Which of the two is in force is worked out when they are read, so nothing has
// to be undone when a plan is moved or dropped.

// startsLater reports whether a value is only planned at the given time.
func startsLater(fact *Fact, now time.Time) bool {
	return fact.ValidFrom != nil && fact.ValidFrom.After(now)
}

// startsOnceEnded reports whether a planned value begins only after a new one
// has ended, so the two never hold at the same time.
func startsOnceEnded(planned *Fact, end *time.Time, now time.Time) bool {
	return end != nil && end.After(now) && startsLater(planned, now) && !planned.ValidFrom.Before(*end)
}

// takesOver reports whether a value arriving with the given dates replaces old.
// One that starts later leaves what holds until then alone, and one that ends
// before a plan begins leaves the plan alone.
func takesOver(old *Fact, from, until *time.Time, now time.Time) bool {
	if startsOnceEnded(old, until, now) {
		return false
	}
	if from == nil || !from.After(now) {
		return true
	}
	return old.ValidFrom != nil && !old.ValidFrom.Before(*from)
}

// sameSlotSQL matches two rows that answer the same question for the same
// reader.
func sameSlotSQL(a, b string) string {
	key := func(alias string) string {
		return "replace(replace(lower(" + alias + ".fact_key), '_', ' '), '-', ' ')"
	}
	return a + ".owner_id = " + b + ".owner_id AND " + a + ".agent_id = " + b + ".agent_id AND " +
		a + ".category = " + b + ".category AND " + key(a) + " = " + key(b)
}

// laterSQL matches n when it starts after f does and may take its place: a
// guess never takes over from what the owner confirmed.
const laterSQL = `n.id <> f.id AND n.status = 'active' AND n.faded_at IS NULL AND n.valid_from IS NOT NULL
	AND n.owner_verified >= f.owner_verified
	AND (f.valid_from IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', n.valid_from) > strftime('%Y-%m-%dT%H:%M:%fZ', f.valid_from))`

// holdsSQL narrows rows of the given table to those no newer value of the same
// slot has taken over from at the given time.
func holdsSQL(table string, at time.Time) (clause string, args []any) {
	formatted := sqlite.FormatTime(at.UTC())
	clause = strings.ReplaceAll(`NOT EXISTS (SELECT 1 FROM profile_fact n WHERE `+sameSlotSQL("n", "f")+` AND `+laterSQL+`
		AND strftime('%Y-%m-%dT%H:%M:%fZ', n.valid_from) <= strftime('%Y-%m-%dT%H:%M:%fZ', ?)
		AND (n.valid_until IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', n.valid_until) > strftime('%Y-%m-%dT%H:%M:%fZ', ?)))`, "f.", table+".")
	return clause, []any{formatted, formatted}
}

// SettleStartedPlans records what has already happened: a value whose
// permanent successor has started is superseded as of that start. A successor
// with an end is a stay, after which the earlier value holds again.
func (s *SQLiteStore) SettleStartedPlans(ctx context.Context, now time.Time) error {
	return sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		due, err := s.startedSuccessors(ctx, now)
		if err != nil {
			return err
		}
		for i := range due {
			if err := s.SupersedeFact(ctx, due[i].factID, due[i].successorID, due[i].end, now); err != nil {
				return err
			}
		}
		return nil
	})
}

type dueSuccession struct {
	factID, successorID string
	end                 time.Time
}

func (s *SQLiteStore) startedSuccessors(ctx context.Context, now time.Time) ([]dueSuccession, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT f.id, n.id, n.valid_from, f.valid_until FROM profile_fact n
		 JOIN profile_fact f ON f.status = 'active' AND `+sameSlotSQL("f", "n")+`
		 WHERE `+laterSQL+` AND n.valid_until IS NULL
		   AND strftime('%Y-%m-%dT%H:%M:%fZ', n.valid_from) <= strftime('%Y-%m-%dT%H:%M:%fZ', ?)
		 ORDER BY f.id, strftime('%Y-%m-%dT%H:%M:%fZ', n.valid_from), n.id`,
		sqlite.FormatTime(now.UTC()),
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list started plans: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []dueSuccession
	for rows.Next() {
		var item dueSuccession
		var start string
		var ownEnd sql.NullString
		if err := rows.Scan(&item.factID, &item.successorID, &start, &ownEnd); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan started plan: %w", err))
		}
		// The first one to take over is the one that replaced it.
		if len(out) > 0 && out[len(out)-1].factID == item.factID {
			continue
		}
		if item.end, err = sqlite.ParseTime(start); err != nil {
			return nil, fmt.Errorf("parse plan start: %w", err)
		}
		if ownEnd.Valid {
			end, err := sqlite.ParseTime(ownEnd.String)
			if err != nil {
				return nil, fmt.Errorf("parse fact end: %w", err)
			}
			if end.Before(item.end) {
				item.end = end
			}
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list started plans: %w", err))
	}
	return out, nil
}

// NextPlannedStart reports when a planned value is due to take over from a
// fact, if one is.
func (s *SQLiteStore) NextPlannedStart(ctx context.Context, factID string, now time.Time) (*time.Time, error) {
	var start string
	formatted := sqlite.FormatTime(now.UTC())
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT n.valid_from FROM profile_fact f
		 JOIN profile_fact n ON `+sameSlotSQL("n", "f")+` AND `+laterSQL+`
		 WHERE f.id = ? AND strftime('%Y-%m-%dT%H:%M:%fZ', n.valid_from) > strftime('%Y-%m-%dT%H:%M:%fZ', ?)
		   AND (f.valid_until IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', n.valid_from) < strftime('%Y-%m-%dT%H:%M:%fZ', f.valid_until))
		 ORDER BY strftime('%Y-%m-%dT%H:%M:%fZ', n.valid_from) LIMIT 1`,
		factID, formatted,
	).Scan(&start)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // No plan is not an error.
	}
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("read planned start: %w", err))
	}
	at, err := sqlite.ParseTime(start)
	if err != nil {
		return nil, fmt.Errorf("parse planned start: %w", err)
	}
	return &at, nil
}

// endBy gives a plan the end the owner has now stated for it.
func (s *SQLiteStore) endBy(ctx context.Context, factID string, end, now time.Time) error {
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE profile_fact SET valid_until = ?, updated_at = ? WHERE id = ?
		 AND (valid_until IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', valid_until) > strftime('%Y-%m-%dT%H:%M:%fZ', ?))`,
		sqlite.FormatTime(end.UTC()), sqlite.FormatTime(now.UTC()), factID, sqlite.FormatTime(end.UTC()),
	); err != nil {
		return sqlite.Classify(fmt.Errorf("end planned profile fact: %w", err))
	}
	return nil
}
