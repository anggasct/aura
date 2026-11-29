package connector

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
)

type fakeAPI struct {
	mu       sync.Mutex
	requests []wire.Request
	handler  func(req *wire.Request) (*wire.Response, error)
}

func (f *fakeAPI) do(_ context.Context, req *wire.Request) (*wire.Response, error) {
	f.mu.Lock()
	f.requests = append(f.requests, *req)
	handler := f.handler
	f.mu.Unlock()
	if handler == nil {
		return &wire.Response{Status: 500}, nil
	}
	return handler(req)
}

func (f *fakeAPI) seen() []wire.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]wire.Request(nil), f.requests...)
}

func newAPI(handler func(req *wire.Request) (*wire.Response, error)) *fakeAPI {
	return &fakeAPI{handler: handler}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}

func jsonResponse(t *testing.T, status int, body any) *wire.Response {
	t.Helper()
	return &wire.Response{Status: status, Body: mustJSON(t, body)}
}

func statusOnly(status int) *wire.Response {
	return &wire.Response{Status: status, Body: []byte(`{"message":"PLANTED upstream secret text"}`)}
}

type callSpec struct {
	tool string
	args any
	key  string
}

func invokeCall(t *testing.T, api *fakeAPI, spec *callSpec) (json.RawMessage, error) {
	t.Helper()
	raw, ok := spec.args.(json.RawMessage)
	if !ok {
		raw = mustJSON(t, spec.args)
	}
	key := spec.key
	if key == "" {
		key = "key-1"
	}
	return New().Invoke(t.Context(), &wire.Call{
		Tool:           spec.tool,
		Arguments:      raw,
		IdempotencyKey: key,
	}, api.do)
}

func mustCode(t *testing.T, err error, want Code) {
	t.Helper()
	code, ok := codeOf(err)
	if !ok || code != want {
		t.Fatalf("error = %v, want code %s", err, want)
	}
	if strings.Contains(err.Error(), "PLANTED") {
		t.Fatalf("error leaked upstream text: %v", err)
	}
}

func queryOf(t *testing.T, rawURL string) url.Values {
	t.Helper()
	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse %q: %v", rawURL, err)
	}
	return parsed.Query()
}
