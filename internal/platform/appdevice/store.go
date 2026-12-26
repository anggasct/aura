package appdevice

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const pushAuthAEADInfo = "aura-push-auth-aead-v1"

const (
	defaultMaxDevices         = 16
	defaultPairingCodeTTL     = 5 * time.Minute
	defaultPairingRequestTTL  = 10 * time.Minute
	defaultDeviceIdleExpiry   = 30 * 24 * time.Hour
	defaultTokenRotationGrace = 5 * time.Minute
	defaultGrantRequestTTL    = 10 * time.Minute

	pairingMaxFailedAttempts   = 5
	pairingLockoutDuration     = 10 * time.Minute
	pairingCodeRetentionWindow = 24 * time.Hour
	lastSeenThrottleWindow     = 5 * time.Minute
)

var tokenBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

type StoreOptions struct {
	DB                    *sql.DB
	Identity              *ServerIdentity
	PushAuthVaultKey      []byte
	ApprovalCards         durable.ApprovalCardStore
	Clock                 func() time.Time
	MaxDevices            int
	PairingCodeTTL        time.Duration
	PairingRequestTTL     time.Duration
	DeviceIdleExpiry      time.Duration
	TokenRotationGrace    time.Duration
	WebSessionPolicy      func() (stayDays int, maxDays int)
	OnDeviceRevoked       func(deviceID string)
	OnDeviceRevokedNotice func(deviceID, byLabel string, revokedAt time.Time)
	WebAuthnVerifier      WebAuthnAssertionVerifier
	HasPasskeyEnrolled    func(ctx context.Context, deviceID string) (bool, error)
	CountOwnerPasskeys    func(ctx context.Context, ownerID string) (int, error)
	MeshEnabled           func() bool
	MeshEnrollValidator   func(ctx context.Context, req *MeshEnrollRequest) error
	OnPairingSettled      func(ctx context.Context, ev *PairingSettledEvent) (*MeshBootstrapBundle, error)
}

type Store struct {
	db                    *sql.DB
	identity              *ServerIdentity
	pushAuthAEADKey       []byte
	approvalCards         durable.ApprovalCardStore
	clock                 func() time.Time
	maxDevices            int
	pairingCodeTTL        time.Duration
	pairingRequestTTL     time.Duration
	deviceIdleExpiry      time.Duration
	tokenRotationGrace    time.Duration
	webSessionPolicy      func() (stayDays int, maxDays int)
	onDeviceRevoked       func(deviceID string)
	onDeviceRevokedNotice func(deviceID, byLabel string, revokedAt time.Time)
	webauthnVerifier      WebAuthnAssertionVerifier
	hasPasskeyEnrolled    func(ctx context.Context, deviceID string) (bool, error)
	countOwnerPasskeys    func(ctx context.Context, ownerID string) (int, error)
	meshEnabled           func() bool
	meshEnrollValidator   func(ctx context.Context, req *MeshEnrollRequest) error
	onPairingSettled      func(ctx context.Context, ev *PairingSettledEvent) (*MeshBootstrapBundle, error)
}

func NewStore(opts *StoreOptions) *Store {
	if opts == nil {
		return &Store{
			clock:              func() time.Time { return time.Now().UTC() },
			maxDevices:         defaultMaxDevices,
			pairingCodeTTL:     defaultPairingCodeTTL,
			pairingRequestTTL:  defaultPairingRequestTTL,
			deviceIdleExpiry:   defaultDeviceIdleExpiry,
			tokenRotationGrace: defaultTokenRotationGrace,
		}
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	maxDev := opts.MaxDevices
	if maxDev <= 0 {
		maxDev = defaultMaxDevices
	}
	codeTTL := opts.PairingCodeTTL
	if codeTTL <= 0 {
		codeTTL = defaultPairingCodeTTL
	}
	reqTTL := opts.PairingRequestTTL
	if reqTTL <= 0 {
		reqTTL = defaultPairingRequestTTL
	}
	idleExp := opts.DeviceIdleExpiry
	if idleExp <= 0 {
		idleExp = defaultDeviceIdleExpiry
	}
	rotGrace := opts.TokenRotationGrace
	if rotGrace <= 0 {
		rotGrace = defaultTokenRotationGrace
	}
	var pushAuthAEADKey []byte
	keyMat := opts.PushAuthVaultKey
	if len(keyMat) == 0 && opts.Identity != nil {
		if derived, err := opts.Identity.DeriveSecretVaultKEK(); err == nil {
			keyMat = derived
		}
	}
	if len(keyMat) > 0 {
		if aeadKey, err := hkdf.Key(sha256.New, keyMat, nil, pushAuthAEADInfo, 32); err == nil {
			pushAuthAEADKey = aeadKey
		}
	}
	return &Store{
		db:                    opts.DB,
		identity:              opts.Identity,
		pushAuthAEADKey:       pushAuthAEADKey,
		approvalCards:         opts.ApprovalCards,
		clock:                 clock,
		maxDevices:            maxDev,
		pairingCodeTTL:        codeTTL,
		pairingRequestTTL:     reqTTL,
		deviceIdleExpiry:      idleExp,
		tokenRotationGrace:    rotGrace,
		webSessionPolicy:      opts.WebSessionPolicy,
		onDeviceRevoked:       opts.OnDeviceRevoked,
		onDeviceRevokedNotice: opts.OnDeviceRevokedNotice,
		webauthnVerifier:      opts.WebAuthnVerifier,
		hasPasskeyEnrolled:    opts.HasPasskeyEnrolled,
		countOwnerPasskeys:    opts.CountOwnerPasskeys,
		meshEnabled:           opts.MeshEnabled,
		meshEnrollValidator:   opts.MeshEnrollValidator,
		onPairingSettled:      opts.OnPairingSettled,
	}
}

func (s *Store) nowUTC() time.Time {
	if s == nil || s.clock == nil {
		return time.Now().UTC()
	}
	return s.clock().UTC()
}

func randomBase32Lower(length int) (string, error) {
	byteLen := (length*5+7)/8 + 2
	raw := make([]byte, byteLen)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate random token: %w", err)
	}
	encoded := strings.ToLower(tokenBase32.EncodeToString(raw))
	return encoded[:length], nil
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func constantTimeHexEqual(a, b string) bool {
	if len(a) != len(b) || a == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (s *Store) CreatePairingCode(ctx context.Context, ownerID, createdBy string) (setupCode string, rec *PairingCode, err error) {
	return s.CreatePairingCodeWithOptions(ctx, ownerID, createdBy, RoleCompanion, false)
}

func (s *Store) CreatePairingCodeWithOptions(ctx context.Context, ownerID, createdBy, requestedRole string, includeMesh bool) (setupCode string, rec *PairingCode, err error) {
	if s == nil || s.db == nil {
		return "", nil, invalidArg("app device store requires a database")
	}
	ownerID = strings.TrimSpace(ownerID)
	createdBy = strings.TrimSpace(createdBy)
	if ownerID == "" || createdBy == "" {
		return "", nil, invalidArg("owner_id and created_by are required")
	}
	if strings.TrimSpace(requestedRole) == "" {
		requestedRole = RoleCompanion
	}
	role, err := ValidateDeviceRole(requestedRole)
	if err != nil {
		return "", nil, err
	}
	if includeMesh {
		if role != RoleStandalone {
			return "", nil, invalidArg("include_mesh requires requested_role standalone")
		}
		if s.meshEnabled != nil {
			if !s.meshEnabled() {
				return "", nil, fault.New(ErrorCodeMeshDisabled, "mesh is disabled on this station")
			}
		} else if s.meshEnrollValidator == nil {
			return "", nil, fault.New(ErrorCodeMeshDisabled, "mesh is disabled on this station")
		}
	}
	var activeCount int
	if err := dbsqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM app_device WHERE owner_id = ? AND revoked_at = ''`,
		ownerID,
	).Scan(&activeCount); err != nil {
		return "", nil, fmt.Errorf("count active devices: %w", err)
	}
	if activeCount >= s.maxDevices {
		return "", nil, fault.New(ErrorCodeDeviceLimit, fmt.Sprintf("active device limit (%d) reached", s.maxDevices))
	}
	id, err := randomBase32Lower(8)
	if err != nil {
		return "", nil, err
	}
	secret, err := randomBase32Lower(16)
	if err != nil {
		return "", nil, err
	}
	now := s.nowUTC()
	expiresAt := now.Add(s.pairingCodeTTL)
	includeMeshInt := 0
	if includeMesh {
		includeMeshInt = 1
	}
	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO app_pairing_code (
			id, secret_sha256, owner_id, created_by, requested_role, include_mesh,
			failed_attempts, locked_until, consumed_at, expires_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, 0, '', '', ?, ?)`,
		id, sha256Hex(secret), ownerID, createdBy, role, includeMeshInt,
		formatUTCNano(expiresAt), formatUTCNano(now),
	); err != nil {
		return "", nil, fmt.Errorf("create pairing code: %w", err)
	}
	return id + "-" + secret, &PairingCode{
		ID:            id,
		OwnerID:       ownerID,
		CreatedBy:     createdBy,
		RequestedRole: role,
		IncludeMesh:   includeMesh,
		ExpiresAt:     expiresAt,
		CreatedAt:     now,
	}, nil
}

type RedeemPairingRequest struct {
	SetupCode             string
	DeviceName            string
	Platform              string
	PublicKeyAlg          string
	PublicKeyB64          string
	RequestedCapabilities []string
	RequestedRole         string
	MeshEnroll            *MeshEnrollRequest
	Via                   string
}

type RedeemPairingResult struct {
	Request      *PairingRequest
	PollToken    string
	ApprovalCard *durable.ApprovalCard
}

type pairingDigestPayload struct {
	DeviceName            string             `json:"device_name"`
	Platform              string             `json:"platform"`
	PublicKeyAlg          string             `json:"public_key_alg"`
	PublicKeyB64          string             `json:"public_key_b64"`
	RequestID             string             `json:"request_id"`
	RequestedCapabilities []string           `json:"requested_capabilities"`
	RequestedRole         string             `json:"requested_role,omitempty"`
	MeshEnroll            *MeshEnrollRequest `json:"mesh_enroll,omitempty"`
}

func normalizeMeshEnroll(req *MeshEnrollRequest) (*MeshEnrollRequest, error) {
	if req == nil {
		return nil, invalidArg("mesh_enroll must not be nil")
	}
	out := &MeshEnrollRequest{
		NodeID:       strings.TrimSpace(req.NodeID),
		NodeName:     strings.TrimSpace(req.NodeName),
		MeshRole:     strings.ToLower(strings.TrimSpace(req.MeshRole)),
		SigAlg:       strings.ToLower(strings.TrimSpace(req.SigAlg)),
		PubKeySigB64: strings.TrimSpace(req.PubKeySigB64),
		KEMAlg:       strings.ToLower(strings.TrimSpace(req.KEMAlg)),
		PubKeyKEMB64: strings.TrimSpace(req.PubKeyKEMB64),
		Endpoint:     strings.TrimSpace(req.Endpoint),
	}
	if out.MeshRole == "" {
		out.MeshRole = MeshRoleStandby
	}
	if out.MeshRole != MeshRoleStandby {
		return nil, fault.New(ErrorCodeRoleEscalationDenied, "mesh_role must be standby during pairing enrollment")
	}
	if out.NodeID == "" || out.NodeName == "" || out.SigAlg == "" || out.PubKeySigB64 == "" || out.KEMAlg == "" || out.PubKeyKEMB64 == "" {
		return nil, invalidArg("mesh_enroll requires node_id, node_name, sig_alg, pubkey_sig_b64, kem_alg, and pubkey_kem_b64")
	}
	return out, nil
}

func shortFingerprint(raw string) string {
	h := sha256Hex(raw)
	if len(h) > 16 {
		return h[:16]
	}
	return h
}

func (s *Store) RedeemPairingCode(ctx context.Context, req *RedeemPairingRequest) (*RedeemPairingResult, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	if req == nil {
		return nil, invalidArg("redeem pairing request is required")
	}
	codeID, codeSecret, ok := strings.Cut(strings.ToLower(strings.TrimSpace(req.SetupCode)), "-")
	if !ok || len(codeID) != 8 || len(codeSecret) != 16 {
		return nil, fault.New(ErrorCodePairingInvalid, "invalid setup code")
	}
	deviceName, err := ValidateDeviceName(req.DeviceName)
	if err != nil {
		return nil, err
	}
	platform, err := ValidatePlatform(req.Platform)
	if err != nil {
		return nil, err
	}
	keyAlg := strings.ToLower(strings.TrimSpace(req.PublicKeyAlg))
	normalizedPub, err := NormalizeDevicePublicKey(keyAlg, req.PublicKeyB64)
	if err != nil {
		return nil, err
	}
	caps, err := NormalizeCapabilities(req.RequestedCapabilities)
	if err != nil {
		return nil, err
	}
	if platform == PlatformWeb && slices.Contains(caps, CapabilityNodes) {
		return nil, fault.New(ErrorCodeRoleEscalationDenied, "web platform devices cannot hold nodes capability")
	}
	var meshEnroll *MeshEnrollRequest
	if req.MeshEnroll != nil {
		if s.meshEnabled != nil && !s.meshEnabled() {
			return nil, fault.New(ErrorCodeMeshDisabled, "mesh is disabled on this station")
		}
		if s.meshEnrollValidator == nil {
			return nil, fault.New(ErrorCodeMeshDisabled, "mesh is disabled on this station")
		}
		meshEnroll, err = normalizeMeshEnroll(req.MeshEnroll)
		if err != nil {
			return nil, err
		}
		if err := s.meshEnrollValidator(ctx, meshEnroll); err != nil {
			return nil, err
		}
	}

	reqTok, err := randomBase32Lower(20)
	if err != nil {
		return nil, err
	}
	requestID := "pair_" + reqTok
	pollSecret, err := randomBase32Lower(40)
	if err != nil {
		return nil, err
	}
	pollToken := "poll_" + pollSecret
	approvalTok, err := randomBase32Lower(24)
	if err != nil {
		return nil, err
	}
	approvalTokenID := "aprpair_" + approvalTok
	capsJSON, err := json.Marshal(caps)
	if err != nil {
		return nil, fmt.Errorf("encode capabilities: %w", err)
	}
	meshEnrollJSON := "{}"
	if meshEnroll != nil {
		rawMesh, mErr := json.Marshal(meshEnroll)
		if mErr != nil {
			return nil, fmt.Errorf("encode mesh_enroll: %w", mErr)
		}
		meshEnrollJSON = string(rawMesh)
	}

	now := s.nowUTC()
	nowStr := formatUTCNano(now)
	reqExpires := now.Add(s.pairingRequestTTL)
	normalizedVia := NormalizePairingVia(req.Via)

	var (
		reqRole   string
		card      *durable.ApprovalCard
		verifyErr error
	)
	txErr := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var secretHash, ownerID, codeRole, lockedUntilRaw, consumedAtRaw, expiresAtRaw string
		var includeMeshInt int
		err := conn.QueryRowContext(txCtx, `
			SELECT secret_sha256, owner_id, requested_role, include_mesh, locked_until, consumed_at, expires_at
			FROM app_pairing_code
			WHERE id = ?`, codeID).Scan(&secretHash, &ownerID, &codeRole, &includeMeshInt, &lockedUntilRaw, &consumedAtRaw, &expiresAtRaw)
		if errors.Is(err, sql.ErrNoRows) {
			return fault.New(ErrorCodePairingInvalid, "invalid setup code")
		}
		if err != nil {
			return fmt.Errorf("read pairing code: %w", err)
		}
		codeIncludeMesh := includeMeshInt == 1
		if consumedAtRaw != "" {
			return fault.New(ErrorCodePairingUsed, "setup code was already used")
		}
		codeExp, parseErr := time.Parse(time.RFC3339Nano, expiresAtRaw)
		if parseErr != nil || !now.Before(codeExp) {
			return fault.New(ErrorCodePairingExpired, "setup code has expired")
		}
		if lockedUntilRaw != "" {
			lockedUntil, lockParseErr := time.Parse(time.RFC3339Nano, lockedUntilRaw)
			if lockParseErr == nil && now.Before(lockedUntil) {
				return fault.New(ErrorCodePairingLocked, "setup code is temporarily locked")
			}
		}
		if !constantTimeHexEqual(secretHash, sha256Hex(codeSecret)) {
			lockUntil := formatUTCNano(now.Add(pairingLockoutDuration))
			var updatedFails int
			scanErr := conn.QueryRowContext(txCtx, `
				UPDATE app_pairing_code
				SET failed_attempts = failed_attempts + 1,
				    locked_until = CASE WHEN failed_attempts + 1 >= ? THEN ? ELSE locked_until END
				WHERE id = ? AND consumed_at = ''
				RETURNING failed_attempts`, pairingMaxFailedAttempts, lockUntil, codeID).Scan(&updatedFails)
			if scanErr != nil && !errors.Is(scanErr, sql.ErrNoRows) {
				return fmt.Errorf("record failed pairing attempt: %w", scanErr)
			}
			if scanErr == nil && updatedFails >= pairingMaxFailedAttempts {
				verifyErr = fault.New(ErrorCodePairingLocked, "too many invalid setup code attempts")
				return nil
			}
			verifyErr = fault.New(ErrorCodePairingInvalid, "invalid setup code")
			return nil
		}

		reqRole = strings.TrimSpace(req.RequestedRole)
		if reqRole == "" {
			reqRole = codeRole
		}
		reqRole, err = ValidateDeviceRole(reqRole)
		if err != nil {
			return err
		}
		if DeviceRoleRank(reqRole) > DeviceRoleRank(codeRole) {
			return fault.New(ErrorCodeRoleEscalationDenied, "requested_role exceeds pairing code role")
		}
		if meshEnroll != nil && (!codeIncludeMesh || reqRole != RoleStandalone) {
			return fault.New(ErrorCodeRoleEscalationDenied, "mesh enrollment is not permitted by this pairing code")
		}

		digestRaw, err := json.Marshal(pairingDigestPayload{
			DeviceName:            deviceName,
			Platform:              platform,
			PublicKeyAlg:          keyAlg,
			PublicKeyB64:          normalizedPub,
			RequestID:             requestID,
			RequestedCapabilities: caps,
			RequestedRole:         reqRole,
			MeshEnroll:            meshEnroll,
		})
		if err != nil {
			return fmt.Errorf("encode pairing digest payload: %w", err)
		}
		argsDigest := sha256Hex(string(digestRaw))
		fullArgs := string(digestRaw)

		matchNumber := ""
		if s.identity != nil && s.identity.Fingerprint() != "" {
			mn, mnErr := relayproto.PairMatchNumberFromBase64(requestID, keyAlg, normalizedPub, s.identity.Fingerprint())
			if mnErr != nil {
				return fmt.Errorf("compute pairing match number: %w", mnErr)
			}
			matchNumber = mn
		}
		pairingPayload := PairingApprovalPayload{
			CodeID:      codeID,
			DeviceName:  deviceName,
			Platform:    platform,
			Role:        reqRole,
			RoleLabel:   DescribePairingRoleForDevice(reqRole, platform, meshEnroll != nil),
			MatchNumber: matchNumber,
			Via:         normalizedVia,
			Abilities:   DescribeCapabilities(caps),
		}
		if meshEnroll != nil {
			pairingPayload.Mesh = &PairingApprovalMesh{
				NodeID:       meshEnroll.NodeID,
				MeshRole:     meshEnroll.MeshRole,
				SigAlg:       meshEnroll.SigAlg,
				SigKeyPrefix: shortFingerprint(meshEnroll.PubKeySigB64),
				KEMAlg:       meshEnroll.KEMAlg,
				KEMKeyPrefix: shortFingerprint(meshEnroll.PubKeyKEMB64),
				LeaderNotice: "Single-leader fencing remains active for cron and bots.",
			}
		}
		pairingPayloadRaw, err := json.Marshal(pairingPayload)
		if err != nil {
			return fmt.Errorf("encode pairing payload: %w", err)
		}
		cardText := FormatPairingApprovalCardText(&pairingPayload)

		card = &durable.ApprovalCard{
			TokenID:            approvalTokenID,
			ApprovalID:         "pairing:" + requestID,
			Kind:               durable.ApprovalKindPairing,
			RiskClass:          durable.ApprovalRiskTrustGrant,
			FreshApproval:      true,
			SignalName:         "pairing:" + requestID,
			SessionID:          "system/pairing/" + requestID,
			TurnID:             requestID,
			ToolName:           "devices.pair",
			ToolVersion:        "v1",
			ArgumentsDigest:    argsDigest,
			Requester:          ownerID,
			RequesterClass:     string(principal.ClassOwner),
			PersonaID:          "main",
			Channel:            durable.ApprovalChannelApp,
			CardText:           cardText,
			FullArgumentsText:  &fullArgs,
			PairingPayloadJSON: string(pairingPayloadRaw),
			State:              durable.ApprovalCardStatePending,
			CreatedAt:          now,
			ExpiresAt:          reqExpires,
		}

		res, execErr := conn.ExecContext(txCtx, `
			UPDATE app_pairing_code
			SET consumed_at = ?
			WHERE id = ?
			  AND consumed_at = ''
			  AND (locked_until = '' OR locked_until <= ?)
			  AND expires_at > ?`,
			nowStr, codeID, nowStr, nowStr,
		)
		if execErr != nil {
			return fmt.Errorf("consume pairing code: %w", execErr)
		}
		affected, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return fmt.Errorf("pairing code rows affected: %w", rowsErr)
		}
		if affected != 1 {
			var reConsumed, reLocked, reExpires string
			reErr := conn.QueryRowContext(txCtx, `
				SELECT consumed_at, locked_until, expires_at
				FROM app_pairing_code
				WHERE id = ?`, codeID).Scan(&reConsumed, &reLocked, &reExpires)
			if reErr == nil {
				if reConsumed != "" {
					return fault.New(ErrorCodePairingUsed, "setup code was already used")
				}
				if expTime, pErr := time.Parse(time.RFC3339Nano, reExpires); pErr != nil || !now.Before(expTime) {
					return fault.New(ErrorCodePairingExpired, "setup code has expired")
				}
				if reLocked != "" {
					if lockTime, pErr := time.Parse(time.RFC3339Nano, reLocked); pErr == nil && now.Before(lockTime) {
						return fault.New(ErrorCodePairingLocked, "setup code is temporarily locked")
					}
				}
			}
			return fault.New(ErrorCodePairingInvalid, "setup code is no longer valid")
		}
		if _, execErr = conn.ExecContext(txCtx, `
			INSERT INTO app_pairing_request (
				id, pairing_code_id, poll_token_sha256, device_name, platform,
				public_key_alg, public_key_b64, requested_capabilities_json,
				requested_role, via, mesh_enroll_json,
				approval_token_id, state, device_id, issued_credential_enc,
				expires_at, created_at, decided_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', '', '', ?, ?, '')`,
			requestID, codeID, sha256Hex(pollToken), deviceName, platform,
			keyAlg, normalizedPub, string(capsJSON),
			reqRole, normalizedVia, meshEnrollJSON,
			approvalTokenID, formatUTCNano(reqExpires), nowStr,
		); execErr != nil {
			return fmt.Errorf("insert pairing request: %w", execErr)
		}
		if s.approvalCards != nil {
			if cardErr := s.approvalCards.CreateCard(txCtx, card); cardErr != nil {
				return cardErr
			}
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	if verifyErr != nil {
		return nil, verifyErr
	}

	return &RedeemPairingResult{
		Request: &PairingRequest{
			ID:                    requestID,
			PairingCodeID:         codeID,
			DeviceName:            deviceName,
			Platform:              platform,
			PublicKeyAlg:          keyAlg,
			PublicKeyB64:          normalizedPub,
			RequestedCapabilities: caps,
			RequestedRole:         reqRole,
			Via:                   normalizedVia,
			MeshEnroll:            meshEnroll,
			ApprovalTokenID:       approvalTokenID,
			State:                 PairingStatePending,
			ExpiresAt:             reqExpires,
			CreatedAt:             now,
		},
		PollToken:    pollToken,
		ApprovalCard: card,
	}, nil
}

type PairingStatusResult struct {
	RequestID     string               `json:"request_id"`
	State         string               `json:"state"`
	DeviceID      string               `json:"device_id,omitempty"`
	Credential    string               `json:"credential,omitempty"`
	MeshBootstrap *MeshBootstrapBundle `json:"mesh_bootstrap,omitempty"`
}

type sealedPairingClaim struct {
	Credential    string               `json:"credential"`
	MeshBootstrap *MeshBootstrapBundle `json:"mesh_bootstrap,omitempty"`
}

func (s *Store) ClaimPairingStatus(ctx context.Context, requestID, pollToken string) (*PairingStatusResult, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	if strings.TrimSpace(requestID) == "" || strings.TrimSpace(pollToken) == "" {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "poll token is required")
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)
	var out *PairingStatusResult
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		var pollHash, state, deviceID, encCred, approvalTokenID, expiresRaw string
		err := dbsqlite.Conn(txCtx, s.db).QueryRowContext(txCtx, `
			SELECT poll_token_sha256, state, device_id, issued_credential_enc, approval_token_id, expires_at
			FROM app_pairing_request
			WHERE id = ?`, requestID).Scan(&pollHash, &state, &deviceID, &encCred, &approvalTokenID, &expiresRaw)
		if errors.Is(err, sql.ErrNoRows) {
			return fault.New(ErrorCodeNotFound, "pairing request not found")
		}
		if err != nil {
			return fmt.Errorf("read pairing request: %w", err)
		}
		if !constantTimeHexEqual(pollHash, sha256Hex(pollToken)) {
			return fault.New(ErrorCodeDeviceUnauthorized, "invalid poll token")
		}
		expiresAt, parseErr := time.Parse(time.RFC3339Nano, expiresRaw)
		if parseErr != nil {
			return fmt.Errorf("parse pairing request expires_at: %w", parseErr)
		}
		switch state {
		case PairingStatePending:
			if !now.Before(expiresAt) {
				if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
					UPDATE app_pairing_request
					SET state = 'expired', device_id = '', issued_credential_enc = '', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
					WHERE id = ? AND state = 'pending'`,
					nowStr, requestID); execErr != nil {
					return fmt.Errorf("expire pending pairing request: %w", execErr)
				}
				if s.approvalCards != nil && approvalTokenID != "" {
					if _, _, cardErr := s.approvalCards.TransitionCardTerminal(txCtx, approvalTokenID, durable.ApprovalCardStateExpired, now); cardErr != nil {
						return fmt.Errorf("expire pairing approval card: %w", cardErr)
					}
				}
				out = &PairingStatusResult{RequestID: requestID, State: PairingStateExpired}
				return nil
			}
			out = &PairingStatusResult{RequestID: requestID, State: PairingStatePending}
			return nil
		case PairingStateRejected, PairingStateExpired:
			out = &PairingStatusResult{RequestID: requestID, State: state}
			return nil
		case PairingStateClaimed:
			return fault.New(ErrorCodePairingClaimed, "pairing credential was already claimed")
		case PairingStateApproved:
			if !now.Before(expiresAt) {
				if deviceID != "" {
					if revErr := s.revokeDeviceRecordsTx(txCtx, deviceID, nowStr); revErr != nil {
						return revErr
					}
				}
				if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
					UPDATE app_pairing_request
					SET state = 'expired', device_id = '', issued_credential_enc = '', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
					WHERE id = ? AND state = 'approved'`,
					nowStr, requestID); execErr != nil {
					return fmt.Errorf("expire approved pairing request: %w", execErr)
				}
				out = &PairingStatusResult{RequestID: requestID, State: PairingStateExpired}
				return nil
			}
			if s.identity == nil {
				return invalidArg("server identity is required to decrypt pairing credential")
			}
			plainPayload, decErr := s.identity.DecryptPairingCredential(requestID, deviceID, encCred)
			if decErr != nil {
				return fmt.Errorf("decrypt issued credential: %w", decErr)
			}
			plainCred := plainPayload
			var meshBootstrap *MeshBootstrapBundle
			if strings.HasPrefix(strings.TrimSpace(plainPayload), "{") {
				var claim sealedPairingClaim
				if uErr := json.Unmarshal([]byte(plainPayload), &claim); uErr == nil && claim.Credential != "" {
					plainCred = claim.Credential
					meshBootstrap = claim.MeshBootstrap
				}
			}
			res, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
				UPDATE app_pairing_request
				SET state = 'claimed', issued_credential_enc = ''
				WHERE id = ? AND state = 'approved' AND expires_at > ?`,
				requestID, nowStr)
			if execErr != nil {
				return fmt.Errorf("claim pairing request: %w", execErr)
			}
			affected, rowsErr := res.RowsAffected()
			if rowsErr != nil {
				return fmt.Errorf("claim pairing request rows affected: %w", rowsErr)
			}
			if affected != 1 {
				return fault.New(ErrorCodePairingClaimed, "pairing credential was already claimed")
			}
			out = &PairingStatusResult{
				RequestID:     requestID,
				State:         PairingStateApproved,
				DeviceID:      deviceID,
				Credential:    plainCred,
				MeshBootstrap: meshBootstrap,
			}
			return nil
		default:
			return fault.New(ErrorCodeInvalidArgument, "unknown pairing request state")
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) CancelPairingRequest(ctx context.Context, requestID, pollToken string) (*PairingStatusResult, *durable.ApprovalCard, error) {
	if s == nil || s.db == nil {
		return nil, nil, invalidArg("app device store requires a database")
	}
	if strings.TrimSpace(requestID) == "" || strings.TrimSpace(pollToken) == "" {
		return nil, nil, fault.New(ErrorCodeDeviceUnauthorized, "poll token is required")
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)
	var out *PairingStatusResult
	var closedCard *durable.ApprovalCard
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		var pollHash, state, deviceID, approvalTokenID string
		err := dbsqlite.Conn(txCtx, s.db).QueryRowContext(txCtx, `
			SELECT poll_token_sha256, state, device_id, approval_token_id
			FROM app_pairing_request
			WHERE id = ?`, requestID).Scan(&pollHash, &state, &deviceID, &approvalTokenID)
		if errors.Is(err, sql.ErrNoRows) {
			return fault.New(ErrorCodeNotFound, "pairing request not found")
		}
		if err != nil {
			return fmt.Errorf("read pairing request for cancel: %w", err)
		}
		if !constantTimeHexEqual(pollHash, sha256Hex(pollToken)) {
			return fault.New(ErrorCodeDeviceUnauthorized, "invalid poll token")
		}
		switch state {
		case PairingStatePending:
			if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
				UPDATE app_pairing_request
				SET state = 'expired', device_id = '', issued_credential_enc = '', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
				WHERE id = ? AND state = 'pending'`,
				nowStr, requestID); execErr != nil {
				return fmt.Errorf("cancel pending pairing request: %w", execErr)
			}
			if s.approvalCards != nil && approvalTokenID != "" {
				transitioned, card, cardErr := s.approvalCards.TransitionCardTerminal(txCtx, approvalTokenID, durable.ApprovalCardStateCancelled, now)
				if cardErr != nil {
					return fmt.Errorf("cancel pairing approval card: %w", cardErr)
				}
				if transitioned {
					closedCard = card
				}
			}
			out = &PairingStatusResult{RequestID: requestID, State: PairingStateExpired}
			return nil
		case PairingStateApproved:
			if deviceID != "" {
				if revErr := s.revokeDeviceRecordsTx(txCtx, deviceID, nowStr); revErr != nil {
					return revErr
				}
			}
			if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
				UPDATE app_pairing_request
				SET state = 'expired', device_id = '', issued_credential_enc = '', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
				WHERE id = ? AND state = 'approved'`,
				nowStr, requestID); execErr != nil {
				return fmt.Errorf("cancel approved pairing request: %w", execErr)
			}
			out = &PairingStatusResult{RequestID: requestID, State: PairingStateExpired}
			return nil
		case PairingStateRejected, PairingStateExpired:
			out = &PairingStatusResult{RequestID: requestID, State: state}
			return nil
		case PairingStateClaimed:
			return fault.New(ErrorCodePairingClaimed, "pairing credential was already claimed")
		default:
			return fault.New(ErrorCodeInvalidArgument, "unknown pairing request state")
		}
	})
	if err != nil {
		return nil, nil, err
	}
	return out, closedCard, nil
}

type grantDigestPayload struct {
	DeviceID              string   `json:"device_id"`
	GrantRequestID        string   `json:"grant_request_id"`
	RequestedCapabilities []string `json:"requested_capabilities"`
}

func (s *Store) CreateGrantRequest(ctx context.Context, deviceID string, requestedCaps []string, requestedBy string) (*GrantRequest, *durable.ApprovalCard, error) {
	if s == nil || s.db == nil {
		return nil, nil, invalidArg("app device store requires a database")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	requestedBy = strings.TrimSpace(requestedBy)
	if deviceID == "" || requestedBy == "" {
		return nil, nil, invalidArg("device_id and requested_by are required")
	}
	caps, err := NormalizeCapabilities(requestedCaps)
	if err != nil {
		return nil, nil, err
	}
	dev, found, err := s.GetDevice(ctx, deviceID)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, fault.New(ErrorCodeNotFound, "device not found")
	}
	if !dev.Active() {
		return nil, nil, fault.New(ErrorCodeDeviceRevoked, "cannot grant capabilities to a revoked device")
	}
	if dev.Platform == PlatformWeb && slices.Contains(caps, CapabilityNodes) {
		return nil, nil, fault.New(ErrorCodeRoleEscalationDenied, "web platform devices cannot hold nodes capability")
	}

	grantTok, err := randomBase32Lower(20)
	if err != nil {
		return nil, nil, err
	}
	grantID := "grnt_" + grantTok
	approvalTok, err := randomBase32Lower(24)
	if err != nil {
		return nil, nil, err
	}
	approvalTokenID := "aprgrant_" + approvalTok
	capsJSON, err := json.Marshal(caps)
	if err != nil {
		return nil, nil, fmt.Errorf("encode grant capabilities: %w", err)
	}
	digestRaw, err := json.Marshal(grantDigestPayload{
		DeviceID:              dev.ID,
		GrantRequestID:        grantID,
		RequestedCapabilities: caps,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("encode grant digest payload: %w", err)
	}
	argsDigest := sha256Hex(string(digestRaw))
	fullArgs := string(digestRaw)
	now := s.nowUTC()
	expiresAt := now.Add(defaultGrantRequestTTL)

	card := &durable.ApprovalCard{
		TokenID:           approvalTokenID,
		ApprovalID:        "device_grant:" + grantID,
		Kind:              durable.ApprovalKindDeviceGrant,
		RiskClass:         durable.ApprovalRiskTrustGrant,
		FreshApproval:     true,
		SignalName:        "device_grant:" + grantID,
		SessionID:         "system/grant/" + grantID,
		TurnID:            grantID,
		ToolName:          "devices.grant",
		ToolVersion:       "v1",
		ArgumentsDigest:   argsDigest,
		Requester:         dev.OwnerID,
		RequesterClass:    string(principal.ClassOwner),
		PersonaID:         "main",
		Channel:           durable.ApprovalChannelApp,
		CardText:          fmt.Sprintf("Grant capabilities [%s] to device %s (%s)", strings.Join(caps, ", "), dev.Name, dev.ID),
		FullArgumentsText: &fullArgs,
		State:             durable.ApprovalCardStatePending,
		CreatedAt:         now,
		ExpiresAt:         expiresAt,
	}

	err = dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			INSERT INTO app_grant_request (
				id, device_id, requested_capabilities_json, approval_token_id, state, requested_by, expires_at, created_at, decided_at
			) VALUES (?, ?, ?, ?, 'pending', ?, ?, ?, '')`,
			grantID, dev.ID, string(capsJSON), approvalTokenID, requestedBy,
			formatUTCNano(expiresAt), formatUTCNano(now),
		); execErr != nil {
			return fmt.Errorf("insert grant request: %w", execErr)
		}
		if s.approvalCards != nil {
			if cardErr := s.approvalCards.CreateCard(txCtx, card); cardErr != nil {
				return cardErr
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	return &GrantRequest{
		ID:                    grantID,
		DeviceID:              dev.ID,
		RequestedCapabilities: caps,
		ApprovalTokenID:       approvalTokenID,
		State:                 GrantStatePending,
		RequestedBy:           requestedBy,
		ExpiresAt:             expiresAt,
		CreatedAt:             now,
	}, card, nil
}

func (s *Store) OnResolved(ctx context.Context, card *durable.ApprovalCard, decision string) error {
	if s == nil || s.db == nil {
		return invalidArg("app device store requires a database")
	}
	if card == nil {
		return nil
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)
	conn := dbsqlite.Conn(ctx, s.db)

	switch card.EffectiveKind() {
	case durable.ApprovalKindPairing:
		return dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
			txConn := dbsqlite.Conn(txCtx, s.db)
			var reqID, codeID, devName, platform, keyAlg, keyB64, capsJSON, reqRole, via, meshEnrollJSON, state string
			err := txConn.QueryRowContext(txCtx, `
				SELECT id, pairing_code_id, device_name, platform, public_key_alg, public_key_b64,
				       requested_capabilities_json, requested_role, via, mesh_enroll_json, state
				FROM app_pairing_request
				WHERE approval_token_id = ?`, card.TokenID).Scan(
				&reqID, &codeID, &devName, &platform, &keyAlg, &keyB64,
				&capsJSON, &reqRole, &via, &meshEnrollJSON, &state,
			)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("load pairing request for settlement: %w", err)
			}
			if state != PairingStatePending {
				return nil
			}
			if !durable.IsApprovedDecision(decision) {
				if _, err := txConn.ExecContext(txCtx, `
					UPDATE app_pairing_request
					SET state = 'rejected', decided_at = ?
					WHERE id = ? AND state = 'pending'`, nowStr, reqID); err != nil {
					return fmt.Errorf("reject pairing request: %w", err)
				}
				return nil
			}
			var ownerID string
			if err := txConn.QueryRowContext(txCtx, `SELECT owner_id FROM app_pairing_code WHERE id = ?`, codeID).Scan(&ownerID); err != nil {
				return fmt.Errorf("load pairing code owner: %w", err)
			}
			var activeCount int
			if err := txConn.QueryRowContext(txCtx, `SELECT COUNT(*) FROM app_device WHERE owner_id = ? AND revoked_at = ''`, ownerID).Scan(&activeCount); err != nil {
				return fmt.Errorf("count active devices: %w", err)
			}
			if activeCount >= s.maxDevices {
				return fault.New(ErrorCodeDeviceLimitReached, fmt.Sprintf("active device limit (%d) reached", s.maxDevices))
			}
			if s.identity == nil {
				return invalidArg("server identity is required to issue device credential")
			}
			deviceID, err := randomBase32Lower(12)
			if err != nil {
				return err
			}
			secret, err := randomBase32Lower(52)
			if err != nil {
				return err
			}
			fullCred := DeviceCredentialPrefix + deviceID + "_" + secret
			idleExp := formatUTCNano(now.Add(s.deviceIdleExpiry))
			deviceVia := NormalizePairingVia(via)
			if _, err := txConn.ExecContext(txCtx, `
				INSERT INTO app_device (
					id, owner_id, principal_id, principal_class, name, platform, via,
					public_key_alg, public_key_b64, capabilities_json,
					secret_sha256, prev_secret_sha256, prev_secret_expires_at, last_rotate_key,
					credential_version, push_provider, push_target, push_environment,
					paired_at, last_seen_at, idle_expires_at, revoked_at
				) VALUES (?, ?, ?, 'owner', ?, ?, ?, ?, ?, ?, ?, '', '', '', 1, '', '', '', ?, ?, ?, '')`,
				deviceID, ownerID, ownerID, devName, platform, deviceVia,
				keyAlg, keyB64, capsJSON, sha256Hex(secret),
				nowStr, nowStr, idleExp,
			); err != nil {
				return fmt.Errorf("insert paired device: %w", err)
			}

			var caps []string
			_ = json.Unmarshal([]byte(capsJSON), &caps)
			var meshEnroll *MeshEnrollRequest
			if trimmed := strings.TrimSpace(meshEnrollJSON); trimmed != "" && trimmed != "{}" && trimmed != "null" {
				var parsed MeshEnrollRequest
				if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
					return fmt.Errorf("decode mesh_enroll_json: %w", err)
				}
				if parsed.NodeID != "" {
					meshEnroll = &parsed
				}
			}

			var meshBootstrap *MeshBootstrapBundle
			if s.onPairingSettled != nil {
				bundle, settleErr := s.onPairingSettled(txCtx, &PairingSettledEvent{
					DeviceID:      deviceID,
					OwnerID:       ownerID,
					DeviceName:    devName,
					Platform:      platform,
					RequestedRole: reqRole,
					Capabilities:  caps,
					MeshEnroll:    meshEnroll,
				})
				if settleErr != nil {
					return settleErr
				}
				meshBootstrap = bundle
			}

			secretPayload := fullCred
			if meshBootstrap != nil {
				encodedClaim, mErr := json.Marshal(sealedPairingClaim{
					Credential:    fullCred,
					MeshBootstrap: meshBootstrap,
				})
				if mErr != nil {
					return fmt.Errorf("encode pairing claim bundle: %w", mErr)
				}
				secretPayload = string(encodedClaim)
			}
			encCred, err := s.identity.EncryptPairingCredential(reqID, deviceID, secretPayload)
			if err != nil {
				return err
			}
			if _, err := txConn.ExecContext(txCtx, `
				UPDATE app_pairing_request
				SET state = 'approved', device_id = ?, issued_credential_enc = ?, decided_at = ?
				WHERE id = ? AND state = 'pending'`,
				deviceID, encCred, nowStr, reqID); err != nil {
				return fmt.Errorf("approve pairing request: %w", err)
			}
			return nil
		})

	case durable.ApprovalKindDeviceGrant:
		var grantID, deviceID, reqCapsJSON, state string
		err := conn.QueryRowContext(ctx, `
			SELECT id, device_id, requested_capabilities_json, state
			FROM app_grant_request
			WHERE approval_token_id = ?`, card.TokenID).Scan(&grantID, &deviceID, &reqCapsJSON, &state)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("load grant request for settlement: %w", err)
		}
		if state != GrantStatePending {
			return nil
		}
		if !durable.IsApprovedDecision(decision) {
			if _, err := conn.ExecContext(ctx, `
				UPDATE app_grant_request
				SET state = 'rejected', decided_at = ?
				WHERE id = ? AND state = 'pending'`, nowStr, grantID); err != nil {
				return fmt.Errorf("reject grant request: %w", err)
			}
			return nil
		}
		var existingCapsJSON, platform, revokedAt string
		if err := conn.QueryRowContext(ctx, `SELECT capabilities_json, platform, revoked_at FROM app_device WHERE id = ?`, deviceID).Scan(&existingCapsJSON, &platform, &revokedAt); err != nil {
			return fmt.Errorf("load device for grant settlement: %w", err)
		}
		if revokedAt != "" {
			return fault.New(ErrorCodeDeviceRevoked, "device was revoked before grant completed")
		}
		var existingCaps, addCaps []string
		if err := json.Unmarshal([]byte(existingCapsJSON), &existingCaps); err != nil {
			return fmt.Errorf("decode existing capabilities: %w", err)
		}
		if err := json.Unmarshal([]byte(reqCapsJSON), &addCaps); err != nil {
			return fmt.Errorf("decode requested capabilities: %w", err)
		}
		if platform == PlatformWeb && slices.Contains(addCaps, CapabilityNodes) {
			return fault.New(ErrorCodeRoleEscalationDenied, "web platform devices cannot hold nodes capability")
		}
		merged, err := NormalizeCapabilities(append(existingCaps, addCaps...))
		if err != nil {
			return err
		}
		mergedJSON, err := json.Marshal(merged)
		if err != nil {
			return fmt.Errorf("encode merged capabilities: %w", err)
		}
		if _, err := conn.ExecContext(ctx, `UPDATE app_device SET capabilities_json = ? WHERE id = ? AND revoked_at = ''`, string(mergedJSON), deviceID); err != nil {
			return fmt.Errorf("update device capabilities: %w", err)
		}
		if _, err := conn.ExecContext(ctx, `UPDATE app_grant_request SET state = 'approved', decided_at = ? WHERE id = ? AND state = 'pending'`, nowStr, grantID); err != nil {
			return fmt.Errorf("approve grant request: %w", err)
		}
		return nil

	default:
		return nil
	}
}

func (s *Store) OnTerminal(ctx context.Context, card *durable.ApprovalCard, _ string) error {
	if s == nil || s.db == nil {
		return invalidArg("app device store requires a database")
	}
	if card == nil {
		return nil
	}
	nowStr := formatUTCNano(s.nowUTC())
	conn := dbsqlite.Conn(ctx, s.db)
	switch card.EffectiveKind() {
	case durable.ApprovalKindPairing:
		_, err := conn.ExecContext(ctx, `
			UPDATE app_pairing_request
			SET state = 'expired', device_id = '', issued_credential_enc = '', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
			WHERE approval_token_id = ? AND state = 'pending'`, nowStr, card.TokenID)
		return err
	case durable.ApprovalKindDeviceGrant:
		_, err := conn.ExecContext(ctx, `
			UPDATE app_grant_request
			SET state = 'expired', decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
			WHERE approval_token_id = ? AND state = 'pending'`, nowStr, card.TokenID)
		return err
	default:
		return nil
	}
}

func ParseDeviceCredential(raw string) (deviceID, secret string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	body, hasPref := strings.CutPrefix(trimmed, DeviceCredentialPrefix)
	if !hasPref {
		return "", "", false
	}
	id, sec, found := strings.Cut(body, "_")
	if !found || len(id) != 12 || len(sec) < 32 || id != strings.ToLower(id) {
		return "", "", false
	}
	return id, sec, true
}

func (s *Store) AuthenticateDevice(ctx context.Context, bearerToken string) (*Device, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	deviceID, secret, ok := ParseDeviceCredential(bearerToken)
	if !ok {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "invalid device credential")
	}
	dev, found, err := s.GetDevice(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "invalid device credential")
	}
	if dev.PrincipalClass != string(principal.ClassOwner) {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "non-owner device is not permitted")
	}
	if !dev.Active() {
		return nil, fault.New(ErrorCodeDeviceRevoked, "device has been revoked")
	}
	now := s.nowUTC()
	if !now.Before(dev.IdleExpiresAt) {
		return nil, fault.New(ErrorCodeDeviceIdleExpired, "device session has expired due to inactivity")
	}
	candHash := sha256Hex(secret)
	matchedCurrent := constantTimeHexEqual(dev.secretSHA256, candHash)
	matchedPrev := !matchedCurrent && dev.prevSecretSHA256 != "" && now.Before(dev.prevSecretExpiresAt) && constantTimeHexEqual(dev.prevSecretSHA256, candHash)
	if !matchedCurrent && !matchedPrev {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "invalid device credential")
	}

	if now.Sub(dev.LastSeenAt) >= lastSeenThrottleWindow {
		nextIdle := now.Add(s.deviceIdleExpiry)
		_, _ = dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
			UPDATE app_device
			SET last_seen_at = ?, idle_expires_at = ?
			WHERE id = ? AND revoked_at = ''`,
			formatUTCNano(now), formatUTCNano(nextIdle), dev.ID)
		dev.LastSeenAt = now
		dev.IdleExpiresAt = nextIdle
	}
	return dev, nil
}

func (s *Store) CheckAndTouchDevice(ctx context.Context, deviceID string) (*Device, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	dev, found, err := s.GetDevice(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fault.New(ErrorCodeDeviceUnauthorized, "unknown device")
	}
	if !dev.Active() {
		return nil, fault.New(ErrorCodeDeviceRevoked, "device has been revoked")
	}
	now := s.nowUTC()
	if !now.Before(dev.IdleExpiresAt) {
		return nil, fault.New(ErrorCodeDeviceIdleExpired, "device session has expired due to inactivity")
	}
	if now.Sub(dev.LastSeenAt) >= lastSeenThrottleWindow {
		nextIdle := now.Add(s.deviceIdleExpiry)
		_, _ = dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
			UPDATE app_device
			SET last_seen_at = ?, idle_expires_at = ?
			WHERE id = ? AND revoked_at = ''`,
			formatUTCNano(now), formatUTCNano(nextIdle), dev.ID)
		dev.LastSeenAt = now
		dev.IdleExpiresAt = nextIdle
	}
	return dev, nil
}

type RotateResult struct {
	DeviceID           string    `json:"device_id"`
	Credential         string    `json:"credential"`
	CredentialVersion  int       `json:"credential_version"`
	PreviousValidUntil time.Time `json:"previous_valid_until"`
}

func (s *Store) RotateDeviceCredential(ctx context.Context, deviceID, idempotencyKey string) (*RotateResult, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	if len(idempotencyKey) > 128 {
		return nil, invalidArg("idempotency key exceeds 128 characters")
	}
	newSecret, err := randomBase32Lower(52)
	if err != nil {
		return nil, err
	}
	now := s.nowUTC()
	var out *RotateResult
	err = dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		dev, found, getErr := s.getDeviceTx(txCtx, deviceID)
		if getErr != nil {
			return getErr
		}
		if !found {
			return fault.New(ErrorCodeNotFound, "device not found")
		}
		if !dev.Active() {
			return fault.New(ErrorCodeDeviceRevoked, "device has been revoked")
		}
		if !now.Before(dev.IdleExpiresAt) {
			return fault.New(ErrorCodeDeviceIdleExpired, "device session has expired due to inactivity")
		}
		newHash := sha256Hex(newSecret)
		nextIdle := now.Add(s.deviceIdleExpiry)
		if idempotencyKey != "" && dev.lastRotateKey == idempotencyKey && dev.prevSecretSHA256 != "" && now.Before(dev.prevSecretExpiresAt) {
			if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
				UPDATE app_device
				SET secret_sha256 = ?, last_seen_at = ?, idle_expires_at = ?
				WHERE id = ? AND revoked_at = ''`,
				newHash, formatUTCNano(now), formatUTCNano(nextIdle), dev.ID); execErr != nil {
				return fmt.Errorf("idempotent rotate device credential: %w", execErr)
			}
			out = &RotateResult{
				DeviceID:           dev.ID,
				Credential:         DeviceCredentialPrefix + dev.ID + "_" + newSecret,
				CredentialVersion:  dev.CredentialVersion,
				PreviousValidUntil: dev.prevSecretExpiresAt,
			}
			return nil
		}
		graceUntil := now.Add(s.tokenRotationGrace)
		nextVersion := dev.CredentialVersion + 1
		if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE app_device
			SET prev_secret_sha256 = secret_sha256,
			    prev_secret_expires_at = ?,
			    secret_sha256 = ?,
			    last_rotate_key = ?,
			    credential_version = ?,
			    last_seen_at = ?,
			    idle_expires_at = ?
			WHERE id = ? AND revoked_at = ''`,
			formatUTCNano(graceUntil), newHash, idempotencyKey, nextVersion,
			formatUTCNano(now), formatUTCNano(nextIdle), dev.ID); execErr != nil {
			return fmt.Errorf("rotate device credential: %w", execErr)
		}
		out = &RotateResult{
			DeviceID:           dev.ID,
			Credential:         DeviceCredentialPrefix + dev.ID + "_" + newSecret,
			CredentialVersion:  nextVersion,
			PreviousValidUntil: graceUntil,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) revokeDeviceRecordsTx(txCtx context.Context, deviceID, nowStr string) error {
	now, parseErr := time.Parse(time.RFC3339Nano, nowStr)
	if parseErr != nil {
		now = s.nowUTC()
	}
	return s.revokeDeviceRecordsWithActorTx(txCtx, deviceID, now, nowStr, "")
}

func (s *Store) revokeDeviceRecordsWithActorTx(txCtx context.Context, deviceID string, now time.Time, nowStr, actorLabel string) error {
	actorLabel = strings.TrimSpace(actorLabel)
	if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
		UPDATE app_device
		SET revoked_at = CASE WHEN revoked_at = '' THEN ? ELSE revoked_at END,
		    push_provider = '',
		    push_target = '',
		    push_environment = ''
		WHERE id = ?`, nowStr, deviceID); execErr != nil {
		return fmt.Errorf("revoke device: %w", execErr)
	}
	if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
		DELETE FROM app_device_push WHERE device_id = ?`, deviceID); execErr != nil {
		return fmt.Errorf("delete revoked device push: %w", execErr)
	}
	if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
		UPDATE app_push_delivery
		SET state = 'superseded', title = '', text = '', fallback_after = '', updated_at = ?
		WHERE device_id = ? AND state IN ('pending', 'held')`, nowStr, deviceID); execErr != nil {
		return fmt.Errorf("supersede revoked device pushes: %w", execErr)
	}
	if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
		UPDATE app_push_delivery
		SET fallback_after = '', title = '', text = '', updated_at = ?
		WHERE device_id = ? AND state = 'sent'`, nowStr, deviceID); execErr != nil {
		return fmt.Errorf("clear revoked device pending fallbacks: %w", execErr)
	}
	if _, execErr := dbsqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
		UPDATE app_web_session
		SET revoked_at = ?,
		    revoked_by_label = CASE WHEN revoked_by_label = '' THEN ? ELSE revoked_by_label END
		WHERE device_id = ? AND revoked_at = ''`, nowStr, actorLabel, deviceID); execErr != nil {
		return fmt.Errorf("revoke device web sessions: %w", execErr)
	}
	if s.onDeviceRevokedNotice != nil {
		revokedID := deviceID
		cb := s.onDeviceRevokedNotice
		label := actorLabel
		revAt := now.UTC()
		dbsqlite.AfterCommit(txCtx, s.db, func() {
			cb(revokedID, label, revAt)
		})
	} else if s.onDeviceRevoked != nil {
		revokedID := deviceID
		cb := s.onDeviceRevoked
		dbsqlite.AfterCommit(txCtx, s.db, func() {
			cb(revokedID)
		})
	}
	return nil
}

func (s *Store) RevokeDevice(ctx context.Context, deviceID string) (*Device, error) {
	return s.RevokeDeviceWithActor(ctx, deviceID, "")
}

func (s *Store) RevokeDeviceWithActor(ctx context.Context, deviceID, actorLabel string) (*Device, error) {
	return s.RevokeDeviceWithOptions(ctx, deviceID, actorLabel, false)
}

func (s *Store) RevokeDeviceWithOptions(ctx context.Context, deviceID, actorLabel string, force bool) (*Device, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	now := s.nowUTC()
	nowStr := formatUTCNano(now)
	var updated *Device
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		dev, found, getErr := s.getDeviceTx(txCtx, deviceID)
		if getErr != nil {
			return getErr
		}
		if !found {
			return fault.New(ErrorCodeNotFound, "device not found")
		}
		if !force && dev.Active() && (dev.Platform == PlatformAndroid || dev.Platform == PlatformIOS) {
			var remainingMobile int
			if qErr := dbsqlite.Conn(txCtx, s.db).QueryRowContext(txCtx, `
				SELECT COUNT(*)
				FROM app_device
				WHERE owner_id = ? AND revoked_at = '' AND platform IN ('android', 'ios') AND id <> ?`,
				dev.OwnerID, dev.ID,
			).Scan(&remainingMobile); qErr != nil {
				return fmt.Errorf("count remaining mobile devices: %w", qErr)
			}
			if remainingMobile < 1 {
				if s.countOwnerPasskeys == nil {
					return fault.New(ErrorCodeLastSignInMethod, "cannot revoke the last sign-in method")
				}
				passkeyCount, pErr := s.countOwnerPasskeys(txCtx, dev.OwnerID)
				if pErr != nil {
					return fmt.Errorf("count owner passkeys: %w", pErr)
				}
				if passkeyCount < 1 {
					return fault.New(ErrorCodeLastSignInMethod, "cannot revoke the last sign-in method")
				}
			}
		}
		if revErr := s.revokeDeviceRecordsWithActorTx(txCtx, dev.ID, now, nowStr, actorLabel); revErr != nil {
			return revErr
		}
		loaded, _, loadErr := s.getDeviceTx(txCtx, dev.ID)
		if loadErr != nil {
			return loadErr
		}
		updated = loaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func (s *Store) CountActiveMobileDevices(ctx context.Context, ownerID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, invalidArg("app device store requires a database")
	}
	var count int
	if err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM app_device
		WHERE owner_id = ? AND revoked_at = '' AND platform IN ('android', 'ios')`,
		strings.TrimSpace(ownerID),
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("count active mobile devices: %w", err)
	}
	return count, nil
}

func (s *Store) HasActiveOwnerDevice(ctx context.Context) (bool, error) {
	if s == nil || s.db == nil {
		return false, invalidArg("app device store requires a database")
	}
	var count int
	if err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM app_device
		WHERE principal_class = 'owner' AND revoked_at = ''`,
	).Scan(&count); err != nil {
		return false, fmt.Errorf("count active owner devices: %w", err)
	}
	return count > 0, nil
}

func (s *Store) RenameDevice(ctx context.Context, deviceID, newName string) (*Device, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	cleaned, err := ValidateDeviceName(newName)
	if err != nil {
		return nil, err
	}
	res, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE app_device SET name = ? WHERE id = ?`, cleaned, deviceID)
	if err != nil {
		return nil, fmt.Errorf("rename device: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("rename device rows affected: %w", err)
	}
	if affected == 0 {
		return nil, fault.New(ErrorCodeNotFound, "device not found")
	}
	dev, _, err := s.GetDevice(ctx, deviceID)
	return dev, err
}

func decodeFlexibleBase64(encoded string, wantLen int) ([]byte, error) {
	if encoded == "" || strings.ContainsAny(encoded, " \t\r\n") {
		return nil, fault.New(ErrorCodePushInvalid, "invalid base64 push key encoding")
	}
	encodings := []*base64.Encoding{
		base64.RawURLEncoding.Strict(),
		base64.URLEncoding.Strict(),
		base64.StdEncoding.Strict(),
		base64.RawStdEncoding.Strict(),
	}
	for _, enc := range encodings {
		raw, err := enc.DecodeString(encoded)
		if err == nil && len(raw) == wantLen {
			return raw, nil
		}
	}
	return nil, fault.New(ErrorCodePushInvalid, "push key encoding or length is invalid")
}

func DecodeWebPushKeys(p256dhB64, authB64 string) (pubBytes, authBytes []byte, canonicalP256DH string, err error) {
	pubBytes, err = decodeFlexibleBase64(strings.TrimSpace(p256dhB64), relayproto.PushP256PublicKeyBytes)
	if err != nil {
		return nil, nil, "", fault.New(ErrorCodePushInvalid, "p256dh must be a 65-byte uncompressed P-256 public key")
	}
	if pubBytes[0] != 0x04 {
		return nil, nil, "", fault.New(ErrorCodePushInvalid, "p256dh must be uncompressed P-256 point")
	}
	if _, keyErr := ecdh.P256().NewPublicKey(pubBytes); keyErr != nil {
		return nil, nil, "", fault.Wrap(ErrorCodePushInvalid, "p256dh is not a valid P-256 public key", keyErr)
	}
	authBytes, err = decodeFlexibleBase64(strings.TrimSpace(authB64), relayproto.PushAuthSecretBytes)
	if err != nil {
		return nil, nil, "", fault.New(ErrorCodePushInvalid, "auth must be a 16-byte Web Push auth secret")
	}
	return pubBytes, authBytes, base64.RawURLEncoding.EncodeToString(pubBytes), nil
}

func (s *Store) encryptPushAuth(deviceID string, authSecret []byte) ([]byte, error) {
	if len(s.pushAuthAEADKey) != 32 {
		return nil, invalidArg("push auth encryption key is not initialized")
	}
	block, err := aes.NewCipher(s.pushAuthAEADKey)
	if err != nil {
		return nil, fmt.Errorf("create push auth cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create push auth gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate push auth nonce: %w", err)
	}
	return gcm.Seal(nonce, nonce, authSecret, []byte(deviceID)), nil
}

func (s *Store) DecryptPushAuth(deviceID string, authEnc []byte) ([]byte, error) {
	if s == nil || len(s.pushAuthAEADKey) != 32 {
		return nil, invalidArg("push auth encryption key is not initialized")
	}
	if len(authEnc) == 0 {
		return nil, nil
	}
	block, err := aes.NewCipher(s.pushAuthAEADKey)
	if err != nil {
		return nil, fmt.Errorf("create push auth cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create push auth gcm: %w", err)
	}
	if len(authEnc) < gcm.NonceSize()+gcm.Overhead() {
		return nil, fault.New(ErrorCodePushInvalid, "encrypted push auth secret is truncated")
	}
	plain, err := gcm.Open(nil, authEnc[:gcm.NonceSize()], authEnc[gcm.NonceSize():], []byte(deviceID))
	if err != nil {
		return nil, fault.Wrap(ErrorCodePushInvalid, "decrypt push auth secret failed", err)
	}
	if len(plain) != relayproto.PushAuthSecretBytes {
		return nil, fault.New(ErrorCodePushInvalid, "decrypted push auth secret has invalid length")
	}
	return plain, nil
}

func (s *Store) UpdateDevicePush(ctx context.Context, deviceID, provider, target, env string, resolver egress.Resolver) (*Device, error) {
	return s.UpsertDevicePush(ctx, &UpsertDevicePushRequest{
		DeviceID:    deviceID,
		Provider:    provider,
		Target:      target,
		Environment: env,
	}, resolver)
}

func (s *Store) UpsertDevicePush(ctx context.Context, req *UpsertDevicePushRequest, resolver egress.Resolver) (*Device, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	if req == nil {
		return nil, invalidArg("push registration request is required")
	}
	deviceID := strings.ToLower(strings.TrimSpace(req.DeviceID))
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	target := strings.TrimSpace(req.Target)
	env := strings.ToLower(strings.TrimSpace(req.Environment))
	p256dh := strings.TrimSpace(req.P256DH)
	authRaw := strings.TrimSpace(req.Auth)

	switch provider {
	case PushProviderGateway:
		if target == "" || len(target) > 4096 {
			return nil, fault.New(ErrorCodePushInvalid, "gateway push handle is invalid")
		}
		if p256dh == "" || authRaw == "" {
			return nil, fault.New(ErrorCodePushInvalid, "gateway push requires p256dh and auth encryption keys")
		}
		env = ""
	case PushProviderAPNs:
		if target == "" || len(target) > 512 {
			return nil, fault.New(ErrorCodePushInvalid, "apns device token is invalid")
		}
		if env == "" {
			env = PushEnvProduction
		}
		if env != PushEnvProduction && env != PushEnvSandbox {
			return nil, fault.New(ErrorCodePushInvalid, "apns push_environment must be production or sandbox")
		}
		p256dh = ""
		authRaw = ""
	case PushProviderFCM:
		if target == "" || len(target) > 4096 {
			return nil, fault.New(ErrorCodePushInvalid, "fcm registration token is invalid")
		}
		if p256dh == "" || authRaw == "" {
			return nil, fault.New(ErrorCodePushInvalid, "fcm push requires p256dh and auth encryption keys")
		}
		env = ""
	case PushProviderUnifiedPush:
		if target == "" || len(target) > 2048 {
			return nil, fault.New(ErrorCodePushInvalid, "unifiedpush endpoint is required")
		}
		if p256dh == "" || authRaw == "" {
			return nil, fault.New(ErrorCodePushInvalid, "unifiedpush requires p256dh and auth encryption keys")
		}
		if _, err := egress.Validate(ctx, target, resolver); err != nil {
			return nil, fault.Wrap(ErrorCodePushInvalid, "unifiedpush endpoint rejected by egress policy", err)
		}
		env = ""
	default:
		return nil, fault.New(ErrorCodePushInvalid, "unsupported push provider")
	}

	var canonicalP256DH string
	var authEnc []byte
	if p256dh != "" || authRaw != "" {
		if p256dh == "" || authRaw == "" {
			return nil, fault.New(ErrorCodePushInvalid, "p256dh and auth must both be provided")
		}
		_, authBytes, normPub, keyErr := DecodeWebPushKeys(p256dh, authRaw)
		if keyErr != nil {
			return nil, keyErr
		}
		enc, encErr := s.encryptPushAuth(deviceID, authBytes)
		clear(authBytes)
		if encErr != nil {
			return nil, encErr
		}
		canonicalP256DH = normPub
		authEnc = enc
	}

	nowStr := formatUTCNano(s.nowUTC())
	tierRaw := strings.TrimSpace(req.NotificationTier)
	tierSpecified := tierRaw != ""
	tier := NotificationTierNeedsMe
	if tierSpecified {
		validatedTier, tierErr := ValidateNotificationTier(tierRaw)
		if tierErr != nil {
			return nil, tierErr
		}
		tier = validatedTier
	}
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var active int
		if qErr := conn.QueryRowContext(txCtx, `SELECT COUNT(*) FROM app_device WHERE id = ? AND revoked_at = ''`, deviceID).Scan(&active); qErr != nil {
			return fmt.Errorf("check active device for push registration: %w", qErr)
		}
		if active == 0 {
			return fault.New(ErrorCodeNotFound, "active device not found")
		}
		updateTierExpr := "app_device_push.notification_tier"
		if tierSpecified {
			updateTierExpr = "excluded.notification_tier"
		}
		if _, execErr := conn.ExecContext(txCtx, `
			INSERT INTO app_device_push (
				device_id, provider, environment, target, p256dh, auth_enc,
				registered_at, checked_at, check_result, notification_tier
			) VALUES (?, ?, ?, ?, ?, ?, ?, '', '', ?)
			ON CONFLICT(device_id) DO UPDATE SET
				provider = excluded.provider,
				environment = excluded.environment,
				target = excluded.target,
				p256dh = excluded.p256dh,
				auth_enc = excluded.auth_enc,
				registered_at = excluded.registered_at,
				checked_at = '',
				check_result = '',
				notification_tier = `+updateTierExpr,
			deviceID, provider, env, target, canonicalP256DH, authEnc, nowStr, tier,
		); execErr != nil {
			return fmt.Errorf("upsert device push: %w", execErr)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	dev, _, err := s.GetDevice(ctx, deviceID)
	return dev, err
}

func (s *Store) UpdateDeviceNotificationTier(ctx context.Context, deviceID, rawTier string) (*Device, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	if deviceID == "" {
		return nil, invalidArg("device_id is required")
	}
	tier, err := ValidateNotificationTier(rawTier)
	if err != nil {
		return nil, err
	}
	err = dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		var active int
		if qErr := conn.QueryRowContext(txCtx, `SELECT COUNT(*) FROM app_device WHERE id = ? AND revoked_at = ''`, deviceID).Scan(&active); qErr != nil {
			return fmt.Errorf("check active device for notification tier: %w", qErr)
		}
		if active == 0 {
			return fault.New(ErrorCodeNotFound, "active device not found")
		}
		res, execErr := conn.ExecContext(txCtx, `
			UPDATE app_device_push
			SET notification_tier = ?
			WHERE device_id = ?`, tier, deviceID)
		if execErr != nil {
			return fmt.Errorf("update notification tier: %w", execErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return fmt.Errorf("notification tier rows affected: %w", affErr)
		}
		if affected == 0 {
			return fault.New(ErrorCodePushNotConfigured, "device has no active push registration")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	dev, _, err := s.GetDevice(ctx, deviceID)
	return dev, err
}

func (s *Store) ClearDevicePush(ctx context.Context, deviceID string) error {
	if s == nil || s.db == nil {
		return invalidArg("app device store requires a database")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	nowStr := formatUTCNano(s.nowUTC())
	return dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		if _, err := conn.ExecContext(txCtx, `DELETE FROM app_device_push WHERE device_id = ?`, deviceID); err != nil {
			return fmt.Errorf("delete device push: %w", err)
		}
		if _, err := conn.ExecContext(txCtx, `
			UPDATE app_device
			SET push_provider = '', push_target = '', push_environment = ''
			WHERE id = ?`, deviceID); err != nil {
			return fmt.Errorf("clear legacy device push: %w", err)
		}
		if _, err := conn.ExecContext(txCtx, `
			UPDATE app_push_delivery
			SET state = 'superseded', title = '', text = '', fallback_after = '', updated_at = ?
			WHERE device_id = ? AND state IN ('pending', 'held')`, nowStr, deviceID); err != nil {
			return fmt.Errorf("supersede cleared device pushes: %w", err)
		}
		if _, err := conn.ExecContext(txCtx, `
			UPDATE app_push_delivery
			SET last_error_code = 'cleared', updated_at = ?
			WHERE device_id = ? AND state = 'failed'
			  AND last_error_code IN ('token_gone', 'fcm_unregistered', 'unifiedpush_unregistered', 'apns_unregistered')`,
			nowStr, deviceID); err != nil {
			return fmt.Errorf("clear unregistered marker: %w", err)
		}
		return nil
	})
}

func (s *Store) ClearDevicePushIfMatches(ctx context.Context, deviceID string, expectedRegisteredAt time.Time, expectedTarget string) (bool, error) {
	if s == nil || s.db == nil {
		return false, invalidArg("app device store requires a database")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	regStr := formatUTCNano(expectedRegisteredAt)
	var removed bool
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		res, execErr := conn.ExecContext(txCtx, `
			DELETE FROM app_device_push
			WHERE device_id = ? AND registered_at = ? AND target = ?`,
			deviceID, regStr, expectedTarget)
		if execErr != nil {
			return fmt.Errorf("cas delete device push: %w", execErr)
		}
		affected, affErr := res.RowsAffected()
		if affErr != nil {
			return fmt.Errorf("cas delete device push rows affected: %w", affErr)
		}
		if affected > 0 {
			removed = true
			if _, clrErr := conn.ExecContext(txCtx, `
				UPDATE app_device
				SET push_provider = '', push_target = '', push_environment = ''
				WHERE id = ? AND push_target = ?`, deviceID, expectedTarget); clrErr != nil {
				return fmt.Errorf("clear legacy push columns after cas delete: %w", clrErr)
			}
		}
		return nil
	})
	return removed, err
}

func (s *Store) RecordDevicePushTestResult(ctx context.Context, deviceID, result string, checkedAt time.Time) error {
	if s == nil || s.db == nil {
		return invalidArg("app device store requires a database")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE app_device_push
		SET checked_at = ?, check_result = ?
		WHERE device_id = ?`,
		formatUTCNano(checkedAt), strings.TrimSpace(result), deviceID)
	if err != nil {
		return fmt.Errorf("record device push test result: %w", err)
	}
	return nil
}

func (s *Store) GetDevicePushStatuses(ctx context.Context, ownerID string) (map[string]DevicePushStatus, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	out := map[string]DevicePushStatus{}
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT d.id,
		       COALESCE(p.provider, ''),
		       COALESCE(p.checked_at, ''),
		       COALESCE(p.check_result, ''),
		       COALESCE(p.notification_tier, 'needs_me'),
		       EXISTS (
		           SELECT 1 FROM app_push_delivery dl
		           WHERE dl.device_id = d.id
		             AND dl.state = 'failed'
		             AND dl.last_error_code IN ('token_gone', 'fcm_unregistered', 'unifiedpush_unregistered', 'apns_unregistered')
		       )
		FROM app_device d
		LEFT JOIN app_device_push p ON p.device_id = d.id
		WHERE d.owner_id = ?`, strings.TrimSpace(ownerID))
	if err != nil {
		return nil, fmt.Errorf("query device push statuses: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var devID, provider, checkedRaw, checkResult, tier string
		var hasUnregistered bool
		if scanErr := rows.Scan(&devID, &provider, &checkedRaw, &checkResult, &tier, &hasUnregistered); scanErr != nil {
			return nil, fmt.Errorf("scan device push status: %w", scanErr)
		}
		if provider != "" {
			checkedFmt := ""
			if checkedRaw != "" {
				if parsed, pErr := time.Parse(time.RFC3339Nano, checkedRaw); pErr == nil {
					checkedFmt = parsed.UTC().Format(time.RFC3339)
				}
			}
			out[devID] = DevicePushStatus{
				State:            PushStatusStateOn,
				Provider:         provider,
				CheckedAt:        checkedFmt,
				CheckResult:      checkResult,
				NotificationTier: tier,
			}
			continue
		}
		if hasUnregistered {
			out[devID] = DevicePushStatus{State: PushStatusStateUnreachable, NotificationTier: tier}
			continue
		}
		out[devID] = DevicePushStatus{State: PushStatusStateOff, NotificationTier: tier}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate device push statuses: %w", err)
	}
	return out, nil
}

func (s *Store) UpdateDeviceVia(ctx context.Context, deviceID, via string) error {
	if s == nil || s.db == nil {
		return invalidArg("app device store requires a database")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	if deviceID == "" {
		return invalidArg("device_id is required")
	}
	normalized := NormalizePairingVia(via)
	if _, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		UPDATE app_device
		SET via = ?
		WHERE id = ? AND revoked_at = '' AND via <> ?`,
		normalized, deviceID, normalized,
	); err != nil {
		return fmt.Errorf("update device via: %w", err)
	}
	return nil
}

const deviceColumns = `
	d.id, d.owner_id, d.principal_id, d.principal_class, d.name, d.platform, d.via,
	d.public_key_alg, d.public_key_b64, d.capabilities_json,
	d.secret_sha256, d.prev_secret_sha256, d.prev_secret_expires_at, d.last_rotate_key,
	d.credential_version,
	COALESCE(p.provider, ''), COALESCE(p.target, ''), COALESCE(p.environment, ''),
	COALESCE(p.p256dh, ''), p.auth_enc, COALESCE(p.registered_at, ''),
	COALESCE(p.checked_at, ''), COALESCE(p.check_result, ''), COALESCE(p.notification_tier, 'needs_me'),
	d.paired_at, d.last_seen_at, d.idle_expires_at, d.revoked_at`

func scanDevice(scanner interface{ Scan(dest ...any) error }) (*Device, error) {
	var d Device
	var capsJSON, prevExpRaw, pairedRaw, lastSeenRaw, idleExpRaw, revokedRaw string
	var pushRegRaw, pushCheckedRaw string
	var pushAuthEnc []byte
	if err := scanner.Scan(
		&d.ID, &d.OwnerID, &d.PrincipalID, &d.PrincipalClass, &d.Name, &d.Platform, &d.Via,
		&d.PublicKeyAlg, &d.PublicKeyB64, &capsJSON,
		&d.secretSHA256, &d.prevSecretSHA256, &prevExpRaw, &d.lastRotateKey,
		&d.CredentialVersion,
		&d.PushProvider, &d.PushTarget, &d.PushEnvironment,
		&d.PushP256DH, &pushAuthEnc, &pushRegRaw,
		&pushCheckedRaw, &d.PushCheckResult, &d.NotificationTier,
		&pairedRaw, &lastSeenRaw, &idleExpRaw, &revokedRaw,
	); err != nil {
		return nil, err
	}
	if len(pushAuthEnc) > 0 {
		d.PushAuthEnc = append([]byte(nil), pushAuthEnc...)
	}
	if err := json.Unmarshal([]byte(capsJSON), &d.Capabilities); err != nil {
		return nil, fmt.Errorf("decode device capabilities: %w", err)
	}
	slices.Sort(d.Capabilities)
	var err error
	if d.PairedAt, err = time.Parse(time.RFC3339Nano, pairedRaw); err != nil {
		return nil, fmt.Errorf("parse paired_at: %w", err)
	}
	if d.LastSeenAt, err = time.Parse(time.RFC3339Nano, lastSeenRaw); err != nil {
		return nil, fmt.Errorf("parse last_seen_at: %w", err)
	}
	if d.IdleExpiresAt, err = time.Parse(time.RFC3339Nano, idleExpRaw); err != nil {
		return nil, fmt.Errorf("parse idle_expires_at: %w", err)
	}
	if prevExpRaw != "" {
		if d.prevSecretExpiresAt, err = time.Parse(time.RFC3339Nano, prevExpRaw); err != nil {
			return nil, fmt.Errorf("parse prev_secret_expires_at: %w", err)
		}
	}
	if revokedRaw != "" {
		if d.RevokedAt, err = time.Parse(time.RFC3339Nano, revokedRaw); err != nil {
			return nil, fmt.Errorf("parse revoked_at: %w", err)
		}
	}
	if pushRegRaw != "" {
		if d.PushRegisteredAt, err = time.Parse(time.RFC3339Nano, pushRegRaw); err != nil {
			return nil, fmt.Errorf("parse push registered_at: %w", err)
		}
	}
	if pushCheckedRaw != "" {
		if d.PushCheckedAt, err = time.Parse(time.RFC3339Nano, pushCheckedRaw); err != nil {
			return nil, fmt.Errorf("parse push checked_at: %w", err)
		}
	}
	return &d, nil
}

func (s *Store) getDeviceTx(ctx context.Context, deviceID string) (*Device, bool, error) {
	row := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+deviceColumns+` FROM app_device d LEFT JOIN app_device_push p ON p.device_id = d.id WHERE d.id = ?`, deviceID)
	dev, err := scanDevice(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read app device: %w", err)
	}
	return dev, true, nil
}

func (s *Store) GetDevice(ctx context.Context, deviceID string) (*Device, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, invalidArg("app device store requires a database")
	}
	return s.getDeviceTx(ctx, strings.ToLower(strings.TrimSpace(deviceID)))
}

func (s *Store) ListDevices(ctx context.Context, ownerID string) ([]Device, error) {
	if s == nil || s.db == nil {
		return nil, invalidArg("app device store requires a database")
	}
	query := `SELECT ` + deviceColumns + ` FROM app_device d LEFT JOIN app_device_push p ON p.device_id = d.id`
	var args []any
	if strings.TrimSpace(ownerID) != "" {
		query += ` WHERE d.owner_id = ?`
		args = append(args, strings.TrimSpace(ownerID))
	}
	query += ` ORDER BY d.paired_at DESC, d.id ASC`
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list app devices: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Device
	for rows.Next() {
		dev, scanErr := scanDevice(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan app device: %w", scanErr)
		}
		out = append(out, *dev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate app devices: %w", err)
	}
	return out, nil
}

func (s *Store) GetPairingRequestByCodeID(ctx context.Context, codeID string) (*PairingRequest, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, invalidArg("app device store requires a database")
	}
	var pr PairingRequest
	var capsJSON, expRaw, createdRaw, decidedRaw string
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT id, pairing_code_id, device_name, platform, public_key_alg, public_key_b64,
		       requested_capabilities_json, via, approval_token_id, state, device_id,
		       expires_at, created_at, decided_at
		FROM app_pairing_request
		WHERE pairing_code_id = ?`, codeID).Scan(
		&pr.ID, &pr.PairingCodeID, &pr.DeviceName, &pr.Platform, &pr.PublicKeyAlg, &pr.PublicKeyB64,
		&capsJSON, &pr.Via, &pr.ApprovalTokenID, &pr.State, &pr.DeviceID, &expRaw, &createdRaw, &decidedRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read pairing request by code: %w", err)
	}
	if err := json.Unmarshal([]byte(capsJSON), &pr.RequestedCapabilities); err != nil {
		return nil, false, fmt.Errorf("decode pairing capabilities: %w", err)
	}
	if pr.ExpiresAt, err = time.Parse(time.RFC3339Nano, expRaw); err != nil {
		return nil, false, err
	}
	if pr.CreatedAt, err = time.Parse(time.RFC3339Nano, createdRaw); err != nil {
		return nil, false, err
	}
	if decidedRaw != "" {
		if pr.DecidedAt, err = time.Parse(time.RFC3339Nano, decidedRaw); err != nil {
			return nil, false, err
		}
	}
	return &pr, true, nil
}

func (s *Store) GetAttachmentUpload(ctx context.Context, sessionID, uploadKey string) (*AttachmentUpload, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, invalidArg("app device store requires a database")
	}
	var rec AttachmentUpload
	var companionsJSON, partJSON, createdRaw string
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT session_id, upload_key, sha256, kind, primary_artifact_id, companion_artifact_ids_json, part_json, created_at
		FROM app_attachment_upload
		WHERE session_id = ? AND upload_key = ?`, sessionID, uploadKey).Scan(
		&rec.SessionID, &rec.UploadKey, &rec.SHA256, &rec.Kind,
		&rec.PrimaryArtifactID, &companionsJSON, &partJSON, &createdRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read attachment upload: %w", err)
	}
	if err := json.Unmarshal([]byte(companionsJSON), &rec.CompanionArtifactID); err != nil {
		return nil, false, fmt.Errorf("decode companion artifact ids: %w", err)
	}
	rec.PartJSON = json.RawMessage(partJSON)
	if rec.CreatedAt, err = time.Parse(time.RFC3339Nano, createdRaw); err != nil {
		return nil, false, err
	}
	return &rec, true, nil
}

func (s *Store) GetAttachmentUploadByArtifactID(ctx context.Context, sessionID, artifactID string) (*AttachmentUpload, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, invalidArg("app device store requires a database")
	}
	var rec AttachmentUpload
	var companionsJSON, partJSON, createdRaw string
	err := dbsqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT session_id, upload_key, sha256, kind, primary_artifact_id, companion_artifact_ids_json, part_json, created_at
		FROM app_attachment_upload
		WHERE session_id = ? AND primary_artifact_id = ?
		LIMIT 1`, sessionID, artifactID).Scan(
		&rec.SessionID, &rec.UploadKey, &rec.SHA256, &rec.Kind,
		&rec.PrimaryArtifactID, &companionsJSON, &partJSON, &createdRaw,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read attachment upload by artifact id: %w", err)
	}
	if err := json.Unmarshal([]byte(companionsJSON), &rec.CompanionArtifactID); err != nil {
		return nil, false, fmt.Errorf("decode companion artifact ids: %w", err)
	}
	rec.PartJSON = json.RawMessage(partJSON)
	if rec.CreatedAt, err = time.Parse(time.RFC3339Nano, createdRaw); err != nil {
		return nil, false, err
	}
	return &rec, true, nil
}

func (s *Store) SaveAttachmentUpload(ctx context.Context, rec *AttachmentUpload) error {
	if s == nil || s.db == nil {
		return invalidArg("app device store requires a database")
	}
	if rec == nil || rec.SessionID == "" || rec.UploadKey == "" || len(rec.SHA256) != 64 || rec.PrimaryArtifactID == "" {
		return invalidArg("attachment upload record is incomplete")
	}
	companions := rec.CompanionArtifactID
	if companions == nil {
		companions = []string{}
	}
	compJSON, err := json.Marshal(companions)
	if err != nil {
		return fmt.Errorf("encode companion artifact ids: %w", err)
	}
	partJSON := string(rec.PartJSON)
	if partJSON == "" {
		partJSON = "{}"
	}
	createdAt := rec.CreatedAt
	if createdAt.IsZero() {
		createdAt = s.nowUTC()
	}
	_, err = dbsqlite.Conn(ctx, s.db).ExecContext(ctx, `
		INSERT INTO app_attachment_upload (
			session_id, upload_key, sha256, kind, primary_artifact_id, companion_artifact_ids_json, part_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.SessionID, rec.UploadKey, rec.SHA256, rec.Kind, rec.PrimaryArtifactID,
		string(compJSON), partJSON, formatUTCNano(createdAt),
	)
	if err != nil {
		classified := dbsqlite.Classify(err)
		if fault.HasCode(classified, dbsqlite.ErrorCodeConstraintUnique) {
			existing, found, getErr := s.GetAttachmentUpload(ctx, rec.SessionID, rec.UploadKey)
			if getErr == nil && found {
				if existing.SHA256 != rec.SHA256 {
					return fault.New(ErrorCodeUploadKeyConflict, "upload_key already bound to different content")
				}
				return nil
			}
		}
		return fmt.Errorf("save attachment upload: %w", err)
	}
	return nil
}

type expiredPairingRow struct {
	state           string
	deviceID        string
	approvalTokenID string
}

func (s *Store) listExpiredPairingRequestsTx(txCtx context.Context, nowStr string) ([]expiredPairingRow, error) {
	rows, qErr := dbsqlite.Conn(txCtx, s.db).QueryContext(txCtx, `
		SELECT state, device_id, approval_token_id
		FROM app_pairing_request
		WHERE state IN ('pending', 'approved') AND expires_at <= ?`, nowStr)
	if qErr != nil {
		return nil, fmt.Errorf("query expired pairing requests: %w", qErr)
	}
	defer func() { _ = rows.Close() }()
	var expired []expiredPairingRow
	for rows.Next() {
		var item expiredPairingRow
		if scanErr := rows.Scan(&item.state, &item.deviceID, &item.approvalTokenID); scanErr != nil {
			return nil, fmt.Errorf("scan expired pairing request: %w", scanErr)
		}
		expired = append(expired, item)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, fmt.Errorf("iterate expired pairing requests: %w", rowsErr)
	}
	return expired, nil
}

func (s *Store) ScrubExpired(ctx context.Context) (int64, error) {
	if s == nil || s.db == nil {
		return 0, invalidArg("app device store requires a database")
	}
	now := s.nowUTC()
	nowStr := formatUTCNano(now)
	var total int64
	err := dbsqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, s.db)
		expired, listErr := s.listExpiredPairingRequestsTx(txCtx, nowStr)
		if listErr != nil {
			return listErr
		}
		for _, item := range expired {
			if item.state == PairingStateApproved && item.deviceID != "" {
				if revErr := s.revokeDeviceRecordsTx(txCtx, item.deviceID, nowStr); revErr != nil {
					return revErr
				}
			}
			if item.state == PairingStatePending && s.approvalCards != nil && item.approvalTokenID != "" {
				if _, _, cardErr := s.approvalCards.TransitionCardTerminal(txCtx, item.approvalTokenID, durable.ApprovalCardStateExpired, now); cardErr != nil {
					return fmt.Errorf("expire stale pairing approval card: %w", cardErr)
				}
			}
		}

		res, err := conn.ExecContext(txCtx, `
			UPDATE app_pairing_request
			SET state = 'expired',
			    device_id = '',
			    issued_credential_enc = '',
			    decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
			WHERE state IN ('pending', 'approved') AND expires_at <= ?`, nowStr, nowStr)
		if err != nil {
			return fmt.Errorf("scrub expired pairing requests: %w", err)
		}
		n, _ := res.RowsAffected()
		total += n

		res, err = conn.ExecContext(txCtx, `
			UPDATE app_grant_request
			SET state = 'expired',
			    decided_at = CASE WHEN decided_at = '' THEN ? ELSE decided_at END
			WHERE state = 'pending' AND expires_at <= ?`, nowStr, nowStr)
		if err != nil {
			return fmt.Errorf("scrub expired grant requests: %w", err)
		}
		n, _ = res.RowsAffected()
		total += n

		res, err = conn.ExecContext(txCtx, `DELETE FROM app_approval_challenge WHERE expires_at <= ?`, nowStr)
		if err != nil {
			return fmt.Errorf("purge expired approval challenges: %w", err)
		}
		n, _ = res.RowsAffected()
		total += n

		res, err = conn.ExecContext(txCtx, `DELETE FROM app_operation_challenge WHERE expires_at <= ?`, nowStr)
		if err != nil {
			return fmt.Errorf("purge expired operation challenges: %w", err)
		}
		n, _ = res.RowsAffected()
		total += n

		codeCutoffStr := formatUTCNano(now.Add(-pairingCodeRetentionWindow))
		res, err = conn.ExecContext(txCtx, `
			DELETE FROM app_pairing_code
			WHERE expires_at <= ?
			  AND (consumed_at = '' OR consumed_at <= ?)
			  AND NOT EXISTS (SELECT 1 FROM app_pairing_request r WHERE r.pairing_code_id = app_pairing_code.id AND r.state = 'pending')`,
			codeCutoffStr, codeCutoffStr)
		if err != nil {
			return fmt.Errorf("purge expired pairing codes: %w", err)
		}
		n, _ = res.RowsAffected()
		total += n

		res, err = conn.ExecContext(txCtx, `DELETE FROM app_web_auth_challenge WHERE expires_at <= ?`, nowStr)
		if err != nil {
			return fmt.Errorf("purge expired web auth challenges: %w", err)
		}
		n, _ = res.RowsAffected()
		total += n

		sessionCutoffStr := formatUTCNano(now.Add(-WebSessionScrubRetention))
		res, err = conn.ExecContext(txCtx, `
			DELETE FROM app_web_session
			WHERE (revoked_at <> '' AND revoked_at <= ?)
			   OR idle_expires_at <= ?
			   OR expires_at <= ?`,
			sessionCutoffStr, sessionCutoffStr, sessionCutoffStr)
		if err != nil {
			return fmt.Errorf("purge expired web sessions: %w", err)
		}
		n, _ = res.RowsAffected()
		total += n

		lockoutCutoffStr := formatUTCNano(now.Add(-WebLockoutScrubRetention))
		res, err = conn.ExecContext(txCtx, `
			DELETE FROM app_web_login_lockout
			WHERE (locked_until = '' OR locked_until <= ?)
			  AND window_started_at <= ?`,
			nowStr, lockoutCutoffStr)
		if err != nil {
			return fmt.Errorf("purge expired web login lockouts: %w", err)
		}
		n, _ = res.RowsAffected()
		total += n

		res, err = conn.ExecContext(txCtx, `DELETE FROM app_web_qr_login WHERE expires_at <= ?`, nowStr)
		if err != nil {
			return fmt.Errorf("purge expired web qr logins: %w", err)
		}
		n, _ = res.RowsAffected()
		total += n

		res, err = conn.ExecContext(txCtx, `DELETE FROM app_web_cli_login_code WHERE expires_at <= ?`, nowStr)
		if err != nil {
			return fmt.Errorf("purge expired web cli login codes: %w", err)
		}
		n, _ = res.RowsAffected()
		total += n
		return nil
	})
	return total, err
}

type BootstrapOwnerDeviceRequest struct {
	OwnerID      string
	DeviceName   string
	Platform     string
	PublicKeyAlg string
	PublicKeyB64 string
	Capabilities []string
}

func (s *Store) CreateBootstrapOwnerDevice(ctx context.Context, req *BootstrapOwnerDeviceRequest) (*Device, string, error) {
	if s == nil || s.db == nil {
		return nil, "", invalidArg("app device store requires a database")
	}
	if req == nil {
		return nil, "", invalidArg("bootstrap owner device request is required")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	if ownerID == "" {
		ownerID = principal.OwnerID
	}
	devName, err := ValidateDeviceName(req.DeviceName)
	if err != nil {
		return nil, "", err
	}
	platform, err := ValidatePlatform(req.Platform)
	if err != nil {
		return nil, "", err
	}
	keyAlg := strings.ToLower(strings.TrimSpace(req.PublicKeyAlg))
	normalizedPub, err := NormalizeDevicePublicKey(keyAlg, req.PublicKeyB64)
	if err != nil {
		return nil, "", err
	}
	capsInput := append([]string{
		CapabilityChat,
		CapabilityApprovals,
		CapabilityNotifications,
		CapabilityConfigAdmin,
	}, req.Capabilities...)
	caps, err := NormalizeCapabilities(capsInput)
	if err != nil {
		return nil, "", err
	}
	if platform == PlatformWeb && slices.Contains(caps, CapabilityNodes) {
		return nil, "", fault.New(ErrorCodeRoleEscalationDenied, "web platform devices cannot hold nodes capability")
	}
	capsJSON, err := json.Marshal(caps)
	if err != nil {
		return nil, "", fmt.Errorf("encode bootstrap owner capabilities: %w", err)
	}
	deviceID, err := randomBase32Lower(12)
	if err != nil {
		return nil, "", err
	}
	secretRaw, err := randomBase32Lower(52)
	if err != nil {
		return nil, "", err
	}
	fullCred := DeviceCredentialPrefix + deviceID + "_" + secretRaw
	now := s.nowUTC()
	nowStr := formatUTCNano(now)
	idleExp := now.Add(s.deviceIdleExpiry)
	idleExpStr := formatUTCNano(idleExp)

	conn := dbsqlite.Conn(ctx, s.db)
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform, via,
			public_key_alg, public_key_b64, capabilities_json,
			secret_sha256, prev_secret_sha256, prev_secret_expires_at, last_rotate_key,
			credential_version, push_provider, push_target, push_environment,
			paired_at, last_seen_at, idle_expires_at, revoked_at
		) VALUES (?, ?, ?, 'owner', ?, ?, 'local', ?, ?, ?, ?, '', '', '', 1, '', '', '', ?, ?, ?, '')`,
		deviceID, ownerID, ownerID, devName, platform,
		keyAlg, normalizedPub, string(capsJSON), sha256Hex(secretRaw),
		nowStr, nowStr, idleExpStr,
	); err != nil {
		return nil, "", fmt.Errorf("insert bootstrap owner device: %w", err)
	}

	return &Device{
		ID:                deviceID,
		OwnerID:           ownerID,
		PrincipalID:       ownerID,
		PrincipalClass:    string(principal.ClassOwner),
		Name:              devName,
		Platform:          platform,
		Via:               PairingViaLocal,
		PublicKeyAlg:      keyAlg,
		PublicKeyB64:      normalizedPub,
		Capabilities:      caps,
		CredentialVersion: 1,
		PairedAt:          now,
		LastSeenAt:        now,
		IdleExpiresAt:     idleExp,
	}, fullCred, nil
}
