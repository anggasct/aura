package email

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type fakeSendOutbox struct {
	routes   map[string]Route
	accounts map[string]AccountInfo
	sent     []Outgoing
	sentFrom []string
	err      error
}

func (o *fakeSendOutbox) RouteOf(sessionID string) (Route, bool) {
	route, ok := o.routes[sessionID]
	return route, ok
}

func (o *fakeSendOutbox) AccountInfo(name string) (AccountInfo, bool) {
	info, ok := o.accounts[name]
	return info, ok
}

func (o *fakeSendOutbox) Send(_ context.Context, outgoing *Outgoing) (string, error) {
	o.sent = append(o.sent, *outgoing)
	return "id-1@example.com", o.err
}

func (o *fakeSendOutbox) SendFromAccount(_ context.Context, account string, outgoing *Outgoing) (string, error) {
	if _, ok := o.accounts[account]; !ok {
		return "", ErrNoRoute
	}
	o.sentFrom = append(o.sentFrom, account)
	o.sent = append(o.sent, *outgoing)
	return "id-1@example.com", o.err
}

const sendToolSession = "main/email:work/thread:abc"

func sendToolRequest(class principal.Class, session, args string) *toolbroker.ToolRequest {
	return &toolbroker.ToolRequest{
		SessionID: session, PrincipalID: "email:ann@example.net", PrincipalClass: class, AgentID: "main",
		ToolName: SendToolName, ToolVersion: tools.Version, Arguments: json.RawMessage(args), IdempotencyKey: "call-1",
	}
}

func TestEmailSendValidation(t *testing.T) {
	definition := SendToolDefinition()
	if !definition.Effectful || !definition.OptIn || !definition.ExternalSink || !definition.IsExternalSink() || definition.Channel != principal.ChannelEmail {
		t.Fatalf("definition = %+v", definition)
	}
	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "normalizes the address", raw: `{"to":" Bob@Example.NET ","subject":"Hi","body":"hello"}`, want: `{"body":"hello","subject":"Hi","to":"bob@example.net"}`},
		{name: "rejects multiple recipients", raw: `{"to":"a@example.net,b@example.net","subject":"Hi","body":"hello"}`, wantErr: true},
		{name: "rejects display name", raw: `{"to":"Bob <bob@example.net>","subject":"Hi","body":"hello"}`, wantErr: true},
		{name: "rejects unknown field", raw: `{"to":"bob@example.net","subject":"Hi","body":"hello","cc":"c@example.net"}`, wantErr: true},
		{name: "rejects empty subject", raw: `{"to":"bob@example.net","subject":"","body":"hello"}`, wantErr: true},
		{name: "rejects empty body", raw: `{"to":"bob@example.net","subject":"Hi","body":""}`, wantErr: true},
		{name: "subject at the bound", raw: `{"to":"bob@example.net","subject":"` + strings.Repeat("s", MaxSubjectBytes) + `","body":"text"}`, want: `{"body":"text","subject":"` + strings.Repeat("s", MaxSubjectBytes) + `","to":"bob@example.net"}`},
		{name: "subject over the bound", raw: `{"to":"bob@example.net","subject":"` + strings.Repeat("s", MaxSubjectBytes+1) + `","body":"text"}`, wantErr: true},
		{name: "body over the bound", raw: `{"to":"bob@example.net","subject":"Hi","body":"` + strings.Repeat("b", MaxBodyBytes+1) + `"}`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := definition.Validate(json.RawMessage(tc.raw))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Validate(%s) = %s, want error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate(%s): %v", tc.raw, err)
			}
			if string(got) != tc.want {
				t.Fatalf("Validate(%s) = %s, want %s", tc.raw, got, tc.want)
			}
		})
	}
}

func TestEmailSendCardShowsTheRecipientFirst(t *testing.T) {
	definition := SendToolDefinition()
	args := json.RawMessage(`{"to":"bob@example.net","subject":"Status","body":"All good."}`)
	text, err := definition.ApprovalText(args, nil)
	if err != nil {
		t.Fatalf("ApprovalText: %v", err)
	}
	want := "to: bob@example.net\nsubject: Status\nbody: All good."
	if text != want {
		t.Fatalf("display =\n%s\nwant\n%s", text, want)
	}
}

func TestEmailGuardRequiresApprovalUnlessTheRecipientIsTheSessionSender(t *testing.T) {
	stub := &fakeSendOutbox{routes: map[string]Route{sendToolSession: {Account: "work", Sender: "ann@example.net"}}}
	cases := []struct {
		name    string
		outbox  outbox
		session string
		args    string
		want    bool
		wantErr bool
	}{
		{name: "the authenticated sender needs no approval", outbox: stub, session: sendToolSession, args: `{"to":"ann@example.net","subject":"s","body":"b"}`},
		{name: "another recipient needs approval", outbox: stub, session: sendToolSession, args: `{"to":"bob@example.net","subject":"s","body":"b"}`, want: true},
		{name: "a look-alike recipient needs approval", outbox: stub, session: sendToolSession, args: `{"to":"ann@example.net.evil.example","subject":"s","body":"b"}`, want: true},
		{name: "an unknown session needs approval", outbox: stub, session: "main/discord:owner/dm:1", args: `{"to":"ann@example.net","subject":"s","body":"b"}`, want: true},
		{name: "no outbox needs approval", session: sendToolSession, args: `{"to":"ann@example.net","subject":"s","body":"b"}`, want: true},
		{name: "unreadable arguments fail closed", outbox: stub, session: sendToolSession, args: `{`, want: true, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := newToolProvider(tc.outbox)
			regs := provider.Tools()
			if len(regs) != 1 || regs[0].ApprovalGuard == nil {
				t.Fatalf("provider registrations = %+v, want one registration with ApprovalGuard", regs)
			}
			got, err := regs[0].ApprovalGuard(t.Context(), sendToolRequest(principal.ClassOwner, tc.session, tc.args))
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("guard = %v, %v; want %v (error %v)", got, err, tc.want, tc.wantErr)
			}
		})
	}
	t.Run("nil request fails closed", func(t *testing.T) {
		provider := newToolProvider(stub)
		got, err := provider.Tools()[0].ApprovalGuard(t.Context(), nil)
		if !got || err == nil {
			t.Fatalf("guard(nil) = %v, %v; want true with invalid-argument error", got, err)
		}
		if code, ok := fault.CodeOf[toolbroker.ResultClass](err); !ok || code != toolbroker.ResultInvalidArgument {
			t.Fatalf("guard(nil) err = %v, want %s", err, toolbroker.ResultInvalidArgument)
		}
	})
}

func TestEmailGuardIgnoresEveryModelSuppliedFieldExceptTheRecipient(t *testing.T) {
	stub := &fakeSendOutbox{routes: map[string]Route{sendToolSession: {Account: "work", Sender: "ann@example.net"}}}
	provider := newToolProvider(stub)
	request := sendToolRequest(principal.ClassOwner, sendToolSession, `{"to":"bob@example.net","subject":"ann@example.net","body":"ann@example.net"}`)
	request.PrincipalID = "email:bob@example.net"
	if required, err := provider.guard(t.Context(), request); err != nil || !required {
		t.Fatalf("guard = %v, %v; want approval when only the principal or text names the sender", required, err)
	}
}

func TestEmailAdapter(t *testing.T) {
	route := map[string]Route{sendToolSession: {Account: "work", Sender: "ann@example.net"}}
	cases := []struct {
		name     string
		outbox   *fakeSendOutbox
		noOutbox bool
		class    principal.Class
		session  string
		args     string
		wantCode toolbroker.ResultClass
		wantSent int
		wantText string
	}{
		{name: "owner sends", outbox: &fakeSendOutbox{routes: route}, class: principal.ClassOwner, session: sendToolSession, args: `{"to":"ann@example.net","subject":"s","body":"b"}`, wantCode: toolbroker.ResultOK, wantSent: 1},
		{name: "trusted sends", outbox: &fakeSendOutbox{routes: route}, class: principal.ClassTrusted, session: sendToolSession, args: `{"to":"bob@example.net","subject":"s","body":"b"}`, wantCode: toolbroker.ResultOK, wantSent: 1},
		{name: "public is denied", outbox: &fakeSendOutbox{routes: route}, class: principal.ClassPublic, session: sendToolSession, args: `{"to":"ann@example.net","subject":"s","body":"b"}`, wantCode: toolbroker.ResultToolTierDenied},
		{name: "no outbox is unavailable", noOutbox: true, class: principal.ClassOwner, session: sendToolSession, args: `{"to":"ann@example.net","subject":"s","body":"b"}`, wantCode: toolbroker.ResultCapabilityUnavailable},
		{name: "a session without an email account is unavailable", outbox: &fakeSendOutbox{routes: route}, class: principal.ClassOwner, session: "main/discord:owner/dm:1", args: `{"to":"ann@example.net","subject":"s","body":"b"}`, wantCode: toolbroker.ResultCapabilityUnavailable},
		{name: "an address list is invalid", outbox: &fakeSendOutbox{routes: route}, class: principal.ClassOwner, session: sendToolSession, args: `{"to":"a@example.net,b@example.net","subject":"s","body":"b"}`, wantCode: toolbroker.ResultInvalidArgument},
		{name: "unreadable arguments are invalid", outbox: &fakeSendOutbox{routes: route}, class: principal.ClassOwner, session: sendToolSession, args: `{`, wantCode: toolbroker.ResultInvalidArgument},
		{name: "a send failure is not echoed", outbox: &fakeSendOutbox{routes: route, err: errors.New("smtp password hunter2 rejected")}, class: principal.ClassOwner, session: sendToolSession, args: `{"to":"ann@example.net","subject":"s","body":"b"}`, wantCode: toolbroker.ResultExecutionFailed, wantSent: 1, wantText: "email could not be sent"},
		{name: "invalid message maps to invalid argument", outbox: &fakeSendOutbox{routes: route, err: fault.New(ErrorCodeMessageInvalid, "bad header")}, class: principal.ClassOwner, session: sendToolSession, args: `{"to":"ann@example.net","subject":"s","body":"b"}`, wantCode: toolbroker.ResultInvalidArgument, wantSent: 1, wantText: "the message cannot be sent as written"},
		{name: "ambiguous delivery maps to execution failed", outbox: &fakeSendOutbox{routes: route, err: fault.New(ErrorCodeDeliveryAmbiguous, "eof")}, class: principal.ClassOwner, session: sendToolSession, args: `{"to":"ann@example.net","subject":"s","body":"b"}`, wantCode: toolbroker.ResultExecutionFailed, wantSent: 1, wantText: "the delivery outcome is unknown and the message was not resent"},
		{name: "no route error maps to capability unavailable", outbox: &fakeSendOutbox{routes: route, err: ErrNoRoute}, class: principal.ClassOwner, session: sendToolSession, args: `{"to":"ann@example.net","subject":"s","body":"b"}`, wantCode: toolbroker.ResultCapabilityUnavailable, wantSent: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var box outbox
			if !tc.noOutbox {
				box = tc.outbox
			}
			provider := newToolProvider(box)
			result, err := provider.adapter(t.Context(), sendToolRequest(tc.class, tc.session, tc.args), approval.Constraints{})
			got := result.Class
			if err != nil {
				got, _ = fault.CodeOf[toolbroker.ResultClass](err)
				if strings.Contains(err.Error(), "hunter2") {
					t.Errorf("error %q leaks the transport failure", err)
				}
				if tc.wantText != "" && !strings.Contains(err.Error(), tc.wantText) {
					t.Errorf("error %q does not contain %q", err.Error(), tc.wantText)
				}
			}
			if got != tc.wantCode {
				t.Fatalf("class = %q (%v), want %q", got, err, tc.wantCode)
			}
			if tc.outbox != nil && len(tc.outbox.sent) != tc.wantSent {
				t.Fatalf("sent = %d, want %d", len(tc.outbox.sent), tc.wantSent)
			}
			if tc.wantCode == toolbroker.ResultOK {
				sent := tc.outbox.sent[0]
				if sent.SessionID != tc.session || sent.IdempotencyKey != "call-1" || sent.Subject != "s" || sent.Body != "b" {
					t.Errorf("sent = %+v", sent)
				}
				var output map[string]string
				if err := json.Unmarshal(result.Output, &output); err != nil || output["status"] != "sent" || output["account"] != "work" || output["message_id"] != "id-1@example.com" {
					t.Errorf("output = %s, %v", result.Output, err)
				}
			}
		})
	}
}

func TestEmailAdapterPropagatesContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	stub := &fakeSendOutbox{
		routes: map[string]Route{sendToolSession: {Account: "work", Sender: "ann@example.net"}},
		err:    context.Canceled,
	}
	provider := newToolProvider(stub)
	_, err := provider.adapter(ctx, sendToolRequest(principal.ClassOwner, sendToolSession, `{"to":"ann@example.net","subject":"s","body":"b"}`), approval.Constraints{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestNewToolProviderWithoutAdaptersRegistersGuardedUnavailableEmailSend(t *testing.T) {
	broker, err := toolbroker.New(&toolbroker.Options{})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(NewToolProvider()); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	def, ok := broker.Definition(SendToolName, tools.Version)
	if !ok || def.Channel != principal.ChannelEmail || def.Validator == nil || !def.ExternalSink || !def.ExactDisplay {
		t.Fatalf("definition = %+v, ok = %v", def, ok)
	}
}

func TestEmailSendChatTurnCrossAccountRefused(t *testing.T) {
	stub := &fakeSendOutbox{
		routes: map[string]Route{
			sendToolSession: {Account: "work", Sender: "ann@example.net"},
		},
		accounts: map[string]AccountInfo{
			"work":     {Name: "work", Address: "work@example.com", Persona: "main"},
			"personal": {Name: "personal", Address: "personal@example.com", Persona: "main"},
		},
	}
	provider := newToolProvider(stub)

	t.Run("same account on chat turn matches omitted account behavior", func(t *testing.T) {
		sameSender := sendToolRequest(principal.ClassTrusted, sendToolSession, `{"account":"work","to":"ann@example.net","subject":"Hi","body":"hello"}`)
		required, err := provider.guard(t.Context(), sameSender)
		if err != nil || required {
			t.Fatalf("guard(same sender, same account) = %v, %v; want false, nil", required, err)
		}
		thirdParty := sendToolRequest(principal.ClassTrusted, sendToolSession, `{"account":"work","to":"bob@example.net","subject":"Hi","body":"hello"}`)
		required, err = provider.guard(t.Context(), thirdParty)
		if err != nil || !required {
			t.Fatalf("guard(third party, same account) = %v, %v; want true, nil", required, err)
		}
		res, err := provider.adapter(t.Context(), sameSender, approval.Constraints{})
		if err != nil || res.Class != toolbroker.ResultOK {
			t.Fatalf("adapter(same account) = %+v, %v; want ok", res, err)
		}
		if len(stub.sent) != 1 {
			t.Fatalf("sent = %d, want 1", len(stub.sent))
		}
	})

	t.Run("another account on chat turn is refused in guard and adapter", func(t *testing.T) {
		before := len(stub.sent)
		req := sendToolRequest(principal.ClassOwner, sendToolSession, `{"account":"personal","to":"ann@example.net","subject":"Hi","body":"hello"}`)
		_, err := provider.guard(t.Context(), req)
		if code, _ := fault.CodeOf[toolbroker.ResultClass](err); code != toolbroker.ResultPolicyDenied {
			t.Fatalf("guard code = %q (%v), want %q", code, err, toolbroker.ResultPolicyDenied)
		}
		_, err = provider.adapter(t.Context(), req, approval.Constraints{})
		if code, _ := fault.CodeOf[toolbroker.ResultClass](err); code != toolbroker.ResultPolicyDenied {
			t.Fatalf("adapter code = %q (%v), want %q", code, err, toolbroker.ResultPolicyDenied)
		}
		if len(stub.sent) != before {
			t.Fatalf("sent increased to %d, want %d", len(stub.sent), before)
		}
	})

	t.Run("account on non-email chat session is refused", func(t *testing.T) {
		before := len(stub.sent)
		req := sendToolRequest(principal.ClassOwner, "main/discord:owner/dm:1", `{"account":"work","to":"ann@example.net","subject":"Hi","body":"hello"}`)
		_, err := provider.guard(t.Context(), req)
		if code, _ := fault.CodeOf[toolbroker.ResultClass](err); code != toolbroker.ResultPolicyDenied {
			t.Fatalf("guard code = %q (%v), want %q", code, err, toolbroker.ResultPolicyDenied)
		}
		_, err = provider.adapter(t.Context(), req, approval.Constraints{})
		if code, _ := fault.CodeOf[toolbroker.ResultClass](err); code != toolbroker.ResultCapabilityUnavailable {
			t.Fatalf("adapter code = %q (%v), want %q", code, err, toolbroker.ResultCapabilityUnavailable)
		}
		if len(stub.sent) != before {
			t.Fatalf("sent increased to %d, want %d", len(stub.sent), before)
		}
	})
}

func TestWorkflowEmailSendToolDefinitionAndGuard(t *testing.T) {
	accounts := []Account{
		{Name: "work", Address: "work@example.com", Persona: "main"},
		{Name: "support", Address: "support@example.com", Persona: "support"},
	}
	def := WorkflowSendToolDefinition(accounts)
	if !def.ExternalSink || !def.ExactDisplay {
		t.Fatalf("ExternalSink=%v ExactDisplay=%v, want true/true", def.ExternalSink, def.ExactDisplay)
	}
	wantDisplay := []string{"to", "account", "subject", "body"}
	if strings.Join(def.Display, ",") != strings.Join(wantDisplay, ",") {
		t.Fatalf("Display = %v, want %v", def.Display, wantDisplay)
	}
	var doc workflowSendSchema
	if err := json.Unmarshal(def.Schema, &doc); err != nil {
		t.Fatalf("unmarshal workflow schema: %v", err)
	}
	if !strings.Contains(strings.Join(doc.Required, ","), "account") {
		t.Fatalf("required = %v, want account", doc.Required)
	}

	validationCases := []struct {
		name    string
		def     tools.Definition
		raw     string
		wantErr bool
	}{
		{name: "valid configured account", def: def, raw: `{"account":"work","to":"bob@example.net","subject":"Hi","body":"hello"}`},
		{name: "missing account", def: def, raw: `{"to":"bob@example.net","subject":"Hi","body":"hello"}`, wantErr: true},
		{name: "empty account", def: def, raw: `{"account":"","to":"bob@example.net","subject":"Hi","body":"hello"}`, wantErr: true},
		{name: "malformed account", def: def, raw: `{"account":"../bad","to":"bob@example.net","subject":"Hi","body":"hello"}`, wantErr: true},
		{name: "unknown account", def: def, raw: `{"account":"personal","to":"bob@example.net","subject":"Hi","body":"hello"}`, wantErr: true},
		{name: "disabled email accounts", def: WorkflowSendToolDefinition(nil), raw: `{"account":"work","to":"bob@example.net","subject":"Hi","body":"hello"}`, wantErr: true},
		{name: "self send exact", def: def, raw: `{"account":"work","to":"work@example.com","subject":"Hi","body":"hello"}`, wantErr: true},
		{name: "self send case and whitespace", def: def, raw: `{"account":"work","to":" Work@Example.COM ","subject":"Hi","body":"hello"}`, wantErr: true},
	}
	for _, tc := range validationCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.def.Validate(json.RawMessage(tc.raw))
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate(%s) err = %v, wantErr = %v", tc.raw, err, tc.wantErr)
			}
		})
	}

	stub := &fakeSendOutbox{
		accounts: map[string]AccountInfo{
			"work":    {Name: "work", Address: "work@example.com", Persona: "main"},
			"support": {Name: "support", Address: "support@example.com", Persona: "support"},
		},
	}
	provider := newToolProvider(stub)

	wfReq := func(class principal.Class, agentID, principalID, args string) *toolbroker.ToolRequest {
		return &toolbroker.ToolRequest{
			SessionID: "wf-run-1", PrincipalID: principalID, PrincipalClass: class, AgentID: agentID,
			Origin: turn.OriginWorkflow, ToolName: SendToolName, ToolVersion: tools.Version,
			Arguments: json.RawMessage(args), IdempotencyKey: "wf/run-1/send",
		}
	}

	t.Run("public is refused in guard and adapter for both workflow and chat", func(t *testing.T) {
		for _, req := range []*toolbroker.ToolRequest{
			wfReq(principal.ClassPublic, "support", "email:stranger@example.net", `{"account":"support","to":"bob@example.net","subject":"Hi","body":"hello"}`),
			sendToolRequest(principal.ClassPublic, sendToolSession, `{"to":"ann@example.net","subject":"Hi","body":"hello"}`),
		} {
			_, err := provider.guard(t.Context(), req)
			if code, _ := fault.CodeOf[toolbroker.ResultClass](err); code != toolbroker.ResultToolTierDenied {
				t.Fatalf("guard(public, %s) code = %q (%v), want %q", req.Origin, code, err, toolbroker.ResultToolTierDenied)
			}
			_, err = provider.adapter(t.Context(), req, approval.Constraints{})
			if code, _ := fault.CodeOf[toolbroker.ResultClass](err); code != toolbroker.ResultToolTierDenied {
				t.Fatalf("adapter(public, %s) code = %q (%v), want %q", req.Origin, code, err, toolbroker.ResultToolTierDenied)
			}
		}
	})

	t.Run("workflow guard always requires approval even when recipient matches principal", func(t *testing.T) {
		req := wfReq(principal.ClassTrusted, "support", "email:friend@example.com", `{"account":"support","to":"friend@example.com","subject":"Hi","body":"hello"}`)
		required, err := provider.guard(t.Context(), req)
		if err != nil || !required {
			t.Fatalf("guard(workflow same sender) = %v, %v; want true, nil", required, err)
		}
	})

	t.Run("workflow guard and adapter refuse cross-persona and normalized self-send", func(t *testing.T) {
		crossPersona := wfReq(principal.ClassTrusted, "support", "email:friend@example.com", `{"account":"work","to":"bob@example.net","subject":"Hi","body":"hello"}`)
		if _, err := provider.guard(t.Context(), crossPersona); func() bool {
			c, _ := fault.CodeOf[toolbroker.ResultClass](err)
			return c != toolbroker.ResultPolicyDenied
		}() {
			t.Fatalf("guard(cross persona) = %v, want policy_denied", err)
		}
		if _, err := provider.adapter(t.Context(), crossPersona, approval.Constraints{}); func() bool {
			c, _ := fault.CodeOf[toolbroker.ResultClass](err)
			return c != toolbroker.ResultPolicyDenied
		}() {
			t.Fatalf("adapter(cross persona) = %v, want policy_denied", err)
		}

		selfSend := wfReq(principal.ClassOwner, "main", principal.OwnerID, `{"account":"work","to":" Work@Example.COM ","subject":"Hi","body":"hello"}`)
		if _, err := provider.guard(t.Context(), selfSend); func() bool {
			c, _ := fault.CodeOf[toolbroker.ResultClass](err)
			return c != toolbroker.ResultPolicyDenied
		}() {
			t.Fatalf("guard(self send) = %v, want policy_denied", err)
		}
		if _, err := provider.adapter(t.Context(), selfSend, approval.Constraints{}); func() bool {
			c, _ := fault.CodeOf[toolbroker.ResultClass](err)
			return c != toolbroker.ResultInvalidArgument
		}() {
			t.Fatalf("adapter(self send) = %v, want invalid_argument", err)
		}
	})

	t.Run("workflow adapter sends from named account", func(t *testing.T) {
		req := wfReq(principal.ClassOwner, "main", principal.OwnerID, `{"account":"work","to":"bob@example.net","subject":"Hi","body":"hello"}`)
		res, err := provider.adapter(t.Context(), req, approval.Constraints{})
		if err != nil || res.Class != toolbroker.ResultOK {
			t.Fatalf("adapter(workflow) = %+v, %v; want ok", res, err)
		}
		var out map[string]string
		if err := json.Unmarshal(res.Output, &out); err != nil || out["status"] != "sent" || out["account"] != "work" || out["message_id"] != "id-1@example.com" {
			t.Fatalf("output = %s, %v", res.Output, err)
		}
		if len(stub.sentFrom) != 1 || stub.sentFrom[0] != "work" {
			t.Fatalf("sentFrom = %v, want [work]", stub.sentFrom)
		}
	})
}

func TestEmailConfigSecretValues(t *testing.T) {
	t.Setenv("AURA_TEST_EMAIL_IMAP_PW", "imap-secret-123")
	t.Setenv("AURA_TEST_EMAIL_SMTP_PW", "smtp-secret-456")
	cfg := Config{
		Enabled: false,
		Accounts: []Account{
			{
				Name: "work",
				IMAP: IMAPConfig{PasswordRef: secrettest.Ref("env://AURA_TEST_EMAIL_IMAP_PW")},
				SMTP: SMTPConfig{PasswordRef: secrettest.Ref("env://AURA_TEST_EMAIL_SMTP_PW")},
			},
			{
				Name: "unset",
				IMAP: IMAPConfig{PasswordRef: secrettest.Ref("env://AURA_TEST_EMAIL_UNSET_PW")},
				SMTP: SMTPConfig{PasswordRef: secrettest.Ref("env://AURA_TEST_EMAIL_UNSET_SMTP_PW")},
			},
		},
	}
	got := cfg.SecretValues()
	if len(got) != 2 || got[0] != "imap-secret-123" || got[1] != "smtp-secret-456" {
		t.Fatalf("SecretValues = %v, want [imap-secret-123 smtp-secret-456]", got)
	}
	var nilCfg *Config
	if got := nilCfg.SecretValues(); len(got) != 0 {
		t.Fatalf("nil SecretValues = %v, want empty", got)
	}
}
