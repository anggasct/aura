package skills_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type stubSecretScreen struct {
	needle string
}

func (s stubSecretScreen) Contains(text string) bool {
	return s.needle != "" && strings.Contains(text, s.needle)
}

type stubSecretSource struct {
	screen secret.Screen
	err    error
}

func (s stubSecretSource) Snapshot(context.Context) (secret.Screen, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.screen, nil
}

type failingUpsertRegistry struct {
	skills.Registry
	err error
}

func (r *failingUpsertRegistry) UpsertScan(context.Context, *skills.Record) (bool, error) {
	return false, r.err
}

func newSkillsOpFixtureWithSecrets(t *testing.T, source secret.Source) *skillsOpFixture {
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
		Engine:       engine,
		DefaultRoot:  root,
		SecretSource: source,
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

func TestStageDraftPackageAndStrictCreateValidation(t *testing.T) {
	f := newSkillsOpFixture(t)

	payload := `{
		"name": "csv-clean",
		"description": "Clean CSV columns safely.",
		"instructions": "# CSV Clean\nRun scripts/clean.py on input files.",
		"requested_capabilities": ["shell.execute"],
		"compatibility": "python3 >= 3.10",
		"license": "MIT",
		"scripts": [
			{"path": "clean.py", "content": "#!/usr/bin/env python3\nprint('ok')\n"},
			{"path": "scripts/helper.sh", "content": "#!/bin/sh\necho hi\n"}
		],
		"references": [
			{"path": "guide.md", "content": "# Guide\nUse clean.py carefully.\n"}
		]
	}`
	res, err := f.rig.Registry.Invoke(t.Context(), "skills.create", cliCall(payload, "cli:create-full"))
	if err != nil {
		t.Fatalf("skills.create: %v", err)
	}
	var out struct {
		ID                  string   `json:"id"`
		Name                string   `json:"name"`
		State               string   `json:"state"`
		Digest              string   `json:"digest"`
		Files               []string `json:"files"`
		Scripts             []string `json:"scripts"`
		Requested           []string `json:"requested"`
		AuthoredTaintSource string   `json:"authored_taint_source"`
	}
	if err := json.Unmarshal(res.Data, &out); err != nil {
		t.Fatalf("decode create output: %v", err)
	}
	if out.State != skills.StateQuarantined || out.Name != "csv-clean" || out.Digest == "" {
		t.Fatalf("unexpected create output: %+v", out)
	}
	if !slices.Equal(out.Scripts, []string{"scripts/clean.py", "scripts/helper.sh"}) {
		t.Errorf("scripts = %v", out.Scripts)
	}
	if !slices.Equal(out.Requested, []string{"shell.execute"}) {
		t.Errorf("requested = %v", out.Requested)
	}
	if !slices.Contains(out.Files, "references/guide.md") || !slices.Contains(out.Files, "SKILL.md") {
		t.Errorf("files = %v", out.Files)
	}
	rec, err := f.store.Get(t.Context(), out.ID)
	if err != nil {
		t.Fatalf("store.Get: %v", err)
	}
	if rec.State != skills.StateQuarantined || rec.Granted != "[]" {
		t.Fatalf("record = %+v, want quarantined with empty grants", rec)
	}

	malformedCases := map[string]string{
		"unknown item key":  `{"name":"bad-1","description":"Desc.","scripts":[{"path":"a.sh","content":"echo 1","extra":true}]}`,
		"null item":         `{"name":"bad-2","description":"Desc.","scripts":[null]}`,
		"non-string field":  `{"name":"bad-3","description":"Desc.","scripts":[{"path":123,"content":"echo 1"}]}`,
		"missing content":   `{"name":"bad-4","description":"Desc.","scripts":[{"path":"a.sh"}]}`,
		"empty path":        `{"name":"bad-5","description":"Desc.","scripts":[{"path":"","content":"echo 1"}]}`,
		"traversal path":    `{"name":"bad-6","description":"Desc.","scripts":[{"path":"../evil.sh","content":"echo 1"}]}`,
		"leading slash":     `{"name":"bad-7","description":"Desc.","scripts":[{"path":"/etc/passwd","content":"echo 1"}]}`,
		"backslash path":    `{"name":"bad-8","description":"Desc.","scripts":[{"path":"sub\\a.sh","content":"echo 1"}]}`,
		"case collision":    `{"name":"bad-9","description":"Desc.","scripts":[{"path":"run.sh","content":"echo 1"},{"path":"Run.sh","content":"echo 2"}]}`,
		"oversized content": `{"name":"bad-10","description":"Desc.","scripts":[{"path":"big.sh","content":"` + strings.Repeat("x", (64<<10)+1) + `"}]}`,
	}
	for name, body := range malformedCases {
		t.Run(name, func(t *testing.T) {
			if _, err := f.rig.Registry.Invoke(t.Context(), "skills.create", cliCall(body, "cli:malformed-"+name)); err == nil {
				t.Fatalf("expected error for %s", name)
			}
			var parsed struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal([]byte(body), &parsed)
			if _, err := os.Stat(filepath.Join(f.root, "pending", parsed.Name)); !os.IsNotExist(err) {
				t.Errorf("orphan pending dir left behind for %s", parsed.Name)
			}
		})
	}

	t.Run("rollback removes pending directory when registry upsert fails", func(t *testing.T) {
		failReg := &failingUpsertRegistry{Registry: f.store, err: errors.New("db write failed")}
		engine, err := skills.NewEngine(failReg, &skills.EngineConfig{
			Dirs:                 []string{f.root},
			MaxIndexed:           16,
			MaxInstructionRunes:  16000,
			MaxResourceBytes:     64 << 10,
			ScriptToolName:       "exec",
			ScriptToolCapability: "shell.execute",
			PolicyVersion:        skills.PolicyVersion,
		})
		if err != nil {
			t.Fatalf("NewEngine: %v", err)
		}
		_, err = engine.StageDraftPackage(t.Context(), &skills.DraftSpec{
			Name:        "rollback-skill",
			Description: "Should roll back cleanly.",
			Scripts:     []skills.DraftFile{{Path: "run.sh", Content: "#!/bin/sh\necho hi\n"}},
		}, f.root, nil)
		if err == nil {
			t.Fatal("expected upsert error")
		}
		if _, statErr := os.Stat(filepath.Join(f.root, "pending", "rollback-skill")); !os.IsNotExist(statErr) {
			t.Fatalf("orphan directory remained after failed upsert: %v", statErr)
		}
	})

	t.Run("re-creating rejected draft within retention fails closed", func(t *testing.T) {
		if _, err := f.rig.Registry.Invoke(t.Context(), "skills.reject", cliCall(`{"id":"`+out.ID+`","reason":"not needed"}`, "cli:reject-1")); err != nil {
			t.Fatalf("skills.reject: %v", err)
		}
		_, err := f.rig.Registry.Invoke(t.Context(), "skills.create", cliCall(`{"name":"csv-clean","description":"Retry same name."}`, "cli:create-retry"))
		if err == nil || !strings.Contains(err.Error(), "skill draft already exists") {
			t.Fatalf("retry error = %v, want skill draft already exists", err)
		}
	})

	t.Run("duplicate scope name digest rolls back pending dir when row already exists", func(t *testing.T) {
		first, err := f.engine.StageDraftPackage(t.Context(), &skills.DraftSpec{
			Name:        "dup-digest",
			Description: "Identical package.",
		}, f.root, nil)
		if err != nil {
			t.Fatalf("first StageDraftPackage: %v", err)
		}
		if err := os.RemoveAll(filepath.Join(f.root, "pending", "dup-digest")); err != nil {
			t.Fatalf("remove first pending dir: %v", err)
		}
		if _, err := f.engine.StageDraftPackage(t.Context(), &skills.DraftSpec{
			Name:        "dup-digest",
			Description: "Identical package.",
		}, f.root, nil); !fault.HasCode(err, skills.ErrorCodeInvalidArgument) || !strings.Contains(err.Error(), "skill draft already exists") {
			t.Fatalf("duplicate digest error = %v, want invalid_argument skill draft already exists", err)
		}
		if _, statErr := os.Stat(filepath.Join(f.root, "pending", "dup-digest")); !os.IsNotExist(statErr) {
			t.Fatalf("orphan pending dir remained after duplicate digest: %v", statErr)
		}
		if _, err := f.store.Get(t.Context(), first.ID); err != nil {
			t.Fatalf("original record missing: %v", err)
		}
	})

	t.Run("exact maxInstr instructions lacking trailing newline rejected before disk write", func(t *testing.T) {
		exactMax := strings.Repeat("a", 16000)
		_, err := f.engine.StageDraftPackage(t.Context(), &skills.DraftSpec{
			Name:         "exact-max-instr",
			Description:  "Boundary check.",
			Instructions: exactMax,
		}, f.root, nil)
		if !fault.HasCode(err, skills.ErrorCodeInvalidArgument) {
			t.Fatalf("exact maxInstr without newline error = %v, want %q", err, skills.ErrorCodeInvalidArgument)
		}
		if _, statErr := os.Stat(filepath.Join(f.root, "pending", "exact-max-instr")); !os.IsNotExist(statErr) {
			t.Fatalf("pending dir created for over-limit normalized instructions: %v", statErr)
		}
	})
}

func TestStageDraftPackageSecretScreening(t *testing.T) {
	const vaultSecret = "vault-token-super-secret-987654321"
	const awsKey = "AKIAIOSFODNN7EXAMPLE"
	f := newSkillsOpFixtureWithSecrets(t, stubSecretSource{screen: stubSecretScreen{needle: vaultSecret}})

	cases := []struct {
		name    string
		payload string
		secret  string
	}{
		{
			name:    "aws key in script",
			payload: `{"name":"leak-1","description":"Safe desc.","scripts":[{"path":"run.sh","content":"echo ` + awsKey + `"}]}`,
			secret:  awsKey,
		},
		{
			name:    "vault secret in instructions",
			payload: `{"name":"leak-2","description":"Safe desc.","instructions":"Use ` + vaultSecret + ` to auth."}`,
			secret:  vaultSecret,
		},
		{
			name:    "vault secret in references",
			payload: `{"name":"leak-3","description":"Safe desc.","references":[{"path":"doc.md","content":"Token: ` + vaultSecret + `"}]}`,
			secret:  vaultSecret,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.rig.Registry.Invoke(t.Context(), "skills.create", cliCall(tc.payload, "cli:"+tc.name))
			if err == nil {
				t.Fatalf("expected secret screening failure for %s", tc.name)
			}
			if !fault.HasCode(err, skills.ErrorCodeSkillInvalid) {
				t.Errorf("error = %v, want %q", err, skills.ErrorCodeSkillInvalid)
			}
			if strings.Contains(err.Error(), tc.secret) {
				t.Errorf("error leaked secret: %v", err)
			}
		})
	}

	failFix := newSkillsOpFixtureWithSecrets(t, stubSecretSource{err: errors.New("vault unavailable")})
	_, err := failFix.rig.Registry.Invoke(t.Context(), "skills.create", cliCall(`{"name":"no-vault","description":"Desc."}`, "cli:no-vault"))
	if !fault.HasCode(err, skills.ErrorCodeSkillUnavailable) {
		t.Fatalf("snapshot error = %v, want %q", err, skills.ErrorCodeSkillUnavailable)
	}
}

func TestOriginPendingRestartDurabilityAndTamperResistance(t *testing.T) {
	f := newSkillsOpFixture(t)
	created, err := f.engine.StageDraftPackage(t.Context(), &skills.DraftSpec{
		Name:                  "durable-pending",
		Description:           "Survives restart.",
		RequestedCapabilities: []string{"shell.execute"},
		Scripts:               []skills.DraftFile{{Path: "run.sh", Content: "#!/bin/sh\necho ok\n"}},
	}, f.root, nil)
	if err != nil {
		t.Fatalf("StageDraftPackage: %v", err)
	}
	if _, err := f.engine.Accept(t.Context(), created.ID, created.Digest, []string{"shell.execute"}); err != nil {
		t.Fatalf("Accept: %v", err)
	}

	restarted, err := skills.NewEngine(f.store, &skills.EngineConfig{
		Dirs:                 []string{f.root},
		MaxIndexed:           64,
		MaxInstructionRunes:  16000,
		MaxResourceBytes:     64 << 10,
		ScriptToolName:       "exec",
		ScriptToolCapability: "shell.execute",
		PolicyVersion:        skills.PolicyVersion,
	})
	if err != nil {
		t.Fatalf("NewEngine(restarted): %v", err)
	}
	if err := restarted.Refresh(t.Context()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	allRecords, err := f.store.ListAll(t.Context(), 64)
	if err != nil {
		t.Fatalf("ListAll: %v", err)
	}
	for _, rec := range allRecords {
		if rec.Name == "pending" {
			t.Fatalf("pending directory was mis-scanned as a skill: %+v", rec)
		}
	}
	indexed := restarted.Catalog()
	if len(indexed) != 1 || indexed[0].ID != created.ID {
		t.Fatalf("restarted index = %+v, want [%s]", indexed, created.ID)
	}

	scriptPath := filepath.Join(f.root, "pending", "durable-pending", "scripts", "run.sh")
	if err := os.WriteFile(scriptPath, []byte("#!/bin/sh\necho tampered\n"), 0o600); err != nil {
		t.Fatalf("tamper script: %v", err)
	}
	if err := restarted.Refresh(t.Context()); err != nil {
		t.Fatalf("Refresh after tamper: %v", err)
	}
	if got := restarted.Catalog(); len(got) != 0 {
		t.Fatalf("tampered pending skill remained indexed: %+v", got)
	}
}

func TestTaintProvenanceParityReviewTransparencyAndFindingRefusal(t *testing.T) {
	f := newSkillsOpFixture(t)
	ctx := t.Context()

	longPy := "#!/usr/bin/env python3\n" + strings.Repeat("x = 1\n", 900)
	longCreate, err := f.rig.Registry.Invoke(ctx, "skills.create", cliCall(`{
		"name": "long-script-review",
		"description": "Tests truncated preview.",
		"scripts": [{"path": "long.py", "content": `+mustJSON(t, longPy)+`}]
	}`, "cli:create-long"))
	if err != nil {
		t.Fatalf("skills.create(long): %v", err)
	}
	var longCreated struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(longCreate.Data, &longCreated); err != nil {
		t.Fatalf("decode long create: %v", err)
	}
	longReview, err := f.rig.Registry.Invoke(ctx, "skills.review", cliCall(`{"id":"`+longCreated.ID+`"}`, "cli:review-long"))
	if err != nil {
		t.Fatalf("skills.review(long): %v", err)
	}
	var longReviewed struct {
		ScriptDetails []skills.ScriptInfo `json:"script_details"`
	}
	if err := json.Unmarshal(longReview.Data, &longReviewed); err != nil {
		t.Fatalf("decode long review: %v", err)
	}
	if len(longReviewed.ScriptDetails) != 1 {
		t.Fatalf("long script_details = %+v, want 1", longReviewed.ScriptDetails)
	}
	if py := longReviewed.ScriptDetails[0]; py.Interpreter != "python3" || len(py.SHA256) != 64 || len(py.Preview) > 4096 || !strings.HasSuffix(py.Preview, "...[truncated]") {
		t.Errorf("unexpected long.py detail: %+v", py)
	}

	createPayload := `{
		"name": "tainted-tool",
		"description": "Authored during tainted turn.",
		"requested_capabilities": ["shell.execute"],
		"scripts": [
			{"path": "clean.py", "content": "#!/usr/bin/env python3\nprint('ok')\n"},
			{"path": "run.mjs", "content": "console.log('ok')\n"},
			{"path": "bad.pl", "content": "#!/usr/bin/perl\nprint 1;\n"}
		]
	}`
	createReq := operationtest.RequestFor("aura_skills_create", json.RawMessage(createPayload), "agent:create-tainted")
	createReq.Tainted = true
	createReq.TaintSource = "web_fetch"
	createOutcome := f.rig.Execute(ctx, createReq)
	if createOutcome.Err != nil || createOutcome.Class != toolbroker.ResultOK {
		t.Fatalf("aura_skills_create = %+v", createOutcome)
	}
	var created struct {
		ID                  string `json:"id"`
		Digest              string `json:"digest"`
		AuthoredTaintSource string `json:"authored_taint_source"`
	}
	if err := json.Unmarshal([]byte(createOutcome.Output), &created); err != nil {
		t.Fatalf("decode create: %v (%s)", err, createOutcome.Output)
	}
	if created.AuthoredTaintSource != "web_fetch" {
		t.Fatalf("authored_taint_source = %q, want web_fetch", created.AuthoredTaintSource)
	}

	reviewRes, err := f.rig.Registry.Invoke(ctx, "skills.review", cliCall(`{"id":"`+created.ID+`"}`, "cli:review-1"))
	if err != nil {
		t.Fatalf("skills.review: %v", err)
	}
	var reviewed struct {
		AuthoredTaintSource string              `json:"authored_taint_source"`
		ScriptDetails       []skills.ScriptInfo `json:"script_details"`
	}
	if err := json.Unmarshal(reviewRes.Data, &reviewed); err != nil {
		t.Fatalf("decode review: %v", err)
	}
	if reviewed.AuthoredTaintSource != "web_fetch" {
		t.Fatalf("review authored_taint_source = %q, want web_fetch", reviewed.AuthoredTaintSource)
	}
	if len(reviewed.ScriptDetails) != 3 {
		t.Fatalf("script_details = %+v, want 3", reviewed.ScriptDetails)
	}
	byPath := map[string]skills.ScriptInfo{}
	for _, sd := range reviewed.ScriptDetails {
		byPath[sd.Path] = sd
	}
	if py := byPath["scripts/clean.py"]; py.Interpreter != "python3" || len(py.SHA256) != 64 || !strings.Contains(py.Preview, "print('ok')") {
		t.Errorf("unexpected clean.py detail: %+v", py)
	}
	if js := byPath["scripts/run.mjs"]; js.Interpreter != "node" || len(js.SHA256) != 64 {
		t.Errorf("unexpected run.mjs detail: %+v", js)
	}
	if pl := byPath["scripts/bad.pl"]; pl.Interpreter != "unsupported" {
		t.Errorf("unexpected bad.pl detail: %+v", pl)
	}

	acceptInput := `{"id":"` + created.ID + `","digest":"` + created.Digest + `","grant":["shell.execute"]}`
	cliPreviewTainted, err := f.rig.Registry.Preview(ctx, "skills.accept", cliCall(acceptInput, "cli:preview-inspect"))
	if err != nil {
		t.Fatalf("Preview(inspect): %v", err)
	}
	joined := strings.Join(cliPreviewTainted.Lines, "\n")
	if !strings.Contains(joined, "authored under taint: web_fetch") {
		t.Errorf("preview missing authored taint provenance line:\n%s", joined)
	}
	if !strings.Contains(joined, "script: scripts/clean.py (sha256:") || !strings.Contains(joined, ", python3)") {
		t.Errorf("preview missing script digest/interpreter:\n%s", joined)
	}

	agentAcceptReq := operationtest.RequestFor("aura_skills_accept", json.RawMessage(acceptInput), "agent:accept-clean-turn")
	agentAcceptReq.TrustGrantOrdinal = 1
	agentAcceptOutcome := f.rig.Execute(ctx, agentAcceptReq)
	if agentAcceptOutcome.Err != nil || agentAcceptOutcome.Class != toolbroker.ResultOK {
		t.Fatalf("aura_skills_accept(clean turn on tainted draft) = %+v", agentAcceptOutcome)
	}
	var accepted struct {
		AcceptedTaintSource string `json:"accepted_taint_source"`
	}
	if err := json.Unmarshal([]byte(agentAcceptOutcome.Output), &accepted); err != nil {
		t.Fatalf("decode accept: %v (%s)", err, agentAcceptOutcome.Output)
	}
	if accepted.AcceptedTaintSource != "web_fetch" {
		t.Fatalf("agent accept recorded accepted_taint_source = %q, want web_fetch", accepted.AcceptedTaintSource)
	}

	create2Req := operationtest.RequestFor("aura_skills_create", json.RawMessage(`{"name":"tainted-cli-accept","description":"Accepted via CLI."}`), "agent:create-tainted-2")
	create2Req.Tainted = true
	create2Req.TaintSource = "web_fetch"
	create2Outcome := f.rig.Execute(ctx, create2Req)
	if create2Outcome.Err != nil || create2Outcome.Class != toolbroker.ResultOK {
		t.Fatalf("aura_skills_create #2 = %+v", create2Outcome)
	}
	var created2 struct {
		ID     string `json:"id"`
		Digest string `json:"digest"`
	}
	if err := json.Unmarshal([]byte(create2Outcome.Output), &created2); err != nil {
		t.Fatalf("decode create #2: %v", err)
	}
	cliAcceptInput := `{"id":"` + created2.ID + `","digest":"` + created2.Digest + `"}`
	cliPreview, err := f.rig.Registry.Preview(ctx, "skills.accept", cliCall(cliAcceptInput, "cli:preview-2"))
	if err != nil {
		t.Fatalf("Preview(CLI): %v", err)
	}
	cliAccept := cliCall(cliAcceptInput, "cli:accept-2")
	cliAccept.PreviewDigest = cliPreview.Digest
	cliAccept.Confirmation = cliPreview.Code
	cliAcceptedRes, err := f.rig.Registry.Invoke(ctx, "skills.accept", cliAccept)
	if err != nil {
		t.Fatalf("Invoke(CLI accept): %v", err)
	}
	var cliAccepted struct {
		AcceptedTaintSource string `json:"accepted_taint_source"`
	}
	if err := json.Unmarshal(cliAcceptedRes.Data, &cliAccepted); err != nil {
		t.Fatalf("decode CLI accept: %v", err)
	}
	if cliAccepted.AcceptedTaintSource != "" {
		t.Fatalf("CLI accept recorded accepted_taint_source = %q, want empty", cliAccepted.AcceptedTaintSource)
	}
	rec2, err := f.store.Get(ctx, created2.ID)
	if err != nil {
		t.Fatalf("store.Get #2: %v", err)
	}
	if !strings.Contains(rec2.Origin, `"authored_taint_source":"web_fetch"`) {
		t.Errorf("origin lost immutable authored_taint_source: %s", rec2.Origin)
	}

	t.Run("accept refuses quarantined package with findings", func(t *testing.T) {
		badDir := filepath.Join(f.root, "broken-skill")
		if err := os.MkdirAll(badDir, 0o700); err != nil {
			t.Fatalf("mkdir broken: %v", err)
		}
		if err := os.WriteFile(filepath.Join(badDir, "README.md"), []byte("no SKILL.md"), 0o600); err != nil {
			t.Fatalf("write broken: %v", err)
		}
		summary, findings, err := skills.RegisterScan(ctx, f.store, badDir, "skills")
		if err != nil || len(findings) == 0 {
			t.Fatalf("RegisterScan = %+v, findings=%v, err=%v", summary, findings, err)
		}
		badAccept := `{"id":"` + summary.ID + `","digest":"` + summary.Digest + `"}`
		if _, err := f.rig.Registry.Preview(ctx, "skills.accept", cliCall(badAccept, "cli:bad-preview")); !fault.HasCode(err, skills.ErrorCodeSkillInvalid) {
			t.Errorf("Preview(findings) = %v, want %q", err, skills.ErrorCodeSkillInvalid)
		}
		if _, err := f.rig.Registry.Invoke(ctx, "skills.accept", cliCall(badAccept, "cli:bad-accept")); !fault.HasCode(err, skills.ErrorCodeSkillInvalid) {
			t.Errorf("Invoke(findings) = %v, want %q", err, skills.ErrorCodeSkillInvalid)
		}
	})
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(b)
}
