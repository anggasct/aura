package appchannel

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"net/http"
	"slices"
	"strings"
	"time"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	projectApproveStationFolderOp = "projects.approve_station_folder"
	wsTypeProjectChanged          = "project.changed"
)

type ProjectFolderView struct {
	ID             string    `json:"id"`
	Alias          string    `json:"alias"`
	Location       string    `json:"location"`
	DeviceID       string    `json:"device_id,omitempty"`
	RootPath       string    `json:"root_path,omitempty"`
	WorkspaceAlias string    `json:"workspace_alias,omitempty"`
	ReadOnly       bool      `json:"read_only"`
	IsPrimary      bool      `json:"is_primary"`
	SandboxPosture string    `json:"sandbox_posture"`
	Online         bool      `json:"online"`
	ManifestDrift  bool      `json:"manifest_drift"`
	SortOrder      int       `json:"sort_order"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type ProjectView struct {
	ID                  string              `json:"id"`
	Slug                string              `json:"slug"`
	Name                string              `json:"name"`
	Instructions        string              `json:"instructions"`
	DefaultPersonaID    string              `json:"default_persona_id,omitempty"`
	DefaultModelRoute   string              `json:"default_model_route,omitempty"`
	DefaultApprovalMode string              `json:"default_approval_mode,omitempty"`
	ApprovalExpiresAt   string              `json:"approval_expires_at,omitempty"`
	DefaultSandboxMode  string              `json:"default_sandbox_mode,omitempty"`
	Color               string              `json:"color"`
	Icon                string              `json:"icon"`
	Pinned              bool                `json:"pinned"`
	Archived            bool                `json:"archived"`
	HostKind            string              `json:"host_kind"`
	DeviceID            string              `json:"device_id,omitempty"`
	DeviceName          string              `json:"device_name,omitempty"`
	Online              bool                `json:"online"`
	ManifestDrift       bool                `json:"manifest_drift"`
	Folders             []ProjectFolderView `json:"folders"`
	SessionCount        int                 `json:"session_count"`
	LastSessionAt       *time.Time          `json:"last_session_at,omitempty"`
	CreatedAt           time.Time           `json:"created_at"`
	UpdatedAt           time.Time           `json:"updated_at"`
}

type nodeTargetWorkspaceSnapshot struct {
	WorkspaceAlias string `json:"workspace_alias"`
	Label          string `json:"label"`
	RootPath       string `json:"root_path"`
	ReadOnly       bool   `json:"read_only"`
	SandboxPosture string `json:"sandbox_posture"`
	OwnerEnabled   bool   `json:"owner_enabled"`
	ManifestSHA256 string `json:"manifest_sha256"`
	ManifestDrift  bool   `json:"manifest_drift"`
}

type nodeTargetSnapshot struct {
	DeviceID          string                        `json:"device_id"`
	Name              string                        `json:"name"`
	Online            bool                          `json:"online"`
	PanicHalted       bool                          `json:"panic_halted"`
	SandboxPosture    string                        `json:"sandbox_posture"`
	ManifestDrift     bool                          `json:"manifest_drift"`
	RemoteExecEnabled bool                          `json:"remote_exec_enabled"`
	Workspaces        []nodeTargetWorkspaceSnapshot `json:"workspaces"`
}

func (h *Handler) loadNodeTargetMap(ctx context.Context, dev *appdevice.Device) map[string]nodeTargetSnapshot {
	if h == nil || h.nodes == nil || dev == nil {
		return nil
	}
	raw, err := h.nodes.ListTargets(ctx, dev)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var list []nodeTargetSnapshot
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil
	}
	out := make(map[string]nodeTargetSnapshot, len(list))
	for i := range list {
		out[list[i].DeviceID] = list[i]
	}
	return out
}

func buildProjectView(proj *workspace.Project, stats workspace.ProjectSessionStats, nodes map[string]nodeTargetSnapshot) ProjectView {
	hostKind := proj.HostKind()
	deviceID := proj.DeviceID()
	stationPosture := workspace.SandboxPostureForHost()

	deviceName := ""
	projectOnline := true
	projectDrift := false

	var nodeSnap *nodeTargetSnapshot
	if hostKind == workspace.ProjectHostKindNode && deviceID != "" {
		if snap, ok := nodes[deviceID]; ok {
			cp := snap
			nodeSnap = &cp
			deviceName = cmp.Or(strings.TrimSpace(snap.Name), deviceID)
			projectOnline = snap.Online && !snap.PanicHalted && snap.RemoteExecEnabled
			projectDrift = snap.ManifestDrift
		} else {
			deviceName = deviceID
			projectOnline = false
		}
	}

	folders := make([]ProjectFolderView, 0, len(proj.Folders))
	for i := range proj.Folders {
		f := proj.Folders[i]
		fPosture := stationPosture
		fOnline := true
		fDrift := false
		if f.Location == workspace.FolderLocationNode {
			fPosture = workspace.SandboxPostureHostOSCore
			fOnline = false
			if nodeSnap != nil {
				fPosture = cmp.Or(strings.TrimSpace(nodeSnap.SandboxPosture), workspace.SandboxPostureHostOSCore)
				fOnline = nodeSnap.Online && !nodeSnap.PanicHalted && nodeSnap.RemoteExecEnabled
				fDrift = nodeSnap.ManifestDrift
				for j := range nodeSnap.Workspaces {
					ws := nodeSnap.Workspaces[j]
					if ws.WorkspaceAlias == f.WorkspaceAlias {
						fPosture = cmp.Or(strings.TrimSpace(ws.SandboxPosture), fPosture)
						if ws.ManifestDrift {
							fDrift = true
						}
						if !ws.OwnerEnabled {
							fOnline = false
						}
						break
					}
				}
			}
			if fDrift {
				projectDrift = true
			}
			if !fOnline {
				projectOnline = false
			}
		}
		folders = append(folders, ProjectFolderView{
			ID:             f.ID,
			Alias:          f.Alias,
			Location:       f.Location,
			DeviceID:       f.DeviceID,
			RootPath:       f.RootPath,
			WorkspaceAlias: f.WorkspaceAlias,
			ReadOnly:       f.ReadOnly,
			IsPrimary:      f.IsPrimary,
			SandboxPosture: fPosture,
			Online:         fOnline,
			ManifestDrift:  fDrift,
			SortOrder:      f.SortOrder,
			CreatedAt:      f.CreatedAt,
			UpdatedAt:      f.UpdatedAt,
		})
	}

	var approvalExpiresAtStr string
	if proj.ApprovalExpiresAt != nil && !proj.ApprovalExpiresAt.IsZero() {
		approvalExpiresAtStr = proj.ApprovalExpiresAt.UTC().Format(time.RFC3339Nano)
	}

	return ProjectView{
		ID:                  proj.ID,
		Slug:                proj.Slug,
		Name:                proj.Name,
		Instructions:        proj.Instructions,
		DefaultPersonaID:    proj.DefaultPersonaID,
		DefaultModelRoute:   proj.DefaultModelRoute,
		DefaultApprovalMode: proj.DefaultApprovalMode,
		ApprovalExpiresAt:   approvalExpiresAtStr,
		DefaultSandboxMode:  proj.DefaultSandboxMode,
		Color:               proj.Color,
		Icon:                proj.Icon,
		Pinned:              proj.Pinned,
		Archived:            proj.Archived,
		HostKind:            hostKind,
		DeviceID:            deviceID,
		DeviceName:          deviceName,
		Online:              projectOnline,
		ManifestDrift:       projectDrift,
		Folders:             folders,
		SessionCount:        stats.SessionCount,
		LastSessionAt:       stats.LastSessionAt,
		CreatedAt:           proj.CreatedAt,
		UpdatedAt:           proj.UpdatedAt,
	}
}

func (h *Handler) BroadcastProjectChanged(ownerID, action, projectID string, view *ProjectView) {
	if h == nil || h.hub == nil || strings.TrimSpace(ownerID) == "" {
		return
	}
	payload := struct {
		Action    string       `json:"action"`
		ProjectID string       `json:"project_id"`
		Project   *ProjectView `json:"project,omitempty"`
	}{
		Action:    action,
		ProjectID: projectID,
		Project:   view,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	h.hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamSystem,
		Type:    wsTypeProjectChanged,
		Payload: raw,
	})
}

func (h *Handler) BroadcastNodePresenceProjects(ctx context.Context, ownerID, deviceID string) {
	if h == nil || h.projects == nil || h.hub == nil || strings.TrimSpace(ownerID) == "" || strings.TrimSpace(deviceID) == "" {
		return
	}
	projects, err := h.projects.ListProjects(ctx, ownerID, false)
	if err != nil {
		return
	}
	counts, _ := h.projects.SessionCounts(ctx, ownerID)
	fakeDev := &appdevice.Device{OwnerID: ownerID, PrincipalClass: string(principal.ClassOwner)}
	nodes := h.loadNodeTargetMap(ctx, fakeDev)
	for i := range projects {
		p := &projects[i]
		if p.DeviceID() != deviceID {
			continue
		}
		v := buildProjectView(p, counts.ByProject[p.ID], nodes)
		h.BroadcastProjectChanged(ownerID, "updated", p.ID, &v)
	}
}

func requireOwnerProjectAccess(w http.ResponseWriter, dev *appdevice.Device, capName string) bool {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "owner device is required for projects")
		return false
	}
	return requireCap(w, dev, capName)
}

func writeProjectStoreError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	if code, ok := fault.CodeOf[workspace.ErrorCode](err); ok {
		switch code {
		case workspace.ErrorCodeProjectNotFound, workspace.ErrorCodeProjectFolderNotFound:
			writeAppError(w, http.StatusNotFound, ErrorCode(code), err.Error())
		case workspace.ErrorCodeProjectArchived,
			workspace.ErrorCodeProjectSlugConflict,
			workspace.ErrorCodeProjectLimitExceeded,
			workspace.ErrorCodeProjectFolderAliasConflict,
			workspace.ErrorCodeProjectFolderDuplicate,
			workspace.ErrorCodeProjectFolderLimitExceeded,
			workspace.ErrorCodeProjectFolderHostMismatch,
			workspace.ErrorCodeProjectRootUnavailable:
			writeAppError(w, http.StatusConflict, ErrorCode(code), err.Error())
		case workspace.ErrorCodeInvalidArgument,
			workspace.ErrorCodeProjectInstructionsSecretRejected,
			workspace.ErrorCodeProjectPathInvalid,
			workspace.ErrorCodeProjectPathSymlinkDenied,
			workspace.ErrorCodeProjectPathNested,
			workspace.ErrorCodeProjectPathDenied,
			workspace.ErrorCodeProjectFolderOverlapping:
			writeAppError(w, http.StatusBadRequest, ErrorCode(code), err.Error())
		default:
			writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, err.Error())
		}
		return
	}
	writeFaultError(w, err)
}

const (
	stationGrantActionCreateProject = "create_project"
	stationGrantActionAddFolder     = "add_folder"
	stationGrantActionUpdateFolder  = "update_folder"
)

type stationGrantFolderDigest struct {
	CanonicalPath    string
	RootDigestSHA256 string
	ReadOnly         bool
}

func computeStationGrantDigests(ownerID, action, projectID, folderID string, folders []stationGrantFolderDigest) (requestDigest, previewDigest string) {
	sorted := slices.Clone(folders)
	slices.SortFunc(sorted, func(a, b stationGrantFolderDigest) int {
		return strings.Compare(a.CanonicalPath, b.CanonicalPath)
	})
	reqH := sha256.New()
	prevH := sha256.New()
	writePart := func(h hash.Hash, s string) {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	writePart(reqH, "aura-station-grant-req-v2")
	writePart(reqH, strings.TrimSpace(ownerID))
	writePart(reqH, strings.TrimSpace(action))
	writePart(reqH, strings.TrimSpace(projectID))
	writePart(reqH, strings.TrimSpace(folderID))

	writePart(prevH, "aura-station-grant-prev-v2")
	writePart(prevH, strings.TrimSpace(action))
	writePart(prevH, strings.TrimSpace(projectID))
	writePart(prevH, strings.TrimSpace(folderID))

	for i := range sorted {
		ro := "0"
		if sorted[i].ReadOnly {
			ro = "1"
		}
		writePart(reqH, sorted[i].CanonicalPath)
		writePart(reqH, sorted[i].RootDigestSHA256)
		writePart(reqH, ro)
		writePart(prevH, sorted[i].CanonicalPath)
		writePart(prevH, sorted[i].RootDigestSHA256)
		writePart(prevH, ro)
	}
	return hex.EncodeToString(reqH.Sum(nil)), hex.EncodeToString(prevH.Sum(nil))
}

func computeStationGrantDigestsWithSecurity(
	ownerID, action, projectID, folderID string,
	folders []stationGrantFolderDigest,
	defaultApprovalMode, defaultApprovalTTL, defaultSandboxMode string,
) (requestDigest, previewDigest string) {
	loosening := strings.EqualFold(strings.TrimSpace(defaultApprovalMode), string(security.ApprovalModeBypass)) ||
		strings.EqualFold(strings.TrimSpace(defaultSandboxMode), string(security.SandboxModeNone))
	if !loosening {
		return computeStationGrantDigests(ownerID, action, projectID, folderID, folders)
	}
	baseReq, basePrev := computeStationGrantDigests(ownerID, action, projectID, folderID, folders)
	secSHA, err := ComputeProjectSecurityPayloadSHA256(
		"create",
		projectID,
		defaultApprovalMode,
		defaultApprovalTTL,
		defaultSandboxMode,
	)
	if err != nil {
		return baseReq, basePrev
	}
	reqH := sha256.New()
	prevH := sha256.New()
	writePart := func(h hash.Hash, s string) {
		_, _ = h.Write([]byte(s))
		_, _ = h.Write([]byte{0})
	}
	writePart(reqH, "aura-station-grant-security-req-v1")
	writePart(reqH, baseReq)
	writePart(reqH, secSHA)
	writePart(prevH, "aura-station-grant-security-prev-v1")
	writePart(prevH, basePrev)
	writePart(prevH, secSHA)
	return hex.EncodeToString(reqH.Sum(nil)), hex.EncodeToString(prevH.Sum(nil))
}

func (h *Handler) routeProjects(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if h.projects == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "projects store is unavailable")
		return
	}
	switch {
	case tail == "" && r.Method == http.MethodGet:
		h.handleListProjects(w, r, dev)
	case tail == "" && r.Method == http.MethodPost:
		h.handleCreateProject(w, r, dev)
	case tail == "validate-path" && r.Method == http.MethodPost:
		h.handleValidateProjectPath(w, r, dev)
	case tail == "station-grant-challenge" && r.Method == http.MethodPost:
		h.handleStationGrantChallenge(w, r, dev)
	default:
		segments := strings.Split(tail, "/")
		projectID := strings.TrimSpace(segments[0])
		if projectID == "" {
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "project endpoint not found")
			return
		}
		switch len(segments) {
		case 1:
			switch r.Method {
			case http.MethodPatch:
				h.handleUpdateProject(w, r, dev, projectID)
			case http.MethodDelete:
				h.handleDeleteProject(w, r, dev, projectID)
			default:
				writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			}
		case 2:
			switch {
			case segments[1] == "archive" && r.Method == http.MethodPost:
				h.handleArchiveProject(w, r, dev, projectID)
			case segments[1] == "folders" && r.Method == http.MethodPost:
				h.handleAddProjectFolder(w, r, dev, projectID)
			default:
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "project endpoint not found")
			}
		case 3:
			if segments[1] != "folders" || strings.TrimSpace(segments[2]) == "" {
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "project endpoint not found")
				return
			}
			folderID := strings.TrimSpace(segments[2])
			switch r.Method {
			case http.MethodPatch:
				h.handleUpdateProjectFolder(w, r, dev, projectID, folderID)
			case http.MethodDelete:
				h.handleDeleteProjectFolder(w, r, dev, projectID, folderID)
			default:
				writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			}
		default:
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "project endpoint not found")
		}
	}
}

func (h *Handler) handleListProjects(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if !requireOwnerProjectAccess(w, dev, appdevice.CapabilityChat) {
		return
	}
	rawArchived := strings.TrimSpace(r.URL.Query().Get("include_archived"))
	includeArchived := rawArchived == "1" || strings.EqualFold(rawArchived, "true")
	projects, err := h.projects.ListProjects(r.Context(), dev.OwnerID, includeArchived)
	if err != nil {
		writeProjectStoreError(w, err)
		return
	}
	counts, err := h.projects.SessionCounts(r.Context(), dev.OwnerID)
	if err != nil {
		writeProjectStoreError(w, err)
		return
	}
	nodes := h.loadNodeTargetMap(r.Context(), dev)
	views := make([]ProjectView, 0, len(projects))
	for i := range projects {
		views = append(views, buildProjectView(&projects[i], counts.ByProject[projects[i].ID], nodes))
	}
	writeJSON(w, http.StatusOK, struct {
		Projects            []ProjectView `json:"projects"`
		GeneralSessionCount int           `json:"general_session_count"`
	}{
		Projects:            views,
		GeneralSessionCount: counts.GeneralSessionCount,
	})
}

func (h *Handler) handleValidateProjectPath(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if !requireOwnerProjectAccess(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	var body struct {
		RootPath  string `json:"root_path"`
		ProjectID string `json:"project_id,omitempty"`
		ReadOnly  bool   `json:"read_only,omitempty"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	validated, err := h.projects.ValidateStationPath(r.Context(), dev.OwnerID, body.ProjectID, body.RootPath)
	if err != nil {
		code, _ := fault.CodeString(err)
		if code == "" {
			code = string(workspace.ErrorCodeProjectPathInvalid)
		}
		writeJSON(w, http.StatusOK, struct {
			Valid     bool   `json:"valid"`
			IsGitRepo bool   `json:"is_git_repo"`
			ErrorCode string `json:"error_code"`
			Reason    string `json:"reason"`
		}{
			Valid:     false,
			IsGitRepo: false,
			ErrorCode: code,
			Reason:    err.Error(),
		})
		return
	}
	projectID := strings.TrimSpace(body.ProjectID)
	action := stationGrantActionCreateProject
	if projectID != "" {
		action = stationGrantActionAddFolder
	}
	reqDigest, prevDigest := computeStationGrantDigests(dev.OwnerID, action, projectID, "", []stationGrantFolderDigest{{
		CanonicalPath:    validated.CanonicalPath,
		RootDigestSHA256: validated.RootDigestSHA256,
		ReadOnly:         body.ReadOnly,
	}})
	var challengeResp *operationChallengeResponse
	if h.store != nil {
		challenge, cErr := h.store.IssueOperationChallenge(r.Context(), projectApproveStationFolderOp, dev.ID, reqDigest, prevDigest)
		if cErr == nil {
			var webAuthnOpts *configcontrol.WebAuthnRequestOptions
			if msg, msgErr := appdevice.BuildOperationUnlockMessage(projectApproveStationFolderOp, dev.ID, reqDigest, prevDigest, challenge.Nonce); msgErr == nil {
				webAuthnOpts = h.buildUnlockWebAuthnOptions(r.Context(), dev, msg)
			}
			challengeResp = &operationChallengeResponse{
				OperationChallenge: challenge,
				WebAuthnOptions:    webAuthnOpts,
			}
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Valid            bool                        `json:"valid"`
		CanonicalPath    string                      `json:"canonical_path"`
		SuggestedAlias   string                      `json:"suggested_alias"`
		SuggestedName    string                      `json:"suggested_name"`
		SuggestedSlug    string                      `json:"suggested_slug"`
		IsGitRepo        bool                        `json:"is_git_repo"`
		SandboxPosture   string                      `json:"sandbox_posture"`
		RequestDigest    string                      `json:"request_digest"`
		PreviewDigest    string                      `json:"preview_digest"`
		RootDigestSHA256 string                      `json:"root_digest_sha256"`
		UnlockChallenge  *operationChallengeResponse `json:"unlock_challenge,omitempty"`
	}{
		Valid:            true,
		CanonicalPath:    validated.CanonicalPath,
		SuggestedAlias:   validated.SuggestedAlias,
		SuggestedName:    validated.SuggestedName,
		SuggestedSlug:    validated.SuggestedSlug,
		IsGitRepo:        validated.IsGitRepo,
		SandboxPosture:   validated.SandboxPosture,
		RequestDigest:    reqDigest,
		PreviewDigest:    prevDigest,
		RootDigestSHA256: validated.RootDigestSHA256,
		UnlockChallenge:  challengeResp,
	})
}

func (h *Handler) handleStationGrantChallenge(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if !requireOwnerProjectAccess(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return
	}
	var body struct {
		Action              string `json:"action"`
		ProjectID           string `json:"project_id,omitempty"`
		FolderID            string `json:"folder_id,omitempty"`
		DefaultApprovalMode string `json:"default_approval_mode,omitempty"`
		DefaultApprovalTTL  string `json:"default_approval_ttl,omitempty"`
		DefaultSandboxMode  string `json:"default_sandbox_mode,omitempty"`
		Folders             []struct {
			RootPath string `json:"root_path"`
			ReadOnly *bool  `json:"read_only,omitempty"`
		} `json:"folders,omitempty"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	action := strings.TrimSpace(body.Action)
	projectID := strings.TrimSpace(body.ProjectID)
	folderID := strings.TrimSpace(body.FolderID)

	var grantFolders []stationGrantFolderDigest
	switch action {
	case stationGrantActionCreateProject:
		if len(body.Folders) == 0 || len(body.Folders) > workspace.MaxFoldersPerProject {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "create_project station grant requires between 1 and 8 station folders")
			return
		}
		projectID = ""
		folderID = ""
		seenRoots := make([]string, 0, len(body.Folders))
		grantFolders = make([]stationGrantFolderDigest, 0, len(body.Folders))
		for i := range body.Folders {
			validated, vErr := workspace.ValidateStationFolderPath(body.Folders[i].RootPath, h.projects.StorageDataRoot(), seenRoots)
			if vErr != nil {
				writeProjectStoreError(w, vErr)
				return
			}
			ro := false
			if body.Folders[i].ReadOnly != nil {
				ro = *body.Folders[i].ReadOnly
			}
			seenRoots = append(seenRoots, validated.CanonicalPath)
			grantFolders = append(grantFolders, stationGrantFolderDigest{
				CanonicalPath:    validated.CanonicalPath,
				RootDigestSHA256: validated.RootDigestSHA256,
				ReadOnly:         ro,
			})
		}
	case stationGrantActionAddFolder:
		if projectID == "" || len(body.Folders) != 1 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "add_folder station grant requires project_id and exactly one folder")
			return
		}
		folderID = ""
		if _, err := h.projects.GetProject(r.Context(), dev.OwnerID, projectID); err != nil {
			writeProjectStoreError(w, err)
			return
		}
		validated, vErr := h.projects.ValidateStationPath(r.Context(), dev.OwnerID, projectID, body.Folders[0].RootPath)
		if vErr != nil {
			writeProjectStoreError(w, vErr)
			return
		}
		ro := false
		if body.Folders[0].ReadOnly != nil {
			ro = *body.Folders[0].ReadOnly
		}
		grantFolders = []stationGrantFolderDigest{{
			CanonicalPath:    validated.CanonicalPath,
			RootDigestSHA256: validated.RootDigestSHA256,
			ReadOnly:         ro,
		}}
	case stationGrantActionUpdateFolder:
		if projectID == "" || folderID == "" || len(body.Folders) > 1 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "update_folder station grant requires project_id, folder_id, and at most one folder")
			return
		}
		proj, err := h.projects.GetProject(r.Context(), dev.OwnerID, projectID)
		if err != nil {
			writeProjectStoreError(w, err)
			return
		}
		var existing *workspace.ProjectFolder
		otherRoots := make([]string, 0, len(proj.Folders))
		for i := range proj.Folders {
			if proj.Folders[i].ID == folderID {
				cp := proj.Folders[i]
				existing = &cp
			} else if proj.Folders[i].Location == workspace.FolderLocationStation {
				otherRoots = append(otherRoots, proj.Folders[i].RootPath)
			}
		}
		if existing == nil {
			writeAppError(w, http.StatusNotFound, ErrorCode(workspace.ErrorCodeProjectFolderNotFound), "project folder not found")
			return
		}
		if existing.Location != workspace.FolderLocationStation {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "station grant challenge is only valid for station folders")
			return
		}
		targetPath := existing.RootPath
		targetReadOnly := false
		if len(body.Folders) == 1 {
			if strings.TrimSpace(body.Folders[0].RootPath) != "" {
				targetPath = body.Folders[0].RootPath
				targetReadOnly = existing.ReadOnly
			}
			if body.Folders[0].ReadOnly != nil {
				targetReadOnly = *body.Folders[0].ReadOnly
			}
		}
		validated, vErr := workspace.ValidateStationFolderPath(targetPath, h.projects.StorageDataRoot(), otherRoots)
		if vErr != nil {
			writeProjectStoreError(w, vErr)
			return
		}
		grantFolders = []stationGrantFolderDigest{{
			CanonicalPath:    validated.CanonicalPath,
			RootDigestSHA256: validated.RootDigestSHA256,
			ReadOnly:         targetReadOnly,
		}}
	default:
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "action must be create_project, add_folder, or update_folder")
		return
	}

	reqDigest, prevDigest := computeStationGrantDigestsWithSecurity(
		dev.OwnerID,
		action,
		projectID,
		folderID,
		grantFolders,
		body.DefaultApprovalMode,
		body.DefaultApprovalTTL,
		body.DefaultSandboxMode,
	)
	challenge, err := h.store.IssueOperationChallenge(r.Context(), projectApproveStationFolderOp, dev.ID, reqDigest, prevDigest)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	var webAuthnOpts *configcontrol.WebAuthnRequestOptions
	if msg, msgErr := appdevice.BuildOperationUnlockMessage(projectApproveStationFolderOp, dev.ID, reqDigest, prevDigest, challenge.Nonce); msgErr == nil {
		webAuthnOpts = h.buildUnlockWebAuthnOptions(r.Context(), dev, msg)
	}
	writeJSON(w, http.StatusOK, struct {
		RequestDigest   string                      `json:"request_digest"`
		PreviewDigest   string                      `json:"preview_digest"`
		UnlockChallenge *operationChallengeResponse `json:"unlock_challenge"`
	}{
		RequestDigest: reqDigest,
		PreviewDigest: prevDigest,
		UnlockChallenge: &operationChallengeResponse{
			OperationChallenge: challenge,
			WebAuthnOptions:    webAuthnOpts,
		},
	})
}

type apiFolderInput struct {
	Alias          string `json:"alias,omitempty"`
	Location       string `json:"location"`
	RootPath       string `json:"root_path,omitempty"`
	DeviceID       string `json:"device_id,omitempty"`
	WorkspaceAlias string `json:"workspace_alias,omitempty"`
	ReadOnly       bool   `json:"read_only"`
	IsPrimary      bool   `json:"is_primary"`
}

func (h *Handler) verifyNodeFolderApproved(ctx context.Context, dev *appdevice.Device, deviceID, workspaceAlias string) (status int, code, msg string) {
	if h.nodes == nil {
		return http.StatusConflict, "remote_node_offline", "remote nodes service is unavailable"
	}
	nodes := h.loadNodeTargetMap(ctx, dev)
	snap, found := nodes[strings.TrimSpace(deviceID)]
	if !found {
		return http.StatusConflict, "remote_node_offline", "target remote node not found"
	}
	for i := range snap.Workspaces {
		ws := snap.Workspaces[i]
		if ws.WorkspaceAlias == strings.TrimSpace(workspaceAlias) {
			if snap.ManifestDrift || ws.ManifestDrift {
				return http.StatusConflict, "remote_node_manifest_drift", "remote node workspace manifest has drifted; re-approval required"
			}
			if !ws.OwnerEnabled {
				return http.StatusConflict, "remote_workspace_unapproved", "remote workspace is not owner-approved"
			}
			return 0, "", ""
		}
	}
	return http.StatusConflict, "remote_workspace_unapproved", "remote workspace is not approved on this node"
}

func (h *Handler) verifyStationUnlockProof(ctx context.Context, dev *appdevice.Device, reqDigest, previewDigest string, proof *durable.ApprovalUnlockProof) (status int, code ErrorCode, msg string) {
	if proof == nil {
		return http.StatusForbidden, ErrorCodeUnlockProofRequired, "station folder grant requires a fresh hardware unlock proof"
	}
	if h.store == nil {
		return http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable"
	}
	if !isHexDigest(reqDigest) || !isHexDigest(previewDigest) {
		return http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof digests are invalid"
	}
	if err := h.store.VerifyAndConsumeOperationUnlock(ctx, &appdevice.OperationUnlockRequest{
		OperationID:   projectApproveStationFolderOp,
		DeviceID:      dev.ID,
		RequestDigest: reqDigest,
		PreviewDigest: previewDigest,
		Proof:         proof,
	}); err != nil {
		return http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof is invalid, expired, or already used"
	}
	return 0, "", ""
}

func (h *Handler) handleCreateProject(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if !requireOwnerProjectAccess(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	var body struct {
		Name                string                       `json:"name"`
		Slug                string                       `json:"slug,omitempty"`
		Instructions        string                       `json:"instructions,omitempty"`
		DefaultPersonaID    string                       `json:"default_persona_id,omitempty"`
		DefaultModelRoute   string                       `json:"default_model_route,omitempty"`
		DefaultApprovalMode string                       `json:"default_approval_mode,omitempty"`
		DefaultApprovalTTL  string                       `json:"default_approval_ttl,omitempty"`
		DefaultSandboxMode  string                       `json:"default_sandbox_mode,omitempty"`
		Color               string                       `json:"color,omitempty"`
		Icon                string                       `json:"icon,omitempty"`
		Pinned              bool                         `json:"pinned"`
		Folders             []apiFolderInput             `json:"folders,omitempty"`
		RequestDigest       string                       `json:"request_digest,omitempty"`
		PreviewDigest       string                       `json:"preview_digest,omitempty"`
		UnlockProof         *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if strings.EqualFold(strings.TrimSpace(body.DefaultSandboxMode), string(security.SandboxModeNone)) && !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "permanent default_sandbox_mode=none requires config_admin capability")
		return
	}
	approvalExpiresAt, expStatus, expCode, expMsg := resolveApprovalExpiryInput(
		body.DefaultApprovalTTL,
		body.DefaultApprovalMode,
		dev,
		h.clock().UTC(),
		h.ownerLocation(),
	)
	if expStatus != 0 {
		writeAppError(w, expStatus, expCode, expMsg)
		return
	}
	createLoosening := strings.EqualFold(strings.TrimSpace(body.DefaultApprovalMode), string(security.ApprovalModeBypass)) ||
		strings.EqualFold(strings.TrimSpace(body.DefaultSandboxMode), string(security.SandboxModeNone))
	if len(body.Folders) > workspace.MaxFoldersPerProject {
		writeAppError(w, http.StatusConflict, ErrorCode(workspace.ErrorCodeProjectFolderLimitExceeded), "project cannot have more than 8 folders")
		return
	}

	nowRaw := h.clock().UTC().Format(time.RFC3339Nano)
	stationRoots := make([]string, 0, len(body.Folders))
	stationGrantFolders := make([]stationGrantFolderDigest, 0, len(body.Folders))
	storeFolders := make([]workspace.AddProjectFolderInput, 0, len(body.Folders))
	hostLoc := ""
	hostDevice := ""

	for i := range body.Folders {
		f := body.Folders[i]
		loc := strings.ToLower(strings.TrimSpace(f.Location))
		if loc != workspace.FolderLocationStation && loc != workspace.FolderLocationNode {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "folder location must be station or node")
			return
		}
		if hostLoc == "" {
			hostLoc = loc
			hostDevice = strings.TrimSpace(f.DeviceID)
		} else if hostLoc != loc || (loc == workspace.FolderLocationNode && hostDevice != strings.TrimSpace(f.DeviceID)) {
			writeAppError(w, http.StatusConflict, ErrorCode(workspace.ErrorCodeProjectFolderHostMismatch), "all folders in a project must reside on the same host")
			return
		}
		if loc == workspace.FolderLocationStation {
			validated, vErr := workspace.ValidateStationFolderPath(f.RootPath, h.projects.StorageDataRoot(), stationRoots)
			if vErr != nil {
				writeProjectStoreError(w, vErr)
				return
			}
			stationRoots = append(stationRoots, validated.CanonicalPath)
			stationGrantFolders = append(stationGrantFolders, stationGrantFolderDigest{
				CanonicalPath:    validated.CanonicalPath,
				RootDigestSHA256: validated.RootDigestSHA256,
				ReadOnly:         f.ReadOnly,
			})
			storeFolders = append(storeFolders, workspace.AddProjectFolderInput{
				Alias:            strings.TrimSpace(f.Alias),
				Location:         workspace.FolderLocationStation,
				RootPath:         validated.CanonicalPath,
				ReadOnly:         f.ReadOnly,
				IsPrimary:        f.IsPrimary,
				OwnerApproved:    true,
				RootDigestSHA256: validated.RootDigestSHA256,
				ApprovedAt:       nowRaw,
				ApprovedBy:       dev.ID,
			})
		} else {
			if status, code, msg := h.verifyNodeFolderApproved(r.Context(), dev, f.DeviceID, f.WorkspaceAlias); status != 0 {
				writeAppError(w, status, ErrorCode(code), msg)
				return
			}
			storeFolders = append(storeFolders, workspace.AddProjectFolderInput{
				Alias:          strings.TrimSpace(f.Alias),
				Location:       workspace.FolderLocationNode,
				DeviceID:       strings.TrimSpace(f.DeviceID),
				WorkspaceAlias: strings.TrimSpace(f.WorkspaceAlias),
				ReadOnly:       f.ReadOnly,
				IsPrimary:      f.IsPrimary,
				OwnerApproved:  true,
				ApprovedAt:     nowRaw,
				ApprovedBy:     dev.ID,
			})
		}
	}

	if len(stationGrantFolders) > 0 {
		expectedReq, expectedPrev := computeStationGrantDigestsWithSecurity(
			dev.OwnerID,
			stationGrantActionCreateProject,
			"",
			"",
			stationGrantFolders,
			body.DefaultApprovalMode,
			body.DefaultApprovalTTL,
			body.DefaultSandboxMode,
		)
		if reqDigest := strings.TrimSpace(body.RequestDigest); reqDigest != "" && reqDigest != expectedReq {
			code := ErrorCodeUnlockProofInvalid
			if createLoosening {
				code = ErrorCodeUnlockRequired
			}
			writeAppError(w, http.StatusForbidden, code, "unlock proof request digest does not match project folders and safety settings")
			return
		}
		if prevDigest := strings.TrimSpace(body.PreviewDigest); prevDigest != "" && prevDigest != expectedPrev {
			code := ErrorCodeUnlockProofInvalid
			if createLoosening {
				code = ErrorCodeUnlockRequired
			}
			writeAppError(w, http.StatusForbidden, code, "unlock proof preview digest does not match project folders and safety settings")
			return
		}
		if status, code, msg := h.verifyStationUnlockProof(r.Context(), dev, expectedReq, expectedPrev, body.UnlockProof); status != 0 {
			if createLoosening {
				code = ErrorCodeUnlockRequired
			}
			writeAppError(w, status, code, msg)
			return
		}
	} else if createLoosening {
		payloadSHA, shaErr := ComputeProjectSecurityPayloadSHA256(
			"create",
			"",
			body.DefaultApprovalMode,
			body.DefaultApprovalTTL,
			body.DefaultSandboxMode,
		)
		if shaErr != nil {
			writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to hash project security payload")
			return
		}
		if status, code, msg := h.verifySafetyUnlockProof(
			r.Context(),
			dev,
			SafetyProjectSecurityOp,
			payloadSHA,
			body.RequestDigest,
			body.PreviewDigest,
			body.UnlockProof,
		); status != 0 {
			writeAppError(w, status, code, msg)
			return
		}
	}

	if body.DefaultPersonaID == auraagent.GeneralID {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "General is the built-in worker and cannot be a project's persona")
		return
	}

	created, err := h.projects.CreateProject(r.Context(), &workspace.CreateProjectRequest{
		OwnerID:             dev.OwnerID,
		Slug:                body.Slug,
		Name:                body.Name,
		Instructions:        body.Instructions,
		DefaultPersonaID:    body.DefaultPersonaID,
		DefaultModelRoute:   body.DefaultModelRoute,
		DefaultApprovalMode: body.DefaultApprovalMode,
		ApprovalExpiresAt:   approvalExpiresAt,
		DefaultSandboxMode:  body.DefaultSandboxMode,
		Color:               body.Color,
		Icon:                body.Icon,
		Pinned:              body.Pinned,
		Folders:             storeFolders,
	})
	if err != nil {
		writeProjectStoreError(w, err)
		return
	}
	nodes := h.loadNodeTargetMap(r.Context(), dev)
	view := buildProjectView(&created, workspace.ProjectSessionStats{}, nodes)
	h.BroadcastProjectChanged(dev.OwnerID, "created", created.ID, &view)
	writeJSON(w, http.StatusCreated, struct {
		Project ProjectView `json:"project"`
	}{Project: view})
}

func (h *Handler) handleUpdateProject(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, projectID string) {
	if !requireOwnerProjectAccess(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	var body struct {
		Name                *string                      `json:"name,omitempty"`
		Slug                *string                      `json:"slug,omitempty"`
		Instructions        *string                      `json:"instructions,omitempty"`
		DefaultPersonaID    *string                      `json:"default_persona_id,omitempty"`
		DefaultModelRoute   *string                      `json:"default_model_route,omitempty"`
		DefaultApprovalMode patchString                  `json:"default_approval_mode"`
		DefaultApprovalTTL  patchString                  `json:"default_approval_ttl"`
		DefaultSandboxMode  patchString                  `json:"default_sandbox_mode"`
		Color               *string                      `json:"color,omitempty"`
		Icon                *string                      `json:"icon,omitempty"`
		Pinned              *bool                        `json:"pinned,omitempty"`
		RequestDigest       string                       `json:"request_digest,omitempty"`
		PreviewDigest       string                       `json:"preview_digest,omitempty"`
		UnlockProof         *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	current, curErr := h.projects.GetProject(r.Context(), dev.OwnerID, projectID)
	if curErr != nil {
		writeProjectStoreError(w, curErr)
		return
	}
	var defaultApprovalPtr, defaultSandboxPtr *string
	nextApproval := current.DefaultApprovalMode
	if body.DefaultApprovalMode.Present {
		v := strings.ToLower(strings.TrimSpace(body.DefaultApprovalMode.Value))
		defaultApprovalPtr = &v
		nextApproval = v
	}
	nextSandbox := current.DefaultSandboxMode
	if body.DefaultSandboxMode.Present {
		v := strings.ToLower(strings.TrimSpace(body.DefaultSandboxMode.Value))
		if v == string(security.SandboxModeNone) && !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
			writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "permanent default_sandbox_mode=none requires config_admin capability")
			return
		}
		defaultSandboxPtr = &v
		nextSandbox = v
	}
	nextApprovalExpires := current.ApprovalExpiresAt
	updateApprovalExpiry := false
	if body.DefaultApprovalMode.Present || body.DefaultApprovalTTL.Present {
		if nextApproval != string(security.ApprovalModeBypass) {
			nextApprovalExpires = nil
			updateApprovalExpiry = true
		} else {
			rawTTL := ""
			if body.DefaultApprovalTTL.Present {
				rawTTL = body.DefaultApprovalTTL.Value
			}
			parsedExp, expStatus, expCode, expMsg := resolveApprovalExpiryInput(
				rawTTL,
				nextApproval,
				dev,
				h.clock().UTC(),
				h.ownerLocation(),
			)
			if expStatus != 0 {
				writeAppError(w, expStatus, expCode, expMsg)
				return
			}
			nextApprovalExpires = parsedExp
			updateApprovalExpiry = true
		}
	}

	if body.DefaultApprovalMode.Present || body.DefaultApprovalTTL.Present || body.DefaultSandboxMode.Present {
		beforeEff := h.resolveProjectEffective(r.Context(), current.DefaultApprovalMode, current.ApprovalExpiresAt, current.DefaultSandboxMode)
		afterEff := h.resolveProjectEffective(r.Context(), nextApproval, nextApprovalExpires, nextSandbox)
		loosens := security.IsApprovalLoosening(beforeEff.ApprovalMode, afterEff.ApprovalMode) ||
			security.IsSandboxLoosening(beforeEff.SandboxMode, afterEff.SandboxMode) ||
			(beforeEff.ApprovalMode == security.ApprovalModeBypass && afterEff.ApprovalMode == security.ApprovalModeBypass && isExpiryLoosening(beforeEff.ApprovalExpiresAt, afterEff.ApprovalExpiresAt))
		if loosens {
			ttlForDigest := ""
			if body.DefaultApprovalTTL.Present {
				ttlForDigest = body.DefaultApprovalTTL.Value
			}
			payloadSHA, shaErr := ComputeProjectSecurityPayloadSHA256(
				"update",
				projectID,
				nextApproval,
				ttlForDigest,
				nextSandbox,
			)
			if shaErr != nil {
				writeAppError(w, http.StatusInternalServerError, ErrorCodeUnavailable, "failed to hash project security payload")
				return
			}
			if status, code, msg := h.verifySafetyUnlockProof(
				r.Context(),
				dev,
				SafetyProjectSecurityOp,
				payloadSHA,
				body.RequestDigest,
				body.PreviewDigest,
				body.UnlockProof,
			); status != 0 {
				writeAppError(w, status, code, msg)
				return
			}
		}
	}

	if body.DefaultPersonaID != nil && *body.DefaultPersonaID == auraagent.GeneralID {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "General is the built-in worker and cannot be a project's persona")
		return
	}

	updated, err := h.projects.UpdateProject(r.Context(), &workspace.UpdateProjectRequest{
		OwnerID:              dev.OwnerID,
		ProjectID:            projectID,
		Slug:                 body.Slug,
		Name:                 body.Name,
		Instructions:         body.Instructions,
		DefaultPersonaID:     body.DefaultPersonaID,
		DefaultModelRoute:    body.DefaultModelRoute,
		DefaultApprovalMode:  defaultApprovalPtr,
		ApprovalExpiresAt:    nextApprovalExpires,
		UpdateApprovalExpiry: updateApprovalExpiry,
		DefaultSandboxMode:   defaultSandboxPtr,
		Color:                body.Color,
		Icon:                 body.Icon,
		Pinned:               body.Pinned,
	})
	if err != nil {
		writeProjectStoreError(w, err)
		return
	}
	counts, _ := h.projects.SessionCounts(r.Context(), dev.OwnerID)
	nodes := h.loadNodeTargetMap(r.Context(), dev)
	view := buildProjectView(&updated, counts.ByProject[updated.ID], nodes)
	h.BroadcastProjectChanged(dev.OwnerID, "updated", updated.ID, &view)
	writeJSON(w, http.StatusOK, struct {
		Project ProjectView `json:"project"`
	}{Project: view})
}

func (h *Handler) resolveProjectEffective(ctx context.Context, projApproval string, projApprovalExp *time.Time, projSandbox string) security.EffectiveModes {
	if h != nil && h.securityPolicy != nil {
		snap := h.securityPolicy.LoadBaseSnapshot(ctx)
		return h.securityPolicy.ResolveEffective(&snap, principal.ClassOwner, turn.OriginApp, &security.ScopedOverrides{
			ProjectApprovalMode:      security.ApprovalMode(strings.TrimSpace(projApproval)),
			ProjectApprovalExpiresAt: projApprovalExp,
			ProjectSandboxMode:       security.SandboxMode(strings.TrimSpace(projSandbox)),
		})
	}
	appMode := security.ApprovalModeAutoSafe
	if m := security.ApprovalMode(strings.TrimSpace(projApproval)); m.Valid() {
		appMode = m
	}
	sbMode := security.SandboxModeEnforce
	if m := security.SandboxMode(strings.TrimSpace(projSandbox)); m.Valid() {
		sbMode = m
	}
	var exp *time.Time
	if appMode == security.ApprovalModeBypass {
		exp = projApprovalExp
	}
	return security.EffectiveModes{
		ApprovalMode:      appMode,
		ApprovalExpiresAt: exp,
		SandboxMode:       sbMode,
	}
}

func (h *Handler) handleArchiveProject(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, projectID string) {
	if !requireOwnerProjectAccess(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	var body struct {
		Archived bool `json:"archived"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	updated, err := h.projects.SetProjectArchived(r.Context(), dev.OwnerID, projectID, body.Archived)
	if err != nil {
		writeProjectStoreError(w, err)
		return
	}
	counts, _ := h.projects.SessionCounts(r.Context(), dev.OwnerID)
	nodes := h.loadNodeTargetMap(r.Context(), dev)
	view := buildProjectView(&updated, counts.ByProject[updated.ID], nodes)
	h.BroadcastProjectChanged(dev.OwnerID, "archived", updated.ID, &view)
	writeJSON(w, http.StatusOK, struct {
		Project ProjectView `json:"project"`
	}{Project: view})
}

func (h *Handler) handleDeleteProject(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, projectID string) {
	if !requireOwnerProjectAccess(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	detached, err := h.projects.DeleteProject(r.Context(), dev.OwnerID, projectID)
	if err != nil {
		writeProjectStoreError(w, err)
		return
	}
	h.BroadcastProjectChanged(dev.OwnerID, "deleted", projectID, nil)
	writeJSON(w, http.StatusOK, struct {
		Deleted          bool `json:"deleted"`
		DetachedSessions int  `json:"detached_sessions"`
	}{
		Deleted:          true,
		DetachedSessions: detached,
	})
}

func (h *Handler) handleAddProjectFolder(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, projectID string) {
	if !requireOwnerProjectAccess(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	var body struct {
		Alias          string                       `json:"alias,omitempty"`
		Location       string                       `json:"location"`
		RootPath       string                       `json:"root_path,omitempty"`
		DeviceID       string                       `json:"device_id,omitempty"`
		WorkspaceAlias string                       `json:"workspace_alias,omitempty"`
		ReadOnly       bool                         `json:"read_only"`
		IsPrimary      bool                         `json:"is_primary"`
		RequestDigest  string                       `json:"request_digest,omitempty"`
		PreviewDigest  string                       `json:"preview_digest,omitempty"`
		UnlockProof    *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	loc := strings.ToLower(strings.TrimSpace(body.Location))
	if loc != workspace.FolderLocationStation && loc != workspace.FolderLocationNode {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "folder location must be station or node")
		return
	}
	nowRaw := h.clock().UTC().Format(time.RFC3339Nano)
	var folderInput workspace.AddProjectFolderInput
	if loc == workspace.FolderLocationStation {
		validated, vErr := h.projects.ValidateStationPath(r.Context(), dev.OwnerID, projectID, body.RootPath)
		if vErr != nil {
			writeProjectStoreError(w, vErr)
			return
		}
		expectedReq, expectedPrev := computeStationGrantDigests(dev.OwnerID, stationGrantActionAddFolder, projectID, "", []stationGrantFolderDigest{{
			CanonicalPath:    validated.CanonicalPath,
			RootDigestSHA256: validated.RootDigestSHA256,
			ReadOnly:         body.ReadOnly,
		}})
		if reqDigest := strings.TrimSpace(body.RequestDigest); reqDigest != "" && reqDigest != expectedReq {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof request digest does not match validated station folder")
			return
		}
		if prevDigest := strings.TrimSpace(body.PreviewDigest); prevDigest != "" && prevDigest != expectedPrev {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof preview digest does not match validated station folder")
			return
		}
		if status, code, msg := h.verifyStationUnlockProof(r.Context(), dev, expectedReq, expectedPrev, body.UnlockProof); status != 0 {
			writeAppError(w, status, code, msg)
			return
		}
		folderInput = workspace.AddProjectFolderInput{
			Alias:            strings.TrimSpace(body.Alias),
			Location:         workspace.FolderLocationStation,
			RootPath:         validated.CanonicalPath,
			ReadOnly:         body.ReadOnly,
			IsPrimary:        body.IsPrimary,
			OwnerApproved:    true,
			RootDigestSHA256: validated.RootDigestSHA256,
			ApprovedAt:       nowRaw,
			ApprovedBy:       dev.ID,
		}
	} else {
		if status, code, msg := h.verifyNodeFolderApproved(r.Context(), dev, body.DeviceID, body.WorkspaceAlias); status != 0 {
			writeAppError(w, status, ErrorCode(code), msg)
			return
		}
		folderInput = workspace.AddProjectFolderInput{
			Alias:          strings.TrimSpace(body.Alias),
			Location:       workspace.FolderLocationNode,
			DeviceID:       strings.TrimSpace(body.DeviceID),
			WorkspaceAlias: strings.TrimSpace(body.WorkspaceAlias),
			ReadOnly:       body.ReadOnly,
			IsPrimary:      body.IsPrimary,
			OwnerApproved:  true,
			ApprovedAt:     nowRaw,
			ApprovedBy:     dev.ID,
		}
	}
	updated, added, err := h.projects.AddFolder(r.Context(), &workspace.AddProjectFolderRequest{
		OwnerID:   dev.OwnerID,
		ProjectID: projectID,
		Folder:    folderInput,
	})
	if err != nil {
		writeProjectStoreError(w, err)
		return
	}
	counts, _ := h.projects.SessionCounts(r.Context(), dev.OwnerID)
	nodes := h.loadNodeTargetMap(r.Context(), dev)
	view := buildProjectView(&updated, counts.ByProject[updated.ID], nodes)
	var addedView ProjectFolderView
	for i := range view.Folders {
		if view.Folders[i].ID == added.ID {
			addedView = view.Folders[i]
			break
		}
	}
	h.BroadcastProjectChanged(dev.OwnerID, "folders_changed", updated.ID, &view)
	writeJSON(w, http.StatusCreated, struct {
		Project ProjectView       `json:"project"`
		Folder  ProjectFolderView `json:"folder"`
	}{
		Project: view,
		Folder:  addedView,
	})
}

func (h *Handler) handleUpdateProjectFolder(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, projectID, folderID string) {
	if !requireOwnerProjectAccess(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	var body struct {
		Alias         *string                      `json:"alias,omitempty"`
		RootPath      *string                      `json:"root_path,omitempty"`
		ReadOnly      *bool                        `json:"read_only,omitempty"`
		IsPrimary     *bool                        `json:"is_primary,omitempty"`
		SortOrder     *int                         `json:"sort_order,omitempty"`
		RequestDigest string                       `json:"request_digest,omitempty"`
		PreviewDigest string                       `json:"preview_digest,omitempty"`
		UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
	}
	if !decodeJSONBody(w, r, &body) {
		return
	}
	proj, err := h.projects.GetProject(r.Context(), dev.OwnerID, projectID)
	if err != nil {
		writeProjectStoreError(w, err)
		return
	}
	var existing *workspace.ProjectFolder
	for i := range proj.Folders {
		if proj.Folders[i].ID == folderID {
			cp := proj.Folders[i]
			existing = &cp
			break
		}
	}
	if existing == nil {
		writeAppError(w, http.StatusNotFound, ErrorCode(workspace.ErrorCodeProjectFolderNotFound), "project folder not found")
		return
	}

	changingRoot := body.RootPath != nil && strings.TrimSpace(*body.RootPath) != existing.RootPath
	wideningRO := body.ReadOnly != nil && !*body.ReadOnly && existing.ReadOnly
	needsUnlock := existing.Location == workspace.FolderLocationStation && (changingRoot || wideningRO)

	var approvedPtr *bool
	var approvedAtPtr, approvedByPtr *string
	if needsUnlock {
		otherRoots := make([]string, 0, len(proj.Folders))
		for i := range proj.Folders {
			if proj.Folders[i].ID != folderID && proj.Folders[i].Location == workspace.FolderLocationStation {
				otherRoots = append(otherRoots, proj.Folders[i].RootPath)
			}
		}
		targetPath := existing.RootPath
		if body.RootPath != nil && strings.TrimSpace(*body.RootPath) != "" {
			targetPath = *body.RootPath
		}
		validated, vErr := workspace.ValidateStationFolderPath(targetPath, h.projects.StorageDataRoot(), otherRoots)
		if vErr != nil {
			writeProjectStoreError(w, vErr)
			return
		}
		targetReadOnly := existing.ReadOnly
		if body.ReadOnly != nil {
			targetReadOnly = *body.ReadOnly
		}
		expectedReq, expectedPrev := computeStationGrantDigests(dev.OwnerID, stationGrantActionUpdateFolder, projectID, folderID, []stationGrantFolderDigest{{
			CanonicalPath:    validated.CanonicalPath,
			RootDigestSHA256: validated.RootDigestSHA256,
			ReadOnly:         targetReadOnly,
		}})
		if reqDigest := strings.TrimSpace(body.RequestDigest); reqDigest != "" && reqDigest != expectedReq {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof request digest does not match station folder")
			return
		}
		if prevDigest := strings.TrimSpace(body.PreviewDigest); prevDigest != "" && prevDigest != expectedPrev {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof preview digest does not match station folder")
			return
		}
		if status, code, msg := h.verifyStationUnlockProof(r.Context(), dev, expectedReq, expectedPrev, body.UnlockProof); status != 0 {
			writeAppError(w, status, code, msg)
			return
		}
		v := true
		nowRaw := h.clock().UTC().Format(time.RFC3339Nano)
		by := dev.ID
		approvedPtr = &v
		approvedAtPtr = &nowRaw
		approvedByPtr = &by
	}

	updated, updatedFolder, err := h.projects.UpdateFolder(r.Context(), &workspace.UpdateProjectFolderRequest{
		OwnerID:       dev.OwnerID,
		ProjectID:     projectID,
		FolderID:      folderID,
		Alias:         body.Alias,
		RootPath:      body.RootPath,
		ReadOnly:      body.ReadOnly,
		IsPrimary:     body.IsPrimary,
		SortOrder:     body.SortOrder,
		OwnerApproved: approvedPtr,
		ApprovedAt:    approvedAtPtr,
		ApprovedBy:    approvedByPtr,
	})
	if err != nil {
		writeProjectStoreError(w, err)
		return
	}
	counts, _ := h.projects.SessionCounts(r.Context(), dev.OwnerID)
	nodes := h.loadNodeTargetMap(r.Context(), dev)
	view := buildProjectView(&updated, counts.ByProject[updated.ID], nodes)
	var folderView ProjectFolderView
	for i := range view.Folders {
		if view.Folders[i].ID == updatedFolder.ID {
			folderView = view.Folders[i]
			break
		}
	}
	h.BroadcastProjectChanged(dev.OwnerID, "folders_changed", updated.ID, &view)
	writeJSON(w, http.StatusOK, struct {
		Project ProjectView       `json:"project"`
		Folder  ProjectFolderView `json:"folder"`
	}{
		Project: view,
		Folder:  folderView,
	})
}

func (h *Handler) handleDeleteProjectFolder(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, projectID, folderID string) {
	if !requireOwnerProjectAccess(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	updated, err := h.projects.RemoveFolder(r.Context(), dev.OwnerID, projectID, folderID)
	if err != nil {
		writeProjectStoreError(w, err)
		return
	}
	counts, _ := h.projects.SessionCounts(r.Context(), dev.OwnerID)
	nodes := h.loadNodeTargetMap(r.Context(), dev)
	view := buildProjectView(&updated, counts.ByProject[updated.ID], nodes)
	h.BroadcastProjectChanged(dev.OwnerID, "folders_changed", updated.ID, &view)
	writeJSON(w, http.StatusOK, struct {
		Project ProjectView `json:"project"`
	}{Project: view})
}

type projectPreflightError struct {
	status           int
	code             string
	message          string
	projectID        string
	projectName      string
	hostKind         string
	deviceID         string
	deviceName       string
	reason           string
	canSwitchProject bool
}

func (e *projectPreflightError) Error() string {
	return e.message
}

func (h *Handler) preflightProjectForTurn(ctx context.Context, dev *appdevice.Device, projectID string) error {
	trimmed := strings.TrimSpace(projectID)
	if trimmed == "" || h.projects == nil {
		return nil
	}
	proj, err := h.projects.GetProject(ctx, dev.OwnerID, trimmed)
	if err != nil {
		if fault.HasCode(err, workspace.ErrorCodeProjectNotFound) {
			return &projectPreflightError{
				status:           http.StatusNotFound,
				code:             string(workspace.ErrorCodeProjectNotFound),
				message:          "project not found",
				projectID:        trimmed,
				hostKind:         workspace.ProjectHostKindNone,
				reason:           "project not found",
				canSwitchProject: true,
			}
		}
		return err
	}
	if proj.Archived {
		return &projectPreflightError{
			status:           http.StatusConflict,
			code:             string(workspace.ErrorCodeProjectArchived),
			message:          fmt.Sprintf("project %q is archived", proj.Name),
			projectID:        proj.ID,
			projectName:      proj.Name,
			hostKind:         proj.HostKind(),
			reason:           "project is archived and cannot accept new turns",
			canSwitchProject: true,
		}
	}
	switch proj.HostKind() {
	case workspace.ProjectHostKindStation:
		for i := range proj.Folders {
			f := proj.Folders[i]
			if !f.OwnerApproved {
				return &projectPreflightError{
					status:           http.StatusConflict,
					code:             "project_unapproved",
					message:          fmt.Sprintf("project folder %q is not approved", f.Alias),
					projectID:        proj.ID,
					projectName:      proj.Name,
					hostKind:         workspace.ProjectHostKindStation,
					reason:           "station folder requires owner approval",
					canSwitchProject: true,
				}
			}
			validated, vErr := workspace.ValidateStationFolderPath(f.RootPath, h.projects.StorageDataRoot(), nil)
			if vErr != nil || (f.RootDigestSHA256 != "" && validated.RootDigestSHA256 != f.RootDigestSHA256) {
				reason := "station folder directory is missing or changed on disk"
				if vErr != nil {
					reason = vErr.Error()
				}
				return &projectPreflightError{
					status:           http.StatusConflict,
					code:             string(workspace.ErrorCodeProjectRootUnavailable),
					message:          fmt.Sprintf("project folder %q is unavailable", f.Alias),
					projectID:        proj.ID,
					projectName:      proj.Name,
					hostKind:         workspace.ProjectHostKindStation,
					reason:           reason,
					canSwitchProject: true,
				}
			}
		}
	case workspace.ProjectHostKindNode:
		if h.nodes == nil {
			return &projectPreflightError{
				status:           http.StatusConflict,
				code:             "remote_node_offline",
				message:          "remote nodes service is unavailable",
				projectID:        proj.ID,
				projectName:      proj.Name,
				hostKind:         workspace.ProjectHostKindNode,
				deviceID:         proj.DeviceID(),
				deviceName:       proj.DeviceID(),
				reason:           "remote nodes service is unavailable",
				canSwitchProject: true,
			}
		}
		for i := range proj.Folders {
			f := proj.Folders[i]
			preflight, pErr := h.nodes.PreflightTarget(ctx, dev, f.DeviceID, f.WorkspaceAlias)
			if pErr != nil {
				code, _ := fault.CodeString(pErr)
				if code == "" {
					code = "remote_node_offline"
				}
				status := http.StatusConflict
				if code == "remote_node_capability_disabled" {
					status = http.StatusForbidden
				}
				devName := f.DeviceID
				reason := pErr.Error()
				if preflight != nil {
					if preflight.DeviceName != "" {
						devName = preflight.DeviceName
					}
					if preflight.Reason != "" {
						reason = preflight.Reason
					}
				}
				return &projectPreflightError{
					status:           status,
					code:             code,
					message:          pErr.Error(),
					projectID:        proj.ID,
					projectName:      proj.Name,
					hostKind:         workspace.ProjectHostKindNode,
					deviceID:         f.DeviceID,
					deviceName:       devName,
					reason:           reason,
					canSwitchProject: true,
				}
			}
		}
	}
	return nil
}

func (h *Handler) projectMetadataByID(ctx context.Context, ownerID string) (map[string]workspace.Project, error) {
	if h.projects == nil || strings.TrimSpace(ownerID) == "" {
		return map[string]workspace.Project{}, nil
	}
	projects, err := h.projects.ListProjects(ctx, ownerID, true)
	if err != nil {
		return nil, err
	}
	out := make(map[string]workspace.Project, len(projects))
	for i := range projects {
		out[projects[i].ID] = projects[i]
	}
	return out, nil
}
