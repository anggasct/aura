package meetings

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"strings"
	"text/template"

	"github.com/anggasct/aura/internal/platform/fault"
)

type LocalDeviceCaptureProvider struct {
	auth DeviceNodeAuthorizer
}

func NewLocalDeviceCaptureProvider(auth DeviceNodeAuthorizer) (*LocalDeviceCaptureProvider, error) {
	if auth == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "local device capture provider requires node authorizer")
	}
	return &LocalDeviceCaptureProvider{auth: auth}, nil
}

func (*LocalDeviceCaptureProvider) Mode() CaptureMode {
	return CaptureModeLocalDevice
}

func (p *LocalDeviceCaptureProvider) Start(ctx context.Context, req *StartCaptureRequest) (*CaptureHandle, error) {
	if req == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "capture request must not be nil")
	}
	deviceID := strings.TrimSpace(req.DeviceID)
	if deviceID == "" {
		return nil, newErr(ErrorCodeInvalidArgument, "local_device capture requires device_id")
	}
	if err := p.auth.CheckMeetingCapture(ctx, req.OwnerID, deviceID); err != nil {
		return nil, wrapError(ErrorCodeDeviceNotPermitted, "device is not permitted for audio.meeting_capture", err)
	}
	if err := p.auth.StartMeetingCapture(ctx, req.OwnerID, deviceID, req.MeetingID, req.Confidential); err != nil {
		return nil, wrapError(ErrorCodeDeviceNotPermitted, "failed to start device meeting capture lease", err)
	}
	return &CaptureHandle{
		MeetingID: req.MeetingID,
		OwnerID:   req.OwnerID,
		Mode:      CaptureModeLocalDevice,
		DeviceID:  deviceID,
	}, nil
}

func (p *LocalDeviceCaptureProvider) Stop(ctx context.Context, handle *CaptureHandle, reason string) error {
	if handle == nil {
		return newErr(ErrorCodeInvalidArgument, "capture handle must not be nil")
	}
	return p.auth.StopMeetingCapture(ctx, handle.OwnerID, handle.DeviceID, handle.MeetingID, reason)
}

type VisibleBotCaptureProvider struct {
	adapter ParticipantBotAdapter
	nameTpl string
}

func NewVisibleBotCaptureProvider(adapter ParticipantBotAdapter, displayNameTemplate string) (*VisibleBotCaptureProvider, error) {
	if adapter == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "visible bot capture provider requires adapter")
	}
	if strings.TrimSpace(displayNameTemplate) == "" {
		displayNameTemplate = defaultBotDisplayNameTpl
	}
	return &VisibleBotCaptureProvider{
		adapter: adapter,
		nameTpl: displayNameTemplate,
	}, nil
}

func (*VisibleBotCaptureProvider) Mode() CaptureMode {
	return CaptureModeVisibleBot
}

func (p *VisibleBotCaptureProvider) Start(ctx context.Context, req *StartCaptureRequest) (*CaptureHandle, error) {
	if req == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "capture request must not be nil")
	}
	meetingURL := strings.TrimSpace(req.MeetingURL)
	if meetingURL == "" {
		return nil, newErr(ErrorCodeInvalidArgument, "visible_bot capture requires meeting_url")
	}
	ownerName := strings.TrimSpace(req.OwnerName)
	if ownerName == "" {
		ownerName = "Owner"
	}
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = renderBotDisplayName(p.nameTpl, ownerName)
	}
	sess, err := p.adapter.Join(ctx, &BotJoinRequest{
		MeetingID:   req.MeetingID,
		MeetingURL:  meetingURL,
		DisplayName: displayName,
		OwnerName:   ownerName,
	})
	if err != nil {
		if fault.HasCode(err, ErrorCodeBotRejected) || fault.HasCode(err, ErrorCodeBotUnsupported) {
			return nil, err
		}
		return nil, wrapError(ErrorCodeBotRejected, "participant bot was not admitted; fall back to local_device capture with fresh consent attestation", err)
	}
	if sess == nil || strings.TrimSpace(sess.SessionID) == "" {
		return nil, newErr(ErrorCodeBotRejected, "participant bot join returned empty session; fall back to local_device capture")
	}
	disclosure := strings.TrimSpace(req.DisclosureText)
	if disclosure == "" {
		disclosure = fmt.Sprintf(
			"Aura Assistant is taking notes for %s. Say 'stop recording' or let %s know at any time to stop immediately.",
			ownerName, ownerName,
		)
	}
	if err := p.adapter.PostDisclosure(ctx, sess.SessionID, disclosure); err != nil {
		_ = p.adapter.Leave(ctx, sess.SessionID, "disclosure_failed")
		return nil, wrapError(ErrorCodeConsentRequired, "mandatory bot disclosure message failed; refusing to capture audio", err)
	}
	return &CaptureHandle{
		MeetingID:   req.MeetingID,
		OwnerID:     req.OwnerID,
		Mode:        CaptureModeVisibleBot,
		BotAdapter:  p.adapter.AdapterID(),
		BotSession:  sess.SessionID,
		DisplayName: displayName,
	}, nil
}

func (p *VisibleBotCaptureProvider) Stop(ctx context.Context, handle *CaptureHandle, reason string) error {
	if handle == nil {
		return newErr(ErrorCodeInvalidArgument, "capture handle must not be nil")
	}
	if strings.TrimSpace(handle.BotSession) == "" {
		return nil
	}
	return p.adapter.Leave(ctx, handle.BotSession, reason)
}

func (p *VisibleBotCaptureProvider) Adapter() ParticipantBotAdapter {
	return p.adapter
}

func renderBotDisplayName(tplText, ownerName string) string {
	tpl, err := template.New("bot_name").Parse(tplText)
	if err != nil {
		return ownerName + "'s Aura Assistant (Notes)"
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, struct{ OwnerName string }{OwnerName: ownerName}); err != nil {
		return ownerName + "'s Aura Assistant (Notes)"
	}
	out := strings.TrimSpace(buf.String())
	if out == "" {
		return ownerName + "'s Aura Assistant (Notes)"
	}
	return out
}

func redactMeetingURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host + "/[redacted]"
}
