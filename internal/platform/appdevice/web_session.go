package appdevice

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	DefaultWebSessionStayDays   = 30
	DefaultWebSessionMaxDays    = 180
	WebSessionStayFalseMaxTTL   = 12 * time.Hour
	WebSessionMaxTTL            = DefaultWebSessionMaxDays * 24 * time.Hour
	WebSessionIdleTTL           = DefaultWebSessionStayDays * 24 * time.Hour
	WebSessionMaxAgeSeconds     = int(WebSessionMaxTTL / time.Second)
	WebSessionScrubRetention    = 7 * 24 * time.Hour
	WebLockoutScrubRetention    = 1 * time.Hour
	WebAuthChallengeTTL         = 120 * time.Second
	WebBrowserLoginChallengeTTL = 60 * time.Second
	webSessionCSRFDomain        = "aura-web-csrf-v1:"
	webBrowserLoginPrefix       = "browser_login:"
)

type WebSession struct {
	SessionSHA256  string    `json:"-"`
	SessionID      string    `json:"session_id"`
	DeviceID       string    `json:"device_id"`
	OwnerID        string    `json:"owner_id"`
	CSRFSHA256     string    `json:"-"`
	BrowserLabel   string    `json:"browser_label"`
	ClientIPPrefix string    `json:"client_ip_prefix"`
	LoginMethod    string    `json:"login_method"`
	Stay           bool      `json:"stay"`
	RevokedByLabel string    `json:"revoked_by_label,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	LastSeenAt     time.Time `json:"last_seen_at"`
	IdleExpiresAt  time.Time `json:"idle_expires_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	RevokedAt      time.Time `json:"revoked_at,omitempty"`
}

type WebSessionCreateOptions struct {
	DeviceID         string
	UserAgent        string
	BrowserLabel     string
	ClientIPPrefix   string
	LoginMethod      string
	Stay             bool
	ExemptDeviceIdle bool
}

type RevokedWebSession struct {
	SessionID     string
	SessionSHA256 string
	DeviceID      string
	DeviceRevoked bool
	ByDeviceLabel string
	RevokedAt     time.Time
}

type CreatedWebSession struct {
	SessionToken string
	CSRFToken    string
	Session      WebSession
}

type AuthenticatedWebSession struct {
	Device  *Device
	Session WebSession
}

type WebAuthChallenge struct {
	ChallengeB64 string    `json:"challenge"`
	DeviceID     string    `json:"device_id,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
	CreatedAt    time.Time `json:"created_at"`
}

func (s *Store) webSessionTTLs() (stayTTL, maxTTL time.Duration) {
	stayDays := DefaultWebSessionStayDays
	maxDays := DefaultWebSessionMaxDays
	if s != nil && s.webSessionPolicy != nil {
		sd, md := s.webSessionPolicy()
		if sd > 0 {
			stayDays = sd
		}
		if md > 0 {
			maxDays = md
		}
	}
	if maxDays < stayDays {
		maxDays = stayDays
	}
	return time.Duration(stayDays) * 24 * time.Hour, time.Duration(maxDays) * 24 * time.Hour
}

func (s *Store) computeWebSessionExpiries(now time.Time, stay bool) (idleExp, maxExp time.Time) {
	if !stay {
		maxExp = now.Add(WebSessionStayFalseMaxTTL)
		return maxExp, maxExp
	}
	stayTTL, maxTTL := s.webSessionTTLs()
	idleExp = now.Add(stayTTL)
	maxExp = now.Add(maxTTL)
	if idleExp.After(maxExp) {
		idleExp = maxExp
	}
	return idleExp, maxExp
}

func DeriveWebSessionCSRF(sessionToken string) string {
	sum := sha256.Sum256([]byte(webSessionCSRFDomain + sessionToken))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func VerifyWebSessionCSRF(sess *WebSession, csrfToken string) bool {
	if sess == nil || strings.TrimSpace(csrfToken) == "" {
		return false
	}
	return constantTimeHexEqual(sha256Hex(strings.TrimSpace(csrfToken)), sess.CSRFSHA256)
}

func (s *Store) CreateWebSession(ctx context.Context, deviceID, userAgent string) (*CreatedWebSession, error) {
	return s.CreateWebSessionWithMeta(ctx, &WebSessionCreateOptions{
		DeviceID:    deviceID,
		UserAgent:   userAgent,
		LoginMethod: WebLoginMethodPair,
	})
}

func (s *Store) CreateWebSessionWithMeta(ctx context.Context, opts *WebSessionCreateOptions) (*CreatedWebSession, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	if opts == nil {
		return nil, invalidArg("web session create options are required")
	}
	deviceID := strings.ToLower(strings.TrimSpace(opts.DeviceID))
	if deviceID == "" {
		return nil, invalidArg("device_id is required")
	}
	loginMethod, err := normalizeWebLoginMethod(opts.LoginMethod)
	if err != nil {
		return nil, err
	}

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, fmt.Errorf("generate web session token: %w", err)
	}
	sessionID, err := randomBase32Lower(16)
	if err != nil {
		return nil, err
	}
	sessionToken := base64.RawURLEncoding.EncodeToString(raw[:])
	csrfToken := DeriveWebSessionCSRF(sessionToken)
	sessionSHA := sha256Hex(sessionToken)
	csrfSHA := sha256Hex(csrfToken)
	uaSHA := ""
	if trimmedUA := strings.TrimSpace(opts.UserAgent); trimmedUA != "" {
		uaSHA = sha256Hex(trimmedUA)
	}
	browserLabel := strings.TrimSpace(opts.BrowserLabel)
	if browserLabel == "" {
		browserLabel = FormatBrowserLabel(opts.UserAgent)
	} else {
		browserLabel = sanitizeBrowserLabel(browserLabel)
	}
	clientIPPrefix := strings.TrimSpace(opts.ClientIPPrefix)

	now := s.nowUTC()
	idleExp, maxExp := s.computeWebSessionExpiries(now, opts.Stay)
	nowStr := formatUTCNano(now)
	stayInt := 0
	if opts.Stay {
		stayInt = 1
	}

	var out WebSession
	err = dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		dev, found, getErr := s.getDeviceTx(txCtx, deviceID)
		if getErr != nil {
			return getErr
		}
		if !found {
			return fault.New(ErrorCodeNotFound, "device not found")
		}
		if !dev.RevokedAt.IsZero() {
			return fault.New(ErrorCodeDeviceRevoked, "device is revoked")
		}
		if dev.Platform != PlatformWeb {
			return invalidArg("web session requires platform web device")
		}
		if opts.ExemptDeviceIdle {
			if !now.Before(dev.IdleExpiresAt) {
				enrolled := false
				if s.hasPasskeyEnrolled != nil {
					var checkErr error
					enrolled, checkErr = s.hasPasskeyEnrolled(txCtx, dev.ID)
					if checkErr != nil {
						return fmt.Errorf("check passkey enrollment: %w", checkErr)
					}
				}
				if !enrolled {
					return fault.New(ErrorCodeDeviceIdleExpired, "device session is idle-expired")
				}
			}
		} else if !now.Before(dev.IdleExpiresAt) {
			return fault.New(ErrorCodeDeviceIdleExpired, "device session is idle-expired")
		}
		if _, execErr := conn.ExecContext(txCtx, `
			INSERT INTO app_web_session (
				session_sha256, session_id, device_id, owner_id, csrf_sha256, user_agent_sha256,
				browser_label, client_ip_prefix, login_method, stay, revoked_by_label,
				created_at, last_seen_at, idle_expires_at, expires_at, revoked_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?, '')`,
			sessionSHA, sessionID, dev.ID, dev.OwnerID, csrfSHA, uaSHA,
			browserLabel, clientIPPrefix, loginMethod, stayInt,
			nowStr, nowStr, formatUTCNano(idleExp), formatUTCNano(maxExp),
		); execErr != nil {
			return fmt.Errorf("insert web session: %w", execErr)
		}
		if opts.ExemptDeviceIdle || (opts.Stay && dev.IdleExpiresAt.Before(maxExp)) {
			nextDevIdle := now.Add(s.deviceIdleExpiry)
			if nextDevIdle.Before(maxExp) {
				nextDevIdle = maxExp
			}
			if !opts.ExemptDeviceIdle && nextDevIdle.Before(dev.IdleExpiresAt) {
				nextDevIdle = dev.IdleExpiresAt
			}
			if _, updErr := conn.ExecContext(txCtx, `
				UPDATE app_device
				SET last_seen_at = ?, idle_expires_at = ?
				WHERE id = ? AND revoked_at = ''`,
				nowStr, formatUTCNano(nextDevIdle), dev.ID,
			); updErr != nil {
				return fmt.Errorf("refresh web device expiry: %w", updErr)
			}
		}
		out = WebSession{
			SessionSHA256:  sessionSHA,
			SessionID:      sessionID,
			DeviceID:       dev.ID,
			OwnerID:        dev.OwnerID,
			CSRFSHA256:     csrfSHA,
			BrowserLabel:   browserLabel,
			ClientIPPrefix: clientIPPrefix,
			LoginMethod:    loginMethod,
			Stay:           opts.Stay,
			CreatedAt:      now,
			LastSeenAt:     now,
			IdleExpiresAt:  idleExp,
			ExpiresAt:      maxExp,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &CreatedWebSession{
		SessionToken: sessionToken,
		CSRFToken:    csrfToken,
		Session:      out,
	}, nil
}

func (s *Store) lookupWebSession(ctx context.Context, sessionToken string) (WebSession, time.Time, error) {
	sessionToken = strings.TrimSpace(sessionToken)
	if sessionToken == "" {
		return WebSession{}, time.Time{}, fault.New(ErrorCodeDeviceUnauthorized, "web session cookie is missing")
	}
	sessionSHA := sha256Hex(sessionToken)
	now := s.nowUTC()

	var sess WebSession
	var stayInt int
	var createdRaw, lastSeenRaw, idleExpRaw, expRaw, revokedRaw string
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT session_sha256, session_id, device_id, owner_id, csrf_sha256,
		       browser_label, client_ip_prefix, login_method, stay, revoked_by_label,
		       created_at, last_seen_at, idle_expires_at, expires_at, revoked_at
		FROM app_web_session
		WHERE session_sha256 = ?`, sessionSHA).Scan(
		&sess.SessionSHA256, &sess.SessionID, &sess.DeviceID, &sess.OwnerID, &sess.CSRFSHA256,
		&sess.BrowserLabel, &sess.ClientIPPrefix, &sess.LoginMethod, &stayInt, &sess.RevokedByLabel,
		&createdRaw, &lastSeenRaw, &idleExpRaw, &expRaw, &revokedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return WebSession{}, time.Time{}, fault.New(ErrorCodeDeviceUnauthorized, "invalid web session")
	}
	if err != nil {
		return WebSession{}, time.Time{}, fmt.Errorf("lookup web session: %w", err)
	}
	if revokedRaw != "" {
		return WebSession{}, time.Time{}, fault.New(ErrorCodeDeviceRevoked, "web session has been revoked")
	}
	sess.Stay = stayInt == 1

	var parseErr error
	if sess.CreatedAt, parseErr = time.Parse(time.RFC3339Nano, createdRaw); parseErr != nil {
		return WebSession{}, time.Time{}, fault.New(ErrorCodeDeviceUnauthorized, "corrupt web session timestamp")
	}
	if sess.LastSeenAt, parseErr = time.Parse(time.RFC3339Nano, lastSeenRaw); parseErr != nil {
		return WebSession{}, time.Time{}, fault.New(ErrorCodeDeviceUnauthorized, "corrupt web session timestamp")
	}
	if sess.IdleExpiresAt, parseErr = time.Parse(time.RFC3339Nano, idleExpRaw); parseErr != nil {
		return WebSession{}, time.Time{}, fault.New(ErrorCodeDeviceUnauthorized, "corrupt web session timestamp")
	}
	if sess.ExpiresAt, parseErr = time.Parse(time.RFC3339Nano, expRaw); parseErr != nil {
		return WebSession{}, time.Time{}, fault.New(ErrorCodeDeviceUnauthorized, "corrupt web session timestamp")
	}
	if !now.Before(sess.ExpiresAt) || !now.Before(sess.IdleExpiresAt) {
		return WebSession{}, time.Time{}, fault.New(ErrorCodeDeviceIdleExpired, "web session has expired")
	}
	return sess, now, nil
}

func (s *Store) ValidateWebSession(ctx context.Context, sessionToken string) (*AuthenticatedWebSession, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	sess, now, err := s.lookupWebSession(ctx, sessionToken)
	if err != nil {
		return nil, err
	}
	dev, found, err := s.GetDevice(ctx, sess.DeviceID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "unknown device")
	}
	if !dev.Active() {
		return nil, fault.New(ErrorCodeDeviceRevoked, "device has been revoked")
	}
	if !now.Before(dev.IdleExpiresAt) {
		return nil, fault.New(ErrorCodeDeviceIdleExpired, "device session has expired due to inactivity")
	}
	if dev.Platform != PlatformWeb {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "web session device platform mismatch")
	}
	return &AuthenticatedWebSession{
		Device:  dev,
		Session: sess,
	}, nil
}

func (s *Store) AuthenticateWebSession(ctx context.Context, sessionToken string) (*AuthenticatedWebSession, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	sess, now, err := s.lookupWebSession(ctx, sessionToken)
	if err != nil {
		return nil, err
	}
	dev, err := s.CheckAndTouchDevice(ctx, sess.DeviceID)
	if err != nil {
		return nil, err
	}
	if dev.Platform != PlatformWeb {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "web session device platform mismatch")
	}

	if now.Sub(sess.LastSeenAt) >= lastSeenThrottleWindow {
		conn := dbsqlite.Conn(ctx, s.db)
		if sess.Stay {
			stayTTL, _ := s.webSessionTTLs()
			nextIdle := now.Add(stayTTL)
			if nextIdle.After(sess.ExpiresAt) {
				nextIdle = sess.ExpiresAt
			}
			if _, err := conn.ExecContext(ctx, `
				UPDATE app_web_session
				SET last_seen_at = ?, idle_expires_at = ?
				WHERE session_sha256 = ? AND revoked_at = ''`,
				formatUTCNano(now), formatUTCNano(nextIdle), sess.SessionSHA256,
			); err != nil {
				return nil, fmt.Errorf("touch web session: %w", err)
			}
			sess.IdleExpiresAt = nextIdle
			if dev.IdleExpiresAt.Before(sess.ExpiresAt) {
				if _, err := conn.ExecContext(ctx, `
					UPDATE app_device
					SET idle_expires_at = ?
					WHERE id = ? AND revoked_at = '' AND idle_expires_at < ?`,
					formatUTCNano(sess.ExpiresAt), dev.ID, formatUTCNano(sess.ExpiresAt),
				); err != nil {
					return nil, fmt.Errorf("extend web device idle expiry: %w", err)
				}
				dev.IdleExpiresAt = sess.ExpiresAt
			}
		} else {
			if _, err := conn.ExecContext(ctx, `
				UPDATE app_web_session
				SET last_seen_at = ?
				WHERE session_sha256 = ? AND revoked_at = ''`,
				formatUTCNano(now), sess.SessionSHA256,
			); err != nil {
				return nil, fmt.Errorf("touch short web session: %w", err)
			}
		}
		sess.LastSeenAt = now
	}

	return &AuthenticatedWebSession{
		Device:  dev,
		Session: sess,
	}, nil
}

func (s *Store) RevokeWebSession(ctx context.Context, sessionToken string) (string, error) {
	revoked, err := s.RevokeWebSessionWithCleanup(ctx, sessionToken, nil)
	if err != nil {
		return "", err
	}
	return revoked.SessionSHA256, nil
}

func (s *Store) RevokeWebSessionWithCleanup(
	ctx context.Context,
	sessionToken string,
	hasPasskey func(ctx context.Context, deviceID string) (bool, error),
) (*RevokedWebSession, error) {
	return s.RevokeWebSessionWithCleanupActor(ctx, sessionToken, "", hasPasskey)
}

func (s *Store) RevokeWebSessionWithCleanupActor(
	ctx context.Context,
	sessionToken string,
	revokedByLabel string,
	hasPasskey func(ctx context.Context, deviceID string) (bool, error),
) (*RevokedWebSession, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	sessionToken = strings.TrimSpace(sessionToken)
	if sessionToken == "" {
		return nil, invalidArg("session token is required")
	}
	checker := hasPasskey
	if checker == nil {
		checker = s.hasPasskeyEnrolled
	}
	sessionSHA := sha256Hex(sessionToken)
	now := s.nowUTC()
	nowStr := formatUTCNano(now)
	revokedByLabel = strings.TrimSpace(revokedByLabel)

	var out *RevokedWebSession
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var sessionID, deviceID, loginMethod string
		err := conn.QueryRowContext(txCtx, `
			SELECT session_id, device_id, login_method
			FROM app_web_session
			WHERE session_sha256 = ?`, sessionSHA).Scan(&sessionID, &deviceID, &loginMethod)
		if errors.Is(err, sql.ErrNoRows) {
			out = &RevokedWebSession{SessionSHA256: sessionSHA, ByDeviceLabel: revokedByLabel, RevokedAt: now}
			return nil
		}
		if err != nil {
			return fmt.Errorf("lookup web session for revoke: %w", err)
		}
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE app_web_session
			SET revoked_at = ?,
			    revoked_by_label = CASE WHEN revoked_by_label = '' THEN ? ELSE revoked_by_label END
			WHERE session_sha256 = ? AND revoked_at = ''`, nowStr, revokedByLabel, sessionSHA); execErr != nil {
			return fmt.Errorf("revoke web session: %w", execErr)
		}
		deviceRevoked := false
		if loginMethod == WebLoginMethodQR || loginMethod == WebLoginMethodCLI || loginMethod == WebLoginMethodBrowser {
			var cleanErr error
			deviceRevoked, cleanErr = s.maybeRevokeEphemeralWebDeviceTx(txCtx, deviceID, nowStr, checker)
			if cleanErr != nil {
				return cleanErr
			}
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

func (s *Store) RevokeDeviceWebSessions(ctx context.Context, deviceID string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, invalidArg("app device store requires a database")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	if deviceID == "" {
		return 0, invalidArg("device_id is required")
	}
	nowStr := formatUTCNano(s.nowUTC())
	res, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE app_web_session
		SET revoked_at = ?
		WHERE device_id = ? AND revoked_at = ''`, nowStr, deviceID)
	if err != nil {
		return 0, fmt.Errorf("revoke device web sessions: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("revoke device web sessions rows affected: %w", err)
	}
	return affected, nil
}

func (s *Store) IssueWebAuthChallenge(ctx context.Context, deviceID string) (*WebAuthChallenge, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	if strings.HasPrefix(deviceID, webBrowserLoginPrefix) {
		return nil, invalidArg("reserved web auth challenge device prefix")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, fmt.Errorf("generate web auth challenge: %w", err)
	}
	challengeB64 := base64.RawURLEncoding.EncodeToString(raw[:])
	now := s.nowUTC()
	expiresAt := now.Add(WebAuthChallengeTTL)
	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO app_web_auth_challenge (challenge_b64, device_id, expires_at, consumed_at, created_at)
		VALUES (?, ?, ?, '', ?)`,
		challengeB64, deviceID, formatUTCNano(expiresAt), formatUTCNano(now),
	); err != nil {
		return nil, fmt.Errorf("insert web auth challenge: %w", err)
	}
	return &WebAuthChallenge{
		ChallengeB64: challengeB64,
		DeviceID:     deviceID,
		ExpiresAt:    expiresAt,
		CreatedAt:    now,
	}, nil
}

func (s *Store) ConsumeWebAuthChallenge(ctx context.Context, challengeB64 string) (*WebAuthChallenge, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	challengeB64 = strings.TrimSpace(challengeB64)
	if len(challengeB64) < 32 {
		return nil, fault.New(ErrorCodeUnlockProofInvalid, "invalid web auth challenge")
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)

	var out WebAuthChallenge
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var deviceID, expiresRaw, consumedAt, createdRaw string
		err := conn.QueryRowContext(txCtx, `
			SELECT device_id, expires_at, consumed_at, created_at
			FROM app_web_auth_challenge
			WHERE challenge_b64 = ?`, challengeB64).Scan(&deviceID, &expiresRaw, &consumedAt, &createdRaw)
		if errors.Is(err, sql.ErrNoRows) {
			return fault.New(ErrorCodeUnlockProofInvalid, "web auth challenge not found")
		}
		if err != nil {
			return fmt.Errorf("lookup web auth challenge: %w", err)
		}
		if strings.HasPrefix(deviceID, webBrowserLoginPrefix) {
			return fault.New(ErrorCodeUnlockProofInvalid, "web auth challenge domain mismatch")
		}
		if consumedAt != "" {
			return fault.New(ErrorCodeUnlockProofInvalid, "web auth challenge already consumed")
		}
		expiresAt, parseErr := time.Parse(time.RFC3339Nano, expiresRaw)
		if parseErr != nil || !now.Before(expiresAt) {
			return fault.New(ErrorCodeUnlockProofInvalid, "web auth challenge has expired")
		}
		createdAt, parseErr := time.Parse(time.RFC3339Nano, createdRaw)
		if parseErr != nil {
			return fault.New(ErrorCodeUnlockProofInvalid, "corrupt web auth challenge timestamp")
		}
		res, execErr := conn.ExecContext(txCtx, `
			UPDATE app_web_auth_challenge
			SET consumed_at = ?
			WHERE challenge_b64 = ? AND consumed_at = '' AND expires_at > ?`,
			nowStr, challengeB64, nowStr,
		)
		if execErr != nil {
			return fmt.Errorf("consume web auth challenge: %w", execErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return fmt.Errorf("web auth challenge rows affected: %w", affErr)
		}
		if affected != 1 {
			return fault.New(ErrorCodeUnlockProofInvalid, "web auth challenge already consumed or expired")
		}
		out = WebAuthChallenge{
			ChallengeB64: challengeB64,
			DeviceID:     deviceID,
			ExpiresAt:    expiresAt,
			CreatedAt:    createdAt,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func browserLoginChallengeBinding(deviceID, sessionID string) string {
	return webBrowserLoginPrefix + strings.ToLower(strings.TrimSpace(deviceID)) + ":" + strings.TrimSpace(sessionID)
}

func (s *Store) IssueWebBrowserLoginChallenge(ctx context.Context, deviceID, sessionID string) (*WebAuthChallenge, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	sessionID = strings.TrimSpace(sessionID)
	if deviceID == "" || sessionID == "" {
		return nil, invalidArg("device_id and session_id are required")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, fmt.Errorf("generate browser login challenge: %w", err)
	}
	challengeB64 := base64.RawURLEncoding.EncodeToString(raw[:])
	now := s.nowUTC()
	expiresAt := now.Add(WebBrowserLoginChallengeTTL)
	binding := browserLoginChallengeBinding(deviceID, sessionID)
	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO app_web_auth_challenge (challenge_b64, device_id, expires_at, consumed_at, created_at)
		VALUES (?, ?, ?, '', ?)`,
		challengeB64, binding, formatUTCNano(expiresAt), formatUTCNano(now),
	); err != nil {
		return nil, fmt.Errorf("insert browser login challenge: %w", err)
	}
	return &WebAuthChallenge{
		ChallengeB64: challengeB64,
		DeviceID:     deviceID,
		ExpiresAt:    expiresAt,
		CreatedAt:    now,
	}, nil
}

func (s *Store) VerifyWebBrowserLoginChallenge(ctx context.Context, challengeB64, deviceID, sessionID string) error {
	if s == nil || s.db == nil {
		return invalidArg("app device store requires a database")
	}
	challengeB64 = strings.TrimSpace(challengeB64)
	if len(challengeB64) < 32 {
		return fault.New(ErrorCodeUnlockProofInvalid, "invalid browser login challenge")
	}
	now := s.nowUTC()
	expectedBinding := browserLoginChallengeBinding(deviceID, sessionID)
	var binding, expiresRaw, consumedAt string
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT device_id, expires_at, consumed_at
		FROM app_web_auth_challenge
		WHERE challenge_b64 = ?`, challengeB64).Scan(&binding, &expiresRaw, &consumedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return fault.New(ErrorCodeUnlockProofInvalid, "browser login challenge not found")
	}
	if err != nil {
		return fmt.Errorf("lookup browser login challenge: %w", err)
	}
	if binding != expectedBinding {
		return fault.New(ErrorCodeUnlockProofInvalid, "browser login challenge does not match caller session")
	}
	if consumedAt != "" {
		return fault.New(ErrorCodeUnlockProofInvalid, "browser login challenge already consumed")
	}
	expiresAt, parseErr := time.Parse(time.RFC3339Nano, expiresRaw)
	if parseErr != nil || !now.Before(expiresAt) {
		return fault.New(ErrorCodeUnlockProofInvalid, "browser login challenge has expired")
	}
	return nil
}

func (s *Store) ConsumeWebBrowserLoginChallenge(ctx context.Context, challengeB64, deviceID, sessionID string) error {
	if s == nil || s.db == nil {
		return invalidArg("app device store requires a database")
	}
	challengeB64 = strings.TrimSpace(challengeB64)
	if len(challengeB64) < 32 {
		return fault.New(ErrorCodeUnlockProofInvalid, "invalid browser login challenge")
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)
	expectedBinding := browserLoginChallengeBinding(deviceID, sessionID)
	return dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var binding, expiresRaw, consumedAt string
		err := conn.QueryRowContext(txCtx, `
			SELECT device_id, expires_at, consumed_at
			FROM app_web_auth_challenge
			WHERE challenge_b64 = ?`, challengeB64).Scan(&binding, &expiresRaw, &consumedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return fault.New(ErrorCodeUnlockProofInvalid, "browser login challenge not found")
		}
		if err != nil {
			return fmt.Errorf("lookup browser login challenge: %w", err)
		}
		if binding != expectedBinding {
			return fault.New(ErrorCodeUnlockProofInvalid, "browser login challenge does not match caller session")
		}
		if consumedAt != "" {
			return fault.New(ErrorCodeUnlockProofInvalid, "browser login challenge already consumed")
		}
		expiresAt, parseErr := time.Parse(time.RFC3339Nano, expiresRaw)
		if parseErr != nil || !now.Before(expiresAt) {
			return fault.New(ErrorCodeUnlockProofInvalid, "browser login challenge has expired")
		}
		res, execErr := conn.ExecContext(txCtx, `
			UPDATE app_web_auth_challenge
			SET consumed_at = ?
			WHERE challenge_b64 = ? AND device_id = ? AND consumed_at = '' AND expires_at > ?`,
			nowStr, challengeB64, expectedBinding, nowStr,
		)
		if execErr != nil {
			return fmt.Errorf("consume browser login challenge: %w", execErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return fmt.Errorf("browser login challenge rows affected: %w", affErr)
		}
		if affected != 1 {
			return fault.New(ErrorCodeUnlockProofInvalid, "browser login challenge already consumed or expired")
		}
		return nil
	})
}
