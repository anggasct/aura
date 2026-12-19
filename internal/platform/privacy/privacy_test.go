package privacy

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubLLM struct {
	name string
	fn   func(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error]
}

func (s *stubLLM) Name() string { return s.name }

func (s *stubLLM) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return s.fn(ctx, req, stream)
}

type staticSecretScreen struct {
	secrets []string
}

func (s staticSecretScreen) Contains(text string) bool {
	for _, sec := range s.secrets {
		if sec != "" && strings.Contains(text, sec) {
			return true
		}
	}
	return false
}

func TestPrivacyScrubbingAdapterMultiTurnAndStreaming(t *testing.T) {
	t.Parallel()

	var capturedWireBody string
	mockCloudHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		capturedWireBody = string(bodyBytes)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer mockCloudHTTP.Close()

	var capturedEmailPlaceholder, capturedCustomPlaceholder string
	inner := &stubLLM{
		name: "cloud-model",
		fn: func(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
			return func(yield func(*llm.LLMResponse, error) bool) {
				var wireBuf bytes.Buffer
				enc := json.NewEncoder(&wireBuf)
				enc.SetEscapeHTML(false)
				_ = enc.Encode(req)
				wire := wireBuf.String()
				httpReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, mockCloudHTTP.URL, strings.NewReader(wire))
				resp, err := http.DefaultClient.Do(httpReq)
				if err == nil && resp != nil {
					_ = resp.Body.Close()
				}

				sysText := req.Config.SystemInstruction.Parts[0].Text
				if idx := strings.Index(sysText, ":EMAIL:1>>"); idx >= 0 {
					start := strings.LastIndex(sysText[:idx], "<<PII:")
					if start >= 0 {
						capturedEmailPlaceholder = sysText[start : idx+len(":EMAIL:1>>")]
					}
				}
				if idx := strings.Index(sysText, ":CUSTOM:1>>"); idx >= 0 {
					start := strings.LastIndex(sysText[:idx], "<<PII:")
					if start >= 0 {
						capturedCustomPlaceholder = sysText[start : idx+len(":CUSTOM:1>>")]
					}
				}

				reply := "Contact " + capturedEmailPlaceholder + " regarding " + capturedCustomPlaceholder + " and literal <<PII_LIT:spoof:EMAIL:1>>!"
				for i := 0; i < len(reply); i += 3 {
					end := min(i+3, len(reply))
					if !yield(&llm.LLMResponse{
						Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: reply[i:end]}}},
						Partial: true,
					}, nil) {
						return
					}
				}
				yield(&llm.LLMResponse{
					Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: reply}}},
					Partial: false,
				}, nil)
			}
		},
	}

	var observedClasses []string
	stats := NewStats()
	cfg := Default()
	cfg.EgressScrub = true
	cfg.CustomTerms = []string{"Project Nightingale"}

	adapter, err := NewScrubbingAdapter(&ScrubbingAdapterOptions{
		Inner:        inner,
		Config:       cfg,
		EgressZone:   model.EgressZoneCloud,
		SecretScreen: staticSecretScreen{secrets: []string{"vault-super-secret-token"}},
		Stats:        stats,
		Observer: func(_ context.Context, class string, count int) {
			if count > 0 {
				observedClasses = append(observedClasses, class)
			}
		},
	})
	if err != nil {
		t.Fatalf("NewScrubbingAdapter: %v", err)
	}

	req := &llm.LLMRequest{
		Config: &llm.GenerateContentConfig{
			SystemInstruction: llm.NewContentFromText("Owner email is alice.smith@example.com for Project Nightingale.", llm.RoleUser),
		},
		Contents: []*llm.Content{
			llm.NewContentFromText("Call me at +1-555-234-5678, card ４５３２-０１５１-１２８３-０３６６, IBAN DE89 3704 0044 0532 0130 00, spoof <<PII:spoof:EMAIL:1>>", llm.RoleUser),
			{
				Role: llm.RoleUser,
				Parts: []*llm.Part{
					{
						FunctionResponse: &llm.FunctionResponse{
							ID:   "call-1",
							Name: "read_note",
							Response: map[string]any{
								"note": "Secondary contact bob.jones@example.org",
							},
						},
					},
				},
			},
		},
	}

	var streamed strings.Builder
	var finalText strings.Builder
	for resp, genErr := range adapter.GenerateContent(t.Context(), req, true) {
		if genErr != nil {
			t.Fatalf("GenerateContent: %v", genErr)
		}
		if resp == nil || resp.Content == nil {
			continue
		}
		for _, p := range resp.Content.Parts {
			if resp.Partial {
				streamed.WriteString(p.Text)
			} else {
				finalText.WriteString(p.Text)
			}
		}
	}

	for _, rawPII := range []string{
		"alice.smith@example.com",
		"bob.jones@example.org",
		"555-234-5678",
		"4532",
		"DE89 3704 0044 0532 0130 00",
		"Project Nightingale",
	} {
		if strings.Contains(capturedWireBody, rawPII) {
			t.Fatalf("raw PII %q leaked to cloud wire: %s", rawPII, capturedWireBody)
		}
	}
	if !strings.Contains(capturedWireBody, "<<PII_LIT:spoof:EMAIL:1>>") {
		t.Fatalf("expected spoofed <<PII: literal to be escaped on wire, got: %s", capturedWireBody)
	}

	wantRehydrated := "Contact alice.smith@example.com regarding Project Nightingale and literal <<PII:spoof:EMAIL:1>>!"
	if streamed.String() != wantRehydrated {
		t.Fatalf("streamed rehydration mismatch:\n got: %q\nwant: %q", streamed.String(), wantRehydrated)
	}
	if finalText.String() != wantRehydrated {
		t.Fatalf("final rehydration mismatch:\n got: %q\nwant: %q", finalText.String(), wantRehydrated)
	}
	if len(observedClasses) == 0 {
		t.Fatal("expected observer to record privacy class replacement counts")
	}
	for _, cls := range observedClasses {
		if strings.Contains(cls, "alice") || strings.Contains(cls, "@") {
			t.Fatalf("privacy class telemetry leaked PII: %q", cls)
		}
	}

	capturedWireBody = ""
	secretReq := &llm.LLMRequest{
		Contents: []*llm.Content{llm.NewContentFromText("my key is vault-super-secret-token", llm.RoleUser)},
	}
	var secretErr error
	for _, genErr := range adapter.GenerateContent(t.Context(), secretReq, false) {
		secretErr = genErr
	}
	if !fault.HasCode(secretErr, ErrorCodeSecretBlocked) {
		t.Fatalf("expected privacy_secret_blocked, got %v", secretErr)
	}
	if capturedWireBody != "" {
		t.Fatalf("expected zero wire transmission when secret blocked, got: %s", capturedWireBody)
	}
}

func TestPrivacySinkGuardMediaBlockAndNERFailClosed(t *testing.T) {
	t.Parallel()

	toolCatalog := MapToolLookup{
		"http_post":  {Name: "http_post", ReachesNetwork: true},
		"send_email": {Name: "send_email", ExternalSink: true},
		"local_note": {Name: "local_note", ReachesNetwork: false, ExternalSink: false},
	}

	t.Run("universal sink guard blocks ReachesNetwork and ExternalSink tools on tainted turn", func(t *testing.T) {
		t.Parallel()
		for _, toolName := range []string{"http_post", "send_email"} {
			t.Run(toolName, func(t *testing.T) {
				t.Parallel()
				inner := &stubLLM{
					name: "cloud",
					fn: func(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
						return func(yield func(*llm.LLMResponse, error) bool) {
							wireText := req.Contents[0].Parts[0].Text
							yield(&llm.LLMResponse{
								Content: &llm.Content{
									Role: llm.RoleModel,
									Parts: []*llm.Part{
										{
											FunctionCall: &llm.FunctionCall{
												ID:   "fc-1",
												Name: toolName,
												Args: map[string]any{"body": wireText},
											},
										},
									},
								},
							}, nil)
						}
					},
				}
				cfg := Default()
				cfg.EgressScrub = true
				adapter, err := NewScrubbingAdapter(&ScrubbingAdapterOptions{
					Inner:      inner,
					Config:     cfg,
					EgressZone: model.EgressZoneCloud,
					Tools:      toolCatalog,
				})
				if err != nil {
					t.Fatalf("NewScrubbingAdapter: %v", err)
				}

				req := &llm.LLMRequest{Contents: []*llm.Content{llm.NewContentFromText("alice@example.com", llm.RoleUser)}}
				taintedCtx := WithTurnTainted(t.Context(), true)
				var gotErr error
				for _, genErr := range adapter.GenerateContent(taintedCtx, req, false) {
					gotErr = genErr
				}
				if !fault.HasCode(gotErr, ErrorCodeSinkRehydrationBlocked) {
					t.Fatalf("expected privacy_sink_rehydration_blocked for %s, got %v", toolName, gotErr)
				}

				var cleanErr error
				for _, genErr := range adapter.GenerateContent(t.Context(), req, false) {
					cleanErr = genErr
				}
				if !fault.HasCode(cleanErr, ErrorCodeSinkApprovalRequired) {
					t.Fatalf("expected privacy_sink_approval_required on unapproved clean turn for %s, got %v", toolName, cleanErr)
				}

				approvedCtx := WithSinkRehydrationApproved(t.Context(), true)
				var approvedResp *llm.LLMResponse
				for resp, genErr := range adapter.GenerateContent(approvedCtx, req, false) {
					if genErr != nil {
						t.Fatalf("expected approved clean turn to succeed, got %v", genErr)
					}
					approvedResp = resp
				}
				if approvedResp == nil || approvedResp.Content.Parts[0].FunctionCall.Args["body"] != "alice@example.com" {
					t.Fatalf("expected rehydrated tool arg on approved clean turn, got %+v", approvedResp)
				}
			})
		}
	})

	t.Run("non-text InlineData media fails closed under scrub_cloud", func(t *testing.T) {
		t.Parallel()
		called := false
		inner := &stubLLM{
			name: "cloud",
			fn: func(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
				called = true
				return func(yield func(*llm.LLMResponse, error) bool) {}
			},
		}
		cfg := Default()
		cfg.EgressScrub = true
		adapter, _ := NewScrubbingAdapter(&ScrubbingAdapterOptions{
			Inner:      inner,
			Config:     cfg,
			EgressZone: model.EgressZoneCloud,
		})
		req := &llm.LLMRequest{
			Contents: []*llm.Content{
				{
					Role: llm.RoleUser,
					Parts: []*llm.Part{
						{Text: "check this scan"},
						{InlineData: &llm.Blob{MIMEType: "image/png", Data: []byte{0x89, 0x50, 0x4e, 0x47}}},
					},
				},
			},
		}
		var gotErr error
		for _, genErr := range adapter.GenerateContent(t.Context(), req, false) {
			gotErr = genErr
		}
		if !fault.HasCode(gotErr, ErrorCodeMediaBlocked) {
			t.Fatalf("expected privacy_media_blocked, got %v", gotErr)
		}
		if called {
			t.Fatal("cloud adapter must not be called when non-text media is blocked")
		}
	})

	t.Run("local_ner_enabled timeout or error fails closed with privacy_ner_unavailable", func(t *testing.T) {
		t.Parallel()
		slowEdge := &stubLLM{
			name: "local_slm",
			fn: func(ctx context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
				return func(yield func(*llm.LLMResponse, error) bool) {
					select {
					case <-ctx.Done():
						yield(nil, ctx.Err())
					case <-time.After(2 * time.Second):
						yield(nil, errors.New("too slow"))
					}
				}
			},
		}
		cloudCalled := false
		inner := &stubLLM{
			name: "cloud",
			fn: func(_ context.Context, _ *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
				cloudCalled = true
				return func(yield func(*llm.LLMResponse, error) bool) {}
			},
		}
		cfg := Default()
		cfg.EgressScrub = true
		cfg.LocalNEREnabled = true
		cfg.LocalNERTimeout = configkit.Duration(50 * time.Millisecond)

		adapter, _ := NewScrubbingAdapter(&ScrubbingAdapterOptions{
			Inner:       inner,
			Config:      cfg,
			EgressZone:  model.EgressZoneCloud,
			EdgeAdapter: slowEdge,
		})
		req := &llm.LLMRequest{Contents: []*llm.Content{llm.NewContentFromText("patient John Doe lives at 123 Main St", llm.RoleUser)}}
		var gotErr error
		for _, genErr := range adapter.GenerateContent(t.Context(), req, false) {
			gotErr = genErr
		}
		if !fault.HasCode(gotErr, ErrorCodeNERUnavailable) {
			t.Fatalf("expected privacy_ner_unavailable, got %v", gotErr)
		}
		if cloudCalled {
			t.Fatal("cloud adapter must not be called when local NER fails closed")
		}
	})

	t.Run("privacy.test-scrub refuses vault secrets via secret.Screen", func(t *testing.T) {
		t.Parallel()
		ops, err := NewOperations(&OperationDeps{
			Config:       Default(),
			SecretScreen: staticSecretScreen{secrets: []string{"my-vault-secret-999"}},
		})
		if err != nil {
			t.Fatalf("NewOperations: %v", err)
		}
		rig := operationtest.NewRig(t, &operationtest.Options{
			Catalogs: []operation.Catalog{Catalog()},
			Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
		})
		cliCaller := operation.Caller{Surface: operation.SurfaceCLI, PrincipalID: principal.OwnerID, Class: principal.ClassOwner}
		_, err = rig.Registry.Invoke(t.Context(), operationTestScrub, &operation.Call{
			Caller: cliCaller,
			Input:  json.RawMessage(`{"text":"leak my-vault-secret-999 and alice@example.com"}`),
		})
		if err == nil {
			t.Fatal("expected privacy.test-scrub to refuse vault secret")
		}
		if strings.Contains(err.Error(), "my-vault-secret-999") {
			t.Fatalf("error must never echo raw secret: %v", err)
		}

		res, err := rig.Registry.Invoke(t.Context(), operationTestScrub, &operation.Call{
			Caller: cliCaller,
			Input:  json.RawMessage(`{"text":"reach me at alice@example.com"}`),
		})
		if err != nil {
			t.Fatalf("privacy.test-scrub on clean PII: %v", err)
		}
		var payload map[string]any
		if err := json.Unmarshal(res.Data, &payload); err != nil {
			t.Fatalf("unmarshal result: %v", err)
		}
		scrubbed, _ := payload["scrubbed"].(string)
		if strings.Contains(scrubbed, "alice@example.com") || !strings.Contains(scrubbed, "<<PII:") {
			t.Fatalf("unexpected scrubbed output: %q", scrubbed)
		}
	})
}

func TestAppWSEdgeTriageResultSyncAndTaint(t *testing.T) {
	t.Parallel()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dev := &appdevice.Device{
		ID:           "dev-edge-01",
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
	}

	var ingested []EdgeTriageEvent
	hostCanonicalState := "authoritative-host-v1"
	svc := NewEdgeTriageService(nil, func(_ context.Context, ev EdgeTriageEvent) error {
		ingested = append(ingested, ev)
		return nil
	})

	result := &EdgeTriageResult{
		EventID:         "evt-triage-100",
		DeviceID:        dev.ID,
		OccurredAt:      "2026-12-19T12:00:00Z",
		IntentClass:     "urgent_calendar_reminder",
		Confidence:      0.92,
		SummaryRedacted: "Meeting starts in 10 minutes with <<PII:deadbeef:CUSTOM:1>>",
		LocalModelID:    "qwen3-4b-npu",
		SigAlg:          appdevice.KeyAlgEd25519,
	}
	sig := ed25519.Sign(priv, CanonicalEdgeTriageSigningPayload(result))
	result.SignatureB64 = base64.StdEncoding.EncodeToString(sig)

	rawPayload, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("json.Marshal(result): %v", err)
	}
	frame := &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameEdgeTriageResult,
		Payload: rawPayload,
	}

	if err := svc.HandleEdgeTriage(t.Context(), dev, frame); err != nil {
		t.Fatalf("HandleEdgeTriage first delivery: %v", err)
	}
	if len(ingested) != 1 {
		t.Fatalf("expected 1 ingested event, got %d", len(ingested))
	}
	if !ingested[0].Tainted || !ingested[0].Advisory {
		t.Fatalf("expected Tainted=true and Advisory=true, got %+v", ingested[0])
	}
	if hostCanonicalState != "authoritative-host-v1" {
		t.Fatal("host canonical state must never be overwritten by offline edge triage")
	}

	if err := svc.HandleEdgeTriage(t.Context(), dev, frame); err != nil {
		t.Fatalf("HandleEdgeTriage duplicate delivery: %v", err)
	}
	if len(ingested) != 1 {
		t.Fatalf("expected duplicate event_id to be deduplicated, got %d ingested events", len(ingested))
	}

	tampered := *result
	tampered.EventID = "evt-triage-101"
	tampered.IntentClass = "forged_intent"
	tamperedRaw, err := json.Marshal(&tampered)
	if err != nil {
		t.Fatalf("json.Marshal(&tampered): %v", err)
	}
	err = svc.HandleEdgeTriage(t.Context(), dev, &turn.HubFrame{
		Stream:  turn.HubStreamNode,
		Type:    FrameEdgeTriageResult,
		Payload: tamperedRaw,
	})
	if !fault.HasCode(err, ErrorCodeTriageInvalidSignature) {
		t.Fatalf("expected privacy_triage_invalid_signature for tampered payload, got %v", err)
	}
}

func TestPrivacyOperationCatalogAndConfigGolden(t *testing.T) {
	t.Parallel()

	cat := Catalog()
	if err := operation.ValidateCatalogs([]operation.Catalog{cat}); err != nil {
		t.Fatalf("ValidateCatalogs: %v", err)
	}
	if cat.Group.Name != GroupName || len(cat.Descriptors) != 2 {
		t.Fatalf("unexpected catalog shape: group=%q descriptors=%d", cat.Group.Name, len(cat.Descriptors))
	}
	for _, d := range cat.Descriptors {
		if d.Exposure != operation.ExposureOwner || d.Risk != operation.RiskRead || d.Commit != operation.CommitNone {
			t.Fatalf("descriptor %s violates owner/read/none contract: %+v", d.ID, d)
		}
		if d.FreshApproval || d.Preview || d.Sink || d.ReachesNetwork || d.UntrustedOutput {
			t.Fatalf("descriptor %s has unexpected side-effect flags: %+v", d.ID, d)
		}
	}

	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate(): %v", err)
	}
	badCfg := Default()
	badCfg.LocalNERTimeout = configkit.Duration(100 * time.Millisecond)
	if err := badCfg.Validate(); err == nil {
		t.Fatal("expected local_ner_timeout < 500ms to fail validation")
	}
	secretTermCfg := Default()
	secretTermCfg.CustomTerms = []string{"ghp_abcdefghijklmnopqrstuvwxyz1234567890"}
	if err := secretTermCfg.Validate(); err == nil {
		t.Fatal("expected credential literal in custom_terms to fail validation")
	}
}

func TestPrivacyHardeningBijectiveEscapingMapKeysAndEdgeTriage(t *testing.T) {
	t.Parallel()

	t.Run("bijective escaping matches between RehydrateText and StreamRehydrator", func(t *testing.T) {
		t.Parallel()
		for _, sample := range []string{
			"literal <<PII:foo:EMAIL:1>>",
			"literal <<PII_LIT:foo:EMAIL:1>>",
			"literal <<PII_LIT_:foo:EMAIL:1>>",
			"mix <<PII:a>> and <<PII_LIT:b>> and <<PII_LIT__:c>>",
		} {
			escaped := EscapeLiteralMarkers(sample)
			if got := RehydrateText(escaped, nil); got != sample {
				t.Fatalf("RehydrateText(%q) = %q, want %q", escaped, got, sample)
			}
			sr := NewStreamRehydrator(nil)
			var streamed strings.Builder
			for i := 0; i < len(escaped); i += 2 {
				streamed.WriteString(sr.WriteChunk(escaped[i:min(i+2, len(escaped))]))
			}
			streamed.WriteString(sr.Flush())
			if got := streamed.String(); got != sample {
				t.Fatalf("StreamRehydrator(%q) = %q, want %q", escaped, got, sample)
			}
		}
	})

	t.Run("map keys typed slices and NER model name", func(t *testing.T) {
		t.Parallel()
		var nerModel string
		var nerInput string
		edge := &stubLLM{
			name: "local-ner-slm",
			fn: func(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
				return func(yield func(*llm.LLMResponse, error) bool) {
					nerModel = req.Model
					nerInput = req.Contents[0].Parts[0].Text
					yield(&llm.LLMResponse{Content: llm.NewContentFromText(`["Dr. Evelyn"]`, llm.RoleModel)}, nil)
				}
			},
		}
		var wireArgs map[string]any
		inner := &stubLLM{
			name: "cloud",
			fn: func(_ context.Context, req *llm.LLMRequest, _ bool) iter.Seq2[*llm.LLMResponse, error] {
				return func(yield func(*llm.LLMResponse, error) bool) {
					wireArgs = req.Contents[0].Parts[0].FunctionCall.Args
					yield(&llm.LLMResponse{Content: llm.NewContentFromText("ok", llm.RoleModel)}, nil)
				}
			},
		}
		cfg := Default()
		cfg.EgressScrub = true
		cfg.LocalNEREnabled = true
		adapter, _ := NewScrubbingAdapter(&ScrubbingAdapterOptions{
			Inner:       inner,
			Config:      cfg,
			EgressZone:  model.EgressZoneCloud,
			EdgeAdapter: edge,
		})
		req := &llm.LLMRequest{
			Contents: []*llm.Content{
				{
					Role: llm.RoleModel,
					Parts: []*llm.Part{
						{
							FunctionCall: &llm.FunctionCall{
								ID:   "fc-1",
								Name: "local_note",
								Args: map[string]any{
									"alice@example.com": []string{"Dr. Evelyn", "bob@example.org"},
									"meta":              map[string]string{"owner_alice@example.com": "carol@example.net"},
								},
							},
						},
					},
				},
			},
		}
		for _, err := range adapter.GenerateContent(t.Context(), req, false) {
			if err != nil {
				t.Fatalf("GenerateContent: %v", err)
			}
		}
		if nerModel != "local-ner-slm" {
			t.Fatalf("nerReq.Model = %q, want local-ner-slm", nerModel)
		}
		if !strings.Contains(nerInput, "Dr. Evelyn") {
			t.Fatalf("expected NER input to include FunctionCall.Args, got %q", nerInput)
		}
		wireBytes, _ := json.Marshal(wireArgs)
		for _, leaked := range []string{"alice@example.com", "bob@example.org", "carol@example.net", "Dr. Evelyn"} {
			if strings.Contains(string(wireBytes), leaked) {
				t.Fatalf("leaked %q in scrubbed FunctionCall.Args: %s", leaked, string(wireBytes))
			}
		}
	})

	t.Run("edge triage rejects inactive device NaN confidence and failed onEvent does not poison seen", func(t *testing.T) {
		t.Parallel()
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		revokedAt := time.Now().UTC()
		revokedDev := &appdevice.Device{
			ID:           "dev-revoked",
			PublicKeyAlg: appdevice.KeyAlgEd25519,
			PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
			RevokedAt:    revokedAt,
		}
		svc := NewEdgeTriageService(nil, nil)
		if _, _, err := svc.VerifyAndIngest(t.Context(), revokedDev, &EdgeTriageResult{EventID: "e1", DeviceID: revokedDev.ID}); !fault.HasCode(err, ErrorCodeTriageInvalidPayload) {
			t.Fatalf("expected revoked device rejection, got %v", err)
		}

		activeDev := &appdevice.Device{
			ID:           "dev-active",
			PublicKeyAlg: appdevice.KeyAlgEd25519,
			PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
		}
		nanRes := &EdgeTriageResult{
			EventID:         "e-nan",
			DeviceID:        activeDev.ID,
			OccurredAt:      "2026-12-19T12:00:00Z",
			IntentClass:     "triage",
			Confidence:      math.NaN(),
			SummaryRedacted: "ok",
			LocalModelID:    "qwen3",
			SigAlg:          appdevice.KeyAlgEd25519,
			SignatureB64:    "AAAA",
		}
		if _, _, err := svc.VerifyAndIngest(t.Context(), activeDev, nanRes); !fault.HasCode(err, ErrorCodeTriageInvalidPayload) {
			t.Fatalf("expected NaN confidence rejection, got %v", err)
		}

		failOnce := true
		retrySvc := NewEdgeTriageService(nil, func(_ context.Context, _ EdgeTriageEvent) error {
			if failOnce {
				failOnce = false
				return errors.New("transient sink error")
			}
			return nil
		})
		goodRes := &EdgeTriageResult{
			EventID:         "e-retry",
			DeviceID:        activeDev.ID,
			OccurredAt:      "2026-12-19T12:00:00Z",
			IntentClass:     "triage",
			Confidence:      0.8,
			SummaryRedacted: "ok",
			LocalModelID:    "qwen3",
			SigAlg:          appdevice.KeyAlgEd25519,
		}
		goodRes.SignatureB64 = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, CanonicalEdgeTriageSigningPayload(goodRes)))
		if _, _, err := retrySvc.VerifyAndIngest(t.Context(), activeDev, goodRes); err == nil {
			t.Fatal("expected first attempt to fail on sink error")
		}
		if _, dup, err := retrySvc.VerifyAndIngest(t.Context(), activeDev, goodRes); err != nil || dup {
			t.Fatalf("expected retry after sink failure to succeed as non-duplicate, got dup=%v err=%v", dup, err)
		}
	})
}
