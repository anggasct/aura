package workflow

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

func TestCheckCeilingEmailSendPolicy(t *testing.T) {
	emailTool := emailSendToolName
	specWithArgs := func(args string) *Spec {
		return &Spec{
			ID: "email-ceiling", Goal: "Send mail", Version: 1, Source: SourceDefined,
			Steps: []StepSpec{
				{ID: "approve", Executor: ExecutorSpec{Kind: KindApproval}, Timeout: time.Minute},
				{ID: "send", DependsOn: []string{"approve"}, Executor: ExecutorSpec{Kind: KindTool, ToolID: &emailTool, ToolArgs: json.RawMessage(args)}, Timeout: time.Minute},
			},
		}
	}
	lookup := func(name string) (EmailAccount, bool) {
		switch name {
		case "work":
			return EmailAccount{Name: "work", Address: "work@example.com", Persona: "main"}, true
		case "support":
			return EmailAccount{Name: "support", Address: "support@example.com", Persona: "support"}, true
		default:
			return EmailAccount{}, false
		}
	}
	deps := &ValidationDeps{
		StepAllowed: func(agentID string, class principal.Class, toolID string) (bool, bool) {
			if agentID == "missing" {
				return false, false
			}
			return class != principal.ClassPublic && toolID == emailSendToolName, true
		},
		EmailAccount: lookup,
	}

	cases := []struct {
		name     string
		agentID  string
		class    principal.Class
		args     string
		lookup   EmailAccountLookup
		wantCode ErrorCode
	}{
		{name: "owner allowed any enabled account", agentID: "main", class: principal.ClassOwner, args: `{"account":"support","to":"bob@example.net","subject":"Hi","body":"b"}`, lookup: lookup},
		{name: "trusted allowed own persona account", agentID: "support", class: principal.ClassTrusted, args: `{"account":"support","to":"bob@example.net","subject":"Hi","body":"b"}`, lookup: lookup},
		{name: "trusted refused other persona account", agentID: "support", class: principal.ClassTrusted, args: `{"account":"work","to":"bob@example.net","subject":"Hi","body":"b"}`, lookup: lookup, wantCode: ErrorCodeNotPermitted},
		{name: "public refused not permitted before step tool check", agentID: "support", class: principal.ClassPublic, args: `{"account":"support","to":"bob@example.net","subject":"Hi","body":"b"}`, lookup: lookup, wantCode: ErrorCodeNotPermitted},
		{name: "missing account refused executor invalid", agentID: "main", class: principal.ClassOwner, args: `{"to":"bob@example.net","subject":"Hi","body":"b"}`, lookup: lookup, wantCode: ErrorCodeExecutorInvalid},
		{name: "unconfigured account refused capability unavailable", agentID: "main", class: principal.ClassOwner, args: `{"account":"ghost","to":"bob@example.net","subject":"Hi","body":"b"}`, lookup: lookup, wantCode: ErrorCodeCapabilityUnavailable},
		{name: "nil lookup refused capability unavailable", agentID: "main", class: principal.ClassOwner, args: `{"account":"work","to":"bob@example.net","subject":"Hi","body":"b"}`, lookup: nil, wantCode: ErrorCodeCapabilityUnavailable},
		{name: "normalized self send refused executor invalid", agentID: "main", class: principal.ClassOwner, args: `{"account":"work","to":" Work@Example.COM ","subject":"Hi","body":"b"}`, lookup: lookup, wantCode: ErrorCodeExecutorInvalid},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			caseDeps := *deps
			caseDeps.EmailAccount = tc.lookup
			err := CheckCeiling(specWithArgs(tc.args), tc.agentID, tc.class, &caseDeps)
			if tc.wantCode == "" {
				if err != nil {
					t.Fatalf("CheckCeiling = %v, want nil", err)
				}
				return
			}
			if got, _ := fault.CodeOf[ErrorCode](err); got != tc.wantCode {
				t.Fatalf("CheckCeiling code = %q (%v), want %q", got, err, tc.wantCode)
			}
		})
	}
}
