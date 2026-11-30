package skills

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/toolbroker"
)

type Snapshot struct {
	Digest string
	Files  []FileEntry
}

type ScriptCall struct {
	ToolName    string
	Capability  string
	Script      string
	Args        []string
	Approval    any
	SkillID     string
	SkillDigest string
	RelPath     string
	RunDir      string
}

type ScriptResult struct {
	Output           []byte
	Truncated        bool
	Class            string
	WorkspaceTainted bool
	Diagnostic       string
}

type ScriptBroker interface {
	RunScriptTool(ctx context.Context, call *ScriptCall) (ScriptResult, error)
}

func (e *Engine) ReadResource(ctx context.Context, activation *Activation, relPath string) ([]byte, error) {
	if ctx == nil {
		return nil, errNilArgument("ctx")
	}
	loaded, err := e.applyActivation(activation)
	if err != nil {
		return nil, err
	}
	entry, err := snapshotEntry(activation.Snapshot, relPath)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(entry.Path, "scripts/") {
		return nil, Errorf(ErrorCodeSkillUnavailable, "skill scripts execute only through the broker")
	}
	content, err := e.readVerified(loaded, entry)
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > e.maxResource {
		return nil, Errorf(ErrorCodeSkillInvalid, "skill resource exceeds the resource bound")
	}
	e.logger.DebugContext(ctx, "skill resource read",
		"component", "skills",
		"skill_id", activation.SkillID,
		"path", entry.Path,
		"bytes", len(content))
	return content, nil
}

func (e *Engine) ResolveSessionActivation(ctx context.Context, skillID, digest, policyVersion string) (Activation, string, error) {
	if ctx == nil {
		return Activation{}, "", errNilArgument("ctx")
	}
	if strings.TrimSpace(skillID) == "" || strings.TrimSpace(digest) == "" {
		return Activation{}, "", Errorf(ErrorCodeInvalidArgument, "skill id and digest must not be empty")
	}
	if policyVersion != e.policy {
		return Activation{}, "", Errorf(ErrorCodeSkillUnavailable, "skill activation policy version is not current")
	}
	e.mu.RLock()
	loaded, ok := e.entries[skillID]
	var files []FileEntry
	var loadedDigest string
	if ok {
		loadedDigest = loaded.record.Digest
		files = append([]FileEntry(nil), loaded.files...)
	}
	e.mu.RUnlock()
	if !ok || loadedDigest != digest {
		return Activation{}, "", Errorf(ErrorCodeSkillUnavailable, "skill activation is not current")
	}
	record, err := e.registry.Get(ctx, skillID)
	if err != nil {
		if fault.HasCode(err, ErrorCodeSkillNotFound) {
			return Activation{}, "", Errorf(ErrorCodeSkillUnavailable, "skill is not active")
		}
		return Activation{}, "", err
	}
	if record.State != StateActive || record.Digest != digest {
		return Activation{}, "", Errorf(ErrorCodeSkillUnavailable, "skill is not active at the pinned digest")
	}
	grants, err := decodeCapabilities(record.Granted)
	if err != nil {
		return Activation{}, "", err
	}
	return Activation{
		SkillID:       record.ID,
		Digest:        record.Digest,
		Grants:        grants,
		PolicyVersion: e.policy,
		Snapshot: Snapshot{
			Digest: record.Digest,
			Files:  files,
		},
	}, record.AcceptedTaintSource, nil
}

func (e *Engine) ResolveAndVerifyScript(ctx context.Context, skillID, relPath, expectedSHA256 string) (content []byte, actualSHA256 string, err error) {
	if ctx == nil {
		return nil, "", errNilArgument("ctx")
	}
	if strings.TrimSpace(skillID) == "" {
		return nil, "", Errorf(ErrorCodeInvalidArgument, "skill id must not be empty")
	}
	if err := validateScriptRelPath(relPath); err != nil {
		return nil, "", Errorf(ErrorCodeInvalidArgument, "%s", err.Error())
	}
	record, err := e.registry.Get(ctx, skillID)
	if err != nil {
		if fault.HasCode(err, ErrorCodeSkillNotFound) {
			return nil, "", Errorf(ErrorCodeSkillUnavailable, "skill is not active")
		}
		return nil, "", err
	}
	if record.State != StateActive {
		return nil, "", Errorf(ErrorCodeSkillUnavailable, "skill is not active")
	}
	grants, err := decodeCapabilities(record.Granted)
	if err != nil {
		return nil, "", err
	}
	if !slicesContains(grants, e.scriptCapability) {
		return nil, "", Errorf(ErrorCodeSkillUnavailable, "skill grant does not cover script execution")
	}
	e.mu.RLock()
	loaded, ok := e.entries[record.ID]
	e.mu.RUnlock()
	if !ok || loaded == nil || loaded.record.Digest != record.Digest {
		return nil, "", Errorf(ErrorCodeSkillUnavailable, "skill package is not loaded at the active digest")
	}
	entry, err := snapshotEntry(Snapshot{Digest: record.Digest, Files: loaded.files}, relPath)
	if err != nil {
		return nil, "", err
	}
	if !strings.HasPrefix(entry.Path, "scripts/") {
		return nil, "", Errorf(ErrorCodeSkillUnavailable, "only bundled scripts under scripts/ are allowed")
	}
	if entry.Size > e.maxResource {
		return nil, "", Errorf(ErrorCodeSkillInvalid, "skill script exceeds the resource bound")
	}
	content, err = e.readVerified(loaded, entry)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(content)
	actualSHA256 = hex.EncodeToString(sum[:])
	if expectedSHA256 != "" && actualSHA256 != expectedSHA256 {
		return nil, "", Errorf(ErrorCodeSkillDigestChanged, "trigger script digest does not match pinned sha256")
	}
	return content, actualSHA256, nil
}

func (e *Engine) RunScript(ctx context.Context, broker ScriptBroker, activation *Activation, relPath string, args []string, stagingDir string, approval any) (ScriptResult, error) {
	if ctx == nil {
		return ScriptResult{}, errNilArgument("ctx")
	}
	if broker == nil {
		return ScriptResult{}, errNilArgument("broker")
	}
	loaded, err := e.applyActivation(activation)
	if err != nil {
		return ScriptResult{}, err
	}
	entry, err := snapshotEntry(activation.Snapshot, relPath)
	if err != nil {
		return ScriptResult{}, err
	}
	if !strings.HasPrefix(entry.Path, "scripts/") {
		return ScriptResult{}, Errorf(ErrorCodeSkillUnavailable, "only bundled scripts execute through the broker")
	}
	if !slicesContains(activation.Grants, e.scriptCapability) {
		e.logger.InfoContext(ctx, "skill script denied",
			"component", "skills",
			"skill_id", activation.SkillID,
			"capability", e.scriptCapability)
		return ScriptResult{}, Errorf(ErrorCodeSkillUnavailable, "skill grant does not cover script execution")
	}
	if entry.Size > e.maxResource {
		return ScriptResult{}, Errorf(ErrorCodeSkillInvalid, "skill script exceeds the resource bound")
	}
	content, err := e.readVerified(loaded, entry)
	if err != nil {
		return ScriptResult{}, err
	}
	runDir, staged, err := stageScriptRun(stagingDir, activation.Digest, path.Base(entry.Path), content)
	if err != nil {
		return ScriptResult{}, err
	}
	defer func() { _ = os.RemoveAll(runDir) }()
	e.logger.InfoContext(ctx, "skill script started",
		"component", "skills",
		"skill_id", activation.SkillID,
		"capability", e.scriptCapability,
		"args", len(args))
	result, err := broker.RunScriptTool(ctx, &ScriptCall{
		ToolName:    e.scriptTool,
		Capability:  e.scriptCapability,
		Script:      staged,
		Args:        append([]string(nil), args...),
		Approval:    approval,
		SkillID:     activation.SkillID,
		SkillDigest: activation.Digest,
		RelPath:     entry.Path,
		RunDir:      runDir,
	})
	if err != nil {
		if preserveScriptBrokerError(err) {
			return ScriptResult{}, err
		}
		return ScriptResult{}, codedError(ErrorCodeSkillUnavailable, "skill script failed", err)
	}
	return result, nil
}

func preserveScriptBrokerError(err error) bool {
	if err == nil {
		return false
	}
	var np *toolbroker.NotPerformedError
	if errors.As(err, &np) {
		return true
	}
	if _, ok := fault.CodeOf[toolbroker.ResultClass](err); ok {
		return true
	}
	if fault.HasCode(err, sandbox.ErrorCodeSandboxUnavailable) {
		return true
	}
	return fault.HasCode(err, ErrorCodeSkillInvalid) || fault.HasCode(err, ErrorCodeSkillDigestChanged)
}

func (e *Engine) applyActivation(activation *Activation) (*loadedPackage, error) {
	if activation == nil {
		return nil, errNilArgument("activation")
	}
	if strings.TrimSpace(activation.SkillID) == "" || strings.TrimSpace(activation.Digest) == "" {
		return nil, Errorf(ErrorCodeInvalidArgument, "activation must pin skill id and digest")
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	loaded, ok := e.entries[activation.SkillID]
	if !ok || loaded.record.Digest != activation.Digest {
		return nil, Errorf(ErrorCodeSkillUnavailable, "skill activation is not current")
	}
	return loaded, nil
}

func snapshotEntry(snapshot Snapshot, relPath string) (FileEntry, error) {
	if strings.TrimSpace(relPath) == "" {
		return FileEntry{}, Errorf(ErrorCodeInvalidArgument, "resource path must not be empty")
	}
	cleaned := path.Clean(relPath)
	if path.IsAbs(relPath) || cleaned == ".." || strings.HasPrefix(cleaned, "../") || cleaned != relPath {
		return FileEntry{}, Errorf(ErrorCodeSkillInvalid, "resource path escapes the skill root")
	}
	for _, entry := range snapshot.Files {
		if entry.Path == cleaned {
			return entry, nil
		}
	}
	return FileEntry{}, Errorf(ErrorCodeSkillUnavailable, "skill resource is not available")
}

func (e *Engine) readVerified(loaded *loadedPackage, entry FileEntry) ([]byte, error) {
	origin, err := parseLocalOrigin(loaded.record.Origin)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(origin.Root)
	if err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "skill content is not accessible")
	}
	defer func() { _ = root.Close() }()
	handle, err := root.Open(entry.Path)
	if err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "skill content is not accessible")
	}
	content, err := io.ReadAll(io.LimitReader(handle, maxSkillFileBytes+1))
	_ = handle.Close()
	if err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "skill content is not accessible")
	}
	sum := sha256.Sum256(content)
	if hex.EncodeToString(sum[:]) != entry.Digest {
		return nil, Errorf(ErrorCodeSkillDigestChanged, "skill content changed during activation")
	}
	return content, nil
}

func stageScriptRun(stagingDir, digest, base string, content []byte) (runDir, staged string, err error) {
	if !filepath.IsAbs(stagingDir) || filepath.Clean(stagingDir) != stagingDir {
		return "", "", Errorf(ErrorCodeInvalidArgument, "staging directory must be absolute and clean")
	}
	if err := os.MkdirAll(stagingDir, 0o700); err != nil {
		return "", "", Errorf(ErrorCodeInvalidArgument, "staging directory is not available")
	}
	info, err := os.Stat(stagingDir)
	if err != nil || !info.IsDir() {
		return "", "", Errorf(ErrorCodeInvalidArgument, "staging directory is not available")
	}
	runDir, err = os.MkdirTemp(stagingDir, "run-*")
	if err != nil {
		return "", "", codedError(ErrorCodeSkillUnavailable, "create script run directory", err)
	}
	root, err := os.OpenRoot(runDir)
	if err != nil {
		_ = os.RemoveAll(runDir)
		return "", "", codedError(ErrorCodeSkillUnavailable, "open script run directory", err)
	}
	defer func() { _ = root.Close() }()
	prefix := digest
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}
	filename := prefix + "-" + base
	staged = filepath.Join(runDir, filename)
	f, err := root.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o400)
	if err != nil {
		_ = os.RemoveAll(runDir)
		return "", "", codedError(ErrorCodeSkillUnavailable, "stage skill script", err)
	}
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		_ = os.RemoveAll(runDir)
		return "", "", codedError(ErrorCodeSkillUnavailable, "stage skill script", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.RemoveAll(runDir)
		return "", "", codedError(ErrorCodeSkillUnavailable, "stage skill script", err)
	}
	if err := f.Close(); err != nil {
		_ = os.RemoveAll(runDir)
		return "", "", codedError(ErrorCodeSkillUnavailable, "stage skill script", err)
	}
	return runDir, staged, nil
}

func slicesContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
