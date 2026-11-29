package toolbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestBrokerExecutionErrorCarriesClassOnce(t *testing.T) {
	const secret = "sk-live-secret-token"
	cases := []struct {
		name      string
		adapter   error
		wantClass ResultClass
		wantText  string
	}{
		{
			name:      "coded adapter error",
			adapter:   Errorf(ResultInvalidArgument, "repo must be owner/name"),
			wantClass: ResultInvalidArgument,
			wantText:  "invalid_argument: repo must be owner/name",
		},
		{
			name:      "coded adapter error with empty detail",
			adapter:   fault.New(ResultPolicyDenied, ""),
			wantClass: ResultPolicyDenied,
			wantText:  "policy_denied",
		},
		{
			name:      "coded adapter error with wrapped cause",
			adapter:   fault.Wrap(ResultExecutionFailed, "encode recorded result", errors.New("bad json")),
			wantClass: ResultExecutionFailed,
			wantText:  "execution_failed: encode recorded result: bad json",
		},
		{
			name:      "coded adapter error with empty detail and wrapped cause",
			adapter:   fault.Wrap(ResultExecutionFailed, "", errors.New("bad json")),
			wantClass: ResultExecutionFailed,
			wantText:  "execution_failed: bad json",
		},
		{
			name:      "not performed wrapping coded adapter error",
			adapter:   NotPerformed("bad_repo", Errorf(ResultInvalidArgument, "repo must be owner/name")),
			wantClass: ResultInvalidArgument,
			wantText:  "invalid_argument: repo must be owner/name",
		},
		{
			name:      "fmt wrapped coded adapter error",
			adapter:   fmt.Errorf("outer context: %w", Errorf(ResultPolicyDenied, "forbidden")),
			wantClass: ResultPolicyDenied,
			wantText:  "policy_denied: forbidden",
		},
		{
			name:      "coded adapter error redacts registered secret",
			adapter:   Errorf(ResultExecutionFailed, "upstream rejected %s", secret),
			wantClass: ResultExecutionFailed,
			wantText:  "execution_failed: upstream rejected [REDACTED]",
		},
		{
			name:      "wrapped cause redacts registered secret",
			adapter:   fault.Wrap(ResultExecutionFailed, "call failed", fmt.Errorf("bearer %s", secret)),
			wantClass: ResultExecutionFailed,
			wantText:  "execution_failed: call failed: bearer [REDACTED]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			broker, err := newFixtureBrokerOrErr(t, &Options{
				HostCapabilities: capabilitytest.Host(t),
				Secrets:          []string{secret},
				Adapters: map[string]Adapter{
					"read_file@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
						return ToolResult{}, tc.adapter
					},
				},
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			_, err = broker.Execute(t.Context(), brokerRequest("read_file", `{"path":"note.txt"}`, "workspace-read"))
			if err == nil {
				t.Fatal("Execute returned nil error, want failure")
			}
			if class := classOf(err); class != tc.wantClass {
				t.Errorf("class = %q, want %q (err = %v)", class, tc.wantClass, err)
			}
			if got := err.Error(); got != tc.wantText {
				t.Errorf("err.Error() = %q, want %q", got, tc.wantText)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("err.Error() = %q leaked secret", err.Error())
			}
		})
	}
}

func TestBrokerEffectExecutionErrorCarriesClassOnce(t *testing.T) {
	const secret = "effect-secret-999"

	t.Run("not performed coded error", func(t *testing.T) {
		executor := newBrokerEffectExecutor(t)
		broker, err := newFixtureBrokerOrErr(t, &Options{
			HostCapabilities: capabilitytest.Host(t),
			Effects:          executor,
			Secrets:          []string{secret},
			Adapters: map[string]Adapter{
				"exec@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
					return ToolResult{}, NotPerformed("rejected", Errorf(ResultInvalidArgument, "bad token %s", secret))
				},
			},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		request := brokerRequest("exec", `{"command":["true"]}`, "exec-linux")
		request.EventSequence = 1
		grant, err := broker.Grant(t.Context(), request, time.Minute)
		if err != nil {
			t.Fatalf("Grant: %v", err)
		}
		request.Approval = &grant
		_, err = broker.Execute(t.Context(), request)
		if err == nil {
			t.Fatal("Execute returned nil error, want failure")
		}
		if class := classOf(err); class != ResultInvalidArgument {
			t.Errorf("class = %q, want %q", class, ResultInvalidArgument)
		}
		if got, want := err.Error(), "invalid_argument: bad token [REDACTED]"; got != want {
			t.Errorf("err.Error() = %q, want %q", got, want)
		}
	})

	t.Run("replayed effect settled as unknown", func(t *testing.T) {
		executor := newBrokerEffectExecutor(t)
		broker, err := newFixtureBrokerOrErr(t, &Options{
			HostCapabilities: capabilitytest.Host(t),
			Effects:          executor,
			Adapters: map[string]Adapter{
				"exec@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
					return ToolResult{}, errors.New("transport dropped")
				},
			},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		request := brokerRequest("exec", `{"command":["true"]}`, "exec-linux")
		request.EventSequence = 1
		grant, err := broker.Grant(t.Context(), request, time.Minute)
		if err != nil {
			t.Fatalf("Grant: %v", err)
		}
		request.Approval = &grant
		if _, err = broker.Execute(t.Context(), request); err == nil {
			t.Fatal("first Execute returned nil error, want failure")
		}
		replay := brokerRequest("exec", `{"command":["true"]}`, "exec-linux")
		replay.EventSequence = 2
		_, err = broker.Execute(t.Context(), replay)
		if err == nil {
			t.Fatal("replay Execute returned nil error, want failure")
		}
		if class := classOf(err); class != ResultExecutionFailed {
			t.Errorf("class = %q, want %q", class, ResultExecutionFailed)
		}
		want := fmt.Sprintf("execution_failed: effectful tool settled as %s", effect.StateUnknown)
		if got := err.Error(); got != want {
			t.Errorf("err.Error() = %q, want %q", got, want)
		}
	})
}

func TestBrokerArgumentValidationErrorCarriesClassOnce(t *testing.T) {
	const secret = "arg-secret-123"
	cases := []struct {
		name      string
		validate  func(json.RawMessage) (json.RawMessage, error)
		check     ArgumentCheck
		wantClass ResultClass
		wantText  string
	}{
		{
			name: "definition validator returns coded error",
			validate: func(json.RawMessage) (json.RawMessage, error) {
				return nil, Errorf(ResultInvalidArgument, "repo must be owner/name")
			},
			wantClass: ResultInvalidArgument,
			wantText:  "invalid_argument: repo must be owner/name",
		},
		{
			name: "definition validator returns coded error with secret",
			validate: func(json.RawMessage) (json.RawMessage, error) {
				return nil, Errorf(ResultInvalidArgument, "bad value %s", secret)
			},
			wantClass: ResultInvalidArgument,
			wantText:  "invalid_argument: bad value [REDACTED]",
		},
		{
			name: "definition validator returns plain error",
			validate: func(json.RawMessage) (json.RawMessage, error) {
				return nil, fmt.Errorf("unknown field %s", secret)
			},
			wantClass: ResultInvalidArgument,
			wantText:  "invalid_argument: unknown field [REDACTED]",
		},
		{
			name: "argument check returns coded error",
			check: func(json.RawMessage) error {
				return Errorf(ResultInvalidArgument, `argument "merge_method" must be merge, squash, or rebase`)
			},
			wantClass: ResultInvalidArgument,
			wantText:  `invalid_argument: argument "merge_method" must be merge, squash, or rebase`,
		},
		{
			name: "argument check returns coded error with secret",
			check: func(json.RawMessage) error {
				return Errorf(ResultInvalidArgument, "rejected %s", secret)
			},
			wantClass: ResultInvalidArgument,
			wantText:  "invalid_argument: rejected [REDACTED]",
		},
		{
			name: "argument check returns plain error",
			check: func(json.RawMessage) error {
				return errors.New("source is too long")
			},
			wantClass: ResultInvalidArgument,
			wantText:  "invalid_argument: source is too long",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checks := map[string]ArgumentCheck{}
			if tc.check != nil {
				checks["probe_validate@v1"] = tc.check
			}
			broker, err := New(&Options{
				Secrets:        []string{secret},
				ArgumentChecks: checks,
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			def := tools.Definition{
				Name:    "probe_validate",
				Version: "v1",
				Schema:  json.RawMessage(`{"type":"object"}`),
				Validator: func(raw json.RawMessage) (json.RawMessage, error) {
					if tc.validate != nil {
						return tc.validate(raw)
					}
					return raw, nil
				},
			}
			rule := DefaultRule(&def)
			adapter := func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				return ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
			}
			if err := broker.RegisterTool(&def, adapter, &rule); err != nil {
				t.Fatalf("RegisterTool: %v", err)
			}
			req := &ToolRequest{
				RequestID:   "req-1",
				TurnID:      "turn-1",
				SessionID:   "session-1",
				PrincipalID: "owner-1",
				ToolName:    "probe_validate",
				ToolVersion: "v1",
				Arguments:   json.RawMessage(`{}`),
				Trust:       approval.TrustOwnerInput,
			}
			_, err = broker.Execute(t.Context(), req)
			if err == nil {
				t.Fatal("Execute returned nil error, want failure")
			}
			if class := classOf(err); class != tc.wantClass {
				t.Errorf("class = %q, want %q (err = %v)", class, tc.wantClass, err)
			}
			if got := err.Error(); got != tc.wantText {
				t.Errorf("err.Error() = %q, want %q", got, tc.wantText)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("err.Error() = %q leaked secret", err.Error())
			}
		})
	}
}
