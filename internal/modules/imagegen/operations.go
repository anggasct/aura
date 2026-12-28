package imagegen

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	platformimagegen "github.com/anggasct/aura/internal/platform/imagegen"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type Operations struct {
	service platformimagegen.Service
}

func NewOperations(service platformimagegen.Service) (*Operations, error) {
	if service == nil {
		return nil, fault.New(platformimagegen.ErrorCodeInvalidArgument, "imagegen service must not be nil")
	}
	return &Operations{service: service}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationGenerate, Handle: o.generate},
		{ID: operationEdit, Handle: o.edit},
		{ID: operationList, Handle: o.list},
		{ID: operationShow, Handle: o.show},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[platformimagegen.ErrorCode](err)
}

func callerOwnerID(call *operation.Call) (ownerID, principalClass string, err error) {
	if call == nil {
		return "", "", fault.New(platformimagegen.ErrorCodePermissionDenied, "caller is required")
	}
	if call.Caller.Surface != operation.SurfaceCLI && call.Caller.Class != principal.ClassOwner {
		return "", "", fault.New(platformimagegen.ErrorCodePermissionDenied, "image generation operations are owner-only")
	}
	ownerID = cmp.Or(strings.TrimSpace(call.Caller.PrincipalID), principal.OwnerID)
	principalClass = string(call.Caller.Class)
	if principalClass == "" && call.Caller.Surface == operation.SurfaceCLI {
		principalClass = string(principal.ClassOwner)
	}
	return ownerID, principalClass, nil
}

func (o *Operations) ready(call *operation.Call, into any) (ownerID, principalClass string, err error) {
	if o == nil || o.service == nil {
		return "", "", moduleFailure(fault.New(platformimagegen.ErrorCodeUnavailable, "image generation module is unavailable"))
	}
	ownerID, principalClass, err = callerOwnerID(call)
	if err != nil {
		return "", "", moduleFailure(err)
	}
	if err := call.Decode(into); err != nil {
		return "", "", err
	}
	return ownerID, principalClass, nil
}

func (o *Operations) generate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Prompt               string   `json:"prompt"`
		NegativePrompt       string   `json:"negative_prompt"`
		Size                 string   `json:"size"`
		AspectRatio          string   `json:"aspect_ratio"`
		Quality              string   `json:"quality"`
		Style                string   `json:"style"`
		Background           string   `json:"background"`
		Count                int      `json:"count"`
		Seed                 *int64   `json:"seed"`
		Route                string   `json:"route"`
		SessionID            string   `json:"session_id"`
		ReferenceArtifactIDs []string `json:"reference_artifact_ids"`
	}
	ownerID, principalClass, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	sessionID := cmp.Or(strings.TrimSpace(in.SessionID), strings.TrimSpace(call.Caller.SessionID))
	refs := make([]platformimagegen.ImageInput, 0, len(in.ReferenceArtifactIDs))
	for _, id := range in.ReferenceArtifactIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			refs = append(refs, platformimagegen.ImageInput{ArtifactID: trimmed})
		}
	}
	results, err := o.service.Generate(ctx, &platformimagegen.GenerateRequest{
		OwnerID:         ownerID,
		PrincipalClass:  principalClass,
		SessionID:       sessionID,
		TurnID:          strings.TrimSpace(call.Caller.TurnID),
		AgentID:         cmp.Or(strings.TrimSpace(call.Caller.AgentID), "main"),
		Route:           strings.TrimSpace(in.Route),
		Prompt:          in.Prompt,
		NegativePrompt:  in.NegativePrompt,
		AspectRatio:     in.AspectRatio,
		Size:            in.Size,
		Quality:         platformimagegen.Quality(strings.TrimSpace(in.Quality)),
		Style:           in.Style,
		Background:      in.Background,
		Count:           in.Count,
		Seed:            in.Seed,
		ReferenceImages: refs,
		SessionTainted:  call.Caller.Tainted,
		FreshApproval:   strings.TrimSpace(call.Caller.GrantID) != "",
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"images": formatGeneratedResults(results),
	})
}

func (o *Operations) edit(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		SourceArtifactID     string   `json:"source_artifact_id"`
		Prompt               string   `json:"prompt"`
		MaskArtifactID       string   `json:"mask_artifact_id"`
		NegativePrompt       string   `json:"negative_prompt"`
		Size                 string   `json:"size"`
		Quality              string   `json:"quality"`
		Background           string   `json:"background"`
		Count                int      `json:"count"`
		Seed                 *int64   `json:"seed"`
		Route                string   `json:"route"`
		SessionID            string   `json:"session_id"`
		ReferenceArtifactIDs []string `json:"reference_artifact_ids"`
	}
	ownerID, principalClass, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	sessionID := cmp.Or(strings.TrimSpace(in.SessionID), strings.TrimSpace(call.Caller.SessionID))
	var mask *platformimagegen.ImageInput
	if trimmed := strings.TrimSpace(in.MaskArtifactID); trimmed != "" {
		mask = &platformimagegen.ImageInput{ArtifactID: trimmed}
	}
	refs := make([]platformimagegen.ImageInput, 0, len(in.ReferenceArtifactIDs))
	for _, id := range in.ReferenceArtifactIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			refs = append(refs, platformimagegen.ImageInput{ArtifactID: trimmed})
		}
	}
	results, err := o.service.Edit(ctx, &platformimagegen.EditRequest{
		OwnerID:         ownerID,
		PrincipalClass:  principalClass,
		SessionID:       sessionID,
		TurnID:          strings.TrimSpace(call.Caller.TurnID),
		AgentID:         cmp.Or(strings.TrimSpace(call.Caller.AgentID), "main"),
		Route:           strings.TrimSpace(in.Route),
		Prompt:          in.Prompt,
		NegativePrompt:  in.NegativePrompt,
		SourceImage:     platformimagegen.ImageInput{ArtifactID: strings.TrimSpace(in.SourceArtifactID)},
		MaskImage:       mask,
		ReferenceImages: refs,
		Size:            in.Size,
		Quality:         platformimagegen.Quality(strings.TrimSpace(in.Quality)),
		Background:      in.Background,
		Count:           in.Count,
		Seed:            in.Seed,
		SessionTainted:  call.Caller.Tainted,
		FreshApproval:   strings.TrimSpace(call.Caller.GrantID) != "",
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"images": formatGeneratedResults(results),
	})
}

func (o *Operations) list(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		SessionID        string `json:"session_id"`
		ParentArtifactID string `json:"parent_artifact_id"`
		Cursor           string `json:"cursor"`
		Limit            int    `json:"limit"`
	}
	ownerID, _, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	items, nextCursor, err := o.service.List(ctx, &platformimagegen.ListFilter{
		OwnerID:          ownerID,
		SessionID:        strings.TrimSpace(in.SessionID),
		ParentArtifactID: strings.TrimSpace(in.ParentArtifactID),
		Cursor:           strings.TrimSpace(in.Cursor),
		Limit:            in.Limit,
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(items))
	for i := range items {
		rows = append(rows, provenanceSummary(&items[i]))
	}
	return operation.JSONResult(map[string]any{
		"images":      rows,
		"next_cursor": nextCursor,
	})
}

func (o *Operations) show(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID string `json:"id"`
	}
	ownerID, _, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	detail, err := o.service.GetDetail(ctx, ownerID, strings.TrimSpace(in.ID))
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":                  detail.Record.ID,
		"artifact_id":         detail.Record.ArtifactID,
		"operation":           string(detail.Record.Operation),
		"provider":            detail.Record.Provider,
		"protocol":            string(detail.Record.Protocol),
		"model_definition_id": detail.Record.ModelDefinitionID,
		"output_sha256":       detail.Record.OutputSHA256,
		"prompt_sha256":       detail.Record.PromptSHA256,
		"c2pa_status":         detail.Record.C2PAStatus,
		"signature_verified":  detail.SignatureVerified,
		"cost_micros":         detail.Record.CostMicros,
		"created_at":          detail.Record.CreatedAt.UTC().Format(time.RFC3339Nano),
		"record":              detail.Record,
		"ancestors":           detail.Ancestors,
		"children":            detail.Children,
		"image_ref":           detail.Part,
	})
}

func formatGeneratedResults(results []platformimagegen.GeneratedResult) []map[string]any {
	out := make([]map[string]any, 0, len(results))
	for i := range results {
		r := &results[i].Record
		out = append(out, map[string]any{
			"id":                  r.ID,
			"artifact_id":         r.ArtifactID,
			"parent_artifact_id":  r.ParentArtifactID,
			"mime":                r.MIME,
			"width":               r.Width,
			"height":              r.Height,
			"provider":            r.Provider,
			"model_definition_id": r.ModelDefinitionID,
			"c2pa_status":         r.C2PAStatus,
			"cost_micros":         r.CostMicros,
			"image_ref":           results[i].Part,
		})
	}
	return out
}

func provenanceSummary(r *platformimagegen.ProvenanceRecord) map[string]any {
	return map[string]any{
		"id":                  r.ID,
		"artifact_id":         r.ArtifactID,
		"operation":           string(r.Operation),
		"mime":                r.MIME,
		"width":               r.Width,
		"height":              r.Height,
		"model_definition_id": r.ModelDefinitionID,
		"c2pa_status":         r.C2PAStatus,
		"parent_artifact_id":  r.ParentArtifactID,
		"cost_micros":         r.CostMicros,
		"created_at":          r.CreatedAt.UTC().Format(time.RFC3339Nano),
	}
}
