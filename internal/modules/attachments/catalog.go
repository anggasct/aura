package attachments

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "attachments"

	operationList = "attachments.list"
	operationRead = "attachments.read"
	operationSend = "attachments.send"
)

func int64Ptr(v int64) *int64 { return &v }

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "List, read, and share file attachments across owner sessions",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:              operationList,
				Summary:         "List uploaded or shared file attachments",
				Description:     "Lists file attachments owned by the user across sessions or within a specific session, optionally filtered by filename or media type.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "session_id", Kind: operation.KindString, Summary: "optional session filter; omit to search all owner sessions", MaxLength: 128},
					{Name: "query", Kind: operation.KindString, Summary: "optional filename or media type filter", MaxLength: MaxQueryBytes},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum number of attachments to return", Default: json.RawMessage(`20`), Minimum: int64Ptr(1), Maximum: int64Ptr(MaxListLimit)},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "artifact_id"},
						{Name: "session_id"},
						{Name: "filename"},
						{Name: "media_type"},
						{Name: "size_bytes"},
						{Name: "created_at"},
					},
				},
			},
			{
				ID:              operationRead,
				Summary:         "Read extracted text from a file attachment",
				Description:     "Extracts readable text from an owner-scoped attachment (PDF, DOCX, XLSX, CSV, HTML, or UTF-8 text/code) and returns a bounded UTF-8 slice starting at offset.",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "artifact_id", Kind: operation.KindString, Summary: "attachment artifact id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "offset", Kind: operation.KindInteger, Summary: "byte offset into extracted UTF-8 text", Default: json.RawMessage(`0`), Minimum: int64Ptr(0)},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum UTF-8 bytes to return", Default: json.RawMessage(`16000`), Minimum: int64Ptr(1), Maximum: int64Ptr(MaxReadLimit)},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "artifact_id"},
						{Name: "filename"},
						{Name: "media_type"},
						{Name: "total_bytes"},
						{Name: "offset"},
						{Name: "content"},
						{Name: "truncated"},
						{Name: "next_offset"},
					},
				},
			},
			{
				ID:          operationSend,
				Summary:     "Share a file attachment into an owner session",
				Description: "Sends an existing attachment, generated UTF-8 file content, or a workspace file into an owner session as a downloadable file.shared chat event.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "session_id", Kind: operation.KindString, Summary: "target session id (defaults to active session)", MaxLength: 128},
					{Name: "artifact_id", Kind: operation.KindString, Summary: "existing owner artifact id to re-share", MinLength: 1, MaxLength: 128},
					{Name: "filename", Kind: operation.KindString, Summary: "filename for inline content or workspace override", MinLength: 1, MaxLength: MaxFilenameBytes},
					{Name: "content", Kind: operation.KindString, Summary: "UTF-8 file content to store and share", MaxLength: MaxInlineContentBytes},
					{Name: "media_type", Kind: operation.KindString, Summary: "optional MIME media type override", MaxLength: 128},
					{Name: "path", Kind: operation.KindString, Summary: "workspace-relative file path to share", MinLength: 1, MaxLength: 512},
					{Name: "caption", Kind: operation.KindString, Summary: "optional short message shown with the shared file", MaxLength: MaxCaptionRunes},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "artifact_id"},
						{Name: "session_id"},
						{Name: "filename"},
						{Name: "media_type"},
						{Name: "size_bytes"},
						{Name: "caption"},
						{Name: "event_id"},
					},
				},
			},
		},
	}
}
