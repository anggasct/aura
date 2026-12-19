package avatar

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"strings"
	"time"
)

type ProfileBroadcaster interface {
	PublishProfileUpdated(ownerID string, profile *Profile)
}

type ServiceDeps struct {
	Store       *SQLiteStore
	DeviceKeys  DeviceKeyLookup
	Broadcaster ProfileBroadcaster
	Now         func() time.Time
	Logger      *slog.Logger
}

type Service struct {
	store       *SQLiteStore
	deviceKeys  DeviceKeyLookup
	challenges  *ConsentChallengeStore
	broadcaster ProfileBroadcaster
	now         func() time.Time
	logger      *slog.Logger
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "avatar service deps must not be nil")
	}
	if deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "avatar store must not be nil")
	}
	now := deps.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		store:       deps.Store,
		deviceKeys:  deps.DeviceKeys,
		challenges:  NewConsentChallengeStore(now),
		broadcaster: deps.Broadcaster,
		now:         now,
		logger:      logger,
	}, nil
}

func (s *Service) ListPresets() []PresetDescriptor {
	return BuiltinPresets()
}

func (s *Service) IssueConsentChallenge(ownerID, deviceID string) (ConsentChallenge, error) {
	if s == nil || s.challenges == nil {
		return ConsentChallenge{}, errorf(ErrorCodeUnavailable, "avatar service is unavailable")
	}
	return s.challenges.Issue(ownerID, deviceID)
}

func (s *Service) GetProfile(ctx context.Context, ownerID, agentID string) (Profile, error) {
	if s == nil || s.store == nil {
		return Profile{}, errorf(ErrorCodeUnavailable, "avatar service is unavailable")
	}
	cleanOwner := strings.TrimSpace(ownerID)
	if cleanOwner == "" {
		return Profile{}, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	cleanAgent, err := ValidateAgentID(agentID)
	if err != nil {
		return Profile{}, err
	}
	profile, _, err := s.store.GetProfile(ctx, cleanOwner, cleanAgent)
	if err != nil {
		return Profile{}, err
	}
	return profile, nil
}

func (s *Service) ListProfiles(ctx context.Context, ownerID string) ([]Profile, error) {
	if s == nil || s.store == nil {
		return nil, errorf(ErrorCodeUnavailable, "avatar service is unavailable")
	}
	cleanOwner := strings.TrimSpace(ownerID)
	if cleanOwner == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	return s.store.ListProfiles(ctx, cleanOwner)
}

func (s *Service) SetProfile(ctx context.Context, ownerID string, req *SetProfileRequest) (Profile, error) {
	saved, err := s.setProfileDB(ctx, ownerID, req)
	if err != nil {
		return Profile{}, err
	}
	s.broadcastProfile(strings.TrimSpace(ownerID), &saved)
	return saved, nil
}

func (s *Service) setProfileDB(ctx context.Context, ownerID string, req *SetProfileRequest) (Profile, error) {
	if s == nil || s.store == nil {
		return Profile{}, errorf(ErrorCodeUnavailable, "avatar service is unavailable")
	}
	if req == nil {
		return Profile{}, errorf(ErrorCodeInvalidArgument, "avatar set request is required")
	}
	cleanOwner := strings.TrimSpace(ownerID)
	if cleanOwner == "" {
		return Profile{}, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	agentID, err := ValidateAgentID(req.AgentID)
	if err != nil {
		return Profile{}, err
	}

	current, _, err := s.store.GetProfile(ctx, cleanOwner, agentID)
	if err != nil {
		return Profile{}, err
	}

	next := current
	next.OwnerID = cleanOwner
	next.AgentID = agentID

	presetChanged := false
	accentChanged := false
	if req.PresetID != nil {
		preset := strings.TrimSpace(*req.PresetID)
		if !IsValidPreset(preset) {
			return Profile{}, errorf(ErrorCodeInvalidPreset, "unsupported avatar preset")
		}
		next.PresetID = preset
		presetChanged = true
	}
	if req.DisplayScope != nil {
		scope := strings.TrimSpace(*req.DisplayScope)
		if !IsValidDisplayScope(scope) {
			return Profile{}, errorf(ErrorCodeInvalidArgument, "display_scope must be off, talk_only, or talk_and_home")
		}
		next.DisplayScope = scope
	}
	if req.RenderQuality != nil {
		quality := strings.TrimSpace(*req.RenderQuality)
		if !IsValidRenderQuality(quality) {
			return Profile{}, errorf(ErrorCodeInvalidArgument, "render_quality must be auto, standard, or minimal")
		}
		next.RenderQuality = quality
	}
	if req.AccentToken != nil {
		accent := strings.TrimSpace(*req.AccentToken)
		if !IsValidAccentToken(accent) {
			return Profile{}, errorf(ErrorCodeInvalidArgument, "unsupported avatar accent token")
		}
		next.AccentToken = accent
		accentChanged = true
	}
	if req.LikenessClass != nil {
		likeness, lErr := ValidateLikenessClass(*req.LikenessClass)
		if lErr != nil {
			return Profile{}, lErr
		}
		next.LikenessClass = likeness
	}
	if req.ConsentID != nil {
		next.ConsentID = strings.TrimSpace(*req.ConsentID)
	}

	if len(req.RigManifest) > 0 {
		manifest, mErr := ParseAndValidateManifest(req.RigManifest)
		if mErr != nil {
			return Profile{}, mErr
		}
		next.RigManifest = manifest
	} else if presetChanged || accentChanged {
		next.RigManifest = DefaultRigManifest(next.PresetID, next.AccentToken)
	} else if err := ValidateManifest(&next.RigManifest); err != nil {
		next.RigManifest = DefaultRigManifest(next.PresetID, next.AccentToken)
	}

	if next.LikenessClass != LikenessRealPerson {
		next.ConsentID = ""
	}
	return s.store.UpsertProfile(ctx, &next)
}

func (s *Service) ClearProfile(ctx context.Context, ownerID string, req *ClearProfileRequest) (Profile, error) {
	saved, err := s.clearProfileDB(ctx, ownerID, req)
	if err != nil {
		return Profile{}, err
	}
	s.broadcastProfile(strings.TrimSpace(ownerID), &saved)
	return saved, nil
}

func (s *Service) clearProfileDB(ctx context.Context, ownerID string, req *ClearProfileRequest) (Profile, error) {
	if s == nil || s.store == nil {
		return Profile{}, errorf(ErrorCodeUnavailable, "avatar service is unavailable")
	}
	if req == nil {
		return Profile{}, errorf(ErrorCodeInvalidArgument, "avatar clear request is required")
	}
	cleanOwner := strings.TrimSpace(ownerID)
	if cleanOwner == "" {
		return Profile{}, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	agentID, err := ValidateAgentID(req.AgentID)
	if err != nil {
		return Profile{}, err
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	var preset, scope string
	switch mode {
	case "", "default", PresetObsidianOrb:
		preset = PresetObsidianOrb
		scope = DisplayScopeTalkAndHome
	case "none", "off":
		preset = PresetNone
		scope = DisplayScopeOff
	default:
		return Profile{}, errorf(ErrorCodeInvalidArgument, "clear mode must be default or none")
	}

	profile := Profile{
		OwnerID:       cleanOwner,
		AgentID:       agentID,
		PresetID:      preset,
		DisplayScope:  scope,
		RenderQuality: RenderQualityAuto,
		AccentToken:   AccentElectricCyan,
		LikenessClass: LikenessSyntheticAI,
		ConsentID:     "",
		RigManifest:   DefaultRigManifest(preset, AccentElectricCyan),
	}
	return s.store.UpsertProfile(ctx, &profile)
}

func (s *Service) RecordConsent(ctx context.Context, ownerID string, req *RecordConsentRequest) (ConsentRecord, error) {
	if s == nil || s.store == nil {
		return ConsentRecord{}, errorf(ErrorCodeUnavailable, "avatar service is unavailable")
	}
	cleanOwner := strings.TrimSpace(ownerID)
	if cleanOwner == "" {
		return ConsentRecord{}, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	now := s.now().UTC()
	v, err := VerifyOwnerConsentSignature(ctx, s.deviceKeys, s.challenges, cleanOwner, req, now)
	if err != nil {
		return ConsentRecord{}, err
	}
	rec := ConsentRecord{
		ID:                     newConsentID(),
		OwnerID:                cleanOwner,
		SubjectType:            v.SubjectType,
		SubjectLabel:           v.SubjectLabel,
		ConsentStatementSHA256: v.ConsentStatementSHA256,
		OwnerDeviceID:          v.OwnerDeviceID,
		OwnerSignatureAlg:      v.OwnerSignatureAlg,
		OwnerSignatureB64:      v.OwnerSignatureB64,
		BiometricVerified:      true,
		GrantedAt:              now,
	}
	return s.store.CreateConsent(ctx, &rec)
}

func (s *Service) RevokeConsent(ctx context.Context, ownerID, consentID string) (ConsentRecord, []Profile, error) {
	rec, affected, err := s.revokeConsentDB(ctx, ownerID, consentID)
	if err != nil {
		return ConsentRecord{}, nil, err
	}
	cleanOwner := strings.TrimSpace(ownerID)
	for i := range affected {
		s.broadcastProfile(cleanOwner, &affected[i])
	}
	return rec, affected, nil
}

func (s *Service) revokeConsentDB(ctx context.Context, ownerID, consentID string) (ConsentRecord, []Profile, error) {
	if s == nil || s.store == nil {
		return ConsentRecord{}, nil, errorf(ErrorCodeUnavailable, "avatar service is unavailable")
	}
	cleanOwner := strings.TrimSpace(ownerID)
	cleanConsent := strings.TrimSpace(consentID)
	if cleanOwner == "" || cleanConsent == "" {
		return ConsentRecord{}, nil, errorf(ErrorCodeInvalidArgument, "owner_id and consent_id are required")
	}
	return s.store.RevokeConsentAndResetProfiles(ctx, cleanOwner, cleanConsent)
}

func (s *Service) StylizeImage(ctx context.Context, ownerID string, req *StylizeImageRequest) (Profile, error) {
	if s == nil || s.store == nil {
		return Profile{}, errorf(ErrorCodeUnavailable, "avatar service is unavailable")
	}
	if req == nil {
		return Profile{}, errorf(ErrorCodeInvalidArgument, "stylize image request is required")
	}
	cleanOwner := strings.TrimSpace(ownerID)
	if cleanOwner == "" {
		return Profile{}, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	agentID, err := ValidateAgentID(req.AgentID)
	if err != nil {
		return Profile{}, err
	}
	likenessClass, err := ValidateLikenessClass(req.LikenessClass)
	if err != nil {
		return Profile{}, err
	}
	if req.ContainsRealPerson {
		likenessClass = LikenessRealPerson
	}
	consentID := strings.TrimSpace(req.ConsentID)
	if likenessClass == LikenessRealPerson && consentID == "" {
		return Profile{}, errorf(ErrorCodeLikenessConsentRequired, "active signed consent record is required for real-person likeness")
	}
	if likenessClass != LikenessRealPerson {
		consentID = ""
	}

	manifest, err := DistillStylizedRigFromImage(ctx, req.ImageBytes, req.DeclaredMIME)
	if err != nil {
		return Profile{}, err
	}

	current, _, err := s.store.GetProfile(ctx, cleanOwner, agentID)
	if err != nil {
		return Profile{}, err
	}

	accent := cmp.Or(strings.TrimSpace(req.AccentToken), current.AccentToken, AccentElectricCyan)
	if !IsValidAccentToken(accent) {
		return Profile{}, errorf(ErrorCodeInvalidArgument, "unsupported avatar accent token")
	}
	scope := cmp.Or(strings.TrimSpace(req.DisplayScope), current.DisplayScope, DisplayScopeTalkAndHome)
	if !IsValidDisplayScope(scope) {
		return Profile{}, errorf(ErrorCodeInvalidArgument, "display_scope must be off, talk_only, or talk_and_home")
	}
	quality := cmp.Or(strings.TrimSpace(req.RenderQuality), current.RenderQuality, RenderQualityAuto)
	if !IsValidRenderQuality(quality) {
		return Profile{}, errorf(ErrorCodeInvalidArgument, "render_quality must be auto, standard, or minimal")
	}

	next := Profile{
		OwnerID:       cleanOwner,
		AgentID:       agentID,
		PresetID:      PresetCustomStylized,
		DisplayScope:  scope,
		RenderQuality: quality,
		AccentToken:   accent,
		LikenessClass: likenessClass,
		ConsentID:     consentID,
		RigManifest:   manifest,
	}
	saved, err := s.store.UpsertProfile(ctx, &next)
	if err != nil {
		return Profile{}, err
	}
	s.broadcastProfile(cleanOwner, &saved)
	return saved, nil
}

func (s *Service) broadcastProfile(ownerID string, profile *Profile) {
	if s.broadcaster != nil && profile != nil {
		s.broadcaster.PublishProfileUpdated(ownerID, profile)
	}
}

func newConsentID() string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "avc_" + hex.EncodeToString([]byte(time.Now().UTC().Format("20060102150405.000000000")))
	}
	return "avc_" + hex.EncodeToString(raw[:])
}
