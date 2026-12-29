package agent

import (
	"context"
	"errors"
	"fmt"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	ScoreUser           = 16
	ScoreThread         = 8
	ScoreChannel        = 4
	ScoreChat           = ScoreChannel
	ScoreGuild          = 2
	ScoreAccountDefault = 1
)

const AccountDefaultBinding = -1

type RouteScope struct {
	Channel   string
	Account   string
	GuildID   string
	ChannelID string
	ChatID    string
	ThreadID  string
	UserID    string
}

type RouteMatch struct {
	Persona string
	Score   int
	Binding int
}

type routeAccount struct {
	channel string
	account string
}

type Router struct {
	defaults  map[routeAccount]string
	accounts  map[routeAccount]bool
	bindings  []Binding
	personas  []string
	registry  *Registry
	directory *ServingDirectory
}

type ChannelAccount struct {
	Channel string
	Name    string
	Persona string
	Field   string
}

func NewRouter(registry *Registry, accounts []ChannelAccount, bindings []Binding) (*Router, error) {
	return newRouter(registry, nil, accounts, bindings)
}

func NewRouterWithDirectory(directory *ServingDirectory, accounts []ChannelAccount, bindings []Binding) (*Router, error) {
	if directory == nil || directory.Registry() == nil {
		return nil, codedError(ErrorCodeBindingInvalid, "agent serving directory must not be nil")
	}
	return newRouter(directory.Registry(), directory, accounts, bindings)
}

func newRouter(registry *Registry, directory *ServingDirectory, accounts []ChannelAccount, bindings []Binding) (*Router, error) {
	if registry == nil {
		return nil, codedError(ErrorCodeBindingInvalid, "agent registry must not be nil")
	}
	router := &Router{
		defaults:  make(map[routeAccount]string, len(accounts)),
		accounts:  make(map[routeAccount]bool, len(accounts)),
		bindings:  append([]Binding(nil), bindings...),
		registry:  registry,
		directory: directory,
	}
	defs := registry.Definitions()
	for i := range defs {
		router.personas = append(router.personas, defs[i].ID)
	}
	var problems []error
	for _, account := range accounts {
		key := routeAccount{channel: account.Channel, account: account.Name}
		router.accounts[key] = true
		if account.Persona == "" {
			continue
		}
		if account.Persona == GeneralID {
			problems = append(problems, fmt.Errorf("%s.persona: General cannot answer on a channel", account.Field))
			continue
		}
		if _, ok := registry.Lookup(account.Persona); !ok && !IsRetiredBuiltinID(account.Persona) {
			problems = append(problems, fmt.Errorf("%s.persona %q is not a registered persona", account.Field, account.Persona))
			continue
		}
		router.defaults[key] = account.Persona
	}
	for i := range bindings {
		binding := &bindings[i]
		if binding.Persona == GeneralID {
			problems = append(problems, fmt.Errorf("bindings[%d].persona: General cannot answer on a channel", i))
			continue
		}
		if _, ok := registry.Lookup(binding.Persona); !ok && !IsRetiredBuiltinID(binding.Persona) {
			problems = append(problems, fmt.Errorf("bindings[%d].persona %q is not a registered persona", i, binding.Persona))
		}
	}
	if err := errors.Join(problems...); err != nil {
		return nil, codedError(ErrorCodeBindingInvalid, err.Error())
	}
	return router, nil
}

func (r *Router) HasAccount(channel, account string) bool {
	return r != nil && r.accounts[routeAccount{channel: channel, account: account}]
}

func (r *Router) Personas() []string {
	if r == nil {
		return nil
	}
	return append([]string(nil), r.personas...)
}

// SwitchedOff reports a binding to a persona that no longer ships. It stays in
// place, so its messages are refused instead of reaching another persona.
func (r *Router) SwitchedOff(id string) bool {
	if r == nil || !IsRetiredBuiltinID(id) {
		return false
	}
	_, exists := r.registry.Lookup(id)
	return !exists
}

func (r *Router) Persona(id string) (Definition, bool) {
	if r == nil {
		return Definition{}, false
	}
	return r.registry.Lookup(id)
}

func (r *Router) PersonaForClass(ctx context.Context, id string, class principal.Class) (def Definition, versionID string, ok bool, err error) {
	if r == nil {
		return Definition{}, "", false, fault.New(ErrorCodeNotFound, "persona router is unavailable")
	}
	if r.directory != nil && class != "" && class != principal.ClassOwner {
		return r.directory.LookupServing(ctx, id, class, "")
	}
	def, ok = r.registry.Lookup(id)
	return def, "", ok, nil
}

func (r *Router) ServesPublic(channel, account string) bool {
	if r == nil {
		return false
	}
	reachable := make([]string, 0, len(r.bindings)+1)
	if persona, ok := r.defaults[routeAccount{channel: channel, account: account}]; ok {
		reachable = append(reachable, persona)
	}
	for i := range r.bindings {
		if r.bindings[i].Channel == channel && r.bindings[i].Account == account {
			reachable = append(reachable, r.bindings[i].Persona)
		}
	}
	for _, persona := range reachable {
		if definition, ok := r.registry.Lookup(persona); ok && definition.Audience == AudiencePublic {
			return true
		}
	}
	return false
}

func (r *Router) ServesPersona(channel, account, persona string) bool {
	if r == nil || persona == "" {
		return false
	}
	if r.defaults[routeAccount{channel: channel, account: account}] == persona {
		return true
	}
	for i := range r.bindings {
		if r.bindings[i].Channel == channel && r.bindings[i].Account == account && r.bindings[i].Persona == persona {
			return true
		}
	}
	return false
}

func (r *Router) Resolve(scope *RouteScope) (RouteMatch, bool) {
	if r == nil || scope == nil {
		return RouteMatch{}, false
	}
	best := RouteMatch{Binding: AccountDefaultBinding}
	for i := range r.bindings {
		binding := &r.bindings[i]
		if binding.Channel != scope.Channel || binding.Account != scope.Account {
			continue
		}
		score, ok := bindingScore(binding, scope)
		if !ok || score <= best.Score {
			continue
		}
		best = RouteMatch{Persona: binding.Persona, Score: score, Binding: i}
	}
	if best.Persona != "" {
		return best, true
	}
	persona, ok := r.defaults[routeAccount{channel: scope.Channel, account: scope.Account}]
	if !ok {
		return RouteMatch{}, false
	}
	return RouteMatch{Persona: persona, Score: ScoreAccountDefault, Binding: AccountDefaultBinding}, true
}

func bindingScore(binding *Binding, scope *RouteScope) (int, bool) {
	score := 0
	for _, field := range []struct {
		want, got string
		weight    int
	}{
		{binding.UserID, scope.UserID, ScoreUser},
		{binding.ThreadID, scope.ThreadID, ScoreThread},
		{binding.ChannelID, scope.ChannelID, ScoreChannel},
		{binding.ChatID, scope.ChatID, ScoreChat},
		{binding.GuildID, scope.GuildID, ScoreGuild},
	} {
		if field.want == "" {
			continue
		}
		if field.want != field.got {
			return 0, false
		}
		score += field.weight
	}
	return score, score > 0
}
