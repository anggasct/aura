package archive

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"

	"github.com/anggasct/aura/internal/platform/secret"
)

// Selection narrows an export to what the owner chose to hand to somebody else.
// Such an export is always readable, leaves out the deletion history, and has
// secrets blanked instead of refusing to export.
type Selection struct {
	Sessions map[string]bool
	Goals    map[string]bool
	// Memory covers memory documents, profile facts and playbooks. What was
	// noted from a chat that is not chosen stays behind with the chat.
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
		r.memoryDocs, r.profileFacts, r.profileEvidence, r.playbooks = nil, nil, nil, nil
	}
	r.memoryDocs = slices.DeleteFunc(r.memoryDocs, func(v MemoryDocumentRecord) bool {
		return v.SessionID != "" && dropped(v.SessionID)
	})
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
