package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	defaultSearchMaxResults = 10
	maxSearchMaxResults     = 30
	defaultListMaxResults   = 20
	maxListMaxResults       = 50
	maxQueryRunes           = 256
	maxSummaryNotesRunes    = 512
	maxDetailNotesRunes     = 4096
	maxResourceIDSuffix     = 128
	maxContactItems         = 10

	listReadMask   = "names,emailAddresses,phoneNumbers,organizations,biographies,metadata"
	detailReadMask = "names,emailAddresses,phoneNumbers,organizations,biographies,addresses,urls,birthdays,metadata"
)

var validSortOrders = []string{"LAST_MODIFIED_DESCENDING", "FIRST_NAME_ASCENDING", "LAST_NAME_ASCENDING"}

type apiPerson struct {
	ResourceName string `json:"resourceName"`
	ETag         string `json:"etag"`
	Names        []struct {
		DisplayName string `json:"displayName"`
		GivenName   string `json:"givenName"`
		FamilyName  string `json:"familyName"`
	} `json:"names"`
	EmailAddresses []struct {
		Value string `json:"value"`
	} `json:"emailAddresses"`
	PhoneNumbers []struct {
		Value string `json:"value"`
	} `json:"phoneNumbers"`
	Organizations []struct {
		Name  string `json:"name"`
		Title string `json:"title"`
	} `json:"organizations"`
	Biographies []struct {
		Value string `json:"value"`
	} `json:"biographies"`
	Addresses []struct {
		FormattedValue string `json:"formattedValue"`
	} `json:"addresses"`
	URLs []struct {
		Value string `json:"value"`
	} `json:"urls"`
}

type contactSummary struct {
	ResourceName   string   `json:"resource_name"`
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

type contactDetail struct {
	contactSummary
	Addresses []string `json:"addresses,omitempty"`
	URLs      []string `json:"urls,omitempty"`
}

func validatePersonResourceName(raw string) (string, error) {
	suffix, ok := strings.CutPrefix(raw, "people/")
	if !ok {
		return "", googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if err := googleapi.ValidateResourceID(suffix, maxResourceIDSuffix); err != nil {
		return "", err
	}
	return suffix, nil
}

func sanitizeField(raw string, maxRunes int) string {
	out, _ := googleapi.TruncateRunes(googleapi.SanitizeText(raw), maxRunes)
	return out
}

func formatContactSummary(p *apiPerson, maxNotes int) contactSummary {
	out := contactSummary{
		ResourceName: sanitizeField(p.ResourceName, 160),
		ETag:         sanitizeField(p.ETag, 256),
	}
	if len(p.Names) > 0 {
		out.DisplayName = sanitizeField(p.Names[0].DisplayName, 256)
		out.GivenName = sanitizeField(p.Names[0].GivenName, 200)
		out.FamilyName = sanitizeField(p.Names[0].FamilyName, 200)
	}
	for i := range min(len(p.EmailAddresses), maxContactItems) {
		if v := sanitizeField(p.EmailAddresses[i].Value, 254); v != "" {
			out.Emails = append(out.Emails, v)
		}
	}
	for i := range min(len(p.PhoneNumbers), maxContactItems) {
		if v := sanitizeField(p.PhoneNumbers[i].Value, 64); v != "" {
			out.Phones = append(out.Phones, v)
		}
	}
	if len(p.Organizations) > 0 {
		out.Organization = sanitizeField(p.Organizations[0].Name, 200)
		out.Title = sanitizeField(p.Organizations[0].Title, 200)
	}
	if len(p.Biographies) > 0 {
		notes, trunc := googleapi.TruncateRunes(googleapi.SanitizeText(p.Biographies[0].Value), maxNotes)
		out.Notes = notes
		out.NotesTruncated = trunc
	}
	return out
}

func (s *Service) searchContacts(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		Query      string `json:"query"`
		MaxResults int    `json:"max_results"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	query := strings.TrimSpace(args.Query)
	if query == "" || utf8.RuneCountInString(query) > maxQueryRunes || googleapi.HasControlChars(query, false) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	limit := args.MaxResults
	if limit == 0 {
		limit = defaultSearchMaxResults
	}
	if limit < 1 || limit > maxSearchMaxResults {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	params := url.Values{}
	params.Set("query", query)
	params.Set("pageSize", strconv.Itoa(limit))
	params.Set("readMask", listReadMask)

	var apiResp struct {
		Results []struct {
			Person apiPerson `json:"person"`
		} `json:"results"`
	}
	endpoint := apiBase + "/people:searchContacts?" + params.Encode()
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    endpoint,
	}, &apiResp); err != nil {
		return nil, err
	}
	contacts := make([]contactSummary, 0, len(apiResp.Results))
	for i := range apiResp.Results {
		contacts = append(contacts, formatContactSummary(&apiResp.Results[i].Person, maxSummaryNotesRunes))
	}
	return googleapi.MarshalOutput(struct {
		Contacts []contactSummary `json:"contacts"`
	}{Contacts: contacts})
}

func (s *Service) listContacts(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		MaxResults int    `json:"max_results"`
		PageToken  string `json:"page_token"`
		SortOrder  string `json:"sort_order"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	limit := args.MaxResults
	if limit == 0 {
		limit = defaultListMaxResults
	}
	if limit < 1 || limit > maxListMaxResults {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if err := googleapi.ValidatePageToken(args.PageToken); err != nil {
		return nil, err
	}
	if args.SortOrder != "" && !slices.Contains(validSortOrders, args.SortOrder) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	params := url.Values{}
	params.Set("personFields", listReadMask)
	params.Set("pageSize", strconv.Itoa(limit))
	if args.PageToken != "" {
		params.Set("pageToken", args.PageToken)
	}
	if args.SortOrder != "" {
		params.Set("sortOrder", args.SortOrder)
	}

	var apiResp struct {
		Connections   []apiPerson `json:"connections"`
		NextPageToken string      `json:"nextPageToken"`
	}
	endpoint := apiBase + "/people/me/connections?" + params.Encode()
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    endpoint,
	}, &apiResp); err != nil {
		return nil, err
	}
	contacts := make([]contactSummary, 0, len(apiResp.Connections))
	for i := range apiResp.Connections {
		contacts = append(contacts, formatContactSummary(&apiResp.Connections[i], maxSummaryNotesRunes))
	}
	return googleapi.MarshalOutput(struct {
		Contacts      []contactSummary `json:"contacts"`
		NextPageToken string           `json:"next_page_token,omitempty"`
	}{
		Contacts:      contacts,
		NextPageToken: sanitizeField(apiResp.NextPageToken, 512),
	})
}

func (s *Service) getContact(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		ResourceName string `json:"resource_name"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	suffix, err := validatePersonResourceName(args.ResourceName)
	if err != nil {
		return nil, err
	}

	params := url.Values{}
	params.Set("personFields", detailReadMask)
	var person apiPerson
	endpoint := apiBase + "/people/" + url.PathEscape(suffix) + "?" + params.Encode()
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    endpoint,
	}, &person); err != nil {
		return nil, err
	}
	detail := contactDetail{
		contactSummary: formatContactSummary(&person, maxDetailNotesRunes),
	}
	for i := range min(len(person.Addresses), maxContactItems) {
		if v := sanitizeField(person.Addresses[i].FormattedValue, 500); v != "" {
			detail.Addresses = append(detail.Addresses, v)
		}
	}
	for i := range min(len(person.URLs), maxContactItems) {
		if v := sanitizeField(person.URLs[i].Value, 512); v != "" {
			detail.URLs = append(detail.URLs, v)
		}
	}
	return googleapi.MarshalOutput(detail)
}
