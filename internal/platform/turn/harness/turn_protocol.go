package harness

import "strings"

const (
	turnProtocol = `Turn rules:
- Before calling a tool, write one short status line of at most six words in the user's language that says what you are doing in plain words, without naming tools, arguments, or secrets.
- When you need a tool, call it in this same reply. Never end a reply by promising to do something later, such as "one moment, I will check"; either do it now or say what you could not do.
- If a tool returns the same error twice, do not call it again with the same approach: tell the user what you tried, why it failed, and what they can do next.
- Write every reply and status line in the language of the user's latest message.`

	askQuestionTurnRule = `- When you need the user to choose between concrete options or clarify ambiguous requirements, call ask_question with structured choices instead of writing a plain-text A/B/C list in chat. Never use ask_question to request permission for risky tool calls.`
)

func renderTurnProtocol(askQuestionAvailable bool) string {
	if !askQuestionAvailable {
		return turnProtocol
	}
	return turnProtocol + "\n" + askQuestionTurnRule
}

func appendTurnProtocol(instruction string, askQuestionAvailable bool) string {
	protocol := renderTurnProtocol(askQuestionAvailable)
	trimmed := strings.TrimSpace(instruction)
	if trimmed == "" {
		return protocol
	}
	return trimmed + "\n\n" + protocol
}
