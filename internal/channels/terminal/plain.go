package terminal

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/logging"
	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	maxRenderBytes     = 1 << 20
	maxDiagnosticLines = 1024
)

type messageRenderEvent struct {
	Content *struct {
		Role  string `json:"role"`
		Parts []struct {
			Text         *string `json:"text"`
			FunctionCall *struct {
				Name string `json:"name"`
			} `json:"functionCall"`
			FunctionResponse *struct {
				Name string `json:"name"`
			} `json:"functionResponse"`
		} `json:"parts"`
	} `json:"content"`
	Actions *struct {
		TransferToAgent string `json:"transferToAgent"`
		Escalate        bool   `json:"escalate"`
	} `json:"actions"`
	LongRunningToolIDs []string `json:"longRunningToolIds"`
	Partial            bool     `json:"partial"`
}

func decodeMessageEvent(payload json.RawMessage) (*messageRenderEvent, bool) {
	if len(payload) == 0 || len(payload) > 4*maxRenderBytes {
		return nil, false
	}
	var event messageRenderEvent
	if err := json.Unmarshal(payload, &event); err != nil {
		return nil, false
	}
	return &event, true
}

func messageEventText(event *messageRenderEvent) (text []byte, present, emptyAssistant bool) {
	if event == nil || event.Content == nil || event.Content.Role == "user" {
		return nil, false, false
	}
	hasToolPart := false
	for _, part := range event.Content.Parts {
		if part.Text != nil {
			text = appendLimited(text, []byte(*part.Text))
			present = true
		}
		if part.FunctionCall != nil || part.FunctionResponse != nil {
			hasToolPart = true
		}
	}
	emptyAssistant = !present && !hasToolPart && len(event.Content.Parts) == 0
	return text, present, emptyAssistant
}

type PlainRenderer struct{}

func (PlainRenderer) RenderTurn(stream []Event) (assistant string, diagnostics []string, terminal bool) {
	var buf []byte
	var finalSet bool
	for _, ev := range stream {
		switch ev.Kind {
		case "turn.completed":
			terminal = true
		case "turn.cancelled":
			terminal = true
			diagnostics = appendDiagnostic(diagnostics, "turn cancelled")
		case "turn.failed":
			terminal = true
			diagnostics = appendDiagnostic(diagnostics, failedTurnMessage(ev.Payload))
		case "model.delta":
			if !finalSet {
				buf = appendLimited(buf, decodeDelta(ev.Payload))
			}
		case "message.completed":
			finalSet = true
			buf = appendLimited(nil, decodeDelta(ev.Payload))
		case "turn.message":
			var norm struct {
				Text          string   `json:"text"`
				Role          string   `json:"role"`
				Partial       bool     `json:"partial"`
				Empty         bool     `json:"empty"`
				ToolCalls     []string `json:"toolCalls"`
				ToolResponses []string `json:"toolResponses"`
				LongRunning   int      `json:"longRunning"`
				Transfer      string   `json:"transfer"`
				Escalate      bool     `json:"escalate"`
			}
			if err := json.Unmarshal(ev.Payload, &norm); err == nil && (norm.Text != "" || norm.Role != "" || norm.Empty || len(norm.ToolCalls) > 0 || len(norm.ToolResponses) > 0 || norm.LongRunning > 0 || norm.Transfer != "" || norm.Escalate) {
				if norm.Text != "" {
					if norm.Partial {
						if !finalSet {
							buf = appendLimited(buf, []byte(norm.Text))
						}
					} else {
						buf = appendLimited(nil, []byte(norm.Text))
						finalSet = true
					}
				}
				if norm.Transfer != "" {
					diagnostics = appendDiagnostic(diagnostics, "agent transfer requested: "+norm.Transfer)
				}
				if norm.Escalate {
					diagnostics = appendDiagnostic(diagnostics, "agent escalation requested")
				}
				if norm.Empty && !norm.Partial {
					buf = nil
					finalSet = true
				}
				for _, name := range norm.ToolCalls {
					diagnostics = appendDiagnostic(diagnostics, "tool requested: "+name)
				}
				for _, name := range norm.ToolResponses {
					diagnostics = appendDiagnostic(diagnostics, "tool completed: "+name)
				}
				if norm.LongRunning > 0 {
					diagnostics = appendDiagnostic(diagnostics, "long-running tool active")
				}
				continue
			}
			msg, ok := decodeMessageEvent(ev.Payload)
			if !ok {
				continue
			}
			text, present, emptyAssistant := messageEventText(msg)
			if present {
				if msg.Partial {
					if !finalSet {
						buf = appendLimited(buf, text)
					}
				} else {
					buf = appendLimited(nil, text)
					finalSet = true
				}
			} else if emptyAssistant && !msg.Partial {
				buf = nil
				finalSet = true
			}
		case "tool.started":
			diagnostics = appendDiagnostic(diagnostics, "tool started: "+sanitizeText(ev.Author))
		case "tool.completed":
			diagnostics = appendDiagnostic(diagnostics, "tool completed: "+sanitizeText(ev.Author))
		case "approval.required":
			diagnostics = appendDiagnostic(diagnostics, "approval required but denied in plain mode")
		}
	}
	return sanitizeText(string(buf)), diagnostics, terminal
}

func SanitizeText(text string) string {
	return sanitizeText(text)
}

func decodeDelta(payload json.RawMessage) []byte {
	if len(payload) == 0 || len(payload) > 4*maxRenderBytes {
		return nil
	}
	var content struct {
		Content *struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
	}
	if err := json.Unmarshal(payload, &content); err == nil && content.Content != nil {
		var out []byte
		for _, p := range content.Content.Parts {
			out = appendLimited(out, []byte(p.Text))
		}
		return out
	}
	var plain struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(payload, &plain); err == nil {
		return []byte(plain.Text)
	}
	return nil
}

func appendDiagnostic(diagnostics []string, text string) []string {
	if len(diagnostics) >= maxDiagnosticLines {
		return diagnostics
	}
	return append(diagnostics, limitText(sanitizeText(text)))
}

func appendLimited(dst, src []byte) []byte {
	if len(dst) >= maxRenderBytes {
		return dst[:maxRenderBytes]
	}
	remaining := maxRenderBytes - len(dst)
	if len(src) > remaining {
		src = src[:remaining]
	}
	return append(dst, src...)
}

func limitText(text string) string {
	if len(text) <= maxRenderBytes {
		return text
	}
	cut := maxRenderBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

func sanitizeText(text string) string {
	return logging.SanitizeText(text)
}

func failedTurnMessage(payload json.RawMessage) string {
	if len(payload) == 0 || len(payload) > 4*maxRenderBytes {
		return "turn failed"
	}
	var body struct {
		Code        string `json:"code"`
		Reason      string `json:"reason"`
		LimitMicros int64  `json:"limit_micros"`
		Provider    string `json:"provider"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		return "turn failed"
	}
	if (body.Code == "budget_exhausted" || body.Code == "scope_budget_exhausted") && body.Reason != "" {
		if msg := usage.FormatBudgetRefusalText(usage.RefusalReason(body.Reason), body.LimitMicros, body.Provider); msg != "" {
			return msg
		}
	}
	return "turn failed"
}
