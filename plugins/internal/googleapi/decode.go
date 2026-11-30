package googleapi

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

const maxJSONDepth = 32

func DecodeArguments(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		trimmed = []byte(`{}`)
	}
	if err := inspectRootObject(trimmed); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return Fail(CodeInvalidArguments)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return Fail(CodeInvalidArguments)
	}
	return nil
}

func inspectRootObject(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return Fail(CodeInvalidArguments)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return Fail(CodeInvalidArguments)
	}
	if err := inspectObjectBody(dec, 1); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return Fail(CodeInvalidArguments)
	}
	return nil
}

func inspectObjectBody(dec *json.Decoder, depth int) error {
	if depth > maxJSONDepth {
		return Fail(CodeInvalidArguments)
	}
	var seenKeys []string
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return Fail(CodeInvalidArguments)
		}
		key, ok := keyTok.(string)
		if !ok || !isASCIIKey(key) {
			return Fail(CodeInvalidArguments)
		}
		for _, prev := range seenKeys {
			if prev == key || strings.EqualFold(prev, key) {
				return Fail(CodeInvalidArguments)
			}
		}
		seenKeys = append(seenKeys, key)
		if err := inspectValue(dec, depth+1); err != nil {
			return err
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return Fail(CodeInvalidArguments)
	}
	if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
		return Fail(CodeInvalidArguments)
	}
	return nil
}

func isASCIIKey(key string) bool {
	for i := range len(key) {
		if key[i] > 0x7F {
			return false
		}
	}
	return true
}

func inspectValue(dec *json.Decoder, depth int) error {
	if depth > maxJSONDepth {
		return Fail(CodeInvalidArguments)
	}
	tok, err := dec.Token()
	if err != nil {
		return Fail(CodeInvalidArguments)
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		return inspectObjectBody(dec, depth)
	case '[':
		for dec.More() {
			if err := inspectValue(dec, depth+1); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return Fail(CodeInvalidArguments)
		}
		if endDelim, ok := endTok.(json.Delim); !ok || endDelim != ']' {
			return Fail(CodeInvalidArguments)
		}
		return nil
	default:
		return Fail(CodeInvalidArguments)
	}
}
