package artifacts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubSessionAccess struct {
	owners    map[string]string
	ancestors map[string]map[string]bool
}

func (s stubSessionAccess) SessionOwner(_ context.Context, sessionID string) (string, error) {
	owner, ok := s.owners[sessionID]
	if !ok {
		return "", errors.New("session not found")
	}
	return owner, nil
}

func (s stubSessionAccess) IsAncestorSession(_ context.Context, sessionID, candidateAncestorID string) (bool, error) {
	return s.ancestors[sessionID][candidateAncestorID], nil
}

func newTestArtifactEnv(t *testing.T) (*Module, storage.ArtifactStore, *toolbroker.Broker) {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), principal.Schema(), storage.Schema())
	sessions := turnstore.NewSessionService(db)
	now := time.Now().UTC()
	if err := sessions.Create(t.Context(), &turn.Session{
		ID:        "sess-1",
		OwnerID:   principal.OwnerID,
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	store := storage.NewArtifactStore(db, filepath.Join(t.TempDir(), "artifacts"), 64<<20)
	mod, err := New(&Deps{
		Artifacts: store,
		Access: stubSessionAccess{
			owners: map[string]string{"sess-1": principal.OwnerID},
		},
	})
	if err != nil {
		t.Fatalf("artifacts.New: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		Artifacts:            store,
		MaxInlineResultBytes: 65536,
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(mod); err != nil {
		t.Fatalf("RegisterProvider: %v", err)
	}
	return mod, store, broker
}

func execArtifactTool(t *testing.T, broker *toolbroker.Broker, toolName, argsJSON string) (toolbroker.ToolResult, error) {
	t.Helper()
	return broker.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-" + toolName,
		IdempotencyKey: "idemp-" + toolName,
		SessionID:      "sess-1",
		TurnID:         "turn-1",
		AgentID:        "main",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		Trust:          approval.TrustOwnerInput,
		ToolName:       toolName,
		ToolVersion:    "v1",
		Arguments:      json.RawMessage(argsJSON),
	})
}

func TestArtifactReadPaginationTailAndLongLines(t *testing.T) {
	_, store, broker := newTestArtifactEnv(t)

	var sb strings.Builder
	for i := 1; i <= 3500; i++ {
		fmt.Fprintf(&sb, "line-%04d: %s\n", i, strings.Repeat("a", 64))
	}
	if sb.Len() <= 200*1024 {
		t.Fatalf("fixture size %d, want > 200 KiB", sb.Len())
	}
	ref, err := store.Put(t.Context(), strings.NewReader(sb.String()), &storage.ArtifactMetadata{
		ID:        "art-large",
		SessionID: "sess-1",
		Filename:  "exec-1.json",
		MediaType: "text/plain",
		Metadata:  json.RawMessage(`{"tool_name":"exec","untrusted":false}`),
	})
	if err != nil {
		t.Fatalf("Put: %v", err)
	}

	res, err := execArtifactTool(t, broker, ArtifactReadToolName, fmt.Sprintf(`{"artifact_id":%q,"offset_line":100,"limit_lines":50,"max_bytes":16384}`, ref.ID))
	if err != nil {
		t.Fatalf("artifact_read page: %v", err)
	}
	var page artifactReadResponse
	if err := json.Unmarshal(res.Output, &page); err != nil {
		t.Fatalf("unmarshal page: %v", err)
	}
	if page.StartLine != 100 || page.EndLine != 149 || page.TotalLines != 3500 || !page.HasMore || page.TruncatedBytes {
		t.Fatalf("unexpected page metadata: %+v", page)
	}
	if !strings.HasPrefix(page.Content, "line-0100:") || !strings.Contains(page.Content, "line-0149:") {
		t.Fatalf("unexpected page content bounds")
	}

	tailRes, err := execArtifactTool(t, broker, ArtifactReadToolName, fmt.Sprintf(`{"artifact_id":%q,"tail_lines":25}`, ref.ID))
	if err != nil {
		t.Fatalf("artifact_read tail: %v", err)
	}
	var tail artifactReadResponse
	if err := json.Unmarshal(tailRes.Output, &tail); err != nil {
		t.Fatalf("unmarshal tail: %v", err)
	}
	if tail.StartLine != 3476 || tail.EndLine != 3500 || tail.TotalLines != 3500 || tail.HasMore {
		t.Fatalf("unexpected tail metadata: %+v", tail)
	}
	if !strings.Contains(tail.Content, "line-3500:") {
		t.Fatalf("tail content missing final line")
	}

	cappedRes, err := execArtifactTool(t, broker, ArtifactReadToolName, fmt.Sprintf(`{"artifact_id":%q,"offset_line":1,"limit_lines":500,"max_bytes":512}`, ref.ID))
	if err != nil {
		t.Fatalf("artifact_read max_bytes: %v", err)
	}
	var capped artifactReadResponse
	if err := json.Unmarshal(cappedRes.Output, &capped); err != nil {
		t.Fatalf("unmarshal capped: %v", err)
	}
	if !capped.TruncatedBytes || !capped.HasMore || len(capped.Content) > 512 {
		t.Fatalf("max_bytes cap not enforced: len=%d resp=%+v", len(capped.Content), capped)
	}

	longLine := strings.Repeat("x", 80*1024) + "\nsecond-line\n"
	longRef, err := store.Put(t.Context(), strings.NewReader(longLine), &storage.ArtifactMetadata{
		ID:        "art-longline",
		SessionID: "sess-1",
		Filename:  "long.txt",
		MediaType: "text/plain",
		Metadata:  json.RawMessage(`{"tool_name":"exec","untrusted":false}`),
	})
	if err != nil {
		t.Fatalf("Put longline: %v", err)
	}
	longRes, err := execArtifactTool(t, broker, ArtifactReadToolName, fmt.Sprintf(`{"artifact_id":%q,"offset_line":1,"limit_lines":10,"max_bytes":32768}`, longRef.ID))
	if err != nil {
		t.Fatalf("artifact_read long line: %v", err)
	}
	var longResp artifactReadResponse
	if err := json.Unmarshal(longRes.Output, &longResp); err != nil {
		t.Fatalf("unmarshal longResp: %v", err)
	}
	if longResp.TotalLines != 2 || !strings.Contains(longResp.Content, lineTruncatedSuffix) || !strings.Contains(longResp.Content, "second-line") {
		t.Fatalf("unexpected long-line response: total=%d content_len=%d", longResp.TotalLines, len(longResp.Content))
	}
}

func TestArtifactReadRejectsBinaryAndNonUTF8(t *testing.T) {
	mod, store, broker := newTestArtifactEnv(t)

	cases := []struct {
		name      string
		id        string
		mediaType string
		data      []byte
	}{
		{name: "png image", id: "art-png", mediaType: "image/png", data: []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}},
		{name: "pdf document", id: "art-pdf", mediaType: "application/pdf", data: []byte("%PDF-1.7\n")},
		{name: "nul bytes in text", id: "art-nul", mediaType: "text/plain", data: []byte("hello\x00world")},
		{name: "invalid utf8 bytes", id: "art-badutf8", mediaType: "text/plain", data: []byte{0xff, 0xfe, 0xfd}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref, err := store.Put(t.Context(), bytes.NewReader(tc.data), &storage.ArtifactMetadata{
				ID:        tc.id,
				SessionID: "sess-1",
				Filename:  tc.id,
				MediaType: tc.mediaType,
			})
			if err != nil {
				t.Fatalf("Put: %v", err)
			}
			argsJSON := fmt.Sprintf(`{"artifact_id":%q}`, ref.ID)
			_, adapterErr := mod.runRead(t.Context(), &toolbroker.ToolRequest{
				SessionID:      "sess-1",
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				ToolName:       ArtifactReadToolName,
				Arguments:      json.RawMessage(argsJSON),
			})
			var np *toolbroker.NotPerformedError
			if !errors.As(adapterErr, &np) || np.Code != string(ErrorCodeUnsupportedMediaType) {
				t.Fatalf("adapterErr = %v, want NotPerformedError(%q)", adapterErr, ErrorCodeUnsupportedMediaType)
			}
			if !fault.HasCode(adapterErr, ErrorCodeUnsupportedMediaType) {
				t.Fatalf("fault.HasCode(unsupported_media_type) = false for %v", adapterErr)
			}
			_, err = execArtifactTool(t, broker, ArtifactReadToolName, argsJSON)
			if err == nil {
				t.Fatal("expected unsupported_media_type error, got nil")
			}
			if !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
				t.Fatalf("fault.HasCode(ResultInvalidArgument) = false for %v", err)
			}
		})
	}
}

func TestArtifactGrepLiteralRegexContextBoundsAndScanCap(t *testing.T) {
	_, store, broker := newTestArtifactEnv(t)

	lines := []string{
		"header line 1",
		"setup line 2",
		"--- FAIL: TestAlpha (0.01s)",
		"    alpha_test.go:12: expected 42, got 0",
		"teardown line 5",
		"middle line 6",
		"--- fail: TestBeta (0.02s)",
		"    beta_test.go:34: timeout",
		"footer line 9",
	}
	ref, err := store.Put(t.Context(), strings.NewReader(strings.Join(lines, "\n")+"\n"), &storage.ArtifactMetadata{
		ID:        "art-grep",
		SessionID: "sess-1",
		Filename:  "test.log",
		MediaType: "text/plain",
		Metadata:  json.RawMessage(`{"tool_name":"exec","untrusted":false}`),
	})
	if err != nil {
		t.Fatalf("Put: %v", err)
	}

	res, err := execArtifactTool(t, broker, ArtifactGrepToolName, fmt.Sprintf(`{"artifact_id":%q,"pattern":"FAIL:","case_sensitive":true,"context_lines":1}`, ref.ID))
	if err != nil {
		t.Fatalf("grep literal case-sensitive: %v", err)
	}
	var csResp artifactGrepResponse
	if err := json.Unmarshal(res.Output, &csResp); err != nil {
		t.Fatalf("unmarshal csResp: %v", err)
	}
	if csResp.MatchCount != 1 || len(csResp.Matches) != 1 || csResp.Matches[0].Line != 3 {
		t.Fatalf("unexpected case-sensitive match: %+v", csResp)
	}
	if len(csResp.Matches[0].Before) != 1 || csResp.Matches[0].Before[0] != "setup line 2" ||
		len(csResp.Matches[0].After) != 1 || csResp.Matches[0].After[0] != "    alpha_test.go:12: expected 42, got 0" {
		t.Fatalf("unexpected context lines: %+v", csResp.Matches[0])
	}

	ciRes, err := execArtifactTool(t, broker, ArtifactGrepToolName, fmt.Sprintf(`{"artifact_id":%q,"pattern":"fail:\\s+Test[A-Za-z]+","regex":true,"case_sensitive":false,"context_lines":0}`, ref.ID))
	if err != nil {
		t.Fatalf("grep regex case-insensitive: %v", err)
	}
	var ciResp artifactGrepResponse
	if err := json.Unmarshal(ciRes.Output, &ciResp); err != nil {
		t.Fatalf("unmarshal ciResp: %v", err)
	}
	if ciResp.MatchCount != 2 || ciResp.Matches[0].Line != 3 || ciResp.Matches[1].Line != 7 {
		t.Fatalf("unexpected regex matches: %+v", ciResp)
	}

	_, err = execArtifactTool(t, broker, ArtifactGrepToolName, fmt.Sprintf(`{"artifact_id":%q,"pattern":"[unclosed","regex":true}`, ref.ID))
	if err == nil || !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
		t.Fatalf("invalid regex err = %v, want ResultInvalidArgument", err)
	}

	var bigMatches strings.Builder
	for i := 1; i <= 200; i++ {
		fmt.Fprintf(&bigMatches, "MATCH-%03d %s\n", i, strings.Repeat("q", 500))
	}
	bigRef, err := store.Put(t.Context(), strings.NewReader(bigMatches.String()), &storage.ArtifactMetadata{
		ID:        "art-grep-cap",
		SessionID: "sess-1",
		Filename:  "big.log",
		MediaType: "text/plain",
		Metadata:  json.RawMessage(`{"tool_name":"exec","untrusted":false}`),
	})
	if err != nil {
		t.Fatalf("Put big: %v", err)
	}
	capRes, err := execArtifactTool(t, broker, ArtifactGrepToolName, fmt.Sprintf(`{"artifact_id":%q,"pattern":"MATCH-","max_matches":100,"context_lines":0}`, bigRef.ID))
	if err != nil {
		t.Fatalf("grep capped: %v", err)
	}
	if len(capRes.Output) > maxGrepOutputBytes {
		t.Fatalf("grep output size = %d, want <= %d", len(capRes.Output), maxGrepOutputBytes)
	}
	var capResp artifactGrepResponse
	if err := json.Unmarshal(capRes.Output, &capResp); err != nil {
		t.Fatalf("unmarshal capResp: %v", err)
	}
	if !capResp.Truncated || capResp.MatchCount == 0 || capResp.MatchCount >= 100 {
		t.Fatalf("expected byte-capped truncation, got %+v", capResp)
	}
}

type repeatingArtifactStore struct {
	line       []byte
	totalBytes int64
}

type repeatingReader struct {
	line      []byte
	offset    int
	remaining int64
}

func (r *repeatingReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	n := 0
	for n < len(p) && r.remaining > 0 {
		avail := len(r.line) - r.offset
		want := min(len(p)-n, avail)
		if int64(want) > r.remaining {
			want = int(r.remaining)
		}
		copy(p[n:n+want], r.line[r.offset:r.offset+want])
		n += want
		r.offset = (r.offset + want) % len(r.line)
		r.remaining -= int64(want)
	}
	return n, nil
}

func (r *repeatingReader) Close() error { return nil }

func (s repeatingArtifactStore) Put(context.Context, io.Reader, *storage.ArtifactMetadata) (storage.ArtifactRef, error) {
	return storage.ArtifactRef{}, errors.New("not implemented")
}

func (s repeatingArtifactStore) Open(context.Context, string) (io.ReadCloser, storage.ArtifactMetadata, error) {
	return &repeatingReader{line: s.line, remaining: s.totalBytes}, storage.ArtifactMetadata{
		ID:        "art-huge",
		SessionID: "sess-1",
		MediaType: "text/plain",
		Metadata:  json.RawMessage(`{"untrusted":false}`),
	}, nil
}

func (s repeatingArtifactStore) Link(context.Context, *storage.ArtifactLink) error { return nil }
func (s repeatingArtifactStore) Unlink(context.Context, string) error              { return nil }

func TestArtifactGrepEnforces16MiBScanCap(t *testing.T) {
	mod, err := New(&Deps{
		Artifacts: repeatingArtifactStore{
			line:       []byte(strings.Repeat("a", 1023) + "\n"),
			totalBytes: 20 * 1024 * 1024,
		},
		Access: stubSessionAccess{owners: map[string]string{"sess-1": principal.OwnerID}},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	regs := mod.Tools()
	var grepAdapter toolbroker.Adapter
	for _, r := range regs {
		if r.Definition.Name == ArtifactGrepToolName {
			grepAdapter = r.Adapter
		}
	}
	res, err := grepAdapter(t.Context(), &toolbroker.ToolRequest{
		SessionID:      "sess-1",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		ToolName:       ArtifactGrepToolName,
		Arguments:      json.RawMessage(`{"artifact_id":"art-huge","pattern":"NEVER_MATCHES"}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("runGrep: %v", err)
	}
	var resp artifactGrepResponse
	if err := json.Unmarshal(res.Output, &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !resp.Truncated {
		t.Fatalf("expected truncated=true after 16 MiB scan cap, got %+v", resp)
	}
	if resp.TotalLinesScanned != maxArtifactScanBytes/1024 {
		t.Fatalf("TotalLinesScanned = %d, want %d", resp.TotalLinesScanned, maxArtifactScanBytes/1024)
	}
}
