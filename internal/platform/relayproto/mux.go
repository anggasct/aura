package relayproto

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"sync"
	"sync/atomic"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	MuxHeaderSize        = 10
	MuxMaxChunkBytes     = 65536
	MuxMaxStreams        = 32
	MuxConnWindowBytes   = 512 * 1024
	MuxStreamWindowBytes = 256 * 1024
	MuxMaxWSMessageBytes = 1024 * 1024

	MuxFlagEOF byte = 0x01
	MuxFlagFIN byte = 0x01

	FrameOpenHTTP     byte = 0x01
	FrameHTTPRespHead byte = 0x02
	FrameStreamData   byte = 0x03
	FrameOpenWS       byte = 0x04
	FrameWSAccept     byte = 0x05
	FrameWSText       byte = 0x06
	FrameWSBin        byte = 0x07
	FrameWSClose      byte = 0x08
	FrameWindowUpdate byte = 0x09
	FrameStreamRST    byte = 0x0A
	FramePing         byte = 0x0B
	FramePong         byte = 0x0C

	RstNormal        uint32 = 0
	RstProtocolError uint32 = 1
	RstFlowControl   uint32 = 2
	RstFrameTooLarge uint32 = 3
	RstStreamLimit   uint32 = 4
	RstCancelled     uint32 = 5
	RstInternal      uint32 = 6

	muxMaxCtrlQueueFrames = 512
	muxMaxDataQueueFrames = 256
	muxMaxPingPayload     = 64
	muxMaxCloseReasonLen  = 256
)

type MuxFrame struct {
	Type     byte
	Flags    byte
	StreamID uint32
	Payload  []byte
}

type OpenHTTPPayload struct {
	Method  string              `json:"method"`
	Path    string              `json:"path"`
	Headers map[string][]string `json:"headers,omitempty"`
}

type HTTPRespHeadPayload struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers,omitempty"`
}

type OpenWSPayload struct {
	Path    string              `json:"path"`
	Headers map[string][]string `json:"headers,omitempty"`
}

type WSAcceptPayload struct {
	Headers map[string][]string `json:"headers,omitempty"`
}

type WSMessage struct {
	Binary bool
	Data   []byte
}

type WSCloseInfo struct {
	Code   uint16
	Reason string
}

type FrameTransport interface {
	ReadFrame(ctx context.Context) ([]byte, error)
	WriteFrame(ctx context.Context, frame []byte) error
	Close() error
}

func IsControlFrame(frameType byte) bool {
	switch frameType {
	case FrameOpenHTTP, FrameHTTPRespHead, FrameOpenWS, FrameWSAccept,
		FrameWSClose, FrameWindowUpdate, FrameStreamRST, FramePing, FramePong:
		return true
	default:
		return false
	}
}

func boundedUint32(v int64) uint32 {
	if v <= 0 {
		return 0
	}
	if v > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v)
}

func EncodeMuxFrame(f MuxFrame) ([]byte, error) {
	if len(f.Payload) > MuxMaxChunkBytes {
		return nil, errNew(ErrorCodeFrameTooLarge, "mux frame payload exceeds 64 KiB")
	}
	out := make([]byte, MuxHeaderSize+len(f.Payload))
	out[0] = f.Type
	out[1] = f.Flags
	binary.BigEndian.PutUint32(out[2:6], f.StreamID)
	binary.BigEndian.PutUint32(out[6:10], boundedUint32(int64(len(f.Payload))))
	copy(out[MuxHeaderSize:], f.Payload)
	return out, nil
}

func DecodeMuxFrame(raw []byte) (MuxFrame, error) {
	if len(raw) < MuxHeaderSize {
		return MuxFrame{}, errNew(ErrorCodeProtocolViolation, "mux frame shorter than 10-byte header")
	}
	payloadLen := binary.BigEndian.Uint32(raw[6:10])
	if payloadLen > MuxMaxChunkBytes {
		return MuxFrame{}, errNew(ErrorCodeFrameTooLarge, "mux frame payload length exceeds 64 KiB")
	}
	if uint64(MuxHeaderSize)+uint64(payloadLen) != uint64(len(raw)) {
		return MuxFrame{}, errNew(ErrorCodeProtocolViolation, "mux frame payload length does not match frame size")
	}
	payload := make([]byte, payloadLen)
	copy(payload, raw[MuxHeaderSize:])
	return MuxFrame{
		Type:     raw[0],
		Flags:    raw[1],
		StreamID: binary.BigEndian.Uint32(raw[2:6]),
		Payload:  payload,
	}, nil
}

func EncodeWindowUpdate(delta uint32) []byte {
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], delta)
	return buf[:]
}

func DecodeWindowUpdate(payload []byte) (uint32, error) {
	if len(payload) != 4 {
		return 0, errNew(ErrorCodeProtocolViolation, "window_update payload must be 4 bytes")
	}
	delta := binary.BigEndian.Uint32(payload)
	if delta == 0 {
		return 0, errNew(ErrorCodeFlowControl, "window_update increment must be positive")
	}
	return delta, nil
}

func EncodeStreamRST(code uint32) []byte {
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], code)
	return buf[:]
}

func DecodeStreamRST(payload []byte) (uint32, error) {
	if len(payload) != 4 {
		return 0, errNew(ErrorCodeProtocolViolation, "stream_rst payload must be 4 bytes")
	}
	return binary.BigEndian.Uint32(payload), nil
}

func EncodeWSClose(code uint16, reason string) []byte {
	if len(reason) > muxMaxCloseReasonLen {
		reason = reason[:muxMaxCloseReasonLen]
	}
	out := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(out[0:2], code)
	copy(out[2:], reason)
	return out
}

func DecodeWSClose(payload []byte) (WSCloseInfo, error) {
	if len(payload) == 0 {
		return WSCloseInfo{Code: 1000}, nil
	}
	if len(payload) < 2 {
		return WSCloseInfo{}, errNew(ErrorCodeProtocolViolation, "ws_close payload shorter than 2 bytes")
	}
	return WSCloseInfo{
		Code:   binary.BigEndian.Uint16(payload[0:2]),
		Reason: string(payload[2:]),
	}, nil
}

type MuxSessionCallbacks struct {
	OnOpenHTTP func(ctx context.Context, stream *MuxStream, head OpenHTTPPayload)
	OnOpenWS   func(ctx context.Context, stream *MuxStream, head OpenWSPayload)
}

type MuxSession struct {
	transport  FrameTransport
	callbacks  MuxSessionCallbacks
	maxStreams int

	nextStreamID atomic.Uint32

	mu               sync.Mutex
	streams          map[uint32]*MuxStream
	connSendWindow   int64
	connRecvWindow   int64
	connRecvConsumed int64
	sendWindowCh     chan struct{}
	ctrlQueue        [][]byte
	dataQueue        [][]byte
	writeSig         chan struct{}
	pings            map[string]chan struct{}
	closed           bool
	closeErr         error

	done      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

func NewMuxSession(transport FrameTransport, callbacks MuxSessionCallbacks) (*MuxSession, error) {
	if transport == nil {
		return nil, errNew(ErrorCodeInvalidArgument, "mux frame transport is required")
	}
	return &MuxSession{
		transport:      transport,
		callbacks:      callbacks,
		maxStreams:     MuxMaxStreams,
		streams:        make(map[uint32]*MuxStream),
		connSendWindow: MuxConnWindowBytes,
		connRecvWindow: MuxConnWindowBytes,
		sendWindowCh:   make(chan struct{}),
		writeSig:       make(chan struct{}, 1),
		pings:          make(map[string]chan struct{}),
		done:           make(chan struct{}),
	}, nil
}

func (m *MuxSession) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	stopWatch := context.AfterFunc(runCtx, func() {
		m.closeWithError(runCtx.Err())
	})
	defer stopWatch()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.writeLoop(runCtx)
	}()

	readErr := m.readLoop(runCtx)
	m.closeWithError(readErr)
	cancel()
	m.wg.Wait()

	m.mu.Lock()
	err := m.closeErr
	m.mu.Unlock()
	return err
}

func (m *MuxSession) Close() error {
	m.closeWithError(errNew(ErrorCodeStreamClosed, "mux session closed"))
	return nil
}

func (m *MuxSession) Done() <-chan struct{} {
	return m.done
}

func (m *MuxSession) closeWithError(err error) {
	m.closeOnce.Do(func() {
		if err == nil {
			err = errNew(ErrorCodeStreamClosed, "mux session closed")
		}
		m.mu.Lock()
		m.closed = true
		m.closeErr = err
		streams := make([]*MuxStream, 0, len(m.streams))
		for _, st := range m.streams {
			streams = append(streams, st)
		}
		clear(m.streams)
		for k, ch := range m.pings {
			close(ch)
			delete(m.pings, k)
		}
		close(m.sendWindowCh)
		m.mu.Unlock()

		for _, st := range streams {
			st.forceClose(err)
		}
		close(m.done)
		_ = m.transport.Close()
	})
}

func (m *MuxSession) OpenHTTP(ctx context.Context, head OpenHTTPPayload) (*MuxStream, error) {
	payload, err := json.Marshal(head)
	if err != nil {
		return nil, errWrap(ErrorCodeInvalidArgument, "marshal open_http", err)
	}
	if len(payload) > MuxMaxChunkBytes {
		return nil, errNew(ErrorCodeFrameTooLarge, "open_http headers exceed frame limit")
	}
	st, err := m.allocateOutboundStream(false)
	if err != nil {
		return nil, err
	}
	if err := m.enqueueControl(MuxFrame{
		Type:     FrameOpenHTTP,
		StreamID: st.id,
		Payload:  payload,
	}); err != nil {
		m.removeStream(st.id)
		st.forceClose(err)
		return nil, err
	}
	select {
	case <-ctx.Done():
		_ = st.Reset(RstCancelled)
		return nil, ctx.Err()
	default:
	}
	return st, nil
}

func (m *MuxSession) OpenWS(ctx context.Context, head OpenWSPayload) (*MuxStream, error) {
	payload, err := json.Marshal(head)
	if err != nil {
		return nil, errWrap(ErrorCodeInvalidArgument, "marshal open_ws", err)
	}
	if len(payload) > MuxMaxChunkBytes {
		return nil, errNew(ErrorCodeFrameTooLarge, "open_ws headers exceed frame limit")
	}
	st, err := m.allocateOutboundStream(true)
	if err != nil {
		return nil, err
	}
	if err := m.enqueueControl(MuxFrame{
		Type:     FrameOpenWS,
		StreamID: st.id,
		Payload:  payload,
	}); err != nil {
		m.removeStream(st.id)
		st.forceClose(err)
		return nil, err
	}
	if err := st.waitWSAccept(ctx); err != nil {
		_ = st.Reset(RstCancelled)
		return nil, err
	}
	return st, nil
}

func (m *MuxSession) Ping(ctx context.Context) error {
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return errWrap(ErrorCodeProtocolViolation, "generate ping nonce", err)
	}
	key := string(nonce[:])
	ch := make(chan struct{})
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errNew(ErrorCodeStreamClosed, "mux session is closed")
	}
	m.pings[key] = ch
	m.mu.Unlock()

	if err := m.enqueueControl(MuxFrame{
		Type:     FramePing,
		StreamID: 0,
		Payload:  nonce[:],
	}); err != nil {
		m.mu.Lock()
		delete(m.pings, key)
		m.mu.Unlock()
		return err
	}
	select {
	case <-ch:
		m.mu.Lock()
		closed := m.closed
		m.mu.Unlock()
		if closed {
			return errNew(ErrorCodeStreamClosed, "mux session closed while awaiting pong")
		}
		return nil
	case <-ctx.Done():
		m.mu.Lock()
		delete(m.pings, key)
		m.mu.Unlock()
		return ctx.Err()
	case <-m.done:
		return errNew(ErrorCodeStreamClosed, "mux session closed while awaiting pong")
	}
}

func (m *MuxSession) allocateOutboundStream(isWS bool) (*MuxStream, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errNew(ErrorCodeStreamClosed, "mux session is closed")
	}
	if len(m.streams) >= m.maxStreams {
		return nil, errNew(ErrorCodeStreamLimit, "maximum concurrent mux streams reached")
	}
	sid := m.nextStreamID.Add(1)
	if sid == 0 {
		sid = m.nextStreamID.Add(1)
	}
	st := newMuxStream(m, sid, isWS)
	m.streams[sid] = st
	return st, nil
}

func (m *MuxSession) removeStream(sid uint32) {
	m.mu.Lock()
	st, ok := m.streams[sid]
	if ok {
		delete(m.streams, sid)
	}
	m.mu.Unlock()
	if st != nil {
		dropped := st.drainUnreadBytes()
		if dropped > 0 {
			m.creditConnRecv(dropped)
		}
	}
}

func (m *MuxSession) enqueueControl(f MuxFrame) error {
	raw, err := EncodeMuxFrame(f)
	if err != nil {
		return err
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errNew(ErrorCodeStreamClosed, "mux session is closed")
	}
	if len(m.ctrlQueue) >= muxMaxCtrlQueueFrames {
		m.mu.Unlock()
		errOverflow := errNew(ErrorCodeFlowControl, "mux control queue overflow")
		m.closeWithError(errOverflow)
		return errOverflow
	}
	m.ctrlQueue = append(m.ctrlQueue, raw)
	m.mu.Unlock()
	m.signalWrite()
	return nil
}

func (m *MuxSession) enqueueData(ctx context.Context, st *MuxStream, f MuxFrame) error {
	raw, err := EncodeMuxFrame(f)
	if err != nil {
		return err
	}
	need := int64(len(f.Payload))
	if need > 0 {
		if err := m.consumeSendWindow(ctx, st, need); err != nil {
			return err
		}
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errNew(ErrorCodeStreamClosed, "mux session is closed")
	}
	if len(m.dataQueue) >= muxMaxDataQueueFrames {
		m.mu.Unlock()
		errOverflow := errNew(ErrorCodeFlowControl, "mux data queue overflow")
		m.closeWithError(errOverflow)
		return errOverflow
	}
	m.dataQueue = append(m.dataQueue, raw)
	m.mu.Unlock()
	m.signalWrite()
	return nil
}

func (m *MuxSession) consumeSendWindow(ctx context.Context, st *MuxStream, need int64) error {
	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return errNew(ErrorCodeStreamClosed, "mux session is closed")
		}
		if st.isClosed() {
			m.mu.Unlock()
			return st.closeError()
		}
		if m.connSendWindow >= need && st.sendWindow >= need {
			m.connSendWindow -= need
			st.sendWindow -= need
			m.mu.Unlock()
			return nil
		}
		waitCh := m.sendWindowCh
		m.mu.Unlock()

		select {
		case <-waitCh:
		case <-st.done:
			return st.closeError()
		case <-m.done:
			return errNew(ErrorCodeStreamClosed, "mux session is closed")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (m *MuxSession) notifySendWindowLocked() {
	if m.closed {
		return
	}
	close(m.sendWindowCh)
	m.sendWindowCh = make(chan struct{})
}

func (m *MuxSession) creditConnRecv(n int64) {
	if n <= 0 {
		return
	}
	var delta uint32
	m.mu.Lock()
	if !m.closed {
		m.connRecvConsumed += n
		if m.connRecvConsumed >= MuxConnWindowBytes/4 {
			delta = boundedUint32(m.connRecvConsumed)
			m.connRecvWindow += int64(delta)
			m.connRecvConsumed -= int64(delta)
		}
	}
	m.mu.Unlock()
	if delta > 0 {
		_ = m.enqueueControl(MuxFrame{
			Type:     FrameWindowUpdate,
			StreamID: 0,
			Payload:  EncodeWindowUpdate(delta),
		})
	}
}

func (m *MuxSession) signalWrite() {
	select {
	case m.writeSig <- struct{}{}:
	default:
	}
}

func (m *MuxSession) popNextWriteFrame() ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.ctrlQueue) > 0 {
		frame := m.ctrlQueue[0]
		m.ctrlQueue[0] = nil
		m.ctrlQueue = m.ctrlQueue[1:]
		return frame, true
	}
	if len(m.dataQueue) > 0 {
		frame := m.dataQueue[0]
		m.dataQueue[0] = nil
		m.dataQueue = m.dataQueue[1:]
		return frame, true
	}
	return nil, false
}

func (m *MuxSession) writeLoop(ctx context.Context) {
	for {
		if frame, ok := m.popNextWriteFrame(); ok {
			if err := m.transport.WriteFrame(ctx, frame); err != nil {
				m.closeWithError(err)
				return
			}
			continue
		}
		select {
		case <-m.writeSig:
		case <-m.done:
			return
		case <-ctx.Done():
			return
		}
	}
}

func (m *MuxSession) readLoop(ctx context.Context) error {
	for {
		raw, err := m.transport.ReadFrame(ctx)
		if err != nil {
			return err
		}
		frame, err := DecodeMuxFrame(raw)
		if err != nil {
			return err
		}
		if err := m.handleFrame(ctx, frame); err != nil {
			return err
		}
	}
}

func (m *MuxSession) handleFrame(ctx context.Context, frame MuxFrame) error {
	switch frame.Type {
	case FramePing:
		if len(frame.Payload) > muxMaxPingPayload {
			return errNew(ErrorCodeProtocolViolation, "ping payload too large")
		}
		return m.enqueueControl(MuxFrame{
			Type:     FramePong,
			StreamID: 0,
			Payload:  frame.Payload,
		})
	case FramePong:
		m.mu.Lock()
		if ch, ok := m.pings[string(frame.Payload)]; ok {
			delete(m.pings, string(frame.Payload))
			close(ch)
		}
		m.mu.Unlock()
		return nil
	case FrameWindowUpdate:
		delta, err := DecodeWindowUpdate(frame.Payload)
		if err != nil {
			return err
		}
		inc := int64(delta)
		m.mu.Lock()
		if frame.StreamID == 0 {
			if inc > math.MaxInt32 || m.connSendWindow > math.MaxInt32-inc {
				m.mu.Unlock()
				return errNew(ErrorCodeFlowControl, "connection send window overflow")
			}
			m.connSendWindow += inc
			m.notifySendWindowLocked()
			m.mu.Unlock()
			return nil
		}
		if st, ok := m.streams[frame.StreamID]; ok {
			if inc > math.MaxInt32 || st.sendWindow > math.MaxInt32-inc {
				m.mu.Unlock()
				_ = st.Reset(RstFlowControl)
				return nil
			}
			st.sendWindow += inc
			m.notifySendWindowLocked()
		}
		m.mu.Unlock()
		return nil
	case FrameOpenHTTP:
		if frame.StreamID == 0 {
			return errNew(ErrorCodeProtocolViolation, "open_http stream_id must be non-zero")
		}
		m.handleOpenHTTPFrame(ctx, frame)
		return nil
	case FrameOpenWS:
		if frame.StreamID == 0 {
			return errNew(ErrorCodeProtocolViolation, "open_ws stream_id must be non-zero")
		}
		m.handleOpenWSFrame(ctx, frame)
		return nil
	case FrameHTTPRespHead:
		m.handleHTTPRespHeadFrame(frame)
		return nil
	case FrameWSAccept:
		m.handleWSAcceptFrame(frame)
		return nil
	case FrameStreamData:
		return m.handleDataFrame(frame)
	case FrameWSText, FrameWSBin:
		return m.handleWSDataFrame(frame)
	case FrameWSClose:
		m.handleWSCloseFrame(frame)
		return nil
	case FrameStreamRST:
		st := m.lookupStream(frame.StreamID)
		if st == nil {
			return nil
		}
		code, err := DecodeStreamRST(frame.Payload)
		if err != nil {
			return err
		}
		st.forceClose(errNew(ErrorCodeStreamClosed, rstReasonText(code)))
		m.removeStream(frame.StreamID)
		return nil
	default:
		return errNew(ErrorCodeProtocolViolation, "unknown mux frame type")
	}
}

func (m *MuxSession) handleOpenHTTPFrame(ctx context.Context, frame MuxFrame) {
	var head OpenHTTPPayload
	if err := json.Unmarshal(frame.Payload, &head); err != nil {
		_ = m.enqueueControl(MuxFrame{Type: FrameStreamRST, StreamID: frame.StreamID, Payload: EncodeStreamRST(RstProtocolError)})
		return
	}
	st, err := m.acceptInboundStream(frame.StreamID, false)
	if err != nil {
		_ = m.enqueueControl(MuxFrame{Type: FrameStreamRST, StreamID: frame.StreamID, Payload: EncodeStreamRST(RstStreamLimit)})
		return
	}
	if m.callbacks.OnOpenHTTP == nil {
		_ = st.Reset(RstProtocolError)
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.callbacks.OnOpenHTTP(ctx, st, head)
	}()
}

func (m *MuxSession) handleOpenWSFrame(ctx context.Context, frame MuxFrame) {
	var head OpenWSPayload
	if err := json.Unmarshal(frame.Payload, &head); err != nil {
		_ = m.enqueueControl(MuxFrame{Type: FrameStreamRST, StreamID: frame.StreamID, Payload: EncodeStreamRST(RstProtocolError)})
		return
	}
	st, err := m.acceptInboundStream(frame.StreamID, true)
	if err != nil {
		_ = m.enqueueControl(MuxFrame{Type: FrameStreamRST, StreamID: frame.StreamID, Payload: EncodeStreamRST(RstStreamLimit)})
		return
	}
	if m.callbacks.OnOpenWS == nil {
		_ = st.Reset(RstProtocolError)
		return
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.callbacks.OnOpenWS(ctx, st, head)
	}()
}

func (m *MuxSession) handleHTTPRespHeadFrame(frame MuxFrame) {
	st := m.lookupStream(frame.StreamID)
	if st == nil {
		return
	}
	var head HTTPRespHeadPayload
	if err := json.Unmarshal(frame.Payload, &head); err != nil {
		_ = st.Reset(RstProtocolError)
		return
	}
	st.deliverRespHead(head)
}

func (m *MuxSession) handleWSAcceptFrame(frame MuxFrame) {
	st := m.lookupStream(frame.StreamID)
	if st == nil {
		return
	}
	var head WSAcceptPayload
	if len(frame.Payload) > 0 {
		if err := json.Unmarshal(frame.Payload, &head); err != nil {
			_ = st.Reset(RstProtocolError)
			return
		}
	}
	st.deliverWSAccept(head)
}

func (m *MuxSession) handleWSCloseFrame(frame MuxFrame) {
	st := m.lookupStream(frame.StreamID)
	if st == nil {
		return
	}
	info, err := DecodeWSClose(frame.Payload)
	if err != nil {
		_ = st.Reset(RstProtocolError)
		return
	}
	st.deliverWSClose(info)
	m.removeStream(frame.StreamID)
}

func (m *MuxSession) acceptInboundStream(sid uint32, isWS bool) (*MuxStream, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errNew(ErrorCodeStreamClosed, "mux session is closed")
	}
	if _, exists := m.streams[sid]; exists {
		return nil, errNew(ErrorCodeProtocolViolation, "duplicate stream id")
	}
	if len(m.streams) >= m.maxStreams {
		return nil, errNew(ErrorCodeStreamLimit, "maximum concurrent mux streams reached")
	}
	st := newMuxStream(m, sid, isWS)
	m.streams[sid] = st
	return st, nil
}

func (m *MuxSession) lookupStream(sid uint32) *MuxStream {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.streams[sid]
}

func (m *MuxSession) handleDataFrame(frame MuxFrame) error {
	n := int64(len(frame.Payload))
	m.mu.Lock()
	if n > m.connRecvWindow {
		m.mu.Unlock()
		return errNew(ErrorCodeFlowControl, "connection receive window exceeded")
	}
	st, ok := m.streams[frame.StreamID]
	if !ok {
		m.connRecvWindow -= n
		m.mu.Unlock()
		m.creditConnRecv(n)
		return nil
	}
	if n > st.recvWindow {
		m.mu.Unlock()
		_ = st.Reset(RstFlowControl)
		return nil
	}
	m.connRecvWindow -= n
	st.recvWindow -= n
	m.mu.Unlock()

	st.deliverData(frame.Payload, frame.Flags&MuxFlagEOF != 0)
	return nil
}

func (m *MuxSession) handleWSDataFrame(frame MuxFrame) error {
	n := int64(len(frame.Payload))
	m.mu.Lock()
	if n > m.connRecvWindow {
		m.mu.Unlock()
		return errNew(ErrorCodeFlowControl, "connection receive window exceeded")
	}
	st, ok := m.streams[frame.StreamID]
	if !ok {
		m.connRecvWindow -= n
		m.mu.Unlock()
		m.creditConnRecv(n)
		return nil
	}
	if n > st.recvWindow {
		m.mu.Unlock()
		_ = st.Reset(RstFlowControl)
		return nil
	}
	m.connRecvWindow -= n
	st.recvWindow -= n
	m.mu.Unlock()

	if earlyCredit, err := st.deliverWSChunk(frame.Type == FrameWSBin, frame.Payload, frame.Flags&MuxFlagFIN != 0); err != nil {
		m.creditConnRecv(n)
		rstCode := RstFrameTooLarge
		if fault.HasCode(err, ErrorCodeProtocolViolation) {
			rstCode = RstProtocolError
		}
		_ = st.Reset(rstCode)
	} else if earlyCredit > 0 {
		st.creditRecv(earlyCredit)
	}
	return nil
}

func rstReasonText(code uint32) string {
	switch code {
	case RstNormal:
		return "stream closed"
	case RstProtocolError:
		return "stream protocol error"
	case RstFlowControl:
		return "stream flow control error"
	case RstFrameTooLarge:
		return "stream frame too large"
	case RstStreamLimit:
		return "stream limit exceeded"
	case RstCancelled:
		return "stream cancelled"
	default:
		return "stream reset"
	}
}

type dataChunk struct {
	data []byte
	eof  bool
}

type wsQueuedMessage struct {
	msg        WSMessage
	creditSize int64
}

type MuxStream struct {
	sess       *MuxSession
	id         uint32
	isWS       bool
	sendWindow int64
	recvWindow int64

	mu                sync.Mutex
	recvConsumed      int64
	closed            bool
	closeErr          error
	wsClose           *WSCloseInfo
	wsFragCreditBytes int64

	dataChunks  []dataChunk
	dataEOF     bool
	dataSig     chan struct{}
	unreadBytes int64

	wsFragActive bool
	wsFragBinary bool
	wsFragBuf    []byte
	wsReadLimit  int64
	wsMessages   []wsQueuedMessage
	wsSig        chan struct{}

	respHeadCh chan HTTPRespHeadPayload
	respHeadOK bool

	wsAcceptCh chan WSAcceptPayload
	wsAcceptOK bool

	done      chan struct{}
	closeOnce sync.Once
}

func newMuxStream(sess *MuxSession, id uint32, isWS bool) *MuxStream {
	return &MuxStream{
		sess:        sess,
		id:          id,
		isWS:        isWS,
		sendWindow:  MuxStreamWindowBytes,
		recvWindow:  MuxStreamWindowBytes,
		dataSig:     make(chan struct{}, 1),
		wsReadLimit: MuxMaxWSMessageBytes,
		wsSig:       make(chan struct{}, 1),
		respHeadCh:  make(chan HTTPRespHeadPayload, 1),
		wsAcceptCh:  make(chan WSAcceptPayload, 1),
		done:        make(chan struct{}),
	}
}

func (s *MuxStream) ID() uint32 {
	return s.id
}

func (s *MuxStream) SetWSReadLimit(limit int64) {
	if limit <= 0 || limit > MuxMaxWSMessageBytes {
		limit = MuxMaxWSMessageBytes
	}
	s.mu.Lock()
	s.wsReadLimit = limit
	s.mu.Unlock()
}

func (s *MuxStream) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *MuxStream) closeError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closeErr != nil {
		return s.closeErr
	}
	return errNew(ErrorCodeStreamClosed, "mux stream closed")
}

func (s *MuxStream) forceClose(err error) {
	s.closeOnce.Do(func() {
		if err == nil {
			err = errNew(ErrorCodeStreamClosed, "mux stream closed")
		}
		s.mu.Lock()
		s.closed = true
		s.closeErr = err
		s.mu.Unlock()
		close(s.done)
	})
}

func (s *MuxStream) drainUnreadBytes() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	dropped := s.unreadBytes
	s.unreadBytes = 0
	s.dataChunks = nil
	s.wsFragBuf = nil
	s.wsMessages = nil
	return dropped
}

func (s *MuxStream) deliverRespHead(head HTTPRespHeadPayload) {
	s.mu.Lock()
	if s.respHeadOK || s.closed {
		s.mu.Unlock()
		return
	}
	s.respHeadOK = true
	s.mu.Unlock()
	select {
	case s.respHeadCh <- head:
	default:
	}
}

func (s *MuxStream) ReadHTTPRespHead(ctx context.Context) (HTTPRespHeadPayload, error) {
	select {
	case head := <-s.respHeadCh:
		return head, nil
	case <-s.done:
		return HTTPRespHeadPayload{}, s.closeError()
	case <-ctx.Done():
		return HTTPRespHeadPayload{}, ctx.Err()
	}
}

func (s *MuxStream) WriteHTTPRespHead(head HTTPRespHeadPayload) error {
	raw, err := json.Marshal(head)
	if err != nil {
		return errWrap(ErrorCodeInvalidArgument, "marshal http_resp_head", err)
	}
	return s.sess.enqueueControl(MuxFrame{
		Type:     FrameHTTPRespHead,
		StreamID: s.id,
		Payload:  raw,
	})
}

func (s *MuxStream) deliverWSAccept(head WSAcceptPayload) {
	s.mu.Lock()
	if s.wsAcceptOK || s.closed {
		s.mu.Unlock()
		return
	}
	s.wsAcceptOK = true
	s.mu.Unlock()
	select {
	case s.wsAcceptCh <- head:
	default:
	}
}

func (s *MuxStream) waitWSAccept(ctx context.Context) error {
	select {
	case <-s.wsAcceptCh:
		return nil
	case <-s.done:
		return s.closeError()
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *MuxStream) WriteWSAccept(head WSAcceptPayload) error {
	raw, err := json.Marshal(head)
	if err != nil {
		return errWrap(ErrorCodeInvalidArgument, "marshal ws_accept", err)
	}
	return s.sess.enqueueControl(MuxFrame{
		Type:     FrameWSAccept,
		StreamID: s.id,
		Payload:  raw,
	})
}

func (s *MuxStream) deliverData(payload []byte, eof bool) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.sess.creditConnRecv(int64(len(payload)))
		return
	}
	if len(payload) > 0 || eof {
		s.dataChunks = append(s.dataChunks, dataChunk{data: payload, eof: eof})
		s.unreadBytes += int64(len(payload))
	}
	if eof {
		s.dataEOF = true
	}
	s.mu.Unlock()
	select {
	case s.dataSig <- struct{}{}:
	default:
	}
}

func (s *MuxStream) ReadData(ctx context.Context) (data []byte, eof bool, err error) {
	for {
		s.mu.Lock()
		if len(s.dataChunks) > 0 {
			chunk := s.dataChunks[0]
			s.dataChunks[0] = dataChunk{}
			s.dataChunks = s.dataChunks[1:]
			n := int64(len(chunk.data))
			s.unreadBytes -= n
			s.mu.Unlock()
			if n > 0 {
				s.creditRecv(n)
			}
			return chunk.data, chunk.eof, nil
		}
		if s.dataEOF {
			s.mu.Unlock()
			return nil, true, io.EOF
		}
		if s.closed {
			err := s.closeErr
			s.mu.Unlock()
			return nil, false, err
		}
		s.mu.Unlock()

		select {
		case <-s.dataSig:
		case <-s.done:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
}

func (s *MuxStream) WriteData(ctx context.Context, data []byte, eof bool) error {
	if len(data) == 0 {
		if !eof {
			return nil
		}
		return s.sess.enqueueData(ctx, s, MuxFrame{
			Type:     FrameStreamData,
			Flags:    MuxFlagEOF,
			StreamID: s.id,
		})
	}
	for len(data) > 0 {
		chunkLen := min(len(data), MuxMaxChunkBytes)
		chunk := data[:chunkLen]
		data = data[chunkLen:]
		var flags byte
		if eof && len(data) == 0 {
			flags = MuxFlagEOF
		}
		if err := s.sess.enqueueData(ctx, s, MuxFrame{
			Type:     FrameStreamData,
			Flags:    flags,
			StreamID: s.id,
			Payload:  chunk,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *MuxStream) deliverWSChunk(binaryMsg bool, payload []byte, fin bool) (int64, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.sess.creditConnRecv(int64(len(payload)))
		return 0, nil
	}
	if !s.wsFragActive {
		s.wsFragActive = true
		s.wsFragBinary = binaryMsg
		s.wsFragBuf = s.wsFragBuf[:0]
		s.wsFragCreditBytes = 0
	} else if s.wsFragBinary != binaryMsg {
		s.mu.Unlock()
		return 0, errNew(ErrorCodeProtocolViolation, "mixed websocket fragment types")
	}
	if int64(len(s.wsFragBuf))+int64(len(payload)) > s.wsReadLimit {
		s.mu.Unlock()
		return 0, errNew(ErrorCodeFrameTooLarge, "reassembled websocket message exceeds read limit")
	}
	s.wsFragBuf = append(s.wsFragBuf, payload...)
	var earlyCredit int64
	if !fin && len(s.wsMessages) == 0 {
		earlyCredit = int64(len(payload))
	} else {
		s.wsFragCreditBytes += int64(len(payload))
		s.unreadBytes += int64(len(payload))
	}
	if fin {
		msgData := make([]byte, len(s.wsFragBuf))
		copy(msgData, s.wsFragBuf)
		s.wsMessages = append(s.wsMessages, wsQueuedMessage{
			msg: WSMessage{
				Binary: s.wsFragBinary,
				Data:   msgData,
			},
			creditSize: s.wsFragCreditBytes,
		})
		s.wsFragActive = false
		s.wsFragBuf = s.wsFragBuf[:0]
		s.wsFragCreditBytes = 0
	}
	s.mu.Unlock()
	if fin {
		select {
		case s.wsSig <- struct{}{}:
		default:
		}
	}
	return earlyCredit, nil
}

func (s *MuxStream) deliverWSClose(info WSCloseInfo) {
	s.mu.Lock()
	s.wsClose = &info
	s.mu.Unlock()
	s.forceClose(errNew(ErrorCodeStreamClosed, "websocket closed by peer"))
	select {
	case s.wsSig <- struct{}{}:
	default:
	}
}

func (s *MuxStream) ReadWSMessage(ctx context.Context) (WSMessage, error) {
	for {
		s.mu.Lock()
		if len(s.wsMessages) > 0 {
			entry := s.wsMessages[0]
			s.wsMessages[0] = wsQueuedMessage{}
			s.wsMessages = s.wsMessages[1:]
			n := entry.creditSize
			s.unreadBytes -= n
			if len(s.wsMessages) == 0 && s.wsFragActive && s.wsFragCreditBytes > 0 {
				released := s.wsFragCreditBytes
				s.wsFragCreditBytes = 0
				s.unreadBytes -= released
				n += released
			}
			s.mu.Unlock()
			if n > 0 {
				s.creditRecv(n)
			}
			return entry.msg, nil
		}
		if s.closed {
			err := s.closeErr
			s.mu.Unlock()
			return WSMessage{}, err
		}
		s.mu.Unlock()

		select {
		case <-s.wsSig:
		case <-s.done:
		case <-ctx.Done():
			return WSMessage{}, ctx.Err()
		}
	}
}

func (s *MuxStream) WriteWSMessage(ctx context.Context, binaryMsg bool, data []byte) error {
	frameType := FrameWSText
	if binaryMsg {
		frameType = FrameWSBin
	}
	if len(data) == 0 {
		return s.sess.enqueueData(ctx, s, MuxFrame{
			Type:     frameType,
			Flags:    MuxFlagFIN,
			StreamID: s.id,
		})
	}
	for len(data) > 0 {
		chunkLen := min(len(data), MuxMaxChunkBytes)
		chunk := data[:chunkLen]
		data = data[chunkLen:]
		var flags byte
		if len(data) == 0 {
			flags = MuxFlagFIN
		}
		if err := s.sess.enqueueData(ctx, s, MuxFrame{
			Type:     frameType,
			Flags:    flags,
			StreamID: s.id,
			Payload:  chunk,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *MuxStream) CloseWS(code uint16, reason string) error {
	err := s.sess.enqueueControl(MuxFrame{
		Type:     FrameWSClose,
		StreamID: s.id,
		Payload:  EncodeWSClose(code, reason),
	})
	s.forceClose(errNew(ErrorCodeStreamClosed, "websocket closed locally"))
	s.sess.removeStream(s.id)
	return err
}

func (s *MuxStream) Reset(code uint32) error {
	err := s.sess.enqueueControl(MuxFrame{
		Type:     FrameStreamRST,
		StreamID: s.id,
		Payload:  EncodeStreamRST(code),
	})
	s.forceClose(errNew(ErrorCodeStreamClosed, rstReasonText(code)))
	s.sess.removeStream(s.id)
	return err
}

func (s *MuxStream) Finish() {
	s.forceClose(errNew(ErrorCodeStreamClosed, "mux stream finished"))
	s.sess.removeStream(s.id)
}

func (s *MuxStream) creditRecv(n int64) {
	if n <= 0 {
		return
	}
	var streamDelta uint32
	s.sess.mu.Lock()
	if !s.sess.closed {
		s.recvConsumed += n
		if s.recvConsumed >= MuxStreamWindowBytes/4 {
			streamDelta = boundedUint32(s.recvConsumed)
			s.recvWindow += int64(streamDelta)
			s.recvConsumed -= int64(streamDelta)
		}
	}
	s.sess.mu.Unlock()

	if streamDelta > 0 {
		_ = s.sess.enqueueControl(MuxFrame{
			Type:     FrameWindowUpdate,
			StreamID: s.id,
			Payload:  EncodeWindowUpdate(streamDelta),
		})
	}
	s.sess.creditConnRecv(n)
}
