package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	maxShortFieldRunes = 200
	maxPhoneBytes      = 64
	maxETagBytes       = 256
)

func validateShortText(s string) error {
	if utf8.RuneCountInString(s) > maxShortFieldRunes || googleapi.HasControlChars(s, false) {
		return googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return nil
}

func validateEmails(raw []string) ([]map[string]string, error) {
	if len(raw) > maxContactItems {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	out := make([]map[string]string, 0, len(raw))
	for _, item := range raw {
		email, err := googleapi.ValidateBareEmail(item)
		if err != nil {
			return nil, err
		}
		out = append(out, map[string]string{"value": email})
	}
	return out, nil
}

func validatePhones(raw []string) ([]map[string]string, error) {
	if len(raw) > maxContactItems {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	out := make([]map[string]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" || len(trimmed) > maxPhoneBytes || googleapi.HasControlChars(trimmed, false) {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		out = append(out, map[string]string{"value": trimmed})
	}
	return out, nil
}

func validateETag(etag string) error {
	if strings.TrimSpace(etag) == "" || len(etag) > maxETagBytes {
		return googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	for i := range len(etag) {
		if etag[i] < 0x20 || etag[i] > 0x7E {
			return googleapi.Fail(googleapi.CodeInvalidArguments)
		}
	}
	return nil
}

func (s *Service) createContact(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		GivenName    string   `json:"given_name"`
		FamilyName   string   `json:"family_name"`
		Emails       []string `json:"emails"`
		Phones       []string `json:"phones"`
		Organization string   `json:"organization"`
		Title        string   `json:"title"`
		Notes        string   `json:"notes"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	if err := validateShortText(args.GivenName); err != nil {
		return nil, err
	}
	if err := validateShortText(args.FamilyName); err != nil {
		return nil, err
	}
	if err := validateShortText(args.Organization); err != nil {
		return nil, err
	}
	if err := validateShortText(args.Title); err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(args.Notes) > maxDetailNotesRunes || googleapi.HasControlChars(args.Notes, true) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	emails, err := validateEmails(args.Emails)
	if err != nil {
		return nil, err
	}
	phones, err := validatePhones(args.Phones)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.GivenName) == "" && strings.TrimSpace(args.FamilyName) == "" && len(emails) == 0 {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	body := map[string]any{}
	if args.GivenName != "" || args.FamilyName != "" {
		body["names"] = []map[string]string{{"givenName": args.GivenName, "familyName": args.FamilyName}}
	}
	if len(emails) > 0 {
		body["emailAddresses"] = emails
	}
	if len(phones) > 0 {
		body["phoneNumbers"] = phones
	}
	if args.Organization != "" || args.Title != "" {
		body["organizations"] = []map[string]string{{"name": args.Organization, "title": args.Title}}
	}
	if args.Notes != "" {
		body["biographies"] = []map[string]string{{"value": args.Notes, "contentType": "TEXT_PLAIN"}}
	}

	var created apiPerson
	endpoint := apiBase + "/people:createContact?personFields=" + url.QueryEscape(listReadMask)
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodPost,
		URL:    endpoint,
		Body:   body,
	}, &created); err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(formatContactSummary(&created, maxDetailNotesRunes))
}

func (s *Service) updateContact(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		ResourceName string    `json:"resource_name"`
		ETag         string    `json:"etag"`
		GivenName    *string   `json:"given_name"`
		FamilyName   *string   `json:"family_name"`
		Emails       *[]string `json:"emails"`
		Phones       *[]string `json:"phones"`
		Organization *string   `json:"organization"`
		Title        *string   `json:"title"`
		Notes        *string   `json:"notes"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	suffix, err := validatePersonResourceName(args.ResourceName)
	if err != nil {
		return nil, err
	}
	if err := validateETag(args.ETag); err != nil {
		return nil, err
	}
	if args.GivenName == nil && args.FamilyName == nil && args.Emails == nil && args.Phones == nil && args.Organization == nil && args.Title == nil && args.Notes == nil {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.GivenName != nil {
		if err := validateShortText(*args.GivenName); err != nil {
			return nil, err
		}
	}
	if args.FamilyName != nil {
		if err := validateShortText(*args.FamilyName); err != nil {
			return nil, err
		}
	}
	if args.Organization != nil {
		if err := validateShortText(*args.Organization); err != nil {
			return nil, err
		}
	}
	if args.Title != nil {
		if err := validateShortText(*args.Title); err != nil {
			return nil, err
		}
	}
	if args.Notes != nil && (utf8.RuneCountInString(*args.Notes) > maxDetailNotesRunes || googleapi.HasControlChars(*args.Notes, true)) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	var emails []map[string]string
	if args.Emails != nil {
		emails, err = validateEmails(*args.Emails)
		if err != nil {
			return nil, err
		}
	}
	var phones []map[string]string
	if args.Phones != nil {
		phones, err = validatePhones(*args.Phones)
		if err != nil {
			return nil, err
		}
	}

	var current apiPerson
	getURL := apiBase + "/people/" + url.PathEscape(suffix) + "?personFields=" + url.QueryEscape(listReadMask)
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    getURL,
	}, &current); err != nil {
		return nil, err
	}
	if current.ETag != "" && current.ETag != args.ETag {
		return nil, googleapi.Fail(googleapi.CodeETagMismatch)
	}

	body := map[string]any{"etag": args.ETag}
	fields := make([]string, 0, 5)

	if args.GivenName != nil || args.FamilyName != nil {
		given := ""
		family := ""
		if len(current.Names) > 0 {
			given = current.Names[0].GivenName
			family = current.Names[0].FamilyName
		}
		if args.GivenName != nil {
			given = *args.GivenName
		}
		if args.FamilyName != nil {
			family = *args.FamilyName
		}
		body["names"] = []map[string]string{{"givenName": given, "familyName": family}}
		fields = append(fields, "names")
	}
	if args.Emails != nil {
		body["emailAddresses"] = emails
		fields = append(fields, "emailAddresses")
	}
	if args.Phones != nil {
		body["phoneNumbers"] = phones
		fields = append(fields, "phoneNumbers")
	}
	if args.Organization != nil || args.Title != nil {
		org := ""
		title := ""
		if len(current.Organizations) > 0 {
			org = current.Organizations[0].Name
			title = current.Organizations[0].Title
		}
		if args.Organization != nil {
			org = *args.Organization
		}
		if args.Title != nil {
			title = *args.Title
		}
		body["organizations"] = []map[string]string{{"name": org, "title": title}}
		fields = append(fields, "organizations")
	}
	if args.Notes != nil {
		if *args.Notes == "" {
			body["biographies"] = []map[string]string{}
		} else {
			body["biographies"] = []map[string]string{{"value": *args.Notes, "contentType": "TEXT_PLAIN"}}
		}
		fields = append(fields, "biographies")
	}

	params := url.Values{}
	params.Set("updatePersonFields", strings.Join(fields, ","))
	params.Set("personFields", listReadMask)
	var updated apiPerson
	endpoint := apiBase + "/people/" + url.PathEscape(suffix) + ":updateContact?" + params.Encode()
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodPatch,
		URL:    endpoint,
		Body:   body,
	}, &updated); err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(formatContactSummary(&updated, maxDetailNotesRunes))
}

func (s *Service) deleteContact(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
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
	endpoint := apiBase + "/people/" + url.PathEscape(suffix) + ":deleteContact"
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodDelete,
		URL:    endpoint,
	}, nil); err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(struct {
		ResourceName string `json:"resource_name"`
		Deleted      bool   `json:"deleted"`
	}{
		ResourceName: "people/" + suffix,
		Deleted:      true,
	})
}
