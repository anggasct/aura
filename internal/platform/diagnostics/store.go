package diagnostics

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	PlatformWeb     = "web"
	PlatformDesktop = "desktop"
	PlatformAndroid = "android"
	PlatformIOS     = "ios"

	KindUncaughtException = "uncaught_exception"
	KindRenderCrash       = "render_crash"
	KindAPIError          = "api_error"
	KindOperationError    = "operation_error"
	KindWSError           = "ws_error"
	KindRustPanic         = "rust_panic"

	SeverityWarn  = "warn"
	SeverityError = "error"
	SeverityFatal = "fatal"

	StatusOpen     = "open"
	StatusResolved = "resolved"
	StatusIgnored  = "ignored"

	DefaultListLimit = 50
	MaxListLimit     = 200
	MaxBatchEvents   = 10

	timeFormat = "2006-01-02T15:04:05.000000000Z"
)

type Report struct {
	ClientPlatform string       `json:"client_platform"`
	Kind           string       `json:"kind"`
	Severity       string       `json:"severity"`
	Title          string       `json:"title"`
	Message        string       `json:"message"`
	Component      string       `json:"component,omitempty"`
	ErrorCode      string       `json:"error_code,omitempty"`
	RouteOrScreen  string       `json:"route_or_screen,omitempty"`
	AppVersion     string       `json:"app_version,omitempty"`
	OSVersion      string       `json:"os_version,omitempty"`
	HTTPStatus     int          `json:"http_status,omitempty"`
	OperationID    string       `json:"operation_id,omitempty"`
	StackTrace     string       `json:"stack_trace,omitempty"`
	Breadcrumbs    []Breadcrumb `json:"breadcrumbs,omitempty"`
	RequestID      string       `json:"request_id,omitempty"`
}

type ErrorGroup struct {
	ID                string `json:"id"`
	Fingerprint       string `json:"fingerprint"`
	ClientPlatform    string `json:"client_platform"`
	Kind              string `json:"kind"`
	Severity          string `json:"severity"`
	Status            string `json:"status"`
	Title             string `json:"title"`
	Component         string `json:"component"`
	ErrorCode         string `json:"error_code"`
	RouteOrScreen     string `json:"route_or_screen"`
	SampleMessage     string `json:"sample_message"`
	SampleStack       string `json:"sample_stack"`
	SampleAppVersion  string `json:"sample_app_version"`
	OccurrenceCount   int64  `json:"occurrence_count"`
	AffectedDevices   int64  `json:"affected_devices"`
	LastDeviceID      string `json:"last_device_id"`
	LimitationEntryID string `json:"limitation_entry_id"`
	FirstSeenAt       string `json:"first_seen_at"`
	LastSeenAt        string `json:"last_seen_at"`
	ResolvedAt        string `json:"resolved_at"`
	UpdatedAt         string `json:"updated_at"`
}

type ErrorEvent struct {
	ID             string       `json:"id"`
	GroupID        string       `json:"group_id"`
	DeviceID       string       `json:"device_id"`
	ClientPlatform string       `json:"client_platform"`
	AppVersion     string       `json:"app_version"`
	OSVersion      string       `json:"os_version"`
	RouteOrScreen  string       `json:"route_or_screen"`
	Kind           string       `json:"kind"`
	Severity       string       `json:"severity"`
	ErrorCode      string       `json:"error_code"`
	HTTPStatus     int          `json:"http_status"`
	OperationID    string       `json:"operation_id"`
	Message        string       `json:"message"`
	StackTrace     string       `json:"stack_trace"`
	Breadcrumbs    []Breadcrumb `json:"breadcrumbs"`
	RequestID      string       `json:"request_id"`
	CreatedAt      string       `json:"created_at"`
}

type IngestOutcome struct {
	Group        ErrorGroup
	Event        ErrorEvent
	Deduplicated bool
	Reopened     bool
	Ignored      bool
}

type Summary struct {
	OpenGroups              int            `json:"open_groups"`
	FatalGroups24h          int            `json:"fatal_groups_24h"`
	Events24h               int            `json:"events_24h"`
	ByPlatform              map[string]int `json:"by_platform"`
	SentryForwardingEnabled bool           `json:"sentry_forwarding_enabled"`
}

type ListFilter struct {
	Status   string
	Platform string
	Severity string
	Limit    int
	Cursor   string
}

type ListPage struct {
	Groups     []ErrorGroup `json:"groups"`
	NextCursor string       `json:"next_cursor,omitempty"`
}

type PruneResult struct {
	DeletedGroups int64 `json:"deleted_groups"`
	DeletedEvents int64 `json:"deleted_events"`
}

type StoreOptions struct {
	Config            *Config
	MaxEventsPerGroup int
	Clock             func() time.Time
}

type Store struct {
	db    *sql.DB
	clock func() time.Time

	mu                sync.RWMutex
	enabled           bool
	retentionDays     int
	maxGroups         int
	maxEventsPerGroup int
}

type listCursor struct {
	LastSeenAt string `json:"t"`
	ID         string `json:"i"`
}

func NewStore(db *sql.DB, opts *StoreOptions) (*Store, error) {
	if db == nil {
		return nil, newError(ErrorCodeInvalidArgument, "diagnostics store requires a database")
	}
	cfg := Default()
	maxEvents := DefaultMaxEventsPerGroup
	clock := func() time.Time { return time.Now().UTC() }
	if opts != nil {
		if opts.Config != nil {
			cfg = *opts.Config
		}
		if opts.MaxEventsPerGroup > 0 {
			maxEvents = opts.MaxEventsPerGroup
		}
		if opts.Clock != nil {
			clock = opts.Clock
		}
	}
	if cfg.RetentionDays <= 0 {
		cfg.RetentionDays = DefaultRetentionDays
	}
	if cfg.MaxGroups <= 0 {
		cfg.MaxGroups = DefaultMaxGroups
	}
	return &Store{
		db:                db,
		clock:             clock,
		enabled:           cfg.Enabled,
		retentionDays:     cfg.RetentionDays,
		maxGroups:         cfg.MaxGroups,
		maxEventsPerGroup: maxEvents,
	}, nil
}

func (s *Store) UpdateConfig(cfg Config) {
	if s == nil {
		return
	}
	retention := cfg.RetentionDays
	if retention <= 0 {
		retention = DefaultRetentionDays
	}
	maxGroups := cfg.MaxGroups
	if maxGroups <= 0 {
		maxGroups = DefaultMaxGroups
	}
	s.mu.Lock()
	s.enabled = cfg.Enabled
	s.retentionDays = retention
	s.maxGroups = maxGroups
	s.mu.Unlock()
}

func (s *Store) Enabled() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	enabled := s.enabled
	s.mu.RUnlock()
	return enabled
}

func (s *Store) limits() (enabled bool, retentionDays, maxGroups, maxEvents int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.enabled, s.retentionDays, s.maxGroups, s.maxEventsPerGroup
}

func ValidPlatform(v string) bool {
	switch v {
	case PlatformWeb, PlatformDesktop, PlatformAndroid, PlatformIOS:
		return true
	default:
		return false
	}
}

func ValidKind(v string) bool {
	switch v {
	case KindUncaughtException, KindRenderCrash, KindAPIError, KindOperationError, KindWSError, KindRustPanic:
		return true
	default:
		return false
	}
}

func ValidSeverity(v string) bool {
	switch v {
	case SeverityWarn, SeverityError, SeverityFatal:
		return true
	default:
		return false
	}
}

func ValidStatus(v string) bool {
	switch v {
	case StatusOpen, StatusResolved, StatusIgnored:
		return true
	default:
		return false
	}
}

func severityRank(v string) int {
	switch v {
	case SeverityFatal:
		return 3
	case SeverityError:
		return 2
	case SeverityWarn:
		return 1
	default:
		return 0
	}
}

func newRandomID(prefix string) (string, error) {
	var raw [12]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", wrapError(ErrorCodeStorage, "generate diagnostics identifier", err)
	}
	return prefix + hex.EncodeToString(raw[:]), nil
}

func classifyStorageErr(err error, detail string) error {
	if err == nil {
		return nil
	}
	classified := sqlite.Classify(err)
	if fault.HasCode(classified, sqlite.ErrorCodeConstraint) {
		return wrapError(ErrorCodeInvalidArgument, detail, classified)
	}
	return wrapError(ErrorCodeStorage, detail, classified)
}

func (s *Store) Record(ctx context.Context, deviceID string, report *Report, scrubber *Scrubber) (IngestOutcome, error) {
	if s == nil || s.db == nil {
		return IngestOutcome{}, newError(ErrorCodeInvalidArgument, "diagnostics store is not initialized")
	}
	if report == nil {
		return IngestOutcome{}, newError(ErrorCodeInvalidArgument, "report is required")
	}
	enabled, retentionDays, maxGroups, maxEvents := s.limits()
	if !enabled {
		return IngestOutcome{}, newError(ErrorCodeDisabled, "client error diagnostics is disabled")
	}
	cleanDeviceID := strings.TrimSpace(deviceID)
	if cleanDeviceID == "" || len(cleanDeviceID) > 64 {
		return IngestOutcome{}, newError(ErrorCodeInvalidArgument, "device_id must be between 1 and 64 characters")
	}
	platform := strings.ToLower(strings.TrimSpace(report.ClientPlatform))
	if !ValidPlatform(platform) {
		return IngestOutcome{}, errorf(ErrorCodeInvalidArgument, "unsupported client_platform %q", report.ClientPlatform)
	}
	kind := strings.ToLower(strings.TrimSpace(report.Kind))
	if !ValidKind(kind) {
		return IngestOutcome{}, errorf(ErrorCodeInvalidArgument, "unsupported kind %q", report.Kind)
	}
	severity := strings.ToLower(strings.TrimSpace(report.Severity))
	if !ValidSeverity(severity) {
		return IngestOutcome{}, errorf(ErrorCodeInvalidArgument, "unsupported severity %q", report.Severity)
	}
	if report.HTTPStatus < 0 || report.HTTPStatus > 599 {
		return IngestOutcome{}, newError(ErrorCodeInvalidArgument, "http_status must be between 0 and 599")
	}

	if scrubber == nil {
		scrubber = NewScrubber(nil)
	}
	scrubTitle := scrubber.ScrubText(report.Title, MaxTitleBytes, false)
	scrubMessage := scrubber.ScrubText(report.Message, MaxMessageBytes, true)
	scrubComponent := scrubber.ScrubText(report.Component, MaxComponentBytes, false)
	scrubErrorCode := scrubber.ScrubText(report.ErrorCode, MaxErrorCodeBytes, false)
	scrubRoute := scrubber.ScrubRoute(report.RouteOrScreen)
	scrubAppVersion := scrubber.ScrubText(report.AppVersion, MaxVersionBytes, false)
	scrubOSVersion := scrubber.ScrubText(report.OSVersion, MaxVersionBytes, false)
	scrubOpID := scrubber.ScrubText(report.OperationID, MaxOperationIDBytes, false)
	scrubStack := scrubber.ScrubText(report.StackTrace, MaxStackBytes, true)
	scrubReqID := scrubber.ScrubText(report.RequestID, MaxRequestIDBytes, false)
	scrubBreadcrumbs, breadcrumbsJSON, err := scrubber.ScrubBreadcrumbs(report.Breadcrumbs)
	if err != nil {
		return IngestOutcome{}, err
	}

	if scrubTitle == "" {
		scrubTitle = truncateUTF8(cmp.Or(scrubMessage, kind), MaxTitleBytes)
	}
	if scrubTitle == "" {
		scrubTitle = kind
	}

	fp := ComputeFingerprint(platform, kind, scrubComponent, scrubErrorCode, scrubTitle, scrubStack)
	now := s.clock().UTC()
	nowStr := now.Format(timeFormat)

	var outcome IngestOutcome
	err = sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var existing ErrorGroup
		lookupErr := conn.QueryRowContext(txCtx, `
			SELECT id, fingerprint, client_platform, kind, severity, status, title, component,
			       error_code, route_or_screen, sample_message, sample_stack, sample_app_version,
			       occurrence_count, affected_devices, last_device_id, limitation_entry_id,
			       first_seen_at, last_seen_at, resolved_at, updated_at
			FROM client_error_group
			WHERE fingerprint = ?`, fp).Scan(
			&existing.ID, &existing.Fingerprint, &existing.ClientPlatform, &existing.Kind, &existing.Severity,
			&existing.Status, &existing.Title, &existing.Component, &existing.ErrorCode, &existing.RouteOrScreen,
			&existing.SampleMessage, &existing.SampleStack, &existing.SampleAppVersion,
			&existing.OccurrenceCount, &existing.AffectedDevices, &existing.LastDeviceID, &existing.LimitationEntryID,
			&existing.FirstSeenAt, &existing.LastSeenAt, &existing.ResolvedAt, &existing.UpdatedAt,
		)
		if lookupErr != nil && !errors.Is(lookupErr, sql.ErrNoRows) {
			return classifyStorageErr(lookupErr, "lookup client error group")
		}

		var group ErrorGroup
		var deduplicated, reopened, ignored bool
		if errors.Is(lookupErr, sql.ErrNoRows) {
			groupID, idErr := newRandomID("ceg_")
			if idErr != nil {
				return idErr
			}
			group = ErrorGroup{
				ID:               groupID,
				Fingerprint:      fp,
				ClientPlatform:   platform,
				Kind:             kind,
				Severity:         severity,
				Status:           StatusOpen,
				Title:            scrubTitle,
				Component:        scrubComponent,
				ErrorCode:        scrubErrorCode,
				RouteOrScreen:    scrubRoute,
				SampleMessage:    scrubMessage,
				SampleStack:      scrubStack,
				SampleAppVersion: scrubAppVersion,
				OccurrenceCount:  1,
				AffectedDevices:  1,
				LastDeviceID:     cleanDeviceID,
				FirstSeenAt:      nowStr,
				LastSeenAt:       nowStr,
				ResolvedAt:       "",
				UpdatedAt:        nowStr,
			}
			if _, execErr := conn.ExecContext(txCtx, `
				INSERT INTO client_error_group (
					id, fingerprint, client_platform, kind, severity, status, title, component,
					error_code, route_or_screen, sample_message, sample_stack, sample_app_version,
					occurrence_count, affected_devices, last_device_id, limitation_entry_id,
					first_seen_at, last_seen_at, resolved_at, updated_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, '', ?)`,
				group.ID, group.Fingerprint, group.ClientPlatform, group.Kind, group.Severity, group.Status,
				group.Title, group.Component, group.ErrorCode, group.RouteOrScreen, group.SampleMessage,
				group.SampleStack, group.SampleAppVersion, group.OccurrenceCount, group.AffectedDevices,
				group.LastDeviceID, group.FirstSeenAt, group.LastSeenAt, group.UpdatedAt,
			); execErr != nil {
				return classifyStorageErr(execErr, "insert client error group")
			}
		} else {
			deduplicated = true
			group = existing
			group.OccurrenceCount++
			group.LastDeviceID = cleanDeviceID
			group.LastSeenAt = nowStr
			group.UpdatedAt = nowStr
			if severityRank(severity) > severityRank(group.Severity) {
				group.Severity = severity
			}
			if scrubMessage != "" {
				group.SampleMessage = scrubMessage
			}
			if scrubStack != "" {
				group.SampleStack = scrubStack
			}
			if scrubAppVersion != "" {
				group.SampleAppVersion = scrubAppVersion
			}
			if scrubRoute != "" {
				group.RouteOrScreen = scrubRoute
			}
			switch group.Status {
			case StatusResolved:
				group.Status = StatusOpen
				group.ResolvedAt = ""
				reopened = true
			case StatusIgnored:
				ignored = true
			}
		}

		eventID, idErr := newRandomID("cee_")
		if idErr != nil {
			return idErr
		}
		ev := ErrorEvent{
			ID:             eventID,
			GroupID:        group.ID,
			DeviceID:       cleanDeviceID,
			ClientPlatform: platform,
			AppVersion:     scrubAppVersion,
			OSVersion:      scrubOSVersion,
			RouteOrScreen:  scrubRoute,
			Kind:           kind,
			Severity:       severity,
			ErrorCode:      scrubErrorCode,
			HTTPStatus:     report.HTTPStatus,
			OperationID:    scrubOpID,
			Message:        scrubMessage,
			StackTrace:     scrubStack,
			Breadcrumbs:    scrubBreadcrumbs,
			RequestID:      scrubReqID,
			CreatedAt:      nowStr,
		}
		if _, execErr := conn.ExecContext(txCtx, `
			INSERT INTO client_error_event (
				id, group_id, device_id, client_platform, app_version, os_version,
				route_or_screen, kind, severity, error_code, http_status, operation_id,
				message, stack_trace, breadcrumbs_json, request_id, created_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ev.ID, ev.GroupID, ev.DeviceID, ev.ClientPlatform, ev.AppVersion, ev.OSVersion,
			ev.RouteOrScreen, ev.Kind, ev.Severity, ev.ErrorCode, ev.HTTPStatus, ev.OperationID,
			ev.Message, ev.StackTrace, breadcrumbsJSON, ev.RequestID, ev.CreatedAt,
		); execErr != nil {
			return classifyStorageErr(execErr, "insert client error event")
		}

		if deduplicated {
			var distinctDevices int64
			if qErr := conn.QueryRowContext(txCtx, `
				SELECT COUNT(DISTINCT device_id) FROM client_error_event WHERE group_id = ?`,
				group.ID,
			).Scan(&distinctDevices); qErr != nil {
				return classifyStorageErr(qErr, "count affected devices")
			}
			if distinctDevices > group.AffectedDevices {
				group.AffectedDevices = distinctDevices
			}
			if _, execErr := conn.ExecContext(txCtx, `
				UPDATE client_error_group
				SET severity = ?, status = ?, route_or_screen = ?, sample_message = ?, sample_stack = ?,
				    sample_app_version = ?, occurrence_count = ?, affected_devices = ?, last_device_id = ?,
				    last_seen_at = ?, resolved_at = ?, updated_at = ?
				WHERE id = ?`,
				group.Severity, group.Status, group.RouteOrScreen, group.SampleMessage, group.SampleStack,
				group.SampleAppVersion, group.OccurrenceCount, group.AffectedDevices, group.LastDeviceID,
				group.LastSeenAt, group.ResolvedAt, group.UpdatedAt, group.ID,
			); execErr != nil {
				return classifyStorageErr(execErr, "update client error group")
			}
		}

		if _, execErr := conn.ExecContext(txCtx, `
			DELETE FROM client_error_event
			WHERE group_id = ?
			  AND id NOT IN (
				SELECT id FROM client_error_event
				WHERE group_id = ?
				ORDER BY created_at DESC, id DESC
				LIMIT ?
			  )`, group.ID, group.ID, maxEvents); execErr != nil {
			return classifyStorageErr(execErr, "trim client error events")
		}

		cutoff := now.Add(-time.Duration(retentionDays) * 24 * time.Hour).Format(timeFormat)
		if _, _, pruneErr := pruneInConn(txCtx, conn, cutoff, maxGroups, group.ID); pruneErr != nil {
			return pruneErr
		}

		outcome = IngestOutcome{
			Group:        group,
			Event:        ev,
			Deduplicated: deduplicated,
			Reopened:     reopened,
			Ignored:      ignored,
		}
		return nil
	})
	if err != nil {
		return IngestOutcome{}, err
	}
	return outcome, nil
}

func pruneInConn(ctx context.Context, conn sqlite.Querier, cutoff string, maxGroups int, keepGroupID string) (deletedGroups, deletedEvents int64, err error) {
	evRes, err := conn.ExecContext(ctx, `DELETE FROM client_error_event WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, 0, classifyStorageErr(err, "prune expired client error events")
	}
	deletedEvents, _ = evRes.RowsAffected()

	var grpRes sql.Result
	if keepGroupID != "" {
		grpRes, err = conn.ExecContext(ctx, `DELETE FROM client_error_group WHERE last_seen_at < ? AND id <> ?`, cutoff, keepGroupID)
	} else {
		grpRes, err = conn.ExecContext(ctx, `DELETE FROM client_error_group WHERE last_seen_at < ?`, cutoff)
	}
	if err != nil {
		return 0, 0, classifyStorageErr(err, "prune expired client error groups")
	}
	deletedGroups, _ = grpRes.RowsAffected()

	if maxGroups > 0 {
		var total int
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM client_error_group`).Scan(&total); err != nil {
			return 0, 0, classifyStorageErr(err, "count client error groups")
		}
		if excess := total - maxGroups; excess > 0 {
			var capRes sql.Result
			if keepGroupID != "" {
				capRes, err = conn.ExecContext(ctx, `
					DELETE FROM client_error_group
					WHERE id IN (
						SELECT id FROM client_error_group
						WHERE id <> ?
						ORDER BY CASE status WHEN 'open' THEN 1 ELSE 0 END ASC, last_seen_at ASC, id ASC
						LIMIT ?
					)`, keepGroupID, excess)
			} else {
				capRes, err = conn.ExecContext(ctx, `
					DELETE FROM client_error_group
					WHERE id IN (
						SELECT id FROM client_error_group
						ORDER BY CASE status WHEN 'open' THEN 1 ELSE 0 END ASC, last_seen_at ASC, id ASC
						LIMIT ?
					)`, excess)
			}
			if err != nil {
				return 0, 0, classifyStorageErr(err, "evict excess client error groups")
			}
			evicted, _ := capRes.RowsAffected()
			deletedGroups += evicted
		}
	}
	return deletedGroups, deletedEvents, nil
}

func (s *Store) Prune(ctx context.Context, olderThan time.Duration) (PruneResult, error) {
	if s == nil || s.db == nil {
		return PruneResult{}, newError(ErrorCodeInvalidArgument, "diagnostics store is not initialized")
	}
	if olderThan < 0 {
		return PruneResult{}, newError(ErrorCodeInvalidArgument, "older_than must not be negative")
	}
	_, retentionDays, maxGroups, _ := s.limits()
	if olderThan == 0 {
		olderThan = time.Duration(retentionDays) * 24 * time.Hour
	}
	cutoff := s.clock().UTC().Add(-olderThan).Format(timeFormat)

	var out PruneResult
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		dg, de, err := pruneInConn(txCtx, conn, cutoff, maxGroups, "")
		if err != nil {
			return err
		}
		out = PruneResult{
			DeletedGroups: dg,
			DeletedEvents: de,
		}
		return nil
	})
	if err != nil {
		return PruneResult{}, err
	}
	return out, nil
}

func encodeCursor(lastSeenAt, id string) (string, error) {
	raw, err := json.Marshal(listCursor{LastSeenAt: lastSeenAt, ID: id})
	if err != nil {
		return "", wrapError(ErrorCodeStorage, "encode diagnostics cursor", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func decodeCursor(raw string) (listCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return listCursor{}, newError(ErrorCodeInvalidArgument, "invalid diagnostics cursor")
	}
	var c listCursor
	if err := json.Unmarshal(decoded, &c); err != nil || strings.TrimSpace(c.LastSeenAt) == "" || strings.TrimSpace(c.ID) == "" {
		return listCursor{}, newError(ErrorCodeInvalidArgument, "invalid diagnostics cursor")
	}
	return c, nil
}

func (s *Store) List(ctx context.Context, filter ListFilter) (ListPage, error) {
	if s == nil || s.db == nil {
		return ListPage{}, newError(ErrorCodeInvalidArgument, "diagnostics store is not initialized")
	}
	if filter.Limit < 0 {
		return ListPage{}, newError(ErrorCodeInvalidArgument, "limit must not be negative")
	}
	limit := filter.Limit
	if limit == 0 {
		limit = DefaultListLimit
	}
	if limit > MaxListLimit {
		limit = MaxListLimit
	}

	status := strings.ToLower(strings.TrimSpace(filter.Status))
	if status != "" && status != "all" && !ValidStatus(status) {
		return ListPage{}, errorf(ErrorCodeInvalidArgument, "unsupported status filter %q", filter.Status)
	}
	platform := strings.ToLower(strings.TrimSpace(filter.Platform))
	if platform != "" && !ValidPlatform(platform) {
		return ListPage{}, errorf(ErrorCodeInvalidArgument, "unsupported platform filter %q", filter.Platform)
	}
	severity := strings.ToLower(strings.TrimSpace(filter.Severity))
	if severity != "" && !ValidSeverity(severity) {
		return ListPage{}, errorf(ErrorCodeInvalidArgument, "unsupported severity filter %q", filter.Severity)
	}

	clauses := make([]string, 0, 4)
	args := make([]any, 0, 6)
	if status != "" && status != "all" {
		clauses = append(clauses, "status = ?")
		args = append(args, status)
	}
	if platform != "" {
		clauses = append(clauses, "client_platform = ?")
		args = append(args, platform)
	}
	if severity != "" {
		clauses = append(clauses, "severity = ?")
		args = append(args, severity)
	}
	if strings.TrimSpace(filter.Cursor) != "" {
		cur, err := decodeCursor(filter.Cursor)
		if err != nil {
			return ListPage{}, err
		}
		clauses = append(clauses, "(last_seen_at < ? OR (last_seen_at = ? AND id < ?))")
		args = append(args, cur.LastSeenAt, cur.LastSeenAt, cur.ID)
	}

	query := `
		SELECT id, fingerprint, client_platform, kind, severity, status, title, component,
		       error_code, route_or_screen, sample_message, sample_stack, sample_app_version,
		       occurrence_count, affected_devices, last_device_id, limitation_entry_id,
		       first_seen_at, last_seen_at, resolved_at, updated_at
		FROM client_error_group`
	if len(clauses) > 0 {
		query += " WHERE " + strings.Join(clauses, " AND ")
	}
	query += " ORDER BY last_seen_at DESC, id DESC LIMIT ?"
	args = append(args, limit+1)

	conn := sqlite.Conn(ctx, s.db)
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return ListPage{}, classifyStorageErr(err, "list client error groups")
	}
	defer func() { _ = rows.Close() }()

	groups := make([]ErrorGroup, 0, min(limit+1, 64))
	for rows.Next() {
		var g ErrorGroup
		if err := rows.Scan(
			&g.ID, &g.Fingerprint, &g.ClientPlatform, &g.Kind, &g.Severity, &g.Status,
			&g.Title, &g.Component, &g.ErrorCode, &g.RouteOrScreen, &g.SampleMessage,
			&g.SampleStack, &g.SampleAppVersion, &g.OccurrenceCount, &g.AffectedDevices,
			&g.LastDeviceID, &g.LimitationEntryID, &g.FirstSeenAt, &g.LastSeenAt,
			&g.ResolvedAt, &g.UpdatedAt,
		); err != nil {
			return ListPage{}, classifyStorageErr(err, "scan client error group")
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return ListPage{}, classifyStorageErr(err, "iterate client error groups")
	}

	var nextCursor string
	if len(groups) > limit {
		groups = groups[:limit]
		last := groups[len(groups)-1]
		nextCursor, err = encodeCursor(last.LastSeenAt, last.ID)
		if err != nil {
			return ListPage{}, err
		}
	}
	return ListPage{
		Groups:     groups,
		NextCursor: nextCursor,
	}, nil
}

func (s *Store) Get(ctx context.Context, groupID string) (ErrorGroup, []ErrorEvent, error) {
	if s == nil || s.db == nil {
		return ErrorGroup{}, nil, newError(ErrorCodeInvalidArgument, "diagnostics store is not initialized")
	}
	cleanID := strings.TrimSpace(groupID)
	if cleanID == "" || len(cleanID) > 64 {
		return ErrorGroup{}, nil, newError(ErrorCodeInvalidArgument, "group_id must be between 1 and 64 characters")
	}
	conn := sqlite.Conn(ctx, s.db)
	var g ErrorGroup
	err := conn.QueryRowContext(ctx, `
		SELECT id, fingerprint, client_platform, kind, severity, status, title, component,
		       error_code, route_or_screen, sample_message, sample_stack, sample_app_version,
		       occurrence_count, affected_devices, last_device_id, limitation_entry_id,
		       first_seen_at, last_seen_at, resolved_at, updated_at
		FROM client_error_group
		WHERE id = ?`, cleanID).Scan(
		&g.ID, &g.Fingerprint, &g.ClientPlatform, &g.Kind, &g.Severity, &g.Status,
		&g.Title, &g.Component, &g.ErrorCode, &g.RouteOrScreen, &g.SampleMessage,
		&g.SampleStack, &g.SampleAppVersion, &g.OccurrenceCount, &g.AffectedDevices,
		&g.LastDeviceID, &g.LimitationEntryID, &g.FirstSeenAt, &g.LastSeenAt,
		&g.ResolvedAt, &g.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrorGroup{}, nil, errorf(ErrorCodeNotFound, "client error group %q not found", cleanID)
	}
	if err != nil {
		return ErrorGroup{}, nil, classifyStorageErr(err, "get client error group")
	}

	_, _, _, maxEvents := s.limits()
	rows, err := conn.QueryContext(ctx, `
		SELECT id, group_id, device_id, client_platform, app_version, os_version,
		       route_or_screen, kind, severity, error_code, http_status, operation_id,
		       message, stack_trace, breadcrumbs_json, request_id, created_at
		FROM client_error_event
		WHERE group_id = ?
		ORDER BY created_at DESC, id DESC
		LIMIT ?`, cleanID, maxEvents)
	if err != nil {
		return ErrorGroup{}, nil, classifyStorageErr(err, "list client error events")
	}
	defer func() { _ = rows.Close() }()

	events := make([]ErrorEvent, 0, min(maxEvents, 20))
	for rows.Next() {
		var ev ErrorEvent
		var bcJSON string
		if err := rows.Scan(
			&ev.ID, &ev.GroupID, &ev.DeviceID, &ev.ClientPlatform, &ev.AppVersion, &ev.OSVersion,
			&ev.RouteOrScreen, &ev.Kind, &ev.Severity, &ev.ErrorCode, &ev.HTTPStatus, &ev.OperationID,
			&ev.Message, &ev.StackTrace, &bcJSON, &ev.RequestID, &ev.CreatedAt,
		); err != nil {
			return ErrorGroup{}, nil, classifyStorageErr(err, "scan client error event")
		}
		if bcJSON != "" {
			if err := json.Unmarshal([]byte(bcJSON), &ev.Breadcrumbs); err != nil {
				return ErrorGroup{}, nil, wrapError(ErrorCodeStorage, "decode client error breadcrumbs", err)
			}
		}
		if ev.Breadcrumbs == nil {
			ev.Breadcrumbs = []Breadcrumb{}
		}
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return ErrorGroup{}, nil, classifyStorageErr(err, "iterate client error events")
	}
	return g, events, nil
}

func (s *Store) SetStatus(ctx context.Context, groupID, status string) (ErrorGroup, error) {
	if s == nil || s.db == nil {
		return ErrorGroup{}, newError(ErrorCodeInvalidArgument, "diagnostics store is not initialized")
	}
	cleanID := strings.TrimSpace(groupID)
	if cleanID == "" || len(cleanID) > 64 {
		return ErrorGroup{}, newError(ErrorCodeInvalidArgument, "group_id must be between 1 and 64 characters")
	}
	normStatus := strings.ToLower(strings.TrimSpace(status))
	if !ValidStatus(normStatus) {
		return ErrorGroup{}, errorf(ErrorCodeInvalidArgument, "unsupported status %q", status)
	}
	nowStr := s.clock().UTC().Format(timeFormat)
	resolvedAt := ""
	if normStatus == StatusResolved {
		resolvedAt = nowStr
	}

	var updated ErrorGroup
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		res, err := conn.ExecContext(txCtx, `
			UPDATE client_error_group
			SET status = ?, resolved_at = ?, updated_at = ?
			WHERE id = ?`, normStatus, resolvedAt, nowStr, cleanID)
		if err != nil {
			return classifyStorageErr(err, "update client error group status")
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return errorf(ErrorCodeNotFound, "client error group %q not found", cleanID)
		}
		err = conn.QueryRowContext(txCtx, `
			SELECT id, fingerprint, client_platform, kind, severity, status, title, component,
			       error_code, route_or_screen, sample_message, sample_stack, sample_app_version,
			       occurrence_count, affected_devices, last_device_id, limitation_entry_id,
			       first_seen_at, last_seen_at, resolved_at, updated_at
			FROM client_error_group
			WHERE id = ?`, cleanID).Scan(
			&updated.ID, &updated.Fingerprint, &updated.ClientPlatform, &updated.Kind, &updated.Severity,
			&updated.Status, &updated.Title, &updated.Component, &updated.ErrorCode, &updated.RouteOrScreen,
			&updated.SampleMessage, &updated.SampleStack, &updated.SampleAppVersion,
			&updated.OccurrenceCount, &updated.AffectedDevices, &updated.LastDeviceID, &updated.LimitationEntryID,
			&updated.FirstSeenAt, &updated.LastSeenAt, &updated.ResolvedAt, &updated.UpdatedAt,
		)
		if err != nil {
			return classifyStorageErr(err, "reload client error group")
		}
		return nil
	})
	if err != nil {
		return ErrorGroup{}, err
	}
	return updated, nil
}

func (s *Store) SetLimitationEntryID(ctx context.Context, groupID, entryID string) (ErrorGroup, error) {
	if s == nil || s.db == nil {
		return ErrorGroup{}, newError(ErrorCodeInvalidArgument, "diagnostics store is not initialized")
	}
	cleanID := strings.TrimSpace(groupID)
	cleanEntryID := strings.TrimSpace(entryID)
	if cleanID == "" || len(cleanID) > 64 {
		return ErrorGroup{}, newError(ErrorCodeInvalidArgument, "group_id must be between 1 and 64 characters")
	}
	if cleanEntryID == "" || len(cleanEntryID) > 64 {
		return ErrorGroup{}, newError(ErrorCodeInvalidArgument, "limitation_entry_id must be between 1 and 64 characters")
	}
	nowStr := s.clock().UTC().Format(timeFormat)

	var updated ErrorGroup
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		res, err := conn.ExecContext(txCtx, `
			UPDATE client_error_group
			SET limitation_entry_id = ?, updated_at = ?
			WHERE id = ?`, cleanEntryID, nowStr, cleanID)
		if err != nil {
			return classifyStorageErr(err, "link limitation entry to client error group")
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return errorf(ErrorCodeNotFound, "client error group %q not found", cleanID)
		}
		err = conn.QueryRowContext(txCtx, `
			SELECT id, fingerprint, client_platform, kind, severity, status, title, component,
			       error_code, route_or_screen, sample_message, sample_stack, sample_app_version,
			       occurrence_count, affected_devices, last_device_id, limitation_entry_id,
			       first_seen_at, last_seen_at, resolved_at, updated_at
			FROM client_error_group
			WHERE id = ?`, cleanID).Scan(
			&updated.ID, &updated.Fingerprint, &updated.ClientPlatform, &updated.Kind, &updated.Severity,
			&updated.Status, &updated.Title, &updated.Component, &updated.ErrorCode, &updated.RouteOrScreen,
			&updated.SampleMessage, &updated.SampleStack, &updated.SampleAppVersion,
			&updated.OccurrenceCount, &updated.AffectedDevices, &updated.LastDeviceID, &updated.LimitationEntryID,
			&updated.FirstSeenAt, &updated.LastSeenAt, &updated.ResolvedAt, &updated.UpdatedAt,
		)
		if err != nil {
			return classifyStorageErr(err, "reload client error group")
		}
		return nil
	})
	if err != nil {
		return ErrorGroup{}, err
	}
	return updated, nil
}

func (s *Store) Delete(ctx context.Context, groupID string) error {
	if s == nil || s.db == nil {
		return newError(ErrorCodeInvalidArgument, "diagnostics store is not initialized")
	}
	cleanID := strings.TrimSpace(groupID)
	if cleanID == "" || len(cleanID) > 64 {
		return newError(ErrorCodeInvalidArgument, "group_id must be between 1 and 64 characters")
	}
	return sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		res, err := conn.ExecContext(txCtx, `DELETE FROM client_error_group WHERE id = ?`, cleanID)
		if err != nil {
			return classifyStorageErr(err, "delete client error group")
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return errorf(ErrorCodeNotFound, "client error group %q not found", cleanID)
		}
		return nil
	})
}

func (s *Store) Summary(ctx context.Context, sentryForwardingEnabled bool) (Summary, error) {
	if s == nil || s.db == nil {
		return Summary{}, newError(ErrorCodeInvalidArgument, "diagnostics store is not initialized")
	}
	conn := sqlite.Conn(ctx, s.db)
	since24h := s.clock().UTC().Add(-24 * time.Hour).Format(timeFormat)

	out := Summary{
		ByPlatform:              map[string]int{},
		SentryForwardingEnabled: sentryForwardingEnabled,
	}
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM client_error_group WHERE status = 'open'`).Scan(&out.OpenGroups); err != nil {
		return Summary{}, classifyStorageErr(err, "count open client error groups")
	}
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM client_error_group
		WHERE status = 'open' AND severity = 'fatal' AND last_seen_at >= ?`, since24h).Scan(&out.FatalGroups24h); err != nil {
		return Summary{}, classifyStorageErr(err, "count recent fatal client error groups")
	}
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM client_error_event WHERE created_at >= ?`, since24h).Scan(&out.Events24h); err != nil {
		return Summary{}, classifyStorageErr(err, "count recent client error events")
	}

	rows, err := conn.QueryContext(ctx, `
		SELECT client_platform, COUNT(*)
		FROM client_error_group
		WHERE status = 'open'
		GROUP BY client_platform`)
	if err != nil {
		return Summary{}, classifyStorageErr(err, "group open client errors by platform")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var platform string
		var count int
		if err := rows.Scan(&platform, &count); err != nil {
			return Summary{}, classifyStorageErr(err, "scan platform count")
		}
		out.ByPlatform[platform] = count
	}
	if err := rows.Err(); err != nil {
		return Summary{}, classifyStorageErr(err, "iterate platform counts")
	}
	return out, nil
}

func (s *Store) CountRecentFatalOpen(ctx context.Context, window time.Duration) (int, error) {
	if s == nil || s.db == nil {
		return 0, newError(ErrorCodeInvalidArgument, "diagnostics store is not initialized")
	}
	if window <= 0 {
		window = 15 * time.Minute
	}
	since := s.clock().UTC().Add(-window).Format(timeFormat)
	var count int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `
		SELECT COUNT(*) FROM client_error_group
		WHERE status = 'open' AND severity = 'fatal' AND last_seen_at >= ?`, since).Scan(&count)
	if err != nil {
		return 0, classifyStorageErr(err, "count recent fatal client errors")
	}
	return count, nil
}

func ParsePruneDuration(raw string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	if strings.HasSuffix(trimmed, "d") {
		numStr := strings.TrimSuffix(trimmed, "d")
		days, err := strconv.Atoi(numStr)
		if err != nil || days <= 0 || strconv.Itoa(days) != numStr {
			return 0, errorf(ErrorCodeInvalidArgument, "invalid older_than duration %q", raw)
		}
		if days > MaxRetentionDays {
			return 0, errorf(ErrorCodeInvalidArgument, "older_than exceeds maximum %d days", MaxRetentionDays)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(trimmed)
	if err != nil || d <= 0 {
		return 0, errorf(ErrorCodeInvalidArgument, "invalid older_than duration %q", raw)
	}
	return d, nil
}
