package coding

import (
	"bufio"
	"context"
	"io"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	maxSearchFileBytes      = 1 << 20
	maxExcerptBytes         = 256
	defaultMaxSearchMatches = 50
	defaultFindMaxDepth     = 10
	maxFindMaxDepth         = 20
	defaultFindMaxResults   = 200
)

type GrepParams struct {
	Repo          string `json:"repo"`
	Query         string `json:"query"`
	Path          string `json:"path,omitempty"`
	Regex         bool   `json:"regex,omitempty"`
	CaseSensitive *bool  `json:"case_sensitive,omitempty"`
	Include       string `json:"include,omitempty"`
	MaxMatches    int    `json:"max_matches,omitempty"`
}

type GrepMatch struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

type GrepResult struct {
	Repo            string      `json:"repo"`
	Path            string      `json:"path"`
	Query           string      `json:"query"`
	Matches         []GrepMatch `json:"matches"`
	FilesScanned    int         `json:"files_scanned"`
	ScreenedFiles   int         `json:"screened_files"`
	Truncated       bool        `json:"truncated"`
	TruncatedReason string      `json:"truncated_reason"`
}

type FindFilesParams struct {
	Repo       string `json:"repo"`
	Path       string `json:"path,omitempty"`
	Pattern    string `json:"pattern,omitempty"`
	MaxDepth   int    `json:"max_depth,omitempty"`
	MaxResults int    `json:"max_results,omitempty"`
}

type FoundFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type FindFilesResult struct {
	Repo            string      `json:"repo"`
	Path            string      `json:"path"`
	Pattern         string      `json:"pattern"`
	Files           []FoundFile `json:"files"`
	Truncated       bool        `json:"truncated"`
	TruncatedReason string      `json:"truncated_reason"`
}

func (m *Module) grepSearch(ctx context.Context, repo RepoConfig, params *GrepParams) (GrepResult, error) {
	if params.Query == "" {
		return GrepResult{}, errorf(ErrorCodeInvalidArgument, "query must not be empty")
	}
	relPath, err := NormalizePath(params.Path, true)
	if err != nil {
		return GrepResult{}, err
	}
	if IsDeniedPath(relPath) {
		return GrepResult{}, errorf(ErrorCodePolicyDenied, "path is denied by repository security policy")
	}
	if params.Include != "" {
		if _, err := path.Match(params.Include, "sample.go"); err != nil {
			return GrepResult{}, errorf(ErrorCodeInvalidArgument, "invalid include glob pattern")
		}
	}
	caseSensitive := true
	if params.CaseSensitive != nil {
		caseSensitive = *params.CaseSensitive
	}
	matcher, err := buildLineMatcher(params.Query, params.Regex, caseSensitive)
	if err != nil {
		return GrepResult{}, err
	}
	screen, err := snapshotSecretScreen(ctx, m.secrets)
	if err != nil {
		return GrepResult{}, err
	}

	root, err := openRepoRoot(repo.Path)
	if err != nil {
		return GrepResult{}, err
	}
	defer func() { _ = root.close() }()

	maxMatches := min(m.cfg.MaxSearchMatches, defaultMaxSearchMatches)
	if params.MaxMatches > 0 {
		maxMatches = min(params.MaxMatches, m.cfg.MaxSearchMatches)
	}

	searchCtx, cancel := context.WithTimeout(ctx, time.Duration(m.cfg.SearchTimeout))
	defer cancel()

	state := &grepState{
		root:       root,
		screen:     screen,
		matcher:    matcher,
		include:    params.Include,
		maxMatches: maxMatches,
		maxFiles:   m.cfg.MaxSearchFiles,
		maxBytes:   m.cfg.MaxSearchBytes,
		matches:    []GrepMatch{},
	}

	if err := state.walkStart(searchCtx, relPath); err != nil {
		return GrepResult{}, err
	}

	return GrepResult{
		Repo:            repo.Alias,
		Path:            relPath,
		Query:           params.Query,
		Matches:         state.matches,
		FilesScanned:    state.filesScanned,
		ScreenedFiles:   state.screenedFiles,
		Truncated:       state.truncatedReason != "",
		TruncatedReason: state.truncatedReason,
	}, nil
}

func (m *Module) findFiles(ctx context.Context, repo RepoConfig, params *FindFilesParams) (FindFilesResult, error) {
	relPath, err := NormalizePath(params.Path, true)
	if err != nil {
		return FindFilesResult{}, err
	}
	if IsDeniedPath(relPath) {
		return FindFilesResult{}, errorf(ErrorCodePolicyDenied, "path is denied by repository security policy")
	}
	if params.Pattern != "" {
		if _, err := path.Match(params.Pattern, "sample.go"); err != nil {
			return FindFilesResult{}, errorf(ErrorCodeInvalidArgument, "invalid pattern glob")
		}
	}
	screen, err := snapshotSecretScreen(ctx, m.secrets)
	if err != nil {
		return FindFilesResult{}, err
	}
	root, err := openRepoRoot(repo.Path)
	if err != nil {
		return FindFilesResult{}, err
	}
	defer func() { _ = root.close() }()

	maxDepth := defaultFindMaxDepth
	if params.MaxDepth > 0 {
		maxDepth = min(params.MaxDepth, maxFindMaxDepth)
	}
	maxResults := min(m.cfg.MaxDirEntries, defaultFindMaxResults)
	if params.MaxResults > 0 {
		maxResults = min(params.MaxResults, m.cfg.MaxDirEntries)
	}

	searchCtx, cancel := context.WithTimeout(ctx, time.Duration(m.cfg.SearchTimeout))
	defer cancel()

	state := &findState{
		root:       root,
		screen:     screen,
		pattern:    params.Pattern,
		maxDepth:   maxDepth,
		maxResults: maxResults,
		maxFiles:   m.cfg.MaxSearchFiles,
		files:      []FoundFile{},
	}
	dir, err := root.openDir(relPath)
	if err != nil {
		return FindFilesResult{}, err
	}
	_ = dir.Close()
	state.walkDir(searchCtx, relPath, 1)
	return FindFilesResult{
		Repo:            repo.Alias,
		Path:            relPath,
		Pattern:         params.Pattern,
		Files:           state.files,
		Truncated:       state.truncatedReason != "",
		TruncatedReason: state.truncatedReason,
	}, nil
}

type grepState struct {
	root            repoRoot
	screen          secret.Screen
	matcher         func(string) bool
	include         string
	maxMatches      int
	maxFiles        int
	maxBytes        int64
	filesScanned    int
	screenedFiles   int
	bytesRead       int64
	matches         []GrepMatch
	truncatedReason string
}

func (s *grepState) walkStart(ctx context.Context, relPath string) error {
	dir, err := s.root.openDir(relPath)
	if err == nil {
		_ = dir.Close()
		s.walkDir(ctx, relPath)
		return nil
	}
	if relPath != "." {
		file, fileErr := s.root.openFile(relPath)
		if fileErr == nil {
			_ = file.Close()
			s.scanFile(ctx, relPath)
			return nil
		}
	}
	return err
}

func (s *grepState) walkDir(ctx context.Context, dirRel string) {
	if s.truncatedReason != "" {
		return
	}
	if ctx.Err() != nil {
		s.truncatedReason = "timeout"
		return
	}
	dir, err := s.root.openDir(dirRel)
	if err != nil {
		return
	}
	entries, readErr := dir.ReadDir(-1)
	_ = dir.Close()
	if readErr != nil {
		return
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	for _, entry := range entries {
		if s.truncatedReason != "" {
			return
		}
		if ctx.Err() != nil {
			s.truncatedReason = "timeout"
			return
		}
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		childRel := entry.Name()
		if dirRel != "." {
			childRel = path.Join(dirRel, entry.Name())
		}
		if IsDeniedPath(childRel) {
			continue
		}
		if entry.IsDir() {
			s.walkDir(ctx, childRel)
			continue
		}
		if !entry.Type().IsRegular() {
			continue
		}
		if s.include != "" && !matchesGlob(s.include, childRel) {
			continue
		}
		s.scanFile(ctx, childRel)
	}
}

func (s *grepState) scanFile(ctx context.Context, fileRel string) {
	if s.truncatedReason != "" {
		return
	}
	if ctx.Err() != nil {
		s.truncatedReason = "timeout"
		return
	}
	if s.filesScanned >= s.maxFiles {
		s.truncatedReason = "max_files"
		return
	}
	remaining := s.maxBytes - s.bytesRead
	if remaining <= 0 {
		s.truncatedReason = "max_bytes"
		return
	}
	if _, matched := secret.MatchSensitive(fileRel, s.screen); matched {
		s.screenedFiles++
		return
	}
	file, err := s.root.openFile(fileRel)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()

	readCap := min(int64(maxSearchFileBytes), remaining)
	raw, err := io.ReadAll(io.LimitReader(file, readCap+1))
	if err != nil {
		return
	}
	if int64(len(raw)) > readCap {
		raw = trimIncompleteUTF8Tail(raw[:readCap])
	}
	s.filesScanned++
	s.bytesRead += int64(len(raw))
	if s.bytesRead >= s.maxBytes {
		s.truncatedReason = "max_bytes"
	}
	if len(raw) == 0 || isBinaryOrInvalidUTF8(raw) {
		return
	}
	text := string(raw)
	if _, matched := secret.MatchSensitive(text, s.screen); matched {
		s.screenedFiles++
		return
	}
	scanner := bufio.NewScanner(strings.NewReader(text))
	scanner.Buffer(make([]byte, 0, 4096), maxSearchFileBytes)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if !s.matcher(line) {
			continue
		}
		if len(s.matches) >= s.maxMatches {
			s.truncatedReason = "max_matches"
			return
		}
		s.matches = append(s.matches, GrepMatch{
			Path: fileRel,
			Line: lineNo,
			Text: truncateUTF8(line, maxExcerptBytes),
		})
	}
}

type findState struct {
	root            repoRoot
	screen          secret.Screen
	pattern         string
	maxDepth        int
	maxResults      int
	maxFiles        int
	filesVisited    int
	files           []FoundFile
	truncatedReason string
}

func (s *findState) walkDir(ctx context.Context, dirRel string, depth int) {
	if s.truncatedReason != "" {
		return
	}
	if ctx.Err() != nil {
		s.truncatedReason = "timeout"
		return
	}
	dir, err := s.root.openDir(dirRel)
	if err != nil {
		return
	}
	entries, readErr := dir.ReadDir(-1)
	_ = dir.Close()
	if readErr != nil {
		return
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	for _, entry := range entries {
		if s.truncatedReason != "" {
			return
		}
		if ctx.Err() != nil {
			s.truncatedReason = "timeout"
			return
		}
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		childRel := entry.Name()
		if dirRel != "." {
			childRel = path.Join(dirRel, entry.Name())
		}
		if IsDeniedPath(childRel) {
			continue
		}
		if entry.IsDir() {
			if depth < s.maxDepth {
				s.walkDir(ctx, childRel, depth+1)
			}
			continue
		}
		if !entry.Type().IsRegular() {
			continue
		}
		if s.filesVisited >= s.maxFiles {
			s.truncatedReason = "max_files"
			return
		}
		s.filesVisited++
		if s.pattern != "" && !matchesGlob(s.pattern, childRel) {
			continue
		}
		if _, matched := secret.MatchSensitive(childRel, s.screen); matched {
			continue
		}
		if len(s.files) >= s.maxResults {
			s.truncatedReason = "max_results"
			return
		}
		var size int64
		if info, infoErr := entry.Info(); infoErr == nil {
			size = info.Size()
		}
		s.files = append(s.files, FoundFile{Path: childRel, Size: size})
	}
}

func buildLineMatcher(query string, isRegex, caseSensitive bool) (func(string) bool, error) {
	if isRegex {
		expr := query
		if !caseSensitive {
			expr = "(?i)" + expr
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			return nil, errorf(ErrorCodeInvalidArgument, "invalid regular expression")
		}
		return re.MatchString, nil
	}
	if caseSensitive {
		return func(line string) bool {
			return strings.Contains(line, query)
		}, nil
	}
	lowerQuery := strings.ToLower(query)
	return func(line string) bool {
		return strings.Contains(strings.ToLower(line), lowerQuery)
	}, nil
}

func matchesGlob(pattern, relPath string) bool {
	if strings.ContainsRune(pattern, '/') {
		matched, err := path.Match(pattern, relPath)
		return err == nil && matched
	}
	matched, err := path.Match(pattern, path.Base(relPath))
	return err == nil && matched
}
