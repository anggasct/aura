package turnstore

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	defaultListSessionsLimit = 20
	maxListSessionsLimit     = 100
	ProjectFilterNone        = "none"

	internalSessionPredicate = "(s.id GLOB 'wf-*' OR s.id GLOB 'cron:*' OR s.id GLOB 'child:*' OR s.id GLOB 'child/*' OR s.id GLOB 'broadcast:*')"

	// backgroundSessionPredicate matches the sessions of automations and
	// workers, which the chat list shows only when asked for.
	backgroundSessionPredicate = "(" + internalSessionPredicate + " OR s.id GLOB 'proactive:*' OR s.id GLOB 'smarthome:escalate:*' OR s.id GLOB 'ambient:escalate:*')"

	interactiveOriginPredicate = "s.origin IN ('app', 'web', 'terminal')"
	channelOriginPredicate     = "(s.origin GLOB 'discord*' OR s.origin GLOB 'telegram*' OR s.origin GLOB 'slack*' OR s.origin GLOB 'whatsapp*' OR s.origin GLOB 'matrix*' OR s.origin GLOB 'email*')"

	SessionViewAll         = "all"
	SessionViewInteractive = "interactive"
	SessionViewChannels    = "channels"
	SessionViewBackground  = "background"

	SessionSortUpdated = "updated"
	SessionSortCreated = "created"

	MinSessionQueryRunes      = 2
	maxSessionQueryRunes      = 100
	defaultSearchSessionLimit = 30
)

type ListSessionsFilter struct {
	OwnerID   string
	AgentID   string
	Origin    string
	ProjectID string
	// View is one of the SessionView values; empty means SessionViewAll.
	View string
	// Query keeps the sessions whose title or preview holds the text.
	Query string
	// Sort is one of the SessionSort values; empty means SessionSortUpdated.
	Sort string
	// OnlyIDs, when not nil, keeps the sessions it names; empty keeps none.
	OnlyIDs []string
	Cursor  string
	Limit   int
}

type SessionSummary struct {
	ID                string              `json:"id"`
	OwnerID           string              `json:"owner_id"`
	AgentID           string              `json:"agent_id"`
	Origin            string              `json:"origin"`
	DeliveryMode      turn.DeliveryMode   `json:"delivery_mode,omitempty"`
	Title             string              `json:"title,omitempty"`
	Preview           string              `json:"preview,omitempty"`
	TitleLocked       bool                `json:"title_locked,omitempty"`
	ProjectID         string              `json:"project_id,omitempty"`
	ApprovalMode      string              `json:"approval_mode,omitempty"`
	ApprovalExpiresAt *time.Time          `json:"approval_expires_at,omitempty"`
	SandboxMode       string              `json:"sandbox_mode,omitempty"`
	SandboxExpiresAt  *time.Time          `json:"sandbox_expires_at,omitempty"`
	Options           turn.SessionOptions `json:"options"`
	Learn             bool                `json:"learn"`
	SourceSessionID   string              `json:"source_session_id,omitempty"`
	LastSequence      uint64              `json:"last_sequence"`
	Tainted           bool                `json:"tainted"`
	CreatedAt         time.Time           `json:"created_at"`
	UpdatedAt         time.Time           `json:"updated_at"`
	Metadata          json.RawMessage     `json:"metadata,omitempty"`
}

type ListSessionsPage struct {
	Sessions   []SessionSummary `json:"sessions"`
	NextCursor string           `json:"next_cursor,omitempty"`
	HasMore    bool             `json:"has_more"`
}

type sessionListCursor struct {
	// At is the value of the column the list is sorted by.
	At   string `json:"u"`
	ID   string `json:"i"`
	Sort string `json:"s,omitempty"`
}

func encodeSessionListCursor(sort, at, id string) string {
	if sort == SessionSortUpdated {
		sort = ""
	}
	raw, err := json.Marshal(sessionListCursor{At: at, ID: id, Sort: sort})
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeSessionListCursor(cursor, sort string) (sessionListCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return sessionListCursor{}, fault.New(ErrorCodeInvalidCursor, "invalid session cursor")
	}
	var c sessionListCursor
	if err := json.Unmarshal(raw, &c); err != nil || strings.TrimSpace(c.At) == "" || strings.TrimSpace(c.ID) == "" {
		return sessionListCursor{}, fault.New(ErrorCodeInvalidCursor, "invalid session cursor")
	}
	if c.Sort == "" {
		c.Sort = SessionSortUpdated
	}
	if c.Sort != sort {
		return sessionListCursor{}, fault.New(ErrorCodeInvalidCursor, "session cursor belongs to another sort order")
	}
	if _, err := time.Parse(time.RFC3339Nano, c.At); err != nil {
		return sessionListCursor{}, fault.New(ErrorCodeInvalidCursor, "invalid session cursor")
	}
	return c, nil
}

// knownOrigin reports whether value names one source of chats, such as
// "telegram" or "telegram:123".
func knownOrigin(value string) bool {
	name, _, _ := strings.Cut(value, ":")
	switch name {
	case "app", "web", "terminal", "discord", "telegram", "slack", "whatsapp", "matrix", "email":
		return true
	default:
		return false
	}
}

func (s *TurnStore) ListOwnerSessions(ctx context.Context, filter *ListSessionsFilter) (ListSessionsPage, error) {
	if s == nil || s.db == nil {
		return ListSessionsPage{}, errNilArgument("db")
	}
	if filter == nil {
		return ListSessionsPage{}, errNilArgument("filter")
	}
	ownerID := strings.TrimSpace(filter.OwnerID)
	if ownerID == "" {
		return ListSessionsPage{}, fault.New(ErrorCodeInvalidArgument, "owner_id is required")
	}
	limit := filter.Limit
	if limit < 0 || limit > maxListSessionsLimit {
		return ListSessionsPage{}, fault.New(ErrorCodeInvalidArgument, "limit must be between 1 and 100")
	}
	search := strings.TrimSpace(filter.Query)
	if search != "" {
		if n := utf8.RuneCountInString(search); n < MinSessionQueryRunes || n > maxSessionQueryRunes {
			return ListSessionsPage{}, fault.New(ErrorCodeInvalidArgument, fmt.Sprintf("q must be between %d and %d characters", MinSessionQueryRunes, maxSessionQueryRunes))
		}
	}
	if limit == 0 {
		limit = defaultListSessionsLimit
		if search != "" {
			limit = defaultSearchSessionLimit
		}
	}
	sort := strings.TrimSpace(filter.Sort)
	if sort == "" {
		sort = SessionSortUpdated
	}
	sortColumn := "s.updated_at"
	switch sort {
	case SessionSortUpdated:
	case SessionSortCreated:
		sortColumn = "s.created_at"
	default:
		return ListSessionsPage{}, fault.New(ErrorCodeInvalidArgument, "sort must be updated or created")
	}

	var conds []string
	var args []any
	conds = append(conds, "s.owner_id = ?")
	args = append(args, ownerID)

	channel := ""
	switch strings.TrimSpace(filter.View) {
	case "", SessionViewAll:
		conds = append(conds, "NOT "+backgroundSessionPredicate)
	case SessionViewInteractive:
		conds = append(conds, "NOT "+backgroundSessionPredicate, interactiveOriginPredicate)
	case SessionViewChannels:
		conds = append(conds, "NOT "+backgroundSessionPredicate, channelOriginPredicate)
		channel = strings.TrimSpace(filter.Origin)
	case SessionViewBackground:
		conds = append(conds, backgroundSessionPredicate)
	default:
		view := strings.TrimSpace(filter.View)
		if !knownOrigin(view) {
			return ListSessionsPage{}, fault.New(ErrorCodeInvalidArgument, "origins must be all, interactive, channels, background or the name of one source")
		}
		conds = append(conds, "NOT "+backgroundSessionPredicate)
		channel = view
	}
	if search != "" {
		pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(search) + "%"
		conds = append(conds, `(s.title LIKE ? ESCAPE '\' OR s.preview LIKE ? ESCAPE '\')`)
		args = append(args, pattern, pattern)
	}
	if filter.OnlyIDs != nil {
		encoded, err := json.Marshal(filter.OnlyIDs)
		if err != nil {
			return ListSessionsPage{}, fmt.Errorf("encode session ids: %w", err)
		}
		conds = append(conds, "s.id IN (SELECT value FROM json_each(?))")
		args = append(args, string(encoded))
	}

	if agentID := strings.TrimSpace(filter.AgentID); agentID != "" {
		conds = append(conds, "s.agent_id = ?")
		args = append(args, agentID)
	}
	switch origin := strings.TrimSpace(filter.Origin); {
	case channel != "":
		conds = append(conds, "(s.origin = ? OR instr(s.origin, ?) = 1)")
		args = append(args, channel, channel+":")
	case origin != "":
		conds = append(conds, "s.origin = ?")
		args = append(args, origin)
	}
	if projectFilter := strings.TrimSpace(filter.ProjectID); projectFilter != "" {
		if strings.EqualFold(projectFilter, ProjectFilterNone) {
			conds = append(conds, "s.project_id IS NULL")
		} else {
			conds = append(conds, "s.project_id = ?")
			args = append(args, projectFilter)
		}
	}
	if cursorRaw := strings.TrimSpace(filter.Cursor); cursorRaw != "" {
		cur, err := decodeSessionListCursor(cursorRaw, sort)
		if err != nil {
			return ListSessionsPage{}, err
		}
		conds = append(conds, "("+sortColumn+" < ? OR ("+sortColumn+" = ? AND s.id < ?))")
		args = append(args, cur.At, cur.At, cur.ID)
	}

	query := `
		SELECT
			s.id,
			s.owner_id,
			s.agent_id,
			s.origin,
			s.delivery_mode,
			s.title,
			s.title_locked,
			s.preview,
			s.project_id,
			s.approval_mode,
			s.approval_expires_at,
			s.sandbox_mode,
			s.sandbox_expires_at,
			s.options_json,
			s.learn,
			s.metadata_json,
			s.created_at,
			s.updated_at,
			COALESCE(f.source_session_id, ''),
			COALESCE((SELECT MAX(e.sequence) FROM runtime_event e WHERE e.session_id = s.id), 0),
			EXISTS (SELECT 1 FROM runtime_event e WHERE e.session_id = s.id AND e.kind = ?)
		FROM session s
		LEFT JOIN session_fork f ON f.child_session_id = s.id
		WHERE ` + strings.Join(conds, " AND ") + `
		ORDER BY ` + sortColumn + ` DESC, s.id DESC
		LIMIT ?`
	queryArgs := append([]any{turn.EventKindSessionTainted}, args...)
	queryArgs = append(queryArgs, limit+1)

	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return ListSessionsPage{}, classify(fmt.Errorf("list owner sessions: %w", err))
	}
	defer func() { _ = rows.Close() }()

	items := make([]SessionSummary, 0, limit)
	rawSorted := make([]string, 0, limit)
	hasMore := false
	for rows.Next() {
		var item SessionSummary
		var deliveryModeRaw, optionsRaw, metaRaw, createdRaw, updatedRaw string
		var titleLocked, learnInt int
		var projectID, approvalMode, approvalExpiresRaw, sandboxMode, sandboxExpiresRaw sql.NullString
		var lastSeqDB int64
		var tainted int
		if err := rows.Scan(
			&item.ID,
			&item.OwnerID,
			&item.AgentID,
			&item.Origin,
			&deliveryModeRaw,
			&item.Title,
			&titleLocked,
			&item.Preview,
			&projectID,
			&approvalMode,
			&approvalExpiresRaw,
			&sandboxMode,
			&sandboxExpiresRaw,
			&optionsRaw,
			&learnInt,
			&metaRaw,
			&createdRaw,
			&updatedRaw,
			&item.SourceSessionID,
			&lastSeqDB,
			&tainted,
		); err != nil {
			return ListSessionsPage{}, classify(fmt.Errorf("scan owner session: %w", err))
		}
		item.DeliveryMode = turn.DeliveryMode(deliveryModeRaw)
		item.TitleLocked = titleLocked != 0
		item.Learn = learnInt != 0
		if projectID.Valid {
			item.ProjectID = projectID.String
		}
		if approvalMode.Valid {
			item.ApprovalMode = approvalMode.String
		}
		if approvalExpiresRaw.Valid {
			exp, pErr := sqlite.ParseTime(approvalExpiresRaw.String)
			if pErr != nil {
				return ListSessionsPage{}, fmt.Errorf("parse session approval_expires_at: %w", pErr)
			}
			expUTC := exp.UTC()
			item.ApprovalExpiresAt = &expUTC
		}
		if sandboxMode.Valid {
			item.SandboxMode = sandboxMode.String
		}
		if sandboxExpiresRaw.Valid {
			exp, pErr := sqlite.ParseTime(sandboxExpiresRaw.String)
			if pErr != nil {
				return ListSessionsPage{}, fmt.Errorf("parse session sandbox_expires_at: %w", pErr)
			}
			expUTC := exp.UTC()
			item.SandboxExpiresAt = &expUTC
		}
		if strings.TrimSpace(optionsRaw) != "" && strings.TrimSpace(optionsRaw) != "{}" {
			if uErr := json.Unmarshal([]byte(optionsRaw), &item.Options); uErr != nil {
				return ListSessionsPage{}, fmt.Errorf("parse session options_json: %w", uErr)
			}
		}
		if len(items) == limit {
			hasMore = true
			break
		}
		if lastSeqDB > 0 {
			seq, seqErr := sequenceFromDB(lastSeqDB)
			if seqErr != nil {
				return ListSessionsPage{}, seqErr
			}
			item.LastSequence = seq
		}
		item.Tainted = tainted != 0
		item.Metadata = json.RawMessage(metaRaw)
		var pErr error
		if item.CreatedAt, pErr = time.Parse(time.RFC3339Nano, createdRaw); pErr != nil {
			return ListSessionsPage{}, fmt.Errorf("parse session created_at: %w", pErr)
		}
		if item.UpdatedAt, pErr = time.Parse(time.RFC3339Nano, updatedRaw); pErr != nil {
			return ListSessionsPage{}, fmt.Errorf("parse session updated_at: %w", pErr)
		}
		items = append(items, item)
		if sort == SessionSortCreated {
			rawSorted = append(rawSorted, createdRaw)
		} else {
			rawSorted = append(rawSorted, updatedRaw)
		}
	}
	if err := rows.Err(); err != nil {
		return ListSessionsPage{}, classify(fmt.Errorf("iterate owner sessions: %w", err))
	}

	page := ListSessionsPage{Sessions: items}
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		page.NextCursor = encodeSessionListCursor(sort, rawSorted[len(rawSorted)-1], last.ID)
		page.HasMore = true
	}
	return page, nil
}

func (s *TurnStore) LatestSessionSequence(ctx context.Context, sessionID string) (uint64, error) {
	if s == nil || s.db == nil {
		return 0, errNilArgument("db")
	}
	if strings.TrimSpace(sessionID) == "" {
		return 0, fault.New(ErrorCodeInvalidArgument, "session_id is required")
	}
	q := sqlite.Conn(ctx, s.db)
	if !rowExists(ctx, q, `SELECT 1 FROM session WHERE id = ?`, sessionID) {
		return 0, fault.New(ErrorCodeSessionNotFound, "session not found")
	}
	segments, err := resolveLineage(ctx, q, sessionID)
	if err != nil {
		return 0, err
	}
	var maxSeq uint64
	if len(segments) > 1 {
		maxSeq = segments[len(segments)-2].MaxSequence
	}
	var ownMax sql.NullInt64
	if err := q.QueryRowContext(ctx, `SELECT MAX(sequence) FROM runtime_event WHERE session_id = ?`, sessionID).Scan(&ownMax); err != nil {
		return 0, classify(fmt.Errorf("read latest sequence for session %s: %w", sessionID, err))
	}
	if ownMax.Valid && ownMax.Int64 > 0 {
		seq, err := sequenceFromDB(ownMax.Int64)
		if err != nil {
			return 0, err
		}
		if seq > maxSeq {
			maxSeq = seq
		}
	}
	return maxSeq, nil
}
