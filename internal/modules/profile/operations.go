package profile

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const forgetPreviewLineCap = 20

type OperationDeps struct {
	Service      *Service
	Scopes       RecallScopes
	Consolidator *Consolidator
	Now          func() time.Time
}

type Operations struct {
	service      *Service
	scopes       RecallScopes
	consolidator *Consolidator
	now          func() time.Time
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Service == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "profile operation deps need a service")
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	consolidator := deps.Consolidator
	if consolidator == nil && deps.Service.store != nil {
		var err error
		consolidator, err = NewConsolidator(&ConsolidatorDeps{
			Config:  Default(),
			Store:   deps.Service.store,
			Service: deps.Service,
			Scanner: deps.Service.scanner,
			Now:     now,
		})
		if err != nil {
			return nil, err
		}
	}
	return &Operations{service: deps.Service, scopes: deps.Scopes, consolidator: consolidator, now: now}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{now: time.Now}
}

func (o *Operations) Bindings() []operation.Binding {
	bindings := []operation.Binding{
		{ID: operationAccept, Handle: o.accept, Preview: o.previewAccept},
		{ID: operationConsolidate, Handle: o.consolidate},
		{ID: operationDate, Handle: o.date, Preview: o.previewDate},
		{ID: operationEntities, Handle: o.entities},
		{ID: operationForget, Handle: o.forget, Preview: o.previewForget},
		{ID: operationList, Handle: o.list},
		{ID: operationQuery, Handle: o.query},
		{ID: operationReject, Handle: o.reject, Preview: o.previewReject},
		{ID: operationReview, Handle: o.review},
		{ID: operationSet, Handle: o.set, Preview: o.previewSet},
		{ID: operationShow, Handle: o.show},
		{ID: operationTimeline, Handle: o.timeline},
	}
	for i := range bindings {
		handle, preview := bindings[i].Handle, bindings[i].Preview
		bindings[i].Handle = func(ctx context.Context, call *operation.Call) (operation.Result, error) {
			o.activateDue(ctx)
			return handle(ctx, call)
		}
		if preview != nil {
			bindings[i].Preview = func(ctx context.Context, call *operation.Call) (operation.Preview, error) {
				o.activateDue(ctx)
				return preview(ctx, call)
			}
		}
	}
	return bindings
}

// activateDue brings the facts up to date before a command looks at them, so a
// preview and its approval see the same state.
func (o *Operations) activateDue(ctx context.Context) {
	if o.service != nil && o.service.store != nil {
		o.service.store.activateBeforeRead(ctx, o.now().UTC())
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func usage(detail string) error {
	return operation.NewError(operation.ErrorCodeInputInvalid, detail)
}

func staleSet(detail string) error {
	return operation.NotPerformed(operation.ErrorCodePreviewStale, operation.NewError(operation.ErrorCodePreviewStale, detail))
}

func (o *Operations) ready(call *operation.Call, into any) error {
	if o.service == nil {
		return fault.New(ErrorCodeInvalidArgument, "the profile service is not available in this command")
	}
	if call == nil {
		return fault.New(ErrorCodeInvalidArgument, "call must not be nil")
	}
	return call.Decode(into)
}

func (o *Operations) readableScope(call *operation.Call, requestedAgent string) ([]string, error) {
	reqAgent := strings.TrimSpace(requestedAgent)
	if call.Caller.Surface != operation.SurfaceAgent {
		if reqAgent != "" {
			return []string{reqAgent}, nil
		}
		return nil, nil
	}
	callerAgent := normalizeAgentID(call.Caller.AgentID)
	var allowed []string
	if o.scopes != nil {
		scope, known := o.scopes.RecallScope(callerAgent)
		if !known || len(scope) == 0 {
			return nil, fault.New(ErrorCodeProfileInvalid, "the calling persona is not registered")
		}
		allowed = scope
	} else {
		allowed = []string{callerAgent}
	}
	if reqAgent != "" {
		if !agentInScope(reqAgent, allowed) {
			return nil, fault.New(ErrorCodeProfileInvalid, "requested persona is outside the calling persona scope")
		}
		return []string{reqAgent}, nil
	}
	return allowed, nil
}

func (o *Operations) writeAgent(call *operation.Call) (string, error) {
	if call.Caller.Surface != operation.SurfaceAgent {
		return DefaultAgentID, nil
	}
	callerAgent := normalizeAgentID(call.Caller.AgentID)
	if o.scopes != nil {
		scope, known := o.scopes.RecallScope(callerAgent)
		if !known || len(scope) == 0 {
			return "", fault.New(ErrorCodeProfileInvalid, "the calling persona is not registered")
		}
	}
	return callerAgent, nil
}

func textResult(lines ...string) (operation.Result, error) {
	return operation.JSONResult(map[string]any{"text": strings.Join(lines, "\n")})
}

func verifiedMark(verified bool) string {
	if verified {
		return " verified"
	}
	return ""
}

func parseRFC3339Param(field, raw string, dst **time.Time) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		*dst = nil
		return nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return usage(field + " must be RFC3339")
	}
	u := parsed.UTC()
	*dst = &u
	return nil
}

func factDigest(fact *Fact) string {
	if fact == nil {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{
		fact.ID, fact.NormalizedAgentID(), fact.Category, fact.Key, fact.Status, fact.ValueDigest,
		fact.Origin, strconv.FormatBool(fact.OwnerVerified), fact.TaintSource,
		formatExpiryUTC(fact.ValidFrom), formatExpiryUTC(fact.ValidUntil), fact.SupersededByID, formatExpiryUTC(fact.FadedAt),
	}, "|")))
	return hex.EncodeToString(sum[:])
}

type factRow struct {
	ID            string  `json:"id"`
	Agent         string  `json:"agent"`
	Category      string  `json:"category"`
	Key           string  `json:"key"`
	Value         string  `json:"value"`
	Status        string  `json:"status"`
	ValidFrom     string  `json:"valid_from,omitempty"`
	ValidUntil    string  `json:"valid_until,omitempty"`
	SupersededBy  string  `json:"superseded_by,omitempty"`
	Confidence    float64 `json:"confidence"`
	Origin        string  `json:"origin"`
	Verified      bool    `json:"verified"`
	Faded         bool    `json:"faded"`
	TaintSource   string  `json:"taint_source,omitempty"`
	ConflictsWith string  `json:"conflicts_with,omitempty"`
	CreatedAt     string  `json:"created_at,omitempty"`
}

func rowOf(fact *Fact) factRow {
	if fact == nil {
		return factRow{}
	}
	row := factRow{
		ID: fact.ID, Agent: fact.NormalizedAgentID(), Category: fact.Category, Key: fact.Key, Value: fact.Value, Status: fact.Status,
		SupersededBy: fact.SupersededByID,
		Confidence:   normalizeVerifiedConfidence(fact.OwnerVerified, fact.Confidence), Origin: fact.Origin, Verified: fact.OwnerVerified,
		Faded: fact.FadedAt != nil, TaintSource: fact.TaintSource, ConflictsWith: fact.ConflictsWithID,
		CreatedAt: fact.CreatedAt.UTC().Format(time.RFC3339),
	}
	if fact.ValidFrom != nil {
		row.ValidFrom = fact.ValidFrom.UTC().Format(time.RFC3339)
	}
	if fact.ValidUntil != nil {
		row.ValidUntil = fact.ValidUntil.UTC().Format(time.RFC3339)
	}
	return row
}

type listInput struct {
	Category       string `json:"category"`
	Status         string `json:"status"`
	Agent          string `json:"agent"`
	Entity         string `json:"entity"`
	AsOf           string `json:"as_of"`
	IncludeHistory bool   `json:"include_history"`
	IncludeFaded   bool   `json:"include_faded"`
	Limit          int    `json:"limit"`
}

func (o *Operations) list(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in listInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	scope, err := o.readableScope(call, in.Agent)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var asOf *time.Time
	if err := parseRFC3339Param("as_of", in.AsOf, &asOf); err != nil {
		return operation.Result{}, err
	}
	limit := in.Limit
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > maxListLimit {
		return operation.Result{}, usage("limit must be between 1 and 500")
	}
	var facts []Fact
	if asOf != nil || strings.TrimSpace(in.Entity) != "" || in.IncludeHistory || in.IncludeFaded {
		facts, err = o.service.QueryFacts(ctx, &TemporalQuery{
			OwnerID:        principal.OwnerID,
			AllowedAgents:  scope,
			Category:       in.Category,
			Status:         in.Status,
			Entity:         in.Entity,
			AsOf:           asOf,
			IncludeHistory: in.IncludeHistory || in.Status != "",
			IncludeFaded:   in.IncludeFaded || in.Status != "",
			Limit:          limit,
		}, o.now().UTC())
	} else {
		facts, err = o.service.ListFactsScoped(ctx, principal.OwnerID, scope, in.Status, in.Category, limit)
	}
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]factRow, 0, len(facts))
	for i := range facts {
		rows = append(rows, rowOf(&facts[i]))
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

type queryInput struct {
	Query          string `json:"query"`
	Entity         string `json:"entity"`
	Category       string `json:"category"`
	AsOf           string `json:"as_of"`
	IncludeHistory bool   `json:"include_history"`
	IncludeFaded   bool   `json:"include_faded"`
	Limit          int    `json:"limit"`
}

func (o *Operations) query(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in queryInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	scope, err := o.readableScope(call, "")
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var asOf *time.Time
	if err := parseRFC3339Param("as_of", in.AsOf, &asOf); err != nil {
		return operation.Result{}, err
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	facts, err := o.service.QueryFacts(ctx, &TemporalQuery{
		OwnerID:        principal.OwnerID,
		AllowedAgents:  scope,
		Category:       in.Category,
		Query:          in.Query,
		Entity:         in.Entity,
		AsOf:           asOf,
		IncludeHistory: in.IncludeHistory,
		IncludeFaded:   in.IncludeFaded,
		Limit:          limit,
	}, o.now().UTC())
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]factRow, 0, len(facts))
	for i := range facts {
		rows = append(rows, rowOf(&facts[i]))
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

type timelineInput struct {
	Category string `json:"category"`
	Key      string `json:"key"`
	Entity   string `json:"entity"`
	Limit    int    `json:"limit"`
}

func (o *Operations) timeline(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in timelineInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	hasSlot := strings.TrimSpace(in.Category) != "" && strings.TrimSpace(in.Key) != ""
	hasEntity := strings.TrimSpace(in.Entity) != ""
	if !hasSlot && !hasEntity {
		return operation.Result{}, usage("provide either category and key, or entity")
	}
	scope, err := o.readableScope(call, "")
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	facts, err := o.service.Timeline(ctx, &TimelineQuery{
		OwnerID:       principal.OwnerID,
		AllowedAgents: scope,
		Category:      in.Category,
		Key:           in.Key,
		Entity:        in.Entity,
		Limit:         limit,
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]factRow, 0, len(facts))
	for i := range facts {
		rows = append(rows, rowOf(&facts[i]))
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

type entitiesInput struct {
	Kind  string `json:"kind"`
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

type entityRow struct {
	ID                  string   `json:"id"`
	Agent               string   `json:"agent"`
	Kind                string   `json:"kind"`
	Name                string   `json:"name"`
	Aliases             []string `json:"aliases"`
	Summary             string   `json:"summary,omitempty"`
	FactCount           int      `json:"fact_count"`
	UnverifiedFactCount int      `json:"unverified_fact_count"`
	TaintSource         string   `json:"taint_source,omitempty"`
}

func (o *Operations) entities(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in entitiesInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	scope, err := o.readableScope(call, "")
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	list, err := o.service.ListEntities(ctx, principal.OwnerID, scope, in.Kind, in.Query, limit)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]entityRow, 0, len(list))
	for i := range list {
		item := &list[i]
		aliases := item.Aliases
		if aliases == nil {
			aliases = []string{}
		}
		rows = append(rows, entityRow{
			ID:                  item.ID,
			Agent:               item.AgentID,
			Kind:                item.Kind,
			Name:                item.CanonicalName,
			Aliases:             aliases,
			Summary:             item.Summary,
			FactCount:           item.FactCount,
			UnverifiedFactCount: item.UnverifiedFactCount,
			TaintSource:         item.TaintSource,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

type factInput struct {
	ID        string `json:"id"`
	Supersede bool   `json:"supersede"`
}

type shownFact struct {
	factRow
	Created  string   `json:"created"`
	FadedAt  string   `json:"faded_at,omitempty"`
	Entities []string `json:"entities"`
	Evidence []string `json:"evidence"`
}

func (o *Operations) show(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in factInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	scope, err := o.readableScope(call, "")
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	fact, err := o.service.GetFactScoped(ctx, principal.OwnerID, scope, in.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	evidence, err := o.service.EvidenceFor(ctx, fact.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	shown := shownFact{
		factRow:  rowOf(&fact),
		Created:  fact.CreatedAt.UTC().Format(time.RFC3339),
		Entities: make([]string, 0, len(fact.Entities)),
		Evidence: make([]string, 0, len(evidence)),
	}
	if fact.FadedAt != nil {
		shown.FadedAt = fact.FadedAt.UTC().Format(time.RFC3339)
	}
	for i := range fact.Entities {
		e := &fact.Entities[i]
		shown.Entities = append(shown.Entities, fmt.Sprintf("%s:%s (%s)", e.Kind, e.CanonicalName, e.Role))
	}
	for i := range evidence {
		item := &evidence[i]
		if item.SourceEventID != "" {
			shown.Evidence = append(shown.Evidence, fmt.Sprintf("event=%s model=%s/%s prompt=%s",
				item.SourceEventID, item.Provider, item.Model, item.PromptVersion))
		} else {
			shown.Evidence = append(shown.Evidence, fmt.Sprintf("doc=%s model=%s/%s prompt=%s",
				item.SourceDocID, item.Provider, item.Model, item.PromptVersion))
		}
	}
	return operation.JSONResult(shown)
}

type reviewRow struct {
	State         string  `json:"state"`
	ID            string  `json:"id"`
	Category      string  `json:"category"`
	Key           string  `json:"key"`
	Value         string  `json:"value"`
	Origin        string  `json:"origin"`
	Confidence    float64 `json:"confidence"`
	ConflictsWith string  `json:"conflicts_with,omitempty"`
	TaintSource   string  `json:"taint_source,omitempty"`
}

func reviewRowOf(state string, fact *Fact) reviewRow {
	if fact == nil {
		return reviewRow{}
	}
	return reviewRow{
		State: state, ID: fact.ID, Category: fact.Category, Key: fact.Key, Value: fact.Value,
		Origin: fact.Origin, Confidence: normalizeVerifiedConfidence(fact.OwnerVerified, fact.Confidence), ConflictsWith: fact.ConflictsWithID, TaintSource: fact.TaintSource,
	}
}

type reviewInput struct {
	Agent string `json:"agent"`
}

func (o *Operations) review(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in reviewInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	scope, err := o.readableScope(call, in.Agent)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	candidates, err := o.service.ListFactsScoped(ctx, principal.OwnerID, scope, StatusCandidate, "", reviewedFactsCap)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	actives, err := o.service.ListFactsScoped(ctx, principal.OwnerID, scope, StatusActive, "", reviewedFactsCap)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	plans, err := o.service.ListFactsScoped(ctx, principal.OwnerID, scope, StatusScheduled, "", reviewedFactsCap)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	actives = append(actives, plans...)
	var conflicted, plain, unverified []reviewRow
	for i := range candidates {
		fact := &candidates[i]
		if fact.ConflictsWithID != "" {
			conflicted = append(conflicted, reviewRowOf("conflict", fact))
		} else {
			plain = append(plain, reviewRowOf("candidate", fact))
		}
	}
	for i := range actives {
		if !actives[i].OwnerVerified {
			unverified = append(unverified, reviewRowOf("unverified", &actives[i]))
		}
	}
	rows := append(append(conflicted, plain...), unverified...)
	if rows == nil {
		rows = []reviewRow{}
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func sortedSlotActives(actives []Fact) []Fact {
	if len(actives) <= 1 {
		return slices.Clone(actives)
	}
	ordered := slices.Clone(actives)
	slices.SortFunc(ordered, func(a, b Fact) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return ordered
}

func hasOtherSlotActive(targetID string, actives []Fact) bool {
	for i := range actives {
		if actives[i].ID != targetID {
			return true
		}
	}
	return false
}

func writeDigestPart(h hash.Hash, part string) {
	_, _ = fmt.Fprintf(h, "%d:%s\x00", len(part), part)
}

func taintDisplay(source string) string {
	if strings.TrimSpace(source) == "" {
		return "none"
	}
	return turn.NeutralizeUntrustedMarkers(source)
}

func writePlanDigest(h hash.Hash, plans []Fact) {
	writeDigestPart(h, strconv.Itoa(len(plans)))
	for i := range plans {
		writeDigestPart(h, factDigest(&plans[i]))
		writeDigestPart(h, formatExpiryUTC(plans[i].ValidFrom))
		writeDigestPart(h, formatExpiryUTC(plans[i].ValidUntil))
	}
}

func acceptDigest(fact *Fact, actives, plans []Fact, entities []EntityLink, supersede bool) string {
	if fact == nil {
		return ""
	}
	h := sha256.New()
	writeDigestPart(h, factDigest(fact))
	writeDigestPart(h, formatExpiryUTC(fact.ValidFrom))
	writeDigestPart(h, formatExpiryUTC(fact.ValidUntil))
	writeDigestPart(h, strconv.FormatBool(supersede))
	writeDigestPart(h, strconv.Itoa(len(entities)))
	for i := range entities {
		writeDigestPart(h, entities[i].EntityID)
		writeDigestPart(h, entities[i].Kind)
		writeDigestPart(h, entities[i].CanonicalName)
		writeDigestPart(h, entities[i].Role)
	}
	ordered := sortedSlotActives(actives)
	writeDigestPart(h, strconv.Itoa(len(ordered)))
	for i := range ordered {
		writeDigestPart(h, ordered[i].ID)
		writeDigestPart(h, ordered[i].ValueDigest)
		writeDigestPart(h, strconv.FormatBool(ordered[i].OwnerVerified))
		writeDigestPart(h, formatExpiryUTC(ordered[i].ValidUntil))
	}
	writePlanDigest(h, plans)
	return hex.EncodeToString(h.Sum(nil))
}

func formatEntityLinkSummary(entities []EntityLink) string {
	if len(entities) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(entities))
	for i := range entities {
		parts = append(parts, entities[i].Kind+":"+turn.NeutralizeUntrustedMarkers(entities[i].CanonicalName))
	}
	return strings.Join(parts, ", ")
}

func factLine(fact *Fact) string {
	return fact.ID + ": " + turn.NeutralizeUntrustedMarkers(fact.Key) + " = " + turn.NeutralizeUntrustedMarkers(fact.Value)
}

// returningLines names the values that hold again at once when others are
// removed or stop holding.
func (o *Operations) returningLines(ctx context.Context, facts []Fact) ([]string, error) {
	if o.service.store == nil {
		return nil, nil
	}
	again, err := o.service.store.returning(ctx, facts, o.now().UTC())
	if err != nil {
		return nil, err
	}
	lines := make([]string, 0, len(again))
	for i := range again {
		lines = append(lines, "Holds again at once: "+factLine(&again[i]))
	}
	return lines, nil
}

// behindLines names what holds again after a temporary value that outlasts the
// one it replaces.
func (o *Operations) behindLines(ctx context.Context, actives []Fact, id string, until *time.Time) ([]string, error) {
	now := o.now().UTC()
	if o.service.store == nil || until == nil || !until.After(now) {
		return nil, nil
	}
	var lines []string
	for i := range actives {
		if actives[i].ID == id || returnsAfter(&actives[i], until) {
			continue
		}
		next, err := o.service.store.resumptionOf(ctx, actives[i].ID)
		if err != nil {
			return nil, err
		}
		again, _, found, err := o.service.store.findContinuation(ctx, next, *until, nil)
		if err != nil {
			return nil, err
		}
		if found {
			lines = append(lines, "Holds again after "+formatExpiryUTC(until)+": "+factLine(&again))
		}
	}
	return lines, nil
}

// beforeLast puts lines ahead of the closing sentence of a card.
func beforeLast(card, lines []string) []string {
	if len(card) == 0 {
		return lines
	}
	return slices.Insert(card, len(card)-1, lines...)
}

// returnsAfter reports whether a value holds again once a new one has ended.
func returnsAfter(active *Fact, until *time.Time) bool {
	return until != nil && (active.ValidUntil == nil || active.ValidUntil.After(*until))
}

// closingLine says whether a new value replaces the current one for good or
// only until it ends itself.
func closingLine(active *Fact, until *time.Time) string {
	if returnsAfter(active, until) {
		return "Holds again after " + formatExpiryUTC(until) + ": " + factLine(active)
	}
	return "Supersedes active fact " + factLine(active)
}

// planLines says what storing a value does to the dates around it: what stays
// until it starts, which plans it replaces and which remain.
func planLines(id, valueDigest string, validFrom, validUntil *time.Time, actives, plans []Fact, now time.Time) []string {
	var lines []string
	later := startsLater(validFrom, now)
	if later {
		lines = append(lines, "Takes effect on "+formatExpiryUTC(validFrom)+".")
		ordered := sortedSlotActives(actives)
		for i := range ordered {
			label := "Stays in force until then: "
			if returnsAfter(&ordered[i], validUntil) {
				label = "Stays in force until then and holds again after " + formatExpiryUTC(validUntil) + ": "
			}
			lines = append(lines, label+factLine(&ordered[i]))
		}
	}
	first := true
	for i := range plans {
		if plans[i].ID == id {
			first = false
			continue
		}
		replaced := first && plans[i].ValueDigest == valueDigest
		if later {
			replaced = replacedBy(&plans[i], valueDigest, *validFrom)
		}
		first = false
		verb := "Keeps"
		if replaced {
			verb = "Replaces"
		}
		lines = append(lines, verb+" the change planned for "+formatExpiryUTC(plans[i].ValidFrom)+": "+factLine(&plans[i]))
	}
	return lines
}

func acceptPreviewLines(fact *Fact, actives, plans []Fact, supersede bool, now time.Time) []string {
	if fact == nil {
		return nil
	}
	lines := []string{
		"Fact: " + fact.ID,
		"Category: " + fact.Category,
		"Key: " + turn.NeutralizeUntrustedMarkers(fact.Key),
		"Value: " + turn.NeutralizeUntrustedMarkers(fact.Value),
		"Origin: " + fact.Origin,
		"Valid from: " + cmp.Or(formatExpiryUTC(fact.ValidFrom), "none"),
		"Valid until: " + cmp.Or(formatExpiryUTC(fact.ValidUntil), "none"),
		"Entities: " + formatEntityLinkSummary(fact.Entities),
		"Supersede: " + strconv.FormatBool(supersede),
		"Taint source: " + taintDisplay(fact.TaintSource),
	}
	if !isHistoricalInterval(fact.ValidUntil, now) {
		if !startsLater(fact.ValidFrom, now) {
			ordered := sortedSlotActives(actives)
			for i := range ordered {
				if ordered[i].ID != fact.ID {
					lines = append(lines, closingLine(&ordered[i], fact.ValidUntil))
				}
			}
		}
		lines = append(lines, planLines(fact.ID, fact.ValueDigest, fact.ValidFrom, fact.ValidUntil, actives, plans, now)...)
	}
	lines = append(lines, "Accepting marks this fact owner-verified for every owner turn and clears its taint source.")
	return lines
}

func (o *Operations) previewAccept(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in factInput
	if err := o.ready(call, &in); err != nil {
		return operation.Preview{}, err
	}
	scope, err := o.readableScope(call, "")
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	fact, err := o.service.GetFactScoped(ctx, principal.OwnerID, scope, in.ID)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if fact.Status == StatusDeleted || fact.Status == StatusSuperseded {
		return operation.Preview{}, moduleFailure(fault.New(ErrorCodeProfileConflict, "deleted or superseded facts cannot be accepted"))
	}
	actives, err := o.service.matchingSlotActivesScoped(ctx, principal.OwnerID, fact.NormalizedAgentID(), fact.Category, fact.Key)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	now := o.now().UTC()
	plans, err := o.service.Plans(ctx, principal.OwnerID, fact.NormalizedAgentID(), fact.Category, fact.Key)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	historical := isHistoricalInterval(fact.ValidUntil, now)
	if !historical && !startsLater(fact.ValidFrom, now) {
		for i := range actives {
			if actives[i].ID != fact.ID && actives[i].OwnerVerified && !in.Supersede {
				return operation.Preview{}, moduleFailure(fault.New(ErrorCodeProfileConflict, "an owner-verified fact already holds this slot"))
			}
		}
	}
	digest := acceptDigest(&fact, actives, plans, fact.Entities, in.Supersede)
	behind, err := o.behindLines(ctx, actives, fact.ID, fact.ValidUntil)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	switch call.Caller.Surface {
	case operation.SurfaceAgent:
		if fact.Status == StatusActive && fact.OwnerVerified && fact.TaintSource == "" && !hasOtherSlotActive(fact.ID, actives) {
			return operation.Preview{Lines: []string{"fact is already owner-verified"}, Digest: digest, Empty: true}, nil
		}
		return operation.Preview{Lines: beforeLast(acceptPreviewLines(&fact, actives, plans, in.Supersede, now), behind), Digest: digest}, nil
	case operation.SurfaceCLI, operation.SurfaceChat:
		if fact.TaintSource == "" {
			return operation.Preview{Digest: digest, Direct: true}, nil
		}
		return operation.Preview{Lines: beforeLast(acceptPreviewLines(&fact, actives, plans, in.Supersede, now), behind), Digest: digest}, nil
	default:
		return operation.Preview{}, operation.NewError(operation.ErrorCodeNotExposed, "operation: this surface cannot accept a fact")
	}
}

func (o *Operations) accept(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in factInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	if call.Caller.Surface != operation.SurfaceAgent && call.Caller.Surface != operation.SurfaceCLI && call.Caller.Surface != operation.SurfaceChat {
		return operation.Result{}, operation.NewError(operation.ErrorCodeNotExposed, "operation: this surface cannot accept a fact")
	}
	scope, err := o.readableScope(call, "")
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var committedFact Fact
	var didCommit bool
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		current, err := o.service.GetFactScoped(txCtx, principal.OwnerID, scope, in.ID)
		if err != nil {
			return operation.Result{}, err
		}
		actives, err := o.service.matchingSlotActivesScoped(txCtx, principal.OwnerID, current.NormalizedAgentID(), current.Category, current.Key)
		if err != nil {
			return operation.Result{}, err
		}
		plans, err := o.service.Plans(txCtx, principal.OwnerID, current.NormalizedAgentID(), current.Category, current.Key)
		if err != nil {
			return operation.Result{}, err
		}
		currentDigest := acceptDigest(&current, actives, plans, current.Entities, in.Supersede)
		switch call.Caller.Surface {
		case operation.SurfaceAgent:
			if call.PreviewDigest == "" {
				return operation.Result{}, staleSet("no preview binds this call")
			}
			if currentDigest != call.PreviewDigest {
				return operation.Result{}, staleSet("the fact changed after the preview")
			}
		case operation.SurfaceCLI, operation.SurfaceChat:
			if current.TaintSource != "" {
				if call.Confirmation == "" {
					return operation.Result{}, operation.NewError(operation.ErrorCodeConfirmation, "accepting a tainted fact requires the preview confirmation code")
				}
				if call.PreviewDigest == "" || currentDigest != call.PreviewDigest {
					return operation.Result{}, staleSet("the fact changed after the preview")
				}
			}
		}
		fact, err := o.service.AcceptFactWithOptions(txCtx, principal.OwnerID, scope, in.ID, in.Supersede, o.now().UTC())
		if err != nil {
			return operation.Result{}, err
		}
		committedFact = fact
		o.service.AfterCommit(txCtx, func() { didCommit = true })
		return operation.JSONResult(map[string]any{
			"accepted": fact.ID, "category": fact.Category, "key": fact.Key, "value": fact.Value, "origin": fact.Origin,
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	if didCommit {
		o.service.EmbedFactBestEffort(ctx, &committedFact)
	}
	return result, nil
}

type dateInput struct {
	ID              string `json:"id"`
	ValidFrom       string `json:"valid_from"`
	ValidUntil      string `json:"valid_until"`
	ClearValidFrom  bool   `json:"clear_valid_from"`
	ClearValidUntil bool   `json:"clear_valid_until"`
	Supersede       bool   `json:"supersede"`
}

func (o *Operations) parseDateInput(call *operation.Call) (*DateFactInput, error) {
	var in dateInput
	if err := o.ready(call, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.ID) == "" {
		return nil, usage("id must not be empty")
	}
	if in.ValidFrom != "" && in.ClearValidFrom {
		return nil, usage("valid_from and clear_valid_from are mutually exclusive")
	}
	if in.ValidUntil != "" && in.ClearValidUntil {
		return nil, usage("valid_until and clear_valid_until are mutually exclusive")
	}
	if in.ValidFrom == "" && in.ValidUntil == "" && !in.ClearValidFrom && !in.ClearValidUntil {
		return nil, usage("provide valid_from, valid_until, clear_valid_from, or clear_valid_until")
	}
	var validFrom, validUntil *time.Time
	if err := parseRFC3339Param("valid_from", in.ValidFrom, &validFrom); err != nil {
		return nil, err
	}
	if err := parseRFC3339Param("valid_until", in.ValidUntil, &validUntil); err != nil {
		return nil, err
	}
	if validFrom != nil && validUntil != nil && !validFrom.Before(*validUntil) {
		return nil, usage("valid_from must be before valid_until")
	}
	scope, err := o.readableScope(call, "")
	if err != nil {
		return nil, moduleFailure(err)
	}
	return &DateFactInput{
		OwnerID:         principal.OwnerID,
		AllowedAgents:   scope,
		FactID:          in.ID,
		ValidFrom:       validFrom,
		ValidUntil:      validUntil,
		ClearValidFrom:  in.ClearValidFrom,
		ClearValidUntil: in.ClearValidUntil,
		Supersede:       in.Supersede,
	}, nil
}

func datePreviewDigest(fact *Fact, in *DateFactInput) string {
	h := sha256.New()
	writeDigestPart(h, factDigest(fact))
	writeDigestPart(h, formatExpiryUTC(in.ValidFrom))
	writeDigestPart(h, formatExpiryUTC(in.ValidUntil))
	writeDigestPart(h, strconv.FormatBool(in.ClearValidFrom))
	writeDigestPart(h, strconv.FormatBool(in.ClearValidUntil))
	writeDigestPart(h, strconv.FormatBool(in.Supersede))
	return hex.EncodeToString(h.Sum(nil))
}

func (o *Operations) previewDate(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	in, err := o.parseDateInput(call)
	if err != nil {
		return operation.Preview{}, err
	}
	fact, err := o.service.GetFactScoped(ctx, in.OwnerID, in.AllowedAgents, in.FactID)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if !datable(fact.Status) {
		return operation.Preview{}, moduleFailure(fault.New(ErrorCodeProfileConflict, errNotDatable))
	}
	nextFrom := fact.ValidFrom
	if in.ClearValidFrom {
		nextFrom = nil
	} else if in.ValidFrom != nil {
		nextFrom = in.ValidFrom
	}
	nextUntil := fact.ValidUntil
	if in.ClearValidUntil {
		nextUntil = nil
	} else if in.ValidUntil != nil {
		nextUntil = in.ValidUntil
	}
	if nextFrom != nil && nextUntil != nil && !nextFrom.Before(*nextUntil) {
		return operation.Preview{}, usage("valid_from must be before valid_until")
	}
	digest := datePreviewDigest(&fact, in)
	switch call.Caller.Surface {
	case operation.SurfaceCLI, operation.SurfaceChat:
		return operation.Preview{Digest: digest, Direct: true}, nil
	case operation.SurfaceAgent:
		lines := []string{
			fmt.Sprintf("Update validity of %s (%s/%s = %s)", fact.ID, fact.Category, turn.NeutralizeUntrustedMarkers(fact.Key), turn.NeutralizeUntrustedMarkers(fact.Value)),
			"Valid from: " + cmp.Or(formatExpiryUTC(nextFrom), "none"),
			"Valid until: " + cmp.Or(formatExpiryUTC(nextUntil), "none"),
			"Approving updates validity dates and marks this fact owner-verified.",
		}
		if fact.Status == StatusActive && statusFor(nextFrom, nextUntil, o.now().UTC()) != StatusActive {
			returning, err := o.returningLines(ctx, []Fact{fact})
			if err != nil {
				return operation.Preview{}, moduleFailure(err)
			}
			lines = beforeLast(lines, returning)
		}
		return operation.Preview{Lines: lines, Digest: digest}, nil
	default:
		return operation.Preview{}, operation.NewError(operation.ErrorCodeNotExposed, "operation: this surface cannot date a fact")
	}
}

func (o *Operations) date(ctx context.Context, call *operation.Call) (operation.Result, error) {
	in, err := o.parseDateInput(call)
	if err != nil {
		return operation.Result{}, err
	}
	var committedFact Fact
	var didCommit bool
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		if call.Caller.Surface == operation.SurfaceAgent {
			if call.PreviewDigest == "" {
				return operation.Result{}, staleSet("no preview binds this call")
			}
			current, err := o.service.GetFactScoped(txCtx, in.OwnerID, in.AllowedAgents, in.FactID)
			if err != nil {
				return operation.Result{}, err
			}
			if datePreviewDigest(&current, in) != call.PreviewDigest {
				return operation.Result{}, staleSet("the fact changed after the preview")
			}
		}
		updated, err := o.service.DateFact(txCtx, in, o.now().UTC())
		if err != nil {
			return operation.Result{}, err
		}
		committedFact = updated
		o.service.AfterCommit(txCtx, func() { didCommit = true })
		return operation.JSONResult(map[string]any{
			"id":          updated.ID,
			"status":      updated.Status,
			"valid_from":  formatExpiryUTC(updated.ValidFrom),
			"valid_until": formatExpiryUTC(updated.ValidUntil),
			"verified":    updated.OwnerVerified,
		})
	})
	if err != nil {
		return result, moduleFailure(err)
	}
	if didCommit {
		o.service.EmbedFactBestEffort(ctx, &committedFact)
	}
	return result, nil
}

type factTargetsInput struct {
	ID  string   `json:"id"`
	IDs []string `json:"ids"`
}

func resolveFactTargets(in factTargetsInput) ([]string, error) {
	hasID := in.ID != ""
	hasIDs := in.IDs != nil
	if !hasID && !hasIDs {
		return nil, usage("provide either id or ids")
	}
	if hasID && hasIDs {
		return nil, usage("id and ids are mutually exclusive")
	}
	if hasID {
		if strings.TrimSpace(in.ID) == "" {
			return nil, usage("id must not be empty")
		}
		return []string{in.ID}, nil
	}
	if len(in.IDs) == 0 {
		return nil, usage("ids must not be empty")
	}
	if len(in.IDs) > maxBatchFactIDs {
		return nil, usage(fmt.Sprintf("ids must contain at most %d items", maxBatchFactIDs))
	}
	seen := make(map[string]bool, len(in.IDs))
	out := make([]string, 0, len(in.IDs))
	for _, id := range in.IDs {
		if strings.TrimSpace(id) == "" {
			return nil, usage("ids must not contain empty values")
		}
		if seen[id] {
			return nil, usage("ids must not contain duplicate values")
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

func (o *Operations) loadTargetFacts(ctx context.Context, scope, ids []string) ([]Fact, error) {
	facts := make([]Fact, 0, len(ids))
	for _, id := range ids {
		fact, err := o.service.GetFactScoped(ctx, principal.OwnerID, scope, id)
		if err != nil {
			return nil, err
		}
		facts = append(facts, fact)
	}
	return facts, nil
}

func sortedFactsByID(facts []Fact) []Fact {
	ordered := slices.Clone(facts)
	slices.SortFunc(ordered, func(a, b Fact) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return ordered
}

func batchFactDigest(facts []Fact) string {
	ordered := sortedFactsByID(facts)
	h := sha256.New()
	writeDigestPart(h, strconv.Itoa(len(ordered)))
	for i := range ordered {
		writeDigestPart(h, factDigest(&ordered[i]))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func rejectPreviewLines(facts []Fact) []string {
	heading := "would reject 1 profile fact"
	if len(facts) != 1 {
		heading = fmt.Sprintf("would reject %d profile facts", len(facts))
	}
	lines := make([]string, 0, len(facts)+2)
	lines = append(lines, heading)
	for i := range facts {
		fact := &facts[i]
		lines = append(lines, fmt.Sprintf("%s %s/%s = %s status=%s origin=%s%s",
			fact.ID, fact.Category, turn.QuoteUntrustedName(fact.Key), turn.QuoteUntrustedName(fact.Value),
			fact.Status, fact.Origin, verifiedMark(fact.OwnerVerified)))
	}
	lines = append(lines, "rejected facts are no longer injected into owner turns")
	return lines
}

func (o *Operations) previewReject(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in factTargetsInput
	if err := o.ready(call, &in); err != nil {
		return operation.Preview{}, err
	}
	ids, err := resolveFactTargets(in)
	if err != nil {
		return operation.Preview{}, err
	}
	scope, err := o.readableScope(call, "")
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	facts, err := o.loadTargetFacts(ctx, scope, ids)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	digest := batchFactDigest(facts)
	switch call.Caller.Surface {
	case operation.SurfaceCLI, operation.SurfaceChat:
		return operation.Preview{Digest: digest, Direct: true}, nil
	case operation.SurfaceAgent:
		ordered := sortedFactsByID(facts)
		actionable := make([]Fact, 0, len(ordered))
		for i := range ordered {
			if ordered[i].Status != StatusRejected && ordered[i].Status != StatusDeleted {
				actionable = append(actionable, ordered[i])
			}
		}
		if len(actionable) == 0 {
			return operation.Preview{Lines: []string{"nothing to reject"}, Digest: digest, Empty: true}, nil
		}
		returning, err := o.returningLines(ctx, actionable)
		if err != nil {
			return operation.Preview{}, moduleFailure(err)
		}
		return operation.Preview{Lines: beforeLast(rejectPreviewLines(actionable), returning), Digest: digest}, nil
	default:
		return operation.Preview{}, operation.NewError(operation.ErrorCodeNotExposed, "operation: this surface cannot reject a fact")
	}
}

func (o *Operations) reject(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in factTargetsInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	ids, err := resolveFactTargets(in)
	if err != nil {
		return operation.Result{}, err
	}
	scope, err := o.readableScope(call, "")
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	sortedIDs := slices.Clone(ids)
	slices.Sort(sortedIDs)
	var apply func(ctx context.Context) (operation.Result, error)
	switch call.Caller.Surface {
	case operation.SurfaceCLI, operation.SurfaceChat:
		apply = func(txCtx context.Context) (operation.Result, error) {
			if _, err := o.loadTargetFacts(txCtx, scope, sortedIDs); err != nil {
				return operation.Result{}, err
			}
			now := o.now().UTC()
			for _, id := range sortedIDs {
				if err := o.service.RejectFactScoped(txCtx, principal.OwnerID, scope, id, now); err != nil {
					return operation.Result{}, err
				}
			}
			if len(sortedIDs) == 1 {
				return textResult("rejected: " + sortedIDs[0])
			}
			return textResult(fmt.Sprintf("rejected %d facts: %s", len(sortedIDs), strings.Join(sortedIDs, ", ")))
		}
	case operation.SurfaceAgent:
		apply = func(txCtx context.Context) (operation.Result, error) {
			if call.PreviewDigest == "" {
				return operation.Result{}, staleSet("no preview binds this call")
			}
			facts, err := o.loadTargetFacts(txCtx, scope, sortedIDs)
			if err != nil {
				return operation.Result{}, err
			}
			if batchFactDigest(facts) != call.PreviewDigest {
				return operation.Result{}, staleSet("the fact changed after the preview")
			}
			now := o.now().UTC()
			for _, id := range sortedIDs {
				if err := o.service.RejectFactScoped(txCtx, principal.OwnerID, scope, id, now); err != nil {
					return operation.Result{}, err
				}
			}
			if len(sortedIDs) == 1 {
				return textResult("rejected: " + sortedIDs[0])
			}
			return textResult(fmt.Sprintf("rejected %d facts: %s", len(sortedIDs), strings.Join(sortedIDs, ", ")))
		}
	default:
		return operation.Result{}, operation.NewError(operation.ErrorCodeNotExposed, "operation: this surface cannot reject a fact")
	}
	result, err := call.Commit(ctx, apply)
	return result, moduleFailure(err)
}

type setInput struct {
	Category   string          `json:"category"`
	Key        string          `json:"key"`
	Value      string          `json:"value"`
	ValidFrom  string          `json:"valid_from"`
	ValidUntil string          `json:"valid_until"`
	Entities   json.RawMessage `json:"entities"`
}

type setRequest struct {
	agentID    string
	category   string
	key        string
	value      string
	validFrom  *time.Time
	validUntil *time.Time
	entities   []EntityLinkInput
}

func (o *Operations) parseSetRequest(call *operation.Call) (*setRequest, error) {
	var in setInput
	if err := o.ready(call, &in); err != nil {
		return nil, err
	}
	agentID, err := o.writeAgent(call)
	if err != nil {
		return nil, moduleFailure(err)
	}
	var validFrom, validUntil *time.Time
	if err := parseRFC3339Param("valid_from", in.ValidFrom, &validFrom); err != nil {
		return nil, err
	}
	if err := parseRFC3339Param("valid_until", in.ValidUntil, &validUntil); err != nil {
		return nil, err
	}
	if validFrom != nil && validUntil != nil && !validFrom.Before(*validUntil) {
		return nil, usage("valid_from must be before valid_until")
	}
	var entities []EntityLinkInput
	if len(in.Entities) > 0 && string(in.Entities) != "null" {
		if err := json.Unmarshal(in.Entities, &entities); err != nil {
			return nil, usage("entities must be a JSON array of entity objects")
		}
		if _, err := o.service.validateEntities(entities); err != nil {
			return nil, moduleFailure(err)
		}
	}
	return &setRequest{
		agentID:    agentID,
		category:   in.Category,
		key:        in.Key,
		value:      in.Value,
		validFrom:  validFrom,
		validUntil: validUntil,
		entities:   entities,
	}, nil
}

func setPreviewDigest(req *setRequest, valueDigest string, target *Fact, actives, plans []Fact) string {
	h := sha256.New()
	writeDigestPart(h, req.agentID)
	writeDigestPart(h, req.category)
	writeDigestPart(h, req.key)
	writeDigestPart(h, valueDigest)
	writeDigestPart(h, formatExpiryUTC(req.validFrom))
	writeDigestPart(h, formatExpiryUTC(req.validUntil))
	writeDigestPart(h, strconv.Itoa(len(req.entities)))
	for i := range req.entities {
		writeDigestPart(h, req.entities[i].Kind)
		writeDigestPart(h, req.entities[i].Name)
		writeDigestPart(h, req.entities[i].Role)
		writeDigestPart(h, req.entities[i].Summary)
		writeDigestPart(h, strings.Join(req.entities[i].Aliases, ","))
	}
	if target != nil {
		writeDigestPart(h, "present")
		writeDigestPart(h, factDigest(target))
	} else {
		writeDigestPart(h, "absent")
	}
	ordered := sortedSlotActives(actives)
	writeDigestPart(h, strconv.Itoa(len(ordered)))
	for i := range ordered {
		writeDigestPart(h, ordered[i].ID)
		writeDigestPart(h, ordered[i].ValueDigest)
		writeDigestPart(h, strconv.FormatBool(ordered[i].OwnerVerified))
		writeDigestPart(h, formatExpiryUTC(ordered[i].ValidUntil))
	}
	writePlanDigest(h, plans)
	return hex.EncodeToString(h.Sum(nil))
}

func setPreviewLines(req *setRequest, target *Fact, targetID string, actives, plans []Fact, now time.Time) []string {
	var lines []string
	historical := isHistoricalInterval(req.validUntil, now)
	later := startsLater(req.validFrom, now)
	if target != nil && (!later || target.Status == StatusCandidate) {
		switch target.Status {
		case StatusCandidate:
			lines = append(lines, "Promotes existing candidate "+target.ID+" (origin="+target.Origin+", taint="+taintDisplay(target.TaintSource)+").")
		case StatusRejected, StatusExpired, StatusDeleted:
			lines = append(lines, "Restores previously "+target.Status+" fact "+target.ID+".")
		case StatusActive:
			lines = append(lines, "Updates active fact "+target.ID+" to owner-verified.")
		}
	}
	ordered := sortedSlotActives(actives)
	for i := range ordered {
		active := &ordered[i]
		if active.ID == targetID || later {
			continue
		}
		if historical && !shouldHistoricalFactSupersede(active, req.validFrom, req.validUntil) {
			continue
		}
		lines = append(lines, closingLine(active, req.validUntil))
	}
	if !historical {
		digest := ValueDigest(req.value)
		if !later && target != nil && target.Status == StatusActive {
			// Repeating what already holds leaves every plan as it is.
			digest = ""
		}
		lines = append(lines, planLines("", digest, req.validFrom, req.validUntil, actives, plans, now)...)
	}
	lines = append(lines, "Approving stores this fact as owner-verified for every owner turn.")
	return lines
}

func (o *Operations) previewSet(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	request, err := o.parseSetRequest(call)
	if err != nil {
		return operation.Preview{}, err
	}
	if call.Caller.Surface == operation.SurfaceAgent {
		if err := checkAgentText(request.key, request.value); err != nil {
			return operation.Preview{}, moduleFailure(err)
		}
	}
	target, found, actives, err := o.service.InspectTemporalSetPreview(ctx, principal.OwnerID, request.agentID, request.category, request.key, request.value)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	valueDigest := ValueDigest(request.value)
	plans, err := o.service.Plans(ctx, principal.OwnerID, request.agentID, request.category, request.key)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	digest := setPreviewDigest(request, valueDigest, target, actives, plans)
	switch call.Caller.Surface {
	case operation.SurfaceCLI, operation.SurfaceChat:
		return operation.Preview{Digest: digest, Direct: true}, nil
	case operation.SurfaceAgent:
		targetID := ""
		if target != nil {
			targetID = target.ID
		}
		now := o.now().UTC()
		if found && !isHistoricalInterval(request.validUntil, now) && len(request.entities) == 0 && target.Status == StatusActive && target.OwnerVerified && target.TaintSource == "" &&
			equalTimePtrUTC(target.ValidFrom, request.validFrom) && equalTimePtrUTC(target.ValidUntil, request.validUntil) && !hasOtherSlotActive(targetID, actives) {
			return operation.Preview{Lines: []string{"fact is already owner-verified"}, Digest: digest, Empty: true}, nil
		}
		behind, err := o.behindLines(ctx, actives, targetID, request.validUntil)
		if err != nil {
			return operation.Preview{}, moduleFailure(err)
		}
		return operation.Preview{Lines: beforeLast(setPreviewLines(request, target, targetID, actives, plans, now), behind), Digest: digest}, nil
	default:
		return operation.Preview{}, operation.NewError(operation.ErrorCodeNotExposed, "operation: this surface cannot set a fact")
	}
}

// setResult names the plans around the stored value, so nobody has to guess
// whether an earlier one still stands.
func (o *Operations) setResult(ctx context.Context, fact *Fact) (operation.Result, error) {
	lines := []string{"set: " + fact.ID}
	plans, err := o.service.Plans(ctx, fact.OwnerID, fact.NormalizedAgentID(), fact.Category, fact.Key)
	if err != nil {
		return operation.Result{}, err
	}
	for i := range plans {
		label := "still planned from "
		if plans[i].ID == fact.ID {
			label = "takes effect on "
		}
		lines = append(lines, label+formatExpiryUTC(plans[i].ValidFrom)+": "+factLine(&plans[i]))
	}
	return textResult(lines...)
}

func (o *Operations) set(ctx context.Context, call *operation.Call) (operation.Result, error) {
	request, err := o.parseSetRequest(call)
	if err != nil {
		return operation.Result{}, err
	}
	var committedFact Fact
	var didCommit bool
	var apply func(ctx context.Context) (operation.Result, error)
	switch call.Caller.Surface {
	case operation.SurfaceCLI, operation.SurfaceChat:
		apply = func(txCtx context.Context) (operation.Result, error) {
			fact, err := o.service.SetTemporalFact(txCtx, &SetFactInput{
				OwnerID:    principal.OwnerID,
				AgentID:    request.agentID,
				Category:   request.category,
				Key:        request.key,
				Value:      request.value,
				Origin:     OriginOwner,
				ValidFrom:  request.validFrom,
				ValidUntil: request.validUntil,
				Entities:   request.entities,
			}, o.now().UTC())
			if err != nil {
				return operation.Result{}, err
			}
			committedFact = fact
			o.service.AfterCommit(txCtx, func() { didCommit = true })
			return o.setResult(txCtx, &fact)
		}
	case operation.SurfaceAgent:
		apply = func(txCtx context.Context) (operation.Result, error) {
			if call.PreviewDigest == "" {
				return operation.Result{}, staleSet("no preview binds this call")
			}
			if err := checkAgentText(request.key, request.value); err != nil {
				return operation.Result{}, err
			}
			target, _, actives, err := o.service.InspectTemporalSetPreview(txCtx, principal.OwnerID, request.agentID, request.category, request.key, request.value)
			if err != nil {
				return operation.Result{}, err
			}
			plans, err := o.service.Plans(txCtx, principal.OwnerID, request.agentID, request.category, request.key)
			if err != nil {
				return operation.Result{}, err
			}
			currentDigest := setPreviewDigest(request, ValueDigest(request.value), target, actives, plans)
			if currentDigest != call.PreviewDigest {
				return operation.Result{}, staleSet("the profile state changed after the preview")
			}
			fact, err := o.service.SetApprovedTemporalAgentFact(txCtx, &SetFactInput{
				OwnerID:    principal.OwnerID,
				AgentID:    request.agentID,
				Category:   request.category,
				Key:        request.key,
				Value:      request.value,
				Origin:     OriginAgent,
				ValidFrom:  request.validFrom,
				ValidUntil: request.validUntil,
				Entities:   request.entities,
			}, o.now().UTC())
			if err != nil {
				return operation.Result{}, err
			}
			committedFact = fact
			o.service.AfterCommit(txCtx, func() { didCommit = true })
			return o.setResult(txCtx, &fact)
		}
	default:
		return operation.Result{}, operation.NewError(operation.ErrorCodeNotExposed, "operation: this surface cannot set a fact")
	}
	result, err := call.Commit(ctx, apply)
	if err != nil {
		return result, moduleFailure(err)
	}
	if didCommit {
		o.service.EmbedFactBestEffort(ctx, &committedFact)
	}
	return result, nil
}

type forgetInput struct {
	ID       string   `json:"id"`
	IDs      []string `json:"ids"`
	Entity   string   `json:"entity"`
	Topic    string   `json:"topic"`
	Category string   `json:"category"`
	Key      string   `json:"key"`
}

func (o *Operations) parseForgetRequest(call *operation.Call) (*ForgetRequest, error) {
	var in forgetInput
	if err := o.ready(call, &in); err != nil {
		return nil, err
	}
	hasID := strings.TrimSpace(in.ID) != ""
	hasIDs := in.IDs != nil
	hasEntity := strings.TrimSpace(in.Entity) != ""
	hasTopic := strings.TrimSpace(in.Topic) != ""
	hasCategory := strings.TrimSpace(in.Category) != ""
	modes := 0
	for _, set := range []bool{hasID, hasIDs, hasEntity, hasTopic, hasCategory} {
		if set {
			modes++
		}
	}
	if modes != 1 {
		return nil, usage("provide exactly one of id, ids, entity, topic, or category")
	}
	if strings.TrimSpace(in.Key) != "" && !hasCategory {
		return nil, usage("key requires category")
	}
	var factIDs []string
	if hasIDs {
		resolved, err := resolveFactTargets(factTargetsInput{IDs: in.IDs})
		if err != nil {
			return nil, err
		}
		factIDs = resolved
	}
	scope, err := o.readableScope(call, "")
	if err != nil {
		return nil, moduleFailure(err)
	}
	tombstoneScope := scope
	if len(tombstoneScope) == 0 && o.scopes != nil {
		if shared, ok := o.scopes.RecallScope(DefaultAgentID); ok && len(shared) > 0 {
			tombstoneScope = shared
		}
	}
	return &ForgetRequest{
		OwnerID:        principal.OwnerID,
		AllowedAgents:  scope,
		TombstoneScope: tombstoneScope,
		FactID:         strings.TrimSpace(in.ID),
		FactIDs:        factIDs,
		Entity:         strings.TrimSpace(in.Entity),
		Topic:          strings.TrimSpace(in.Topic),
		Category:       strings.TrimSpace(in.Category),
		Key:            strings.TrimSpace(in.Key),
	}, nil
}

func forgetPreviewDigest(req *ForgetRequest, preview *ForgetPreview) string {
	h := sha256.New()
	writeDigestPart(h, req.FactID)
	writeDigestPart(h, strconv.Itoa(len(req.FactIDs)))
	for _, id := range req.FactIDs {
		writeDigestPart(h, id)
	}
	writeDigestPart(h, req.Entity)
	writeDigestPart(h, req.Topic)
	writeDigestPart(h, req.Category)
	writeDigestPart(h, req.Key)
	writeDigestPart(h, batchFactDigest(preview.Facts))
	writeDigestPart(h, strconv.Itoa(len(preview.Entities)))
	for i := range preview.Entities {
		writeDigestPart(h, preview.Entities[i].ID)
		writeDigestPart(h, preview.Entities[i].Kind)
		writeDigestPart(h, preview.Entities[i].CanonicalName)
		writeDigestPart(h, preview.Entities[i].CanonicalKey)
		writeDigestPart(h, preview.Entities[i].TaintSource)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func forgetPreviewLines(req *ForgetRequest, preview *ForgetPreview, surface operation.Surface) []string {
	ordered := sortedFactsByID(preview.Facts)
	explicitIDs := req.FactID != "" || len(req.FactIDs) > 0
	if explicitIDs && len(preview.Entities) == 0 {
		if surface == operation.SurfaceCLI || surface == operation.SurfaceChat {
			lines := make([]string, 0, len(ordered)+1)
			if len(ordered) == 1 {
				lines = append(lines, "dry-run: would forget")
			} else {
				lines = append(lines, fmt.Sprintf("dry-run: would forget %d profile facts", len(ordered)))
			}
			for i := range ordered {
				fact := &ordered[i]
				lines = append(lines, fmt.Sprintf("%s %s/%s=%s status=%s conf=%.2f origin=%s%s", fact.ID, fact.Category, fact.Key, fact.Value, fact.Status, normalizeVerifiedConfidence(fact.OwnerVerified, fact.Confidence), fact.Origin, verifiedMark(fact.OwnerVerified)))
			}
			return lines
		}
		lines := make([]string, 0, len(ordered)+2)
		if len(ordered) == 1 {
			lines = append(lines, "would forget 1 profile fact")
		} else {
			lines = append(lines, fmt.Sprintf("would forget %d profile facts", len(ordered)))
		}
		for i := range ordered {
			fact := &ordered[i]
			lines = append(lines, fmt.Sprintf("%s %s/%s = %s origin=%s%s", fact.ID, fact.Category, turn.QuoteUntrustedName(fact.Key), turn.QuoteUntrustedName(fact.Value), fact.Origin, verifiedMark(fact.OwnerVerified)))
		}
		lines = append(lines, "this cannot be undone")
		return lines
	}
	lines := make([]string, 0, min(len(ordered), forgetPreviewLineCap)+len(preview.Entities)+3)
	lines = append(lines, fmt.Sprintf("would forget %d profile fact(s) and %d entity(ies)", len(ordered), len(preview.Entities)))
	for i := range preview.Entities {
		e := &preview.Entities[i]
		lines = append(lines, fmt.Sprintf("entity %s %s:%s", e.ID, e.Kind, turn.QuoteUntrustedName(e.CanonicalName)))
	}
	limit := min(len(ordered), forgetPreviewLineCap)
	for i := range limit {
		fact := &ordered[i]
		lines = append(lines, fmt.Sprintf("%s %s/%s = %s status=%s origin=%s%s",
			fact.ID, fact.Category, turn.QuoteUntrustedName(fact.Key), turn.QuoteUntrustedName(fact.Value),
			fact.Status, fact.Origin, verifiedMark(fact.OwnerVerified)))
	}
	if len(ordered) > limit {
		lines = append(lines, fmt.Sprintf("and %d more", len(ordered)-limit))
	}
	lines = append(lines, "tombstones will block re-learning from older sources; this cannot be undone")
	return lines
}

func (o *Operations) previewForget(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	req, err := o.parseForgetRequest(call)
	if err != nil {
		return operation.Preview{}, err
	}
	preview, err := o.service.PreviewForget(ctx, req)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	digest := forgetPreviewDigest(req, &preview)
	if len(preview.Facts) == 0 && len(preview.Entities) == 0 {
		return operation.Preview{Lines: []string{"nothing to forget"}, Digest: digest, Empty: true}, nil
	}
	returning, err := o.returningLines(ctx, preview.Facts)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	return operation.Preview{Lines: beforeLast(forgetPreviewLines(req, &preview, call.Caller.Surface), returning), Digest: digest}, nil
}

func (o *Operations) forget(ctx context.Context, call *operation.Call) (operation.Result, error) {
	req, err := o.parseForgetRequest(call)
	if err != nil {
		return operation.Result{}, err
	}
	if call.PreviewDigest == "" {
		return operation.Result{}, staleSet("no preview binds this call")
	}
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		preview, err := o.service.PreviewForget(txCtx, req)
		if err != nil {
			return operation.Result{}, err
		}
		if forgetPreviewDigest(req, &preview) != call.PreviewDigest {
			return operation.Result{}, staleSet("the profile state changed after the preview")
		}
		res, err := o.service.Forget(txCtx, req, o.now().UTC())
		if err != nil {
			return operation.Result{}, err
		}
		return textResult(fmt.Sprintf("forgotten %d fact(s), %d entity(ies); %d tombstone(s) recorded", res.ForgottenFacts, res.ForgottenEntities, res.TombstonesWritten))
	})
	return result, moduleFailure(err)
}

type consolidateInput struct {
	Agent             string `json:"agent"`
	DeterministicOnly bool   `json:"deterministic_only"`
}

func (o *Operations) consolidate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in consolidateInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	if o.consolidator == nil {
		return operation.Result{}, moduleFailure(fault.New(ErrorCodeInvalidArgument, "profile consolidation is not available"))
	}
	var agents []string
	if trimmed := strings.TrimSpace(in.Agent); trimmed != "" {
		if o.scopes != nil {
			if _, ok := o.scopes.RecallScope(trimmed); !ok {
				return operation.Result{}, fault.New(operation.ErrorCodeInputInvalid, fmt.Sprintf("unknown agent %q", trimmed))
			}
		}
		agents = []string{trimmed}
	}
	report, err := o.consolidator.RunOnce(ctx, ConsolidateOptions{
		OwnerID:           principal.OwnerID,
		Agents:            agents,
		DeterministicOnly: in.DeterministicOnly,
		ForceLLM:          !in.DeterministicOnly,
	}, o.now().UTC())
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"outcome":           report.Outcome,
		"merged":            report.Merged,
		"superseded":        report.Superseded,
		"distilled":         report.Distilled,
		"faded":             report.Faded,
		"tombstone_blocked": report.TombstoneBlocked,
	})
}
