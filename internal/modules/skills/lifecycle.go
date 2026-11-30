package skills

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	pendingDirName   = "pending"
	maxSweepPerCycle = 16
	maxDoctorRows    = 1024
)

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
		if err != nil || origin.Kind != OriginPending {
			continue
		}
		if err := removePackageDir(origin.Root); err != nil {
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

func removePackageDir(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return Errorf(ErrorCodeInvalidArgument, "package directory must be absolute and clean")
	}
	parent := filepath.Dir(dir)
	if filepath.Base(parent) != pendingDirName {
		return Errorf(ErrorCodeInvalidArgument, "package directory is not staged content")
	}
	return os.RemoveAll(dir)
}
