package storage

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	backupDatabaseFilename        = "aura.db"
	backupMatrixE2EEFilename      = "matrix_e2ee.db"
	backupManifestFilename        = "manifest.json"
	backupFilesFilename           = "files.json"
	backupConfigSubdir            = "config"
	backupKeysSubdir              = "keys"
	backupDirPrefix               = "backup-"
	BackupManifestVersion2        = 2
	BackupKEKSourceIdentity       = "identity"
	BackupKEKSourceExternal       = "external"
	BackupVerificationOK          = "ok"
	BackupVerificationDamaged     = "damaged"
	BackupVerificationUnverified  = "unverified"
	CriticalReserveMinBytes       = int64(512 * 1024 * 1024)
	CriticalReserveFraction       = 0.08
	BackupPreflightDBMultiplier   = 1.3
	DefaultManualBackupRetention  = 3
	DefaultBeforeUpdateRetention  = 3
	DefaultBeforeGoingBackMaxSets = 5
	DefaultBeforeGoingBackMaxAge  = 7 * 24 * time.Hour
	backupIdentityKeyName         = "app-identity.key"
	backupOperationConfirmKeyName = "operation-confirm.key"
	backupVAPIDKeyName            = "app-vapid.key"
	backupAstralKeyName           = "astral-local-x25519.key"
	backupCircleKeysName          = "circle-keys.json"
	backupConstitutionAnchorName  = "constitution-anchor.json"
	backupConstitutionKeysDirName = "constitution-keys"
	backupConstitutionKeysFile    = "keys.json"
	backupArchiveKeysName         = "archive-keys"
	maxBackupKeyFileBytes         = 4 << 20
)

type BackupKind string

const (
	BackupKindNightly         BackupKind = "nightly"
	BackupKindManual          BackupKind = "manual"
	BackupKindBeforeUpdate    BackupKind = "before_update"
	BackupKindBeforeGoingBack BackupKind = "before_going_back"
)

func ValidBackupKind(k BackupKind) bool {
	switch k {
	case BackupKindNightly, BackupKindManual, BackupKindBeforeUpdate, BackupKindBeforeGoingBack:
		return true
	default:
		return false
	}
}

func BackupSnapshotDirName(now time.Time) string {
	return BackupSnapshotDirNameForKind(now, BackupKindNightly)
}

func BackupSnapshotDirNameForKind(now time.Time, kind BackupKind) string {
	base := backupDirPrefix + now.UTC().Format("20060102T150405.000000000Z")
	if kind == "" || kind == BackupKindNightly {
		return base
	}
	return base + "-" + string(kind)
}

func isManagedBackupDirName(name string) bool {
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return false
	}
	return strings.HasPrefix(name, backupDirPrefix) ||
		strings.HasPrefix(name, "pre-upgrade-") ||
		strings.HasPrefix(name, "pre-update-")
}

type BackupBlobEntry struct {
	Digest       string `json:"Digest"`
	SizeBytes    int64  `json:"SizeBytes"`
	MediaType    string `json:"MediaType,omitempty"`
	RelativePath string `json:"RelativePath"`
}

type BackupFileDigest struct {
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

type BackupCounts struct {
	Sessions  int `json:"sessions"`
	Messages  int `json:"messages"`
	Facts     int `json:"facts"`
	Notes     int `json:"notes"`
	Documents int `json:"documents"`
	Blobs     int `json:"blobs"`
	Secrets   int `json:"secrets"`
}

type BackupVerification struct {
	Status              string    `json:"status"`
	VerifiedAt          time.Time `json:"verified_at,omitempty"`
	VerifiedVaultRows   int       `json:"verified_vault_rows"`
	VerifiedBlobs       int       `json:"verified_blobs"`
	SkippedErasedBlobs  int       `json:"skipped_erased_blobs"`
	ExternalKEKRequired bool      `json:"external_kek_required,omitempty"`
	FailureReason       string    `json:"failure_reason,omitempty"`
}

type BackupManifest struct {
	Version        int                         `json:"version,omitempty"`
	Kind           BackupKind                  `json:"kind,omitempty"`
	CreatedAt      time.Time                   `json:"created_at"`
	AuraVersion    string                      `json:"aura_version,omitempty"`
	SchemaVersion  int                         `json:"schema_version,omitempty"`
	DataEpoch      int64                       `json:"data_epoch,omitempty"`
	LeadEpoch      int64                       `json:"lead_epoch,omitempty"`
	ServerID       string                      `json:"server_id,omitempty"`
	KnownOrigins   []string                    `json:"known_origins,omitempty"`
	KEKSource      string                      `json:"kek_source,omitempty"`
	KEKFingerprint string                      `json:"kek_fingerprint,omitempty"`
	KeysRevoked    bool                        `json:"keys_revoked,omitempty"`
	Files          map[string]BackupFileDigest `json:"files,omitempty"`
	Counts         BackupCounts                `json:"counts,omitempty"`
	Verification   BackupVerification          `json:"verification,omitempty"`
	Blobs          []BackupBlobEntry           `json:"Blobs,omitempty"`
}

type legacyV1Manifest struct {
	CreatedAt time.Time         `json:"CreatedAt"`
	Blobs     []BackupBlobEntry `json:"Blobs"`
}

type BackupOptions struct {
	Kind              BackupKind
	DataRoot          string
	ConfigPath        string
	AuraVersion       string
	ServerID          string
	KnownOrigins      []string
	KEKSource         string
	KEKFingerprint    string
	SkipDiskPreflight bool
	Now               func() time.Time
}

type BackupPreflightErrorDetail struct {
	FreeBytes     int64 `json:"free_bytes"`
	RequiredBytes int64 `json:"required_bytes"`
}

func CheckBackupDiskPreflight(dataRoot, backupDir string) (freeBytes, requiredBytes int64, err error) {
	probePath := backupDir
	if strings.TrimSpace(probePath) == "" {
		probePath = dataRoot
	}
	if err := os.MkdirAll(probePath, 0o700); err != nil {
		return 0, 0, backupFail("create backup directory for disk preflight", err, probePath)
	}
	free, total, _, err := DiskUsage(probePath)
	if err != nil {
		return 0, 0, backupFail("check disk free space", err, probePath)
	}
	var dbBytes int64
	if strings.TrimSpace(dataRoot) != "" {
		for _, name := range []string{
			backupDatabaseFilename,
			backupDatabaseFilename + "-wal",
			backupMatrixE2EEFilename,
			backupMatrixE2EEFilename + "-wal",
		} {
			if info, statErr := os.Stat(filepath.Join(dataRoot, name)); statErr == nil && info.Mode().IsRegular() {
				dbBytes += info.Size()
			}
		}
	}
	criticalReserve := CriticalReserveMinBytes
	if total > 0 {
		pctReserve := int64(math.Ceil(float64(total) * CriticalReserveFraction))
		if pctReserve > criticalReserve {
			criticalReserve = pctReserve
		}
	}
	required := int64(math.Ceil(float64(dbBytes)*BackupPreflightDBMultiplier)) + criticalReserve
	if free < required {
		return free, required, Errorf(ErrorCodeInsufficientSpace, "insufficient disk space for backup: %d bytes free, %d bytes required", free, required)
	}
	return free, required, nil
}

func Backup(ctx context.Context, db *sql.DB, destDir string) (BackupManifest, error) {
	return BackupV2(ctx, db, destDir, &BackupOptions{
		Kind:              BackupKindManual,
		SkipDiskPreflight: true,
	})
}

// runningBackups counts the backups being written now, whoever started them.
var runningBackups atomic.Int32

// BackupRunning reports whether a backup is being written.
func BackupRunning() bool { return runningBackups.Load() > 0 }

func BackupV2(ctx context.Context, db *sql.DB, destDir string, opts *BackupOptions) (BackupManifest, error) {
	runningBackups.Add(1)
	defer runningBackups.Add(-1)
	if db == nil {
		return BackupManifest{}, errNilArgument("database handle")
	}
	if opts == nil {
		opts = &BackupOptions{}
	}
	if strings.TrimSpace(destDir) == "" {
		return BackupManifest{}, fault.New(ErrorCodeInvalidArgument, "backup destination directory is required")
	}
	kind := opts.Kind
	if kind == "" {
		kind = BackupKindNightly
	}
	if !ValidBackupKind(kind) {
		return BackupManifest{}, Errorf(ErrorCodeInvalidArgument, "invalid backup kind %q", kind)
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	if !opts.SkipDiskPreflight {
		if _, _, err := CheckBackupDiskPreflight(opts.DataRoot, filepath.Dir(destDir)); err != nil {
			return BackupManifest{}, err
		}
	}
	if err := os.MkdirAll(destDir, 0o700); err != nil {
		return BackupManifest{}, fmt.Errorf("create backup directory: %w", err)
	}

	dbDest := filepath.Join(destDir, backupDatabaseFilename)
	if _, err := os.Stat(dbDest); err == nil {
		return BackupManifest{}, errBackupDestinationConflict()
	}

	if err := vacuumSnapshot(ctx, db, dbDest); err != nil {
		return BackupManifest{}, err
	}

	filesMap := make(map[string]BackupFileDigest)
	addDigest := func(rel string) error {
		abs := filepath.Join(destDir, filepath.FromSlash(rel))
		info, err := os.Lstat(abs)
		if err != nil {
			return backupFail("stat backup file", err, abs)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return Errorf(ErrorCodeBackupInvalid, "symlink forbidden in backup set: %s", rel)
		}
		digest, err := checksumFile(abs)
		if err != nil {
			return backupFail("checksum backup file", err, abs)
		}
		filesMap[rel] = BackupFileDigest{SHA256: digest, SizeBytes: info.Size()}
		return nil
	}
	if err := addDigest(backupDatabaseFilename); err != nil {
		return BackupManifest{}, err
	}

	if strings.TrimSpace(opts.DataRoot) != "" {
		matrixSrc := filepath.Join(opts.DataRoot, backupMatrixE2EEFilename)
		if info, statErr := os.Lstat(matrixSrc); statErr == nil && info.Mode().IsRegular() {
			matrixDB, openErr := sqlite.OpenReadOnly(ctx, matrixSrc)
			if openErr != nil {
				return BackupManifest{}, backupFail("open matrix e2ee database", openErr, matrixSrc)
			}
			vacErr := vacuumSnapshot(ctx, matrixDB, filepath.Join(destDir, backupMatrixE2EEFilename))
			closeErr := matrixDB.Close()
			if vacErr != nil {
				return BackupManifest{}, vacErr
			}
			if closeErr != nil {
				return BackupManifest{}, backupFail("close matrix e2ee database", closeErr, matrixSrc)
			}
			if err := addDigest(backupMatrixE2EEFilename); err != nil {
				return BackupManifest{}, err
			}
		}
	}

	snap, err := sqlite.OpenReadOnly(ctx, dbDest)
	if err != nil {
		return BackupManifest{}, backupFail("open backup snapshot", err, dbDest)
	}
	defer func() { _ = snap.Close() }()

	blobs, err := querySnapshotBlobs(ctx, snap)
	if err != nil {
		return BackupManifest{}, err
	}
	filesJSON, err := json.MarshalIndent(blobs, "", "  ")
	if err != nil {
		return BackupManifest{}, fmt.Errorf("marshal files.json: %w", err)
	}
	filesPath := filepath.Join(destDir, backupFilesFilename)
	if err := writeSynced(filesPath+".tmp", filesPath, filesJSON); err != nil {
		return BackupManifest{}, backupFail("write files.json", err, filesPath)
	}
	if err := addDigest(backupFilesFilename); err != nil {
		return BackupManifest{}, err
	}

	if err := copyBackupConfigFiles(destDir, opts.DataRoot, opts.ConfigPath, addDigest); err != nil {
		return BackupManifest{}, err
	}
	if err := copyBackupKeyFiles(destDir, opts.DataRoot, addDigest); err != nil {
		return BackupManifest{}, err
	}

	counts, schemaVer, dataEpoch, leadEpoch := inspectSnapshotMetadata(ctx, snap, len(blobs))

	kekSource := strings.TrimSpace(opts.KEKSource)
	if kekSource == "" {
		kekSource = BackupKEKSourceIdentity
	}
	kekFingerprint := strings.TrimSpace(opts.KEKFingerprint)
	if kekFingerprint == "" && kekSource == BackupKEKSourceIdentity && strings.TrimSpace(opts.DataRoot) != "" {
		if fp, fpErr := deriveIdentityKEKFingerprintFromDir(filepath.Join(destDir, backupKeysSubdir)); fpErr == nil {
			kekFingerprint = fp
		}
	}

	manifest := BackupManifest{
		Version:        BackupManifestVersion2,
		Kind:           kind,
		CreatedAt:      nowFn().UTC(),
		AuraVersion:    strings.TrimSpace(opts.AuraVersion),
		SchemaVersion:  schemaVer,
		DataEpoch:      dataEpoch,
		LeadEpoch:      leadEpoch,
		ServerID:       strings.TrimSpace(opts.ServerID),
		KnownOrigins:   slices.Clone(opts.KnownOrigins),
		KEKSource:      kekSource,
		KEKFingerprint: kekFingerprint,
		Files:          filesMap,
		Counts:         counts,
		Verification: BackupVerification{
			Status: BackupVerificationUnverified,
		},
		Blobs: blobs,
	}

	if err := writeBackupManifest(destDir, &manifest); err != nil {
		return BackupManifest{}, err
	}
	if err := syncPath(destDir); err != nil {
		return BackupManifest{}, backupFail("fsync backup directory", err, destDir)
	}
	return manifest, nil
}

func vacuumSnapshot(ctx context.Context, db *sql.DB, dbDest string) error {
	destDir := filepath.Dir(dbDest)
	tmp, err := os.CreateTemp(destDir, filepath.Base(dbDest)+".tmp-*")
	if err != nil {
		return backupFail("create backup temp file", err, destDir)
	}
	tmpDest := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpDest)
		return backupFail("close backup temp file", err, tmpDest)
	}
	if err := os.Remove(tmpDest); err != nil {
		return backupFail("prepare backup temp file", err, tmpDest)
	}
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, tmpDest); err != nil {
		_ = os.Remove(tmpDest)
		return classify(backupFail("create backup snapshot", err, tmpDest))
	}
	if err := syncPath(tmpDest); err != nil {
		_ = os.Remove(tmpDest)
		return backupFail("fsync backup snapshot", err, tmpDest)
	}
	if _, err := os.Stat(dbDest); err == nil {
		_ = os.Remove(tmpDest)
		return errBackupDestinationConflict()
	}
	if err := os.Rename(tmpDest, dbDest); err != nil {
		_ = os.Remove(tmpDest)
		return backupFail("move backup snapshot into place", err, tmpDest, dbDest)
	}
	if err := os.Chmod(dbDest, 0o600); err != nil {
		return backupFail("secure backup snapshot", err, dbDest)
	}
	return syncPath(destDir)
}

func querySnapshotBlobs(ctx context.Context, snap *sql.DB) ([]BackupBlobEntry, error) {
	query := `SELECT digest, size_bytes, media_type, relative_path FROM blob ORDER BY digest`
	if hasTable(ctx, snap, "artifact_ref") {
		query = `SELECT b.digest, b.size_bytes, b.media_type, b.relative_path
			FROM blob b
			WHERE EXISTS (SELECT 1 FROM artifact_ref r WHERE r.blob_digest = b.digest)
			ORDER BY b.digest`
	}
	rows, err := snap.QueryContext(ctx, query)
	if err != nil {
		return nil, classify(fmt.Errorf("list blobs for manifest: %w", err))
	}
	defer func() { _ = rows.Close() }()

	var blobs []BackupBlobEntry
	for rows.Next() {
		var e BackupBlobEntry
		if err := rows.Scan(&e.Digest, &e.SizeBytes, &e.MediaType, &e.RelativePath); err != nil {
			return nil, classify(fmt.Errorf("scan blob for manifest: %w", err))
		}
		blobs = append(blobs, e)
	}
	if err := rows.Err(); err != nil {
		return nil, classify(fmt.Errorf("list blobs for manifest: %w", err))
	}
	return blobs, nil
}

func inspectSnapshotMetadata(ctx context.Context, snap *sql.DB, blobCount int) (counts BackupCounts, schemaVer int, dataEpoch, leadEpoch int64) {
	counts.Blobs = blobCount
	if tc, cErr := turnstore.CountRows(ctx, snap); cErr == nil {
		counts.Sessions = tc.Sessions
		counts.Messages = tc.Events
	}
	counts.Facts = countTableRowsBestEffort(ctx, snap, "profile_fact")
	counts.Notes = countTableRowsBestEffort(ctx, snap, "memory_document")
	counts.Documents = countTableRowsBestEffort(ctx, snap, "kb_source")
	counts.Secrets = countTableRowsBestEffort(ctx, snap, "secret_vault")

	if hasTable(ctx, snap, "schema_migration") {
		_ = snap.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migration`).Scan(&schemaVer)
	}
	dataEpoch, _ = GetDataEpoch(ctx, snap)
	if hasTable(ctx, snap, "mesh_leader_lease") {
		_ = snap.QueryRowContext(ctx, `SELECT COALESCE(MAX(epoch), 0) FROM mesh_leader_lease`).Scan(&leadEpoch)
	}
	return counts, schemaVer, dataEpoch, leadEpoch
}

func countTableRowsBestEffort(ctx context.Context, db *sql.DB, table string) int {
	if !hasTable(ctx, db, table) {
		return 0
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM "`+table+`"`).Scan(&n); err != nil {
		return 0
	}
	return n
}

func copyBackupConfigFiles(destDir, dataRoot, configPath string, addDigest func(rel string) error) error {
	configDir := filepath.Join(destDir, backupConfigSubdir)
	created := false
	ensureConfigDir := func() error {
		if created {
			return nil
		}
		if err := os.MkdirAll(configDir, 0o700); err != nil {
			return backupFail("create backup config directory", err, configDir)
		}
		created = true
		return nil
	}

	if strings.TrimSpace(configPath) != "" {
		if info, err := os.Lstat(configPath); err == nil && info.Mode().IsRegular() {
			if err := ensureConfigDir(); err != nil {
				return err
			}
			dst := filepath.Join(configDir, "config.yaml")
			if err := copyRegularFileSynced(configPath, dst, 0o600); err != nil {
				return backupFail("copy config.yaml to backup", err, configPath, dst)
			}
			if err := addDigest(backupConfigSubdir + "/config.yaml"); err != nil {
				return err
			}
			pricesPath := filepath.Join(filepath.Dir(configPath), "prices.yaml")
			if pInfo, pErr := os.Lstat(pricesPath); pErr == nil && pInfo.Mode().IsRegular() {
				pDst := filepath.Join(configDir, "prices.yaml")
				if err := copyRegularFileSynced(pricesPath, pDst, 0o600); err != nil {
					return backupFail("copy prices.yaml to backup", err, pricesPath, pDst)
				}
				if err := addDigest(backupConfigSubdir + "/prices.yaml"); err != nil {
					return err
				}
			}
		}
	}

	if strings.TrimSpace(dataRoot) != "" {
		if pInfo, pErr := os.Lstat(filepath.Join(dataRoot, "prices.yaml")); pErr == nil && pInfo.Mode().IsRegular() {
			pDst := filepath.Join(configDir, "prices.yaml")
			if _, existsErr := os.Stat(pDst); errors.Is(existsErr, os.ErrNotExist) {
				if err := ensureConfigDir(); err != nil {
					return err
				}
				if err := copyRegularFileSynced(filepath.Join(dataRoot, "prices.yaml"), pDst, 0o600); err != nil {
					return backupFail("copy data prices.yaml to backup", err, pDst)
				}
				if err := addDigest(backupConfigSubdir + "/prices.yaml"); err != nil {
					return err
				}
			}
		}
		for _, subName := range []string{"skills", "personas"} {
			srcSub := filepath.Join(dataRoot, subName)
			if info, err := os.Lstat(srcSub); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
				if err := ensureConfigDir(); err != nil {
					return err
				}
				if err := copyDirTreeStrict(srcSub, filepath.Join(configDir, subName), backupConfigSubdir+"/"+subName, 0o600, addDigest); err != nil {
					return err
				}
			}
		}
		for _, regName := range []string{"plugins.json", "plugin-registry.json"} {
			srcReg := filepath.Join(dataRoot, regName)
			if info, err := os.Lstat(srcReg); err == nil && info.Mode().IsRegular() {
				if err := ensureConfigDir(); err != nil {
					return err
				}
				dstReg := filepath.Join(configDir, regName)
				if err := copyRegularFileSynced(srcReg, dstReg, 0o600); err != nil {
					return backupFail("copy plugin registry to backup", err, srcReg, dstReg)
				}
				if err := addDigest(backupConfigSubdir + "/" + regName); err != nil {
					return err
				}
			}
		}
	}
	if created {
		if err := syncPath(configDir); err != nil {
			return backupFail("fsync backup config directory", err, configDir)
		}
	}
	return nil
}

type circlePreserveOnlyRaw struct {
	WrappedPreserveDEKs map[string]map[string]json.RawMessage `json:"wrapped_preserve_deks,omitempty"`
}

func copyBackupKeyFiles(destDir, dataRoot string, addDigest func(rel string) error) error {
	if strings.TrimSpace(dataRoot) == "" {
		return nil
	}
	dataRootFS, err := os.OpenRoot(dataRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return backupFail("open data root for key backup", err, dataRoot)
	}
	defer func() { _ = dataRootFS.Close() }()

	keysDir := filepath.Join(destDir, backupKeysSubdir)
	created := false
	ensureKeysDir := func() error {
		if created {
			return nil
		}
		if err := os.MkdirAll(keysDir, 0o700); err != nil {
			return backupFail("create backup keys directory", err, keysDir)
		}
		created = true
		return nil
	}

	regularKeys := []string{
		backupIdentityKeyName,
		backupOperationConfirmKeyName,
		backupVAPIDKeyName,
		backupAstralKeyName,
		backupConstitutionAnchorName,
	}
	for _, keyName := range regularKeys {
		if err := copyRootRegularKeyFile(
			dataRootFS,
			dataRoot,
			keyName,
			filepath.Join(keysDir, keyName),
			backupKeysSubdir+"/"+keyName,
			ensureKeysDir,
			addDigest,
		); err != nil {
			return err
		}
	}

	if err := copyStrippedCircleKeysFile(
		dataRootFS,
		dataRoot,
		backupCircleKeysName,
		filepath.Join(keysDir, backupCircleKeysName),
		backupKeysSubdir+"/"+backupCircleKeysName,
		ensureKeysDir,
		addDigest,
	); err != nil {
		return err
	}

	if dirInfo, err := dataRootFS.Lstat(backupConstitutionKeysDirName); err == nil {
		if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
			return Errorf(ErrorCodeBackupInvalid, "constitution-keys must be a directory")
		}
		constKeysFS, openErr := dataRootFS.OpenRoot(backupConstitutionKeysDirName)
		if openErr != nil {
			return backupFail("open constitution-keys directory", openErr, filepath.Join(dataRoot, backupConstitutionKeysDirName))
		}
		constKeysSrcDir := filepath.Join(dataRoot, backupConstitutionKeysDirName)
		constKeysDstDir := filepath.Join(keysDir, backupConstitutionKeysDirName)
		constKeysCreated := false
		ensureConstKeysDir := func() error {
			if err := ensureKeysDir(); err != nil {
				return err
			}
			if constKeysCreated {
				return nil
			}
			if err := os.MkdirAll(constKeysDstDir, 0o700); err != nil {
				return backupFail("create backup constitution-keys directory", err, constKeysDstDir)
			}
			constKeysCreated = true
			return nil
		}
		copyErr := copyRootRegularKeyFile(
			constKeysFS,
			constKeysSrcDir,
			backupConstitutionKeysFile,
			filepath.Join(constKeysDstDir, backupConstitutionKeysFile),
			backupKeysSubdir+"/"+backupConstitutionKeysDirName+"/"+backupConstitutionKeysFile,
			ensureConstKeysDir,
			addDigest,
		)
		if copyErr == nil {
			copyErr = copyStrippedCircleKeysFile(
				constKeysFS,
				constKeysSrcDir,
				backupCircleKeysName,
				filepath.Join(constKeysDstDir, backupCircleKeysName),
				backupKeysSubdir+"/"+backupConstitutionKeysDirName+"/"+backupCircleKeysName,
				ensureConstKeysDir,
				addDigest,
			)
		}
		_ = constKeysFS.Close()
		if copyErr != nil {
			return copyErr
		}
		if constKeysCreated {
			if err := syncPath(constKeysDstDir); err != nil {
				return backupFail("fsync backup constitution-keys directory", err, constKeysDstDir)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return backupFail("stat constitution-keys directory", err, filepath.Join(dataRoot, backupConstitutionKeysDirName))
	}

	archiveKeysSrc := filepath.Join(dataRoot, backupArchiveKeysName)
	if info, err := os.Lstat(archiveKeysSrc); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return Errorf(ErrorCodeBackupInvalid, "archive-keys must not be a symlink")
		}
		if err := ensureKeysDir(); err != nil {
			return err
		}
		if info.IsDir() {
			if err := copyDirTreeStrict(archiveKeysSrc, filepath.Join(keysDir, backupArchiveKeysName), backupKeysSubdir+"/"+backupArchiveKeysName, 0o600, addDigest); err != nil {
				return err
			}
		} else if info.Mode().IsRegular() {
			dst := filepath.Join(keysDir, backupArchiveKeysName)
			if err := copyRegularFileSynced(archiveKeysSrc, dst, 0o600); err != nil {
				return backupFail("copy archive-keys", err, archiveKeysSrc, dst)
			}
			if err := addDigest(backupKeysSubdir + "/" + backupArchiveKeysName); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return backupFail("stat archive-keys", err, archiveKeysSrc)
	}

	if created {
		if err := syncPath(keysDir); err != nil {
			return backupFail("fsync backup keys directory", err, keysDir)
		}
	}
	return nil
}

func readBoundedRootRegularFile(root *os.Root, displayDir, fileName string) (data []byte, found bool, err error) {
	if root == nil {
		return nil, false, errNilArgument("root directory")
	}
	info, err := root.Lstat(fileName)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, backupFail("stat "+fileName, err, filepath.Join(displayDir, fileName))
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, false, Errorf(ErrorCodeBackupInvalid, "%s is not a regular file", fileName)
	}
	if info.Size() > maxBackupKeyFileBytes {
		return nil, false, Errorf(ErrorCodeBackupInvalid, "%s exceeds maximum backup key size", fileName)
	}
	f, err := root.Open(fileName)
	if err != nil {
		return nil, false, backupFail("open "+fileName, err, filepath.Join(displayDir, fileName))
	}
	defer func() { _ = f.Close() }()
	fInfo, statErr := f.Stat()
	if statErr != nil {
		return nil, false, backupFail("fstat "+fileName, statErr, filepath.Join(displayDir, fileName))
	}
	if !fInfo.Mode().IsRegular() || !os.SameFile(info, fInfo) {
		return nil, false, Errorf(ErrorCodeBackupInvalid, "%s changed during backup read", fileName)
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, maxBackupKeyFileBytes+1))
	if readErr != nil {
		clear(raw)
		return nil, false, backupFail("read "+fileName, readErr, filepath.Join(displayDir, fileName))
	}
	if len(raw) > maxBackupKeyFileBytes {
		clear(raw)
		return nil, false, Errorf(ErrorCodeBackupInvalid, "%s exceeds maximum backup key size", fileName)
	}
	return raw, true, nil
}

func copyRootRegularKeyFile(root *os.Root, displayDir, fileName, dst, relDigest string, ensureDir func() error, addDigest func(string) error) error {
	raw, found, err := readBoundedRootRegularFile(root, displayDir, fileName)
	if err != nil || !found {
		return err
	}
	defer clear(raw)
	if err := ensureDir(); err != nil {
		return err
	}
	if err := writeSynced(dst+".tmp", dst, raw); err != nil {
		return backupFail("write "+fileName, err, dst)
	}
	if err := os.Chmod(dst, 0o600); err != nil {
		return backupFail("chmod "+fileName, err, dst)
	}
	return addDigest(relDigest)
}

func copyStrippedCircleKeysFile(root *os.Root, displayDir, fileName, dst, relDigest string, ensureDir func() error, addDigest func(string) error) error {
	raw, found, err := readBoundedRootRegularFile(root, displayDir, fileName)
	if err != nil || !found {
		return err
	}
	defer clear(raw)
	var stripped circlePreserveOnlyRaw
	if decErr := json.Unmarshal(raw, &stripped); decErr != nil {
		return fault.Wrap(ErrorCodeBackupInvalid, "parse circle-keys.json", decErr)
	}
	if stripped.WrappedPreserveDEKs == nil {
		stripped.WrappedPreserveDEKs = map[string]map[string]json.RawMessage{}
	}
	encoded, encErr := json.MarshalIndent(stripped, "", "  ")
	if encErr != nil {
		return fmt.Errorf("marshal stripped circle-keys.json: %w", encErr)
	}
	if err := ensureDir(); err != nil {
		return err
	}
	if err := writeSynced(dst+".tmp", dst, encoded); err != nil {
		return backupFail("write stripped circle-keys.json", err, dst)
	}
	if err := os.Chmod(dst, 0o600); err != nil {
		return backupFail("chmod circle-keys.json", err, dst)
	}
	return addDigest(relDigest)
}

func copyDirTreeStrict(srcDir, dstDir, relPrefix string, fileMode os.FileMode, addDigest func(rel string) error) error {
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return backupFail("create backup subdirectory", err, dstDir)
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return backupFail("read source directory", err, srcDir)
	}
	for _, entry := range entries {
		name := entry.Name()
		srcPath := filepath.Join(srcDir, name)
		dstPath := filepath.Join(dstDir, name)
		info, statErr := os.Lstat(srcPath)
		if statErr != nil {
			return backupFail("stat source entry", statErr, srcPath)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return Errorf(ErrorCodeBackupInvalid, "symlink rejected while copying %s", name)
		}
		childRel := relPrefix + "/" + name
		if info.IsDir() {
			if err := copyDirTreeStrict(srcPath, dstPath, childRel, fileMode, addDigest); err != nil {
				return err
			}
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := copyRegularFileSynced(srcPath, dstPath, fileMode); err != nil {
			return backupFail("copy file to backup", err, srcPath, dstPath)
		}
		if addDigest != nil {
			if err := addDigest(childRel); err != nil {
				return err
			}
		}
	}
	return syncPath(dstDir)
}

func copyRegularFileSynced(src, dst string, mode os.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := writeSynced(dst+".tmp", dst, data); err != nil {
		return err
	}
	return os.Chmod(dst, mode)
}

func deriveIdentityKEKFingerprintFromDir(keysDir string) (string, error) {
	kek, err := deriveIdentityKEKFromKeysDir(keysDir)
	if err != nil {
		return "", err
	}
	defer clear(kek)
	return secret.KEKFingerprint(kek)
}

func deriveIdentityKEKFromKeysDir(keysDir string) ([]byte, error) {
	root, err := os.OpenRoot(keysDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return deriveIdentityKEKFromRoot(root, backupIdentityKeyName)
}

func deriveIdentityKEKFromRoot(root *os.Root, rel string) ([]byte, error) {
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, Errorf(ErrorCodeBackupDamaged, "identity key %s is not a regular file", rel)
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, ed25519.SeedSize+1))
	_ = f.Close()
	if readErr != nil {
		return nil, readErr
	}
	defer clear(raw)
	if len(raw) != ed25519.SeedSize {
		return nil, Errorf(ErrorCodeBackupDamaged, "identity key has invalid length %d", len(raw))
	}
	return secret.DeriveDefaultKEK(raw)
}

func writeBackupManifest(backupDir string, manifest *BackupManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal backup manifest: %w", err)
	}
	data = append(data, '\n')
	manifestPath := filepath.Join(backupDir, backupManifestFilename)
	if err := writeSynced(manifestPath+".tmp", manifestPath, data); err != nil {
		return backupFail("write backup manifest", err, manifestPath, manifestPath+".tmp")
	}
	if err := syncPath(backupDir); err != nil {
		return backupFail("fsync backup directory after manifest write", err, backupDir)
	}
	return nil
}

func ReadBackupManifest(backupDir string) (BackupManifest, error) {
	root, err := os.OpenRoot(backupDir)
	if err != nil {
		return BackupManifest{}, backupFail("open backup directory", err, backupDir)
	}
	defer func() { _ = root.Close() }()
	return readBackupManifestFromRoot(root)
}

func readBackupManifestFromRoot(root *os.Root) (BackupManifest, error) {
	info, err := root.Lstat(backupManifestFilename)
	if err != nil {
		return BackupManifest{}, backupFail("stat backup manifest", err, backupManifestFilename)
	}
	if !info.Mode().IsRegular() {
		return BackupManifest{}, Errorf(ErrorCodeBackupDamaged, "backup manifest is not a regular file")
	}
	data, err := root.ReadFile(backupManifestFilename)
	if err != nil {
		return BackupManifest{}, backupFail("read backup manifest", err, backupManifestFilename)
	}
	var manifest BackupManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return BackupManifest{}, fmt.Errorf("parse backup manifest: %w", err)
	}
	if manifest.Version == 0 && manifest.CreatedAt.IsZero() {
		var legacy legacyV1Manifest
		if err := json.Unmarshal(data, &legacy); err == nil {
			manifest.CreatedAt = legacy.CreatedAt
			manifest.Blobs = legacy.Blobs
		}
	}
	return manifest, nil
}

func readBackupFilesFromRoot(root *os.Root) ([]BackupBlobEntry, error) {
	info, err := root.Lstat(backupFilesFilename)
	if err != nil {
		return nil, backupFail("stat backup files.json", err, backupFilesFilename)
	}
	if !info.Mode().IsRegular() {
		return nil, Errorf(ErrorCodeBackupDamaged, "backup files.json is not a regular file")
	}
	data, err := root.ReadFile(backupFilesFilename)
	if err != nil {
		return nil, backupFail("read backup files.json", err, backupFilesFilename)
	}
	var files []BackupBlobEntry
	if err := json.Unmarshal(data, &files); err != nil {
		return nil, fmt.Errorf("parse backup files.json: %w", err)
	}
	return files, nil
}

func ManifestSHA256(backupDir string) (string, error) {
	root, err := os.OpenRoot(backupDir)
	if err != nil {
		return "", backupFail("open backup directory", err, backupDir)
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile(backupManifestFilename)
	if err != nil {
		return "", backupFail("read backup manifest", err, backupManifestFilename)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

type RestoreReport struct {
	Sessions            int
	Events              int
	DedupeKeys          int
	ArtifactRefs        int
	VerifiedBlobs       int
	SkippedErasedBlobs  int
	VerifiedVaultRows   int
	ExternalKEKRequired bool
	ChecksumMismatches  []string
	MissingBlobFiles    []string
	SchemaVersion       int
	Status              string
	FailureReason       string
}

type VerifyBackupOptions struct {
	LiveDB              *sql.DB
	ExternalKEKResolver func() ([]byte, error)
	VaultVerifier       func(ctx context.Context, db *sql.DB, resolveKEK func() ([]byte, error)) (int, error)
	UpdateManifest      bool
	AllowOfflineExtKEK  bool
	Now                 func() time.Time
}

func VerifyRestore(ctx context.Context, backupDir, artifactRoot string) (RestoreReport, error) {
	return VerifyBackupSet(ctx, backupDir, artifactRoot, VerifyBackupOptions{})
}

func VerifyBackupSet(ctx context.Context, backupDir, artifactRoot string, opts VerifyBackupOptions) (RestoreReport, error) {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	markDamaged := func(manifest *BackupManifest, report RestoreReport, reason string, cause error) (RestoreReport, error) {
		report.Status = BackupVerificationDamaged
		report.FailureReason = reason
		if opts.UpdateManifest && manifest != nil && manifest.Version >= BackupManifestVersion2 {
			manifest.Verification = BackupVerification{
				Status:              BackupVerificationDamaged,
				VerifiedAt:          nowFn().UTC(),
				VerifiedVaultRows:   report.VerifiedVaultRows,
				VerifiedBlobs:       report.VerifiedBlobs,
				SkippedErasedBlobs:  report.SkippedErasedBlobs,
				ExternalKEKRequired: report.ExternalKEKRequired,
				FailureReason:       reason,
			}
			_ = writeBackupManifest(backupDir, manifest)
		}
		if cause != nil {
			return report, cause
		}
		return report, Errorf(ErrorCodeBackupDamaged, "%s", reason)
	}

	root, err := os.OpenRoot(backupDir)
	if err != nil {
		return RestoreReport{}, backupFail("open backup directory", err, backupDir)
	}
	defer func() { _ = root.Close() }()

	if err := verifyBackupTreeNoSymlinksAndPermissions(root, backupDir); err != nil {
		var existingManifest *BackupManifest
		if opts.UpdateManifest {
			if m, mErr := readBackupManifestFromRoot(root); mErr == nil && m.Version >= BackupManifestVersion2 {
				existingManifest = &m
			}
		}
		return markDamaged(existingManifest, RestoreReport{}, err.Error(), err)
	}

	manifest, err := readBackupManifestFromRoot(root)
	if err != nil {
		return markDamaged(nil, RestoreReport{}, "backup manifest is missing or corrupted", err)
	}

	if manifest.Version >= BackupManifestVersion2 {
		if len(manifest.Files) == 0 {
			return markDamaged(&manifest, RestoreReport{}, "v2 manifest missing file digests", nil)
		}
		if _, hasDB := manifest.Files[backupDatabaseFilename]; !hasDB {
			return markDamaged(&manifest, RestoreReport{}, "v2 manifest missing aura.db digest", nil)
		}
		for rel, expected := range manifest.Files {
			info, statErr := root.Lstat(rel)
			if statErr != nil {
				return markDamaged(&manifest, RestoreReport{}, "missing backup file "+rel, nil)
			}
			if !info.Mode().IsRegular() {
				return markDamaged(&manifest, RestoreReport{}, fmt.Sprintf("backup entry %s is not a regular file", rel), nil)
			}
			if info.Size() != expected.SizeBytes {
				return markDamaged(&manifest, RestoreReport{}, fmt.Sprintf("backup file %s size mismatch", rel), nil)
			}
			gotDigest, hashErr := checksumRootFile(root, rel)
			if hashErr != nil {
				return markDamaged(&manifest, RestoreReport{}, fmt.Sprintf("checksum backup file %s failed", rel), hashErr)
			}
			if !strings.EqualFold(gotDigest, expected.SHA256) {
				return markDamaged(&manifest, RestoreReport{}, fmt.Sprintf("backup file %s checksum mismatch", rel), nil)
			}
		}
	}

	dbPath := filepath.Join(backupDir, backupDatabaseFilename)
	if err := sqlite.CheckCompatibility(ctx, dbPath); err != nil {
		return markDamaged(&manifest, RestoreReport{}, "database compatibility check failed", backupFail("check restored database compatibility", err, dbPath))
	}
	db, err := sqlite.OpenReadOnly(ctx, dbPath)
	if err != nil {
		return markDamaged(&manifest, RestoreReport{}, "failed to open backup database", backupFail("open restored database", err, dbPath))
	}
	defer func() { _ = db.Close() }()

	integrity, err := sqlite.VerifyIntegrity(ctx, db)
	if err != nil {
		return markDamaged(&manifest, RestoreReport{}, "database integrity check failed", err)
	}
	if !integrity.IntegrityOK {
		return markDamaged(&manifest, RestoreReport{}, "database failed PRAGMA quick_check", nil)
	}
	if !integrity.ForeignKeysOK {
		return markDamaged(&manifest, RestoreReport{}, fmt.Sprintf("database failed PRAGMA foreign_key_check (%d violations)", integrity.ForeignKeyRows), nil)
	}
	if manifest.Version >= BackupManifestVersion2 && manifest.SchemaVersion > 0 && integrity.SchemaVersion != manifest.SchemaVersion {
		return markDamaged(&manifest, RestoreReport{}, fmt.Sprintf("database schema version %d does not match manifest %d", integrity.SchemaVersion, manifest.SchemaVersion), nil)
	}

	if _, matrixErr := root.Lstat(backupMatrixE2EEFilename); matrixErr == nil {
		matrixPath := filepath.Join(backupDir, backupMatrixE2EEFilename)
		matrixDB, mOpenErr := sqlite.OpenReadOnly(ctx, matrixPath)
		if mOpenErr != nil {
			return markDamaged(&manifest, RestoreReport{}, "failed to open backup matrix_e2ee.db", mOpenErr)
		}
		var quick string
		qErr := matrixDB.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&quick)
		_ = matrixDB.Close()
		if qErr != nil || !strings.EqualFold(strings.TrimSpace(quick), "ok") {
			return markDamaged(&manifest, RestoreReport{}, "backup matrix_e2ee.db failed PRAGMA quick_check", qErr)
		}
	}

	counts, err := turnstore.CountRows(ctx, db)
	if err != nil {
		return markDamaged(&manifest, RestoreReport{}, "count backup rows failed", err)
	}
	report := RestoreReport{
		Sessions:      counts.Sessions,
		Events:        counts.Events,
		DedupeKeys:    counts.DedupeKeys,
		SchemaVersion: integrity.SchemaVersion,
	}
	if hasTable(ctx, db, "artifact_ref") {
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM artifact_ref`).Scan(&report.ArtifactRefs); err != nil {
			return markDamaged(&manifest, report, "count artifact refs failed", classify(err))
		}
	}

	var blobEntries []BackupBlobEntry
	if manifest.Version >= BackupManifestVersion2 {
		blobEntries, err = readBackupFilesFromRoot(root)
		if err != nil {
			return markDamaged(&manifest, report, "read backup files.json failed", err)
		}
	} else {
		blobEntries = manifest.Blobs
	}

	erasedSet := map[string]struct{}{}
	if opts.LiveDB != nil {
		if set, eErr := ListErasedBlobs(ctx, opts.LiveDB); eErr == nil {
			erasedSet = set
		}
	}
	if snapErased, eErr := ListErasedBlobs(ctx, db); eErr == nil {
		for k := range snapErased {
			erasedSet[k] = struct{}{}
		}
	}

	for _, blob := range blobEntries {
		normDigest := strings.ToLower(strings.TrimSpace(blob.Digest))
		if _, isErased := erasedSet[normDigest]; isErased {
			report.SkippedErasedBlobs++
			continue
		}
		if strings.TrimSpace(artifactRoot) == "" {
			continue
		}
		absPath, pErr := resolveRootedPath(artifactRoot, blob.RelativePath)
		if pErr != nil {
			return markDamaged(&manifest, report, "invalid blob relative path", pErr)
		}
		digest, cErr := checksumFile(absPath)
		if cErr != nil {
			if errors.Is(cErr, os.ErrNotExist) {
				report.MissingBlobFiles = append(report.MissingBlobFiles, blob.Digest)
				continue
			}
			return markDamaged(&manifest, report, "checksum blob failed", backupFail("checksum blob", cErr, absPath))
		}
		if !strings.EqualFold(digest, blob.Digest) {
			report.ChecksumMismatches = append(report.ChecksumMismatches, blob.Digest)
			continue
		}
		report.VerifiedBlobs++
	}

	if hasTable(ctx, db, "secret_vault") {
		var secretCount int
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM secret_vault`).Scan(&secretCount)
		if secretCount > 0 {
			if opts.VaultVerifier != nil {
				resolveKEK, _, _ := buildBackupKEKResolver(root, &manifest, opts.ExternalKEKResolver)
				verifiedVault, vErr := opts.VaultVerifier(ctx, db, resolveKEK)
				if vErr != nil {
					return markDamaged(&manifest, report, "secret vault decryption verification failed", fault.Wrap(ErrorCodeBackupInvalid, "secret vault decryption verification failed", vErr))
				}
				report.VerifiedVaultRows = verifiedVault
			} else {
				resolveKEK, extRequired, kErr := buildBackupKEKResolver(root, &manifest, opts.ExternalKEKResolver)
				if kErr != nil {
					if extRequired && opts.AllowOfflineExtKEK {
						report.ExternalKEKRequired = true
					} else {
						return markDamaged(&manifest, report, "vault KEK unavailable for backup verification", kErr)
					}
				} else {
					verifiedVault, vErr := verifyVaultRowsDefault(ctx, db, resolveKEK)
					if vErr != nil {
						return markDamaged(&manifest, report, "secret vault decryption verification failed", vErr)
					}
					report.VerifiedVaultRows = verifiedVault
				}
			}
		}
	}

	if len(report.ChecksumMismatches) > 0 || len(report.MissingBlobFiles) > 0 {
		reason := fmt.Sprintf("backup verification found %d checksum mismatches and %d missing blobs", len(report.ChecksumMismatches), len(report.MissingBlobFiles))
		report.Status = BackupVerificationDamaged
		report.FailureReason = reason
		if opts.UpdateManifest && manifest.Version >= BackupManifestVersion2 {
			manifest.Verification = BackupVerification{
				Status:              BackupVerificationDamaged,
				VerifiedAt:          nowFn().UTC(),
				VerifiedVaultRows:   report.VerifiedVaultRows,
				VerifiedBlobs:       report.VerifiedBlobs,
				SkippedErasedBlobs:  report.SkippedErasedBlobs,
				ExternalKEKRequired: report.ExternalKEKRequired,
				FailureReason:       reason,
			}
			_ = writeBackupManifest(backupDir, &manifest)
		}
		return report, nil
	}

	report.Status = BackupVerificationOK
	if opts.UpdateManifest && manifest.Version >= BackupManifestVersion2 {
		manifest.Verification = BackupVerification{
			Status:              BackupVerificationOK,
			VerifiedAt:          nowFn().UTC(),
			VerifiedVaultRows:   report.VerifiedVaultRows,
			VerifiedBlobs:       report.VerifiedBlobs,
			SkippedErasedBlobs:  report.SkippedErasedBlobs,
			ExternalKEKRequired: report.ExternalKEKRequired,
		}
		if err := writeBackupManifest(backupDir, &manifest); err != nil {
			return report, err
		}
	}
	return report, nil
}

func buildBackupKEKResolver(root *os.Root, manifest *BackupManifest, externalResolver func() ([]byte, error)) (resolver func() ([]byte, error), extRequired bool, err error) {
	if manifest != nil && manifest.KEKSource == BackupKEKSourceExternal {
		if externalResolver != nil {
			return externalResolver, false, nil
		}
		return nil, true, Errorf(ErrorCodeBackupDamaged, "external master key required to verify backup vault")
	}
	keyRel := backupKeysSubdir + "/" + backupIdentityKeyName
	if _, statErr := root.Lstat(keyRel); statErr == nil {
		return func() ([]byte, error) {
			return deriveIdentityKEKFromRoot(root, keyRel)
		}, false, nil
	}
	if externalResolver != nil {
		return externalResolver, false, nil
	}
	return nil, false, Errorf(ErrorCodeBackupDamaged, "backup identity key is missing for vault verification")
}

func verifyVaultRowsDefault(ctx context.Context, db *sql.DB, resolveKEK func() ([]byte, error)) (int, error) {
	rows, err := db.QueryContext(ctx, `SELECT name, wrapped_dek, dek_nonce, ciphertext, value_nonce, key_version, fingerprint FROM secret_vault ORDER BY name ASC`)
	if err != nil {
		return 0, classify(err)
	}
	defer func() { _ = rows.Close() }()

	var kek []byte
	defer func() { clear(kek) }()

	verified := 0
	for rows.Next() {
		if kek == nil {
			resolved, kErr := resolveKEK()
			if kErr != nil {
				return 0, kErr
			}
			kek = resolved
		}
		var name string
		var env secret.Envelope
		if scanErr := rows.Scan(&name, &env.WrappedDEK, &env.DEKNonce, &env.Ciphertext, &env.ValueNonce, &env.KeyVersion, &env.Fingerprint); scanErr != nil {
			return 0, classify(scanErr)
		}
		plain, decErr := secret.EnvelopeDecrypt(kek, name, &env)
		if decErr != nil {
			return 0, Errorf(ErrorCodeBackupDamaged, "vault secret %q failed decryption", name)
		}
		clear(plain)
		verified++
	}
	if iterErr := rows.Err(); iterErr != nil {
		return 0, classify(iterErr)
	}
	return verified, nil
}

func verifyBackupTreeNoSymlinksAndPermissions(root *os.Root, backupDir string) error {
	if info, err := os.Lstat(backupDir); err != nil {
		return backupFail("stat backup directory", err, backupDir)
	} else if info.Mode()&os.ModeSymlink != 0 {
		return Errorf(ErrorCodeBackupDamaged, "backup directory must not be a symlink")
	}

	var walk func(rel string, inKeys bool) error
	walk = func(rel string, inKeys bool) error {
		entries, err := fs.ReadDir(root.FS(), rel)
		if err != nil {
			return backupFail("read backup directory", err, rel)
		}
		for _, entry := range entries {
			child := entry.Name()
			if rel != "." {
				child = rel + "/" + child
			}
			info, statErr := root.Lstat(child)
			if statErr != nil {
				return backupFail("lstat backup entry", statErr, child)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return Errorf(ErrorCodeBackupDamaged, "symlink forbidden inside backup set: %s", child)
			}
			isKeysDir := child == backupKeysSubdir
			if runtime.GOOS != "windows" {
				if (isKeysDir || (inKeys && info.IsDir())) && info.Mode().Perm() != 0o700 {
					return Errorf(ErrorCodeBackupDamaged, "backup keys directory %s has unsafe permissions %04o", child, info.Mode().Perm())
				}
				if inKeys && info.Mode().IsRegular() && info.Mode().Perm() != 0o600 {
					return Errorf(ErrorCodeBackupDamaged, "backup key file %s has unsafe permissions %04o", child, info.Mode().Perm())
				}
			}
			if info.IsDir() {
				if err := walk(child, inKeys || isKeysDir); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(".", false)
}

func checksumRootFile(root *os.Root, rel string) (string, error) {
	f, err := root.Open(rel)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type BackupSetSummary struct {
	ID             string             `json:"id"`
	Path           string             `json:"-"`
	Kind           BackupKind         `json:"kind"`
	Version        int                `json:"version"`
	CreatedAt      time.Time          `json:"created_at"`
	AuraVersion    string             `json:"aura_version,omitempty"`
	SchemaVersion  int                `json:"schema_version"`
	DataEpoch      int64              `json:"data_epoch"`
	KEKSource      string             `json:"kek_source,omitempty"`
	KEKFingerprint string             `json:"kek_fingerprint,omitempty"`
	KeysRevoked    bool               `json:"keys_revoked,omitempty"`
	ManifestSHA256 string             `json:"manifest_sha256,omitempty"`
	Counts         BackupCounts       `json:"counts"`
	Verification   BackupVerification `json:"verification"`
	SizeBytes      int64              `json:"size_bytes"`
}

func ListBackups(backupDir string) ([]BackupSetSummary, error) {
	if strings.TrimSpace(backupDir) == "" {
		return nil, nil
	}
	root, err := os.OpenRoot(backupDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, backupFail("open backup directory", err, backupDir)
	}
	defer func() { _ = root.Close() }()

	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, backupFail("list backup directory", err, backupDir)
	}
	out := make([]BackupSetSummary, 0)
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !isManagedBackupDirName(name) {
			continue
		}
		if !hasCompleteBackupFiles(root, name) {
			continue
		}
		subPath := filepath.Join(backupDir, name)
		manifest, mErr := ReadBackupManifest(subPath)
		if mErr != nil {
			out = append(out, BackupSetSummary{
				ID:   name,
				Path: subPath,
				Kind: inferBackupKindFromName(name),
				Verification: BackupVerification{
					Status:        BackupVerificationDamaged,
					FailureReason: "manifest unreadable",
				},
			})
			continue
		}
		kind := manifest.Kind
		if kind == "" {
			kind = inferBackupKindFromName(name)
		}
		manifestHash, _ := ManifestSHA256(subPath)
		var totalSize int64
		for _, fd := range manifest.Files {
			totalSize += fd.SizeBytes
		}
		if totalSize == 0 {
			if info, statErr := os.Stat(filepath.Join(subPath, backupDatabaseFilename)); statErr == nil {
				totalSize = info.Size()
			}
		}
		createdAt := manifest.CreatedAt
		if createdAt.IsZero() {
			if info, infoErr := entry.Info(); infoErr == nil {
				createdAt = info.ModTime().UTC()
			}
		}
		verif := manifest.Verification
		if verif.Status == "" {
			verif.Status = BackupVerificationUnverified
		}
		out = append(out, BackupSetSummary{
			ID:             name,
			Path:           subPath,
			Kind:           kind,
			Version:        manifest.Version,
			CreatedAt:      createdAt,
			AuraVersion:    manifest.AuraVersion,
			SchemaVersion:  manifest.SchemaVersion,
			DataEpoch:      manifest.DataEpoch,
			KEKSource:      manifest.KEKSource,
			KEKFingerprint: manifest.KEKFingerprint,
			KeysRevoked:    manifest.KeysRevoked,
			ManifestSHA256: manifestHash,
			Counts:         manifest.Counts,
			Verification:   verif,
			SizeBytes:      totalSize,
		})
	}
	slices.SortFunc(out, func(a, b BackupSetSummary) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(b.ID, a.ID)
	})
	return out, nil
}

func inferBackupKindFromName(name string) BackupKind {
	switch {
	case strings.HasSuffix(name, "-"+string(BackupKindManual)):
		return BackupKindManual
	case strings.HasSuffix(name, "-"+string(BackupKindBeforeUpdate)) || strings.HasPrefix(name, "pre-upgrade-") || strings.HasPrefix(name, "pre-update-"):
		return BackupKindBeforeUpdate
	case strings.HasSuffix(name, "-"+string(BackupKindBeforeGoingBack)):
		return BackupKindBeforeGoingBack
	default:
		return BackupKindNightly
	}
}

func LastBackupTime(backupDir string) (time.Time, error) {
	if strings.TrimSpace(backupDir) == "" {
		return time.Time{}, fs.ErrNotExist
	}
	sets, err := ListBackups(backupDir)
	if err != nil {
		return time.Time{}, err
	}
	var newest time.Time
	for i := range sets {
		if sets[i].CreatedAt.After(newest) {
			newest = sets[i].CreatedAt
		}
	}
	if newest.IsZero() {
		return time.Time{}, fs.ErrNotExist
	}
	return newest, nil
}

func hasCompleteBackupFiles(root *os.Root, dirName string) bool {
	sub, err := root.OpenRoot(dirName)
	if err != nil {
		return false
	}
	defer func() { _ = sub.Close() }()
	if _, err := sub.Stat(backupDatabaseFilename); err != nil {
		return false
	}
	if _, err := sub.Stat(backupManifestFilename); err != nil {
		return false
	}
	return true
}

type RetentionPolicy struct {
	NightlyRetention       int
	ManualRetention        int
	BeforeUpdateRetention  int
	BeforeGoingBackMaxSets int
	BeforeGoingBackMaxAge  time.Duration
	Now                    func() time.Time
}

func DefaultRetentionPolicy(nightlyRetention int) RetentionPolicy {
	if nightlyRetention < 1 {
		nightlyRetention = DefaultBackupRetention
	}
	return RetentionPolicy{
		NightlyRetention:       nightlyRetention,
		ManualRetention:        DefaultManualBackupRetention,
		BeforeUpdateRetention:  DefaultBeforeUpdateRetention,
		BeforeGoingBackMaxSets: DefaultBeforeGoingBackMaxSets,
		BeforeGoingBackMaxAge:  DefaultBeforeGoingBackMaxAge,
		Now:                    func() time.Time { return time.Now().UTC() },
	}
}

func PruneBackups(backupDir string, retention int) (int, error) {
	return PruneBackupsByPolicy(context.Background(), backupDir, DefaultRetentionPolicy(retention), nil)
}

func PruneBackupsByPolicy(ctx context.Context, backupDir string, policy RetentionPolicy, collectFn func(ctx context.Context) error) (int, error) {
	if strings.TrimSpace(backupDir) == "" {
		return 0, fault.New(ErrorCodeInvalidArgument, "backup directory is required")
	}
	if policy.NightlyRetention < 1 {
		return 0, fault.New(ErrorCodeInvalidArgument, "backup retention must be at least 1")
	}
	if policy.ManualRetention < 1 {
		policy.ManualRetention = DefaultManualBackupRetention
	}
	if policy.BeforeUpdateRetention < 1 {
		policy.BeforeUpdateRetention = DefaultBeforeUpdateRetention
	}
	if policy.BeforeGoingBackMaxSets < 1 {
		policy.BeforeGoingBackMaxSets = DefaultBeforeGoingBackMaxSets
	}
	if policy.BeforeGoingBackMaxAge <= 0 {
		policy.BeforeGoingBackMaxAge = DefaultBeforeGoingBackMaxAge
	}
	nowFn := policy.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	now := nowFn().UTC()

	root, err := os.OpenRoot(backupDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, backupFail("open backup directory", err, backupDir)
	}
	defer func() { _ = root.Close() }()

	sets, err := ListBackups(backupDir)
	if err != nil {
		return 0, err
	}

	protectedID := ""
	for i := range sets {
		if sets[i].Verification.Status == BackupVerificationOK {
			protectedID = sets[i].ID
			break
		}
	}

	buckets := map[BackupKind][]BackupSetSummary{}
	for i := range sets {
		buckets[sets[i].Kind] = append(buckets[sets[i].Kind], sets[i])
	}

	toDelete := make([]string, 0)
	collectBucketDeletions := func(kind BackupKind, maxKeep int, maxAge time.Duration) {
		list := buckets[kind]
		for i := range list {
			s := &list[i]
			if s.ID == protectedID {
				continue
			}
			tooMany := i >= maxKeep
			tooOld := maxAge > 0 && !s.CreatedAt.IsZero() && now.Sub(s.CreatedAt) > maxAge
			if tooMany || tooOld {
				toDelete = append(toDelete, s.ID)
			}
		}
	}

	collectBucketDeletions(BackupKindNightly, policy.NightlyRetention, 0)
	collectBucketDeletions(BackupKindManual, policy.ManualRetention, 0)
	collectBucketDeletions(BackupKindBeforeUpdate, policy.BeforeUpdateRetention, 0)
	collectBucketDeletions(BackupKindBeforeGoingBack, policy.BeforeGoingBackMaxSets, policy.BeforeGoingBackMaxAge)

	pruned := 0
	for _, id := range toDelete {
		if rmErr := root.RemoveAll(id); rmErr != nil {
			return pruned, backupFail("prune old backup", rmErr, backupDir, id)
		}
		pruned++
	}
	if pruned > 0 {
		if syncErr := syncPath(backupDir); syncErr != nil {
			return pruned, backupFail("fsync backup directory", syncErr, backupDir)
		}
		if collectFn != nil {
			if cErr := collectFn(ctx); cErr != nil {
				return pruned, cErr
			}
		}
	}
	return pruned, nil
}

func RevokeBackupKeys(backupDir, keepAfterID string, shredOldKeys bool) error {
	sets, err := ListBackups(backupDir)
	if err != nil {
		return err
	}
	for i := range sets {
		s := &sets[i]
		if s.ID == keepAfterID {
			continue
		}
		manifest, mErr := ReadBackupManifest(s.Path)
		if mErr != nil || manifest.Version < BackupManifestVersion2 {
			continue
		}
		manifest.KeysRevoked = true
		if shredOldKeys {
			keysPath := filepath.Join(s.Path, backupKeysSubdir)
			_ = os.RemoveAll(keysPath)
			for k := range manifest.Files {
				if strings.HasPrefix(k, backupKeysSubdir+"/") {
					delete(manifest.Files, k)
				}
			}
		}
		if err := writeBackupManifest(s.Path, &manifest); err != nil {
			return err
		}
	}
	return nil
}

func WipeAllBackupKeys(backupDir string) error {
	return RevokeBackupKeys(backupDir, "", true)
}

func checksumFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func errBackupDestinationConflict() error {
	return fault.New(ErrorCodeBackupDestinationConflict, "backup database already exists")
}

func backupFail(prefix string, cause error, paths ...string) error {
	return &redactedError{prefix: prefix, cause: cause, paths: paths}
}

type redactedError struct {
	prefix string
	cause  error
	paths  []string
}

func (e *redactedError) Error() string {
	msg := e.prefix + ": " + e.cause.Error()
	for _, p := range e.paths {
		msg = strings.ReplaceAll(msg, p, filepath.Base(p))
	}
	return msg
}

func (e *redactedError) Unwrap() error { return e.cause }

func syncPath(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return f.Sync()
}

func writeSynced(tmpPath, finalPath string, data []byte) error {
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, finalPath)
}
