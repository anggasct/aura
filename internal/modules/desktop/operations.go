package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type Operations struct {
	svc *Service
}

func NewOperations(svc *Service) *Operations {
	return &Operations{svc: svc}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: OpSessionStart, Handle: o.handleSessionStart, DynamicPolicy: o.policySessionStart},
		{ID: OpSessionStop, Handle: o.handleSessionStop, DynamicPolicy: o.policyOwnerOnly},
		{ID: OpInspect, Handle: o.handleInspect, DynamicPolicy: o.policyOwnerOnly},
		{ID: OpScreenshot, Handle: o.handleScreenshot, DynamicPolicy: o.policyOwnerOnly},
		{ID: OpNavigate, Handle: o.handleNavigate, DynamicPolicy: o.policyOwnerOnly},
		{ID: OpActBatch, Handle: o.handleActBatch, DynamicPolicy: o.policyOwnerOnly},
		{ID: OpType, Handle: o.handleType, DynamicPolicy: o.policyOwnerOnly},
		{ID: OpTypeSecret, Handle: o.handleTypeSecret, Preview: o.previewTypeSecret, DynamicPolicy: o.policyStrictL0},
		{ID: OpCommit, Handle: o.handleCommit, Preview: o.previewCommit, DynamicPolicy: o.policyStrictL0},
		{ID: OpPolicySet, Handle: o.handlePolicySet, Preview: o.previewPolicySet, DynamicPolicy: o.policyOwnerOnly},
		{ID: OpPolicyRevoke, Handle: o.handlePolicyRevoke, DynamicPolicy: o.policyOwnerOnly},
		{ID: OpAudit, Handle: o.handleAudit, DynamicPolicy: o.policyOwnerOnly},
		{ID: OpSkillCompile, Handle: o.handleSkillCompile, DynamicPolicy: o.policyOwnerOnly},
		{ID: OpPanicAll, Handle: o.handlePanicAll, DynamicPolicy: o.policyOwnerOnly},
	}
}

func (o *Operations) checkOwnerAndOrigin(call *operation.Call) (operation.PolicyDecision, bool) {
	if call == nil {
		return operation.PolicyDecision{
			Outcome:    operation.PolicyDeny,
			ReasonCode: string(ErrorCodePolicyDenied),
			DenyErr:    Errorf(ErrorCodePolicyDenied, "missing operation call context"),
		}, false
	}
	if call.Caller.Class != principal.ClassOwner {
		return operation.PolicyDecision{
			Outcome:    operation.PolicyDeny,
			ReasonCode: string(ErrorCodePolicyDenied),
			DenyErr:    Errorf(ErrorCodePolicyDenied, "desktop operations are restricted to the owner"),
		}, false
	}
	if isUnattendedOrigin(call.Caller.Origin) {
		return operation.PolicyDecision{
			Outcome:    operation.PolicyDeny,
			ReasonCode: string(ErrorCodePolicyDenied),
			DenyErr:    Errorf(ErrorCodePolicyDenied, "desktop operations are prohibited for unattended origins"),
		}, false
	}
	return operation.PolicyDecision{Outcome: operation.PolicyAllow}, true
}

func (o *Operations) policyOwnerOnly(_ context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	dec, _ := o.checkOwnerAndOrigin(call)
	return dec, nil
}

func (o *Operations) policyStrictL0(_ context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	dec, ok := o.checkOwnerAndOrigin(call)
	if !ok {
		return dec, nil
	}
	return operation.PolicyDecision{
		Outcome:         operation.PolicyRequireApproval,
		ReasonCode:      "desktop_l0_owner_approval",
		FreshApproval:   true,
		NoStandingGrant: true,
	}, nil
}

func (o *Operations) policySessionStart(ctx context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	dec, ok := o.checkOwnerAndOrigin(call)
	if !ok {
		return dec, nil
	}
	var in struct {
		Target   TargetKind `json:"target"`
		DeviceID string     `json:"device_id"`
	}
	if len(call.Input) > 0 {
		_ = json.Unmarshal(call.Input, &in)
	}
	effectiveTarget := in.Target
	if effectiveTarget == "" && o.svc != nil {
		effectiveTarget = o.svc.cfg.DefaultTarget
	}
	if effectiveTarget == TargetNode {
		previewLines := []string{"Start live desktop session on device " + in.DeviceID}
		if o.svc != nil && o.svc.nodeDirectory != nil {
			resolved, err := o.svc.ResolveStartNodeTarget(ctx, call.Caller.PrincipalID, in.DeviceID)
			if err != nil {
				code := faultCode(err)
				if code == "" {
					code = string(ErrorCodePolicyDenied)
				}
				return operation.PolicyDecision{
					Outcome:    operation.PolicyDeny,
					ReasonCode: code,
					DenyErr:    err,
				}, nil
			}
			label := resolved.DisplayName
			if label == "" {
				label = resolved.DeviceID
			}
			previewLines = []string{
				fmt.Sprintf("Start live desktop session on %s (%s, %s)", label, resolved.DeviceID, resolved.OS),
				"Pinned manifest digest: " + resolved.ManifestSHA256,
			}
			o.svc.RecordPendingStartTarget(call.Caller.PrincipalID, call.Caller.SessionID, in.DeviceID, resolved.DeviceID, resolved.ManifestSHA256)
		}
		return operation.PolicyDecision{
			Outcome:         operation.PolicyRequireApproval,
			ReasonCode:      "desktop_live_node_opt_in",
			FreshApproval:   true,
			NoStandingGrant: true,
			PreviewLines:    previewLines,
		}, nil
	}
	return operation.PolicyDecision{Outcome: operation.PolicyAllow}, nil
}

func (o *Operations) handleSessionStart(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		Target        TargetKind  `json:"target"`
		Mode          SessionMode `json:"mode"`
		TalkSessionID string      `json:"talk_session_id"`
		DeviceID      string      `json:"device_id"`
		Resolution    string      `json:"resolution"`
	}
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.session.start input")
		}
	}
	effectiveTarget := in.Target
	if effectiveTarget == "" {
		effectiveTarget = o.svc.cfg.DefaultTarget
	}
	pinnedDeviceID, pinnedManifest := o.svc.ConsumePendingStartTarget(call.Caller.PrincipalID, call.Caller.SessionID, in.DeviceID)
	if effectiveTarget == TargetNode && o.svc.nodeDirectory != nil && call.Caller.Surface == operation.SurfaceAgent && pinnedDeviceID == "" {
		return operation.Result{}, Errorf(ErrorCodePolicyDenied, "live desktop session start requires fresh pre-approval target binding")
	}
	rec, err := o.svc.StartSession(ctx, &StartSessionInput{
		OwnerID:               call.Caller.PrincipalID,
		ConversationSessionID: call.Caller.SessionID,
		Target:                in.Target,
		Mode:                  in.Mode,
		TalkSessionID:         in.TalkSessionID,
		DeviceID:              in.DeviceID,
		PinnedDeviceID:        pinnedDeviceID,
		PinnedManifestSHA256:  pinnedManifest,
		Resolution:            in.Resolution,
		FreshApproved:         true,
		Origin:                call.Caller.Origin,
		IsOwnerPersona:        call.Caller.Class == principal.ClassOwner,
	})
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		SessionID  string       `json:"session_id"`
		TargetKind TargetKind   `json:"target_kind"`
		DeviceID   string       `json:"device_id,omitempty"`
		State      SessionState `json:"state"`
		MaxSteps   int          `json:"max_steps"`
	}{
		SessionID:  rec.ID,
		TargetKind: rec.TargetKind,
		DeviceID:   rec.DeviceID,
		State:      rec.State,
		MaxSteps:   rec.MaxSteps,
	})
}

func (o *Operations) handleSessionStop(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.session.stop input")
	}
	rec, err := o.svc.StopSessionForCaller(
		ctx,
		call.Caller.PrincipalID,
		call.Caller.SessionID,
		in.SessionID,
		call.Caller.Surface == operation.SurfaceAgent,
	)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		SessionID string       `json:"session_id"`
		State     SessionState `json:"state"`
	}{SessionID: rec.ID, State: rec.State})
}

func (o *Operations) handleInspect(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.inspect input")
	}
	if err := o.svc.VerifySessionOwner(ctx, call.Caller.PrincipalID, in.SessionID); err != nil {
		return operation.Result{}, err
	}
	snap, err := o.svc.Inspect(ctx, in.SessionID)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		FocusedAppID  string                 `json:"focused_app_id"`
		FocusedWindow string                 `json:"focused_window"`
		NodeCount     int                    `json:"node_count"`
		Truncated     bool                   `json:"truncated"`
		Snapshot      *AccessibilitySnapshot `json:"snapshot"`
	}{
		FocusedAppID:  snap.FocusedAppID,
		FocusedWindow: snap.FocusedWindow,
		NodeCount:     len(snap.Nodes),
		Truncated:     snap.Truncated,
		Snapshot:      snap,
	})
}

func (o *Operations) handleScreenshot(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.screenshot input")
	}
	if err := o.svc.VerifySessionOwner(ctx, call.Caller.PrincipalID, in.SessionID); err != nil {
		return operation.Result{}, err
	}
	res, err := o.svc.Screenshot(ctx, in.SessionID)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(res)
}

func (o *Operations) handleNavigate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		SessionID    string `json:"session_id"`
		ActionKind   string `json:"action_kind"`
		NodeRefID    string `json:"node_ref_id"`
		X            int    `json:"x"`
		Y            int    `json:"y"`
		KeyCombo     string `json:"key_combo"`
		ScrollDeltaX int    `json:"scroll_delta_x"`
		ScrollDeltaY int    `json:"scroll_delta_y"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.navigate input")
	}
	if err := o.svc.VerifySessionOwner(ctx, call.Caller.PrincipalID, in.SessionID); err != nil {
		return operation.Result{}, err
	}
	if err := o.svc.Navigate(ctx, &ActionRequest{
		SessionID:      in.SessionID,
		EffectIntentID: call.EffectIntentID,
		ActionKind:     in.ActionKind,
		NodeRefID:      in.NodeRefID,
		X:              in.X,
		Y:              in.Y,
		KeyCombo:       in.KeyCombo,
		ScrollDeltaX:   in.ScrollDeltaX,
		ScrollDeltaY:   in.ScrollDeltaY,
	}); err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		SessionID string `json:"session_id"`
		Status    string `json:"status"`
	}{SessionID: in.SessionID, Status: "ok"})
}

func (o *Operations) handleActBatch(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		SessionID            string      `json:"session_id"`
		ExpectedAppID        string      `json:"expected_app_id"`
		ExpectedSnapshotHash string      `json:"expected_snapshot_hash"`
		Steps                []BatchStep `json:"steps"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.act-batch input")
	}
	if err := o.svc.VerifySessionOwner(ctx, call.Caller.PrincipalID, in.SessionID); err != nil {
		return operation.Result{}, err
	}
	res, err := o.svc.ActBatch(ctx, &ActBatchRequest{
		SessionID:            in.SessionID,
		EffectIntentID:       call.EffectIntentID,
		ExpectedAppID:        in.ExpectedAppID,
		ExpectedSnapshotHash: in.ExpectedSnapshotHash,
		Steps:                in.Steps,
	})
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(res)
}

func (o *Operations) handleType(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		SessionID string `json:"session_id"`
		NodeRefID string `json:"node_ref_id"`
		Text      string `json:"text"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.type input")
	}
	if err := o.svc.VerifySessionOwner(ctx, call.Caller.PrincipalID, in.SessionID); err != nil {
		return operation.Result{}, err
	}
	if err := o.svc.Type(ctx, &ActionRequest{
		SessionID:      in.SessionID,
		EffectIntentID: call.EffectIntentID,
		ActionKind:     "type",
		NodeRefID:      in.NodeRefID,
		Text:           in.Text,
	}); err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		SessionID string `json:"session_id"`
		Status    string `json:"status"`
	}{SessionID: in.SessionID, Status: "ok"})
}

func previewDigest(lines ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

func (o *Operations) previewTypeSecret(_ context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		SessionID string `json:"session_id"`
		NodeRefID string `json:"node_ref_id"`
		SecretRef string `json:"secret_ref"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.type_secret preview input")
	}
	lines := []string{
		fmt.Sprintf("Inject vault secret %s into element %s (session %s)", in.SecretRef, in.NodeRefID, in.SessionID),
	}
	return operation.Preview{
		Lines:  lines,
		Digest: previewDigest(lines...),
	}, nil
}

func (o *Operations) handleTypeSecret(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		SessionID string `json:"session_id"`
		NodeRefID string `json:"node_ref_id"`
		SecretRef string `json:"secret_ref"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.type_secret input")
	}
	if err := o.svc.VerifySessionOwner(ctx, call.Caller.PrincipalID, in.SessionID); err != nil {
		return operation.Result{}, err
	}
	if err := o.svc.TypeSecret(ctx, &TypeSecretInput{
		SessionID:      in.SessionID,
		EffectIntentID: call.EffectIntentID,
		NodeRefID:      in.NodeRefID,
		SecretRef:      in.SecretRef,
		FreshApproved:  true,
	}); err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		SessionID string `json:"session_id"`
		Status    string `json:"status"`
	}{SessionID: in.SessionID, Status: "ok"})
}

func (o *Operations) previewCommit(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		SessionID  string `json:"session_id"`
		ActionKind string `json:"action_kind"`
		NodeRefID  string `json:"node_ref_id"`
		X          int    `json:"x"`
		Y          int    `json:"y"`
		KeyCombo   string `json:"key_combo"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.commit preview input")
	}
	target := in.NodeRefID
	if target == "" {
		target = fmt.Sprintf("(%d,%d)", in.X, in.Y)
	}
	lines := []string{
		fmt.Sprintf("Execute desktop commit %s on %s (session %s)", in.ActionKind, target, in.SessionID),
	}
	var digest string
	if o.svc != nil {
		if err := o.svc.VerifySessionOwner(ctx, call.Caller.PrincipalID, in.SessionID); err != nil {
			return operation.Preview{}, err
		}
		artID, prevDigest, rect, err := o.svc.BuildCommitPreviewArtifact(ctx, &ActionRequest{
			SessionID:  in.SessionID,
			ActionKind: in.ActionKind,
			NodeRefID:  in.NodeRefID,
			X:          in.X,
			Y:          in.Y,
			KeyCombo:   in.KeyCombo,
		})
		if err != nil {
			return operation.Preview{}, err
		}
		digest = prevDigest
		if artID != "" {
			lines = append(lines, "Masked crosshair screenshot artifact: "+artID)
		}
		lines = append(lines, fmt.Sprintf("Target bounds: (%d,%d)-(%d,%d)", rect.Min.X, rect.Min.Y, rect.Max.X, rect.Max.Y))
		if rectMeta, mErr := json.Marshal(struct {
			PreviewArtifactID string     `json:"preview_artifact_id,omitempty"`
			TargetRect        TargetRect `json:"target_rect"`
		}{
			PreviewArtifactID: artID,
			TargetRect: TargetRect{
				X:      rect.Min.X,
				Y:      rect.Min.Y,
				Width:  rect.Dx(),
				Height: rect.Dy(),
			},
		}); mErr == nil {
			lines = append(lines, "target_metadata:"+string(rectMeta))
		}
	}
	if digest == "" {
		digest = previewDigest(lines...)
	}
	return operation.Preview{
		Lines:  lines,
		Digest: digest,
	}, nil
}

func (o *Operations) handleCommit(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		SessionID  string `json:"session_id"`
		ActionKind string `json:"action_kind"`
		NodeRefID  string `json:"node_ref_id"`
		X          int    `json:"x"`
		Y          int    `json:"y"`
		KeyCombo   string `json:"key_combo"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.commit input")
	}
	if err := o.svc.VerifySessionOwner(ctx, call.Caller.PrincipalID, in.SessionID); err != nil {
		return operation.Result{}, err
	}
	if err := o.svc.Commit(ctx, &CommitActionInput{
		Action: ActionRequest{
			SessionID:      in.SessionID,
			EffectIntentID: call.EffectIntentID,
			ActionKind:     in.ActionKind,
			NodeRefID:      in.NodeRefID,
			X:              in.X,
			Y:              in.Y,
			KeyCombo:       in.KeyCombo,
		},
		FreshApproved: true,
	}); err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		SessionID string `json:"session_id"`
		Status    string `json:"status"`
	}{SessionID: in.SessionID, Status: "ok"})
}

func (o *Operations) previewPolicySet(_ context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		DeviceID               string   `json:"device_id"`
		AllowedApps            []string `json:"allowed_apps"`
		SensitiveApps          []string `json:"sensitive_apps"`
		BuiltinDenylistEnabled *bool    `json:"builtin_denylist_enabled"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.policy.set preview input")
	}
	builtinEnabled := true
	if in.BuiltinDenylistEnabled != nil {
		builtinEnabled = *in.BuiltinDenylistEnabled
	}
	lines := []string{
		fmt.Sprintf("Enable live desktop control on %s for apps: %s", in.DeviceID, strings.Join(in.AllowedApps, ", ")),
	}
	if len(in.SensitiveApps) > 0 {
		lines = append(lines, "Always masked apps: "+strings.Join(in.SensitiveApps, ", "))
	}
	if !builtinEnabled {
		lines = append(lines, "WARNING: built-in password manager and incognito privacy shield will be disabled")
	}
	return operation.Preview{
		Lines:  lines,
		Digest: previewDigest(lines...),
	}, nil
}

func (o *Operations) handlePolicySet(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		DeviceID               string   `json:"device_id"`
		AllowedApps            []string `json:"allowed_apps"`
		SensitiveApps          []string `json:"sensitive_apps"`
		BuiltinDenylistEnabled *bool    `json:"builtin_denylist_enabled"`
		ManifestSHA256         string   `json:"manifest_sha256"`
		PanicHotkey            string   `json:"panic_hotkey"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.policy.set input")
	}
	pol, err := o.svc.SetNodePolicy(ctx, &NodePolicy{
		DeviceID:               in.DeviceID,
		OwnerID:                call.Caller.PrincipalID,
		OwnerEnabled:           true,
		AllowedApps:            in.AllowedApps,
		SensitiveApps:          in.SensitiveApps,
		BuiltinDenylistEnabled: in.BuiltinDenylistEnabled,
		ManifestSHA256:         in.ManifestSHA256,
		RequireScreenUnlocked:  true,
		PanicHotkey:            in.PanicHotkey,
		ApprovedBy:             call.Caller.PrincipalID,
	})
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(pol)
}

func (o *Operations) handlePolicyRevoke(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		DeviceID string `json:"device_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.policy.revoke input")
	}
	if err := o.svc.RevokeNodePolicyForOwner(ctx, call.Caller.PrincipalID, in.DeviceID); err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		DeviceID string `json:"device_id"`
		Revoked  bool   `json:"revoked"`
	}{DeviceID: in.DeviceID, Revoked: true})
}

func (o *Operations) handleAudit(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		SessionID string `json:"session_id"`
		Limit     int    `json:"limit"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.audit input")
	}
	if in.Limit <= 0 {
		in.Limit = 100
	}
	entries, err := o.svc.ListAuditForOwner(ctx, call.Caller.PrincipalID, in.SessionID, in.Limit)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(struct {
		SessionID string             `json:"session_id"`
		Entries   []ActionAuditEntry `json:"entries"`
	}{SessionID: in.SessionID, Entries: entries})
}

func (o *Operations) handleSkillCompile(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		SessionID   string `json:"session_id"`
		SkillName   string `json:"skill_name"`
		Description string `json:"description"`
		ForceNew    bool   `json:"force_new"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.skill.compile input")
	}
	res, err := o.svc.CompileSkill(ctx, &CompileSkillInput{
		OwnerID:     call.Caller.PrincipalID,
		SessionID:   in.SessionID,
		SkillName:   in.SkillName,
		Description: in.Description,
		ForceNew:    in.ForceNew,
	})
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(res)
}

func (o *Operations) handlePanicAll(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if o.svc == nil {
		return operation.Result{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, Wrapf(ErrorCodeInvalidArgument, err, "decode desktop.panic-all input")
		}
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "owner global panic stop"
	}
	res, err := o.svc.AbortAllActiveSessions(ctx, call.Caller.PrincipalID, reason)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(res)
}

func marshalResult(v any) (operation.Result, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return operation.Result{}, Wrapf(ErrorCodeBackendFailed, err, "encode desktop operation result")
	}
	return operation.Result{Data: raw}, nil
}
