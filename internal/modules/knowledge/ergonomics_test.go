package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/embedding"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type panicIndex struct{}

func (panicIndex) ScopeChunks(context.Context, []string) (int, error) {
	panic("unexpected ScopeChunks call")
}

func (panicIndex) TermFrequency(context.Context, []string, string, int) (int, error) {
	panic("unexpected TermFrequency call")
}

func (panicIndex) Search(context.Context, []string, []string, int) ([]Hit, error) {
	panic("unexpected Search call")
}

func (panicIndex) ReadNeighbors(context.Context, []string, string, int, int) ([]Hit, error) {
	panic("unexpected ReadNeighbors call")
}

type emptyVectorIndex struct{}

func (emptyVectorIndex) Current(context.Context, []string) (VectorView, error) {
	return emptyView{}, nil
}

func TestKBSearchUnattachedCollectionDoesZeroQueriesAndNoEmbed(t *testing.T) {
	t.Parallel()
	embedder := &countingEmbedder{vector: []float32{1, 0, 0, 0}}
	retriever, err := NewRetriever(panicIndex{}, &fakeSecrets{}, WithVectors(&VectorConfig{
		Index:    emptyVectorIndex{},
		Embedder: embedder,
		Settings: vectorSettings(false),
	}))
	if err != nil {
		t.Fatalf("NewRetriever: %v", err)
	}
	adapter := NewToolAdapter(retriever)
	res, err := adapter(t.Context(), &toolbroker.ToolRequest{
		ToolName:       "kb_search",
		Arguments:      json.RawMessage(`{"query":"refund","collection":"secret"}`),
		Knowledge:      []string{"guides"},
		PrincipalClass: principal.ClassOwner,
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("adapter: %v", err)
	}
	if string(res.Output) != string(emptyKnowledgeSearchSnippet) {
		t.Fatalf("output = %s, want %s", res.Output, emptyKnowledgeSearchSnippet)
	}
	if len(embedder.sent()) != 0 {
		t.Fatalf("embedder calls = %d, want 0", len(embedder.sent()))
	}
}

func TestKBSearchFilteredLexicalAndVectorPreRankingPushdown(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := newKBTestDB(t)
	store := mustNewSQLiteStore(t, db)
	index := mustNewSQLiteIndex(t, db)
	vecSource, err := NewSQLiteVectorSource(db)
	if err != nil {
		t.Fatalf("NewSQLiteVectorSource: %v", err)
	}

	seed := func(collection, uri, label string, texts ...string) {
		t.Helper()
		write := kbWrite(collection, uri, "sha-"+uri, kbChunks(texts...))
		write.Label = label
		if _, err := store.ReplaceSource(ctx, write); err != nil {
			t.Fatalf("ReplaceSource(%s/%s): %v", collection, uri, err)
		}
	}

	for i := range 60 {
		seed("vault", fmt.Sprintf("file:///distractor-%d.md", i), fmt.Sprintf("2-other/distractor-%d.md", i),
			"quasar quasar quasar quasar distractor payload")
	}
	seed("vault", "file:///target.md", "1-projects/aura_100%/spec.md", "quasar target intro", "second chunk details")
	seed("vault", "file:///wildcard-decoy.md", "1-projects/auraX100Y/spec.md", "quasar decoy")
	seed("other", "file:///other.md", "1-projects/aura_100%/spec.md", "quasar other collection")

	settings := vectorSettings(false)
	var allChunks []struct {
		rowID int64
		sha   string
	}
	func() {
		rows, queryErr := db.QueryContext(ctx, `SELECT rowid, content_sha256 FROM kb_chunk`)
		if queryErr != nil {
			t.Fatalf("list chunks: %v", queryErr)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var r int64
			var sha string
			if scanErr := rows.Scan(&r, &sha); scanErr != nil {
				t.Fatalf("scan chunk: %v", scanErr)
			}
			allChunks = append(allChunks, struct {
				rowID int64
				sha   string
			}{rowID: r, sha: sha})
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			t.Fatalf("iterate chunks: %v", rowsErr)
		}
	}()
	rawVec := embedding.Encode([]float32{1, 0, 0, 0})
	for _, c := range allChunks {
		if _, err := db.ExecContext(ctx, `
			INSERT INTO kb_embedding (chunk_rowid, fingerprint, content_sha256, vector)
			VALUES (?, ?, ?, ?)`,
			c.rowID, settings.Fingerprint, c.sha, rawVec); err != nil {
			t.Fatalf("insert embedding: %v", err)
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE kb_collection SET embedding_fingerprint = ?, generation = generation + 1 WHERE id = 'vault'`, settings.Fingerprint); err != nil {
		t.Fatalf("update collection fp: %v", err)
	}

	memIdx, err := NewMemoryIndex(&MemoryIndexConfig{
		Reader:      vecSource,
		Loader:      vecSource,
		Fingerprint: settings.Fingerprint,
		Dimensions:  4,
		MaxMemory:   16 << 20,
	})
	if err != nil {
		t.Fatalf("NewMemoryIndex: %v", err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		memIdx.Run(runCtx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	if _, err := memIdx.Current(ctx, []string{"vault"}); err != nil {
		t.Fatalf("Current warm: %v", err)
	}
	if err := memIdx.Idle(ctx); err != nil {
		t.Fatalf("Idle: %v", err)
	}

	embedder := &countingEmbedder{vector: []float32{1, 0, 0, 0}}
	retriever, err := NewRetriever(index, &fakeSecrets{}, WithVectors(&VectorConfig{
		Index:    memIdx,
		Embedder: embedder,
		Settings: settings,
	}))
	if err != nil {
		t.Fatalf("NewRetriever: %v", err)
	}

	adapter := NewToolAdapter(retriever)
	res, err := adapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "kb_search",
		Arguments:      json.RawMessage(`{"query":"quasar","collection":"vault","label_prefix":"./1-Projects\\aura_100%/"}`),
		Knowledge:      []string{"vault", "other"},
		PrincipalClass: principal.ClassOwner,
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("filtered kb_search: %v", err)
	}
	var out SearchOutput
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Mode != ModeHybrid {
		t.Fatalf("mode = %q, want %q", out.Mode, ModeHybrid)
	}
	if len(out.Results) != 2 {
		t.Fatalf("results = %+v, want both chunks of the target source only", out.Results)
	}
	r0 := out.Results[0]
	if r0.Collection != "vault" || r0.Label != "1-projects/aura_100-/spec.md" || r0.Ordinal != 0 || r0.TotalChunks != 2 {
		t.Fatalf("result[0] = %+v, want collection=vault ordinal=0 total_chunks=2", r0)
	}
	r1 := out.Results[1]
	if r1.Collection != "vault" || r1.Label != "1-projects/aura_100-/spec.md" || r1.Ordinal != 1 || r1.TotalChunks != 2 {
		t.Fatalf("result[1] = %+v, want collection=vault ordinal=1 total_chunks=2", r1)
	}
	if !strings.Contains(string(res.Output), `"ordinal":0`) {
		t.Fatalf("expected explicit ordinal:0 in JSON: %s", res.Output)
	}

	beforeCalls := len(embedder.sent())
	noMatchRes, err := adapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "kb_search",
		Arguments:      json.RawMessage(`{"query":"quasar","collection":"vault","label_prefix":"nonexistent/"}`),
		Knowledge:      []string{"vault"},
		PrincipalClass: principal.ClassOwner,
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("no-match kb_search: %v", err)
	}
	var noMatchOut SearchOutput
	if err := json.Unmarshal(noMatchRes.Output, &noMatchOut); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(noMatchOut.Results) != 0 || noMatchOut.Mode != ModeLexical {
		t.Fatalf("no-match out = %+v, want 0 results and mode=lexical", noMatchOut)
	}
	if len(embedder.sent()) != beforeCalls {
		t.Fatalf("embedder was called when HasMatchingRows returned false (%d -> %d)", beforeCalls, len(embedder.sent()))
	}
}

func TestShapeReadMode1HasMoreIgnoresPrecedingTruncation(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("a", MaxReadBytes)
	hits := []Hit{
		{ChunkID: "c0", Collection: "guides", Label: "doc.md", Ordinal: 0, TotalChunks: 2, Content: big, Trusted: true},
		{ChunkID: "c1", Collection: "guides", Label: "doc.md", Ordinal: 1, TotalChunks: 2, Content: "final chunk", Trusted: true},
	}
	out := ShapeRead(hits, "c1")
	if !out.Truncated {
		t.Fatal("expected Truncated=true because preceding ordinal 0 was skipped")
	}
	if out.HasMore {
		t.Fatalf("expected HasMore=false when already at final chunk: %+v", out)
	}
	if out.Collection != "guides" || out.Label != "doc.md" || out.TotalChunks != 2 {
		t.Fatalf("metadata = %+v", out)
	}

	minimal := []Hit{
		{ChunkID: "m0", Collection: "guides", Label: "doc.md", Ordinal: 0, Content: "anchor", Trusted: true},
		{ChunkID: "m1", Collection: "guides", Label: "doc.md", Ordinal: 1, Content: big + big, Trusted: true},
	}
	outMin := ShapeRead(minimal, "m0")
	if !outMin.Truncated || !outMin.HasMore {
		t.Fatalf("minimal fixture with skipped forward neighbor = %+v, want Truncated && HasMore", outMin)
	}
}

func TestKBReadRangeModePaginationAmbiguityAndScopeIsolation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := newKBTestDB(t)
	store := mustNewSQLiteStore(t, db)
	index := mustNewSQLiteIndex(t, db)

	seed := func(collection, uri, label string, texts ...string) {
		t.Helper()
		write := kbWrite(collection, uri, "sha-"+uri, kbChunks(texts...))
		write.Label = label
		if _, err := store.ReplaceSource(ctx, write); err != nil {
			t.Fatalf("ReplaceSource(%s/%s): %v", collection, uri, err)
		}
	}

	var texts []string
	for i := range 12 {
		texts = append(texts, fmt.Sprintf("body %d", i))
	}
	seed("guides", "file:///spec.md", "docs/spec.md", texts...)

	for i := range 2 {
		seed("guides", fmt.Sprintf("file:///dup-%d.md", i), "dup.md", "dup")
		seed("secret", fmt.Sprintf("file:///sec-dup-%d.md", i), "dup.md", "secret dup")
	}

	retriever, err := NewRetriever(index, &fakeSecrets{})
	if err != nil {
		t.Fatalf("NewRetriever: %v", err)
	}
	adapter := NewReadToolAdapter(retriever)

	res, err := adapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "kb_read",
		Arguments:      json.RawMessage(`{"collection":"guides","label":"./docs\\spec.md","start_ordinal":0,"limit":5}`),
		Knowledge:      []string{"guides"},
		PrincipalClass: principal.ClassOwner,
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("range read page 1: %v", err)
	}
	var p1 ReadOutput
	if err := json.Unmarshal(res.Output, &p1); err != nil {
		t.Fatalf("unmarshal p1: %v", err)
	}
	if p1.Collection != "guides" || p1.Label != "docs/spec.md" || p1.TotalChunks != 12 || len(p1.Chunks) != 5 || !p1.HasMore {
		t.Fatalf("p1 = %+v", p1)
	}

	res2, err := adapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "kb_read",
		Arguments:      json.RawMessage(`{"collection":"guides","label":"docs/spec.md","start_ordinal":10,"limit":5}`),
		Knowledge:      []string{"guides"},
		PrincipalClass: principal.ClassOwner,
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("range read last page: %v", err)
	}
	var p2 ReadOutput
	if err := json.Unmarshal(res2.Output, &p2); err != nil {
		t.Fatalf("unmarshal p2: %v", err)
	}
	if len(p2.Chunks) != 2 || p2.HasMore || p2.Chunks[0].Ordinal != 10 || p2.Chunks[1].Ordinal != 11 {
		t.Fatalf("p2 = %+v", p2)
	}

	unattachedRes, err := adapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "kb_read",
		Arguments:      json.RawMessage(`{"collection":"secret","label":"dup.md"}`),
		Knowledge:      []string{"guides"},
		PrincipalClass: principal.ClassOwner,
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("unattached range read must not leak duplicate-label error: %v", err)
	}
	if string(unattachedRes.Output) != string(emptyKnowledgeRead) {
		t.Fatalf("unattached output = %s, want %s", unattachedRes.Output, emptyKnowledgeRead)
	}

	_, err = adapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "kb_read",
		Arguments:      json.RawMessage(`{"collection":"guides","label":"dup.md"}`),
		Knowledge:      []string{"guides"},
		PrincipalClass: principal.ClassOwner,
	}, approval.Constraints{})
	if !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
		t.Fatalf("attached duplicate label err = %v, want %s", err, toolbroker.ResultInvalidArgument)
	}

	panicRetriever, err := NewRetriever(panicIndex{}, &fakeSecrets{})
	if err != nil {
		t.Fatalf("NewRetriever panicIndex: %v", err)
	}
	panicAdapter := NewReadToolAdapter(panicRetriever)
	_, err = panicAdapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "kb_read",
		Arguments:      json.RawMessage(`{"collection":"guides","label":"docs/spec.md"}`),
		Knowledge:      []string{"guides"},
		PrincipalClass: principal.ClassOwner,
	}, approval.Constraints{})
	if !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
		t.Fatalf("non-FilteredIndex err = %v, want %s", err, toolbroker.ResultCapabilityUnavailable)
	}
}

func TestDirectAdaptersRejectInvalidAndNullArguments(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	retriever, err := NewRetriever(panicIndex{}, &fakeSecrets{})
	if err != nil {
		t.Fatalf("NewRetriever: %v", err)
	}
	searchAdapter := NewToolAdapter(retriever)
	for _, raw := range []string{
		`{"query":"x","collection":null}`,
		`{"query":"x","collection":"BAD_ID"}`,
		`{"query":"x","label_prefix":null}`,
		`{"query":"x","label_prefix":"./"}`,
		"{\"query\":\"x\",\"label_prefix\":\"a\u202eb\"}",
	} {
		_, callErr := searchAdapter(ctx, &toolbroker.ToolRequest{
			ToolName:       "kb_search",
			Arguments:      json.RawMessage(raw),
			Knowledge:      []string{"guides"},
			PrincipalClass: principal.ClassOwner,
		}, approval.Constraints{})
		if !fault.HasCode(callErr, toolbroker.ResultInvalidArgument) {
			t.Fatalf("searchAdapter(%s) = %v, want %s", raw, callErr, toolbroker.ResultInvalidArgument)
		}
	}

	readAdapter := NewReadToolAdapter(retriever)
	for _, raw := range []string{
		`{"chunk_id":"kbc_1","collection":"guides"}`,
		`{"chunk_id":"kbc_1","unknown_field":"x"}`,
		`{"collection":"guides","label":"doc.md","before":1}`,
		`{"collection":"guides","label":null}`,
	} {
		_, callErr := readAdapter(ctx, &toolbroker.ToolRequest{
			ToolName:       "kb_read",
			Arguments:      json.RawMessage(raw),
			Knowledge:      []string{"guides"},
			PrincipalClass: principal.ClassOwner,
		}, approval.Constraints{})
		if !fault.HasCode(callErr, toolbroker.ResultInvalidArgument) {
			t.Fatalf("readAdapter(%s) = %v, want %s", raw, callErr, toolbroker.ResultInvalidArgument)
		}
	}
}

type substringScreen string

func (s substringScreen) Contains(text string) bool {
	return strings.Contains(text, string(s))
}

func TestKBReadRangeModeTrustScreeningAndTruncation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := newKBTestDB(t)
	store := mustNewSQLiteStore(t, db)
	index := mustNewSQLiteIndex(t, db)

	large := strings.Repeat("z", MaxReadBytes/3)
	write := kbWrite("trusted-ops", "file:///ops.md", "sha-ops", kbChunks(
		"chunk 0 "+large,
		"chunk 1 contains VAULT_SECRET_TOKEN",
		"chunk 2 "+large,
		"chunk 3 "+large,
		"chunk 4 "+large,
	))
	write.Label = "ops.md"
	if _, err := store.ReplaceSource(ctx, write); err != nil {
		t.Fatalf("ReplaceSource: %v", err)
	}
	if _, err := store.TrustCollection(ctx, "trusted-ops", time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("TrustCollection: %v", err)
	}

	retriever, err := NewRetriever(index, &fakeSecrets{screen: substringScreen("VAULT_SECRET_TOKEN")})
	if err != nil {
		t.Fatalf("NewRetriever: %v", err)
	}
	adapter := NewReadToolAdapter(retriever)

	ownerRes, err := adapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "kb_read",
		Arguments:      json.RawMessage(`{"collection":"trusted-ops","label":"ops.md","start_ordinal":0,"limit":5}`),
		Knowledge:      []string{"trusted-ops"},
		PrincipalClass: principal.ClassOwner,
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("owner range read: %v", err)
	}
	var ownerOut ReadOutput
	if err := json.Unmarshal(ownerRes.Output, &ownerOut); err != nil {
		t.Fatalf("unmarshal ownerOut: %v", err)
	}
	if strings.Contains(string(ownerRes.Output), "VAULT_SECRET_TOKEN") {
		t.Fatalf("vault secret leaked in range read: %s", ownerRes.Output)
	}
	if !ownerOut.Truncated || !ownerOut.HasMore {
		t.Fatalf("ownerOut = %+v, want Truncated=true and HasMore=true", ownerOut)
	}
	if readOutputTaints(ownerRes.Output) {
		t.Fatal("trusted owner range read should not taint")
	}

	guestRes, err := adapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "kb_read",
		Arguments:      json.RawMessage(`{"collection":"trusted-ops","label":"ops.md","start_ordinal":0,"limit":2}`),
		Knowledge:      []string{"trusted-ops"},
		PrincipalClass: principal.ClassPublic,
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("public range read: %v", err)
	}
	var guestOut ReadOutput
	if err := json.Unmarshal(guestRes.Output, &guestOut); err != nil {
		t.Fatalf("unmarshal guestOut: %v", err)
	}
	if len(guestOut.Chunks) == 0 || guestOut.Chunks[0].Trusted {
		t.Fatalf("non-owner range read must clear Trusted: %+v", guestOut)
	}
	if !readOutputTaints(guestRes.Output) {
		t.Fatal("non-owner range read must taint")
	}
}

func TestKBReadMode1ExpandedWindowBoundedByMaxReadBytes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := newKBTestDB(t)
	store := mustNewSQLiteStore(t, db)
	index := mustNewSQLiteIndex(t, db)

	texts := make([]string, 25)
	for i := range texts {
		texts[i] = fmt.Sprintf("chunk-%02d %s", i, strings.Repeat("x", 3500))
	}
	write := kbWrite("guides", "file:///big.md", "sha-big", kbChunks(texts...))
	write.Label = "big.md"
	if _, err := store.ReplaceSource(ctx, write); err != nil {
		t.Fatalf("ReplaceSource: %v", err)
	}
	var anchorID string
	if err := db.QueryRowContext(ctx, `SELECT id FROM kb_chunk WHERE ordinal = 12`).Scan(&anchorID); err != nil {
		t.Fatalf("select anchor: %v", err)
	}

	retriever, err := NewRetriever(index, &fakeSecrets{})
	if err != nil {
		t.Fatalf("NewRetriever: %v", err)
	}
	adapter := NewReadToolAdapter(retriever)
	res, err := adapter(ctx, &toolbroker.ToolRequest{
		ToolName:       "kb_read",
		Arguments:      json.RawMessage(fmt.Sprintf(`{"chunk_id":%q,"before":10,"after":10}`, anchorID)),
		Knowledge:      []string{"guides"},
		PrincipalClass: principal.ClassOwner,
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("expanded window read: %v", err)
	}
	var out ReadOutput
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(out.Chunks) <= 5 || !out.Truncated || !out.HasMore || out.TotalChunks != 25 {
		t.Fatalf("expanded window out = len:%d truncated:%v has_more:%v total:%d", len(out.Chunks), out.Truncated, out.HasMore, out.TotalChunks)
	}
}

func TestKBStructuredOutlineHeadingFilter48KiBAndIngestedAt(t *testing.T) {
	t.Parallel()
	if MaxReadBytes != 48<<10 {
		t.Fatalf("MaxReadBytes = %d, want %d", MaxReadBytes, 48<<10)
	}
	if DefaultReadRangeLimit != 10 || MaxReadRangeLimit != 40 {
		t.Fatalf("range limits = (%d, %d), want (10, 40)", DefaultReadRangeLimit, MaxReadRangeLimit)
	}

	ctx := t.Context()
	db := newKBTestDB(t)
	store := mustNewSQLiteStore(t, db)
	index := mustNewSQLiteIndex(t, db)

	pinnedAt := time.Date(2026, 12, 21, 9, 30, 0, 0, time.UTC)
	pinnedRFC3339 := pinnedAt.Format(time.RFC3339Nano)

	bodies := make([]string, 0, 14)
	headings := make([]string, 0, 14)
	for i := range 14 {
		heading := fmt.Sprintf("Section %02d", i)
		body := fmt.Sprintf("section %02d body %s", i, strings.Repeat("m", 2000))
		if i == 11 {
			heading = "Architecture > Deployment Plan"
			body = "Deployment plan includes canary rollout verification."
		}
		if i == 12 {
			heading = "Architecture > Secret Heading VAULT_SECRET_TOKEN"
			body = "hidden section"
		}
		headings = append(headings, heading)
		bodies = append(bodies, body)
	}
	chunks := kbChunks(bodies...)
	for i := range chunks {
		chunks[i].Heading = headings[i]
	}
	write := kbWrite("guides", "file:///plan.md", "a", chunks)
	write.Label = "docs/plan.md"
	write.IngestedAt = pinnedAt
	if _, err := store.ReplaceSource(ctx, write); err != nil {
		t.Fatalf("ReplaceSource guides: %v", err)
	}

	trustedChunks := kbChunks("Trusted introduction", "Trusted runbook steps")
	trustedChunks[0].Heading = "Intro"
	trustedChunks[1].Heading = "Runbook"
	trustedWrite := kbWrite("trusted-guides", "file:///trusted.md", "b", trustedChunks)
	trustedWrite.Label = "trusted.md"
	trustedWrite.IngestedAt = pinnedAt
	if _, err := store.ReplaceSource(ctx, trustedWrite); err != nil {
		t.Fatalf("ReplaceSource trusted-guides: %v", err)
	}
	if _, err := store.TrustCollection(ctx, "trusted-guides", pinnedAt); err != nil {
		t.Fatalf("TrustCollection: %v", err)
	}

	retriever, err := NewRetriever(index, &fakeSecrets{screen: substringScreen("VAULT_SECRET_TOKEN")})
	if err != nil {
		t.Fatalf("NewRetriever: %v", err)
	}
	searchAdapter := NewToolAdapter(retriever)
	readAdapter := NewReadToolAdapter(retriever)
	readDef := ReadToolDefinition()

	t.Run("kb_search surfaces exact ingested_at", func(t *testing.T) {
		res, err := searchAdapter(ctx, &toolbroker.ToolRequest{
			ToolName:       "kb_search",
			Arguments:      json.RawMessage(`{"query":"canary rollout verification"}`),
			Knowledge:      []string{"guides"},
			PrincipalClass: principal.ClassOwner,
		}, approval.Constraints{})
		if err != nil {
			t.Fatalf("kb_search: %v", err)
		}
		var out SearchOutput
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("unmarshal search: %v", err)
		}
		if len(out.Results) == 0 {
			t.Fatalf("expected search hit, got %+v", out)
		}
		if out.Results[0].IngestedAt != pinnedRFC3339 {
			t.Fatalf("search ingested_at = %q, want %q", out.Results[0].IngestedAt, pinnedRFC3339)
		}
	})

	t.Run("kb_read 48KiB single read and ingested_at", func(t *testing.T) {
		res, err := readAdapter(ctx, &toolbroker.ToolRequest{
			ToolName:       "kb_read",
			Arguments:      json.RawMessage(`{"collection":"guides","label":"docs/plan.md","start_ordinal":0,"limit":12}`),
			Knowledge:      []string{"guides"},
			PrincipalClass: principal.ClassOwner,
		}, approval.Constraints{})
		if err != nil {
			t.Fatalf("kb_read range: %v", err)
		}
		var out ReadOutput
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("unmarshal range: %v", err)
		}
		if len(out.Chunks) != 12 || out.Truncated {
			t.Fatalf("48KiB single read = len:%d truncated:%v, want 12 chunks untruncated (>24KiB)", len(out.Chunks), out.Truncated)
		}
		if out.IngestedAt != pinnedRFC3339 {
			t.Fatalf("read ingested_at = %q, want %q", out.IngestedAt, pinnedRFC3339)
		}
	})

	t.Run("kb_read heading filter finds deep section case-insensitively", func(t *testing.T) {
		res, err := readAdapter(ctx, &toolbroker.ToolRequest{
			ToolName:       "kb_read",
			Arguments:      json.RawMessage(`{"collection":"guides","label":"docs/plan.md","heading":"deployment plan"}`),
			Knowledge:      []string{"guides"},
			PrincipalClass: principal.ClassOwner,
		}, approval.Constraints{})
		if err != nil {
			t.Fatalf("kb_read heading: %v", err)
		}
		var out ReadOutput
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("unmarshal heading read: %v", err)
		}
		if len(out.Chunks) != 1 || out.Chunks[0].Ordinal != 11 {
			t.Fatalf("heading filter chunks = %+v, want single chunk ordinal 11", out.Chunks)
		}
		if out.IngestedAt != pinnedRFC3339 {
			t.Fatalf("heading read ingested_at = %q, want %q", out.IngestedAt, pinnedRFC3339)
		}
	})

	t.Run("kb_read mode outline screens secrets surfaces ingested_at and preserves fail-closed taint", func(t *testing.T) {
		untrustedRes, err := readAdapter(ctx, &toolbroker.ToolRequest{
			ToolName:       "kb_read",
			Arguments:      json.RawMessage(`{"collection":"guides","label":"docs/plan.md","mode":"outline"}`),
			Knowledge:      []string{"guides"},
			PrincipalClass: principal.ClassOwner,
		}, approval.Constraints{})
		if err != nil {
			t.Fatalf("kb_read outline untrusted: %v", err)
		}
		if strings.Contains(string(untrustedRes.Output), "VAULT_SECRET_TOKEN") {
			t.Fatalf("secret heading leaked in outline: %s", untrustedRes.Output)
		}
		if !readDef.OutputTaint(untrustedRes.Output) {
			t.Fatalf("untrusted outline did not taint: %s", untrustedRes.Output)
		}
		var outlineOut OutlineOutput
		if err := json.Unmarshal(untrustedRes.Output, &outlineOut); err != nil {
			t.Fatalf("unmarshal outline: %v", err)
		}
		if outlineOut.Mode != ReadModeOutline || outlineOut.IngestedAt != pinnedRFC3339 || outlineOut.TotalChunks != 14 {
			t.Fatalf("outline metadata = %+v", outlineOut)
		}
		if len(outlineOut.Outline) != 13 {
			t.Fatalf("outline len = %d, want 13 (14 minus 1 secret heading)", len(outlineOut.Outline))
		}
		if outlineOut.Outline[11].Ordinal != 11 || outlineOut.Outline[11].Heading != "Architecture > Deployment Plan" || outlineOut.Outline[11].Bytes <= 0 {
			t.Fatalf("outline entry 11 = %+v", outlineOut.Outline[11])
		}

		trustedRes, err := readAdapter(ctx, &toolbroker.ToolRequest{
			ToolName:       "kb_read",
			Arguments:      json.RawMessage(`{"collection":"trusted-guides","label":"trusted.md","mode":"outline"}`),
			Knowledge:      []string{"trusted-guides"},
			PrincipalClass: principal.ClassOwner,
		}, approval.Constraints{})
		if err != nil {
			t.Fatalf("kb_read outline trusted: %v", err)
		}
		if readDef.OutputTaint(trustedRes.Output) {
			t.Fatalf("trusted owner outline unexpectedly tainted: %s", trustedRes.Output)
		}

		publicRes, err := readAdapter(ctx, &toolbroker.ToolRequest{
			ToolName:       "kb_read",
			Arguments:      json.RawMessage(`{"collection":"trusted-guides","label":"trusted.md","mode":"outline"}`),
			Knowledge:      []string{"trusted-guides"},
			PrincipalClass: principal.ClassPublic,
		}, approval.Constraints{})
		if err != nil {
			t.Fatalf("kb_read outline public: %v", err)
		}
		if !readDef.OutputTaint(publicRes.Output) {
			t.Fatalf("non-owner outline did not taint: %s", publicRes.Output)
		}
	})
}

func TestKBReadHeadingFilteredPaginationHasMoreAccuracy(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := newKBTestDB(t)
	store := mustNewSQLiteStore(t, db)
	index := mustNewSQLiteIndex(t, db)

	bodies := make([]string, 0, 10)
	headings := make([]string, 0, 10)
	for i := range 10 {
		heading := "Usage"
		if i >= 1 && i <= 3 {
			heading = "Install"
		}
		headings = append(headings, heading)
		bodies = append(bodies, fmt.Sprintf("section %s chunk %d", heading, i))
	}
	chunks := kbChunks(bodies...)
	for i := range chunks {
		chunks[i].Heading = headings[i]
	}
	write := kbWrite("guides", "file:///install.md", "sha-install", chunks)
	write.Label = "docs/install.md"
	if _, err := store.ReplaceSource(ctx, write); err != nil {
		t.Fatalf("ReplaceSource: %v", err)
	}

	retriever, err := NewRetriever(index, &fakeSecrets{})
	if err != nil {
		t.Fatalf("NewRetriever: %v", err)
	}
	adapter := NewReadToolAdapter(retriever)

	cases := []struct {
		name        string
		args        string
		wantCount   int
		wantHasMore bool
	}{
		{
			name:        "all matching chunks returned under limit has_more false despite trailing non-matching chunks",
			args:        `{"collection":"guides","label":"docs/install.md","heading":"Install","limit":10}`,
			wantCount:   3,
			wantHasMore: false,
		},
		{
			name:        "exact limit boundary with no extra matching chunk has_more false",
			args:        `{"collection":"guides","label":"docs/install.md","heading":"Install","limit":3}`,
			wantCount:   3,
			wantHasMore: false,
		},
		{
			name:        "partial page with remaining matching chunks has_more true",
			args:        `{"collection":"guides","label":"docs/install.md","heading":"Install","limit":2}`,
			wantCount:   2,
			wantHasMore: true,
		},
		{
			name:        "final page after start_ordinal advance has_more false",
			args:        `{"collection":"guides","label":"docs/install.md","heading":"Install","start_ordinal":3,"limit":2}`,
			wantCount:   1,
			wantHasMore: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, callErr := adapter(ctx, &toolbroker.ToolRequest{
				ToolName:       "kb_read",
				Arguments:      json.RawMessage(tc.args),
				Knowledge:      []string{"guides"},
				PrincipalClass: principal.ClassOwner,
			}, approval.Constraints{})
			if callErr != nil {
				t.Fatalf("kb_read(%s): %v", tc.args, callErr)
			}
			var out ReadOutput
			if uErr := json.Unmarshal(res.Output, &out); uErr != nil {
				t.Fatalf("unmarshal: %v", uErr)
			}
			if len(out.Chunks) != tc.wantCount || out.HasMore != tc.wantHasMore {
				t.Fatalf("got len=%d has_more=%v, want len=%d has_more=%v (out=%+v)", len(out.Chunks), out.HasMore, tc.wantCount, tc.wantHasMore, out)
			}
		})
	}
}
