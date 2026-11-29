package connector

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
)

type getCIStatusArgs struct {
	Repo    string `json:"repo"`
	Ref     string `json:"ref"`
	PerPage *int   `json:"per_page"`
	Page    *int   `json:"page"`
}

type ghCheckApp struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
}

type ghCheckOutput struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

type ghCheckRun struct {
	ID          int64          `json:"id"`
	Name        string         `json:"name"`
	Status      string         `json:"status"`
	Conclusion  string         `json:"conclusion"`
	App         *ghCheckApp    `json:"app"`
	StartedAt   string         `json:"started_at"`
	CompletedAt string         `json:"completed_at"`
	DetailsURL  string         `json:"details_url"`
	Output      *ghCheckOutput `json:"output"`
}

type ghCheckRunsResponse struct {
	TotalCount int          `json:"total_count"`
	CheckRuns  []ghCheckRun `json:"check_runs"`
}

type ghCommitStatus struct {
	Context     string `json:"context"`
	State       string `json:"state"`
	Description string `json:"description"`
	TargetURL   string `json:"target_url"`
	UpdatedAt   string `json:"updated_at"`
}

type ghCombinedStatus struct {
	State    string           `json:"state"`
	Statuses []ghCommitStatus `json:"statuses"`
}

type checkRunEntry struct {
	ID                     int64  `json:"id"`
	Name                   string `json:"name"`
	Status                 string `json:"status"`
	Conclusion             string `json:"conclusion"`
	App                    string `json:"app"`
	StartedAt              string `json:"started_at"`
	CompletedAt            string `json:"completed_at"`
	DetailsURL             string `json:"details_url"`
	OutputTitle            string `json:"output_title"`
	OutputSummary          string `json:"output_summary"`
	OutputSummaryTruncated bool   `json:"output_summary_truncated"`
}

type commitStatusEntry struct {
	Context     string `json:"context"`
	State       string `json:"state"`
	Description string `json:"description"`
	TargetURL   string `json:"target_url"`
	UpdatedAt   string `json:"updated_at"`
}

type getCIStatusOutput struct {
	Repo           string              `json:"repo"`
	Ref            string              `json:"ref"`
	CombinedState  string              `json:"combined_state"`
	TotalCheckRuns int                 `json:"total_check_runs"`
	CheckRuns      []checkRunEntry     `json:"check_runs"`
	Statuses       []commitStatusEntry `json:"statuses"`
}

func checkAppName(app *ghCheckApp) string {
	if app == nil {
		return ""
	}
	if app.Name != "" {
		return boundString(app.Name, maxMetadataBytes)
	}
	return boundString(app.Slug, maxMetadataBytes)
}

func getCIStatus(ctx context.Context, api *client, raw json.RawMessage) (json.RawMessage, error) {
	var args getCIStatusArgs
	if err := decodeArguments(raw, &args, "repo", "ref", "per_page", "page"); err != nil {
		return nil, err
	}
	repo, err := parseRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	escapedRef, err := validateRef(args.Ref)
	if err != nil {
		return nil, err
	}
	perPage, err := optInt(args.PerPage, defaultChecksPerPage, maxChecksPerPage)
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
	checksBody, err := api.get(ctx, &getRequest{
		path:  repo.path() + "/commits/" + escapedRef + "/check-runs",
		query: query,
	})
	if err != nil {
		return nil, err
	}
	var rawChecks ghCheckRunsResponse
	if err := json.Unmarshal(checksBody, &rawChecks); err != nil {
		return nil, fail(CodeResponseInvalid)
	}
	statusBody, err := api.get(ctx, &getRequest{
		path:  repo.path() + "/commits/" + escapedRef + "/status",
		query: query,
	})
	if err != nil {
		return nil, err
	}
	var rawCombined ghCombinedStatus
	if err := json.Unmarshal(statusBody, &rawCombined); err != nil {
		return nil, fail(CodeResponseInvalid)
	}
	checkRuns := make([]checkRunEntry, 0, len(rawChecks.CheckRuns))
	for i := range rawChecks.CheckRuns {
		cr := &rawChecks.CheckRuns[i]
		var outTitle, outSummary string
		var outTruncated bool
		if cr.Output != nil {
			outTitle = boundString(cr.Output.Title, maxTitleBytes)
			outSummary, outTruncated = truncateUTF8(cr.Output.Summary, maxCheckSummaryBytes)
		}
		checkRuns = append(checkRuns, checkRunEntry{
			ID:                     cr.ID,
			Name:                   boundString(cr.Name, maxTitleBytes),
			Status:                 boundString(cr.Status, maxMetadataBytes),
			Conclusion:             boundString(cr.Conclusion, maxMetadataBytes),
			App:                    checkAppName(cr.App),
			StartedAt:              boundString(cr.StartedAt, maxMetadataBytes),
			CompletedAt:            boundString(cr.CompletedAt, maxMetadataBytes),
			DetailsURL:             boundString(cr.DetailsURL, maxURLBytes),
			OutputTitle:            outTitle,
			OutputSummary:          outSummary,
			OutputSummaryTruncated: outTruncated,
		})
	}
	statuses := make([]commitStatusEntry, 0, len(rawCombined.Statuses))
	for i := range rawCombined.Statuses {
		st := &rawCombined.Statuses[i]
		statuses = append(statuses, commitStatusEntry{
			Context:     boundString(st.Context, maxMetadataBytes),
			State:       boundString(st.State, maxMetadataBytes),
			Description: boundString(st.Description, maxTitleBytes),
			TargetURL:   boundString(st.TargetURL, maxURLBytes),
			UpdatedAt:   boundString(st.UpdatedAt, maxMetadataBytes),
		})
	}
	return marshalOutput(getCIStatusOutput{
		Repo:           repo.full(),
		Ref:            args.Ref,
		CombinedState:  boundString(rawCombined.State, maxMetadataBytes),
		TotalCheckRuns: rawChecks.TotalCount,
		CheckRuns:      checkRuns,
		Statuses:       statuses,
	})
}
