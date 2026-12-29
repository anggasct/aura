package agentops

import (
	"context"
	"fmt"
	"slices"
	"strings"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/tools"
)

type OperationDeps struct {
	Registry           *auraagent.Registry
	Accounts           []auraagent.ChannelAccount
	Bindings           []auraagent.Binding
	ActiveCapabilities []string
	ToolDefinitions    []tools.Definition
}

type Operations struct {
	registry    *auraagent.Registry
	accounts    []auraagent.ChannelAccount
	bindings    []auraagent.Binding
	hasHostCaps bool
	activeCaps  map[string]bool
	toolCaps    map[string][]string
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Registry == nil {
		return nil, fault.New(auraagent.ErrorCodeInvalidArgument, "agent operations require a registry")
	}
	ops := &Operations{
		registry: deps.Registry,
		accounts: deps.Accounts,
		bindings: deps.Bindings,
	}
	if len(deps.ToolDefinitions) > 0 {
		ops.hasHostCaps = true
		ops.activeCaps = make(map[string]bool, len(deps.ActiveCapabilities))
		for _, capName := range deps.ActiveCapabilities {
			ops.activeCaps[capName] = true
		}
		ops.toolCaps = make(map[string][]string, len(deps.ToolDefinitions))
		for i := range deps.ToolDefinitions {
			def := &deps.ToolDefinitions[i]
			if len(def.RequiredCapabilities) > 0 {
				ops.toolCaps[def.Name] = slices.Clone(def.RequiredCapabilities)
			}
		}
	}
	return ops, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationAgentsList, Handle: o.agentsList},
		{ID: operationAgentsShow, Handle: o.agentsShow},
		{ID: operationBindingsExplain, Handle: o.bindingsExplain},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[auraagent.ErrorCode](err)
}

func (o *Operations) requireRegistry() error {
	if o == nil || o.registry == nil {
		return fault.New(auraagent.ErrorCodeInvalidArgument, "agent operations require a registry")
	}
	return nil
}

func routeLabel(route string) string {
	if route == "" {
		return "runtime default"
	}
	return route
}

func (o *Operations) agentsList(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := o.requireRegistry(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	definitions := o.registry.Definitions()
	rows := make([]map[string]any, 0, len(definitions))
	for i := range definitions {
		definition := &definitions[i]
		rows = append(rows, map[string]any{
			"id":           definition.ID,
			"routing_tags": strings.Join(definition.RoutingTags, ", "),
			"tools":        strings.Join(definition.Tools, ", "),
			"model_route":  routeLabel(definition.ModelRoute),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) unavailableToolsFor(allowed []string) []string {
	if o == nil || !o.hasHostCaps || len(allowed) == 0 {
		return nil
	}
	var unavailable []string
	for _, toolName := range allowed {
		reqCaps := o.toolCaps[toolName]
		if len(reqCaps) == 0 {
			continue
		}
		var missing []string
		for _, capName := range reqCaps {
			if !o.activeCaps[capName] && !slices.Contains(missing, capName) {
				missing = append(missing, capName)
			}
		}
		if len(missing) > 0 {
			slices.Sort(missing)
			unavailable = append(unavailable, fmt.Sprintf("%s (requires %s)", toolName, strings.Join(missing, ", ")))
		}
	}
	return unavailable
}

func (o *Operations) agentsShow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireRegistry(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	definition, ok := o.registry.Lookup(in.ID)
	if !ok {
		return operation.Result{}, moduleFailure(fault.New(auraagent.ErrorCodeNotFound, "agent "+in.ID+" is not registered"))
	}
	turnTimeout := "runtime default"
	if definition.Limits.TurnTimeout > 0 {
		turnTimeout = definition.Limits.TurnTimeout.String()
	}
	payload := map[string]any{
		"id":             definition.ID,
		"description":    definition.Description,
		"instructions":   definition.OwnInstructions(definition.Instructions),
		"built_in_rules": definition.BuiltInRules,
		"use_when":       definition.UseWhen,
		"model_route":    routeLabel(definition.ModelRoute),
		"tools":          definition.Tools,
		"routing_tags":   definition.RoutingTags,
		"plugins":        definition.Plugins,
		"turn_timeout":   turnTimeout,
	}
	if unavailable := o.unavailableToolsFor(definition.Tools); len(unavailable) > 0 {
		payload["unavailable_tools"] = unavailable
	}
	return operation.JSONResult(payload)
}

type explainInput struct {
	Channel   string `json:"channel"`
	Account   string `json:"account"`
	Guild     string `json:"guild"`
	ChannelID string `json:"channel_id"`
	Thread    string `json:"thread"`
	User      string `json:"user"`
	Chat      string `json:"chat"`
	Topic     string `json:"topic"`
}

func (in *explainInput) validate() error {
	var foreign []string
	switch in.Channel {
	case auraagent.BindingChannelDiscord:
		if in.Chat != "" {
			foreign = append(foreign, "chat")
		}
		if in.Topic != "" {
			foreign = append(foreign, "topic")
		}
	case auraagent.BindingChannelTelegram:
		if in.Guild != "" {
			foreign = append(foreign, "guild")
		}
		if in.ChannelID != "" {
			foreign = append(foreign, "channel-id")
		}
		if in.Thread != "" {
			foreign = append(foreign, "thread")
		}
		if in.Topic != "" && in.Chat == "" {
			return operation.NewError(operation.ErrorCodeInputInvalid, "topic requires chat")
		}
	default:
		return operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("channel %q is not supported; use %q or %q", in.Channel, auraagent.BindingChannelDiscord, auraagent.BindingChannelTelegram))
	}
	if len(foreign) > 0 {
		return operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("--%s does not apply to channel %s", strings.Join(foreign, ", --"), in.Channel))
	}
	return nil
}

func (in *explainInput) routeScope() *auraagent.RouteScope {
	if in.Channel == auraagent.BindingChannelTelegram {
		return &auraagent.RouteScope{
			Channel:  in.Channel,
			Account:  in.Account,
			ChatID:   in.Chat,
			ThreadID: in.Topic,
			UserID:   in.User,
		}
	}
	return &auraagent.RouteScope{
		Channel:   in.Channel,
		Account:   in.Account,
		GuildID:   in.Guild,
		ChannelID: in.ChannelID,
		ThreadID:  in.Thread,
		UserID:    in.User,
	}
}

func bindingLabel(in *explainInput, bindings []auraagent.Binding, index int) string {
	if index == auraagent.AccountDefaultBinding || index < 0 || index >= len(bindings) {
		return fmt.Sprintf("account default (%s:%s)", in.Channel, in.Account)
	}
	binding := &bindings[index]
	fields := []string{fmt.Sprintf("bindings[%d]", index)}
	for _, field := range []struct{ name, value string }{
		{"guild_id", binding.GuildID},
		{"chat_id", binding.ChatID},
		{"channel_id", binding.ChannelID},
		{"thread_id", binding.ThreadID},
		{"user_id", binding.UserID},
	} {
		if field.value != "" {
			fields = append(fields, field.name+"="+field.value)
		}
	}
	return strings.Join(fields, " ")
}

func configuredChannelAccounts(accounts []auraagent.ChannelAccount, channel string) []string {
	seen := make(map[string]struct{}, len(accounts))
	var names []string
	for _, account := range accounts {
		if account.Channel != channel || account.Name == "" {
			continue
		}
		if _, ok := seen[account.Name]; ok {
			continue
		}
		seen[account.Name] = struct{}{}
		names = append(names, account.Name)
	}
	slices.Sort(names)
	return names
}

func (o *Operations) bindingsExplain(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireRegistry(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	var in explainInput
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if err := in.validate(); err != nil {
		return operation.Result{}, err
	}
	router, err := auraagent.NewRouter(o.registry, o.accounts, o.bindings)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	available := configuredChannelAccounts(o.accounts, in.Channel)
	if in.Account == "" {
		switch len(available) {
		case 1:
			in.Account = available[0]
		case 0:
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("no accounts are configured under channels.%s.accounts", in.Channel))
		default:
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("account is required because multiple accounts are configured under channels.%s.accounts (available: %s)", in.Channel, strings.Join(available, ", ")))
		}
	}
	if !router.HasAccount(in.Channel, in.Account) {
		if len(available) == 0 {
			return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("account %q is not configured under channels.%s.accounts (no accounts configured)", in.Account, in.Channel))
		}
		return operation.Result{}, operation.NewError(operation.ErrorCodeInputInvalid, fmt.Sprintf("account %q is not configured under channels.%s.accounts (available: %s)", in.Account, in.Channel, strings.Join(available, ", ")))
	}
	match, ok := router.Resolve(in.routeScope())
	if !ok {
		return operation.JSONResult(map[string]any{
			"matched": false,
			"persona": "",
			"score":   0,
			"binding": "",
		})
	}
	return operation.JSONResult(map[string]any{
		"matched": true,
		"persona": match.Persona,
		"score":   match.Score,
		"binding": bindingLabel(&in, o.bindings, match.Binding),
	})
}
