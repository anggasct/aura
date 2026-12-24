package appchannel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/coder/websocket"
)

const (
	relayUnauthRatePerMin = 30.0
	relayUnauthBurst      = 10.0
)

type relayContextKey struct{}

type relayRequestMeta struct {
	sessionID string
	bindDev   func(deviceID string) error
}

func withRelayRequest(ctx context.Context, sessionID string, bindDev func(deviceID string) error) context.Context {
	return context.WithValue(ctx, relayContextKey{}, &relayRequestMeta{
		sessionID: sessionID,
		bindDev:   bindDev,
	})
}

func relayRequestFromContext(ctx context.Context) (*relayRequestMeta, bool) {
	if ctx == nil {
		return nil, false
	}
	meta, ok := ctx.Value(relayContextKey{}).(*relayRequestMeta)
	return meta, ok && meta != nil
}

func isRelayRequest(ctx context.Context) bool {
	_, ok := relayRequestFromContext(ctx)
	return ok
}

func relaySyntheticOrigin(routeID string) string {
	return "https://" + routeID + ".relay.aura.internal"
}

func (m *RelayManager) handleMuxHTTP(ctx context.Context, sess *relayDaemonSession, st *relayproto.MuxStream, head relayproto.OpenHTTPPayload) {
	defer st.Finish()

	method := strings.TrimSpace(head.Method)
	if method == "" {
		_ = st.Reset(relayproto.RstProtocolError)
		return
	}
	rawPath := strings.TrimSpace(head.Path)
	if !strings.HasPrefix(rawPath, "/") {
		_ = st.Reset(relayproto.RstProtocolError)
		return
	}

	origin := relaySyntheticOrigin(sess.routeID)
	reqCtx := withRelayRequest(ctx, sess.idHex, sess.bindDevice)
	bodyReader := newMuxStreamBodyReader(reqCtx, st)
	defer func() { _ = bodyReader.Close() }()

	req, err := http.NewRequestWithContext(reqCtx, method, origin+rawPath, bodyReader)
	if err != nil {
		_ = st.Reset(relayproto.RstProtocolError)
		return
	}
	for k, vals := range head.Headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	req.RemoteAddr = "relay-session:" + sess.idHex

	rw := newRelayHTTPResponseWriter(reqCtx, st)

	if sess.deviceID() == "" && !m.unauthLimiter.AllowN("relay-unauth", 1) {
		writeAppError(rw, http.StatusTooManyRequests, ErrorCodeRateLimited, "relay unauthenticated rate limit exceeded")
		rw.finish()
		return
	}

	m.handler.ServeHTTP(rw, req)
	rw.finish()
}

func (m *RelayManager) handleMuxWS(ctx context.Context, sess *relayDaemonSession, mux *relayproto.MuxSession, st *relayproto.MuxStream, head relayproto.OpenWSPayload) {
	defer st.Finish()

	rawPath := strings.TrimSpace(head.Path)
	if !strings.HasPrefix(rawPath, "/") {
		_ = st.Reset(relayproto.RstProtocolError)
		return
	}
	parsedPath, err := url.Parse(rawPath)
	if err != nil || parsedPath.Path != "/v1/app/realtime" {
		_ = st.Reset(relayproto.RstProtocolError)
		return
	}

	origin := relaySyntheticOrigin(sess.routeID)
	reqCtx := withRelayRequest(ctx, sess.idHex, sess.bindDevice)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, origin+rawPath, http.NoBody)
	if err != nil {
		_ = st.Reset(relayproto.RstProtocolError)
		return
	}
	for k, vals := range head.Headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	req.RemoteAddr = "relay-session:" + sess.idHex

	if sess.deviceID() == "" && !m.unauthLimiter.AllowN("relay-unauth", 1) {
		_ = st.Reset(relayproto.RstProtocolError)
		return
	}

	discardW := &discardHTTPResponseWriter{headers: make(http.Header)}
	dev, authCtx, ok := m.handler.authenticateDevice(discardW, req)
	if !ok {
		_ = st.Reset(relayproto.RstProtocolError)
		return
	}
	if !m.handler.deviceLimiter.Allow(dev.ID) {
		_ = st.Reset(relayproto.RstProtocolError)
		return
	}
	if err := st.WriteWSAccept(relayproto.WSAcceptPayload{}); err != nil {
		_ = st.Reset(relayproto.RstInternal)
		return
	}
	wsConn := &relayWSConn{
		st:  st,
		mux: mux,
	}
	m.handler.serveRealtimeConn(reqCtx, req, wsConn, dev, authCtx)
}

type muxStreamBodyReader struct {
	readChunk func() ([]byte, bool, error)
	buf       []byte
	eof       bool
	done      bool
}

func newMuxStreamBodyReader(ctx context.Context, st *relayproto.MuxStream) *muxStreamBodyReader {
	return &muxStreamBodyReader{
		readChunk: func() ([]byte, bool, error) {
			return st.ReadData(ctx)
		},
	}
}

func (r *muxStreamBodyReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, io.EOF
	}
	for len(r.buf) == 0 {
		if r.eof {
			return 0, io.EOF
		}
		chunk, isEOF, err := r.readChunk()
		if len(chunk) > 0 {
			r.buf = chunk
		}
		if isEOF || errors.Is(err, io.EOF) {
			r.eof = true
			if len(r.buf) == 0 {
				return 0, io.EOF
			}
			break
		}
		if err != nil {
			return 0, err
		}
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

func (r *muxStreamBodyReader) Close() error {
	r.done = true
	return nil
}

type relayHTTPResponseWriter struct {
	writeHead   func(relayproto.HTTPRespHeadPayload) error
	writeChunk  func([]byte, bool) error
	headers     http.Header
	wroteHeader bool
	finished    bool
	writeErr    error
}

func newRelayHTTPResponseWriter(ctx context.Context, st *relayproto.MuxStream) *relayHTTPResponseWriter {
	return &relayHTTPResponseWriter{
		writeHead: st.WriteHTTPRespHead,
		writeChunk: func(p []byte, eof bool) error {
			return st.WriteData(ctx, p, eof)
		},
		headers: make(http.Header),
	}
}

func (w *relayHTTPResponseWriter) Header() http.Header {
	return w.headers
}

func (w *relayHTTPResponseWriter) WriteHeader(statusCode int) {
	if w.wroteHeader || w.writeErr != nil {
		return
	}
	w.wroteHeader = true
	hdrs := make(map[string][]string, len(w.headers))
	for k, v := range w.headers {
		cp := make([]string, len(v))
		copy(cp, v)
		hdrs[k] = cp
	}
	if err := w.writeHead(relayproto.HTTPRespHeadPayload{
		Status:  statusCode,
		Headers: hdrs,
	}); err != nil {
		w.writeErr = err
	}
}

func (w *relayHTTPResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		if w.headers.Get("Content-Type") == "" && len(p) > 0 {
			w.headers.Set("Content-Type", http.DetectContentType(p))
		}
		w.WriteHeader(http.StatusOK)
	}
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	if len(p) == 0 {
		return 0, nil
	}
	if err := w.writeChunk(p, false); err != nil {
		w.writeErr = err
		return 0, err
	}
	return len(p), nil
}

func (w *relayHTTPResponseWriter) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
}

func (w *relayHTTPResponseWriter) finish() {
	if w.finished {
		return
	}
	w.finished = true
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.writeErr == nil {
		_ = w.writeChunk(nil, true)
	}
}

type discardHTTPResponseWriter struct {
	headers http.Header
	status  int
	body    bytes.Buffer
}

func (d *discardHTTPResponseWriter) Header() http.Header {
	return d.headers
}

func (d *discardHTTPResponseWriter) WriteHeader(code int) {
	d.status = code
}

func (d *discardHTTPResponseWriter) Write(p []byte) (int, error) {
	return d.body.Write(p)
}

type relayWSConn struct {
	st        *relayproto.MuxStream
	mux       *relayproto.MuxSession
	closeOnce sync.Once
}

var _ realtimeConn = (*relayWSConn)(nil)

func (c *relayWSConn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	msg, err := c.st.ReadWSMessage(ctx)
	if err != nil {
		return 0, nil, err
	}
	if msg.Binary {
		return websocket.MessageBinary, msg.Data, nil
	}
	return websocket.MessageText, msg.Data, nil
}

func (c *relayWSConn) Write(ctx context.Context, typ websocket.MessageType, p []byte) error {
	return c.st.WriteWSMessage(ctx, typ == websocket.MessageBinary, p)
}

func (c *relayWSConn) Ping(ctx context.Context) error {
	return c.mux.Ping(ctx)
}

func (c *relayWSConn) Close(code websocket.StatusCode, reason string) error {
	var err error
	c.closeOnce.Do(func() {
		rawCode := uint16(1000)
		if code >= 1000 && code <= 4999 {
			rawCode = uint16(code)
		}
		err = c.st.CloseWS(rawCode, reason)
	})
	return err
}

func (c *relayWSConn) SetReadLimit(limit int64) {
	c.st.SetWSReadLimit(limit)
}

type noiseFrameTransport struct {
	sess      *relayDaemonSession
	transport *relayproto.TransportSession
	maxPlain  int
	closed    chan struct{}
	closeOnce sync.Once
}

func (t *noiseFrameTransport) ReadFrame(ctx context.Context) ([]byte, error) {
	select {
	case cipherFrame, ok := <-t.sess.inboundCh:
		if !ok {
			return nil, io.EOF
		}
		plain, err := t.transport.Recv.Decrypt(cipherFrame)
		if err != nil {
			_ = t.Close()
			return nil, err
		}
		return plain, nil
	case <-t.closed:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (t *noiseFrameTransport) WriteFrame(ctx context.Context, frame []byte) error {
	if len(frame) > t.maxPlain {
		return fault.New(ErrorCodePayloadTooLarge, "mux frame exceeds relay transport limit")
	}
	ct, err := t.transport.Send.Encrypt(frame)
	if err != nil {
		return err
	}
	encoded := relayproto.EncodeDaemonFrame(t.sess.id, 0, ct)
	return t.sess.sendDaemonBinary(ctx, encoded)
}

func (t *noiseFrameTransport) Close() error {
	t.closeOnce.Do(func() {
		close(t.closed)
		t.transport.Zero()
	})
	return nil
}

func marshalControlJSON(msg any) ([]byte, error) {
	return json.Marshal(msg)
}
