package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/davapi"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	maxDisplayRunes = 256
	maxShortRunes   = 200
	maxPhoneBytes   = 64
)

func validateText(s string, maxRunes int) error {
	if utf8.RuneCountInString(s) > maxRunes || googleapi.HasControlChars(s, false) {
		return googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return nil
}

func validateEmails(raw []string) ([]string, error) {
	if len(raw) > maxContactItems {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	out := make([]string, 0, len(raw))
	for _, e := range raw {
		valid, err := googleapi.ValidateBareEmail(e)
		if err != nil {
			return nil, err
		}
		out = append(out, valid)
	}
	return out, nil
}

func validatePhones(raw []string) ([]string, error) {
	if len(raw) > maxContactItems {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" || len(trimmed) > maxPhoneBytes || googleapi.HasControlChars(trimmed, false) {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		out = append(out, trimmed)
	}
	return out, nil
}

func (s *Service) createContact(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		AddressBookHref string   `json:"addressbook_href"`
		DisplayName     string   `json:"display_name"`
		GivenName       string   `json:"given_name"`
		FamilyName      string   `json:"family_name"`
		Emails          []string `json:"emails"`
		Phones          []string `json:"phones"`
		Organization    string   `json:"organization"`
		Title           string   `json:"title"`
		Notes           string   `json:"notes"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	bookURL, err := davapi.ResolveHref(s.baseURL, args.AddressBookHref)
	if err != nil {
		return nil, err
	}
	if err := validateText(args.DisplayName, maxDisplayRunes); err != nil {
		return nil, err
	}
	if err := validateText(args.GivenName, maxShortRunes); err != nil {
		return nil, err
	}
	if err := validateText(args.FamilyName, maxShortRunes); err != nil {
		return nil, err
	}
	if err := validateText(args.Organization, maxShortRunes); err != nil {
		return nil, err
	}
	if err := validateText(args.Title, maxShortRunes); err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(args.Notes) > maxDetailNotes || googleapi.HasControlChars(args.Notes, true) {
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
	if strings.TrimSpace(args.DisplayName) == "" && strings.TrimSpace(args.GivenName) == "" && strings.TrimSpace(args.FamilyName) == "" && len(emails) == 0 {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	uid, err := davapi.NewUID()
	if err != nil {
		return nil, err
	}
	vcf, err := davapi.BuildContact(&davapi.ContactWrite{
		UID:          uid,
		DisplayName:  args.DisplayName,
		GivenName:    args.GivenName,
		FamilyName:   args.FamilyName,
		Emails:       emails,
		Phones:       phones,
		Organization: args.Organization,
		Title:        args.Title,
		Notes:        args.Notes,
		Now:          s.now().UTC(),
	})
	if err != nil {
		return nil, err
	}
	targetURL, err := davapi.ChildResourceURL(bookURL, uid, ".vcf")
	if err != nil {
		return nil, err
	}
	resp, err := davapi.DoRaw(ctx, do, call, http.MethodPut, targetURL, map[string]string{
		"Content-Type":  "text/vcard; charset=utf-8",
		"If-None-Match": "*",
	}, []byte(vcf))
	if err != nil {
		return nil, err
	}
	parsedTarget, _ := davapi.ResolveHref(s.baseURL, targetURL)
	hrefPath := ""
	if parsedTarget != nil {
		hrefPath = parsedTarget.EscapedPath()
	}
	c, _ := davapi.ParseContact(vcf)
	return googleapi.MarshalOutput(formatContact(hrefPath, resp.Headers["ETag"], &c, maxDetailNotes))
}

func (s *Service) updateContact(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		ContactHref  string    `json:"contact_href"`
		ExpectedETag string    `json:"expected_etag"`
		DisplayName  *string   `json:"display_name"`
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
	resURL, err := davapi.ResolveHref(s.baseURL, args.ContactHref)
	if err != nil {
		return nil, err
	}
	ifMatch, err := davapi.NormalizeIfMatch(args.ExpectedETag)
	if err != nil {
		return nil, err
	}
	if args.DisplayName == nil && args.GivenName == nil && args.FamilyName == nil && args.Emails == nil && args.Phones == nil && args.Organization == nil && args.Title == nil && args.Notes == nil {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.DisplayName != nil {
		if err := validateText(*args.DisplayName, maxDisplayRunes); err != nil {
			return nil, err
		}
	}
	if args.GivenName != nil {
		if err := validateText(*args.GivenName, maxShortRunes); err != nil {
			return nil, err
		}
	}
	if args.FamilyName != nil {
		if err := validateText(*args.FamilyName, maxShortRunes); err != nil {
			return nil, err
		}
	}
	if args.Organization != nil {
		if err := validateText(*args.Organization, maxShortRunes); err != nil {
			return nil, err
		}
	}
	if args.Title != nil {
		if err := validateText(*args.Title, maxShortRunes); err != nil {
			return nil, err
		}
	}
	if args.Notes != nil && (utf8.RuneCountInString(*args.Notes) > maxDetailNotes || googleapi.HasControlChars(*args.Notes, true)) {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	var validEmails *[]string
	if args.Emails != nil {
		e, err := validateEmails(*args.Emails)
		if err != nil {
			return nil, err
		}
		validEmails = &e
	}
	var validPhones *[]string
	if args.Phones != nil {
		p, err := validatePhones(*args.Phones)
		if err != nil {
			return nil, err
		}
		validPhones = &p
	}

	getResp, err := davapi.DoRaw(ctx, do, call, http.MethodGet, resURL.String(), map[string]string{"Accept": "text/vcard"}, nil)
	if err != nil {
		return nil, err
	}
	if curETag := getResp.Headers["ETag"]; curETag != "" && !davapi.EqualETag(curETag, ifMatch) {
		return nil, googleapi.Fail(googleapi.CodeETagMismatch)
	}
	patched, err := davapi.PatchContact(string(getResp.Body), &davapi.ContactPatch{
		DisplayName:  args.DisplayName,
		GivenName:    args.GivenName,
		FamilyName:   args.FamilyName,
		Emails:       validEmails,
		Phones:       validPhones,
		Organization: args.Organization,
		Title:        args.Title,
		Notes:        args.Notes,
		Now:          s.now().UTC(),
	})
	if err != nil {
		return nil, err
	}
	putResp, err := davapi.DoRaw(ctx, do, call, http.MethodPut, resURL.String(), map[string]string{
		"Content-Type": "text/vcard; charset=utf-8",
		"If-Match":     ifMatch,
	}, []byte(patched))
	if err != nil {
		return nil, err
	}
	c, _ := davapi.ParseContact(patched)
	return googleapi.MarshalOutput(formatContact(resURL.EscapedPath(), putResp.Headers["ETag"], &c, maxDetailNotes))
}

func (s *Service) deleteContact(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args struct {
		ContactHref  string `json:"contact_href"`
		ExpectedETag string `json:"expected_etag"`
	}
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	resURL, err := davapi.ResolveHref(s.baseURL, args.ContactHref)
	if err != nil {
		return nil, err
	}
	var hdr map[string]string
	if args.ExpectedETag != "" {
		ifMatch, err := davapi.NormalizeIfMatch(args.ExpectedETag)
		if err != nil {
			return nil, err
		}
		hdr = map[string]string{"If-Match": ifMatch}
	}
	if _, err := davapi.DoRaw(ctx, do, call, http.MethodDelete, resURL.String(), hdr, nil); err != nil {
		return nil, err
	}
	return googleapi.MarshalOutput(struct {
		Href    string `json:"href"`
		Deleted bool   `json:"deleted"`
	}{Href: resURL.EscapedPath(), Deleted: true})
}
