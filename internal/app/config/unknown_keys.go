package config

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
)

func renamedCapabilityRateField(key string) (string, bool) {
	switch key {
	case "micros_per_input_token":
		return "micros_per_million_input_tokens", true
	case "micros_per_output_token":
		return "micros_per_million_output_tokens", true
	case "micros_per_cache_token":
		return "micros_per_million_cache_tokens", true
	case "micros_per_cache_write_token":
		return "micros_per_million_cache_write_tokens", true
	case "micros_per_reasoning_token":
		return "micros_per_million_reasoning_tokens", true
	default:
		return "", false
	}
}

type unknownKeyWalk struct {
	doc      *document
	index    fieldIndex
	problems []error
}

type keyScope struct {
	index string
	shown string
	typ   reflect.Type
}

func reportUnknownKeys(doc *document, input map[string]any) []error {
	return reportUnknownKeysWithIndex(doc, input, configIndex)
}

func reportUnknownKeysWithIndex(doc *document, input map[string]any, index fieldIndex) []error {
	walk := unknownKeyWalk{doc: doc, index: index}
	walk.fields(input, keyScope{})
	return walk.problems
}

func (w *unknownKeyWalk) fields(input map[string]any, scope keyScope) {
	for _, key := range slices.Sorted(maps.Keys(input)) {
		value := input[key]
		child := keyScope{index: joinPath(scope.index, key), shown: joinPath(scope.shown, key)}
		info, known := w.index[child.index]
		if !known || strings.Contains(key, ".") {
			msg := "unknown key"
			if scope.index == "models.definitions.*.capabilities" {
				if replacement, renamed := renamedCapabilityRateField(key); renamed {
					msg = fmt.Sprintf("unknown key %q; token rates are micro-dollars per million tokens, use %q", key, replacement)
				}
			}
			w.problems = append(w.problems, &configkit.FieldError{
				Path:     child.shown,
				Position: w.doc.keyPositionOf(child.shown),
				Err:      fault.New(configkit.ErrorCodeUnknownKey, msg),
			})
			delete(input, key)
			continue
		}
		child.typ = info.typ
		w.value(value, child)
	}
}

func (w *unknownKeyWalk) value(value any, scope keyScope) {
	switch scope.typ.Kind() {
	case reflect.Struct:
		if entries, isMap := value.(map[string]any); isMap {
			w.fields(entries, scope)
		}
	case reflect.Map:
		entries, isMap := value.(map[string]any)
		element, indexed := w.index[joinPath(scope.index, mapEntryWildcard)]
		if !isMap || !indexed {
			return
		}
		for _, key := range slices.Sorted(maps.Keys(entries)) {
			entry := entries[key]
			w.value(entry, keyScope{index: joinPath(scope.index, mapEntryWildcard), shown: joinPath(scope.shown, key), typ: element.typ})
		}
	case reflect.Slice:
		items, isList := value.([]any)
		if !isList {
			return
		}
		for i, item := range items {
			w.value(item, keyScope{index: scope.index, shown: scope.shown + "[" + strconv.Itoa(i) + "]", typ: dereference(scope.typ.Elem())})
		}
	default:
	}
}
