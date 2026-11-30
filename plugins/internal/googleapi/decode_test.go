package googleapi

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/anggasct/aura/internal/modules/plugin/wire"
)

func assertCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want %s", want)
	}
	var coder wire.Coder
	if !errors.As(err, &coder) || coder.ErrorCode() != want {
		t.Fatalf("error = %v, want code %s", err, want)
	}
}

func TestDecodeArguments(t *testing.T) {
	type sample struct {
		Name   string `json:"name"`
		Nested struct {
			Value int `json:"value"`
		} `json:"nested"`
	}

	t.Run("valid object and empty input", func(t *testing.T) {
		var dst sample
		if err := DecodeArguments(json.RawMessage(`{"name":"ok","nested":{"value":7}}`), &dst); err != nil {
			t.Fatalf("DecodeArguments: %v", err)
		}
		if dst.Name != "ok" || dst.Nested.Value != 7 {
			t.Fatalf("dst = %+v", dst)
		}
		var empty sample
		if err := DecodeArguments(nil, &empty); err != nil {
			t.Fatalf("DecodeArguments(nil): %v", err)
		}
	})

	cases := []struct {
		name string
		raw  string
	}{
		{"duplicate key", `{"name":"a","name":"b"}`},
		{"case-colliding key", `{"name":"a","Name":"b"}`},
		{"unicode long-s smuggling", `{"\u017fname":"a"}`},
		{"unicode kelvin-k smuggling", `{"\u212aey":"a"}`},
		{"nested duplicate key", `{"nested":{"value":1,"value":2}}`},
		{"nested case-colliding key", `{"nested":{"value":1,"VALUE":2}}`},
		{"unknown field", `{"name":"a","extra":1}`},
		{"non-object array", `["a"]`},
		{"non-object string", `"hello"`},
		{"trailing token", `{"name":"a"}{}`},
		{"invalid json", `{"name":`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var dst sample
			assertCode(t, DecodeArguments(json.RawMessage(tc.raw), &dst), CodeInvalidArguments)
		})
	}
}
