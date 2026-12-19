package mesh

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const relayAuthReplayWindow = 5 * time.Minute

type RelayFrame struct {
	RelaySeq int64     `json:"relay_seq"`
	Envelope *Envelope `json:"envelope"`
	StoredAt string    `json:"stored_at"`
}

type RelayClient interface {
	Push(ctx context.Context, relayGroupID string, relayAuthKey []byte, env *Envelope) (int64, error)
	Pull(ctx context.Context, relayGroupID string, relayAuthKey []byte, sinceRelaySeq int64, limit int) ([]RelayFrame, error)
	PushBlob(ctx context.Context, relayGroupID string, relayAuthKey []byte, blobAddr string, ciphertext []byte) error
	PullBlob(ctx context.Context, relayGroupID string, relayAuthKey []byte, blobAddr string) ([]byte, error)
	AcquireCASLease(ctx context.Context, relayGroupID string, relayAuthKey []byte, lease *LeaderLease) error
}

type BlindRelay struct {
	mu            sync.RWMutex
	maxFrameBytes int
	maxGroupItems int
	maxClockSkew  time.Duration
	now           func() time.Time

	groupAuthKeys map[string][]byte
	frames        map[string][]RelayFrame
	blobs         map[string]map[string][]byte
	casLeases     map[string]LeaderLease
	nextSeq       map[string]int64
}

func NewBlindRelay(maxFrameBytes, maxGroupItems int, now func() time.Time) *BlindRelay {
	if maxFrameBytes <= 0 {
		maxFrameBytes = DefaultMaxFrameBytes
	}
	if maxGroupItems <= 0 {
		maxGroupItems = 65536
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &BlindRelay{
		maxFrameBytes: maxFrameBytes,
		maxGroupItems: maxGroupItems,
		maxClockSkew:  DefaultMaxClockSkew,
		now:           now,
		groupAuthKeys: make(map[string][]byte),
		frames:        make(map[string][]RelayFrame),
		blobs:         make(map[string]map[string][]byte),
		casLeases:     make(map[string]LeaderLease),
		nextSeq:       make(map[string]int64),
	}
}

func (r *BlindRelay) RegisterGroup(relayGroupID string, relayAuthKey []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.groupAuthKeys[relayGroupID] = append([]byte(nil), relayAuthKey...)
}

func (r *BlindRelay) verifyAuthLocked(relayGroupID, method, path, timestamp, bodySHA256, providedMAC string) error {
	authKey, ok := r.groupAuthKeys[relayGroupID]
	if !ok || len(authKey) == 0 {
		return errorf(ErrorCodeRelayAuthFailed, "unknown relay group %q", relayGroupID)
	}
	ts, err := time.Parse(time.RFC3339Nano, timestamp)
	if err != nil {
		return errorf(ErrorCodeRelayAuthFailed, "invalid relay request timestamp")
	}
	skew := r.now().UTC().Sub(ts.UTC())
	if skew < 0 {
		skew = -skew
	}
	if skew > relayAuthReplayWindow {
		return errorf(ErrorCodeRelayAuthFailed, "relay request timestamp outside replay window")
	}
	if !VerifyRelayRequestHMAC(authKey, relayGroupID, method, path, timestamp, bodySHA256, providedMAC) {
		return errorf(ErrorCodeRelayAuthFailed, "invalid relay request HMAC")
	}
	return nil
}

func relayFramesPath(relayGroupID string) string {
	return "/v1/groups/" + relayGroupID + "/frames"
}

func relayPullPath(relayGroupID string, sinceRelaySeq int64, limit int) string {
	path := relayFramesPath(relayGroupID) + "?since=" + strconv.FormatInt(sinceRelaySeq, 10)
	if limit > 0 {
		path += "&limit=" + strconv.Itoa(limit)
	}
	return path
}

func relayBlobPath(relayGroupID, blobAddr string) string {
	return "/v1/groups/" + relayGroupID + "/blobs/" + blobAddr
}

func relayLeasePath(relayGroupID string) string {
	return "/v1/groups/" + relayGroupID + "/lease"
}

func (r *BlindRelay) PushSigned(relayGroupID, timestamp, providedMAC string, rawEnvelope []byte) (int64, error) {
	if len(rawEnvelope) > r.maxFrameBytes {
		return 0, errorf(ErrorCodeFrameTooLarge, "frame size %d exceeds max_frame_bytes %d", len(rawEnvelope), r.maxFrameBytes)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	path := relayFramesPath(relayGroupID)
	if err := r.verifyAuthLocked(relayGroupID, http.MethodPost, path, timestamp, sha256Hex(rawEnvelope), providedMAC); err != nil {
		return 0, err
	}
	if len(r.frames[relayGroupID]) >= r.maxGroupItems {
		return 0, errorf(ErrorCodeUnavailable, "relay group quota exceeded")
	}
	var env Envelope
	if err := json.Unmarshal(rawEnvelope, &env); err != nil {
		return 0, wrapError(ErrorCodeInvalidArgument, "invalid envelope JSON", err)
	}
	if env.RelayGroupID != relayGroupID {
		return 0, errorf(ErrorCodeRelayAuthFailed, "envelope relay_group_id mismatch")
	}
	r.nextSeq[relayGroupID]++
	seq := r.nextSeq[relayGroupID]
	r.frames[relayGroupID] = append(r.frames[relayGroupID], RelayFrame{
		RelaySeq: seq,
		Envelope: &env,
		StoredAt: r.now().UTC().Format(time.RFC3339Nano),
	})
	return seq, nil
}

func (r *BlindRelay) Push(_ context.Context, relayGroupID string, relayAuthKey []byte, env *Envelope) (int64, error) {
	if env == nil {
		return 0, errorf(ErrorCodeInvalidArgument, "envelope must not be nil")
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return 0, err
	}
	ts := r.now().UTC().Format(time.RFC3339Nano)
	path := relayFramesPath(relayGroupID)
	mac := ComputeRelayRequestHMAC(relayAuthKey, relayGroupID, http.MethodPost, path, ts, sha256Hex(raw))
	return r.PushSigned(relayGroupID, ts, mac, raw)
}

func (r *BlindRelay) Pull(_ context.Context, relayGroupID string, relayAuthKey []byte, sinceRelaySeq int64, limit int) ([]RelayFrame, error) {
	ts := r.now().UTC().Format(time.RFC3339Nano)
	path := relayPullPath(relayGroupID, sinceRelaySeq, limit)
	bodyDigest := sha256Hex(nil)
	mac := ComputeRelayRequestHMAC(relayAuthKey, relayGroupID, http.MethodGet, path, ts, bodyDigest)

	r.mu.RLock()
	defer r.mu.RUnlock()
	if err := r.verifyAuthLocked(relayGroupID, http.MethodGet, path, ts, bodyDigest, mac); err != nil {
		return nil, err
	}
	all := r.frames[relayGroupID]
	var out []RelayFrame
	for i := range all {
		if all[i].RelaySeq <= sinceRelaySeq {
			continue
		}
		envCopy := *all[i].Envelope
		out = append(out, RelayFrame{
			RelaySeq: all[i].RelaySeq,
			Envelope: &envCopy,
			StoredAt: all[i].StoredAt,
		})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (r *BlindRelay) PushBlob(_ context.Context, relayGroupID string, relayAuthKey []byte, blobAddr string, ciphertext []byte) error {
	if len(ciphertext) > r.maxFrameBytes {
		return errorf(ErrorCodeFrameTooLarge, "blob size %d exceeds max_frame_bytes %d", len(ciphertext), r.maxFrameBytes)
	}
	ts := r.now().UTC().Format(time.RFC3339Nano)
	path := relayBlobPath(relayGroupID, blobAddr)
	bodyDigest := sha256Hex(ciphertext)
	mac := ComputeRelayRequestHMAC(relayAuthKey, relayGroupID, http.MethodPut, path, ts, bodyDigest)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.verifyAuthLocked(relayGroupID, http.MethodPut, path, ts, bodyDigest, mac); err != nil {
		return err
	}
	if r.blobs[relayGroupID] == nil {
		r.blobs[relayGroupID] = make(map[string][]byte)
	}
	if _, exists := r.blobs[relayGroupID][blobAddr]; !exists && len(r.blobs[relayGroupID]) >= r.maxGroupItems {
		return errorf(ErrorCodeUnavailable, "relay group blob quota exceeded")
	}
	r.blobs[relayGroupID][blobAddr] = append([]byte(nil), ciphertext...)
	return nil
}

func (r *BlindRelay) PullBlob(_ context.Context, relayGroupID string, relayAuthKey []byte, blobAddr string) ([]byte, error) {
	ts := r.now().UTC().Format(time.RFC3339Nano)
	path := relayBlobPath(relayGroupID, blobAddr)
	bodyDigest := sha256Hex(nil)
	mac := ComputeRelayRequestHMAC(relayAuthKey, relayGroupID, http.MethodGet, path, ts, bodyDigest)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if err := r.verifyAuthLocked(relayGroupID, http.MethodGet, path, ts, bodyDigest, mac); err != nil {
		return nil, err
	}
	groupBlobs := r.blobs[relayGroupID]
	ct, ok := groupBlobs[blobAddr]
	if !ok {
		return nil, errorf(ErrorCodeNotFound, "relay blob %q not found", blobAddr)
	}
	return append([]byte(nil), ct...), nil
}

func (r *BlindRelay) AcquireCASLease(_ context.Context, relayGroupID string, relayAuthKey []byte, lease *LeaderLease) error {
	if lease == nil || lease.FencingEpoch < 1 {
		return errorf(ErrorCodeInvalidArgument, "valid leader lease is required")
	}
	newExp, err := time.Parse(time.RFC3339Nano, lease.LeaseExpiresAt)
	if err != nil || !newExp.UTC().After(r.now().UTC()) {
		return errorf(ErrorCodeStaleFencingEpoch, "CAS lease requires a valid future lease_expires_at")
	}
	raw, err := json.Marshal(lease)
	if err != nil {
		return err
	}
	ts := r.now().UTC().Format(time.RFC3339Nano)
	path := relayLeasePath(relayGroupID)
	bodyDigest := sha256Hex(raw)
	mac := ComputeRelayRequestHMAC(relayAuthKey, relayGroupID, http.MethodPost, path, ts, bodyDigest)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.verifyAuthLocked(relayGroupID, http.MethodPost, path, ts, bodyDigest, mac); err != nil {
		return err
	}
	cur, exists := r.casLeases[relayGroupID]
	if exists {
		if lease.FencingEpoch == cur.FencingEpoch && lease.LeaderNodeID == cur.LeaderNodeID {
			r.casLeases[relayGroupID] = *lease
			return nil
		}
		if lease.FencingEpoch <= cur.FencingEpoch {
			return errorf(ErrorCodeStaleFencingEpoch, "CAS witness rejected fencing_epoch %d (current %d)", lease.FencingEpoch, cur.FencingEpoch)
		}
		if lease.LeaderNodeID != cur.LeaderNodeID {
			oldExp, parseErr := time.Parse(time.RFC3339Nano, cur.LeaseExpiresAt)
			if parseErr == nil && r.now().UTC().Before(oldExp.UTC().Add(r.maxClockSkew)) {
				return errorf(ErrorCodeStaleFencingEpoch, "CAS witness requires old_lease_expires_at + max_clock_skew before leader takeover")
			}
		}
	}
	r.casLeases[relayGroupID] = *lease
	return nil
}

func (r *BlindRelay) RawFrames(relayGroupID string) []RelayFrame {
	r.mu.RLock()
	defer r.mu.RUnlock()
	src := r.frames[relayGroupID]
	out := make([]RelayFrame, len(src))
	for i := range src {
		envCopy := *src[i].Envelope
		out[i] = RelayFrame{
			RelaySeq: src[i].RelaySeq,
			Envelope: &envCopy,
			StoredAt: src[i].StoredAt,
		}
	}
	return out
}

func (r *BlindRelay) DropFrameBySenderSeq(relayGroupID, senderNodeID string, senderSeq int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	src := r.frames[relayGroupID]
	filtered := make([]RelayFrame, 0, len(src))
	dropped := false
	for i := range src {
		if src[i].Envelope != nil && src[i].Envelope.SenderNodeID == senderNodeID && src[i].Envelope.SenderSeq == senderSeq {
			dropped = true
			continue
		}
		filtered = append(filtered, src[i])
	}
	r.frames[relayGroupID] = filtered
	return dropped
}

type HTTPRelayClient struct {
	baseURL       string
	httpClient    *http.Client
	maxFrameBytes int
	now           func() time.Time
}

func NewHTTPRelayClient(baseURL string, maxFrameBytes int, client *http.Client) *HTTPRelayClient {
	if maxFrameBytes <= 0 {
		maxFrameBytes = DefaultMaxFrameBytes
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &HTTPRelayClient{
		baseURL:       strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		httpClient:    client,
		maxFrameBytes: maxFrameBytes,
		now:           func() time.Time { return time.Now().UTC() },
	}
}

func (c *HTTPRelayClient) doAuthRequest(ctx context.Context, method, path, relayGroupID string, relayAuthKey, body []byte) ([]byte, error) {
	if len(body) > c.maxFrameBytes {
		return nil, errorf(ErrorCodeFrameTooLarge, "request body %d exceeds max_frame_bytes %d", len(body), c.maxFrameBytes)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	ts := c.now().UTC().Format(time.RFC3339Nano)
	bodyDigest := sha256Hex(body)
	mac := ComputeRelayRequestHMAC(relayAuthKey, relayGroupID, method, path, ts, bodyDigest)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Aura-Relay-Group", relayGroupID)
	req.Header.Set("X-Aura-Relay-Timestamp", ts)
	req.Header.Set("X-Aura-Relay-Body-SHA256", bodyDigest)
	req.Header.Set("X-Aura-Relay-HMAC", mac)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "relay request failed", err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, int64(c.maxFrameBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(respBody) > c.maxFrameBytes {
		return nil, errorf(ErrorCodeFrameTooLarge, "relay response exceeds max_frame_bytes")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, errorf(ErrorCodeRelayAuthFailed, "relay rejected authentication (%d)", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errorf(ErrorCodeUnavailable, "relay returned HTTP %d", resp.StatusCode)
	}
	return respBody, nil
}

func (c *HTTPRelayClient) Push(ctx context.Context, relayGroupID string, relayAuthKey []byte, env *Envelope) (int64, error) {
	raw, err := json.Marshal(env)
	if err != nil {
		return 0, err
	}
	respBody, err := c.doAuthRequest(ctx, http.MethodPost, relayFramesPath(relayGroupID), relayGroupID, relayAuthKey, raw)
	if err != nil {
		return 0, err
	}
	var out struct {
		RelaySeq int64 `json:"relay_seq"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return 0, err
	}
	return out.RelaySeq, nil
}

func (c *HTTPRelayClient) Pull(ctx context.Context, relayGroupID string, relayAuthKey []byte, sinceRelaySeq int64, limit int) ([]RelayFrame, error) {
	respBody, err := c.doAuthRequest(ctx, http.MethodGet, relayPullPath(relayGroupID, sinceRelaySeq, limit), relayGroupID, relayAuthKey, nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Frames []RelayFrame `json:"frames"`
	}
	if err := json.Unmarshal(respBody, &out); err != nil {
		return nil, err
	}
	return out.Frames, nil
}

func (c *HTTPRelayClient) PushBlob(ctx context.Context, relayGroupID string, relayAuthKey []byte, blobAddr string, ciphertext []byte) error {
	_, err := c.doAuthRequest(ctx, http.MethodPut, relayBlobPath(relayGroupID, blobAddr), relayGroupID, relayAuthKey, ciphertext)
	return err
}

func (c *HTTPRelayClient) PullBlob(ctx context.Context, relayGroupID string, relayAuthKey []byte, blobAddr string) ([]byte, error) {
	return c.doAuthRequest(ctx, http.MethodGet, relayBlobPath(relayGroupID, blobAddr), relayGroupID, relayAuthKey, nil)
}

func (c *HTTPRelayClient) AcquireCASLease(ctx context.Context, relayGroupID string, relayAuthKey []byte, lease *LeaderLease) error {
	raw, err := json.Marshal(lease)
	if err != nil {
		return err
	}
	_, err = c.doAuthRequest(ctx, http.MethodPost, relayLeasePath(relayGroupID), relayGroupID, relayAuthKey, raw)
	return err
}
