package rerank

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
)

type recordedRequest struct {
	header http.Header
	body   map[string]any
	path   string
}

func rerankServer(t *testing.T, respond func(w http.ResponseWriter, r *http.Request)) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		respond(w, r)
	}))
	t.Cleanup(server.Close)
	return server, &calls
}

func respondJSON(body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}
}

type loopbackResolver struct{}

func (loopbackResolver) LookupIP(context.Context, string) ([]net.IP, error) {
	return []net.IP{net.ParseIP("127.0.0.1")}, nil
}

type privateResolver struct{}

func (privateResolver) LookupIP(context.Context, string) ([]net.IP, error) {
	return []net.IP{net.ParseIP("10.0.0.8")}, nil
}

func TestRerankClientValidatesRequestsResponsesAndEgress(t *testing.T) {
	t.Run("api styles request and response shapes with deterministic sorting", func(t *testing.T) {
		tests := map[string]struct {
			style    string
			model    string
			topN     int
			response string
			wantBody map[string]any
			wantRes  []Result
		}{
			"cohere default style": {
				style:    "",
				model:    "rerank-v3.5",
				topN:     3,
				response: `{"results":[{"index":2,"relevance_score":0.8},{"index":0,"relevance_score":0.8},{"index":1,"relevance_score":0.95}]}`,
				wantBody: map[string]any{
					"model":     "rerank-v3.5",
					"query":     "refund policy",
					"documents": []any{"doc0", "doc1", "doc2"},
					"top_n":     float64(3),
				},
				wantRes: []Result{
					{Index: 1, Score: 0.95},
					{Index: 0, Score: 0.8},
					{Index: 2, Score: 0.8},
				},
			},
			"voyage": {
				style:    APIStyleVoyage,
				model:    "rerank-2",
				topN:     2,
				response: `{"data":[{"index":1,"relevance_score":0.42},{"index":2,"relevance_score":0.91},{"index":0,"relevance_score":0.91}]}`,
				wantBody: map[string]any{
					"model":            "rerank-2",
					"query":            "refund policy",
					"documents":        []any{"doc0", "doc1", "doc2"},
					"top_k":            float64(2),
					"return_documents": false,
				},
				wantRes: []Result{
					{Index: 0, Score: 0.91},
					{Index: 2, Score: 0.91},
				},
			},
			"tei omits model and slices topN client-side": {
				style:    APIStyleTEI,
				model:    "",
				topN:     2,
				response: `[{"index":2,"score":0.5},{"index":0,"score":0.9},{"index":1,"score":0.9}]`,
				wantBody: map[string]any{
					"query": "refund policy",
					"texts": []any{"doc0", "doc1", "doc2"},
				},
				wantRes: []Result{
					{Index: 0, Score: 0.9},
					{Index: 1, Score: 0.9},
				},
			},
		}
		for name, tc := range tests {
			t.Run(name, func(t *testing.T) {
				var seen recordedRequest
				server, _ := rerankServer(t, func(w http.ResponseWriter, r *http.Request) {
					seen.path = r.URL.Path
					seen.header = r.Header.Clone()
					_ = json.NewDecoder(r.Body).Decode(&seen.body)
					respondJSON(tc.response)(w, r)
				})
				client, err := New(&Config{
					BaseURL:  server.URL + "/v1",
					Model:    tc.model,
					APIStyle: tc.style,
				}, "", nil)
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				got, err := client.Rerank(t.Context(), "refund policy", []string{"doc0", "doc1", "doc2"}, tc.topN)
				if err != nil {
					t.Fatalf("Rerank: %v", err)
				}
				if !slices.Equal(got, tc.wantRes) {
					t.Fatalf("results = %+v, want %+v", got, tc.wantRes)
				}
				if seen.path != "/v1/rerank" {
					t.Errorf("path = %q, want /v1/rerank", seen.path)
				}
				encodedWant, _ := json.Marshal(tc.wantBody)
				encodedGot, _ := json.Marshal(seen.body)
				if !bytes.Equal(encodedWant, encodedGot) {
					t.Errorf("body = %s, want %s", encodedGot, encodedWant)
				}
				if seen.header.Get("Authorization") != "" {
					t.Errorf("Authorization = %q without credential", seen.header.Get("Authorization"))
				}
			})
		}
	})

	t.Run("sends bearer token when credential is set", func(t *testing.T) {
		var auth string
		server, _ := rerankServer(t, func(w http.ResponseWriter, r *http.Request) {
			auth = r.Header.Get("Authorization")
			respondJSON(`{"results":[{"index":0,"relevance_score":0.9}]}`)(w, r)
		})
		client, err := New(&Config{BaseURL: server.URL, Model: "rerank-v3.5"}, "sk-rerank-token", nil)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if _, err := client.Rerank(t.Context(), "query", []string{"doc"}, 1); err != nil {
			t.Fatalf("Rerank: %v", err)
		}
		if auth != "Bearer sk-rerank-token" {
			t.Fatalf("Authorization = %q, want Bearer sk-rerank-token", auth)
		}
	})

	t.Run("rejects invalid configurations including localhost", func(t *testing.T) {
		badConfigs := map[string]*Config{
			"nil":                  nil,
			"empty base url":       {Model: "m"},
			"localhost":            {BaseURL: "http://localhost:8080/v1", Model: "m"},
			"loopback 127.0.0.2":   {BaseURL: "http://127.0.0.2:8080/v1", Model: "m"},
			"plain http remote":    {BaseURL: "http://api.example.com/v1", Model: "m"},
			"unknown api style":    {BaseURL: "http://127.0.0.1:8080/v1", Model: "m", APIStyle: "jina"},
			"missing model cohere": {BaseURL: "http://127.0.0.1:8080/v1", APIStyle: APIStyleCohere},
			"missing model voyage": {BaseURL: "http://127.0.0.1:8080/v1", APIStyle: APIStyleVoyage},
			"negative timeout":     {BaseURL: "http://127.0.0.1:8080/v1", Model: "m", Timeout: -time.Millisecond},
		}
		for name, cfg := range badConfigs {
			t.Run(name, func(t *testing.T) {
				if _, err := New(cfg, "", nil); !fault.HasCode(err, ErrorCodeConfigInvalid) {
					t.Fatalf("New = %v, want %s", err, ErrorCodeConfigInvalid)
				}
			})
		}
	})

	t.Run("rejects invalid requests before sending", func(t *testing.T) {
		server, calls := rerankServer(t, respondJSON(`{"results":[{"index":0,"relevance_score":0.9}]}`))
		client, err := New(&Config{BaseURL: server.URL, Model: "m"}, "", nil)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		tooMany := make([]string, MaxDocuments+1)
		for i := range tooMany {
			tooMany[i] = "d"
		}
		cases := map[string]struct {
			query string
			docs  []string
			topN  int
		}{
			"empty query":    {query: "", docs: []string{"a"}, topN: 1},
			"no documents":   {query: "q", docs: nil, topN: 1},
			"too many docs":  {query: "q", docs: tooMany, topN: 1},
			"empty document": {query: "q", docs: []string{"a", ""}, topN: 1},
			"zero topN":      {query: "q", docs: []string{"a"}, topN: 0},
			"topN above len": {query: "q", docs: []string{"a"}, topN: 2},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				if _, err := client.Rerank(t.Context(), tc.query, tc.docs, tc.topN); !fault.HasCode(err, ErrorCodeRequestInvalid) {
					t.Fatalf("error = %v, want %s", err, ErrorCodeRequestInvalid)
				}
			})
		}
		if calls.Load() != 0 {
			t.Fatalf("provider calls = %d, want 0", calls.Load())
		}
	})

	t.Run("rejects nil client nil context and pre-canceled context without sending", func(t *testing.T) {
		var nilClient *Client
		if _, err := nilClient.Rerank(t.Context(), "q", []string{"d"}, 1); !fault.HasCode(err, ErrorCodeConfigInvalid) {
			t.Fatalf("nil client err = %v, want %s", err, ErrorCodeConfigInvalid)
		}
		server, calls := rerankServer(t, respondJSON(`{"results":[{"index":0,"relevance_score":0.9}]}`))
		client, err := New(&Config{BaseURL: server.URL, Model: "m"}, "", nil)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		var nilCtx context.Context
		if _, err := client.Rerank(nilCtx, "q", []string{"d"}, 1); !fault.HasCode(err, ErrorCodeRequestInvalid) {
			t.Fatalf("nil ctx err = %v, want %s", err, ErrorCodeRequestInvalid)
		}
		canceledCtx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := client.Rerank(canceledCtx, "q", []string{"d"}, 1); !fault.HasCode(err, ErrorCodeRequestFailed) {
			t.Fatalf("canceled ctx err = %v, want %s", err, ErrorCodeRequestFailed)
		}
		if calls.Load() != 0 {
			t.Fatalf("provider calls = %d, want 0", calls.Load())
		}
	})

	t.Run("rejects malformed empty oversized trailing duplicate out of range and non finite responses", func(t *testing.T) {
		cases := map[string]struct {
			style string
			body  string
		}{
			"empty body":                {style: APIStyleCohere, body: ``},
			"empty object":              {style: APIStyleCohere, body: `{}`},
			"empty cohere results":      {style: APIStyleCohere, body: `{"results":[]}`},
			"null cohere results":       {style: APIStyleCohere, body: `{"results":null}`},
			"empty voyage data":         {style: APIStyleVoyage, body: `{"data":[]}`},
			"null voyage data":          {style: APIStyleVoyage, body: `{"data":null}`},
			"empty tei array":           {style: APIStyleTEI, body: `[]`},
			"ambiguous cohere envelope": {style: APIStyleCohere, body: `{"results":[{"index":0,"relevance_score":0.9}],"data":[{"index":0,"relevance_score":0.9}]}`},
			"ambiguous voyage envelope": {style: APIStyleVoyage, body: `{"results":[{"index":0,"relevance_score":0.9}],"data":[{"index":0,"relevance_score":0.9}]}`},
			"trailing object":           {style: APIStyleCohere, body: `{"results":[{"index":0,"relevance_score":0.9}]} {}`},
			"trailing number":           {style: APIStyleTEI, body: `[{"index":0,"score":0.9}] 123`},
			"oversized body":            {style: APIStyleCohere, body: `{"results":[{"index":0,"relevance_score":0.9}],"pad":"` + strings.Repeat("a", maxResponseBytes+1) + `"}`},
			"negative index":            {style: APIStyleCohere, body: `{"results":[{"index":-1,"relevance_score":0.9}]}`},
			"out of range index":        {style: APIStyleCohere, body: `{"results":[{"index":2,"relevance_score":0.9}]}`},
			"missing index":             {style: APIStyleCohere, body: `{"results":[{"relevance_score":0.9}]}`},
			"null index":                {style: APIStyleVoyage, body: `{"data":[{"index":null,"relevance_score":0.9}]}`},
			"tei missing index":         {style: APIStyleTEI, body: `[{"score":1.0}]`},
			"tei missing score":         {style: APIStyleTEI, body: `[{"index":0}]`},
			"duplicate index":           {style: APIStyleCohere, body: `{"results":[{"index":0,"relevance_score":0.9},{"index":0,"relevance_score":0.5}]}`},
			"duplicate tei index":       {style: APIStyleTEI, body: `[{"index":1,"score":0.8},{"index":1,"score":0.4}]`},
			"missing score":             {style: APIStyleCohere, body: `{"results":[{"index":0}]}`},
			"nan json token":            {style: APIStyleCohere, body: `{"results":[{"index":0,"relevance_score":NaN}]}`},
			"inf json token":            {style: APIStyleCohere, body: `{"results":[{"index":0,"relevance_score":Infinity}]}`},
			"overflow float score":      {style: APIStyleCohere, body: `{"results":[{"index":0,"relevance_score":1e999}]}`},
			"not json":                  {style: APIStyleCohere, body: `<html>error</html>`},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				server, _ := rerankServer(t, respondJSON(tc.body))
				client, err := New(&Config{BaseURL: server.URL, Model: "m", APIStyle: tc.style}, "", nil)
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				results, err := client.Rerank(t.Context(), "query", []string{"doc0", "doc1"}, 2)
				if !fault.HasCode(err, ErrorCodeResponseInvalid) || results != nil {
					t.Fatalf("Rerank = %v, %v; want %s and nil results", results, err, ErrorCodeResponseInvalid)
				}
			})
		}

		idx := 0
		for name, badScore := range map[string]float64{
			"NaN":  math.NaN(),
			"+Inf": math.Inf(1),
			"-Inf": math.Inf(-1),
		} {
			t.Run("non-finite "+name, func(t *testing.T) {
				score := badScore
				if _, err := validateResults([]rawResult{{index: &idx, score: &score}}, 1, 1); !fault.HasCode(err, ErrorCodeResponseInvalid) {
					t.Fatalf("validateResults(%s) = %v, want %s", name, err, ErrorCodeResponseInvalid)
				}
			})
		}
	})

	t.Run("rejects non-2xx status without echoing body", func(t *testing.T) {
		server, _ := rerankServer(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"invalid key sk-leaked-rerank"}`)
		})
		client, err := New(&Config{BaseURL: server.URL, Model: "m"}, "", nil)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		_, err = client.Rerank(t.Context(), "q", []string{"d"}, 1)
		if !fault.HasCode(err, ErrorCodeStatusRejected) || strings.Contains(err.Error(), "sk-leaked-rerank") {
			t.Fatalf("error = %v, want %s without body", err, ErrorCodeStatusRejected)
		}
	})

	t.Run("refuses every redirect on loopback and remote clients", func(t *testing.T) {
		for name, status := range map[string]int{
			"found":     http.StatusFound,
			"temporary": http.StatusTemporaryRedirect,
			"permanent": http.StatusPermanentRedirect,
		} {
			t.Run(name, func(t *testing.T) {
				var followed atomic.Int32
				server, calls := rerankServer(t, func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/v1/followed" {
						followed.Add(1)
						respondJSON(`{"results":[{"index":0,"relevance_score":0.9}]}`)(w, r)
						return
					}
					http.Redirect(w, r, "/v1/followed", status)
				})
				client, err := New(&Config{BaseURL: server.URL + "/v1", Model: "m"}, "sk-token", nil)
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				_, err = client.Rerank(t.Context(), "q", []string{"d"}, 1)
				if !fault.HasCode(err, ErrorCodeRedirectRefused) {
					t.Fatalf("error = %v, want %s", err, ErrorCodeRedirectRefused)
				}
				if followed.Load() != 0 || calls.Load() != 1 {
					t.Fatalf("redirect followed: target=%d total=%d", followed.Load(), calls.Load())
				}
			})
		}

		remote, err := New(&Config{BaseURL: "https://api.example.com/v1", Model: "m"}, "", nil)
		if err != nil {
			t.Fatalf("New remote: %v", err)
		}
		first, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example.com/v1/rerank", http.NoBody)
		next, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://api.example.com/v1/other", http.NoBody)
		if err := remote.http.CheckRedirect(next, []*http.Request{first}); !fault.HasCode(err, ErrorCodeRedirectRefused) {
			t.Fatalf("remote CheckRedirect = %v, want %s", err, ErrorCodeRedirectRefused)
		}
	})

	t.Run("remote client denies loopback and private destinations via egress resolver", func(t *testing.T) {
		for name, resolver := range map[string]egress.Resolver{
			"loopback": loopbackResolver{},
			"private":  privateResolver{},
		} {
			t.Run(name, func(t *testing.T) {
				client, err := New(&Config{BaseURL: "https://rerank.example.com/v1", Model: "m"}, "", resolver)
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				_, err = client.Rerank(t.Context(), "q", []string{"d"}, 1)
				if !fault.HasCode(err, ErrorCodeDestinationDenied) {
					t.Fatalf("error = %v, want %s", err, ErrorCodeDestinationDenied)
				}
				if !fault.HasCode(err, egress.ErrorCodeEgressDenied) {
					t.Fatalf("error = %v, want %s", err, egress.ErrorCodeEgressDenied)
				}
			})
		}
	})

	t.Run("enforces per request timeout without http client timeout", func(t *testing.T) {
		server, _ := rerankServer(t, func(_ http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		})
		client, err := New(&Config{BaseURL: server.URL, Model: "m", Timeout: 30 * time.Millisecond}, "", nil)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if client.http.Timeout != 0 {
			t.Fatalf("http.Client.Timeout = %s, want 0", client.http.Timeout)
		}
		_, err = client.Rerank(t.Context(), "q", []string{"d"}, 1)
		if !fault.HasCode(err, ErrorCodeRequestFailed) {
			t.Fatalf("error = %v, want %s", err, ErrorCodeRequestFailed)
		}
	})
}
