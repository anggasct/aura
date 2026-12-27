package constitution

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

type OwnerAnchor struct {
	OwnerID             string   `json:"owner_id"`
	HeadVersion         int      `json:"head_version"`
	HeadSHA256          string   `json:"head_sha256"`
	LatestHaltEventID   string   `json:"latest_halt_event_id"`
	LatestHaltSeq       int64    `json:"latest_halt_seq"`
	LatestHaltKind      string   `json:"latest_halt_kind"`
	PendingChangeID     string   `json:"pending_change_id,omitempty"`
	PendingEffectiveAt  string   `json:"pending_effective_at,omitempty"`
	TrustedSignerKeyIDs []string `json:"trusted_signer_key_ids"`
	UpdatedAt           string   `json:"updated_at"`
}

type anchorFile struct {
	Format string                 `json:"format"`
	Owners map[string]OwnerAnchor `json:"owners"`
}

type TrustAnchor struct {
	mu   sync.RWMutex
	path string
	now  func() time.Time
}

func NewTrustAnchor(path string, now func() time.Time) *TrustAnchor {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &TrustAnchor{
		path: strings.TrimSpace(path),
		now:  now,
	}
}

func (a *TrustAnchor) Path() string {
	if a == nil {
		return ""
	}
	return a.path
}

func (a *TrustAnchor) LoadOwner(ownerID string) (OwnerAnchor, bool, error) {
	if a == nil {
		return OwnerAnchor{}, false, errorf(ErrorCodeUnavailable, "constitution trust anchor is not initialized")
	}
	if a.path == "" {
		return OwnerAnchor{}, false, nil
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	af, exists, err := a.readLocked()
	if err != nil {
		return OwnerAnchor{}, false, err
	}
	if !exists {
		return OwnerAnchor{}, false, nil
	}
	oa, ok := af.Owners[ownerID]
	return oa, ok, nil
}

func (a *TrustAnchor) UpdateConstitutionHead(ownerID string, version int, sha256Hex, signerKeyID string) error {
	if a == nil {
		return errorf(ErrorCodeUnavailable, "constitution trust anchor is not initialized")
	}
	if a.path == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	af, _, err := a.readLocked()
	if err != nil {
		return err
	}
	if af.Owners == nil {
		af.Owners = make(map[string]OwnerAnchor)
	}
	oa := af.Owners[ownerID]
	if oa.HeadVersion > version {
		return errorf(ErrorCodeRollbackDetected, "cannot regress anchor version from %d to %d", oa.HeadVersion, version)
	}
	oa.OwnerID = ownerID
	oa.HeadVersion = version
	oa.HeadSHA256 = sha256Hex
	if signerKeyID != "" && !slices.Contains(oa.TrustedSignerKeyIDs, signerKeyID) {
		oa.TrustedSignerKeyIDs = append(oa.TrustedSignerKeyIDs, signerKeyID)
		slices.Sort(oa.TrustedSignerKeyIDs)
	}
	oa.UpdatedAt = a.now().UTC().Format(time.RFC3339Nano)
	af.Owners[ownerID] = oa
	return a.writeLocked(af)
}

func (a *TrustAnchor) UpdateHaltHead(ownerID, eventID string, seq int64, kind, signerKeyID string) error {
	if a == nil {
		return errorf(ErrorCodeUnavailable, "constitution trust anchor is not initialized")
	}
	if a.path == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	af, _, err := a.readLocked()
	if err != nil {
		return err
	}
	if af.Owners == nil {
		af.Owners = make(map[string]OwnerAnchor)
	}
	oa := af.Owners[ownerID]
	if oa.LatestHaltSeq > seq {
		return errorf(ErrorCodeRollbackDetected, "cannot regress halt anchor seq from %d to %d", oa.LatestHaltSeq, seq)
	}
	oa.OwnerID = ownerID
	oa.LatestHaltEventID = eventID
	oa.LatestHaltSeq = seq
	oa.LatestHaltKind = kind
	if signerKeyID != "" && !slices.Contains(oa.TrustedSignerKeyIDs, signerKeyID) {
		oa.TrustedSignerKeyIDs = append(oa.TrustedSignerKeyIDs, signerKeyID)
		slices.Sort(oa.TrustedSignerKeyIDs)
	}
	oa.UpdatedAt = a.now().UTC().Format(time.RFC3339Nano)
	af.Owners[ownerID] = oa
	return a.writeLocked(af)
}

func (a *TrustAnchor) SetPendingChange(ownerID, pendingID, effectiveAt, signerKeyID string) error {
	if a == nil {
		return errorf(ErrorCodeUnavailable, "constitution trust anchor is not initialized")
	}
	if a.path == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	af, _, err := a.readLocked()
	if err != nil {
		return err
	}
	if af.Owners == nil {
		af.Owners = make(map[string]OwnerAnchor)
	}
	oa := af.Owners[ownerID]
	oa.OwnerID = ownerID
	oa.PendingChangeID = strings.TrimSpace(pendingID)
	oa.PendingEffectiveAt = strings.TrimSpace(effectiveAt)
	if signerKeyID != "" && !slices.Contains(oa.TrustedSignerKeyIDs, signerKeyID) {
		oa.TrustedSignerKeyIDs = append(oa.TrustedSignerKeyIDs, signerKeyID)
		slices.Sort(oa.TrustedSignerKeyIDs)
	}
	oa.UpdatedAt = a.now().UTC().Format(time.RFC3339Nano)
	af.Owners[ownerID] = oa
	return a.writeLocked(af)
}

func (a *TrustAnchor) ClearPendingChange(ownerID string) error {
	if a == nil {
		return errorf(ErrorCodeUnavailable, "constitution trust anchor is not initialized")
	}
	if a.path == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	af, _, err := a.readLocked()
	if err != nil {
		return err
	}
	if af.Owners == nil {
		return nil
	}
	oa, ok := af.Owners[ownerID]
	if !ok || (oa.PendingChangeID == "" && oa.PendingEffectiveAt == "") {
		return nil
	}
	oa.PendingChangeID = ""
	oa.PendingEffectiveAt = ""
	oa.UpdatedAt = a.now().UTC().Format(time.RFC3339Nano)
	af.Owners[ownerID] = oa
	return a.writeLocked(af)
}

func (a *TrustAnchor) PromoteConstitutionHead(ownerID string, version int, sha256Hex, signerKeyID string) error {
	if a == nil {
		return errorf(ErrorCodeUnavailable, "constitution trust anchor is not initialized")
	}
	if a.path == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	af, _, err := a.readLocked()
	if err != nil {
		return err
	}
	if af.Owners == nil {
		af.Owners = make(map[string]OwnerAnchor)
	}
	oa := af.Owners[ownerID]
	if oa.HeadVersion > version {
		return errorf(ErrorCodeRollbackDetected, "cannot regress anchor version from %d to %d", oa.HeadVersion, version)
	}
	oa.OwnerID = ownerID
	oa.HeadVersion = version
	oa.HeadSHA256 = sha256Hex
	oa.PendingChangeID = ""
	oa.PendingEffectiveAt = ""
	if signerKeyID != "" && !slices.Contains(oa.TrustedSignerKeyIDs, signerKeyID) {
		oa.TrustedSignerKeyIDs = append(oa.TrustedSignerKeyIDs, signerKeyID)
		slices.Sort(oa.TrustedSignerKeyIDs)
	}
	oa.UpdatedAt = a.now().UTC().Format(time.RFC3339Nano)
	af.Owners[ownerID] = oa
	return a.writeLocked(af)
}

func (a *TrustAnchor) readLocked() (anchorFile, bool, error) {
	data, err := os.ReadFile(a.path)
	if err != nil {
		if os.IsNotExist(err) {
			return anchorFile{Format: "constitution-anchor.v1", Owners: map[string]OwnerAnchor{}}, false, nil
		}
		return anchorFile{}, false, wrapError(ErrorCodeRollbackDetected, "read constitution trust anchor", err)
	}
	var af anchorFile
	if err := json.Unmarshal(data, &af); err != nil {
		return anchorFile{}, false, wrapError(ErrorCodeRollbackDetected, "corrupt constitution trust anchor", err)
	}
	if af.Format == "" {
		af.Format = "constitution-anchor.v1"
	}
	if af.Owners == nil {
		af.Owners = make(map[string]OwnerAnchor)
	}
	return af, true, nil
}

func (a *TrustAnchor) writeLocked(af anchorFile) error {
	af.Format = "constitution-anchor.v1"
	raw, err := json.MarshalIndent(af, "", "  ")
	if err != nil {
		return wrapError(ErrorCodeInternal, "encode constitution trust anchor", err)
	}
	return writeFileAtomic0600(a.path, raw)
}
