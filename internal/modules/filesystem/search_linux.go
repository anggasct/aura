//go:build linux

package filesystem

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/workspace"
	"golang.org/x/sys/unix"
)

const (
	searchMaxFiles       = 5000
	searchMaxDirEntries  = searchMaxFiles * 4
	searchDirBatch       = 256
	searchMaxBytes       = 16 << 20
	searchPerFileCap     = 1 << 20
	searchBinaryProbeLen = 8192
	searchMaxLineBytes   = 256
	searchTimeout        = 10 * time.Second
)

type grepArguments struct {
	Folder           string `json:"folder,omitempty"`
	Path             string `json:"path"`
	Pattern          string `json:"pattern"`
	Regex            bool   `json:"regex"`
	CaseSensitive    *bool  `json:"case_sensitive"`
	Include          string `json:"include"`
	MaxMatches       int    `json:"max_matches"`
	RespectGitignore *bool  `json:"respect_gitignore"`
}

type findArguments struct {
	Folder           string `json:"folder,omitempty"`
	Path             string `json:"path"`
	Pattern          string `json:"pattern"`
	MaxDepth         *int   `json:"max_depth"`
	MaxResults       int    `json:"max_results"`
	RespectGitignore *bool  `json:"respect_gitignore"`
}

type grepState struct {
	re               *regexp.Regexp
	include          string
	maxMatches       int
	perFileCap       int64
	skipGit          bool
	respectGitignore bool
	stopWalk         bool
	entriesSeen      int
	filesVisited     int
	bytesScanned     int64
	result           grepResult
	visitedStats     []workspace.DirEntryStat
	matchedFiles     []matchedFileDigest
	trackTaint       bool
	taintDetected    bool
}

type matchedFileDigest struct {
	path      string
	sha256Hex string
	device    int64
	inode     int64
}

type findState struct {
	pattern          string
	maxDepth         int
	maxResults       int
	skipGit          bool
	respectGitignore bool
	entriesSeen      int
	result           findResult
	matchedStats     []workspace.DirEntryStat
}

func grepSearch(ctx context.Context, request *toolbroker.ToolRequest, options *Options, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var args grepArguments
	if err := decodeArguments(request, &args); err != nil {
		return toolbroker.ToolResult{}, err
	}
	targetPath := args.Path
	if targetPath == "" {
		targetPath = "."
	}
	resolvedOpts, resolvedPath, unconfined, err := resolveRequestWorkspace(ctx, options, request, args.Folder, targetPath, false)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	options = resolvedOpts
	targetPath = resolvedPath
	if targetPath == "" {
		targetPath = "."
	}
	args.Path = targetPath
	if !unconfined {
		if err := validateRelativePath(targetPath); err != nil {
			return toolbroker.ToolResult{}, err
		}
	}
	caseSensitive := true
	if args.CaseSensitive != nil {
		caseSensitive = *args.CaseSensitive
	}
	re, err := compileGrepPattern(args.Pattern, args.Regex, caseSensitive)
	if err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "invalid grep pattern")
	}
	if args.Include != "" {
		if _, err := matchGlob(args.Include, "probe"); err != nil {
			return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "invalid include glob")
		}
	}
	maxMatches := args.MaxMatches
	if maxMatches <= 0 {
		maxMatches = defaultGrepMatches
	}
	respectGitignore := true
	if args.RespectGitignore != nil {
		respectGitignore = *args.RespectGitignore
	}
	if unconfined {
		cleanTarget := filepath.ToSlash(filepath.Clean(targetPath))
		skipGit := cleanTarget != ".git" && !strings.HasPrefix(cleanTarget, ".git/") && !strings.HasSuffix(cleanTarget, "/.git")
		state := &grepState{
			re:               re,
			include:          args.Include,
			maxMatches:       maxMatches,
			perFileCap:       min(options.MaxFileBytes, int64(searchPerFileCap)),
			skipGit:          skipGit,
			respectGitignore: respectGitignore,
			result:           grepResult{Matches: make([]grepMatch, 0)},
		}
		return grepSearchUnconfined(ctx, &args, options, state)
	}
	searchCtx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()

	root, err := workspace.OpenRoot(options.Workspace)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	defer func() { _ = unix.Close(root) }()

	trackTaint := false
	taintDetected := false
	if options.TaintTracker != nil {
		has, hasErr := options.TaintTracker.HasRecords(ctx)
		if hasErr != nil {
			taintDetected = true
		} else {
			trackTaint = has
		}
	}

	cleanTarget := filepath.ToSlash(filepath.Clean(targetPath))
	skipGit := cleanTarget != ".git" && !strings.HasPrefix(cleanTarget, ".git/")
	state := &grepState{
		re:               re,
		include:          args.Include,
		maxMatches:       maxMatches,
		perFileCap:       min(options.MaxFileBytes, int64(searchPerFileCap)),
		skipGit:          skipGit,
		respectGitignore: respectGitignore,
		result:           grepResult{Matches: make([]grepMatch, 0)},
		trackTaint:       trackTaint,
		taintDetected:    taintDetected,
	}

	if err := grepStart(searchCtx, root, cleanTarget, state); err != nil {
		if errors.Is(err, context.DeadlineExceeded) && searchCtx.Err() != nil && ctx.Err() == nil {
			state.result.Truncated = true
			state.result.TruncatedReason = "search_timeout"
		} else {
			return toolbroker.ToolResult{}, err
		}
	}

	res, err := encodeResult(state.result)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	if options.TaintTracker != nil {
		tainted := state.taintDetected
		if !tainted && state.trackTaint {
			matched, checkErr := options.TaintTracker.CheckListDir(ctx, state.visitedStats)
			if checkErr != nil || matched {
				tainted = true
			}
		}
		if !tainted && state.trackTaint {
			for i := range state.matchedFiles {
				mf := state.matchedFiles[i]
				matched, checkErr := options.TaintTracker.CheckReadFile(ctx, mf.path, mf.sha256Hex, mf.device, mf.inode)
				if checkErr != nil || matched {
					tainted = true
					break
				}
			}
		}
		if tainted {
			res.WorkspaceTainted = true
			res.Untrusted = true
		}
	}
	return res, nil
}

func grepStart(ctx context.Context, root int, relPath string, state *grepState) error {
	fd, err := workspace.OpenBeneath(root, relPath, uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
	if err == nil {
		_ = unix.Close(fd)
		var ig *gitignoreStack
		if state.respectGitignore {
			ig = loadConfinedAncestorGitignores(root, relPath)
		}
		return grepWalkDir(ctx, root, relPath, ig, state)
	}
	if errors.Is(err, unix.ENOTDIR) {
		return grepScanFile(ctx, root, relPath, state)
	}
	return pathError("search", relPath, err)
}

func grepWalkDir(ctx context.Context, root int, relDir string, ig *gitignoreStack, state *grepState) error {
	if state.stopWalk {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	remainingEntries := searchMaxDirEntries - state.entriesSeen
	if remainingEntries <= 0 {
		state.result.Truncated = true
		state.result.TruncatedReason = "max_search_files"
		state.stopWalk = true
		return nil
	}
	entries, dirTruncated, err := readSortedDirEntries(ctx, root, relDir, remainingEntries)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return pathError("search", relDir, err)
	}
	if state.respectGitignore {
		ig = pushConfinedGitignore(root, relDir, ig)
	}
	for _, entry := range entries {
		if state.stopWalk {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		state.entriesSeen++
		name := entry.Name()
		if state.skipGit && name == ".git" {
			continue
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			continue
		}
		childRel := name
		if relDir != "." {
			childRel = relDir + "/" + name
		}
		if state.respectGitignore && ig.isIgnored(childRel, entry.IsDir()) {
			continue
		}
		if entry.IsDir() {
			if err := grepWalkDir(ctx, root, childRel, ig, state); err != nil {
				return err
			}
			continue
		}
		if !entry.Mode().IsRegular() {
			continue
		}
		if state.include != "" {
			ok, err := matchInclude(state.include, childRel, name)
			if err != nil || !ok {
				continue
			}
		}
		if err := grepScanFile(ctx, root, childRel, state); err != nil {
			return err
		}
	}
	if dirTruncated && !state.stopWalk {
		state.result.Truncated = true
		state.result.TruncatedReason = "max_search_files"
		state.stopWalk = true
	}
	return nil
}

func grepScanFile(ctx context.Context, root int, relPath string, state *grepState) error {
	if state.filesVisited >= searchMaxFiles {
		state.result.Truncated = true
		state.result.TruncatedReason = "max_search_files"
		state.stopWalk = true
		return nil
	}
	if state.bytesScanned >= searchMaxBytes {
		state.result.Truncated = true
		state.result.TruncatedReason = "max_search_bytes"
		state.stopWalk = true
		return nil
	}
	state.filesVisited++
	fd, err := workspace.OpenBeneath(root, relPath, uint64(unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK), 0)
	if err != nil {
		if workspace.Escapes(err) {
			return nil
		}
		return pathError("search", relPath, err)
	}
	file := os.NewFile(uintptr(fd), "grep-file")
	if file == nil {
		_ = unix.Close(fd)
		return errors.New("filesystem: file handle unavailable")
	}
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		return nil
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil
	}
	if state.trackTaint {
		entryStat := workspace.DirEntryStat{Path: relPath}
		if st.Dev <= math.MaxInt64 && st.Ino <= math.MaxInt64 {
			entryStat.Device = int64(st.Dev)
			entryStat.Inode = int64(st.Ino)
			entryStat.HasStat = true
		}
		state.visitedStats = append(state.visitedStats, entryStat)
	}
	remaining := searchMaxBytes - state.bytesScanned
	readCap := min(state.perFileCap, remaining)
	if readCap <= 0 {
		state.result.Truncated = true
		state.result.TruncatedReason = "max_search_bytes"
		state.stopWalk = true
		return nil
	}
	var hasher interface {
		io.Writer
		Sum([]byte) []byte
	}
	var reader io.Reader = file
	if state.trackTaint {
		h := sha256.New()
		hasher = h
		reader = io.TeeReader(file, h)
	}
	data, err := io.ReadAll(io.LimitReader(reader, readCap+1))
	if err != nil {
		return fmt.Errorf("filesystem: read search file: %w", err)
	}
	fileTruncated := int64(len(data)) > readCap
	if fileTruncated {
		data = data[:readCap]
		state.result.Truncated = true
		if remaining <= state.perFileCap {
			state.result.TruncatedReason = "max_search_bytes"
			state.stopWalk = true
		} else if state.result.TruncatedReason == "" {
			state.result.TruncatedReason = "per_file_cap"
		}
	}
	state.bytesScanned += int64(len(data))
	probeLen := min(len(data), searchBinaryProbeLen)
	if bytes.IndexByte(data[:probeLen], 0) >= 0 {
		return nil
	}
	lines := splitLinesPreserve(data)
	fileMatched := false
	for i, rawLine := range lines {
		if err := ctx.Err(); err != nil {
			return err
		}
		lineText := strings.TrimRight(string(rawLine), "\r\n")
		if !state.re.MatchString(lineText) {
			continue
		}
		if len(state.result.Matches) >= state.maxMatches {
			state.result.Truncated = true
			state.result.TruncatedReason = "max_matches"
			state.stopWalk = true
			fileMatched = true
			break
		}
		snippet := string(trimUTF8Bytes([]byte(lineText), searchMaxLineBytes))
		state.result.Matches = append(state.result.Matches, grepMatch{
			Path: relPath,
			Line: i + 1,
			Text: snippet,
		})
		fileMatched = true
	}
	if fileMatched && state.trackTaint && !state.taintDetected {
		if fileTruncated {
			hashBudget := max(searchMaxBytes-state.bytesScanned, 0)
			if !hashRemainingBounded(ctx, file, hasher, hashBudget) {
				state.taintDetected = true
				return nil
			}
		}
		dev, ino := statDevIno(&st)
		state.matchedFiles = append(state.matchedFiles, matchedFileDigest{
			path:      relPath,
			sha256Hex: hex.EncodeToString(hasher.Sum(nil)),
			device:    dev,
			inode:     ino,
		})
	}
	return nil
}

func hashRemainingBounded(ctx context.Context, file *os.File, hasher io.Writer, maxBytes int64) bool {
	if maxBytes <= 0 {
		return false
	}
	chunk := make([]byte, 32*1024)
	var read int64
	for {
		if ctx.Err() != nil {
			return false
		}
		n, err := file.Read(chunk)
		if n > 0 {
			read += int64(n)
			if read > maxBytes {
				return false
			}
			_, _ = hasher.Write(chunk[:n])
		}
		if errors.Is(err, io.EOF) {
			return true
		}
		if err != nil {
			return false
		}
	}
}

func findFiles(ctx context.Context, request *toolbroker.ToolRequest, options *Options, _ approval.Constraints) (toolbroker.ToolResult, error) {
	var args findArguments
	if err := decodeArguments(request, &args); err != nil {
		return toolbroker.ToolResult{}, err
	}
	targetPath := args.Path
	if targetPath == "" {
		targetPath = "."
	}
	resolvedOpts, resolvedPath, unconfined, err := resolveRequestWorkspace(ctx, options, request, args.Folder, targetPath, false)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	options = resolvedOpts
	targetPath = resolvedPath
	if targetPath == "" {
		targetPath = "."
	}
	args.Path = targetPath
	if !unconfined {
		if err := validateRelativePath(targetPath); err != nil {
			return toolbroker.ToolResult{}, err
		}
	}
	pattern := args.Pattern
	if pattern == "" {
		pattern = "*"
	}
	if _, err := matchGlob(pattern, "probe"); err != nil {
		return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "invalid glob pattern")
	}
	maxDepth := defaultFindDepth
	if args.MaxDepth != nil {
		maxDepth = *args.MaxDepth
	}
	maxResults := args.MaxResults
	if maxResults <= 0 {
		maxResults = defaultFindResults
	}
	respectGitignore := true
	if args.RespectGitignore != nil {
		respectGitignore = *args.RespectGitignore
	}
	if unconfined {
		cleanTarget := filepath.ToSlash(filepath.Clean(targetPath))
		skipGit := cleanTarget != ".git" && !strings.HasPrefix(cleanTarget, ".git/") && !strings.HasSuffix(cleanTarget, "/.git")
		state := &findState{
			pattern:          pattern,
			maxDepth:         maxDepth,
			maxResults:       maxResults,
			skipGit:          skipGit,
			respectGitignore: respectGitignore,
			result:           findResult{Files: make([]directoryEntry, 0)},
		}
		return findFilesUnconfined(ctx, &args, options, state)
	}
	searchCtx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()

	root, err := workspace.OpenRoot(options.Workspace)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	defer func() { _ = unix.Close(root) }()

	cleanTarget := filepath.ToSlash(filepath.Clean(targetPath))
	skipGit := cleanTarget != ".git" && !strings.HasPrefix(cleanTarget, ".git/")
	state := &findState{
		pattern:          pattern,
		maxDepth:         maxDepth,
		maxResults:       maxResults,
		skipGit:          skipGit,
		respectGitignore: respectGitignore,
		result:           findResult{Files: make([]directoryEntry, 0)},
	}
	var ig *gitignoreStack
	if respectGitignore {
		ig = loadConfinedAncestorGitignores(root, cleanTarget)
	}
	if err := findWalkDir(searchCtx, root, cleanTarget, 0, ig, state); err != nil {
		if errors.Is(err, context.DeadlineExceeded) && searchCtx.Err() != nil && ctx.Err() == nil {
			state.result.Truncated = true
			state.result.TruncatedReason = "search_timeout"
		} else {
			return toolbroker.ToolResult{}, err
		}
	}

	res, err := encodeResult(state.result)
	if err != nil {
		return toolbroker.ToolResult{}, err
	}
	if options.TaintTracker != nil {
		matched, checkErr := options.TaintTracker.CheckListDir(ctx, state.matchedStats)
		if checkErr != nil || matched {
			res.WorkspaceTainted = true
			res.Untrusted = true
		}
	}
	return res, nil
}

func findWalkDir(ctx context.Context, root int, relDir string, depth int, ig *gitignoreStack, state *findState) error {
	if state.result.Truncated {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	remaining := searchMaxFiles - state.entriesSeen
	if remaining <= 0 {
		state.result.Truncated = true
		state.result.TruncatedReason = "max_search_files"
		return nil
	}
	entries, dirTruncated, err := readSortedDirEntries(ctx, root, relDir, remaining)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		return pathError("find", relDir, err)
	}
	if state.respectGitignore {
		ig = pushConfinedGitignore(root, relDir, ig)
	}
	for _, entry := range entries {
		if state.result.Truncated {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if state.entriesSeen >= searchMaxFiles {
			state.result.Truncated = true
			state.result.TruncatedReason = "max_search_files"
			return nil
		}
		state.entriesSeen++
		name := entry.Name()
		if state.skipGit && name == ".git" {
			continue
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			continue
		}
		childRel := name
		if relDir != "." {
			childRel = relDir + "/" + name
		}
		if state.respectGitignore && ig.isIgnored(childRel, entry.IsDir()) {
			continue
		}
		matched, err := matchInclude(state.pattern, childRel, name)
		if err == nil && matched {
			if len(state.result.Files) >= state.maxResults {
				state.result.Truncated = true
				state.result.TruncatedReason = "max_results"
				return nil
			}
			kind := "file"
			if entry.IsDir() {
				kind = "directory"
			}
			state.result.Files = append(state.result.Files, directoryEntry{
				Path: childRel,
				Kind: kind,
				Size: entry.Size(),
			})
			st := workspace.DirEntryStat{Path: childRel}
			if raw, ok := entry.Sys().(*syscall.Stat_t); ok && raw != nil && raw.Dev <= math.MaxInt64 && raw.Ino <= math.MaxInt64 {
				st.Device = int64(raw.Dev)
				st.Inode = int64(raw.Ino)
				st.HasStat = true
			}
			state.matchedStats = append(state.matchedStats, st)
		}
		if entry.IsDir() && depth < state.maxDepth {
			if err := findWalkDir(ctx, root, childRel, depth+1, ig, state); err != nil {
				return err
			}
		}
	}
	if dirTruncated && !state.result.Truncated {
		state.result.Truncated = true
		state.result.TruncatedReason = "max_search_files"
	}
	return nil
}

func loadConfinedAncestorGitignores(root int, relTarget string) *gitignoreStack {
	stack := newGitignoreStack()
	clean := workspace.NormalizeIgnorePath(relTarget)
	if clean == "" || clean == "." {
		return stack
	}
	stack = pushConfinedGitignore(root, ".", stack)
	parts := strings.Split(clean, "/")
	cur := ""
	for i := range len(parts) - 1 {
		if cur == "" {
			cur = parts[i]
		} else {
			cur = cur + "/" + parts[i]
		}
		stack = pushConfinedGitignore(root, cur, stack)
	}
	return stack
}

func pushConfinedGitignore(root int, relDir string, stack *gitignoreStack) *gitignoreStack {
	if stack == nil {
		stack = newGitignoreStack()
	}
	giRel := ".gitignore"
	if relDir != "" && relDir != "." {
		giRel = relDir + "/.gitignore"
	}
	fd, err := workspace.OpenBeneath(root, giRel, uint64(unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK), 0)
	if err != nil {
		return stack
	}
	file := os.NewFile(uintptr(fd), ".gitignore")
	if file == nil {
		_ = unix.Close(fd)
		return stack
	}
	defer func() { _ = file.Close() }()
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		return stack
	}
	data, err := io.ReadAll(io.LimitReader(file, gitignoreMaxBytes))
	if err != nil {
		return stack
	}
	return stack.push(relDir, data)
}

func readSortedDirEntries(ctx context.Context, root int, relDir string, remaining int) (entries []os.FileInfo, truncated bool, err error) {
	if remaining <= 0 {
		return nil, true, nil
	}
	fd, err := workspace.OpenBeneath(root, relDir, uint64(unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC), 0)
	if err != nil {
		return nil, false, err
	}
	dir := os.NewFile(uintptr(fd), "walk-dir")
	if dir == nil {
		_ = unix.Close(fd)
		return nil, false, errors.New("filesystem: directory handle unavailable")
	}
	defer func() { _ = dir.Close() }()
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		need := remaining + 1 - len(entries)
		batchSize := min(searchDirBatch, need)
		batch, readErr := dir.Readdir(batchSize)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, false, readErr
		}
		entries = append(entries, batch...)
		if len(entries) > remaining {
			entries = entries[:remaining]
			truncated = true
			break
		}
		if errors.Is(readErr, io.EOF) || len(batch) == 0 {
			break
		}
	}
	slices.SortFunc(entries, func(a, b os.FileInfo) int {
		return strings.Compare(a.Name(), b.Name())
	})
	return entries, truncated, nil
}

func compileGrepPattern(pattern string, isRegex, caseSensitive bool) (*regexp.Regexp, error) {
	expr := pattern
	if !isRegex {
		expr = regexp.QuoteMeta(pattern)
	}
	if !caseSensitive {
		expr = "(?i)" + expr
	}
	return regexp.Compile(expr)
}

func matchInclude(pattern, relPath, baseName string) (bool, error) {
	if !strings.Contains(pattern, "/") && !strings.Contains(pattern, "**") {
		return path.Match(pattern, baseName)
	}
	return matchGlob(pattern, relPath)
}

func matchGlob(pattern, target string) (bool, error) {
	rawSegs := strings.Split(strings.TrimPrefix(pattern, "./"), "/")
	patSegs := make([]string, 0, len(rawSegs))
	for _, seg := range rawSegs {
		if seg == "**" {
			if len(patSegs) > 0 && patSegs[len(patSegs)-1] == "**" {
				continue
			}
			patSegs = append(patSegs, seg)
			continue
		}
		if _, err := path.Match(seg, "a"); err != nil {
			return false, err
		}
		patSegs = append(patSegs, seg)
	}
	targetSegs := strings.Split(strings.TrimPrefix(target, "./"), "/")
	return workspace.MatchIgnoreGlobSegments(patSegs, targetSegs), nil
}
