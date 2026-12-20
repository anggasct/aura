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
	WebSessionMaxTTL        = 7 * 24 * time.Hour
	WebSessionIdleTTL       = 12 * time.Hour
	WebSessionMaxAgeSeconds = int(WebSessionMaxTTL / time.Second)
	WebAuthChallengeTTL     = 120 * time.Second
	webSessionCSRFDomain    = "aura-web-csrf-v1:"
)

type WebSession struct {
	SessionSHA256 string    `json:"-"`
	DeviceID      string    `json:"device_id"`
	OwnerID       string    `json:"owner_id"`
	CSRFSHA256    string    `json:"-"`
	CreatedAt     time.Time `json:"created_at"`
	LastSeenAt    time.Time `json:"last_seen_at"`
	IdleExpiresAt time.Time `json:"idle_expires_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	RevokedAt     time.Time `json:"revoked_at,omitempty"`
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
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	if deviceID == "" {
		return nil, invalidArg("device_id is required")
	}

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, fmt.Errorf("generate web session token: %w", err)
	}
	sessionToken := base64.RawURLEncoding.EncodeToString(raw[:])
	csrfToken := DeriveWebSessionCSRF(sessionToken)
	sessionSHA := sha256Hex(sessionToken)
	csrfSHA := sha256Hex(csrfToken)
	uaSHA := ""
	if trimmedUA := strings.TrimSpace(userAgent); trimmedUA != "" {
		uaSHA = sha256Hex(trimmedUA)
	}

	now := s.nowUTC()
	idleExp := now.Add(WebSessionIdleTTL)
	maxExp := now.Add(WebSessionMaxTTL)
	nowStr := formatUTCNano(now)

	var out WebSession
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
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
		if !now.Before(dev.IdleExpiresAt) {
			return fault.New(ErrorCodeDeviceIdleExpired, "device session is idle-expired")
		}
		if dev.Platform != PlatformWeb {
			return invalidArg("web session requires platform web device")
		}
		if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			INSERT INTO app_web_session (
				session_sha256, device_id, owner_id, csrf_sha256, user_agent_sha256,
				created_at, last_seen_at, idle_expires_at, expires_at, revoked_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '')`,
			sessionSHA, dev.ID, dev.OwnerID, csrfSHA, uaSHA,
			nowStr, nowStr, formatUTCNano(idleExp), formatUTCNano(maxExp),
		); execErr != nil {
			return fmt.Errorf("insert web session: %w", execErr)
		}
		out = WebSession{
			SessionSHA256: sessionSHA,
			DeviceID:      dev.ID,
			OwnerID:       dev.OwnerID,
			CSRFSHA256:    csrfSHA,
			CreatedAt:     now,
			LastSeenAt:    now,
			IdleExpiresAt: idleExp,
			ExpiresAt:     maxExp,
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

func (s *Store) AuthenticateWebSession(ctx context.Context, sessionToken string) (*AuthenticatedWebSession, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	sessionToken = strings.TrimSpace(sessionToken)
	if sessionToken == "" {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "web session cookie is missing")
	}
	sessionSHA := sha256Hex(sessionToken)
	now := s.nowUTC()

	var sess WebSession
	var createdRaw, lastSeenRaw, idleExpRaw, expRaw, revokedRaw string
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT session_sha256, device_id, owner_id, csrf_sha256,
		       created_at, last_seen_at, idle_expires_at, expires_at, revoked_at
		FROM app_web_session
		WHERE session_sha256 = ?`, sessionSHA).Scan(
		&sess.SessionSHA256, &sess.DeviceID, &sess.OwnerID, &sess.CSRFSHA256,
		&createdRaw, &lastSeenRaw, &idleExpRaw, &expRaw, &revokedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "invalid web session")
	}
	if err != nil {
		return nil, fmt.Errorf("lookup web session: %w", err)
	}
	if revokedRaw != "" {
		return nil, fault.New(ErrorCodeDeviceRevoked, "web session has been revoked")
	}

	var parseErr error
	if sess.CreatedAt, parseErr = time.Parse(time.RFC3339Nano, createdRaw); parseErr != nil {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "corrupt web session timestamp")
	}
	if sess.LastSeenAt, parseErr = time.Parse(time.RFC3339Nano, lastSeenRaw); parseErr != nil {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "corrupt web session timestamp")
	}
	if sess.IdleExpiresAt, parseErr = time.Parse(time.RFC3339Nano, idleExpRaw); parseErr != nil {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "corrupt web session timestamp")
	}
	if sess.ExpiresAt, parseErr = time.Parse(time.RFC3339Nano, expRaw); parseErr != nil {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "corrupt web session timestamp")
	}
	if !now.Before(sess.ExpiresAt) || !now.Before(sess.IdleExpiresAt) {
		return nil, fault.New(ErrorCodeDeviceIdleExpired, "web session has expired")
	}

	dev, err := s.CheckAndTouchDevice(ctx, sess.DeviceID)
	if err != nil {
		return nil, err
	}
	if dev.Platform != PlatformWeb {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "web session device platform mismatch")
	}

	if now.Sub(sess.LastSeenAt) >= lastSeenThrottleWindow {
		nextIdle := now.Add(WebSessionIdleTTL)
		if nextIdle.After(sess.ExpiresAt) {
			nextIdle = sess.ExpiresAt
		}
		if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
			UPDATE app_web_session
			SET last_seen_at = ?, idle_expires_at = ?
			WHERE session_sha256 = ? AND revoked_at = ''`,
			formatUTCNano(now), formatUTCNano(nextIdle), sessionSHA,
		); err != nil {
			return nil, fmt.Errorf("touch web session: %w", err)
		}
		sess.LastSeenAt = now
		sess.IdleExpiresAt = nextIdle
	}

	return &AuthenticatedWebSession{
		Device:  dev,
		Session: sess,
	}, nil
}

func (s *Store) RevokeWebSession(ctx context.Context, sessionToken string) (string, error) {
	if s == nil || s.db == nil {
		return "", invalidArg("app device store requires a database")
	}
	sessionToken = strings.TrimSpace(sessionToken)
	if sessionToken == "" {
		return "", invalidArg("session token is required")
	}
	sessionSHA := sha256Hex(sessionToken)
	nowStr := formatUTCNano(s.nowUTC())
	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE app_web_session
		SET revoked_at = ?
		WHERE session_sha256 = ? AND revoked_at = ''`, nowStr, sessionSHA); err != nil {
		return "", fmt.Errorf("revoke web session: %w", err)
	}
	return sessionSHA, nil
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
