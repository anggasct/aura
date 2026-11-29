package child

import (
	stdcontext "context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

type fakeLauncher struct {
	mu      sync.Mutex
	starts  []StartRequest
	fail    error
	keyOver string
}

func (f *fakeLauncher) Start(_ stdcontext.Context, req StartRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, req)
	if f.fail != nil {
		return "", f.fail
	}
	if f.keyOver != "" {
		return f.keyOver, nil
	}
	return req.DurableKey, nil
}

func testDriver(t *testing.T) (*Driver, *fakeLauncher) {
	t.Helper()
	service, err := NewService(newFakeRegistry())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	launcher := &fakeLauncher{}
	driver, err := NewDriver(service, launcher, nil)
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	return driver, launcher
}

func TestDriverStartsInvocation(t *testing.T) {
	driver, launcher := testDriver(t)
	now := time.Now().UTC()
	spawn, created, err := driver.RunChild(t.Context(), testSpec(), now)
	if err != nil || !created {
		t.Fatalf("RunChild: %+v, %v, %v", spawn, created, err)
	}
	if len(launcher.starts) != 1 || launcher.starts[0].DurableKey != "child/ch-1/g1" {
		t.Fatalf("starts = %+v", launcher.starts)
	}
}

func TestDriverRejectsAlteredSpawnConflict(t *testing.T) {
	driver, launcher := testDriver(t)
	now := time.Now().UTC()
	if _, _, err := driver.RunChild(t.Context(), testSpec(), now); err != nil {
		t.Fatalf("RunChild: %v", err)
	}
	altered := testSpec()
	altered.Task = "different work"
	if _, _, err := driver.RunChild(t.Context(), altered, now); err == nil {
		t.Fatal("altered replay must fail")
	}
	if len(launcher.starts) != 1 {
		t.Fatalf("conflict must not start a second invocation: %+v", launcher.starts)
	}
}

func TestDriverReusesExistingChild(t *testing.T) {
	driver, launcher := testDriver(t)
	now := time.Now().UTC()
	if _, _, err := driver.RunChild(t.Context(), testSpec(), now); err != nil {
		t.Fatalf("RunChild: %v", err)
	}
	second, created, err := driver.RunChild(t.Context(), testSpec(), now)
	if err != nil || created || second.ID != "ch-1" {
		t.Fatalf("idempotent replay: %+v, %v, %v", second, created, err)
	}
	if len(launcher.starts) != 1 {
		t.Fatalf("replay must not start a second invocation: %+v", launcher.starts)
	}
}

func TestDriverRejectsKeyMismatch(t *testing.T) {
	service, err := NewService(newFakeRegistry())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	launcher := &fakeLauncher{keyOver: "child/wrong"}
	driver, err := NewDriver(service, launcher, nil)
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if _, _, err := driver.RunChild(t.Context(), testSpec(), time.Now().UTC()); err == nil {
		t.Fatal("durable key mismatch must fail")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeChildInvalid {
		t.Fatalf("code = %v, %v (%v)", code, ok, err)
	}
}

func TestDriverPropagatesFailures(t *testing.T) {
	service, err := NewService(newFakeRegistry())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	brokenLauncher := &fakeLauncher{fail: errors.New("durable down")}
	driver, err := NewDriver(service, brokenLauncher, nil)
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if _, _, err := driver.RunChild(t.Context(), testSpec(), time.Now().UTC()); err == nil {
		t.Error("expected launcher failure")
	}
	if _, err := NewDriver(nil, &fakeLauncher{}, nil); err == nil {
		t.Error("expected nil service rejection")
	}
	if _, err := NewDriver(service, nil, nil); err == nil {
		t.Error("expected nil launcher rejection")
	}
	var nilCtx stdcontext.Context
	driver, _ = testDriver(t)
	if _, _, err := driver.RunChild(nilCtx, testSpec(), time.Now().UTC()); err == nil {
		t.Error("expected nil context rejection")
	}
}
