package apps

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/anggasct/aura/internal/platform/egress"
)

const (
	mcpPackagesDirName      = "mcp-packages"
	maxTarballDownloadBytes = 64 << 20
	maxExtractedTotalBytes  = 128 << 20
	maxExtractedFileBytes   = 32 << 20
	maxExtractedFiles       = 4096
	maxArchivePathBytes     = 256
	tarballDownloadTimeout  = 2 * time.Minute
	sealedDirMode           = os.FileMode(0o555)
	sealedFileMode          = os.FileMode(0o444)
	stageDirMode            = os.FileMode(0o700)
	stageFileMode           = os.FileMode(0o600)
)

type InstalledNPMPackage struct {
	PresetID  string `json:"preset_id"`
	Version   string `json:"version"`
	Dir       string `json:"dir"`
	EntryPath string `json:"entry_path"`
	Integrity string `json:"integrity"`
}

type NPMPackageInstaller struct {
	dataRoot   string
	httpClient *http.Client
	resolver   egress.Resolver
}

func NewNPMPackageInstaller(dataRoot string, httpClient *http.Client, resolver egress.Resolver) (*NPMPackageInstaller, error) {
	if strings.TrimSpace(dataRoot) == "" {
		return nil, Errorf(ErrInvalidArgument, "data root is required")
	}
	abs, err := filepath.Abs(dataRoot)
	if err != nil {
		return nil, Errorf(ErrStorage, "data root cannot be resolved")
	}
	if httpClient == nil {
		httpClient = egress.NewAPIClient(resolver)
	}
	return &NPMPackageInstaller{
		dataRoot:   filepath.Clean(abs),
		httpClient: httpClient,
		resolver:   resolver,
	}, nil
}

func VerifySHA512SRI(data []byte, integrity string) error {
	raw, ok := strings.CutPrefix(strings.TrimSpace(integrity), "sha512-")
	if !ok || raw == "" {
		return Errorf(ErrSRIMismatch, "integrity must use sha512- SRI format")
	}
	expected, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(expected) != sha512.Size {
		return Errorf(ErrSRIMismatch, "integrity hash is not valid sha512 base64")
	}
	actual := sha512.Sum512(data)
	if subtle.ConstantTimeCompare(actual[:], expected) != 1 {
		return Errorf(ErrSRIMismatch, "downloaded package integrity hash does not match pinned SRI digest")
	}
	return nil
}

func ComputeSHA512SRI(data []byte) string {
	sum := sha512.Sum512(data)
	return "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
}

func (i *NPMPackageInstaller) Install(ctx context.Context, presetID string, pkg *PinnedNPMPackage) (InstalledNPMPackage, error) {
	if ctx == nil || pkg == nil || strings.TrimSpace(presetID) == "" {
		return InstalledNPMPackage{}, Errorf(ErrInvalidArgument, "context, preset id, and pinned package are required")
	}
	if strings.TrimSpace(pkg.Version) == "" || strings.TrimSpace(pkg.TarballURL) == "" || strings.TrimSpace(pkg.Integrity) == "" || strings.TrimSpace(pkg.EntryPath) == "" {
		return InstalledNPMPackage{}, Errorf(ErrInvalidArgument, "pinned package metadata is incomplete")
	}
	if !validRelativeArchivePath(pkg.EntryPath) {
		return InstalledNPMPackage{}, Errorf(ErrArchiveUnsafe, "package entrypoint path is unsafe")
	}
	cleanPreset := strings.ToLower(strings.TrimSpace(presetID))
	cleanVer := strings.TrimSpace(pkg.Version)
	if strings.ContainsAny(cleanPreset, "/\\..") || strings.ContainsAny(cleanVer, "/\\") || strings.Contains(cleanVer, "..") {
		return InstalledNPMPackage{}, Errorf(ErrInvalidArgument, "preset id or version contains invalid path characters")
	}

	destDir := filepath.Join(i.dataRoot, mcpPackagesDirName, cleanPreset, cleanVer)
	entryAbs := filepath.Join(destDir, filepath.FromSlash(pkg.EntryPath))
	if info, err := os.Stat(entryAbs); err == nil && info.Mode().IsRegular() {
		return InstalledNPMPackage{
			PresetID:  cleanPreset,
			Version:   cleanVer,
			Dir:       destDir,
			EntryPath: entryAbs,
			Integrity: pkg.Integrity,
		}, nil
	}

	tarballBytes, err := i.downloadTarball(ctx, pkg.TarballURL)
	if err != nil {
		return InstalledNPMPackage{}, err
	}
	if err := VerifySHA512SRI(tarballBytes, pkg.Integrity); err != nil {
		return InstalledNPMPackage{}, err
	}

	parentDir := filepath.Dir(destDir)
	if err := os.MkdirAll(parentDir, stageDirMode); err != nil {
		return InstalledNPMPackage{}, Errorf(ErrStorage, "package directory cannot be created")
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return InstalledNPMPackage{}, Errorf(ErrStorage, "staging name generation failed")
	}
	stageDir := filepath.Join(parentDir, ".stage-"+hex.EncodeToString(suffix[:]))
	if err := os.Mkdir(stageDir, stageDirMode); err != nil {
		return InstalledNPMPackage{}, Errorf(ErrStorage, "staging directory cannot be created")
	}
	defer func() { _ = removeSealedTree(stageDir) }()

	if err := extractTarGzSafe(tarballBytes, stageDir, false); err != nil {
		return InstalledNPMPackage{}, err
	}
	for idx := range pkg.Dependencies {
		dep := &pkg.Dependencies[idx]
		if !validRelativeArchivePath(dep.InstallPath) || !strings.HasPrefix(dep.InstallPath, "node_modules/") {
			return InstalledNPMPackage{}, Errorf(ErrArchiveUnsafe, "dependency install path is unsafe")
		}
		depBytes, dlErr := i.downloadTarball(ctx, dep.TarballURL)
		if dlErr != nil {
			return InstalledNPMPackage{}, dlErr
		}
		if sriErr := VerifySHA512SRI(depBytes, dep.Integrity); sriErr != nil {
			return InstalledNPMPackage{}, sriErr
		}
		depDest := filepath.Join(stageDir, "package", filepath.FromSlash(dep.InstallPath))
		if mkErr := os.MkdirAll(depDest, stageDirMode); mkErr != nil {
			return InstalledNPMPackage{}, Errorf(ErrStorage, "dependency directory cannot be created")
		}
		if extErr := extractTarGzSafe(depBytes, depDest, true); extErr != nil {
			return InstalledNPMPackage{}, extErr
		}
	}
	stagedEntry := filepath.Join(stageDir, filepath.FromSlash(pkg.EntryPath))
	if info, err := os.Lstat(stagedEntry); err != nil || !info.Mode().IsRegular() {
		return InstalledNPMPackage{}, Errorf(ErrArchiveUnsafe, "pinned entrypoint is missing from package archive")
	}
	if err := sealReadOnlyTree(stageDir); err != nil {
		return InstalledNPMPackage{}, Errorf(ErrStorage, "package tree cannot be sealed read-only")
	}
	if _, err := os.Lstat(destDir); err == nil {
		_ = removeSealedTree(destDir)
	}
	if err := os.Rename(stageDir, destDir); err != nil {
		return InstalledNPMPackage{}, Errorf(ErrStorage, "package directory cannot be activated")
	}
	return InstalledNPMPackage{
		PresetID:  cleanPreset,
		Version:   cleanVer,
		Dir:       destDir,
		EntryPath: entryAbs,
		Integrity: pkg.Integrity,
	}, nil
}

func (i *NPMPackageInstaller) downloadTarball(ctx context.Context, rawURL string) ([]byte, error) {
	if !egress.IsLoopbackBaseURL(rawURL) {
		if _, err := egress.Validate(ctx, rawURL, i.resolver); err != nil {
			return nil, Errorf(ErrUnavailable, "package download URL rejected by egress policy")
		}
	}
	dlCtx, cancel := context.WithTimeout(ctx, tarballDownloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(dlCtx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, Errorf(ErrInvalidArgument, "package download URL is invalid")
	}
	resp, err := i.httpClient.Do(req)
	if err != nil {
		return nil, Errorf(ErrUnavailable, "package download failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, Errorf(ErrUnavailable, "package download returned non-200 status")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxTarballDownloadBytes+1))
	if err != nil {
		return nil, Errorf(ErrUnavailable, "package download read failed")
	}
	if int64(len(data)) > maxTarballDownloadBytes {
		return nil, Errorf(ErrArchiveUnsafe, "package archive exceeds size limit")
	}
	return data, nil
}

func validRelativeArchivePath(raw string) bool {
	if raw == "" || len(raw) > maxArchivePathBytes {
		return false
	}
	if strings.ContainsAny(raw, "\\\x00") {
		return false
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return false
		}
	}
	if strings.HasPrefix(raw, "/") {
		return false
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return false
	}
	return !slicesContainsTraversal(strings.Split(raw, "/"))
}

func slicesContainsTraversal(parts []string) bool {
	for _, p := range parts {
		if p == ".." {
			return true
		}
	}
	return false
}

func extractTarGzSafe(archive []byte, dstDir string, stripTopPrefix bool) error {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return Errorf(ErrArchiveUnsafe, "archive is not valid gzip")
	}
	defer func() { _ = gz.Close() }()

	root, err := os.OpenRoot(dstDir)
	if err != nil {
		return Errorf(ErrStorage, "staging root cannot be opened")
	}
	defer func() { _ = root.Close() }()

	tr := tar.NewReader(gz)
	seenLower := make(map[string]struct{})
	var totalBytes int64
	fileCount := 0

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Errorf(ErrArchiveUnsafe, "archive tar stream is malformed")
		}
		if hdr.Typeflag == tar.TypeXHeader || hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeGNULongName {
			continue
		}
		rawName := strings.TrimPrefix(hdr.Name, "./")
		if rawName == "" || rawName == "." {
			continue
		}
		if !validRelativeArchivePath(rawName) {
			return Errorf(ErrArchiveUnsafe, "archive contains disallowed path")
		}
		clean := path.Clean(rawName)
		if stripTopPrefix {
			_, after, hasSlash := strings.Cut(clean, "/")
			if !hasSlash || after == "" {
				continue
			}
			clean = after
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(clean, stageDirMode); err != nil {
				return Errorf(ErrStorage, "archive directory creation failed")
			}
		case tar.TypeReg:
			fileCount++
			if fileCount > maxExtractedFiles {
				return Errorf(ErrArchiveUnsafe, "archive exceeds maximum file count")
			}
			lower := strings.ToLower(clean)
			if _, dup := seenLower[lower]; dup {
				return Errorf(ErrArchiveUnsafe, "archive contains colliding file paths")
			}
			seenLower[lower] = struct{}{}
			if hdr.Size < 0 || hdr.Size > maxExtractedFileBytes {
				return Errorf(ErrArchiveUnsafe, "archive file exceeds size bound")
			}
			if parent := path.Dir(clean); parent != "." {
				if err := root.MkdirAll(parent, stageDirMode); err != nil {
					return Errorf(ErrStorage, "archive parent directory creation failed")
				}
			}
			out, err := root.OpenFile(clean, os.O_WRONLY|os.O_CREATE|os.O_EXCL, stageFileMode)
			if err != nil {
				return Errorf(ErrArchiveUnsafe, "archive file cannot be created")
			}
			written, copyErr := io.Copy(out, io.LimitReader(tr, maxExtractedFileBytes+1))
			closeErr := out.Close()
			if copyErr != nil || closeErr != nil {
				return Errorf(ErrArchiveUnsafe, "archive file extraction failed")
			}
			if written > maxExtractedFileBytes {
				return Errorf(ErrArchiveUnsafe, "archive file exceeds size bound")
			}
			totalBytes += written
			if totalBytes > maxExtractedTotalBytes {
				return Errorf(ErrArchiveUnsafe, "archive uncompressed total exceeds size bound")
			}
		default:
			return Errorf(ErrArchiveUnsafe, "archive contains disallowed non-regular entry")
		}
	}
	return nil
}

func sealReadOnlyTree(rootDir string) error {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	var dirs []string
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}
		return root.Chmod(rel, sealedFileMode)
	})
	if err != nil {
		return err
	}
	for idx := len(dirs) - 1; idx >= 0; idx-- {
		if dirs[idx] == "." {
			continue
		}
		if err := root.Chmod(dirs[idx], sealedDirMode); err != nil {
			return err
		}
	}
	return os.Chmod(rootDir, sealedDirMode)
}

func removeSealedTree(rootDir string) error {
	_ = os.Chmod(rootDir, stageDirMode)
	if root, err := os.OpenRoot(rootDir); err == nil {
		_ = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if rel == "." {
				return nil
			}
			if d.IsDir() {
				_ = root.Chmod(rel, stageDirMode)
			} else {
				_ = root.Chmod(rel, stageFileMode)
			}
			return nil
		})
		_ = root.Close()
	}
	return os.RemoveAll(rootDir)
}
