package cdp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"sync"
	"sync/atomic"
)

const (
	DefaultMaxFrameBytes int64 = 2 << 20
	MaxElevatedFrameCap  int64 = 48 << 20
	eventSubscriberCap         = 64
	readChunkSize              = 32 << 10
)

type Event struct {
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params,omitempty"`
}

type rpcRequest struct {
	ID        int64  `json:"id"`
	SessionID string `json:"sessionId,omitempty"`
	Method    string `json:"method"`
	Params    any    `json:"params,omitempty"`
}

type rpcError struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

type rpcMessage struct {
	ID        int64           `json:"id,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *rpcError       `json:"error,omitempty"`
}

type rpcResponse struct {
	result json.RawMessage
	err    error
}

type eventSub struct {
	method string
	ch     chan Event
}

type Client struct {
	writer        io.WriteCloser
	reader        io.ReadCloser
	maxFrameBytes atomic.Int64
	nextID        atomic.Int64
	droppedEvents atomic.Int64

	writeMu sync.Mutex

	mu         sync.Mutex
	pending    map[int64]chan rpcResponse
	subs       map[int64]eventSub
	nextSubID  int64
	closed     chan struct{}
	closeOnce  sync.Once
	closeErr   error
	readerDone chan struct{}
}

func NewClient(writer io.WriteCloser, reader io.ReadCloser) (*Client, error) {
	if writer == nil || reader == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "cdp pipe reader and writer must not be nil")
	}
	c := &Client{
		writer:     writer,
		reader:     reader,
		pending:    make(map[int64]chan rpcResponse),
		subs:       make(map[int64]eventSub),
		closed:     make(chan struct{}),
		readerDone: make(chan struct{}),
	}
	c.maxFrameBytes.Store(DefaultMaxFrameBytes)
	go c.readLoop()
	return c, nil
}

func (c *Client) DroppedEvents() int64 {
	if c == nil {
		return 0
	}
	return c.droppedEvents.Load()
}

func (c *Client) Subscribe(method string) (events <-chan Event, unsubscribe func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextSubID++
	id := c.nextSubID
	ch := make(chan Event, eventSubscriberCap)
	c.subs[id] = eventSub{method: method, ch: ch}
	return ch, func() {
		c.mu.Lock()
		delete(c.subs, id)
		c.mu.Unlock()
	}
}

func (c *Client) Call(ctx context.Context, sessionID, method string, params, out any) error {
	return c.call(ctx, sessionID, method, params, out)
}

func (c *Client) CallWithFrameCap(ctx context.Context, sessionID, method string, params, out any, frameCap int64) error {
	if c == nil {
		return Errorf(ErrorCodeInvalidArgument, "cdp client must not be nil")
	}
	if frameCap < DefaultMaxFrameBytes {
		frameCap = DefaultMaxFrameBytes
	}
	if frameCap > MaxElevatedFrameCap {
		frameCap = MaxElevatedFrameCap
	}
	prev := c.maxFrameBytes.Swap(frameCap)
	defer c.maxFrameBytes.Store(prev)
	return c.call(ctx, sessionID, method, params, out)
}

func (c *Client) call(ctx context.Context, sessionID, method string, params, out any) error {
	if c == nil {
		return Errorf(ErrorCodeInvalidArgument, "cdp client must not be nil")
	}
	if ctx == nil {
		return Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return mapContextErr(err)
	}
	id := c.nextID.Add(1)
	raw, err := json.Marshal(rpcRequest{
		ID:        id,
		SessionID: sessionID,
		Method:    method,
		Params:    params,
	})
	if err != nil {
		return Wrapf(ErrorCodeInvalidArgument, err, "encode cdp request")
	}
	raw = append(raw, 0)

	respCh := make(chan rpcResponse, 1)
	c.mu.Lock()
	select {
	case <-c.closed:
		closedErr := c.closeErr
		c.mu.Unlock()
		if closedErr != nil {
			return closedErr
		}
		return Errorf(ErrorCodeProcessFailed, "cdp pipe closed")
	default:
		c.pending[id] = respCh
		c.mu.Unlock()
	}
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	c.writeMu.Lock()
	_, writeErr := c.writer.Write(raw)
	c.writeMu.Unlock()
	if writeErr != nil {
		c.fail(Wrapf(ErrorCodeProcessFailed, writeErr, "write cdp request"))
		return Wrapf(ErrorCodeProcessFailed, writeErr, "write cdp request")
	}

	select {
	case resp := <-respCh:
		return decodeRPCResponse(resp, out)
	case <-c.closed:
		select {
		case resp := <-respCh:
			return decodeRPCResponse(resp, out)
		default:
		}
		c.mu.Lock()
		closedErr := c.closeErr
		c.mu.Unlock()
		if closedErr != nil {
			return closedErr
		}
		return Errorf(ErrorCodeProcessFailed, "cdp pipe closed")
	case <-ctx.Done():
		return mapContextErr(ctx.Err())
	}
}

func decodeRPCResponse(resp rpcResponse, out any) error {
	if resp.err != nil {
		return resp.err
	}
	if out != nil && len(resp.result) > 0 {
		if err := json.Unmarshal(resp.result, out); err != nil {
			return Wrapf(ErrorCodeProcessFailed, err, "decode cdp response")
		}
	}
	return nil
}

func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.fail(Errorf(ErrorCodeProcessFailed, "cdp client closed"))
	wErr := c.writer.Close()
	rErr := c.reader.Close()
	<-c.readerDone
	return errors.Join(ignoreClosed(wErr), ignoreClosed(rErr))
}

func (c *Client) fail(err error) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closeErr = err
		close(c.closed)
		c.mu.Unlock()
	})
}

func (c *Client) readLoop() {
	defer close(c.readerDone)
	var buf bytes.Buffer
	chunk := make([]byte, readChunkSize)
	for {
		n, err := c.reader.Read(chunk)
		if n > 0 {
			limit := c.maxFrameBytes.Load()
			data := chunk[:n]
			for len(data) > 0 {
				idx := bytes.IndexByte(data, 0)
				if idx < 0 {
					if int64(buf.Len()+len(data)) > limit {
						c.fail(Errorf(ErrorCodeResourceExhausted, "cdp frame exceeds size limit"))
						_ = c.reader.Close()
						return
					}
					_, _ = buf.Write(data)
					break
				}
				if int64(buf.Len()+idx) > limit {
					c.fail(Errorf(ErrorCodeResourceExhausted, "cdp frame exceeds size limit"))
					_ = c.reader.Close()
					return
				}
				_, _ = buf.Write(data[:idx])
				frame := bytes.Clone(buf.Bytes())
				if buf.Cap() > int(DefaultMaxFrameBytes) {
					buf = bytes.Buffer{}
				} else {
					buf.Reset()
				}
				if len(frame) > 0 {
					c.dispatch(frame)
				}
				data = data[idx+1:]
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				c.fail(Errorf(ErrorCodeProcessFailed, "cdp pipe reached EOF"))
				return
			}
			c.fail(Wrapf(ErrorCodeProcessFailed, err, "read cdp pipe"))
			return
		}
	}
}

func (c *Client) dispatch(frame []byte) {
	var msg rpcMessage
	if err := json.Unmarshal(frame, &msg); err != nil {
		c.fail(Wrapf(ErrorCodeProcessFailed, err, "decode cdp frame"))
		_ = c.reader.Close()
		return
	}
	if msg.ID != 0 {
		c.mu.Lock()
		ch, ok := c.pending[msg.ID]
		c.mu.Unlock()
		if !ok {
			return
		}
		var resp rpcResponse
		if msg.Error != nil {
			resp.err = Errorf(ErrorCodeProcessFailed, "cdp rpc error %d: %s", msg.Error.Code, msg.Error.Message)
		} else {
			resp.result = msg.Result
		}
		select {
		case ch <- resp:
		default:
		}
		return
	}
	if msg.Method == "" {
		return
	}
	evt := Event{
		SessionID: msg.SessionID,
		Method:    msg.Method,
		Params:    msg.Params,
	}
	c.mu.Lock()
	for _, sub := range c.subs {
		if sub.method != "" && sub.method != evt.Method {
			continue
		}
		select {
		case sub.ch <- evt:
		default:
			c.droppedEvents.Add(1)
		}
	}
	c.mu.Unlock()
}

func mapContextErr(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return Wrapf(ErrorCodeTimeout, err, "browser operation timed out")
	}
	return Wrapf(ErrorCodeProcessFailed, err, "browser operation cancelled")
}

func ignoreClosed(err error) error {
	if err == nil || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, os.ErrClosed) || errors.Is(err, fs.ErrClosed) {
		return nil
	}
	return err
}
