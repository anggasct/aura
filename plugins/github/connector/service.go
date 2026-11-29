package connector

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
)

type Service struct{}

func New() *Service {
	return &Service{}
}

func (s *Service) Invoke(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	if call == nil || do == nil {
		return nil, fail(CodeInvalidArgument)
	}
	api := &client{do: do}
	switch call.Tool {
	case toolListPRs:
		return listPRs(ctx, api, call.Arguments)
	case toolGetPR:
		return getPR(ctx, api, call.Arguments)
	case toolGetPRDiff:
		return getPRDiff(ctx, api, call.Arguments)
	case toolListPRFiles:
		return listPRFiles(ctx, api, call.Arguments)
	case toolListPRReviews:
		return listPRReviews(ctx, api, call.Arguments)
	case toolListIssues:
		return listIssues(ctx, api, call.Arguments)
	case toolGetIssue:
		return getIssue(ctx, api, call.Arguments)
	case toolGetCIStatus:
		return getCIStatus(ctx, api, call.Arguments)
	case toolCreatePR:
		return createPR(ctx, api, call)
	case toolComment:
		return comment(ctx, api, call)
	case toolMerge:
		return mergePR(ctx, api, call)
	default:
		return nil, fail(CodeUnknownTool)
	}
}

func marshalOutput(value any) (json.RawMessage, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, fail(CodeUpstream)
	}
	return bytes.TrimSpace(out.Bytes()), nil
}
