package mesh

import (
	"cmp"
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "mesh service must not be nil")
	}
	return &Operations{service: service}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationStatus, Handle: o.status},
		{ID: operationPeersList, Handle: o.peersList},
		{ID: operationPeersApprove, Handle: o.peersApprove, Preview: o.previewPeersApprove},
		{ID: operationPeersRevoke, Handle: o.peersRevoke, Preview: o.previewPeersRevoke},
		{ID: operationSyncNow, Handle: o.syncNow},
		{ID: operationFailover, Handle: o.failover, Preview: o.previewFailover},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func isPreEffectRefusal(code ErrorCode) bool {
	switch code {
	case ErrorCodeInvalidArgument,
		ErrorCodeNotFound,
		ErrorCodeForbidden,
		ErrorCodeVerificationFailed,
		ErrorCodeUnsupportedSuite,
		ErrorCodePeerRevoked,
		ErrorCodeQuorumRequired,
		ErrorCodeStaleFencingEpoch:
		return true
	default:
		return false
	}
}

func externalFailure(err error) error {
	if code, ok := fault.CodeOf[ErrorCode](err); ok && isPreEffectRefusal(code) {
		return operation.NotPerformed(code, err)
	}
	return moduleFailure(err)
}

func callerOwnerID(call *operation.Call) (string, error) {
	if call == nil {
		return "", errorf(ErrorCodeForbidden, "mesh caller is required")
	}
	if call.Caller.Surface != operation.SurfaceCLI && call.Caller.Class != principal.ClassOwner {
		return "", errorf(ErrorCodeForbidden, "mesh operations are owner-only")
	}
	return cmp.Or(strings.TrimSpace(call.Caller.PrincipalID), principal.OwnerID), nil
}

func (o *Operations) ready(call *operation.Call, into any) (string, error) {
	if o == nil || o.service == nil {
		return "", moduleFailure(errorf(ErrorCodeUnavailable, "mesh module is unavailable"))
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

func (o *Operations) status(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := o.ready(call, nil)
	if err != nil {
		return operation.Result{}, err
	}
	snap, err := o.service.Status(ctx, ownerID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(snap)
}

func (o *Operations) peersList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := o.ready(call, nil)
	if err != nil {
		return operation.Result{}, err
	}
	peers, err := o.service.ListPeers(ctx, ownerID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(peers))
	for i := range peers {
		rows = append(rows, map[string]any{
			"node_id":            peers[i].NodeID,
			"name":               peers[i].Name,
			"role":               peers[i].Role,
			"sig_alg":            peers[i].SigAlg,
			"pubkey_sig_b64":     peers[i].PubKeySigB64,
			"kem_alg":            peers[i].KEMAlg,
			"pubkey_kem_b64":     peers[i].PubKeyKEMB64,
			"pubkey_fingerprint": sha256Hex([]byte(peers[i].PubKeySigB64)),
			"status":             peers[i].Status,
			"endpoint":           peers[i].Endpoint,
			"last_sync_at":       peers[i].LastSyncAt,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) previewPeersApprove(_ context.Context, call *operation.Call) (operation.Preview, error) {
	var in ApprovePeerRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	role := cmp.Or(in.Role, RoleStandby)
	sigAlg := cmp.Or(in.SigAlg, SigAlgEd25519)
	kemAlg := cmp.Or(in.KEMAlg, KEMAlgX25519)
	return operation.Preview{
		Lines:  []string{fmt.Sprintf("would approve mesh peer %s (%s, role=%s, sig=%s, kem=%s)", in.NodeID, in.Name, role, sigAlg, kemAlg)},
		Digest: formatDigest("approve", ownerID, in.NodeID, in.Name, role, sigAlg, kemAlg, in.PubKeySigB64, in.PubKeyKEMB64, in.Endpoint),
	}, nil
}

func (o *Operations) peersApprove(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in ApprovePeerRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		peer, txErr := o.service.ApprovePeer(txCtx, ownerID, &in)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		return operation.JSONResult(map[string]any{
			"node_id": peer.NodeID,
			"name":    peer.Name,
			"role":    peer.Role,
			"sig_alg": peer.SigAlg,
			"kem_alg": peer.KEMAlg,
			"status":  peer.Status,
		})
	})
	if err != nil {
		return res, moduleFailure(err)
	}
	return res, nil
}

func verifiedAppOwnerUnlock(call *operation.Call) bool {
	if call == nil {
		return false
	}
	return call.Caller.Surface == operation.SurfaceChat &&
		call.Caller.Channel == "app" &&
		call.Caller.Class == principal.ClassOwner &&
		call.Caller.Direct &&
		!call.Caller.Tainted &&
		call.Caller.GrantID == "" &&
		strings.TrimSpace(call.PreviewDigest) != ""
}

func (o *Operations) previewPeersRevoke(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in RevokePeerRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	peer, err := o.service.Store().GetPeer(ctx, ownerID, in.NodeID)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if peer.Status == PeerStatusRevoked {
		return operation.Preview{}, moduleFailure(errorf(ErrorCodePeerRevoked, "peer %q is already revoked", in.NodeID))
	}
	return operation.Preview{
		Lines:  []string{fmt.Sprintf("would revoke mesh peer %s and rotate group key epoch", in.NodeID)},
		Digest: formatDigest("revoke", ownerID, in.NodeID, in.OwnerSigAlg, in.OwnerSigB64, in.CreatedAt),
	}, nil
}

func (o *Operations) peersRevoke(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in RevokePeerRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	if strings.TrimSpace(in.OwnerSigB64) == "" && verifiedAppOwnerUnlock(call) {
		createdAt := strings.TrimSpace(in.CreatedAt)
		if createdAt == "" {
			createdAt = o.service.now().UTC().Format(time.RFC3339Nano)
		}
		nextEpoch, epochErr := o.service.nextKeyEpoch(ctx, ownerID)
		if epochErr != nil {
			return operation.Result{}, externalFailure(epochErr)
		}
		msg := CanonicalRevokePayload(ownerID, in.NodeID, nextEpoch, createdAt)
		sigAlg, sigB64, signErr := o.service.signOwnerPayload(in.OwnerSigAlg, msg)
		if signErr != nil {
			return operation.Result{}, externalFailure(signErr)
		}
		in.OwnerSigAlg = sigAlg
		in.OwnerSigB64 = sigB64
		in.CreatedAt = createdAt
	}
	res, err := o.service.RevokePeer(ctx, ownerID, &in)
	if err != nil {
		return operation.Result{}, externalFailure(err)
	}
	return operation.JSONResult(res)
}

func (o *Operations) syncNow(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := o.ready(call, nil)
	if err != nil {
		return operation.Result{}, err
	}
	res, err := o.service.SyncNow(ctx, ownerID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(res)
}

func (o *Operations) previewFailover(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in FailoverRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	target, err := o.service.Store().GetPeer(ctx, ownerID, in.TargetNodeID)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if target.Status != PeerStatusActive {
		return operation.Preview{}, moduleFailure(errorf(ErrorCodePeerRevoked, "cannot failover to non-active peer %q", in.TargetNodeID))
	}
	resolvedEpoch, err := o.service.ResolveFailoverEpoch(ctx, ownerID, in.FencingEpoch)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	return operation.Preview{
		Lines:  []string{fmt.Sprintf("would execute owner-signed failover to peer %s (fencing_epoch=%d)", in.TargetNodeID, resolvedEpoch)},
		Digest: formatDigest("failover", ownerID, in.TargetNodeID, strconv.FormatInt(resolvedEpoch, 10), in.LeaseExpires, in.OwnerSigAlg, in.OwnerSigB64),
	}, nil
}

func (o *Operations) failover(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in FailoverRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	if strings.TrimSpace(in.OwnerSigB64) == "" && verifiedAppOwnerUnlock(call) {
		epoch, epochErr := o.service.ResolveFailoverEpoch(ctx, ownerID, in.FencingEpoch)
		if epochErr != nil {
			return operation.Result{}, externalFailure(epochErr)
		}
		expiresAt := strings.TrimSpace(in.LeaseExpires)
		if expiresAt == "" {
			expiresAt = o.service.now().UTC().Add(time.Duration(o.service.cfg.LeaderLeaseTTL)).Format(time.RFC3339Nano)
		}
		msg := CanonicalLeasePayload(ownerID, in.TargetNodeID, epoch, expiresAt)
		sigAlg, sigB64, signErr := o.service.signOwnerPayload(in.OwnerSigAlg, msg)
		if signErr != nil {
			return operation.Result{}, externalFailure(signErr)
		}
		in.FencingEpoch = epoch
		in.LeaseExpires = expiresAt
		in.OwnerSigAlg = sigAlg
		in.OwnerSigB64 = sigB64
	}
	lease, err := o.service.Failover(ctx, ownerID, &in)
	if err != nil {
		return operation.Result{}, externalFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"owner_id":         lease.OwnerID,
		"leader_node_id":   lease.LeaderNodeID,
		"fencing_epoch":    lease.FencingEpoch,
		"lease_expires_at": lease.LeaseExpiresAt,
		"updated_at":       lease.UpdatedAt,
	})
}
