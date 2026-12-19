package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	HeaderIdempotencyKey = "Idempotency-Key"
	maxStdioLineBytes    = 1 << 20
	maxProxyRespBytes    = 2 << 20
	defaultProxyTimeout  = 30 * time.Second
)

func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	if s == nil {
		return errInvalidArgument("mcp server must not be nil")
	}
	if in == nil || out == nil {
		return errInvalidArgument("stdio reader and writer must not be nil")
	}
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), maxStdioLineBytes)
	enc := json.NewEncoder(out)
	callCtx := &CallContext{
		Caller: operation.Caller{
			Surface:     operation.SurfaceCLI,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
		},
		EnforceScopes:  false,
		StdioTransport: true,
	}
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := strings.TrimSpace(strings.TrimSuffix(scanner.Text(), "\r"))
		if line == "" {
			continue
		}
		var req RPCRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			resp := rpcErrorResponse(nil, rpcErrParseError, "parse error", "parse_error")
			if werr := enc.Encode(resp); werr != nil {
				return fmt.Errorf("write stdio response: %w", werr)
			}
			continue
		}
		resp, shouldReply := s.HandleRPC(ctx, &req, callCtx)
		if !shouldReply || resp == nil {
			continue
		}
		if err := enc.Encode(resp); err != nil {
			return fmt.Errorf("write stdio response: %w", err)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read stdio input: %w", err)
	}
	return nil
}

type HTTPDaemonProxy struct {
	URL         string
	BearerToken string
	Client      *http.Client
}

func (p *HTTPDaemonProxy) CallTool(ctx context.Context, opID string, arguments json.RawMessage, idempotencyKey string) (json.RawMessage, error) {
	if p == nil || strings.TrimSpace(p.URL) == "" {
		return nil, fault.New(ErrorCodeDaemonUnavailable, "daemon url is not configured")
	}
	parsed, err := parseLoopbackEndpoint(p.URL)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeDaemonUnavailable, "daemon url must be loopback", err)
	}
	params := toolCallParams{
		Name:      opID,
		Arguments: arguments,
	}
	if idempotencyKey != "" {
		params.Meta = &toolCallMeta{IdempotencyKey: idempotencyKey}
	}
	rawParams, err := json.Marshal(params)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeInternal, "marshal proxy params", err)
	}
	body, err := json.Marshal(RPCRequest{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`1`),
		Method:  "tools/call",
		Params:  rawParams,
	})
	if err != nil {
		return nil, fault.Wrap(ErrorCodeInternal, "marshal proxy request", err)
	}
	reqCtx, cancel := context.WithTimeout(ctx, defaultProxyTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "http://127.0.0.1/v1/mcp", bytes.NewReader(body))
	if err != nil {
		return nil, fault.Wrap(ErrorCodeDaemonUnavailable, "build daemon proxy request", err)
	}
	req.URL = parsed
	req.Host = parsed.Host
	req.Header.Set("Content-Type", "application/json")
	if p.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+p.BearerToken)
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	rt := http.DefaultTransport
	if p.Client != nil && p.Client.Transport != nil {
		rt = p.Client.Transport
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeDaemonUnavailable, "aura server daemon is unavailable", err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxProxyRespBytes+1))
	if err != nil {
		return nil, fault.Wrap(ErrorCodeDaemonUnavailable, "read daemon proxy response", err)
	}
	if len(respBytes) > maxProxyRespBytes {
		return nil, fault.New(ErrorCodeDaemonUnavailable, "daemon proxy response exceeded limit")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fault.New(ErrorCodeDaemonUnavailable, fmt.Sprintf("daemon proxy returned status %d", resp.StatusCode))
	}
	var rpcResp struct {
		Result struct {
			StructuredContent json.RawMessage `json:"structuredContent"`
		} `json:"result"`
		Error *RPCError `json:"error"`
	}
	if err := json.Unmarshal(respBytes, &rpcResp); err != nil {
		return nil, fault.Wrap(ErrorCodeDaemonUnavailable, "decode daemon proxy response", err)
	}
	if rpcResp.Error != nil {
		return nil, fault.New(ErrorCodeDaemonUnavailable, rpcResp.Error.Message)
	}
	if len(rpcResp.Result.StructuredContent) == 0 {
		return json.RawMessage(`{}`), nil
	}
	return rpcResp.Result.StructuredContent, nil
}

func parseLoopbackEndpoint(raw string) (*url.URL, error) {
	if err := validateLoopbackHTTPURL(raw); err != nil {
		return nil, err
	}
	return url.Parse(raw)
}
