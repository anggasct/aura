package coding

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	maxReadScanBytes      = 4 << 20
	maxReadLineSpan       = 2000
	defaultMaxListEntries = 200
)

type ReadFileParams struct {
	Repo      string `json:"repo"`
	Path      string `json:"path"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
	MaxBytes  int64  `json:"max_bytes,omitempty"`
}

type ReadFileResult struct {
	Repo       string `json:"repo"`
	Path       string `json:"path"`
	Content    string `json:"content"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	TotalLines int    `json:"total_lines"`
	Truncated  bool   `json:"truncated"`
}

type ListDirParams struct {
	Repo       string `json:"repo"`
	Path       string `json:"path,omitempty"`
	MaxEntries int    `json:"max_entries,omitempty"`
}

type DirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
}

type ListDirResult struct {
	Repo      string     `json:"repo"`
	Path      string     `json:"path"`
	Entries   []DirEntry `json:"entries"`
	Truncated bool       `json:"truncated"`
}

func (m *Module) readFile(ctx context.Context, repo RepoConfig, params *ReadFileParams) (ReadFileResult, error) {
	relPath, err := NormalizePath(params.Path, false)
	if err != nil {
		return ReadFileResult{}, err
	}
	if IsDeniedPath(relPath) {
		return ReadFileResult{}, errorf(ErrorCodePolicyDenied, "path is denied by repository security policy")
	}
	if params.StartLine < 0 || params.EndLine < 0 {
		return ReadFileResult{}, errorf(ErrorCodeInvalidArgument, "line numbers must be positive")
	}
	if params.StartLine > 0 && params.EndLine > 0 {
		if params.EndLine < params.StartLine {
			return ReadFileResult{}, errorf(ErrorCodeInvalidArgument, "end_line must be greater than or equal to start_line")
		}
		if params.EndLine-params.StartLine >= maxReadLineSpan {
			return ReadFileResult{}, errorf(ErrorCodeInvalidArgument, "requested line range exceeds maximum span")
		}
	}
	screen, err := snapshotSecretScreen(ctx, m.secrets)
	if err != nil {
		return ReadFileResult{}, err
	}
	root, err := openRepoRoot(repo.Path)
	if err != nil {
		return ReadFileResult{}, err
	}
	defer func() { _ = root.close() }()

	file, err := root.openFile(relPath)
	if err != nil {
		return ReadFileResult{}, err
	}
	defer func() { _ = file.Close() }()

	raw, err := io.ReadAll(io.LimitReader(file, maxReadScanBytes+1))
	if err != nil {
		return ReadFileResult{}, errorf(ErrorCodeUnavailable, "failed to read file")
	}
	scanTruncated := false
	if len(raw) > maxReadScanBytes {
		scanTruncated = true
		raw = trimIncompleteUTF8Tail(raw[:maxReadScanBytes])
	}
	if isBinaryOrInvalidUTF8(raw) {
		return ReadFileResult{}, errorf(ErrorCodeInvalidArgument, "binary or non-UTF-8 files are not supported")
	}
	fullText := string(raw)
	if _, matched := secret.MatchSensitive(fullText, screen); matched {
		return ReadFileResult{}, errorf(ErrorCodePolicyDenied, "file content blocked by secret screen")
	}

	maxBytes := m.effectiveMaxFileBytes()
	if params.MaxBytes > 0 && params.MaxBytes < maxBytes {
		maxBytes = params.MaxBytes
	}

	content, startLine, endLine, totalLines, rangeTruncated := sliceLines(fullText, params.StartLine, params.EndLine, maxBytes)
	truncated := scanTruncated || rangeTruncated
	return ReadFileResult{
		Repo:       repo.Alias,
		Path:       relPath,
		Content:    content,
		StartLine:  startLine,
		EndLine:    endLine,
		TotalLines: totalLines,
		Truncated:  truncated,
	}, nil
}

func (m *Module) listDir(ctx context.Context, repo RepoConfig, params *ListDirParams) (ListDirResult, error) {
	relPath, err := NormalizePath(params.Path, true)
	if err != nil {
		return ListDirResult{}, err
	}
	if IsDeniedPath(relPath) {
		return ListDirResult{}, errorf(ErrorCodePolicyDenied, "path is denied by repository security policy")
	}
	screen, err := snapshotSecretScreen(ctx, m.secrets)
	if err != nil {
		return ListDirResult{}, err
	}
	root, err := openRepoRoot(repo.Path)
	if err != nil {
		return ListDirResult{}, err
	}
	defer func() { _ = root.close() }()

	dir, err := root.openDir(relPath)
	if err != nil {
		return ListDirResult{}, err
	}
	defer func() { _ = dir.Close() }()

	maxEntries := min(m.cfg.MaxDirEntries, defaultMaxListEntries)
	if params.MaxEntries > 0 {
		maxEntries = min(params.MaxEntries, m.cfg.MaxDirEntries)
	}

	entries := make([]DirEntry, 0, maxEntries)
	truncated := false
	for {
		remaining := maxEntries - len(entries)
		readSize := 1
		if remaining > 0 {
			readSize = remaining + 1
		}
		batch, readErr := dir.ReadDir(readSize)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return ListDirResult{}, errorf(ErrorCodeUnavailable, "failed to read directory")
		}
		if len(batch) == 0 {
			break
		}
		for _, entry := range batch {
			select {
			case <-ctx.Done():
				return ListDirResult{}, errorf(ErrorCodeTimeout, "directory listing cancelled")
			default:
			}
			name := entry.Name()
			entryRel := name
			if relPath != "." {
				entryRel = path.Join(relPath, name)
			}
			if IsDeniedPath(entryRel) {
				continue
			}
			if _, matched := secret.MatchSensitive(entryRel, screen); matched {
				continue
			}
			if len(entries) >= maxEntries {
				truncated = true
				break
			}
			kind, size := classifyDirEntry(entry)
			entries = append(entries, DirEntry{
				Name: name,
				Path: entryRel,
				Kind: kind,
				Size: size,
			})
		}
		if truncated || errors.Is(readErr, io.EOF) {
			break
		}
	}
	slices.SortFunc(entries, func(a, b DirEntry) int {
		return strings.Compare(a.Name, b.Name)
	})
	return ListDirResult{
		Repo:      repo.Alias,
		Path:      relPath,
		Entries:   entries,
		Truncated: truncated,
	}, nil
}

func classifyDirEntry(entry os.DirEntry) (kind string, size int64) {
	mode := entry.Type()
	switch {
	case mode&os.ModeSymlink != 0:
		return "symlink", 0
	case entry.IsDir():
		return "directory", 0
	case mode.IsRegular():
		if info, err := entry.Info(); err == nil {
			return "file", info.Size()
		}
		return "file", 0
	default:
		return "other", 0
	}
}

func isBinaryOrInvalidUTF8(data []byte) bool {
	if bytes.IndexByte(data, 0) >= 0 {
		return true
	}
	return !utf8.Valid(data)
}

func trimIncompleteUTF8Tail(data []byte) []byte {
	n := len(data)
	if n == 0 || utf8.Valid(data) {
		return data
	}
	for drop := 1; drop <= 3 && drop <= n; drop++ {
		if utf8.Valid(data[:n-drop]) {
			return data[:n-drop]
		}
	}
	return data
}

func sliceLines(text string, reqStart, reqEnd int, maxBytes int64) (content string, startLine, endLine, totalLines int, truncated bool) {
	if text == "" {
		return "", 0, 0, 0, false
	}
	lines := strings.SplitAfter(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	totalLines = len(lines)
	start := 1
	if reqStart > 0 {
		start = reqStart
	}
	if start > totalLines {
		return "", start, start - 1, totalLines, false
	}
	end := totalLines
	if reqEnd > 0 && reqEnd < end {
		end = reqEnd
	}
	if end-start >= maxReadLineSpan {
		end = start + maxReadLineSpan - 1
		truncated = true
	}

	var out strings.Builder
	actualEnd := start - 1
	for i := start; i <= end; i++ {
		line := lines[i-1]
		if int64(out.Len()+len(line)) > maxBytes {
			remaining := int(maxBytes) - out.Len()
			if remaining > 0 {
				out.WriteString(truncateUTF8(line, remaining))
				actualEnd = i
			}
			truncated = true
			break
		}
		out.WriteString(line)
		actualEnd = i
	}
	if actualEnd < start {
		actualEnd = start
	}
	return out.String(), start, actualEnd, totalLines, truncated
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		if maxBytes <= 0 {
			return ""
		}
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
