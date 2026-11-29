package skills_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

type skillsOpFixture struct {
	rig       *operationtest.Rig
	engine    *skills.Engine
	store     *skills.SQLiteStore
	root      string
	workspace string
}

func newSkillsOpFixture(t *testing.T) *skillsOpFixture {
	t.Helper()
	db := operationtest.OpenDatabase(t, skills.Schema())
	store, err := skills.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	root := t.TempDir()
	workspace := t.TempDir()
	engine, err := skills.NewEngine(store, &skills.EngineConfig{
		Dirs:                 []string{root},
		MaxIndexed:           64,
		MaxInstructionRunes:  16000,
		MaxResourceBytes:     64 << 10,
		ScriptToolName:       "exec",
		ScriptToolCapability: "shell.execute",
		PolicyVersion:        skills.PolicyVersion,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	ops, err := skills.NewOperations(&skills.OperationDeps{
		Engine:      engine,
		DefaultRoot: root,
	})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{skills.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return ops.Bindings() },
		Files:    &operation.FileDeps{Workspace: workspace},
	})
	return &skillsOpFixture{rig: rig, engine: engine, store: store, root: root, workspace: workspace}
}

func cliCall(input, key string) *operation.Call {
	return &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceCLI,
			PrincipalID: principal.OwnerID,
			Class:       principal.ClassOwner,
		},
		Input:          json.RawMessage(input),
		IdempotencyKey: key,
	}
}

func TestSkillsOperationsLifecycleAndTaintedAccept(t *testing.T) {
	f := newSkillsOpFixture(t)

	created, err := f.rig.Registry.Invoke(t.Context(), "skills.create", cliCall(`{"name":"notes","description":"Keep tidy notes."}`, "cli:create-1"))
	if err != nil {
		t.Fatalf("skills.create: %v", err)
	}
	var createOut struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		State  string `json:"state"`
		Digest string `json:"digest"`
	}
	if err := json.Unmarshal(created.Data, &createOut); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if createOut.ID == "" || createOut.Name != "notes" || createOut.State != skills.StateQuarantined || createOut.Digest == "" {
		t.Fatalf("create output = %+v", createOut)
	}

	listed, err := f.rig.Registry.Invoke(t.Context(), "skills.list", cliCall(`{"state":"quarantined"}`, ""))
	if err != nil {
		t.Fatalf("skills.list: %v", err)
	}
	if !strings.Contains(string(listed.Data), createOut.ID) {
		t.Fatalf("list output missing %q: %s", createOut.ID, listed.Data)
	}

	reviewed, err := f.rig.Registry.Invoke(t.Context(), "skills.review", cliCall(`{"id":"`+createOut.ID+`"}`, ""))
	if err != nil {
		t.Fatalf("skills.review: %v", err)
	}
	if !strings.Contains(string(reviewed.Data), "Keep tidy notes.") {
		t.Fatalf("review output = %s", reviewed.Data)
	}

	req := operationtest.RequestFor(
		"aura_skills_accept",
		json.RawMessage(`{"id":"`+createOut.ID+`","digest":"`+createOut.Digest+`","grant":["shell.execute"]}`),
		"agent:accept-1",
	)
	req.Tainted = true
	req.TrustGrantOrdinal = 1
	req.TaintSource = "a web_fetch result from example.com"
	outcome := f.rig.Execute(t.Context(), req)
	if outcome.Err != nil || outcome.Class != toolbroker.ResultOK {
		t.Fatalf("agent skills.accept = %+v", outcome)
	}
	prompts := f.rig.Prompts()
	if len(prompts) != 1 {
		t.Fatalf("approval prompts = %d, want 1", len(prompts))
	}
	for _, want := range []string{createOut.ID, createOut.Digest, "shell.execute", "example.com"} {
		if !strings.Contains(prompts[0].Arguments, want) {
			t.Errorf("card arguments missing %q: %q", want, prompts[0].Arguments)
		}
	}
	if !strings.Contains(outcome.Output, "a web_fetch result from example.com") {
		t.Errorf("accept output = %s", outcome.Output)
	}
	rec, err := f.store.Get(t.Context(), createOut.ID)
	if err != nil {
		t.Fatalf("store.Get: %v", err)
	}
	if rec.State != skills.StateActive || rec.AcceptedTaintSource != "a web_fetch result from example.com" {
		t.Errorf("stored record = %+v", rec)
	}

	shown, err := f.rig.Registry.Invoke(t.Context(), "skills.show", cliCall(`{"id":"`+createOut.ID+`"}`, ""))
	if err != nil {
		t.Fatalf("skills.show: %v", err)
	}
	if !strings.Contains(string(shown.Data), "a web_fetch result from example.com") {
		t.Errorf("show output missing taint source: %s", shown.Data)
	}

	if _, err := f.rig.Registry.Invoke(t.Context(), "skills.disable", cliCall(`{"id":"`+createOut.ID+`"}`, "cli:disable-1")); err != nil {
		t.Fatalf("skills.disable: %v", err)
	}

	doctor, err := f.rig.Registry.Invoke(t.Context(), "skills.doctor", cliCall(`{}`, ""))
	if err != nil {
		t.Fatalf("skills.doctor: %v", err)
	}
	if !strings.Contains(string(doctor.Data), skills.StateDisabled) {
		t.Errorf("doctor output = %s", doctor.Data)
	}
}

func TestSkillsCreatePreSideEffectRefusalsAreNotPerformed(t *testing.T) {
	f := newSkillsOpFixture(t)
	if _, err := f.rig.Registry.Invoke(t.Context(), "skills.create", cliCall(`{"name":"dup","description":"First."}`, "cli:dup-1")); err != nil {
		t.Fatalf("first create: %v", err)
	}
	chat, err := operation.NewChat(&operation.ChatDeps{Registry: f.rig.Registry})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	for _, tc := range []struct {
		name  string
		input string
		key   string
	}{
		{name: "bad name", input: `{"name":"../bad","description":"Bad."}`, key: "chat:bad-name"},
		{name: "duplicate draft", input: `{"name":"dup","description":"Second."}`, key: "chat:dup-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := chat.Run(t.Context(), &command.OperationRun{
				Caller: &command.Caller{
					Channel:     command.ChannelTerminal,
					PrincipalID: principal.OwnerID,
					Class:       principal.ClassOwner,
					SessionID:   operationtest.SessionID,
					AgentID:     operationtest.AgentID,
					Direct:      true,
				},
				Plan: &command.OperationPlan{
					Operation: "skills.create",
					Input:     json.RawMessage(tc.input),
				},
				IdempotencyKey: tc.key,
			})
			if reply.Fate != command.FateNotPerformed {
				t.Errorf("reply = %+v, want %s", reply, command.FateNotPerformed)
			}
		})
	}
}

func TestSkillsValidateEnforcesFileAuthority(t *testing.T) {
	f := newSkillsOpFixture(t)
	wsSkill := filepath.Join(f.workspace, "my-skill")
	if err := os.MkdirAll(wsSkill, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsSkill, "SKILL.md"), []byte("---\nname: my-skill\ndescription: Valid.\n---\nBody.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "SKILL.md"), []byte("---\nname: host-skill\ndescription: Valid.\n---\nBody.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	agentValidate := func(path, key string) operationtest.Outcome {
		raw, err := json.Marshal(map[string]string{"path": path})
		if err != nil {
			t.Fatalf("marshal path: %v", err)
		}
		return f.rig.Execute(t.Context(), operationtest.RequestFor("aura_skills_validate", raw, key))
	}
	res := agentValidate("my-skill", "agent:val-1")
	if res.Err != nil || res.Class != toolbroker.ResultOK || !strings.Contains(res.Output, `"valid":true`) {
		t.Fatalf("agent validate workspace skill = %+v", res)
	}
	if bad := agentValidate(outside, "agent:val-2"); bad.Class != toolbroker.ResultPolicyDenied {
		t.Errorf("agent validate outside workspace = %+v, want %s", bad, toolbroker.ResultPolicyDenied)
	}
	rawOutside, err := json.Marshal(map[string]string{"path": outside})
	if err != nil {
		t.Fatalf("marshal outside path: %v", err)
	}
	cliRes, err := f.rig.Registry.Invoke(t.Context(), "skills.validate", cliCall(string(rawOutside), ""))
	if err != nil || !strings.Contains(string(cliRes.Data), `"valid":true`) {
		t.Errorf("cli validate host dir = %v, %s", err, cliRes.Data)
	}
}

func TestSkillsCreateChatPrompt(t *testing.T) {
	f := newSkillsOpFixture(t)
	chat, err := operation.NewChat(&operation.ChatDeps{Registry: f.rig.Registry})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	plan := chat.Plan(skills.GroupName, []string{"create", "--name", "notes"})
	if plan.Missing == nil || plan.Missing.Flag != "--description" || plan.Missing.Text == "" {
		t.Fatalf("plan = %+v, want Missing prompt for --description", plan)
	}
}

type memSkillActivations struct {
	items []turn.SkillActivation
}

func (m *memSkillActivations) Activations(_ context.Context, _ string, limit int) ([]turn.SkillActivation, error) {
	if len(m.items) > limit {
		return m.items[:limit], nil
	}
	return m.items, nil
}

func activateSkillInSession(t *testing.T, f *skillsOpFixture, sessionCtx *skills.SessionContext, log *memSkillActivations, name, turnID string) {
	t.Helper()
	act, err := f.engine.Activate(t.Context(), name, "explicit")
	if err != nil {
		t.Fatalf("Activate(%s): %v", name, err)
	}
	pin := &turn.SkillPin{SkillID: act.SkillID, Digest: act.Digest, InvocationID: act.InvocationID, PolicyVersion: act.PolicyVersion}
	caveat, body, err := sessionCtx.RenderSkill(t.Context(), operationtest.SessionID, pin)
	if err != nil {
		t.Fatalf("RenderSkill(%s): %v", name, err)
	}
	log.items = append([]turn.SkillActivation{{
		SkillID:       pin.SkillID,
		Digest:        pin.Digest,
		InvocationID:  pin.InvocationID,
		PolicyVersion: pin.PolicyVersion,
		TurnID:        turnID,
		Caveat:        caveat,
		Body:          body,
	}}, log.items...)
}

func stageSkillForTest(t *testing.T, f *skillsOpFixture, name, desc string) (id, digest string) {
	t.Helper()
	summary, err := f.engine.StageDraft(t.Context(), name, desc, f.root)
	if err != nil {
		t.Fatalf("StageDraft(%s): %v", name, err)
	}
	return summary.ID, summary.Digest
}

func skillTurnRequest(turnID string) *turn.TurnRequest {
	return &turn.TurnRequest{
		SessionID:      operationtest.SessionID,
		TurnID:         turnID,
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
	}
}

func TestSkillsCleanAcceptAndConfirmationCode(t *testing.T) {
	f := newSkillsOpFixture(t)
	ctx := t.Context()
	id, digest := stageSkillForTest(t, f, "clean-notes", "Clean notes.")
	input := `{"id":"` + id + `","digest":"` + digest + `","grant":["shell.execute"]}`

	preview, err := f.rig.Registry.Preview(ctx, "skills.accept", cliCall(input, ""))
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if preview.Code == "" || preview.Digest == "" {
		t.Fatalf("preview missing code or digest: %+v", preview)
	}

	missing := cliCall(input, "cli:accept-missing")
	missing.PreviewDigest = preview.Digest
	if _, err := f.rig.Registry.Invoke(ctx, "skills.accept", missing); !fault.HasCode(err, operation.ErrorCodeConfirmation) {
		t.Fatalf("missing code = %v, want %s", err, operation.ErrorCodeConfirmation)
	}

	wrong := cliCall(input, "cli:accept-wrong")
	wrong.PreviewDigest = preview.Digest
	wrong.Confirmation = "ZZZZ-ZZZZ"
	if _, err := f.rig.Registry.Invoke(ctx, "skills.accept", wrong); !fault.HasCode(err, operation.ErrorCodeConfirmation) {
		t.Fatalf("wrong code = %v, want %s", err, operation.ErrorCodeConfirmation)
	}

	valid := cliCall(input, "cli:accept-valid")
	valid.PreviewDigest = preview.Digest
	valid.Confirmation = preview.Code
	res, err := f.rig.Registry.Invoke(ctx, "skills.accept", valid)
	if err != nil {
		t.Fatalf("skills.accept valid: %v", err)
	}
	if !strings.Contains(string(res.Data), `"accepted_taint_source":""`) {
		t.Errorf("accept output = %s", res.Data)
	}
	rec, err := f.store.Get(ctx, id)
	if err != nil {
		t.Fatalf("store.Get: %v", err)
	}
	if rec.State != skills.StateActive || rec.AcceptedTaintSource != "" {
		t.Fatalf("record = %+v, want active with empty taint source", rec)
	}

	activations := &memSkillActivations{}
	sessionCtx, err := skills.NewSessionContext(f.engine, activations, 16000)
	if err != nil {
		t.Fatalf("NewSessionContext: %v", err)
	}
	activateSkillInSession(t, f, sessionCtx, activations, "clean-notes", "turn-1")
	blocks, err := sessionCtx.TurnContext(ctx, skillTurnRequest("turn-2"))
	if err != nil || len(blocks) != 1 {
		t.Fatalf("TurnContext = %+v, %v", blocks, err)
	}
	if blocks[0].Taint != nil {
		t.Fatalf("cleanly accepted skill produced tainted TurnContext: %+v", blocks[0].Taint)
	}

	if _, err := f.rig.Registry.Preview(ctx, "skills.accept", cliCall(input, "")); !fault.HasCode(err, skills.ErrorCodeSkillInvalid) {
		t.Fatalf("re-accepting clean active skill = %v, want %s", err, skills.ErrorCodeSkillInvalid)
	}
}

func TestSkillsTaintedReacceptClearsTaintSource(t *testing.T) {
	f := newSkillsOpFixture(t)
	ctx := t.Context()
	id, digest := stageSkillForTest(t, f, "tainted-notes", "Tainted notes.")
	input := `{"id":"` + id + `","digest":"` + digest + `","grant":["shell.execute"]}`

	req := operationtest.RequestFor("aura_skills_accept", json.RawMessage(input), "agent:tainted-accept")
	req.Tainted = true
	req.TrustGrantOrdinal = 1
	req.TaintSource = "a web_fetch result from example.com"
	if outcome := f.rig.Execute(ctx, req); outcome.Err != nil || outcome.Class != toolbroker.ResultOK {
		t.Fatalf("tainted agent accept = %+v", outcome)
	}

	activations := &memSkillActivations{}
	sessionCtx, err := skills.NewSessionContext(f.engine, activations, 16000)
	if err != nil {
		t.Fatalf("NewSessionContext: %v", err)
	}
	activateSkillInSession(t, f, sessionCtx, activations, "tainted-notes", "turn-1")
	taintedBlocks, err := sessionCtx.TurnContext(ctx, skillTurnRequest("turn-2"))
	if err != nil || len(taintedBlocks) != 1 || taintedBlocks[0].Taint == nil || taintedBlocks[0].Taint.Source != turn.TaintSourceSkill {
		t.Fatalf("TurnContext before re-accept = %+v, %v, want tainted", taintedBlocks, err)
	}

	agentReaccept := operationtest.RequestFor("aura_skills_accept", json.RawMessage(input), "agent:reaccept-denied")
	if outcome := f.rig.Execute(ctx, agentReaccept); outcome.Err == nil && outcome.Class == toolbroker.ResultOK {
		t.Fatalf("agent re-accept of active tainted skill unexpectedly succeeded: %+v", outcome)
	}

	preview, err := f.rig.Registry.Preview(ctx, "skills.accept", cliCall(input, ""))
	if err != nil {
		t.Fatalf("owner re-accept preview: %v", err)
	}
	if !strings.Contains(strings.Join(preview.Lines, "\n"), "example.com") {
		t.Errorf("re-accept preview missing previous taint source: %v", preview.Lines)
	}
	reaccept := cliCall(input, "cli:owner-reaccept")
	reaccept.PreviewDigest = preview.Digest
	reaccept.Confirmation = preview.Code
	res, err := f.rig.Registry.Invoke(ctx, "skills.accept", reaccept)
	if err != nil {
		t.Fatalf("owner re-accept invoke: %v", err)
	}
	if !strings.Contains(string(res.Data), `"accepted_taint_source":""`) {
		t.Errorf("re-accept output = %s", res.Data)
	}

	rec, err := f.store.Get(ctx, id)
	if err != nil {
		t.Fatalf("store.Get: %v", err)
	}
	if rec.State != skills.StateActive || rec.AcceptedTaintSource != "" {
		t.Fatalf("record after re-accept = %+v, want cleared taint source", rec)
	}

	cleanBlocks, err := sessionCtx.TurnContext(ctx, skillTurnRequest("turn-3"))
	if err != nil || len(cleanBlocks) != 1 {
		t.Fatalf("TurnContext after re-accept = %+v, %v", cleanBlocks, err)
	}
	if cleanBlocks[0].Taint != nil {
		t.Fatalf("TurnContext after owner re-accept stayed tainted: %+v", cleanBlocks[0].Taint)
	}
}

func TestSkillsAcceptRefusesOnDiskTamperAfterPreview(t *testing.T) {
	f := newSkillsOpFixture(t)
	ctx := t.Context()
	id, digest := stageSkillForTest(t, f, "tamper-me", "Original body.")
	input := `{"id":"` + id + `","digest":"` + digest + `"}`

	preview, err := f.rig.Registry.Preview(ctx, "skills.accept", cliCall(input, ""))
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}

	rec, err := f.store.Get(ctx, id)
	if err != nil {
		t.Fatalf("store.Get: %v", err)
	}
	var origin struct {
		Root string `json:"root"`
	}
	if err := json.Unmarshal([]byte(rec.Origin), &origin); err != nil {
		t.Fatalf("decode origin: %v", err)
	}
	if err := os.WriteFile(filepath.Join(origin.Root, "SKILL.md"), []byte("---\nname: tamper-me\ndescription: Original body.\n---\nInjected instructions.\n"), 0o600); err != nil {
		t.Fatalf("tamper SKILL.md: %v", err)
	}

	call := cliCall(input, "cli:accept-tampered")
	call.PreviewDigest = preview.Digest
	call.Confirmation = preview.Code
	if _, err := f.rig.Registry.Invoke(ctx, "skills.accept", call); !fault.HasCode(err, operation.ErrorCodePreviewStale) {
		t.Fatalf("accept after on-disk tamper = %v, want %s", err, operation.ErrorCodePreviewStale)
	}
	after, err := f.store.Get(ctx, id)
	if err != nil || after.State != skills.StateQuarantined {
		t.Fatalf("tampered skill state = %+v, %v, want quarantined", after, err)
	}
}

func TestSkillsValidateFailsOnInvalidPackage(t *testing.T) {
	f := newSkillsOpFixture(t)
	badDir := filepath.Join(f.workspace, "broken-skill")
	if err := os.MkdirAll(badDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "SKILL.md"), []byte("not valid frontmatter\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]string{"path": badDir})
	if err != nil {
		t.Fatalf("marshal path: %v", err)
	}
	if _, err := f.rig.Registry.Invoke(t.Context(), "skills.validate", cliCall(string(raw), "")); !fault.HasCode(err, skills.ErrorCodeSkillInvalid) {
		t.Fatalf("skills.validate invalid package = %v, want %s", err, skills.ErrorCodeSkillInvalid)
	}
}

func TestSkillsTransactionalOperationsWriteOnlyInsideCommit(t *testing.T) {
	t.Run("skills.accept", func(t *testing.T) {
		f := newSkillsOpFixture(t)
		id, digest := stageSkillForTest(t, f, "probe-accept", "Probe accept.")
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry:  f.rig.Registry,
			DB:        f.rig.DB,
			ID:        "skills.accept",
			Input:     json.RawMessage(`{"id":"` + id + `","digest":"` + digest + `"}`),
			Previewed: true,
		})
	})

	t.Run("skills.reject", func(t *testing.T) {
		f := newSkillsOpFixture(t)
		id, _ := stageSkillForTest(t, f, "probe-reject", "Probe reject.")
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: f.rig.Registry,
			DB:       f.rig.DB,
			ID:       "skills.reject",
			Input:    json.RawMessage(`{"id":"` + id + `","reason":"unused"}`),
		})
	})

	t.Run("skills.disable", func(t *testing.T) {
		f := newSkillsOpFixture(t)
		id, digest := stageSkillForTest(t, f, "probe-disable", "Probe disable.")
		if _, err := f.engine.Accept(t.Context(), id, digest, nil); err != nil {
			t.Fatalf("Accept: %v", err)
		}
		operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
			Registry: f.rig.Registry,
			DB:       f.rig.DB,
			ID:       "skills.disable",
			Input:    json.RawMessage(`{"id":"` + id + `"}`),
		})
	})
}
