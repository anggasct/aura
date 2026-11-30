package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
	"github.com/anggasct/aura/plugins/internal/googleapi"
)

const (
	folderMIME       = "application/vnd.google-apps.folder"
	googleDocMIME    = "application/vnd.google-apps.document"
	googleSheetMIME  = "application/vnd.google-apps.spreadsheet"
	googleSlidesMIME = "application/vnd.google-apps.presentation"

	maxDriveIDLen       = 128
	maxFilterRunes      = 200
	maxNameRunes        = 255
	maxDisplayNameRunes = 256
	maxOwnerFieldRunes  = 256
	maxWebViewLinkRunes = 512
	maxPageTokenRunes   = 512
	maxDescriptionRunes = 2048
	maxOwners           = 10
	defaultPageSize     = 20
	maxPageSize         = 50
	defaultReadBytes    = 32768
	maxReadBytes        = 65536
	maxSourceFileBytes  = 1048576

	searchFilesFields   = "nextPageToken,files(id,name,mimeType,size,modifiedTime,parents,webViewLink,trashed)"
	metadataFields      = "id,name,mimeType,size,createdTime,modifiedTime,parents,webViewLink,description,trashed,owners(displayName,emailAddress),capabilities(canEdit,canDownload)"
	readPreflightFields = "id,name,mimeType,size,trashed"
)

var mimeTypePattern = regexp.MustCompile(`^[a-z0-9.+/-]{3,128}$`)

var allowedOrderBy = map[string]bool{
	"modifiedTime desc": true,
	"modifiedTime":      true,
	"name":              true,
	"name desc":         true,
	"recency desc":      true,
}

var directTextMIMEs = map[string]bool{
	"text/plain":                true,
	"text/markdown":             true,
	"text/x-markdown":           true,
	"text/csv":                  true,
	"text/tab-separated-values": true,
	"application/json":          true,
	"application/x-yaml":        true,
	"text/yaml":                 true,
	"application/xml":           true,
	"text/xml":                  true,
}

type searchFilesArgs struct {
	NameContains  string `json:"name_contains"`
	FullText      string `json:"full_text"`
	ParentID      string `json:"parent_id"`
	MimeType      string `json:"mime_type"`
	ModifiedAfter string `json:"modified_after"`
	OrderBy       string `json:"order_by"`
	PageSize      *int   `json:"page_size"`
	PageToken     string `json:"page_token"`
}

type getFileMetadataArgs struct {
	FileID string `json:"file_id"`
}

type readTextFileArgs struct {
	FileID       string `json:"file_id"`
	ExportFormat string `json:"export_format"`
	MaxBytes     *int   `json:"max_bytes"`
}

type driveOwnerAPI struct {
	DisplayName  string `json:"displayName"`
	EmailAddress string `json:"emailAddress"`
}

type driveCapabilitiesAPI struct {
	CanEdit     bool `json:"canEdit"`
	CanDownload bool `json:"canDownload"`
}

type driveFileAPI struct {
	ID           string                `json:"id"`
	Name         string                `json:"name"`
	MimeType     string                `json:"mimeType"`
	Size         string                `json:"size"`
	CreatedTime  string                `json:"createdTime"`
	ModifiedTime string                `json:"modifiedTime"`
	Parents      []string              `json:"parents"`
	WebViewLink  string                `json:"webViewLink"`
	Description  string                `json:"description"`
	Trashed      bool                  `json:"trashed"`
	Owners       []driveOwnerAPI       `json:"owners"`
	Capabilities *driveCapabilitiesAPI `json:"capabilities"`
}

type searchFilesAPIResponse struct {
	Files         []driveFileAPI `json:"files"`
	NextPageToken string         `json:"nextPageToken"`
}

type searchFileOutput struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	MimeType       string   `json:"mime_type"`
	IsFolder       bool     `json:"is_folder"`
	SizeBytes      *int64   `json:"size_bytes,omitempty"`
	ModifiedTime   string   `json:"modified_time,omitempty"`
	Parents        []string `json:"parents,omitempty"`
	WebViewLink    string   `json:"web_view_link,omitempty"`
	ReadableAsText bool     `json:"readable_as_text"`
}

type searchFilesOutput struct {
	Files         []searchFileOutput `json:"files"`
	NextPageToken string             `json:"next_page_token,omitempty"`
}

type fileOwnerOutput struct {
	DisplayName string `json:"display_name,omitempty"`
	Email       string `json:"email,omitempty"`
}

type fileMetadataOutput struct {
	ID                   string            `json:"id"`
	Name                 string            `json:"name"`
	MimeType             string            `json:"mime_type"`
	IsFolder             bool              `json:"is_folder"`
	SizeBytes            *int64            `json:"size_bytes,omitempty"`
	CreatedTime          string            `json:"created_time,omitempty"`
	ModifiedTime         string            `json:"modified_time,omitempty"`
	Parents              []string          `json:"parents,omitempty"`
	WebViewLink          string            `json:"web_view_link,omitempty"`
	Description          string            `json:"description,omitempty"`
	DescriptionTruncated bool              `json:"description_truncated,omitempty"`
	Trashed              bool              `json:"trashed"`
	Owners               []fileOwnerOutput `json:"owners,omitempty"`
	CanEdit              bool              `json:"can_edit"`
	CanDownload          bool              `json:"can_download"`
	ReadableAsText       bool              `json:"readable_as_text"`
}

type readTextFileOutput struct {
	FileID          string `json:"file_id"`
	Name            string `json:"name"`
	MimeType        string `json:"mime_type"`
	ContentMimeType string `json:"content_mime_type"`
	Content         string `json:"content"`
	BytesReturned   int    `json:"bytes_returned"`
	Truncated       bool   `json:"truncated"`
}

func validateDriveID(id string, allowRoot bool) error {
	if allowRoot && id == "root" {
		return nil
	}
	return googleapi.ValidateResourceID(id, maxDriveIDLen)
}

func validateItemName(name string) error {
	if name == "" || strings.TrimSpace(name) == "" {
		return googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		return googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if googleapi.HasControlChars(name, false) {
		return googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	return nil
}

func escapeDriveLiteral(s string) string {
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(escaped, `'`, `\'`)
}

func parseDriveSize(raw string) (size int64, ok bool, err error) {
	if raw == "" {
		return 0, false, nil
	}
	parsed, parseErr := strconv.ParseInt(raw, 10, 64)
	if parseErr != nil || parsed < 0 {
		return 0, false, googleapi.Fail(googleapi.CodeInvalidUpstreamResponse)
	}
	return parsed, true, nil
}

func optionalInt64(v int64, ok bool) *int64 {
	if !ok {
		return nil
	}
	return &v
}

func baseMediaType(raw string) string {
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(raw))
	}
	return strings.ToLower(mediaType)
}

func isSensitiveFilename(name string) bool {
	cleaned := strings.ReplaceAll(strings.TrimSpace(googleapi.SanitizeText(name)), `\`, `/`)
	base := strings.ToLower(path.Base(cleaned))
	if base == "" || base == "." || base == "/" {
		return false
	}
	switch base {
	case ".env", "id_rsa", "id_ed25519", "id_ecdsa", ".netrc",
		"credentials.json", "oauth2.json", "token.json", "secrets.json":
		return true
	}
	if strings.HasPrefix(base, ".env.") {
		return true
	}
	for _, ext := range []string{".pem", ".key", ".p12", ".pfx", ".jks"} {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	if strings.HasSuffix(base, ".json") && (strings.HasPrefix(base, "service-account") || strings.Contains(base, "secret")) {
		return true
	}
	return false
}

func isReadableAsText(mimeType, name string) bool {
	if isSensitiveFilename(name) {
		return false
	}
	base := baseMediaType(mimeType)
	switch base {
	case googleDocMIME, googleSheetMIME, googleSlidesMIME:
		return true
	default:
		return directTextMIMEs[base]
	}
}

func isBinaryResponseContentType(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	base := baseMediaType(raw)
	switch base {
	case "application/octet-stream", "application/pdf", "application/zip":
		return true
	}
	return strings.HasPrefix(base, "image/") ||
		strings.HasPrefix(base, "audio/") ||
		strings.HasPrefix(base, "video/")
}

func headerValue(headers map[string]string, name string) string {
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

func sanitizeBounded(s string, maxRunes int) string {
	out, _ := googleapi.TruncateRunes(googleapi.SanitizeText(s), maxRunes)
	return out
}

func sanitizeParents(parents []string) []string {
	if len(parents) == 0 {
		return nil
	}
	out := make([]string, 0, len(parents))
	for _, p := range parents {
		out = append(out, sanitizeBounded(p, maxDriveIDLen))
	}
	return out
}

func (s *Service) searchFiles(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args searchFilesArgs
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	pageSize := defaultPageSize
	if args.PageSize != nil {
		if *args.PageSize < 1 || *args.PageSize > maxPageSize {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		pageSize = *args.PageSize
	}
	orderBy := "modifiedTime desc"
	if args.OrderBy != "" {
		if !allowedOrderBy[args.OrderBy] {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		orderBy = args.OrderBy
	}
	if err := googleapi.ValidatePageToken(args.PageToken); err != nil {
		return nil, err
	}

	clauses := []string{"trashed = false"}
	if args.NameContains != "" {
		if utf8.RuneCountInString(args.NameContains) > maxFilterRunes || googleapi.HasControlChars(args.NameContains, false) {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		clauses = append(clauses, "name contains '"+escapeDriveLiteral(args.NameContains)+"'")
	}
	if args.FullText != "" {
		if utf8.RuneCountInString(args.FullText) > maxFilterRunes || googleapi.HasControlChars(args.FullText, false) {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		clauses = append(clauses, "fullText contains '"+escapeDriveLiteral(args.FullText)+"'")
	}
	if args.ParentID != "" {
		if err := validateDriveID(args.ParentID, true); err != nil {
			return nil, err
		}
		clauses = append(clauses, "'"+args.ParentID+"' in parents")
	}
	if args.MimeType != "" {
		if !mimeTypePattern.MatchString(args.MimeType) {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		clauses = append(clauses, "mimeType = '"+args.MimeType+"'")
	}
	if args.ModifiedAfter != "" {
		ts, err := googleapi.ValidateRFC3339(args.ModifiedAfter)
		if err != nil {
			return nil, err
		}
		clauses = append(clauses, "modifiedTime > '"+ts.UTC().Format(time.RFC3339)+"'")
	}

	query := url.Values{}
	query.Set("q", strings.Join(clauses, " and "))
	query.Set("pageSize", strconv.Itoa(pageSize))
	query.Set("orderBy", orderBy)
	query.Set("spaces", "drive")
	query.Set("supportsAllDrives", "false")
	query.Set("includeItemsFromAllDrives", "false")
	query.Set("fields", searchFilesFields)
	if args.PageToken != "" {
		query.Set("pageToken", args.PageToken)
	}

	var apiResp searchFilesAPIResponse
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    apiBase + "/files?" + query.Encode(),
	}, &apiResp); err != nil {
		return nil, err
	}

	files := make([]searchFileOutput, 0, len(apiResp.Files))
	for i := range apiResp.Files {
		item := &apiResp.Files[i]
		sizeVal, hasSize, err := parseDriveSize(item.Size)
		if err != nil {
			return nil, err
		}
		files = append(files, searchFileOutput{
			ID:             sanitizeBounded(item.ID, maxDriveIDLen),
			Name:           sanitizeBounded(item.Name, maxDisplayNameRunes),
			MimeType:       googleapi.SanitizeText(item.MimeType),
			IsFolder:       baseMediaType(item.MimeType) == folderMIME,
			SizeBytes:      optionalInt64(sizeVal, hasSize),
			ModifiedTime:   googleapi.SanitizeText(item.ModifiedTime),
			Parents:        sanitizeParents(item.Parents),
			WebViewLink:    sanitizeBounded(item.WebViewLink, maxWebViewLinkRunes),
			ReadableAsText: isReadableAsText(item.MimeType, item.Name),
		})
	}
	return googleapi.MarshalOutput(searchFilesOutput{
		Files:         files,
		NextPageToken: sanitizeBounded(apiResp.NextPageToken, maxPageTokenRunes),
	})
}

func (s *Service) getFileMetadata(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args getFileMetadataArgs
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	if err := validateDriveID(args.FileID, false); err != nil {
		return nil, err
	}
	query := url.Values{}
	query.Set("fields", metadataFields)

	var apiResp driveFileAPI
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    apiBase + "/files/" + url.PathEscape(args.FileID) + "?" + query.Encode(),
	}, &apiResp); err != nil {
		return nil, err
	}
	sizeVal, hasSize, err := parseDriveSize(apiResp.Size)
	if err != nil {
		return nil, err
	}
	desc, descTruncated := googleapi.TruncateRunes(googleapi.SanitizeText(apiResp.Description), maxDescriptionRunes)
	ownersCap := min(len(apiResp.Owners), maxOwners)
	var owners []fileOwnerOutput
	if ownersCap > 0 {
		owners = make([]fileOwnerOutput, 0, ownersCap)
		for i := range ownersCap {
			o := apiResp.Owners[i]
			owners = append(owners, fileOwnerOutput{
				DisplayName: sanitizeBounded(o.DisplayName, maxOwnerFieldRunes),
				Email:       sanitizeBounded(o.EmailAddress, maxOwnerFieldRunes),
			})
		}
	}
	var canEdit, canDownload bool
	if apiResp.Capabilities != nil {
		canEdit = apiResp.Capabilities.CanEdit
		canDownload = apiResp.Capabilities.CanDownload
	}
	return googleapi.MarshalOutput(fileMetadataOutput{
		ID:                   sanitizeBounded(apiResp.ID, maxDriveIDLen),
		Name:                 sanitizeBounded(apiResp.Name, maxDisplayNameRunes),
		MimeType:             googleapi.SanitizeText(apiResp.MimeType),
		IsFolder:             baseMediaType(apiResp.MimeType) == folderMIME,
		SizeBytes:            optionalInt64(sizeVal, hasSize),
		CreatedTime:          googleapi.SanitizeText(apiResp.CreatedTime),
		ModifiedTime:         googleapi.SanitizeText(apiResp.ModifiedTime),
		Parents:              sanitizeParents(apiResp.Parents),
		WebViewLink:          sanitizeBounded(apiResp.WebViewLink, maxWebViewLinkRunes),
		Description:          desc,
		DescriptionTruncated: descTruncated,
		Trashed:              apiResp.Trashed,
		Owners:               owners,
		CanEdit:              canEdit,
		CanDownload:          canDownload,
		ReadableAsText:       isReadableAsText(apiResp.MimeType, apiResp.Name),
	})
}

func resolveExportMIME(fileMIME, exportFormat string) (exportMIME string, isNative bool, err error) {
	switch fileMIME {
	case googleDocMIME:
		switch exportFormat {
		case "", "markdown":
			return "text/markdown", true, nil
		case "plain":
			return "text/plain", true, nil
		default:
			return "", false, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
	case googleSheetMIME:
		switch exportFormat {
		case "", "csv":
			return "text/csv", true, nil
		default:
			return "", false, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
	case googleSlidesMIME:
		switch exportFormat {
		case "", "plain":
			return "text/plain", true, nil
		default:
			return "", false, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
	default:
		return "", false, nil
	}
}

func (s *Service) readTextFile(ctx context.Context, call *wire.Call, do wire.Do) (json.RawMessage, error) {
	var args readTextFileArgs
	if err := googleapi.DecodeArguments(call.Arguments, &args); err != nil {
		return nil, err
	}
	if err := validateDriveID(args.FileID, false); err != nil {
		return nil, err
	}
	switch args.ExportFormat {
	case "", "markdown", "plain", "csv":
	default:
		return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
	}
	maxBytes := defaultReadBytes
	if args.MaxBytes != nil {
		if *args.MaxBytes < 1 || *args.MaxBytes > maxReadBytes {
			return nil, googleapi.Fail(googleapi.CodeInvalidArguments)
		}
		maxBytes = *args.MaxBytes
	}

	metaQuery := url.Values{}
	metaQuery.Set("fields", readPreflightFields)
	var meta driveFileAPI
	if _, err := googleapi.DoJSON(ctx, do, &googleapi.JSONRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    apiBase + "/files/" + url.PathEscape(args.FileID) + "?" + metaQuery.Encode(),
	}, &meta); err != nil {
		return nil, err
	}
	if meta.Trashed {
		return nil, googleapi.Fail(googleapi.CodeNotFound)
	}
	sizeVal, hasSize, err := parseDriveSize(meta.Size)
	if err != nil {
		return nil, err
	}
	if isSensitiveFilename(meta.Name) {
		return nil, googleapi.Fail(googleapi.CodeSensitiveFileBlocked)
	}

	fileMIME := baseMediaType(meta.MimeType)
	exportMIME, isNative, err := resolveExportMIME(fileMIME, args.ExportFormat)
	if err != nil {
		return nil, err
	}

	var downloadURL string
	var contentMIME string
	if isNative {
		q := url.Values{}
		q.Set("mimeType", exportMIME)
		downloadURL = apiBase + "/files/" + url.PathEscape(args.FileID) + "/export?" + q.Encode()
		contentMIME = exportMIME
	} else {
		if !directTextMIMEs[fileMIME] {
			return nil, googleapi.Fail(googleapi.CodeUnsupportedMediaType)
		}
		if hasSize && sizeVal > maxSourceFileBytes {
			return nil, googleapi.Fail(googleapi.CodeFileTooLarge)
		}
		downloadURL = apiBase + "/files/" + url.PathEscape(args.FileID) + "?alt=media"
		contentMIME = fileMIME
	}

	resp, err := googleapi.DoRaw(ctx, do, &googleapi.RawRequest{
		Call:   call,
		Method: http.MethodGet,
		URL:    downloadURL,
	})
	if err != nil {
		if resp != nil && resp.Failure == "response_too_large" {
			return nil, googleapi.Fail(googleapi.CodeFileTooLarge)
		}
		return nil, err
	}

	respContentType := headerValue(resp.Headers, "Content-Type")
	if isBinaryResponseContentType(respContentType) {
		return nil, googleapi.Fail(googleapi.CodeUnsupportedMediaType)
	}
	if bytes.IndexByte(resp.Body, 0) >= 0 || !utf8.Valid(resp.Body) {
		return nil, googleapi.Fail(googleapi.CodeUnsupportedMediaType)
	}

	sanitized := googleapi.SanitizeText(string(resp.Body))
	content, truncated := googleapi.TruncateBytesUTF8([]byte(sanitized), maxBytes)
	return googleapi.MarshalOutput(readTextFileOutput{
		FileID:          sanitizeBounded(meta.ID, maxDriveIDLen),
		Name:            sanitizeBounded(meta.Name, maxDisplayNameRunes),
		MimeType:        googleapi.SanitizeText(meta.MimeType),
		ContentMimeType: contentMIME,
		Content:         content,
		BytesReturned:   len(content),
		Truncated:       truncated,
	})
}
