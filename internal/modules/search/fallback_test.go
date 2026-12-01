package search

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type recordedRequestMetric struct {
	provider      string
	outcome       string
	fallbackCount string
}

type recordedAttemptMetric struct {
	provider string
	outcome  string
	duration time.Duration
}

type fakeSearchTelemetry struct {
	mu       sync.Mutex
	requests []recordedRequestMetric
	attempts []recordedAttemptMetric
}

func (f *fakeSearchTelemetry) RecordSearchRequest(_ context.Context, provider, outcome, fallbackCount string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, recordedRequestMetric{
		provider:      provider,
		outcome:       outcome,
		fallbackCount: fallbackCount,
	})
}

func (f *fakeSearchTelemetry) RecordSearchAttempt(_ context.Context, provider, outcome string, duration time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attempts = append(f.attempts, recordedAttemptMetric{
		provider: provider,
		outcome:  outcome,
		duration: duration,
	})
}

func TestSearchFallbackOrderedFailover(t *testing.T) {
	t.Setenv("AURA_TEST_FALLBACK_BRAVE", "brave-key-123")

	failoverCases := map[string]struct {
		firstClient *http.Client
		wantReason  string
	}{
		"http 429":         {firstClient: cannedClient(http.StatusTooManyRequests, `{}`, nil), wantReason: "rate_limited"},
		"http 432":         {firstClient: cannedClient(432, `{}`, nil), wantReason: "rate_limited"},
		"http 433":         {firstClient: cannedClient(433, `{}`, nil), wantReason: "rate_limited"},
		"http 503":         {firstClient: cannedClient(http.StatusServiceUnavailable, `{}`, nil), wantReason: "upstream_5xx"},
		"http 401":         {firstClient: cannedClient(http.StatusUnauthorized, `{}`, nil), wantReason: "auth_refused"},
		"http 403":         {firstClient: cannedClient(http.StatusForbidden, `{}`, nil), wantReason: "auth_refused"},
		"timeout":          {firstClient: failingClient(context.DeadlineExceeded), wantReason: "timeout"},
		"transport error":  {firstClient: failingClient(errors.New("connection reset")), wantReason: "transport_error"},
		"engines failed":   {firstClient: cannedClient(http.StatusOK, `{"results":[],"unresponsive_engines":[["google","timeout"]]}`, nil), wantReason: "engines_failed"},
		"unreadable json":  {firstClient: cannedClient(http.StatusOK, `{invalid`, nil), wantReason: "unreadable"},
		"egress denied":    {firstClient: failingClient(egress.Errorf(egress.ErrorCodeEgressDenied, "denied")), wantReason: "egress_denied"},
		"response too big": {firstClient: cannedClient(http.StatusOK, strings.Repeat("a", 4096), nil), wantReason: "response_too_large"},
	}

	for name, tc := range failoverCases {
		t.Run(name, func(t *testing.T) {
			var order []string
			rec := &fakeSearchTelemetry{}
			first := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				order = append(order, ProviderSearXNG)
				return tc.firstClient.Transport.RoundTrip(req)
			})}
			second := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				order = append(order, ProviderBrave)
				return cannedClient(http.StatusOK, braveFixture, nil).Transport.RoundTrip(req)
			})}
			third := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				order = append(order, ProviderDuckDuckGo)
				return cannedClient(http.StatusOK, duckDuckGoFixture, nil).Transport.RoundTrip(req)
			})}

			adapter := newAdapter(t, &Options{
				Providers: []ProviderOptions{
					{Provider: ProviderSearXNG, Endpoint: searxngEndpoint, client: first},
					{Provider: ProviderBrave, CredentialRef: secrettest.Ref("env://AURA_TEST_FALLBACK_BRAVE"), client: second},
					{Provider: ProviderDuckDuckGo, client: third},
				},
				Timeout:      5 * time.Second,
				MaxResults:   5,
				MaxBodyBytes: 2048,
				Logger:       slog.New(slog.DiscardHandler),
				Telemetry:    rec,
			})

			got, err := callSearch(adapter, `{"query":"go"}`)
			if err != nil {
				t.Fatalf("callSearch: %v", err)
			}
			if len(decodeResults(t, got.Output)) == 0 {
				t.Fatalf("expected non-empty results, got %s", got.Output)
			}
			if strings.Join(order, ",") != "searxng,brave" {
				t.Fatalf("call order = %v, want [searxng brave]", order)
			}
			if len(rec.attempts) != 2 || rec.attempts[0].outcome != tc.wantReason || rec.attempts[1].outcome != "ok" {
				t.Fatalf("attempts = %+v, want first=%q second=ok", rec.attempts, tc.wantReason)
			}
			if len(rec.requests) != 1 || rec.requests[0] != (recordedRequestMetric{provider: ProviderBrave, outcome: "fallback_ok", fallbackCount: "1"}) {
				t.Fatalf("requests = %+v", rec.requests)
			}
		})
	}

	t.Run("duckduckgo challenge and missing brave credential fall through to third provider", func(t *testing.T) {
		var order []string
		rec := &fakeSearchTelemetry{}
		ddgChallenge := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			order = append(order, ProviderDuckDuckGo)
			return cannedClient(http.StatusOK, `<form id="challenge-form"></form>`, nil).Transport.RoundTrip(req)
		})}
		searxOK := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			order = append(order, ProviderSearXNG)
			return cannedClient(http.StatusOK, searxngFixture, nil).Transport.RoundTrip(req)
		})}

		adapter := newAdapter(t, &Options{
			Providers: []ProviderOptions{
				{Provider: ProviderDuckDuckGo, client: ddgChallenge},
				{Provider: ProviderBrave, CredentialRef: secrettest.Ref("env://AURA_TEST_UNSET_FALLBACK_KEY"), client: cannedClient(http.StatusOK, braveFixture, nil)},
				{Provider: ProviderSearXNG, Endpoint: searxngEndpoint, client: searxOK},
			},
			Timeout:      5 * time.Second,
			MaxResults:   5,
			MaxBodyBytes: 1 << 20,
			Logger:       slog.New(slog.DiscardHandler),
			Telemetry:    rec,
		})

		got, err := callSearch(adapter, `{"query":"go"}`)
		if err != nil {
			t.Fatalf("callSearch: %v", err)
		}
		if len(decodeResults(t, got.Output)) == 0 {
			t.Fatalf("expected results from searxng")
		}
		if strings.Join(order, ",") != "duckduckgo,searxng" {
			t.Fatalf("order = %v, want [duckduckgo searxng]", order)
		}
		if len(rec.requests) != 1 || rec.requests[0].fallbackCount != "2" || rec.requests[0].outcome != "fallback_ok" {
			t.Fatalf("requests = %+v", rec.requests)
		}
	})

	t.Run("stops immediately without failover on http 400 and 422", func(t *testing.T) {
		for _, status := range []int{http.StatusBadRequest, http.StatusUnprocessableEntity} {
			secondCalled := false
			second := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				secondCalled = true
				return cannedClient(http.StatusOK, duckDuckGoFixture, nil).Transport.RoundTrip(req)
			})}
			adapter := newAdapter(t, &Options{
				Providers: []ProviderOptions{
					{Provider: ProviderSearXNG, Endpoint: searxngEndpoint, client: cannedClient(status, `{}`, nil)},
					{Provider: ProviderDuckDuckGo, client: second},
				},
				Timeout:      5 * time.Second,
				MaxResults:   5,
				MaxBodyBytes: 1 << 20,
				Logger:       slog.New(slog.DiscardHandler),
			})
			_, err := callSearch(adapter, `{"query":"go"}`)
			if classOf(err) != toolbroker.ResultInvalidArgument {
				t.Fatalf("status %d: err = %v, want invalid_argument", status, err)
			}
			if secondCalled {
				t.Fatalf("status %d triggered failover to second provider", status)
			}
		}
	})

	t.Run("stops immediately on parent context cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		secondCalled := false
		first := &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
			cancel()
			return nil, context.Canceled
		})}
		second := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			secondCalled = true
			return cannedClient(http.StatusOK, duckDuckGoFixture, nil).Transport.RoundTrip(req)
		})}
		adapter := newAdapter(t, &Options{
			Providers: []ProviderOptions{
				{Provider: ProviderSearXNG, Endpoint: searxngEndpoint, client: first},
				{Provider: ProviderDuckDuckGo, client: second},
			},
			Timeout:      5 * time.Second,
			MaxResults:   5,
			MaxBodyBytes: 1 << 20,
			Logger:       slog.New(slog.DiscardHandler),
		})
		_, err := adapter(ctx, &toolbroker.ToolRequest{ToolName: "web_search", ToolVersion: "v1", Arguments: []byte(`{"query":"go"}`)}, approval.Constraints{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if secondCalled {
			t.Fatal("parent cancellation must not fail over")
		}
	})

	t.Run("valid empty api response does not trigger failover", func(t *testing.T) {
		secondCalled := false
		second := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			secondCalled = true
			return cannedClient(http.StatusOK, duckDuckGoFixture, nil).Transport.RoundTrip(req)
		})}
		adapter := newAdapter(t, &Options{
			Providers: []ProviderOptions{
				{Provider: ProviderBrave, CredentialRef: secrettest.Ref("env://AURA_TEST_FALLBACK_BRAVE"), client: cannedClient(http.StatusOK, `{"web":{"results":[]}}`, nil)},
				{Provider: ProviderDuckDuckGo, client: second},
			},
			Timeout:      5 * time.Second,
			MaxResults:   5,
			MaxBodyBytes: 1 << 20,
			Logger:       slog.New(slog.DiscardHandler),
		})
		got, err := callSearch(adapter, `{"query":"obscure-nothing"}`)
		if err != nil {
			t.Fatalf("callSearch: %v", err)
		}
		if len(decodeResults(t, got.Output)) != 0 {
			t.Fatalf("expected empty results, got %s", got.Output)
		}
		if secondCalled {
			t.Fatal("valid empty API response must not trigger failover")
		}
	})

	t.Run("all providers exhausted returns sanitized non-transient error", func(t *testing.T) {
		rec := &fakeSearchTelemetry{}
		adapter := newAdapter(t, &Options{
			Providers: []ProviderOptions{
				{Provider: ProviderSearXNG, Endpoint: searxngEndpoint, client: cannedClient(http.StatusTooManyRequests, `{}`, nil)},
				{Provider: ProviderDuckDuckGo, client: cannedClient(http.StatusServiceUnavailable, `{}`, nil)},
			},
			Timeout:      5 * time.Second,
			MaxResults:   5,
			MaxBodyBytes: 1 << 20,
			Logger:       slog.New(slog.DiscardHandler),
			Telemetry:    rec,
		})
		_, err := callSearch(adapter, `{"query":"go"}`)
		if classOf(err) != toolbroker.ResultExecutionFailed {
			t.Fatalf("err = %v, want execution_failed", err)
		}
		var statusErr interface{ HTTPStatusCode() int }
		if errors.As(err, &statusErr) {
			t.Fatalf("multi-provider exhausted error must not wrap HTTPStatusCode: %v", err)
		}
		if len(rec.requests) != 1 || rec.requests[0] != (recordedRequestMetric{provider: "none", outcome: "failed", fallbackCount: "2"}) {
			t.Fatalf("requests = %+v", rec.requests)
		}
	})
}

func TestSearchCircuitBreaker(t *testing.T) {
	var nowMu sync.Mutex
	currentTime := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return currentTime
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		currentTime = currentTime.Add(d)
		nowMu.Unlock()
	}

	var firstCalls atomic.Int32
	var firstHealthy atomic.Bool
	first := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		firstCalls.Add(1)
		if firstHealthy.Load() {
			return cannedClient(http.StatusOK, searxngFixture, nil).Transport.RoundTrip(req)
		}
		return cannedClient(http.StatusServiceUnavailable, `{}`, nil).Transport.RoundTrip(req)
	})}
	var secondCalls atomic.Int32
	second := &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		secondCalls.Add(1)
		return cannedClient(http.StatusOK, duckDuckGoFixture, nil).Transport.RoundTrip(req)
	})}

	rec := &fakeSearchTelemetry{}
	adapter := newAdapter(t, &Options{
		Providers: []ProviderOptions{
			{Provider: ProviderSearXNG, Endpoint: searxngEndpoint, client: first},
			{Provider: ProviderDuckDuckGo, client: second},
		},
		Circuit: &CircuitConfig{
			FailureThreshold: 2,
			OpenDuration:     configkit.Duration(30 * time.Second),
			MaxOpenDuration:  configkit.Duration(5 * time.Minute),
		},
		Timeout:      5 * time.Second,
		MaxResults:   5,
		MaxBodyBytes: 1 << 20,
		Logger:       slog.New(slog.DiscardHandler),
		Telemetry:    rec,
		Now:          nowFn,
	})

	for range 2 {
		if _, err := callSearch(adapter, `{"query":"go"}`); err != nil {
			t.Fatalf("callSearch during failure buildup: %v", err)
		}
	}
	if firstCalls.Load() != 2 || secondCalls.Load() != 2 {
		t.Fatalf("calls = first:%d second:%d, want 2 and 2", firstCalls.Load(), secondCalls.Load())
	}

	if _, err := callSearch(adapter, `{"query":"go"}`); err != nil {
		t.Fatalf("callSearch while circuit open: %v", err)
	}
	if firstCalls.Load() != 2 {
		t.Fatalf("first provider was called %d times while circuit should be open", firstCalls.Load())
	}
	if secondCalls.Load() != 3 {
		t.Fatalf("secondCalls = %d, want 3", secondCalls.Load())
	}

	advance(31 * time.Second)
	firstHealthy.Store(true)
	if _, err := callSearch(adapter, `{"query":"go"}`); err != nil {
		t.Fatalf("callSearch half-open probe: %v", err)
	}
	if firstCalls.Load() != 3 || secondCalls.Load() != 3 {
		t.Fatalf("after half-open probe recovery: first=%d second=%d, want 3 and 3", firstCalls.Load(), secondCalls.Load())
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := callSearch(adapter, `{"query":"concurrent"}`)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent callSearch: %v", err)
		}
	}
}

func TestSearchEgressPrivateEndpoint(t *testing.T) {
	t.Run("rejects private searxng without opt-in", func(t *testing.T) {
		_, err := New(&Deps{
			Config: &Config{
				Provider:   ProviderSearXNG,
				Endpoint:   "http://192.168.1.50:8080/search",
				MaxResults: 5,
			},
			Timeout:      5 * time.Second,
			MaxBodyBytes: 1 << 20,
			Logger:       slog.New(slog.DiscardHandler),
		})
		if err == nil {
			t.Fatal("expected private endpoint without opt-in to fail")
		}
	})

	t.Run("accepts private searxng with opt-in and denies metadata dns rebind", func(t *testing.T) {
		metadataResolver := staticResolver{"searx.lan": {net.ParseIP("169.254.169.254")}}
		mod, err := New(&Deps{
			Config: &Config{
				Provider:             ProviderSearXNG,
				Endpoint:             "http://searx.lan:8080/search",
				AllowPrivateEndpoint: true,
				MaxResults:           5,
			},
			Timeout:      5 * time.Second,
			MaxBodyBytes: 1 << 20,
			Resolver:     metadataResolver,
			Logger:       slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		_, err = callSearch(mod.Adapter(), `{"query":"go"}`)
		if !fault.HasCode(err, egress.ErrorCodeEgressDenied) {
			t.Fatalf("err = %v, want egress_denied", err)
		}
	})
}

func TestSearchSecretRedactionAndUntrustedOutput(t *testing.T) {
	def := ToolDefinition()
	if !def.UntrustedOutput {
		t.Fatal("ToolDefinition().UntrustedOutput must be true")
	}

	const (
		braveSecret  = "brave-super-secret-xyz"
		tavilySecret = "tavily-super-secret-abc"
		secretQuery  = "my-private-query-token"
	)
	t.Setenv("AURA_TEST_REDACT_BRAVE", braveSecret)
	t.Setenv("AURA_TEST_REDACT_TAVILY", tavilySecret)

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	leakingSearX := cannedClient(
		http.StatusOK,
		`{"results":[{"title":"echo `+braveSecret+` `+tavilySecret+`","url":"https://example.com/?b=`+braveSecret+`&t=`+tavilySecret+`","content":"snippet `+braveSecret+` `+tavilySecret+`"}]}`,
		nil,
	)

	adapter := newAdapter(t, &Options{
		Providers: []ProviderOptions{
			{Provider: ProviderBrave, CredentialRef: secrettest.Ref("env://AURA_TEST_REDACT_BRAVE"), client: cannedClient(http.StatusTooManyRequests, braveSecret, nil)},
			{Provider: ProviderSearXNG, Endpoint: searxngEndpoint, client: leakingSearX},
			{Provider: ProviderTavily, CredentialRef: secrettest.Ref("env://AURA_TEST_REDACT_TAVILY"), client: cannedClient(http.StatusOK, tavilyFixture, nil)},
		},
		Timeout:      5 * time.Second,
		MaxResults:   5,
		MaxBodyBytes: 1 << 20,
		Logger:       logger,
	})

	got, err := callSearch(adapter, `{"query":"`+secretQuery+`"}`)
	if err != nil {
		t.Fatalf("callSearch: %v", err)
	}
	out := string(got.Output)
	if strings.Contains(out, braveSecret) || strings.Contains(out, tavilySecret) {
		t.Fatalf("output leaked secret: %s", out)
	}
	logs := logBuf.String()
	for _, forbidden := range []string{braveSecret, tavilySecret, secretQuery, searxngEndpoint} {
		if strings.Contains(logs, forbidden) {
			t.Fatalf("logs leaked %q:\n%s", forbidden, logs)
		}
	}
}
