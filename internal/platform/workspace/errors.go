package workspace

type ErrorCode string

const (
	ErrorCodeOutside                           ErrorCode = "workspace_outside"
	ErrorCodeUnsupported                       ErrorCode = "workspace_unsupported"
	ErrorCodeSymlink                           ErrorCode = "workspace_symlink"
	ErrorCodeInvalidArgument                   ErrorCode = "workspace_invalid_argument"
	ErrorCodeCheckpointDisabled                ErrorCode = "workspace_checkpoint_disabled"
	ErrorCodeCheckpointNotFound                ErrorCode = "workspace_checkpoint_not_found"
	ErrorCodeCheckpointCorrupt                 ErrorCode = "workspace_checkpoint_corrupt"
	ErrorCodeTargetRepoDirty                   ErrorCode = "workspace_target_repo_dirty"
	ErrorCodeChildWorktreeDirty                ErrorCode = "workspace_child_worktree_dirty"
	ErrorCodeHarvestConflict                   ErrorCode = "workspace_harvest_conflict"
	ErrorCodeHarvestFailed                     ErrorCode = "workspace_harvest_failed"
	ErrorCodeProjectNotFound                   ErrorCode = "project_not_found"
	ErrorCodeProjectArchived                   ErrorCode = "project_archived"
	ErrorCodeProjectSlugConflict               ErrorCode = "project_slug_conflict"
	ErrorCodeProjectLimitExceeded              ErrorCode = "project_limit_exceeded"
	ErrorCodeProjectInstructionsSecretRejected ErrorCode = "project_instructions_secret_rejected"
	ErrorCodeProjectFolderNotFound             ErrorCode = "project_folder_not_found"
	ErrorCodeProjectFolderAliasConflict        ErrorCode = "project_folder_alias_conflict"
	ErrorCodeProjectFolderDuplicate            ErrorCode = "project_folder_duplicate"
	ErrorCodeProjectFolderLimitExceeded        ErrorCode = "project_folder_limit_exceeded"
	ErrorCodeProjectFolderHostMismatch         ErrorCode = "project_folder_host_mismatch"
	ErrorCodeProjectFolderOverlapping          ErrorCode = "project_folder_overlapping"
	ErrorCodeProjectPathInvalid                ErrorCode = "project_path_invalid"
	ErrorCodeProjectPathSymlinkDenied          ErrorCode = "project_path_symlink_denied"
	ErrorCodeProjectPathNested                 ErrorCode = "project_path_nested"
	ErrorCodeProjectPathDenied                 ErrorCode = "project_path_denied"
	ErrorCodeProjectRootUnavailable            ErrorCode = "project_root_unavailable"
)
