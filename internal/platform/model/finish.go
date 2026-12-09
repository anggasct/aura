package model

import "github.com/anggasct/aura/internal/platform/llm"

func anthropicFinishReason(reason string) llm.FinishReason {
	switch reason {
	case "":
		return ""
	case "max_tokens":
		return llm.FinishReasonMaxTokens
	case "refusal":
		return llm.FinishReasonSafety
	default:
		return llm.FinishReasonStop
	}
}

func openaiFinishReason(reason string) llm.FinishReason {
	switch reason {
	case "", "null":
		return ""
	case "length":
		return llm.FinishReasonMaxTokens
	case "content_filter":
		return llm.FinishReasonSafety
	default:
		return llm.FinishReasonStop
	}
}

func responsesFinishReason(status, incompleteReason string) llm.FinishReason {
	switch {
	case status == "incomplete" && incompleteReason == "max_output_tokens":
		return llm.FinishReasonMaxTokens
	case status == "incomplete" && incompleteReason == "content_filter":
		return llm.FinishReasonSafety
	case status == "completed":
		return llm.FinishReasonStop
	default:
		return ""
	}
}

func geminiFinishReason(reason string) llm.FinishReason {
	if reason == "" || reason == string(llm.FinishReasonUnspecified) {
		return ""
	}
	return llm.FinishReason(reason)
}
