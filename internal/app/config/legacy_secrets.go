package config

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	maxLegacySecretFileBytes = 64 * 1024
	legacySourceIDDomain     = "aura-legacy-file-v1"
	legacyStatusReady        = "ready"
	legacyStatusMissing      = "missing"
	legacyStatusUnreadable   = "unreadable"
	legacyStatusEmpty        = "empty"
	legacyStatusSymlink      = "symlink_denied"
	legacyStatusTooLarge     = "too_large"
	legacyStatusLockedYAML   = "locked_by_yaml"
	legacyStatusLockedEnv    = "locked_by_env"
)

type secretRefOccurrence struct {
	ConfigPath string
	Ref        secret.Ref
}

type legacyFileScanEntry struct {
	item          appchannel.LegacyFileSecretItem
	canonicalPath string
	inYAML        bool
}

var secretRefPathPatterns = sync.OnceValue(func() [][]string {
	seen := map[string]bool{}
	var patterns [][]string
	addPattern := func(segs []string) {
		if len(segs) == 0 {
			return
		}
		key := strings.Join(segs, ".")
		if key == "master_key_ref" || seen[key] {
			return
		}
		seen[key] = true
		cp := slices.Clone(segs)
		patterns = append(patterns, cp)
	}
	var walkType func(t reflect.Type, prefix []string)
	walkType = func(t reflect.Type, prefix []string) {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t == reflect.TypeFor[secret.Ref]() {
			addPattern(prefix)
			return
		}
		switch t.Kind() {
		case reflect.Struct:
			for i := range t.NumField() {
				f := t.Field(i)
				if !f.IsExported() {
					continue
				}
				if f.Anonymous {
					walkType(f.Type, prefix)
					continue
				}
				tag := f.Tag.Get("json")
				if tag == "-" {
					continue
				}
				name, _, _ := strings.Cut(tag, ",")
				if name == "" {
					continue
				}
				next := make([]string, len(prefix)+1)
				copy(next, prefix)
				next[len(prefix)] = name
				walkType(f.Type, next)
			}
		case reflect.Map:
			next := make([]string, len(prefix)+1)
			copy(next, prefix)
			next[len(prefix)] = "*"
			walkType(t.Elem(), next)
		case reflect.Slice, reflect.Array:
			next := make([]string, len(prefix)+1)
			copy(next, prefix)
			next[len(prefix)] = "*"
			walkType(t.Elem(), next)
		default:
		}
	}
	walkType(reflect.TypeFor[Config](), nil)
	addPattern([]string{"diagnostics", "sentry_dsn_ref"})
	return patterns
})

func isSecretRefFieldPath(dotPath string) bool {
	segs := splitPathSegmentsForMatch(dotPath)
	if len(segs) == 0 {
		return false
	}
	for _, pat := range secretRefPathPatterns() {
		if len(pat) != len(segs) {
			continue
		}
		matched := true
		for i := range pat {
			if pat[i] != "*" && pat[i] != segs[i] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func splitPathSegmentsForMatch(dotPath string) []string {
	trimmed := strings.TrimPrefix(strings.TrimSpace(dotPath), ".")
	if trimmed == "" {
		return nil
	}
	rawParts := strings.Split(trimmed, ".")
	out := make([]string, 0, len(rawParts)+2)
	for _, part := range rawParts {
		if part == "" {
			continue
		}
		for {
			openIdx := strings.IndexByte(part, '[')
			if openIdx < 0 {
				if part != "" {
					out = append(out, part)
				}
				break
			}
			head := part[:openIdx]
			if head != "" {
				out = append(out, head)
			}
			closeIdx := strings.IndexByte(part[openIdx+1:], ']')
			if closeIdx < 0 {
				break
			}
			out = append(out, "*")
			part = part[openIdx+1+closeIdx+1:]
		}
	}
	return out
}

func collectConfigSecretRefs(cfg *Config) []secretRefOccurrence {
	if cfg == nil {
		return nil
	}
	var out []secretRefOccurrence
	var walk func(v reflect.Value, prefix string)
	walk = func(v reflect.Value, prefix string) {
		if !v.IsValid() {
			return
		}
		for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
			if v.IsNil() {
				return
			}
			v = v.Elem()
		}
		if v.Type() == reflect.TypeFor[secret.Ref]() {
			if ref, ok := v.Interface().(secret.Ref); ok && !ref.IsZero() {
				out = append(out, secretRefOccurrence{ConfigPath: prefix, Ref: ref})
			}
			return
		}
		switch v.Kind() {
		case reflect.Struct:
			t := v.Type()
			for i := range v.NumField() {
				f := t.Field(i)
				if !f.IsExported() {
					continue
				}
				if f.Anonymous {
					walk(v.Field(i), prefix)
					continue
				}
				tag := f.Tag.Get("json")
				if tag == "-" {
					continue
				}
				name, _, _ := strings.Cut(tag, ",")
				if name == "" {
					continue
				}
				next := name
				if prefix != "" {
					next = prefix + "." + name
				}
				walk(v.Field(i), next)
			}
		case reflect.Map:
			if v.Type().Key().Kind() != reflect.String {
				return
			}
			keys := make([]string, 0, v.Len())
			iter := v.MapRange()
			for iter.Next() {
				keys = append(keys, iter.Key().String())
			}
			slices.Sort(keys)
			for _, k := range keys {
				next := k
				if prefix != "" {
					next = prefix + "." + k
				}
				walk(v.MapIndex(reflect.ValueOf(k)), next)
			}
		case reflect.Slice, reflect.Array:
			for i := range v.Len() {
				next := fmt.Sprintf("%s[%d]", prefix, i)
				walk(v.Index(i), next)
			}
		default:
		}
	}
	walk(reflect.ValueOf(cfg), "")
	return out
}

func detectForbiddenNewFileSecretRefs(current *EffectiveConfig, patch map[string]any, proposed *EffectiveConfig) []ValidationFieldError {
	seen := map[string]bool{}
	var errs []ValidationFieldError
	addErr := func(path string) {
		if seen[path] {
			return
		}
		seen[path] = true
		errs = append(errs, ValidationFieldError{
			Path:    path,
			Message: "Control Plane requires vault:// secret references; creating new file:// secret paths is blocked",
			Code:    string(configcontrol.ErrorCodeFileSecretRefForbidden),
		})
	}

	walkPatchValuesWithIndex(patch, "", func(dotPath, val string) {
		trimmed := strings.TrimSpace(val)
		if !strings.HasPrefix(trimmed, "file://") {
			return
		}
		if !isSecretRefFieldPath(dotPath) {
			return
		}
		beforeVal, ok := lookupEffectivePathValue(current.EffectiveMap, dotPath)
		if ok {
			if beforeStr, isStr := beforeVal.(string); isStr && strings.TrimSpace(beforeStr) == trimmed {
				return
			}
		}
		addErr(dotPath)
	})

	if proposed != nil && proposed.Config != nil {
		beforeRefs := map[string]string{}
		if current != nil && current.Config != nil {
			for _, occ := range collectConfigSecretRefs(current.Config) {
				beforeRefs[occ.ConfigPath] = occ.Ref.String()
			}
		}
		for _, occ := range collectConfigSecretRefs(proposed.Config) {
			if occ.ConfigPath == "master_key_ref" {
				continue
			}
			if occ.Ref.Reference().File == "" {
				continue
			}
			if beforeRefs[occ.ConfigPath] == occ.Ref.String() {
				continue
			}
			addErr(occ.ConfigPath)
		}
	}

	slices.SortFunc(errs, func(a, b ValidationFieldError) int {
		return strings.Compare(a.Path, b.Path)
	})
	return errs
}

func walkPatchValuesWithIndex(v any, prefix string, fn func(dotPath, strVal string)) {
	switch node := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(node))
		for k := range node {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			next := k
			if prefix != "" {
				next = prefix + "." + k
			}
			walkPatchValuesWithIndex(node[k], next, fn)
		}
	case []any:
		for i, item := range node {
			next := fmt.Sprintf("%s[%d]", prefix, i)
			walkPatchValuesWithIndex(item, next, fn)
		}
	case string:
		if prefix != "" {
			fn(prefix, node)
		}
	}
}

func lookupEffectivePathValue(root map[string]any, dotPath string) (any, bool) {
	if root == nil || strings.TrimSpace(dotPath) == "" {
		return nil, false
	}
	var cur any = root
	parts := strings.Split(dotPath, ".")
	for _, part := range parts {
		if part == "" {
			continue
		}
		name := part
		var idxParts []int
		if openIdx := strings.IndexByte(part, '['); openIdx >= 0 {
			name = part[:openIdx]
			rest := part[openIdx:]
			for rest != "" {
				if rest[0] != '[' {
					return nil, false
				}
				closeIdx := strings.IndexByte(rest, ']')
				if closeIdx < 0 {
					return nil, false
				}
				idx, err := strconv.Atoi(rest[1:closeIdx])
				if err != nil || idx < 0 {
					return nil, false
				}
				idxParts = append(idxParts, idx)
				rest = rest[closeIdx+1:]
			}
		}
		if name != "" {
			m, ok := cur.(map[string]any)
			if !ok {
				return nil, false
			}
			next, exists := m[name]
			if !exists {
				return nil, false
			}
			cur = next
		}
		for _, idx := range idxParts {
			arr, ok := cur.([]any)
			if !ok || idx >= len(arr) {
				return nil, false
			}
			cur = arr[idx]
		}
	}
	return cur, true
}

func forbiddenFileSecretRefError(plan *PatchPlan) error {
	if plan == nil {
		return nil
	}
	var paths []string
	for _, e := range plan.Errors {
		if e.Code == string(configcontrol.ErrorCodeFileSecretRefForbidden) {
			paths = append(paths, e.Path)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	return fault.New(
		configcontrol.ErrorCodeFileSecretRefForbidden,
		"Control Plane requires vault:// secret references; creating new file:// secret paths is blocked ("+strings.Join(paths, ", ")+")",
	)
}

func ScanLegacyFileSecrets(eff *EffectiveConfig, existingVaultNames map[string]bool) []appchannel.LegacyFileSecretItem {
	entries := scanLegacyFileSecretsInternal(eff, existingVaultNames)
	out := make([]appchannel.LegacyFileSecretItem, 0, len(entries))
	for i := range entries {
		out = append(out, entries[i].item)
	}
	return out
}

func scanLegacyFileSecretsInternal(eff *EffectiveConfig, existingVaultNames map[string]bool) []legacyFileScanEntry {
	if eff == nil || eff.Config == nil {
		return []legacyFileScanEntry{}
	}
	type grouped struct {
		canonicalPath string
		configPaths   []string
		inEnv         bool
		inYAML        bool
		inSQLite      bool
	}
	byPath := map[string]*grouped{}
	for _, occ := range collectConfigSecretRefs(eff.Config) {
		if occ.ConfigPath == "master_key_ref" {
			continue
		}
		rawFile := occ.Ref.Reference().File
		if rawFile == "" {
			continue
		}
		canonicalPath := filepath.Clean(rawFile)
		g, exists := byPath[canonicalPath]
		if !exists {
			g = &grouped{canonicalPath: canonicalPath}
			byPath[canonicalPath] = g
		}
		if !slices.Contains(g.configPaths, occ.ConfigPath) {
			g.configPaths = append(g.configPaths, occ.ConfigPath)
		}
		metaPath := normalizeMetaPath(occ.ConfigPath)
		if hasOverlappingPath(eff.EnvPaths, occ.ConfigPath) || hasOverlappingPath(eff.EnvPaths, metaPath) {
			g.inEnv = true
		}
		if hasOverlappingPath(eff.YAMLPaths, occ.ConfigPath) || hasOverlappingPath(eff.YAMLPaths, metaPath) {
			g.inYAML = true
		}
		ptr := dotPathToJSONPointer(occ.ConfigPath)
		if prov, ok := eff.Provenance[ptr]; ok {
			switch prov.Source {
			case SourceEnv:
				g.inEnv = true
			case SourceSQLite:
				g.inSQLite = true
			case SourceYAML:
				g.inYAML = true
			}
		} else if prov, ok := eff.Provenance[dotPathToJSONPointer(metaPath)]; ok {
			switch prov.Source {
			case SourceEnv:
				g.inEnv = true
			case SourceSQLite:
				g.inSQLite = true
			case SourceYAML:
				g.inYAML = true
			}
		}
	}

	entries := make([]legacyFileScanEntry, 0, len(byPath))
	for _, g := range byPath {
		slices.Sort(g.configPaths)
		sourceID := legacySourceIDForPath(g.canonicalPath)
		basename := filepath.Base(g.canonicalPath)
		displayPath := maskLegacyFilePath(g.canonicalPath)
		suggested := suggestVaultName(basename, g.configPaths)
		alreadyInVault := existingVaultNames != nil && existingVaultNames[suggested]

		sourceLayer := SourceYAML
		switch {
		case g.inEnv:
			sourceLayer = SourceEnv
		case g.inSQLite && eff.ConfigMode != ConfigModeGitOpsLocked:
			sourceLayer = SourceSQLite
		case g.inYAML:
			sourceLayer = SourceYAML
		}

		locked := false
		lockStatus := ""
		if g.inEnv {
			locked = true
			lockStatus = legacyStatusLockedEnv
		} else if eff.ConfigMode == ConfigModeGitOpsLocked && g.inYAML {
			locked = true
			lockStatus = legacyStatusLockedYAML
		}

		fileStatus, fingerprint, contentSHA := inspectLegacySecretFile(g.canonicalPath)
		status := fileStatus
		if locked && fileStatus == legacyStatusReady {
			status = lockStatus
		} else if locked && fileStatus == legacyStatusMissing {
			status = lockStatus
		}

		testKind, testProvider := inferLegacyTestTarget(eff.Config, g.configPaths)
		entries = append(entries, legacyFileScanEntry{
			canonicalPath: g.canonicalPath,
			inYAML:        g.inYAML,
			item: appchannel.LegacyFileSecretItem{
				SourceID:           sourceID,
				DisplayPath:        displayPath,
				Basename:           basename,
				ConfigPaths:        g.configPaths,
				SuggestedVaultName: suggested,
				AlreadyInVault:     alreadyInVault,
				Status:             status,
				FileFingerprint:    fingerprint,
				ContentSHA256:      contentSHA,
				SourceLayer:        sourceLayer,
				Locked:             locked,
				TestKind:           testKind,
				TestProvider:       testProvider,
			},
		})
	}

	slices.SortFunc(entries, func(a, b legacyFileScanEntry) int {
		if c := strings.Compare(a.item.Basename, b.item.Basename); c != 0 {
			return c
		}
		return strings.Compare(a.item.SourceID, b.item.SourceID)
	})
	return entries
}

func legacySourceIDForPath(canonicalPath string) string {
	sum := sha256.Sum256([]byte(legacySourceIDDomain + "\x00" + filepath.Clean(canonicalPath)))
	return "leg_" + hex.EncodeToString(sum[:8])
}

func maskLegacyFilePath(canonicalPath string) string {
	cleaned := filepath.Clean(canonicalPath)
	base := filepath.Base(cleaned)
	parent := filepath.Base(filepath.Dir(cleaned))
	if parent == "" || parent == "." || parent == string(filepath.Separator) {
		return ".../" + base
	}
	return ".../" + parent + "/" + base
}

func suggestVaultName(basename string, configPaths []string) string {
	raw := strings.ToLower(strings.TrimSpace(basename))
	for _, ext := range []string{".txt", ".key", ".secret", ".token"} {
		if strings.HasSuffix(raw, ext) && len(raw) > len(ext)+1 {
			raw = strings.TrimSuffix(raw, ext)
			break
		}
	}
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '_' || r == '-':
			b.WriteByte('_')
		case r == '.':
			b.WriteByte('_')
		}
	}
	slug := strings.Trim(b.String(), "_")
	for strings.Contains(slug, "__") {
		slug = strings.ReplaceAll(slug, "__", "_")
	}
	if slug == "" && len(configPaths) > 0 {
		slug = "migrated_secret"
	}
	if slug == "" || slug[0] < 'a' || slug[0] > 'z' {
		slug = "s_" + slug
	}
	if len(slug) > 64 {
		slug = slug[:64]
	}
	if !secret.ValidVaultName(slug) {
		return "migrated_secret"
	}
	return slug
}

func inspectLegacySecretFile(canonicalPath string) (status, fingerprint, contentSHA string) {
	raw, st, err := readLegacySecretFileBytes(canonicalPath)
	if err != nil {
		return st, "", ""
	}
	defer clear(raw)
	trimmed := strings.TrimRight(string(raw), "\r\n")
	if strings.TrimSpace(trimmed) == "" {
		return legacyStatusEmpty, "", ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	fullHex := hex.EncodeToString(sum[:])
	return legacyStatusReady, "sha256:" + fullHex[:8], fullHex
}

func readLegacySecretFileBytes(canonicalPath string) (raw []byte, status string, err error) {
	info, err := os.Lstat(canonicalPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, legacyStatusMissing, err
		}
		return nil, legacyStatusUnreadable, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, legacyStatusSymlink, errors.New("legacy secret file is a symlink")
	}
	if !info.Mode().IsRegular() {
		return nil, legacyStatusUnreadable, errors.New("legacy secret file is not a regular file")
	}
	if info.Size() > maxLegacySecretFileBytes {
		return nil, legacyStatusTooLarge, errors.New("legacy secret file exceeds 64 KiB limit")
	}
	root, err := os.OpenRoot(filepath.Dir(canonicalPath))
	if err != nil {
		return nil, legacyStatusUnreadable, err
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(filepath.Base(canonicalPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, legacyStatusMissing, err
		}
		return nil, legacyStatusUnreadable, err
	}
	defer func() { _ = f.Close() }()
	fInfo, err := f.Stat()
	if err != nil {
		return nil, legacyStatusUnreadable, err
	}
	if !fInfo.Mode().IsRegular() {
		return nil, legacyStatusUnreadable, errors.New("legacy secret file is not a regular file")
	}
	if fInfo.Size() > maxLegacySecretFileBytes {
		return nil, legacyStatusTooLarge, errors.New("legacy secret file exceeds 64 KiB limit")
	}
	raw, err = io.ReadAll(io.LimitReader(f, maxLegacySecretFileBytes+1))
	if err != nil {
		return nil, legacyStatusUnreadable, err
	}
	if len(raw) > maxLegacySecretFileBytes {
		clear(raw)
		return nil, legacyStatusTooLarge, errors.New("legacy secret file exceeds 64 KiB limit")
	}
	return raw, legacyStatusReady, nil
}

func inferLegacyTestTarget(cfg *Config, configPaths []string) (kind, provider string) {
	if cfg == nil {
		return "", ""
	}
	for _, p := range configPaths {
		switch {
		case strings.HasPrefix(p, "models.providers."):
			parts := strings.Split(p, ".")
			if len(parts) >= 3 {
				return "model", parts[2]
			}
		case strings.HasPrefix(p, "models.definitions."):
			parts := strings.Split(p, ".")
			if len(parts) >= 3 {
				if def, ok := cfg.Models.Definitions[parts[2]]; ok {
					if strings.TrimSpace(def.Provider) != "" {
						return "model", def.Provider
					}
					return "model", parts[2]
				}
			}
		case strings.HasPrefix(p, "channels.discord.accounts"):
			return "channel", "discord"
		case strings.HasPrefix(p, "channels.telegram.accounts"):
			return "channel", "telegram"
		}
	}
	return "", ""
}

func CanonicalSecretMigratePayload(baseRevision int64, items []appchannel.SecretMigrateItemRequest) map[string]any {
	sorted := slices.Clone(items)
	slices.SortFunc(sorted, func(a, b appchannel.SecretMigrateItemRequest) int {
		if c := strings.Compare(a.SourceID, b.SourceID); c != 0 {
			return c
		}
		return strings.Compare(a.TargetVaultName, b.TargetVaultName)
	})
	encodedItems := make([]any, 0, len(sorted))
	for _, item := range sorted {
		scope := strings.TrimSpace(item.MeshScope)
		if scope == "" {
			scope = configcontrol.MeshScopeGlobal
		}
		encodedItems = append(encodedItems, map[string]any{
			"source_id":               strings.TrimSpace(item.SourceID),
			"target_vault_name":       strings.TrimSpace(item.TargetVaultName),
			"mesh_scope":              scope,
			"expected_content_sha256": strings.ToLower(strings.TrimSpace(item.ExpectedContentSHA256)),
		})
	}
	return map[string]any{
		"action":        "secret_migrate",
		"base_revision": baseRevision,
		"items":         encodedItems,
	}
}

func (s *ControlService) ListLegacySecrets(ctx context.Context) (*appchannel.LegacySecretsResponse, error) {
	s.mu.Lock()
	eff, _, err := s.currentEffectiveLocked(ctx)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}

	existing := map[string]bool{}
	if s.secrets != nil {
		metas, listErr := s.secrets.List(ctx)
		if listErr != nil {
			return nil, listErr
		}
		for i := range metas {
			existing[metas[i].Name] = true
		}
	}
	items := ScanLegacyFileSecrets(eff, existing)
	return &appchannel.LegacySecretsResponse{
		Count: len(items),
		Items: items,
	}, nil
}

type preparedMigrationItem struct {
	entry           legacyFileScanEntry
	targetVaultName string
	meshScope       string
	plaintext       string
	fingerprint     string
}

func (s *ControlService) MigrateLegacySecrets(
	ctx context.Context,
	dev *appdevice.Device,
	req *appchannel.SecretMigrateRequest,
) (*appchannel.SecretMigrateResponse, error) {
	if s.secrets == nil {
		return nil, fault.New(configcontrol.ErrorCodeUnavailable, "secret vault is unavailable")
	}
	if req == nil || len(req.Items) == 0 {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "at least one migration item is required")
	}
	if req.UnlockProof == nil {
		return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "biometric unlock_proof is required to migrate legacy file secrets")
	}

	payloadSHA, err := configcontrol.CanonicalSHA256(CanonicalSecretMigratePayload(req.BaseRevision, req.Items))
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if req.BaseRevision != active.ActiveRevision {
		s.mu.Unlock()
		return nil, fault.New(configcontrol.ErrorCodeRevisionConflict, fmt.Sprintf("base_revision %d does not match active revision %d", req.BaseRevision, active.ActiveRevision))
	}

	entries := scanLegacyFileSecretsInternal(eff, nil)
	bySourceID := make(map[string]legacyFileScanEntry, len(entries))
	for i := range entries {
		bySourceID[entries[i].item.SourceID] = entries[i]
	}

	seenSourceID := make(map[string]bool, len(req.Items))
	seenTargetName := make(map[string]bool, len(req.Items))
	prepared := make([]preparedMigrationItem, 0, len(req.Items))
	for _, item := range req.Items {
		sourceID := strings.TrimSpace(item.SourceID)
		targetName := strings.TrimSpace(item.TargetVaultName)
		scope := strings.TrimSpace(item.MeshScope)
		if scope == "" {
			scope = configcontrol.MeshScopeGlobal
		}
		expectedSHA := strings.ToLower(strings.TrimSpace(item.ExpectedContentSHA256))

		if sourceID == "" || seenSourceID[sourceID] {
			s.mu.Unlock()
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "duplicate or empty source_id in migration batch")
		}
		seenSourceID[sourceID] = true

		if !secret.ValidVaultName(targetName) {
			s.mu.Unlock()
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "invalid target_vault_name")
		}
		if seenTargetName[targetName] {
			s.mu.Unlock()
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "duplicate target_vault_name in migration batch")
		}
		seenTargetName[targetName] = true
		if scope != configcontrol.MeshScopeGlobal && scope != configcontrol.MeshScopeNodeLocal {
			s.mu.Unlock()
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "mesh_scope must be global or node_local")
		}
		if len(expectedSHA) != 64 {
			s.mu.Unlock()
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "expected_content_sha256 must be 64 hex characters")
		}
		if _, decErr := hex.DecodeString(expectedSHA); decErr != nil {
			s.mu.Unlock()
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "expected_content_sha256 must be valid hex")
		}

		entry, exists := bySourceID[sourceID]
		if !exists {
			s.mu.Unlock()
			return nil, fault.New(configcontrol.ErrorCodeLegacySecretNotFound, fmt.Sprintf("legacy secret %q is not configured", sourceID))
		}
		if entry.item.Locked {
			s.mu.Unlock()
			return nil, fault.New(configcontrol.ErrorCodeFieldLocked, fmt.Sprintf("legacy secret %q is locked by %s", sourceID, entry.item.SourceLayer))
		}

		raw, status, readErr := readLegacySecretFileBytes(entry.canonicalPath)
		if readErr != nil {
			s.mu.Unlock()
			switch status {
			case legacyStatusSymlink:
				return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "legacy secret file is a symlink and cannot be migrated")
			case legacyStatusTooLarge:
				return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "legacy secret file exceeds 64 KiB size limit")
			case legacyStatusMissing:
				return nil, fault.New(configcontrol.ErrorCodeLegacySecretChanged, "legacy secret file is missing")
			default:
				return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "legacy secret file cannot be read")
			}
		}
		trimmed := strings.TrimRight(string(raw), "\r\n")
		clear(raw)
		if strings.TrimSpace(trimmed) == "" {
			s.mu.Unlock()
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "legacy secret file is empty")
		}
		sum := sha256.Sum256([]byte(trimmed))
		actualSHA := hex.EncodeToString(sum[:])
		if subtle.ConstantTimeCompare([]byte(actualSHA), []byte(expectedSHA)) != 1 {
			s.mu.Unlock()
			return nil, fault.New(configcontrol.ErrorCodeLegacySecretChanged, "legacy secret file content changed since scan")
		}

		prepared = append(prepared, preparedMigrationItem{
			entry:           entry,
			targetVaultName: targetName,
			meshScope:       scope,
			plaintext:       trimmed,
			fingerprint:     "sha256:" + actualSHA[:8],
		})
	}

	patch, patchErr := buildLegacyMigrationPatch(eff.EffectiveMap, prepared)
	if patchErr != nil {
		s.mu.Unlock()
		return nil, patchErr
	}

	var domainOverrides map[string]any
	if s.domainOverrides != nil {
		domainOverrides = s.domainOverrides(ctx)
	}
	plan, err := ValidateAndClassifyPatch(eff, patch, domainOverrides)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if len(plan.Tier3Fields) > 0 {
		s.mu.Unlock()
		return nil, fault.New(configcontrol.ErrorCodeTier3Bootstrap, "cannot modify Tier 3 bootstrap fields: "+strings.Join(plan.Tier3Fields, ", "))
	}
	if len(plan.LockedFields) > 0 {
		s.mu.Unlock()
		return nil, fault.New(configcontrol.ErrorCodeFieldLocked, "cannot modify locked fields: "+strings.Join(plan.LockedFields, ", "))
	}
	if !plan.Valid {
		msgs := make([]string, 0, len(plan.Errors))
		for _, fe := range plan.Errors {
			msgs = append(msgs, fe.Path+": "+fe.Message)
		}
		s.mu.Unlock()
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, strings.Join(msgs, "; "))
	}

	if verifyErr := s.store.VerifyAndConsumeChallenge(ctx, dev, configcontrol.ActionSecretWrite, active.ActiveRevision, payloadSHA, req.UnlockProof); verifyErr != nil {
		s.mu.Unlock()
		return nil, verifyErr
	}

	actor := "owner"
	actorPrincipal := "owner"
	actorDevice := ""
	if dev != nil {
		if dev.PrincipalID != "" {
			actorPrincipal = dev.PrincipalID
		} else if dev.OwnerID != "" {
			actorPrincipal = dev.OwnerID
		}
		if dev.ID != "" {
			actor = "device:" + dev.ID
			actorDevice = dev.ID
		}
	}

	for i := range prepared {
		p := &prepared[i]
		meta, putErr := s.secrets.Put(ctx, p.targetVaultName, p.plaintext, p.meshScope, actor)
		if putErr != nil {
			s.mu.Unlock()
			return nil, putErr
		}
		p.fingerprint = meta.Fingerprint
		p.plaintext = ""
	}

	revisionMeshScope := configcontrol.MeshScopeGlobal
	for _, d := range plan.Diff {
		if FieldMetaForPath(d.Path).MeshScope == MeshScopeNodeLocal {
			revisionMeshScope = configcontrol.MeshScopeNodeLocal
			break
		}
	}
	for i := range prepared {
		if prepared[i].meshScope == configcontrol.MeshScopeNodeLocal {
			revisionMeshScope = configcontrol.MeshScopeNodeLocal
			break
		}
	}

	patchBytes, err := configcontrol.CanonicalJSON(patch)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	snapBytes, err := configcontrol.CanonicalJSON(plan.MergedOverlayMap)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}

	commitReq := configcontrol.CommitRequest{
		BaseRevision:      req.BaseRevision,
		MeshScope:         revisionMeshScope,
		PatchJSON:         string(patchBytes),
		SnapshotJSON:      string(snapBytes),
		TierApplied:       plan.TierRequired,
		RestartRequired:   plan.RestartRequired,
		RestartFields:     plan.RestartFields,
		BiometricVerified: true,
		Reason:            "migrate legacy file secrets to vault",
		ActorPrincipalID:  actorPrincipal,
		ActorDeviceID:     actorDevice,
	}

	committed, nextActive, err := s.store.CommitRevision(ctx, &commitReq)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}

	var reloaded []string
	if s.reload != nil && plan.ResultEffective != nil && !s.safeMode {
		reloaded, err = s.reload.Apply(ctx, eff.Config, plan.ResultEffective.Config)
		if err != nil {
			_ = s.store.RevertActive(ctx, &active)
			s.mu.Unlock()
			return nil, fmt.Errorf("hot reload after secret migration revision %d (reverted active revision): %w", committed.Revision, err)
		}
	}
	nextEff := plan.ResultEffective
	s.mu.Unlock()

	verifyConnectivity := true
	if req.VerifyConnectivity != nil {
		verifyConnectivity = *req.VerifyConnectivity
	}

	results := make([]appchannel.SecretMigrateItemResult, 0, len(prepared))
	for i := range prepared {
		p := &prepared[i]
		var conn *appchannel.SecretMigrateConnectivity
		if verifyConnectivity && p.entry.item.TestKind != "" {
			conn = s.probeMigratedSecretConnectivity(ctx, nextEff, p.entry.item.TestKind, p.entry.item.TestProvider, "vault://"+p.targetVaultName)
		}
		results = append(results, appchannel.SecretMigrateItemResult{
			SourceID:        p.entry.item.SourceID,
			TargetVaultName: p.targetVaultName,
			Fingerprint:     p.fingerprint,
			MeshScope:       p.meshScope,
			ConfigPaths:     p.entry.item.ConfigPaths,
			Connectivity:    conn,
			ShredGuidance: appchannel.SecretShredGuidance{
				DisplayPath:         p.entry.item.DisplayPath,
				LinuxCmd:            "shred -u -z -- " + shellSingleQuote(p.entry.item.DisplayPath),
				MacOSCmd:            "rm -P -- " + shellSingleQuote(p.entry.item.DisplayPath),
				CLICmd:              "aura secrets shred-legacy --apply",
				YAMLCleanupRequired: p.entry.inYAML,
			},
		})
	}

	return &appchannel.SecretMigrateResponse{
		Revision:           committed.Revision,
		ActiveRevision:     nextActive.ActiveRevision,
		GlobalRevision:     nextActive.GlobalRevision,
		NodeLocalRevision:  nextActive.NodeLocalRevision,
		ReloadedSubsystems: reloaded,
		Migrated:           results,
	}, nil
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func buildLegacyMigrationPatch(effectiveMap map[string]any, items []preparedMigrationItem) (map[string]any, error) {
	patch := map[string]any{}
	for i := range items {
		vaultURI := "vault://" + items[i].targetVaultName
		for _, configPath := range items[i].entry.item.ConfigPaths {
			if err := setPatchPathValue(patch, effectiveMap, configPath, vaultURI); err != nil {
				return nil, err
			}
		}
	}
	return patch, nil
}

func setPatchPathValue(patch, effectiveMap map[string]any, dotPath, value string) error {
	parts := strings.Split(dotPath, ".")
	return setPatchSegments(patch, effectiveMap, "", parts, value)
}

func setPatchSegments(patchObj, effObj map[string]any, scope string, parts []string, value string) error {
	if len(parts) == 0 {
		return nil
	}
	part := parts[0]
	rest := parts[1:]

	if openIdx := strings.IndexByte(part, '['); openIdx >= 0 {
		fieldName := part[:openIdx]
		closeIdx := strings.IndexByte(part[openIdx+1:], ']')
		if closeIdx < 0 {
			return fault.New(configcontrol.ErrorCodeInvalidArgument, "malformed indexed config path")
		}
		idx, err := strconv.Atoi(part[openIdx+1 : openIdx+1+closeIdx])
		if err != nil || idx < 0 {
			return fault.New(configcontrol.ErrorCodeInvalidArgument, "invalid array index in config path")
		}

		var arr []any
		if existing, ok := patchObj[fieldName].([]any); ok {
			arr = existing
		} else {
			rawEff, ok := effObj[fieldName].([]any)
			if !ok {
				return fault.New(configcontrol.ErrorCodeInvalidArgument, "missing array for config path "+fieldName)
			}
			cloned, ok := cloneAnyValue(rawEff).([]any)
			if !ok {
				return fault.New(configcontrol.ErrorCodeInvalidArgument, "invalid array clone for "+fieldName)
			}
			arr = cloned
			patchObj[fieldName] = arr
		}
		if idx >= len(arr) {
			return fault.New(configcontrol.ErrorCodeInvalidArgument, "config path array index out of bounds")
		}
		if len(rest) == 0 {
			arr[idx] = value
			return nil
		}
		elemPatch, ok := arr[idx].(map[string]any)
		if !ok {
			return fault.New(configcontrol.ErrorCodeInvalidArgument, "expected object inside array "+fieldName)
		}
		var elemEff map[string]any
		if rawEff, ok := effObj[fieldName].([]any); ok && idx < len(rawEff) {
			elemEff, _ = rawEff[idx].(map[string]any)
		}
		childScope := joinPath(scope, fieldName)
		return setPatchSegments(elemPatch, elemEff, childScope, rest, value)
	}

	if len(rest) == 0 {
		patchObj[part] = value
		return nil
	}
	childScope := joinPath(scope, part)
	childPatch, ok := patchObj[part].(map[string]any)
	if !ok {
		if info, known := configIndex[childScope]; known && info.typ.Kind() == reflect.Map {
			if rawEff, exists := effObj[part].(map[string]any); exists {
				childPatch = cloneAnyMap(rawEff)
			}
		}
		if childPatch == nil {
			childPatch = map[string]any{}
		}
		patchObj[part] = childPatch
	}
	var childEff map[string]any
	if effObj != nil {
		childEff, _ = effObj[part].(map[string]any)
	}
	return setPatchSegments(childPatch, childEff, childScope, rest, value)
}

func (s *ControlService) probeMigratedSecretConnectivity(
	ctx context.Context,
	eff *EffectiveConfig,
	testKind string,
	testProvider string,
	vaultURI string,
) *appchannel.SecretMigrateConnectivity {
	probeCtx, cancel := context.WithTimeout(ctx, testConnectionTimeout)
	defer cancel()

	switch testKind {
	case "model":
		target, err := resolveDiscoveryTarget(eff, &appchannel.DiscoverModelsRequest{
			Provider:      testProvider,
			CredentialRef: vaultURI,
		})
		if err != nil {
			return &appchannel.SecretMigrateConnectivity{
				Tested:  true,
				OK:      false,
				Message: sanitizeDiscoveryError(err.Error(), "", "", s.vault),
			}
		}
		cred, err := s.resolveDiscoveryCredential(probeCtx, vaultURI)
		if err != nil {
			return &appchannel.SecretMigrateConnectivity{
				Tested:  true,
				OK:      false,
				Message: sanitizeDiscoveryError(err.Error(), "", "", s.vault),
			}
		}
		res, err := s.executeModelDiscovery(probeCtx, &target, cred, "", false)
		if err != nil {
			return &appchannel.SecretMigrateConnectivity{
				Tested:  true,
				OK:      false,
				Message: sanitizeDiscoveryError(err.Error(), "", cred, s.vault),
			}
		}
		msg := res.Error
		if res.OK && msg == "" {
			msg = "OK"
		}
		return &appchannel.SecretMigrateConnectivity{
			Tested:    true,
			OK:        res.OK,
			Status:    res.Status,
			LatencyMS: res.LatencyMS,
			Message:   sanitizeDiscoveryError(msg, "", cred, s.vault),
		}
	case "channel":
		cred, err := s.resolveDiscoveryCredential(probeCtx, vaultURI)
		if err != nil {
			return &appchannel.SecretMigrateConnectivity{
				Tested:  true,
				OK:      false,
				Message: sanitizeDiscoveryError(err.Error(), "", "", s.vault),
			}
		}
		res, err := s.probeChannelConnectivity(probeCtx, testProvider, cred)
		if err != nil {
			return &appchannel.SecretMigrateConnectivity{
				Tested:  true,
				OK:      false,
				Message: sanitizeDiscoveryError(err.Error(), "", cred, s.vault),
			}
		}
		return &appchannel.SecretMigrateConnectivity{
			Tested:    true,
			OK:        res.OK,
			Status:    res.Status,
			LatencyMS: res.LatencyMS,
			Message:   sanitizeDiscoveryError(res.Message, "", cred, s.vault),
		}
	default:
		return nil
	}
}
