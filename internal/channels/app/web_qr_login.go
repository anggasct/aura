package appchannel

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	qrPollRatePerMin       = 120
	cliRedeemMaxFailures   = 5
	cliRedeemLockoutWindow = 10 * time.Minute
	webQRApproveDomain     = "aura-web-qr-approve-v1"
)

type cliLoginLockoutEntry struct {
	failures    int
	lockedUntil time.Time
	lastSeen    time.Time
}

type cliLoginLockout struct {
	mu      sync.Mutex
	clock   func() time.Time
	entries map[string]cliLoginLockoutEntry
}

func newCLILoginLockout(clock func() time.Time) *cliLoginLockout {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &cliLoginLockout{
		clock:   clock,
		entries: map[string]cliLoginLockoutEntry{},
	}
}

func (l *cliLoginLockout) IsLocked(ip string) bool {
	if l == nil {
		return true
	}
	now := l.clock().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()
	ent, ok := l.entries[ip]
	if !ok {
		return false
	}
	if !ent.lockedUntil.IsZero() && now.Before(ent.lockedUntil) {
		return true
	}
	return false
}

func (l *cliLoginLockout) RecordFailure(ip string) bool {
	if l == nil {
		return true
	}
	now := l.clock().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) >= 4096 {
		for k, v := range l.entries {
			if now.Sub(v.lastSeen) >= cliRedeemLockoutWindow && !now.Before(v.lockedUntil) {
				delete(l.entries, k)
			}
		}
		if _, exists := l.entries[ip]; !exists && len(l.entries) >= 4096 {
			var oldestKey string
			var oldestTime time.Time
			for k, v := range l.entries {
				if oldestKey == "" || v.lastSeen.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.lastSeen
				}
			}
			if oldestKey != "" {
				delete(l.entries, oldestKey)
			}
		}
	}
	ent := l.entries[ip]
	if !ent.lockedUntil.IsZero() && !now.Before(ent.lockedUntil) {
		ent.failures = 0
		ent.lockedUntil = time.Time{}
	}
	if !ent.lastSeen.IsZero() && now.Sub(ent.lastSeen) >= cliRedeemLockoutWindow {
		ent.failures = 0
	}
	ent.failures++
	ent.lastSeen = now
	locked := ent.failures >= cliRedeemMaxFailures
	if locked {
		ent.lockedUntil = now.Add(cliRedeemLockoutWindow)
	}
	l.entries[ip] = ent
	return locked
}

func (l *cliLoginLockout) Reset(ip string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, ip)
}

type webQRLoginStartResponse struct {
	LoginID          string    `json:"login_id"`
	PollToken        string    `json:"poll_token"`
	QRURI            string    `json:"qr_uri"`
	VerificationCode string    `json:"verification_code"`
	ExpiresAt        time.Time `json:"expires_at"`
}

type webQRLoginInspectResponse struct {
	LoginID        string    `json:"login_id"`
	State          string    `json:"state"`
	BrowserLabel   string    `json:"browser_label"`
	ClientIPPrefix string    `json:"client_ip_prefix"`
	ExpiresAt      time.Time `json:"expires_at"`
}

type webQRLoginApproveRequest struct {
	VerificationCode string                       `json:"verification_code"`
	UnlockProof      *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type webQRLoginStateResponse struct {
	LoginID string `json:"login_id"`
	State   string `json:"state"`
}

type webQRLoginStatusResponse struct {
	LoginID   string              `json:"login_id"`
	State     string              `json:"state"`
	ExpiresAt time.Time           `json:"expires_at"`
	Session   *webSessionResponse `json:"session,omitempty"`
}

type webCLILoginRedeemRequest struct {
	Code string `json:"code"`
}

type webSessionItemResponse struct {
	SessionID       string    `json:"session_id"`
	DeviceID        string    `json:"device_id"`
	BrowserLabel    string    `json:"browser_label"`
	ClientIPPrefix  string    `json:"client_ip_prefix"`
	LoginMethod     string    `json:"login_method"`
	PasskeyEnrolled bool      `json:"passkey_enrolled"`
	CreatedAt       time.Time `json:"created_at"`
	LastSeenAt      time.Time `json:"last_seen_at"`
	ExpiresAt       time.Time `json:"expires_at"`
	IsCurrent       bool      `json:"is_current"`
}

type webSessionsListResponse struct {
	Sessions []webSessionItemResponse `json:"sessions"`
}

type webSessionRevokeResponse struct {
	Revoked   bool   `json:"revoked"`
	SessionID string `json:"session_id"`
}

type webSessionsRevokeAllResponse struct {
	RevokedCount      int      `json:"revoked_count"`
	RevokedSessionIDs []string `json:"revoked_session_ids"`
}

func isPublicWebQRLoginPath(path, method string) bool {
	tail := strings.TrimPrefix(path, "/v1/app/web/qr-login/")
	loginID, action, ok := strings.Cut(tail, "/")
	if !ok || strings.TrimSpace(loginID) == "" || strings.Contains(action, "/") {
		return false
	}
	return (action == "status" && method == http.MethodGet) ||
		(action == "cancel" && method == http.MethodPost)
}

func (h *Handler) handleWebQRLoginStart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip := remoteAddrIP(r.RemoteAddr)
	if !h.publicLimiter.Allow("webqrstart:"+ip) || !h.globalPairLimiter.Allow("webqrstart:global") {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "rate limit exceeded")
		return
	}
	if !h.validateBrowserOrigin(w, r) {
		return
	}
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return
	}
	started, err := h.store.StartWebQRLogin(r.Context(), &appdevice.StartWebQRLoginRequest{
		UserAgent:  r.UserAgent(),
		RemoteAddr: r.RemoteAddr,
	})
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, webQRLoginStartResponse{
		LoginID:          started.LoginID,
		PollToken:        started.PollToken,
		QRURI:            started.QRURI,
		VerificationCode: started.VerificationCode,
		ExpiresAt:        started.ExpiresAt,
	})
}

func (h *Handler) handlePublicWebQRLogin(w http.ResponseWriter, r *http.Request, tail string) {
	w.Header().Set("Cache-Control", "no-store")
	loginID, action, ok := strings.Cut(tail, "/")
	if !ok || strings.TrimSpace(loginID) == "" || strings.Contains(action, "/") {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "qr login endpoint not found")
		return
	}
	ip := remoteAddrIP(r.RemoteAddr)
	switch {
	case action == "status" && r.Method == http.MethodGet:
		if !h.qrPollLimiter.Allow("webqrstatus:" + ip) {
			writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "rate limit exceeded")
			return
		}
		if !h.validateBrowserOrigin(w, r) {
			return
		}
		if h.store == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
			return
		}
		pollToken, hasBearer := extractBearer(r)
		if !hasBearer {
			writeAppError(w, http.StatusUnauthorized, ErrorCodeUnauthorized, "poll token bearer authorization is required")
			return
		}
		res, err := h.store.PollOrClaimWebQRLogin(r.Context(), &appdevice.ClaimWebQRLoginRequest{
			LoginID:    loginID,
			PollToken:  pollToken,
			UserAgent:  r.UserAgent(),
			RemoteAddr: r.RemoteAddr,
		})
		if err != nil {
			writeFaultError(w, err)
			return
		}
		resp := webQRLoginStatusResponse{
			LoginID:   res.LoginID,
			State:     res.State,
			ExpiresAt: res.ExpiresAt,
		}
		if res.State == appdevice.WebQRStateClaimed && res.ClaimedDevice != nil && res.CreatedSession != nil {
			h.setWebSessionCookie(w, r, res.CreatedSession.SessionToken)
			resp.Session = &webSessionResponse{
				SessionID:       res.CreatedSession.Session.SessionID,
				DeviceID:        res.ClaimedDevice.ID,
				OwnerID:         res.ClaimedDevice.OwnerID,
				DeviceName:      res.ClaimedDevice.Name,
				Platform:        res.ClaimedDevice.Platform,
				Capabilities:    res.ClaimedDevice.Capabilities,
				CSRFToken:       res.CreatedSession.CSRFToken,
				ExpiresAt:       res.CreatedSession.Session.ExpiresAt,
				PasskeyEnrolled: false,
			}
		}
		writeJSON(w, http.StatusOK, resp)

	case action == "cancel" && r.Method == http.MethodPost:
		if !h.publicLimiter.Allow("webqrcancel:" + ip) {
			writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "rate limit exceeded")
			return
		}
		if !h.validateBrowserOrigin(w, r) {
			return
		}
		if h.store == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
			return
		}
		pollToken, hasBearer := extractBearer(r)
		if !hasBearer {
			writeAppError(w, http.StatusUnauthorized, ErrorCodeUnauthorized, "poll token bearer authorization is required")
			return
		}
		view, err := h.store.CancelWebQRLogin(r.Context(), loginID, pollToken)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, webQRLoginStateResponse{
			LoginID: view.LoginID,
			State:   view.State,
		})

	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "qr login endpoint not found")
	}
}

func (h *Handler) handleAuthWebQRLogin(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "qr login approval is owner-only")
		return
	}
	if dev.Platform == appdevice.PlatformWeb {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "qr login must be approved from a paired non-web app device")
		return
	}
	if !requireCap(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	loginID, action, ok := strings.Cut(tail, "/")
	if !ok || strings.TrimSpace(loginID) == "" || strings.Contains(action, "/") {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "qr login endpoint not found")
		return
	}
	switch {
	case action == "inspect" && r.Method == http.MethodGet:
		view, err := h.store.InspectWebQRLogin(r.Context(), loginID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, webQRLoginInspectResponse{
			LoginID:        view.LoginID,
			State:          view.State,
			BrowserLabel:   view.BrowserLabel,
			ClientIPPrefix: view.ClientIPPrefix,
			ExpiresAt:      view.ExpiresAt,
		})

	case action == "approve" && r.Method == http.MethodPost:
		var body webQRLoginApproveRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if body.UnlockProof != nil {
			if nonce := strings.TrimSpace(body.UnlockProof.Nonce); nonce != "" && nonce != loginID {
				writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof nonce does not match login_id")
				return
			}
			msg := []byte(webQRApproveDomain + "\x00" + loginID + "\x00" + dev.ID + "\x00" + strings.TrimSpace(body.VerificationCode))
			if err := appdevice.VerifyDeviceUnlockSignature(dev.PublicKeyAlg, dev.PublicKeyB64, msg, body.UnlockProof.SigFormat, body.UnlockProof.SignatureB64); err != nil {
				writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof verification failed")
				return
			}
		}
		view, err := h.store.ApproveWebQRLogin(r.Context(), &appdevice.ApproveWebQRLoginRequest{
			LoginID:           loginID,
			ApprovingDeviceID: dev.ID,
			ApprovingOwnerID:  dev.OwnerID,
			VerificationCode:  body.VerificationCode,
		})
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, webQRLoginInspectResponse{
			LoginID:        view.LoginID,
			State:          view.State,
			BrowserLabel:   view.BrowserLabel,
			ClientIPPrefix: view.ClientIPPrefix,
			ExpiresAt:      view.ExpiresAt,
		})

	case action == "reject" && r.Method == http.MethodPost:
		view, err := h.store.RejectWebQRLogin(r.Context(), loginID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, webQRLoginStateResponse{
			LoginID: view.LoginID,
			State:   view.State,
		})

	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "qr login endpoint not found")
	}
}

func (h *Handler) handleWebCLILoginRedeem(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip := remoteAddrIP(r.RemoteAddr)
	if !h.publicLimiter.Allow("webcliredeem:"+ip) || !h.globalPairLimiter.Allow("webcliredeem:global") {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "rate limit exceeded")
		return
	}
	if !h.validateBrowserOrigin(w, r) {
		return
	}
	if h.cliLoginLockout != nil && h.cliLoginLockout.IsLocked(ip) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCode(appdevice.ErrorCodeCLILoginLocked), "too many invalid recovery code attempts")
		return
	}
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return
	}
	var body webCLILoginRedeemRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	res, err := h.store.RedeemWebCLILoginCode(r.Context(), &appdevice.RedeemWebCLILoginRequest{
		Code:       body.Code,
		UserAgent:  r.UserAgent(),
		RemoteAddr: r.RemoteAddr,
	})
	if err != nil {
		if fault.HasCode(err, appdevice.ErrorCodeCLILoginInvalid) || fault.HasCode(err, appdevice.ErrorCodeCLILoginExpired) {
			if h.cliLoginLockout != nil && h.cliLoginLockout.RecordFailure(ip) {
				writeAppError(w, http.StatusTooManyRequests, ErrorCode(appdevice.ErrorCodeCLILoginLocked), "too many invalid recovery code attempts")
				return
			}
		}
		writeFaultError(w, err)
		return
	}
	if h.cliLoginLockout != nil {
		h.cliLoginLockout.Reset(ip)
	}
	h.setWebSessionCookie(w, r, res.CreatedSession.SessionToken)
	writeJSON(w, http.StatusOK, webSessionResponse{
		SessionID:       res.CreatedSession.Session.SessionID,
		DeviceID:        res.Device.ID,
		OwnerID:         res.Device.OwnerID,
		DeviceName:      res.Device.Name,
		Platform:        res.Device.Platform,
		Capabilities:    res.Device.Capabilities,
		CSRFToken:       res.CreatedSession.CSRFToken,
		ExpiresAt:       res.CreatedSession.Session.ExpiresAt,
		PasskeyEnrolled: false,
	})
}

func (h *Handler) passkeyCheckerFunc() func(ctx context.Context, deviceID string) (bool, error) {
	if h.webauthn == nil {
		return nil
	}
	return func(ctx context.Context, deviceID string) (bool, error) {
		creds, err := h.webauthn.ListWebAuthnCredentials(ctx, deviceID)
		if err != nil {
			return false, err
		}
		return len(creds) > 0, nil
	}
}

func (h *Handler) handleWebSessionsRoot(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, authCtx requestAuthContext) {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "web session management is owner-only")
		return
	}
	switch r.Method {
	case http.MethodGet:
		sessions, err := h.store.ListActiveWebSessions(r.Context(), dev.OwnerID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		passkeyCache := make(map[string]bool, len(sessions))
		items := make([]webSessionItemResponse, 0, len(sessions))
		for i := range sessions {
			s := &sessions[i]
			enrolled, cached := passkeyCache[s.DeviceID]
			if !cached {
				enrolled = h.isPasskeyEnrolled(r.Context(), s.DeviceID)
				passkeyCache[s.DeviceID] = enrolled
			}
			items = append(items, webSessionItemResponse{
				SessionID:       s.SessionID,
				DeviceID:        s.DeviceID,
				BrowserLabel:    s.BrowserLabel,
				ClientIPPrefix:  s.ClientIPPrefix,
				LoginMethod:     s.LoginMethod,
				PasskeyEnrolled: enrolled,
				CreatedAt:       s.CreatedAt,
				LastSeenAt:      s.LastSeenAt,
				ExpiresAt:       s.ExpiresAt,
				IsCurrent:       authCtx.viaCookie && authCtx.sessionSHA256 != "" && s.SessionSHA256 == authCtx.sessionSHA256,
			})
		}
		writeJSON(w, http.StatusOK, webSessionsListResponse{Sessions: items})

	case http.MethodDelete:
		keepSHA := ""
		includeCurrent := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_current")), "true")
		if authCtx.viaCookie && !includeCurrent {
			keepSHA = authCtx.sessionSHA256
		}
		revoked, err := h.store.RevokeOtherWebSessions(r.Context(), dev.OwnerID, keepSHA, h.passkeyCheckerFunc())
		if err != nil {
			writeFaultError(w, err)
			return
		}
		ids := make([]string, 0, len(revoked))
		clearedSelf := false
		for i := range revoked {
			ids = append(ids, revoked[i].SessionID)
			if h.wsMgr != nil {
				h.wsMgr.closeWebSession(revoked[i].SessionSHA256)
				if revoked[i].DeviceRevoked {
					h.wsMgr.closeDevice(revoked[i].DeviceID)
				}
			}
			if authCtx.viaCookie && authCtx.sessionSHA256 != "" && revoked[i].SessionSHA256 == authCtx.sessionSHA256 {
				clearedSelf = true
			}
		}
		if clearedSelf {
			h.clearWebSessionCookie(w, r)
		}
		writeJSON(w, http.StatusOK, webSessionsRevokeAllResponse{
			RevokedCount:      len(ids),
			RevokedSessionIDs: ids,
		})

	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "web sessions endpoint not found")
	}
}

func (h *Handler) handleWebSessionsByID(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, authCtx requestAuthContext, sessionID string) {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "web session management is owner-only")
		return
	}
	if r.Method != http.MethodDelete || strings.TrimSpace(sessionID) == "" || strings.Contains(sessionID, "/") {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "web session endpoint not found")
		return
	}
	revoked, err := h.store.RevokeWebSessionByID(r.Context(), dev.OwnerID, sessionID, h.passkeyCheckerFunc())
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if h.wsMgr != nil {
		h.wsMgr.closeWebSession(revoked.SessionSHA256)
		if revoked.DeviceRevoked {
			h.wsMgr.closeDevice(revoked.DeviceID)
		}
	}
	if authCtx.viaCookie && authCtx.sessionSHA256 != "" && revoked.SessionSHA256 == authCtx.sessionSHA256 {
		h.clearWebSessionCookie(w, r)
	}
	writeJSON(w, http.StatusOK, webSessionRevokeResponse{
		Revoked:   true,
		SessionID: revoked.SessionID,
	})
}
