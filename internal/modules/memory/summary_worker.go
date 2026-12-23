package memory

import (
	"cmp"
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
)

const (
	summaryWorkerQueueCapacity = 64
	defaultSummaryJobTimeout   = 60 * time.Second
)

type SummaryEnqueuer interface {
	Enqueue(principalID, sessionID string) bool
}

type summaryJob struct {
	principalID string
	sessionID   string
}

type SummaryWorker struct {
	service      *Service
	summaryModel *SummaryModel
	summarizer   Summarizer
	resolver     func(context.Context) (*SummaryModel, Summarizer)
	logger       *slog.Logger
	capacity     int
	jobTimeout   time.Duration

	mu       sync.Mutex
	queue    []summaryJob
	pending  map[summaryJob]struct{}
	inFlight map[summaryJob]struct{}
	requeue  map[summaryJob]struct{}
	notify   chan struct{}
}

func NewSummaryWorker(service *Service, summaryModel *SummaryModel, summarizer Summarizer, logger *slog.Logger) (*SummaryWorker, error) {
	if service == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory service must not be nil")
	}
	if summaryModel == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory summary model must not be nil")
	}
	if summarizer == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory summarizer must not be nil")
	}
	return &SummaryWorker{
		service:      service,
		summaryModel: summaryModel,
		summarizer:   summarizer,
		logger:       logger,
		capacity:     summaryWorkerQueueCapacity,
		jobTimeout:   defaultSummaryJobTimeout,
		pending:      make(map[summaryJob]struct{}),
		inFlight:     make(map[summaryJob]struct{}),
		requeue:      make(map[summaryJob]struct{}),
		notify:       make(chan struct{}, 1),
	}, nil
}

func NewDynamicSummaryWorker(service *Service, resolver func(context.Context) (*SummaryModel, Summarizer), logger *slog.Logger) (*SummaryWorker, error) {
	if service == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory service must not be nil")
	}
	if resolver == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "memory summary resolver must not be nil")
	}
	return &SummaryWorker{
		service:    service,
		resolver:   resolver,
		logger:     logger,
		capacity:   summaryWorkerQueueCapacity,
		jobTimeout: defaultSummaryJobTimeout,
		pending:    make(map[summaryJob]struct{}),
		inFlight:   make(map[summaryJob]struct{}),
		requeue:    make(map[summaryJob]struct{}),
		notify:     make(chan struct{}, 1),
	}, nil
}

func (w *SummaryWorker) Enqueue(principalID, sessionID string) bool {
	if w == nil {
		return false
	}
	job := summaryJob{
		principalID: strings.TrimSpace(principalID),
		sessionID:   strings.TrimSpace(sessionID),
	}
	if job.principalID == "" || job.sessionID == "" {
		return false
	}
	w.mu.Lock()
	if _, exists := w.pending[job]; exists {
		w.mu.Unlock()
		return true
	}
	if _, running := w.inFlight[job]; running {
		w.requeue[job] = struct{}{}
		w.mu.Unlock()
		return true
	}
	if len(w.queue) >= w.capacity {
		w.mu.Unlock()
		return false
	}
	w.queue = append(w.queue, job)
	w.pending[job] = struct{}{}
	w.mu.Unlock()
	w.signal()
	return true
}

func (w *SummaryWorker) Run(ctx context.Context) error {
	if w == nil {
		return fault.New(ErrorCodeInvalidArgument, "memory summary worker must not be nil")
	}
	if ctx == nil {
		return fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		job, ok := w.pop()
		if !ok {
			select {
			case <-ctx.Done():
				return nil
			case <-w.notify:
				continue
			}
		}
		w.execute(ctx, job)
	}
}

func (w *SummaryWorker) execute(ctx context.Context, job summaryJob) {
	defer w.complete(job)
	jobCtx, cancel := context.WithTimeout(ctx, w.jobTimeout)
	defer cancel()
	jobCtx = model.EnsureSessionID(jobCtx, cmp.Or(job.sessionID, "bg:memory-summary"))
	summaryModel := w.summaryModel
	summarizer := w.summarizer
	if w.resolver != nil {
		summaryModel, summarizer = w.resolver(jobCtx)
	}
	if summaryModel == nil || summarizer == nil {
		return
	}
	if _, _, err := w.service.SummarizeClosedRange(jobCtx, job.principalID, job.sessionID, summaryModel, summarizer); err != nil {
		if ctx.Err() != nil {
			return
		}
		if w.logger != nil {
			w.logger.WarnContext(ctx, "memory range summary failed", "component", "memory", "session_id", job.sessionID, "error", err)
		}
	}
}

func (w *SummaryWorker) pop() (summaryJob, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.queue) == 0 {
		return summaryJob{}, false
	}
	job := w.queue[0]
	w.queue = w.queue[1:]
	delete(w.pending, job)
	w.inFlight[job] = struct{}{}
	if len(w.queue) > 0 {
		w.signal()
	}
	return job, true
}

func (w *SummaryWorker) complete(job summaryJob) {
	w.mu.Lock()
	delete(w.inFlight, job)
	shouldSignal := false
	if _, again := w.requeue[job]; again {
		delete(w.requeue, job)
		if _, already := w.pending[job]; !already && len(w.queue) < w.capacity {
			w.queue = append(w.queue, job)
			w.pending[job] = struct{}{}
			shouldSignal = true
		}
	}
	w.mu.Unlock()
	if shouldSignal {
		w.signal()
	}
}

func (w *SummaryWorker) signal() {
	select {
	case w.notify <- struct{}{}:
	default:
	}
}
