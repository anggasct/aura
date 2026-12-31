package archive

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/secret"
)

// Selection narrows an export to what the owner chose to hand to somebody else.
// Such an export is always readable, leaves out the deletion history, and has
// secrets blanked instead of refusing to export.
type Selection struct {
	Sessions map[string]bool
	Goals    map[string]bool
	// Memory covers memory documents and profile facts. What was noted or
	// learned only from chats that are not chosen stays behind with them.
	// Playbooks do not say which chat they came from, so they never go.
	Memory bool
	// Extra adds record streams this package does not own, keyed by file name.
	Extra map[string][]json.RawMessage
}

type exportRecords struct {
	sessions        []SessionRecord
	events          []EventRecord
	memoryDocs      []MemoryDocumentRecord
	profileFacts    []ProfileFactRecord
	profileEvidence []ProfileEvidenceRecord
	profileForgets  []ProfileForgetTombstoneRecord
	goals           []GoalRecord
	goalEnvelopes   []GoalEnvelopeRecord
	goalPlans       []GoalPlanRecord
	playbooks       []PlaybookRecord
	tombstones      []Tombstone
	artifacts       []ArtifactRecord
}

func (s *Service) applySelection(ctx context.Context, sel *Selection, r *exportRecords) error {
	dropped := func(id string) bool { return !sel.Sessions[id] }
	r.sessions = slices.DeleteFunc(r.sessions, func(v SessionRecord) bool { return dropped(v.ID) })
	for i := range r.sessions {
		r.sessions[i].Forks = slices.DeleteFunc(r.sessions[i].Forks, func(f SessionForkRecord) bool {
			return dropped(f.SourceSessionID) || dropped(f.ChildSessionID)
		})
	}
	r.events = slices.DeleteFunc(r.events, func(v EventRecord) bool { return dropped(v.SessionID) })

	r.goals = slices.DeleteFunc(r.goals, func(v GoalRecord) bool { return !sel.Goals[v.ID] })
	r.goalEnvelopes = slices.DeleteFunc(r.goalEnvelopes, func(v GoalEnvelopeRecord) bool { return !sel.Goals[v.GoalID] })
	r.goalPlans = slices.DeleteFunc(r.goalPlans, func(v GoalPlanRecord) bool { return !sel.Goals[v.GoalID] })

	if !sel.Memory {
		r.memoryDocs, r.profileFacts, r.profileEvidence = nil, nil, nil
	}
	r.playbooks = nil
	r.memoryDocs = slices.DeleteFunc(r.memoryDocs, func(v MemoryDocumentRecord) bool {
		return v.SessionID != "" && dropped(v.SessionID)
	})
	r.selectProfile(s.now().UTC())
	// What the owner asked to forget is nobody else's to read.
	r.profileForgets, r.tombstones = nil, nil

	kept := r.artifacts[:0]
	for i := range r.artifacts {
		art := r.artifacts[i]
		if dropped(art.SessionID) {
			continue
		}
		if isTextMediaType(art.MediaType) {
			blob, err := s.artifacts.ReadBlob(ctx, art.BlobDigest)
			if err != nil {
				return err
			}
			if _, matched := secret.MatchSensitive(string(blob), s.secrets); matched {
				continue
			}
		}
		kept = append(kept, art)
	}
	r.artifacts = kept

	for _, redact := range []func() error{
		func() error { return redactRecords(r.sessions, s.secrets) },
		func() error { return redactRecords(r.events, s.secrets) },
		func() error { return redactRecords(r.memoryDocs, s.secrets) },
		func() error { return redactRecords(r.profileFacts, s.secrets) },
		func() error { return redactRecords(r.profileEvidence, s.secrets) },
		func() error { return redactRecords(r.goals, s.secrets) },
		func() error { return redactRecords(r.goalEnvelopes, s.secrets) },
		func() error { return redactRecords(r.goalPlans, s.secrets) },
		func() error { return redactRecords(r.playbooks, s.secrets) },
		func() error { return redactRecords(r.artifacts, s.secrets) },
	} {
		if err := redact(); err != nil {
			return err
		}
	}
	return nil
}

// selectProfile keeps what Aura holds as true, not guesses and nothing the
// owner rejected or removed. What the owner told it to remember always goes.
// Anything else goes if a chosen chat taught it. It runs after events and
// documents are narrowed.
func (r *exportRecords) selectProfile(now time.Time) {
	chosen := make(map[string]bool, len(r.events)+len(r.memoryDocs))
	for i := range r.events {
		chosen[r.events[i].ID] = true
	}
	for i := range r.memoryDocs {
		chosen[r.memoryDocs[i].ID] = true
	}
	fromChosen := func(e *ProfileEvidenceRecord) bool {
		return (e.SourceEventID != nil && chosen[*e.SourceEventID]) || (e.SourceDocID != nil && chosen[*e.SourceDocID])
	}
	sourced, kept := map[string]bool{}, map[string]bool{}
	for i := range r.profileEvidence {
		e := &r.profileEvidence[i]
		sourced[e.FactID] = true
		if fromChosen(e) {
			kept[e.FactID] = true
		}
	}
	replaced := overtaken(r.profileFacts, now)
	listed := map[string]bool{}
	r.profileFacts = slices.DeleteFunc(r.profileFacts, func(f ProfileFactRecord) bool {
		told := f.OwnerVerified && f.Origin != "derived"
		unsourced := !sourced[f.ID] && (f.Origin == "owner" || f.OwnerVerified)
		drop := f.Status != "active" || !inForce(&f, now) || replaced[f.ID] || (!told && !unsourced && !kept[f.ID])
		listed[f.ID] = !drop
		return drop
	})
	r.profileEvidence = slices.DeleteFunc(r.profileEvidence, func(e ProfileEvidenceRecord) bool {
		return !listed[e.FactID] || !fromChosen(&e)
	})
}

// inForce reports whether a fact holds at the given time: not ended, and not
// one that is only planned.
func inForce(f *ProfileFactRecord, now time.Time) bool {
	if f.ValidFrom != nil {
		if from, err := time.Parse(time.RFC3339Nano, *f.ValidFrom); err == nil && from.After(now) {
			return false
		}
	}
	if f.ValidUntil != nil {
		if until, err := time.Parse(time.RFC3339Nano, *f.ValidUntil); err == nil && !until.After(now) {
			return false
		}
	}
	return true
}

// overtaken lists facts whose place a newer value of the same subject has taken
// by the given time.
func overtaken(facts []ProfileFactRecord, now time.Time) map[string]bool {
	slot := func(f *ProfileFactRecord) string {
		key := strings.NewReplacer("_", " ", "-", " ").Replace(strings.ToLower(f.FactKey))
		return f.OwnerID + "\x00" + f.AgentID + "\x00" + f.Category + "\x00" + key
	}
	start := func(f *ProfileFactRecord) time.Time {
		if f.ValidFrom == nil {
			return time.Time{}
		}
		at, err := time.Parse(time.RFC3339Nano, *f.ValidFrom)
		if err != nil {
			return time.Time{}
		}
		return at
	}
	newest := map[string][]*ProfileFactRecord{}
	for i := range facts {
		f := &facts[i]
		if f.Status == "active" && f.FadedAt == nil && f.ValidFrom != nil && inForce(f, now) {
			newest[slot(f)] = append(newest[slot(f)], f)
		}
	}
	out := map[string]bool{}
	for i := range facts {
		f := &facts[i]
		for _, n := range newest[slot(f)] {
			if n.ID != f.ID && (n.OwnerVerified || !f.OwnerVerified) && start(n).After(start(f)) {
				out[f.ID] = true
			}
		}
	}
	return out
}

func redactText(text string, vault secret.Screen) string {
	if redactor, ok := vault.(interface{ Redact(string) string }); ok {
		text = redactor.Redact(text)
	}
	text = secret.RedactSensitive(text, nil)
	if vault != nil && vault.Contains(text) {
		return "[REDACTED]"
	}
	return text
}

func redactValue(v any, vault secret.Screen) any {
	switch t := v.(type) {
	case string:
		return redactText(t, vault)
	case []any:
		for i := range t {
			t[i] = redactValue(t[i], vault)
		}
	case map[string]any:
		for k := range t {
			t[k] = redactValue(t[k], vault)
		}
	}
	return v
}

func redactJSON(raw []byte, vault secret.Screen) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, wrapError(ErrorCodeIOFailed, "decode record for redaction", err)
	}
	out, err := json.Marshal(redactValue(v, vault))
	if err != nil {
		return nil, wrapError(ErrorCodeIOFailed, "encode redacted record", err)
	}
	return out, nil
}

func redactRecords[T any](items []T, vault secret.Screen) error {
	for i := range items {
		raw, err := json.Marshal(items[i])
		if err != nil {
			return wrapError(ErrorCodeIOFailed, "encode record for redaction", err)
		}
		clean, err := redactJSON(raw, vault)
		if err != nil {
			return err
		}
		var next T
		if err := json.Unmarshal(clean, &next); err != nil {
			return wrapError(ErrorCodeIOFailed, "decode redacted record", err)
		}
		items[i] = next
	}
	return nil
}

func (s *Service) extraStream(records []json.RawMessage) ([]byte, error) {
	var buf bytes.Buffer
	for _, record := range records {
		clean, err := redactJSON(record, s.secrets)
		if err != nil {
			return nil, err
		}
		buf.Write(clean)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}
