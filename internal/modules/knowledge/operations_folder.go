package knowledge

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

type folderAddInput struct {
	Collection string `json:"collection"`
	Dir        string `json:"dir"`
	Interval   string `json:"interval"`
	MaxFiles   int    `json:"max_files"`
}

type folderListInput struct {
	Collection string `json:"collection"`
}

type folderSyncInput struct {
	Collection string `json:"collection"`
	FolderID   string `json:"folder_id"`
}

type folderRemoveInput struct {
	Collection string `json:"collection"`
	FolderID   string `json:"folder_id"`
}

func (o *Operations) decodeReady(call *operation.Call, dst any) error {
	if o.service == nil {
		return Errorf(ErrorCodeInvalidArgument, "the knowledge service is not available in this command")
	}
	return call.Decode(dst)
}

func parseFolderInterval(raw string) (int64, error) {
	if raw == "" || raw == "0" || raw == "0s" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, usage("interval must be a valid duration such as 15m or 0s")
	}
	if d == 0 {
		return 0, nil
	}
	if d < minFolderSyncInterval || d > maxFolderSyncInterval || d%time.Second != 0 {
		return 0, usage("interval must be 0 or between 5m and 24h in whole seconds")
	}
	return int64(d / time.Second), nil
}

func formatFolderInterval(seconds int64) string {
	if seconds <= 0 {
		return "manual"
	}
	return (time.Duration(seconds) * time.Second).String()
}

func (o *Operations) folderAdd(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in folderAddInput
	if err := o.decodeReady(call, &in); err != nil {
		return operation.Result{}, err
	}
	intervalSeconds, err := parseFolderInterval(in.Interval)
	if err != nil {
		return operation.Result{}, err
	}
	maxFiles := in.MaxFiles
	if maxFiles == 0 {
		maxFiles = defaultFolderMaxFiles
	}
	if maxFiles < 1 || maxFiles > maxFolderFiles {
		return operation.Result{}, usage(fmt.Sprintf("max_files must be between 1 and %d", maxFolderFiles))
	}

	var folder FolderRecord
	var applied bool
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		added, err := o.service.AddFolder(ctx, in.Collection, in.Dir, intervalSeconds, maxFiles)
		if err != nil {
			return operation.Result{}, err
		}
		folder, applied = added, true
		return linesResult(
			[]string{fmt.Sprintf("registered: %s collection=%s interval=%s max_files=%d", added.ID, added.Collection, formatFolderInterval(added.SyncIntervalSeconds), added.MaxFiles)},
			map[string]any{"folder_id": added.ID, "collection": added.Collection},
		)
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if !applied {
		return committed, nil
	}

	syncRes, syncErr := o.service.SyncFolder(ctx, &folder)
	if syncErr != nil {
		o.logger.WarnContext(ctx, "knowledge folder initial sync failed",
			"component", "knowledge", "operation", "folder_add", "folder_id", folder.ID, "collection", folder.Collection, "error", reasonCode(syncErr))
		return linesResult(
			[]string{
				fmt.Sprintf("registered: %s collection=%s interval=%s max_files=%d", folder.ID, folder.Collection, formatFolderInterval(folder.SyncIntervalSeconds), folder.MaxFiles),
				fmt.Sprintf("sync: failed (%s)", reasonCode(syncErr)),
			},
			map[string]any{
				"folder_id":  folder.ID,
				"collection": folder.Collection,
				"sync_error": reasonCode(syncErr),
			},
		)
	}
	o.logger.InfoContext(ctx, "knowledge folder registered and synced",
		"component", "knowledge", "operation", "folder_add", "folder_id", folder.ID, "collection", folder.Collection,
		"added", syncRes.Added, "replaced", syncRes.Replaced, "unchanged", syncRes.Unchanged, "removed", syncRes.Removed, "failed", syncRes.Failed)

	var embedded embeddedAs
	if syncRes.Changed() {
		embedded = o.embedAfterWrite(ctx, folder.Collection)
	}
	embLines := embeddingLines(folder.Collection, embedded)
	lines := make([]string, 0, 2+len(embLines))
	lines = append(lines,
		fmt.Sprintf("registered: %s collection=%s interval=%s max_files=%d", folder.ID, folder.Collection, formatFolderInterval(folder.SyncIntervalSeconds), folder.MaxFiles),
		folderSyncLine(&syncRes),
	)
	lines = append(lines, embLines...)
	data := map[string]any{
		"folder_id":  folder.ID,
		"collection": folder.Collection,
		"added":      syncRes.Added,
		"replaced":   syncRes.Replaced,
		"unchanged":  syncRes.Unchanged,
		"removed":    syncRes.Removed,
		"failed":     syncRes.Failed,
		"truncated":  syncRes.Truncated,
	}
	if embedded.state != embeddingNotApplied {
		data["embedding"] = embedded.state
		data["embedding_sent"] = embedded.sent
	}
	return linesResult(lines, data)
}

func folderSyncLine(res *FolderSyncResult) string {
	line := fmt.Sprintf("synced: %s added=%d replaced=%d unchanged=%d removed=%d failed=%d",
		res.FolderID, res.Added, res.Replaced, res.Unchanged, res.Removed, res.Failed)
	if res.Truncated {
		line += " (truncated at max_files)"
	}
	if res.LastError != "" {
		line += " last_error=" + res.LastError
	}
	return line
}

func (o *Operations) folderList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in folderListInput
	if err := o.decodeReady(call, &in); err != nil {
		return operation.Result{}, err
	}
	folders, err := o.service.ListFolders(ctx, in.Collection)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	type row struct {
		ID         string  `json:"id"`
		Collection string  `json:"collection"`
		RootPath   string  `json:"root_path"`
		Interval   string  `json:"interval"`
		MaxFiles   int     `json:"max_files"`
		LastSynced *string `json:"last_synced"`
		LastError  string  `json:"last_error"`
	}
	rows := make([]row, 0, len(folders))
	for i := range folders {
		f := &folders[i]
		rows = append(rows, row{
			ID:         f.ID,
			Collection: f.Collection,
			RootPath:   f.RootPath,
			Interval:   formatFolderInterval(f.SyncIntervalSeconds),
			MaxFiles:   f.MaxFiles,
			LastSynced: formatOptionalRFC3339(f.LastSyncedAt),
			LastError:  f.LastError,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

var refusalsBeforeFolderSync = []ErrorCode{
	ErrorCodeCollectionInvalid, ErrorCodeFolderNotFound, ErrorCodeInvalidArgument,
}

func refusedBeforeFolderSync(err error) error {
	code, coded := fault.CodeOf[ErrorCode](err)
	if coded && slices.Contains(refusalsBeforeFolderSync, code) {
		return operation.NotPerformed(code, operation.RenderedOnce[ErrorCode](err))
	}
	return moduleFailure(err)
}

func (o *Operations) folderSync(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in folderSyncInput
	if err := o.decodeReady(call, &in); err != nil {
		return operation.Result{}, refusedBeforeFolderSync(err)
	}
	var folders []FolderRecord
	if in.FolderID != "" {
		folder, err := o.service.Folder(ctx, in.Collection, in.FolderID)
		if err != nil {
			return operation.Result{}, refusedBeforeFolderSync(err)
		}
		folders = []FolderRecord{folder}
	} else {
		listed, err := o.service.ListFolders(ctx, in.Collection)
		if err != nil {
			return operation.Result{}, refusedBeforeFolderSync(err)
		}
		if len(listed) == 0 {
			return operation.Result{}, refusedBeforeFolderSync(Errorf(ErrorCodeFolderNotFound, "collection has no registered folders"))
		}
		folders = listed
	}

	type syncRow struct {
		FolderID  string `json:"folder_id"`
		Added     int    `json:"added"`
		Replaced  int    `json:"replaced"`
		Unchanged int    `json:"unchanged"`
		Removed   int    `json:"removed"`
		Failed    int    `json:"failed"`
		Truncated bool   `json:"truncated"`
		LastError string `json:"last_error,omitempty"`
	}
	rows := make([]syncRow, 0, len(folders))
	lines := make([]string, 0, len(folders)+1)
	anyChanged := false
	for i := range folders {
		res, err := o.service.SyncFolder(ctx, &folders[i])
		if err != nil {
			if ctx.Err() != nil {
				return operation.Result{}, moduleFailure(err)
			}
			code := reasonCode(err)
			o.logger.WarnContext(ctx, "knowledge folder sync failed",
				"component", "knowledge", "operation", "folder_sync", "folder_id", folders[i].ID, "collection", in.Collection, "error", code)
			rows = append(rows, syncRow{FolderID: folders[i].ID, Failed: res.Failed, LastError: code})
			lines = append(lines, fmt.Sprintf("failed: %s (%s)", folders[i].ID, code))
			continue
		}
		o.logger.InfoContext(ctx, "knowledge folder synced",
			"component", "knowledge", "operation", "folder_sync", "folder_id", folders[i].ID, "collection", in.Collection,
			"added", res.Added, "replaced", res.Replaced, "unchanged", res.Unchanged, "removed", res.Removed, "failed", res.Failed)
		if res.Changed() {
			anyChanged = true
		}
		rows = append(rows, syncRow(res))
		lines = append(lines, folderSyncLine(&res))
	}

	var embedded embeddedAs
	if anyChanged {
		embedded = o.embedAfterWrite(ctx, in.Collection)
	}
	lines = append(lines, embeddingLines(in.Collection, embedded)...)
	data := map[string]any{"folders": rows}
	if embedded.state != embeddingNotApplied {
		data["embedding"] = embedded.state
		data["embedding_sent"] = embedded.sent
	}
	return linesResult(lines, data)
}

func folderRemovalDigest(preview *FolderRemovePreview) string {
	return digestOf(
		preview.Folder.ID,
		preview.Folder.Collection,
		preview.Folder.RootPath,
		strconv.Itoa(preview.Sources),
		strconv.Itoa(preview.Chunks),
	)
}

func (o *Operations) previewFolderRemove(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in folderRemoveInput
	if err := o.decodeReady(call, &in); err != nil {
		return operation.Preview{}, err
	}
	preview, err := o.service.PreviewRemoveFolder(ctx, in.Collection, in.FolderID)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	return operation.Preview{
		Lines: []string{
			fmt.Sprintf("would remove folder %s (%s) and %d source(s) (%d chunks) from collection %s",
				preview.Folder.ID, preview.Folder.RootPath, preview.Sources, preview.Chunks, preview.Folder.Collection),
			"this cannot be undone",
		},
		Digest: folderRemovalDigest(&preview),
	}, nil
}

func (o *Operations) folderRemove(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in folderRemoveInput
	if err := o.decodeReady(call, &in); err != nil {
		return operation.Result{}, err
	}
	var outcome FolderRemoveOutcome
	var applied bool
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		if call.PreviewDigest != "" {
			preview, err := o.service.PreviewRemoveFolder(ctx, in.Collection, in.FolderID)
			if err != nil {
				return operation.Result{}, err
			}
			if folderRemovalDigest(&preview) != call.PreviewDigest {
				return operation.Result{}, staleSet("the folder changed after the preview")
			}
		}
		removed, err := o.service.RemoveFolder(ctx, in.Collection, in.FolderID)
		if err != nil {
			return operation.Result{}, err
		}
		outcome, applied = removed, true
		return folderRemovedResult(&outcome, walUnchecked)
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if !applied {
		return committed, nil
	}
	o.logger.InfoContext(ctx, "knowledge folder removed",
		"component", "knowledge", "operation", "folder_remove", "folder_id", outcome.FolderID, "collection", in.Collection,
		"sources", outcome.Sources, "chunks", outcome.Chunks)
	return folderRemovedResult(&outcome, o.truncateWAL(ctx))
}

func folderRemovedResult(outcome *FolderRemoveOutcome, wal walState) (operation.Result, error) {
	lines := make([]string, 0, len(removalNotes)+2)
	lines = append(lines, fmt.Sprintf("removed folder %s: %d source(s), %d chunks", outcome.FolderID, outcome.Sources, outcome.Chunks))
	lines = append(lines, walLines(wal)...)
	lines = append(lines, removalNotes...)
	return linesResult(lines, walData(wal, map[string]any{
		"folder_id": outcome.FolderID,
		"sources":   outcome.Sources,
		"chunks":    outcome.Chunks,
	}))
}
