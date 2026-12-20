package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

const wantTurnProtocol = `Turn rules:
- Before calling a tool, write one short status line of at most six words in the user's language that says what you are doing in plain words, without naming tools, arguments, or secrets.
- When you need a tool, call it in this same reply. Never end a reply by promising to do something later, such as "one moment, I will check"; either do it now or say what you could not do.
- If a tool returns the same error twice, do not call it again with the same approach: tell the user what you tried, why it failed, and what they can do next.
- Write every reply and status line in the language of the user's latest message.`

const wantTurnProtocolWithAskQuestion = wantTurnProtocol + "\n" + askQuestionTurnRule

func TestTurnProtocolIsAppendedLast(t *testing.T) {
	cases := []struct {
		name                 string
		instruction          string
		askQuestionAvailable bool
		want                 string
		wantSuffix           string
	}{
		{
			name:        "after the persona instructions without ask_question",
			instruction: "  Be helpful.\n",
			want:        "Be helpful.\n\n" + wantTurnProtocol,
			wantSuffix:  wantTurnProtocol,
		},
		{
			name:        "alone for empty instructions without ask_question",
			instruction: "   ",
			want:        wantTurnProtocol,
			wantSuffix:  wantTurnProtocol,
		},
		{
			name:                 "after the persona instructions with ask_question",
			instruction:          "  Be helpful.\n",
			askQuestionAvailable: true,
			want:                 "Be helpful.\n\n" + wantTurnProtocolWithAskQuestion,
			wantSuffix:           wantTurnProtocolWithAskQuestion,
		},
		{
			name:                 "alone for empty instructions with ask_question",
			instruction:          "   ",
			askQuestionAvailable: true,
			want:                 wantTurnProtocolWithAskQuestion,
			wantSuffix:           wantTurnProtocolWithAskQuestion,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := appendTurnProtocol(tc.instruction, tc.askQuestionAvailable)
			if got != tc.want {
				t.Fatalf("appendTurnProtocol(%q, %t) = %q, want %q", tc.instruction, tc.askQuestionAvailable, got, tc.want)
			}
			if n := strings.Count(got, "Turn rules:"); n != 1 {
				t.Errorf("turn rules appear %d times, want once", n)
			}
			if !strings.HasSuffix(got, tc.wantSuffix) {
				t.Errorf("turn rules are not last: %q", got)
			}
		})
	}
}

func TestTurnProtocolNamesNoTool(t *testing.T) {
	for _, tool := range []string{"read_file", "shell.exec", "web_fetch", "workflow_propose", "ask_question"} {
		if strings.Contains(turnProtocol, tool) {
			t.Errorf("turn protocol names the tool %s", tool)
		}
	}
}

func TestTurnProtocolDoesNotChangeTheFingerprint(t *testing.T) {
	definition := &auraagent.Definition{ID: "main", Instructions: "Be helpful.", Tools: []string{"read_file"}, ModelRoute: "default"}
	soul := sha256.Sum256([]byte(definition.Instructions))

	fingerprint := definition.Fingerprint()

	if fingerprint.SoulSHA256 != hex.EncodeToString(soul[:]) {
		t.Fatalf("soul digest = %s, want the digest of the persona instructions alone", fingerprint.SoulSHA256)
	}
	assembled := sha256.Sum256([]byte(appendTurnProtocol(definition.Instructions, false)))
	if fingerprint.SoulSHA256 == hex.EncodeToString(assembled[:]) {
		t.Fatal("soul digest covers the turn protocol")
	}
}

func TestAskQuestionTurnRuleGating(t *testing.T) {
	askTool, err := NewFunctionTool(askQuestionToolName, "ask clarifying questions", nil, func(context.Context, *CallMeta, map[string]any) (map[string]any, error) {
		return map[string]any{}, nil
	})
	if err != nil {
		t.Fatalf("NewFunctionTool(ask_question): %v", err)
	}
	readTool, err := NewFunctionTool("read_file", "read a file", nil, func(context.Context, *CallMeta, map[string]any) (map[string]any, error) {
		return map[string]any{}, nil
	})
	if err != nil {
		t.Fatalf("NewFunctionTool(read_file): %v", err)
	}

	cases := []struct {
		name        string
		tools       []Tool
		class       principal.Class
		origin      turn.Origin
		restriction *turn.ToolRestriction
		wantRule    bool
	}{
		{
			name:     "interactive owner on terminal with ask_question",
			tools:    []Tool{readTool, askTool},
			class:    principal.ClassOwner,
			origin:   turn.OriginTerminal,
			wantRule: true,
		},
		{
			name:     "interactive owner on http with ask_question",
			tools:    []Tool{readTool, askTool},
			class:    principal.ClassOwner,
			origin:   turn.OriginHTTP,
			wantRule: true,
		},
		{
			name:     "interactive owner on app with ask_question",
			tools:    []Tool{readTool, askTool},
			class:    principal.ClassOwner,
			origin:   turn.OriginApp,
			wantRule: true,
		},
		{
			name:     "interactive owner on telegram with ask_question",
			tools:    []Tool{readTool, askTool},
			class:    principal.ClassOwner,
			origin:   turn.Origin("telegram:main"),
			wantRule: true,
		},
		{
			name:     "interactive owner on discord with ask_question",
			tools:    []Tool{readTool, askTool},
			class:    principal.ClassOwner,
			origin:   turn.Origin("discord:main"),
			wantRule: true,
		},
		{
			name:     "interactive owner without ask_question tool",
			tools:    []Tool{readTool},
			class:    principal.ClassOwner,
			origin:   turn.OriginTerminal,
			wantRule: false,
		},
		{
			name:        "interactive owner with ask_question restricted out",
			tools:       []Tool{readTool, askTool},
			class:       principal.ClassOwner,
			origin:      turn.OriginTerminal,
			restriction: &turn.ToolRestriction{Allowed: []string{"read_file"}},
			wantRule:    false,
		},
		{
			name:     "unattended schedule turn omits ask_question rule",
			tools:    []Tool{readTool, askTool},
			class:    principal.ClassOwner,
			origin:   turn.OriginSchedule,
			wantRule: false,
		},
		{
			name:     "workflow turn omits ask_question rule",
			tools:    []Tool{readTool, askTool},
			class:    principal.ClassOwner,
			origin:   turn.OriginWorkflow,
			wantRule: false,
		},
		{
			name:     "child turn omits ask_question rule",
			tools:    []Tool{readTool, askTool},
			class:    principal.ClassOwner,
			origin:   turn.OriginChild,
			wantRule: false,
		},
		{
			name:     "proactive turn omits ask_question rule",
			tools:    []Tool{readTool, askTool},
			class:    principal.ClassOwner,
			origin:   turn.OriginProactive,
			wantRule: false,
		},
		{
			name:     "public principal omits ask_question rule",
			tools:    []Tool{readTool, askTool},
			class:    principal.ClassPublic,
			origin:   turn.OriginHTTP,
			wantRule: false,
		},
		{
			name:     "other principal omits ask_question rule",
			tools:    []Tool{readTool, askTool},
			class:    principal.ClassTrusted,
			origin:   turn.Origin("telegram:main"),
			wantRule: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, sessions, _ := newSessionTestDB(t)
			mustCreateSession(t, db, "session-1")

			model := &capturingModel{answer: "ok", tokens: 1}
			modelName, models := capturingModelSet(model)
			resolver := &stubResolver{definition: auraagent.Definition{
				ID:           auraagent.DefaultID,
				Name:         "aura",
				Instructions: "Be helpful.",
			}}
			executor, err := NewExecutor("aura", modelName, models, sessions, &fakeBroker{}, tc.tools, nil, WithAgentResolver(resolver, nil))
			if err != nil {
				t.Fatalf("NewExecutor: %v", err)
			}

			req := &turn.TurnRequest{
				TurnID:          "turn-1",
				SessionID:       "session-1",
				PrincipalID:     "user-1",
				PrincipalClass:  tc.class,
				Origin:          tc.origin,
				ToolRestriction: tc.restriction,
				Parts:           []runtimeingress.InputPart{{Text: "Help me choose."}},
			}
			drainTurn(t, executor, req)

			system := strings.Join(model.systems, "\n")
			hasRule := strings.Contains(system, askQuestionTurnRule)
			if hasRule != tc.wantRule {
				t.Fatalf("system instruction contains ask_question turn rule = %t, want %t\nsystem:\n%s", hasRule, tc.wantRule, system)
			}
		})
	}
}
