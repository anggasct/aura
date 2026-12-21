package appdevice

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	WebQRLoginTTL               = 3 * time.Minute
	WebQRLoginMaxFailedAttempts = 3
	WebCLILoginTTL              = 2 * time.Minute

	WebLoginMethodPasskey = "passkey"
	WebLoginMethodQR      = "qr"
	WebLoginMethodCLI     = "cli"
	WebLoginMethodPair    = "pair"

	WebQRStatePending   = "pending"
	WebQRStateApproved  = "approved"
	WebQRStateClaimed   = "claimed"
	WebQRStateRejected  = "rejected"
	WebQRStateCancelled = "cancelled"
	WebQRStateExpired   = "expired"
)

type StartWebQRLoginRequest struct {
	UserAgent  string
	RemoteAddr string
}

type StartedWebQRLogin struct {
	LoginID          string    `json:"login_id"`
	PollToken        string    `json:"poll_token"`
	QRURI            string    `json:"qr_uri"`
	VerificationCode string    `json:"verification_code"`
	BrowserLabel     string    `json:"browser_label"`
	ClientIPPrefix   string    `json:"client_ip_prefix"`
	ExpiresAt        time.Time `json:"expires_at"`
}

type WebQRLoginView struct {
	LoginID        string    `json:"login_id"`
	State          string    `json:"state"`
	BrowserLabel   string    `json:"browser_label"`
	ClientIPPrefix string    `json:"client_ip_prefix"`
	ExpiresAt      time.Time `json:"expires_at"`
}

type ApproveWebQRLoginRequest struct {
	LoginID           string
	ApprovingDeviceID string
	ApprovingOwnerID  string
	VerificationCode  string
}

type ClaimWebQRLoginRequest struct {
	LoginID    string
	PollToken  string
	UserAgent  string
	RemoteAddr string
}

type WebQRLoginStatusResult struct {
	LoginID        string
	State          string
	ExpiresAt      time.Time
	ClaimedDevice  *Device
	CreatedSession *CreatedWebSession
}

type WebCLILoginCode struct {
	CodeID    string    `json:"code_id"`
	OwnerID   string    `json:"owner_id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type RedeemWebCLILoginRequest struct {
	Code       string
	UserAgent  string
	RemoteAddr string
}

type RedeemedWebCLILogin struct {
	Device         *Device
	CreatedSession *CreatedWebSession
}

func DefaultWebCapabilities() []string {
	return []string{
		CapabilityApprovals,
		CapabilityCanvas,
		CapabilityChat,
		CapabilityConfigAdmin,
		CapabilityVoice,
	}
}

func normalizeWebLoginMethod(raw string) (string, error) {
	method := strings.ToLower(strings.TrimSpace(raw))
	if method == "" {
		return WebLoginMethodPair, nil
	}
	switch method {
	case WebLoginMethodPasskey, WebLoginMethodQR, WebLoginMethodCLI, WebLoginMethodPair:
		return method, nil
	default:
		return "", invalidArg("unsupported web login method")
	}
}

func sanitizeBrowserLabel(raw string) string {
	var b strings.Builder
	b.Grow(min(len(raw), MaxDeviceNameRunes))
	runes := 0
	for _, r := range strings.TrimSpace(raw) {
		if r == 0 || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		runes++
		if runes >= MaxDeviceNameRunes {
			break
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "Web Browser"
	}
	return out
}

func FormatBrowserLabel(userAgent string) string {
	ua := strings.TrimSpace(userAgent)
	if ua == "" {
		return "Web Browser"
	}
	lower := strings.ToLower(ua)

	browser := "Web Browser"
	switch {
	case strings.Contains(lower, "edg/") || strings.Contains(lower, "edge/"):
		browser = "Edge"
	case strings.Contains(lower, "opr/") || strings.Contains(lower, "opera"):
		browser = "Opera"
	case strings.Contains(lower, "vivaldi"):
		browser = "Vivaldi"
	case strings.Contains(lower, "firefox/") || strings.Contains(lower, "fxios/"):
		browser = "Firefox"
	case strings.Contains(lower, "chrome/") || strings.Contains(lower, "crios/"):
		browser = "Chrome"
	case strings.Contains(lower, "safari/") && !strings.Contains(lower, "chrome"):
		browser = "Safari"
	}

	osName := ""
	switch {
	case strings.Contains(lower, "iphone") || strings.Contains(lower, "ipad") || strings.Contains(lower, "ios"):
		osName = "iOS"
	case strings.Contains(lower, "android"):
		osName = "Android"
	case strings.Contains(lower, "cros"):
		osName = "ChromeOS"
	case strings.Contains(lower, "windows"):
		osName = "Windows"
	case strings.Contains(lower, "macintosh") || strings.Contains(lower, "mac os x"):
		osName = "macOS"
	case strings.Contains(lower, "linux"):
		osName = "Linux"
	}

	if osName == "" {
		return sanitizeBrowserLabel(browser)
	}
	return sanitizeBrowserLabel(browser + " on " + osName)
}

func MaskClientIPPrefix(remoteAddr string) string {
	trimmed := strings.TrimSpace(remoteAddr)
	if trimmed == "" {
		return ""
	}
	host := trimmed
	if h, _, err := net.SplitHostPort(trimmed); err == nil && h != "" {
		host = h
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	if zoneIdx := strings.IndexByte(host, '%'); zoneIdx > 0 {
		host = host[:zoneIdx]
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return ""
	}
	if ip.IsLoopback() {
		return "loopback"
	}
	if ip4 := ip.To4(); ip4 != nil {
		return ip4.Mask(net.CIDRMask(24, 32)).String() + "/24"
	}
	return ip.Mask(net.CIDRMask(48, 128)).String() + "/48"
}

func randomVerificationCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return "", fmt.Errorf("generate verification code: %w", err)
	}
	return fmt.Sprintf("%04d", n.Int64()), nil
}

func generateEphemeralWebPublicKey() (string, error) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", fmt.Errorf("generate ephemeral web device key: %w", err)
	}
	return base64.StdEncoding.EncodeToString(pub), nil
}

func normalizeWebCLICode(raw string) (string, bool) {
	cleaned := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), "-", ""))
	if len(cleaned) != 16 {
		return "", false
	}
	for i := range len(cleaned) {
		ch := cleaned[i]
		isLower := ch >= 'a' && ch <= 'z'
		isDigit := ch >= '2' && ch <= '7'
		if !isLower && !isDigit {
			return "", false
		}
	}
	return cleaned, true
}

func (s *Store) StartWebQRLogin(ctx context.Context, req *StartWebQRLoginRequest) (*StartedWebQRLogin, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	var userAgent, remoteAddr string
	if req != nil {
		userAgent = strings.TrimSpace(req.UserAgent)
		remoteAddr = strings.TrimSpace(req.RemoteAddr)
	}
	loginSuffix, err := randomBase32Lower(26)
	if err != nil {
		return nil, err
	}
	loginID := "wqr_" + loginSuffix
	pollSuffix, err := randomBase32Lower(52)
	if err != nil {
		return nil, err
	}
	pollToken := "qrpoll_" + pollSuffix
	code, err := randomVerificationCode()
	if err != nil {
		return nil, err
	}

	browserLabel := FormatBrowserLabel(userAgent)
	uaSHA := ""
	if userAgent != "" {
		uaSHA = sha256Hex(userAgent)
	}
	ipPrefix := MaskClientIPPrefix(remoteAddr)

	now := s.nowUTC()
	expiresAt := now.Add(WebQRLoginTTL)
	nowStr := formatUTCNano(now)
	expStr := formatUTCNano(expiresAt)

	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO app_web_qr_login (
			login_id, poll_token_sha256, verification_code, failed_attempts,
			browser_label, user_agent_sha256, client_ip_prefix,
			state, approved_by_device_id, approved_owner_id, issued_device_id,
			created_at, expires_at, decided_at, claimed_at
		) VALUES (?, ?, ?, 0, ?, ?, ?, 'pending', '', '', '', ?, ?, '', '')`,
		loginID, sha256Hex(pollToken), code,
		browserLabel, uaSHA, ipPrefix,
		nowStr, expStr,
	); err != nil {
		return nil, fmt.Errorf("insert web qr login: %w", err)
	}

	q := url.Values{}
	q.Set("id", loginID)
	if s.identity != nil {
		if fp := strings.TrimSpace(s.identity.Fingerprint()); fp != "" {
			q.Set("fp", fp)
		}
	}
	qrURI := "aura://web-login?" + q.Encode()

	return &StartedWebQRLogin{
		LoginID:          loginID,
		PollToken:        pollToken,
		QRURI:            qrURI,
		VerificationCode: code,
		BrowserLabel:     browserLabel,
		ClientIPPrefix:   ipPrefix,
		ExpiresAt:        expiresAt,
	}, nil
}

func (s *Store) InspectWebQRLogin(ctx context.Context, loginID string) (*WebQRLoginView, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	loginID = strings.TrimSpace(loginID)
	if loginID == "" {
		return nil, invalidArg("login_id is required")
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)

	var out *WebQRLoginView
	var outcomeErr error
	txErr := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var state, browserLabel, ipPrefix, expRaw string
		err := conn.QueryRowContext(txCtx, `
			SELECT state, browser_label, client_ip_prefix, expires_at
			FROM app_web_qr_login
			WHERE login_id = ?`, loginID).Scan(&state, &browserLabel, &ipPrefix, &expRaw)
		if errors.Is(err, sql.ErrNoRows) {
			outcomeErr = fault.New(ErrorCodeNotFound, "qr login challenge not found")
			return nil
		}
		if err != nil {
			return fmt.Errorf("read web qr login: %w", err)
		}
		expiresAt, parseErr := time.Parse(time.RFC3339Nano, expRaw)
		if parseErr != nil {
			return fmt.Errorf("parse web qr login expires_at: %w", parseErr)
		}
		if state == WebQRStatePending && !now.Before(expiresAt) {
			if _, execErr := conn.ExecContext(txCtx, `
				UPDATE app_web_qr_login
				SET state = 'expired', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
				WHERE login_id = ? AND state = 'pending'`, nowStr, loginID); execErr != nil {
				return fmt.Errorf("expire web qr login: %w", execErr)
			}
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "qr login challenge has expired")
			return nil
		}
		if state != WebQRStatePending {
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "qr login challenge is no longer pending")
			return nil
		}
		out = &WebQRLoginView{
			LoginID:        loginID,
			State:          state,
			BrowserLabel:   browserLabel,
			ClientIPPrefix: ipPrefix,
			ExpiresAt:      expiresAt,
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	if outcomeErr != nil {
		return nil, outcomeErr
	}
	return out, nil
}

func (s *Store) ApproveWebQRLogin(ctx context.Context, req *ApproveWebQRLoginRequest) (*WebQRLoginView, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	if req == nil {
		return nil, invalidArg("approve web qr login request is required")
	}
	loginID := strings.TrimSpace(req.LoginID)
	approvingDeviceID := strings.ToLower(strings.TrimSpace(req.ApprovingDeviceID))
	approvingOwnerID := strings.TrimSpace(req.ApprovingOwnerID)
	code := strings.TrimSpace(req.VerificationCode)
	if loginID == "" || approvingDeviceID == "" || approvingOwnerID == "" {
		return nil, invalidArg("login_id, approving_device_id, and approving_owner_id are required")
	}

	now := s.nowUTC()
	nowStr := formatUTCNano(now)

	var out *WebQRLoginView
	var outcomeErr error
	txErr := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var state, storedCode, browserLabel, ipPrefix, expRaw string
		err := conn.QueryRowContext(txCtx, `
			SELECT state, verification_code, browser_label, client_ip_prefix, expires_at
			FROM app_web_qr_login
			WHERE login_id = ?`, loginID).Scan(&state, &storedCode, &browserLabel, &ipPrefix, &expRaw)
		if errors.Is(err, sql.ErrNoRows) {
			outcomeErr = fault.New(ErrorCodeNotFound, "qr login challenge not found")
			return nil
		}
		if err != nil {
			return fmt.Errorf("read web qr login for approval: %w", err)
		}
		expiresAt, parseErr := time.Parse(time.RFC3339Nano, expRaw)
		if parseErr != nil {
			return fmt.Errorf("parse web qr login expires_at: %w", parseErr)
		}
		if state == WebQRStatePending && !now.Before(expiresAt) {
			if _, execErr := conn.ExecContext(txCtx, `
				UPDATE app_web_qr_login
				SET state = 'expired', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
				WHERE login_id = ? AND state = 'pending'`, nowStr, loginID); execErr != nil {
				return fmt.Errorf("expire web qr login: %w", execErr)
			}
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "qr login challenge has expired")
			return nil
		}
		if state != WebQRStatePending {
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "qr login challenge is no longer pending")
			return nil
		}

		matched := len(code) == len(storedCode) && subtle.ConstantTimeCompare([]byte(code), []byte(storedCode)) == 1
		if !matched {
			var updatedFails int
			if scanErr := conn.QueryRowContext(txCtx, `
				UPDATE app_web_qr_login
				SET failed_attempts = failed_attempts + 1,
				    state = CASE WHEN failed_attempts + 1 >= ? THEN 'cancelled' ELSE state END,
				    decided_at = CASE WHEN failed_attempts + 1 >= ? THEN ? ELSE decided_at END
				WHERE login_id = ? AND state = 'pending'
				RETURNING failed_attempts`,
				WebQRLoginMaxFailedAttempts, WebQRLoginMaxFailedAttempts, nowStr, loginID,
			).Scan(&updatedFails); scanErr != nil {
				return fault.New(ErrorCodeQRLoginNotPending, "qr login challenge is no longer pending")
			}
			if updatedFails >= WebQRLoginMaxFailedAttempts {
				outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "qr login cancelled after too many invalid verification codes")
				return nil
			}
			outcomeErr = fault.New(ErrorCodeQRLoginCodeMismatch, "verification code does not match")
			return nil
		}

		res, execErr := conn.ExecContext(txCtx, `
			UPDATE app_web_qr_login
			SET state = 'approved',
			    approved_by_device_id = ?,
			    approved_owner_id = ?,
			    decided_at = ?
			WHERE login_id = ? AND state = 'pending' AND expires_at > ?`,
			approvingDeviceID, approvingOwnerID, nowStr, loginID, nowStr,
		)
		if execErr != nil {
			return fmt.Errorf("approve web qr login: %w", execErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return fmt.Errorf("approve web qr login rows affected: %w", affErr)
		}
		if affected != 1 {
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "qr login challenge is no longer pending")
			return nil
		}
		out = &WebQRLoginView{
			LoginID:        loginID,
			State:          WebQRStateApproved,
			BrowserLabel:   browserLabel,
			ClientIPPrefix: ipPrefix,
			ExpiresAt:      expiresAt,
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	if outcomeErr != nil {
		return nil, outcomeErr
	}
	return out, nil
}

func (s *Store) RejectWebQRLogin(ctx context.Context, loginID string) (*WebQRLoginView, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	loginID = strings.TrimSpace(loginID)
	if loginID == "" {
		return nil, invalidArg("login_id is required")
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)

	var out *WebQRLoginView
	var outcomeErr error
	txErr := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var state, browserLabel, ipPrefix, expRaw string
		err := conn.QueryRowContext(txCtx, `
			SELECT state, browser_label, client_ip_prefix, expires_at
			FROM app_web_qr_login
			WHERE login_id = ?`, loginID).Scan(&state, &browserLabel, &ipPrefix, &expRaw)
		if errors.Is(err, sql.ErrNoRows) {
			outcomeErr = fault.New(ErrorCodeNotFound, "qr login challenge not found")
			return nil
		}
		if err != nil {
			return fmt.Errorf("read web qr login for reject: %w", err)
		}
		expiresAt, parseErr := time.Parse(time.RFC3339Nano, expRaw)
		if parseErr != nil {
			return fmt.Errorf("parse web qr login expires_at: %w", parseErr)
		}
		if state == WebQRStatePending && !now.Before(expiresAt) {
			if _, execErr := conn.ExecContext(txCtx, `
				UPDATE app_web_qr_login
				SET state = 'expired', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
				WHERE login_id = ? AND state = 'pending'`, nowStr, loginID); execErr != nil {
				return fmt.Errorf("expire web qr login: %w", execErr)
			}
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "qr login challenge has expired")
			return nil
		}
		if state != WebQRStatePending {
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "qr login challenge is no longer pending")
			return nil
		}
		res, execErr := conn.ExecContext(txCtx, `
			UPDATE app_web_qr_login
			SET state = 'rejected', decided_at = ?
			WHERE login_id = ? AND state = 'pending' AND expires_at > ?`,
			nowStr, loginID, nowStr,
		)
		if execErr != nil {
			return fmt.Errorf("reject web qr login: %w", execErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return fmt.Errorf("reject web qr login rows affected: %w", affErr)
		}
		if affected != 1 {
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "qr login challenge is no longer pending")
			return nil
		}
		out = &WebQRLoginView{
			LoginID:        loginID,
			State:          WebQRStateRejected,
			BrowserLabel:   browserLabel,
			ClientIPPrefix: ipPrefix,
			ExpiresAt:      expiresAt,
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	if outcomeErr != nil {
		return nil, outcomeErr
	}
	return out, nil
}

func (s *Store) CancelWebQRLogin(ctx context.Context, loginID, pollToken string) (*WebQRLoginView, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	loginID = strings.TrimSpace(loginID)
	pollToken = strings.TrimSpace(pollToken)
	if loginID == "" || pollToken == "" {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "poll token is required")
	}
	pollHash := sha256Hex(pollToken)
	now := s.nowUTC()
	nowStr := formatUTCNano(now)

	var out *WebQRLoginView
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var storedHash, state, browserLabel, ipPrefix, expRaw string
		err := conn.QueryRowContext(txCtx, `
			SELECT poll_token_sha256, state, browser_label, client_ip_prefix, expires_at
			FROM app_web_qr_login
			WHERE login_id = ?`, loginID).Scan(&storedHash, &state, &browserLabel, &ipPrefix, &expRaw)
		if errors.Is(err, sql.ErrNoRows) {
			return fault.New(ErrorCodeNotFound, "qr login challenge not found")
		}
		if err != nil {
			return fmt.Errorf("read web qr login for cancel: %w", err)
		}
		if !constantTimeHexEqual(storedHash, pollHash) {
			return fault.New(ErrorCodeDeviceUnauthorized, "invalid poll token")
		}
		expiresAt, parseErr := time.Parse(time.RFC3339Nano, expRaw)
		if parseErr != nil {
			return fmt.Errorf("parse web qr login expires_at: %w", parseErr)
		}
		switch state {
		case WebQRStatePending, WebQRStateApproved:
			if _, execErr := conn.ExecContext(txCtx, `
				UPDATE app_web_qr_login
				SET state = 'cancelled', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
				WHERE login_id = ? AND poll_token_sha256 = ? AND state IN ('pending', 'approved')`,
				nowStr, loginID, storedHash,
			); execErr != nil {
				return fmt.Errorf("cancel web qr login: %w", execErr)
			}
			out = &WebQRLoginView{
				LoginID:        loginID,
				State:          WebQRStateCancelled,
				BrowserLabel:   browserLabel,
				ClientIPPrefix: ipPrefix,
				ExpiresAt:      expiresAt,
			}
			return nil
		case WebQRStateCancelled, WebQRStateExpired, WebQRStateRejected:
			out = &WebQRLoginView{
				LoginID:        loginID,
				State:          WebQRStateCancelled,
				BrowserLabel:   browserLabel,
				ClientIPPrefix: ipPrefix,
				ExpiresAt:      expiresAt,
			}
			return nil
		case WebQRStateClaimed:
			return fault.New(ErrorCodeQRLoginAlreadyClaimed, "qr login challenge was already claimed")
		default:
			return fault.New(ErrorCodeInvalidArgument, "unknown qr login state")
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) PollOrClaimWebQRLogin(ctx context.Context, req *ClaimWebQRLoginRequest) (*WebQRLoginStatusResult, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	if req == nil {
		return nil, invalidArg("claim web qr login request is required")
	}
	loginID := strings.TrimSpace(req.LoginID)
	pollToken := strings.TrimSpace(req.PollToken)
	if loginID == "" || pollToken == "" {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "poll token is required")
	}
	pollHash := sha256Hex(pollToken)
	now := s.nowUTC()
	nowStr := formatUTCNano(now)

	var out *WebQRLoginStatusResult
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var storedHash, state, browserLabel, uaSHA, ipPrefix, ownerID, expRaw string
		err := conn.QueryRowContext(txCtx, `
			SELECT poll_token_sha256, state, browser_label, user_agent_sha256, client_ip_prefix, approved_owner_id, expires_at
			FROM app_web_qr_login
			WHERE login_id = ?`, loginID).Scan(&storedHash, &state, &browserLabel, &uaSHA, &ipPrefix, &ownerID, &expRaw)
		if errors.Is(err, sql.ErrNoRows) {
			return fault.New(ErrorCodeNotFound, "qr login challenge not found")
		}
		if err != nil {
			return fmt.Errorf("read web qr login status: %w", err)
		}
		if !constantTimeHexEqual(storedHash, pollHash) {
			return fault.New(ErrorCodeDeviceUnauthorized, "invalid poll token")
		}
		expiresAt, parseErr := time.Parse(time.RFC3339Nano, expRaw)
		if parseErr != nil {
			return fmt.Errorf("parse web qr login expires_at: %w", parseErr)
		}

		switch state {
		case WebQRStatePending:
			if !now.Before(expiresAt) {
				if _, execErr := conn.ExecContext(txCtx, `
					UPDATE app_web_qr_login
					SET state = 'expired', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
					WHERE login_id = ? AND state = 'pending'`, nowStr, loginID); execErr != nil {
					return fmt.Errorf("expire pending web qr login: %w", execErr)
				}
				out = &WebQRLoginStatusResult{LoginID: loginID, State: WebQRStateExpired, ExpiresAt: expiresAt}
				return nil
			}
			out = &WebQRLoginStatusResult{LoginID: loginID, State: WebQRStatePending, ExpiresAt: expiresAt}
			return nil
		case WebQRStateExpired, WebQRStateCancelled, WebQRStateRejected:
			out = &WebQRLoginStatusResult{LoginID: loginID, State: state, ExpiresAt: expiresAt}
			return nil
		case WebQRStateClaimed:
			return fault.New(ErrorCodeQRLoginAlreadyClaimed, "qr login challenge was already claimed")
		case WebQRStateApproved:
			if !now.Before(expiresAt) {
				if _, execErr := conn.ExecContext(txCtx, `
					UPDATE app_web_qr_login
					SET state = 'expired', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
					WHERE login_id = ? AND state = 'approved'`, nowStr, loginID); execErr != nil {
					return fmt.Errorf("expire approved web qr login: %w", execErr)
				}
				out = &WebQRLoginStatusResult{LoginID: loginID, State: WebQRStateExpired, ExpiresAt: expiresAt}
				return nil
			}
			if strings.TrimSpace(ownerID) == "" {
				return fault.New(ErrorCodeQRLoginNotPending, "qr login approval owner is missing")
			}
			resolvedUA := strings.TrimSpace(req.UserAgent)
			resolvedLabel := cmp.Or(strings.TrimSpace(browserLabel), FormatBrowserLabel(resolvedUA))
			resolvedIP := cmp.Or(strings.TrimSpace(ipPrefix), MaskClientIPPrefix(req.RemoteAddr))
			resolvedUASHA := uaSHA
			if resolvedUASHA == "" && resolvedUA != "" {
				resolvedUASHA = sha256Hex(resolvedUA)
			}

			dev, created, mintErr := s.insertEphemeralWebDeviceAndSessionTx(txCtx, ownerID, resolvedLabel, resolvedUASHA, resolvedIP, WebLoginMethodQR, now)
			if mintErr != nil {
				return mintErr
			}
			res, execErr := conn.ExecContext(txCtx, `
				UPDATE app_web_qr_login
				SET state = 'claimed', claimed_at = ?, issued_device_id = ?
				WHERE login_id = ? AND poll_token_sha256 = ? AND state = 'approved' AND expires_at > ?`,
				nowStr, dev.ID, loginID, storedHash, nowStr,
			)
			if execErr != nil {
				return fmt.Errorf("claim web qr login: %w", execErr)
			}
			affected, affErr := res.RowsAffected()
			if affErr != nil {
				return fmt.Errorf("claim web qr login rows affected: %w", affErr)
			}
			if affected != 1 {
				return fault.New(ErrorCodeQRLoginAlreadyClaimed, "qr login challenge was already claimed")
			}
			out = &WebQRLoginStatusResult{
				LoginID:        loginID,
				State:          WebQRStateClaimed,
				ExpiresAt:      expiresAt,
				ClaimedDevice:  dev,
				CreatedSession: created,
			}
			return nil
		default:
			return fault.New(ErrorCodeInvalidArgument, "unknown qr login state")
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) CreateWebCLILoginCode(ctx context.Context, ownerID string) (string, *WebCLILoginCode, error) {
	if s == nil || s.db == nil {
		return "", nil, invalidArg("app device store requires a database")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return "", nil, invalidArg("owner_id is required")
	}
	codeID, err := randomBase32Lower(16)
	if err != nil {
		return "", nil, err
	}
	partA, err := randomBase32Lower(8)
	if err != nil {
		return "", nil, err
	}
	partB, err := randomBase32Lower(8)
	if err != nil {
		return "", nil, err
	}
	displayCode := partA + "-" + partB
	normalized := partA + partB
	now := s.nowUTC()
	expiresAt := now.Add(WebCLILoginTTL)

	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO app_web_cli_login_code (code_id, code_sha256, owner_id, created_at, expires_at, consumed_at)
		VALUES (?, ?, ?, ?, ?, '')`,
		codeID, sha256Hex(normalized), ownerID, formatUTCNano(now), formatUTCNano(expiresAt),
	); err != nil {
		return "", nil, fmt.Errorf("insert web cli login code: %w", err)
	}
	return displayCode, &WebCLILoginCode{
		CodeID:    codeID,
		OwnerID:   ownerID,
		CreatedAt: now,
		ExpiresAt: expiresAt,
	}, nil
}

func (s *Store) RedeemWebCLILoginCode(ctx context.Context, req *RedeemWebCLILoginRequest) (*RedeemedWebCLILogin, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	if req == nil {
		return nil, invalidArg("redeem web cli login request is required")
	}
	normalized, ok := normalizeWebCLICode(req.Code)
	if !ok {
		return nil, fault.New(ErrorCodeCLILoginInvalid, "invalid recovery login code")
	}
	codeHash := sha256Hex(normalized)
	now := s.nowUTC()
	nowStr := formatUTCNano(now)

	userAgent := strings.TrimSpace(req.UserAgent)
	uaSHA := ""
	if userAgent != "" {
		uaSHA = sha256Hex(userAgent)
	}
	browserLabel := FormatBrowserLabel(userAgent)
	ipPrefix := MaskClientIPPrefix(req.RemoteAddr)

	var out *RedeemedWebCLILogin
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var codeID, storedHash, ownerID, expRaw, consumedAt string
		err := conn.QueryRowContext(txCtx, `
			SELECT code_id, code_sha256, owner_id, expires_at, consumed_at
			FROM app_web_cli_login_code
			WHERE code_sha256 = ?`, codeHash).Scan(&codeID, &storedHash, &ownerID, &expRaw, &consumedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return fault.New(ErrorCodeCLILoginInvalid, "invalid recovery login code")
		}
		if err != nil {
			return fmt.Errorf("read web cli login code: %w", err)
		}
		if !constantTimeHexEqual(storedHash, codeHash) {
			return fault.New(ErrorCodeCLILoginInvalid, "invalid recovery login code")
		}
		if consumedAt != "" {
			return fault.New(ErrorCodeCLILoginInvalid, "recovery login code was already used")
		}
		expiresAt, parseErr := time.Parse(time.RFC3339Nano, expRaw)
		if parseErr != nil || !now.Before(expiresAt) {
			return fault.New(ErrorCodeCLILoginExpired, "recovery login code has expired")
		}
		res, execErr := conn.ExecContext(txCtx, `
			UPDATE app_web_cli_login_code
			SET consumed_at = ?
			WHERE code_id = ? AND code_sha256 = ? AND consumed_at = '' AND expires_at > ?`,
			nowStr, codeID, storedHash, nowStr,
		)
		if execErr != nil {
			return fmt.Errorf("consume web cli login code: %w", execErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return fmt.Errorf("consume web cli login code rows affected: %w", affErr)
		}
		if affected != 1 {
			return fault.New(ErrorCodeCLILoginInvalid, "recovery login code is no longer valid")
		}
		dev, created, mintErr := s.insertEphemeralWebDeviceAndSessionTx(txCtx, ownerID, browserLabel, uaSHA, ipPrefix, WebLoginMethodCLI, now)
		if mintErr != nil {
			return mintErr
		}
		out = &RedeemedWebCLILogin{
			Device:         dev,
			CreatedSession: created,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) insertEphemeralWebDeviceAndSessionTx(
	txCtx context.Context,
	ownerID, browserLabel, uaSHA, ipPrefix, loginMethod string,
	now time.Time,
) (*Device, *CreatedWebSession, error) {
	conn := dbsqlite.Conn(txCtx, s.db)
	var activeCount int
	if err := conn.QueryRowContext(txCtx, `SELECT COUNT(*) FROM app_device WHERE owner_id = ? AND revoked_at = ''`, ownerID).Scan(&activeCount); err != nil {
		return nil, nil, fmt.Errorf("count active devices: %w", err)
	}
	if activeCount >= s.maxDevices {
		return nil, nil, fault.New(ErrorCodeDeviceLimitReached, fmt.Sprintf("active device limit (%d) reached", s.maxDevices))
	}

	deviceID, err := randomBase32Lower(12)
	if err != nil {
		return nil, nil, err
	}
	throwawaySecret, err := randomBase32Lower(52)
	if err != nil {
		return nil, nil, err
	}
	pubB64, err := generateEphemeralWebPublicKey()
	if err != nil {
		return nil, nil, err
	}
	caps := DefaultWebCapabilities()
	capsJSON, err := json.Marshal(caps)
	if err != nil {
		return nil, nil, fmt.Errorf("encode web device capabilities: %w", err)
	}
	devName := sanitizeBrowserLabel(browserLabel)
	if utf8.RuneCountInString(devName) > MaxDeviceNameRunes {
		devName = "Web Browser"
	}

	nowStr := formatUTCNano(now)
	devIdleExp := now.Add(s.deviceIdleExpiry)
	if _, err := conn.ExecContext(txCtx, `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json,
			secret_sha256, prev_secret_sha256, prev_secret_expires_at, last_rotate_key,
			credential_version, push_provider, push_target, push_environment,
			paired_at, last_seen_at, idle_expires_at, revoked_at
		) VALUES (?, ?, ?, 'owner', ?, 'web', 'ed25519', ?, ?, ?, '', '', '', 1, '', '', '', ?, ?, ?, '')`,
		deviceID, ownerID, ownerID, devName, pubB64, string(capsJSON), sha256Hex(throwawaySecret),
		nowStr, nowStr, formatUTCNano(devIdleExp),
	); err != nil {
		return nil, nil, fmt.Errorf("insert ephemeral web device: %w", err)
	}

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, nil, fmt.Errorf("generate web session token: %w", err)
	}
	sessionID, err := randomBase32Lower(16)
	if err != nil {
		return nil, nil, err
	}
	sessionToken := base64.RawURLEncoding.EncodeToString(raw[:])
	csrfToken := DeriveWebSessionCSRF(sessionToken)
	sessionSHA := sha256Hex(sessionToken)
	csrfSHA := sha256Hex(csrfToken)
	sessIdleExp := now.Add(WebSessionIdleTTL)
	sessMaxExp := now.Add(WebSessionMaxTTL)

	if _, err := conn.ExecContext(txCtx, `
		INSERT INTO app_web_session (
			session_sha256, session_id, device_id, owner_id, csrf_sha256, user_agent_sha256,
			browser_label, client_ip_prefix, login_method,
			created_at, last_seen_at, idle_expires_at, expires_at, revoked_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '')`,
		sessionSHA, sessionID, deviceID, ownerID, csrfSHA, uaSHA,
		devName, ipPrefix, loginMethod,
		nowStr, nowStr, formatUTCNano(sessIdleExp), formatUTCNano(sessMaxExp),
	); err != nil {
		return nil, nil, fmt.Errorf("insert web session: %w", err)
	}

	dev := &Device{
		ID:                deviceID,
		OwnerID:           ownerID,
		PrincipalID:       ownerID,
		PrincipalClass:    "owner",
		Name:              devName,
		Platform:          PlatformWeb,
		PublicKeyAlg:      KeyAlgEd25519,
		PublicKeyB64:      pubB64,
		Capabilities:      caps,
		CredentialVersion: 1,
		PairedAt:          now,
		LastSeenAt:        now,
		IdleExpiresAt:     devIdleExp,
	}
	created := &CreatedWebSession{
		SessionToken: sessionToken,
		CSRFToken:    csrfToken,
		Session: WebSession{
			SessionSHA256:  sessionSHA,
			SessionID:      sessionID,
			DeviceID:       deviceID,
			OwnerID:        ownerID,
			CSRFSHA256:     csrfSHA,
			BrowserLabel:   devName,
			ClientIPPrefix: ipPrefix,
			LoginMethod:    loginMethod,
			CreatedAt:      now,
			LastSeenAt:     now,
			IdleExpiresAt:  sessIdleExp,
			ExpiresAt:      sessMaxExp,
		},
	}
	return dev, created, nil
}

func (s *Store) ListActiveWebSessions(ctx context.Context, ownerID string) ([]WebSession, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil, invalidArg("owner_id is required")
	}
	nowStr := formatUTCNano(s.nowUTC())
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT s.session_sha256, s.session_id, s.device_id, s.owner_id, s.csrf_sha256,
		       s.browser_label, s.client_ip_prefix, s.login_method,
		       s.created_at, s.last_seen_at, s.idle_expires_at, s.expires_at
		FROM app_web_session s
		JOIN app_device d ON d.id = s.device_id
		WHERE s.owner_id = ?
		  AND s.revoked_at = ''
		  AND s.expires_at > ?
		  AND s.idle_expires_at > ?
		  AND d.revoked_at = ''
		  AND d.idle_expires_at > ?
		ORDER BY s.last_seen_at DESC, s.created_at DESC, s.session_id ASC`,
		ownerID, nowStr, nowStr, nowStr,
	)
	if err != nil {
		return nil, fmt.Errorf("list active web sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]WebSession, 0)
	for rows.Next() {
		var sess WebSession
		var createdRaw, lastSeenRaw, idleExpRaw, expRaw string
		if scanErr := rows.Scan(
			&sess.SessionSHA256, &sess.SessionID, &sess.DeviceID, &sess.OwnerID, &sess.CSRFSHA256,
			&sess.BrowserLabel, &sess.ClientIPPrefix, &sess.LoginMethod,
			&createdRaw, &lastSeenRaw, &idleExpRaw, &expRaw,
		); scanErr != nil {
			return nil, fmt.Errorf("scan active web session: %w", scanErr)
		}
		var parseErr error
		if sess.CreatedAt, parseErr = time.Parse(time.RFC3339Nano, createdRaw); parseErr != nil {
			return nil, fmt.Errorf("parse web session created_at: %w", parseErr)
		}
		if sess.LastSeenAt, parseErr = time.Parse(time.RFC3339Nano, lastSeenRaw); parseErr != nil {
			return nil, fmt.Errorf("parse web session last_seen_at: %w", parseErr)
		}
		if sess.IdleExpiresAt, parseErr = time.Parse(time.RFC3339Nano, idleExpRaw); parseErr != nil {
			return nil, fmt.Errorf("parse web session idle_expires_at: %w", parseErr)
		}
		if sess.ExpiresAt, parseErr = time.Parse(time.RFC3339Nano, expRaw); parseErr != nil {
			return nil, fmt.Errorf("parse web session expires_at: %w", parseErr)
		}
		out = append(out, sess)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active web sessions: %w", err)
	}
	return out, nil
}

func (s *Store) RevokeWebSessionByID(
	ctx context.Context,
	ownerID, sessionID string,
	hasPasskey func(ctx context.Context, deviceID string) (bool, error),
) (*RevokedWebSession, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	ownerID = strings.TrimSpace(ownerID)
	sessionID = strings.TrimSpace(sessionID)
	if ownerID == "" || sessionID == "" {
		return nil, invalidArg("owner_id and session_id are required")
	}
	checker := hasPasskey
	if checker == nil {
		checker = s.hasPasskeyEnrolled
	}
	nowStr := formatUTCNano(s.nowUTC())

	var out *RevokedWebSession
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var sessionSHA, deviceID, rowOwnerID, revokedAt string
		err := conn.QueryRowContext(txCtx, `
			SELECT session_sha256, device_id, owner_id, revoked_at
			FROM app_web_session
			WHERE session_id = ?`, sessionID).Scan(&sessionSHA, &deviceID, &rowOwnerID, &revokedAt)
		if errors.Is(err, sql.ErrNoRows) || rowOwnerID != ownerID {
			return fault.New(ErrorCodeWebSessionNotFound, "web session not found")
		}
		if err != nil {
			return fmt.Errorf("lookup web session by id: %w", err)
		}
		if revokedAt == "" {
			if _, execErr := conn.ExecContext(txCtx, `
				UPDATE app_web_session
				SET revoked_at = ?
				WHERE session_id = ? AND owner_id = ? AND revoked_at = ''`,
				nowStr, sessionID, ownerID,
			); execErr != nil {
				return fmt.Errorf("revoke web session by id: %w", execErr)
			}
		}
		deviceRevoked, cleanErr := s.maybeRevokeEphemeralWebDeviceTx(txCtx, deviceID, nowStr, checker)
		if cleanErr != nil {
			return cleanErr
		}
		out = &RevokedWebSession{
			SessionID:     sessionID,
			SessionSHA256: sessionSHA,
			DeviceID:      deviceID,
			DeviceRevoked: deviceRevoked,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) RevokeOtherWebSessions(
	ctx context.Context,
	ownerID, keepSessionSHA256 string,
	hasPasskey func(ctx context.Context, deviceID string) (bool, error),
) ([]RevokedWebSession, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil, invalidArg("owner_id is required")
	}
	checker := hasPasskey
	if checker == nil {
		checker = s.hasPasskeyEnrolled
	}
	nowStr := formatUTCNano(s.nowUTC())

	var revoked []RevokedWebSession
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		rows, err := conn.QueryContext(txCtx, `
			SELECT session_id, session_sha256, device_id
			FROM app_web_session
			WHERE owner_id = ?
			  AND revoked_at = ''
			  AND expires_at > ?
			  AND idle_expires_at > ?
			  AND (? = '' OR session_sha256 <> ?)`,
			ownerID, nowStr, nowStr, keepSessionSHA256, keepSessionSHA256,
		)
		if err != nil {
			return fmt.Errorf("query web sessions to revoke: %w", err)
		}
		defer func() { _ = rows.Close() }()

		targets := make([]RevokedWebSession, 0)
		deviceIDs := make(map[string]struct{})
		for rows.Next() {
			var item RevokedWebSession
			if scanErr := rows.Scan(&item.SessionID, &item.SessionSHA256, &item.DeviceID); scanErr != nil {
				return fmt.Errorf("scan web session to revoke: %w", scanErr)
			}
			targets = append(targets, item)
			deviceIDs[item.DeviceID] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate web sessions to revoke: %w", err)
		}
		if len(targets) == 0 {
			revoked = []RevokedWebSession{}
			return nil
		}
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE app_web_session
			SET revoked_at = ?
			WHERE owner_id = ?
			  AND revoked_at = ''
			  AND (? = '' OR session_sha256 <> ?)`,
			nowStr, ownerID, keepSessionSHA256, keepSessionSHA256,
		); execErr != nil {
			return fmt.Errorf("revoke other web sessions: %w", execErr)
		}
		revokedDevices := make(map[string]bool, len(deviceIDs))
		for devID := range deviceIDs {
			devRevoked, cleanErr := s.maybeRevokeEphemeralWebDeviceTx(txCtx, devID, nowStr, checker)
			if cleanErr != nil {
				return cleanErr
			}
			revokedDevices[devID] = devRevoked
		}
		for i := range targets {
			targets[i].DeviceRevoked = revokedDevices[targets[i].DeviceID]
		}
		revoked = targets
		return nil
	})
	if err != nil {
		return nil, err
	}
	return revoked, nil
}

func (s *Store) maybeRevokeEphemeralWebDeviceTx(
	txCtx context.Context,
	deviceID, nowStr string,
	hasPasskey func(ctx context.Context, deviceID string) (bool, error),
) (bool, error) {
	conn := dbsqlite.Conn(txCtx, s.db)
	var platform, revokedAt string
	err := conn.QueryRowContext(txCtx, `SELECT platform, revoked_at FROM app_device WHERE id = ?`, deviceID).Scan(&platform, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) || platform != PlatformWeb || revokedAt != "" {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lookup web device for cleanup: %w", err)
	}
	var remaining int
	if err := conn.QueryRowContext(txCtx, `
		SELECT COUNT(*)
		FROM app_web_session
		WHERE device_id = ? AND revoked_at = '' AND expires_at > ? AND idle_expires_at > ?`,
		deviceID, nowStr, nowStr,
	).Scan(&remaining); err != nil {
		return false, fmt.Errorf("count remaining active web sessions: %w", err)
	}
	if remaining > 0 {
		return false, nil
	}
	if hasPasskey != nil {
		enrolled, checkErr := hasPasskey(txCtx, deviceID)
		if checkErr != nil {
			return false, fmt.Errorf("check passkey enrollment for web device cleanup: %w", checkErr)
		}
		if enrolled {
			return false, nil
		}
	}
	res, execErr := conn.ExecContext(txCtx, `
		UPDATE app_device
		SET revoked_at = ?
		WHERE id = ? AND platform = 'web' AND revoked_at = ''`,
		nowStr, deviceID,
	)
	if execErr != nil {
		return false, fmt.Errorf("revoke ephemeral web device: %w", execErr)
	}
	affected, affErr := res.RowsAffected()
	if affErr != nil {
		return false, fmt.Errorf("revoke ephemeral web device rows affected: %w", affErr)
	}
	if affected == 1 && s.onDeviceRevoked != nil {
		revokedID := deviceID
		cb := s.onDeviceRevoked
		dbsqlite.AfterCommit(txCtx, s.db, func() {
			cb(revokedID)
		})
	}
	return affected == 1, nil
}
