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
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type ServiceDeps struct {
	Config    Config
	Store     *SQLiteStore
	Keys      *KeyStore
	Crypto    *CryptoRegistry
	Sessions  SessionPort
	Memory    MemoryPort
	Profile   ProfilePort
	Goals     GoalPort
	Artifacts ArtifactPort
	Knowledge KnowledgeRebuildPort
	Secrets   secret.Screen
	Now       func() time.Time
	Logger    *slog.Logger
}

type Service struct {
	cfg       Config
	store     *SQLiteStore
	keys      *KeyStore
	crypto    *CryptoRegistry
	sessions  SessionPort
	memory    MemoryPort
	profile   ProfilePort
	goals     GoalPort
	artifacts ArtifactPort
	knowledge KnowledgeRebuildPort
	secrets   secret.Screen
	now       func() time.Time
	logger    *slog.Logger
	forgetMu  sync.Mutex
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "archive service deps must not be nil")
	}
	if deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "archive store must not be nil")
	}
	if deps.Keys == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "archive key store must not be nil")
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
		cfg:       cfg,
		store:     deps.Store,
		keys:      deps.Keys,
		crypto:    cryptoReg,
		sessions:  deps.Sessions,
		memory:    deps.Memory,
		profile:   deps.Profile,
		goals:     deps.Goals,
		artifacts: deps.Artifacts,
		knowledge: deps.Knowledge,
		secrets:   deps.Secrets,
		now:       nowFn,
		logger:    logger,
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
	SignerKeyID              string `json:"signer_key_id"`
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
	TombstoneID         string `json:"tombstone_id"`
	Seq                 int64  `json:"seq"`
	TargetKind          string `json:"target_kind"`
	TargetID            string `json:"target_id"`
	PrevTombstoneSHA256 string `json:"prev_tombstone_sha256"`
	EntrySHA256         string `json:"entry_sha256"`
	SigAlg              string `json:"sig_alg"`
	SignerKeyID         string `json:"signer_key_id"`
	Purged              bool   `json:"purged"`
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
	if s == nil {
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
	encrypted := s.cfg.EncryptByDefault
	if req.Encrypted != nil {
		encrypted = *req.Encrypted
	}
	outputPath := strings.TrimSpace(req.OutputPath)
	if outputPath == "" {
		if s.cfg.Directory == "" {
			return ExportResult{}, errorf(ErrorCodeInvalidArgument, "export output path is required")
		}
		outputPath = filepath.Join(s.cfg.Directory, "archive-"+s.now().UTC().Format("20060102T150405Z")+".tar")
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
	goals, err := s.listGoals(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}
	tombstones, err := s.store.ListTombstones(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}
	artifacts, err := s.listArtifacts(ctx, ownerID)
	if err != nil {
		return ExportResult{}, err
	}

	sortSessions(sessions)
	sortEvents(events)
	sortMemoryDocs(memoryDocs)
	sortProfileFacts(profileFacts)
	sortProfileEvidence(profileEvidence)
	sortGoals(goals)
	sortTombstonesBySeq(tombstones)
	sortArtifacts(artifacts)

	if !encrypted {
		if err := s.screenPlaintextRecords(ctx, sessions, events, memoryDocs, profileFacts, profileEvidence, goals, tombstones, artifacts); err != nil {
			return ExportResult{}, err
		}
	}

	streamMap := make(map[string][]byte, 8)
	streamSpecs := make([]ManifestStream, 0, 8)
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

	rawArtRefs, err := encodeJSONLStream(artifacts)
	if err != nil {
		return ExportResult{}, err
	}
	addStream(StreamArtifactRefs, rawArtRefs, len(artifacts))

	rawTombs, err := encodeJSONLStream(tombstones)
	if err != nil {
		return ExportResult{}, err
	}
	addStream(StreamTombstones, rawTombs, len(tombstones))

	manifestArtifacts := make([]ManifestArtifact, 0, len(artifacts))
	blobs := make(map[string][]byte, len(artifacts))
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
					"stream", StreamArtifactRefs,
					"record_id", art.ID,
				)
				return ExportResult{}, errorf(ErrorCodeSecretDetected, "plaintext export blocked: secret detected in stream %q record %q", StreamArtifactRefs, art.ID)
			}
		}
		blobs[art.BlobDigest] = blobBytes
		manifestArtifacts = append(manifestArtifacts, ManifestArtifact{
			ID:        art.ID,
			SHA256:    art.BlobDigest,
			MediaType: art.MediaType,
			ByteSize:  int64(len(blobBytes)),
		})
	}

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
		_, envBytes, ciphertext, err := sealArchiveEnvelope(s.crypto, &payload, &key, s.cfg.ChunkSize, now)
		if err != nil {
			return ExportResult{}, err
		}
		if err := writeEncryptedBundle(outputPath, envBytes, ciphertext, now); err != nil {
			return ExportResult{}, err
		}
	} else {
		if err := writePlaintextBundle(outputPath, &payload, now); err != nil {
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
	signerKeyID := m.SignerKeyID
	if opened.Envelope != nil {
		sigAlg = opened.Envelope.SigAlg
		encAlg = opened.Envelope.EncAlg
		signerKeyID = opened.Envelope.SignerKeyID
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
		SignerKeyID:              signerKeyID,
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
	if s == nil {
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
	goals, err := decodeJSONLStream[GoalRecord](opened.Payload.Streams[StreamGoals])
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

	var res ImportResult
	res.ArchiveID = opened.Payload.Manifest.ArchiveID
	res.ManifestSHA256 = opened.InnerManifestSHA256

	var blobsToUnlink []string
	err = sqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		for i := range archiveTombstones {
			inserted, tErr := s.store.InsertTombstoneIdempotent(txCtx, &archiveTombstones[i])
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
			for i := range profileFacts {
				rec := &profileFacts[i]
				if isTombstoned(tombstoned, TargetKindProfileFact, rec.ID) {
					res.SkippedTombstone++
					continue
				}
				inserted, pErr := s.profile.ImportFact(txCtx, rec)
				if pErr != nil {
					return pErr
				}
				if inserted {
					res.ProfileImported++
				}
			}
			for i := range profileEvidence {
				rec := &profileEvidence[i]
				if isTombstoned(tombstoned, TargetKindProfileFact, rec.FactID) {
					res.SkippedTombstone++
					continue
				}
				inserted, eErr := s.profile.ImportEvidence(txCtx, rec)
				if eErr != nil {
					return eErr
				}
				if inserted {
					res.EvidenceImported++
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
		totalImported := res.SessionsImported + res.EventsImported + res.MemoryImported + res.ProfileImported + res.EvidenceImported + res.GoalsImported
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
	if s == nil {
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

	entries, err := readBundleEntries(req.InputPath)
	if err != nil {
		return RewrapResult{}, err
	}
	envBytes, ok := entries[EnvelopeFileName]
	if !ok {
		return RewrapResult{}, errorf(ErrorCodeInvalidArgument, "archive rewrap requires an encrypted archive envelope")
	}
	ciphertext, ok := entries[PayloadFileName]
	if !ok {
		return RewrapResult{}, errorf(ErrorCodeVerificationFailed, "encrypted archive missing payload")
	}

	var oldEnv Envelope
	if err := json.Unmarshal(envBytes, &oldEnv); err != nil {
		return RewrapResult{}, wrapError(ErrorCodeVerificationFailed, "invalid archive envelope JSON", err)
	}
	if oldEnv.EnvelopeVersion != EnvelopeVersion {
		return RewrapResult{}, errorf(ErrorCodeVerificationFailed, "unsupported envelope version %q", oldEnv.EnvelopeVersion)
	}
	if sha256Hex(ciphertext) != oldEnv.CiphertextSHA256 {
		return RewrapResult{}, errorf(ErrorCodeVerificationFailed, "encrypted payload SHA-256 mismatch")
	}

	oldSigSuite, err := s.crypto.SigningSuite(oldEnv.SigAlg)
	if err != nil {
		return RewrapResult{}, err
	}
	oldSignerKey, err := s.keys.Load(oldEnv.SignerKeyID)
	if err != nil {
		return RewrapResult{}, err
	}
	oldSigBytes, err := base64.StdEncoding.DecodeString(oldEnv.SignatureB64)
	if err != nil {
		return RewrapResult{}, wrapError(ErrorCodeVerificationFailed, "invalid envelope signature encoding", err)
	}
	oldSignBytes, err := EnvelopeSigningBytes(&oldEnv)
	if err != nil {
		return RewrapResult{}, err
	}
	if err := oldSigSuite.Verify(oldSignerKey.SignPublic, oldSignBytes, oldSigBytes); err != nil {
		return RewrapResult{}, err
	}

	oldEncSuite, err := s.crypto.EncryptionSuite(oldEnv.EncAlg)
	if err != nil {
		return RewrapResult{}, err
	}
	oldEncKey, err := s.keys.Load(oldEnv.KeyID)
	if err != nil {
		return RewrapResult{}, err
	}
	oldWrapped, err := decodeEnvelopeWrappedDEK(&oldEnv)
	if err != nil {
		return RewrapResult{}, err
	}
	dek, err := oldEncSuite.UnwrapDEK(oldEncKey.EncPrivate, &oldWrapped)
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

	outNonceB64 := oldEnv.NonceB64
	outChunkSize := oldEnv.ChunkSize
	outCiphertext := ciphertext
	outDEK := dek

	newEnv := Envelope{
		EnvelopeVersion:     EnvelopeVersion,
		EncAlg:              newEncSuite.Algorithm(),
		KDFAlg:              newEncSuite.KDFAlgorithm(),
		KeyID:               newKey.KeyID,
		NonceB64:            outNonceB64,
		ChunkSize:           outChunkSize,
		InnerManifestSHA256: oldEnv.InnerManifestSHA256,
		SigAlg:              newSigSuite.Algorithm(),
		SignerKeyID:         newKey.KeyID,
	}

	if newEncSuite.Algorithm() != oldEncSuite.Algorithm() {
		oldBaseNonce, err := base64.StdEncoding.DecodeString(oldEnv.NonceB64)
		if err != nil {
			return RewrapResult{}, wrapError(ErrorCodeVerificationFailed, "invalid envelope nonce encoding", err)
		}
		oldHeaderAAD, err := EnvelopeHeaderAADBytes(&oldEnv)
		if err != nil {
			return RewrapResult{}, err
		}
		tarPlaintext, err := oldEncSuite.OpenChunks(dek, oldHeaderAAD, oldBaseNonce, oldEnv.ChunkSize, ciphertext)
		if err != nil {
			return RewrapResult{}, err
		}
		outDEK = make([]byte, dekSizeBytes)
		if _, err := io.ReadFull(rand.Reader, outDEK); err != nil {
			return RewrapResult{}, wrapError(ErrorCodeCryptoFailed, "failed to generate replacement DEK", err)
		}
		newBaseNonce := make([]byte, gcmNonceSize)
		if _, err := io.ReadFull(rand.Reader, newBaseNonce); err != nil {
			return RewrapResult{}, wrapError(ErrorCodeCryptoFailed, "failed to generate replacement base nonce", err)
		}
		newEnv.NonceB64 = base64.StdEncoding.EncodeToString(newBaseNonce)
		newEnv.ChunkSize = DefaultChunkSize
		newHeaderAAD, err := EnvelopeHeaderAADBytes(&newEnv)
		if err != nil {
			return RewrapResult{}, err
		}
		outCiphertext, err = newEncSuite.SealChunks(outDEK, newHeaderAAD, newBaseNonce, newEnv.ChunkSize, tarPlaintext)
		if err != nil {
			return RewrapResult{}, err
		}
	}

	newWrapped, err := newEncSuite.WrapDEK(newKey.EncPublic, outDEK)
	if err != nil {
		return RewrapResult{}, err
	}
	newEnv.KEMEphemeralPubB64 = base64.StdEncoding.EncodeToString(newWrapped.KEMEphemeralPub)
	newEnv.KEMCiphertextB64 = base64.StdEncoding.EncodeToString(newWrapped.KEMCiphertext)
	newEnv.KDFSaltB64 = base64.StdEncoding.EncodeToString(newWrapped.KDFSalt)
	newEnv.WrapNonceB64 = base64.StdEncoding.EncodeToString(newWrapped.WrapNonce)
	newEnv.WrappedDEKB64 = base64.StdEncoding.EncodeToString(newWrapped.Ciphertext)
	newEnv.CiphertextSHA256 = sha256Hex(outCiphertext)

	newSignBytes, err := EnvelopeSigningBytes(&newEnv)
	if err != nil {
		return RewrapResult{}, err
	}
	newSig, err := newSigSuite.Sign(newKey.SignPrivate, newSignBytes)
	if err != nil {
		return RewrapResult{}, err
	}
	newEnv.SignatureB64 = base64.StdEncoding.EncodeToString(newSig)
	newEnvBytes, err := CanonicalJSON(newEnv)
	if err != nil {
		return RewrapResult{}, err
	}

	if err := writeEncryptedBundle(outputPath, newEnvBytes, outCiphertext, s.now().UTC()); err != nil {
		return RewrapResult{}, err
	}

	verified, err := openAndVerifyBundle(outputPath, s.crypto, s.keyResolver())
	if err != nil {
		return RewrapResult{}, err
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
		OldKeyID:            oldEnv.KeyID,
		NewKeyID:            newKey.KeyID,
		NewSigAlg:           newEnv.SigAlg,
		NewEncAlg:           newEnv.EncAlg,
		OutputPath:          outputPath,
	}, nil
}

func (s *Service) PreviewForget(_ context.Context, ownerID string, req *ForgetRequest) (ForgetResult, error) {
	if s == nil {
		return ForgetResult{}, errorf(ErrorCodeUnavailable, "archive service is unavailable")
	}
	if strings.TrimSpace(ownerID) == "" {
		return ForgetResult{}, errorf(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	if req == nil || !validTargetKind(req.TargetKind) || strings.TrimSpace(req.TargetID) == "" {
		return ForgetResult{}, errorf(ErrorCodeInvalidArgument, "valid target_kind and non-empty target_id are required")
	}
	return ForgetResult{
		TargetKind: req.TargetKind,
		TargetID:   req.TargetID,
		Purged:     false,
	}, nil
}

func (s *Service) Forget(ctx context.Context, ownerID string, req *ForgetRequest) (ForgetResult, error) {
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
	key, err := s.resolveOwnerKey(req.KeyID)
	if err != nil {
		return ForgetResult{}, err
	}
	sigSuite, err := s.crypto.SigningSuite(key.SigAlg)
	if err != nil {
		return ForgetResult{}, err
	}

	s.forgetMu.Lock()
	defer s.forgetMu.Unlock()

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
		var unlinked []string
		if s.profile != nil {
			if err := s.profile.DeleteSessionEvidence(ctx, ownerID, targetID); err != nil {
				return false, nil, err
			}
		}
		if s.artifacts != nil {
			paths, err := s.artifacts.DeleteSessionArtifacts(ctx, ownerID, targetID)
			if err != nil {
				return false, nil, err
			}
			unlinked = append(unlinked, paths...)
		}
		if s.sessions != nil {
			deleted, err := s.sessions.DeleteOwnerSession(ctx, ownerID, targetID)
			if err != nil {
				return false, nil, err
			}
			return deleted, unlinked, nil
		}
		return false, unlinked, nil
	case TargetKindMemoryDocument:
		if s.memory != nil {
			deleted, err := s.memory.DeleteOwnerDocument(ctx, ownerID, targetID)
			return deleted, nil, err
		}
	case TargetKindProfileFact:
		if s.profile != nil {
			deleted, err := s.profile.DeleteOwnerFact(ctx, ownerID, targetID)
			return deleted, nil, err
		}
	case TargetKindArtifact:
		if s.artifacts != nil {
			return s.artifacts.DeleteOwnerArtifact(ctx, ownerID, targetID)
		}
	case TargetKindEntity:
		if s.profile != nil {
			deleted, err := s.profile.DeleteOwnerEntity(ctx, ownerID, targetID)
			return deleted, nil, err
		}
	case TargetKindPlaybook:
		return false, nil, nil
	}
	return false, nil, nil
}

func (s *Service) RebuildIndices(ctx context.Context, ownerID string, req *RebuildIndicesRequest) (RebuildIndicesResult, error) {
	if s == nil {
		return RebuildIndicesResult{}, errorf(ErrorCodeUnavailable, "archive service is unavailable")
	}
	if ctx == nil {
		return RebuildIndicesResult{}, errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return RebuildIndicesResult{}, errorf(ErrorCodeInvalidArgument, "owner id must not be empty")
	}
	batchSize := s.cfg.RebuildBatchSize
	if req != nil && req.BatchSize > 0 {
		if req.BatchSize > MaxRebuildBatchSize {
			return RebuildIndicesResult{}, errorf(ErrorCodeInvalidArgument, "batch size must be between 1 and %d", MaxRebuildBatchSize)
		}
		batchSize = req.BatchSize
	}

	var res RebuildIndicesResult

	if s.memory != nil {
		if err := s.memory.RebuildFTS(ctx); err != nil {
			return RebuildIndicesResult{}, err
		}
		res.MemoryFTSRebuilt = true
		rebuilt, err := drainBackfill(ctx, batchSize, s.memory.BackfillEmbeddingsOnce)
		if err != nil {
			return RebuildIndicesResult{}, err
		}
		res.MemoryEmbeddingsRebuilt = rebuilt
	}

	if s.profile != nil {
		if err := s.profile.RebuildFTS(ctx); err != nil {
			return RebuildIndicesResult{}, err
		}
		res.ProfileFTSRebuilt = true
		rebuilt, err := drainBackfill(ctx, batchSize, s.profile.BackfillEmbeddingsOnce)
		if err != nil {
			return RebuildIndicesResult{}, err
		}
		res.ProfileEmbeddingsRebuilt = rebuilt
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

func (s *Service) listGoals(ctx context.Context, ownerID string) ([]GoalRecord, error) {
	if s.goals == nil {
		return []GoalRecord{}, nil
	}
	return s.goals.ListOwnerGoals(ctx, ownerID)
}

func (s *Service) listArtifacts(ctx context.Context, ownerID string) ([]ArtifactRecord, error) {
	if s.artifacts == nil {
		return []ArtifactRecord{}, nil
	}
	return s.artifacts.ListOwnerArtifacts(ctx, ownerID)
}

func (s *Service) screenPlaintextRecords(
	ctx context.Context,
	sessions []SessionRecord,
	events []EventRecord,
	memoryDocs []MemoryDocumentRecord,
	profileFacts []ProfileFactRecord,
	profileEvidence []ProfileEvidenceRecord,
	goals []GoalRecord,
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
	for i := range goals {
		if err := s.screenRecord(ctx, StreamGoals, goals[i].ID, &goals[i]); err != nil {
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
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	return strings.HasPrefix(mt, "text/") || mt == "application/json" || mt == "application/xml" || mt == "application/yaml"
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
	slices.SortFunc(items, func(a, b SessionRecord) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

func sortEvents(items []EventRecord) {
	slices.SortFunc(items, func(a, b EventRecord) int {
		if c := cmp.Compare(a.CreatedAt, b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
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

func sortGoals(items []GoalRecord) {
	slices.SortFunc(items, func(a, b GoalRecord) int {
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
