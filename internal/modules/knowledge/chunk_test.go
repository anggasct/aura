package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSplitChunksSplitsOnHeadingsAndKeepsPreamble(t *testing.T) {
	text := "intro line\n\n# Refunds\nrefund body\n\n## Shipping times\nshipping body\n#nospace stays body\n"
	chunks, exceeded := SplitChunks("faq.md", text, 100)
	if exceeded {
		t.Fatal("unexpected cap")
	}
	want := []struct{ heading, content string }{
		{"", "intro line"},
		{"Refunds", "refund body"},
		{"Refunds > Shipping times", "shipping body\n#nospace stays body"},
	}
	if len(chunks) != len(want) {
		t.Fatalf("chunks = %+v, want %d", chunks, len(want))
	}
	for i, chunk := range chunks {
		if chunk.Ordinal != i || chunk.Heading != want[i].heading || chunk.Content != want[i].content {
			t.Errorf("chunk %d = %+v, want heading %q content %q", i, chunk, want[i].heading, want[i].content)
		}
	}
}

func TestSplitChunksIgnoresHeadingsInsideCodeFences(t *testing.T) {
	text := "# Real\nbefore\n```\n# not a heading\n```\nafter\n~~~\n## also not\n~~~\n"
	chunks, _ := SplitChunks("code.md", text, 100)
	if len(chunks) != 1 || chunks[0].Heading != "Real" || !strings.Contains(chunks[0].Content, "# not a heading") || !strings.Contains(chunks[0].Content, "## also not") {
		t.Fatalf("chunks = %+v, want a single Real chunk keeping fenced hashes", chunks)
	}
}

func TestSplitChunksHeadingIsSingleLineAndCapped(t *testing.T) {
	long := strings.Repeat("title ", 60)
	chunks, _ := SplitChunks("doc.md", "#   "+long+"  ##\nbody", 100)
	if len(chunks) != 1 {
		t.Fatalf("chunks = %+v", chunks)
	}
	heading := chunks[0].Heading
	if utf8.RuneCountInString(heading) > MaxHeadingRunes || strings.ContainsAny(heading, "\n\r") || strings.HasSuffix(heading, "#") {
		t.Fatalf("heading = %q, want one capped line without closing hashes", heading)
	}
}

func TestSplitChunksSkipsHeadingsWithoutBody(t *testing.T) {
	chunks, _ := SplitChunks("doc.md", "# One\n# Two\n\n# Three\ntext", 100)
	if len(chunks) != 1 || chunks[0].Heading != "Three" {
		t.Fatalf("chunks = %+v, want only the section with a body", chunks)
	}
}

func TestSplitChunksBoundsSizeAndOverlapsOnRuneBoundaries(t *testing.T) {
	cases := []struct {
		name string
		unit string
	}{
		{"ascii words", "lorem ipsum dolor "},
		{"multibyte without spaces", runeText(0x65E5, 0x672C, 0x8A9E, 0x3067, 0x3059)},
		{"four byte runes", runeText(0x1F600, 0x1F601, 0x1F602)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text := strings.Repeat(tc.unit, 4000)
			chunks, exceeded := SplitChunks("doc.md", text, 1000)
			if exceeded || len(chunks) < 3 {
				t.Fatalf("chunks = %d exceeded = %v, want several", len(chunks), exceeded)
			}
			for i, chunk := range chunks {
				if !utf8.ValidString(chunk.Content) {
					t.Fatalf("chunk %d is not valid UTF-8", i)
				}
				if count := utf8.RuneCountInString(chunk.Content); count > MaxChunkRunes || count == 0 {
					t.Fatalf("chunk %d has %d runes", i, count)
				}
				if i == 0 {
					continue
				}
				previous := []rune(chunks[i-1].Content)
				head := string([]rune(chunk.Content)[:ChunkOverlapRunes/2])
				tail := string(previous[max(len(previous)-ChunkOverlapRunes-chunkBreakWindow, 0):])
				if !strings.Contains(tail, strings.TrimSpace(head)) {
					t.Fatalf("chunk %d does not overlap the end of chunk %d", i, i-1)
				}
			}
		})
	}
}

func TestSplitChunksStopsAtTheLimit(t *testing.T) {
	var builder strings.Builder
	for range 50 {
		builder.WriteString("# Heading\nbody text\n")
	}
	chunks, exceeded := SplitChunks("doc.md", builder.String(), 10)
	if !exceeded || len(chunks) != 10 {
		t.Fatalf("chunks = %d exceeded = %v, want 10 and exceeded", len(chunks), exceeded)
	}
	chunks, exceeded = SplitChunks("doc.md", builder.String(), 50)
	if exceeded || len(chunks) != 50 {
		t.Fatalf("chunks = %d exceeded = %v, want exactly the limit to fit", len(chunks), exceeded)
	}
}

func TestSplitChunksDigestCoversHeadingAndContent(t *testing.T) {
	first, _ := SplitChunks("a.md", "# A\nsame body", 10)
	again, _ := SplitChunks("a.md", "# A\nsame body", 10)
	otherHeading, _ := SplitChunks("a.md", "# B\nsame body", 10)
	otherLabel, _ := SplitChunks("b.md", "# A\nsame body", 10)
	if first[0].SHA256 != again[0].SHA256 {
		t.Error("digest is not deterministic")
	}
	if first[0].SHA256 == otherHeading[0].SHA256 {
		t.Error("digest ignores the heading")
	}
	if first[0].SHA256 == otherLabel[0].SHA256 {
		t.Error("digest ignores the label")
	}
	if len(first[0].SHA256) != 64 {
		t.Errorf("digest length = %d, want 64", len(first[0].SHA256))
	}
}

func TestSplitChunksEmptyTextHasNoChunks(t *testing.T) {
	for _, text := range []string{"", "\n\n  \n", "# only heading"} {
		if chunks, exceeded := SplitChunks("doc.md", text, 10); len(chunks) != 0 || exceeded {
			t.Errorf("SplitChunks(%q) = %+v, %v; want nothing", text, chunks, exceeded)
		}
	}
}

func TestSplitChunksBuildsHierarchicalHeadingsAndPreservesBlocks(t *testing.T) {
	t.Run("hierarchical headings pop cleanly across siblings and ancestors", func(t *testing.T) {
		doc := strings.Join([]string{
			"# SOP Server",
			"overview text",
			"## Deploy",
			"deploy intro",
			"### Rollback",
			"rollback steps",
			"## Monitoring",
			"monitoring steps",
			"# Incident",
			"### Triage",
			"triage steps",
		}, "\n")
		chunks, exceeded := SplitChunks("sop.md", doc, 100)
		if exceeded {
			t.Fatal("unexpected chunk limit exceeded")
		}
		want := []string{
			"SOP Server",
			"SOP Server > Deploy",
			"SOP Server > Deploy > Rollback",
			"SOP Server > Monitoring",
			"Incident > Triage",
		}
		if len(chunks) != len(want) {
			t.Fatalf("got %d chunks (%+v), want %d", len(chunks), chunks, len(want))
		}
		for i, wantHeading := range want {
			if chunks[i].Heading != wantHeading {
				t.Errorf("chunk %d heading = %q, want %q", i, chunks[i].Heading, wantHeading)
			}
		}
	})

	t.Run("breadcrumb truncates deterministically from oldest ancestor before innermost heading", func(t *testing.T) {
		if MaxHeadingRunes != 200 {
			t.Fatalf("MaxHeadingRunes = %d, want 200", MaxHeadingRunes)
		}
		outer := strings.Repeat("a", 100)
		middle := strings.Repeat("b", 90)
		inner := strings.Repeat("c", 80)
		doc := fmt.Sprintf("# %s\n## %s\n### %s\nbody text", outer, middle, inner)
		chunks, _ := SplitChunks("deep.md", doc, 10)
		want := middle + " > " + inner
		if len(chunks) != 1 || chunks[0].Heading != want {
			t.Fatalf("heading = %q (len %d), want %q", chunks[0].Heading, utf8.RuneCountInString(chunks[0].Heading), want)
		}

		hugeInner := strings.Repeat("z", 240)
		doc2 := fmt.Sprintf("# Top\n## %s\nbody text", hugeInner)
		chunks2, _ := SplitChunks("huge.md", doc2, 10)
		if len(chunks2) != 1 || chunks2[0].Heading != strings.Repeat("z", MaxHeadingRunes) {
			t.Fatalf("innermost-truncated heading = %q (len %d), want %d z's", chunks2[0].Heading, utf8.RuneCountInString(chunks2[0].Heading), MaxHeadingRunes)
		}
	})

	t.Run("CommonMark closing fence matching and atomic code block preservation", func(t *testing.T) {
		prose := strings.Repeat("word ", 290)
		codeBlock := "````go\n" +
			"```python\n" +
			"# not a heading inside 4-backtick fence\n" +
			"~~~\n" +
			"fmt.Println(\"hello\")\n" +
			"````"
		doc := "# Guide\n" + prose + "\n\n" + codeBlock + "\n\ntrailing note"
		chunks, exceeded := SplitChunks("guide.md", doc, 20)
		if exceeded || len(chunks) != 2 {
			t.Fatalf("got %d chunks (exceeded=%v), want 2 so the code block stays intact", len(chunks), exceeded)
		}
		if !strings.Contains(chunks[1].Content, codeBlock) {
			t.Fatalf("code block was split across chunks: %+v", chunks)
		}
		if chunks[1].Heading != "Guide" {
			t.Fatalf("heading inside fence altered breadcrumb: %q", chunks[1].Heading)
		}
	})

	t.Run("oversized fenced code block splits cleanly closing and reopening fence with info string", func(t *testing.T) {
		var code strings.Builder
		code.WriteString("# Code\n```go\n")
		for i := range 90 {
			fmt.Fprintf(&code, "line_%03d := %q\n", i, strings.Repeat("x", 30))
		}
		code.WriteString("```\n")
		chunks, exceeded := SplitChunks("code.md", code.String(), 50)
		if exceeded || len(chunks) < 3 {
			t.Fatalf("got %d chunks (exceeded=%v), want >= 3", len(chunks), exceeded)
		}
		for i, c := range chunks {
			if utf8.RuneCountInString(c.Content) > MaxChunkRunes {
				t.Fatalf("chunk %d exceeds MaxChunkRunes: %d", i, utf8.RuneCountInString(c.Content))
			}
			if !strings.HasPrefix(c.Content, "```go\n") || !strings.HasSuffix(c.Content, "\n```") {
				t.Fatalf("chunk %d missing reopened fence header or closing fence:\n%s", i, c.Content)
			}
		}
		if strings.Contains(chunks[1].Content, "line_000") {
			t.Fatalf("unexpected prose overlap across code continuation boundary")
		}

		longLineDoc := "# HugeLine\n```txt\n" + strings.Repeat("日本語", 700) + "\n```"
		longChunks, _ := SplitChunks("huge.md", longLineDoc, 50)
		if len(longChunks) < 2 {
			t.Fatalf("oversized single code line produced %d chunks, want >= 2", len(longChunks))
		}
		for i, c := range longChunks {
			if !utf8.ValidString(c.Content) || utf8.RuneCountInString(c.Content) > MaxChunkRunes {
				t.Fatalf("chunk %d invalid UTF-8 or oversized (%d runes)", i, utf8.RuneCountInString(c.Content))
			}
			if !strings.HasPrefix(c.Content, "```txt\n") || !strings.HasSuffix(c.Content, "\n```") {
				t.Fatalf("chunk %d lost fence framing", i)
			}
		}
	})

	t.Run("Markdown table stays intact when small and repeats header plus separator when oversized", func(t *testing.T) {
		header := "| Service | Owner | Escalation |"
		sep := "| :--- | :---: | ---: |"
		smallTable := header + "\n" + sep + "\n| api | alice | oncall-a |\n| db | bob | oncall-b |"
		docSmall := "# Services\n" + strings.Repeat("intro ", 245) + "\n\n" + smallTable
		smallChunks, _ := SplitChunks("services.md", docSmall, 20)
		if len(smallChunks) != 2 || smallChunks[1].Content != smallTable {
			t.Fatalf("small table was not kept intact: %+v", smallChunks)
		}

		var big strings.Builder
		big.WriteString("# Inventory\n" + header + "\n" + sep + "\n")
		for i := range 70 {
			fmt.Fprintf(&big, "| service-%03d | team-%03d | %s |\n", i, i, strings.Repeat("details", 4))
		}
		bigChunks, exceeded := SplitChunks("inventory.md", big.String(), 50)
		if exceeded || len(bigChunks) < 3 {
			t.Fatalf("got %d table chunks (exceeded=%v), want >= 3", len(bigChunks), exceeded)
		}
		wantPrefix := header + "\n" + sep + "\n"
		for i, c := range bigChunks {
			if utf8.RuneCountInString(c.Content) > MaxChunkRunes {
				t.Fatalf("table chunk %d exceeds MaxChunkRunes: %d", i, utf8.RuneCountInString(c.Content))
			}
			if !strings.HasPrefix(c.Content, wantPrefix) {
				t.Fatalf("table chunk %d missing repeated header+separator:\n%s", i, c.Content)
			}
		}
	})

	t.Run("v1 to current refresh invalidates top-level and heading-less chunks and re-embeds with label", func(t *testing.T) {
		if IngestVersion != 4 {
			t.Fatalf("IngestVersion = %d, want 4", IngestVersion)
		}
		ctx := t.Context()
		db, store := newEmbeddingStore(t)
		uri := "/docs/runbook.md"
		label := "runbook.md"
		content := "plain top-level body without nested headings"
		bodySum := sha256.Sum256([]byte(content))
		contentSHA := hex.EncodeToString(bodySum[:])
		v1Sum := sha256.Sum256([]byte("\x00" + content))
		v1Digest := hex.EncodeToString(v1Sum[:])

		_, err := store.ReplaceSource(ctx, &SourceWrite{
			Collection:    "ops",
			Kind:          SourceKindFile,
			URI:           uri,
			Label:         label,
			ContentSHA256: contentSHA,
			IngestVersion: 1,
			IngestedAt:    time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
			Chunks:        []Chunk{{Ordinal: 0, Heading: "", Content: content, SHA256: v1Digest}},
			CollectionCap: MaxChunksPerCollection,
			TotalCap:      MaxChunksTotal,
		})
		if err != nil {
			t.Fatalf("seed v1 source: %v", err)
		}
		if _, err := store.TrustCollection(ctx, "ops", time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)); err != nil {
			t.Fatalf("TrustCollection: %v", err)
		}
		if err := store.StartEmbedding(ctx, "ops", testFingerprint); err != nil {
			t.Fatalf("StartEmbedding: %v", err)
		}
		v1Pending := pendingChunks(t, store, "ops", testFingerprint)
		if len(v1Pending) != 1 || v1Pending[0].Label != label {
			t.Fatalf("v1 pending = %+v, want 1 chunk with label %q", v1Pending, label)
		}
		if _, err := store.CommitVectors(ctx, "ops", testFingerprint, vectorWrites(v1Pending, 3)); err != nil {
			t.Fatalf("CommitVectors v1: %v", err)
		}

		embedder := &fakeEmbedder{}
		svc, err := NewService(&Deps{
			Store:     store,
			Secrets:   &fakeSecrets{},
			Reducer:   func(context.Context, []byte, int64) (string, bool, error) { return "", false, nil },
			HTTP:      &fakeDoer{},
			Actions:   &recordedActions{},
			Vectors:   store,
			Embedder:  embedder,
			Embedding: &EmbeddingSettings{Fingerprint: testFingerprint, Destination: "api.example.com:443", Model: "m", Dimensions: 3, BatchSize: 10},
			Now:       func() time.Time { return time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC) },
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		prepared, err := svc.PrepareStream(ctx, "ops", &Stream{
			URI:       uri,
			Name:      label,
			MediaType: "text/markdown",
			Size:      int64(len(content)),
			Reader:    strings.NewReader(content),
		})
		if err != nil {
			t.Fatalf("PrepareStream: %v", err)
		}
		written, err := svc.Write(ctx, ActionRefresh, prepared)
		if err != nil {
			t.Fatalf("Write refresh: %v", err)
		}
		if written.Status != StatusReplaced || written.ChunksRemoved != 1 || written.ChunksAdded != 1 || written.ChunksKept != 0 {
			t.Fatalf("v1->v2 refresh WriteResult = %+v, want replaced with 1 removed and 1 added", written)
		}
		stateBeforeEmbed, err := store.EmbeddingState(ctx, "ops", testFingerprint)
		if err != nil {
			t.Fatalf("EmbeddingState: %v", err)
		}
		wantPendingChars := int64(len(label) + len(content))
		if stateBeforeEmbed.Covered != 0 || stateBeforeEmbed.PendingCharacters != wantPendingChars {
			t.Fatalf("EmbeddingState after v1->v2 refresh = %+v, want covered=0 pendingChars=%d", stateBeforeEmbed, wantPendingChars)
		}
		outcome, err := svc.EmbedAfterWrite(ctx, "ops")
		if err != nil {
			t.Fatalf("EmbedAfterWrite: %v", err)
		}
		if outcome.State != EmbedOutcomeEmbedded || outcome.Sent != 1 {
			t.Fatalf("EmbedAfterWrite = %+v, want embedded 1 chunk", outcome)
		}
		if len(embedder.calls) != 1 || len(embedder.calls[0]) != 1 || embedder.calls[0][0] != label+"\n"+content {
			t.Fatalf("embedder received %v, want [[%q]]", embedder.calls, label+"\n"+content)
		}
		rec, found, err := store.GetSource(ctx, "ops", uri)
		if err != nil || !found || !rec.Vouched() || rec.IngestVersion != IngestVersion {
			t.Fatalf("source after refresh = %+v (found=%v, err=%v), want vouched with ingest_version=%d", rec, found, err, IngestVersion)
		}
		var storedDigest string
		if err := db.QueryRowContext(ctx, `SELECT content_sha256 FROM kb_chunk WHERE source_id = ?`, rec.ID).Scan(&storedDigest); err != nil {
			t.Fatalf("read chunk digest: %v", err)
		}
		if storedDigest == v1Digest {
			t.Fatal("stored chunk digest still equals v1 digest")
		}
	})
}

func TestSplitChunksBreaksAtSentenceBoundaries(t *testing.T) {
	t.Run("long prose without newlines breaks at period, question, exclamation, and quoted terminators", func(t *testing.T) {
		terminators := []struct {
			name   string
			ending string
		}{
			{"period", "Final sentence ends cleanly here."},
			{"question", "Should the chunk end right here?"},
			{"exclamation", "Always break after this sentence!"},
			{"closing quote", `He said "keep this sentence intact."`},
			{"closing paren", "Check the note (already verified!)"},
			{"closing bracket", "Review the entry [confirmed?]"},
		}
		for _, tc := range terminators {
			t.Run(tc.name, func(t *testing.T) {
				lead := strings.Repeat("alpha beta gamma delta ", 58)
				tail := " " + strings.Repeat("continuation words without sentence end ", 12)
				doc := lead + tc.ending + tail
				chunks, exceeded := SplitChunks("prose.md", doc, 10)
				if exceeded || len(chunks) < 2 {
					t.Fatalf("chunks = %d exceeded = %v, want >= 2", len(chunks), exceeded)
				}
				if !strings.HasSuffix(chunks[0].Content, tc.ending) {
					t.Fatalf("chunk 0 ended with %q, want suffix %q", chunks[0].Content[max(len(chunks[0].Content)-60, 0):], tc.ending)
				}
				if utf8.RuneCountInString(chunks[0].Content) > MaxChunkRunes {
					t.Fatalf("chunk 0 has %d runes, want <= %d", utf8.RuneCountInString(chunks[0].Content), MaxChunkRunes)
				}
			})
		}
	})

	t.Run("does not split inside decimals, filenames, or URLs", func(t *testing.T) {
		lead := strings.Repeat("alpha beta gamma delta ", 58)
		sentenceEnd := "Previous sentence finishes cleanly."
		tricky := " Check version 3.14 inside aura.yaml and fetch https://example.com/a.b before retrying " + strings.Repeat("trailing words ", 25)
		doc := lead + sentenceEnd + tricky
		chunks, exceeded := SplitChunks("tech.md", doc, 10)
		if exceeded || len(chunks) < 2 {
			t.Fatalf("chunks = %d exceeded = %v, want >= 2", len(chunks), exceeded)
		}
		if !strings.HasSuffix(chunks[0].Content, sentenceEnd) {
			t.Fatalf("chunk 0 ended with %q, want clean break at %q", chunks[0].Content[max(len(chunks[0].Content)-80, 0):], sentenceEnd)
		}

		noSentenceLead := strings.Repeat("word ", 270)
		noSentenceDoc := noSentenceLead + "value 3.14 config aura.yaml link https://example.com/a.b " + strings.Repeat("after ", 40)
		noSentenceChunks, exceeded := SplitChunks("tokens.md", noSentenceDoc, 10)
		if exceeded || len(noSentenceChunks) < 2 {
			t.Fatalf("noSentenceChunks = %d exceeded = %v, want >= 2", len(noSentenceChunks), exceeded)
		}
		for _, badSuffix := range []string{"3.", "aura.", "example.", "a."} {
			if strings.HasSuffix(noSentenceChunks[0].Content, badSuffix) {
				t.Fatalf("chunk 0 split inside dotted token, ended with %q", badSuffix)
			}
		}
		joined := noSentenceChunks[0].Content + " " + noSentenceChunks[1].Content
		for _, token := range []string{"3.14", "aura.yaml", "https://example.com/a.b"} {
			if !strings.Contains(joined, token) {
				t.Errorf("token %q lost across chunks", token)
			}
		}
	})

	t.Run("paragraph and line breaks take priority over sentence boundaries", func(t *testing.T) {
		lead := strings.Repeat("word ", 255)
		doc := lead + "Paragraph one ends.\n\nParagraph two starts. Another sentence.\nLine two. " + strings.Repeat("tail ", 60)
		chunks, _ := SplitChunks("prio.md", doc, 10)
		if len(chunks) < 2 {
			t.Fatalf("chunks = %d, want >= 2", len(chunks))
		}
		if !strings.HasSuffix(chunks[0].Content, "Paragraph one ends.") {
			t.Fatalf("paragraph break did not win, ended with %q", chunks[0].Content[max(len(chunks[0].Content)-60, 0):])
		}

		lineDoc := lead + "Line one ends.\nLine two has sentence. " + strings.Repeat("tail ", 60)
		lineChunks, _ := SplitChunks("line.md", lineDoc, 10)
		if len(lineChunks) < 2 {
			t.Fatalf("lineChunks = %d, want >= 2", len(lineChunks))
		}
		if !strings.HasSuffix(lineChunks[0].Content, "Line one ends.") {
			t.Fatalf("line break did not win, ended with %q", lineChunks[0].Content[max(len(lineChunks[0].Content)-60, 0):])
		}
	})
}

func TestSplitChunksOverlapNeverStartsMidWord(t *testing.T) {
	t.Run("reproduces mid-word overlap cut on bayar and snaps to clean word start", func(t *testing.T) {
		afterBayar := " buat kebenaran skemanya serta anggap aja badge trust dan tip untuk semua peserta aktif di forum komunitas yang menjaga kualitas prosesnya tetap."
		lead := strings.Repeat("kata ", 265)
		doc := lead + "orang mau bayar" + afterBayar + " " + strings.Repeat("lanjutan ", 80) + "selesai."

		firstEnd := breakPoint([]rune(doc), 0, MaxChunkRunes)
		rawTarget := firstEnd - ChunkOverlapRunes
		bayarIdx := strings.Index(doc, "bayar")
		if rawTarget != bayarIdx+1 {
			t.Fatalf("fixture setup placed raw overlap target at %d, want %d ('a' in 'bayar')", rawTarget, bayarIdx+1)
		}

		chunks, exceeded := SplitChunks("notes.md", doc, 20)
		if exceeded || len(chunks) < 2 {
			t.Fatalf("chunks = %d exceeded = %v, want >= 2", len(chunks), exceeded)
		}
		if strings.HasPrefix(chunks[1].Content, "ayar") {
			t.Fatalf("chunk 1 started mid-word: %q", chunks[1].Content[:min(len(chunks[1].Content), 40)])
		}
		if !strings.HasPrefix(chunks[1].Content, "buat kebenaran skemanya") {
			t.Fatalf("chunk 1 = %q, want prefix %q", chunks[1].Content[:min(len(chunks[1].Content), 60)], "buat kebenaran skemanya")
		}
	})

	t.Run("snaps mid-word overlap forward to sentence start when sentence boundary lies in overlap window", func(t *testing.T) {
		afterBayar := " cepat. Kalimat baru dimulai di sini dengan penjelasan yang cukup panjang agar tetap tersisa sebelum akhir potongan pertama dokumen penting saja."
		lead := strings.Repeat("kata ", 265)
		doc := lead + "orang mau bayar" + afterBayar + " " + strings.Repeat("lanjutan ", 80) + "selesai."

		firstEnd := breakPoint([]rune(doc), 0, MaxChunkRunes)
		rawTarget := firstEnd - ChunkOverlapRunes
		bayarIdx := strings.Index(doc, "bayar")
		if rawTarget != bayarIdx+1 {
			t.Fatalf("fixture setup placed raw overlap target at %d, want %d ('a' in 'bayar')", rawTarget, bayarIdx+1)
		}

		chunks, exceeded := SplitChunks("sentence-overlap.md", doc, 20)
		if exceeded || len(chunks) < 2 {
			t.Fatalf("chunks = %d exceeded = %v, want >= 2", len(chunks), exceeded)
		}
		if !strings.HasPrefix(chunks[1].Content, "Kalimat baru dimulai di sini") {
			t.Fatalf("chunk 1 = %q, want sentence-aligned start", chunks[1].Content[:min(len(chunks[1].Content), 60)])
		}
	})

	t.Run("every overlapping chunk across multi-chunk prose begins on a word boundary", func(t *testing.T) {
		var sb strings.Builder
		for i := range 90 {
			fmt.Fprintf(&sb, "Sentence number %03d describes reliability checks for service_%03d cleanly. ", i, i)
		}
		doc := strings.TrimSpace(sb.String())
		chunks, exceeded := SplitChunks("multi.md", doc, 50)
		if exceeded || len(chunks) < 4 {
			t.Fatalf("chunks = %d exceeded = %v, want >= 4", len(chunks), exceeded)
		}
		runes := []rune(doc)
		for i, c := range chunks {
			if count := utf8.RuneCountInString(c.Content); count == 0 || count > MaxChunkRunes {
				t.Fatalf("chunk %d rune count = %d, want 1..%d", i, count, MaxChunkRunes)
			}
			if i == 0 {
				continue
			}
			firstWord := strings.Fields(c.Content)[0]
			idx := strings.Index(doc, c.Content[:min(len(c.Content), 32)])
			if idx < 0 {
				t.Fatalf("chunk %d prefix not found in source: %q", i, c.Content[:min(len(c.Content), 32)])
			}
			runeIdx := utf8.RuneCountInString(doc[:idx])
			if runeIdx > 0 && runes[runeIdx-1] != ' ' && runes[runeIdx-1] != '\n' && runes[runeIdx-1] != '\t' {
				t.Fatalf("chunk %d started mid-word with %q (preceded by %q)", i, firstWord, string(runes[runeIdx-1]))
			}
		}
	})

	t.Run("single unbroken token spanning overlap window falls back cleanly without losing progress", func(t *testing.T) {
		lead := strings.Repeat("word ", 240)
		longToken := strings.Repeat("z", ChunkOverlapRunes+80)
		tail := strings.Repeat(" after", 80)
		doc := lead + longToken + tail
		chunks, exceeded := SplitChunks("long-token.md", doc, 20)
		if exceeded || len(chunks) < 2 {
			t.Fatalf("chunks = %d exceeded = %v, want >= 2", len(chunks), exceeded)
		}
		for i, c := range chunks {
			if count := utf8.RuneCountInString(c.Content); count == 0 || count > MaxChunkRunes {
				t.Fatalf("chunk %d rune count = %d, want 1..%d", i, count, MaxChunkRunes)
			}
		}
		if !strings.HasPrefix(chunks[1].Content, "after") {
			t.Fatalf("chunk 1 = %q, want clean start after unbroken overlap token", chunks[1].Content[:min(len(chunks[1].Content), 30)])
		}
	})

	t.Run("pathological non-space ASCII, multibyte UTF-8, and emoji terminate within bounds", func(t *testing.T) {
		inputs := map[string]string{
			"ascii 5000":     strings.Repeat("x", 5000),
			"multibyte 5100": strings.Repeat("日本語", 1700),
			"emoji 5000":     strings.Repeat("\U0001F600", 5000),
		}
		for name, doc := range inputs {
			t.Run(name, func(t *testing.T) {
				chunks, exceeded := SplitChunks("pathological.md", doc, 50)
				if exceeded || len(chunks) < 3 {
					t.Fatalf("chunks = %d exceeded = %v, want >= 3", len(chunks), exceeded)
				}
				totalRunes := 0
				for i, c := range chunks {
					if !utf8.ValidString(c.Content) {
						t.Fatalf("chunk %d invalid UTF-8", i)
					}
					count := utf8.RuneCountInString(c.Content)
					if count == 0 || count > MaxChunkRunes {
						t.Fatalf("chunk %d rune count = %d, want 1..%d", i, count, MaxChunkRunes)
					}
					totalRunes += count
				}
				if totalRunes != utf8.RuneCountInString(doc) {
					t.Fatalf("total runes = %d, want %d", totalRunes, utf8.RuneCountInString(doc))
				}
			})
		}
	})
}

func TestSplitChunksDigestVersionIsV4(t *testing.T) {
	if chunkDigestVersion != "v4" {
		t.Fatalf("chunkDigestVersion = %q, want %q", chunkDigestVersion, "v4")
	}
	label := "guide.md"
	heading := "Overview"
	body := "Sentence one. Sentence two."
	chunks, exceeded := SplitChunks(label, "# "+heading+"\n"+body, 10)
	if exceeded || len(chunks) != 1 {
		t.Fatalf("chunks = %+v exceeded = %v", chunks, exceeded)
	}
	wantSum := sha256.Sum256([]byte("v4\x00" + label + "\x00" + heading + "\x00" + body))
	wantHex := hex.EncodeToString(wantSum[:])
	if chunks[0].SHA256 != wantHex {
		t.Fatalf("digest = %q, want %q", chunks[0].SHA256, wantHex)
	}
	v3Sum := sha256.Sum256([]byte("v3\x00" + label + "\x00" + heading + "\x00" + body))
	if chunks[0].SHA256 == hex.EncodeToString(v3Sum[:]) {
		t.Fatal("v4 digest matched v3 digest")
	}
	again, _ := SplitChunks(label, "# "+heading+"\n"+body, 10)
	if again[0].SHA256 != chunks[0].SHA256 {
		t.Fatal("digest is not deterministic")
	}
	otherBody, _ := SplitChunks(label, "# "+heading+"\n"+body+" Extra.", 10)
	if otherBody[0].SHA256 == chunks[0].SHA256 {
		t.Fatal("digest did not change when content changed")
	}
}

func TestSplitChunksOverlapSnapsToCleanBoundariesAndTrimsArtifacts(t *testing.T) {
	t.Run("multi-sentence prose overlap starts at sentence boundary not mid-sentence", func(t *testing.T) {
		var sb strings.Builder
		for i := 1; i <= 40; i++ {
			fmt.Fprintf(&sb, "Policy sentence %02d defines a distinct operational rule clearly. ", i)
		}
		chunks, exceeded := SplitChunks("policy.md", strings.TrimSpace(sb.String()), 20)
		if exceeded || len(chunks) < 2 {
			t.Fatalf("chunks = %d exceeded = %v, want >= 2", len(chunks), exceeded)
		}
		for i := 1; i < len(chunks); i++ {
			if !strings.HasPrefix(chunks[i].Content, "Policy sentence ") {
				t.Errorf("chunk %d started mid-sentence: %q", i, chunks[i].Content[:min(40, len(chunks[i].Content))])
			}
		}
	})

	t.Run("snapOverlapStart preserves clean target boundary and prefers paragraph then line then sentence", func(t *testing.T) {
		clean := []rune("First sentence. Second sentence. Third sentence.")
		target := len([]rune("First sentence. "))
		if got := snapOverlapStart(clean, 0, target, len(clean)); got != target {
			t.Errorf("clean target = %d, want %d", got, target)
		}

		para := []rune("word1 word2 word3\n\nNext paragraph here.")
		paraTarget := len([]rune("word1 "))
		wantPara := len([]rune("word1 word2 word3\n\n"))
		if got := snapOverlapStart(para, 0, paraTarget, len(para)); got != wantPara {
			t.Errorf("paragraph snap = %d (%q), want %d (%q)", got, string(para[got:]), wantPara, string(para[wantPara:]))
		}

		bullet := []rune("word1 word2 word3\n- bullet item here.")
		bulletTarget := len([]rune("word1 "))
		wantBullet := len([]rune("word1 word2 word3\n"))
		if got := snapOverlapStart(bullet, 0, bulletTarget, len(bullet)); got != wantBullet {
			t.Errorf("bullet snap = %d (%q), want %d (%q)", got, string(bullet[got:]), wantBullet, string(bullet[wantBullet:]))
		}
	})

	t.Run("trims clipped leading delimiter and bare heading artifacts while preserving hashtags", func(t *testing.T) {
		cases := []struct {
			in   string
			want string
		}{
			{in: "---\nActual content.", want: "Actual content."},
			{in: "  ***  \n___\n===\nReal body.", want: "Real body."},
			{in: "## \n###\t\nKept line.", want: "Kept line."},
			{in: "#hashtag stays intact.", want: "#hashtag stays intact."},
			{in: "---\n### ", want: ""},
		}
		for _, tc := range cases {
			got := strings.TrimSpace(trimOverlapLeadingArtifacts(tc.in))
			if got != tc.want {
				t.Errorf("trimOverlapLeadingArtifacts(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})

	t.Run("truncateRunes snaps to word boundary", func(t *testing.T) {
		got := truncateRunes("Alpha beta gamma delta epsilon zeta", 20)
		if got != "Alpha beta gamma" {
			t.Errorf("truncateRunes = %q, want %q", got, "Alpha beta gamma")
		}
		exact := truncateRunes("Alpha beta gamma", 10)
		if exact != "Alpha beta" {
			t.Errorf("truncateRunes exact space = %q, want %q", exact, "Alpha beta")
		}
	})
}

func TestRefreshFromV3RechunksUnchangedProseSource(t *testing.T) {
	ctx := t.Context()
	db, store := newEmbeddingStore(t)
	uri := "/docs/policy-v3.md"
	label := "policy-v3.md"
	var prose strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&prose, "Policy sentence %02d explains an important operational rule clearly. ", i)
	}
	content := "# Policy\n" + strings.TrimSpace(prose.String())
	bodySum := sha256.Sum256([]byte(content))
	contentSHA := hex.EncodeToString(bodySum[:])
	staleChunk := content[:800]
	v3Sum := sha256.Sum256([]byte("v3\x00" + label + "\x00Policy\x00" + staleChunk))
	v3Digest := hex.EncodeToString(v3Sum[:])

	_, err := store.ReplaceSource(ctx, &SourceWrite{
		Collection:    "ops",
		Kind:          SourceKindFile,
		URI:           uri,
		Label:         label,
		ContentSHA256: contentSHA,
		IngestVersion: 3,
		IngestedAt:    time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC),
		Chunks:        []Chunk{{Ordinal: 0, Heading: "Policy", Content: staleChunk, SHA256: v3Digest}},
		CollectionCap: MaxChunksPerCollection,
		TotalCap:      MaxChunksTotal,
	})
	if err != nil {
		t.Fatalf("seed v3 source: %v", err)
	}

	svc, err := NewService(&Deps{
		Store:   store,
		Secrets: &fakeSecrets{},
		Reducer: func(context.Context, []byte, int64) (string, bool, error) { return "", false, nil },
		HTTP:    &fakeDoer{},
		Actions: &recordedActions{},
		Now:     func() time.Time { return time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	prepared, err := svc.PrepareStream(ctx, "ops", &Stream{
		URI:       uri,
		Name:      label,
		MediaType: "text/markdown",
		Size:      int64(len(content)),
		Reader:    strings.NewReader(content),
	})
	if err != nil {
		t.Fatalf("PrepareStream: %v", err)
	}
	written, err := svc.Write(ctx, ActionRefresh, prepared)
	if err != nil {
		t.Fatalf("Write refresh: %v", err)
	}
	if written.Status != StatusReplaced || written.ChunksRemoved != 1 || written.ChunksAdded < 2 || written.ChunksKept != 0 {
		t.Fatalf("v3->v4 refresh WriteResult = %+v, want replaced with 1 removed and >=2 added", written)
	}
	rec, found, err := store.GetSource(ctx, "ops", uri)
	if err != nil || !found || rec.IngestVersion != IngestVersion {
		t.Fatalf("source after refresh = %+v (found=%v, err=%v), want ingest_version=%d", rec, found, err, IngestVersion)
	}
	rows, err := db.QueryContext(ctx, `SELECT content, content_sha256 FROM kb_chunk WHERE source_id = ? ORDER BY ordinal`, rec.ID)
	if err != nil {
		t.Fatalf("query chunks: %v", err)
	}
	defer func() { _ = rows.Close() }()
	count := 0
	for rows.Next() {
		var body, digest string
		if err := rows.Scan(&body, &digest); err != nil {
			t.Fatalf("scan chunk: %v", err)
		}
		if digest == v3Digest {
			t.Fatalf("chunk %d still carries v3 digest", count)
		}
		if !strings.HasPrefix(body, "Policy sentence ") {
			t.Errorf("chunk %d started mid-sentence: %q", count, body[:min(30, len(body))])
		}
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}
	if count < 2 {
		t.Fatalf("stored chunks = %d, want >= 2", count)
	}
}

func TestRefreshFromV2RechunksUnchangedProseSource(t *testing.T) {
	ctx := t.Context()
	db, store := newEmbeddingStore(t)
	uri := "/docs/guide.md"
	label := "guide.md"
	var prose strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&prose, "Sentence number %02d explains an important operational policy clearly. ", i)
	}
	content := "# Guide\n" + strings.TrimSpace(prose.String())
	bodySum := sha256.Sum256([]byte(content))
	contentSHA := hex.EncodeToString(bodySum[:])
	staleChunk := content[:800]
	v2Sum := sha256.Sum256([]byte("v2\x00" + label + "\x00Guide\x00" + staleChunk))
	v2Digest := hex.EncodeToString(v2Sum[:])

	_, err := store.ReplaceSource(ctx, &SourceWrite{
		Collection:    "ops",
		Kind:          SourceKindFile,
		URI:           uri,
		Label:         label,
		ContentSHA256: contentSHA,
		IngestVersion: 2,
		IngestedAt:    time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC),
		Chunks:        []Chunk{{Ordinal: 0, Heading: "Guide", Content: staleChunk, SHA256: v2Digest}},
		CollectionCap: MaxChunksPerCollection,
		TotalCap:      MaxChunksTotal,
	})
	if err != nil {
		t.Fatalf("seed v2 source: %v", err)
	}

	svc, err := NewService(&Deps{
		Store:   store,
		Secrets: &fakeSecrets{},
		Reducer: func(context.Context, []byte, int64) (string, bool, error) { return "", false, nil },
		HTTP:    &fakeDoer{},
		Actions: &recordedActions{},
		Now:     func() time.Time { return time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	prepared, err := svc.PrepareStream(ctx, "ops", &Stream{
		URI:       uri,
		Name:      label,
		MediaType: "text/markdown",
		Size:      int64(len(content)),
		Reader:    strings.NewReader(content),
	})
	if err != nil {
		t.Fatalf("PrepareStream: %v", err)
	}
	written, err := svc.Write(ctx, ActionRefresh, prepared)
	if err != nil {
		t.Fatalf("Write refresh: %v", err)
	}
	if written.Status != StatusReplaced || written.ChunksRemoved != 1 || written.ChunksAdded < 2 || written.ChunksKept != 0 {
		t.Fatalf("v2->v3 refresh WriteResult = %+v, want replaced with 1 removed and >=2 added", written)
	}
	rec, found, err := store.GetSource(ctx, "ops", uri)
	if err != nil || !found || rec.IngestVersion != IngestVersion {
		t.Fatalf("source after refresh = %+v (found=%v, err=%v), want ingest_version=%d", rec, found, err, IngestVersion)
	}
	rows, err := db.QueryContext(ctx, `SELECT content, content_sha256 FROM kb_chunk WHERE source_id = ? ORDER BY ordinal`, rec.ID)
	if err != nil {
		t.Fatalf("query chunks: %v", err)
	}
	defer func() { _ = rows.Close() }()
	count := 0
	for rows.Next() {
		var body, digest string
		if err := rows.Scan(&body, &digest); err != nil {
			t.Fatalf("scan chunk: %v", err)
		}
		if digest == v2Digest {
			t.Fatalf("chunk %d still carries v2 digest", count)
		}
		if !strings.HasSuffix(body, ".") {
			t.Errorf("chunk %d does not end on a sentence boundary: %q", count, body[max(0, len(body)-30):])
		}
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}
	if count < 2 {
		t.Fatalf("stored chunks = %d, want >= 2", count)
	}
}
