package profile

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/textsearch"
)

const (
	DefaultAgentID = "main"

	EntityKindPerson       = "person"
	EntityKindPlace        = "place"
	EntityKindProject      = "project"
	EntityKindThing        = "thing"
	EntityKindOrganization = "organization"
	EntityKindConcept      = "concept"
	EntityKindCommitment   = "commitment"
	EntityKindPreference   = "preference"

	EntityRoleSubject   = "subject"
	EntityRoleObject    = "object"
	EntityRoleMentioned = "mentioned"
	EntityRoleRelated   = "related"

	TombstoneScopeFact     = "fact"
	TombstoneScopeEntity   = "entity"
	TombstoneScopeTopic    = "topic"
	TombstoneScopeCategory = "category"

	maxEntityNameRunes    = 128
	maxEntitySummaryRunes = 500
	maxEntityAliases      = 16
	maxEntitiesPerFact    = 16
	recentChangeWindow    = 30 * 24 * time.Hour
)

var EntityKinds = []string{
	EntityKindPerson,
	EntityKindPlace,
	EntityKindProject,
	EntityKindThing,
	EntityKindOrganization,
	EntityKindConcept,
	EntityKindCommitment,
	EntityKindPreference,
}

var EntityRoles = []string{
	EntityRoleSubject,
	EntityRoleObject,
	EntityRoleMentioned,
	EntityRoleRelated,
}

type RecallScopes interface {
	RecallScope(agentID string) ([]string, bool)
}

type Entity struct {
	ID            string
	OwnerID       string
	AgentID       string
	Kind          string
	CanonicalName string
	CanonicalKey  string
	Aliases       []string
	Summary       string
	TaintSource   string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

type EntityLink struct {
	EntityID      string `json:"entity_id"`
	Kind          string `json:"kind"`
	CanonicalName string `json:"name"`
	Role          string `json:"role"`
	TaintSource   string `json:"taint_source,omitempty"`
}

type EntityLinkInput struct {
	Kind    string   `json:"kind"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
	Role    string   `json:"role,omitempty"`
	Summary string   `json:"summary,omitempty"`
}

type EntitySummary struct {
	Entity
	FactCount           int
	UnverifiedFactCount int
}

type ForgetTombstone struct {
	ID             string
	OwnerID        string
	AgentID        string
	ScopeKind      string
	Category       string
	FactKey        string
	ValueDigest    string
	EntityKey      string
	TopicQuery     string
	SourceCutoffAt time.Time
	CreatedAt      time.Time
}

type TemporalQuery struct {
	OwnerID        string
	AllowedAgents  []string
	Category       string
	Status         string
	Query          string
	Entity         string
	AsOf           *time.Time
	IncludeHistory bool
	IncludeFaded   bool
	VerifiedOnly   bool
	Limit          int
}

type TimelineQuery struct {
	OwnerID       string
	AllowedAgents []string
	Category      string
	Key           string
	Entity        string
	Limit         int
}

type SetFactInput struct {
	OwnerID      string
	AgentID      string
	Category     string
	Key          string
	Value        string
	Sentence     string
	SentenceLang string
	Origin       string
	ValidFrom    *time.Time
	ValidUntil   *time.Time
	Entities     []EntityLinkInput
}

type DateFactInput struct {
	OwnerID         string
	AllowedAgents   []string
	FactID          string
	ValidFrom       *time.Time
	ValidUntil      *time.Time
	ClearValidFrom  bool
	ClearValidUntil bool
	Supersede       bool
}

type TemporalProposal struct {
	OwnerID      string
	AgentID      string
	Category     string
	Key          string
	Value        string
	Sentence     string
	SentenceLang string
	ValidFrom    *time.Time
	ValidUntil   *time.Time
	Entities     []EntityLinkInput
	Evidence     *Evidence
}

type ForgetRequest struct {
	OwnerID        string
	AllowedAgents  []string
	TombstoneScope []string
	FactID         string
	FactIDs        []string
	Entity         string
	Topic          string
	Category       string
	Key            string
}

type ForgetPreview struct {
	Facts    []Fact
	Entities []Entity
}

type ForgetResult struct {
	ForgottenFacts    int
	ForgottenEntities int
	TombstonesWritten int
	FactIDs           []string
}

type RecentPredecessor struct {
	SupersededByID string
	Value          string
	ClosedAt       time.Time
}

func normalizeAgentID(agentID string) string {
	trimmed := strings.TrimSpace(agentID)
	if trimmed == "" {
		return DefaultAgentID
	}
	return trimmed
}

func normalizeEntityKey(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(name)), " "))
}

func validEntityKind(kind string) bool {
	return slices.Contains(EntityKinds, kind)
}

func validEntityRole(role string) bool {
	return slices.Contains(EntityRoles, role)
}

func normalizeEntityRole(role string) string {
	trimmed := strings.TrimSpace(role)
	if trimmed == "" {
		return EntityRoleRelated
	}
	return trimmed
}

func EntityID(ownerID, agentID, kind, canonicalKey string) string {
	raw := strings.Join([]string{ownerID, normalizeAgentID(agentID), kind, canonicalKey}, "\x00")
	sum := sha256.Sum256([]byte(raw))
	return "pe-" + hex.EncodeToString(sum[:])[:16]
}

func ScopedFactID(ownerID, agentID, category, key, digest string) string {
	agent := normalizeAgentID(agentID)
	if agent == DefaultAgentID {
		return FactID(ownerID, category, key, digest)
	}
	raw := strings.Join([]string{ownerID, agent, category, key, digest}, "\x00")
	sum := sha256.Sum256([]byte(raw))
	return "pf-" + hex.EncodeToString(sum[:])[:16]
}

func newRandomID(prefix string) (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate random id: %w", err)
	}
	return prefix + hex.EncodeToString(raw[:]), nil
}

func validateValidityInterval(validFrom, validUntil *time.Time) error {
	if validFrom != nil && validUntil != nil && !validFrom.Before(*validUntil) {
		return fault.New(ErrorCodeProfileInvalid, "valid_from must be before valid_until")
	}
	return nil
}

func validateEntityLinkInput(input *EntityLinkInput, scanner SecretScanner) (EntityLinkInput, error) {
	if input == nil {
		return EntityLinkInput{}, fault.New(ErrorCodeInvalidArgument, "entity input must not be nil")
	}
	kind := strings.TrimSpace(strings.ToLower(input.Kind))
	if !validEntityKind(kind) {
		return EntityLinkInput{}, fault.New(ErrorCodeProfileInvalid, "entity kind is not valid")
	}
	name := strings.Join(strings.Fields(strings.TrimSpace(input.Name)), " ")
	if name == "" || utf8.RuneCountInString(name) > maxEntityNameRunes {
		return EntityLinkInput{}, fault.New(ErrorCodeProfileInvalid, "entity name length is out of range")
	}
	if !showable(name) {
		return EntityLinkInput{}, fault.New(ErrorCodeProfileInvalid, "entity name holds control, direction, or non-printing characters or a prompt marker")
	}
	role := normalizeEntityRole(strings.ToLower(input.Role))
	if !validEntityRole(role) {
		return EntityLinkInput{}, fault.New(ErrorCodeProfileInvalid, "entity role is not valid")
	}
	summary := strings.TrimSpace(input.Summary)
	if utf8.RuneCountInString(summary) > maxEntitySummaryRunes {
		return EntityLinkInput{}, fault.New(ErrorCodeProfileInvalid, "entity summary length is out of range")
	}
	if summary != "" && !showable(summary) {
		return EntityLinkInput{}, fault.New(ErrorCodeProfileInvalid, "entity summary holds control, direction, or non-printing characters or a prompt marker")
	}
	if scanner != nil && (scanner.Contains(name) || scanner.Contains(summary)) {
		return EntityLinkInput{}, fault.New(ErrorCodeProfileInvalid, "entity carries secret-like content")
	}
	if len(input.Aliases) > maxEntityAliases {
		return EntityLinkInput{}, fault.New(ErrorCodeProfileInvalid, "entity aliases exceed the maximum")
	}
	seenAlias := map[string]bool{normalizeEntityKey(name): true}
	aliases := make([]string, 0, len(input.Aliases))
	for _, rawAlias := range input.Aliases {
		alias := strings.Join(strings.Fields(strings.TrimSpace(rawAlias)), " ")
		if alias == "" {
			continue
		}
		if utf8.RuneCountInString(alias) > maxEntityNameRunes {
			return EntityLinkInput{}, fault.New(ErrorCodeProfileInvalid, "entity alias length is out of range")
		}
		if !showable(alias) {
			return EntityLinkInput{}, fault.New(ErrorCodeProfileInvalid, "entity alias holds control, direction, or non-printing characters or a prompt marker")
		}
		if scanner != nil && scanner.Contains(alias) {
			return EntityLinkInput{}, fault.New(ErrorCodeProfileInvalid, "entity alias carries secret-like content")
		}
		key := normalizeEntityKey(alias)
		if seenAlias[key] {
			continue
		}
		seenAlias[key] = true
		aliases = append(aliases, alias)
	}
	return EntityLinkInput{
		Kind:    kind,
		Name:    name,
		Aliases: aliases,
		Role:    role,
		Summary: summary,
	}, nil
}

func implicitEntityInputs(category, key string, explicit []EntityLinkInput) []EntityLinkInput {
	if len(explicit) > 0 {
		return explicit
	}
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return nil
	}
	switch category {
	case "person":
		return []EntityLinkInput{{Kind: EntityKindPerson, Name: trimmed, Role: EntityRoleSubject}}
	case "project":
		return []EntityLinkInput{{Kind: EntityKindProject, Name: trimmed, Role: EntityRoleSubject}}
	default:
		return nil
	}
}

func computeSupersessionTransition(oldValidFrom, newValidFrom *time.Time, now time.Time) time.Time {
	if newValidFrom != nil {
		if oldValidFrom == nil || newValidFrom.After(*oldValidFrom) {
			return newValidFrom.UTC()
		}
		return oldValidFrom.UTC()
	}
	if oldValidFrom != nil && now.Before(*oldValidFrom) {
		return oldValidFrom.UTC()
	}
	return now.UTC()
}

func isHistoricalInterval(validUntil *time.Time, now time.Time) bool {
	return validUntil != nil && !validUntil.After(now)
}

func shouldHistoricalFactSupersede(oldFact *Fact, newValidFrom, newValidUntil *time.Time) bool {
	if oldFact == nil || oldFact.ValidFrom == nil || newValidUntil == nil {
		return false
	}
	if !oldFact.ValidFrom.Before(*newValidUntil) {
		return false
	}
	if newValidFrom != nil && oldFact.ValidFrom.Before(*newValidFrom) {
		return false
	}
	return true
}

func normalizeTopicQuery(raw string) string {
	tokens := textsearch.Tokenize(strings.ToLower(raw))
	if len(tokens) == 0 {
		return ""
	}
	slices.Sort(tokens)
	tokens = slices.Compact(tokens)
	return strings.Join(tokens, " ")
}

func factMatchesTopicTokens(topicQuery, category, key, value string, entityNames []string) bool {
	topicTokens := strings.Fields(strings.ToLower(topicQuery))
	if len(topicTokens) == 0 {
		return false
	}
	var corpus strings.Builder
	corpus.WriteString(category)
	corpus.WriteByte(' ')
	corpus.WriteString(key)
	corpus.WriteByte(' ')
	corpus.WriteString(value)
	for _, name := range entityNames {
		corpus.WriteByte(' ')
		corpus.WriteString(name)
	}
	haystack := make(map[string]bool)
	for _, tok := range textsearch.Tokenize(strings.ToLower(corpus.String())) {
		haystack[tok] = true
	}
	for _, needed := range topicTokens {
		if !haystack[needed] {
			return false
		}
	}
	return true
}

func mergeAliases(existing, added []string, canonicalKey string) []string {
	seen := map[string]bool{canonicalKey: true}
	out := make([]string, 0, len(existing)+len(added))
	for _, list := range [][]string{existing, added} {
		for _, item := range list {
			cleaned := strings.Join(strings.Fields(strings.TrimSpace(item)), " ")
			if cleaned == "" {
				continue
			}
			key := normalizeEntityKey(cleaned)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, cleaned)
			if len(out) >= maxEntityAliases {
				return out
			}
		}
	}
	return out
}

func agentInClause(column string, agents []string) (clause string, args []any) {
	if len(agents) == 0 {
		return "", nil
	}
	placeholders := make([]string, len(agents))
	args = make([]any, len(agents))
	for i, agent := range agents {
		placeholders[i] = "?"
		args[i] = agent
	}
	return column + " IN (" + strings.Join(placeholders, ",") + ")", args
}

func normalizeAgentFilter(agents []string) []string {
	if len(agents) == 0 {
		return nil
	}
	out := make([]string, 0, len(agents))
	for _, raw := range agents {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (s *SQLiteStore) FindLiveByTuple(ctx context.Context, ownerID, agentID, category, key, valueDigest string) (Fact, bool, error) {
	if s == nil || s.db == nil {
		return Fact{}, false, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx,
		`SELECT `+selectProfileFactColumns+`
		FROM profile_fact
		WHERE owner_id = ? AND agent_id = ? AND category = ? AND fact_key = ? AND value_digest = ?
			AND status IN ('candidate','active')
		LIMIT 1`,
		ownerID, normalizeAgentID(agentID), category, key, valueDigest,
	)
	if err != nil {
		return Fact{}, false, sqlite.Classify(fmt.Errorf("find live profile fact: %w", err))
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Fact{}, false, sqlite.Classify(fmt.Errorf("find live profile fact: %w", err))
		}
		return Fact{}, false, nil
	}
	fact, err := scanProfileFact(rows)
	if err != nil {
		return Fact{}, false, err
	}
	if err := rows.Err(); err != nil {
		return Fact{}, false, sqlite.Classify(fmt.Errorf("find live profile fact: %w", err))
	}
	return fact, true, nil
}

func (s *SQLiteStore) FindLatestByTuple(ctx context.Context, ownerID, agentID, category, key, valueDigest string) (Fact, bool, error) {
	if s == nil || s.db == nil {
		return Fact{}, false, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx,
		`SELECT `+selectProfileFactColumns+`
		FROM profile_fact
		WHERE owner_id = ? AND agent_id = ? AND category = ? AND fact_key = ? AND value_digest = ?
		ORDER BY CASE status WHEN 'active' THEN 0 WHEN 'candidate' THEN 1 ELSE 2 END, updated_at DESC, id DESC
		LIMIT 1`,
		ownerID, normalizeAgentID(agentID), category, key, valueDigest,
	)
	if err != nil {
		return Fact{}, false, sqlite.Classify(fmt.Errorf("find latest profile fact: %w", err))
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Fact{}, false, sqlite.Classify(fmt.Errorf("find latest profile fact: %w", err))
		}
		return Fact{}, false, nil
	}
	fact, err := scanProfileFact(rows)
	if err != nil {
		return Fact{}, false, err
	}
	if err := rows.Err(); err != nil {
		return Fact{}, false, sqlite.Classify(fmt.Errorf("find latest profile fact: %w", err))
	}
	return fact, true, nil
}

func (s *SQLiteStore) AllocateFactID(ctx context.Context, ownerID, agentID, category, key, digest string) (string, error) {
	if s == nil || s.db == nil {
		return "", fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	candidate := ScopedFactID(ownerID, agentID, category, key, digest)
	conn := sqlite.Conn(ctx, s.db)
	var exists int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_fact WHERE id = ?`, candidate).Scan(&exists); err != nil {
		return "", sqlite.Classify(fmt.Errorf("check profile fact id: %w", err))
	}
	if exists == 0 {
		return candidate, nil
	}
	for range 8 {
		id, err := newRandomID("pf-")
		if err != nil {
			return "", err
		}
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_fact WHERE id = ?`, id).Scan(&exists); err != nil {
			return "", sqlite.Classify(fmt.Errorf("check random profile fact id: %w", err))
		}
		if exists == 0 {
			return id, nil
		}
	}
	return "", fault.New(ErrorCodeProfileConflict, "unable to allocate unique profile fact id")
}

// SupersedeFact records that a fact gives way to another at validUntil. A time
// that is still ahead leaves a fact in force until then.
func (s *SQLiteStore) SupersedeFact(ctx context.Context, factID, supersededByID string, validUntil, updatedAt time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if strings.TrimSpace(factID) == "" || strings.TrimSpace(supersededByID) == "" {
		return fault.New(ErrorCodeInvalidArgument, "supersede fact ids must not be empty")
	}
	return sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		if validUntil.After(updatedAt) {
			waiting, err := s.endFactLater(ctx, factID, supersededByID, validUntil, updatedAt)
			if err != nil || waiting {
				return err
			}
		}
		if err := s.releasePredecessors(ctx, []string{factID}, updatedAt); err != nil {
			return err
		}
		result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
			`UPDATE profile_fact
			 SET status = ?, superseded_by_id = ?, valid_until = ?, conflicts_with_id = NULL, updated_at = ?
			 WHERE id = ?`,
			StatusSuperseded, supersededByID, sqlite.FormatTime(validUntil.UTC()), sqlite.FormatTime(updatedAt.UTC()), factID,
		)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("supersede profile fact: %w", err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return sqlite.Classify(fmt.Errorf("supersede profile fact: %w", err))
		}
		if affected == 0 {
			return fault.New(ErrorCodeProfileNotFound, "fact does not exist")
		}
		return nil
	})
}

// endFactLater gives an active fact that starts before the given time its end
// there, unless it already ends sooner. It reports whether the fact qualified.
func (s *SQLiteStore) endFactLater(ctx context.Context, factID, successorID string, end, now time.Time) (bool, error) {
	at := sqlite.FormatTime(end.UTC())
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE profile_fact SET
			superseded_by_id = CASE WHEN valid_until IS NOT NULL AND strftime('%Y-%m-%dT%H:%M:%fZ', valid_until) < strftime('%Y-%m-%dT%H:%M:%fZ', ?1)
				THEN superseded_by_id ELSE ?2 END,
			valid_until = CASE WHEN valid_until IS NOT NULL AND strftime('%Y-%m-%dT%H:%M:%fZ', valid_until) < strftime('%Y-%m-%dT%H:%M:%fZ', ?1)
				THEN valid_until ELSE ?1 END,
			conflicts_with_id = NULL, updated_at = ?3
		WHERE id = ?4 AND status = 'active'
			AND (valid_from IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', valid_from) < strftime('%Y-%m-%dT%H:%M:%fZ', ?1))`,
		at, successorID, sqlite.FormatTime(now.UTC()), factID,
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("end profile fact later: %w", err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("end profile fact later: %w", err))
	}
	return affected > 0, nil
}

// releasePredecessors is for facts that are about to be removed or replaced.
// Values still waiting for one of them to start stay in force, or wait for
// whatever was planned after it.
func (s *SQLiteStore) releasePredecessors(ctx context.Context, factIDs []string, now time.Time) error {
	at := sqlite.FormatTime(now.UTC())
	for _, id := range factIDs {
		if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
			`UPDATE profile_fact SET
				valid_until = (SELECT CASE WHEN n.superseded_by_id IS NULL THEN NULL ELSE n.valid_until END FROM profile_fact n WHERE n.id = ?1),
				superseded_by_id = (SELECT n.superseded_by_id FROM profile_fact n WHERE n.id = ?1),
				updated_at = ?2
			WHERE superseded_by_id = ?1 AND status = 'active'
				AND strftime('%Y-%m-%dT%H:%M:%fZ', valid_until) > strftime('%Y-%m-%dT%H:%M:%fZ', ?2)`,
			id, at,
		); err != nil {
			return sqlite.Classify(fmt.Errorf("release profile fact predecessors: %w", err))
		}
	}
	return nil
}

// retimePredecessors follows a new start of a fact: values waiting for it now
// end then, or at once when it has already started.
func (s *SQLiteStore) retimePredecessors(ctx context.Context, factID string, validFrom *time.Time, now time.Time) error {
	start := now.UTC()
	if validFrom != nil && validFrom.After(now) {
		start = validFrom.UTC()
	}
	ahead := 0
	if start.After(now) {
		ahead = 1
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE profile_fact SET
			status = CASE WHEN ?1 = 1 AND (valid_from IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', valid_from) < strftime('%Y-%m-%dT%H:%M:%fZ', ?2))
				THEN status ELSE 'superseded' END,
			valid_until = CASE WHEN valid_from IS NOT NULL AND strftime('%Y-%m-%dT%H:%M:%fZ', valid_from) >= strftime('%Y-%m-%dT%H:%M:%fZ', ?2)
				THEN valid_from ELSE ?2 END,
			updated_at = ?3
		WHERE superseded_by_id = ?4 AND status = 'active'
			AND strftime('%Y-%m-%dT%H:%M:%fZ', valid_until) > strftime('%Y-%m-%dT%H:%M:%fZ', ?3)`,
		ahead, sqlite.FormatTime(start), sqlite.FormatTime(now.UTC()), factID,
	); err != nil {
		return sqlite.Classify(fmt.Errorf("retime profile fact predecessors: %w", err))
	}
	return nil
}

func (s *SQLiteStore) UpsertEntity(ctx context.Context, ownerID, agentID string, input *EntityLinkInput, taintSource string, now time.Time) (Entity, error) {
	if s == nil || s.db == nil {
		return Entity{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if input == nil {
		return Entity{}, fault.New(ErrorCodeInvalidArgument, "entity input must not be nil")
	}
	agent := normalizeAgentID(agentID)
	canonicalKey := normalizeEntityKey(input.Name)
	id := EntityID(ownerID, agent, input.Kind, canonicalKey)
	var stored Entity
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		existing, found, err := s.getEntityByKey(txCtx, ownerID, agent, input.Kind, canonicalKey)
		if err != nil {
			return err
		}
		if found {
			mergedAliases := mergeAliases(existing.Aliases, input.Aliases, canonicalKey)
			aliasesRaw, err := json.Marshal(mergedAliases)
			if err != nil {
				return fmt.Errorf("marshal entity aliases: %w", err)
			}
			summary := existing.Summary
			if summary == "" && input.Summary != "" {
				summary = input.Summary
			}
			nextTaint := existing.TaintSource
			if nextTaint == "" && taintSource != "" {
				nextTaint = taintSource
			}
			if _, err := conn.ExecContext(txCtx,
				`UPDATE profile_entity
				 SET aliases_json = ?, summary = ?, taint_source = ?, updated_at = ?
				 WHERE id = ?`,
				string(aliasesRaw), summary, nullProfileText(nextTaint), sqlite.FormatTime(now.UTC()), existing.ID,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("update profile entity: %w", err))
			}
			existing.Aliases = mergedAliases
			existing.Summary = summary
			existing.TaintSource = nextTaint
			existing.UpdatedAt = now.UTC()
			stored = existing
			return nil
		}
		aliases := mergeAliases(nil, input.Aliases, canonicalKey)
		aliasesRaw, err := json.Marshal(aliases)
		if err != nil {
			return fmt.Errorf("marshal entity aliases: %w", err)
		}
		if _, err := conn.ExecContext(txCtx,
			`INSERT INTO profile_entity (
				id, owner_id, agent_id, kind, canonical_name, canonical_key,
				aliases_json, summary, taint_source, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, ownerID, agent, input.Kind, input.Name, canonicalKey,
			string(aliasesRaw), input.Summary, nullProfileText(taintSource),
			sqlite.FormatTime(now.UTC()), sqlite.FormatTime(now.UTC()),
		); err != nil {
			return sqlite.Classify(fmt.Errorf("insert profile entity: %w", err))
		}
		stored = Entity{
			ID: id, OwnerID: ownerID, AgentID: agent, Kind: input.Kind,
			CanonicalName: input.Name, CanonicalKey: canonicalKey,
			Aliases: aliases, Summary: input.Summary, TaintSource: taintSource,
			CreatedAt: now.UTC(), UpdatedAt: now.UTC(),
		}
		return nil
	})
	if err != nil {
		return Entity{}, err
	}
	return stored, nil
}

func (s *SQLiteStore) getEntityByKey(ctx context.Context, ownerID, agentID, kind, canonicalKey string) (Entity, bool, error) {
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx,
		`SELECT id, owner_id, agent_id, kind, canonical_name, canonical_key,
			aliases_json, summary, taint_source, created_at, updated_at
		FROM profile_entity
		WHERE owner_id = ? AND agent_id = ? AND kind = ? AND canonical_key = ?
		LIMIT 1`,
		ownerID, normalizeAgentID(agentID), kind, canonicalKey,
	)
	if err != nil {
		return Entity{}, false, sqlite.Classify(fmt.Errorf("get profile entity: %w", err))
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Entity{}, false, sqlite.Classify(fmt.Errorf("get profile entity: %w", err))
		}
		return Entity{}, false, nil
	}
	entity, err := scanEntity(rows)
	if err != nil {
		return Entity{}, false, err
	}
	if err := rows.Err(); err != nil {
		return Entity{}, false, sqlite.Classify(fmt.Errorf("get profile entity: %w", err))
	}
	return entity, true, nil
}

func scanEntity(rows *sql.Rows) (Entity, error) {
	var entity Entity
	var aliasesRaw string
	var taint sql.NullString
	var created, updated string
	if err := rows.Scan(
		&entity.ID, &entity.OwnerID, &entity.AgentID, &entity.Kind,
		&entity.CanonicalName, &entity.CanonicalKey,
		&aliasesRaw, &entity.Summary, &taint, &created, &updated,
	); err != nil {
		return Entity{}, sqlite.Classify(fmt.Errorf("scan profile entity: %w", err))
	}
	entity.TaintSource = taint.String
	if err := json.Unmarshal([]byte(aliasesRaw), &entity.Aliases); err != nil {
		return Entity{}, fmt.Errorf("decode entity aliases: %w", err)
	}
	createdAt, err := sqlite.ParseTime(created)
	if err != nil {
		return Entity{}, fmt.Errorf("parse entity created_at: %w", err)
	}
	updatedAt, err := sqlite.ParseTime(updated)
	if err != nil {
		return Entity{}, fmt.Errorf("parse entity updated_at: %w", err)
	}
	entity.CreatedAt, entity.UpdatedAt = createdAt, updatedAt
	return entity, nil
}

func (s *SQLiteStore) LinkFactEntities(ctx context.Context, factID, ownerID, agentID string, inputs []EntityLinkInput, taintSource string, now time.Time) ([]EntityLink, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	var links []EntityLink
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		for i := range inputs {
			entity, err := s.UpsertEntity(txCtx, ownerID, agentID, &inputs[i], taintSource, now)
			if err != nil {
				return err
			}
			role := normalizeEntityRole(inputs[i].Role)
			if _, err := conn.ExecContext(txCtx,
				`INSERT OR IGNORE INTO profile_fact_entity (fact_id, entity_id, role, created_at)
				 VALUES (?, ?, ?, ?)`,
				factID, entity.ID, role, sqlite.FormatTime(now.UTC()),
			); err != nil {
				return sqlite.Classify(fmt.Errorf("link fact entity: %w", err))
			}
			links = append(links, EntityLink{
				EntityID:      entity.ID,
				Kind:          entity.Kind,
				CanonicalName: entity.CanonicalName,
				Role:          role,
				TaintSource:   entity.TaintSource,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return links, nil
}

func (s *SQLiteStore) ListFactEntities(ctx context.Context, factID string) ([]EntityLink, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx,
		`SELECT e.id, e.kind, e.canonical_name, fe.role, e.taint_source
		FROM profile_fact_entity fe
		JOIN profile_entity e ON e.id = fe.entity_id
		WHERE fe.fact_id = ?
		ORDER BY e.kind ASC, e.canonical_key ASC, fe.role ASC`,
		factID,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list fact entities: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []EntityLink
	for rows.Next() {
		var link EntityLink
		var taint sql.NullString
		if err := rows.Scan(&link.EntityID, &link.Kind, &link.CanonicalName, &link.Role, &taint); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan fact entity: %w", err))
		}
		link.TaintSource = taint.String
		out = append(out, link)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list fact entities: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) ListEntities(ctx context.Context, ownerID string, allowedAgents []string, kind, query string, limit int) ([]EntitySummary, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if strings.TrimSpace(ownerID) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	if limit <= 0 || limit > 1000 {
		return nil, fault.New(ErrorCodeInvalidArgument, "entity list limit is out of range")
	}
	if kind != "" && !validEntityKind(kind) {
		return nil, fault.New(ErrorCodeProfileInvalid, "entity kind is not valid")
	}
	agents := normalizeAgentFilter(allowedAgents)
	args := []any{ownerID}
	var sqlQuery strings.Builder
	trimmedQuery := strings.TrimSpace(query)
	if trimmedQuery != "" {
		tokens, err := tokenizeProfileQuery(trimmedQuery)
		if err != nil {
			return nil, err
		}
		ftsMatch := textsearch.FTSAndQuery(textsearch.FilterStopwords(tokens))
		sqlQuery.WriteString(`SELECT e.id, e.owner_id, e.agent_id, e.kind, e.canonical_name, e.canonical_key,
			e.aliases_json, e.summary, e.taint_source, e.created_at, e.updated_at,
			COUNT(DISTINCT CASE WHEN f.status != 'deleted' THEN f.id END) AS fact_count,
			COUNT(DISTINCT CASE WHEN f.status != 'deleted' AND f.owner_verified = 0 THEN f.id END) AS unverified_count
			FROM profile_entity_fts
			JOIN profile_entity e ON e.rowid = profile_entity_fts.rowid
			LEFT JOIN profile_fact_entity fe ON fe.entity_id = e.id
			LEFT JOIN profile_fact f ON f.id = fe.fact_id AND f.owner_id = e.owner_id
			WHERE profile_entity_fts MATCH ? AND e.owner_id = ?`)
		args = []any{ftsMatch, ownerID}
	} else {
		sqlQuery.WriteString(`SELECT e.id, e.owner_id, e.agent_id, e.kind, e.canonical_name, e.canonical_key,
			e.aliases_json, e.summary, e.taint_source, e.created_at, e.updated_at,
			COUNT(DISTINCT CASE WHEN f.status != 'deleted' THEN f.id END) AS fact_count,
			COUNT(DISTINCT CASE WHEN f.status != 'deleted' AND f.owner_verified = 0 THEN f.id END) AS unverified_count
			FROM profile_entity e
			LEFT JOIN profile_fact_entity fe ON fe.entity_id = e.id
			LEFT JOIN profile_fact f ON f.id = fe.fact_id AND f.owner_id = e.owner_id
			WHERE e.owner_id = ?`)
	}
	if clause, agentArgs := agentInClause("e.agent_id", agents); clause != "" {
		sqlQuery.WriteString(" AND " + clause)
		args = append(args, agentArgs...)
	}
	if kind != "" {
		sqlQuery.WriteString(" AND e.kind = ?")
		args = append(args, kind)
	}
	sqlQuery.WriteString(" GROUP BY e.id ORDER BY e.kind ASC, e.canonical_key ASC, e.id ASC LIMIT ?")
	args = append(args, limit)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, sqlQuery.String(), args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list profile entities: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var out []EntitySummary
	for rows.Next() {
		var item EntitySummary
		var aliasesRaw string
		var taint sql.NullString
		var created, updated string
		if err := rows.Scan(
			&item.ID, &item.OwnerID, &item.AgentID, &item.Kind,
			&item.CanonicalName, &item.CanonicalKey,
			&aliasesRaw, &item.Summary, &taint, &created, &updated,
			&item.FactCount, &item.UnverifiedFactCount,
		); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan profile entity summary: %w", err))
		}
		item.TaintSource = taint.String
		if err := json.Unmarshal([]byte(aliasesRaw), &item.Aliases); err != nil {
			return nil, fmt.Errorf("decode entity aliases: %w", err)
		}
		createdAt, err := sqlite.ParseTime(created)
		if err != nil {
			return nil, fmt.Errorf("parse entity created_at: %w", err)
		}
		updatedAt, err := sqlite.ParseTime(updated)
		if err != nil {
			return nil, fmt.Errorf("parse entity updated_at: %w", err)
		}
		item.CreatedAt, item.UpdatedAt = createdAt, updatedAt
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list profile entities: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) FindMatchingEntities(ctx context.Context, ownerID string, allowedAgents []string, rawName string) ([]Entity, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	key := normalizeEntityKey(rawName)
	if key == "" {
		return nil, nil
	}
	agents := normalizeAgentFilter(allowedAgents)
	sqlQuery := `SELECT id, owner_id, agent_id, kind, canonical_name, canonical_key,
		aliases_json, summary, taint_source, created_at, updated_at
		FROM profile_entity WHERE owner_id = ?`
	args := []any{ownerID}
	if clause, agentArgs := agentInClause("agent_id", agents); clause != "" {
		sqlQuery += " AND " + clause
		args = append(args, agentArgs...)
	}
	sqlQuery += " ORDER BY kind ASC, canonical_key ASC, id ASC"
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("find matching entities: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var matched []Entity
	for rows.Next() {
		entity, err := scanEntity(rows)
		if err != nil {
			return nil, err
		}
		if entity.CanonicalKey == key || entityHasAlias(entity.Aliases, key) {
			matched = append(matched, entity)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("find matching entities: %w", err))
	}
	return matched, nil
}

func entityHasAlias(aliases []string, key string) bool {
	for _, alias := range aliases {
		if normalizeEntityKey(alias) == key {
			return true
		}
	}
	return false
}

func (s *SQLiteStore) InsertForgetTombstones(ctx context.Context, tombstones []ForgetTombstone) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if len(tombstones) == 0 {
		return 0, nil
	}
	conn := sqlite.Conn(ctx, s.db)
	written := 0
	for i := range tombstones {
		t := tombstones[i]
		if t.ID == "" {
			id, err := newRandomID("pft-")
			if err != nil {
				return written, err
			}
			t.ID = id
		}
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO profile_forget_tombstone (
				id, owner_id, agent_id, scope_kind, category, fact_key, value_digest,
				entity_key, topic_query, source_cutoff_at, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			t.ID, t.OwnerID, normalizeAgentID(t.AgentID), t.ScopeKind,
			t.Category, t.FactKey, t.ValueDigest, t.EntityKey, t.TopicQuery,
			sqlite.FormatTime(t.SourceCutoffAt.UTC()), sqlite.FormatTime(t.CreatedAt.UTC()),
		); err != nil {
			return written, sqlite.Classify(fmt.Errorf("insert forget tombstone: %w", err))
		}
		written++
	}
	return written, nil
}

func (s *SQLiteStore) IsTombstoned(ctx context.Context, ownerID, agentID, category, key, value, valueDigest string, entityNames []string, observedAt time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx,
		`SELECT scope_kind, category, fact_key, value_digest, entity_key, topic_query, source_cutoff_at
		FROM profile_forget_tombstone
		WHERE owner_id = ? AND agent_id = ?`,
		ownerID, normalizeAgentID(agentID),
	)
	if err != nil {
		return false, sqlite.Classify(fmt.Errorf("query forget tombstones: %w", err))
	}
	defer func() { _ = rows.Close() }()
	entityKeys := make(map[string]bool, len(entityNames)+1)
	for _, name := range entityNames {
		if k := normalizeEntityKey(name); k != "" {
			entityKeys[k] = true
		}
	}
	if category == "person" || category == "project" {
		if k := normalizeEntityKey(key); k != "" {
			entityKeys[k] = true
		}
	}
	normKey := normalizeFactKey(key)
	for rows.Next() {
		var scopeKind, cat, fkey, digest, entityKey, topicQuery, cutoffRaw string
		if err := rows.Scan(&scopeKind, &cat, &fkey, &digest, &entityKey, &topicQuery, &cutoffRaw); err != nil {
			return false, sqlite.Classify(fmt.Errorf("scan forget tombstone: %w", err))
		}
		cutoff, err := sqlite.ParseTime(cutoffRaw)
		if err != nil {
			return false, fmt.Errorf("parse tombstone cutoff: %w", err)
		}
		if observedAt.After(cutoff) {
			continue
		}
		switch scopeKind {
		case TombstoneScopeFact:
			if cat == category && fkey == key && digest == valueDigest {
				return true, nil
			}
		case TombstoneScopeCategory:
			if cat == category && (fkey == "" || normalizeFactKey(fkey) == normKey) {
				return true, nil
			}
		case TombstoneScopeEntity:
			if entityKey != "" && entityKeys[entityKey] {
				return true, nil
			}
		case TombstoneScopeTopic:
			if factMatchesTopicTokens(topicQuery, category, key, value, entityNames) {
				return true, nil
			}
		}
	}
	if err := rows.Err(); err != nil {
		return false, sqlite.Classify(fmt.Errorf("query forget tombstones: %w", err))
	}
	return false, nil
}

func (s *SQLiteStore) SoftDeleteFacts(ctx context.Context, factIDs, entityIDs []string, tombstones []ForgetTombstone, now time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	written := 0
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		if len(factIDs) > 0 {
			formattedNow := sqlite.FormatTime(now.UTC())
			placeholders := strings.Repeat("?,", len(factIDs))
			placeholders = placeholders[:len(placeholders)-1]
			updateArgs := make([]any, 0, len(factIDs)+2)
			updateArgs = append(updateArgs, StatusDeleted, formattedNow)
			idArgs := make([]any, 0, len(factIDs))
			for _, id := range factIDs {
				updateArgs = append(updateArgs, id)
				idArgs = append(idArgs, id)
			}
			if err := s.releasePredecessors(txCtx, factIDs, now); err != nil {
				return err
			}
			if _, err := conn.ExecContext(txCtx,
				`UPDATE profile_fact SET status = ?, updated_at = ? WHERE id IN (`+placeholders+`)`,
				updateArgs...,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("soft delete profile facts: %w", err))
			}
			if _, err := conn.ExecContext(txCtx,
				`UPDATE profile_fact SET conflicts_with_id = NULL WHERE conflicts_with_id IN (`+placeholders+`)`,
				idArgs...,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("clear deleted conflict links: %w", err))
			}
			if _, err := conn.ExecContext(txCtx,
				`UPDATE profile_fact SET superseded_by_id = NULL WHERE superseded_by_id IN (`+placeholders+`)`,
				idArgs...,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("clear deleted supersession links: %w", err))
			}
			if _, err := conn.ExecContext(txCtx,
				`DELETE FROM profile_fact_entity WHERE fact_id IN (`+placeholders+`)`,
				idArgs...,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("delete fact entity links: %w", err))
			}
		}
		if len(entityIDs) > 0 {
			placeholders := strings.Repeat("?,", len(entityIDs))
			placeholders = placeholders[:len(placeholders)-1]
			args := make([]any, len(entityIDs))
			for i, id := range entityIDs {
				args[i] = id
			}
			if _, err := conn.ExecContext(txCtx,
				`DELETE FROM profile_entity WHERE id IN (`+placeholders+`)`,
				args...,
			); err != nil {
				return sqlite.Classify(fmt.Errorf("delete forgotten entities: %w", err))
			}
		}
		count, err := s.InsertForgetTombstones(txCtx, tombstones)
		if err != nil {
			return err
		}
		written = count
		return nil
	})
	return written, err
}

func (s *SQLiteStore) QueryTemporalFacts(ctx context.Context, query *TemporalQuery, now time.Time) ([]Fact, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if query == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "temporal query must not be nil")
	}
	if strings.TrimSpace(query.OwnerID) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	if query.Limit <= 0 || query.Limit > 10000 {
		return nil, fault.New(ErrorCodeInvalidArgument, "query limit is out of range")
	}
	if query.Category != "" && !validProfileCategory(query.Category) {
		return nil, fault.New(ErrorCodeProfileInvalid, "profile fact category is not valid")
	}
	if query.Status != "" && !profileStatuses[query.Status] {
		return nil, fault.New(ErrorCodeProfileInvalid, "profile fact status is not valid")
	}
	asOf := now.UTC()
	hasExplicitAsOf := query.AsOf != nil && !query.AsOf.IsZero()
	if hasExplicitAsOf {
		asOf = query.AsOf.UTC()
	}
	agents := normalizeAgentFilter(query.AllowedAgents)
	var entityIDs []string
	if strings.TrimSpace(query.Entity) != "" {
		entities, err := s.FindMatchingEntities(ctx, query.OwnerID, agents, query.Entity)
		if err != nil {
			return nil, err
		}
		if len(entities) == 0 {
			return []Fact{}, nil
		}
		entityIDs = make([]string, 0, len(entities))
		for i := range entities {
			entityIDs = append(entityIDs, entities[i].ID)
		}
	}

	var sqlQuery strings.Builder
	var args []any
	trimmedSearch := strings.TrimSpace(query.Query)
	if trimmedSearch != "" {
		tokens, err := tokenizeProfileQuery(trimmedSearch)
		if err != nil {
			return nil, err
		}
		ftsMatch := textsearch.FTSAndQuery(textsearch.FilterStopwords(tokens))
		sqlQuery.WriteString(`SELECT DISTINCT f.id, f.owner_id, f.agent_id, f.category, f.fact_key, f.fact_value, f.value_digest, f.status, f.origin,
			f.owner_verified, f.confidence, f.confidence_policy_version, f.conflicts_with_id,
			f.superseded_by_id, f.valid_from, f.valid_until, f.faded_at, f.created_at, f.updated_at, f.taint_source,
			f.sentence, f.sentence_lang, f.last_used_at
			FROM profile_fact_fts
			JOIN profile_fact f ON f.rowid = profile_fact_fts.rowid`)
		if len(entityIDs) > 0 {
			sqlQuery.WriteString(` JOIN profile_fact_entity fe ON fe.fact_id = f.id`)
		}
		sqlQuery.WriteString(` WHERE profile_fact_fts MATCH ? AND f.owner_id = ?`)
		args = append(args, ftsMatch, query.OwnerID)
	} else {
		sqlQuery.WriteString(`SELECT DISTINCT f.id, f.owner_id, f.agent_id, f.category, f.fact_key, f.fact_value, f.value_digest, f.status, f.origin,
			f.owner_verified, f.confidence, f.confidence_policy_version, f.conflicts_with_id,
			f.superseded_by_id, f.valid_from, f.valid_until, f.faded_at, f.created_at, f.updated_at, f.taint_source,
			f.sentence, f.sentence_lang, f.last_used_at
			FROM profile_fact f`)
		if len(entityIDs) > 0 {
			sqlQuery.WriteString(` JOIN profile_fact_entity fe ON fe.fact_id = f.id`)
		}
		sqlQuery.WriteString(` WHERE f.owner_id = ?`)
		args = append(args, query.OwnerID)
	}
	if len(entityIDs) > 0 {
		clause, entArgs := agentInClause("fe.entity_id", entityIDs)
		sqlQuery.WriteString(" AND " + clause)
		args = append(args, entArgs...)
	}
	if clause, agentArgs := agentInClause("f.agent_id", agents); clause != "" {
		sqlQuery.WriteString(" AND " + clause)
		args = append(args, agentArgs...)
	}
	if query.Category != "" {
		sqlQuery.WriteString(" AND f.category = ?")
		args = append(args, query.Category)
	}
	switch {
	case query.Status != "":
		sqlQuery.WriteString(" AND f.status = ?")
		args = append(args, query.Status)
	case hasExplicitAsOf:
		sqlQuery.WriteString(" AND f.status IN ('active','superseded','expired')")
	case query.IncludeHistory:
		sqlQuery.WriteString(" AND f.status != 'deleted'")
	default:
		sqlQuery.WriteString(" AND f.status = 'active'")
	}
	if query.VerifiedOnly {
		sqlQuery.WriteString(" AND f.owner_verified = 1")
	}
	if !query.IncludeFaded {
		sqlQuery.WriteString(" AND f.faded_at IS NULL")
	}
	if hasExplicitAsOf || !query.IncludeHistory {
		formatted := sqlite.FormatTime(asOf)
		sqlQuery.WriteString(` AND (f.valid_from IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', f.valid_from) <= strftime('%Y-%m-%dT%H:%M:%fZ', ?))`)
		sqlQuery.WriteString(` AND (f.valid_until IS NULL OR strftime('%Y-%m-%dT%H:%M:%fZ', f.valid_until) >= strftime('%Y-%m-%dT%H:%M:%fZ', ?))`)
		args = append(args, formatted, formatted)
	}
	sqlQuery.WriteString(" ORDER BY f.confidence DESC, f.updated_at DESC, f.id ASC")
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, sqlQuery.String(), args...)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("query temporal profile facts: %w", err))
	}
	defer func() { _ = rows.Close() }()
	out := make([]Fact, 0, min(query.Limit, 64))
	for rows.Next() {
		fact, err := scanProfileFact(rows)
		if err != nil {
			return nil, err
		}
		if (hasExplicitAsOf || !query.IncludeHistory) && !fact.ValidAt(asOf) {
			continue
		}
		out = append(out, fact)
		if len(out) >= query.Limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("query temporal profile facts: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) TimelineFacts(ctx context.Context, query *TimelineQuery) ([]Fact, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if query == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "timeline query must not be nil")
	}
	if strings.TrimSpace(query.OwnerID) == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	if query.Limit <= 0 || query.Limit > 1000 {
		return nil, fault.New(ErrorCodeInvalidArgument, "timeline limit is out of range")
	}
	hasSlot := strings.TrimSpace(query.Category) != "" && strings.TrimSpace(query.Key) != ""
	hasEntity := strings.TrimSpace(query.Entity) != ""
	if !hasSlot && !hasEntity {
		return nil, fault.New(ErrorCodeInvalidArgument, "timeline requires either category+key or entity")
	}
	agents := normalizeAgentFilter(query.AllowedAgents)
	var facts []Fact
	if hasEntity {
		entities, err := s.FindMatchingEntities(ctx, query.OwnerID, agents, query.Entity)
		if err != nil {
			return nil, err
		}
		if len(entities) == 0 {
			return []Fact{}, nil
		}
		entityIDs := make([]string, 0, len(entities))
		for i := range entities {
			entityIDs = append(entityIDs, entities[i].ID)
		}
		entClause, entArgs := agentInClause("fe.entity_id", entityIDs)
		sqlQuery := `SELECT DISTINCT f.id, f.owner_id, f.agent_id, f.category, f.fact_key, f.fact_value, f.value_digest, f.status, f.origin,
			f.owner_verified, f.confidence, f.confidence_policy_version, f.conflicts_with_id,
			f.superseded_by_id, f.valid_from, f.valid_until, f.faded_at, f.created_at, f.updated_at, f.taint_source,
			f.sentence, f.sentence_lang, f.last_used_at
			FROM profile_fact f
			JOIN profile_fact_entity fe ON fe.fact_id = f.id
			WHERE f.owner_id = ? AND f.status != 'deleted' AND ` + entClause
		args := append([]any{query.OwnerID}, entArgs...)
		if clause, agentArgs := agentInClause("f.agent_id", agents); clause != "" {
			sqlQuery += " AND " + clause
			args = append(args, agentArgs...)
		}
		rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, sqlQuery, args...)
		if err != nil {
			return nil, sqlite.Classify(fmt.Errorf("query entity timeline: %w", err))
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			fact, err := scanProfileFact(rows)
			if err != nil {
				return nil, err
			}
			facts = append(facts, fact)
		}
		if err := rows.Err(); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("query entity timeline: %w", err))
		}
	} else {
		if !validProfileCategory(query.Category) {
			return nil, fault.New(ErrorCodeProfileInvalid, "profile fact category is not valid")
		}
		normKey := normalizeFactKey(query.Key)
		sqlQuery := `SELECT ` + selectProfileFactColumns + `
			FROM profile_fact
			WHERE owner_id = ? AND category = ? AND status != 'deleted'`
		args := []any{query.OwnerID, query.Category}
		if clause, agentArgs := agentInClause("agent_id", agents); clause != "" {
			sqlQuery += " AND " + clause
			args = append(args, agentArgs...)
		}
		rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, sqlQuery, args...)
		if err != nil {
			return nil, sqlite.Classify(fmt.Errorf("query slot timeline: %w", err))
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			fact, err := scanProfileFact(rows)
			if err != nil {
				return nil, err
			}
			if fact.Key == query.Key || (normKey != "" && normalizeFactKey(fact.Key) == normKey) {
				facts = append(facts, fact)
			}
		}
		if err := rows.Err(); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("query slot timeline: %w", err))
		}
	}
	slices.SortFunc(facts, func(a, b Fact) int {
		aTime := a.CreatedAt
		if a.ValidFrom != nil {
			aTime = *a.ValidFrom
		}
		bTime := b.CreatedAt
		if b.ValidFrom != nil {
			bTime = *b.ValidFrom
		}
		if !aTime.Equal(bTime) {
			if aTime.Before(bTime) {
				return -1
			}
			return 1
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			if a.CreatedAt.Before(b.CreatedAt) {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if len(facts) > query.Limit {
		facts = facts[:query.Limit]
	}
	return facts, nil
}

func (s *SQLiteStore) FindRecentVerifiedPredecessors(ctx context.Context, ownerID string, activeIDs []string, since time.Time) (map[string]RecentPredecessor, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if len(activeIDs) == 0 {
		return map[string]RecentPredecessor{}, nil
	}
	clause, idArgs := agentInClause("superseded_by_id", activeIDs)
	args := append([]any{ownerID, StatusSuperseded, StatusActive}, idArgs...)
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT superseded_by_id, fact_value, valid_until, updated_at
		FROM profile_fact
		WHERE owner_id = ? AND status IN (?, ?) AND owner_verified = 1
			AND (taint_source IS NULL OR taint_source = '')
			AND `+clause+`
		ORDER BY updated_at DESC, id ASC`,
		args...,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("query recent verified predecessors: %w", err))
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]RecentPredecessor, len(activeIDs))
	for rows.Next() {
		var supID, val, updatedRaw string
		var validUntilRaw sql.NullString
		if err := rows.Scan(&supID, &val, &validUntilRaw, &updatedRaw); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan verified predecessor: %w", err))
		}
		if _, exists := out[supID]; exists {
			continue
		}
		closedAt, err := sqlite.ParseTime(updatedRaw)
		if err != nil {
			return nil, fmt.Errorf("parse predecessor timestamp: %w", err)
		}
		if validUntilRaw.Valid {
			if parsed, err := sqlite.ParseTime(validUntilRaw.String); err == nil {
				closedAt = parsed
			}
		}
		if closedAt.Before(since) {
			continue
		}
		out[supID] = RecentPredecessor{SupersededByID: supID, Value: val, ClosedAt: closedAt}
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("query recent verified predecessors: %w", err))
	}
	return out, nil
}

func (s *SQLiteStore) ListDistinctAgentIDs(ctx context.Context, ownerID string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT DISTINCT agent_id FROM (
			SELECT agent_id FROM profile_fact WHERE owner_id = ?
			UNION
			SELECT agent_id FROM profile_entity WHERE owner_id = ?
		) ORDER BY agent_id ASC`,
		ownerID, ownerID,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list distinct profile agent ids: %w", err))
	}
	defer func() { _ = rows.Close() }()
	var agents []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, sqlite.Classify(fmt.Errorf("scan distinct profile agent id: %w", err))
		}
		agents = append(agents, id)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("list distinct profile agent ids: %w", err))
	}
	return agents, nil
}

func (s *SQLiteStore) ResolveForgetTargets(ctx context.Context, req *ForgetRequest) (ForgetPreview, error) {
	if s == nil || s.db == nil {
		return ForgetPreview{}, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	if req == nil {
		return ForgetPreview{}, fault.New(ErrorCodeInvalidArgument, "forget request must not be nil")
	}
	agents := normalizeAgentFilter(req.AllowedAgents)
	targetIDs := req.FactIDs
	if len(targetIDs) == 0 && strings.TrimSpace(req.FactID) != "" {
		targetIDs = []string{strings.TrimSpace(req.FactID)}
	}
	if len(targetIDs) > 0 {
		ordered := slices.Clone(targetIDs)
		slices.Sort(ordered)
		ordered = slices.Compact(ordered)
		facts := make([]Fact, 0, len(ordered))
		for _, id := range ordered {
			fact, found, err := s.GetFact(ctx, id)
			if err != nil {
				return ForgetPreview{}, err
			}
			if !found || fact.OwnerID != req.OwnerID || (len(agents) > 0 && !slices.Contains(agents, fact.NormalizedAgentID())) {
				return ForgetPreview{}, fault.New(ErrorCodeProfileNotFound, "fact does not exist")
			}
			if fact.Status != StatusDeleted {
				facts = append(facts, fact)
			}
		}
		return ForgetPreview{Facts: facts}, nil
	}
	if strings.TrimSpace(req.Entity) != "" {
		entities, err := s.FindMatchingEntities(ctx, req.OwnerID, agents, req.Entity)
		if err != nil {
			return ForgetPreview{}, err
		}
		if len(entities) == 0 {
			return ForgetPreview{}, nil
		}
		entityIDs := make([]string, 0, len(entities))
		for i := range entities {
			entityIDs = append(entityIDs, entities[i].ID)
		}
		clause, entArgs := agentInClause("fe.entity_id", entityIDs)
		sqlQuery := `SELECT DISTINCT f.id, f.owner_id, f.agent_id, f.category, f.fact_key, f.fact_value, f.value_digest, f.status, f.origin,
			f.owner_verified, f.confidence, f.confidence_policy_version, f.conflicts_with_id,
			f.superseded_by_id, f.valid_from, f.valid_until, f.faded_at, f.created_at, f.updated_at, f.taint_source,
			f.sentence, f.sentence_lang, f.last_used_at
			FROM profile_fact f
			JOIN profile_fact_entity fe ON fe.fact_id = f.id
			WHERE f.owner_id = ? AND f.status != 'deleted' AND ` + clause
		args := append([]any{req.OwnerID}, entArgs...)
		if agentClause, agentArgs := agentInClause("f.agent_id", agents); agentClause != "" {
			sqlQuery += " AND " + agentClause
			args = append(args, agentArgs...)
		}
		sqlQuery += " ORDER BY f.id ASC"
		rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, sqlQuery, args...)
		if err != nil {
			return ForgetPreview{}, sqlite.Classify(fmt.Errorf("resolve entity forget facts: %w", err))
		}
		defer func() { _ = rows.Close() }()
		var facts []Fact
		for rows.Next() {
			fact, err := scanProfileFact(rows)
			if err != nil {
				return ForgetPreview{}, err
			}
			facts = append(facts, fact)
		}
		if err := rows.Err(); err != nil {
			return ForgetPreview{}, sqlite.Classify(fmt.Errorf("resolve entity forget facts: %w", err))
		}
		return ForgetPreview{Facts: facts, Entities: entities}, nil
	}
	if strings.TrimSpace(req.Topic) != "" {
		topicQuery := normalizeTopicQuery(req.Topic)
		if topicQuery == "" {
			return ForgetPreview{}, fault.New(ErrorCodeProfileInvalid, "forget topic carries no searchable terms")
		}
		sqlQuery := `SELECT ` + selectProfileFactColumns + ` FROM profile_fact WHERE owner_id = ? AND status != 'deleted'`
		args := []any{req.OwnerID}
		if clause, agentArgs := agentInClause("agent_id", agents); clause != "" {
			sqlQuery += " AND " + clause
			args = append(args, agentArgs...)
		}
		sqlQuery += " ORDER BY id ASC"
		rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, sqlQuery, args...)
		if err != nil {
			return ForgetPreview{}, sqlite.Classify(fmt.Errorf("resolve topic forget facts: %w", err))
		}
		defer func() { _ = rows.Close() }()
		var all []Fact
		for rows.Next() {
			fact, err := scanProfileFact(rows)
			if err != nil {
				return ForgetPreview{}, err
			}
			all = append(all, fact)
		}
		if err := rows.Err(); err != nil {
			return ForgetPreview{}, sqlite.Classify(fmt.Errorf("resolve topic forget facts: %w", err))
		}
		var matched []Fact
		for i := range all {
			links, err := s.ListFactEntities(ctx, all[i].ID)
			if err != nil {
				return ForgetPreview{}, err
			}
			names := make([]string, 0, len(links))
			for j := range links {
				names = append(names, links[j].CanonicalName)
			}
			if factMatchesTopicTokens(topicQuery, all[i].Category, all[i].Key, all[i].Value, names) {
				matched = append(matched, all[i])
			}
		}
		return ForgetPreview{Facts: matched}, nil
	}
	if strings.TrimSpace(req.Category) != "" {
		if !validProfileCategory(req.Category) {
			return ForgetPreview{}, fault.New(ErrorCodeProfileInvalid, "profile fact category is not valid")
		}
		sqlQuery := `SELECT ` + selectProfileFactColumns + ` FROM profile_fact WHERE owner_id = ? AND category = ? AND status != 'deleted'`
		args := []any{req.OwnerID, req.Category}
		if clause, agentArgs := agentInClause("agent_id", agents); clause != "" {
			sqlQuery += " AND " + clause
			args = append(args, agentArgs...)
		}
		sqlQuery += " ORDER BY id ASC"
		rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, sqlQuery, args...)
		if err != nil {
			return ForgetPreview{}, sqlite.Classify(fmt.Errorf("resolve category forget facts: %w", err))
		}
		defer func() { _ = rows.Close() }()
		normKey := normalizeFactKey(req.Key)
		var matched []Fact
		for rows.Next() {
			fact, err := scanProfileFact(rows)
			if err != nil {
				return ForgetPreview{}, err
			}
			if req.Key != "" && fact.Key != req.Key && (normKey == "" || normalizeFactKey(fact.Key) != normKey) {
				continue
			}
			matched = append(matched, fact)
		}
		if err := rows.Err(); err != nil {
			return ForgetPreview{}, sqlite.Classify(fmt.Errorf("resolve category forget facts: %w", err))
		}
		return ForgetPreview{Facts: matched}, nil
	}
	return ForgetPreview{}, fault.New(ErrorCodeInvalidArgument, "forget request requires id, entity, topic, or category")
}

func (s *SQLiteStore) FindDerivedEvidenceID(ctx context.Context, evidence *Evidence, factID string) string {
	if evidence != nil && strings.TrimSpace(evidence.ID) != "" {
		return evidence.ID
	}
	source := ""
	if evidence != nil {
		source = cmp.Or(evidence.SourceEventID, evidence.SourceDocID)
	}
	digestPrefix := ""
	if evidence != nil {
		digestPrefix = evidence.SourceDigest
		if len(digestPrefix) > 16 {
			digestPrefix = digestPrefix[:16]
		}
	}
	return factID + ":" + source + ":" + digestPrefix
}
