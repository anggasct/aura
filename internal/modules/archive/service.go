package archive

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type ServiceDeps struct {
	Config        Config
	Store         *SQLiteStore
	Keys          *KeyStore
	Crypto        *CryptoRegistry
	Sessions      SessionPort
	Memory        MemoryPort
	Profile       ProfilePort
	Goals         GoalPort
	Playbooks     PlaybookPort
	Consolidation ConsolidationErasurePort
	Artifacts     ArtifactPort
	Knowledge     KnowledgeRebuildPort
	Secrets       secret.Screen
	Now           func() time.Time
	Logger        *slog.Logger
}

type Service struct {
	cfg           Config
	store         *SQLiteStore
	keys          *KeyStore
	crypto        *CryptoRegistry
	sessions      SessionPort
	memory        MemoryPort
	profile       ProfilePort
	goals         GoalPort
	playbooks     PlaybookPort
	consolidation ConsolidationErasurePort
	artifacts     ArtifactPort
	knowledge     KnowledgeRebuildPort
	secrets       secret.Screen
	now           func() time.Time
	logger        *slog.Logger
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "archive service deps must not be nil")
	}
	cfg := deps.Config
	if cfg.DefaultSigAlg == "" {
		cfg.DefaultSigAlg = DefaultSigAlg
	}
	if cfg.DefaultEncAlg == "" {
		cfg.DefaultEncAlg = DefaultEncAlg
	}
	if cfg.ChunkSize <= 0 {
		cfg.ChunkSize = DefaultConfigChunkSize
	}
	if cfg.RebuildBatchSize <= 0 {
		cfg.RebuildBatchSize = DefaultRebuildBatchSize
	}
	if err := cfg.Validate(); err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "invalid archive config", err)
	}
	cryptoReg := deps.Crypto
	if cryptoReg == nil {
		cryptoReg = NewDefaultCryptoRegistry()
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Service{
		cfg:           cfg,
		store:         deps.Store,
		keys:          deps.Keys,
		crypto:        cryptoReg,
		sessions:      deps.Sessions,
		memory:        deps.Memory,
		profile:       deps.Profile,
		goals:         deps.Goals,
		playbooks:     deps.Playbooks,
		consolidation: deps.Consolidation,
		artifacts:     deps.Artifacts,
		knowledge:     deps.Knowledge,
		secrets:       deps.Secrets,
		now:           nowFn,
		logger:        logger,
	}, nil
}

func (s *Service) Crypto() *CryptoRegistry {
	if s == nil {
		return nil
	}
	return s.crypto
}

func (s *Service) Keys() *KeyStore {
	if s == nil {
		return nil
	}
	return s.keys
}

type ExportRequest struct {
	OutputPath string `json:"output"`
	Encrypted  *bool  `json:"encrypted,omitempty"`
	KeyID      string `json:"key_id,omitempty"`
	ArchiveID  string `json:"archive_id,omitempty"`
	// Selection is set by in-process callers only.
	Selection *Selection `json:"-"`
}

type ExportResult struct {
	ArchiveID                string `json:"archive_id"`
	FormatVersion            string `json:"format_version"`
	Encrypted                bool   `json:"encrypted"`
	SigAlg                   string `json:"sig_alg"`
	EncAlg                   string `json:"enc_alg"`
	SignerKeyID              string `json:"signer_key_id"`
	ManifestSHA256           string `json:"manifest_sha256"`
	RecordCount              int64  `json:"record_count"`
	ArtifactCount            int64  `json:"artifact_count"`
	TombstoneChainHeadSHA256 string `json:"tombstone_chain_head_sha256"`
	OutputPath               string `json:"output"`
}

type VerifyRequest struct {
	InputPath string `json:"input"`
}

type VerifyResult struct {
	Valid                    bool   `json:"valid"`
	ArchiveID                string `json:"archive_id"`
	FormatVersion            string `json:"format_version"`
	Encrypted                bool   `json:"encrypted"`
	SigAlg                   string `json:"sig_alg"`
	EncAlg                   string `json:"enc_alg"`
	OuterSignerKeyID         string `json:"outer_signer_key_id"`
	InnerSignerKeyID         string `json:"inner_signer_key_id"`
	InnerKeyStatus           string `json:"inner_key_status"`
	ManifestSHA256           string `json:"manifest_sha256"`
	RecordCount              int64  `json:"record_count"`
	ArtifactCount            int64  `json:"artifact_count"`
	TombstoneCount           int64  `json:"tombstone_count"`
	TombstoneChainHeadSHA256 string `json:"tombstone_chain_head_sha256"`
}

type ImportRequest struct {
	InputPath string `json:"input"`
}

type ImportResult struct {
	ArchiveID           string `json:"archive_id"`
	ManifestSHA256      string `json:"manifest_sha256"`
	SessionsImported    int64  `json:"sessions_imported"`
	EventsImported      int64  `json:"events_imported"`
	MemoryImported      int64  `json:"memory_imported"`
	ProfileImported     int64  `json:"profile_imported"`
	EvidenceImported    int64  `json:"evidence_imported"`
	GoalsImported       int64  `json:"goals_imported"`
	PlaybooksImported   int64  `json:"playbooks_imported"`
	ArtifactsAdded      int64  `json:"artifacts_imported"`
	TombstonesAdded     int64  `json:"tombstones_imported"`
	SkippedTombstone    int64  `json:"skipped_tombstoned"`
	RetroactivelyPurged int64  `json:"retroactively_purged"`
}

type RewrapRequest struct {
	InputPath  string `json:"input"`
	OutputPath string `json:"output"`
	NewKeyID   string `json:"new_key_id,omitempty"`
	NewSigAlg  string `json:"new_sig_alg,omitempty"`
	NewEncAlg  string `json:"new_enc_alg,omitempty"`
}

type RewrapResult struct {
	ArchiveID           string `json:"archive_id"`
	InnerManifestSHA256 string `json:"inner_manifest_sha256"`
	OldKeyID            string `json:"old_key_id"`
	NewKeyID            string `json:"new_key_id"`
	NewSigAlg           string `json:"new_sig_alg"`
	NewEncAlg           string `json:"new_enc_alg"`
	OutputPath          string `json:"output"`
}

type ForgetRequest struct {
	TargetKind string `json:"target_kind"`
	TargetID   string `json:"target_id"`
	Reason     string `json:"reason,omitempty"`
	KeyID      string `json:"key_id,omitempty"`
}

type ForgetResult struct {
	TombstoneID          string   `json:"tombstone_id"`
	Seq                  int64    `json:"seq"`
	TargetKind           string   `json:"target_kind"`
	TargetID             string   `json:"target_id"`
	PrevTombstoneSHA256  string   `json:"prev_tombstone_sha256"`
	EntrySHA256          string   `json:"entry_sha256"`
	SigAlg               string   `json:"sig_alg"`
	SignerKeyID          string   `json:"signer_key_id"`
	Purged               bool     `json:"purged"`
	AffectedChildForkIDs []string `json:"affected_child_fork_ids,omitempty"`
}

type RebuildIndicesRequest struct {
	BatchSize int `json:"batch_size,omitempty"`
}

type RebuildIndicesResult struct {
	MemoryFTSRebuilt         bool `json:"memory_fts_rebuilt"`
	MemoryEmbeddingsRebuilt  int  `json:"memory_embeddings_rebuilt"`
	ProfileFTSRebuilt        bool `json:"profile_fts_rebuilt"`
	ProfileEmbeddingsRebuilt int  `json:"profile_embeddings_rebuilt"`
	KnowledgeChunksRebuilt   int  `json:"knowledge_chunks_rebuilt"`
	TotalDerivedItemsRebuilt int  `json:"total_derived_items_rebuilt"`
}

func (s *Service) Export(ctx context.Context, ownerID string, req *ExportRequest) (ExportResult, error) {
	if s == nil || s.store == nil || s.keys == nil {
		return ExportResult{}, errorf(ErrorCodeUnavailable, "archive service is unavailable")
	}
	if ctx == nil {
		return ExportResult{}, errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return ExportResult{}, errorf(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	if req == nil {
		return ExportResult{}, errorf(ErrorCodeInvalidArgument, "export request must not be nil")
	}
	encrypted := s.cfg.DefaultEncrypted
	if req.Encrypted != nil {
		encrypted = *req.Encrypted
	}
	if req.Selection != nil {
		encrypted = false
	}
	outputPath := strings.TrimSpace(req.OutputPath)
	if outputPath == "" {
		if s.cfg.Directory == "" {
			return ExportResult{}, errorf(ErrorCodeInvalidArgument, "export output path is required")
		}
		ext := ".aura"
		if !encrypted {
			ext = ".tar"
		}
		outputPath = filepath.Join(s.cfg.Directory, "archive-"+s.now().UTC().Format("20060102T150405Z")+ext)
	}

	key, err := s.resolveOwnerKey(req.KeyID)
	if err != nil {
		return ExportResult{}, err
	}

	sessions, err := s.listSessions(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}
	events, err := s.listEvents(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}
	memoryDocs, err := s.listMemoryDocs(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}
	profileFacts, err := s.listProfileFacts(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}
	profileEvidence, err := s.listProfileEvidence(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}
	profileForgetTombstones, err := s.listProfileForgetTombstones(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}
	goals, err := s.listGoals(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}
	goalEnvelopes, err := s.listGoalEnvelopes(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}
	goalPlans, err := s.listGoalPlans(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}
	var playbooks []PlaybookRecord
	hasPlaybooks := s.playbooks != nil
	if hasPlaybooks {
		playbooks, err = s.playbooks.ListOwnerPlaybooks(ctx, ownerID)
		if err != nil {
			return ExportResult{}, err
		}
	}
	tombstones, err := s.store.ListTombstones(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}
	artifacts, err := s.listArtifacts(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}

	if req.Selection != nil {
		records := exportRecords{
			sessions: sessions, events: events, memoryDocs: memoryDocs, profileFacts: profileFacts,
			profileEvidence: profileEvidence, profileForgets: profileForgetTombstones,
			goals: goals, goalEnvelopes: goalEnvelopes, goalPlans: goalPlans, playbooks: playbooks,
			tombstones: tombstones, artifacts: artifacts,
		}
		if err := s.applySelection(ctx, req.Selection, &records); err != nil {
			return ExportResult{}, err
		}
		sessions, events, memoryDocs, profileFacts = records.sessions, records.events, records.memoryDocs, records.profileFacts
		profileEvidence, profileForgetTombstones = records.profileEvidence, records.profileForgets
		goals, goalEnvelopes, goalPlans, playbooks = records.goals, records.goalEnvelopes, records.goalPlans, records.playbooks
		tombstones, artifacts = records.tombstones, records.artifacts
	}

	sortSessions(sessions)
	sortEvents(events)
	sortMemoryDocs(memoryDocs)
	sortProfileFacts(profileFacts)
	sortProfileEvidence(profileEvidence)
	sortProfileForgetTombstones(profileForgetTombstones)
	sortGoals(goals)
	sortGoalEnvelopes(goalEnvelopes)
	sortGoalPlans(goalPlans)
	sortPlaybooks(playbooks)
	sortTombstonesBySeq(tombstones)
	sortArtifacts(artifacts)

	if !encrypted && req.Selection == nil {
		if err := s.screenPlaintextRecords(
			ctx, sessions, events, memoryDocs, profileFacts, profileEvidence,
			profileForgetTombstones, goals, goalEnvelopes, goalPlans, playbooks, tombstones, artifacts,
		); err != nil {
			return ExportResult{}, err
		}
	}

	streamMap := make(map[string][]byte, 12)
	streamSpecs := make([]ManifestStream, 0, 12)
	var totalRecords int64

	addStream := func(name string, raw []byte, count int) {
		streamMap[name] = raw
		streamSpecs = append(streamSpecs, ManifestStream{
			Name:        name,
			RecordCount: int64(count),
			SHA256:      sha256Hex(raw),
			ByteSize:    int64(len(raw)),
		})
		totalRecords += int64(count)
	}

	rawSessions, err := encodeJSONLStream(sessions)
	if err != nil {
		return ExportResult{}, err
	}
	addStream(StreamSessions, rawSessions, len(sessions))

	rawEvents, err := encodeJSONLStream(events)
	if err != nil {
		return ExportResult{}, err
	}
	addStream(StreamEvents, rawEvents, len(events))

	rawArtRefs, err := encodeJSONLStream(artifacts)
	if err != nil {
		return ExportResult{}, err
	}
	addStream(StreamArtifactRefs, rawArtRefs, len(artifacts))

	rawMem, err := encodeJSONLStream(memoryDocs)
	if err != nil {
		return ExportResult{}, err
	}
	addStream(StreamMemoryDocuments, rawMem, len(memoryDocs))

	rawProf, err := encodeJSONLStream(profileFacts)
	if err != nil {
		return ExportResult{}, err
	}
	addStream(StreamProfileFacts, rawProf, len(profileFacts))

	rawEvid, err := encodeJSONLStream(profileEvidence)
	if err != nil {
		return ExportResult{}, err
	}
	addStream(StreamProfileEvidence, rawEvid, len(profileEvidence))

	rawGoals, err := encodeJSONLStream(goals)
	if err != nil {
		return ExportResult{}, err
	}
	addStream(StreamGoals, rawGoals, len(goals))

	rawGoalEnvs, err := encodeJSONLStream(goalEnvelopes)
	if err != nil {
		return ExportResult{}, err
	}
	addStream(StreamGoalEnvelopes, rawGoalEnvs, len(goalEnvelopes))

	rawGoalPlans, err := encodeJSONLStream(goalPlans)
	if err != nil {
		return ExportResult{}, err
	}
	addStream(StreamGoalPlans, rawGoalPlans, len(goalPlans))

	rawTombs, err := encodeJSONLStream(tombstones)
	if err != nil {
		return ExportResult{}, err
	}
	addStream(StreamTombstones, rawTombs, len(tombstones))

	if len(profileForgetTombstones) > 0 {
		rawPFT, pftErr := encodeJSONLStream(profileForgetTombstones)
		if pftErr != nil {
			return ExportResult{}, pftErr
		}
		addStream(StreamProfileForgetTombstone, rawPFT, len(profileForgetTombstones))
	}

	if hasPlaybooks {
		rawPlaybooks, pbErr := encodeJSONLStream(playbooks)
		if pbErr != nil {
			return ExportResult{}, pbErr
		}
		addStream(StreamPlaybooks, rawPlaybooks, len(playbooks))
	}

	if req.Selection != nil {
		for name, records := range req.Selection.Extra {
			if _, taken := streamMap[name]; taken {
				return ExportResult{}, errorf(ErrorCodeInvalidArgument, "export stream %q already exists", name)
			}
			raw, err := s.extraStream(records)
			if err != nil {
				return ExportResult{}, err
			}
			addStream(name, raw, len(records))
		}
	}

	slices.SortFunc(streamSpecs, func(a, b ManifestStream) int {
		return cmp.Compare(a.Name, b.Name)
	})

	manifestArtifacts := make([]ManifestArtifact, 0, len(artifacts))
	blobs := make(map[string][]byte, len(artifacts))
	seenBlobs := make(map[string]struct{}, len(artifacts))
	for i := range artifacts {
		art := &artifacts[i]
		blobBytes, err := s.artifacts.ReadBlob(ctx, art.BlobDigest)
		if err != nil {
			return ExportResult{}, err
		}
		if sha256Hex(blobBytes) != art.BlobDigest {
			return ExportResult{}, errorf(ErrorCodeVerificationFailed, "artifact blob digest mismatch during export")
		}
		if !encrypted && isTextMediaType(art.MediaType) {
			if _, matched := secret.MatchSensitive(string(blobBytes), s.secrets); matched {
				s.logger.WarnContext(ctx, "archive plaintext export blocked by secret screen",
					"component", "archive",
					"stream", art.BlobDigest,
					"record_id", art.ID,
				)
				return ExportResult{}, errorf(ErrorCodeSecretDetected, "plaintext export blocked: secret detected in blob %q record %q", art.BlobDigest, art.ID)
			}
		}
		if _, dup := seenBlobs[art.BlobDigest]; !dup {
			seenBlobs[art.BlobDigest] = struct{}{}
			blobs[art.BlobDigest] = blobBytes
			manifestArtifacts = append(manifestArtifacts, ManifestArtifact{
				SHA256:    art.BlobDigest,
				MediaType: art.MediaType,
				ByteSize:  int64(len(blobBytes)),
			})
		}
	}
	slices.SortFunc(manifestArtifacts, func(a, b ManifestArtifact) int {
		return cmp.Compare(a.SHA256, b.SHA256)
	})

	chainHead := genesisTombstoneHash
	if len(tombstones) > 0 {
		chainHead = tombstones[len(tombstones)-1].EntrySHA256
	}

	now := s.now().UTC()
	archiveID := strings.TrimSpace(req.ArchiveID)
	if archiveID == "" {
		archiveID = "arc_" + randomHex(12)
	}
	encAlg := EncAlgNone
	if encrypted {
		encAlg = key.EncAlg
	}

	manifest := Manifest{
		FormatVersion:            FormatVersion,
		ArchiveID:                archiveID,
		OwnerID:                  ownerID,
		CreatedAt:                now.Format(time.RFC3339Nano),
		HashAlg:                  HashAlgSHA256,
		SigAlg:                   key.SigAlg,
		SignerKeyID:              key.KeyID,
		Streams:                  streamSpecs,
		Artifacts:                manifestArtifacts,
		TombstoneChainHeadSHA256: chainHead,
	}
	sigSuite, err := s.crypto.SigningSuite(key.SigAlg)
	if err != nil {
		return ExportResult{}, err
	}
	signBytes, err := ManifestSigningBytes(&manifest)
	if err != nil {
		return ExportResult{}, err
	}
	sig, err := sigSuite.Sign(key.SignPrivate, signBytes)
	if err != nil {
		return ExportResult{}, err
	}
	manifest.ManifestSignatureB64 = base64.StdEncoding.EncodeToString(sig)
	manifestBytes, err := CanonicalJSON(manifest)
	if err != nil {
		return ExportResult{}, err
	}

	payload := bundlePayload{
		ManifestBytes: manifestBytes,
		Manifest:      manifest,
		Streams:       streamMap,
		Blobs:         blobs,
	}

	if encrypted {
		if _, err := sealArchiveEnvelopeToFile(outputPath, s.crypto, &payload, &key, s.cfg.ChunkSize); err != nil {
			return ExportResult{}, err
		}
	} else {
		if err := writePlaintextBundle(outputPath, &payload); err != nil {
			return ExportResult{}, err
		}
	}

	manifestSHA := sha256Hex(manifestBytes)
	suiteLabel := key.SigAlg + "/" + encAlg
	if err := s.store.AppendAuditLog(ctx, &AuditLogEntry{
		OwnerID:        ownerID,
		Action:         ActionExport,
		ArchiveID:      archiveID,
		ManifestSHA256: manifestSHA,
		CryptoSuite:    suiteLabel,
		RecordCount:    totalRecords,
		ArtifactCount:  int64(len(manifestArtifacts)),
	}); err != nil {
		return ExportResult{}, err
	}

	return ExportResult{
		ArchiveID:                archiveID,
		FormatVersion:            FormatVersion,
		Encrypted:                encrypted,
		SigAlg:                   key.SigAlg,
		EncAlg:                   encAlg,
		SignerKeyID:              key.KeyID,
		ManifestSHA256:           manifestSHA,
		RecordCount:              totalRecords,
		ArtifactCount:            int64(len(manifestArtifacts)),
		TombstoneChainHeadSHA256: chainHead,
		OutputPath:               outputPath,
	}, nil
}

func (s *Service) Verify(ctx context.Context, ownerID string, req *VerifyRequest) (VerifyResult, error) {
	if s == nil {
		return VerifyResult{}, errorf(ErrorCodeUnavailable, "archive service is unavailable")
	}
	if ctx == nil {
		return VerifyResult{}, errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if req == nil || strings.TrimSpace(req.InputPath) == "" {
		return VerifyResult{}, errorf(ErrorCodeInvalidArgument, "archive input path is required")
	}
	opened, err := openAndVerifyBundle(req.InputPath, s.crypto, s.keyResolver())
	if err != nil {
		return VerifyResult{}, err
	}
	m := &opened.Payload.Manifest
	var totalRecords, tombstoneCount int64
	for _, st := range m.Streams {
		totalRecords += st.RecordCount
		if st.Name == StreamTombstones {
			tombstoneCount = st.RecordCount
		}
	}
	sigAlg := m.SigAlg
	encAlg := EncAlgNone
	if opened.Envelope != nil {
		sigAlg = opened.Envelope.SigAlg
		encAlg = opened.Envelope.EncAlg
	}
	if s.store != nil && strings.TrimSpace(ownerID) != "" {
		_ = s.store.AppendAuditLog(ctx, &AuditLogEntry{
			OwnerID:        ownerID,
			Action:         ActionVerify,
			ArchiveID:      m.ArchiveID,
			ManifestSHA256: opened.InnerManifestSHA256,
			CryptoSuite:    sigAlg + "/" + encAlg,
			RecordCount:    totalRecords,
			ArtifactCount:  int64(len(m.Artifacts)),
		})
	}
	return VerifyResult{
		Valid:                    true,
		ArchiveID:                m.ArchiveID,
		FormatVersion:            m.FormatVersion,
		Encrypted:                opened.Encrypted,
		SigAlg:                   sigAlg,
		EncAlg:                   encAlg,
		OuterSignerKeyID:         opened.OuterSignerKeyID,
		InnerSignerKeyID:         opened.InnerSignerKeyID,
		InnerKeyStatus:           opened.InnerKeyStatus,
		ManifestSHA256:           opened.InnerManifestSHA256,
		RecordCount:              totalRecords,
		ArtifactCount:            int64(len(m.Artifacts)),
		TombstoneCount:           tombstoneCount,
		TombstoneChainHeadSHA256: m.TombstoneChainHeadSHA256,
	}, nil
}

func (s *Service) PreviewImport(ctx context.Context, _ string, req *ImportRequest) (VerifyResult, error) {
	if s == nil {
		return VerifyResult{}, errorf(ErrorCodeUnavailable, "archive service is unavailable")
	}
	if ctx == nil {
		return VerifyResult{}, errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if req == nil || strings.TrimSpace(req.InputPath) == "" {
		return VerifyResult{}, errorf(ErrorCodeInvalidArgument, "archive input path is required")
	}
	return s.Verify(ctx, "", &VerifyRequest{InputPath: req.InputPath})
}

func (s *Service) Import(ctx context.Context, ownerID string, req *ImportRequest) (ImportResult, error) {
	if s == nil || s.store == nil {
		return ImportResult{}, errorf(ErrorCodeUnavailable, "archive service is unavailable")
	}
	if ctx == nil {
		return ImportResult{}, errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return ImportResult{}, errorf(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	if req == nil || strings.TrimSpace(req.InputPath) == "" {
		return ImportResult{}, errorf(ErrorCodeInvalidArgument, "archive input path is required")
	}

	opened, err := openAndVerifyBundle(req.InputPath, s.crypto, s.keyResolver())
	if err != nil {
		return ImportResult{}, err
	}
	if opened.Payload.Manifest.OwnerID != ownerID {
		return ImportResult{}, errorf(ErrorCodeForbidden, "archive owner mismatch")
	}

	sessions, err := decodeJSONLStream[SessionRecord](opened.Payload.Streams[StreamSessions])
	if err != nil {
		return ImportResult{}, err
	}
	events, err := decodeJSONLStream[EventRecord](opened.Payload.Streams[StreamEvents])
	if err != nil {
		return ImportResult{}, err
	}
	memoryDocs, err := decodeJSONLStream[MemoryDocumentRecord](opened.Payload.Streams[StreamMemoryDocuments])
	if err != nil {
		return ImportResult{}, err
	}
	profileFacts, err := decodeJSONLStream[ProfileFactRecord](opened.Payload.Streams[StreamProfileFacts])
	if err != nil {
		return ImportResult{}, err
	}
	profileEvidence, err := decodeJSONLStream[ProfileEvidenceRecord](opened.Payload.Streams[StreamProfileEvidence])
	if err != nil {
		return ImportResult{}, err
	}
	profileForgetTombstones, err := decodeJSONLStream[ProfileForgetTombstoneRecord](opened.Payload.Streams[StreamProfileForgetTombstone])
	if err != nil {
		return ImportResult{}, err
	}
	goals, err := decodeJSONLStream[GoalRecord](opened.Payload.Streams[StreamGoals])
	if err != nil {
		return ImportResult{}, err
	}
	goalEnvelopes, err := decodeJSONLStream[GoalEnvelopeRecord](opened.Payload.Streams[StreamGoalEnvelopes])
	if err != nil {
		return ImportResult{}, err
	}
	goalPlans, err := decodeJSONLStream[GoalPlanRecord](opened.Payload.Streams[StreamGoalPlans])
	if err != nil {
		return ImportResult{}, err
	}
	playbooks, err := decodeJSONLStream[PlaybookRecord](opened.Payload.Streams[StreamPlaybooks])
	if err != nil {
		return ImportResult{}, err
	}
	artifactRefs, err := decodeJSONLStream[ArtifactRecord](opened.Payload.Streams[StreamArtifactRefs])
	if err != nil {
		return ImportResult{}, err
	}
	archiveTombstones, err := decodeJSONLStream[Tombstone](opened.Payload.Streams[StreamTombstones])
	if err != nil {
		return ImportResult{}, err
	}

	if err := validateImportedOwners(ownerID, sessions, memoryDocs, profileFacts, profileForgetTombstones, goals, playbooks, archiveTombstones); err != nil {
		return ImportResult{}, err
	}

	eventToSession := make(map[string]string, len(events))
	for i := range events {
		eventToSession[events[i].ID] = events[i].SessionID
	}

	var res ImportResult
	res.ArchiveID = opened.Payload.Manifest.ArchiveID
	res.ManifestSHA256 = opened.InnerManifestSHA256

	var blobsToUnlink []string
	err = sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		for i := range archiveTombstones {
			inserted, tErr := s.store.MergeTombstone(txCtx, &archiveTombstones[i])
			if tErr != nil {
				return tErr
			}
			if inserted {
				res.TombstonesAdded++
			}
		}

		allTombstones, tErr := s.store.ListTombstones(txCtx, ownerID)
		if tErr != nil {
			return tErr
		}
		tombstoned := buildTombstoneSet(allTombstones)

		for i := range archiveTombstones {
			t := &archiveTombstones[i]
			purged, unlinked, pErr := s.purgeTargetInTx(txCtx, ownerID, t.TargetKind, t.TargetID)
			if pErr != nil {
				return pErr
			}
			if purged {
				res.RetroactivelyPurged++
			}
			blobsToUnlink = append(blobsToUnlink, unlinked...)
		}

		if s.sessions != nil {
			var pendingForks []SessionForkRecord
			for i := range sessions {
				rec := &sessions[i]
				if isTombstoned(tombstoned, TargetKindSession, rec.ID) {
					res.SkippedTombstone++
					continue
				}
				inserted, sErr := s.sessions.ImportSession(txCtx, rec)
				if sErr != nil {
					return sErr
				}
				if inserted {
					res.SessionsImported++
				}
				pendingForks = append(pendingForks, rec.Forks...)
			}
			for i := range pendingForks {
				fk := &pendingForks[i]
				if isTombstoned(tombstoned, TargetKindSession, fk.SourceSessionID) ||
					isTombstoned(tombstoned, TargetKindSession, fk.ChildSessionID) {
					res.SkippedTombstone++
					continue
				}
				if _, fErr := s.sessions.ImportSessionFork(txCtx, fk); fErr != nil {
					return fErr
				}
			}
			for i := range events {
				rec := &events[i]
				if isTombstoned(tombstoned, TargetKindSession, rec.SessionID) {
					res.SkippedTombstone++
					continue
				}
				inserted, eErr := s.sessions.ImportEvent(txCtx, rec)
				if eErr != nil {
					return eErr
				}
				if inserted {
					res.EventsImported++
				}
			}
		}

		if s.memory != nil {
			for i := range memoryDocs {
				rec := &memoryDocs[i]
				if isTombstoned(tombstoned, TargetKindMemoryDocument, rec.ID) ||
					isTombstoned(tombstoned, TargetKindSession, rec.SessionID) {
					res.SkippedTombstone++
					continue
				}
				inserted, mErr := s.memory.ImportDocument(txCtx, rec)
				if mErr != nil {
					return mErr
				}
				if inserted {
					res.MemoryImported++
				}
			}
		}

		if s.profile != nil {
			importedFacts := make([]ProfileFactRecord, 0, len(profileFacts))
			for i := range profileFacts {
				rec := &profileFacts[i]
				if isTombstoned(tombstoned, TargetKindProfileFact, rec.ID) {
					res.SkippedTombstone++
					continue
				}
				inserted, pErr := s.profile.ImportFactWithoutLinks(txCtx, rec)
				if pErr != nil {
					return pErr
				}
				if inserted {
					res.ProfileImported++
				}
				importedFacts = append(importedFacts, *rec)
			}
			for i := range importedFacts {
				rec := &importedFacts[i]
				var conflictsWith, supersededBy, resumes *string
				if rec.ConflictsWithID != nil && !isTombstoned(tombstoned, TargetKindProfileFact, *rec.ConflictsWithID) {
					conflictsWith = rec.ConflictsWithID
				}
				if rec.SupersededByID != nil && !isTombstoned(tombstoned, TargetKindProfileFact, *rec.SupersededByID) {
					supersededBy = rec.SupersededByID
				}
				if rec.ResumesID != nil && !isTombstoned(tombstoned, TargetKindProfileFact, *rec.ResumesID) {
					resumes = rec.ResumesID
				}
				if conflictsWith != nil || supersededBy != nil || resumes != nil {
					if err := s.profile.UpdateFactLinks(txCtx, ownerID, rec.ID, conflictsWith, supersededBy, resumes, rec.ResumesUntil); err != nil {
						return err
					}
				}
			}
			for i := range profileEvidence {
				rec := &profileEvidence[i]
				if isTombstoned(tombstoned, TargetKindProfileFact, rec.FactID) {
					res.SkippedTombstone++
					continue
				}
				if rec.SourceDocID != nil && isTombstoned(tombstoned, TargetKindMemoryDocument, *rec.SourceDocID) {
					res.SkippedTombstone++
					continue
				}
				if rec.SourceEventID != nil {
					if sessID, ok := eventToSession[*rec.SourceEventID]; ok && isTombstoned(tombstoned, TargetKindSession, sessID) {
						res.SkippedTombstone++
						continue
					}
				}
				inserted, eErr := s.profile.ImportEvidence(txCtx, rec)
				if eErr != nil {
					return eErr
				}
				if inserted {
					res.EvidenceImported++
				}
			}
			for i := range profileForgetTombstones {
				if _, pftErr := s.profile.ImportForgetTombstone(txCtx, &profileForgetTombstones[i]); pftErr != nil {
					return pftErr
				}
			}
		}

		if s.goals != nil {
			for i := range goals {
				rec := &goals[i]
				inserted, gErr := s.goals.ImportGoal(txCtx, rec)
				if gErr != nil {
					return gErr
				}
				if inserted {
					res.GoalsImported++
				}
			}
			for i := range goalEnvelopes {
				if _, geErr := s.goals.ImportGoalEnvelope(txCtx, &goalEnvelopes[i]); geErr != nil {
					return geErr
				}
			}
			for i := range goalPlans {
				if _, gpErr := s.goals.ImportGoalPlan(txCtx, &goalPlans[i]); gpErr != nil {
					return gpErr
				}
			}
		}

		if s.playbooks != nil {
			for i := range playbooks {
				rec := &playbooks[i]
				if isTombstoned(tombstoned, TargetKindPlaybook, rec.ID) {
					res.SkippedTombstone++
					continue
				}
				inserted, pbErr := s.playbooks.ImportPlaybook(txCtx, rec)
				if pbErr != nil {
					return pbErr
				}
				if inserted {
					res.PlaybooksImported++
				}
			}
		}

		if s.artifacts != nil {
			for i := range artifactRefs {
				art := &artifactRefs[i]
				if isTombstoned(tombstoned, TargetKindArtifact, art.ID) ||
					(art.SessionID != "" && isTombstoned(tombstoned, TargetKindSession, art.SessionID)) {
					res.SkippedTombstone++
					continue
				}
				blobBytes, ok := opened.Payload.Blobs[art.BlobDigest]
				if !ok {
					return errorf(ErrorCodeVerificationFailed, "missing blob payload for artifact %q", art.ID)
				}
				inserted, aErr := s.artifacts.ImportArtifact(txCtx, art, blobBytes)
				if aErr != nil {
					return aErr
				}
				if inserted {
					res.ArtifactsAdded++
				}
			}
		}

		encAlg := EncAlgNone
		if opened.Envelope != nil {
			encAlg = opened.Envelope.EncAlg
		}
		totalImported := res.SessionsImported + res.EventsImported + res.MemoryImported + res.ProfileImported + res.EvidenceImported + res.GoalsImported + res.PlaybooksImported
		return s.store.AppendAuditLog(txCtx, &AuditLogEntry{
			OwnerID:        ownerID,
			Action:         ActionImport,
			ArchiveID:      res.ArchiveID,
			ManifestSHA256: res.ManifestSHA256,
			CryptoSuite:    opened.Payload.Manifest.SigAlg + "/" + encAlg,
			RecordCount:    totalImported,
			ArtifactCount:  res.ArtifactsAdded,
		})
	})
	if err != nil {
		return ImportResult{}, err
	}
	if s.artifacts != nil && len(blobsToUnlink) > 0 {
		s.artifacts.UnlinkBlobs(blobsToUnlink)
	}
	return res, nil
}

func (s *Service) PreviewRewrap(ctx context.Context, _ string, req *RewrapRequest) (VerifyResult, error) {
	if s == nil {
		return VerifyResult{}, errorf(ErrorCodeUnavailable, "archive service is unavailable")
	}
	if ctx == nil {
		return VerifyResult{}, errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if req == nil || strings.TrimSpace(req.InputPath) == "" {
		return VerifyResult{}, errorf(ErrorCodeInvalidArgument, "archive input path is required")
	}
	res, err := s.Verify(ctx, "", &VerifyRequest{InputPath: req.InputPath})
	if err != nil {
		return VerifyResult{}, err
	}
	if !res.Encrypted {
		return VerifyResult{}, errorf(ErrorCodeInvalidArgument, "archive rewrap requires an encrypted archive envelope")
	}
	return res, nil
}

func (s *Service) Rewrap(ctx context.Context, ownerID string, req *RewrapRequest) (RewrapResult, error) {
	if s == nil || s.store == nil || s.keys == nil {
		return RewrapResult{}, errorf(ErrorCodeUnavailable, "archive service is unavailable")
	}
	if ctx == nil {
		return RewrapResult{}, errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return RewrapResult{}, errorf(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	if req == nil || strings.TrimSpace(req.InputPath) == "" {
		return RewrapResult{}, errorf(ErrorCodeInvalidArgument, "archive input path is required")
	}
	outputPath := strings.TrimSpace(req.OutputPath)
	if outputPath == "" {
		outputPath = req.InputPath
	}

	resolver := s.keyResolver()
	opened, err := openAndVerifyBundle(req.InputPath, s.crypto, resolver)
	if err != nil {
		return RewrapResult{}, err
	}
	if !opened.Encrypted || opened.Envelope == nil {
		return RewrapResult{}, errorf(ErrorCodeInvalidArgument, "archive rewrap requires an encrypted archive envelope")
	}
	oldEnv := *opened.Envelope

	oldEncSuite, err := s.crypto.EncryptionSuite(oldEnv.EncAlg)
	if err != nil {
		return RewrapResult{}, err
	}
	oldEncKey, err := resolver.ResolveDecryptKey(oldEnv.RecipientKeyID)
	if err != nil {
		return RewrapResult{}, err
	}
	oldWrapped, err := decodeEnvelopeWrappedDEK(&oldEnv)
	if err != nil {
		return RewrapResult{}, err
	}
	oldWrapAAD := DEKWrapAAD(oldEnv.EnvelopeVersion, oldEnv.EncAlg, oldEnv.RecipientKeyID, oldEnv.InnerManifestSHA256)
	dek, err := oldEncSuite.UnwrapDEK(oldEncKey.EncPrivate, &oldWrapped, oldWrapAAD)
	if err != nil {
		return RewrapResult{}, err
	}

	var newKey DecodedKey
	if strings.TrimSpace(req.NewKeyID) != "" {
		newKey, err = s.keys.Load(req.NewKeyID)
		if err != nil {
			return RewrapResult{}, err
		}
	} else {
		newSigAlg := cmp.Or(strings.TrimSpace(req.NewSigAlg), oldEnv.SigAlg)
		newEncAlg := cmp.Or(strings.TrimSpace(req.NewEncAlg), oldEnv.EncAlg)
		newKey, err = s.keys.Generate(newSigAlg, newEncAlg, true)
		if err != nil {
			return RewrapResult{}, err
		}
	}

	newEncSuite, err := s.crypto.EncryptionSuite(newKey.EncAlg)
	if err != nil {
		return RewrapResult{}, err
	}
	newSigSuite, err := s.crypto.SigningSuite(newKey.SigAlg)
	if err != nil {
		return RewrapResult{}, err
	}

	inDir := filepath.Dir(req.InputPath)
	inBase := filepath.Base(req.InputPath)
	inRoot, err := os.OpenRoot(inDir)
	if err != nil {
		return RewrapResult{}, wrapError(ErrorCodeIOFailed, "failed to open input archive directory", err)
	}
	defer func() { _ = inRoot.Close() }()
	inFile, err := inRoot.Open(inBase)
	if err != nil {
		return RewrapResult{}, wrapError(ErrorCodeIOFailed, "failed to open input archive file", err)
	}
	defer func() { _ = inFile.Close() }()
	if _, isFramed, hdrErr := readFramedEnvelopeHeader(inFile); hdrErr != nil || !isFramed {
		return RewrapResult{}, errorf(ErrorCodeVerificationFailed, "input archive is not a valid framed envelope")
	}

	outDir := filepath.Dir(outputPath)
	if err := os.MkdirAll(outDir, os.FileMode(keyDirMode)); err != nil {
		return RewrapResult{}, wrapError(ErrorCodeIOFailed, "failed to create destination directory", err)
	}
	ctStage, err := os.CreateTemp(outDir, ".archive-rewrap-ct-*")
	if err != nil {
		return RewrapResult{}, wrapError(ErrorCodeIOFailed, "failed to create rewrap staging file", err)
	}
	ctStagePath := ctStage.Name()
	defer func() { _ = os.Remove(ctStagePath) }()

	newEnv := Envelope{
		EnvelopeVersion:       EnvelopeVersion,
		EncAlg:                newEncSuite.Algorithm(),
		KDFAlg:                newEncSuite.KDFAlgorithm(),
		RecipientKeyID:        newKey.KeyID,
		PayloadAEADAlg:        newEncSuite.PayloadAEADAlgorithm(),
		ChunkSize:             oldEnv.ChunkSize,
		PayloadNoncePrefixB64: oldEnv.PayloadNoncePrefixB64,
		CiphertextSHA256:      oldEnv.CiphertextSHA256,
		InnerManifestSHA256:   oldEnv.InnerManifestSHA256,
		SigAlg:                newSigSuite.Algorithm(),
		SignerKeyID:           newKey.KeyID,
	}

	outDEK := dek
	if newEncSuite.Algorithm() != oldEncSuite.Algorithm() {
		oldNoncePrefix, decErr := base64.StdEncoding.DecodeString(oldEnv.PayloadNoncePrefixB64)
		if decErr != nil {
			_ = ctStage.Close()
			return RewrapResult{}, wrapError(ErrorCodeVerificationFailed, "invalid payload nonce prefix encoding", decErr)
		}
		oldPrefixSHA, pErr := EnvelopeHeaderPrefixSHA256(&oldEnv)
		if pErr != nil {
			_ = ctStage.Close()
			return RewrapResult{}, pErr
		}
		outDEK = make([]byte, dekSizeBytes)
		if _, err := io.ReadFull(rand.Reader, outDEK); err != nil {
			_ = ctStage.Close()
			return RewrapResult{}, wrapError(ErrorCodeCryptoFailed, "failed to generate replacement DEK", err)
		}
		newNoncePrefix := make([]byte, payloadNoncePrefixSize)
		if _, err := io.ReadFull(rand.Reader, newNoncePrefix); err != nil {
			_ = ctStage.Close()
			return RewrapResult{}, wrapError(ErrorCodeCryptoFailed, "failed to generate replacement nonce prefix", err)
		}
		newEnv.PayloadNoncePrefixB64 = base64.StdEncoding.EncodeToString(newNoncePrefix)
		newEnv.ChunkSize = s.cfg.ChunkSize
		newPrefixSHA, pErr := EnvelopeHeaderPrefixSHA256(&newEnv)
		if pErr != nil {
			_ = ctStage.Close()
			return RewrapResult{}, pErr
		}

		pr, pw := io.Pipe()
		openErrCh := make(chan error, 1)
		go func() {
			oErr := oldEncSuite.OpenStream(dek, oldPrefixSHA, oldNoncePrefix, oldEnv.ChunkSize, inFile, pw)
			_ = pw.CloseWithError(oErr)
			openErrCh <- oErr
		}()
		ctSHA, sErr := newEncSuite.SealStream(outDEK, newPrefixSHA, newNoncePrefix, newEnv.ChunkSize, pr, ctStage)
		_ = pr.Close()
		oErr := <-openErrCh
		if oErr != nil {
			_ = ctStage.Close()
			return RewrapResult{}, oErr
		}
		if sErr != nil {
			_ = ctStage.Close()
			return RewrapResult{}, sErr
		}
		newEnv.CiphertextSHA256 = ctSHA
	} else {
		if _, err := io.Copy(ctStage, inFile); err != nil {
			_ = ctStage.Close()
			return RewrapResult{}, wrapError(ErrorCodeIOFailed, "failed to copy encrypted payload", err)
		}
	}

	if _, err := ctStage.Seek(0, io.SeekStart); err != nil {
		_ = ctStage.Close()
		return RewrapResult{}, wrapError(ErrorCodeIOFailed, "failed to rewind rewrap payload", err)
	}

	newWrapAAD := DEKWrapAAD(newEnv.EnvelopeVersion, newEnv.EncAlg, newEnv.RecipientKeyID, newEnv.InnerManifestSHA256)
	newWrapped, err := newEncSuite.WrapDEK(newKey.EncPublic, outDEK, newWrapAAD)
	if err != nil {
		_ = ctStage.Close()
		return RewrapResult{}, err
	}
	newEnv.KEMEphemeralPubB64 = base64.StdEncoding.EncodeToString(newWrapped.KEMEphemeralPub)
	newEnv.KEMCiphertextB64 = base64.StdEncoding.EncodeToString(newWrapped.KEMCiphertext)
	newEnv.KDFSaltB64 = base64.StdEncoding.EncodeToString(newWrapped.KDFSalt)
	newEnv.WrapNonceB64 = base64.StdEncoding.EncodeToString(newWrapped.WrapNonce)
	newEnv.WrappedDEKB64 = base64.StdEncoding.EncodeToString(newWrapped.Ciphertext)

	newSignBytes, err := EnvelopeSigningBytes(&newEnv)
	if err != nil {
		_ = ctStage.Close()
		return RewrapResult{}, err
	}
	newSig, err := newSigSuite.Sign(newKey.SignPrivate, newSignBytes)
	if err != nil {
		_ = ctStage.Close()
		return RewrapResult{}, err
	}
	newEnv.SignatureB64 = base64.StdEncoding.EncodeToString(newSig)
	newEnvBytes, err := CanonicalJSON(newEnv)
	if err != nil {
		_ = ctStage.Close()
		return RewrapResult{}, err
	}

	stagedOutPath := filepath.Join(outDir, ".archive-rewrap-out-"+randomHex(8))
	defer func() { _ = os.Remove(stagedOutPath) }()
	if err := writeFramedEnvelopeFile(stagedOutPath, newEnvBytes, ctStage); err != nil {
		_ = ctStage.Close()
		return RewrapResult{}, err
	}
	if err := ctStage.Close(); err != nil {
		return RewrapResult{}, wrapError(ErrorCodeIOFailed, "failed to close rewrap staging file", err)
	}

	verified, err := openAndVerifyBundle(stagedOutPath, s.crypto, s.keyResolver())
	if err != nil {
		return RewrapResult{}, err
	}
	if err := os.Rename(stagedOutPath, outputPath); err != nil {
		return RewrapResult{}, wrapError(ErrorCodeIOFailed, "failed to commit rewrapped archive", err)
	}
	if err := syncDir(outDir); err != nil {
		return RewrapResult{}, wrapError(ErrorCodeIOFailed, "failed to sync destination directory", err)
	}

	if err := s.store.AppendAuditLog(ctx, &AuditLogEntry{
		OwnerID:        ownerID,
		Action:         ActionRewrap,
		ArchiveID:      verified.Payload.Manifest.ArchiveID,
		ManifestSHA256: newEnv.InnerManifestSHA256,
		CryptoSuite:    newEnv.SigAlg + "/" + newEnv.EncAlg,
	}); err != nil {
		return RewrapResult{}, err
	}

	return RewrapResult{
		ArchiveID:           verified.Payload.Manifest.ArchiveID,
		InnerManifestSHA256: newEnv.InnerManifestSHA256,
		OldKeyID:            oldEnv.RecipientKeyID,
		NewKeyID:            newKey.KeyID,
		NewSigAlg:           newEnv.SigAlg,
		NewEncAlg:           newEnv.EncAlg,
		OutputPath:          outputPath,
	}, nil
}

func (s *Service) PreviewForget(ctx context.Context, ownerID string, req *ForgetRequest) (ForgetResult, error) {
	if s == nil {
		return ForgetResult{}, errorf(ErrorCodeUnavailable, "archive service is unavailable")
	}
	if ctx == nil {
		return ForgetResult{}, errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return ForgetResult{}, errorf(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	if req == nil || !validTargetKind(req.TargetKind) || strings.TrimSpace(req.TargetID) == "" {
		return ForgetResult{}, errorf(ErrorCodeInvalidArgument, "valid target_kind and non-empty target_id are required")
	}
	var childForks []string
	if req.TargetKind == TargetKindSession && s.sessions != nil {
		var err error
		childForks, err = s.sessions.ListChildForkIDs(ctx, ownerID, req.TargetID)
		if err != nil {
			return ForgetResult{}, err
		}
	}
	return ForgetResult{
		TargetKind:           req.TargetKind,
		TargetID:             req.TargetID,
		Purged:               false,
		AffectedChildForkIDs: childForks,
	}, nil
}

func (s *Service) Forget(ctx context.Context, ownerID string, req *ForgetRequest) (ForgetResult, error) {
	if s == nil || s.store == nil || s.keys == nil {
		return ForgetResult{}, errorf(ErrorCodeUnavailable, "archive service is unavailable")
	}
	if ctx == nil {
		return ForgetResult{}, errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return ForgetResult{}, errorf(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	if req == nil || !validTargetKind(req.TargetKind) || strings.TrimSpace(req.TargetID) == "" {
		return ForgetResult{}, errorf(ErrorCodeInvalidArgument, "valid target_kind and non-empty target_id are required")
	}
	key, err := s.resolveOwnerKey(req.KeyID)
	if err != nil {
		return ForgetResult{}, err
	}
	sigSuite, err := s.crypto.SigningSuite(key.SigAlg)
	if err != nil {
		return ForgetResult{}, err
	}

	var result ForgetResult
	var blobsToUnlink []string
	err = sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		prevSeq, prevHead, hErr := s.store.LatestTombstoneHead(txCtx, ownerID)
		if hErr != nil {
			return hErr
		}
		t := Tombstone{
			ID:                  "tmb_" + randomHex(12),
			OwnerID:             ownerID,
			Seq:                 prevSeq + 1,
			TargetKind:          req.TargetKind,
			TargetID:            req.TargetID,
			Reason:              strings.TrimSpace(req.Reason),
			PrevTombstoneSHA256: prevHead,
			SigAlg:              key.SigAlg,
			SignerKeyID:         key.KeyID,
			CreatedAt:           s.now().UTC().Format(time.RFC3339Nano),
		}
		entryHash, hashErr := ComputeTombstoneHash(prevHead, &t)
		if hashErr != nil {
			return hashErr
		}
		t.EntrySHA256 = entryHash
		sig, sigErr := sigSuite.Sign(key.SignPrivate, []byte(entryHash))
		if sigErr != nil {
			return sigErr
		}
		t.SignatureB64 = base64.StdEncoding.EncodeToString(sig)

		if err := s.store.AppendTombstone(txCtx, &t); err != nil {
			return err
		}

		purged, unlinked, pErr := s.purgeTargetInTx(txCtx, ownerID, req.TargetKind, req.TargetID)
		if pErr != nil {
			return pErr
		}
		blobsToUnlink = append(blobsToUnlink, unlinked...)

		if err := s.store.AppendAuditLog(txCtx, &AuditLogEntry{
			OwnerID:     ownerID,
			Action:      ActionForget,
			CryptoSuite: key.SigAlg,
			RecordCount: 1,
		}); err != nil {
			return err
		}

		result = ForgetResult{
			TombstoneID:         t.ID,
			Seq:                 t.Seq,
			TargetKind:          t.TargetKind,
			TargetID:            t.TargetID,
			PrevTombstoneSHA256: t.PrevTombstoneSHA256,
			EntrySHA256:         t.EntrySHA256,
			SigAlg:              t.SigAlg,
			SignerKeyID:         t.SignerKeyID,
			Purged:              purged,
		}
		return nil
	})
	if err != nil {
		return ForgetResult{}, err
	}
	if s.artifacts != nil && len(blobsToUnlink) > 0 {
		s.artifacts.UnlinkBlobs(blobsToUnlink)
	}
	return result, nil
}

func (s *Service) purgeTargetInTx(ctx context.Context, ownerID, targetKind, targetID string) (purged bool, unlinked []string, err error) {
	switch targetKind {
	case TargetKindSession:
		if s.profile != nil {
			if err := s.profile.DeleteSessionEvidence(ctx, ownerID, targetID); err != nil {
				return false, nil, err
			}
		}
		if s.artifacts != nil {
			var paths []string
			paths, err = s.artifacts.DeleteSessionArtifacts(ctx, ownerID, targetID)
			if err != nil {
				return false, nil, err
			}
			unlinked = append(unlinked, paths...)
		}
		if s.consolidation != nil {
			if err := s.consolidation.EraseTarget(ctx, ownerID, targetKind, targetID); err != nil {
				return false, nil, err
			}
		}
		if s.sessions != nil {
			purged, err = s.sessions.DeleteOwnerSession(ctx, ownerID, targetID)
			if err != nil {
				return false, nil, err
			}
		}
		return purged, unlinked, nil
	case TargetKindMemoryDocument:
		if s.profile != nil {
			if err := s.profile.DeleteDocumentEvidence(ctx, ownerID, targetID); err != nil {
				return false, nil, err
			}
		}
		if s.consolidation != nil {
			if err := s.consolidation.EraseTarget(ctx, ownerID, targetKind, targetID); err != nil {
				return false, nil, err
			}
		}
		if s.memory != nil {
			purged, err = s.memory.DeleteOwnerDocument(ctx, ownerID, targetID)
			return purged, nil, err
		}
	case TargetKindProfileFact:
		if s.profile != nil {
			purged, err = s.profile.DeleteOwnerFact(ctx, ownerID, targetID)
			return purged, nil, err
		}
	case TargetKindArtifact:
		if s.artifacts != nil {
			return s.artifacts.DeleteOwnerArtifact(ctx, ownerID, targetID)
		}
	case TargetKindEntity:
		if s.consolidation != nil {
			if err := s.consolidation.EraseTarget(ctx, ownerID, targetKind, targetID); err != nil {
				return false, nil, err
			}
		}
		if s.profile != nil {
			purged, err = s.profile.DeleteOwnerEntity(ctx, ownerID, targetID)
			return purged, nil, err
		}
	case TargetKindPlaybook:
		if s.consolidation != nil {
			if err := s.consolidation.EraseTarget(ctx, ownerID, targetKind, targetID); err != nil {
				return false, nil, err
			}
		}
		if s.playbooks != nil {
			purged, err = s.playbooks.DeleteOwnerPlaybook(ctx, ownerID, targetID)
			return purged, nil, err
		}
		return false, nil, nil
	}
	return false, nil, nil
}

func (s *Service) RebuildEmbeddings(ctx context.Context, req *RebuildIndicesRequest) (memRebuilt, profRebuilt int, err error) {
	if s == nil || s.store == nil {
		return 0, 0, errorf(ErrorCodeUnavailable, "archive service is unavailable")
	}
	if ctx == nil {
		return 0, 0, errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	batchSize := s.cfg.RebuildBatchSize
	if req != nil && req.BatchSize > 0 {
		if req.BatchSize > MaxRebuildBatchSize {
			return 0, 0, errorf(ErrorCodeInvalidArgument, "batch size must be between 1 and %d", MaxRebuildBatchSize)
		}
		batchSize = req.BatchSize
	}
	if s.memory != nil {
		memRebuilt, err = drainBackfill(ctx, batchSize, s.memory.BackfillEmbeddingsOnce)
		if err != nil {
			return 0, 0, err
		}
	}
	if s.profile != nil {
		profRebuilt, err = drainBackfill(ctx, batchSize, s.profile.BackfillEmbeddingsOnce)
		if err != nil {
			return 0, 0, err
		}
	}
	return memRebuilt, profRebuilt, nil
}

func (s *Service) RebuildLocalIndicesTx(ctx context.Context, ownerID string, memEmbedded, profEmbedded int) (RebuildIndicesResult, error) {
	if s == nil || s.store == nil {
		return RebuildIndicesResult{}, errorf(ErrorCodeUnavailable, "archive service is unavailable")
	}
	if ctx == nil {
		return RebuildIndicesResult{}, errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return RebuildIndicesResult{}, errorf(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	res := RebuildIndicesResult{
		MemoryEmbeddingsRebuilt:  memEmbedded,
		ProfileEmbeddingsRebuilt: profEmbedded,
	}
	if s.memory != nil {
		if err := s.memory.RebuildFTS(ctx); err != nil {
			return RebuildIndicesResult{}, err
		}
		res.MemoryFTSRebuilt = true
	}
	if s.profile != nil {
		if err := s.profile.RebuildFTS(ctx); err != nil {
			return RebuildIndicesResult{}, err
		}
		res.ProfileFTSRebuilt = true
	}
	if s.knowledge != nil {
		chunks, err := s.knowledge.RebuildIndex(ctx)
		if err != nil {
			return RebuildIndicesResult{}, err
		}
		res.KnowledgeChunksRebuilt = chunks
	}
	res.TotalDerivedItemsRebuilt = res.MemoryEmbeddingsRebuilt + res.ProfileEmbeddingsRebuilt + res.KnowledgeChunksRebuilt
	if err := s.store.AppendAuditLog(ctx, &AuditLogEntry{
		OwnerID:     ownerID,
		Action:      ActionRebuildIndices,
		RecordCount: int64(res.TotalDerivedItemsRebuilt),
	}); err != nil {
		return RebuildIndicesResult{}, err
	}
	return res, nil
}

func (s *Service) RebuildIndices(ctx context.Context, ownerID string, req *RebuildIndicesRequest) (RebuildIndicesResult, error) {
	if s == nil || s.store == nil {
		return RebuildIndicesResult{}, errorf(ErrorCodeUnavailable, "archive service is unavailable")
	}
	if ctx == nil {
		return RebuildIndicesResult{}, errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return RebuildIndicesResult{}, errorf(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	memEmbedded, profEmbedded, err := s.RebuildEmbeddings(ctx, req)
	if err != nil {
		return RebuildIndicesResult{}, err
	}
	var res RebuildIndicesResult
	err = sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		var txErr error
		res, txErr = s.RebuildLocalIndicesTx(txCtx, ownerID, memEmbedded, profEmbedded)
		return txErr
	})
	if err != nil {
		return RebuildIndicesResult{}, err
	}
	return res, nil
}

func drainBackfill(ctx context.Context, batchSize int, step func(context.Context, int) (int, error)) (int, error) {
	const maxBatches = 10_000
	total := 0
	for range maxBatches {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := step(ctx, batchSize)
		if err != nil {
			return total, err
		}
		total += n
		if n < batchSize {
			break
		}
	}
	return total, nil
}

func (s *Service) resolveOwnerKey(keyID string) (DecodedKey, error) {
	if strings.TrimSpace(keyID) != "" {
		return s.keys.Load(keyID)
	}
	return s.keys.EnsureActive(s.cfg.DefaultSigAlg, s.cfg.DefaultEncAlg)
}

func (s *Service) keyResolver() KeyResolver {
	return newCompositeKeyResolver(s.keys, s.cfg.RetiredPublicKeys)
}

func (s *Service) listSessions(ctx context.Context, ownerID string) ([]SessionRecord, error) {
	if s.sessions == nil {
		return []SessionRecord{}, nil
	}
	return s.sessions.ListOwnerSessions(ctx, ownerID)
}

func (s *Service) listEvents(ctx context.Context, ownerID string) ([]EventRecord, error) {
	if s.sessions == nil {
		return []EventRecord{}, nil
	}
	return s.sessions.ListOwnerEvents(ctx, ownerID)
}

func (s *Service) listMemoryDocs(ctx context.Context, ownerID string) ([]MemoryDocumentRecord, error) {
	if s.memory == nil {
		return []MemoryDocumentRecord{}, nil
	}
	return s.memory.ListOwnerDocuments(ctx, ownerID)
}

func (s *Service) listProfileFacts(ctx context.Context, ownerID string) ([]ProfileFactRecord, error) {
	if s.profile == nil {
		return []ProfileFactRecord{}, nil
	}
	return s.profile.ListOwnerFacts(ctx, ownerID)
}

func (s *Service) listProfileEvidence(ctx context.Context, ownerID string) ([]ProfileEvidenceRecord, error) {
	if s.profile == nil {
		return []ProfileEvidenceRecord{}, nil
	}
	return s.profile.ListOwnerEvidence(ctx, ownerID)
}

func (s *Service) listProfileForgetTombstones(ctx context.Context, ownerID string) ([]ProfileForgetTombstoneRecord, error) {
	if s.profile == nil {
		return []ProfileForgetTombstoneRecord{}, nil
	}
	return s.profile.ListOwnerForgetTombstones(ctx, ownerID)
}

func (s *Service) listGoals(ctx context.Context, ownerID string) ([]GoalRecord, error) {
	if s.goals == nil {
		return []GoalRecord{}, nil
	}
	return s.goals.ListOwnerGoals(ctx, ownerID)
}

func (s *Service) listGoalEnvelopes(ctx context.Context, ownerID string) ([]GoalEnvelopeRecord, error) {
	if s.goals == nil {
		return []GoalEnvelopeRecord{}, nil
	}
	return s.goals.ListOwnerGoalEnvelopes(ctx, ownerID)
}

func (s *Service) listGoalPlans(ctx context.Context, ownerID string) ([]GoalPlanRecord, error) {
	if s.goals == nil {
		return []GoalPlanRecord{}, nil
	}
	return s.goals.ListOwnerGoalPlans(ctx, ownerID)
}

func (s *Service) listArtifacts(ctx context.Context, ownerID string) ([]ArtifactRecord, error) {
	if s.artifacts == nil {
		return []ArtifactRecord{}, nil
	}
	return s.artifacts.ListOwnerArtifacts(ctx, ownerID)
}

func validateImportedOwners(
	ownerID string,
	sessions []SessionRecord,
	memoryDocs []MemoryDocumentRecord,
	profileFacts []ProfileFactRecord,
	profileForgetTombstones []ProfileForgetTombstoneRecord,
	goals []GoalRecord,
	playbooks []PlaybookRecord,
	tombstones []Tombstone,
) error {
	for i := range sessions {
		if sessions[i].OwnerID != ownerID {
			return errorf(ErrorCodeForbidden, "imported session %q belongs to a different owner", sessions[i].ID)
		}
	}
	for i := range memoryDocs {
		if memoryDocs[i].OwnerID != ownerID {
			return errorf(ErrorCodeForbidden, "imported memory document %q belongs to a different owner", memoryDocs[i].ID)
		}
	}
	for i := range profileFacts {
		if profileFacts[i].OwnerID != ownerID {
			return errorf(ErrorCodeForbidden, "imported profile fact %q belongs to a different owner", profileFacts[i].ID)
		}
	}
	for i := range profileForgetTombstones {
		if profileForgetTombstones[i].OwnerID != ownerID {
			return errorf(ErrorCodeForbidden, "imported profile forget tombstone %q belongs to a different owner", profileForgetTombstones[i].ID)
		}
	}
	for i := range goals {
		if goals[i].OwnerID != ownerID {
			return errorf(ErrorCodeForbidden, "imported goal %q belongs to a different owner", goals[i].ID)
		}
	}
	for i := range playbooks {
		if playbooks[i].OwnerID != ownerID {
			return errorf(ErrorCodeForbidden, "imported playbook %q belongs to a different owner", playbooks[i].ID)
		}
	}
	for i := range tombstones {
		if tombstones[i].OwnerID != ownerID {
			return errorf(ErrorCodeForbidden, "imported tombstone %q belongs to a different owner", tombstones[i].ID)
		}
	}
	return nil
}

func (s *Service) screenPlaintextRecords(
	ctx context.Context,
	sessions []SessionRecord,
	events []EventRecord,
	memoryDocs []MemoryDocumentRecord,
	profileFacts []ProfileFactRecord,
	profileEvidence []ProfileEvidenceRecord,
	profileForgetTombstones []ProfileForgetTombstoneRecord,
	goals []GoalRecord,
	goalEnvelopes []GoalEnvelopeRecord,
	goalPlans []GoalPlanRecord,
	playbooks []PlaybookRecord,
	tombstones []Tombstone,
	artifacts []ArtifactRecord,
) error {
	for i := range sessions {
		if err := s.screenRecord(ctx, StreamSessions, sessions[i].ID, &sessions[i]); err != nil {
			return err
		}
	}
	for i := range events {
		if err := s.screenRecord(ctx, StreamEvents, events[i].ID, &events[i]); err != nil {
			return err
		}
	}
	for i := range memoryDocs {
		if err := s.screenRecord(ctx, StreamMemoryDocuments, memoryDocs[i].ID, &memoryDocs[i]); err != nil {
			return err
		}
	}
	for i := range profileFacts {
		if err := s.screenRecord(ctx, StreamProfileFacts, profileFacts[i].ID, &profileFacts[i]); err != nil {
			return err
		}
	}
	for i := range profileEvidence {
		if err := s.screenRecord(ctx, StreamProfileEvidence, profileEvidence[i].ID, &profileEvidence[i]); err != nil {
			return err
		}
	}
	for i := range profileForgetTombstones {
		if err := s.screenRecord(ctx, StreamProfileForgetTombstone, profileForgetTombstones[i].ID, &profileForgetTombstones[i]); err != nil {
			return err
		}
	}
	for i := range goals {
		if err := s.screenRecord(ctx, StreamGoals, goals[i].ID, &goals[i]); err != nil {
			return err
		}
	}
	for i := range goalEnvelopes {
		if err := s.screenRecord(ctx, StreamGoalEnvelopes, goalEnvelopes[i].ID, &goalEnvelopes[i]); err != nil {
			return err
		}
	}
	for i := range goalPlans {
		if err := s.screenRecord(ctx, StreamGoalPlans, goalPlans[i].ID, &goalPlans[i]); err != nil {
			return err
		}
	}
	for i := range playbooks {
		if err := s.screenRecord(ctx, StreamPlaybooks, playbooks[i].ID, &playbooks[i]); err != nil {
			return err
		}
	}
	for i := range tombstones {
		if err := s.screenRecord(ctx, StreamTombstones, tombstones[i].ID, &tombstones[i]); err != nil {
			return err
		}
	}
	for i := range artifacts {
		if err := s.screenRecord(ctx, StreamArtifactRefs, artifacts[i].ID, &artifacts[i]); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) screenRecord(ctx context.Context, stream, recordID string, rec any) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return wrapError(ErrorCodeCryptoFailed, "failed to encode record for secret screening", err)
	}
	if _, matched := secret.MatchSensitive(string(raw), s.secrets); matched {
		s.logger.WarnContext(ctx, "archive plaintext export blocked by secret screen",
			"component", "archive",
			"stream", stream,
			"record_id", recordID,
		)
		return errorf(ErrorCodeSecretDetected, "plaintext export blocked: secret detected in stream %q record %q", stream, recordID)
	}
	return nil
}

func isTextMediaType(mediaType string) bool {
	trimmed := strings.TrimSpace(mediaType)
	if trimmed == "" {
		return false
	}
	parsed, _, err := mime.ParseMediaType(trimmed)
	if err != nil {
		parsed = strings.ToLower(trimmed)
	}
	switch parsed {
	case "application/json", "application/xml", "application/yaml", "application/x-sh":
		return true
	}
	return strings.HasPrefix(parsed, "text/")
}

type tombstoneKey struct {
	kind string
	id   string
}

func buildTombstoneSet(tombstones []Tombstone) map[tombstoneKey]struct{} {
	set := make(map[tombstoneKey]struct{}, len(tombstones))
	for i := range tombstones {
		set[tombstoneKey{kind: tombstones[i].TargetKind, id: tombstones[i].TargetID}] = struct{}{}
	}
	return set
}

func isTombstoned(set map[tombstoneKey]struct{}, kind, id string) bool {
	_, ok := set[tombstoneKey{kind: kind, id: id}]
	return ok
}

func sortSessions(items []SessionRecord) {
	for i := range items {
		slices.SortFunc(items[i].Forks, func(a, b SessionForkRecord) int {
			if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
				return c
			}
			return cmp.Compare(a.ID, b.ID)
		})
	}
	slices.SortFunc(items, func(a, b SessionRecord) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

func sortEvents(items []EventRecord) {
	slices.SortFunc(items, func(a, b EventRecord) int {
		if c := cmp.Compare(a.SessionID, b.SessionID); c != 0 {
			return c
		}
		return cmp.Compare(a.Sequence, b.Sequence)
	})
}

func sortMemoryDocs(items []MemoryDocumentRecord) {
	slices.SortFunc(items, func(a, b MemoryDocumentRecord) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

func sortProfileFacts(items []ProfileFactRecord) {
	slices.SortFunc(items, func(a, b ProfileFactRecord) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

func sortProfileEvidence(items []ProfileEvidenceRecord) {
	slices.SortFunc(items, func(a, b ProfileEvidenceRecord) int {
		if c := cmp.Compare(a.ObservedAt, b.ObservedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

func sortProfileForgetTombstones(items []ProfileForgetTombstoneRecord) {
	slices.SortFunc(items, func(a, b ProfileForgetTombstoneRecord) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

func sortGoals(items []GoalRecord) {
	slices.SortFunc(items, func(a, b GoalRecord) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

func sortGoalEnvelopes(items []GoalEnvelopeRecord) {
	slices.SortFunc(items, func(a, b GoalEnvelopeRecord) int {
		if c := cmp.Compare(a.GoalID, b.GoalID); c != 0 {
			return c
		}
		return cmp.Compare(a.Revision, b.Revision)
	})
}

func sortGoalPlans(items []GoalPlanRecord) {
	slices.SortFunc(items, func(a, b GoalPlanRecord) int {
		if c := cmp.Compare(a.GoalID, b.GoalID); c != 0 {
			return c
		}
		return cmp.Compare(a.Revision, b.Revision)
	})
}

func sortPlaybooks(items []PlaybookRecord) {
	slices.SortFunc(items, func(a, b PlaybookRecord) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

func sortTombstonesBySeq(items []Tombstone) {
	slices.SortFunc(items, func(a, b Tombstone) int {
		return cmp.Compare(a.Seq, b.Seq)
	})
}

func sortArtifacts(items []ArtifactRecord) {
	slices.SortFunc(items, func(a, b ArtifactRecord) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

func (s *Service) DB() *sql.DB {
	if s == nil || s.store == nil {
		return nil
	}
	return s.store.DB()
}
