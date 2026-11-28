package knowledge_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/knowledge/knowledgetest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
)

type recordingHTTP struct {
	mu       sync.Mutex
	requests []*http.Request
	respond  func(req *http.Request) (*http.Response, error)
}

func (r *recordingHTTP) Do(req *http.Request) (*http.Response, error) {
	r.mu.Lock()
	cloned := req.Clone(req.Context())
	r.requests = append(r.requests, cloned)
	fn := r.respond
	r.mu.Unlock()
	return fn(req)
}

func (r *recordingHTTP) lastRequest() *http.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.requests) == 0 {
		return nil
	}
	return r.requests[len(r.requests)-1]
}

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func TestLoadURLSupportsBoundedGzipAndConditional304Refresh(t *testing.T) {
	ctx := t.Context()
	db := operationtest.OpenDatabase(t, knowledge.Schema())
	store, err := knowledge.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	provider := &knowledgetest.Provider{}
	ledger := &knowledgetest.Ledger{}
	client := &recordingHTTP{}
	svc, err := knowledge.NewService(&knowledge.Deps{
		Store:     store,
		Secrets:   knowledgetest.Vault{},
		Reducer:   func(_ context.Context, src []byte, _ int64) (string, bool, error) { return string(src), false, nil },
		HTTP:      client,
		Actions:   ledger,
		Vectors:   store,
		Embedder:  provider,
		Embedding: knowledgetest.Settings(),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ops, err := knowledge.NewOperations(&knowledge.OperationDeps{Service: svc})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{knowledge.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
	})

	const docURL = "https://docs.example.test/guide.md"
	const docBody = "# Guide\nBounded gzip and conditional refresh work cleanly.\n"

	t.Run("accepts gzip responses and persists sanitized validators", func(t *testing.T) {
		gzBody := gzipBytes(t, []byte(docBody))
		client.respond = func(req *http.Request) (*http.Response, error) {
			h := http.Header{}
			h.Set("Content-Type", "text/markdown; charset=utf-8")
			h.Set("Content-Encoding", "gzip")
			h.Set("ETag", `"v1-abc"`)
			h.Set("Last-Modified", "Wed, 21 Oct 2026 07:28:00 GMT")
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        h,
				ContentLength: int64(len(gzBody)),
				Body:          io.NopCloser(bytes.NewReader(gzBody)),
				Request:       req,
			}, nil
		}
		prepared, err := svc.PrepareURL(ctx, "support", docURL)
		if err != nil {
			t.Fatalf("PrepareURL gzip: %v", err)
		}
		if got := client.lastRequest().Header.Get("Accept-Encoding"); got != "gzip" {
			t.Fatalf("Accept-Encoding = %q, want gzip", got)
		}
		res, err := svc.Write(ctx, knowledge.ActionAdd, prepared)
		if err != nil {
			t.Fatalf("Write: %v", err)
		}
		if res.Status != knowledge.StatusAdded {
			t.Fatalf("status = %q, want added", res.Status)
		}
		rec, found, err := store.GetSource(ctx, "support", docURL)
		if err != nil || !found {
			t.Fatalf("GetSource = %v, %v", found, err)
		}
		if rec.HTTPEtag != `"v1-abc"` || rec.HTTPLastModified != "Wed, 21 Oct 2026 07:28:00 GMT" {
			t.Fatalf("validators = (%q, %q)", rec.HTTPEtag, rec.HTTPLastModified)
		}
	})

	t.Run("discards header-injection validators with CR or LF", func(t *testing.T) {
		const evilURL = "https://docs.example.test/evil-etag.txt"
		client.respond = func(req *http.Request) (*http.Response, error) {
			h := http.Header{}
			h.Set("Content-Type", "text/plain")
			h["Etag"] = []string{"\"bad\r\nX-Injected: yes\""}
			h["Last-Modified"] = []string{"Mon\nInjected"}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     h,
				Body:       io.NopCloser(strings.NewReader("clean text body")),
				Request:    req,
			}, nil
		}
		prepared, err := svc.PrepareURL(ctx, "support", evilURL)
		if err != nil {
			t.Fatalf("PrepareURL: %v", err)
		}
		if _, err := svc.Write(ctx, knowledge.ActionAdd, prepared); err != nil {
			t.Fatalf("Write: %v", err)
		}
		rec, found, err := store.GetSource(ctx, "support", evilURL)
		if err != nil || !found {
			t.Fatalf("GetSource: %v, %v", found, err)
		}
		if rec.HTTPEtag != "" || rec.HTTPLastModified != "" {
			t.Fatalf("expected invalid CR/LF validators discarded, got (%q, %q)", rec.HTTPEtag, rec.HTTPLastModified)
		}
	})

	t.Run("rejects gzip expanded bomb wire overflow and multi-encoding", func(t *testing.T) {
		expandedBomb := gzipBytes(t, bytes.Repeat([]byte("A"), knowledge.MaxSourceBytes+4096))
		client.respond = func(req *http.Request) (*http.Response, error) {
			h := http.Header{}
			h.Set("Content-Type", "text/plain")
			h.Set("Content-Encoding", "gzip")
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        h,
				ContentLength: int64(len(expandedBomb)),
				Body:          io.NopCloser(bytes.NewReader(expandedBomb)),
				Request:       req,
			}, nil
		}
		if _, err := svc.PrepareURL(ctx, "support", "https://docs.example.test/bomb.txt"); !fault.HasCode(err, knowledge.ErrorCodeSourceTooLarge) {
			t.Fatalf("expanded gzip bomb = %v, want %s", err, knowledge.ErrorCodeSourceTooLarge)
		}

		var wireOverflowBuf bytes.Buffer
		gw, err := gzip.NewWriterLevel(&wireOverflowBuf, gzip.NoCompression)
		if err != nil {
			t.Fatalf("gzip NewWriterLevel: %v", err)
		}
		if _, err := gw.Write(bytes.Repeat([]byte("a"), knowledge.MaxSourceBytes)); err != nil {
			t.Fatalf("gzip write: %v", err)
		}
		if err := gw.Close(); err != nil {
			t.Fatalf("gzip close: %v", err)
		}
		wireOverflow := wireOverflowBuf.Bytes()
		if len(wireOverflow) <= knowledge.MaxSourceBytes {
			t.Fatalf("wireOverflow length = %d, want > %d", len(wireOverflow), knowledge.MaxSourceBytes)
		}
		client.respond = func(req *http.Request) (*http.Response, error) {
			h := http.Header{}
			h.Set("Content-Type", "text/plain")
			h.Set("Content-Encoding", "gzip")
			return &http.Response{
				StatusCode:    http.StatusOK,
				Header:        h,
				ContentLength: -1,
				Body:          io.NopCloser(bytes.NewReader(wireOverflow)),
				Request:       req,
			}, nil
		}
		if _, err := svc.PrepareURL(ctx, "support", "https://docs.example.test/wire.txt"); !fault.HasCode(err, knowledge.ErrorCodeSourceTooLarge) {
			t.Fatalf("wire overflow gzip = %v, want %s", err, knowledge.ErrorCodeSourceTooLarge)
		}

		for _, enc := range [][]string{{"gzip, gzip"}, {"gzip", "gzip"}, {"br"}, {"deflate"}} {
			client.respond = func(req *http.Request) (*http.Response, error) {
				h := http.Header{}
				h.Set("Content-Type", "text/plain")
				h["Content-Encoding"] = enc
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     h,
					Body:       io.NopCloser(strings.NewReader("x")),
					Request:    req,
				}, nil
			}
			if _, err := svc.PrepareURL(ctx, "support", "https://docs.example.test/enc.txt"); !fault.HasCode(err, knowledge.ErrorCodeSourceUnsupported) {
				t.Fatalf("encoding %v = %v, want %s", enc, err, knowledge.ErrorCodeSourceUnsupported)
			}
		}

		client.respond = func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusNotModified, Header: http.Header{}, Body: http.NoBody, Request: req}, nil
		}
		if _, err := svc.PrepareURL(ctx, "support", "https://docs.example.test/uncond-304.txt"); !fault.HasCode(err, knowledge.ErrorCodeFetchFailed) {
			t.Fatalf("unconditioned 304 = %v, want %s", err, knowledge.ErrorCodeFetchFailed)
		}
	})

	t.Run("kb.refresh sends conditional headers and 304 preserves vouching generation and skips embedding", func(t *testing.T) {
		if _, err := svc.Trust(ctx, "support"); err != nil {
			t.Fatalf("Trust: %v", err)
		}
		if _, err := svc.Embed(ctx, "support"); err != nil {
			t.Fatalf("Embed: %v", err)
		}
		embedBefore := provider.Sent()
		summaryBefore, _, err := store.GetCollection(ctx, "support")
		if err != nil {
			t.Fatalf("GetCollection: %v", err)
		}
		srcBefore, _, err := store.GetSource(ctx, "support", docURL)
		if err != nil {
			t.Fatalf("GetSource: %v", err)
		}
		if !srcBefore.Vouched() {
			t.Fatal("expected source vouched before refresh")
		}

		client.respond = func(req *http.Request) (*http.Response, error) {
			h := http.Header{}
			h.Set("ETag", `"v1-refreshed"`)
			return &http.Response{StatusCode: http.StatusNotModified, Header: h, Body: http.NoBody, Request: req}, nil
		}

		res, err := rig.Registry.Invoke(ctx, "kb.refresh", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Direct: true},
			Input:  json.RawMessage(`{"collection":"support","source":"` + docURL + `"}`),
		})
		if err != nil {
			t.Fatalf("kb.refresh 304: %v", err)
		}
		if !strings.Contains(string(res.Data), `"status":"unchanged"`) {
			t.Fatalf("refresh 304 output = %s, want unchanged", res.Data)
		}
		req := client.lastRequest()
		if req.Header.Get("If-None-Match") != `"v1-abc"` || req.Header.Get("If-Modified-Since") != "Wed, 21 Oct 2026 07:28:00 GMT" {
			t.Fatalf("conditional headers = (%q, %q)", req.Header.Get("If-None-Match"), req.Header.Get("If-Modified-Since"))
		}
		if provider.Sent() != embedBefore {
			t.Errorf("304 refresh triggered embedding: sent %d vs %d", provider.Sent(), embedBefore)
		}
		summaryAfter, _, err := store.GetCollection(ctx, "support")
		if err != nil {
			t.Fatalf("GetCollection after: %v", err)
		}
		if summaryAfter.Generation != summaryBefore.Generation {
			t.Errorf("generation changed on 304: %d vs %d", summaryAfter.Generation, summaryBefore.Generation)
		}
		srcAfter, _, err := store.GetSource(ctx, "support", docURL)
		if err != nil {
			t.Fatalf("GetSource after: %v", err)
		}
		if srcAfter.ContentSHA256 != srcBefore.ContentSHA256 || !srcAfter.Vouched() || srcAfter.Chunks != srcBefore.Chunks {
			t.Errorf("source modified on 304: before=%+v after=%+v", srcBefore, srcAfter)
		}
		if srcAfter.HTTPEtag != `"v1-refreshed"` || srcAfter.HTTPLastModified != "Wed, 21 Oct 2026 07:28:00 GMT" {
			t.Errorf("validators after 304 = (%q, %q), want updated etag and preserved last-modified", srcAfter.HTTPEtag, srcAfter.HTTPLastModified)
		}
	})

	t.Run("older ingest_version omits conditional headers and re-chunks cleanly", func(t *testing.T) {
		if _, err := db.ExecContext(ctx, `UPDATE kb_source SET ingest_version = 1 WHERE collection = ? AND uri = ?`, "support", docURL); err != nil {
			t.Fatalf("downgrade ingest_version: %v", err)
		}
		client.respond = func(req *http.Request) (*http.Response, error) {
			h := http.Header{}
			h.Set("Content-Type", "text/markdown")
			h.Set("ETag", `"v2-rechunked"`)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     h,
				Body:       io.NopCloser(strings.NewReader(docBody)),
				Request:    req,
			}, nil
		}
		if _, err := rig.Registry.Invoke(ctx, "kb.refresh", &operation.Call{
			Caller: operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: operationtest.OwnerID, Direct: true},
			Input:  json.RawMessage(`{"collection":"support","source":"` + docURL + `"}`),
		}); err != nil {
			t.Fatalf("kb.refresh old ingest_version: %v", err)
		}
		req := client.lastRequest()
		if req.Header.Get("If-None-Match") != "" || req.Header.Get("If-Modified-Since") != "" {
			t.Fatalf("older ingest_version sent conditional headers: (%q, %q)", req.Header.Get("If-None-Match"), req.Header.Get("If-Modified-Since"))
		}
		srcAfter, _, err := store.GetSource(ctx, "support", docURL)
		if err != nil {
			t.Fatalf("GetSource: %v", err)
		}
		if srcAfter.IngestVersion != knowledge.IngestVersion {
			t.Errorf("ingest_version = %d, want %d", srcAfter.IngestVersion, knowledge.IngestVersion)
		}
	})
}
