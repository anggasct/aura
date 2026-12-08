package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/davapi"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

func TestCalDAVDiscoveryReadWriteAndConflictGuards(t *testing.T) {
	t.Parallel()
	svc, err := New("https://dav.example.com/dav/")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc.now = func() time.Time { return time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC) }

	t.Run("discovery through principal and calendar-home-set", func(t *testing.T) {
		t.Parallel()
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			if req.Method != davapi.MethodPropfind {
				t.Fatalf("method = %s, want PROPFIND", req.Method)
			}
			switch req.URL {
			case "https://dav.example.com/dav/":
				return &wire.Response{
					Status: http.StatusMultiStatus,
					Body: []byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:"><D:response><D:href>/dav/</D:href><D:propstat>
<D:prop><D:current-user-principal><D:href>/dav/principals/alice/</D:href></D:current-user-principal></D:prop>
<D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`),
				}, nil
			case "https://dav.example.com/dav/principals/alice/":
				return &wire.Response{
					Status: http.StatusMultiStatus,
					Body: []byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:response><D:href>/dav/principals/alice/</D:href><D:propstat>
<D:prop><C:calendar-home-set><D:href>/dav/calendars/alice/</D:href></C:calendar-home-set></D:prop>
<D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`),
				}, nil
			default:
				return &wire.Response{
					Status: http.StatusMultiStatus,
					Body: []byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:response><D:href>/dav/calendars/alice/work/</D:href><D:propstat>
<D:prop><D:displayname>Work</D:displayname><D:resourcetype><D:collection/><C:calendar/></D:resourcetype><D:getetag>"c1"</D:getetag></D:prop>
<D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response></D:multistatus>`),
				}, nil
			}
		}
		out, err := svc.Invoke(t.Context(), &wire.Call{Tool: "list_calendars", Arguments: json.RawMessage(`{}`)}, do)
		if err != nil {
			t.Fatalf("list_calendars: %v", err)
		}
		if !strings.Contains(string(out), `"/dav/calendars/alice/work/"`) || !strings.Contains(string(out), `"VEVENT"`) || !strings.Contains(string(out), `"VTODO"`) {
			t.Fatalf("out = %s", out)
		}
	})

	t.Run("list_events sends expand REPORT and parses events", func(t *testing.T) {
		t.Parallel()
		var gotBody string
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			gotBody = string(req.Body)
			return &wire.Response{
				Status: http.StatusMultiStatus,
				Body: []byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response>
    <D:href>/dav/calendars/alice/work/ev1.ics</D:href>
    <D:propstat>
      <D:prop>
        <D:getetag>"ev-etag-1"</D:getetag>
        <C:calendar-data>BEGIN:VCALENDAR&#13;
VERSION:2.0&#13;
BEGIN:VEVENT&#13;
UID:ev1&#13;
SUMMARY:Weekly Sync&#13;
DTSTART:20261208T100000Z&#13;
DTEND:20261208T110000Z&#13;
END:VEVENT&#13;
END:VCALENDAR</C:calendar-data>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`),
			}, nil
		}
		out, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "list_events",
			Arguments: json.RawMessage(`{"calendar_href":"/dav/calendars/alice/work/"}`),
		}, do)
		if err != nil {
			t.Fatalf("list_events: %v", err)
		}
		if !strings.Contains(gotBody, "<C:expand ") || !strings.Contains(string(out), `"summary":"Weekly Sync"`) {
			t.Fatalf("body=%q out=%s", gotBody, out)
		}
	})

	t.Run("create_event, update_event with If-Match, and 412 conflict refusal", func(t *testing.T) {
		t.Parallel()
		var putIfNoneMatch, putIfMatch, putBody string
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			switch req.Method {
			case http.MethodGet:
				return &wire.Response{
					Status:  http.StatusOK,
					Headers: map[string]string{"ETag": `"etag-1"`},
					Body:    []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:ev1\r\nSUMMARY:Old\r\nDTSTART:20261208T100000Z\r\nDTEND:20261208T110000Z\r\nX-KEEP:yes\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"),
				}, nil
			case http.MethodPut:
				if req.Headers["If-None-Match"] != "" {
					putIfNoneMatch = req.Headers["If-None-Match"]
					return &wire.Response{Status: http.StatusCreated, Headers: map[string]string{"ETag": `"etag-new"`}}, nil
				}
				putIfMatch = req.Headers["If-Match"]
				putBody = string(req.Body)
				return &wire.Response{Status: http.StatusNoContent, Headers: map[string]string{"ETag": `"etag-2"`}}, nil
			default:
				return &wire.Response{Status: http.StatusNoContent}, nil
			}
		}
		created, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "create_event",
			Arguments: json.RawMessage(`{"calendar_href":"/dav/cal/","summary":"Launch","start":"2026-12-09T10:00:00Z","end":"2026-12-09T11:00:00Z"}`),
		}, do)
		if err != nil || putIfNoneMatch != "*" || !strings.Contains(string(created), `"summary":"Launch"`) {
			t.Fatalf("create_event = (%s, %v) ifNoneMatch=%q", created, err, putIfNoneMatch)
		}
		updated, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "update_event",
			Arguments: json.RawMessage(`{"event_href":"/dav/cal/ev1.ics","expected_etag":"etag-1","summary":"Updated"}`),
		}, do)
		if err != nil || putIfMatch != `"etag-1"` || !strings.Contains(putBody, "X-KEEP:yes") || !strings.Contains(string(updated), `"summary":"Updated"`) {
			t.Fatalf("update_event = (%s, %v) ifMatch=%q body=%q", updated, err, putIfMatch, putBody)
		}
		_, err = svc.Invoke(t.Context(), &wire.Call{
			Tool:      "update_event",
			Arguments: json.RawMessage(`{"event_href":"/dav/cal/ev1.ics","expected_etag":"wrong-etag","summary":"Updated"}`),
		}, do)
		if err == nil || err.Error() != googleapi.CodeETagMismatch {
			t.Fatalf("stale etag err = %v, want %s", err, googleapi.CodeETagMismatch)
		}
	})

	t.Run("complete_task patches VTODO in place", func(t *testing.T) {
		t.Parallel()
		var putBody string
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			if req.Method == http.MethodGet {
				return &wire.Response{
					Status:  http.StatusOK,
					Headers: map[string]string{"ETag": `"t-1"`},
					Body:    []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VTODO\r\nUID:t1\r\nSUMMARY:Pay taxes\r\nSTATUS:NEEDS-ACTION\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"),
				}, nil
			}
			putBody = string(req.Body)
			return &wire.Response{Status: http.StatusNoContent, Headers: map[string]string{"ETag": `"t-2"`}}, nil
		}
		out, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "complete_task",
			Arguments: json.RawMessage(`{"task_href":"/dav/tasks/t1.ics","expected_etag":"\"t-1\""}`),
		}, do)
		if err != nil || !strings.Contains(putBody, "STATUS:COMPLETED") || !strings.Contains(putBody, "COMPLETED:") || !strings.Contains(string(out), `"status":"COMPLETED"`) {
			t.Fatalf("complete_task = (%s, %v) putBody=%q", out, err, putBody)
		}
	})

	t.Run("list_events returns all expanded recurring instances and update_event rejects all_day-only", func(t *testing.T) {
		t.Parallel()
		do := func(_ context.Context, _ *wire.Request) (*wire.Response, error) {
			return &wire.Response{
				Status: http.StatusMultiStatus,
				Body: []byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response>
    <D:href>recurring%231.ics</D:href>
    <D:propstat>
      <D:prop>
        <D:getetag>"rec-1"</D:getetag>
        <C:calendar-data>BEGIN:VCALENDAR
VERSION:2.0
BEGIN:VEVENT
UID:rec-1
SUMMARY:Daily Sync
DTSTART:20261208T090000Z
DTEND:20261208T093000Z
END:VEVENT
BEGIN:VEVENT
UID:rec-1
SUMMARY:Daily Sync
DTSTART:20261209T090000Z
DTEND:20261209T093000Z
END:VEVENT
END:VCALENDAR</C:calendar-data>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`),
			}, nil
		}
		out, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "list_events",
			Arguments: json.RawMessage(`{"calendar_href":"/dav/cal/","time_min":"2026-12-08T00:00:00Z","time_max":"2026-12-10T00:00:00Z"}`),
		}, do)
		if err != nil {
			t.Fatalf("list_events expanded: %v", err)
		}
		var parsed struct {
			Events []struct {
				Href  string `json:"href"`
				Start string `json:"start"`
			} `json:"events"`
		}
		if err := json.Unmarshal(out, &parsed); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(parsed.Events) != 2 || parsed.Events[0].Href != "/dav/cal/recurring%231.ics" || parsed.Events[1].Start != "2026-12-09T09:00:00Z" {
			t.Fatalf("expanded events = %+v, want 2 instances with escaped relative href", parsed.Events)
		}

		_, err = svc.Invoke(t.Context(), &wire.Call{
			Tool:      "update_event",
			Arguments: json.RawMessage(`{"event_href":"/dav/cal/ev1.ics","expected_etag":"\"e1\"","all_day":true}`),
		}, do)
		if err == nil || err.Error() != googleapi.CodeInvalidArguments {
			t.Fatalf("all_day-only update err = %v, want %s", err, googleapi.CodeInvalidArguments)
		}
	})
}
