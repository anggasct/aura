package appchannel

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	qrPollRatePerMin            = 120
	webQRApproveDomainV1        = "aura-web-qr-approve-v1"
	webQRApproveDomainV2        = "aura-web-qr-approve-v2"
	webBrowserLoginSigningDomV1 = "aura-web-browser-login-v1"
)

type webQRLoginStartRequest struct {
	Stay bool `json:"stay"`
}

type webQRLoginStartResponse struct {
	LoginID          string    `json:"login_id"`
	PollToken        string    `json:"poll_token"`
	QRURI            string    `json:"qr_uri"`
	VerificationCode string    `json:"verification_code"`
	Stay             bool      `json:"stay"`
	ExpiresAt        time.Time `json:"expires_at"`
	ExpiresInSeconds int64     `json:"expires_in_seconds"`
	ServerTime       time.Time `json:"server_time"`
}

type webQRLoginInspectResponse struct {
	LoginID          string    `json:"login_id"`
	State            string    `json:"state"`
	BrowserLabel     string    `json:"browser_label"`
	WhereKind        string    `json:"where_kind"`
	ClientIPPrefix   string    `json:"client_ip_prefix"`
	Stay             bool      `json:"stay"`
	Choices          []string  `json:"choices"`
	CreatedAt        time.Time `json:"created_at"`
	ExpiresAt        time.Time `json:"expires_at"`
	ExpiresInSeconds int64     `json:"expires_in_seconds"`
	ServerTime       time.Time `json:"server_time"`
}

type webQRLoginApproveRequest struct {
	Choice           string                       `json:"choice,omitempty"`
	VerificationCode string                       `json:"verification_code,omitempty"`
	UnlockProof      *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type webQRLoginStateResponse struct {
	LoginID string `json:"login_id"`
	State   string `json:"state"`
}

type webQRLoginStatusResponse struct {
	LoginID          string              `json:"login_id"`
	State            string              `json:"state"`
	ExpiresAt        time.Time           `json:"expires_at"`
	ExpiresInSeconds int64               `json:"expires_in_seconds"`
	ServerTime       time.Time           `json:"server_time"`
	Session          *webSessionResponse `json:"session,omitempty"`
}

type webCLILoginRedeemRequest struct {
	Code string `json:"code"`
	Stay bool   `json:"stay"`
}

type webCLILoginRedeemResponse struct {
	Kind             string              `json:"kind"`
	Session          *webSessionResponse `json:"session,omitempty"`
	LoginID          string              `json:"login_id,omitempty"`
	PollToken        string              `json:"poll_token,omitempty"`
	VerificationCode string              `json:"verification_code,omitempty"`
	Stay             bool                `json:"stay,omitempty"`
	ExpiresAt        *time.Time          `json:"expires_at,omitempty"`
	ExpiresInSeconds int64               `json:"expires_in_seconds,omitempty"`
	ServerTime       *time.Time          `json:"server_time,omitempty"`
}

type webBrowserLoginChallengeResponse struct {
	Challenge        string                                `json:"challenge"`
	ExpiresAt        time.Time                             `json:"expires_at"`
	ExpiresInSeconds int64                                 `json:"expires_in_seconds"`
	ServerTime       time.Time                             `json:"server_time"`
	WebAuthnOptions  *configcontrol.WebAuthnRequestOptions `json:"webauthn_options,omitempty"`
}

type webBrowserLoginStartRequest struct {
	Challenge   string                       `json:"challenge"`
	UnlockProof *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type webBrowserLoginStartResponse struct {
	CodeID           string    `json:"code_id"`
	Code             string    `json:"code"`
	ExpiresAt        time.Time `json:"expires_at"`
	ExpiresInSeconds int64     `json:"expires_in_seconds"`
	ServerTime       time.Time `json:"server_time"`
}

type webBrowserLoginApproveRequest struct {
	Choice           string `json:"choice,omitempty"`
	VerificationCode string `json:"verification_code,omitempty"`
}

type webSessionItemResponse struct {
	SessionID       string    `json:"session_id"`
	DeviceID        string    `json:"device_id"`
	BrowserLabel    string    `json:"browser_label"`
	ClientIPPrefix  string    `json:"client_ip_prefix"`
	LoginMethod     string    `json:"login_method"`
	Stay            bool      `json:"stay"`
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

func expiresInSeconds(now, expiresAt time.Time) int64 {
	if !now.Before(expiresAt) {
		return 0
	}
	d := expiresAt.Sub(now)
	secs := int64(d / time.Second)
	if d%time.Second > 0 {
		secs++
	}
	if secs < 1 {
		return 1
	}
	return secs
}

func browserLoginSigningMessage(challenge, deviceID, sessionID string) []byte {
	return []byte(webBrowserLoginSigningDomV1 + "\x00" + challenge + "\x00" + deviceID + "\x00" + sessionID)
}

func writeLockoutError(w http.ResponseWriter, lockErr *appdevice.WebLoginLockoutError) {
	retryAfter := max(lockErr.RetryAfterSeconds, 1)
	w.Header().Set("Retry-After", strconv.FormatInt(retryAfter, 10))
	writeJSON(w, http.StatusTooManyRequests, struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		RetryAfterSeconds int64 `json:"retry_after_seconds"`
	}{
		Error: struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{
			Code:    string(lockErr.Code),
			Message: lockErr.Error(),
		},
		RetryAfterSeconds: retryAfter,
	})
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
	netInfo := h.resolveClientNetwork(r)
	if !h.publicLimiter.Allow("webqrstart:"+netInfo.NetworkBucket) || !h.globalPairLimiter.Allow("webqrstart:global") {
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
	var body webQRLoginStartRequest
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
	started, err := h.store.StartWebQRLogin(r.Context(), &appdevice.StartWebQRLoginRequest{
		UserAgent:            r.UserAgent(),
		RemoteAddr:           r.RemoteAddr,
		Stay:                 body.Stay,
		WhereKind:            netInfo.WhereKind,
		ClientNetwork:        netInfo.NetworkBucket,
		ClientIPPrefix:       netInfo.ClientIPPrefix,
		OfficialServicesHost: EffectiveOfficialServicesHost(),
	})
	if err != nil {
		if lockErr, ok := errors.AsType[*appdevice.WebLoginLockoutError](err); ok {
			writeLockoutError(w, lockErr)
			return
		}
		writeFaultError(w, err)
		return
	}
	now := h.nowUTC()
	writeJSON(w, http.StatusOK, webQRLoginStartResponse{
		LoginID:          started.LoginID,
		PollToken:        started.PollToken,
		QRURI:            started.QRURI,
		VerificationCode: started.VerificationCode,
		Stay:             started.Stay,
		ExpiresAt:        started.ExpiresAt,
		ExpiresInSeconds: expiresInSeconds(now, started.ExpiresAt),
		ServerTime:       now,
	})
}

func (h *Handler) handlePublicWebQRLogin(w http.ResponseWriter, r *http.Request, tail string) {
	w.Header().Set("Cache-Control", "no-store")
	loginID, action, ok := strings.Cut(tail, "/")
	if !ok || strings.TrimSpace(loginID) == "" || strings.Contains(action, "/") {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "qr login endpoint not found")
		return
	}
	netInfo := h.resolveClientNetwork(r)
	switch {
	case action == "status" && r.Method == http.MethodGet:
		if !h.qrPollLimiter.Allow("webqrstatus:" + netInfo.NetworkBucket) {
			writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "rate limit exceeded")
			return
		}
		if !h.validateSameOriginGET(w, r) {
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
		now := h.nowUTC()
		resp := webQRLoginStatusResponse{
			LoginID:          res.LoginID,
			State:            res.State,
			ExpiresAt:        res.ExpiresAt,
			ExpiresInSeconds: expiresInSeconds(now, res.ExpiresAt),
			ServerTime:       now,
		}
		if res.State == appdevice.WebQRStateClaimed && res.ClaimedDevice != nil && res.CreatedSession != nil {
			h.setWebSessionCookie(w, r, res.CreatedSession.SessionToken, res.CreatedSession)
			resp.Session = &webSessionResponse{
				SessionID:       res.CreatedSession.Session.SessionID,
				DeviceID:        res.ClaimedDevice.ID,
				OwnerID:         res.ClaimedDevice.OwnerID,
				DeviceName:      res.ClaimedDevice.Name,
				Platform:        res.ClaimedDevice.Platform,
				Capabilities:    res.ClaimedDevice.Capabilities,
				CSRFToken:       res.CreatedSession.CSRFToken,
				Stay:            res.CreatedSession.Session.Stay,
				ExpiresAt:       res.CreatedSession.Session.ExpiresAt,
				PasskeyEnrolled: false,
			}
		}
		writeJSON(w, http.StatusOK, resp)

	case action == "cancel" && r.Method == http.MethodPost:
		if !h.publicLimiter.Allow("webqrcancel:" + netInfo.NetworkBucket) {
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
		now := h.nowUTC()
		writeJSON(w, http.StatusOK, webQRLoginInspectResponse{
			LoginID:          view.LoginID,
			State:            view.State,
			BrowserLabel:     view.BrowserLabel,
			WhereKind:        view.WhereKind,
			ClientIPPrefix:   view.ClientIPPrefix,
			Stay:             view.Stay,
			Choices:          view.Choices,
			CreatedAt:        view.CreatedAt,
			ExpiresAt:        view.ExpiresAt,
			ExpiresInSeconds: expiresInSeconds(now, view.ExpiresAt),
			ServerTime:       now,
		})

	case action == "approve" && r.Method == http.MethodPost:
		var body webQRLoginApproveRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if body.UnlockProof == nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "biometric unlock proof is required")
			return
		}
		choice := cmp.Or(strings.TrimSpace(body.Choice), strings.TrimSpace(body.VerificationCode))
		if choice == "" {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "verification choice is required")
			return
		}
		if strings.TrimSpace(body.UnlockProof.Nonce) != loginID {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof nonce does not match login_id")
			return
		}

		meta, metaErr := h.store.GetWebQRLoginMeta(r.Context(), loginID)
		if metaErr != nil {
			writeFaultError(w, metaErr)
			return
		}
		if meta.TargetSessionID != "" {
			writeAppError(w, http.StatusConflict, ErrorCode(appdevice.ErrorCodeQRLoginNotPending), "qr login challenge is bound to a browser session")
			return
		}

		stayFlag := "0"
		if meta.Stay {
			stayFlag = "1"
		}
		v2Msg := []byte(webQRApproveDomainV2 + "\x00" + loginID + "\x00" + dev.ID + "\x00" + choice + "\x00" + stayFlag)
		verified := false
		if body.UnlockProof.WebAuthn != nil {
			if h.webauthn != nil {
				sum := sha256.Sum256(v2Msg)
				if err := h.webauthn.VerifyApprovalWebAuthn(r.Context(), dev, sum[:], body.UnlockProof.WebAuthn); err == nil {
					verified = true
				}
			}
		} else {
			if err := appdevice.VerifyDeviceUnlockSignature(dev.PublicKeyAlg, dev.PublicKeyB64, v2Msg, body.UnlockProof.SigFormat, body.UnlockProof.SignatureB64); err == nil {
				verified = true
			} else if isLegacyWebSignInV1Client(r) {
				v1Msg := []byte(webQRApproveDomainV1 + "\x00" + loginID + "\x00" + dev.ID + "\x00" + choice)
				if v1Err := appdevice.VerifyDeviceUnlockSignature(dev.PublicKeyAlg, dev.PublicKeyB64, v1Msg, body.UnlockProof.SigFormat, body.UnlockProof.SignatureB64); v1Err == nil {
					verified = true
				}
			}
		}
		if !verified {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof verification failed")
			return
		}

		view, err := h.store.ApproveWebQRLogin(r.Context(), &appdevice.ApproveWebQRLoginRequest{
			LoginID:           loginID,
			ApprovingDeviceID: dev.ID,
			ApprovingOwnerID:  dev.OwnerID,
			VerificationCode:  choice,
		})
		if err != nil {
			if wrongErr, ok := errors.AsType[*appdevice.WebQRWrongChoiceError](err); ok && wrongErr.Lockout.BecameLocked {
				h.notifySecurityAlert(r.Context(), &SecurityAlert{
					Kind:           "web_login_lockout",
					OwnerID:        wrongErr.OwnerID,
					BrowserLabel:   wrongErr.BrowserLabel,
					WhereKind:      wrongErr.WhereKind,
					ClientIPPrefix: wrongErr.ClientIPPrefix,
					OccurredAt:     wrongErr.OccurredAt,
				})
			}
			writeFaultError(w, err)
			return
		}
		now := h.nowUTC()
		writeJSON(w, http.StatusOK, webQRLoginInspectResponse{
			LoginID:          view.LoginID,
			State:            view.State,
			BrowserLabel:     view.BrowserLabel,
			WhereKind:        view.WhereKind,
			ClientIPPrefix:   view.ClientIPPrefix,
			Stay:             view.Stay,
			Choices:          view.Choices,
			CreatedAt:        view.CreatedAt,
			ExpiresAt:        view.ExpiresAt,
			ExpiresInSeconds: expiresInSeconds(now, view.ExpiresAt),
			ServerTime:       now,
		})

	case action == "reject" && r.Method == http.MethodPost:
		view, err := h.store.RejectWebQRLogin(r.Context(), loginID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		if view.Lockout.BecameLocked {
			h.notifySecurityAlert(r.Context(), &SecurityAlert{
				Kind:           "web_login_lockout",
				OwnerID:        dev.OwnerID,
				BrowserLabel:   view.BrowserLabel,
				WhereKind:      view.WhereKind,
				ClientIPPrefix: view.ClientIPPrefix,
				OccurredAt:     h.nowUTC(),
			})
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
	netInfo := h.resolveClientNetwork(r)
	if !h.publicLimiter.Allow("webcliredeem:"+netInfo.NetworkBucket) || !h.globalPairLimiter.Allow("webcliredeem:global") {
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
	var body webCLILoginRedeemRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	res, err := h.store.RedeemWebCLILoginCode(r.Context(), &appdevice.RedeemWebCLILoginRequest{
		Code:           body.Code,
		UserAgent:      r.UserAgent(),
		RemoteAddr:     r.RemoteAddr,
		Stay:           body.Stay,
		WhereKind:      netInfo.WhereKind,
		ClientNetwork:  netInfo.NetworkBucket,
		ClientIPPrefix: netInfo.ClientIPPrefix,
	})
	if err != nil {
		if lockErr, ok := errors.AsType[*appdevice.WebLoginLockoutError](err); ok {
			writeLockoutError(w, lockErr)
			return
		}
		writeFaultError(w, err)
		return
	}

	if res.Kind == appdevice.WebCLICodeKindBrowser && res.BrowserPending != nil {
		pending := res.BrowserPending
		now := h.nowUTC()
		expiresIn := expiresInSeconds(now, pending.ExpiresAt)
		if h.wsMgr != nil {
			payloadRaw, jsonErr := json.Marshal(struct {
				LoginID          string    `json:"login_id"`
				BrowserLabel     string    `json:"browser_label"`
				WhereKind        string    `json:"where_kind"`
				ClientIPPrefix   string    `json:"client_ip_prefix"`
				Stay             bool      `json:"stay"`
				Choices          []string  `json:"choices"`
				ExpiresAt        time.Time `json:"expires_at"`
				ExpiresInSeconds int64     `json:"expires_in_seconds"`
				ServerTime       time.Time `json:"server_time"`
			}{
				LoginID:          pending.LoginID,
				BrowserLabel:     pending.BrowserLabel,
				WhereKind:        pending.WhereKind,
				ClientIPPrefix:   pending.ClientIPPrefix,
				Stay:             pending.Stay,
				Choices:          pending.Choices,
				ExpiresAt:        pending.ExpiresAt,
				ExpiresInSeconds: expiresIn,
				ServerTime:       now,
			})
			if jsonErr == nil {
				epoch := ""
				if h.hub != nil {
					epoch = h.hub.Epoch()
				}
				h.wsMgr.sendToWebSession(r.Context(), pending.TargetSessionID, &turn.HubFrame{
					HubEpoch: epoch,
					Stream:   turn.HubStreamSystem,
					Type:     "web.browser_login.pending",
					Payload:  payloadRaw,
				})
			}
		}
		expAt := pending.ExpiresAt
		writeJSON(w, http.StatusAccepted, webCLILoginRedeemResponse{
			Kind:             "browser_pending",
			LoginID:          pending.LoginID,
			PollToken:        pending.PollToken,
			VerificationCode: pending.VerifyCode,
			Stay:             pending.Stay,
			ExpiresAt:        &expAt,
			ExpiresInSeconds: expiresIn,
			ServerTime:       &now,
		})
		return
	}

	h.setWebSessionCookie(w, r, res.CreatedSession.SessionToken, res.CreatedSession)
	writeJSON(w, http.StatusOK, webCLILoginRedeemResponse{
		Kind: "cli_session",
		Session: &webSessionResponse{
			SessionID:       res.CreatedSession.Session.SessionID,
			DeviceID:        res.Device.ID,
			OwnerID:         res.Device.OwnerID,
			DeviceName:      res.Device.Name,
			Platform:        res.Device.Platform,
			Capabilities:    res.Device.Capabilities,
			CSRFToken:       res.CreatedSession.CSRFToken,
			Stay:            res.CreatedSession.Session.Stay,
			ExpiresAt:       res.CreatedSession.Session.ExpiresAt,
			PasskeyEnrolled: false,
		},
	})
}

func (h *Handler) handleWebBrowserLoginChallenge(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, authCtx requestAuthContext) {
	sessionID := authCtx.webSessionID()
	if !authCtx.viaCookie || sessionID == "" {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "cookie-authenticated web session is required")
		return
	}
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "browser login challenge is owner-only")
		return
	}
	if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
		return
	}
	if !h.isPasskeyEnrolled(r.Context(), dev.ID) {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "enroll fingerprint authentication on this browser or approve with your phone")
		return
	}
	ch, err := h.store.IssueWebBrowserLoginChallenge(r.Context(), dev.ID, sessionID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	now := h.nowUTC()
	msg := browserLoginSigningMessage(ch.ChallengeB64, dev.ID, sessionID)
	opts := h.buildUnlockWebAuthnOptions(r.Context(), dev, msg)
	writeJSON(w, http.StatusOK, webBrowserLoginChallengeResponse{
		Challenge:        ch.ChallengeB64,
		ExpiresAt:        ch.ExpiresAt,
		ExpiresInSeconds: expiresInSeconds(now, ch.ExpiresAt),
		ServerTime:       now,
		WebAuthnOptions:  opts,
	})
}

func (h *Handler) handleWebBrowserLoginStart(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, authCtx requestAuthContext) {
	sessionID := authCtx.webSessionID()
	if !authCtx.viaCookie || sessionID == "" {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "cookie-authenticated web session is required")
		return
	}
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "browser login start is owner-only")
		return
	}
	if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
		return
	}
	var body webBrowserLoginStartRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if body.UnlockProof == nil {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "fingerprint unlock proof is required")
		return
	}
	challenge := strings.TrimSpace(body.Challenge)
	if challenge == "" || body.UnlockProof.WebAuthn == nil || strings.TrimSpace(body.UnlockProof.Nonce) != challenge {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "invalid browser login unlock proof")
		return
	}
	if h.webauthn == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "webauthn service is unavailable")
		return
	}
	if err := h.store.ConsumeWebBrowserLoginChallenge(r.Context(), challenge, dev.ID, sessionID); err != nil {
		writeFaultError(w, err)
		return
	}
	msg := browserLoginSigningMessage(challenge, dev.ID, sessionID)
	sum := sha256.Sum256(msg)
	if err := h.webauthn.VerifyApprovalWebAuthn(r.Context(), dev, sum[:], body.UnlockProof.WebAuthn); err != nil {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "webauthn unlock proof verification failed")
		return
	}
	code, rec, err := h.store.CreateWebBrowserLoginCode(r.Context(), dev.OwnerID, dev.ID, sessionID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	now := h.nowUTC()
	writeJSON(w, http.StatusOK, webBrowserLoginStartResponse{
		CodeID:           rec.CodeID,
		Code:             code,
		ExpiresAt:        rec.ExpiresAt,
		ExpiresInSeconds: expiresInSeconds(now, rec.ExpiresAt),
		ServerTime:       now,
	})
}

func (h *Handler) handleWebBrowserLoginAction(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, authCtx requestAuthContext, tail string) {
	sessionID := authCtx.webSessionID()
	if !authCtx.viaCookie || sessionID == "" {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "cookie-authenticated web session is required")
		return
	}
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "browser login approval is owner-only")
		return
	}
	loginID, action, ok := strings.Cut(tail, "/")
	if !ok || strings.TrimSpace(loginID) == "" || strings.Contains(action, "/") {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "browser login endpoint not found")
		return
	}
	switch {
	case action == "approve" && r.Method == http.MethodPost:
		var body webBrowserLoginApproveRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		choice := cmp.Or(strings.TrimSpace(body.Choice), strings.TrimSpace(body.VerificationCode))
		if choice == "" {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "verification choice is required")
			return
		}
		view, err := h.store.ApproveWebBrowserLogin(r.Context(), loginID, dev.OwnerID, dev.ID, sessionID, choice)
		if err != nil {
			if wrongErr, ok := errors.AsType[*appdevice.WebQRWrongChoiceError](err); ok && wrongErr.Lockout.BecameLocked {
				h.notifySecurityAlert(r.Context(), &SecurityAlert{
					Kind:           "web_login_lockout",
					OwnerID:        wrongErr.OwnerID,
					BrowserLabel:   wrongErr.BrowserLabel,
					WhereKind:      wrongErr.WhereKind,
					ClientIPPrefix: wrongErr.ClientIPPrefix,
					OccurredAt:     wrongErr.OccurredAt,
				})
			}
			writeFaultError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, webQRLoginStateResponse{
			LoginID: view.LoginID,
			State:   view.State,
		})

	case action == "reject" && r.Method == http.MethodPost:
		view, err := h.store.RejectWebBrowserLogin(r.Context(), loginID, dev.ID, sessionID)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		if view.Lockout.BecameLocked {
			h.notifySecurityAlert(r.Context(), &SecurityAlert{
				Kind:           "web_login_lockout",
				OwnerID:        dev.OwnerID,
				BrowserLabel:   view.BrowserLabel,
				WhereKind:      view.WhereKind,
				ClientIPPrefix: view.ClientIPPrefix,
				OccurredAt:     h.nowUTC(),
			})
		}
		writeJSON(w, http.StatusOK, webQRLoginStateResponse{
			LoginID: view.LoginID,
			State:   view.State,
		})

	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "browser login endpoint not found")
	}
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
				Stay:            s.Stay,
				PasskeyEnrolled: enrolled,
				CreatedAt:       s.CreatedAt,
				LastSeenAt:      s.LastSeenAt,
				ExpiresAt:       s.ExpiresAt,
				IsCurrent:       authCtx.viaCookie && authCtx.webSessionSHA256() != "" && s.SessionSHA256 == authCtx.webSessionSHA256(),
			})
		}
		writeJSON(w, http.StatusOK, webSessionsListResponse{Sessions: items})

	case http.MethodDelete:
		keepSHA := ""
		includeCurrent := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_current")), "true")
		if authCtx.viaCookie && !includeCurrent {
			keepSHA = authCtx.webSessionSHA256()
		}
		actorLabel := h.actorDeviceLabel(dev, authCtx)
		revoked, err := h.store.RevokeOtherWebSessionsWithActor(r.Context(), dev.OwnerID, keepSHA, actorLabel, h.passkeyCheckerFunc())
		if err != nil {
			writeFaultError(w, err)
			return
		}
		ids := make([]string, 0, len(revoked))
		clearedSelf := false
		for i := range revoked {
			ids = append(ids, revoked[i].SessionID)
			if h.wsMgr != nil {
				h.wsMgr.closeWebSessionWithNotice(r.Context(), revoked[i].SessionSHA256, revoked[i].ByDeviceLabel, revoked[i].RevokedAt)
				if revoked[i].DeviceRevoked {
					h.wsMgr.closeDeviceWithNotice(r.Context(), revoked[i].DeviceID, revoked[i].ByDeviceLabel, revoked[i].RevokedAt)
				}
			}
			if authCtx.viaCookie && authCtx.webSessionSHA256() != "" && revoked[i].SessionSHA256 == authCtx.webSessionSHA256() {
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
	actorLabel := h.actorDeviceLabel(dev, authCtx)
	revoked, err := h.store.RevokeWebSessionByIDWithActor(r.Context(), dev.OwnerID, sessionID, actorLabel, h.passkeyCheckerFunc())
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
	if authCtx.viaCookie && authCtx.webSessionSHA256() != "" && revoked.SessionSHA256 == authCtx.webSessionSHA256() {
		h.clearWebSessionCookie(w, r)
	}
	writeJSON(w, http.StatusOK, webSessionRevokeResponse{
		Revoked:   true,
		SessionID: revoked.SessionID,
	})
}
