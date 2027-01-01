package profile

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

// A value that takes effect later waits as StatusScheduled, apart from the
// active one. Each start date stands on its own: a new plan replaces only one
// with the same start or the same value, and stating a value for now leaves
// later plans in place. ActivateDue is the only place where a plan turns into
// the active value, so a subject never has two of them.

// maxSubjectFacts is the most rows one listing may return.
const maxSubjectFacts = 10000

func startsLater(validFrom *time.Time, now time.Time) bool {
	return validFrom != nil && validFrom.After(now)
}

// statusFor is the status of an accepted value with the given dates.
func statusFor(validFrom, validUntil *time.Time, now time.Time) string {
	switch {
	case isHistoricalInterval(validUntil, now):
		return StatusExpired
	case startsLater(validFrom, now):
		return StatusScheduled
	default:
		return StatusActive
	}
}

func sameSubject(key, other string) bool {
	if key == other {
		return true
	}
	norm := normalizeFactKey(key)
	return norm != "" && norm == normalizeFactKey(other)
}

// slotFacts lists the facts of one subject in the given status, scheduled ones
// by start date. Keys are compared in Go because spelling varies, so the first
// query reads only them.
func (s *SQLiteStore) slotFacts(ctx context.Context, ownerID, agentID, category, key, status string) ([]Fact, error) {
	ids, err := s.slotFactIDs(ctx, ownerID, agentID, category, key, status)
	if err != nil {
		return nil, err
	}
	facts := make([]Fact, 0, len(ids))
	for _, id := range ids {
		fact, found, err := s.GetFact(ctx, id)
		if err != nil {
			return nil, err
		}
		if found {
			facts = append(facts, fact)
		}
	}
	if status == StatusScheduled {
		slices.SortStableFunc(facts, func(a, b Fact) int { return a.ValidFrom.Compare(*b.ValidFrom) })
	}
	return facts, nil
}

func (s *SQLiteStore) slotFactIDs(ctx context.Context, ownerID, agentID, category, key, status string) ([]string, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id, fact_key FROM profile_fact
		WHERE owner_id = ? AND agent_id = ? AND status = ? AND category = ?
		ORDER BY confidence DESC, id`,
		ownerID, normalizeAgentID(agentID), status, category,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list facts of a subject: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id, stored string
		if err := rows.Scan(&id, &stored); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan fact of a subject: %w", err))
		}
		if sameSubject(stored, key) {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list facts of a subject: %w", err))
	}
	return ids, nil
}

// NextPlan returns the value that is due to replace a fact next, if any. A
// guess is not due to replace what the owner confirmed.
func (s *SQLiteStore) NextPlan(ctx context.Context, fact *Fact) (plan Fact, found bool, err error) {
	plans, err := s.slotFacts(ctx, fact.OwnerID, fact.AgentID, fact.Category, fact.Key, StatusScheduled)
	if err != nil {
		return Fact{}, false, err
	}
	for i := range plans {
		if plans[i].OwnerVerified || !fact.OwnerVerified {
			return plans[i], true, nil
		}
	}
	return Fact{}, false, nil
}

func (s *SQLiteStore) duePlans(ctx context.Context, now time.Time) ([]Fact, error) {
	return s.selectFacts(ctx, `status = 'scheduled'
		AND strftime('%Y-%m-%dT%H:%M:%fZ', valid_from) <= strftime('%Y-%m-%dT%H:%M:%fZ', ?)
		ORDER BY strftime('%Y-%m-%dT%H:%M:%fZ', valid_from), created_at, id`, sqlite.FormatTime(now.UTC()))
}

func (s *SQLiteStore) selectFacts(ctx context.Context, where string, args ...any) ([]Fact, error) {
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `SELECT `+selectProfileFactColumns+` FROM profile_fact WHERE `+where, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("select profile facts: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []Fact
	for rows.Next() {
		fact, err := scanProfileFact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, fact)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("select profile facts: %w", err))
	}
	return out, nil
}

// ActivateDue puts every plan whose start has come into force and closes the
// value it replaces at that start. Every path that reads or changes facts
// calls it first, so nobody has to wait for a background pass.
func (s *SQLiteStore) ActivateDue(ctx context.Context, now time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if now.IsZero() {
		return fault.New(ErrorCodeInvalidArgument, "timestamp must not be zero")
	}
	due, err := s.duePlans(ctx, now)
	if err != nil || len(due) == 0 {
		return err
	}
	apply := func(ctx context.Context) error {
		// Read again: another caller may have been here in the meantime.
		due, err := s.duePlans(ctx, now)
		if err != nil {
			return err
		}
		for i := range due {
			// One plan that cannot be stored must not hold up everything else.
			err := sqlite.RunInSavepoint(ctx, s.db, func(ctx context.Context) error {
				return s.activate(ctx, &due[i], now)
			})
			if err != nil {
				if ctx.Err() != nil {
					return err
				}
				s.logActivation(ctx, due[i].ID, err)
			}
		}
		return nil
	}
	if sqlite.InTx(ctx, s.db) {
		return sqlite.RunInSavepoint(ctx, s.db, apply)
	}
	return sqlite.RunInImmediateTx(ctx, s.db, apply)
}

// activateBeforeRead keeps a read working when the write fails: the value from
// before the change is better than none.
func (s *SQLiteStore) activateBeforeRead(ctx context.Context, now time.Time) {
	if err := s.ActivateDue(ctx, now); err != nil && ctx.Err() == nil {
		s.logActivation(ctx, "", err)
	}
}

func (s *SQLiteStore) logActivation(ctx context.Context, factID string, err error) {
	if s.logger != nil {
		s.logger.WarnContext(ctx, "planned profile fact not put into force", "component", "profile", "fact_id", factID, "error", err)
	}
}

func (s *SQLiteStore) activate(ctx context.Context, plan *Fact, now time.Time) error {
	actives, err := s.slotFacts(ctx, plan.OwnerID, plan.AgentID, plan.Category, plan.Key, StatusActive)
	if err != nil {
		return err
	}
	start := *plan.ValidFrom
	for i := range actives {
		// Only a restored or imported plan can meet a value that was stated
		// after its start. The later statement stands.
		if actives[i].CreatedAt.After(start) {
			return s.SupersedeFact(ctx, plan.ID, actives[i].ID, start, now)
		}
	}
	if err := s.retireTwin(ctx, plan, now); err != nil {
		return err
	}
	plan.UpdatedAt = now.UTC()
	if !plan.OwnerVerified {
		for i := range actives {
			if !actives[i].OwnerVerified || !actives[i].ValidAt(start) {
				continue
			}
			if actives[i].ValueDigest == plan.ValueDigest {
				return s.SupersedeFact(ctx, plan.ID, actives[i].ID, start, now)
			}
			return s.askAbout(ctx, plan, &actives[i], now)
		}
	}
	for i := range actives {
		end := start
		if actives[i].ValidUntil != nil && actives[i].ValidUntil.Before(end) {
			end = *actives[i].ValidUntil
		}
		if err := s.SupersedeFact(ctx, actives[i].ID, plan.ID, end, now); err != nil {
			return err
		}
	}
	plan.Status = statusFor(plan.ValidFrom, plan.ValidUntil, now)
	return s.UpdateFact(ctx, plan)
}

// retireTwin drops a suggestion of exactly the value that is about to hold.
func (s *SQLiteStore) retireTwin(ctx context.Context, fact *Fact, now time.Time) error {
	twin, found, err := s.FindLiveByTuple(ctx, fact.OwnerID, fact.AgentID, fact.Category, fact.Key, fact.ValueDigest)
	if err != nil || !found || twin.ID == fact.ID || twin.Status != StatusCandidate {
		return err
	}
	return s.SetState(ctx, twin.ID, StatusRejected, fact.ID, twin.Confidence, twin.OwnerVerified, now)
}

// askAbout turns a guess whose date has come into a question, because it
// contradicts what the owner confirmed. The time to answer starts now.
func (s *SQLiteStore) askAbout(ctx context.Context, plan, holder *Fact, now time.Time) error {
	plan.Status = StatusCandidate
	plan.ConflictsWithID = holder.ID
	if err := s.UpdateFact(ctx, plan); err != nil {
		return err
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE profile_fact SET created_at = ? WHERE id = ?`, sqlite.FormatTime(now.UTC()), plan.ID,
	); err != nil {
		return sqlite.Classify(fmt.Errorf("restart review time of a profile fact: %w", err))
	}
	return nil
}

// replacedBy reports whether a new plan takes the place of an older one.
func replacedBy(old *Fact, valueDigest string, validFrom time.Time) bool {
	return old.ValueDigest == valueDigest || old.ValidFrom.Equal(validFrom)
}

// makeRoom drops the plans a new one takes the place of. They never took
// effect, so they are closed at their own start.
func (s *SQLiteStore) makeRoom(ctx context.Context, plan *Fact, validFrom, now time.Time) error {
	plans, err := s.slotFacts(ctx, plan.OwnerID, plan.AgentID, plan.Category, plan.Key, StatusScheduled)
	if err != nil {
		return err
	}
	for i := range plans {
		if plans[i].ID == plan.ID || !replacedBy(&plans[i], plan.ValueDigest, validFrom) {
			continue
		}
		if err := s.SupersedeFact(ctx, plans[i].ID, plan.ID, *plans[i].ValidFrom, now); err != nil {
			return err
		}
	}
	return nil
}

// ActivateDue puts plans whose start has come into force.
func (s *Service) ActivateDue(ctx context.Context, now time.Time) error {
	if s.store == nil {
		return nil
	}
	return s.store.ActivateDue(ctx, now)
}

// Plans lists the values waiting for their start in one subject, by date.
func (s *Service) Plans(ctx context.Context, ownerID, agentID, category, key string) ([]Fact, error) {
	if s.store == nil {
		return nil, nil
	}
	return s.store.slotFacts(ctx, ownerID, agentID, category, key, StatusScheduled)
}

// schedule stores an owner's value that starts later. It runs inside the
// transaction of SetTemporalFact.
func (s *Service) schedule(ctx context.Context, input *SetFactInput, origin string, entities []EntityLinkInput, now time.Time) (Fact, error) {
	agentID := normalizeAgentID(input.AgentID)
	digest := ValueDigest(input.Value)
	plan, found, err := s.store.findScheduled(ctx, input.OwnerID, agentID, input.Category, input.Key, digest)
	if err != nil {
		return Fact{}, err
	}
	if !found {
		// Something Aura noticed earlier keeps its evidence.
		plan, found, err = s.store.FindLiveByTuple(ctx, input.OwnerID, agentID, input.Category, input.Key, digest)
		if err != nil {
			return Fact{}, err
		}
		found = found && plan.Status == StatusCandidate
	}
	if !found {
		id, err := s.store.AllocateFactID(ctx, input.OwnerID, agentID, input.Category, input.Key, digest)
		if err != nil {
			return Fact{}, err
		}
		plan = Fact{
			ID: id, OwnerID: input.OwnerID, AgentID: agentID,
			Category: input.Category, Key: input.Key, Value: input.Value, ValueDigest: digest,
			Status: StatusScheduled, Origin: origin, OwnerVerified: true,
			Confidence: 1.0, ConfidencePolicy: ConfidencePolicyV1,
			ValidFrom: input.ValidFrom, ValidUntil: input.ValidUntil,
			Sentence: input.Sentence, SentenceLang: input.SentenceLang,
			CreatedAt: now, UpdatedAt: now,
		}
		if _, err := s.registry.InsertCandidate(ctx, &plan, nil, 0); err != nil {
			return Fact{}, err
		}
	} else {
		if err := s.store.PromoteTemporal(ctx, plan.ID, plan.Origin, input.ValidFrom, true, input.ValidUntil, true, now); err != nil {
			return Fact{}, err
		}
		if strings.TrimSpace(input.Sentence) != "" {
			if err := s.store.SetFactSentence(ctx, plan.ID, input.Sentence, input.SentenceLang); err != nil {
				return Fact{}, err
			}
		}
	}
	if err := s.store.makeRoom(ctx, &plan, *input.ValidFrom, now); err != nil {
		return Fact{}, err
	}
	if len(entities) > 0 {
		if _, err := s.store.LinkFactEntities(ctx, plan.ID, input.OwnerID, agentID, entities, "", now); err != nil {
			return Fact{}, err
		}
	}
	stored, err := s.mustGet(ctx, plan.ID)
	if err != nil {
		return Fact{}, err
	}
	if err := s.recordAction(ctx, input.OwnerID, stored.ID, "set", &stored, now); err != nil {
		return Fact{}, err
	}
	return stored, nil
}

// consumePlan drops the next plan once its value already holds.
func (s *Service) consumePlan(ctx context.Context, holder *Fact, now time.Time) error {
	if s.store == nil {
		return nil
	}
	next, found, err := s.store.NextPlan(ctx, holder)
	if err != nil || !found || next.ValueDigest != holder.ValueDigest {
		return err
	}
	return s.store.SupersedeFact(ctx, next.ID, holder.ID, *next.ValidFrom, now)
}

func (s *SQLiteStore) findScheduled(ctx context.Context, ownerID, agentID, category, key, valueDigest string) (fact Fact, found bool, err error) {
	plans, err := s.slotFacts(ctx, ownerID, agentID, category, key, StatusScheduled)
	if err != nil {
		return Fact{}, false, err
	}
	for i := range plans {
		if plans[i].Key == key && plans[i].ValueDigest == valueDigest {
			return plans[i], true, nil
		}
	}
	return Fact{}, false, nil
}

// replacedAt works out which of the active and scheduled facts will have given
// way by a later time, the way ActivateDue will decide it.
func replacedAt(actives, plans []Fact, at time.Time) map[string]bool {
	type subject struct{ agent, category, key string }
	subjectOf := func(f *Fact) subject {
		return subject{f.NormalizedAgentID(), f.Category, cmp.Or(normalizeFactKey(f.Key), f.Key)}
	}
	current := make(map[subject][]*Fact)
	for i := range actives {
		current[subjectOf(&actives[i])] = append(current[subjectOf(&actives[i])], &actives[i])
	}
	gone := make(map[string]bool)
	slices.SortStableFunc(plans, func(a, b Fact) int { return a.ValidFrom.Compare(*b.ValidFrom) })
	for i := range plans {
		plan := &plans[i]
		if plan.ValidFrom.After(at) {
			break
		}
		of := subjectOf(plan)
		if !plan.OwnerVerified && slices.ContainsFunc(current[of], func(f *Fact) bool { return f.OwnerVerified && f.ValidAt(*plan.ValidFrom) }) {
			gone[plan.ID] = true
			continue
		}
		for _, holder := range current[of] {
			gone[holder.ID] = true
		}
		current[of] = []*Fact{plan}
	}
	return gone
}

// reopenBehind gives the values that were closed early for a plan their place
// back. Archives from before plans had a status of their own hold such rows.
func (s *SQLiteStore) reopenBehind(ctx context.Context, plan *Fact, now time.Time) error {
	closed, err := s.selectFacts(ctx, `superseded_by_id = ? AND status = 'superseded' ORDER BY updated_at DESC, id`, plan.ID)
	if err != nil {
		return err
	}
	for i := range closed {
		fact := &closed[i]
		if fact.ValidUntil == nil || !fact.ValidUntil.After(now) {
			continue
		}
		if fact.ValidFrom != nil && !fact.ValidFrom.Before(*fact.ValidUntil) {
			// A plan that was replaced before it started. What it had closed
			// now waits for the plan that took its place.
			if err := s.reopenBehind(ctx, fact, now); err != nil {
				return err
			}
			continue
		}
		status := statusFor(fact.ValidFrom, nil, now)
		if status == StatusActive {
			holders, err := s.slotFacts(ctx, fact.OwnerID, fact.AgentID, fact.Category, fact.Key, StatusActive)
			if err != nil {
				return err
			}
			if len(holders) > 0 {
				continue
			}
		}
		fact.Status, fact.ValidUntil, fact.SupersededByID = status, nil, ""
		if err := s.UpdateFact(ctx, fact); err != nil {
			if fault.HasCode(err, ErrorCodeProfileConflict) {
				continue
			}
			return err
		}
		if status == StatusScheduled {
			if err := s.reopenBehind(ctx, fact, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// reopenLinked follows plans that replaced each other to the one that still
// stands, whatever order an archive links its rows in.
func (s *SQLiteStore) reopenLinked(ctx context.Context, ownerID, factID string, now time.Time) error {
	seen := make(map[string]bool)
	for factID != "" && !seen[factID] {
		seen[factID] = true
		fact, found, err := s.GetFact(ctx, factID)
		if err != nil {
			return err
		}
		if !found || fact.OwnerID != ownerID || !startsLater(fact.ValidFrom, now) {
			return nil
		}
		if fact.Status == StatusScheduled {
			return s.reopenBehind(ctx, &fact, now)
		}
		factID = fact.SupersededByID
	}
	return nil
}
