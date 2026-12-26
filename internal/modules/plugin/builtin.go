package plugin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	connectorEmptyRelDir = "run/connector-empty"
	connectorEmptyMode   = os.FileMode(0o500)
	connectorParentMode  = os.FileMode(0o700)
)

type BuiltInInstallOptions struct {
	BaseURL    string
	PinnedHost string
	UseBuiltIn bool
}

type BuiltInConnectResult struct {
	ID             string
	Version        string
	Digest         string
	State          string
	BuiltIn        bool
	ManualOverride bool
	Tools          []string
	Egress         []string
	AuthKind       string
}

func (s *Service) HasBuiltIn(id string) bool {
	if s == nil {
		return false
	}
	_, ok := s.builtInManifests[id]
	return ok
}

func (s *Service) BuiltInManifestParsed(id string) (*Manifest, error) {
	if s == nil {
		return nil, Errorf(ErrInvalidArgument, "service is required")
	}
	raw, ok := s.builtInManifests[id]
	if !ok {
		return nil, Errorf(ErrNotFound, "built-in connector %q does not exist", id)
	}
	return ParseManifest(raw)
}

func (s *Service) IsManualOverride(ctx context.Context, id string) bool {
	if s == nil || !s.HasBuiltIn(id) {
		return false
	}
	record, err := s.registry.Get(ctx, id)
	if err != nil {
		return false
	}
	row, err := s.registry.Version(ctx, id, record.Version)
	if err != nil {
		return false
	}
	_, _, builtIn, err := decodeStoredMeta(row.ManifestJSON)
	if err != nil {
		return false
	}
	return !builtIn
}

func (s *Service) InstallBuiltIn(ctx context.Context, id string, opts *BuiltInInstallOptions) (*InstallResult, error) {
	if ctx == nil || !auraagent.ValidPluginID(id) {
		return nil, Errorf(ErrInvalidArgument, "a context and valid plugin id are required")
	}
	unlock, err := s.acquireLock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return s.installBuiltInLocked(ctx, id, opts)
}

func (s *Service) ConnectBuiltIn(ctx context.Context, id string, opts *BuiltInInstallOptions) (*BuiltInConnectResult, error) {
	if ctx == nil || !auraagent.ValidPluginID(id) {
		return nil, Errorf(ErrInvalidArgument, "a context and valid plugin id are required")
	}
	unlock, err := s.acquireLock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()

	if existing, err := s.registry.Get(ctx, id); err == nil {
		if row, verr := s.registry.Version(ctx, id, existing.Version); verr == nil {
			manifest, _, builtIn, derr := decodeStoredMeta(row.ManifestJSON)
			if derr == nil && !builtIn && (opts == nil || !opts.UseBuiltIn) {
				if existing.State != StateActive {
					prepared, pErr := s.prepareApprove(ctx, id, row.Digest)
					if pErr != nil {
						return nil, pErr
					}
					if cErr := s.commitApprove(ctx, &prepared.approval); cErr != nil {
						return nil, cErr
					}
				}
				return &BuiltInConnectResult{
					ID:             id,
					Version:        existing.Version,
					Digest:         row.Digest,
					State:          StateActive,
					BuiltIn:        false,
					ManualOverride: true,
					Tools:          manifestToolIDs(manifest),
					Egress:         slices.Clone(manifest.Egress),
					AuthKind:       manifest.Auth.Kind,
				}, nil
			}
		}
	}

	installed, err := s.installBuiltInLocked(ctx, id, opts)
	if err != nil {
		return nil, err
	}
	if installed.State != StateActive || installed.Diff.Widens() {
		prepared, err := s.prepareApprove(ctx, id, installed.Digest)
		if err != nil {
			return nil, err
		}
		if err := s.commitApprove(ctx, &prepared.approval); err != nil {
			return nil, err
		}
	}
	return &BuiltInConnectResult{
		ID:             installed.ID,
		Version:        installed.Version,
		Digest:         installed.Digest,
		State:          StateActive,
		BuiltIn:        true,
		ManualOverride: false,
		Tools:          installed.Tools,
		Egress:         installed.Egress,
		AuthKind:       installed.AuthKind,
	}, nil
}

func (s *Service) SyncBuiltInUpgrades(ctx context.Context) error {
	if s == nil {
		return Errorf(ErrInvalidArgument, "plugin service is nil")
	}
	if ctx == nil {
		return Errorf(ErrInvalidArgument, "context is nil")
	}
	if len(s.builtInManifests) == 0 {
		return nil
	}
	records, err := s.registry.List(ctx)
	if err != nil {
		return err
	}
	for i := range records {
		rec := &records[i]
		if !s.HasBuiltIn(rec.ID) {
			continue
		}
		row, verr := s.registry.Version(ctx, rec.ID, rec.Version)
		if verr != nil {
			continue
		}
		manifest, _, builtIn, derr := decodeStoredMeta(row.ManifestJSON)
		if derr != nil || !builtIn {
			continue
		}
		var opts *BuiltInInstallOptions
		if baseURL := extractBaseURLArg(manifest.Backend.Args); baseURL != "" && (rec.ID == "caldav" || rec.ID == "carddav") {
			opts = &BuiltInInstallOptions{BaseURL: baseURL}
			if len(manifest.Auth.Hosts) > 0 {
				opts.PinnedHost = manifest.Auth.Hosts[0]
			}
		}
		if _, err := s.InstallBuiltIn(ctx, rec.ID, opts); err != nil {
			return err
		}
	}
	return nil
}

func extractBaseURLArg(args []string) string {
	for i := range len(args) - 1 {
		if args[i] == "--base-url" {
			return strings.TrimSpace(args[i+1])
		}
	}
	return ""
}

func (s *Service) installBuiltInLocked(ctx context.Context, id string, opts *BuiltInInstallOptions) (*InstallResult, error) {
	raw, ok := s.builtInManifests[id]
	if !ok {
		return nil, Errorf(ErrNotFound, "built-in connector %q does not exist", id)
	}
	manifest, err := ParseManifest(raw)
	if err != nil {
		return nil, err
	}
	if opts != nil && strings.TrimSpace(opts.BaseURL) != "" {
		if err := applyDAVEndpointOverride(manifest, opts.BaseURL, opts.PinnedHost); err != nil {
			return nil, err
		}
	}
	bundleSum, err := s.builtInBundleDigest()
	if err != nil {
		return nil, err
	}
	digest, err := computeDigest(manifest, bundleSum)
	if err != nil {
		return nil, err
	}
	candidate, err := SurfaceOfBuiltIn(manifest, bundleSum)
	if err != nil {
		return nil, err
	}
	manifestJSON, err := encodeStoredWithMode(manifest, bundleSum, true)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	toolIDs := manifestToolIDs(manifest)
	result := &InstallResult{
		ID:           manifest.ID,
		Version:      manifest.Version,
		Digest:       digest,
		State:        StateQuarantined,
		Egress:       append([]string(nil), manifest.Egress...),
		AuthKind:     manifest.Auth.Kind,
		Capabilities: append([]string(nil), manifest.Capabilities...),
		Tools:        toolIDs,
	}
	record := InstallRecord{
		Plugin:  Record{ID: manifest.ID, State: StateQuarantined, Version: manifest.Version, UpdatedAt: now},
		Version: VersionRecord{ID: manifest.ID, Version: manifest.Version, Digest: digest, ManifestJSON: manifestJSON, InstalledAt: now},
	}

	existing, err := s.registry.Get(ctx, manifest.ID)
	switch {
	case err == nil:
		if opts == nil || !opts.UseBuiltIn {
			if existingRow, verr := s.registry.Version(ctx, existing.ID, existing.Version); verr == nil {
				if _, _, existingBuiltIn, derr := decodeStoredMeta(existingRow.ManifestJSON); derr == nil && !existingBuiltIn {
					result.State = existing.State
					result.Unchanged = true
					return result, nil
				}
			}
		}
		unchanged, planErr := s.planBuiltInUpdate(ctx, &existing, manifest, digest, &candidate, &record, result, opts != nil && opts.UseBuiltIn)
		if planErr != nil {
			return nil, planErr
		}
		if unchanged {
			return result, nil
		}
	case isNotFound(err):
	default:
		return nil, err
	}

	if err := s.registry.Install(ctx, &record); err != nil {
		return nil, err
	}
	result.State = record.Plugin.State
	return result, nil
}

func (s *Service) planBuiltInUpdate(ctx context.Context, existing *Record, manifest *Manifest, digest string, candidate *Surface, record *InstallRecord, result *InstallResult, replaceManual bool) (bool, error) {
	known, err := s.registry.Version(ctx, manifest.ID, manifest.Version)
	switch {
	case err == nil:
		if known.Digest == digest {
			result.State = existing.State
			result.Unchanged = true
			return true, nil
		}
		if !replaceManual {
			nextVersion := manifest.Version + "+b." + digest[:8]
			record.Plugin.Version = nextVersion
			record.Version.Version = nextVersion
			result.Version = nextVersion
		} else {
			if err := s.registry.Remove(ctx, manifest.ID); err != nil {
				return false, err
			}
			return false, nil
		}
	case !isNotFound(err):
		return false, err
	}

	record.Plugin.State = existing.State
	record.Plugin.ApprovedVersion = existing.ApprovedVersion
	if existing.ApprovedVersion == "" || replaceManual {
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
	switch {
	case diff.Quarantines():
		record.Plugin.State = StateQuarantined
	case diff.Widens():
	default:
		record.Plugin.ApprovedVersion = record.Version.Version
		result.Accepted = true
		for _, removed := range diff.Removed {
			record.DropGrants = append(record.DropGrants, GrantKey{Surface: removed.Surface, Value: removed.Value})
		}
	}
	result.State = record.Plugin.State
	return false, nil
}

func applyDAVEndpointOverride(manifest *Manifest, rawBaseURL, pinnedHost string) error {
	cleanURL := strings.TrimSpace(rawBaseURL)
	if err := egress.ValidateBaseURL(cleanURL); err != nil {
		return Errorf(ErrInvalidArgument, "base url is not valid")
	}
	parsed, err := url.Parse(cleanURL)
	if err != nil || parsed.Host == "" {
		return Errorf(ErrInvalidArgument, "base url is not valid")
	}
	host := strings.ToLower(strings.TrimSpace(pinnedHost))
	if host == "" {
		host = strings.ToLower(parsed.Host)
	}
	if !validEgressEntry(host) {
		return Errorf(ErrInvalidArgument, "pinned egress host is not valid")
	}
	manifest.Egress = []string{host}
	manifest.Auth.Hosts = []string{host}
	manifest.Backend.Args = []string{"--base-url", cleanURL}
	return manifest.Validate()
}

func manifestToolIDs(manifest *Manifest) []string {
	out := make([]string, 0, len(manifest.Tools))
	for i := range manifest.Tools {
		out = append(out, tools.PluginToolID(manifest.ID, manifest.Tools[i].Name))
	}
	return out
}

func (s *Service) builtInExecutable() (string, error) {
	raw := strings.TrimSpace(s.executablePath)
	if raw == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", fault.New(ErrStorage, "the running executable path cannot be determined")
		}
		raw = exe
	}
	resolved, err := filepath.EvalSymlinks(raw)
	if err != nil {
		return "", fault.New(ErrStorage, "the running executable path cannot be resolved")
	}
	abs, err := filepath.Abs(resolved)
	if err != nil {
		return "", fault.New(ErrStorage, "the running executable path cannot be resolved")
	}
	return filepath.Clean(abs), nil
}

func (s *Service) builtInBundleDigest() (string, error) {
	s.serverDigestMu.Lock()
	if strings.TrimSpace(s.serverBinaryDigest) != "" {
		sum := s.serverBinaryDigest
		s.serverDigestMu.Unlock()
		return sum, nil
	}
	s.serverDigestMu.Unlock()

	exe, err := s.builtInExecutable()
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(filepath.Dir(exe))
	if err != nil {
		return "", fault.New(ErrStorage, "the running executable directory cannot be opened")
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(filepath.Base(exe))
	if err != nil {
		return "", fault.New(ErrStorage, "the running executable cannot be hashed")
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fault.New(ErrStorage, "the running executable cannot be hashed")
	}
	sum := hex.EncodeToString(h.Sum(nil))
	s.serverDigestMu.Lock()
	s.serverBinaryDigest = sum
	s.serverDigestMu.Unlock()
	return sum, nil
}

func (s *Service) ensureEmptyConnectorWorkDir() (string, error) {
	target := strings.TrimSpace(s.emptyWorkDir)
	if target == "" {
		target = filepath.Join(filepath.Dir(s.dir), connectorEmptyRelDir)
	}
	target = filepath.Clean(target)
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, connectorParentMode); err != nil {
		return "", fault.New(ErrStorage, "the connector runtime directory cannot be created")
	}
	info, err := os.Lstat(target)
	if err != nil {
		if !os.IsNotExist(err) {
			return "", fault.New(ErrStorage, "the connector working directory cannot be inspected")
		}
		if mkErr := os.Mkdir(target, connectorParentMode); mkErr != nil {
			return "", fault.New(ErrStorage, "the connector working directory cannot be created")
		}
	} else {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", fault.New(ErrStorage, "the connector working directory must be an empty directory")
		}
		if entries, rErr := os.ReadDir(target); rErr == nil && len(entries) > 0 {
			_ = os.Chmod(target, connectorParentMode)
			for _, entry := range entries {
				_ = os.RemoveAll(filepath.Join(target, entry.Name()))
			}
		}
	}
	if err := os.Chmod(target, connectorEmptyMode); err != nil {
		return "", fault.New(ErrStorage, "the connector working directory cannot be locked")
	}
	return target, nil
}
