package model

import (
	"context"

	adkmodel "google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

type DeferredTools struct {
	SearchToolName string
	Catalog        []*genai.FunctionDeclaration
	SearchCallIDs  map[string]struct{}
	LoadedByCallID map[string][]string
}

type deferredToolsContextKey struct{}

func WithDeferredTools(ctx context.Context, dt *DeferredTools) context.Context {
	return context.WithValue(ctx, deferredToolsContextKey{}, dt)
}

func DeferredToolsFromContext(ctx context.Context) *DeferredTools {
	if ctx == nil {
		return nil
	}
	dt, _ := ctx.Value(deferredToolsContextKey{}).(*DeferredTools)
	return dt
}

func activeDeferredTools(ctx context.Context, req *adkmodel.LLMRequest, enabled bool) (deferred *DeferredTools, catalog map[string]*genai.FunctionDeclaration) {
	if !enabled {
		return nil, nil
	}
	dt := DeferredToolsFromContext(ctx)
	if dt == nil || dt.SearchToolName == "" || len(dt.Catalog) == 0 || !hasDeclaredTool(req, dt.SearchToolName) {
		return nil, nil
	}
	catalog = make(map[string]*genai.FunctionDeclaration, len(dt.Catalog))
	for _, fd := range dt.Catalog {
		if fd != nil && fd.Name != "" {
			catalog[fd.Name] = fd
		}
	}
	if len(catalog) == 0 {
		return nil, nil
	}
	return dt, catalog
}

func hasDeclaredTool(req *adkmodel.LLMRequest, name string) bool {
	if req == nil || req.Config == nil || name == "" {
		return false
	}
	for _, t := range req.Config.Tools {
		if t == nil {
			continue
		}
		for _, fd := range t.FunctionDeclarations {
			if fd != nil && fd.Name == name {
				return true
			}
		}
	}
	return false
}
