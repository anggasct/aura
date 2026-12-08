package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/davapi"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	defaultSearchMax = 10
	maxSearchMax     = 30
	defaultListMax   = 20
	maxListMax       = 50
	maxQueryRunes    = 256
	maxSummaryNotes  = 512
	maxDetailNotes   = 4000
	maxContactItems  = 10
	propfindDiscBody = `<?xml version="1.0" encoding="utf-8"?>` +
		`<D:propfind xmlns:D="DAV:" xmlns:CR="urn:ietf:params:xml:ns:carddav">` +
		`<D:prop><D:current-user-principal/><CR:addressbook-home-set/><D:resourcetype/><D:displayname/><D:getetag/></D:prop>` +
		`</D:propfind>`
	propfindBooksBody = `<?xml version="1.0" encoding="utf-8"?>` +
		`<D:propfind xmlns:D="DAV:" xmlns:CR="urn:ietf:params:xml:ns:carddav">` +
		`<D:prop><D:displayname/><D:resourcetype/><D:getetag/></D:prop>` +
		`</D:propfind>`
	reportAllCardsBody = `<?xml version="1.0" encoding="utf-8"?>` +
		`<CR:addressbook-query xmlns:D="DAV:" xmlns:CR="urn:ietf:params:xml:ns:carddav">` +
		`<D:prop><D:getetag/><CR:address-data/></D:prop>` +
		`</CR:addressbook-query>`
)

type contactOut struct {
	Href           string   `json:"href"`
	UID            string   `json:"uid,omitempty"`
	ETag           string   `json:"etag,omitempty"`
	DisplayName    string   `json:"display_name,omitempty"`
	GivenName      string   `json:"given_name,omitempty"`
	FamilyName     string   `json:"family_name,omitempty"`
	Emails         []string `json:"emails,omitempty"`
	Phones         []string `json:"phones,omitempty"`
	Organization   string   `json:"organization,omitempty"`
	Title          string   `json:"title,omitempty"`
	Notes          string   `json:"notes,omitempty"`
	NotesTruncated bool     `json:"notes_truncated,omitempty"`
}

func sanitizeField(raw string, maxRunes int) string {
	out, _ := googleapi.TruncateRunes(googleapi.SanitizeText(raw), maxRunes)
	return out
}

func formatContact(href, etag string, c *davapi.Contact, maxNotes int) contactOut {
	notes, trunc := googleapi.TruncateRunes(googleapi.SanitizeText(c.Notes), maxNotes)
	out := contactOut{
		Href:           href,
		UID:            sanitizeField(c.UID, 128),
		ETag:           sanitizeField(etag, 256),
		DisplayName:    sanitizeField(c.DisplayName, 256),
		GivenName:      sanitizeField(c.GivenName, 200),
		FamilyName:     sanitizeField(c.FamilyName, 200),
		Organization:   sanitizeField(c.Organization, 200),
		Title:          sanitizeField(c.Title, 200),
		Notes:          notes,
		NotesTruncated: trunc,
	}
	for i := range min(len(c.Emails), maxContactItems) {
		if v := sanitizeField(c.Emails[i], 254); v != "" {
			out.Emails = append(out.Emails, v)
		}
	}
	for i := range min(len(c.Phones), maxContactItems) {
		if v := sanitizeField(c.Phones[i], 64); v != "" {
			out.Phones = append(out.Phones, v)
		}
	}
	return out
}

func (s *Service) listAddressBooks(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct{}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}

	homeURL := s.baseURL
	resp0, err := davapi.DoXML(ctx, do, call, davapi.MethodPropfind, s.baseURL.String(), "0", []byte(propfindDiscBody))
	if err != nil {
		return nil, err
	}
	items0, err := davapi.ParseMultistatus(resp0.Body)
	if err != nil {
		return nil, err
	}
	var principalHref, bookHomeHref string
	for i := range items0 {
		if items0[i].AddressBookHomeHref != "" && bookHomeHref == "" {
			bookHomeHref = items0[i].AddressBookHomeHref
		}
		if items0[i].CurrentUserPrincipalHref != "" && principalHref == "" {
			principalHref = items0[i].CurrentUserPrincipalHref
		}
	}
	homeReqURL := s.baseURL
	if bookHomeHref == "" && principalHref != "" {
		principalURL, rErr := davapi.ResolveHref(s.baseURL, principalHref)
		if rErr != nil {
			return nil, rErr
		}
		homeReqURL = principalURL
		respP, pErr := davapi.DoXML(ctx, do, call, davapi.MethodPropfind, principalURL.String(), "0", []byte(propfindDiscBody))
		if pErr != nil {
			return nil, pErr
		}
		itemsP, parseErr := davapi.ParseMultistatus(respP.Body)
		if parseErr != nil {
			return nil, parseErr
		}
		for i := range itemsP {
			if itemsP[i].AddressBookHomeHref != "" {
				bookHomeHref = itemsP[i].AddressBookHomeHref
				break
			}
		}
	}
	if bookHomeHref != "" {
		resolved, rErr := davapi.ResolveRelativeHref(s.baseURL, homeReqURL, bookHomeHref)
		if rErr != nil {
			return nil, rErr
		}
		homeURL = resolved
	}

	resp1, err := davapi.DoXML(ctx, do, call, davapi.MethodPropfind, homeURL.String(), "1", []byte(propfindBooksBody))
	if err != nil {
		return nil, err
	}
	items1, err := davapi.ParseMultistatus(resp1.Body)
	if err != nil {
		return nil, err
	}
	type bookOut struct {
		Href        string `json:"href"`
		DisplayName string `json:"display_name"`
		ETag        string `json:"etag,omitempty"`
	}
	books := make([]bookOut, 0, len(items1))
	for i := range items1 {
		if !items1[i].IsAddressBook || items1[i].Href == "" {
			continue
		}
		resolved, rErr := davapi.ResolveRelativeHref(s.baseURL, homeURL, items1[i].Href)
		if rErr != nil {
			return nil, rErr
		}
		books = append(books, bookOut{
			Href:        resolved.EscapedPath(),
			DisplayName: sanitizeField(items1[i].DisplayName, 256),
			ETag:        sanitizeField(items1[i].ETag, 256),
		})
	}
	return googleapi.MarshalOutput(struct {
		AddressBooks []bookOut `json:"addressbooks"`
	}{AddressBooks: books})
}

func (s *Service) queryContacts(ctx context.Context, call *wire.Call, do wire.Do, bookHref string, body []byte, limit int) (json.RawMessage, error) {
	bookURL, err := davapi.ResolveHref(s.baseURL, bookHref)
	if err != nil {
		return nil, err
	}
	resp, err := davapi.DoXML(ctx, do, call, davapi.MethodReport, bookURL.String(), "1", body)
	if err != nil {
		return nil, err
	}
	items, err := davapi.ParseMultistatus(resp.Body)
	if err != nil {
		return nil, err
	}
	contacts := make([]contactOut, 0, min(len(items), limit))
	for i := range items {
		if len(contacts) >= limit {
			break
		}
		if items[i].AddressData == "" || items[i].Href == "" {
			continue
		}
		resURL, rErr := davapi.ResolveRelativeHref(s.baseURL, bookURL, items[i].Href)
		if rErr != nil {
			return nil, rErr
		}
		c, parseErr := davapi.ParseContact(items[i].AddressData)
		if parseErr != nil {
			continue
		}
		contacts = append(contacts, formatContact(resURL.EscapedPath(), items[i].ETag, &c, maxSummaryNotes))
	}
	return googleapi.MarshalOutput(struct {
		AddressBookHref string       `json:"addressbook_href"`
		Contacts        []contactOut `json:"contacts"`
	}{
		AddressBookHref: bookURL.EscapedPath(),
		Contacts:        contacts,
	})
}

func (s *Service) searchContacts(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		AddressBookHref string `json:"addressbook_href"`
		Query           string `json:"query"`
		MaxResults      int    `json:"max_results"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	q := strings.TrimSpace(args.Query)
	if q == "" || utf8.RuneCountInString(q) > maxQueryRunes || googleapi.HasControlChars(q, false) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	limit := args.MaxResults
	if limit == 0 {
		limit = defaultSearchMax
	}
	if limit < 1 || limit > maxSearchMax {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	escaped, err := davapi.EscapeXML(q)
	if err != nil {
		return nil, err
	}
	queryXML := fmt.Sprintf(
		`<?xml version="1.0" encoding="utf-8"?>`+
			`<CR:addressbook-query xmlns:D="DAV:" xmlns:CR="urn:ietf:params:xml:ns:carddav">`+
			`<D:prop><D:getetag/><CR:address-data/></D:prop>`+
			`<CR:filter test="anyof">`+
			`<CR:prop-filter name="FN"><CR:text-match collation="i;unicode-casemap" match-type="contains">%s</CR:text-match></CR:prop-filter>`+
			`<CR:prop-filter name="EMAIL"><CR:text-match collation="i;unicode-casemap" match-type="contains">%s</CR:text-match></CR:prop-filter>`+
			`<CR:prop-filter name="ORG"><CR:text-match collation="i;unicode-casemap" match-type="contains">%s</CR:text-match></CR:prop-filter>`+
			`</CR:filter></CR:addressbook-query>`,
		escaped, escaped, escaped,
	)
	return s.queryContacts(ctx, call, do, args.AddressBookHref, []byte(queryXML), limit)
}

func (s *Service) listContacts(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		AddressBookHref string `json:"addressbook_href"`
		MaxResults      int    `json:"max_results"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	limit := args.MaxResults
	if limit == 0 {
		limit = defaultListMax
	}
	if limit < 1 || limit > maxListMax {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return s.queryContacts(ctx, call, do, args.AddressBookHref, []byte(reportAllCardsBody), limit)
}

func (s *Service) getContact(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		ContactHref string `json:"contact_href"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	resURL, err := davapi.ResolveHref(s.baseURL, args.ContactHref)
	if err != nil {
		return nil, err
	}
	resp, err := davapi.DoRaw(ctx, do, call, http.MethodGet, resURL.String(), map[string]string{"Accept": "text/vcard"}, nil)
	if err != nil {
		return nil, err
	}
	c, err := davapi.ParseContact(string(resp.Body))
	if err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(formatContact(resURL.EscapedPath(), resp.Headers["ETag"], &c, maxDetailNotes))
}
