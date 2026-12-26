package appchannel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	wsTypeMemoryChanged = "memory.changed"

	opMemoryKeep           = "memory.keep"
	opMemoryErase          = "memory.erase"
	opKBFolderAdd          = "kb.folder.add"
	opKBTrust              = "kb.trust"
	maxMemoryUploads       = 50
	maxMemoryFileSize      = 10 << 20
	maxMemoryMultipartBody = 64 << 20
)

func requireOwnerDevice(w http.ResponseWriter, dev *appdevice.Device) bool {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "owner device is required")
		return false
	}
	return true
}

type MemoryOriginView struct {
	Text        string `json:"text"`
	SessionID   string `json:"session_id,omitempty"`
	ProjectName string `json:"project_name,omitempty"`
}

type MemoryConflictView struct {
	ID       string    `json:"id"`
	Sentence string    `json:"sentence"`
	Quote    string    `json:"quote,omitempty"`
	At       time.Time `json:"at"`
}

type MemoryFactItem struct {
	ID           string              `json:"id"`
	Sentence     string              `json:"sentence"`
	SentenceLang string              `json:"sentence_lang,omitempty"`
	Category     string              `json:"category"`
	Group        string              `json:"group"`
	Status       string              `json:"status"`
	Origin       MemoryOriginView    `json:"origin"`
	Outside      bool                `json:"outside"`
	Persona      string              `json:"persona,omitempty"`
	Conflict     *MemoryConflictView `json:"conflict,omitempty"`
	NeedsProof   bool                `json:"needs_proof"`
	CreatedAt    time.Time           `json:"created_at"`
	UpdatedAt    time.Time           `json:"updated_at"`
	LastUsedAt   *time.Time          `json:"last_used_at,omitempty"`
}

type MemoryEvidenceItem struct {
	ID         string    `json:"id"`
	SessionID  string    `json:"session_id,omitempty"`
	Excerpt    string    `json:"excerpt,omitempty"`
	Outside    bool      `json:"outside"`
	ObservedAt time.Time `json:"observed_at"`
}

type MemoryEarlierVersion struct {
	ID         string     `json:"id"`
	Sentence   string     `json:"sentence"`
	Status     string     `json:"status"`
	ValidFrom  *time.Time `json:"valid_from,omitempty"`
	ValidUntil *time.Time `json:"valid_until,omitempty"`
	FadedAt    *time.Time `json:"faded_at,omitempty"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type MemoryAboutView struct {
	Body       string `json:"body"`
	Name       string `json:"name,omitempty"`
	Language   string `json:"language,omitempty"`
	Timezone   string `json:"timezone,omitempty"`
	Locked     bool   `json:"locked"`
	LockedFile string `json:"locked_file,omitempty"`
	LockedLine int    `json:"locked_line,omitempty"`
}

type MemoryCollectionSummary struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	IsDefault        bool      `json:"is_default"`
	ContextMode      string    `json:"context_mode"`
	Trust            string    `json:"trust"`
	Sources          int       `json:"sources"`
	ReadySources     int       `json:"ready_sources"`
	PendingSources   int       `json:"pending_sources"`
	SkippedSources   int       `json:"skipped_sources"`
	Chunks           int       `json:"chunks"`
	EmbeddingEnabled bool      `json:"embedding_enabled"`
	Personas         []string  `json:"personas,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

type MemoryPageResponse struct {
	New            []MemoryFactItem          `json:"new"`
	Remembered     []MemoryFactItem          `json:"remembered"`
	Contradictions []MemoryFactItem          `json:"contradictions"`
	About          MemoryAboutView           `json:"about"`
	Collections    []MemoryCollectionSummary `json:"collections"`
	RecallWindow   string                    `json:"recall_window"`
	MemoryEnabled  bool                      `json:"memory_enabled"`
	NextCursor     string                    `json:"next_cursor,omitempty"`
}

type MemoryFactDetailResponse struct {
	Fact            MemoryFactItem         `json:"fact"`
	Evidence        []MemoryEvidenceItem   `json:"evidence"`
	EarlierVersions []MemoryEarlierVersion `json:"earlier_versions"`
	UndoUntil       *time.Time             `json:"undo_until,omitempty"`
	OldChatsCount   int                    `json:"old_chats_count"`
}

type MemoryKeepInspection struct {
	EligibleIDs   []string
	NeedsProofIDs []string
	Sentences     []string
}

type MemoryKeepRequest struct {
	IDs         []string                     `json:"ids,omitempty"`
	KeepAll     bool                         `json:"keep_all,omitempty"`
	Supersede   bool                         `json:"supersede,omitempty"`
	UnlockProof *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type MemoryKeepChallengeRequest struct {
	IDs []string `json:"ids"`
}

type MemoryKeepResponse struct {
	KeptIDs    []string         `json:"kept_ids"`
	SkippedIDs []string         `json:"skipped_ids,omitempty"`
	Facts      []MemoryFactItem `json:"facts"`
}

type MemoryChangeRequest struct {
	Sentence string `json:"sentence"`
}

type MemoryForgetResponse struct {
	Forgotten     bool      `json:"forgotten"`
	ID            string    `json:"id"`
	UndoUntil     time.Time `json:"undo_until"`
	OldChatsCount int       `json:"old_chats_count"`
}

type MemoryRemoveOldChatsResponse struct {
	RemovedCount int      `json:"removed_count"`
	DocumentIDs  []string `json:"document_ids"`
	Note         string   `json:"note"`
}

type MemoryAboutUpdateRequest struct {
	Body string `json:"body"`
}

type MemoryRecallWindowRequest struct {
	Window       string `json:"window"`
	ConfirmPurge bool   `json:"confirm_purge,omitempty"`
	RebuildOlder bool   `json:"rebuild_older,omitempty"`
}

type MemoryRecallWindowResponse struct {
	Window               string `json:"window"`
	PreviewPurgeCount    int    `json:"preview_purge_count"`
	RequiresConfirmation bool   `json:"requires_confirmation"`
	UpdatedCount         int    `json:"updated_count"`
	PurgedCount          int    `json:"purged_count"`
	RebuildingOlder      bool   `json:"rebuilding_older"`
}

type MemoryTidyResponse struct {
	Outcome           string `json:"outcome"`
	Summary           string `json:"summary"`
	SentencesWritten  int    `json:"sentences_written"`
	Expired           int    `json:"expired"`
	Merged            int    `json:"merged"`
	Superseded        int    `json:"superseded"`
	Faded             int    `json:"faded"`
	DeletedFactsPurge int    `json:"deleted_facts_purged"`
}

type MemoryEraseChallengeRequest struct {
	Scope      string `json:"scope"`
	EraseMarks bool   `json:"erase_marks,omitempty"`
}

type MemoryEraseRequest struct {
	Scope       string                       `json:"scope"`
	EraseMarks  bool                         `json:"erase_marks,omitempty"`
	ConfirmWord string                       `json:"confirm_word"`
	UnlockProof *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type MemoryEraseResponse struct {
	Erased            bool     `json:"erased"`
	Scope             string   `json:"scope"`
	FactsDeleted      int      `json:"facts_deleted"`
	EntitiesDeleted   int      `json:"entities_deleted"`
	DocumentsDeleted  int      `json:"documents_deleted"`
	RelationsDeleted  int      `json:"relations_deleted"`
	PlaybooksDeleted  int      `json:"playbooks_deleted"`
	TombstonesDeleted int      `json:"tombstones_deleted"`
	RemainingNotes    []string `json:"remaining_notes"`
}

type MemoryFileView struct {
	ID         string    `json:"id"`
	Label      string    `json:"label"`
	Kind       string    `json:"kind"`
	State      string    `json:"state"`
	SkipReason string    `json:"skip_reason,omitempty"`
	ArtifactID string    `json:"artifact_id,omitempty"`
	Chunks     int       `json:"chunks"`
	Vouched    bool      `json:"vouched"`
	FolderID   string    `json:"folder_id,omitempty"`
	IngestedAt time.Time `json:"ingested_at"`
}

type MemoryFolderView struct {
	ID                  string     `json:"id"`
	Collection          string     `json:"collection"`
	RootPath            string     `json:"root_path"`
	SyncIntervalSeconds int64      `json:"sync_interval_seconds"`
	LastSyncedAt        *time.Time `json:"last_synced_at,omitempty"`
	LastError           string     `json:"last_error,omitempty"`
	Added               int        `json:"added,omitempty"`
	Replaced            int        `json:"replaced,omitempty"`
	Removed             int        `json:"removed,omitempty"`
	Failed              int        `json:"failed,omitempty"`
}

type MemoryEmbeddingOptions struct {
	Available       bool   `json:"available"`
	Enabled         bool   `json:"enabled"`
	Provider        string `json:"provider,omitempty"`
	IsLocal         bool   `json:"is_local"`
	LocalOnlyActive bool   `json:"local_only_active"`
	ConsentMessage  string `json:"consent_message,omitempty"`
}

type MemoryCollectionDetail struct {
	Collection       MemoryCollectionSummary `json:"collection"`
	Files            []MemoryFileView        `json:"files"`
	Folders          []MemoryFolderView      `json:"folders"`
	EmbeddingOptions MemoryEmbeddingOptions  `json:"embedding_options"`
}

type MemoryUploadFile struct {
	ArtifactID  string
	Filename    string
	ContentType string
	Data        []byte
}

type MemoryUploadFilesRequest struct {
	AttachmentIDs []string `json:"attachment_ids"`
}

type MemoryUploadFilesResponse struct {
	CollectionID string           `json:"collection_id"`
	Accepted     int              `json:"accepted"`
	Ready        int              `json:"ready"`
	Skipped      int              `json:"skipped"`
	Files        []MemoryFileView `json:"files"`
}

type MemoryFolderChallengeRequest struct {
	Path string `json:"path"`
}

type MemoryFolderAttachRequest struct {
	Path        string                       `json:"path"`
	UnlockProof *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type MemoryTrustChallengeRequest struct {
	Trusted bool `json:"trusted"`
}

type MemoryTrustRequest struct {
	Trusted     bool                         `json:"trusted"`
	UnlockProof *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type MemoryCollectionTrustResponse struct {
	CollectionID string     `json:"collection_id"`
	Trust        string     `json:"trust"`
	TrustedAt    *time.Time `json:"trusted_at,omitempty"`
	Vouched      int64      `json:"vouched"`
}

type MemoryCollectionEmbedRequest struct {
	Enabled bool `json:"enabled"`
	Consent bool `json:"consent"`
}

type MemoryCollectionEmbedResponse struct {
	CollectionID string `json:"collection_id"`
	Enabled      bool   `json:"enabled"`
	Embedded     int    `json:"embedded"`
}

type MemorySearchHit struct {
	Kind  string         `json:"kind"`
	Title string         `json:"title"`
	Part  string         `json:"part"`
	At    time.Time      `json:"at"`
	Ref   map[string]any `json:"ref"`
}

type MemorySearchIndexProgress struct {
	IndexedCount  int64 `json:"indexed_count"`
	TotalEstimate int64 `json:"total_estimate"`
	Percent       int   `json:"percent"`
	Completed     bool  `json:"completed"`
}

type MemorySearchResponse struct {
	Query         string                    `json:"query"`
	Facts         []MemorySearchHit         `json:"facts"`
	Chats         []MemorySearchHit         `json:"chats"`
	Summaries     []MemorySearchHit         `json:"summaries"`
	Documents     []MemorySearchHit         `json:"documents"`
	NextCursor    string                    `json:"next_cursor,omitempty"`
	IndexProgress MemorySearchIndexProgress `json:"index_progress"`
}

type TurnUsedFact struct {
	ID       string `json:"id"`
	Sentence string `json:"sentence"`
	Category string `json:"category"`
}

type TurnUsedChat struct {
	DocumentID string    `json:"document_id"`
	SessionID  string    `json:"session_id"`
	Excerpt    string    `json:"excerpt"`
	CreatedAt  time.Time `json:"created_at"`
}

type TurnUsedDocument struct {
	ChunkID    string `json:"chunk_id"`
	Collection string `json:"collection"`
	Label      string `json:"label"`
	Heading    string `json:"heading,omitempty"`
	Ordinal    int    `json:"ordinal"`
	Excerpt    string `json:"excerpt"`
}

type TurnContextUsedResponse struct {
	SessionID string             `json:"session_id"`
	TurnID    string             `json:"turn_id"`
	Facts     []TurnUsedFact     `json:"facts"`
	Chats     []TurnUsedChat     `json:"chats"`
	Documents []TurnUsedDocument `json:"documents"`
}

type SessionLearnUpdateResult struct {
	Learn          bool `json:"learn"`
	CleanedFacts   int  `json:"cleaned_facts,omitempty"`
	CleanedDocs    int  `json:"cleaned_docs,omitempty"`
	CleanedRels    int  `json:"cleaned_relations,omitempty"`
	CleanedSignals int  `json:"cleaned_signals,omitempty"`
}

type MemoryPageService interface {
	GetMemoryPage(ctx context.Context, ownerID, group, cursor string, limit int) (MemoryPageResponse, error)
	GetMemoryFact(ctx context.Context, ownerID, factID string) (MemoryFactDetailResponse, error)
	InspectKeepFacts(ctx context.Context, ownerID string, ids []string, keepAll bool) (MemoryKeepInspection, error)
	KeepFacts(ctx context.Context, ownerID string, ids []string, supersede bool) (MemoryKeepResponse, error)
	RejectFact(ctx context.Context, ownerID, factID string) error
	ChangeFact(ctx context.Context, ownerID, factID, sentence string) (MemoryFactItem, error)
	ForgetFact(ctx context.Context, ownerID, factID string) (MemoryForgetResponse, error)
	RestoreFact(ctx context.Context, ownerID, factID string) (MemoryFactItem, error)
	RemoveFactFromOldChats(ctx context.Context, ownerID, factID string) (MemoryRemoveOldChatsResponse, error)
	UpdateOwnerAbout(ctx context.Context, ownerID, body string) (MemoryAboutView, error)
	SetRecallWindow(ctx context.Context, ownerID, window string, confirmPurge, rebuildOlder bool) (MemoryRecallWindowResponse, error)
	RunTidyUp(ctx context.Context, ownerID string) (MemoryTidyResponse, error)
	EraseMemory(ctx context.Context, ownerID, scope string, eraseMarks bool) (MemoryEraseResponse, error)

	GetCollection(ctx context.Context, ownerID, collectionID string) (MemoryCollectionDetail, error)
	ValidateUploadFile(filename, contentType string) (string, bool)
	UploadCollectionFiles(ctx context.Context, ownerID, collectionID string, files []MemoryUploadFile) (MemoryUploadFilesResponse, error)
	DeleteCollectionFile(ctx context.Context, ownerID, collectionID, sourceID string) error
	DeleteCollection(ctx context.Context, ownerID, collectionID string) error
	AttachCollectionFolder(ctx context.Context, ownerID, collectionID, folderPath string) (MemoryFolderView, error)
	DeleteCollectionFolder(ctx context.Context, ownerID, collectionID, folderID string) error
	SetCollectionTrust(ctx context.Context, ownerID, collectionID string, trusted bool) (MemoryCollectionTrustResponse, error)
	SetCollectionEmbedding(ctx context.Context, ownerID, collectionID string, enabled, consent bool) (MemoryCollectionEmbedResponse, error)

	Search(ctx context.Context, ownerID, query, inGroups, cursor string, limit int) (MemorySearchResponse, error)
	GetTurnContextUsed(ctx context.Context, ownerID, sessionID, turnID string) (TurnContextUsedResponse, error)
	SetSessionLearn(ctx context.Context, ownerID, sessionID string, learn, cleanupLearned bool) (SessionLearnUpdateResult, error)
}

func (h *Handler) broadcastMemoryChanged(ownerID, kind string) {
	if h == nil || h.hub == nil || strings.TrimSpace(ownerID) == "" {
		return
	}
	payload, err := json.Marshal(struct {
		Kind string `json:"kind"`
	}{Kind: kind})
	if err != nil {
		return
	}
	h.hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamSystem,
		Type:    wsTypeMemoryChanged,
		Payload: payload,
	})
}

func canonicalMemoryDigest(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func canonicalKeepIDsDigest(ids []string) string {
	sorted := make([]string, 0, len(ids))
	for _, id := range ids {
		if t := strings.TrimSpace(id); t != "" {
			sorted = append(sorted, t)
		}
	}
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	return canonicalMemoryDigest(struct {
		Action string   `json:"action"`
		IDs    []string `json:"ids"`
	}{Action: opMemoryKeep, IDs: sorted})
}

func (h *Handler) issueMemoryUnlockChallenge(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, operationID, digest string) {
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return
	}
	challenge, err := h.store.IssueOperationChallenge(r.Context(), operationID, dev.ID, digest, digest)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	resp := operationChallengeResponse{OperationChallenge: challenge}
	if msg, msgErr := appdevice.BuildOperationUnlockMessage(operationID, dev.ID, digest, digest, challenge.Nonce); msgErr == nil {
		resp.WebAuthnOptions = h.buildUnlockWebAuthnOptions(r.Context(), dev, msg)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) verifyMemoryUnlock(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, operationID, digest string, proof *durable.ApprovalUnlockProof) bool {
	if proof == nil {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockRequired, "unlock proof is required for this action")
		return false
	}
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return false
	}
	if err := h.store.VerifyAndConsumeOperationUnlock(r.Context(), &appdevice.OperationUnlockRequest{
		OperationID:   operationID,
		DeviceID:      dev.ID,
		RequestDigest: digest,
		PreviewDigest: digest,
		Proof:         proof,
	}); err != nil {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof is invalid, expired, or already used")
		return false
	}
	return true
}

func writeMemoryServiceError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		switch code {
		case ErrorCodeInvalidArgument, ErrorCodeInvalidCursor:
			writeAppError(w, http.StatusBadRequest, code, err.Error())
		case ErrorCodeForbidden, ErrorCodeUnlockRequired, ErrorCodeUnlockProofInvalid, ErrorCodeLocalOnlyBlocked:
			writeAppError(w, http.StatusForbidden, code, err.Error())
		case ErrorCodeNotFound:
			writeAppError(w, http.StatusNotFound, code, err.Error())
		case ErrorCodeConflict, ErrorCodeGitOpsLocked:
			writeAppError(w, http.StatusConflict, code, err.Error())
		case ErrorCodeUnavailable:
			writeAppError(w, http.StatusServiceUnavailable, code, err.Error())
		default:
			writeAppError(w, http.StatusBadRequest, code, err.Error())
		}
		return
	}
	if code, ok := fault.CodeOf[configcontrol.ErrorCode](err); ok {
		if code == configcontrol.ErrorCodeFieldLocked {
			writeAppError(w, http.StatusConflict, ErrorCodeGitOpsLocked, err.Error())
			return
		}
	}
	writeFaultError(w, err)
}

func (h *Handler) handleGetMemoryPage(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.memoryPage == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "memory page is unavailable")
		return
	}
	group := strings.TrimSpace(r.URL.Query().Get("group"))
	cursor := strings.TrimSpace(r.URL.Query().Get("cursor"))
	limit := 20
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 100")
			return
		}
		limit = parsed
	}
	resp, err := h.memoryPage.GetMemoryPage(r.Context(), dev.OwnerID, group, cursor, limit)
	if err != nil {
		writeMemoryServiceError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) routeMemory(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if h.memoryPage == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "memory page is unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case tail == "keep/challenge" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		var body MemoryKeepChallengeRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if len(body.IDs) == 0 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "ids must not be empty")
			return
		}
		h.issueMemoryUnlockChallenge(w, r, dev, opMemoryKeep, canonicalKeepIDsDigest(body.IDs))
		return

	case tail == "keep" && r.Method == http.MethodPost:
		var body MemoryKeepRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if !body.KeepAll && len(body.IDs) == 0 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "ids must not be empty")
			return
		}
		inspection, err := h.memoryPage.InspectKeepFacts(r.Context(), dev.OwnerID, body.IDs, body.KeepAll)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		targetIDs := body.IDs
		if body.KeepAll {
			targetIDs = inspection.EligibleIDs
		} else if len(inspection.NeedsProofIDs) > 0 {
			if !requireCap(w, dev, appdevice.CapabilityApprovals) {
				return
			}
			if !h.verifyMemoryUnlock(w, r, dev, opMemoryKeep, canonicalKeepIDsDigest(body.IDs), body.UnlockProof) {
				return
			}
		}
		res, err := h.memoryPage.KeepFacts(r.Context(), dev.OwnerID, targetIDs, body.Supersede)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		if body.KeepAll && len(inspection.NeedsProofIDs) > 0 {
			res.SkippedIDs = inspection.NeedsProofIDs
		}
		h.broadcastMemoryChanged(dev.OwnerID, "facts")
		writeJSON(w, http.StatusOK, res)
		return

	case tail == "about" && r.Method == http.MethodPut:
		var body MemoryAboutUpdateRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		about, err := h.memoryPage.UpdateOwnerAbout(r.Context(), dev.OwnerID, body.Body)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		h.broadcastMemoryChanged(dev.OwnerID, "about")
		writeJSON(w, http.StatusOK, about)
		return

	case tail == "recall-window" && r.Method == http.MethodPost:
		var body MemoryRecallWindowRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		res, err := h.memoryPage.SetRecallWindow(r.Context(), dev.OwnerID, body.Window, body.ConfirmPurge, body.RebuildOlder)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		if !res.RequiresConfirmation {
			h.broadcastMemoryChanged(dev.OwnerID, "recall_window")
		}
		writeJSON(w, http.StatusOK, res)
		return

	case tail == "tidy" && r.Method == http.MethodPost:
		res, err := h.memoryPage.RunTidyUp(r.Context(), dev.OwnerID)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		h.broadcastMemoryChanged(dev.OwnerID, "facts")
		writeJSON(w, http.StatusOK, res)
		return

	case tail == "erase/challenge" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		var body MemoryEraseChallengeRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		scope := strings.ToLower(strings.TrimSpace(body.Scope))
		if scope != "facts" && scope != "all" {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "scope must be facts or all")
			return
		}
		digest := canonicalMemoryDigest(struct {
			Action     string `json:"action"`
			Scope      string `json:"scope"`
			EraseMarks bool   `json:"erase_marks"`
		}{Action: opMemoryErase, Scope: scope, EraseMarks: body.EraseMarks})
		h.issueMemoryUnlockChallenge(w, r, dev, opMemoryErase, digest)
		return

	case tail == "erase" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		var body MemoryEraseRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		scope := strings.ToLower(strings.TrimSpace(body.Scope))
		if scope != "facts" && scope != "all" {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "scope must be facts or all")
			return
		}
		if strings.TrimSpace(body.ConfirmWord) != "ERASE" {
			writeAppError(w, http.StatusBadRequest, ErrorCodeConfirmationRequired, "type ERASE to confirm permanent deletion")
			return
		}
		digest := canonicalMemoryDigest(struct {
			Action     string `json:"action"`
			Scope      string `json:"scope"`
			EraseMarks bool   `json:"erase_marks"`
		}{Action: opMemoryErase, Scope: scope, EraseMarks: body.EraseMarks})
		if !h.verifyMemoryUnlock(w, r, dev, opMemoryErase, digest, body.UnlockProof) {
			return
		}
		res, err := h.memoryPage.EraseMemory(r.Context(), dev.OwnerID, scope, body.EraseMarks)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		h.broadcastMemoryChanged(dev.OwnerID, "erase")
		writeJSON(w, http.StatusOK, res)
		return

	case strings.HasPrefix(tail, "collections/"):
		h.routeMemoryCollections(w, r, dev, strings.TrimPrefix(tail, "collections/"))
		return
	}

	h.routeMemoryFact(w, r, dev, tail)
}

func (h *Handler) routeMemoryFact(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	switch {
	case strings.HasSuffix(tail, "/restore") && r.Method == http.MethodPost:
		factID := strings.TrimSuffix(tail, "/restore")
		fact, err := h.memoryPage.RestoreFact(r.Context(), dev.OwnerID, factID)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		h.broadcastMemoryChanged(dev.OwnerID, "facts")
		writeJSON(w, http.StatusOK, fact)

	case strings.HasSuffix(tail, "/reject") && r.Method == http.MethodPost:
		factID := strings.TrimSuffix(tail, "/reject")
		if err := h.memoryPage.RejectFact(r.Context(), dev.OwnerID, factID); err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		h.broadcastMemoryChanged(dev.OwnerID, "facts")
		writeJSON(w, http.StatusOK, struct {
			Rejected bool   `json:"rejected"`
			ID       string `json:"id"`
		}{Rejected: true, ID: factID})

	case strings.HasSuffix(tail, "/remove-old-chats") && r.Method == http.MethodPost:
		factID := strings.TrimSuffix(tail, "/remove-old-chats")
		res, err := h.memoryPage.RemoveFactFromOldChats(r.Context(), dev.OwnerID, factID)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		h.broadcastMemoryChanged(dev.OwnerID, "recall")
		writeJSON(w, http.StatusOK, res)

	case !strings.Contains(tail, "/") && tail != "" && r.Method == http.MethodGet:
		detail, err := h.memoryPage.GetMemoryFact(r.Context(), dev.OwnerID, tail)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, detail)

	case !strings.Contains(tail, "/") && tail != "" && r.Method == http.MethodPut:
		var body MemoryChangeRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		fact, err := h.memoryPage.ChangeFact(r.Context(), dev.OwnerID, tail, body.Sentence)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		h.broadcastMemoryChanged(dev.OwnerID, "facts")
		writeJSON(w, http.StatusOK, fact)

	case !strings.Contains(tail, "/") && tail != "" && r.Method == http.MethodDelete:
		res, err := h.memoryPage.ForgetFact(r.Context(), dev.OwnerID, tail)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		h.broadcastMemoryChanged(dev.OwnerID, "facts")
		writeJSON(w, http.StatusOK, res)

	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "memory endpoint not found")
	}
}

func (h *Handler) routeMemoryCollections(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	colID, rest, hasRest := strings.Cut(tail, "/")
	colID = strings.TrimSpace(colID)
	if colID == "" {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "collection not found")
		return
	}
	if !hasRest {
		switch r.Method {
		case http.MethodGet:
			detail, err := h.memoryPage.GetCollection(r.Context(), dev.OwnerID, colID)
			if err != nil {
				writeMemoryServiceError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, detail)
		case http.MethodDelete:
			if err := h.memoryPage.DeleteCollection(r.Context(), dev.OwnerID, colID); err != nil {
				writeMemoryServiceError(w, err)
				return
			}
			h.broadcastMemoryChanged(dev.OwnerID, "collections")
			writeJSON(w, http.StatusOK, struct {
				Deleted      bool   `json:"deleted"`
				CollectionID string `json:"collection_id"`
			}{Deleted: true, CollectionID: colID})
		default:
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "collection endpoint not found")
		}
		return
	}

	switch {
	case rest == "files" && r.Method == http.MethodPost:
		h.handleMemoryCollectionUploadFiles(w, r, dev, colID)
	case strings.HasPrefix(rest, "files/") && r.Method == http.MethodDelete:
		sourceID := strings.TrimPrefix(rest, "files/")
		if sourceID == "" || strings.Contains(sourceID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "file not found")
			return
		}
		if err := h.memoryPage.DeleteCollectionFile(r.Context(), dev.OwnerID, colID, sourceID); err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		h.broadcastMemoryChanged(dev.OwnerID, "collections")
		writeJSON(w, http.StatusOK, struct {
			Deleted  bool   `json:"deleted"`
			SourceID string `json:"source_id"`
		}{Deleted: true, SourceID: sourceID})
	case rest == "folders/challenge" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		var body MemoryFolderChallengeRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Path) == "" {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "path is required")
			return
		}
		digest := canonicalMemoryDigest(struct {
			Action     string `json:"action"`
			Collection string `json:"collection"`
			Path       string `json:"path"`
		}{Action: opKBFolderAdd, Collection: colID, Path: strings.TrimSpace(body.Path)})
		h.issueMemoryUnlockChallenge(w, r, dev, opKBFolderAdd, digest)
	case rest == "folders" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		var body MemoryFolderAttachRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if strings.TrimSpace(body.Path) == "" {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "path is required")
			return
		}
		digest := canonicalMemoryDigest(struct {
			Action     string `json:"action"`
			Collection string `json:"collection"`
			Path       string `json:"path"`
		}{Action: opKBFolderAdd, Collection: colID, Path: strings.TrimSpace(body.Path)})
		if !h.verifyMemoryUnlock(w, r, dev, opKBFolderAdd, digest, body.UnlockProof) {
			return
		}
		folder, err := h.memoryPage.AttachCollectionFolder(r.Context(), dev.OwnerID, colID, body.Path)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		h.broadcastMemoryChanged(dev.OwnerID, "collections")
		writeJSON(w, http.StatusOK, folder)
	case strings.HasPrefix(rest, "folders/") && r.Method == http.MethodDelete:
		if !requireCap(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		folderID := strings.TrimPrefix(rest, "folders/")
		if folderID == "" || strings.Contains(folderID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "folder not found")
			return
		}
		if err := h.memoryPage.DeleteCollectionFolder(r.Context(), dev.OwnerID, colID, folderID); err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		h.broadcastMemoryChanged(dev.OwnerID, "collections")
		writeJSON(w, http.StatusOK, struct {
			Deleted  bool   `json:"deleted"`
			FolderID string `json:"folder_id"`
		}{Deleted: true, FolderID: folderID})
	case rest == "trust/challenge" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		var body MemoryTrustChallengeRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		digest := canonicalMemoryDigest(struct {
			Action     string `json:"action"`
			Collection string `json:"collection"`
			Trusted    bool   `json:"trusted"`
		}{Action: opKBTrust, Collection: colID, Trusted: body.Trusted})
		h.issueMemoryUnlockChallenge(w, r, dev, opKBTrust, digest)
	case rest == "trust" && r.Method == http.MethodPost:
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		var body MemoryTrustRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if body.Trusted {
			digest := canonicalMemoryDigest(struct {
				Action     string `json:"action"`
				Collection string `json:"collection"`
				Trusted    bool   `json:"trusted"`
			}{Action: opKBTrust, Collection: colID, Trusted: true})
			if !h.verifyMemoryUnlock(w, r, dev, opKBTrust, digest, body.UnlockProof) {
				return
			}
		}
		res, err := h.memoryPage.SetCollectionTrust(r.Context(), dev.OwnerID, colID, body.Trusted)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		h.broadcastMemoryChanged(dev.OwnerID, "collections")
		writeJSON(w, http.StatusOK, res)
	case rest == "embed" && r.Method == http.MethodPost:
		var body MemoryCollectionEmbedRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		res, err := h.memoryPage.SetCollectionEmbedding(r.Context(), dev.OwnerID, colID, body.Enabled, body.Consent)
		if err != nil {
			writeMemoryServiceError(w, err)
			return
		}
		h.broadcastMemoryChanged(dev.OwnerID, "collections")
		writeJSON(w, http.StatusOK, res)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "collection endpoint not found")
	}
}

func (h *Handler) handleMemoryCollectionUploadFiles(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, colID string) {
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	var files []MemoryUploadFile
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxMemoryMultipartBody)
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid multipart upload")
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		headers := r.MultipartForm.File["files"]
		if len(headers) == 0 {
			headers = r.MultipartForm.File["file"]
		}
		if len(headers) == 0 || len(headers) > maxMemoryUploads {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "upload between 1 and 50 files at once")
			return
		}
		for _, fh := range headers {
			name := path.Base(strings.TrimSpace(fh.Filename))
			if reason, ok := h.memoryPage.ValidateUploadFile(name, fh.Header.Get("Content-Type")); !ok {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, reason)
				return
			}
		}
		for _, fh := range headers {
			f, err := fh.Open()
			if err != nil {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "could not read uploaded file")
				return
			}
			data, readErr := io.ReadAll(io.LimitReader(f, maxMemoryFileSize+1))
			_ = f.Close()
			if readErr != nil {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "could not read uploaded file")
				return
			}
			if int64(len(data)) > maxMemoryFileSize {
				writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "uploaded file exceeds size limit")
				return
			}
			artID, idErr := newArtifactID("kba_")
			if idErr != nil {
				writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "could not allocate upload id")
				return
			}
			files = append(files, MemoryUploadFile{
				ArtifactID:  artID,
				Filename:    path.Base(strings.TrimSpace(fh.Filename)),
				ContentType: fh.Header.Get("Content-Type"),
				Data:        data,
			})
		}
	} else {
		var body MemoryUploadFilesRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if len(body.AttachmentIDs) == 0 || len(body.AttachmentIDs) > maxMemoryUploads {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "provide between 1 and 50 attachment_ids")
			return
		}
		if h.attachments == nil || h.attachments.Artifacts == nil || h.sessions == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "attachments are unavailable")
			return
		}
		for _, rawID := range body.AttachmentIDs {
			artID := strings.TrimSpace(rawID)
			if artID == "" {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "attachment_id must not be empty")
				return
			}
			reader, meta, err := h.attachments.Artifacts.Open(r.Context(), artID)
			if err != nil {
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "attachment not found")
				return
			}
			sess, sErr := h.sessions.Get(r.Context(), meta.SessionID)
			if sErr != nil || sess.OwnerID != dev.OwnerID {
				_ = reader.Close()
				writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "attachment access denied")
				return
			}
			if reason, ok := h.memoryPage.ValidateUploadFile(meta.Filename, meta.MediaType); !ok {
				_ = reader.Close()
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, reason)
				return
			}
			data, readErr := io.ReadAll(io.LimitReader(reader, maxMemoryFileSize+1))
			_ = reader.Close()
			if readErr != nil {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "could not read attachment")
				return
			}
			if int64(len(data)) > maxMemoryFileSize {
				writeAppError(w, http.StatusRequestEntityTooLarge, ErrorCodePayloadTooLarge, "attachment exceeds size limit")
				return
			}
			files = append(files, MemoryUploadFile{
				ArtifactID:  artID,
				Filename:    meta.Filename,
				ContentType: meta.MediaType,
				Data:        data,
			})
		}
	}

	res, err := h.memoryPage.UploadCollectionFiles(r.Context(), dev.OwnerID, colID, files)
	if err != nil {
		writeMemoryServiceError(w, err)
		return
	}
	h.broadcastMemoryChanged(dev.OwnerID, "collections")
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleSearch(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.memoryPage == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "search is unavailable")
		return
	}
	q := r.URL.Query().Get("q")
	inGroups := strings.TrimSpace(r.URL.Query().Get("in"))
	cursor := strings.TrimSpace(r.URL.Query().Get("cursor"))
	limit := 5
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 50 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be between 1 and 50")
			return
		}
		limit = parsed
	}
	res, err := h.memoryPage.Search(r.Context(), dev.OwnerID, q, inGroups, cursor, limit)
	if err != nil {
		writeMemoryServiceError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleGetTurnContextUsed(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, sessionID, turnID string) {
	if h.memoryPage == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "turn context inspection is unavailable")
		return
	}
	res, err := h.memoryPage.GetTurnContextUsed(r.Context(), dev.OwnerID, sessionID, turnID)
	if err != nil {
		writeMemoryServiceError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, res)
}
