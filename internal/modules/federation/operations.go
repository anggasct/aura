package federation

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type OperationDeps struct {
	Store  *Store
	Client *Client
	Grants *PeerGrantService
	Now    func() time.Time
}

type Operations struct {
	store  *Store
	client *Client
	grants *PeerGrantService
	now    func() time.Time
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Store == nil {
		return nil, errInvalidArgument("federation operations require a store")
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Operations{
		store:  deps.Store,
		client: deps.Client,
		grants: deps.Grants,
		now:    now,
	}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationPeersAdd, Handle: o.peersAdd},
		{ID: operationPeersApprove, Handle: o.peersApprove, Preview: o.previewPeersApprove},
		{ID: operationPeersRevoke, Handle: o.peersRevoke},
		{ID: operationPeersList, Handle: o.peersList},
		{ID: operationTasksList, Handle: o.tasksList},
		{ID: operationTasksCancel, Handle: o.tasksCancel},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func ownerFor(call *operation.Call) string {
	if call != nil && strings.TrimSpace(call.Caller.PrincipalID) != "" {
		return call.Caller.PrincipalID
	}
	return principal.OwnerID
}

func (o *Operations) peersAdd(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Name    string `json:"name"`
		CardURL string `json:"card_url"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if o.client == nil {
		return operation.Result{}, moduleFailure(errInvalidArgument("federation client is not configured"))
	}
	card, rawCard, digest, err := o.client.FetchCard(ctx, in.CardURL)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	alg, pubB64 := card.PinnedPublicKey()
	if err := ValidatePeerPublicKey(alg, pubB64); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	now := o.now().UTC()
	peer := &Peer{
		ID:              "peer_" + strings.ToLower(rand.Text()),
		OwnerID:         ownerFor(call),
		Name:            strings.TrimSpace(in.Name),
		CardURL:         strings.TrimSpace(in.CardURL),
		CardDigest:      digest,
		CardJSON:        rawCard,
		Status:          PeerStatusQuarantined,
		AllowedScopes:   []string{},
		AuthType:        AuthTypeNone,
		MaxCallsPerHour: 30,
		VerifiedOrigin:  ExtractVerifiedOrigin(in.CardURL),
		PinnedPubKeyAlg: alg,
		PinnedPubKeyB64: pubB64,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		if err := o.store.CreatePeer(ctx, peer); err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"id":          peer.ID,
			"name":        peer.Name,
			"card_url":    peer.CardURL,
			"card_digest": peer.CardDigest,
			"status":      peer.Status,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) previewPeersApprove(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	peer, err := o.store.GetPeerByName(ctx, ownerFor(call), strings.TrimSpace(in.Name))
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s", peer.ID, peer.CardDigest, strings.Join(in.Scopes, ","))
	return operation.Preview{
		Lines: []string{
			fmt.Sprintf("Peer: %s (%s)", peer.Name, peer.CardURL),
			"Pinned Digest: " + peer.CardDigest,
			fmt.Sprintf("Allowed Scopes: [%s]", strings.Join(in.Scopes, ", ")),
		},
		Digest: hex.EncodeToString(h.Sum(nil)),
	}, nil
}

func (o *Operations) peersApprove(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	peer, err := o.store.GetPeerByName(ctx, ownerFor(call), strings.TrimSpace(in.Name))
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		if err := o.store.ApprovePeer(ctx, peer.ID, in.Scopes, o.now().UTC()); err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"id":             peer.ID,
			"name":           peer.Name,
			"card_digest":    peer.CardDigest,
			"status":         PeerStatusApproved,
			"allowed_scopes": in.Scopes,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}

func (o *Operations) peersRevoke(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	peer, err := o.store.GetPeerByName(ctx, ownerFor(call), strings.TrimSpace(in.Name))
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		now := o.now().UTC()
		if err := o.store.UpdatePeerStatus(ctx, peer.ID, PeerStatusRevoked, now); err != nil {
			return operation.Result{}, err
		}
		if err := o.store.RevokeAllPeerGrants(ctx, peer.ID, ownerFor(call), now); err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"id":     peer.ID,
			"name":   peer.Name,
			"status": PeerStatusRevoked,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if o.grants != nil && o.grants.delegation != nil {
		_ = o.grants.delegation.RevokeByPeer(ctx, ownerFor(call), peer.ID)
	}
	return committed, nil
}

func (o *Operations) peersList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	peers, err := o.store.ListPeers(ctx, ownerFor(call))
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(peers))
	for i := range peers {
		rows = append(rows, map[string]any{
			"id":          peers[i].ID,
			"name":        peers[i].Name,
			"card_url":    peers[i].CardURL,
			"card_digest": peers[i].CardDigest,
			"status":      peers[i].Status,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) tasksList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	tasks, err := o.store.ListTasks(ctx, ownerFor(call), 50)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(tasks))
	for i := range tasks {
		rows = append(rows, map[string]any{
			"id":           tasks[i].ID,
			"direction":    tasks[i].Direction,
			"persona_id":   tasks[i].PersonaID,
			"state":        tasks[i].State,
			"taint_source": tasks[i].TaintSource,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) tasksCancel(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		TaskID string `json:"task_id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	task, err := o.store.GetTaskByID(ctx, strings.TrimSpace(in.TaskID))
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if task.OwnerID != ownerFor(call) {
		return operation.Result{}, moduleFailure(fault.New(ErrorCodeNotFound, "a2a task not found"))
	}
	if task.Direction == DirectionOutbound && task.PeerID != "" && o.client != nil {
		peer, pErr := o.store.GetPeerByID(ctx, task.PeerID)
		if pErr != nil {
			return operation.Result{}, moduleFailure(pErr)
		}
		extID := task.ExternalTaskID
		if extID == "" {
			extID = task.ID
		}
		if cErr := o.client.CancelRemoteTask(ctx, &peer, extID); cErr != nil {
			return operation.Result{}, moduleFailure(cErr)
		}
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		if err := o.store.UpdateTaskState(ctx, task.ID, TaskStateCanceled, "", "", o.now().UTC()); err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"id":    task.ID,
			"state": TaskStateCanceled,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}
