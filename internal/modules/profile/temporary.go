package profile

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

// A value with an end only interrupts the one before it. It carries what holds
// again afterwards, and until when, so the interrupted row stays plain history.
// When the end comes the earlier value continues in a row of its own, with the
// same evidence, links and confirmation. A value without an end replaces the
// earlier one for good and carries nothing. All rows that came from one
// statement of the owner are forgotten and brought back together.

// resumption is what holds again after a value ends. Until is the end the
// earlier value had itself, if any.
type resumption struct {
	factID string
	until  *time.Time
}

func (s *SQLiteStore) resumptionOf(ctx context.Context, factID string) (resumption, error) {
	var id, until sql.NullString
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT resumes_id, resumes_until FROM profile_fact WHERE id = ?`, factID).Scan(&id, &until)
	if errors.Is(err, sql.ErrNoRows) {
		return resumption{}, nil
	}
	if err != nil {
		return resumption{}, sqlite.Classify(fmt.Errorf("read what a profile fact interrupts: %w", err))
	}
	next := resumption{factID: id.String}
	if id.Valid && until.Valid {
		end, err := sqlite.ParseTime(until.String)
		if err != nil {
			return resumption{}, fmt.Errorf("parse the end of an interrupted profile fact: %w", err)
		}
		next.until = &end
	}
	return next, nil
}

func (s *SQLiteStore) setResumption(ctx context.Context, factID string, next resumption) error {
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE profile_fact SET resumes_id = ?, resumes_until = ? WHERE id = ?`,
		nullProfileText(next.factID), nullProfileTime(next.until), factID,
	); err != nil {
		return sqlite.Classify(fmt.Errorf("record what a profile fact interrupts: %w", err))
	}
	return nil
}

// takeOver closes a value in favour of another one. If the other one has an
// end, it remembers what holds again afterwards. Otherwise the closed value is
// replaced for good, and nothing may continue it any more.
func (s *SQLiteStore) takeOver(ctx context.Context, old *Fact, newID string, newUntil *time.Time, at, now time.Time) error {
	if old.Status == StatusActive {
		if newUntil == nil {
			if err := s.replaceForGood(ctx, old); err != nil {
				return err
			}
		} else if newUntil.After(at) {
			next, err := s.outlasting(ctx, resumption{factID: old.ID, until: old.ValidUntil}, *newUntil)
			if err != nil {
				return err
			}
			if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
				`UPDATE profile_fact SET resumes_id = ?, resumes_until = ? WHERE id = ? AND resumes_id IS NULL`,
				nullProfileText(next.factID), nullProfileTime(next.until), newID,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("record what a profile fact interrupts: %w", err))
			}
		}
	}
	return s.SupersedeFact(ctx, old.ID, newID, at, now)
}

// outlasting skips values that are over by the given end. Something that lasts
// at least as long has replaced them: an edit, a correction or a longer stay.
func (s *SQLiteStore) outlasting(ctx context.Context, next resumption, end time.Time) (resumption, error) {
	seen := make(map[string]bool)
	for next.factID != "" && !seen[next.factID] && isHistoricalInterval(next.until, end) {
		seen[next.factID] = true
		var err error
		if next, err = s.resumptionOf(ctx, next.factID); err != nil {
			return resumption{}, err
		}
	}
	return next, nil
}

// replaceForGood clears what an undo could still bring a replaced value back
// through: stays of the same subject that are forgotten for now.
func (s *SQLiteStore) replaceForGood(ctx context.Context, fact *Fact) error {
	forgotten, err := s.slotFactIDs(ctx, fact.OwnerID, fact.AgentID, fact.Category, fact.Key, StatusDeleted)
	if err != nil {
		return err
	}
	for _, id := range forgotten {
		if err := s.setResumption(ctx, id, resumption{}); err != nil {
			return err
		}
	}
	return nil
}

// saidAgain keeps a stay that is forgotten for now from overriding a value that
// the owner has said again since. What lies below that value stays as it is.
func (s *SQLiteStore) saidAgain(ctx context.Context, fact *Fact) error {
	forgotten, err := s.slotFacts(ctx, fact.OwnerID, fact.AgentID, fact.Category, fact.Key, StatusDeleted)
	if err != nil {
		return err
	}
	for i := range forgotten {
		_, above, err := s.waitsBelow(ctx, &forgotten[i], fact)
		if err != nil {
			return err
		}
		if !above {
			continue
		}
		if err := s.setResumption(ctx, forgotten[i].ID, resumption{}); err != nil {
			return err
		}
	}
	return nil
}

// sameStatement selects, as o, every row that came from one statement of the
// owner: the value as first stated and its continuations.
const sameStatement = `FROM profile_fact f JOIN profile_fact o
	ON o.owner_id = f.owner_id AND o.agent_id = f.agent_id AND o.category = f.category
		AND o.fact_key = f.fact_key AND o.value_digest = f.value_digest AND o.created_at = f.created_at
	WHERE f.id = ?`

// statementIDs widens a list of rows to everything stated together with them.
func (s *SQLiteStore) statementIDs(ctx context.Context, factIDs []string) ([]string, error) {
	out := slices.Clone(factIDs)
	seen := make(map[string]bool, len(factIDs))
	for _, id := range factIDs {
		seen[id] = true
	}
	for _, id := range factIDs {
		rows, err := s.statement(ctx, id)
		if err != nil {
			return nil, err
		}
		for i := range rows {
			if rows[i].Status != StatusDeleted && !seen[rows[i].ID] {
				seen[rows[i].ID] = true
				out = append(out, rows[i].ID)
			}
		}
	}
	return out, nil
}

func (s *SQLiteStore) statement(ctx context.Context, factID string) ([]Fact, error) {
	return s.selectFacts(ctx, `id IN (SELECT o.id `+sameStatement+`) ORDER BY valid_from, id`, factID)
}

// continueAfter lets the value that ended had interrupted hold again. It
// returns the row that holds now.
func (s *SQLiteStore) continueAfter(ctx context.Context, ended *Fact, next resumption, at, now time.Time) (string, error) {
	if next.factID == "" {
		return "", nil
	}
	holders, err := s.slotFacts(ctx, ended.OwnerID, ended.AgentID, ended.Category, ended.Key, StatusActive)
	if err != nil || slices.ContainsFunc(holders, func(f Fact) bool { return !isHistoricalInterval(f.ValidUntil, at) }) {
		return "", err
	}
	fact, until, found, err := s.findContinuation(ctx, next, at, nil)
	if err != nil || !found {
		return "", err
	}
	return s.continueFact(ctx, &fact, until, ended.ID, at, now)
}

// findContinuation looks for the value that holds again. Values that are over,
// replaced, rejected or forgotten by then, or about to be removed, are skipped
// for the one they had interrupted themselves.
func (s *SQLiteStore) findContinuation(ctx context.Context, next resumption, at time.Time, removed []string) (fact Fact, until *time.Time, found bool, err error) {
	seen := make(map[string]bool)
	for next.factID != "" && !seen[next.factID] {
		seen[next.factID] = true
		fact, found, err = s.GetFact(ctx, next.factID)
		if err != nil || !found {
			return Fact{}, nil, false, err
		}
		if fact.Status == StatusSuperseded && !isHistoricalInterval(next.until, at) && !slices.Contains(removed, fact.ID) {
			return fact, next.until, true, nil
		}
		if next, err = s.resumptionOf(ctx, fact.ID); err != nil {
			return Fact{}, nil, false, err
		}
	}
	return Fact{}, nil, false, nil
}

// returning lists the values that would hold again at once if the given ones
// were removed or stopped holding.
func (s *SQLiteStore) returning(ctx context.Context, facts []Fact, at time.Time) ([]Fact, error) {
	ids := make([]string, 0, len(facts))
	for i := range facts {
		ids = append(ids, facts[i].ID)
	}
	removed, err := s.statementIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	var out []Fact
	for i := range facts {
		if facts[i].Status != StatusActive {
			continue
		}
		next, err := s.resumptionOf(ctx, facts[i].ID)
		if err != nil {
			return nil, err
		}
		again, _, found, err := s.findContinuation(ctx, next, at, removed)
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, again)
		}
	}
	return out, nil
}

// continueFact copies a closed value into a new row that holds from at. The
// row keeps the time the value was first stated, because nobody stated it anew.
func (s *SQLiteStore) continueFact(ctx context.Context, fact *Fact, until *time.Time, endedID string, at, now time.Time) (string, error) {
	if err := s.retireTwin(ctx, fact, now); err != nil {
		return "", err
	}
	id, err := s.AllocateFactID(ctx, fact.OwnerID, fact.AgentID, fact.Category, fact.Key, fact.ValueDigest)
	if err != nil {
		return "", err
	}
	conn := sqlite.Conn(ctx, s.db)
	for _, step := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO profile_fact (
			id, owner_id, agent_id, category, fact_key, fact_value, value_digest, status, origin,
			owner_verified, confidence, confidence_policy_version, valid_from, valid_until, faded_at,
			created_at, updated_at, taint_source, sentence, sentence_lang, last_used_at, resumes_id, resumes_until
		) SELECT ?, owner_id, agent_id, category, fact_key, fact_value, value_digest, 'active', origin,
			owner_verified, confidence, confidence_policy_version, ?, ?, faded_at,
			created_at, ?, taint_source, sentence, sentence_lang, last_used_at, resumes_id, resumes_until
		FROM profile_fact WHERE id = ?`,
			[]any{id, sqlite.FormatTime(at.UTC()), nullProfileTime(until), sqlite.FormatTime(now.UTC()), fact.ID}},
		{`INSERT INTO profile_evidence (
			id, fact_id, source_event_id, source_doc_id, source_digest, extractor_provider, extractor_model,
			extractor_model_version, prompt_version, prompt_digest, observed_at
		) SELECT lower(hex(randomblob(16))), ?, source_event_id, source_doc_id, source_digest, extractor_provider, extractor_model,
			extractor_model_version, prompt_version, prompt_digest, observed_at
		FROM profile_evidence WHERE fact_id = ?`, []any{id, fact.ID}},
		{`INSERT INTO profile_fact_entity (fact_id, entity_id, role, created_at)
		SELECT ?, entity_id, role, created_at FROM profile_fact_entity WHERE fact_id = ?`, []any{id, fact.ID}},
		// Open questions are about what holds, not about what has ended.
		{`UPDATE profile_fact SET conflicts_with_id = ? WHERE conflicts_with_id = ? AND status = 'candidate'`, []any{id, endedID}},
	} {
		if _, err := conn.ExecContext(ctx, step.query, step.args...); err != nil {
			return "", sqlite.Classify(fmt.Errorf("continue an interrupted profile fact: %w", err))
		}
	}
	return id, nil
}

// finish closes a value whose end has come. It keeps its link, because what it
// interrupted may be forgotten for now and come back with an undo.
func (s *SQLiteStore) finish(ctx context.Context, fact *Fact, now time.Time) (string, error) {
	next, err := s.resumptionOf(ctx, fact.ID)
	if err != nil {
		return "", err
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE profile_fact SET status = 'expired', updated_at = ? WHERE id = ?`, sqlite.FormatTime(now.UTC()), fact.ID,
	); err != nil {
		return "", sqlite.Classify(fmt.Errorf("expire profile fact: %w", err))
	}
	return s.continueAfter(ctx, fact, next, *fact.ValidUntil, now)
}

// closeEnded expires the values among the given ones that are over, and returns
// the others. Until the sweep comes, reads skip them by date alone.
func (s *SQLiteStore) closeEnded(ctx context.Context, actives []Fact, now time.Time) ([]Fact, error) {
	holding := make([]Fact, 0, len(actives))
	for i := range actives {
		if !isHistoricalInterval(actives[i].ValidUntil, now) {
			holding = append(holding, actives[i])
			continue
		}
		if _, err := s.finish(ctx, &actives[i], now); err != nil {
			return nil, err
		}
	}
	return holding, nil
}

// withdrawn lists the values among the given ones that hold now and interrupt
// an earlier one. Call it before they are removed.
func (s *SQLiteStore) withdrawn(ctx context.Context, factIDs []string) ([]Fact, error) {
	var out []Fact
	for _, id := range factIDs {
		fact, found, err := s.GetFact(ctx, id)
		if err != nil {
			return nil, err
		}
		if found && fact.Status == StatusActive {
			out = append(out, fact)
		}
	}
	return out, nil
}

// continueWithdrawn lets earlier values hold again at once when the temporary
// ones were taken back. Those keep their links for an undo.
func (s *SQLiteStore) continueWithdrawn(ctx context.Context, facts []Fact, now time.Time) error {
	for i := range facts {
		next, err := s.resumptionOf(ctx, facts[i].ID)
		if err != nil {
			return err
		}
		if _, err := s.continueAfter(ctx, &facts[i], next, now, now); err != nil {
			return err
		}
	}
	return nil
}

// waitsBelow finds the link through which a stay would continue the statement
// of a fact. It returns the row that the link names.
func (s *SQLiteStore) waitsBelow(ctx context.Context, stay, fact *Fact) (linked string, found bool, err error) {
	rows, err := s.statement(ctx, fact.ID)
	if err != nil {
		return "", false, err
	}
	seen := make(map[string]bool)
	next, err := s.resumptionOf(ctx, stay.ID)
	for err == nil && next.factID != "" && !seen[next.factID] {
		seen[next.factID] = true
		if slices.ContainsFunc(rows, func(f Fact) bool { return f.ID == next.factID }) {
			return next.factID, true, nil
		}
		next, err = s.resumptionOf(ctx, next.factID)
	}
	return "", false, err
}

// giveWay closes a value that held again only because a stay was forgotten,
// now that the stay is back.
func (s *SQLiteStore) giveWay(ctx context.Context, holder, stay *Fact, now time.Time) error {
	linked, found, err := s.waitsBelow(ctx, stay, holder)
	if err != nil || !found {
		return err
	}
	return s.waitFor(ctx, holder, stay, linked, now)
}

// waitFor puts a value back below a stay. The owner may have given it another
// end in the time it held.
func (s *SQLiteStore) waitFor(ctx context.Context, fact, stay *Fact, linked string, now time.Time) error {
	if _, err := s.redateInterrupted(ctx, linked, fact.ValidUntil); err != nil {
		return err
	}
	end := fact.UpdatedAt
	if fact.Status == StatusActive {
		end = now
	}
	return s.SupersedeFact(ctx, fact.ID, stay.ID, end, now)
}

// bypass prepares rows for removal: whoever would continue one of them
// continues what that one had interrupted instead.
func (s *SQLiteStore) bypass(ctx context.Context, factIDs []string) error {
	for _, id := range factIDs {
		next, err := s.resumptionOf(ctx, id)
		if err != nil {
			return err
		}
		if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
			`UPDATE profile_fact SET resumes_id = ?, resumes_until = ? WHERE resumes_id = ?`,
			nullProfileText(next.factID), nullProfileTime(next.until), id,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("skip a removed profile fact: %w", err))
		}
	}
	return nil
}

// redateInterrupted records that the owner gave an interrupted value another
// end, and reports whether anything still waits to continue it.
func (s *SQLiteStore) redateInterrupted(ctx context.Context, factID string, until *time.Time) (bool, error) {
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE profile_fact SET resumes_until = ? WHERE resumes_id IN (SELECT o.id `+sameStatement+`)`, nullProfileTime(until), factID)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("record the end of an interrupted profile fact: %w", err))
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// undoRemoval brings back the rows that were forgotten together with one.
// What held then holds again, and the rest returns to history.
func (s *SQLiteStore) undoRemoval(ctx context.Context, fact *Fact, now time.Time) error {
	rows, err := s.statement(ctx, fact.ID)
	if err != nil {
		return err
	}
	for i := range rows {
		row := &rows[i]
		if row.ID == fact.ID || row.Status != StatusDeleted || !row.UpdatedAt.Equal(fact.UpdatedAt) {
			continue
		}
		if err := s.restoreRow(ctx, row, now); err != nil {
			return err
		}
	}
	return s.restoreRow(ctx, fact, now)
}

func (s *SQLiteStore) forgottenStatus(ctx context.Context, factID string) (string, error) {
	var status sql.NullString
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT forgotten_status FROM profile_fact WHERE id = ?`, factID).Scan(&status)
	if err != nil {
		return "", sqlite.Classify(fmt.Errorf("read what a forgotten profile fact was: %w", err))
	}
	return status.String, nil
}

func (s *SQLiteStore) setForgottenStatus(ctx context.Context, factID, status string) error {
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE profile_fact SET forgotten_status = ? WHERE id = ?`, nullProfileText(status), factID,
	); err != nil {
		return sqlite.Classify(fmt.Errorf("keep what a forgotten profile fact was: %w", err))
	}
	return nil
}

// statusBeforeRemoval tells what a forgotten row becomes again. A guess comes
// back as a question.
func (s *SQLiteStore) statusBeforeRemoval(ctx context.Context, fact *Fact) (string, error) {
	status, err := s.forgottenStatus(ctx, fact.ID)
	if err != nil {
		return "", err
	}
	if status == "" {
		status = likelyStatus(fact)
	}
	if !fact.OwnerVerified && (status == StatusActive || status == StatusScheduled) {
		status = StatusCandidate
	}
	return status, nil
}

// likelyStatus works it out for rows that were forgotten before the status was
// kept. Closed rows end before they are forgotten, and plans start afterwards.
func likelyStatus(fact *Fact) string {
	switch {
	case fact.ValidFrom != nil && fact.ValidUntil != nil && !fact.ValidFrom.Before(*fact.ValidUntil):
		return StatusSuperseded // A plan that was replaced before it started.
	case isHistoricalInterval(fact.ValidUntil, fact.UpdatedAt):
		if fact.SupersededByID != "" {
			return StatusSuperseded
		}
		return StatusExpired
	case startsLater(fact.ValidFrom, fact.UpdatedAt):
		return StatusScheduled
	default:
		return StatusActive
	}
}

func (s *SQLiteStore) restoreRow(ctx context.Context, fact *Fact, now time.Time) error {
	status, err := s.statusBeforeRemoval(ctx, fact)
	if err != nil {
		return err
	}
	if status == StatusActive && isHistoricalInterval(fact.ValidUntil, now) {
		status = StatusExpired // It would be over by now, and moves nothing.
	}
	if status == StatusActive {
		holders, err := s.slotFacts(ctx, fact.OwnerID, fact.AgentID, fact.Category, fact.Key, StatusActive)
		if err != nil {
			return err
		}
		for i := range holders {
			// The stay that interrupted this value may be back already.
			linked, found, err := s.waitsBelow(ctx, &holders[i], fact)
			if err != nil {
				return err
			}
			if found {
				if err := s.setForgottenStatus(ctx, fact.ID, ""); err != nil {
					return err
				}
				return s.waitFor(ctx, fact, &holders[i], linked, now)
			}
			if err := s.giveWay(ctx, &holders[i], fact, now); err != nil {
				return err
			}
		}
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE profile_fact SET status = ?, forgotten_status = NULL, updated_at = ? WHERE id = ?`, status, sqlite.FormatTime(now.UTC()), fact.ID,
	); err != nil {
		if isUniqueConstraint(err) {
			return fault.New(ErrorCodeProfileConflict, "a live fact with the same value already exists")
		}
		return sqlite.Classify(fmt.Errorf("restore deleted fact: %w", err))
	}
	return nil
}

// continueRestored lets a value that came back as history hold again if the
// stay that interrupted it was forgotten while it ran, or has ended since. The
// fact is as it was while forgotten: a stay that went before it did was settled
// at the time.
func (s *SQLiteStore) continueRestored(ctx context.Context, fact *Fact, now time.Time) error {
	var stays []Fact
	for _, status := range []string{StatusDeleted, StatusExpired} {
		rows, err := s.slotFacts(ctx, fact.OwnerID, fact.AgentID, fact.Category, fact.Key, status)
		if err != nil {
			return err
		}
		stays = append(stays, rows...)
	}
	for i := range stays {
		settled := stays[i].UpdatedAt
		if stays[i].Status == StatusExpired && stays[i].ValidUntil != nil {
			settled = *stays[i].ValidUntil
		}
		if settled.Before(fact.UpdatedAt) {
			continue
		}
		if _, waits, err := s.waitsBelow(ctx, &stays[i], fact); err != nil {
			return err
		} else if !waits {
			continue
		}
		if stays[i].Status == StatusDeleted {
			was, err := s.forgottenStatus(ctx, stays[i].ID)
			if err != nil {
				return err
			}
			if was != StatusActive {
				continue
			}
		}
		at := now
		if isHistoricalInterval(stays[i].ValidUntil, now) {
			at = *stays[i].ValidUntil
		}
		next, err := s.resumptionOf(ctx, stays[i].ID)
		if err != nil {
			return err
		}
		if at, err = s.stepAside(ctx, &stays[i], fact, next, at, now); err != nil {
			return err
		}
		if _, err := s.continueAfter(ctx, &stays[i], next, at, now); err != nil {
			return err
		}
	}
	return nil
}

// stepAside closes a value that holds only because the restored one, which
// comes before it, was missing when the stay ended. It returns the time from
// which the restored one holds.
func (s *SQLiteStore) stepAside(ctx context.Context, stay, restored *Fact, next resumption, at, now time.Time) (time.Time, error) {
	again, _, found, err := s.findContinuation(ctx, next, now, nil)
	if err != nil || !found {
		return at, err
	}
	rows, err := s.statement(ctx, restored.ID)
	if err != nil || !slices.ContainsFunc(rows, func(f Fact) bool { return f.ID == again.ID }) {
		return at, err
	}
	holders, err := s.slotFacts(ctx, stay.OwnerID, stay.AgentID, stay.Category, stay.Key, StatusActive)
	if err != nil {
		return at, err
	}
	for i := range holders {
		linked, found, err := s.waitsBelow(ctx, &again, &holders[i])
		if err != nil {
			return at, err
		}
		if found {
			at = now
			if err := s.waitFor(ctx, &holders[i], stay, linked, now); err != nil {
				return at, err
			}
		}
	}
	return at, nil
}

// change is a moment at which something else comes into force.
type change struct {
	fact Fact
	at   time.Time
	ends bool
}

// order settles what comes first in the same instant: a confirmed plan takes
// over directly, so nothing holds in between, while a guess has to face the
// value that holds after an end.
func (c *change) order() int {
	switch {
	case c.ends:
		return 1
	case c.fact.OwnerVerified:
		return 0
	default:
		return 2
	}
}

// before reports whether one change comes into force ahead of another.
func (c *change) before(other *change) bool {
	return cmp.Or(c.at.Compare(other.at), cmp.Compare(c.order(), other.order()),
		c.fact.CreatedAt.Compare(other.fact.CreatedAt), cmp.Compare(c.fact.ID, other.fact.ID)) < 0
}

// enqueue adds a change to a queue that is kept in order.
func enqueue(queue []*change, due *change) []*change {
	at, _ := slices.BinarySearchFunc(queue, due, func(a, b *change) int {
		if a.before(b) {
			return -1
		}
		return 1
	})
	return slices.Insert(queue, at, due)
}

// changeOf returns the change a fact is due for by now.
func changeOf(fact *Fact, now time.Time) (*change, bool) {
	switch {
	case fact.Status == StatusScheduled && fact.ValidFrom != nil && !fact.ValidFrom.After(now):
		return &change{fact: *fact, at: *fact.ValidFrom}, true
	case fact.Status == StatusActive && isHistoricalInterval(fact.ValidUntil, now):
		return &change{fact: *fact, at: *fact.ValidUntil, ends: true}, true
	}
	return nil, false
}

// dueChanges lists the plans that start and the temporary values that end by
// now. A value that ends without having interrupted another one changes nothing
// but itself: reads skip it and the expiry sweep closes it.
func (s *SQLiteStore) dueChanges(ctx context.Context, now time.Time) ([]*change, error) {
	var out []*change
	for _, where := range []string{
		`status = 'scheduled' AND strftime('%Y-%m-%dT%H:%M:%fZ', valid_from) <= strftime('%Y-%m-%dT%H:%M:%fZ', ?)`,
		`status = 'active' AND resumes_id IS NOT NULL AND strftime('%Y-%m-%dT%H:%M:%fZ', valid_until) <= strftime('%Y-%m-%dT%H:%M:%fZ', ?)`,
	} {
		facts, err := s.selectFacts(ctx, where, sqlite.FormatTime(now.UTC()))
		if err != nil {
			return nil, err
		}
		for i := range facts {
			if due, ok := changeOf(&facts[i], now); ok {
				out = enqueue(out, due)
			}
		}
	}
	return out, nil
}

// settle brings every due change into force in the order in which they came
// due, and returns the values that ended.
func (s *SQLiteStore) settle(ctx context.Context, now time.Time) ([]Fact, error) {
	queue, err := s.dueChanges(ctx, now)
	if err != nil {
		return nil, err
	}
	var ended []Fact
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		// An earlier change may have closed it already.
		fact, found, err := s.GetFact(ctx, next.fact.ID)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		if next, found = changeOf(&fact, now); !found {
			continue
		}
		holder := fact.ID
		// One change that cannot be stored must not hold up everything else.
		err = sqlite.RunInSavepoint(ctx, s.db, func(ctx context.Context) error {
			if !next.ends {
				return s.activate(ctx, &fact, now)
			}
			var err error
			holder, err = s.finish(ctx, &fact, now)
			return err
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil, err
			}
			s.logActivation(ctx, fact.ID, err)
			continue
		}
		if next.ends {
			fact.Status, fact.UpdatedAt = StatusExpired, now
			ended = append(ended, fact)
		}
		if holder == "" {
			continue
		}
		if fact, found, err = s.GetFact(ctx, holder); err != nil {
			return nil, err
		}
		if found {
			if due, ok := changeOf(&fact, now); ok {
				queue = enqueue(queue, due)
			}
		}
	}
	return ended, nil
}

// holder is a value that holds at some point of an outlook. What it interrupts
// is either another one in the outlook or a stored link.
type holder struct {
	fact   Fact
	behind *holder
	until  *time.Time
	stored bool
}

// outlook works out what will hold at a later time without storing anything,
// the way settle will decide it. It returns the active and scheduled facts
// that will have given way, and the earlier values that will hold again.
func (s *SQLiteStore) outlook(ctx context.Context, actives, plans []Fact, at time.Time) (gone map[string]bool, back map[string]Fact, err error) {
	type subject struct{ agent, category, key string }
	current, queue := make(map[subject][]*holder), make(map[subject][]*change)
	for _, facts := range [][]Fact{actives, plans} {
		for i := range facts {
			f := &facts[i]
			of := subject{f.NormalizedAgentID(), f.Category, cmp.Or(normalizeFactKey(f.Key), f.Key)}
			if f.Status == StatusActive {
				current[of] = append(current[of], &holder{fact: *f, stored: true})
			}
			if due, ok := changeOf(f, at); ok {
				queue[of] = enqueue(queue[of], due)
			}
		}
	}
	gone, back = make(map[string]bool), make(map[string]Fact)
	for of, due := range queue {
		holds := current[of]
		for len(due) > 0 {
			next := due[0]
			due = due[1:]
			var came *holder
			if next.ends {
				i := slices.IndexFunc(holds, func(h *holder) bool { return h.fact.ID == next.fact.ID })
				if i < 0 {
					continue
				}
				over := holds[i]
				holds = slices.Delete(slices.Clone(holds), i, i+1)
				gone[over.fact.ID] = true
				delete(back, over.fact.ID)
				if len(holds) > 0 {
					continue
				}
				again, found, err := s.holderAfter(ctx, over, next.at)
				if err != nil {
					return nil, nil, err
				}
				if found {
					came = &again
					back[came.fact.ID] = came.fact
				}
			} else {
				plan := next.fact
				if !plan.OwnerVerified && slices.ContainsFunc(holds, func(h *holder) bool { return h.fact.OwnerVerified && h.fact.ValidAt(next.at) }) {
					gone[plan.ID] = true
					continue
				}
				plan.Status = StatusActive
				came = &holder{fact: plan}
				if plan.ValidUntil != nil && len(holds) > 0 {
					came.behind, came.until = holds[0], holds[0].fact.ValidUntil
				}
				for _, h := range holds {
					gone[h.fact.ID] = true
					delete(back, h.fact.ID)
				}
			}
			holds = nil
			if came != nil {
				delete(gone, came.fact.ID)
				holds = []*holder{came}
				if ends, ok := changeOf(&came.fact, at); ok {
					due = enqueue(due, ends)
				}
			}
		}
	}
	return gone, back, nil
}

// behind returns what a value in the outlook interrupts.
func (s *SQLiteStore) behind(ctx context.Context, over *holder) (next *holder, until *time.Time, err error) {
	if !over.stored {
		return over.behind, over.until, nil
	}
	link, err := s.resumptionOf(ctx, over.fact.ID)
	if err != nil || link.factID == "" {
		return nil, nil, err
	}
	fact, found, err := s.GetFact(ctx, link.factID)
	if err != nil || !found {
		return nil, nil, err
	}
	return &holder{fact: fact, stored: true}, link.until, nil
}

// holderAfter is findContinuation for the outlook.
func (s *SQLiteStore) holderAfter(ctx context.Context, over *holder, at time.Time) (again holder, found bool, err error) {
	seen := make(map[string]bool)
	for !seen[over.fact.ID] {
		seen[over.fact.ID] = true
		next, until, err := s.behind(ctx, over)
		if err != nil || next == nil {
			return holder{}, false, err
		}
		// A value closed before the outlook began may have been rejected or
		// forgotten since. One that it closes itself cannot have been.
		closed := next.stored && next.fact.Status != StatusActive
		if !isHistoricalInterval(until, at) && (!closed || next.fact.Status == StatusSuperseded) {
			again = *next
			again.fact.Status, again.fact.SupersededByID = StatusActive, ""
			again.fact.ValidFrom, again.fact.ValidUntil = &at, until
			return again, true, nil
		}
		over = next
	}
	return holder{}, false, nil
}
