package profile

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

// A value with an end only interrupts the one before it. It carries what holds
// again afterwards, and until when, so the interrupted row stays plain history.
// When the end comes the earlier value continues in a row of its own, with the
// same evidence, links and confirmation. A value without an end replaces the
// earlier one for good and carries nothing.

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
// end, it remembers the closed value.
func (s *SQLiteStore) takeOver(ctx context.Context, old *Fact, newID string, newUntil *time.Time, at, now time.Time) error {
	if newUntil != nil && newUntil.After(at) && old.Status == StatusActive {
		if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
			`UPDATE profile_fact SET resumes_id = ?, resumes_until = ? WHERE id = ? AND resumes_id IS NULL`,
			old.ID, nullProfileTime(old.ValidUntil), newID,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("record what a profile fact interrupts: %w", err))
		}
	}
	return s.SupersedeFact(ctx, old.ID, newID, at, now)
}

// forgottenSince reports whether the owner has forgotten a value after it was
// interrupted.
func (s *SQLiteStore) forgottenSince(ctx context.Context, fact *Fact) (bool, error) {
	links, err := s.ListFactEntities(ctx, fact.ID)
	if err != nil {
		return false, err
	}
	names := make([]string, 0, len(links))
	for i := range links {
		names = append(names, links[i].CanonicalName)
	}
	return s.IsTombstoned(ctx, fact.OwnerID, fact.AgentID, fact.Category, fact.Key, fact.Value, fact.ValueDigest, names, fact.UpdatedAt)
}

// continueAfter lets the value that ended had interrupted hold again. Values
// that are over, replaced, rejected or forgotten by then are skipped for the
// one they had interrupted themselves. It returns the row that holds now.
func (s *SQLiteStore) continueAfter(ctx context.Context, ended *Fact, next resumption, at, now time.Time) (string, error) {
	if next.factID == "" {
		return "", nil
	}
	holders, err := s.slotFacts(ctx, ended.OwnerID, ended.AgentID, ended.Category, ended.Key, StatusActive)
	if err != nil || slices.ContainsFunc(holders, func(f Fact) bool { return !isHistoricalInterval(f.ValidUntil, at) }) {
		return "", err
	}
	seen := make(map[string]bool)
	for next.factID != "" && !seen[next.factID] {
		seen[next.factID] = true
		fact, found, err := s.GetFact(ctx, next.factID)
		if err != nil || !found || fact.OwnerID != ended.OwnerID {
			return "", err
		}
		if fact.Status == StatusSuperseded && !isHistoricalInterval(next.until, at) {
			forgotten, err := s.forgottenSince(ctx, &fact)
			if err != nil {
				return "", err
			}
			if !forgotten {
				return s.continueFact(ctx, &fact, next.until, ended.ID, at, now)
			}
		}
		if next, err = s.resumptionOf(ctx, fact.ID); err != nil {
			return "", err
		}
	}
	return "", nil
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

// finish closes a value whose end has come.
func (s *SQLiteStore) finish(ctx context.Context, fact *Fact, now time.Time) (string, error) {
	next, err := s.resumptionOf(ctx, fact.ID)
	if err != nil {
		return "", err
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE profile_fact SET status = 'expired', updated_at = ?, resumes_id = NULL, resumes_until = NULL WHERE id = ?`,
		sqlite.FormatTime(now.UTC()), fact.ID,
	); err != nil {
		return "", sqlite.Classify(fmt.Errorf("expire profile fact: %w", err))
	}
	return s.continueAfter(ctx, fact, next, *fact.ValidUntil, now)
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
// ones were taken back. Each keeps a link to its continuation for an undo.
func (s *SQLiteStore) continueWithdrawn(ctx context.Context, facts []Fact, now time.Time) error {
	for i := range facts {
		next, err := s.resumptionOf(ctx, facts[i].ID)
		if err != nil {
			return err
		}
		if next.factID == "" {
			continue
		}
		id, err := s.continueAfter(ctx, &facts[i], next, now, now)
		if err != nil {
			return err
		}
		if err := s.setResumption(ctx, facts[i].ID, resumption{factID: id}); err != nil {
			return err
		}
	}
	return nil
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

// redateInterrupted records that the owner gave a closed value another end.
func (s *SQLiteStore) redateInterrupted(ctx context.Context, factID string, until *time.Time) error {
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE profile_fact SET resumes_until = ? WHERE resumes_id = ?`, nullProfileTime(until), factID,
	); err != nil {
		return sqlite.Classify(fmt.Errorf("record the end of an interrupted profile fact: %w", err))
	}
	return nil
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

// takeFirst removes the change that came due first from the queue.
func takeFirst(queue []change) (first change, rest []change) {
	at := 0
	for i := range queue {
		a, b := &queue[i], &queue[at]
		if cmp.Or(a.at.Compare(b.at), cmp.Compare(a.order(), b.order()),
			a.fact.CreatedAt.Compare(b.fact.CreatedAt), cmp.Compare(a.fact.ID, b.fact.ID)) < 0 {
			at = i
		}
	}
	return queue[at], slices.Delete(slices.Clone(queue), at, at+1)
}

// changeOf returns the change a fact is due for by now.
func changeOf(fact *Fact, now time.Time) (change, bool) {
	switch {
	case fact.Status == StatusScheduled && fact.ValidFrom != nil && !fact.ValidFrom.After(now):
		return change{fact: *fact, at: *fact.ValidFrom}, true
	case fact.Status == StatusActive && isHistoricalInterval(fact.ValidUntil, now):
		return change{fact: *fact, at: *fact.ValidUntil, ends: true}, true
	}
	return change{}, false
}

// dueChanges lists the plans that start and the temporary values that end by
// now. A value that ends without having interrupted another one changes nothing
// but itself: reads skip it and the expiry sweep closes it.
func (s *SQLiteStore) dueChanges(ctx context.Context, now time.Time) ([]change, error) {
	var out []change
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
				out = append(out, due)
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
		var next change
		next, queue = takeFirst(queue)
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
				queue = append(queue, due)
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
	current, queue := make(map[subject][]*holder), make(map[subject][]change)
	for _, facts := range [][]Fact{actives, plans} {
		for i := range facts {
			f := &facts[i]
			of := subject{f.NormalizedAgentID(), f.Category, cmp.Or(normalizeFactKey(f.Key), f.Key)}
			if f.Status == StatusActive {
				current[of] = append(current[of], &holder{fact: *f, stored: true})
			}
			if due, ok := changeOf(f, at); ok {
				queue[of] = append(queue[of], due)
			}
		}
	}
	gone, back = make(map[string]bool), make(map[string]Fact)
	for of, due := range queue {
		holds := current[of]
		for len(due) > 0 {
			var next change
			next, due = takeFirst(due)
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
					due = append(due, ends)
				}
			}
		}
	}
	return gone, back, nil
}

func (s *SQLiteStore) holderAfter(ctx context.Context, over *holder, at time.Time) (again holder, found bool, err error) {
	seen := make(map[string]bool)
	for over != nil && !seen[over.fact.ID] {
		seen[over.fact.ID] = true
		next, until := over.behind, over.until
		if over.stored {
			link, err := s.resumptionOf(ctx, over.fact.ID)
			if err != nil || link.factID == "" {
				return holder{}, false, err
			}
			fact, found, err := s.GetFact(ctx, link.factID)
			if err != nil || !found {
				return holder{}, false, err
			}
			next, until = &holder{fact: fact, stored: true}, link.until
		}
		if next == nil {
			return holder{}, false, nil
		}
		// A value closed before the outlook began may have been rejected or
		// forgotten since. One that it closes itself cannot have been.
		may := !isHistoricalInterval(until, at)
		if may && over.stored {
			forgotten, err := s.forgottenSince(ctx, &next.fact)
			if err != nil {
				return holder{}, false, err
			}
			may = next.fact.Status == StatusSuperseded && !forgotten
		}
		if may {
			again = *next
			again.fact.Status, again.fact.SupersededByID = StatusActive, ""
			again.fact.ValidFrom, again.fact.ValidUntil = &at, until
			return again, true, nil
		}
		over = next
	}
	return holder{}, false, nil
}
