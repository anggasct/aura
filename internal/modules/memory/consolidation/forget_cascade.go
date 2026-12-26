package consolidation

import (
	"context"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type SessionLearnChecker interface {
	IsSessionLearnEnabled(ctx context.Context, sessionID string) (bool, error)
}

func (s *SQLiteStore) CascadeForgetEntities(ctx context.Context, ownerID string, orphanedEntityIDs []string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "consolidation db must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" || len(orphanedEntityIDs) == 0 {
		return 0, nil
	}
	total := 0
	const batchSize = 200
	for start := 0; start < len(orphanedEntityIDs); start += batchSize {
		batch := orphanedEntityIDs[start:min(start+batchSize, len(orphanedEntityIDs))]
		placeholders := strings.Repeat("?,", len(batch))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, 0, 1+len(batch)*2)
		args = append(args, ownerID)
		for _, id := range batch {
			args = append(args, id)
		}
		for _, id := range batch {
			args = append(args, id)
		}
		res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `
			DELETE FROM memory_relation
			WHERE owner_id = ?
			  AND (subject_entity_id IN (`+placeholders+`) OR object_entity_id IN (`+placeholders+`))
			  AND (trim(source_doc_ids_json) = '' OR trim(source_doc_ids_json) = '[]' OR json_array_length(source_doc_ids_json) = 0)
			  AND NOT EXISTS (SELECT 1 FROM memory_relation_source mrs WHERE mrs.relation_id = memory_relation.id)
		`, args...)
		if err != nil {
			return total, sqlite.Classify(fmt.Errorf("cascade forget entity relations: %w", err))
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, sqlite.Classify(fmt.Errorf("cascade forget entity relations rows: %w", err))
		}
		total += int(n)
	}
	return total, nil
}

func (s *SQLiteStore) HardEraseOwnerConsolidation(ctx context.Context, ownerID string) (relationsDeleted, playbooksDeleted int, err error) {
	if s == nil || s.db == nil {
		return 0, 0, fault.New(ErrorCodeInvalidArgument, "consolidation db must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return 0, 0, fault.New(ErrorCodeInvalidArgument, "owner_id is required")
	}
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		rRes, err := conn.ExecContext(txCtx, `DELETE FROM memory_relation WHERE owner_id = ?`, ownerID)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("erase memory relations: %w", err))
		}
		if n, nErr := rRes.RowsAffected(); nErr == nil {
			relationsDeleted = int(n)
		}
		pRes, err := conn.ExecContext(txCtx, `DELETE FROM memory_playbook WHERE owner_id = ?`, ownerID)
		if err != nil {
			return sqlite.Classify(fmt.Errorf("erase memory playbooks: %w", err))
		}
		if n, nErr := pRes.RowsAffected(); nErr == nil {
			playbooksDeleted = int(n)
		}
		if _, err := conn.ExecContext(txCtx, `DELETE FROM memory_consolidation_cursor WHERE owner_id = ?`, ownerID); err != nil {
			return sqlite.Classify(fmt.Errorf("erase consolidation cursors: %w", err))
		}
		if _, err := conn.ExecContext(txCtx, `DELETE FROM memory_consolidation_run WHERE owner_id = ?`, ownerID); err != nil {
			return sqlite.Classify(fmt.Errorf("erase consolidation runs: %w", err))
		}
		return nil
	})
	return relationsDeleted, playbooksDeleted, err
}

func (s *Service) CascadeForgetFactSources(ctx context.Context, ownerID string, docIDs, sessionIDs, entityIDs []string) (ForgetResult, error) {
	if s == nil || s.store == nil {
		return ForgetResult{}, fault.New(ErrorCodeInvalidArgument, "consolidation service requires a store")
	}
	var combined ForgetResult
	now := s.Now()
	err := sqlite.RunInTx(ctx, s.store.db, func(txCtx context.Context) error {
		if len(docIDs) > 0 {
			res, err := s.store.CascadeForgetDocuments(txCtx, ownerID, docIDs, now)
			if err != nil {
				return err
			}
			combined.RelationsDeleted += res.RelationsDeleted
			combined.RelationsReverified += res.RelationsReverified
		}
		if len(sessionIDs) > 0 {
			res, err := s.store.CascadeForgetSessions(txCtx, ownerID, sessionIDs, now)
			if err != nil {
				return err
			}
			combined.PlaybooksDeleted += res.PlaybooksDeleted
			combined.PlaybooksRetired += res.PlaybooksRetired
			combined.PlaybooksUpdated += res.PlaybooksUpdated
		}
		if len(entityIDs) > 0 {
			relDel, err := s.store.CascadeForgetEntities(txCtx, ownerID, entityIDs)
			if err != nil {
				return err
			}
			combined.RelationsDeleted += relDel
		}
		return nil
	})
	return combined, err
}

func (s *Service) HardEraseOwner(ctx context.Context, ownerID string) (relationsDeleted, playbooksDeleted int, err error) {
	if s == nil || s.store == nil {
		return 0, 0, fault.New(ErrorCodeInvalidArgument, "consolidation service requires a store")
	}
	return s.store.HardEraseOwnerConsolidation(ctx, ownerID)
}

func filterLearnEnabledEpisodes(ctx context.Context, checker SessionLearnChecker, episodes []Episode) []Episode {
	if checker == nil || len(episodes) == 0 {
		return episodes
	}
	out := make([]Episode, 0, len(episodes))
	cache := make(map[string]bool)
	for i := range episodes {
		sid := strings.TrimSpace(episodes[i].SessionID)
		if sid != "" {
			enabled, known := cache[sid]
			if !known {
				var err error
				enabled, err = checker.IsSessionLearnEnabled(ctx, sid)
				if err != nil {
					enabled = false
				}
				cache[sid] = enabled
			}
			if !enabled {
				continue
			}
		}
		out = append(out, episodes[i])
	}
	return out
}
