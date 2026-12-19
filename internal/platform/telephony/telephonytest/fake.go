package telephonytest

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/telephony"
)

type FakeMediaStream struct {
	mu      sync.Mutex
	sent    []telephony.MediaFrame
	recvCh  chan telephony.MediaFrame
	closed  atomic.Bool
	closeFn sync.Once
	onSend  func(telephony.MediaFrame)
}

func NewFakeMediaStream() *FakeMediaStream {
	return &FakeMediaStream{
		recvCh: make(chan telephony.MediaFrame, 128),
	}
}

func (s *FakeMediaStream) OnSend(fn func(telephony.MediaFrame)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onSend = fn
}

func (s *FakeMediaStream) Send(ctx context.Context, frame telephony.MediaFrame) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.closed.Load() {
		return telephony.CodedError(telephony.ErrorCodeProviderFailed, "fake stream closed", nil)
	}
	s.mu.Lock()
	s.sent = append(s.sent, frame)
	cb := s.onSend
	s.mu.Unlock()
	if cb != nil {
		cb(frame)
	}
	return nil
}

func (s *FakeMediaStream) Recv() <-chan telephony.MediaFrame {
	return s.recvCh
}

func (s *FakeMediaStream) Inject(frame telephony.MediaFrame) {
	if s.closed.Load() {
		return
	}
	s.recvCh <- frame
}

func (s *FakeMediaStream) Sent() []telephony.MediaFrame {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]telephony.MediaFrame, len(s.sent))
	copy(out, s.sent)
	return out
}

func (s *FakeMediaStream) Close() error {
	s.closeFn.Do(func() {
		s.closed.Store(true)
		close(s.recvCh)
	})
	return nil
}

type FakeProvider struct {
	mu           sync.Mutex
	Secret       string
	Now          func() time.Time
	ReplayWindow time.Duration
	DialErr      error
	HangupErr    error
	DialCalls    []telephony.DialRequest
	HangupSIDs   []string
	Streams      map[string]*FakeMediaStream
	nextSID      int
	OnDial       func(ctx context.Context, req *telephony.DialRequest) (telephony.DialResult, error)
}

var _ telephony.TelephonyProviderPort = (*FakeProvider)(nil)

func NewFakeProvider(signingSecret string) *FakeProvider {
	return &FakeProvider{
		Secret:       signingSecret,
		Now:          func() time.Time { return time.Now().UTC() },
		ReplayWindow: telephony.DefaultWebhookReplayWindow,
		Streams:      make(map[string]*FakeMediaStream),
	}
}

func (p *FakeProvider) Name() string {
	return "fake"
}

func (p *FakeProvider) Dial(ctx context.Context, req *telephony.DialRequest) (telephony.DialResult, error) {
	if req == nil {
		return telephony.DialResult{}, telephony.CodedError(telephony.ErrorCodeInvalidArgument, "dial request is nil", nil)
	}
	if _, err := telephony.NormalizeE164(req.ToE164); err != nil {
		return telephony.DialResult{}, err
	}
	if p.OnDial != nil {
		return p.OnDial(ctx, req)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.DialCalls = append(p.DialCalls, *req)
	if p.DialErr != nil {
		return telephony.DialResult{}, p.DialErr
	}
	p.nextSID++
	sid := "FAKE_SID_" + strconv.Itoa(p.nextSID)
	return telephony.DialResult{
		ProviderCallSID: sid,
		AcceptedAt:      p.Now(),
	}, nil
}

func (p *FakeProvider) Hangup(_ context.Context, providerCallSID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.HangupSIDs = append(p.HangupSIDs, providerCallSID)
	return p.HangupErr
}

func (p *FakeProvider) VerifyWebhook(r *http.Request, body []byte) (telephony.ProviderWebhookEvent, error) {
	if r == nil {
		return telephony.ProviderWebhookEvent{}, telephony.CodedError(telephony.ErrorCodeInvalidArgument, "request is nil", nil)
	}
	sig := r.Header.Get("X-Fake-Signature")
	if err := telephony.VerifyHMACSHA256Base64(p.Secret, body, sig); err != nil {
		return telephony.ProviderWebhookEvent{}, err
	}
	tsRaw := strings.TrimSpace(r.Header.Get("X-Aura-Webhook-Timestamp"))
	tsUnix, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		return telephony.ProviderWebhookEvent{}, telephony.CodedError(telephony.ErrorCodeWebhookReplayRejected, "missing or invalid timestamp", err)
	}
	ts := time.Unix(tsUnix, 0).UTC()
	if err := telephony.VerifyTimestampWindow(ts, p.Now(), p.ReplayWindow); err != nil {
		return telephony.ProviderWebhookEvent{}, err
	}
	var payload struct {
		ProviderCallSID string                      `json:"provider_call_sid"`
		CallID          string                      `json:"call_id"`
		Kind            telephony.ProviderEventKind `json:"kind"`
		DurationSeconds int                         `json:"duration_seconds"`
		ErrorCode       string                      `json:"error_code"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return telephony.ProviderWebhookEvent{}, telephony.CodedError(telephony.ErrorCodeInvalidArgument, "invalid webhook payload", err)
	}
	return telephony.ProviderWebhookEvent{
		ProviderCallSID: payload.ProviderCallSID,
		CallID:          payload.CallID,
		Kind:            payload.Kind,
		DurationSeconds: payload.DurationSeconds,
		OccurredAt:      ts,
		ErrorCode:       payload.ErrorCode,
	}, nil
}

func (p *FakeProvider) AcceptMediaStream(_ context.Context, callID, streamNonce string, _ http.ResponseWriter, r *http.Request) (telephony.MediaStream, error) {
	got := strings.TrimSpace(r.Header.Get("X-Aura-Stream-Nonce"))
	if subtle.ConstantTimeCompare([]byte(got), []byte(streamNonce)) != 1 {
		return nil, telephony.CodedError(telephony.ErrorCodeStreamNonceMismatch, "stream nonce mismatch", nil)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.Streams[callID]; ok {
		return s, nil
	}
	s := NewFakeMediaStream()
	p.Streams[callID] = s
	return s, nil
}
