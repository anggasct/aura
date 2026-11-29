//go:build linux

package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/channels/email"
	kitapproval "github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/modules/workflow"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type recordingEmailMailer struct {
	mu   sync.Mutex
	sent []email.Submission
}

func (m *recordingEmailMailer) Submit(_ context.Context, submission *email.Submission) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	copied := *submission
	copied.Message = append([]byte(nil), submission.Message...)
	m.sent = append(m.sent, copied)
	return nil
}

func (m *recordingEmailMailer) submissions() []email.Submission {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]email.Submission(nil), m.sent...)
}

type noopEmailConnector struct{}

func (noopEmailConnector) Connect(context.Context) (email.Session, error) {
	return nil, context.Canceled
}

type noopEmailCursors struct{}

func (noopEmailCursors) Load(context.Context, string) (email.Cursor, bool, error) {
	return email.Cursor{}, false, nil
}

func (noopEmailCursors) Save(context.Context, string, email.Cursor, time.Time) error {
	return nil
}

type noopEmailSessions struct{}

func (noopEmailSessions) EnsureSession(context.Context, string, string, string) error {
	return nil
}

func (noopEmailSessions) SessionOwner(context.Context, string) (ownerID string, found bool, err error) {
	return "", false, nil
}

type workflowEmailRig struct {
	*surfaceRig
	cfg      *appconfig.Config
	mailers  map[string]*recordingEmailMailer
	adapters []*email.Adapter
	runner   *workflow.ToolStepRunner
}

func makeEmailAccount(name, persona, address, imapEnv, smtpEnv string) email.Account {
	return email.Account{
		Name: name, Persona: persona, Address: address, AuthservID: "mx.example.com",
		IMAP: email.IMAPConfig{Host: "imap.example.com", Port: 993, Username: address, PasswordRef: secrettest.Ref("env://" + imapEnv), Folder: "INBOX"},
		SMTP: email.SMTPConfig{Host: "smtp.example.com", Port: 587, Username: address, PasswordRef: secrettest.Ref("env://" + smtpEnv)},
	}
}

func newWorkflowEmailRig(t *testing.T, owner *workflowOwnerCards, enabled bool) *workflowEmailRig {
	t.Helper()
	t.Setenv("AURA_WF_EMAIL_WORK_IMAP", "work-imap-secret-99")
	t.Setenv("AURA_WF_EMAIL_WORK_SMTP", "work-smtp-secret-88")
	t.Setenv("AURA_WF_EMAIL_SUPPORT_IMAP", "support-imap-secret-77")
	t.Setenv("AURA_WF_EMAIL_SUPPORT_SMTP", "support-smtp-secret-66")

	var capturedCfg *appconfig.Config
	configure := func(cfg *appconfig.Config) {
		cfg.Channels.Email = email.Config{
			Enabled:            enabled,
			MaxAttachmentBytes: email.MaxAttachmentBytes,
			Accounts: []email.Account{
				makeEmailAccount("work", "main", "work@example.com", "AURA_WF_EMAIL_WORK_IMAP", "AURA_WF_EMAIL_WORK_SMTP"),
				makeEmailAccount("support", "support", "support@example.com", "AURA_WF_EMAIL_SUPPORT_IMAP", "AURA_WF_EMAIL_SUPPORT_SMTP"),
			},
		}
		cfg.Agents = &auraagent.Config{Definitions: []auraagent.Persona{
			{
				ID: "main", Description: "owner", Instructions: "You send mail.", Audience: auraagent.AudienceOwner,
				Tools: []string{"read_file", "web_fetch", email.SendToolName},
			},
			{
				ID: "support", Description: "support", Instructions: "You support users.", Audience: auraagent.AudiencePublic,
				Tools:          []string{"read_file", email.SendToolName},
				PrincipalTools: []string{"read_file", email.SendToolName},
				PublicTools:    []string{"read_file"},
			},
		}}
		capturedCfg = cfg
	}

	rig := newSurfaceRig(t, &surfaceRigOptions{configure: configure, owner: owner})
	effects, err := newChannelEffects(rig.db, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("newChannelEffects: %v", err)
	}
	sessions := turnstore.NewSessionService(rig.db)
	mailers := map[string]*recordingEmailMailer{}
	var adapters []*email.Adapter
	if enabled {
		for i := range capturedCfg.Channels.Email.Accounts {
			acc := capturedCfg.Channels.Email.Accounts[i]
			mailer := &recordingEmailMailer{}
			mailers[acc.Name] = mailer
			adapter, err := email.New(&email.Deps{
				Config:    &capturedCfg.Channels.Email,
				Account:   &acc,
				Connector: noopEmailConnector{},
				Mailer:    mailer,
				Cursors:   noopEmailCursors{},
				Effects:   effects,
				Sessions:  noopEmailSessions{},
				Logger:    slog.New(slog.DiscardHandler),
			})
			if err != nil {
				t.Fatalf("email.New(%s): %v", acc.Name, err)
			}
			adapters = append(adapters, adapter)
		}
	}
	rig.executor.Broker().UnregisterTool(email.SendToolName, tools.Version)
	if err := rig.executor.Broker().RegisterProvider(email.NewToolProvider(adapters...)); err != nil {
		t.Fatalf("RegisterProvider(email): %v", err)
	}
	runner, err := workflow.NewToolStepRunner(&workflow.ToolStepRunnerDeps{
		Broker:       rig.executor.Broker(),
		Sessions:     sessions,
		Registry:     rig.registry,
		Runs:         mustWorkflowStore(t, rig.db),
		Route:        newWorkflowOwnerRoute(rig.route),
		EmailAccount: liveEmailAccountLookup(adapters),
		Logger:       slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewToolStepRunner: %v", err)
	}
	rig.runner = runner
	return &workflowEmailRig{surfaceRig: rig, cfg: capturedCfg, mailers: mailers, adapters: adapters, runner: runner}
}

func emailSendSpec(id, runAs, args string) *workflow.Spec {
	toolID := email.SendToolName
	return &workflow.Spec{
		ID: id, Goal: "Send email", Version: 1, Source: workflow.SourceDefined, RunAs: runAs,
		Steps: []workflow.StepSpec{
			{ID: "approve", Executor: workflow.ExecutorSpec{Kind: workflow.KindApproval}, Timeout: time.Minute},
			{ID: "send", DependsOn: []string{"approve"}, Executor: workflow.ExecutorSpec{Kind: workflow.KindTool, ToolID: &toolID, ToolArgs: json.RawMessage(args)}, Timeout: time.Minute},
		},
	}
}

func TestWorkflowEmailSendValidation(t *testing.T) {
	rig := newWorkflowEmailRig(t, nil, true)
	deps, err := workflowValidationDeps(rig.cfg)
	if err != nil {
		t.Fatalf("workflowValidationDeps: %v", err)
	}

	valid := emailSendSpec("wf-email-ok", "main", `{"account":"work","to":"bob@example.net","subject":"Hi","body":"Hello"}`)
	if _, err := workflow.Compile(valid, deps); err != nil {
		t.Fatalf("Compile valid: %v", err)
	}

	invalidArgs := []struct {
		name string
		args string
	}{
		{name: "missing account", args: `{"to":"bob@example.net","subject":"Hi","body":"Hello"}`},
		{name: "empty account", args: `{"account":"","to":"bob@example.net","subject":"Hi","body":"Hello"}`},
		{name: "malformed account", args: `{"account":"bad/name","to":"bob@example.net","subject":"Hi","body":"Hello"}`},
		{name: "unknown account", args: `{"account":"personal","to":"bob@example.net","subject":"Hi","body":"Hello"}`},
		{name: "self send normalized", args: `{"account":"work","to":" Work@Example.COM ","subject":"Hi","body":"Hello"}`},
	}
	for _, tc := range invalidArgs {
		t.Run(tc.name, func(t *testing.T) {
			_, err := workflow.Compile(emailSendSpec("wf-email-bad", "main", tc.args), deps)
			codeIs(t, err, workflow.ErrorCodeSpecInvalid)
		})
	}

	t.Run("disabled email channel fails validation and quarantines saved routine", func(t *testing.T) {
		disabledCfg := *rig.cfg
		disabledCfg.Channels.Email.Enabled = false
		disabledDeps, err := workflowValidationDeps(&disabledCfg)
		if err != nil {
			t.Fatalf("workflowValidationDeps(disabled): %v", err)
		}
		_, err = workflow.Compile(valid, disabledDeps)
		codeIs(t, err, workflow.ErrorCodeSpecInvalid)

		fake := durabletest.NewFake()
		interpreter, err := workflow.NewInterpreter(mustWorkflowStore(t, rig.db), fake, &workflow.Options{Driver: workflow.DriverSerial})
		if err != nil {
			t.Fatalf("NewInterpreter: %v", err)
		}
		routine := *valid
		routine.ID = "routine-email-quarantine"
		quarantined, err := interpreter.LoadRoutines(t.Context(), []*workflow.Spec{&routine}, disabledDeps)
		if err != nil {
			t.Fatalf("LoadRoutines: %v", err)
		}
		if len(quarantined) != 1 || quarantined[0].ID != routine.ID {
			t.Fatalf("quarantined = %+v, want [%s]", quarantined, routine.ID)
		}
	})
}

func TestWorkflowEmailSendPreBrokerRefusals(t *testing.T) {
	owner := &workflowOwnerCards{}
	rig := newWorkflowEmailRig(t, owner, true)
	origin := surfaceOrigin{principal: principal.OwnerID, class: principal.ClassOwner, agent: "main"}

	cases := []struct {
		name     string
		args     string
		wantCode workflow.ErrorCode
	}{
		{name: "missing account", args: `{"to":"bob@example.net","subject":"Hi","body":"Hello"}`, wantCode: workflow.ErrorCodeExecutorInvalid},
		{name: "unconfigured account", args: `{"account":"ghost","to":"bob@example.net","subject":"Hi","body":"Hello"}`, wantCode: workflow.ErrorCodeCapabilityUnavailable},
		{name: "normalized self send", args: `{"account":"work","to":" Work@Example.COM ","subject":"Hi","body":"Hello"}`, wantCode: workflow.ErrorCodeExecutorInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			call := surfaceCall("run-prebroker-"+strings.ReplaceAll(tc.name, " ", "-"), origin, workflow.ApprovalInstalled)
			_, err := rig.runner.Invoke(stepContextFor(t, rig.db, call), email.SendToolName, json.RawMessage(tc.args))
			codeIs(t, err, tc.wantCode)
			if len(rig.observed.all()) != 0 || rig.deciderCalls.Load() != 0 || len(owner.asked()) != 0 {
				t.Fatalf("observed=%d decider=%d cards=%d, want all 0", len(rig.observed.all()), rig.deciderCalls.Load(), len(owner.asked()))
			}
			if len(rig.mailers["work"].submissions()) != 0 {
				t.Fatalf("sent = %d, want 0", len(rig.mailers["work"].submissions()))
			}
		})
	}
}

func TestWorkflowEmailSendTrustedPersonaBounding(t *testing.T) {
	owner := &workflowOwnerCards{}
	rig := newWorkflowEmailRig(t, owner, true)
	deps, err := workflowValidationDeps(rig.cfg)
	if err != nil {
		t.Fatalf("workflowValidationDeps: %v", err)
	}
	disk := mustWorkflowStore(t, rig.db)
	fake := durabletest.NewFake()
	interpreter, err := workflow.NewInterpreter(disk, fake, &workflow.Options{Tools: rig.runner, Driver: workflow.DriverSerial})
	if err != nil {
		t.Fatalf("NewInterpreter: %v", err)
	}
	wrongAccount := emailSendSpec("wf-trusted-wrong", "support", `{"account":"work","to":"bob@example.net","subject":"Hi","body":"Hello"}`)
	ownAccount := emailSendSpec("wf-trusted-own", "support", `{"account":"support","to":"bob@example.net","subject":"Hi","body":"Hello"}`)
	if err := interpreter.Install(t.Context(), []*workflow.Spec{wrongAccount, ownAccount}, deps); err != nil {
		t.Fatalf("Install: %v", err)
	}

	trustedOrigin := &workflow.RunOrigin{PrincipalID: "email:friend@example.com", PrincipalClass: string(principal.ClassTrusted), AgentID: "support"}
	_, err = interpreter.Start(t.Context(), wrongAccount.ID, &workflow.RunInput{}, trustedOrigin)
	codeIs(t, err, workflow.ErrorCodeNotPermitted)
	if runs, err := disk.Runs(t.Context(), ""); err != nil || len(runs) != 0 {
		t.Fatalf("runs = %d (%v), want 0 after refused admission", len(runs), err)
	}

	call := surfaceCall("run-trusted-wrong", surfaceOrigin{principal: "email:friend@example.com", class: principal.ClassTrusted, agent: "support"}, workflow.ApprovalInstalled)
	_, err = rig.runner.Invoke(stepContextFor(t, rig.db, call), email.SendToolName, json.RawMessage(`{"account":"work","to":"bob@example.net","subject":"Hi","body":"Hello"}`))
	codeIs(t, err, workflow.ErrorCodeNotPermitted)
	if len(rig.observed.all()) != 0 || len(owner.asked()) != 0 || len(rig.mailers["work"].submissions()) != 0 {
		t.Fatalf("wrong persona leaked: observed=%d cards=%d sent=%d", len(rig.observed.all()), len(owner.asked()), len(rig.mailers["work"].submissions()))
	}

	summary, err := interpreter.Start(t.Context(), ownAccount.ID, &workflow.RunInput{}, trustedOrigin)
	if err != nil || summary == nil || summary.ID == "" {
		t.Fatalf("Start(own account) = %+v, %v; want admitted run", summary, err)
	}
}

func TestWorkflowEmailSendPublicRefused(t *testing.T) {
	owner := &workflowOwnerCards{}
	rig := newWorkflowEmailRig(t, owner, true)
	deps, err := workflowValidationDeps(rig.cfg)
	if err != nil {
		t.Fatalf("workflowValidationDeps: %v", err)
	}
	spec := emailSendSpec("wf-public-email", "support", `{"account":"support","to":"bob@example.net","subject":"Hi","body":"Hello"}`)
	codeIs(t, workflow.CheckCeiling(spec, "support", principal.ClassPublic, deps), workflow.ErrorCodeNotPermitted)

	call := surfaceCall("run-public-email", surfaceOrigin{principal: "email:stranger@example.com", class: principal.ClassPublic, agent: "support"}, workflow.ApprovalInstalled)
	_, err = rig.runner.Invoke(stepContextFor(t, rig.db, call), email.SendToolName, json.RawMessage(`{"account":"support","to":"bob@example.net","subject":"Hi","body":"Hello"}`))
	codeIs(t, err, workflow.ErrorCodeNotPermitted)
	if len(rig.observed.all()) != 0 || len(owner.asked()) != 0 || len(rig.mailers["support"].submissions()) != 0 {
		t.Fatalf("public leaked: observed=%d cards=%d sent=%d", len(rig.observed.all()), len(owner.asked()), len(rig.mailers["support"].submissions()))
	}

	broker, err := toolbroker.New(&toolbroker.Options{
		ApprovalDecider: func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) {
			t.Fatal("public email_send must not ask for approval")
			return true, nil
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(email.NewToolProvider(rig.adapters...)); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	_, err = broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID: "pub-1", SessionID: "wf-pub", PrincipalID: "email:stranger@example.com", PrincipalClass: principal.ClassPublic,
		AgentID: "support", Origin: turn.OriginWorkflow, ToolName: email.SendToolName, ToolVersion: tools.Version,
		Arguments: json.RawMessage(`{"account":"support","to":"bob@example.net","subject":"Hi","body":"Hello"}`),
		Deadline:  time.Now().Add(time.Minute), IdempotencyKey: "wf/pub/send", Trust: approval.TrustOwnerInput,
	})
	if code, _ := fault.CodeOf[toolbroker.ResultClass](err); code != toolbroker.ResultToolTierDenied {
		t.Fatalf("direct broker public code = %q (%v), want %q", code, err, toolbroker.ResultToolTierDenied)
	}
}

func TestWorkflowEmailSendTrustedAlwaysAsksOwnerCard(t *testing.T) {
	t.Run("standing grant and same sender never waive owner card; approval delivers", func(t *testing.T) {
		owner := &workflowOwnerCards{}
		rig := newWorkflowEmailRig(t, owner, true)
		now := time.Now().UTC()
		if _, err := rig.db.ExecContext(t.Context(), `
			INSERT INTO standing_grant (id, principal_id, agent_id, tool_name, granted_at, expires_at, granted_by)
			VALUES ('sg-email', 'email:friend@example.com', 'support', 'email_send', ?, ?, 'local-owner')`,
			now.Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339),
		); err != nil {
			t.Fatalf("seed standing grant: %v", err)
		}
		call := surfaceCall("run-trusted-approve", surfaceOrigin{principal: "email:friend@example.com", class: principal.ClassTrusted, agent: "support"}, workflow.ApprovalInstalled)
		args := json.RawMessage(`{"account":"support","to":"friend@example.com","subject":"Status","body":"Ready"}`)
		result, err := rig.runner.Invoke(stepContextFor(t, rig.db, call), email.SendToolName, args)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		cards := owner.asked()
		if len(cards) != 1 {
			t.Fatalf("cards = %d, want 1", len(cards))
		}
		if cards[0].prompt.StandingGrantAllowed {
			t.Fatalf("StandingGrantAllowed = true, want false")
		}
		for _, want := range []string{"to: friend@example.com", "account: support", "subject: Status", "body: Ready"} {
			if !strings.Contains(cards[0].prompt.Arguments, want) {
				t.Errorf("card arguments missing %q:\n%s", want, cards[0].prompt.Arguments)
			}
		}
		var out map[string]string
		if err := json.Unmarshal(result.Output, &out); err != nil || out["status"] != "sent" || out["account"] != "support" || out["message_id"] == "" {
			t.Fatalf("output = %s (%v)", result.Output, err)
		}
		if len(rig.mailers["support"].submissions()) != 1 {
			t.Fatalf("sent = %d, want 1", len(rig.mailers["support"].submissions()))
		}
	})

	t.Run("rejected or unreachable owner fails workflow_approval_rejected with zero sends", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			owner *workflowOwnerCards
		}{
			{name: "rejected", owner: &workflowOwnerCards{answer: func(*kitapproval.Prompt) bool { return false }}},
			{name: "unreachable", owner: nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rig := newWorkflowEmailRig(t, tc.owner, true)
				call := surfaceCall("run-trusted-"+tc.name, surfaceOrigin{principal: "email:friend@example.com", class: principal.ClassTrusted, agent: "support"}, workflow.ApprovalInstalled)
				args := json.RawMessage(`{"account":"support","to":"friend@example.com","subject":"Status","body":"Ready"}`)
				_, err := rig.runner.Invoke(stepContextFor(t, rig.db, call), email.SendToolName, args)
				codeIs(t, err, workflow.ErrorCodeApprovalRejected)
				if len(rig.mailers["support"].submissions()) != 0 {
					t.Fatalf("sent = %d, want 0", len(rig.mailers["support"].submissions()))
				}
			})
		}
	})
}

func TestWorkflowEmailSendOwnerSurfaceFlow(t *testing.T) {
	args := json.RawMessage(`{"account":"work","to":"bob@example.net","subject":"Daily","body":"All green."}`)

	t.Run("untainted owner attaches and delivers with Auto-Submitted header", func(t *testing.T) {
		owner := &workflowOwnerCards{}
		rig := newWorkflowEmailRig(t, owner, true)
		call := surfaceCall("run-owner-clean", surfaceOrigin{principal: principal.OwnerID, class: principal.ClassOwner, agent: "main"}, workflow.ApprovalInstalled)
		result, err := rig.runner.Invoke(stepContextFor(t, rig.db, call), email.SendToolName, args)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if len(owner.asked()) != 0 {
			t.Fatalf("cards = %d, want 0 for untainted owner", len(owner.asked()))
		}
		var out map[string]string
		if err := json.Unmarshal(result.Output, &out); err != nil || out["status"] != "sent" || out["account"] != "work" || out["message_id"] == "" {
			t.Fatalf("output = %s (%v)", result.Output, err)
		}
		subs := rig.mailers["work"].submissions()
		if len(subs) != 1 || subs[0].To != "bob@example.net" || !strings.Contains(string(subs[0].Message), "Auto-Submitted: auto-generated") {
			t.Fatalf("submissions = %+v, want 1 message with Auto-Submitted: auto-generated", subs)
		}
	})

	t.Run("tainted owner raises ReasonUntrustedInput card with reachable approver", func(t *testing.T) {
		owner := &workflowOwnerCards{}
		rig := newWorkflowEmailRig(t, owner, true)
		call := surfaceCall("run-owner-tainted", surfaceOrigin{principal: principal.OwnerID, class: principal.ClassOwner, agent: "main"}, workflow.ApprovalInstalled)
		call.Origin.Tainted = true
		if _, err := rig.runner.Invoke(stepContextFor(t, rig.db, call), email.SendToolName, args); err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		cards := owner.asked()
		if len(cards) != 1 {
			t.Fatalf("cards = %d, want 1", len(cards))
		}
		if cards[0].prompt.ReasonCode != approval.ReasonUntrustedInput || cards[0].prompt.StandingGrantAllowed {
			t.Fatalf("card = %+v, want ReasonUntrustedInput and StandingGrantAllowed=false", cards[0].prompt)
		}
		for _, want := range []string{"to: bob@example.net", "account: work", "subject: Daily", "body: All green."} {
			if !strings.Contains(cards[0].prompt.Arguments, want) {
				t.Errorf("card arguments missing %q:\n%s", want, cards[0].prompt.Arguments)
			}
		}
	})

	t.Run("tainted owner without approver fails workflow_approval_rejected with zero sends", func(t *testing.T) {
		rig := newWorkflowEmailRig(t, nil, true)
		call := surfaceCall("run-owner-tainted-unattended", surfaceOrigin{principal: principal.OwnerID, class: principal.ClassOwner, agent: "main"}, workflow.ApprovalInstalled)
		call.Origin.Tainted = true
		_, err := rig.runner.Invoke(stepContextFor(t, rig.db, call), email.SendToolName, args)
		codeIs(t, err, workflow.ErrorCodeApprovalRejected)
		if len(rig.mailers["work"].submissions()) != 0 {
			t.Fatalf("sent = %d, want 0", len(rig.mailers["work"].submissions()))
		}
	})
}

func TestWorkflowEmailSendScheduledAndPlanRendering(t *testing.T) {
	rig := newWorkflowEmailRig(t, nil, true)
	deps, err := workflowValidationDeps(rig.cfg)
	if err != nil {
		t.Fatalf("workflowValidationDeps: %v", err)
	}
	webTool := "web_fetch"
	mailTool := email.SendToolName
	withWeb := &workflow.Spec{
		ID: "sched-web-email", Goal: "Web then mail", Version: 1, Source: workflow.SourceDefined, RunAs: "main",
		Steps: []workflow.StepSpec{
			{ID: "fetch", Executor: workflow.ExecutorSpec{Kind: workflow.KindTool, ToolID: &webTool, ToolArgs: json.RawMessage(`{"url":"https://example.com"}`)}, Timeout: time.Minute},
			{ID: "approve", DependsOn: []string{"fetch"}, Executor: workflow.ExecutorSpec{Kind: workflow.KindApproval}, Timeout: time.Minute},
			{ID: "send", DependsOn: []string{"approve"}, Executor: workflow.ExecutorSpec{Kind: workflow.KindTool, ToolID: &mailTool, ToolArgs: json.RawMessage(`{"account":"work","to":"bob@example.net","subject":"Hi","body":"Hello"}`)}, Timeout: time.Minute},
		},
	}
	codeIs(t, workflow.CheckUnattendedSinks(withWeb, deps, nil), workflow.ErrorCodeUnattendedSink)

	clean := emailSendSpec("sched-clean-email", "main", `{"account":"work","to":"bob@example.net","subject":"Daily report","body":"All green."}`)
	if err := workflow.CheckUnattendedSinks(clean, deps, nil); err != nil {
		t.Fatalf("CheckUnattendedSinks(clean): %v", err)
	}

	graph, err := workflow.Compile(clean, deps)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	plan, err := workflow.RenderPlan(clean, graph, rig.executor.Broker().ExactCallText)
	if err != nil {
		t.Fatalf("RenderPlan: %v", err)
	}
	wantBlock := "    to: bob@example.net\n    account: work\n    subject: Daily report\n    body: All green."
	if !strings.Contains(plan, wantBlock) {
		t.Fatalf("plan =\n%s\nwant block:\n%s", plan, wantBlock)
	}
}

func TestWorkflowEmailSendExactDisplay(t *testing.T) {
	rig := newWorkflowEmailRig(t, nil, true)
	deps, err := workflowValidationDeps(rig.cfg)
	if err != nil {
		t.Fatalf("workflowValidationDeps: %v", err)
	}
	oversized := emailSendSpec("wf-email-oversized", "main", `{"account":"work","to":"bob@example.net","subject":"Big","body":"`+strings.Repeat("x", 1500)+`"}`)
	graph, err := workflow.Compile(oversized, deps)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	plan, err := workflow.RenderPlan(oversized, graph, rig.executor.Broker().ExactCallText)
	if !hasWorkflowCode(err, workflow.ErrorCodePlanUnshowable) || plan != "" {
		t.Fatalf("RenderPlan(oversized) = %q, %v; want %s", plan, err, workflow.ErrorCodePlanUnshowable)
	}
}

func TestWorkflowEmailSendRejectsEmailPasswordLeak(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
		secret  string
	}{
		{name: "imap password while enabled", enabled: true, secret: "work-imap-secret-99"},
		{name: "smtp password while enabled", enabled: true, secret: "work-smtp-secret-88"},
		{name: "smtp password while email disabled", enabled: false, secret: "work-smtp-secret-88"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newWorkflowEmailRig(t, nil, tc.enabled)
			args := json.RawMessage(`{"account":"work","to":"bob@example.net","subject":"Hi","body":"leaked ` + tc.secret + `"}`)
			if _, err := rig.executor.Broker().ExactCallText(email.SendToolName, args); err == nil {
				t.Fatalf("ExactCallText accepted email password %q", tc.secret)
			}
			if !tc.enabled {
				return
			}
			deps, err := workflowValidationDeps(rig.cfg)
			if err != nil {
				t.Fatalf("workflowValidationDeps: %v", err)
			}
			spec := emailSendSpec("gen_email_secret", "main", string(args))
			spec.Source = workflow.SourceGenerated
			graph, err := workflow.Compile(spec, deps)
			if err != nil {
				t.Fatalf("Compile: %v", err)
			}
			plan, err := workflow.RenderPlan(spec, graph, rig.executor.Broker().ExactCallText)
			if !hasWorkflowCode(err, workflow.ErrorCodePlanUnshowable) || plan != "" {
				t.Fatalf("RenderPlan(secret) = %q, %v; want %s", plan, err, workflow.ErrorCodePlanUnshowable)
			}
		})
	}
}

func TestWorkflowEmailSendAtMostOnceEffectReplay(t *testing.T) {
	rig := newWorkflowEmailRig(t, nil, true)
	args := json.RawMessage(`{"account":"work","to":"bob@example.net","subject":"Once","body":"Delivered once."}`)
	call := surfaceCall("run-email-replay", surfaceOrigin{principal: principal.OwnerID, class: principal.ClassOwner, agent: "main"}, workflow.ApprovalInstalled)

	first, err := rig.runner.Invoke(stepContextFor(t, rig.db, call), email.SendToolName, args)
	if err != nil {
		t.Fatalf("first Invoke: %v", err)
	}
	second, err := rig.runner.Invoke(stepContextFor(t, rig.db, call), email.SendToolName, args)
	if err != nil {
		t.Fatalf("second Invoke: %v", err)
	}
	if string(first.Output) != string(second.Output) {
		t.Fatalf("replay output mismatch: %s vs %s", first.Output, second.Output)
	}
	if got := len(rig.mailers["work"].submissions()); got != 1 {
		t.Fatalf("SMTP submissions = %d, want 1", got)
	}
	var intents int
	if err := rig.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM effect_intent WHERE provider = 'email' AND operation = 'send_message'`).Scan(&intents); err != nil {
		t.Fatalf("count email effect intents: %v", err)
	}
	if intents != 1 {
		t.Fatalf("email send_message intents = %d, want 1", intents)
	}
}
