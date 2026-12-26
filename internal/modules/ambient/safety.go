package ambient

import (
	"context"
	"strings"
	"time"
)

const (
	hostPreConditionSource = "host"
	maxPreConditionAge     = 5 * time.Minute
)

type SafetyInterlock struct {
	haltGate     ConstitutionGate
	store        *SQLiteStore
	hostVerifier HostStateVerifier
	now          func() time.Time
	maxSkew      time.Duration
}

func NewSafetyInterlock(haltGate ConstitutionGate, store *SQLiteStore, hostVerifier HostStateVerifier, now func() time.Time, maxSkew time.Duration) *SafetyInterlock {
	if now == nil {
		now = time.Now
	}
	if maxSkew <= 0 {
		maxSkew = 60 * time.Second
	}
	return &SafetyInterlock{
		haltGate:     haltGate,
		store:        store,
		hostVerifier: hostVerifier,
		now:          now,
		maxSkew:      maxSkew,
	}
}

func (s *SafetyInterlock) CheckActuation(ctx context.Context, node *NodeRecord, actuator *ActuatorDescriptor, req *ActuationRequest) error {
	if node == nil || actuator == nil || req == nil {
		return errorf(ErrorCodeInvalidArgument, "actuation safety check requires node, actuator, and request")
	}
	if req.OwnerID != "" && node.OwnerID != req.OwnerID {
		return errorf(ErrorCodeOwnerOnly, "node %q does not belong to owner", node.ID)
	}
	if s != nil && s.haltGate != nil {
		halted, err := s.haltGate.IsHalted(ctx, req.OwnerID)
		if err != nil {
			return wrapError(ErrorCodeConstitutionHalted, "constitution halt check failed", err)
		}
		if halted {
			return errorf(ErrorCodeConstitutionHalted, "actuation refused: owner constitution halt is active")
		}
	}
	if node.Status != NodeStatusActive {
		return errorf(ErrorCodeNodeInactive, "node %q is not active (status=%s)", node.ID, node.Status)
	}
	if node.AccessChoice == AccessChoiceMayLook {
		return errorf(ErrorCodeHazardClassMismatch, "node %q is configured as read-only (may_look)", node.ID)
	}
	if node.AccessChoice == AccessChoiceNotAtAll && (node.NodeClass == NodeClassSmartHome || node.AreaID != "") {
		return errorf(ErrorCodeNodeInactive, "node %q is disabled (not_at_all)", node.ID)
	}
	if !actuator.OSPermissionGranted {
		return errorf(ErrorCodeOSPermissionDenied, "actuator %q on node %q lacks OS permission", actuator.ID, node.ID)
	}

	criticalHazard := IsCriticalHazard(actuator.HazardClass) || node.AccessChoice == AccessChoiceAsksMe

	if req.DirectRule && criticalHazard {
		return errorf(ErrorCodeHazardClassMismatch, "direct_actuate rule cannot target %s actuator %q", actuator.HazardClass, actuator.ID)
	}

	if !req.Critical && criticalHazard {
		return errorf(ErrorCodeHazardClassMismatch, "ambient.actuate cannot target %s actuator %q; use ambient.actuate-critical", actuator.HazardClass, actuator.ID)
	}

	if req.Critical || criticalHazard {
		if req.StandingGrantUsed {
			return errorf(ErrorCodeFreshApprovalRequired, "critical actuation %q cannot use a standing grant", actuator.ID)
		}
		if req.Tainted && !req.FreshBiometricApproved {
			return errorf(ErrorCodeTaintedRefused, "tainted turn cannot invoke critical actuation %q without fresh owner biometric approval", actuator.ID)
		}
		if !req.FreshBiometricApproved {
			return errorf(ErrorCodeFreshApprovalRequired, "critical actuation %q requires fresh owner biometric approval", actuator.ID)
		}
		if err := s.verifyIndependentPreConditions(ctx, node.OwnerID, node.ID, req.PreConditions); err != nil {
			return err
		}
	}
	return nil
}

func (s *SafetyInterlock) verifyIndependentPreConditions(ctx context.Context, ownerID, targetNodeID string, preconditions []PreCondition) error {
	if len(preconditions) == 0 {
		return errorf(ErrorCodePreconditionFailed, "critical actuation requires at least one verified independent pre-condition")
	}
	targetNodeID = strings.TrimSpace(targetNodeID)
	nowUTC := s.now().UTC()
	for i := range preconditions {
		pc := &preconditions[i]
		src := strings.TrimSpace(pc.SourceNodeID)
		if src == "" {
			return errorf(ErrorCodePreconditionUntrusted, "pre-condition %q must specify an independent source_node_id", pc.Name)
		}
		if src == targetNodeID {
			return errorf(ErrorCodePreconditionUntrusted, "pre-condition %q cannot be self-reported by target actuator node %q", pc.Name, targetNodeID)
		}
		if src == hostPreConditionSource {
			if s.hostVerifier == nil {
				return errorf(ErrorCodePreconditionUntrusted, "host pre-condition verifier is not configured for %q", pc.Name)
			}
			ok, err := s.hostVerifier.VerifyHostPreCondition(ctx, ownerID, pc)
			if err != nil {
				return wrapError(ErrorCodePreconditionFailed, "host pre-condition verification failed", err)
			}
			if !ok {
				return errorf(ErrorCodePreconditionFailed, "host pre-condition %q failed verification", pc.Name)
			}
			continue
		}
		if s.store == nil {
			return errorf(ErrorCodePreconditionUntrusted, "cannot verify independent source node %q without node store", src)
		}
		srcNode, err := s.store.GetNode(ctx, src)
		if err != nil {
			return errorf(ErrorCodePreconditionUntrusted, "independent pre-condition source node %q is not registered", src)
		}
		if srcNode.OwnerID != ownerID || srcNode.Status != NodeStatusActive {
			return errorf(ErrorCodePreconditionUntrusted, "independent pre-condition source node %q is not an active owner node", src)
		}
		if !pc.Verified {
			return errorf(ErrorCodePreconditionFailed, "pre-condition %q is not verified", pc.Name)
		}
		if pc.VerifiedAt.IsZero() || nowUTC.Sub(pc.VerifiedAt.UTC()) > maxPreConditionAge || pc.VerifiedAt.UTC().After(nowUTC.Add(s.maxSkew)) {
			return errorf(ErrorCodePreconditionFailed, "pre-condition %q verification timestamp is stale or invalid", pc.Name)
		}
		if pc.ExpectedState != "" && pc.ActualState != pc.ExpectedState {
			return errorf(ErrorCodePreconditionFailed, "pre-condition %q failed: got %q, want %q", pc.Name, pc.ActualState, pc.ExpectedState)
		}
	}
	return nil
}
