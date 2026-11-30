package googleapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
)

func TestDoJSON(t *testing.T) {
	t.Run("success sets headers and decodes body", func(t *testing.T) {
		var captured *wire.Request
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			captured = req
			return &wire.Response{
				Status: http.StatusOK,
				Body:   []byte(`{"id":"evt-1"}`),
			}, nil
		}
		var out struct {
			ID string `json:"id"`
		}
		_, err := DoJSON(t.Context(), do, &JSONRequest{
			Call:    &wire.Call{IdempotencyKey: "key-123"},
			Method:  http.MethodPost,
			URL:     "https://www.googleapis.com/calendar/v3/calendars/primary/events",
			Body:    map[string]string{"summary": "Standup"},
			Headers: map[string]string{"If-Match": `"etag-1"`},
		}, &out)
		if err != nil {
			t.Fatalf("DoJSON: %v", err)
		}
		if out.ID != "evt-1" {
			t.Fatalf("out = %+v", out)
		}
		if captured.Headers["Accept"] != "application/json" ||
			captured.Headers["Content-Type"] != "application/json" ||
			captured.Headers["X-Request-Id"] != "key-123" ||
			captured.Headers["If-Match"] != `"etag-1"` {
			t.Fatalf("headers = %+v", captured.Headers)
		}
	})

	t.Run("status and failure mapping never leaks upstream body", func(t *testing.T) {
		const secretBody = "PLANTED_SECRET_UPSTREAM_BODY"
		cases := []struct {
			name    string
			resp    *wire.Response
			doErr   error
			wantErr string
		}{
			{"transport error", nil, errors.New(secretBody), CodeRequestFailed},
			{"egress denied", &wire.Response{Failure: "egress_denied"}, nil, CodeEgressDenied},
			{"response too large", &wire.Response{Failure: "response_too_large"}, nil, CodeResponseTooLarge},
			{"other failure", &wire.Response{Failure: "request_failed"}, nil, CodeRequestFailed},
			{"400", &wire.Response{Status: 400, Body: []byte(secretBody)}, nil, CodeInvalidArguments},
			{"401", &wire.Response{Status: 401, Body: []byte(secretBody)}, nil, CodeUnauthorized},
			{"403", &wire.Response{Status: 403, Body: []byte(secretBody)}, nil, CodeForbidden},
			{"404", &wire.Response{Status: 404, Body: []byte(secretBody)}, nil, CodeNotFound},
			{"409", &wire.Response{Status: 409, Body: []byte(secretBody)}, nil, CodeConflict},
			{"412", &wire.Response{Status: 412, Body: []byte(secretBody)}, nil, CodeETagMismatch},
			{"413", &wire.Response{Status: 413, Body: []byte(secretBody)}, nil, CodePayloadTooLarge},
			{"415", &wire.Response{Status: 415, Body: []byte(secretBody)}, nil, CodeUnsupportedMediaType},
			{"422", &wire.Response{Status: 422, Body: []byte(secretBody)}, nil, CodeInvalidArguments},
			{"429", &wire.Response{Status: 429, Body: []byte(secretBody)}, nil, CodeRateLimited},
			{"500", &wire.Response{Status: 500, Body: []byte(secretBody)}, nil, CodeUpstreamError},
			{"invalid json", &wire.Response{Status: 200, Body: []byte(`{bad`)}, nil, CodeInvalidUpstreamResponse},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				do := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
					return tc.resp, tc.doErr
				}
				var out map[string]any
				_, err := DoJSON(t.Context(), do, &JSONRequest{
					Method: http.MethodGet,
					URL:    "https://www.googleapis.com/test",
				}, &out)
				assertCode(t, err, tc.wantErr)
				if strings.Contains(err.Error(), secretBody) {
					t.Fatalf("error leaked upstream body: %v", err)
				}
			})
		}
	})
}

func TestDoRaw(t *testing.T) {
	do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
		if req.Headers["X-Request-Id"] != "req-1" {
			t.Errorf("X-Request-Id = %q", req.Headers["X-Request-Id"])
		}
		return &wire.Response{Status: http.StatusOK, Body: []byte("plain")}, nil
	}
	resp, err := DoRaw(t.Context(), do, &RawRequest{
		Call:   &wire.Call{IdempotencyKey: "req-1"},
		Method: http.MethodGet,
		URL:    "https://www.googleapis.com/raw",
	})
	if err != nil || string(resp.Body) != "plain" {
		t.Fatalf("DoRaw = %+v, %v", resp, err)
	}
}
