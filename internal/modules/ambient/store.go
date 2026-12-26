package ambient

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "ambient store requires database")
	}
	return &SQLiteStore{db: db}, nil
}

func newID(prefix string) string {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return prefix + "_" + strings.ReplaceAll(time.Now().UTC().Format("20060102150405.000000000"), ".", "")
	}
	return prefix + "_" + hex.EncodeToString(raw[:])
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	classified := sqlite.Classify(err)
	return fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintPrimaryKey)
}

func (s *SQLiteStore) InsertPendingNode(ctx context.Context, rec *NodeRecord, now time.Time) (NodeRecord, error) {
	if rec == nil {
		return NodeRecord{}, errorf(ErrorCodeInvalidArgument, "node record must not be nil")
	}
	ownerID := strings.TrimSpace(rec.OwnerID)
	if ownerID == "" {
		ownerID = defaultOwnerID
	}
	id := strings.TrimSpace(rec.ID)
	if id == "" {
		id = newID("ambnode")
	}
	name := strings.TrimSpace(rec.Name)
	if name == "" {
		return NodeRecord{}, errorf(ErrorCodeInvalidArgument, "node name is required")
	}
	if !ValidNodeClass(rec.NodeClass) {
		return NodeRecord{}, errorf(ErrorCodeInvalidArgument, "invalid node_class %q", rec.NodeClass)
	}
	if !ValidPubKeyAlg(rec.PubKeyAlg) {
		return NodeRecord{}, errorf(ErrorCodeSigAlgUnsupported, "unsupported pubkey_alg %q", rec.PubKeyAlg)
	}
	normPub, err := NormalizePublicKey(rec.PubKeyAlg, rec.PubKeyB64)
	if err != nil {
		return NodeRecord{}, err
	}
	canonicalCaps, capSHA, capJSON, err := CanonicalCapabilities(rec.Capabilities)
	if err != nil {
		return NodeRecord{}, err
	}
	maxHazard := ComputeMaxHazardClass(canonicalCaps)
	ts := formatTime(now)

	var result NodeRecord
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		_, execErr := q.ExecContext(txCtx, `
INSERT INTO ambient_node (
    id, owner_id, device_id, name, node_class, pubkey_alg, pubkey_b64,
    capabilities_sha256, capabilities_json, status, last_seen_at, created_at, updated_at,
    area_id, area_name, custom_name, access_choice, missing_since, max_hazard_class
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?, ?, ?, ?, 'not_at_all', '', ?)
`, id, ownerID, strings.TrimSpace(rec.DeviceID), name, string(rec.NodeClass),
			string(rec.PubKeyAlg), normPub, capSHA, string(capJSON),
			formatTime(rec.LastSeenAt), ts, ts,
			strings.TrimSpace(rec.AreaID), strings.TrimSpace(rec.AreaName), strings.TrimSpace(rec.CustomName), string(maxHazard))
		if execErr != nil {
			if isUniqueConstraintErr(execErr) {
				return errorf(ErrorCodeConflict, "ambient node %q already exists", id)
			}
			return wrapError(ErrorCodeStorageFailed, "insert ambient node", execErr)
		}
		var getErr error
		result, getErr = scanNodeRow(q.QueryRowContext(txCtx, nodeSelectByIDSQL, id))
		if getErr != nil {
			return wrapError(ErrorCodeStorageFailed, "reload ambient node", getErr)
		}
		return nil
	})
	if err != nil {
		return NodeRecord{}, err
	}
	result.Capabilities = canonicalCaps
	return result, nil
}

const nodeSelectColumns = `
    id, owner_id, device_id, name, node_class, pubkey_alg, pubkey_b64,
    capabilities_sha256, capabilities_json, status, last_seen_at, created_at, updated_at,
    area_id, area_name, custom_name, access_choice, missing_since, max_hazard_class
`

const nodeSelectByIDSQL = `SELECT ` + nodeSelectColumns + ` FROM ambient_node WHERE id = ?`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanNodeRow(sc rowScanner) (NodeRecord, error) {
	var (
		rec             NodeRecord
		nodeClass       string
		pubKeyAlg       string
		capsJSON        string
		status          string
		lastSeenRaw     string
		createdRaw      string
		updatedRaw      string
		accessChoiceRaw string
		missingSinceRaw string
		maxHazardRaw    string
	)
	if err := sc.Scan(
		&rec.ID, &rec.OwnerID, &rec.DeviceID, &rec.Name, &nodeClass, &pubKeyAlg, &rec.PubKeyB64,
		&rec.CapabilitiesSHA256, &capsJSON, &status, &lastSeenRaw, &createdRaw, &updatedRaw,
		&rec.AreaID, &rec.AreaName, &rec.CustomName, &accessChoiceRaw, &missingSinceRaw, &maxHazardRaw,
	); err != nil {
		return NodeRecord{}, err
	}
	rec.NodeClass = NodeClass(nodeClass)
	rec.PubKeyAlg = PubKeyAlg(pubKeyAlg)
	rec.Status = NodeStatus(status)
	rec.AccessChoice = AccessChoice(accessChoiceRaw)
	if !ValidAccessChoice(rec.AccessChoice) {
		rec.AccessChoice = AccessChoiceNotAtAll
	}
	rec.MissingSince = parseTime(missingSinceRaw)
	rec.MaxHazardClass = HazardClass(maxHazardRaw)
	if !ValidHazardClass(rec.MaxHazardClass) {
		rec.MaxHazardClass = HazardSecurityCritical
	}
	rec.LastSeenAt = parseTime(lastSeenRaw)
	rec.CreatedAt = parseTime(createdRaw)
	rec.UpdatedAt = parseTime(updatedRaw)
	if err := json.Unmarshal([]byte(capsJSON), &rec.Capabilities); err != nil {
		return NodeRecord{}, wrapError(ErrorCodeStorageFailed, "decode node capabilities_json", err)
	}
	return rec, nil
}

func (s *SQLiteStore) GetNode(ctx context.Context, nodeID string) (NodeRecord, error) {
	rec, err := scanNodeRow(s.db.QueryRowContext(ctx, nodeSelectByIDSQL, strings.TrimSpace(nodeID)))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return NodeRecord{}, errorf(ErrorCodeNotFound, "ambient node %q not found", nodeID)
		}
		return NodeRecord{}, wrapError(ErrorCodeStorageFailed, "get ambient node", err)
	}
	return rec, nil
}

type NodeListFilter struct {
	OwnerID   string
	NodeClass NodeClass
	Status    NodeStatus
	Limit     int
}

func (s *SQLiteStore) ListNodes(ctx context.Context, filter *NodeListFilter) ([]NodeRecord, error) {
	var (
		ownerID   string
		nodeClass string
		status    string
	)
	limit := 200
	if filter != nil {
		ownerID = strings.TrimSpace(filter.OwnerID)
		nodeClass = string(filter.NodeClass)
		status = string(filter.Status)
		if filter.Limit > 0 && filter.Limit < limit {
			limit = filter.Limit
		}
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT `+nodeSelectColumns+`
FROM ambient_node
WHERE (? = '' OR owner_id = ?)
  AND (? = '' OR node_class = ?)
  AND (? = '' OR status = ?)
ORDER BY created_at ASC, id ASC
LIMIT ?
`, ownerID, ownerID, nodeClass, nodeClass, status, status, limit)
	if err != nil {
		return nil, wrapError(ErrorCodeStorageFailed, "list ambient nodes", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]NodeRecord, 0)
	for rows.Next() {
		rec, scanErr := scanNodeRow(rows)
		if scanErr != nil {
			return nil, wrapError(ErrorCodeStorageFailed, "scan ambient node", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapError(ErrorCodeStorageFailed, "iterate ambient nodes", err)
	}
	return out, nil
}

func (s *SQLiteStore) ApproveNode(ctx context.Context, ownerID, nodeID, expectedCapabilitiesSHA256 string, now time.Time) (NodeRecord, error) {
	ownerID = strings.TrimSpace(ownerID)
	nodeID = strings.TrimSpace(nodeID)
	expectedCapabilitiesSHA256 = strings.ToLower(strings.TrimSpace(expectedCapabilitiesSHA256))
	if nodeID == "" {
		return NodeRecord{}, errorf(ErrorCodeInvalidArgument, "node_id is required")
	}
	if len(expectedCapabilitiesSHA256) != 64 {
		return NodeRecord{}, errorf(ErrorCodeCapabilitiesMismatch, "capabilities_sha256 must be a 64-character hex digest")
	}
	ts := formatTime(now)
	var updated NodeRecord
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		rec, err := scanNodeRow(q.QueryRowContext(txCtx, nodeSelectByIDSQL, nodeID))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errorf(ErrorCodeNotFound, "ambient node %q not found", nodeID)
			}
			return wrapError(ErrorCodeStorageFailed, "load ambient node for approval", err)
		}
		if ownerID != "" && rec.OwnerID != ownerID {
			return errorf(ErrorCodeOwnerOnly, "ambient node %q does not belong to owner", nodeID)
		}
		if rec.CapabilitiesSHA256 != expectedCapabilitiesSHA256 {
			return errorf(ErrorCodeCapabilitiesMismatch, "capabilities_sha256 mismatch for node %q", nodeID)
		}
		nextChoice := rec.AccessChoice
		if nextChoice == AccessChoiceNotAtAll || nextChoice == "" {
			switch {
			case len(rec.Capabilities.Actuators) == 0:
				nextChoice = AccessChoiceMayLook
			case IsCriticalHazard(rec.MaxHazardClass):
				nextChoice = AccessChoiceAsksMe
			default:
				nextChoice = AccessChoiceMaySwitch
			}
		}
		if _, err := q.ExecContext(txCtx, `
UPDATE ambient_node
SET status = 'active', access_choice = ?, updated_at = ?
WHERE id = ?
`, string(nextChoice), ts, nodeID); err != nil {
			return wrapError(ErrorCodeStorageFailed, "approve ambient node", err)
		}
		rec.Status = NodeStatusActive
		rec.AccessChoice = nextChoice
		rec.UpdatedAt = now.UTC()
		updated = rec
		return nil
	})
	if err != nil {
		return NodeRecord{}, err
	}
	return updated, nil
}

func (s *SQLiteStore) RevokeNode(ctx context.Context, ownerID, nodeID string, now time.Time) (NodeRecord, error) {
	ownerID = strings.TrimSpace(ownerID)
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return NodeRecord{}, errorf(ErrorCodeInvalidArgument, "node_id is required")
	}
	ts := formatTime(now)
	var updated NodeRecord
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		rec, err := scanNodeRow(q.QueryRowContext(txCtx, nodeSelectByIDSQL, nodeID))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errorf(ErrorCodeNotFound, "ambient node %q not found", nodeID)
			}
			return wrapError(ErrorCodeStorageFailed, "load ambient node for revoke", err)
		}
		if ownerID != "" && rec.OwnerID != ownerID {
			return errorf(ErrorCodeOwnerOnly, "ambient node %q does not belong to owner", nodeID)
		}
		if _, err := q.ExecContext(txCtx, `
UPDATE ambient_node
SET status = 'revoked', access_choice = 'not_at_all', updated_at = ?
WHERE id = ?
`, ts, nodeID); err != nil {
			return wrapError(ErrorCodeStorageFailed, "revoke ambient node", err)
		}
		rec.Status = NodeStatusRevoked
		rec.AccessChoice = AccessChoiceNotAtAll
		rec.UpdatedAt = now.UTC()
		updated = rec
		return nil
	})
	if err != nil {
		return NodeRecord{}, err
	}
	return updated, nil
}

func isMonotonicAttenuation(prev, next *NodeCapabilities) bool {
	if prev == nil || next == nil {
		return false
	}
	if len(prev.Sensors) != len(next.Sensors) || len(prev.Actuators) != len(next.Actuators) {
		return false
	}
	for i := range prev.Sensors {
		p, n := &prev.Sensors[i], &next.Sensors[i]
		if p.ID != n.ID || p.EventKind != n.EventKind || p.MaxSampleRatePerSec != n.MaxSampleRatePerSec || !slices.Equal(p.Schema, n.Schema) {
			return false
		}
		if !p.OSPermissionGranted && n.OSPermissionGranted {
			return false
		}
	}
	for i := range prev.Actuators {
		p, n := &prev.Actuators[i], &next.Actuators[i]
		if p.ID != n.ID || p.HazardClass != n.HazardClass || !slices.Equal(p.ActionSchema, n.ActionSchema) {
			return false
		}
		if !p.OSPermissionGranted && n.OSPermissionGranted {
			return false
		}
	}
	return true
}

func (s *SQLiteStore) UpdateNodeCapabilities(ctx context.Context, nodeID string, caps NodeCapabilities, preserveActive bool, now time.Time) (NodeRecord, error) {
	canonicalCaps, capSHA, capJSON, err := CanonicalCapabilities(caps)
	if err != nil {
		return NodeRecord{}, err
	}
	ts := formatTime(now)
	var updated NodeRecord
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		rec, err := scanNodeRow(q.QueryRowContext(txCtx, nodeSelectByIDSQL, strings.TrimSpace(nodeID)))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errorf(ErrorCodeNotFound, "ambient node %q not found", nodeID)
			}
			return wrapError(ErrorCodeStorageFailed, "load ambient node", err)
		}
		nextStatus := rec.Status
		nextChoice := rec.AccessChoice
		maxHazard := ComputeMaxHazardClass(canonicalCaps)
		if rec.CapabilitiesSHA256 != capSHA && rec.Status == NodeStatusActive {
			if !preserveActive || !isMonotonicAttenuation(&rec.Capabilities, &canonicalCaps) {
				nextStatus = NodeStatusPending
				nextChoice = AccessChoiceNotAtAll
			}
		}
		if _, err := q.ExecContext(txCtx, `
UPDATE ambient_node
SET capabilities_sha256 = ?, capabilities_json = ?, status = ?, access_choice = ?, max_hazard_class = ?, updated_at = ?
WHERE id = ?
`, capSHA, string(capJSON), string(nextStatus), string(nextChoice), string(maxHazard), ts, rec.ID); err != nil {
			return wrapError(ErrorCodeStorageFailed, "update node capabilities", err)
		}
		rec.Capabilities = canonicalCaps
		rec.CapabilitiesSHA256 = capSHA
		rec.Status = nextStatus
		rec.AccessChoice = nextChoice
		rec.MaxHazardClass = maxHazard
		rec.UpdatedAt = now.UTC()
		updated = rec
		return nil
	})
	if err != nil {
		return NodeRecord{}, err
	}
	return updated, nil
}

func (s *SQLiteStore) TouchNodeLastSeen(ctx context.Context, nodeID string, now time.Time) error {
	ts := formatTime(now)
	if _, err := s.db.ExecContext(ctx, `
UPDATE ambient_node SET last_seen_at = ?, updated_at = ? WHERE id = ?
`, ts, ts, strings.TrimSpace(nodeID)); err != nil {
		return wrapError(ErrorCodeStorageFailed, "update node last_seen_at", err)
	}
	return nil
}

func (s *SQLiteStore) DeleteNode(ctx context.Context, nodeID string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM ambient_node WHERE id = ?`, strings.TrimSpace(nodeID))
	if err != nil {
		return wrapError(ErrorCodeStorageFailed, "delete ambient node", err)
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return errorf(ErrorCodeNotFound, "ambient node %q not found", nodeID)
	}
	return nil
}

func (s *SQLiteStore) BackfillMaxHazardClass(ctx context.Context) error {
	nodes, err := s.ListNodes(ctx, &NodeListFilter{Limit: 1000})
	if err != nil {
		return err
	}
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		for i := range nodes {
			computed := ComputeMaxHazardClass(nodes[i].Capabilities)
			if computed == nodes[i].MaxHazardClass {
				continue
			}
			if _, execErr := q.ExecContext(txCtx, `UPDATE ambient_node SET max_hazard_class = ? WHERE id = ?`, string(computed), nodes[i].ID); execErr != nil {
				return wrapError(ErrorCodeStorageFailed, "backfill ambient node max_hazard_class", execErr)
			}
		}
		return nil
	})
}

func (s *SQLiteStore) ListHomeNodes(ctx context.Context, ownerID string) ([]NodeRecord, error) {
	owner := strings.TrimSpace(ownerID)
	q := sqlite.Conn(ctx, s.db)
	rows, err := q.QueryContext(ctx, `
SELECT `+nodeSelectColumns+`
FROM ambient_node
WHERE (? = '' OR owner_id = ?)
  AND (node_class = 'smart_home' OR area_id <> '')
ORDER BY area_id ASC, name ASC, id ASC
`, owner, owner)
	if err != nil {
		return nil, wrapError(ErrorCodeStorageFailed, "list home ambient nodes", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]NodeRecord, 0)
	for rows.Next() {
		rec, scanErr := scanNodeRow(rows)
		if scanErr != nil {
			return nil, wrapError(ErrorCodeStorageFailed, "scan home ambient node", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapError(ErrorCodeStorageFailed, "iterate home ambient nodes", err)
	}
	return out, nil
}

func (s *SQLiteStore) UpdateNodeHomeChoice(ctx context.Context, ownerID, nodeID string, choice *AccessChoice, customName, areaID, areaName *string, now time.Time) (NodeRecord, error) {
	ownerID = strings.TrimSpace(ownerID)
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return NodeRecord{}, errorf(ErrorCodeInvalidArgument, "node_id is required")
	}
	ts := formatTime(now)
	var updated NodeRecord
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		rec, err := scanNodeRow(q.QueryRowContext(txCtx, nodeSelectByIDSQL, nodeID))
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errorf(ErrorCodeNotFound, "ambient node %q not found", nodeID)
			}
			return wrapError(ErrorCodeStorageFailed, "load ambient node", err)
		}
		if ownerID != "" && rec.OwnerID != ownerID {
			return errorf(ErrorCodeOwnerOnly, "ambient node %q does not belong to owner", nodeID)
		}
		nextStatus := rec.Status
		nextChoice := rec.AccessChoice
		if choice != nil {
			if !ValidAccessChoice(*choice) {
				return errorf(ErrorCodeInvalidArgument, "invalid access choice %q", *choice)
			}
			floor := rec.MaxHazardClass
			if !ValidHazardClass(floor) {
				floor = ComputeMaxHazardClass(rec.Capabilities)
			}
			switch *choice {
			case AccessChoiceNotAtAll:
				nextStatus = NodeStatusRevoked
				nextChoice = AccessChoiceNotAtAll
			case AccessChoiceMayLook:
				nextStatus = NodeStatusActive
				nextChoice = AccessChoiceMayLook
			case AccessChoiceMaySwitch:
				if floor == HazardInformational {
					return errorf(ErrorCodeHazardClassMismatch, "informational ambient node %q cannot be granted may_switch", nodeID)
				}
				if IsCriticalHazard(floor) {
					return errorf(ErrorCodeHazardClassMismatch, "cannot downgrade ambient node %q below hazard floor %q", nodeID, floor)
				}
				nextStatus = NodeStatusActive
				nextChoice = AccessChoiceMaySwitch
			case AccessChoiceAsksMe:
				if floor == HazardInformational {
					return errorf(ErrorCodeHazardClassMismatch, "informational ambient node %q cannot be granted asks_me", nodeID)
				}
				nextStatus = NodeStatusActive
				nextChoice = AccessChoiceAsksMe
			}
		}
		nextCustomName := rec.CustomName
		if customName != nil {
			nextCustomName = strings.TrimSpace(*customName)
		}
		nextAreaID := rec.AreaID
		if areaID != nil {
			nextAreaID = strings.TrimSpace(*areaID)
		}
		nextAreaName := rec.AreaName
		if areaName != nil {
			nextAreaName = strings.TrimSpace(*areaName)
		}
		if _, err := q.ExecContext(txCtx, `
UPDATE ambient_node
SET status = ?, access_choice = ?, custom_name = ?, area_id = ?, area_name = ?, updated_at = ?
WHERE id = ?
`, string(nextStatus), string(nextChoice), nextCustomName, nextAreaID, nextAreaName, ts, nodeID); err != nil {
			return wrapError(ErrorCodeStorageFailed, "update ambient node home choice", err)
		}
		rec.Status = nextStatus
		rec.AccessChoice = nextChoice
		rec.CustomName = nextCustomName
		rec.AreaID = nextAreaID
		rec.AreaName = nextAreaName
		rec.UpdatedAt = now.UTC()
		updated = rec
		return nil
	})
	if err != nil {
		return NodeRecord{}, err
	}
	return updated, nil
}

func (s *SQLiteStore) ListLegacyRules(ctx context.Context) ([]RuleRecord, error) {
	q := sqlite.Conn(ctx, s.db)
	rows, err := q.QueryContext(ctx, `SELECT `+ruleSelectColumns+` FROM ambient_rule ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, wrapError(ErrorCodeStorageFailed, "list legacy ambient rules", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]RuleRecord, 0)
	for rows.Next() {
		rec, scanErr := scanRuleRow(rows)
		if scanErr != nil {
			return nil, wrapError(ErrorCodeStorageFailed, "scan legacy ambient rule", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapError(ErrorCodeStorageFailed, "iterate legacy ambient rules", err)
	}
	return out, nil
}

func (s *SQLiteStore) DeleteLegacyRule(ctx context.Context, ruleID string) error {
	q := sqlite.Conn(ctx, s.db)
	if _, err := q.ExecContext(ctx, `DELETE FROM ambient_rule WHERE id = ?`, strings.TrimSpace(ruleID)); err != nil {
		return wrapError(ErrorCodeStorageFailed, "delete migrated legacy ambient rule", err)
	}
	return nil
}

const ruleSelectColumns = `
    id, owner_id, name, node_filter_json, event_kind, predicate_json,
    script_skill_ref, action_kind, action_config_json, cooldown_seconds,
    last_fired_at, enabled, created_at, updated_at
`

func scanRuleRow(sc rowScanner) (RuleRecord, error) {
	var (
		rec           RuleRecord
		filterJSON    string
		predicateJSON string
		actionKind    string
		actionCfgJSON string
		lastFiredRaw  string
		enabledInt    int
		createdRaw    string
		updatedRaw    string
	)
	if err := sc.Scan(
		&rec.ID, &rec.OwnerID, &rec.Name, &filterJSON, &rec.EventKind, &predicateJSON,
		&rec.ScriptSkillRef, &actionKind, &actionCfgJSON, &rec.CooldownSeconds,
		&lastFiredRaw, &enabledInt, &createdRaw, &updatedRaw,
	); err != nil {
		return RuleRecord{}, err
	}
	rec.ActionKind = ActionKind(actionKind)
	rec.Enabled = enabledInt == 1
	rec.LastFiredAt = parseTime(lastFiredRaw)
	rec.CreatedAt = parseTime(createdRaw)
	rec.UpdatedAt = parseTime(updatedRaw)
	if err := json.Unmarshal([]byte(filterJSON), &rec.NodeFilter); err != nil {
		return RuleRecord{}, wrapError(ErrorCodeStorageFailed, "decode node_filter_json", err)
	}
	if err := json.Unmarshal([]byte(predicateJSON), &rec.Predicate); err != nil {
		return RuleRecord{}, wrapError(ErrorCodeStorageFailed, "decode predicate_json", err)
	}
	if err := json.Unmarshal([]byte(actionCfgJSON), &rec.ActionConfig); err != nil {
		return RuleRecord{}, wrapError(ErrorCodeStorageFailed, "decode action_config_json", err)
	}
	return rec, nil
}

func (s *SQLiteStore) UpsertRule(ctx context.Context, rule *RuleRecord, now time.Time) (RuleRecord, error) {
	if rule == nil {
		return RuleRecord{}, errorf(ErrorCodeInvalidArgument, "rule must not be nil")
	}
	ownerID := strings.TrimSpace(rule.OwnerID)
	if ownerID == "" {
		ownerID = defaultOwnerID
	}
	id := strings.TrimSpace(rule.ID)
	if id == "" {
		id = newID("ambrule")
	}
	filterJSON, err := json.Marshal(rule.NodeFilter)
	if err != nil {
		return RuleRecord{}, wrapError(ErrorCodeInvalidArgument, "marshal node_filter", err)
	}
	predJSON, err := json.Marshal(rule.Predicate)
	if err != nil {
		return RuleRecord{}, wrapError(ErrorCodeInvalidArgument, "marshal predicate", err)
	}
	actionCfgJSON, err := json.Marshal(rule.ActionConfig)
	if err != nil {
		return RuleRecord{}, wrapError(ErrorCodeInvalidArgument, "marshal action_config", err)
	}
	enabledInt := 0
	if rule.Enabled {
		enabledInt = 1
	}
	ts := formatTime(now)
	var out RuleRecord
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		_, execErr := q.ExecContext(txCtx, `
INSERT INTO ambient_rule (
    id, owner_id, name, node_filter_json, event_kind, predicate_json,
    script_skill_ref, action_kind, action_config_json, cooldown_seconds,
    last_fired_at, enabled, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
    name = excluded.name,
    node_filter_json = excluded.node_filter_json,
    event_kind = excluded.event_kind,
    predicate_json = excluded.predicate_json,
    script_skill_ref = excluded.script_skill_ref,
    action_kind = excluded.action_kind,
    action_config_json = excluded.action_config_json,
    cooldown_seconds = excluded.cooldown_seconds,
    enabled = excluded.enabled,
    updated_at = excluded.updated_at
`, id, ownerID, strings.TrimSpace(rule.Name), string(filterJSON), strings.TrimSpace(rule.EventKind),
			string(predJSON), strings.TrimSpace(rule.ScriptSkillRef), string(rule.ActionKind),
			string(actionCfgJSON), rule.CooldownSeconds, enabledInt, ts, ts)
		if execErr != nil {
			return wrapError(ErrorCodeStorageFailed, "upsert ambient rule", execErr)
		}
		var scanErr error
		out, scanErr = scanRuleRow(q.QueryRowContext(txCtx, "SELECT "+ruleSelectColumns+" FROM ambient_rule WHERE id = ?", id))
		if scanErr != nil {
			return wrapError(ErrorCodeStorageFailed, "reload ambient rule", scanErr)
		}
		return nil
	})
	if err != nil {
		return RuleRecord{}, err
	}
	return out, nil
}

func (s *SQLiteStore) ListRules(ctx context.Context, ownerID, eventKind string, enabledOnly bool) ([]RuleRecord, error) {
	owner := strings.TrimSpace(ownerID)
	ek := strings.TrimSpace(eventKind)
	enabledFlag := 0
	if enabledOnly {
		enabledFlag = 1
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT `+ruleSelectColumns+`
FROM ambient_rule
WHERE (? = '' OR owner_id = ?)
  AND (? = '' OR event_kind = ? OR event_kind = '*')
  AND (? = 0 OR enabled = 1)
ORDER BY created_at ASC, id ASC
`, owner, owner, ek, ek, enabledFlag)
	if err != nil {
		return nil, wrapError(ErrorCodeStorageFailed, "list ambient rules", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]RuleRecord, 0)
	for rows.Next() {
		rec, scanErr := scanRuleRow(rows)
		if scanErr != nil {
			return nil, wrapError(ErrorCodeStorageFailed, "scan ambient rule", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapError(ErrorCodeStorageFailed, "iterate ambient rules", err)
	}
	return out, nil
}

// TryClaimRuleCooldown atomically advances last_fired_at only when the rule is
// enabled and its cooldown window has elapsed, preventing concurrent frames from
// double-firing the same rule.
func (s *SQLiteStore) TryClaimRuleCooldown(ctx context.Context, ruleID string, cooldownSeconds int, now time.Time) (bool, error) {
	nowUTC := now.UTC()
	nowStr := formatTime(nowUTC)
	cutoffStr := formatTime(nowUTC.Add(-time.Duration(cooldownSeconds) * time.Second))
	var claimed bool
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		q := sqlite.Conn(txCtx, s.db)
		res, execErr := q.ExecContext(txCtx, `
UPDATE ambient_rule
SET last_fired_at = ?, updated_at = ?
WHERE id = ?
  AND enabled = 1
  AND (last_fired_at = '' OR last_fired_at <= ?)
`, nowStr, nowStr, strings.TrimSpace(ruleID), cutoffStr)
		if execErr != nil {
			return wrapError(ErrorCodeStorageFailed, "claim ambient rule cooldown", execErr)
		}
		n, _ := res.RowsAffected()
		claimed = n == 1
		return nil
	})
	if err != nil {
		return false, err
	}
	return claimed, nil
}

func (s *SQLiteStore) InsertEventLog(ctx context.Context, rec *EventLogRecord) (bool, error) {
	if rec == nil {
		return false, errorf(ErrorCodeInvalidArgument, "event log record must not be nil")
	}
	if rec.ID == "" {
		rec.ID = newID("ambevt")
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO ambient_event_log (
    id, owner_id, node_id, event_kind, dedupe_key, occurred_at, outcome, payload_sha256, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
`, rec.ID, rec.OwnerID, rec.NodeID, rec.EventKind, rec.DedupeKey,
		formatTime(rec.OccurredAt), string(rec.Outcome), rec.PayloadSHA256, formatTime(rec.CreatedAt))
	if err != nil {
		if isUniqueConstraintErr(err) {
			return false, nil
		}
		return false, wrapError(ErrorCodeStorageFailed, "insert ambient event log", err)
	}
	return true, nil
}

func (s *SQLiteStore) UpdateEventOutcome(ctx context.Context, eventID string, outcome EventOutcome) error {
	if _, err := s.db.ExecContext(ctx, `
UPDATE ambient_event_log SET outcome = ? WHERE id = ?
`, string(outcome), strings.TrimSpace(eventID)); err != nil {
		return wrapError(ErrorCodeStorageFailed, "update ambient event outcome", err)
	}
	return nil
}

func (s *SQLiteStore) CountEvents(ctx context.Context, nodeID string) (int, error) {
	var count int
	query := `SELECT COUNT(*) FROM ambient_event_log`
	var args []any
	if strings.TrimSpace(nodeID) != "" {
		query += ` WHERE node_id = ?`
		args = append(args, strings.TrimSpace(nodeID))
	}
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&count); err != nil {
		return 0, wrapError(ErrorCodeStorageFailed, "count ambient events", err)
	}
	return count, nil
}

func (s *SQLiteStore) PruneExpiredEvents(ctx context.Context, cutoff time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
DELETE FROM ambient_event_log WHERE created_at < ?
`, formatTime(cutoff))
	if err != nil {
		return 0, wrapError(ErrorCodeStorageFailed, "prune ambient event log", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}
