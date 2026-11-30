package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const writeFields = "id,name,mimeType,parents,webViewLink"

type createFolderArgs struct {
	Name     string `json:"name"`
	ParentID string `json:"parent_id"`
}

type moveRenameArgs struct {
	FileID      string `json:"file_id"`
	NewName     string `json:"new_name"`
	NewParentID string `json:"new_parent_id"`
}

type writeFileOutput struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	MimeType    string   `json:"mime_type"`
	Parents     []string `json:"parents,omitempty"`
	WebViewLink string   `json:"web_view_link,omitempty"`
}

func (s *Service) createFolder(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args createFolderArgs
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	if err := validateItemName(args.Name); err != nil {
		return nil, err
	}
	if args.ParentID != "" {
		if err := validateDriveID(args.ParentID, true); err != nil {
			return nil, err
		}
	}

	body := map[string]any{
		"name":     args.Name,
		"mimeType": folderMIME,
	}
	if args.ParentID != "" {
		body["parents"] = []string{args.ParentID}
	}
	query := url.Values{}
	query.Set("fields", writeFields)

	var apiResp driveFileAPI
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodPost,
		URL:    apiBase + "/files?" + query.Encode(),
		Body:   body,
	}, &apiResp); err != nil {
		return nil, err
	}
	name, _ := googleapi.TruncateRunes(googleapi.SanitizeText(apiResp.Name), maxDisplayNameRunes)
	return googleapi.MarshalOutput(writeFileOutput{
		ID:          googleapi.SanitizeText(apiResp.ID),
		Name:        name,
		MimeType:    googleapi.SanitizeText(apiResp.MimeType),
		Parents:     sanitizeParents(apiResp.Parents),
		WebViewLink: googleapi.SanitizeText(apiResp.WebViewLink),
	})
}

func (s *Service) moveRename(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args moveRenameArgs
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	if err := validateDriveID(args.FileID, false); err != nil {
		return nil, err
	}
	if args.NewName == "" && args.NewParentID == "" {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if args.NewName != "" {
		if err := validateItemName(args.NewName); err != nil {
			return nil, err
		}
	}
	if args.NewParentID != "" {
		if err := validateDriveID(args.NewParentID, true); err != nil {
			return nil, err
		}
		if args.NewParentID == args.FileID {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
	}

	preflightQuery := url.Values{}
	preflightQuery.Set("fields", "id,parents,trashed")
	var current driveFileAPI
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    apiBase + "/files/" + url.PathEscape(args.FileID) + "?" + preflightQuery.Encode(),
	}, &current); err != nil {
		return nil, err
	}
	if current.Trashed {
		return nil, googleapi.Fail(googleapi.CodeNotFound)
	}
	if args.NewName == "" && args.NewParentID != "" && len(current.Parents) == 1 && current.Parents[0] == args.NewParentID {
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}

	patchQuery := url.Values{}
	patchQuery.Set("fields", writeFields)
	if args.NewParentID != "" {
		if !slices.Contains(current.Parents, args.NewParentID) {
			patchQuery.Set("addParents", args.NewParentID)
		}
		var remove []string
		for _, p := range current.Parents {
			if p != "" && p != args.NewParentID {
				remove = append(remove, p)
			}
		}
		if len(remove) > 0 {
			patchQuery.Set("removeParents", strings.Join(remove, ","))
		}
	}

	body := map[string]any{}
	if args.NewName != "" {
		body["name"] = args.NewName
	}

	var apiResp driveFileAPI
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodPatch,
		URL:    apiBase + "/files/" + url.PathEscape(args.FileID) + "?" + patchQuery.Encode(),
		Body:   body,
	}, &apiResp); err != nil {
		return nil, err
	}
	name, _ := googleapi.TruncateRunes(googleapi.SanitizeText(apiResp.Name), maxDisplayNameRunes)
	return googleapi.MarshalOutput(writeFileOutput{
		ID:          googleapi.SanitizeText(apiResp.ID),
		Name:        name,
		MimeType:    googleapi.SanitizeText(apiResp.MimeType),
		Parents:     sanitizeParents(apiResp.Parents),
		WebViewLink: googleapi.SanitizeText(apiResp.WebViewLink),
	})
}
