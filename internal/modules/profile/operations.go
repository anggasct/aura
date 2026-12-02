package profile

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

type OperationDeps struct {
	Service *Service
	Now     func() time.Time
}

type Operations struct {
	service *Service
	now     func() time.Time
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Service == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "profile operation deps need a service")
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Operations{service: deps.Service, now: now}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{now: time.Now}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationAccept, Handle: o.accept, Preview: o.previewAccept},
		{ID: operationDelete, Handle: o.delete, Preview: o.previewDelete},
		{ID: operationList, Handle: o.list},
		{ID: operationReject, Handle: o.reject, Preview: o.previewReject},
		{ID: operationReview, Handle: o.review},
		{ID: operationSet, Handle: o.set, Preview: o.previewSet},
		{ID: operationShow, Handle: o.show},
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
	return call.Decode(into)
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

func factDigest(fact *Fact) string {
	if fact == nil {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{
		fact.ID, fact.Category, fact.Key, fact.Status, fact.ValueDigest, fact.Origin, strconv.FormatBool(fact.OwnerVerified), fact.TaintSource,
	}, "|")))
	return hex.EncodeToString(sum[:])
}

type factRow struct {
	ID            string  `json:"id"`
	Category      string  `json:"category"`
	Key           string  `json:"key"`
	Value         string  `json:"value"`
	Status        string  `json:"status"`
	Confidence    float64 `json:"confidence"`
	Origin        string  `json:"origin"`
	Verified      bool    `json:"verified"`
	TaintSource   string  `json:"taint_source,omitempty"`
	ConflictsWith string  `json:"conflicts_with,omitempty"`
}

func rowOf(fact *Fact) factRow {
	if fact == nil {
		return factRow{}
	}
	return factRow{
		ID: fact.ID, Category: fact.Category, Key: fact.Key, Value: fact.Value, Status: fact.Status,
		Confidence: normalizeVerifiedConfidence(fact.OwnerVerified, fact.Confidence), Origin: fact.Origin, Verified: fact.OwnerVerified,
		TaintSource: fact.TaintSource, ConflictsWith: fact.ConflictsWithID,
	}
}

type listInput struct {
	Category string `json:"category"`
	Status   string `json:"status"`
}

func (o *Operations) list(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in listInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	facts, err := o.service.ListFacts(ctx, principal.OwnerID, in.Status, in.Category, reviewedFactsCap)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]factRow, 0, len(facts))
	for i := range facts {
		rows = append(rows, rowOf(&facts[i]))
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

type factInput struct {
	ID string `json:"id"`
}

type shownFact struct {
	factRow
	Created   string   `json:"created"`
	ExpiresAt string   `json:"expires_at,omitempty"`
	Evidence  []string `json:"evidence"`
}

func (o *Operations) show(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in factInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	fact, err := o.service.GetFact(ctx, principal.OwnerID, in.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	evidence, err := o.service.EvidenceFor(ctx, fact.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	shown := shownFact{factRow: rowOf(&fact), Created: fact.CreatedAt.Format(time.RFC3339), Evidence: make([]string, 0, len(evidence))}
	if fact.ExpiresAt != nil {
		shown.ExpiresAt = fact.ExpiresAt.Format(time.RFC3339)
	}
	for i := range evidence {
		item := &evidence[i]
		shown.Evidence = append(shown.Evidence, fmt.Sprintf("event=%s model=%s/%s prompt=%s",
			item.SourceEventID, item.Provider, item.Model, item.PromptVersion))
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

func (o *Operations) review(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct{}
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	candidates, err := o.service.ListFacts(ctx, principal.OwnerID, StatusCandidate, "", reviewedFactsCap)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	actives, err := o.service.ListFacts(ctx, principal.OwnerID, StatusActive, "", reviewedFactsCap)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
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

func acceptDigest(fact *Fact, actives []Fact) string {
	if fact == nil {
		return ""
	}
	h := sha256.New()
	writeDigestPart(h, factDigest(fact))
	writeDigestPart(h, formatExpiryUTC(fact.ExpiresAt))
	ordered := sortedSlotActives(actives)
	writeDigestPart(h, strconv.Itoa(len(ordered)))
	for i := range ordered {
		writeDigestPart(h, ordered[i].ID)
		writeDigestPart(h, ordered[i].ValueDigest)
		writeDigestPart(h, strconv.FormatBool(ordered[i].OwnerVerified))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func acceptPreviewLines(fact *Fact, actives []Fact) []string {
	if fact == nil {
		return nil
	}
	lines := []string{
		"Fact: " + fact.ID,
		"Category: " + fact.Category,
		"Key: " + turn.NeutralizeUntrustedMarkers(fact.Key),
		"Value: " + turn.NeutralizeUntrustedMarkers(fact.Value),
		"Origin: " + fact.Origin,
		"Taint source: " + taintDisplay(fact.TaintSource),
	}
	ordered := sortedSlotActives(actives)
	for i := range ordered {
		active := &ordered[i]
		if active.ID == fact.ID {
			continue
		}
		lines = append(lines, "Replaces active fact "+active.ID+": "+turn.NeutralizeUntrustedMarkers(active.Key)+" = "+turn.NeutralizeUntrustedMarkers(active.Value))
	}
	lines = append(lines, "Accepting marks this fact owner-verified for every owner turn and clears its taint source.")
	return lines
}

func (o *Operations) previewAccept(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in factInput
	if err := o.ready(call, &in); err != nil {
		return operation.Preview{}, err
	}
	fact, err := o.service.GetFact(ctx, principal.OwnerID, in.ID)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if fact.Status == StatusDeleted {
		return operation.Preview{}, moduleFailure(fault.New(ErrorCodeProfileConflict, "deleted facts cannot be accepted"))
	}
	actives, err := o.service.matchingSlotActives(ctx, principal.OwnerID, fact.Category, fact.Key)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	for i := range actives {
		if actives[i].ID != fact.ID && actives[i].OwnerVerified {
			return operation.Preview{}, moduleFailure(fault.New(ErrorCodeProfileConflict, "an owner-verified fact already holds this slot"))
		}
	}
	digest := acceptDigest(&fact, actives)
	switch call.Caller.Surface {
	case operation.SurfaceAgent:
		if fact.Status == StatusActive && fact.OwnerVerified && fact.TaintSource == "" && !hasOtherSlotActive(fact.ID, actives) {
			return operation.Preview{Lines: []string{"fact is already owner-verified"}, Digest: digest, Empty: true}, nil
		}
		return operation.Preview{Lines: acceptPreviewLines(&fact, actives), Digest: digest}, nil
	case operation.SurfaceCLI, operation.SurfaceChat:
		if fact.TaintSource == "" {
			return operation.Preview{Digest: digest, Direct: true}, nil
		}
		return operation.Preview{Lines: acceptPreviewLines(&fact, actives), Digest: digest}, nil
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
	var committedFact Fact
	var didCommit bool
	result, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		current, err := o.service.GetFact(txCtx, principal.OwnerID, in.ID)
		if err != nil {
			return operation.Result{}, err
		}
		actives, err := o.service.matchingSlotActives(txCtx, principal.OwnerID, current.Category, current.Key)
		if err != nil {
			return operation.Result{}, err
		}
		currentDigest := acceptDigest(&current, actives)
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
		fact, err := o.service.AcceptFact(txCtx, principal.OwnerID, in.ID, o.now().UTC())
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

func (o *Operations) loadTargetFacts(ctx context.Context, ids []string) ([]Fact, error) {
	facts := make([]Fact, 0, len(ids))
	for _, id := range ids {
		fact, err := o.service.GetFact(ctx, principal.OwnerID, id)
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
	facts, err := o.loadTargetFacts(ctx, ids)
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
		return operation.Preview{Lines: rejectPreviewLines(actionable), Digest: digest}, nil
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
	sortedIDs := slices.Clone(ids)
	slices.Sort(sortedIDs)
	var apply func(ctx context.Context) (operation.Result, error)
	switch call.Caller.Surface {
	case operation.SurfaceCLI, operation.SurfaceChat:
		apply = func(txCtx context.Context) (operation.Result, error) {
			if _, err := o.loadTargetFacts(txCtx, sortedIDs); err != nil {
				return operation.Result{}, err
			}
			now := o.now().UTC()
			for _, id := range sortedIDs {
				if err := o.service.RejectFact(txCtx, principal.OwnerID, id, now); err != nil {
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
			facts, err := o.loadTargetFacts(txCtx, sortedIDs)
			if err != nil {
				return operation.Result{}, err
			}
			if batchFactDigest(facts) != call.PreviewDigest {
				return operation.Result{}, staleSet("the fact changed after the preview")
			}
			now := o.now().UTC()
			for _, id := range sortedIDs {
				if err := o.service.RejectFact(txCtx, principal.OwnerID, id, now); err != nil {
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
	Category  string `json:"category"`
	Key       string `json:"key"`
	Value     string `json:"value"`
	ExpiresAt string `json:"expires_at"`
}

func (o *Operations) futureTime(text string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return time.Time{}, usage("expires_at must be RFC3339")
	}
	if !parsed.After(o.now().UTC()) {
		return time.Time{}, usage("expires_at must be in the future")
	}
	return parsed, nil
}

type setRequest struct {
	category string
	key      string
	value    string
	expires  *time.Time
}

func (o *Operations) parseSetRequest(call *operation.Call) (*setRequest, error) {
	var in setInput
	if err := o.ready(call, &in); err != nil {
		return nil, err
	}
	request := &setRequest{category: in.Category, key: in.Key, value: in.Value}
	if in.ExpiresAt != "" {
		expires, err := o.futureTime(in.ExpiresAt)
		if err != nil {
			return nil, err
		}
		request.expires = &expires
	}
	return request, nil
}

func setPreviewDigest(category, key, valueDigest, expiresUTC string, target *Fact, actives []Fact) string {
	h := sha256.New()
	writeDigestPart(h, category)
	writeDigestPart(h, key)
	writeDigestPart(h, valueDigest)
	writeDigestPart(h, expiresUTC)
	if target != nil {
		writeDigestPart(h, "present")
		writeDigestPart(h, target.ID)
		writeDigestPart(h, target.Status)
		writeDigestPart(h, target.Origin)
		writeDigestPart(h, strconv.FormatBool(target.OwnerVerified))
		writeDigestPart(h, formatExpiryUTC(target.ExpiresAt))
		writeDigestPart(h, target.TaintSource)
	} else {
		writeDigestPart(h, "absent")
	}
	ordered := sortedSlotActives(actives)
	writeDigestPart(h, strconv.Itoa(len(ordered)))
	for i := range ordered {
		writeDigestPart(h, ordered[i].ID)
		writeDigestPart(h, ordered[i].ValueDigest)
		writeDigestPart(h, strconv.FormatBool(ordered[i].OwnerVerified))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func setPreviewLines(target *Fact, targetID string, actives []Fact) []string {
	var lines []string
	if target != nil {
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
		if active.ID == targetID {
			continue
		}
		lines = append(lines, "Replaces active fact "+active.ID+": "+turn.NeutralizeUntrustedMarkers(active.Key)+" = "+turn.NeutralizeUntrustedMarkers(active.Value))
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
	target, found, actives, err := o.service.InspectSetPreview(ctx, principal.OwnerID, request.category, request.key, request.value)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	valueDigest := ValueDigest(request.value)
	digest := setPreviewDigest(request.category, request.key, valueDigest, formatExpiryUTC(request.expires), target, actives)
	switch call.Caller.Surface {
	case operation.SurfaceCLI, operation.SurfaceChat:
		return operation.Preview{Digest: digest, Direct: true}, nil
	case operation.SurfaceAgent:
		targetID := FactID(principal.OwnerID, request.category, request.key, valueDigest)
		if found && target.Status == StatusActive && target.OwnerVerified && target.TaintSource == "" && equalExpiryUTC(target.ExpiresAt, request.expires) && !hasOtherSlotActive(targetID, actives) {
			return operation.Preview{Lines: []string{"fact is already owner-verified"}, Digest: digest, Empty: true}, nil
		}
		return operation.Preview{Lines: setPreviewLines(target, targetID, actives), Digest: digest}, nil
	default:
		return operation.Preview{}, operation.NewError(operation.ErrorCodeNotExposed, "operation: this surface cannot set a fact")
	}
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
			fact, err := o.service.SetFact(txCtx, principal.OwnerID, request.category, request.key, request.value, request.expires, o.now().UTC())
			if err != nil {
				return operation.Result{}, err
			}
			committedFact = fact
			o.service.AfterCommit(txCtx, func() { didCommit = true })
			return textResult("set: " + fact.ID)
		}
	case operation.SurfaceAgent:
		apply = func(txCtx context.Context) (operation.Result, error) {
			if call.PreviewDigest == "" {
				return operation.Result{}, staleSet("no preview binds this call")
			}
			if err := checkAgentText(request.key, request.value); err != nil {
				return operation.Result{}, err
			}
			target, _, actives, err := o.service.InspectSetPreview(txCtx, principal.OwnerID, request.category, request.key, request.value)
			if err != nil {
				return operation.Result{}, err
			}
			currentDigest := setPreviewDigest(request.category, request.key, ValueDigest(request.value), formatExpiryUTC(request.expires), target, actives)
			if currentDigest != call.PreviewDigest {
				return operation.Result{}, staleSet("the profile state changed after the preview")
			}
			fact, err := o.service.SetApprovedAgentFact(txCtx, principal.OwnerID, request.category, request.key, request.value, request.expires, o.now().UTC())
			if err != nil {
				return operation.Result{}, err
			}
			committedFact = fact
			o.service.AfterCommit(txCtx, func() { didCommit = true })
			return textResult("set: " + fact.ID)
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

func cardLines(fact *Fact) []string {
	if fact == nil {
		return nil
	}
	return []string{
		"would delete 1 profile fact",
		fmt.Sprintf("%s %s/%s = %s origin=%s%s", fact.ID, fact.Category, turn.QuoteUntrustedName(fact.Key), turn.QuoteUntrustedName(fact.Value), fact.Origin, verifiedMark(fact.OwnerVerified)),
		"this cannot be undone",
	}
}

func ownerDeleteLines(fact *Fact) []string {
	if fact == nil {
		return nil
	}
	return []string{
		"dry-run: would delete",
		fmt.Sprintf("%s %s/%s=%s status=%s conf=%.2f origin=%s%s", fact.ID, fact.Category, fact.Key, fact.Value, fact.Status, normalizeVerifiedConfidence(fact.OwnerVerified, fact.Confidence), fact.Origin, verifiedMark(fact.OwnerVerified)),
	}
}

func batchCardLines(facts []Fact) []string {
	if len(facts) == 1 {
		return cardLines(&facts[0])
	}
	lines := make([]string, 0, len(facts)+2)
	lines = append(lines, fmt.Sprintf("would delete %d profile facts", len(facts)))
	for i := range facts {
		fact := &facts[i]
		lines = append(lines, fmt.Sprintf("%s %s/%s = %s origin=%s%s", fact.ID, fact.Category, turn.QuoteUntrustedName(fact.Key), turn.QuoteUntrustedName(fact.Value), fact.Origin, verifiedMark(fact.OwnerVerified)))
	}
	lines = append(lines, "this cannot be undone")
	return lines
}

func batchOwnerDeleteLines(facts []Fact) []string {
	if len(facts) == 1 {
		return ownerDeleteLines(&facts[0])
	}
	lines := make([]string, 0, len(facts)+1)
	lines = append(lines, fmt.Sprintf("dry-run: would delete %d profile facts", len(facts)))
	for i := range facts {
		fact := &facts[i]
		lines = append(lines, fmt.Sprintf("%s %s/%s=%s status=%s conf=%.2f origin=%s%s", fact.ID, fact.Category, fact.Key, fact.Value, fact.Status, normalizeVerifiedConfidence(fact.OwnerVerified, fact.Confidence), fact.Origin, verifiedMark(fact.OwnerVerified)))
	}
	return lines
}

func (o *Operations) previewDelete(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in factTargetsInput
	if err := o.ready(call, &in); err != nil {
		return operation.Preview{}, err
	}
	ids, err := resolveFactTargets(in)
	if err != nil {
		return operation.Preview{}, err
	}
	facts, err := o.loadTargetFacts(ctx, ids)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	digest := batchFactDigest(facts)
	ordered := sortedFactsByID(facts)
	actionable := make([]Fact, 0, len(ordered))
	for i := range ordered {
		if ordered[i].Status != StatusDeleted {
			actionable = append(actionable, ordered[i])
		}
	}
	if len(actionable) == 0 {
		return operation.Preview{Lines: []string{"nothing to delete"}, Digest: digest, Empty: true}, nil
	}
	lines := batchCardLines(actionable)
	if surface := call.Caller.Surface; surface == operation.SurfaceCLI || surface == operation.SurfaceChat {
		lines = batchOwnerDeleteLines(actionable)
	}
	return operation.Preview{Lines: lines, Digest: digest}, nil
}

func (o *Operations) delete(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in factTargetsInput
	if err := o.ready(call, &in); err != nil {
		return operation.Result{}, err
	}
	ids, err := resolveFactTargets(in)
	if err != nil {
		return operation.Result{}, err
	}
	if call.PreviewDigest == "" {
		return operation.Result{}, staleSet("no preview binds this call")
	}
	sortedIDs := slices.Clone(ids)
	slices.Sort(sortedIDs)
	result, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		facts, err := o.loadTargetFacts(ctx, sortedIDs)
		if err != nil {
			return operation.Result{}, err
		}
		if batchFactDigest(facts) != call.PreviewDigest {
			return operation.Result{}, staleSet("the fact changed after the preview")
		}
		now := o.now().UTC()
		for _, id := range sortedIDs {
			if err := o.service.DeleteFact(ctx, principal.OwnerID, id, now); err != nil {
				return operation.Result{}, err
			}
		}
		if len(sortedIDs) == 1 {
			return textResult("deleted: " + sortedIDs[0])
		}
		return textResult(fmt.Sprintf("deleted %d facts: %s", len(sortedIDs), strings.Join(sortedIDs, ", ")))
	})
	return result, moduleFailure(err)
}
