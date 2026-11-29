package profile

import (
	"fmt"
	"testing"
	"time"
)

func TestNormalizeFactKeyAndValue(t *testing.T) {
	t.Parallel()

	keyCases := []struct {
		input string
		want  string
	}{
		{"Preferred_Editor", "preferred editor"},
		{" preferred-editor ", "preferred editor"},
		{"owner_language!", "owner language"},
		{"communicates/Indonesian", "communicates indonesian"},
		{"___---", ""},
	}
	for _, tc := range keyCases {
		if got := normalizeFactKey(tc.input); got != tc.want {
			t.Errorf("normalizeFactKey(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}

	valueCases := []struct {
		input string
		want  string
	}{
		{"Owner writes messages in Indonesian.", "owner writes messages in indonesian"},
		{"Owner communicates in Indonesian using casual Jakarta slang (lu/gw).", "owner communicates in indonesian using casual jakarta slang lu gw"},
		{"  Asia/Jakarta  ", "asia jakarta"},
		{"Owner communicates in casual Indonesian, using informal slang as 'gw'", "owner communicates in casual indonesian using informal slang as gw"},
	}
	for _, tc := range valueCases {
		if got := normalizeFactValue(tc.input); got != tc.want {
			t.Errorf("normalizeFactValue(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestIsNearDuplicateFact(t *testing.T) {
	t.Parallel()

	indonesianVariants := []struct {
		key   string
		value string
	}{
		{"communicates in Indonesian", "Owner writes messages in Indonesian."},
		{"communication language", "Owner communicates in casual Indonesian, using informal slang such as 'gw'."},
		{"informal Indonesian", "Owner communicates in Indonesian using casual Jakarta slang (lu/gw)."},
		{"language preference", "Owner communicates in Indonesian in an informal, casual style"},
		{"owner language", "Communicates in Indonesian"},
		{"owner language", "Owner communicates in Indonesian, often using casual slang"},
	}

	for i := range indonesianVariants {
		for j := i + 1; j < len(indonesianVariants); j++ {
			a, b := indonesianVariants[i], indonesianVariants[j]
			if !isNearDuplicateFact(a.key, a.value, b.key, b.value) {
				t.Errorf("expected near-duplicate match for (%q, %q) vs (%q, %q)", a.key, a.value, b.key, b.value)
			}
			if !isNearDuplicateFact(b.key, b.value, a.key, a.value) {
				t.Errorf("expected symmetric near-duplicate match for (%q, %q) vs (%q, %q)", b.key, b.value, a.key, a.value)
			}
		}
	}

	positiveCases := []struct {
		name                 string
		candKey, candValue   string
		existKey, existValue string
	}{
		{
			name:       "case and punctuation normalized value match",
			candKey:    "preferred_editor",
			candValue:  "Neovim!",
			existKey:   "editor",
			existValue: "neovim",
		},
		{
			name:       "long contained value with related key",
			candKey:    "communication_style",
			candValue:  "prefers concise direct technical answers with examples",
			existKey:   "communication style",
			existValue: "prefers concise direct technical answers",
		},
	}
	for _, tc := range positiveCases {
		t.Run("positive/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if !isNearDuplicateFact(tc.candKey, tc.candValue, tc.existKey, tc.existValue) {
				t.Errorf("expected near-duplicate match for (%q, %q) vs (%q, %q)", tc.candKey, tc.candValue, tc.existKey, tc.existValue)
			}
		})
	}

	negativeCases := []struct {
		name                 string
		candKey, candValue   string
		existKey, existValue string
	}{
		{
			name:       "Go vs Rust on same key",
			candKey:    "backend",
			candValue:  "Rust",
			existKey:   "backend",
			existValue: "Go",
		},
		{
			name:       "Indonesian vs English on same key",
			candKey:    "language",
			candValue:  "English",
			existKey:   "language",
			existValue: "Indonesian",
		},
		{
			name:       "Indonesian vs English prose values",
			candKey:    "communication language",
			candValue:  "Owner communicates in English.",
			existKey:   "communication language",
			existValue: "Owner communicates in Indonesian.",
		},
		{
			name:       "Asia/Jakarta vs America/New_York",
			candKey:    "timezone",
			candValue:  "America/New_York",
			existKey:   "timezone",
			existValue: "Asia/Jakarta",
		},
		{
			name:       "Asia/Jakarta vs Asia/Tokyo",
			candKey:    "work timezone",
			candValue:  "Asia/Tokyo",
			existKey:   "work timezone",
			existValue: "Asia/Jakarta",
		},
		{
			name:       "Neovim vs VS Code",
			candKey:    "editor",
			candValue:  "VS Code",
			existKey:   "editor",
			existValue: "Neovim",
		},
		{
			name:       "vim vs neovim",
			candKey:    "editor",
			candValue:  "neovim",
			existKey:   "editor",
			existValue: "vim",
		},
		{
			name:       "Aura vs Saka",
			candKey:    "project",
			candValue:  "Saka",
			existKey:   "project",
			existValue: "Aura",
		},
		{
			name:       "light mode vs dark mode",
			candKey:    "theme",
			candValue:  "dark mode",
			existKey:   "theme",
			existValue: "light mode",
		},
		{
			name:       "unrelated keys with incidental shared adjective",
			candKey:    "response style",
			candValue:  "short",
			existKey:   "meeting duration",
			existValue: "short standup meetings",
		},
	}
	for _, tc := range negativeCases {
		t.Run("negative/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if isNearDuplicateFact(tc.candKey, tc.candValue, tc.existKey, tc.existValue) {
				t.Errorf("unexpected near-duplicate match for (%q, %q) vs (%q, %q)", tc.candKey, tc.candValue, tc.existKey, tc.existValue)
			}
		})
	}
}

func TestProposeFactConsolidatesNearDuplicateCandidates(t *testing.T) {
	t.Parallel()

	store, db := newTestSQLiteStore(t)
	service, err := NewService(store, ServiceOptions{MinConfidence: 0.70, Scanner: &stubScanner{}})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)

	variants := []struct {
		key   string
		value string
	}{
		{"communicates in Indonesian", "Owner writes messages in Indonesian."},
		{"communication language", "Owner communicates in casual Indonesian, using informal slang such as 'gw'."},
		{"informal Indonesian", "Owner communicates in Indonesian using casual Jakarta slang (lu/gw)."},
		{"language preference", "Owner communicates in Indonesian in an informal, casual style"},
		{"owner language", "Communicates in Indonesian"},
		{"owner language", "Owner communicates in Indonesian, often using casual slang"},
	}

	var canonicalID string
	var prevConfidence float64
	for i, variant := range variants {
		eventID := fmt.Sprintf("evt-indo-%d", i+1)
		seedProfileEvent(t, db, fmt.Sprintf("sess-indo-%d", i+1), eventID)
		proposed, err := service.ProposeFact(ctx, "owner-1", "language", variant.key, variant.value, &Evidence{
			SourceEventID: eventID,
			SourceDigest:  ValueDigest(variant.value),
			Provider:      "openai",
			Model:         "gpt-4o-mini",
			PromptVersion: "v1",
			ObservedAt:    now.Add(time.Duration(i) * time.Second),
		}, now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatalf("ProposeFact variant %d: %v", i+1, err)
		}
		if i == 0 {
			canonicalID = proposed.ID
			prevConfidence = proposed.Confidence
			continue
		}
		if proposed.ID != canonicalID {
			t.Fatalf("variant %d created distinct fact %s, want reinforced %s", i+1, proposed.ID, canonicalID)
		}
		if proposed.Confidence < prevConfidence {
			t.Fatalf("variant %d confidence = %v, want >= %v", i+1, proposed.Confidence, prevConfidence)
		}
		prevConfidence = proposed.Confidence
	}

	languageFacts, err := service.ListFacts(ctx, "owner-1", "", "language", 50)
	if err != nil {
		t.Fatalf("ListFacts(language): %v", err)
	}
	if len(languageFacts) != 1 {
		t.Fatalf("language facts = %d, want 1 (%+v)", len(languageFacts), languageFacts)
	}
	if languageFacts[0].ID != canonicalID || languageFacts[0].Status != StatusActive || languageFacts[0].Confidence != ConfidenceV1(len(variants)) {
		t.Fatalf("consolidated fact = %+v", languageFacts[0])
	}
	evidence, err := service.EvidenceFor(ctx, canonicalID)
	if err != nil {
		t.Fatalf("EvidenceFor: %v", err)
	}
	if len(evidence) != len(variants) {
		t.Fatalf("evidence count = %d, want %d", len(evidence), len(variants))
	}

	distinctPairs := []struct {
		category string
		keyA     string
		valA     string
		keyB     string
		valB     string
		conflict bool
	}{
		{"language", "backend", "Go", "backend", "Rust", true},
		{"language", "spoken_alt", "English", "spoken_alt", "Japanese", true},
		{"timezone", "home", "Asia/Jakarta", "home", "America/New_York", true},
		{"tool", "editor", "Neovim", "editor", "VS Code", true},
		{"project", "primary", "Aura", "secondary", "Saka", false},
		{"preference", "theme", "light mode", "theme", "dark mode", true},
	}

	for idx, pair := range distinctPairs {
		ev1 := fmt.Sprintf("evt-dist-%d-a1", idx)
		ev2 := fmt.Sprintf("evt-dist-%d-a2", idx)
		ev3 := fmt.Sprintf("evt-dist-%d-b1", idx)
		seedProfileEvent(t, db, fmt.Sprintf("sess-dist-%d-a1", idx), ev1)
		seedProfileEvent(t, db, fmt.Sprintf("sess-dist-%d-a2", idx), ev2)
		seedProfileEvent(t, db, fmt.Sprintf("sess-dist-%d-b1", idx), ev3)

		if _, err := service.ProposeFact(ctx, "owner-1", pair.category, pair.keyA, pair.valA, &Evidence{
			SourceEventID: ev1, SourceDigest: ValueDigest(ev1), Provider: "p", Model: "m", PromptVersion: "v1", ObservedAt: now,
		}, now); err != nil {
			t.Fatalf("ProposeFact first (%s): %v", pair.valA, err)
		}
		first, err := service.ProposeFact(ctx, "owner-1", pair.category, pair.keyA, pair.valA, &Evidence{
			SourceEventID: ev2, SourceDigest: ValueDigest(ev2), Provider: "p", Model: "m", PromptVersion: "v1", ObservedAt: now,
		}, now)
		if err != nil {
			t.Fatalf("ProposeFact reinforce (%s): %v", pair.valA, err)
		}
		if first.Status != StatusActive {
			t.Fatalf("first fact %s status = %s, want active", pair.valA, first.Status)
		}

		second, err := service.ProposeFact(ctx, "owner-1", pair.category, pair.keyB, pair.valB, &Evidence{
			SourceEventID: ev3, SourceDigest: ValueDigest(ev3), Provider: "p", Model: "m", PromptVersion: "v1", ObservedAt: now,
		}, now)
		if err != nil {
			t.Fatalf("ProposeFact second (%s): %v", pair.valB, err)
		}
		if second.ID == first.ID {
			t.Fatalf("distinct entities %q and %q merged into %s", pair.valA, pair.valB, first.ID)
		}
		if pair.conflict {
			if second.Status != StatusCandidate || second.ConflictsWithID != first.ID {
				t.Fatalf("conflicting pair (%q vs %q) = %+v, want candidate conflicting with %s", pair.valA, pair.valB, second, first.ID)
			}
		} else if second.ConflictsWithID != "" {
			t.Fatalf("non-conflicting pair (%q vs %q) unexpectedly linked conflict %s", pair.valA, pair.valB, second.ConflictsWithID)
		}
	}

	evNorm := "evt-norm-conflict"
	seedProfileEvent(t, db, "sess-norm-conflict", evNorm)
	normConflict, err := service.ProposeFact(ctx, "owner-1", "language", "Backend", "Zig", &Evidence{
		SourceEventID: evNorm, SourceDigest: ValueDigest(evNorm), Provider: "p", Model: "m", PromptVersion: "v1", ObservedAt: now,
	}, now)
	if err != nil {
		t.Fatalf("ProposeFact normalized-key conflict: %v", err)
	}
	goFactID := FactID("owner-1", "language", "backend", ValueDigest("Go"))
	if normConflict.Status != StatusCandidate || normConflict.ConflictsWithID != goFactID {
		t.Fatalf("normalized-key conflict = %+v, want candidate conflicting with %s", normConflict, goFactID)
	}
}
