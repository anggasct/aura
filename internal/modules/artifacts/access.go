package artifacts

import (
	"context"
	"strings"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type SessionAccess interface {
	SessionOwner(ctx context.Context, sessionID string) (ownerID string, err error)
	IsAncestorSession(ctx context.Context, sessionID, candidateAncestorID string) (bool, error)
}

func authorizeArtifactAccess(ctx context.Context, access SessionAccess, req *toolbroker.ToolRequest, artifactSessionID string) error {
	if access == nil || req == nil {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "artifact not found")
	}
	callerSessionID := strings.TrimSpace(req.SessionID)
	targetSessionID := strings.TrimSpace(artifactSessionID)
	if callerSessionID == "" || targetSessionID == "" {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "artifact not found")
	}
	if targetSessionID != callerSessionID {
		isAncestor, err := access.IsAncestorSession(ctx, callerSessionID, targetSessionID)
		if err != nil || !isAncestor {
			return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "artifact not found")
		}
	}
	callerOwner, err := access.SessionOwner(ctx, callerSessionID)
	if err != nil || strings.TrimSpace(callerOwner) == "" {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "artifact not found")
	}
	targetOwner := callerOwner
	if targetSessionID != callerSessionID {
		targetOwner, err = access.SessionOwner(ctx, targetSessionID)
		if err != nil || strings.TrimSpace(targetOwner) == "" || targetOwner != callerOwner {
			return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "artifact not found")
		}
	}
	if req.PrincipalClass == principal.ClassOwner {
		if targetOwner == principal.OwnerID {
			return nil
		}
		if req.PrincipalID != "" && targetOwner == req.PrincipalID {
			return nil
		}
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "artifact not found")
	}
	if req.PrincipalID == "" || targetOwner != req.PrincipalID {
		return toolbroker.Errorf(toolbroker.ResultPolicyDenied, "artifact not found")
	}
	return nil
}
