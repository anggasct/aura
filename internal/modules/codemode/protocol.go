package codemode

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      int64     `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type rpcError struct {
	Code    int           `json:"code"`
	Message string        `json:"message"`
	Data    *rpcErrorData `json:"data,omitempty"`
}

type rpcErrorData struct {
	Code ErrorCode `json:"code"`
	Tool string    `json:"tool,omitempty"`
}

type toolCallParams struct {
	Tool           string          `json:"tool"`
	Arguments      json.RawMessage `json:"arguments"`
	TimeoutSeconds *float64        `json:"timeout_seconds,omitempty"`
}

type toolBatchParams struct {
	Calls []toolCallParams `json:"calls"`
}

type toolSearchParams struct {
	Query     string `json:"query"`
	Namespace string `json:"namespace,omitempty"`
	Limit     *int   `json:"limit,omitempty"`
}

type budgetResult struct {
	CallsMade      int   `json:"calls_made"`
	MaxCalls       int   `json:"max_calls"`
	CallsRemaining int   `json:"calls_remaining"`
	RemainingMS    int64 `json:"remaining_ms"`
}

type runFinishParams struct {
	Result        any    `json:"result"`
	Logs          string `json:"logs"`
	LogsTruncated bool   `json:"logs_truncated"`
	Error         string `json:"error"`
}

type innerCallOutcome struct {
	Tool      string    `json:"tool,omitempty"`
	OK        bool      `json:"ok"`
	Output    any       `json:"output,omitempty"`
	Truncated bool      `json:"truncated,omitempty"`
	ErrorCode ErrorCode `json:"error_code,omitempty"`
	Error     string    `json:"error,omitempty"`
}

type toolSummary struct {
	Name        string          `json:"name"`
	Namespace   string          `json:"namespace,omitempty"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema,omitempty"`
}

func readBoundedLine(r *bufio.Reader, maxBytes int64) ([]byte, error) {
	var buf bytes.Buffer
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			if err == io.EOF && buf.Len() == 0 {
				return nil, io.EOF
			}
			if err == io.EOF {
				break
			}
			return nil, err
		}
		if int64(buf.Len()+len(chunk)) > maxBytes {
			return nil, Errorf(ErrorCodeProtocolError, "rpc frame exceeds maximum request size")
		}
		buf.Write(chunk)
		if !isPrefix {
			break
		}
	}
	line := buf.Bytes()
	if !utf8.Valid(line) {
		return nil, Errorf(ErrorCodeProtocolError, "rpc frame is not valid UTF-8")
	}
	return line, nil
}

func decodeRPCRequest(line []byte) (rpcRequest, error) {
	var req rpcRequest
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return rpcRequest{}, Wrap(ErrorCodeProtocolError, "invalid rpc request json", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return rpcRequest{}, Errorf(ErrorCodeProtocolError, "rpc request contains trailing tokens")
	}
	if req.JSONRPC != "2.0" || req.ID == nil || req.Method == "" {
		return rpcRequest{}, Errorf(ErrorCodeProtocolError, "rpc request missing required fields")
	}
	return req, nil
}

func writeRPCResponse(w io.Writer, resp *rpcResponse) error {
	raw, err := json.Marshal(resp)
	if err != nil {
		return Wrap(ErrorCodeProtocolError, "encode rpc response", err)
	}
	raw = append(raw, '\n')
	_, err = w.Write(raw)
	return err
}

func decodeStrictJSON(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return Errorf(ErrorCodeProtocolError, "missing rpc params")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return Wrap(ErrorCodeProtocolError, "invalid rpc params", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return Errorf(ErrorCodeProtocolError, "rpc params contain trailing tokens")
	}
	return nil
}
