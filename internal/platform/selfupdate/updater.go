package selfupdate

import (
	"archive/tar"
	"bufio"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	DefaultRepo         = "anggasct/aura"
	DefaultAPIBaseURL   = "https://api.github.com"
	DefaultFallbackTag  = "server-latest"
	DefaultServiceName  = "aura.service"
	DefaultProbeURL     = "http://127.0.0.1:8281/readyz"
	DefaultKeepBackups  = 3
	defaultReadyTimeout = 20 * time.Second
	defaultHTTPTimeout  = 2 * time.Minute
	rollbackTimeout     = 30 * time.Second

	maxAPIBytes             = 4 << 20
	maxChecksumBytes        = 1 << 20
	maxArchiveBytes         = 256 << 20
	maxBinaryBytes          = 256 << 20
	maxDecompressedTarBytes = 512 << 20
	maxTarEntries           = 1024
	maxRedirectHops         = 10

	StatusUpToDate        = "up_to_date"
	StatusUpdateAvailable = "update_available"
	StatusUpdated         = "updated"
	StatusRolledBack      = "rolled_back"
	StatusRollbackFailed  = "rollback_failed"
)

var (
	validRepoPattern    = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	validVersionPattern = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,128}$`)
	validHexCommit      = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)
	bodyCommitPattern   = regexp.MustCompile("`([0-9a-fA-F]{7,40})`")
)

type BuildMeta struct {
	Version  string `json:"version"`
	Commit   string `json:"commit"`
	Built    string `json:"built,omitempty"`
	Platform string `json:"platform,omitempty"`
	Profile  string `json:"profile,omitempty"`
}

type Deps struct {
	HTTPClient  *http.Client
	APIBaseURL  string
	Service     ServiceController
	Verifier    BinaryVerifier
	Current     BuildMeta
	GOOS        string
	GOARCH      string
	BinaryPath  string
	FallbackTag string
}

type Request struct {
	Repo         string
	Version      string
	CheckOnly    bool
	Rollback     bool
	Force        bool
	NoRestart    bool
	ServiceName  string
	ProbeURL     string
	ReadyTimeout time.Duration
	KeepBackups  int
}

type Result struct {
	Status           string `json:"status"`
	PreviousVersion  string `json:"previous_version"`
	PreviousCommit   string `json:"previous_commit"`
	TargetTag        string `json:"target_tag,omitempty"`
	TargetVersion    string `json:"target_version,omitempty"`
	TargetCommit     string `json:"target_commit,omitempty"`
	BinaryPath       string `json:"binary_path"`
	BackupPath       string `json:"backup_path,omitempty"`
	AssetName        string `json:"asset_name,omitempty"`
	SHA256           string `json:"sha256,omitempty"`
	ServiceRestarted bool   `json:"service_restarted"`
	RolledBack       bool   `json:"rolled_back"`
	UpdateAvailable  bool   `json:"update_available"`
}

type Updater struct {
	client      *http.Client
	apiBaseURL  string
	service     ServiceController
	verifier    BinaryVerifier
	current     BuildMeta
	goos        string
	goarch      string
	binaryPath  string
	fallbackTag string
}

func New(deps *Deps) (*Updater, error) {
	if deps == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "selfupdate deps must not be nil")
	}
	apiBase := strings.TrimRight(strings.TrimSpace(deps.APIBaseURL), "/")
	if apiBase == "" {
		apiBase = DefaultAPIBaseURL
	}
	if err := validateBaseURL(apiBase); err != nil {
		return nil, err
	}
	baseClient := deps.HTTPClient
	if baseClient == nil {
		baseClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	service := deps.Service
	if service == nil {
		service = NewSystemdController(nil)
	}
	verifier := deps.Verifier
	if verifier == nil {
		verifier = NewExecVersionVerifier()
	}
	goos := cmp.Or(strings.TrimSpace(deps.GOOS), runtime.GOOS)
	goarch := cmp.Or(strings.TrimSpace(deps.GOARCH), runtime.GOARCH)
	fallbackTag := cmp.Or(strings.TrimSpace(deps.FallbackTag), DefaultFallbackTag)
	updater := &Updater{
		apiBaseURL:  apiBase,
		service:     service,
		verifier:    verifier,
		current:     deps.Current,
		goos:        goos,
		goarch:      goarch,
		binaryPath:  strings.TrimSpace(deps.BinaryPath),
		fallbackTag: fallbackTag,
	}
	clonedClient := *baseClient
	clonedClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirectHops {
			return fault.New(ErrorCodeNetworkFailed, "too many HTTP redirects")
		}
		if err := updater.validateDownloadURL(req.URL.String()); err != nil {
			return err
		}
		if baseClient.CheckRedirect != nil {
			return baseClient.CheckRedirect(req, via)
		}
		return nil
	}
	updater.client = &clonedClient
	return updater, nil
}

func (u *Updater) Run(ctx context.Context, req *Request) (Result, error) {
	if u == nil {
		return Result{}, fault.New(ErrorCodeInvalidArgument, "updater is nil")
	}
	if req == nil {
		return Result{}, fault.New(ErrorCodeInvalidArgument, "update request must not be nil")
	}
	if req.CheckOnly && req.Rollback {
		return Result{}, fault.New(ErrorCodeInvalidArgument, "--check and --rollback cannot be used together")
	}
	targetPath, err := u.resolveTargetBinaryPath()
	if err != nil {
		return Result{}, err
	}
	serviceName := cmp.Or(strings.TrimSpace(req.ServiceName), DefaultServiceName)
	probeURL := cmp.Or(strings.TrimSpace(req.ProbeURL), DefaultProbeURL)
	readyTimeout := req.ReadyTimeout
	if readyTimeout <= 0 {
		readyTimeout = defaultReadyTimeout
	}
	keepBackups := req.KeepBackups
	if keepBackups <= 0 {
		keepBackups = DefaultKeepBackups
	}
	if req.Rollback {
		return u.rollback(ctx, targetPath, serviceName, probeURL, readyTimeout, req.NoRestart)
	}

	repo := cmp.Or(strings.TrimSpace(req.Repo), DefaultRepo)
	if !validRepoPattern.MatchString(repo) {
		return Result{}, fault.New(ErrorCodeInvalidArgument, "repo must use owner/name format")
	}
	version := cmp.Or(strings.TrimSpace(req.Version), "latest")
	if !validVersionPattern.MatchString(version) {
		return Result{}, fault.New(ErrorCodeInvalidArgument, "invalid version tag")
	}
	if u.goos != "linux" && u.goos != "darwin" {
		return Result{}, fault.New(ErrorCodeUnsupportedPlatform, fmt.Sprintf("self-update is not supported on %s/%s", u.goos, u.goarch))
	}

	release, err := u.fetchRelease(ctx, repo, version)
	if err != nil {
		return Result{}, err
	}
	archiveAsset, checksumAsset, err := selectReleaseAssets(release, u.goos, u.goarch)
	if err != nil {
		return Result{}, err
	}
	targetCommit := extractReleaseCommit(release)
	upToDate := isAlreadyUpToDate(&u.current, release.TagName, targetCommit)

	res := Result{
		PreviousVersion: u.current.Version,
		PreviousCommit:  u.current.Commit,
		TargetTag:       release.TagName,
		TargetVersion:   release.TagName,
		TargetCommit:    shortCommit(targetCommit),
		BinaryPath:      targetPath,
		AssetName:       archiveAsset.Name,
		UpdateAvailable: !upToDate,
	}
	if req.CheckOnly {
		if upToDate {
			res.Status = StatusUpToDate
		} else {
			res.Status = StatusUpdateAvailable
		}
		return res, nil
	}
	if upToDate && !req.Force {
		res.Status = StatusUpToDate
		return res, nil
	}

	if err := u.validateDownloadURL(archiveAsset.DownloadURL); err != nil {
		return Result{}, err
	}
	if err := u.validateDownloadURL(checksumAsset.DownloadURL); err != nil {
		return Result{}, err
	}

	stageDir, err := os.MkdirTemp(filepath.Dir(targetPath), ".aura-update-*")
	if err != nil {
		return Result{}, fault.Wrap(ErrorCodeSwapFailed, "failed to create staging directory next to aura binary", err)
	}
	defer func() {
		_ = os.RemoveAll(stageDir)
	}()

	checksums, err := u.downloadChecksums(ctx, checksumAsset.DownloadURL)
	if err != nil {
		return Result{}, err
	}
	expectedHash, ok := checksums[archiveAsset.Name]
	if !ok {
		return Result{}, fault.New(ErrorCodeChecksumMismatch, "checksum manifest does not list "+archiveAsset.Name)
	}

	archivePath := filepath.Join(stageDir, "release.tar.gz")
	actualHash, err := u.downloadToFile(ctx, archiveAsset.DownloadURL, archivePath, maxArchiveBytes)
	if err != nil {
		return Result{}, err
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(actualHash)), []byte(strings.ToLower(expectedHash))) != 1 {
		return Result{}, fault.New(ErrorCodeChecksumMismatch, "SHA-256 mismatch for "+archiveAsset.Name)
	}
	res.SHA256 = actualHash

	stagedBinary := filepath.Join(stageDir, "aura")
	if err := extractAuraBinary(archivePath, stagedBinary); err != nil {
		return Result{}, err
	}
	newMeta, err := u.verifier.Verify(ctx, stagedBinary)
	if err != nil {
		return Result{}, err
	}
	if newMeta.Version != "" {
		res.TargetVersion = newMeta.Version
	}
	if newMeta.Commit != "" {
		res.TargetCommit = shortCommit(newMeta.Commit)
	}

	backupPath, err := createBackup(targetPath)
	if err != nil {
		return Result{}, err
	}
	res.BackupPath = backupPath

	wasActive := false
	if !req.NoRestart {
		wasActive, err = u.service.IsActive(ctx, serviceName)
		if err != nil {
			return Result{}, err
		}
	}

	if err := os.Rename(stagedBinary, targetPath); err != nil {
		return Result{}, fault.Wrap(ErrorCodeSwapFailed, "failed to replace aura binary atomically", err)
	}
	_ = syncDir(filepath.Dir(targetPath))

	if wasActive {
		if err := u.restartAndVerify(ctx, serviceName, probeURL, readyTimeout); err != nil {
			rbErr := restoreAndRestart(ctx, backupPath, targetPath, serviceName, u.service)
			if rbErr != nil {
				res.Status = StatusRollbackFailed
				res.RolledBack = false
				res.ServiceRestarted = false
				return res, fault.Wrap(ErrorCodeHealthCheckFailed, "update failed health check and automatic rollback also failed", errors.Join(err, rbErr))
			}
			res.Status = StatusRolledBack
			res.RolledBack = true
			res.ServiceRestarted = true
			return res, fault.Wrap(ErrorCodeHealthCheckFailed, "update failed health check and was automatically rolled back", err)
		}
		res.ServiceRestarted = true
	}

	pruneBackups(targetPath, keepBackups)
	res.Status = StatusUpdated
	res.UpdateAvailable = false
	return res, nil
}

func (u *Updater) rollback(ctx context.Context, targetPath, serviceName, probeURL string, readyTimeout time.Duration, noRestart bool) (Result, error) {
	backups, err := listBackups(targetPath)
	if err != nil {
		return Result{}, fault.Wrap(ErrorCodeRollbackUnavailable, "failed to inspect backup binaries", err)
	}
	if len(backups) == 0 {
		return Result{}, fault.New(ErrorCodeRollbackUnavailable, "no backup binary available for rollback")
	}
	latestBackup := backups[0]
	meta, err := u.verifier.Verify(ctx, latestBackup)
	if err != nil {
		return Result{}, fault.Wrap(ErrorCodeBinaryInvalid, "backup binary failed verification", err)
	}

	stageDir, err := os.MkdirTemp(filepath.Dir(targetPath), ".aura-rollback-*")
	if err != nil {
		return Result{}, fault.Wrap(ErrorCodeSwapFailed, "failed to create rollback staging directory", err)
	}
	defer func() {
		_ = os.RemoveAll(stageDir)
	}()
	staged := filepath.Join(stageDir, "aura")
	if err := copyExecutable(latestBackup, staged); err != nil {
		return Result{}, fault.Wrap(ErrorCodeSwapFailed, "failed to stage backup binary for rollback", err)
	}

	wasActive := false
	if !noRestart {
		wasActive, err = u.service.IsActive(ctx, serviceName)
		if err != nil {
			return Result{}, err
		}
	}

	if err := os.Rename(staged, targetPath); err != nil {
		return Result{}, fault.Wrap(ErrorCodeSwapFailed, "failed to swap rollback binary into place", err)
	}
	_ = syncDir(filepath.Dir(targetPath))

	res := Result{
		Status:          StatusRolledBack,
		PreviousVersion: u.current.Version,
		PreviousCommit:  u.current.Commit,
		TargetVersion:   meta.Version,
		TargetCommit:    shortCommit(meta.Commit),
		BinaryPath:      targetPath,
		BackupPath:      latestBackup,
		RolledBack:      true,
	}

	if wasActive {
		if err := u.restartAndVerify(ctx, serviceName, probeURL, readyTimeout); err != nil {
			return res, err
		}
		res.ServiceRestarted = true
	}
	return res, nil
}

func (u *Updater) restartAndVerify(ctx context.Context, serviceName, probeURL string, readyTimeout time.Duration) error {
	if err := u.service.Restart(ctx, serviceName); err != nil {
		return err
	}
	return u.service.WaitReady(ctx, probeURL, readyTimeout)
}

func restoreAndRestart(ctx context.Context, backupPath, targetPath, serviceName string, svc ServiceController) error {
	stageDir, err := os.MkdirTemp(filepath.Dir(targetPath), ".aura-auto-rb-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = os.RemoveAll(stageDir)
	}()
	staged := filepath.Join(stageDir, "aura")
	if err := copyExecutable(backupPath, staged); err != nil {
		return err
	}
	if err := os.Rename(staged, targetPath); err != nil {
		return err
	}
	_ = syncDir(filepath.Dir(targetPath))
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
	defer cancel()
	return svc.Restart(rbCtx, serviceName)
}

type githubRelease struct {
	TagName         string        `json:"tag_name"`
	TargetCommitish string        `json:"target_commitish"`
	Prerelease      bool          `json:"prerelease"`
	Body            string        `json:"body"`
	Assets          []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name        string `json:"name"`
	DownloadURL string `json:"browser_download_url"`
	Size        int64  `json:"size"`
}

func (u *Updater) fetchRelease(ctx context.Context, repo, version string) (*githubRelease, error) {
	if version == "latest" {
		rel, statusCode, err := u.fetchReleaseURL(ctx, fmt.Sprintf("%s/repos/%s/releases/latest", u.apiBaseURL, repo))
		if err == nil {
			return rel, nil
		}
		if statusCode != http.StatusNotFound {
			return nil, err
		}
		fallbackRel, _, fallbackErr := u.fetchReleaseURL(ctx, fmt.Sprintf("%s/repos/%s/releases/tags/%s", u.apiBaseURL, repo, url.PathEscape(u.fallbackTag)))
		if fallbackErr != nil {
			return nil, fallbackErr
		}
		return fallbackRel, nil
	}
	rel, _, err := u.fetchReleaseURL(ctx, fmt.Sprintf("%s/repos/%s/releases/tags/%s", u.apiBaseURL, repo, url.PathEscape(version)))
	if err != nil {
		return nil, err
	}
	return rel, nil
}

func (u *Updater) fetchReleaseURL(ctx context.Context, endpoint string) (*githubRelease, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return nil, 0, fault.Wrap(ErrorCodeNetworkFailed, "failed to construct release request", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent(u.current.Version))
	resp, err := u.client.Do(req)
	if err != nil {
		return nil, 0, fault.Wrap(ErrorCodeNetworkFailed, "failed to query release metadata", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	body, err := readBounded(resp.Body, maxAPIBytes)
	if err != nil {
		return nil, resp.StatusCode, fault.Wrap(ErrorCodeNetworkFailed, "failed to read release metadata", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, resp.StatusCode, fault.New(ErrorCodeReleaseNotFound, "requested release was not found")
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, resp.StatusCode, fault.New(ErrorCodeNetworkFailed, fmt.Sprintf("release server returned HTTP %d", resp.StatusCode))
	}
	var release githubRelease
	if err := json.Unmarshal(body, &release); err != nil {
		return nil, resp.StatusCode, fault.Wrap(ErrorCodeNetworkFailed, "release metadata response is invalid JSON", err)
	}
	if strings.TrimSpace(release.TagName) == "" {
		return nil, resp.StatusCode, fault.New(ErrorCodeReleaseNotFound, "release metadata is missing tag_name")
	}
	return &release, resp.StatusCode, nil
}

func selectReleaseAssets(release *githubRelease, goos, goarch string) (archive, checksum githubAsset, err error) {
	if release == nil {
		return githubAsset{}, githubAsset{}, fault.New(ErrorCodeReleaseNotFound, "release metadata is nil")
	}
	canonicalArchive := fmt.Sprintf("aura-%s-%s.tar.gz", goos, goarch)
	suffixArchive := fmt.Sprintf("_%s_%s.tar.gz", goos, goarch)
	for i := range release.Assets {
		asset := release.Assets[i]
		if !isSafeAssetName(asset.Name) {
			continue
		}
		switch {
		case asset.Name == canonicalArchive:
			archive = asset
		case archive.Name == "" && strings.HasPrefix(asset.Name, "aura_") && strings.HasSuffix(asset.Name, suffixArchive):
			archive = asset
		case asset.Name == "SHA256SUMS.txt":
			checksum = asset
		case checksum.Name == "" && (asset.Name == "checksums.txt" || strings.HasSuffix(asset.Name, "_checksums.txt")):
			checksum = asset
		}
	}
	if archive.Name == "" || archive.DownloadURL == "" {
		return githubAsset{}, githubAsset{}, fault.New(ErrorCodeUnsupportedPlatform, fmt.Sprintf("release %s does not include a prebuilt archive for %s/%s", release.TagName, goos, goarch))
	}
	if checksum.Name == "" || checksum.DownloadURL == "" {
		return githubAsset{}, githubAsset{}, fault.New(ErrorCodeChecksumMismatch, fmt.Sprintf("release %s is missing a SHA-256 checksum manifest", release.TagName))
	}
	return archive, checksum, nil
}

func (u *Updater) downloadChecksums(ctx context.Context, rawURL string) (map[string]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeNetworkFailed, "failed to construct checksum request", err)
	}
	req.Header.Set("User-Agent", userAgent(u.current.Version))
	resp, err := u.client.Do(req)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeNetworkFailed, "failed to download checksum manifest", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fault.New(ErrorCodeNetworkFailed, fmt.Sprintf("checksum download returned HTTP %d", resp.StatusCode))
	}
	raw, err := readBounded(resp.Body, maxChecksumBytes)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeNetworkFailed, "failed to read checksum manifest", err)
	}
	return parseChecksums(string(raw))
}

func parseChecksums(content string) (map[string]string, error) {
	out := map[string]string{}
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		digest := strings.ToLower(fields[0])
		if len(digest) != 64 {
			continue
		}
		if _, err := hex.DecodeString(digest); err != nil {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		out[path.Base(name)] = digest
	}
	if err := scanner.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeChecksumMismatch, "failed to parse checksum manifest", err)
	}
	if len(out) == 0 {
		return nil, fault.New(ErrorCodeChecksumMismatch, "checksum manifest contains no valid SHA-256 entries")
	}
	return out, nil
}

func (u *Updater) downloadToFile(ctx context.Context, rawURL, dstPath string, maxBytes int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return "", fault.Wrap(ErrorCodeNetworkFailed, "failed to construct download request", err)
	}
	req.Header.Set("User-Agent", userAgent(u.current.Version))
	resp, err := u.client.Do(req)
	if err != nil {
		return "", fault.Wrap(ErrorCodeNetworkFailed, "failed to download release archive", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return "", fault.New(ErrorCodeNetworkFailed, fmt.Sprintf("archive download returned HTTP %d", resp.StatusCode))
	}
	root, err := os.OpenRoot(filepath.Dir(dstPath))
	if err != nil {
		return "", fault.Wrap(ErrorCodeSwapFailed, "failed to open staging directory", err)
	}
	defer func() {
		_ = root.Close()
	}()
	file, err := root.OpenFile(filepath.Base(dstPath), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", fault.Wrap(ErrorCodeSwapFailed, "failed to create archive staging file", err)
	}
	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, maxBytes+1)
	written, copyErr := io.Copy(io.MultiWriter(file, hasher), limited)
	closeErr := file.Close()
	if copyErr != nil {
		return "", fault.Wrap(ErrorCodeNetworkFailed, "failed while downloading release archive", copyErr)
	}
	if closeErr != nil {
		return "", fault.Wrap(ErrorCodeSwapFailed, "failed to flush release archive", closeErr)
	}
	if written > maxBytes {
		return "", fault.New(ErrorCodeArchiveInvalid, "release archive exceeded maximum permitted size")
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func extractAuraBinary(archivePath, dstPath string) error {
	srcRoot, err := os.OpenRoot(filepath.Dir(archivePath))
	if err != nil {
		return fault.Wrap(ErrorCodeArchiveInvalid, "failed to open archive directory", err)
	}
	defer func() {
		_ = srcRoot.Close()
	}()
	f, err := srcRoot.Open(filepath.Base(archivePath))
	if err != nil {
		return fault.Wrap(ErrorCodeArchiveInvalid, "failed to open downloaded archive", err)
	}
	defer func() {
		_ = f.Close()
	}()
	dstRoot, err := os.OpenRoot(filepath.Dir(dstPath))
	if err != nil {
		return fault.Wrap(ErrorCodeSwapFailed, "failed to open staged binary directory", err)
	}
	defer func() {
		_ = dstRoot.Close()
	}()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fault.Wrap(ErrorCodeArchiveInvalid, "archive is not valid gzip", err)
	}
	defer func() {
		_ = gz.Close()
	}()
	limitedTar := io.LimitReader(gz, maxDecompressedTarBytes+1)
	tr := tar.NewReader(limitedTar)
	found := false
	entries := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fault.Wrap(ErrorCodeArchiveInvalid, "archive tar stream is corrupt", err)
		}
		entries++
		if entries > maxTarEntries {
			return fault.New(ErrorCodeArchiveInvalid, "archive exceeded maximum permitted entry count")
		}
		if !isSafeTarEntryName(hdr.Name) {
			return fault.New(ErrorCodeArchiveInvalid, "archive contains unsafe path traversal entry")
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return fault.New(ErrorCodeArchiveInvalid, "archive contains disallowed symlink or hardlink entry")
		}
		cleaned := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if path.Base(cleaned) != "aura" {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return fault.New(ErrorCodeArchiveInvalid, "archive aura entry is not a regular file")
		}
		if found {
			return fault.New(ErrorCodeArchiveInvalid, "archive contains multiple aura binaries")
		}
		out, err := dstRoot.OpenFile(filepath.Base(dstPath), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return fault.Wrap(ErrorCodeSwapFailed, "failed to create staged binary file", err)
		}
		written, copyErr := io.Copy(out, io.LimitReader(tr, maxBinaryBytes+1))
		syncErr := out.Sync()
		closeErr := out.Close()
		if copyErr != nil {
			return fault.Wrap(ErrorCodeArchiveInvalid, "failed to extract aura binary from archive", copyErr)
		}
		if syncErr != nil || closeErr != nil {
			return fault.Wrap(ErrorCodeSwapFailed, "failed to finalize staged aura binary", errors.Join(syncErr, closeErr))
		}
		if written == 0 || written > maxBinaryBytes {
			return fault.New(ErrorCodeArchiveInvalid, "extracted aura binary size is invalid")
		}
		found = true
	}
	if !found {
		return fault.New(ErrorCodeArchiveInvalid, "release archive does not contain an aura binary")
	}
	return nil
}

func isSafeAssetName(name string) bool {
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
		return false
	}
	return path.Base(name) == name
}

func isSafeTarEntryName(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
		return false
	}
	cleaned := path.Clean(name)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return false
	}
	return true
}

func createBackup(targetPath string) (string, error) {
	root, err := os.OpenRoot(filepath.Dir(targetPath))
	if err != nil {
		return "", fault.Wrap(ErrorCodeSwapFailed, "failed to open aura binary directory", err)
	}
	defer func() {
		_ = root.Close()
	}()
	f, err := root.Open(filepath.Base(targetPath))
	if err != nil {
		return "", fault.Wrap(ErrorCodeSwapFailed, "failed to read current aura binary for backup", err)
	}
	defer func() {
		_ = f.Close()
	}()
	hasher := sha256.New()
	written, err := io.Copy(hasher, io.LimitReader(f, maxBinaryBytes+1))
	if err != nil {
		return "", fault.Wrap(ErrorCodeSwapFailed, "failed to hash current aura binary", err)
	}
	if written > maxBinaryBytes {
		return "", fault.New(ErrorCodeSwapFailed, "current aura binary exceeds maximum supported size")
	}
	sum := hex.EncodeToString(hasher.Sum(nil))
	backupPath := fmt.Sprintf("%s.bak.%s", targetPath, sum[:12])
	if err := copyExecutable(targetPath, backupPath); err != nil {
		return "", fault.Wrap(ErrorCodeSwapFailed, "failed to write backup binary", err)
	}
	return backupPath, nil
}

func copyExecutable(srcPath, dstPath string) error {
	srcRoot, err := os.OpenRoot(filepath.Dir(srcPath))
	if err != nil {
		return err
	}
	defer func() {
		_ = srcRoot.Close()
	}()
	src, err := srcRoot.Open(filepath.Base(srcPath))
	if err != nil {
		return err
	}
	defer func() {
		_ = src.Close()
	}()
	mode := os.FileMode(0o755)
	if info, statErr := src.Stat(); statErr == nil && info.Mode().Perm() != 0 {
		mode = info.Mode().Perm() | 0o100
	}
	dir := filepath.Dir(dstPath)
	tmp, err := os.CreateTemp(dir, ".aura-copy-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	written, err := io.Copy(tmp, io.LimitReader(src, maxBinaryBytes+1))
	if err != nil {
		_ = tmp.Close()
		return err
	}
	if written > maxBinaryBytes {
		_ = tmp.Close()
		return fault.New(ErrorCodeSwapFailed, "source binary exceeds maximum supported size")
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		return err
	}
	cleanup = false
	_ = syncDir(dir)
	return nil
}

func syncDir(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() {
		_ = root.Close()
	}()
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() {
		_ = f.Close()
	}()
	return f.Sync()
}

func listBackups(targetPath string) ([]string, error) {
	dir := filepath.Dir(targetPath)
	prefix := filepath.Base(targetPath) + ".bak."
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		path    string
		modTime time.Time
	}
	var items []candidate
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		items = append(items, candidate{
			path:    filepath.Join(dir, entry.Name()),
			modTime: info.ModTime(),
		})
	}
	slices.SortFunc(items, func(a, b candidate) int {
		if b.modTime.After(a.modTime) {
			return 1
		}
		if a.modTime.After(b.modTime) {
			return -1
		}
		return strings.Compare(b.path, a.path)
	})
	paths := make([]string, len(items))
	for i := range items {
		paths[i] = items[i].path
	}
	return paths, nil
}

func pruneBackups(targetPath string, keep int) {
	if keep <= 0 {
		return
	}
	backups, err := listBackups(targetPath)
	if err != nil || len(backups) <= keep {
		return
	}
	for _, oldPath := range backups[keep:] {
		_ = os.Remove(oldPath)
	}
}

func (u *Updater) resolveTargetBinaryPath() (string, error) {
	p := u.binaryPath
	if p == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", fault.Wrap(ErrorCodeSwapFailed, "failed to locate current aura executable", err)
		}
		p = exe
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err == nil {
		return resolved, nil
	}
	abs, absErr := filepath.Abs(p)
	if absErr != nil {
		return "", fault.Wrap(ErrorCodeSwapFailed, "failed to resolve aura binary path", err)
	}
	return abs, nil
}

func extractReleaseCommit(release *githubRelease) string {
	if release == nil {
		return ""
	}
	tc := strings.TrimSpace(release.TargetCommitish)
	if validHexCommit.MatchString(tc) {
		return strings.ToLower(tc)
	}
	if !strings.HasPrefix(strings.TrimSpace(release.TagName), "v") {
		if match := bodyCommitPattern.FindStringSubmatch(release.Body); len(match) == 2 {
			return strings.ToLower(match[1])
		}
	}
	return ""
}

func isAlreadyUpToDate(current *BuildMeta, targetTag, targetCommit string) bool {
	if current == nil {
		return false
	}
	curCommit := strings.ToLower(strings.TrimSpace(current.Commit))
	curVersion := strings.TrimSpace(current.Version)
	if strings.HasPrefix(targetTag, "v") && strings.HasPrefix(curVersion, "v") {
		return strings.TrimPrefix(curVersion, "v") == strings.TrimPrefix(targetTag, "v")
	}
	if targetCommit != "" && validHexCommit.MatchString(curCommit) {
		return strings.HasPrefix(targetCommit, curCommit) || strings.HasPrefix(curCommit, targetCommit)
	}
	return false
}

func shortCommit(commit string) string {
	c := strings.TrimSpace(commit)
	if len(c) > 8 {
		return c[:8]
	}
	return c
}

func userAgent(version string) string {
	v := cmp.Or(strings.TrimSpace(version), "dev")
	return "aura-selfupdate/" + v
}

func validateBaseURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return fault.New(ErrorCodeInvalidArgument, "invalid API base URL")
	}
	if parsed.Scheme == "https" {
		return nil
	}
	if parsed.Scheme == "http" && isLoopbackHost(parsed.Hostname()) {
		return nil
	}
	return fault.New(ErrorCodeInvalidArgument, "API base URL must use https or loopback http")
}

func (u *Updater) validateDownloadURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return fault.New(ErrorCodeNetworkFailed, "release asset URL is invalid")
	}
	if parsed.Scheme == "https" {
		return nil
	}
	if parsed.Scheme == "http" && isLoopbackHost(parsed.Hostname()) {
		apiParsed, parseErr := url.Parse(u.apiBaseURL)
		if parseErr == nil && apiParsed.Scheme == "http" && isLoopbackHost(apiParsed.Hostname()) {
			return nil
		}
	}
	return fault.New(ErrorCodeNetworkFailed, "refusing insecure non-HTTPS release asset download")
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fault.New(ErrorCodeNetworkFailed, "response exceeded maximum permitted size")
	}
	return data, nil
}
