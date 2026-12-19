package configcontrol

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const SetupTokenTTL = 15 * time.Minute

type SetupClaimInput struct {
	SetupToken            string
	DeviceName            string
	Platform              string
	PublicKeyAlg          string
	PublicKeyB64          string
	RequestedCapabilities []string
}

type SetupClaimResult struct {
	Device     *appdevice.Device
	Credential string
}

func (s *Store) HasActiveOwnerDevice(ctx context.Context) (bool, error) {
	if s == nil || s.db == nil {
		return false, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	return hasActiveOwnerDeviceConn(ctx, dbsqlite.Conn(ctx, s.db))
}

func hasActiveOwnerDeviceConn(ctx context.Context, conn dbsqlite.Querier) (bool, error) {
	var count int
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM app_device
		WHERE principal_class = 'owner' AND revoked_at = ''`,
	).Scan(&count); err != nil {
		return false, wrapError(ErrorCodeUnavailable, "count active owner devices", err)
	}
	return count > 0, nil
}

func (s *Store) IssueSetupToken(ctx context.Context) (string, time.Time, error) {
	if s == nil || s.db == nil {
		return "", time.Time{}, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", time.Time{}, wrapError(ErrorCodeUnavailable, "generate setup token", err)
	}
	token := hex.EncodeToString(raw[:])
	tokenHash := sha256HexString(token)

	var expiresAt time.Time
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		claimed, err := hasActiveOwnerDeviceConn(txCtx, conn)
		if err != nil {
			return err
		}
		if claimed {
			return errorf(ErrorCodeSetupAlreadyClaimed, "server setup has already been claimed")
		}
		now := s.nowUTC()
		expiresAt = now.Add(SetupTokenTTL)
		_, _ = conn.ExecContext(txCtx, `DELETE FROM app_setup_token WHERE consumed_at <> '' OR expires_at <= ?`, formatUTCNano(now))
		if _, err := conn.ExecContext(txCtx, `
			INSERT INTO app_setup_token (token_sha256, expires_at, consumed_at, created_at)
			VALUES (?, ?, '', ?)`,
			tokenHash, formatUTCNano(expiresAt), formatUTCNano(now),
		); err != nil {
			return wrapError(ErrorCodeUnavailable, "persist setup token", err)
		}
		return nil
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return token, expiresAt, nil
}

func (s *Store) ClaimSetupOwner(ctx context.Context, devices *appdevice.Store, in *SetupClaimInput) (*SetupClaimResult, error) {
	if s == nil || s.db == nil {
		return nil, errorf(ErrorCodeUnavailable, "config store is unavailable")
	}
	if devices == nil {
		return nil, errorf(ErrorCodeUnavailable, "app device store is unavailable")
	}
	if in == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "setup claim input is required")
	}
	token := strings.TrimSpace(in.SetupToken)
	if token == "" {
		return nil, errorf(ErrorCodeSetupTokenInvalid, "setup_token is required")
	}
	tokenHash := sha256HexString(token)

	var out *SetupClaimResult
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		claimed, err := hasActiveOwnerDeviceConn(txCtx, conn)
		if err != nil {
			return err
		}
		if claimed {
			return errorf(ErrorCodeSetupAlreadyClaimed, "server setup has already been claimed")
		}

		var expiresRaw, consumedAt string
		err = conn.QueryRowContext(txCtx, `
			SELECT expires_at, consumed_at
			FROM app_setup_token
			WHERE token_sha256 = ?`, tokenHash,
		).Scan(&expiresRaw, &consumedAt)
		if errors.Is(err, sql.ErrNoRows) {
			return errorf(ErrorCodeSetupTokenInvalid, "invalid setup token")
		}
		if err != nil {
			return wrapError(ErrorCodeUnavailable, "lookup setup token", err)
		}
		if consumedAt != "" {
			return errorf(ErrorCodeSetupTokenInvalid, "setup token has already been consumed")
		}
		expiresAt, parseErr := time.Parse(utcNanoLayout, expiresRaw)
		if parseErr != nil {
			return errorf(ErrorCodeSetupTokenInvalid, "setup token expiry is invalid")
		}
		now := s.nowUTC()
		if now.After(expiresAt) {
			return errorf(ErrorCodeSetupTokenExpired, "setup token has expired")
		}

		nowStr := formatUTCNano(now)
		res, err := conn.ExecContext(txCtx, `
			UPDATE app_setup_token
			SET consumed_at = ?
			WHERE token_sha256 = ? AND consumed_at = ''`, nowStr, tokenHash)
		if err != nil {
			return wrapError(ErrorCodeUnavailable, "consume setup token", err)
		}
		affected, err := res.RowsAffected()
		if err != nil || affected != 1 {
			return errorf(ErrorCodeSetupTokenInvalid, "setup token has already been consumed")
		}
		_, _ = conn.ExecContext(txCtx, `UPDATE app_setup_token SET consumed_at = ? WHERE consumed_at = ''`, nowStr)

		dev, cred, err := devices.CreateBootstrapOwnerDevice(txCtx, &appdevice.BootstrapOwnerDeviceRequest{
			OwnerID:      principal.OwnerID,
			DeviceName:   in.DeviceName,
			Platform:     in.Platform,
			PublicKeyAlg: in.PublicKeyAlg,
			PublicKeyB64: in.PublicKeyB64,
			Capabilities: in.RequestedCapabilities,
		})
		if err != nil {
			return err
		}
		out = &SetupClaimResult{
			Device:     dev,
			Credential: cred,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func BuildSetupURIs(baseURL, fingerprint, token string) (deepLink, localURL string) {
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	qDeep := url.Values{}
	qDeep.Set("url", trimmedBase)
	qDeep.Set("fp", strings.TrimSpace(fingerprint))
	qDeep.Set("token", strings.TrimSpace(token))
	deepLink = "aura://setup?" + qDeep.Encode()

	qWeb := url.Values{}
	qWeb.Set("token", strings.TrimSpace(token))
	localURL = trimmedBase + "/setup?" + qWeb.Encode()
	return deepLink, localURL
}

func FormatSetupCard(deepLink, localURL, fingerprint string, expiresAt time.Time) string {
	return fmt.Sprintf(
		"+------------------------------------------------------------------+\n"+
			"| AURA UNCLAIMED SETUP MODE (Single-Use, 15m TTL)                  |\n"+
			"| Fingerprint: %-51s |\n"+
			"| Expires:     %-51s |\n"+
			"| Mobile URI:  %s\n"+
			"| Local URL:   %s\n"+
			"+------------------------------------------------------------------+",
		fingerprint,
		expiresAt.UTC().Format(time.RFC3339),
		deepLink,
		localURL,
	)
}

func sha256HexString(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
