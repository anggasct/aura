package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/platform/registry"
)

type stringList []string

func (s *stringList) String() string {
	return strings.Join(*s, ",")
}

func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

type options struct {
	registryID string
	serial     uint64
	ttl        time.Duration
	baseURL    string
	outDir     string
	keyID      string
	trustTier  string
	plugins    []string
	skills     []string
	sign       bool
	signingKey string
}

func main() {
	var (
		opts    options
		plugins stringList
		skillLs stringList
	)
	flag.StringVar(&opts.registryID, "registry-id", "aura-official", "curated registry identifier")
	flag.Uint64Var(&opts.serial, "serial", 1, "monotonic index serial (>= 1)")
	flag.DurationVar(&opts.ttl, "ttl", 30*24*time.Hour, "index validity duration")
	flag.StringVar(&opts.baseURL, "base-url", "", "HTTPS base URL where archives are hosted")
	flag.StringVar(&opts.outDir, "out-dir", "dist/registry", "output directory for archives, index.json, and index.json.sig")
	flag.StringVar(&opts.keyID, "key-id", "aura-official-2026-01", "Ed25519 signing key id")
	flag.StringVar(&opts.trustTier, "trust-tier", "official", "trust tier (official or verified)")
	flag.BoolVar(&opts.sign, "sign", true, "sign index.json with AURA_REGISTRY_SIGNING_KEY")
	flag.Var(&plugins, "plugin", "plugin bundle spec as <platform>=<dir> (repeatable)")
	flag.Var(&skillLs, "skill", "skill directory path (repeatable)")
	flag.Parse()

	opts.plugins = plugins
	opts.skills = skillLs
	opts.signingKey = strings.TrimSpace(os.Getenv("AURA_REGISTRY_SIGNING_KEY"))

	if _, _, _, err := buildAndWrite(context.Background(), &opts, time.Now().UTC()); err != nil {
		fmt.Fprintf(os.Stderr, "registry-index: %v\n", err)
		os.Exit(1)
	}
}

func buildAndWrite(ctx context.Context, opts *options, now time.Time) (idx *registry.Index, rawIndex, rawSig []byte, err error) {
	if opts == nil {
		return nil, nil, nil, errors.New("options are required")
	}
	if opts.serial < 1 {
		return nil, nil, nil, errors.New("serial must be >= 1")
	}
	if opts.ttl <= 0 {
		return nil, nil, nil, errors.New("ttl must be positive")
	}
	parsedBase, err := url.Parse(strings.TrimRight(opts.baseURL, "/"))
	if err != nil || parsedBase.Scheme != "https" || parsedBase.Hostname() == "" {
		return nil, nil, nil, fmt.Errorf("invalid --base-url %q (must be https)", opts.baseURL)
	}
	if err := os.MkdirAll(opts.outDir, 0o750); err != nil {
		return nil, nil, nil, fmt.Errorf("create out-dir: %w", err)
	}

	idx = &registry.Index{
		SchemaVersion: registry.IndexSchemaVersion,
		RegistryID:    opts.registryID,
		Serial:        opts.serial,
		GeneratedAt:   now.UTC(),
		ExpiresAt:     now.UTC().Add(opts.ttl),
	}

	pluginMap := make(map[string]*registry.PluginEntry)
	for _, spec := range opts.plugins {
		platform, dir, ok := strings.Cut(spec, "=")
		if !ok || platform == "" || dir == "" {
			return nil, nil, nil, fmt.Errorf("invalid --plugin spec %q (want <platform>=<dir>)", spec)
		}
		if err := addPluginBundle(pluginMap, platform, dir, opts, now); err != nil {
			return nil, nil, nil, err
		}
	}
	for _, entry := range pluginMap {
		slices.SortFunc(entry.Versions, func(a, b registry.VersionEntry) int {
			c, _ := registry.CompareSemVer(a.Version, b.Version)
			return c
		})
		idx.Plugins = append(idx.Plugins, *entry)
	}
	slices.SortFunc(idx.Plugins, func(a, b registry.PluginEntry) int {
		return strings.Compare(a.ID, b.ID)
	})

	for _, dir := range opts.skills {
		entry, err := addSkillBundle(ctx, dir, opts, now)
		if err != nil {
			return nil, nil, nil, err
		}
		idx.Skills = append(idx.Skills, entry)
	}
	slices.SortFunc(idx.Skills, func(a, b registry.SkillEntry) int {
		return strings.Compare(a.ID, b.ID)
	})

	rawIndex, err = json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("marshal index: %w", err)
	}
	rawIndex = append(rawIndex, '\n')

	if opts.sign {
		priv, err := parsePrivateKey(opts.signingKey)
		if err != nil {
			return nil, nil, nil, err
		}
		rawSig, err = registry.SignIndex(rawIndex, opts.keyID, priv)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("sign index: %w", err)
		}
		pub, ok := priv.Public().(ed25519.PublicKey)
		if !ok {
			return nil, nil, nil, errors.New("invalid ed25519 public key")
		}
		keys := map[string]ed25519.PublicKey{opts.keyID: pub}
		allowedHosts := []string{strings.ToLower(parsedBase.Hostname())}
		cfg := registry.Default()
		if _, err := registry.VerifyAndParseIndex(rawIndex, rawSig, keys, allowedHosts, cfg.MaxArchiveBytes, now); err != nil {
			return nil, nil, nil, fmt.Errorf("self-verify signed index: %w", err)
		}
	}

	if err := os.WriteFile(filepath.Join(opts.outDir, "index.json"), rawIndex, 0o600); err != nil {
		return nil, nil, nil, fmt.Errorf("write index.json: %w", err)
	}
	if len(rawSig) > 0 {
		if err := os.WriteFile(filepath.Join(opts.outDir, "index.json.sig"), rawSig, 0o600); err != nil {
			return nil, nil, nil, fmt.Errorf("write index.json.sig: %w", err)
		}
	}
	return idx, rawIndex, rawSig, nil
}

func addPluginBundle(pluginMap map[string]*registry.PluginEntry, platform, dir string, opts *options, now time.Time) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open plugin dir %q: %w", dir, err)
	}
	insp, err := plugin.Inspect(root)
	_ = root.Close()
	if err != nil {
		return fmt.Errorf("inspect plugin %q: %w", dir, err)
	}
	m := insp.Manifest
	archiveName := fmt.Sprintf("aura-registry-plugin-%s_%s_%s.tar.gz", m.ID, m.Version, strings.ReplaceAll(platform, "-", "_"))
	archivePath := filepath.Join(opts.outDir, archiveName)
	archiveSHA, sizeBytes, err := packDeterministicTarGz(dir, archivePath)
	if err != nil {
		return fmt.Errorf("pack plugin %q: %w", m.ID, err)
	}
	entry, ok := pluginMap[m.ID]
	if !ok {
		tools := make([]registry.PluginToolSummary, 0, len(m.Tools))
		for i := range m.Tools {
			tools = append(tools, registry.PluginToolSummary{
				Name: m.Tools[i].Name,
				Tier: m.Tools[i].Tier,
			})
		}
		entry = &registry.PluginEntry{
			ID:           m.ID,
			Name:         m.Name,
			Description:  m.Description,
			TrustTier:    opts.trustTier,
			BackendKind:  m.Backend.Kind,
			AuthKind:     m.Auth.Kind,
			Egress:       append([]string(nil), m.Egress...),
			Capabilities: append([]string(nil), m.Capabilities...),
			Tools:        tools,
		}
		pluginMap[m.ID] = entry
	}
	artifact := registry.Artifact{
		URL:           strings.TrimRight(opts.baseURL, "/") + "/" + archiveName,
		SHA256:        archiveSHA,
		SizeBytes:     sizeBytes,
		ContentDigest: insp.Digest,
	}
	for i := range entry.Versions {
		if entry.Versions[i].Version == m.Version {
			entry.Versions[i].Artifacts[platform] = artifact
			return nil
		}
	}
	entry.Versions = append(entry.Versions, registry.VersionEntry{
		Version:       m.Version,
		ReleasedAt:    now.UTC(),
		ContentDigest: insp.Digest,
		Artifacts:     map[string]registry.Artifact{platform: artifact},
	})
	return nil
}

func addSkillBundle(ctx context.Context, dir string, opts *options, now time.Time) (registry.SkillEntry, error) {
	res := skills.ScanDir(ctx, dir, "registry")
	if res.Err != nil {
		return registry.SkillEntry{}, fmt.Errorf("scan skill %q: %w", dir, res.Err)
	}
	if len(res.Findings) > 0 || res.Scanned == nil || res.Scanned.Manifest == nil {
		return registry.SkillEntry{}, fmt.Errorf("skill %q failed validation: %v", dir, res.Findings)
	}
	m := res.Scanned.Manifest
	version := "1.0.0"
	if v := strings.TrimSpace(m.Metadata["version"]); v != "" {
		if !registry.ValidSemVer(v) {
			return registry.SkillEntry{}, fmt.Errorf("skill %q has invalid metadata.version %q", m.Name, v)
		}
		version = v
	}
	archiveName := fmt.Sprintf("aura-skill-%s_%s_any.tar.gz", m.Name, version)
	archivePath := filepath.Join(opts.outDir, archiveName)
	archiveSHA, sizeBytes, err := packDeterministicTarGz(dir, archivePath)
	if err != nil {
		return registry.SkillEntry{}, fmt.Errorf("pack skill %q: %w", m.Name, err)
	}
	hasScripts := false
	for _, f := range res.Scanned.Files {
		if strings.HasPrefix(f.Path, "scripts/") {
			hasScripts = true
			break
		}
	}
	return registry.SkillEntry{
		ID:                    m.Name,
		Name:                  m.Name,
		Description:           m.Description,
		TrustTier:             opts.trustTier,
		License:               m.License,
		RequestedCapabilities: append([]string(nil), m.AllowedTools...),
		HasScripts:            hasScripts,
		Versions: []registry.VersionEntry{
			{
				Version:       version,
				ReleasedAt:    now.UTC(),
				ContentDigest: res.Scanned.Digest,
				Artifacts: map[string]registry.Artifact{
					"any": {
						URL:           strings.TrimRight(opts.baseURL, "/") + "/" + archiveName,
						SHA256:        archiveSHA,
						SizeBytes:     sizeBytes,
						ContentDigest: res.Scanned.Digest,
					},
				},
			},
		},
	}, nil
}

func parsePrivateKey(encoded string) (ed25519.PrivateKey, error) {
	if encoded == "" {
		return nil, errors.New("AURA_REGISTRY_SIGNING_KEY is required when --sign is enabled")
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode signing key: %w", err)
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, fmt.Errorf("invalid ed25519 signing key length %d", len(raw))
	}
}

type tarEntry struct {
	rel  string
	info fs.FileInfo
}

func packDeterministicTarGz(srcDir, outPath string) (sha256Hex string, sizeBytes int64, err error) {
	root, err := os.OpenRoot(srcDir)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = root.Close() }()

	var entries []tarEntry
	if err := fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if rel == "." {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode()
		if mode&os.ModeSymlink != 0 || (!mode.IsDir() && !mode.IsRegular()) {
			return fmt.Errorf("unsupported file type at %q", rel)
		}
		entries = append(entries, tarEntry{rel: path.Clean(rel), info: info})
		return nil
	}); err != nil {
		return "", 0, err
	}
	slices.SortFunc(entries, func(a, b tarEntry) int {
		return strings.Compare(a.rel, b.rel)
	})

	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return "", 0, err
	}
	gz.ModTime = time.Time{}
	gz.OS = 255
	tw := tar.NewWriter(gz)

	for _, e := range entries {
		hdr := &tar.Header{
			Name:    e.rel,
			Format:  tar.FormatPAX,
			ModTime: time.Time{},
		}
		if e.info.IsDir() {
			hdr.Typeflag = tar.TypeDir
			hdr.Mode = 0o755
			if err := tw.WriteHeader(hdr); err != nil {
				return "", 0, err
			}
			continue
		}
		hdr.Typeflag = tar.TypeReg
		hdr.Size = e.info.Size()
		if e.info.Mode()&0o111 != 0 {
			hdr.Mode = 0o755
		} else {
			hdr.Mode = 0o644
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return "", 0, err
		}
		f, err := root.Open(e.rel)
		if err != nil {
			return "", 0, err
		}
		_, copyErr := io.Copy(tw, f)
		_ = f.Close()
		if copyErr != nil {
			return "", 0, copyErr
		}
	}
	if err := tw.Close(); err != nil {
		return "", 0, err
	}
	if err := gz.Close(); err != nil {
		return "", 0, err
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(sum[:]), int64(len(data)), nil
}
