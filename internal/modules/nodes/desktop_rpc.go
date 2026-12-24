package nodes

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	maxInflightDesktopRPCs  = 256
	maxInflightGrounderRPCs = 128
	maxDesktopPreviewSubs   = 64
	desktopPreviewChanCap   = 8
)

type DesktopRPCRequestFrame struct {
	RequestID string          `json:"request_id"`
	SessionID string          `json:"session_id"`
	Method    string          `json:"method"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

type DesktopRPCResultFrame struct {
	RequestID    string          `json:"request_id"`
	SessionID    string          `json:"session_id"`
	OK           bool            `json:"ok"`
	Payload      json.RawMessage `json:"payload,omitempty"`
	ErrorCode    string          `json:"error_code,omitempty"`
	ErrorMessage string          `json:"error_message,omitempty"`
}

type DesktopPreviewFrame struct {
	SessionID      string `json:"session_id"`
	Seq            uint64 `json:"seq"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	JPEGBytes      []byte `json:"jpeg_bytes"`
	PerceptualHash string `json:"perceptual_hash,omitempty"`
}

type GrounderRPCRequestFrame struct {
	RequestID         string `json:"request_id"`
	TargetDescription string `json:"target_description"`
	JPEGBytes         []byte `json:"jpeg_bytes"`
	TimeoutMS         int64  `json:"timeout_ms"`
}

type GrounderRPCResultFrame struct {
	RequestID    string  `json:"request_id"`
	OK           bool    `json:"ok"`
	XNorm        int     `json:"x_norm"`
	YNorm        int     `json:"y_norm"`
	Confidence   float64 `json:"confidence"`
	ElementLabel string  `json:"element_label,omitempty"`
	ErrorCode    string  `json:"error_code,omitempty"`
	ErrorMessage string  `json:"error_message,omitempty"`
}

type inflightDesktopRPC struct {
	deviceID  string
	requestID string
	resultCh  chan inflightDesktopRPCOutcome
}

type inflightDesktopRPCOutcome struct {
	result DesktopRPCResultFrame
	err    error
}

type inflightGrounderRPC struct {
	deviceID  string
	requestID string
	resultCh  chan inflightGrounderRPCOutcome
}

type inflightGrounderRPCOutcome struct {
	result GrounderRPCResultFrame
	err    error
}

type desktopPreviewSub struct {
	deviceID  string
	sessionID string
	ch        chan DesktopPreviewFrame
}

func (s *Service) TransportOnline(deviceID string) bool {
	return s != nil && s.transport != nil && s.transport.IsDeviceOnline(deviceID)
}

func (s *Service) SendSignedAbort(ctx context.Context, deviceID string) error {
	if s == nil || s.transport == nil || s.signer == nil {
		return newErr(ErrorCodeCapabilityUnavailable, "node abort transport unavailable")
	}
	if !s.transport.IsDeviceOnline(deviceID) {
		return nil
	}
	now := s.clock()
	abortFrame := &AbortFrame{
		DeviceID:  deviceID,
		Scope:     AbortScopeAll,
		IssuedAt:  formatUTCNano(now),
		ExpiresAt: formatUTCNano(now.Add(MaxCommandLeaseTTL)),
	}
	if err := SignAbortFrame(abortFrame, s.signer.Sign); err != nil {
		return err
	}
	payload, err := json.Marshal(abortFrame)
	if err != nil {
		return err
	}
	return s.transport.SendToDevice(ctx, deviceID, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameNodeAbort,
		Payload: payload,
	})
}

func (s *Service) SendDesktopRPC(ctx context.Context, ownerID, deviceID, sessionID, method string, payload json.RawMessage, timeout time.Duration) (DesktopRPCResultFrame, error) {
	if s == nil || s.store == nil || s.transport == nil {
		return DesktopRPCResultFrame{}, newErr(ErrorCodeCapabilityUnavailable, "node desktop RPC transport unavailable")
	}
	node, found, err := s.store.GetNode(ctx, deviceID)
	if err != nil {
		return DesktopRPCResultFrame{}, err
	}
	if strings.TrimSpace(ownerID) == "" || !found || node.OwnerID != strings.TrimSpace(ownerID) {
		return DesktopRPCResultFrame{}, newErr(ErrorCodeNotFound, "desktop node not found")
	}
	if node.PanicHalted {
		return DesktopRPCResultFrame{}, newErr(ErrorCodeNodeHalted, "desktop node is halted by panic switch")
	}
	if !node.Online || !s.transport.IsDeviceOnline(deviceID) {
		return DesktopRPCResultFrame{}, newErr(ErrorCodeNodeOffline, "desktop node is offline")
	}
	if timeout <= 0 {
		timeout = time.Duration(s.cfg.CommandTimeout)
		if timeout <= 0 {
			timeout = 15 * time.Second
		}
	}

	reqID := "drpc_" + rand.Text()
	frame := DesktopRPCRequestFrame{
		RequestID: reqID,
		SessionID: sessionID,
		Method:    method,
		Payload:   payload,
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		return DesktopRPCResultFrame{}, err
	}
	entry := &inflightDesktopRPC{
		deviceID:  deviceID,
		requestID: reqID,
		resultCh:  make(chan inflightDesktopRPCOutcome, 1),
	}
	s.mu.Lock()
	if len(s.inflightDesktopRPC) >= maxInflightDesktopRPCs {
		s.mu.Unlock()
		return DesktopRPCResultFrame{}, newErr(ErrorCodeOutcomeUnknown, "too many inflight desktop node RPCs")
	}
	s.inflightDesktopRPC[reqID] = entry
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.inflightDesktopRPC, reqID)
		s.mu.Unlock()
	}()

	if sendErr := s.transport.SendToDevice(ctx, deviceID, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameNodeDesktopRPC,
		Payload: raw,
	}); sendErr != nil {
		return DesktopRPCResultFrame{}, sendErr
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case out := <-entry.resultCh:
		if out.err != nil {
			return DesktopRPCResultFrame{}, out.err
		}
		return out.result, nil
	case <-ctx.Done():
		return DesktopRPCResultFrame{}, ctx.Err()
	case <-timer.C:
		return DesktopRPCResultFrame{}, newErr(ErrorCodeOutcomeUnknown, "remote desktop RPC timed out")
	}
}

func (s *Service) SubscribeDesktopPreview(deviceID, sessionID string) (frames <-chan DesktopPreviewFrame, cancel func()) {
	ch := make(chan DesktopPreviewFrame, desktopPreviewChanCap)
	if s == nil || strings.TrimSpace(deviceID) == "" || strings.TrimSpace(sessionID) == "" {
		close(ch)
		return ch, func() {}
	}
	subID := "dpsub_" + rand.Text()
	s.mu.Lock()
	if len(s.desktopPreviewSubs) >= maxDesktopPreviewSubs {
		s.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	s.desktopPreviewSubs[subID] = &desktopPreviewSub{
		deviceID:  deviceID,
		sessionID: sessionID,
		ch:        ch,
	}
	s.mu.Unlock()
	var once bool
	unsub := func() {
		s.mu.Lock()
		if once {
			s.mu.Unlock()
			return
		}
		once = true
		if sub, ok := s.desktopPreviewSubs[subID]; ok {
			delete(s.desktopPreviewSubs, subID)
			close(sub.ch)
		}
		s.mu.Unlock()
	}
	return ch, unsub
}

func (s *Service) SendGrounderRPC(ctx context.Context, ownerID, deviceID, targetDescription string, jpegBytes []byte, timeout time.Duration) (GrounderRPCResultFrame, error) {
	if s == nil || s.store == nil || s.transport == nil {
		return GrounderRPCResultFrame{}, newErr(ErrorCodeCapabilityUnavailable, "node grounder RPC transport unavailable")
	}
	if len(jpegBytes) == 0 || len(jpegBytes) > MaxGrounderPayloadBytes {
		return GrounderRPCResultFrame{}, errorf(ErrorCodeInvalidArgument, "grounder JPEG payload must be between 1 and %d bytes", MaxGrounderPayloadBytes)
	}
	node, found, err := s.store.GetNode(ctx, deviceID)
	if err != nil {
		return GrounderRPCResultFrame{}, err
	}
	if strings.TrimSpace(ownerID) == "" || !found || node.OwnerID != strings.TrimSpace(ownerID) {
		return GrounderRPCResultFrame{}, newErr(ErrorCodeNotFound, "grounder node not found")
	}
	if node.PanicHalted {
		return GrounderRPCResultFrame{}, newErr(ErrorCodeNodeHalted, "grounder node is halted by panic switch")
	}
	if !node.Online || !s.transport.IsDeviceOnline(deviceID) {
		return GrounderRPCResultFrame{}, newErr(ErrorCodeNodeOffline, "grounder node is offline")
	}
	capRec, capFound, err := s.store.GetCapability(ctx, deviceID, CapLocalVisionGrounder)
	if err != nil {
		return GrounderRPCResultFrame{}, err
	}
	if !capFound || !capRec.OwnerEnabled || !capRec.OSSupported {
		return GrounderRPCResultFrame{}, newErr(ErrorCodeCapabilityDisabled, "vision.grounder capability is not enabled on target node")
	}
	if timeout < time.Second || timeout > 15*time.Second {
		timeout = 4 * time.Second
	}

	reqID := "grpc_" + rand.Text()
	frame := GrounderRPCRequestFrame{
		RequestID:         reqID,
		TargetDescription: strings.TrimSpace(targetDescription),
		JPEGBytes:         jpegBytes,
		TimeoutMS:         timeout.Milliseconds(),
	}
	raw, err := json.Marshal(frame)
	if err != nil {
		return GrounderRPCResultFrame{}, err
	}
	entry := &inflightGrounderRPC{
		deviceID:  deviceID,
		requestID: reqID,
		resultCh:  make(chan inflightGrounderRPCOutcome, 1),
	}
	s.mu.Lock()
	if len(s.inflightGrounderRPC) >= maxInflightGrounderRPCs {
		s.mu.Unlock()
		return GrounderRPCResultFrame{}, newErr(ErrorCodeOutcomeUnknown, "too many inflight grounder RPCs")
	}
	s.inflightGrounderRPC[reqID] = entry
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.inflightGrounderRPC, reqID)
		s.mu.Unlock()
	}()

	if sendErr := s.transport.SendToDevice(ctx, deviceID, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameNodeGrounderRPC,
		Payload: raw,
	}); sendErr != nil {
		return GrounderRPCResultFrame{}, sendErr
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case out := <-entry.resultCh:
		if out.err != nil {
			return GrounderRPCResultFrame{}, out.err
		}
		return out.result, nil
	case <-ctx.Done():
		return GrounderRPCResultFrame{}, ctx.Err()
	case <-timer.C:
		return GrounderRPCResultFrame{}, newErr(ErrorCodeOutcomeUnknown, "remote vision grounder RPC timed out")
	}
}

func (s *Service) deliverDesktopRPCResult(deviceID string, res *DesktopRPCResultFrame) {
	if s == nil || res == nil {
		return
	}
	s.mu.Lock()
	entry, ok := s.inflightDesktopRPC[res.RequestID]
	if ok && entry.deviceID == deviceID {
		delete(s.inflightDesktopRPC, res.RequestID)
	} else {
		entry = nil
	}
	s.mu.Unlock()
	if entry != nil {
		select {
		case entry.resultCh <- inflightDesktopRPCOutcome{result: *res}:
		default:
		}
	}
}

func (s *Service) deliverDesktopPreview(deviceID string, preview *DesktopPreviewFrame) error {
	if s == nil || preview == nil {
		return newErr(ErrorCodeInvalidArgument, "desktop preview frame required")
	}
	if len(preview.JPEGBytes) > MaxDesktopPreviewBytes {
		return errorf(ErrorCodeInvalidArgument, "desktop preview frame exceeds %d bytes", MaxDesktopPreviewBytes)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sub := range s.desktopPreviewSubs {
		if sub.deviceID == deviceID && sub.sessionID == preview.SessionID {
			select {
			case sub.ch <- *preview:
			default:
			}
		}
	}
	return nil
}

func (s *Service) deliverGrounderRPCResult(deviceID string, res *GrounderRPCResultFrame) {
	if s == nil || res == nil {
		return
	}
	s.mu.Lock()
	entry, ok := s.inflightGrounderRPC[res.RequestID]
	if ok && entry.deviceID == deviceID {
		delete(s.inflightGrounderRPC, res.RequestID)
	} else {
		entry = nil
	}
	s.mu.Unlock()
	if entry != nil {
		select {
		case entry.resultCh <- inflightGrounderRPCOutcome{result: *res}:
		default:
		}
	}
}
