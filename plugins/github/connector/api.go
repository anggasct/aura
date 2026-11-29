package connector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
)

const (
	apiBase          = "https://api.github.com"
	acceptJSON       = "application/vnd.github+json"
	acceptDiff       = "application/vnd.github.diff"
	apiVersionHeader = "X-GitHub-Api-Version"
	apiVersionValue  = "2022-11-28"
	failureTooBig    = "response_too_large"
	failureEgress    = "egress_denied"
)

type client struct {
	do wire.Do
}

type getRequest struct {
	path         string
	query        url.Values
	accept       string
	tooLargeCode Code
}

type mutateRequest struct {
	method               string
	path                 string
	payload              any
	idempotencyKey       string
	methodNotAllowedCode Code
}

type sendOptions struct {
	tooLargeCode         Code
	methodNotAllowedCode Code
}

func (c *client) get(ctx context.Context, req *getRequest) ([]byte, error) {
	accept := req.accept
	if accept == "" {
		accept = acceptJSON
	}
	target := apiBase + req.path
	if len(req.query) > 0 {
		target += "?" + req.query.Encode()
	}
	tooLarge := req.tooLargeCode
	if tooLarge == "" {
		tooLarge = CodeResponseTooLarge
	}
	return c.send(ctx, &wire.Request{
		Method: http.MethodGet,
		URL:    target,
		Headers: map[string]string{
			"Accept":         accept,
			apiVersionHeader: apiVersionValue,
		},
	}, &sendOptions{tooLargeCode: tooLarge, methodNotAllowedCode: CodeRequestRejected})
}

func (c *client) mutate(ctx context.Context, req *mutateRequest) ([]byte, error) {
	body, err := json.Marshal(req.payload)
	if err != nil {
		return nil, fail(CodeInvalidArgument)
	}
	notAllowed := req.methodNotAllowedCode
	if notAllowed == "" {
		notAllowed = CodeRequestRejected
	}
	return c.send(ctx, &wire.Request{
		Method: req.method,
		URL:    apiBase + req.path,
		Headers: map[string]string{
			"Accept":         acceptJSON,
			"Content-Type":   "application/json",
			apiVersionHeader: apiVersionValue,
			"X-Request-Id":   requestID(req.idempotencyKey),
		},
		Body: body,
	}, &sendOptions{tooLargeCode: CodeResponseTooLarge, methodNotAllowedCode: notAllowed})
}

func (c *client) send(ctx context.Context, req *wire.Request, opts *sendOptions) ([]byte, error) {
	response, err := c.do(ctx, req)
	if err != nil {
		return nil, err
	}
	if response == nil {
		return nil, fail(CodeUpstream)
	}
	if response.Failure != "" || response.Status == 0 {
		return nil, failureError(response.Failure, opts.tooLargeCode)
	}
	if response.Status < 200 || response.Status > 299 {
		return nil, statusError(response.Status, opts.methodNotAllowedCode)
	}
	return response.Body, nil
}

func requestID(idempotencyKey string) string {
	sum := sha256.Sum256([]byte("aura-github:" + idempotencyKey))
	return hex.EncodeToString(sum[:16])
}

func failureError(failure string, tooLarge Code) error {
	switch failure {
	case failureTooBig:
		return fail(tooLarge)
	case failureEgress:
		return fail(CodeEgressDenied)
	default:
		return fail(CodeRequestFailed)
	}
}

func statusError(status int, methodNotAllowed Code) error {
	switch status {
	case http.StatusUnauthorized:
		return fail(CodeUnauthorized)
	case http.StatusForbidden:
		return fail(CodeForbidden)
	case http.StatusNotFound:
		return fail(CodeNotFound)
	case http.StatusTooManyRequests:
		return fail(CodeRateLimited)
	case http.StatusUnprocessableEntity:
		return fail(CodeValidationFailed)
	case http.StatusMethodNotAllowed:
		return fail(methodNotAllowed)
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType:
		return fail(CodeRequestRejected)
	default:
		return fail(CodeUpstream)
	}
}
