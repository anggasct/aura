package connector

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const apiBase = "https://tasks.googleapis.com/tasks/v1"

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
	case "list_task_lists":
		return s.listTaskLists(ctx, call, do)
	case "list_tasks":
		return s.listTasks(ctx, call, do)
	case "get_task":
		return s.getTask(ctx, call, do)
	case "create_task":
		return s.createTask(ctx, call, do)
	case "update_task":
		return s.updateTask(ctx, call, do)
	case "complete_task":
		return s.completeTask(ctx, call, do)
	case "move_task":
		return s.moveTask(ctx, call, do)
	case "delete_task":
		return s.deleteTask(ctx, call, do)
	default:
		return nil, googleapi.Fail(googleapi.CodeUnknownTool)
	}
}
