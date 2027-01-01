package profile

import (
	stdcontext "context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	AgentKeyChars   = 32
	AgentValueChars = 200
)

type AgentProposal struct {
	OwnerID     string
	AgentID     string
	Category    string
	Key         string
	Value       string
	TaintSource string
	ValidFrom   *time.Time
	ValidUntil  *time.Time
	Entities    []EntityLinkInput
}

func (s *Service) ProposeAgentFact(ctx stdcontext.Context, proposal *AgentProposal, now time.Time) (Fact, error) {
	if ctx == nil {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return Fact{}, err
	}
	if proposal == nil {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "agent proposal must not be nil")
	}
	if err := checkProposal(proposal.OwnerID, proposal.Category, proposal.Key, proposal.Value); err != nil {
		return Fact{}, err
	}
	if err := checkAgentText(proposal.Key, proposal.Value); err != nil {
		return Fact{}, err
	}
	if err := validateValidityInterval(proposal.ValidFrom, proposal.ValidUntil); err != nil {
		return Fact{}, err
	}
	if reason := SensitiveReason(proposal.Category, proposal.Key, proposal.Value, s.scanner); reason != "" {
		return Fact{}, fault.New(ErrorCodeProfileInvalid, "fact is not persistable")
	}
	if now.IsZero() {
		return Fact{}, fault.New(ErrorCodeInvalidArgument, "timestamp must not be zero")
	}
	validEntities, err := s.validateEntities(implicitEntityInputs(proposal.Category, proposal.Key, proposal.Entities))
	if err != nil {
		return Fact{}, err
	}
	agentID := normalizeAgentID(proposal.AgentID)
	digest := ValueDigest(proposal.Value)
	if s.store != nil {
		if err := s.store.ActivateDue(ctx, now); err != nil {
			return Fact{}, err
		}
		if startsLater(proposal.ValidFrom, now) {
			plan, planned, err := s.store.findScheduled(ctx, proposal.OwnerID, agentID, proposal.Category, proposal.Key, digest)
			if err != nil || planned {
				return plan, err
			}
		}
		live, found, err := s.store.FindLiveByTuple(ctx, proposal.OwnerID, agentID, proposal.Category, proposal.Key, digest)
		if err != nil {
			return Fact{}, err
		}
		if found {
			return keptForReview(&live)
		}
		latest, latestFound, err := s.store.FindLatestByTuple(ctx, proposal.OwnerID, agentID, proposal.Category, proposal.Key, digest)
		if err != nil {
			return Fact{}, err
		}
		if latestFound && (latest.Status == StatusRejected || latest.Status == StatusDeleted) {
			return keptForReview(&latest)
		}
	} else {
		id := ScopedFactID(proposal.OwnerID, agentID, proposal.Category, proposal.Key, digest)
		existing, found, err := s.registry.Get(ctx, id)
		if err != nil {
			return Fact{}, err
		}
		if found {
			return keptForReview(&existing)
		}
	}
	actives, err := s.matchingSlotActivesScoped(ctx, proposal.OwnerID, agentID, proposal.Category, proposal.Key)
	if err != nil {
		return Fact{}, err
	}
	var id string
	if s.store != nil {
		id, err = s.store.AllocateFactID(ctx, proposal.OwnerID, agentID, proposal.Category, proposal.Key, digest)
		if err != nil {
			return Fact{}, err
		}
	} else {
		id = ScopedFactID(proposal.OwnerID, agentID, proposal.Category, proposal.Key, digest)
	}
	fact := Fact{
		ID: id, OwnerID: proposal.OwnerID, AgentID: agentID, Category: proposal.Category, Key: proposal.Key, Value: proposal.Value,
		ValueDigest: digest, Status: StatusCandidate, Origin: OriginAgent, OwnerVerified: false,
		TaintSource: proposal.TaintSource,
		Confidence:  ConfidenceV1(0), ConfidencePolicy: ConfidencePolicyV1,
		ValidFrom: proposal.ValidFrom, ValidUntil: proposal.ValidUntil, CreatedAt: now, UpdatedAt: now,
	}
	for i := range actives {
		if actives[i].ValueDigest != digest {
			fact.ConflictsWithID = actives[i].ID
		}
	}
	created, err := s.registry.InsertCandidate(ctx, &fact, nil, 0)
	if err != nil {
		return Fact{}, err
	}
	if s.store != nil && len(validEntities) > 0 {
		links, err := s.store.LinkFactEntities(ctx, created.ID, proposal.OwnerID, agentID, validEntities, proposal.TaintSource, now)
		if err != nil {
			return Fact{}, err
		}
		created.Entities = links
	}
	return created, nil
}

func keptForReview(existing *Fact) (Fact, error) {
	switch existing.Status {
	case StatusCandidate, StatusActive:
		return *existing, nil
	case StatusRejected, StatusExpired, StatusDeleted:
		return Fact{}, fault.New(ErrorCodeProfileConflict, "a decided value cannot be proposed again")
	}
	return Fact{}, fault.New(ErrorCodeProfileConflict, "fact is in a terminal state")
}

func checkAgentText(key, value string) error {
	if utf8.RuneCountInString(key) > AgentKeyChars {
		return fault.New(ErrorCodeProfileInvalid, "an agent fact key is over "+strconv.Itoa(AgentKeyChars)+" characters")
	}
	if utf8.RuneCountInString(value) > AgentValueChars {
		return fault.New(ErrorCodeProfileInvalid, "an agent fact value is over "+strconv.Itoa(AgentValueChars)+" characters")
	}
	for _, text := range []string{key, value} {
		if !showable(text) {
			return fault.New(ErrorCodeProfileInvalid, "an agent fact holds control, direction or non-printing characters or a prompt marker")
		}
	}
	return nil
}

func showable(text string) bool {
	if !utf8.ValidString(text) || !tools.DisplaySafe(text) || turn.NeutralizeUntrustedMarkers(text) != text {
		return false
	}
	return !strings.ContainsFunc(text, func(r rune) bool { return !strconv.IsPrint(r) })
}
