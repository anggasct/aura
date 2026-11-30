package app

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
)

func TestMCPSessionStarterMapping(t *testing.T) {
	t.Parallel()
	var got *sandbox.SessionRequest
	starter := mcp.NewSandboxSessionStarter(func(_ context.Context, req *sandbox.SessionRequest) (*sandbox.Session, error) {
		got = req
		return nil, errors.New("stop here")
	})
	req := &mcp.ContainedSessionRequest{
		RequestID: "req-1", ServerName: "docs", Executable: "/bin/server",
		Arguments: []string{"--stdio"}, WorkingDir: "/work",
		Environment: map[string]string{"SERVER_MODE": "test"},
		Timeout:     time.Minute, SetupTimeout: 20 * time.Second, MaxOutputBytes: 1 << 20,
	}
	if _, err := starter.StartSession(t.Context(), req); err == nil {
		t.Fatal("stub error swallowed")
	}
	if got == nil {
		t.Fatal("start function not called")
	}
	if got.Executable != "/bin/server" || len(got.Arguments) != 1 || got.Arguments[0] != "--stdio" {
		t.Errorf("command = %+v", got)
	}
	if got.WorkingDir != "/work" {
		t.Errorf("working dir = %q", got.WorkingDir)
	}
	if !reflect.DeepEqual(got.Environment, map[string]string{"SERVER_MODE": "test"}) {
		t.Errorf("environment = %v", got.Environment)
	}
	if got.Limits.Timeout != time.Minute || got.Limits.MaxOutputBytes != 1<<20 {
		t.Errorf("limits = %+v", got.Limits)
	}
	if got.SetupTimeout != 20*time.Second {
		t.Errorf("setup timeout = %v, want the server startup timeout", got.SetupTimeout)
	}
	if len(got.Capabilities) != 0 || got.ApprovalGrantID != "" {
		t.Errorf("grant surface = %v %q, want empty", got.Capabilities, got.ApprovalGrantID)
	}
	if _, err := starter.StartSession(t.Context(), nil); err == nil {
		t.Error("nil request accepted")
	} else if code, ok := fault.CodeOf[mcp.ErrorCode](err); !ok || code != mcp.ErrConfigInvalid {
		t.Errorf("code = %v, %v", code, ok)
	}
}

func TestTranslateSessionError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		code mcp.ErrorCode
	}{
		{sandbox.Errorf(sandbox.ErrorCodeSandboxOutputExceeded, "too big"), mcp.ErrMessageTooLarge},
		{sandbox.Errorf(sandbox.ErrorCodeSessionBroken, "gone"), mcp.ErrServerUnavailable},
		{sandbox.Errorf(sandbox.ErrorCodeSandboxTimeout, "slow"), mcp.ErrServerUnavailable},
		{sandbox.Errorf(sandbox.ErrorCodeSandboxUnavailable, "no linux"), mcp.ErrServerUnavailable},
		{errors.New("plain failure"), mcp.ErrServerUnavailable},
	} {
		starter := mcp.NewSandboxSessionStarter(func(_ context.Context, _ *sandbox.SessionRequest) (*sandbox.Session, error) {
			return nil, tc.err
		})
		_, err := starter.StartSession(t.Context(), &mcp.ContainedSessionRequest{
			ServerName: "docs", Executable: "/bin/server", WorkingDir: "/work", Timeout: time.Minute,
		})
		if err == nil {
			t.Fatalf("error swallowed: %v", tc.err)
		}
		if code, ok := fault.CodeOf[mcp.ErrorCode](err); !ok || code != tc.code {
			t.Errorf("code = %v, %v, want %v", code, ok, tc.code)
		}
	}
}

func TestBaseSessionStarterKeepsTheBaseProfile(t *testing.T) {
	t.Parallel()
	var got *sandbox.SessionRequest
	starter := mcp.NewSandboxSessionStarter(func(_ context.Context, req *sandbox.SessionRequest) (*sandbox.Session, error) {
		got = req
		return nil, errors.New("stop here")
	})
	if _, err := starter.StartSession(t.Context(), &mcp.ContainedSessionRequest{Executable: "/bin/server", WorkingDir: "/work", Timeout: time.Minute}); err == nil {
		t.Fatal("stub error swallowed")
	}
	if got.Profile != sandbox.ProfileBase {
		t.Errorf("profile = %q, want the base profile", got.Profile)
	}
}
