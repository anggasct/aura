package davapi

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestResolveHrefEnforcesSameOriginPrefixAndNoTraversal(t *testing.T) {
	t.Parallel()
	base, err := ParseBaseURL("https://dav.example.com:8443/users/alice/")
	if err != nil {
		t.Fatalf("ParseBaseURL: %v", err)
	}
	okCases := []string{
		"/users/alice/cal/ev1.ics",
		"cal/ev1.ics",
		"https://dav.example.com:8443/users/alice/cal/",
	}
	for _, raw := range okCases {
		got, err := ResolveHref(base, raw)
		if err != nil || !strings.HasPrefix(got.String(), "https://dav.example.com:8443/users/alice/") {
			t.Fatalf("ResolveHref(%q) = (%v, %v)", raw, got, err)
		}
	}
	badCases := []string{
		"https://evil.example.com/users/alice/cal/",
		"https://dav.example.com/users/alice/cal/",
		"http://dav.example.com:8443/users/alice/cal/",
		"/users/bob/cal/",
		"/users/alice/../bob/cal/",
		"/users/alice/%2e%2e/bob/cal/",
		"/users/alice/cal/?x=1",
		"https://user:pass@dav.example.com:8443/users/alice/",
	}
	for _, raw := range badCases {
		if got, err := ResolveHref(base, raw); err == nil {
			t.Fatalf("ResolveHref(%q) unexpectedly succeeded: %v", raw, got)
		}
	}
}

func TestNormalizeIfMatchAndETag(t *testing.T) {
	t.Parallel()
	quoted, err := NormalizeIfMatch(`abc-123`)
	if err != nil || quoted != `"abc-123"` {
		t.Fatalf("NormalizeIfMatch unquoted = (%q, %v)", quoted, err)
	}
	quoted2, err := NormalizeIfMatch(`"abc-123"`)
	if err != nil || quoted2 != `"abc-123"` {
		t.Fatalf("NormalizeIfMatch quoted = (%q, %v)", quoted2, err)
	}
	if !EqualETag(`abc-123`, `"abc-123"`) {
		t.Fatal("EqualETag should match quoted and unquoted strong etags")
	}
	for _, bad := range []string{`W/"weak"`, `w/"weak"`, "", "bad\r\n", `"a"b"`} {
		if _, err := NormalizeIfMatch(bad); err == nil {
			t.Fatalf("NormalizeIfMatch(%q) unexpectedly accepted", bad)
		}
	}
}

func TestParseMultistatusFiltersHTTP200PropstatAndDefaultsComponents(t *testing.T) {
	t.Parallel()
	xmlDoc := `<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:response>
    <D:href>/users/alice/work/</D:href>
    <D:propstat>
      <D:prop>
        <D:displayname>Work Calendar</D:displayname>
        <D:resourcetype><D:collection/><C:calendar/></D:resourcetype>
        <D:getetag>"etag-cal"</D:getetag>
      </D:prop>
      <D:status>HTTP/1.1 200 OK</D:status>
    </D:propstat>
    <D:propstat>
      <D:prop>
        <D:displayname>Should Be Ignored 404</D:displayname>
        <C:calendar-data>IGNORED</C:calendar-data>
      </D:prop>
      <D:status>HTTP/1.1 404 Not Found</D:status>
    </D:propstat>
  </D:response>
</D:multistatus>`
	items, err := ParseMultistatus([]byte(xmlDoc))
	if err != nil {
		t.Fatalf("ParseMultistatus: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("len(items) = %d, want 1", len(items))
	}
	item := items[0]
	if item.DisplayName != "Work Calendar" || item.CalendarData != "" || !item.IsCalendar {
		t.Fatalf("item = %+v, 404 propstat leaked", item)
	}
	if !slices.Equal(item.Components, []string{"VEVENT", "VTODO"}) {
		t.Fatalf("default components = %v, want [VEVENT VTODO]", item.Components)
	}
}

func TestICalPatchPreservesUnmodeledPropertiesAndFoldsUTF8Safely(t *testing.T) {
	t.Parallel()
	orig := strings.Join([]string{
		"BEGIN:VCALENDAR",
		"VERSION:2.0",
		"BEGIN:VTIMEZONE",
		"TZID:America/New_York",
		"END:VTIMEZONE",
		"BEGIN:VEVENT",
		"UID:ev-42",
		"DTSTAMP:20261201T000000Z",
		"SEQUENCE:2",
		"DTSTART;TZID=America/New_York:20261210T090000",
		"DURATION:PT1H30M",
		"RRULE:FREQ=WEEKLY;BYDAY=TH",
		"ATTENDEE;CN=Alice;PARTSTAT=NEEDS-ACTION:mailto:alice@example.com",
		"SUMMARY:Old Title",
		"DESCRIPTION:Original body",
		"X-CUSTOM:keep-me",
		"BEGIN:VALARM",
		"ACTION:DISPLAY",
		"DESCRIPTION:Alarm text must stay intact",
		"TRIGGER:-PT15M",
		"END:VALARM",
		"END:VEVENT",
		"END:VCALENDAR",
		"",
	}, "\r\n")

	parsed, err := ParseEvent(orig)
	if err != nil {
		t.Fatalf("ParseEvent: %v", err)
	}
	if parsed.UID != "ev-42" || parsed.Start != "2026-12-10T09:00:00-05:00" || parsed.End != "2026-12-10T10:30:00-05:00" || parsed.RRule != "FREQ=WEEKLY;BYDAY=TH" || parsed.SelfResponseStatus != "needsAction" {
		t.Fatalf("parsed = %+v", parsed)
	}

	newSummary := "Rapat Penting " + strings.Repeat("🔥", 30)
	patched, err := PatchEvent(orig, &EventPatch{
		Summary: &newSummary,
		Now:     time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("PatchEvent: %v", err)
	}
	if !utf8.ValidString(patched) {
		t.Fatal("folded iCalendar output split a multi-byte UTF-8 rune")
	}
	for _, want := range []string{"BEGIN:VTIMEZONE", "RRULE:FREQ=WEEKLY;BYDAY=TH", "X-CUSTOM:keep-me", "DESCRIPTION:Alarm text must stay intact", "SEQUENCE:3"} {
		if !strings.Contains(patched, want) {
			t.Fatalf("patched missing preserved property %q:\n%s", want, patched)
		}
	}
	reparsed, err := ParseEvent(patched)
	if err != nil {
		t.Fatalf("re-parse patched: %v", err)
	}
	if reparsed.Summary != newSummary || reparsed.Description != "Original body" {
		t.Fatalf("reparsed = %+v", reparsed)
	}
}

func TestVCardPatchPreservesVersionAndUnmodeledProperties(t *testing.T) {
	t.Parallel()
	orig := strings.Join([]string{
		"BEGIN:VCARD",
		"VERSION:4.0",
		"UID:card-7",
		"FN:Ana Silva",
		"N:Silva;Ana;;;",
		"EMAIL:ana@old.example",
		"ORG:OldCo",
		"TITLE:Engineer",
		"ADR:;;123 Main St;Jakarta;;;",
		"PHOTO:data:image/png;base64,AAAA",
		"X-CUSTOM:keep",
		"END:VCARD",
		"",
	}, "\r\n")

	newOrg := "NewCo;Division"
	patched, err := PatchContact(orig, &ContactPatch{
		Organization: &newOrg,
		Now:          time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("PatchContact: %v", err)
	}
	for _, want := range []string{"VERSION:4.0", "ADR:;;123 Main St;Jakarta;;;", "PHOTO:data:image/png;base64,AAAA", "X-CUSTOM:keep", "TITLE:Engineer"} {
		if !strings.Contains(patched, want) {
			t.Fatalf("patched vCard missing %q:\n%s", want, patched)
		}
	}
	reparsed, err := ParseContact(patched)
	if err != nil {
		t.Fatalf("ParseContact patched: %v", err)
	}
	if reparsed.Organization != newOrg || reparsed.GivenName != "Ana" || reparsed.FamilyName != "Silva" {
		t.Fatalf("reparsed = %+v", reparsed)
	}
}
