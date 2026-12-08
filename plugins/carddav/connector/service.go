package connector

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/davapi"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

type Service struct {
	baseURL *url.URL
	now     func() time.Time
}

func New(rawBaseURL string) (*Service, error) {
	parsed, err := davapi.ParseBaseURL(rawBaseURL)
	if err != nil {
		return nil, err
	}
	return &Service{baseURL: parsed, now: time.Now}, nil
}

func (s *Service) Tools() []wire.Tool {
	return slices.Clone(toolDefinitions)
}

func (s *Service) Invoke(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	if call == nil {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	switch call.Tool {
	case "list_addressbooks":
		return s.listAddressBooks(ctx, call, do)
	case "search_contacts":
		return s.searchContacts(ctx, call, do)
	case "list_contacts":
		return s.listContacts(ctx, call, do)
	case "get_contact":
		return s.getContact(ctx, call, do)
	case "create_contact":
		return s.createContact(ctx, call, do)
	case "update_contact":
		return s.updateContact(ctx, call, do)
	case "delete_contact":
		return s.deleteContact(ctx, call, do)
	default:
		return nil, googleapi.Fail(googleapi.CodeUnknownTool)
	}
}
