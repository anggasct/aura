package constitution

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

const DefaultLooseningTimelock = 24 * time.Hour

type DiffKind string

const (
	DiffNone       DiffKind = "none"
	DiffTightening DiffKind = "tightening"
	DiffLoosening  DiffKind = "loosening"
	DiffMixed      DiffKind = "mixed"
)

type DiffClassification struct {
	Kind            DiffKind           `json:"kind"`
	TightenedFields []string           `json:"tightened_fields,omitempty"`
	LoosenedFields  []string           `json:"loosened_fields,omitempty"`
	TightenedDoc    *OwnerConstitution `json:"tightened_doc,omitempty"`
	LoosenedDoc     *OwnerConstitution `json:"loosened_doc,omitempty"`
	Summary         string             `json:"summary"`
}

func cloneConstitution(doc *OwnerConstitution) OwnerConstitution {
	if doc == nil {
		return OwnerConstitution{FormatVersion: DocumentFormatVersion}
	}
	out := *doc
	if out.FormatVersion == "" {
		out.FormatVersion = DocumentFormatVersion
	}
	out.ForbiddenDomains = slices.Clone(doc.ForbiddenDomains)
	out.ForbiddenRecipients = slices.Clone(doc.ForbiddenRecipients)
	out.QuietWindows = slices.Clone(doc.QuietWindows)
	if len(doc.Circles) > 0 {
		out.Circles = make([]CircleRule, len(doc.Circles))
		for i := range doc.Circles {
			out.Circles[i] = CircleRule{
				Circle:  doc.Circles[i].Circle,
				Members: slices.Clone(doc.Circles[i].Members),
			}
		}
	}
	return out
}

func normalizeStringSet(items []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(items))
	for _, s := range items {
		norm := strings.ToLower(strings.TrimSpace(s))
		if norm == "" {
			continue
		}
		if _, ok := seen[norm]; !ok {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}
	slices.Sort(out)
	return out
}

func quietWindowKey(w QuietWindow) string {
	tz := strings.TrimSpace(w.Timezone)
	if tz == "" {
		tz = "UTC"
	}
	return strings.TrimSpace(w.StartHHMM) + "|" + strings.TrimSpace(w.EndHHMM) + "|" + tz
}

func compareCap(oldVal, newVal int64) (tightened, loosened bool) {
	if oldVal == newVal {
		return false, false
	}
	if oldVal == 0 && newVal > 0 {
		return true, false
	}
	if oldVal > 0 && newVal == 0 {
		return false, true
	}
	if newVal < oldVal {
		return true, false
	}
	return false, true
}

func ClassifyConstitutionDiff(current, proposed *OwnerConstitution) DiffClassification {
	if proposed == nil {
		return DiffClassification{Kind: DiffNone, Summary: "No changes"}
	}
	if current == nil {
		propCopy := cloneConstitution(proposed)
		return DiffClassification{
			Kind:            DiffTightening,
			TightenedFields: []string{"initial_constitution"},
			TightenedDoc:    &propCopy,
			Summary:         "Set initial hard limits",
		}
	}

	tightenedDoc := cloneConstitution(current)
	loosenedDoc := cloneConstitution(proposed)
	var tightened []string
	var loosened []string

	oldCur := current.SpendLimits.EffectiveCurrency()
	newCur := proposed.SpendLimits.EffectiveCurrency()
	currencyChanged := current.SpendLimits.HasAnyLimit() && newCur != "" && oldCur != "" && oldCur != newCur
	if currencyChanged {
		loosened = append(loosened, "spend_limits.currency")
	} else if newCur != "" && tightenedDoc.SpendLimits.Currency == "" {
		tightenedDoc.SpendLimits.Currency = newCur
	}

	oldTx := current.SpendLimits.EffectiveMaxTxMinor()
	newTx := proposed.SpendLimits.EffectiveMaxTxMinor()
	if t, l := compareCap(oldTx, newTx); t && !currencyChanged {
		tightened = append(tightened, "spend_limits.max_tx")
		tightenedDoc.SpendLimits.MaxTxMinor = newTx
		tightenedDoc.SpendLimits.MaxTxUSD = 0
		if newCur != "" {
			tightenedDoc.SpendLimits.Currency = newCur
		}
	} else if l {
		loosened = append(loosened, "spend_limits.max_tx")
	}

	oldDaily := current.SpendLimits.EffectiveMaxDailyMinor()
	newDaily := proposed.SpendLimits.EffectiveMaxDailyMinor()
	if t, l := compareCap(oldDaily, newDaily); t && !currencyChanged {
		tightened = append(tightened, "spend_limits.max_daily")
		tightenedDoc.SpendLimits.MaxDailyMinor = newDaily
		tightenedDoc.SpendLimits.MaxDailySpendUSD = 0
		if newCur != "" {
			tightenedDoc.SpendLimits.Currency = newCur
		}
	} else if l {
		loosened = append(loosened, "spend_limits.max_daily")
	}

	oldMonthly := current.SpendLimits.EffectiveMaxMonthlyMinor()
	newMonthly := proposed.SpendLimits.EffectiveMaxMonthlyMinor()
	if t, l := compareCap(oldMonthly, newMonthly); t && !currencyChanged {
		tightened = append(tightened, "spend_limits.max_monthly")
		tightenedDoc.SpendLimits.MaxMonthlyMinor = newMonthly
		if newCur != "" {
			tightenedDoc.SpendLimits.Currency = newCur
		}
	} else if l {
		loosened = append(loosened, "spend_limits.max_monthly")
	}

	oldDomains := normalizeStringSet(current.ForbiddenDomains)
	newDomains := normalizeStringSet(proposed.ForbiddenDomains)
	addedDomains := setDifference(newDomains, oldDomains)
	removedDomains := setDifference(oldDomains, newDomains)
	if len(addedDomains) > 0 {
		tightened = append(tightened, "forbidden_domains.add")
		tightenedDoc.ForbiddenDomains = mergeStringSets(oldDomains, addedDomains)
	}
	if len(removedDomains) > 0 {
		loosened = append(loosened, "forbidden_domains.remove")
	}

	oldRecips := normalizeStringSet(current.ForbiddenRecipients)
	newRecips := normalizeStringSet(proposed.ForbiddenRecipients)
	addedRecips := setDifference(newRecips, oldRecips)
	removedRecips := setDifference(oldRecips, newRecips)
	if len(addedRecips) > 0 {
		tightened = append(tightened, "forbidden_recipients.add")
		tightenedDoc.ForbiddenRecipients = mergeStringSets(oldRecips, addedRecips)
	}
	if len(removedRecips) > 0 {
		loosened = append(loosened, "forbidden_recipients.remove")
	}

	if !current.NeverCrossCircle && proposed.NeverCrossCircle {
		tightened = append(tightened, "never_cross_circle")
		tightenedDoc.NeverCrossCircle = true
	} else if current.NeverCrossCircle && !proposed.NeverCrossCircle {
		loosened = append(loosened, "never_cross_circle")
	}

	oldWinKeys := map[string]QuietWindow{}
	for _, w := range current.QuietWindows {
		oldWinKeys[quietWindowKey(w)] = w
	}
	newWinKeys := map[string]QuietWindow{}
	for _, w := range proposed.QuietWindows {
		newWinKeys[quietWindowKey(w)] = w
	}
	var addedWins []QuietWindow
	for k, w := range newWinKeys {
		if _, ok := oldWinKeys[k]; !ok {
			addedWins = append(addedWins, w)
		}
	}
	removedWinCount := 0
	for k := range oldWinKeys {
		if _, ok := newWinKeys[k]; !ok {
			removedWinCount++
		}
	}
	if len(addedWins) > 0 {
		tightened = append(tightened, "quiet_windows.add")
		tightenedDoc.QuietWindows = append(slices.Clone(current.QuietWindows), addedWins...)
	}
	if removedWinCount > 0 {
		loosened = append(loosened, "quiet_windows.remove")
	}

	oldL1 := current.TrustThresholds.L1MinCleanRuns
	if oldL1 <= 0 {
		oldL1 = defaultL1CleanRuns
	}
	newL1 := proposed.TrustThresholds.L1MinCleanRuns
	if newL1 <= 0 {
		newL1 = defaultL1CleanRuns
	}
	if newL1 > oldL1 {
		tightened = append(tightened, "trust_thresholds.l1_min_clean_runs")
		tightenedDoc.TrustThresholds.L1MinCleanRuns = newL1
	} else if newL1 < oldL1 {
		loosened = append(loosened, "trust_thresholds.l1_min_clean_runs")
	}

	oldL2 := current.TrustThresholds.L2MinCleanRuns
	if oldL2 <= 0 {
		oldL2 = defaultL2CleanRuns
	}
	newL2 := proposed.TrustThresholds.L2MinCleanRuns
	if newL2 <= 0 {
		newL2 = defaultL2CleanRuns
	}
	if newL2 > oldL2 {
		tightened = append(tightened, "trust_thresholds.l2_min_clean_runs")
		tightenedDoc.TrustThresholds.L2MinCleanRuns = newL2
	} else if newL2 < oldL2 {
		loosened = append(loosened, "trust_thresholds.l2_min_clean_runs")
	}

	oldMembers := flattenCircleMembers(current.Circles)
	newMembers := flattenCircleMembers(proposed.Circles)
	addedMembers := setDifference(newMembers, oldMembers)
	removedMembers := setDifference(oldMembers, newMembers)
	if len(removedMembers) > 0 {
		tightened = append(tightened, "circles.remove_members")
		tightenedDoc.Circles = filterCircleMembers(current.Circles, removedMembers)
	}
	if len(addedMembers) > 0 {
		loosened = append(loosened, "circles.add_members")
	}

	notesChanged := strings.TrimSpace(current.Notes) != strings.TrimSpace(proposed.Notes)
	if notesChanged {
		tightenedDoc.Notes = proposed.Notes
	}

	switch {
	case len(tightened) > 0 && len(loosened) > 0:
		return DiffClassification{
			Kind:            DiffMixed,
			TightenedFields: tightened,
			LoosenedFields:  loosened,
			TightenedDoc:    &tightenedDoc,
			LoosenedDoc:     &loosenedDoc,
			Summary:         fmt.Sprintf("Mixed change (%d tightening, %d loosening)", len(tightened), len(loosened)),
		}
	case len(loosened) > 0:
		return DiffClassification{
			Kind:           DiffLoosening,
			LoosenedFields: loosened,
			LoosenedDoc:    &loosenedDoc,
			Summary:        summarizeFields("Relax limits", loosened),
		}
	case len(tightened) > 0 || notesChanged:
		propCopy := cloneConstitution(proposed)
		return DiffClassification{
			Kind:            DiffTightening,
			TightenedFields: tightened,
			TightenedDoc:    &propCopy,
			Summary:         summarizeFields("Tighten limits", tightened),
		}
	default:
		return DiffClassification{
			Kind:    DiffNone,
			Summary: "No limit changes",
		}
	}
}

func setDifference(a, b []string) []string {
	bSet := make(map[string]struct{}, len(b))
	for _, s := range b {
		bSet[s] = struct{}{}
	}
	var out []string
	for _, s := range a {
		if _, ok := bSet[s]; !ok {
			out = append(out, s)
		}
	}
	return out
}

func mergeStringSets(a, b []string) []string {
	combined := make([]string, 0, len(a)+len(b))
	combined = append(combined, a...)
	combined = append(combined, b...)
	return normalizeStringSet(combined)
}

func flattenCircleMembers(circles []CircleRule) []string {
	var out []string
	for _, cr := range circles {
		for _, m := range cr.Members {
			if norm := strings.TrimSpace(m); norm != "" {
				out = append(out, cr.Circle+":"+norm)
			}
		}
	}
	return normalizeStringSet(out)
}

func filterCircleMembers(circles []CircleRule, remove []string) []CircleRule {
	remSet := make(map[string]struct{}, len(remove))
	for _, s := range remove {
		remSet[s] = struct{}{}
	}
	out := make([]CircleRule, 0, len(circles))
	for _, cr := range circles {
		var kept []string
		for _, m := range cr.Members {
			norm := strings.TrimSpace(m)
			if norm == "" {
				continue
			}
			key := strings.ToLower(cr.Circle + ":" + norm)
			if _, drop := remSet[key]; !drop {
				kept = append(kept, norm)
			}
		}
		if len(kept) > 0 {
			out = append(out, CircleRule{Circle: cr.Circle, Members: kept})
		}
	}
	return out
}

func summarizeFields(prefix string, fields []string) string {
	if len(fields) == 0 {
		return prefix
	}
	return prefix + ": " + strings.Join(fields, ", ")
}
