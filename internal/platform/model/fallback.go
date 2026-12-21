package model

import (
	"context"
	"errors"
	"fmt"
	"github.com/anggasct/aura/internal/platform/llm"
	"iter"
	"log/slog"
	"maps"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/usage"
)

type AdapterResolver interface {
	GetAdapter(name string) (llm.LLM, error)
}

type MapAdapterResolver map[string]llm.LLM

func (m MapAdapterResolver) GetAdapter(name string) (llm.LLM, error) {
	a, ok := m[name]
	if !ok || a == nil {
		return nil, newError(ErrorCodeNotFound, name, "", fmt.Sprintf("adapter %q not found", name))
	}
	return a, nil
}

type candidateAttemptError struct {
	Candidate string
	Class     ErrorClass
	Err       error
}

type FallbackAdapter struct {
	name        string
	route       ModelRoute
	definitions map[string]Definition
	providers   map[string]ProviderPreset
	circuits    *CircuitManager
	resolver    AdapterResolver
	logger      *slog.Logger
	prices      *usage.PriceRegistry
	vision      *VisionPolicy
}

func NewFallbackAdapter(name string, route ModelRoute, definitions map[string]Definition, circuits *CircuitManager, resolver AdapterResolver) *FallbackAdapter {
	return &FallbackAdapter{
		name:        name,
		route:       route,
		definitions: definitions,
		circuits:    circuits,
		resolver:    resolver,
	}
}

func (f *FallbackAdapter) WithPrices(prices *usage.PriceRegistry) *FallbackAdapter {
	f.prices = prices
	return f
}

func (f *FallbackAdapter) WithLogger(logger *slog.Logger) *FallbackAdapter {
	f.logger = logger
	return f
}

func (f *FallbackAdapter) WithVisionPolicy(policy *VisionPolicy) *FallbackAdapter {
	f.vision = policy
	return f
}

func (f *FallbackAdapter) WithProviders(providers map[string]ProviderPreset) *FallbackAdapter {
	f.providers = providers
	return f
}

func (f *FallbackAdapter) circuitKeyFor(candidate string, def *Definition) string {
	baseURL := def.BaseURL
	models := Config{Providers: f.providers}
	if resolved, err := models.ResolveDefinition(def); err == nil {
		baseURL = resolved.BaseURL
	}
	return FormatCircuitKey(candidate, baseURL)
}

func (f *FallbackAdapter) costMicrosFor(definitionID string, u *usage.Usage) int64 {
	if u == nil || *u == (usage.Usage{}) {
		return 0
	}
	if f.prices != nil {
		price, err := f.prices.At(definitionID, "USD", time.Now())
		if err == nil && price != nil {
			return price.CostMicros(u)
		}
	}
	if def, ok := f.definitions[definitionID]; ok {
		if price, hasPrice := PriceFromCapabilities(definitionID, &def.Capabilities); hasPrice {
			return price.CostMicros(u)
		}
	}
	return 0
}

func (f *FallbackAdapter) recordCost(ctx context.Context, budget *InvocationBudget, definitionID string, resp *llm.LLMResponse) error {
	if budget == nil || resp == nil || resp.UsageMetadata == nil {
		return nil
	}
	cost := f.costMicrosFor(definitionID, &usage.Usage{
		InputTokens:      int64(resp.UsageMetadata.PromptTokenCount),
		OutputTokens:     int64(resp.UsageMetadata.CandidatesTokenCount),
		CacheTokens:      int64(resp.UsageMetadata.CachedContentTokenCount),
		CacheWriteTokens: int64(resp.UsageMetadata.CacheCreationTokenCount),
		ReasoningTokens:  int64(resp.UsageMetadata.ThoughtsTokenCount),
	})
	if cost <= 0 {
		return nil
	}
	return budget.RecordCostMicros(ctx, cost)
}

func stampCandidateResponse(resp *llm.LLMResponse, candidate, modelName string) *llm.LLMResponse {
	if resp == nil {
		return nil
	}
	cloned := *resp
	meta := make(map[string]any, len(resp.CustomMetadata)+1)
	maps.Copy(meta, resp.CustomMetadata)
	meta["model_definition_id"] = candidate
	cloned.CustomMetadata = meta
	if cloned.ModelVersion == "" && modelName != "" {
		cloned.ModelVersion = modelName
	}
	return &cloned
}

func (f *FallbackAdapter) Name() string {
	return f.name
}

func (f *FallbackAdapter) Capabilities() (Capabilities, bool) {
	if f == nil {
		return Capabilities{}, false
	}
	return routeCapabilities(f.route, f.definitions)
}

func (f *FallbackAdapter) SupportsVision() bool {
	if f == nil {
		return false
	}
	return routeSupportsVision(f.route, f.definitions)
}

func routeSupportsVision(route ModelRoute, definitions map[string]Definition) bool {
	for _, candidate := range route.Candidates {
		if def, ok := definitions[candidate]; ok && def.Capabilities.Vision {
			return true
		}
	}
	return false
}

func routeCapabilities(route ModelRoute, definitions map[string]Definition) (Capabilities, bool) {
	if len(route.Candidates) == 0 {
		return Capabilities{}, false
	}
	var merged Capabilities
	for i, candidate := range route.Candidates {
		def, ok := definitions[candidate]
		if !ok || def.Capabilities.ContextTokens <= 0 {
			return Capabilities{}, false
		}
		caps := def.Capabilities
		tokenizer := strings.TrimSpace(caps.Tokenizer)
		if i == 0 {
			merged = caps
			merged.Tokenizer = tokenizer
			continue
		}
		merged.Streaming = merged.Streaming && caps.Streaming
		merged.Tools = merged.Tools && caps.Tools
		merged.DeferredTools = merged.DeferredTools && caps.DeferredTools
		merged.StructuredOutput = merged.StructuredOutput && caps.StructuredOutput
		merged.Vision = merged.Vision && caps.Vision
		merged.Audio = merged.Audio && caps.Audio
		merged.Reasoning = merged.Reasoning && caps.Reasoning
		merged.UsageReporting = merged.UsageReporting && caps.UsageReporting
		merged.ContextTokens = min(merged.ContextTokens, caps.ContextTokens)
		if merged.Tokenizer != tokenizer {
			merged.Tokenizer = ""
		}
	}
	return merged, true
}

func (f *FallbackAdapter) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		reqCtx := ctx
		budget := BudgetFromContext(ctx)
		if budget == nil {
			var bErr error
			maxAttempts := f.route.MaxProviderAttempts
			if maxAttempts <= 0 {
				maxAttempts = DefaultModelRouteMaxProviderAttempts
			}
			delayBudget := time.Duration(f.route.RetryDelayBudget)
			if delayBudget <= 0 {
				delayBudget = DefaultModelRouteRetryDelayBudget
			}
			budget, bErr = NewInvocationBudget(BudgetParams{
				MaxAttempts:      maxAttempts,
				RetryDelayBudget: delayBudget,
				CostCeilingUSD:   f.route.CostBudgetUSD,
			})
			if bErr != nil {
				yield(nil, bErr)
				return
			}
			reqCtx = WithInvocationBudget(ctx, budget)
		}

		reqPredicate := PredicateForRequest(req)
		var candidateErrors []candidateAttemptError

		var reqImages []VisionImage
		if PredicateVisionImages(req) {
			var err error
			reqImages, err = collectVisionImages(req.Contents)
			if err != nil {
				yield(nil, err)
				return
			}
			if f.vision == nil {
				yield(nil, newError(ErrorCodeProtocolInvalid, "", "", "image input is not enabled"))
				return
			}
			if err := f.vision.CheckGlobalPreStore(reqImages); err != nil {
				yield(nil, err)
				return
			}
		}

		for _, candidate := range f.route.Candidates {
			if err := budget.CheckActive(reqCtx); err != nil {
				yield(nil, err)
				return
			}
			if err := budget.CanAttempt(reqCtx); err != nil {
				yield(nil, err)
				return
			}

			def, ok := f.definitions[candidate]
			if !ok {
				if f.logger != nil {
					f.logger.WarnContext(reqCtx, "model candidate not found in definitions",
						"route", f.name,
						"candidate", candidate,
						"decision", "unknown_definition",
					)
				}
				candidateErrors = append(candidateErrors, candidateAttemptError{
					Candidate: candidate,
					Class:     ErrorClassInvalidRequest,
					Err:       newError(ErrorCodeNotFound, candidate, "", fmt.Sprintf("unknown model definition %q", candidate)),
				})
				continue
			}

			if err := ValidateCandidate(candidate, &def, &reqPredicate); err != nil {
				if f.logger != nil {
					f.logger.WarnContext(reqCtx, "model candidate capability mismatch",
						"route", f.name,
						"candidate", candidate,
						"decision", "capability_unsupported",
					)
				}
				candidateErrors = append(candidateErrors, candidateAttemptError{
					Candidate: candidate,
					Class:     ErrorClassUnsupported,
					Err:       err,
				})
				continue
			}

			circuitKey := f.circuitKeyFor(candidate, &def)
			if f.circuits != nil {
				allowed, _ := f.circuits.Allow(circuitKey)
				if !allowed {
					if f.logger != nil {
						f.logger.WarnContext(reqCtx, "model candidate circuit open",
							"route", f.name,
							"candidate", candidate,
							"decision", "circuit_open",
						)
					}
					candidateErrors = append(candidateErrors, candidateAttemptError{
						Candidate: candidate,
						Class:     ErrorClassOverloaded,
						Err:       newError(ErrorCodeOverloaded, candidate, "", fmt.Sprintf("circuit open for candidate %q", candidate)),
					})
					continue
				}
			}

			adapter, err := f.resolver.GetAdapter(candidate)
			if err != nil {
				if f.logger != nil {
					f.logger.WarnContext(reqCtx, "model adapter resolution failed",
						"route", f.name,
						"candidate", candidate,
						"decision", "adapter_unresolved",
					)
				}
				candidateErrors = append(candidateErrors, candidateAttemptError{
					Candidate: candidate,
					Class:     ErrorClassInvalidRequest,
					Err:       err,
				})
				continue
			}

			clonedReq := CloneCanonicalRequest(req)
			if clonedReq != nil && def.Model != "" {
				clonedReq.Model = def.Model
			}

			if !stream {
				var response *llm.LLMResponse
				var attemptErr error
				for resp, err := range adapter.GenerateContent(reqCtx, clonedReq, false) {
					if err != nil {
						attemptErr = err
						break
					}
					response = resp
				}

				if attemptErr != nil {
					class := ClassifyError(attemptErr)
					if f.circuits != nil {
						f.circuits.RecordFailure(reqCtx, circuitKey, class)
					}
					if f.logger != nil {
						f.logger.WarnContext(reqCtx, "model candidate attempt failed",
							"route", f.name,
							"candidate", candidate,
							"error_class", string(class),
						)
					}
					candidateErrors = append(candidateErrors, candidateAttemptError{
						Candidate: candidate,
						Class:     class,
						Err:       attemptErr,
					})
					if class.FallbackEligible() || isVisionBudgetError(attemptErr) {
						continue
					}
					_ = f.recordCost(reqCtx, budget, candidate, response)
					yield(nil, attemptErr)
					return
				}

				if f.circuits != nil {
					f.circuits.RecordSuccess(reqCtx, circuitKey)
				}
				if err := f.recordCost(reqCtx, budget, candidate, response); err != nil {
					yield(nil, err)
					return
				}
				yield(stampCandidateResponse(response, candidate, def.Model), nil)
				return
			}

			boundaryCrossed := false
			var streamErr error
			aborted := false
			costRecorded := false
			var streamFinal *llm.LLMResponse

			for resp, err := range adapter.GenerateContent(reqCtx, clonedReq, true) {
				if err != nil {
					streamErr = err
					break
				}
				stamped := stampCandidateResponse(resp, candidate, def.Model)
				if stamped != nil {
					streamFinal = stamped
					if !stamped.Partial && !costRecorded && stamped.UsageMetadata != nil {
						if costErr := f.recordCost(reqCtx, budget, candidate, stamped); costErr != nil {
							if f.circuits != nil {
								f.circuits.RecordSuccess(reqCtx, circuitKey)
							}
							yield(nil, costErr)
							return
						}
						costRecorded = true
					}
				}
				boundaryCrossed = true
				if !yield(stamped, nil) {
					aborted = true
					break
				}
			}

			if aborted {
				if !costRecorded {
					_ = f.recordCost(reqCtx, budget, candidate, streamFinal)
				}
				return
			}

			if streamErr != nil {
				if boundaryCrossed {
					if f.circuits != nil && !errors.Is(streamErr, context.Canceled) && !errors.Is(reqCtx.Err(), context.Canceled) {
						f.circuits.RecordFailure(reqCtx, circuitKey, ClassifyError(streamErr))
					}
					if f.logger != nil {
						f.logger.ErrorContext(reqCtx, "model stream interrupted after observable output",
							"route", f.name,
							"candidate", candidate,
							"decision", "fallback_boundary",
						)
					}
					if !costRecorded {
						_ = f.recordCost(reqCtx, budget, candidate, streamFinal)
					}
					boundaryErr := newError(
						ErrorCodeFallbackBoundary,
						candidate,
						"",
						fmt.Sprintf("model stream interrupted after observable output emitted: %v", streamErr),
					)
					yield(nil, boundaryErr)
					return
				}

				class := ClassifyError(streamErr)
				if f.circuits != nil {
					f.circuits.RecordFailure(reqCtx, circuitKey, class)
				}
				if f.logger != nil {
					f.logger.WarnContext(reqCtx, "model candidate stream attempt failed",
						"route", f.name,
						"candidate", candidate,
						"error_class", string(class),
					)
				}
				candidateErrors = append(candidateErrors, candidateAttemptError{
					Candidate: candidate,
					Class:     class,
					Err:       streamErr,
				})
				if class.FallbackEligible() || isVisionBudgetError(streamErr) {
					continue
				}
				yield(nil, streamErr)
				return
			}

			if f.circuits != nil {
				f.circuits.RecordSuccess(reqCtx, circuitKey)
			}
			if !costRecorded {
				if err := f.recordCost(reqCtx, budget, candidate, streamFinal); err != nil {
					yield(nil, err)
					return
				}
			}
			return
		}

		if len(reqImages) > 0 {
			if err := mapVisionExhaustion(f.name, candidateErrors); err != nil {
				decision := "capability_unsupported"
				if code, ok := fault.CodeOf[ErrorCode](err); ok {
					decision = string(code)
				}
				if f.logger != nil {
					f.logger.ErrorContext(reqCtx, "model vision candidate chain exhausted",
						"route", f.name,
						"decision", decision,
					)
				}
				yield(nil, err)
				return
			}
		}
		var parts []string
		for _, ce := range candidateErrors {
			parts = append(parts, fmt.Sprintf("%s (%s)", ce.Candidate, ce.Class))
		}
		summary := strings.Join(parts, ", ")
		if summary == "" {
			summary = "no candidates available"
		}
		if f.logger != nil {
			f.logger.ErrorContext(reqCtx, "model candidate chain exhausted",
				"route", f.name,
				"decision", "exhausted",
				"summary", summary,
			)
		}
		exhaustedErr := newError(
			ErrorCodeFallbackExhausted,
			f.name,
			"",
			"all candidate models exhausted: "+summary,
		)
		yield(nil, exhaustedErr)
	}
}
