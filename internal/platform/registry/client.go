package registry

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	registryDirName  = "registry"
	stateFileName    = "state.json"
	cacheIndexName   = "index.json"
	cacheSigName     = "index.json.sig"
	tmpDirName       = ".tmp"
	defaultRedirects = 5
)

type ClientOptions struct {
	HTTPClient *http.Client
	Resolver   egress.Resolver
	Now        func() time.Time
}

type Client struct {
	mu         sync.Mutex
	cfg        Config
	dataRoot   string
	httpClient *http.Client
	keys       map[string]ed25519.PublicKey
	now        func() time.Time
}

type registryState struct {
	RegistryID string            `json:"registry_id"`
	IndexURL   string            `json:"index_url"`
	LastSerial uint64            `json:"last_serial"`
	Serials    map[string]uint64 `json:"serials,omitempty"`
	FetchedAt  time.Time         `json:"fetched_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

func (s *registryState) lastSerialFor(registryID string) uint64 {
	if s == nil {
		return 0
	}
	if v, ok := s.Serials[registryID]; ok {
		return v
	}
	if s.RegistryID == registryID {
		return s.LastSerial
	}
	return 0
}

func classifyFetchError(err error, msg string) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if fault.HasCode(err, egress.ErrorCodeEgressDenied) {
		return err
	}
	return fault.Wrap(ErrorCodeFetchFailed, msg, err)
}

func NewClient(cfg *Config, dataRoot string, opts *ClientOptions) (*Client, error) {
	if cfg == nil {
		cfg = Default()
	}
	if err := cfg.Validate(); err != nil {
		return nil, errorf(ErrorCodeInvalidConfig, "invalid registry config: %v", err)
	}
	var keys map[string]ed25519.PublicKey
	if cfg.Enabled {
		var err error
		keys, err = EffectiveKeys(cfg.PublicKeys)
		if err != nil {
			return nil, err
		}
	}

	var httpClient *http.Client
	var resolver egress.Resolver
	nowFn := func() time.Time { return time.Now().UTC() }
	if opts != nil {
		httpClient = opts.HTTPClient
		resolver = opts.Resolver
		if opts.Now != nil {
			nowFn = opts.Now
		}
	}
	if httpClient == nil {
		httpClient = egress.NewAllowedHostsClient(resolver, cfg.AllowedDownloadHosts, defaultRedirects)
		httpClient.Timeout = time.Duration(cfg.RequestTimeout)
	}

	return &Client{
		cfg:        *cfg,
		dataRoot:   dataRoot,
		httpClient: httpClient,
		keys:       keys,
		now:        nowFn,
	}, nil
}

func (c *Client) Enabled() bool {
	return c != nil && c.cfg.Enabled
}

func (c *Client) LoadIndex(ctx context.Context) (*Index, error) {
	if !c.Enabled() {
		return nil, errorf(ErrorCodeRegistryDisabled, "curated registry is disabled")
	}
	if ctx == nil {
		return nil, errorf(ErrorCodeFetchFailed, "context is required")
	}
	now := c.now().UTC()

	c.mu.Lock()
	defer c.mu.Unlock()

	root, err := c.openRegistryRoot()
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	unlock, err := acquireStateLock(ctx, root)
	if err != nil {
		return nil, err
	}
	defer unlock()

	state, hasState, err := readState(root)
	if err != nil {
		return nil, err
	}
	elapsed := now.Sub(state.FetchedAt)
	if hasState && c.cfg.CacheTTL > 0 && !state.FetchedAt.IsZero() && elapsed >= 0 && elapsed < time.Duration(c.cfg.CacheTTL) && state.IndexURL == c.cfg.IndexURL {
		if cached, ok := c.loadCachedIndex(root, now); ok && cached.Serial >= state.lastSerialFor(cached.RegistryID) {
			return cached, nil
		}
	}

	rawIndex, err := c.fetchBytes(ctx, c.cfg.IndexURL, c.cfg.MaxIndexBytes, ErrorCodeIndexTooLarge)
	if err != nil {
		return nil, err
	}
	rawSig, err := c.fetchBytes(ctx, c.cfg.EffectiveSignatureURL(), MaxSignatureBytes, ErrorCodeSignatureInvalid)
	if err != nil {
		return nil, err
	}

	idx, err := VerifyAndParseIndex(rawIndex, rawSig, c.keys, c.cfg.AllowedDownloadHosts, c.cfg.MaxArchiveBytes, now)
	if err != nil {
		return nil, err
	}
	if hasState {
		if prev := state.lastSerialFor(idx.RegistryID); idx.Serial < prev {
			return nil, errorf(ErrorCodeIndexRollback, "registry index serial %d is older than last seen serial %d", idx.Serial, prev)
		}
	}

	serials := make(map[string]uint64, len(state.Serials)+2)
	if hasState {
		maps.Copy(serials, state.Serials)
		if state.RegistryID != "" && state.LastSerial > serials[state.RegistryID] {
			serials[state.RegistryID] = state.LastSerial
		}
	}
	serials[idx.RegistryID] = idx.Serial

	newState := registryState{
		RegistryID: idx.RegistryID,
		IndexURL:   c.cfg.IndexURL,
		LastSerial: idx.Serial,
		Serials:    serials,
		FetchedAt:  now,
		UpdatedAt:  now,
	}
	if err := writeFileAtomic(root, cacheIndexName, rawIndex); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(root, cacheSigName, rawSig); err != nil {
		return nil, err
	}
	stateBytes, err := json.Marshal(newState)
	if err != nil {
		return nil, errorf(ErrorCodeStorageFailed, "encode registry state: %v", err)
	}
	if err := writeFileAtomic(root, stateFileName, stateBytes); err != nil {
		return nil, err
	}
	return idx, nil
}

func (c *Client) FetchAndExtract(ctx context.Context, artifact Artifact, stageRoot *os.Root, limits ExtractLimits) error {
	if !c.Enabled() {
		return errorf(ErrorCodeRegistryDisabled, "curated registry is disabled")
	}
	if ctx == nil {
		return errorf(ErrorCodeFetchFailed, "context is required")
	}
	if stageRoot == nil {
		return errorf(ErrorCodeExtractInvalid, "staging root is required")
	}
	if artifact.SizeBytes < 1 || artifact.SizeBytes > c.cfg.MaxArchiveBytes {
		return errorf(ErrorCodeArchiveTooLarge, "artifact size %d exceeds max_archive_bytes", artifact.SizeBytes)
	}
	if !sha256HexPattern.MatchString(artifact.SHA256) {
		return errorf(ErrorCodeDigestMismatch, "invalid expected artifact sha256")
	}

	root, err := c.openRegistryRoot()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	if err := mkdirIfAbsent(root, tmpDirName); err != nil {
		return errorf(ErrorCodeStorageFailed, "create registry temp directory: %v", err)
	}
	tmpRoot, err := root.OpenRoot(tmpDirName)
	if err != nil {
		return errorf(ErrorCodeStorageFailed, "open registry temp directory: %v", err)
	}
	defer func() { _ = tmpRoot.Close() }()

	tmpName, err := randomTempName("artifact-")
	if err != nil {
		return err
	}
	tmpFile, err := tmpRoot.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return errorf(ErrorCodeStorageFailed, "create temp artifact file: %v", err)
	}
	defer func() {
		_ = tmpFile.Close()
		_ = tmpRoot.Remove(tmpName)
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, artifact.URL, http.NoBody)
	if err != nil {
		return errorf(ErrorCodeFetchFailed, "build artifact request: %v", err)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return classifyFetchError(err, "download artifact")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return errorf(ErrorCodeFetchFailed, "artifact download returned status %d", resp.StatusCode)
	}

	limit := min(c.cfg.MaxArchiveBytes, artifact.SizeBytes)
	hasher := sha256.New()
	written, err := io.Copy(tmpFile, io.TeeReader(io.LimitReader(resp.Body, limit+1), hasher))
	if err != nil {
		return classifyFetchError(err, "stream artifact")
	}
	if written > limit {
		return errorf(ErrorCodeArchiveTooLarge, "artifact exceeds declared or configured size limit")
	}
	if written != artifact.SizeBytes {
		return errorf(ErrorCodeDigestMismatch, "artifact byte count %d does not match declared %d", written, artifact.SizeBytes)
	}
	gotHex := hex.EncodeToString(hasher.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(gotHex), []byte(artifact.SHA256)) != 1 {
		return errorf(ErrorCodeDigestMismatch, "artifact sha256 mismatch")
	}

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		return errorf(ErrorCodeStorageFailed, "rewind temp artifact: %v", err)
	}
	return ExtractTarGz(ctx, tmpFile, stageRoot, limits)
}

func (c *Client) openRegistryRoot() (*os.Root, error) {
	if c.dataRoot == "" {
		return nil, errorf(ErrorCodeStorageFailed, "registry data root is required")
	}
	dir := filepath.Join(c.dataRoot, registryDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, errorf(ErrorCodeStorageFailed, "create registry directory: %v", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errorf(ErrorCodeStorageFailed, "open registry directory: %v", err)
	}
	return root, nil
}

func (c *Client) loadCachedIndex(root *os.Root, now time.Time) (*Index, bool) {
	rawIndex, err := readFileRoot(root, cacheIndexName, c.cfg.MaxIndexBytes)
	if err != nil {
		return nil, false
	}
	rawSig, err := readFileRoot(root, cacheSigName, MaxSignatureBytes)
	if err != nil {
		return nil, false
	}
	idx, err := VerifyAndParseIndex(rawIndex, rawSig, c.keys, c.cfg.AllowedDownloadHosts, c.cfg.MaxArchiveBytes, now)
	if err != nil {
		return nil, false
	}
	return idx, true
}

func (c *Client) fetchBytes(ctx context.Context, rawURL string, maxBytes int64, tooLargeCode ErrorCode) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, errorf(ErrorCodeFetchFailed, "build registry request: %v", err)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, classifyFetchError(err, "fetch registry resource")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, errorf(ErrorCodeFetchFailed, "registry resource returned status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, classifyFetchError(err, "read registry resource")
	}
	if int64(len(data)) > maxBytes {
		return nil, errorf(tooLargeCode, "registry resource exceeds %d bytes", maxBytes)
	}
	return data, nil
}

func readState(root *os.Root) (registryState, bool, error) {
	raw, err := readFileRoot(root, stateFileName, 64<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return registryState{}, false, nil
	}
	if err != nil {
		return registryState{}, false, errorf(ErrorCodeStorageFailed, "read registry state: %v", err)
	}
	var st registryState
	if err := json.Unmarshal(raw, &st); err != nil {
		return registryState{}, false, errorf(ErrorCodeStorageFailed, "corrupt registry state: %v", err)
	}
	return st, true, nil
}

func readFileRoot(root *os.Root, name string, maxBytes int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %s exceeds %d bytes", name, maxBytes)
	}
	return data, nil
}

func writeFileAtomic(root *os.Root, name string, data []byte) error {
	tmpName, err := randomTempName("." + name + "-")
	if err != nil {
		return err
	}
	f, err := root.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return errorf(ErrorCodeStorageFailed, "create temp file for %s: %v", name, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return errorf(ErrorCodeStorageFailed, "write temp file for %s: %v", name, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return errorf(ErrorCodeStorageFailed, "sync temp file for %s: %v", name, err)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpName)
		return errorf(ErrorCodeStorageFailed, "close temp file for %s: %v", name, err)
	}
	if err := root.Rename(tmpName, name); err != nil {
		_ = root.Remove(tmpName)
		return errorf(ErrorCodeStorageFailed, "commit %s: %v", name, err)
	}
	return nil
}

func randomTempName(prefix string) (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", errorf(ErrorCodeStorageFailed, "generate temp filename: %v", err)
	}
	return prefix + hex.EncodeToString(raw[:]) + ".tmp", nil
}
