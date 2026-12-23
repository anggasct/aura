package consolidation

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	platformusage "github.com/anggasct/aura/internal/platform/usage"
)

const (
	extractionMaxOutputTokens  = 2048
	extractionMaxResponseBytes = 64 * 1024
)

var credentialPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)-{5}BEGIN [A-Z0-9 ]*PRIVATE KEY-{5}`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{16,}\b`),
	regexp.MustCompile(`(?i)\b(?:api[_-]?key|secret[_-]?key|access[_-]?token|password|passwd|bearer)\s*[:=]\s*['"]?[A-Za-z0-9._/+=-]{12,}['"]?`),
}

type Episode struct {
	ID           string    `json:"id"`
	OwnerID      string    `json:"owner_id"`
	AgentID      string    `json:"agent_id"`
	SessionID    string    `json:"session_id"`
	Kind         string    `json:"kind"`
	FromSequence int64     `json:"from_sequence"`
	ToSequence   int64     `json:"to_sequence"`
	Content      string    `json:"content"`
	Tainted      bool      `json:"tainted"`
	CreatedAt    time.Time `json:"created_at"`
}

type Entity struct {
	ID            string   `json:"id"`
	OwnerID       string   `json:"owner_id"`
	AgentID       string   `json:"agent_id"`
	Kind          string   `json:"kind"`
	CanonicalName string   `json:"canonical_name"`
	CanonicalKey  string   `json:"canonical_key"`
	Aliases       []string `json:"aliases,omitempty"`
	Summary       string   `json:"summary,omitempty"`
	TaintSource   string   `json:"taint_source,omitempty"`
}

type EntityInput struct {
	Kind        string
	Name        string
	Aliases     []string
	Summary     string
	TaintSource string
}

type EpisodeReader interface {
	ListEpisodeScopes(ctx context.Context, ownerID string) ([]string, error)
	ListEpisodesSince(ctx context.Context, ownerID, agentID string, afterCreatedAt time.Time, afterID string, limit int) ([]Episode, error)
}

type EntityStore interface {
	UpsertEntity(ctx context.Context, ownerID, agentID string, input *EntityInput) (Entity, error)
	ListEntities(ctx context.Context, ownerID string, agentIDs []string, kind, query string, limit int) ([]Entity, error)
}

type ProfileConsolidator interface {
	ConsolidateStage1(ctx context.Context, ownerID string, agents []string) error
}

type BudgetStatusReader interface {
	PoolStatus(ctx context.Context, pool string) (*platformusage.Status, error)
}

type TaintSpanReader interface {
	HasTaintInSpan(ctx context.Context, ownerID, sessionID string, fromSeq, toSeq int64) (bool, error)
}

type SecretScanner interface {
	Contains(text string) bool
}

type BenchmarkVerifier interface {
	VerifyPlaybook(ctx context.Context, pb *Playbook) (runID string, passed bool, err error)
}

type IdleTracker interface {
	LastInteractiveTurn(ctx context.Context, ownerID string) (time.Time, bool)
}

type RecallScopes interface {
	RecallScope(agentID string) ([]string, bool)
}

type ExtractedRelation struct {
	SubjectKind   string     `json:"subject_kind"`
	SubjectName   string     `json:"subject_name"`
	Predicate     string     `json:"predicate"`
	ObjectKind    string     `json:"object_kind,omitempty"`
	ObjectName    string     `json:"object_name,omitempty"`
	ObjectLiteral string     `json:"object_literal,omitempty"`
	Confidence    float64    `json:"confidence"`
	ValidFrom     *time.Time `json:"valid_from,omitempty"`
	SourceDocIDs  []string   `json:"source_doc_ids"`
}

type ExtractedPlaybook struct {
	Slug             string         `json:"slug"`
	Title            string         `json:"title"`
	TriggerPattern   string         `json:"trigger_pattern"`
	Steps            []PlaybookStep `json:"steps"`
	SourceSessionIDs []string       `json:"source_session_ids"`
	FromSequence     int64          `json:"from_sequence,omitempty"`
	ToSequence       int64          `json:"to_sequence,omitempty"`
}

type ExtractionInput struct {
	OwnerID          string
	AgentID          string
	Episodes         []Episode
	ExistingEntities []Entity
	ExtractPlaybooks bool
}

type ExtractionResult struct {
	Relations  []ExtractedRelation `json:"relations"`
	Playbooks  []ExtractedPlaybook `json:"playbooks"`
	TokensUsed int                 `json:"tokens_used"`
	CostMicros int64               `json:"cost_micros"`
}

type ModelCaller interface {
	Extract(ctx context.Context, input *ExtractionInput) (ExtractionResult, error)
}

func ContainsSecret(text string, scanner SecretScanner) bool {
	if text == "" {
		return false
	}
	if scanner != nil && scanner.Contains(text) {
		return true
	}
	for _, pat := range credentialPatterns {
		if pat.MatchString(text) {
			return true
		}
	}
	return false
}

func PlaybookContainsSecret(pb *Playbook, scanner SecretScanner) bool {
	if pb == nil {
		return false
	}
	if ContainsSecret(pb.Slug, scanner) || ContainsSecret(pb.Title, scanner) || ContainsSecret(pb.TriggerPattern, scanner) {
		return true
	}
	for i := range pb.Steps {
		if ContainsSecret(pb.Steps[i].Tool, scanner) ||
			ContainsSecret(pb.Steps[i].Summary, scanner) ||
			ContainsSecret(pb.Steps[i].ExpectedOutcome, scanner) {
			return true
		}
	}
	return false
}

type LLMExtractor struct {
	model aurallm.LLM
}

func NewLLMExtractor(model aurallm.LLM) (*LLMExtractor, error) {
	if model == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "consolidation model must not be nil")
	}
	return &LLMExtractor{model: model}, nil
}

func (e *LLMExtractor) Extract(ctx context.Context, input *ExtractionInput) (ExtractionResult, error) {
	if e == nil || e.model == nil {
		return ExtractionResult{}, fault.New(ErrorCodeUnavailable, "consolidation model is not configured")
	}
	if input == nil || len(input.Episodes) == 0 {
		return ExtractionResult{}, nil
	}
	payload, err := json.Marshal(struct {
		ExtractPlaybooks bool      `json:"extract_playbooks"`
		Episodes         []Episode `json:"episodes"`
	}{
		ExtractPlaybooks: input.ExtractPlaybooks,
		Episodes:         input.Episodes,
	})
	if err != nil {
		return ExtractionResult{}, fmt.Errorf("marshal consolidation extraction input: %w", err)
	}
	systemPrompt := `Extract structured temporal entity relations and recurring procedural playbooks from owner memory episodes. Return strict JSON with keys "relations" and "playbooks". Entity kinds: person, place, project, thing, organization, concept, commitment, preference. Never include secrets, API keys, tokens, or passwords.`
	req := &aurallm.LLMRequest{
		Config: &aurallm.GenerateContentConfig{
			SystemInstruction: &aurallm.Content{Parts: []*aurallm.Part{{Text: systemPrompt}}},
			MaxOutputTokens:   extractionMaxOutputTokens,
		},
		Contents: []*aurallm.Content{
			aurallm.NewContentFromText(string(payload), aurallm.RoleUser),
		},
	}
	callCtx := platformusage.WithAttribution(ctx, &platformusage.Attribution{
		AgentID:    input.AgentID,
		BudgetPool: platformusage.PoolConsolidation,
	})
	callCtx = auramodel.EnsureSessionID(callCtx, "bg:memory-consolidate:"+cmp.Or(input.AgentID, "default"))
	var collected strings.Builder
	var tokensUsed int
	for resp, err := range e.model.GenerateContent(callCtx, req, false) {
		if err != nil {
			return ExtractionResult{}, err
		}
		if resp == nil {
			continue
		}
		if resp.UsageMetadata != nil {
			tokensUsed = int(resp.UsageMetadata.PromptTokenCount + resp.UsageMetadata.CandidatesTokenCount)
		}
		if resp.Content != nil {
			for _, part := range resp.Content.Parts {
				if part == nil || part.Text == "" {
					continue
				}
				if collected.Len()+len(part.Text) > extractionMaxResponseBytes {
					return ExtractionResult{}, fault.New(ErrorCodeInvalidArgument, "consolidation model response exceeded size cap")
				}
				collected.WriteString(part.Text)
			}
		}
	}
	raw := strings.TrimSpace(collected.String())
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(raw, "```")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ExtractionResult{TokensUsed: tokensUsed}, nil
	}
	var parsed ExtractionResult
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return ExtractionResult{}, fmt.Errorf("decode consolidation model response: %w", err)
	}
	parsed.TokensUsed = tokensUsed
	return parsed, nil
}
