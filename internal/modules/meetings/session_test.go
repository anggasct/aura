package meetings

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type recordingCaptureProvider struct {
	mode       CaptureMode
	mu         sync.Mutex
	started    int
	stopped    int
	stopReason string
	stopAt     time.Time
}

func (p *recordingCaptureProvider) Mode() CaptureMode { return p.mode }

func (p *recordingCaptureProvider) Start(_ context.Context, req *StartCaptureRequest) (*CaptureHandle, error) {
	p.mu.Lock()
	p.started++
	p.mu.Unlock()
	return &CaptureHandle{
		MeetingID: req.MeetingID,
		Mode:      p.mode,
		DeviceID:  req.DeviceID,
	}, nil
}

func (p *recordingCaptureProvider) Stop(_ context.Context, _ *CaptureHandle, reason string) error {
	p.mu.Lock()
	p.stopped++
	p.stopReason = reason
	p.stopAt = time.Now()
	p.mu.Unlock()
	return nil
}

func testLocalSTTRouter() *STTRouter {
	return NewSTTRouter(&STTRouterOptions{
		LocalSTT:             &stubSTTPort{providerID: "whisper-local", text: "ok", confidence: 0.95},
		LocalProviderID:      "whisper-local",
		MinSegmentConfidence: 0.45,
	})
}

func testValidConsent(t *testing.T, svc *Service, confidential bool, method string) ConsentAttestation {
	t.Helper()
	disc := svc.GetDisclosure(t.Context(), confidential, "en")
	return ConsentAttestation{
		JurisdictionMode:     JurisdictionAllParty,
		ParticipantsNotified: true,
		AllPartyConfirmed:    true,
		DisclosureMethod:     method,
		DisclosureHash:       disc.DisclosureHash,
		DisclosureLocale:     disc.DisclosureLocale,
	}
}

func TestConsentGateAndMidMeetingObjection(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	capture := &recordingCaptureProvider{mode: CaptureModeLocalDevice}
	cfg := Default()
	cfg.Enabled = true
	svc, err := NewService(&ServiceOptions{
		Config:       cfg,
		Store:        store,
		LocalCapture: capture,
		STTRouter:    testLocalSTTRouter(),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	_, err = svc.StartMeeting(t.Context(), &StartMeetingRequest{
		OwnerID:     "owner-1",
		Title:       "No Consent Meeting",
		CaptureMode: CaptureModeLocalDevice,
		DeviceID:    "dev-1",
		Consent: ConsentAttestation{
			JurisdictionMode:     JurisdictionAllParty,
			ParticipantsNotified: false,
			AllPartyConfirmed:    false,
			DisclosureMethod:     DisclosureVerbalRoom,
		},
	})
	if !fault.HasCode(err, ErrorCodeConsentRequired) {
		t.Fatalf("expected ErrorCodeConsentRequired when participants_notified=false, got %v", err)
	}

	_, err = svc.StartMeeting(t.Context(), &StartMeetingRequest{
		OwnerID:     "owner-1",
		Title:       "Missing All Party",
		CaptureMode: CaptureModeLocalDevice,
		DeviceID:    "dev-1",
		Consent: ConsentAttestation{
			JurisdictionMode:     JurisdictionAllParty,
			ParticipantsNotified: true,
			AllPartyConfirmed:    false,
			DisclosureMethod:     DisclosureVerbalRoom,
		},
	})
	if !fault.HasCode(err, ErrorCodeConsentRequired) {
		t.Fatalf("expected ErrorCodeConsentRequired when all_party_confirmed=false under all_party, got %v", err)
	}

	m, err := svc.StartMeeting(t.Context(), &StartMeetingRequest{
		OwnerID:     "owner-1",
		Title:       "Design Review",
		CaptureMode: CaptureModeLocalDevice,
		DeviceID:    "dev-1",
		Consent:     testValidConsent(t, svc, false, DisclosureVerbalRoom),
	})
	if err != nil {
		t.Fatalf("StartMeeting with valid consent: %v", err)
	}

	if _, err := svc.IngestSegment(t.Context(), "owner-1", m.ID, "Owner", true, 0, 2000, "Initial agenda check", 0.95, "local", EgressZoneLocal, 0); err != nil {
		t.Fatalf("IngestSegment: %v", err)
	}

	stopStarted := time.Now()
	res, err := svc.StopMeeting(t.Context(), "owner-1", m.ID, StopReasonParticipantObjection)
	elapsed := time.Since(stopStarted)
	if err != nil {
		t.Fatalf("StopMeeting objection: %v", err)
	}
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("objection stop took %v, expected < 500ms", elapsed)
	}
	if res.Meeting.Status != StatusStoppedObjection || !res.DispositionRequired {
		t.Fatalf("expected stopped_objection with disposition_required=true, got status=%s disp=%v", res.Meeting.Status, res.DispositionRequired)
	}
	capture.mu.Lock()
	stoppedCount := capture.stopped
	stopReason := capture.stopReason
	capture.mu.Unlock()
	if stoppedCount != 1 || stopReason != StopReasonParticipantObjection {
		t.Fatalf("expected CaptureProvider.Stop once with participant_objection, got count=%d reason=%q", stoppedCount, stopReason)
	}

	if _, err := svc.ResolveObjectionDisposition(t.Context(), "owner-1", m.ID, DispositionPurgeAll); err != nil {
		t.Fatalf("ResolveObjectionDisposition purge_all: %v", err)
	}
	if _, err := svc.GetMeetingDetail(t.Context(), "owner-1", m.ID); !fault.HasCode(err, ErrorCodeNotFound) {
		t.Fatalf("expected meeting to be purged after purge_all, got %v", err)
	}
}
