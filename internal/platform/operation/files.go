package operation

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	artifactPrefix   = "artifact:"
	workspacePrefix  = "workspace:"
	maxArtifactIDLen = 128
	maxFileNameRunes = 255
)

type ArtifactOpener interface {
	Open(ctx context.Context, refID string) (io.ReadCloser, storage.ArtifactMetadata, error)
}

type FileDeps struct {
	Workspace string
	Artifacts ArtifactOpener
}

func (d *FileDeps) validate() error {
	if d == nil {
		return nil
	}
	if d.Workspace != "" && !filepath.IsAbs(d.Workspace) {
		return NewError(ErrorCodeInvalidArgument, "operation: the workspace must be an absolute path")
	}
	return nil
}

type fileIdentity struct {
	name      string
	mediaType string
	reference string
}

type openedFile struct {
	*os.File
	fileIdentity
	size int64
}

func (f *openedFile) Name() string { return f.name }

func (f *openedFile) MediaType() string { return f.mediaType }

func (f *openedFile) Reference() string { return f.reference }

func (f *openedFile) Size() int64 { return f.size }

type openedDir struct {
	root      *os.Root
	name      string
	reference string
}

func (d *openedDir) Root() *os.Root { return d.root }

func (d *openedDir) Name() string { return d.name }

func (d *openedDir) Reference() string { return d.reference }

func (d *openedDir) Close() error { return d.root.Close() }

type surfaceFiles struct {
	deps      *FileDeps
	ownerOnly bool
	hostPaths bool
	noFiles   bool
	sessionID string
}

func (r *Registry) filesFor(caller *Caller) FileAuthority {
	return &surfaceFiles{deps: r.files, ownerOnly: caller.Surface == SurfaceAgent, hostPaths: caller.Surface == SurfaceCLI, noFiles: caller.Surface == SurfaceChat, sessionID: caller.SessionID}
}

func (f *surfaceFiles) Open(ctx context.Context, source string) (File, error) {
	switch {
	case f.noFiles:
		return nil, NewError(ErrorCodePolicyDenied, "this surface cannot open files")
	case strings.Contains(source, "://"):
		return nil, NewError(ErrorCodeInputInvalid, "a URL is not a file source")
	case strings.HasPrefix(source, artifactPrefix):
		return f.artifact(ctx, strings.TrimPrefix(source, artifactPrefix))
	case strings.HasPrefix(source, workspacePrefix):
		return f.workspaceFile(strings.TrimPrefix(source, workspacePrefix))
	case f.hostPaths:
		return f.hostFile(source)
	}
	return f.workspaceFile(source)
}

func (f *surfaceFiles) hostFile(location string) (File, error) {
	file, err := workspace.OpenHost(location)
	switch {
	case fault.HasCode(err, workspace.ErrorCodeSymlink):
		return nil, wrapError(ErrorCodePolicyDenied, "the path is a symbolic link", err)
	case errors.Is(err, fs.ErrNotExist):
		return nil, wrapError(ErrorCodeSourceUnavailable, "the file does not exist", err)
	case err != nil:
		return nil, wrapError(ErrorCodeSourceUnavailable, "the file cannot be opened", err)
	}
	absolute, err := filepath.Abs(location)
	if err != nil {
		_ = file.Close()
		return nil, wrapError(ErrorCodeSourceUnavailable, "the file cannot be opened", err)
	}
	return regularFile(file, &fileIdentity{name: filepath.Base(absolute), reference: absolute})
}

func (f *surfaceFiles) workspaceFile(relative string) (File, error) {
	if f.deps == nil || f.deps.Workspace == "" {
		return nil, NewError(ErrorCodePolicyDenied, "operation: no workspace is configured for file sources")
	}
	file, err := workspace.OpenRead(f.deps.Workspace, relative)
	switch {
	case fault.HasCode(err, workspace.ErrorCodeOutside):
		return nil, wrapError(ErrorCodePolicyDenied, "the path is outside the workspace", err)
	case errors.Is(err, fs.ErrNotExist):
		return nil, wrapError(ErrorCodeSourceUnavailable, "the file does not exist", err)
	case err != nil:
		return nil, wrapError(ErrorCodeSourceUnavailable, "the file cannot be opened", err)
	}
	clean := path.Clean(filepath.ToSlash(relative))
	return regularFile(file, &fileIdentity{name: path.Base(clean), reference: workspacePrefix + clean})
}

func (f *surfaceFiles) artifact(ctx context.Context, id string) (File, error) {
	if f.deps == nil || f.deps.Artifacts == nil || id == "" || len(id) > maxArtifactIDLen {
		return nil, NewError(ErrorCodeSourceUnavailable, "the attachment is not available")
	}
	reader, meta, err := f.deps.Artifacts.Open(ctx, id)
	if err != nil {
		return nil, wrapError(ErrorCodeSourceUnavailable, "the attachment is not available", err)
	}
	if f.ownerOnly && (f.sessionID == "" || meta.SessionID != f.sessionID) {
		_ = reader.Close()
		return nil, NewError(ErrorCodeSourceUnavailable, "the attachment is not available")
	}
	file, ok := reader.(*os.File)
	if !ok {
		_ = reader.Close()
		return nil, NewError(ErrorCodeSourceUnavailable, "the attachment is not available")
	}
	return regularFile(file, &fileIdentity{name: meta.Filename, mediaType: storage.BaseMediaType(meta.MediaType), reference: artifactPrefix + id})
}

func (f *surfaceFiles) OpenDir(_ context.Context, source string) (Dir, error) {
	switch {
	case f.noFiles:
		return nil, NewError(ErrorCodePolicyDenied, "this surface cannot open directories")
	case strings.Contains(source, "://"):
		return nil, NewError(ErrorCodeInputInvalid, "a URL is not a directory source")
	case strings.HasPrefix(source, artifactPrefix):
		return nil, NewError(ErrorCodeSourceUnavailable, "an attachment is not a directory")
	case strings.HasPrefix(source, workspacePrefix):
		return f.workspaceDir(strings.TrimPrefix(source, workspacePrefix))
	case f.hostPaths:
		return f.hostDir(source)
	}
	return f.workspaceDir(source)
}

func (f *surfaceFiles) hostDir(location string) (Dir, error) {
	root, err := workspace.OpenHostDir(location)
	switch {
	case fault.HasCode(err, workspace.ErrorCodeSymlink):
		return nil, wrapError(ErrorCodePolicyDenied, "the path is a symbolic link", err)
	case errors.Is(err, fs.ErrNotExist):
		return nil, wrapError(ErrorCodeSourceUnavailable, "the directory does not exist", err)
	case err != nil:
		return nil, wrapError(ErrorCodeSourceUnavailable, "the directory cannot be opened", err)
	}
	absolute, err := filepath.Abs(location)
	if err != nil {
		_ = root.Close()
		return nil, wrapError(ErrorCodeSourceUnavailable, "the directory cannot be opened", err)
	}
	return &openedDir{root: root, name: clampName(filepath.Base(absolute)), reference: absolute}, nil
}

func (f *surfaceFiles) workspaceDir(relative string) (Dir, error) {
	if f.deps == nil || f.deps.Workspace == "" {
		return nil, NewError(ErrorCodePolicyDenied, "operation: no workspace is configured for directory sources")
	}
	root, err := workspace.OpenDir(f.deps.Workspace, relative)
	switch {
	case fault.HasCode(err, workspace.ErrorCodeOutside):
		return nil, wrapError(ErrorCodePolicyDenied, "the path is outside the workspace", err)
	case errors.Is(err, fs.ErrNotExist):
		return nil, wrapError(ErrorCodeSourceUnavailable, "the directory does not exist", err)
	case err != nil:
		return nil, wrapError(ErrorCodeSourceUnavailable, "the directory cannot be opened", err)
	}
	clean := path.Clean(filepath.ToSlash(relative))
	return &openedDir{root: root, name: clampName(path.Base(clean)), reference: workspacePrefix + clean}, nil
}

func clampName(name string) string {
	runes := []rune(name)
	if len(runes) > maxFileNameRunes {
		return string(runes[:maxFileNameRunes])
	}
	return name
}

func regularFile(file *os.File, identity *fileIdentity) (File, error) {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, NewError(ErrorCodeSourceUnavailable, "the source is not a regular file")
	}
	identity.name = clampName(identity.name)
	return &openedFile{File: file, fileIdentity: *identity, size: info.Size()}, nil
}
