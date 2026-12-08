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
	case "list_calendars":
		return s.listCalendars(ctx, call, do)
	case "list_events":
		return s.listEvents(ctx, call, do)
	case "get_event":
		return s.getEvent(ctx, call, do)
	case "list_tasks":
		return s.listTasks(ctx, call, do)
	case "get_task":
		return s.getTask(ctx, call, do)
	case "create_event":
		return s.createEvent(ctx, call, do)
	case "update_event":
		return s.updateEvent(ctx, call, do)
	case "delete_event":
		return s.deleteEvent(ctx, call, do)
	case "create_task":
		return s.createTask(ctx, call, do)
	case "update_task":
		return s.updateTask(ctx, call, do)
	case "complete_task":
		return s.completeTask(ctx, call, do)
	case "delete_task":
		return s.deleteTask(ctx, call, do)
	default:
		return nil, googleapi.Fail(googleapi.CodeUnknownTool)
	}
}
