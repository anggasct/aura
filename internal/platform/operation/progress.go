package operation

import "context"

type ProgressUpdate struct {
	Message string
	Done    int
	Total   int
}

type ProgressFunc func(ProgressUpdate)

type progressCtxKey struct{}

func WithProgress(ctx context.Context, fn ProgressFunc) context.Context {
	if ctx == nil || fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressCtxKey{}, fn)
}

func ReportProgress(ctx context.Context, upd ProgressUpdate) {
	if ctx == nil {
		return
	}
	if fn, ok := ctx.Value(progressCtxKey{}).(ProgressFunc); ok && fn != nil {
		fn(upd)
	}
}
