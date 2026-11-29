package principal

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

const APIKeyLabelMaxLength = 80

type PersonaChecker interface {
	Exists(personaID string) bool
}

type PrincipalActivity struct {
	PrincipalID string
	Sessions    int
	LastActive  time.Time
}

type PrincipalActivityReader interface {
	PrincipalActivity(ctx context.Context) ([]PrincipalActivity, error)
}

type AllowlistedPrincipal struct {
	PrincipalID string
	Account     string
}

type LiveRunCanceller interface {
	CancelForPrincipal(ctx context.Context, principalID string) ([]string, error)
}

type BlobCollector func(ctx context.Context, db *sql.DB, artifactRoot string, before time.Time) (int, error)

type PrincipalSummary struct {
	ID         string
	Class      Class
	Access     []string
	Sessions   int
	LastActive time.Time
}

func CollectPrincipals(ctx context.Context, db *sql.DB, allowlisted []AllowlistedPrincipal, activity PrincipalActivityReader) (map[string]*PrincipalSummary, error) {
	if db == nil {
		return nil, errNilArgument("database")
	}
	summaries := map[string]*PrincipalSummary{}
	entry := func(id string) *PrincipalSummary {
		summary, ok := summaries[id]
		if !ok {
			summary = &PrincipalSummary{ID: id, Class: ClassPublic}
			summaries[id] = summary
		}
		return summary
	}
	for _, item := range allowlisted {
		summary := entry(item.PrincipalID)
		summary.Class = ClassTrusted
		summary.Access = append(summary.Access, "allowlist:"+item.Account)
	}
	grants, err := NewPrincipalGrantStore(db).List(ctx)
	if err != nil {
		return nil, err
	}
	for i := range grants {
		summary := entry(grants[i].PrincipalID)
		summary.Class = ClassTrusted
		summary.Access = append(summary.Access, "grant:"+grants[i].Account)
	}
	keys, err := NewAPIKeyStore(db).List(ctx)
	if err != nil {
		return nil, err
	}
	for i := range keys {
		key := &keys[i]
		class, ok := APIKeyClass(key.Class)
		if !ok || class == ClassOwner {
			continue
		}
		summary := entry(Namespaced(ChannelHTTP, key.ID))
		summary.Class = class
		summary.Access = append(summary.Access, keyAccess(key))
	}
	if activity != nil {
		activities, err := activity.PrincipalActivity(ctx)
		if err != nil {
			return nil, err
		}
		for i := range activities {
			summary := entry(activities[i].PrincipalID)
			summary.Sessions = activities[i].Sessions
			summary.LastActive = activities[i].LastActive
		}
	}
	delete(summaries, OwnerID)
	for id := range summaries {
		channel, _, _ := strings.Cut(id, ":")
		if channel != ChannelDiscord && channel != ChannelTelegram && channel != ChannelHTTP && channel != ChannelEmail {
			delete(summaries, id)
		}
	}
	return summaries, nil
}

func keyAccess(key *APIKey) string {
	if key.Active() {
		return "key:" + key.PersonaID
	}
	return "revoked-key:" + key.PersonaID
}

func FormatLastActive(at time.Time) string {
	if at.IsZero() {
		return "-"
	}
	return at.UTC().Format(time.RFC3339)
}

func FormatAccess(access []string) string {
	if len(access) == 0 {
		return "-"
	}
	return strings.Join(access, ",")
}

func APIKeyClass(raw string) (Class, bool) {
	switch raw {
	case string(ClassOwner):
		return ClassOwner, true
	case string(ClassTrusted):
		return ClassTrusted, true
	case string(ClassPublic):
		return ClassPublic, true
	default:
		return "", false
	}
}

func RecordStandingGrantAction(ctx context.Context, actions OwnerActionRecorder, action string, grant *StandingGrant, at time.Time) error {
	return recordStandingGrantOwnerAction(ctx, actions, action, grant, at)
}

func EraseWithBlobs(ctx context.Context, db *sql.DB, scope ErasureScope, participants []Eraser, artifactRoot string, collect BlobCollector) (ErasureReport, int, error) {
	if db == nil {
		report, err := Erase(ctx, nil, scope, nil)
		return report, 0, err
	}
	report, err := Erase(ctx, db, scope, participants)
	if err != nil {
		return report, 0, err
	}
	var blobs int
	if scope.Apply && artifactRoot != "" && collect != nil &&
		(report.Count(ErasureLineSessions) > 0 ||
			report.Count(ErasureLineRunSessions) > 0 ||
			report.Count(ErasureLineLegacyStepSessions) > 0) {
		deleted, err := collect(ctx, db, artifactRoot, time.Now().UTC().Add(time.Second))
		if err != nil {
			return report, 0, fmt.Errorf("collect erased blobs: %w", err)
		}
		blobs = deleted
	}
	return report, blobs, nil
}

func ForgetPrincipal(ctx context.Context, db *sql.DB, liveRuns LiveRunCanceller, scope ErasureScope, participants []Eraser, artifactRoot string, collect BlobCollector) (cancelled []string, report ErasureReport, err error) {
	if scope.Apply && liveRuns != nil {
		if cancelled, err = liveRuns.CancelForPrincipal(ctx, scope.PrincipalID); err != nil {
			return nil, report, err
		}
	}
	report, _, err = EraseWithBlobs(ctx, db, scope, participants, artifactRoot, collect)
	return cancelled, report, err
}

func SweepRetention(ctx context.Context, access *Config, db *sql.DB, allowlisted []AllowlistedPrincipal, activity PrincipalActivityReader, participants []Eraser, artifactRoot string, collect BlobCollector, now time.Time) (map[Class]int, error) {
	swept := map[Class]int{}
	if access == nil {
		return swept, nil
	}
	ttl := map[Class]time.Duration{
		ClassTrusted: time.Duration(access.Retention.Trusted),
		ClassPublic:  time.Duration(access.Retention.Public),
	}
	summaries, err := CollectPrincipals(ctx, db, allowlisted, activity)
	if err != nil {
		return swept, err
	}
	for _, summary := range summaries {
		limit, ok := ttl[summary.Class]
		if !ok || summary.LastActive.IsZero() || now.Sub(summary.LastActive) <= limit {
			continue
		}
		if _, _, err := EraseWithBlobs(ctx, db, ErasureScope{PrincipalID: summary.ID, Apply: true, KeepGrants: true}, participants, artifactRoot, collect); err != nil {
			if fault.HasCode(err, ErrorCodeErasureBlocked) {
				continue
			}
			return swept, err
		}
		swept[summary.Class]++
	}
	return swept, nil
}

func OwnerRekeyLines(report RekeyReport, apply bool) []string {
	header := "dry-run: nothing written; rerun with --apply to move"
	if apply {
		header = "applied"
	}
	lines := []string{
		header,
		fmt.Sprintf("session: %d", report.Count(RekeyLineSessions)),
		fmt.Sprintf("memory_document: %d", report.Count(RekeyLineMemoryDocuments)),
		fmt.Sprintf("profile_fact: %d", report.Count(RekeyLineProfileFacts)),
	}
	if conflicts := report.Count(RekeyLineProfileFactConflicts); conflicts > 0 {
		lines = append(lines, fmt.Sprintf("profile_fact conflicts left in place: %d (review with aura profile list)", conflicts))
	}
	return lines
}
