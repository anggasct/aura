package profile

import (
	"cmp"
	stdcontext "context"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const dedupeReconcileLimit = 1000

type DedupeResult struct {
	Scanned  int
	Rejected int
}

type dedupeRejection struct {
	loser    *Fact
	winnerID string
}

func dedupeStatusRank(status string) int {
	switch status {
	case StatusActive:
		return 0
	case StatusCandidate:
		return 1
	default:
		return 2
	}
}

func compareDedupeWinner(a, b *Fact) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return 1
	}
	if b == nil {
		return -1
	}
	if a.OwnerVerified != b.OwnerVerified {
		if a.OwnerVerified {
			return -1
		}
		return 1
	}
	if c := cmp.Compare(dedupeStatusRank(a.Status), dedupeStatusRank(b.Status)); c != 0 {
		return c
	}
	aConf := normalizeVerifiedConfidence(a.OwnerVerified, a.Confidence)
	bConf := normalizeVerifiedConfidence(b.OwnerVerified, b.Confidence)
	if c := cmp.Compare(bConf, aConf); c != 0 {
		return c
	}
	if !a.UpdatedAt.Equal(b.UpdatedAt) {
		if a.UpdatedAt.After(b.UpdatedAt) {
			return -1
		}
		return 1
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		if a.CreatedAt.After(b.CreatedAt) {
			return -1
		}
		return 1
	}
	return cmp.Compare(a.ID, b.ID)
}

func isRedundantFact(fact, winner *Fact) bool {
	if fact == nil || winner == nil {
		return false
	}
	if fact.NormalizedAgentID() != winner.NormalizedAgentID() {
		return false
	}
	if fact.Category == winner.Category {
		normKey := normalizeFactKey(fact.Key)
		winnerNormKey := normalizeFactKey(winner.Key)
		if normKey != "" && normKey == winnerNormKey {
			if fact.Status == StatusActive && winner.Status == StatusActive {
				return true
			}
			if normalizeFactValue(fact.Value) == normalizeFactValue(winner.Value) {
				return true
			}
		}
		return isNearDuplicateFact(fact.Key, fact.Value, winner.Key, winner.Value)
	}
	return isCrossCategoryNearDuplicateFact(fact.Key, fact.Value, winner.Key, winner.Value)
}

func (s *Service) DeduplicateActiveFacts(ctx stdcontext.Context, ownerID string, now time.Time) (DedupeResult, error) {
	if s == nil || s.registry == nil {
		return DedupeResult{}, fault.New(ErrorCodeInvalidArgument, "profile service must not be nil")
	}
	if ctx == nil {
		return DedupeResult{}, fault.New(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return DedupeResult{}, err
	}
	if strings.TrimSpace(ownerID) == "" {
		return DedupeResult{}, fault.New(ErrorCodeInvalidArgument, "owner must not be empty")
	}
	if now.IsZero() {
		return DedupeResult{}, fault.New(ErrorCodeInvalidArgument, "timestamp must not be zero")
	}
	var result DedupeResult
	run := func(txCtx stdcontext.Context) error {
		actives, err := s.registry.List(txCtx, ownerID, StatusActive, "", dedupeReconcileLimit)
		if err != nil {
			return err
		}
		candidates, err := s.registry.List(txCtx, ownerID, StatusCandidate, "", dedupeReconcileLimit)
		if err != nil {
			return err
		}
		facts := make([]*Fact, 0, len(actives)+len(candidates))
		for i := range actives {
			fact := &actives[i]
			if !fact.ValidAt(now) {
				continue
			}
			facts = append(facts, fact)
		}
		for i := range candidates {
			fact := &candidates[i]
			if !fact.ValidAt(now) {
				continue
			}
			facts = append(facts, fact)
		}
		result = DedupeResult{Scanned: len(facts)}
		if len(facts) < 2 {
			return nil
		}
		slices.SortFunc(facts, compareDedupeWinner)
		kept := make([]*Fact, 0, len(facts))
		var rejections []dedupeRejection
		for _, fact := range facts {
			winnerID := ""
			for _, winner := range kept {
				if isRedundantFact(fact, winner) {
					winnerID = winner.ID
					break
				}
			}
			if winnerID != "" {
				rejections = append(rejections, dedupeRejection{loser: fact, winnerID: winnerID})
				continue
			}
			kept = append(kept, fact)
		}
		for _, item := range rejections {
			confidence := normalizeVerifiedConfidence(item.loser.OwnerVerified, item.loser.Confidence)
			if err := s.registry.SetState(txCtx, item.loser.ID, StatusRejected, item.winnerID, confidence, item.loser.OwnerVerified, now); err != nil {
				return err
			}
		}
		result.Rejected = len(rejections)
		return nil
	}
	if store, ok := s.registry.(*SQLiteStore); ok && store != nil && store.db != nil {
		if err := sqlite.RunInTx(ctx, store.db, run); err != nil {
			return DedupeResult{}, err
		}
	} else if err := run(ctx); err != nil {
		return DedupeResult{}, err
	}
	return result, nil
}
