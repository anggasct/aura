package gittools

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

type statusResult struct {
	Branch    string   `json:"branch"`
	HeadOID   string   `json:"head_oid"`
	Upstream  string   `json:"upstream"`
	Ahead     int      `json:"ahead"`
	Behind    int      `json:"behind"`
	Staged    []string `json:"staged"`
	Unstaged  []string `json:"unstaged"`
	Untracked []string `json:"untracked"`
	Truncated bool     `json:"truncated"`
}

type diffResult struct {
	Diff      string `json:"diff"`
	Bytes     int    `json:"bytes"`
	Lines     int    `json:"lines"`
	Truncated bool   `json:"truncated"`
}

type logCommit struct {
	SHA      string `json:"sha"`
	ShortSHA string `json:"short_sha"`
	Author   string `json:"author"`
	Date     string `json:"date"`
	Subject  string `json:"subject"`
}

type logResult struct {
	Commits   []logCommit `json:"commits"`
	Truncated bool        `json:"truncated"`
}

type branchResult struct {
	Action  string `json:"action"`
	Branch  string `json:"branch"`
	HeadOID string `json:"head_oid"`
}

type commitResult struct {
	CommitSHA    string   `json:"commit_sha"`
	ShortSHA     string   `json:"short_sha"`
	Branch       string   `json:"branch"`
	FilesChanged []string `json:"files_changed"`
	Summary      string   `json:"summary"`
}

type pushResult struct {
	Remote    string `json:"remote"`
	RemoteURL string `json:"remote_url"`
	Branch    string `json:"branch"`
	HeadOID   string `json:"head_oid"`
	Output    string `json:"output"`
}

func parsePorcelainV2Status(stdout string, truncated bool) statusResult {
	res := statusResult{
		Staged:    []string{},
		Unstaged:  []string{},
		Untracked: []string{},
		Truncated: truncated,
	}
	for _, rawLine := range strings.Split(stdout, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "# branch.oid "):
			oid := strings.TrimPrefix(line, "# branch.oid ")
			if oid != "(initial)" {
				res.HeadOID = oid
			}
		case strings.HasPrefix(line, "# branch.head "):
			res.Branch = strings.TrimPrefix(line, "# branch.head ")
		case strings.HasPrefix(line, "# branch.upstream "):
			res.Upstream = strings.TrimPrefix(line, "# branch.upstream ")
		case strings.HasPrefix(line, "# branch.ab "):
			parts := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
			if len(parts) >= 2 {
				if ahead, err := strconv.Atoi(strings.TrimPrefix(parts[0], "+")); err == nil && ahead >= 0 {
					res.Ahead = ahead
				}
				if behind, err := strconv.Atoi(strings.TrimPrefix(parts[1], "-")); err == nil && behind >= 0 {
					res.Behind = behind
				}
			}
		case strings.HasPrefix(line, "? "):
			res.Untracked = append(res.Untracked, strings.TrimPrefix(line, "? "))
		case strings.HasPrefix(line, "1 "):
			xy, path := parsePorcelainOrdinary(line)
			if path != "" {
				if len(xy) >= 1 && xy[0] != '.' {
					res.Staged = append(res.Staged, path)
				}
				if len(xy) >= 2 && xy[1] != '.' {
					res.Unstaged = append(res.Unstaged, path)
				}
			}
		case strings.HasPrefix(line, "2 "):
			xy, path := parsePorcelainRename(line)
			if path != "" {
				if len(xy) >= 1 && xy[0] != '.' {
					res.Staged = append(res.Staged, path)
				}
				if len(xy) >= 2 && xy[1] != '.' {
					res.Unstaged = append(res.Unstaged, path)
				}
			}
		case strings.HasPrefix(line, "u "):
			parts := strings.SplitN(line, " ", 11)
			if len(parts) == 11 {
				res.Unstaged = append(res.Unstaged, parts[10])
			}
		}
	}
	return res
}

func parsePorcelainOrdinary(line string) (xy, path string) {
	parts := strings.SplitN(line, " ", 9)
	if len(parts) < 9 {
		return "", ""
	}
	return parts[1], parts[8]
}

func parsePorcelainRename(line string) (xy, path string) {
	parts := strings.SplitN(line, " ", 10)
	if len(parts) < 10 {
		return "", ""
	}
	pathPart, _, _ := strings.Cut(parts[9], "\t")
	return parts[1], pathPart
}

func capDiffOutput(raw string, maxBytes int64, maxLines int, alreadyTruncated bool) diffResult {
	truncated := alreadyTruncated
	content := raw
	if maxBytes > 0 && int64(len(content)) > maxBytes {
		content, _ = capStringBytes(content, maxBytes)
		truncated = true
	}
	if content == "" {
		return diffResult{Diff: "", Bytes: 0, Lines: 0, Truncated: truncated}
	}
	lines := strings.Split(content, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[:maxLines]
		content = strings.Join(lines, "\n") + "\n"
		truncated = true
	}
	if maxBytes > 0 && int64(len(content)) > maxBytes {
		content, _ = capStringBytes(content, maxBytes)
		truncated = true
		lines = strings.Split(content, "\n")
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
	}
	return diffResult{
		Diff:      content,
		Bytes:     len(content),
		Lines:     len(lines),
		Truncated: truncated,
	}
}

func parseGitLogOutput(stdout string) []logCommit {
	commits := []logCommit{}
	for _, rawRec := range strings.Split(stdout, "\x1e") {
		rec := strings.TrimSpace(rawRec)
		if rec == "" {
			continue
		}
		fields := strings.Split(rec, "\x1f")
		if len(fields) < 5 {
			continue
		}
		commits = append(commits, logCommit{
			SHA:      fields[0],
			ShortSHA: fields[1],
			Author:   fields[2],
			Date:     fields[3],
			Subject:  fields[4],
		})
	}
	return commits
}

func computeSHA256Hex(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = h.Write([]byte(strconv.Itoa(len(p))))
		_, _ = h.Write([]byte(":"))
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte("\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}
