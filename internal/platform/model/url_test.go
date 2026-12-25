package model

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeBaseURLAndEndpointURL(t *testing.T) {
	t.Parallel()

	presets := BuiltinProviders()
	presetCases := []struct {
		provider string
		leaf     string
		wantBase string
		wantURL  string
	}{
		{"openai", "/responses", "https://api.openai.com/v1", "https://api.openai.com/v1/responses"},
		{"anthropic", "/messages", "https://api.anthropic.com/v1", "https://api.anthropic.com/v1/messages"},
		{"gemini", "/models/gemini-2.5-pro:generateContent", "https://generativelanguage.googleapis.com/v1beta", "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-pro:generateContent"},
		{"openrouter", "/chat/completions", "https://openrouter.ai/api/v1", "https://openrouter.ai/api/v1/chat/completions"},
		{"opencode-go", "/responses", "https://opencode.ai/zen/go/v1", "https://opencode.ai/zen/go/v1/responses"},
	}
	for _, tc := range presetCases {
		t.Run("preset_"+tc.provider, func(t *testing.T) {
			t.Parallel()
			preset, ok := presets[tc.provider]
			if !ok {
				t.Fatalf("missing builtin preset %q", tc.provider)
			}
			if preset.BaseURL != tc.wantBase {
				t.Fatalf("preset[%q].BaseURL = %q, want %q", tc.provider, preset.BaseURL, tc.wantBase)
			}
			gotBase := NormalizeBaseURL(preset.Protocol, preset.BaseURL)
			if gotBase != tc.wantBase {
				t.Fatalf("NormalizeBaseURL = %q, want %q", gotBase, tc.wantBase)
			}
			gotURL := EndpointURL(gotBase, tc.leaf)
			if gotURL != tc.wantURL {
				t.Fatalf("EndpointURL = %q, want %q", gotURL, tc.wantURL)
			}
		})
	}

	cases := []struct {
		name     string
		protocol string
		input    string
		leaf     string
		wantBase string
		wantURL  string
	}{
		{
			name:     "bare host openai_chat_compat",
			protocol: ProtocolOpenAIChatCompat,
			input:    "https://api.openai.com",
			leaf:     "/chat/completions",
			wantBase: "https://api.openai.com/v1",
			wantURL:  "https://api.openai.com/v1/chat/completions",
		},
		{
			name:     "bare host openai_responses",
			protocol: ProtocolOpenAIResponses,
			input:    "https://api.openai.com",
			leaf:     "/responses",
			wantBase: "https://api.openai.com/v1",
			wantURL:  "https://api.openai.com/v1/responses",
		},
		{
			name:     "bare host anthropic_messages",
			protocol: ProtocolAnthropicMessages,
			input:    "https://api.anthropic.com",
			leaf:     "/messages",
			wantBase: "https://api.anthropic.com/v1",
			wantURL:  "https://api.anthropic.com/v1/messages",
		},
		{
			name:     "bare host gemini_native",
			protocol: ProtocolGeminiNative,
			input:    "https://generativelanguage.googleapis.com",
			leaf:     "/models/gemini-2.5-pro:generateContent",
			wantBase: "https://generativelanguage.googleapis.com/v1beta",
			wantURL:  "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-pro:generateContent",
		},
		{
			name:     "bare host gemini_imagen",
			protocol: ProtocolGeminiImagen,
			input:    "https://generativelanguage.googleapis.com",
			leaf:     "/models/imagen-3.0-generate-002:predict",
			wantBase: "https://generativelanguage.googleapis.com/v1beta",
			wantURL:  "https://generativelanguage.googleapis.com/v1beta/models/imagen-3.0-generate-002:predict",
		},
		{
			name:     "bare host openai_images",
			protocol: ProtocolOpenAIImages,
			input:    "https://api.openai.com",
			leaf:     "/images/generations",
			wantBase: "https://api.openai.com/v1",
			wantURL:  "https://api.openai.com/v1/images/generations",
		},
		{
			name:     "bare host comfyui",
			protocol: ProtocolComfyUI,
			input:    "http://127.0.0.1:8188",
			leaf:     "/prompt",
			wantBase: "http://127.0.0.1:8188",
			wantURL:  "http://127.0.0.1:8188/prompt",
		},
		{
			name:     "v1 path no doubling",
			protocol: ProtocolOpenAIChatCompat,
			input:    "https://api.openai.com/v1",
			leaf:     "/chat/completions",
			wantBase: "https://api.openai.com/v1",
			wantURL:  "https://api.openai.com/v1/chat/completions",
		},
		{
			name:     "trailing slash and spaces",
			protocol: ProtocolOpenAIChatCompat,
			input:    "  https://api.openai.com/v1/  ",
			leaf:     "/chat/completions",
			wantBase: "https://api.openai.com/v1",
			wantURL:  "https://api.openai.com/v1/chat/completions",
		},
		{
			name:     "pasted endpoint with version",
			protocol: ProtocolOpenAIChatCompat,
			input:    "https://api.openai.com/v1/chat/completions",
			leaf:     "/chat/completions",
			wantBase: "https://api.openai.com/v1",
			wantURL:  "https://api.openai.com/v1/chat/completions",
		},
		{
			name:     "pasted endpoint without version preserves prefix",
			protocol: ProtocolOpenAIChatCompat,
			input:    "https://proxy.example.com/inference/chat/completions",
			leaf:     "/chat/completions",
			wantBase: "https://proxy.example.com/inference",
			wantURL:  "https://proxy.example.com/inference/chat/completions",
		},
		{
			name:     "pasted endpoint on bare host appends default version",
			protocol: ProtocolOpenAIChatCompat,
			input:    "https://api.openai.com/chat/completions",
			leaf:     "/chat/completions",
			wantBase: "https://api.openai.com/v1",
			wantURL:  "https://api.openai.com/v1/chat/completions",
		},
		{
			name:     "pasted gemini stream endpoint with query",
			protocol: ProtocolGeminiNative,
			input:    "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse",
			leaf:     "/models/gemini-2.5-pro:generateContent",
			wantBase: "https://generativelanguage.googleapis.com/v1beta",
			wantURL:  "https://generativelanguage.googleapis.com/v1beta/models/gemini-2.5-pro:generateContent",
		},
		{
			name:     "custom versioned path api paas v4",
			protocol: ProtocolOpenAIChatCompat,
			input:    "https://open.bigmodel.cn/api/paas/v4",
			leaf:     "/chat/completions",
			wantBase: "https://open.bigmodel.cn/api/paas/v4",
			wantURL:  "https://open.bigmodel.cn/api/paas/v4/chat/completions",
		},
		{
			name:     "gemini openai compat path v1beta openai",
			protocol: ProtocolOpenAIChatCompat,
			input:    "https://generativelanguage.googleapis.com/v1beta/openai",
			leaf:     "/chat/completions",
			wantBase: "https://generativelanguage.googleapis.com/v1beta/openai",
			wantURL:  "https://generativelanguage.googleapis.com/v1beta/openai/chat/completions",
		},
		{
			name:     "opencode preset path",
			protocol: ProtocolOpenAIResponses,
			input:    "https://opencode.ai/zen/go/v1",
			leaf:     "/responses",
			wantBase: "https://opencode.ai/zen/go/v1",
			wantURL:  "https://opencode.ai/zen/go/v1/responses",
		},
		{
			name:     "unix socket preserves path",
			protocol: ProtocolOpenAIChatCompat,
			input:    "unix:///var/run/ollama.sock",
			leaf:     "",
			wantBase: "unix:///var/run/ollama.sock",
			wantURL:  "unix:///var/run/ollama.sock",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotBase := NormalizeBaseURL(tc.protocol, tc.input)
			if gotBase != tc.wantBase {
				t.Fatalf("NormalizeBaseURL(%q, %q) = %q, want %q", tc.protocol, tc.input, gotBase, tc.wantBase)
			}
			if tc.leaf != "" {
				gotURL := EndpointURL(gotBase, tc.leaf)
				if gotURL != tc.wantURL {
					t.Fatalf("EndpointURL(%q, %q) = %q, want %q", gotBase, tc.leaf, gotURL, tc.wantURL)
				}
			}
		})
	}

	if got := UnixBaseURL(ProtocolOpenAIChatCompat); got != "http://localhost/v1" {
		t.Fatalf("UnixBaseURL(openai_chat_compat) = %q, want http://localhost/v1", got)
	}
	if got := EndpointURL(UnixBaseURL(ProtocolOpenAIChatCompat), "/chat/completions"); got != "http://localhost/v1/chat/completions" {
		t.Fatalf("unix endpoint = %q, want http://localhost/v1/chat/completions", got)
	}
	if got := OriginURL("http://127.0.0.1:11434/v1"); got != "http://127.0.0.1:11434" {
		t.Fatalf("OriginURL = %q, want http://127.0.0.1:11434", got)
	}
}

func TestClientPresetCopiesIncludeCompleteVersionedURLs(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..")
	files := []string{
		filepath.Join(root, "web", "workspace", "src", "features", "auth", "SetupWizard.tsx"),
		filepath.Join(root, "web", "workspace", "src", "features", "settings", "ModelsScreen.tsx"),
		filepath.Join(root, "web", "workspace", "src", "platform", "probeDigest.ts"),
		filepath.Join(root, "clients", "mobile", "composeApp", "src", "commonMain", "kotlin", "dev", "aura", "mobile", "ui", "state", "ConfigControlState.kt"),
		filepath.Join(root, "clients", "mobile", "composeApp", "src", "commonMain", "kotlin", "dev", "aura", "mobile", "domain", "ConfigControlCoordinator.kt"),
	}
	required := []string{
		"https://api.anthropic.com/v1",
		"https://generativelanguage.googleapis.com/v1beta",
		"https://opencode.ai/zen/go/v1",
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", f, err)
		}
		text := string(raw)
		for _, want := range required {
			if !strings.Contains(text, want) {
				t.Errorf("%s missing complete preset base URL %q", f, want)
			}
		}
	}
}
