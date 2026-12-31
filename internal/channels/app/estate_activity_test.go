package appchannel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/principal"
)

type activityCounter struct {
	EstateService
	seen int
}

func (a *activityCounter) Activity(context.Context, string) { a.seen++ }

func TestOnlyWhatTheOwnerDoesCountsAsActivity(t *testing.T) {
	t.Parallel()
	owner := &appdevice.Device{OwnerID: "owner", PrincipalClass: string(principal.ClassOwner)}
	for _, tc := range []struct {
		method, path string
		counts       bool
	}{
		{http.MethodPost, "/v1/app/sessions/s1/messages", true},
		{http.MethodPatch, "/v1/app/sessions/s1/title", true},
		{http.MethodGet, "/v1/app/sessions", false},
		{http.MethodPost, "/v1/app/device/push/ack", false},
		{http.MethodPost, "/v1/app/meetings/m1/heartbeat", false},
		{http.MethodPost, "/v1/app/diagnostics/client-errors", false},
		{http.MethodPost, "/v1/app/node/events", false},
	} {
		counter := &activityCounter{}
		h := &Handler{estate: counter}
		h.recordOwnerActivity(httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, http.NoBody), owner)
		if got := counter.seen == 1; got != tc.counts {
			t.Errorf("%s %s counted = %v, want %v", tc.method, tc.path, got, tc.counts)
		}
	}
	counter := &activityCounter{}
	h := &Handler{estate: counter}
	h.ownerActed(context.Background(), &appdevice.Device{OwnerID: "owner", PrincipalClass: string(principal.ClassTrusted)})
	if counter.seen != 0 {
		t.Error("someone else's action counted as the owner's")
	}
}

func TestAStoppedServerStillLetsTheOwnerComeBack(t *testing.T) {
	t.Parallel()
	for _, path := range []string{
		"/v1/app/estate/resume", "/v1/app/estate/checkin", "/v1/app/operations/estate.resume/challenge",
	} {
		if !isHaltExemptPath(path) {
			t.Errorf("%s is refused while Aura is stopped", path)
		}
	}
	if isHaltExemptPath("/v1/app/estate/setup") {
		t.Error("the estate can be changed while Aura is stopped")
	}
}
