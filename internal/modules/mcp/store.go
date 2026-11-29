package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

type SQLiteTrustRegistry struct {
	db *sql.DB
}

var _ TrustRegistry = (*SQLiteTrustRegistry)(nil)

func NewSQLiteTrustRegistry(db *sql.DB) (*SQLiteTrustRegistry, error) {
	if db == nil {
		return nil, Errorf(ErrConfigInvalid, "trust registry database must not be nil")
	}
	return &SQLiteTrustRegistry{db: db}, nil
}

func marshalStringSlice(items []string) (string, error) {
	if items == nil {
		items = []string{}
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return "", Wrap(ErrServerUnavailable, err, "trust registry encoding failed")
	}
	return string(raw), nil
}

func unmarshalStringSlice(raw string) ([]string, error) {
	var items []string
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return nil, Wrap(ErrServerUnavailable, err, "trust registry record is corrupt")
	}
	return items, nil
}

func getTrustRow(ctx context.Context, conn sqlite.Querier, serverName string) (*TrustRecord, bool, error) {
	var (
		rec              TrustRecord
		configDecision   string
		decision         string
		capabilitiesJSON string
		toolsJSON        string
		reviewedAt       string
	)
	err := conn.QueryRowContext(ctx, `
SELECT server_name, config_digest, config_decision, digest, decision, capabilities_json, tools_json, COALESCE(reviewed_at, '')
FROM mcp_trust
WHERE server_name = ?`, serverName).Scan(
		&rec.ServerName,
		&rec.ConfigDigest,
		&configDecision,
		&rec.Digest,
		&decision,
		&capabilitiesJSON,
		&toolsJSON,
		&reviewedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, Wrap(ErrServerUnavailable, err, "read mcp trust record")
	}
	rec.ConfigDecision = TrustDecision(configDecision)
	rec.Decision = TrustDecision(decision)
	caps, err := unmarshalStringSlice(capabilitiesJSON)
	if err != nil {
		return nil, false, err
	}
	tools, err := unmarshalStringSlice(toolsJSON)
	if err != nil {
		return nil, false, err
	}
	rec.Capabilities = caps
	rec.Tools = tools
	if reviewedAt != "" {
		parsed, err := sqlite.ParseTime(reviewedAt)
		if err != nil {
			return nil, false, Wrap(ErrServerUnavailable, err, "parse mcp trust review time")
		}
		rec.ReviewedAt = parsed
	}
	return &rec, true, nil
}

func upsertTrustRow(ctx context.Context, conn sqlite.Querier, rec *TrustRecord, now time.Time) error {
	capsJSON, err := marshalStringSlice(rec.Capabilities)
	if err != nil {
		return err
	}
	toolsJSON, err := marshalStringSlice(rec.Tools)
	if err != nil {
		return err
	}
	var reviewedAt any
	if !rec.ReviewedAt.IsZero() {
		reviewedAt = sqlite.FormatTime(rec.ReviewedAt)
	}
	_, err = conn.ExecContext(ctx, `
INSERT INTO mcp_trust (
    server_name, config_digest, config_decision, digest, decision, capabilities_json, tools_json, reviewed_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(server_name) DO UPDATE SET
    config_digest = excluded.config_digest,
    config_decision = excluded.config_decision,
    digest = excluded.digest,
    decision = excluded.decision,
    capabilities_json = excluded.capabilities_json,
    tools_json = excluded.tools_json,
    reviewed_at = excluded.reviewed_at,
    updated_at = excluded.updated_at`,
		rec.ServerName,
		rec.ConfigDigest,
		string(rec.ConfigDecision),
		rec.Digest,
		string(rec.Decision),
		capsJSON,
		toolsJSON,
		reviewedAt,
		sqlite.FormatTime(now),
	)
	if err != nil {
		return Wrap(ErrServerUnavailable, err, "store mcp trust record")
	}
	return nil
}

func (r *SQLiteTrustRegistry) GetTrust(ctx context.Context, serverName string) (*TrustRecord, error) {
	if r == nil || r.db == nil {
		return nil, Errorf(ErrConfigInvalid, "trust registry database must not be nil")
	}
	rec, found, err := getTrustRow(ctx, sqlite.Conn(ctx, r.db), serverName)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrTrustNotFound
	}
	return rec, nil
}

func (r *SQLiteTrustRegistry) SaveSessionTrust(ctx context.Context, serverName, digest string, capabilities, tools []string) error {
	if r == nil || r.db == nil {
		return Errorf(ErrConfigInvalid, "trust registry database must not be nil")
	}
	if serverName == "" {
		return Errorf(ErrConfigInvalid, "server name must not be empty")
	}
	if digest == "" {
		return Errorf(ErrConfigInvalid, "trust digest must not be empty")
	}
	return sqlite.RunInTx(ctx, r.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, r.db)
		rec, found, err := getTrustRow(txCtx, conn, serverName)
		if err != nil {
			return err
		}
		if !found {
			rec = &TrustRecord{ServerName: serverName}
		}
		if rec.Digest == digest && rec.Decision == TrustDecisionApproved {
			return nil
		}
		rec.Digest = digest
		rec.Decision = TrustDecisionPending
		rec.Capabilities = slices.Clone(capabilities)
		rec.Tools = slices.Clone(tools)
		return upsertTrustRow(txCtx, conn, rec, time.Now().UTC())
	})
}

func (r *SQLiteTrustRegistry) Approve(ctx context.Context, serverName, digest string) error {
	if r == nil || r.db == nil {
		return Errorf(ErrConfigInvalid, "trust registry database must not be nil")
	}
	if serverName == "" {
		return Errorf(ErrConfigInvalid, "server name must not be empty")
	}
	if digest == "" {
		return Errorf(ErrConfigInvalid, "trust digest must not be empty")
	}
	return sqlite.RunInTx(ctx, r.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, r.db)
		rec, found, err := getTrustRow(txCtx, conn, serverName)
		if err != nil {
			return err
		}
		if !found || rec.Digest != digest {
			return ErrTrustNotFound
		}
		now := time.Now().UTC()
		rec.Decision = TrustDecisionApproved
		rec.ReviewedAt = now
		return upsertTrustRow(txCtx, conn, rec, now)
	})
}

func (r *SQLiteTrustRegistry) IsTrusted(ctx context.Context, serverName, digest string) (bool, error) {
	if r == nil || r.db == nil {
		return false, Errorf(ErrConfigInvalid, "trust registry database must not be nil")
	}
	if serverName == "" || digest == "" {
		return false, nil
	}
	var decision, storedDigest string
	err := sqlite.Conn(ctx, r.db).QueryRowContext(ctx, `
SELECT decision, digest FROM mcp_trust WHERE server_name = ?`, serverName).Scan(&decision, &storedDigest)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, Wrap(ErrServerUnavailable, err, "check mcp trust")
	}
	return TrustDecision(decision) == TrustDecisionApproved && storedDigest == digest, nil
}

func (r *SQLiteTrustRegistry) ApproveConfig(ctx context.Context, serverName, digest string) error {
	if r == nil || r.db == nil {
		return Errorf(ErrConfigInvalid, "trust registry database must not be nil")
	}
	if serverName == "" {
		return Errorf(ErrConfigInvalid, "server name must not be empty")
	}
	if digest == "" {
		return Errorf(ErrConfigInvalid, "config digest must not be empty")
	}
	return sqlite.RunInTx(ctx, r.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, r.db)
		rec, found, err := getTrustRow(txCtx, conn, serverName)
		if err != nil {
			return err
		}
		if !found {
			rec = &TrustRecord{ServerName: serverName}
		}
		now := time.Now().UTC()
		approveConfigRecord(rec, digest, now)
		return upsertTrustRow(txCtx, conn, rec, now)
	})
}

func (r *SQLiteTrustRegistry) IsConfigTrusted(ctx context.Context, serverName, digest string) (bool, error) {
	if r == nil || r.db == nil {
		return false, Errorf(ErrConfigInvalid, "trust registry database must not be nil")
	}
	if serverName == "" || digest == "" {
		return false, nil
	}
	var decision, storedDigest string
	err := sqlite.Conn(ctx, r.db).QueryRowContext(ctx, `
SELECT config_decision, config_digest FROM mcp_trust WHERE server_name = ?`, serverName).Scan(&decision, &storedDigest)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, Wrap(ErrServerUnavailable, err, "check mcp config trust")
	}
	return TrustDecision(decision) == TrustDecisionApproved && storedDigest == digest, nil
}

func (r *SQLiteTrustRegistry) Revoke(ctx context.Context, serverName string) (bool, error) {
	if r == nil || r.db == nil {
		return false, Errorf(ErrConfigInvalid, "trust registry database must not be nil")
	}
	if serverName == "" {
		return false, Errorf(ErrConfigInvalid, "server name must not be empty")
	}
	res, err := sqlite.Conn(ctx, r.db).ExecContext(ctx, `DELETE FROM mcp_trust WHERE server_name = ?`, serverName)
	if err != nil {
		return false, Wrap(ErrServerUnavailable, err, "revoke mcp trust")
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, Wrap(ErrServerUnavailable, err, "count revoked mcp trust rows")
	}
	return affected > 0, nil
}
