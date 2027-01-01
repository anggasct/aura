package appchannel_test

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/workspace"
)

type stationGrantChallengeResp struct {
	RequestDigest   string `json:"request_digest"`
	PreviewDigest   string `json:"preview_digest"`
	UnlockChallenge struct {
		OperationID   string `json:"operation_id"`
		RequestDigest string `json:"request_digest"`
		PreviewDigest string `json:"preview_digest"`
		Nonce         string `json:"nonce"`
	} `json:"unlock_challenge"`
}

func requestStationGrantChallenge(t *testing.T, baseURL, tok string, payload map[string]any) stationGrantChallengeResp {
	t.Helper()
	status, _, raw := doJSON(t, http.MethodPost, baseURL+"/v1/app/projects/station-grant-challenge", tok, payload, nil)
	if status != http.StatusOK {
		t.Fatalf("POST /v1/app/projects/station-grant-challenge = %d %s", status, raw)
	}
	var resp stationGrantChallengeResp
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode station-grant-challenge: %v (%s)", err, raw)
	}
	if resp.RequestDigest == "" || resp.PreviewDigest == "" || resp.UnlockChallenge.Nonce == "" || resp.UnlockChallenge.OperationID != "projects.approve_station_folder" {
		t.Fatalf("unexpected station-grant-challenge response: %+v (%s)", resp, raw)
	}
	return resp
}

func signStationGrant(t *testing.T, priv ed25519.PrivateKey, deviceID string, ch *stationGrantChallengeResp) *durable.ApprovalUnlockProof {
	t.Helper()
	return signOperationUnlock(t, priv, ch.UnlockChallenge.OperationID, deviceID, ch.RequestDigest, ch.PreviewDigest, ch.UnlockChallenge.Nonce)
}

func TestAppProjectsFullLifecycleBiometricAndMultiRootWorkbench(t *testing.T) {
	t.Parallel()
	rig := newTestRig(t)
	deviceID, tok, priv := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})

	sub := rig.hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	t.Cleanup(sub.Close)
	<-sub.Frames()

	dirDocs := t.TempDir()
	dirCode := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirDocs, "guide.md"), []byte("# Guide\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirCode, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirCode, ".env"), []byte("SECRET=123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dirCode, ".env"), filepath.Join(dirCode, "link.txt")); err != nil {
		t.Fatal(err)
	}

	t.Run("validate-path rejects relative, parent traversal, symlink, and missing paths", func(t *testing.T) {
		symDir := filepath.Join(t.TempDir(), "sym")
		if err := os.Symlink(dirDocs, symDir); err != nil {
			t.Fatal(err)
		}
		for _, badPath := range []string{"relative/path", "/tmp/../etc", symDir, filepath.Join(t.TempDir(), "does-not-exist")} {
			status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects/validate-path", tok, map[string]any{"root_path": badPath}, nil)
			if status != http.StatusOK {
				t.Fatalf("validate-path(%q) status = %d %s", badPath, status, raw)
			}
			var resp struct {
				Valid     bool   `json:"valid"`
				ErrorCode string `json:"error_code"`
			}
			if err := json.Unmarshal(raw, &resp); err != nil || resp.Valid || resp.ErrorCode == "" {
				t.Fatalf("validate-path(%q) = %s, want valid=false with error_code", badPath, raw)
			}
		}
	})

	status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", tok, map[string]any{
		"name":         "Zero Folder Notes",
		"instructions": "Keep summaries brief.",
		"color":        "emerald",
		"icon":         "book",
	}, nil)
	if status != http.StatusCreated {
		t.Fatalf("create 0-folder project = %d %s", status, raw)
	}
	var zeroCreated struct {
		Project struct {
			ID       string `json:"id"`
			Slug     string `json:"slug"`
			HostKind string `json:"host_kind"`
		} `json:"project"`
	}
	if err := json.Unmarshal(raw, &zeroCreated); err != nil || zeroCreated.Project.ID == "" || zeroCreated.Project.HostKind != workspace.ProjectHostKindNone {
		t.Fatalf("decode 0-folder project: %v (%s)", err, raw)
	}

	status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/workspace/tree?project_id="+zeroCreated.Project.ID, tok, nil, nil)
	if status != http.StatusConflict || !strings.Contains(string(raw), "project_no_workspace") {
		t.Fatalf("0-folder workbench tree = %d %s, want 409 project_no_workspace", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/projects/"+zeroCreated.Project.ID, tok, map[string]any{
		"name":         "Writing Desk",
		"instructions": "Updated instructions without biometric prompt.",
		"pinned":       true,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("PATCH project metadata = %d %s", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects/"+zeroCreated.Project.ID+"/folders", tok, map[string]any{
		"alias":      "docs",
		"location":   "station",
		"root_path":  dirDocs,
		"read_only":  true,
		"is_primary": true,
	}, nil)
	if status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_required") {
		t.Fatalf("attach station folder without proof = %d %s, want 403 unlock_proof_required", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects/validate-path", tok, map[string]any{
		"root_path":  dirDocs,
		"project_id": zeroCreated.Project.ID,
		"read_only":  true,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("validate-path(dirDocs) = %d %s", status, raw)
	}
	var valDocs struct {
		Valid           bool   `json:"valid"`
		CanonicalPath   string `json:"canonical_path"`
		RootDigest      string `json:"root_digest_sha256"`
		RequestDigest   string `json:"request_digest"`
		PreviewDigest   string `json:"preview_digest"`
		UnlockChallenge *struct {
			OperationID   string `json:"operation_id"`
			RequestDigest string `json:"request_digest"`
			PreviewDigest string `json:"preview_digest"`
			Nonce         string `json:"nonce"`
		} `json:"unlock_challenge"`
	}
	if err := json.Unmarshal(raw, &valDocs); err != nil || !valDocs.Valid || valDocs.UnlockChallenge == nil || valDocs.UnlockChallenge.OperationID != "projects.approve_station_folder" {
		t.Fatalf("validate-path(dirDocs) decode = %+v (%s)", valDocs, raw)
	}

	badProof := signOperationUnlock(t, priv, valDocs.UnlockChallenge.OperationID, deviceID, strings.Repeat("a", 64), valDocs.UnlockChallenge.PreviewDigest, valDocs.UnlockChallenge.Nonce)
	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects/"+zeroCreated.Project.ID+"/folders", tok, map[string]any{
		"alias":        "docs",
		"location":     "station",
		"root_path":    dirDocs,
		"read_only":    true,
		"is_primary":   true,
		"unlock_proof": badProof,
	}, nil)
	if status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_invalid") {
		t.Fatalf("invalid proof = %d %s, want 403 unlock_proof_invalid", status, raw)
	}

	docsCh := requestStationGrantChallenge(t, rig.server.URL, tok, map[string]any{
		"action":     "add_folder",
		"project_id": zeroCreated.Project.ID,
		"folders":    []map[string]any{{"root_path": dirDocs, "read_only": true}},
	})
	validProofDocs := signStationGrant(t, priv, deviceID, &docsCh)

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects/"+zeroCreated.Project.ID+"/folders", tok, map[string]any{
		"alias":          "docs",
		"location":       "station",
		"root_path":      dirDocs,
		"read_only":      true,
		"is_primary":     true,
		"request_digest": docsCh.RequestDigest,
		"preview_digest": docsCh.PreviewDigest,
		"unlock_proof":   validProofDocs,
	}, nil)
	if status != http.StatusCreated {
		t.Fatalf("attach station folder docs = %d %s", status, raw)
	}
	var attachedDocs struct {
		Folder struct {
			ID       string `json:"id"`
			Alias    string `json:"alias"`
			ReadOnly bool   `json:"read_only"`
		} `json:"folder"`
	}
	if err := json.Unmarshal(raw, &attachedDocs); err != nil || attachedDocs.Folder.ID == "" || !attachedDocs.Folder.ReadOnly {
		t.Fatalf("decode attachedDocs: %v (%s)", err, raw)
	}

	codeCh := requestStationGrantChallenge(t, rig.server.URL, tok, map[string]any{
		"action":     "add_folder",
		"project_id": zeroCreated.Project.ID,
		"folders":    []map[string]any{{"root_path": dirCode, "read_only": false}},
	})
	validProofCode := signStationGrant(t, priv, deviceID, &codeCh)
	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects/"+zeroCreated.Project.ID+"/folders", tok, map[string]any{
		"alias":          "code",
		"location":       "station",
		"root_path":      dirCode,
		"read_only":      false,
		"request_digest": codeCh.RequestDigest,
		"preview_digest": codeCh.PreviewDigest,
		"unlock_proof":   validProofCode,
	}, nil)
	if status != http.StatusCreated {
		t.Fatalf("attach station folder code = %d %s", status, raw)
	}
	var attachedCode struct {
		Folder struct {
			ID string `json:"id"`
		} `json:"folder"`
	}
	_ = json.Unmarshal(raw, &attachedCode)

	status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/projects/"+zeroCreated.Project.ID+"/folders/"+attachedCode.Folder.ID, tok, map[string]any{
		"read_only": true,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("tighten RW->RO without proof = %d %s, want 200", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/projects/"+zeroCreated.Project.ID+"/folders/"+attachedCode.Folder.ID, tok, map[string]any{
		"read_only": false,
	}, nil)
	if status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_required") {
		t.Fatalf("widen RO->RW without proof = %d %s, want 403 unlock_proof_required", status, raw)
	}

	widenCh := requestStationGrantChallenge(t, rig.server.URL, tok, map[string]any{
		"action":     "update_folder",
		"project_id": zeroCreated.Project.ID,
		"folder_id":  attachedCode.Folder.ID,
	})
	widenProof := signStationGrant(t, priv, deviceID, &widenCh)
	status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/projects/"+zeroCreated.Project.ID+"/folders/"+attachedCode.Folder.ID, tok, map[string]any{
		"read_only":      false,
		"request_digest": widenCh.RequestDigest,
		"preview_digest": widenCh.PreviewDigest,
		"unlock_proof":   widenProof,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("widen RO->RW with proof = %d %s, want 200", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/workspace/file?project_id="+zeroCreated.Project.ID+"&folder=docs&path=guide.md", tok, nil, nil)
	if status != http.StatusOK || !strings.Contains(string(raw), "# Guide") {
		t.Fatalf("workbench file docs/guide.md = %d %s", status, raw)
	}
	status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/workspace/file?project_id="+zeroCreated.Project.ID+"&folder=code&path=main.go", tok, nil, nil)
	if status != http.StatusOK || !strings.Contains(string(raw), "package main") {
		t.Fatalf("workbench file code/main.go = %d %s", status, raw)
	}
	status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/workspace/file?project_id="+zeroCreated.Project.ID+"&folder=code&path=.env", tok, nil, nil)
	if status != http.StatusForbidden {
		t.Fatalf("workbench file code/.env = %d %s, want 403", status, raw)
	}
	status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/workspace/file?project_id="+zeroCreated.Project.ID+"&folder=code&path=link.txt", tok, nil, nil)
	if status != http.StatusForbidden {
		t.Fatalf("workbench file code/link.txt symlink = %d %s, want 403", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions", tok, map[string]any{
		"project_id": zeroCreated.Project.ID,
		"title":      "Project Thread",
	}, nil)
	if status != http.StatusCreated {
		t.Fatalf("POST /v1/app/sessions = %d %s", status, raw)
	}
	var createdSess struct {
		Session struct {
			ID        string `json:"id"`
			ProjectID string `json:"project_id"`
		} `json:"session"`
	}
	if err := json.Unmarshal(raw, &createdSess); err != nil || createdSess.Session.ID == "" || createdSess.Session.ProjectID != zeroCreated.Project.ID {
		t.Fatalf("decode created session: %v (%s)", err, raw)
	}

	status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/sessions?project_id="+zeroCreated.Project.ID, tok, nil, nil)
	if status != http.StatusOK || !strings.Contains(string(raw), createdSess.Session.ID) {
		t.Fatalf("GET sessions?project_id = %d %s", status, raw)
	}
	status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/sessions?project_id=none", tok, nil, nil)
	if status != http.StatusOK || strings.Contains(string(raw), createdSess.Session.ID) {
		t.Fatalf("GET sessions?project_id=none should exclude project session = %d %s", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects/"+zeroCreated.Project.ID+"/archive", tok, map[string]any{"archived": true}, nil)
	if status != http.StatusOK {
		t.Fatalf("archive project = %d %s", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions/"+createdSess.Session.ID+"/messages", tok, map[string]any{
		"text": "hello archived",
	}, map[string]string{"Idempotency-Key": "idem-arch-1"})
	if status != http.StatusConflict || !strings.Contains(string(raw), "project_archived") {
		t.Fatalf("message on archived project session = %d %s, want 409 project_archived", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodDelete, rig.server.URL+"/v1/app/projects/"+zeroCreated.Project.ID, tok, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("DELETE project = %d %s", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/sessions?project_id=none", tok, nil, nil)
	if status != http.StatusOK || !strings.Contains(string(raw), createdSess.Session.ID) {
		t.Fatalf("session must be detached to general after project delete = %d %s", status, raw)
	}

	var changes []string
	deadline := time.After(10 * time.Second)
	for !slices.Contains(changes, "deleted") {
		select {
		case frame, open := <-sub.Frames():
			if !open {
				t.Fatalf("the subscription ended after %q", changes)
			}
			if frame.Stream != turn.HubStreamSystem || frame.Type != "project.changed" {
				continue
			}
			var payload struct {
				Action string `json:"action"`
			}
			if err := json.Unmarshal(frame.Payload, &payload); err != nil {
				t.Fatalf("decode project.changed: %v", err)
			}
			changes = append(changes, payload.Action)
		case <-deadline:
			t.Fatalf("no project.changed for the delete, got %q", changes)
		}
	}
	want := []string{"created", "updated", "folders_changed", "folders_changed", "folders_changed", "folders_changed", "archived", "deleted"}
	if !slices.Equal(changes, want) {
		t.Fatalf("project.changed = %q, want %q", changes, want)
	}
}

func TestStationGrantChallengeStrictBindingAndAntiBypass(t *testing.T) {
	t.Parallel()
	rig := newTestRig(t)
	deviceID, tok, priv := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})

	dirSafe := t.TempDir()
	dirOther := t.TempDir()
	dirRelocated := t.TempDir()
	dirExtra := t.TempDir()

	t.Run("single-folder proof is rejected when creating multi-folder project", func(t *testing.T) {
		ch := requestStationGrantChallenge(t, rig.server.URL, tok, map[string]any{
			"action":  "create_project",
			"folders": []map[string]any{{"root_path": dirSafe, "read_only": false}},
		})
		proof := signStationGrant(t, priv, deviceID, &ch)

		status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", tok, map[string]any{
			"name": "Bypass Attempt With Client Digests",
			"folders": []map[string]any{
				{"alias": "safe", "location": "station", "root_path": dirSafe, "read_only": false, "is_primary": true},
				{"alias": "other", "location": "station", "root_path": dirOther, "read_only": false},
			},
			"request_digest": ch.RequestDigest,
			"preview_digest": ch.PreviewDigest,
			"unlock_proof":   proof,
		}, nil)
		if status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_invalid") {
			t.Fatalf("multi-folder bypass with client digests = %d %s, want 403 unlock_proof_invalid", status, raw)
		}

		status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", tok, map[string]any{
			"name": "Bypass Attempt Without Client Digests",
			"folders": []map[string]any{
				{"alias": "safe", "location": "station", "root_path": dirSafe, "read_only": false, "is_primary": true},
				{"alias": "other", "location": "station", "root_path": dirOther, "read_only": false},
			},
			"unlock_proof": proof,
		}, nil)
		if status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_invalid") {
			t.Fatalf("multi-folder bypass without client digests = %d %s, want 403 unlock_proof_invalid", status, raw)
		}
	})

	t.Run("read_only true proof is rejected when submitting read_only false", func(t *testing.T) {
		ch := requestStationGrantChallenge(t, rig.server.URL, tok, map[string]any{
			"action":  "create_project",
			"folders": []map[string]any{{"root_path": dirSafe, "read_only": true}},
		})
		proof := signStationGrant(t, priv, deviceID, &ch)

		status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", tok, map[string]any{
			"name": "RO To RW Bypass",
			"folders": []map[string]any{
				{"alias": "safe", "location": "station", "root_path": dirSafe, "read_only": false, "is_primary": true},
			},
			"unlock_proof": proof,
		}, nil)
		if status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_invalid") {
			t.Fatalf("read_only mismatch on create_project = %d %s, want 403 unlock_proof_invalid", status, raw)
		}
	})

	t.Run("cross-project add_folder proof is rejected on another project", func(t *testing.T) {
		createZero := func(name string) string {
			t.Helper()
			status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", tok, map[string]any{"name": name}, nil)
			if status != http.StatusCreated {
				t.Fatalf("create %s = %d %s", name, status, raw)
			}
			var out struct {
				Project struct {
					ID string `json:"id"`
				} `json:"project"`
			}
			if err := json.Unmarshal(raw, &out); err != nil || out.Project.ID == "" {
				t.Fatalf("decode %s: %v (%s)", name, err, raw)
			}
			return out.Project.ID
		}
		projA := createZero("Project Alpha")
		projB := createZero("Project Beta")

		chA := requestStationGrantChallenge(t, rig.server.URL, tok, map[string]any{
			"action":     "add_folder",
			"project_id": projA,
			"folders":    []map[string]any{{"root_path": dirSafe, "read_only": false}},
		})
		proofA := signStationGrant(t, priv, deviceID, &chA)

		status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects/"+projB+"/folders", tok, map[string]any{
			"alias":        "safe",
			"location":     "station",
			"root_path":    dirSafe,
			"read_only":    false,
			"unlock_proof": proofA,
		}, nil)
		if status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_invalid") {
			t.Fatalf("cross-project proof replay = %d %s, want 403 unlock_proof_invalid", status, raw)
		}
	})

	t.Run("happy-path round-trips via station-grant-challenge", func(t *testing.T) {
		chOne := requestStationGrantChallenge(t, rig.server.URL, tok, map[string]any{
			"action":  "create_project",
			"folders": []map[string]any{{"root_path": dirSafe, "read_only": true}},
		})
		status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", tok, map[string]any{
			"name": "Single Station Project",
			"folders": []map[string]any{
				{"alias": "safe", "location": "station", "root_path": dirSafe, "read_only": true, "is_primary": true},
			},
			"request_digest": chOne.RequestDigest,
			"preview_digest": chOne.PreviewDigest,
			"unlock_proof":   signStationGrant(t, priv, deviceID, &chOne),
		}, nil)
		if status != http.StatusCreated {
			t.Fatalf("create 1-folder project = %d %s", status, raw)
		}

		chTwo := requestStationGrantChallenge(t, rig.server.URL, tok, map[string]any{
			"action": "create_project",
			"folders": []map[string]any{
				{"root_path": dirOther, "read_only": false},
				{"root_path": dirSafe, "read_only": true},
			},
		})
		status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects", tok, map[string]any{
			"name": "Multi Station Project",
			"folders": []map[string]any{
				{"alias": "safe", "location": "station", "root_path": dirSafe, "read_only": true, "is_primary": true},
				{"alias": "other", "location": "station", "root_path": dirOther, "read_only": false},
			},
			"request_digest": chTwo.RequestDigest,
			"preview_digest": chTwo.PreviewDigest,
			"unlock_proof":   signStationGrant(t, priv, deviceID, &chTwo),
		}, nil)
		if status != http.StatusCreated {
			t.Fatalf("create 2-folder project = %d %s", status, raw)
		}
		var multiCreated struct {
			Project struct {
				ID      string `json:"id"`
				Folders []struct {
					ID       string `json:"id"`
					Alias    string `json:"alias"`
					ReadOnly bool   `json:"read_only"`
				} `json:"folders"`
			} `json:"project"`
		}
		if err := json.Unmarshal(raw, &multiCreated); err != nil || len(multiCreated.Project.Folders) != 2 {
			t.Fatalf("decode multiCreated: %v (%s)", err, raw)
		}
		var safeFolderID string
		for _, f := range multiCreated.Project.Folders {
			if f.Alias == "safe" {
				safeFolderID = f.ID
			}
		}

		chAdd := requestStationGrantChallenge(t, rig.server.URL, tok, map[string]any{
			"action":     "add_folder",
			"project_id": multiCreated.Project.ID,
			"folders":    []map[string]any{{"root_path": dirExtra, "read_only": true}},
		})
		status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/projects/"+multiCreated.Project.ID+"/folders", tok, map[string]any{
			"alias":          "extra",
			"location":       "station",
			"root_path":      dirExtra,
			"read_only":      true,
			"request_digest": chAdd.RequestDigest,
			"preview_digest": chAdd.PreviewDigest,
			"unlock_proof":   signStationGrant(t, priv, deviceID, &chAdd),
		}, nil)
		if status != http.StatusCreated {
			t.Fatalf("add_folder = %d %s", status, raw)
		}

		chWiden := requestStationGrantChallenge(t, rig.server.URL, tok, map[string]any{
			"action":     "update_folder",
			"project_id": multiCreated.Project.ID,
			"folder_id":  safeFolderID,
		})
		status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/projects/"+multiCreated.Project.ID+"/folders/"+safeFolderID, tok, map[string]any{
			"read_only":      false,
			"request_digest": chWiden.RequestDigest,
			"preview_digest": chWiden.PreviewDigest,
			"unlock_proof":   signStationGrant(t, priv, deviceID, &chWiden),
		}, nil)
		if status != http.StatusOK {
			t.Fatalf("update_folder widen RO->RW = %d %s", status, raw)
		}

		chRoot := requestStationGrantChallenge(t, rig.server.URL, tok, map[string]any{
			"action":     "update_folder",
			"project_id": multiCreated.Project.ID,
			"folder_id":  safeFolderID,
			"folders":    []map[string]any{{"root_path": dirRelocated}},
		})
		status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/projects/"+multiCreated.Project.ID+"/folders/"+safeFolderID, tok, map[string]any{
			"root_path":      dirRelocated,
			"request_digest": chRoot.RequestDigest,
			"preview_digest": chRoot.PreviewDigest,
			"unlock_proof":   signStationGrant(t, priv, deviceID, &chRoot),
		}, nil)
		if status != http.StatusOK {
			t.Fatalf("update_folder change root_path = %d %s", status, raw)
		}
	})
}

type stubRemoteWorkspaceReader struct {
	fileJSON json.RawMessage
	diffJSON json.RawMessage
}

func (s *stubRemoteWorkspaceReader) Tree(_ context.Context, _, _, _, _ string, _ int) (json.RawMessage, error) {
	return json.RawMessage(`{"root_label":"remote","path":"","entries":[],"truncated":false}`), nil
}

func (s *stubRemoteWorkspaceReader) File(_ context.Context, _, _, _, _ string) (json.RawMessage, error) {
	return s.fileJSON, nil
}

func (s *stubRemoteWorkspaceReader) Diff(_ context.Context, _, _, _ string) (json.RawMessage, error) {
	return s.diffJSON, nil
}

func TestRemoteNodeWorkbenchRedactsSecrets(t *testing.T) {
	t.Parallel()

	const canarySecret = "sk-remote-canary-secret-token-99887766"
	vault := secret.New()
	vault.Set("remote_api_key", canarySecret)

	filePayload, err := json.Marshal(map[string]any{
		"path":       "src/config.go",
		"binary":     false,
		"size_bytes": 64,
		"truncated":  false,
		"content":    "package cfg\nconst Token = \"" + canarySecret + "\"\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	diffText := strings.Join([]string{
		"diff --git a/src/config.go b/src/config.go",
		"--- a/src/config.go",
		"+++ b/src/config.go",
		"@@ -1 +1,2 @@",
		"+const Token = \"" + canarySecret + "\"",
		"diff --git a/.env b/.env",
		"--- a/.env",
		"+++ b/.env",
		"@@ -1 +1 @@",
		"+DB_PASS=unregistered-dotenv-secret",
	}, "\n")
	diffPayload, err := json.Marshal(map[string]any{
		"source":    "git",
		"diff":      diffText,
		"truncated": false,
		"files": []map[string]any{
			{"path": "src/config.go", "additions": 1, "deletions": 0},
			{"path": ".env", "additions": 1, "deletions": 0},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var projStore *workspace.ProjectStore
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		projStore = opts.Projects
		opts.RemoteWorkspace = &stubRemoteWorkspaceReader{fileJSON: filePayload, diffJSON: diffPayload}
		opts.SecretRedactor = vault
	})
	_, ownerChatToken, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})

	created, err := projStore.CreateProject(t.Context(), &workspace.CreateProjectRequest{
		OwnerID: principal.OwnerID,
		Name:    "Remote Secret Project",
		Folders: []workspace.AddProjectFolderInput{{
			Alias:          "app",
			Location:       workspace.FolderLocationNode,
			DeviceID:       "dev-node-1",
			WorkspaceAlias: "app",
			IsPrimary:      true,
			OwnerApproved:  true,
		}},
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	status, _, raw := doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/workspace/file?project_id="+created.ID+"&path=src/config.go", ownerChatToken, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("remote file status = %d body=%s", status, raw)
	}
	if strings.Contains(string(raw), canarySecret) {
		t.Fatalf("remote file response leaked canary secret: %s", raw)
	}
	if !strings.Contains(string(raw), "package cfg") {
		t.Fatalf("remote file response missing expected content: %s", raw)
	}

	status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/workspace/diff?project_id="+created.ID, ownerChatToken, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("remote diff status = %d body=%s", status, raw)
	}
	if strings.Contains(string(raw), canarySecret) {
		t.Fatalf("remote diff response leaked canary secret: %s", raw)
	}
	if strings.Contains(string(raw), "unregistered-dotenv-secret") || strings.Contains(string(raw), `".env"`) {
		t.Fatalf("remote diff response leaked denied .env section or file stat: %s", raw)
	}
}

func TestUnsentNewChatPersistsProjectBindingAcrossTurnsAndAttachments(t *testing.T) {
	t.Parallel()
	var projStore *workspace.ProjectStore
	var sessStore appchannel.SessionStore
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		projStore = opts.Projects
		sessStore = opts.Sessions
	})
	_, tok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})

	sub := rig.hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	t.Cleanup(sub.Close)
	<-sub.Frames()

	dir := t.TempDir()
	proj, err := projStore.CreateProject(t.Context(), &workspace.CreateProjectRequest{
		OwnerID: principal.OwnerID,
		Name:    "Unsent Chat Binding Project",
		Folders: []workspace.AddProjectFolderInput{{
			Alias:         "code",
			Location:      workspace.FolderLocationStation,
			RootPath:      dir,
			IsPrimary:     true,
			OwnerApproved: true,
		}},
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	t.Run("first turn persists project_id and second turn inherits it", func(t *testing.T) {
		sid := "main/app/aaaaaaaaaaaaaaaaaaaaaaaaaa"
		status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions/"+url.PathEscape(sid)+"/messages", tok, map[string]any{
			"text":       "hello from turn 1",
			"project_id": proj.ID,
		}, nil)
		if status != http.StatusAccepted {
			t.Fatalf("turn 1 status = %d body=%s", status, raw)
		}

		sawUpdated := false
		deadline := time.After(2 * time.Second)
		for !sawUpdated {
			select {
			case frame := <-sub.Frames():
				if frame.Type == "session.updated" && frame.SessionID == sid {
					var p struct {
						ProjectID *string `json:"project_id"`
					}
					if json.Unmarshal(frame.Payload, &p) == nil && p.ProjectID != nil && *p.ProjectID == proj.ID {
						sawUpdated = true
					}
				}
			case <-deadline:
				t.Fatal("timed out waiting for session.updated with persisted project_id")
			}
		}

		sess, err := sessStore.Get(t.Context(), sid)
		if err != nil {
			t.Fatalf("sessions.Get: %v", err)
		}
		if sess.ProjectID != proj.ID {
			t.Fatalf("persisted session ProjectID = %q, want %q", sess.ProjectID, proj.ID)
		}

		status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/sessions?limit=20", tok, nil, nil)
		if status != http.StatusOK || !strings.Contains(string(raw), proj.ID) {
			t.Fatalf("listSessions = %d %s, want project_id %q", status, raw, proj.ID)
		}

		status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions/"+url.PathEscape(sid)+"/messages", tok, map[string]any{
			"text": "hello from turn 2 without explicit project_id",
		}, nil)
		if status != http.StatusAccepted {
			t.Fatalf("turn 2 status = %d body=%s", status, raw)
		}

		rig.turns.mu.Lock()
		lastTurn := rig.turns.submitted[len(rig.turns.submitted)-1]
		rig.turns.mu.Unlock()
		if lastTurn.ExecutionTarget == nil || lastTurn.ExecutionTarget.ProjectID != proj.ID {
			t.Fatalf("turn 2 ExecutionTarget = %+v, want ProjectID %q", lastTurn.ExecutionTarget, proj.ID)
		}
	})

	t.Run("attachment upload before first turn still persists project_id on turn 1", func(t *testing.T) {
		sid := "main/app/bbbbbbbbbbbbbbbbbbbbbbbbbb"
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, rig.server.URL+"/v1/app/attachments", strings.NewReader("hello attachment"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("X-Aura-Session", sid)
		req.Header.Set("X-Aura-Upload-Key", "up_key_1")
		req.Header.Set("X-Aura-Filename", "note.txt")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("upload attachment: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
			t.Fatalf("upload attachment status = %d", resp.StatusCode)
		}
		var att struct {
			ArtifactID string `json:"artifact_id"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&att); err != nil {
			t.Fatalf("decode attachment: %v", err)
		}

		status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions/"+url.PathEscape(sid)+"/messages", tok, map[string]any{
			"text":           "analyze this file",
			"attachment_ids": []string{att.ArtifactID},
			"project_id":     proj.ID,
		}, nil)
		if status != http.StatusAccepted {
			t.Fatalf("turn 1 with attachment status = %d body=%s", status, raw)
		}
		sess, err := sessStore.Get(t.Context(), sid)
		if err != nil {
			t.Fatalf("sessions.Get after attachment+turn1: %v", err)
		}
		if sess.ProjectID != proj.ID {
			t.Fatalf("session ProjectID after attachment+turn1 = %q, want %q", sess.ProjectID, proj.ID)
		}
	})

	t.Run("invalid project_id on unsent chat fails without creating orphan session", func(t *testing.T) {
		sid := "main/app/cccccccccccccccccccccccccc"
		status, _, _ := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions/"+url.PathEscape(sid)+"/messages", tok, map[string]any{
			"text":       "should fail",
			"project_id": "proj_does_not_exist",
		}, nil)
		if status == http.StatusAccepted || status == http.StatusOK {
			t.Fatalf("expected failure for missing project_id, got %d", status)
		}
		if _, err := sessStore.Get(t.Context(), sid); err == nil {
			t.Fatal("expected no orphan session row created when project preflight fails")
		}
	})
}

type recordingCheckpointReader struct {
	list      []workspace.Checkpoint
	diff      workspace.CheckpointDiff
	diffCalls int
}

func (r *recordingCheckpointReader) Get(_ context.Context, id string) (workspace.Checkpoint, bool, error) {
	for i := range r.list {
		if r.list[i].ID == id {
			return r.list[i], true, nil
		}
	}
	return workspace.Checkpoint{}, false, nil
}

func (r *recordingCheckpointReader) List(_ context.Context, sessionID string, _ int) ([]workspace.Checkpoint, error) {
	out := make([]workspace.Checkpoint, 0, len(r.list))
	for i := range r.list {
		if r.list[i].SessionID == sessionID {
			out = append(out, r.list[i])
		}
	}
	return out, nil
}

func (r *recordingCheckpointReader) Diff(_ context.Context, _ string) (workspace.CheckpointDiff, error) {
	r.diffCalls++
	return r.diff, nil
}

func TestWorkspaceCheckpointsAllFoldersAndCheckpointDiffAuthorization(t *testing.T) {
	t.Parallel()
	dirCode := t.TempDir()
	dirDocs := t.TempDir()
	dirUnapproved := t.TempDir()
	dirOther := t.TempDir()

	cpReader := &recordingCheckpointReader{
		diff: workspace.CheckpointDiff{
			Modified: []string{"main.go"},
			DiffStat: "main.go | 2 +-",
		},
	}

	var projStore *workspace.ProjectStore
	var sessStore appchannel.SessionStore
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		projStore = opts.Projects
		sessStore = opts.Sessions
		opts.WorkspaceCheckpoints = cpReader
	})
	_, tok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})

	projA, err := projStore.CreateProject(t.Context(), &workspace.CreateProjectRequest{
		OwnerID: principal.OwnerID,
		Name:    "Multi Root Workbench",
		Folders: []workspace.AddProjectFolderInput{
			{Alias: "code", Location: workspace.FolderLocationStation, RootPath: dirCode, IsPrimary: true, OwnerApproved: true},
			{Alias: "docs", Location: workspace.FolderLocationStation, RootPath: dirDocs, OwnerApproved: true},
			{Alias: "pending", Location: workspace.FolderLocationStation, RootPath: dirUnapproved, OwnerApproved: false},
		},
	})
	if err != nil {
		t.Fatalf("CreateProject(A): %v", err)
	}
	projB, err := projStore.CreateProject(t.Context(), &workspace.CreateProjectRequest{
		OwnerID: principal.OwnerID,
		Name:    "Other Project",
		Folders: []workspace.AddProjectFolderInput{
			{Alias: "other", Location: workspace.FolderLocationStation, RootPath: dirOther, IsPrimary: true, OwnerApproved: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateProject(B): %v", err)
	}

	folderIDs := make(map[string]string, len(projA.Folders))
	for _, f := range projA.Folders {
		folderIDs[f.Alias] = f.ID
	}

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	ownerSess := &turn.Session{
		ID:        "main/app/wbcheck01",
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    string(turn.OriginApp),
		ProjectID: projA.ID,
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := sessStore.Create(t.Context(), ownerSess); err != nil {
		t.Fatalf("create owner session: %v", err)
	}
	foreignSess := &turn.Session{
		ID:        "main/app/foreign01",
		OwnerID:   "other-owner",
		AgentID:   "main",
		Origin:    string(turn.OriginApp),
		ProjectID: projA.ID,
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := sessStore.Create(t.Context(), foreignSess); err != nil {
		t.Fatalf("create foreign session: %v", err)
	}

	cpReader.list = []workspace.Checkpoint{
		{ID: "cp_code", SessionID: ownerSess.ID, ProjectID: projA.ID, FolderID: folderIDs["code"], Kind: workspace.CheckpointKindPreTurn, CreatedAt: now},
		{ID: "cp_docs", SessionID: ownerSess.ID, ProjectID: projA.ID, FolderID: folderIDs["docs"], Kind: workspace.CheckpointKindPreTurn, CreatedAt: now},
		{ID: "cp_pending", SessionID: ownerSess.ID, ProjectID: projA.ID, FolderID: folderIDs["pending"], Kind: workspace.CheckpointKindPreTurn, CreatedAt: now},
		{ID: "cp_other_proj", SessionID: ownerSess.ID, ProjectID: projB.ID, FolderID: projB.Folders[0].ID, Kind: workspace.CheckpointKindPreTurn, CreatedAt: now},
		{ID: "cp_foreign", SessionID: foreignSess.ID, ProjectID: projA.ID, FolderID: folderIDs["code"], Kind: workspace.CheckpointKindPreTurn, CreatedAt: now},
	}

	t.Run("all folders checkpoints includes primary and secondary with folder_alias and excludes other projects", func(t *testing.T) {
		status, _, raw := doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/workspace/checkpoints?session_id="+url.QueryEscape(ownerSess.ID)+"&project_id="+url.QueryEscape(projA.ID), tok, nil, nil)
		if status != http.StatusOK {
			t.Fatalf("all folders checkpoints status = %d body=%s", status, raw)
		}
		var resp struct {
			Checkpoints []struct {
				ID          string `json:"id"`
				FolderID    string `json:"folder_id"`
				FolderAlias string `json:"folder_alias"`
			} `json:"checkpoints"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatalf("decode checkpoints: %v", err)
		}
		gotByID := make(map[string]string, len(resp.Checkpoints))
		for _, cp := range resp.Checkpoints {
			gotByID[cp.ID] = cp.FolderAlias
		}
		if gotByID["cp_code"] != "code" || gotByID["cp_docs"] != "docs" {
			t.Fatalf("all folders checkpoints = %+v, want cp_code=code and cp_docs=docs", gotByID)
		}
		if _, leaked := gotByID["cp_other_proj"]; leaked {
			t.Fatalf("other project checkpoint leaked into all-folders response: %+v", gotByID)
		}

		status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/workspace/checkpoints?session_id="+url.QueryEscape(ownerSess.ID)+"&project_id="+url.QueryEscape(projA.ID)+"&folder=docs", tok, nil, nil)
		if status != http.StatusOK {
			t.Fatalf("single folder checkpoints status = %d body=%s", status, raw)
		}
		var singleResp struct {
			Checkpoints []struct {
				ID          string `json:"id"`
				FolderAlias string `json:"folder_alias"`
			} `json:"checkpoints"`
		}
		if err := json.Unmarshal(raw, &singleResp); err != nil {
			t.Fatalf("decode single folder checkpoints: %v", err)
		}
		if len(singleResp.Checkpoints) != 1 || singleResp.Checkpoints[0].ID != "cp_docs" || singleResp.Checkpoints[0].FolderAlias != "docs" {
			t.Fatalf("docs folder checkpoints = %+v, want only cp_docs with alias docs", singleResp.Checkpoints)
		}
	})

	t.Run("checkpoint diff enforces session ownership, query mismatches, and folder approval before Diff", func(t *testing.T) {
		cpReader.diffCalls = 0
		cases := []struct {
			name       string
			query      string
			wantStatus int
		}{
			{name: "foreign owner session forbidden", query: "checkpoint_id=cp_foreign", wantStatus: http.StatusForbidden},
			{name: "missing checkpoint not found", query: "checkpoint_id=cp_missing", wantStatus: http.StatusNotFound},
			{name: "wrong session_id query param", query: "checkpoint_id=cp_code&session_id=main/app/other", wantStatus: http.StatusNotFound},
			{name: "wrong project_id query param", query: "checkpoint_id=cp_code&project_id=" + url.QueryEscape(projB.ID), wantStatus: http.StatusNotFound},
			{name: "wrong folder query param", query: "checkpoint_id=cp_code&folder=docs", wantStatus: http.StatusNotFound},
			{name: "unapproved station folder rejected", query: "checkpoint_id=cp_pending", wantStatus: http.StatusConflict},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				status, _, raw := doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/workspace/diff?"+tc.query, tok, nil, nil)
				if status != tc.wantStatus {
					t.Fatalf("diff(%s) status = %d, want %d (body=%s)", tc.query, status, tc.wantStatus, raw)
				}
			})
		}
		if cpReader.diffCalls != 0 {
			t.Fatalf("Diff was invoked %d times on unauthorized/mismatched lookups, want 0", cpReader.diffCalls)
		}

		status, _, raw := doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/workspace/diff?checkpoint_id=cp_docs&session_id="+url.QueryEscape(ownerSess.ID)+"&project_id="+url.QueryEscape(projA.ID)+"&folder=docs", tok, nil, nil)
		if status != http.StatusOK {
			t.Fatalf("authorized checkpoint diff status = %d body=%s", status, raw)
		}
		if cpReader.diffCalls != 1 {
			t.Fatalf("Diff calls = %d, want 1", cpReader.diffCalls)
		}
	})
}

func TestPatchSessionAndPublishProjectUpdateEnrichProjectMetadata(t *testing.T) {
	t.Parallel()
	manifest := loadGoldenContractManifest(t)

	var projStore *workspace.ProjectStore
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		projStore = opts.Projects
	})
	_, tok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals})

	dirCode := t.TempDir()
	dirDocs := t.TempDir()
	proj, err := projStore.CreateProject(t.Context(), &workspace.CreateProjectRequest{
		OwnerID: principal.OwnerID,
		Name:    "Aura Platform",
		Slug:    "aura-platform",
		Folders: []workspace.AddProjectFolderInput{
			{
				Alias:         "code",
				Location:      workspace.FolderLocationStation,
				RootPath:      dirCode,
				IsPrimary:     true,
				OwnerApproved: true,
			},
			{
				Alias:         "docs",
				Location:      workspace.FolderLocationStation,
				RootPath:      dirDocs,
				ReadOnly:      true,
				OwnerApproved: true,
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	sub := rig.hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	t.Cleanup(sub.Close)
	<-sub.Frames()

	waitSessionUpdated := func(t *testing.T, sid string) map[string]any {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case frame := <-sub.Frames():
				if frame.Stream == turn.HubStreamChat && frame.Type == "session.updated" && frame.SessionID == sid {
					var m map[string]any
					if err := json.Unmarshal(frame.Payload, &m); err != nil {
						t.Fatalf("unmarshal session.updated payload: %v", err)
					}
					return m
				}
			case <-deadline:
				t.Fatalf("timed out waiting for session.updated frame for %s", sid)
			}
		}
	}

	assertBoundMetadata := func(t *testing.T, label string, m map[string]any) {
		t.Helper()
		if got, _ := m["project_id"].(string); got != proj.ID {
			t.Fatalf("%s project_id = %v, want %q", label, m["project_id"], proj.ID)
		}
		if got, _ := m["project_slug"].(string); got != "aura-platform" {
			t.Fatalf("%s project_slug = %v, want %q", label, m["project_slug"], "aura-platform")
		}
		if got, _ := m["project_name"].(string); got != "Aura Platform" {
			t.Fatalf("%s project_name = %v, want %q", label, m["project_name"], "Aura Platform")
		}
		if got, _ := m["project_host_kind"].(string); got != "station" {
			t.Fatalf("%s project_host_kind = %v, want %q", label, m["project_host_kind"], "station")
		}
		if got, _ := m["project_folder_count"].(float64); int(got) != 2 {
			t.Fatalf("%s project_folder_count = %v, want 2", label, m["project_folder_count"])
		}
	}

	assertGeneralMetadataOmitted := func(t *testing.T, label string, m map[string]any) {
		t.Helper()
		if val, exists := m["project_id"]; !exists || val != nil {
			t.Fatalf("%s project_id = %v (exists=%v), want null", label, val, exists)
		}
		for _, k := range []string{"project_slug", "project_name", "project_host_kind", "project_folder_count"} {
			if val, exists := m[k]; exists {
				t.Fatalf("%s unexpectedly included %s=%v when unassigned", label, k, val)
			}
		}
	}

	patchSID := "main/app/cccccccccccccccccccccccccc"
	patchCases := []struct {
		name      string
		body      map[string]any
		wantBound bool
	}{
		{
			name:      "bind session to project enriches http response and ws frame",
			body:      map[string]any{"project_id": proj.ID},
			wantBound: true,
		},
		{
			name:      "security-only patch preserves enriched project metadata",
			body:      map[string]any{"approval_mode": "strict"},
			wantBound: true,
		},
		{
			name:      "reset project_id to null omits project metadata",
			body:      map[string]any{"project_id": nil},
			wantBound: false,
		},
	}

	for _, tc := range patchCases {
		t.Run(tc.name, func(t *testing.T) {
			status, _, raw := doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+url.PathEscape(patchSID), tok, tc.body, nil)
			if status != http.StatusOK {
				t.Fatalf("PATCH status = %d body=%s", status, raw)
			}
			httpPayload := assertResponseFieldsMatchManifest(t, &manifest, http.MethodPatch, "/v1/app/sessions/:session_id", raw)
			wsPayload := waitSessionUpdated(t, patchSID)
			if tc.wantBound {
				assertBoundMetadata(t, "http", httpPayload)
				assertBoundMetadata(t, "ws", wsPayload)
			} else {
				assertGeneralMetadataOmitted(t, "http", httpPayload)
				assertGeneralMetadataOmitted(t, "ws", wsPayload)
			}
		})
	}

	t.Run("turn-driven publishSessionProjectUpdate enriches ws frame", func(t *testing.T) {
		turnSID := "main/app/dddddddddddddddddddddddddd"
		status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions/"+url.PathEscape(turnSID)+"/messages", tok, map[string]any{
			"text":       "check project sync",
			"project_id": proj.ID,
		}, nil)
		if status != http.StatusAccepted {
			t.Fatalf("POST messages status = %d body=%s", status, raw)
		}
		wsPayload := waitSessionUpdated(t, turnSID)
		assertBoundMetadata(t, "turn ws", wsPayload)
	})
}
