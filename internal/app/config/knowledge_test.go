package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
)

func personaKnowledgeConfig(fields string) string {
	return "version: 1\nagents:\n  definitions:\n    - id: lobby\n      description: Front desk\n      instructions: Help visitors.\n      audience: public\n" + fields
}

func TestLoad_PersonaKnowledgeLists(t *testing.T) {
	path := writeDiscordConfig(t, personaKnowledgeConfig(`      knowledge: [support, hr-docs, faq]
      principal_knowledge: [support, faq]
      public_knowledge: [faq]
`))
	result, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	definition := result.Config.Agents.Definitions[0]
	if !slices.Equal(definition.Knowledge, []string{"support", "hr-docs", "faq"}) ||
		!slices.Equal(definition.PrincipalKnowledge, []string{"support", "faq"}) ||
		!slices.Equal(definition.PublicKnowledge, []string{"faq"}) {
		t.Fatalf("lists = %v %v %v", definition.Knowledge, definition.PrincipalKnowledge, definition.PublicKnowledge)
	}
}

func TestLoad_PersonaKnowledgeRejectsInvalidLists(t *testing.T) {
	tooMany := make([]string, 0, auraagent.MaxPersonaCollections+1)
	for i := range auraagent.MaxPersonaCollections + 1 {
		tooMany = append(tooMany, fmt.Sprintf("col-%02d", i))
	}
	tests := map[string]struct {
		fields string
		detail string
	}{
		"uppercase id":          {fields: "      knowledge: [Support]\n", detail: "knowledge: persona_invalid: entries must match"},
		"short id":              {fields: "      knowledge: [a]\n", detail: "knowledge: persona_invalid: entries must match"},
		"leading digit":         {fields: "      knowledge: [1abc]\n", detail: "knowledge: persona_invalid: entries must match"},
		"space":                 {fields: "      knowledge: [\"a b\"]\n", detail: "knowledge: persona_invalid: entries must match"},
		"duplicate":             {fields: "      knowledge: [support, support]\n", detail: "knowledge: persona_invalid: must not list a collection twice"},
		"too many":              {fields: "      knowledge: [" + strings.Join(tooMany, ", ") + "]\n", detail: "at most 32"},
		"public outside":        {fields: "      knowledge: [support]\n      public_knowledge: [faq]\n", detail: "public_knowledge: persona_invalid: lists \"faq\""},
		"principal outside":     {fields: "      principal_knowledge: [faq]\n", detail: "principal_knowledge: persona_invalid: lists \"faq\""},
		"public duplicate":      {fields: "      knowledge: [faq]\n      public_knowledge: [faq, faq]\n", detail: "public_knowledge: persona_invalid: must not list"},
		"not a list":            {fields: "      knowledge: support\n", detail: "agents.definitions[0].knowledge (line 8, column 18): config_invalid: source data must be an array or slice, got string"},
		"non string entry":      {fields: "      knowledge: [1]\n", detail: "agents.definitions[0].knowledge[0] (line 8, column 19): config_invalid: expected type 'string', got unconvertible type 'int'"},
		"principal bad pattern": {fields: "      knowledge: [faq]\n      principal_knowledge: [FAQ]\n", detail: "principal_knowledge: persona_invalid: entries must match"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Load(writeDiscordConfig(t, personaKnowledgeConfig(test.fields)))
			if err == nil || !strings.Contains(problemText(err, test.detail), test.detail) {
				t.Fatalf("error = %v, want detail %q", err, test.detail)
			}
		})
	}
}

func TestLoad_PersonaKnowledgeRejectsSinksInTheMatchingClassList(t *testing.T) {
	tests := map[string]struct {
		fields string
		detail string
	}{
		"web_fetch for the public":      {fields: "      knowledge: [faq]\n      public_knowledge: [faq]\n      public_tools: [web_fetch]\n", detail: "public_tools: persona_invalid: lists \"web_fetch\""},
		"web_search for the public":     {fields: "      knowledge: [faq]\n      public_knowledge: [faq]\n      public_tools: [kb_search, web_search]\n", detail: "public_tools: persona_invalid: lists \"web_search\""},
		"workflow_start for the public": {fields: "      knowledge: [faq]\n      public_knowledge: [faq]\n      public_tools: [workflow_start]\n", detail: "public_tools: persona_invalid: lists \"workflow_start\""},
		"email_send for the public":     {fields: "      knowledge: [faq]\n      public_knowledge: [faq]\n      public_tools: [email_send]\n", detail: "public_tools: persona_invalid: lists \"email_send\", which sends data out"},
		"exec for the public":           {fields: "      knowledge: [faq]\n      public_knowledge: [faq]\n      public_tools: [exec]\n", detail: "public_tools: persona_invalid: lists \"exec\", which sends data out"},
		"mcp server for the public":     {fields: "      knowledge: [faq]\n      public_knowledge: [faq]\n      public_tools: [mcp_docs]\n", detail: "public_tools: persona_invalid: lists \"mcp_docs\", which sends data out"},
		"plugin for the public":         {fields: "      knowledge: [faq]\n      public_knowledge: [faq]\n      public_tools: [plugin_weather]\n", detail: "public_tools: persona_invalid: lists \"plugin_weather\", which sends data out"},
		"workflow_start for trusted":    {fields: "      knowledge: [faq]\n      principal_knowledge: [faq]\n      principal_tools: [workflow_start]\n", detail: "principal_tools: persona_invalid: lists \"workflow_start\""},
		"web_fetch for trusted":         {fields: "      knowledge: [faq]\n      principal_knowledge: [faq]\n      principal_tools: [read_file, web_fetch]\n", detail: "principal_tools: persona_invalid: lists \"web_fetch\""},
		"email_send for trusted":        {fields: "      knowledge: [faq]\n      principal_knowledge: [faq]\n      principal_tools: [email_send]\n", detail: "principal_tools: persona_invalid: lists \"email_send\", which sends data out"},
		"exec for trusted":              {fields: "      knowledge: [faq]\n      principal_knowledge: [faq]\n      principal_tools: [exec]\n", detail: "principal_tools: persona_invalid: lists \"exec\", which sends data out"},
		"mcp server for trusted":        {fields: "      knowledge: [faq]\n      principal_knowledge: [faq]\n      principal_tools: [mcp_docs]\n", detail: "principal_tools: persona_invalid: lists \"mcp_docs\""},
		"plugin for trusted":            {fields: "      knowledge: [faq]\n      principal_knowledge: [faq]\n      principal_tools: [plugin_weather]\n", detail: "principal_tools: persona_invalid: lists \"plugin_weather\""},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Load(writeDiscordConfig(t, personaKnowledgeConfig(test.fields)))
			if err == nil || !strings.Contains(stripPositions(err.Error()), test.detail) {
				t.Fatalf("error = %v, want detail %q", err, test.detail)
			}
		})
	}
}

func TestLoad_PersonaKnowledgeTreatsUnknownToolsAsSinks(t *testing.T) {
	const prefix = "      knowledge: [faq]\n      principal_knowledge: [faq]\n"
	tests := map[string]struct {
		tools  string
		detail string
	}{
		"unknown_tool":          {tools: "[unknown_tool]", detail: "which is not a known tool or sends data out"},
		"plugin_github_comment": {tools: "[plugin_github_comment]", detail: "which sends data out"},
		"web_fetch":             {tools: "[web_fetch]", detail: "which sends data out"},
		"email_send":            {tools: "[email_send]", detail: "which sends data out"},
		"exec":                  {tools: "[exec]", detail: "which sends data out"},
		"code_execute":          {tools: "[code_execute]"},
		"read_file":             {tools: "[read_file]"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Load(writeDiscordConfig(t, personaKnowledgeConfig(prefix+"      principal_tools: "+test.tools+"\n")))
			if test.detail == "" {
				if err != nil {
					t.Fatalf("Load: %v", err)
				}
				return
			}
			var coded *fault.Error[auraagent.ErrorCode]
			if !errors.As(err, &coded) || coded.Code != auraagent.ErrorCodePersonaInvalid || !strings.Contains(coded.Detail, test.detail) {
				t.Fatalf("error = %v, want persona_invalid with %q", err, test.detail)
			}
			if test.detail == "which sends data out" && strings.Contains(coded.Detail, "not a known tool") {
				t.Fatalf("detail = %q, want the known-sink wording", coded.Detail)
			}
		})
	}
}

func TestLoad_PersonaKnowledgeAllowsSinksWhereTheClassHasNoKnowledge(t *testing.T) {
	for name, fields := range map[string]string{
		"owner knowledge only, sinks for trusted":     "      knowledge: [faq]\n      principal_tools: [web_fetch]\n",
		"trusted knowledge, sink for public only":     "      knowledge: [faq]\n      principal_knowledge: [faq]\n      principal_tools: [read_file, kb_search]\n      public_tools: [web_search]\n",
		"public knowledge, sink for trusted only":     "      knowledge: [faq]\n      public_knowledge: [faq]\n      public_tools: [kb_search]\n      principal_tools: [web_fetch]\n",
		"no knowledge at all":                         "      public_tools: [web_fetch]\n      principal_tools: [web_fetch]\n",
		"read tier tools beside class knowledge":      "      knowledge: [faq]\n      public_knowledge: [faq]\n      public_tools: [read_file, list_dir, kb_search]\n",
		"public knowledge beside handoff_to_owner":    "      knowledge: [faq]\n      public_knowledge: [faq]\n      public_tools: [kb_search, handoff_to_owner]\n",
		"principal knowledge beside handoff_to_owner": "      knowledge: [faq]\n      principal_knowledge: [faq]\n      principal_tools: [kb_search, handoff_to_owner]\n",
		"owner tools keep sinks with owner knowledge": "      knowledge: [faq]\n      tools: [web_fetch, kb_search]\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeDiscordConfig(t, personaKnowledgeConfig(fields))); err != nil {
				t.Fatalf("Load: %v", err)
			}
		})
	}
}

func TestLoad_KnowledgeContextMode(t *testing.T) {
	t.Run("accepts valid global and persona context modes", func(t *testing.T) {
		raw := "version: 1\nknowledge:\n  context_mode: on_demand\nagents:\n  definitions:\n    - id: lobby\n      description: Front desk\n      instructions: Help visitors.\n      knowledge: [faq]\n      knowledge_context_mode: auto\n"
		result, err := Load(writeDiscordConfig(t, raw))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if result.Config.Knowledge == nil || result.Config.Knowledge.EffectiveContextMode() != "on_demand" {
			t.Fatalf("global knowledge = %+v, want on_demand", result.Config.Knowledge)
		}
		if got := result.Config.Agents.Definitions[0].KnowledgeContextMode; got != "auto" {
			t.Fatalf("persona knowledge_context_mode = %q, want auto", got)
		}
	})

	t.Run("rejects invalid global context_mode", func(t *testing.T) {
		raw := "version: 1\nknowledge:\n  context_mode: lazy\n"
		_, err := Load(writeDiscordConfig(t, raw))
		if err == nil || !strings.Contains(err.Error(), "knowledge.context_mode") {
			t.Fatalf("Load(invalid global) = %v, want knowledge.context_mode error", err)
		}
	})

	t.Run("rejects invalid persona knowledge_context_mode", func(t *testing.T) {
		_, err := Load(writeDiscordConfig(t, personaKnowledgeConfig("      knowledge_context_mode: lazy\n")))
		if err == nil || !strings.Contains(stripPositions(err.Error()), "knowledge_context_mode: persona_invalid") {
			t.Fatalf("Load(invalid persona) = %v, want persona_invalid", err)
		}
	})
}
