package child

import (
	stdcontext "context"
	"fmt"
	"time"
)

type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

type Starter struct {
	service  *Service
	launcher Launcher
	clock    Clock
}

func NewStarter(service *Service, launcher Launcher, clocks Clock) (*Starter, error) {
	if service == nil {
		return nil, errNilArgument("service")
	}
	if launcher == nil {
		return nil, errNilArgument("launcher")
	}
	if clocks == nil {
		clocks = systemClock{}
	}
	return &Starter{service: service, launcher: launcher, clock: clocks}, nil
}

func (s *Starter) StartChild(ctx stdcontext.Context, spec *Spec, now time.Time) (Spawn, bool, error) {
	if ctx == nil {
		return Spawn{}, false, Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return Spawn{}, false, err
	}
	if spec == nil {
		return Spawn{}, false, errNilArgument("spec")
	}
	if now.IsZero() {
		return Spawn{}, false, Errorf(ErrorCodeInvalidArgument, "timestamp must not be zero")
	}
	if err := checkSpec(spec); err != nil {
		return Spawn{}, false, err
	}
	spawn, created, err := s.service.SpawnChild(ctx, spec, now)
	if err != nil {
		return Spawn{}, false, err
	}
	if !created {
		if spawn.State == StatusQueued && spawn.Generation == 1 {
			payload, encErr := encodeStartPayload(&spawn)
			if encErr != nil {
				return Spawn{}, false, encErr
			}
			key, startErr := s.launcher.Start(ctx, StartRequest{Handler: HandlerName, DurableKey: spawn.DurableKey, Payload: payload})
			if startErr != nil {
				return Spawn{}, false, fmt.Errorf("child: start durable invocation: %w", startErr)
			}
			if key == "" || key != spawn.DurableKey {
				return Spawn{}, false, Errorf(ErrorCodeChildInvalid, "child durable key mismatch")
			}
		}
		return spawn, false, nil
	}
	payload, err := encodeStartPayload(&spawn)
	if err != nil {
		return Spawn{}, false, err
	}
	key, err := s.launcher.Start(ctx, StartRequest{Handler: HandlerName, DurableKey: spawn.DurableKey, Payload: payload})
	if err != nil {
		return Spawn{}, false, fmt.Errorf("child: start durable invocation: %w", err)
	}
	if key == "" || key != spawn.DurableKey {
		return Spawn{}, false, Errorf(ErrorCodeChildInvalid, "child durable key mismatch")
	}
	return spawn, true, nil
}
