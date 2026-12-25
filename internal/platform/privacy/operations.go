package privacy

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
)

type PersonaModeInfo struct {
	ID          string
	PrivacyMode string
}

type OperationDeps struct {
	Config       Config
	LiveConfig   *LiveConfig
	Models       model.Config
	Routes       map[string]model.ModelRoute
	Circuits     *model.CircuitManager
	Personas     []PersonaModeInfo
	Stats        *Stats
	SecretScreen secret.Screen
	SecretSource secret.Source
}

type Operations struct {
	liveCfg      *LiveConfig
	models       model.Config
	routes       map[string]model.ModelRoute
	circuits     *model.CircuitManager
	personas     []PersonaModeInfo
	stats        *Stats
	secretScreen secret.Screen
	secretSource secret.Source
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil {
		return nil, newError(ErrorCodeInvalidArgument, "privacy operations require dependencies")
	}
	liveCfg := deps.LiveConfig
	if liveCfg == nil {
		liveCfg = NewLiveConfig(&deps.Config)
	}
	return &Operations{
		liveCfg:      liveCfg,
		models:       deps.Models,
		routes:       deps.Routes,
		circuits:     deps.Circuits,
		personas:     slices.Clone(deps.Personas),
		stats:        deps.Stats,
		secretScreen: deps.SecretScreen,
		secretSource: deps.SecretSource,
	}, nil
}

func (o *Operations) currentConfig() Config {
	if o == nil || o.liveCfg == nil {
		return Default()
	}
	return o.liveCfg.Get()
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationStatus, Handle: o.status},
		{ID: operationTestScrub, Handle: o.testScrub},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func (o *Operations) status(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	egressZones := make(map[string]string, len(o.models.Definitions))
	for _, name := range slices.Sorted(maps.Keys(o.models.Definitions)) {
		def := o.models.Definitions[name]
		egressZones[name] = def.Capabilities.EffectiveEgressZone()
	}

	cfg := o.currentConfig()
	personaModes := make(map[string]string, len(o.personas))
	for _, p := range o.personas {
		personaModes[p.ID] = string(ResolveEffectiveMode(cfg.EgressScrub, p.PrivacyMode))
	}

	edgeRoute := ""
	if o.models.Adaptive != nil {
		edgeRoute = strings.TrimSpace(o.models.Adaptive.EdgeRoute)
	}
	edgeHealthy := o.isEdgeRouteHealthy(edgeRoute)

	counts := map[string]int64{}
	if o.stats != nil {
		counts = o.stats.Snapshot()
	}

	return operation.JSONResult(map[string]any{
		"egress_scrub":       cfg.EgressScrub,
		"local_ner_enabled":  cfg.LocalNEREnabled,
		"edge_route":         edgeRoute,
		"edge_healthy":       edgeHealthy,
		"egress_zones":       egressZones,
		"persona_modes":      personaModes,
		"replacement_counts": counts,
	})
}

func (o *Operations) isEdgeRouteHealthy(edgeRoute string) bool {
	if edgeRoute == "" {
		return false
	}
	var candidates []string
	if r, ok := o.routes[edgeRoute]; ok && len(r.Candidates) > 0 {
		candidates = r.Candidates
	} else {
		candidates = []string{edgeRoute}
	}
	healthyLocal := false
	var statuses []model.CircuitStatus
	if o.circuits != nil {
		statuses = o.circuits.Inspect()
	}
	for _, candidate := range candidates {
		def, ok := o.models.Definitions[candidate]
		if !ok || def.Capabilities.EffectiveEgressZone() != model.EgressZoneLocal {
			return false
		}
		open := false
		for i := range statuses {
			if strings.HasPrefix(statuses[i].Key, candidate+"|") && string(statuses[i].State) == "open" {
				open = true
				break
			}
		}
		if !open {
			healthyLocal = true
		}
	}
	return healthyLocal
}

func (o *Operations) testScrub(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	var in struct {
		Text string `json:"text"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	text := in.Text
	var err error
	vault := o.secretScreen
	if vault == nil && o.secretSource != nil {
		vault, err = o.secretSource.Snapshot(ctx)
		if err != nil {
			return operation.Result{}, moduleFailure(wrapError(ErrorCodeSecretBlocked, "secret screening unavailable", err))
		}
	}
	if pattern, matched := secret.MatchSensitive(text, vault); matched {
		return operation.Result{}, moduleFailure(errorf(ErrorCodeSecretBlocked, "input contains secret material (%s); refusing to echo", pattern))
	}

	scrubMap, err := NewScrubMap()
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	cfg := o.currentConfig()
	scrubber := NewScrubber(&cfg)
	scrubbed := scrubber.ScrubText(text, scrubMap)

	classCounts := scrubMap.ClassCounts()
	classes := slices.Sorted(maps.Keys(classCounts))
	return operation.JSONResult(map[string]any{
		"scrubbed":          scrubbed,
		"replacement_count": scrubMap.TotalReplacements(),
		"classes":           classes,
	})
}
