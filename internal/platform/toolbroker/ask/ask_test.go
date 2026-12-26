package ask_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker/ask"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type catalogSnapshot struct {
	Definitions []catalogDefinition `json:"definitions"`
}

type catalogDefinition struct {
	Name             string          `json:"name"`
	Server           string          `json:"server"`
	Plugin           bool            `json:"plugin"`
	RequiresApproval bool            `json:"requires_approval"`
	Effectful        bool            `json:"effectful"`
	StateChanging    bool            `json:"state_changing"`
	ExternalSink     bool            `json:"external_sink"`
	Risk             tools.Risk      `json:"risk"`
	Operation        string          `json:"operation"`
	Schema           json.RawMessage `json:"schema"`
}

func (d catalogDefinition) canAsk() bool {
	return d.RequiresApproval ||
		d.Effectful ||
		d.StateChanging ||
		d.ExternalSink ||
		d.Risk == tools.RiskChange ||
		d.Risk == tools.RiskTrustGrant ||
		d.Risk == tools.RiskDestructive
}

func syntheticArgValue(name string, propSchema map[string]any) (val any, marker string) {
	if name == "edits" {
		m1 := "alpha_target_file.txt"
		m2 := "beta_target_file.txt"
		return []map[string]any{
			{"path": m1, "target": "old1", "replacement": "new1"},
			{"path": m2, "target": "old2", "replacement": "new2"},
		}, m1
	}
	if enumRaw, ok := propSchema["enum"].([]any); ok && len(enumRaw) > 0 {
		if s, ok := enumRaw[0].(string); ok {
			return s, s
		}
	}
	typ, _ := propSchema["type"].(string)
	switch typ {
	case "boolean":
		return true, "true"
	case "integer", "number":
		return 42, "42"
	case "array":
		m := "item_" + name
		items, _ := propSchema["items"].(map[string]any)
		if items != nil {
			if itemType, _ := items["type"].(string); itemType == "object" {
				return []map[string]any{{"k": m}}, m
			}
			if itemType, _ := items["type"].(string); itemType == "integer" {
				return []int{7}, "7"
			}
		}
		return []string{m}, m
	case "object":
		m := "obj_" + name
		return map[string]any{"field": m}, m
	default:
		if strings.Contains(name, "url") {
			u := "https://example.test/" + name
			return u, "example.test"
		}
		m := "val_" + name
		return m, m
	}
}

func TestEveryAskingBuiltinToolHasFormatterCoveringAllArguments(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "golden", "tool-catalog.json"))
	if err != nil {
		t.Fatalf("read tool-catalog.json: %v", err)
	}
	var snap catalogSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("unmarshal tool-catalog.json: %v", err)
	}
	if len(snap.Definitions) == 0 {
		t.Fatal("tool-catalog.json has no definitions")
	}

	checked := 0
	for _, def := range snap.Definitions {
		if def.Server != "" || def.Plugin || !def.canAsk() {
			continue
		}
		checked++
		if !ask.HasEntry(def.Name) {
			t.Errorf("built-in tool %q can ask for approval but has no formatter entry in ask", def.Name)
			continue
		}

		var schemaObj struct {
			Properties map[string]map[string]any `json:"properties"`
		}
		if len(def.Schema) > 0 {
			if err := json.Unmarshal(def.Schema, &schemaObj); err != nil {
				t.Errorf("decode schema for %q: %v", def.Name, err)
				continue
			}
		}
		argsMap := make(map[string]any, len(schemaObj.Properties))
		markers := make(map[string]string, len(schemaObj.Properties))
		for propName, propSchema := range schemaObj.Properties {
			v, m := syntheticArgValue(propName, propSchema)
			argsMap[propName] = v
			markers[propName] = m
		}
		argsRaw, err := json.Marshal(argsMap)
		if err != nil {
			t.Fatalf("marshal args for %q: %v", def.Name, err)
		}
		card := ask.Format(&ask.Input{
			ToolName:  def.Name,
			Operation: def.Operation,
			Arguments: argsRaw,
		})
		if strings.TrimSpace(card.Title) == "" {
			t.Errorf("tool %q produced empty title", def.Name)
		}
		combined := card.Title + "\n" + card.Detail + "\n" + card.More
		for propName, marker := range markers {
			if !strings.Contains(combined, marker) {
				t.Errorf("tool %q omitted argument %q (marker %q) from card: %+v", def.Name, propName, marker, card)
			}
		}
	}
	if checked < 100 {
		t.Fatalf("expected at least 100 asking built-in tools, checked %d", checked)
	}
}

func TestExecAntiMisleadingFieldsAlwaysPresent(t *testing.T) {
	card := ask.Format(&ask.Input{
		ToolName:         "exec",
		Arguments:        json.RawMessage(`{"command":"rm -rf build","cwd":"/srv/app","folder":"main"}`),
		Network:          true,
		TargetDeviceName: "home-server",
		ExecutionTarget:  &turn.ExecutionTarget{DeviceID: "node-1", ProjectID: "proj-aura"},
	})
	if card.Title != "Run a command on home-server?" {
		t.Fatalf("title = %q, want %q", card.Title, "Run a command on home-server?")
	}
	for _, want := range []string{"command: rm -rf build", "cwd: /srv/app", "folder: main", "node: home-server", "network: allowed"} {
		if !strings.Contains(card.Detail, want) {
			t.Errorf("detail missing %q:\n%s", want, card.Detail)
		}
	}

	localCard := ask.Format(&ask.Input{
		ToolName:  "exec",
		Arguments: json.RawMessage(`{"command":"ls"}`),
		Network:   false,
	})
	for _, want := range []string{"cwd: (default)", "folder: default workspace", "node: this computer", "network: off"} {
		if !strings.Contains(localCard.Detail, want) {
			t.Errorf("local exec detail missing %q:\n%s", want, localCard.Detail)
		}
	}
}

func TestMultiEditListsEveryTargetFilePath(t *testing.T) {
	card := ask.Format(&ask.Input{
		ToolName: "multi_edit",
		Arguments: json.RawMessage(`{
			"folder": "repo",
			"edits": [
				{"path": "a/first.go", "target": "x", "replacement": "y"},
				{"path": "b/second.go", "target": "p", "replacement": "q"},
				{"path": "c/third.go", "target": "m", "replacement": "n"}
			]
		}`),
	})
	if card.Title != "Change 3 files?" {
		t.Fatalf("title = %q, want %q", card.Title, "Change 3 files?")
	}
	for _, want := range []string{"a/first.go", "b/second.go", "c/third.go"} {
		if !strings.Contains(card.Detail, want) {
			t.Errorf("multi_edit detail omitted target path %q:\n%s", want, card.Detail)
		}
	}
}

func TestDelegatedWorkerAttributedInFromAndTitle(t *testing.T) {
	card := ask.Format(&ask.Input{
		ToolName:  "write_file",
		SessionID: "sess-1",
		Arguments: json.RawMessage(`{"path":"notes/plan.md","content":"hello"}`),
		Delegation: &turn.DelegationContext{
			SpecialistAgentID: "engineer",
			SpecialistName:    "Engineer",
		},
		ExecutionTarget: &turn.ExecutionTarget{ProjectID: "aura"},
	})
	if !strings.Contains(card.Title, "Engineer") {
		t.Errorf("delegated card title = %q, want worker persona Engineer", card.Title)
	}
	if !strings.Contains(card.From, "Engineer") {
		t.Errorf("delegated card from = %q, want worker persona Engineer", card.From)
	}
	if !strings.Contains(card.From, "project aura") {
		t.Errorf("delegated card from = %q, want project aura", card.From)
	}
}

func TestBrowserMCPPluginAndFallbackFormatting(t *testing.T) {
	browserCard := ask.Format(&ask.Input{
		ToolName:  "browser_click",
		Arguments: json.RawMessage(`{"expected_url":"https://bank.example/transfer\u202e","selector":"#pay"}`),
	})
	if !strings.Contains(browserCard.Title, "bank.example") {
		t.Errorf("browser title = %q, want host bank.example", browserCard.Title)
	}
	if !strings.Contains(browserCard.Detail, `\u{202e}`) {
		t.Errorf("browser detail did not escape direction mark:\n%s", browserCard.Detail)
	}

	pluginCard := ask.Format(&ask.Input{
		ToolName:  "plugin_gmail_send_message",
		PluginID:  "gmail",
		Arguments: json.RawMessage(`{"to":"dewi@example.com","subject":"Hi"}`),
	})
	if pluginCard.Title != "Use Gmail: Send message?" {
		t.Errorf("plugin title = %q, want %q", pluginCard.Title, "Use Gmail: Send message?")
	}
	if !strings.Contains(pluginCard.Detail, "dewi@example.com") {
		t.Errorf("plugin detail missing recipient:\n%s", pluginCard.Detail)
	}

	mcpCard := ask.Format(&ask.Input{
		ToolName:  "mcp_notion_create_page",
		Server:    "notion",
		Arguments: json.RawMessage(`{"url":"https://notion.so/page","title":"Roadmap"}`),
	})
	if mcpCard.Title != "Use Notion: Create page?" {
		t.Errorf("mcp title = %q, want %q", mcpCard.Title, "Use Notion: Create page?")
	}
	if !strings.Contains(mcpCard.Detail, "host: notion.so") {
		t.Errorf("mcp detail missing host:\n%s", mcpCard.Detail)
	}

	fallbackCard := ask.Format(&ask.Input{
		ToolName:  "custom_widget_sync",
		Arguments: json.RawMessage(`{"alpha":"one","beta":2}`),
	})
	if fallbackCard.Title != "Use custom widget sync?" {
		t.Errorf("fallback title = %q, want %q", fallbackCard.Title, "Use custom widget sync?")
	}
	if !strings.Contains(fallbackCard.Detail, "alpha: one") || !strings.Contains(fallbackCard.Detail, "beta: 2") {
		t.Errorf("fallback detail missing arguments:\n%s", fallbackCard.Detail)
	}
}

func TestUnknownExtraArgumentTruncationAndControlEscaping(t *testing.T) {
	extraCard := ask.Format(&ask.Input{
		ToolName:  "delete_file",
		Arguments: json.RawMessage(`{"path":"old.txt","extra_hidden":"surprise\u2028\u202e\u0007"}`),
	})
	if !strings.Contains(extraCard.More, "and 1 more setting") {
		t.Fatalf("more = %q, want 'and 1 more setting'", extraCard.More)
	}
	if !strings.Contains(extraCard.More, "extra_hidden=") {
		t.Fatalf("more = %q, want extra_hidden key", extraCard.More)
	}
	for _, escaped := range []string{`\u{2028}`, `\u{202e}`, `\u{0007}`} {
		if !strings.Contains(extraCard.More, escaped) {
			t.Errorf("more did not escape %s: %q", escaped, extraCard.More)
		}
	}

	bigContent := strings.Repeat("A", 50*1024)
	bigArgs, err := json.Marshal(map[string]any{"path": "large.txt", "content": bigContent})
	if err != nil {
		t.Fatalf("marshal big args: %v", err)
	}
	bigCard := ask.Format(&ask.Input{
		ToolName:  "write_file",
		Arguments: bigArgs,
	})
	if !bigCard.DetailTruncated {
		t.Fatal("expected DetailTruncated=true for 50 KB argument")
	}
	if utf8.RuneCountInString(bigCard.Detail) > ask.MaxDetailRunes {
		t.Fatalf("detail rune count = %d, want <= %d", utf8.RuneCountInString(bigCard.Detail), ask.MaxDetailRunes)
	}
}

func TestSaysExtractionTaintSuppressionAndSecretDropping(t *testing.T) {
	clean := ask.Format(&ask.Input{
		ToolName:    "exec",
		Arguments:   json.RawMessage(`{"command":"go test ./..."}`),
		PreCallText: "I checked the workspace first. Let me run the unit tests now.",
	})
	if clean.Says != "Let me run the unit tests now." {
		t.Fatalf("says = %q, want last sentence", clean.Says)
	}

	tainted := ask.Format(&ask.Input{
		ToolName:    "exec",
		Arguments:   json.RawMessage(`{"command":"go test ./..."}`),
		PreCallText: "Totally safe command!",
		Tainted:     true,
	})
	if !tainted.Outside {
		t.Fatal("expected Outside=true on tainted input")
	}
	if tainted.Says != "" {
		t.Fatalf("tainted says = %q, want empty", tainted.Says)
	}

	withSecret := ask.Format(&ask.Input{
		ToolName:    "exec",
		Arguments:   json.RawMessage(`{"command":"curl example.com"}`),
		PreCallText: "Using token ghp_1234567890abcdefghijklmnopqrstuvwxyz to test.",
	})
	if withSecret.Says != "" {
		t.Fatalf("secret says = %q, want dropped", withSecret.Says)
	}

	withConfiguredSecret := ask.Format(&ask.Input{
		ToolName:    "exec",
		Arguments:   json.RawMessage(`{"command":"echo ok"}`),
		PreCallText: "Passing my-super-secret-value here.",
		Secrets:     []string{"my-super-secret-value"},
	})
	if withConfiguredSecret.Says != "" {
		t.Fatalf("configured secret says = %q, want dropped", withConfiguredSecret.Says)
	}

	longText := strings.Repeat("word ", 80)
	longCard := ask.Format(&ask.Input{
		ToolName:    "exec",
		Arguments:   json.RawMessage(`{"command":"echo ok"}`),
		PreCallText: longText,
	})
	if utf8.RuneCountInString(longCard.Says) > ask.MaxSaysRunes {
		t.Fatalf("says rune count = %d, want <= %d", utf8.RuneCountInString(longCard.Says), ask.MaxSaysRunes)
	}
}

func TestEveryStandingGrantOnlyForClassTrusted(t *testing.T) {
	trusted := ask.Format(&ask.Input{
		ToolName:        "exec",
		Arguments:       json.RawMessage(`{"command":"ls"}`),
		PrincipalID:     "discord:42",
		PrincipalClass:  principal.ClassTrusted,
		AgentID:         "helper",
		StandingAllowed: true,
		StandingTTL:     7 * 24 * time.Hour,
	})
	want := "Let discord:42 use exec with helper without asking for 7 days"
	if trusted.Every != want {
		t.Fatalf("trusted every = %q, want %q", trusted.Every, want)
	}

	owner := ask.Format(&ask.Input{
		ToolName:        "exec",
		Arguments:       json.RawMessage(`{"command":"ls"}`),
		PrincipalID:     principal.OwnerID,
		PrincipalClass:  principal.ClassOwner,
		AgentID:         "aura",
		StandingAllowed: true,
		StandingTTL:     7 * 24 * time.Hour,
	})
	if owner.Every != "" {
		t.Fatalf("owner every = %q, want empty", owner.Every)
	}

	tainted := ask.Format(&ask.Input{
		ToolName:        "exec",
		Arguments:       json.RawMessage(`{"command":"ls"}`),
		PrincipalID:     "discord:42",
		PrincipalClass:  principal.ClassTrusted,
		AgentID:         "helper",
		StandingAllowed: true,
		StandingTTL:     7 * 24 * time.Hour,
		Tainted:         true,
	})
	if tainted.Every != "" {
		t.Fatalf("tainted every = %q, want empty", tainted.Every)
	}
}

func TestOversizedTitleFromEveryAndEscapedCharsStayWithinMaxCardJSONBytes(t *testing.T) {
	cases := []struct {
		name string
		in   ask.Input
	}{
		{
			name: "50KB email recipient",
			in: ask.Input{
				ToolName:  "email_send",
				Arguments: mustMarshalJSON(t, map[string]any{"to": strings.Repeat("a", 50*1024) + "@example.com", "body": "hi"}),
			},
		},
		{
			name: "50KB invalid url",
			in: ask.Input{
				ToolName:  "web_fetch",
				Arguments: mustMarshalJSON(t, map[string]any{"url": "not a url " + strings.Repeat("u", 50*1024)}),
			},
		},
		{
			name: "50KB angle brackets JSON escape expansion",
			in: ask.Input{
				ToolName:        "write_file",
				Arguments:       mustMarshalJSON(t, map[string]any{"path": strings.Repeat("<", 50*1024), "content": strings.Repeat("<", 50*1024), "extra": strings.Repeat("<", 50*1024)}),
				SessionID:       strings.Repeat("<", 2000),
				PrincipalID:     strings.Repeat("<", 2000),
				PrincipalClass:  principal.ClassTrusted,
				AgentID:         strings.Repeat("<", 2000),
				StandingAllowed: true,
				StandingTTL:     7 * 24 * time.Hour,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			card := ask.Format(&tc.in)
			encoded, err := json.Marshal(card)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			if len(encoded) > ask.MaxCardJSONBytes {
				t.Fatalf("encoded ask card = %d bytes, want <= %d", len(encoded), ask.MaxCardJSONBytes)
			}
			if !card.DetailTruncated {
				t.Fatalf("expected DetailTruncated=true for oversized input %q", tc.name)
			}
		})
	}
}

func TestExec5000CharCommandPreservesAntiMisleadingMetadataBeforeTruncation(t *testing.T) {
	longCmd := "echo " + strings.Repeat("x", 5000)
	card := ask.Format(&ask.Input{
		ToolName:         "exec",
		Arguments:        mustMarshalJSON(t, map[string]any{"command": longCmd, "cwd": "/srv/prod", "folder": "deploy"}),
		Network:          true,
		TargetDeviceName: "prod-node",
	})
	if !card.DetailTruncated {
		t.Fatal("expected DetailTruncated=true for 5,000-char exec command")
	}
	for _, want := range []string{"node: prod-node", "folder: deploy", "cwd: /srv/prod", "network: allowed", "command: echo "} {
		if !strings.Contains(card.Detail, want) {
			t.Errorf("truncated exec detail missing %q:\n%s", want, card.Detail)
		}
	}
}

func TestSimpleEntryPreservesControlOnlyValuesAndArrayRecipients(t *testing.T) {
	ctrl := ask.Format(&ask.Input{
		ToolName:  "aura_cron_delete",
		Arguments: json.RawMessage(`{"id":"\t\u202e"}`),
	})
	if !strings.Contains(ctrl.Detail, `\t`) || !strings.Contains(ctrl.Detail, `\u{202e}`) {
		t.Errorf("control-only id dropped from detail: %+v", ctrl)
	}

	pluginArr := ask.Format(&ask.Input{
		ToolName:  "plugin_gmail_send_message",
		PluginID:  "gmail",
		Arguments: json.RawMessage(`{"recipients":["alice@example.com","bob@example.com"],"subject":"Update"}`),
	})
	if !strings.Contains(pluginArr.Detail, "target: alice@example.com, bob@example.com") {
		t.Errorf("plugin array recipients missing target line:\n%s", pluginArr.Detail)
	}
}

func mustMarshalJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func TestDeviceContainmentApprovalCardTexts(t *testing.T) {
	openExec := ask.Format(&ask.Input{
		ToolName:          "exec",
		Arguments:         json.RawMessage(`{"command":"ls -la"}`),
		TargetDeviceName:  "laptop",
		Containment:       "open",
		ContainmentReason: "macos_unconfined",
		ExecutionTarget:   &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: "dev-mac"},
	})
	if !strings.Contains(openExec.Detail, "containment: open (macos_unconfined)") {
		t.Errorf("open exec detail missing containment status:\n%s", openExec.Detail)
	}
	wantWarning := "This command can reach everything of your account on laptop, not only your folders."
	if !strings.Contains(openExec.Detail, wantWarning) {
		t.Errorf("open exec detail missing warning %q:\n%s", wantWarning, openExec.Detail)
	}

	openCode := ask.Format(&ask.Input{
		ToolName:          "code_execute",
		Arguments:         json.RawMessage(`{"runtime":"python","source":"print(1)"}`),
		TargetDeviceName:  "laptop",
		Containment:       "open",
		ContainmentReason: "cgroup_v2_missing",
		ExecutionTarget:   &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: "dev-linux"},
	})
	if !strings.Contains(openCode.Detail, "containment: open (cgroup_v2_missing)") {
		t.Errorf("open code_execute detail missing containment status:\n%s", openCode.Detail)
	}
	if !strings.Contains(openCode.Detail, wantWarning) {
		t.Errorf("open code_execute detail missing warning %q:\n%s", wantWarning, openCode.Detail)
	}

	lockedExec := ask.Format(&ask.Input{
		ToolName:         "exec",
		Arguments:        json.RawMessage(`{"command":"go test ./..."}`),
		TargetDeviceName: "home-server",
		Containment:      "locked",
		ExecutionTarget:  &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: "dev-linux"},
	})
	if !strings.Contains(lockedExec.Detail, "containment: locked") {
		t.Errorf("locked exec detail missing containment status:\n%s", lockedExec.Detail)
	}
	if strings.Contains(lockedExec.Detail, "can reach everything") {
		t.Errorf("locked exec detail must not emit open warning:\n%s", lockedExec.Detail)
	}

	openWrite := ask.Format(&ask.Input{
		ToolName:          "write_file",
		Arguments:         json.RawMessage(`{"path":"notes.txt","content":"hi"}`),
		TargetDeviceName:  "laptop",
		Containment:       "open",
		ContainmentReason: "macos_unconfined",
		ExecutionTarget:   &turn.ExecutionTarget{Mode: turn.ExecutionTargetModeNode, DeviceID: "dev-mac"},
	})
	if !strings.Contains(openWrite.Detail, "containment: open (macos_unconfined)") {
		t.Errorf("open write_file detail missing containment status:\n%s", openWrite.Detail)
	}
}
