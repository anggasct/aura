package lsptools

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const maxLSPBinaryBytes int64 = 512 << 20

type Profile struct {
	Name           string
	LanguageID     string
	Binary         string
	Args           []string
	Extensions     []string
	ExpectedSHA256 string
	ReadOnlyPaths  []string
}

var reviewedProfiles = []Profile{
	{
		Name:       "go",
		LanguageID: "go",
		Binary:     "gopls",
		Args:       []string{"serve"},
		Extensions: []string{".go"},
	},
	{
		Name:       "typescript",
		LanguageID: "typescript",
		Binary:     "typescript-language-server",
		Args:       []string{"--stdio"},
		Extensions: []string{".ts", ".tsx", ".js", ".jsx", ".mts", ".cts", ".mjs", ".cjs"},
	},
	{
		Name:       "python",
		LanguageID: "python",
		Binary:     "pyright-langserver",
		Args:       []string{"--stdio"},
		Extensions: []string{".py", ".pyi"},
	},
	{
		Name:       "rust",
		LanguageID: "rust",
		Binary:     "rust-analyzer",
		Args:       nil,
		Extensions: []string{".rs"},
	},
	{
		Name:       "cpp",
		LanguageID: "cpp",
		Binary:     "clangd",
		Args:       nil,
		Extensions: []string{".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".hh", ".hxx"},
	},
	{
		Name:       "bash",
		LanguageID: "shellscript",
		Binary:     "bash-language-server",
		Args:       []string{"start"},
		Extensions: []string{".sh", ".bash"},
	},
}

func ReviewedProfileNames() []string {
	out := make([]string, len(reviewedProfiles))
	for i := range reviewedProfiles {
		out[i] = reviewedProfiles[i].Name
	}
	return out
}

func LookupProfile(name string) (Profile, bool) {
	return LookupProfileExact(strings.TrimSpace(name))
}

func LookupProfileExact(name string) (Profile, bool) {
	for i := range reviewedProfiles {
		if reviewedProfiles[i].Name != name {
			continue
		}
		p := reviewedProfiles[i]
		p.Args = slices.Clone(p.Args)
		p.Extensions = slices.Clone(p.Extensions)
		p.ReadOnlyPaths = slices.Clone(p.ReadOnlyPaths)
		return p, true
	}
	return Profile{}, false
}

func (p *Profile) SupportsFile(filePath string) bool {
	if p == nil || filePath == "" {
		return false
	}
	ext := strings.ToLower(filepath.Ext(filePath))
	return slices.Contains(p.Extensions, ext)
}

func resolveProfileExecutable(p *Profile) (string, error) {
	if p == nil || strings.TrimSpace(p.Binary) == "" {
		return "", errLSP(ErrorCodeCapabilityUnavailable, "reviewed LSP profile is unavailable")
	}
	if strings.Contains(p.Binary, "/") || strings.Contains(p.Binary, "\\") {
		return "", errLSP(ErrorCodeCapabilityUnavailable, "LSP profile binary must be a reviewed executable name")
	}
	found, err := exec.LookPath(p.Binary)
	if err != nil {
		return "", errLSP(ErrorCodeCapabilityUnavailable, fmt.Sprintf("LSP binary %q is not installed", p.Binary))
	}
	resolved, err := filepath.EvalSymlinks(found)
	if err != nil {
		return "", errLSP(ErrorCodeCapabilityUnavailable, fmt.Sprintf("LSP binary %q could not be resolved", p.Binary))
	}
	if !filepath.IsAbs(resolved) {
		return "", errLSP(ErrorCodeCapabilityUnavailable, "LSP binary path must be absolute")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return "", errLSP(ErrorCodeCapabilityUnavailable, fmt.Sprintf("LSP binary %q is not a regular executable", p.Binary))
	}
	if info.Mode().Perm()&0o002 != 0 {
		return "", errLSP(ErrorCodeCapabilityUnavailable, fmt.Sprintf("LSP binary %q must not be world-writable", p.Binary))
	}
	if p.ExpectedSHA256 != "" {
		if err := verifyFileSHA256(resolved, p.ExpectedSHA256); err != nil {
			return "", err
		}
	}
	return resolved, nil
}

func verifyFileSHA256(path, expectedHex string) error {
	expected := strings.TrimSpace(expectedHex)
	if !isValidSHA256Hex(expected) {
		return errLSP(ErrorCodeInvalidArgument, "LSP binary checksum must be a 64-character hexadecimal SHA-256 digest")
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return errLSP(ErrorCodeCapabilityUnavailable, "open LSP binary directory for checksum verification")
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(filepath.Base(path))
	if err != nil {
		return errLSP(ErrorCodeCapabilityUnavailable, "open LSP binary for checksum verification")
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errLSP(ErrorCodeCapabilityUnavailable, "LSP binary must be a regular file for checksum verification")
	}
	if info.Size() > maxLSPBinaryBytes {
		return errLSP(ErrorCodeCapabilityUnavailable, "LSP binary exceeds maximum allowed size")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxLSPBinaryBytes+1))
	if err != nil {
		return errLSP(ErrorCodeCapabilityUnavailable, "hash LSP binary")
	}
	if n > maxLSPBinaryBytes {
		return errLSP(ErrorCodeCapabilityUnavailable, "LSP binary exceeds maximum allowed size")
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, expected) {
		return errLSP(ErrorCodeCapabilityUnavailable, "LSP binary checksum mismatch")
	}
	return nil
}
