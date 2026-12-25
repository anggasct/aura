package appchannel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	checkAddressRatePerMin     = 5
	checkAddressTimeout        = 10 * time.Second
	checkAddressMaxBodyBytes   = 64 * 1024
	identityProbeTTL           = 10 * time.Second
	identityProbeMaxEntries    = 64
	checkAddressResultOK       = "ok"
	checkAddressResultNoAnswer = "no_answer"
	checkAddressResultOther    = "other_server"
	checkAddressResultPrivate  = "private"
)

type identityProbeEntry struct {
	origin    string
	expiresAt time.Time
}

type identityProbeStore struct {
	clock   func() time.Time
	mu      sync.Mutex
	entries map[string]identityProbeEntry
}

func newIdentityProbeStore(clock func() time.Time) *identityProbeStore {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &identityProbeStore{
		clock:   clock,
		entries: make(map[string]identityProbeEntry),
	}
}

func (s *identityProbeStore) pruneLocked(now time.Time) {
	for k, v := range s.entries {
		if !now.Before(v.expiresAt) {
			delete(s.entries, k)
		}
	}
}

func (s *identityProbeStore) Register(nonce, canonicalOrigin string, ttl time.Duration) {
	if s == nil || nonce == "" || canonicalOrigin == "" {
		return
	}
	now := s.clock().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	if len(s.entries) >= identityProbeMaxEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range s.entries {
			if oldestKey == "" || v.expiresAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.expiresAt
			}
		}
		if oldestKey != "" {
			delete(s.entries, oldestKey)
		}
	}
	s.entries[nonce] = identityProbeEntry{
		origin:    canonicalOrigin,
		expiresAt: now.Add(ttl),
	}
}

func (s *identityProbeStore) Consume(nonce, canonicalOrigin string) bool {
	if s == nil || nonce == "" || canonicalOrigin == "" {
		return false
	}
	now := s.clock().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	entry, ok := s.entries[nonce]
	if !ok || !now.Before(entry.expiresAt) || entry.origin != canonicalOrigin {
		return false
	}
	delete(s.entries, nonce)
	return true
}

func (s *identityProbeStore) Delete(nonce string) {
	if s == nil || nonce == "" {
		return
	}
	s.mu.Lock()
	delete(s.entries, nonce)
	s.mu.Unlock()
}

type relayCheckAddressRequest struct {
	Address string `json:"address"`
}

type relayCheckAddressResponse struct {
	Result string `json:"result"`
}

type relayEnableRequest struct {
	Mode         string                     `json:"mode"`
	URL          string                     `json:"url,omitempty"`
	Address      string                     `json:"address,omitempty"`
	BaseRevision int64                      `json:"base_revision"`
	UnlockProof  *configcontrol.UnlockProof `json:"unlock_proof,omitempty"`
}

type configLockedErrorEnvelope struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	File string `json:"file"`
}

func RelayEnablePayloadSHA256(mode, relayURL, address string) (string, error) {
	return configcontrol.CanonicalSHA256(map[string]any{
		"action":  "relay_enable",
		"mode":    mode,
		"url":     relayURL,
		"address": address,
	})
}

func isPublicHTTPSAddress(raw string) bool {
	canonical, err := appdevice.CanonicalPublicBaseURL(raw)
	if err != nil {
		return false
	}
	u, err := url.Parse(canonical)
	if err != nil || u.Scheme != "https" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" || isLoopbackHost(host) || strings.HasSuffix(host, ".localhost") {
		return false
	}
	if addr, pErr := netip.ParseAddr(host); pErr == nil {
		return egress.ValidateIP(net.IP(addr.Unmap().AsSlice())) == nil
	}
	return true
}

func isPrivateOnlyDomainSuffix(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	for _, suffix := range []string{".localhost", ".local", ".ts.net", ".lan", ".internal", ".home.arpa"} {
		if strings.HasSuffix(h, suffix) {
			return true
		}
	}
	return false
}

func hardenCheckAddressClient(base *http.Client) *http.Client {
	cloned := *base
	cloned.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &cloned
}

func (h *Handler) relayStatus() RelayStatus {
	st := h.relay.Status()
	st.OfficialURL = OfficialRelayURL()
	phoneAddr := h.CurrentPhoneAddress()
	switch {
	case phoneAddr != "" || isPublicHTTPSAddress(h.cfg.PublicBaseURL):
		st.Mode = RelayModeAddress
	case st.Enabled && st.RelayURL != "":
		if st.OfficialURL != "" && matchesCanonicalRelayURL(st.RelayURL, st.OfficialURL) {
			st.Mode = RelayModeOfficial
		} else {
			st.Mode = RelayModeCustom
		}
	default:
		st.Mode = RelayModeOff
	}
	return st
}

func (h *Handler) lookupHostIPs(ctx context.Context, host string) ([]net.IP, error) {
	if h.egressResolver != nil {
		return h.egressResolver.LookupIP(ctx, host)
	}
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

func (h *Handler) handleRelayCheckAddress(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if !requireOwnerConfigAdmin(w, dev) {
		return
	}
	if !h.checkAddressLimiter.Allow("checkaddr:" + dev.OwnerID) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "address check rate limit exceeded")
		return
	}
	if h.identity == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "server identity is unavailable")
		return
	}
	var body relayCheckAddressRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	canonical, err := appdevice.CanonicalPublicBaseURL(body.Address)
	if err != nil {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "address must be a valid https URL")
		return
	}
	parsed, err := url.Parse(canonical)
	if err != nil || parsed.Scheme != "https" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "address must use https scheme")
		return
	}

	probeCtx, cancel := context.WithTimeout(r.Context(), checkAddressTimeout)
	defer cancel()

	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(parsed.Hostname())), ".")
	if isLoopbackHost(host) || strings.HasSuffix(host, ".localhost") {
		writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultPrivate})
		return
	}
	if addr, parseAddrErr := netip.ParseAddr(host); parseAddrErr == nil {
		if egress.ValidateIP(net.IP(addr.Unmap().AsSlice())) != nil {
			writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultPrivate})
			return
		}
	} else {
		ips, lookupErr := h.lookupHostIPs(probeCtx, host)
		if lookupErr != nil || len(ips) == 0 {
			if isPrivateOnlyDomainSuffix(host) {
				writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultPrivate})
				return
			}
			writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultNoAnswer})
			return
		}
		for _, ip := range ips {
			if egress.ValidateIP(ip) != nil {
				writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultPrivate})
				return
			}
		}
	}

	var nonceRaw [16]byte
	if _, err := rand.Read(nonceRaw[:]); err != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to generate probe nonce")
		return
	}
	nonce := hex.EncodeToString(nonceRaw[:])
	h.identityProbes.Register(nonce, canonical, identityProbeTTL)
	defer h.identityProbes.Delete(nonce)

	probeURL := canonical + "/v1/app/identity?nonce=" + nonce + "&origin=" + url.QueryEscape(canonical)
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL, http.NoBody)
	if err != nil {
		writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultNoAnswer})
		return
	}

	client := h.checkAddressClient
	if client == nil {
		client = hardenCheckAddressClient(egress.NewAPIClient(h.egressResolver))
		defer client.CloseIdleConnections()
	}

	resp, err := client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultNoAnswer})
		return
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultNoAnswer})
		return
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, checkAddressMaxBodyBytes+1))
	if err != nil || len(raw) > checkAddressMaxBodyBytes {
		writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultNoAnswer})
		return
	}
	var proof appdevice.IdentityProof
	if err := json.Unmarshal(raw, &proof); err != nil {
		writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultNoAnswer})
		return
	}
	if proof.Nonce != nonce || proof.PublicBaseURL != canonical {
		writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultNoAnswer})
		return
	}
	pubBytes, err := base64.StdEncoding.DecodeString(proof.PublicKeyEd25519)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultNoAnswer})
		return
	}
	sum := sha256.Sum256(pubBytes)
	expectedFP := "sha256:" + hex.EncodeToString(sum[:])
	if proof.Fingerprint != expectedFP {
		writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultNoAnswer})
		return
	}
	if err := appdevice.VerifyIdentityChallenge(ed25519.PublicKey(pubBytes), nonce, canonical, proof.Signature); err != nil {
		writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultNoAnswer})
		return
	}
	if proof.Fingerprint == h.identity.Fingerprint() {
		writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultOK})
		return
	}
	writeJSON(w, http.StatusOK, relayCheckAddressResponse{Result: checkAddressResultOther})
}

func writeRelayEnableError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	var lockedErr *ConfigLockedError
	if errors.As(err, &lockedErr) {
		var env configLockedErrorEnvelope
		env.Error.Code = string(ErrorCodeConfigLocked)
		env.Error.Message = lockedErr.Error()
		env.File = lockedErr.File
		writeJSON(w, http.StatusConflict, env)
		return
	}
	if fault.HasCode(err, ErrorCodeRelayUnreachable) {
		writeAppError(w, http.StatusBadGateway, ErrorCodeRelayUnreachable, err.Error())
		return
	}
	writeConfigControlError(w, err)
}

func (h *Handler) handleRelayEnable(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if !requireOwnerConfigAdmin(w, dev) {
		return
	}
	if h.configControl == nil || h.relay == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "relay configuration control is unavailable")
		return
	}
	var body relayEnableRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}

	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	var (
		targetRelayURL string
		patch          map[string]any
	)
	switch mode {
	case RelayModeOfficial:
		targetRelayURL = OfficialRelayURL()
		if targetRelayURL == "" {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "official connection service is not configured in this build")
			return
		}
		patch = map[string]any{
			"channels": map[string]any{
				"app": map[string]any{
					"phone_address": "",
					"relay": map[string]any{
						"enabled": true,
						"url":     targetRelayURL,
					},
				},
			},
		}
	case RelayModeCustom:
		targetRelayURL = strings.TrimSpace(body.URL)
		if targetRelayURL == "" {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "url is required for custom relay mode")
			return
		}
		probeCfg := DefaultRelayConfig()
		probeCfg.Enabled = true
		probeCfg.URL = targetRelayURL
		if err := probeCfg.Validate(); err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error())
			return
		}
		patch = map[string]any{
			"channels": map[string]any{
				"app": map[string]any{
					"phone_address": "",
					"relay": map[string]any{
						"enabled": true,
						"url":     targetRelayURL,
					},
				},
			},
		}
	case RelayModeAddress:
		canonicalAddr, err := appdevice.CanonicalPublicBaseURL(body.Address)
		if err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "address must be a valid https URL")
			return
		}
		parsed, err := url.Parse(canonicalAddr)
		if err != nil || parsed.Scheme != "https" {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "address must use https scheme")
			return
		}
		patch = map[string]any{
			"channels": map[string]any{
				"app": map[string]any{
					"phone_address": canonicalAddr,
					"relay": map[string]any{
						"enabled": false,
					},
				},
			},
		}
	default:
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "mode must be official, custom, or address")
		return
	}

	payloadSHA, err := RelayEnablePayloadSHA256(body.Mode, body.URL, body.Address)
	if err != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to compute challenge digest")
		return
	}

	if err := h.configControl.PreflightRelayPatch(r.Context(), dev, body.BaseRevision, patch, payloadSHA, body.UnlockProof); err != nil {
		writeRelayEnableError(w, err)
		return
	}

	var applyRes *ConfigApplyResponse
	if mode == RelayModeOfficial || mode == RelayModeCustom {
		if err := h.relay.ProbeAndApply(r.Context(), targetRelayURL, func(commitCtx context.Context) error {
			res, commitErr := h.configControl.CommitRelayPatch(commitCtx, dev, body.BaseRevision, patch, payloadSHA, body.UnlockProof)
			if commitErr != nil {
				return commitErr
			}
			applyRes = res
			return nil
		}); err != nil {
			writeRelayEnableError(w, err)
			return
		}
	} else {
		res, commitErr := h.configControl.CommitRelayPatch(r.Context(), dev, body.BaseRevision, patch, payloadSHA, body.UnlockProof)
		if commitErr != nil {
			writeRelayEnableError(w, commitErr)
			return
		}
		applyRes = res
	}

	h.broadcastConfigEvents(dev.OwnerID, applyRes)
	writeJSON(w, http.StatusOK, h.relayStatus())
}
