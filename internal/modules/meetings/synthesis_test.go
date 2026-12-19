package meetings

import (
	"context"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type stubCalendarCorrelator struct {
	ctx *CalendarContext
}

func (c *stubCalendarCorrelator) MatchEvent(_ context.Context, _, _ string, _ time.Time) (*CalendarContext, error) {
	return c.ctx, nil
}

func TestCalendarCorrelationAndStructuredSynthesis(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	cal := &stubCalendarCorrelator{
		ctx: &CalendarContext{
			Provider: "google-calendar",
			EventRef: "evt-q4-plan",
			Title:    "Q4 Roadmap Review",
			Agenda:   "1. Launch timeline 2. Hiring plan",
			Attendees: []Attendee{
				{Name: "Alice", Email: "alice@example.com", IsSelf: true},
				{Name: "Bob", Email: "bob@example.com"},
			},
			Untrusted: true,
		},
	}
	wireLLM := &wireCapturingLLM{
		name: "local-llm",
		replyText: `{
			"executive_summary": "Aligned on Q4 launch date and follow-up email to Bob.",
			"decisions": [{"summary": "Ship beta on Nov 15", "owner": "Alice", "timestamp_ms": 12000}],
			"open_questions": [{"question": "Need legal signoff?", "asked_by": "Bob", "timestamp_ms": 25000}],
			"action_items": [{"task": "Send beta checklist", "owner": "Alice", "due_date": "2026-11-10", "timestamp_ms": 30000}],
			"followup_drafts": [
				{"kind": "email", "title": "Q4 Launch Recap", "recipients": ["bob@example.com"], "payload": {"subject": "Q4 Launch Recap", "body": "Hi Bob, confirming Nov 15."}},
				{"kind": "task", "title": "Draft beta checklist", "recipients": [], "payload": {"due": "2026-11-10"}}
			]
		}`,
	}
	synth, err := NewLLMSynthesizer(&LLMSynthesizerOptions{LocalLLM: wireLLM})
	if err != nil {
		t.Fatalf("NewLLMSynthesizer: %v", err)
	}
	capture := &recordingCaptureProvider{mode: CaptureModeLocalDevice}
	cfg := Default()
	cfg.Enabled = true
	svc, err := NewService(&ServiceOptions{
		Config:       cfg,
		Store:        store,
		LocalCapture: capture,
		Synthesizer:  synth,
		Calendar:     cal,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	m, err := svc.StartMeeting(t.Context(), &StartMeetingRequest{
		OwnerID:          "owner-1",
		CaptureMode:      CaptureModeLocalDevice,
		DeviceID:         "dev-1",
		CalendarEventRef: "evt-q4-plan",
		Consent: ConsentAttestation{
			JurisdictionMode:     JurisdictionAllParty,
			ParticipantsNotified: true,
			AllPartyConfirmed:    true,
			DisclosureMethod:     DisclosureCalendarNoticeAndVerbal,
		},
	})
	if err != nil {
		t.Fatalf("StartMeeting: %v", err)
	}
	if m.Title != "Q4 Roadmap Review" || m.CalendarProvider != "google-calendar" || len(m.Attendees) != 2 || !m.Tainted {
		t.Fatalf("expected correlated untrusted calendar context, got %+v", m)
	}

	if _, err := svc.IngestSegment(t.Context(), "owner-1", m.ID, "Owner", true, 12000, 18000, "Let us ship beta on Nov 15.", 0.96, "local", EgressZoneLocal, 0); err != nil {
		t.Fatalf("IngestSegment: %v", err)
	}

	res, err := svc.StopMeeting(t.Context(), "owner-1", m.ID, StopReasonNormal)
	if err != nil {
		t.Fatalf("StopMeeting: %v", err)
	}
	if res.Note == nil || res.Note.ExecutiveSummary == "" || len(res.Note.Decisions) != 1 || len(res.Note.OpenQuestions) != 1 || len(res.Note.ActionItems) != 1 {
		t.Fatalf("expected structured synthesis note, got %+v", res.Note)
	}
	if len(res.Drafts) != 2 {
		t.Fatalf("expected 2 dormant followup drafts, got %d", len(res.Drafts))
	}
	for _, d := range res.Drafts {
		if d.Status != FollowUpStatusDraft {
			t.Fatalf("expected dormant draft status, got %s", d.Status)
		}
	}
}
