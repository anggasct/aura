package profile

import (
	stdcontext "context"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

type SessionTaintAtReader interface {
	SessionTaintAt(ctx stdcontext.Context, sessionID string, atSequence uint64, principalID string) (turn.TaintMark, bool, error)
}

type ModelProducer struct {
	Provider     string
	Model        string
	ModelVersion string
}

type ExtractSource struct {
	Sequence uint64
	EventID  string
	Text     string
}

type ExistingFact struct {
	Category   string
	Key        string
	Value      string
	Status     string
	ValidFrom  string
	ValidUntil string
}

type ExtractRequest struct {
	SessionID       string
	Task            string
	Prompt          string
	ReferenceDate   time.Time
	ExistingFacts   []ExistingFact
	Sources         []ExtractSource
	MaxOutputTokens int
}

type ExtractResult struct {
	Text     string
	Producer ModelProducer
}

type ModelCaller interface {
	Extract(ctx stdcontext.Context, req *ExtractRequest) (*ExtractResult, error)
}

type JobEvent struct {
	ID       string
	Sequence uint64
	Text     string
}

type Job struct {
	OwnerID   string
	AgentID   string
	SessionID string
	Events    []JobEvent
}

type queuedJob struct {
	job        Job
	enqueuedAt time.Time
}

type JobOutcome struct {
	Accepted int
	Screened int
	Skipped  int
	Attempt  int
	Dropped  bool
	Failed   bool
}

type Extractor struct {
	service         *Service
	caller          ModelCaller
	scanner         SecretScanner
	task            string
	prompt          string
	promptVersion   string
	promptDigest    string
	maxOutputTokens int
	queue           chan queuedJob
	logger          *slog.Logger
	dropped         atomic.Int64
	observer        Observer
	taintReader     SessionTaintAtReader
}

type ExtractorOption func(*Extractor)

func WithObserver(observer Observer) ExtractorOption {
	return func(e *Extractor) {
		e.observer = observer
	}
}

func WithTaintReader(reader SessionTaintAtReader) ExtractorOption {
	return func(e *Extractor) {
		e.taintReader = reader
	}
}

func NewExtractor(service *Service, caller ModelCaller, scanner SecretScanner, task, promptVersion string, maxOutputTokens, queueCapacity int, logger *slog.Logger, opts ...ExtractorOption) (*Extractor, error) {
	if service == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "service must not be nil")
	}
	if caller == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "caller must not be nil")
	}
	if scanner == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "scanner must not be nil")
	}
	if strings.TrimSpace(task) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "extraction task must not be empty")
	}
	if maxOutputTokens <= 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "output bound must be positive")
	}
	if queueCapacity <= 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "queue capacity must be positive")
	}
	if logger == nil {
		logger = slog.Default()
	}
	prompt, err := ExtractPrompt(promptVersion, maxOutputTokens)
	if err != nil {
		return nil, err
	}
	extractor := &Extractor{
		service:         service,
		caller:          caller,
		scanner:         scanner,
		task:            task,
		prompt:          prompt,
		promptVersion:   promptVersion,
		promptDigest:    ValueDigest(prompt),
		maxOutputTokens: maxOutputTokens,
		queue:           make(chan queuedJob, queueCapacity),
		logger:          logger,
	}
	for _, opt := range opts {
		opt(extractor)
	}
	return extractor, nil
}

func (e *Extractor) QueueDepth() int {
	return len(e.queue)
}

func (e *Extractor) DroppedJobs() int64 {
	return e.dropped.Load()
}

func (e *Extractor) Enqueue(ctx stdcontext.Context, job Job) error {
	if strings.TrimSpace(job.OwnerID) == "" || strings.TrimSpace(job.SessionID) == "" || len(job.Events) == 0 {
		return fault.New(ErrorCodeInvalidArgument, "extraction job is not complete")
	}
	seen := make(map[uint64]bool, len(job.Events))
	for _, event := range job.Events {
		if strings.TrimSpace(event.ID) == "" || event.Sequence == 0 {
			return fault.New(ErrorCodeInvalidArgument, "extraction job carries an unidentified event")
		}
		if seen[event.Sequence] {
			return fault.New(ErrorCodeInvalidArgument, "extraction job carries a duplicate sequence")
		}
		seen[event.Sequence] = true
	}
	ticket := queuedJob{job: job, enqueuedAt: time.Now().UTC()}
	if ctx == nil {
		return fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	select {
	case e.queue <- ticket:
		return nil
	default:
		e.dropped.Add(1)
		observeWith(ctx, e.observer, &Observation{
			Kind:   ObserveExtraction,
			Result: ResultDropped,
		})
		e.logger.WarnContext(ctx, "profile extraction queue is full", "component", "profile")
		return fault.New(ErrorCodeProfileUnavailable, "extraction queue is full")
	}
}

func (e *Extractor) Run(ctx stdcontext.Context) {
	if ctx == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			pending := len(e.queue)
			if pending > 0 {
				e.logger.WarnContext(ctx, "profile extraction stops with pending jobs", "component", "profile", "pending", pending)
			}
			return
		case ticket := <-e.queue:
			queueAge := time.Since(ticket.enqueuedAt)
			if queueAge < 0 {
				queueAge = 0
			}
			e.handle(ctx, ticket.job, queueAge)
		}
	}
}

func (e *Extractor) handle(ctx stdcontext.Context, job Job, queueAge time.Duration) {
	outcome := JobOutcome{}
	sources, bySequence := boundSources(job.Events)
	now := time.Now().UTC()
	agentID := normalizeAgentID(job.AgentID)
	existingFacts := e.loadExistingFacts(ctx, job.OwnerID, agentID, now)
	result, attempts, err := e.callWithRetry(ctx, job.SessionID, now, sources, existingFacts)
	outcome.Attempt = attempts
	if err != nil {
		outcome.Failed = true
		e.logger.WarnContext(ctx, "profile extraction failed", "component", "profile")
		e.finish(ctx, outcome, ResultFailed, queueAge)
		return
	}
	if strings.TrimSpace(result.Producer.Model) == "" {
		outcome.Failed = true
		e.finish(ctx, outcome, ResultFailed, queueAge)
		return
	}
	candidates, err := ParseCandidates(result.Text)
	if err != nil {
		outcome.Failed = true
		e.logger.WarnContext(ctx, "profile extraction parse failed", "component", "profile")
		e.finish(ctx, outcome, ResultParseFailed, queueAge)
		return
	}
	now = time.Now().UTC()
	for i := range candidates {
		candidate := &candidates[i]
		candidate.Category = NormalizeDerivedCategory(candidate.Category, candidate.Key, candidate.Value)
		if reason := DerivedSensitiveReason(candidate.Category, candidate.Key, candidate.Value, e.scanner); reason != "" {
			outcome.Screened++
			continue
		}
		if reason := DerivedMetaArtifactReason(candidate.Category, candidate.Key, candidate.Value); reason != "" {
			outcome.Screened++
			continue
		}
		if err := checkProposal(job.OwnerID, candidate.Category, candidate.Key, candidate.Value); err != nil {
			outcome.Skipped++
			continue
		}
		validatedSentence, validSentence := ValidateSentence(candidate.Key, candidate.Value, candidate.Sentence, candidate.ValueTranslation)
		sentenceLang := ""
		if validSentence {
			sentenceLang = normalizeSentenceLang(candidate.SentenceLang)
		} else {
			validatedSentence = ""
		}
		evidence := 0
		for _, sequence := range candidate.Sources {
			event, ok := bySequence[sequence]
			if !ok {
				continue
			}
			taintSource := e.taintSourceAt(ctx, job.SessionID, event.Sequence, job.OwnerID)
			_, err := e.service.ProposeTemporalFact(ctx, &TemporalProposal{
				OwnerID:      job.OwnerID,
				AgentID:      agentID,
				Category:     candidate.Category,
				Key:          candidate.Key,
				Value:        candidate.Value,
				Sentence:     validatedSentence,
				SentenceLang: sentenceLang,
				ValidFrom:    candidate.ValidFrom,
				ValidUntil:   candidate.ValidUntil,
				Entities:     candidate.Entities,
				Evidence: &Evidence{
					SourceEventID: event.ID,
					SourceDigest:  ValueDigest(event.Text),
					Provider:      result.Producer.Provider,
					Model:         result.Producer.Model,
					ModelVersion:  result.Producer.ModelVersion,
					PromptVersion: e.promptVersion,
					PromptDigest:  e.promptDigest,
					TaintSource:   taintSource,
					ObservedAt:    now,
				},
			}, now)
			if err != nil {
				if fault.HasCode(err, ErrorCodeProfileConflict) {
					continue
				}
				break
			}
			evidence++
		}
		if evidence > 0 {
			outcome.Accepted++
		} else {
			outcome.Skipped++
		}
	}
	e.finish(ctx, outcome, ResultCompleted, queueAge)
}

func (e *Extractor) taintSourceAt(ctx stdcontext.Context, sessionID string, sequence uint64, ownerID string) string {
	if e == nil || e.taintReader == nil {
		return ""
	}
	mark, tainted, err := e.taintReader.SessionTaintAt(ctx, sessionID, sequence, ownerID)
	if err != nil {
		return turn.TaintMark{Source: turn.TaintSourceLegacy}.Label()
	}
	if !tainted {
		return ""
	}
	return mark.Label()
}

func (e *Extractor) loadExistingFacts(ctx stdcontext.Context, ownerID, agentID string, now time.Time) []ExistingFact {
	scope := []string{normalizeAgentID(agentID)}
	actives, err := e.service.ListFactsScoped(ctx, ownerID, scope, StatusActive, "", existingContextListLimit)
	if err != nil {
		e.logger.WarnContext(ctx, "profile existing active fact load failed", "component", "profile", "error", err)
		actives = nil
	}
	candidates, err := e.service.ListFactsScoped(ctx, ownerID, scope, StatusCandidate, "", existingContextListLimit)
	if err != nil {
		e.logger.WarnContext(ctx, "profile existing candidate fact load failed", "component", "profile", "error", err)
		candidates = nil
	}
	return boundExistingFacts(actives, candidates, e.scanner, now)
}

func boundExistingFacts(actives, candidates []Fact, scanner SecretScanner, now time.Time) []ExistingFact {
	prioritized := collectPrioritizedFacts(actives, candidates)
	if len(prioritized) == 0 {
		return nil
	}
	out := make([]ExistingFact, 0, min(len(prioritized), maxExistingContextFacts))
	usedRunes := utf8.RuneCountInString(existingFactsBlockHeader) + utf8.RuneCountInString(existingFactsBlockFooter)
	for _, fact := range prioritized {
		if len(out) >= maxExistingContextFacts {
			break
		}
		if !fact.ValidAt(now) {
			continue
		}
		if SensitiveReason(fact.Category, fact.Key, fact.Value, scanner) != "" {
			continue
		}
		item := ExistingFact{
			Category: fact.Category,
			Key:      fact.Key,
			Value:    fact.Value,
			Status:   fact.Status,
		}
		if fact.ValidFrom != nil {
			item.ValidFrom = fact.ValidFrom.UTC().Format("2006-01-02")
		}
		if fact.ValidUntil != nil {
			item.ValidUntil = fact.ValidUntil.UTC().Format("2006-01-02")
		}
		cost := existingFactRunes(&item)
		if usedRunes+cost > maxExistingContextRunes {
			continue
		}
		usedRunes += cost
		out = append(out, item)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func existingFactRunes(fact *ExistingFact) int {
	if fact == nil {
		return 0
	}
	return utf8.RuneCountInString(formatExistingFactLine(fact))
}

func (e *Extractor) callWithRetry(ctx stdcontext.Context, sessionID string, refDate time.Time, sources []ExtractSource, existingFacts []ExistingFact) (*ExtractResult, int, error) {
	var err error
	var result *ExtractResult
	attempts := 0
	for attempt := 1; attempt <= extractorMaxAttempts; attempt++ {
		attempts = attempt
		result, err = e.caller.Extract(ctx, &ExtractRequest{
			SessionID:       sessionID,
			Task:            e.task,
			Prompt:          e.prompt,
			ReferenceDate:   refDate,
			ExistingFacts:   existingFacts,
			Sources:         sources,
			MaxOutputTokens: e.maxOutputTokens,
		})
		if err == nil && result != nil {
			return result, attempts, nil
		}
		if ctx.Err() != nil {
			return nil, attempts, ctx.Err()
		}
		if attempt < extractorMaxAttempts {
			timer := time.NewTimer(time.Duration(attempt) * 50 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, attempts, ctx.Err()
			case <-timer.C:
			}
		}
	}
	if err == nil {
		return nil, attempts, fault.New(ErrorCodeProfileUnavailable, "extractor returned no result")
	}
	return nil, attempts, err
}

func boundSources(events []JobEvent) (sources []ExtractSource, bySequence map[uint64]JobEvent) {
	bySequence = make(map[uint64]JobEvent, len(events))
	sources = make([]ExtractSource, 0, len(events))
	total := 0
	for _, event := range events {
		text := truncateSource(event.Text, maxSourceEventChars)
		if total+len(text) > maxSourceTotalChars {
			continue
		}
		total += len(text)
		bySequence[event.Sequence] = event
		sources = append(sources, ExtractSource{Sequence: event.Sequence, EventID: event.ID, Text: text})
	}
	return sources, bySequence
}

func (e *Extractor) finish(ctx stdcontext.Context, outcome JobOutcome, result string, queueAge time.Duration) {
	e.logger.DebugContext(ctx, "profile extraction job done",
		"component", "profile",
		"accepted", outcome.Accepted,
		"screened", outcome.Screened,
		"skipped", outcome.Skipped,
		"attempt", outcome.Attempt,
		"failed", outcome.Failed,
	)
	observeWith(ctx, e.observer, &Observation{
		Kind:     ObserveExtraction,
		Result:   result,
		QueueAge: queueAge,
		Accepted: outcome.Accepted,
		Screened: outcome.Screened,
		Skipped:  outcome.Skipped,
	})
}
