package appchannel

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/imagegen"
	"github.com/anggasct/aura/internal/platform/turn"
)

type imageGalleryCard struct {
	ID                string    `json:"id"`
	ArtifactID        string    `json:"artifact_id"`
	MIME              string    `json:"mime"`
	Width             int       `json:"width"`
	Height            int       `json:"height"`
	Operation         string    `json:"operation"`
	Provider          string    `json:"provider,omitempty"`
	ModelDefinitionID string    `json:"model_definition_id"`
	PromptText        string    `json:"prompt_text,omitempty"`
	SessionID         string    `json:"session_id,omitempty"`
	ProjectID         string    `json:"project_id,omitempty"`
	ThumbnailURL      string    `json:"thumbnail_url"`
	C2PAStatus        string    `json:"c2pa_status"`
	ParentArtifactID  string    `json:"parent_artifact_id,omitempty"`
	CostMicros        int64     `json:"cost_micros"`
	CreatedAt         time.Time `json:"created_at"`
}

func cardFromProvenance(rec *imagegen.ProvenanceRecord) imageGalleryCard {
	return imageGalleryCard{
		ID:                rec.ID,
		ArtifactID:        rec.ArtifactID,
		MIME:              rec.MIME,
		Width:             rec.Width,
		Height:            rec.Height,
		Operation:         string(rec.Operation),
		Provider:          rec.Provider,
		ModelDefinitionID: rec.ModelDefinitionID,
		PromptText:        rec.PromptText,
		SessionID:         rec.SessionID,
		ProjectID:         rec.ProjectID,
		ThumbnailURL:      "/v1/app/images/" + rec.ID + "/thumbnail",
		C2PAStatus:        rec.C2PAStatus,
		ParentArtifactID:  rec.ParentArtifactID,
		CostMicros:        rec.CostMicros,
		CreatedAt:         rec.CreatedAt,
	}
}

func setImageAPIHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func writeImageError(w http.ResponseWriter, err error) {
	setImageAPIHeaders(w)
	if code, ok := fault.CodeOf[imagegen.ErrorCode](err); ok {
		status := http.StatusInternalServerError
		switch code {
		case imagegen.ErrorCodeInvalidArgument:
			status = http.StatusBadRequest
		case imagegen.ErrorCodeNotFound:
			status = http.StatusNotFound
		case imagegen.ErrorCodePermissionDenied, imagegen.ErrorCodeTaintEgressBlocked:
			status = http.StatusForbidden
		case imagegen.ErrorCodeBudgetExceeded, imagegen.ErrorCodeRateLimited:
			status = http.StatusTooManyRequests
		case imagegen.ErrorCodeContentRefused, imagegen.ErrorCodeOutputInvalid:
			status = http.StatusUnprocessableEntity
		case imagegen.ErrorCodeCapabilityUnsupported, imagegen.ErrorCodeUnavailable, imagegen.ErrorCodePriceUnknown, imagegen.ErrorCodeOverloaded:
			status = http.StatusServiceUnavailable
		case imagegen.ErrorCodeAuthFailed, imagegen.ErrorCodeProviderFailed:
			status = http.StatusBadGateway
		case imagegen.ErrorCodeArtifactUnavailable:
			status = http.StatusNotFound
		case imagegen.ErrorCodeTurnCancelled:
			status = http.StatusRequestTimeout
		}
		writeAppError(w, status, ErrorCode(code), err.Error())
		return
	}
	writeFaultError(w, err)
}

func (h *Handler) handleListImages(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	setImageAPIHeaders(w)
	if h.images == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "image generation is unavailable")
		return
	}
	q := r.URL.Query()
	limit := 20
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 50 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be an integer between 1 and 50")
			return
		}
		limit = parsed
	}
	items, nextCursor, err := h.images.List(r.Context(), &imagegen.ListFilter{
		OwnerID:          dev.OwnerID,
		SessionID:        strings.TrimSpace(q.Get("session_id")),
		ProjectID:        strings.TrimSpace(q.Get("project_id")),
		Query:            strings.TrimSpace(q.Get("q")),
		ParentArtifactID: strings.TrimSpace(q.Get("parent_artifact_id")),
		Cursor:           strings.TrimSpace(q.Get("cursor")),
		Limit:            limit,
	})
	if err != nil {
		writeImageError(w, err)
		return
	}
	cards := make([]imageGalleryCard, 0, len(items))
	for i := range items {
		cards = append(cards, cardFromProvenance(&items[i]))
	}
	writeJSON(w, http.StatusOK, struct {
		Images     []imageGalleryCard `json:"images"`
		NextCursor string             `json:"next_cursor,omitempty"`
	}{
		Images:     cards,
		NextCursor: nextCursor,
	})
}

func (h *Handler) routeImages(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	switch {
	case tail == "estimate" && r.Method == http.MethodGet:
		setImageAPIHeaders(w)
		h.handleEstimateImages(w, r, dev)
	case strings.HasPrefix(tail, "jobs/") && strings.HasSuffix(tail, "/cancel") && r.Method == http.MethodPost:
		setImageAPIHeaders(w)
		jobID := strings.TrimSuffix(strings.TrimPrefix(tail, "jobs/"), "/cancel")
		if jobID == "" || strings.Contains(jobID, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "image job not found")
			return
		}
		h.handleCancelImageJob(w, r, dev, jobID)
	case strings.HasSuffix(tail, "/thumbnail") && r.Method == http.MethodGet:
		id := strings.TrimSuffix(tail, "/thumbnail")
		if id == "" || strings.Contains(id, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "image not found")
			return
		}
		h.handleGetImageThumbnail(w, r, dev, id)
	case strings.HasSuffix(tail, "/file") && r.Method == http.MethodGet:
		id := strings.TrimSuffix(tail, "/file")
		if id == "" || strings.Contains(id, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "image not found")
			return
		}
		h.handleGetImageFile(w, r, dev, id)
	case strings.HasSuffix(tail, "/edit") && r.Method == http.MethodPost:
		setImageAPIHeaders(w)
		id := strings.TrimSuffix(tail, "/edit")
		if id == "" || strings.Contains(id, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "image not found")
			return
		}
		h.handleEditImage(w, r, dev, id)
	case strings.HasSuffix(tail, "/regenerate") && r.Method == http.MethodPost:
		setImageAPIHeaders(w)
		id := strings.TrimSuffix(tail, "/regenerate")
		if id == "" || strings.Contains(id, "/") {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "image not found")
			return
		}
		h.handleRegenerateImage(w, r, dev, id)
	case tail != "" && !strings.Contains(tail, "/") && r.Method == http.MethodGet:
		setImageAPIHeaders(w)
		h.handleGetImage(w, r, dev, tail)
	case tail != "" && !strings.Contains(tail, "/") && r.Method == http.MethodDelete:
		setImageAPIHeaders(w)
		h.handleDeleteImage(w, r, dev, tail)
	default:
		setImageAPIHeaders(w)
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "image endpoint not found")
	}
}

func (h *Handler) handleEstimateImages(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.images == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "image generation is unavailable")
		return
	}
	q := r.URL.Query()
	op := imagegen.OperationKind(strings.TrimSpace(q.Get("operation")))
	if op == "" {
		op = imagegen.OpGenerate
	}
	count := 1
	if raw := strings.TrimSpace(q.Get("count")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 8 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "count must be an integer between 1 and 8")
			return
		}
		count = parsed
	}
	est, err := h.images.Estimate(r.Context(), &imagegen.EstimateRequest{
		OwnerID:   dev.OwnerID,
		Operation: op,
		Size:      strings.TrimSpace(q.Get("size")),
		Quality:   imagegen.Quality(strings.TrimSpace(q.Get("quality"))),
		Count:     count,
	})
	if err != nil {
		writeImageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, est)
}

func (h *Handler) handleGetImageThumbnail(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	if !h.validateBrowserCookieSameOriginGET(w, r, dev) {
		return
	}
	if h.images == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "image generation is unavailable")
		return
	}
	data, etag, err := h.images.GetThumbnail(r.Context(), dev.OwnerID, id)
	if err != nil {
		writeImageError(w, err)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600, immutable")
	if etag != "" {
		w.Header().Set("ETag", etag)
		if etagMatchesHeader(r.Header.Get("If-None-Match"), etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, bytes.NewReader(data))
}

func (h *Handler) handleGetImageFile(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	if !h.validateBrowserCookieSameOriginGET(w, r, dev) {
		return
	}
	if h.images == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "image generation is unavailable")
		return
	}
	data, rec, err := h.images.OpenFile(r.Context(), dev.OwnerID, id)
	if err != nil {
		writeImageError(w, err)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600, immutable")
	etag := `"` + rec.OutputSHA256 + `"`
	w.Header().Set("ETag", etag)
	if etagMatchesHeader(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	ct := strings.TrimSpace(rec.MIME)
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, bytes.NewReader(data))
}

func (h *Handler) handleCancelImageJob(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, jobID string) {
	if h.images == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "image generation is unavailable")
		return
	}
	cancelled, err := h.images.CancelJob(r.Context(), dev.OwnerID, jobID)
	if err != nil {
		writeImageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		JobID     string `json:"job_id"`
		Cancelled bool   `json:"cancelled"`
	}{JobID: jobID, Cancelled: cancelled})
}

func (h *Handler) handleGetImage(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	if h.images == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "image generation is unavailable")
		return
	}
	detail, err := h.images.GetDetail(r.Context(), dev.OwnerID, id)
	if err != nil {
		writeImageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (h *Handler) handleEditImage(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	if h.images == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "image generation is unavailable")
		return
	}
	var body struct {
		Prompt               string   `json:"prompt"`
		NegativePrompt       string   `json:"negative_prompt,omitempty"`
		MaskArtifactID       string   `json:"mask_artifact_id,omitempty"`
		ReferenceArtifactIDs []string `json:"reference_artifact_ids,omitempty"`
		Size                 string   `json:"size,omitempty"`
		Quality              string   `json:"quality,omitempty"`
		Background           string   `json:"background,omitempty"`
		Count                int      `json:"count,omitempty"`
		Seed                 *int64   `json:"seed,omitempty"`
		SessionID            string   `json:"session_id,omitempty"`
		ProjectID            string   `json:"project_id,omitempty"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	parent, err := h.images.Get(r.Context(), dev.OwnerID, id)
	if err != nil {
		writeImageError(w, err)
		return
	}
	sessionID := cmp.Or(strings.TrimSpace(body.SessionID), parent.SessionID)
	projectID := cmp.Or(strings.TrimSpace(body.ProjectID), parent.ProjectID)
	var mask *imagegen.ImageInput
	if maskID := strings.TrimSpace(body.MaskArtifactID); maskID != "" {
		mask = &imagegen.ImageInput{ArtifactID: maskID}
	}
	refs := make([]imagegen.ImageInput, 0, len(body.ReferenceArtifactIDs))
	for _, rid := range body.ReferenceArtifactIDs {
		if trimmed := strings.TrimSpace(rid); trimmed != "" {
			refs = append(refs, imagegen.ImageInput{ArtifactID: trimmed})
		}
	}
	results, err := h.images.Edit(r.Context(), &imagegen.EditRequest{
		OwnerID:        dev.OwnerID,
		PrincipalClass: dev.PrincipalClass,
		SessionID:      sessionID,
		ProjectID:      projectID,
		Prompt:         body.Prompt,
		NegativePrompt: body.NegativePrompt,
		SourceImage: imagegen.ImageInput{
			ArtifactID: parent.ArtifactID,
			Digest:     parent.OutputSHA256,
		},
		MaskImage:       mask,
		ReferenceImages: refs,
		Size:            body.Size,
		Quality:         imagegen.Quality(strings.TrimSpace(body.Quality)),
		Background:      body.Background,
		Count:           body.Count,
		Seed:            body.Seed,
	})
	if err != nil {
		writeImageError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		Images []imagegen.GeneratedResult `json:"images"`
	}{Images: results})
}

func (h *Handler) handleRegenerateImage(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	if h.images == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "image generation is unavailable")
		return
	}
	var body struct {
		Size      string `json:"size,omitempty"`
		Quality   string `json:"quality,omitempty"`
		Count     int    `json:"count,omitempty"`
		Seed      *int64 `json:"seed,omitempty"`
		SessionID string `json:"session_id,omitempty"`
	}
	if r.ContentLength != 0 {
		if !decodeJSONBody(w, r, &body) {
			return
		}
	}
	orig, err := h.images.Get(r.Context(), dev.OwnerID, id)
	if err != nil {
		writeImageError(w, err)
		return
	}
	if strings.TrimSpace(orig.PromptText) == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "original prompt text is not stored for this image")
		return
	}
	var origParams struct {
		Size        string           `json:"size"`
		AspectRatio string           `json:"aspect_ratio"`
		Quality     imagegen.Quality `json:"quality"`
		Style       string           `json:"style"`
		Background  string           `json:"background"`
	}
	if len(orig.ParamsJSON) > 0 {
		_ = json.Unmarshal(orig.ParamsJSON, &origParams)
	}
	seed := body.Seed
	if seed == nil {
		s := randomPositiveSeed()
		seed = &s
	}
	sessionID := cmp.Or(strings.TrimSpace(body.SessionID), orig.SessionID)
	size := cmp.Or(strings.TrimSpace(body.Size), origParams.Size)
	quality := imagegen.Quality(cmp.Or(strings.TrimSpace(body.Quality), string(origParams.Quality)))

	var results []imagegen.GeneratedResult
	if orig.ParentArtifactID != "" {
		results, err = h.images.Edit(r.Context(), &imagegen.EditRequest{
			OwnerID:        dev.OwnerID,
			PrincipalClass: dev.PrincipalClass,
			SessionID:      sessionID,
			ProjectID:      orig.ProjectID,
			Prompt:         orig.PromptText,
			SourceImage:    imagegen.ImageInput{ArtifactID: orig.ParentArtifactID},
			Size:           size,
			Quality:        quality,
			Background:     origParams.Background,
			Count:          body.Count,
			Seed:           seed,
		})
	} else {
		results, err = h.images.Generate(r.Context(), &imagegen.GenerateRequest{
			OwnerID:        dev.OwnerID,
			PrincipalClass: dev.PrincipalClass,
			SessionID:      sessionID,
			ProjectID:      orig.ProjectID,
			Prompt:         orig.PromptText,
			AspectRatio:    origParams.AspectRatio,
			Size:           size,
			Quality:        quality,
			Style:          origParams.Style,
			Background:     origParams.Background,
			Count:          body.Count,
			Seed:           seed,
		})
	}
	if err != nil {
		writeImageError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		Images []imagegen.GeneratedResult `json:"images"`
	}{Images: results})
}

func (h *Handler) handleDeleteImage(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	if h.images == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "image generation is unavailable")
		return
	}
	res, err := h.images.DeleteImage(r.Context(), dev.OwnerID, id)
	if err != nil {
		writeImageError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Deleted    bool   `json:"deleted"`
		ID         string `json:"id"`
		BlobPurged bool   `json:"blob_purged"`
	}{Deleted: true, ID: res.ID, BlobPurged: res.BlobPurged})
}

type HubImageBroadcaster struct {
	hub *turn.SessionHub
}

func NewHubImageBroadcaster(hub *turn.SessionHub) *HubImageBroadcaster {
	return &HubImageBroadcaster{hub: hub}
}

func (b *HubImageBroadcaster) PublishImageProgress(_ context.Context, ev *imagegen.ProgressEvent) {
	if b == nil || b.hub == nil || ev == nil {
		return
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return
	}
	b.hub.Publish(ev.OwnerID, &turn.HubFrame{
		Stream:    turn.HubStreamChat,
		Type:      "image.progress",
		SessionID: ev.SessionID,
		Payload:   payload,
	})
}

func (b *HubImageBroadcaster) PublishGeneratedImage(_ context.Context, rec *imagegen.ProvenanceRecord) {
	if b == nil || b.hub == nil || rec == nil {
		return
	}
	payload, err := json.Marshal(struct {
		SessionID string           `json:"session_id"`
		TurnID    string           `json:"turn_id,omitempty"`
		Image     imageGalleryCard `json:"image"`
	}{
		SessionID: rec.SessionID,
		TurnID:    rec.TurnID,
		Image:     cardFromProvenance(rec),
	})
	if err != nil {
		return
	}
	b.hub.Publish(rec.OwnerID, &turn.HubFrame{
		Stream:    turn.HubStreamChat,
		Type:      "image.generated",
		SessionID: rec.SessionID,
		Payload:   payload,
	})
}

func randomPositiveSeed() int64 {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	val := int64(binary.LittleEndian.Uint64(raw[:]) & 0x7FFFFFFFFFFFFFFF)
	if val == 0 {
		return 1
	}
	return val
}
