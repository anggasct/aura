package skills_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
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
