package constitution

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	defaultL1CleanRuns = 5
	defaultL2CleanRuns = 20
	minDeadManDays     = 14
)

type InFlightCanceller interface {
	CancelOwnerInFlight(ctx context.Context, ownerID, reason string) (InFlightCancelResult, error)
}

type InFlightCancelResult struct {
	DurableRunsCancelled int `json:"durable_runs_cancelled"`
	ExecJobsCancelled    int `json:"exec_jobs_cancelled"`
	ChildRunsCancelled   int `json:"child_runs_cancelled"`
}

type ArchiveEstatePort interface {
	ExportPreserveCircles(ctx context.Context, ownerID, outputPath string, preserveCircles []string, preserveBindings []ResourceBindingRecord) (string, error)
	ForgetResource(ctx context.Context, ownerID, targetKind, targetID, reason string) error
}

type TrusteeNotifier interface {
	NotifyTrustees(ctx context.Context, ownerID, reason string) error
}

type EstateChallengeNotifier interface {
	NotifyEstateChallenge(ctx context.Context, ownerID, challengeNonce string) error
}

type DailySpendTracker interface {
	DailySpendUSD(ctx context.Context, ownerID string) (float64, error)
}

type OrderSpendQuote struct {
	OrderID        string
	MaxChargeMinor int64
	Currency       string
}

type PurchaseSpendResolver interface {
	ResolveOrderSpend(ctx context.Context, ownerID, orderID string) (OrderSpendQuote, error)
	DailyPurchaseSpendMinor(ctx context.Context, ownerID, currency string) (int64, error)
	MonthlyPurchaseSpendMinor(ctx context.Context, ownerID, currency string) (int64, error)
}

type LimitsAlertNotifier interface {
	NotifyPendingLoosening(ctx context.Context, ownerID string, rec *PendingChangeRecord) error
	NotifyPendingPromoted(ctx context.Context, ownerID string, rec *PendingChangeRecord, version int) error
	NotifyPendingSuperseded(ctx context.Context, ownerID string, rec *PendingChangeRecord, reason string) error
	NotifyImmediateOverride(ctx context.Context, ownerID string, res *SetResult, summary string) error
}

type ServiceDeps struct {
	Config            Config
	Store             *SQLiteStore
	Keys              *KeyStore
	CircleKey         *CircleKeyRing
	Anchor            *TrustAnchor
	Crypto            *CryptoRegistry
	Canceller         InFlightCanceller
	Archive           ArchiveEstatePort
	Trustees          TrusteeNotifier
	ChallengeNotifier EstateChallengeNotifier
	Spend             DailySpendTracker
	PurchaseSpend     PurchaseSpendResolver
	LimitModel        LimitModelPort
	LimitsNotifier    LimitsAlertNotifier
	PermanentL0Check  func(opClass string) bool
	OnActivate        func(ctx context.Context) error
	OnChange          func(ctx context.Context)
	TimelockDelay     time.Duration
	Now               func() time.Time
	Logger            *slog.Logger
}

type Service struct {
	cfg               Config
	store             *SQLiteStore
	keys              *KeyStore
	circleKey         *CircleKeyRing
	anchor            *TrustAnchor
	crypto            *CryptoRegistry
	canceller         InFlightCanceller
	archive           ArchiveEstatePort
	trustees          TrusteeNotifier
	challengeNotifier EstateChallengeNotifier
	spend             DailySpendTracker
	purchaseSpend     PurchaseSpendResolver
	limitModel        LimitModelPort
	limitsNotifier    LimitsAlertNotifier
	permanentL0Check  func(opClass string) bool
	onActivate        func(ctx context.Context) error
	onChange          func(ctx context.Context)
	timelockDelay     time.Duration
	now               func() time.Time
	logger            *slog.Logger

	mu sync.Mutex
}

var _ ConstitutionGate = (*Service)(nil)

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "constitution service deps must not be nil")
	}
	if deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "constitution store must not be nil")
	}
	now := deps.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	cryptoReg := deps.Crypto
	if cryptoReg == nil {
		cryptoReg = NewDefaultCryptoRegistry()
	}
	keys := deps.Keys
	if keys == nil {
		var err error
		keys, err = NewKeyStore("", now)
		if err != nil {
			return nil, err
		}
	}
	circleKey := deps.CircleKey
	if circleKey == nil {
		var err error
		circleKey, err = NewCircleKeyRing("")
		if err != nil {
			return nil, err
		}
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	cfg := deps.Config
	if cfg.DeadManGraceHours == 0 {
		cfg.DeadManGraceHours = DefaultDeadManGraceHours
	}
	timelockDelay := deps.TimelockDelay
	if timelockDelay <= 0 {
		timelockDelay = DefaultLooseningTimelock
	}
	return &Service{
		cfg:               cfg,
		store:             deps.Store,
		keys:              keys,
		circleKey:         circleKey,
		anchor:            deps.Anchor,
		crypto:            cryptoReg,
		canceller:         deps.Canceller,
		archive:           deps.Archive,
		trustees:          deps.Trustees,
		challengeNotifier: deps.ChallengeNotifier,
		spend:             deps.Spend,
		purchaseSpend:     deps.PurchaseSpend,
		limitModel:        deps.LimitModel,
		limitsNotifier:    deps.LimitsNotifier,
		permanentL0Check:  deps.PermanentL0Check,
		onActivate:        deps.OnActivate,
		onChange:          deps.OnChange,
		timelockDelay:     timelockDelay,
		now:               now,
		logger:            logger,
	}, nil
}

func (s *Service) Keys() *KeyStore            { return s.keys }
func (s *Service) CircleKeys() *CircleKeyRing { return s.circleKey }
func (s *Service) Anchor() *TrustAnchor       { return s.anchor }
func (s *Service) Store() *SQLiteStore        { return s.store }

func (s *Service) SyncConstitutionAnchor(ownerID string, version int, docSHA, signerKeyID string) error {
	if s.anchor == nil {
		return nil
	}
	return s.anchor.UpdateConstitutionHead(ownerID, version, docSHA, signerKeyID)
}

func (s *Service) SyncHaltAnchor(ownerID, eventID string, seq int64, kind, signerKeyID string) error {
	if s.anchor == nil {
		return nil
	}
	return s.anchor.UpdateHaltHead(ownerID, eventID, seq, kind, signerKeyID)
}

func (s *Service) CancelInFlightPostHalt(ctx context.Context, ownerID, reason string, out *HaltResult) {
	if s.canceller == nil || out == nil {
		return
	}
	res, cErr := s.canceller.CancelOwnerInFlight(ctx, ownerID, reason)
	out.DurableRunsCancelled = res.DurableRunsCancelled
	out.ExecJobsCancelled = res.ExecJobsCancelled
	out.ChildRunsCancelled = res.ChildRunsCancelled
	if cErr != nil {
		s.logger.WarnContext(ctx, "constitution halt in-flight cancellation had errors", "owner_id", ownerID, "err", cErr)
	}
}

func (s *Service) VerifyBoot(ctx context.Context, ownerID string) error {
	if strings.TrimSpace(ownerID) == "" {
		return errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	if _, err := s.PromoteDuePendingChanges(ctx, ownerID); err != nil {
		return err
	}
	_, _, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return err
	}
	_, err = s.IsHalted(ctx, ownerID)
	return err
}

func (s *Service) notifyChange(ctx context.Context) {
	if s != nil && s.onChange != nil {
		s.onChange(ctx)
	}
}

func (s *Service) activateOnFirstSignedLimit(ctx context.Context, version int) {
	if s == nil || version < 1 || s.onActivate == nil {
		return
	}
	if err := s.onActivate(ctx); err != nil {
		s.logger.WarnContext(ctx, "constitution auto-activation persist failed", "err", err)
	}
}

type EstatePolicySummary struct {
	ConstitutionVersion  int      `json:"constitution_version"`
	ThresholdK           int      `json:"threshold_k"`
	TotalN               int      `json:"total_n"`
	DeadManWindowDays    int      `json:"dead_man_window_days"`
	DeadManState         string   `json:"dead_man_state"`
	LastCheckinAt        string   `json:"last_checkin_at,omitempty"`
	GraceStartedAt       string   `json:"grace_started_at,omitempty"`
	ChallengeNonce       string   `json:"challenge_nonce,omitempty"`
	PreserveCircles      []string `json:"preserve_circles,omitempty"`
	ShredCircles         []string `json:"shred_circles,omitempty"`
	PostMortemSimulation string   `json:"post_mortem_simulation,omitempty"`
	PolicySHA256         string   `json:"policy_sha256,omitempty"`
}

type ShowResult struct {
	OwnerID        string               `json:"owner_id"`
	Version        int                  `json:"version"`
	DocumentSHA256 string               `json:"document_sha256"`
	SigAlg         string               `json:"sig_alg"`
	SignerKeyID    string               `json:"signer_key_id"`
	Halted         bool                 `json:"halted"`
	HaltEventID    string               `json:"halt_event_id,omitempty"`
	ChallengeNonce string               `json:"challenge_nonce,omitempty"`
	Document       *OwnerConstitution   `json:"document,omitempty"`
	Estate         *EstatePolicySummary `json:"estate,omitempty"`
	CreatedAt      string               `json:"created_at,omitempty"`
}

func (s *Service) Show(ctx context.Context, ownerID string) (ShowResult, error) {
	if strings.TrimSpace(ownerID) == "" {
		return ShowResult{}, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	if _, err := s.PromoteDuePendingChanges(ctx, ownerID); err != nil {
		return ShowResult{}, err
	}
	rec, doc, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return ShowResult{}, err
	}
	halted, haltRec, err := s.haltState(ctx, ownerID)
	if err != nil {
		return ShowResult{}, err
	}
	out := ShowResult{
		OwnerID:        ownerID,
		Version:        rec.Version,
		DocumentSHA256: rec.DocumentSHA256,
		SigAlg:         rec.SigAlg,
		SignerKeyID:    rec.SignerKeyID,
		Halted:         halted,
		Document:       doc,
		CreatedAt:      rec.CreatedAt,
	}
	if halted {
		out.HaltEventID = haltRec.ID
		out.ChallengeNonce = haltRec.ChallengeNonce
	}
	pol, exists, polErr := s.store.GetEstatePolicy(ctx, ownerID)
	if polErr != nil {
		return ShowResult{}, polErr
	}
	if exists {
		out.Estate = &EstatePolicySummary{
			ConstitutionVersion:  pol.ConstitutionVersion,
			ThresholdK:           pol.ThresholdK,
			TotalN:               pol.TotalN,
			DeadManWindowDays:    pol.DeadManWindowDays,
			DeadManState:         pol.DeadManState,
			LastCheckinAt:        pol.LastCheckinAt,
			GraceStartedAt:       pol.GraceStartedAt,
			ChallengeNonce:       pol.ChallengeNonce,
			PreserveCircles:      slices.Clone(pol.PreserveCircles),
			ShredCircles:         slices.Clone(pol.ShredCircles),
			PostMortemSimulation: pol.PostMortemSimulation,
			PolicySHA256:         pol.PolicySHA256,
		}
	}
	return out, nil
}

type SetRequest struct {
	Document     OwnerConstitution `json:"document"`
	SigAlg       string            `json:"sig_alg,omitempty"`
	SignerKeyID  string            `json:"signer_key_id,omitempty"`
	SignatureB64 string            `json:"signature_b64,omitempty"`
	Immediate    bool              `json:"immediate,omitempty"`
}

type SetResult struct {
	OwnerID           string `json:"owner_id"`
	Version           int    `json:"version"`
	PrevVersionSHA256 string `json:"prev_version_sha256"`
	DocumentSHA256    string `json:"document_sha256"`
	SigAlg            string `json:"sig_alg"`
	SignerKeyID       string `json:"signer_key_id"`
	CreatedAt         string `json:"created_at"`
	Status            string `json:"status,omitempty"`
	PendingChangeID   string `json:"pending_change_id,omitempty"`
	EffectiveAt       string `json:"effective_at,omitempty"`
}

func (s *Service) PreviewSet(ctx context.Context, ownerID string, req *SetRequest) (SetResult, error) {
	if req == nil {
		return SetResult{}, errorf(ErrorCodeInvalidArgument, "set request must not be nil")
	}
	doc := normalizeDocument(&req.Document)
	if err := validateDocument(&doc); err != nil {
		return SetResult{}, err
	}
	canon, err := CanonicalJSON(doc)
	if err != nil {
		return SetResult{}, err
	}
	prev, exists, err := s.store.LatestVersion(ctx, ownerID)
	if err != nil {
		return SetResult{}, err
	}
	nextVer := 1
	prevHash := ""
	if exists {
		nextVer = prev.Version + 1
		prevHash = prev.DocumentSHA256
	}
	sigAlg := strings.TrimSpace(req.SigAlg)
	if sigAlg == "" {
		sigAlg = SigAlgEd25519
	}
	return SetResult{
		OwnerID:           ownerID,
		Version:           nextVer,
		PrevVersionSHA256: prevHash,
		DocumentSHA256:    sha256Hex(canon),
		SigAlg:            sigAlg,
		SignerKeyID:       strings.TrimSpace(req.SignerKeyID),
	}, nil
}

func (s *Service) SetConstitution(ctx context.Context, ownerID string, req *SetRequest) (SetResult, error) {
	res, err := s.SetConstitutionTx(ctx, ownerID, req)
	if err != nil {
		return SetResult{}, err
	}
	if err := s.SyncConstitutionAnchor(ownerID, res.Version, res.DocumentSHA256, res.SignerKeyID); err != nil {
		return SetResult{}, err
	}
	s.activateOnFirstSignedLimit(ctx, res.Version)
	s.notifyChange(ctx)
	return res, nil
}

func (s *Service) SetConstitutionTx(ctx context.Context, ownerID string, req *SetRequest) (SetResult, error) {
	if strings.TrimSpace(ownerID) == "" {
		return SetResult{}, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	if req == nil {
		return SetResult{}, errorf(ErrorCodeInvalidArgument, "set request must not be nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	doc := normalizeDocument(&req.Document)
	if err := validateDocument(&doc); err != nil {
		return SetResult{}, err
	}
	canon, err := CanonicalJSON(doc)
	if err != nil {
		return SetResult{}, err
	}
	docSHA := sha256Hex(canon)

	prev, exists, err := s.store.LatestVersion(ctx, ownerID)
	if err != nil {
		return SetResult{}, err
	}
	if exists {
		if err := s.verifyVersionChain(ctx, ownerID); err != nil {
			return SetResult{}, err
		}
	} else if s.anchor != nil {
		oa, hasAnchor, aErr := s.anchor.LoadOwner(ownerID)
		if aErr != nil {
			return SetResult{}, aErr
		}
		if hasAnchor && oa.HeadVersion > 0 {
			return SetResult{}, errorf(ErrorCodeRollbackDetected, "constitution_version table emptied against anchored version %d", oa.HeadVersion)
		}
	}

	nextVer := 1
	prevSHA := ""
	if exists {
		nextVer = prev.Version + 1
		prevSHA = prev.DocumentSHA256
	}

	payload, err := ConstitutionSigningPayload(ownerID, nextVer, prevSHA, docSHA)
	if err != nil {
		return SetResult{}, err
	}
	sigAlg, signerKeyID, sigB64, err := s.signOrVerifyOwnerPayload(req.SigAlg, req.SignerKeyID, req.SignatureB64, payload)
	if err != nil {
		return SetResult{}, err
	}

	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	rec := VersionRecord{
		OwnerID:           ownerID,
		Version:           nextVer,
		PrevVersionSHA256: prevSHA,
		DocumentJSON:      string(canon),
		DocumentSHA256:    docSHA,
		SigAlg:            sigAlg,
		SignerKeyID:       signerKeyID,
		SignatureB64:      sigB64,
		CreatedAt:         nowStr,
	}
	if err := s.store.InsertVersion(ctx, &rec); err != nil {
		return SetResult{}, err
	}
	if err := s.store.ReplaceAccessCircles(ctx, ownerID, nextVer, doc.Circles); err != nil {
		return SetResult{}, err
	}
	if err := s.store.ReplaceSentences(ctx, ownerID, nextVer, RenderConstitutionSentences(&doc), nowStr); err != nil {
		return SetResult{}, err
	}
	return SetResult{
		OwnerID:           ownerID,
		Version:           nextVer,
		PrevVersionSHA256: prevSHA,
		DocumentSHA256:    docSHA,
		SigAlg:            sigAlg,
		SignerKeyID:       signerKeyID,
		CreatedAt:         nowStr,
		Status:            "applied",
	}, nil
}

type ApplyLimitsRequest struct {
	Document     OwnerConstitution `json:"document"`
	SigAlg       string            `json:"sig_alg,omitempty"`
	SignerKeyID  string            `json:"signer_key_id,omitempty"`
	SignatureB64 string            `json:"signature_b64,omitempty"`
}

type ApplyLimitsResult struct {
	Status         string               `json:"status"`
	Version        int                  `json:"version,omitempty"`
	DocumentSHA256 string               `json:"document_sha256,omitempty"`
	Sentences      []SentenceEntry      `json:"sentences,omitempty"`
	Pending        *PendingChangeRecord `json:"pending,omitempty"`
	EffectiveAt    string               `json:"effective_at,omitempty"`
	Split          *DiffClassification  `json:"split,omitempty"`
	CreatedAt      string               `json:"created_at,omitempty"`
}

func (s *Service) ApplyLimits(ctx context.Context, ownerID string, req *ApplyLimitsRequest) (ApplyLimitsResult, error) {
	if strings.TrimSpace(ownerID) == "" {
		return ApplyLimitsResult{}, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	if req == nil {
		return ApplyLimitsResult{}, errorf(ErrorCodeInvalidArgument, "apply limits request must not be nil")
	}
	if _, err := s.PromoteDuePendingChanges(ctx, ownerID); err != nil {
		return ApplyLimitsResult{}, err
	}
	doc := normalizeDocument(&req.Document)
	if err := validateDocument(&doc); err != nil {
		return ApplyLimitsResult{}, err
	}
	head, currentDoc, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return ApplyLimitsResult{}, err
	}
	diff := ClassifyConstitutionDiff(currentDoc, &doc)
	switch diff.Kind {
	case DiffMixed:
		return ApplyLimitsResult{
			Status: "mixed",
			Split:  &diff,
		}, errorf(ErrorCodeMixedChangeSplitRequired, "cannot combine tightening and loosening limits in one change; apply tightening first, then queue loosening for 24 hours")

	case DiffLoosening:
		s.mu.Lock()
		active, exists, qErr := s.store.GetActivePendingChange(ctx, ownerID)
		if qErr != nil {
			s.mu.Unlock()
			return ApplyLimitsResult{}, qErr
		}
		if exists {
			s.mu.Unlock()
			return ApplyLimitsResult{}, errorf(ErrorCodeConflict, "a pending limit relaxation %q is already waiting until %s; cancel it before queuing another", active.ID, active.EffectiveAt)
		}
		canon, cErr := CanonicalJSON(doc)
		if cErr != nil {
			s.mu.Unlock()
			return ApplyLimitsResult{}, cErr
		}
		propSHA := sha256Hex(canon)
		now := s.now().UTC()
		nowStr := now.Format(time.RFC3339Nano)
		effectiveAt := now.Add(s.timelockDelay).UTC().Format(time.RFC3339Nano)
		payload, pErr := PendingChangeSigningPayload(ownerID, head.Version, propSHA, effectiveAt)
		if pErr != nil {
			s.mu.Unlock()
			return ApplyLimitsResult{}, pErr
		}
		sigAlg, signerKeyID, sigB64, sErr := s.signOrVerifyOwnerPayload(req.SigAlg, req.SignerKeyID, req.SignatureB64, payload)
		if sErr != nil {
			s.mu.Unlock()
			return ApplyLimitsResult{}, sErr
		}
		rec := PendingChangeRecord{
			ID:             "cpc-" + randomHex(8),
			OwnerID:        ownerID,
			BaseVersion:    head.Version,
			ProposedJSON:   string(canon),
			ProposedSHA256: propSHA,
			ChangeKind:     "loosening",
			Summary:        diff.Summary,
			SigAlg:         sigAlg,
			SignerKeyID:    signerKeyID,
			SignatureB64:   sigB64,
			EffectiveAt:    effectiveAt,
			Status:         PendingStatusPending,
			CreatedAt:      nowStr,
			UpdatedAt:      nowStr,
		}
		if err := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
			if err := s.store.InsertPendingChange(txCtx, &rec); err != nil {
				return err
			}
			if s.anchor != nil {
				if err := s.anchor.SetPendingChange(ownerID, rec.ID, rec.EffectiveAt, signerKeyID); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			s.mu.Unlock()
			return ApplyLimitsResult{}, err
		}
		s.mu.Unlock()
		if s.limitsNotifier != nil {
			if nErr := s.limitsNotifier.NotifyPendingLoosening(ctx, ownerID, &rec); nErr != nil {
				s.logger.WarnContext(ctx, "notify pending constitution loosening failed", "owner_id", ownerID, "pending_id", rec.ID, "err", nErr)
			}
		}
		s.notifyChange(ctx)
		return ApplyLimitsResult{
			Status:         "pending",
			DocumentSHA256: propSHA,
			Sentences:      RenderConstitutionSentences(&doc),
			Pending:        &rec,
			EffectiveAt:    effectiveAt,
			CreatedAt:      nowStr,
		}, nil

	default:
		res, err := s.SetConstitution(ctx, ownerID, &SetRequest{
			Document:     doc,
			SigAlg:       req.SigAlg,
			SignerKeyID:  req.SignerKeyID,
			SignatureB64: req.SignatureB64,
		})
		if err != nil {
			return ApplyLimitsResult{}, err
		}
		return ApplyLimitsResult{
			Status:         "applied",
			Version:        res.Version,
			DocumentSHA256: res.DocumentSHA256,
			Sentences:      RenderConstitutionSentences(&doc),
			CreatedAt:      res.CreatedAt,
		}, nil
	}
}

func (s *Service) SetConstitutionImmediate(ctx context.Context, ownerID string, req *SetRequest) (SetResult, error) {
	if strings.TrimSpace(ownerID) == "" {
		return SetResult{}, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	if req == nil {
		return SetResult{}, errorf(ErrorCodeInvalidArgument, "set request must not be nil")
	}
	_, currentDoc, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return SetResult{}, err
	}
	doc := normalizeDocument(&req.Document)
	diff := ClassifyConstitutionDiff(currentDoc, &doc)
	if active, exists, qErr := s.store.GetActivePendingChange(ctx, ownerID); qErr == nil && exists {
		nowStr := s.now().UTC().Format(time.RFC3339Nano)
		_ = s.store.MarkPendingCancelled(ctx, active.ID, "host_cli_immediate", nowStr)
	}
	res, err := s.SetConstitutionTx(ctx, ownerID, req)
	if err != nil {
		return SetResult{}, err
	}
	if s.anchor != nil {
		if err := s.anchor.PromoteConstitutionHead(ownerID, res.Version, res.DocumentSHA256, res.SignerKeyID); err != nil {
			return SetResult{}, err
		}
	}
	s.activateOnFirstSignedLimit(ctx, res.Version)
	s.logger.WarnContext(ctx, "constitution immediate host CLI override applied",
		"owner_id", ownerID,
		"version", res.Version,
		"document_sha256", res.DocumentSHA256,
		"summary", diff.Summary,
	)
	if s.limitsNotifier != nil {
		if nErr := s.limitsNotifier.NotifyImmediateOverride(ctx, ownerID, &res, diff.Summary); nErr != nil {
			s.logger.WarnContext(ctx, "notify immediate constitution override failed", "owner_id", ownerID, "err", nErr)
		}
	}
	s.notifyChange(ctx)
	return res, nil
}

func (s *Service) CancelPendingChange(ctx context.Context, ownerID, pendingID, actor string) (PendingChangeRecord, error) {
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(pendingID) == "" {
		return PendingChangeRecord{}, errorf(ErrorCodeInvalidArgument, "owner_id and pending_id are required")
	}
	s.mu.Lock()
	rec, found, err := s.store.GetPendingChange(ctx, pendingID)
	if err != nil {
		s.mu.Unlock()
		return PendingChangeRecord{}, err
	}
	if !found || rec.OwnerID != ownerID {
		s.mu.Unlock()
		return PendingChangeRecord{}, errorf(ErrorCodeNotFound, "pending change %q not found", pendingID)
	}
	if rec.Status != PendingStatusPending {
		s.mu.Unlock()
		return PendingChangeRecord{}, errorf(ErrorCodeConflict, "pending change %q is already %s", pendingID, rec.Status)
	}
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	if strings.TrimSpace(actor) == "" {
		actor = ownerID
	}
	if err := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		if err := s.store.MarkPendingCancelled(txCtx, pendingID, actor, nowStr); err != nil {
			return err
		}
		if s.anchor != nil {
			if err := s.anchor.ClearPendingChange(ownerID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		s.mu.Unlock()
		return PendingChangeRecord{}, err
	}
	s.mu.Unlock()
	rec.Status = PendingStatusCancelled
	rec.CancelledBy = actor
	rec.CancelledAt = nowStr
	rec.UpdatedAt = nowStr
	s.notifyChange(ctx)
	return rec, nil
}

func (s *Service) PromoteDuePendingChanges(ctx context.Context, ownerID string) ([]SetResult, error) {
	if strings.TrimSpace(ownerID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	s.mu.Lock()
	rec, exists, err := s.store.GetActivePendingChange(ctx, ownerID)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	var oa OwnerAnchor
	var hasAnchor bool
	if s.anchor != nil {
		oa, hasAnchor, err = s.anchor.LoadOwner(ownerID)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}
	if !exists {
		if hasAnchor && oa.PendingChangeID != "" {
			s.mu.Unlock()
			return nil, errorf(ErrorCodeRollbackDetected, "anchored pending change %q missing from database", oa.PendingChangeID)
		}
		s.mu.Unlock()
		return nil, nil
	}
	if hasAnchor {
		if oa.PendingChangeID != rec.ID || oa.PendingEffectiveAt != rec.EffectiveAt {
			s.mu.Unlock()
			return nil, errorf(ErrorCodeRollbackDetected, "pending change %q or effective_at tampered against trust anchor", rec.ID)
		}
	}
	payload, err := PendingChangeSigningPayload(rec.OwnerID, rec.BaseVersion, rec.ProposedSHA256, rec.EffectiveAt)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if err := s.verifyExplicitSignature(rec.SigAlg, rec.SignerKeyID, rec.SignatureB64, payload); err != nil {
		s.mu.Unlock()
		return nil, errorf(ErrorCodeRollbackDetected, "pending change %q signature verification failed: %v", rec.ID, err)
	}
	var doc OwnerConstitution
	if err := json.Unmarshal([]byte(rec.ProposedJSON), &doc); err != nil {
		s.mu.Unlock()
		return nil, wrapError(ErrorCodeSignatureInvalid, "decode pending constitution document", err)
	}
	canon, err := CanonicalJSON(doc)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if sha256Hex(canon) != rec.ProposedSHA256 {
		s.mu.Unlock()
		return nil, errorf(ErrorCodeRollbackDetected, "pending change %q document digest mismatch", rec.ID)
	}
	effTime, err := time.Parse(time.RFC3339Nano, rec.EffectiveAt)
	if err != nil {
		s.mu.Unlock()
		return nil, errorf(ErrorCodeRollbackDetected, "pending change %q has invalid effective_at timestamp", rec.ID)
	}
	now := s.now().UTC()
	if now.Before(effTime) {
		s.mu.Unlock()
		return nil, nil
	}

	prev, hasPrev, err := s.store.LatestVersion(ctx, ownerID)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if hasPrev {
		if err := s.verifyVersionChain(ctx, ownerID); err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}
	currentVer := 0
	if hasPrev {
		currentVer = prev.Version
	}
	nowStr := now.Format(time.RFC3339Nano)
	if rec.BaseVersion != currentVer {
		const reason = "superseded_by_newer_version"
		if err := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
			if err := s.store.MarkPendingSuperseded(txCtx, rec.ID, reason, nowStr); err != nil {
				return err
			}
			if s.anchor != nil {
				if err := s.anchor.ClearPendingChange(ownerID); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			s.mu.Unlock()
			return nil, err
		}
		s.mu.Unlock()
		rec.Status = PendingStatusSuperseded
		rec.SupersededReason = reason
		rec.UpdatedAt = nowStr
		if s.limitsNotifier != nil {
			if nErr := s.limitsNotifier.NotifyPendingSuperseded(ctx, ownerID, &rec, reason); nErr != nil {
				s.logger.WarnContext(ctx, "notify pending constitution superseded failed", "owner_id", ownerID, "pending_id", rec.ID, "err", nErr)
			}
		}
		s.notifyChange(ctx)
		return nil, nil
	}
	nextVer := 1
	prevSHA := ""
	if hasPrev {
		nextVer = prev.Version + 1
		prevSHA = prev.DocumentSHA256
	}
	vPayload, err := ConstitutionSigningPayload(ownerID, nextVer, prevSHA, rec.ProposedSHA256)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	sigAlg, signerKeyID, sigB64, err := s.signOrVerifyOwnerPayload(rec.SigAlg, rec.SignerKeyID, "", vPayload)
	if err != nil {
		sigAlg, signerKeyID, sigB64, err = s.signOrVerifyOwnerPayload("", "", "", vPayload)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}
	verRec := VersionRecord{
		OwnerID:           ownerID,
		Version:           nextVer,
		PrevVersionSHA256: prevSHA,
		DocumentJSON:      string(canon),
		DocumentSHA256:    rec.ProposedSHA256,
		SigAlg:            sigAlg,
		SignerKeyID:       signerKeyID,
		SignatureB64:      sigB64,
		CreatedAt:         nowStr,
	}
	if err := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		if err := s.store.InsertVersion(txCtx, &verRec); err != nil {
			return err
		}
		if err := s.store.ReplaceAccessCircles(txCtx, ownerID, nextVer, doc.Circles); err != nil {
			return err
		}
		if err := s.store.ReplaceSentences(txCtx, ownerID, nextVer, RenderConstitutionSentences(&doc), nowStr); err != nil {
			return err
		}
		if err := s.store.MarkPendingPromoted(txCtx, rec.ID, nextVer, nowStr); err != nil {
			return err
		}
		if s.anchor != nil {
			if err := s.anchor.PromoteConstitutionHead(ownerID, nextVer, rec.ProposedSHA256, signerKeyID); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Unlock()
	res := SetResult{
		OwnerID:           ownerID,
		Version:           nextVer,
		PrevVersionSHA256: prevSHA,
		DocumentSHA256:    rec.ProposedSHA256,
		SigAlg:            sigAlg,
		SignerKeyID:       signerKeyID,
		CreatedAt:         nowStr,
		Status:            "promoted",
	}
	if s.limitsNotifier != nil {
		if nErr := s.limitsNotifier.NotifyPendingPromoted(ctx, ownerID, &rec, nextVer); nErr != nil {
			s.logger.WarnContext(ctx, "notify pending constitution promoted failed", "owner_id", ownerID, "pending_id", rec.ID, "err", nErr)
		}
	}
	s.notifyChange(ctx)
	return []SetResult{res}, nil
}

func (s *Service) PromoteAllDuePendingChanges(ctx context.Context) error {
	owners, err := s.store.ListPendingOwners(ctx)
	if err != nil {
		return err
	}
	for _, ownerID := range owners {
		if _, pErr := s.PromoteDuePendingChanges(ctx, ownerID); pErr != nil {
			s.logger.WarnContext(ctx, "constitution timelock promotion failed", "owner_id", ownerID, "err", pErr)
		}
	}
	return nil
}

func (s *Service) RunTimelockLoop(ctx context.Context) error {
	_ = s.PromoteAllDuePendingChanges(ctx)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			_ = s.PromoteAllDuePendingChanges(ctx)
		}
	}
}

func (s *Service) ActiveSpendLimits(ctx context.Context, ownerID string) (SpendLimits, bool, error) {
	if strings.TrimSpace(ownerID) == "" {
		ownerID = "owner"
	}
	if _, err := s.PromoteDuePendingChanges(ctx, ownerID); err != nil {
		return SpendLimits{}, false, err
	}
	head, doc, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return SpendLimits{}, false, err
	}
	if head.Version == 0 || doc == nil || !doc.SpendLimits.HasAnyLimit() {
		return SpendLimits{}, false, nil
	}
	return doc.SpendLimits, true, nil
}

type IntegrityStatus struct {
	OK             bool   `json:"ok"`
	TamperDetected bool   `json:"tamper_detected"`
	HeadVersion    int    `json:"head_version"`
	AnchorVersion  int    `json:"anchor_version"`
	ErrorCode      string `json:"error_code,omitempty"`
	Message        string `json:"message,omitempty"`
}

func (s *Service) VerifyIntegrity(ctx context.Context, ownerID string) IntegrityStatus {
	var st IntegrityStatus
	if s.anchor != nil {
		if oa, ok, err := s.anchor.LoadOwner(ownerID); err == nil && ok {
			st.AnchorVersion = oa.HeadVersion
		}
	}
	if _, err := s.PromoteDuePendingChanges(ctx, ownerID); err != nil {
		st.TamperDetected = IsCode(err, ErrorCodeRollbackDetected) || IsCode(err, ErrorCodeSignatureInvalid)
		st.ErrorCode = string(ErrorCodeRollbackDetected)
		st.Message = err.Error()
		return st
	}
	head, _, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		st.TamperDetected = IsCode(err, ErrorCodeRollbackDetected) || IsCode(err, ErrorCodeSignatureInvalid)
		st.ErrorCode = string(ErrorCodeRollbackDetected)
		st.Message = err.Error()
		return st
	}
	st.HeadVersion = head.Version
	if _, err := s.IsHalted(ctx, ownerID); err != nil {
		st.TamperDetected = IsCode(err, ErrorCodeRollbackDetected) || IsCode(err, ErrorCodeSignatureInvalid)
		st.ErrorCode = string(ErrorCodeRollbackDetected)
		st.Message = err.Error()
		return st
	}
	st.OK = true
	return st
}

type LimitsOverview struct {
	OwnerID        string                `json:"owner_id"`
	Active         bool                  `json:"active"`
	Version        int                   `json:"version"`
	DocumentSHA256 string                `json:"document_sha256,omitempty"`
	Halted         bool                  `json:"halted"`
	Document       *OwnerConstitution    `json:"document,omitempty"`
	Sentences      []SentenceEntry       `json:"sentences"`
	Pending        *PendingChangeRecord  `json:"pending,omitempty"`
	PendingHistory []PendingChangeRecord `json:"pending_history,omitempty"`
	Trust          []TrustStatusRow      `json:"trust"`
	Integrity      IntegrityStatus       `json:"integrity"`
}

func (s *Service) Overview(ctx context.Context, ownerID string) (LimitsOverview, error) {
	if strings.TrimSpace(ownerID) == "" {
		ownerID = "owner"
	}
	integrity := s.VerifyIntegrity(ctx, ownerID)
	out := LimitsOverview{
		OwnerID:   ownerID,
		Integrity: integrity,
		Sentences: []SentenceEntry{},
		Trust:     []TrustStatusRow{},
	}
	if !integrity.OK {
		return out, nil
	}
	head, doc, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return out, err
	}
	halted, err := s.IsHalted(ctx, ownerID)
	if err != nil {
		return out, err
	}
	out.Halted = halted
	out.Version = head.Version
	out.DocumentSHA256 = head.DocumentSHA256
	out.Document = doc
	out.Active = head.Version > 0
	if head.Version > 0 {
		sents, sErr := s.store.ListSentences(ctx, ownerID, head.Version)
		if sErr == nil && len(sents) > 0 {
			out.Sentences = sents
		} else if doc != nil {
			out.Sentences = RenderConstitutionSentences(doc)
		}
	}
	if pending, ok, pErr := s.store.GetActivePendingChange(ctx, ownerID); pErr == nil && ok {
		out.Pending = &pending
	}
	if hist, hErr := s.store.ListPendingChanges(ctx, ownerID); hErr == nil {
		out.PendingHistory = hist
	}
	if trustRows, tErr := s.TrustStatus(ctx, ownerID); tErr == nil && len(trustRows) > 0 {
		out.Trust = trustRows
	}
	return out, nil
}

type HaltRequest struct {
	Reason      string `json:"reason,omitempty"`
	SigAlg      string `json:"sig_alg,omitempty"`
	SignerKeyID string `json:"signer_key_id,omitempty"`
}

type HaltResult struct {
	EventID              string `json:"event_id"`
	Seq                  int64  `json:"seq"`
	EventKind            string `json:"event_kind"`
	ChallengeNonce       string `json:"challenge_nonce"`
	Reason               string `json:"reason"`
	DurableRunsCancelled int    `json:"durable_runs_cancelled"`
	ExecJobsCancelled    int    `json:"exec_jobs_cancelled"`
	ChildRunsCancelled   int    `json:"child_runs_cancelled"`
	CreatedAt            string `json:"created_at"`
}

func (s *Service) Halt(ctx context.Context, ownerID string, req *HaltRequest) (HaltResult, error) {
	if strings.TrimSpace(ownerID) == "" {
		return HaltResult{}, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	s.mu.Lock()
	res, signerKeyID, err := s.haltLocked(ctx, ownerID, req)
	s.mu.Unlock()
	if err != nil {
		return HaltResult{}, err
	}
	if err := s.SyncHaltAnchor(ownerID, res.EventID, res.Seq, HaltEventHalt, signerKeyID); err != nil {
		return HaltResult{}, err
	}
	s.CancelInFlightPostHalt(ctx, ownerID, res.Reason, &res)
	return res, nil
}

func (s *Service) HaltTx(ctx context.Context, ownerID string, req *HaltRequest) (HaltResult, string, error) {
	if strings.TrimSpace(ownerID) == "" {
		return HaltResult{}, "", errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.haltLocked(ctx, ownerID, req)
}

func (s *Service) haltLocked(ctx context.Context, ownerID string, req *HaltRequest) (HaltResult, string, error) {
	reason := "owner_halt"
	var reqSigAlg, reqKeyID string
	if req != nil {
		if strings.TrimSpace(req.Reason) != "" {
			reason = strings.TrimSpace(req.Reason)
		}
		reqSigAlg = strings.TrimSpace(req.SigAlg)
		reqKeyID = strings.TrimSpace(req.SignerKeyID)
	}

	latest, exists, err := s.store.LatestHaltEvent(ctx, ownerID)
	if err != nil {
		return HaltResult{}, "", err
	}
	var nextSeq int64 = 1
	if exists {
		nextSeq = latest.Seq + 1
	}
	if s.anchor != nil {
		oa, hasAnchor, aErr := s.anchor.LoadOwner(ownerID)
		if aErr != nil {
			return HaltResult{}, "", aErr
		}
		if hasAnchor && oa.LatestHaltSeq >= nextSeq {
			nextSeq = oa.LatestHaltSeq + 1
		}
	}

	eventID := "halt-" + randomHex(8)
	nonce := randomHex(16)
	nowStr := s.now().UTC().Format(time.RFC3339Nano)

	var sigAlg, signerKeyID, sigB64 string
	if payload, pErr := HaltSigningPayload(ownerID, eventID, nextSeq, reason); pErr == nil {
		if alg, kid, sig, sErr := s.signBestEffort(reqSigAlg, reqKeyID, payload); sErr == nil {
			sigAlg, signerKeyID, sigB64 = alg, kid, sig
		}
	}

	rec := HaltEventRecord{
		ID:             eventID,
		OwnerID:        ownerID,
		Seq:            nextSeq,
		EventKind:      HaltEventHalt,
		HaltEventID:    eventID,
		ChallengeNonce: nonce,
		Reason:         reason,
		SigAlg:         sigAlg,
		SignerKeyID:    signerKeyID,
		SignatureB64:   sigB64,
		CreatedAt:      nowStr,
	}
	if err := s.store.AppendHaltEvent(ctx, &rec); err != nil {
		return HaltResult{}, "", err
	}
	return HaltResult{
		EventID:        eventID,
		Seq:            nextSeq,
		EventKind:      HaltEventHalt,
		ChallengeNonce: nonce,
		Reason:         reason,
		CreatedAt:      nowStr,
	}, signerKeyID, nil
}

type ResumeRequest struct {
	HaltEventID    string `json:"halt_event_id"`
	ChallengeNonce string `json:"challenge_nonce"`
	SigAlg         string `json:"sig_alg"`
	SignerKeyID    string `json:"signer_key_id"`
	SignatureB64   string `json:"signature_b64"`
	Reason         string `json:"reason,omitempty"`
}

type ResumeResult struct {
	EventID     string `json:"event_id"`
	Seq         int64  `json:"seq"`
	EventKind   string `json:"event_kind"`
	HaltEventID string `json:"halt_event_id"`
	SignerKeyID string `json:"signer_key_id"`
	SigAlg      string `json:"sig_alg"`
	CreatedAt   string `json:"created_at"`
}

func (s *Service) PreviewResume(ctx context.Context, ownerID string, req *ResumeRequest) (ResumeResult, error) {
	if req == nil {
		return ResumeResult{}, errorf(ErrorCodeInvalidArgument, "resume request must not be nil")
	}
	halted, activeHalt, err := s.haltState(ctx, ownerID)
	if err != nil {
		return ResumeResult{}, err
	}
	if !halted {
		return ResumeResult{}, errorf(ErrorCodeConflict, "owner %q is not currently halted", ownerID)
	}
	if strings.TrimSpace(req.HaltEventID) != activeHalt.ID {
		return ResumeResult{}, errorf(ErrorCodeSignatureInvalid, "halt_event_id does not match active halt %q", activeHalt.ID)
	}
	if strings.TrimSpace(req.ChallengeNonce) != activeHalt.ChallengeNonce {
		return ResumeResult{}, errorf(ErrorCodeSignatureInvalid, "challenge_nonce does not match active halt challenge")
	}
	return ResumeResult{
		Seq:         activeHalt.Seq + 1,
		EventKind:   HaltEventResume,
		HaltEventID: activeHalt.ID,
		SignerKeyID: strings.TrimSpace(req.SignerKeyID),
		SigAlg:      strings.TrimSpace(req.SigAlg),
	}, nil
}

func (s *Service) Resume(ctx context.Context, ownerID string, req *ResumeRequest) (ResumeResult, error) {
	res, err := s.ResumeTx(ctx, ownerID, req)
	if err != nil {
		return ResumeResult{}, err
	}
	if err := s.SyncHaltAnchor(ownerID, res.EventID, res.Seq, HaltEventResume, res.SignerKeyID); err != nil {
		return ResumeResult{}, err
	}
	return res, nil
}

func (s *Service) ResumeWithVerifiedOwnerProof(ctx context.Context, ownerID string) (ResumeResult, bool, error) {
	if s == nil || strings.TrimSpace(ownerID) == "" {
		return ResumeResult{}, false, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	s.mu.Lock()
	halted, activeHalt, err := s.haltState(ctx, ownerID)
	s.mu.Unlock()
	if err != nil {
		return ResumeResult{}, false, err
	}
	if !halted {
		return ResumeResult{}, false, nil
	}
	res, err := s.resumeTxWithAuthority(ctx, ownerID, &ResumeRequest{
		HaltEventID:    activeHalt.ID,
		ChallengeNonce: activeHalt.ChallengeNonce,
	}, true)
	if err != nil {
		return ResumeResult{}, false, err
	}
	if err := s.SyncHaltAnchor(ownerID, res.EventID, res.Seq, HaltEventResume, res.SignerKeyID); err != nil {
		return ResumeResult{}, false, err
	}
	return res, true, nil
}

func (s *Service) ResumeTx(ctx context.Context, ownerID string, req *ResumeRequest) (ResumeResult, error) {
	return s.resumeTxWithAuthority(ctx, ownerID, req, false)
}

func (s *Service) resumeTxWithAuthority(ctx context.Context, ownerID string, req *ResumeRequest, allowVerifiedBiometricSign bool) (ResumeResult, error) {
	if strings.TrimSpace(ownerID) == "" {
		return ResumeResult{}, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	if req == nil {
		return ResumeResult{}, errorf(ErrorCodeInvalidArgument, "resume request must not be nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	halted, activeHalt, err := s.haltState(ctx, ownerID)
	if err != nil {
		return ResumeResult{}, err
	}
	if !halted {
		return ResumeResult{}, errorf(ErrorCodeConflict, "owner %q is not currently halted", ownerID)
	}
	if strings.TrimSpace(req.HaltEventID) != activeHalt.ID {
		return ResumeResult{}, errorf(ErrorCodeSignatureInvalid, "halt_event_id does not match active halt %q", activeHalt.ID)
	}
	if strings.TrimSpace(req.ChallengeNonce) != activeHalt.ChallengeNonce {
		return ResumeResult{}, errorf(ErrorCodeSignatureInvalid, "challenge_nonce does not match active halt challenge")
	}

	payload, err := ResumeSigningPayload(ownerID, activeHalt.ID, activeHalt.ChallengeNonce)
	if err != nil {
		return ResumeResult{}, err
	}
	var sigAlg, signerKeyID, sigB64 string
	switch {
	case strings.TrimSpace(req.SignatureB64) != "":
		if err := s.verifyExplicitSignature(req.SigAlg, req.SignerKeyID, req.SignatureB64, payload); err != nil {
			return ResumeResult{}, err
		}
		sigAlg = strings.TrimSpace(req.SigAlg)
		signerKeyID = strings.TrimSpace(req.SignerKeyID)
		sigB64 = strings.TrimSpace(req.SignatureB64)
	case allowVerifiedBiometricSign:
		sigAlg, signerKeyID, sigB64, err = s.signOrVerifyOwnerPayload(req.SigAlg, req.SignerKeyID, "", payload)
		if err != nil {
			return ResumeResult{}, err
		}
	default:
		return ResumeResult{}, errorf(ErrorCodeSignatureInvalid, "resume requires an explicit owner biometric signature")
	}

	eventID := "resume-" + randomHex(8)
	nextSeq := activeHalt.Seq + 1
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	rec := HaltEventRecord{
		ID:             eventID,
		OwnerID:        ownerID,
		Seq:            nextSeq,
		EventKind:      HaltEventResume,
		HaltEventID:    activeHalt.ID,
		ChallengeNonce: activeHalt.ChallengeNonce,
		Reason:         strings.TrimSpace(req.Reason),
		SigAlg:         sigAlg,
		SignerKeyID:    signerKeyID,
		SignatureB64:   sigB64,
		CreatedAt:      nowStr,
	}
	if err := s.store.AppendHaltEvent(ctx, &rec); err != nil {
		return ResumeResult{}, err
	}
	return ResumeResult{
		EventID:     eventID,
		Seq:         nextSeq,
		EventKind:   HaltEventResume,
		HaltEventID: activeHalt.ID,
		SignerKeyID: rec.SignerKeyID,
		SigAlg:      rec.SigAlg,
		CreatedAt:   nowStr,
	}, nil
}

func (s *Service) IsHalted(ctx context.Context, ownerID string) (bool, error) {
	halted, _, err := s.haltState(ctx, ownerID)
	if err != nil {
		return true, err
	}
	return halted, nil
}

func (s *Service) haltState(ctx context.Context, ownerID string) (bool, HaltEventRecord, error) {
	events, err := s.store.ListHaltEvents(ctx, ownerID)
	if err != nil {
		return true, HaltEventRecord{}, err
	}
	var oa OwnerAnchor
	var hasAnchor bool
	if s.anchor != nil {
		oa, hasAnchor, err = s.anchor.LoadOwner(ownerID)
		if err != nil {
			return true, HaltEventRecord{}, err
		}
		if hasAnchor && oa.LatestHaltSeq > 0 {
			if len(events) == 0 {
				return true, HaltEventRecord{}, errorf(ErrorCodeRollbackDetected, "constitution_halt_event deleted against anchor seq %d", oa.LatestHaltSeq)
			}
			latest := events[len(events)-1]
			if latest.Seq < oa.LatestHaltSeq {
				return true, HaltEventRecord{}, errorf(ErrorCodeRollbackDetected, "constitution_halt_event rolled back from seq %d to %d", oa.LatestHaltSeq, latest.Seq)
			}
			anchorIdx := int(oa.LatestHaltSeq - 1)
			if anchorIdx < 0 || anchorIdx >= len(events) {
				return true, HaltEventRecord{}, errorf(ErrorCodeRollbackDetected, "constitution_halt_event sequence gap against anchor seq %d", oa.LatestHaltSeq)
			}
			anchored := events[anchorIdx]
			if anchored.Seq != oa.LatestHaltSeq || anchored.ID != oa.LatestHaltEventID || anchored.EventKind != oa.LatestHaltKind {
				return true, HaltEventRecord{}, errorf(ErrorCodeRollbackDetected, "constitution_halt_event forged at anchored seq %d", oa.LatestHaltSeq)
			}
		}
	}
	if len(events) == 0 {
		return false, HaltEventRecord{}, nil
	}

	for i := range events {
		ev := &events[i]
		expectedSeq := int64(i + 1)
		if ev.Seq != expectedSeq {
			return true, *ev, errorf(ErrorCodeRollbackDetected, "constitution_halt_event sequence gap at seq %d (expected %d)", ev.Seq, expectedSeq)
		}
		if ev.EventKind == HaltEventResume {
			if i == 0 || events[i-1].EventKind != HaltEventHalt {
				return true, *ev, errorf(ErrorCodeRollbackDetected, "constitution resume at seq %d does not follow a halt event", ev.Seq)
			}
			prevHalt := &events[i-1]
			if ev.HaltEventID != prevHalt.ID || ev.ChallengeNonce != prevHalt.ChallengeNonce {
				return true, *ev, errorf(ErrorCodeRollbackDetected, "replayed or mismatched constitution resume at seq %d", ev.Seq)
			}
			if hasAnchor && len(oa.TrustedSignerKeyIDs) > 0 && !slices.Contains(oa.TrustedSignerKeyIDs, ev.SignerKeyID) {
				return true, *ev, errorf(ErrorCodeRollbackDetected, "untrusted signer %q on constitution resume at seq %d", ev.SignerKeyID, ev.Seq)
			}
			payload, pErr := ResumeSigningPayload(ownerID, ev.HaltEventID, ev.ChallengeNonce)
			if pErr != nil {
				return true, *ev, pErr
			}
			if vErr := s.verifyExplicitSignature(ev.SigAlg, ev.SignerKeyID, ev.SignatureB64, payload); vErr != nil {
				return true, *ev, errorf(ErrorCodeRollbackDetected, "forged constitution resume event at seq %d: %v", ev.Seq, vErr)
			}
		}
	}

	latest := events[len(events)-1]
	return latest.EventKind == HaltEventHalt, latest, nil
}

func (s *Service) Evaluate(ctx context.Context, act *ActionContext) (Verdict, error) {
	if act == nil {
		return Verdict{}, errorf(ErrorCodeInvalidArgument, "action context must not be nil")
	}
	ownerID := strings.TrimSpace(act.OwnerID)
	if ownerID == "" {
		ownerID = "owner"
	}

	if _, err := s.PromoteDuePendingChanges(ctx, ownerID); err != nil {
		if IsCode(err, ErrorCodeRollbackDetected) || IsCode(err, ErrorCodeSignatureInvalid) {
			return Verdict{Allowed: false, ReasonCode: string(ErrorCodeRollbackDetected), RuleID: "constitution.pending.anchor"}, err
		}
		return Verdict{Allowed: false, ReasonCode: string(ErrorCodeDenied), RuleID: "constitution.pending"}, err
	}

	_, doc, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		if IsCode(err, ErrorCodeRollbackDetected) {
			return Verdict{Allowed: false, ReasonCode: string(ErrorCodeRollbackDetected), RuleID: "constitution.anchor"}, err
		}
		return Verdict{Allowed: false, ReasonCode: string(ErrorCodeDenied), RuleID: "constitution.verify"}, err
	}

	halted, err := s.IsHalted(ctx, ownerID)
	if err != nil {
		return Verdict{Allowed: false, ReasonCode: string(ErrorCodeRollbackDetected), RuleID: "constitution.halt.anchor"}, err
	}
	if halted {
		return Verdict{Allowed: false, ReasonCode: string(ErrorCodeHalted), RuleID: "constitution.halt"}, nil
	}

	if doc != nil {
		if (act.IsPurchaseAction || act.PurchaseAmountMinor > 0) && doc.SpendLimits.HasAnyLimit() {
			limitCur := doc.SpendLimits.EffectiveCurrency()
			actCur := strings.ToUpper(strings.TrimSpace(act.PurchaseCurrency))
			if actCur == "" || actCur != limitCur {
				return Verdict{Allowed: false, ReasonCode: string(ErrorCodeCurrencyMismatch), RuleID: "constitution.spend.currency"}, nil
			}
			if maxTx := doc.SpendLimits.EffectiveMaxTxMinor(); maxTx > 0 && act.PurchaseAmountMinor > maxTx {
				return Verdict{Allowed: false, ReasonCode: "spend_limit_exceeded", RuleID: "constitution.spend.max_tx"}, nil
			}
			if maxDaily := doc.SpendLimits.EffectiveMaxDailyMinor(); maxDaily > 0 {
				if s.purchaseSpend == nil {
					return Verdict{Allowed: false, ReasonCode: "daily_spend_unavailable", RuleID: "constitution.spend.max_daily"}, errorf(ErrorCodeUnavailable, "purchase spend resolver is unavailable")
				}
				spent, sErr := s.purchaseSpend.DailyPurchaseSpendMinor(ctx, ownerID, limitCur)
				if sErr != nil {
					return Verdict{Allowed: false, ReasonCode: "daily_spend_unavailable", RuleID: "constitution.spend.max_daily"}, sErr
				}
				if spent > math.MaxInt64-act.PurchaseAmountMinor || spent+act.PurchaseAmountMinor > maxDaily {
					return Verdict{Allowed: false, ReasonCode: "daily_spend_limit_exceeded", RuleID: "constitution.spend.max_daily"}, nil
				}
			}
			if maxMonthly := doc.SpendLimits.EffectiveMaxMonthlyMinor(); maxMonthly > 0 {
				if s.purchaseSpend == nil {
					return Verdict{Allowed: false, ReasonCode: "monthly_spend_unavailable", RuleID: "constitution.spend.max_monthly"}, errorf(ErrorCodeUnavailable, "purchase spend resolver is unavailable")
				}
				spent, sErr := s.purchaseSpend.MonthlyPurchaseSpendMinor(ctx, ownerID, limitCur)
				if sErr != nil {
					return Verdict{Allowed: false, ReasonCode: "monthly_spend_unavailable", RuleID: "constitution.spend.max_monthly"}, sErr
				}
				if spent > math.MaxInt64-act.PurchaseAmountMinor || spent+act.PurchaseAmountMinor > maxMonthly {
					return Verdict{Allowed: false, ReasonCode: "monthly_spend_limit_exceeded", RuleID: "constitution.spend.max_monthly"}, nil
				}
			}
		} else {
			if doc.SpendLimits.MaxTxUSD > 0 && act.EstimatedSpendUSD > doc.SpendLimits.MaxTxUSD {
				return Verdict{Allowed: false, ReasonCode: "spend_limit_exceeded", RuleID: "constitution.spend.max_tx"}, nil
			}
			if doc.SpendLimits.MaxDailySpendUSD > 0 && act.EstimatedSpendUSD > 0 {
				var spent float64
				if s.spend != nil {
					daily, sErr := s.spend.DailySpendUSD(ctx, ownerID)
					if sErr != nil {
						return Verdict{Allowed: false, ReasonCode: "daily_spend_unavailable", RuleID: "constitution.spend.max_daily"}, sErr
					}
					spent = daily
				}
				if spent+act.EstimatedSpendUSD > doc.SpendLimits.MaxDailySpendUSD {
					return Verdict{Allowed: false, ReasonCode: "daily_spend_limit_exceeded", RuleID: "constitution.spend.max_daily"}, nil
				}
			}
		}
		if dom := strings.ToLower(strings.TrimSpace(act.TargetDomain)); dom != "" {
			for _, forbidden := range doc.ForbiddenDomains {
				f := strings.ToLower(strings.TrimSpace(forbidden))
				if f == "" {
					continue
				}
				if dom == f || strings.HasSuffix(dom, "."+f) {
					return Verdict{Allowed: false, ReasonCode: "forbidden_domain", RuleID: "constitution.forbidden_domain"}, nil
				}
			}
		}
		if len(doc.ForbiddenRecipients) > 0 {
			candidates := make([]string, 0, len(act.Recipients)+1)
			candidates = append(candidates, act.Recipients...)
			if r := strings.TrimSpace(act.Recipient); r != "" {
				candidates = append(candidates, r)
			}
			if MatchesForbiddenRecipient(candidates, doc.ForbiddenRecipients) {
				return Verdict{Allowed: false, ReasonCode: "forbidden_recipient", RuleID: "constitution.forbidden_recipient"}, nil
			}
			if act.IsOutboundComm {
				if act.RecipientUnverifiable {
					return Verdict{Allowed: false, ReasonCode: string(ErrorCodeRecipientUnverifiable), RuleID: "constitution.forbidden_recipient.unverifiable"}, nil
				}
				if act.GroupMembershipUnknown {
					return Verdict{Allowed: true, RequireFreshBiometric: true, ReasonCode: string(ErrorCodeGroupUnverifiable), RuleID: "constitution.forbidden_recipient.group"}, nil
				}
			}
		}
		if act.ExternalSink && inQuietWindow(s.now().UTC(), doc.QuietWindows) {
			return Verdict{Allowed: false, ReasonCode: "quiet_window_active", RuleID: "constitution.quiet_window"}, nil
		}
		if act.PrincipalID != "" && act.PrincipalID != ownerID && doc.NeverCrossCircle {
			targetCircle := strings.TrimSpace(act.TargetCircle)
			if targetCircle == "" && strings.TrimSpace(act.TargetResourceID) != "" {
				kind := strings.TrimSpace(act.TargetResourceKind)
				if kind == "" {
					kind = ResourceKindMemoryDoc
				}
				resolved, rErr := s.ResolveResourceCircle(ctx, ownerID, kind, strings.TrimSpace(act.TargetResourceID))
				if rErr != nil {
					return Verdict{Allowed: false, ReasonCode: "circle_check_failed", RuleID: "constitution.circle"}, rErr
				}
				targetCircle = resolved
			}
			if targetCircle != "" {
				member, mErr := s.store.IsMemberOfCircle(ctx, ownerID, targetCircle, act.PrincipalID)
				if mErr != nil {
					return Verdict{Allowed: false, ReasonCode: "circle_check_failed", RuleID: "constitution.circle"}, mErr
				}
				if !member {
					return Verdict{Allowed: false, ReasonCode: "circle_isolation_violation", RuleID: "constitution.circle"}, nil
				}
			}
		}
	}

	if isImmutableLockAction(act) {
		return Verdict{
			Allowed:               true,
			RequireFreshBiometric: true,
			ReasonCode:            "immutable_biometric_lock",
			RuleID:                "constitution.immutable_lock",
		}, nil
	}

	return Verdict{Allowed: true, ReasonCode: "allowed", RuleID: "constitution.allow"}, nil
}

func isImmutableLockAction(act *ActionContext) bool {
	if act == nil {
		return true
	}
	if act.Risk == "destructive" || act.Risk == "trust_grant" {
		return true
	}
	if act.Tainted && act.ExternalSink {
		return true
	}
	if strings.HasPrefix(act.OperationID, "constitution.") {
		return true
	}
	return false
}

func (s *Service) HasActiveConstitution(ctx context.Context, ownerID string) (bool, error) {
	head, _, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return false, err
	}
	return head.Version > 0, nil
}

func (s *Service) isPermanentL0OperationClass(opClass string) bool {
	if opClass == "destructive" || opClass == "trust_grant" || opClass == "tainted_external_sink" || tools.IsPermanentL0OperationClass(opClass) {
		return true
	}
	if s != nil && s.permanentL0Check != nil && s.permanentL0Check(opClass) {
		return true
	}
	return false
}

func (s *Service) EffectiveTrustLevel(ctx context.Context, ownerID, opClass, risk string, tainted, externalSink bool) (string, error) {
	if risk == "destructive" || risk == "trust_grant" || (tainted && externalSink) || s.isPermanentL0OperationClass(opClass) {
		return TrustLevelL0, nil
	}
	head, _, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return TrustLevelL0, err
	}
	if head.Version == 0 {
		return TrustLevelL0, nil
	}
	rec, exists, err := s.store.GetTrustState(ctx, ownerID, opClass)
	if err != nil || !exists {
		return TrustLevelL0, err
	}
	return s.verifyTrustStateLevel(&rec, head.Version), nil
}

func (s *Service) verifyTrustStateLevel(rec *TrustStateRecord, activeConstitutionVersion int) string {
	if rec == nil || rec.Level == TrustLevelL0 || rec.ViolationCount > 0 {
		return TrustLevelL0
	}
	if activeConstitutionVersion <= 0 || rec.ConstitutionVersion != activeConstitutionVersion {
		return TrustLevelL0
	}
	if strings.TrimSpace(rec.SignatureB64) == "" || strings.TrimSpace(rec.SigAlg) == "" || strings.TrimSpace(rec.SignerKeyID) == "" {
		return TrustLevelL0
	}
	payload, err := TrustPromotionSigningPayload(rec.OwnerID, rec.OperationClass, rec.Level, rec.ConstitutionVersion, rec.PromotedAt)
	if err != nil {
		return TrustLevelL0
	}
	if err := s.verifyExplicitSignature(rec.SigAlg, rec.SignerKeyID, rec.SignatureB64, payload); err != nil {
		return TrustLevelL0
	}
	return rec.Level
}

type TrustStatusRow struct {
	OperationClass      string `json:"operation_class"`
	StoredLevel         string `json:"stored_level"`
	EffectiveLevel      string `json:"effective_level"`
	ConstitutionVersion int    `json:"constitution_version"`
	CleanRuns           int    `json:"clean_runs"`
	ViolationCount      int    `json:"violation_count"`
	PromotedAt          string `json:"promoted_at"`
	SignatureValid      bool   `json:"signature_valid"`
}

func (s *Service) TrustStatus(ctx context.Context, ownerID string) ([]TrustStatusRow, error) {
	if strings.TrimSpace(ownerID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	head, _, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	records, err := s.store.ListTrustStates(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	rows := make([]TrustStatusRow, 0, len(records))
	for i := range records {
		rec := &records[i]
		eff := s.verifyTrustStateLevel(rec, head.Version)
		rows = append(rows, TrustStatusRow{
			OperationClass:      rec.OperationClass,
			StoredLevel:         rec.Level,
			EffectiveLevel:      eff,
			ConstitutionVersion: rec.ConstitutionVersion,
			CleanRuns:           rec.CleanRuns,
			ViolationCount:      rec.ViolationCount,
			PromotedAt:          rec.PromotedAt,
			SignatureValid:      eff == rec.Level && (rec.Level == TrustLevelL0 || rec.SignatureB64 != ""),
		})
	}
	return rows, nil
}

func (s *Service) RecordRunOutcome(ctx context.Context, ownerID, opClass string, violated bool) (TrustStateRecord, error) {
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(opClass) == "" {
		return TrustStateRecord{}, errorf(ErrorCodeInvalidArgument, "owner_id and operation_class are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	rec, exists, err := s.store.GetTrustState(ctx, ownerID, opClass)
	if err != nil {
		return TrustStateRecord{}, err
	}
	if !exists {
		rec = TrustStateRecord{
			OwnerID:        ownerID,
			OperationClass: opClass,
			Level:          TrustLevelL0,
		}
	}
	if violated {
		rec.Level = TrustLevelL0
		rec.ViolationCount++
		rec.CleanRuns = 0
		rec.SigAlg = ""
		rec.SignerKeyID = ""
		rec.SignatureB64 = ""
		rec.PromotedAt = ""
	} else {
		rec.CleanRuns++
	}
	rec.LastEvaluatedAt = nowStr
	rec.UpdatedAt = nowStr
	if err := s.store.UpsertTrustState(ctx, &rec); err != nil {
		return TrustStateRecord{}, err
	}
	return rec, nil
}

type TrustPromoteRequest struct {
	OperationClass string `json:"operation_class"`
	TargetLevel    string `json:"target_level"`
	ReplayPassed   bool   `json:"replay_passed"`
	SigAlg         string `json:"sig_alg,omitempty"`
	SignerKeyID    string `json:"signer_key_id,omitempty"`
	SignatureB64   string `json:"signature_b64,omitempty"`
	PromotedAt     string `json:"promoted_at,omitempty"`
}

type TrustPromoteResult struct {
	OwnerID             string `json:"owner_id"`
	OperationClass      string `json:"operation_class"`
	Level               string `json:"level"`
	ConstitutionVersion int    `json:"constitution_version"`
	CleanRuns           int    `json:"clean_runs"`
	PromotedAt          string `json:"promoted_at"`
	SigAlg              string `json:"sig_alg"`
	SignerKeyID         string `json:"signer_key_id"`
}

func (s *Service) TrustPromote(ctx context.Context, ownerID string, req *TrustPromoteRequest) (TrustPromoteResult, error) {
	return s.trustPromoteWithAuthority(ctx, ownerID, req, false)
}

func (s *Service) TrustPromoteWithVerifiedOwnerProof(ctx context.Context, ownerID string, req *TrustPromoteRequest) (TrustPromoteResult, error) {
	res, err := s.trustPromoteWithAuthority(ctx, ownerID, req, true)
	if err == nil {
		s.notifyChange(ctx)
	}
	return res, err
}

func (s *Service) TrustDemote(ctx context.Context, ownerID, opClass, actor string) (TrustStateRecord, error) {
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(opClass) == "" {
		return TrustStateRecord{}, errorf(ErrorCodeInvalidArgument, "owner_id and operation_class are required")
	}
	opClass = strings.TrimSpace(opClass)
	s.mu.Lock()
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	rec, exists, err := s.store.GetTrustState(ctx, ownerID, opClass)
	if err != nil {
		s.mu.Unlock()
		return TrustStateRecord{}, err
	}
	if !exists {
		rec = TrustStateRecord{
			OwnerID:        ownerID,
			OperationClass: opClass,
		}
	}
	rec.Level = TrustLevelL0
	rec.PromotedAt = ""
	rec.SigAlg = ""
	rec.SignerKeyID = ""
	rec.SignatureB64 = ""
	rec.LastEvaluatedAt = nowStr
	rec.UpdatedAt = nowStr
	if err := s.store.UpsertTrustState(ctx, &rec); err != nil {
		s.mu.Unlock()
		return TrustStateRecord{}, err
	}
	s.mu.Unlock()
	s.logger.InfoContext(ctx, "trust ladder demoted to L0", "owner_id", ownerID, "operation_class", opClass, "actor", actor)
	s.notifyChange(ctx)
	return rec, nil
}

func (s *Service) trustPromoteWithAuthority(ctx context.Context, ownerID string, req *TrustPromoteRequest, allowVerifiedBiometricSign bool) (TrustPromoteResult, error) {
	if strings.TrimSpace(ownerID) == "" {
		return TrustPromoteResult{}, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	if req == nil || strings.TrimSpace(req.OperationClass) == "" {
		return TrustPromoteResult{}, errorf(ErrorCodeInvalidArgument, "operation_class is required")
	}
	opClass := strings.TrimSpace(req.OperationClass)
	if s.isPermanentL0OperationClass(opClass) {
		return TrustPromoteResult{}, errorf(ErrorCodeForbidden, "operation class %q is permanently pinned at L0", opClass)
	}
	if req.TargetLevel != TrustLevelL1 && req.TargetLevel != TrustLevelL2 {
		return TrustPromoteResult{}, errorf(ErrorCodeInvalidArgument, "target_level must be L1 or L2")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	head, doc, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return TrustPromoteResult{}, err
	}
	if head.Version == 0 {
		return TrustPromoteResult{}, errorf(ErrorCodeConflict, "cannot promote trust level without a signed owner constitution")
	}
	l1Min := defaultL1CleanRuns
	l2Min := defaultL2CleanRuns
	if doc != nil {
		if doc.TrustThresholds.L1MinCleanRuns > 0 {
			l1Min = doc.TrustThresholds.L1MinCleanRuns
		}
		if doc.TrustThresholds.L2MinCleanRuns > 0 {
			l2Min = doc.TrustThresholds.L2MinCleanRuns
		}
	}

	rec, exists, err := s.store.GetTrustState(ctx, ownerID, opClass)
	if err != nil {
		return TrustPromoteResult{}, err
	}
	if !exists {
		return TrustPromoteResult{}, errorf(ErrorCodeConflict, "operation class %q has zero audited clean runs", opClass)
	}
	if rec.ViolationCount > 0 {
		return TrustPromoteResult{}, errorf(ErrorCodeConflict, "operation class %q has %d policy violations; cannot promote", opClass, rec.ViolationCount)
	}
	if !req.ReplayPassed {
		return TrustPromoteResult{}, errorf(ErrorCodeConflict, "trust promotion requires a passing replay benchmark")
	}
	if req.TargetLevel == TrustLevelL2 && s.verifyTrustStateLevel(&rec, head.Version) != TrustLevelL1 {
		return TrustPromoteResult{}, errorf(ErrorCodeConflict, "operation class %q must hold verified L1 before promoting to L2", opClass)
	}
	requiredRuns := l1Min
	if req.TargetLevel == TrustLevelL2 {
		requiredRuns = l2Min
	}
	if rec.CleanRuns < requiredRuns {
		return TrustPromoteResult{}, errorf(ErrorCodeConflict, "operation class %q has %d clean runs; requires at least %d for %s", opClass, rec.CleanRuns, requiredRuns, req.TargetLevel)
	}

	promotedAt := strings.TrimSpace(req.PromotedAt)
	if promotedAt == "" {
		promotedAt = s.now().UTC().Format(time.RFC3339Nano)
	}
	payload, err := TrustPromotionSigningPayload(ownerID, opClass, req.TargetLevel, head.Version, promotedAt)
	if err != nil {
		return TrustPromoteResult{}, err
	}
	var sigAlg, signerKeyID, sigB64 string
	switch {
	case strings.TrimSpace(req.SignatureB64) != "":
		if err := s.verifyExplicitSignature(req.SigAlg, req.SignerKeyID, req.SignatureB64, payload); err != nil {
			return TrustPromoteResult{}, err
		}
		sigAlg = strings.TrimSpace(req.SigAlg)
		signerKeyID = strings.TrimSpace(req.SignerKeyID)
		sigB64 = strings.TrimSpace(req.SignatureB64)
	case allowVerifiedBiometricSign:
		sigAlg, signerKeyID, sigB64, err = s.signOrVerifyOwnerPayload(req.SigAlg, req.SignerKeyID, "", payload)
		if err != nil {
			return TrustPromoteResult{}, err
		}
	default:
		return TrustPromoteResult{}, errorf(ErrorCodeSignatureInvalid, "trust promotion requires an explicit owner cryptographic signature")
	}

	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	rec.Level = req.TargetLevel
	rec.ConstitutionVersion = head.Version
	rec.PromotedAt = promotedAt
	rec.SigAlg = sigAlg
	rec.SignerKeyID = signerKeyID
	rec.SignatureB64 = sigB64
	rec.LastEvaluatedAt = nowStr
	rec.UpdatedAt = nowStr
	if err := s.store.UpsertTrustState(ctx, &rec); err != nil {
		return TrustPromoteResult{}, err
	}
	return TrustPromoteResult{
		OwnerID:             ownerID,
		OperationClass:      opClass,
		Level:               rec.Level,
		ConstitutionVersion: rec.ConstitutionVersion,
		CleanRuns:           rec.CleanRuns,
		PromotedAt:          rec.PromotedAt,
		SigAlg:              rec.SigAlg,
		SignerKeyID:         rec.SignerKeyID,
	}, nil
}

func (s *Service) BindResourceCircle(ctx context.Context, ownerID, kind, resourceID, circle string) error {
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(resourceID) == "" {
		return errorf(ErrorCodeInvalidArgument, "owner_id and resource_id are required")
	}
	if !ValidResourceKind(kind) {
		return errorf(ErrorCodeInvalidArgument, "invalid resource kind %q", kind)
	}
	if !ValidCircle(circle) {
		return errorf(ErrorCodeInvalidArgument, "invalid circle %q", circle)
	}
	head, _, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return err
	}
	ver := head.Version
	if ver < 1 {
		ver = 1
	}
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	return s.store.UpsertResourceBinding(ctx, &ResourceBindingRecord{
		OwnerID:        ownerID,
		ResourceKind:   kind,
		ResourceID:     resourceID,
		Circle:         circle,
		BoundByVersion: ver,
		CreatedAt:      nowStr,
		UpdatedAt:      nowStr,
	})
}

func (s *Service) ResolveResourceCircle(ctx context.Context, ownerID, kind, resourceID string) (string, error) {
	rec, exists, err := s.store.GetResourceBinding(ctx, ownerID, kind, resourceID)
	if err != nil {
		return CirclePrivateSelf, err
	}
	if !exists {
		return CirclePrivateSelf, nil
	}
	return rec.Circle, nil
}

func (s *Service) CanReadResource(ctx context.Context, ownerID, principalID, kind, resourceID string) (allowed bool, circle string, err error) {
	if _, _, err = s.loadVerifiedHead(ctx, ownerID); err != nil {
		return false, CirclePrivateSelf, err
	}
	halted, hErr := s.IsHalted(ctx, ownerID)
	if hErr != nil {
		return false, CirclePrivateSelf, hErr
	}
	if halted {
		return false, CirclePrivateSelf, errorf(ErrorCodeHalted, "owner constitution is halted")
	}
	circle, err = s.ResolveResourceCircle(ctx, ownerID, kind, resourceID)
	if err != nil {
		return false, CirclePrivateSelf, err
	}
	if principalID == ownerID {
		return true, circle, nil
	}
	member, err := s.store.IsMemberOfCircle(ctx, ownerID, circle, principalID)
	if err != nil {
		return false, circle, err
	}
	return member, circle, nil
}

type EstateConfigureRequest struct {
	ThresholdK           int      `json:"threshold_k"`
	TotalN               int      `json:"total_n"`
	DeadManWindowDays    int      `json:"dead_man_window_days"`
	PreserveCircles      []string `json:"preserve_circles"`
	ShredCircles         []string `json:"shred_circles"`
	PostMortemSimulation string   `json:"post_mortem_simulation,omitempty"`
	SigAlg               string   `json:"sig_alg,omitempty"`
	SignerKeyID          string   `json:"signer_key_id,omitempty"`
	SignatureB64         string   `json:"signature_b64,omitempty"`
}

type EstateConfigureResult struct {
	OwnerID              string          `json:"owner_id"`
	ConstitutionVersion  int             `json:"constitution_version"`
	ThresholdK           int             `json:"threshold_k"`
	TotalN               int             `json:"total_n"`
	DeadManWindowDays    int             `json:"dead_man_window_days"`
	PreserveCircles      []string        `json:"preserve_circles"`
	ShredCircles         []string        `json:"shred_circles"`
	PostMortemSimulation string          `json:"post_mortem_simulation"`
	PolicySHA256         string          `json:"policy_sha256"`
	KeyCheckTagB64       string          `json:"key_check_tag_b64"`
	Shares               []ShareEnvelope `json:"shares"`
}

func (s *Service) ConfigureEstate(ctx context.Context, ownerID string, req *EstateConfigureRequest) (EstateConfigureResult, error) {
	if strings.TrimSpace(ownerID) == "" {
		return EstateConfigureResult{}, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	if req == nil {
		return EstateConfigureResult{}, errorf(ErrorCodeInvalidArgument, "estate configure request must not be nil")
	}
	if req.ThresholdK < 2 || req.TotalN < req.ThresholdK || req.TotalN > 10 {
		return EstateConfigureResult{}, errorf(ErrorCodeInvalidArgument, "invalid threshold_k=%d / total_n=%d (require 2 <= k <= n <= 10)", req.ThresholdK, req.TotalN)
	}
	if req.DeadManWindowDays != 0 && req.DeadManWindowDays < minDeadManDays {
		return EstateConfigureResult{}, errorf(ErrorCodeInvalidArgument, "dead_man_window_days must be 0 or >= 14")
	}
	postMortem := strings.TrimSpace(req.PostMortemSimulation)
	if postMortem == "" {
		postMortem = PostMortemForbid
	}
	if postMortem != PostMortemForbid && postMortem != PostMortemArchiveOnly {
		return EstateConfigureResult{}, errorf(ErrorCodeInvalidArgument, "post_mortem_simulation must be forbid or archive_only")
	}
	if err := validateEstateCircles(req.PreserveCircles, req.ShredCircles); err != nil {
		return EstateConfigureResult{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	head, _, err := s.loadVerifiedHead(ctx, ownerID)
	if err != nil {
		return EstateConfigureResult{}, err
	}
	if head.Version == 0 {
		return EstateConfigureResult{}, errorf(ErrorCodeConflict, "cannot configure estate without a signed owner constitution")
	}

	for _, c := range req.ShredCircles {
		if _, err := s.circleKey.EnsureCircleDEK(ownerID, c); err != nil {
			return EstateConfigureResult{}, err
		}
	}
	preserveKEK := make([]byte, EstateKEKBytes)
	defer clear(preserveKEK)
	if _, err := rand.Read(preserveKEK); err != nil {
		return EstateConfigureResult{}, wrapError(ErrorCodeInternal, "generate estate preserve KEK", err)
	}
	if err := s.circleKey.WrapPreserveCircles(ownerID, preserveKEK, req.PreserveCircles); err != nil {
		return EstateConfigureResult{}, err
	}

	preHash, err := EstatePolicyCanonicalHash(ownerID, head.Version, req.ThresholdK, req.TotalN, req.DeadManWindowDays, req.PreserveCircles, req.ShredCircles, "", postMortem)
	if err != nil {
		return EstateConfigureResult{}, err
	}
	keyCheckTag, err := ComputeKeyCheckTag(preserveKEK, ownerID, preHash)
	if err != nil {
		return EstateConfigureResult{}, err
	}
	policySHA, err := EstatePolicyCanonicalHash(ownerID, head.Version, req.ThresholdK, req.TotalN, req.DeadManWindowDays, req.PreserveCircles, req.ShredCircles, keyCheckTag, postMortem)
	if err != nil {
		return EstateConfigureResult{}, err
	}

	rawShares, err := ShamirSplit(preserveKEK, req.ThresholdK, req.TotalN)
	if err != nil {
		return EstateConfigureResult{}, err
	}
	envelopes := make([]ShareEnvelope, 0, len(rawShares))
	for _, rs := range rawShares {
		env, envErr := EncodeShareEnvelope(policySHA, rs, req.ThresholdK, req.TotalN)
		clear(rs.Data)
		if envErr != nil {
			return EstateConfigureResult{}, envErr
		}
		envelopes = append(envelopes, env)
	}

	signPayload, err := EstatePolicySigningPayload(ownerID, head.Version, policySHA)
	if err != nil {
		return EstateConfigureResult{}, err
	}
	sigAlg, signerKeyID, sigB64, err := s.signOrVerifyOwnerPayload(req.SigAlg, req.SignerKeyID, req.SignatureB64, signPayload)
	if err != nil {
		return EstateConfigureResult{}, err
	}

	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	rec := EstatePolicyRecord{
		OwnerID:              ownerID,
		ConstitutionVersion:  head.Version,
		ThresholdK:           req.ThresholdK,
		TotalN:               req.TotalN,
		DeadManWindowDays:    req.DeadManWindowDays,
		DeadManState:         DeadManStateIdle,
		LastCheckinAt:        nowStr,
		GraceStartedAt:       "",
		ChallengeNonce:       "",
		PreserveCircles:      slices.Clone(req.PreserveCircles),
		ShredCircles:         slices.Clone(req.ShredCircles),
		KeyCheckTagB64:       keyCheckTag,
		PostMortemSimulation: postMortem,
		PolicySHA256:         policySHA,
		SigAlg:               sigAlg,
		SignerKeyID:          signerKeyID,
		SignatureB64:         sigB64,
		UpdatedAt:            nowStr,
	}
	if err := s.store.UpsertEstatePolicy(ctx, &rec); err != nil {
		return EstateConfigureResult{}, err
	}
	return EstateConfigureResult{
		OwnerID:              ownerID,
		ConstitutionVersion:  head.Version,
		ThresholdK:           req.ThresholdK,
		TotalN:               req.TotalN,
		DeadManWindowDays:    req.DeadManWindowDays,
		PreserveCircles:      rec.PreserveCircles,
		ShredCircles:         rec.ShredCircles,
		PostMortemSimulation: postMortem,
		PolicySHA256:         policySHA,
		KeyCheckTagB64:       keyCheckTag,
		Shares:               envelopes,
	}, nil
}

func (s *Service) LoadVerifiedEstatePolicy(ctx context.Context, ownerID string) (EstatePolicyRecord, error) {
	rec, exists, err := s.store.GetEstatePolicy(ctx, ownerID)
	if err != nil {
		return EstatePolicyRecord{}, err
	}
	if !exists {
		return EstatePolicyRecord{}, errorf(ErrorCodeNotFound, "estate policy not configured for owner %q", ownerID)
	}
	expectedHash, err := EstatePolicyCanonicalHash(
		rec.OwnerID,
		rec.ConstitutionVersion,
		rec.ThresholdK,
		rec.TotalN,
		rec.DeadManWindowDays,
		rec.PreserveCircles,
		rec.ShredCircles,
		rec.KeyCheckTagB64,
		rec.PostMortemSimulation,
	)
	if err != nil {
		return EstatePolicyRecord{}, err
	}
	if expectedHash != rec.PolicySHA256 {
		return EstatePolicyRecord{}, errorf(ErrorCodeSignatureInvalid, "estate_policy hash mismatch (possible tampering)")
	}
	signPayload, err := EstatePolicySigningPayload(rec.OwnerID, rec.ConstitutionVersion, rec.PolicySHA256)
	if err != nil {
		return EstatePolicyRecord{}, err
	}
	if err := s.verifyExplicitSignature(rec.SigAlg, rec.SignerKeyID, rec.SignatureB64, signPayload); err != nil {
		return EstatePolicyRecord{}, err
	}
	return rec, nil
}

type EstateCheckinRequest struct {
	ChallengeNonce string `json:"challenge_nonce,omitempty"`
}

type EstateCheckinResult struct {
	OwnerID          string `json:"owner_id"`
	DeadManState     string `json:"dead_man_state"`
	LastCheckinAt    string `json:"last_checkin_at"`
	NextCheckinDueAt string `json:"next_checkin_due_at,omitempty"`
}

func (s *Service) validateEstateCheckin(ctx context.Context, ownerID string, req *EstateCheckinRequest) (EstatePolicyRecord, error) {
	if strings.TrimSpace(ownerID) == "" {
		return EstatePolicyRecord{}, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	pol, err := s.LoadVerifiedEstatePolicy(ctx, ownerID)
	if err != nil {
		return EstatePolicyRecord{}, err
	}
	if pol.DeadManState == DeadManStateHaltedAwaitingQuorum || pol.DeadManState == DeadManStateActivated {
		return EstatePolicyRecord{}, errorf(ErrorCodeEstateQuorumRequired, "estate dead-man switch has progressed to %s and requires trustee quorum", pol.DeadManState)
	}
	if pol.DeadManState != DeadManStateIdle && pol.DeadManState != DeadManStateChallengePending {
		return EstatePolicyRecord{}, errorf(ErrorCodeConflict, "invalid estate dead_man_state %q", pol.DeadManState)
	}
	nonce := ""
	if req != nil {
		nonce = strings.TrimSpace(req.ChallengeNonce)
	}
	if pol.DeadManState == DeadManStateChallengePending {
		if pol.ChallengeNonce != "" && nonce != pol.ChallengeNonce {
			return EstatePolicyRecord{}, errorf(ErrorCodeSignatureInvalid, "challenge_nonce does not match active estate dead-man challenge")
		}
	}
	return pol, nil
}

func (s *Service) PreviewEstateCheckin(ctx context.Context, ownerID string, req *EstateCheckinRequest) (EstateCheckinResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pol, err := s.validateEstateCheckin(ctx, ownerID, req)
	if err != nil {
		return EstateCheckinResult{}, err
	}
	now := s.now().UTC()
	nextDue := ""
	if pol.DeadManWindowDays > 0 {
		nextDue = now.Add(time.Duration(pol.DeadManWindowDays) * 24 * time.Hour).Format(time.RFC3339Nano)
	}
	return EstateCheckinResult{
		OwnerID:          ownerID,
		DeadManState:     DeadManStateIdle,
		LastCheckinAt:    now.Format(time.RFC3339Nano),
		NextCheckinDueAt: nextDue,
	}, nil
}

func (s *Service) EstateCheckinTx(ctx context.Context, ownerID string, req *EstateCheckinRequest) (EstateCheckinResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pol, err := s.validateEstateCheckin(ctx, ownerID, req)
	if err != nil {
		return EstateCheckinResult{}, err
	}
	now := s.now().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	if err := s.store.UpdateEstateDeadManState(ctx, ownerID, DeadManStateIdle, nowStr, "", "", nowStr); err != nil {
		return EstateCheckinResult{}, err
	}
	nextDue := ""
	if pol.DeadManWindowDays > 0 {
		nextDue = now.Add(time.Duration(pol.DeadManWindowDays) * 24 * time.Hour).Format(time.RFC3339Nano)
	}
	return EstateCheckinResult{
		OwnerID:          ownerID,
		DeadManState:     DeadManStateIdle,
		LastCheckinAt:    nowStr,
		NextCheckinDueAt: nextDue,
	}, nil
}

func (s *Service) RecordOwnerCheckin(ctx context.Context, ownerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	pol, err := s.LoadVerifiedEstatePolicy(ctx, ownerID)
	if err != nil {
		return err
	}
	if pol.DeadManState == DeadManStateActivated {
		return errorf(ErrorCodeConflict, "estate policy already activated")
	}
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	return s.store.UpdateEstateDeadManState(ctx, ownerID, DeadManStateIdle, nowStr, "", "", nowStr)
}

type DeadManEvaluation struct {
	State          string `json:"state"`
	ChallengeNonce string `json:"challenge_nonce,omitempty"`
	Halted         bool   `json:"halted"`
	Notified       bool   `json:"notified"`
}

func (s *Service) EvaluateDeadManSwitch(ctx context.Context, ownerID string) (DeadManEvaluation, error) {
	s.mu.Lock()
	pol, err := s.LoadVerifiedEstatePolicy(ctx, ownerID)
	if err != nil {
		s.mu.Unlock()
		return DeadManEvaluation{}, err
	}
	if pol.DeadManWindowDays == 0 || pol.DeadManState == DeadManStateActivated || pol.DeadManState == DeadManStateHaltedAwaitingQuorum {
		s.mu.Unlock()
		return DeadManEvaluation{
			State:  pol.DeadManState,
			Halted: pol.DeadManState == DeadManStateHaltedAwaitingQuorum || pol.DeadManState == DeadManStateActivated,
		}, nil
	}
	now := s.now().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	window := time.Duration(pol.DeadManWindowDays) * 24 * time.Hour
	graceHours := s.cfg.DeadManGraceHours
	if graceHours < MinDeadManGraceHours {
		graceHours = MinDeadManGraceHours
	}
	grace := time.Duration(graceHours) * time.Hour

	switch pol.DeadManState {
	case DeadManStateIdle:
		lastCheckin, parseErr := time.Parse(time.RFC3339Nano, pol.LastCheckinAt)
		if parseErr != nil {
			s.mu.Unlock()
			return DeadManEvaluation{}, wrapError(ErrorCodeInternal, "corrupt estate last_checkin_at timestamp", parseErr)
		}
		if now.Sub(lastCheckin) >= window {
			nonce := randomHex(12)
			if err := s.store.UpdateEstateDeadManState(ctx, ownerID, DeadManStateChallengePending, pol.LastCheckinAt, nowStr, nonce, nowStr); err != nil {
				s.mu.Unlock()
				return DeadManEvaluation{}, err
			}
			s.mu.Unlock()
			notified := false
			if s.challengeNotifier != nil {
				if nErr := s.challengeNotifier.NotifyEstateChallenge(ctx, ownerID, nonce); nErr != nil {
					return DeadManEvaluation{State: DeadManStateChallengePending, ChallengeNonce: nonce}, wrapError(ErrorCodeInternal, "notify estate check-in challenge", nErr)
				}
				notified = true
			}
			return DeadManEvaluation{State: DeadManStateChallengePending, ChallengeNonce: nonce, Notified: notified}, nil
		}
		s.mu.Unlock()
		return DeadManEvaluation{State: DeadManStateIdle}, nil

	case DeadManStateChallengePending:
		graceStart, parseErr := time.Parse(time.RFC3339Nano, pol.GraceStartedAt)
		if parseErr != nil {
			s.mu.Unlock()
			return DeadManEvaluation{}, wrapError(ErrorCodeInternal, "corrupt estate grace_started_at timestamp", parseErr)
		}
		if now.Sub(graceStart) >= grace {
			haltRes, signerKeyID, hErr := s.haltLocked(ctx, ownerID, &HaltRequest{Reason: "dead_man_switch_expired"})
			if hErr != nil {
				s.mu.Unlock()
				return DeadManEvaluation{}, hErr
			}
			if err := s.store.UpdateEstateDeadManState(ctx, ownerID, DeadManStateHaltedAwaitingQuorum, pol.LastCheckinAt, pol.GraceStartedAt, pol.ChallengeNonce, nowStr); err != nil {
				s.mu.Unlock()
				return DeadManEvaluation{}, err
			}
			s.mu.Unlock()
			if aErr := s.SyncHaltAnchor(ownerID, haltRes.EventID, haltRes.Seq, HaltEventHalt, signerKeyID); aErr != nil {
				return DeadManEvaluation{}, aErr
			}
			s.CancelInFlightPostHalt(ctx, ownerID, haltRes.Reason, &haltRes)
			notified := false
			if s.trustees != nil {
				if nErr := s.trustees.NotifyTrustees(ctx, ownerID, "dead_man_switch_halted_awaiting_quorum"); nErr != nil {
					return DeadManEvaluation{State: DeadManStateHaltedAwaitingQuorum, Halted: true}, wrapError(ErrorCodeInternal, "notify estate trustees", nErr)
				}
				notified = true
			}
			return DeadManEvaluation{
				State:    DeadManStateHaltedAwaitingQuorum,
				Halted:   true,
				Notified: notified,
			}, nil
		}
		s.mu.Unlock()
		return DeadManEvaluation{State: DeadManStateChallengePending, ChallengeNonce: pol.ChallengeNonce}, nil
	}
	s.mu.Unlock()
	return DeadManEvaluation{State: pol.DeadManState}, nil
}

type EstateRecoverRequest struct {
	Shares     []ShareEnvelope `json:"shares"`
	ExportPath string          `json:"export_path,omitempty"`
}

type EstateRecoverResult struct {
	OwnerID              string   `json:"owner_id"`
	PolicySHA256         string   `json:"policy_sha256"`
	PostMortemSimulation string   `json:"post_mortem_simulation"`
	PreservedCircles     []string `json:"preserved_circles"`
	ShreddedCircles      []string `json:"shredded_circles"`
	TombstonedResources  int      `json:"tombstoned_resources"`
	ExportOutput         string   `json:"export_output,omitempty"`
	HaltEventID          string   `json:"halt_event_id"`
	DeadManState         string   `json:"dead_man_state"`
}

func (s *Service) PreviewEstateRecover(ctx context.Context, ownerID string, req *EstateRecoverRequest) (EstateRecoverResult, error) {
	if req == nil {
		return EstateRecoverResult{}, errorf(ErrorCodeInvalidArgument, "estate recover request must not be nil")
	}
	pol, err := s.LoadVerifiedEstatePolicy(ctx, ownerID)
	if err != nil {
		return EstateRecoverResult{}, err
	}
	if pol.DeadManState == DeadManStateActivated {
		return EstateRecoverResult{}, errorf(ErrorCodeConflict, "estate recovery has already been activated")
	}
	if len(req.Shares) < pol.ThresholdK {
		return EstateRecoverResult{}, errorf(ErrorCodeEstateQuorumError, "estate recovery requires at least %d shares, got %d", pol.ThresholdK, len(req.Shares))
	}
	return EstateRecoverResult{
		OwnerID:              ownerID,
		PolicySHA256:         pol.PolicySHA256,
		PostMortemSimulation: pol.PostMortemSimulation,
		PreservedCircles:     pol.PreserveCircles,
		ShreddedCircles:      pol.ShredCircles,
		DeadManState:         DeadManStateActivated,
	}, nil
}

func (s *Service) EstateRecover(ctx context.Context, ownerID string, req *EstateRecoverRequest) (EstateRecoverResult, error) {
	if strings.TrimSpace(ownerID) == "" {
		return EstateRecoverResult{}, errorf(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	if req == nil {
		return EstateRecoverResult{}, errorf(ErrorCodeInvalidArgument, "estate recover request must not be nil")
	}
	s.mu.Lock()
	pol, err := s.LoadVerifiedEstatePolicy(ctx, ownerID)
	if err != nil {
		s.mu.Unlock()
		return EstateRecoverResult{}, err
	}
	if pol.DeadManState == DeadManStateActivated {
		s.mu.Unlock()
		return EstateRecoverResult{}, errorf(ErrorCodeConflict, "estate recovery has already been activated")
	}
	if len(req.Shares) < pol.ThresholdK {
		s.mu.Unlock()
		return EstateRecoverResult{}, errorf(ErrorCodeEstateQuorumError, "estate recovery requires at least %d shares, got %d", pol.ThresholdK, len(req.Shares))
	}

	rawShares := make([]RawShare, 0, len(req.Shares))
	defer func() {
		for i := range rawShares {
			clear(rawShares[i].Data)
		}
	}()
	for i := range req.Shares {
		rs, dErr := DecodeAndVerifyShareEnvelope(&req.Shares[i], pol.PolicySHA256, pol.ThresholdK, pol.TotalN)
		if dErr != nil {
			s.mu.Unlock()
			return EstateRecoverResult{}, dErr
		}
		rawShares = append(rawShares, rs)
	}

	reconstructedKEK, err := ShamirCombine(rawShares, pol.ThresholdK)
	if err != nil {
		s.mu.Unlock()
		return EstateRecoverResult{}, err
	}
	defer clear(reconstructedKEK)

	preHash, err := EstatePolicyCanonicalHash(
		pol.OwnerID,
		pol.ConstitutionVersion,
		pol.ThresholdK,
		pol.TotalN,
		pol.DeadManWindowDays,
		pol.PreserveCircles,
		pol.ShredCircles,
		"",
		pol.PostMortemSimulation,
	)
	if err != nil {
		s.mu.Unlock()
		return EstateRecoverResult{}, err
	}
	if err := VerifyKeyCheckTag(reconstructedKEK, ownerID, preHash, pol.KeyCheckTagB64); err != nil {
		s.mu.Unlock()
		return EstateRecoverResult{}, err
	}

	for _, circle := range pol.PreserveCircles {
		dek, uErr := s.circleKey.UnwrapCircleDEK(ownerID, circle, reconstructedKEK)
		if uErr != nil {
			s.mu.Unlock()
			return EstateRecoverResult{}, uErr
		}
		clear(dek)
	}

	shredded, err := s.circleKey.ShredCircles(ownerID, pol.ShredCircles)
	if err != nil {
		s.mu.Unlock()
		return EstateRecoverResult{}, wrapError(ErrorCodeInternal, "shred estate circle DEKs", err)
	}
	tombstoned := 0
	for _, circle := range pol.ShredCircles {
		bindings, bErr := s.store.ListResourceBindingsByCircle(ctx, ownerID, circle)
		if bErr != nil {
			s.mu.Unlock()
			return EstateRecoverResult{}, wrapError(ErrorCodeInternal, "list shredded circle resource bindings", bErr)
		}
		for _, b := range bindings {
			if s.archive != nil {
				if fErr := s.archive.ForgetResource(ctx, ownerID, mapResourceKindToArchiveTarget(b.ResourceKind), b.ResourceID, "estate_recovery_shred"); fErr != nil {
					s.mu.Unlock()
					return EstateRecoverResult{}, wrapError(ErrorCodeInternal, "forget shredded circle resource", fErr)
				}
			}
			tombstoned++
		}
	}

	var preserveBindings []ResourceBindingRecord
	for _, circle := range pol.PreserveCircles {
		bindings, bErr := s.store.ListResourceBindingsByCircle(ctx, ownerID, circle)
		if bErr != nil {
			s.mu.Unlock()
			return EstateRecoverResult{}, wrapError(ErrorCodeInternal, "list preserved circle resource bindings", bErr)
		}
		preserveBindings = append(preserveBindings, bindings...)
	}

	var exportOut string
	if s.archive != nil && len(pol.PreserveCircles) > 0 {
		outPath, eErr := s.archive.ExportPreserveCircles(ctx, ownerID, strings.TrimSpace(req.ExportPath), pol.PreserveCircles, preserveBindings)
		if eErr != nil {
			s.mu.Unlock()
			return EstateRecoverResult{}, wrapError(ErrorCodeInternal, "export preserve_circles archive", eErr)
		}
		exportOut = outPath
	}

	haltRes, signerKeyID, err := s.haltLocked(ctx, ownerID, &HaltRequest{Reason: "estate_recovery_activated"})
	if err != nil {
		s.mu.Unlock()
		return EstateRecoverResult{}, wrapError(ErrorCodeInternal, "append estate recovery halt event", err)
	}
	nowStr := s.now().UTC().Format(time.RFC3339Nano)
	if err := s.store.UpdateEstateDeadManState(ctx, ownerID, DeadManStateActivated, pol.LastCheckinAt, pol.GraceStartedAt, pol.ChallengeNonce, nowStr); err != nil {
		s.mu.Unlock()
		return EstateRecoverResult{}, wrapError(ErrorCodeInternal, "update estate dead_man_state to activated", err)
	}
	s.mu.Unlock()

	if aErr := s.SyncHaltAnchor(ownerID, haltRes.EventID, haltRes.Seq, HaltEventHalt, signerKeyID); aErr != nil {
		return EstateRecoverResult{}, wrapError(ErrorCodeInternal, "sync halt anchor after estate recovery", aErr)
	}
	s.CancelInFlightPostHalt(ctx, ownerID, haltRes.Reason, &haltRes)

	return EstateRecoverResult{
		OwnerID:              ownerID,
		PolicySHA256:         pol.PolicySHA256,
		PostMortemSimulation: pol.PostMortemSimulation,
		PreservedCircles:     pol.PreserveCircles,
		ShreddedCircles:      shredded,
		TombstonedResources:  tombstoned,
		ExportOutput:         exportOut,
		HaltEventID:          haltRes.EventID,
		DeadManState:         DeadManStateActivated,
	}, nil
}

func mapResourceKindToArchiveTarget(kind string) string {
	switch kind {
	case ResourceKindMemoryDoc:
		return "memory_document"
	case ResourceKindGoal:
		return "entity"
	case ResourceKindKBCollection:
		return "entity"
	case ResourceKindArchiveStream:
		return "session"
	default:
		return "memory_document"
	}
}

func (s *Service) loadVerifiedHead(ctx context.Context, ownerID string) (VersionRecord, *OwnerConstitution, error) {
	versions, err := s.store.ListVersions(ctx, ownerID)
	if err != nil {
		return VersionRecord{}, nil, err
	}
	var oa OwnerAnchor
	var hasAnchor bool
	if s.anchor != nil {
		oa, hasAnchor, err = s.anchor.LoadOwner(ownerID)
		if err != nil {
			return VersionRecord{}, nil, err
		}
		if hasAnchor && oa.HeadVersion > 0 {
			if len(versions) == 0 {
				return VersionRecord{}, nil, errorf(ErrorCodeRollbackDetected, "constitution_version is empty against anchored version %d", oa.HeadVersion)
			}
			head := versions[len(versions)-1]
			if head.Version < oa.HeadVersion {
				return VersionRecord{}, nil, errorf(ErrorCodeRollbackDetected, "constitution rolled back from version %d to %d", oa.HeadVersion, head.Version)
			}
			anchorIdx := oa.HeadVersion - 1
			if anchorIdx < 0 || anchorIdx >= len(versions) || versions[anchorIdx].DocumentSHA256 != oa.HeadSHA256 {
				return VersionRecord{}, nil, errorf(ErrorCodeRollbackDetected, "constitution anchored version %d sha256 mismatch against trust anchor", oa.HeadVersion)
			}
		}
	}
	if len(versions) == 0 {
		if s.cfg.Required {
			return VersionRecord{}, nil, errorf(ErrorCodeRollbackDetected, "owner constitution is required but not configured")
		}
		return VersionRecord{}, nil, nil
	}
	if err := s.verifyVersionChainRecords(versions); err != nil {
		return VersionRecord{}, nil, err
	}
	head := versions[len(versions)-1]
	if hasAnchor && len(oa.TrustedSignerKeyIDs) > 0 && !slices.Contains(oa.TrustedSignerKeyIDs, head.SignerKeyID) {
		return VersionRecord{}, nil, errorf(ErrorCodeRollbackDetected, "constitution head signed by untrusted key %q", head.SignerKeyID)
	}
	var doc OwnerConstitution
	if err := json.Unmarshal([]byte(head.DocumentJSON), &doc); err != nil {
		return VersionRecord{}, nil, wrapError(ErrorCodeSignatureInvalid, "decode constitution document", err)
	}
	return head, &doc, nil
}

func (s *Service) verifyVersionChain(ctx context.Context, ownerID string) error {
	versions, err := s.store.ListVersions(ctx, ownerID)
	if err != nil {
		return err
	}
	return s.verifyVersionChainRecords(versions)
}

func (s *Service) verifyVersionChainRecords(versions []VersionRecord) error {
	prevSHA := ""
	for i := range versions {
		rec := &versions[i]
		expectedVer := i + 1
		if rec.Version != expectedVer {
			return errorf(ErrorCodeRollbackDetected, "constitution version gap: expected %d, got %d", expectedVer, rec.Version)
		}
		if rec.PrevVersionSHA256 != prevSHA {
			return errorf(ErrorCodeRollbackDetected, "constitution prev_version_sha256 broken at version %d", rec.Version)
		}
		var doc OwnerConstitution
		if err := json.Unmarshal([]byte(rec.DocumentJSON), &doc); err != nil {
			return wrapError(ErrorCodeSignatureInvalid, "decode constitution json", err)
		}
		canon, err := CanonicalJSON(doc)
		if err != nil {
			return err
		}
		if sha256Hex(canon) != rec.DocumentSHA256 {
			return errorf(ErrorCodeSignatureInvalid, "constitution document_sha256 mismatch at version %d", rec.Version)
		}
		payload, err := ConstitutionSigningPayload(rec.OwnerID, rec.Version, rec.PrevVersionSHA256, rec.DocumentSHA256)
		if err != nil {
			return err
		}
		if err := s.verifyExplicitSignature(rec.SigAlg, rec.SignerKeyID, rec.SignatureB64, payload); err != nil {
			return err
		}
		prevSHA = rec.DocumentSHA256
	}
	return nil
}

func (s *Service) signOrVerifyOwnerPayload(sigAlg, signerKeyID, signatureB64 string, payload []byte) (alg, kid, sig string, err error) {
	sigAlg = strings.TrimSpace(sigAlg)
	signerKeyID = strings.TrimSpace(signerKeyID)
	signatureB64 = strings.TrimSpace(signatureB64)
	if signatureB64 != "" {
		if err := s.verifyExplicitSignature(sigAlg, signerKeyID, signatureB64, payload); err != nil {
			return "", "", "", err
		}
		return sigAlg, signerKeyID, signatureB64, nil
	}
	if sigAlg == "" {
		sigAlg = SigAlgEd25519
	}
	var sk SignerKey
	if signerKeyID != "" {
		var ok bool
		sk, ok = s.keys.Lookup(signerKeyID)
		if !ok {
			return "", "", "", errorf(ErrorCodeNotFound, "signer key %q not found", signerKeyID)
		}
		sigAlg = sk.SigAlg
	} else {
		sk, err = s.keys.EnsureDefaultKey(sigAlg)
		if err != nil {
			return "", "", "", err
		}
	}
	if sk.PrivateKeyB64 == "" {
		return "", "", "", errorf(ErrorCodeSignatureInvalid, "signer key %q has no local private key; explicit signature_b64 is required", sk.KeyID)
	}
	privRaw, err := base64.StdEncoding.DecodeString(sk.PrivateKeyB64)
	if err != nil {
		return "", "", "", wrapError(ErrorCodeInternal, "decode private key", err)
	}
	defer clear(privRaw)
	provider, err := s.crypto.Signer(sigAlg)
	if err != nil {
		return "", "", "", err
	}
	sigRaw, err := provider.Sign(privRaw, payload)
	if err != nil {
		return "", "", "", err
	}
	return sigAlg, sk.KeyID, base64.StdEncoding.EncodeToString(sigRaw), nil
}

func (s *Service) signBestEffort(sigAlg, signerKeyID string, payload []byte) (alg, kid, sig string, err error) {
	return s.signOrVerifyOwnerPayload(sigAlg, signerKeyID, "", payload)
}

func (s *Service) verifyExplicitSignature(sigAlg, signerKeyID, signatureB64 string, payload []byte) error {
	sigAlg = strings.TrimSpace(sigAlg)
	signerKeyID = strings.TrimSpace(signerKeyID)
	signatureB64 = strings.TrimSpace(signatureB64)
	if !ValidSigAlg(sigAlg) {
		return errorf(ErrorCodeSignatureInvalid, "unsupported sig_alg %q", sigAlg)
	}
	if signerKeyID == "" {
		return errorf(ErrorCodeSignatureInvalid, "signer_key_id is required")
	}
	sk, ok := s.keys.Lookup(signerKeyID)
	if !ok {
		return errorf(ErrorCodeSignatureInvalid, "unknown signer_key_id %q", signerKeyID)
	}
	if sk.SigAlg != sigAlg {
		return errorf(ErrorCodeSignatureInvalid, "signer key %q algorithm mismatch: expected %s, got %s", signerKeyID, sk.SigAlg, sigAlg)
	}
	pubRaw, err := base64.StdEncoding.DecodeString(sk.PublicKeyB64)
	if err != nil {
		return wrapError(ErrorCodeSignatureInvalid, "decode signer public key", err)
	}
	sigRaw, err := base64.StdEncoding.DecodeString(signatureB64)
	if err != nil {
		return wrapError(ErrorCodeSignatureInvalid, "decode signature_b64", err)
	}
	provider, err := s.crypto.Signer(sigAlg)
	if err != nil {
		return err
	}
	return provider.Verify(pubRaw, payload, sigRaw)
}

func normalizeDocument(doc *OwnerConstitution) OwnerConstitution {
	out := *doc
	if strings.TrimSpace(out.FormatVersion) == "" {
		out.FormatVersion = DocumentFormatVersion
	}
	return out
}

func validateDocument(doc *OwnerConstitution) error {
	if doc.FormatVersion != DocumentFormatVersion {
		return errorf(ErrorCodeInvalidArgument, "unsupported constitution format_version %q", doc.FormatVersion)
	}
	if doc.SpendLimits.MaxTxUSD < 0 || doc.SpendLimits.MaxDailySpendUSD < 0 ||
		doc.SpendLimits.MaxTxMinor < 0 || doc.SpendLimits.MaxDailyMinor < 0 || doc.SpendLimits.MaxMonthlyMinor < 0 {
		return errorf(ErrorCodeInvalidArgument, "spend limits must not be negative")
	}
	if cur := strings.TrimSpace(doc.SpendLimits.Currency); cur != "" {
		if len(cur) != 3 {
			return errorf(ErrorCodeInvalidArgument, "spend_limits.currency %q must be a 3-letter ISO-4217 code", cur)
		}
	}
	for _, w := range doc.QuietWindows {
		if _, err := parseHHMM(w.StartHHMM); err != nil {
			return errorf(ErrorCodeInvalidArgument, "invalid quiet window start_hhmm %q", w.StartHHMM)
		}
		if _, err := parseHHMM(w.EndHHMM); err != nil {
			return errorf(ErrorCodeInvalidArgument, "invalid quiet window end_hhmm %q", w.EndHHMM)
		}
		if tz := strings.TrimSpace(w.Timezone); tz != "" {
			if _, err := time.LoadLocation(tz); err != nil {
				return errorf(ErrorCodeInvalidArgument, "invalid quiet window timezone %q", tz)
			}
		}
	}
	for _, c := range doc.Circles {
		if !ValidCircle(c.Circle) {
			return errorf(ErrorCodeInvalidArgument, "invalid circle %q in constitution", c.Circle)
		}
	}
	return nil
}

func validateEstateCircles(preserve, shred []string) error {
	seenPreserve := make(map[string]struct{}, len(preserve))
	for _, c := range preserve {
		if !ValidCircle(c) {
			return errorf(ErrorCodeInvalidArgument, "invalid preserve circle %q", c)
		}
		seenPreserve[c] = struct{}{}
	}
	for _, c := range shred {
		if !ValidCircle(c) {
			return errorf(ErrorCodeInvalidArgument, "invalid shred circle %q", c)
		}
		if _, overlap := seenPreserve[c]; overlap {
			return errorf(ErrorCodeInvalidArgument, "circle %q cannot appear in both preserve_circles and shred_circles", c)
		}
	}
	return nil
}

func parseHHMM(s string) (int, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, fmt.Errorf("invalid HH:MM %q", s)
	}
	var h, m int
	if _, err := fmt.Sscanf(parts[0], "%d", &h); err != nil || h < 0 || h > 23 {
		return 0, fmt.Errorf("invalid hour in %q", s)
	}
	if _, err := fmt.Sscanf(parts[1], "%d", &m); err != nil || m < 0 || m > 59 {
		return 0, fmt.Errorf("invalid minute in %q", s)
	}
	return h*60 + m, nil
}

func inQuietWindow(now time.Time, windows []QuietWindow) bool {
	for _, w := range windows {
		t := now
		if tz := strings.TrimSpace(w.Timezone); tz != "" {
			if loc, err := time.LoadLocation(tz); err == nil {
				t = now.In(loc)
			}
		}
		start, err1 := parseHHMM(w.StartHHMM)
		end, err2 := parseHHMM(w.EndHHMM)
		if err1 != nil || err2 != nil {
			continue
		}
		cur := t.Hour()*60 + t.Minute()
		if start <= end {
			if cur >= start && cur < end {
				return true
			}
		} else {
			if cur >= start || cur < end {
				return true
			}
		}
	}
	return false
}
