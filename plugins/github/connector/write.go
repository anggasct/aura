package connector

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
)

type createPRArgs struct {
	Repo  string `json:"repo"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Title string `json:"title"`
	Draft bool   `json:"draft"`
	Body  string `json:"body"`
}

type createPROutput struct {
	ExternalID string `json:"external_id"`
	Number     int    `json:"number"`
	HeadSHA    string `json:"head_sha"`
	Draft      bool   `json:"draft"`
	URL        string `json:"url"`
}

func createPR(ctx context.Context, api *client, call *wire.Call) (json.RawMessage, error) {
	if err := validateIdempotencyKey(call.IdempotencyKey); err != nil {
		return nil, err
	}
	var args createPRArgs
	if err := decodeArguments(call.Arguments, &args, "repo", "head", "base", "title", "draft", "body"); err != nil {
		return nil, err
	}
	repo, err := parseRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	if err := validateHead(args.Head); err != nil {
		return nil, err
	}
	if err := validateBranch(args.Base); err != nil {
		return nil, err
	}
	if err := validateTitle(args.Title); err != nil {
		return nil, err
	}
	if err := validateBody(args.Body, false); err != nil {
		return nil, err
	}
	payload := map[string]any{
		"head":  args.Head,
		"base":  args.Base,
		"title": args.Title,
		"draft": args.Draft,
		"body":  args.Body,
	}
	body, err := api.mutate(ctx, &mutateRequest{
		method:         http.MethodPost,
		path:           repo.path() + "/pulls",
		payload:        payload,
		idempotencyKey: call.IdempotencyKey,
	})
	if err != nil {
		return nil, err
	}
	var created ghPullRequest
	if err := json.Unmarshal(body, &created); err != nil || created.Number <= 0 {
		return nil, fail(CodeResponseInvalid)
	}
	return marshalOutput(createPROutput{
		ExternalID: repo.full() + "#" + strconv.Itoa(created.Number),
		Number:     created.Number,
		HeadSHA:    boundString(created.Head.SHA, maxMetadataBytes),
		Draft:      created.Draft,
		URL:        boundString(created.HTMLURL, maxURLBytes),
	})
}

type commentArgs struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Body   string `json:"body"`
}

type commentOutput struct {
	ID  int64  `json:"id"`
	URL string `json:"url"`
}

func comment(ctx context.Context, api *client, call *wire.Call) (json.RawMessage, error) {
	if err := validateIdempotencyKey(call.IdempotencyKey); err != nil {
		return nil, err
	}
	var args commentArgs
	if err := decodeArguments(call.Arguments, &args, "repo", "number", "body"); err != nil {
		return nil, err
	}
	repo, err := parseRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	if err := validateNumber(args.Number); err != nil {
		return nil, err
	}
	if err := validateBody(args.Body, true); err != nil {
		return nil, err
	}
	body, err := api.mutate(ctx, &mutateRequest{
		method:         http.MethodPost,
		path:           repo.path() + "/issues/" + strconv.Itoa(args.Number) + "/comments",
		payload:        map[string]any{"body": args.Body},
		idempotencyKey: call.IdempotencyKey,
	})
	if err != nil {
		return nil, err
	}
	var created ghIssueComment
	if err := json.Unmarshal(body, &created); err != nil || created.ID <= 0 {
		return nil, fail(CodeResponseInvalid)
	}
	return marshalOutput(commentOutput{
		ID:  created.ID,
		URL: boundString(created.HTMLURL, maxURLBytes),
	})
}

type mergeArgs struct {
	Repo        string `json:"repo"`
	Number      int    `json:"number"`
	SHA         string `json:"sha"`
	MergeMethod string `json:"merge_method"`
}

type ghMergeResponse struct {
	Merged bool   `json:"merged"`
	SHA    string `json:"sha"`
}

type mergeOutput struct {
	Merged bool   `json:"merged"`
	SHA    string `json:"sha"`
}

func mergePR(ctx context.Context, api *client, call *wire.Call) (json.RawMessage, error) {
	if err := validateIdempotencyKey(call.IdempotencyKey); err != nil {
		return nil, err
	}
	var args mergeArgs
	if err := decodeArguments(call.Arguments, &args, "repo", "number", "sha", "merge_method"); err != nil {
		return nil, err
	}
	repo, err := parseRepo(args.Repo)
	if err != nil {
		return nil, err
	}
	if err := validateNumber(args.Number); err != nil {
		return nil, err
	}
	if err := validateSHA(args.SHA); err != nil {
		return nil, err
	}
	if err := validateMergeMethod(args.MergeMethod); err != nil {
		return nil, err
	}
	prPath := repo.path() + "/pulls/" + strconv.Itoa(args.Number)
	preBody, err := api.get(ctx, &getRequest{path: prPath})
	if err != nil {
		return nil, err
	}
	var current ghPullRequest
	if err := json.Unmarshal(preBody, &current); err != nil {
		return nil, fail(CodeResponseInvalid)
	}
	if current.Merged || current.State != "open" {
		return nil, fail(CodePRNotOpen)
	}
	if current.Draft {
		return nil, fail(CodePRIsDraft)
	}
	if current.Head.SHA != args.SHA {
		return nil, fail(CodeHeadSHAMismatch)
	}
	body, err := api.mutate(ctx, &mutateRequest{
		method:               http.MethodPut,
		path:                 prPath + "/merge",
		payload:              map[string]any{"sha": args.SHA, "merge_method": args.MergeMethod},
		idempotencyKey:       call.IdempotencyKey,
		methodNotAllowedCode: CodeNotMergeable,
	})
	if err != nil {
		return nil, err
	}
	var result ghMergeResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fail(CodeResponseInvalid)
	}
	return marshalOutput(mergeOutput{
		Merged: result.Merged,
		SHA:    boundString(result.SHA, maxMetadataBytes),
	})
}
