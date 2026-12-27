package bots

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
)

var validKBCollectionPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,47}$`)

type VersionServiceDeps struct {
	Store         *VersionStore
	Knowledge     VersionKnowledgePort
	CachePurger   ReadCachePurger
	Personas      PersonaLookup
	Executor      BotTestExecutor
	Judge         BotTestJudge
	LegacyEval    LegacyEvalLoader
	Scanner       SecretPIIScanner
	Leader        LeaderGate
	OnAutoGoLive  AutoGoLiveObserver
	Now           func() time.Time
	Logger        *slog.Logger
	TestBudgetCap int64
}

type VersionService struct {
	store         *VersionStore
	knowledge     VersionKnowledgePort
	cachePurger   ReadCachePurger
	personas      PersonaLookup
	executor      BotTestExecutor
	judge         BotTestJudge
	legacyEval    LegacyEvalLoader
	scanner       SecretPIIScanner
	leader        LeaderGate
	onAutoGoLive  AutoGoLiveObserver
	now           func() time.Time
	logger        *slog.Logger
	testBudgetCap int64

	botMu         sync.Mutex
	activeTestsMu sync.Mutex
	activeTests   map[string]int
	collectionMu  sync.RWMutex
	collectionBot map[string]string
}

func NewVersionService(deps *VersionServiceDeps) (*VersionService, error) {
	if deps == nil || deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "bot version store must not be nil")
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	scanner := deps.Scanner
	if scanner == nil {
		scanner = NewDefaultSecretPIIScanner(nil)
	}
	budgetCap := deps.TestBudgetCap
	if budgetCap <= 0 {
		budgetCap = DefaultTestRunBudgetMicros
	}
	return &VersionService{
		store:         deps.Store,
		knowledge:     deps.Knowledge,
		cachePurger:   deps.CachePurger,
		personas:      deps.Personas,
		executor:      deps.Executor,
		judge:         deps.Judge,
		legacyEval:    deps.LegacyEval,
		scanner:       scanner,
		leader:        deps.Leader,
		onAutoGoLive:  deps.OnAutoGoLive,
		now:           now,
		logger:        logger,
		testBudgetCap: budgetCap,
		activeTests:   map[string]int{},
		collectionBot: map[string]string{},
	}, nil
}

func (s *VersionService) beginVersionTest(versionID string) {
	if s == nil || versionID == "" {
		return
	}
	s.activeTestsMu.Lock()
	s.activeTests[versionID]++
	s.activeTestsMu.Unlock()
}

func (s *VersionService) endVersionTest(versionID string) {
	if s == nil || versionID == "" {
		return
	}
	s.activeTestsMu.Lock()
	if n := s.activeTests[versionID]; n <= 1 {
		delete(s.activeTests, versionID)
	} else {
		s.activeTests[versionID] = n - 1
	}
	s.activeTestsMu.Unlock()
}

func (s *VersionService) isVersionTesting(versionID string) bool {
	if s == nil || versionID == "" {
		return false
	}
	s.activeTestsMu.Lock()
	defer s.activeTestsMu.Unlock()
	return s.activeTests[versionID] > 0
}

func (s *VersionService) Store() *VersionStore {
	if s == nil {
		return nil
	}
	return s.store
}

func VersionCollectionID(botID string, version int) string {
	suffix := "-v" + strconv.Itoa(max(1, version))
	direct := "bot-" + botID + suffix
	if validKBCollectionPattern.MatchString(direct) {
		return direct
	}
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(botID) {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isAlphaNum {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	sanitized := strings.Trim(b.String(), "-")
	if sanitized == "" {
		sanitized = "b"
	}
	sum := sha256.Sum256([]byte(botID))
	hash8 := hex.EncodeToString(sum[:4])
	maxPrefix := 48 - len("bot-") - 1 - len(hash8) - len(suffix)
	if maxPrefix < 1 {
		maxPrefix = 1
	}
	if len(sanitized) > maxPrefix {
		sanitized = strings.TrimRight(sanitized[:maxPrefix], "-")
		if sanitized == "" {
			sanitized = "b"
		}
	}
	return "bot-" + sanitized + "-" + hash8 + suffix
}

func DefaultBotSourceCollection(botID string) string {
	direct := "bot-src-" + botID
	if validKBCollectionPattern.MatchString(direct) {
		return direct
	}
	sum := sha256.Sum256([]byte(botID))
	return "bot-src-" + hex.EncodeToString(sum[:6])
}

func CanonicalDocKey(uri, label string) string {
	if u := strings.TrimSpace(uri); u != "" {
		return u
	}
	return strings.TrimSpace(label)
}

func SourceCollectionsForDefinition(def *auraagent.Definition) []string {
	if def == nil {
		return nil
	}
	var out []string
	add := func(list []string) {
		for _, col := range list {
			col = strings.TrimSpace(col)
			if col == "" || isVersionedCollection(col) || slices.Contains(out, col) {
				continue
			}
			out = append(out, col)
		}
	}
	add(def.Knowledge)
	add(def.PrincipalKnowledge)
	add(def.PublicKnowledge)
	return out
}

func isVersionedCollection(collection string) bool {
	if !strings.HasPrefix(collection, "bot-") {
		return false
	}
	idx := strings.LastIndex(collection, "-v")
	if idx <= 4 || idx+2 >= len(collection) {
		return false
	}
	_, err := strconv.Atoi(collection[idx+2:])
	return err == nil
}

func (s *VersionService) ServingDefinition(ctx context.Context, botID, pinnedVersionID string, liveCurrent *auraagent.Definition) (def auraagent.Definition, versionID string, found bool, err error) {
	if s == nil || s.store == nil {
		return auraagent.Definition{}, "", false, errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return auraagent.Definition{}, "", false, nil
	}
	var v Version
	if strings.TrimSpace(pinnedVersionID) != "" {
		v, found, err = s.store.GetVersionByID(ctx, pinnedVersionID)
		if err != nil {
			return auraagent.Definition{}, "", false, err
		}
		if !found || v.BotID != botID {
			return auraagent.Definition{}, "", false, errorf(ErrorCodeVersionNotFound, "pinned bot version %q for %q not found", pinnedVersionID, botID)
		}
	} else {
		v, found, err = s.store.LiveVersion(ctx, botID)
		if err != nil {
			return auraagent.Definition{}, "", false, err
		}
		if !found {
			hasAny, aErr := s.store.HasAnyVersion(ctx, botID)
			if aErr != nil {
				return auraagent.Definition{}, "", false, aErr
			}
			if hasAny {
				return auraagent.Definition{}, "", false, errorf(ErrorCodeSafetyFailed, "bot %q has no live version available", botID)
			}
			return auraagent.Definition{}, "", false, nil
		}
	}
	frozen := v.Definition.ToDefinition()
	effective := auraagent.ApplySafetyTightening(&frozen, liveCurrent)
	return effective, v.ID, true, nil
}

func (s *VersionService) HasLiveVersion(ctx context.Context, botID string) (bool, error) {
	if s == nil || s.store == nil {
		return false, errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	_, found, err := s.store.LiveVersion(ctx, botID)
	return found, err
}

func (s *VersionService) HasAnyVersion(ctx context.Context, botID string) (bool, error) {
	if s == nil || s.store == nil {
		return false, errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	return s.store.HasAnyVersion(ctx, botID)
}

type CreateVersionRequest struct {
	BotID          string
	Definition     *auraagent.Definition
	Source         VersionSource
	BypassCoalesce bool
}

type EnsureVersionResult struct {
	Version       Version
	Coalesced     bool
	RateLimited   bool
	NextAllowedAt time.Time
	ScanFindings  []string
	Documents     []VersionDocument
}

func (s *VersionService) EnsureVersion(ctx context.Context, req *CreateVersionRequest) (EnsureVersionResult, error) {
	if s == nil || s.store == nil {
		return EnsureVersionResult{}, errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	if req == nil {
		return EnsureVersionResult{}, errorf(ErrorCodeInvalidArgument, "create version request must not be nil")
	}
	botID := strings.TrimSpace(req.BotID)
	def, err := s.resolveBotDefinition(botID, req.Definition)
	if err != nil {
		return EnsureVersionResult{}, err
	}
	source := req.Source
	if source == "" {
		source = VersionSourceOwner
	}

	s.botMu.Lock()
	defer s.botMu.Unlock()

	now := s.now().UTC()
	if source == VersionSourceSync {
		latestSync, found, lErr := s.store.LatestVersionBySource(ctx, def.ID, VersionSourceSync)
		if lErr != nil {
			return EnsureVersionResult{}, lErr
		}
		if found && now.Sub(latestSync.CreatedAt) < SyncedVersionMinInterval {
			return EnsureVersionResult{
				Version:       latestSync,
				RateLimited:   true,
				NextAllowedAt: latestSync.CreatedAt.Add(SyncedVersionMinInterval),
			}, nil
		}
	}

	prevLive, hasLive, err := s.store.LiveVersion(ctx, def.ID)
	if err != nil {
		return EnsureVersionResult{}, err
	}
	prevLatest, hasLatest, err := s.store.LatestVersion(ctx, def.ID)
	if err != nil {
		return EnsureVersionResult{}, err
	}
	donorCollection := ""
	if hasLatest && prevLatest.CollectionID != "" {
		donorCollection = prevLatest.CollectionID
	} else if hasLive && prevLive.CollectionID != "" {
		donorCollection = prevLive.CollectionID
	}

	initialFrozen := FrozenDefinitionFrom(&def, "", false)
	allowCoalesce := !req.BypassCoalesce
	if allowCoalesce && hasLatest && s.isVersionTesting(prevLatest.ID) {
		allowCoalesce = false
	}
	reserved, coalesced, err := s.store.ReserveOrCoalesceVersion(
		ctx,
		def.ID,
		source,
		VersionCoalesceWindow,
		allowCoalesce,
		&initialFrozen,
		VersionCollectionID,
	)
	if err != nil {
		return EnsureVersionResult{}, err
	}
	if coalesced && donorCollection == reserved.CollectionID && hasLive {
		donorCollection = prevLive.CollectionID
	}

	sourceCols := SourceCollectionsForDefinition(&def)
	var docs []VersionDocument
	var scanFindings []string
	if s.knowledge != nil && len(sourceCols) > 0 {
		specs, specErr := s.collectActiveCloneSpecs(ctx, def.ID, sourceCols)
		if specErr != nil {
			s.rollbackReservedVersion(ctx, reserved.ID, coalesced)
			return EnsureVersionResult{}, specErr
		}
		outcome, cloneErr := s.knowledge.CloneCollectionSources(ctx, reserved.CollectionID, donorCollection, specs, now)
		if cloneErr != nil {
			s.rollbackReservedVersion(ctx, reserved.ID, coalesced)
			return EnsureVersionResult{}, cloneErr
		}
		docs = make([]VersionDocument, 0, len(outcome.Documents))
		for i := range outcome.Documents {
			cd := &outcome.Documents[i]
			docs = append(docs, VersionDocument{
				VersionID:        reserved.ID,
				BotID:            def.ID,
				DocKey:           CanonicalDocKey(cd.URI, cd.Label),
				SourceCollection: cd.SourceCollection,
				URI:              cd.URI,
				Label:            cd.Label,
				ContentSHA256:    cd.ContentSHA256,
				Kind:             cd.Kind,
				AddedAt:          now,
			})
		}
		findings, pErr := s.scanVersionCollection(ctx, reserved.CollectionID)
		if pErr != nil {
			s.rollbackReservedVersion(ctx, reserved.ID, coalesced)
			return EnsureVersionResult{}, pErr
		}
		scanFindings = findings
	}

	finalFrozen := FrozenDefinitionFrom(&def, reserved.CollectionID, len(docs) > 0)
	digest := ComputeVersionDigest(&finalFrozen, docs)
	configOnlyDoc := hasLive && prevLive.Definition.NonDocSignature() == finalFrozen.NonDocSignature()

	finalized, err := s.store.FinalizeVersionSnapshot(ctx, reserved.ID, &VersionSnapshotUpdate{
		Source:             source,
		ConfigOnlyDoc:      configOnlyDoc,
		SecretOrPIIBlocked: len(scanFindings) > 0,
		Definition:         finalFrozen,
		DefinitionDigest:   digest,
	}, docs)
	if err != nil {
		return EnsureVersionResult{}, err
	}
	s.rememberCollection(finalized.CollectionID, finalized.BotID)
	return EnsureVersionResult{
		Version:      finalized,
		Coalesced:    coalesced,
		ScanFindings: scanFindings,
		Documents:    docs,
	}, nil
}

func (s *VersionService) rollbackReservedVersion(ctx context.Context, versionID string, coalesced bool) {
	if coalesced || versionID == "" {
		return
	}
	_ = s.store.DeleteVersion(ctx, versionID)
}

func (s *VersionService) collectActiveCloneSpecs(ctx context.Context, botID string, sourceCols []string) ([]KnowledgeCloneSpec, error) {
	var specs []KnowledgeCloneSpec
	seenURI := map[string]struct{}{}
	for _, col := range sourceCols {
		sources, err := s.knowledge.ListSources(ctx, col)
		if err != nil {
			return nil, err
		}
		for i := range sources {
			src := &sources[i]
			if _, dup := seenURI[src.URI]; dup {
				continue
			}
			removed, rErr := s.store.IsDocumentRemoved(ctx, botID, src.URI, src.Label)
			if rErr != nil {
				return nil, rErr
			}
			if removed {
				continue
			}
			seenURI[src.URI] = struct{}{}
			specs = append(specs, KnowledgeCloneSpec{
				Collection: col,
				URI:        src.URI,
			})
		}
	}
	return specs, nil
}

func (s *VersionService) scanVersionCollection(ctx context.Context, collection string) ([]string, error) {
	if s.scanner == nil || s.knowledge == nil || collection == "" {
		return nil, nil
	}
	const pageSize = 256
	afterURI := ""
	afterOrdinal := -1
	for {
		page, err := s.knowledge.ReadCollectionPassagesPage(ctx, collection, afterURI, afterOrdinal, pageSize)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return nil, nil
		}
		if findings := s.scanPassages(page); len(findings) > 0 {
			return findings, nil
		}
		if len(page) < pageSize {
			return nil, nil
		}
		last := page[len(page)-1]
		afterURI = last.URI
		afterOrdinal = last.Ordinal
	}
}

func (s *VersionService) scanPassages(passages []KnowledgePassage) []string {
	if s.scanner == nil {
		return nil
	}
	var findings []string
	for i := range passages {
		for _, finding := range s.scanner.ScanText(passages[i].Content) {
			if !slices.Contains(findings, finding) {
				findings = append(findings, finding)
			}
		}
	}
	slices.Sort(findings)
	return findings
}

func (s *VersionService) RemoveDocument(ctx context.Context, botID, docKey, uri, label, actor string) error {
	if s == nil || s.store == nil {
		return errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	botID = strings.TrimSpace(botID)
	uri = strings.TrimSpace(uri)
	label = strings.TrimSpace(label)
	docKey = strings.TrimSpace(docKey)
	if docKey == "" {
		docKey = CanonicalDocKey(uri, label)
	}
	if botID == "" || docKey == "" {
		return errorf(ErrorCodeInvalidArgument, "bot id and document uri, label, or key are required")
	}
	s.botMu.Lock()
	defer s.botMu.Unlock()
	if err := s.store.RecordRemovedDocument(ctx, &RemovedDocument{
		BotID:     botID,
		DocKey:    docKey,
		URI:       uri,
		Label:     label,
		RemovedAt: s.now().UTC(),
		RemovedBy: actor,
	}); err != nil {
		return err
	}
	if s.knowledge != nil {
		cols, err := s.store.ListAllVersionCollections(ctx, botID)
		if err != nil {
			return err
		}
		if len(cols) > 0 {
			if _, dErr := s.knowledge.DeleteSourceAcrossCollections(ctx, cols, cmp.Or(uri, docKey), label); dErr != nil {
				return dErr
			}
		}
	}
	if s.cachePurger != nil {
		s.cachePurger.PurgeKBReadCache(ctx)
	}
	return nil
}

func (s *VersionService) IsDocumentRemovedForCollection(ctx context.Context, collection, uri, label string) (bool, error) {
	if s == nil || s.store == nil {
		return false, errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	collection = strings.TrimSpace(collection)
	if !isVersionedCollection(collection) {
		return false, nil
	}
	botID, ok, err := s.lookupCollectionBot(ctx, collection)
	if err != nil || !ok {
		return false, err
	}
	return s.store.IsDocumentRemoved(ctx, botID, uri, label)
}

func (s *VersionService) rememberCollection(collection, botID string) {
	if collection == "" || botID == "" {
		return
	}
	s.collectionMu.Lock()
	s.collectionBot[collection] = botID
	s.collectionMu.Unlock()
}

func (s *VersionService) lookupCollectionBot(ctx context.Context, collection string) (botID string, found bool, err error) {
	s.collectionMu.RLock()
	botID, ok := s.collectionBot[collection]
	s.collectionMu.RUnlock()
	if ok {
		return botID, true, nil
	}
	botID, found, err = s.store.BotIDForCollection(ctx, collection)
	if err != nil || !found {
		return "", false, err
	}
	s.rememberCollection(collection, botID)
	return botID, true, nil
}

type UseVersionRequest struct {
	BotID                  string
	Version                int
	AllowNonSafetyFailures bool
}

type UseVersionResult struct {
	Version               Version
	PreviousLiveVersion   int
	EnforcedTombstoneRows int
}

func (s *VersionService) CheckUseVersion(ctx context.Context, req *UseVersionRequest) (Version, int, error) {
	if s == nil || s.store == nil {
		return Version{}, 0, errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	if req == nil || strings.TrimSpace(req.BotID) == "" || req.Version <= 0 {
		return Version{}, 0, errorf(ErrorCodeInvalidArgument, "bot id and positive version are required")
	}
	target, found, err := s.store.GetVersion(ctx, req.BotID, req.Version)
	if err != nil {
		return Version{}, 0, err
	}
	if !found {
		return Version{}, 0, errorf(ErrorCodeVersionNotFound, "bot %q version %d not found", req.BotID, req.Version)
	}
	if !target.SafetyPassed || target.State == VersionStateRefused || target.State == VersionStateTesting {
		return Version{}, 0, errorf(ErrorCodeSafetyFailed, "version %d of %q failed or has not passed safety tests and cannot go live", req.Version, req.BotID)
	}
	if target.FailedNonSafety > 0 && !req.AllowNonSafetyFailures {
		return Version{}, 0, errorf(ErrorCodeNonSafetyFailed, "version %d of %q has %d failing document or owner test(s); confirm override to put it live anyway", req.Version, req.BotID, target.FailedNonSafety)
	}
	var currentLiveNum int
	if live, ok, lErr := s.store.LiveVersion(ctx, req.BotID); lErr == nil && ok {
		currentLiveNum = live.Version
	}
	return target, currentLiveNum, nil
}

func (s *VersionService) UseVersionTx(ctx context.Context, req *UseVersionRequest) (UseVersionResult, error) {
	target, _, err := s.CheckUseVersion(ctx, req)
	if err != nil {
		return UseVersionResult{}, err
	}
	enforced := 0
	if s.knowledge != nil && target.CollectionID != "" {
		removed, rErr := s.store.ListRemovedDocuments(ctx, target.BotID)
		if rErr != nil {
			return UseVersionResult{}, rErr
		}
		for i := range removed {
			n, dErr := s.knowledge.DeleteSourceAcrossCollections(ctx, []string{target.CollectionID}, cmp.Or(removed[i].URI, removed[i].DocKey), removed[i].Label)
			if dErr != nil {
				return UseVersionResult{}, dErr
			}
			enforced += n
		}
	}
	promoted, prevLive, err := s.store.PromoteVersion(ctx, target.BotID, target.Version)
	if err != nil {
		return UseVersionResult{}, err
	}
	return UseVersionResult{
		Version:               promoted,
		PreviousLiveVersion:   prevLive,
		EnforcedTombstoneRows: enforced,
	}, nil
}

func (s *VersionService) AfterVersionPromoted(ctx context.Context, promoted *Version) {
	if s == nil || promoted == nil {
		return
	}
	s.rememberCollection(promoted.CollectionID, promoted.BotID)
	if s.cachePurger != nil {
		s.cachePurger.PurgeKBReadCache(ctx)
	}
}

func (s *VersionService) UseVersion(ctx context.Context, req *UseVersionRequest) (UseVersionResult, error) {
	res, err := s.UseVersionTx(ctx, req)
	if err != nil {
		return UseVersionResult{}, err
	}
	s.AfterVersionPromoted(ctx, &res.Version)
	return res, nil
}

func MayAutoGoLive(v *Version, liveCurrent *auraagent.Definition) bool {
	if v == nil {
		return false
	}
	if !v.SafetyPassed || !v.DocsPassed || !v.OwnerPassed || v.FailedNonSafety > 0 {
		return false
	}
	if v.SecretOrPIIBlocked || !v.ConfigOnlyDoc {
		return false
	}
	switch v.Source {
	case VersionSourceOwner:
		return true
	case VersionSourceSync, VersionSourceURLRefresh:
		return liveCurrent != nil && liveCurrent.AutoGoLiveSynced()
	default:
		return false
	}
}

func (s *VersionService) PurgeExpiredOldVersions(ctx context.Context, now time.Time) (int, error) {
	if s == nil || s.store == nil {
		return 0, errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	if now.IsZero() {
		now = s.now().UTC()
	}
	cutoff := now.UTC().Add(-OldVersionRetention)
	expired, err := s.store.ListExpiredOldVersions(ctx, cutoff, 200)
	if err != nil {
		return 0, err
	}
	purged := 0
	for i := range expired {
		v := &expired[i]
		if v.State == VersionStateLive {
			continue
		}
		if s.knowledge != nil && v.CollectionID != "" {
			if _, dErr := s.knowledge.DeleteCollection(ctx, v.CollectionID); dErr != nil {
				s.logger.WarnContext(ctx, "failed to delete expired bot version collection",
					"component", "bots", "bot_id", v.BotID, "version", v.Version, "collection", v.CollectionID, "error", dErr)
				continue
			}
		}
		if dErr := s.store.DeleteVersion(ctx, v.ID); dErr != nil {
			s.logger.WarnContext(ctx, "failed to delete expired bot version row",
				"component", "bots", "bot_id", v.BotID, "version", v.Version, "error", dErr)
			continue
		}
		s.collectionMu.Lock()
		delete(s.collectionBot, v.CollectionID)
		s.collectionMu.Unlock()
		purged++
	}
	return purged, nil
}

func (s *VersionService) RunRetentionLoop(ctx context.Context) error {
	if s == nil || s.store == nil {
		return errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if s.leader != nil && !s.leader.IsLeader(ctx) {
				continue
			}
			if _, err := s.PurgeExpiredOldVersions(ctx, s.now().UTC()); err != nil && ctx.Err() == nil {
				s.logger.WarnContext(ctx, "bot version retention pass failed", "component", "bots", "error", err)
			}
		}
	}
}

func (s *VersionService) resolveBotDefinition(botID string, override *auraagent.Definition) (auraagent.Definition, error) {
	if override != nil {
		def := *override
		if def.ID == "" {
			def.ID = botID
		}
		if !def.IsBot() {
			return auraagent.Definition{}, errorf(ErrorCodeNotABot, "persona %q is not a bot (audience must be trusted or public)", def.ID)
		}
		return def, nil
	}
	if botID == "" {
		return auraagent.Definition{}, errorf(ErrorCodeInvalidArgument, "bot id is required")
	}
	if s.personas == nil {
		return auraagent.Definition{}, errorf(ErrorCodeUnavailable, "persona registry is unavailable")
	}
	def, ok := s.personas.Lookup(botID)
	if !ok {
		return auraagent.Definition{}, errorf(ErrorCodeNotFound, "bot %q not found", botID)
	}
	if !def.IsBot() {
		return auraagent.Definition{}, errorf(ErrorCodeNotABot, "persona %q is not a bot (audience must be trusted or public)", botID)
	}
	return def, nil
}

func (s *VersionService) LatestVersionSummary(ctx context.Context, botID string) (Version, bool, error) {
	if s == nil || s.store == nil {
		return Version{}, false, errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	return s.store.LatestVersion(ctx, botID)
}

func (s *VersionService) ListVersions(ctx context.Context, botID string, limit int) ([]Version, error) {
	if s == nil || s.store == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	return s.store.ListVersions(ctx, botID, limit)
}

func (s *VersionService) ListRemovedDocuments(ctx context.Context, botID string) ([]RemovedDocument, error) {
	if s == nil || s.store == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	return s.store.ListRemovedDocuments(ctx, botID)
}

func (s *VersionService) ListTestResults(ctx context.Context, versionID, runID string, limit int) ([]TestResult, error) {
	if s == nil || s.store == nil {
		return nil, errorf(ErrorCodeUnavailable, "bots version service is unavailable")
	}
	return s.store.ListTestResults(ctx, versionID, runID, limit)
}
