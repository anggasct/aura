package dist

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	DefaultRuntimeID = "chrome-headless-shell"
	minArchiveCap    = 1024
	maxArchiveCap    = 1 << 30
	maxExtractedCap  = 2 << 30
)

//go:embed manifest.json
var embeddedManifestJSON []byte

var (
	runtimeIDPattern  = regexp.MustCompile(`^[a-z][a-z0-9-]{1,47}$`)
	versionPattern    = regexp.MustCompile(`^\d[0-9A-Za-z._+-]{0,63}$`)
	sha256HexPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	embeddedOnce      sync.Once
	embeddedManifest  *Manifest
	embeddedManifestE error
)

type Manifest struct {
	Runtimes []RuntimeEntry `json:"runtimes"`
}

type RuntimeEntry struct {
	ID                string `json:"id"`
	Version           string `json:"version"`
	ReleaseDate       string `json:"release_date"`
	DownloadURL       string `json:"download_url"`
	SHA256            string `json:"sha256"`
	Executable        string `json:"executable"`
	MaxArchiveBytes   int64  `json:"max_archive_bytes"`
	MaxExtractedBytes int64  `json:"max_extracted_bytes"`
}

func EmbeddedManifest() (*Manifest, error) {
	embeddedOnce.Do(func() {
		embeddedManifest, embeddedManifestE = ParseManifest(embeddedManifestJSON)
	})
	return embeddedManifest, embeddedManifestE
}

func ParseManifest(raw []byte) (*Manifest, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, Wrapf(ErrorCodeManifestInvalid, err, "decode browser manifest")
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, Errorf(ErrorCodeManifestInvalid, "trailing tokens in browser manifest")
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func (m *Manifest) Validate() error {
	if m == nil || len(m.Runtimes) == 0 {
		return Errorf(ErrorCodeManifestInvalid, "browser manifest must declare at least one runtime")
	}
	seen := make(map[string]struct{}, len(m.Runtimes))
	var problems []error
	for i := range m.Runtimes {
		entry := &m.Runtimes[i]
		if err := entry.Validate(); err != nil {
			problems = append(problems, err)
			continue
		}
		if _, dup := seen[entry.ID]; dup {
			problems = append(problems, Errorf(ErrorCodeManifestInvalid, "duplicate runtime id %q", entry.ID))
		}
		seen[entry.ID] = struct{}{}
	}
	return errors.Join(problems...)
}

func (e *RuntimeEntry) Validate() error {
	var problems []error
	if !runtimeIDPattern.MatchString(e.ID) {
		problems = append(problems, Errorf(ErrorCodeManifestInvalid, "invalid runtime id %q", e.ID))
	}
	if !versionPattern.MatchString(e.Version) {
		problems = append(problems, Errorf(ErrorCodeManifestInvalid, "invalid runtime version %q", e.Version))
	}
	if _, err := time.Parse(time.DateOnly, e.ReleaseDate); err != nil {
		problems = append(problems, Errorf(ErrorCodeManifestInvalid, "invalid release_date for %q", e.ID))
	}
	u, err := url.Parse(e.DownloadURL)
	if err != nil || u.Scheme != "https" || strings.TrimSpace(u.Hostname()) == "" || u.User != nil {
		problems = append(problems, Errorf(ErrorCodeManifestInvalid, "invalid download_url for %q", e.ID))
	}
	if !sha256HexPattern.MatchString(e.SHA256) {
		problems = append(problems, Errorf(ErrorCodeManifestInvalid, "invalid sha256 for %q", e.ID))
	}
	if !isSafeRelativePath(e.Executable) {
		problems = append(problems, Errorf(ErrorCodeManifestInvalid, "invalid executable path for %q", e.ID))
	}
	if e.MaxArchiveBytes < minArchiveCap || e.MaxArchiveBytes > maxArchiveCap {
		problems = append(problems, Errorf(ErrorCodeManifestInvalid, "max_archive_bytes out of range for %q", e.ID))
	}
	if e.MaxExtractedBytes < e.MaxArchiveBytes || e.MaxExtractedBytes > maxExtractedCap {
		problems = append(problems, Errorf(ErrorCodeManifestInvalid, "max_extracted_bytes out of range for %q", e.ID))
	}
	return errors.Join(problems...)
}

func (e *RuntimeEntry) ParsedReleaseDate() time.Time {
	t, err := time.Parse(time.DateOnly, e.ReleaseDate)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func (e *RuntimeEntry) DownloadHost() string {
	u, err := url.Parse(e.DownloadURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func (m *Manifest) Lookup(id string) (RuntimeEntry, bool) {
	if m == nil {
		return RuntimeEntry{}, false
	}
	if id == "" {
		id = DefaultRuntimeID
	}
	for i := range m.Runtimes {
		if m.Runtimes[i].ID == id {
			return m.Runtimes[i], true
		}
	}
	return RuntimeEntry{}, false
}

func isSafeRelativePath(raw string) bool {
	if raw == "" || strings.HasPrefix(raw, "/") || strings.ContainsAny(raw, "\\\x00") {
		return false
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || cleaned != raw {
		return false
	}
	return true
}
