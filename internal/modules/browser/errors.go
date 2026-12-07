package browser

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/anggasct/aura/internal/modules/browser/cdp"
	"github.com/anggasct/aura/internal/modules/browser/dist"
	"github.com/anggasct/aura/internal/modules/browser/proxy"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/storage"
)

const (
	CapabilityName   = "browser-linux"
	ComponentBrowser = "browser"
)

type ErrorCode string

const (
	ErrorCodeInvalidArgument       ErrorCode = "browser_invalid_argument"
	ErrorCodeCapabilityUnavailable ErrorCode = "browser_capability_unavailable"
	ErrorCodePolicyDenied          ErrorCode = "browser_policy_denied"
	ErrorCodeNotFound              ErrorCode = "browser_not_found"
	ErrorCodeSelectorAmbiguous     ErrorCode = "browser_selector_ambiguous"
	ErrorCodeURLMismatch           ErrorCode = "browser_url_mismatch"
	ErrorCodeResourceExhausted     ErrorCode = "browser_resource_exhausted"
	ErrorCodeTimeout               ErrorCode = "browser_timeout"
	ErrorCodeProcessFailed         ErrorCode = "browser_process_failed"
	ErrorCodeManifestInvalid       ErrorCode = "browser_manifest_invalid"
	ErrorCodeChecksumMismatch      ErrorCode = "browser_checksum_mismatch"
)

func Errorf(code ErrorCode, format string, args ...any) error {
	return fault.New(code, fmt.Sprintf(format, args...))
}

func Wrapf(code ErrorCode, err error, format string, args ...any) error {
	return fault.Wrap(code, fmt.Sprintf(format, args...), pathFree(err))
}

func pathFree(err error) error {
	if err == nil {
		return nil
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) && pathErr.Err != nil {
		return pathErr.Err
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) && linkErr.Err != nil {
		return linkErr.Err
	}
	return err
}

func translateError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := fault.CodeOf[ErrorCode](err); ok {
		return err
	}
	if pe, ok := cdp.IsPrecheckError(err); ok {
		return Errorf(ErrorCode(pe.Code), "%s", pe.Detail)
	}
	if code, ok := fault.CodeOf[cdp.ErrorCode](err); ok {
		return Wrapf(ErrorCode(code), err, "browser protocol error")
	}
	if code, ok := fault.CodeOf[dist.ErrorCode](err); ok {
		return Wrapf(ErrorCode(code), err, "browser runtime error")
	}
	if code, ok := fault.CodeOf[proxy.ErrorCode](err); ok {
		return Wrapf(ErrorCode(code), err, "browser egress error")
	}
	if fault.HasCode(err, capability.ErrorCodeCapabilityUnavailable) || fault.HasCode(err, sandbox.ErrorCodeSandboxUnavailable) {
		return Wrapf(ErrorCodeCapabilityUnavailable, err, "browser capability unavailable")
	}
	if fault.HasCode(err, sandbox.ErrorCodeSandboxTimeout) {
		return Wrapf(ErrorCodeTimeout, err, "browser timed out")
	}
	if fault.HasCode(err, sandbox.ErrorCodeSandboxResourceExceeded) {
		return Wrapf(ErrorCodeResourceExhausted, err, "browser resource limit exceeded")
	}
	if fault.HasCode(err, storage.ErrorCodeArtifactQuotaExceeded) {
		return Wrapf(ErrorCodeResourceExhausted, err, "artifact storage quota exceeded")
	}
	return Wrapf(ErrorCodeProcessFailed, err, "browser operation failed")
}
