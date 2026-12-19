package workspace

type ErrorCode string

const (
	ErrorCodeOutside            ErrorCode = "workspace_outside"
	ErrorCodeUnsupported        ErrorCode = "workspace_unsupported"
	ErrorCodeSymlink            ErrorCode = "workspace_symlink"
	ErrorCodeInvalidArgument    ErrorCode = "workspace_invalid_argument"
	ErrorCodeCheckpointDisabled ErrorCode = "workspace_checkpoint_disabled"
	ErrorCodeCheckpointNotFound ErrorCode = "workspace_checkpoint_not_found"
	ErrorCodeCheckpointCorrupt  ErrorCode = "workspace_checkpoint_corrupt"
	ErrorCodeTargetRepoDirty    ErrorCode = "workspace_target_repo_dirty"
	ErrorCodeChildWorktreeDirty ErrorCode = "workspace_child_worktree_dirty"
	ErrorCodeHarvestConflict    ErrorCode = "workspace_harvest_conflict"
	ErrorCodeHarvestFailed      ErrorCode = "workspace_harvest_failed"
)
