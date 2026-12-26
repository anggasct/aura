package turnstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	defaultSessionAgentID = "main"
	workflowSessionPrefix = "wf-"
	forkSessionPrefix     = "fork:"
)

type SessionService interface {
	Create(ctx context.Context, sess *turn.Session) error
	Get(ctx context.Context, sessionID string) (turn.Session, error)
	ListEvents(ctx context.Context, sessionID string, afterSequence uint64, limit int) ([]turn.Event, error)
}

type sqliteSessionService struct {
	db *sql.DB
}

func NewSessionService(db *sql.DB) SessionService {
	return &sqliteSessionService{db: db}
}

func (s *sqliteSessionService) Create(ctx context.Context, sess *turn.Session) error {
	if sess == nil {
		return errNilArgument("session")
	}
	if strings.HasPrefix(sess.ID, workflowSessionPrefix) {
		return fault.New(
			ErrorCodeInvalidArgument,
			"session ids starting with "+workflowSessionPrefix+" are reserved for workflow runs",
		)
	}
	if strings.HasPrefix(sess.ID, forkSessionPrefix) {
		return fault.New(
			ErrorCodeInvalidArgument,
			"session ids starting with "+forkSessionPrefix+" are reserved for forked sessions",
		)
	}
	return sqlite.RunInTx(ctx, s.db, func(ctx context.Context) error {
		return createSession(ctx, sqlite.Conn(ctx, s.db), sess)
	})
}

func deriveSessionOrigin(sessionID string) string {
	switch {
	case strings.Contains(sessionID, "/discord:"):
		return "discord"
	case strings.Contains(sessionID, "/telegram:"):
		return "telegram"
	case strings.Contains(sessionID, "/http/"):
		return "http"
	case strings.Contains(sessionID, "/email:"):
		return "email"
	case strings.Contains(sessionID, "/terminal/"):
		return "terminal"
	case strings.Contains(sessionID, "/app/"):
		return "app"
	default:
		return ""
	}
}

func createSession(ctx context.Context, q sqlite.Querier, sess *turn.Session) error {
	if sess == nil {
		return errNilArgument("session")
	}
	metadata := sess.Metadata
	if metadata == nil {
		metadata = json.RawMessage(`{}`)
	}
	agentID := sess.AgentID
	if agentID == "" {
		agentID = defaultSessionAgentID
	}
	origin := strings.TrimSpace(sess.Origin)
	if origin == "" {
		origin = deriveSessionOrigin(sess.ID)
	}
	mode := sess.DeliveryMode
	if !turn.IsValidSessionDeliveryMode(mode) {
		return fault.New(ErrorCodeInvalidArgument, fmt.Sprintf("invalid session delivery mode %q", mode))
	}
	title := SanitizeSessionTitle(sess.Title)
	titleLocked := 0
	if sess.TitleLocked && title != "" {
		titleLocked = 1
	}
	projectID := strings.TrimSpace(sess.ProjectID)
	if len(projectID) > 64 {
		return fault.New(ErrorCodeInvalidArgument, "project_id exceeds 64 characters")
	}
	var projectArg any
	if projectID != "" {
		projectArg = projectID
	}
	learnVal := 1
	if (sess.Learn != nil && !*sess.Learn) || (sess.Learn == nil && sess.Options.Learn != nil && !*sess.Options.Learn) {
		learnVal = 0
	}
	_, err := q.ExecContext(ctx,
		`INSERT INTO session (id, owner_id, agent_id, origin, delivery_mode, title, title_locked, project_id, learn, metadata_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.ID, sess.OwnerID, agentID, origin, string(mode), title, titleLocked, projectArg, learnVal, string(metadata), sqlite.FormatTime(sess.CreatedAt), sqlite.FormatTime(sess.UpdatedAt),
	)
	if err != nil {
		if isConstraintUnique(err) {
			return fault.New(
				ErrorCodeSessionIDConflict,
				fmt.Sprintf("session %s already exists", sess.ID),
			)
		}
		return classify(fmt.Errorf("create session %s: %w", sess.ID, err))
	}
	return nil
}

func (s *sqliteSessionService) Get(ctx context.Context, id string) (turn.Session, error) {
	var sess turn.Session
	var deliveryMode, metadata, optionsRaw, createdAt, updatedAt string
	var titleLocked, learnInt int
	var projectID, approvalMode, approvalExpiresRaw, sandboxMode, sandboxExpiresRaw sql.NullString
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT id, owner_id, agent_id, origin, delivery_mode, title, title_locked, project_id, approval_mode, approval_expires_at, sandbox_mode, sandbox_expires_at, options_json, learn, metadata_json, created_at, updated_at FROM session WHERE id = ?`, id,
	).Scan(&sess.ID, &sess.OwnerID, &sess.AgentID, &sess.Origin, &deliveryMode, &sess.Title, &titleLocked, &projectID, &approvalMode, &approvalExpiresRaw, &sandboxMode, &sandboxExpiresRaw, &optionsRaw, &learnInt, &metadata, &createdAt, &updatedAt)
	if err != nil {
		return turn.Session{}, classify(fmt.Errorf("get session %s: %w", id, err))
	}
	sess.DeliveryMode = turn.DeliveryMode(deliveryMode)
	sess.TitleLocked = titleLocked != 0
	learnEnabled := learnInt != 0
	sess.Learn = &learnEnabled
	if projectID.Valid {
		sess.ProjectID = projectID.String
	}
	if approvalMode.Valid {
		sess.ApprovalMode = approvalMode.String
	}
	if approvalExpiresRaw.Valid {
		exp, pErr := sqlite.ParseTime(approvalExpiresRaw.String)
		if pErr != nil {
			return turn.Session{}, fmt.Errorf("parse approval_expires_at for session %s: %w", id, pErr)
		}
		expUTC := exp.UTC()
		sess.ApprovalExpiresAt = &expUTC
	}
	if sandboxMode.Valid {
		sess.SandboxMode = sandboxMode.String
	}
	if sandboxExpiresRaw.Valid {
		exp, pErr := sqlite.ParseTime(sandboxExpiresRaw.String)
		if pErr != nil {
			return turn.Session{}, fmt.Errorf("parse sandbox_expires_at for session %s: %w", id, pErr)
		}
		expUTC := exp.UTC()
		sess.SandboxExpiresAt = &expUTC
	}
	if strings.TrimSpace(optionsRaw) != "" && strings.TrimSpace(optionsRaw) != "{}" {
		if uErr := json.Unmarshal([]byte(optionsRaw), &sess.Options); uErr != nil {
			return turn.Session{}, fmt.Errorf("parse options_json for session %s: %w", id, uErr)
		}
	}
	sess.Metadata = json.RawMessage(metadata)
	if sess.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt); err != nil {
		return turn.Session{}, fmt.Errorf("parse created_at for session %s: %w", id, err)
	}
	if sess.UpdatedAt, err = time.Parse(time.RFC3339Nano, updatedAt); err != nil {
		return turn.Session{}, fmt.Errorf("parse updated_at for session %s: %w", id, err)
	}
	return sess, nil
}

func (s *sqliteSessionService) ListEvents(ctx context.Context, sessionID string, afterSequence uint64, limit int) ([]turn.Event, error) {
	if limit < 0 {
		return nil, fault.New(
			ErrorCodeInvalidArgument,
			"limit must not be negative",
		)
	}
	return listLineageEvents(ctx, sqlite.Conn(ctx, s.db), sessionID, afterSequence, limit)
}
