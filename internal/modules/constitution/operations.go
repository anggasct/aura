package constitution

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "constitution service must not be nil")
	}
	return &Operations{service: service}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationShow, Handle: o.show},
		{ID: operationSet, Handle: o.set, Preview: o.previewSet},
		{ID: operationHalt, Handle: o.halt},
		{ID: operationResume, Handle: o.resume, Preview: o.previewResume},
		{ID: operationTrustStatus, Handle: o.trustStatus},
		{ID: operationTrustPromote, Handle: o.trustPromote, Preview: o.previewTrustPromote},
		{ID: operationEstateConfigure, Handle: o.estateConfigure, Preview: o.previewEstateConfigure},
		{ID: operationEstateCheckin, Handle: o.estateCheckin, Preview: o.previewEstateCheckin},
		{ID: operationEstateRecover, Handle: o.estateRecover, Preview: o.previewEstateRecover},
	}
}

func (o *Operations) LimitsBindings() []operation.Binding {
	return []operation.Binding{
		{ID: OperationLimitsUnderstand, Handle: o.limitsUnderstand},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func isPreEffectCode(code ErrorCode) bool {
	switch code {
	case ErrorCodeInvalidArgument,
		ErrorCodeNotFound,
		ErrorCodeForbidden,
		ErrorCodeConflict,
		ErrorCodeUnavailable,
		ErrorCodeRollbackDetected,
		ErrorCodeHalted,
		ErrorCodeDenied,
		ErrorCodeSignatureInvalid,
		ErrorCodeEstateQuorumError,
		ErrorCodeEstateQuorumRequired,
		ErrorCodeMixedChangeSplitRequired,
		ErrorCodeLocalOnlyNoModel,
		ErrorCodeCurrencyMismatch,
		ErrorCodeRecipientUnverifiable,
		ErrorCodeGroupUnverifiable,
		ErrorCodeImmediateHostOnly:
		return true
	default:
		return false
	}
}

func preEffectFailure(err error) error {
	if code, ok := fault.CodeOf[ErrorCode](err); ok && isPreEffectCode(code) {
		return operation.NotPerformed(code, operation.RenderedOnce[ErrorCode](err))
	}
	return operation.ModuleFailure[ErrorCode](err)
}

func canonicalPreviewDigest(v any) (string, error) {
	raw, err := CanonicalJSON(v)
	if err != nil {
		return "", err
	}
	return sha256Hex(raw), nil
}

func escapeStrings(items []string) string {
	escaped := make([]string, 0, len(items))
	for _, s := range items {
		escaped = append(escaped, tools.EscapeDisplayText(s))
	}
	return "[" + strings.Join(escaped, ", ") + "]"
}

const verifiedAppBiometricChannel = "app"

func isAppBiometricPreviewCaller(call *operation.Call) bool {
	if call == nil {
		return false
	}
	return call.Caller.Surface == operation.SurfaceChat &&
		call.Caller.Class == principal.ClassOwner &&
		call.Caller.Direct &&
		!call.Caller.Tainted &&
		strings.TrimSpace(call.Caller.GrantID) == "" &&
		strings.TrimSpace(call.Caller.Channel) == verifiedAppBiometricChannel
}

func hasVerifiedAppBiometricUnlock(call *operation.Call, requireConfirmationCode bool) bool {
	if !isAppBiometricPreviewCaller(call) {
		return false
	}
	if strings.TrimSpace(call.PreviewDigest) == "" {
		return false
	}
	if requireConfirmationCode && strings.TrimSpace(call.Confirmation) == "" {
		return false
	}
	return true
}

func callerOwnerID(call *operation.Call) (string, error) {
	if call == nil {
		return "", errorf(ErrorCodeForbidden, "constitution caller is required")
	}
	if call.Caller.Surface != operation.SurfaceCLI && call.Caller.Class != principal.ClassOwner {
		return "", errorf(ErrorCodeForbidden, "constitution operations are owner-only")
	}
	return cmp.Or(strings.TrimSpace(call.Caller.PrincipalID), principal.OwnerID), nil
}

func (o *Operations) ready(call *operation.Call, into any) (string, error) {
	if o == nil || o.service == nil {
		return "", preEffectFailure(errorf(ErrorCodeUnavailable, "constitution module is unavailable"))
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return "", preEffectFailure(err)
	}
	if into != nil {
		if err := call.Decode(into); err != nil {
			return "", err
		}
	}
	return ownerID, nil
}

func (o *Operations) show(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := o.ready(call, nil)
	if err != nil {
		return operation.Result{}, err
	}
	res, err := o.service.Show(ctx, ownerID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(res)
}

func (o *Operations) previewSet(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in SetRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	res, err := o.service.PreviewSet(ctx, ownerID, &in)
	if err != nil {
		return operation.Preview{}, preEffectFailure(err)
	}
	digest, err := canonicalPreviewDigest(map[string]any{
		"op":                  operationSet,
		"owner_id":            ownerID,
		"version":             res.Version,
		"prev_version_sha256": res.PrevVersionSHA256,
		"document_sha256":     res.DocumentSHA256,
		"sig_alg":             res.SigAlg,
		"signer_key_id":       res.SignerKeyID,
		"signature_b64":       strings.TrimSpace(in.SignatureB64),
	})
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	return operation.Preview{
		Lines:  []string{fmt.Sprintf("would append signed owner constitution v%d (sha256=%s)", res.Version, res.DocumentSHA256[:12])},
		Digest: digest,
	}, nil
}

func (o *Operations) limitsUnderstand(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in UnderstandLimitRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	if call.Caller.Tainted || strings.TrimSpace(call.Caller.GrantID) != "" {
		return operation.Result{}, preEffectFailure(errorf(ErrorCodeForbidden, "limits.understand is restricted to direct non-tainted owner callers"))
	}
	res, err := o.service.UnderstandLimit(ctx, ownerID, &in)
	if err != nil {
		return operation.Result{}, preEffectFailure(err)
	}
	return operation.JSONResult(res)
}

func (o *Operations) set(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in SetRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	if in.Immediate {
		if call.Caller.Surface != operation.SurfaceCLI {
			return operation.Result{}, preEffectFailure(errorf(ErrorCodeImmediateHostOnly, "immediate constitution override is only permitted on the local host terminal CLI"))
		}
		out, immErr := o.service.SetConstitutionImmediate(ctx, ownerID, &in)
		if immErr != nil {
			return operation.Result{}, preEffectFailure(immErr)
		}
		return operation.JSONResult(out)
	}
	_, currentDoc, headErr := o.service.loadVerifiedHead(ctx, ownerID)
	if headErr != nil {
		return operation.Result{}, preEffectFailure(headErr)
	}
	doc := normalizeDocument(&in.Document)
	diff := ClassifyConstitutionDiff(currentDoc, &doc)
	if diff.Kind == DiffLoosening || diff.Kind == DiffMixed {
		applied, appErr := o.service.ApplyLimits(ctx, ownerID, &ApplyLimitsRequest{
			Document:     doc,
			SigAlg:       in.SigAlg,
			SignerKeyID:  in.SignerKeyID,
			SignatureB64: in.SignatureB64,
		})
		if appErr != nil {
			return operation.Result{}, preEffectFailure(appErr)
		}
		out := SetResult{
			OwnerID:        ownerID,
			DocumentSHA256: applied.DocumentSHA256,
			CreatedAt:      applied.CreatedAt,
			Status:         applied.Status,
			EffectiveAt:    applied.EffectiveAt,
		}
		if applied.Pending != nil {
			out.PendingChangeID = applied.Pending.ID
			out.SigAlg = applied.Pending.SigAlg
			out.SignerKeyID = applied.Pending.SignerKeyID
		}
		return operation.JSONResult(out)
	}
	var out SetResult
	applied := false
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		var txErr error
		out, txErr = o.service.SetConstitutionTx(txCtx, ownerID, &in)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		applied = true
		return operation.JSONResult(out)
	})
	if err != nil {
		return res, preEffectFailure(err)
	}
	if !applied {
		return res, nil
	}
	if aErr := o.service.SyncConstitutionAnchor(ownerID, out.Version, out.DocumentSHA256, out.SignerKeyID); aErr != nil {
		return res, moduleFailure(aErr)
	}
	o.service.activateOnFirstSignedLimit(ctx, out.Version)
	o.service.notifyChange(ctx)
	return res, nil
}

func (o *Operations) halt(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in HaltRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	var out HaltResult
	var signerKeyID string
	applied := false
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		var txErr error
		out, signerKeyID, txErr = o.service.HaltTx(txCtx, ownerID, &in)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		applied = true
		return operation.JSONResult(out)
	})
	if err != nil {
		return res, preEffectFailure(err)
	}
	if !applied {
		return res, nil
	}
	if aErr := o.service.SyncHaltAnchor(ownerID, out.EventID, out.Seq, HaltEventHalt, signerKeyID); aErr != nil {
		return res, moduleFailure(aErr)
	}
	o.service.CancelInFlightPostHalt(ctx, ownerID, out.Reason, &out)
	return operation.JSONResult(out)
}

func (o *Operations) previewResume(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in ResumeRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	if strings.TrimSpace(in.SignatureB64) == "" && !isAppBiometricPreviewCaller(call) {
		return operation.Preview{}, preEffectFailure(errorf(ErrorCodeSignatureInvalid, "resume requires an explicit owner biometric signature"))
	}
	res, err := o.service.PreviewResume(ctx, ownerID, &in)
	if err != nil {
		return operation.Preview{}, preEffectFailure(err)
	}
	digest, err := canonicalPreviewDigest(map[string]any{
		"op":              operationResume,
		"owner_id":        ownerID,
		"halt_event_id":   strings.TrimSpace(in.HaltEventID),
		"challenge_nonce": strings.TrimSpace(in.ChallengeNonce),
		"sig_alg":         strings.TrimSpace(in.SigAlg),
		"signer_key_id":   strings.TrimSpace(in.SignerKeyID),
		"signature_b64":   strings.TrimSpace(in.SignatureB64),
		"reason":          strings.TrimSpace(in.Reason),
	})
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	signerLabel := cmp.Or(res.SignerKeyID, "owner biometric unlock")
	return operation.Preview{
		Lines: []string{
			fmt.Sprintf("would resume from halt %s with biometric signature by %s",
				tools.EscapeDisplayText(res.HaltEventID),
				tools.EscapeDisplayText(signerLabel)),
		},
		Digest: digest,
	}, nil
}

func (o *Operations) resume(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in ResumeRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	allowVerifiedBiometricSign := hasVerifiedAppBiometricUnlock(call, true)
	var out ResumeResult
	applied := false
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		var txErr error
		out, txErr = o.service.resumeTxWithAuthority(txCtx, ownerID, &in, allowVerifiedBiometricSign)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		applied = true
		return operation.JSONResult(out)
	})
	if err != nil {
		return res, preEffectFailure(err)
	}
	if !applied {
		return res, nil
	}
	if aErr := o.service.SyncHaltAnchor(ownerID, out.EventID, out.Seq, HaltEventResume, out.SignerKeyID); aErr != nil {
		return res, moduleFailure(aErr)
	}
	return res, nil
}

func (o *Operations) trustStatus(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := o.ready(call, nil)
	if err != nil {
		return operation.Result{}, err
	}
	rows, err := o.service.TrustStatus(ctx, ownerID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) previewTrustPromote(_ context.Context, call *operation.Call) (operation.Preview, error) {
	var in TrustPromoteRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	if strings.TrimSpace(in.SignatureB64) == "" && !isAppBiometricPreviewCaller(call) {
		return operation.Preview{}, preEffectFailure(errorf(ErrorCodeSignatureInvalid, "trust promotion requires an explicit owner cryptographic signature"))
	}
	digest, err := canonicalPreviewDigest(map[string]any{
		"op":              operationTrustPromote,
		"owner_id":        ownerID,
		"operation_class": strings.TrimSpace(in.OperationClass),
		"target_level":    strings.TrimSpace(in.TargetLevel),
		"replay_passed":   in.ReplayPassed,
		"sig_alg":         strings.TrimSpace(in.SigAlg),
		"signer_key_id":   strings.TrimSpace(in.SignerKeyID),
		"signature_b64":   strings.TrimSpace(in.SignatureB64),
		"promoted_at":     strings.TrimSpace(in.PromotedAt),
	})
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	return operation.Preview{
		Lines: []string{
			fmt.Sprintf("would promote operation class %q to %s",
				tools.EscapeDisplayText(in.OperationClass),
				tools.EscapeDisplayText(in.TargetLevel)),
		},
		Digest: digest,
	}, nil
}

func (o *Operations) trustPromote(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in TrustPromoteRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	allowVerifiedBiometricSign := hasVerifiedAppBiometricUnlock(call, false)
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		out, txErr := o.service.trustPromoteWithAuthority(txCtx, ownerID, &in, allowVerifiedBiometricSign)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		return operation.JSONResult(out)
	})
	if err != nil {
		return res, preEffectFailure(err)
	}
	return res, nil
}

func (o *Operations) previewEstateConfigure(_ context.Context, call *operation.Call) (operation.Preview, error) {
	var in EstateConfigureRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	postMortem := strings.TrimSpace(in.PostMortemSimulation)
	if postMortem == "" {
		postMortem = PostMortemForbid
	}
	digest, err := canonicalPreviewDigest(map[string]any{
		"op":                     operationEstateConfigure,
		"owner_id":               ownerID,
		"threshold_k":            in.ThresholdK,
		"total_n":                in.TotalN,
		"dead_man_window_days":   in.DeadManWindowDays,
		"preserve_circles":       in.PreserveCircles,
		"shred_circles":          in.ShredCircles,
		"post_mortem_simulation": postMortem,
		"sig_alg":                strings.TrimSpace(in.SigAlg),
		"signer_key_id":          strings.TrimSpace(in.SignerKeyID),
		"signature_b64":          strings.TrimSpace(in.SignatureB64),
	})
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	return operation.Preview{
		Lines: []string{
			fmt.Sprintf("would configure %d-of-%d Shamir estate policy (preserve=%s, shred=%s, dead_man_days=%d, post_mortem=%s)",
				in.ThresholdK, in.TotalN, escapeStrings(in.PreserveCircles), escapeStrings(in.ShredCircles), in.DeadManWindowDays, tools.EscapeDisplayText(postMortem)),
		},
		Digest: digest,
	}, nil
}

func (o *Operations) estateConfigure(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in EstateConfigureRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		out, txErr := o.service.ConfigureEstate(txCtx, ownerID, &in)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		return operation.JSONResult(out)
	})
	if err != nil {
		return res, preEffectFailure(err)
	}
	return res, nil
}

func (o *Operations) previewEstateCheckin(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in EstateCheckinRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	if _, err := o.service.PreviewEstateCheckin(ctx, ownerID, &in); err != nil {
		return operation.Preview{}, preEffectFailure(err)
	}
	digest, err := canonicalPreviewDigest(map[string]any{
		"op":              operationEstateCheckin,
		"owner_id":        ownerID,
		"challenge_nonce": strings.TrimSpace(in.ChallengeNonce),
	})
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	return operation.Preview{
		Lines: []string{
			fmt.Sprintf("would confirm owner check-in for %s and reset estate dead-man switch to idle", tools.EscapeDisplayText(ownerID)),
		},
		Digest: digest,
	}, nil
}

func (o *Operations) estateCheckin(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in EstateCheckinRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		out, txErr := o.service.EstateCheckinTx(txCtx, ownerID, &in)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		return operation.JSONResult(out)
	})
	if err != nil {
		return res, preEffectFailure(err)
	}
	return res, nil
}

func (o *Operations) previewEstateRecover(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in EstateRecoverRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	res, err := o.service.PreviewEstateRecover(ctx, ownerID, &in)
	if err != nil {
		return operation.Preview{}, preEffectFailure(err)
	}
	commitments := make([]string, 0, len(in.Shares))
	for i := range in.Shares {
		commitments = append(commitments, fmt.Sprintf("%d:%s", in.Shares[i].ShareIndex, in.Shares[i].CommitmentSHA256))
	}
	digest, err := canonicalPreviewDigest(map[string]any{
		"op":                operationEstateRecover,
		"owner_id":          ownerID,
		"policy_sha256":     res.PolicySHA256,
		"export_path":       strings.TrimSpace(in.ExportPath),
		"share_commitments": commitments,
	})
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	return operation.Preview{
		Lines: []string{
			fmt.Sprintf("would execute %d-share estate recovery: shred %s, export %s, and halt agent",
				len(in.Shares), escapeStrings(res.ShreddedCircles), escapeStrings(res.PreservedCircles)),
		},
		Digest: digest,
	}, nil
}

func (o *Operations) estateRecover(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in EstateRecoverRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	out, err := o.service.EstateRecover(ctx, ownerID, &in)
	if err != nil {
		return operation.Result{}, preEffectFailure(err)
	}
	return operation.JSONResult(out)
}
