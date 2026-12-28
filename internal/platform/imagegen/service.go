package imagegen

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/vision"
	"golang.org/x/sync/singleflight"
)

const (
	maxReferenceImages      = 4
	defaultEstimateSecGen   = 12
	defaultEstimateSecEdit  = 15
	defaultEstimateSecLocal = 25
)

type Broadcaster interface {
	PublishGeneratedImage(ctx context.Context, rec *ProvenanceRecord)
}

type ProgressBroadcaster interface {
	PublishImageProgress(ctx context.Context, ev *ProgressEvent)
}

type SessionOwnershipChecker interface {
	SessionOwner(ctx context.Context, sessionID string) (string, error)
}

type SessionProjectResolver interface {
	SessionProjectID(ctx context.Context, sessionID string) (string, error)
}

type activeImageJob struct {
	ownerID string
	cancel  context.CancelFunc
}

type ServiceDeps struct {
	Config      Config
	Router      *Router
	Store       *SQLiteStore
	Artifacts   storage.ArtifactStore
	Vision      *vision.Service
	Ledger      *usage.Ledger
	Signer      ProvenanceSigner
	Sessions    SessionOwnershipChecker
	Broadcaster Broadcaster
	StorageRoot string
	Now         func() time.Time
	Logger      *slog.Logger
}

const maxConcurrentThumbnails = 2

type DefaultService struct {
	cfg         Config
	router      *Router
	store       *SQLiteStore
	artifacts   storage.ArtifactStore
	vision      *vision.Service
	ledger      *usage.Ledger
	signer      ProvenanceSigner
	sessions    SessionOwnershipChecker
	broadcaster Broadcaster
	storageRoot string
	thumbSlots  chan struct{}
	thumbGroup  singleflight.Group
	jobsMu      sync.Mutex
	activeJobs  map[string]activeImageJob
	now         func() time.Time
	logger      *slog.Logger
}

var _ Service = (*DefaultService)(nil)

func NewService(deps *ServiceDeps) (*DefaultService, error) {
	if deps == nil {
		return nil, errNilArgument("service deps")
	}
	if deps.Store == nil {
		return nil, errNilArgument("store")
	}
	if deps.Artifacts == nil {
		return nil, errNilArgument("artifact store")
	}
	if deps.Vision == nil {
		return nil, errNilArgument("vision service")
	}
	if deps.Ledger == nil {
		return nil, errNilArgument("usage ledger")
	}
	if deps.Signer == nil {
		return nil, errNilArgument("provenance signer")
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	storageRoot := strings.TrimSpace(deps.StorageRoot)
	if storageRoot == "" {
		if rp, ok := deps.Artifacts.(storage.ArtifactRootProvider); ok {
			storageRoot = strings.TrimSpace(rp.RootDir())
		}
	}
	return &DefaultService{
		cfg:         deps.Config,
		router:      deps.Router,
		store:       deps.Store,
		artifacts:   deps.Artifacts,
		vision:      deps.Vision,
		ledger:      deps.Ledger,
		signer:      deps.Signer,
		sessions:    deps.Sessions,
		broadcaster: deps.Broadcaster,
		storageRoot: storageRoot,
		thumbSlots:  make(chan struct{}, maxConcurrentThumbnails),
		activeJobs:  make(map[string]activeImageJob),
		now:         nowFn,
		logger:      logger,
	}, nil
}

func (s *DefaultService) registerJob(jobID, ownerID string, cancel context.CancelFunc) {
	if jobID == "" || cancel == nil {
		return
	}
	s.jobsMu.Lock()
	s.activeJobs[jobID] = activeImageJob{ownerID: ownerID, cancel: cancel}
	s.jobsMu.Unlock()
}

func (s *DefaultService) unregisterJob(jobID string) {
	if jobID == "" {
		return
	}
	s.jobsMu.Lock()
	delete(s.activeJobs, jobID)
	s.jobsMu.Unlock()
}

func (s *DefaultService) CancelJob(ctx context.Context, ownerID, jobID string) (bool, error) {
	if s == nil {
		return false, errNilArgument("service")
	}
	if err := checkOwnerCaller(ownerID, string(principal.ClassOwner)); err != nil {
		return false, err
	}
	trimmedJob := strings.TrimSpace(jobID)
	if trimmedJob == "" {
		return false, errorf(ErrorCodeInvalidArgument, "job_id is required")
	}
	s.jobsMu.Lock()
	job, ok := s.activeJobs[trimmedJob]
	if ok && job.ownerID != strings.TrimSpace(ownerID) {
		s.jobsMu.Unlock()
		return false, errorf(ErrorCodePermissionDenied, "job belongs to another owner")
	}
	if ok {
		delete(s.activeJobs, trimmedJob)
	}
	s.jobsMu.Unlock()
	if !ok {
		return false, errorf(ErrorCodeNotFound, "image generation job not found")
	}
	job.cancel()
	s.publishProgress(ctx, &ProgressEvent{
		JobID:   trimmedJob,
		OwnerID: strings.TrimSpace(ownerID),
		Status:  "cancelled",
	})
	return true, nil
}

func (s *DefaultService) publishProgress(ctx context.Context, ev *ProgressEvent) {
	if s == nil || s.broadcaster == nil || ev == nil {
		return
	}
	if pb, ok := s.broadcaster.(ProgressBroadcaster); ok {
		pb.PublishImageProgress(ctx, ev)
	}
}

func (s *DefaultService) Estimate(ctx context.Context, req *EstimateRequest) (EstimateResult, error) {
	if s == nil {
		return EstimateResult{}, errNilArgument("service")
	}
	if req == nil {
		return EstimateResult{}, errNilArgument("estimate request")
	}
	if err := checkOwnerCaller(req.OwnerID, string(principal.ClassOwner)); err != nil {
		return EstimateResult{}, err
	}
	op := req.Operation
	if op == "" {
		op = OpGenerate
	}
	if op != OpGenerate && op != OpEdit {
		return EstimateResult{}, errorf(ErrorCodeInvalidArgument, "operation must be generate or edit")
	}
	count := req.Count
	if count == 0 {
		count = max(1, s.cfg.DefaultCount)
	}
	if count < 1 || count > s.cfg.MaxImagesPerRequest {
		return EstimateResult{}, errorf(ErrorCodeBudgetExceeded, "requested image count %d exceeds limit %d", count, s.cfg.MaxImagesPerRequest)
	}
	size := cmp.Or(strings.TrimSpace(req.Size), s.cfg.DefaultSize, DefaultSize)
	if !sizePattern.MatchString(size) {
		return EstimateResult{}, errorf(ErrorCodeInvalidArgument, "invalid image size format")
	}
	quality := req.Quality
	if quality == "" {
		quality = cmp.Or(s.cfg.DefaultQuality, DefaultQuality)
	}
	if !quality.Valid() {
		return EstimateResult{}, errorf(ErrorCodeInvalidArgument, "invalid image quality")
	}

	var monthlyRemaining int64
	if pst, err := s.ledger.PoolStatus(ctx, usage.PoolImageGen); err == nil && pst != nil && pst.MonthlyCapMicros > 0 {
		rem := pst.MonthlyCapMicros - pst.MonthSettledMicros - pst.MonthReservedMicros
		if rem > 0 {
			monthlyRemaining = rem
		}
	}

	if s.router == nil {
		return EstimateResult{
			MonthlyRemainingMicros: monthlyRemaining,
			Available:              false,
		}, nil
	}
	cands := s.router.AvailableCandidates(op, req.Route, false)
	if len(cands) == 0 {
		return EstimateResult{
			MonthlyRemainingMicros: monthlyRemaining,
			Available:              false,
		}, nil
	}
	cand := cands[0]
	estCost := s.ledger.EstimateImageCostMicros(cand.DefinitionID, string(quality), size, count)
	estSeconds := defaultEstimateSecGen
	if op == OpEdit {
		estSeconds = defaultEstimateSecEdit
	}
	if cand.Protocol == ProtocolComfyUI || cand.EgressZone == "local" {
		estSeconds = defaultEstimateSecLocal
	}
	estSeconds *= count
	return EstimateResult{
		EstimatedCostMicros:    estCost,
		EstimatedSeconds:       estSeconds,
		MonthlyRemainingMicros: monthlyRemaining,
		Available:              true,
	}, nil
}

func (s *DefaultService) resolveProjectID(ctx context.Context, explicitProjectID, sessionID string) string {
	if pid := strings.TrimSpace(explicitProjectID); pid != "" {
		return pid
	}
	if strings.TrimSpace(sessionID) == "" || s.sessions == nil {
		return ""
	}
	if pr, ok := s.sessions.(SessionProjectResolver); ok {
		if pid, err := pr.SessionProjectID(ctx, sessionID); err == nil {
			return strings.TrimSpace(pid)
		}
	}
	return ""
}

func (s *DefaultService) Generate(ctx context.Context, req *GenerateRequest) ([]GeneratedResult, error) {
	if ctx == nil {
		return nil, errNilArgument("context")
	}
	if req == nil {
		return nil, errNilArgument("generate request")
	}
	started := time.Now()
	if err := checkOwnerCaller(req.OwnerID, req.PrincipalClass); err != nil {
		return nil, err
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID != "" {
		if err := s.verifySessionOwnership(ctx, sessionID, req.OwnerID); err != nil {
			return nil, err
		}
	}
	if err := CheckPromptPolicy(req.Prompt); err != nil {
		return nil, err
	}
	count := req.Count
	if count == 0 {
		count = max(1, s.cfg.DefaultCount)
	}
	if count < 1 || count > s.cfg.MaxImagesPerRequest {
		return nil, errorf(ErrorCodeBudgetExceeded, "requested image count %d exceeds limit %d", count, s.cfg.MaxImagesPerRequest)
	}
	size := cmp.Or(strings.TrimSpace(req.Size), s.cfg.DefaultSize, DefaultSize)
	if !sizePattern.MatchString(size) {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid image size format")
	}
	quality := req.Quality
	if quality == "" {
		quality = cmp.Or(s.cfg.DefaultQuality, DefaultQuality)
	}
	if !quality.Valid() {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid image quality")
	}
	if len(req.ReferenceImages) > maxReferenceImages {
		return nil, errorf(ErrorCodeInvalidArgument, "reference image count exceeds maximum of %d", maxReferenceImages)
	}

	refBytes, refIDs, err := s.loadInputImages(ctx, req.OwnerID, req.ReferenceImages)
	if err != nil {
		return nil, err
	}

	localOnly := req.SessionTainted && !req.FreshApproval && len(req.ReferenceImages) > 0
	cands, err := s.selectPreFlightCandidates(OpGenerate, req.Route, localOnly, req.SessionTainted && !req.FreshApproval && len(req.ReferenceImages) > 0)
	if err != nil {
		return nil, err
	}
	cand := cands[0]

	invocationID := cmp.Or(strings.TrimSpace(req.InvocationID), newRandomID("imggen-"))
	jobID := cmp.Or(strings.TrimSpace(req.JobID), invocationID)
	res, err := s.reserveBudget(ctx, invocationID, cands, req.AgentID, req.OwnerID, req.PrincipalClass, sessionID, count, string(quality), size)
	if err != nil {
		return nil, err
	}

	reqCopy := *req
	reqCopy.SessionID = sessionID
	reqCopy.Count = count
	reqCopy.Size = size
	reqCopy.Quality = quality

	estCost := s.ledger.EstimateImageCostMicros(cand.DefinitionID, string(quality), size, count)
	estSec := defaultEstimateSecGen * count
	if cand.Protocol == ProtocolComfyUI || cand.EgressZone == "local" {
		estSec = defaultEstimateSecLocal * count
	}
	s.publishProgress(ctx, &ProgressEvent{
		JobID:               jobID,
		OwnerID:             req.OwnerID,
		SessionID:           sessionID,
		Status:              "running",
		EstimatedSeconds:    estSec,
		EstimatedCostMicros: estCost,
	})

	dispatchCtx, cancel := s.withRequestTimeout(ctx)
	s.registerJob(jobID, req.OwnerID, cancel)
	defer func() {
		s.unregisterJob(jobID)
		cancel()
	}()

	usedCand, providerResp, err := s.router.Dispatch(dispatchCtx, OpGenerate, req.Route, localOnly, func(callCtx context.Context, c Candidate) (*ProviderResponse, error) {
		return c.Adapter.Generate(callCtx, &reqCopy, refBytes)
	})
	if err != nil {
		_ = s.ledger.Release(context.WithoutCancel(ctx), res.ID)
		status := "failed"
		if errors.Is(err, context.Canceled) || fault.HasCode(err, ErrorCodeTurnCancelled) {
			status = "cancelled"
		}
		s.publishProgress(context.WithoutCancel(ctx), &ProgressEvent{
			JobID:               jobID,
			OwnerID:             req.OwnerID,
			SessionID:           sessionID,
			Status:              status,
			EstimatedSeconds:    estSec,
			EstimatedCostMicros: estCost,
			ErrorCode:           errorCodeString(err),
		})
		s.logOutcome(ctx, OpGenerate, cand.DefinitionID, string(cand.Protocol), errorCodeString(err), 0, size, string(quality), time.Since(started), 0)
		return nil, err
	}

	projectID := s.resolveProjectID(ctx, req.ProjectID, sessionID)
	results, err := s.validateAndPersist(ctx, &persistInput{
		operation:            OpGenerate,
		ownerID:              req.OwnerID,
		sessionID:            sessionID,
		projectID:            projectID,
		turnID:               req.TurnID,
		prompt:               req.Prompt,
		negativePrompt:       req.NegativePrompt,
		size:                 size,
		aspectRatio:          req.AspectRatio,
		quality:              quality,
		style:                req.Style,
		background:           req.Background,
		requestedCount:       count,
		seed:                 req.Seed,
		referenceArtifactIDs: refIDs,
		candidate:            usedCand,
		providerResp:         providerResp,
		reservation:          res,
	})
	if err != nil {
		_ = s.ledger.Release(context.WithoutCancel(ctx), res.ID)
		s.publishProgress(context.WithoutCancel(ctx), &ProgressEvent{
			JobID:               jobID,
			OwnerID:             req.OwnerID,
			SessionID:           sessionID,
			Status:              "failed",
			EstimatedSeconds:    estSec,
			EstimatedCostMicros: estCost,
			ErrorCode:           errorCodeString(err),
		})
		s.logOutcome(ctx, OpGenerate, usedCand.DefinitionID, string(usedCand.Protocol), errorCodeString(err), 0, size, string(quality), time.Since(started), 0)
		return nil, err
	}
	var totalCost int64
	var firstImageID string
	if len(results) > 0 {
		totalCost = results[0].Record.CostMicros * int64(len(results))
		firstImageID = results[0].Record.ID
	}
	s.publishProgress(ctx, &ProgressEvent{
		JobID:               jobID,
		OwnerID:             req.OwnerID,
		SessionID:           sessionID,
		Status:              "completed",
		EstimatedSeconds:    estSec,
		EstimatedCostMicros: totalCost,
		ImageID:             firstImageID,
	})
	s.logOutcome(ctx, OpGenerate, usedCand.DefinitionID, string(usedCand.Protocol), "ok", len(results), size, string(quality), time.Since(started), totalCost)
	return results, nil
}

func (s *DefaultService) Edit(ctx context.Context, req *EditRequest) ([]GeneratedResult, error) {
	if ctx == nil {
		return nil, errNilArgument("context")
	}
	if req == nil {
		return nil, errNilArgument("edit request")
	}
	started := time.Now()
	if err := checkOwnerCaller(req.OwnerID, req.PrincipalClass); err != nil {
		return nil, err
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID != "" {
		if err := s.verifySessionOwnership(ctx, sessionID, req.OwnerID); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(req.SourceImage.ArtifactID) == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "source_artifact_id is required")
	}
	if err := CheckPromptPolicy(req.Prompt); err != nil {
		return nil, err
	}
	count := req.Count
	if count == 0 {
		count = max(1, s.cfg.DefaultCount)
	}
	if count < 1 || count > s.cfg.MaxImagesPerRequest {
		return nil, errorf(ErrorCodeBudgetExceeded, "requested image count %d exceeds limit %d", count, s.cfg.MaxImagesPerRequest)
	}
	size := cmp.Or(strings.TrimSpace(req.Size), s.cfg.DefaultSize, DefaultSize)
	if !sizePattern.MatchString(size) {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid image size format")
	}
	quality := req.Quality
	if quality == "" {
		quality = cmp.Or(s.cfg.DefaultQuality, DefaultQuality)
	}
	if !quality.Valid() {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid image quality")
	}
	if len(req.ReferenceImages) > maxReferenceImages {
		return nil, errorf(ErrorCodeInvalidArgument, "reference image count exceeds maximum of %d", maxReferenceImages)
	}

	srcBytes, err := s.loadVerifiedArtifact(ctx, req.OwnerID, req.SourceImage)
	if err != nil {
		return nil, err
	}
	var maskBytes []byte
	var maskID string
	if req.MaskImage != nil && strings.TrimSpace(req.MaskImage.ArtifactID) != "" {
		maskBytes, err = s.loadVerifiedArtifact(ctx, req.OwnerID, *req.MaskImage)
		if err != nil {
			return nil, err
		}
		maskID = strings.TrimSpace(req.MaskImage.ArtifactID)
	}
	refBytes, refIDs, err := s.loadInputImages(ctx, req.OwnerID, req.ReferenceImages)
	if err != nil {
		return nil, err
	}

	localOnly := req.SessionTainted && !req.FreshApproval
	cands, err := s.selectPreFlightCandidates(OpEdit, req.Route, localOnly, req.SessionTainted && !req.FreshApproval)
	if err != nil {
		return nil, err
	}
	cand := cands[0]

	invocationID := cmp.Or(strings.TrimSpace(req.InvocationID), newRandomID("imgedit-"))
	jobID := cmp.Or(strings.TrimSpace(req.JobID), invocationID)
	res, err := s.reserveBudget(ctx, invocationID, cands, req.AgentID, req.OwnerID, req.PrincipalClass, sessionID, count, string(quality), size)
	if err != nil {
		return nil, err
	}

	reqCopy := *req
	reqCopy.SessionID = sessionID
	reqCopy.Count = count
	reqCopy.Size = size
	reqCopy.Quality = quality

	estCost := s.ledger.EstimateImageCostMicros(cand.DefinitionID, string(quality), size, count)
	estSec := defaultEstimateSecEdit * count
	if cand.Protocol == ProtocolComfyUI || cand.EgressZone == "local" {
		estSec = defaultEstimateSecLocal * count
	}
	s.publishProgress(ctx, &ProgressEvent{
		JobID:               jobID,
		OwnerID:             req.OwnerID,
		SessionID:           sessionID,
		Status:              "running",
		EstimatedSeconds:    estSec,
		EstimatedCostMicros: estCost,
	})

	dispatchCtx, cancel := s.withRequestTimeout(ctx)
	s.registerJob(jobID, req.OwnerID, cancel)
	defer func() {
		s.unregisterJob(jobID)
		cancel()
	}()

	usedCand, providerResp, err := s.router.Dispatch(dispatchCtx, OpEdit, req.Route, localOnly, func(callCtx context.Context, c Candidate) (*ProviderResponse, error) {
		return c.Adapter.Edit(callCtx, &reqCopy, srcBytes, maskBytes, refBytes)
	})
	if err != nil {
		_ = s.ledger.Release(context.WithoutCancel(ctx), res.ID)
		status := "failed"
		if errors.Is(err, context.Canceled) || fault.HasCode(err, ErrorCodeTurnCancelled) {
			status = "cancelled"
		}
		s.publishProgress(context.WithoutCancel(ctx), &ProgressEvent{
			JobID:               jobID,
			OwnerID:             req.OwnerID,
			SessionID:           sessionID,
			Status:              status,
			EstimatedSeconds:    estSec,
			EstimatedCostMicros: estCost,
			ErrorCode:           errorCodeString(err),
		})
		s.logOutcome(ctx, OpEdit, cand.DefinitionID, string(cand.Protocol), errorCodeString(err), 0, size, string(quality), time.Since(started), 0)
		return nil, err
	}

	projectID := s.resolveProjectID(ctx, req.ProjectID, sessionID)
	results, err := s.validateAndPersist(ctx, &persistInput{
		operation:            OpEdit,
		ownerID:              req.OwnerID,
		sessionID:            sessionID,
		projectID:            projectID,
		turnID:               req.TurnID,
		prompt:               req.Prompt,
		negativePrompt:       req.NegativePrompt,
		size:                 size,
		quality:              quality,
		background:           req.Background,
		requestedCount:       count,
		seed:                 req.Seed,
		parentArtifactID:     strings.TrimSpace(req.SourceImage.ArtifactID),
		maskArtifactID:       maskID,
		referenceArtifactIDs: refIDs,
		candidate:            usedCand,
		providerResp:         providerResp,
		reservation:          res,
	})
	if err != nil {
		_ = s.ledger.Release(context.WithoutCancel(ctx), res.ID)
		s.publishProgress(context.WithoutCancel(ctx), &ProgressEvent{
			JobID:               jobID,
			OwnerID:             req.OwnerID,
			SessionID:           sessionID,
			Status:              "failed",
			EstimatedSeconds:    estSec,
			EstimatedCostMicros: estCost,
			ErrorCode:           errorCodeString(err),
		})
		s.logOutcome(ctx, OpEdit, usedCand.DefinitionID, string(usedCand.Protocol), errorCodeString(err), 0, size, string(quality), time.Since(started), 0)
		return nil, err
	}
	var totalCost int64
	var firstImageID string
	if len(results) > 0 {
		totalCost = results[0].Record.CostMicros * int64(len(results))
		firstImageID = results[0].Record.ID
	}
	s.publishProgress(ctx, &ProgressEvent{
		JobID:               jobID,
		OwnerID:             req.OwnerID,
		SessionID:           sessionID,
		Status:              "completed",
		EstimatedSeconds:    estSec,
		EstimatedCostMicros: totalCost,
		ImageID:             firstImageID,
	})
	s.logOutcome(ctx, OpEdit, usedCand.DefinitionID, string(usedCand.Protocol), "ok", len(results), size, string(quality), time.Since(started), totalCost)
	return results, nil
}

func (s *DefaultService) Get(ctx context.Context, ownerID, imageID string) (*ProvenanceRecord, error) {
	return s.store.Get(ctx, ownerID, imageID)
}

func (s *DefaultService) GetByArtifactID(ctx context.Context, ownerID, artifactID string) (*ProvenanceRecord, error) {
	return s.store.GetByArtifactID(ctx, ownerID, artifactID)
}

func (s *DefaultService) GetDetail(ctx context.Context, ownerID, imageID string) (*ImageDetail, error) {
	rec, err := s.store.Get(ctx, ownerID, imageID)
	if err != nil {
		return nil, err
	}
	ancestors, err := s.store.Ancestors(ctx, ownerID, rec.ParentArtifactID)
	if err != nil {
		return nil, err
	}
	children, err := s.store.Children(ctx, ownerID, rec.ArtifactID)
	if err != nil {
		return nil, err
	}
	verified := VerifyProvenance(s.signer.PublicKey(), rec)
	return &ImageDetail{
		Record:            *rec,
		ProjectID:         rec.ProjectID,
		ThumbnailURL:      "/v1/app/images/" + rec.ID + "/thumbnail",
		Ancestors:         ancestors,
		Children:          children,
		SignatureVerified: verified,
		Part:              imagePartFromRecord(rec),
	}, nil
}

func (s *DefaultService) List(ctx context.Context, filter *ListFilter) (records []ProvenanceRecord, nextCursor string, err error) {
	if filter == nil {
		return s.store.List(ctx, &ListFilter{})
	}
	return s.store.List(ctx, filter)
}

func (s *DefaultService) OpenFile(ctx context.Context, ownerID, imageID string) ([]byte, *ProvenanceRecord, error) {
	rec, err := s.store.Get(ctx, ownerID, imageID)
	if err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(rec.ArtifactID) == "" {
		return nil, nil, errorf(ErrorCodeArtifactUnavailable, "generated image artifact is unavailable")
	}
	reader, _, err := s.artifacts.Open(ctx, rec.ArtifactID)
	if err != nil {
		return nil, nil, wrapError(ErrorCodeArtifactUnavailable, "generated image artifact is unavailable", err)
	}
	defer func() { _ = reader.Close() }()
	maxBytes := s.cfg.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxOutputBytes
	}
	raw, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return nil, nil, wrapError(ErrorCodeArtifactUnavailable, "failed to read generated image artifact", err)
	}
	if len(raw) == 0 || int64(len(raw)) > maxBytes {
		return nil, nil, errorf(ErrorCodeArtifactUnavailable, "generated image artifact size is invalid")
	}
	return raw, rec, nil
}

func (s *DefaultService) GetThumbnail(ctx context.Context, ownerID, imageID string) (thumbData []byte, thumbETag string, retErr error) {
	rec, err := s.store.Get(ctx, ownerID, imageID)
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(rec.ArtifactID) == "" {
		return nil, "", errorf(ErrorCodeArtifactUnavailable, "generated image artifact is unavailable")
	}
	etag := `"` + rec.OutputSHA256 + `-384"`
	if s.storageRoot != "" {
		if data, found, rErr := ReadThumbnail(s.storageRoot, rec.OutputSHA256); rErr == nil && found && len(data) > 0 {
			return data, etag, nil
		}
	}
	val, sfErr, _ := s.thumbGroup.Do(rec.OutputSHA256, func() (any, error) {
		if s.storageRoot != "" {
			if data, found, rErr := ReadThumbnail(s.storageRoot, rec.OutputSHA256); rErr == nil && found && len(data) > 0 {
				return data, nil
			}
		}
		raw, _, oErr := s.OpenFile(ctx, ownerID, rec.ID)
		if oErr != nil {
			return nil, oErr
		}
		s.thumbSlots <- struct{}{}
		defer func() { <-s.thumbSlots }()
		thumb, renderErr := RenderThumbnailJPEG(raw)
		if renderErr != nil {
			return nil, renderErr
		}
		if s.storageRoot != "" {
			if wErr := WriteThumbnailAtomic(s.storageRoot, rec.OutputSHA256, thumb); wErr != nil {
				s.logger.WarnContext(ctx, "failed to persist lazy thumbnail", "component", "imagegen", "error", wErr)
			}
		}
		return thumb, nil
	})
	if sfErr != nil {
		return nil, "", sfErr
	}
	thumbBytes, _ := val.([]byte)
	return thumbBytes, etag, nil
}

func (s *DefaultService) Delete(ctx context.Context, ownerID, imageID string) error {
	_, err := s.DeleteImage(ctx, ownerID, imageID)
	return err
}

func (s *DefaultService) DeleteImage(ctx context.Context, ownerID, imageID string) (DeleteResult, error) {
	if s == nil || s.store == nil {
		return DeleteResult{}, errNilArgument("service")
	}
	var result DeleteResult
	txErr := sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		rec, err := s.store.SoftDelete(txCtx, ownerID, imageID, s.now().UTC())
		if err != nil {
			return err
		}
		result = DeleteResult{ID: rec.ID}
		own := strings.TrimSpace(rec.ArtifactID)
		purged, err := s.purgeImageArtifact(txCtx, own)
		if err != nil {
			return err
		}
		result.BlobPurged = purged
		for _, ancestor := range append([]string{rec.ParentArtifactID, rec.MaskArtifactID}, rec.ReferenceArtifactIDs...) {
			ancestor = strings.TrimSpace(ancestor)
			if ancestor == "" || ancestor == own {
				continue
			}
			retired, err := s.store.IsRetiredImageArtifact(txCtx, ancestor)
			if err != nil {
				return err
			}
			if !retired {
				continue
			}
			if _, err := s.purgeImageArtifact(txCtx, ancestor); err != nil {
				return err
			}
		}
		return nil
	})
	if txErr != nil {
		return DeleteResult{}, txErr
	}
	return result, nil
}

func (s *DefaultService) purgeImageArtifact(ctx context.Context, artifactID string) (bool, error) {
	if artifactID == "" {
		return false, nil
	}
	referenced, err := s.store.IsArtifactReferencedByLiveImage(ctx, artifactID)
	if err != nil || referenced {
		return false, err
	}
	purger, ok := s.artifacts.(storage.ArtifactPurger)
	if !ok {
		if err := s.artifacts.Unlink(ctx, artifactID); err != nil {
			return false, wrapError(ErrorCodeArtifactUnavailable, "failed to unlink image artifact", err)
		}
		return false, nil
	}
	digest, purged, err := purger.PurgeUnreferencedArtifact(ctx, artifactID)
	if err != nil {
		return false, wrapError(ErrorCodeArtifactUnavailable, "failed to purge image artifact", err)
	}
	if purged && digest != "" && s.storageRoot != "" {
		root := s.storageRoot
		sqlite.AfterCommit(ctx, s.store.DB(), func() { _ = DeleteThumbnail(root, digest) })
	}
	return purged, nil
}

func (s *DefaultService) verifySessionOwnership(ctx context.Context, sessionID, ownerID string) error {
	if s.sessions == nil {
		return nil
	}
	sessOwner, err := s.sessions.SessionOwner(ctx, sessionID)
	if err != nil || sessOwner != ownerID {
		return errorf(ErrorCodePermissionDenied, "session does not belong to owner")
	}
	return nil
}

func (s *DefaultService) selectPreFlightCandidates(op OperationKind, routeOverride string, localOnly, taintRestricted bool) ([]Candidate, error) {
	if s.router == nil {
		return nil, errorf(ErrorCodeCapabilityUnsupported, "image generation router is not configured")
	}
	cands := s.router.AvailableCandidates(op, routeOverride, localOnly)
	if len(cands) > 0 {
		return cands, nil
	}
	if taintRestricted {
		if _, anyCloud := s.router.HasAvailableCandidate(op, routeOverride, false); anyCloud {
			return nil, errorf(ErrorCodeTaintEgressBlocked, "tainted session cannot send owner images to external providers without fresh approval")
		}
	}
	return nil, errorf(ErrorCodeCapabilityUnsupported, "no eligible image generation provider is available")
}

func (s *DefaultService) reserveBudget(ctx context.Context, invocationID string, cands []Candidate, agentID, ownerID, principalClass, sessionID string, count int, quality, size string) (*usage.Reservation, error) {
	candIDs := make([]string, 0, len(cands))
	for i := range cands {
		candIDs = append(candIDs, cands[i].DefinitionID)
	}
	var scopeKey, groupKey string
	if attr, ok := usage.AttributionFromContext(ctx); ok {
		scopeKey = attr.ScopeKey
		groupKey = attr.GroupKey
		if sessionID == "" {
			sessionID = attr.SessionID
		}
	}
	res, err := s.ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:                invocationID,
		Attempt:                     1,
		ModelDefinitionID:           candIDs[0],
		CandidateModelDefinitionIDs: candIDs,
		AgentID:                     agentID,
		PrincipalID:                 ownerID,
		PrincipalClass:              principalClass,
		BudgetPool:                  usage.PoolImageGen,
		ScopeKey:                    scopeKey,
		GroupKey:                    groupKey,
		SessionID:                   sessionID,
		EstimatedImages:             count,
		ImageQuality:                quality,
		ImageSize:                   size,
	})
	if err != nil {
		if fault.HasCode(err, usage.ErrorCodePriceNotFound) {
			return nil, wrapError(ErrorCodePriceUnknown, "price is not configured for image generation model", err)
		}
		if fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) || fault.HasCode(err, usage.ErrorCodeBudgetExceeded) || fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) {
			return nil, wrapError(ErrorCodeBudgetExceeded, "image generation budget cap exceeded", err)
		}
		return nil, wrapError(ErrorCodeUnavailable, "failed to reserve image generation budget", err)
	}
	return res, nil
}

func (s *DefaultService) loadInputImages(ctx context.Context, ownerID string, inputs []ImageInput) (images [][]byte, artifactIDs []string, err error) {
	if len(inputs) == 0 {
		return nil, nil, nil
	}
	outBytes := make([][]byte, 0, len(inputs))
	outIDs := make([]string, 0, len(inputs))
	for _, in := range inputs {
		data, err := s.loadVerifiedArtifact(ctx, ownerID, in)
		if err != nil {
			return nil, nil, err
		}
		outBytes = append(outBytes, data)
		outIDs = append(outIDs, strings.TrimSpace(in.ArtifactID))
	}
	return outBytes, outIDs, nil
}

func (s *DefaultService) loadVerifiedArtifact(ctx context.Context, ownerID string, in ImageInput) ([]byte, error) {
	artID := strings.TrimSpace(in.ArtifactID)
	if artID == "" {
		return nil, errorf(ErrorCodeArtifactUnavailable, "artifact id must not be empty")
	}
	reader, meta, err := s.artifacts.Open(ctx, artID)
	if err != nil {
		return nil, wrapError(ErrorCodeArtifactUnavailable, "source image artifact is unavailable", err)
	}
	defer func() { _ = reader.Close() }()
	if meta.SessionID != "" {
		if s.sessions != nil {
			sessOwner, err := s.sessions.SessionOwner(ctx, meta.SessionID)
			if err != nil || sessOwner != ownerID {
				return nil, errorf(ErrorCodeArtifactUnavailable, "source image artifact is unavailable")
			}
		}
	} else {
		if _, gErr := s.store.GetByArtifactID(ctx, ownerID, artID); gErr != nil {
			return nil, errorf(ErrorCodeArtifactUnavailable, "source image artifact is unavailable")
		}
	}
	maxBytes := s.cfg.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxOutputBytes
	}
	raw, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return nil, wrapError(ErrorCodeArtifactUnavailable, "failed to read source image artifact", err)
	}
	if len(raw) == 0 || int64(len(raw)) > maxBytes {
		return nil, errorf(ErrorCodeArtifactUnavailable, "source image artifact size is invalid")
	}
	if expected := strings.TrimSpace(in.Digest); expected != "" {
		sum := sha256.Sum256(raw)
		actual := "sha256:" + hex.EncodeToString(sum[:])
		if actual != expected {
			return nil, errorf(ErrorCodeArtifactUnavailable, "source image artifact digest mismatch")
		}
	}
	return raw, nil
}

type persistInput struct {
	operation            OperationKind
	ownerID              string
	sessionID            string
	projectID            string
	turnID               string
	prompt               string
	negativePrompt       string
	size                 string
	aspectRatio          string
	quality              Quality
	style                string
	background           string
	requestedCount       int
	seed                 *int64
	parentArtifactID     string
	maskArtifactID       string
	referenceArtifactIDs []string
	candidate            Candidate
	providerResp         *ProviderResponse
	reservation          *usage.Reservation
}

func (s *DefaultService) validateAndPersist(ctx context.Context, in *persistInput) ([]GeneratedResult, error) {
	if in.providerResp == nil || len(in.providerResp.Images) == 0 {
		return nil, errorf(ErrorCodeOutputInvalid, "provider returned no images")
	}
	if len(in.providerResp.Images) > in.requestedCount {
		return nil, errorf(ErrorCodeOutputInvalid, "provider returned %d images exceeding requested count %d", len(in.providerResp.Images), in.requestedCount)
	}

	type preparedImage struct {
		bytes      []byte
		thumbBytes []byte
		mime       string
		width      int
		height     int
		c2paStatus string
		raw        RawGeneratedImage
	}

	prepared := make([]preparedImage, 0, len(in.providerResp.Images))
	for _, rawImg := range in.providerResp.Images {
		if ctx.Err() != nil {
			return nil, wrapError(ErrorCodeTurnCancelled, "image generation cancelled", ctx.Err())
		}
		validated, err := s.vision.ValidateOutput(ctx, rawImg.Data, rawImg.DeclaredMIME, false)
		if err != nil {
			return nil, wrapError(ErrorCodeOutputInvalid, "provider returned invalid image output", err)
		}
		if int64(len(rawImg.Data)) > s.cfg.MaxOutputBytes || validated.Width > s.cfg.MaxOutputDimension || validated.Height > s.cfg.MaxOutputDimension || int64(validated.Width)*int64(validated.Height) > s.cfg.MaxOutputPixels {
			return nil, errorf(ErrorCodeOutputInvalid, "provider image exceeds configured output bounds")
		}
		hasC2PA := DetectC2PA(rawImg.Data)
		hasAIAssertion := HasAITrainedMediaAssertion(rawImg.Data)
		var finalBytes []byte
		var c2paStatus string
		if hasC2PA && s.cfg.PreserveC2PA && hasAIAssertion {
			finalBytes = rawImg.Data
			c2paStatus = C2PAStatusProviderPresent
		} else {
			baseBytes := validated.NormalizedBytes
			if len(baseBytes) == 0 {
				baseBytes = rawImg.Data
			}
			embedded, xmpErr := EmbedIPTCXMP(baseBytes, validated.MIME)
			if xmpErr != nil {
				return nil, xmpErr
			}
			finalBytes = embedded
			c2paStatus = C2PAStatusAuraSignedOnly
		}
		thumbBytes, _ := RenderThumbnailJPEG(finalBytes)
		prepared = append(prepared, preparedImage{
			bytes:      finalBytes,
			thumbBytes: thumbBytes,
			mime:       validated.MIME,
			width:      validated.Width,
			height:     validated.Height,
			c2paStatus: c2paStatus,
			raw:        rawImg,
		})
	}

	estimatedTotal := s.ledger.EstimateImageCostMicros(in.candidate.DefinitionID, string(in.quality), in.size, len(prepared))
	perImageCost := estimatedTotal / int64(len(prepared))

	promptSum := sha256.Sum256([]byte(strings.TrimSpace(in.prompt)))
	promptSHA := "sha256:" + hex.EncodeToString(promptSum[:])
	storedPrompt := ""
	if s.cfg.StorePrompt {
		storedPrompt = strings.TrimSpace(in.prompt)
	}

	now := s.now().UTC()
	results := make([]GeneratedResult, 0, len(prepared))
	createdArtifacts := make([]string, 0, len(prepared))
	createdRowIDs := make([]string, 0, len(prepared))
	rollbackAll := func() {
		cleanupCtx := context.WithoutCancel(ctx)
		s.store.HardDeleteByIDs(cleanupCtx, createdRowIDs)
		s.cleanupArtifacts(cleanupCtx, createdArtifacts)
	}

	for idx := range prepared {
		img := &prepared[idx]
		outSum := sha256.Sum256(img.bytes)
		outSHA := "sha256:" + hex.EncodeToString(outSum[:])
		imageID := newRandomID("img-")
		artifactID := newRandomID("art-img-")

		paramsJSON, err := json.Marshal(struct {
			Size           string  `json:"size,omitempty"`
			AspectRatio    string  `json:"aspect_ratio,omitempty"`
			Quality        Quality `json:"quality,omitempty"`
			Style          string  `json:"style,omitempty"`
			Background     string  `json:"background,omitempty"`
			Seed           *int64  `json:"seed,omitempty"`
			VariantIndex   int     `json:"variant_index"`
			VariantCount   int     `json:"variant_count"`
			RequestedCount int     `json:"requested_count"`
		}{
			Size:           in.size,
			AspectRatio:    in.aspectRatio,
			Quality:        in.quality,
			Style:          in.style,
			Background:     in.background,
			Seed:           cmp.Or(img.raw.Seed, in.seed),
			VariantIndex:   idx,
			VariantCount:   len(prepared),
			RequestedCount: in.requestedCount,
		})
		if err != nil {
			rollbackAll()
			return nil, fmt.Errorf("imagegen: marshal params_json: %w", err)
		}

		artMetaJSON, err := json.Marshal(map[string]any{
			"kind":          vision.PartKindImageRef,
			"trust":         vision.TrustGeneratedAI,
			"image_id":      imageID,
			"output_sha256": outSHA,
			"c2pa_status":   img.c2paStatus,
			"provider":      in.providerResp.Provider,
		})
		if err != nil {
			rollbackAll()
			return nil, fmt.Errorf("imagegen: marshal artifact metadata: %w", err)
		}

		ext := extensionForMIME(img.mime)
		ref, err := s.artifacts.Put(ctx, bytes.NewReader(img.bytes), &storage.ArtifactMetadata{
			ID:        artifactID,
			SessionID: in.sessionID,
			Filename:  imageID + ext,
			MediaType: img.mime,
			Metadata:  artMetaJSON,
		})
		if err != nil {
			rollbackAll()
			return nil, wrapError(ErrorCodeArtifactUnavailable, "failed to store generated image artifact", err)
		}
		createdArtifacts = append(createdArtifacts, ref.ID)

		if s.storageRoot != "" && len(img.thumbBytes) > 0 {
			if tErr := WriteThumbnailAtomic(s.storageRoot, outSHA, img.thumbBytes); tErr != nil {
				s.logger.WarnContext(ctx, "failed to write image thumbnail", "component", "imagegen", "error", tErr)
			}
		}

		rec := ProvenanceRecord{
			ID:                   imageID,
			ArtifactID:           ref.ID,
			OwnerID:              in.ownerID,
			SessionID:            in.sessionID,
			ProjectID:            in.projectID,
			TurnID:               in.turnID,
			Operation:            in.operation,
			Provider:             cmp.Or(in.providerResp.Provider, string(in.candidate.Protocol)),
			Protocol:             in.candidate.Protocol,
			ModelDefinitionID:    in.candidate.DefinitionID,
			OutputSHA256:         outSHA,
			PromptSHA256:         promptSHA,
			PromptText:           storedPrompt,
			MIME:                 img.mime,
			Width:                img.width,
			Height:               img.height,
			EncodedBytes:         int64(len(img.bytes)),
			ParamsJSON:           paramsJSON,
			ParentArtifactID:     in.parentArtifactID,
			MaskArtifactID:       in.maskArtifactID,
			ReferenceArtifactIDs: in.referenceArtifactIDs,
			C2PAStatus:           img.c2paStatus,
			CostMicros:           perImageCost,
			ReservationID:        in.reservation.ID,
			CreatedAt:            now.Add(time.Duration(idx) * time.Microsecond),
		}
		sig, err := SignProvenance(s.signer, &rec)
		if err != nil {
			rollbackAll()
			return nil, err
		}
		rec.ProvenanceSigEd25519 = sig

		if err := s.store.Create(ctx, &rec); err != nil {
			rollbackAll()
			return nil, err
		}
		createdRowIDs = append(createdRowIDs, rec.ID)

		part := imagePartFromRecord(&rec)
		if err := vision.ValidatePart(&part); err != nil {
			rollbackAll()
			return nil, wrapError(ErrorCodeOutputInvalid, "generated image part failed validation", err)
		}
		results = append(results, GeneratedResult{Record: rec, Part: part})
	}

	if _, err := s.ledger.Settle(context.WithoutCancel(ctx), &usage.SettleRequest{
		ReservationID:           in.reservation.ID,
		ProviderUsageID:         in.providerResp.ProviderUsageID,
		ActualModelDefinitionID: in.candidate.DefinitionID,
		ImageQuality:            string(in.quality),
		ImageSize:               in.size,
		Usage: usage.Usage{
			GeneratedImages: int64(len(prepared)),
		},
		UsageJSON: in.providerResp.UsageJSON,
	}); err != nil {
		rollbackAll()
		return nil, wrapError(ErrorCodeUnavailable, "failed to settle image generation usage", err)
	}

	if s.broadcaster != nil {
		for i := range results {
			s.broadcaster.PublishGeneratedImage(ctx, &results[i].Record)
		}
	}
	return results, nil
}

func (s *DefaultService) cleanupArtifacts(ctx context.Context, ids []string) {
	cleanupCtx := context.WithoutCancel(ctx)
	for _, id := range ids {
		_ = s.artifacts.Unlink(cleanupCtx, id)
	}
}

func (s *DefaultService) withRequestTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := time.Duration(s.cfg.RequestTimeout)
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	return context.WithTimeout(ctx, timeout)
}

func (s *DefaultService) logOutcome(ctx context.Context, op OperationKind, modelDefID, protocol, resultCode string, variantCount int, sizeBucket, quality string, latency time.Duration, costMicros int64) {
	s.logger.InfoContext(ctx, "image generation completed",
		"component", "imagegen",
		"operation", string(op),
		"model_definition_id", modelDefID,
		"protocol", protocol,
		"result_code", resultCode,
		"variant_count", variantCount,
		"size_bucket", sizeBucket,
		"quality", quality,
		"latency_ms", latency.Milliseconds(),
		"cost_micros", costMicros,
	)
}

func checkOwnerCaller(ownerID, principalClass string) error {
	if strings.TrimSpace(ownerID) == "" {
		return errorf(ErrorCodePermissionDenied, "owner identity is required for image generation")
	}
	if principalClass != "" && principalClass != string(principal.ClassOwner) {
		return errorf(ErrorCodePermissionDenied, "image generation is restricted to the owner")
	}
	return nil
}

func imagePartFromRecord(rec *ProvenanceRecord) vision.ImagePart {
	turnID := cmp.Or(rec.TurnID, "direct")
	return vision.ImagePart{
		Kind:             vision.PartKindImageRef,
		ArtifactID:       rec.ArtifactID,
		SourceDigest:     rec.OutputSHA256,
		DerivedDigest:    rec.OutputSHA256,
		MIME:             rec.MIME,
		Width:            rec.Width,
		Height:           rec.Height,
		EncodedBytes:     rec.EncodedBytes,
		TransformVersion: vision.CurrentTransformVersion,
		Transform: vision.TransformGeometry{
			Width:    rec.Width,
			Height:   rec.Height,
			Upscaled: false,
			Kernel:   "lanczos3",
		},
		Provenance: vision.Provenance{
			Source:     "imagegen:" + rec.Provider,
			ExternalID: rec.ID,
			SessionID:  cmp.Or(rec.SessionID, "gallery"),
			TurnID:     turnID,
			IngestedAt: rec.CreatedAt.UTC().Format(time.RFC3339Nano),
		},
		Trust: vision.TrustGeneratedAI,
	}
}

func extensionForMIME(mime string) string {
	switch mime {
	case vision.MIMEJPEG:
		return ".jpg"
	case vision.MIMEWebP:
		return ".webp"
	default:
		return ".png"
	}
}

func newRandomID(prefix string) string {
	var buf [12]byte
	_, _ = rand.Read(buf[:])
	return prefix + hex.EncodeToString(buf[:])
}

func errorCodeString(err error) string {
	if err == nil {
		return "ok"
	}
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return string(code)
	}
	if code, ok := fault.CodeOf[model.ErrorCode](err); ok {
		return string(code)
	}
	return "error"
}
