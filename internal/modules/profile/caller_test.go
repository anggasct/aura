package profile

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
)

func TestResolveProducerResolvesProviderPresets(t *testing.T) {
	t.Parallel()

	routes := model.Routes{
		"auxiliary": {Candidates: []string{"aux"}},
	}

	cases := []struct {
		name         string
		models       model.Config
		wantProducer ModelProducer
		wantErrCode  ErrorCode
	}{
		{
			name: "configured provider preset",
			models: model.Config{
				Providers: map[string]model.ProviderPreset{
					"router9": {
						Protocol:        model.ProtocolOpenAIChatCompat,
						BaseURL:         "https://router9.example/v1",
						AuthScheme:      model.ProviderAuthBearer,
						SessionBehavior: model.ProviderSessionNone,
					},
				},
				Definitions: map[string]model.Definition{
					"aux": {
						Provider: "router9",
						Model:    "gpt-4o-mini",
					},
				},
			},
			wantProducer: ModelProducer{
				Provider: model.ProtocolOpenAIChatCompat,
				Model:    "gpt-4o-mini",
			},
		},
		{
			name: "builtin provider preset",
			models: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Provider: "openai",
						Model:    "gpt-4o-mini",
					},
				},
			},
			wantProducer: ModelProducer{
				Provider: model.ProtocolOpenAIResponses,
				Model:    "gpt-4o-mini",
			},
		},
		{
			name: "custom inline provider",
			models: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Custom: &model.CustomProvider{
							Protocol:        model.ProtocolAnthropicMessages,
							BaseURL:         "https://custom.example",
							AuthScheme:      model.ProviderAuthBearer,
							SessionBehavior: model.ProviderSessionNone,
						},
						Model: "claude-haiku",
					},
				},
			},
			wantProducer: ModelProducer{
				Provider: model.ProtocolAnthropicMessages,
				Model:    "claude-haiku",
			},
		},
		{
			name: "direct protocol",
			models: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Protocol: model.ProtocolGeminiNative,
						Model:    "gemini-2.5-flash",
					},
				},
			},
			wantProducer: ModelProducer{
				Provider: model.ProtocolGeminiNative,
				Model:    "gemini-2.5-flash",
			},
		},
		{
			name: "unknown provider preset rejected",
			models: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Provider: "missing-provider",
						Model:    "gpt-4o-mini",
					},
				},
			},
			wantErrCode: ErrorCodeProfileUnavailable,
		},
		{
			name: "invalid custom provider rejected",
			models: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Custom: &model.CustomProvider{
							Protocol:        "unsupported",
							BaseURL:         "https://custom.example",
							AuthScheme:      model.ProviderAuthBearer,
							SessionBehavior: model.ProviderSessionNone,
						},
						Model: "claude-haiku",
					},
				},
			},
			wantErrCode: ErrorCodeProfileUnavailable,
		},
		{
			name: "empty protocol rejected",
			models: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Model: "gpt-4o-mini",
					},
				},
			},
			wantErrCode: ErrorCodeProfileUnavailable,
		},
		{
			name: "empty model rejected",
			models: model.Config{
				Definitions: map[string]model.Definition{
					"aux": {
						Provider: "openai",
						Model:    "   ",
					},
				},
			},
			wantErrCode: ErrorCodeProfileUnavailable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ResolveProducer(tc.models, routes)
			if tc.wantErrCode != "" {
				if err == nil {
					t.Fatalf("ResolveProducer() = %+v, want error %s", got, tc.wantErrCode)
				}
				if !fault.HasCode(err, tc.wantErrCode) {
					t.Fatalf("ResolveProducer() error = %v, want code %s", err, tc.wantErrCode)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveProducer() unexpected error: %v", err)
			}
			if got != tc.wantProducer {
				t.Fatalf("ResolveProducer() = %+v, want %+v", got, tc.wantProducer)
			}
		})
	}
}
