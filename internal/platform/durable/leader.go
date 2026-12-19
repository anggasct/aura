package durable

import "context"

type LeaderGate interface {
	LeaderFencingEpoch(ctx context.Context) (epoch int64, active bool, err error)
}

type LeaderGateFunc func(ctx context.Context) (epoch int64, active bool, err error)

func (f LeaderGateFunc) LeaderFencingEpoch(ctx context.Context) (epoch int64, active bool, err error) {
	if f == nil {
		return 0, true, nil
	}
	return f(ctx)
}
