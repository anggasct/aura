package connector

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

func TestGoogleContactsReadWriteAndTraversalGuards(t *testing.T) {
	t.Parallel()
	svc := New()

	t.Run("search_contacts handles empty {} cleanly", func(t *testing.T) {
		t.Parallel()
		var gotURL string
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			gotURL = req.URL
			return &wire.Response{Status: http.StatusOK, Body: []byte(`{}`)}, nil
		}
		out, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "search_contacts",
			Arguments: json.RawMessage(`{"query":"dentist"}`),
		}, do)
		if err != nil {
			t.Fatalf("search_contacts: %v", err)
		}
		if !strings.Contains(gotURL, "readMask=") || !strings.Contains(gotURL, "query=dentist") || string(out) != `{"contacts":[]}` {
			t.Fatalf("url=%q out=%s", gotURL, out)
		}
	})

	t.Run("rejects traversal resource names", func(t *testing.T) {
		t.Parallel()
		for _, bad := range []string{"people/..", "people/.", "people/a..b", "people/a/b", "other/c123"} {
			_, err := svc.Invoke(t.Context(), &wire.Call{
				Tool:      "get_contact",
				Arguments: json.RawMessage(`{"resource_name":"` + bad + `"}`),
			}, func(context.Context, *wire.Request) (*wire.Response, error) {
				t.Fatal("must not call upstream")
				return nil, errors.New("unexpected upstream call")
			})
			if err == nil || err.Error() != googleapi.CodeInvalidArguments {
				t.Fatalf("get_contact(%q) = %v, want %s", bad, err, googleapi.CodeInvalidArguments)
			}
		}
	})

	t.Run("update_contact sends etag in body and preserves sibling organization title", func(t *testing.T) {
		t.Parallel()
		var patchURL string
		var patchBody map[string]any
		step := 0
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			step++
			if step == 1 {
				return &wire.Response{
					Status: http.StatusOK,
					Body: []byte(`{
						"resourceName":"people/c123",
						"etag":"etag-1",
						"names":[{"displayName":"Ana Silva","givenName":"Ana","familyName":"Silva"}],
						"organizations":[{"name":"OldCo","title":"Staff Engineer"}]
					}`),
				}, nil
			}
			patchURL = req.URL
			_ = json.Unmarshal(req.Body, &patchBody)
			return &wire.Response{
				Status: http.StatusOK,
				Body: []byte(`{
					"resourceName":"people/c123",
					"etag":"etag-2",
					"names":[{"displayName":"Ana Silva","givenName":"Ana","familyName":"Silva"}],
					"organizations":[{"name":"NewCo","title":"Staff Engineer"}]
				}`),
			}, nil
		}
		out, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "update_contact",
			Arguments: json.RawMessage(`{"resource_name":"people/c123","etag":"etag-1","organization":"NewCo"}`),
		}, do)
		if err != nil {
			t.Fatalf("update_contact: %v", err)
		}
		if !strings.Contains(patchURL, "/v1/people/c123:updateContact") || !strings.Contains(patchURL, "updatePersonFields=organizations") {
			t.Fatalf("patchURL = %q", patchURL)
		}
		if patchBody["etag"] != "etag-1" {
			t.Fatalf("patchBody etag = %#v, want etag-1", patchBody["etag"])
		}
		orgs, ok := patchBody["organizations"].([]any)
		if !ok || len(orgs) != 1 {
			t.Fatalf("organizations = %#v", patchBody["organizations"])
		}
		org0, _ := orgs[0].(map[string]any)
		if org0["name"] != "NewCo" || org0["title"] != "Staff Engineer" {
			t.Fatalf("merged organization = %#v, want title preserved", org0)
		}
		if !strings.Contains(string(out), `"organization":"NewCo"`) || !strings.Contains(string(out), `"title":"Staff Engineer"`) {
			t.Fatalf("output = %s", out)
		}
	})

	t.Run("create_contact and delete_contact", func(t *testing.T) {
		t.Parallel()
		do := func(_ context.Context, req *wire.Request) (*wire.Response, error) {
			switch req.Method {
			case http.MethodPost:
				return &wire.Response{
					Status: http.StatusOK,
					Body:   []byte(`{"resourceName":"people/c9","etag":"e9","names":[{"displayName":"Dr Lee","givenName":"Dr","familyName":"Lee"}],"emailAddresses":[{"value":"lee@clinic.example"}]}`),
				}, nil
			case http.MethodDelete:
				return &wire.Response{Status: http.StatusNoContent}, nil
			default:
				t.Fatalf("unexpected method %s", req.Method)
				return nil, errors.New("unexpected method")
			}
		}
		created, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "create_contact",
			Arguments: json.RawMessage(`{"given_name":"Dr","family_name":"Lee","emails":["lee@clinic.example"]}`),
		}, do)
		if err != nil || !strings.Contains(string(created), `"resource_name":"people/c9"`) {
			t.Fatalf("create_contact = (%s, %v)", created, err)
		}
		deleted, err := svc.Invoke(t.Context(), &wire.Call{
			Tool:      "delete_contact",
			Arguments: json.RawMessage(`{"resource_name":"people/c9"}`),
		}, do)
		if err != nil || !strings.Contains(string(deleted), `"deleted":true`) {
			t.Fatalf("delete_contact = (%s, %v)", deleted, err)
		}
	})
}
