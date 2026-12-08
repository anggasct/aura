package connector

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/plugin/auth"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type noopAuth struct{}

func (noopAuth) Ready(context.Context) error                    { return nil }
func (noopAuth) Authorize(context.Context, *http.Request) error { return nil }

func newDAVTestHost(t *testing.T, rt http.RoundTripper, starter Starter, toolsList []Tool) *host {
	t.Helper()
	cfg := Config{
		ID:              "caldav",
		Kind:            BackendKindConnector,
		Executable:      "caldav-bin",
		WorkingDir:      t.TempDir(),
		StartupTimeout:  time.Second,
		RequestTimeout:  5 * time.Second,
		MaxMessageBytes: 64 << 10,
		Egress:          []string{"dav.example.com"},
		AuthHosts:       []string{"dav.example.com"},
		Tools:           toolsList,
		Auth:            noopAuth{},
	}
	client := &http.Client{Transport: rt}
	return newHostWithOptions(&cfg, starter, client, nil, slog.New(slog.DiscardHandler), nil, nil, nil)
}

func TestConnectorWebDAVSafeMethodsDepthGuardAnd412Refusal(t *testing.T) {
	t.Parallel()

	t.Run("PROPFIND and REPORT allowed on read tools with XML body and Depth 0 or 1", func(t *testing.T) {
		t.Parallel()
		var gotMethods []string
		var gotDepths []string
		var gotBodies []string
		rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(req.Body)
			gotMethods = append(gotMethods, req.Method)
			gotDepths = append(gotDepths, req.Header.Get("Depth"))
			gotBodies = append(gotBodies, string(b))
			return &http.Response{
				StatusCode: http.StatusMultiStatus,
				Header:     http.Header{"Content-Type": []string{"application/xml"}, "ETag": []string{`"etag-1"`}},
				Body:       io.NopCloser(strings.NewReader(`<multistatus/>`)),
			}, nil
		})
		step := 0
		var callID string
		starter := &browserScriptedStarter{handler: func(req []byte) ([]byte, error) {
			step++
			switch step {
			case 1:
				return []byte(`{"v":"aura.connector/v1","type":"tools","tools":[{"name":"list_events","description":"list","input_schema":{"type":"object","additionalProperties":false}}]}`), nil
			case 2:
				var inv invokeMessage
				_ = json.Unmarshal(req, &inv)
				callID = inv.Call
				body := base64.StdEncoding.EncodeToString([]byte(`<propfind/>`))
				return []byte(`{"v":"aura.connector/v1","type":"http","call":"` + callID + `","method":"PROPFIND","url":"https://dav.example.com/cal/","headers":{"Depth":"1","Content-Type":"application/xml"},"body_b64":"` + body + `"}`), nil
			case 3:
				body := base64.StdEncoding.EncodeToString([]byte(`<calendar-query/>`))
				return []byte(`{"v":"aura.connector/v1","type":"http","call":"` + callID + `","method":"REPORT","url":"https://dav.example.com/cal/","headers":{"Depth":"1","Content-Type":"application/xml"},"body_b64":"` + body + `"}`), nil
			default:
				return []byte(`{"v":"aura.connector/v1","type":"result","call":"` + callID + `","output":{"ok":true}}`), nil
			}
		}}
		h := newDAVTestHost(t, rt, starter, []Tool{{Name: "list_events"}})
		if _, fail := h.describe(t.Context()); fail != nil {
			t.Fatalf("describe: %+v", fail)
		}
		if _, fail := h.invoke(t.Context(), &call{tool: &Tool{Name: "list_events"}}); fail != nil {
			t.Fatalf("invoke: %+v", fail)
		}
		if len(gotMethods) != 2 || gotMethods[0] != "PROPFIND" || gotMethods[1] != "REPORT" || gotDepths[0] != "1" || gotBodies[0] != "<propfind/>" || gotBodies[1] != "<calendar-query/>" {
			t.Fatalf("got methods=%v depths=%v bodies=%v", gotMethods, gotDepths, gotBodies)
		}
	})

	t.Run("PROPFIND rejects missing Depth and Depth infinity", func(t *testing.T) {
		t.Parallel()
		for _, hdr := range []string{`{}`, `{"Depth":"infinity"}`} {
			t.Run(hdr, func(t *testing.T) {
				t.Parallel()
				step := 0
				starter := &browserScriptedStarter{handler: func(req []byte) ([]byte, error) {
					step++
					if step == 1 {
						return []byte(`{"v":"aura.connector/v1","type":"tools","tools":[{"name":"list","description":"list","input_schema":{"type":"object","additionalProperties":false}}]}`), nil
					}
					var inv invokeMessage
					_ = json.Unmarshal(req, &inv)
					return []byte(`{"v":"aura.connector/v1","type":"http","call":"` + inv.Call + `","method":"PROPFIND","url":"https://dav.example.com/","headers":` + hdr + `}`), nil
				}}
				h := newDAVTestHost(t, roundTripFunc(func(*http.Request) (*http.Response, error) {
					t.Fatal("upstream must not be called")
					return nil, errors.New("unexpected upstream call")
				}), starter, []Tool{{Name: "list"}})
				if _, fail := h.describe(t.Context()); fail != nil {
					t.Fatalf("describe: %+v", fail)
				}
				if _, fail := h.invoke(t.Context(), &call{tool: &Tool{Name: "list"}}); fail == nil || fail.code != ErrRPCInvalid {
					t.Fatalf("invoke = %+v, want %s", fail, ErrRPCInvalid)
				}
			})
		}
	})

	t.Run("412 Precondition Failed settles not_performed before mutation", func(t *testing.T) {
		t.Parallel()
		rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusPreconditionFailed,
				Header:     http.Header{},
				Body:       io.NopCloser(strings.NewReader("precondition failed")),
			}, nil
		})
		step := 0
		var callID string
		starter := &browserScriptedStarter{handler: func(req []byte) ([]byte, error) {
			step++
			switch step {
			case 1:
				return []byte(`{"v":"aura.connector/v1","type":"tools","tools":[{"name":"update_event","description":"update","input_schema":{"type":"object","additionalProperties":false}}]}`), nil
			case 2:
				var inv invokeMessage
				_ = json.Unmarshal(req, &inv)
				callID = inv.Call
				return []byte(`{"v":"aura.connector/v1","type":"http","call":"` + callID + `","method":"PUT","url":"https://dav.example.com/e.ics","headers":{"If-Match":"\"old\""}}`), nil
			default:
				return []byte(`{"v":"aura.connector/v1","type":"error","call":"` + callID + `","code":"etag_mismatch"}`), nil
			}
		}}
		h := newDAVTestHost(t, rt, starter, []Tool{{Name: "update_event", Effect: true}})
		if _, fail := h.describe(t.Context()); fail != nil {
			t.Fatalf("describe: %+v", fail)
		}
		_, fail := h.invoke(t.Context(), &call{tool: &Tool{Name: "update_event", Effect: true}})
		if fail == nil || fail.requestSent || fail.code != ErrConnector || fail.reported != "etag_mismatch" {
			t.Fatalf("412 failure = %+v, want requestSent=false ErrConnector etag_mismatch", fail)
		}
	})

	t.Run("auth.ErrInvalid maps to ErrAuthFailed", func(t *testing.T) {
		t.Parallel()
		code, ok := authCode(auth.Errorf(auth.ErrInvalid, "bad basic cred"))
		if !ok || code != ErrAuthFailed {
			t.Fatalf("authCode(ErrInvalid) = (%s, %v), want (%s, true)", code, ok, ErrAuthFailed)
		}
	})
}
