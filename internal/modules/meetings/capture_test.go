package meetings

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

type testNodeAuthorizer struct {
	allowDevice string
	started     bool
	stopped     bool
	stopReason  string
}

func (a *testNodeAuthorizer) CheckMeetingCapture(_ context.Context, _, deviceID string) error {
	if deviceID != a.allowDevice {
		return newErr(ErrorCodeDeviceNotPermitted, "audio.meeting_capture not enabled on device")
	}
	return nil
}

func (a *testNodeAuthorizer) StartMeetingCapture(_ context.Context, _, _, _ string, _ bool) error {
	a.started = true
	return nil
}

func (a *testNodeAuthorizer) StopMeetingCapture(_ context.Context, _, _, _, reason string) error {
	a.stopped = true
	a.stopReason = reason
	return nil
}

type testBotAdapter struct {
	mu              sync.Mutex
	rejectJoin      bool
	joinedDisplay   string
	disclosureText  string
	disclosureOrder []string
	leftReason      string
}

func (*testBotAdapter) AdapterID() string { return "test-bridge" }

func (*testBotAdapter) SupportedPlatforms() []string { return []string{"meet", "zoom"} }

func (b *testBotAdapter) Join(_ context.Context, req *BotJoinRequest) (*BotSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.rejectJoin {
		return nil, newErr(ErrorCodeBotRejected, "host denied bot admission")
	}
	b.joinedDisplay = req.DisplayName
	b.disclosureOrder = append(b.disclosureOrder, "join")
	return &BotSession{
		SessionID:   "bot_sess_1",
		Platform:    "meet",
		DisplayName: req.DisplayName,
	}, nil
}

func (b *testBotAdapter) PostDisclosure(_ context.Context, _, text string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.disclosureText = text
	b.disclosureOrder = append(b.disclosureOrder, "disclosure")
	return nil
}

func (b *testBotAdapter) AudioFrames(_ context.Context, _ string) (<-chan DiarizedAudioFrame, error) {
	b.mu.Lock()
	b.disclosureOrder = append(b.disclosureOrder, "audio")
	b.mu.Unlock()
	ch := make(chan DiarizedAudioFrame)
	close(ch)
	return ch, nil
}

func (b *testBotAdapter) Leave(_ context.Context, _, reason string) error {
	b.mu.Lock()
	b.leftReason = reason
	b.mu.Unlock()
	return nil
}

func TestDualCaptureLocalDeviceAndVisibleBot(t *testing.T) {
	auth := &testNodeAuthorizer{allowDevice: "dev-approved"}
	localProv, err := NewLocalDeviceCaptureProvider(auth)
	if err != nil {
		t.Fatalf("NewLocalDeviceCaptureProvider: %v", err)
	}
	if _, err := localProv.Start(t.Context(), &StartCaptureRequest{
		MeetingID: "mtg-1",
		OwnerID:   "owner-1",
		DeviceID:  "dev-unapproved",
	}); !fault.HasCode(err, ErrorCodeDeviceNotPermitted) {
		t.Fatalf("expected ErrorCodeDeviceNotPermitted for unapproved device, got %v", err)
	}

	h, err := localProv.Start(t.Context(), &StartCaptureRequest{
		MeetingID: "mtg-1",
		OwnerID:   "owner-1",
		DeviceID:  "dev-approved",
	})
	if err != nil || !auth.started || h.DeviceID != "dev-approved" {
		t.Fatalf("expected approved local capture to start: handle=%+v err=%v", h, err)
	}
	if err := localProv.Stop(t.Context(), h, StopReasonNormal); err != nil || !auth.stopped {
		t.Fatalf("expected local capture stop to succeed: err=%v", err)
	}

	bot := &testBotAdapter{}
	botProv, err := NewVisibleBotCaptureProvider(bot, defaultBotDisplayNameTpl)
	if err != nil {
		t.Fatalf("NewVisibleBotCaptureProvider: %v", err)
	}
	bh, err := botProv.Start(t.Context(), &StartCaptureRequest{
		MeetingID:  "mtg-2",
		OwnerID:    "owner-1",
		OwnerName:  "Alice",
		MeetingURL: "https://meet.example.com/abc-def",
	})
	if err != nil {
		t.Fatalf("visible bot Start: %v", err)
	}
	if bh.DisplayName != "Alice's Aura Assistant (Notes)" {
		t.Fatalf("unexpected bot display name: %q", bh.DisplayName)
	}
	if !strings.Contains(bot.disclosureText, "Aura Assistant is taking notes for Alice") {
		t.Fatalf("expected disclosure message, got %q", bot.disclosureText)
	}
	if len(bot.disclosureOrder) < 2 || bot.disclosureOrder[0] != "join" || bot.disclosureOrder[1] != "disclosure" {
		t.Fatalf("expected join then disclosure before audio, got %v", bot.disclosureOrder)
	}

	rejectedBot := &testBotAdapter{rejectJoin: true}
	rejectedProv, err := NewVisibleBotCaptureProvider(rejectedBot, defaultBotDisplayNameTpl)
	if err != nil {
		t.Fatalf("NewVisibleBotCaptureProvider rejected: %v", err)
	}
	if _, err := rejectedProv.Start(t.Context(), &StartCaptureRequest{
		MeetingID:  "mtg-3",
		OwnerID:    "owner-1",
		OwnerName:  "Alice",
		MeetingURL: "https://zoom.example.com/j/12345",
	}); !fault.HasCode(err, ErrorCodeBotRejected) {
		t.Fatalf("expected ErrorCodeBotRejected on bot rejection, got %v", err)
	}
}
