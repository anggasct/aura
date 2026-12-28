package imagegen

import (
	"context"
	"encoding/json"
	"time"

	"github.com/anggasct/aura/internal/platform/vision"
)

type Protocol string

const (
	ProtocolGeminiImagen Protocol = "gemini_imagen"
	ProtocolOpenAIImages Protocol = "openai_images"
	ProtocolOpenAICompat Protocol = "openai_compat_images"
	ProtocolComfyUI      Protocol = "comfyui"
)

type OperationKind string

const (
	OpGenerate OperationKind = "generate"
	OpEdit     OperationKind = "edit"
)

type Quality string

const (
	QualityStandard Quality = "standard"
	QualityHigh     Quality = "high"
	QualityDraft    Quality = "draft"
)

func (q Quality) Valid() bool {
	return q == QualityDraft || q == QualityStandard || q == QualityHigh
}

const (
	C2PAStatusProviderPresent = "provider_present"
	C2PAStatusAuraSignedOnly  = "aura_signed_only"
)

type ImageInput struct {
	ArtifactID string `json:"artifact_id"`
	Digest     string `json:"digest,omitempty"`
	MIME       string `json:"mime,omitempty"`
	Trust      string `json:"trust,omitempty"`
}

type GenerateRequest struct {
	InvocationID    string
	JobID           string
	OwnerID         string
	PrincipalClass  string
	SessionID       string
	ProjectID       string
	TurnID          string
	AgentID         string
	Route           string
	Prompt          string
	NegativePrompt  string
	AspectRatio     string
	Size            string
	Quality         Quality
	Style           string
	Background      string
	Count           int
	Seed            *int64
	ReferenceImages []ImageInput
	SessionTainted  bool
	FreshApproval   bool
}

type EditRequest struct {
	InvocationID    string
	JobID           string
	OwnerID         string
	PrincipalClass  string
	SessionID       string
	ProjectID       string
	TurnID          string
	AgentID         string
	Route           string
	Prompt          string
	NegativePrompt  string
	SourceImage     ImageInput
	MaskImage       *ImageInput
	ReferenceImages []ImageInput
	Size            string
	Quality         Quality
	Background      string
	Count           int
	Seed            *int64
	SessionTainted  bool
	FreshApproval   bool
}

type RawGeneratedImage struct {
	Index           int
	Data            []byte
	DeclaredMIME    string
	RevisedPrompt   string
	Seed            *int64
	ProviderImageID string
}

type ProviderResponse struct {
	Provider        string
	Protocol        Protocol
	ModelID         string
	ProviderUsageID string
	Images          []RawGeneratedImage
	UsageJSON       json.RawMessage
}

type ImageGenerationPort interface {
	Protocol() Protocol
	SupportsEdit() bool
	Generate(ctx context.Context, req *GenerateRequest, refs [][]byte) (*ProviderResponse, error)
	Edit(ctx context.Context, req *EditRequest, srcBytes, maskBytes []byte, refs [][]byte) (*ProviderResponse, error)
}

type ProvenanceRecord struct {
	ID                   string          `json:"id"`
	ArtifactID           string          `json:"artifact_id"`
	OwnerID              string          `json:"owner_id"`
	SessionID            string          `json:"session_id"`
	ProjectID            string          `json:"project_id,omitempty"`
	TurnID               string          `json:"turn_id,omitempty"`
	Operation            OperationKind   `json:"operation"`
	Provider             string          `json:"provider"`
	Protocol             Protocol        `json:"protocol"`
	ModelDefinitionID    string          `json:"model_definition_id"`
	OutputSHA256         string          `json:"output_sha256"`
	PromptSHA256         string          `json:"prompt_sha256"`
	PromptText           string          `json:"prompt_text,omitempty"`
	MIME                 string          `json:"mime"`
	Width                int             `json:"width"`
	Height               int             `json:"height"`
	EncodedBytes         int64           `json:"encoded_bytes"`
	ParamsJSON           json.RawMessage `json:"params_json"`
	ParentArtifactID     string          `json:"parent_artifact_id,omitempty"`
	MaskArtifactID       string          `json:"mask_artifact_id,omitempty"`
	ReferenceArtifactIDs []string        `json:"reference_artifact_ids,omitempty"`
	C2PAStatus           string          `json:"c2pa_status"`
	ProvenanceSigEd25519 string          `json:"provenance_sig_ed25519"`
	CostMicros           int64           `json:"cost_micros"`
	ReservationID        string          `json:"reservation_id"`
	CreatedAt            time.Time       `json:"created_at"`
}

type GeneratedResult struct {
	Record ProvenanceRecord `json:"record"`
	Part   vision.ImagePart `json:"part"`
}

type ListFilter struct {
	OwnerID          string
	SessionID        string
	ProjectID        string
	Query            string
	ParentArtifactID string
	Cursor           string
	Limit            int
}

type EstimateRequest struct {
	OwnerID   string
	Operation OperationKind
	Size      string
	Quality   Quality
	Count     int
	Route     string
}

type EstimateResult struct {
	EstimatedCostMicros    int64 `json:"estimated_cost_micros"`
	EstimatedSeconds       int   `json:"estimated_seconds"`
	MonthlyRemainingMicros int64 `json:"monthly_remaining_micros"`
	Available              bool  `json:"available"`
}

type DeleteResult struct {
	ID         string `json:"id"`
	BlobPurged bool   `json:"blob_purged"`
}

type ProgressEvent struct {
	JobID               string `json:"job_id"`
	OwnerID             string `json:"-"`
	SessionID           string `json:"session_id"`
	Status              string `json:"status"`
	EstimatedSeconds    int    `json:"estimated_seconds"`
	EstimatedCostMicros int64  `json:"estimated_cost_micros"`
	ImageID             string `json:"image_id,omitempty"`
	ErrorCode           string `json:"error_code,omitempty"`
}

type ImageDetail struct {
	Record            ProvenanceRecord   `json:"record"`
	ProjectID         string             `json:"project_id,omitempty"`
	ThumbnailURL      string             `json:"thumbnail_url,omitempty"`
	Ancestors         []ProvenanceRecord `json:"ancestors"`
	Children          []ProvenanceRecord `json:"children"`
	SignatureVerified bool               `json:"signature_verified"`
	Part              vision.ImagePart   `json:"part"`
}

type Service interface {
	Generate(ctx context.Context, req *GenerateRequest) ([]GeneratedResult, error)
	Edit(ctx context.Context, req *EditRequest) ([]GeneratedResult, error)
	Get(ctx context.Context, ownerID, imageID string) (*ProvenanceRecord, error)
	GetByArtifactID(ctx context.Context, ownerID, artifactID string) (*ProvenanceRecord, error)
	GetDetail(ctx context.Context, ownerID, imageID string) (*ImageDetail, error)
	List(ctx context.Context, filter *ListFilter) ([]ProvenanceRecord, string, error)
	Estimate(ctx context.Context, req *EstimateRequest) (EstimateResult, error)
	GetThumbnail(ctx context.Context, ownerID, imageID string) (data []byte, etag string, err error)
	OpenFile(ctx context.Context, ownerID, imageID string) (data []byte, rec *ProvenanceRecord, err error)
	CancelJob(ctx context.Context, ownerID, jobID string) (bool, error)
	Delete(ctx context.Context, ownerID, imageID string) error
	DeleteImage(ctx context.Context, ownerID, imageID string) (DeleteResult, error)
}
