package telephony

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "telephony operations require non-nil service")
	}
	return &Operations{service: service}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: opStatus, Handle: o.handleStatus},
		{ID: opConfigure, Handle: o.handleConfigure},
		{ID: opCallOwner, Handle: o.handleCallOwner},
		{
			ID:            opCallOutbound,
			Handle:        o.handleCallOutbound,
			Preview:       o.previewCallOutbound,
			DynamicPolicy: o.policyCallOutbound,
		},
		{ID: opCalls, Handle: o.handleCalls},
		{ID: opTranscript, Handle: o.handleTranscript},
		{ID: opHangup, Handle: o.handleHangup},
		{ID: opTakeover, Handle: o.handleTakeover},
	}
}

func ownerIDFromCall(call *operation.Call) string {
	if call != nil && strings.TrimSpace(call.Caller.PrincipalID) != "" {
		return strings.TrimSpace(call.Caller.PrincipalID)
	}
	return "owner"
}

func (o *Operations) handleStatus(ctx context.Context, call *operation.Call) (operation.Result, error) {
	st, err := o.service.GetStatus(ctx, ownerIDFromCall(call))
	if err != nil {
		return operation.Result{}, err
	}
	return operation.JSONResult(st)
}

func (o *Operations) handleConfigure(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		OwnerPhoneE164         *string           `json:"owner_phone_e164"`
		AppCallRingTimeoutSec  *int              `json:"app_call_ring_timeout_sec"`
		PSTNFallbackEnabled    *bool             `json:"pstn_fallback_enabled"`
		QuietHoursBypassUrgent *bool             `json:"quiet_hours_bypass_urgent"`
		DefaultProviderID      *string           `json:"default_provider_id"`
		CallerIDE164           *string           `json:"caller_id_e164"`
		DisclosureName         *string           `json:"disclosure_name"`
		RecordingMode          *RecordingMode    `json:"recording_mode"`
		RecordingConsent       *RecordingConsent `json:"recording_consent"`
		MaxCallDurationSec     *int              `json:"max_call_duration_sec"`
		MaxCallUSDMicros       *int64            `json:"max_call_usd_micros"`
		MonthlyBudgetUSDMicros *int64            `json:"monthly_budget_usd_micros"`
	}
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, codedError(ErrorCodeInvalidArgument, "decode telephony.configure arguments", err)
		}
	}
	pref, err := o.service.Configure(ctx, &ConfigureRequest{
		OwnerID:                ownerIDFromCall(call),
		OwnerPhoneE164:         in.OwnerPhoneE164,
		AppCallRingTimeoutSec:  in.AppCallRingTimeoutSec,
		PSTNFallbackEnabled:    in.PSTNFallbackEnabled,
		QuietHoursBypassUrgent: in.QuietHoursBypassUrgent,
		DefaultProviderID:      in.DefaultProviderID,
		CallerIDE164:           in.CallerIDE164,
		DisclosureName:         in.DisclosureName,
		RecordingMode:          in.RecordingMode,
		RecordingConsent:       in.RecordingConsent,
		MaxCallDurationSec:     in.MaxCallDurationSec,
		MaxCallUSDMicros:       in.MaxCallUSDMicros,
		MonthlyBudgetUSDMicros: in.MonthlyBudgetUSDMicros,
	})
	if err != nil {
		return operation.Result{}, err
	}
	return operation.JSONResult(pref)
}

func (o *Operations) handleCallOwner(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Reason string `json:"reason"`
		Urgent bool   `json:"urgent"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, codedError(ErrorCodeInvalidArgument, "decode telephony.call-owner arguments", err)
	}
	effectIntentID := ""
	if call != nil {
		effectIntentID = call.EffectIntentID
	}
	rec, err := o.service.CallOwner(ctx, &OwnerCallRequest{
		OwnerID:        ownerIDFromCall(call),
		Reason:         in.Reason,
		Urgent:         in.Urgent,
		EffectIntentID: effectIntentID,
	})
	if err != nil {
		return operation.Result{}, err
	}
	return operation.JSONResult(rec)
}

func (o *Operations) previewCallOutbound(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in CallBrief
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, codedError(ErrorCodeInvalidArgument, "decode telephony.call-outbound preview arguments", err)
	}
	ownerID := ownerIDFromCall(call)
	pref, err := o.service.store.GetPreference(ctx, ownerID, &o.service.cfg)
	if err != nil {
		return operation.Preview{}, err
	}
	norm, err := o.service.guard.CheckAndNormalize(in.CalleeNumberE164)
	if err != nil {
		return operation.Preview{}, mapPlatformNumberErr(err)
	}
	in.CalleeNumberE164 = norm
	recMode := RecordingMode(strings.TrimSpace(in.RecordingMode))
	if recMode == "" {
		recMode = pref.RecordingMode
	}
	disclosureName := strings.TrimSpace(in.DisclosureName)
	if disclosureName == "" {
		disclosureName = pref.DisclosureName
	}
	script := strings.TrimSpace(in.DisclosureScript)
	if script == "" {
		script, err = BuildDisclosureScript(disclosureName, recMode)
		if err != nil {
			return operation.Preview{}, err
		}
	}
	if in.MaxDurationSeconds <= 0 || in.MaxDurationSeconds > pref.MaxCallDurationSec {
		in.MaxDurationSeconds = pref.MaxCallDurationSec
	}
	estUSD := float64(int64(in.MaxDurationSeconds)*o.service.microsPerSecond) / 1_000_000.0
	text, err := BuildOutboundApprovalPreview(&in, script, estUSD)
	if err != nil {
		return operation.Preview{}, err
	}
	digest := sha256.Sum256([]byte(text))
	return operation.Preview{
		Lines:  strings.Split(text, "\n"),
		Digest: hex.EncodeToString(digest[:]),
	}, nil
}

func denyPolicyDecision(reasonCode string, cause error) (operation.PolicyDecision, error) {
	return operation.PolicyDecision{
		Outcome:    operation.PolicyDeny,
		ReasonCode: reasonCode,
		DenyErr:    cause,
	}, nil
}

func (o *Operations) policyCallOutbound(ctx context.Context, call *operation.Call) (operation.PolicyDecision, error) {
	ownerID := ownerIDFromCall(call)
	if err := o.service.checkConstitutionHalt(ctx, ownerID); err != nil {
		return denyPolicyDecision(string(ErrorCodeConstitutionHalted), err)
	}
	prev, err := o.previewCallOutbound(ctx, call)
	if err != nil {
		return denyPolicyDecision("", err)
	}
	return operation.PolicyDecision{
		Outcome:         operation.PolicyRequireApproval,
		ReasonCode:      "outbound_call_l0_fresh_approval",
		NoStandingGrant: true,
		FreshApproval:   true,
		PreviewLines:    prev.Lines,
	}, nil
}

func (o *Operations) handleCallOutbound(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in CallBrief
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, codedError(ErrorCodeInvalidArgument, "decode telephony.call-outbound arguments", err)
	}
	grantID := ""
	sessionID := ""
	effectIntentID := ""
	if call != nil {
		grantID = call.Caller.GrantID
		sessionID = call.Caller.SessionID
		effectIntentID = call.EffectIntentID
		if grantID == "" && call.Caller.Surface == operation.SurfaceAgent && effectIntentID != "" {
			grantID = "approved:" + effectIntentID
		}
	}
	rec, err := o.service.CallOutbound(ctx, &OutboundCallRequest{
		OwnerID:         ownerIDFromCall(call),
		SessionID:       sessionID,
		Brief:           in,
		ApprovalGrantID: grantID,
		EffectIntentID:  effectIntentID,
		RecordingMode:   RecordingMode(in.RecordingMode),
	})
	if err != nil {
		return operation.Result{}, err
	}
	return operation.JSONResult(rec)
}

func (o *Operations) handleCalls(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Limit int `json:"limit"`
	}
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, codedError(ErrorCodeInvalidArgument, "decode telephony.calls arguments", err)
		}
	}
	list, err := o.service.ListCalls(ctx, ownerIDFromCall(call), in.Limit)
	if err != nil {
		return operation.Result{}, err
	}
	if list == nil {
		list = []CallRecord{}
	}
	return operation.JSONResult(map[string]any{"rows": list})
}

func (o *Operations) handleTranscript(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		CallID string `json:"call_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, codedError(ErrorCodeInvalidArgument, "decode telephony.transcript arguments", err)
	}
	turns, err := o.service.GetTranscript(ctx, ownerIDFromCall(call), in.CallID)
	if err != nil {
		return operation.Result{}, err
	}
	if turns == nil {
		turns = []TranscriptTurn{}
	}
	return operation.JSONResult(map[string]any{"rows": turns})
}

func (o *Operations) handleHangup(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		CallID string `json:"call_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, codedError(ErrorCodeInvalidArgument, "decode telephony.hangup arguments", err)
	}
	rec, err := o.service.Hangup(ctx, ownerIDFromCall(call), in.CallID)
	if err != nil {
		return operation.Result{}, err
	}
	return operation.JSONResult(rec)
}

func (o *Operations) handleTakeover(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		CallID string `json:"call_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, codedError(ErrorCodeInvalidArgument, "decode telephony.takeover arguments", err)
	}
	rec, err := o.service.Takeover(ctx, ownerIDFromCall(call), in.CallID, nil)
	if err != nil {
		return operation.Result{}, err
	}
	return operation.JSONResult(rec)
}
