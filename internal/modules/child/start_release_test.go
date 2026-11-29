package child

import (
	stdcontext "context"
	"errors"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestDriverPropagatesLaunchFailure(t *testing.T) {
	service, err := NewService(newFakeRegistry())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	launcher := &fakeLauncher{fail: errors.New("durable down")}
	driver, err := NewDriver(service, launcher, nil)
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	if _, _, err := driver.RunChild(t.Context(), testSpec(), time.Now().UTC()); err == nil {
		t.Fatal("expected launcher failure")
	}
}

func TestDriverFailsOnKeyMismatch(t *testing.T) {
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
		t.Fatal("expected key mismatch failure")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeChildInvalid {
		t.Fatalf("code = %v, %v (%v)", code, ok, err)
	}
}

func TestDriverValidatesBeforeLaunch(t *testing.T) {
	now := time.Now().UTC()
	invalid := testSpec()
	invalid.Task = ""
	cases := map[string]struct {
		spec *Spec
		when time.Time
	}{
		"nil spec":       {spec: nil, when: now},
		"zero timestamp": {spec: testSpec(), when: time.Time{}},
		"invalid spec":   {spec: invalid, when: now},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			driver, launcher := testDriver(t)
			if _, _, err := driver.RunChild(t.Context(), tc.spec, tc.when); err == nil {
				t.Fatal("expected validation failure")
			}
			if len(launcher.starts) != 0 {
				t.Fatalf("validation must not start invocation: %+v", launcher.starts)
			}
		})
	}
	t.Run("nil context", func(t *testing.T) {
		var nilCtx stdcontext.Context
		driver, launcher := testDriver(t)
		if _, _, err := driver.RunChild(nilCtx, testSpec(), now); err == nil {
			t.Fatal("expected validation failure")
		}
		if len(launcher.starts) != 0 {
			t.Fatalf("validation must not start invocation: %+v", launcher.starts)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		cancelled, cancel := stdcontext.WithCancel(stdcontext.Background())
		cancel()
		driver, launcher := testDriver(t)
		if _, _, err := driver.RunChild(cancelled, testSpec(), now); err == nil {
			t.Fatal("expected validation failure")
		}
		if len(launcher.starts) != 0 {
			t.Fatalf("validation must not start invocation: %+v", launcher.starts)
		}
	})
}

func TestDriverRejectsInvalidSpecCodes(t *testing.T) {
	driver, _ := testDriver(t)
	if _, _, err := driver.RunChild(t.Context(), nil, time.Now().UTC()); err == nil {
		t.Fatal("expected nil spec rejection")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeInvalidArgument {
		t.Fatalf("code = %v, %v (%v)", code, ok, err)
	}
	if _, _, err := driver.RunChild(t.Context(), testSpec(), time.Time{}); err == nil {
		t.Fatal("expected zero timestamp rejection")
	} else if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeInvalidArgument {
		t.Fatalf("code = %v, %v (%v)", code, ok, err)
	}
}
