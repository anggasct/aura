package nodeclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/relayproto"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/coder/websocket"
)

const (
	maxHTTPResponseBytes     = 1 << 20
	wsCloseDeviceRevoked     = websocket.StatusCode(4001)
	defaultHeartbeatInterval = 15 * time.Second
	defaultReconnectBackoff  = time.Second
	defaultReconnectMaxDelay = 30 * time.Second
	defaultPairPollInterval  = time.Second
)

type BufferedEvent struct {
	ProtocolVersion string          `json:"protocol_version"`
	EventKind       string          `json:"event_kind"`
	DedupeKey       string          `json:"dedupe_key"`
	OccurredAt      string          `json:"occurred_at"`
	Payload         json.RawMessage `json:"payload"`
}

type EventOutbox struct {
	mu     sync.Mutex
	events []BufferedEvent
}

func NewEventOutbox() *EventOutbox {
	return &EventOutbox{}
}

func (o *EventOutbox) Enqueue(ev *BufferedEvent) {
	if ev == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.events) >= 1000 {
		o.events = o.events[1:]
	}
	o.events = append(o.events, *ev)
}

func (o *EventOutbox) Drain(limit int) []BufferedEvent {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.events) == 0 {
		return nil
	}
	n := len(o.events)
	if limit > 0 && n > limit {
		n = limit
	}
	out := make([]BufferedEvent, n)
	copy(out, o.events[:n])
	o.events = o.events[n:]
	return out
}

func (o *EventOutbox) FlushHTTP(ctx context.Context, client *http.Client, serverURL, bearer string) (int, error) {
	batch := o.Drain(100)
	if len(batch) == 0 {
		return 0, nil
	}
	body, err := json.Marshal(struct {
		Events []BufferedEvent `json:"events"`
	}{Events: batch})
	if err != nil {
		return 0, err
	}
	endpoint := strings.TrimRight(serverURL, "/") + "/v1/app/node/events"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		for i := range batch {
			o.Enqueue(&batch[i])
		}
		return 0, wrapErr(ErrorCodeNetworkFailed, "flush buffered events", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.ReadAll(io.LimitReader(resp.Body, maxHTTPResponseBytes))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		for i := range batch {
			o.Enqueue(&batch[i])
		}
		return 0, errorf(ErrorCodeNetworkFailed, "event flush returned status %d", resp.StatusCode)
	}
	return len(batch), nil
}

type PairURI struct {
	BaseURL     string
	Code        string
	Fingerprint string
	Role        string
	IncludeMesh bool
}

func ParsePairURI(raw string) (PairURI, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "aura" || u.Host != "pair" {
		return PairURI{}, newErr(ErrorCodeInvalidArgument, "pair uri must use aura://pair scheme")
	}
	q := u.Query()
	baseURL := strings.TrimSpace(q.Get("url"))
	code := strings.TrimSpace(q.Get("code"))
	fp := strings.TrimSpace(q.Get("fp"))
	if baseURL == "" || code == "" || fp == "" {
		return PairURI{}, newErr(ErrorCodeInvalidArgument, "pair uri requires url, code, and fp query parameters")
	}
	role := strings.ToLower(strings.TrimSpace(q.Get("role")))
	if role != "" {
		if _, rErr := appdevice.ValidateDeviceRole(role); rErr != nil {
			return PairURI{}, newErr(ErrorCodeInvalidArgument, "pair uri contains unsupported role")
		}
	}
	meshRaw := strings.ToLower(strings.TrimSpace(q.Get("mesh")))
	includeMesh := meshRaw == "1" || meshRaw == "true"
	return PairURI{
		BaseURL:     strings.TrimRight(baseURL, "/"),
		Code:        code,
		Fingerprint: fp,
		Role:        role,
		IncludeMesh: includeMesh,
	}, nil
}

func nodeOSPlatform() string {
	if runtime.GOOS == "darwin" {
		return "macos"
	}
	return runtime.GOOS
}

const pairMatchMinAPILevel = 2

type VerifiedServerIdentity struct {
	PublicKeyEd25519 string
	Fingerprint      string
	APILevel         int
}

func VerifyServerIdentity(ctx context.Context, client *http.Client, baseURL, expectedFP string) (string, error) {
	verified, err := VerifyServerIdentityDetailed(ctx, client, baseURL, expectedFP)
	if err != nil {
		return "", err
	}
	return verified.PublicKeyEd25519, nil
}

func VerifyServerIdentityDetailed(ctx context.Context, client *http.Client, baseURL, expectedFP string) (VerifiedServerIdentity, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return VerifiedServerIdentity{}, err
	}
	nonceHex := hex.EncodeToString(nonce[:])
	canonicalURL, err := appdevice.CanonicalPublicBaseURL(baseURL)
	if err != nil {
		return VerifiedServerIdentity{}, wrapErr(ErrorCodeInvalidArgument, "invalid server base url", err)
	}
	endpoint := canonicalURL + "/v1/app/identity?nonce=" + url.QueryEscape(nonceHex)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return VerifiedServerIdentity{}, err
	}
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return VerifiedServerIdentity{}, wrapErr(ErrorCodeNetworkFailed, "fetch server identity", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPResponseBytes))
	if err != nil {
		return VerifiedServerIdentity{}, wrapErr(ErrorCodeNetworkFailed, "read server identity", err)
	}
	if resp.StatusCode != http.StatusOK {
		return VerifiedServerIdentity{}, errorf(ErrorCodeNetworkFailed, "server identity returned status %d", resp.StatusCode)
	}
	var proof appdevice.IdentityProof
	if err := json.Unmarshal(raw, &proof); err != nil {
		return VerifiedServerIdentity{}, wrapErr(ErrorCodeInvalidSignature, "decode server identity", err)
	}
	pubRaw, err := base64.StdEncoding.DecodeString(proof.PublicKeyEd25519)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return VerifiedServerIdentity{}, newErr(ErrorCodeInvalidSignature, "invalid server public key")
	}
	fpSum := sha256.Sum256(pubRaw)
	derivedFP := "sha256:" + hex.EncodeToString(fpSum[:])
	if !strings.EqualFold(derivedFP, strings.TrimSpace(expectedFP)) || !strings.EqualFold(strings.TrimSpace(proof.Fingerprint), derivedFP) {
		return VerifiedServerIdentity{}, newErr(ErrorCodeInvalidSignature, "server fingerprint does not match pairing URI")
	}
	sigRaw, err := base64.StdEncoding.DecodeString(proof.Signature)
	if err != nil || len(sigRaw) != ed25519.SignatureSize {
		return VerifiedServerIdentity{}, newErr(ErrorCodeInvalidSignature, "invalid server identity signature")
	}
	msg := make([]byte, 0, len("aura-app-identity-v1")+1+len(nonce)+1+len(canonicalURL))
	msg = append(msg, "aura-app-identity-v1"...)
	msg = append(msg, 0)
	msg = append(msg, nonce[:]...)
	msg = append(msg, 0)
	msg = append(msg, canonicalURL...)
	if !ed25519.Verify(ed25519.PublicKey(pubRaw), msg, sigRaw) {
		return VerifiedServerIdentity{}, newErr(ErrorCodeInvalidSignature, "server identity proof signature verification failed")
	}
	return VerifiedServerIdentity{
		PublicKeyEd25519: proof.PublicKeyEd25519,
		Fingerprint:      derivedFP,
		APILevel:         proof.APILevel,
	}, nil
}

type PairOptions struct {
	DeviceName     string
	Role           string
	MeshEnroll     *appdevice.MeshEnrollRequest
	PollInterval   time.Duration
	ServerAPILevel int
	OnMatchNumber  func(matchNumber, requestID string)
}

func CompletePairing(ctx context.Context, client *http.Client, parsed PairURI, serverPubB64 string) (*Credentials, error) {
	return CompletePairingWithOptions(ctx, client, parsed, serverPubB64, nil)
}

func CompletePairingWithOptions(ctx context.Context, client *http.Client, parsed PairURI, serverPubB64 string, opts *PairOptions) (*Credentials, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	hostName := ""
	role := parsed.Role
	var meshEnroll *appdevice.MeshEnrollRequest
	pollInterval := defaultPairPollInterval
	if opts != nil {
		hostName = strings.TrimSpace(opts.DeviceName)
		if strings.TrimSpace(opts.Role) != "" {
			role = strings.ToLower(strings.TrimSpace(opts.Role))
		}
		meshEnroll = opts.MeshEnroll
		if opts.PollInterval > 0 {
			pollInterval = opts.PollInterval
		}
	}
	if hostName == "" {
		hostName, _ = os.Hostname()
		if strings.TrimSpace(hostName) == "" {
			hostName = "Aura Desktop Node"
		}
	}
	payloadMap := map[string]any{
		"setup_code":             parsed.Code,
		"device_name":            hostName,
		"platform":               nodeOSPlatform(),
		"public_key_alg":         "ed25519",
		"public_key_b64":         base64.StdEncoding.EncodeToString(pub),
		"requested_capabilities": []string{"nodes"},
	}
	if role != "" {
		payloadMap["requested_role"] = role
	}
	if meshEnroll != nil {
		payloadMap["mesh_enroll"] = meshEnroll
	}
	if opts != nil && opts.ServerAPILevel >= pairMatchMinAPILevel {
		payloadMap["match"] = 1
	}
	redeemBody, err := json.Marshal(payloadMap)
	if err != nil {
		return nil, err
	}
	if client == nil {
		client = http.DefaultClient
	}
	redeemReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(parsed.BaseURL, "/")+"/v1/app/pair/redeem", bytes.NewReader(redeemBody))
	if err != nil {
		return nil, err
	}
	redeemReq.Header.Set("Content-Type", "application/json")
	redeemResp, err := client.Do(redeemReq)
	if err != nil {
		return nil, wrapErr(ErrorCodeNetworkFailed, "redeem pairing code", err)
	}
	redeemRaw, readErr := io.ReadAll(io.LimitReader(redeemResp.Body, maxHTTPResponseBytes))
	_ = redeemResp.Body.Close()
	if readErr != nil {
		return nil, wrapErr(ErrorCodeNetworkFailed, "read redeem response", readErr)
	}
	if redeemResp.StatusCode == http.StatusForbidden {
		return nil, errorf(ErrorCodePermissionDenied, "pair redeem denied with status %d", redeemResp.StatusCode)
	}
	if redeemResp.StatusCode < 200 || redeemResp.StatusCode >= 300 {
		return nil, errorf(ErrorCodeNetworkFailed, "pair redeem returned status %d", redeemResp.StatusCode)
	}
	var redeemOut struct {
		RequestID string `json:"request_id"`
		PollToken string `json:"poll_token"`
	}
	if err := json.Unmarshal(redeemRaw, &redeemOut); err != nil || strings.TrimSpace(redeemOut.RequestID) == "" || strings.TrimSpace(redeemOut.PollToken) == "" {
		return nil, newErr(ErrorCodeNetworkFailed, "invalid pair redeem response")
	}
	if opts != nil && opts.OnMatchNumber != nil {
		if matchNum, mnErr := relayproto.PairMatchNumber(redeemOut.RequestID, appdevice.KeyAlgEd25519, pub, parsed.Fingerprint); mnErr == nil {
			opts.OnMatchNumber(matchNum, redeemOut.RequestID)
		}
	}

	statusURL := strings.TrimRight(parsed.BaseURL, "/") + "/v1/app/pair/status/" + url.PathEscape(redeemOut.RequestID)
	for range 120 {
		stReq, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, http.NoBody)
		if err != nil {
			return nil, err
		}
		stReq.Header.Set("Authorization", "Bearer "+redeemOut.PollToken)
		stResp, err := client.Do(stReq)
		if err != nil {
			return nil, wrapErr(ErrorCodeNetworkFailed, "poll pairing status", err)
		}
		stRaw, stReadErr := io.ReadAll(io.LimitReader(stResp.Body, maxHTTPResponseBytes))
		_ = stResp.Body.Close()
		if stReadErr != nil {
			return nil, wrapErr(ErrorCodeNetworkFailed, "read pairing status", stReadErr)
		}
		if stResp.StatusCode != http.StatusOK {
			return nil, errorf(ErrorCodeNetworkFailed, "pair status returned status %d", stResp.StatusCode)
		}
		var stOut struct {
			State         string                         `json:"state"`
			DeviceID      string                         `json:"device_id"`
			BearerToken   string                         `json:"bearer_token"`
			Credential    string                         `json:"credential"`
			MeshBootstrap *appdevice.MeshBootstrapBundle `json:"mesh_bootstrap,omitempty"`
		}
		if err := json.Unmarshal(stRaw, &stOut); err != nil {
			return nil, wrapErr(ErrorCodeNetworkFailed, "decode pairing status", err)
		}
		switch stOut.State {
		case "approved", "claimed":
			tok := stOut.Credential
			if tok == "" {
				tok = stOut.BearerToken
			}
			meshNodeID := ""
			if meshEnroll != nil {
				meshNodeID = meshEnroll.NodeID
			}
			return &Credentials{
				ServerURL:       parsed.BaseURL,
				ServerPubKeyB64: serverPubB64,
				Fingerprint:     parsed.Fingerprint,
				DeviceID:        stOut.DeviceID,
				BearerToken:     tok,
				DevicePubKeyB64: base64.StdEncoding.EncodeToString(pub),
				DevicePrivB64:   base64.StdEncoding.EncodeToString(priv),
				Role:            role,
				MeshNodeID:      meshNodeID,
				MeshBootstrap:   stOut.MeshBootstrap,
			}, nil
		case "rejected", "expired":
			return nil, errorf(ErrorCodePermissionDenied, "pairing request %s", stOut.State)
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return nil, newErr(ErrorCodeLeaseExpired, "pairing approval timed out")
}

type Runner struct {
	Creds                    *Credentials
	Config                   *NodeConfig
	ConfigPath               string
	Actions                  *ActionsFile
	Replay                   *ReplayCache
	Outbox                   *EventOutbox
	HTTPClient               *http.Client
	Clock                    func() time.Time
	HeartbeatInterval        time.Duration
	ContainmentCheckInterval time.Duration
	ContainmentProbe         func(context.Context) ContainmentReport
	BackoffBase              time.Duration
	BackoffMax               time.Duration
	OnAbort                  func(scope, commandID string)
	BrowserDesktopHandler    func(ctx context.Context, toolName string, args json.RawMessage) (json.RawMessage, error)

	panicHalted       atomic.Bool
	mu                sync.Mutex
	activeCmds        map[string]context.CancelFunc
	activeKills       map[string]func()
	containmentMu     sync.Mutex
	lastContainment   ContainmentReport
	lastWorkspaceSig  string
	lastContainmentAt time.Time
	lastConfigModTime time.Time
	sendHelloFn       func(context.Context) error
	linuxSandboxRun   func(context.Context, *sandbox.Spec, string, ...string) (sandbox.Result, error)
}

func (r *Runner) IsPanicHalted() bool {
	return r != nil && r.panicHalted.Load()
}

func (r *Runner) nowUTC() time.Time {
	if r != nil && r.Clock != nil {
		return r.Clock().UTC()
	}
	return time.Now().UTC()
}

func (r *Runner) activeTaskCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.activeCmds)
}

func (r *Runner) registerActiveCmd(commandID string, cancel context.CancelFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.activeCmds == nil {
		r.activeCmds = map[string]context.CancelFunc{}
	}
	r.activeCmds[commandID] = cancel
}

func (r *Runner) unregisterActiveCmd(commandID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.activeCmds, commandID)
}

func (r *Runner) registerActiveKill(commandID string, killFn func()) {
	if r == nil || killFn == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.activeKills == nil {
		r.activeKills = map[string]func(){}
	}
	r.activeKills[commandID] = killFn
}

func (r *Runner) unregisterActiveKill(commandID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.activeKills, commandID)
}

func (r *Runner) HandleAbort(abort *AbortFrame) error {
	if r == nil || r.Creds == nil {
		return newErr(ErrorCodeInvalidArgument, "runner credentials are required")
	}
	pub, err := r.serverPubKey()
	if err != nil {
		return err
	}
	if r.Creds.DeviceID != "" && abort != nil && abort.DeviceID != r.Creds.DeviceID {
		return newErr(ErrorCodeInvalidSignature, "abort device_id does not match paired device")
	}
	r.mu.Lock()
	if r.Replay == nil {
		r.Replay = NewReplayCache()
	}
	replay := r.Replay
	r.mu.Unlock()
	if err := VerifyAbortFrame(abort, pub, r.nowUTC(), replay); err != nil {
		return err
	}
	if abort.Scope == AbortScopeAll {
		r.panicHalted.Store(true)
		r.mu.Lock()
		kills := make([]func(), 0, len(r.activeKills))
		for k, fn := range r.activeKills {
			kills = append(kills, fn)
			delete(r.activeKills, k)
		}
		cancels := make([]context.CancelFunc, 0, len(r.activeCmds))
		for k, fn := range r.activeCmds {
			cancels = append(cancels, fn)
			delete(r.activeCmds, k)
		}
		r.mu.Unlock()
		for _, fn := range kills {
			fn()
		}
		for _, fn := range cancels {
			fn()
		}
	} else {
		r.mu.Lock()
		killFn := r.activeKills[abort.CommandID]
		delete(r.activeKills, abort.CommandID)
		fn := r.activeCmds[abort.CommandID]
		delete(r.activeCmds, abort.CommandID)
		r.mu.Unlock()
		if killFn != nil {
			killFn()
		}
		if fn != nil {
			fn()
		}
	}
	if r.OnAbort != nil {
		r.OnAbort(abort.Scope, abort.CommandID)
	}
	return nil
}

func (r *Runner) serverPubKey() (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(r.Creds.ServerPubKeyB64)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, newErr(ErrorCodeInvalidSignature, "invalid pinned server public key")
	}
	return ed25519.PublicKey(raw), nil
}

func (r *Runner) HandleCommand(ctx context.Context, cmd *CommandFrame) (status, errCode, errMsg string, data json.RawMessage) {
	if r.IsPanicHalted() {
		return "halted", string(ErrorCodeNodeHalted), "node is panic halted", nil
	}
	pub, err := r.serverPubKey()
	if err != nil {
		return "denied", string(ErrorCodeInvalidSignature), err.Error(), nil
	}
	now := time.Now().UTC()
	if r.Clock != nil {
		now = r.Clock().UTC()
	}
	if r.Creds.DeviceID != "" && cmd.DeviceID != r.Creds.DeviceID {
		return "denied", string(ErrorCodeInvalidSignature), "command device_id does not match paired device", nil
	}
	if err := VerifyCommandLease(cmd, pub, now, r.Replay); err != nil {
		return "denied", string(ErrorCodeInvalidSignature), err.Error(), nil
	}
	if cmd.CapabilityID != "commands.desktop_action" {
		return "denied", string(ErrorCodeActionNotFound), "unsupported desktop capability", nil
	}
	var params struct {
		DesktopActionID string          `json:"desktop_action_id"`
		Params          json.RawMessage `json:"params"`
	}
	_ = json.Unmarshal(cmd.Params, &params)
	if r.Actions == nil {
		return "denied", string(ErrorCodeActionNotFound), "no desktop actions configured", nil
	}
	var target *ActionDef
	for i := range r.Actions.Actions {
		if r.Actions.Actions[i].ActionID == params.DesktopActionID {
			target = &r.Actions.Actions[i]
			break
		}
	}
	if target == nil {
		return "denied", string(ErrorCodeActionNotFound), "desktop action not found", nil
	}
	out, err := ExecuteAction(ctx, target, params.Params)
	if err != nil {
		return "failed", string(ErrorCodeExecutionFailed), err.Error(), nil
	}
	encoded, marshalErr := json.Marshal(map[string]string{"stdout": out})
	if marshalErr != nil {
		return "failed", string(ErrorCodeExecutionFailed), marshalErr.Error(), nil
	}
	return "succeeded", "", "", encoded
}

func jitterDuration(limit time.Duration) time.Duration {
	if limit <= 0 {
		return 0
	}
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return limit
	}
	n := binary.LittleEndian.Uint64(buf[:]) & ((uint64(1) << 63) - 1)
	return time.Duration(int64(n) % int64(limit))
}

func (r *Runner) Run(ctx context.Context) error {
	if r == nil || r.Creds == nil {
		return newErr(ErrorCodeInvalidArgument, "runner credentials are required")
	}
	base := r.BackoffBase
	if base <= 0 {
		base = defaultReconnectBackoff
	}
	maxDelay := r.BackoffMax
	if maxDelay <= 0 {
		maxDelay = defaultReconnectMaxDelay
	}
	if maxDelay < base {
		maxDelay = base
	}
	attempt := 0
	for {
		err := r.RunOnce(ctx)
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		if err != nil && (fault.HasCode(err, ErrorCodeDeviceRevoked) || fault.HasCode(err, ErrorCodeInvalidSignature)) {
			return err
		}
		delay := base
		for range attempt {
			if delay >= maxDelay/2 {
				delay = maxDelay
				break
			}
			delay *= 2
		}
		attempt++
		wait := jitterDuration(delay)
		if wait < base/4 {
			wait = base / 4
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

func workspaceSignature(cfg *NodeConfig) string {
	if cfg == nil || len(cfg.Workspaces) == 0 {
		return ""
	}
	copied := slices.Clone(cfg.Workspaces)
	slices.SortFunc(copied, func(a, b WorkspaceConfig) int {
		return strings.Compare(a.Alias, b.Alias)
	})
	var b strings.Builder
	for _, ws := range copied {
		fmt.Fprintf(&b, "%s\x00%s\x00%s\x00%t\n", ws.Alias, ws.Label, ws.Path, ws.ReadOnly)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func (r *Runner) containmentInterval() time.Duration {
	if r != nil && r.ContainmentCheckInterval > 0 {
		return r.ContainmentCheckInterval
	}
	return ContainmentCheckInterval
}

func (r *Runner) runContainmentProbe(ctx context.Context) ContainmentReport {
	if r != nil && r.ContainmentProbe != nil {
		rep := r.ContainmentProbe(ctx)
		if rep.CheckedAt == "" {
			rep.CheckedAt = r.nowUTC().Format(time.RFC3339Nano)
		}
		if rep.Containment == ContainmentLocked {
			rep.SandboxPosture = SandboxPostureLinuxLandlock
		} else {
			rep.Containment = ContainmentOpen
			rep.SandboxPosture = SandboxPostureHostOSCore
		}
		return rep
	}
	return AssessContainment(ctx, r.nowUTC())
}

func (r *Runner) currentWorkspaceSignature() string {
	r.mu.Lock()
	cfg := r.Config
	r.mu.Unlock()
	return workspaceSignature(cfg)
}

func (r *Runner) RefreshContainment(ctx context.Context) ContainmentReport {
	sig := r.currentWorkspaceSignature()
	now := r.nowUTC()
	rep := r.runContainmentProbe(ctx)
	r.containmentMu.Lock()
	r.lastContainment = rep
	r.lastWorkspaceSig = sig
	r.lastContainmentAt = now
	sendFn := r.sendHelloFn
	r.containmentMu.Unlock()
	if sendFn != nil {
		_ = sendFn(ctx)
	}
	return rep
}

func (r *Runner) EnsureContainmentFresh(ctx context.Context) (ContainmentReport, bool) {
	sig := r.currentWorkspaceSignature()
	now := r.nowUTC()
	interval := r.containmentInterval()
	r.containmentMu.Lock()
	cached := r.lastContainment
	sameSig := sig == r.lastWorkspaceSig
	freshTime := !r.lastContainmentAt.IsZero() && now.Before(r.lastContainmentAt.Add(interval))
	r.containmentMu.Unlock()
	if cached.Containment != "" && sameSig && freshTime {
		return cached, false
	}
	rep := r.runContainmentProbe(ctx)
	r.containmentMu.Lock()
	r.lastContainment = rep
	r.lastWorkspaceSig = sig
	r.lastContainmentAt = now
	r.containmentMu.Unlock()
	return rep, true
}

func (r *Runner) UpdateWorkspaces(ctx context.Context, workspaces []WorkspaceConfig) error {
	if r == nil {
		return newErr(ErrorCodeInvalidArgument, "runner must not be nil")
	}
	r.mu.Lock()
	if r.Config == nil {
		r.Config = &NodeConfig{
			Role:               appdevice.RoleExecutor,
			RemoteExecEnabled:  true,
			MaxConcurrentTasks: DefaultMaxConcurrentTasks,
		}
	}
	cp := *r.Config
	cp.Workspaces = slices.Clone(workspaces)
	r.Config = &cp
	r.mu.Unlock()
	r.RefreshContainment(ctx)
	return nil
}

func (r *Runner) maybeReloadConfigFile() bool {
	if r == nil || strings.TrimSpace(r.ConfigPath) == "" {
		return false
	}
	info, err := os.Stat(r.ConfigPath)
	if err != nil {
		return false
	}
	modTime := info.ModTime()
	r.containmentMu.Lock()
	prevMod := r.lastConfigModTime
	r.containmentMu.Unlock()
	if !prevMod.IsZero() && !modTime.After(prevMod) {
		return false
	}
	loaded, err := LoadNodeConfig(r.ConfigPath)
	if err != nil {
		return false
	}
	r.mu.Lock()
	r.Config = loaded
	r.mu.Unlock()
	r.containmentMu.Lock()
	r.lastConfigModTime = modTime
	r.containmentMu.Unlock()
	return true
}

func (r *Runner) buildHelloPayload(ctx context.Context) ([]byte, error) {
	type desktopActionManifest struct {
		ActionID    string         `json:"action_id"`
		Summary     string         `json:"summary"`
		RiskClass   string         `json:"risk_class"`
		HazardClass string         `json:"hazard_class"`
		ArgsSchema  map[string]any `json:"args_schema,omitempty"`
	}
	var manifestActions []desktopActionManifest
	if r.Actions != nil {
		for _, a := range r.Actions.Actions {
			manifestActions = append(manifestActions, desktopActionManifest{
				ActionID:    a.ActionID,
				Summary:     a.Summary,
				RiskClass:   a.RiskClass,
				HazardClass: a.HazardClass,
				ArgsSchema:  a.ArgsSchema,
			})
		}
	}
	role := strings.TrimSpace(r.Creds.Role)
	remoteExec := false
	meshNodeID := strings.TrimSpace(r.Creds.MeshNodeID)
	maxTasks := DefaultMaxConcurrentTasks
	var workspaces []map[string]any
	var capNames []string
	r.mu.Lock()
	cfg := r.Config
	r.mu.Unlock()
	if cfg != nil {
		if strings.TrimSpace(cfg.Role) != "" {
			role = strings.TrimSpace(cfg.Role)
		}
		remoteExec = cfg.RemoteExecEnabled || role == appdevice.RoleExecutor
		if strings.TrimSpace(cfg.MeshNodeID) != "" {
			meshNodeID = strings.TrimSpace(cfg.MeshNodeID)
		}
		if cfg.MaxConcurrentTasks > 0 {
			maxTasks = cfg.MaxConcurrentTasks
		}
		for _, ws := range cfg.Workspaces {
			workspaces = append(workspaces, map[string]any{
				"alias":     ws.Alias,
				"label":     ws.Label,
				"root_path": ws.Path,
				"read_only": ws.ReadOnly,
			})
		}
		capNames = append(capNames, cfg.Capabilities...)
	}
	if role == "" {
		role = appdevice.RoleCompanion
	}
	if role == appdevice.RoleExecutor {
		remoteExec = true
	}
	if remoteExec && len(capNames) == 0 {
		capNames = append(capNames, DefaultRemoteExecCapabilities()...)
	}
	if !slices.Contains(capNames, "commands.desktop_action") {
		capNames = append(capNames, "commands.desktop_action")
	}
	capsPayload := make([]map[string]any, 0, len(capNames))
	for _, id := range capNames {
		capsPayload = append(capsPayload, map[string]any{
			"id":            id,
			"os_supported":  true,
			"os_permission": "granted",
		})
	}
	hello := map[string]any{
		"protocol_version":    ProtocolVersionV1,
		"protocol_major":      ProtocolMajorV2,
		"node_class":          "desktop",
		"os_platform":         nodeOSPlatform(),
		"os_version":          runtime.GOARCH,
		"app_version":         "0.9.0",
		"app_foreground":      true,
		"device_role":         role,
		"remote_exec_enabled": remoteExec,
		"mesh_node_id":        meshNodeID,
		"edge_features":       map[string]any{"local_slm": false, "offline_triage": false, "models": []string{}},
		"capabilities":        capsPayload,
		"desktop_actions":     manifestActions,
	}
	if remoteExec || len(workspaces) > 0 {
		if workspaces == nil {
			workspaces = []map[string]any{}
		}
		rep, _ := r.EnsureContainmentFresh(ctx)
		execProf := map[string]any{
			"sandbox_posture":      rep.SandboxPosture,
			"containment":          rep.Containment,
			"containment_at":       rep.CheckedAt,
			"max_concurrent_tasks": maxTasks,
			"workspaces":           workspaces,
		}
		if rep.Reason != "" {
			execProf["containment_reason"] = rep.Reason
		}
		hello["execution_profile"] = execProf
	}
	return json.Marshal(hello)
}

func (r *Runner) RunOnce(ctx context.Context) error {
	if r == nil || r.Creds == nil {
		return newErr(ErrorCodeInvalidArgument, "runner credentials are required")
	}
	if r.Replay == nil {
		r.Replay = NewReplayCache()
	}
	if r.Outbox == nil {
		r.Outbox = NewEventOutbox()
	}
	if strings.TrimSpace(r.Creds.Fingerprint) == "" || strings.TrimSpace(r.Creds.ServerPubKeyB64) == "" {
		return newErr(ErrorCodeInvalidSignature, "pinned server fingerprint and public key are required")
	}
	verifiedPub, err := VerifyServerIdentity(ctx, r.HTTPClient, r.Creds.ServerURL, r.Creds.Fingerprint)
	if err != nil {
		return err
	}
	if verifiedPub != r.Creds.ServerPubKeyB64 {
		return newErr(ErrorCodeInvalidSignature, "server public key does not match pinned credentials")
	}

	wsURL := strings.Replace(strings.TrimRight(r.Creds.ServerURL, "/"), "http://", "ws://", 1)
	wsURL = strings.Replace(wsURL, "https://", "wss://", 1) + "/v1/app/realtime"
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+r.Creds.BearerToken)
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: r.HTTPClient,
		HTTPHeader: headers,
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return newErr(ErrorCodeDeviceRevoked, "device credential rejected by server")
		}
		return wrapErr(ErrorCodeNetworkFailed, "dial node websocket", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "shutdown") }()

	var writeMu sync.Mutex
	writeFrame := func(wctx context.Context, frameType string, payload []byte) error {
		raw, mErr := json.Marshal(map[string]any{
			"stream":  "node",
			"type":    frameType,
			"payload": json.RawMessage(payload),
		})
		if mErr != nil {
			return mErr
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		return conn.Write(wctx, websocket.MessageText, raw)
	}

	_, _ = r.Outbox.FlushHTTP(ctx, r.HTTPClient, r.Creds.ServerURL, r.Creds.BearerToken)

	if strings.TrimSpace(r.ConfigPath) != "" {
		if info, statErr := os.Stat(r.ConfigPath); statErr == nil {
			r.containmentMu.Lock()
			r.lastConfigModTime = info.ModTime()
			r.containmentMu.Unlock()
		}
	}
	r.RefreshContainment(ctx)
	// Built and written under one lock, so that the last hello the server reads
	// is the newest one. It is registered before the first send: a folder change
	// that arrives meanwhile must reach the server too.
	var helloMu sync.Mutex
	sendHello := func(sCtx context.Context) error {
		helloMu.Lock()
		defer helloMu.Unlock()
		payload, hErr := r.buildHelloPayload(sCtx)
		if hErr != nil {
			return hErr
		}
		return writeFrame(sCtx, "node.hello", payload)
	}
	r.containmentMu.Lock()
	r.sendHelloFn = sendHello
	r.containmentMu.Unlock()
	defer func() {
		r.containmentMu.Lock()
		r.sendHelloFn = nil
		r.containmentMu.Unlock()
	}()
	if err := sendHello(ctx); err != nil {
		return wrapErr(ErrorCodeNetworkFailed, "send node.hello", err)
	}

	startedAt := r.nowUTC()
	hbInterval := r.HeartbeatInterval
	if hbInterval <= 0 {
		hbInterval = defaultHeartbeatInterval
	}
	connCtx, connCancel := context.WithCancel(ctx)
	defer connCancel()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(hbInterval)
		defer ticker.Stop()
		for {
			select {
			case <-connCtx.Done():
				return
			case <-ticker.C:
				r.maybeReloadConfigFile()
				if _, refreshed := r.EnsureContainmentFresh(connCtx); refreshed {
					if payload, hErr := r.buildHelloPayload(connCtx); hErr == nil {
						if wErr := writeFrame(connCtx, "node.hello", payload); wErr != nil {
							connCancel()
							return
						}
					}
				}
				now := r.nowUTC()
				uptime := int64(now.Sub(startedAt).Seconds())
				if uptime < 0 {
					uptime = 0
				}
				hbPayload, mErr := json.Marshal(map[string]any{
					"uptime_s":     uptime,
					"active_tasks": r.activeTaskCount(),
					"panic_halted": r.IsPanicHalted(),
					"sent_at":      now.Format(time.RFC3339Nano),
				})
				if mErr != nil {
					continue
				}
				if wErr := writeFrame(connCtx, "node.heartbeat", hbPayload); wErr != nil {
					connCancel()
					return
				}
			}
		}
	}()
	defer wg.Wait()

	maxTasks := DefaultMaxConcurrentTasks
	r.mu.Lock()
	cfg := r.Config
	r.mu.Unlock()
	if cfg != nil && cfg.MaxConcurrentTasks > 0 {
		maxTasks = cfg.MaxConcurrentTasks
	}
	cmdSem := make(chan struct{}, maxTasks)

	for {
		_, msg, err := conn.Read(connCtx)
		if err != nil {
			if websocket.CloseStatus(err) == wsCloseDeviceRevoked {
				return newErr(ErrorCodeDeviceRevoked, "device revoked by server")
			}
			return err
		}
		var env struct {
			Stream  string          `json:"stream"`
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(msg, &env); err != nil || env.Stream != "node" {
			continue
		}
		switch env.Type {
		case "node.abort":
			var abort AbortFrame
			if json.Unmarshal(env.Payload, &abort) == nil {
				_ = r.HandleAbort(&abort)
			}
		case "node.policy.updated":
			var policyUpdate struct {
				Reason      string `json:"reason"`
				PanicHalted *bool  `json:"panic_halted"`
			}
			if json.Unmarshal(env.Payload, &policyUpdate) == nil {
				if policyUpdate.PanicHalted != nil {
					r.panicHalted.Store(*policyUpdate.PanicHalted)
				} else if policyUpdate.Reason == "resumed" {
					r.panicHalted.Store(false)
				}
			}
		case "node.heartbeat.ack":
			var ack struct {
				PanicHalted bool `json:"panic_halted"`
			}
			if json.Unmarshal(env.Payload, &ack) == nil {
				r.panicHalted.Store(ack.PanicHalted)
			}
		case "node.cmd.v1":
			var cmd CommandFrame
			if err := json.Unmarshal(env.Payload, &cmd); err != nil {
				continue
			}
			select {
			case cmdSem <- struct{}{}:
				wg.Add(1)
				go func(c CommandFrame) {
					defer wg.Done()
					defer func() { <-cmdSem }()
					cmdCtx, cmdCancel := context.WithCancel(connCtx)
					r.registerActiveCmd(c.CommandID, cmdCancel)
					status, errCode, errMsg, data := r.HandleCommand(cmdCtx, &c)
					r.unregisterActiveCmd(c.CommandID)
					cmdCancel()
					resPayload, mErr := json.Marshal(map[string]any{
						"command_id":              c.CommandID,
						"intent_id":               c.IntentID,
						"status":                  status,
						"error_code":              errCode,
						"error_message":           errMsg,
						"visible_indicator_shown": c.VisibleIndicator,
						"data":                    data,
					})
					if mErr != nil {
						return
					}
					_ = writeFrame(connCtx, "node.cmd.result", resPayload)
				}(cmd)
			default:
				resPayload, mErr := json.Marshal(map[string]any{
					"command_id":              cmd.CommandID,
					"intent_id":               cmd.IntentID,
					"status":                  "denied",
					"error_code":              "max_concurrent_tasks_exceeded",
					"error_message":           "node concurrency limit reached",
					"visible_indicator_shown": cmd.VisibleIndicator,
				})
				if mErr == nil {
					_ = writeFrame(connCtx, "node.cmd.result", resPayload)
				}
			}
		case "node.exec.v2":
			var execFrame ExecFrame
			if err := json.Unmarshal(env.Payload, &execFrame); err != nil {
				continue
			}
			select {
			case cmdSem <- struct{}{}:
				wg.Add(1)
				go func(ef ExecFrame) {
					defer wg.Done()
					defer func() { <-cmdSem }()
					execCtx, execCancel := context.WithCancel(connCtx)
					r.registerActiveCmd(ef.CommandID, execCancel)
					emitStream := func(sf ExecStreamFrame) {
						if sfPayload, mErr := json.Marshal(sf); mErr == nil {
							_ = writeFrame(connCtx, "node.exec.stream", sfPayload)
						}
					}
					execRes := r.HandleExec(execCtx, &ef, emitStream)
					r.unregisterActiveCmd(ef.CommandID)
					execCancel()
					if resPayload, mErr := json.Marshal(execRes); mErr == nil {
						_ = writeFrame(connCtx, "node.exec.result", resPayload)
					}
				}(execFrame)
			default:
				resPayload, mErr := json.Marshal(ExecResultFrame{
					CommandID:    execFrame.CommandID,
					IntentID:     execFrame.IntentID,
					Status:       "denied",
					ErrorCode:    "max_concurrent_tasks_exceeded",
					ErrorMessage: "node concurrency limit reached",
					Untrusted:    true,
				})
				if mErr == nil {
					_ = writeFrame(connCtx, "node.exec.result", resPayload)
				}
			}
		case "node.exec.v1":
			var execFrame ExecFrame
			if err := json.Unmarshal(env.Payload, &execFrame); err != nil {
				continue
			}
			resPayload, mErr := json.Marshal(ExecResultFrame{
				CommandID:    execFrame.CommandID,
				IntentID:     execFrame.IntentID,
				Status:       "denied",
				ErrorCode:    string(ErrorCodeInvalidArgument),
				ErrorMessage: "node.exec.v1 is unsupported; use node.exec.v2",
				Untrusted:    true,
			})
			if mErr == nil {
				_ = writeFrame(connCtx, "node.exec.result", resPayload)
			}
		}
	}
}
