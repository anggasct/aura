package imagegen

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "images"

	operationGenerate = "images.generate"
	operationEdit     = "images.edit"
	operationList     = "images.list"
	operationShow     = "images.show"
)

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Generate, edit, and inspect AI-generated image artifacts",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:             operationGenerate,
				Summary:        "Generate one or more images from a text prompt",
				Description:    "Generates local owner image artifacts via the configured image generation provider and returns metadata-only image_ref.v1 references.",
				Exposure:       operation.ExposureAgent,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternal,
				ReachesNetwork: true,
				Sink:           false,
				Params: []operation.Param{
					{Name: "prompt", Kind: operation.KindString, Summary: "image generation prompt", Required: true, Position: 1, MinLength: 1, MaxLength: 4000},
					{Name: "negative_prompt", Kind: operation.KindString, Summary: "optional elements to avoid", MaxLength: 2000},
					{Name: "size", Kind: operation.KindString, Summary: "image dimensions WxH (e.g. 1024x1024)", MaxLength: 16},
					{Name: "aspect_ratio", Kind: operation.KindString, Summary: "aspect ratio (e.g. 1:1, 16:9, 9:16, 4:3)", MaxLength: 16},
					{Name: "quality", Kind: operation.KindEnum, Summary: "image quality tier", Default: json.RawMessage(`"standard"`), Enum: []operation.EnumValue{
						{Value: "draft"},
						{Value: "standard"},
						{Value: "high"},
					}},
					{Name: "style", Kind: operation.KindString, Summary: "optional visual style hint", MaxLength: 128},
					{Name: "background", Kind: operation.KindEnum, Summary: "background mode", Enum: []operation.EnumValue{
						{Value: "auto"},
						{Value: "opaque"},
						{Value: "transparent"},
					}},
					{Name: "count", Kind: operation.KindInteger, Summary: "number of image variants to generate (1..4)"},
					{Name: "seed", Kind: operation.KindInteger, Summary: "optional deterministic generation seed"},
					{Name: "route", Kind: operation.KindString, Summary: "optional model definition id override", MaxLength: 64},
					{Name: "session_id", Kind: operation.KindString, Summary: "optional target session id", MaxLength: 128},
					{Name: "reference_artifact_ids", Kind: operation.KindStrings, Summary: "optional reference image artifact ids"},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "artifact_id"},
						{Name: "mime"},
						{Name: "width"},
						{Name: "height"},
						{Name: "provider"},
						{Name: "model_definition_id"},
						{Name: "c2pa_status"},
						{Name: "cost_micros"},
					},
				},
			},
			{
				ID:             operationEdit,
				Summary:        "Edit or inpaint an existing image artifact",
				Description:    "Edits an existing owner image artifact with a text prompt and optional mask/reference images, linking lineage to the parent artifact.",
				Exposure:       operation.ExposureAgent,
				Risk:           operation.RiskChange,
				Commit:         operation.CommitExternal,
				ReachesNetwork: true,
				Sink:           false,
				Params: []operation.Param{
					{Name: "source_artifact_id", Kind: operation.KindString, Summary: "source image artifact id to edit", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "prompt", Kind: operation.KindString, Summary: "edit instruction prompt", Required: true, Position: 2, MinLength: 1, MaxLength: 4000},
					{Name: "mask_artifact_id", Kind: operation.KindString, Summary: "optional inpaint mask artifact id", MaxLength: 128},
					{Name: "negative_prompt", Kind: operation.KindString, Summary: "optional elements to avoid", MaxLength: 2000},
					{Name: "size", Kind: operation.KindString, Summary: "image dimensions WxH (e.g. 1024x1024)", MaxLength: 16},
					{Name: "quality", Kind: operation.KindEnum, Summary: "image quality tier", Default: json.RawMessage(`"standard"`), Enum: []operation.EnumValue{
						{Value: "draft"},
						{Value: "standard"},
						{Value: "high"},
					}},
					{Name: "background", Kind: operation.KindEnum, Summary: "background mode", Enum: []operation.EnumValue{
						{Value: "auto"},
						{Value: "opaque"},
						{Value: "transparent"},
					}},
					{Name: "count", Kind: operation.KindInteger, Summary: "number of variants to generate (1..4)"},
					{Name: "seed", Kind: operation.KindInteger, Summary: "optional deterministic seed"},
					{Name: "route", Kind: operation.KindString, Summary: "optional model definition id override", MaxLength: 64},
					{Name: "session_id", Kind: operation.KindString, Summary: "optional target session id", MaxLength: 128},
					{Name: "reference_artifact_ids", Kind: operation.KindStrings, Summary: "optional reference image artifact ids"},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "artifact_id"},
						{Name: "parent_artifact_id"},
						{Name: "mime"},
						{Name: "width"},
						{Name: "height"},
						{Name: "provider"},
						{Name: "model_definition_id"},
						{Name: "c2pa_status"},
						{Name: "cost_micros"},
					},
				},
			},
			{
				ID:          operationList,
				Summary:     "List generated image artifacts",
				Description: "Lists non-deleted generated images owned by the caller with optional session or parent artifact filtering and cursor pagination.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Sink:        false,
				Params: []operation.Param{
					{Name: "session_id", Kind: operation.KindString, Summary: "optional session filter", MaxLength: 128},
					{Name: "parent_artifact_id", Kind: operation.KindString, Summary: "optional parent artifact filter", MaxLength: 128},
					{Name: "cursor", Kind: operation.KindString, Summary: "pagination cursor", MaxLength: 256},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum items to return (1..50)"},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "artifact_id"},
						{Name: "operation"},
						{Name: "mime"},
						{Name: "width"},
						{Name: "height"},
						{Name: "model_definition_id"},
						{Name: "c2pa_status"},
						{Name: "parent_artifact_id"},
						{Name: "created_at"},
					},
				},
			},
			{
				ID:          operationShow,
				Summary:     "Show provenance and lineage for a generated image",
				Description: "Returns full provenance metadata, ancestor and child lineage, Ed25519 signature verification status, and image_ref.v1 metadata.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Sink:        false,
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "generated image id or artifact id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "artifact_id"},
						{Name: "operation"},
						{Name: "provider"},
						{Name: "protocol"},
						{Name: "model_definition_id"},
						{Name: "output_sha256"},
						{Name: "prompt_sha256"},
						{Name: "c2pa_status"},
						{Name: "signature_verified"},
						{Name: "cost_micros"},
						{Name: "created_at"},
					},
				},
			},
		},
	}
}
