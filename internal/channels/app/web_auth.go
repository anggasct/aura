package appchannel

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
)

const (
	webSessionCookieHTTPS    = "__Host-aura_session"
	webSessionCookieLoopback = "aura_session"
	webCSRFHeader            = "X-Aura-CSRF"
	webDraftKeyHKDFInfo      = "aura-web-draft-key-v1"
)

type DraftKeyStore interface {
	GetOrCreateDraftMasterKey(ctx context.Context) ([]byte, int, error)
}

type SecurityAlert struct {
	Kind           string
	OwnerID        string
	BrowserLabel   string
	WhereKind      string
	ClientIPPrefix string
	OccurredAt     time.Time
}

type InboxNotifier interface {
	NotifySecurityAlert(ctx context.Context, alert *SecurityAlert) error
}

type auditInboxNotifier struct {
	logger *slog.Logger
}

func (n auditInboxNotifier) NotifySecurityAlert(ctx context.Context, alert *SecurityAlert) error {
	if n.logger != nil && alert != nil {
		n.logger.WarnContext(ctx, "web login security alert",
			"kind", alert.Kind,
			"owner_id", alert.OwnerID,
			"browser_label", alert.BrowserLabel,
			"where_kind", alert.WhereKind,
			"client_ip_prefix", alert.ClientIPPrefix,
			"occurred_at", alert.OccurredAt.UTC().Format(time.RFC3339),
		)
	}
	return nil
}

type MeshStatusSummary struct {
	Enabled      bool   `json:"enabled"`
	Role         string `json:"role,omitempty"`
	NodeName     string `json:"node_name,omitempty"`
	IsLeader     bool   `json:"is_leader"`
	FencingEpoch int64  `json:"fencing_epoch"`
	PeerCount    int    `json:"peer_count"`
}

type ServerRuntimeMeta struct {
	Profile       string            `json:"profile"`
	SafeMode      bool              `json:"safe_mode"`
	MeshStatus    MeshStatusSummary `json:"mesh_status"`
	ServerVersion string            `json:"server_version,omitempty"`
	ServerCommit  string            `json:"server_commit,omitempty"`
	ServerBuilt   string            `json:"server_built,omitempty"`
}

type RuntimeMetaProvider interface {
	RuntimeMeta(ctx context.Context) ServerRuntimeMeta
}

type requestAuthContext struct {
	viaCookie    bool
	sessionToken string
	session      *appdevice.WebSession
}

func (a requestAuthContext) webSessionID() string {
	if a.session == nil {
		return ""
	}
	return a.session.SessionID
}

func (a requestAuthContext) webSessionSHA256() string {
	if a.session == nil {
		return ""
	}
	return a.session.SessionSHA256
}

func (a requestAuthContext) webSessionStay() bool {
	if a.session == nil {
		return false
	}
	return a.session.Stay
}

func (a requestAuthContext) webBrowserLabel() string {
	if a.session == nil {
		return ""
	}
	return a.session.BrowserLabel
}

type webSessionResponse struct {
	SessionID       string    `json:"session_id,omitempty"`
	DeviceID        string    `json:"device_id"`
	OwnerID         string    `json:"owner_id"`
	DeviceName      string    `json:"device_name"`
	Platform        string    `json:"platform"`
	Capabilities    []string  `json:"capabilities"`
	CSRFToken       string    `json:"csrf_token"`
	Stay            bool      `json:"stay"`
	ExpiresAt       time.Time `json:"expires_at"`
	PasskeyEnrolled bool      `json:"passkey_enrolled"`
}

type webMeResponse struct {
	SessionID       string            `json:"session_id,omitempty"`
	DeviceID        string            `json:"device_id"`
	OwnerID         string            `json:"owner_id"`
	DeviceName      string            `json:"device_name"`
	Platform        string            `json:"platform"`
	PrincipalClass  string            `json:"principal_class"`
	Capabilities    []string          `json:"capabilities"`
	CSRFToken       string            `json:"csrf_token,omitempty"`
	Stay            bool              `json:"stay"`
	Profile         string            `json:"profile"`
	SafeMode        bool              `json:"safe_mode"`
	MeshStatus      MeshStatusSummary `json:"mesh_status"`
	PasskeyEnrolled bool              `json:"passkey_enrolled"`
}

type webLoginOptionsResponse struct {
	Initialized         bool      `json:"initialized"`
	FingerprintPossible bool      `json:"fingerprint_possible"`
	StayDays            int       `json:"stay_days"`
	MaxDays             int       `json:"max_days"`
	ServerTime          time.Time `json:"server_time"`
}

type webDraftKeyResponse struct {
	KeyB64     string `json:"key_b64"`
	KeyVersion int    `json:"key_version"`
}

type webLogoutResponse struct {
	LoggedOut bool `json:"logged_out"`
}

type webSessionExchangeRequest struct {
	Stay bool `json:"stay"`
}

type webAuthLoginBeginRequest struct {
	DeviceID string `json:"device_id,omitempty"`
}

type webAuthLoginBeginResponse struct {
	*configcontrol.WebAuthnRequestOptions
	ExpiresAt time.Time `json:"expires_at"`
}

type webAuthLoginFinishRequest struct {
	Challenge         string `json:"challenge,omitempty"`
	CredentialID      string `json:"credential_id"`
	ClientDataJSON    string `json:"client_data_json"`
	AuthenticatorData string `json:"authenticator_data"`
	Signature         string `json:"signature"`
	UserHandle        string `json:"user_handle,omitempty"`
	Stay              bool   `json:"stay"`
}

func (h *Handler) webSessionUseSecureCookie(r *http.Request) bool {
	if h != nil && h.cfg != nil {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(h.cfg.PublicBaseURL)), "https://") {
			return true
		}
		if strings.TrimSpace(h.cfg.TLSCertFile) != "" {
			return true
		}
	}
	return r != nil && r.TLS != nil
}

func (h *Handler) readWebSessionCookie(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	if h.webSessionUseSecureCookie(r) {
		c, err := r.Cookie(webSessionCookieHTTPS)
		if err != nil || strings.TrimSpace(c.Value) == "" {
			return "", false
		}
		return strings.TrimSpace(c.Value), true
	}
	if c, err := r.Cookie(webSessionCookieHTTPS); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value), true
	}
	if c, err := r.Cookie(webSessionCookieLoopback); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value), true
	}
	return "", false
}

func (h *Handler) setWebSessionCookie(w http.ResponseWriter, r *http.Request, sessionToken string, created *appdevice.CreatedWebSession) {
	maxAge := 0
	if created != nil && created.Session.Stay {
		now := h.nowUTC()
		remaining := int(created.Session.ExpiresAt.Sub(now).Seconds())
		if remaining < 1 {
			remaining = 1
		}
		maxAge = remaining
	}
	if h.webSessionUseSecureCookie(r) {
		http.SetCookie(w, &http.Cookie{
			Name:     webSessionCookieHTTPS,
			Value:    sessionToken,
			Path:     "/",
			HttpOnly: true,
			Secure:   true,
			SameSite: http.SameSiteStrictMode,
			MaxAge:   maxAge,
		})
		return
	}
	if maxAge > 0 {
		w.Header().Add("Set-Cookie", webSessionCookieLoopback+"="+sessionToken+"; Path=/; Max-Age="+strconv.Itoa(maxAge)+"; HttpOnly; SameSite=Strict")
		return
	}
	w.Header().Add("Set-Cookie", webSessionCookieLoopback+"="+sessionToken+"; Path=/; HttpOnly; SameSite=Strict")
}

func (h *Handler) clearWebSessionCookie(w http.ResponseWriter, r *http.Request) {
	if h.webSessionUseSecureCookie(r) {
		http.SetCookie(w, &http.Cookie{
			Name:     webSessionCookieHTTPS,
			Value:    "",
			Path:     "/",
			HttpOnly: true,
			Secure:   true,
			SameSite: http.SameSiteStrictMode,
			MaxAge:   -1,
			Expires:  time.Unix(0, 0).UTC(),
		})
		return
	}
	w.Header().Add("Set-Cookie", webSessionCookieLoopback+"=; Path=/; Expires=Thu, 01 Jan 1970 00:00:00 GMT; Max-Age=0; HttpOnly; SameSite=Strict")
}

func canonicalOriginFromURL(raw string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Hostname() == "" {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port), true
	}
	if strings.Contains(host, ":") {
		return scheme + "://[" + host + "]", true
	}
	return scheme + "://" + host, true
}

func (h *Handler) allowedOrigins() []string {
	origins := make([]string, 0, 4)
	add := func(origin string) {
		if origin != "" && !slices.Contains(origins, origin) {
			origins = append(origins, origin)
		}
	}
	if h != nil && h.cfg != nil {
		if orig, ok := canonicalOriginFromURL(h.cfg.PublicBaseURL); ok {
			add(orig)
			if parsed, err := url.Parse(orig); err == nil && isLoopbackHost(parsed.Hostname()) {
				addLoopbackOrigins(add, parsed.Scheme, parsed.Port())
			}
		}
		listen := strings.TrimSpace(h.cfg.ListenAddress)
		if listen == "" {
			listen = DefaultListenAddress
		}
		if host, port, err := net.SplitHostPort(listen); err == nil && isLoopbackHost(host) {
			if port != "" && port != "0" {
				scheme := "http"
				if strings.TrimSpace(h.cfg.TLSCertFile) != "" {
					scheme = "https"
				}
				addLoopbackOrigins(add, scheme, port)
			}
		}
	}
	return origins
}

func addLoopbackOrigins(add func(string), scheme, port string) {
	if port == "" || (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		add(scheme + "://127.0.0.1")
		add(scheme + "://localhost")
		add(scheme + "://[::1]")
		return
	}
	add(scheme + "://127.0.0.1:" + port)
	add(scheme + "://localhost:" + port)
	add(scheme + "://[::1]:" + port)
}

func (h *Handler) isAllowedOrigin(rawOrigin string) bool {
	orig, ok := canonicalOriginFromURL(rawOrigin)
	if !ok {
		return false
	}
	return slices.Contains(h.allowedOrigins(), orig)
}

func isAllowedSecFetchSite(r *http.Request) bool {
	sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if sfs == "" {
		return true
	}
	return sfs == "same-origin" || sfs == "none"
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func (h *Handler) validateBrowserOrigin(w http.ResponseWriter, r *http.Request) bool {
	if !isAllowedSecFetchSite(r) || !h.isAllowedOrigin(r.Header.Get("Origin")) {
		writeAppError(w, http.StatusForbidden, ErrorCodeCSRFOrOriginRejected, "origin or fetch-site validation failed")
		return false
	}
	return true
}

func (h *Handler) validateSameOriginGET(w http.ResponseWriter, r *http.Request) bool {
	if !isAllowedSecFetchSite(r) {
		writeAppError(w, http.StatusForbidden, ErrorCodeCSRFOrOriginRejected, "origin or fetch-site validation failed")
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" {
		if !h.isAllowedOrigin(origin) {
			writeAppError(w, http.StatusForbidden, ErrorCodeCSRFOrOriginRejected, "origin or fetch-site validation failed")
			return false
		}
		return true
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "same-origin") {
		return true
	}
	writeAppError(w, http.StatusForbidden, ErrorCodeCSRFOrOriginRejected, "origin or fetch-site validation failed")
	return false
}

func (h *Handler) isPasskeyEnrolled(ctx context.Context, deviceID string) bool {
	if h.webauthn == nil || strings.TrimSpace(deviceID) == "" {
		return false
	}
	creds, err := h.webauthn.ListWebAuthnCredentials(ctx, deviceID)
	return err == nil && len(creds) > 0
}

func (h *Handler) buildUnlockWebAuthnOptions(ctx context.Context, dev *appdevice.Device, canonicalMsg []byte) *configcontrol.WebAuthnRequestOptions {
	if dev == nil || dev.Platform != appdevice.PlatformWeb || h.webauthn == nil || len(canonicalMsg) == 0 {
		return nil
	}
	creds, err := h.webauthn.ListWebAuthnCredentials(ctx, dev.ID)
	if err != nil || len(creds) == 0 {
		return nil
	}
	sum := sha256.Sum256(canonicalMsg)
	challengeB64 := base64.RawURLEncoding.EncodeToString(sum[:])
	opts, err := h.webauthn.BuildWebAuthnAssertionOptions(ctx, dev.ID, challengeB64)
	if err != nil {
		return nil
	}
	return opts
}

func (h *Handler) handleWebSessionExchange(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, authCtx requestAuthContext) {
	if authCtx.viaCookie {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "bearer device credential is required to exchange for a web session")
		return
	}
	if !h.validateBrowserOrigin(w, r) {
		return
	}
	if dev.Platform != appdevice.PlatformWeb {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "web session exchange requires platform web device")
		return
	}
	var body webSessionExchangeRequest
	if r.Body != nil {
		raw, readErr := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if readErr != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "failed to read request body")
			return
		}
		if strings.TrimSpace(string(raw)) != "" {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid json payload")
				return
			}
		}
	}
	netInfo := h.resolveClientNetwork(r)
	created, err := h.store.CreateWebSessionWithMeta(r.Context(), &appdevice.WebSessionCreateOptions{
		DeviceID:       dev.ID,
		UserAgent:      r.UserAgent(),
		ClientIPPrefix: netInfo.ClientIPPrefix,
		LoginMethod:    appdevice.WebLoginMethodPair,
		Stay:           body.Stay,
	})
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.setWebSessionCookie(w, r, created.SessionToken, created)
	writeJSON(w, http.StatusOK, webSessionResponse{
		SessionID:       created.Session.SessionID,
		DeviceID:        dev.ID,
		OwnerID:         dev.OwnerID,
		DeviceName:      dev.Name,
		Platform:        dev.Platform,
		Capabilities:    dev.Capabilities,
		CSRFToken:       created.CSRFToken,
		Stay:            created.Session.Stay,
		ExpiresAt:       created.Session.ExpiresAt,
		PasskeyEnrolled: h.isPasskeyEnrolled(r.Context(), dev.ID),
	})
}

func (h *Handler) handleWebAuthLoginBegin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	netInfo := h.resolveClientNetwork(r)
	if !h.publicLimiter.Allow("weblogin:" + netInfo.NetworkBucket) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "rate limit exceeded")
		return
	}
	if !h.validateBrowserOrigin(w, r) {
		return
	}
	if h.store == nil || h.webauthn == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "webauthn login service is unavailable")
		return
	}
	var body webAuthLoginBeginRequest
	if r.Body != nil {
		defer func() { _ = r.Body.Close() }()
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBodyBytes+1))
		if err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "failed to read request body")
			return
		}
		if len(raw) > maxJSONBodyBytes {
			writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "request body exceeds maximum size")
			return
		}
		if strings.TrimSpace(string(raw)) != "" {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid json payload")
				return
			}
		}
	}

	chal, err := h.store.IssueWebAuthChallenge(r.Context(), body.DeviceID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	opts, err := h.webauthn.BuildWebAuthnAssertionOptions(r.Context(), chal.DeviceID, chal.ChallengeB64)
	if err != nil {
		writeConfigControlError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, webAuthLoginBeginResponse{
		WebAuthnRequestOptions: opts,
		ExpiresAt:              chal.ExpiresAt,
	})
}

func extractChallengeFromClientData(clientDataB64 string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.TrimSpace(clientDataB64), "="))
	if err != nil {
		raw, err = base64.StdEncoding.DecodeString(strings.TrimSpace(clientDataB64))
		if err != nil {
			return "", err
		}
	}
	var parsed struct {
		Challenge string `json:"challenge"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	return strings.TrimSpace(parsed.Challenge), nil
}

func (h *Handler) handleWebAuthLoginFinish(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	netInfo := h.resolveClientNetwork(r)
	if !h.publicLimiter.Allow("weblogin:" + netInfo.NetworkBucket) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "rate limit exceeded")
		return
	}
	if !h.validateBrowserOrigin(w, r) {
		return
	}
	if h.store == nil || h.webauthn == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "webauthn login service is unavailable")
		return
	}
	var body webAuthLoginFinishRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	challenge, err := extractChallengeFromClientData(body.ClientDataJSON)
	if err != nil || challenge == "" {
		writeAppError(w, http.StatusUnauthorized, ErrorCodeUnlockProofInvalid, "invalid webauthn client_data_json")
		return
	}
	if trimmed := strings.TrimSpace(body.Challenge); trimmed != "" && trimmed != challenge {
		writeAppError(w, http.StatusUnauthorized, ErrorCodeUnlockProofInvalid, "webauthn challenge mismatch")
		return
	}

	consumed, err := h.store.ConsumeWebAuthChallenge(r.Context(), challenge)
	if err != nil {
		writeAppError(w, http.StatusUnauthorized, ErrorCodeUnlockProofInvalid, "webauthn login challenge is invalid, expired, or already used")
		return
	}

	deviceID, err := h.webauthn.VerifyWebAuthnLoginAssertion(r.Context(), challenge, consumed.DeviceID, &configcontrol.WebAuthnAssertion{
		CredentialID:      body.CredentialID,
		ClientDataJSON:    body.ClientDataJSON,
		AuthenticatorData: body.AuthenticatorData,
		Signature:         body.Signature,
		UserHandle:        body.UserHandle,
	})
	if err != nil {
		writeAppError(w, http.StatusUnauthorized, ErrorCodeUnlockProofInvalid, "webauthn assertion verification failed")
		return
	}

	dev, found, err := h.store.GetDevice(r.Context(), deviceID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if !found {
		writeAppError(w, http.StatusUnauthorized, ErrorCodeUnauthorized, "unknown device")
		return
	}
	if !dev.Active() {
		writeAppError(w, http.StatusUnauthorized, ErrorCode(appdevice.ErrorCodeDeviceRevoked), "device has been revoked")
		return
	}
	if dev.Platform != appdevice.PlatformWeb {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "passkey login requires platform web device")
		return
	}

	created, err := h.store.CreateWebSessionWithMeta(r.Context(), &appdevice.WebSessionCreateOptions{
		DeviceID:         dev.ID,
		UserAgent:        r.UserAgent(),
		ClientIPPrefix:   netInfo.ClientIPPrefix,
		LoginMethod:      appdevice.WebLoginMethodPasskey,
		Stay:             body.Stay,
		ExemptDeviceIdle: true,
	})
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.setWebSessionCookie(w, r, created.SessionToken, created)
	writeJSON(w, http.StatusOK, webSessionResponse{
		SessionID:       created.Session.SessionID,
		DeviceID:        dev.ID,
		OwnerID:         dev.OwnerID,
		DeviceName:      dev.Name,
		Platform:        dev.Platform,
		Capabilities:    dev.Capabilities,
		CSRFToken:       created.CSRFToken,
		Stay:            created.Session.Stay,
		ExpiresAt:       created.Session.ExpiresAt,
		PasskeyEnrolled: true,
	})
}

func (h *Handler) handleWebLoginOptions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	netInfo := h.resolveClientNetwork(r)
	if !h.publicLimiter.Allow("webloginopts:" + netInfo.NetworkBucket) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "rate limit exceeded")
		return
	}
	initialized := false
	if h.store != nil {
		hasOwner, err := h.store.HasActiveOwnerDevice(r.Context())
		if err != nil {
			writeFaultError(w, err)
			return
		}
		initialized = hasOwner
	}
	stayDays, maxDays := h.webSessionPolicy()
	writeJSON(w, http.StatusOK, webLoginOptionsResponse{
		Initialized:         initialized,
		FingerprintPossible: h.isSecureWebAuthnOrigin(r),
		StayDays:            stayDays,
		MaxDays:             maxDays,
		ServerTime:          h.nowUTC(),
	})
}

func (h *Handler) handleWebDraftKey(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, authCtx requestAuthContext) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !authCtx.viaCookie {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "web session cookie is required")
		return
	}
	if h.draftKeys == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "draft key service is unavailable")
		return
	}
	masterKey, keyVersion, err := h.draftKeys.GetOrCreateDraftMasterKey(r.Context())
	if err != nil {
		writeFaultError(w, err)
		return
	}
	derived, err := hkdf.Key(sha256.New, masterKey, []byte(dev.OwnerID), webDraftKeyHKDFInfo+"\x00"+dev.OwnerID, 32)
	if err != nil {
		writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to derive draft key")
		return
	}
	writeJSON(w, http.StatusOK, webDraftKeyResponse{
		KeyB64:     base64.StdEncoding.EncodeToString(derived),
		KeyVersion: keyVersion,
	})
}

func (h *Handler) isSecureWebAuthnOrigin(r *http.Request) bool {
	if h == nil || h.webauthn == nil {
		return false
	}
	if h.webSessionUseSecureCookie(r) {
		return true
	}
	if r == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		peerIP, ok := parseSingleAddrOrPort(r.RemoteAddr)
		if ok && addrInPrefixes(peerIP, h.trustedProxyPrefixes()) {
			return true
		}
	}
	if rawOrigin := strings.TrimSpace(r.Header.Get("Origin")); rawOrigin != "" {
		if parsed, err := url.Parse(rawOrigin); err == nil {
			if strings.EqualFold(parsed.Scheme, "https") || isLoopbackHost(parsed.Hostname()) {
				return true
			}
			return false
		}
	}
	host := strings.TrimSpace(r.Host)
	if hName, _, splitErr := net.SplitHostPort(host); splitErr == nil {
		host = hName
	}
	return isLoopbackHost(host)
}

func (h *Handler) handleWebMe(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, authCtx requestAuthContext) {
	meta := ServerRuntimeMeta{Profile: "core"}
	if h.runtimeMeta != nil {
		meta = h.runtimeMeta.RuntimeMeta(r.Context())
	}
	resp := webMeResponse{
		SessionID:       authCtx.webSessionID(),
		DeviceID:        dev.ID,
		OwnerID:         dev.OwnerID,
		DeviceName:      dev.Name,
		Platform:        dev.Platform,
		PrincipalClass:  dev.PrincipalClass,
		Capabilities:    dev.Capabilities,
		Stay:            authCtx.webSessionStay(),
		Profile:         meta.Profile,
		SafeMode:        meta.SafeMode,
		MeshStatus:      meta.MeshStatus,
		PasskeyEnrolled: h.isPasskeyEnrolled(r.Context(), dev.ID),
	}
	if authCtx.viaCookie {
		resp.CSRFToken = appdevice.DeriveWebSessionCSRF(authCtx.sessionToken)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleWebLogout(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, authCtx requestAuthContext) {
	if !authCtx.viaCookie {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "web logout requires a cookie-authenticated session")
		return
	}
	actorLabel := h.actorDeviceLabel(dev, authCtx)
	revoked, err := h.store.RevokeWebSessionWithCleanupActor(r.Context(), authCtx.sessionToken, actorLabel, h.passkeyCheckerFunc())
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if h.wsMgr != nil {
		h.wsMgr.closeWebSessionWithNotice(r.Context(), revoked.SessionSHA256, revoked.ByDeviceLabel, revoked.RevokedAt)
		if revoked.DeviceRevoked {
			h.wsMgr.closeDeviceWithNotice(r.Context(), revoked.DeviceID, revoked.ByDeviceLabel, revoked.RevokedAt)
		}
	}
	h.clearWebSessionCookie(w, r)
	writeJSON(w, http.StatusOK, webLogoutResponse{LoggedOut: true})
}
