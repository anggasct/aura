package personaeval

import (
	"context"
	"fmt"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

const soulDigestDisplayLength = 12

type OperationDeps struct {
	Registry   *auraagent.Registry
	ConfigPath string
	Service    *Service
}

type Operations struct {
	registry   *auraagent.Registry
	configPath string
	service    *Service
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Registry == nil || deps.Service == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "persona operations require a registry and eval service")
	}
	return &Operations{
		registry:   deps.Registry,
		configPath: deps.ConfigPath,
		service:    deps.Service,
	}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationEval, Handle: o.eval},
		{ID: operationEvalResults, Handle: o.evalResults},
		{ID: operationList, Handle: o.list},
	}
}

func moduleFailure(err error) error {
	if _, ok := fault.CodeOf[auraagent.ErrorCode](err); ok {
		return operation.ModuleFailure[auraagent.ErrorCode](err)
	}
	return operation.ModuleFailure[ErrorCode](err)
}

func notPerformedFailure(err error) error {
	if code, ok := fault.CodeOf[auraagent.ErrorCode](err); ok {
		return operation.NotPerformed(code, operation.RenderedOnce[auraagent.ErrorCode](err))
	}
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return operation.NotPerformed(code, operation.RenderedOnce[ErrorCode](err))
	}
	return moduleFailure(err)
}

func (o *Operations) lookupPersona(id string) (auraagent.Definition, error) {
	definition, ok := o.registry.Lookup(id)
	if !ok {
		return auraagent.Definition{}, fault.New(auraagent.ErrorCodeNotFound, "agent "+id+" is not registered")
	}
	return definition, nil
}

func (o *Operations) list(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	definitions := o.registry.Definitions()
	rows := make([]map[string]any, 0, len(definitions))
	for i := range definitions {
		definition := &definitions[i]
		rows = append(rows, map[string]any{
			"id":          definition.ID,
			"name":        definition.Name,
			"soul":        auraagent.SoulSource(definition),
			"soul_sha256": definition.Fingerprint().SoulSHA256[:soulDigestDisplayLength],
			"model_route": auraagent.RouteLabel(definition.ModelRoute),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) eval(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID       string `json:"id"`
		Behavior bool   `json:"behavior"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	definition, err := o.lookupPersona(in.ID)
	if err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	if in.Behavior {
		if err := o.service.ValidateBehaviorReady(&definition); err != nil {
			return operation.Result{}, notPerformedFailure(err)
		}
	}
	if _, err := LoadCases(EvalDir(o.configPath, &definition)); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	recorded, err := o.service.RunPolicy(ctx, o.configPath, &definition)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	passed := recorded.Passed
	behaviorLines := []string{}
	if in.Behavior {
		scored, report, err := o.service.RunBehavior(ctx, o.configPath, &definition)
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		behaviorLines = BehaviorLines(&report)
		passed = passed && scored.Passed
	}
	resultLabel := "pass"
	if !passed {
		resultLabel = "fail"
	}
	failedCases := recorded.FailedCases
	if failedCases == nil {
		failedCases = []string{}
	}
	return operation.JSONResult(map[string]any{
		"persona":        definition.ID,
		"digest":         shortDigest(recorded.Digest),
		"cases":          recorded.CasesTotal,
		"failed":         recorded.CasesFailed,
		"failed_cases":   failedCases,
		"behavior_lines": behaviorLines,
		"result":         resultLabel,
	})
}

func (o *Operations) evalResults(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID    string `json:"id"`
		Limit int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	definition, err := o.lookupPersona(in.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	results, err := o.service.List(ctx, definition.ID, in.Limit)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	current := definition.EvalDigest()
	rows := make([]map[string]any, 0, len(results))
	for i := range results {
		outcome := "fail"
		if results[i].Passed {
			outcome = "pass"
		}
		rows = append(rows, map[string]any{
			"created": results[i].CreatedAt.UTC().Format(time.RFC3339),
			"layer":   results[i].Layer,
			"result":  outcome,
			"cases":   results[i].CasesTotal,
			"failed":  results[i].CasesFailed,
			"digest":  shortDigest(results[i].Digest),
			"current": results[i].Digest == current,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func BehaviorLines(report *BehaviorReport) []string {
	lines := make([]string, 0, 1+len(report.Cases))
	lines = append(lines, fmt.Sprintf("behavior score: %.2f (min %.2f)", report.Score, report.MinScore))
	for _, scored := range report.Cases {
		lines = append(lines, fmt.Sprintf("case %s: %.2f — %s", scored.Name, scored.Score, scored.Reason))
	}
	return lines
}

func shortDigest(digest string) string {
	if len(digest) > soulDigestDisplayLength {
		return digest[:soulDigestDisplayLength]
	}
	return digest
}
