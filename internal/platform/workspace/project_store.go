package workspace

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	MaxActiveProjects        = 100
	MaxFoldersPerProject     = 8
	MaxProjectIDLen          = 64
	MaxProjectSlugLen        = 64
	MaxProjectNameLen        = 120
	MaxProjectInstructions   = 8192
	MaxProjectPersonaIDLen   = 64
	MaxProjectModelRouteLen  = 128
	MaxProjectFolderAliasLen = 64
	MaxProjectDeviceIDLen    = 64
	MaxProjectRootPathLen    = 1024

	FolderLocationStation = "station"
	FolderLocationNode    = "node"

	ProjectHostKindNone    = "none"
	ProjectHostKindStation = "station"
	ProjectHostKindNode    = "node"

	internalSessionExclusionSQL = "NOT (id GLOB 'wf-*' OR id GLOB 'cron:*' OR id GLOB 'child:*' OR id GLOB 'child/*' OR id GLOB 'broadcast:*')"
)

var validProjectColors = map[string]struct{}{
	"":        {},
	"cobalt":  {},
	"emerald": {},
	"amber":   {},
	"violet":  {},
	"rose":    {},
	"slate":   {},
}

var validProjectIcons = map[string]struct{}{
	"":         {},
	"folder":   {},
	"code":     {},
	"terminal": {},
	"globe":    {},
	"cpu":      {},
	"book":     {},
	"layers":   {},
}

type Project struct {
	ID                  string          `json:"id"`
	OwnerID             string          `json:"owner_id"`
	Slug                string          `json:"slug"`
	Name                string          `json:"name"`
	Instructions        string          `json:"instructions"`
	DefaultPersonaID    string          `json:"default_persona_id,omitempty"`
	DefaultModelRoute   string          `json:"default_model_route,omitempty"`
	DefaultApprovalMode string          `json:"default_approval_mode,omitempty"`
	ApprovalExpiresAt   *time.Time      `json:"approval_expires_at,omitempty"`
	DefaultSandboxMode  string          `json:"default_sandbox_mode,omitempty"`
	Color               string          `json:"color"`
	Icon                string          `json:"icon"`
	Pinned              bool            `json:"pinned"`
	Archived            bool            `json:"archived"`
	Folders             []ProjectFolder `json:"folders"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
}

func (p *Project) HostKind() string {
	if p == nil || len(p.Folders) == 0 {
		return ProjectHostKindNone
	}
	if p.Folders[0].Location == FolderLocationNode {
		return ProjectHostKindNode
	}
	return ProjectHostKindStation
}

func (p *Project) DeviceID() string {
	if p == nil || len(p.Folders) == 0 || p.Folders[0].Location != FolderLocationNode {
		return ""
	}
	return p.Folders[0].DeviceID
}

func (p *Project) PrimaryFolder() (ProjectFolder, bool) {
	if p == nil || len(p.Folders) == 0 {
		return ProjectFolder{}, false
	}
	for i := range p.Folders {
		if p.Folders[i].IsPrimary {
			return p.Folders[i], true
		}
	}
	return p.Folders[0], true
}

type ProjectFolder struct {
	ID               string    `json:"id"`
	ProjectID        string    `json:"project_id"`
	OwnerID          string    `json:"owner_id"`
	Alias            string    `json:"alias"`
	Location         string    `json:"location"`
	DeviceID         string    `json:"device_id,omitempty"`
	RootPath         string    `json:"root_path,omitempty"`
	WorkspaceAlias   string    `json:"workspace_alias,omitempty"`
	ReadOnly         bool      `json:"read_only"`
	IsPrimary        bool      `json:"is_primary"`
	OwnerApproved    bool      `json:"owner_approved"`
	RootDigestSHA256 string    `json:"root_digest_sha256,omitempty"`
	ApprovedAt       string    `json:"approved_at,omitempty"`
	ApprovedBy       string    `json:"approved_by,omitempty"`
	SortOrder        int       `json:"sort_order"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type ProjectSessionStats struct {
	SessionCount  int        `json:"session_count"`
	LastSessionAt *time.Time `json:"last_session_at,omitempty"`
}

type OwnerSessionCounts struct {
	ByProject           map[string]ProjectSessionStats `json:"by_project"`
	GeneralSessionCount int                            `json:"general_session_count"`
}

type AddProjectFolderInput struct {
	Alias            string `json:"alias,omitempty"`
	Location         string `json:"location"`
	DeviceID         string `json:"device_id,omitempty"`
	RootPath         string `json:"root_path,omitempty"`
	WorkspaceAlias   string `json:"workspace_alias,omitempty"`
	ReadOnly         bool   `json:"read_only"`
	IsPrimary        bool   `json:"is_primary"`
	OwnerApproved    bool   `json:"owner_approved"`
	RootDigestSHA256 string `json:"root_digest_sha256,omitempty"`
	ApprovedAt       string `json:"approved_at,omitempty"`
	ApprovedBy       string `json:"approved_by,omitempty"`
	SortOrder        *int   `json:"sort_order,omitempty"`
}

type CreateProjectRequest struct {
	OwnerID             string                  `json:"owner_id"`
	Slug                string                  `json:"slug,omitempty"`
	Name                string                  `json:"name"`
	Instructions        string                  `json:"instructions,omitempty"`
	DefaultPersonaID    string                  `json:"default_persona_id,omitempty"`
	DefaultModelRoute   string                  `json:"default_model_route,omitempty"`
	DefaultApprovalMode string                  `json:"default_approval_mode,omitempty"`
	ApprovalExpiresAt   *time.Time              `json:"approval_expires_at,omitempty"`
	DefaultSandboxMode  string                  `json:"default_sandbox_mode,omitempty"`
	Color               string                  `json:"color,omitempty"`
	Icon                string                  `json:"icon,omitempty"`
	Pinned              bool                    `json:"pinned"`
	Folders             []AddProjectFolderInput `json:"folders,omitempty"`
}

type UpdateProjectRequest struct {
	OwnerID              string     `json:"owner_id"`
	ProjectID            string     `json:"project_id"`
	Slug                 *string    `json:"slug,omitempty"`
	Name                 *string    `json:"name,omitempty"`
	Instructions         *string    `json:"instructions,omitempty"`
	DefaultPersonaID     *string    `json:"default_persona_id,omitempty"`
	DefaultModelRoute    *string    `json:"default_model_route,omitempty"`
	DefaultApprovalMode  *string    `json:"default_approval_mode,omitempty"`
	ApprovalExpiresAt    *time.Time `json:"approval_expires_at,omitempty"`
	UpdateApprovalExpiry bool       `json:"update_approval_expiry,omitempty"`
	DefaultSandboxMode   *string    `json:"default_sandbox_mode,omitempty"`
	Color                *string    `json:"color,omitempty"`
	Icon                 *string    `json:"icon,omitempty"`
	Pinned               *bool      `json:"pinned,omitempty"`
}

type AddProjectFolderRequest struct {
	OwnerID   string                `json:"owner_id"`
	ProjectID string                `json:"project_id"`
	Folder    AddProjectFolderInput `json:"folder"`
}

type UpdateProjectFolderRequest struct {
	OwnerID          string  `json:"owner_id"`
	ProjectID        string  `json:"project_id"`
	FolderID         string  `json:"folder_id"`
	Alias            *string `json:"alias,omitempty"`
	RootPath         *string `json:"root_path,omitempty"`
	ReadOnly         *bool   `json:"read_only,omitempty"`
	IsPrimary        *bool   `json:"is_primary,omitempty"`
	SortOrder        *int    `json:"sort_order,omitempty"`
	OwnerApproved    *bool   `json:"owner_approved,omitempty"`
	RootDigestSHA256 *string `json:"root_digest_sha256,omitempty"`
	ApprovedAt       *string `json:"approved_at,omitempty"`
	ApprovedBy       *string `json:"approved_by,omitempty"`
}

type ProjectStoreDeps struct {
	DB              *sql.DB
	StorageDataRoot string
	SecretScreen    secret.Screen
	Clock           func() time.Time
}

type ProjectStore struct {
	db              *sql.DB
	storageDataRoot string
	secretScreen    secret.Screen
	clock           func() time.Time
}

func NewProjectStore(deps *ProjectStoreDeps) (*ProjectStore, error) {
	if deps == nil || deps.DB == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "project store requires a database")
	}
	clock := deps.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &ProjectStore{
		db:              deps.DB,
		storageDataRoot: strings.TrimSpace(deps.StorageDataRoot),
		secretScreen:    deps.SecretScreen,
		clock:           clock,
	}, nil
}

func (s *ProjectStore) StorageDataRoot() string {
	if s == nil {
		return ""
	}
	return s.storageDataRoot
}

func (s *ProjectStore) ValidateStationPath(ctx context.Context, ownerID, projectID, rawPath string) (ValidatedStationRoot, error) {
	if s == nil || s.db == nil {
		return ValidatedStationRoot{}, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	var existingRoots []string
	if trimmedProject := strings.TrimSpace(projectID); trimmedProject != "" {
		owner := strings.TrimSpace(ownerID)
		if owner == "" {
			return ValidatedStationRoot{}, fault.New(ErrorCodeInvalidArgument, "owner_id is required when project_id is provided")
		}
		proj, err := s.GetProject(ctx, owner, trimmedProject)
		if err != nil {
			return ValidatedStationRoot{}, err
		}
		if proj.HostKind() == ProjectHostKindNode {
			return ValidatedStationRoot{}, fault.New(ErrorCodeProjectFolderHostMismatch, "project is bound to a remote node and cannot attach station folders")
		}
		existingRoots = make([]string, 0, len(proj.Folders))
		for i := range proj.Folders {
			if proj.Folders[i].Location == FolderLocationStation {
				existingRoots = append(existingRoots, proj.Folders[i].RootPath)
			}
		}
	}
	return ValidateStationFolderPath(rawPath, s.storageDataRoot, existingRoots)
}

func (s *ProjectStore) CreateProject(ctx context.Context, req *CreateProjectRequest) (Project, error) {
	if s == nil || s.db == nil {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	if req == nil {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "create project request must not be nil")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	if ownerID == "" {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	name, err := validateProjectName(req.Name)
	if err != nil {
		return Project{}, err
	}
	slug, err := validateOrDeriveSlug(req.Slug, name)
	if err != nil {
		return Project{}, err
	}
	if err := s.validateProjectInstructions(req.Instructions); err != nil {
		return Project{}, err
	}
	personaID, modelRoute, color, icon, err := validateProjectMetaFields(
		req.DefaultPersonaID, req.DefaultModelRoute, req.Color, req.Icon,
	)
	if err != nil {
		return Project{}, err
	}
	approvalMode, sandboxMode, err := validateProjectSecurityModes(req.DefaultApprovalMode, req.DefaultSandboxMode)
	if err != nil {
		return Project{}, err
	}
	if len(req.Folders) > MaxFoldersPerProject {
		return Project{}, fault.New(ErrorCodeProjectFolderLimitExceeded, "project cannot have more than 8 folders")
	}

	explicitPrimaryCount := 0
	for i := range req.Folders {
		if req.Folders[i].IsPrimary {
			explicitPrimaryCount++
		}
	}
	if explicitPrimaryCount > 1 {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "at most one folder may be marked as primary")
	}

	projectID, err := newPrefixedID("proj_")
	if err != nil {
		return Project{}, err
	}
	now := s.clock().UTC()
	nowRaw := sqlite.FormatTime(now)

	var created Project
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var activeCount int
		if qErr := conn.QueryRowContext(txCtx, `SELECT COUNT(*) FROM project WHERE owner_id = ? AND archived = 0`, ownerID).Scan(&activeCount); qErr != nil {
			return sqlite.Classify(fmt.Errorf("workspace: count active projects: %w", qErr))
		}
		if activeCount >= MaxActiveProjects {
			return fault.New(ErrorCodeProjectLimitExceeded, "active project limit exceeded")
		}

		var approvalExpiresArg any
		if approvalMode == "bypass" && req.ApprovalExpiresAt != nil && !req.ApprovalExpiresAt.IsZero() {
			approvalExpiresArg = sqlite.FormatTime(req.ApprovalExpiresAt.UTC())
		}
		_, execErr := conn.ExecContext(
			txCtx,
			`INSERT INTO project (
				id, owner_id, slug, name, instructions, default_persona_id, default_model_route,
				default_approval_mode, approval_expires_at, default_sandbox_mode,
				color, icon, pinned, archived, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			projectID, ownerID, slug, name, req.Instructions, personaID, modelRoute,
			nullableProjectMode(approvalMode), approvalExpiresArg, nullableProjectMode(sandboxMode),
			color, icon, boolToInt(req.Pinned), nowRaw, nowRaw,
		)
		if execErr != nil {
			if isUniqueConstraint(execErr) {
				return fault.New(ErrorCodeProjectSlugConflict, "project slug already exists")
			}
			return sqlite.Classify(fmt.Errorf("workspace: insert project: %w", execErr))
		}

		folders := make([]ProjectFolder, 0, len(req.Folders))
		for i := range req.Folders {
			input := req.Folders[i]
			if explicitPrimaryCount == 0 && i == 0 {
				input.IsPrimary = true
			}
			folder, fErr := s.insertFolderInTx(txCtx, conn, ownerID, projectID, folders, &input, now, nowRaw)
			if fErr != nil {
				return fErr
			}
			folders = append(folders, folder)
		}

		loaded, lErr := loadProjectInTx(txCtx, conn, ownerID, projectID)
		if lErr != nil {
			return lErr
		}
		created = loaded
		return nil
	})
	if err != nil {
		return Project{}, err
	}
	return created, nil
}

func (s *ProjectStore) GetProject(ctx context.Context, ownerID, projectID string) (Project, error) {
	if s == nil || s.db == nil {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	id := strings.TrimSpace(projectID)
	if owner == "" || id == "" {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "owner_id and project_id are required")
	}
	return loadProjectInTx(ctx, sqlite.Conn(ctx, s.db), owner, id)
}

func (s *ProjectStore) GetProjectBySlug(ctx context.Context, ownerID, slug string) (Project, error) {
	if s == nil || s.db == nil {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	trimmedSlug := strings.TrimSpace(slug)
	if owner == "" || trimmedSlug == "" {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "owner_id and slug are required")
	}
	conn := sqlite.Conn(ctx, s.db)
	var id string
	if err := conn.QueryRowContext(ctx, `SELECT id FROM project WHERE owner_id = ? AND slug = ?`, owner, trimmedSlug).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Project{}, fault.New(ErrorCodeProjectNotFound, "project not found")
		}
		return Project{}, sqlite.Classify(fmt.Errorf("workspace: lookup project by slug: %w", err))
	}
	return loadProjectInTx(ctx, conn, owner, id)
}

func (s *ProjectStore) ResolveProjectRef(ctx context.Context, ownerID, idOrSlug string) (Project, error) {
	if s == nil || s.db == nil {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	ref := strings.TrimSpace(idOrSlug)
	if owner == "" || ref == "" {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "owner_id and project reference are required")
	}
	proj, err := s.GetProject(ctx, owner, ref)
	if err == nil {
		return proj, nil
	}
	if !fault.HasCode(err, ErrorCodeProjectNotFound) {
		return Project{}, err
	}
	return s.GetProjectBySlug(ctx, owner, ref)
}

func (s *ProjectStore) ListProjects(ctx context.Context, ownerID string, includeArchived bool) ([]Project, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	conn := sqlite.Conn(ctx, s.db)

	query := `SELECT id, owner_id, slug, name, instructions, default_persona_id, default_model_route,
		default_approval_mode, approval_expires_at, default_sandbox_mode,
		color, icon, pinned, archived, created_at, updated_at
		FROM project
		WHERE owner_id = ?`
	if !includeArchived {
		query += ` AND archived = 0`
	}
	query += ` ORDER BY archived ASC, pinned DESC, updated_at DESC, id ASC`

	rows, err := conn.QueryContext(ctx, query, owner)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("workspace: list projects: %w", err))
	}
	defer func() { _ = rows.Close() }()

	projects := make([]Project, 0)
	indexByID := make(map[string]int)
	for rows.Next() {
		p, scanErr := scanProject(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		p.Folders = make([]ProjectFolder, 0)
		indexByID[p.ID] = len(projects)
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("workspace: iterate projects: %w", err))
	}
	if len(projects) == 0 {
		return projects, nil
	}

	folderRows, err := conn.QueryContext(
		ctx,
		`SELECT id, project_id, owner_id, alias, location, device_id, root_path, workspace_alias,
			read_only, is_primary, owner_approved, root_digest_sha256, approved_at, approved_by,
			sort_order, created_at, updated_at
		FROM project_folder
		WHERE owner_id = ?
		ORDER BY project_id ASC, is_primary DESC, sort_order ASC, id ASC`,
		owner,
	)
	if err != nil {
		return nil, sqlite.Classify(fmt.Errorf("workspace: list project folders: %w", err))
	}
	defer func() { _ = folderRows.Close() }()

	for folderRows.Next() {
		f, scanErr := scanProjectFolder(folderRows)
		if scanErr != nil {
			return nil, scanErr
		}
		if idx, ok := indexByID[f.ProjectID]; ok {
			projects[idx].Folders = append(projects[idx].Folders, f)
		}
	}
	if err := folderRows.Err(); err != nil {
		return nil, sqlite.Classify(fmt.Errorf("workspace: iterate project folders: %w", err))
	}
	return projects, nil
}

func (s *ProjectStore) UpdateProject(ctx context.Context, req *UpdateProjectRequest) (Project, error) {
	if s == nil || s.db == nil {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	if req == nil {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "update project request must not be nil")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	projectID := strings.TrimSpace(req.ProjectID)
	if ownerID == "" || projectID == "" {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "owner_id and project_id are required")
	}

	var updated Project
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		current, err := loadProjectInTx(txCtx, conn, ownerID, projectID)
		if err != nil {
			return err
		}

		name := current.Name
		if req.Name != nil {
			name, err = validateProjectName(*req.Name)
			if err != nil {
				return err
			}
		}
		slug := current.Slug
		if req.Slug != nil {
			slug, err = validateExplicitSlug(*req.Slug)
			if err != nil {
				return err
			}
		}
		instructions := current.Instructions
		if req.Instructions != nil {
			if err := s.validateProjectInstructions(*req.Instructions); err != nil {
				return err
			}
			instructions = *req.Instructions
		}
		personaID := current.DefaultPersonaID
		if req.DefaultPersonaID != nil {
			personaID = *req.DefaultPersonaID
		}
		modelRoute := current.DefaultModelRoute
		if req.DefaultModelRoute != nil {
			modelRoute = *req.DefaultModelRoute
		}
		color := current.Color
		if req.Color != nil {
			color = *req.Color
		}
		icon := current.Icon
		if req.Icon != nil {
			icon = *req.Icon
		}
		personaID, modelRoute, color, icon, err = validateProjectMetaFields(personaID, modelRoute, color, icon)
		if err != nil {
			return err
		}
		approvalMode := current.DefaultApprovalMode
		if req.DefaultApprovalMode != nil {
			approvalMode = *req.DefaultApprovalMode
		}
		sandboxMode := current.DefaultSandboxMode
		if req.DefaultSandboxMode != nil {
			sandboxMode = *req.DefaultSandboxMode
		}
		approvalMode, sandboxMode, err = validateProjectSecurityModes(approvalMode, sandboxMode)
		if err != nil {
			return err
		}
		approvalExpires := current.ApprovalExpiresAt
		if req.DefaultApprovalMode != nil {
			if approvalMode != "bypass" {
				approvalExpires = nil
			} else if req.UpdateApprovalExpiry {
				approvalExpires = req.ApprovalExpiresAt
			}
		} else if req.UpdateApprovalExpiry {
			if approvalMode == "bypass" {
				approvalExpires = req.ApprovalExpiresAt
			} else {
				approvalExpires = nil
			}
		}
		var approvalExpiresArg any
		if approvalMode == "bypass" && approvalExpires != nil && !approvalExpires.IsZero() {
			approvalExpiresArg = sqlite.FormatTime(approvalExpires.UTC())
		}
		pinned := current.Pinned
		if req.Pinned != nil {
			pinned = *req.Pinned
		}

		nowRaw := sqlite.FormatTime(s.clock().UTC())
		_, execErr := conn.ExecContext(
			txCtx,
			`UPDATE project
			SET slug = ?, name = ?, instructions = ?, default_persona_id = ?, default_model_route = ?,
				default_approval_mode = ?, approval_expires_at = ?, default_sandbox_mode = ?,
				color = ?, icon = ?, pinned = ?, updated_at = ?
			WHERE id = ? AND owner_id = ?`,
			slug, name, instructions, personaID, modelRoute,
			nullableProjectMode(approvalMode), approvalExpiresArg, nullableProjectMode(sandboxMode),
			color, icon, boolToInt(pinned), nowRaw, projectID, ownerID,
		)
		if execErr != nil {
			if isUniqueConstraint(execErr) {
				return fault.New(ErrorCodeProjectSlugConflict, "project slug already exists")
			}
			return sqlite.Classify(fmt.Errorf("workspace: update project: %w", execErr))
		}
		updated, err = loadProjectInTx(txCtx, conn, ownerID, projectID)
		return err
	})
	if err != nil {
		return Project{}, err
	}
	return updated, nil
}

func (s *ProjectStore) SetProjectArchived(ctx context.Context, ownerID, projectID string, archived bool) (Project, error) {
	if s == nil || s.db == nil {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	id := strings.TrimSpace(projectID)
	if owner == "" || id == "" {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "owner_id and project_id are required")
	}

	var updated Project
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		current, err := loadProjectInTx(txCtx, conn, owner, id)
		if err != nil {
			return err
		}
		if !archived && current.Archived {
			var activeCount int
			if qErr := conn.QueryRowContext(txCtx, `SELECT COUNT(*) FROM project WHERE owner_id = ? AND archived = 0`, owner).Scan(&activeCount); qErr != nil {
				return sqlite.Classify(fmt.Errorf("workspace: count active projects: %w", qErr))
			}
			if activeCount >= MaxActiveProjects {
				return fault.New(ErrorCodeProjectLimitExceeded, "active project limit exceeded")
			}
		}
		nowRaw := sqlite.FormatTime(s.clock().UTC())
		if _, execErr := conn.ExecContext(
			txCtx,
			`UPDATE project SET archived = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
			boolToInt(archived), nowRaw, id, owner,
		); execErr != nil {
			return sqlite.Classify(fmt.Errorf("workspace: update project archive state: %w", execErr))
		}
		updated, err = loadProjectInTx(txCtx, conn, owner, id)
		return err
	})
	if err != nil {
		return Project{}, err
	}
	return updated, nil
}

func (s *ProjectStore) DeleteProject(ctx context.Context, ownerID, projectID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	id := strings.TrimSpace(projectID)
	if owner == "" || id == "" {
		return 0, fault.New(ErrorCodeInvalidArgument, "owner_id and project_id are required")
	}

	var detached int
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var exists int
		if qErr := conn.QueryRowContext(txCtx, `SELECT 1 FROM project WHERE id = ? AND owner_id = ?`, id, owner).Scan(&exists); qErr != nil {
			if errors.Is(qErr, sql.ErrNoRows) {
				return fault.New(ErrorCodeProjectNotFound, "project not found")
			}
			return sqlite.Classify(fmt.Errorf("workspace: check project before delete: %w", qErr))
		}

		res, detachErr := conn.ExecContext(
			txCtx,
			`UPDATE session SET project_id = NULL, updated_at = updated_at WHERE owner_id = ? AND project_id = ?`,
			owner, id,
		)
		if detachErr != nil {
			return sqlite.Classify(fmt.Errorf("workspace: detach project sessions: %w", detachErr))
		}
		affected, rErr := res.RowsAffected()
		if rErr != nil {
			return sqlite.Classify(fmt.Errorf("workspace: count detached sessions: %w", rErr))
		}
		detached = int(affected)

		if _, delErr := conn.ExecContext(txCtx, `DELETE FROM project WHERE id = ? AND owner_id = ?`, id, owner); delErr != nil {
			return sqlite.Classify(fmt.Errorf("workspace: delete project: %w", delErr))
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return detached, nil
}

func (s *ProjectStore) AddFolder(ctx context.Context, req *AddProjectFolderRequest) (Project, ProjectFolder, error) {
	if s == nil || s.db == nil {
		return Project{}, ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	if req == nil {
		return Project{}, ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "add folder request must not be nil")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	projectID := strings.TrimSpace(req.ProjectID)
	if ownerID == "" || projectID == "" {
		return Project{}, ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "owner_id and project_id are required")
	}

	now := s.clock().UTC()
	nowRaw := sqlite.FormatTime(now)
	var updated Project
	var added ProjectFolder

	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		proj, err := loadProjectInTx(txCtx, conn, ownerID, projectID)
		if err != nil {
			return err
		}
		if proj.Archived {
			return fault.New(ErrorCodeProjectArchived, "archived project cannot attach folders")
		}
		folder, err := s.insertFolderInTx(txCtx, conn, ownerID, projectID, proj.Folders, &req.Folder, now, nowRaw)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(txCtx, `UPDATE project SET updated_at = ? WHERE id = ? AND owner_id = ?`, nowRaw, projectID, ownerID); err != nil {
			return sqlite.Classify(fmt.Errorf("workspace: touch project after folder add: %w", err))
		}
		updated, err = loadProjectInTx(txCtx, conn, ownerID, projectID)
		if err != nil {
			return err
		}
		added = folder
		return nil
	})
	if err != nil {
		return Project{}, ProjectFolder{}, err
	}
	return updated, added, nil
}

func (s *ProjectStore) UpdateFolder(ctx context.Context, req *UpdateProjectFolderRequest) (Project, ProjectFolder, error) {
	if s == nil || s.db == nil {
		return Project{}, ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	if req == nil {
		return Project{}, ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "update folder request must not be nil")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	projectID := strings.TrimSpace(req.ProjectID)
	folderID := strings.TrimSpace(req.FolderID)
	if ownerID == "" || projectID == "" || folderID == "" {
		return Project{}, ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "owner_id, project_id, and folder_id are required")
	}

	nowRaw := sqlite.FormatTime(s.clock().UTC())
	var updatedProj Project
	var updatedFolder ProjectFolder

	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		proj, err := loadProjectInTx(txCtx, conn, ownerID, projectID)
		if err != nil {
			return err
		}
		if proj.Archived {
			return fault.New(ErrorCodeProjectArchived, "archived project folders cannot be modified")
		}

		targetIdx := -1
		for i := range proj.Folders {
			if proj.Folders[i].ID == folderID {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			return fault.New(ErrorCodeProjectFolderNotFound, "project folder not found")
		}
		target := proj.Folders[targetIdx]

		alias := target.Alias
		if req.Alias != nil {
			trimmedAlias := strings.TrimSpace(*req.Alias)
			if !isValidProjectIdentifier(trimmedAlias) {
				return fault.New(ErrorCodeInvalidArgument, "folder alias must match [a-z0-9][a-z0-9_-]{0,63}")
			}
			for i := range proj.Folders {
				if proj.Folders[i].ID != folderID && proj.Folders[i].Alias == trimmedAlias {
					return fault.New(ErrorCodeProjectFolderAliasConflict, "folder alias already exists in project")
				}
			}
			alias = trimmedAlias
		}

		rootPath := target.RootPath
		rootDigest := target.RootDigestSHA256
		if req.RootPath != nil {
			if target.Location != FolderLocationStation {
				return fault.New(ErrorCodeInvalidArgument, "root_path can only be updated on station folders")
			}
			otherStationRoots := make([]string, 0, len(proj.Folders))
			for i := range proj.Folders {
				if proj.Folders[i].ID != folderID && proj.Folders[i].Location == FolderLocationStation {
					otherStationRoots = append(otherStationRoots, proj.Folders[i].RootPath)
				}
			}
			validated, vErr := ValidateStationFolderPath(*req.RootPath, s.storageDataRoot, otherStationRoots)
			if vErr != nil {
				return vErr
			}
			rootPath = validated.CanonicalPath
			rootDigest = validated.RootDigestSHA256
		}
		if req.RootDigestSHA256 != nil {
			d := strings.TrimSpace(*req.RootDigestSHA256)
			if d != "" && len(d) != 64 {
				return fault.New(ErrorCodeInvalidArgument, "root_digest_sha256 must be empty or 64 hex characters")
			}
			rootDigest = d
		}

		readOnly := target.ReadOnly
		if req.ReadOnly != nil {
			readOnly = *req.ReadOnly
		}

		isPrimary := target.IsPrimary
		if req.IsPrimary != nil {
			if !*req.IsPrimary && target.IsPrimary {
				return fault.New(ErrorCodeInvalidArgument, "cannot clear primary folder directly; promote another folder instead")
			}
			isPrimary = *req.IsPrimary
		}

		sortOrder := target.SortOrder
		if req.SortOrder != nil {
			if *req.SortOrder < 0 {
				return fault.New(ErrorCodeInvalidArgument, "sort_order must be non-negative")
			}
			sortOrder = *req.SortOrder
		}

		ownerApproved := target.OwnerApproved
		if req.OwnerApproved != nil {
			ownerApproved = *req.OwnerApproved
		}
		approvedAt := target.ApprovedAt
		if req.ApprovedAt != nil {
			approvedAt = strings.TrimSpace(*req.ApprovedAt)
		}
		approvedBy := target.ApprovedBy
		if req.ApprovedBy != nil {
			approvedBy = strings.TrimSpace(*req.ApprovedBy)
		}

		if isPrimary && !target.IsPrimary {
			if _, clearErr := conn.ExecContext(
				txCtx,
				`UPDATE project_folder SET is_primary = 0, updated_at = ? WHERE project_id = ? AND owner_id = ? AND is_primary = 1`,
				nowRaw, projectID, ownerID,
			); clearErr != nil {
				return sqlite.Classify(fmt.Errorf("workspace: clear previous primary folder: %w", clearErr))
			}
		}

		_, execErr := conn.ExecContext(
			txCtx,
			`UPDATE project_folder
			SET alias = ?, root_path = ?, read_only = ?, is_primary = ?, owner_approved = ?,
				root_digest_sha256 = ?, approved_at = ?, approved_by = ?, sort_order = ?, updated_at = ?
			WHERE id = ? AND project_id = ? AND owner_id = ?`,
			alias, rootPath, boolToInt(readOnly), boolToInt(isPrimary), boolToInt(ownerApproved),
			rootDigest, approvedAt, approvedBy, sortOrder, nowRaw,
			folderID, projectID, ownerID,
		)
		if execErr != nil {
			if isUniqueConstraint(execErr) {
				return fault.New(ErrorCodeProjectFolderAliasConflict, "folder alias or path conflict")
			}
			return sqlite.Classify(fmt.Errorf("workspace: update project folder: %w", execErr))
		}
		if _, touchErr := conn.ExecContext(txCtx, `UPDATE project SET updated_at = ? WHERE id = ? AND owner_id = ?`, nowRaw, projectID, ownerID); touchErr != nil {
			return sqlite.Classify(fmt.Errorf("workspace: touch project after folder update: %w", touchErr))
		}

		updatedProj, err = loadProjectInTx(txCtx, conn, ownerID, projectID)
		if err != nil {
			return err
		}
		for i := range updatedProj.Folders {
			if updatedProj.Folders[i].ID == folderID {
				updatedFolder = updatedProj.Folders[i]
				break
			}
		}
		return nil
	})
	if err != nil {
		return Project{}, ProjectFolder{}, err
	}
	return updatedProj, updatedFolder, nil
}

func (s *ProjectStore) RemoveFolder(ctx context.Context, ownerID, projectID, folderID string) (Project, error) {
	if s == nil || s.db == nil {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	projID := strings.TrimSpace(projectID)
	fldID := strings.TrimSpace(folderID)
	if owner == "" || projID == "" || fldID == "" {
		return Project{}, fault.New(ErrorCodeInvalidArgument, "owner_id, project_id, and folder_id are required")
	}

	nowRaw := sqlite.FormatTime(s.clock().UTC())
	var updated Project
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		proj, err := loadProjectInTx(txCtx, conn, owner, projID)
		if err != nil {
			return err
		}

		var removedPrimary bool
		found := false
		for i := range proj.Folders {
			if proj.Folders[i].ID == fldID {
				found = true
				removedPrimary = proj.Folders[i].IsPrimary
				break
			}
		}
		if !found {
			return fault.New(ErrorCodeProjectFolderNotFound, "project folder not found")
		}

		if _, delErr := conn.ExecContext(txCtx, `DELETE FROM project_folder WHERE id = ? AND project_id = ? AND owner_id = ?`, fldID, projID, owner); delErr != nil {
			return sqlite.Classify(fmt.Errorf("workspace: delete project folder: %w", delErr))
		}

		if removedPrimary {
			var nextID string
			qErr := conn.QueryRowContext(
				txCtx,
				`SELECT id FROM project_folder WHERE project_id = ? AND owner_id = ? ORDER BY sort_order ASC, id ASC LIMIT 1`,
				projID, owner,
			).Scan(&nextID)
			if qErr == nil && nextID != "" {
				if _, promErr := conn.ExecContext(
					txCtx,
					`UPDATE project_folder SET is_primary = 1, updated_at = ? WHERE id = ? AND project_id = ? AND owner_id = ?`,
					nowRaw, nextID, projID, owner,
				); promErr != nil {
					return sqlite.Classify(fmt.Errorf("workspace: promote next primary folder: %w", promErr))
				}
			} else if qErr != nil && !errors.Is(qErr, sql.ErrNoRows) {
				return sqlite.Classify(fmt.Errorf("workspace: select replacement primary folder: %w", qErr))
			}
		}

		if _, touchErr := conn.ExecContext(txCtx, `UPDATE project SET updated_at = ? WHERE id = ? AND owner_id = ?`, nowRaw, projID, owner); touchErr != nil {
			return sqlite.Classify(fmt.Errorf("workspace: touch project after folder remove: %w", touchErr))
		}
		updated, err = loadProjectInTx(txCtx, conn, owner, projID)
		return err
	})
	if err != nil {
		return Project{}, err
	}
	return updated, nil
}

func (s *ProjectStore) SessionCounts(ctx context.Context, ownerID string) (OwnerSessionCounts, error) {
	if s == nil || s.db == nil {
		return OwnerSessionCounts{}, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	owner := strings.TrimSpace(ownerID)
	if owner == "" {
		return OwnerSessionCounts{}, fault.New(ErrorCodeInvalidArgument, "owner_id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(
		ctx,
		`SELECT COALESCE(project_id, ''), COUNT(*), COALESCE(MAX(updated_at), '')
		FROM session
		WHERE owner_id = ? AND `+internalSessionExclusionSQL+`
		GROUP BY COALESCE(project_id, '')`,
		owner,
	)
	if err != nil {
		return OwnerSessionCounts{}, sqlite.Classify(fmt.Errorf("workspace: count sessions by project: %w", err))
	}
	defer func() { _ = rows.Close() }()

	out := OwnerSessionCounts{
		ByProject: make(map[string]ProjectSessionStats),
	}
	for rows.Next() {
		var projectKey string
		var count int
		var lastRaw string
		if scanErr := rows.Scan(&projectKey, &count, &lastRaw); scanErr != nil {
			return OwnerSessionCounts{}, sqlite.Classify(fmt.Errorf("workspace: scan project session count: %w", scanErr))
		}
		if projectKey == "" {
			out.GeneralSessionCount = count
			continue
		}
		stats := ProjectSessionStats{SessionCount: count}
		if lastRaw != "" {
			ts, pErr := time.Parse(time.RFC3339Nano, lastRaw)
			if pErr != nil {
				return OwnerSessionCounts{}, fmt.Errorf("workspace: parse last session timestamp: %w", pErr)
			}
			utc := ts.UTC()
			stats.LastSessionAt = &utc
		}
		out.ByProject[projectKey] = stats
	}
	if err := rows.Err(); err != nil {
		return OwnerSessionCounts{}, sqlite.Classify(fmt.Errorf("workspace: iterate project session counts: %w", err))
	}
	return out, nil
}

func (s *ProjectStore) insertFolderInTx(
	ctx context.Context,
	conn sqlite.Querier,
	ownerID, projectID string,
	existing []ProjectFolder,
	input *AddProjectFolderInput,
	now time.Time,
	nowRaw string,
) (ProjectFolder, error) {
	if len(existing) >= MaxFoldersPerProject {
		return ProjectFolder{}, fault.New(ErrorCodeProjectFolderLimitExceeded, "project cannot have more than 8 folders")
	}
	location := strings.ToLower(strings.TrimSpace(input.Location))
	if location != FolderLocationStation && location != FolderLocationNode {
		return ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "folder location must be station or node")
	}

	if len(existing) > 0 {
		if existing[0].Location != location {
			return ProjectFolder{}, fault.New(ErrorCodeProjectFolderHostMismatch, "all folders in a project must reside on the same host")
		}
		if location == FolderLocationNode && existing[0].DeviceID != strings.TrimSpace(input.DeviceID) {
			return ProjectFolder{}, fault.New(ErrorCodeProjectFolderHostMismatch, "all remote folders in a project must belong to the same device node")
		}
	}

	var deviceID, rootPath, workspaceAlias, rootDigest, derivedAlias string
	switch location {
	case FolderLocationStation:
		if strings.TrimSpace(input.DeviceID) != "" || strings.TrimSpace(input.WorkspaceAlias) != "" {
			return ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "station folder must not set device_id or workspace_alias")
		}
		existingRoots := make([]string, 0, len(existing))
		for i := range existing {
			if existing[i].Location == FolderLocationStation {
				existingRoots = append(existingRoots, existing[i].RootPath)
			}
		}
		validated, err := ValidateStationFolderPath(input.RootPath, s.storageDataRoot, existingRoots)
		if err != nil {
			return ProjectFolder{}, err
		}
		rootPath = validated.CanonicalPath
		rootDigest = strings.TrimSpace(input.RootDigestSHA256)
		if rootDigest == "" {
			rootDigest = validated.RootDigestSHA256
		}
		if len(rootDigest) != 64 {
			return ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "root_digest_sha256 must be 64 hex characters")
		}
		derivedAlias = validated.SuggestedAlias

	case FolderLocationNode:
		if strings.TrimSpace(input.RootPath) != "" {
			return ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "node folder must not set root_path")
		}
		deviceID = strings.TrimSpace(input.DeviceID)
		workspaceAlias = strings.TrimSpace(input.WorkspaceAlias)
		if deviceID == "" || len(deviceID) > MaxProjectDeviceIDLen {
			return ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "node folder requires device_id between 1 and 64 characters")
		}
		if workspaceAlias == "" || len(workspaceAlias) > MaxProjectFolderAliasLen {
			return ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "node folder requires workspace_alias between 1 and 64 characters")
		}
		for i := range existing {
			if existing[i].Location == FolderLocationNode && existing[i].DeviceID == deviceID && existing[i].WorkspaceAlias == workspaceAlias {
				return ProjectFolder{}, fault.New(ErrorCodeProjectFolderDuplicate, "remote node folder is already attached to this project")
			}
		}
		rootDigest = strings.TrimSpace(input.RootDigestSHA256)
		if rootDigest != "" && len(rootDigest) != 64 {
			return ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "root_digest_sha256 must be empty or 64 hex characters")
		}
		derivedAlias = SlugifyProjectIdentifier(workspaceAlias, "folder")
	}

	alias := strings.TrimSpace(input.Alias)
	if alias == "" {
		alias = derivedAlias
	}
	if !isValidProjectIdentifier(alias) {
		return ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "folder alias must match [a-z0-9][a-z0-9_-]{0,63}")
	}
	for i := range existing {
		if existing[i].Alias == alias {
			return ProjectFolder{}, fault.New(ErrorCodeProjectFolderAliasConflict, "folder alias already exists in project")
		}
	}

	isPrimary := input.IsPrimary
	if len(existing) == 0 {
		isPrimary = true
	} else if isPrimary {
		if _, err := conn.ExecContext(
			ctx,
			`UPDATE project_folder SET is_primary = 0, updated_at = ? WHERE project_id = ? AND owner_id = ? AND is_primary = 1`,
			nowRaw, projectID, ownerID,
		); err != nil {
			return ProjectFolder{}, sqlite.Classify(fmt.Errorf("workspace: swap primary folder: %w", err))
		}
	}

	sortOrder := 0
	if input.SortOrder != nil {
		if *input.SortOrder < 0 {
			return ProjectFolder{}, fault.New(ErrorCodeInvalidArgument, "sort_order must be non-negative")
		}
		sortOrder = *input.SortOrder
	} else if len(existing) > 0 {
		maxOrder := existing[0].SortOrder
		for i := 1; i < len(existing); i++ {
			if existing[i].SortOrder > maxOrder {
				maxOrder = existing[i].SortOrder
			}
		}
		sortOrder = maxOrder + 1
	}

	folderID, err := newPrefixedID("pfld_")
	if err != nil {
		return ProjectFolder{}, err
	}
	approvedAt := strings.TrimSpace(input.ApprovedAt)
	approvedBy := strings.TrimSpace(input.ApprovedBy)

	_, err = conn.ExecContext(
		ctx,
		`INSERT INTO project_folder (
			id, project_id, owner_id, alias, location, device_id, root_path, workspace_alias,
			read_only, is_primary, owner_approved, root_digest_sha256, approved_at, approved_by,
			sort_order, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		folderID, projectID, ownerID, alias, location, deviceID, rootPath, workspaceAlias,
		boolToInt(input.ReadOnly), boolToInt(isPrimary), boolToInt(input.OwnerApproved), rootDigest,
		approvedAt, approvedBy, sortOrder, nowRaw, nowRaw,
	)
	if err != nil {
		if isUniqueConstraint(err) {
			return ProjectFolder{}, fault.New(ErrorCodeProjectFolderDuplicate, "folder already exists in project")
		}
		return ProjectFolder{}, sqlite.Classify(fmt.Errorf("workspace: insert project folder: %w", err))
	}

	return ProjectFolder{
		ID:               folderID,
		ProjectID:        projectID,
		OwnerID:          ownerID,
		Alias:            alias,
		Location:         location,
		DeviceID:         deviceID,
		RootPath:         rootPath,
		WorkspaceAlias:   workspaceAlias,
		ReadOnly:         input.ReadOnly,
		IsPrimary:        isPrimary,
		OwnerApproved:    input.OwnerApproved,
		RootDigestSHA256: rootDigest,
		ApprovedAt:       approvedAt,
		ApprovedBy:       approvedBy,
		SortOrder:        sortOrder,
		CreatedAt:        now,
		UpdatedAt:        now,
	}, nil
}

func (s *ProjectStore) validateProjectInstructions(instructions string) error {
	if utf8.RuneCountInString(instructions) > MaxProjectInstructions || len(instructions) > MaxProjectInstructions {
		return fault.New(ErrorCodeInvalidArgument, "project instructions exceed 8192 characters")
	}
	if instructions == "" {
		return nil
	}
	if _, matched := secret.MatchSensitive(instructions, s.secretScreen); matched {
		return fault.New(ErrorCodeProjectInstructionsSecretRejected, "project instructions must not contain secrets or credentials")
	}
	return nil
}

func validateProjectName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > MaxProjectNameLen || len(trimmed) > MaxProjectNameLen {
		return "", fault.New(ErrorCodeInvalidArgument, "project name must be between 1 and 120 characters")
	}
	return trimmed, nil
}

func validateOrDeriveSlug(rawSlug, name string) (string, error) {
	trimmed := strings.TrimSpace(rawSlug)
	if trimmed == "" {
		return SlugifyProjectIdentifier(name, "project"), nil
	}
	return validateExplicitSlug(trimmed)
}

func validateExplicitSlug(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if !isValidProjectIdentifier(trimmed) {
		return "", fault.New(ErrorCodeInvalidArgument, "project slug must match [a-z0-9][a-z0-9_-]{0,63}")
	}
	return trimmed, nil
}

func validateProjectMetaFields(personaID, modelRoute, color, icon string) (outPersona, outModel, outColor, outIcon string, err error) {
	outPersona = strings.TrimSpace(personaID)
	if len(outPersona) > MaxProjectPersonaIDLen {
		return "", "", "", "", fault.New(ErrorCodeInvalidArgument, "default_persona_id exceeds 64 characters")
	}
	outModel = strings.TrimSpace(modelRoute)
	if len(outModel) > MaxProjectModelRouteLen {
		return "", "", "", "", fault.New(ErrorCodeInvalidArgument, "default_model_route exceeds 128 characters")
	}
	outColor = strings.ToLower(strings.TrimSpace(color))
	if _, ok := validProjectColors[outColor]; !ok {
		return "", "", "", "", fault.New(ErrorCodeInvalidArgument, "invalid project color")
	}
	outIcon = strings.ToLower(strings.TrimSpace(icon))
	if _, ok := validProjectIcons[outIcon]; !ok {
		return "", "", "", "", fault.New(ErrorCodeInvalidArgument, "invalid project icon")
	}
	return outPersona, outModel, outColor, outIcon, nil
}

type ProjectSecurityDefaults struct {
	ApprovalMode      string
	ApprovalExpiresAt *time.Time
	SandboxMode       string
}

func (s *ProjectStore) GetProjectSecurityDefaultsWithExpiry(ctx context.Context, projectID string) (ProjectSecurityDefaults, bool, error) {
	if s == nil || s.db == nil {
		return ProjectSecurityDefaults{}, false, fault.New(ErrorCodeInvalidArgument, "project store must not be nil")
	}
	id := strings.TrimSpace(projectID)
	if id == "" {
		return ProjectSecurityDefaults{}, false, nil
	}
	var approvalRaw, approvalExpiresRaw, sandboxRaw sql.NullString
	var archived int
	qErr := sqlite.Conn(ctx, s.db).QueryRowContext(
		ctx,
		`SELECT default_approval_mode, approval_expires_at, default_sandbox_mode, archived FROM project WHERE id = ?`,
		id,
	).Scan(&approvalRaw, &approvalExpiresRaw, &sandboxRaw, &archived)
	if errors.Is(qErr, sql.ErrNoRows) {
		return ProjectSecurityDefaults{}, false, nil
	}
	if qErr != nil {
		return ProjectSecurityDefaults{}, false, sqlite.Classify(fmt.Errorf("workspace: load project security defaults: %w", qErr))
	}
	if archived != 0 {
		return ProjectSecurityDefaults{}, false, nil
	}
	out := ProjectSecurityDefaults{
		ApprovalMode: approvalRaw.String,
		SandboxMode:  sandboxRaw.String,
	}
	if approvalExpiresRaw.Valid {
		parsed, pErr := sqlite.ParseTime(approvalExpiresRaw.String)
		if pErr != nil {
			return ProjectSecurityDefaults{}, false, fmt.Errorf("workspace: parse project approval_expires_at: %w", pErr)
		}
		expUTC := parsed.UTC()
		out.ApprovalExpiresAt = &expUTC
	}
	return out, true, nil
}

func (s *ProjectStore) GetProjectSecurityDefaults(ctx context.Context, projectID string) (approvalMode, sandboxMode string, found bool, err error) {
	defs, found, err := s.GetProjectSecurityDefaultsWithExpiry(ctx, projectID)
	if err != nil || !found {
		return "", "", false, err
	}
	return defs.ApprovalMode, defs.SandboxMode, true, nil
}

func validateProjectSecurityModes(rawApproval, rawSandbox string) (approvalMode, sandboxMode string, err error) {
	approvalMode = strings.ToLower(strings.TrimSpace(rawApproval))
	switch approvalMode {
	case "", "strict", "auto_safe", "bypass":
	default:
		return "", "", fault.New(ErrorCodeInvalidArgument, "default_approval_mode must be strict, auto_safe, bypass, or empty")
	}
	sandboxMode = strings.ToLower(strings.TrimSpace(rawSandbox))
	switch sandboxMode {
	case "", "enforce", "none":
	default:
		return "", "", fault.New(ErrorCodeInvalidArgument, "default_sandbox_mode must be enforce, none, or empty")
	}
	return approvalMode, sandboxMode, nil
}

func nullableProjectMode(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func loadProjectInTx(ctx context.Context, conn sqlite.Querier, ownerID, projectID string) (Project, error) {
	row := conn.QueryRowContext(
		ctx,
		`SELECT id, owner_id, slug, name, instructions, default_persona_id, default_model_route,
			default_approval_mode, approval_expires_at, default_sandbox_mode,
			color, icon, pinned, archived, created_at, updated_at
		FROM project
		WHERE id = ? AND owner_id = ?`,
		projectID, ownerID,
	)
	proj, err := scanProject(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, fault.New(ErrorCodeProjectNotFound, "project not found")
	}
	if err != nil {
		return Project{}, err
	}

	rows, err := conn.QueryContext(
		ctx,
		`SELECT id, project_id, owner_id, alias, location, device_id, root_path, workspace_alias,
			read_only, is_primary, owner_approved, root_digest_sha256, approved_at, approved_by,
			sort_order, created_at, updated_at
		FROM project_folder
		WHERE project_id = ? AND owner_id = ?
		ORDER BY is_primary DESC, sort_order ASC, id ASC`,
		projectID, ownerID,
	)
	if err != nil {
		return Project{}, sqlite.Classify(fmt.Errorf("workspace: load project folders: %w", err))
	}
	defer func() { _ = rows.Close() }()

	proj.Folders = make([]ProjectFolder, 0)
	for rows.Next() {
		folder, scanErr := scanProjectFolder(rows)
		if scanErr != nil {
			return Project{}, scanErr
		}
		proj.Folders = append(proj.Folders, folder)
	}
	if err := rows.Err(); err != nil {
		return Project{}, sqlite.Classify(fmt.Errorf("workspace: iterate project folders: %w", err))
	}
	return proj, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanProject(s rowScanner) (Project, error) {
	var p Project
	var defaultApproval, approvalExpires, defaultSandbox sql.NullString
	var pinned, archived int
	var createdRaw, updatedRaw string
	if err := s.Scan(
		&p.ID, &p.OwnerID, &p.Slug, &p.Name, &p.Instructions,
		&p.DefaultPersonaID, &p.DefaultModelRoute,
		&defaultApproval, &approvalExpires, &defaultSandbox,
		&p.Color, &p.Icon,
		&pinned, &archived, &createdRaw, &updatedRaw,
	); err != nil {
		return Project{}, err
	}
	if defaultApproval.Valid {
		p.DefaultApprovalMode = defaultApproval.String
	}
	if approvalExpires.Valid {
		parsed, err := sqlite.ParseTime(approvalExpires.String)
		if err != nil {
			return Project{}, fmt.Errorf("workspace: parse project approval_expires_at: %w", err)
		}
		expUTC := parsed.UTC()
		p.ApprovalExpiresAt = &expUTC
	}
	if defaultSandbox.Valid {
		p.DefaultSandboxMode = defaultSandbox.String
	}
	p.Pinned = pinned != 0
	p.Archived = archived != 0
	createdAt, err := time.Parse(time.RFC3339Nano, createdRaw)
	if err != nil {
		return Project{}, fmt.Errorf("workspace: parse project created_at: %w", err)
	}
	updatedAt, err := time.Parse(time.RFC3339Nano, updatedRaw)
	if err != nil {
		return Project{}, fmt.Errorf("workspace: parse project updated_at: %w", err)
	}
	p.CreatedAt = createdAt.UTC()
	p.UpdatedAt = updatedAt.UTC()
	return p, nil
}

func scanProjectFolder(s rowScanner) (ProjectFolder, error) {
	var f ProjectFolder
	var readOnly, isPrimary, ownerApproved int
	var createdRaw, updatedRaw string
	if err := s.Scan(
		&f.ID, &f.ProjectID, &f.OwnerID, &f.Alias, &f.Location,
		&f.DeviceID, &f.RootPath, &f.WorkspaceAlias,
		&readOnly, &isPrimary, &ownerApproved, &f.RootDigestSHA256,
		&f.ApprovedAt, &f.ApprovedBy, &f.SortOrder, &createdRaw, &updatedRaw,
	); err != nil {
		return ProjectFolder{}, err
	}
	f.ReadOnly = readOnly != 0
	f.IsPrimary = isPrimary != 0
	f.OwnerApproved = ownerApproved != 0
	createdAt, err := time.Parse(time.RFC3339Nano, createdRaw)
	if err != nil {
		return ProjectFolder{}, fmt.Errorf("workspace: parse project_folder created_at: %w", err)
	}
	updatedAt, err := time.Parse(time.RFC3339Nano, updatedRaw)
	if err != nil {
		return ProjectFolder{}, fmt.Errorf("workspace: parse project_folder updated_at: %w", err)
	}
	f.CreatedAt = createdAt.UTC()
	f.UpdatedAt = updatedAt.UTC()
	return f, nil
}

func newPrefixedID(prefix string) (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("workspace: generate id: %w", err)
	}
	return prefix + hex.EncodeToString(raw[:]), nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func isUniqueConstraint(err error) bool {
	classified := sqlite.Classify(err)
	return fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintPrimaryKey)
}
