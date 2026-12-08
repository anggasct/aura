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

func TestCardDAVSearchReadWriteAndGuards(t *testing.T) {
	t.Parallel()
	svc, err := New("https://dav.example.com/dav/")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	svc.now = func() time.Time { return time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC) }

	t.Run("search_contacts uses test=anyof and escapes XML", func(t *testing.T) {
		t.Parallel()
		var gotBody string
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			if req.Method != davapi.MethodReport {
				t.Fatalf("method = %s, want REPORT", req.Method)
			}
			gotBody = string(req.Body)
			return &wire.Response{
				Status: http.StatusMultiStatus,
				Body: []byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:CR="urn:ietf:params:xml:ns:carddav">
  <D:response>
    <D:href>/dav/books/default/c1.vcf</D:href>
    <D:propstat>
      <D:prop>
        <D:getetag>"c-etag-1"</D:getetag>
        <CR:address-data>BEGIN:VCARD&#13;
VERSION:3.0&#13;
UID:c1&#13;
FN:Ana &amp; Co&#13;
EMAIL:ana@example.com&#13;
END:VCARD</CR:address-data>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`),
			}, nil
		}
		out, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "search_contacts",
			Arguments: json.RawMessage(`{"addressbook_href":"/dav/books/default/","query":"Ana & <Co>"}`),
		}, do)
		if err != nil {
			t.Fatalf("search_contacts: %v", err)
		}
		if !strings.Contains(gotBody, `test="anyof"`) || !strings.Contains(gotBody, `Ana &amp; &lt;Co&gt;`) {
			t.Fatalf("query body = %s", gotBody)
		}
		if !strings.Contains(string(out), `"display_name":"Ana \u0026 Co"`) && !strings.Contains(string(out), `"display_name":"Ana & Co"`) {
			t.Fatalf("out = %s", out)
		}
	})

	t.Run("create_contact, update_contact preserving unmodeled properties, and delete_contact", func(t *testing.T) {
		t.Parallel()
		var putBody string
		var delIfMatch string
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			switch req.Method {
			case http.MethodGet:
				return &wire.Response{
					Status:  http.StatusOK,
					Headers: map[string]string{"ETag": `"v1"`},
					Body:    []byte("BEGIN:VCARD\r\nVERSION:4.0\r\nUID:c1\r\nFN:Ana\r\nN:Silva;Ana;;;\r\nADR:;;Main St;;;;\r\nEND:VCARD\r\n"),
				}, nil
			case http.MethodPut:
				putBody = string(req.Body)
				return &wire.Response{Status: http.StatusCreated, Headers: map[string]string{"ETag": `"v2"`}}, nil
			case http.MethodDelete:
				delIfMatch = req.Headers["If-Match"]
				return &wire.Response{Status: http.StatusNoContent}, nil
			default:
				return &wire.Response{Status: http.StatusNoContent}, nil
			}
		}
		created, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "create_contact",
			Arguments: json.RawMessage(`{"addressbook_href":"/dav/books/default/","given_name":"Dr","family_name":"Lee","emails":["lee@example.com"]}`),
		}, do)
		if err != nil || !strings.Contains(putBody, "VERSION:3.0") || !strings.Contains(string(created), `"given_name":"Dr"`) {
			t.Fatalf("create_contact = (%s, %v) putBody=%q", created, err, putBody)
		}
		updated, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "update_contact",
			Arguments: json.RawMessage(`{"contact_href":"/dav/books/default/c1.vcf","expected_etag":"v1","title":"Dentist"}`),
		}, do)
		if err != nil || !strings.Contains(putBody, "ADR:;;Main St;;;;") || !strings.Contains(putBody, "VERSION:4.0") || !strings.Contains(string(updated), `"title":"Dentist"`) {
			t.Fatalf("update_contact = (%s, %v) putBody=%q", updated, err, putBody)
		}
		deleted, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "delete_contact",
			Arguments: json.RawMessage(`{"contact_href":"/dav/books/default/c1.vcf","expected_etag":"v2"}`),
		}, do)
		if err != nil || delIfMatch != `"v2"` || !strings.Contains(string(deleted), `"deleted":true`) {
			t.Fatalf("delete_contact = (%s, %v) delIfMatch=%q", deleted, err, delIfMatch)
		}
	})

	t.Run("rejects cross-origin or prefix-escaping href", func(t *testing.T) {
		t.Parallel()
		for _, bad := range []string{"https://evil.example.com/dav/c1.vcf", "/other/c1.vcf", "/dav/../other/c1.vcf"} {
			_, err := svc.Invoke(t.Context(), &wire.Call{
				Tool:      "get_contact",
				Arguments: json.RawMessage(`{"contact_href":"` + bad + `"}`),
			}, func(context.Context, *wire.Request) (*wire.Response, error) {
				t.Fatal("upstream must not be called")
				return nil, googleapi.Fail(googleapi.CodeRequestFailed)
			})
			if err == nil {
				t.Fatalf("get_contact(%q) unexpectedly succeeded", bad)
			}
		}
	})
}
