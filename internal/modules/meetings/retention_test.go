package meetings

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type recordingPublisher struct {
	mu     sync.Mutex
	events []MeetingEvent
}

func (p *recordingPublisher) PublishMeetingEvent(_ context.Context, ev *MeetingEvent) error {
	p.mu.Lock()
	p.events = append(p.events, *ev)
	p.mu.Unlock()
	return nil
}

func (p *recordingPublisher) hasType(t string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, ev := range p.events {
		if ev.Type == t {
			return true
		}
	}
	return false
}

type recordingCleaners struct {
	erasedMemory []string
	deletedAudio []string
}

func (c *recordingCleaners) EraseMeetingMemory(_ context.Context, _, meetingID string) error {
	c.erasedMemory = append(c.erasedMemory, meetingID)
	return nil
}

func (c *recordingCleaners) DeleteAudioArtifact(_ context.Context, artifactID string) error {
	c.deletedAudio = append(c.deletedAudio, artifactID)
	return nil
}

func TestLimitsRetentionReaperAndCascadeErase(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	cfg := Default()
	cfg.Enabled = true
	cfg.MaxSessionCostMicros = 1000
	cfg.MaxDuration = configkit.Duration(30 * time.Minute)
	cfg.WarningBeforeLimit = configkit.Duration(5 * time.Minute)
	cfg.DefaultRetention = configkit.Duration(24 * time.Hour)

	pub := &recordingPublisher{}
	cleaners := &recordingCleaners{}
	capture := &recordingCaptureProvider{mode: CaptureModeLocalDevice}
	svc, err := NewService(&ServiceOptions{
		Config:        cfg,
		Store:         store,
		LocalCapture:  capture,
		Publisher:     pub,
		MemoryCleaner: cleaners,
		AudioCleaner:  cleaners,
		Clock:         clock,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	m, err := svc.StartMeeting(t.Context(), &StartMeetingRequest{
		OwnerID:     "owner-1",
		Title:       "Budget Limited Call",
		CaptureMode: CaptureModeLocalDevice,
		DeviceID:    "dev-1",
		Consent: ConsentAttestation{
			JurisdictionMode:     JurisdictionAllParty,
			ParticipantsNotified: true,
			AllPartyConfirmed:    true,
			DisclosureMethod:     DisclosureVerbalRoom,
		},
	})
	if err != nil {
		t.Fatalf("StartMeeting: %v", err)
	}
	if m.RetainAudio || m.AudioArtifactID != "" {
		t.Fatalf("expected default retain_audio=false with zero audio artifacts")
	}

	if _, err := svc.IngestSegment(t.Context(), "owner-1", m.ID, "Owner", true, 0, 2000, "First segment", 0.9, "local", EgressZoneLocal, 850); err != nil {
		t.Fatalf("IngestSegment 85%% budget: %v", err)
	}
	if !pub.hasType(FrameTypeBudgetWarning) {
		t.Fatalf("expected meeting.budget.warning at >=80%% budget")
	}

	if _, err := svc.IngestSegment(t.Context(), "owner-1", m.ID, "Owner", true, 2000, 4000, "Second segment", 0.9, "local", EgressZoneLocal, 200); err != nil {
		t.Fatalf("IngestSegment over budget: %v", err)
	}
	detail, err := svc.GetMeetingDetail(t.Context(), "owner-1", m.ID)
	if err != nil {
		t.Fatalf("GetMeetingDetail: %v", err)
	}
	if detail.Meeting.Status != StatusStoppedLimit {
		t.Fatalf("expected status stopped_limit after budget cap, got %s", detail.Meeting.Status)
	}

	now = now.Add(48 * time.Hour)
	reaped, err := svc.ReapExpired(t.Context())
	if err != nil {
		t.Fatalf("ReapExpired: %v", err)
	}
	if reaped != 1 {
		t.Fatalf("expected retention reaper to remove 1 expired meeting, got %d", reaped)
	}
	if _, err := svc.GetMeetingDetail(t.Context(), "owner-1", m.ID); !fault.HasCode(err, ErrorCodeNotFound) {
		t.Fatalf("expected expired meeting to be erased, got %v", err)
	}
	if len(cleaners.erasedMemory) != 1 || cleaners.erasedMemory[0] != m.ID {
		t.Fatalf("expected linked memory cleanup on erase, got %v", cleaners.erasedMemory)
	}
}
