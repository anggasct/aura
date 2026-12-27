package shellexec

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	ScopedGrantPrefix   = "exec:prefix:"
	maxPatternBytes     = 60
	maxPipelineCommands = 16
)

var patternTokenRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:+-]{0,29}$`)

var builtinSafeSingleCommands = map[string]bool{
	"basename":  true,
	"cat":       true,
	"cut":       true,
	"date":      true,
	"diff":      true,
	"dirname":   true,
	"echo":      true,
	"false":     true,
	"find":      true,
	"grep":      true,
	"head":      true,
	"ls":        true,
	"md5sum":    true,
	"pwd":       true,
	"realpath":  true,
	"rg":        true,
	"sha256sum": true,
	"stat":      true,
	"tail":      true,
	"tr":        true,
	"true":      true,
	"uname":     true,
	"wc":        true,
	"which":     true,
}

var builtinSafeTwoTokenCommands = map[string]bool{
	"git branch":    true,
	"git describe":  true,
	"git diff":      true,
	"git log":       true,
	"git ls-files":  true,
	"git rev-parse": true,
	"git show":      true,
	"git status":    true,
	"go env":        true,
	"go list":       true,
	"go version":    true,
}

var subcommandCLIs = map[string]bool{
	"aura":      true,
	"bazel":     true,
	"bun":       true,
	"bundle":    true,
	"cargo":     true,
	"composer":  true,
	"docker":    true,
	"dotnet":    true,
	"gh":        true,
	"git":       true,
	"go":        true,
	"gradle":    true,
	"helm":      true,
	"just":      true,
	"kubectl":   true,
	"make":      true,
	"mix":       true,
	"mvn":       true,
	"npm":       true,
	"pip":       true,
	"pip3":      true,
	"pnpm":      true,
	"poetry":    true,
	"terraform": true,
	"tofu":      true,
	"uv":        true,
	"yarn":      true,
}

var versionedInterpreterRE = regexp.MustCompile(`^(python|perl|ruby|php|lua)\d[0-9.]*$`)

var forbiddenFirstTokens = map[string]bool{
	"alias":   true,
	"awk":     true,
	"bash":    true,
	"builtin": true,
	"bunx":    true,
	"busybox": true,
	"bwrap":   true,
	"chroot":  true,
	"command": true,
	"csh":     true,
	"dash":    true,
	"deno":    true,
	"doas":    true,
	"env":     true,
	"eval":    true,
	"exec":    true,
	"export":  true,
	"fish":    true,
	"flock":   true,
	"gawk":    true,
	"ionice":  true,
	"ksh":     true,
	"lua":     true,
	"mawk":    true,
	"nawk":    true,
	"nc":      true,
	"netcat":  true,
	"nice":    true,
	"node":    true,
	"nodejs":  true,
	"nohup":   true,
	"npx":     true,
	"nsenter": true,
	"perl":    true,
	"php":     true,
	"pkexec":  true,
	"pnpx":    true,
	"python":  true,
	"python3": true,
	"rsh":     true,
	"ruby":    true,
	"runuser": true,
	"scp":     true,
	"sed":     true,
	"set":     true,
	"setsid":  true,
	"sftp":    true,
	"sh":      true,
	"source":  true,
	"ssh":     true,
	"stdbuf":  true,
	"su":      true,
	"sudo":    true,
	"taskset": true,
	"telnet":  true,
	"time":    true,
	"timeout": true,
	"trap":    true,
	"unshare": true,
	"xargs":   true,
	"zsh":     true,
}

func isForbiddenFirstToken(tok string) bool {
	return forbiddenFirstTokens[tok] || versionedInterpreterRE.MatchString(tok)
}

var forbiddenTwoTokenPatterns = map[string]bool{
	"git branch":   true,
	"git checkout": true,
	"git clean":    true,
	"git clone":    true,
	"git fetch":    true,
	"git merge":    true,
	"git pull":     true,
	"git push":     true,
	"git rebase":   true,
	"git reset":    true,
}

var allowedExecDirPrefixes = []string{"/usr/bin/", "/bin/", "/usr/local/bin/"}

type parsedCommand struct {
	name              string
	args              []string
	hasBareOrFlagGlob bool
}

type PolicyDecision struct {
	AutoOnTainted    bool
	AutoOnClean      bool
	OwnerRuleMatched bool
	GrantKey         string
	GrantLabel       string
}

func BuiltinSafePatterns() []string {
	patterns := make([]string, 0, len(builtinSafeSingleCommands)+len(builtinSafeTwoTokenCommands))
	for k := range builtinSafeSingleCommands {
		patterns = append(patterns, k)
	}
	for k := range builtinSafeTwoTokenCommands {
		patterns = append(patterns, k)
	}
	slices.Sort(patterns)
	return patterns
}

func normalizePatternWhitespace(raw string) string {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) > 0 && fields[len(fields)-1] == "*" {
		fields = fields[:len(fields)-1]
	}
	return strings.Join(fields, " ")
}

func ValidatePattern(raw string) (canonical, label string, err error) {
	canonical = normalizePatternWhitespace(raw)
	if canonical == "" || len(canonical) > maxPatternBytes {
		return "", "", fault.New(ErrorCodeAllowInvalidPattern, "pattern must be 1 to 60 characters")
	}
	parts := strings.Split(canonical, " ")
	if len(parts) < 1 || len(parts) > 2 {
		return "", "", fault.New(ErrorCodeAllowInvalidPattern, "pattern must be 1 or 2 tokens")
	}
	for _, part := range parts {
		if !patternTokenRE.MatchString(part) {
			return "", "", fault.New(ErrorCodeAllowInvalidPattern, "pattern contains invalid characters")
		}
	}
	first := parts[0]
	if isForbiddenFirstToken(first) {
		return "", "", fault.New(ErrorCodeAllowInvalidPattern, "command is forbidden from auto-approve rules")
	}
	if subcommandCLIs[first] && len(parts) != 2 {
		return "", "", fault.New(ErrorCodeAllowInvalidPattern, "subcommand CLI rules must include a subcommand token")
	}
	if len(parts) == 2 && forbiddenTwoTokenPatterns[canonical] {
		return "", "", fault.New(ErrorCodeAllowInvalidPattern, "subcommand is forbidden from auto-approve rules")
	}
	return canonical, canonical + " *", nil
}

func PatternFromScopedGrantKey(key string) (string, bool) {
	if !strings.HasPrefix(key, ScopedGrantPrefix) {
		return "", false
	}
	canonical, _, err := ValidatePattern(strings.TrimPrefix(key, ScopedGrantPrefix))
	if err != nil {
		return "", false
	}
	return canonical, true
}

func EvaluateInvocation(command []string, shell bool, ownerRules []AllowRule, gitConfigTainted bool) PolicyDecision {
	if len(command) == 0 || remoteCommandLine(command) {
		return PolicyDecision{}
	}
	cmds, ok := parseInvocation(command, shell)
	if !ok || len(cmds) == 0 {
		return PolicyDecision{}
	}

	activeSet := make(map[string]struct{}, len(ownerRules))
	for i := range ownerRules {
		activeSet[ownerRules[i].Pattern] = struct{}{}
	}

	allReadOnly := true
	allAllowed := true
	var uncovered []parsedCommand

	for _, cmd := range cmds {
		if gitConfigTainted && cmd.name == "git" {
			return PolicyDecision{}
		}
		if hasDangerousFlags(cmd) {
			return PolicyDecision{}
		}
		isReadOnly := isBuiltinSafeReadOnly(cmd, gitConfigTainted)
		if isReadOnly {
			continue
		}
		allReadOnly = false
		if matchesOwnerRule(cmd, activeSet) {
			continue
		}
		allAllowed = false
		uncovered = append(uncovered, cmd)
	}

	if allReadOnly {
		return PolicyDecision{AutoOnTainted: true, AutoOnClean: true}
	}
	if allAllowed {
		return PolicyDecision{AutoOnClean: true, OwnerRuleMatched: true}
	}

	suggested, label, ok := suggestCommonPattern(uncovered)
	if !ok {
		return PolicyDecision{}
	}
	return PolicyDecision{
		GrantKey:   ScopedGrantPrefix + suggested,
		GrantLabel: label,
	}
}

func parseInvocation(command []string, shell bool) ([]parsedCommand, bool) {
	if !shell {
		name, ok := cleanCommandName(command[0])
		if !ok {
			return nil, false
		}
		return []parsedCommand{{name: name, args: slices.Clone(command[1:])}}, true
	}
	line := strings.Join(command, " ")
	if strings.ContainsAny(line, "\r\x00") {
		return nil, false
	}
	parser := syntax.NewParser(syntax.Variant(syntax.LangPOSIX))
	file, err := parser.Parse(strings.NewReader(line), "")
	if err != nil || len(file.Stmts) != 1 {
		return nil, false
	}
	var cmds []parsedCommand
	if !collectStmtCommands(file.Stmts[0], &cmds) {
		return nil, false
	}
	if len(cmds) == 0 || len(cmds) > maxPipelineCommands {
		return nil, false
	}
	return cmds, true
}

func cleanCommandName(raw string) (string, bool) {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n\\\x00") {
		return "", false
	}
	if !strings.Contains(raw, "/") {
		return raw, true
	}
	clean := filepath.Clean(raw)
	if clean != raw {
		return "", false
	}
	for _, prefix := range allowedExecDirPrefixes {
		if strings.HasPrefix(clean, prefix) && !strings.Contains(strings.TrimPrefix(clean, prefix), "/") {
			return filepath.Base(clean), true
		}
	}
	return "", false
}

func collectStmtCommands(stmt *syntax.Stmt, out *[]parsedCommand) bool {
	if stmt == nil || stmt.Cmd == nil || stmt.Background || stmt.Coprocess || stmt.Negated {
		return false
	}
	if !redirsSafe(stmt.Redirs) {
		return false
	}
	switch node := stmt.Cmd.(type) {
	case *syntax.CallExpr:
		if len(node.Assigns) > 0 || len(node.Args) == 0 {
			return false
		}
		if len(*out) >= maxPipelineCommands {
			return false
		}
		words := make([]string, 0, len(node.Args))
		hasBareOrFlagGlob := false
		for idx, w := range node.Args {
			val, hasGlob, ok := evalStaticWord(w)
			if !ok {
				return false
			}
			if idx == 0 && hasGlob {
				return false
			}
			if idx > 0 && isBareOrFlagGlob(val, hasGlob) {
				hasBareOrFlagGlob = true
			}
			words = append(words, val)
		}
		name, ok := cleanCommandName(words[0])
		if !ok {
			return false
		}
		*out = append(*out, parsedCommand{name: name, args: words[1:], hasBareOrFlagGlob: hasBareOrFlagGlob})
		return true
	case *syntax.BinaryCmd:
		if node.Op != syntax.Pipe && node.Op != syntax.AndStmt && node.Op != syntax.OrStmt {
			return false
		}
		return collectStmtCommands(node.X, out) && collectStmtCommands(node.Y, out)
	default:
		return false
	}
}

func isBareOrFlagGlob(val string, hasUnquotedGlob bool) bool {
	if !hasUnquotedGlob {
		return false
	}
	if val == "" {
		return true
	}
	switch val[0] {
	case '-', '*', '?', '[':
		return true
	default:
		return false
	}
}

func redirsSafe(redirs []*syntax.Redirect) bool {
	for _, r := range redirs {
		if r == nil || r.Op != syntax.DplOut || r.N == nil || r.N.Value != "2" {
			return false
		}
		target, hasGlob, ok := evalStaticWord(r.Word)
		if !ok || hasGlob || target != "1" {
			return false
		}
	}
	return true
}

func evalStaticWord(word *syntax.Word) (value string, hasUnquotedGlob, ok bool) {
	if word == nil || len(word.Parts) == 0 {
		return "", false, false
	}
	var b strings.Builder
	for _, part := range word.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			if strings.ContainsAny(p.Value, "\\~") {
				return "", false, false
			}
			if strings.ContainsAny(p.Value, "*?[") {
				hasUnquotedGlob = true
			}
			b.WriteString(p.Value)
		case *syntax.SglQuoted:
			if p.Dollar {
				return "", false, false
			}
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			if p.Dollar {
				return "", false, false
			}
			for _, inner := range p.Parts {
				lit, isLit := inner.(*syntax.Lit)
				if !isLit || strings.Contains(lit.Value, "\\") {
					return "", false, false
				}
				b.WriteString(lit.Value)
			}
		default:
			return "", false, false
		}
	}
	return b.String(), hasUnquotedGlob, true
}

func hasDangerousFlags(cmd parsedCommand) bool {
	switch cmd.name {
	case "git":
		return cmd.hasBareOrFlagGlob || hasDangerousGitFlags(cmd.args)
	case "go":
		return cmd.hasBareOrFlagGlob || hasDangerousGoFlags(cmd.args)
	case "find":
		return cmd.hasBareOrFlagGlob || hasDangerousFindFlags(cmd.args)
	case "rg", "grep":
		return cmd.hasBareOrFlagGlob || hasDangerousGrepFlags(cmd.args)
	default:
		return false
	}
}

func hasDangerousGitFlags(args []string) bool {
	isBranch := len(args) > 0 && args[0] == "branch"
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "-c" || strings.HasPrefix(arg, "-c=") || (len(arg) > 2 && strings.HasPrefix(arg, "-c")) ||
			arg == "-C" || strings.HasPrefix(arg, "-C=") || (len(arg) > 2 && strings.HasPrefix(arg, "-C")) ||
			arg == "-p" ||
			arg == "-o" || (len(arg) > 2 && strings.HasPrefix(arg, "-o")) ||
			arg == "-x" || (len(arg) > 2 && strings.HasPrefix(arg, "-x")) {
			return true
		}
		for _, bad := range []string{
			"--config-env", "--exec-path", "--git-dir", "--work-tree", "--namespace",
			"--super-prefix", "--upload-pack", "--receive-pack", "--ext-diff", "--textconv",
			"--output", "--exec", "--paginate", "--no-replace-objects",
		} {
			if arg == bad || strings.HasPrefix(arg, bad+"=") {
				return true
			}
		}
		if isBranch {
			switch arg {
			case "-d", "-D", "-m", "-M", "-c", "-C", "-f", "--delete", "--move", "--copy", "--force",
				"--set-upstream-to", "--unset-upstream", "--edit-description", "--create-reflog":
				return true
			}
			if strings.HasPrefix(arg, "--set-upstream-to=") {
				return true
			}
		}
	}
	return false
}

func hasDangerousGoFlags(args []string) bool {
	subcmd := ""
	if len(args) > 0 {
		subcmd = args[0]
	}
	for i, arg := range args {
		if arg == "--" {
			break
		}
		trimmed := strings.TrimPrefix(arg, "--")
		if trimmed == arg {
			trimmed = strings.TrimPrefix(arg, "-")
		}
		if trimmed == arg {
			continue
		}
		if trimmed == "C" || strings.HasPrefix(trimmed, "C=") {
			return true
		}
		for _, bad := range []string{"exec", "toolexec", "overlay", "modfile", "gcflags", "ldflags", "asmflags", "gccgoflags"} {
			if trimmed == bad || strings.HasPrefix(trimmed, bad+"=") {
				return true
			}
		}
		if trimmed == "mod=mod" || (trimmed == "mod" && i+1 < len(args) && args[i+1] == "mod") {
			return true
		}
		if subcmd == "list" && (trimmed == "compiled" || strings.HasPrefix(trimmed, "compiled=") || trimmed == "export" || strings.HasPrefix(trimmed, "export=")) {
			return true
		}
		if subcmd == "env" && (trimmed == "w" || trimmed == "u" || strings.HasPrefix(trimmed, "w=") || strings.HasPrefix(trimmed, "u=")) {
			return true
		}
	}
	return false
}

func hasDangerousFindFlags(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "-exec", "-execdir", "-ok", "-okdir", "-delete", "-fls", "-fprint", "-fprint0", "-fprintf", "-L", "-H", "-follow", "-files0-from":
			return true
		}
		if strings.HasPrefix(arg, "-files0-from=") {
			return true
		}
	}
	return false
}

func hasDangerousGrepFlags(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if strings.HasPrefix(arg, "--") {
			optName, _, _ := strings.Cut(arg, "=")
			if len(optName) >= 3 {
				for _, bad := range []string{"--pre", "--pre-glob", "--search-zip", "--follow", "--dereference-recursive"} {
					if strings.HasPrefix(bad, optName) {
						return true
					}
				}
			}
			continue
		}
		if len(arg) > 1 && arg[0] == '-' {
			for _, r := range arg[1:] {
				switch r {
				case 'z', 'L', 'R':
					return true
				case 'e', 'f', 'g', 't', 'T', 'm', 'A', 'B', 'C', 'M', 'j', 'd', 'D':
					goto nextArg
				}
			}
		}
	nextArg:
	}
	return false
}

func isBuiltinSafeReadOnly(cmd parsedCommand, gitConfigTainted bool) bool {
	if builtinSafeSingleCommands[cmd.name] {
		return true
	}
	if len(cmd.args) == 0 {
		return false
	}
	twoToken := cmd.name + " " + cmd.args[0]
	if !builtinSafeTwoTokenCommands[twoToken] {
		return false
	}
	switch twoToken {
	case "git status", "git diff", "git log", "git show", "git rev-parse", "git ls-files", "git describe":
		return !gitConfigTainted
	case "git branch":
		return !gitConfigTainted && isReadOnlyGitBranch(cmd.args[1:])
	default:
		return true
	}
}

func isReadOnlyGitBranch(args []string) bool {
	expectFlagValue := false
	hasListFlag := false
	hasPositional := false
	for i, arg := range args {
		if expectFlagValue {
			expectFlagValue = false
			continue
		}
		if arg == "--" {
			if i+1 < len(args) {
				hasPositional = true
			}
			break
		}
		if !strings.HasPrefix(arg, "-") {
			hasPositional = true
			continue
		}
		switch arg {
		case "-l", "--list":
			hasListFlag = true
		case "--show-current", "-a", "--all", "-r", "--remotes", "-v", "-vv", "--verbose", "--no-color", "--abbrev", "--merged", "--no-merged":
		case "--contains", "--no-contains", "--points-at", "--sort", "--format":
			expectFlagValue = true
		default:
			if strings.HasPrefix(arg, "--contains=") || strings.HasPrefix(arg, "--no-contains=") ||
				strings.HasPrefix(arg, "--points-at=") || strings.HasPrefix(arg, "--sort=") ||
				strings.HasPrefix(arg, "--format=") || strings.HasPrefix(arg, "--merged=") ||
				strings.HasPrefix(arg, "--no-merged=") || strings.HasPrefix(arg, "--color=") {
				continue
			}
			return false
		}
	}
	return !expectFlagValue && (!hasPositional || hasListFlag)
}

func matchesOwnerRule(cmd parsedCommand, activeSet map[string]struct{}) bool {
	if _, ok := activeSet[cmd.name]; ok {
		return true
	}
	if len(cmd.args) > 0 && !strings.HasPrefix(cmd.args[0], "-") {
		if _, ok := activeSet[cmd.name+" "+cmd.args[0]]; ok {
			return true
		}
	}
	return false
}

func suggestCommonPattern(cmds []parsedCommand) (canonical, label string, ok bool) {
	if len(cmds) == 0 {
		return "", "", false
	}
	var common string
	var commonLabel string
	for _, cmd := range cmds {
		candidate := cmd.name
		if subcommandCLIs[cmd.name] {
			if len(cmd.args) == 0 || strings.HasPrefix(cmd.args[0], "-") {
				return "", "", false
			}
			candidate = cmd.name + " " + cmd.args[0]
		}
		c, l, err := ValidatePattern(candidate)
		if err != nil {
			return "", "", false
		}
		if common == "" {
			common = c
			commonLabel = l
		} else if common != c {
			return "", "", false
		}
	}
	return common, commonLabel, common != ""
}
