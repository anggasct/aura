package connector

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

type ghIssue struct {
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	State       string          `json:"state"`
	PullRequest json.RawMessage `json:"pull_request"`
	User        *ghUser         `json:"user"`
	Labels      []ghLabel       `json:"labels"`
	Assignees   []ghUser        `json:"assignees"`
	Comments    int             `json:"comments"`
	Body        string          `json:"body"`
	HTMLURL     string          `json:"html_url"`
	CreatedAt   string          `json:"created_at"`
	UpdatedAt   string          `json:"updated_at"`
}

type ghIssueComment struct {
	ID        int64   `json:"id"`
	User      *ghUser `json:"user"`
	Body      string  `json:"body"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
	HTMLURL   string  `json:"html_url"`
}

type listIssuesArgs struct {
	Repo                string   `json:"repo"`
	State               string   `json:"state"`
	Labels              []string `json:"labels"`
	Assignee            string   `json:"assignee"`
	Sort                string   `json:"sort"`
	Direction           string   `json:"direction"`
	IncludePullRequests bool     `json:"include_pull_requests"`
	PerPage             *int     `json:"per_page"`
	Page                *int     `json:"page"`
}

type issueSummary struct {
	Number        int      `json:"number"`
	Title         string   `json:"title"`
	State         string   `json:"state"`
	IsPullRequest bool     `json:"is_pull_request"`
	Author        string   `json:"author"`
	Labels        []string `json:"labels"`
	Assignees     []string `json:"assignees"`
	Comments      int      `json:"comments"`
	URL           string   `json:"url"`
	CreatedAt     string   `json:"created_at"`
	UpdatedAt     string   `json:"updated_at"`
}

type listIssuesOutput struct {
	Issues  []issueSummary `json:"issues"`
	Count   int            `json:"count"`
	Page    int            `json:"page"`
	PerPage int            `json:"per_page"`
	HasMore bool           `json:"has_more"`
}

func assigneeLogins(users []ghUser) []string {
	limit := min(len(users), maxAssigneesPerItem)
	out := make([]string, 0, limit)
	for i := range limit {
		out = append(out, boundString(users[i].Login, maxMetadataBytes))
	}
	return out
}

func isPRItem(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null"
}

func listIssues(ctx context.Context, api *client, raw json.RawMessage) (json.RawMessage, error) {
	var args listIssuesArgs
	if err := decodeArguments(raw, &args, "repo", "state", "labels", "assignee", "sort", "direction", "include_pull_requests", "per_page", "page"); err != nil {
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
	if err := validateLabels(args.Labels); err != nil {
		return nil, err
	}
	if args.Assignee != "" {
		if err := validateLogin(args.Assignee); err != nil {
			return nil, err
		}
	}
	sortBy := args.Sort
	if sortBy == "" {
		sortBy = "updated"
	}
	if err := validateEnum(sortBy, "created", "updated", "comments"); err != nil {
		return nil, err
	}
	direction := args.Direction
	if direction == "" {
		direction = "desc"
	}
	if err := validateEnum(direction, "asc", "desc"); err != nil {
		return nil, err
	}
	perPage, err := optInt(args.PerPage, defaultIssuesPerPage, maxIssuesPerPage)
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
	if len(args.Labels) > 0 {
		query.Set("labels", strings.Join(args.Labels, ","))
	}
	if args.Assignee != "" {
		query.Set("assignee", args.Assignee)
	}
	body, err := api.get(ctx, &getRequest{path: repo.path() + "/issues", query: query})
	if err != nil {
		return nil, err
	}
	var rawItems []ghIssue
	if err := json.Unmarshal(body, &rawItems); err != nil {
		return nil, fail(CodeResponseInvalid)
	}
	issues := make([]issueSummary, 0, len(rawItems))
	for i := range rawItems {
		item := &rawItems[i]
		isPR := isPRItem(item.PullRequest)
		if isPR && !args.IncludePullRequests {
			continue
		}
		issues = append(issues, issueSummary{
			Number:        item.Number,
			Title:         boundString(item.Title, maxTitleBytes),
			State:         boundString(item.State, maxMetadataBytes),
			IsPullRequest: isPR,
			Author:        userLogin(item.User),
			Labels:        labelNames(item.Labels),
			Assignees:     assigneeLogins(item.Assignees),
			Comments:      item.Comments,
			URL:           boundString(item.HTMLURL, maxURLBytes),
			CreatedAt:     boundString(item.CreatedAt, maxMetadataBytes),
			UpdatedAt:     boundString(item.UpdatedAt, maxMetadataBytes),
		})
	}
	return marshalOutput(listIssuesOutput{
		Issues:  issues,
		Count:   len(issues),
		Page:    page,
		PerPage: perPage,
		HasMore: len(rawItems) == perPage,
	})
}

type getIssueArgs struct {
	Repo            string `json:"repo"`
	Number          int    `json:"number"`
	IncludeComments *bool  `json:"include_comments"`
	CommentsLimit   *int   `json:"comments_limit"`
}

type issueCommentEntry struct {
	ID            int64  `json:"id"`
	Author        string `json:"author"`
	Body          string `json:"body"`
	BodyTruncated bool   `json:"body_truncated"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
	URL           string `json:"url"`
}

type getIssueOutput struct {
	Number        int                 `json:"number"`
	Title         string              `json:"title"`
	State         string              `json:"state"`
	IsPullRequest bool                `json:"is_pull_request"`
	Author        string              `json:"author"`
	Labels        []string            `json:"labels"`
	Assignees     []string            `json:"assignees"`
	Body          string              `json:"body"`
	BodyTruncated bool                `json:"body_truncated"`
	CommentsTotal int                 `json:"comments_total"`
	Comments      []issueCommentEntry `json:"comments"`
	URL           string              `json:"url"`
	CreatedAt     string              `json:"created_at"`
	UpdatedAt     string              `json:"updated_at"`
}

func getIssue(ctx context.Context, api *client, raw json.RawMessage) (json.RawMessage, error) {
	var args getIssueArgs
	if err := decodeArguments(raw, &args, "repo", "number", "include_comments", "comments_limit"); err != nil {
		return nil, err
	}
	repo, err := parseRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	if err := validateNumber(args.Number); err != nil {
		return nil, err
	}
	includeComments := true
	if args.IncludeComments != nil {
		includeComments = *args.IncludeComments
	}
	commentsLimit, err := optInt(args.CommentsLimit, defaultCommentsLimit, maxCommentsLimit)
	if err != nil {
		return nil, err
	}
	issuePath := repo.path() + "/issues/" + strconv.Itoa(args.Number)
	body, err := api.get(ctx, &getRequest{path: issuePath})
	if err != nil {
		return nil, err
	}
	var item ghIssue
	if err := json.Unmarshal(body, &item); err != nil {
		return nil, fail(CodeResponseInvalid)
	}
	comments := make([]issueCommentEntry, 0)
	if includeComments {
		cBody, err := api.get(ctx, &getRequest{
			path:  issuePath + "/comments",
			query: url.Values{"per_page": {strconv.Itoa(commentsLimit)}, "page": {"1"}},
		})
		if err != nil {
			return nil, err
		}
		var rawComments []ghIssueComment
		if err := json.Unmarshal(cBody, &rawComments); err != nil {
			return nil, fail(CodeResponseInvalid)
		}
		for i := range rawComments {
			c := &rawComments[i]
			cText, truncated := truncateUTF8(c.Body, maxCommentBytes)
			comments = append(comments, issueCommentEntry{
				ID:            c.ID,
				Author:        userLogin(c.User),
				Body:          cText,
				BodyTruncated: truncated,
				CreatedAt:     boundString(c.CreatedAt, maxMetadataBytes),
				UpdatedAt:     boundString(c.UpdatedAt, maxMetadataBytes),
				URL:           boundString(c.HTMLURL, maxURLBytes),
			})
		}
	}
	issueBody, truncated := truncateUTF8(item.Body, maxBodyBytes)
	return marshalOutput(getIssueOutput{
		Number:        item.Number,
		Title:         boundString(item.Title, maxTitleBytes),
		State:         boundString(item.State, maxMetadataBytes),
		IsPullRequest: isPRItem(item.PullRequest),
		Author:        userLogin(item.User),
		Labels:        labelNames(item.Labels),
		Assignees:     assigneeLogins(item.Assignees),
		Body:          issueBody,
		BodyTruncated: truncated,
		CommentsTotal: item.Comments,
		Comments:      comments,
		URL:           boundString(item.HTMLURL, maxURLBytes),
		CreatedAt:     boundString(item.CreatedAt, maxMetadataBytes),
		UpdatedAt:     boundString(item.UpdatedAt, maxMetadataBytes),
	})
}
