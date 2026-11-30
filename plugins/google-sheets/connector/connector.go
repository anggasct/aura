package connector

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const apiBase = "https://sheets.googleapis.com/v4/spreadsheets"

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
	case "get_spreadsheet":
		return s.getSpreadsheet(ctx, call, do)
	case "read_range":
		return s.readRange(ctx, call, do)
	case "create_spreadsheet":
		return s.createSpreadsheet(ctx, call, do)
	case "append_rows":
		return s.appendRows(ctx, call, do)
	case "update_range":
		return s.updateRange(ctx, call, do)
	case "clear_range":
		return s.clearRange(ctx, call, do)
	default:
		return nil, googleapi.Fail(googleapi.CodeUnknownTool)
	}
}
