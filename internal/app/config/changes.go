package config

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	changeUnitKindScalar     = "scalar"
	changeUnitKindSet        = "set"
	changeUnitKindKeyedArray = "keyed_array"
)

var keyedArrayKeyFields = map[string]string{
	"agents.definitions":         "id",
	"webhook.keys":               "id",
	"channels.telegram.accounts": "name",
	"channels.discord.accounts":  "name",
	"channels.email.accounts":    "name",
	"mcp.servers":                "name",
}

var setDiffArrayPaths = map[string]bool{
	"capabilities.enabled": true,
}

type changeUnit struct {
	Key           string
	Kind          string
	BasePath      string
	KeyField      string
	ElemKey       string
	BeforePresent bool
	BeforeValue   any
	AfterPresent  bool
	AfterValue    any
	ArrayExisted  bool
}

func diffSnapshots(before, after map[string]any, baseEffectiveCaps []string) []changeUnit {
	var units []changeUnit
	diffSnapshotMaps(before, after, "", baseEffectiveCaps, &units)
	slices.SortFunc(units, func(a, b changeUnit) int {
		return strings.Compare(a.Key, b.Key)
	})
	return units
}

func diffSnapshotMaps(before, after map[string]any, prefix string, baseEffectiveCaps []string, out *[]changeUnit) {
	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	for _, k := range sortedKeys(keys) {
		next := k
		if prefix != "" {
			next = prefix + "." + k
		}
		bVal, bOk := before[k]
		aVal, aOk := after[k]
		if !bOk && !aOk {
			continue
		}
		if bOk && aOk && reflect.DeepEqual(bVal, aVal) {
			continue
		}

		if setDiffArrayPaths[next] {
			if diffSetArrayUnit(next, bOk, bVal, aOk, aVal, baseEffectiveCaps, out) {
				continue
			}
		}
		if keyField, ok := keyedArrayKeyFields[next]; ok {
			if diffKeyedArrayUnit(next, keyField, bOk, bVal, aOk, aVal, out) {
				continue
			}
		}

		bMap, bIsMap := bVal.(map[string]any)
		aMap, aIsMap := aVal.(map[string]any)
		if (bIsMap && aIsMap) || (bIsMap && !aOk) || (!bOk && aIsMap) {
			if !bIsMap {
				bMap = map[string]any{}
			}
			if !aIsMap {
				aMap = map[string]any{}
			}
			if len(bMap) == 0 && len(aMap) == 0 {
				*out = append(*out, changeUnit{
					Key:           next,
					Kind:          changeUnitKindScalar,
					BasePath:      next,
					BeforePresent: bOk,
					BeforeValue:   cloneAnyValue(bVal),
					AfterPresent:  aOk,
					AfterValue:    cloneAnyValue(aVal),
				})
				continue
			}
			diffSnapshotMaps(bMap, aMap, next, baseEffectiveCaps, out)
			continue
		}

		*out = append(*out, changeUnit{
			Key:           next,
			Kind:          changeUnitKindScalar,
			BasePath:      next,
			BeforePresent: bOk,
			BeforeValue:   cloneAnyValue(bVal),
			AfterPresent:  aOk,
			AfterValue:    cloneAnyValue(aVal),
		})
	}
}

func toStringSliceValue(v any) ([]string, bool) {
	if v == nil {
		return nil, true
	}
	switch s := v.(type) {
	case []string:
		return slices.Clone(s), true
	case []any:
		out := make([]string, 0, len(s))
		for _, item := range s {
			str, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, str)
		}
		return out, true
	default:
		return nil, false
	}
}

func diffSetArrayUnit(path string, bOk bool, bVal any, aOk bool, aVal any, baseEffectiveCaps []string, out *[]changeUnit) bool {
	var bSlice, aSlice []string
	var ok bool
	if bOk {
		bSlice, ok = toStringSliceValue(bVal)
		if !ok {
			return false
		}
	} else if path == "capabilities.enabled" && len(baseEffectiveCaps) > 0 {
		bSlice = slices.Clone(baseEffectiveCaps)
	}
	if aOk {
		aSlice, ok = toStringSliceValue(aVal)
		if !ok {
			return false
		}
	} else if path == "capabilities.enabled" && len(baseEffectiveCaps) > 0 {
		aSlice = slices.Clone(baseEffectiveCaps)
	}

	bSet := make(map[string]bool, len(bSlice))
	for _, s := range bSlice {
		bSet[s] = true
	}
	aSet := make(map[string]bool, len(aSlice))
	for _, s := range aSlice {
		aSet[s] = true
	}

	all := map[string]bool{}
	for s := range bSet {
		all[s] = true
	}
	for s := range aSet {
		all[s] = true
	}
	for _, elem := range sortedKeys(all) {
		inB := bSet[elem]
		inA := aSet[elem]
		if inB == inA {
			continue
		}
		*out = append(*out, changeUnit{
			Key:           path + "{" + elem + "}",
			Kind:          changeUnitKindSet,
			BasePath:      path,
			ElemKey:       elem,
			BeforePresent: inB,
			BeforeValue:   elem,
			AfterPresent:  inA,
			AfterValue:    elem,
			ArrayExisted:  bOk,
		})
	}
	return true
}

func indexKeyedArray(v any, keyField string) (map[string]map[string]any, bool) {
	if v == nil {
		return map[string]map[string]any{}, true
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	indexed := make(map[string]map[string]any, len(arr))
	for _, item := range arr {
		obj, isObj := item.(map[string]any)
		if !isObj {
			return nil, false
		}
		rawKey, hasKey := obj[keyField]
		keyStr, isStr := rawKey.(string)
		keyStr = strings.TrimSpace(keyStr)
		if !hasKey || !isStr || keyStr == "" {
			return nil, false
		}
		if _, dup := indexed[keyStr]; dup {
			return nil, false
		}
		indexed[keyStr] = cloneAnyMap(obj)
	}
	return indexed, true
}

func diffKeyedArrayUnit(path, keyField string, bOk bool, bVal any, aOk bool, aVal any, out *[]changeUnit) bool {
	bIdx := map[string]map[string]any{}
	if bOk {
		var ok bool
		bIdx, ok = indexKeyedArray(bVal, keyField)
		if !ok {
			return false
		}
	}
	aIdx := map[string]map[string]any{}
	if aOk {
		var ok bool
		aIdx, ok = indexKeyedArray(aVal, keyField)
		if !ok {
			return false
		}
	}
	all := map[string]bool{}
	for k := range bIdx {
		all[k] = true
	}
	for k := range aIdx {
		all[k] = true
	}
	for _, elemKey := range sortedKeys(all) {
		bItem, inB := bIdx[elemKey]
		aItem, inA := aIdx[elemKey]
		if inB && inA && reflect.DeepEqual(bItem, aItem) {
			continue
		}
		*out = append(*out, changeUnit{
			Key:           fmt.Sprintf("%s[%s=%s]", path, keyField, elemKey),
			Kind:          changeUnitKindKeyedArray,
			BasePath:      path,
			KeyField:      keyField,
			ElemKey:       elemKey,
			BeforePresent: inB,
			BeforeValue:   cloneAnyMap(bItem),
			AfterPresent:  inA,
			AfterValue:    cloneAnyMap(aItem),
			ArrayExisted:  bOk,
		})
	}
	return true
}

func changeUnitsConflict(a, b *changeUnit) bool {
	if a.Key == b.Key {
		return true
	}
	if a.BasePath == b.BasePath {
		if a.Kind == b.Kind && (a.Kind == changeUnitKindSet || a.Kind == changeUnitKindKeyedArray) {
			return a.ElemKey == b.ElemKey
		}
		return true
	}
	return pathsOverlap(a.BasePath, b.BasePath)
}

func applyChangeUnitsToOverlay(current map[string]any, units []changeUnit, invert bool, baseEffectiveCaps []string) map[string]any {
	target := cloneAnyMap(current)
	if target == nil {
		target = map[string]any{}
	}
	for i := range units {
		u := &units[i]
		desiredPresent := u.AfterPresent
		desiredVal := u.AfterValue
		if invert {
			desiredPresent = u.BeforePresent
			desiredVal = u.BeforeValue
		}
		switch u.Kind {
		case changeUnitKindScalar:
			if desiredPresent {
				setNestedMapPath(target, u.BasePath, cloneAnyValue(desiredVal))
			} else {
				deleteNestedMapPath(target, u.BasePath)
			}
		case changeUnitKindSet:
			applySetUnitToOverlay(target, u, desiredPresent, baseEffectiveCaps)
		case changeUnitKindKeyedArray:
			applyKeyedArrayUnitToOverlay(target, u, desiredPresent, desiredVal, invert)
		}
	}
	return target
}

func applySetUnitToOverlay(target map[string]any, u *changeUnit, desiredPresent bool, baseEffectiveCaps []string) {
	existing, exists := getNestedMapPath(target, u.BasePath)
	var cur []string
	if exists {
		if parsed, ok := toStringSliceValue(existing); ok {
			cur = parsed
		}
	} else if u.BasePath == "capabilities.enabled" && len(baseEffectiveCaps) > 0 {
		cur = slices.Clone(baseEffectiveCaps)
	}

	idx := slices.Index(cur, u.ElemKey)
	if desiredPresent {
		if idx < 0 {
			cur = append(cur, u.ElemKey)
		}
	} else if idx >= 0 {
		cur = slices.Delete(cur, idx, idx+1)
	}
	slices.Sort(cur)
	raw := make([]any, len(cur))
	for i, s := range cur {
		raw[i] = s
	}
	setNestedMapPath(target, u.BasePath, raw)
}

func applyKeyedArrayUnitToOverlay(target map[string]any, u *changeUnit, desiredPresent bool, desiredVal any, invert bool) {
	existing, exists := getNestedMapPath(target, u.BasePath)
	var arr []any
	if exists {
		if sliceVal, ok := existing.([]any); ok {
			arr = make([]any, 0, len(sliceVal))
			for _, item := range sliceVal {
				arr = append(arr, cloneAnyValue(item))
			}
		}
	}

	matchIdx := -1
	for i, item := range arr {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if keyStr, ok := obj[u.KeyField].(string); ok && strings.TrimSpace(keyStr) == u.ElemKey {
			matchIdx = i
			break
		}
	}

	if desiredPresent {
		val := cloneAnyValue(desiredVal)
		if matchIdx >= 0 {
			arr[matchIdx] = val
		} else {
			arr = append(arr, val)
		}
		setNestedMapPath(target, u.BasePath, arr)
		return
	}

	if matchIdx >= 0 {
		arr = slices.Delete(arr, matchIdx, matchIdx+1)
	}
	if len(arr) == 0 && invert && !u.ArrayExisted {
		deleteNestedMapPath(target, u.BasePath)
		return
	}
	setNestedMapPath(target, u.BasePath, arr)
}

func getNestedMapPath(root map[string]any, dotPath string) (any, bool) {
	if root == nil || dotPath == "" {
		return nil, false
	}
	parts := strings.Split(dotPath, ".")
	var cur any = root
	for _, part := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := m[part]
		if !exists {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func setNestedMapPath(root map[string]any, dotPath string, val any) {
	parts := strings.Split(dotPath, ".")
	cur := root
	for i := range len(parts) - 1 {
		part := parts[i]
		next, ok := cur[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[part] = next
		}
		cur = next
	}
	cur[parts[len(parts)-1]] = val
}

func deleteNestedMapPath(root map[string]any, dotPath string) {
	parts := strings.Split(dotPath, ".")
	deleteNestedParts(root, parts)
}

func deleteNestedParts(cur map[string]any, parts []string) bool {
	if cur == nil || len(parts) == 0 {
		return false
	}
	head := parts[0]
	if len(parts) == 1 {
		delete(cur, head)
		return len(cur) == 0
	}
	child, ok := cur[head].(map[string]any)
	if !ok {
		return false
	}
	if deleteNestedParts(child, parts[1:]) {
		delete(cur, head)
	}
	return len(cur) == 0
}

func isSensitiveConflictField(dotPath string, vault secret.Screen, vals ...any) bool {
	meta := FieldMetaForPath(dotPath)
	if meta.Biometric == BiometricSensitive {
		return true
	}
	lower := strings.ToLower(dotPath)
	for _, marker := range []string{
		"_ref", "_key", "_secret", "_token", "_password",
		".password", ".token", ".secret", ".api_key", ".private_key", ".credential",
		"dsn", "headers", "environment",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	if isSchemaSecretRefPath(dotPath) {
		return true
	}
	for _, v := range vals {
		if valueContainsSensitive(v, vault) {
			return true
		}
	}
	return false
}

func isSchemaSecretRefPath(dotPath string) bool {
	p := normalizeMetaPath(dotPath)
	if strings.HasSuffix(p, "_ref") {
		return true
	}
	table := loadEnrichedSchemaEntries()
	if e, ok := table[p]; ok && e.Widget == "secret_ref" {
		return true
	}
	return false
}

func valueContainsSensitive(v any, vault secret.Screen) bool {
	switch val := v.(type) {
	case string:
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			return false
		}
		if strings.HasPrefix(trimmed, "vault://") || strings.HasPrefix(trimmed, "file://") || strings.HasPrefix(trimmed, "env://") {
			return true
		}
		if _, matched := secret.MatchSensitive(trimmed, vault); matched {
			return true
		}
		return false
	case map[string]any:
		for k, sub := range val {
			lk := strings.ToLower(k)
			if strings.Contains(lk, "secret") || strings.Contains(lk, "token") || strings.Contains(lk, "password") || strings.Contains(lk, "key") || strings.HasSuffix(lk, "_ref") {
				if sub != nil && sub != "" {
					return true
				}
			}
			if valueContainsSensitive(sub, vault) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range val {
			if valueContainsSensitive(item, vault) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func isIrreversibleRevision(rev *configcontrol.Revision) (irreversible bool, reason string) {
	if rev == nil {
		return true, "Revision not found."
	}
	revReason := strings.ToLower(strings.TrimSpace(rev.Reason))
	switch {
	case revReason == "first setup finish", revReason == "setup_finish", strings.HasPrefix(revReason, "setup_finish:"):
		return true, "Initial setup cannot be undone as a single change."
	case revReason == "migrate legacy file secrets to vault", revReason == "vault_migrate", strings.HasPrefix(revReason, "vault_migrate:"):
		return true, "Migrated saved keys cannot be moved back automatically."
	case revReason == "secret_delete", strings.HasPrefix(revReason, "secret_delete:"):
		return true, "Deleted saved keys cannot be restored."
	default:
		return false, ""
	}
}

func collectVaultRefsInValue(v any, out map[string]bool) {
	switch val := v.(type) {
	case string:
		if parsed, err := secret.ParseRef(strings.TrimSpace(val)); err == nil {
			if name, isVault := parsed.VaultName(); isVault && name != "" {
				out[name] = true
			}
		}
	case map[string]any:
		for _, sub := range val {
			collectVaultRefsInValue(sub, out)
		}
	case []any:
		for _, item := range val {
			collectVaultRefsInValue(item, out)
		}
	}
}

func missingVaultRefsForUndo(units []changeUnit, existingVaultNames map[string]bool) []string {
	if existingVaultNames == nil {
		return nil
	}
	refs := map[string]bool{}
	for i := range units {
		if units[i].BeforePresent {
			collectVaultRefsInValue(units[i].BeforeValue, refs)
		}
	}
	var missing []string
	for name := range refs {
		if !existingVaultNames[name] {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	return missing
}

func formatRevisionSummaryAndDetails(rev *configcontrol.Revision, units []changeUnit, vault secret.Screen) (summary string, details []string) {
	if len(units) == 0 {
		if rev != nil && strings.TrimSpace(rev.Reason) != "" {
			return strings.TrimSpace(rev.Reason), nil
		}
		return "No settings changed", nil
	}
	details = make([]string, 0, len(units))
	for i := range units {
		details = append(details, formatChangeUnitSentence(&units[i], vault))
	}
	switch len(details) {
	case 1:
		summary = details[0]
	case 2:
		summary = details[0] + "; " + details[1]
	default:
		summary = fmt.Sprintf("%s; %s, and %d more", details[0], details[1], len(details)-2)
	}
	return summary, details
}

func formatChangeUnitSentence(u *changeUnit, vault secret.Screen) string {
	label := RowTitleForPath(u.BasePath)
	if label == "" {
		label = u.BasePath
	}
	switch u.Kind {
	case changeUnitKindSet:
		if u.AfterPresent && !u.BeforePresent {
			return fmt.Sprintf("%s: turned on %s", label, u.ElemKey)
		}
		return fmt.Sprintf("%s: turned off %s", label, u.ElemKey)
	case changeUnitKindKeyedArray:
		switch {
		case !u.BeforePresent && u.AfterPresent:
			return fmt.Sprintf("%s: added %s", label, u.ElemKey)
		case u.BeforePresent && !u.AfterPresent:
			return fmt.Sprintf("%s: removed %s", label, u.ElemKey)
		default:
			return fmt.Sprintf("%s: updated %s", label, u.ElemKey)
		}
	default:
		if isSensitiveConflictField(u.BasePath, vault, u.BeforeValue, u.AfterValue) {
			return label + " updated"
		}
		if !u.BeforePresent && u.AfterPresent {
			return fmt.Sprintf("%s set to %s", label, formatPlainValue(u.BasePath, u.AfterValue))
		}
		if u.BeforePresent && !u.AfterPresent {
			return label + " reset to default"
		}
		return fmt.Sprintf("%s from %s to %s", label, formatPlainValue(u.BasePath, u.BeforeValue), formatPlainValue(u.BasePath, u.AfterValue))
	}
}

func formatPlainValue(dotPath string, v any) string {
	if v == nil {
		return "default"
	}
	if strings.HasSuffix(dotPath, "_micros") {
		if micros, ok := asInt64(v); ok {
			if micros == 0 {
				return "no limit"
			}
			dollars := float64(micros) / 1_000_000.0
			if micros%1_000_000 == 0 {
				return fmt.Sprintf("$%d", micros/1_000_000)
			}
			return fmt.Sprintf("$%.2f", dollars)
		}
	}
	switch val := v.(type) {
	case bool:
		if val {
			return "on"
		}
		return "off"
	case string:
		if val == "" {
			return "empty"
		}
		if len(val) > 48 {
			return val[:48] + "..."
		}
		return val
	case int64:
		return strconv.FormatInt(val, 10)
	case float64:
		if math.Trunc(val) == val {
			return strconv.FormatInt(int64(val), 10)
		}
		return strconv.FormatFloat(val, 'f', -1, 64)
	default:
		return fmt.Sprint(val)
	}
}

func asInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) && math.Trunc(n) == n {
			return int64(n), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func currentValueForChangeUnit(effectiveMap map[string]any, u *changeUnit) any {
	if u == nil {
		return nil
	}
	raw, exists := getNestedMapPath(effectiveMap, u.BasePath)
	switch u.Kind {
	case changeUnitKindSet:
		if !exists {
			return false
		}
		items, ok := toStringSliceValue(raw)
		if !ok {
			return false
		}
		return slices.Contains(items, u.ElemKey)
	case changeUnitKindKeyedArray:
		if !exists {
			return nil
		}
		indexed, ok := indexKeyedArray(raw, u.KeyField)
		if !ok {
			return nil
		}
		elem, found := indexed[u.ElemKey]
		if !found {
			return nil
		}
		return cloneAnyMap(elem)
	default:
		return raw
	}
}

func hasNewBiometricEscalation(basePlan, latestPlan *PatchPlan) bool {
	if latestPlan == nil || basePlan == nil {
		return true
	}
	if latestPlan.TierRequired > basePlan.TierRequired {
		return true
	}
	if latestPlan.BiometricRequired && !basePlan.BiometricRequired {
		return true
	}
	if latestPlan.BiometricRequired {
		baseReasons := make(map[string]bool, len(basePlan.BiometricReasons))
		for _, r := range basePlan.BiometricReasons {
			baseReasons[r] = true
		}
		for _, r := range latestPlan.BiometricReasons {
			if !baseReasons[r] {
				return true
			}
		}
	}
	return false
}
