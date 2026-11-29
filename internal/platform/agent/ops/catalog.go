package agentops

import (
	"encoding/json"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	AgentsGroupName   = "agents"
	BindingsGroupName = "bindings"

	operationAgentsList      = "agents.list"
	operationAgentsShow      = "agents.show"
	operationBindingsExplain = "bindings.explain"

	maxIDBytes    = 64
	maxScopeBytes = 128
)

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func AgentsCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    AgentsGroupName,
			Summary: "Inspect registered agent definitions",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationAgentsList,
				Summary:     "List registered agent definitions",
				Description: "Lists all compiled-in and configured agent definitions with their capabilities, tools, and model route.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      fieldsOutput(operation.OutputTable, "id", "capabilities", "tools", "model_route"),
			},
			{
				ID:          operationAgentsShow,
				Summary:     "Show one agent definition",
				Description: "Shows one registered agent definition including its description, instructions, model route, tools, capabilities, plugins, and turn timeout.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:      "id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 1,
						MaxLength: maxIDBytes,
						Summary:   "agent definition id",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "description", "instructions", "model_route", "tools", "capabilities", "plugins", "turn_timeout"),
			},
		},
	}
}

func BindingsCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    BindingsGroupName,
			Summary: "Inspect persona channel bindings",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationBindingsExplain,
				Summary:     "Show which persona a channel scope routes to",
				Description: "Explains which persona a Discord or Telegram message scope routes to, along with the routing score and winning binding.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{
						Name:    "channel",
						Kind:    operation.KindEnum,
						Default: json.RawMessage(`"` + auraagent.BindingChannelDiscord + `"`),
						Summary: "channel the message arrives on",
						Enum: []operation.EnumValue{
							{Value: auraagent.BindingChannelDiscord},
							{Value: auraagent.BindingChannelTelegram},
						},
					},
					{
						Name:      "account",
						Kind:      operation.KindString,
						Required:  true,
						MinLength: 1,
						MaxLength: maxIDBytes,
						Summary:   "channel account name",
					},
					{
						Name:      "guild",
						Kind:      operation.KindString,
						MaxLength: maxScopeBytes,
						Summary:   "discord guild id",
					},
					{
						Name:      "channel_id",
						Kind:      operation.KindString,
						MaxLength: maxScopeBytes,
						Summary:   "discord channel id (parent channel for thread messages)",
					},
					{
						Name:      "thread",
						Kind:      operation.KindString,
						MaxLength: maxScopeBytes,
						Summary:   "discord thread id",
					},
					{
						Name:      "user",
						Kind:      operation.KindString,
						MaxLength: maxScopeBytes,
						Summary:   "author user id",
					},
					{
						Name:      "chat",
						Kind:      operation.KindString,
						MaxLength: maxScopeBytes,
						Summary:   "telegram group chat id",
					},
					{
						Name:      "topic",
						Kind:      operation.KindString,
						MaxLength: maxScopeBytes,
						Summary:   "telegram forum topic id",
					},
				},
				Output: fieldsOutput(operation.OutputRecord, "matched", "persona", "score", "binding"),
			},
		},
	}
}
