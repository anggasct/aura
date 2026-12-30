package appdevice

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	HomeSuggestionPairPhone     = "pair_phone"
	HomeSuggestionProjectFolder = "project_folder"
	HomeSuggestionMorningBrief  = "morning_brief"
	HomeSuggestionConnectApp    = "connect_app"
)

var homeSuggestionIDs = []string{HomeSuggestionPairPhone, HomeSuggestionProjectFolder, HomeSuggestionMorningBrief, HomeSuggestionConnectApp}

// DismissHomeSuggestion keeps a suggestion away from the owner's Home for
// good. Dismissing it again changes nothing.
func (s *Store) DismissHomeSuggestion(ctx context.Context, ownerID, suggestion string, at time.Time) error {
	if !slices.Contains(homeSuggestionIDs, suggestion) {
		return invalidArg("unknown suggestion")
	}
	_, err := dbsqlite.Conn(ctx, s.db).ExecContext(ctx,
		`INSERT INTO home_dismissed (owner_id, suggestion, dismissed_at) VALUES (?, ?, ?)
		 ON CONFLICT (owner_id, suggestion) DO NOTHING`,
		ownerID, suggestion, dbsqlite.FormatTime(at),
	)
	if err != nil {
		return fmt.Errorf("dismiss home suggestion: %w", err)
	}
	return nil
}

func (s *Store) DismissedHomeSuggestions(ctx context.Context, ownerID string) (ids []string, err error) {
	rows, err := dbsqlite.Conn(ctx, s.db).QueryContext(ctx, `SELECT suggestion FROM home_dismissed WHERE owner_id = ?`, ownerID)
	if err != nil {
		return nil, fmt.Errorf("read dismissed home suggestions: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan dismissed home suggestion: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
