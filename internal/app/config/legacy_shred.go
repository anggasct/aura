package config

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
)

type LegacyShredCandidate struct {
	CanonicalPath string `json:"-"`
	DisplayPath   string `json:"display_path"`
	Basename      string `json:"basename"`
	Size          int64  `json:"size"`
	ContentSHA256 string `json:"content_sha256"`
}

type LegacyShredPlan struct {
	Candidates []LegacyShredCandidate
	Digest     string
}

type LegacyShredResult struct {
	Shredded []string `json:"shredded"`
	Count    int      `json:"count"`
}

func PlanLegacySecretShred(
	ctx context.Context,
	baseYAMLPath string,
	store *configcontrol.Store,
	explicitPath string,
) (*LegacyShredPlan, error) {
	eff, revisions, err := loadEffectiveForShred(ctx, baseYAMLPath, store)
	if err != nil {
		return nil, err
	}
	referenced := collectAllReferencedFileSecretPaths(eff)

	var targetPaths []string
	if trimmed := strings.TrimSpace(explicitPath); trimmed != "" {
		cleaned := filepath.Clean(trimmed)
		if !filepath.IsAbs(cleaned) || cleaned != trimmed {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "path must be an absolute, clean filesystem path")
		}
		targetPaths = []string{cleaned}
	} else {
		targetPaths = discoverPreviouslyMigratedFilePaths(revisions, referenced)
	}

	candidates := make([]LegacyShredCandidate, 0, len(targetPaths))
	for _, p := range targetPaths {
		if isReferencedFileSecretPath(referenced, p) {
			return nil, fault.New(
				configcontrol.ErrorCodeLegacySecretStillReferenced,
				fmt.Sprintf("refusing to shred %q because it is still referenced in active configuration or aura.yaml", maskLegacyFilePath(p)),
			)
		}
		info, statErr := os.Lstat(p)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				if strings.TrimSpace(explicitPath) != "" {
					return nil, fault.New(configcontrol.ErrorCodeLegacySecretNotFound, fmt.Sprintf("file %q does not exist", maskLegacyFilePath(p)))
				}
				continue
			}
			return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "cannot inspect legacy secret file", statErr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, fmt.Sprintf("refusing to shred symlink %q", maskLegacyFilePath(p)))
		}
		if !info.Mode().IsRegular() {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, fmt.Sprintf("refusing to shred non-regular file %q", maskLegacyFilePath(p)))
		}
		if info.Size() > maxLegacySecretFileBytes {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, fmt.Sprintf("refusing to shred %q: file exceeds 64 KiB secret limit", maskLegacyFilePath(p)))
		}
		raw, _, readErr := readLegacySecretFileBytes(p)
		if readErr != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "cannot read legacy secret file for digest", readErr)
		}
		sum := sha256.Sum256(raw)
		clear(raw)
		candidates = append(candidates, LegacyShredCandidate{
			CanonicalPath: p,
			DisplayPath:   maskLegacyFilePath(p),
			Basename:      filepath.Base(p),
			Size:          info.Size(),
			ContentSHA256: hex.EncodeToString(sum[:]),
		})
	}

	slices.SortFunc(candidates, func(a, b LegacyShredCandidate) int {
		return strings.Compare(a.CanonicalPath, b.CanonicalPath)
	})

	digestPayload := make([]any, 0, len(candidates))
	for i := range candidates {
		digestPayload = append(digestPayload, map[string]any{
			"path":           candidates[i].CanonicalPath,
			"size":           candidates[i].Size,
			"content_sha256": candidates[i].ContentSHA256,
		})
	}
	digest, err := configcontrol.CanonicalSHA256(map[string]any{
		"action":     "secrets.shred-legacy",
		"candidates": digestPayload,
	})
	if err != nil {
		return nil, err
	}

	return &LegacyShredPlan{
		Candidates: candidates,
		Digest:     digest,
	}, nil
}

func ExecuteLegacySecretShred(
	ctx context.Context,
	baseYAMLPath string,
	store *configcontrol.Store,
	explicitPath string,
) (*LegacyShredResult, error) {
	plan, err := PlanLegacySecretShred(ctx, baseYAMLPath, store, explicitPath)
	if err != nil {
		return nil, err
	}
	shredded := make([]string, 0, len(plan.Candidates))
	for i := range plan.Candidates {
		c := &plan.Candidates[i]
		if err := shredRegularFile(c.CanonicalPath); err != nil {
			return nil, err
		}
		shredded = append(shredded, c.DisplayPath)
	}
	return &LegacyShredResult{
		Shredded: shredded,
		Count:    len(shredded),
	}, nil
}

func shredRegularFile(canonicalPath string) error {
	info, err := os.Lstat(canonicalPath)
	if err != nil {
		return fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "stat target file before shred", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fault.New(configcontrol.ErrorCodeInvalidArgument, "refusing to shred symlink")
	}
	if !info.Mode().IsRegular() {
		return fault.New(configcontrol.ErrorCodeInvalidArgument, "refusing to shred non-regular file")
	}
	if info.Size() > maxLegacySecretFileBytes {
		return fault.New(configcontrol.ErrorCodeInvalidArgument, "file exceeds 64 KiB secret limit")
	}

	root, err := os.OpenRoot(filepath.Dir(canonicalPath))
	if err != nil {
		return fault.Wrap(configcontrol.ErrorCodeUnavailable, "open parent directory for shred", err)
	}
	defer func() { _ = root.Close() }()

	base := filepath.Base(canonicalPath)
	f, err := root.OpenFile(base, os.O_RDWR, 0)
	if err != nil {
		return fault.Wrap(configcontrol.ErrorCodeUnavailable, "open target file for shred", err)
	}
	fInfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fault.Wrap(configcontrol.ErrorCodeUnavailable, "stat open target file", err)
	}
	if !fInfo.Mode().IsRegular() || fInfo.Size() > maxLegacySecretFileBytes {
		_ = f.Close()
		return fault.New(configcontrol.ErrorCodeInvalidArgument, "target file is not a valid legacy secret file")
	}

	size := int(fInfo.Size())
	if size > 0 {
		zeros := make([]byte, size)
		if err := overwriteAndSync(f, zeros); err != nil {
			_ = f.Close()
			return err
		}
		randomBuf := make([]byte, size)
		if _, err := io.ReadFull(rand.Reader, randomBuf); err != nil {
			_ = f.Close()
			return fault.Wrap(configcontrol.ErrorCodeUnavailable, "generate random overwrite bytes", err)
		}
		if err := overwriteAndSync(f, randomBuf); err != nil {
			clear(randomBuf)
			_ = f.Close()
			return err
		}
		clear(randomBuf)
	}

	if err := f.Close(); err != nil {
		return fault.Wrap(configcontrol.ErrorCodeUnavailable, "close shredded file", err)
	}
	if err := root.Remove(base); err != nil {
		return fault.Wrap(configcontrol.ErrorCodeUnavailable, "remove shredded file", err)
	}
	dir, err := root.Open(".")
	if err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func overwriteAndSync(f *os.File, buf []byte) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fault.Wrap(configcontrol.ErrorCodeUnavailable, "seek file for overwrite", err)
	}
	if _, err := f.Write(buf); err != nil {
		return fault.Wrap(configcontrol.ErrorCodeUnavailable, "overwrite file bytes", err)
	}
	if err := f.Sync(); err != nil {
		return fault.Wrap(configcontrol.ErrorCodeUnavailable, "sync overwritten file", err)
	}
	return nil
}

func loadEffectiveForShred(ctx context.Context, baseYAMLPath string, store *configcontrol.Store) (*EffectiveConfig, []configcontrol.Revision, error) {
	overlayMap := map[string]any{}
	var revisions []configcontrol.Revision
	if store != nil {
		active, rev, err := store.Active(ctx)
		if err != nil {
			return nil, nil, err
		}
		if rev != nil && strings.TrimSpace(rev.SnapshotJSON) != "" {
			decoded, decErr := unmarshalJSONMapPreserveInts([]byte(rev.SnapshotJSON))
			if decErr != nil {
				return nil, nil, fmt.Errorf("decode active overlay snapshot: %w", decErr)
			}
			overlayMap = decoded
		}
		if active.ActiveRevision > 0 {
			revs, listErr := store.ListRevisions(ctx, 200, 0)
			if listErr != nil {
				return nil, nil, listErr
			}
			revisions = revs
		}
	}
	eff, err := LoadEffective(&EffectiveOptions{
		BaseYAMLPath: baseYAMLPath,
		OverlayMap:   overlayMap,
	})
	if err != nil {
		return nil, nil, err
	}
	return eff, revisions, nil
}

func collectAllReferencedFileSecretPaths(eff *EffectiveConfig) map[string]bool {
	referenced := map[string]bool{}
	if eff == nil {
		return referenced
	}
	if eff.Config != nil {
		for _, occ := range collectConfigSecretRefs(eff.Config) {
			if p := occ.Ref.Reference().File; p != "" {
				addReferencedFileSecretPath(referenced, p)
			}
		}
	}
	walkPatchValuesWithIndex(eff.YAMLMap, "", func(_, val string) {
		trimmed := strings.TrimSpace(val)
		if p, ok := strings.CutPrefix(trimmed, "file://"); ok && strings.TrimSpace(p) != "" {
			addReferencedFileSecretPath(referenced, p)
		}
	})
	walkPatchValuesWithIndex(eff.EffectiveMap, "", func(_, val string) {
		trimmed := strings.TrimSpace(val)
		if p, ok := strings.CutPrefix(trimmed, "file://"); ok && strings.TrimSpace(p) != "" {
			addReferencedFileSecretPath(referenced, p)
		}
	})
	return referenced
}

func addReferencedFileSecretPath(referenced map[string]bool, rawPath string) {
	cleaned := filepath.Clean(rawPath)
	referenced[cleaned] = true
	if resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(cleaned)); err == nil && resolvedDir != "" {
		referenced[filepath.Join(resolvedDir, filepath.Base(cleaned))] = true
	}
}

func isReferencedFileSecretPath(referenced map[string]bool, candidatePath string) bool {
	cleaned := filepath.Clean(candidatePath)
	if referenced[cleaned] {
		return true
	}
	if resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(cleaned)); err == nil && resolvedDir != "" {
		return referenced[filepath.Join(resolvedDir, filepath.Base(cleaned))]
	}
	return false
}

func discoverPreviouslyMigratedFilePaths(revisions []configcontrol.Revision, referenced map[string]bool) []string {
	found := map[string]bool{}
	for i := range revisions {
		rev := &revisions[i]
		for _, rawJSON := range []string{rev.SnapshotJSON, rev.PatchJSON} {
			if strings.TrimSpace(rawJSON) == "" {
				continue
			}
			decoded, err := unmarshalJSONMapPreserveInts([]byte(rawJSON))
			if err != nil {
				continue
			}
			walkPatchValuesWithIndex(decoded, "", func(dotPath, val string) {
				if !isSecretRefFieldPath(dotPath) {
					return
				}
				trimmed := strings.TrimSpace(val)
				if p, ok := strings.CutPrefix(trimmed, "file://"); ok && filepath.IsAbs(p) {
					cleaned := filepath.Clean(p)
					if !isReferencedFileSecretPath(referenced, cleaned) {
						found[cleaned] = true
					}
				}
			})
		}
	}
	out := make([]string, 0, len(found))
	for p := range found {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}
