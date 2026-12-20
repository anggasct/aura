//go:build linux

package filesystem

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/vision"
	"github.com/anggasct/aura/internal/platform/workspace"
	"golang.org/x/sys/unix"
)

type inspectImageArguments struct {
	Folder     string `json:"folder,omitempty"`
	Path       string `json:"path"`
	ArtifactID string `json:"artifact_id"`
	Detail     string `json:"detail"`
}

type inspectImageResult struct {
	Source              string          `json:"source"`
	Path                string          `json:"path,omitempty"`
	RequestedArtifactID string          `json:"requested_artifact_id,omitempty"`
	ArtifactID          string          `json:"artifact_id"`
	MIME                string          `json:"mime"`
	Width               int             `json:"width"`
	Height              int             `json:"height"`
	EncodedBytes        int64           `json:"encoded_bytes"`
	SourceDigest        string          `json:"source_digest"`
	DerivedDigest       string          `json:"derived_digest"`
	Detail              string          `json:"detail"`
	Attached            bool            `json:"attached"`
	ImageRef            json.RawMessage `json:"image_ref"`
}

func inspectImage(ctx context.Context, request *toolbroker.ToolRequest, options *Options, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var args inspectImageArguments
	if err := decodeArguments(request, &args); err != nil {
		return toolbroker.ToolResult{}, err
	}
	if (args.Path != "") == (args.ArtifactID != "") {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, `exactly one of "path" or "artifact_id" is required`)
	}
	var unconfined bool
	if args.Path != "" {
		resolvedOpts, resolvedPath, useUnconfined, rErr := resolveRequestWorkspace(ctx, options, request, args.Folder, args.Path, false)
		if rErr != nil {
			return toolbroker.ToolResult{}, rErr
		}
		options = resolvedOpts
		args.Path = resolvedPath
		unconfined = useUnconfined
		if !unconfined {
			if err := validateRelativePath(args.Path); err != nil {
				return toolbroker.ToolResult{}, err
			}
		}
	}
	if args.ArtifactID != "" && !isValidArtifactID(args.ArtifactID) {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, `argument "artifact_id" is invalid`)
	}
	detail := cmp.Or(args.Detail, "auto")
	if !vision.ValidDetail(detail) {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, `argument "detail" must be auto, low, or high`)
	}
	if options == nil || options.Vision == nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed("vision_disabled", toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "vision inspection is disabled"))
	}
	if !request.VisionSupported {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(model.ErrorCodeCapabilityUnsupported), toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "active model does not support vision input"))
	}
	sessionID := strings.TrimSpace(request.SessionID)
	if sessionID == "" {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "session id is required to inspect an image")
	}
	turnID := cmp.Or(strings.TrimSpace(request.TurnID), strings.TrimSpace(request.RequestID), "turn")
	if args.Path != "" {
		if unconfined {
			return inspectImageUnconfined(ctx, options, &args, sessionID, turnID, detail)
		}
		return inspectWorkspaceImage(ctx, options, &args, sessionID, turnID, detail)
	}
	return inspectArtifactImage(ctx, options, &args, sessionID, turnID, detail)
}

func inspectWorkspaceImage(ctx context.Context, options *Options, args *inspectImageArguments, sessionID, turnID, detail string) (toolbroker.ToolResult, error) {
	if err := validateRelativePath(args.Path); err != nil {
		return toolbroker.ToolResult{}, err
	}
	file, err := workspace.OpenRead(options.Workspace, args.Path)
	if err != nil {
		if errors.Is(err, unix.ENOENT) {
			return toolbroker.ToolResult{}, notPerformed(ErrorCodeFileNotFound, toolbroker.Errorf(toolbroker.ResultExecutionFailed, "file %q does not exist", args.Path))
		}
		code, mapped := classifyPathFailure("inspect", args.Path, err)
		return toolbroker.ToolResult{}, notPerformed(code, mapped)
	}
	defer func() { _ = file.Close() }()

	var st unix.Stat_t
	if statErr := unix.Fstat(int(file.Fd()), &st); statErr != nil {
		return toolbroker.ToolResult{}, fmt.Errorf("filesystem: stat file: %w", statErr)
	}
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeIsDirectory, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "destination %q is a directory, not a regular file", args.Path))
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return toolbroker.ToolResult{}, notPerformed(ErrorCodeNotRegularFile, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "only regular files may be inspected"))
	}
	if maxBytes := options.Vision.MaxEncodedBytes(); maxBytes > 0 && st.Size > maxBytes {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(vision.ErrorCodeVisionLimitExceeded), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "image exceeds the configured encoded byte limit"))
	}

	hasher := sha256.New()
	part, err := options.Vision.Ingest(ctx, &vision.IngestRequest{
		Content:      io.TeeReader(file, hasher),
		DeclaredMIME: "",
		Filename:     filepath.Base(args.Path),
		SessionID:    sessionID,
		Provenance: vision.Provenance{
			Source:     "tool:inspect_image",
			ExternalID: args.Path,
			SessionID:  sessionID,
			TurnID:     turnID,
		},
	})
	if err != nil {
		return toolbroker.ToolResult{}, mapVisionError(err)
	}
	res, err := buildInspectImageResult("workspace", args.Path, "", detail, &part)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	if options.TaintTracker != nil {
		applyReadFileTaint(ctx, options.TaintTracker, args.Path, hex.EncodeToString(hasher.Sum(nil)), &st, &res)
	}
	return res, nil
}

func inspectArtifactImage(ctx context.Context, options *Options, args *inspectImageArguments, sessionID, turnID, detail string) (toolbroker.ToolResult, error) {
	if options.Artifacts == nil {
		return toolbroker.ToolResult{}, toolbroker.NotPerformed(string(vision.ErrorCodeVisionArtifactUnavailable), toolbroker.Errorf(toolbroker.ResultCapabilityUnavailable, "session artifact inspection is unavailable"))
	}
	stream, filename, err := options.Artifacts.OpenForSession(ctx, sessionID, args.ArtifactID)
	if err != nil {
		return toolbroker.ToolResult{}, mapArtifactOpenError(err)
	}
	defer func() { _ = stream.Close() }()

	baseName := args.ArtifactID
	if trimmed := strings.TrimSpace(filename); trimmed != "" {
		baseName = filepath.Base(trimmed)
	}
	part, err := options.Vision.Ingest(ctx, &vision.IngestRequest{
		Content:      stream,
		DeclaredMIME: "",
		Filename:     baseName,
		SessionID:    sessionID,
		Provenance: vision.Provenance{
			Source:     "tool:inspect_image",
			ExternalID: args.ArtifactID,
			SessionID:  sessionID,
			TurnID:     turnID,
		},
	})
	if err != nil {
		return toolbroker.ToolResult{}, mapVisionError(err)
	}
	return buildInspectImageResult("artifact", "", args.ArtifactID, detail, &part)
}

func buildInspectImageResult(source, relPath, requestedArtifactID, detail string, part *vision.ImagePart) (toolbroker.ToolResult, error) {
	envelope, err := vision.MarshalPart(part)
	if err != nil {
		return toolbroker.ToolResult{}, mapVisionError(err)
	}
	out := inspectImageResult{
		Source:              source,
		Path:                relPath,
		RequestedArtifactID: requestedArtifactID,
		ArtifactID:          part.ArtifactID,
		MIME:                part.MIME,
		Width:               part.Width,
		Height:              part.Height,
		EncodedBytes:        part.EncodedBytes,
		SourceDigest:        part.SourceDigest,
		DerivedDigest:       part.DerivedDigest,
		Detail:              detail,
		Attached:            true,
		ImageRef:            json.RawMessage(envelope),
	}
	res, err := encodeResult(out)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	res.Untrusted = true
	res.ImageRefs = []json.RawMessage{json.RawMessage(envelope)}
	return res, nil
}

func mapArtifactOpenError(err error) error {
	if _, ok := fault.CodeOf[vision.ErrorCode](err); ok {
		return mapVisionError(err)
	}
	return toolbroker.NotPerformed(string(vision.ErrorCodeVisionArtifactUnavailable), toolbroker.Errorf(toolbroker.ResultExecutionFailed, "artifact is not available in this session"))
}

func mapVisionError(err error) error {
	var coded *fault.Error[vision.ErrorCode]
	if !errors.As(err, &coded) {
		return toolbroker.Errorf(toolbroker.ResultExecutionFailed, "image inspection failed")
	}
	detail := cmp.Or(strings.TrimSpace(coded.Detail), "image inspection failed")
	switch coded.Code {
	case vision.ErrorCodeVisionInvalid, vision.ErrorCodeVisionFormatUnsupported, vision.ErrorCodeInvalidArgument:
		return toolbroker.NotPerformed(string(coded.Code), toolbroker.Errorf(toolbroker.ResultInvalidArgument, "%s", detail))
	case vision.ErrorCodeVisionLimitExceeded, vision.ErrorCodeVisionBudgetExceeded, vision.ErrorCodeArtifactQuotaExceeded:
		return toolbroker.NotPerformed(string(coded.Code), toolbroker.Errorf(toolbroker.ResultPolicyDenied, "%s", detail))
	case vision.ErrorCodeVisionDecodeFailed, vision.ErrorCodeVisionArtifactUnavailable:
		return toolbroker.NotPerformed(string(coded.Code), toolbroker.Errorf(toolbroker.ResultExecutionFailed, "%s", detail))
	default:
		return toolbroker.NotPerformed(string(coded.Code), toolbroker.Errorf(toolbroker.ResultExecutionFailed, "%s", detail))
	}
}
