package delegation

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	fixedRFC3339Nano = "2006-01-02T15:04:05.000000000Z"
	jwtMediaType     = "aura-cap+jwt"
)

type ConstitutionGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type MeshRevocationPublisher interface {
	PublishDelegationRevocation(ctx context.Context, ownerID string, revokedGrantIDs []string, revokedAt time.Time) error
}

type RevocationCancelHook interface {
	OnGrantsRevoked(ctx context.Context, grantIDs []string) error
}

type StoreOptions struct {
	DB          *sql.DB
	Config      Config
	Signer      *Signer
	Clock       func() time.Time
	HaltGate    ConstitutionGate
	MeshRevoker MeshRevocationPublisher
	CancelHook  RevocationCancelHook
	Logger      *slog.Logger
}

type Store struct {
	db          *sql.DB
	cfg         Config
	signer      *Signer
	clock       func() time.Time
	haltGate    ConstitutionGate
	meshRevoker MeshRevocationPublisher
	cancelHook  RevocationCancelHook
	logger      *slog.Logger
}

func NewStore(opts *StoreOptions) (*Store, error) {
	if opts == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "store options must not be nil")
	}
	if opts.DB == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "database handle must not be nil")
	}
	cfg := opts.Config
	if cfg == (Config{}) {
		cfg = Default()
	}
	if err := cfg.Validate(); err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "invalid delegation config", err)
	}
	clockFn := opts.Clock
	if clockFn == nil {
		clockFn = func() time.Time { return time.Now().UTC() }
	}
	signer := opts.Signer
	if signer == nil {
		var err error
		signer, err = NewSigner(cfg.SigningKeyAlg, clockFn())
		if err != nil {
			return nil, err
		}
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Store{
		db:          opts.DB,
		cfg:         cfg,
		signer:      signer,
		clock:       clockFn,
		haltGate:    opts.HaltGate,
		meshRevoker: opts.MeshRevoker,
		cancelHook:  opts.CancelHook,
		logger:      logger,
	}, nil
}

func (s *Store) Signer() *Signer {
	if s == nil {
		return nil
	}
	return s.signer
}

type Grant struct {
	ID            string     `json:"id"`
	OwnerID       string     `json:"owner_id"`
	ParentGrantID string     `json:"parent_grant_id,omitempty"`
	ActorID       string     `json:"actor_id"`
	Audience      string     `json:"audience"`
	Scopes        []string   `json:"scopes"`
	TaskID        string     `json:"task_id"`
	Depth         int        `json:"depth"`
	Tainted       bool       `json:"tainted"`
	TaintSource   string     `json:"taint_source,omitempty"`
	ExpiresAt     time.Time  `json:"expires_at"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

type IssueGrantRequest struct {
	OwnerID       string
	ParentGrantID string
	ActorID       string
	Audience      string
	Scopes        []string
	TaskID        string
	Tainted       bool
	TaintSource   string
	TTL           time.Duration
	ExpiresAt     time.Time
}

type MintTokenRequest struct {
	GrantID   string
	Audience  string
	Scopes    []string
	TurnID    string
	MaxUses   int
	TTL       time.Duration
	ExpiresAt time.Time
}

type ActorClaim struct {
	Sub string      `json:"sub"`
	Act *ActorClaim `json:"act,omitempty"`
}

func (a *ActorClaim) Chain() []string {
	var chain []string
	for cur := a; cur != nil; cur = cur.Act {
		if cur.Sub != "" {
			chain = append(chain, cur.Sub)
		}
	}
	return chain
}

type tokenHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

type TokenClaims struct {
	JTI         string      `json:"jti"`
	Sub         string      `json:"sub"`
	Act         *ActorClaim `json:"act,omitempty"`
	Aud         string      `json:"aud"`
	Scope       string      `json:"scope"`
	Scopes      []string    `json:"scopes"`
	GrantID     string      `json:"grant_id"`
	TaskID      string      `json:"task_id"`
	TurnID      string      `json:"turn_id,omitempty"`
	Tainted     int         `json:"tainted"`
	TaintSource string      `json:"taint_source,omitempty"`
	MaxUses     int         `json:"max_uses"`
	IAT         int64       `json:"iat"`
	EXP         int64       `json:"exp"`
}

type MintedToken struct {
	Token     string    `json:"token"`
	JTI       string    `json:"jti"`
	GrantID   string    `json:"grant_id"`
	Audience  string    `json:"audience"`
	Scopes    []string  `json:"scopes"`
	MaxUses   int       `json:"max_uses"`
	ExpiresAt time.Time `json:"expires_at"`
}

type VerifiedToken struct {
	OwnerID     string
	GrantID     string
	JTI         string
	ActorChain  []string
	Audience    string
	Scopes      []string
	TaskID      string
	TurnID      string
	Tainted     bool
	TaintSource string
	ExpiresAt   time.Time
}

type RevokeResult struct {
	GrantID         string    `json:"grant_id"`
	RevokedGrantIDs []string  `json:"revoked_grant_ids"`
	RevokedTokens   int64     `json:"revoked_tokens"`
	RevokedAt       time.Time `json:"revoked_at"`
}

type ListGrantsFilter struct {
	OwnerID        string
	IncludeRevoked bool
	Limit          int
}

func formatTime(t time.Time) string {
	return t.UTC().Format(fixedRFC3339Nano)
}

func normalizeScopes(scopes []string) ([]string, error) {
	if len(scopes) == 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "at least one scope is required")
	}
	seen := make(map[string]struct{}, len(scopes))
	out := make([]string, 0, len(scopes))
	for _, raw := range scopes {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
			return nil, errorf(ErrorCodeInvalidArgument, "invalid scope value")
		}
		if _, dup := seen[trimmed]; !dup {
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	slices.Sort(out)
	return out, nil
}

func isScopeSubset(child, parent []string) bool {
	parentSet := make(map[string]struct{}, len(parent))
	for _, s := range parent {
		parentSet[s] = struct{}{}
	}
	for _, s := range child {
		if _, ok := parentSet[s]; !ok {
			return false
		}
	}
	return true
}

func (s *Store) checkNotHalted(ctx context.Context, ownerID string) error {
	if s.haltGate == nil {
		return nil
	}
	halted, err := s.haltGate.IsHalted(ctx, ownerID)
	if err != nil {
		return wrapError(ErrorCodeHalted, "constitution halt check failed", err)
	}
	if halted {
		return errorf(ErrorCodeHalted, "delegation blocked: owner constitution halt is active")
	}
	return nil
}

func (s *Store) IssueGrant(ctx context.Context, req *IssueGrantRequest) (Grant, error) {
	if s == nil {
		return Grant{}, errorf(ErrorCodeInvalidArgument, "store must not be nil")
	}
	if req == nil {
		return Grant{}, errorf(ErrorCodeInvalidArgument, "issue grant request must not be nil")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	actorID := strings.TrimSpace(req.ActorID)
	audience := strings.TrimSpace(req.Audience)
	taskID := strings.TrimSpace(req.TaskID)
	parentID := strings.TrimSpace(req.ParentGrantID)
	if ownerID == "" || actorID == "" || audience == "" || taskID == "" {
		return Grant{}, errorf(ErrorCodeInvalidArgument, "owner_id, actor_id, audience, and task_id are required")
	}
	scopes, err := normalizeScopes(req.Scopes)
	if err != nil {
		return Grant{}, err
	}
	if err := s.checkNotHalted(ctx, ownerID); err != nil {
		return Grant{}, err
	}

	now := s.clock().UTC()
	maxTTL := time.Duration(s.cfg.MaxTokenTTL)
	expiresAt := req.ExpiresAt.UTC()
	if expiresAt.IsZero() {
		ttl := req.TTL
		if ttl <= 0 {
			ttl = time.Duration(s.cfg.DefaultTokenTTL)
		}
		expiresAt = now.Add(ttl)
	}
	if !expiresAt.After(now) {
		return Grant{}, errorf(ErrorCodeInvalidArgument, "expires_at must be in the future")
	}
	if expiresAt.After(now.Add(maxTTL)) {
		return Grant{}, errorf(ErrorCodeAttenuationViolation, "expires_at exceeds max_token_ttl")
	}

	var issued Grant
	err = sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		depth := 0
		tainted := req.Tainted
		taintSource := strings.TrimSpace(req.TaintSource)

		if parentID != "" {
			parent, getErr := s.getGrantTx(ctx, parentID)
			if getErr != nil {
				return getErr
			}
			if parent.OwnerID != ownerID {
				return errorf(ErrorCodeAttenuationViolation, "child grant owner mismatch")
			}
			if parent.RevokedAt != nil {
				return errorf(ErrorCodeTokenRevoked, "parent grant is revoked")
			}
			if !parent.ExpiresAt.After(now) {
				return errorf(ErrorCodeTokenExpired, "parent grant is expired")
			}
			depth = parent.Depth + 1
			if depth > s.cfg.MaxDepth || depth > HardMaxDepth {
				return errorf(ErrorCodeDepthExceeded, "delegation depth %d exceeds limit %d", depth, min(s.cfg.MaxDepth, HardMaxDepth))
			}
			if audience != parent.Audience {
				return errorf(ErrorCodeAttenuationViolation, "child audience %q does not match parent audience %q", audience, parent.Audience)
			}
			if !isScopeSubset(scopes, parent.Scopes) {
				return errorf(ErrorCodeAttenuationViolation, "child scopes must be a strict subset of parent scopes")
			}
			if expiresAt.After(parent.ExpiresAt) {
				return errorf(ErrorCodeAttenuationViolation, "child expires_at exceeds parent expires_at")
			}
			if parent.Tainted {
				tainted = true
				taintSource = cmp.Or(taintSource, parent.TaintSource)
			}
		}

		scopesJSON, marshalErr := json.Marshal(scopes)
		if marshalErr != nil {
			return wrapError(ErrorCodeInvalidArgument, "cannot encode scopes", marshalErr)
		}
		id := newRandomID("dgr")
		taintedInt := 0
		if tainted {
			taintedInt = 1
		}
		var parentParam any
		if parentID != "" {
			parentParam = parentID
		}
		q := sqlite.Conn(ctx, s.db)
		_, execErr := q.ExecContext(ctx, `
INSERT INTO delegation_grant (
    id, owner_id, parent_grant_id, actor_id, audience, scopes_json, task_id,
    depth, tainted, taint_source, expires_at, revoked_at, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?)`,
			id, ownerID, parentParam, actorID, audience, string(scopesJSON), taskID,
			depth, taintedInt, taintSource, formatTime(expiresAt), formatTime(now),
		)
		if execErr != nil {
			return classifyStorageError(execErr, "insert delegation grant")
		}
		issued = Grant{
			ID:            id,
			OwnerID:       ownerID,
			ParentGrantID: parentID,
			ActorID:       actorID,
			Audience:      audience,
			Scopes:        scopes,
			TaskID:        taskID,
			Depth:         depth,
			Tainted:       tainted,
			TaintSource:   taintSource,
			ExpiresAt:     expiresAt,
			CreatedAt:     now,
		}
		return nil
	})
	if err != nil {
		return Grant{}, err
	}
	return issued, nil
}

func (s *Store) GetGrant(ctx context.Context, grantID string) (Grant, error) {
	if s == nil {
		return Grant{}, errorf(ErrorCodeInvalidArgument, "store must not be nil")
	}
	if strings.TrimSpace(grantID) == "" {
		return Grant{}, errorf(ErrorCodeInvalidArgument, "grant_id must not be empty")
	}
	return s.getGrantTx(ctx, grantID)
}

func (s *Store) getGrantTx(ctx context.Context, grantID string) (Grant, error) {
	q := sqlite.Conn(ctx, s.db)
	row := q.QueryRowContext(ctx, `
SELECT id, owner_id, parent_grant_id, actor_id, audience, scopes_json, task_id,
       depth, tainted, taint_source, expires_at, revoked_at, created_at
FROM delegation_grant
WHERE id = ?`, grantID)
	g, err := scanGrant(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Grant{}, errorf(ErrorCodeNotFound, "delegation grant %q not found", grantID)
		}
		return Grant{}, err
	}
	return g, nil
}

func (s *Store) ListGrants(ctx context.Context, filter ListGrantsFilter) ([]Grant, error) {
	if s == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "store must not be nil")
	}
	if filter.Limit < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	limit := filter.Limit
	if limit == 0 {
		limit = 100
	}
	var (
		clauses []string
		args    []any
	)
	if owner := strings.TrimSpace(filter.OwnerID); owner != "" {
		clauses = append(clauses, "owner_id = ?")
		args = append(args, owner)
	}
	if !filter.IncludeRevoked {
		clauses = append(clauses, "revoked_at IS NULL")
	}
	query := `
SELECT id, owner_id, parent_grant_id, actor_id, audience, scopes_json, task_id,
       depth, tainted, taint_source, expires_at, revoked_at, created_at
FROM delegation_grant`
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	query += " ORDER BY created_at DESC LIMIT ?"
	args = append(args, limit)

	q := sqlite.Conn(ctx, s.db)
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, classifyStorageError(err, "list delegation grants")
	}
	defer func() { _ = rows.Close() }()

	out := make([]Grant, 0)
	for rows.Next() {
		g, scanErr := scanGrant(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyStorageError(err, "iterate delegation grants")
	}
	return out, nil
}

func (s *Store) buildActorClaimTx(ctx context.Context, leaf *Grant) (*ActorClaim, error) {
	chain := []string{leaf.ActorID}
	curParent := leaf.ParentGrantID
	for range HardMaxDepth + 1 {
		if curParent == "" {
			break
		}
		p, err := s.getGrantTx(ctx, curParent)
		if err != nil {
			return nil, err
		}
		chain = append(chain, p.ActorID)
		curParent = p.ParentGrantID
	}
	var root *ActorClaim
	for i := len(chain) - 1; i >= 0; i-- {
		root = &ActorClaim{Sub: chain[i], Act: root}
	}
	return root, nil
}

func (s *Store) MintToken(ctx context.Context, req *MintTokenRequest) (MintedToken, error) {
	if s == nil {
		return MintedToken{}, errorf(ErrorCodeInvalidArgument, "store must not be nil")
	}
	if req == nil {
		return MintedToken{}, errorf(ErrorCodeInvalidArgument, "mint token request must not be nil")
	}
	grantID := strings.TrimSpace(req.GrantID)
	if grantID == "" {
		return MintedToken{}, errorf(ErrorCodeInvalidArgument, "grant_id is required")
	}
	maxUses := req.MaxUses
	if maxUses == 0 {
		maxUses = 1
	}
	if maxUses < 1 {
		return MintedToken{}, errorf(ErrorCodeInvalidArgument, "max_uses must be positive")
	}

	now := s.clock().UTC()
	var minted MintedToken
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		grant, getErr := s.getGrantTx(ctx, grantID)
		if getErr != nil {
			return getErr
		}
		if haltErr := s.checkNotHalted(ctx, grant.OwnerID); haltErr != nil {
			return haltErr
		}
		if grant.RevokedAt != nil {
			return errorf(ErrorCodeTokenRevoked, "grant is revoked")
		}
		if !grant.ExpiresAt.After(now) {
			return errorf(ErrorCodeTokenExpired, "grant is expired")
		}
		audience := cmp.Or(strings.TrimSpace(req.Audience), grant.Audience)
		if audience != grant.Audience {
			return errorf(ErrorCodeAttenuationViolation, "token audience %q does not match grant audience %q", audience, grant.Audience)
		}
		scopes := grant.Scopes
		if len(req.Scopes) > 0 {
			var normErr error
			scopes, normErr = normalizeScopes(req.Scopes)
			if normErr != nil {
				return normErr
			}
			if !isScopeSubset(scopes, grant.Scopes) {
				return errorf(ErrorCodeAttenuationViolation, "token scopes must be a subset of grant scopes")
			}
		}
		expiresAt := req.ExpiresAt.UTC()
		if expiresAt.IsZero() {
			if req.TTL > 0 {
				expiresAt = now.Add(req.TTL)
			} else {
				expiresAt = grant.ExpiresAt
			}
		}
		if !expiresAt.After(now) {
			return errorf(ErrorCodeInvalidArgument, "token expires_at must be in the future")
		}
		if expiresAt.After(grant.ExpiresAt) {
			return errorf(ErrorCodeAttenuationViolation, "token expires_at exceeds grant expires_at")
		}

		actorClaim, actErr := s.buildActorClaimTx(ctx, &grant)
		if actErr != nil {
			return actErr
		}
		jti := newRandomID("jti")
		scopesJSON, marshalErr := json.Marshal(scopes)
		if marshalErr != nil {
			return wrapError(ErrorCodeInvalidArgument, "cannot encode token scopes", marshalErr)
		}
		q := sqlite.Conn(ctx, s.db)
		_, execErr := q.ExecContext(ctx, `
INSERT INTO delegation_token_jti (
    jti, grant_id, audience, scopes_json, max_uses, use_count, expires_at, revoked_at, created_at
) VALUES (?, ?, ?, ?, ?, 0, ?, NULL, ?)`,
			jti, grant.ID, audience, string(scopesJSON), maxUses, formatTime(expiresAt), formatTime(now),
		)
		if execErr != nil {
			return classifyStorageError(execErr, "insert delegation token jti")
		}

		taintedInt := 0
		if grant.Tainted {
			taintedInt = 1
		}
		claims := TokenClaims{
			JTI:         jti,
			Sub:         grant.OwnerID,
			Act:         actorClaim,
			Aud:         audience,
			Scope:       strings.Join(scopes, " "),
			Scopes:      scopes,
			GrantID:     grant.ID,
			TaskID:      grant.TaskID,
			TurnID:      strings.TrimSpace(req.TurnID),
			Tainted:     taintedInt,
			TaintSource: grant.TaintSource,
			MaxUses:     maxUses,
			IAT:         now.Unix(),
			EXP:         expiresAt.Unix(),
		}
		keyID, alg, _ := s.signer.ActiveKey()
		hdrBytes, err := json.Marshal(tokenHeader{Alg: alg, Kid: keyID, Typ: jwtMediaType})
		if err != nil {
			return wrapError(ErrorCodeTokenInvalid, "cannot encode token header", err)
		}
		claimsBytes, err := json.Marshal(claims)
		if err != nil {
			return wrapError(ErrorCodeTokenInvalid, "cannot encode token claims", err)
		}
		signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(claimsBytes)
		sig, _, _, _, err := s.signer.Sign([]byte(signingInput))
		if err != nil {
			return err
		}
		rawToken := CapabilityPrefix + signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
		minted = MintedToken{
			Token:     rawToken,
			JTI:       jti,
			GrantID:   grant.ID,
			Audience:  audience,
			Scopes:    scopes,
			MaxUses:   maxUses,
			ExpiresAt: expiresAt,
		}
		return nil
	})
	if err != nil {
		return MintedToken{}, err
	}
	return minted, nil
}

func (s *Store) VerifyAndConsume(ctx context.Context, rawToken, expectedAudience, requiredScope string) (VerifiedToken, error) {
	if s == nil {
		return VerifiedToken{}, errorf(ErrorCodeInvalidArgument, "store must not be nil")
	}
	if !strings.HasPrefix(rawToken, CapabilityPrefix) {
		return VerifiedToken{}, errorf(ErrorCodeTokenInvalid, "missing capability token prefix")
	}
	compact := strings.TrimPrefix(rawToken, CapabilityPrefix)
	parts := strings.Split(compact, ".")
	if len(parts) != 3 {
		return VerifiedToken{}, errorf(ErrorCodeTokenInvalid, "malformed capability token")
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return VerifiedToken{}, wrapError(ErrorCodeTokenInvalid, "invalid token header encoding", err)
	}
	var hdr tokenHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return VerifiedToken{}, wrapError(ErrorCodeTokenInvalid, "invalid token header json", err)
	}
	if hdr.Typ != jwtMediaType || hdr.Kid == "" || !slices.Contains(validSigAlgs(), hdr.Alg) {
		return VerifiedToken{}, errorf(ErrorCodeTokenInvalid, "unsupported token header")
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return VerifiedToken{}, wrapError(ErrorCodeTokenInvalid, "invalid token signature encoding", err)
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	if err := s.signer.VerifyWithRing(hdr.Kid, hdr.Alg, signingInput, sigBytes, nil); err != nil {
		return VerifiedToken{}, err
	}
	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return VerifiedToken{}, wrapError(ErrorCodeTokenInvalid, "invalid token payload encoding", err)
	}
	var claims TokenClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return VerifiedToken{}, wrapError(ErrorCodeTokenInvalid, "invalid token claims json", err)
	}
	if claims.JTI == "" || claims.Sub == "" || claims.GrantID == "" {
		return VerifiedToken{}, errorf(ErrorCodeTokenInvalid, "incomplete token claims")
	}
	if err := s.checkNotHalted(ctx, claims.Sub); err != nil {
		return VerifiedToken{}, err
	}
	now := s.clock().UTC()
	exp := time.Unix(claims.EXP, 0).UTC()
	if !exp.After(now) {
		return VerifiedToken{}, errorf(ErrorCodeTokenExpired, "capability token expired")
	}
	if expectedAudience != "" && claims.Aud != expectedAudience {
		return VerifiedToken{}, errorf(ErrorCodeTokenInvalid, "token audience mismatch")
	}
	if requiredScope != "" && !slices.Contains(claims.Scopes, requiredScope) {
		return VerifiedToken{}, errorf(ErrorCodeAttenuationViolation, "token missing required scope %q", requiredScope)
	}

	nowStr := formatTime(now)
	err = sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		res, execErr := q.ExecContext(ctx, `
UPDATE delegation_token_jti
SET use_count = use_count + 1
WHERE jti = ?
  AND revoked_at IS NULL
  AND expires_at > ?
  AND use_count < max_uses
  AND EXISTS (
      SELECT 1 FROM delegation_grant g
      WHERE g.id = delegation_token_jti.grant_id
        AND g.revoked_at IS NULL
        AND g.expires_at > ?
  )`, claims.JTI, nowStr, nowStr)
		if execErr != nil {
			return classifyStorageError(execErr, "consume delegation token")
		}
		affected, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return classifyStorageError(rowsErr, "read consumed token rows")
		}
		if affected == 1 {
			return nil
		}
		return s.diagnoseConsumeFailureTx(ctx, claims.JTI, now)
	})
	if err != nil {
		return VerifiedToken{}, err
	}

	return VerifiedToken{
		OwnerID:     claims.Sub,
		GrantID:     claims.GrantID,
		JTI:         claims.JTI,
		ActorChain:  claims.Act.Chain(),
		Audience:    claims.Aud,
		Scopes:      slices.Clone(claims.Scopes),
		TaskID:      claims.TaskID,
		TurnID:      claims.TurnID,
		Tainted:     claims.Tainted == 1,
		TaintSource: claims.TaintSource,
		ExpiresAt:   exp,
	}, nil
}

func (s *Store) diagnoseConsumeFailureTx(ctx context.Context, jti string, now time.Time) error {
	q := sqlite.Conn(ctx, s.db)
	var (
		tokRevoked, grantRevoked sql.NullString
		tokExpStr, grantExpStr   string
		useCount, maxUses        int
	)
	err := q.QueryRowContext(ctx, `
SELECT t.revoked_at, t.expires_at, t.use_count, t.max_uses, g.revoked_at, g.expires_at
FROM delegation_token_jti t
JOIN delegation_grant g ON g.id = t.grant_id
WHERE t.jti = ?`, jti).Scan(&tokRevoked, &tokExpStr, &useCount, &maxUses, &grantRevoked, &grantExpStr)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errorf(ErrorCodeTokenInvalid, "unknown capability token")
		}
		return classifyStorageError(err, "inspect capability token")
	}
	if tokRevoked.Valid || grantRevoked.Valid {
		return errorf(ErrorCodeTokenRevoked, "capability token or grant has been revoked")
	}
	if useCount >= maxUses {
		return errorf(ErrorCodeTokenExhausted, "capability token max_uses exhausted")
	}
	tokExp, _ := sqlite.ParseTime(tokExpStr)
	grantExp, _ := sqlite.ParseTime(grantExpStr)
	if !tokExp.After(now) || !grantExp.After(now) {
		return errorf(ErrorCodeTokenExpired, "capability token or grant expired")
	}
	return errorf(ErrorCodeTokenInvalid, "capability token could not be consumed")
}

func (s *Store) RevokeGrant(ctx context.Context, grantID string) (RevokeResult, error) {
	res, ownerID, err := s.revokeGrantTx(ctx, grantID)
	if err != nil {
		return RevokeResult{}, err
	}
	s.notifyRevokedGrants(ctx, ownerID, res.GrantID, res.RevokedGrantIDs, res.RevokedAt)
	return res, nil
}

func (s *Store) revokeGrantTx(ctx context.Context, grantID string) (RevokeResult, string, error) {
	if s == nil {
		return RevokeResult{}, "", errorf(ErrorCodeInvalidArgument, "store must not be nil")
	}
	grantID = strings.TrimSpace(grantID)
	if grantID == "" {
		return RevokeResult{}, "", errorf(ErrorCodeInvalidArgument, "grant_id must not be empty")
	}
	now := s.clock().UTC()
	nowStr := formatTime(now)

	var (
		ownerID         string
		revokedGrantIDs []string
		revokedTokens   int64
	)
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		root, getErr := s.getGrantTx(ctx, grantID)
		if getErr != nil {
			return getErr
		}
		ownerID = root.OwnerID
		q := sqlite.Conn(ctx, s.db)
		rows, queryErr := q.QueryContext(ctx, `
WITH RECURSIVE descendants(id) AS (
    SELECT id FROM delegation_grant WHERE id = ?
    UNION ALL
    SELECT g.id FROM delegation_grant g JOIN descendants d ON g.parent_grant_id = d.id
)
SELECT id FROM descendants`, grantID)
		if queryErr != nil {
			return classifyStorageError(queryErr, "query descendant grants")
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			if scanErr := rows.Scan(&id); scanErr != nil {
				return classifyStorageError(scanErr, "scan descendant grant id")
			}
			revokedGrantIDs = append(revokedGrantIDs, id)
		}
		if err := rows.Err(); err != nil {
			return classifyStorageError(err, "iterate descendant grant ids")
		}

		_, execErr := q.ExecContext(ctx, `
WITH RECURSIVE descendants(id) AS (
    SELECT id FROM delegation_grant WHERE id = ?
    UNION ALL
    SELECT g.id FROM delegation_grant g JOIN descendants d ON g.parent_grant_id = d.id
)
UPDATE delegation_grant
SET revoked_at = ?
WHERE id IN (SELECT id FROM descendants)
  AND revoked_at IS NULL`, grantID, nowStr)
		if execErr != nil {
			return classifyStorageError(execErr, "revoke descendant grants")
		}

		res, tokErr := q.ExecContext(ctx, `
WITH RECURSIVE descendants(id) AS (
    SELECT id FROM delegation_grant WHERE id = ?
    UNION ALL
    SELECT g.id FROM delegation_grant g JOIN descendants d ON g.parent_grant_id = d.id
)
UPDATE delegation_token_jti
SET revoked_at = ?
WHERE grant_id IN (SELECT id FROM descendants)
  AND revoked_at IS NULL`, grantID, nowStr)
		if tokErr != nil {
			return classifyStorageError(tokErr, "revoke descendant tokens")
		}
		revokedTokens, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return RevokeResult{}, "", err
	}

	return RevokeResult{
		GrantID:         grantID,
		RevokedGrantIDs: revokedGrantIDs,
		RevokedTokens:   revokedTokens,
		RevokedAt:       now,
	}, ownerID, nil
}

func (s *Store) RevokeGrantsByTaskID(ctx context.Context, ownerID, taskID string) (RevokeResult, error) {
	return s.revokeGrantsByFilter(ctx, ownerID, "task_id", taskID)
}

func (s *Store) RevokeGrantsByActorID(ctx context.Context, ownerID, actorID string) (RevokeResult, error) {
	return s.revokeGrantsByFilter(ctx, ownerID, "actor_id", actorID)
}

func (s *Store) revokeGrantsByFilter(ctx context.Context, ownerID, column, value string) (RevokeResult, error) {
	if s == nil {
		return RevokeResult{}, errorf(ErrorCodeInvalidArgument, "store must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	value = strings.TrimSpace(value)
	if ownerID == "" || value == "" {
		return RevokeResult{}, errorf(ErrorCodeInvalidArgument, "owner_id and filter value must not be empty")
	}
	if column != "task_id" && column != "actor_id" {
		return RevokeResult{}, errorf(ErrorCodeInvalidArgument, "invalid revoke filter column %q", column)
	}
	now := s.clock().UTC()
	nowStr := formatTime(now)
	var (
		revokedGrantIDs []string
		revokedTokens   int64
	)
	err := sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		q := sqlite.Conn(ctx, s.db)
		query := `
WITH RECURSIVE descendants(id) AS (
    SELECT id FROM delegation_grant WHERE owner_id = ? AND ` + column + ` = ? AND revoked_at IS NULL
    UNION ALL
    SELECT g.id FROM delegation_grant g JOIN descendants d ON g.parent_grant_id = d.id
)
SELECT DISTINCT id FROM descendants`
		rows, qErr := q.QueryContext(ctx, query, ownerID, value)
		if qErr != nil {
			return classifyStorageError(qErr, "query grants to revoke")
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			if scanErr := rows.Scan(&id); scanErr != nil {
				return classifyStorageError(scanErr, "scan grant id to revoke")
			}
			revokedGrantIDs = append(revokedGrantIDs, id)
		}
		if err := rows.Err(); err != nil {
			return classifyStorageError(err, "iterate grant ids to revoke")
		}
		if len(revokedGrantIDs) == 0 {
			return nil
		}
		updateGrants := `
WITH RECURSIVE descendants(id) AS (
    SELECT id FROM delegation_grant WHERE owner_id = ? AND ` + column + ` = ? AND revoked_at IS NULL
    UNION ALL
    SELECT g.id FROM delegation_grant g JOIN descendants d ON g.parent_grant_id = d.id
)
UPDATE delegation_grant
SET revoked_at = ?
WHERE id IN (SELECT id FROM descendants)
  AND revoked_at IS NULL`
		if _, execErr := q.ExecContext(ctx, updateGrants, ownerID, value, nowStr); execErr != nil {
			return classifyStorageError(execErr, "revoke matching grants")
		}
		updateTokens := `
WITH RECURSIVE descendants(id) AS (
    SELECT id FROM delegation_grant WHERE owner_id = ? AND ` + column + ` = ?
    UNION ALL
    SELECT g.id FROM delegation_grant g JOIN descendants d ON g.parent_grant_id = d.id
)
UPDATE delegation_token_jti
SET revoked_at = ?
WHERE grant_id IN (SELECT id FROM descendants)
  AND revoked_at IS NULL`
		res, tokErr := q.ExecContext(ctx, updateTokens, ownerID, value, nowStr)
		if tokErr != nil {
			return classifyStorageError(tokErr, "revoke matching grant tokens")
		}
		revokedTokens, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return RevokeResult{}, err
	}
	res := RevokeResult{
		GrantID:         value,
		RevokedGrantIDs: revokedGrantIDs,
		RevokedTokens:   revokedTokens,
		RevokedAt:       now,
	}
	s.notifyRevokedGrants(ctx, ownerID, value, revokedGrantIDs, now)
	return res, nil
}

func (s *Store) notifyRevokedGrants(ctx context.Context, ownerID, grantID string, revokedGrantIDs []string, revokedAt time.Time) {
	if s.cancelHook != nil && len(revokedGrantIDs) > 0 {
		if hookErr := s.cancelHook.OnGrantsRevoked(ctx, revokedGrantIDs); hookErr != nil {
			s.logger.WarnContext(ctx, "delegation revoke cancel hook failed", "component", "delegation", "grant_id", grantID, "error", hookErr)
		}
	}
	if s.meshRevoker != nil && len(revokedGrantIDs) > 0 {
		if meshErr := s.meshRevoker.PublishDelegationRevocation(ctx, ownerID, revokedGrantIDs, revokedAt); meshErr != nil {
			s.logger.WarnContext(ctx, "delegation mesh revocation publish failed", "component", "delegation", "grant_id", grantID, "error", meshErr)
		}
	}
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanGrant(row rowScanner) (Grant, error) {
	var (
		g          Grant
		parentID   sql.NullString
		scopesJSON string
		taintedInt int
		expiresStr string
		revokedStr sql.NullString
		createdStr string
	)
	if err := row.Scan(
		&g.ID, &g.OwnerID, &parentID, &g.ActorID, &g.Audience, &scopesJSON, &g.TaskID,
		&g.Depth, &taintedInt, &g.TaintSource, &expiresStr, &revokedStr, &createdStr,
	); err != nil {
		return Grant{}, err
	}
	if parentID.Valid {
		g.ParentGrantID = parentID.String
	}
	if err := json.Unmarshal([]byte(scopesJSON), &g.Scopes); err != nil {
		return Grant{}, wrapError(ErrorCodeStorage, "corrupt scopes_json in delegation_grant", err)
	}
	g.Tainted = taintedInt == 1
	var err error
	if g.ExpiresAt, err = sqlite.ParseTime(expiresStr); err != nil {
		return Grant{}, wrapError(ErrorCodeStorage, "corrupt expires_at in delegation_grant", err)
	}
	if g.CreatedAt, err = sqlite.ParseTime(createdStr); err != nil {
		return Grant{}, wrapError(ErrorCodeStorage, "corrupt created_at in delegation_grant", err)
	}
	if revokedStr.Valid {
		ts, parseErr := sqlite.ParseTime(revokedStr.String)
		if parseErr != nil {
			return Grant{}, wrapError(ErrorCodeStorage, "corrupt revoked_at in delegation_grant", parseErr)
		}
		g.RevokedAt = &ts
	}
	return g, nil
}

func classifyStorageError(err error, op string) error {
	classified := sqlite.Classify(err)
	if fault.HasCode(classified, sqlite.ErrorCodeConstraint) {
		return wrapError(ErrorCodeInvalidArgument, op+" violated constraint", classified)
	}
	return wrapError(ErrorCodeStorage, op+" failed", classified)
}
