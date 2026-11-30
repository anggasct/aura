package googleapi

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
)

const maxRequestIDBytes = 128

type JSONRequest struct {
	Call    *wire.Call
	Method  string
	URL     string
	Body    any
	Headers map[string]string
}

type RawRequest struct {
	Call    *wire.Call
	Method  string
	URL     string
	Headers map[string]string
}

func DoJSON(ctx context.Context, do wire.Do, req *JSONRequest, out any) (*wire.Response, error) {
	if do == nil || req == nil {
		return nil, Fail(CodeRequestFailed)
	}
	var payload []byte
	if req.Body != nil {
		encoded, err := json.Marshal(req.Body)
		if err != nil {
			return nil, Fail(CodeInvalidArguments)
		}
		payload = encoded
	}
	headers := make(map[string]string, len(req.Headers)+3)
	headers["Accept"] = "application/json"
	if payload != nil {
		headers["Content-Type"] = "application/json"
	}
	attachRequestID(headers, req.Call)
	maps.Copy(headers, req.Headers)

	resp, err := do(ctx, &wire.Request{
		Method:  req.Method,
		URL:     req.URL,
		Headers: headers,
		Body:    payload,
	})
	if err != nil {
		return nil, Fail(CodeRequestFailed)
	}
	if err := checkResponse(resp); err != nil {
		return resp, err
	}
	if out != nil && len(bytes.TrimSpace(resp.Body)) > 0 {
		if err := json.Unmarshal(resp.Body, out); err != nil {
			return resp, Fail(CodeInvalidUpstreamResponse)
		}
	}
	return resp, nil
}

func DoRaw(ctx context.Context, do wire.Do, req *RawRequest) (*wire.Response, error) {
	if do == nil || req == nil {
		return nil, Fail(CodeRequestFailed)
	}
	headers := make(map[string]string, len(req.Headers)+1)
	attachRequestID(headers, req.Call)
	maps.Copy(headers, req.Headers)

	resp, err := do(ctx, &wire.Request{
		Method:  req.Method,
		URL:     req.URL,
		Headers: headers,
	})
	if err != nil {
		return nil, Fail(CodeRequestFailed)
	}
	if err := checkResponse(resp); err != nil {
		return resp, err
	}
	return resp, nil
}

func attachRequestID(headers map[string]string, call *wire.Call) {
	if call == nil || call.IdempotencyKey == "" {
		return
	}
	if isPrintableASCII(call.IdempotencyKey, maxRequestIDBytes) {
		headers["X-Request-Id"] = call.IdempotencyKey
	}
}

func checkResponse(resp *wire.Response) error {
	if resp == nil {
		return Fail(CodeRequestFailed)
	}
	if resp.Failure != "" {
		switch resp.Failure {
		case "egress_denied":
			return Fail(CodeEgressDenied)
		case "response_too_large":
			return Fail(CodeResponseTooLarge)
		default:
			return Fail(CodeRequestFailed)
		}
	}
	if resp.Status >= http.StatusOK && resp.Status < http.StatusMultipleChoices {
		return nil
	}
	return Fail(MapStatus(resp.Status))
}

func MapStatus(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return CodeInvalidArguments
	case http.StatusUnauthorized:
		return CodeUnauthorized
	case http.StatusForbidden:
		return CodeForbidden
	case http.StatusNotFound:
		return CodeNotFound
	case http.StatusConflict:
		return CodeConflict
	case http.StatusPreconditionFailed:
		return CodeETagMismatch
	case http.StatusRequestEntityTooLarge:
		return CodePayloadTooLarge
	case http.StatusUnsupportedMediaType:
		return CodeUnsupportedMediaType
	case http.StatusTooManyRequests:
		return CodeRateLimited
	default:
		return CodeUpstreamError
	}
}
