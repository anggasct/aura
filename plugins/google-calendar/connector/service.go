package connector

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const apiBase = "https://www.googleapis.com/calendar/v3"

type Service struct{}

func New() *Service {
	return &Service{}
}

func (s *Service) Tools() []wire.Tool {
	return slices.Clone(toolDefinitions)
}

func (s *Service) Invoke(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	if call == nil {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	switch call.Tool {
	case "list_calendars":
		return s.listCalendars(ctx, call, do)
	case "list_events":
		return s.listEvents(ctx, call, do)
	case "get_event":
		return s.getEvent(ctx, call, do)
	case "freebusy":
		return s.freeBusy(ctx, call, do)
	case "create_event":
		return s.createEvent(ctx, call, do)
	case "update_event":
		return s.updateEvent(ctx, call, do)
	case "delete_event":
		return s.deleteEvent(ctx, call, do)
	case "respond_event":
		return s.respondEvent(ctx, call, do)
	default:
		return nil, googleapi.Fail(googleapi.CodeUnknownTool)
	}
}
