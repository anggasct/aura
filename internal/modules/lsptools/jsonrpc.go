package lsptools

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	maxHeaderLines       = 16
	maxHeaderBytes       = 4096
	maxTrackedDiagURIs   = 64
	maxDiagnosticsPerURI = 1024
	gracefulShutdownCap  = 1 * time.Second
)

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcCallResult struct {
	result json.RawMessage
	err    error
}

type asyncWriteItem struct {
	msg  any
	done chan struct{}
}

type jsonRPCClient struct {
	transport   StdioTransport
	maxBytes    int
	secretCheck func(string) bool
	writeMu     sync.Mutex
	mu          sync.Mutex
	nextID      atomic.Int64
	pending     map[int64]chan rpcCallResult
	diagsByURI  map[string][]lspDiagnostic
	diagOrder   []string
	diagWait    map[string][]chan struct{}
	closed      bool
	timedOut    bool
	fatalErr    error
	done        chan struct{}
	asyncCh     chan asyncWriteItem
	asyncDone   chan struct{}
}

func newJSONRPCClient(transport StdioTransport, maxBytes int, secretCheck func(string) bool) *jsonRPCClient {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxMessageBytes
	}
	c := &jsonRPCClient{
		transport:   transport,
		maxBytes:    maxBytes,
		secretCheck: secretCheck,
		pending:     make(map[int64]chan rpcCallResult),
		diagsByURI:  make(map[string][]lspDiagnostic),
		diagWait:    make(map[string][]chan struct{}),
		done:        make(chan struct{}),
		asyncCh:     make(chan asyncWriteItem, 16),
		asyncDone:   make(chan struct{}),
	}
	go c.asyncWriteLoop()
	go c.readLoop()
	return c
}

func (c *jsonRPCClient) asyncWriteLoop() {
	defer close(c.asyncDone)
	for {
		select {
		case <-c.done:
			return
		case item := <-c.asyncCh:
			_ = c.writeMessage(item.msg)
			if item.done != nil {
				close(item.done)
			}
		}
	}
}

func (c *jsonRPCClient) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan rpcCallResult, 1)

	c.mu.Lock()
	if c.closed {
		err := c.fatalErr
		c.mu.Unlock()
		if err == nil {
			err = errLSP(ErrorCodeServerUnavailable, "LSP server is closed")
		}
		return nil, err
	}
	c.pending[id] = ch
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		req["params"] = params
	}
	if err := c.writeMessage(req); err != nil {
		c.failAll(err)
		return nil, err
	}

	select {
	case <-ctx.Done():
		c.mu.Lock()
		c.timedOut = true
		c.mu.Unlock()
		cancelDone := make(chan struct{})
		select {
		case c.asyncCh <- asyncWriteItem{
			msg: map[string]any{
				"jsonrpc": "2.0",
				"method":  "$/cancelRequest",
				"params":  map[string]any{"id": id},
			},
			done: cancelDone,
		}:
			wait := time.NewTimer(25 * time.Millisecond)
			select {
			case <-cancelDone:
			case <-wait.C:
			case <-c.done:
			}
			wait.Stop()
		default:
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, wrapLSP(ErrorCodeRequestTimeout, "LSP request timed out", ctx.Err())
		}
		return nil, wrapLSP(ErrorCodeRequestTimeout, "LSP request cancelled", ctx.Err())
	case res := <-ch:
		return res.result, res.err
	}
}

func (c *jsonRPCClient) Notify(method string, params any) error {
	c.mu.Lock()
	closed := c.closed
	fatal := c.fatalErr
	c.mu.Unlock()
	if closed {
		if fatal != nil {
			return fatal
		}
		return errLSP(ErrorCodeServerUnavailable, "LSP server is closed")
	}
	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	if err := c.writeMessage(msg); err != nil {
		c.failAll(err)
		return err
	}
	return nil
}

func (c *jsonRPCClient) WaitDiagnostics(ctx context.Context, uri string, waitCap time.Duration) ([]lspDiagnostic, error) {
	c.mu.Lock()
	if diags, ok := c.diagsByURI[uri]; ok {
		out := append([]lspDiagnostic(nil), diags...)
		c.mu.Unlock()
		return out, nil
	}
	if c.closed {
		err := c.fatalErr
		c.mu.Unlock()
		if err == nil {
			err = errLSP(ErrorCodeServerUnavailable, "LSP server closed before diagnostics arrived")
		}
		return nil, err
	}
	ch := make(chan struct{}, 1)
	c.diagWait[uri] = append(c.diagWait[uri], ch)
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		waiters := c.diagWait[uri]
		if idx := slices.Index(waiters, ch); idx >= 0 {
			waiters = slices.Delete(waiters, idx, idx+1)
			if len(waiters) == 0 {
				delete(c.diagWait, uri)
			} else {
				c.diagWait[uri] = waiters
			}
		}
		c.mu.Unlock()
	}()

	timer := time.NewTimer(waitCap)
	defer timer.Stop()

	select {
	case <-ch:
		c.mu.Lock()
		diags := append([]lspDiagnostic(nil), c.diagsByURI[uri]...)
		fatal := c.fatalErr
		closed := c.closed
		c.mu.Unlock()
		if closed && fatal != nil && len(diags) == 0 {
			return nil, fatal
		}
		return diags, nil
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, wrapLSP(ErrorCodeRequestTimeout, "LSP diagnostics request timed out", ctx.Err())
		}
		return nil, wrapLSP(ErrorCodeRequestTimeout, "LSP diagnostics request cancelled", ctx.Err())
	case <-timer.C:
		c.mu.Lock()
		diags, ok := c.diagsByURI[uri]
		c.mu.Unlock()
		if ok {
			return append([]lspDiagnostic(nil), diags...), nil
		}
		return nil, nil
	}
}

func (c *jsonRPCClient) ClearDiagnostics(uri string) {
	c.mu.Lock()
	delete(c.diagsByURI, uri)
	if idx := slices.Index(c.diagOrder, uri); idx >= 0 {
		c.diagOrder = slices.Delete(c.diagOrder, idx, idx+1)
	}
	c.mu.Unlock()
}

func (c *jsonRPCClient) Alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed
}

func (c *jsonRPCClient) Close(ctx context.Context) error {
	c.mu.Lock()
	graceful := !c.closed && !c.timedOut
	c.mu.Unlock()
	if graceful {
		shutdownCtx, cancel := context.WithTimeout(ctx, gracefulShutdownCap)
		_, _ = c.Call(shutdownCtx, "shutdown", nil)
		cancel()
		_ = c.Notify("exit", nil)
	}
	c.failAll(errLSP(ErrorCodeServerUnavailable, "LSP client closed"))
	err := c.transport.Close(ctx)
	<-c.done
	<-c.asyncDone
	return err
}

func (c *jsonRPCClient) writeMessage(msg any) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return wrapLSP(ErrorCodeProtocolInvalid, "marshal JSON-RPC message", err)
	}
	if len(body) > c.maxBytes {
		return errLSP(ErrorCodeProtocolInvalid, "outgoing JSON-RPC message exceeds max_message_bytes")
	}
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body))
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := io.WriteString(c.transport.Stdin(), header); err != nil {
		return wrapLSP(ErrorCodeServerUnavailable, "write JSON-RPC header", err)
	}
	if _, err := c.transport.Stdin().Write(body); err != nil {
		return wrapLSP(ErrorCodeServerUnavailable, "write JSON-RPC body", err)
	}
	return nil
}

func (c *jsonRPCClient) readLoop() {
	defer close(c.done)
	reader := bufio.NewReaderSize(c.transport.Stdout(), 32*1024)
	for {
		payload, err := readJSONRPCFrame(reader, c.maxBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				c.failAll(errLSP(ErrorCodeServerUnavailable, "LSP server terminated unexpectedly"))
			} else {
				c.failAll(err)
			}
			return
		}
		var env rpcEnvelope
		if err := json.Unmarshal(payload, &env); err != nil {
			c.failAll(wrapLSP(ErrorCodeProtocolInvalid, "malformed JSON-RPC payload", err))
			return
		}
		if env.JSONRPC != "2.0" {
			c.failAll(errLSP(ErrorCodeProtocolInvalid, "unexpected JSON-RPC version"))
			return
		}
		hasID := len(env.ID) > 0 && string(env.ID) != "null"
		switch {
		case env.Method != "" && !hasID:
			c.handleNotification(env.Method, env.Params)
		case env.Method != "" && hasID:
			select {
			case c.asyncCh <- asyncWriteItem{
				msg: map[string]any{
					"jsonrpc": "2.0",
					"id":      slices.Clone(env.ID),
					"error": map[string]any{
						"code":    -32601,
						"message": "method not supported",
					},
				},
			}:
			default:
				c.failAll(errLSP(ErrorCodeProtocolInvalid, "LSP server flooded unsupported client requests"))
				return
			}
		case hasID && env.Method == "":
			var id int64
			if err := json.Unmarshal(env.ID, &id); err != nil {
				c.failAll(errLSP(ErrorCodeProtocolInvalid, "invalid JSON-RPC response id"))
				return
			}
			c.mu.Lock()
			ch, ok := c.pending[id]
			if ok {
				delete(c.pending, id)
			}
			c.mu.Unlock()
			if ok {
				if env.Error != nil {
					if c.secretCheck != nil && c.secretCheck(env.Error.Message) {
						ch <- rpcCallResult{err: errLSP(ErrorCodeResultInvalid, "LSP server error contained sensitive data")}
					} else {
						ch <- rpcCallResult{err: errLSP(ErrorCodeServerUnavailable, fmt.Sprintf("LSP server returned error code %d", env.Error.Code))}
					}
				} else {
					ch <- rpcCallResult{result: env.Result}
				}
			}
		default:
			c.failAll(errLSP(ErrorCodeProtocolInvalid, "invalid JSON-RPC envelope"))
			return
		}
	}
}

func (c *jsonRPCClient) handleNotification(method string, params json.RawMessage) {
	if method != "textDocument/publishDiagnostics" {
		return
	}
	var pub struct {
		URI         string          `json:"uri"`
		Diagnostics []lspDiagnostic `json:"diagnostics"`
	}
	if err := json.Unmarshal(params, &pub); err != nil || pub.URI == "" {
		return
	}
	diags := pub.Diagnostics
	if len(diags) > maxDiagnosticsPerURI {
		diags = diags[:maxDiagnosticsPerURI]
	}
	c.mu.Lock()
	if _, exists := c.diagsByURI[pub.URI]; !exists {
		for len(c.diagOrder) >= maxTrackedDiagURIs {
			oldest := c.diagOrder[0]
			c.diagOrder = c.diagOrder[1:]
			delete(c.diagsByURI, oldest)
		}
		c.diagOrder = append(c.diagOrder, pub.URI)
	}
	c.diagsByURI[pub.URI] = diags
	waiters := c.diagWait[pub.URI]
	delete(c.diagWait, pub.URI)
	c.mu.Unlock()
	for _, ch := range waiters {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (c *jsonRPCClient) failAll(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.fatalErr = err
	pending := c.pending
	c.pending = make(map[int64]chan rpcCallResult)
	waiters := c.diagWait
	c.diagWait = make(map[string][]chan struct{})
	c.mu.Unlock()
	for _, ch := range pending {
		select {
		case ch <- rpcCallResult{err: err}:
		default:
		}
	}
	for _, list := range waiters {
		for _, ch := range list {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
}

func readJSONRPCFrame(r *bufio.Reader, maxBytes int) ([]byte, error) {
	contentLength := -1
	hasContentLength := false
	headerBytes := 0
	for lines := range maxHeaderLines + 1 {
		line, err := readBoundedLine(r, maxHeaderBytes-headerBytes)
		if err != nil {
			if errors.Is(err, io.EOF) && lines == 0 {
				return nil, io.EOF
			}
			if errors.Is(err, errHeaderTooLong) {
				return nil, errLSP(ErrorCodeProtocolInvalid, "JSON-RPC header exceeds size bound")
			}
			return nil, wrapLSP(ErrorCodeProtocolInvalid, "read JSON-RPC header", err)
		}
		headerBytes += len(line)
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			break
		}
		if lines == maxHeaderLines {
			return nil, errLSP(ErrorCodeProtocolInvalid, "JSON-RPC header count exceeds bound")
		}
		key, val, ok := strings.Cut(trimmed, ":")
		if !ok {
			return nil, errLSP(ErrorCodeProtocolInvalid, "malformed JSON-RPC header line")
		}
		if strings.EqualFold(strings.TrimSpace(key), "Content-Length") {
			if hasContentLength {
				return nil, errLSP(ErrorCodeProtocolInvalid, "duplicate JSON-RPC Content-Length header")
			}
			rawLen := strings.TrimSpace(val)
			if !isASCIIUnsignedDigits(rawLen) {
				return nil, errLSP(ErrorCodeProtocolInvalid, "invalid JSON-RPC Content-Length")
			}
			n, parseErr := strconv.Atoi(rawLen)
			if parseErr != nil || n <= 0 {
				return nil, errLSP(ErrorCodeProtocolInvalid, "invalid JSON-RPC Content-Length")
			}
			contentLength = n
			hasContentLength = true
		}
	}
	if !hasContentLength || contentLength <= 0 {
		return nil, errLSP(ErrorCodeProtocolInvalid, "missing JSON-RPC Content-Length header")
	}
	if contentLength > maxBytes {
		return nil, errLSP(ErrorCodeProtocolInvalid, fmt.Sprintf("JSON-RPC frame (%d bytes) exceeds max_message_bytes (%d)", contentLength, maxBytes))
	}
	payload := make([]byte, contentLength)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, wrapLSP(ErrorCodeProtocolInvalid, "truncated JSON-RPC frame body", err)
	}
	if !utf8.Valid(payload) {
		return nil, errLSP(ErrorCodeProtocolInvalid, "JSON-RPC payload is not valid UTF-8")
	}
	return payload, nil
}

func isASCIIUnsignedDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

var errHeaderTooLong = errors.New("header line too long")

func readBoundedLine(r *bufio.Reader, limit int) (string, error) {
	if limit <= 0 {
		return "", errHeaderTooLong
	}
	var buf strings.Builder
	for {
		b, err := r.ReadByte()
		if err != nil {
			if buf.Len() > 0 && errors.Is(err, io.EOF) {
				return buf.String(), nil
			}
			return "", err
		}
		buf.WriteByte(b)
		if b == '\n' {
			return buf.String(), nil
		}
		if buf.Len() >= limit {
			return "", errHeaderTooLong
		}
	}
}
