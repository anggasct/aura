package plugin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/modules/plugin/auth"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	MinDigestPrefix = 12
	stagingPrefix   = ".staging-"
)

type Options struct {
	Registry            Registry
	Auth                *auth.Registry
	Dir                 string
	BuiltInManifests    map[string][]byte
	ExecutablePath      string
	EmptyWorkDir        string
	ServerBinaryDigest  string
	GrantedScopesLookup func(ctx context.Context, pluginID string) []string
	Now                 func() time.Time
}

type Service struct {
	registry            Registry
	auth                *auth.Registry
	dir                 string
	builtInManifests    map[string][]byte
	executablePath      string
	emptyWorkDir        string
	serverDigestMu      sync.Mutex
	serverBinaryDigest  string
	grantedScopesLookup func(ctx context.Context, pluginID string) []string
	now                 func() time.Time
}

func NewService(opts *Options) (*Service, error) {
	if opts == nil || opts.Registry == nil || opts.Auth == nil {
		return nil, Errorf(ErrInvalidArgument, "a registry and an auth registry are required")
	}
	if !filepath.IsAbs(opts.Dir) {
		return nil, Errorf(ErrInvalidArgument, "the plugin directory must be absolute")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	builtIn := make(map[string][]byte, len(opts.BuiltInManifests))
	for k, v := range opts.BuiltInManifests {
		builtIn[k] = append([]byte(nil), v...)
	}
	return &Service{
		registry:            opts.Registry,
		auth:                opts.Auth,
		dir:                 filepath.Clean(opts.Dir),
		builtInManifests:    builtIn,
		executablePath:      opts.ExecutablePath,
		emptyWorkDir:        opts.EmptyWorkDir,
		serverBinaryDigest:  opts.ServerBinaryDigest,
		grantedScopesLookup: opts.GrantedScopesLookup,
		now:                 now,
	}, nil
}

type InstallResult struct {
	ID           string
	Version      string
	Digest       string
	State        string
	Unchanged    bool
	Diff         Diff
	Accepted     bool
	Egress       []string
	AuthKind     string
	Capabilities []string
	Tools        []string
}

func (s *Service) openPlugins() (*os.Root, error) {
	if err := os.MkdirAll(s.dir, dirMode); err != nil {
		return nil, fault.New(ErrStorage, "the plugin directory cannot be created")
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, fault.New(ErrStorage, "the plugin directory cannot be opened")
	}
	return root, nil
}

func bundleRel(id, version string) (string, error) {
	if !auraagent.ValidPluginID(id) || !ValidVersion(version) {
		return "", Errorf(ErrPathInvalid, "a plugin id or version is not valid")
	}
	return id + "/" + version, nil
}

func (s *Service) Install(ctx context.Context, source string) (*InstallResult, error) {
	if ctx == nil || source == "" {
		return nil, Errorf(ErrInvalidArgument, "a context and a source directory are required")
	}
	src, err := os.OpenRoot(source)
	if err != nil {
		return nil, Errorf(ErrPathInvalid, "the source directory cannot be opened")
	}
	defer func() { _ = src.Close() }()
	return s.InstallRoot(ctx, src)
}

func (s *Service) openRegistryStaging() (stage *os.Root, cleanup func(), err error) {
	plugins, err := s.openPlugins()
	if err != nil {
		return nil, nil, err
	}
	name := ".reg-staging-" + rand.Text()
	if err := plugins.Mkdir(name, dirMode); err != nil {
		_ = plugins.Close()
		return nil, nil, fault.New(ErrStorage, "the registry staging directory cannot be created")
	}
	stage, err = plugins.OpenRoot(name)
	if err != nil {
		_ = plugins.RemoveAll(name)
		_ = plugins.Close()
		return nil, nil, fault.New(ErrStorage, "the registry staging directory cannot be opened")
	}
	return stage, func() {
		_ = stage.Close()
		_ = plugins.RemoveAll(name)
		_ = plugins.Close()
	}, nil
}

func (s *Service) InstallRoot(ctx context.Context, src *os.Root) (*InstallResult, error) {
	result, _, err := s.installRootWithOutcome(ctx, src)
	return result, err
}

func (s *Service) InstallFromRegistry(ctx context.Context, src *os.Root, expectedID, expectedVersion, expectedContentDigest string) (*InstallResult, error) {
	result, _, err := s.installFromRegistryWithOutcome(ctx, src, expectedID, expectedVersion, expectedContentDigest)
	return result, err
}

func (s *Service) installRootWithOutcome(ctx context.Context, src *os.Root) (*InstallResult, bool, error) {
	return s.installWithOptions(ctx, src, "", "", "", false)
}

func (s *Service) installFromRegistryWithOutcome(ctx context.Context, src *os.Root, expectedID, expectedVersion, expectedContentDigest string) (*InstallResult, bool, error) {
	if strings.TrimSpace(expectedID) == "" || strings.TrimSpace(expectedVersion) == "" || strings.TrimSpace(expectedContentDigest) == "" {
		return nil, false, Errorf(ErrInvalidArgument, "expected id, version, and content digest are required for registry installs")
	}
	return s.installWithOptions(ctx, src, expectedID, expectedVersion, expectedContentDigest, true)
}

func (s *Service) installWithOptions(ctx context.Context, src *os.Root, expectedID, expectedVersion, expectedContentDigest string, forceQuarantine bool) (*InstallResult, bool, error) {
	if ctx == nil || src == nil {
		return nil, false, Errorf(ErrInvalidArgument, "a context and a source directory are required")
	}
	unlock, err := s.acquireLock(ctx)
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	first, err := ReadManifest(src)
	if err != nil {
		return nil, false, err
	}
	plugins, err := s.openPlugins()
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = plugins.Close() }()
	staging := stagingPrefix + rand.Text()
	if err := plugins.Mkdir(staging, dirMode); err != nil {
		return nil, false, fault.New(ErrStorage, "the staging directory cannot be created")
	}
	defer func() { _ = plugins.RemoveAll(staging) }()
	insp, err := s.stage(plugins, src, staging)
	if err != nil {
		return nil, false, err
	}
	if insp.Manifest.ID != first.ID || insp.Manifest.Version != first.Version {
		return nil, false, Errorf(ErrManifestInvalid, "the manifest changed while it was installed")
	}
	if expectedID != "" && insp.Manifest.ID != expectedID {
		return nil, false, Errorf(ErrTampered, "the plugin manifest id %q does not match registry id %q", insp.Manifest.ID, expectedID)
	}
	if expectedVersion != "" && insp.Manifest.Version != expectedVersion {
		return nil, false, Errorf(ErrTampered, "the plugin manifest version %q does not match registry version %q", insp.Manifest.Version, expectedVersion)
	}
	if expectedContentDigest != "" && subtle.ConstantTimeCompare([]byte(insp.Digest), []byte(expectedContentDigest)) != 1 {
		return nil, false, Errorf(ErrTampered, "the plugin bundle digest does not match the signed registry index")
	}
	return s.register(ctx, plugins, staging, insp, forceQuarantine)
}

func (s *Service) stage(plugins, src *os.Root, staging string) (*Inspection, error) {
	stage, err := plugins.OpenRoot(staging)
	if err != nil {
		return nil, fault.New(ErrStorage, "the staging directory cannot be opened")
	}
	defer func() { _ = stage.Close() }()
	if err := copyTree(src, stage); err != nil {
		return nil, err
	}
	return Inspect(stage)
}

func (s *Service) register(ctx context.Context, plugins *os.Root, staging string, insp *Inspection, forceQuarantine bool) (*InstallResult, bool, error) {
	manifest := insp.Manifest
	candidate, err := SurfaceOf(manifest, insp.BundleSHA256)
	if err != nil {
		return nil, false, err
	}
	manifestJSON, err := encodeStored(manifest, insp.BundleSHA256)
	if err != nil {
		return nil, false, err
	}
	now := s.now().UTC()
	toolIDs := make([]string, 0, len(manifest.Tools))
	for i := range manifest.Tools {
		toolIDs = append(toolIDs, manifest.Tools[i].Name)
	}
	result := &InstallResult{
		ID:           manifest.ID,
		Version:      manifest.Version,
		Digest:       insp.Digest,
		State:        StateQuarantined,
		Egress:       append([]string(nil), manifest.Egress...),
		AuthKind:     manifest.Auth.Kind,
		Capabilities: append([]string(nil), manifest.Capabilities...),
		Tools:        toolIDs,
	}
	record := InstallRecord{
		Plugin:  Record{ID: manifest.ID, State: StateQuarantined, Version: manifest.Version, UpdatedAt: now},
		Version: VersionRecord{ID: manifest.ID, Version: manifest.Version, Digest: insp.Digest, ManifestJSON: manifestJSON, InstalledAt: now},
	}
	existing, err := s.registry.Get(ctx, manifest.ID)
	switch {
	case err == nil:
		unchanged, err := s.planUpdate(ctx, &existing, insp, &candidate, &record, result, forceQuarantine)
		if err != nil {
			return nil, false, err
		}
		if unchanged {
			return result, false, nil
		}
	case isNotFound(err):
	default:
		return nil, false, err
	}
	final, err := bundleRel(manifest.ID, manifest.Version)
	if err != nil {
		return nil, false, err
	}
	if err := plugins.MkdirAll(manifest.ID, dirMode); err != nil {
		return nil, false, fault.New(ErrStorage, "the plugin directory cannot be created")
	}
	if err := plugins.RemoveAll(final); err != nil {
		return nil, false, fault.New(ErrStorage, "an unregistered bundle cannot be replaced")
	}
	if err := plugins.Rename(staging, final); err != nil {
		return nil, false, fault.New(ErrStorage, "the bundle cannot be placed")
	}
	if err := s.registry.Install(ctx, &record); err != nil {
		_ = plugins.RemoveAll(final)
		_ = plugins.Remove(manifest.ID)
		return nil, true, err
	}
	result.State = record.Plugin.State
	return result, true, nil
}

func (s *Service) planUpdate(ctx context.Context, existing *Record, insp *Inspection, candidate *Surface, record *InstallRecord, result *InstallResult, forceQuarantine bool) (bool, error) {
	manifest := insp.Manifest
	known, err := s.registry.Version(ctx, manifest.ID, manifest.Version)
	switch {
	case err == nil:
		if known.Digest != insp.Digest {
			return false, Errorf(ErrVersionConflict, "version %s is already installed with a different digest", manifest.Version)
		}
		result.State = existing.State
		result.Unchanged = true
		return true, nil
	case !isNotFound(err):
		return false, err
	}
	record.Plugin.State = existing.State
	record.Plugin.ApprovedVersion = existing.ApprovedVersion
	if existing.ApprovedVersion == "" {
		record.Plugin.State = StateQuarantined
		result.State = record.Plugin.State
		return false, nil
	}
	approved, err := s.approvedSurface(ctx, existing)
	if err != nil {
		return false, err
	}
	diff := Compare(&approved, candidate)
	result.Diff = diff
	if forceQuarantine {
		record.Plugin.State = StateQuarantined
		result.State = StateQuarantined
		return false, nil
	}
	switch {
	case diff.Quarantines():
		record.Plugin.State = StateQuarantined
	case diff.Widens():
	default:
		record.Plugin.ApprovedVersion = manifest.Version
		result.Accepted = true
		for _, removed := range diff.Removed {
			record.DropGrants = append(record.DropGrants, GrantKey{Surface: removed.Surface, Value: removed.Value})
		}
	}
	result.State = record.Plugin.State
	return false, nil
}

func (s *Service) approvedSurface(ctx context.Context, record *Record) (Surface, error) {
	row, err := s.registry.Version(ctx, record.ID, record.ApprovedVersion)
	if err != nil {
		return Surface{}, err
	}
	manifest, bundleSHA256, builtIn, err := decodeStoredMeta(row.ManifestJSON)
	if err != nil {
		return Surface{}, err
	}
	return surfaceOfWithMode(manifest, bundleSHA256, builtIn)
}

func isNotFound(err error) bool {
	return fault.HasCode(err, ErrNotFound)
}

func (s *Service) verify(plugins *os.Root, row *VersionRecord) error {
	manifest, bundleSHA256, builtIn, err := decodeStoredMeta(row.ManifestJSON)
	if err == nil && builtIn {
		if _, ok := s.builtInManifests[row.ID]; !ok {
			return Errorf(ErrTampered, "the built-in connector %s is no longer available", row.ID)
		}
		digest, dErr := computeDigest(manifest, bundleSHA256)
		if dErr != nil || digest != row.Digest {
			return Errorf(ErrTampered, "the built-in manifest of %s %s no longer matches its digest", row.ID, row.Version)
		}
		return nil
	}
	rel, err := bundleRel(row.ID, row.Version)
	if err != nil {
		return err
	}
	bundle, err := plugins.OpenRoot(rel)
	if err != nil {
		return Errorf(ErrTampered, "the bundle of %s %s is missing", row.ID, row.Version)
	}
	defer func() { _ = bundle.Close() }()
	insp, err := Inspect(bundle)
	if err != nil {
		return Errorf(ErrTampered, "the bundle of %s %s no longer validates", row.ID, row.Version)
	}
	if insp.Digest != row.Digest {
		return Errorf(ErrTampered, "the bundle of %s %s no longer matches its digest", row.ID, row.Version)
	}
	return nil
}

type BackendSummary struct {
	Kind      string
	Transport string
	Command   string
	Args      []string
	URL       string
}

type ReviewTool struct {
	ID              string
	Name            string
	Tier            string
	Description     string
	Display         []string
	ExactDisplay    bool
	NoStandingGrant bool
}

type ReviewSecret struct {
	Name string
	Ref  string
}

type Review struct {
	ID              string
	Name            string
	Description     string
	Version         string
	ApprovedVersion string
	State           string
	Digest          string
	BuiltIn         bool
	ManualOverride  bool
	Backend         BackendSummary
	Auth            Auth
	Capabilities    []string
	Tools           []ReviewTool
	Egress          []string
	Secrets         []ReviewSecret
	Diff            *Diff
}

func (s *Service) Review(ctx context.Context, id string) (*Review, error) {
	record, row, manifest, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	plugins, err := s.openPlugins()
	if err != nil {
		return nil, err
	}
	defer func() { _ = plugins.Close() }()
	if err := s.verify(plugins, &row); err != nil {
		return nil, err
	}
	_, bundleSHA256, builtIn, err := decodeStoredMeta(row.ManifestJSON)
	if err != nil {
		return nil, err
	}
	review := &Review{
		ID: record.ID, Name: manifest.Name, Description: manifest.Description,
		Version: record.Version, ApprovedVersion: record.ApprovedVersion, State: record.State, Digest: row.Digest,
		BuiltIn:        builtIn,
		ManualOverride: !builtIn && s.HasBuiltIn(record.ID),
		Backend: BackendSummary{
			Kind: manifest.Backend.Kind, Transport: manifest.Backend.Transport, Command: manifest.Backend.Command,
			Args: slices.Clone(manifest.Backend.Args), URL: manifest.Backend.URL,
		},
		Auth:         manifest.Auth,
		Capabilities: sortedCopy(manifest.Capabilities),
		Egress:       sortedCopy(manifest.Egress),
	}
	normalized := manifest.normalized()
	for i := range normalized.Tools {
		tool := &normalized.Tools[i]
		review.Tools = append(review.Tools, ReviewTool{
			ID:              tools.PluginToolID(record.ID, tool.Name),
			Name:            tool.Name,
			Tier:            tool.Tier,
			Description:     tool.Description,
			Display:         slices.Clone(tool.Display),
			ExactDisplay:    tool.ExactDisplay,
			NoStandingGrant: tool.NoStandingGrant,
		})
	}
	for i := range normalized.Secrets {
		review.Secrets = append(review.Secrets, ReviewSecret{Name: normalized.Secrets[i].Name, Ref: normalized.Secrets[i].Ref})
	}
	if record.ApprovedVersion != "" {
		approved, err := s.approvedSurface(ctx, &record)
		if err != nil {
			return nil, err
		}
		candidate, err := surfaceOfWithMode(manifest, bundleSHA256, builtIn)
		if err != nil {
			return nil, err
		}
		diff := Compare(&approved, &candidate)
		review.Diff = &diff
	}
	return review, nil
}

func (s *Service) load(ctx context.Context, id string) (Record, VersionRecord, *Manifest, error) {
	if ctx == nil || !auraagent.ValidPluginID(id) {
		return Record{}, VersionRecord{}, nil, Errorf(ErrInvalidArgument, "a valid plugin id is required")
	}
	record, err := s.registry.Get(ctx, id)
	if err != nil {
		return Record{}, VersionRecord{}, nil, err
	}
	row, err := s.registry.Version(ctx, id, record.Version)
	if err != nil {
		return Record{}, VersionRecord{}, nil, err
	}
	manifest, _, err := decodeStored(row.ManifestJSON)
	if err != nil {
		return Record{}, VersionRecord{}, nil, err
	}
	return record, row, manifest, nil
}

type ApproveResult struct {
	ID      string
	Version string
	Digest  string
	Tools   []string
}

func validDigestPrefix(prefix string) bool {
	if len(prefix) < MinDigestPrefix || len(prefix) > DigestHexLength {
		return false
	}
	return !strings.ContainsFunc(prefix, func(r rune) bool { return !strings.ContainsRune("0123456789abcdef", r) })
}

type preparedApproval struct {
	approval ApprovalRecord
	result   ApproveResult
}

func (s *Service) prepareApprove(ctx context.Context, id, digestPrefix string) (*preparedApproval, error) {
	if !validDigestPrefix(digestPrefix) {
		return nil, Errorf(ErrInvalidArgument, "the digest must be at least %d lowercase hex characters", MinDigestPrefix)
	}
	record, row, manifest, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(row.Digest, digestPrefix) {
		return nil, Errorf(ErrDigestMismatch, "the digest does not match the installed version")
	}
	plugins, err := s.openPlugins()
	if err != nil {
		return nil, err
	}
	defer func() { _ = plugins.Close() }()
	if err := s.verify(plugins, &row); err != nil {
		return nil, err
	}
	_, bundleSHA256, builtIn, err := decodeStoredMeta(row.ManifestJSON)
	if err != nil {
		return nil, err
	}
	surface, err := surfaceOfWithMode(manifest, bundleSHA256, builtIn)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	grants := surface.Grants()
	approval := ApprovalRecord{ID: record.ID, Version: record.Version, Digest: row.Digest, At: now}
	for _, grant := range grants {
		approval.Grants = append(approval.Grants, GrantRecord{ID: record.ID, GrantKey: grant.GrantKey, Fingerprint: grant.Fingerprint, ApprovedAt: now, ApprovedBy: ApprovedByOwner})
	}
	result := ApproveResult{ID: record.ID, Version: record.Version, Digest: row.Digest}
	for _, name := range sortedKeys(surface.Tools) {
		result.Tools = append(result.Tools, tools.PluginToolID(record.ID, name))
	}
	return &preparedApproval{approval: approval, result: result}, nil
}

func (s *Service) commitApprove(ctx context.Context, approval *ApprovalRecord) error {
	return s.registry.Approve(ctx, approval)
}

func (s *Service) Approve(ctx context.Context, id, digestPrefix string) (*ApproveResult, error) {
	if ctx == nil {
		return nil, Errorf(ErrInvalidArgument, "a context is required")
	}
	unlock, err := s.acquireLock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	prepared, err := s.prepareApprove(ctx, id, digestPrefix)
	if err != nil {
		return nil, err
	}
	if err := s.commitApprove(ctx, &prepared.approval); err != nil {
		return nil, err
	}
	result := prepared.result
	return &result, nil
}

func (s *Service) commitDisable(ctx context.Context, id string) error {
	if ctx == nil || !auraagent.ValidPluginID(id) {
		return Errorf(ErrInvalidArgument, "a valid plugin id is required")
	}
	return s.registry.SetState(ctx, id, StateDisabled, s.now().UTC())
}

func (s *Service) Disable(ctx context.Context, id string) error {
	if ctx == nil || !auraagent.ValidPluginID(id) {
		return Errorf(ErrInvalidArgument, "a valid plugin id is required")
	}
	unlock, err := s.acquireLock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return s.commitDisable(ctx, id)
}

func (s *Service) Login(ctx context.Context, id string, opts *auth.LoginOptions) error {
	if ctx == nil || !auraagent.ValidPluginID(id) || opts == nil {
		return Errorf(ErrInvalidArgument, "a valid plugin id and login options are required")
	}
	record, err := s.registry.Get(ctx, id)
	if err != nil {
		return err
	}
	if record.State != StateActive {
		return Errorf(ErrSurfacePending, "the plugin must be approved and active before it can log in")
	}
	plugins, err := s.openPlugins()
	if err != nil {
		return err
	}
	defer func() { _ = plugins.Close() }()
	active, err := s.activate(ctx, plugins, &record)
	if err != nil {
		return err
	}
	interactive, ok := active.Auth.(auth.Interactive)
	if !ok {
		return Errorf(ErrInvalidArgument, "the plugin's auth needs no login")
	}
	return interactive.Login(ctx, opts)
}

func (s *Service) activeWebInteractive(ctx context.Context, id string) (auth.WebInteractive, error) {
	if ctx == nil || !auraagent.ValidPluginID(id) {
		return nil, Errorf(ErrInvalidArgument, "a valid plugin id is required")
	}
	record, err := s.registry.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if record.State != StateActive {
		return nil, Errorf(ErrSurfacePending, "the plugin must be approved and active before it can log in")
	}
	plugins, err := s.openPlugins()
	if err != nil {
		return nil, err
	}
	defer func() { _ = plugins.Close() }()
	active, err := s.activate(ctx, plugins, &record)
	if err != nil {
		return nil, err
	}
	web, ok := active.Auth.(auth.WebInteractive)
	if !ok {
		return nil, Errorf(ErrInvalidArgument, "the plugin does not support browser oauth login")
	}
	return web, nil
}

func (s *Service) LookupPendingOAuthPlugin(state string) (pluginID string, found bool) {
	if s == nil || s.auth == nil {
		return "", false
	}
	return s.auth.LookupPendingPlugin(state)
}

func (s *Service) BeginWebOAuthLogin(ctx context.Context, id, callbackURL string) (auth.WebLoginStart, error) {
	return s.BeginWebOAuthLoginWithOptions(ctx, id, &auth.WebLoginStartOptions{CallbackURL: callbackURL})
}

func (s *Service) BeginWebOAuthLoginWithOptions(ctx context.Context, id string, opts *auth.WebLoginStartOptions) (auth.WebLoginStart, error) {
	web, err := s.activeWebInteractive(ctx, id)
	if err != nil {
		return auth.WebLoginStart{}, err
	}
	return web.BeginWebLogin(ctx, opts)
}

func (s *Service) CompleteWebOAuthCallback(ctx context.Context, id string, input *auth.WebLoginCallbackInput) error {
	_, err := s.CompleteWebOAuthCallbackDetailed(ctx, id, input)
	return err
}

func (s *Service) CompleteWebOAuthCallbackDetailed(ctx context.Context, id string, input *auth.WebLoginCallbackInput) (auth.WebLoginResult, error) {
	web, err := s.activeWebInteractive(ctx, id)
	if err != nil {
		return auth.WebLoginResult{}, err
	}
	if detailed, ok := web.(auth.WebInteractiveDetailed); ok {
		return detailed.CompleteWebLoginCallbackDetailed(ctx, input)
	}
	if err := web.CompleteWebLoginCallback(ctx, input); err != nil {
		return auth.WebLoginResult{}, err
	}
	return auth.WebLoginResult{GrantStatus: auth.GrantStatusFull}, nil
}

func (s *Service) CompleteWebOAuthPaste(ctx context.Context, id, state, callbackURL string) error {
	_, err := s.CompleteWebOAuthPasteDetailed(ctx, id, &auth.WebLoginCompleteOptions{
		State:       state,
		CallbackURL: callbackURL,
	})
	return err
}

func (s *Service) CompleteWebOAuthPasteDetailed(ctx context.Context, id string, opts *auth.WebLoginCompleteOptions) (auth.WebLoginResult, error) {
	web, err := s.activeWebInteractive(ctx, id)
	if err != nil {
		return auth.WebLoginResult{}, err
	}
	if detailed, ok := web.(auth.WebInteractiveDetailed); ok {
		return detailed.CompleteWebLoginPasteDetailed(ctx, opts)
	}
	if err := web.CompleteWebLoginPaste(ctx, opts); err != nil {
		return auth.WebLoginResult{}, err
	}
	return auth.WebLoginResult{GrantStatus: auth.GrantStatusFull}, nil
}

func (s *Service) HasSecret(ctx context.Context, ref string) bool {
	if s == nil || s.auth == nil || strings.TrimSpace(ref) == "" {
		return false
	}
	val, err := s.auth.ResolveSecret(ctx, ref)
	return err == nil && strings.TrimSpace(val) != ""
}

func (s *Service) CheckAuthStatus(ctx context.Context, id string) (string, error) {
	if ctx == nil || !auraagent.ValidPluginID(id) {
		return "", Errorf(ErrInvalidArgument, "a valid plugin id is required")
	}
	record, _, manifest, err := s.load(ctx, id)
	if err != nil {
		return "", err
	}
	kind := manifest.Auth.Kind
	if kind == "" || kind == AuthNone {
		return "none", nil
	}
	for i := range manifest.Secrets {
		if !s.HasSecret(ctx, manifest.Secrets[i].Ref) {
			return "needs_credentials", nil
		}
	}
	if record.State != StateActive {
		if kind == AuthOAuth2 || kind == AuthBrowserSession {
			return "needs_login", nil
		}
		return "connected", nil
	}
	plugins, err := s.openPlugins()
	if err != nil {
		return "error", nil
	}
	defer func() { _ = plugins.Close() }()
	active, err := s.activate(ctx, plugins, &record)
	if err != nil {
		return "error", nil
	}
	rerr := readiness(ctx, active)
	if rerr == nil {
		return "connected", nil
	}
	if fault.HasCode(rerr, ErrAuthFailed) {
		return "error", nil
	}
	if kind == AuthStaticSecret || kind == AuthBasic {
		return "needs_credentials", nil
	}
	return "needs_login", nil
}

func (s *Service) Logout(ctx context.Context, id string) error {
	_, err := s.logoutWithOutcome(ctx, id)
	return err
}

func (s *Service) logoutWithOutcome(ctx context.Context, id string) (bool, error) {
	if ctx == nil || !auraagent.ValidPluginID(id) {
		return false, Errorf(ErrInvalidArgument, "a valid plugin id is required")
	}
	if _, err := s.registry.Get(ctx, id); err != nil {
		return false, err
	}
	if err := s.auth.EraseContext(ctx, id); err != nil {
		return true, fault.New(ErrStorage, "the plugin secrets cannot be erased")
	}
	return true, nil
}

type RemovePlan struct {
	ID              string
	State           string
	Version         string
	ApprovedVersion string
	Digest          string
	InstalledAt     string
	Applied         bool
}

type ApprovedRemoval struct {
	ID            string
	PreviewDigest string
}

type RemoveOptions struct {
	Apply         bool
	PreviewDigest string
	Resume        *ApprovedRemoval
}

func RemovePreviewDigest(id, state, version, bundleDigest, installedAt string) string {
	h := sha256.New()
	for _, part := range []string{id, state, version, bundleDigest, installedAt} {
		_, _ = fmt.Fprintf(h, "%d:%s\x00", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Service) PreviewRemove(ctx context.Context, id string) (*RemovePlan, error) {
	if ctx == nil || !auraagent.ValidPluginID(id) {
		return nil, Errorf(ErrInvalidArgument, "a valid plugin id is required")
	}
	record, err := s.registry.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	plan := &RemovePlan{ID: record.ID, State: record.State, Version: record.Version, ApprovedVersion: record.ApprovedVersion}
	if row, err := s.registry.Version(ctx, id, record.Version); err == nil {
		plan.Digest = row.Digest
		plan.InstalledAt = row.InstalledAt.UTC().Format(time.RFC3339Nano)
	} else if !isNotFound(err) {
		return nil, err
	}
	return plan, nil
}

func (s *Service) Remove(ctx context.Context, id string, apply bool) (*RemovePlan, error) {
	plan, _, err := s.removeWithOutcome(ctx, id, RemoveOptions{Apply: apply})
	return plan, err
}

func (s *Service) RemoveWithOptions(ctx context.Context, id string, opts RemoveOptions) (*RemovePlan, error) {
	plan, _, err := s.removeWithOutcome(ctx, id, opts)
	return plan, err
}

func (s *Service) removeWithOutcome(ctx context.Context, id string, opts RemoveOptions) (*RemovePlan, bool, error) {
	if ctx == nil || !auraagent.ValidPluginID(id) {
		return nil, false, Errorf(ErrInvalidArgument, "a valid plugin id is required")
	}
	unlock, err := s.acquireLock(ctx)
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	record, err := s.registry.Get(ctx, id)
	var plan *RemovePlan
	resumedMissing := false
	switch {
	case err == nil:
		plan = &RemovePlan{ID: record.ID, State: record.State, Version: record.Version, ApprovedVersion: record.ApprovedVersion}
		if row, verr := s.registry.Version(ctx, id, record.Version); verr == nil {
			plan.Digest = row.Digest
			plan.InstalledAt = row.InstalledAt.UTC().Format(time.RFC3339Nano)
		} else if !isNotFound(verr) {
			return nil, false, verr
		}
		if opts.PreviewDigest != "" {
			current := RemovePreviewDigest(plan.ID, plan.State, plan.Version, plan.Digest, plan.InstalledAt)
			if current != opts.PreviewDigest {
				return nil, false, operation.NewError(operation.ErrorCodePreviewStale, "the plugin changed since the preview")
			}
		}
	case isNotFound(err):
		if !opts.Apply || opts.Resume == nil || opts.Resume.ID != id {
			return nil, false, err
		}
		resumedMissing = true
		plan = &RemovePlan{ID: id}
	default:
		return nil, false, err
	}
	if !opts.Apply {
		return plan, false, nil
	}
	if !resumedMissing {
		if err := s.registry.Remove(ctx, id); err != nil {
			return nil, false, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, true, err
	}
	plugins, err := s.openPlugins()
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = plugins.Close() }()
	if err := plugins.RemoveAll(id); err != nil {
		return nil, true, fault.New(ErrStorage, "the bundle cannot be removed")
	}
	if err := ctx.Err(); err != nil {
		return nil, true, err
	}
	if err := s.auth.EraseContext(ctx, id); err != nil {
		return nil, true, fault.New(ErrStorage, "the plugin secrets cannot be erased")
	}
	plan.Applied = true
	return plan, true, nil
}

type Summary struct {
	ID              string
	Name            string
	Version         string
	ApprovedVersion string
	State           string
	DigestPrefix    string
	BuiltIn         bool
	ManualOverride  bool
}

func (s *Service) List(ctx context.Context) ([]Summary, error) {
	if ctx == nil {
		return nil, Errorf(ErrInvalidArgument, "a context is required")
	}
	records, err := s.registry.List(ctx)
	if err != nil {
		return nil, err
	}
	summaries := make([]Summary, 0, len(records))
	for i := range records {
		record := &records[i]
		summary := Summary{ID: record.ID, Version: record.Version, ApprovedVersion: record.ApprovedVersion, State: record.State}
		row, err := s.registry.Version(ctx, record.ID, record.Version)
		if err == nil {
			summary.DigestPrefix = row.Digest[:min(MinDigestPrefix, len(row.Digest))]
			if manifest, _, builtIn, decodeErr := decodeStoredMeta(row.ManifestJSON); decodeErr == nil {
				summary.Name = manifest.Name
				summary.BuiltIn = builtIn
				summary.ManualOverride = !builtIn && s.HasBuiltIn(record.ID)
			}
		} else if !isNotFound(err) {
			return nil, err
		}
		summaries = append(summaries, summary)
	}
	return summaries, nil
}
