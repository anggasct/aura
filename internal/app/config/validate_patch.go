package config

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
)

type MergePatchValidationOptions struct {
	DB              *sql.DB
	BaseYAMLPath    string
	BaseYAMLBytes   []byte
	DomainOverrides map[string]any
	SafeMode        bool
}

func ValidateMergePatch(ctx context.Context, opts *MergePatchValidationOptions, patchJSON []byte) (*PatchPlan, error) {
	patchMap, err := parseStrictMergePatchJSON(patchJSON)
	if err != nil {
		return nil, err
	}

	var (
		baseYAMLPath    string
		baseYAMLBytes   []byte
		domainOverrides map[string]any
		safeMode        bool
	)
	overlayMap := map[string]any{}
	if opts != nil {
		baseYAMLPath = opts.BaseYAMLPath
		baseYAMLBytes = opts.BaseYAMLBytes
		domainOverrides = opts.DomainOverrides
		safeMode = opts.SafeMode
		if opts.DB != nil {
			store, stErr := configcontrol.NewStore(opts.DB, configcontrol.StoreOptions{})
			if stErr != nil {
				return nil, fmt.Errorf("open config control store: %w", stErr)
			}
			_, rev, actErr := store.Active(ctx)
			if actErr != nil {
				return nil, fmt.Errorf("load active config state: %w", actErr)
			}
			if rev != nil && strings.TrimSpace(rev.SnapshotJSON) != "" {
				decoded, decErr := unmarshalJSONMapPreserveInts([]byte(rev.SnapshotJSON))
				if decErr != nil {
					return nil, fmt.Errorf("decode active overlay snapshot: %w", decErr)
				}
				overlayMap = decoded
			}
		}
	}

	eff, err := LoadEffective(&EffectiveOptions{
		BaseYAMLPath:         baseYAMLPath,
		BaseYAMLBytes:        baseYAMLBytes,
		OverlayMap:           overlayMap,
		DomainTableOverrides: domainOverrides,
		SafeMode:             safeMode,
	})
	if err != nil {
		return nil, err
	}
	return validateEffectiveMergePatch(eff, patchMap, domainOverrides)
}

func validateEffectiveMergePatch(eff *EffectiveConfig, patchMap, domainOverrides map[string]any) (*PatchPlan, error) {
	plan, err := ValidateAndClassifyPatch(eff, patchMap, domainOverrides)
	if err != nil {
		return nil, err
	}
	if fileRefErr := forbiddenFileSecretRefError(plan); fileRefErr != nil {
		return nil, fileRefErr
	}
	if !plan.Valid {
		msgs := make([]string, 0, len(plan.Errors))
		errCode := configkit.ErrorCodeInvalid
		hasToolsPolicyErr := false
		for _, fe := range plan.Errors {
			if fe.Code == string(configcontrol.ErrorCodePersonaToolsPolicyRequired) {
				hasToolsPolicyErr = true
			}
			if fe.Path != "" {
				msgs = append(msgs, fe.Path+": "+fe.Message)
			} else {
				msgs = append(msgs, fe.Message)
			}
		}
		if len(msgs) == 0 {
			msgs = append(msgs, "config merge patch validation failed")
		}
		if hasToolsPolicyErr {
			return nil, fault.New(configcontrol.ErrorCodePersonaToolsPolicyRequired, strings.Join(msgs, "; "))
		}
		return nil, fault.New(errCode, strings.Join(msgs, "; "))
	}
	return plan, nil
}

func parseStrictMergePatchJSON(patchJSON []byte) (map[string]any, error) {
	trimmed := bytes.TrimSpace(patchJSON)
	if len(trimmed) == 0 {
		return nil, fault.New(configkit.ErrorCodeInvalid, "patch JSON must not be empty")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, malformedDocument(fault.Wrap(configkit.ErrorCodeMalformed, "invalid patch JSON", err))
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, fault.New(configkit.ErrorCodeInvalid, "patch JSON must be a non-empty object")
	}
	if err := checkStrictJSONObject(dec); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fault.New(configkit.ErrorCodeInvalid, "patch JSON must contain a single JSON object")
	}
	patchMap, err := unmarshalJSONMapPreserveInts(trimmed)
	if err != nil {
		return nil, malformedDocument(fault.Wrap(configkit.ErrorCodeMalformed, "invalid patch JSON", err))
	}
	if len(patchMap) == 0 {
		return nil, fault.New(configkit.ErrorCodeInvalid, "patch JSON must not be empty")
	}
	return patchMap, nil
}

func checkStrictJSONObject(dec *json.Decoder) error {
	seen := map[string]bool{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return malformedDocument(fault.Wrap(configkit.ErrorCodeMalformed, "invalid patch JSON key", err))
		}
		key, ok := keyTok.(string)
		if !ok {
			return fault.New(configkit.ErrorCodeInvalid, "patch JSON keys must be strings")
		}
		if seen[key] {
			return fault.New(configkit.ErrorCodeMalformed, fmt.Sprintf("duplicate key %q in patch JSON", key))
		}
		seen[key] = true
		if err := checkStrictJSONValue(dec); err != nil {
			return err
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return malformedDocument(fault.Wrap(configkit.ErrorCodeMalformed, "invalid patch JSON object end", err))
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return fault.New(configkit.ErrorCodeMalformed, "expected closing brace in patch JSON")
	}
	return nil
}

func checkStrictJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return malformedDocument(fault.Wrap(configkit.ErrorCodeMalformed, "invalid patch JSON value", err))
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		return checkStrictJSONObject(dec)
	case '[':
		for dec.More() {
			if err := checkStrictJSONValue(dec); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return malformedDocument(fault.Wrap(configkit.ErrorCodeMalformed, "invalid patch JSON array end", err))
		}
		if endDelim, ok := endTok.(json.Delim); !ok || endDelim != ']' {
			return fault.New(configkit.ErrorCodeMalformed, "expected closing bracket in patch JSON")
		}
		return nil
	default:
		return fault.New(configkit.ErrorCodeMalformed, "unexpected delimiter in patch JSON")
	}
}
