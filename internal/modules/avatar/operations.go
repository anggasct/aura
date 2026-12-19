package avatar

import (
	"cmp"
	"context"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "avatar service must not be nil")
	}
	return &Operations{service: service}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationListPresets, Handle: o.listPresets},
		{ID: operationGet, Handle: o.get},
		{ID: operationSet, Handle: o.set},
		{ID: operationClear, Handle: o.clear},
		{ID: operationRecordConsent, Handle: o.recordConsent},
		{ID: operationRevokeConsent, Handle: o.revokeConsent},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func callerOwnerID(call *operation.Call) (string, error) {
	if call == nil {
		return "", errorf(ErrorCodeForbidden, "avatar caller is required")
	}
	if call.Caller.Surface != operation.SurfaceCLI && call.Caller.Class != principal.ClassOwner {
		return "", errorf(ErrorCodeForbidden, "avatar operations are owner-only")
	}
	return cmp.Or(strings.TrimSpace(call.Caller.PrincipalID), principal.OwnerID), nil
}

func (o *Operations) ready(call *operation.Call, into any) (string, error) {
	if o == nil || o.service == nil {
		return "", moduleFailure(errorf(ErrorCodeUnavailable, "avatar module is unavailable"))
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return "", moduleFailure(err)
	}
	if into != nil {
		if err := call.Decode(into); err != nil {
			return "", err
		}
	}
	return ownerID, nil
}

func (o *Operations) listPresets(_ context.Context, call *operation.Call) (operation.Result, error) {
	if _, err := o.ready(call, nil); err != nil {
		return operation.Result{}, err
	}
	presets := o.service.ListPresets()
	rows := make([]map[string]any, 0, len(presets))
	for i := range presets {
		p := &presets[i]
		rows = append(rows, map[string]any{
			"id":              p.ID,
			"name":            p.Name,
			"description":     p.Description,
			"kind":            p.Kind,
			"default_accent":  p.DefaultAccent,
			"default_scope":   p.DefaultScope,
			"default_quality": p.DefaultQuality,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) get(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		AgentID string `json:"agent_id"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	profile, err := o.service.GetProfile(ctx, ownerID, in.AgentID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(profileToMap(&profile))
}

func (o *Operations) set(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in SetProfileRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	var saved Profile
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		profile, txErr := o.service.setProfileDB(txCtx, ownerID, &in)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		saved = profile
		return operation.JSONResult(profileToMap(&profile))
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	o.service.broadcastProfile(ownerID, &saved)
	return result, nil
}

func (o *Operations) clear(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in ClearProfileRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	var saved Profile
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		profile, txErr := o.service.clearProfileDB(txCtx, ownerID, &in)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		saved = profile
		return operation.JSONResult(map[string]any{
			"agent_id":      profile.AgentID,
			"preset_id":     profile.PresetID,
			"display_scope": profile.DisplayScope,
			"version":       profile.Version,
			"updated_at":    formatTime(profile.UpdatedAt),
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	o.service.broadcastProfile(ownerID, &saved)
	return result, nil
}

func (o *Operations) recordConsent(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in RecordConsentRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		rec, txErr := o.service.RecordConsent(txCtx, ownerID, &in)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		return operation.JSONResult(map[string]any{
			"id":                       rec.ID,
			"subject_type":             rec.SubjectType,
			"subject_label":            rec.SubjectLabel,
			"consent_statement_sha256": rec.ConsentStatementSHA256,
			"owner_device_id":          rec.OwnerDeviceID,
			"owner_signature_alg":      rec.OwnerSignatureAlg,
			"biometric_verified":       rec.BiometricVerified,
			"granted_at":               formatTime(rec.GrantedAt),
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	return result, nil
}

func (o *Operations) revokeConsent(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ConsentID string `json:"consent_id"`
	}
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	var affected []Profile
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		rec, resetProfiles, txErr := o.service.revokeConsentDB(txCtx, ownerID, in.ConsentID)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		affected = resetProfiles
		agentIDs := make([]string, 0, len(resetProfiles))
		for i := range resetProfiles {
			agentIDs = append(agentIDs, resetProfiles[i].AgentID)
		}
		return operation.JSONResult(map[string]any{
			"id":              rec.ID,
			"revoked_at":      formatTime(rec.RevokedAt),
			"reset_agent_ids": agentIDs,
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	for i := range affected {
		o.service.broadcastProfile(ownerID, &affected[i])
	}
	return result, nil
}

func profileToMap(p *Profile) map[string]any {
	return map[string]any{
		"agent_id":       p.AgentID,
		"preset_id":      p.PresetID,
		"display_scope":  p.DisplayScope,
		"render_quality": p.RenderQuality,
		"accent_token":   p.AccentToken,
		"likeness_class": p.LikenessClass,
		"consent_id":     p.ConsentID,
		"rig_manifest":   p.RigManifest,
		"version":        p.Version,
		"updated_at":     formatTime(p.UpdatedAt),
	}
}
