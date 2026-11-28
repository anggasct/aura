package rerank

import (
	"net/http"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
)

func refuseRedirect(_ *http.Request, _ []*http.Request) error {
	return Errorf(ErrorCodeRedirectRefused, "the rerank provider answered with a redirect, which is never followed")
}

func newRemoteClient(resolver egress.Resolver) *http.Client {
	client := egress.NewAPIClient(resolver)
	client.CheckRedirect = refuseRedirect
	return client
}

func newLoopbackClient(endpoint egress.ServiceEndpoint) (*http.Client, error) {
	client, err := egress.NewLoopbackClient(endpoint.Authority())
	if err != nil {
		return nil, fault.Wrap(ErrorCodeConfigInvalid, err.Error(), err)
	}
	client.CheckRedirect = refuseRedirect
	return client, nil
}
