package connector

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
)

type ghUser struct {
	Login string `json:"login"`
}

type ghLabel struct {
	Name string `json:"name"`
}

type ghBranchRef struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
}

type ghPullRequest struct {
	Number         int         `json:"number"`
	Title          string      `json:"title"`
	State          string      `json:"state"`
	Draft          bool        `json:"draft"`
	Merged         bool        `json:"merged"`
	Mergeable      *bool       `json:"mergeable"`
	MergeableState string      `json:"mergeable_state"`
	User           *ghUser     `json:"user"`
	Head           ghBranchRef `json:"head"`
	Base           ghBranchRef `json:"base"`
	Labels         []ghLabel   `json:"labels"`
	Body           string      `json:"body"`
	Additions      int         `json:"additions"`
	Deletions      int         `json:"deletions"`
	ChangedFiles   int         `json:"changed_files"`
	Commits        int         `json:"commits"`
	HTMLURL        string      `json:"html_url"`
	CreatedAt      string      `json:"created_at"`
	UpdatedAt      string      `json:"updated_at"`
}

type listPRsArgs struct {
	Repo      string `json:"repo"`
	State     string `json:"state"`
	Head      string `json:"head"`
	Base      string `json:"base"`
	Sort      string `json:"sort"`
	Direction string `json:"direction"`
	PerPage   *int   `json:"per_page"`
	Page      *int   `json:"page"`
}

type prSummary struct {
	Number    int    `json:"number"`
	Title     string `json:"title"`
	State     string `json:"state"`
	Draft     bool   `json:"draft"`
	Author    string `json:"author"`
	HeadRef   string `json:"head_ref"`
	HeadSHA   string `json:"head_sha"`
	BaseRef   string `json:"base_ref"`
	URL       string `json:"url"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type listPRsOutput struct {
	PullRequests []prSummary `json:"pull_requests"`
	Count        int         `json:"count"`
	Page         int         `json:"page"`
	PerPage      int         `json:"per_page"`
	HasMore      bool        `json:"has_more"`
}

func optInt(ptr *int, def, ceiling int) (int, error) {
	if ptr == nil {
		return def, nil
	}
	if *ptr < 1 || *ptr > ceiling {
		return 0, fail(CodeInvalidArgument)
	}
	return *ptr, nil
}

func userLogin(u *ghUser) string {
	if u == nil {
		return ""
	}
	return boundString(u.Login, maxMetadataBytes)
}

func labelNames(labels []ghLabel) []string {
	limit := min(len(labels), maxLabelsPerItem)
	out := make([]string, 0, limit)
	for i := range limit {
		out = append(out, boundString(labels[i].Name, maxMetadataBytes))
	}
	return out
}

func listPRs(ctx context.Context, api *client, raw json.RawMessage) (json.RawMessage, error) {
	var args listPRsArgs
	if err := decodeArguments(raw, &args, "repo", "state", "head", "base", "sort", "direction", "per_page", "page"); err != nil {
		return nil, err
	}
	repo, err := parseRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	state := args.State
	if state == "" {
		state = "open"
	}
	if err := validateEnum(state, "open", "closed", "all"); err != nil {
		return nil, err
	}
	if args.Head != "" {
		if err := validateHead(args.Head); err != nil {
			return nil, err
		}
	}
	if args.Base != "" {
		if err := validateBranch(args.Base); err != nil {
			return nil, err
		}
	}
	sortBy := args.Sort
	if sortBy == "" {
		sortBy = "updated"
	}
	if err := validateEnum(sortBy, "created", "updated", "popularity", "long-running"); err != nil {
		return nil, err
	}
	direction := args.Direction
	if direction == "" {
		direction = "desc"
	}
	if err := validateEnum(direction, "asc", "desc"); err != nil {
		return nil, err
	}
	perPage, err := optInt(args.PerPage, defaultPRPerPage, maxPRPerPage)
	if err != nil {
		return nil, err
	}
	page, err := optInt(args.Page, 1, maxPage)
	if err != nil {
		return nil, err
	}
	query := url.Values{
		"state":     {state},
		"sort":      {sortBy},
		"direction": {direction},
		"per_page":  {strconv.Itoa(perPage)},
		"page":      {strconv.Itoa(page)},
	}
	if args.Head != "" {
		query.Set("head", args.Head)
	}
	if args.Base != "" {
		query.Set("base", args.Base)
	}
	body, err := api.get(ctx, &getRequest{path: repo.path() + "/pulls", query: query})
	if err != nil {
		return nil, err
	}
	var items []ghPullRequest
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, fail(CodeResponseInvalid)
	}
	summaries := make([]prSummary, 0, len(items))
	for i := range items {
		pr := &items[i]
		summaries = append(summaries, prSummary{
			Number:    pr.Number,
			Title:     boundString(pr.Title, maxTitleBytes),
			State:     boundString(pr.State, maxMetadataBytes),
			Draft:     pr.Draft,
			Author:    userLogin(pr.User),
			HeadRef:   boundString(pr.Head.Ref, maxMetadataBytes),
			HeadSHA:   boundString(pr.Head.SHA, maxMetadataBytes),
			BaseRef:   boundString(pr.Base.Ref, maxMetadataBytes),
			URL:       boundString(pr.HTMLURL, maxURLBytes),
			CreatedAt: boundString(pr.CreatedAt, maxMetadataBytes),
			UpdatedAt: boundString(pr.UpdatedAt, maxMetadataBytes),
		})
	}
	return marshalOutput(listPRsOutput{
		PullRequests: summaries,
		Count:        len(summaries),
		Page:         page,
		PerPage:      perPage,
		HasMore:      len(items) == perPage,
	})
}

type repoNumberArgs struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
}

type getPROutput struct {
	Number         int      `json:"number"`
	Title          string   `json:"title"`
	State          string   `json:"state"`
	Draft          bool     `json:"draft"`
	Merged         bool     `json:"merged"`
	Mergeable      *bool    `json:"mergeable"`
	MergeableState string   `json:"mergeable_state"`
	Author         string   `json:"author"`
	HeadRef        string   `json:"head_ref"`
	HeadSHA        string   `json:"head_sha"`
	BaseRef        string   `json:"base_ref"`
	BaseSHA        string   `json:"base_sha"`
	Labels         []string `json:"labels"`
	Body           string   `json:"body"`
	BodyTruncated  bool     `json:"body_truncated"`
	Additions      int      `json:"additions"`
	Deletions      int      `json:"deletions"`
	ChangedFiles   int      `json:"changed_files"`
	Commits        int      `json:"commits"`
	URL            string   `json:"url"`
	CreatedAt      string   `json:"created_at"`
	UpdatedAt      string   `json:"updated_at"`
}

func getPR(ctx context.Context, api *client, raw json.RawMessage) (json.RawMessage, error) {
	var args repoNumberArgs
	if err := decodeArguments(raw, &args, "repo", "number"); err != nil {
		return nil, err
	}
	repo, err := parseRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	if err := validateNumber(args.Number); err != nil {
		return nil, err
	}
	body, err := api.get(ctx, &getRequest{path: repo.path() + "/pulls/" + strconv.Itoa(args.Number)})
	if err != nil {
		return nil, err
	}
	var pr ghPullRequest
	if err := json.Unmarshal(body, &pr); err != nil {
		return nil, fail(CodeResponseInvalid)
	}
	prBody, truncated := truncateUTF8(pr.Body, maxBodyBytes)
	return marshalOutput(getPROutput{
		Number:         pr.Number,
		Title:          boundString(pr.Title, maxTitleBytes),
		State:          boundString(pr.State, maxMetadataBytes),
		Draft:          pr.Draft,
		Merged:         pr.Merged,
		Mergeable:      pr.Mergeable,
		MergeableState: boundString(pr.MergeableState, maxMetadataBytes),
		Author:         userLogin(pr.User),
		HeadRef:        boundString(pr.Head.Ref, maxMetadataBytes),
		HeadSHA:        boundString(pr.Head.SHA, maxMetadataBytes),
		BaseRef:        boundString(pr.Base.Ref, maxMetadataBytes),
		BaseSHA:        boundString(pr.Base.SHA, maxMetadataBytes),
		Labels:         labelNames(pr.Labels),
		Body:           prBody,
		BodyTruncated:  truncated,
		Additions:      pr.Additions,
		Deletions:      pr.Deletions,
		ChangedFiles:   pr.ChangedFiles,
		Commits:        pr.Commits,
		URL:            boundString(pr.HTMLURL, maxURLBytes),
		CreatedAt:      boundString(pr.CreatedAt, maxMetadataBytes),
		UpdatedAt:      boundString(pr.UpdatedAt, maxMetadataBytes),
	})
}

type getPRDiffArgs struct {
	Repo     string `json:"repo"`
	Number   int    `json:"number"`
	MaxBytes *int   `json:"max_bytes"`
}

type getPRDiffOutput struct {
	Repo       string `json:"repo"`
	Number     int    `json:"number"`
	Diff       string `json:"diff"`
	Truncated  bool   `json:"truncated"`
	TotalBytes int    `json:"total_bytes"`
}

func getPRDiff(ctx context.Context, api *client, raw json.RawMessage) (json.RawMessage, error) {
	var args getPRDiffArgs
	if err := decodeArguments(raw, &args, "repo", "number", "max_bytes"); err != nil {
		return nil, err
	}
	repo, err := parseRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	if err := validateNumber(args.Number); err != nil {
		return nil, err
	}
	limit := defaultDiffBytes
	if args.MaxBytes != nil {
		if *args.MaxBytes < minDiffBytes || *args.MaxBytes > maxDiffBytes {
			return nil, fail(CodeInvalidArgument)
		}
		limit = *args.MaxBytes
	}
	body, err := api.get(ctx, &getRequest{
		path:         repo.path() + "/pulls/" + strconv.Itoa(args.Number),
		accept:       acceptDiff,
		tooLargeCode: CodeDiffTooLarge,
	})
	if err != nil {
		return nil, err
	}
	diff, truncated := truncateUTF8(string(body), limit)
	return marshalOutput(getPRDiffOutput{
		Repo:       repo.full(),
		Number:     args.Number,
		Diff:       diff,
		Truncated:  truncated,
		TotalBytes: len(body),
	})
}

type listPRFilesArgs struct {
	Repo         string `json:"repo"`
	Number       int    `json:"number"`
	PerPage      *int   `json:"per_page"`
	Page         *int   `json:"page"`
	IncludePatch *bool  `json:"include_patch"`
}

type ghPRFile struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename"`
	Status           string `json:"status"`
	Additions        int    `json:"additions"`
	Deletions        int    `json:"deletions"`
	Changes          int    `json:"changes"`
	Patch            string `json:"patch"`
}

type prFileEntry struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename"`
	Status           string `json:"status"`
	Additions        int    `json:"additions"`
	Deletions        int    `json:"deletions"`
	Changes          int    `json:"changes"`
	Patch            string `json:"patch"`
	PatchTruncated   bool   `json:"patch_truncated"`
}

type listPRFilesOutput struct {
	Files   []prFileEntry `json:"files"`
	Count   int           `json:"count"`
	Page    int           `json:"page"`
	PerPage int           `json:"per_page"`
	HasMore bool          `json:"has_more"`
}

func listPRFiles(ctx context.Context, api *client, raw json.RawMessage) (json.RawMessage, error) {
	var args listPRFilesArgs
	if err := decodeArguments(raw, &args, "repo", "number", "per_page", "page", "include_patch"); err != nil {
		return nil, err
	}
	repo, err := parseRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	if err := validateNumber(args.Number); err != nil {
		return nil, err
	}
	perPage, err := optInt(args.PerPage, defaultFilesPerPage, maxFilesPerPage)
	if err != nil {
		return nil, err
	}
	page, err := optInt(args.Page, 1, maxPage)
	if err != nil {
		return nil, err
	}
	includePatch := true
	if args.IncludePatch != nil {
		includePatch = *args.IncludePatch
	}
	query := url.Values{
		"per_page": {strconv.Itoa(perPage)},
		"page":     {strconv.Itoa(page)},
	}
	body, err := api.get(ctx, &getRequest{
		path:  repo.path() + "/pulls/" + strconv.Itoa(args.Number) + "/files",
		query: query,
	})
	if err != nil {
		return nil, err
	}
	var rawFiles []ghPRFile
	if err := json.Unmarshal(body, &rawFiles); err != nil {
		return nil, fail(CodeResponseInvalid)
	}
	files := make([]prFileEntry, 0, len(rawFiles))
	for i := range rawFiles {
		f := &rawFiles[i]
		var patch string
		var patchTruncated bool
		if includePatch {
			patch, patchTruncated = truncateUTF8(f.Patch, maxPatchBytes)
		}
		files = append(files, prFileEntry{
			Filename:         boundString(f.Filename, maxURLBytes),
			PreviousFilename: boundString(f.PreviousFilename, maxURLBytes),
			Status:           boundString(f.Status, maxMetadataBytes),
			Additions:        f.Additions,
			Deletions:        f.Deletions,
			Changes:          f.Changes,
			Patch:            patch,
			PatchTruncated:   patchTruncated,
		})
	}
	return marshalOutput(listPRFilesOutput{
		Files:   files,
		Count:   len(files),
		Page:    page,
		PerPage: perPage,
		HasMore: len(rawFiles) == perPage,
	})
}

type listPRReviewsArgs struct {
	Repo    string `json:"repo"`
	Number  int    `json:"number"`
	PerPage *int   `json:"per_page"`
	Page    *int   `json:"page"`
}

type ghPRReview struct {
	ID          int64   `json:"id"`
	User        *ghUser `json:"user"`
	State       string  `json:"state"`
	CommitID    string  `json:"commit_id"`
	Body        string  `json:"body"`
	SubmittedAt string  `json:"submitted_at"`
	HTMLURL     string  `json:"html_url"`
}

type prReviewEntry struct {
	ID            int64  `json:"id"`
	Author        string `json:"author"`
	State         string `json:"state"`
	CommitID      string `json:"commit_id"`
	Body          string `json:"body"`
	BodyTruncated bool   `json:"body_truncated"`
	SubmittedAt   string `json:"submitted_at"`
	URL           string `json:"url"`
}

type listPRReviewsOutput struct {
	Reviews []prReviewEntry `json:"reviews"`
	Count   int             `json:"count"`
	Page    int             `json:"page"`
	PerPage int             `json:"per_page"`
	HasMore bool            `json:"has_more"`
}

func listPRReviews(ctx context.Context, api *client, raw json.RawMessage) (json.RawMessage, error) {
	var args listPRReviewsArgs
	if err := decodeArguments(raw, &args, "repo", "number", "per_page", "page"); err != nil {
		return nil, err
	}
	repo, err := parseRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	if err := validateNumber(args.Number); err != nil {
		return nil, err
	}
	perPage, err := optInt(args.PerPage, defaultReviewsPerPage, maxReviewsPerPage)
	if err != nil {
		return nil, err
	}
	page, err := optInt(args.Page, 1, maxPage)
	if err != nil {
		return nil, err
	}
	query := url.Values{
		"per_page": {strconv.Itoa(perPage)},
		"page":     {strconv.Itoa(page)},
	}
	body, err := api.get(ctx, &getRequest{
		path:  repo.path() + "/pulls/" + strconv.Itoa(args.Number) + "/reviews",
		query: query,
	})
	if err != nil {
		return nil, err
	}
	var rawReviews []ghPRReview
	if err := json.Unmarshal(body, &rawReviews); err != nil {
		return nil, fail(CodeResponseInvalid)
	}
	reviews := make([]prReviewEntry, 0, len(rawReviews))
	for i := range rawReviews {
		rv := &rawReviews[i]
		rvBody, truncated := truncateUTF8(rv.Body, maxCommentBytes)
		reviews = append(reviews, prReviewEntry{
			ID:            rv.ID,
			Author:        userLogin(rv.User),
			State:         boundString(rv.State, maxMetadataBytes),
			CommitID:      boundString(rv.CommitID, maxMetadataBytes),
			Body:          rvBody,
			BodyTruncated: truncated,
			SubmittedAt:   boundString(rv.SubmittedAt, maxMetadataBytes),
			URL:           boundString(rv.HTMLURL, maxURLBytes),
		})
	}
	return marshalOutput(listPRReviewsOutput{
		Reviews: reviews,
		Count:   len(reviews),
		Page:    page,
		PerPage: perPage,
		HasMore: len(rawReviews) == perPage,
	})
}
