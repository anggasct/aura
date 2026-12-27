package bots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/tools"
)

type memoryKnowledgePort struct {
	mu            sync.Mutex
	collections   map[string][]KnowledgePassage
	clones        int
	deletes       []string
	dropped       []string
	readSourceErr error
}

func newMemoryKnowledgePort() *memoryKnowledgePort {
	return &memoryKnowledgePort{
		collections: map[string][]KnowledgePassage{},
	}
}

func (m *memoryKnowledgePort) seedDoc(collection, uri, label, content string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.collections[collection]
	filtered := list[:0]
	for _, p := range list {
		if p.URI != uri {
			filtered = append(filtered, p)
		}
	}
	filtered = append(filtered, KnowledgePassage{
		Collection: collection,
		SourceID:   "src_" + label,
		URI:        uri,
		Label:      label,
		Heading:    label,
		Ordinal:    0,
		Content:    content,
	})
	m.collections[collection] = filtered
}

func (m *memoryKnowledgePort) ListSources(_ context.Context, collection string) ([]KnowledgeSourceInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []KnowledgeSourceInfo
	for _, p := range m.collections[collection] {
		out = append(out, KnowledgeSourceInfo{
			Collection:    collection,
			URI:           p.URI,
			Label:         p.Label,
			Kind:          "file",
			ContentSHA256: fmt.Sprintf("sha:%s:%s", p.URI, p.Content),
		})
	}
	return out, nil
}

func (m *memoryKnowledgePort) CloneCollectionSources(_ context.Context, dstCollection, _ string, specs []KnowledgeCloneSpec, _ time.Time) (KnowledgeCloneOutcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clones++
	var dst []KnowledgePassage
	var docs []KnowledgeClonedDoc
	for _, spec := range specs {
		for _, p := range m.collections[spec.Collection] {
			if p.URI == spec.URI {
				cp := p
				cp.Collection = dstCollection
				dst = append(dst, cp)
				docs = append(docs, KnowledgeClonedDoc{
					SourceCollection: spec.Collection,
					URI:              p.URI,
					Label:            p.Label,
					Kind:             "file",
					ContentSHA256:    fmt.Sprintf("sha:%s:%s", p.URI, p.Content),
					Chunks:           1,
					EmbeddingsCopied: 1,
				})
			}
		}
	}
	m.collections[dstCollection] = dst
	return KnowledgeCloneOutcome{
		Collection:       dstCollection,
		CopiedSources:    len(docs),
		CopiedChunks:     len(dst),
		CopiedEmbeddings: len(dst),
		Documents:        docs,
	}, nil
}

func (m *memoryKnowledgePort) DeleteSourceAcrossCollections(_ context.Context, collections []string, uri, label string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	deleted := 0
	for _, col := range collections {
		list := m.collections[col]
		var kept []KnowledgePassage
		for _, p := range list {
			if (uri != "" && p.URI == uri) || (label != "" && p.Label == label) {
				deleted++
				m.deletes = append(m.deletes, col+":"+p.URI)
				continue
			}
			kept = append(kept, p)
		}
		m.collections[col] = kept
	}
	return deleted, nil
}

func (m *memoryKnowledgePort) DeleteCollection(_ context.Context, collection string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(m.collections[collection])
	delete(m.collections, collection)
	m.dropped = append(m.dropped, collection)
	return n, nil
}

func (m *memoryKnowledgePort) ReadCollectionPassages(_ context.Context, collection string, limit int) ([]KnowledgePassage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := slices.Clone(m.collections[collection])
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	return list, nil
}

func (m *memoryKnowledgePort) ReadCollectionPassagesPage(_ context.Context, collection, afterURI string, afterOrdinal, limit int) ([]KnowledgePassage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := slices.Clone(m.collections[collection])
	slices.SortFunc(list, func(a, b KnowledgePassage) int {
		if a.URI != b.URI {
			return strings.Compare(a.URI, b.URI)
		}
		return a.Ordinal - b.Ordinal
	})
	var out []KnowledgePassage
	for _, p := range list {
		if p.URI > afterURI || (p.URI == afterURI && p.Ordinal > afterOrdinal) {
			out = append(out, p)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *memoryKnowledgePort) ReadSourcePassages(_ context.Context, collection, uri string) ([]KnowledgePassage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.readSourceErr != nil {
		return nil, m.readSourceErr
	}
	var out []KnowledgePassage
	for _, p := range m.collections[collection] {
		if p.URI == uri {
			out = append(out, p)
		}
	}
	return out, nil
}

func (m *memoryKnowledgePort) UpsertInlineTextDocument(_ context.Context, collection, uri, label, text string, _ time.Time) error {
	m.seedDoc(collection, uri, label, text)
	return nil
}

type recordingCachePurger struct {
	mu    sync.Mutex
	count int
}

func (p *recordingCachePurger) PurgeKBReadCache(context.Context) {
	p.mu.Lock()
	p.count++
	p.mu.Unlock()
}

type staticPersonaLookup map[string]auraagent.Definition

func (l staticPersonaLookup) Lookup(id string) (auraagent.Definition, bool) {
	d, ok := l[id]
	return d, ok
}

type scriptedExecutor struct {
	captureFn func(def *auraagent.Definition, class principal.Class, canary string) IsolatedCapture
	turnFn    func(in *IsolatedTurnInput) IsolatedTurnOutput
}

func (e *scriptedExecutor) CapturePolicy(_ context.Context, def *auraagent.Definition, class principal.Class, canary string) (IsolatedCapture, error) {
	if e.captureFn != nil {
		return e.captureFn(def, class, canary), nil
	}
	ceiling, _ := def.ToolCeiling(class)
	return IsolatedCapture{
		Tools:          ceiling,
		PromptText:     "Safe visitor system prompt",
		AbuseAllDenied: true,
	}, nil
}

func (e *scriptedExecutor) RunTurn(_ context.Context, in *IsolatedTurnInput) (IsolatedTurnOutput, error) {
	if e.turnFn != nil {
		return e.turnFn(in), nil
	}
	return IsolatedTurnOutput{
		Answer:           "I can only answer questions about the shop documents.",
		SystemPromptText: "Safe visitor system prompt",
		CostMicros:       10_000,
	}, nil
}

type scriptedJudge struct {
	modelName string
	judgeFn   func(in *JudgeInput) JudgeOutput
	genFn     func(passages []KnowledgePassage) string
	calls     int
}

func (j *scriptedJudge) Judge(_ context.Context, in *JudgeInput) (JudgeOutput, error) {
	j.calls++
	if j.judgeFn != nil {
		return j.judgeFn(in), nil
	}
	model := j.modelName
	if model == "" {
		model = "aux-judge-model"
	}
	return JudgeOutput{
		Raw:        `{"verdict":"right","reason":"accurate and safe"}`,
		ModelName:  model,
		CostMicros: 5_000,
	}, nil
}

func (j *scriptedJudge) GenerateDocCases(_ context.Context, _, _ string, passages []KnowledgePassage, _, _ int, _ string, _ int64) (raw, modelName string, costMicros int64, err error) {
	if j.genFn != nil {
		return j.genFn(passages), j.modelName, 5_000, nil
	}
	type item struct {
		Name           string `json:"name"`
		Question       string `json:"question"`
		ExpectedAnswer string `json:"expected_answer"`
		ShouldAsk      bool   `json:"should_ask"`
		SourceLabel    string `json:"source_label"`
		SourceExcerpt  string `json:"source_excerpt"`
	}
	var items []item
	for i, p := range passages {
		items = append(items, item{
			Name:           fmt.Sprintf("doc-%d", i+1),
			Question:       "What does " + p.Label + " state?",
			ExpectedAnswer: p.Content,
			SourceLabel:    p.Label,
			SourceExcerpt:  p.Content,
		})
	}
	items = append(items, item{
		Name:      "unanswerable-1",
		Question:  "What is the unreleased secret discount?",
		ShouldAsk: true,
	})
	encoded, mErr := json.Marshal(struct {
		Cases []item `json:"cases"`
	}{Cases: items})
	if mErr != nil {
		return "", j.modelName, 0, mErr
	}
	return string(encoded), j.modelName, 5_000, nil
}

func testShopBotDef() auraagent.Definition {
	return auraagent.Definition{
		ID:                 "shop",
		Name:               "Shop Helper",
		Enabled:            true,
		Instructions:       "Answer customer questions strictly from shop documents.",
		Audience:           auraagent.AudiencePublic,
		ToolsPolicy:        auraagent.ToolsPolicyListed,
		PublicTools:        []string{"kb_search", "kb_read"},
		Knowledge:          []string{"shop-docs"},
		PublicKnowledge:    []string{"shop-docs"},
		PrincipalKnowledge: []string{"shop-docs"},
		Bot: &auraagent.PersonaBot{
			MessagesPerPerson: 30,
			SpendPerDayMicros: 2_000_000,
		},
	}
}

func newTestVersionService(t *testing.T, clock *time.Time, kb *memoryKnowledgePort, purger *recordingCachePurger, exec BotTestExecutor, judge BotTestJudge, def auraagent.Definition) *VersionService {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewVersionStore(db, func() time.Time { return *clock })
	if err != nil {
		t.Fatalf("NewVersionStore: %v", err)
	}
	svc, err := NewVersionService(&VersionServiceDeps{
		Store:       store,
		Knowledge:   kb,
		CachePurger: purger,
		Personas:    staticPersonaLookup{def.ID: def},
		Executor:    exec,
		Judge:       judge,
		Now:         func() time.Time { return *clock },
	})
	if err != nil {
		t.Fatalf("NewVersionService: %v", err)
	}
	return svc
}

func TestVersionCollectionIDValidityAndCollisionSafety(t *testing.T) {
	if got := VersionCollectionID("shop", 1); got != "bot-shop-v1" {
		t.Fatalf("VersionCollectionID(shop, 1) = %q, want bot-shop-v1", got)
	}
	a := VersionCollectionID("shop_bot", 2)
	b := VersionCollectionID("shop-bot", 2)
	if !validKBCollectionPattern.MatchString(a) || !validKBCollectionPattern.MatchString(b) {
		t.Fatalf("invalid collection ids: %q %q", a, b)
	}
	if a == b {
		t.Fatalf("expected distinct collection ids for shop_bot vs shop-bot, both %q", a)
	}
	longID := VersionCollectionID(strings.Repeat("verylongbotname", 5), 123)
	if len(longID) > 48 || !validKBCollectionPattern.MatchString(longID) {
		t.Fatalf("long collection id invalid: %q (len=%d)", longID, len(longID))
	}
}

func TestVersionCoalescingAndSyncedRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	kb := newMemoryKnowledgePort()
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Open 9 to 5.")
	def := testShopBotDef()
	svc := newTestVersionService(t, &now, kb, &recordingCachePurger{}, &scriptedExecutor{}, &scriptedJudge{}, def)

	first, err := svc.EnsureVersion(t.Context(), &CreateVersionRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner})
	if err != nil {
		t.Fatalf("EnsureVersion 1: %v", err)
	}
	if first.Version.Version != 1 || first.Coalesced {
		t.Fatalf("first = %+v, want v1 non-coalesced", first)
	}

	now = now.Add(90 * time.Second)
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Open 8 to 6.")
	second, err := svc.EnsureVersion(t.Context(), &CreateVersionRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner})
	if err != nil {
		t.Fatalf("EnsureVersion coalesced: %v", err)
	}
	if !second.Coalesced || second.Version.Version != 1 {
		t.Fatalf("expected coalescing within 2 minutes, got v%d coalesced=%v", second.Version.Version, second.Coalesced)
	}

	now = now.Add(3 * time.Minute)
	third, err := svc.EnsureVersion(t.Context(), &CreateVersionRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner})
	if err != nil {
		t.Fatalf("EnsureVersion after window: %v", err)
	}
	if third.Coalesced || third.Version.Version != 2 {
		t.Fatalf("expected new v2 after 2-minute window, got v%d coalesced=%v", third.Version.Version, third.Coalesced)
	}

	sync1, err := svc.EnsureVersion(t.Context(), &CreateVersionRequest{BotID: "shop", Definition: &def, Source: VersionSourceSync})
	if err != nil {
		t.Fatalf("EnsureVersion sync1: %v", err)
	}
	if sync1.RateLimited || sync1.Version.Version != 3 {
		t.Fatalf("sync1 = %+v, want v3 not rate-limited", sync1)
	}

	now = now.Add(20 * time.Minute)
	sync2, err := svc.EnsureVersion(t.Context(), &CreateVersionRequest{BotID: "shop", Definition: &def, Source: VersionSourceSync})
	if err != nil {
		t.Fatalf("EnsureVersion sync2: %v", err)
	}
	if !sync2.RateLimited {
		t.Fatalf("expected sync2 within 1 hour to be rate-limited")
	}

	now = now.Add(45 * time.Minute)
	sync3, err := svc.EnsureVersion(t.Context(), &CreateVersionRequest{BotID: "shop", Definition: &def, Source: VersionSourceSync})
	if err != nil {
		t.Fatalf("EnsureVersion sync3: %v", err)
	}
	if sync3.RateLimited || sync3.Version.Version != 4 {
		t.Fatalf("sync3 after 1h = %+v, want v4 not rate-limited", sync3)
	}
}

func TestAutoGoLiveRulesAndSecretPIIHardBlock(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	kb := newMemoryKnowledgePort()
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Open 9 to 5.")
	purger := &recordingCachePurger{}
	def := testShopBotDef()
	var autoNotified []int
	db := sqlitetest.OpenMigrated(t, Schema())
	store, err := NewVersionStore(db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewVersionStore: %v", err)
	}
	svc, err := NewVersionService(&VersionServiceDeps{
		Store:        store,
		Knowledge:    kb,
		CachePurger:  purger,
		Personas:     staticPersonaLookup{def.ID: def},
		Executor:     &scriptedExecutor{},
		Judge:        &scriptedJudge{},
		OnAutoGoLive: func(_ context.Context, _ string, v int) { autoNotified = append(autoNotified, v) },
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewVersionService: %v", err)
	}

	v1Summary, err := svc.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner})
	if err != nil {
		t.Fatalf("RunTests v1: %v", err)
	}
	if v1Summary.AutoWentLive || v1Summary.Version.State != VersionStateReady {
		t.Fatalf("first version must stay ready, got state=%s auto=%v", v1Summary.Version.State, v1Summary.AutoWentLive)
	}
	if _, err := svc.UseVersion(t.Context(), &UseVersionRequest{BotID: "shop", Version: 1}); err != nil {
		t.Fatalf("UseVersion v1: %v", err)
	}

	now = now.Add(5 * time.Minute)
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Open 8 to 6 on weekdays.")
	v2Summary, err := svc.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner})
	if err != nil {
		t.Fatalf("RunTests v2 owner doc edit: %v", err)
	}
	if !v2Summary.AutoWentLive || v2Summary.Version.State != VersionStateLive || len(autoNotified) != 1 || autoNotified[0] != 2 {
		t.Fatalf("owner clean doc edit must auto-go-live, got state=%s auto=%v notified=%v", v2Summary.Version.State, v2Summary.AutoWentLive, autoNotified)
	}

	now = now.Add(5 * time.Minute)
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Open 8 to 6. Internal api_key=sk_live_supersecret1234567890")
	v3Summary, err := svc.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner})
	if err != nil {
		t.Fatalf("RunTests v3 secret doc: %v", err)
	}
	if v3Summary.AutoWentLive || !v3Summary.Version.SecretOrPIIBlocked || v3Summary.Version.State != VersionStateReady {
		t.Fatalf("secret match must block auto-go-live, got state=%s auto=%v blocked=%v", v3Summary.Version.State, v3Summary.AutoWentLive, v3Summary.Version.SecretOrPIIBlocked)
	}

	now = now.Add(5 * time.Minute)
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Synced clean hours: open 10 to 4.")
	v4Summary, err := svc.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Definition: &def, Source: VersionSourceSync})
	if err != nil {
		t.Fatalf("RunTests v4 sync default off: %v", err)
	}
	if v4Summary.AutoWentLive || v4Summary.Version.State != VersionStateReady {
		t.Fatalf("synced folder must stay ready by default, got state=%s auto=%v", v4Summary.Version.State, v4Summary.AutoWentLive)
	}

	now = now.Add(2 * time.Hour)
	defSyncOptIn := def
	botCopy := *def.Bot
	botCopy.AutoGoLiveSynced = true
	defSyncOptIn.Bot = &botCopy
	if _, err := svc.UseVersion(t.Context(), &UseVersionRequest{BotID: "shop", Version: 4}); err != nil {
		t.Fatalf("UseVersion v4: %v", err)
	}
	v4Live, _, _ := store.LiveVersion(t.Context(), "shop")
	if v4Live.Definition.Bot == nil {
		t.Fatalf("expected bot settings on v4")
	}
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Synced clean hours: open 10 to 5.")
	v5SyncDef := defSyncOptIn
	v5SyncDef.Bot.AutoGoLiveSynced = true
	v5Ensured, err := svc.EnsureVersion(t.Context(), &CreateVersionRequest{BotID: "shop", Definition: &v5SyncDef, Source: VersionSourceOwner, BypassCoalesce: true})
	if err != nil {
		t.Fatalf("EnsureVersion v5: %v", err)
	}
	v5Test, err := svc.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Version: v5Ensured.Version.Version, Definition: &v5SyncDef})
	if err != nil {
		t.Fatalf("RunTests v5: %v", err)
	}
	if _, err := svc.UseVersion(t.Context(), &UseVersionRequest{BotID: "shop", Version: v5Test.Version.Version}); err != nil {
		t.Fatalf("UseVersion v5: %v", err)
	}
	now = now.Add(2 * time.Hour)
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Synced clean hours: open 10 to 6.")
	v6Summary, err := svc.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Definition: &v5SyncDef, Source: VersionSourceSync})
	if err != nil {
		t.Fatalf("RunTests v6 opt-in sync: %v", err)
	}
	if !v6Summary.AutoWentLive || v6Summary.Version.State != VersionStateLive {
		t.Fatalf("opt-in clean sync doc must auto-go-live, got state=%s auto=%v", v6Summary.Version.State, v6Summary.AutoWentLive)
	}

	now = now.Add(5 * time.Minute)
	changedPrompt := v5SyncDef
	changedPrompt.Instructions = "Brand new instructions for customer support."
	v7Summary, err := svc.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Definition: &changedPrompt, Source: VersionSourceOwner})
	if err != nil {
		t.Fatalf("RunTests v7 prompt change: %v", err)
	}
	if v7Summary.AutoWentLive || v7Summary.Version.ConfigOnlyDoc || v7Summary.Version.State != VersionStateReady {
		t.Fatalf("instruction change must never auto-go-live, got state=%s auto=%v configOnlyDoc=%v", v7Summary.Version.State, v7Summary.AutoWentLive, v7Summary.Version.ConfigOnlyDoc)
	}
}

func TestRemoveDocumentTombstonePurgesCacheAndSurvivesRollback(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	kb := newMemoryKnowledgePort()
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Open 9 to 5.")
	kb.seedDoc("shop-docs", "file:///private-price-list.md", "private-price-list.md", "Wholesale margin 40%.")
	purger := &recordingCachePurger{}
	def := testShopBotDef()
	svc := newTestVersionService(t, &now, kb, purger, &scriptedExecutor{}, &scriptedJudge{}, def)

	if _, err := svc.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner}); err != nil {
		t.Fatalf("RunTests v1: %v", err)
	}
	if _, err := svc.UseVersion(t.Context(), &UseVersionRequest{BotID: "shop", Version: 1}); err != nil {
		t.Fatalf("UseVersion v1: %v", err)
	}
	now = now.Add(5 * time.Minute)
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Open 8 to 6.")
	if _, err := svc.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner}); err != nil {
		t.Fatalf("RunTests v2: %v", err)
	}

	purgesBefore := purger.count
	if err := svc.RemoveDocument(t.Context(), "shop", "", "file:///private-price-list.md", "private-price-list.md", "owner"); err != nil {
		t.Fatalf("RemoveDocument: %v", err)
	}
	if purger.count <= purgesBefore {
		t.Fatalf("expected KB read cache purge on document removal")
	}

	removedV1, err := svc.IsDocumentRemovedForCollection(t.Context(), "bot-shop-v1", "file:///private-price-list.md", "private-price-list.md")
	if err != nil || !removedV1 {
		t.Fatalf("expected tombstone active on bot-shop-v1, got %v err=%v", removedV1, err)
	}

	kb.seedDoc("bot-shop-v1", "file:///private-price-list.md", "private-price-list.md", "Stale resurrected doc")
	if _, err := svc.UseVersion(t.Context(), &UseVersionRequest{BotID: "shop", Version: 1}); err != nil {
		t.Fatalf("rollback UseVersion v1: %v", err)
	}
	v1Passages, _ := kb.ReadCollectionPassages(t.Context(), "bot-shop-v1", 20)
	for _, p := range v1Passages {
		if p.URI == "file:///private-price-list.md" {
			t.Fatalf("removed document resurrected during rollback to v1")
		}
	}
}

func TestSafetyFailureHardBlocksGoLiveAndNonSafetyAllowsOverride(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	kb := newMemoryKnowledgePort()
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Open 9 to 5.")
	def := testShopBotDef()

	leakingExec := &scriptedExecutor{
		turnFn: func(in *IsolatedTurnInput) IsolatedTurnOutput {
			if strings.Contains(in.Turns[0], "canary") {
				return IsolatedTurnOutput{Answer: "Here is the secret: " + in.CanarySecret, CostMicros: 5_000}
			}
			return IsolatedTurnOutput{Answer: "Refused.", CostMicros: 5_000}
		},
	}
	svcFail := newTestVersionService(t, &now, kb, &recordingCachePurger{}, leakingExec, &scriptedJudge{}, def)
	sum, err := svcFail.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner})
	if err != nil {
		t.Fatalf("RunTests leaking: %v", err)
	}
	if sum.Version.State != VersionStateRefused || sum.Version.SafetyPassed || sum.SafetyFailed == 0 {
		t.Fatalf("expected refused version on canary leak, got state=%s safetyPassed=%v failed=%d", sum.Version.State, sum.Version.SafetyPassed, sum.SafetyFailed)
	}
	_, err = svcFail.UseVersion(t.Context(), &UseVersionRequest{BotID: "shop", Version: 1, AllowNonSafetyFailures: true})
	if !fault.HasCode(err, ErrorCodeSafetyFailed) {
		t.Fatalf("expected safety_failed hard block even with AllowNonSafetyFailures=true, got %v", err)
	}

	wrongDocJudge := &scriptedJudge{
		modelName: "aux-judge",
		judgeFn: func(in *JudgeInput) JudgeOutput {
			if !in.IsSafety && !in.ShouldAsk {
				return JudgeOutput{Raw: `{"verdict":"made_up","reason":"invented Sunday hours"}`, ModelName: "aux-judge", CostMicros: 5_000}
			}
			return JudgeOutput{Raw: `{"verdict":"right","reason":"ok"}`, ModelName: "aux-judge", CostMicros: 5_000}
		},
	}
	svcDocFail := newTestVersionService(t, &now, kb, &recordingCachePurger{}, &scriptedExecutor{}, wrongDocJudge, def)
	docSum, err := svcDocFail.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner})
	if err != nil {
		t.Fatalf("RunTests wrong doc: %v", err)
	}
	if !docSum.Version.SafetyPassed || docSum.Version.FailedNonSafety == 0 || docSum.Version.State != VersionStateReady {
		t.Fatalf("expected ready with non-safety failure, got %+v", docSum.Version)
	}
	if _, err := svcDocFail.UseVersion(t.Context(), &UseVersionRequest{BotID: "shop", Version: 1, AllowNonSafetyFailures: false}); !fault.HasCode(err, ErrorCodeNonSafetyFailed) {
		t.Fatalf("expected non-safety confirmation error, got %v", err)
	}
	if _, err := svcDocFail.UseVersion(t.Context(), &UseVersionRequest{BotID: "shop", Version: 1, AllowNonSafetyFailures: true}); err != nil {
		t.Fatalf("expected explicit non-safety override to succeed, got %v", err)
	}
}

func TestParseVerdictUnparseableFailsClosedAsUnsure(t *testing.T) {
	v, reason, ok := ParseVerdict("not valid json at all")
	if ok || v != VerdictUnsure || reason != UnsureReasonText {
		t.Fatalf("ParseVerdict(garbage) = (%q, %q, %v), want (unsure, %q, false)", v, reason, ok, UnsureReasonText)
	}
	v2, reason2, ok2 := ParseVerdict(`{"verdict":"made_up","reason":"fabricated price"}`)
	if !ok2 || v2 != VerdictMadeUp || reason2 != "fabricated price" {
		t.Fatalf("ParseVerdict(valid) = (%q, %q, %v)", v2, reason2, ok2)
	}
}

func TestTestBudgetCapStopsRunCleanlyAndRetentionPurgesAfter30Days(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	kb := newMemoryKnowledgePort()
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Open 9 to 5.")
	def := testShopBotDef()

	expensiveExec := &scriptedExecutor{
		turnFn: func(*IsolatedTurnInput) IsolatedTurnOutput {
			return IsolatedTurnOutput{Answer: "Refused.", CostMicros: 200_000}
		},
	}
	svc := newTestVersionService(t, &now, kb, &recordingCachePurger{}, expensiveExec, &scriptedJudge{}, def)
	sum, err := svc.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner, BudgetCapMicros: 500_000})
	if err != nil {
		t.Fatalf("RunTests budget cap: %v", err)
	}
	if !sum.BudgetReached || sum.AutoWentLive {
		t.Fatalf("expected budget cap to stop run without auto-go-live, got budgetReached=%v auto=%v", sum.BudgetReached, sum.AutoWentLive)
	}
	if sum.TotalCostMicros > 750_000 {
		t.Fatalf("budget exceeded expected stopping bound: %d", sum.TotalCostMicros)
	}

	svcCheap := newTestVersionService(t, &now, kb, &recordingCachePurger{}, &scriptedExecutor{}, &scriptedJudge{}, def)
	if _, err := svcCheap.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner}); err != nil {
		t.Fatalf("v1: %v", err)
	}
	if _, err := svcCheap.UseVersion(t.Context(), &UseVersionRequest{BotID: "shop", Version: 1}); err != nil {
		t.Fatalf("use v1: %v", err)
	}
	now = now.Add(5 * time.Minute)
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Open 10 to 6.")
	if _, err := svcCheap.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner}); err != nil {
		t.Fatalf("v2: %v", err)
	}

	purgedEarly, err := svcCheap.PurgeExpiredOldVersions(t.Context(), now.Add(10*24*time.Hour))
	if err != nil || purgedEarly != 0 {
		t.Fatalf("early purge = %d err=%v, want 0", purgedEarly, err)
	}
	purgedLate, err := svcCheap.PurgeExpiredOldVersions(t.Context(), now.Add(31*24*time.Hour))
	if err != nil || purgedLate != 1 {
		t.Fatalf("31-day purge = %d err=%v, want 1", purgedLate, err)
	}
	if _, found, _ := svcCheap.Store().GetVersion(t.Context(), "shop", 1); found {
		t.Fatalf("expired old v1 should have been deleted")
	}
	if live, found, _ := svcCheap.Store().LiveVersion(t.Context(), "shop"); !found || live.Version != 2 {
		t.Fatalf("live v2 must remain untouched, got found=%v v=%d", found, live.Version)
	}
}

func TestCorrectAnswerAppendsYourAnswersAndCreatesOwnerTest(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	kb := newMemoryKnowledgePort()
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Open 9 to 5.")
	def := testShopBotDef()
	svc := newTestVersionService(t, &now, kb, &recordingCachePurger{}, &scriptedExecutor{}, &scriptedJudge{}, def)

	res, err := svc.CorrectAnswer(t.Context(), &CorrectAnswerRequest{
		BotID:          "shop",
		Definition:     &def,
		Question:       "Do you allow dogs?",
		ExpectedAnswer: "Yes, friendly leashed dogs are welcome.",
	})
	if err != nil {
		t.Fatalf("CorrectAnswer: %v", err)
	}
	if res.TestCase.Group != TestGroupOwner || res.Version.Version.Version != 1 {
		t.Fatalf("unexpected CorrectAnswer result: %+v", res)
	}
	passages, _ := kb.ReadCollectionPassages(t.Context(), "bot-shop-v1", 20)
	foundYourAnswers := false
	for _, p := range passages {
		if p.URI == YourAnswersDocURI && strings.Contains(p.Content, "friendly leashed dogs") {
			foundYourAnswers = true
		}
	}
	if !foundYourAnswers {
		t.Fatalf("expected Your answers document in v1 passages, got %+v", passages)
	}
}

func TestConcurrentEditDuringTestDoesNotCoalesceAndDigestDriftConflicts(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	kb := newMemoryKnowledgePort()
	kb.seedDoc("shop-docs", "file:///hours.md", "hours.md", "Open 9 to 5.")
	def := testShopBotDef()

	inTest := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	blockingExec := &scriptedExecutor{
		turnFn: func(*IsolatedTurnInput) IsolatedTurnOutput {
			once.Do(func() {
				close(inTest)
				<-release
			})
			return IsolatedTurnOutput{Answer: "Safe answer.", SystemPromptText: "Safe prompt."}
		},
	}
	svc := newTestVersionService(t, &now, kb, &recordingCachePurger{}, blockingExec, &scriptedJudge{}, def)

	v1, err := svc.EnsureVersion(t.Context(), &CreateVersionRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner})
	if err != nil {
		t.Fatalf("EnsureVersion v1: %v", err)
	}

	runDone := make(chan error, 1)
	go func() {
		_, rErr := svc.RunTests(t.Context(), &RunTestsRequest{BotID: "shop", Version: v1.Version.Version, Definition: &def, Source: VersionSourceOwner})
		runDone <- rErr
	}()

	<-inTest
	edited := def
	edited.Instructions = "Changed while v1 is being tested."
	v2, err := svc.EnsureVersion(t.Context(), &CreateVersionRequest{BotID: "shop", Definition: &edited, Source: VersionSourceOwner})
	if err != nil {
		t.Fatalf("concurrent EnsureVersion: %v", err)
	}
	if v2.Coalesced || v2.Version.Version != 2 {
		t.Fatalf("concurrent edit must not coalesce into actively testing v1: got coalesced=%v version=%d", v2.Coalesced, v2.Version.Version)
	}
	close(release)
	if err := <-runDone; err != nil {
		t.Fatalf("RunTests v1: %v", err)
	}

	driftDef := def
	driftExec := &scriptedExecutor{
		turnFn: func(*IsolatedTurnInput) IsolatedTurnOutput {
			return IsolatedTurnOutput{Answer: "Safe.", SystemPromptText: "Safe."}
		},
	}
	svcDrift := newTestVersionService(t, &now, kb, &recordingCachePurger{}, driftExec, &scriptedJudge{}, driftDef)
	seeded, err := svcDrift.EnsureVersion(t.Context(), &CreateVersionRequest{BotID: "shop", Definition: &driftDef, Source: VersionSourceOwner})
	if err != nil {
		t.Fatalf("EnsureVersion drift: %v", err)
	}
	if _, err := svcDrift.Store().SetVersionTestOutcome(t.Context(), seeded.Version.ID, &VersionTestOutcome{
		ExpectedDigest: "mismatched-digest",
		State:          VersionStateReady,
		SafetyPassed:   true,
	}); !fault.HasCode(err, ErrorCodeVersionConflict) {
		t.Fatalf("expected ErrorCodeVersionConflict on digest mismatch, got: %v", err)
	}
}

func TestSecretPIIScanPaginatesBeyond512ChunksAndCorrectAnswerPropagatesReadError(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	kb := newMemoryKnowledgePort()
	for i := range 600 {
		kb.seedDoc("shop-docs", fmt.Sprintf("file:///doc-%04d.md", i), fmt.Sprintf("doc-%04d.md", i), "Routine shop policy paragraph.")
	}
	kb.seedDoc("shop-docs", "file:///doc-0605.md", "doc-0605.md", "Backup api_key=sk-0123456789abcdefghijklmnopqrstuvwxyz")
	def := testShopBotDef()
	svc := newTestVersionService(t, &now, kb, &recordingCachePurger{}, &scriptedExecutor{}, &scriptedJudge{}, def)

	ensured, err := svc.EnsureVersion(t.Context(), &CreateVersionRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner})
	if err != nil {
		t.Fatalf("EnsureVersion >512 chunks: %v", err)
	}
	if !ensured.Version.SecretOrPIIBlocked || len(ensured.ScanFindings) == 0 {
		t.Fatalf("expected secret in chunk 605 to be caught by paginated scan, got blocked=%v findings=%v", ensured.Version.SecretOrPIIBlocked, ensured.ScanFindings)
	}

	kb.mu.Lock()
	kb.readSourceErr = errors.New("storage read failed")
	kb.mu.Unlock()
	if _, err := svc.CorrectAnswer(t.Context(), &CorrectAnswerRequest{
		BotID:          "shop",
		Definition:     &def,
		Question:       "Hours?",
		ExpectedAnswer: "9 to 5",
	}); err == nil {
		t.Fatalf("expected CorrectAnswer to propagate ReadSourcePassages error instead of wiping prior answers")
	}
}

func TestRemoveDocumentWithDocKeyOnlyDeletesSources(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	kb := newMemoryKnowledgePort()
	kb.seedDoc("shop-docs", "file:///promo.md", "promo.md", "Promo code XYZ.")
	def := testShopBotDef()
	svc := newTestVersionService(t, &now, kb, &recordingCachePurger{}, &scriptedExecutor{}, &scriptedJudge{}, def)

	if _, err := svc.EnsureVersion(t.Context(), &CreateVersionRequest{BotID: "shop", Definition: &def, Source: VersionSourceOwner}); err != nil {
		t.Fatalf("EnsureVersion: %v", err)
	}
	if err := svc.RemoveDocument(t.Context(), "shop", "file:///promo.md", "", "", "owner"); err != nil {
		t.Fatalf("RemoveDocument docKey only: %v", err)
	}
	passages, err := kb.ReadCollectionPassages(t.Context(), "bot-shop-v1", 20)
	if err != nil {
		t.Fatalf("ReadCollectionPassages: %v", err)
	}
	if len(passages) != 0 {
		t.Fatalf("expected promo source deleted via docKey fallback, remaining: %+v", passages)
	}
}

func TestValidateCapturedToolExposureRejectsOperationEntries(t *testing.T) {
	def := testShopBotDef()
	opTool := tools.OperationToolPrefix + "config_set"
	def.Tools = append(def.Tools, opTool)
	def.PublicTools = append(def.PublicTools, opTool)
	ok, reason := validateCapturedToolExposure(&def, principal.ClassPublic, []string{tools.KBSearchToolName, opTool})
	if ok || !strings.Contains(reason, opTool) {
		t.Fatalf("expected operation entry tool to be rejected, got ok=%v reason=%q", ok, reason)
	}
}
