package approval

import (
	"testing"
	"time"
	"unicode/utf8"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	policy "github.com/anggasct/aura/internal/platform/approval"
)

func TestProposalHeadingUsesLocalizedSummaryAndUntrustedLine(t *testing.T) {
	en := builtPersona(t, "en", "Ops", nil)
	id := builtPersona(t, "id", "Ops", nil)
	cases := []struct {
		name string
		card ProposalCard
		opts CardOptions
		want string
	}{
		{
			name: "en trusted input",
			card: ProposalCard{ID: "prop_1"},
			opts: CardOptions{Persona: &en},
			want: "Ops proposes a workflow (prop_1):",
		},
		{
			name: "en untrusted input",
			card: ProposalCard{ID: "prop_1", Tainted: true},
			opts: CardOptions{Persona: &en},
			want: "Ops proposes a workflow (prop_1):\n" + policy.UntrustedInputNotice,
		},
		{
			name: "id trusted input",
			card: ProposalCard{ID: "prop_1"},
			opts: CardOptions{Persona: &id},
			want: "Ops mengusulkan workflow (prop_1):",
		},
		{
			name: "id untrusted input",
			card: ProposalCard{ID: "prop_1", Tainted: true},
			opts: CardOptions{Persona: &id},
			want: "Ops mengusulkan workflow (prop_1):\n" + id.Message(auraagent.MessageApprovalUntrustedInput),
		},
		{
			name: "fallback to agent id then default name",
			card: ProposalCard{ID: "prop_1", AgentID: "ops"},
			want: "ops proposes a workflow (prop_1):",
		},
		{
			name: "default name without persona or agent id",
			card: ProposalCard{ID: "prop_1"},
			want: auraagent.DefaultName + " proposes a workflow (prop_1):",
		},
		{
			name: "identifier with control characters",
			card: ProposalCard{ID: "prop\n1"},
			opts: CardOptions{Persona: &en},
			want: "Ops proposes a workflow (prop\\n1):",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ProposalHeading(&tc.card, tc.opts); got != tc.want {
				t.Fatalf("ProposalHeading() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestProposalTooLongNoticeLocalizesAndQuotesTheCommand(t *testing.T) {
	en := builtPersona(t, "en", "Ops", nil)
	id := builtPersona(t, "id", "Ops", nil)
	cases := []struct {
		name  string
		card  ProposalCard
		quote string
		opts  CardOptions
		want  string
	}{
		{
			name:  "en backticked command",
			card:  ProposalCard{ID: "prop_2"},
			quote: "`",
			opts:  CardOptions{Persona: &en},
			want:  "Workflow proposal prop_2 is too long for a card. Review it with `aura workflow proposal show prop_2` and approve it there.",
		},
		{
			name: "en bare command",
			card: ProposalCard{ID: "prop_2"},
			opts: CardOptions{Persona: &en},
			want: "Workflow proposal prop_2 is too long for a card. Review it with aura workflow proposal show prop_2 and approve it there.",
		},
		{
			name: "en untrusted input",
			card: ProposalCard{ID: "prop_2", Tainted: true},
			opts: CardOptions{Persona: &en},
			want: "Workflow proposal prop_2 is too long for a card. Review it with aura workflow proposal show prop_2 and approve it there.\n" + policy.UntrustedInputNotice,
		},
		{
			name:  "id backticked command",
			card:  ProposalCard{ID: "prop_2"},
			quote: "`",
			opts:  CardOptions{Persona: &id},
			want:  "Usulan workflow prop_2 terlalu panjang untuk kartu. Periksa dengan `aura workflow proposal show prop_2` lalu setujui di sana.",
		},
		{
			name: "id bare command with untrusted input",
			card: ProposalCard{ID: "prop_2", Tainted: true},
			opts: CardOptions{Persona: &id},
			want: "Usulan workflow prop_2 terlalu panjang untuk kartu. Periksa dengan aura workflow proposal show prop_2 lalu setujui di sana.\n" + id.Message(auraagent.MessageApprovalUntrustedInput),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ProposalTooLongNotice(&tc.card, tc.quote, tc.opts); got != tc.want {
				t.Fatalf("ProposalTooLongNotice() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRenderProposalOutcomeLineFormatsDateTimeAndRunID(t *testing.T) {
	jakarta, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	en := builtPersona(t, "en", "Ops", nil)
	id := builtPersona(t, "id", "Ops", nil)
	at := time.Date(2026, 11, 28, 14, 5, 0, 0, time.UTC)
	cases := []struct {
		name string
		in   ProposalOutcomeLineInput
		want string
	}{
		{
			name: "en approved in timezone",
			in:   ProposalOutcomeLineInput{Persona: &en, Outcome: CardOutcomeApproved, RunID: "run_9", At: at, Location: jakarta},
			want: "✅ Approved · run run_9 · 2026-11-28 21:05",
		},
		{
			name: "en approved in UTC",
			in:   ProposalOutcomeLineInput{Persona: &en, Outcome: CardOutcomeApproved, RunID: "run_9", At: at},
			want: "✅ Approved · run run_9 · 2026-11-28 14:05 UTC",
		},
		{
			name: "id approved in timezone",
			in:   ProposalOutcomeLineInput{Persona: &id, Outcome: CardOutcomeApproved, RunID: "run_9", At: at, Location: jakarta},
			want: "✅ Disetujui · run run_9 · 2026-11-28 21:05",
		},
		{
			name: "en rejected",
			in:   ProposalOutcomeLineInput{Persona: &en, Outcome: CardOutcomeRejected, At: at, Location: jakarta},
			want: "❌ Rejected · 2026-11-28 21:05",
		},
		{
			name: "id expired in UTC",
			in:   ProposalOutcomeLineInput{Persona: &id, Outcome: CardOutcomeExpired, At: at},
			want: "⌛ Kedaluwarsa · 2026-11-28 14:05 UTC",
		},
		{
			name: "en cancelled",
			in:   ProposalOutcomeLineInput{Persona: &en, Outcome: CardOutcomeCancelled, At: at, Location: jakarta},
			want: "⏹ Cancelled · 2026-11-28 21:05",
		},
		{
			name: "en undecided",
			in:   ProposalOutcomeLineInput{Persona: &en, Outcome: CardOutcomeUndecided, At: at, Location: jakarta},
			want: "⚠️ Could not be decided · 2026-11-28 21:05",
		},
		{
			name: "id undecided",
			in:   ProposalOutcomeLineInput{Persona: &id, Outcome: CardOutcomeUndecided, At: at, Location: jakarta},
			want: "⚠️ Tidak bisa diputuskan · 2026-11-28 21:05",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RenderProposalOutcomeLine(&tc.in); got != tc.want {
				t.Fatalf("RenderProposalOutcomeLine() = %q, want %q", got, tc.want)
			}
		})
	}
	longest := LongestProposalOutcomeLine(&ProposalOutcomeLineInput{Persona: &en}, utf8.RuneCountInString)
	approved := utf8.RuneCountInString(RenderProposalOutcomeLine(&ProposalOutcomeLineInput{
		Persona: &en,
		Outcome: CardOutcomeApproved,
		RunID:   sampleProposalRunID,
		At:      at,
	}))
	if longest < approved {
		t.Fatalf("LongestProposalOutcomeLine() = %d, want at least %d", longest, approved)
	}
}

func TestProposalCardTTLIsOneDay(t *testing.T) {
	if got := ProposalCardTTL.Hours(); got != 24 {
		t.Fatalf("ProposalCardTTL = %v hours, want 24", got)
	}
}
