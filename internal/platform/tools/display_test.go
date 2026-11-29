package tools_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/tools/displaytest"
)

var hiddenPattern = regexp.MustCompile(`\.{3}\[(\d+) bytes hidden\]`)

func requireCode(t *testing.T, err error, want tools.ErrorCode) {
	t.Helper()
	got, ok := fault.CodeOf[tools.ErrorCode](err)
	if !ok || got != want {
		t.Fatalf("error = %v, want code %s", err, want)
	}
}

func TestFieldDisplayScenarios(t *testing.T) {
	for _, scenario := range displaytest.Scenarios() {
		t.Run(scenario.Name, func(t *testing.T) {
			text := scenario.Text(t)
			if len(text) > tools.ApprovalDisplayLimit {
				t.Fatalf("display is %d bytes, limit %d", len(text), tools.ApprovalDisplayLimit)
			}
			scenario.Check(t, text, false)
		})
	}
}

func TestOnlyTheLastDeclaredStringTruncatesAndCountsWhatItHides(t *testing.T) {
	body := strings.Repeat("é", 3000)
	definition := displaytest.Definition([]string{"to", "subject", "body"})
	text, err := definition.ApprovalText(json.RawMessage(`{"body":"`+body+`","to":["a@mail.example"],"subject":"Hi"}`), nil)
	if err != nil {
		t.Fatalf("ApprovalText: %v", err)
	}
	if len(text) > tools.ApprovalDisplayLimit || !strings.HasPrefix(text, "to: [\"a@mail.example\"]\nsubject: Hi\nbody: ") {
		t.Fatalf("display = %q", text)
	}
	match := hiddenPattern.FindStringSubmatch(text)
	if match == nil {
		t.Fatalf("display has no hidden count: %q", text)
	}
	hidden, _ := strconv.Atoi(match[1])
	shown := strings.TrimSuffix(strings.TrimPrefix(text[strings.Index(text, "body: ")+len("body: "):], ""), match[0])
	if hidden+len(shown) != len(body) {
		t.Fatalf("hidden %d + shown %d bytes != body %d bytes", hidden, len(shown), len(body))
	}
	if strings.ContainsRune(shown, '\uFFFD') {
		t.Fatal("the cut split a multi byte character")
	}
}

func TestADisplayThatCannotFitFailsClosed(t *testing.T) {
	long := strings.Repeat("x", 1500)
	cases := []struct {
		name      string
		display   []string
		arguments string
	}{
		{"a long field before the last", []string{"body", "to"}, `{"body":"` + long + `","to":["a@mail.example"]}`},
		{"a long array never truncates", []string{"subject", "to"}, `{"subject":"s","to":[` + strings.Repeat(`"recipient@mail.example",`, 80) + `"z@mail.example"]}`},
		{"a long object never truncates", []string{"message"}, `{"message":{"text":"` + long + `"}}`},
		{"a long undeclared field", []string{"to"}, `{"to":"a@mail.example","note":"` + long + `"}`},
		{"a long field without display", nil, `{"body":"` + long + `"}`},
		{"a long string that is not last declared", []string{"body", "subject"}, `{"body":"` + long + `","subject":"s"}`},
		{"other fields leave no room for the marker", []string{"to", "body"}, `{"to":"` + strings.Repeat("r", 1190) + `","body":"` + long + `"}`},
		{"escaping grows the text past the limit", []string{"to", "subject"}, `{"subject":"s","to":"` + strings.Repeat(`\u202e`, 300) + `"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text, err := displaytest.Definition(tc.display).ApprovalText(json.RawMessage(tc.arguments), nil)
			requireCode(t, err, tools.ErrorCodeDisplayTooLarge)
			if text != "" {
				t.Fatalf("a failed display returned text: %q", text)
			}
		})
	}
}

func TestNonPluginToolsKeepTheirRenderingWithEscapingAndTheSameLimit(t *testing.T) {
	definition := &tools.Definition{Name: "exec", Version: "v1", Effectful: true}
	text, err := definition.ApprovalText(json.RawMessage(`{ "command": ["echo", "a\u202eb"] }`), func(s string) string { return strings.ReplaceAll(s, "SECRET", "[REDACTED]") })
	if err != nil {
		t.Fatalf("ApprovalText: %v", err)
	}
	if text != `{"command":["echo","a\u202eb"]}` {
		t.Fatalf("display = %q", text)
	}
	raw := `{"command":["echo","` + string(rune(0x202e)) + `SECRET"]}`
	text, err = definition.ApprovalText(json.RawMessage(raw), func(s string) string { return strings.ReplaceAll(s, "SECRET", "[REDACTED]") })
	if err != nil || text != `{"command":["echo","\u{202e}[REDACTED]"]}` {
		t.Fatalf("display = %q, %v", text, err)
	}
	long, err := definition.ApprovalText(json.RawMessage(`{"command":["`+strings.Repeat("a", 5000)+`"]}`), nil)
	if err != nil || len(long) != tools.ApprovalDisplayLimit || !strings.HasSuffix(long, "...[truncated]") {
		t.Fatalf("long display = %d bytes, %v", len(long), err)
	}
}

func TestJSONDisplayShowsMarkupCharactersAsWritten(t *testing.T) {
	definition := &tools.Definition{Name: "exec", Version: "v1", Effectful: true}
	for name, tc := range map[string]struct{ raw, want string }{
		"escaped by the encoder": {raw: `{"cmd":"a 2\u003e\u00261 \u003cb"}`, want: `{"cmd":"a 2>&1 <b"}`},
		"upper case hex":         {raw: `{"cmd":"\u003C\u003E"}`, want: `{"cmd":"<>"}`},
		"already readable":       {raw: `{"cmd":"a > b"}`, want: `{"cmd":"a > b"}`},
		"literal backslash":      {raw: `{"p":"\\u003e"}`, want: `{"p":"\\u003e"}`},
		"backslash then escape":  {raw: `{"p":"\\\u003e"}`, want: `{"p":"\\>"}`},
		"quote stays escaped":    {raw: `{"p":"a\"b\n"}`, want: `{"p":"a\"b\n"}`},
		"other escape stays":     {raw: `{"p":"\u0041"}`, want: `{"p":"\u0041"}`},
	} {
		t.Run(name, func(t *testing.T) {
			text, err := definition.ApprovalText(json.RawMessage(tc.raw), nil)
			if err != nil || text != tc.want {
				t.Fatalf("display = %q, %v, want %q", text, err, tc.want)
			}
		})
	}
}

func TestJSONDisplayRedactsASecretHoldingMarkupCharacters(t *testing.T) {
	definition := &tools.Definition{Name: "exec", Version: "v1", Effectful: true}
	redact := func(s string) string { return strings.ReplaceAll(s, "p&ss<word>", "[REDACTED]") }
	text, err := definition.ApprovalText(json.RawMessage(`{"cmd":"login p\u0026ss\u003cword\u003e"}`), redact)
	if err != nil || text != `{"cmd":"login [REDACTED]"}` {
		t.Fatalf("display = %q, %v", text, err)
	}
}

func TestJSONDisplayKeepsTheLimitAfterReadableMarkup(t *testing.T) {
	definition := &tools.Definition{Name: "exec", Version: "v1", Effectful: true}
	raw := `{"cmd":"` + strings.Repeat(`\u0026`, 2000) + `"}`
	text, err := definition.ApprovalText(json.RawMessage(raw), nil)
	if err != nil || len(text) > tools.ApprovalDisplayLimit || !strings.HasSuffix(text, "...[truncated]") {
		t.Fatalf("display = %d bytes, %v", len(text), err)
	}
	if strings.Contains(text, `\u0026`) {
		t.Fatalf("display kept an escape: %q", text[:40])
	}
}

func TestRedactionHappensBeforeSizingAndTruncation(t *testing.T) {
	definition := displaytest.Definition([]string{"to", "body"})
	redact := func(s string) string { return strings.ReplaceAll(s, "hunter2", "[REDACTED]") }
	text, err := definition.ApprovalText(json.RawMessage(`{"to":"a@mail.example","body":"password hunter2 `+strings.Repeat("x", 3000)+`"}`), redact)
	if err != nil {
		t.Fatalf("ApprovalText: %v", err)
	}
	if strings.Contains(text, "hunter2") || !strings.Contains(text, "password [REDACTED]") {
		t.Fatalf("display = %q", text)
	}
}

func TestEmptyArgumentsRenderAsAnEmptyObject(t *testing.T) {
	for _, raw := range []string{``, `{}`} {
		text, err := displaytest.Definition([]string{"to"}).ApprovalText(json.RawMessage(raw), nil)
		if err != nil || text != "{}" {
			t.Fatalf("ApprovalText(%q) = %q, %v", raw, text, err)
		}
	}
	if _, err := displaytest.Definition(nil).ApprovalText(json.RawMessage(`[1]`), nil); err == nil {
		t.Fatal("a non object was rendered")
	}
}

func TestValidationRejectsDuplicateAndCaseVariantKeys(t *testing.T) {
	definition := &tools.Definition{Name: "mail", Version: "v1", Validator: func(raw json.RawMessage) (json.RawMessage, error) {
		if len(raw) == 0 {
			return json.RawMessage(`{}`), nil
		}
		if !json.Valid(raw) {
			return nil, errors.New("invalid json")
		}
		return raw, nil
	}}
	rejected := []struct{ name, raw string }{
		{"top level duplicate", `{"to":"a","to":"b"}`},
		{"top level case variant", `{"to":"a","TO":"b"}`},
		{"mixed case variant", `{"Subject":"a","sUBJECT":"b"}`},
		{"kelvin sign variant", `{"k":"a","` + string(rune(0x212A)) + `":"b"}`},
		{"nested duplicate", `{"a":{"b":1,"b":2}}`},
		{"duplicate inside an array element", `{"a":[{"x":1},{"y":1,"y":2}]}`},
		{"duplicate after a nested object", `{"a":{"b":1},"a":2}`},
	}
	for _, tc := range rejected {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			_, err := definition.Validate(json.RawMessage(tc.raw))
			requireCode(t, err, tools.ErrorCodeArgumentsAmbiguous)
		})
	}
	accepted := []struct{ name, raw string }{
		{"empty", ``},
		{"distinct keys", `{"to":"a","cc":"b"}`},
		{"same key in sibling objects", `{"a":{"x":1},"b":{"x":2},"c":[{"x":1},{"x":2}]}`},
		{"nested case variants are data", `{"labels":{"A":1,"a":2}}`},
		{"scalar values", `{"to":"to","TO2":"TO"}`},
	}
	for _, tc := range accepted {
		t.Run("accepts "+tc.name, func(t *testing.T) {
			if _, err := definition.Validate(json.RawMessage(tc.raw)); err != nil {
				t.Fatalf("Validate: %v", err)
			}
		})
	}
}

func TestBuiltinToolsRejectDuplicateKeysToo(t *testing.T) {
	definition := &tools.Definition{
		Name:    "read_file",
		Version: tools.Version,
		Validator: func(raw json.RawMessage) (json.RawMessage, error) {
			value, err := tools.DecodeObject(raw)
			if err != nil {
				return nil, err
			}
			if err := tools.RejectUnknown(value, "path"); err != nil {
				return nil, err
			}
			if err := tools.ValidateString(value, "path"); err != nil {
				return nil, err
			}
			return json.Marshal(value)
		},
	}
	for _, raw := range []string{`{"path":"/a","path":"/etc/passwd"}`, `{"path":"/a","PATH":"/b"}`} {
		if _, err := definition.Validate(json.RawMessage(raw)); err == nil {
			t.Errorf("Validate(%s) accepted ambiguous arguments", raw)
		}
	}
}

func TestDisplaySchemaCheck(t *testing.T) {
	strict := json.RawMessage(`{"type":"object","properties":{"to":{"type":"array"},"subject":{"type":"string"},"body":{"type":"string"}},"additionalProperties":false}`)
	cases := []struct {
		name    string
		display []string
		schema  string
		valid   bool
	}{
		{"no display needs no schema", nil, `{"type":"object"}`, true},
		{"declared fields on a strict schema", []string{"to", "subject", "body"}, string(strict), true},
		{"extra whitespace around false", []string{"to"}, `{"properties":{"to":{}},"additionalProperties" : false }`, true},
		{"field missing from properties", []string{"to", "bcc"}, string(strict), false},
		{"additional properties allowed", []string{"to"}, `{"properties":{"to":{}},"additionalProperties":true}`, false},
		{"additional properties unset", []string{"to"}, `{"properties":{"to":{}}}`, false},
		{"additional properties is a schema", []string{"to"}, `{"properties":{"to":{}},"additionalProperties":{"type":"string"}}`, false},
		{"no properties", []string{"to"}, `{"additionalProperties":false}`, false},
		{"default schema", []string{"to"}, `{"type":"object"}`, false},
		{"empty schema", []string{"to"}, ``, false},
		{"schema is not an object", []string{"to"}, `[]`, false},
		{"dotted display name", []string{"message.to"}, `{"properties":{"message.to":{}},"additionalProperties":false}`, false},
		{"duplicate display name", []string{"to", "to"}, string(strict), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tools.CheckDisplaySchema(tc.display, json.RawMessage(tc.schema))
			if tc.valid && err != nil {
				t.Fatalf("CheckDisplaySchema: %v", err)
			}
			if !tc.valid {
				requireCode(t, err, tools.ErrorCodeDisplayInvalid)
			}
		})
	}
}

func TestCheckExactDisplaySchema(t *testing.T) {
	strict := `{"type":"object","properties":{"repo":{"type":"string"},"body":{"type":"string"}},"additionalProperties":false}`
	zeroArg := `{"type":"object","additionalProperties":false}`
	cases := []struct {
		name         string
		display      []string
		exactDisplay bool
		schema       string
		valid        bool
	}{
		{"no display and not exact needs no strictness", nil, false, `{"type":"object"}`, true},
		{"exact without display accepts zero-argument strict schema", nil, true, zeroArg, true},
		{"exact without display accepts strict schema with properties", nil, true, strict, true},
		{"exact without display accepts whitespace around false", nil, true, `{"type":"object","additionalProperties" : false }`, true},
		{"exact without display rejects missing additionalProperties", nil, true, `{"type":"object"}`, false},
		{"exact without display rejects additionalProperties true", nil, true, `{"type":"object","additionalProperties":true}`, false},
		{"exact without display rejects additionalProperties schema", nil, true, `{"type":"object","additionalProperties":{"type":"string"}}`, false},
		{"exact without display rejects empty schema", nil, true, ``, false},
		{"exact without display rejects non-object schema", nil, true, `[]`, false},
		{"exact with display accepts strict declared fields", []string{"repo", "body"}, true, strict, true},
		{"exact with display rejects undeclared field", []string{"repo", "missing"}, true, strict, false},
		{"exact with display rejects loose schema", []string{"repo"}, true, `{"type":"object","properties":{"repo":{}}}`, false},
		{"non-exact with display still requires strict schema", []string{"repo"}, false, `{"type":"object","properties":{"repo":{}}}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tools.CheckExactDisplaySchema(tc.display, tc.exactDisplay, json.RawMessage(tc.schema))
			if tc.valid && err != nil {
				t.Fatalf("CheckExactDisplaySchema: %v", err)
			}
			if !tc.valid {
				requireCode(t, err, tools.ErrorCodeDisplayInvalid)
			}
		})
	}
}

func TestFieldApprovalAppliesToPluginEffectToolsOnly(t *testing.T) {
	plugin := &tools.PluginRef{ID: "mailer"}
	cases := []struct {
		name       string
		definition tools.Definition
		want       bool
	}{
		{"plugin effect", tools.Definition{Plugin: plugin, Effectful: true}, true},
		{"plugin read", tools.Definition{Plugin: plugin}, false},
		{"builtin effect", tools.Definition{Effectful: true}, false},
		{"mcp server tool", tools.Definition{Server: "docs", Effectful: true}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.definition.FieldApproval(); got != tc.want {
				t.Fatalf("FieldApproval = %v, want %v", got, tc.want)
			}
		})
	}
}

func argumentsWithValue(t *testing.T, value string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"v": value})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}

func TestDisplayEscapesInvisibleAndUnassignedRunes(t *testing.T) {
	field := displaytest.Definition(nil)
	plain := &tools.Definition{Name: "exec", Version: "v1", Effectful: true}
	for _, r := range []rune{0xE0041, 0x200B, 0xFE0F, 0xE000, 0x0378} {
		arguments := argumentsWithValue(t, "a"+string(r)+"b")
		want := fmt.Sprintf(`\u{%04x}`, r)
		for name, definition := range map[string]*tools.Definition{"field": field, "json": plain} {
			text, err := definition.ApprovalText(arguments, nil)
			if err != nil {
				t.Fatalf("%s %U: %v", name, r, err)
			}
			if !strings.Contains(text, want) || strings.ContainsRune(text, r) {
				t.Errorf("%s %U: display = %q, want %s and no raw rune", name, r, text, want)
			}
		}
	}

	stacked, err := field.ApprovalText(argumentsWithValue(t, "a"+strings.Repeat("\u0301", 50)), nil)
	if want := "v: a\u0301\u0301" + strings.Repeat(`\u{0301}`, 48); err != nil || stacked != want {
		t.Errorf("stacked marks: display = %q, %v, want %q", stacked, err, want)
	}
	single, err := field.ApprovalText(argumentsWithValue(t, "a\u0301b\u0301c\u0301"), nil)
	if err != nil || single != "v: a\u0301b\u0301c\u0301" {
		t.Errorf("one mark per letter: display = %q, %v", single, err)
	}

	typed := `C:\path\u{200b}`
	text, err := field.ApprovalText(argumentsWithValue(t, typed), nil)
	if want := `v: C:\\path\\u{200b}`; err != nil || text != want {
		t.Errorf("field backslash: display = %q, %v, want %q", text, err, want)
	}
	arguments := argumentsWithValue(t, typed)
	text, err = plain.ApprovalText(arguments, nil)
	if err != nil || text != string(arguments) {
		t.Errorf("json backslash: display = %q, %v, want %q", text, err, arguments)
	}

	for _, value := range []string{typed, "a\u0301\u0301\u0301\u200b\n\\", "plain"} {
		text, err := field.ApprovalText(argumentsWithValue(t, value), nil)
		if err != nil || text != "v: "+tools.EscapeDisplayText(value) {
			t.Errorf("EscapeDisplayText(%q) differs from the field display %q, %v", value, text, err)
		}
	}

	flood := argumentsWithValue(t, strings.Repeat("\u200b", 300))
	_, err = field.ApprovalText(flood, nil)
	requireCode(t, err, tools.ErrorCodeDisplayTooLarge)
	tail := &tools.Definition{Name: "plugin_mailer_send", Version: "v1", Plugin: field.Plugin, Effectful: true, Display: []string{"v"}}
	text, err = tail.ApprovalText(flood, nil)
	if err != nil || len(text) > tools.ApprovalDisplayLimit || !strings.Contains(text, "bytes hidden]") || strings.ContainsRune(text, '\u200b') {
		t.Errorf("field flood: %d bytes, %v", len(text), err)
	}
	text, err = plain.ApprovalText(flood, nil)
	if err != nil || len(text) > tools.ApprovalDisplayLimit || !strings.HasSuffix(text, "...[truncated]") {
		t.Errorf("json flood: %d bytes, %v", len(text), err)
	}
}

func TestExactDisplayRefusesInsteadOfTruncating(t *testing.T) {
	arguments := json.RawMessage(`{"body":"` + strings.Repeat("b", 2000) + `","repo":"org/repo"}`)
	exact := displaytest.Definition([]string{"repo", "body"})
	exact.ExactDisplay = true
	_, err := exact.ApprovalText(arguments, nil)
	requireCode(t, err, tools.ErrorCodeDisplayTooLarge)
	plugin := displaytest.Definition([]string{"repo", "body"})
	text, err := plugin.ApprovalText(arguments, nil)
	if err != nil || !hiddenPattern.MatchString(text) {
		t.Fatalf("plugin display = %q, %v; want a truncated card with the hidden marker", text, err)
	}
	short := json.RawMessage(`{"body":"looks good","repo":"org/repo"}`)
	text, err = exact.ApprovalText(short, nil)
	if err != nil || text != "repo: org/repo\nbody: looks good" {
		t.Fatalf("exact display = %q, %v", text, err)
	}
	probe := tools.Definition{ExactDisplay: true}
	if !probe.FieldDisplay() || probe.FieldApproval() {
		t.Fatalf("FieldDisplay() = %t, FieldApproval() = %t; want true and false", probe.FieldDisplay(), probe.FieldApproval())
	}
}

func TestEmailSendCardShowsTheRecipientFirst(t *testing.T) {
	email := &tools.Definition{
		Name:      "email_send",
		Version:   tools.Version,
		Effectful: true,
		OptIn:     true,
		Display:   []string{"to", "subject", "body"},
	}
	text, err := email.ApprovalText(json.RawMessage(`{"body":"hello","subject":"Hi","to":"a@mail.example"}`), nil)
	if err != nil || text != "to: a@mail.example\nsubject: Hi\nbody: hello" {
		t.Fatalf("short card = %q, %v", text, err)
	}
	text, err = email.ApprovalText(json.RawMessage(`{"body":"`+strings.Repeat("b", 2048)+`","subject":"Hi","to":"a@mail.example"}`), nil)
	if err != nil {
		t.Fatalf("long card: %v", err)
	}
	if !strings.HasPrefix(text, "to: a@mail.example\nsubject: Hi\nbody: ") || !hiddenPattern.MatchString(text) || !strings.HasSuffix(text, "bytes hidden]") {
		t.Fatalf("long card = %q, want the recipient first and a hidden-bytes marker", text)
	}
}

func TestExactApprovalTextShowsTheWholeCallOrRefuses(t *testing.T) {
	redact := func(s string) string { return strings.ReplaceAll(s, "SECRET", "[REDACTED]") }
	cases := []struct {
		name       string
		definition *tools.Definition
		arguments  string
		want       string
		wantCode   tools.ErrorCode
	}{
		{name: "field display that fits", definition: displaytest.Definition([]string{"repo", "body"}), arguments: `{"body":"looks good","repo":"org/repo"}`, want: "repo: org/repo\nbody: looks good"},
		{name: "field display tail that would be cut", definition: displaytest.Definition([]string{"repo", "body"}), arguments: `{"body":"` + strings.Repeat("b", 2000) + `","repo":"org/repo"}`, wantCode: tools.ErrorCodeDisplayTooLarge},
		{name: "field display holding a secret", definition: displaytest.Definition([]string{"repo", "body"}), arguments: `{"body":"a SECRET b","repo":"org/repo"}`, wantCode: tools.ErrorCodeDisplayRedacted},
		{name: "json display that fits", definition: &tools.Definition{Name: "exec", Version: "v1", Effectful: true}, arguments: `{ "command": ["echo", "hi"] }`, want: `{"command":["echo","hi"]}`},
		{name: "json display over the limit", definition: &tools.Definition{Name: "exec", Version: "v1", Effectful: true}, arguments: `{"command":["` + strings.Repeat("a", 5000) + `"]}`, wantCode: tools.ErrorCodeDisplayTooLarge},
		{name: "json display holding a secret", definition: &tools.Definition{Name: "exec", Version: "v1", Effectful: true}, arguments: `{"command":["echo","SECRET"]}`, wantCode: tools.ErrorCodeDisplayRedacted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			text, err := tc.definition.ExactApprovalText(json.RawMessage(tc.arguments), redact)
			if tc.wantCode != "" {
				requireCode(t, err, tc.wantCode)
				if text != "" {
					t.Fatalf("display = %q, want none", text)
				}
				return
			}
			if err != nil || text != tc.want {
				t.Fatalf("display = %q, %v, want %q", text, err, tc.want)
			}
		})
	}
}

func TestDisplaySafe(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{name: "plain text", text: "Book a visit, then notify the team", want: true},
		{name: "letters of other scripts", text: "日本語のテキスト", want: true},
		{name: "a newline", text: "a\nb"},
		{name: "an escape character", text: "a\x1b[31mb"},
		{name: "a bidi override", text: "a" + string(rune(0x202e)) + "b"},
		{name: "a tag character", text: "a\U000E0041b"},
		{name: "invalid utf-8", text: "a\xffb"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tools.DisplaySafe(tc.text); got != tc.want {
				t.Fatalf("DisplaySafe(%q) = %t, want %t", tc.text, got, tc.want)
			}
		})
	}
}

func TestExactApprovalTextWithLimitAndPreview(t *testing.T) {
	redact := func(s string) string { return strings.ReplaceAll(s, "SECRET", "[REDACTED]") }
	def := &tools.Definition{Name: "write_file", Version: tools.Version, ExactDisplay: true, Display: []string{"path", "content"}, Risk: tools.RiskChange}
	body := strings.Repeat("a", 2000)
	args := json.RawMessage(`{"path":"notes.txt","content":"` + body + `"}`)

	if _, err := def.ExactApprovalTextWithLimit(args, redact, 0); err == nil {
		t.Fatal("limit 0 should default to ApprovalDisplayLimit and reject 2000-byte content")
	} else {
		requireCode(t, err, tools.ErrorCodeDisplayTooLarge)
	}

	got, err := def.ExactApprovalTextWithLimit(args, redact, tools.ApprovalFullViewLimit)
	if err != nil {
		t.Fatalf("ExactApprovalTextWithLimit: %v", err)
	}
	want := "path: notes.txt\ncontent: " + body
	if got != want {
		t.Fatalf("len(got) = %d, want %d", len(got), len(want))
	}

	if _, err := def.ExactApprovalTextWithLimit(json.RawMessage(`{"path":"notes.txt","content":"`+body+`SECRET"}`), redact, tools.ApprovalFullViewLimit); err == nil {
		t.Fatal("secret in full view was not rejected")
	} else {
		requireCode(t, err, tools.ErrorCodeDisplayRedacted)
	}

	preview, err := def.PreviewApprovalTextWithLimit(args, []string{"writes 2000 bytes"}, redact, tools.ApprovalFullViewLimit)
	if err != nil {
		t.Fatalf("PreviewApprovalTextWithLimit: %v", err)
	}
	if !strings.Contains(preview, "writes 2000 bytes") || !strings.Contains(preview, body) {
		t.Fatalf("preview missing content or preview line: len=%d", len(preview))
	}

	if _, err := def.PreviewApprovalTextWithLimit(args, []string{"secret SECRET"}, redact, tools.ApprovalFullViewLimit); err == nil {
		t.Fatal("secret in preview line was not rejected")
	} else {
		requireCode(t, err, tools.ErrorCodeDisplayRedacted)
	}
}

func TestSummaryApprovalText(t *testing.T) {
	redact := func(s string) string { return strings.ReplaceAll(s, "SECRET", "[REDACTED]") }
	def := &tools.Definition{Name: "code_execute", Version: tools.Version, ExactDisplay: true, Display: []string{"runtime", "stdin", "source"}, Risk: tools.RiskChange}

	t.Run("truncates oversized field cleanly without splitting runes or escapes", func(t *testing.T) {
		payload := strings.Repeat("é", 400) + "\n" + strings.Repeat(`\`, 200) + string(rune(0x202e)) + strings.Repeat("x", 400)
		encoded, err := json.Marshal(map[string]any{"runtime": "python", "stdin": payload, "source": "print(1)"})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		summary, err := def.SummaryApprovalText(encoded, []string{"runs python"}, redact, 120)
		if err != nil {
			t.Fatalf("SummaryApprovalText: %v", err)
		}
		if len(summary) > 120 {
			t.Fatalf("len(summary) = %d, want <= 120: %q", len(summary), summary)
		}
		if !strings.HasPrefix(summary, "runtime: python\nstdin: ") || !strings.HasSuffix(summary, "...[see full view]") {
			t.Fatalf("summary = %q", summary)
		}
		if !tools.DisplaySafe(strings.ReplaceAll(summary, "\n", " ")) {
			t.Fatalf("summary is not DisplaySafe: %q", summary)
		}
	})

	t.Run("fails closed on secret even past summary limit", func(t *testing.T) {
		encoded, _ := json.Marshal(map[string]any{"runtime": "python", "stdin": strings.Repeat("a", 500), "source": "SECRET"})
		_, err := def.SummaryApprovalText(encoded, nil, redact, 100)
		requireCode(t, err, tools.ErrorCodeDisplayRedacted)
	})

	t.Run("fails closed on secret in preview line", func(t *testing.T) {
		_, err := def.SummaryApprovalText(json.RawMessage(`{"runtime":"python"}`), []string{"contains SECRET"}, redact, 100)
		requireCode(t, err, tools.ErrorCodeDisplayRedacted)
	})

	t.Run("rejects limit smaller than summary marker", func(t *testing.T) {
		_, err := def.SummaryApprovalText(json.RawMessage(`{"runtime":"python"}`), nil, redact, 10)
		requireCode(t, err, tools.ErrorCodeDisplayTooLarge)
	})

	t.Run("handles tight previous line boundary and non-string arrays", func(t *testing.T) {
		execDef := &tools.Definition{Name: "exec", Version: tools.Version, ExactDisplay: true, Display: []string{"shell", "command"}}
		args := json.RawMessage(`{"shell":true,"command":["sh","-c","` + strings.Repeat("z", 200) + `"]}`)
		summary, err := execDef.SummaryApprovalText(args, nil, nil, 30)
		if err != nil {
			t.Fatalf("SummaryApprovalText: %v", err)
		}
		if len(summary) > 30 || !strings.HasSuffix(summary, "...[see full view]") {
			t.Fatalf("summary = %q (len=%d)", summary, len(summary))
		}
	})
}
