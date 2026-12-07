package dist

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
)

const (
	browsersSubdirName    = "browsers"
	bundleSubdirName      = "bundle"
	treeDigestFileName    = "tree.sha256"
	installStagingPrefix  = ".install-"
	maxUpstreamRedirects  = 3
	defaultUpstreamTime   = 10 * time.Minute
	maxZipEntries         = 4096
	sealedDirMode         = 0o500
	sealedExecFileMode    = 0o500
	sealedRegularFileMode = 0o400
)

type InstalledRuntime struct {
	ID         string `json:"id"`
	Version    string `json:"version"`
	SHA256     string `json:"sha256"`
	TreeSHA256 string `json:"tree_sha256"`
	BundleDir  string `json:"-"`
	Executable string `json:"-"`
}

type VerificationResult struct {
	ID             string        `json:"id"`
	Version        string        `json:"version"`
	Installed      bool          `json:"installed"`
	Verified       bool          `json:"verified"`
	TreeSHA256     string        `json:"tree_sha256,omitempty"`
	BundleDir      string        `json:"-"`
	Executable     string        `json:"-"`
	PinAge         time.Duration `json:"-"`
	PinAgeDays     int           `json:"pin_age_days"`
	PinStale       bool          `json:"pin_stale"`
	FailureSummary string        `json:"failure_summary,omitempty"`
}

type RemovedRuntime struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Removed bool   `json:"removed"`
}

type StoreOptions struct {
	DataRoot   string
	Manifest   *Manifest
	HTTPClient *http.Client
	Resolver   egress.Resolver
	Now        func() time.Time
}

type Store struct {
	rootDir    string
	manifest   *Manifest
	httpClient *http.Client
	resolver   egress.Resolver
	now        func() time.Time
}

func NewStore(opts StoreOptions) (*Store, error) {
	if strings.TrimSpace(opts.DataRoot) == "" || !filepath.IsAbs(opts.DataRoot) {
		return nil, Errorf(ErrorCodeInvalidArgument, "browser store data root must be an absolute path")
	}
	manifest := opts.Manifest
	if manifest == nil {
		var err error
		manifest, err = EmbeddedManifest()
		if err != nil {
			return nil, err
		}
	} else if err := manifest.Validate(); err != nil {
		return nil, err
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Store{
		rootDir:    filepath.Join(filepath.Clean(opts.DataRoot), browsersSubdirName),
		manifest:   manifest,
		httpClient: opts.HTTPClient,
		resolver:   opts.Resolver,
		now:        now,
	}, nil
}

func (s *Store) Manifest() *Manifest {
	if s == nil {
		return nil
	}
	return s.manifest
}

func (s *Store) Entry(id string) (RuntimeEntry, error) {
	if s == nil {
		return RuntimeEntry{}, Errorf(ErrorCodeInvalidArgument, "browser store must not be nil")
	}
	entry, ok := s.manifest.Lookup(id)
	if !ok {
		return RuntimeEntry{}, Errorf(ErrorCodeNotFound, "unknown browser runtime %q", id)
	}
	return entry, nil
}

func (s *Store) InstallFromUpstream(ctx context.Context, id string) (InstalledRuntime, error) {
	if ctx == nil {
		return InstalledRuntime{}, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	entry, err := s.Entry(id)
	if err != nil {
		return InstalledRuntime{}, err
	}
	if existing, vErr := s.Verify(ctx, entry.ID, 0); vErr == nil && existing.Verified {
		return InstalledRuntime{
			ID:         entry.ID,
			Version:    entry.Version,
			SHA256:     entry.SHA256,
			TreeSHA256: existing.TreeSHA256,
			BundleDir:  existing.BundleDir,
			Executable: existing.Executable,
		}, nil
	}
	client := s.httpClient
	if client == nil {
		host := entry.DownloadHost()
		client = egress.NewAllowedHostsClient(s.resolver, []string{host}, maxUpstreamRedirects)
	}
	dlCtx, cancel := context.WithTimeout(ctx, defaultUpstreamTime)
	defer cancel()
	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, entry.DownloadURL, http.NoBody)
	if err != nil {
		return InstalledRuntime{}, Wrapf(ErrorCodeInstallFailed, err, "build browser download request")
	}
	resp, err := client.Do(req)
	if err != nil {
		return InstalledRuntime{}, Wrapf(ErrorCodeInstallFailed, err, "download browser runtime archive")
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return InstalledRuntime{}, Errorf(ErrorCodeInstallFailed, "browser download returned HTTP %d", resp.StatusCode)
	}
	return s.InstallFromReader(ctx, entry.ID, resp.Body)
}

func (s *Store) InstallFromReader(ctx context.Context, id string, archive io.Reader) (InstalledRuntime, error) {
	if ctx == nil {
		return InstalledRuntime{}, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if archive == nil {
		return InstalledRuntime{}, Errorf(ErrorCodeInvalidArgument, "archive reader must not be nil")
	}
	entry, err := s.Entry(id)
	if err != nil {
		return InstalledRuntime{}, err
	}
	unlock, err := acquireInstallLock(s.rootDir)
	if err != nil {
		return InstalledRuntime{}, err
	}
	defer unlock()

	runtimeDir := filepath.Join(s.rootDir, entry.ID)
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		return InstalledRuntime{}, Wrapf(ErrorCodeInstallFailed, err, "create browser runtime dir")
	}
	sweepStaleStaging(runtimeDir)

	finalDir := filepath.Join(runtimeDir, entry.Version)
	if existing, vErr := s.verifyInstalledDir(&entry, finalDir); vErr == nil && existing.Verified {
		if err := verifyReaderDigest(ctx, archive, &entry); err != nil {
			return InstalledRuntime{}, err
		}
		return InstalledRuntime{
			ID:         entry.ID,
			Version:    entry.Version,
			SHA256:     entry.SHA256,
			TreeSHA256: existing.TreeSHA256,
			BundleDir:  existing.BundleDir,
			Executable: existing.Executable,
		}, nil
	}

	stageName := installStagingPrefix + strings.ToLower(rand.Text()[:12])
	stageDir := filepath.Join(runtimeDir, stageName)
	if err := os.Mkdir(stageDir, 0o700); err != nil {
		return InstalledRuntime{}, Wrapf(ErrorCodeInstallFailed, err, "create browser staging dir")
	}
	defer func() { _ = removeWritable(stageDir) }()

	archiveFile, archiveSize, err := streamAndVerifyZip(ctx, stageDir, archive, &entry)
	if err != nil {
		return InstalledRuntime{}, err
	}

	bundleDir := filepath.Join(stageDir, bundleSubdirName)
	if err := os.Mkdir(bundleDir, 0o700); err != nil {
		_ = archiveFile.Close()
		return InstalledRuntime{}, Wrapf(ErrorCodeInstallFailed, err, "create bundle staging dir")
	}
	extractErr := extractZipConfined(ctx, archiveFile, archiveSize, bundleDir, entry.MaxExtractedBytes)
	_ = archiveFile.Close()
	_ = os.Remove(filepath.Join(stageDir, "archive.zip"))
	if extractErr != nil {
		return InstalledRuntime{}, extractErr
	}

	if err := verifyExecutableInBundle(bundleDir, entry.Executable); err != nil {
		return InstalledRuntime{}, err
	}

	treeDigest, err := computeTreeDigest(bundleDir)
	if err != nil {
		return InstalledRuntime{}, err
	}
	if err := writeSealedDigest(stageDir, treeDigest); err != nil {
		return InstalledRuntime{}, err
	}
	if err := sealDirectoryTree(bundleDir); err != nil {
		return InstalledRuntime{}, err
	}
	if err := os.Chmod(stageDir, sealedDirMode); err != nil {
		return InstalledRuntime{}, Wrapf(ErrorCodeInstallFailed, err, "seal browser staging dir")
	}

	if _, statErr := os.Stat(finalDir); statErr == nil {
		if rmErr := removeWritable(finalDir); rmErr != nil {
			return InstalledRuntime{}, Wrapf(ErrorCodeInstallFailed, rmErr, "replace damaged browser runtime")
		}
	}
	if err := os.Rename(stageDir, finalDir); err != nil {
		return InstalledRuntime{}, Wrapf(ErrorCodeInstallFailed, err, "commit browser runtime")
	}
	if err := syncDir(runtimeDir); err != nil {
		return InstalledRuntime{}, Wrapf(ErrorCodeInstallFailed, err, "sync browser runtime dir")
	}
	finalBundle := filepath.Join(finalDir, bundleSubdirName)
	return InstalledRuntime{
		ID:         entry.ID,
		Version:    entry.Version,
		SHA256:     entry.SHA256,
		TreeSHA256: treeDigest,
		BundleDir:  finalBundle,
		Executable: filepath.Join(finalBundle, filepath.FromSlash(entry.Executable)),
	}, nil
}

func (s *Store) Verify(_ context.Context, id string, maxPinAge time.Duration) (VerificationResult, error) {
	entry, err := s.Entry(id)
	if err != nil {
		return VerificationResult{}, err
	}
	res := VerificationResult{
		ID:      entry.ID,
		Version: entry.Version,
	}
	if rel := entry.ParsedReleaseDate(); !rel.IsZero() {
		age := s.now().UTC().Sub(rel)
		if age < 0 {
			age = 0
		}
		res.PinAge = age
		res.PinAgeDays = int(age / (24 * time.Hour))
		if maxPinAge > 0 && age > maxPinAge {
			res.PinStale = true
		}
	}
	versionDir := filepath.Join(s.rootDir, entry.ID, entry.Version)
	checked, verifyErr := s.verifyInstalledDir(&entry, versionDir)
	if verifyErr != nil {
		if errors.Is(verifyErr, os.ErrNotExist) {
			res.FailureSummary = "not installed"
			return res, nil
		}
		res.Installed = checked.Installed
		res.FailureSummary = "verification failed"
		return res, nil
	}
	res.Installed = checked.Installed
	res.Verified = checked.Verified
	res.TreeSHA256 = checked.TreeSHA256
	res.BundleDir = checked.BundleDir
	res.Executable = checked.Executable
	return res, nil
}

func (s *Store) Remove(_ context.Context, id string) (RemovedRuntime, error) {
	entry, err := s.Entry(id)
	if err != nil {
		return RemovedRuntime{}, err
	}
	unlock, err := acquireInstallLock(s.rootDir)
	if err != nil {
		return RemovedRuntime{}, err
	}
	defer unlock()
	runtimeDir := filepath.Join(s.rootDir, entry.ID)
	if _, err := os.Stat(runtimeDir); errors.Is(err, os.ErrNotExist) {
		return RemovedRuntime{ID: entry.ID, Version: entry.Version, Removed: false}, nil
	}
	if err := removeWritable(runtimeDir); err != nil {
		return RemovedRuntime{}, Wrapf(ErrorCodeInstallFailed, err, "remove browser runtime")
	}
	_ = syncDir(s.rootDir)
	return RemovedRuntime{ID: entry.ID, Version: entry.Version, Removed: true}, nil
}

func (s *Store) verifyInstalledDir(entry *RuntimeEntry, versionDir string) (VerificationResult, error) {
	res := VerificationResult{ID: entry.ID, Version: entry.Version}
	storeRoot, err := os.OpenRoot(s.rootDir)
	if err != nil {
		return res, err
	}
	defer func() { _ = storeRoot.Close() }()
	runtimeRoot, err := storeRoot.OpenRoot(entry.ID)
	if err != nil {
		return res, err
	}
	defer func() { _ = runtimeRoot.Close() }()
	root, err := runtimeRoot.OpenRoot(entry.Version)
	if err != nil {
		return res, err
	}
	defer func() { _ = root.Close() }()
	res.Installed = true
	rawDigest, err := root.ReadFile(treeDigestFileName)
	if err != nil {
		return res, err
	}
	expected := strings.TrimSpace(string(rawDigest))
	if !sha256HexPattern.MatchString(expected) {
		return res, Errorf(ErrorCodeChecksumMismatch, "malformed browser tree digest")
	}
	bundleRoot, err := root.OpenRoot(bundleSubdirName)
	if err != nil {
		return res, err
	}
	_ = bundleRoot.Close()
	bundleDir := filepath.Join(versionDir, bundleSubdirName)
	if err := verifyExecutableInBundle(bundleDir, entry.Executable); err != nil {
		return res, err
	}
	actual, err := computeTreeDigest(bundleDir)
	if err != nil {
		return res, err
	}
	if subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) != 1 {
		return res, Errorf(ErrorCodeChecksumMismatch, "browser runtime tree digest mismatch")
	}
	res.Verified = true
	res.TreeSHA256 = actual
	res.BundleDir = bundleDir
	res.Executable = filepath.Join(bundleDir, filepath.FromSlash(entry.Executable))
	return res, nil
}

func verifyReaderDigest(ctx context.Context, src io.Reader, entry *RuntimeEntry) error {
	hasher := sha256.New()
	written, err := copyWithContext(ctx, hasher, io.LimitReader(src, entry.MaxArchiveBytes+1))
	if err != nil {
		return Wrapf(ErrorCodeInstallFailed, err, "stream browser archive")
	}
	if written > entry.MaxArchiveBytes {
		return Errorf(ErrorCodeResourceExceeded, "browser archive exceeds maximum size")
	}
	gotHex := hex.EncodeToString(hasher.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(gotHex), []byte(entry.SHA256)) != 1 {
		return Errorf(ErrorCodeChecksumMismatch, "browser archive sha256 mismatch")
	}
	return nil
}

func streamAndVerifyZip(ctx context.Context, stageDir string, src io.Reader, entry *RuntimeEntry) (*os.File, int64, error) {
	root, err := os.OpenRoot(stageDir)
	if err != nil {
		return nil, 0, Wrapf(ErrorCodeInstallFailed, err, "open staging root")
	}
	defer func() { _ = root.Close() }()
	f, err := root.OpenFile("archive.zip", os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, 0, Wrapf(ErrorCodeInstallFailed, err, "create staging archive")
	}
	hasher := sha256.New()
	written, err := copyWithContext(ctx, io.MultiWriter(f, hasher), io.LimitReader(src, entry.MaxArchiveBytes+1))
	if err != nil {
		_ = f.Close()
		return nil, 0, Wrapf(ErrorCodeInstallFailed, err, "stream browser archive")
	}
	if written > entry.MaxArchiveBytes {
		_ = f.Close()
		return nil, 0, Errorf(ErrorCodeResourceExceeded, "browser archive exceeds maximum size")
	}
	gotHex := hex.EncodeToString(hasher.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(gotHex), []byte(entry.SHA256)) != 1 {
		_ = f.Close()
		return nil, 0, Errorf(ErrorCodeChecksumMismatch, "browser archive sha256 mismatch")
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, 0, Wrapf(ErrorCodeInstallFailed, err, "sync staged browser archive")
	}
	return f, written, nil
}

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buf := make([]byte, 32<<10)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			wn, writeErr := dst.Write(buf[:n])
			total += int64(wn)
			if writeErr != nil {
				return total, writeErr
			}
			if wn != n {
				return total, io.ErrShortWrite
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return total, nil
			}
			return total, readErr
		}
	}
}

func extractZipConfined(ctx context.Context, archiveFile *os.File, size int64, bundleDir string, maxExtracted int64) error {
	zr, err := zip.NewReader(archiveFile, size)
	if err != nil {
		return Wrapf(ErrorCodeInstallFailed, err, "open browser zip archive")
	}
	if len(zr.File) > maxZipEntries {
		return Errorf(ErrorCodeResourceExceeded, "browser archive exceeds maximum entry count")
	}
	root, err := os.OpenRoot(bundleDir)
	if err != nil {
		return Wrapf(ErrorCodeInstallFailed, err, "open bundle root")
	}
	defer func() { _ = root.Close() }()

	seenFiles := make(map[string]struct{}, len(zr.File))
	var totalExtracted int64
	for _, entry := range zr.File {
		if err := ctx.Err(); err != nil {
			return Wrapf(ErrorCodeInstallFailed, err, "browser archive extraction canceled")
		}
		mode := entry.Mode()
		if mode&os.ModeSymlink != 0 {
			return Errorf(ErrorCodeManifestInvalid, "browser archive must not contain symlinks")
		}
		if mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky|os.ModeDevice|os.ModeCharDevice|os.ModeNamedPipe|os.ModeSocket) != 0 {
			return Errorf(ErrorCodeManifestInvalid, "browser archive contains forbidden special file mode")
		}
		cleanRel, isDir, err := sanitizeZipEntryPath(entry.Name)
		if err != nil {
			return err
		}
		if cleanRel == "" {
			continue
		}
		if isDir || entry.FileInfo().IsDir() {
			if err := mkdirAllConfined(root, cleanRel); err != nil {
				return Wrapf(ErrorCodeInstallFailed, err, "create extracted directory")
			}
			continue
		}
		if _, dup := seenFiles[cleanRel]; dup {
			return Errorf(ErrorCodeManifestInvalid, "browser archive contains duplicate entry")
		}
		seenFiles[cleanRel] = struct{}{}
		if parent := path.Dir(cleanRel); parent != "." && parent != "" {
			if err := mkdirAllConfined(root, parent); err != nil {
				return Wrapf(ErrorCodeInstallFailed, err, "create extracted parent directory")
			}
		}
		remaining := maxExtracted - totalExtracted
		if remaining < 0 {
			return Errorf(ErrorCodeResourceExceeded, "extracted browser exceeds size cap")
		}
		perm := fs.FileMode(0o600)
		if mode&0o111 != 0 {
			perm = 0o700
		}
		n, err := extractOneZipFile(ctx, root, entry, cleanRel, perm, remaining)
		if err != nil {
			return err
		}
		totalExtracted += n
	}
	return nil
}

func extractOneZipFile(ctx context.Context, root *os.Root, entry *zip.File, rel string, perm fs.FileMode, maxBytes int64) (int64, error) {
	rc, err := entry.Open()
	if err != nil {
		return 0, Wrapf(ErrorCodeInstallFailed, err, "open zip entry")
	}
	defer func() { _ = rc.Close() }()
	out, err := root.OpenFile(rel, os.O_CREATE|os.O_WRONLY|os.O_EXCL, perm)
	if err != nil {
		return 0, Wrapf(ErrorCodeInstallFailed, err, "create extracted file")
	}
	n, copyErr := copyWithContext(ctx, out, io.LimitReader(rc, maxBytes+1))
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil {
		return n, Wrapf(ErrorCodeInstallFailed, copyErr, "extract zip entry")
	}
	if n > maxBytes {
		return n, Errorf(ErrorCodeResourceExceeded, "extracted browser exceeds size cap")
	}
	if err := errors.Join(syncErr, closeErr); err != nil {
		return n, Wrapf(ErrorCodeInstallFailed, err, "finalize extracted file")
	}
	return n, nil
}

func sanitizeZipEntryPath(raw string) (cleaned string, isDir bool, err error) {
	if raw == "" || strings.ContainsAny(raw, "\\\x00") || strings.HasPrefix(raw, "/") {
		return "", false, Errorf(ErrorCodeManifestInvalid, "invalid zip entry path")
	}
	isDir = strings.HasSuffix(raw, "/")
	trimmed := strings.TrimSuffix(raw, "/")
	if trimmed == "" || trimmed == "." {
		return "", true, nil
	}
	for part := range strings.SplitSeq(trimmed, "/") {
		if part == "" || part == "." || part == ".." {
			return "", false, Errorf(ErrorCodeManifestInvalid, "unsafe zip entry path")
		}
	}
	cleaned = path.Clean(trimmed)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", false, Errorf(ErrorCodeManifestInvalid, "unsafe zip entry path")
	}
	return cleaned, isDir, nil
}

func mkdirAllConfined(root *os.Root, rel string) error {
	parts := strings.Split(rel, "/")
	cur := ""
	for _, part := range parts {
		if cur == "" {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		if err := root.Mkdir(cur, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}

func verifyExecutableInBundle(bundleDir, relExec string) error {
	root, err := os.OpenRoot(bundleDir)
	if err != nil {
		return Wrapf(ErrorCodeNotInstalled, err, "open browser bundle")
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(relExec)
	if err != nil {
		return Wrapf(ErrorCodeNotInstalled, err, "stat browser executable")
	}
	if !info.Mode().IsRegular() || info.Mode()&0o100 == 0 {
		return Errorf(ErrorCodeChecksumMismatch, "browser executable is not an executable regular file")
	}
	return nil
}

func computeTreeDigest(bundleDir string) (string, error) {
	root, err := os.OpenRoot(bundleDir)
	if err != nil {
		return "", Wrapf(ErrorCodeInstallFailed, err, "open bundle for digest")
	}
	defer func() { _ = root.Close() }()
	var relPaths []string
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == "." {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return Errorf(ErrorCodeChecksumMismatch, "unexpected symlink in browser bundle")
		}
		relPaths = append(relPaths, p)
		return nil
	})
	if err != nil {
		return "", err
	}
	slices.Sort(relPaths)
	hasher := sha256.New()
	for _, rel := range relPaths {
		info, statErr := root.Lstat(rel)
		if statErr != nil {
			return "", statErr
		}
		if info.IsDir() {
			_, _ = fmt.Fprintf(hasher, "D %s\n", rel)
			continue
		}
		if !info.Mode().IsRegular() {
			return "", Errorf(ErrorCodeChecksumMismatch, "non-regular file in browser bundle")
		}
		execFlag := "0"
		if info.Mode()&0o100 != 0 {
			execFlag = "1"
		}
		fileHash, hashErr := hashRootFile(root, rel)
		if hashErr != nil {
			return "", hashErr
		}
		_, _ = fmt.Fprintf(hasher, "F %s %s %s\n", execFlag, rel, fileHash)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func hashRootFile(root *os.Root, rel string) (string, error) {
	f, err := root.Open(rel)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeSealedDigest(stageDir, digest string) error {
	root, err := os.OpenRoot(stageDir)
	if err != nil {
		return Wrapf(ErrorCodeInstallFailed, err, "open staging dir for digest")
	}
	defer func() { _ = root.Close() }()
	f, err := root.OpenFile(treeDigestFileName, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, sealedRegularFileMode)
	if err != nil {
		return Wrapf(ErrorCodeInstallFailed, err, "write browser tree digest")
	}
	_, writeErr := f.WriteString(digest + "\n")
	syncErr := f.Sync()
	closeErr := f.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return Wrapf(ErrorCodeInstallFailed, err, "finalize browser tree digest")
	}
	return nil
}

func sealDirectoryTree(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Wrapf(ErrorCodeInstallFailed, err, "open bundle root to seal")
	}
	defer func() { _ = root.Close() }()
	var dirs []string
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}
		info, err := root.Lstat(rel)
		if err != nil {
			return err
		}
		mode := fs.FileMode(sealedRegularFileMode)
		if info.Mode()&0o100 != 0 {
			mode = sealedExecFileMode
		}
		return root.Chmod(rel, mode)
	})
	if err != nil {
		return Wrapf(ErrorCodeInstallFailed, err, "seal browser bundle files")
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := root.Chmod(dirs[i], sealedDirMode); err != nil {
			return Wrapf(ErrorCodeInstallFailed, err, "seal browser bundle directory")
		}
	}
	return root.Chmod(".", sealedDirMode)
}

func removeWritable(dir string) error {
	parent := filepath.Dir(dir)
	base := filepath.Base(dir)
	parentRoot, err := os.OpenRoot(parent)
	if err != nil {
		return os.RemoveAll(dir)
	}
	defer func() { _ = parentRoot.Close() }()
	_ = parentRoot.Chmod(base, 0o700)
	subRoot, err := parentRoot.OpenRoot(base)
	if err == nil {
		_ = fs.WalkDir(subRoot.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				_ = subRoot.Chmod(rel, 0o700)
			} else {
				_ = subRoot.Chmod(rel, 0o600)
			}
			return nil
		})
		_ = subRoot.Close()
	}
	return parentRoot.RemoveAll(base)
}

func sweepStaleStaging(runtimeDir string) {
	entries, err := os.ReadDir(runtimeDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), installStagingPrefix) {
			_ = removeWritable(filepath.Join(runtimeDir, entry.Name()))
		}
	}
}

func syncDir(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	return errors.Join(syncErr, closeErr)
}
