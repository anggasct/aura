package consolidation

import (
	"context"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type OperationDeps struct {
	Service *Service
	Scopes  RecallScopes
}

type Operations struct {
	service *Service
	scopes  RecallScopes
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "consolidation operation deps must not be nil")
	}
	return &Operations{
		service: deps.Service,
		scopes:  deps.Scopes,
	}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: OperationConsolidate, Handle: o.consolidate},
		{ID: OperationGraphSearch, Handle: o.graphSearch},
		{ID: OperationGraphRebuild, Handle: o.graphRebuild, Preview: o.previewGraphRebuild},
		{ID: OperationPlaybooksList, Handle: o.playbooksList},
		{ID: OperationPlaybooksApprove, Handle: o.playbooksApprove, Preview: o.previewPlaybooksApprove},
		{ID: OperationPlaybooksRetire, Handle: o.playbooksRetire},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func (o *Operations) ready(call *operation.Call, into any) error {
	if o == nil || o.service == nil {
		return fault.New(ErrorCodeUnavailable, "memory consolidation service is not available")
	}
	if call == nil {
		return fault.New(ErrorCodeInvalidArgument, "call must not be nil")
	}
	return call.Decode(into)
}

func (o *Operations) readable(call *operation.Call) ([]string, error) {
	if call.Caller.Surface != operation.SurfaceAgent {
		return nil, nil
	}
	if o.scopes == nil {
		return nil, fault.New(ErrorCodeUnavailable, "persona memory scopes are not available")
	}
	readable, known := o.scopes.RecallScope(call.Caller.AgentID)
	if !known || len(readable) == 0 {
		return nil, fault.New(ErrorCodeForbidden, "calling persona is not registered")
	}
	return readable, nil
}

func callerOwnerID(call *operation.Call) string {
	if call != nil && strings.TrimSpace(call.Caller.PrincipalID) != "" {
		return strings.TrimSpace(call.Caller.PrincipalID)
	}
	return principal.OwnerID
}

func (o *Operations) consolidate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		IgnoreIdle bool   `json:"ignore_idle"`
		Agent      string `json:"agent"`
	}
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var agents []string
	if trimmed := strings.TrimSpace(in.Agent); trimmed != "" {
		agents = []string{trimmed}
	}
	summary, err := o.service.RunOnce(ctx, &RunRequest{
		OwnerID:     callerOwnerID(call),
		Agents:      agents,
		TriggerKind: TriggerManual,
		IgnoreIdle:  in.IgnoreIdle,
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	text := fmt.Sprintf("consolidation complete: docs=%d entities=%d relations=%d contradictions=%d playbooks=%d budget_paused=%t superseded=%t",
		summary.DocsScanned, summary.EntitiesUpserted, summary.RelationsUpserted,
		summary.ContradictionsResolved, summary.PlaybooksProposed, summary.BudgetPaused, summary.Superseded)
	return operation.JSONResult(map[string]any{"text": text})
}

func (o *Operations) graphSearch(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Query      string `json:"query"`
		Kind       string `json:"kind"`
		Predicate  string `json:"predicate"`
		Historical bool   `json:"historical"`
		Limit      int    `json:"limit"`
	}
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	agents, err := o.readable(call)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	cleanOnly := call.Caller.Surface == operation.SurfaceAgent && !call.Caller.Tainted
	res, err := o.service.SearchGraph(ctx, &GraphSearchRequest{
		OwnerID:           callerOwnerID(call),
		AgentIDs:          agents,
		Query:             in.Query,
		Kind:              in.Kind,
		Predicate:         in.Predicate,
		IncludeHistorical: in.Historical,
		CleanOnly:         cleanOnly,
		Limit:             in.Limit,
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	type entityRow struct {
		ID            string   `json:"id"`
		Agent         string   `json:"agent"`
		Kind          string   `json:"kind"`
		CanonicalName string   `json:"canonical_name"`
		Aliases       []string `json:"aliases,omitempty"`
		Summary       string   `json:"summary,omitempty"`
		Tainted       bool     `json:"tainted"`
	}
	type relationRow struct {
		ID              string  `json:"id"`
		Agent           string  `json:"agent"`
		SubjectEntityID string  `json:"subject_entity_id"`
		Predicate       string  `json:"predicate"`
		ObjectEntityID  string  `json:"object_entity_id,omitempty"`
		ObjectLiteral   string  `json:"object_literal,omitempty"`
		Confidence      float64 `json:"confidence"`
		Tainted         bool    `json:"tainted"`
		ValidFrom       string  `json:"valid_from"`
		ValidUntil      string  `json:"valid_until,omitempty"`
		SupersededBy    string  `json:"superseded_by,omitempty"`
	}
	entityRows := make([]entityRow, 0, len(res.Entities))
	for i := range res.Entities {
		e := res.Entities[i]
		entityRows = append(entityRows, entityRow{
			ID:            e.ID,
			Agent:         e.AgentID,
			Kind:          e.Kind,
			CanonicalName: e.CanonicalName,
			Aliases:       e.Aliases,
			Summary:       e.Summary,
			Tainted:       strings.TrimSpace(e.TaintSource) != "",
		})
	}
	relationRows := make([]relationRow, 0, len(res.Relations))
	for i := range res.Relations {
		r := res.Relations[i]
		vu := ""
		if r.ValidUntil != nil {
			vu = r.ValidUntil.UTC().Format("2006-01-02T15:04:05.999999999Z")
		}
		relationRows = append(relationRows, relationRow{
			ID:              r.ID,
			Agent:           r.AgentID,
			SubjectEntityID: r.SubjectEntityID,
			Predicate:       r.Predicate,
			ObjectEntityID:  r.ObjectEntityID,
			ObjectLiteral:   r.ObjectLiteral,
			Confidence:      r.Confidence,
			Tainted:         r.Tainted,
			ValidFrom:       r.ValidFrom.UTC().Format("2006-01-02T15:04:05.999999999Z"),
			ValidUntil:      vu,
			SupersededBy:    r.SupersededBy,
		})
	}
	return operation.JSONResult(map[string]any{
		"entities":  entityRows,
		"relations": relationRows,
	})
}

func (o *Operations) previewGraphRebuild(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		Agent string `json:"agent"`
	}
	if err := o.ready(call, &in); err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	ownerID := callerOwnerID(call)
	var agents []string
	if trimmed := strings.TrimSpace(in.Agent); trimmed != "" {
		agents = []string{trimmed}
	}
	rels, err := o.service.Store().ListRelations(ctx, &RelationFilter{
		OwnerID:           ownerID,
		AgentIDs:          agents,
		IncludeHistorical: true,
		Limit:             maxQueryLimit,
	})
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	scopeLabel := "all personas"
	if len(agents) == 1 {
		scopeLabel = "persona " + agents[0]
	}
	return operation.Preview{
		Lines:  []string{fmt.Sprintf("Rebuild derived memory relation graph for %s (%d existing relation(s) will be truncated and replayed; playbooks preserved)", scopeLabel, len(rels))},
		Digest: fmt.Sprintf("rebuild:%s:%d", scopeLabel, len(rels)),
	}, nil
}

func (o *Operations) graphRebuild(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Agent string `json:"agent"`
	}
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var agents []string
	if trimmed := strings.TrimSpace(in.Agent); trimmed != "" {
		agents = []string{trimmed}
	}
	summary, err := o.service.RebuildGraph(ctx, callerOwnerID(call), agents)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	text := fmt.Sprintf("graph rebuild complete: docs=%d entities=%d relations=%d contradictions=%d budget_paused=%t",
		summary.DocsScanned, summary.EntitiesUpserted, summary.RelationsUpserted, summary.ContradictionsResolved, summary.BudgetPaused)
	return operation.JSONResult(map[string]any{"text": text})
}

func (o *Operations) playbooksList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Status string `json:"status"`
		Limit  int    `json:"limit"`
	}
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	agents, err := o.readable(call)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	cleanOnly := call.Caller.Surface == operation.SurfaceAgent && !call.Caller.Tainted
	list, err := o.service.ListPlaybooks(ctx, &PlaybookFilter{
		OwnerID:   callerOwnerID(call),
		AgentIDs:  agents,
		Status:    strings.TrimSpace(in.Status),
		CleanOnly: cleanOnly,
		Limit:     in.Limit,
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(list))
	for i := range list {
		pb := list[i]
		rows = append(rows, map[string]any{
			"id":      pb.ID,
			"agent":   pb.AgentID,
			"slug":    pb.Slug,
			"title":   pb.Title,
			"status":  pb.Status,
			"tainted": pb.Tainted,
			"steps":   len(pb.Steps),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) previewPlaybooksApprove(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := o.ready(call, &in); err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	ownerID := callerOwnerID(call)
	pb, found, err := o.service.Store().GetPlaybook(ctx, ownerID, in.ID)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if !found {
		return operation.Preview{}, moduleFailure(fault.New(ErrorCodeNotFound, "playbook not found"))
	}
	if pb.Tainted {
		return operation.Preview{}, moduleFailure(fault.New(ErrorCodePlaybookTainted, "cannot approve a tainted playbook"))
	}
	if PlaybookContainsSecret(&pb, o.service.secrets) {
		return operation.Preview{}, moduleFailure(fault.New(ErrorCodePlaybookSecretDetected, "cannot approve a playbook containing secret or credential material"))
	}
	return operation.Preview{
		Lines:  []string{fmt.Sprintf("Approve procedural playbook %q (%s, %d step(s), status=%s -> active)", pb.Title, pb.Slug, len(pb.Steps), pb.Status)},
		Digest: fmt.Sprintf("approve:%s:%s", pb.ID, pb.UpdatedAt.UTC().Format("2006-01-02T15:04:05.999999999Z")),
	}, nil
}

func (o *Operations) playbooksApprove(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	ownerID := callerOwnerID(call)
	pb, err := o.service.ApprovePlaybook(ctx, ownerID, in.ID, ownerID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{"text": fmt.Sprintf("approved playbook %q (%s)", pb.Title, pb.Slug)})
}

func (o *Operations) playbooksRetire(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	pb, err := o.service.RetirePlaybook(ctx, callerOwnerID(call), in.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{"text": fmt.Sprintf("retired playbook %q (%s)", pb.Title, pb.Slug)})
}
