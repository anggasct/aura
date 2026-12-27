package knowledge

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"testing"
)

type noopSecretScreen struct{}

func (noopSecretScreen) Contains(string) bool { return false }

type noopSecretSource struct{}

func (noopSecretSource) Snapshot(context.Context) (SecretScreen, error) {
	return noopSecretScreen{}, nil
}

func encodeTestVector(vals ...float32) []byte {
	buf := make([]byte, len(vals)*4)
	for i, v := range vals {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return buf
}

func TestCloneCollectionSourcesCopiesChunksAndEmbeddingsWithoutRecomputing(t *testing.T) {
	db := newKBTestDB(t)
	store := mustNewSQLiteStore(t, db)
	idx := mustNewSQLiteIndex(t, db)
	ctx := t.Context()

	write1 := kbWrite("shop-docs", "file:///hours.md", "a", kbChunks("Shop hours are Monday to Friday 9am to 5pm."))
	write1.Label = "hours.md"
	if _, err := store.ReplaceSource(ctx, write1); err != nil {
		t.Fatalf("ReplaceSource hours: %v", err)
	}
	write2 := kbWrite("shop-docs", "file:///returns.md", "b", kbChunks("Returns are accepted within 30 days with a receipt."))
	write2.Label = "returns.md"
	if _, err := store.ReplaceSource(ctx, write2); err != nil {
		t.Fatalf("ReplaceSource returns: %v", err)
	}

	var hoursRowID int64
	var hoursSHA string
	if err := db.QueryRowContext(ctx, `
		SELECT c.rowid, c.content_sha256
		FROM kb_chunk c JOIN kb_source s ON s.id = c.source_id
		WHERE s.collection = 'shop-docs' AND s.uri = 'file:///hours.md' LIMIT 1`).Scan(&hoursRowID, &hoursSHA); err != nil {
		t.Fatalf("lookup hours chunk: %v", err)
	}
	vecBytes := encodeTestVector(0.25, 0.75, 0.5, 0.1)
	if _, err := db.ExecContext(ctx, `UPDATE kb_collection SET embedding_fingerprint = 'test-embed-v1' WHERE id = 'shop-docs'`); err != nil {
		t.Fatalf("set fingerprint: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO kb_embedding (chunk_rowid, fingerprint, content_sha256, vector)
		VALUES (?, 'test-embed-v1', ?, ?)`, hoursRowID, hoursSHA, vecBytes); err != nil {
		t.Fatalf("insert embedding: %v", err)
	}

	out1, err := store.CloneCollectionSources(ctx, "bot-shop-v1", "", []CloneSourceSpec{
		{Collection: "shop-docs", URI: "file:///hours.md"},
		{Collection: "shop-docs", URI: "file:///returns.md"},
	}, kbTestTime)
	if err != nil {
		t.Fatalf("CloneCollectionSources v1: %v", err)
	}
	if out1.CopiedSources != 2 || out1.CopiedChunks != 2 || out1.CopiedEmbeddings != 1 {
		t.Fatalf("v1 outcome = %+v, want 2 sources, 2 chunks, 1 embedding", out1)
	}

	write2Updated := kbWrite("shop-docs", "file:///returns.md", "c", kbChunks("Returns are accepted within 60 days with a receipt."))
	write2Updated.Label = "returns.md"
	if _, err := store.ReplaceSource(ctx, write2Updated); err != nil {
		t.Fatalf("ReplaceSource updated returns: %v", err)
	}

	out2, err := store.CloneCollectionSources(ctx, "bot-shop-v2", "bot-shop-v1", []CloneSourceSpec{
		{Collection: "shop-docs", URI: "file:///hours.md"},
		{Collection: "shop-docs", URI: "file:///returns.md"},
	}, kbTestTime.Add(1))
	if err != nil {
		t.Fatalf("CloneCollectionSources v2: %v", err)
	}
	if out2.CopiedSources != 2 || out2.CopiedEmbeddings != 1 {
		t.Fatalf("v2 outcome = %+v, want 2 sources and 1 unchanged embedding copied", out2)
	}

	v1Hits, err := idx.Search(ctx, []string{"bot-shop-v1"}, []string{"returns"}, 5)
	if err != nil {
		t.Fatalf("search v1: %v", err)
	}
	if len(v1Hits) != 1 || v1Hits[0].URI != "file:///returns.md" || v1Hits[0].Content != "Returns are accepted within 30 days with a receipt." {
		t.Fatalf("v1 hits = %+v, want frozen 30-day policy", v1Hits)
	}

	v2Hits, err := idx.Search(ctx, []string{"bot-shop-v2"}, []string{"returns"}, 5)
	if err != nil {
		t.Fatalf("search v2: %v", err)
	}
	if len(v2Hits) != 1 || v2Hits[0].Content != "Returns are accepted within 60 days with a receipt." {
		t.Fatalf("v2 hits = %+v, want 60-day policy", v2Hits)
	}

	var v2EmbCount int
	if err := db.QueryRowContext(ctx, `
		SELECT count(*) FROM kb_embedding e
		JOIN kb_chunk c ON c.rowid = e.chunk_rowid
		JOIN kb_source s ON s.id = c.source_id
		WHERE s.collection = 'bot-shop-v2' AND s.uri = 'file:///hours.md'`).Scan(&v2EmbCount); err != nil {
		t.Fatalf("count v2 embeddings: %v", err)
	}
	if v2EmbCount != 1 {
		t.Fatalf("v2 hours embedding count = %d, want 1", v2EmbCount)
	}
	kbCheckClean(t, store)
}

func TestDeleteSourceAcrossCollectionsAndDocumentExclusion(t *testing.T) {
	db := newKBTestDB(t)
	store := mustNewSQLiteStore(t, db)
	idx := mustNewSQLiteIndex(t, db)
	ctx := t.Context()

	if _, err := store.UpsertInlineTextDocument(ctx, "bot-shop-v1", "file:///secret-promo.md", "secret-promo.md", "Hidden seasonal discount code ALPHA99.", kbTestTime); err != nil {
		t.Fatalf("upsert v1 promo: %v", err)
	}
	if _, err := store.UpsertInlineTextDocument(ctx, "bot-shop-v1", "file:///hours.md", "hours.md", "Open 9am to 5pm daily.", kbTestTime); err != nil {
		t.Fatalf("upsert v1 hours: %v", err)
	}
	if _, err := store.UpsertInlineTextDocument(ctx, "bot-shop-v2", "file:///secret-promo.md", "secret-promo.md", "Hidden seasonal discount code ALPHA99.", kbTestTime); err != nil {
		t.Fatalf("upsert v2 promo: %v", err)
	}

	excluded := false
	retriever, err := NewRetriever(idx, noopSecretSource{}, WithDocumentExclusion(func(_ context.Context, collection, uri, label string) (bool, error) {
		if excluded && (uri == "file:///secret-promo.md" || label == "secret-promo.md") {
			return true, nil
		}
		return false, nil
	}))
	if err != nil {
		t.Fatalf("NewRetriever: %v", err)
	}

	excluded = true
	res, err := retriever.Search(ctx, &SearchRequest{Scope: []string{"bot-shop-v1"}, Query: "ALPHA99", Depth: 5})
	if err != nil {
		t.Fatalf("Search with exclusion: %v", err)
	}
	if len(res.Hits) != 0 {
		t.Fatalf("excluded document returned hits: %+v", res.Hits)
	}

	deleted, err := store.DeleteSourceAcrossCollections(ctx, []string{"bot-shop-v1", "bot-shop-v2"}, "file:///secret-promo.md", "secret-promo.md")
	if err != nil {
		t.Fatalf("DeleteSourceAcrossCollections: %v", err)
	}
	if deleted != 2 {
		t.Fatalf("deleted = %d, want 2", deleted)
	}

	excluded = false
	resAfter, err := retriever.Search(ctx, &SearchRequest{Scope: []string{"bot-shop-v1", "bot-shop-v2"}, Query: "ALPHA99", Depth: 5})
	if err != nil {
		t.Fatalf("Search after delete: %v", err)
	}
	if len(resAfter.Hits) != 0 {
		t.Fatalf("deleted document still searchable: %+v", resAfter.Hits)
	}

	hoursRes, err := retriever.Search(ctx, &SearchRequest{Scope: []string{"bot-shop-v1"}, Query: "9am", Depth: 5})
	if err != nil {
		t.Fatalf("Search hours: %v", err)
	}
	if len(hoursRes.Hits) != 1 {
		t.Fatalf("hours hits = %d, want 1", len(hoursRes.Hits))
	}

	dropped, err := store.DropVersionCollection(ctx, "bot-shop-v2")
	if err != nil {
		t.Fatalf("DropVersionCollection: %v", err)
	}
	if dropped != 0 {
		t.Fatalf("dropped sources = %d, want 0", dropped)
	}
	kbCheckClean(t, store)
}

func TestReadCollectionPassagesPageAndReadSourcePassages(t *testing.T) {
	db := newKBTestDB(t)
	store := mustNewSQLiteStore(t, db)
	ctx := t.Context()

	for i := range 12 {
		uri := fmt.Sprintf("file:///doc-%02d.md", i)
		w := kbWrite("shop-docs", uri, fmt.Sprintf("sha-%02d", i), kbChunks("alpha chunk", "beta chunk"))
		w.Label = fmt.Sprintf("doc-%02d.md", i)
		if _, err := store.ReplaceSource(ctx, w); err != nil {
			t.Fatalf("ReplaceSource %s: %v", uri, err)
		}
	}

	var all []Passage
	afterURI := ""
	afterOrdinal := -1
	for {
		page, err := store.ReadCollectionPassagesPage(ctx, "shop-docs", afterURI, afterOrdinal, 5)
		if err != nil {
			t.Fatalf("ReadCollectionPassagesPage: %v", err)
		}
		if len(page) == 0 {
			break
		}
		all = append(all, page...)
		last := page[len(page)-1]
		afterURI = last.URI
		afterOrdinal = last.Ordinal
	}
	if len(all) != 24 {
		t.Fatalf("paginated passage count = %d, want 24", len(all))
	}

	filtered, err := store.ReadSourcePassages(ctx, "shop-docs", "file:///doc-07.md")
	if err != nil {
		t.Fatalf("ReadSourcePassages: %v", err)
	}
	if len(filtered) != 2 || !strings.Contains(filtered[0].Content, "alpha") || !strings.Contains(filtered[1].Content, "beta") {
		t.Fatalf("ReadSourcePassages = %+v", filtered)
	}
}
