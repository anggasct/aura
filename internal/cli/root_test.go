package cli

import (
	"slices"
	"testing"

	"github.com/spf13/cobra"
)

func TestRootCommandMountsEverySubcommand(t *testing.T) {
	root := NewRootCommand()

	wantTop := []string{
		"agents", "ambient", "apikey", "approvals", "archive", "attachments", "automation", "avatar", "backup", "benchmarks", "bindings", "bot", "broadcast", "browser", "canvas", "center", "chat", "children", "config", "constitution", "cron", "delegation", "desktop", "devices", "diagnostics", "doctor",
		"effects", "estate", "evals", "exec", "federation", "goals", "grants", "handoff", "home", "hooks", "images", "improve", "interpreter", "kb", "limitations", "limits", "mcp", "meetings", "memory", "mesh",
		"models", "node", "nodes", "owner", "pairing", "persona", "plan", "plugin", "principal", "privacy", "proactive", "profile", "projects", "purchases", "reminder", "resume", "reviewer", "safety",
		"secrets", "security", "server", "sessions", "setup", "skills", "staff", "status", "stop", "storage", "sync", "talk", "telephony", "todo", "update", "usage", "version", "views", "voice", "web", "workflow", "workspace",
	}

	gotByName := map[string]*cobra.Command{}
	var gotTop []string
	for _, sub := range root.Commands() {
		if sub.Hidden {
			continue
		}
		gotByName[sub.Name()] = sub
		gotTop = append(gotTop, sub.Name())
	}
	slices.Sort(gotTop)
	if !slices.Equal(gotTop, wantTop) {
		t.Fatalf("top-level commands = %v, want %v", gotTop, wantTop)
	}

	wantSubs := map[string][]string{
		"agents":       {"list", "show"},
		"ambient":      {"actuate", "actuate-critical", "nodes-approve", "nodes-list", "nodes-revoke", "rules-list", "rules-upsert"},
		"apikey":       {"create", "list", "revoke"},
		"approvals":    {"list", "resolve", "show"},
		"archive":      {"export", "forget", "import", "rebuild-indices", "rewrap", "verify"},
		"mesh":         {"failover", "peers-approve", "peers-list", "peers-revoke", "status", "sync-now"},
		"attachments":  {"list", "read", "send"},
		"automation":   {"draft", "starts"},
		"avatar":       {"clear", "get", "list-presets", "record-consent", "revoke-consent", "set"},
		"backup":       {"create", "list", "restore", "verify"},
		"benchmarks":   {"activate", "capture", "compare", "list", "retire", "run", "show"},
		"bindings":     {"explain"},
		"bot":          {"test", "use-version"},
		"broadcast":    {"notify", "reconcile", "status"},
		"browser":      {"close", "install", "remove", "status"},
		"canvas":       {"dismiss", "interact", "list", "present", "present-a2ui", "present-mcp-app", "update"},
		"center":       {"cancel", "log", "status", "steer"},
		"children":     {"cancel", "diff", "discard", "list", "merge", "show"},
		"config":       {"check", "export", "init", "inspect", "rollback", "schema"},
		"constitution": {"estate-checkin", "estate-configure", "estate-recover", "halt", "resume", "set", "show", "trust-promote", "trust-status"},
		"cron":         {"add", "confirm", "delete", "list", "pause", "resume", "run-now", "runs", "test", "update"},
		"delegation":   {"grant-issue", "grants-list", "receipt-verify", "receipts-list", "revoke"},
		"desktop":      {"act-batch", "audit", "commit", "inspect", "navigate", "panic-all", "policy", "screenshot", "session", "skill", "type", "type-secret"},
		"devices":      {"grant", "list", "pair", "rename", "revoke", "status"},
		"diagnostics":  {"errors", "prune", "resolve"},
		"effects":      {"approve", "list", "mark", "prune", "reconcile", "retry"},
		"estate":       {"open"},
		"evals":        {"activate", "compare", "list", "propose", "results", "retire", "run", "show", "update"},
		"exec":         {"allow-add", "allow-list", "allow-revoke", "jobs-list", "jobs-status"},
		"federation":   {"peers-add", "peers-approve", "peers-list", "peers-revoke", "tasks-cancel", "tasks-list"},
		"goals":        {"answer", "approve", "cancel", "check", "create", "edit", "list", "pause", "plan", "resume", "show"},
		"grants":       {"list", "revoke"},
		"handoff":      {"list", "release", "reply"},
		"home":         {"actuate", "connect", "devices-allow", "devices-revoke", "devices-sync", "disconnect", "list", "rules-delete", "rules-list", "rules-upsert", "security-actuate", "status"},
		"hooks":        {"list", "test"},
		"images":       {"edit", "generate", "list", "show"},
		"improve":      {"control", "decide", "list", "run", "runs", "show", "status", "undo", "zone"},
		"interpreter":  {"install", "list", "remove"},
		"kb":           {"add", "check", "embed", "folder", "list", "rebuild", "refresh", "remove", "show", "trust", "unembed", "untrust"},
		"limitations":  {"add", "list", "promote-eval", "show", "summary", "triage"},
		"limits":       {"understand"},
		"mcp":          {"list", "serve", "trust"},
		"meetings":     {"ask", "erase", "extend", "followup-apply", "followup-send", "get", "list", "notes-edit", "pause", "resume", "search", "start", "stop", "transcript"},
		"memory":       {"consolidate", "forget", "graph-rebuild", "graph-search", "inspect", "playbooks-approve", "playbooks-list", "playbooks-retire", "purge", "search"},
		"models":       {"circuit-reset", "circuits", "routes"},
		"owner":        {"rekey", "whoami"},
		"pairing":      {"approve", "clear-pending", "deny", "list", "revoke"},
		"persona":      {"eval", "eval-results", "list"},
		"plan":         {"approve", "cancel", "execute", "reject", "show", "start"},
		"plugin":       {"approve", "disable", "install", "list", "login", "logout", "reload", "remove", "review", "search"},
		"principal":    {"forget", "list", "show"},
		"privacy":      {"status", "test-scrub"},
		"proactive":    {"budget", "configure", "run", "runs", "status", "suppress", "trigger-add", "trigger-list", "trigger-update"},
		"profile":      {"accept", "consolidate", "date", "entities", "forget", "list", "query", "reject", "review", "set", "show", "timeline"},
		"projects":     {"add", "archive", "folder", "list", "remove", "update"},
		"reminder":     {"add"},
		"reviewer":     {"decisions", "digest", "pause", "resume", "rule", "status", "suggestion", "suggestions"},
		"secrets":      {"rotate-kek", "shred-legacy"},
		"security":     {"approval", "reset", "sandbox", "status"},
		"sessions":     {"compact", "export", "fork", "mode", "replay", "rewind", "transcript"},
		"setup":        {"link"},
		"skills":       {"accept", "create", "disable", "doctor", "install", "list", "reject", "review", "search", "show", "validate"},
		"staff":        {"answer", "cancel", "extend", "finish", "list", "message", "retry", "show", "specialists"},
		"storage":      {"backup", "checkpoint", "drill", "gc", "reconcile", "restore", "upgrade", "verify"},
		"sync":         {"doctor", "run", "status"},
		"talk":         {"configure", "sessions", "status"},
		"telephony":    {"call-outbound", "call-owner", "calls", "configure", "hangup", "status", "takeover", "transcript"},
		"todo":         {"clear", "show"},
		"usage":        {"entries", "prices", "reconcile", "status", "summary"},
		"views":        {"confirm", "delete", "get", "keep", "list", "renew", "update"},
		"voice":        {"configure", "join", "leave", "speak", "status", "transcribe"},
		"web":          {"login"},
		"workflow":     {"approve", "cancel", "definitions", "inspect", "proposal", "proposals", "runs", "save-proposal", "save-routine", "signal", "start", "validate"},
		"workspace":    {"untaint"},
	}

	for parentName, wantChildren := range wantSubs {
		parent := gotByName[parentName]
		if parent == nil {
			t.Fatalf("missing top-level command %q", parentName)
		}
		var gotChildren []string
		for _, child := range parent.Commands() {
			if child.Hidden {
				continue
			}
			gotChildren = append(gotChildren, child.Name())
		}
		slices.Sort(gotChildren)
		if !slices.Equal(gotChildren, wantChildren) {
			t.Errorf("%s subcommands = %v, want %v", parentName, gotChildren, wantChildren)
		}
	}

	kbCmd := gotByName["kb"]
	var folderCmd *cobra.Command
	for _, child := range kbCmd.Commands() {
		if child.Name() == "folder" {
			folderCmd = child
			break
		}
	}
	if folderCmd == nil {
		t.Fatal("missing kb folder subcommand")
	}
	var gotFolderChildren []string
	for _, child := range folderCmd.Commands() {
		if child.Hidden {
			continue
		}
		gotFolderChildren = append(gotFolderChildren, child.Name())
	}
	slices.Sort(gotFolderChildren)
	wantFolderChildren := []string{"add", "list", "remove", "sync"}
	if !slices.Equal(gotFolderChildren, wantFolderChildren) {
		t.Errorf("kb folder subcommands = %v, want %v", gotFolderChildren, wantFolderChildren)
	}
}
