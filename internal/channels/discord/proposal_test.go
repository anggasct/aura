package discord

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	policy "github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/server"
)

type recordedDecision struct {
	mu        sync.Mutex
	decisions []bool
	decision  approval.ProposalDecision
	err       error
	started   chan struct{}
	release   chan struct{}
}

func (r *recordedDecision) decide(_ context.Context, approved bool) (approval.ProposalDecision, error) {
	r.mu.Lock()
	r.decisions = append(r.decisions, approved)
	started := r.started
	release := r.release
	decision := r.decision
	err := r.err
	r.mu.Unlock()
	if started != nil {
		close(started)
	}
	if release != nil {
		<-release
	}
	return decision, err
}

func (r *recordedDecision) snapshot() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]bool(nil), r.decisions...)
}

func waitDecisions(t *testing.T, recorded *recordedDecision, count int) []bool {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := recorded.snapshot(); len(got) >= count {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d proposal decisions", count)
	return nil
}

func waitPatches(t *testing.T, stub *approvalStub, count int) []patchCall {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		stub.mu.Lock()
		got := slices.Clone(stub.patches)
		stub.mu.Unlock()
		if len(got) >= count {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d patches", count)
	return nil
}

func shutdownContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancelCause(t.Context())
	t.Cleanup(func() { cancel(server.ErrShutdown) })
	return ctx
}

func waitProposalSettled(t *testing.T, settled <-chan struct{}) {
	t.Helper()
	select {
	case <-settled:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for proposal waiter to exit")
	}
}

func TestProposalCardLayout(t *testing.T) {
	plan := "Plan: ship https://example.com/x?a=1 to @release_bot\n1. approve - owner approval"
	cases := []struct {
		name        string
		lang        string
		tainted     bool
		wantHead    string
		wantButtons []string
	}{
		{
			name:        "en trusted input",
			lang:        "en",
			wantHead:    "Team proposes a workflow (prop_1):",
			wantButtons: []string{"Approve", "Reject"},
		},
		{
			name:        "en untrusted input",
			lang:        "en",
			tainted:     true,
			wantHead:    "Team proposes a workflow (prop_1):\n" + policy.UntrustedInputNotice,
			wantButtons: []string{"Approve", "Reject"},
		},
		{
			name:        "id trusted input",
			lang:        "id",
			wantHead:    "Team mengusulkan workflow (prop_1):",
			wantButtons: []string{"Izinkan", "Tolak"},
		},
		{
			name:        "id untrusted input",
			lang:        "id",
			tainted:     true,
			wantHead:    "Team mengusulkan workflow (prop_1):\n",
			wantButtons: []string{"Izinkan", "Tolak"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newApprovalStub(t)
			adapter := newLocalizedCardAdapter(t, stub, tc.lang, 7*24*time.Hour, nil)
			if err := adapter.OfferProposal(shutdownContext(t), approval.ProposalCard{ID: "prop_1", AgentID: "team", Plan: plan, Tainted: tc.tainted}, (&recordedDecision{}).decide); err != nil {
				t.Fatal(err)
			}
			card := stub.waitPostTo(t, "555", 1)[0]
			content, _ := card.body["content"].(string)
			wantHead := tc.wantHead
			if tc.lang == "id" && tc.tainted {
				def := adapter.cardPersona("team")
				wantHead += def.Message(auraagent.MessageApprovalUntrustedInput)
			}
			wantContent := wantHead + "\n" + fenceBlock(plan)
			if content != wantContent {
				t.Fatalf("card content =\n%q\nwant:\n%q", content, wantContent)
			}
			if flags, _ := card.body["flags"].(float64); flags != suppressEmbedsFlags {
				t.Errorf("flags = %v, want %d", card.body["flags"], suppressEmbedsFlags)
			}
			allowedMentions, _ := card.body["allowed_mentions"].(map[string]any)
			parse, ok := allowedMentions["parse"].([]any)
			if !ok || len(parse) != 0 {
				t.Errorf("allowed_mentions = %v, want parse: []", card.body["allowed_mentions"])
			}
			labels, ids := cardButtons(t, card)
			if !slices.Equal(labels, tc.wantButtons) {
				t.Fatalf("buttons = %v, want %v", labels, tc.wantButtons)
			}
			for _, id := range ids {
				if _, _, _, valid := approval.ParseCallbackData(id); !valid {
					t.Errorf("custom_id %q is not valid callback data", id)
				}
			}
		})
	}
}

func TestProposalCardIsEditedAfterTheDecision(t *testing.T) {
	jakarta, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	fixedAt := time.Date(2026, 11, 28, 14, 5, 0, 0, time.UTC)
	plan := "Plan: ship release\n1. approve - owner approval"

	cases := []struct {
		name       string
		lang       string
		loc        *time.Location
		action     string
		decision   approval.ProposalDecision
		decideErr  error
		wantLine   string
		wantNotice string
	}{
		{
			name:     "en approve with run id in owner timezone",
			lang:     "en",
			loc:      jakarta,
			action:   "approve",
			decision: approval.ProposalDecision{Approved: true, RunID: "run_9"},
			wantLine: "✅ Approved · run run_9 · 2026-11-28 21:05",
		},
		{
			name:     "en approve with run id in UTC",
			lang:     "en",
			loc:      nil,
			action:   "approve",
			decision: approval.ProposalDecision{Approved: true, RunID: "run_9"},
			wantLine: "✅ Approved · run run_9 · 2026-11-28 14:05 UTC",
		},
		{
			name:     "id approve with run id in owner timezone",
			lang:     "id",
			loc:      jakarta,
			action:   "approve",
			decision: approval.ProposalDecision{Approved: true, RunID: "run_9"},
			wantLine: "✅ Disetujui · run run_9 · 2026-11-28 21:05",
		},
		{
			name:     "en reject",
			lang:     "en",
			loc:      jakarta,
			action:   "reject",
			decision: approval.ProposalDecision{Approved: false},
			wantLine: "❌ Rejected · 2026-11-28 21:05",
		},
		{
			name:     "id reject",
			lang:     "id",
			loc:      jakarta,
			action:   "reject",
			decision: approval.ProposalDecision{Approved: false},
			wantLine: "❌ Ditolak · 2026-11-28 21:05",
		},
		{
			name:     "id expiry in UTC",
			lang:     "id",
			loc:      nil,
			action:   "expiry",
			wantLine: "⌛ Kedaluwarsa · 2026-11-28 14:05 UTC",
		},
		{
			name:     "en context deadline exceeded in owner timezone",
			lang:     "en",
			loc:      jakarta,
			action:   "deadline",
			wantLine: "⌛ Expired · 2026-11-28 21:05",
		},
		{
			name:     "en cancel in owner timezone",
			lang:     "en",
			loc:      jakarta,
			action:   "cancel",
			wantLine: "⏹ Cancelled · 2026-11-28 21:05",
		},
		{
			name:       "en decider error",
			lang:       "en",
			loc:        jakarta,
			action:     "approve",
			decideErr:  errors.New("workflow_proposal_digest_mismatch: changed"),
			wantLine:   "⚠️ Could not be decided · 2026-11-28 21:05",
			wantNotice: "proposal prop_1 could not be decided: workflow_proposal_digest_mismatch: changed",
		},
		{
			name:       "id decider error",
			lang:       "id",
			loc:        jakarta,
			action:     "approve",
			decideErr:  errors.New("workflow_proposal_digest_mismatch: changed"),
			wantLine:   "⚠️ Tidak bisa diputuskan · 2026-11-28 21:05",
			wantNotice: "proposal prop_1 could not be decided: workflow_proposal_digest_mismatch: changed",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newApprovalStub(t)
			adapter := newLocalizedCardAdapter(t, stub, tc.lang, 7*24*time.Hour, tc.loc)
			adapter.now = func() time.Time { return fixedAt }
			if tc.action == "expiry" {
				adapter.proposalTTL = 40 * time.Millisecond
			}
			var (
				ctx    context.Context
				cancel context.CancelFunc
			)
			if tc.action == "deadline" {
				ctx, cancel = context.WithTimeout(t.Context(), 40*time.Millisecond)
			} else {
				ctx, cancel = context.WithCancel(t.Context())
			}
			defer cancel()

			recorded := &recordedDecision{decision: tc.decision, err: tc.decideErr}
			gated := tc.action == "approve" || tc.action == "reject"
			if gated {
				recorded.started = make(chan struct{})
				recorded.release = make(chan struct{})
			}
			if err := adapter.OfferProposal(ctx, approval.ProposalCard{ID: "prop_1", AgentID: "team", Plan: plan}, recorded.decide); err != nil {
				t.Fatal(err)
			}
			card := stub.waitPostTo(t, "555", 1)[0]
			originalContent, _ := card.body["content"].(string)
			_, ids := cardButtons(t, card)

			switch tc.action {
			case "approve":
				adapter.resolveComponentClick(t.Context(), clickPayload("ix-1", "777", "", "555", ids[0]))
			case "reject":
				adapter.resolveComponentClick(t.Context(), clickPayload("ix-1", "777", "", "555", ids[1]))
			case "cancel":
				cancel()
			}
			if gated {
				select {
				case <-recorded.started:
				case <-time.After(5 * time.Second):
					t.Fatal("timed out waiting for proposal decider to start")
				}
				stub.mu.Lock()
				beforePatches := len(stub.patches)
				stub.mu.Unlock()
				if beforePatches != 0 {
					t.Fatalf("patches before decider returned = %d, want 0", beforePatches)
				}
				close(recorded.release)
			}

			patches := waitPatches(t, stub, 1)
			if len(patches) != 1 {
				t.Fatalf("patches = %d, want 1", len(patches))
			}
			gotContent, _ := patches[0].body["content"].(string)
			wantContent := originalContent + "\n" + tc.wantLine
			if gotContent != wantContent {
				t.Errorf("edited content =\n%q\nwant:\n%q", gotContent, wantContent)
			}
			if flags, _ := patches[0].body["flags"].(float64); flags != suppressEmbedsFlags {
				t.Errorf("edit flags = %v, want %d", patches[0].body["flags"], suppressEmbedsFlags)
			}
			allowedMentions, _ := patches[0].body["allowed_mentions"].(map[string]any)
			parse, ok := allowedMentions["parse"].([]any)
			if !ok || len(parse) != 0 {
				t.Errorf("edit allowed_mentions = %v, want parse: []", patches[0].body["allowed_mentions"])
			}
			components, ok := patches[0].body["components"].([]any)
			if !ok || len(components) != 0 {
				t.Errorf("edit components = %v, want empty slice", patches[0].body["components"])
			}

			if tc.wantNotice != "" {
				posts := stub.waitPostTo(t, "555", 2)
				if text, _ := posts[1].body["content"].(string); text != tc.wantNotice {
					t.Errorf("dm error notice = %q, want %q", text, tc.wantNotice)
				}
			} else if posts := stub.postsTo("555"); len(posts) != 1 {
				t.Errorf("dm posts = %d, want 1 (no extra result message)", len(posts))
			}
		})
	}

	t.Run("failing edit falls back to clearing components", func(t *testing.T) {
		stub := newApprovalStub(t)
		stub.patchCodes = []int{http.StatusInternalServerError, http.StatusOK}
		adapter := newLocalizedCardAdapter(t, stub, "en", 7*24*time.Hour, jakarta)
		adapter.now = func() time.Time { return fixedAt }
		recorded := &recordedDecision{decision: approval.ProposalDecision{Approved: true, RunID: "run_9"}}
		if err := adapter.OfferProposal(t.Context(), approval.ProposalCard{ID: "prop_1", AgentID: "team", Plan: plan}, recorded.decide); err != nil {
			t.Fatal(err)
		}
		_, ids := cardButtons(t, stub.waitPostTo(t, "555", 1)[0])
		adapter.resolveComponentClick(t.Context(), clickPayload("ix-1", "777", "", "555", ids[0]))
		patches := waitPatches(t, stub, 2)
		if len(patches) != 2 {
			t.Fatalf("patches = %d, want failed edit + component clear fallback", len(patches))
		}
		if _, hasContent := patches[0].body["content"]; !hasContent {
			t.Errorf("first patch lacked content: %v", patches[0].body)
		}
		if _, hasContent := patches[1].body["content"]; hasContent {
			t.Errorf("fallback patch should only clear components: %v", patches[1].body)
		}
		if components, ok := patches[1].body["components"].([]any); !ok || len(components) != 0 {
			t.Errorf("fallback components = %v, want empty slice", patches[1].body["components"])
		}
	})

	t.Run("shutdown does not edit the card", func(t *testing.T) {
		causes := []struct {
			name  string
			cause error
		}{
			{"lifecycle shutdown", server.ErrShutdown},
			{"signal shutdown", &server.SignalCause{Signal: syscall.SIGTERM}},
		}
		for _, tc := range causes {
			t.Run(tc.name, func(t *testing.T) {
				stub := newApprovalStub(t)
				adapter := newLocalizedCardAdapter(t, stub, "en", 7*24*time.Hour, jakarta)
				settled := make(chan struct{})
				adapter.proposalSettled = func() { close(settled) }
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(server.ErrShutdown)
				recorded := &recordedDecision{}
				if err := adapter.OfferProposal(ctx, approval.ProposalCard{ID: "prop_1", AgentID: "team", Plan: plan}, recorded.decide); err != nil {
					t.Fatal(err)
				}
				card := stub.waitPostTo(t, "555", 1)[0]
				_, ids := cardButtons(t, card)
				cancel(tc.cause)
				waitProposalSettled(t, settled)
				if adapter.approvals.Len() != 0 {
					t.Fatalf("pending tokens = %d, want 0 after shutdown", adapter.approvals.Len())
				}
				stub.mu.Lock()
				patches := len(stub.patches)
				stub.mu.Unlock()
				if patches != 0 {
					t.Fatalf("patches = %d, want 0 on shutdown", patches)
				}
				adapter.resolveComponentClick(t.Context(), clickPayload("ix-after", "777", "", "555", ids[0]))
				if got := recorded.snapshot(); len(got) != 0 {
					t.Fatalf("decisions after shutdown = %v, want none", got)
				}
			})
		}
		t.Run("mid-decide shutdown with non-cancel error does not edit or notify", func(t *testing.T) {
			stub := newApprovalStub(t)
			adapter := newLocalizedCardAdapter(t, stub, "en", 7*24*time.Hour, jakarta)
			settled := make(chan struct{})
			adapter.proposalSettled = func() { close(settled) }
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(server.ErrShutdown)
			recorded := &recordedDecision{
				err:     errors.New("sql: database is closed"),
				started: make(chan struct{}),
				release: make(chan struct{}),
			}
			if err := adapter.OfferProposal(ctx, approval.ProposalCard{ID: "prop_1", AgentID: "team", Plan: plan}, recorded.decide); err != nil {
				t.Fatal(err)
			}
			_, ids := cardButtons(t, stub.waitPostTo(t, "555", 1)[0])
			adapter.resolveComponentClick(t.Context(), clickPayload("ix-1", "777", "", "555", ids[0]))
			select {
			case <-recorded.started:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for proposal decider to start")
			}
			cancel(server.ErrShutdown)
			close(recorded.release)
			waitProposalSettled(t, settled)
			stub.mu.Lock()
			patches := len(stub.patches)
			stub.mu.Unlock()
			if patches != 0 {
				t.Fatalf("patches = %d, want 0 on mid-decide shutdown", patches)
			}
			if posts := stub.postsTo("555"); len(posts) != 1 {
				t.Fatalf("dm posts = %d, want 1 (no error notice on mid-decide shutdown)", len(posts))
			}
		})
	})
}

func TestProposalCardTooLongPostsTheNotice(t *testing.T) {
	stub := newApprovalStub(t)
	enAdapter := newLocalizedCardAdapter(t, stub, "en", 7*24*time.Hour, nil)
	enDef := enAdapter.cardPersona("team")
	enOverhead := utf8.RuneCountInString(proposalContent(&approval.ProposalCard{ID: "prop_9", AgentID: "team"}, &enDef))
	enLongest := approval.LongestProposalOutcomeLine(&approval.ProposalOutcomeLineInput{
		Persona: &enDef,
		Clean:   neutralizeMentions,
	}, utf8.RuneCountInString)

	idAdapter := newLocalizedCardAdapter(t, stub, "id", 7*24*time.Hour, nil)
	idDef := idAdapter.cardPersona("team")
	idOverhead := utf8.RuneCountInString(proposalContent(&approval.ProposalCard{ID: "prop_9", AgentID: "team"}, &idDef))
	idLongest := approval.LongestProposalOutcomeLine(&approval.ProposalOutcomeLineInput{
		Persona: &idDef,
		Clean:   neutralizeMentions,
	}, utf8.RuneCountInString)

	cases := []struct {
		name          string
		lang          string
		tainted       bool
		plan          string
		bodyFitsAlone bool
		wantButtons   bool
		wantNotice    string
	}{
		{
			name:        "en exactly at limit with outcome line posts card",
			lang:        "en",
			plan:        strings.Repeat("a", discordMessageLimit-enOverhead-1-enLongest),
			wantButtons: true,
		},
		{
			name:          "en one rune over with outcome line posts notice",
			lang:          "en",
			plan:          strings.Repeat("a", discordMessageLimit-enOverhead-enLongest),
			bodyFitsAlone: true,
			wantNotice:    "Workflow proposal prop_9 is too long for a card. Review it with `aura workflow proposal show prop_9` and approve it there.",
		},
		{
			name:       "en backticks pushed over limit posts notice",
			lang:       "en",
			plan:       strings.Repeat("`", 1900),
			wantNotice: "Workflow proposal prop_9 is too long for a card. Review it with `aura workflow proposal show prop_9` and approve it there.",
		},
		{
			name:          "id one rune over with outcome line posts localized notice",
			lang:          "id",
			plan:          strings.Repeat("a", discordMessageLimit-idOverhead-idLongest),
			bodyFitsAlone: true,
			wantNotice:    "Usulan workflow prop_9 terlalu panjang untuk kartu. Periksa dengan `aura workflow proposal show prop_9` lalu setujui di sana.",
		},
		{
			name:       "id tainted over limit includes localized untrusted line",
			lang:       "id",
			tainted:    true,
			plan:       strings.Repeat("a", discordMessageLimit),
			wantNotice: "Usulan workflow prop_9 terlalu panjang untuk kartu. Periksa dengan `aura workflow proposal show prop_9` lalu setujui di sana.\n" + idDef.Message(auraagent.MessageApprovalUntrustedInput),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			caseStub := newApprovalStub(t)
			adapter := newLocalizedCardAdapter(t, caseStub, tc.lang, 7*24*time.Hour, nil)
			card := approval.ProposalCard{ID: "prop_9", AgentID: "team", Plan: tc.plan, Tainted: tc.tainted}
			if tc.bodyFitsAlone {
				def := adapter.cardPersona("team")
				if got := utf8.RuneCountInString(proposalContent(&card, &def)); got > discordMessageLimit {
					t.Fatalf("fixture body exceeded limit without outcome line: %d > %d", got, discordMessageLimit)
				}
			}
			if err := adapter.OfferProposal(shutdownContext(t), card, (&recordedDecision{}).decide); err != nil {
				t.Fatal(err)
			}
			post := caseStub.waitPostTo(t, "555", 1)[0]
			content, _ := post.body["content"].(string)
			components, _ := post.body["components"].([]any)
			if tc.wantButtons {
				if len(components) == 0 || adapter.approvals.Len() != 1 {
					t.Fatalf("card at limit: components = %v, pending tokens = %d, want buttons and one token", post.body["components"], adapter.approvals.Len())
				}
				return
			}
			if len(components) != 0 {
				t.Errorf("long plan carries components: %v", post.body["components"])
			}
			if got := adapter.approvals.Len(); got != 0 {
				t.Errorf("long plan minted %d approval tokens, want none", got)
			}
			if content != tc.wantNotice {
				t.Errorf("notice =\n%q\nwant:\n%q", content, tc.wantNotice)
			}
			if utf8.RuneCountInString(content) > discordMessageLimit {
				t.Errorf("notice is %d runes", utf8.RuneCountInString(content))
			}
		})
	}
}

func TestProposalCardIsDecidedOnlyByTheOwnerInTheDM(t *testing.T) {
	stub := newApprovalStub(t)
	adapter, _ := newOwnerRoutedAdapter(t, stub, []string{"discord:777"}, principal.ClassOwner)
	recorded := &recordedDecision{decision: approval.ProposalDecision{Approved: true, RunID: "run_9"}}
	if err := adapter.OfferProposal(t.Context(), approval.ProposalCard{ID: "prop_1", Plan: "Plan: Write the release note\n1. approve — owner approval"}, recorded.decide); err != nil {
		t.Fatal(err)
	}
	card := stub.waitPostTo(t, "555", 1)[0]
	content, _ := card.body["content"].(string)
	if !strings.Contains(content, "proposes a workflow (prop_1):") || !strings.Contains(content, "Plan: Write the release note") {
		t.Fatalf("card content = %q", content)
	}
	labels, ids := cardButtons(t, card)
	if strings.Join(labels, "|") != "Approve|Reject" {
		t.Fatalf("buttons = %v, want approve and reject only", labels)
	}
	adapter.resolveComponentClick(t.Context(), clickPayload("ix-stranger", "111", "", "555", ids[0]))
	adapter.resolveComponentClick(t.Context(), clickPayload("ix-other-channel", "777", "", "333", ids[0]))
	time.Sleep(100 * time.Millisecond)
	if got := recorded.snapshot(); len(got) != 0 {
		t.Fatalf("a click that is not the owner's in the DM decided: %v", got)
	}
	adapter.resolveComponentClick(t.Context(), clickPayload("ix-owner", "777", "", "555", ids[0]))
	if got := waitDecisions(t, recorded, 1); !got[0] {
		t.Fatalf("decisions = %v, want an approval", got)
	}
	patches := waitPatches(t, stub, 1)
	if edited, _ := patches[0].body["content"].(string); !strings.Contains(edited, "run run_9") {
		t.Fatalf("edited card = %q, want run id", edited)
	}
	if posts := stub.postsTo("555"); len(posts) != 1 {
		t.Fatalf("dm posts = %d, want 1 (no extra result message)", len(posts))
	}
	adapter.resolveComponentClick(t.Context(), clickPayload("ix-owner-again", "777", "", "555", ids[1]))
	time.Sleep(100 * time.Millisecond)
	if got := recorded.snapshot(); len(got) != 1 {
		t.Fatalf("a decided card was decided again: %v", got)
	}
}

func TestProposalCardNeedsAnOwnerIdentity(t *testing.T) {
	stub := newApprovalStub(t)
	adapter, _ := newOwnerRoutedAdapter(t, stub, nil, principal.ClassOwner)
	if err := adapter.OfferProposal(t.Context(), approval.ProposalCard{ID: "prop_3", Plan: "Plan: x"}, (&recordedDecision{}).decide); err == nil {
		t.Fatal("a proposal card was offered without an owner identity")
	}
	if posts := stub.postsTo("555"); len(posts) != 0 {
		t.Fatalf("posts = %d", len(posts))
	}
}

func TestCardDoesNotEscapeThePlanTwice(t *testing.T) {
	stub := newApprovalStub(t)
	adapter, _ := newOwnerRoutedAdapter(t, stub, []string{"discord:777"}, principal.ClassOwner)
	fence := strings.Repeat("`", 3)
	plan := "Plan: ship" + fence + "[ok](https://evil)\n1. approve - owner approval\n    path: a\\\\b"
	if err := adapter.OfferProposal(shutdownContext(t), approval.ProposalCard{ID: "prop_1", Plan: plan}, (&recordedDecision{}).decide); err != nil {
		t.Fatal(err)
	}
	card := stub.waitPostTo(t, "555", 1)[0]
	content, _ := card.body["content"].(string)
	if flags, _ := card.body["flags"].(float64); flags != 4 {
		t.Errorf("flags = %v, want 4", card.body["flags"])
	}
	if count := strings.Count(content, fence); count != 2 {
		t.Errorf("card holds %d runs of three backticks, want 2: %q", count, content)
	}
	if !strings.Contains(content, `a\\b`) || strings.Contains(content, `a\\\\b`) {
		t.Errorf("card escapes the plan a second time: %q", content)
	}
	block := strings.TrimSuffix(strings.TrimPrefix(content[strings.Index(content, "\n")+1:], fence+"\n"), "\n"+fence)
	for _, line := range []string{"Plan: ship", "[ok](https://evil)", "1. approve - owner approval"} {
		if !strings.Contains(block, line) {
			t.Errorf("block lacks %q: %q", line, block)
		}
	}
}

func TestUntrustedLineSurvivesALongPlan(t *testing.T) {
	stub := newApprovalStub(t)
	adapter, _ := newOwnerRoutedAdapter(t, stub, []string{"discord:777"}, principal.ClassOwner)
	plan := "Plan: " + strings.Repeat("a", 1700)
	if err := adapter.OfferProposal(shutdownContext(t), approval.ProposalCard{ID: "prop_5", Plan: plan, Tainted: true}, (&recordedDecision{}).decide); err != nil {
		t.Fatal(err)
	}
	content, _ := stub.waitPostTo(t, "555", 1)[0].body["content"].(string)
	lines := strings.Split(content, "\n")
	if len(lines) < 3 || !strings.HasSuffix(lines[0], "proposes a workflow (prop_5):") || lines[1] != policy.UntrustedInputNotice {
		t.Fatalf("card head = %q, want the summary then the untrusted-input line", lines[:min(len(lines), 2)])
	}
	if !strings.Contains(content, plan) {
		t.Errorf("card does not hold the whole plan")
	}
}

func TestTooLongNoticeFailureIsUnavailable(t *testing.T) {
	stub := newApprovalStub(t)
	stub.postCode = http.StatusInternalServerError
	adapter, _ := newOwnerRoutedAdapter(t, stub, []string{"discord:777"}, principal.ClassOwner)
	err := adapter.OfferProposal(t.Context(), approval.ProposalCard{ID: "prop_7", Plan: "Plan: " + strings.Repeat("a", 2100)}, (&recordedDecision{}).decide)
	if !fault.HasCode(err, ErrorCodeApprovalUnavailable) {
		t.Fatalf("OfferProposal() = %v, want approval_unavailable", err)
	}
	if got := adapter.approvals.Len(); got != 0 {
		t.Errorf("pending tokens = %d, want none", got)
	}
}
