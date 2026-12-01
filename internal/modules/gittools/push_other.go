//go:build !linux

package gittools

import "context"

func (r *defaultGitRunner) RunPush(_ context.Context, _ *pushRunRequest) (runOutput, error) {
	return runOutput{}, Errorf(ErrorCodeCapabilityUnavailable, "git_push requires Linux")
}
