package attachments

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type testFixture struct {
	db            *sql.DB
	artifacts     storage.ArtifactStore
	hub           *turn.SessionHub
	workspaceRoot string
	mod           *Module
}

func newTestFixture(t *testing.T, withWorkspace bool) *testFixture {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), storage.Schema(), operation.Schema())
	artifacts := storage.NewArtifactStore(db, filepath.Join(t.TempDir(), "artifacts"), storage.DefaultArtifactQuotaBytes)
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	wsRoot := ""
	if withWorkspace {
		wsRoot = t.TempDir()
	}
	fixedNow := time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)
	mod, err := New(&ModuleDeps{
		DB:            db,
		Artifacts:     artifacts,
		Broadcaster:   hub,
		WorkspaceRoot: wsRoot,
		Now:           func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("attachments.New: %v", err)
	}
	return &testFixture{
		db:            db,
		artifacts:     artifacts,
		hub:           hub,
		workspaceRoot: wsRoot,
		mod:           mod,
	}
}

func (f *testFixture) seedSession(t *testing.T, sessionID, ownerID string) {
	t.Helper()
	sessStore := turnstore.NewSessionService(f.db)
	now := time.Date(2026, 12, 18, 5, 0, 0, 0, time.UTC)
	if err := sessStore.Create(t.Context(), &turn.Session{
		ID:        sessionID,
		OwnerID:   ownerID,
		AgentID:   "main",
		Origin:    string(turn.OriginApp),
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("seed session %s: %v", sessionID, err)
	}
}

func (f *testFixture) seedArtifact(t *testing.T, id, sessionID, filename, mediaType string, body []byte) storage.ArtifactRef {
	t.Helper()
	ref, err := f.artifacts.Put(t.Context(), bytes.NewReader(body), &storage.ArtifactMetadata{
		ID:        id,
		SessionID: sessionID,
		Filename:  filename,
		MediaType: mediaType,
		Metadata:  json.RawMessage(`{"source":"test"}`),
	})
	if err != nil {
		t.Fatalf("seed artifact %s: %v", id, err)
	}
	return ref
}

func TestListOwnerScopingAndFiltering(t *testing.T) {
	ctx := t.Context()
	fix := newTestFixture(t, false)
	fix.seedSession(t, "sess-1", principal.OwnerID)
	fix.seedSession(t, "sess-2", principal.OwnerID)
	fix.seedSession(t, "sess-other", "guest-user")

	fix.seedArtifact(t, "att_1", "sess-1", "report_2026.pdf", "application/pdf", buildSimplePDF(t, "hello"))
	fix.seedArtifact(t, "att_2", "sess-2", "budget_50%.csv", "text/csv", []byte("a,b\n1,2\n"))
	fix.seedArtifact(t, "att_other", "sess-other", "secret.txt", "text/plain", []byte("guest secret"))

	all, err := fix.mod.Service().List(ctx, principal.OwnerID, "", "", 0)
	if err != nil {
		t.Fatalf("List all: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("List all count = %d, want 2: %+v", len(all), all)
	}
	for _, item := range all {
		if item.ArtifactID == "att_other" {
			t.Fatalf("List leaked foreign owner artifact: %+v", item)
		}
	}

	sess1Only, err := fix.mod.Service().List(ctx, principal.OwnerID, "sess-1", "", 10)
	if err != nil {
		t.Fatalf("List sess-1: %v", err)
	}
	if len(sess1Only) != 1 || sess1Only[0].ArtifactID != "att_1" {
		t.Fatalf("List sess-1 = %+v", sess1Only)
	}

	byQuery, err := fix.mod.Service().List(ctx, principal.OwnerID, "", "50%", 10)
	if err != nil {
		t.Fatalf("List query: %v", err)
	}
	if len(byQuery) != 1 || byQuery[0].ArtifactID != "att_2" {
		t.Fatalf("List query 50%% = %+v", byQuery)
	}
}

func TestReadExtractionPaginationAndOwnership(t *testing.T) {
	ctx := t.Context()
	fix := newTestFixture(t, false)
	fix.seedSession(t, "sess-1", principal.OwnerID)
	fix.seedSession(t, "sess-other", "guest-user")

	longText := strings.Repeat("é", 60)
	fix.seedArtifact(t, "att_txt", "sess-1", "story.txt", "text/plain", []byte(longText))
	fix.seedArtifact(t, "att_xlsx", "sess-1", "sheet.xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", buildSampleXLSX(t))
	fix.seedArtifact(t, "att_bin", "sess-1", "raw.zip", "application/zip", []byte{'P', 'K', 0x03, 0x04, 0x00, 0xFF})
	fix.seedArtifact(t, "att_foreign", "sess-other", "private.txt", "text/plain", []byte("nope"))

	page1, err := fix.mod.Service().Read(ctx, principal.OwnerID, "att_txt", 0, 25)
	if err != nil {
		t.Fatalf("Read page1: %v", err)
	}
	if !utf8.ValidString(page1.Content) || !page1.Truncated || page1.NextOffset != 24 || page1.TotalBytes != len(longText) {
		t.Fatalf("page1 = %+v", page1)
	}

	page2, err := fix.mod.Service().Read(ctx, principal.OwnerID, "att_txt", page1.NextOffset, 200)
	if err != nil {
		t.Fatalf("Read page2: %v", err)
	}
	if page2.Truncated || page2.NextOffset != 0 || page1.Content+page2.Content != longText {
		t.Fatalf("page2 = %+v", page2)
	}

	xlsxRes, err := fix.mod.Service().Read(ctx, principal.OwnerID, "att_xlsx", 0, 0)
	if err != nil {
		t.Fatalf("Read xlsx: %v", err)
	}
	if !strings.Contains(xlsxRes.Content, "## Sales") || !strings.Contains(xlsxRes.Content, "| Q1 | 100 |") {
		t.Fatalf("xlsx content = %q", xlsxRes.Content)
	}

	if _, err := fix.mod.Service().Read(ctx, principal.OwnerID, "att_bin", 0, 0); !fault.HasCode(err, ErrorCodeUnsupported) {
		t.Fatalf("Read binary err = %v, want %s", err, ErrorCodeUnsupported)
	}
	if _, err := fix.mod.Service().Read(ctx, principal.OwnerID, "att_foreign", 0, 0); !fault.HasCode(err, ErrorCodeForbidden) {
		t.Fatalf("Read foreign err = %v, want %s", err, ErrorCodeForbidden)
	}
	if _, err := fix.mod.Service().Read(ctx, principal.OwnerID, "att_missing", 0, 0); !fault.HasCode(err, ErrorCodeNotFound) {
		t.Fatalf("Read missing err = %v, want %s", err, ErrorCodeNotFound)
	}
}

func TestSendAllThreeSourcesAndHubBroadcast(t *testing.T) {
	ctx := t.Context()
	fix := newTestFixture(t, true)
	fix.seedSession(t, "sess-old", principal.OwnerID)
	fix.seedSession(t, "sess-cur", principal.OwnerID)
	fix.seedSession(t, "sess-other", "guest-user")

	oldRef := fix.seedArtifact(t, "att_old", "sess-old", "invoice.pdf", "application/pdf", buildSimplePDF(t, "Old PDF"))

	wsFile := filepath.Join(fix.workspaceRoot, "reports", "summary.csv")
	if err := os.MkdirAll(filepath.Dir(wsFile), 0o700); err != nil {
		t.Fatalf("mkdir reports: %v", err)
	}
	if err := os.WriteFile(wsFile, []byte("k,v\nok,1\n"), 0o600); err != nil {
		t.Fatalf("write workspace file: %v", err)
	}

	sub := fix.hub.Subscribe(ctx, principal.OwnerID, "", 0)
	defer sub.Close()
	<-sub.Frames()

	nextChatFrame := func(t *testing.T) turn.HubFrame {
		t.Helper()
		select {
		case frame := <-sub.Frames():
			return frame
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for hub frame")
			return turn.HubFrame{}
		}
	}

	t.Run("re-share existing artifact from earlier session", func(t *testing.T) {
		res, err := fix.mod.Service().Send(ctx, &SendRequest{
			OwnerID:    principal.OwnerID,
			SessionID:  "sess-cur",
			AgentID:    "main",
			ArtifactID: oldRef.ID,
			Caption:    "Here is the PDF you uploaded earlier.",
		})
		if err != nil {
			t.Fatalf("Send artifact_id: %v", err)
		}
		if res.ArtifactID != oldRef.ID || res.Filename != "invoice.pdf" || res.EventID == "" {
			t.Fatalf("Send result = %+v", res)
		}
		frame := nextChatFrame(t)
		if frame.Stream != turn.HubStreamChat || frame.Type != EventKindFileShared || frame.SessionID != "sess-cur" || frame.SessionSeq == 0 {
			t.Fatalf("hub frame = %+v", frame)
		}
		var payload FileSharedPayload
		if err := json.Unmarshal(frame.Payload, &payload); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		if payload.ArtifactID != oldRef.ID || payload.Caption != "Here is the PDF you uploaded earlier." {
			t.Fatalf("payload = %+v", payload)
		}
	})

	t.Run("send generated inline UTF-8 content", func(t *testing.T) {
		res, err := fix.mod.Service().Send(ctx, &SendRequest{
			OwnerID:   principal.OwnerID,
			SessionID: "sess-cur",
			Filename:  "report.md",
			Content:   "# Report\n\nAll green.\n",
			Caption:   "Generated report",
		})
		if err != nil {
			t.Fatalf("Send inline: %v", err)
		}
		if !strings.HasPrefix(res.ArtifactID, "att_") || res.MediaType != "text/markdown" || res.SizeBytes == 0 {
			t.Fatalf("inline Send result = %+v", res)
		}
		frame := nextChatFrame(t)
		if frame.Type != EventKindFileShared {
			t.Fatalf("frame type = %q, want %q", frame.Type, EventKindFileShared)
		}
		readBack, err := fix.mod.Service().Read(ctx, principal.OwnerID, res.ArtifactID, 0, 0)
		if err != nil {
			t.Fatalf("Read generated artifact: %v", err)
		}
		if readBack.Content != "# Report\n\nAll green.\n" {
			t.Fatalf("read back = %q", readBack.Content)
		}
	})

	t.Run("send workspace file and block traversal", func(t *testing.T) {
		res, err := fix.mod.Service().Send(ctx, &SendRequest{
			OwnerID:   principal.OwnerID,
			SessionID: "sess-cur",
			Path:      "reports/summary.csv",
		})
		if err != nil {
			t.Fatalf("Send workspace path: %v", err)
		}
		if res.Filename != "summary.csv" || res.MediaType != "text/csv" {
			t.Fatalf("workspace Send result = %+v", res)
		}
		_ = nextChatFrame(t)

		if _, err := fix.mod.Service().Send(ctx, &SendRequest{
			OwnerID:   principal.OwnerID,
			SessionID: "sess-cur",
			Path:      "../etc/passwd",
		}); !fault.HasCode(err, ErrorCodeForbidden) {
			t.Fatalf("traversal err = %v, want %s", err, ErrorCodeForbidden)
		}

		if _, err := fix.mod.Service().Send(ctx, &SendRequest{
			OwnerID:   principal.OwnerID,
			SessionID: "sess-cur",
			Path:      "/etc/passwd",
		}); !fault.HasCode(err, ErrorCodeForbidden) {
			t.Fatalf("abs path err = %v, want %s", err, ErrorCodeForbidden)
		}
	})

	t.Run("validation and authorization failures", func(t *testing.T) {
		if _, err := fix.mod.Service().Send(ctx, &SendRequest{
			OwnerID:   principal.OwnerID,
			SessionID: "sess-cur",
		}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("zero sources err = %v, want %s", err, ErrorCodeInvalidArgument)
		}
		if _, err := fix.mod.Service().Send(ctx, &SendRequest{
			OwnerID:    principal.OwnerID,
			SessionID:  "sess-cur",
			ArtifactID: oldRef.ID,
			Filename:   "a.txt",
			Content:    "both",
		}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("two sources err = %v, want %s", err, ErrorCodeInvalidArgument)
		}
		if _, err := fix.mod.Service().Send(ctx, &SendRequest{
			OwnerID:   principal.OwnerID,
			SessionID: "sess-other",
			Filename:  "a.txt",
			Content:   "hi",
		}); !fault.HasCode(err, ErrorCodeForbidden) {
			t.Fatalf("foreign session err = %v, want %s", err, ErrorCodeForbidden)
		}
	})
}

func TestOperationsRegistryAndOwnerOnlyGuard(t *testing.T) {
	ctx := t.Context()
	db := operationtest.OpenDatabase(t)
	artifacts := storage.NewArtifactStore(db, filepath.Join(t.TempDir(), "artifacts"), storage.DefaultArtifactQuotaBytes)
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	mod, err := New(&ModuleDeps{
		DB:          db,
		Artifacts:   artifacts,
		Broadcaster: hub,
	})
	if err != nil {
		t.Fatalf("attachments.New: %v", err)
	}
	if _, err := artifacts.Put(ctx, strings.NewReader("ops test body"), &storage.ArtifactMetadata{
		ID:        "att_ops_1",
		SessionID: operationtest.SessionID,
		Filename:  "notes.txt",
		MediaType: "text/plain",
		Metadata:  json.RawMessage(`{"source":"test"}`),
	}); err != nil {
		t.Fatalf("seed artifact: %v", err)
	}

	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return mod.Bindings()
		},
	})

	guestCaller := operation.Caller{
		Surface:     operation.SurfaceChat,
		Class:       principal.ClassTrusted,
		PrincipalID: "guest-1",
		SessionID:   operationtest.SessionID,
		Direct:      true,
	}
	if _, err := rig.Registry.Invoke(ctx, operationList, &operation.Call{Caller: guestCaller, Input: json.RawMessage(`{}`)}); err == nil {
		t.Fatal("expected non-owner list call to fail")
	}

	ownerCaller := operation.Caller{
		Surface:     operation.SurfaceChat,
		Class:       principal.ClassOwner,
		PrincipalID: operationtest.OwnerID,
		AgentID:     "main",
		SessionID:   operationtest.SessionID,
		Direct:      true,
	}

	listRes, err := rig.Registry.Invoke(ctx, operationList, &operation.Call{Caller: ownerCaller, Input: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatalf("invoke list: %v", err)
	}
	if !strings.Contains(string(listRes.Data), "att_ops_1") {
		t.Fatalf("list json = %s", string(listRes.Data))
	}

	readRes, err := rig.Registry.Invoke(ctx, operationRead, &operation.Call{Caller: ownerCaller, Input: json.RawMessage(`{"artifact_id":"att_ops_1"}`)})
	if err != nil {
		t.Fatalf("invoke read: %v", err)
	}
	if !strings.Contains(string(readRes.Data), "ops test body") {
		t.Fatalf("read json = %s", string(readRes.Data))
	}

	sendRes, err := rig.Registry.Invoke(ctx, operationSend, &operation.Call{Caller: ownerCaller, Input: json.RawMessage(`{"filename":"out.txt","content":"shared via op","caption":"done"}`)})
	if err != nil {
		t.Fatalf("invoke send: %v", err)
	}
	if !strings.Contains(string(sendRes.Data), `"filename":"out.txt"`) {
		t.Fatalf("send json = %s", string(sendRes.Data))
	}

	events, err := turnstore.NewEventKindReader(db).LatestByKind(ctx, operationtest.SessionID, EventKindFileShared, 5)
	if err != nil {
		t.Fatalf("LatestByKind: %v", err)
	}
	if len(events) != 1 || events[0].Kind != EventKindFileShared {
		t.Fatalf("persisted file.shared events = %+v", events)
	}
}

func buildSimplePDF(t *testing.T, text string) []byte {
	t.Helper()
	content := fmt.Sprintf("BT /F1 12 Tf 72 720 Td (%s) Tj ET\n", text)
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := make([]int, 6)
	addObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	addObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	addObj(2, "<< /Type /Pages /Count 1 /Kids [3 0 R] >>")
	addObj(3, "<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>")
	addObj(4, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	addObj(5, fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content))
	xrefOff := buf.Len()
	buf.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xrefOff)
	return buf.Bytes()
}

func buildSampleXLSX(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		"xl/workbook.xml": `<?xml version="1.0" encoding="UTF-8"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets><sheet name="Sales" sheetId="1" r:id="rId1"/></sheets>
</workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Target="worksheets/sheet1.xml"/>
</Relationships>`,
		"xl/worksheets/sheet1.xml": `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <sheetData>
    <row r="1"><c r="A1" t="inlineStr"><is><t>Period</t></is></c><c r="B1" t="inlineStr"><is><t>Total</t></is></c></row>
    <row r="2"><c r="A2" t="inlineStr"><is><t>Q1</t></is></c><c r="B2" t="n"><v>100</v></c></row>
  </sheetData>
</worksheet>`,
	}
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()
	return buf.Bytes()
}
