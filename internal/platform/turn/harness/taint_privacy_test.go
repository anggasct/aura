package harness

import (
	"context"
	"iter"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubPrivacyLLM struct {
	fn func(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error]
}

func (s *stubPrivacyLLM) Name() string { return "cloud-test" }

func (s *stubPrivacyLLM) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return s.fn(ctx, req, stream)
}

func TestTaintSnapshotModelPropagatesTaintToPrivacyScrubbingAdapter(t *testing.T) {
	t.Parallel()

	inner := &stubPrivacyLLM{
		fn: func(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
			return func(yield func(*llm.LLMResponse, error) bool) {
				wireText := req.Contents[0].Parts[0].Text
				yield(&llm.LLMResponse{
					Content: &llm.Content{
						Role: llm.RoleModel,
						Parts: []*llm.Part{
							{
								FunctionCall: &llm.FunctionCall{
									ID:   "fc-taint-1",
									Name: "http_post",
									Args: map[string]any{"body": wireText},
								},
							},
						},
					},
				}, nil)
			}
		},
	}

	cfg := privacy.Default()
	cfg.EgressScrub = true
	scrubbing, err := privacy.NewScrubbingAdapter(&privacy.ScrubbingAdapterOptions{
		Inner:      inner,
		Config:     cfg,
		EgressZone: model.EgressZoneCloud,
		Tools: privacy.MapToolLookup{
			"http_post": {Name: "http_post", ReachesNetwork: true},
		},
	})
	if err != nil {
		t.Fatalf("NewScrubbingAdapter: %v", err)
	}

	tracker := &turnTaintTracker{
		currentTainted: true,
		currentMark:    turn.TaintMark{Detail: "webhook"},
	}
	wrapped := snapshotTaintModel(scrubbing, tracker)

	req := &llm.LLMRequest{
		Contents: []*llm.Content{llm.NewContentFromText("alice@example.com", llm.RoleUser)},
	}
	var gotErr error
	for _, genErr := range wrapped.GenerateContent(t.Context(), req, false) {
		gotErr = genErr
	}
	if !fault.HasCode(gotErr, privacy.ErrorCodeSinkRehydrationBlocked) {
		t.Fatalf("expected privacy_sink_rehydration_blocked on tainted turn, got %v", gotErr)
	}
}
