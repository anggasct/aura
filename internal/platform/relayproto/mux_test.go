package relayproto

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

type pipeFrameTransport struct {
	in        <-chan []byte
	out       chan<- []byte
	closed    chan struct{}
	closeOnce sync.Once
}

func newPipeTransports() (a, b *pipeFrameTransport) {
	chAB := make(chan []byte, 32)
	chBA := make(chan []byte, 32)
	a = &pipeFrameTransport{in: chBA, out: chAB, closed: make(chan struct{})}
	b = &pipeFrameTransport{in: chAB, out: chBA, closed: make(chan struct{})}
	return a, b
}

func (p *pipeFrameTransport) ReadFrame(ctx context.Context) ([]byte, error) {
	select {
	case frame := <-p.in:
		return frame, nil
	case <-p.closed:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *pipeFrameTransport) WriteFrame(ctx context.Context, frame []byte) error {
	cp := bytes.Clone(frame)
	select {
	case p.out <- cp:
		return nil
	case <-p.closed:
		return io.ErrClosedPipe
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *pipeFrameTransport) Close() error {
	p.closeOnce.Do(func() { close(p.closed) })
	return nil
}

func TestMux5MiBStreamingAndControlPriority(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	clientTr, serverTr := newPipeTransports()

	serverSess, err := NewMuxSession(serverTr, MuxSessionCallbacks{
		OnOpenHTTP: func(sCtx context.Context, st *MuxStream, _ OpenHTTPPayload) {
			defer st.Finish()
			var buf bytes.Buffer
			for {
				chunk, eof, rErr := st.ReadData(sCtx)
				if len(chunk) > 0 {
					_, _ = buf.Write(chunk)
				}
				if eof || errors.Is(rErr, io.EOF) {
					break
				}
				if rErr != nil {
					return
				}
			}
			_ = st.WriteHTTPRespHead(HTTPRespHeadPayload{Status: 200})
			_ = st.WriteData(sCtx, buf.Bytes(), true)
		},
	})
	if err != nil {
		t.Fatalf("server mux: %v", err)
	}
	clientSess, err := NewMuxSession(clientTr, MuxSessionCallbacks{})
	if err != nil {
		t.Fatalf("client mux: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = serverSess.Run(ctx)
	}()
	go func() {
		defer wg.Done()
		_ = clientSess.Run(ctx)
	}()

	payload := make([]byte, 5<<20)
	if _, err := rand.Read(payload); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}

	st, err := clientSess.OpenHTTP(ctx, OpenHTTPPayload{Method: "POST", Path: "/upload"})
	if err != nil {
		t.Fatalf("OpenHTTP: %v", err)
	}

	pingErrCh := make(chan error, 1)
	go func() {
		pingErrCh <- clientSess.Ping(ctx)
	}()

	if err := st.WriteData(ctx, payload, true); err != nil {
		t.Fatalf("WriteData 5MiB: %v", err)
	}
	head, err := st.ReadHTTPRespHead(ctx)
	if err != nil {
		t.Fatalf("ReadHTTPRespHead: %v", err)
	}
	if head.Status != 200 {
		t.Fatalf("status = %d, want 200", head.Status)
	}
	var resp bytes.Buffer
	for {
		chunk, eof, rErr := st.ReadData(ctx)
		if len(chunk) > 0 {
			_, _ = resp.Write(chunk)
		}
		if eof || errors.Is(rErr, io.EOF) {
			break
		}
		if rErr != nil {
			t.Fatalf("ReadData: %v", rErr)
		}
	}
	st.Finish()

	if !bytes.Equal(resp.Bytes(), payload) {
		t.Fatalf("echoed 5MiB payload mismatch (got %d bytes, want %d)", resp.Len(), len(payload))
	}
	if err := <-pingErrCh; err != nil {
		t.Fatalf("concurrent Ping failed: %v", err)
	}

	_ = clientSess.Close()
	_ = serverSess.Close()
	wg.Wait()
}

func TestMuxFragmentedWSUpTo1MiBAndOversizedReject(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	clientTr, serverTr := newPipeTransports()

	serverSess, err := NewMuxSession(serverTr, MuxSessionCallbacks{
		OnOpenWS: func(sCtx context.Context, st *MuxStream, _ OpenWSPayload) {
			defer st.Finish()
			if err := st.WriteWSAccept(WSAcceptPayload{}); err != nil {
				return
			}
			for {
				msg, rErr := st.ReadWSMessage(sCtx)
				if rErr != nil {
					return
				}
				if wErr := st.WriteWSMessage(sCtx, msg.Binary, msg.Data); wErr != nil {
					return
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("server mux: %v", err)
	}
	clientSess, err := NewMuxSession(clientTr, MuxSessionCallbacks{})
	if err != nil {
		t.Fatalf("client mux: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = serverSess.Run(ctx)
	}()
	go func() {
		defer wg.Done()
		_ = clientSess.Run(ctx)
	}()

	ws, err := clientSess.OpenWS(ctx, OpenWSPayload{Path: "/v1/app/realtime"})
	if err != nil {
		t.Fatalf("OpenWS: %v", err)
	}

	largeBin := make([]byte, 768*1024)
	if _, err := rand.Read(largeBin); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	if err := ws.WriteWSMessage(ctx, true, largeBin); err != nil {
		t.Fatalf("WriteWSMessage 768KiB: %v", err)
	}
	echoed, err := ws.ReadWSMessage(ctx)
	if err != nil {
		t.Fatalf("ReadWSMessage 768KiB: %v", err)
	}
	if !echoed.Binary || !bytes.Equal(echoed.Data, largeBin) {
		t.Fatal("768KiB WS binary echo mismatch")
	}

	tooBig := make([]byte, MuxMaxWSMessageBytes+1024)
	if err := ws.WriteWSMessage(ctx, false, tooBig); err != nil {
		t.Fatalf("WriteWSMessage oversized: %v", err)
	}
	if _, err := ws.ReadWSMessage(ctx); !fault.HasCode(err, ErrorCodeStreamClosed) {
		t.Fatalf("expected stream_closed after oversized WS message, got %v", err)
	}

	_ = clientSess.Close()
	_ = serverSess.Close()
	wg.Wait()
}

func TestMuxPipelinedSmallAndLargeFragmentedWSNoDeadlock(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	clientTr, serverTr := newPipeTransports()

	serverStreamCh := make(chan *MuxStream, 1)
	serverSess, err := NewMuxSession(serverTr, MuxSessionCallbacks{
		OnOpenWS: func(_ context.Context, st *MuxStream, _ OpenWSPayload) {
			if err := st.WriteWSAccept(WSAcceptPayload{}); err != nil {
				return
			}
			serverStreamCh <- st
		},
	})
	if err != nil {
		t.Fatalf("server mux: %v", err)
	}
	clientSess, err := NewMuxSession(clientTr, MuxSessionCallbacks{})
	if err != nil {
		t.Fatalf("client mux: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = serverSess.Run(ctx)
	}()
	go func() {
		defer wg.Done()
		_ = clientSess.Run(ctx)
	}()

	clientWS, err := clientSess.OpenWS(ctx, OpenWSPayload{Path: "/v1/app/realtime"})
	if err != nil {
		t.Fatalf("OpenWS: %v", err)
	}
	serverWS := <-serverStreamCh

	smallMsg := bytes.Repeat([]byte("s"), 100)
	largeMsg := make([]byte, 300*1024)
	if _, err := rand.Read(largeMsg); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}

	writeDone := make(chan error, 1)
	go func() {
		if wErr := clientWS.WriteWSMessage(ctx, false, smallMsg); wErr != nil {
			writeDone <- wErr
			return
		}
		writeDone <- clientWS.WriteWSMessage(ctx, true, largeMsg)
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		serverWS.mu.Lock()
		ready := len(serverWS.wsMessages) == 1 && serverWS.wsFragActive && serverWS.wsFragCreditBytes > 0
		serverWS.mu.Unlock()
		if ready {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("timed out waiting for pipelined fragments")
		case <-time.After(5 * time.Millisecond):
		}
	}

	got1, err := serverWS.ReadWSMessage(ctx)
	if err != nil {
		t.Fatalf("ReadWSMessage 1: %v", err)
	}
	if got1.Binary || !bytes.Equal(got1.Data, smallMsg) {
		t.Fatal("first pipelined WS message mismatch")
	}
	got2, err := serverWS.ReadWSMessage(ctx)
	if err != nil {
		t.Fatalf("ReadWSMessage 2: %v", err)
	}
	if !got2.Binary || !bytes.Equal(got2.Data, largeMsg) {
		t.Fatal("second pipelined 300KiB fragmented WS message mismatch")
	}
	if err := <-writeDone; err != nil {
		t.Fatalf("pipelined writer error: %v", err)
	}

	serverWS.Finish()
	clientWS.Finish()
	_ = clientSess.Close()
	_ = serverSess.Close()
	wg.Wait()
}

func TestMuxWindowUpdateOverflowRejected(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	clientTr, serverTr := newPipeTransports()
	serverSess, err := NewMuxSession(serverTr, MuxSessionCallbacks{})
	if err != nil {
		t.Fatalf("server mux: %v", err)
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- serverSess.Run(ctx)
	}()

	rawFrame, err := EncodeMuxFrame(MuxFrame{
		Type:     FrameWindowUpdate,
		StreamID: 0,
		Payload:  EncodeWindowUpdate(0x7fffffff),
	})
	if err != nil {
		t.Fatalf("EncodeMuxFrame: %v", err)
	}
	if err := clientTr.WriteFrame(ctx, rawFrame); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}

	runErr := <-errCh
	if !fault.HasCode(runErr, ErrorCodeFlowControl) {
		t.Fatalf("expected flow_control on WINDOW_UPDATE overflow, got %v", runErr)
	}
	_ = clientTr.Close()
}
