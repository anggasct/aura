package davapi

import (
	"bytes"
	"context"
	"encoding/xml"
	"maps"
	"net/http"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	MethodPropfind = "PROPFIND"
	MethodReport   = "REPORT"
)

func EscapeXML(raw string) (string, error) {
	if googleapi.HasControlChars(raw, false) {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	var buf bytes.Buffer
	if err := xml.EscapeText(&buf, []byte(raw)); err != nil {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return buf.String(), nil
}

func DoXML(ctx context.Context, do wire.Do, call *wire.Call, method, targetURL, depth string, body []byte) (*wire.Response, error) {
	if do == nil || (method != MethodPropfind && method != MethodReport) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if depth != "0" && depth != "1" {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	headers := map[string]string{
		"Depth":        depth,
		"Content-Type": "application/xml; charset=utf-8",
		"Accept":       "application/xml, text/xml",
	}
	return DoRaw(ctx, do, call, method, targetURL, headers, body)
}

func DoRaw(ctx context.Context, do wire.Do, call *wire.Call, method, targetURL string, extraHeaders map[string]string, body []byte) (*wire.Response, error) {
	if do == nil {
		return nil, googleapi.Fail(googleapi.CodeRequestFailed)
	}
	headers := make(map[string]string, len(extraHeaders)+1)
	if call != nil && call.IdempotencyKey != "" && len(call.IdempotencyKey) <= 128 && !googleapi.HasControlChars(call.IdempotencyKey, false) {
		headers["X-Request-Id"] = call.IdempotencyKey
	}
	maps.Copy(headers, extraHeaders)

	resp, err := do(ctx, &wire.Request{
		Method:  method,
		URL:     targetURL,
		Headers: headers,
		Body:    body,
	})
	if err != nil {
		return nil, googleapi.Fail(googleapi.CodeRequestFailed)
	}
	if resp == nil {
		return nil, googleapi.Fail(googleapi.CodeRequestFailed)
	}
	if resp.Failure != "" {
		switch resp.Failure {
		case "egress_denied":
			return resp, googleapi.Fail(googleapi.CodeEgressDenied)
		case "response_too_large":
			return resp, googleapi.Fail(googleapi.CodeResponseTooLarge)
		default:
			return resp, googleapi.Fail(googleapi.CodeRequestFailed)
		}
	}
	if resp.Status >= http.StatusOK && resp.Status < http.StatusMultipleChoices {
		return resp, nil
	}
	return resp, googleapi.Fail(googleapi.MapStatus(resp.Status))
}
