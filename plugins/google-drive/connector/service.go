package connector

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const apiBase = "https://www.googleapis.com/drive/v3"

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
	case "search_files":
		return s.searchFiles(ctx, call, do)
	case "get_file_metadata":
		return s.getFileMetadata(ctx, call, do)
	case "read_text_file":
		return s.readTextFile(ctx, call, do)
	case "create_folder":
		return s.createFolder(ctx, call, do)
	case "move_rename":
		return s.moveRename(ctx, call, do)
	default:
		return nil, googleapi.Fail(googleapi.CodeUnknownTool)
	}
}
