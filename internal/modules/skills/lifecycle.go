package skills

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/anggasct/aura/internal/platform/registry"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	pendingDirName        = "pending"
	registryDirName       = "registry"
	localRegistrySubdir   = "_local"
	registryStagingPrefix = ".staging-"
	maxSweepPerCycle      = 16
	maxDoctorRows         = 1024
)

type InstallResult struct {
	ID        string
	Name      string
	Version   string
	Digest    string
	State     string
	Source    string
	Unchanged bool
	Requested []string
	Scripts   []string
	Files     []string
}

type DraftFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type DraftSpec struct {
	Name                  string
	Description           string
	Instructions          string
	License               string
	Compatibility         string
	RequestedCapabilities []string
	Scripts               []DraftFile
	References            []DraftFile
	AuthoredTaintSource   string
}

type DoctorRow struct {
	ID       string
	Name     string
	State    string
	Digest   string
	Origin   string
	Findings []string
}

type ConflictGroup struct {
	Name string
	IDs  []string
}

type DoctorReport struct {
	Rows      []DoctorRow
	Conflicts []ConflictGroup
}

func (e *Engine) checkStageDraft(ctx context.Context, name, description, root string) (string, error) {
	if ctx == nil {
		return "", errNilArgument("ctx")
	}
	if !validSkillName(name) {
		return "", Errorf(ErrorCodeInvalidArgument, "skill name is not valid")
	}
	if !validSkillDescription(description) {
		return "", Errorf(ErrorCodeInvalidArgument, "skill description is not valid")
	}
	scope, ok := e.scopeForRoot(root)
	if !ok {
		return "", Errorf(ErrorCodeInvalidArgument, "staging root is not configured")
	}
	pkgdir := filepath.Join(root, pendingDirName, name)
	if _, err := os.Stat(pkgdir); err == nil {
		return "", Errorf(ErrorCodeInvalidArgument, "skill draft already exists")
	}
	return scope, nil
}

func (e *Engine) StageDraft(ctx context.Context, name, description, root string) (ScanSummary, error) {
	return e.StageDraftPackage(ctx, &DraftSpec{
		Name:        name,
		Description: description,
	}, root, nil)
}

func (e *Engine) StageDraftPackage(ctx context.Context, spec *DraftSpec, root string, secretScreen secret.Screen) (ScanSummary, error) {
	if spec == nil {
		return ScanSummary{}, errNilArgument("spec")
	}
	scope, err := e.checkStageDraft(ctx, spec.Name, spec.Description, root)
	if err != nil {
		return ScanSummary{}, err
	}
	maxInstr := maxInstructionRunes
	if e.maxRunes > 0 && e.maxRunes < maxInstr {
		maxInstr = e.maxRunes
	}
	if spec.Instructions != "" && !utf8.ValidString(spec.Instructions) {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill instructions are not valid")
	}
	if spec.License != "" && !validOptionalSingleLine(spec.License, maxLicenseBytes) {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill license is not valid")
	}
	if spec.Compatibility != "" && !validOptionalSingleLine(spec.Compatibility, maxCompatibilityBytes) {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill compatibility is not valid")
	}
	grants, err := normalizeGrants(spec.RequestedCapabilities)
	if err != nil {
		return ScanSummary{}, err
	}
	if len(grants) > maxRequestedCapCount || len(grants) > maxAllowedTools {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "requested capabilities exceed limit")
	}
	allowedTools := strings.Join(grants, " ")
	if len(allowedTools) > maxAllowedToolsBytes {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "requested capabilities exceed byte limit")
	}
	stagedFiles, filesBytes, err := prepareDraftFiles(spec.Scripts, spec.References)
	if err != nil {
		return ScanSummary{}, err
	}
	front, err := yaml.Marshal(struct {
		Name          string `yaml:"name"`
		Description   string `yaml:"description"`
		License       string `yaml:"license,omitempty"`
		Compatibility string `yaml:"compatibility,omitempty"`
		AllowedTools  string `yaml:"allowed-tools,omitempty"`
	}{
		Name:          spec.Name,
		Description:   spec.Description,
		License:       spec.License,
		Compatibility: spec.Compatibility,
		AllowedTools:  allowedTools,
	})
	if err != nil {
		return ScanSummary{}, codedError(ErrorCodeSkillUnavailable, "stage skill draft", err)
	}
	body := spec.Instructions
	if body == "" {
		body = "# " + spec.Name + "\n\n" + spec.Description + "\n"
	} else if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	if utf8.RuneCountInString(body) > maxInstr {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill instructions are not valid")
	}
	document := "---\n" + string(front) + "---\n" + body
	if len(document)+filesBytes > maxDraftTotalBytes {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill draft exceeds maximum total size")
	}
	if err := screenDraftSecrets(spec, stagedFiles, secretScreen); err != nil {
		return ScanSummary{}, err
	}

	pending := filepath.Join(root, pendingDirName)
	if err := os.MkdirAll(pending, 0o700); err != nil {
		return ScanSummary{}, codedError(ErrorCodeSkillUnavailable, "prepare staging area", err)
	}
	pkgdir := filepath.Join(pending, spec.Name)
	if err := os.Mkdir(pkgdir, 0o700); err != nil {
		if os.IsExist(err) {
			return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill draft already exists")
		}
		return ScanSummary{}, codedError(ErrorCodeSkillUnavailable, "prepare staging area", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(pkgdir)
		}
	}()

	if err := atomicWriteFile(pkgdir, "SKILL.md", []byte(document)); err != nil {
		return ScanSummary{}, err
	}
	for i := range stagedFiles {
		fullPath := filepath.Join(pkgdir, filepath.FromSlash(stagedFiles[i].Path))
		if err := atomicWriteFile(filepath.Dir(fullPath), filepath.Base(fullPath), []byte(stagedFiles[i].Content)); err != nil {
			return ScanSummary{}, err
		}
	}
	result := ScanDir(ctx, pkgdir, scope)
	if result.Err != nil {
		return ScanSummary{}, result.Err
	}
	if len(result.Findings) > 0 || result.Scanned == nil || result.Scanned.Manifest == nil {
		return ScanSummary{}, Errorf(ErrorCodeSkillInvalid, "staged draft is not valid")
	}
	summary, findings, err := registerResultWithOrigin(ctx, e.registry, pkgdir, scope, OriginPending, spec.AuthoredTaintSource, result)
	if err != nil {
		return ScanSummary{}, err
	}
	if len(findings) > 0 {
		return ScanSummary{}, Errorf(ErrorCodeSkillInvalid, "staged draft is not valid")
	}
	if !summary.Inserted {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill draft already exists")
	}
	committed = true
	return summary, nil
}

func (e *Engine) StageRevisionDraft(ctx context.Context, spec *DraftSpec, root string, secretScreen secret.Screen) (ScanSummary, error) {
	if spec == nil {
		return ScanSummary{}, errNilArgument("spec")
	}
	if ctx == nil {
		return ScanSummary{}, errNilArgument("ctx")
	}
	if !validSkillName(spec.Name) {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill name is not valid")
	}
	if !validSkillDescription(spec.Description) {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill description is not valid")
	}
	scope, ok := e.scopeForRoot(root)
	if !ok {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "staging root is not configured")
	}
	maxInstr := maxInstructionRunes
	if e.maxRunes > 0 && e.maxRunes < maxInstr {
		maxInstr = e.maxRunes
	}
	if spec.Instructions != "" && !utf8.ValidString(spec.Instructions) {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill instructions are not valid")
	}
	if spec.License != "" && !validOptionalSingleLine(spec.License, maxLicenseBytes) {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill license is not valid")
	}
	if spec.Compatibility != "" && !validOptionalSingleLine(spec.Compatibility, maxCompatibilityBytes) {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill compatibility is not valid")
	}
	grants, err := normalizeGrants(spec.RequestedCapabilities)
	if err != nil {
		return ScanSummary{}, err
	}
	if len(grants) > maxRequestedCapCount || len(grants) > maxAllowedTools {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "requested capabilities exceed limit")
	}
	allowedTools := strings.Join(grants, " ")
	if len(allowedTools) > maxAllowedToolsBytes {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "requested capabilities exceed byte limit")
	}
	stagedFiles, filesBytes, err := prepareDraftFiles(spec.Scripts, spec.References)
	if err != nil {
		return ScanSummary{}, err
	}
	front, err := yaml.Marshal(struct {
		Name          string `yaml:"name"`
		Description   string `yaml:"description"`
		License       string `yaml:"license,omitempty"`
		Compatibility string `yaml:"compatibility,omitempty"`
		AllowedTools  string `yaml:"allowed-tools,omitempty"`
	}{
		Name:          spec.Name,
		Description:   spec.Description,
		License:       spec.License,
		Compatibility: spec.Compatibility,
		AllowedTools:  allowedTools,
	})
	if err != nil {
		return ScanSummary{}, codedError(ErrorCodeSkillUnavailable, "stage skill draft", err)
	}
	body := spec.Instructions
	if body == "" {
		body = "# " + spec.Name + "\n\n" + spec.Description + "\n"
	} else if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	if utf8.RuneCountInString(body) > maxInstr {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill instructions are not valid")
	}
	document := "---\n" + string(front) + "---\n" + body
	if len(document)+filesBytes > maxDraftTotalBytes {
		return ScanSummary{}, Errorf(ErrorCodeInvalidArgument, "skill draft exceeds maximum total size")
	}
	if err := screenDraftSecrets(spec, stagedFiles, secretScreen); err != nil {
		return ScanSummary{}, err
	}

	pending := filepath.Join(root, pendingDirName)
	if err := os.MkdirAll(pending, 0o700); err != nil {
		return ScanSummary{}, codedError(ErrorCodeSkillUnavailable, "prepare staging area", err)
	}
	tempDir := filepath.Join(pending, ".staging-"+rand.Text())
	if err := os.Mkdir(tempDir, 0o700); err != nil {
		return ScanSummary{}, codedError(ErrorCodeSkillUnavailable, "prepare staging area", err)
	}
	defer func() { _ = os.RemoveAll(tempDir) }()

	if err := atomicWriteFile(tempDir, "SKILL.md", []byte(document)); err != nil {
		return ScanSummary{}, err
	}
	for i := range stagedFiles {
		fullPath := filepath.Join(tempDir, filepath.FromSlash(stagedFiles[i].Path))
		if err := atomicWriteFile(filepath.Dir(fullPath), filepath.Base(fullPath), []byte(stagedFiles[i].Content)); err != nil {
			return ScanSummary{}, err
		}
	}
	tempResult := ScanDir(ctx, tempDir, scope)
	if tempResult.Err != nil {
		return ScanSummary{}, tempResult.Err
	}
	if len(tempResult.Findings) > 0 || tempResult.Scanned == nil || tempResult.Scanned.Manifest == nil {
		return ScanSummary{}, Errorf(ErrorCodeSkillInvalid, "staged draft is not valid")
	}
	digest12 := tempResult.Scanned.Digest[:shortDigestLen]
	nameParent := filepath.Join(pending, spec.Name)
	if err := os.MkdirAll(nameParent, 0o700); err != nil {
		return ScanSummary{}, codedError(ErrorCodeSkillUnavailable, "prepare revision staging area", err)
	}
	pkgdir := filepath.Join(nameParent, digest12)
	if _, statErr := os.Stat(pkgdir); statErr != nil {
		if !os.IsNotExist(statErr) {
			return ScanSummary{}, codedError(ErrorCodeSkillUnavailable, "check revision staging area", statErr)
		}
		if err := os.Rename(tempDir, pkgdir); err != nil {
			return ScanSummary{}, codedError(ErrorCodeSkillUnavailable, "place staged revision", err)
		}
	}
	finalResult := ScanDir(ctx, pkgdir, scope)
	if finalResult.Err != nil {
		return ScanSummary{}, finalResult.Err
	}
	if len(finalResult.Findings) > 0 || finalResult.Scanned == nil || finalResult.Scanned.Manifest == nil || finalResult.Scanned.Digest != tempResult.Scanned.Digest {
		return ScanSummary{}, Errorf(ErrorCodeSkillInvalid, "staged revision failed digest verification")
	}
	originInfo := &localOrigin{
		Kind:                OriginPending,
		Scope:               scope,
		Root:                pkgdir,
		AuthoredTaintSource: spec.AuthoredTaintSource,
	}
	summary, findings, err := registerRevisionWithLocalOrigin(ctx, e.registry, originInfo, finalResult)
	if err != nil {
		return ScanSummary{}, err
	}
	if len(findings) > 0 {
		return ScanSummary{}, Errorf(ErrorCodeSkillInvalid, "staged draft is not valid")
	}
	return summary, nil
}

func registerRevisionWithLocalOrigin(ctx context.Context, reg Registry, originInfo *localOrigin, result ScanResult) (ScanSummary, []string, error) {
	if requeuer, ok := reg.(interface {
		RequeueScan(ctx context.Context, record *Record) (bool, error)
	}); ok {
		rec, summary, findings, err := buildScanRecord(originInfo, result)
		if err != nil {
			return ScanSummary{}, findings, err
		}
		inserted, err := requeuer.RequeueScan(ctx, rec)
		if err != nil {
			return ScanSummary{}, findings, err
		}
		summary.Inserted = inserted
		return summary, findings, nil
	}
	return registerResultWithLocalOrigin(ctx, reg, originInfo, result)
}

func buildScanRecord(originInfo *localOrigin, result ScanResult) (*Record, ScanSummary, []string, error) {
	if result.Err != nil {
		return nil, ScanSummary{}, nil, result.Err
	}
	dir := originInfo.Root
	scope := originInfo.Scope
	scanned := result.Scanned
	if scanned == nil {
		digest := quarantineDigest(scope, dirBase(dir), result.Findings)
		scanned = &ScannedDir{Scope: scope, Name: dirBase(dir), Digest: digest}
	}
	if scanned.Name == "" {
		scanned.Name = dirBase(dir)
	}
	origin, err := json.Marshal(originInfo)
	if err != nil {
		return nil, ScanSummary{}, nil, codedError(ErrorCodeSkillInvalid, "encode skill origin", err)
	}
	findings := append([]string(nil), result.Findings...)
	validation, err := json.Marshal(findings)
	if err != nil {
		return nil, ScanSummary{}, nil, codedError(ErrorCodeSkillInvalid, "encode skill findings", err)
	}
	requested := []string{}
	if scanned.Manifest != nil {
		requested = append(requested, scanned.Manifest.AllowedTools...)
	}
	requestedJSON, err := json.Marshal(requested)
	if err != nil {
		return nil, ScanSummary{}, nil, codedError(ErrorCodeSkillInvalid, "encode requested capabilities", err)
	}
	id := scope + "/" + scanned.Name + "@" + scanned.Digest[:shortDigestLen]
	rec := &Record{
		ID:         id,
		Name:       scanned.Name,
		Origin:     string(origin),
		Digest:     scanned.Digest,
		State:      StateQuarantined,
		Validation: string(validation),
		Requested:  string(requestedJSON),
		Granted:    "[]",
	}
	return rec, ScanSummary{
		ID:     id,
		Digest: scanned.Digest,
		Valid:  len(findings) == 0,
	}, findings, nil
}

func (e *Engine) AcceptAndSupersede(ctx context.Context, id, expectedDigest string, grants []string, taintSource string) (string, error) {
	_, _, encoded, _, err := e.prepareAccept(ctx, id, expectedDigest, grants, false)
	if err != nil {
		return "", err
	}
	var superseded []string
	if superseder, ok := e.registry.(interface {
		AcceptAndSupersede(ctx context.Context, id, digest, granted, taintSource string) ([]string, error)
	}); ok {
		superseded, err = superseder.AcceptAndSupersede(ctx, id, expectedDigest, encoded, taintSource)
	} else {
		superseded, err = e.registry.AcceptSkill(ctx, id, expectedDigest, encoded, taintSource)
	}
	if err != nil {
		return "", err
	}
	afterCtx := context.WithoutCancel(ctx)
	sqlite.OnTxComplete(ctx, func() {
		_ = e.finishAccept(afterCtx, id, expectedDigest, superseded)
	}, nil)
	if len(superseded) > 0 {
		return superseded[0], nil
	}
	return "", nil
}

func (e *Engine) RetireSkill(ctx context.Context, id, reason string) error {
	if ctx == nil {
		return errNilArgument("ctx")
	}
	if strings.TrimSpace(id) == "" {
		return Errorf(ErrorCodeInvalidArgument, "skill id must not be empty")
	}
	if retirer, ok := e.registry.(interface {
		RetireSkill(ctx context.Context, id, reason string) error
	}); ok {
		if err := retirer.RetireSkill(ctx, id, reason); err != nil {
			return err
		}
	} else if err := e.registry.DisableSkill(ctx, id); err != nil {
		return err
	}
	sqlite.OnTxComplete(ctx, func() {
		e.evict(id)
	}, nil)
	return nil
}

func (e *Engine) RestoreSkill(ctx context.Context, disableID, restoreID, expectedRestoreDigest, reason string) error {
	if ctx == nil {
		return errNilArgument("ctx")
	}
	restoreDigest := expectedRestoreDigest
	if restoreID != "" {
		rec, err := e.registry.Get(ctx, restoreID)
		if err != nil {
			return err
		}
		if expectedRestoreDigest != "" && rec.Digest != expectedRestoreDigest {
			return Errorf(ErrorCodeSkillDigestChanged, "restore skill digest mismatch")
		}
		if restoreDigest == "" {
			restoreDigest = rec.Digest
		}
		origin, err := parseLocalOrigin(rec.Origin)
		if err != nil {
			return Errorf(ErrorCodeSkillInvalid, "restore skill origin is not valid")
		}
		res := ScanDir(ctx, origin.Root, origin.Scope)
		if res.Err != nil || len(res.Findings) > 0 || res.Scanned == nil || res.Scanned.Digest != rec.Digest {
			return Errorf(ErrorCodeSkillDigestChanged, "restore skill on disk failed digest verification")
		}
	}
	restorer, ok := e.registry.(interface {
		RestoreSkill(ctx context.Context, disableID, restoreID, expectedRestoreDigest, reason string) error
	})
	if !ok {
		return Errorf(ErrorCodeSkillUnavailable, "skill store does not support restore")
	}
	if err := restorer.RestoreSkill(ctx, disableID, restoreID, restoreDigest, reason); err != nil {
		return err
	}
	afterCtx := context.WithoutCancel(ctx)
	sqlite.OnTxComplete(ctx, func() {
		if disableID != "" {
			e.evict(disableID)
		}
		if restoreID != "" {
			e.evict(restoreID)
			e.indexOne(afterCtx, restoreID, restoreDigest)
		}
	}, nil)
	return nil
}

func validOptionalSingleLine(value string, maxRunes int) bool {
	if !utf8.ValidString(value) || utf8.RuneCountInString(value) > maxRunes {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func prepareDraftFiles(scripts, references []DraftFile) ([]DraftFile, int, error) {
	if len(scripts) > maxDraftFileCount {
		return nil, 0, Errorf(ErrorCodeInvalidArgument, "scripts exceed maximum file count")
	}
	if len(references) > maxDraftFileCount {
		return nil, 0, Errorf(ErrorCodeInvalidArgument, "references exceed maximum file count")
	}
	seenFold := map[string]struct{}{"skill.md": {}}
	out := make([]DraftFile, 0, len(scripts)+len(references))
	totalBytes := 0
	addGroup := func(prefix string, files []DraftFile) error {
		for i := range files {
			relPath, err := normalizeDraftFilePath(prefix, files[i].Path)
			if err != nil {
				return err
			}
			fold := strings.ToLower(relPath)
			if _, exists := seenFold[fold]; exists {
				return Errorf(ErrorCodeInvalidArgument, "duplicate or colliding draft file path")
			}
			if files[i].Content == "" || !utf8.ValidString(files[i].Content) || len(files[i].Content) > maxDraftFileBytes {
				return Errorf(ErrorCodeInvalidArgument, "draft file content is not valid")
			}
			seenFold[fold] = struct{}{}
			totalBytes += len(files[i].Content)
			out = append(out, DraftFile{Path: relPath, Content: files[i].Content})
		}
		return nil
	}
	if err := addGroup("scripts/", scripts); err != nil {
		return nil, 0, err
	}
	if err := addGroup("references/", references); err != nil {
		return nil, 0, err
	}
	return out, totalBytes, nil
}

func normalizeDraftFilePath(prefix, raw string) (string, error) {
	if raw == "" || len(raw) > maxDraftFilePathBytes {
		return "", Errorf(ErrorCodeInvalidArgument, "draft file path is not valid")
	}
	if strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") || strings.ContainsAny(raw, "\\\x00") {
		return "", Errorf(ErrorCodeInvalidArgument, "draft file path is not valid")
	}
	relPath := raw
	if !strings.HasPrefix(relPath, prefix) {
		relPath = prefix + relPath
	}
	if len(relPath) > maxDraftFilePathBytes {
		return "", Errorf(ErrorCodeInvalidArgument, "draft file path is not valid")
	}
	segments := strings.Split(relPath, "/")
	if len(segments) < 2 || len(segments) > maxPackageDepth {
		return "", Errorf(ErrorCodeInvalidArgument, "draft file path depth is not valid")
	}
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." || !validComponent(seg) {
			return "", Errorf(ErrorCodeInvalidArgument, "draft file path segment is not valid")
		}
	}
	return relPath, nil
}

func screenDraftSecrets(spec *DraftSpec, files []DraftFile, screen secret.Screen) error {
	fields := []string{spec.Description, spec.Instructions, spec.Compatibility, spec.License}
	for _, text := range fields {
		if text == "" {
			continue
		}
		if _, matched := secret.MatchSensitive(text, screen); matched {
			return Errorf(ErrorCodeSkillInvalid, "skill draft contains sensitive credential material")
		}
	}
	for i := range files {
		if _, matched := secret.MatchSensitive(files[i].Content, screen); matched {
			return Errorf(ErrorCodeSkillInvalid, "skill draft contains sensitive credential material")
		}
	}
	return nil
}

func (e *Engine) scopeForRoot(root string) (string, bool) {
	for _, configured := range e.roots {
		if configured.dir == root {
			return configured.scope, true
		}
	}
	return "", false
}

func atomicWriteFile(dir, name string, content []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return codedError(ErrorCodeSkillUnavailable, "prepare skill directory", err)
	}
	tmp, err := os.CreateTemp(dir, ".draft-*")
	if err != nil {
		return codedError(ErrorCodeSkillUnavailable, "stage skill draft", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return codedError(ErrorCodeSkillUnavailable, "stage skill draft", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return codedError(ErrorCodeSkillUnavailable, "stage skill draft", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return codedError(ErrorCodeSkillUnavailable, "stage skill draft", err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		_ = os.Remove(tmpName)
		return codedError(ErrorCodeSkillUnavailable, "stage skill draft", err)
	}
	final := filepath.Join(dir, name)
	if err := os.Link(tmpName, final); err != nil {
		_ = os.Remove(tmpName)
		if os.IsExist(err) {
			return Errorf(ErrorCodeInvalidArgument, "skill draft already exists")
		}
		return codedError(ErrorCodeSkillUnavailable, "stage skill draft", err)
	}
	_ = os.Remove(tmpName)
	dirHandle, err := os.Open(dir)
	if err != nil {
		return codedError(ErrorCodeSkillUnavailable, "stage skill draft", err)
	}
	syncErr := dirHandle.Sync()
	closeErr := dirHandle.Close()
	if syncErr != nil {
		return codedError(ErrorCodeSkillUnavailable, "stage skill draft", syncErr)
	}
	if closeErr != nil {
		return codedError(ErrorCodeSkillUnavailable, "stage skill draft", closeErr)
	}
	return nil
}

func (e *Engine) Disable(ctx context.Context, id string) error {
	if err := e.prepareDisable(ctx, id); err != nil {
		return err
	}
	if err := e.commitDisable(ctx, id); err != nil {
		return err
	}
	e.finishDisable(ctx, id)
	return nil
}

func (e *Engine) prepareDisable(ctx context.Context, id string) error {
	if ctx == nil {
		return errNilArgument("ctx")
	}
	if strings.TrimSpace(id) == "" {
		return Errorf(ErrorCodeInvalidArgument, "skill id must not be empty")
	}
	record, err := e.registry.Get(ctx, id)
	if err != nil {
		return err
	}
	if record.State != StateActive {
		return Errorf(ErrorCodeSkillInvalid, "skill state does not allow the transition")
	}
	return nil
}

func (e *Engine) commitDisable(ctx context.Context, id string) error {
	return e.registry.DisableSkill(ctx, id)
}

func (e *Engine) finishDisable(ctx context.Context, id string) {
	e.evict(id)
	e.logger.InfoContext(ctx, "skill disabled",
		"component", "skills",
		"skill_id", id)
}

func (e *Engine) ValidateDir(ctx context.Context, dir string) (digest string, findings []string, err error) {
	if ctx == nil {
		return "", nil, errNilArgument("ctx")
	}
	result := ScanDir(ctx, dir, "validate")
	if result.Err != nil {
		return "", nil, result.Err
	}
	if result.Scanned == nil {
		return "", result.Findings, nil
	}
	return result.Scanned.Digest, result.Findings, nil
}

func (e *Engine) ValidateRoot(ctx context.Context, root *os.Root, name string) (digest string, findings []string, err error) {
	if ctx == nil {
		return "", nil, errNilArgument("ctx")
	}
	result := ScanRoot(ctx, root, name, "validate")
	if result.Err != nil {
		return "", nil, result.Err
	}
	if result.Scanned == nil {
		return "", result.Findings, nil
	}
	return result.Scanned.Digest, result.Findings, nil
}

func (e *Engine) Doctor(ctx context.Context) (DoctorReport, error) {
	if ctx == nil {
		return DoctorReport{}, errNilArgument("ctx")
	}
	records, err := e.registry.ListAll(ctx, maxDoctorRows)
	if err != nil {
		return DoctorReport{}, err
	}
	conflicts := findConflicts(records)
	conflicted := make(map[string]bool, len(conflicts))
	for _, group := range conflicts {
		for _, id := range group.IDs {
			conflicted[id] = true
		}
	}
	report := DoctorReport{Conflicts: conflicts}
	for i := range records {
		record := &records[i]
		row := DoctorRow{
			ID:     record.ID,
			Name:   record.Name,
			State:  record.State,
			Digest: record.Digest,
			Origin: record.Origin,
		}
		if conflicted[record.ID] {
			row.State = StateConflict
		}
		var findings []string
		if record.Validation != "" && record.Validation != "[]" {
			if err := json.Unmarshal([]byte(record.Validation), &findings); err != nil {
				findings = nil
			}
		}
		row.Findings = findings
		report.Rows = append(report.Rows, row)
	}
	return report, nil
}

func findConflicts(records []Record) []ConflictGroup {
	byName := make(map[string]map[string][]string)
	for i := range records {
		record := &records[i]
		if record.State != StateActive {
			continue
		}
		origins, ok := byName[record.Name]
		if !ok {
			origins = make(map[string][]string)
			byName[record.Name] = origins
		}
		origins[record.Origin] = append(origins[record.Origin], record.ID)
	}
	groups := make([]ConflictGroup, 0)
	for name, origins := range byName {
		if len(origins) < 2 {
			continue
		}
		ids := make([]string, 0)
		for _, group := range origins {
			ids = append(ids, group...)
		}
		slices.Sort(ids)
		groups = append(groups, ConflictGroup{Name: name, IDs: ids})
	}
	slices.SortFunc(groups, func(a, b ConflictGroup) int { return strings.Compare(a.Name, b.Name) })
	return groups
}

func (e *Engine) sweepRetention(ctx context.Context) {
	if e.retention <= 0 {
		return
	}
	records, err := e.registry.ListByState(ctx, StateRejected, maxSweepPerCycle)
	if err != nil {
		e.logger.WarnContext(ctx, "skill retention sweep failed", "component", "skills")
		return
	}
	cutoff := time.Now().UTC().Add(-e.retention)
	for i := range records {
		record := &records[i]
		reviewed, err := time.Parse(time.RFC3339Nano, record.ReviewedAt)
		if err != nil || !reviewed.Before(cutoff) {
			continue
		}
		origin, err := parseLocalOrigin(record.Origin)
		if err != nil || (origin.Kind != OriginPending && origin.Kind != OriginRegistry) {
			continue
		}
		if err := e.removePackageDir(origin.Root, origin.Scope); err != nil {
			e.logger.WarnContext(ctx, "skill retention sweep failed",
				"component", "skills",
				"skill_id", record.ID)
			continue
		}
		e.logger.InfoContext(ctx, "skill draft collected",
			"component", "skills",
			"skill_id", record.ID)
	}
}

func (e *Engine) removePackageDir(dir, scope string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return Errorf(ErrorCodeInvalidArgument, "package directory must be absolute and clean")
	}
	isPending := e.isPendingOriginDir(dir, scope)
	isRegistry := e.isRegistryOriginDir(dir, scope)
	if !isPending && !isRegistry {
		return Errorf(ErrorCodeInvalidArgument, "package directory is not staged content")
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if isRegistry {
		e.pruneEmptyRegistryParents(dir, scope)
	}
	return nil
}

func (e *Engine) pruneEmptyRegistryParents(dir, scope string) {
	var regBase string
	for _, root := range e.roots {
		if root.scope != scope {
			continue
		}
		candidate := filepath.Join(root.dir, registryDirName)
		if rel, err := filepath.Rel(candidate, dir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			regBase = candidate
			break
		}
	}
	if regBase == "" {
		return
	}
	for parent := filepath.Dir(dir); parent != regBase && parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
		if err := os.Remove(parent); err != nil {
			break
		}
	}
}

func skillExtractLimits() registry.ExtractLimits {
	return registry.ExtractLimits{
		MaxCompressedBytes: maxPackageTotalBytes,
		MaxExpandedBytes:   maxPackageTotalBytes,
		MaxFileBytes:       maxPackageTotalBytes,
		MaxEntries:         maxPackageFiles,
		MaxDepth:           8,
		MaxPathBytes:       512,
	}
}

func (e *Engine) InstallFromRegistry(ctx context.Context, resolved *registry.ResolvedSkill, client *registry.Client, targetRoot string) (*InstallResult, error) {
	if ctx == nil || resolved == nil || client == nil {
		return nil, errNilArgument("registry install arguments")
	}
	scope, ok := e.scopeForRoot(targetRoot)
	if !ok {
		return nil, Errorf(ErrorCodeInvalidArgument, "target skill root is not configured")
	}
	regBase := filepath.Join(targetRoot, registryDirName)
	if err := os.MkdirAll(regBase, 0o700); err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "registry skill directory cannot be created")
	}
	regRoot, err := os.OpenRoot(regBase)
	if err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "registry skill directory cannot be opened")
	}
	defer func() { _ = regRoot.Close() }()

	stagingRel := registryStagingPrefix + rand.Text()
	if err := regRoot.Mkdir(stagingRel, 0o700); err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "skill staging directory cannot be created")
	}
	defer func() { _ = regRoot.RemoveAll(stagingRel) }()

	stageRoot, err := regRoot.OpenRoot(stagingRel)
	if err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "skill staging directory cannot be opened")
	}
	if err := client.FetchAndExtract(ctx, resolved.Artifact, stageRoot, skillExtractLimits()); err != nil {
		_ = stageRoot.Close()
		return nil, err
	}
	res := ScanRoot(ctx, stageRoot, resolved.Entry.ID, scope)
	_ = stageRoot.Close()
	if res.Err != nil {
		return nil, res.Err
	}
	if len(res.Findings) > 0 {
		return nil, Errorf(ErrorCodeSkillInvalid, "skill package failed validation: %s", strings.Join(res.Findings, ", "))
	}
	if res.Scanned == nil || res.Scanned.Manifest == nil {
		return nil, Errorf(ErrorCodeSkillInvalid, "skill package manifest is missing")
	}
	if res.Scanned.Name != resolved.Entry.ID {
		return nil, Errorf(ErrorCodeSkillInvalid, "skill manifest name %q does not match registry id %q", res.Scanned.Name, resolved.Entry.ID)
	}
	if subtle.ConstantTimeCompare([]byte(res.Scanned.Digest), []byte(resolved.ExpectedContentDigest())) != 1 {
		return nil, Errorf(ErrorCodeSkillInvalid, "skill package content digest does not match signed registry index")
	}

	finalRel := resolved.Entry.ID + "/" + resolved.Version.Version
	finalAbs := filepath.Join(regBase, resolved.Entry.ID, resolved.Version.Version)
	skillID := scope + "/" + res.Scanned.Name + "@" + res.Scanned.Digest[:shortDigestLen]
	if existing, unchanged := e.checkExistingInstalledSkill(ctx, skillID, res.Scanned.Digest, finalAbs, scope); unchanged {
		return buildInstallResult(skillID, resolved.Version.Version, "registry", existing.State, true, res.Scanned), nil
	}
	if err := e.checkDirOwnershipConflict(ctx, finalAbs, res.Scanned.Digest); err != nil {
		return nil, err
	}

	if err := regRoot.MkdirAll(resolved.Entry.ID, 0o700); err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "skill destination directory cannot be created")
	}
	if err := regRoot.RemoveAll(finalRel); err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "unregistered skill directory cannot be replaced")
	}
	if err := regRoot.Rename(stagingRel, finalRel); err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "skill directory cannot be placed")
	}

	origin := localOrigin{
		Kind:            OriginRegistry,
		Scope:           scope,
		Root:            finalAbs,
		RegistryID:      resolved.Entry.ID,
		RegistryVersion: resolved.Version.Version,
		ArtifactSHA256:  resolved.Artifact.SHA256,
	}
	summary, _, err := registerResultWithLocalOrigin(ctx, e.registry, &origin, res)
	if err != nil {
		_ = regRoot.RemoveAll(finalRel)
		_ = regRoot.Remove(resolved.Entry.ID)
		return nil, err
	}
	return buildInstallResult(summary.ID, resolved.Version.Version, "registry", StateQuarantined, false, res.Scanned), nil
}

func (e *Engine) InstallLocalDir(ctx context.Context, src *os.Root, dirName, targetRoot string) (*InstallResult, error) {
	if ctx == nil || src == nil {
		return nil, errNilArgument("local skill install arguments")
	}
	scope, ok := e.scopeForRoot(targetRoot)
	if !ok {
		return nil, Errorf(ErrorCodeInvalidArgument, "target skill root is not configured")
	}
	res := ScanRoot(ctx, src, dirName, scope)
	if res.Err != nil {
		return nil, res.Err
	}
	if len(res.Findings) > 0 {
		return nil, Errorf(ErrorCodeSkillInvalid, "skill package failed validation: %s", strings.Join(res.Findings, ", "))
	}
	if res.Scanned == nil || res.Scanned.Manifest == nil {
		return nil, Errorf(ErrorCodeSkillInvalid, "skill package manifest is missing")
	}
	digest12 := res.Scanned.Digest[:shortDigestLen]
	skillID := scope + "/" + res.Scanned.Name + "@" + digest12
	regBase := filepath.Join(targetRoot, registryDirName)
	finalRel := localRegistrySubdir + "/" + res.Scanned.Name + "/" + digest12
	finalAbs := filepath.Join(regBase, localRegistrySubdir, res.Scanned.Name, digest12)
	if existing, unchanged := e.checkExistingInstalledSkill(ctx, skillID, res.Scanned.Digest, finalAbs, scope); unchanged {
		return buildInstallResult(skillID, "", "local", existing.State, true, res.Scanned), nil
	}
	if err := e.checkDirOwnershipConflict(ctx, finalAbs, res.Scanned.Digest); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(regBase, 0o700); err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "registry skill directory cannot be created")
	}
	regRoot, err := os.OpenRoot(regBase)
	if err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "registry skill directory cannot be opened")
	}
	defer func() { _ = regRoot.Close() }()

	stagingRel := registryStagingPrefix + rand.Text()
	if err := regRoot.Mkdir(stagingRel, 0o700); err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "skill staging directory cannot be created")
	}
	defer func() { _ = regRoot.RemoveAll(stagingRel) }()

	stageRoot, err := regRoot.OpenRoot(stagingRel)
	if err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "skill staging directory cannot be opened")
	}
	copyErr := writeScannedFiles(stageRoot, res.Scanned)
	if copyErr == nil {
		stagedRes := ScanRoot(ctx, stageRoot, res.Scanned.Name, scope)
		if stagedRes.Err != nil || len(stagedRes.Findings) > 0 || stagedRes.Scanned == nil || stagedRes.Scanned.Digest != res.Scanned.Digest {
			copyErr = Errorf(ErrorCodeSkillInvalid, "staged local skill failed verification")
		}
	}
	_ = stageRoot.Close()
	if copyErr != nil {
		return nil, copyErr
	}

	parentRel := localRegistrySubdir + "/" + res.Scanned.Name
	if err := regRoot.MkdirAll(parentRel, 0o700); err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "skill destination directory cannot be created")
	}
	if err := regRoot.RemoveAll(finalRel); err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "unregistered skill directory cannot be replaced")
	}
	if err := regRoot.Rename(stagingRel, finalRel); err != nil {
		return nil, Errorf(ErrorCodeSkillUnavailable, "skill directory cannot be placed")
	}

	origin := localOrigin{
		Kind:  OriginRegistry,
		Scope: scope,
		Root:  finalAbs,
	}
	summary, _, err := registerResultWithLocalOrigin(ctx, e.registry, &origin, res)
	if err != nil {
		_ = regRoot.RemoveAll(finalRel)
		_ = regRoot.Remove(parentRel)
		_ = regRoot.Remove(localRegistrySubdir)
		return nil, err
	}
	return buildInstallResult(summary.ID, "", "local", StateQuarantined, false, res.Scanned), nil
}

func (e *Engine) checkDirOwnershipConflict(ctx context.Context, targetDir, expectedDigest string) error {
	records, err := e.registry.ListAll(ctx, maxConflictScan)
	if err != nil {
		return err
	}
	for i := range records {
		rec := &records[i]
		origin, parseErr := parseLocalOrigin(rec.Origin)
		if parseErr != nil {
			continue
		}
		if origin.Root == targetDir && rec.Digest != expectedDigest {
			return Errorf(ErrorCodeSkillDigestChanged, "skill version directory is already registered with a different digest")
		}
	}
	return nil
}

func (e *Engine) checkExistingInstalledSkill(ctx context.Context, skillID, expectedDigest, finalAbs, scope string) (Record, bool) {
	existing, err := e.registry.Get(ctx, skillID)
	if err != nil || existing.Digest != expectedDigest {
		return Record{}, false
	}
	diskRes := ScanDir(ctx, finalAbs, scope)
	if diskRes.Err != nil || len(diskRes.Findings) > 0 || diskRes.Scanned == nil || diskRes.Scanned.Digest != expectedDigest {
		return Record{}, false
	}
	return existing, true
}

func writeScannedFiles(dst *os.Root, scanned *ScannedDir) error {
	for _, f := range scanned.Files {
		rel := f.Path
		if parent := path.Dir(rel); parent != "." && parent != "" {
			if err := dst.MkdirAll(parent, 0o700); err != nil {
				return Errorf(ErrorCodeSkillUnavailable, "create staged skill directory")
			}
		}
		mode := os.FileMode(0o600)
		if strings.HasPrefix(rel, "scripts/") {
			mode = 0o700
		}
		file, err := dst.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return Errorf(ErrorCodeSkillUnavailable, "write staged skill file")
		}
		_, writeErr := file.Write(scanned.Contents[rel])
		syncErr := file.Sync()
		closeErr := file.Close()
		if writeErr != nil || syncErr != nil || closeErr != nil {
			return Errorf(ErrorCodeSkillUnavailable, "persist staged skill file")
		}
	}
	return nil
}

func buildInstallResult(id, version, source, state string, unchanged bool, scanned *ScannedDir) *InstallResult {
	files := make([]string, 0, len(scanned.Files))
	var scripts []string
	for _, f := range scanned.Files {
		files = append(files, f.Path)
		if strings.HasPrefix(f.Path, "scripts/") {
			scripts = append(scripts, f.Path)
		}
	}
	slices.Sort(files)
	slices.Sort(scripts)
	var requested []string
	if scanned.Manifest != nil {
		requested = append([]string(nil), scanned.Manifest.AllowedTools...)
	}
	return &InstallResult{
		ID:        id,
		Name:      scanned.Name,
		Version:   version,
		Digest:    scanned.Digest,
		State:     state,
		Source:    source,
		Unchanged: unchanged,
		Requested: requested,
		Scripts:   scripts,
		Files:     files,
	}
}
