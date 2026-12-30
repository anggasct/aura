package knowledge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	defaultFolderMaxFiles    = 500
	maxFolderFiles           = 5000
	minFolderSyncInterval    = 5 * time.Minute
	maxFolderSyncInterval    = 24 * time.Hour
	maxWalkDepth             = 16
	maxWalkEntries           = 50000
	defaultSyncPollInterval  = time.Minute
	defaultSyncFolderTimeout = 5 * time.Minute
)

type FolderSyncResult struct {
	FolderID  string
	Added     int
	Replaced  int
	Unchanged int
	Removed   int
	Failed    int
	Truncated bool
	LastError string
}

func (r *FolderSyncResult) Changed() bool {
	return r != nil && (r.Added > 0 || r.Replaced > 0 || r.Removed > 0)
}

func ValidateFolderPath(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", Errorf(ErrorCodeFolderInvalid, "folder path must not be empty")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", Errorf(ErrorCodeFolderInvalid, "folder path is not valid")
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return "", Errorf(ErrorCodeFolderInvalid, "folder path must be an accessible directory")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", Errorf(ErrorCodeFolderInvalid, "folder path must be a non-symlink directory")
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", Errorf(ErrorCodeFolderInvalid, "folder path could not be resolved")
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return "", Errorf(ErrorCodeFolderInvalid, "folder path is not openable")
	}
	_ = root.Close()
	return canonical, nil
}

func (s *Service) AddFolder(ctx context.Context, collection, dir string, intervalSeconds int64, maxFiles int) (FolderRecord, error) {
	if err := requireCollection(collection); err != nil {
		return FolderRecord{}, err
	}
	if intervalSeconds != 0 {
		d := time.Duration(intervalSeconds) * time.Second
		if d < minFolderSyncInterval || d > maxFolderSyncInterval {
			return FolderRecord{}, Errorf(ErrorCodeInvalidArgument, "sync interval must be 0 or between 5m and 24h")
		}
	}
	if maxFiles < 1 || maxFiles > maxFolderFiles {
		return FolderRecord{}, Errorf(ErrorCodeInvalidArgument, "max files must be between 1 and %d", maxFolderFiles)
	}
	canonical, err := ValidateFolderPath(dir)
	if err != nil {
		return FolderRecord{}, err
	}
	now := s.now().UTC()
	record, err := s.store.AddFolder(ctx, &FolderWrite{
		Collection:          collection,
		RootPath:            canonical,
		SyncIntervalSeconds: intervalSeconds,
		MaxFiles:            maxFiles,
		CreatedAt:           now,
	})
	if err != nil {
		return FolderRecord{}, err
	}
	if err := s.actions.RecordOwnerAction(ctx, &OwnerAction{
		Action:     ActionFolderAdd,
		Collection: collection,
		SourceID:   record.ID,
		Kind:       SourceKindFile,
		Outcome:    StatusAdded,
		At:         now,
	}); err != nil {
		return FolderRecord{}, fmt.Errorf("record owner action: %w", err)
	}
	return record, nil
}

func (s *Service) ListFolders(ctx context.Context, collection string) ([]FolderRecord, error) {
	if collection != "" {
		if err := requireCollection(collection); err != nil {
			return nil, err
		}
	}
	return s.store.ListFolders(ctx, collection)
}

func (s *Service) Folder(ctx context.Context, collection, folderID string) (FolderRecord, error) {
	if err := requireCollection(collection); err != nil {
		return FolderRecord{}, err
	}
	if folderID == "" {
		return FolderRecord{}, Errorf(ErrorCodeInvalidArgument, "folder id must not be empty")
	}
	folder, found, err := s.store.GetFolder(ctx, collection, folderID)
	if err != nil {
		return FolderRecord{}, err
	}
	if !found {
		return FolderRecord{}, Errorf(ErrorCodeFolderNotFound, "knowledge folder does not exist")
	}
	return folder, nil
}

func (s *Service) DueFolders(ctx context.Context) ([]FolderRecord, error) {
	return s.store.ListDueFolders(ctx, s.now().UTC())
}

func (s *Service) PreviewRemoveFolder(ctx context.Context, collection, folderID string) (FolderRemovePreview, error) {
	if err := requireCollection(collection); err != nil {
		return FolderRemovePreview{}, err
	}
	if folderID == "" {
		return FolderRemovePreview{}, Errorf(ErrorCodeInvalidArgument, "folder id must not be empty")
	}
	return s.store.PreviewRemoveFolder(ctx, collection, folderID)
}

func (s *Service) RemoveFolder(ctx context.Context, collection, folderID string) (FolderRemoveOutcome, error) {
	if err := requireCollection(collection); err != nil {
		return FolderRemoveOutcome{}, err
	}
	if folderID == "" {
		return FolderRemoveOutcome{}, Errorf(ErrorCodeInvalidArgument, "folder id must not be empty")
	}
	outcome, err := s.store.DeleteFolder(ctx, collection, folderID)
	if err != nil {
		return FolderRemoveOutcome{}, err
	}
	if err := s.actions.RecordOwnerAction(ctx, &OwnerAction{
		Action:     ActionFolderRemove,
		Collection: collection,
		SourceID:   outcome.FolderID,
		Kind:       SourceKindFile,
		Outcome:    "removed",
		Chunks:     outcome.Chunks,
		At:         s.now().UTC(),
	}); err != nil {
		return FolderRemoveOutcome{}, fmt.Errorf("record owner action: %w", err)
	}
	return outcome, nil
}

// syncingFolders counts the folders being read now, by any service.
var syncingFolders atomic.Int32

// Syncing reports whether a folder is being read now.
func Syncing() bool { return syncingFolders.Load() > 0 }

func (s *Service) SyncFolder(ctx context.Context, folder *FolderRecord) (FolderSyncResult, error) {
	syncingFolders.Add(1)
	defer syncingFolders.Add(-1)
	if folder == nil {
		return FolderSyncResult{}, Errorf(ErrorCodeInvalidArgument, "folder must not be nil")
	}
	result := FolderSyncResult{FolderID: folder.ID}
	info, err := os.Lstat(folder.RootPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		errCode := string(ErrorCodeFolderInvalid)
		_ = s.store.RecordFolderSync(ctx, folder.ID, s.now().UTC(), errCode)
		return result, Errorf(ErrorCodeFolderInvalid, "folder root is not an accessible non-symlink directory")
	}
	root, err := os.OpenRoot(folder.RootPath)
	if err != nil {
		errCode := string(ErrorCodeFolderInvalid)
		_ = s.store.RecordFolderSync(ctx, folder.ID, s.now().UTC(), errCode)
		return result, Errorf(ErrorCodeFolderInvalid, "folder root could not be opened")
	}
	defer func() { _ = root.Close() }()

	state := &folderWalkState{
		service:  s,
		folder:   folder,
		root:     root,
		maxFiles: folder.MaxFiles,
		seenURIs: make(map[string]bool),
		result:   &result,
	}
	if state.maxFiles <= 0 || state.maxFiles > maxFolderFiles {
		state.maxFiles = defaultFolderMaxFiles
	}
	if err := state.walkDir(ctx, ".", 0); err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		errCode := reasonCode(err)
		result.LastError = errCode
		_ = s.store.RecordFolderSync(ctx, folder.ID, s.now().UTC(), errCode)
		return result, err
	}
	if state.folderDeleted {
		return result, nil
	}

	_, stillExists, err := s.store.GetFolder(ctx, folder.Collection, folder.ID)
	if err != nil {
		return result, err
	}
	if !stillExists {
		return result, nil
	}

	if err := s.pruneMissingFolderSources(ctx, folder, root, state.seenURIs, result.Truncated || state.walkIncomplete, &result); err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if result.LastError == "" {
			result.LastError = reasonCode(err)
		}
	}
	if err := s.store.RecordFolderSync(ctx, folder.ID, s.now().UTC(), result.LastError); err != nil {
		return result, err
	}
	return result, nil
}

type folderWalkState struct {
	service        *Service
	folder         *FolderRecord
	root           *os.Root
	maxFiles       int
	seenEntries    int
	supportedSeen  int
	seenURIs       map[string]bool
	result         *FolderSyncResult
	folderDeleted  bool
	walkIncomplete bool
}

func (w *folderWalkState) walkDir(ctx context.Context, relDir string, depth int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if w.folderDeleted || w.result.Truncated {
		return nil
	}
	dirFile, err := w.root.Open(relDir)
	if err != nil {
		if relDir == "." {
			return Errorf(ErrorCodeFolderInvalid, "folder root could not be read")
		}
		w.walkIncomplete = true
		w.recordFileError(ErrorCodeFetchFailed)
		return nil
	}
	entries, err := dirFile.ReadDir(-1)
	_ = dirFile.Close()
	if err != nil {
		if relDir == "." {
			return Errorf(ErrorCodeFolderInvalid, "folder root could not be read")
		}
		w.walkIncomplete = true
		w.recordFileError(ErrorCodeFetchFailed)
		return nil
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int {
		return cmp.Compare(a.Name(), b.Name())
	})
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if w.folderDeleted || w.result.Truncated {
			return nil
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		w.seenEntries++
		if w.seenEntries > maxWalkEntries {
			w.result.Truncated = true
			return nil
		}
		mode := entry.Type()
		if mode&fs.ModeSymlink != 0 {
			continue
		}
		relPath := name
		if relDir != "." {
			relPath = relDir + "/" + name
		}
		if mode.IsDir() {
			if depth < maxWalkDepth {
				if err := w.walkDir(ctx, relPath, depth+1); err != nil {
					return err
				}
			}
			continue
		}
		if !mode.IsRegular() {
			continue
		}
		if _, supported := fileFormat(name); !supported {
			continue
		}
		if w.supportedSeen >= w.maxFiles {
			w.result.Truncated = true
			return nil
		}
		w.supportedSeen++
		if err := w.syncFile(ctx, relPath); err != nil {
			return err
		}
	}
	return nil
}

func (w *folderWalkState) recordFileError(code ErrorCode) {
	w.result.Failed++
	if w.result.LastError == "" {
		w.result.LastError = string(code)
	}
}

func (w *folderWalkState) syncFile(ctx context.Context, relPath string) error {
	uri := filepath.Join(w.folder.RootPath, filepath.FromSlash(relPath))
	w.seenURIs[uri] = true

	info, err := w.root.Lstat(relPath)
	if err != nil {
		w.recordFileError(ErrorCodeFetchFailed)
		return nil
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil
	}
	if info.Size() > MaxSourceBytes {
		w.recordFileError(ErrorCodeSourceTooLarge)
		w.recordSkippedSource(ctx, uri, relPath, SourceStateSkipped, "file exceeds maximum size limit")
		return nil
	}
	file, err := w.root.Open(relPath)
	if err != nil {
		w.recordFileError(ErrorCodeFetchFailed)
		w.recordSkippedSource(ctx, uri, relPath, SourceStateError, "file could not be opened")
		return nil
	}
	defer func() { _ = file.Close() }()

	prepared, err := w.service.PrepareStream(ctx, w.folder.Collection, &Stream{
		URI:    uri,
		Name:   path.Base(relPath),
		Label:  relPath,
		Size:   info.Size(),
		Reader: file,
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		w.result.Failed++
		code := reasonCode(err)
		if w.result.LastError == "" {
			w.result.LastError = code
		}
		state := SourceStateError
		if fault.HasCode(err, ErrorCodeSourceUnsupported) || fault.HasCode(err, ErrorCodeSecretInvalid) || fault.HasCode(err, ErrorCodeSourceTooLarge) || fault.HasCode(err, ErrorCodeSourceNotUTF8) || fault.HasCode(err, ErrorCodeSourceNotRegular) {
			state = SourceStateSkipped
		}
		w.recordSkippedSource(ctx, uri, relPath, state, code)
		return nil
	}
	prepared.folderID = w.folder.ID

	written, err := w.service.Write(ctx, ActionFolderSync, prepared)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if fault.HasCode(err, ErrorCodeFolderNotFound) {
			w.folderDeleted = true
			return nil
		}
		w.result.Failed++
		if w.result.LastError == "" {
			w.result.LastError = reasonCode(err)
		}
		return nil
	}
	switch written.Status {
	case StatusAdded:
		w.result.Added++
	case StatusReplaced:
		w.result.Replaced++
	default:
		w.result.Unchanged++
	}
	return nil
}

func (s *Service) pruneMissingFolderSources(ctx context.Context, folder *FolderRecord, root *os.Root, seen map[string]bool, truncated bool, result *FolderSyncResult) error {
	stored, err := s.store.ListFolderSources(ctx, folder.ID)
	if err != nil {
		return err
	}
	for i := range stored {
		if err := ctx.Err(); err != nil {
			return err
		}
		src := &stored[i]
		if seen[src.URI] {
			continue
		}
		if truncated {
			rel, err := filepath.Rel(folder.RootPath, src.URI)
			if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
				continue
			}
			_, statErr := root.Lstat(filepath.ToSlash(rel))
			if !errors.Is(statErr, fs.ErrNotExist) {
				continue
			}
		}
		outcome, deleted, err := s.store.DeleteFolderSource(ctx, folder.Collection, folder.ID, src.URI)
		if err != nil {
			return err
		}
		if deleted {
			result.Removed++
			_ = s.actions.RecordOwnerAction(ctx, &OwnerAction{
				Action:     ActionFolderSync,
				Collection: folder.Collection,
				SourceID:   outcome.SourceID,
				Kind:       SourceKindFile,
				Outcome:    "removed",
				Chunks:     outcome.Chunks,
				At:         s.now().UTC(),
			})
		}
	}
	return nil
}

type FolderSyncerDeps struct {
	Service       *Service
	Logger        *slog.Logger
	PollInterval  time.Duration
	FolderTimeout time.Duration
}

type FolderSyncer struct {
	service       *Service
	logger        *slog.Logger
	pollInterval  time.Duration
	folderTimeout time.Duration
}

func NewFolderSyncer(deps *FolderSyncerDeps) (*FolderSyncer, error) {
	if deps == nil || deps.Service == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "folder syncer requires a knowledge service")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	pollInterval := deps.PollInterval
	if pollInterval <= 0 {
		pollInterval = defaultSyncPollInterval
	}
	folderTimeout := deps.FolderTimeout
	if folderTimeout <= 0 {
		folderTimeout = defaultSyncFolderTimeout
	}
	return &FolderSyncer{
		service:       deps.Service,
		logger:        logger,
		pollInterval:  pollInterval,
		folderTimeout: folderTimeout,
	}, nil
}

func (f *FolderSyncer) Run(ctx context.Context) {
	ticker := time.NewTicker(f.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			f.SyncDue(ctx)
		}
	}
}

func (f *FolderSyncer) SyncDue(ctx context.Context) {
	folders, err := f.service.DueFolders(ctx)
	if err != nil {
		if ctx.Err() == nil {
			f.logger.WarnContext(ctx, "knowledge due folders query failed",
				"component", "knowledge", "error", reasonCode(err))
		}
		return
	}
	for i := range folders {
		if ctx.Err() != nil {
			return
		}
		folder := &folders[i]
		folderCtx, cancel := context.WithTimeout(ctx, f.folderTimeout)
		res, syncErr := f.service.SyncFolder(folderCtx, folder)
		if syncErr != nil {
			if ctx.Err() != nil {
				cancel()
				return
			}
			f.logger.WarnContext(folderCtx, "knowledge folder sync failed",
				"component", "knowledge", "folder_id", folder.ID, "collection", folder.Collection, "error", reasonCode(syncErr))
			cancel()
			continue
		}
		f.logger.InfoContext(folderCtx, "knowledge folder synced",
			"component", "knowledge", "folder_id", folder.ID, "collection", folder.Collection,
			"added", res.Added, "replaced", res.Replaced, "unchanged", res.Unchanged, "removed", res.Removed, "failed", res.Failed)
		if res.Changed() {
			if _, embErr := f.service.EmbedAfterWrite(folderCtx, folder.Collection); embErr != nil && ctx.Err() == nil {
				f.logger.WarnContext(folderCtx, "knowledge folder embedding failed",
					"component", "knowledge", "folder_id", folder.ID, "collection", folder.Collection, "error", reasonCode(embErr))
			}
		}
		cancel()
	}
}
