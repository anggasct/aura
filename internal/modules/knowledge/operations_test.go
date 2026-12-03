package knowledge_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/knowledge/knowledgetest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const otherSessionID = "session-2"

type opsRig struct {
	*operationtest.Rig
	kb        *knowledgetest.Rig
	workspace string
	artifacts storage.ArtifactStore
	calls     int
	attached  string
}

func newOpsRig(t *testing.T) *opsRig {
	t.Helper()
	return newOpsRigAnswering(t, nil)
}

func newOpsRigAnswering(t *testing.T, answer func(ctx context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error)) *opsRig {
	t.Helper()
	db := operationtest.OpenDatabase(t, knowledge.Schema())
	now := time.Now().UTC()
	if err := turnstore.NewSessionService(db).Create(t.Context(), &turn.Session{ID: otherSessionID, OwnerID: operationtest.OwnerID, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("create the second session: %v", err)
	}
	kb := knowledgetest.NewRig(t, db)
	operations, err := knowledge.NewOperations(&knowledge.OperationDeps{Service: kb.Service})
	if err != nil {
		t.Fatalf("NewOperations: %v", err)
	}
	workspace := t.TempDir()
	artifacts := storage.NewArtifactStore(db, t.TempDir(), 1<<30)
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{knowledge.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return operations.Bindings() },
		Files:    &operation.FileDeps{Workspace: workspace, Artifacts: artifacts},

		AnswerCards: answer,
	})
	return &opsRig{Rig: rig, kb: kb, workspace: workspace, artifacts: artifacts}
}

func (r *opsRig) key(label string) string {
	r.calls++
	return "ops-" + label + "-" + strconv.Itoa(r.calls)
}

func (r *opsRig) tool(id, input string) operationtest.Outcome {
	return r.Execute(context.Background(), operationtest.RequestFor(operation.ToolName(id), json.RawMessage(input), r.key(id)))
}

func (r *opsRig) invoke(t *testing.T, surface operation.Surface, id, input string) (operation.Result, error) {
	t.Helper()
	call := &operation.Call{
		Caller: operation.Caller{Surface: surface, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, SessionID: operationtest.SessionID, Direct: true},
		Input:  json.RawMessage(input),
	}
	if surface != operation.SurfaceCLI {
		call.IdempotencyKey = r.key(id)
		call.RequestDigest = operation.Digest(call.Input)
	}
	return r.Registry.Invoke(t.Context(), id, call)
}

func (r *opsRig) attach(t *testing.T, session, name, mediaType, body string) string {
	t.Helper()
	ref, err := r.artifacts.Put(t.Context(), strings.NewReader(body), &storage.ArtifactMetadata{
		ID: "art-" + strconv.Itoa(r.calls+100), SessionID: session, Filename: name, MediaType: mediaType,
	})
	r.calls++
	if err != nil {
		t.Fatalf("store the attachment: %v", err)
	}
	r.attached = ref.ID
	return ref.ID
}

func (r *opsRig) writeWorkspaceFile(t *testing.T, name, body string) {
	t.Helper()
	target := filepath.Join(r.workspace, name)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatalf("create the directory: %v", err)
	}
	if err := os.WriteFile(target, []byte(body), 0o600); err != nil {
		t.Fatalf("write the file: %v", err)
	}
}

func (r *opsRig) sources(t *testing.T) []knowledge.SourceRecord {
	t.Helper()
	detail, err := r.kb.Service.Show(t.Context(), knowledgetest.Collection)
	if fault.HasCode(err, knowledge.ErrorCodeSourceNotFound) {
		return nil
	}
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	return detail.Sources
}

func seedSource(t *testing.T, rig *opsRig) {
	t.Helper()
	prepared, err := rig.kb.Service.PrepareURL(t.Context(), knowledgetest.Collection, knowledgetest.PageURL)
	if err != nil {
		t.Fatalf("PrepareURL: %v", err)
	}
	if _, err := rig.kb.Service.Write(t.Context(), knowledge.ActionAdd, prepared); err != nil {
		t.Fatalf("Write: %v", err)
	}
}

func TestCatalogIsValid(t *testing.T) {
	if err := operation.ValidateCatalogs([]operation.Catalog{knowledge.Catalog()}); err != nil {
		t.Fatalf("ValidateCatalogs: %v", err)
	}
}

type knowledgeAddCase struct {
	name     string
	run      func(t *testing.T, rig *opsRig) error
	wantURI  func(rig *opsRig) string
	wantKind string
}

func TestKnowledgeAddSourcesBySurface(t *testing.T) {
	const documentBody = "# Policy\nRefunds are issued within thirty days.\n"
	var hostPath string
	cases := []knowledgeAddCase{
		{
			name: "the CLI reads a host path",
			run: func(t *testing.T, rig *opsRig) error {
				hostPath = filepath.Join(t.TempDir(), "policy.md")
				if err := os.WriteFile(hostPath, []byte(documentBody), 0o600); err != nil {
					t.Fatal(err)
				}
				_, err := rig.invoke(t, operation.SurfaceCLI, "kb.add", `{"collection":"support","source":`+quote(hostPath)+`}`)
				return err
			},
			wantURI:  func(*opsRig) string { return hostPath },
			wantKind: knowledge.SourceKindFile,
		},
		{
			name: "the CLI fetches an https URL",
			run: func(t *testing.T, rig *opsRig) error {
				_, err := rig.invoke(t, operation.SurfaceCLI, "kb.add", `{"collection":"support","source":"`+knowledgetest.PageURL+`"}`)
				return err
			},
			wantURI:  func(*opsRig) string { return knowledgetest.PageURL },
			wantKind: knowledge.SourceKindURL,
		},
		{
			name: "chat fetches an https URL",
			run: func(t *testing.T, rig *opsRig) error {
				_, err := rig.invoke(t, operation.SurfaceChat, "kb.add", `{"collection":"support","url":"`+knowledgetest.PageURL+`"}`)
				return err
			},
			wantURI:  func(*opsRig) string { return knowledgetest.PageURL },
			wantKind: knowledge.SourceKindURL,
		},
		{
			name: "the agent fetches an https URL",
			run: func(t *testing.T, rig *opsRig) error {
				return requireOK(rig.tool("kb.add", `{"collection":"support","source":"`+knowledgetest.PageURL+`"}`))
			},
			wantURI:  func(*opsRig) string { return knowledgetest.PageURL },
			wantKind: knowledge.SourceKindURL,
		},
		{
			name: "the agent reads an attachment of its session",
			run: func(t *testing.T, rig *opsRig) error {
				id := rig.attach(t, operationtest.SessionID, "policy.md", "text/markdown; charset=utf-8", documentBody)
				return requireOK(rig.tool("kb.add", `{"collection":"support","source":"artifact:`+id+`"}`))
			},
			wantURI:  func(rig *opsRig) string { return "artifact:" + rig.attached },
			wantKind: knowledge.SourceKindFile,
		},
	}
	cases = append(cases, workspaceAddCases(documentBody)...)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newOpsRig(t)

			if err := tc.run(t, rig); err != nil {
				t.Fatalf("add: %v", err)
			}

			sources := rig.sources(t)
			if len(sources) != 1 || sources[0].Kind != tc.wantKind || sources[0].Chunks == 0 {
				t.Fatalf("sources = %+v, want one %s source with chunks", sources, tc.wantKind)
			}
			if want := tc.wantURI; want != nil && want(rig) != "" && sources[0].URI != want(rig) {
				t.Errorf("stored address = %q, want %q", sources[0].URI, want(rig))
			}
			if actions := rig.kb.Ledger.Actions(); len(actions) != 1 || actions[0].Action != knowledge.ActionAdd {
				t.Errorf("owner actions = %+v, want one add", actions)
			}
		})
	}
}

func quote(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func requireOK(outcome operationtest.Outcome) error {
	if outcome.Class != toolbroker.ResultOK {
		return outcomeError(outcome)
	}
	return nil
}

type outcomeError operationtest.Outcome

func (o outcomeError) Error() string {
	if o.Err != nil {
		return string(o.Class) + ": " + o.Err.Error()
	}
	return string(o.Class) + ": " + o.Output
}

type agentSourceRefusalCase struct {
	name      string
	source    func(t *testing.T, rig *opsRig) string
	wantClass toolbroker.ResultClass
	wantCode  string
}

func TestAgentSourcesStayInWorkspaceAndSession(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside-secret.md")
	if err := os.WriteFile(outside, []byte("# Secret\nnot for the index\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := append(workspaceSourceRefusalCases(outside),
		agentSourceRefusalCase{
			name: "an attachment of another session",
			source: func(t *testing.T, rig *opsRig) string {
				return "artifact:" + rig.attach(t, otherSessionID, "policy.md", "text/markdown", "# Policy\nother session\n")
			},
			wantClass: toolbroker.ResultExecutionFailed,
			wantCode:  "source_unavailable",
		},
		agentSourceRefusalCase{
			name:      "an unknown attachment",
			source:    func(*testing.T, *opsRig) string { return "artifact:art-0000000000000000" },
			wantClass: toolbroker.ResultExecutionFailed,
			wantCode:  "source_unavailable",
		},
		agentSourceRefusalCase{
			name:      "an attachment id that is too long",
			source:    func(*testing.T, *opsRig) string { return "artifact:" + strings.Repeat("a", 200) },
			wantClass: toolbroker.ResultExecutionFailed,
			wantCode:  "source_unavailable",
		},
		agentSourceRefusalCase{
			name:      "a plain http URL",
			source:    func(*testing.T, *opsRig) string { return "http://docs.example.test/refunds" },
			wantClass: toolbroker.ResultExecutionFailed,
		},
	)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newOpsRig(t)
			source := tc.source(t, rig)

			outcome := rig.tool("kb.add", `{"collection":"support","source":`+quote(source)+`}`)

			if outcome.Class != tc.wantClass {
				t.Fatalf("outcome = %+v, want %s", outcome, tc.wantClass)
			}
			if tc.wantCode != "" && (outcome.Err == nil || !strings.Contains(outcome.Err.Error(), tc.wantCode)) {
				t.Errorf("error = %v, want the code %s", outcome.Err, tc.wantCode)
			}
			if outcome.Err != nil && (strings.Contains(outcome.Err.Error(), outside) || strings.Contains(outcome.Err.Error(), rig.workspace)) {
				t.Errorf("error %q names a host path", outcome.Err)
			}
			if sources := rig.sources(t); len(sources) != 0 || rig.kb.Site.Fetches() != 0 {
				t.Errorf("sources %+v fetches %d, want nothing stored or fetched", sources, rig.kb.Site.Fetches())
			}
		})
	}
}

func TestAgentAttachmentOfAnUnsupportedTypeIsRefused(t *testing.T) {
	cases := []struct {
		name      string
		mediaType string
		body      string
		wantCode  knowledge.ErrorCode
	}{
		{name: "a PDF", mediaType: "application/pdf", body: "%PDF-1.7 not text", wantCode: knowledge.ErrorCodeSourceUnsupported},
		{name: "audio", mediaType: "audio/ogg", body: "OggS", wantCode: knowledge.ErrorCodeSourceUnsupported},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newOpsRig(t)
			id := rig.attach(t, operationtest.SessionID, "upload.bin", tc.mediaType, tc.body)

			outcome := rig.tool("kb.add", `{"collection":"support","source":"artifact:`+id+`"}`)

			if outcome.Class != toolbroker.ResultExecutionFailed || outcome.Err == nil || !strings.Contains(outcome.Err.Error(), string(tc.wantCode)) {
				t.Fatalf("outcome = %+v, want %s", outcome, tc.wantCode)
			}
			if sources := rig.sources(t); len(sources) != 0 {
				t.Errorf("sources = %+v, want none", sources)
			}
		})
	}
}

func TestKnowledgeOperationsWriteOnlyInsideCommit(t *testing.T) {
	const byCollection = `{"collection":"support"}`
	const bySource = `{"collection":"support","source":"` + knowledgetest.PageURL + `"}`
	cases := []struct {
		name  string
		id    string
		input string
		seed  bool
	}{
		{name: "add", id: "kb.add", input: `{"collection":"support","url":"` + knowledgetest.PageURL + `"}`},
		{name: "refresh", id: "kb.refresh", input: byCollection, seed: true},
		{name: "remove", id: "kb.remove", input: bySource, seed: true},
		{name: "unembed", id: "kb.unembed", input: byCollection, seed: true},
		{name: "untrust", id: "kb.untrust", input: byCollection, seed: true},
		{name: "list", id: "kb.list", input: `{}`, seed: true},
		{name: "show", id: "kb.show", input: byCollection, seed: true},
		{name: "check", id: "kb.check", input: `{}`, seed: true},
		{name: "rebuild", id: "kb.rebuild", input: `{}`, seed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newOpsRig(t)
			if tc.seed {
				seedSource(t, rig)
			}

			operationtest.RequireWritesOnlyInCommit(t, &operationtest.WriteProbe{
				Registry: rig.Registry, DB: rig.DB, ID: tc.id, Input: json.RawMessage(tc.input),
				Outside:  func() string { return strconv.Itoa(rig.kb.Provider.Sent()) },
				Recorded: withoutPostCommitFacts,
			})
		})
	}
}

func TestKnowledgeWritesRollBackWhenTheOwnerActionCannotBeRecorded(t *testing.T) {
	cases := []struct {
		name  string
		id    string
		input string
		seed  bool
		trust bool
	}{
		{name: "add", id: "kb.add", input: `{"collection":"support","url":"` + knowledgetest.PageURL + `"}`},
		{name: "remove", id: "kb.remove", input: `{"collection":"support","source":"` + knowledgetest.PageURL + `"}`, seed: true},
		{name: "untrust", id: "kb.untrust", input: `{"collection":"support"}`, seed: true, trust: true},
		{name: "rebuild", id: "kb.rebuild", input: `{}`, seed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rig := newOpsRig(t)
			if tc.seed {
				seedSource(t, rig)
			}
			if tc.trust {
				rig.trustCollection(t, knowledgetest.Collection)
			}
			var corruptedRowID int64
			if tc.id == "kb.rebuild" {
				if err := rig.DB.QueryRowContext(t.Context(), `SELECT rowid FROM kb_chunk LIMIT 1`).Scan(&corruptedRowID); err != nil {
					t.Fatalf("read chunk for rebuild rollback test: %v", err)
				}
				if _, err := rig.DB.ExecContext(t.Context(), `UPDATE kb_chunk SET scope = 'bad-scope' WHERE rowid = ?`, corruptedRowID); err != nil {
					t.Fatalf("corrupt scope for rebuild rollback test: %v", err)
				}
			}
			before := len(rig.sources(t))
			rig.kb.Ledger.FailWith(errors.New("event store unavailable"))

			_, err := rig.invoke(t, operation.SurfaceChat, tc.id, tc.input)

			if err == nil {
				t.Fatal("the call succeeded although its owner action could not be recorded")
			}
			if after := len(rig.sources(t)); after != before {
				t.Errorf("sources went from %d to %d, want the write rolled back", before, after)
			}
			if tc.id == "kb.rebuild" {
				var gotScope string
				if err := rig.DB.QueryRowContext(t.Context(), `SELECT scope FROM kb_chunk WHERE rowid = ?`, corruptedRowID).Scan(&gotScope); err != nil {
					t.Fatalf("read scope after rolled-back rebuild: %v", err)
				}
				if gotScope != "bad-scope" {
					t.Errorf("chunk scope after rolled-back rebuild = %q, want bad-scope preserved", gotScope)
				}
			}
			if tc.trust {
				detail, showErr := rig.kb.Service.Show(t.Context(), knowledgetest.Collection)
				if showErr != nil {
					t.Fatalf("Show after rolled-back untrust: %v", showErr)
				}
				if detail.Trust != knowledge.TrustTrusted || detail.TrustedAt == nil {
					t.Errorf("collection trust after rolled-back untrust = %q (trusted_at=%v), want trusted", detail.Trust, detail.TrustedAt)
				}
				for i := range detail.Sources {
					if !detail.Sources[i].Vouched() {
						t.Errorf("source %d lost vouching after rolled-back untrust: %+v", i, detail.Sources[i])
					}
				}
			}
		})
	}
}

func TestKnowledgeEmbedRepeatedSendsNothingAndChangesNothing(t *testing.T) {
	rig := newOpsRig(t)
	seedSource(t, rig)
	if _, err := rig.invoke(t, operation.SurfaceChat, "kb.embed", `{"collection":"support"}`); err != nil {
		t.Fatalf("first embed: %v", err)
	}
	before, sent := operationtest.Snapshot(t, rig.DB), rig.kb.Provider.Sent()

	again, err := rig.invoke(t, operation.SurfaceChat, "kb.embed", `{"collection":"support"}`)

	if err != nil || !strings.Contains(string(again.Data), `"sent":0`) {
		t.Fatalf("repeated embed = %s, %v, want nothing sent", again.Data, err)
	}
	if rig.kb.Provider.Sent() != sent || operationtest.Snapshot(t, rig.DB) != before {
		t.Error("a repeated embed sent text or changed the database")
	}
}

func TestKnowledgeOperationCards(t *testing.T) {
	t.Run("embed names the destination and the chunk count", func(t *testing.T) {
		rig := newOpsRig(t)
		seedSource(t, rig)

		outcome := rig.tool("kb.embed", `{"collection":"support"}`)

		if outcome.Class != toolbroker.ResultOK {
			t.Fatalf("outcome = %+v, want ok", outcome)
		}
		cards := rig.Prompts()
		if len(cards) != 1 {
			t.Fatalf("cards = %d, want 1", len(cards))
		}
		for _, want := range []string{"would send 2 of 2 chunks", "destination: embeddings.example.test:443 (text leaves this host)", "model test-model at 3 dimensions"} {
			if !strings.Contains(cards[0].Arguments, want) {
				t.Errorf("the card lacks %q:\n%s", want, cards[0].Arguments)
			}
		}
		if rig.kb.Provider.Sent() != 2 {
			t.Errorf("chunks sent = %d, want 2", rig.kb.Provider.Sent())
		}
		if !cards[0].Network {
			t.Error("the embed card says no network although the chunks go to the provider")
		}
	})
	t.Run("remove lists what it deletes", func(t *testing.T) {
		rig := newOpsRig(t)
		seedSource(t, rig)

		outcome := rig.tool("kb.remove", `{"collection":"support","source":"`+knowledgetest.PageURL+`"}`)

		if outcome.Class != toolbroker.ResultOK {
			t.Fatalf("outcome = %+v, want ok", outcome)
		}
		cards := rig.Prompts()
		if len(cards) != 1 || !strings.Contains(cards[0].Arguments, "Deletes:") || !strings.Contains(cards[0].Arguments, "would remove 2 chunks of the source "+knowledgetest.PageURL) {
			t.Fatalf("cards = %+v, want one listing the removal under Deletes:", cards)
		}
		if sources := rig.sources(t); len(sources) != 0 {
			t.Errorf("sources = %+v, want the source removed", sources)
		}
	})
}

func TestDestructiveApplyBindsPreviewDigest(t *testing.T) {
	rig := newOpsRig(t)
	seedSource(t, rig)
	input := `{"collection":"support","source":"` + knowledgetest.PageURL + `"}`
	owner := operation.Caller{Surface: operation.SurfaceChat, PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, SessionID: operationtest.SessionID, Direct: true}
	preview, err := rig.Registry.Preview(t.Context(), "kb.remove", &operation.Call{Caller: owner, Input: json.RawMessage(input)})
	if err != nil || preview.Digest == "" || len(preview.Lines) == 0 {
		t.Fatalf("Preview = %+v, %v", preview, err)
	}
	rig.kb.Site.Serve("text/markdown", "# Refunds\nRefunds are now issued within sixty days.\n\n# Shipping\nShipping takes five days.\n\n# Returns\nReturns are free.\n")
	prepared, err := rig.kb.Service.PrepareURL(t.Context(), knowledgetest.Collection, knowledgetest.PageURL)
	if err != nil {
		t.Fatalf("PrepareURL: %v", err)
	}
	if _, err := rig.kb.Service.Write(t.Context(), knowledge.ActionRefresh, prepared); err != nil {
		t.Fatalf("Write: %v", err)
	}

	_, err = rig.Registry.Invoke(t.Context(), "kb.remove", &operation.Call{
		Caller: owner, Input: json.RawMessage(input), IdempotencyKey: "remove-1", RequestDigest: operation.Digest(json.RawMessage(input)), PreviewDigest: preview.Digest,
	})

	if !fault.HasCode(err, operation.ErrorCodePreviewStale) {
		t.Fatalf("Invoke = %v, want %s", err, operation.ErrorCodePreviewStale)
	}
	if sources := rig.sources(t); len(sources) != 1 {
		t.Errorf("sources = %+v, want the source kept after the stale apply", sources)
	}
}

func withoutPostCommitFacts(live json.RawMessage) json.RawMessage {
	var data map[string]json.RawMessage
	if err := json.Unmarshal(live, &data); err != nil {
		return live
	}
	delete(data, "wal_truncated")
	kept, err := json.Marshal(data)
	if err != nil {
		return live
	}
	return kept
}

func TestKnowledgeRebuildRepairsCorruptFTSAndMismatchedScope(t *testing.T) {
	rig := newOpsRig(t)
	seedSource(t, rig)

	if _, err := rig.invoke(t, operation.SurfaceAgent, "kb.rebuild", `{}`); err == nil {
		t.Fatal("kb.rebuild succeeded on agent surface, want ExposureOwner denial")
	}

	var rowid int64
	var content, heading string
	if err := rig.DB.QueryRowContext(t.Context(), `SELECT rowid, content, COALESCE(heading, '') FROM kb_chunk LIMIT 1`).Scan(&rowid, &content, &heading); err != nil {
		t.Fatalf("read chunk: %v", err)
	}
	if _, err := rig.DB.ExecContext(t.Context(), `UPDATE kb_chunk SET scope = 'bad-scope' WHERE rowid = ?`, rowid); err != nil {
		t.Fatalf("corrupt chunk scope: %v", err)
	}
	if _, err := rig.DB.ExecContext(t.Context(),
		`INSERT INTO kb_chunk_fts(kb_chunk_fts, rowid, content, heading, scope) VALUES ('delete', ?, ?, ?, 'bad-scope')`,
		rowid, content, heading,
	); err != nil {
		t.Fatalf("desync fts row: %v", err)
	}

	_, checkErr := rig.invoke(t, operation.SurfaceCLI, "kb.check", `{}`)
	if !fault.HasCode(checkErr, knowledge.ErrorCodeIndexDamaged) {
		t.Fatalf("kb.check after corruption = %v, want %s", checkErr, knowledge.ErrorCodeIndexDamaged)
	}
	for _, want := range []string{"collections=1", "sources=1", "chunks=", "indexed_chunks="} {
		if !strings.Contains(checkErr.Error(), want) {
			t.Fatalf("kb.check error = %q, want %q", checkErr.Error(), want)
		}
	}

	rebuilt, err := rig.invoke(t, operation.SurfaceChat, "kb.rebuild", `{}`)
	if err != nil {
		t.Fatalf("kb.rebuild: %v", err)
	}
	var report struct {
		Collections   int    `json:"collections"`
		Sources       int    `json:"sources"`
		Chunks        int    `json:"chunks"`
		IndexedChunks int    `json:"indexed_chunks"`
		Status        string `json:"status"`
	}
	if err := json.Unmarshal(rebuilt.Data, &report); err != nil {
		t.Fatalf("decode kb.rebuild: %v", err)
	}
	if report.Status != "ok" || report.Collections != 1 || report.Sources != 1 || report.Chunks == 0 || report.IndexedChunks != report.Chunks {
		t.Fatalf("kb.rebuild report = %+v, want status=ok with matching chunk counts", report)
	}

	var sawRebuildAction bool
	for _, a := range rig.kb.Ledger.Actions() {
		if a.Action == knowledge.ActionRebuild && a.Outcome == "rebuilt" && a.Chunks == report.IndexedChunks {
			sawRebuildAction = true
		}
	}
	if !sawRebuildAction {
		t.Fatalf("owner actions = %+v, want ActionRebuild", rig.kb.Ledger.Actions())
	}

	if _, err := rig.invoke(t, operation.SurfaceCLI, "kb.check", `{}`); err != nil {
		t.Fatalf("kb.check after rebuild: %v", err)
	}

	var fixedScope string
	if err := rig.DB.QueryRowContext(t.Context(), `SELECT scope FROM kb_chunk WHERE rowid = ?`, rowid).Scan(&fixedScope); err != nil {
		t.Fatalf("read fixed scope: %v", err)
	}
	if fixedScope != knowledge.ScopeToken(knowledgetest.Collection) {
		t.Fatalf("rebuilt scope = %q, want %q", fixedScope, knowledge.ScopeToken(knowledgetest.Collection))
	}

	var ftsHits int
	if err := rig.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM kb_chunk_fts WHERE kb_chunk_fts MATCH ?`, fixedScope).Scan(&ftsHits); err != nil {
		t.Fatalf("search rebuilt fts index: %v", err)
	}
	if ftsHits != report.IndexedChunks {
		t.Fatalf("rebuilt fts scope hits = %d, want %d", ftsHits, report.IndexedChunks)
	}

	var secureDelete int
	if err := rig.DB.QueryRowContext(t.Context(), `SELECT v FROM kb_chunk_fts_config WHERE k = 'secure-delete'`).Scan(&secureDelete); err != nil || secureDelete != 1 {
		t.Fatalf("secure-delete after rebuild = (%d, %v), want (1, nil)", secureDelete, err)
	}
}

func TestKnowledgeRebuildOnEmptyStore(t *testing.T) {
	rig := newOpsRig(t)
	rebuilt, err := rig.invoke(t, operation.SurfaceCLI, "kb.rebuild", `{}`)
	if err != nil {
		t.Fatalf("kb.rebuild on empty store: %v", err)
	}
	var report struct {
		Collections   int    `json:"collections"`
		Sources       int    `json:"sources"`
		Chunks        int    `json:"chunks"`
		IndexedChunks int    `json:"indexed_chunks"`
		Status        string `json:"status"`
	}
	if err := json.Unmarshal(rebuilt.Data, &report); err != nil {
		t.Fatalf("decode kb.rebuild: %v", err)
	}
	if report.Status != "ok" || report.Collections != 0 || report.Sources != 0 || report.Chunks != 0 || report.IndexedChunks != 0 {
		t.Fatalf("empty kb.rebuild report = %+v, want all zeros with status=ok", report)
	}
}
