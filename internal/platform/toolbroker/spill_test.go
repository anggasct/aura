package toolbroker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type failingArtifactStore struct {
	err error
}

func (f failingArtifactStore) Put(context.Context, io.Reader, *storage.ArtifactMetadata) (storage.ArtifactRef, error) {
	return storage.ArtifactRef{}, f.err
}

func (f failingArtifactStore) Open(context.Context, string) (io.ReadCloser, storage.ArtifactMetadata, error) {
	return nil, storage.ArtifactMetadata{}, f.err
}

func (f failingArtifactStore) Link(context.Context, *storage.ArtifactLink) error {
	return f.err
}

func (f failingArtifactStore) Unlink(context.Context, string) error {
	return f.err
}

func TestSpillEnvelopePersistsMetadataAndHeadTailPreview(t *testing.T) {
	var stdout strings.Builder
	for i := 1; i <= 300; i++ {
		fmt.Fprintf(&stdout, "line-%03d: こんにちは世界 payload-%s\n", i, strings.Repeat("x", 40))
	}
	payload, err := json.Marshal(map[string]any{
		"stdout": stdout.String(),
		"stderr": "FAIL: TestImportantThing (0.04s)\n",
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	db := sqlitetest.OpenMigrated(t, turnstore.Schema(), durablesqlite.Schema(), effect.Schema(), principal.Schema(), storage.Schema())
	sessions := turnstore.NewSessionService(db)
	if err := sessions.Create(t.Context(), &turn.Session{
		ID:        "session-1",
		OwnerID:   "owner-1",
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	artifacts := storage.NewArtifactStore(db, filepath.Join(t.TempDir(), "artifacts"), 1<<20)

	var observedTool string
	var observedStored bool
	var observedCalls int

	broker, err := newFixtureBrokerOrErr(t, &Options{
		HostCapabilities:     capabilitytest.Host(t),
		MaxInlineResultBytes: 4096,
		Artifacts:            artifacts,
		SpillPreview: &SpillPreviewConfig{
			HeadBytes: 1024,
			TailBytes: 1024,
		},
		ObserveOutputOffloaded: func(_ context.Context, toolName string, stored bool) {
			observedTool = toolName
			observedStored = stored
			observedCalls++
		},
		Adapters: map[string]Adapter{
			"read_file@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				return ToolResult{
					Output:           payload,
					Untrusted:        true,
					WorkspaceTainted: true,
				}, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req := brokerRequest("read_file", `{"path":"big.log"}`, "workspace-read")
	req.TurnID = "turn-42"
	result, err := broker.Execute(t.Context(), req)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !result.Truncated {
		t.Fatal("result.Truncated = false, want true")
	}
	if int64(len(result.Output)) > 4096 {
		t.Fatalf("len(result.Output) = %d, want <= 4096", len(result.Output))
	}
	if observedCalls != 1 || observedTool != "read_file" || !observedStored {
		t.Fatalf("observed = (%d, %q, %v), want (1, read_file, true)", observedCalls, observedTool, observedStored)
	}

	var env boundedOutput
	if err := json.Unmarshal(result.Output, &env); err != nil {
		t.Fatalf("unmarshal boundedOutput: %v", err)
	}
	if env.ArtifactID == "" || !env.Offloaded || !env.Truncated || env.Body != "" {
		t.Fatalf("unexpected envelope flags: %+v", env)
	}
	if !utf8.ValidString(env.HeadPreview) || !utf8.ValidString(env.TailPreview) {
		t.Fatalf("head/tail preview is not valid UTF-8")
	}
	if !strings.Contains(env.HeadPreview, "line-001:") {
		t.Fatalf("head_preview missing start line: %q", env.HeadPreview)
	}
	if !strings.Contains(env.TailPreview, "FAIL: TestImportantThing") {
		t.Fatalf("tail_preview missing trailing stderr: %q", env.TailPreview)
	}
	if env.OmittedBytes <= 0 || env.OmittedLines <= 0 {
		t.Fatalf("expected positive omitted counts, got bytes=%d lines=%d", env.OmittedBytes, env.OmittedLines)
	}
	if !strings.Contains(env.InspectHint, env.ArtifactID) ||
		!strings.Contains(env.InspectHint, "artifact_read") ||
		!strings.Contains(env.InspectHint, "artifact_grep") {
		t.Fatalf("unexpected inspect_hint: %q", env.InspectHint)
	}

	rc, meta, err := artifacts.Open(t.Context(), env.ArtifactID)
	if err != nil {
		t.Fatalf("artifacts.Open: %v", err)
	}
	defer func() { _ = rc.Close() }()
	storedBytes, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read stored artifact: %v", err)
	}
	if !bytes.Equal(storedBytes, payload) {
		t.Fatalf("stored bytes len=%d, want %d", len(storedBytes), len(payload))
	}

	var storedMeta spillMetadata
	if err := json.Unmarshal(meta.Metadata, &storedMeta); err != nil {
		t.Fatalf("unmarshal artifact metadata_json: %v", err)
	}
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])
	if storedMeta.Kind != "tool_output" ||
		storedMeta.ToolName != "read_file" ||
		storedMeta.RequestID != req.RequestID ||
		storedMeta.TurnID != "turn-42" ||
		!storedMeta.Untrusted ||
		!storedMeta.WorkspaceTainted ||
		storedMeta.SizeBytes != int64(len(payload)) ||
		storedMeta.LineCount <= 0 ||
		storedMeta.SHA256 != wantSHA {
		t.Fatalf("stored metadata = %+v", storedMeta)
	}
}

func TestSpillEnvelopeFitsStrictTightCap(t *testing.T) {
	var body strings.Builder
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&body, "row-%04d: αβγδεζηθικλμνξοπρστυφχψω-%s\n", i, strings.Repeat("z", 30))
	}
	payload, err := json.Marshal(map[string]any{"content": body.String()})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	const tightCap = 2048
	broker, err := newFixtureBrokerOrErr(t, &Options{
		HostCapabilities:     capabilitytest.Host(t),
		MaxInlineResultBytes: tightCap,
		SpillPreview: &SpillPreviewConfig{
			HeadBytes: 2048,
			TailBytes: 2048,
		},
		Adapters: oversizedAdapter(payload),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	result, err := broker.Execute(t.Context(), brokerRequest("read_file", `{"path":"tight.txt"}`, "workspace-read"))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if int64(len(result.Output)) > tightCap {
		t.Fatalf("len(result.Output) = %d, want <= %d", len(result.Output), tightCap)
	}
	var env boundedOutput
	if err := json.Unmarshal(result.Output, &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if env.Offloaded || !env.Truncated || env.ArtifactID != "" {
		t.Fatalf("unexpected envelope: %+v", env)
	}
	if !utf8.ValidString(env.HeadPreview) || !utf8.ValidString(env.TailPreview) {
		t.Fatalf("previews are not valid UTF-8")
	}
	if env.HeadPreview == "" || env.TailPreview == "" {
		t.Fatalf("expected non-empty head and tail previews under tight cap, got %+v", env)
	}
}

func TestSpillEnvelopeDegradesWhenArtifactPutFails(t *testing.T) {
	payload := oversizedOutput(10000)
	var observedStored bool
	var observedCalls int

	broker, err := newFixtureBrokerOrErr(t, &Options{
		HostCapabilities:     capabilitytest.Host(t),
		MaxInlineResultBytes: 4096,
		Artifacts:            failingArtifactStore{err: errors.New("disk full")},
		ObserveOutputOffloaded: func(_ context.Context, _ string, stored bool) {
			observedStored = stored
			observedCalls++
		},
		Adapters: oversizedAdapter(payload),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	result, err := broker.Execute(t.Context(), brokerRequest("read_file", `{"path":"fail.txt"}`, "workspace-read"))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if observedCalls != 1 || observedStored {
		t.Fatalf("observed = (%d, %v), want (1, false)", observedCalls, observedStored)
	}
	var env boundedOutput
	if err := json.Unmarshal(result.Output, &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if env.Offloaded || !env.Truncated || env.ArtifactID != "" || env.Body != "" {
		t.Fatalf("unexpected degraded envelope: %+v", env)
	}
	if env.HeadPreview == "" || env.TailPreview == "" {
		t.Fatalf("expected degraded head/tail previews, got %+v", env)
	}
}

func TestSpillPreviewConfigValidation(t *testing.T) {
	cases := []struct {
		name    string
		cfg     *SpillPreviewConfig
		wantErr bool
	}{
		{name: "nil", cfg: nil, wantErr: false},
		{name: "defaults", cfg: &SpillPreviewConfig{}, wantErr: false},
		{name: "valid bounds", cfg: &SpillPreviewConfig{HeadBytes: 256, TailBytes: 16384}, wantErr: false},
		{name: "head too small", cfg: &SpillPreviewConfig{HeadBytes: 128}, wantErr: true},
		{name: "head too large", cfg: &SpillPreviewConfig{HeadBytes: 32768}, wantErr: true},
		{name: "tail too small", cfg: &SpillPreviewConfig{TailBytes: 100}, wantErr: true},
		{name: "tail too large", cfg: &SpillPreviewConfig{TailBytes: 20000}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate() err = %v, wantErr = %v", err, tc.wantErr)
			}
		})
	}
}
