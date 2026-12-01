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
		{"C++", "c++"},
		{"C#", "c#"},
		{"UTC+7", "utc+7"},
		{"UTC-7", "utc-7"},
		{"Python 3.12", "python 3.12"},
		{"Go 1.26.1", "go 1.26.1"},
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
		{
			name:       "Python 3.12 vs Python 3.11",
			candKey:    "runtime",
			candValue:  "Python 3.12",
			existKey:   "runtime",
			existValue: "Python 3.11",
		},
		{
			name:       "Go 1.26.1 vs Go 1.26.2",
			candKey:    "toolchain",
			candValue:  "Go 1.26.1",
			existKey:   "toolchain",
			existValue: "Go 1.26.2",
		},
		{
			name:       "currently working on Aura vs Saka",
			candKey:    "current project",
			candValue:  "currently working on Aura",
			existKey:   "current project",
			existValue: "currently working on Saka",
		},
		{
			name:       "Google Cloud Platform vs Oracle Cloud Platform",
			candKey:    "cloud provider",
			candValue:  "Google Cloud Platform",
			existKey:   "cloud provider",
			existValue: "Oracle Cloud Platform",
		},
		{
			name:       "UTC vs UTC+7",
			candKey:    "timezone",
			candValue:  "UTC+7",
			existKey:   "timezone",
			existValue: "UTC",
		},
		{
			name:       "UTC vs UTC-7",
			candKey:    "timezone",
			candValue:  "UTC-7",
			existKey:   "timezone",
			existValue: "UTC",
		},
		{
			name:       "UTC+7 vs UTC-7",
			candKey:    "timezone",
			candValue:  "UTC-7",
			existKey:   "timezone",
			existValue: "UTC+7",
		},
		{
			name:       "C vs C++",
			candKey:    "systems language",
			candValue:  "C++",
			existKey:   "systems language",
			existValue: "C",
		},
		{
			name:       "C vs C#",
			candKey:    "systems language",
			candValue:  "C#",
			existKey:   "systems language",
			existValue: "C",
		},
		{
			name:       "C++ vs C#",
			candKey:    "systems language",
			candValue:  "C#",
			existKey:   "systems language",
			existValue: "C++",
		},
		{
			name:       "English vs Indonesian and English",
			candKey:    "language",
			candValue:  "Indonesian and English",
			existKey:   "language",
			existValue: "English",
		},
		{
			name:       "Go vs Go and Rust",
			candKey:    "backend",
			candValue:  "Go and Rust",
			existKey:   "backend",
			existValue: "Go",
		},
		{
			name:       "vegetarian vs not vegetarian",
			candKey:    "diet",
			candValue:  "not vegetarian",
			existKey:   "diet",
			existValue: "vegetarian",
		},
		{
			name:       "prefers morning meetings vs avoids morning meetings",
			candKey:    "schedule",
			candValue:  "avoids morning meetings",
			existKey:   "schedule",
			existValue: "prefers morning meetings",
		},
		{
			name:       "tabs vs does not use tabs",
			candKey:    "indentation",
			candValue:  "does not use tabs",
			existKey:   "indentation",
			existValue: "tabs",
		},
		{
			name:       "auto_save enabled vs dark_mode enabled",
			candKey:    "auto_save",
			candValue:  "enabled",
			existKey:   "dark_mode",
			existValue: "enabled",
		},
		{
			name:       "standup daily vs exercise daily",
			candKey:    "standup",
			candValue:  "daily",
			existKey:   "exercise",
			existValue: "daily",
		},
		{
			name:       "aura_status active vs saka_status active",
			candKey:    "aura_status",
			candValue:  "active",
			existKey:   "saka_status",
			existValue: "active",
		},
		{
			name:       "docker yes vs kubernetes yes",
			candKey:    "docker",
			candValue:  "yes",
			existKey:   "kubernetes",
			existValue: "yes",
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
		proposed, err := service.ProposeFact(ctx, "owner-1", "communication", variant.key, variant.value, &Evidence{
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

	languageFacts, err := service.ListFacts(ctx, "owner-1", "", "communication", 50)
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
		{"skill", "backend", "Go", "backend", "Rust", true},
		{"communication", "spoken_alt", "English", "spoken_alt", "Japanese", true},
		{"identity", "home", "Asia/Jakarta", "home", "America/New_York", true},
		{"workflow", "editor", "Neovim", "editor", "VS Code", true},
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
	normConflict, err := service.ProposeFact(ctx, "owner-1", "skill", "Backend", "Zig", &Evidence{
		SourceEventID: evNorm, SourceDigest: ValueDigest(evNorm), Provider: "p", Model: "m", PromptVersion: "v1", ObservedAt: now,
	}, now)
	if err != nil {
		t.Fatalf("ProposeFact normalized-key conflict: %v", err)
	}
	goFactID := FactID("owner-1", "skill", "backend", ValueDigest("Go"))
	if normConflict.Status != StatusCandidate || normConflict.ConflictsWithID != goFactID {
		t.Fatalf("normalized-key conflict = %+v, want candidate conflicting with %s", normConflict, goFactID)
	}
}

func TestProposeFactDoesNotAutoPromoteAgentOrConflictingCandidates(t *testing.T) {
	t.Parallel()

	store, db := newTestSQLiteStore(t)
	service, err := NewService(store, ServiceOptions{MinConfidence: 0.70, Scanner: &stubScanner{}})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)

	agentFact, err := service.ProposeAgentFact(ctx, &AgentProposal{
		OwnerID:  "owner-1",
		Category: "communication",
		Key:      "owner language",
		Value:    "Communicates in Indonesian",
	}, now)
	if err != nil {
		t.Fatalf("ProposeAgentFact: %v", err)
	}
	if agentFact.Status != StatusCandidate || agentFact.Origin != OriginAgent {
		t.Fatalf("agentFact = %+v", agentFact)
	}

	for i := range 3 {
		evNear := fmt.Sprintf("evt-agent-near-%d", i)
		seedProfileEvent(t, db, fmt.Sprintf("sess-agent-near-%d", i), evNear)
		proposed, err := service.ProposeFact(ctx, "owner-1", "communication", "communication language", "Owner communicates in casual Indonesian, using informal slang", &Evidence{
			SourceEventID: evNear, SourceDigest: ValueDigest(evNear), Provider: "p", Model: "m", PromptVersion: "v1", ObservedAt: now.Add(time.Duration(i) * time.Second),
		}, now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatalf("ProposeFact near-duplicate %d: %v", i, err)
		}
		if proposed.ID == agentFact.ID {
			t.Fatalf("near-duplicate derived proposal reinforced OriginAgent candidate %s", agentFact.ID)
		}
	}

	for i := range 3 {
		evExact := fmt.Sprintf("evt-agent-exact-%d", i)
		seedProfileEvent(t, db, fmt.Sprintf("sess-agent-exact-%d", i), evExact)
		updated, err := service.ProposeFact(ctx, "owner-1", "communication", "owner language", "Communicates in Indonesian", &Evidence{
			SourceEventID: evExact, SourceDigest: ValueDigest(evExact), Provider: "p", Model: "m", PromptVersion: "v1", ObservedAt: now.Add(time.Duration(i+10) * time.Second),
		}, now.Add(time.Duration(i+10)*time.Second))
		if err != nil {
			t.Fatalf("ProposeFact exact %d: %v", i, err)
		}
		if updated.ID == agentFact.ID && updated.Status != StatusCandidate {
			t.Fatalf("OriginAgent candidate auto-promoted on reinforcement: %+v", updated)
		}
	}
	gotAgent, err := service.GetFact(ctx, "owner-1", agentFact.ID)
	if err != nil {
		t.Fatalf("GetFact(agent): %v", err)
	}
	if gotAgent.Status != StatusCandidate || gotAgent.OwnerVerified {
		t.Fatalf("OriginAgent candidate changed status without owner approval: %+v", gotAgent)
	}

	for i := range 2 {
		evGo := fmt.Sprintf("evt-go-act-%d", i)
		seedProfileEvent(t, db, fmt.Sprintf("sess-go-act-%d", i), evGo)
		if _, err := service.ProposeFact(ctx, "owner-1", "communication", "backend", "Go", &Evidence{
			SourceEventID: evGo, SourceDigest: ValueDigest(evGo), Provider: "p", Model: "m", PromptVersion: "v1", ObservedAt: now,
		}, now); err != nil {
			t.Fatalf("ProposeFact Go %d: %v", i, err)
		}
	}
	goFactID := FactID("owner-1", "communication", "backend", ValueDigest("Go"))
	var zigFact Fact
	for i := range 4 {
		evZig := fmt.Sprintf("evt-zig-conf-%d", i)
		seedProfileEvent(t, db, fmt.Sprintf("sess-zig-conf-%d", i), evZig)
		zigFact, err = service.ProposeFact(ctx, "owner-1", "communication", "Backend", "Zig", &Evidence{
			SourceEventID: evZig, SourceDigest: ValueDigest(evZig), Provider: "p", Model: "m", PromptVersion: "v1", ObservedAt: now.Add(time.Duration(i) * time.Second),
		}, now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatalf("ProposeFact Zig %d: %v", i, err)
		}
	}
	if zigFact.Status != StatusCandidate || zigFact.ConflictsWithID != goFactID {
		t.Fatalf("normalized-key conflicting candidate promoted or lost conflict: %+v, want candidate conflicting with %s", zigFact, goFactID)
	}

	sample := &Fact{ID: "pf-1", Status: StatusCandidate}
	if compareFactPriority(nil, nil) != 0 || compareFactPriority(nil, sample) <= 0 || compareFactPriority(sample, nil) >= 0 {
		t.Fatalf("compareFactPriority nil handling failed")
	}
}

func TestNearDuplicateReinforcementPreservesOwnerVerifiedConfidence(t *testing.T) {
	t.Parallel()

	store, db := newTestSQLiteStore(t)
	service, err := NewService(store, ServiceOptions{MinConfidence: 0.70, Scanner: &stubScanner{}})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)

	verified, err := service.SetFact(ctx, "owner-1", "communication", "communication language", "Communicates in Indonesian", nil, now)
	if err != nil {
		t.Fatalf("SetFact: %v", err)
	}
	if verified.Status != StatusActive || !verified.OwnerVerified || verified.Confidence != 1.0 {
		t.Fatalf("initial verified fact = %+v, want active owner_verified confidence 1.0", verified)
	}

	seedProfileEvent(t, db, "sess-near-verified", "evt-near-verified")
	reinforced, err := service.ProposeFact(ctx, "owner-1", "communication", "owner language", "Owner communicates in casual Indonesian, using informal slang", &Evidence{
		SourceEventID: "evt-near-verified",
		SourceDigest:  ValueDigest("Owner communicates in casual Indonesian, using informal slang"),
		Provider:      "openai",
		Model:         "gpt-4o-mini",
		PromptVersion: "v1",
		ObservedAt:    now.Add(time.Second),
	}, now.Add(time.Second))
	if err != nil {
		t.Fatalf("ProposeFact near-duplicate: %v", err)
	}
	if reinforced.ID != verified.ID {
		t.Fatalf("reinforced ID = %s, want %s", reinforced.ID, verified.ID)
	}
	if reinforced.Status != StatusActive || !reinforced.OwnerVerified || reinforced.Confidence != 1.0 {
		t.Fatalf("reinforced owner-verified fact = %+v, want active owner_verified confidence 1.0", reinforced)
	}
	stored, err := service.GetFact(ctx, "owner-1", verified.ID)
	if err != nil {
		t.Fatalf("GetFact: %v", err)
	}
	if stored.Status != StatusActive || !stored.OwnerVerified || stored.Confidence != 1.0 {
		t.Fatalf("stored owner-verified fact = %+v, want active owner_verified confidence 1.0", stored)
	}
	evidence, err := service.EvidenceFor(ctx, verified.ID)
	if err != nil || len(evidence) != 1 {
		t.Fatalf("evidence = %+v, %v, want 1 row", evidence, err)
	}
}

func TestProposeFactDeduplicatesParaphrasesAndCrossCategory(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, db := newTestSQLiteStore(t)
	service, err := NewService(store, ServiceOptions{MinConfidence: 0.70, Scanner: &stubScanner{}})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	ev := func(id string, step int) *Evidence {
		seedProfileEvent(t, db, "sess-"+id, id)
		return &Evidence{
			SourceEventID: id,
			SourceDigest:  ValueDigest(id),
			Provider:      "p",
			Model:         "m",
			PromptVersion: "v2",
			ObservedAt:    now.Add(time.Duration(step) * time.Second),
		}
	}

	first, err := service.ProposeFact(ctx, "owner-1", "preference", "programming language", "Owner likes Go", ev("ev-1", 1), now)
	if err != nil {
		t.Fatalf("ProposeFact first: %v", err)
	}
	second, err := service.ProposeFact(ctx, "owner-1", "preference", "programming language", "Owner enjoys Go", ev("ev-2", 2), now.Add(time.Second))
	if err != nil {
		t.Fatalf("ProposeFact enjoys: %v", err)
	}
	third, err := service.ProposeFact(ctx, "owner-1", "preference", "programming language", "Owner prefers Go", ev("ev-3", 3), now.Add(2*time.Second))
	if err != nil {
		t.Fatalf("ProposeFact prefers: %v", err)
	}
	if second.ID != first.ID || third.ID != first.ID {
		t.Fatalf("paraphrase IDs = %s, %s, want %s", second.ID, third.ID, first.ID)
	}

	negated, err := service.ProposeFact(ctx, "owner-1", "preference", "programming language", "Owner dislikes Go", ev("ev-4", 4), now.Add(3*time.Second))
	if err != nil {
		t.Fatalf("ProposeFact negated: %v", err)
	}
	if negated.ID == first.ID {
		t.Fatalf("negated fact merged into %s", first.ID)
	}

	multi, err := service.ProposeFact(ctx, "owner-1", "preference", "programming language", "Go and Rust", ev("ev-5", 5), now.Add(4*time.Second))
	if err != nil {
		t.Fatalf("ProposeFact multi: %v", err)
	}
	if multi.ID == first.ID {
		t.Fatalf("distinct multi-entity fact merged into %s", first.ID)
	}

	langFact, err := service.ProposeFact(ctx, "owner-1", "communication", "owner language", "Indonesian", ev("ev-6", 6), now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("ProposeFact language: %v", err)
	}
	crossCat, err := service.ProposeFact(ctx, "owner-1", "preference", "language preference", "Indonesian language", ev("ev-7", 7), now.Add(6*time.Second))
	if err != nil {
		t.Fatalf("ProposeFact cross-category: %v", err)
	}
	if crossCat.ID != langFact.ID {
		t.Fatalf("cross-category ID = %s, want %s", crossCat.ID, langFact.ID)
	}
}
