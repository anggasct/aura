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
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	WebQRLoginTTL                = 3 * time.Minute
	WebBrowserLoginTTL           = 2 * time.Minute
	WebQRLoginMaxFailedAttempts  = 1
	WebCLILoginTTL               = 2 * time.Minute
	WebQRLockoutWindow           = 1 * time.Hour
	WebQRLockoutDuration         = 10 * time.Minute
	WebQRLockoutMaxStrikes       = 2
	WebCodeRedeemLockoutWindow   = 10 * time.Minute
	WebCodeRedeemLockoutDuration = 10 * time.Minute
	WebCodeRedeemLockoutMax      = 5

	WebLoginMethodPasskey = "passkey"
	WebLoginMethodQR      = "qr"
	WebLoginMethodCLI     = "cli"
	WebLoginMethodPair    = "pair"
	WebLoginMethodBrowser = "browser"

	WebWhereKindHome    = "home"
	WebWhereKindOutside = "outside"
	WebWhereKindUnknown = "unknown"

	WebLockoutScopeQRLogin    = "qr_login"
	WebLockoutScopeCodeRedeem = "code_redeem"

	WebCLICodeKindCLI     = "cli"
	WebCLICodeKindBrowser = "browser"

	WebQRStatePending   = "pending"
	WebQRStateApproved  = "approved"
	WebQRStateClaimed   = "claimed"
	WebQRStateRejected  = "rejected"
	WebQRStateCancelled = "cancelled"
	WebQRStateExpired   = "expired"
)

var (
	webLoginIDPattern          = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)
	webLoginFingerprintPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

type WebLoginLockoutError struct {
	Code              ErrorCode
	RetryAfterSeconds int64
	cause             error
}

func (e *WebLoginLockoutError) Error() string {
	if e == nil || e.cause == nil {
		return "too many failed attempts"
	}
	return e.cause.Error()
}

func (e *WebLoginLockoutError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

type WebLoginLockoutStatus struct {
	Locked            bool
	BecameLocked      bool
	RetryAfterSeconds int64
}

type WebQRWrongChoiceError struct {
	Lockout        WebLoginLockoutStatus
	OwnerID        string
	BrowserLabel   string
	WhereKind      string
	ClientIPPrefix string
	OccurredAt     time.Time
	cause          error
}

func (e *WebQRWrongChoiceError) Error() string {
	if e == nil || e.cause == nil {
		return "verification choice does not match"
	}
	return e.cause.Error()
}

func (e *WebQRWrongChoiceError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

type StartWebQRLoginRequest struct {
	UserAgent            string
	RemoteAddr           string
	Stay                 bool
	WhereKind            string
	ClientNetwork        string
	ClientIPPrefix       string
	OfficialServicesHost string
}

type StartedWebQRLogin struct {
	LoginID          string    `json:"login_id"`
	PollToken        string    `json:"poll_token"`
	QRURI            string    `json:"qr_uri"`
	VerificationCode string    `json:"verification_code"`
	Choices          []string  `json:"choices"`
	Stay             bool      `json:"stay"`
	WhereKind        string    `json:"where_kind"`
	BrowserLabel     string    `json:"browser_label"`
	ClientIPPrefix   string    `json:"client_ip_prefix"`
	CreatedAt        time.Time `json:"created_at"`
	ExpiresAt        time.Time `json:"expires_at"`
}

type WebQRLoginView struct {
	LoginID         string                `json:"login_id"`
	State           string                `json:"state"`
	BrowserLabel    string                `json:"browser_label"`
	WhereKind       string                `json:"where_kind"`
	ClientIPPrefix  string                `json:"client_ip_prefix"`
	Stay            bool                  `json:"stay"`
	Choices         []string              `json:"choices"`
	CreatedAt       time.Time             `json:"created_at"`
	ExpiresAt       time.Time             `json:"expires_at"`
	TargetDeviceID  string                `json:"-"`
	TargetSessionID string                `json:"-"`
	ClientNetwork   string                `json:"-"`
	Lockout         WebLoginLockoutStatus `json:"-"`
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
	CodeID             string    `json:"code_id"`
	Kind               string    `json:"kind"`
	OwnerID            string    `json:"owner_id"`
	CreatedByDeviceID  string    `json:"created_by_device_id,omitempty"`
	CreatedBySessionID string    `json:"created_by_session_id,omitempty"`
	CreatedAt          time.Time `json:"created_at"`
	ExpiresAt          time.Time `json:"expires_at"`
}

type RedeemWebCLILoginRequest struct {
	Code           string
	UserAgent      string
	RemoteAddr     string
	Stay           bool
	WhereKind      string
	ClientNetwork  string
	ClientIPPrefix string
}

type BrowserLoginPendingResult struct {
	LoginID         string
	PollToken       string
	VerifyCode      string
	Choices         []string
	Stay            bool
	BrowserLabel    string
	WhereKind       string
	ClientIPPrefix  string
	TargetDeviceID  string
	TargetSessionID string
	ExpiresAt       time.Time
}

type RedeemedWebCLILogin struct {
	Kind           string
	Device         *Device
	CreatedSession *CreatedWebSession
	BrowserPending *BrowserLoginPendingResult
}

type ParsedWebLoginQRURI struct {
	LoginID           string
	ServerFingerprint string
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
	case WebLoginMethodPasskey, WebLoginMethodQR, WebLoginMethodCLI, WebLoginMethodPair, WebLoginMethodBrowser:
		return method, nil
	default:
		return "", invalidArg("unsupported web login method")
	}
}

func normalizeWhereKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case WebWhereKindHome:
		return WebWhereKindHome
	case WebWhereKindOutside:
		return WebWhereKindOutside
	default:
		return WebWhereKindUnknown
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

func isTransposition2Digit(a, b string) bool {
	return len(a) == 2 && len(b) == 2 && a[0] == b[1] && a[1] == b[0]
}

func GenerateQRChoices() (verificationCode string, choices []string, err error) {
	picked := make([]string, 0, 3)
	for len(picked) < 3 {
		n, randErr := rand.Int(rand.Reader, big.NewInt(90))
		if randErr != nil {
			return "", nil, fmt.Errorf("generate verification choice: %w", randErr)
		}
		cand := fmt.Sprintf("%02d", n.Int64()+10)
		conflict := false
		for _, prev := range picked {
			if prev == cand || isTransposition2Digit(prev, cand) {
				conflict = true
				break
			}
		}
		if !conflict {
			picked = append(picked, cand)
		}
	}
	verificationCode = picked[0]
	for i := len(picked) - 1; i > 0; i-- {
		jBig, randErr := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if randErr != nil {
			return "", nil, fmt.Errorf("shuffle verification choices: %w", randErr)
		}
		j := int(jBig.Int64())
		picked[i], picked[j] = picked[j], picked[i]
	}
	return verificationCode, picked, nil
}

func BuildWebLoginQRURI(officialServicesHost, loginID, fp string) string {
	host := strings.TrimSpace(officialServicesHost)
	fp = strings.TrimSpace(fp)
	if host != "" {
		q := url.Values{}
		q.Set("mode", "web-login")
		q.Set("id", loginID)
		if fp != "" {
			q.Set("fp", fp)
		}
		return "https://" + host + "/p#" + q.Encode()
	}
	q := url.Values{}
	q.Set("id", loginID)
	if fp != "" {
		q.Set("fp", fp)
	}
	return "aura://web-login?" + q.Encode()
}

func IsWebLoginQRURI(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "aura://web-login?") {
		return true
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.Path != "/p" || u.RawQuery != "" || u.ForceQuery {
		return false
	}
	params, err := url.ParseQuery(u.Fragment)
	if err != nil {
		return false
	}
	return params.Get("mode") == "web-login"
}

func ParseWebLoginQRURI(raw string) (*ParsedWebLoginQRURI, error) {
	trimmed := strings.TrimSpace(raw)
	var params url.Values
	switch {
	case strings.HasPrefix(trimmed, "aura://web-login?"):
		rawQuery := strings.TrimPrefix(trimmed, "aura://web-login?")
		if rawQuery == "" || strings.Contains(rawQuery, "#") {
			return nil, invalidArg("invalid web login QR URI query")
		}
		parsed, err := url.ParseQuery(rawQuery)
		if err != nil {
			return nil, invalidArg("malformed web login QR URI query")
		}
		params = parsed
	default:
		u, err := url.Parse(trimmed)
		if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil || u.Path != "/p" || u.RawQuery != "" || u.ForceQuery || u.Fragment == "" {
			return nil, invalidArg("unsupported web login QR URI")
		}
		parsed, err := url.ParseQuery(u.Fragment)
		if err != nil {
			return nil, invalidArg("malformed web login QR URI fragment")
		}
		if parsed.Get("mode") != "web-login" {
			return nil, invalidArg("unsupported app link mode")
		}
		params = parsed
	}

	loginID := strings.TrimSpace(params.Get("id"))
	if !webLoginIDPattern.MatchString(loginID) {
		return nil, invalidArg("invalid web login id")
	}
	fp := strings.ToLower(strings.TrimSpace(params.Get("fp")))
	if !webLoginFingerprintPattern.MatchString(fp) {
		return nil, invalidArg("invalid server fingerprint")
	}
	return &ParsedWebLoginQRURI{
		LoginID:           loginID,
		ServerFingerprint: fp,
	}, nil
}

func VerifyWebLoginServerFingerprint(qrFP, pairedFP string) bool {
	left := strings.ToLower(strings.TrimSpace(qrFP))
	right := strings.ToLower(strings.TrimSpace(pairedFP))
	if !webLoginFingerprintPattern.MatchString(left) || !webLoginFingerprintPattern.MatchString(right) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

func generateEphemeralWebPublicKey() (string, error) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", fmt.Errorf("generate ephemeral web device key: %w", err)
	}
	return base64.StdEncoding.EncodeToString(pub), nil
}

func normalizeWebRecoveryOrBrowserCode(raw string) (cleaned, kind string, ok bool) {
	cleaned = strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(raw), "-", ""), " ", ""))
	switch len(cleaned) {
	case 16:
		kind = WebCLICodeKindCLI
	case 8:
		kind = WebCLICodeKindBrowser
	default:
		return "", "", false
	}
	for i := range len(cleaned) {
		ch := cleaned[i]
		isLower := ch >= 'a' && ch <= 'z'
		isDigit := ch >= '2' && ch <= '7'
		if !isLower && !isDigit {
			return "", "", false
		}
	}
	return cleaned, kind, true
}

func retryAfterSecondsFromUntil(now, until time.Time) int64 {
	if !now.Before(until) {
		return 0
	}
	secs := int64(until.Sub(now).Seconds())
	if until.Sub(now)%time.Second > 0 {
		secs++
	}
	if secs < 1 {
		return 1
	}
	return secs
}

func (s *Store) checkWebLoginLockoutTx(txCtx context.Context, scope, networkBucket string, now time.Time) (WebLoginLockoutStatus, error) {
	conn := dbsqlite.Conn(txCtx, s.db)
	var lockedRaw string
	err := conn.QueryRowContext(txCtx, `
		SELECT locked_until
		FROM app_web_login_lockout
		WHERE scope = ? AND network_bucket = ?`, scope, networkBucket,
	).Scan(&lockedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return WebLoginLockoutStatus{}, nil
	}
	if err != nil {
		return WebLoginLockoutStatus{}, fmt.Errorf("query web login lockout: %w", err)
	}
	if lockedRaw == "" {
		return WebLoginLockoutStatus{}, nil
	}
	if lockedUntil, pErr := time.Parse(time.RFC3339Nano, lockedRaw); pErr == nil && now.Before(lockedUntil) {
		return WebLoginLockoutStatus{
			Locked:            true,
			RetryAfterSeconds: retryAfterSecondsFromUntil(now, lockedUntil),
		}, nil
	}
	return WebLoginLockoutStatus{}, nil
}

func (s *Store) recordWebLoginStrikeTx(
	txCtx context.Context,
	scope, networkBucket string,
	now time.Time,
	window, lockDuration time.Duration,
	maxStrikes int,
) (WebLoginLockoutStatus, error) {
	conn := dbsqlite.Conn(txCtx, s.db)
	if strings.TrimSpace(networkBucket) == "" {
		networkBucket = WebWhereKindUnknown
	}
	nowStr := formatUTCNano(now)

	var strikes int
	var winRaw, lockedRaw string
	err := conn.QueryRowContext(txCtx, `
		SELECT strikes, window_started_at, locked_until
		FROM app_web_login_lockout
		WHERE scope = ? AND network_bucket = ?`, scope, networkBucket,
	).Scan(&strikes, &winRaw, &lockedRaw)

	resetWindow := false
	switch {
	case errors.Is(err, sql.ErrNoRows):
		resetWindow = true
	case err != nil:
		return WebLoginLockoutStatus{}, fmt.Errorf("read web login lockout: %w", err)
	default:
		if lockedRaw != "" {
			if lockedUntil, pErr := time.Parse(time.RFC3339Nano, lockedRaw); pErr == nil {
				if now.Before(lockedUntil) {
					return WebLoginLockoutStatus{
						Locked:            true,
						RetryAfterSeconds: retryAfterSecondsFromUntil(now, lockedUntil),
					}, nil
				}
				resetWindow = true
			} else {
				resetWindow = true
			}
		} else {
			winStart, pErr := time.Parse(time.RFC3339Nano, winRaw)
			if pErr != nil || now.Sub(winStart) >= window {
				resetWindow = true
			}
		}
	}

	nextWinStr := winRaw
	if resetWindow {
		strikes = 1
		nextWinStr = nowStr
	} else {
		strikes++
	}

	nextLockedStr := ""
	becameLocked := false
	var retryAfter int64
	if strikes >= maxStrikes {
		lockedUntil := now.Add(lockDuration)
		nextLockedStr = formatUTCNano(lockedUntil)
		becameLocked = true
		retryAfter = retryAfterSecondsFromUntil(now, lockedUntil)
	}

	if _, execErr := conn.ExecContext(txCtx, `
		INSERT INTO app_web_login_lockout (scope, network_bucket, strikes, window_started_at, locked_until)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(scope, network_bucket) DO UPDATE SET
			strikes = excluded.strikes,
			window_started_at = excluded.window_started_at,
			locked_until = excluded.locked_until`,
		scope, networkBucket, strikes, nextWinStr, nextLockedStr,
	); execErr != nil {
		return WebLoginLockoutStatus{}, fmt.Errorf("upsert web login lockout: %w", execErr)
	}

	return WebLoginLockoutStatus{
		Locked:            becameLocked,
		BecameLocked:      becameLocked,
		RetryAfterSeconds: retryAfter,
	}, nil
}

func (s *Store) CheckWebLoginLockout(ctx context.Context, scope, networkBucket string) (WebLoginLockoutStatus, error) {
	if s == nil || s.db == nil {
		return WebLoginLockoutStatus{}, invalidArg("app device store requires a database")
	}
	if strings.TrimSpace(networkBucket) == "" {
		networkBucket = WebWhereKindUnknown
	}
	return s.checkWebLoginLockoutTx(ctx, scope, networkBucket, s.nowUTC())
}

func (s *Store) RecordWebLoginStrike(
	ctx context.Context,
	scope, networkBucket string,
	window, lockDuration time.Duration,
	maxStrikes int,
) (WebLoginLockoutStatus, error) {
	if s == nil || s.db == nil {
		return WebLoginLockoutStatus{}, invalidArg("app device store requires a database")
	}
	now := s.nowUTC()
	var status WebLoginLockoutStatus
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		var txErr error
		status, txErr = s.recordWebLoginStrikeTx(txCtx, scope, networkBucket, now, window, lockDuration, maxStrikes)
		return txErr
	})
	return status, err
}

func (s *Store) ResetWebLoginLockout(ctx context.Context, scope, networkBucket string) error {
	if s == nil || s.db == nil {
		return invalidArg("app device store requires a database")
	}
	if strings.TrimSpace(networkBucket) == "" {
		networkBucket = WebWhereKindUnknown
	}
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		DELETE FROM app_web_login_lockout WHERE scope = ? AND network_bucket = ?`,
		scope, networkBucket,
	)
	return err
}

func (s *Store) StartWebQRLogin(ctx context.Context, req *StartWebQRLoginRequest) (*StartedWebQRLogin, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	var (
		userAgent            string
		remoteAddr           string
		stay                 bool
		whereKind            string
		clientNetwork        string
		clientIPPrefix       string
		officialServicesHost string
	)
	if req != nil {
		userAgent = strings.TrimSpace(req.UserAgent)
		remoteAddr = strings.TrimSpace(req.RemoteAddr)
		stay = req.Stay
		whereKind = normalizeWhereKind(req.WhereKind)
		clientNetwork = strings.TrimSpace(req.ClientNetwork)
		clientIPPrefix = strings.TrimSpace(req.ClientIPPrefix)
		officialServicesHost = strings.TrimSpace(req.OfficialServicesHost)
	}
	if whereKind == "" {
		whereKind = WebWhereKindUnknown
	}
	if clientIPPrefix == "" {
		clientIPPrefix = MaskClientIPPrefix(remoteAddr)
	}
	if clientNetwork == "" {
		clientNetwork = cmp.Or(clientIPPrefix, WebWhereKindUnknown)
	}

	now := s.nowUTC()
	lockout, err := s.checkWebLoginLockoutTx(ctx, WebLockoutScopeQRLogin, clientNetwork, now)
	if err != nil {
		return nil, err
	}
	if lockout.Locked {
		return nil, &WebLoginLockoutError{
			Code:              ErrorCodeQRLoginLocked,
			RetryAfterSeconds: lockout.RetryAfterSeconds,
			cause:             fault.New(ErrorCodeQRLoginLocked, "too many rejected or mismatched QR login attempts from this network"),
		}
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
	code, choices, err := GenerateQRChoices()
	if err != nil {
		return nil, err
	}
	choicesRaw, err := json.Marshal(choices)
	if err != nil {
		return nil, fmt.Errorf("encode qr choices: %w", err)
	}

	browserLabel := FormatBrowserLabel(userAgent)
	uaSHA := ""
	if userAgent != "" {
		uaSHA = sha256Hex(userAgent)
	}

	stayInt := 0
	if stay {
		stayInt = 1
	}

	expiresAt := now.Add(WebQRLoginTTL)
	nowStr := formatUTCNano(now)
	expStr := formatUTCNano(expiresAt)

	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO app_web_qr_login (
			login_id, poll_token_sha256, verification_code, choices_json,
			stay, where_kind, client_network, target_device_id, target_session_id,
			failed_attempts, browser_label, user_agent_sha256, client_ip_prefix,
			state, approved_by_device_id, approved_owner_id, issued_device_id,
			created_at, expires_at, decided_at, claimed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, '', '', 0, ?, ?, ?, 'pending', '', '', '', ?, ?, '', '')`,
		loginID, sha256Hex(pollToken), code, string(choicesRaw),
		stayInt, whereKind, clientNetwork,
		browserLabel, uaSHA, clientIPPrefix,
		nowStr, expStr,
	); err != nil {
		return nil, fmt.Errorf("insert web qr login: %w", err)
	}

	fp := ""
	if s.identity != nil {
		fp = strings.TrimSpace(s.identity.Fingerprint())
	}
	qrURI := BuildWebLoginQRURI(officialServicesHost, loginID, fp)

	return &StartedWebQRLogin{
		LoginID:          loginID,
		PollToken:        pollToken,
		QRURI:            qrURI,
		VerificationCode: code,
		Choices:          choices,
		Stay:             stay,
		WhereKind:        whereKind,
		BrowserLabel:     browserLabel,
		ClientIPPrefix:   clientIPPrefix,
		CreatedAt:        now,
		ExpiresAt:        expiresAt,
	}, nil
}

func decodeChoicesJSON(raw string) []string {
	var choices []string
	if err := json.Unmarshal([]byte(raw), &choices); err != nil || choices == nil {
		return []string{}
	}
	return choices
}

func (s *Store) GetWebQRLoginMeta(ctx context.Context, loginID string) (*WebQRLoginView, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	loginID = strings.TrimSpace(loginID)
	if loginID == "" {
		return nil, invalidArg("login_id is required")
	}
	var (
		state, browserLabel, whereKind, ipPrefix, choicesJSON string
		clientNetwork, targetDevID, targetSessID              string
		createdRaw, expRaw                                    string
		stayInt                                               int
	)
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT state, browser_label, where_kind, client_ip_prefix, choices_json,
		       stay, client_network, target_device_id, target_session_id,
		       created_at, expires_at
		FROM app_web_qr_login
		WHERE login_id = ?`, loginID).Scan(
		&state, &browserLabel, &whereKind, &ipPrefix, &choicesJSON,
		&stayInt, &clientNetwork, &targetDevID, &targetSessID,
		&createdRaw, &expRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fault.New(ErrorCodeNotFound, "qr login challenge not found")
	}
	if err != nil {
		return nil, fmt.Errorf("read web qr login metadata: %w", err)
	}
	createdAt, parseErr := time.Parse(time.RFC3339Nano, createdRaw)
	if parseErr != nil {
		return nil, fmt.Errorf("parse web qr login created_at: %w", parseErr)
	}
	expiresAt, parseErr := time.Parse(time.RFC3339Nano, expRaw)
	if parseErr != nil {
		return nil, fmt.Errorf("parse web qr login expires_at: %w", parseErr)
	}
	return &WebQRLoginView{
		LoginID:         loginID,
		State:           state,
		BrowserLabel:    browserLabel,
		WhereKind:       normalizeWhereKind(whereKind),
		ClientIPPrefix:  ipPrefix,
		Stay:            stayInt == 1,
		Choices:         decodeChoicesJSON(choicesJSON),
		CreatedAt:       createdAt,
		ExpiresAt:       expiresAt,
		TargetDeviceID:  targetDevID,
		TargetSessionID: targetSessID,
		ClientNetwork:   clientNetwork,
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
		var (
			state, browserLabel, whereKind, ipPrefix, choicesJSON string
			targetSessID, createdRaw, expRaw                      string
			stayInt                                               int
		)
		err := conn.QueryRowContext(txCtx, `
			SELECT state, browser_label, where_kind, client_ip_prefix, choices_json,
			       stay, target_session_id, created_at, expires_at
			FROM app_web_qr_login
			WHERE login_id = ?`, loginID).Scan(
			&state, &browserLabel, &whereKind, &ipPrefix, &choicesJSON,
			&stayInt, &targetSessID, &createdRaw, &expRaw,
		)
		if errors.Is(err, sql.ErrNoRows) {
			outcomeErr = fault.New(ErrorCodeNotFound, "qr login challenge not found")
			return nil
		}
		if err != nil {
			return fmt.Errorf("read web qr login: %w", err)
		}
		if targetSessID != "" {
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "qr login challenge is bound to a browser session")
			return nil
		}
		createdAt, parseErr := time.Parse(time.RFC3339Nano, createdRaw)
		if parseErr != nil {
			return fmt.Errorf("parse web qr login created_at: %w", parseErr)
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
			WhereKind:      normalizeWhereKind(whereKind),
			ClientIPPrefix: ipPrefix,
			Stay:           stayInt == 1,
			Choices:        decodeChoicesJSON(choicesJSON),
			CreatedAt:      createdAt,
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
		var (
			state, storedCode, browserLabel, whereKind, ipPrefix, choicesJSON string
			clientNetwork, targetSessID, createdRaw, expRaw                   string
			stayInt                                                           int
		)
		err := conn.QueryRowContext(txCtx, `
			SELECT state, verification_code, browser_label, where_kind, client_ip_prefix, choices_json,
			       stay, client_network, target_session_id, created_at, expires_at
			FROM app_web_qr_login
			WHERE login_id = ?`, loginID).Scan(
			&state, &storedCode, &browserLabel, &whereKind, &ipPrefix, &choicesJSON,
			&stayInt, &clientNetwork, &targetSessID, &createdRaw, &expRaw,
		)
		if errors.Is(err, sql.ErrNoRows) {
			outcomeErr = fault.New(ErrorCodeNotFound, "qr login challenge not found")
			return nil
		}
		if err != nil {
			return fmt.Errorf("read web qr login for approval: %w", err)
		}
		if targetSessID != "" {
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "qr login challenge is bound to a browser session")
			return nil
		}
		createdAt, parseErr := time.Parse(time.RFC3339Nano, createdRaw)
		if parseErr != nil {
			return fmt.Errorf("parse web qr login created_at: %w", parseErr)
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
			res, execErr := conn.ExecContext(txCtx, `
				UPDATE app_web_qr_login
				SET failed_attempts = failed_attempts + 1,
				    state = 'cancelled',
				    decided_at = ?
				WHERE login_id = ? AND state = 'pending'`,
				nowStr, loginID,
			)
			if execErr != nil {
				return fmt.Errorf("cancel web qr login on wrong choice: %w", execErr)
			}
			affected, affErr := res.RowsAffected()
			if affErr != nil {
				return fmt.Errorf("cancel web qr login rows affected: %w", affErr)
			}
			if affected != 1 {
				outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "qr login challenge is no longer pending")
				return nil
			}
			lockout, strikeErr := s.recordWebLoginStrikeTx(
				txCtx, WebLockoutScopeQRLogin, cmp.Or(clientNetwork, ipPrefix, WebWhereKindUnknown),
				now, WebQRLockoutWindow, WebQRLockoutDuration, WebQRLockoutMaxStrikes,
			)
			if strikeErr != nil {
				return strikeErr
			}
			outcomeErr = &WebQRWrongChoiceError{
				Lockout:        lockout,
				OwnerID:        approvingOwnerID,
				BrowserLabel:   browserLabel,
				WhereKind:      normalizeWhereKind(whereKind),
				ClientIPPrefix: ipPrefix,
				OccurredAt:     now,
				cause:          fault.New(ErrorCodeWrongChoice, "verification choice does not match"),
			}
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
			WhereKind:      normalizeWhereKind(whereKind),
			ClientIPPrefix: ipPrefix,
			Stay:           stayInt == 1,
			Choices:        decodeChoicesJSON(choicesJSON),
			CreatedAt:      createdAt,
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
		var (
			state, browserLabel, whereKind, ipPrefix, choicesJSON string
			clientNetwork, targetSessID, createdRaw, expRaw       string
			stayInt                                               int
		)
		err := conn.QueryRowContext(txCtx, `
			SELECT state, browser_label, where_kind, client_ip_prefix, choices_json,
			       stay, client_network, target_session_id, created_at, expires_at
			FROM app_web_qr_login
			WHERE login_id = ?`, loginID).Scan(
			&state, &browserLabel, &whereKind, &ipPrefix, &choicesJSON,
			&stayInt, &clientNetwork, &targetSessID, &createdRaw, &expRaw,
		)
		if errors.Is(err, sql.ErrNoRows) {
			outcomeErr = fault.New(ErrorCodeNotFound, "qr login challenge not found")
			return nil
		}
		if err != nil {
			return fmt.Errorf("read web qr login for reject: %w", err)
		}
		if targetSessID != "" {
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "qr login challenge is bound to a browser session")
			return nil
		}
		createdAt, parseErr := time.Parse(time.RFC3339Nano, createdRaw)
		if parseErr != nil {
			return fmt.Errorf("parse web qr login created_at: %w", parseErr)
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
		lockout, strikeErr := s.recordWebLoginStrikeTx(
			txCtx, WebLockoutScopeQRLogin, cmp.Or(clientNetwork, ipPrefix, WebWhereKindUnknown),
			now, WebQRLockoutWindow, WebQRLockoutDuration, WebQRLockoutMaxStrikes,
		)
		if strikeErr != nil {
			return strikeErr
		}
		out = &WebQRLoginView{
			LoginID:        loginID,
			State:          WebQRStateRejected,
			BrowserLabel:   browserLabel,
			WhereKind:      normalizeWhereKind(whereKind),
			ClientIPPrefix: ipPrefix,
			Stay:           stayInt == 1,
			Choices:        decodeChoicesJSON(choicesJSON),
			CreatedAt:      createdAt,
			ExpiresAt:      expiresAt,
			ClientNetwork:  clientNetwork,
			Lockout:        lockout,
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
		var storedHash, state, browserLabel, uaSHA, ipPrefix, targetSessID, ownerID, expRaw string
		var stayInt int
		err := conn.QueryRowContext(txCtx, `
			SELECT poll_token_sha256, state, browser_label, user_agent_sha256, client_ip_prefix, stay, target_session_id, approved_owner_id, expires_at
			FROM app_web_qr_login
			WHERE login_id = ?`, loginID).Scan(&storedHash, &state, &browserLabel, &uaSHA, &ipPrefix, &stayInt, &targetSessID, &ownerID, &expRaw)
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
			loginMethod := WebLoginMethodQR
			if targetSessID != "" {
				loginMethod = WebLoginMethodBrowser
			}

			dev, created, mintErr := s.insertEphemeralWebDeviceAndSessionTx(txCtx, ownerID, resolvedLabel, resolvedUASHA, resolvedIP, loginMethod, stayInt == 1, now)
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
		INSERT INTO app_web_cli_login_code (code_id, code_sha256, kind, owner_id, created_by_device_id, created_by_session_id, created_at, expires_at, consumed_at)
		VALUES (?, ?, 'cli', ?, '', '', ?, ?, '')`,
		codeID, sha256Hex(normalized), ownerID, formatUTCNano(now), formatUTCNano(expiresAt),
	); err != nil {
		return "", nil, fmt.Errorf("insert web cli login code: %w", err)
	}
	return displayCode, &WebCLILoginCode{
		CodeID:    codeID,
		Kind:      WebCLICodeKindCLI,
		OwnerID:   ownerID,
		CreatedAt: now,
		ExpiresAt: expiresAt,
	}, nil
}

func (s *Store) CreateWebBrowserLoginCode(ctx context.Context, ownerID, createdByDeviceID, createdBySessionID string) (string, *WebCLILoginCode, error) {
	if s == nil || s.db == nil {
		return "", nil, invalidArg("app device store requires a database")
	}
	ownerID = strings.TrimSpace(ownerID)
	createdByDeviceID = strings.ToLower(strings.TrimSpace(createdByDeviceID))
	createdBySessionID = strings.TrimSpace(createdBySessionID)
	if ownerID == "" || createdByDeviceID == "" || createdBySessionID == "" {
		return "", nil, invalidArg("owner_id, created_by_device_id, and created_by_session_id are required")
	}
	codeID, err := randomBase32Lower(16)
	if err != nil {
		return "", nil, err
	}
	partA, err := randomBase32Lower(4)
	if err != nil {
		return "", nil, err
	}
	partB, err := randomBase32Lower(4)
	if err != nil {
		return "", nil, err
	}
	displayCode := partA + "-" + partB
	normalized := partA + partB
	now := s.nowUTC()
	expiresAt := now.Add(WebBrowserLoginTTL)

	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO app_web_cli_login_code (code_id, code_sha256, kind, owner_id, created_by_device_id, created_by_session_id, created_at, expires_at, consumed_at)
		VALUES (?, ?, 'browser', ?, ?, ?, ?, ?, '')`,
		codeID, sha256Hex(normalized), ownerID, createdByDeviceID, createdBySessionID, formatUTCNano(now), formatUTCNano(expiresAt),
	); err != nil {
		return "", nil, fmt.Errorf("insert web browser login code: %w", err)
	}
	return displayCode, &WebCLILoginCode{
		CodeID:             codeID,
		Kind:               WebCLICodeKindBrowser,
		OwnerID:            ownerID,
		CreatedByDeviceID:  createdByDeviceID,
		CreatedBySessionID: createdBySessionID,
		CreatedAt:          now,
		ExpiresAt:          expiresAt,
	}, nil
}

func (s *Store) RedeemWebCLILoginCode(ctx context.Context, req *RedeemWebCLILoginRequest) (*RedeemedWebCLILogin, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	if req == nil {
		return nil, invalidArg("redeem web cli login request is required")
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)

	userAgent := strings.TrimSpace(req.UserAgent)
	uaSHA := ""
	if userAgent != "" {
		uaSHA = sha256Hex(userAgent)
	}
	browserLabel := FormatBrowserLabel(userAgent)
	ipPrefix := cmp.Or(strings.TrimSpace(req.ClientIPPrefix), MaskClientIPPrefix(req.RemoteAddr))
	clientNetwork := cmp.Or(strings.TrimSpace(req.ClientNetwork), ipPrefix, WebWhereKindUnknown)
	whereKind := normalizeWhereKind(req.WhereKind)

	var out *RedeemedWebCLILogin
	var outcomeErr error
	txErr := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		lockout, lockErr := s.checkWebLoginLockoutTx(txCtx, WebLockoutScopeCodeRedeem, clientNetwork, now)
		if lockErr != nil {
			return lockErr
		}
		if lockout.Locked {
			outcomeErr = &WebLoginLockoutError{
				Code:              ErrorCodeCLILoginLocked,
				RetryAfterSeconds: lockout.RetryAfterSeconds,
				cause:             fault.New(ErrorCodeCLILoginLocked, "too many failed code attempts from this network"),
			}
			return nil
		}

		normalized, _, ok := normalizeWebRecoveryOrBrowserCode(req.Code)
		if !ok {
			strike, strikeErr := s.recordWebLoginStrikeTx(
				txCtx, WebLockoutScopeCodeRedeem, clientNetwork,
				now, WebCodeRedeemLockoutWindow, WebCodeRedeemLockoutDuration, WebCodeRedeemLockoutMax,
			)
			if strikeErr != nil {
				return strikeErr
			}
			if strike.Locked {
				outcomeErr = &WebLoginLockoutError{
					Code:              ErrorCodeCLILoginLocked,
					RetryAfterSeconds: strike.RetryAfterSeconds,
					cause:             fault.New(ErrorCodeCLILoginLocked, "too many failed code attempts from this network"),
				}
				return nil
			}
			outcomeErr = fault.New(ErrorCodeCLILoginInvalid, "invalid recovery login code")
			return nil
		}

		codeHash := sha256Hex(normalized)
		conn := dbsqlite.Conn(txCtx, s.db)
		var codeID, storedHash, kind, ownerID, createdByDevID, createdBySessID, expRaw, consumedAt string
		err := conn.QueryRowContext(txCtx, `
			SELECT code_id, code_sha256, kind, owner_id, created_by_device_id, created_by_session_id, expires_at, consumed_at
			FROM app_web_cli_login_code
			WHERE code_sha256 = ?`, codeHash).Scan(
			&codeID, &storedHash, &kind, &ownerID, &createdByDevID, &createdBySessID, &expRaw, &consumedAt,
		)
		recordFailure := func(code ErrorCode, msg string) error {
			strike, strikeErr := s.recordWebLoginStrikeTx(
				txCtx, WebLockoutScopeCodeRedeem, clientNetwork,
				now, WebCodeRedeemLockoutWindow, WebCodeRedeemLockoutDuration, WebCodeRedeemLockoutMax,
			)
			if strikeErr != nil {
				return strikeErr
			}
			if strike.Locked {
				outcomeErr = &WebLoginLockoutError{
					Code:              ErrorCodeCLILoginLocked,
					RetryAfterSeconds: strike.RetryAfterSeconds,
					cause:             fault.New(ErrorCodeCLILoginLocked, "too many failed code attempts from this network"),
				}
				return nil
			}
			outcomeErr = fault.New(code, msg)
			return nil
		}

		if errors.Is(err, sql.ErrNoRows) {
			return recordFailure(ErrorCodeCLILoginInvalid, "invalid recovery login code")
		}
		if err != nil {
			return fmt.Errorf("read web cli login code: %w", err)
		}
		if !constantTimeHexEqual(storedHash, codeHash) {
			return recordFailure(ErrorCodeCLILoginInvalid, "invalid recovery login code")
		}
		if consumedAt != "" {
			return recordFailure(ErrorCodeCLILoginInvalid, "recovery login code was already used")
		}
		expiresAt, parseErr := time.Parse(time.RFC3339Nano, expRaw)
		if parseErr != nil || !now.Before(expiresAt) {
			return recordFailure(ErrorCodeCLILoginExpired, "recovery login code has expired")
		}

		if kind == WebCLICodeKindBrowser {
			if createdByDevID == "" || createdBySessID == "" {
				return recordFailure(ErrorCodeCLILoginInvalid, "browser login code is invalid")
			}
			var sessExpRaw, sessIdleExpRaw, sessRevRaw, devRevRaw, devIdleRaw string
			sessErr := conn.QueryRowContext(txCtx, `
				SELECT s.expires_at, s.idle_expires_at, s.revoked_at, d.revoked_at, d.idle_expires_at
				FROM app_web_session s
				JOIN app_device d ON d.id = s.device_id
				WHERE s.session_id = ? AND s.device_id = ?`,
				createdBySessID, createdByDevID,
			).Scan(&sessExpRaw, &sessIdleExpRaw, &sessRevRaw, &devRevRaw, &devIdleRaw)
			if errors.Is(sessErr, sql.ErrNoRows) {
				return recordFailure(ErrorCodeCLILoginInvalid, "originating browser session is no longer active")
			}
			if sessErr != nil {
				return fmt.Errorf("check originating browser session: %w", sessErr)
			}
			sessExp, e1 := time.Parse(time.RFC3339Nano, sessExpRaw)
			sessIdleExp, e2 := time.Parse(time.RFC3339Nano, sessIdleExpRaw)
			devIdleExp, e3 := time.Parse(time.RFC3339Nano, devIdleRaw)
			if e1 != nil || e2 != nil || e3 != nil || sessRevRaw != "" || devRevRaw != "" || !now.Before(sessExp) || !now.Before(sessIdleExp) || !now.Before(devIdleExp) {
				return recordFailure(ErrorCodeCLILoginInvalid, "originating browser session is no longer active")
			}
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
			return recordFailure(ErrorCodeCLILoginInvalid, "recovery login code is no longer valid")
		}
		if _, delErr := conn.ExecContext(txCtx, `
			DELETE FROM app_web_login_lockout WHERE scope = ? AND network_bucket = ?`,
			WebLockoutScopeCodeRedeem, clientNetwork,
		); delErr != nil {
			return fmt.Errorf("reset code redeem lockout: %w", delErr)
		}

		if kind == WebCLICodeKindBrowser {
			loginSuffix, randErr := randomBase32Lower(26)
			if randErr != nil {
				return randErr
			}
			loginID := "wqr_" + loginSuffix
			pollSuffix, randErr := randomBase32Lower(52)
			if randErr != nil {
				return randErr
			}
			pollToken := "qrpoll_" + pollSuffix
			verifyCode, choices, genErr := GenerateQRChoices()
			if genErr != nil {
				return genErr
			}
			choicesRaw, jsonErr := json.Marshal(choices)
			if jsonErr != nil {
				return fmt.Errorf("encode browser login choices: %w", jsonErr)
			}
			stayInt := 0
			if req.Stay {
				stayInt = 1
			}
			pendingExp := now.Add(WebBrowserLoginTTL)
			if _, insErr := conn.ExecContext(txCtx, `
				INSERT INTO app_web_qr_login (
					login_id, poll_token_sha256, verification_code, choices_json,
					stay, where_kind, client_network, target_device_id, target_session_id,
					failed_attempts, browser_label, user_agent_sha256, client_ip_prefix,
					state, approved_by_device_id, approved_owner_id, issued_device_id,
					created_at, expires_at, decided_at, claimed_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, 'pending', '', '', '', ?, ?, '', '')`,
				loginID, sha256Hex(pollToken), verifyCode, string(choicesRaw),
				stayInt, whereKind, clientNetwork, createdByDevID, createdBySessID,
				browserLabel, uaSHA, ipPrefix,
				nowStr, formatUTCNano(pendingExp),
			); insErr != nil {
				return fmt.Errorf("insert pending browser login: %w", insErr)
			}
			out = &RedeemedWebCLILogin{
				Kind: WebCLICodeKindBrowser,
				BrowserPending: &BrowserLoginPendingResult{
					LoginID:         loginID,
					PollToken:       pollToken,
					VerifyCode:      verifyCode,
					Choices:         choices,
					Stay:            req.Stay,
					BrowserLabel:    browserLabel,
					WhereKind:       whereKind,
					ClientIPPrefix:  ipPrefix,
					TargetDeviceID:  createdByDevID,
					TargetSessionID: createdBySessID,
					ExpiresAt:       pendingExp,
				},
			}
			return nil
		}

		dev, created, mintErr := s.insertEphemeralWebDeviceAndSessionTx(txCtx, ownerID, browserLabel, uaSHA, ipPrefix, WebLoginMethodCLI, req.Stay, now)
		if mintErr != nil {
			return mintErr
		}
		out = &RedeemedWebCLILogin{
			Kind:           WebCLICodeKindCLI,
			Device:         dev,
			CreatedSession: created,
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

func (s *Store) ApproveWebBrowserLogin(ctx context.Context, loginID, ownerID, deviceID, sessionID, verificationCode string) (*WebQRLoginView, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	loginID = strings.TrimSpace(loginID)
	ownerID = strings.TrimSpace(ownerID)
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	sessionID = strings.TrimSpace(sessionID)
	code := strings.TrimSpace(verificationCode)
	if loginID == "" || ownerID == "" || deviceID == "" || sessionID == "" {
		return nil, invalidArg("login_id, owner_id, device_id, and session_id are required")
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)

	var out *WebQRLoginView
	var outcomeErr error
	txErr := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var (
			state, storedCode, browserLabel, whereKind, ipPrefix, choicesJSON string
			clientNetwork, targetDevID, targetSessID, createdRaw, expRaw      string
			stayInt                                                           int
		)
		err := conn.QueryRowContext(txCtx, `
			SELECT state, verification_code, browser_label, where_kind, client_ip_prefix, choices_json,
			       stay, client_network, target_device_id, target_session_id, created_at, expires_at
			FROM app_web_qr_login
			WHERE login_id = ?`, loginID).Scan(
			&state, &storedCode, &browserLabel, &whereKind, &ipPrefix, &choicesJSON,
			&stayInt, &clientNetwork, &targetDevID, &targetSessID, &createdRaw, &expRaw,
		)
		if errors.Is(err, sql.ErrNoRows) {
			outcomeErr = fault.New(ErrorCodeNotFound, "browser login challenge not found")
			return nil
		}
		if err != nil {
			return fmt.Errorf("read browser login for approval: %w", err)
		}
		if targetSessID == "" || targetDevID == "" || targetSessID != sessionID || targetDevID != deviceID {
			outcomeErr = fault.New(ErrorCodeBrowserLoginForbidden, "browser login approval is restricted to the originating session")
			return nil
		}
		createdAt, parseErr := time.Parse(time.RFC3339Nano, createdRaw)
		if parseErr != nil {
			return fmt.Errorf("parse browser login created_at: %w", parseErr)
		}
		expiresAt, parseErr := time.Parse(time.RFC3339Nano, expRaw)
		if parseErr != nil {
			return fmt.Errorf("parse browser login expires_at: %w", parseErr)
		}
		if state == WebQRStatePending && !now.Before(expiresAt) {
			if _, execErr := conn.ExecContext(txCtx, `
				UPDATE app_web_qr_login
				SET state = 'expired', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
				WHERE login_id = ? AND state = 'pending'`, nowStr, loginID); execErr != nil {
				return fmt.Errorf("expire browser login: %w", execErr)
			}
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "browser login challenge has expired")
			return nil
		}
		if state != WebQRStatePending {
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "browser login challenge is no longer pending")
			return nil
		}

		matched := len(code) == len(storedCode) && subtle.ConstantTimeCompare([]byte(code), []byte(storedCode)) == 1
		if !matched {
			res, execErr := conn.ExecContext(txCtx, `
				UPDATE app_web_qr_login
				SET failed_attempts = failed_attempts + 1,
				    state = 'cancelled',
				    decided_at = ?
				WHERE login_id = ? AND state = 'pending'`,
				nowStr, loginID,
			)
			if execErr != nil {
				return fmt.Errorf("cancel browser login on wrong choice: %w", execErr)
			}
			affected, affErr := res.RowsAffected()
			if affErr != nil {
				return fmt.Errorf("cancel browser login rows affected: %w", affErr)
			}
			if affected != 1 {
				outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "browser login challenge is no longer pending")
				return nil
			}
			lockout, strikeErr := s.recordWebLoginStrikeTx(
				txCtx, WebLockoutScopeQRLogin, cmp.Or(clientNetwork, ipPrefix, WebWhereKindUnknown),
				now, WebQRLockoutWindow, WebQRLockoutDuration, WebQRLockoutMaxStrikes,
			)
			if strikeErr != nil {
				return strikeErr
			}
			outcomeErr = &WebQRWrongChoiceError{
				Lockout:        lockout,
				OwnerID:        ownerID,
				BrowserLabel:   browserLabel,
				WhereKind:      normalizeWhereKind(whereKind),
				ClientIPPrefix: ipPrefix,
				OccurredAt:     now,
				cause:          fault.New(ErrorCodeWrongChoice, "verification choice does not match"),
			}
			return nil
		}

		res, execErr := conn.ExecContext(txCtx, `
			UPDATE app_web_qr_login
			SET state = 'approved',
			    approved_by_device_id = ?,
			    approved_owner_id = ?,
			    decided_at = ?
			WHERE login_id = ? AND state = 'pending' AND expires_at > ?`,
			deviceID, ownerID, nowStr, loginID, nowStr,
		)
		if execErr != nil {
			return fmt.Errorf("approve browser login: %w", execErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return fmt.Errorf("approve browser login rows affected: %w", affErr)
		}
		if affected != 1 {
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "browser login challenge is no longer pending")
			return nil
		}
		out = &WebQRLoginView{
			LoginID:        loginID,
			State:          WebQRStateApproved,
			BrowserLabel:   browserLabel,
			WhereKind:      normalizeWhereKind(whereKind),
			ClientIPPrefix: ipPrefix,
			Stay:           stayInt == 1,
			Choices:        decodeChoicesJSON(choicesJSON),
			CreatedAt:      createdAt,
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

func (s *Store) RejectWebBrowserLogin(ctx context.Context, loginID, deviceID, sessionID string) (*WebQRLoginView, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	loginID = strings.TrimSpace(loginID)
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	sessionID = strings.TrimSpace(sessionID)
	if loginID == "" || deviceID == "" || sessionID == "" {
		return nil, invalidArg("login_id, device_id, and session_id are required")
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)

	var out *WebQRLoginView
	var outcomeErr error
	txErr := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var (
			state, browserLabel, whereKind, ipPrefix, choicesJSON        string
			clientNetwork, targetDevID, targetSessID, createdRaw, expRaw string
			stayInt                                                      int
		)
		err := conn.QueryRowContext(txCtx, `
			SELECT state, browser_label, where_kind, client_ip_prefix, choices_json,
			       stay, client_network, target_device_id, target_session_id, created_at, expires_at
			FROM app_web_qr_login
			WHERE login_id = ?`, loginID).Scan(
			&state, &browserLabel, &whereKind, &ipPrefix, &choicesJSON,
			&stayInt, &clientNetwork, &targetDevID, &targetSessID, &createdRaw, &expRaw,
		)
		if errors.Is(err, sql.ErrNoRows) {
			outcomeErr = fault.New(ErrorCodeNotFound, "browser login challenge not found")
			return nil
		}
		if err != nil {
			return fmt.Errorf("read browser login for reject: %w", err)
		}
		if targetSessID == "" || targetDevID == "" || targetSessID != sessionID || targetDevID != deviceID {
			outcomeErr = fault.New(ErrorCodeBrowserLoginForbidden, "browser login rejection is restricted to the originating session")
			return nil
		}
		createdAt, parseErr := time.Parse(time.RFC3339Nano, createdRaw)
		if parseErr != nil {
			return fmt.Errorf("parse browser login created_at: %w", parseErr)
		}
		expiresAt, parseErr := time.Parse(time.RFC3339Nano, expRaw)
		if parseErr != nil {
			return fmt.Errorf("parse browser login expires_at: %w", parseErr)
		}
		if state == WebQRStatePending && !now.Before(expiresAt) {
			if _, execErr := conn.ExecContext(txCtx, `
				UPDATE app_web_qr_login
				SET state = 'expired', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
				WHERE login_id = ? AND state = 'pending'`, nowStr, loginID); execErr != nil {
				return fmt.Errorf("expire browser login: %w", execErr)
			}
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "browser login challenge has expired")
			return nil
		}
		if state != WebQRStatePending {
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "browser login challenge is no longer pending")
			return nil
		}
		res, execErr := conn.ExecContext(txCtx, `
			UPDATE app_web_qr_login
			SET state = 'rejected', decided_at = ?
			WHERE login_id = ? AND state = 'pending' AND expires_at > ?`,
			nowStr, loginID, nowStr,
		)
		if execErr != nil {
			return fmt.Errorf("reject browser login: %w", execErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return fmt.Errorf("reject browser login rows affected: %w", affErr)
		}
		if affected != 1 {
			outcomeErr = fault.New(ErrorCodeQRLoginNotPending, "browser login challenge is no longer pending")
			return nil
		}
		lockout, strikeErr := s.recordWebLoginStrikeTx(
			txCtx, WebLockoutScopeQRLogin, cmp.Or(clientNetwork, ipPrefix, WebWhereKindUnknown),
			now, WebQRLockoutWindow, WebQRLockoutDuration, WebQRLockoutMaxStrikes,
		)
		if strikeErr != nil {
			return strikeErr
		}
		out = &WebQRLoginView{
			LoginID:        loginID,
			State:          WebQRStateRejected,
			BrowserLabel:   browserLabel,
			WhereKind:      normalizeWhereKind(whereKind),
			ClientIPPrefix: ipPrefix,
			Stay:           stayInt == 1,
			Choices:        decodeChoicesJSON(choicesJSON),
			CreatedAt:      createdAt,
			ExpiresAt:      expiresAt,
			ClientNetwork:  clientNetwork,
			Lockout:        lockout,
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

func (s *Store) insertEphemeralWebDeviceAndSessionTx(
	txCtx context.Context,
	ownerID, browserLabel, uaSHA, ipPrefix, loginMethod string,
	stay bool,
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
	sessIdleExp, sessMaxExp := s.computeWebSessionExpiries(now, stay)
	devIdleExp := now.Add(s.deviceIdleExpiry)
	if stay && devIdleExp.Before(sessMaxExp) {
		devIdleExp = sessMaxExp
	}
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
	stayInt := 0
	if stay {
		stayInt = 1
	}

	if _, err := conn.ExecContext(txCtx, `
		INSERT INTO app_web_session (
			session_sha256, session_id, device_id, owner_id, csrf_sha256, user_agent_sha256,
			browser_label, client_ip_prefix, login_method, stay, revoked_by_label,
			created_at, last_seen_at, idle_expires_at, expires_at, revoked_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?, '')`,
		sessionSHA, sessionID, deviceID, ownerID, csrfSHA, uaSHA,
		devName, ipPrefix, loginMethod, stayInt,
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
			Stay:           stay,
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
		       s.browser_label, s.client_ip_prefix, s.login_method, s.stay,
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
		var stayInt int
		var createdRaw, lastSeenRaw, idleExpRaw, expRaw string
		if scanErr := rows.Scan(
			&sess.SessionSHA256, &sess.SessionID, &sess.DeviceID, &sess.OwnerID, &sess.CSRFSHA256,
			&sess.BrowserLabel, &sess.ClientIPPrefix, &sess.LoginMethod, &stayInt,
			&createdRaw, &lastSeenRaw, &idleExpRaw, &expRaw,
		); scanErr != nil {
			return nil, fmt.Errorf("scan active web session: %w", scanErr)
		}
		sess.Stay = stayInt == 1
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
	return s.RevokeWebSessionByIDWithActor(ctx, ownerID, sessionID, "", hasPasskey)
}

func (s *Store) RevokeWebSessionByIDWithActor(
	ctx context.Context,
	ownerID, sessionID, revokedByLabel string,
	hasPasskey func(ctx context.Context, deviceID string) (bool, error),
) (*RevokedWebSession, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	ownerID = strings.TrimSpace(ownerID)
	sessionID = strings.TrimSpace(sessionID)
	revokedByLabel = strings.TrimSpace(revokedByLabel)
	if ownerID == "" || sessionID == "" {
		return nil, invalidArg("owner_id and session_id are required")
	}
	checker := hasPasskey
	if checker == nil {
		checker = s.hasPasskeyEnrolled
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)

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
				SET revoked_at = ?,
				    revoked_by_label = CASE WHEN revoked_by_label = '' THEN ? ELSE revoked_by_label END
				WHERE session_id = ? AND owner_id = ? AND revoked_at = ''`,
				nowStr, revokedByLabel, sessionID, ownerID,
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
			ByDeviceLabel: revokedByLabel,
			RevokedAt:     now,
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
	return s.RevokeOtherWebSessionsWithActor(ctx, ownerID, keepSessionSHA256, "", hasPasskey)
}

func (s *Store) RevokeOtherWebSessionsWithActor(
	ctx context.Context,
	ownerID, keepSessionSHA256, revokedByLabel string,
	hasPasskey func(ctx context.Context, deviceID string) (bool, error),
) ([]RevokedWebSession, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	ownerID = strings.TrimSpace(ownerID)
	revokedByLabel = strings.TrimSpace(revokedByLabel)
	if ownerID == "" {
		return nil, invalidArg("owner_id is required")
	}
	checker := hasPasskey
	if checker == nil {
		checker = s.hasPasskeyEnrolled
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)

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
			item.ByDeviceLabel = revokedByLabel
			item.RevokedAt = now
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
			SET revoked_at = ?,
			    revoked_by_label = CASE WHEN revoked_by_label = '' THEN ? ELSE revoked_by_label END
			WHERE owner_id = ?
			  AND revoked_at = ''
			  AND (? = '' OR session_sha256 <> ?)`,
			nowStr, revokedByLabel, ownerID, keepSessionSHA256, keepSessionSHA256,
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
