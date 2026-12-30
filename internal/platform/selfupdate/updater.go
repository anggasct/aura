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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	DefaultRepo             = "anggasct/aura"
	DefaultAPIBaseURL       = "https://api.github.com"
	DefaultFallbackTag      = "server-latest"
	DefaultServiceName      = "aura.service"
	DefaultProbeURL         = "http://127.0.0.1:8281/readyz"
	DefaultKeepBackups      = 3
	defaultReadyTimeout     = 20 * time.Second
	defaultHTTPTimeout      = 2 * time.Minute
	rollbackTimeout         = 30 * time.Second
	checkCacheTTL           = 5 * time.Minute
	refreshThrottleInterval = 30 * time.Second
	maxCheckCacheEntries    = 32

	maxAPIBytes             = 4 << 20
	maxChecksumBytes        = 1 << 20
	maxSignatureBytes       = 64 << 10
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

	ChannelStable  = "stable"
	ChannelPreview = "preview"
)

var (
	validRepoPattern    = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	validVersionPattern = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,128}$`)
	validHexCommit      = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)
	validSHA256Pattern  = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	bodyCommitPattern   = regexp.MustCompile("`([0-9a-fA-F]{7,40})`")
)

type downloadRepoContextKey struct{}

type BuildMeta struct {
	Version  string `json:"version"`
	Commit   string `json:"commit"`
	Built    string `json:"built,omitempty"`
	Platform string `json:"platform,omitempty"`
	Profile  string `json:"profile,omitempty"`
}

type Deps struct {
	HTTPClient      *http.Client
	APIBaseURL      string
	PinnedPublicKey string
	Service         ServiceController
	Verifier        BinaryVerifier
	Current         BuildMeta
	GOOS            string
	GOARCH          string
	BinaryPath      string
	FallbackTag     string
	Now             func() time.Time
}

type Request struct {
	Repo           string
	Channel        string
	Version        string
	ExpectedSHA256 string
	CheckOnly      bool
	Rollback       bool
	Force          bool
	NoRestart      bool
	ServiceName    string
	ProbeURL       string
	ReadyTimeout   time.Duration
	KeepBackups    int
}

type CheckRequest struct {
	Repo    string
	Channel string
	Version string
	Refresh bool
}

type CheckResult struct {
	CurrentVersion  string `json:"current_version"`
	CurrentCommit   string `json:"current_commit"`
	LatestVersion   string `json:"latest_version"`
	LatestCommit    string `json:"latest_commit"`
	TargetTag       string `json:"target_tag"`
	AssetName       string `json:"asset_name"`
	SHA256          string `json:"sha256"`
	ReleaseNotes    string `json:"release_notes"`
	PublishedAt     string `json:"published_at,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	SignatureValid  bool   `json:"signature_verified"`
	SignedTimestamp int64  `json:"signed_timestamp,omitempty"`
	SignedProfile   string `json:"signed_profile,omitempty"`
}

type BackupInfo struct {
	Path      string `json:"path"`
	Version   string `json:"version"`
	Commit    string `json:"commit"`
	SHA256    string `json:"sha256"`
	Available bool   `json:"available"`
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

type checkCacheEntry struct {
	cachedAt      time.Time
	lastRefreshAt time.Time
	etag          string
	result        CheckResult
}

type Updater struct {
	client       *http.Client
	apiBaseURL   string
	pinnedPubKey string
	service      ServiceController
	verifier     BinaryVerifier
	current      BuildMeta
	goos         string
	goarch       string
	binaryPath   string
	fallbackTag  string
	now          func() time.Time

	cacheMu    sync.Mutex
	checkCache map[string]*checkCacheEntry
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
	pinnedPubKey := cmp.Or(strings.TrimSpace(deps.PinnedPublicKey), PinnedReleasePublicKey())
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	updater := &Updater{
		apiBaseURL:   apiBase,
		pinnedPubKey: pinnedPubKey,
		service:      service,
		verifier:     verifier,
		current:      deps.Current,
		goos:         goos,
		goarch:       goarch,
		binaryPath:   strings.TrimSpace(deps.BinaryPath),
		fallbackTag:  fallbackTag,
		now:          nowFn,
		checkCache:   make(map[string]*checkCacheEntry),
	}
	clonedClient := *baseClient
	clonedClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirectHops {
			return fault.New(ErrorCodeNetworkFailed, "too many HTTP redirects")
		}
		repo := DefaultRepo
		if ctxRepo, ok := req.Context().Value(downloadRepoContextKey{}).(string); ok && ctxRepo != "" {
			repo = ctxRepo
		}
		if err := updater.validateDownloadURL(req.URL.String(), repo); err != nil {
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

func (u *Updater) Check(ctx context.Context, req *CheckRequest) (CheckResult, error) {
	if u == nil {
		return CheckResult{}, fault.New(ErrorCodeInvalidArgument, "updater is nil")
	}
	if req == nil {
		req = &CheckRequest{}
	}
	repo := cmp.Or(strings.TrimSpace(req.Repo), DefaultRepo)
	if !validRepoPattern.MatchString(repo) {
		return CheckResult{}, fault.New(ErrorCodeInvalidArgument, "repo must use owner/name format")
	}
	version, allowFallback, err := resolveRequestedTarget(req.Channel, req.Version, u.fallbackTag)
	if err != nil {
		return CheckResult{}, err
	}
	if u.goos != "linux" && u.goos != "darwin" {
		return CheckResult{}, fault.New(ErrorCodeUnsupportedPlatform, fmt.Sprintf("self-update is not supported on %s/%s", u.goos, u.goarch))
	}

	now := u.now()
	cacheKey := repo + "|" + strings.ToLower(strings.TrimSpace(req.Channel)) + "|" + version
	var cached checkCacheEntry
	var hasCached bool
	u.cacheMu.Lock()
	if ptr, ok := u.checkCache[cacheKey]; ok && ptr != nil {
		cached = *ptr
		hasCached = true
	}
	u.cacheMu.Unlock()

	if hasCached {
		if !req.Refresh && now.Sub(cached.cachedAt) < checkCacheTTL {
			return cached.result, nil
		}
		if req.Refresh && !cached.lastRefreshAt.IsZero() && now.Sub(cached.lastRefreshAt) < refreshThrottleInterval {
			return cached.result, nil
		}
	}

	release, etag, notModified, err := u.fetchReleaseWithETag(ctx, repo, version, allowFallback, cached.etag)
	if err != nil {
		return CheckResult{}, err
	}
	if notModified && hasCached {
		cached.cachedAt = now
		if req.Refresh {
			cached.lastRefreshAt = now
		}
		u.storeCheckCacheEntry(cacheKey, &cached, now)
		return cached.result, nil
	}

	verified, err := u.verifyReleaseManifest(ctx, repo, release)
	if err != nil {
		return CheckResult{}, err
	}

	eligible, _ := evaluateUpgradeEligibility(&u.current, release.TagName, &verified.comment)
	result := CheckResult{
		CurrentVersion:  u.current.Version,
		CurrentCommit:   u.current.Commit,
		LatestVersion:   cmp.Or(verified.comment.Version, release.TagName),
		LatestCommit:    shortCommit(verified.comment.Commit),
		TargetTag:       release.TagName,
		AssetName:       verified.archive.Name,
		SHA256:          verified.expectedHash,
		ReleaseNotes:    release.Body,
		PublishedAt:     release.PublishedAt,
		UpdateAvailable: eligible,
		SignatureValid:  true,
		SignedTimestamp: verified.comment.Timestamp,
		SignedProfile:   verified.comment.Profile,
	}

	entry := checkCacheEntry{
		cachedAt: now,
		etag:     etag,
		result:   result,
	}
	if req.Refresh {
		entry.lastRefreshAt = now
	}
	u.storeCheckCacheEntry(cacheKey, &entry, now)
	return result, nil
}

// CachedStatus returns the newest answer of Check that is still held in
// memory. It never asks for a release.
func (u *Updater) CachedStatus() (CheckResult, bool) {
	if u == nil {
		return CheckResult{}, false
	}
	u.cacheMu.Lock()
	defer u.cacheMu.Unlock()
	var newest *checkCacheEntry
	for _, entry := range u.checkCache {
		if entry != nil && (newest == nil || entry.cachedAt.After(newest.cachedAt)) {
			newest = entry
		}
	}
	if newest == nil {
		return CheckResult{}, false
	}
	return newest.result, true
}

func (u *Updater) storeCheckCacheEntry(key string, entry *checkCacheEntry, now time.Time) {
	u.cacheMu.Lock()
	defer u.cacheMu.Unlock()
	for k, existing := range u.checkCache {
		if existing == nil || now.Sub(existing.cachedAt) >= checkCacheTTL {
			delete(u.checkCache, k)
		}
	}
	if _, exists := u.checkCache[key]; !exists && len(u.checkCache) >= maxCheckCacheEntries {
		var oldestKey string
		var oldestTime time.Time
		first := true
		for k, existing := range u.checkCache {
			if first || existing.cachedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = existing.cachedAt
				first = false
			}
		}
		if oldestKey != "" {
			delete(u.checkCache, oldestKey)
		}
	}
	copied := *entry
	u.checkCache[key] = &copied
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
		return u.rollback(ctx, targetPath, req.ExpectedSHA256, serviceName, probeURL, readyTimeout, req.NoRestart)
	}

	repo := cmp.Or(strings.TrimSpace(req.Repo), DefaultRepo)
	if !validRepoPattern.MatchString(repo) {
		return Result{}, fault.New(ErrorCodeInvalidArgument, "repo must use owner/name format")
	}
	version, allowFallback, err := resolveRequestedTarget(req.Channel, req.Version, u.fallbackTag)
	if err != nil {
		return Result{}, err
	}
	if u.goos != "linux" && u.goos != "darwin" {
		return Result{}, fault.New(ErrorCodeUnsupportedPlatform, fmt.Sprintf("self-update is not supported on %s/%s", u.goos, u.goarch))
	}

	release, _, _, err := u.fetchReleaseWithETag(ctx, repo, version, allowFallback, "")
	if err != nil {
		return Result{}, err
	}
	verified, err := u.verifyReleaseManifest(ctx, repo, release)
	if err != nil {
		return Result{}, err
	}

	eligible, downgrade := evaluateUpgradeEligibility(&u.current, release.TagName, &verified.comment)
	res := Result{
		PreviousVersion: u.current.Version,
		PreviousCommit:  u.current.Commit,
		TargetTag:       release.TagName,
		TargetVersion:   cmp.Or(verified.comment.Version, release.TagName),
		TargetCommit:    shortCommit(verified.comment.Commit),
		BinaryPath:      targetPath,
		AssetName:       verified.archive.Name,
		SHA256:          verified.expectedHash,
		UpdateAvailable: eligible,
	}
	if req.CheckOnly {
		if eligible {
			res.Status = StatusUpdateAvailable
		} else {
			res.Status = StatusUpToDate
		}
		return res, nil
	}
	if downgrade {
		return Result{}, fault.New(ErrorCodeDowngradeRejected, "refusing downgrade via apply; use explicit rollback instead")
	}
	if !eligible && !req.Force {
		res.Status = StatusUpToDate
		return res, nil
	}
	if wantSHA := strings.ToLower(strings.TrimSpace(req.ExpectedSHA256)); wantSHA != "" {
		if !validSHA256Pattern.MatchString(wantSHA) {
			return Result{}, fault.New(ErrorCodeInvalidArgument, "expected SHA-256 must be 64 hex characters")
		}
		if subtle.ConstantTimeCompare([]byte(wantSHA), []byte(strings.ToLower(verified.expectedHash))) != 1 {
			return Result{}, fault.New(ErrorCodeTargetChanged, "target release archive changed since check")
		}
	}

	stageDir, err := os.MkdirTemp(filepath.Dir(targetPath), ".aura-update-*")
	if err != nil {
		return Result{}, fault.Wrap(ErrorCodeSwapFailed, "failed to create staging directory next to aura binary", err)
	}
	defer func() {
		_ = os.RemoveAll(stageDir)
	}()

	stagedBinary, newMeta, actualHash, err := u.downloadAndStage(ctx, repo, verified, stageDir, req.ExpectedSHA256)
	if err != nil {
		return Result{}, err
	}
	res.SHA256 = actualHash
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

type verifiedRelease struct {
	release      *githubRelease
	archive      githubAsset
	checksum     githubAsset
	signature    githubAsset
	expectedHash string
	comment      TrustedComment
}

func (u *Updater) verifyReleaseManifest(ctx context.Context, repo string, release *githubRelease) (*verifiedRelease, error) {
	archiveAsset, checksumAsset, sigAsset, err := selectReleaseAssets(release, u.goos, u.goarch)
	if err != nil {
		return nil, err
	}
	for _, rawURL := range []string{archiveAsset.DownloadURL, checksumAsset.DownloadURL, sigAsset.DownloadURL} {
		if err := u.validateDownloadURL(rawURL, repo); err != nil {
			return nil, err
		}
	}
	dlCtx := context.WithValue(ctx, downloadRepoContextKey{}, repo)
	checksumRaw, err := u.downloadBytes(dlCtx, checksumAsset.DownloadURL, maxChecksumBytes, "checksum manifest")
	if err != nil {
		return nil, err
	}
	sigRaw, err := u.downloadBytes(dlCtx, sigAsset.DownloadURL, maxSignatureBytes, "release signature")
	if err != nil {
		return nil, err
	}
	releaseCommit := extractReleaseCommit(release)
	expectedProfile := u.current.Profile
	if u.goos == "darwin" && expectedProfile == "core" && strings.HasPrefix(release.TagName, "v") {
		expectedProfile = ""
	}
	comment, err := VerifyMinisignRelease(u.pinnedPubKey, sigRaw, checksumRaw, TrustedCommentExpectation{
		Repo:    repo,
		Tag:     release.TagName,
		Commit:  releaseCommit,
		Profile: expectedProfile,
	})
	if err != nil {
		return nil, err
	}
	checksums, err := parseChecksums(string(checksumRaw))
	if err != nil {
		return nil, err
	}
	expectedHash, ok := checksums[archiveAsset.Name]
	if !ok {
		return nil, fault.New(ErrorCodeChecksumMismatch, "checksum manifest does not list "+archiveAsset.Name)
	}
	return &verifiedRelease{
		release:      release,
		archive:      archiveAsset,
		checksum:     checksumAsset,
		signature:    sigAsset,
		expectedHash: expectedHash,
		comment:      comment,
	}, nil
}

func (u *Updater) downloadAndStage(ctx context.Context, repo string, verified *verifiedRelease, stageDir, expectedSHA string) (stagedPath string, meta BuildMeta, actualHash string, err error) {
	dlCtx := context.WithValue(ctx, downloadRepoContextKey{}, repo)
	archivePath := filepath.Join(stageDir, "release.tar.gz")
	actualHash, err = u.downloadToFile(dlCtx, verified.archive.DownloadURL, archivePath, maxArchiveBytes)
	if err != nil {
		return "", BuildMeta{}, "", err
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(actualHash)), []byte(strings.ToLower(verified.expectedHash))) != 1 {
		return "", BuildMeta{}, "", fault.New(ErrorCodeChecksumMismatch, "SHA-256 mismatch for "+verified.archive.Name)
	}
	if wantSHA := strings.ToLower(strings.TrimSpace(expectedSHA)); wantSHA != "" {
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(actualHash)), []byte(wantSHA)) != 1 {
			return "", BuildMeta{}, "", fault.New(ErrorCodeTargetChanged, "downloaded archive SHA-256 does not match expected target")
		}
	}
	stagedPath = filepath.Join(stageDir, "aura")
	if err := extractAuraBinary(archivePath, stagedPath); err != nil {
		return "", BuildMeta{}, "", err
	}
	meta, err = u.verifier.Verify(ctx, stagedPath)
	if err != nil {
		return "", BuildMeta{}, "", err
	}
	if u.current.Profile != "" && meta.Profile != u.current.Profile {
		return "", BuildMeta{}, "", fault.New(ErrorCodeProfileMismatch, fmt.Sprintf("staged binary profile %q does not match running profile %q", meta.Profile, u.current.Profile))
	}
	return stagedPath, meta, actualHash, nil
}

func (u *Updater) rollback(ctx context.Context, targetPath, expectedSHA, serviceName, probeURL string, readyTimeout time.Duration, noRestart bool) (Result, error) {
	var selectedBackup string
	if wantSHA := strings.TrimSpace(expectedSHA); wantSHA != "" {
		matched, err := FindBackupBySHA256(targetPath, wantSHA)
		if err != nil {
			return Result{}, err
		}
		selectedBackup = matched
	} else {
		backups, err := listBackups(targetPath)
		if err != nil {
			return Result{}, fault.Wrap(ErrorCodeRollbackUnavailable, "failed to inspect backup binaries", err)
		}
		if len(backups) == 0 {
			return Result{}, fault.New(ErrorCodeRollbackUnavailable, "no backup binary available for rollback")
		}
		selectedBackup = backups[0]
	}
	meta, err := u.verifier.Verify(ctx, selectedBackup)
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
	if err := copyExecutable(selectedBackup, staged); err != nil {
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
		BackupPath:      selectedBackup,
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
	if err := atomicRestoreBinary(backupPath, targetPath); err != nil {
		return err
	}
	rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
	defer cancel()
	return svc.Restart(rbCtx, serviceName)
}

func atomicRestoreBinary(backupPath, targetPath string) error {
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
	return nil
}

type githubRelease struct {
	TagName         string        `json:"tag_name"`
	TargetCommitish string        `json:"target_commitish"`
	Prerelease      bool          `json:"prerelease"`
	PublishedAt     string        `json:"published_at,omitempty"`
	Body            string        `json:"body"`
	Assets          []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name        string `json:"name"`
	DownloadURL string `json:"browser_download_url"`
	Size        int64  `json:"size"`
}

func resolveRequestedTarget(channel, version, fallbackTag string) (target string, allowFallback bool, err error) {
	ch := strings.ToLower(strings.TrimSpace(channel))
	ver := strings.TrimSpace(version)
	if ver != "" {
		if !validVersionPattern.MatchString(ver) {
			return "", false, fault.New(ErrorCodeInvalidArgument, "invalid version tag")
		}
		return ver, ver == "latest" && ch != ChannelStable, nil
	}
	switch ch {
	case "":
		return "latest", true, nil
	case ChannelStable:
		return "latest", false, nil
	case ChannelPreview:
		return fallbackTag, false, nil
	default:
		return "", false, fault.New(ErrorCodeInvalidArgument, "channel must be stable or preview")
	}
}

func (u *Updater) fetchReleaseWithETag(ctx context.Context, repo, version string, allowFallback bool, etag string) (rel *githubRelease, newETag string, notModified bool, err error) {
	if version == "latest" {
		rel, statusCode, respETag, fetchErr := u.fetchReleaseURL(ctx, fmt.Sprintf("%s/repos/%s/releases/latest", u.apiBaseURL, repo), etag)
		if fetchErr == nil {
			return rel, respETag, statusCode == http.StatusNotModified, nil
		}
		if statusCode != http.StatusNotFound || !allowFallback {
			return nil, "", false, fetchErr
		}
		fallbackRel, fbStatus, fbETag, fallbackErr := u.fetchReleaseURL(ctx, fmt.Sprintf("%s/repos/%s/releases/tags/%s", u.apiBaseURL, repo, url.PathEscape(u.fallbackTag)), etag)
		if fallbackErr != nil {
			return nil, "", false, fallbackErr
		}
		return fallbackRel, fbETag, fbStatus == http.StatusNotModified, nil
	}
	rel, statusCode, respETag, err := u.fetchReleaseURL(ctx, fmt.Sprintf("%s/repos/%s/releases/tags/%s", u.apiBaseURL, repo, url.PathEscape(version)), etag)
	if err != nil {
		return nil, "", false, err
	}
	return rel, respETag, statusCode == http.StatusNotModified, nil
}

func (u *Updater) fetchReleaseURL(ctx context.Context, endpoint, etag string) (rel *githubRelease, statusCode int, respETag string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return nil, 0, "", fault.Wrap(ErrorCodeNetworkFailed, "failed to construct release request", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent(u.current.Version))
	if strings.TrimSpace(etag) != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return nil, 0, "", fault.Wrap(ErrorCodeNetworkFailed, "failed to query release metadata", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode == http.StatusNotModified {
		return nil, resp.StatusCode, cmp.Or(resp.Header.Get("ETag"), etag), nil
	}
	body, err := readBounded(resp.Body, maxAPIBytes)
	if err != nil {
		return nil, resp.StatusCode, "", fault.Wrap(ErrorCodeNetworkFailed, "failed to read release metadata", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, resp.StatusCode, "", fault.New(ErrorCodeReleaseNotFound, "requested release was not found")
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, resp.StatusCode, "", fault.New(ErrorCodeNetworkFailed, fmt.Sprintf("release server returned HTTP %d", resp.StatusCode))
	}
	var release githubRelease
	if err := json.Unmarshal(body, &release); err != nil {
		return nil, resp.StatusCode, "", fault.Wrap(ErrorCodeNetworkFailed, "release metadata response is invalid JSON", err)
	}
	if strings.TrimSpace(release.TagName) == "" {
		return nil, resp.StatusCode, "", fault.New(ErrorCodeReleaseNotFound, "release metadata is missing tag_name")
	}
	return &release, resp.StatusCode, resp.Header.Get("ETag"), nil
}

func selectReleaseAssets(release *githubRelease, goos, goarch string) (archive, checksum, signature githubAsset, err error) {
	if release == nil {
		return githubAsset{}, githubAsset{}, githubAsset{}, fault.New(ErrorCodeReleaseNotFound, "release metadata is nil")
	}
	canonicalArchive := fmt.Sprintf("aura-%s-%s.tar.gz", goos, goarch)
	suffixArchive := fmt.Sprintf("_%s_%s.tar.gz", goos, goarch)
	assetsByName := make(map[string]githubAsset, len(release.Assets))
	for i := range release.Assets {
		asset := release.Assets[i]
		if !isSafeAssetName(asset.Name) {
			continue
		}
		assetsByName[asset.Name] = asset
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
		return githubAsset{}, githubAsset{}, githubAsset{}, fault.New(ErrorCodeUnsupportedPlatform, fmt.Sprintf("release %s does not include a prebuilt archive for %s/%s", release.TagName, goos, goarch))
	}
	if checksum.Name == "" || checksum.DownloadURL == "" {
		return githubAsset{}, githubAsset{}, githubAsset{}, fault.New(ErrorCodeChecksumMismatch, fmt.Sprintf("release %s is missing a SHA-256 checksum manifest", release.TagName))
	}
	sigAsset, hasSig := assetsByName[checksum.Name+".minisig"]
	if !hasSig || sigAsset.DownloadURL == "" {
		return githubAsset{}, githubAsset{}, githubAsset{}, fault.New(ErrorCodeSignatureInvalid, fmt.Sprintf("release %s is missing Minisign signature for %s", release.TagName, checksum.Name))
	}
	return archive, checksum, sigAsset, nil
}

func (u *Updater) downloadBytes(ctx context.Context, rawURL string, maxBytes int64, label string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeNetworkFailed, "failed to construct "+label+" request", err)
	}
	req.Header.Set("User-Agent", userAgent(u.current.Version))
	resp, err := u.client.Do(req)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeNetworkFailed, "failed to download "+label, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fault.New(ErrorCodeNetworkFailed, fmt.Sprintf("%s download returned HTTP %d", label, resp.StatusCode))
	}
	raw, err := readBounded(resp.Body, maxBytes)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeNetworkFailed, "failed to read "+label, err)
	}
	return raw, nil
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
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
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
	sum, err := hashRegularFile(targetPath)
	if err != nil {
		return "", fault.Wrap(ErrorCodeSwapFailed, "failed to hash current aura binary", err)
	}
	backupPath := fmt.Sprintf("%s.bak.%s", targetPath, sum[:12])
	if err := copyExecutable(targetPath, backupPath); err != nil {
		return "", fault.Wrap(ErrorCodeSwapFailed, "failed to write backup binary", err)
	}
	return backupPath, nil
}

func hashRegularFile(filePath string) (string, error) {
	root, err := os.OpenRoot(filepath.Dir(filePath))
	if err != nil {
		return "", err
	}
	defer func() {
		_ = root.Close()
	}()
	base := filepath.Base(filePath)
	info, err := root.Lstat(base)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fault.New(ErrorCodeBinaryInvalid, "target binary is not a regular file")
	}
	f, err := root.Open(base)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = f.Close()
	}()
	hasher := sha256.New()
	written, err := io.Copy(hasher, io.LimitReader(f, maxBinaryBytes+1))
	if err != nil {
		return "", err
	}
	if written > maxBinaryBytes {
		return "", fault.New(ErrorCodeSwapFailed, "binary exceeds maximum supported size")
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func FindBackupBySHA256(targetPath, wantSHA256 string) (string, error) {
	want := strings.ToLower(strings.TrimSpace(wantSHA256))
	if !validSHA256Pattern.MatchString(want) {
		return "", fault.New(ErrorCodeInvalidArgument, "rollback target SHA-256 must be 64 hex characters")
	}
	dir := filepath.Dir(targetPath)
	prefix := filepath.Base(targetPath) + ".bak."
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", fault.Wrap(ErrorCodeRollbackUnavailable, "failed to open binary directory for rollback", err)
	}
	defer func() {
		_ = root.Close()
	}()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fault.Wrap(ErrorCodeRollbackUnavailable, "failed to scan backup binaries", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		info, statErr := root.Lstat(name)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		sum, hashErr := hashRootFile(root, name)
		if hashErr != nil {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(sum)), []byte(want)) == 1 {
			return filepath.Join(dir, name), nil
		}
	}
	return "", fault.New(ErrorCodeRollbackUnavailable, "no backup binary matches requested SHA-256")
}

func LatestBackupSummary(ctx context.Context, targetPath string, verifier BinaryVerifier) BackupInfo {
	backups := ListAvailableBackups(ctx, targetPath, verifier)
	if len(backups) == 0 {
		return BackupInfo{}
	}
	return backups[0]
}

func ListAvailableBackups(ctx context.Context, targetPath string, verifier BinaryVerifier) []BackupInfo {
	if verifier == nil {
		verifier = NewExecVersionVerifier()
	}
	backups, err := listBackups(targetPath)
	if err != nil || len(backups) == 0 {
		return nil
	}
	out := make([]BackupInfo, 0, len(backups))
	for _, candidate := range backups {
		sum, hashErr := hashRegularFile(candidate)
		if hashErr != nil {
			continue
		}
		meta, verifyErr := verifier.Verify(ctx, candidate)
		if verifyErr != nil {
			continue
		}
		out = append(out, BackupInfo{
			Path:      candidate,
			Version:   meta.Version,
			Commit:    shortCommit(meta.Commit),
			SHA256:    sum,
			Available: true,
		})
	}
	return out
}

func hashRootFile(root *os.Root, name string) (string, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = f.Close()
	}()
	hasher := sha256.New()
	written, err := io.Copy(hasher, io.LimitReader(f, maxBinaryBytes+1))
	if err != nil {
		return "", err
	}
	if written > maxBinaryBytes {
		return "", fault.New(ErrorCodeSwapFailed, "backup binary exceeds maximum supported size")
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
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
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = root.Close()
	}()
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
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		info, statErr := root.Lstat(name)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		items = append(items, candidate{
			path:    filepath.Join(dir, name),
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

type parsedSemver struct {
	major      int
	minor      int
	patch      int
	prerelease string
}

func parseSemver(raw string) (parsedSemver, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return parsedSemver{}, false
	}
	body := strings.TrimPrefix(trimmed, "v")
	if plus := strings.IndexByte(body, '+'); plus >= 0 {
		body = body[:plus]
	}
	core, pre, hasPre := strings.Cut(body, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return parsedSemver{}, false
	}
	for _, part := range parts {
		if !isASCIIDigits(part) {
			return parsedSemver{}, false
		}
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	patch, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || major < 0 || minor < 0 || patch < 0 {
		return parsedSemver{}, false
	}
	if hasPre {
		if pre == "" {
			return parsedSemver{}, false
		}
		for _, id := range strings.Split(pre, ".") {
			if id == "" {
				return parsedSemver{}, false
			}
		}
	}
	return parsedSemver{major: major, minor: minor, patch: patch, prerelease: pre}, true
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func compareNumericIdentifiers(a, b string) int {
	aTrim := strings.TrimLeft(a, "0")
	bTrim := strings.TrimLeft(b, "0")
	if c := cmp.Compare(len(aTrim), len(bTrim)); c != 0 {
		return c
	}
	return cmp.Compare(aTrim, bTrim)
}

func compareSemver(a, b parsedSemver) int {
	if c := cmp.Compare(a.major, b.major); c != 0 {
		return c
	}
	if c := cmp.Compare(a.minor, b.minor); c != 0 {
		return c
	}
	if c := cmp.Compare(a.patch, b.patch); c != 0 {
		return c
	}
	switch {
	case a.prerelease == b.prerelease:
		return 0
	case a.prerelease == "":
		return 1
	case b.prerelease == "":
		return -1
	}
	partsA := strings.Split(a.prerelease, ".")
	partsB := strings.Split(b.prerelease, ".")
	for i := range min(len(partsA), len(partsB)) {
		pa, pb := partsA[i], partsB[i]
		if pa == pb {
			continue
		}
		aNum := isASCIIDigits(pa)
		bNum := isASCIIDigits(pb)
		switch {
		case aNum && bNum:
			if c := compareNumericIdentifiers(pa, pb); c != 0 {
				return c
			}
		case aNum && !bNum:
			return -1
		case !aNum && bNum:
			return 1
		default:
			return cmp.Compare(pa, pb)
		}
	}
	return cmp.Compare(len(partsA), len(partsB))
}

func evaluateUpgradeEligibility(current *BuildMeta, targetTag string, tc *TrustedComment) (eligible, downgrade bool) {
	if current == nil {
		return true, false
	}
	if targetSem, ok := parseSemver(targetTag); ok {
		if curSem, curOK := parseSemver(current.Version); curOK {
			order := compareSemver(targetSem, curSem)
			if order > 0 {
				return true, false
			}
			if order < 0 {
				return false, true
			}
			return false, false
		}
		if commitsMatch(tc.Commit, current.Commit) {
			return false, false
		}
		return true, false
	}

	if commitsMatch(tc.Commit, current.Commit) {
		return false, false
	}
	if builtTS, ok := parseBuildTimestamp(current.Built); ok {
		if tc.Timestamp <= builtTS {
			return false, true
		}
	}
	return true, false
}

func parseBuildTimestamp(raw string) (int64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "unknown" {
		return 0, false
	}
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed.Unix(), true
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed.Unix(), true
	}
	return 0, false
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

func (u *Updater) validateDownloadURL(raw, repo string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return fault.New(ErrorCodeNetworkFailed, "release asset URL is invalid")
	}
	host := strings.ToLower(parsed.Hostname())
	if parsed.Scheme == "http" && isLoopbackHost(host) {
		apiParsed, parseErr := url.Parse(u.apiBaseURL)
		if parseErr == nil && apiParsed.Scheme == "http" && isLoopbackHost(apiParsed.Hostname()) {
			return nil
		}
		return fault.New(ErrorCodeNetworkFailed, "refusing insecure non-HTTPS release asset download")
	}
	if parsed.Scheme != "https" {
		return fault.New(ErrorCodeNetworkFailed, "refusing insecure non-HTTPS release asset download")
	}
	if host == "github.com" {
		lowerRawPath := strings.ToLower(parsed.RawPath)
		if strings.Contains(lowerRawPath, "%2e") || strings.Contains(lowerRawPath, "%2f") || strings.Contains(lowerRawPath, "%5c") || strings.Contains(parsed.Path, "\\") {
			return fault.New(ErrorCodeNetworkFailed, "refusing download with encoded or unsafe GitHub path")
		}
		cleaned := path.Clean(parsed.Path)
		allowedPrefix := "/" + cmp.Or(strings.TrimSpace(repo), DefaultRepo) + "/releases/download/"
		if parsed.Path == cleaned && strings.HasPrefix(cleaned, allowedPrefix) && len(cleaned) > len(allowedPrefix) {
			return nil
		}
		return fault.New(ErrorCodeNetworkFailed, "refusing download from unpinned GitHub path")
	}
	switch host {
	case "objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
		"github-releases.githubusercontent.com":
		return nil
	default:
		return fault.New(ErrorCodeNetworkFailed, "refusing download from unpinned host")
	}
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
