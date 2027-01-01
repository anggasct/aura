package profile

import (
	stdcontext "context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	StatusCandidate  = "candidate"
	StatusActive     = "active"
	StatusScheduled  = "scheduled"
	StatusSuperseded = "superseded"
	StatusRejected   = "rejected"
	StatusExpired    = "expired"
	StatusDeleted    = "deleted"

	OriginDerived = "derived"
	OriginOwner   = "owner"
	OriginAgent   = "agent"

	ConfidencePolicyV1 = "conf-v1"

	maxKeyChars   = 128
	maxValueChars = 4000
)

var Categories = []string{
	"identity",
	"communication",
	"preference",
	"workflow",
	"routine",
	"project",
	"goal",
	"skill",
	"person",
	"constraint",
}

type Fact struct {
	ID               string
	OwnerID          string
	AgentID          string
	Category         string
	Key              string
	Value            string
	ValueDigest      string
	Status           string
	Origin           string
	OwnerVerified    bool
	TaintSource      string
	Confidence       float64
	ConfidencePolicy string
	ConflictsWithID  string
	SupersededByID   string
	ValidFrom        *time.Time
	ValidUntil       *time.Time
	FadedAt          *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
	Sentence         string
	SentenceLang     string
	LastUsedAt       *time.Time
	Entities         []EntityLink
}

func (f *Fact) NormalizedAgentID() string {
	if f == nil {
		return DefaultAgentID
	}
	return normalizeAgentID(f.AgentID)
}

func (f *Fact) ValidAt(at time.Time) bool {
	if f == nil {
		return false
	}
	if f.ValidFrom != nil && f.ValidFrom.After(at) {
		return false
	}
	if f.ValidUntil != nil && !f.ValidUntil.After(at) {
		return false
	}
	return true
}

type Evidence struct {
	ID            string
	SourceEventID string
	SourceDocID   string
	SourceDigest  string
	Provider      string
	Model         string
	ModelVersion  string
	PromptVersion string
	PromptDigest  string
	TaintSource   string
	ObservedAt    time.Time
}

type Registry interface {
	InsertCandidate(ctx stdcontext.Context, fact *Fact, evidence *Evidence, minConfidence float64) (Fact, error)
	Reinforce(ctx stdcontext.Context, factID string, evidence *Evidence, minConfidence float64) (Fact, error)
	SetState(ctx stdcontext.Context, factID, status, conflictsWith string, confidence float64, verified bool, at time.Time) error
	Promote(ctx stdcontext.Context, factID, origin string, expiresAt *time.Time, at time.Time) error
	ReviveCandidate(ctx stdcontext.Context, factID string, at time.Time) error
	Get(ctx stdcontext.Context, id string) (Fact, bool, error)
	Active(ctx stdcontext.Context, ownerID, category, key string) ([]Fact, error)
	Evidence(ctx stdcontext.Context, factID string) ([]Evidence, error)
	Expire(ctx stdcontext.Context, now time.Time) ([]Fact, error)
	Search(ctx stdcontext.Context, ownerID, category, query string, verifiedOnly bool, limit int, now time.Time) ([]SearchHit, error)
	List(ctx stdcontext.Context, ownerID, status, category string, limit int) ([]Fact, error)
}

type ServiceOptions struct {
	MinConfidence float64
	Scanner       SecretScanner
	Actions       ActionSink
	Observer      Observer
}

type Service struct {
	registry      Registry
	store         *SQLiteStore
	embedder      factEmbedder
	semantic      semanticFactMatcher
	minConfidence float64
	scanner       SecretScanner
	actions       ActionSink
	observer      Observer
}

func NewService(registry Registry, options ServiceOptions) (*Service, error) {
	if registry == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "registry must not be nil")
	}
	if options.MinConfidence < 0 || options.MinConfidence > 1 {
		return nil, fault.New(ErrorCodeInvalidArgument, "minimum confidence must be in [0,1]")
	}
	scanner := options.Scanner
	if scanner == nil {
		scanner = rejectAllScanner{}
	}
	var store *SQLiteStore
	if sq, ok := registry.(*SQLiteStore); ok {
		store = sq
	}
	var embedder factEmbedder
	if fe, ok := registry.(factEmbedder); ok {
		embedder = fe
	}
	var semantic semanticFactMatcher
	if sm, ok := registry.(semanticFactMatcher); ok {
		semantic = sm
	}
	service := &Service{registry: registry, store: store, embedder: embedder, semantic: semantic, minConfidence: options.MinConfidence, scanner: scanner, actions: options.Actions, observer: options.Observer}
	if store != nil && options.Observer != nil {
		store.onEnded = service.observeExpired
	}
	return service, nil
}

func (s *Service) EmbedFactBestEffort(ctx stdcontext.Context, fact *Fact) {
	s.embedFactBestEffort(ctx, fact)
}

func (s *Service) AfterCommit(ctx stdcontext.Context, fn func()) {
	if fn == nil {
		return
	}
	if s != nil {
		if store, ok := s.registry.(*SQLiteStore); ok && store != nil && store.db != nil {
			sqlite.AfterCommit(ctx, store.db, fn)
			return
		}
	}
	fn()
}

func (s *Service) embedFactBestEffort(ctx stdcontext.Context, fact *Fact) {
	if s == nil || s.embedder == nil || fact == nil {
		return
	}
	s.embedder.EmbedFactBestEffort(ctx, fact)
}

func ConfidenceV1(evidence int) float64 {
	if evidence < 1 {
		return 0.50
	}
	return min(0.50+0.10*float64(evidence), 0.95)
}

func normalizeVerifiedConfidence(verified bool, confidence float64) float64 {
	if verified {
		return 1.0
	}
	return confidence
}

func ValueDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func FactID(ownerID, category, key, digest string) string {
	raw := strings.Join([]string{ownerID, category, key, digest}, "\x00")
	sum := sha256.Sum256([]byte(raw))
	return "pf-" + hex.EncodeToString(sum[:])[:16]
}

func checkProposal(ownerID, category, key, value string) error {
	if strings.TrimSpace(ownerID) == "" {
		return fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	valid := false
	for _, categoryID := range Categories {
		if category == categoryID {
			valid = true
			break
		}
	}
	if !valid {
		return fault.New(ErrorCodeInvalidArgument, "fact category is not valid")
	}
	if utf8.RuneCountInString(key) < 1 || utf8.RuneCountInString(key) > maxKeyChars {
		return fault.New(ErrorCodeInvalidArgument, "fact key length is out of range")
	}
	if utf8.RuneCountInString(value) < 1 || utf8.RuneCountInString(value) > maxValueChars {
		return fault.New(ErrorCodeInvalidArgument, "fact value length is out of range")
	}
	return nil
}

func (s *Service) ProposeFact(ctx stdcontext.Context, ownerID, category, key, value string, evidence *Evidence, now time.Time) (Fact, error) {
	return s.ProposeTemporalFact(ctx, &TemporalProposal{
		OwnerID:  ownerID,
		AgentID:  DefaultAgentID,
		Category: category,
		Key:      key,
		Value:    value,
		Evidence: evidence,
	}, now)
}

func (s *Service) ProposeTemporalFact(ctx stdcontext.Context, input *TemporalProposal, now time.Time) (Fact, error) {
	if ctx == nil {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return Fact{}, err
	}
	if input == nil {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "proposal must not be nil")
	}
	ownerID := input.OwnerID
	agentID := normalizeAgentID(input.AgentID)
	category := input.Category
	key := input.Key
	value := input.Value
	evidence := input.Evidence
	if err := checkProposal(ownerID, category, key, value); err != nil {
		return Fact{}, err
	}
	if err := validateValidityInterval(input.ValidFrom, input.ValidUntil); err != nil {
		return Fact{}, err
	}
	category = NormalizeDerivedCategory(category, key, value)
	if DerivedSensitiveReason(category, key, value, s.scanner) != "" || DerivedMetaArtifactReason(category, key, value) != "" {
		return Fact{}, fault.New(ErrorCodeProfileInvalid, "derived fact is not persistable")
	}
	if evidence == nil {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "evidence must not be nil")
	}
	if now.IsZero() {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "timestamp must not be zero")
	}
	validEntities, err := s.validateEntities(implicitEntityInputs(category, key, input.Entities))
	if err != nil {
		return Fact{}, err
	}
	entityNames := make([]string, 0, len(validEntities))
	for i := range validEntities {
		entityNames = append(entityNames, validEntities[i].Name)
	}
	digest := ValueDigest(value)
	observedAt := evidence.ObservedAt
	if observedAt.IsZero() {
		observedAt = now
	}
	var semanticMatch *Fact
	if s.semantic != nil && s.store != nil && !sqlite.InTx(ctx, s.store.db) {
		if match, _, ok, semErr := s.store.FindSemanticDuplicateScoped(ctx, ownerID, agentID, category, key, value, semanticDedupeCosineThreshold, now); semErr == nil && ok {
			semanticMatch = &match
		}
	} else if s.semantic != nil && s.store == nil {
		if match, _, ok, semErr := s.semantic.FindSemanticDuplicate(ctx, ownerID, category, key, value, semanticDedupeCosineThreshold, now); semErr == nil && ok {
			semanticMatch = &match
		}
	}

	var result Fact
	apply := func(txCtx stdcontext.Context) error {
		if s.store != nil {
			if err := s.store.ActivateDue(txCtx, now); err != nil {
				return err
			}
			blocked, err := s.store.IsTombstoned(txCtx, ownerID, agentID, category, key, value, digest, entityNames, observedAt)
			if err != nil {
				return err
			}
			if blocked {
				return fault.New(ErrorCodeProfileConflict, "fact is suppressed by forget tombstone")
			}
			live, found, err := s.store.FindLiveByTuple(txCtx, ownerID, agentID, category, key, digest)
			if err != nil {
				return err
			}
			if found {
				reinforced, err := s.registry.Reinforce(txCtx, live.ID, evidence, s.minConfidence)
				if err != nil {
					return err
				}
				if _, err := s.store.LinkFactEntities(txCtx, reinforced.ID, ownerID, agentID, validEntities, evidence.TaintSource, now); err != nil {
					return err
				}
				result = reinforced
				return nil
			}
			if startsLater(input.ValidFrom, now) {
				plan, planned, err := s.store.findScheduled(txCtx, ownerID, agentID, category, key, digest)
				if err != nil {
					return err
				}
				if planned {
					if _, err := s.store.AddEvidence(txCtx, plan.ID, evidence); err != nil {
						return err
					}
					result = plan
					return nil
				}
			}
			latest, latestFound, err := s.store.FindLatestByTuple(txCtx, ownerID, agentID, category, key, digest)
			if err != nil {
				return err
			}
			if latestFound && (latest.Status == StatusRejected || latest.Status == StatusDeleted) {
				known, err := s.registry.Evidence(txCtx, latest.ID)
				if err != nil {
					return err
				}
				for i := range known {
					if known[i].SourceDigest == evidence.SourceDigest {
						return fault.New(ErrorCodeProfileConflict, "decided value cannot be resurrected from the same source")
					}
				}
				if latest.Status == StatusRejected {
					if err := s.registry.ReviveCandidate(txCtx, latest.ID, now); err != nil {
						return err
					}
					reinforced, err := s.registry.Reinforce(txCtx, latest.ID, evidence, s.minConfidence)
					if err != nil {
						return err
					}
					if _, err := s.store.LinkFactEntities(txCtx, reinforced.ID, ownerID, agentID, validEntities, evidence.TaintSource, now); err != nil {
						return err
					}
					result = reinforced
					return nil
				}
			}
		} else {
			id := ScopedFactID(ownerID, agentID, category, key, digest)
			existing, found, err := s.registry.Get(txCtx, id)
			if err != nil {
				return err
			}
			if found {
				reinforced, err := s.repropose(txCtx, &existing, evidence, now)
				if err != nil {
					return err
				}
				result = reinforced
				return nil
			}
		}

		var categoryActives, categoryCandidates, allActives, allCandidates []Fact
		if s.store != nil {
			scope := []string{agentID}
			var err error
			if categoryActives, err = s.store.ListFactsScoped(txCtx, ownerID, scope, StatusActive, category, dedupeScanLimit); err != nil {
				return err
			}
			if categoryCandidates, err = s.store.ListFactsScoped(txCtx, ownerID, scope, StatusCandidate, category, dedupeScanLimit); err != nil {
				return err
			}
			if allActives, err = s.store.ListFactsScoped(txCtx, ownerID, scope, StatusActive, "", dedupeScanLimit); err != nil {
				return err
			}
			if allCandidates, err = s.store.ListFactsScoped(txCtx, ownerID, scope, StatusCandidate, "", dedupeScanLimit); err != nil {
				return err
			}
		} else {
			var err error
			if categoryActives, err = s.registry.List(txCtx, ownerID, StatusActive, category, dedupeScanLimit); err != nil {
				return err
			}
			if categoryCandidates, err = s.registry.List(txCtx, ownerID, StatusCandidate, category, dedupeScanLimit); err != nil {
				return err
			}
			if allActives, err = s.registry.List(txCtx, ownerID, StatusActive, "", dedupeScanLimit); err != nil {
				return err
			}
			if allCandidates, err = s.registry.List(txCtx, ownerID, StatusCandidate, "", dedupeScanLimit); err != nil {
				return err
			}
		}

		if match, ok := selectNearDuplicateFact(categoryActives, categoryCandidates, key, value, now); ok {
			reinforced, err := s.registry.Reinforce(txCtx, match.ID, evidence, s.minConfidence)
			if err != nil {
				return err
			}
			if s.store != nil {
				if _, err := s.store.LinkFactEntities(txCtx, reinforced.ID, ownerID, agentID, validEntities, evidence.TaintSource, now); err != nil {
					return err
				}
			}
			result = reinforced
			return nil
		}
		if match, ok := selectCrossCategoryNearDuplicateFact(allActives, allCandidates, category, key, value, now); ok {
			reinforced, err := s.registry.Reinforce(txCtx, match.ID, evidence, s.minConfidence)
			if err != nil {
				return err
			}
			if s.store != nil {
				if _, err := s.store.LinkFactEntities(txCtx, reinforced.ID, ownerID, agentID, validEntities, evidence.TaintSource, now); err != nil {
					return err
				}
			}
			result = reinforced
			return nil
		}
		if semanticMatch != nil {
			reinforced, err := s.registry.Reinforce(txCtx, semanticMatch.ID, evidence, s.minConfidence)
			if err != nil {
				return err
			}
			if s.store != nil {
				if _, err := s.store.LinkFactEntities(txCtx, reinforced.ID, ownerID, agentID, validEntities, evidence.TaintSource, now); err != nil {
					return err
				}
			}
			result = reinforced
			return nil
		}

		var factID string
		if s.store != nil {
			var err error
			factID, err = s.store.AllocateFactID(txCtx, ownerID, agentID, category, key, digest)
			if err != nil {
				return err
			}
		} else {
			factID = ScopedFactID(ownerID, agentID, category, key, digest)
		}
		initialStatus := StatusCandidate
		if isHistoricalInterval(input.ValidUntil, now) {
			initialStatus = StatusExpired
		}
		fact := Fact{
			ID: factID, OwnerID: ownerID, AgentID: agentID, Category: category, Key: key, Value: value,
			ValueDigest: digest, Status: initialStatus, Origin: OriginDerived,
			TaintSource: evidence.TaintSource,
			Confidence:  ConfidenceV1(1), ConfidencePolicy: ConfidencePolicyV1,
			ValidFrom: input.ValidFrom, ValidUntil: input.ValidUntil,
			Sentence: input.Sentence, SentenceLang: input.SentenceLang,
			CreatedAt: now, UpdatedAt: now,
		}
		if initialStatus == StatusCandidate {
			normKey := normalizeFactKey(key)
			for _, active := range collectPrioritizedFacts(categoryActives, nil) {
				if !active.ValidAt(now) {
					continue
				}
				if (active.Key == key || (normKey != "" && normalizeFactKey(active.Key) == normKey)) && active.ValueDigest != digest {
					fact.ConflictsWithID = active.ID
					break
				}
			}
		}
		minConf := s.minConfidence
		if initialStatus != StatusCandidate {
			minConf = 0
		}
		created, err := s.registry.InsertCandidate(txCtx, &fact, evidence, minConf)
		if err != nil {
			return err
		}
		if s.store != nil && len(validEntities) > 0 {
			links, err := s.store.LinkFactEntities(txCtx, created.ID, ownerID, agentID, validEntities, evidence.TaintSource, now)
			if err != nil {
				return err
			}
			created.Entities = links
		}
		result = created
		return nil
	}

	if s.store != nil {
		if err := sqlite.RunInTx(ctx, s.store.db, apply); err != nil {
			return Fact{}, err
		}
		return result, nil
	}
	if err := apply(ctx); err != nil {
		return Fact{}, err
	}
	return result, nil
}

func (s *Service) validateEntities(inputs []EntityLinkInput) ([]EntityLinkInput, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	if len(inputs) > maxEntitiesPerFact {
		return nil, fault.New(ErrorCodeProfileInvalid, "too many entities linked to one fact")
	}
	validated := make([]EntityLinkInput, 0, len(inputs))
	seen := make(map[string]bool, len(inputs))
	for i := range inputs {
		cleaned, err := validateEntityLinkInput(&inputs[i], s.scanner)
		if err != nil {
			return nil, err
		}
		dedupeKey := cleaned.Kind + "\x00" + normalizeEntityKey(cleaned.Name) + "\x00" + cleaned.Role
		if seen[dedupeKey] {
			continue
		}
		seen[dedupeKey] = true
		validated = append(validated, cleaned)
	}
	return validated, nil
}

func (s *Service) repropose(ctx stdcontext.Context, existing *Fact, evidence *Evidence, now time.Time) (Fact, error) {
	switch existing.Status {
	case StatusActive, StatusCandidate:
		return s.registry.Reinforce(ctx, existing.ID, evidence, s.minConfidence)
	case StatusRejected, StatusDeleted:
		known, err := s.registry.Evidence(ctx, existing.ID)
		if err != nil {
			return Fact{}, err
		}
		for i := range known {
			if known[i].SourceDigest == evidence.SourceDigest {
				return Fact{}, fault.New(ErrorCodeProfileConflict, "decided value cannot be resurrected from the same source")
			}
		}
		if err := s.registry.ReviveCandidate(ctx, existing.ID, now); err != nil {
			return Fact{}, err
		}
		return s.registry.Reinforce(ctx, existing.ID, evidence, s.minConfidence)
	default:
		return Fact{}, fault.New(ErrorCodeProfileConflict, "fact is in a terminal state")
	}
}

func (s *Service) ReinforceFact(ctx stdcontext.Context, factID string, evidence *Evidence) (Fact, error) {
	if ctx == nil {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if strings.TrimSpace(factID) == "" {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "fact id must not be empty")
	}
	if evidence == nil {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "evidence must not be nil")
	}
	return s.registry.Reinforce(ctx, factID, evidence, s.minConfidence)
}

func (s *Service) DeleteFact(ctx stdcontext.Context, ownerID, factID string, now time.Time) error {
	return s.DeleteFactScoped(ctx, ownerID, nil, nil, factID, now)
}

func (s *Service) DeleteFactScoped(ctx stdcontext.Context, ownerID string, allowedAgents, tombstoneAgents []string, factID string, now time.Time) error {
	if err := s.ownerArgs(ctx, ownerID, factID, now); err != nil {
		return err
	}
	fact, found, err := s.registry.Get(ctx, factID)
	if err != nil {
		return err
	}
	if !found || fact.OwnerID != ownerID || !agentInScope(fact.NormalizedAgentID(), allowedAgents) {
		return fault.New(ErrorCodeProfileNotFound, "fact does not exist")
	}
	if fact.Status == StatusDeleted {
		return nil
	}
	if s.store != nil {
		scope := buildTombstoneAgentScope(fact.NormalizedAgentID(), tombstoneAgents)
		tombstones := make([]ForgetTombstone, 0, len(scope))
		for _, agent := range scope {
			tombstones = append(tombstones, ForgetTombstone{
				OwnerID:        ownerID,
				AgentID:        agent,
				ScopeKind:      TombstoneScopeFact,
				Category:       fact.Category,
				FactKey:        fact.Key,
				ValueDigest:    fact.ValueDigest,
				SourceCutoffAt: now.UTC(),
				CreatedAt:      now.UTC(),
			})
		}
		if _, err := s.store.SoftDeleteFacts(ctx, []string{factID}, nil, tombstones, now); err != nil {
			return err
		}
	} else {
		if err := s.registry.SetState(ctx, factID, StatusDeleted, fact.ConflictsWithID, fact.Confidence, fact.OwnerVerified, now); err != nil {
			return err
		}
	}
	return s.recordAction(ctx, ownerID, factID, "delete", &fact, now)
}

func (s *Service) ExpireFacts(ctx stdcontext.Context, now time.Time) ([]Fact, error) {
	if ctx == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if now.IsZero() {
		return nil, fault.New(ErrorCodeInvalidArgument, "timestamp must not be zero")
	}
	expired, err := s.registry.Expire(ctx, now)
	if err != nil {
		return nil, err
	}
	s.observeExpired(ctx, expired, now)
	return expired, nil
}

func (s *Service) ExpireScopedFacts(ctx stdcontext.Context, ownerID string, agents []string, now time.Time) ([]Fact, error) {
	if ctx == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if now.IsZero() {
		return nil, fault.New(ErrorCodeInvalidArgument, "timestamp must not be zero")
	}
	if len(agents) == 0 {
		return []Fact{}, nil
	}
	sqlStore, ok := s.registry.(*SQLiteStore)
	if !ok {
		return s.ExpireFacts(ctx, now)
	}
	expired, err := sqlStore.ExpireScoped(ctx, ownerID, agents, now)
	if err != nil {
		return nil, err
	}
	s.observeExpired(ctx, expired, now)
	return expired, nil
}

func (s *Service) observeExpired(ctx stdcontext.Context, expired []Fact, now time.Time) {
	for i := range expired {
		lag := time.Duration(0)
		if expired[i].ValidUntil != nil {
			lag = now.Sub(*expired[i].ValidUntil)
			if lag < 0 {
				lag = 0
			}
		}
		observeWith(ctx, s.observer, &Observation{Kind: ObserveExpiry, Lag: lag})
	}
}

func (s *Service) GetFact(ctx stdcontext.Context, ownerID, factID string) (Fact, error) {
	if ctx == nil {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return Fact{}, err
	}
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(factID) == "" {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "owner and fact id must not be empty")
	}
	fact, found, err := s.registry.Get(ctx, factID)
	if err != nil {
		return Fact{}, err
	}
	if !found || fact.OwnerID != ownerID {
		return Fact{}, fault.New(ErrorCodeProfileNotFound, "fact does not exist")
	}
	return fact, nil
}

type rejectAllScanner struct{}

func (rejectAllScanner) Contains(string) bool { return false }

func (s *Service) ListFacts(ctx stdcontext.Context, ownerID, status, category string, limit int) ([]Fact, error) {
	if ctx == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if limit <= 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "fact list limit must be positive")
	}
	return s.registry.List(ctx, ownerID, status, category, limit)
}

func (s *Service) EvidenceFor(ctx stdcontext.Context, factID string) ([]Evidence, error) {
	if ctx == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	return s.registry.Evidence(ctx, factID)
}
