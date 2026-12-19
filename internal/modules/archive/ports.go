package archive

import (
	"context"
)

type SessionRecord struct {
	ID           string `json:"id"`
	OwnerID      string `json:"owner_id"`
	AgentID      string `json:"agent_id"`
	Origin       string `json:"origin"`
	DeliveryMode string `json:"delivery_mode"`
	Title        string `json:"title"`
	TitleLocked  bool   `json:"title_locked"`
	MetadataJSON string `json:"metadata_json"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

type EventRecord struct {
	ID                string  `json:"id"`
	SessionID         string  `json:"session_id"`
	Sequence          int64   `json:"sequence"`
	TurnID            string  `json:"turn_id"`
	InvocationID      string  `json:"invocation_id"`
	Branch            string  `json:"branch"`
	Author            string  `json:"author"`
	Kind              string  `json:"kind"`
	SchemaVersion     int64   `json:"schema_version"`
	PayloadJSON       string  `json:"payload_json"`
	ProviderUsageJSON *string `json:"provider_usage_json,omitempty"`
	CreatedAt         string  `json:"created_at"`
}

type MemoryDocumentRecord struct {
	ID                 string  `json:"id"`
	OwnerID            string  `json:"owner_id"`
	AgentID            string  `json:"agent_id"`
	SessionID          string  `json:"session_id"`
	Kind               string  `json:"kind"`
	SourceFromSequence int64   `json:"source_from_sequence"`
	SourceToSequence   int64   `json:"source_to_sequence"`
	Content            string  `json:"content"`
	TrustLabel         string  `json:"trust_label"`
	PromptVersion      *string `json:"prompt_version,omitempty"`
	ModelProtocol      *string `json:"model_protocol,omitempty"`
	ModelName          *string `json:"model_name,omitempty"`
	Tainted            *int64  `json:"tainted,omitempty"`
	CreatedAt          string  `json:"created_at"`
	ExpiresAt          *string `json:"expires_at,omitempty"`
}

type ProfileFactRecord struct {
	ID                      string  `json:"id"`
	OwnerID                 string  `json:"owner_id"`
	AgentID                 string  `json:"agent_id"`
	Category                string  `json:"category"`
	FactKey                 string  `json:"fact_key"`
	FactValue               string  `json:"fact_value"`
	ValueDigest             string  `json:"value_digest"`
	Status                  string  `json:"status"`
	Origin                  string  `json:"origin"`
	OwnerVerified           bool    `json:"owner_verified"`
	Confidence              float64 `json:"confidence"`
	ConfidencePolicyVersion string  `json:"confidence_policy_version"`
	ConflictsWithID         *string `json:"conflicts_with_id,omitempty"`
	SupersededByID          *string `json:"superseded_by_id,omitempty"`
	ValidFrom               *string `json:"valid_from,omitempty"`
	ValidUntil              *string `json:"valid_until,omitempty"`
	FadedAt                 *string `json:"faded_at,omitempty"`
	TaintSource             *string `json:"taint_source,omitempty"`
	CreatedAt               string  `json:"created_at"`
	UpdatedAt               string  `json:"updated_at"`
}

type ProfileEvidenceRecord struct {
	ID                    string  `json:"id"`
	FactID                string  `json:"fact_id"`
	SourceEventID         *string `json:"source_event_id,omitempty"`
	SourceDocID           *string `json:"source_doc_id,omitempty"`
	SourceDigest          string  `json:"source_digest"`
	ExtractorProvider     *string `json:"extractor_provider,omitempty"`
	ExtractorModel        *string `json:"extractor_model,omitempty"`
	ExtractorModelVersion *string `json:"extractor_model_version,omitempty"`
	PromptVersion         *string `json:"prompt_version,omitempty"`
	PromptDigest          *string `json:"prompt_digest,omitempty"`
	ObservedAt            string  `json:"observed_at"`
}

type GoalRecord struct {
	ID                       string `json:"id"`
	OwnerID                  string `json:"owner_id"`
	AgentID                  string `json:"agent_id"`
	Title                    string `json:"title"`
	Intent                   string `json:"intent"`
	Status                   string `json:"status"`
	ConstraintsJSON          string `json:"constraints_json"`
	ResourceKeysJSON         string `json:"resource_keys_json"`
	RequiredDependenciesJSON string `json:"required_dependencies_json"`
	BudgetMicros             int64  `json:"budget_micros"`
	DeadlineAt               string `json:"deadline_at"`
	LeadTimeSeconds          int64  `json:"lead_time_seconds"`
	ActiveEnvelopeID         string `json:"active_envelope_id"`
	ActivePlanRevision       int64  `json:"active_plan_revision"`
	OriginSessionID          string `json:"origin_session_id"`
	ReplyChannel             string `json:"reply_channel"`
	ReplyAccount             string `json:"reply_account"`
	ReplyChannelID           string `json:"reply_channel_id"`
	ReplyThreadID            string `json:"reply_thread_id"`
	TaintedExternal          bool   `json:"tainted_external"`
	PauseReason              string `json:"pause_reason"`
	Summary                  string `json:"summary"`
	DeadlineRiskAlertedAt    string `json:"deadline_risk_alerted_at"`
	ConflictAlertedDigest    string `json:"conflict_alerted_digest"`
	CreatedAt                string `json:"created_at"`
	UpdatedAt                string `json:"updated_at"`
	CompletedAt              string `json:"completed_at"`
}

type ArtifactRecord struct {
	ID           string  `json:"id"`
	BlobDigest   string  `json:"blob_digest"`
	MediaType    string  `json:"media_type"`
	ByteSize     int64   `json:"byte_size"`
	SessionID    string  `json:"session_id"`
	EventID      *string `json:"event_id,omitempty"`
	Filename     string  `json:"filename"`
	MetadataJSON string  `json:"metadata_json"`
	CreatedAt    string  `json:"created_at"`
}

type SessionPort interface {
	ListOwnerSessions(ctx context.Context, ownerID string) ([]SessionRecord, error)
	ListOwnerEvents(ctx context.Context, ownerID string) ([]EventRecord, error)
	ImportSession(ctx context.Context, record *SessionRecord) (bool, error)
	ImportEvent(ctx context.Context, record *EventRecord) (bool, error)
	DeleteOwnerSession(ctx context.Context, ownerID, sessionID string) (bool, error)
}

type MemoryPort interface {
	ListOwnerDocuments(ctx context.Context, ownerID string) ([]MemoryDocumentRecord, error)
	ImportDocument(ctx context.Context, record *MemoryDocumentRecord) (bool, error)
	DeleteOwnerDocument(ctx context.Context, ownerID, documentID string) (bool, error)
	RebuildFTS(ctx context.Context) error
	BackfillEmbeddingsOnce(ctx context.Context, maxRows int) (int, error)
}

type ProfilePort interface {
	ListOwnerFacts(ctx context.Context, ownerID string) ([]ProfileFactRecord, error)
	ListOwnerEvidence(ctx context.Context, ownerID string) ([]ProfileEvidenceRecord, error)
	ImportFact(ctx context.Context, record *ProfileFactRecord) (bool, error)
	ImportEvidence(ctx context.Context, record *ProfileEvidenceRecord) (bool, error)
	DeleteOwnerFact(ctx context.Context, ownerID, factID string) (bool, error)
	DeleteOwnerEntity(ctx context.Context, ownerID, entityID string) (bool, error)
	DeleteSessionEvidence(ctx context.Context, ownerID, sessionID string) error
	RebuildFTS(ctx context.Context) error
	BackfillEmbeddingsOnce(ctx context.Context, maxRows int) (int, error)
}

type GoalPort interface {
	ListOwnerGoals(ctx context.Context, ownerID string) ([]GoalRecord, error)
	ImportGoal(ctx context.Context, record *GoalRecord) (bool, error)
}

type ArtifactPort interface {
	ListOwnerArtifacts(ctx context.Context, ownerID string) ([]ArtifactRecord, error)
	ReadBlob(ctx context.Context, digest string) ([]byte, error)
	ImportArtifact(ctx context.Context, record *ArtifactRecord, content []byte) (bool, error)
	DeleteOwnerArtifact(ctx context.Context, ownerID, artifactID string) (bool, []string, error)
	DeleteSessionArtifacts(ctx context.Context, ownerID, sessionID string) ([]string, error)
	UnlinkBlobs(relPaths []string)
}

type KnowledgeRebuildPort interface {
	RebuildIndex(ctx context.Context) (int, error)
}
