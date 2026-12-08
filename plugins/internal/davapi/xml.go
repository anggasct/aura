package davapi

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	nsDAV     = "DAV:"
	nsCalDAV  = "urn:ietf:params:xml:ns:caldav"
	nsCardDAV = "urn:ietf:params:xml:ns:carddav"

	maxXMLBytes          = 1 << 20
	maxXMLDepth          = 32
	maxMultistatusItems  = 200
	maxEmbeddedDataBytes = 256 << 10
)

type MultistatusResponse struct {
	Href                     string
	DisplayName              string
	ETag                     string
	IsCollection             bool
	IsCalendar               bool
	IsAddressBook            bool
	Components               []string
	CalendarData             string
	AddressData              string
	CurrentUserPrincipalHref string
	CalendarHomeHref         string
	AddressBookHomeHref      string
}

type propBag struct {
	displayName              string
	etag                     string
	isCollection             bool
	isCalendar               bool
	isAddressBook            bool
	components               []string
	calendarData             string
	addressData              string
	currentUserPrincipalHref string
	calendarHomeHref         string
	addressBookHomeHref      string
}

func isHTTP200Status(statusLine string) bool {
	fields := strings.Fields(statusLine)
	return len(fields) >= 2 && fields[1] == "200"
}

func ParseMultistatus(raw []byte) ([]MultistatusResponse, error) {
	if len(raw) == 0 || len(raw) > maxXMLBytes {
		return nil, googleapi.Fail(googleapi.CodeInvalidUpstreamResponse)
	}
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = true
	dec.Entity = map[string]string{}
	dec.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) {
		norm := strings.ToLower(strings.TrimSpace(charset))
		if norm == "utf-8" || norm == "utf8" || norm == "us-ascii" || norm == "ascii" {
			return input, nil
		}
		return nil, errors.New("unsupported xml charset")
	}

	var (
		results     []MultistatusResponse
		stack       []xml.Name
		inResponse  bool
		curResp     MultistatusResponse
		inPropstat  bool
		curProp     propBag
		curStatus   string
		captureText strings.Builder
		captureKind string
		inResType   bool
		inCompSet   bool
		hrefTarget  string
	)

	applyPropBag := func(dst *MultistatusResponse, src *propBag) {
		if src.displayName != "" {
			dst.DisplayName = src.displayName
		}
		if src.etag != "" {
			dst.ETag = src.etag
		}
		if src.isCollection {
			dst.IsCollection = true
		}
		if src.isCalendar {
			dst.IsCalendar = true
		}
		if src.isAddressBook {
			dst.IsAddressBook = true
		}
		for _, c := range src.components {
			if !slices.Contains(dst.Components, c) {
				dst.Components = append(dst.Components, c)
			}
		}
		if src.calendarData != "" {
			dst.CalendarData = src.calendarData
		}
		if src.addressData != "" {
			dst.AddressData = src.addressData
		}
		if src.currentUserPrincipalHref != "" {
			dst.CurrentUserPrincipalHref = src.currentUserPrincipalHref
		}
		if src.calendarHomeHref != "" {
			dst.CalendarHomeHref = src.calendarHomeHref
		}
		if src.addressBookHomeHref != "" {
			dst.AddressBookHomeHref = src.addressBookHomeHref
		}
	}

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, googleapi.Fail(googleapi.CodeInvalidUpstreamResponse)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, t.Name)
			if len(stack) > maxXMLDepth {
				return nil, googleapi.Fail(googleapi.CodeInvalidUpstreamResponse)
			}
			local := strings.ToLower(t.Name.Local)
			space := t.Name.Space
			switch {
			case space == nsDAV && local == "response" && !inResponse:
				if len(results) >= maxMultistatusItems {
					return nil, googleapi.Fail(googleapi.CodeResponseTooLarge)
				}
				inResponse = true
				curResp = MultistatusResponse{}
			case inResponse && !inPropstat && space == nsDAV && local == "href":
				captureKind = "resp_href"
				captureText.Reset()
			case inResponse && !inPropstat && space == nsDAV && local == "propstat":
				inPropstat = true
				curProp = propBag{}
				curStatus = ""
			case inPropstat && space == nsDAV && local == "status":
				captureKind = "status"
				captureText.Reset()
			case inPropstat && space == nsDAV && local == "displayname":
				captureKind = "displayname"
				captureText.Reset()
			case inPropstat && space == nsDAV && local == "getetag":
				captureKind = "getetag"
				captureText.Reset()
			case inPropstat && space == nsDAV && local == "resourcetype":
				inResType = true
			case inResType && space == nsDAV && local == "collection":
				curProp.isCollection = true
			case inResType && space == nsCalDAV && local == "calendar":
				curProp.isCalendar = true
			case inResType && space == nsCardDAV && local == "addressbook":
				curProp.isAddressBook = true
			case inPropstat && space == nsCalDAV && local == "supported-calendar-component-set":
				inCompSet = true
			case inCompSet && space == nsCalDAV && local == "comp":
				for _, attr := range t.Attr {
					if strings.EqualFold(attr.Name.Local, "name") {
						name := strings.ToUpper(strings.TrimSpace(attr.Value))
						if name != "" && !slices.Contains(curProp.components, name) {
							curProp.components = append(curProp.components, name)
						}
					}
				}
			case inPropstat && space == nsCalDAV && local == "calendar-data":
				captureKind = "calendar_data"
				captureText.Reset()
			case inPropstat && space == nsCardDAV && local == "address-data":
				captureKind = "address_data"
				captureText.Reset()
			case inPropstat && space == nsDAV && local == "current-user-principal":
				hrefTarget = "principal"
			case inPropstat && space == nsCalDAV && local == "calendar-home-set":
				hrefTarget = "cal_home"
			case inPropstat && space == nsCardDAV && local == "addressbook-home-set":
				hrefTarget = "card_home"
			case inPropstat && hrefTarget != "" && space == nsDAV && local == "href":
				captureKind = "nested_href"
				captureText.Reset()
			}
		case xml.CharData:
			if captureKind != "" {
				if captureKind == "calendar_data" || captureKind == "address_data" {
					if captureText.Len()+len(t) > maxEmbeddedDataBytes {
						return nil, googleapi.Fail(googleapi.CodeResponseTooLarge)
					}
				} else if captureText.Len()+len(t) > 4096 {
					return nil, googleapi.Fail(googleapi.CodeResponseTooLarge)
				}
				captureText.Write(t)
			}
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, googleapi.Fail(googleapi.CodeInvalidUpstreamResponse)
			}
			stack = stack[:len(stack)-1]
			local := strings.ToLower(t.Name.Local)
			space := t.Name.Space
			switch captureKind {
			case "resp_href":
				if space == nsDAV && local == "href" {
					curResp.Href = strings.TrimSpace(captureText.String())
					captureKind = ""
				}
			case "status":
				if space == nsDAV && local == "status" {
					curStatus = strings.TrimSpace(captureText.String())
					captureKind = ""
				}
			case "displayname":
				if space == nsDAV && local == "displayname" {
					curProp.displayName = strings.TrimSpace(captureText.String())
					captureKind = ""
				}
			case "getetag":
				if space == nsDAV && local == "getetag" {
					curProp.etag = strings.TrimSpace(captureText.String())
					captureKind = ""
				}
			case "calendar_data":
				if space == nsCalDAV && local == "calendar-data" {
					curProp.calendarData = captureText.String()
					captureKind = ""
				}
			case "address_data":
				if space == nsCardDAV && local == "address-data" {
					curProp.addressData = captureText.String()
					captureKind = ""
				}
			case "nested_href":
				if space == nsDAV && local == "href" {
					val := strings.TrimSpace(captureText.String())
					switch hrefTarget {
					case "principal":
						if curProp.currentUserPrincipalHref == "" {
							curProp.currentUserPrincipalHref = val
						}
					case "cal_home":
						if curProp.calendarHomeHref == "" {
							curProp.calendarHomeHref = val
						}
					case "card_home":
						if curProp.addressBookHomeHref == "" {
							curProp.addressBookHomeHref = val
						}
					}
					captureKind = ""
				}
			}
			switch {
			case inResType && space == nsDAV && local == "resourcetype":
				inResType = false
			case inCompSet && space == nsCalDAV && local == "supported-calendar-component-set":
				inCompSet = false
			case hrefTarget == "principal" && space == nsDAV && local == "current-user-principal":
				hrefTarget = ""
			case hrefTarget == "cal_home" && space == nsCalDAV && local == "calendar-home-set":
				hrefTarget = ""
			case hrefTarget == "card_home" && space == nsCardDAV && local == "addressbook-home-set":
				hrefTarget = ""
			case inPropstat && space == nsDAV && local == "propstat":
				if isHTTP200Status(curStatus) {
					applyPropBag(&curResp, &curProp)
				}
				inPropstat = false
			case inResponse && space == nsDAV && local == "response":
				if curResp.IsCalendar && len(curResp.Components) == 0 {
					curResp.Components = []string{"VEVENT", "VTODO"}
				}
				results = append(results, curResp)
				inResponse = false
			}
		}
	}
	return results, nil
}
