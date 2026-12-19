package federation

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	maxCardBytes     = 256 << 10
	maxResponseBytes = 1 << 20
)

type AgentCard struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	URL         string         `json:"url"`
	Version     string         `json:"version,omitempty"`
	Skills      []AgentSkill   `json:"skills,omitempty"`
	Auth        *AgentCardAuth `json:"authentication,omitempty"`
}

type AgentSkill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type AgentCardAuth struct {
	Schemes []string `json:"schemes"`
}

type ClientOptions struct {
	Store                *Store
	Journal              *effect.Journal
	Reconcilers          *effect.ReconcilerRegistry
	Secrets              secret.Source
	Resolver             egress.Resolver
	HTTPClient           *http.Client
	MaxPayloadBytes      int64
	DefaultTimeout       time.Duration
	AllowLoopbackForTest bool
	Now                  func() time.Time
	Logger               *slog.Logger
}

type Client struct {
	store                *Store
	journal              *effect.Journal
	secrets              secret.Source
	resolver             egress.Resolver
	httpClient           *http.Client
	maxPayloadBytes      int64
	defaultTimeout       time.Duration
	allowLoopbackForTest bool
	now                  func() time.Time
	logger               *slog.Logger
}

func NewClient(opts *ClientOptions) (*Client, error) {
	if opts == nil || opts.Store == nil {
		return nil, errInvalidArgument("federation client requires a store")
	}
	maxPayload := opts.MaxPayloadBytes
	if maxPayload <= 0 {
		maxPayload = DefaultMaxPayloadBytes
	}
	timeout := opts.DefaultTimeout
	if timeout <= 0 {
		timeout = DefaultTaskTimeout
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	clonedClient := *httpClient
	clonedClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return fault.New(ErrorCodeEgressDenied, "http redirects are forbidden for a2a requests")
	}
	c := &Client{
		store:                opts.Store,
		journal:              opts.Journal,
		secrets:              opts.Secrets,
		resolver:             opts.Resolver,
		httpClient:           &clonedClient,
		maxPayloadBytes:      maxPayload,
		defaultTimeout:       timeout,
		allowLoopbackForTest: opts.AllowLoopbackForTest,
		now:                  now,
		logger:               logger,
	}
	if opts.Reconcilers != nil {
		if err := opts.Reconcilers.Register(ProviderName, OperationDelegate, nil, &Reconciler{client: c}); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func CardDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func ScreenPayload(ctx context.Context, raw json.RawMessage, source secret.Source) error {
	var vaultScreen secret.Screen
	if source != nil {
		snap, err := source.Snapshot(ctx)
		if err != nil {
			return fault.Wrap(ErrorCodeSensitiveScreenUnavailable, "secret screening vault snapshot failed", err)
		}
		vaultScreen = snap
	}
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return fault.Wrap(ErrorCodeInvalidArgument, "outbound a2a payload must be valid json", err)
	}
	return screenJSONValue(parsed, vaultScreen)
}

func screenJSONValue(val any, vault secret.Screen) error {
	switch v := val.(type) {
	case string:
		if pattern, matched := secret.MatchSensitive(v, vault); matched {
			return fault.New(ErrorCodeSensitiveDetected, fmt.Sprintf("outbound payload matched sensitive pattern %q", pattern))
		}
		return nil
	case []any:
		for _, item := range v {
			if err := screenJSONValue(item, vault); err != nil {
				return err
			}
		}
		return nil
	case map[string]any:
		for _, item := range v {
			if err := screenJSONValue(item, vault); err != nil {
				return err
			}
		}
		return nil
	default:
		return nil
	}
}

func (c *Client) validateURL(ctx context.Context, rawURL string) error {
	if c.allowLoopbackForTest {
		u, err := url.Parse(rawURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fault.New(ErrorCodeEgressDenied, "invalid a2a url")
		}
		if u.User != nil {
			return fault.New(ErrorCodeEgressDenied, "credentials in a2a url are forbidden")
		}
		return nil
	}
	if _, err := egress.Validate(ctx, rawURL, c.resolver); err != nil {
		return fault.Wrap(ErrorCodeEgressDenied, "a2a egress denied", err)
	}
	return nil
}

func (c *Client) FetchCard(ctx context.Context, cardURL string) (AgentCard, json.RawMessage, string, error) {
	if err := c.validateURL(ctx, cardURL); err != nil {
		return AgentCard{}, nil, "", err
	}
	reqCtx, cancel := context.WithTimeout(ctx, c.defaultTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, cardURL, http.NoBody)
	if err != nil {
		return AgentCard{}, nil, "", fault.Wrap(ErrorCodePeerCallFailed, "build card request", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		if fault.HasCode(err, ErrorCodeEgressDenied) {
			return AgentCard{}, nil, "", err
		}
		return AgentCard{}, nil, "", fault.Wrap(ErrorCodePeerCallFailed, "fetch agent card", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return AgentCard{}, nil, "", fault.New(ErrorCodePeerCallFailed, fmt.Sprintf("agent card fetch returned status %d", resp.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCardBytes+1))
	if err != nil {
		return AgentCard{}, nil, "", fault.Wrap(ErrorCodePeerCallFailed, "read agent card", err)
	}
	if len(raw) > maxCardBytes {
		return AgentCard{}, nil, "", fault.New(ErrorCodePayloadTooLarge, "agent card exceeds size limit")
	}
	var card AgentCard
	if err := json.Unmarshal(raw, &card); err != nil {
		return AgentCard{}, nil, "", fault.Wrap(ErrorCodeInvalidArgument, "agent card is not valid json", err)
	}
	if strings.TrimSpace(card.Name) == "" || strings.TrimSpace(card.URL) == "" {
		return AgentCard{}, nil, "", fault.New(ErrorCodeInvalidArgument, "agent card requires name and url")
	}
	return card, json.RawMessage(raw), CardDigest(raw), nil
}

type DelegateRequest struct {
	OwnerID        string
	SessionID      string
	TurnID         string
	ToolCallID     string
	PersonaID      string
	PeerName       string
	IdempotencyKey string
	EventSequence  uint64
	TaskInput      json.RawMessage
	SkipCardVerify bool
}

type DelegateResult struct {
	TaskID         string          `json:"task_id"`
	ExternalTaskID string          `json:"external_task_id"`
	State          string          `json:"state"`
	Output         json.RawMessage `json:"output"`
	Tainted        bool            `json:"tainted"`
	TaintSource    string          `json:"taint_source"`
}

func (c *Client) Delegate(ctx context.Context, req *DelegateRequest) (DelegateResult, error) {
	if req == nil {
		return DelegateResult{}, errInvalidArgument("delegate request must not be nil")
	}
	if int64(len(req.TaskInput)) > c.maxPayloadBytes {
		return DelegateResult{}, fault.New(ErrorCodePayloadTooLarge, "outbound a2a payload exceeds max_payload_bytes")
	}
	if err := ScreenPayload(ctx, req.TaskInput, c.secrets); err != nil {
		return DelegateResult{}, err
	}
	peer, err := c.store.GetPeerByName(ctx, req.OwnerID, req.PeerName)
	if err != nil {
		return DelegateResult{}, err
	}
	if peer.Status != PeerStatusApproved {
		return DelegateResult{}, fault.New(ErrorCodePeerNotApproved, fmt.Sprintf("a2a peer %q is %s and not approved", peer.Name, peer.Status))
	}
	var card AgentCard
	if err := json.Unmarshal(peer.CardJSON, &card); err != nil {
		return DelegateResult{}, fault.Wrap(ErrorCodeInvalidArgument, "stored peer card json is invalid", err)
	}
	if !req.SkipCardVerify {
		fetchedCard, _, digest, err := c.FetchCard(ctx, peer.CardURL)
		if err != nil {
			return DelegateResult{}, err
		}
		if digest != peer.CardDigest {
			_ = c.store.UpdatePeerStatus(ctx, peer.ID, PeerStatusQuarantined, c.now().UTC())
			return DelegateResult{}, fault.New(ErrorCodeCardDigestMismatch, "a2a peer card digest changed; peer quarantined")
		}
		card = fetchedCard
	}
	if err := c.validateURL(ctx, card.URL); err != nil {
		return DelegateResult{}, err
	}

	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		idemKey = deterministicIdempotencyKey(req.OwnerID, peer.ID, req.TaskInput)
	}
	if existing, err := c.store.GetTaskByIdempotencyKey(ctx, req.OwnerID, idemKey); err == nil {
		return DelegateResult{
			TaskID:         existing.ID,
			ExternalTaskID: existing.ExternalTaskID,
			State:          existing.State,
			Output:         json.RawMessage(`{}`),
			Tainted:        true,
			TaintSource:    string(turn.TaintSourceA2APeerResponse),
		}, nil
	}

	var intentID string
	var leaseToken string
	if c.journal != nil {
		seq := req.EventSequence
		if seq == 0 {
			seq = 1
		}
		prepared, err := c.journal.Prepare(ctx, &effect.PrepareRequest{
			SessionID:      req.SessionID,
			TurnID:         req.TurnID,
			ToolCallID:     req.ToolCallID,
			IdempotencyKey: idemKey,
			Provider:       ProviderName,
			Operation:      OperationDelegate,
			Classification: effect.ClassificationEffectful,
			Request:        req.TaskInput,
			EventSequence:  seq,
		})
		if err != nil {
			return DelegateResult{}, err
		}
		intentID = prepared.ID
		started, err := c.journal.Start(ctx, intentID)
		if err != nil {
			return DelegateResult{}, err
		}
		leaseToken = started.LeaseToken
	}

	now := c.now().UTC()
	taskID := "a2a_" + strings.ToLower(rand.Text())
	task := &Task{
		ID:             taskID,
		OwnerID:        req.OwnerID,
		Direction:      DirectionOutbound,
		PeerID:         peer.ID,
		PersonaID:      req.PersonaID,
		IdempotencyKey: idemKey,
		State:          TaskStateSubmitted,
		EffectIntentID: intentID,
		Tainted:        true,
		TaintSource:    string(turn.TaintSourceA2APeerResponse),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := c.store.CreateTask(ctx, task); err != nil {
		return DelegateResult{}, err
	}

	rpcPayload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      taskID,
		"method":  "tasks/send",
		"params": map[string]any{
			"id":              taskID,
			"idempotency_key": idemKey,
			"input":           req.TaskInput,
		},
	})
	if err != nil {
		return DelegateResult{}, fault.Wrap(ErrorCodePeerCallFailed, "marshal tasks/send", err)
	}
	respBytes, err := c.postJSONRPC(ctx, card.URL, rpcPayload)
	if err != nil {
		if c.journal != nil && intentID != "" {
			_, _ = c.journal.MarkUnknown(ctx, intentID, leaseToken)
		}
		return DelegateResult{}, err
	}
	var rpcResp struct {
		Result struct {
			ID     string          `json:"id"`
			State  string          `json:"state"`
			Output json.RawMessage `json:"output"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(respBytes, &rpcResp); err != nil {
		return DelegateResult{}, fault.Wrap(ErrorCodePeerCallFailed, "decode tasks/send response", err)
	}
	if rpcResp.Error != nil {
		_ = c.store.UpdateTaskState(ctx, taskID, TaskStateFailed, "", rpcResp.Error.Message, c.now().UTC())
		if c.journal != nil && intentID != "" {
			_, _ = c.journal.Fail(ctx, intentID, leaseToken, string(ErrorCodePeerCallFailed))
		}
		return DelegateResult{}, fault.New(ErrorCodePeerCallFailed, rpcResp.Error.Message)
	}
	state := rpcResp.Result.State
	if state == "" {
		state = TaskStateCompleted
	}
	extID := rpcResp.Result.ID
	if extID == "" {
		extID = taskID
	}
	_ = c.store.UpdateTaskState(ctx, taskID, state, extID, "", c.now().UTC())
	if c.journal != nil && intentID != "" {
		receipt, err := encodeTaskReceipt(taskID, extID, state)
		if err == nil {
			_, _ = c.journal.Succeed(ctx, intentID, leaseToken, receipt)
		}
	}
	out := rpcResp.Result.Output
	if len(out) == 0 {
		out = json.RawMessage(`{}`)
	}
	return DelegateResult{
		TaskID:         taskID,
		ExternalTaskID: extID,
		State:          state,
		Output:         out,
		Tainted:        true,
		TaintSource:    string(turn.TaintSourceA2APeerResponse),
	}, nil
}

func (c *Client) GetRemoteTask(ctx context.Context, peer *Peer, externalTaskID string) (string, json.RawMessage, error) {
	if peer == nil {
		return "", nil, errInvalidArgument("peer must not be nil")
	}
	var card AgentCard
	if err := json.Unmarshal(peer.CardJSON, &card); err != nil {
		return "", nil, fault.Wrap(ErrorCodeInvalidArgument, "decode peer card", err)
	}
	if err := c.validateURL(ctx, card.URL); err != nil {
		return "", nil, err
	}
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      externalTaskID,
		"method":  "tasks/get",
		"params":  map[string]any{"id": externalTaskID},
	})
	if err != nil {
		return "", nil, fault.Wrap(ErrorCodePeerCallFailed, "marshal tasks/get", err)
	}
	raw, err := c.postJSONRPC(ctx, card.URL, payload)
	if err != nil {
		return "", nil, err
	}
	var resp struct {
		Result struct {
			ID     string          `json:"id"`
			State  string          `json:"state"`
			Output json.RawMessage `json:"output"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", nil, fault.Wrap(ErrorCodePeerCallFailed, "decode tasks/get response", err)
	}
	if resp.Error != nil {
		return "", nil, fault.New(ErrorCodePeerCallFailed, resp.Error.Message)
	}
	return resp.Result.State, resp.Result.Output, nil
}

func (c *Client) CancelRemoteTask(ctx context.Context, peer *Peer, externalTaskID string) error {
	if peer == nil {
		return errInvalidArgument("peer must not be nil")
	}
	var card AgentCard
	if err := json.Unmarshal(peer.CardJSON, &card); err != nil {
		return fault.Wrap(ErrorCodeInvalidArgument, "decode peer card", err)
	}
	if err := c.validateURL(ctx, card.URL); err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      externalTaskID,
		"method":  "tasks/cancel",
		"params":  map[string]any{"id": externalTaskID},
	})
	if err != nil {
		return fault.Wrap(ErrorCodePeerCallFailed, "marshal tasks/cancel", err)
	}
	_, err = c.postJSONRPC(ctx, card.URL, payload)
	return err
}

func (c *Client) postJSONRPC(ctx context.Context, endpoint string, body []byte) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, c.defaultTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fault.Wrap(ErrorCodePeerCallFailed, "build a2a rpc request", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		if fault.HasCode(err, ErrorCodeEgressDenied) {
			return nil, err
		}
		return nil, fault.Wrap(ErrorCodePeerCallFailed, "send a2a rpc request", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fault.Wrap(ErrorCodePeerCallFailed, "read a2a rpc response", err)
	}
	if len(raw) > maxResponseBytes {
		return nil, fault.New(ErrorCodePayloadTooLarge, "a2a rpc response exceeds limit")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fault.New(ErrorCodePeerCallFailed, fmt.Sprintf("a2a peer returned status %d", resp.StatusCode))
	}
	return raw, nil
}

type Reconciler struct {
	client *Client
}

var _ effect.Reconciler = (*Reconciler)(nil)

func (r *Reconciler) Reconcile(ctx context.Context, intent *effect.Intent) (effect.Evidence, error) {
	if r == nil || r.client == nil || intent == nil {
		return effect.Evidence{}, errInvalidArgument("reconciler and intent must not be nil")
	}
	tasks, err := r.client.store.ListTasks(ctx, "owner", 100)
	if err != nil {
		return effect.Evidence{}, err
	}
	var matched *Task
	for i := range tasks {
		if tasks[i].EffectIntentID == intent.ID || (intent.IdempotencyKey != "" && tasks[i].IdempotencyKey == intent.IdempotencyKey) {
			matched = &tasks[i]
			break
		}
	}
	if matched == nil {
		return effect.Evidence{Definitive: false}, nil
	}
	peer, err := r.client.store.GetPeerByID(ctx, matched.PeerID)
	if err != nil {
		return effect.Evidence{}, err
	}
	lookupID := matched.ExternalTaskID
	if lookupID == "" {
		lookupID = matched.ID
	}
	state, _, err := r.client.GetRemoteTask(ctx, &peer, lookupID)
	if err != nil {
		return effect.Evidence{}, err
	}
	_ = r.client.store.UpdateTaskState(ctx, matched.ID, state, lookupID, "", r.client.now().UTC())
	receipt, err := encodeTaskReceipt(matched.ID, lookupID, state)
	if err != nil {
		return effect.Evidence{}, err
	}
	switch state {
	case TaskStateCompleted:
		return effect.Evidence{Definitive: true, Succeeded: true, Receipt: receipt}, nil
	case TaskStateFailed, TaskStateCanceled:
		return effect.Evidence{Definitive: true, Succeeded: false, Receipt: receipt, SafeErrorCode: string(ErrorCodePeerCallFailed)}, nil
	default:
		return effect.Evidence{Definitive: false}, nil
	}
}

func encodeTaskReceipt(taskID, externalTaskID, state string) (json.RawMessage, error) {
	return json.Marshal(struct {
		TaskID         string `json:"task_id"`
		ExternalTaskID string `json:"external_task_id"`
		State          string `json:"state"`
	}{
		TaskID:         taskID,
		ExternalTaskID: externalTaskID,
		State:          state,
	})
}

func deterministicIdempotencyKey(ownerID, peerID string, payload json.RawMessage) string {
	h := sha256.New()
	_, _ = h.Write([]byte(ownerID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(peerID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(payload)
	return "a2a:" + hex.EncodeToString(h.Sum(nil))[:32]
}
