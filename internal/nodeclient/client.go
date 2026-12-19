package nodeclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/coder/websocket"
)

const maxHTTPResponseBytes = 1 << 20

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
	return PairURI{BaseURL: strings.TrimRight(baseURL, "/"), Code: code, Fingerprint: fp}, nil
}

func nodeOSPlatform() string {
	if runtime.GOOS == "darwin" {
		return "macos"
	}
	return runtime.GOOS
}

func VerifyServerIdentity(ctx context.Context, client *http.Client, baseURL, expectedFP string) (string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	nonceHex := hex.EncodeToString(nonce[:])
	canonicalURL, err := appdevice.CanonicalPublicBaseURL(baseURL)
	if err != nil {
		return "", wrapErr(ErrorCodeInvalidArgument, "invalid server base url", err)
	}
	endpoint := canonicalURL + "/v1/app/identity?nonce=" + url.QueryEscape(nonceHex)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return "", err
	}
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", wrapErr(ErrorCodeNetworkFailed, "fetch server identity", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPResponseBytes))
	if err != nil {
		return "", wrapErr(ErrorCodeNetworkFailed, "read server identity", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", errorf(ErrorCodeNetworkFailed, "server identity returned status %d", resp.StatusCode)
	}
	var proof appdevice.IdentityProof
	if err := json.Unmarshal(raw, &proof); err != nil {
		return "", wrapErr(ErrorCodeInvalidSignature, "decode server identity", err)
	}
	pubRaw, err := base64.StdEncoding.DecodeString(proof.PublicKeyEd25519)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize {
		return "", newErr(ErrorCodeInvalidSignature, "invalid server public key")
	}
	fpSum := sha256.Sum256(pubRaw)
	derivedFP := "sha256:" + hex.EncodeToString(fpSum[:])
	if !strings.EqualFold(derivedFP, strings.TrimSpace(expectedFP)) || !strings.EqualFold(strings.TrimSpace(proof.Fingerprint), derivedFP) {
		return "", newErr(ErrorCodeInvalidSignature, "server fingerprint does not match pairing URI")
	}
	sigRaw, err := base64.StdEncoding.DecodeString(proof.Signature)
	if err != nil || len(sigRaw) != ed25519.SignatureSize {
		return "", newErr(ErrorCodeInvalidSignature, "invalid server identity signature")
	}
	msg := make([]byte, 0, len("aura-app-identity-v1")+1+len(nonce)+1+len(canonicalURL))
	msg = append(msg, "aura-app-identity-v1"...)
	msg = append(msg, 0)
	msg = append(msg, nonce[:]...)
	msg = append(msg, 0)
	msg = append(msg, canonicalURL...)
	if !ed25519.Verify(ed25519.PublicKey(pubRaw), msg, sigRaw) {
		return "", newErr(ErrorCodeInvalidSignature, "server identity proof signature verification failed")
	}
	return proof.PublicKeyEd25519, nil
}

func CompletePairing(ctx context.Context, client *http.Client, parsed PairURI, serverPubB64 string) (*Credentials, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	hostName, _ := os.Hostname()
	if strings.TrimSpace(hostName) == "" {
		hostName = "Aura Desktop Node"
	}
	redeemBody, err := json.Marshal(map[string]any{
		"code":                   parsed.Code,
		"device_name":            hostName,
		"platform":               nodeOSPlatform(),
		"public_key_alg":         "ed25519",
		"public_key_b64":         base64.StdEncoding.EncodeToString(pub),
		"requested_capabilities": []string{"nodes"},
	})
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
	if redeemResp.StatusCode < 200 || redeemResp.StatusCode >= 300 {
		return nil, errorf(ErrorCodeNetworkFailed, "pair redeem returned status %d", redeemResp.StatusCode)
	}
	var redeemOut struct {
		RequestID  string `json:"request_id"`
		PollSecret string `json:"poll_secret"`
	}
	if err := json.Unmarshal(redeemRaw, &redeemOut); err != nil || strings.TrimSpace(redeemOut.RequestID) == "" {
		return nil, newErr(ErrorCodeNetworkFailed, "invalid pair redeem response")
	}

	statusURL := strings.TrimRight(parsed.BaseURL, "/") + "/v1/app/pair/status/" + url.PathEscape(redeemOut.RequestID)
	for range 60 {
		stReq, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, http.NoBody)
		if err != nil {
			return nil, err
		}
		if redeemOut.PollSecret != "" {
			stReq.Header.Set("X-Aura-Pair-Secret", redeemOut.PollSecret)
		}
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
			State       string `json:"state"`
			DeviceID    string `json:"device_id"`
			BearerToken string `json:"bearer_token"`
			Credential  string `json:"credential"`
		}
		if err := json.Unmarshal(stRaw, &stOut); err != nil {
			return nil, wrapErr(ErrorCodeNetworkFailed, "decode pairing status", err)
		}
		switch stOut.State {
		case "approved", "claimed":
			tok := stOut.BearerToken
			if tok == "" {
				tok = stOut.Credential
			}
			return &Credentials{
				ServerURL:       parsed.BaseURL,
				ServerPubKeyB64: serverPubB64,
				Fingerprint:     parsed.Fingerprint,
				DeviceID:        stOut.DeviceID,
				BearerToken:     tok,
				DevicePubKeyB64: base64.StdEncoding.EncodeToString(pub),
				DevicePrivB64:   base64.StdEncoding.EncodeToString(priv),
			}, nil
		case "rejected", "expired":
			return nil, errorf(ErrorCodePermissionDenied, "pairing request %s", stOut.State)
		}
		timer := time.NewTimer(time.Second)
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
	Creds      *Credentials
	Actions    *ActionsFile
	Replay     *ReplayCache
	Outbox     *EventOutbox
	HTTPClient *http.Client
	Clock      func() time.Time
}

func (r *Runner) serverPubKey() (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(r.Creds.ServerPubKeyB64)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, newErr(ErrorCodeInvalidSignature, "invalid pinned server public key")
	}
	return ed25519.PublicKey(raw), nil
}

func (r *Runner) HandleCommand(ctx context.Context, cmd *CommandFrame) (status, errCode, errMsg string, data json.RawMessage) {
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
	wsURL := strings.Replace(strings.TrimRight(r.Creds.ServerURL, "/"), "http://", "ws://", 1)
	wsURL = strings.Replace(wsURL, "https://", "wss://", 1) + "/v1/app/realtime"
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+r.Creds.BearerToken)
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: headers})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return wrapErr(ErrorCodeNetworkFailed, "dial node websocket", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "shutdown") }()

	_, _ = r.Outbox.FlushHTTP(ctx, r.HTTPClient, r.Creds.ServerURL, r.Creds.BearerToken)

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
	helloPayload, err := json.Marshal(map[string]any{
		"protocol_version": ProtocolVersionV1,
		"node_class":       "desktop",
		"os_platform":      nodeOSPlatform(),
		"os_version":       runtime.GOARCH,
		"app_version":      "0.9.0",
		"app_foreground":   true,
		"edge_features":    map[string]any{"local_slm": false, "offline_triage": false, "models": []string{}},
		"capabilities": []map[string]any{
			{"id": "commands.desktop_action", "os_supported": true, "os_permission": "granted", "hazard_class": "reversible_env"},
		},
		"desktop_actions": manifestActions,
	})
	if err != nil {
		return err
	}
	helloFrame, err := json.Marshal(map[string]any{
		"stream":  "node",
		"type":    "node.hello",
		"payload": json.RawMessage(helloPayload),
	})
	if err != nil {
		return err
	}
	if err := conn.Write(ctx, websocket.MessageText, helloFrame); err != nil {
		return wrapErr(ErrorCodeNetworkFailed, "send node.hello", err)
	}

	for {
		_, msg, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var env struct {
			Stream  string          `json:"stream"`
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(msg, &env); err != nil || env.Stream != "node" || env.Type != "node.cmd.v1" {
			continue
		}
		var cmd CommandFrame
		if err := json.Unmarshal(env.Payload, &cmd); err != nil {
			continue
		}
		status, errCode, errMsg, data := r.HandleCommand(ctx, &cmd)
		resPayload, err := json.Marshal(map[string]any{
			"command_id":              cmd.CommandID,
			"intent_id":               cmd.IntentID,
			"status":                  status,
			"error_code":              errCode,
			"error_message":           errMsg,
			"visible_indicator_shown": cmd.VisibleIndicator,
			"data":                    data,
		})
		if err != nil {
			continue
		}
		resFrame, err := json.Marshal(map[string]any{
			"stream":  "node",
			"type":    "node.cmd.result",
			"payload": json.RawMessage(resPayload),
		})
		if err != nil {
			continue
		}
		_ = conn.Write(ctx, websocket.MessageText, resFrame)
	}
}
