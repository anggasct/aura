package app

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/vision"
)

type fakeArtifactStore struct {
	blobs map[string][]byte
}

func (f *fakeArtifactStore) Put(ctx context.Context, r io.Reader, meta *storage.ArtifactMetadata) (storage.ArtifactRef, error) {
	return storage.ArtifactRef{}, nil
}

func (f *fakeArtifactStore) Open(ctx context.Context, refID string) (io.ReadCloser, storage.ArtifactMetadata, error) {
	data, ok := f.blobs[refID]
	if !ok {
		return nil, storage.ArtifactMetadata{}, sql.ErrNoRows
	}
	return io.NopCloser(bytes.NewReader(data)), storage.ArtifactMetadata{ID: refID}, nil
}

func (f *fakeArtifactStore) Link(ctx context.Context, link *storage.ArtifactLink) error {
	return nil
}

func (f *fakeArtifactStore) Unlink(ctx context.Context, refID string) error {
	return nil
}

func newTestBlobReader(store *fakeArtifactStore) *vision.BlobReader {
	return vision.NewBlobReader(func(ctx context.Context, refID string) (io.ReadCloser, error) {
		stream, _, err := store.Open(ctx, refID)
		return stream, err
	})
}

func TestVisionBlobReaderRoundTrip(t *testing.T) {
	t.Parallel()
	reader := newTestBlobReader(&fakeArtifactStore{blobs: map[string][]byte{"art-1": []byte("bytes")}})
	data, err := reader.ReadBlob(context.Background(), "art-1", 1024)
	if err != nil {
		t.Fatalf("ReadBlob: %v", err)
	}
	if string(data) != "bytes" {
		t.Fatalf("data = %q", data)
	}
}

func TestVisionBlobReaderFailsClosed(t *testing.T) {
	t.Parallel()
	reader := newTestBlobReader(&fakeArtifactStore{blobs: map[string][]byte{"art-1": []byte("bytes")}})
	for name, fn := range map[string]func() error{
		"missing":       func() error { _, err := reader.ReadBlob(context.Background(), "nope", 1024); return err },
		"over bound":    func() error { _, err := reader.ReadBlob(context.Background(), "art-1", 2); return err },
		"empty ref":     func() error { _, err := reader.ReadBlob(context.Background(), "  ", 1024); return err },
		"invalid bound": func() error { _, err := reader.ReadBlob(context.Background(), "art-1", 0); return err },
		"nil context": func() error {
			var missing context.Context
			_, err := reader.ReadBlob(missing, "art-1", 1024)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := fn(); err == nil {
				t.Fatal("expected failure")
			}
		})
	}
	var nilReader *vision.BlobReader
	if _, err := nilReader.ReadBlob(context.Background(), "art-1", 1024); err == nil {
		t.Fatal("expected nil store rejection")
	}
}

func TestVisionBlobReaderPreservesStoreCause(t *testing.T) {
	t.Parallel()
	sentinel := sql.ErrNoRows
	reader := newTestBlobReader(&fakeArtifactStore{blobs: map[string][]byte{}})
	_, err := reader.ReadBlob(context.Background(), "missing", 1024)
	if err == nil {
		t.Fatal("expected failure")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("store cause is not reachable: %v", err)
	}
}

func TestVisionWiringForConfig(t *testing.T) {
	t.Parallel()
	empty := &appconfig.Config{Vision: nil}
	if wiring := visionWiringForConfig(empty, &sql.DB{}, t.TempDir()); wiring.Policy != nil || wiring.Blobs != nil {
		t.Fatal("nil vision section must yield empty wiring")
	}
	if wiring := visionWiringForConfig(nil, &sql.DB{}, t.TempDir()); wiring.Policy != nil || wiring.Blobs != nil {
		t.Fatal("nil config must yield empty wiring")
	}
	enabled := &appconfig.Config{Vision: &vision.Config{Enabled: true}}
	if wiring := visionWiringForConfig(enabled, nil, t.TempDir()); wiring.Policy != nil || wiring.Blobs != nil {
		t.Fatal("nil database must yield empty wiring")
	}
	if wiring := visionWiringForConfig(enabled, &sql.DB{}, ""); wiring.Policy != nil || wiring.Blobs != nil {
		t.Fatal("empty artifact root must yield empty wiring")
	}
	wiring := visionWiringForConfig(enabled, &sql.DB{}, t.TempDir())
	if wiring.Policy == nil || wiring.Blobs == nil {
		t.Fatal("enabled vision must yield policy and blob reader")
	}
}

func TestNewVisionServiceDisabledYieldsNil(t *testing.T) {
	t.Parallel()
	if svc := newVisionService(nil, &sql.DB{}, t.TempDir()); svc != nil {
		t.Fatal("nil config must yield nil service")
	}
	disabled := &appconfig.Config{Vision: &vision.Config{Enabled: false}}
	if svc := newVisionService(disabled, &sql.DB{}, t.TempDir()); svc != nil {
		t.Fatal("disabled vision must yield nil service")
	}
	enabled := &appconfig.Config{Vision: &vision.Config{Enabled: true}}
	if svc := newVisionService(enabled, nil, t.TempDir()); svc != nil {
		t.Fatal("nil database must yield nil service")
	}
	if svc := newVisionService(enabled, &sql.DB{}, ""); svc != nil {
		t.Fatal("empty root must yield nil service")
	}
}

func TestVisionStoreAdapterFailsClosed(t *testing.T) {
	t.Parallel()
	adapter := storage.NewVisionStore(nil)
	if _, err := adapter.Put(t.Context(), bytes.NewReader([]byte("x")), nil); err == nil {
		t.Fatal("nil inner Put must fail")
	}
	if err := adapter.Unlink(t.Context(), "art-1"); err == nil {
		t.Fatal("nil inner Unlink must fail")
	}
	var nilCtx context.Context
	if _, err := adapter.Put(nilCtx, bytes.NewReader([]byte("x")), nil); err == nil {
		t.Fatal("nil context must fail")
	}
}

func TestVisionRecorderObserverForwardsBuckets(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	recorder, err := telemetry.NewVisionRecorder(mp)
	if err != nil {
		t.Fatalf("NewVisionRecorder: %v", err)
	}
	observer := recorder.VisionObserver()
	if observer == nil {
		t.Fatal("observer is nil")
	}
	observer(context.Background(), &vision.Observation{
		Operation:    "ingest",
		Result:       "ok",
		MIME:         "image/png",
		Images:       1,
		Version:      "v1",
		EncodedBytes: 1 << 16,
		Pixels:       1 << 18,
	})
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	found := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricVisionOperationsTotal {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				if v, ok := dp.Attributes.Value(attribute.Key(telemetry.AttrVisionImages)); ok && v.AsInt64() == 1 {
					if _, ok := dp.Attributes.Value(attribute.Key(telemetry.AttrVisionSizeBucket)); ok {
						if _, ok := dp.Attributes.Value(attribute.Key(telemetry.AttrVisionPixelsBucket)); ok {
							found = true
						}
					}
				}
			}
		}
	}
	if !found {
		t.Error("observer did not forward images/size/pixels bucket labels")
	}
}

type sessionAwareArtifactStore struct {
	blobs map[string][]byte
	meta  map[string]storage.ArtifactMetadata
}

func (s *sessionAwareArtifactStore) Put(context.Context, io.Reader, *storage.ArtifactMetadata) (storage.ArtifactRef, error) {
	return storage.ArtifactRef{}, nil
}

func (s *sessionAwareArtifactStore) Open(_ context.Context, refID string) (io.ReadCloser, storage.ArtifactMetadata, error) {
	data, ok := s.blobs[refID]
	if !ok {
		return nil, storage.ArtifactMetadata{}, sql.ErrNoRows
	}
	return io.NopCloser(bytes.NewReader(data)), s.meta[refID], nil
}

func (s *sessionAwareArtifactStore) Link(context.Context, *storage.ArtifactLink) error { return nil }
func (s *sessionAwareArtifactStore) Unlink(context.Context, string) error              { return nil }

func TestSessionArtifactOpenerEnforcesSessionOwnership(t *testing.T) {
	t.Parallel()
	opener := sessionArtifactOpener{
		store: &sessionAwareArtifactStore{
			blobs: map[string][]byte{"art-1": []byte("pngdata")},
			meta: map[string]storage.ArtifactMetadata{
				"art-1": {ID: "art-1", SessionID: "sess-a", Filename: "shot.png"},
			},
		},
	}

	stream, filename, err := opener.OpenForSession(t.Context(), "sess-a", "art-1")
	if err != nil {
		t.Fatalf("same-session OpenForSession: %v", err)
	}
	defer func() { _ = stream.Close() }()
	got, err := io.ReadAll(stream)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(got) != "pngdata" || filename != "shot.png" {
		t.Fatalf("got (%q, %q), want (pngdata, shot.png)", string(got), filename)
	}

	_, _, crossErr := opener.OpenForSession(t.Context(), "sess-b", "art-1")
	_, _, missingErr := opener.OpenForSession(t.Context(), "sess-b", "art-missing")
	if !fault.HasCode(crossErr, vision.ErrorCodeVisionArtifactUnavailable) {
		t.Fatalf("crossErr = %v, want vision_artifact_unavailable", crossErr)
	}
	if !fault.HasCode(missingErr, vision.ErrorCodeVisionArtifactUnavailable) {
		t.Fatalf("missingErr = %v, want vision_artifact_unavailable", missingErr)
	}
	if crossErr.Error() != missingErr.Error() {
		t.Fatalf("crossErr %q != missingErr %q", crossErr.Error(), missingErr.Error())
	}
}
