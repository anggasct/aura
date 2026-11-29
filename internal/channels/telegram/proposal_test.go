package telegram

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf16"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	policy "github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/server"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
)

type proposalRecorder struct {
	mu       sync.Mutex
	got      []bool
	decision approval.ProposalDecision
	err      error
	started  chan struct{}
	release  chan struct{}
}

func (r *proposalRecorder) decide(_ context.Context, approved bool) (approval.ProposalDecision, error) {
	r.mu.Lock()
	r.got = append(r.got, approved)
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

func (r *proposalRecorder) decisions() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}

type failingTransport struct {
	err error
}

func (t failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, t.err
}

func unitsOf(text string) int {
	return len(utf16.Encode([]rune(text)))
}

func planOfUnits(units int) string {
	plan := "Plan: "
	remaining := units - unitsOf(plan)
	return plan + strings.Repeat("\U0001F600", remaining/2) + strings.Repeat("a", remaining%2)
}

func entityFields(t *testing.T, body map[string]any) []map[string]any {
	t.Helper()
	raw, _ := body["entities"].([]any)
	entities := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		entity, _ := item.(map[string]any)
		entities = append(entities, entity)
	}
	return entities
}

func mustOffer(t *testing.T, rig *approvalRig, card approval.ProposalCard, recorded *proposalRecorder) postedCard {
	t.Helper()
	if err := rig.adapter.OfferProposal(t.Context(), card, recorded.decide); err != nil {
		t.Fatalf("OfferProposal() = %v", err)
	}
	return rig.mustCard(t, 1)
}

func TestProposalCardLayout(t *testing.T) {
	plan := "Plan: ship https://example.com/x?a=1 to @release_bot with #urgent \U0001F680 now\n1. approve - owner approval"
	enDef := localizedPersona(t, "en", "Aura 🤖✨")
	idDef := localizedPersona(t, "id", "Aura 🤖✨")
	cases := []struct {
		name        string
		def         auraagent.Definition
		tainted     bool
		wantHead    string
		wantButtons []string
	}{
		{
			name:        "en trusted input",
			def:         enDef,
			wantHead:    "Aura 🤖✨ proposes a workflow (prop_1):\n",
			wantButtons: []string{"Approve", "Reject"},
		},
		{
			name:        "en untrusted input",
			def:         enDef,
			tainted:     true,
			wantHead:    "Aura 🤖✨ proposes a workflow (prop_1):\n" + policy.UntrustedInputNotice + "\n",
			wantButtons: []string{"Approve", "Reject"},
		},
		{
			name:        "id trusted input",
			def:         idDef,
			wantHead:    "Aura 🤖✨ mengusulkan workflow (prop_1):\n",
			wantButtons: []string{"Izinkan", "Tolak"},
		},
		{
			name:        "id untrusted input",
			def:         idDef,
			tainted:     true,
			wantHead:    "Aura 🤖✨ mengusulkan workflow (prop_1):\n" + idDef.Message(auraagent.MessageApprovalUntrustedInput) + "\n",
			wantButtons: []string{"Izinkan", "Tolak"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newApprovalRig(t, accessOpts{definition: tc.def})
			synctest.Test(t, func(t *testing.T) {
				card := mustOffer(t, rig, approval.ProposalCard{ID: "prop_1", AgentID: testPersona, Plan: plan, Tainted: tc.tainted}, &proposalRecorder{})
				body := rig.h.api.bodies("sendMessage")[0]
				if card.chatID != ownerUserID || card.threadID != 0 {
					t.Fatalf("card posted to %d/%d, want the owner's private chat", card.chatID, card.threadID)
				}
				if _, present := body["parse_mode"]; present {
					t.Errorf("card carries parse_mode %v", body["parse_mode"])
				}
				if previews, _ := body["link_preview_options"].(map[string]any); previews["is_disabled"] != true {
					t.Errorf("link previews are not disabled: %v", body["link_preview_options"])
				}
				if card.text != tc.wantHead+plan {
					t.Fatalf("card text = %q, want %q", card.text, tc.wantHead+plan)
				}
				entities := entityFields(t, body)
				if len(entities) != 1 || entities[0]["type"] != entityPre {
					t.Fatalf("entities = %v, want exactly one pre entity", entities)
				}
				for _, entity := range entities {
					if entity["type"] == entityExpandableBlockquote {
						t.Errorf("proposal card must not use expandable_blockquote: %v", entities)
					}
				}
				rawOffset, _ := entities[0]["offset"].(float64)
				rawLength, _ := entities[0]["length"].(float64)
				offset, length := int(rawOffset), int(rawLength)
				units := utf16.Encode([]rune(card.text))
				if covered := string(utf16.Decode(units[offset : offset+length])); covered != plan || offset+length != len(units) {
					t.Errorf("pre entity covers %q at %d+%d of %d units, want exactly the plan", covered, offset, length, len(units))
				}
				var gotButtons []string
				for _, button := range card.buttons {
					gotButtons = append(gotButtons, button.text)
					if _, _, _, ok := approval.ParseCallbackData(button.data); !ok || len(button.data) > 64 {
						t.Errorf("callback data %q is unparsable or over 64 bytes", button.data)
					}
				}
				if !slices.Equal(gotButtons, tc.wantButtons) {
					t.Fatalf("card buttons = %v, want %v", gotButtons, tc.wantButtons)
				}
			})
		})
	}
}

func TestProposalCardIsEditedAfterTheDecision(t *testing.T) {
	jakarta, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	plan := "Plan: ship release\n1. approve - owner approval"
	cases := []struct {
		name        string
		lang        string
		loc         *time.Location
		action      string
		decision    approval.ProposalDecision
		decideErr   error
		wantLine    string
		wantNotices []string
	}{
		{
			name:     "en approve with run id in owner timezone",
			lang:     "en",
			loc:      jakarta,
			action:   "approve",
			decision: approval.ProposalDecision{Approved: true, RunID: "run_9"},
			wantLine: "✅ Approved · run run_9 · 2000-01-01 21:05",
		},
		{
			name:     "en approve with run id in UTC",
			lang:     "en",
			loc:      nil,
			action:   "approve",
			decision: approval.ProposalDecision{Approved: true, RunID: "run_9"},
			wantLine: "✅ Approved · run run_9 · 2000-01-01 14:05 UTC",
		},
		{
			name:     "id approve with run id in owner timezone",
			lang:     "id",
			loc:      jakarta,
			action:   "approve",
			decision: approval.ProposalDecision{Approved: true, RunID: "run_9"},
			wantLine: "✅ Disetujui · run run_9 · 2000-01-01 21:05",
		},
		{
			name:     "en reject",
			lang:     "en",
			loc:      jakarta,
			action:   "reject",
			decision: approval.ProposalDecision{Approved: false},
			wantLine: "❌ Rejected · 2000-01-01 21:05",
		},
		{
			name:     "id reject",
			lang:     "id",
			loc:      jakarta,
			action:   "reject",
			decision: approval.ProposalDecision{Approved: false},
			wantLine: "❌ Ditolak · 2000-01-01 21:05",
		},
		{
			name:     "id expiry in UTC",
			lang:     "id",
			loc:      nil,
			action:   "expiry",
			wantLine: "⌛ Kedaluwarsa · 2000-01-01 14:06 UTC",
		},
		{
			name:     "en context deadline exceeded in owner timezone",
			lang:     "en",
			loc:      jakarta,
			action:   "deadline",
			wantLine: "⌛ Expired · 2000-01-01 21:06",
		},
		{
			name:     "en cancel in owner timezone",
			lang:     "en",
			loc:      jakarta,
			action:   "cancel",
			wantLine: "⏹ Cancelled · 2000-01-01 21:05",
		},
		{
			name:        "en decider error",
			lang:        "en",
			loc:         jakarta,
			action:      "approve",
			decideErr:   errors.New("workflow_proposal_digest_mismatch: changed"),
			wantLine:    "⚠️ Could not be decided · 2000-01-01 21:05",
			wantNotices: []string{"proposal prop_1 could not be decided: workflow_proposal_digest_mismatch: changed"},
		},
		{
			name:        "id decider error",
			lang:        "id",
			loc:         jakarta,
			action:      "approve",
			decideErr:   errors.New("workflow_proposal_digest_mismatch: changed"),
			wantLine:    "⚠️ Tidak bisa diputuskan · 2000-01-01 21:05",
			wantNotices: []string{"proposal prop_1 could not be decided: workflow_proposal_digest_mismatch: changed"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := localizedPersona(t, tc.lang, "Aura")
			rig := newApprovalRig(t, accessOpts{
				definition:    def,
				ownerLocation: tc.loc,
			})
			if tc.action == "expiry" {
				rig.adapter.proposalTTL = time.Minute
			}
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(14*time.Hour + 5*time.Minute)
				var (
					ctx    context.Context
					cancel context.CancelFunc
				)
				if tc.action == "deadline" {
					ctx, cancel = context.WithTimeout(t.Context(), time.Minute)
				} else {
					ctx, cancel = context.WithCancel(t.Context())
				}
				defer cancel()
				recorded := &proposalRecorder{decision: tc.decision, err: tc.decideErr}
				gated := tc.action == "approve" || tc.action == "reject"
				var release func()
				if gated {
					recorded.started = make(chan struct{})
					recorded.release = make(chan struct{})
					var releaseOnce sync.Once
					release = func() { releaseOnce.Do(func() { close(recorded.release) }) }
					defer release()
				}
				if err := rig.adapter.OfferProposal(ctx, approval.ProposalCard{ID: "prop_1", AgentID: testPersona, Plan: plan}, recorded.decide); err != nil {
					t.Fatalf("OfferProposal() = %v", err)
				}
				card := rig.mustCard(t, 1)

				switch tc.action {
				case "approve":
					rig.press(t, "cb-1", ownerUserID, card, card.buttons[0].data)
				case "reject":
					rig.press(t, "cb-1", ownerUserID, card, card.buttons[1].data)
				case "expiry", "deadline":
					time.Sleep(time.Minute + time.Second)
					synctest.Wait()
				case "cancel":
					cancel()
					synctest.Wait()
				}
				if gated {
					<-recorded.started
					if got := len(rig.h.api.bodies("editMessageText")); got != 0 {
						t.Fatalf("editMessageText called %d times before decider returned", got)
					}
					if got := len(rig.h.api.bodies("editMessageReplyMarkup")); got != 0 {
						t.Fatalf("editMessageReplyMarkup called %d times before decider returned", got)
					}
					release()
					synctest.Wait()
				}

				edits := rig.h.api.bodies("editMessageText")
				if len(edits) != 1 {
					t.Fatalf("editMessageText calls = %d, want 1", len(edits))
				}
				gotText, _ := edits[0]["text"].(string)
				wantText := card.text + "\n" + tc.wantLine
				if gotText != wantText {
					t.Errorf("edited text =\n%q\nwant:\n%q", gotText, wantText)
				}
				if mode, _ := edits[0]["parse_mode"].(string); mode != "" {
					t.Errorf("edit parse_mode = %q, want empty", mode)
				}
				previews, _ := edits[0]["link_preview_options"].(map[string]any)
				if previews["is_disabled"] != true {
					t.Errorf("edit link_preview_options = %v, want is_disabled true", edits[0]["link_preview_options"])
				}
				markup, _ := edits[0]["reply_markup"].(map[string]any)
				rows, present := markup["inline_keyboard"].([]any)
				if !present || len(rows) != 0 {
					t.Errorf("edit reply_markup = %v, want empty inline_keyboard", markup)
				}
				entities := entityFields(t, edits[0])
				if len(entities) != 1 || entities[0]["type"] != entityPre {
					t.Fatalf("edit entities = %v, want 1 pre entity", entities)
				}
				entOffset, _ := entities[0]["offset"].(float64)
				entLen, _ := entities[0]["length"].(float64)
				if gotPlan := utf16Slice(gotText, int(entOffset), int(entLen)); gotPlan != plan {
					t.Errorf("edited pre entity covers %q, want %q", gotPlan, plan)
				}
				if got := len(rig.h.api.bodies("editMessageReplyMarkup")); got != 0 {
					t.Errorf("editMessageReplyMarkup calls = %d, want 0 when edit succeeds", got)
				}
				if got := noticesTo(rig, privateDest(ownerUserID)); !slices.Equal(got, tc.wantNotices) {
					t.Errorf("dm notices = %q, want %q", got, tc.wantNotices)
				}
			})
		})
	}

	t.Run("failing edit falls back to keyboard removal", func(t *testing.T) {
		rig := newApprovalRig(t, accessOpts{definition: localizedPersona(t, "en", "Aura")})
		synctest.Test(t, func(t *testing.T) {
			rig.h.api.failNextOn("editMessageText", apiFailure(http.StatusInternalServerError, 0))
			recorded := &proposalRecorder{decision: approval.ProposalDecision{Approved: true, RunID: "run_9"}}
			card := mustOffer(t, rig, approval.ProposalCard{ID: "prop_1", AgentID: testPersona, Plan: plan}, recorded)
			rig.press(t, "cb-1", ownerUserID, card, card.buttons[0].data)
			if got := len(rig.h.api.bodies("editMessageText")); got != 1 {
				t.Errorf("editMessageText calls = %d, want 1", got)
			}
			if got := len(rig.h.api.bodies("editMessageReplyMarkup")); got != 1 {
				t.Fatalf("fallback editMessageReplyMarkup calls = %d, want 1", got)
			}
		})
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
				rig := newApprovalRig(t, accessOpts{definition: localizedPersona(t, "en", "Aura")})
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithCancelCause(t.Context())
					defer cancel(nil)
					recorded := &proposalRecorder{}
					if err := rig.adapter.OfferProposal(ctx, approval.ProposalCard{ID: "prop_1", AgentID: testPersona, Plan: plan}, recorded.decide); err != nil {
						t.Fatalf("OfferProposal() = %v", err)
					}
					card := rig.mustCard(t, 1)
					cancel(tc.cause)
					synctest.Wait()
					if got := len(rig.h.api.bodies("editMessageText")); got != 0 {
						t.Errorf("editMessageText calls = %d, want 0 on shutdown", got)
					}
					if got := len(rig.h.api.bodies("editMessageReplyMarkup")); got != 0 {
						t.Errorf("editMessageReplyMarkup calls = %d, want 0 on shutdown", got)
					}
					if rig.adapter.approvals.Len() != 0 {
						t.Error("pending token kept after shutdown")
					}
					rig.press(t, "cb-after", ownerUserID, card, card.buttons[0].data)
					if got := recorded.decisions(); len(got) != 0 {
						t.Errorf("decisions after shutdown = %v, want none", got)
					}
					if got := rig.dropped(); !slices.Equal(got, []string{string(dropCallbackRejected)}) {
						t.Errorf("drop records = %v, want callback_rejected", got)
					}
				})
			})
		}
		t.Run("mid-decide shutdown with non-cancel error does not edit or notify", func(t *testing.T) {
			rig := newApprovalRig(t, accessOpts{definition: localizedPersona(t, "en", "Aura")})
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				recorded := &proposalRecorder{
					err:     errors.New("sql: database is closed"),
					started: make(chan struct{}),
					release: make(chan struct{}),
				}
				var releaseOnce sync.Once
				release := func() { releaseOnce.Do(func() { close(recorded.release) }) }
				defer release()
				if err := rig.adapter.OfferProposal(ctx, approval.ProposalCard{ID: "prop_1", AgentID: testPersona, Plan: plan}, recorded.decide); err != nil {
					t.Fatalf("OfferProposal() = %v", err)
				}
				card := rig.mustCard(t, 1)
				rig.press(t, "cb-1", ownerUserID, card, card.buttons[0].data)
				<-recorded.started
				cancel(server.ErrShutdown)
				release()
				synctest.Wait()
				if got := len(rig.h.api.bodies("editMessageText")); got != 0 {
					t.Errorf("editMessageText calls = %d, want 0 on mid-decide shutdown", got)
				}
				if got := noticesTo(rig, privateDest(ownerUserID)); len(got) != 0 {
					t.Errorf("dm notices = %q, want none on mid-decide shutdown", got)
				}
			})
		})
	})
}

func TestProposalCardTooLongPostsTheNotice(t *testing.T) {
	enDef := localizedPersona(t, "en", "Aura")
	idDef := localizedPersona(t, "id", "Aura")
	enHeadUnits := unitsOf("Aura proposes a workflow (prop_1):\n")
	enLongest := approval.LongestProposalOutcomeLine(&approval.ProposalOutcomeLineInput{Persona: &enDef}, utf16Len)
	idHeadUnits := unitsOf("Aura mengusulkan workflow (prop_1):\n")
	idLongest := approval.LongestProposalOutcomeLine(&approval.ProposalOutcomeLineInput{Persona: &idDef}, utf16Len)

	cases := []struct {
		name           string
		def            auraagent.Definition
		tainted        bool
		units          int
		bodyFitsAlone  bool
		wantNotice     string
		wantCardPosted bool
	}{
		{
			name:           "en exactly at limit with outcome line gets the card",
			def:            enDef,
			units:          messageLimit - enHeadUnits - 1 - enLongest,
			wantCardPosted: true,
		},
		{
			name:          "en one unit over with outcome line gets the notice",
			def:           enDef,
			units:         messageLimit - enHeadUnits - enLongest,
			bodyFitsAlone: true,
			wantNotice:    "Workflow proposal prop_1 is too long for a card. Review it with aura workflow proposal show prop_1 and approve it there.",
		},
		{
			name:       "en untrusted input keeps its line in the notice",
			def:        enDef,
			tainted:    true,
			units:      messageLimit,
			wantNotice: "Workflow proposal prop_1 is too long for a card. Review it with aura workflow proposal show prop_1 and approve it there.\n" + policy.UntrustedInputNotice,
		},
		{
			name:          "id one unit over with outcome line gets localized notice",
			def:           idDef,
			units:         messageLimit - idHeadUnits - idLongest,
			bodyFitsAlone: true,
			wantNotice:    "Usulan workflow prop_1 terlalu panjang untuk kartu. Periksa dengan aura workflow proposal show prop_1 lalu setujui di sana.",
		},
		{
			name:       "id untrusted input keeps localized untrusted line in the notice",
			def:        idDef,
			tainted:    true,
			units:      messageLimit,
			wantNotice: "Usulan workflow prop_1 terlalu panjang untuk kartu. Periksa dengan aura workflow proposal show prop_1 lalu setujui di sana.\n" + idDef.Message(auraagent.MessageApprovalUntrustedInput),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newApprovalRig(t, accessOpts{definition: tc.def})
			synctest.Test(t, func(t *testing.T) {
				plan := planOfUnits(tc.units)
				if len([]rune(plan)) >= messageLimit {
					t.Fatalf("plan has %d runes, the test needs astral runes to tell units from runes", len([]rune(plan)))
				}
				card := approval.ProposalCard{ID: "prop_1", AgentID: testPersona, Plan: plan, Tainted: tc.tainted}
				if tc.bodyFitsAlone {
					bodyText, _ := proposalCardText(&card, &tc.def)
					if utf16Len(bodyText) > messageLimit {
						t.Fatalf("fixture body exceeded limit without outcome line: %d > %d", utf16Len(bodyText), messageLimit)
					}
				}
				recorded := &proposalRecorder{}
				if err := rig.adapter.OfferProposal(t.Context(), card, recorded.decide); err != nil {
					t.Fatalf("OfferProposal() = %v", err)
				}
				synctest.Wait()
				sends := rig.h.api.bodies("sendMessage")
				if len(sends) != 1 {
					t.Fatalf("sends = %d, want 1", len(sends))
				}
				if tc.wantCardPosted {
					if sends[0]["reply_markup"] == nil || rig.adapter.approvals.Len() != 1 {
						t.Fatalf("a card at the limit has no keyboard or token: %v", sends[0])
					}
					return
				}
				text, _ := sends[0]["text"].(string)
				if text != tc.wantNotice || strings.Contains(text, "`") {
					t.Errorf("notice = %q, want %q without backticks", text, tc.wantNotice)
				}
				if sends[0]["reply_markup"] != nil || sends[0]["entities"] != nil {
					t.Errorf("notice carries a keyboard or entities: %v", sends[0])
				}
				if got := rig.adapter.approvals.Len(); got != 0 {
					t.Errorf("pending tokens = %d, want none", got)
				}
			})
		})
	}
}

func TestProposalCardTooLongNoticeFailureIsUnavailable(t *testing.T) {
	rig := newApprovalRig(t, accessOpts{})
	rig.h.api.failNextOn("sendMessage", apiFailure(http.StatusBadRequest, 0))
	synctest.Test(t, func(t *testing.T) {
		err := rig.adapter.OfferProposal(t.Context(), approval.ProposalCard{ID: "prop_1", Plan: planOfUnits(messageLimit + 10)}, (&proposalRecorder{}).decide)
		if !fault.HasCode(err, ErrorCodeApprovalUnavailable) {
			t.Fatalf("OfferProposal() = %v, want approval_unavailable", err)
		}
	})
}

func TestProposalCardNeedsATelegramOwner(t *testing.T) {
	cases := []struct {
		name   string
		owners []string
		token  string
	}{
		{"no telegram owner identity", []string{"discord:123456789012345678"}, testToken},
		{"no bot token", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := accessOpts{}
			if tc.owners != nil {
				owners, err := principal.NewResolver(tc.owners)
				if err != nil {
					t.Fatalf("NewResolver: %v", err)
				}
				opts.owners = owners
			}
			rig := newApprovalRig(t, opts)
			t.Setenv(testTokenEnv, tc.token)
			synctest.Test(t, func(t *testing.T) {
				err := rig.adapter.OfferProposal(t.Context(), approval.ProposalCard{ID: "prop_1", Plan: "Plan: x"}, (&proposalRecorder{}).decide)
				if !fault.HasCode(err, ErrorCodeApprovalUnavailable) {
					t.Fatalf("OfferProposal() = %v, want approval_unavailable", err)
				}
				if got := rig.h.api.count("sendMessage"); got != 0 {
					t.Errorf("sends = %d, want none", got)
				}
			})
		})
	}
}

func TestProposalCardDefinitiveSendFailuresAreUnavailableAndDropTheToken(t *testing.T) {
	cases := []struct {
		name  string
		setup func(rig *approvalRig)
	}{
		{"owner never started the bot", func(rig *approvalRig) {
			rig.h.api.failNextOn("sendMessage", describedFailure(http.StatusForbidden, "Forbidden: bot can't initiate conversation with a user", 0))
		}},
		{"bot api failure", func(rig *approvalRig) {
			rig.h.api.failNextOn("sendMessage", apiFailure(http.StatusInternalServerError, 0))
		}},
		{"dial failure", func(rig *approvalRig) {
			rig.adapter.bot.http = &http.Client{Transport: failingTransport{err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newApprovalRig(t, accessOpts{})
			tc.setup(rig)
			synctest.Test(t, func(t *testing.T) {
				err := rig.adapter.OfferProposal(t.Context(), approval.ProposalCard{ID: "prop_1", Plan: "Plan: x"}, (&proposalRecorder{}).decide)
				if !fault.HasCode(err, ErrorCodeApprovalUnavailable) || errors.Is(err, runtimechannelhost.ErrDeliveryAmbiguous) {
					t.Fatalf("OfferProposal() = %v, want a definitive approval_unavailable", err)
				}
				if rig.adapter.approvals.Len() != 0 {
					t.Error("pending token kept after the card failed")
				}
			})
		})
	}
}

func TestProposalCardWithoutAMessageIDDropsTheTokenAndIsAmbiguous(t *testing.T) {
	rig := newApprovalRig(t, accessOpts{})
	rig.h.api.failNextOn("sendMessage", func(w http.ResponseWriter) bool {
		writeOK(w, map[string]any{"message_id": 0})
		return true
	})
	synctest.Test(t, func(t *testing.T) {
		recorded := &proposalRecorder{}
		err := rig.adapter.OfferProposal(t.Context(), approval.ProposalCard{ID: "prop_1", Plan: "Plan: x"}, recorded.decide)
		if !errors.Is(err, runtimechannelhost.ErrDeliveryAmbiguous) {
			t.Fatalf("OfferProposal() = %v, want an ambiguous delivery", err)
		}
		if rig.adapter.approvals.Len() != 0 {
			t.Error("pending token kept after an ambiguous send")
		}
	})
}

func TestProposalCardTransportTimeoutIsAmbiguous(t *testing.T) {
	rig := newApprovalRig(t, accessOpts{})
	rig.adapter.bot.http = &http.Client{Transport: failingTransport{err: &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}}}
	synctest.Test(t, func(t *testing.T) {
		err := rig.adapter.OfferProposal(t.Context(), approval.ProposalCard{ID: "prop_1", Plan: "Plan: x"}, (&proposalRecorder{}).decide)
		if !errors.Is(err, runtimechannelhost.ErrDeliveryAmbiguous) {
			t.Fatalf("OfferProposal() = %v, want an ambiguous delivery", err)
		}
		if rig.adapter.approvals.Len() != 0 {
			t.Error("pending token kept after an ambiguous send")
		}
	})
}

func TestProposalCardIsDecidedOnlyByTheOwnerInTheDM(t *testing.T) {
	approved := []struct {
		name     string
		label    string
		accept   bool
		decision approval.ProposalDecision
	}{
		{"owner approves", "Approve", true, approval.ProposalDecision{Approved: true, RunID: "run_9"}},
		{"owner rejects", "Reject", false, approval.ProposalDecision{Approved: false}},
	}
	for _, tc := range approved {
		t.Run(tc.name, func(t *testing.T) {
			rig := newApprovalRig(t, accessOpts{})
			synctest.Test(t, func(t *testing.T) {
				recorded := &proposalRecorder{decision: tc.decision}
				card := mustOffer(t, rig, approval.ProposalCard{ID: "prop_1", Plan: "Plan: x"}, recorded)
				rig.press(t, "cb-1", ownerUserID, card, card.data(t, tc.label))
				if got := recorded.decisions(); !slices.Equal(got, []bool{tc.accept}) {
					t.Fatalf("decisions = %v, want [%v]", got, tc.accept)
				}
				assertOutcomeEdited(t, rig, card)
				if got := noticesTo(rig, privateDest(ownerUserID)); len(got) != 0 {
					t.Errorf("dm notices = %q, want none on success", got)
				}
				if got := rig.dropped(); len(got) != 0 {
					t.Errorf("drop records = %v, want none", got)
				}
			})
		})
	}

	topic := destination{chatID: groupChatID, threadID: forumTopic}
	rejected := []struct {
		name      string
		press     func(t *testing.T, rig *approvalRig, card postedCard)
		wantDrops int
	}{
		{"another user", func(t *testing.T, rig *approvalRig, card postedCard) {
			rig.press(t, "cb-bad", strangerID, card, card.data(t, "Approve"))
		}, 1},
		{"the owner in another chat", func(t *testing.T, rig *approvalRig, card postedCard) {
			rig.pressAt(t, "cb-bad", ownerUserID, destination{chatID: groupChatID}, card.messageID, card.data(t, "Approve"))
		}, 1},
		{"the owner in a forum topic", func(t *testing.T, rig *approvalRig, card postedCard) {
			rig.pressAt(t, "cb-bad", ownerUserID, topic, card.messageID, card.data(t, "Approve"))
		}, 1},
		{"a tampered mac", func(t *testing.T, rig *approvalRig, card postedCard) {
			rig.press(t, "cb-bad", ownerUserID, card, flipLast(card.data(t, "Approve")))
		}, 1},
		{"a standing action with a valid mac", func(t *testing.T, rig *approvalRig, card postedCard) {
			tokenID, _, _, _ := approval.ParseCallbackData(card.data(t, "Approve"))
			standing := approval.Binding{Actor: strconv.Itoa(ownerUserID), Scope: scopeOf(privateDest(ownerUserID)), Standing: true}
			data := rig.adapter.approvals.Callbacks(tokenID, &standing, time.Now().Add(rig.adapter.proposalTTL)).Standing
			rig.press(t, "cb-bad", ownerUserID, card, data)
		}, 1},
		{"a forged standing action", func(t *testing.T, rig *approvalRig, card postedCard) {
			rig.press(t, "cb-bad", ownerUserID, card, strings.Replace(card.data(t, "Approve"), ":a:", ":s:", 1))
		}, 1},
		{"a replayed callback id", func(t *testing.T, rig *approvalRig, card postedCard) {
			rig.press(t, "cb-bad", strangerID, card, card.data(t, "Approve"))
			rig.press(t, "cb-bad", ownerUserID, card, card.data(t, "Approve"))
		}, 2},
	}
	for _, tc := range rejected {
		t.Run(tc.name+" decides nothing", func(t *testing.T) {
			rig := newApprovalRig(t, accessOpts{})
			synctest.Test(t, func(t *testing.T) {
				recorded := &proposalRecorder{decision: approval.ProposalDecision{Approved: true, RunID: "run_9"}}
				card := mustOffer(t, rig, approval.ProposalCard{ID: "prop_1", Plan: "Plan: x"}, recorded)
				tc.press(t, rig, card)
				if got := recorded.decisions(); len(got) != 0 {
					t.Fatalf("decisions = %v, want none", got)
				}
				want := slices.Repeat([]string{string(dropCallbackRejected)}, tc.wantDrops)
				if got := rig.dropped(); !slices.Equal(got, want) {
					t.Fatalf("drop records = %v, want %v", got, want)
				}
				if rig.adapter.approvals.Len() != 1 {
					t.Error("a rejected callback consumed the pending token")
				}
				rig.press(t, "cb-good", ownerUserID, card, card.data(t, "Approve"))
				if got := recorded.decisions(); !slices.Equal(got, []bool{true}) {
					t.Errorf("decisions after the owner's own press = %v, want [true]", got)
				}
			})
		})
	}

	t.Run("a second press after a decision decides nothing", func(t *testing.T) {
		rig := newApprovalRig(t, accessOpts{})
		synctest.Test(t, func(t *testing.T) {
			recorded := &proposalRecorder{decision: approval.ProposalDecision{Approved: true, RunID: "run_9"}}
			card := mustOffer(t, rig, approval.ProposalCard{ID: "prop_1", Plan: "Plan: x"}, recorded)
			rig.press(t, "cb-1", ownerUserID, card, card.data(t, "Approve"))
			rig.press(t, "cb-2", ownerUserID, card, card.data(t, "Reject"))
			if got := recorded.decisions(); !slices.Equal(got, []bool{true}) {
				t.Fatalf("decisions = %v, want [true]", got)
			}
			if got := rig.dropped(); !slices.Equal(got, []string{string(dropCallbackRejected)}) {
				t.Errorf("drop records = %v, want one callback_rejected", got)
			}
		})
	})

	t.Run("a press after expiry decides nothing", func(t *testing.T) {
		rig := newApprovalRig(t, accessOpts{})
		rig.adapter.proposalTTL = time.Minute
		synctest.Test(t, func(t *testing.T) {
			recorded := &proposalRecorder{}
			card := mustOffer(t, rig, approval.ProposalCard{ID: "prop_1", Plan: "Plan: x"}, recorded)
			time.Sleep(2 * time.Minute)
			synctest.Wait()
			assertOutcomeEdited(t, rig, card)
			rig.press(t, "cb-late", ownerUserID, card, card.data(t, "Approve"))
			if got := recorded.decisions(); len(got) != 0 {
				t.Fatalf("decisions = %v, want none", got)
			}
			if got := rig.dropped(); !slices.Equal(got, []string{string(dropCallbackRejected)}) {
				t.Errorf("drop records = %v, want one callback_rejected", got)
			}
		})
	})
}

func TestProposalCardWaitEndsWhenTheContextIsCancelled(t *testing.T) {
	rig := newApprovalRig(t, accessOpts{})
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		recorded := &proposalRecorder{}
		if err := rig.adapter.OfferProposal(ctx, approval.ProposalCard{ID: "prop_1", Plan: "Plan: x"}, recorded.decide); err != nil {
			t.Fatalf("OfferProposal() = %v", err)
		}
		card := rig.mustCard(t, 1)
		cancel()
		synctest.Wait()
		assertOutcomeEdited(t, rig, card)
		if rig.adapter.approvals.Len() != 0 {
			t.Error("pending token kept after the wait ended")
		}
		if got := recorded.decisions(); len(got) != 0 {
			t.Errorf("decisions = %v, want none", got)
		}
	})
}
