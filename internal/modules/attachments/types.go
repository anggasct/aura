package attachments

import (
	"context"
	"time"

	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	EventKindFileShared = "file.shared"

	DefaultListLimit = 20
	MaxListLimit     = 100

	DefaultReadLimit = 16000
	MaxReadLimit     = 32000

	MaxReadRawBytes       = 25 << 20
	MaxInlineContentBytes = 5 << 20
	MaxWorkspaceFileBytes = 25 << 20
	MaxCaptionRunes       = 1000
	MaxFilenameBytes      = 120
	MaxQueryBytes         = 200
)

type Broadcaster interface {
	Publish(ownerID string, frame *turn.HubFrame) turn.HubFrame
}

type EventAppender interface {
	AppendSequenced(ctx context.Context, sessionID string, event *turn.Event) (uint64, error)
}

type ArtifactSummary struct {
	ArtifactID string    `json:"artifact_id"`
	SessionID  string    `json:"session_id"`
	Filename   string    `json:"filename"`
	MediaType  string    `json:"media_type"`
	SizeBytes  int64     `json:"size_bytes"`
	CreatedAt  time.Time `json:"created_at"`
}

type ReadResult struct {
	ArtifactID string `json:"artifact_id"`
	Filename   string `json:"filename"`
	MediaType  string `json:"media_type"`
	TotalBytes int    `json:"total_bytes"`
	Offset     int    `json:"offset"`
	Content    string `json:"content"`
	Truncated  bool   `json:"truncated"`
	NextOffset int    `json:"next_offset"`
}

type SendRequest struct {
	OwnerID    string
	SessionID  string
	AgentID    string
	TurnID     string
	ArtifactID string
	Filename   string
	Content    string
	MediaType  string
	Path       string
	Caption    string
}

type FileSharedPayload struct {
	ArtifactID string `json:"artifact_id"`
	Filename   string `json:"filename"`
	MediaType  string `json:"media_type"`
	SizeBytes  int64  `json:"size_bytes"`
	Caption    string `json:"caption,omitempty"`
}

type SendResult struct {
	ArtifactID string `json:"artifact_id"`
	SessionID  string `json:"session_id"`
	Filename   string `json:"filename"`
	MediaType  string `json:"media_type"`
	SizeBytes  int64  `json:"size_bytes"`
	Caption    string `json:"caption"`
	EventID    string `json:"event_id"`
}

type SendOutcome struct {
	Result  SendResult
	OwnerID string
	Event   turn.Event
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
