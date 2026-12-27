package appdevice

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/relayproto"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	maxPushDeliveryAttempts = 3
	pushPollInterval        = 5 * time.Second
	pushScrubInterval       = 5 * time.Minute

	defaultFallbackDelay = 2 * time.Minute
	incomingCallFallback = 20 * time.Second
	resolvedPushTTL      = time.Hour
	testPushTTL          = 5 * time.Minute
	defaultPushTTL       = 24 * time.Hour
	incomingCallPushTTL  = 60 * time.Second
	testPushTitle        = "It works"
	testPushText         = "This is how Aura will reach you."
)

var pushRetryBackoffs = [...]time.Duration{
	15 * time.Second,
	60 * time.Second,
}

type InboxUpdateInput struct {
	OwnerID   string
	DedupeKey string
	Kind      string
	Producer  string
	Title     string
	Text      string
	Ref       string
	SessionID string
	Outside   bool
	Private   bool
	CreatedAt time.Time
}

type InboxUpdateSink interface {
	RecordInboxUpdate(ctx context.Context, in *InboxUpdateInput) error
}

type NotifyRequest struct {
	OwnerID          string
	EventType        string
	RefID            string
	Title            string
	Text             string
	FullTitle        string
	FullText         string
	UpdateKind       string
	Producer         string
	SessionID        string
	Outside          bool
	Private          bool
	DedupeKey        string
	SkipInboxUpdate  bool
	Priority         string
	CollapseKey      string
	TTL              time.Duration
	ExpiresAt        time.Time
	BypassQuietHours bool
	ExcludeDeviceID  string
	OnlyDeviceID     string
}

type PushDispatcherOptions struct {
	DB            *sql.DB
	Store         *Store
	Sender        PushSender
	QuietHours    QuietHoursPolicy
	Fallback      FallbackNotifier
	FallbackGuard FallbackGuard
	Foreground    ForegroundTracker
	Observer      PushEventObserver
	InboxSink     InboxUpdateSink
	Clock         func() time.Time
	Logger        *slog.Logger
}

type PushDispatcher struct {
	db            *sql.DB
	store         *Store
	sender        PushSender
	quietHours    QuietHoursPolicy
	fallback      FallbackNotifier
	fallbackGuard FallbackGuard
	foreground    ForegroundTracker
	observer      PushEventObserver
	inboxSink     InboxUpdateSink
	clock         func() time.Time
	logger        *slog.Logger
	wakeCh        chan struct{}
}

func NewPushDispatcher(opts *PushDispatcherOptions) *PushDispatcher {
	if opts == nil {
		return &PushDispatcher{
			clock:  func() time.Time { return time.Now().UTC() },
			logger: slog.New(slog.DiscardHandler),
			wakeCh: make(chan struct{}, 1),
		}
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &PushDispatcher{
		db:            opts.DB,
		store:         opts.Store,
		sender:        opts.Sender,
		quietHours:    opts.QuietHours,
		fallback:      opts.Fallback,
		fallbackGuard: opts.FallbackGuard,
		foreground:    opts.Foreground,
		observer:      opts.Observer,
		inboxSink:     opts.InboxSink,
		clock:         clock,
		logger:        logger,
		wakeCh:        make(chan struct{}, 1),
	}
}

func (d *PushDispatcher) wake() {
	if d == nil {
		return
	}
	select {
	case d.wakeCh <- struct{}{}:
	default:
	}
}

func (d *PushDispatcher) NotifyQuietHoursChanged() {
	d.wake()
}

func isFallbackEligibleEvent(eventType string) bool {
	switch eventType {
	case PushEventApproval, PushEventClarification, PushEventIncomingCall:
		return true
	default:
		return false
	}
}

func isNeedsMeTierEvent(eventType, priority string, bypassQuietHours bool) bool {
	if bypassQuietHours || priority == PushPriorityUrgent || priority == PushPriorityTimeSensitive {
		return true
	}
	switch eventType {
	case PushEventApproval, PushEventClarification, PushEventIncomingCall, PushEventResolved, PushEventTest, PushEventReminder:
		return true
	default:
		return false
	}
}

func fallbackDelayForEvent(eventType string) time.Duration {
	if eventType == PushEventIncomingCall {
		return incomingCallFallback
	}
	return defaultFallbackDelay
}

func (d *PushDispatcher) EnqueueForOwner(ctx context.Context, ownerID, eventType, refID, priority, collapseKey string) error {
	return d.Notify(ctx, &NotifyRequest{
		OwnerID:          ownerID,
		EventType:        eventType,
		RefID:            refID,
		Priority:         priority,
		CollapseKey:      collapseKey,
		BypassQuietHours: priority == PushPriorityUrgent,
	})
}

func (d *PushDispatcher) EnqueueForOwnerDirect(ctx context.Context, ownerID, eventType, refID, priority, collapseKey string) error {
	return d.Notify(ctx, &NotifyRequest{
		OwnerID:          ownerID,
		EventType:        eventType,
		RefID:            refID,
		Priority:         priority,
		CollapseKey:      collapseKey,
		BypassQuietHours: priority == PushPriorityUrgent,
	})
}

func isInboxUpdateEligible(req *NotifyRequest) bool {
	if req == nil || req.SkipInboxUpdate {
		return false
	}
	switch req.EventType {
	case PushEventApproval, PushEventClarification, PushEventIncomingCall, PushEventTest, PushEventResolved:
		return false
	}
	return !strings.HasSuffix(strings.TrimSpace(req.CollapseKey), ":paused_limit")
}

func inferInboxUpdateKind(req *NotifyRequest) string {
	if req == nil {
		return "notice"
	}
	if kind := strings.TrimSpace(req.UpdateKind); kind != "" {
		return kind
	}
	switch req.EventType {
	case PushEventJobFailed:
		return "failed_work"
	case PushEventReminder:
		return "reminder"
	case PushEventTurnCompleted:
		if strings.HasSuffix(strings.TrimSpace(req.CollapseKey), ":changes_ready") {
			return "changes_ready"
		}
		return "long_job"
	default:
		return "notice"
	}
}

func firstNonEmptyLine(raw string) string {
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func safePrivatePushTitle(eventType, updateKind string) string {
	switch eventType {
	case PushEventTurnCompleted:
		if updateKind == "changes_ready" {
			return "Changes are ready"
		}
		return "Aura is done"
	case PushEventJobFailed:
		return "Something didn't work"
	case PushEventReminder:
		return "Reminder"
	default:
		return "Message from Aura"
	}
}

func (d *PushDispatcher) Notify(ctx context.Context, req *NotifyRequest) error {
	if d == nil || d.db == nil || d.store == nil {
		return invalidArg("push dispatcher requires a database and store")
	}
	if req == nil || strings.TrimSpace(req.OwnerID) == "" || strings.TrimSpace(req.RefID) == "" || strings.TrimSpace(req.EventType) == "" {
		return invalidArg("owner_id, event_type, and ref_id are required")
	}
	priority := strings.TrimSpace(req.Priority)
	if priority == "" {
		priority = PushPriorityNormal
	}
	now := d.clock().UTC()
	nowStr := formatUTCNano(now)

	if d.inboxSink != nil && isInboxUpdateEligible(req) {
		updateTitle := cmp.Or(strings.TrimSpace(req.FullTitle), strings.TrimSpace(req.Title))
		if updateTitle == "" {
			updateTitle = safePrivatePushTitle(req.EventType, req.UpdateKind)
		}
		updateText := req.FullText
		if updateText == "" && !req.Private {
			updateText = req.Text
		}
		dedupeKey := cmp.Or(strings.TrimSpace(req.DedupeKey), req.EventType+":"+strings.TrimSpace(req.RefID))
		if sinkErr := d.inboxSink.RecordInboxUpdate(ctx, &InboxUpdateInput{
			OwnerID:   strings.TrimSpace(req.OwnerID),
			DedupeKey: dedupeKey,
			Kind:      inferInboxUpdateKind(req),
			Producer:  strings.TrimSpace(req.Producer),
			Title:     updateTitle,
			Text:      updateText,
			Ref:       strings.TrimSpace(req.RefID),
			SessionID: strings.TrimSpace(req.SessionID),
			Outside:   req.Outside,
			Private:   req.Private,
			CreatedAt: now,
		}); sinkErr != nil {
			return sinkErr
		}
	}

	pushTitle := strings.TrimSpace(req.Title)
	pushText := strings.TrimSpace(req.Text)
	if req.Private {
		if pushTitle == "" {
			pushTitle = safePrivatePushTitle(req.EventType, req.UpdateKind)
		}
		pushText = ""
	} else {
		if pushTitle == "" {
			pushTitle = strings.TrimSpace(req.FullTitle)
		}
		if pushText == "" {
			pushText = firstNonEmptyLine(req.FullText)
		}
	}

	expiresAt := req.ExpiresAt.UTC()
	if expiresAt.IsZero() && req.TTL > 0 {
		expiresAt = now.Add(req.TTL)
	}
	if !expiresAt.IsZero() && !expiresAt.After(now) {
		return nil
	}
	expiresStr := ""
	if !expiresAt.IsZero() {
		expiresStr = formatUTCNano(expiresAt)
	}

	devices, err := d.store.ListDevices(ctx, req.OwnerID)
	if err != nil {
		return err
	}
	var allPushDevices []Device
	var targets []Device
	excludeID := strings.ToLower(strings.TrimSpace(req.ExcludeDeviceID))
	onlyID := strings.ToLower(strings.TrimSpace(req.OnlyDeviceID))
	for i := range devices {
		dev := devices[i]
		if !dev.Active() || !now.Before(dev.IdleExpiresAt) || !dev.HasCapability(CapabilityNotifications) || dev.PushProvider == "" || dev.PushTarget == "" {
			continue
		}
		if excludeID != "" && dev.ID == excludeID {
			continue
		}
		allPushDevices = append(allPushDevices, dev)
		if onlyID != "" && dev.ID != onlyID {
			continue
		}
		if d.foreground != nil && d.foreground.IsDeviceForeground(dev.ID) {
			continue
		}
		if dev.NotificationTier != NotificationTierAllFinished && !isNeedsMeTierEvent(req.EventType, priority, req.BypassQuietHours) {
			continue
		}
		targets = append(targets, dev)
	}

	if len(allPushDevices) == 0 {
		if isFallbackEligibleEvent(req.EventType) && d.fallback != nil {
			if d.fallbackGuard != nil && !d.fallbackGuard.ShouldSendFallback(ctx, req.EventType, req.RefID) {
				return nil
			}
			return d.fallback.NotifyOwnerFallback(ctx, &FallbackMessage{
				EventType: req.EventType,
				RefID:     req.RefID,
				Priority:  priority,
				Title:     pushTitle,
				Text:      pushText,
			})
		}
		return nil
	}

	if len(targets) == 0 {
		return nil
	}

	state := PushStatePending
	notBefore := ""
	bypassQuiet := req.BypassQuietHours || priority == PushPriorityUrgent || req.EventType == PushEventResolved || req.EventType == PushEventTest
	if !bypassQuiet && d.quietHours != nil {
		if quiet, resumeAt := d.quietHours.InQuietHours(now); quiet {
			state = PushStateHeld
			if !resumeAt.IsZero() && resumeAt.After(now) {
				notBefore = formatUTCNano(resumeAt)
			} else {
				notBefore = formatUTCNano(now.Add(time.Minute))
			}
		}
	}

	inserted := false
	err = dbsqlite.RunInTx(ctx, d.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, d.db)
		if onlyID != "" {
			var alreadyShown bool
			if qErr := conn.QueryRowContext(txCtx, `
				SELECT EXISTS (
					SELECT 1 FROM app_push_delivery
					WHERE event_type = ? AND ref_id = ? AND state = 'shown'
				)`, req.EventType, req.RefID).Scan(&alreadyShown); qErr != nil {
				return fmt.Errorf("check shown delivery before enqueue: %w", qErr)
			}
			if alreadyShown {
				return nil
			}
		}
		for i := range targets {
			dev := targets[i]
			if onlyID != "" {
				var existsForDevice bool
				if qErr := conn.QueryRowContext(txCtx, `
					SELECT EXISTS (
						SELECT 1 FROM app_push_delivery
						WHERE device_id = ? AND event_type = ? AND ref_id = ?
						  AND state IN ('pending', 'held', 'sent', 'shown')
					)`, dev.ID, req.EventType, req.RefID).Scan(&existsForDevice); qErr != nil {
					return fmt.Errorf("check existing device delivery: %w", qErr)
				}
				if existsForDevice {
					continue
				}
			}
			if req.CollapseKey != "" {
				if _, execErr := conn.ExecContext(txCtx, `
					UPDATE app_push_delivery
					SET state = 'superseded', title = '', text = '', fallback_after = '', updated_at = ?
					WHERE device_id = ? AND collapse_key = ? AND state IN ('pending', 'held')`,
					nowStr, dev.ID, req.CollapseKey); execErr != nil {
					return fmt.Errorf("collapse pending pushes: %w", execErr)
				}
			}
			tok, tokErr := randomBase32Lower(20)
			if tokErr != nil {
				return tokErr
			}
			if _, execErr := conn.ExecContext(txCtx, `
				INSERT INTO app_push_delivery (
					id, device_id, event_type, ref_id, priority, collapse_key,
					state, attempts, not_before, last_error_code,
					title, text, expires_at, sent_at, acked_at, fallback_after,
					created_at, updated_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, '', ?, ?, ?, '', '', '', ?, ?)`,
				"push_"+tok, dev.ID, req.EventType, req.RefID, priority, req.CollapseKey,
				state, notBefore, pushTitle, pushText, expiresStr, nowStr, nowStr,
			); execErr != nil {
				return fmt.Errorf("enqueue push delivery: %w", execErr)
			}
			inserted = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if inserted && state == PushStatePending {
		d.wake()
	}
	return nil
}

func (d *PushDispatcher) EnqueueTestPush(ctx context.Context, ownerID, deviceID string) (string, error) {
	if d == nil || d.db == nil || d.store == nil {
		return "", invalidArg("push dispatcher requires a database and store")
	}
	dev, found, err := d.store.GetDevice(ctx, deviceID)
	if err != nil {
		return "", err
	}
	if !found || !dev.Active() || (ownerID != "" && dev.OwnerID != ownerID) {
		return "", fault.New(ErrorCodeNotFound, "active device not found")
	}
	if dev.PushProvider == "" || dev.PushTarget == "" {
		return "", fault.New(ErrorCodePushNotAvailable, "device has no active push registration")
	}
	now := d.clock().UTC()
	nowStr := formatUTCNano(now)
	expStr := formatUTCNano(now.Add(testPushTTL))
	tok, err := randomBase32Lower(20)
	if err != nil {
		return "", err
	}
	deliveryID := "push_" + tok
	refID := "test:" + tok
	if _, err := dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
		INSERT INTO app_push_delivery (
			id, device_id, event_type, ref_id, priority, collapse_key,
			state, attempts, not_before, last_error_code,
			title, text, expires_at, sent_at, acked_at, fallback_after,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, '', 'pending', 0, '', '', ?, ?, ?, '', '', '', ?, ?)`,
		deliveryID, dev.ID, PushEventTest, refID, PushPriorityUrgent,
		testPushTitle, testPushText, expStr, nowStr, nowStr,
	); err != nil {
		return "", fmt.Errorf("enqueue test push: %w", err)
	}
	d.wake()
	return deliveryID, nil
}

func (d *PushDispatcher) AckDelivery(ctx context.Context, deviceID, deliveryID string, shown bool) (*PushAckResult, error) {
	if d == nil || d.db == nil || d.store == nil {
		return nil, invalidArg("push dispatcher requires a database and store")
	}
	deviceID = strings.ToLower(strings.TrimSpace(deviceID))
	deliveryID = strings.TrimSpace(deliveryID)
	if deviceID == "" || deliveryID == "" {
		return nil, invalidArg("device_id and delivery_id are required")
	}
	now := d.clock().UTC()
	nowStr := formatUTCNano(now)

	var (
		rowState      string
		rowDevID      string
		eventType     string
		refID         string
		savedPriority string
		savedTitle    string
		savedText     string
		createdRaw    string
		sentRaw       string
		ownerID       string
		transitioned  bool
	)
	err := dbsqlite.RunInTx(ctx, d.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, d.db)
		qErr := conn.QueryRowContext(txCtx, `
			SELECT dl.state, dl.device_id, dl.event_type, dl.ref_id, dl.priority, dl.title, dl.text, dl.created_at, dl.sent_at, d.owner_id
			FROM app_push_delivery dl
			JOIN app_device d ON d.id = dl.device_id
			WHERE dl.id = ?`, deliveryID).Scan(
			&rowState, &rowDevID, &eventType, &refID, &savedPriority, &savedTitle, &savedText, &createdRaw, &sentRaw, &ownerID,
		)
		if errors.Is(qErr, sql.ErrNoRows) {
			return fault.New(ErrorCodeDeliveryNotFound, "push delivery not found")
		}
		if qErr != nil {
			return fmt.Errorf("lookup push delivery for ack: %w", qErr)
		}
		if rowDevID != deviceID {
			return fault.New(ErrorCodeDeviceUnauthorized, "push delivery belongs to another device")
		}
		switch rowState {
		case PushStateShown, PushStateFallbackSent, PushStateSuperseded, PushStateFailed:
			return nil
		case PushStateNotShown:
			if !shown {
				return nil
			}
		}
		targetState := PushStateNotShown
		if shown {
			targetState = PushStateShown
		}
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE app_push_delivery
			SET state = ?,
			    acked_at = CASE WHEN acked_at = '' THEN ? ELSE acked_at END,
			    fallback_after = '',
			    title = '',
			    text = '',
			    updated_at = ?
			WHERE id = ?`, targetState, nowStr, nowStr, deliveryID); execErr != nil {
			return fmt.Errorf("ack push delivery: %w", execErr)
		}
		transitioned = true
		if shown {
			if _, execErr := conn.ExecContext(txCtx, `
				UPDATE app_push_delivery
				SET fallback_after = '',
				    title = CASE WHEN state = 'sent' THEN '' ELSE title END,
				    text = CASE WHEN state = 'sent' THEN '' ELSE text END,
				    updated_at = ?
				WHERE event_type = ? AND ref_id = ? AND id <> ?
				  AND (fallback_after <> '' OR (state = 'sent' AND (title <> '' OR text <> '')))`,
				nowStr, eventType, refID, deliveryID); execErr != nil {
				return fmt.Errorf("cancel sibling push fallbacks after shown ack: %w", execErr)
			}
		}
		if eventType == PushEventTest {
			checkRes := PushCheckResultNotShown
			if shown {
				checkRes = PushCheckResultArrived
			}
			if _, execErr := conn.ExecContext(txCtx, `
				UPDATE app_device_push
				SET checked_at = ?, check_result = ?
				WHERE device_id = ?`, nowStr, checkRes, deviceID); execErr != nil {
				return fmt.Errorf("update device push test result: %w", execErr)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if transitioned && !shown && isFallbackEligibleEvent(eventType) && d.fallback != nil {
		var otherActiveOrHandled bool
		qErr := dbsqlite.Conn(ctx, d.db).QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM app_push_delivery
				WHERE event_type = ? AND ref_id = ?
				  AND state IN ('pending', 'held', 'sent', 'shown', 'superseded', 'fallback_sent')
			)`, eventType, refID).Scan(&otherActiveOrHandled)
		if qErr == nil && !otherActiveOrHandled {
			allowed := d.fallbackGuard == nil || d.fallbackGuard.ShouldSendFallback(ctx, eventType, refID)
			if allowed && !d.hasAnyForegroundPushDevice(ctx, ownerID) {
				if fbErr := d.fallback.NotifyOwnerFallback(ctx, &FallbackMessage{
					EventType: eventType,
					RefID:     refID,
					Priority:  savedPriority,
					Title:     savedTitle,
					Text:      savedText,
				}); fbErr == nil {
					_, _ = dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
						UPDATE app_push_delivery
						SET state = 'fallback_sent', updated_at = ?
						WHERE id = ? AND state = 'not_shown'`, nowStr, deliveryID)
				}
			}
		}
	}

	baseTime, parseErr := time.Parse(time.RFC3339Nano, createdRaw)
	if sentRaw != "" {
		if sentTime, sErr := time.Parse(time.RFC3339Nano, sentRaw); sErr == nil && (parseErr != nil || sentTime.After(baseTime)) {
			baseTime = sentTime
			parseErr = nil
		}
	}
	var afterMS int64
	if parseErr == nil {
		afterMS = max(int64(0), now.Sub(baseTime).Milliseconds())
	}

	if eventType == PushEventTest && d.observer != nil {
		resLabel := PushCheckResultNotShown
		if shown {
			resLabel = PushCheckResultArrived
		}
		d.observer.OnPushTestResult(ownerID, deviceID, deliveryID, resLabel, afterMS)
	}
	return &PushAckResult{
		DeliveryID: deliveryID,
		DeviceID:   deviceID,
		OwnerID:    ownerID,
		EventType:  eventType,
		Shown:      shown,
		AfterMS:    afterMS,
	}, nil
}

func (d *PushDispatcher) SupersedeByRef(ctx context.Context, eventType, refID string) error {
	return d.ResolveByRef(ctx, "", eventType, refID)
}

func (d *PushDispatcher) ResolveByRef(ctx context.Context, _, eventType, refID string) error {
	if d == nil || d.db == nil {
		return invalidArg("push dispatcher requires a database")
	}
	now := d.clock().UTC()
	nowStr := formatUTCNano(now)
	expStr := formatUTCNano(now.Add(resolvedPushTTL))
	enqueuedResolved := false

	err := dbsqlite.RunInTx(ctx, d.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, d.db)
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE app_push_delivery
			SET state = 'superseded', title = '', text = '', fallback_after = '', updated_at = ?
			WHERE event_type = ? AND ref_id = ? AND state IN ('pending', 'held')`,
			nowStr, eventType, refID); execErr != nil {
			return fmt.Errorf("supersede pending push deliveries: %w", execErr)
		}
		if _, execErr := conn.ExecContext(txCtx, `
			UPDATE app_push_delivery
			SET fallback_after = '', title = '', text = '', updated_at = ?
			WHERE event_type = ? AND ref_id = ? AND state = 'sent' AND (fallback_after <> '' OR title <> '' OR text <> '')`,
			nowStr, eventType, refID); execErr != nil {
			return fmt.Errorf("clear sent push fallbacks on resolve: %w", execErr)
		}

		deviceIDs, qErr := func() ([]string, error) {
			rows, queryErr := conn.QueryContext(txCtx, `
				SELECT DISTINCT dl.device_id
				FROM app_push_delivery dl
				JOIN app_device d ON d.id = dl.device_id
				JOIN app_device_push p ON p.device_id = dl.device_id
				WHERE dl.event_type = ? AND dl.ref_id = ?
				  AND dl.state IN ('sent', 'shown')
				  AND d.revoked_at = ''
				  AND p.p256dh <> ''
				  AND NOT EXISTS (
					  SELECT 1 FROM app_push_delivery r
					  WHERE r.device_id = dl.device_id
					    AND r.event_type = 'resolved'
					    AND r.ref_id = dl.ref_id
				  )`, eventType, refID)
			if queryErr != nil {
				return nil, fmt.Errorf("query devices for resolved push: %w", queryErr)
			}
			defer func() { _ = rows.Close() }()
			var ids []string
			for rows.Next() {
				var devID string
				if scanErr := rows.Scan(&devID); scanErr != nil {
					return nil, fmt.Errorf("scan device for resolved push: %w", scanErr)
				}
				ids = append(ids, devID)
			}
			if rowsErr := rows.Err(); rowsErr != nil {
				return nil, fmt.Errorf("iterate devices for resolved push: %w", rowsErr)
			}
			return ids, nil
		}()
		if qErr != nil {
			return qErr
		}

		for _, devID := range deviceIDs {
			tok, tokErr := randomBase32Lower(20)
			if tokErr != nil {
				return tokErr
			}
			if _, execErr := conn.ExecContext(txCtx, `
				INSERT INTO app_push_delivery (
					id, device_id, event_type, ref_id, priority, collapse_key,
					state, attempts, not_before, last_error_code,
					title, text, expires_at, sent_at, acked_at, fallback_after,
					created_at, updated_at
				) VALUES (?, ?, ?, ?, ?, '', 'pending', 0, '', '', '', '', ?, '', '', '', ?, ?)`,
				"push_"+tok, devID, PushEventResolved, refID, PushPriorityNormal,
				expStr, nowStr, nowStr,
			); execErr != nil {
				return fmt.Errorf("enqueue resolved dismissal push: %w", execErr)
			}
			enqueuedResolved = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if enqueuedResolved {
		d.wake()
	}
	return nil
}

func (d *PushDispatcher) ProcessOnce(ctx context.Context) error {
	if d == nil || d.db == nil || d.store == nil {
		return invalidArg("push dispatcher requires a database and store")
	}
	now := d.clock().UTC()
	nowStr := formatUTCNano(now)

	if _, err := dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
		UPDATE app_push_delivery
		SET state = 'failed', last_error_code = 'expired', title = '', text = '', fallback_after = '', updated_at = ?
		WHERE state IN ('pending', 'held') AND expires_at <> '' AND expires_at <= ?`,
		nowStr, nowStr); err != nil {
		return fmt.Errorf("expire stale push deliveries: %w", err)
	}

	inQuiet := false
	var resumeAt time.Time
	if d.quietHours != nil {
		inQuiet, resumeAt = d.quietHours.InQuietHours(now)
	}
	if !inQuiet {
		if _, err := dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
			UPDATE app_push_delivery
			SET state = 'pending', not_before = '', updated_at = ?
			WHERE state = 'held'`,
			nowStr); err != nil {
			return fmt.Errorf("release held push deliveries: %w", err)
		}
	} else if !resumeAt.IsZero() && resumeAt.After(now) {
		resumeStr := formatUTCNano(resumeAt)
		if _, err := dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
			UPDATE app_push_delivery
			SET not_before = ?, updated_at = ?
			WHERE state = 'held' AND not_before <> ?`,
			resumeStr, nowStr, resumeStr); err != nil {
			return fmt.Errorf("update held push resume time: %w", err)
		}
	}

	due, err := d.listDuePushDeliveries(ctx, nowStr)
	if err != nil {
		return err
	}
	for i := range due {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		d.dispatchOne(ctx, &due[i])
	}

	if err := d.sweepDueFallbacks(ctx, nowStr); err != nil {
		return err
	}
	return nil
}

func (d *PushDispatcher) listDuePushDeliveries(ctx context.Context, nowStr string) ([]PushDelivery, error) {
	rows, err := dbsqlite.Conn(ctx, d.db).QueryContext(ctx, `
		SELECT id, device_id, event_type, ref_id, priority, collapse_key, attempts, title, text, expires_at
		FROM app_push_delivery
		WHERE state = 'pending' AND (not_before = '' OR not_before <= ?)
		ORDER BY created_at ASC
		LIMIT 50`, nowStr)
	if err != nil {
		return nil, fmt.Errorf("list due push deliveries: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var due []PushDelivery
	for rows.Next() {
		var item PushDelivery
		var expRaw string
		if scanErr := rows.Scan(
			&item.ID, &item.DeviceID, &item.EventType, &item.RefID,
			&item.Priority, &item.CollapseKey, &item.Attempts,
			&item.Title, &item.Text, &expRaw,
		); scanErr != nil {
			return nil, fmt.Errorf("scan push delivery: %w", scanErr)
		}
		if expRaw != "" {
			if parsed, pErr := time.Parse(time.RFC3339Nano, expRaw); pErr == nil {
				item.ExpiresAt = parsed
			}
		}
		due = append(due, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return due, nil
}

func (d *PushDispatcher) buildPayload(dev *Device, item *PushDelivery, now time.Time) (*PushWakeupPayload, bool, error) {
	ttlSeconds := int(defaultPushTTL / time.Second)
	switch {
	case !item.ExpiresAt.IsZero():
		rem := int(item.ExpiresAt.Sub(now) / time.Second)
		if rem < 1 {
			rem = 1
		}
		if rem > relayproto.PushMaxTTLSeconds {
			rem = relayproto.PushMaxTTLSeconds
		}
		ttlSeconds = rem
	case item.EventType == PushEventIncomingCall:
		ttlSeconds = int(incomingCallPushTTL / time.Second)
	case item.EventType == PushEventTest:
		ttlSeconds = int(testPushTTL / time.Second)
	case item.EventType == PushEventResolved:
		ttlSeconds = int(resolvedPushTTL / time.Second)
	}

	payload := &PushWakeupPayload{
		V:           ProtocolVersion,
		DeliveryID:  item.ID,
		EventType:   item.EventType,
		RefID:       item.RefID,
		Priority:    item.Priority,
		CollapseKey: item.CollapseKey,
		TTLSeconds:  ttlSeconds,
		SentAt:      now.Format(time.RFC3339),
	}

	if dev.PushProvider == PushProviderAPNs {
		return payload, false, nil
	}
	if dev.PushP256DH == "" || len(dev.PushAuthEnc) == 0 {
		return nil, false, &PushSendError{Kind: PushErrorUnregistered, Code: string(ErrorCodePushInvalid), Message: "push registration is missing encryption keys"}
	}
	uaPub, err := base64.RawURLEncoding.DecodeString(dev.PushP256DH)
	if err != nil {
		return nil, false, &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushInvalid), Message: "stored p256dh key is invalid", Err: err}
	}
	authSecret, err := d.store.DecryptPushAuth(dev.ID, dev.PushAuthEnc)
	if err != nil {
		return nil, false, &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushInvalid), Message: "decrypt stored push auth secret failed", Err: err}
	}
	defer clear(authSecret)

	plainJSON, err := relayproto.EncodePushPayload(&relayproto.PushPayload{
		V:          relayproto.PushPayloadVersion,
		DeliveryID: item.ID,
		Event:      item.EventType,
		Ref:        item.RefID,
		Title:      item.Title,
		Text:       item.Text,
		SentAt:     now.Format(time.RFC3339),
	})
	if err != nil {
		return nil, false, &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushInvalid), Message: "encode encrypted push payload failed", Err: err}
	}
	ciphertext, err := relayproto.EncryptWebPush(uaPub, authSecret, plainJSON)
	if err != nil {
		return nil, false, &PushSendError{Kind: PushErrorPermanent, Code: string(ErrorCodePushInvalid), Message: "encrypt web push payload failed", Err: err}
	}
	payload.Ciphertext = ciphertext
	return payload, true, nil
}

func (d *PushDispatcher) dispatchOne(ctx context.Context, item *PushDelivery) {
	now := d.clock().UTC()
	nowStr := formatUTCNano(now)
	dev, found, err := d.store.GetDevice(ctx, item.DeviceID)
	if err != nil || !found || !dev.Active() || dev.PushProvider == "" || dev.PushTarget == "" {
		_, _ = dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
			UPDATE app_push_delivery
			SET state = 'superseded', title = '', text = '', fallback_after = '', updated_at = ?
			WHERE id = ? AND state = 'pending'`,
			nowStr, item.ID)
		return
	}
	if d.sender == nil {
		d.markFailedAndMaybeFallback(ctx, dev.OwnerID, item, "push_not_configured", nowStr)
		return
	}
	payload, encrypted, buildErr := d.buildPayload(dev, item, now)
	if buildErr != nil {
		kind, code := ClassifyPushError(buildErr)
		if kind == PushErrorUnregistered {
			removed, casErr := d.store.ClearDevicePushIfMatches(ctx, dev.ID, dev.PushRegisteredAt, dev.PushTarget)
			if casErr == nil && removed && d.observer != nil {
				d.observer.OnPushStateChanged(dev.OwnerID, dev.ID, PushStatusStateUnreachable, "")
			}
		}
		d.markFailedAndMaybeFallback(ctx, dev.OwnerID, item, code, nowStr)
		return
	}
	sendErr := d.sender.Send(ctx, dev, payload)
	if sendErr == nil {
		fallbackAfter := ""
		keepContent := false
		if encrypted && isFallbackEligibleEvent(item.EventType) {
			var siblingHandled bool
			qErr := dbsqlite.Conn(ctx, d.db).QueryRowContext(ctx, `
				SELECT EXISTS (
					SELECT 1 FROM app_push_delivery
					WHERE event_type = ? AND ref_id = ? AND id <> ?
					  AND state IN ('shown', 'fallback_sent', 'superseded')
				)`, item.EventType, item.RefID, item.ID).Scan(&siblingHandled)
			if qErr == nil && !siblingHandled {
				fallbackAfter = formatUTCNano(now.Add(fallbackDelayForEvent(item.EventType)))
				keepContent = true
			}
		}
		if keepContent {
			_, _ = dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
				UPDATE app_push_delivery
				SET state = 'sent', attempts = attempts + 1, last_error_code = '',
				    sent_at = ?, fallback_after = ?, updated_at = ?
				WHERE id = ? AND state = 'pending'`,
				nowStr, fallbackAfter, nowStr, item.ID)
		} else {
			_, _ = dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
				UPDATE app_push_delivery
				SET state = 'sent', attempts = attempts + 1, last_error_code = '',
				    sent_at = ?, fallback_after = '', title = '', text = '', updated_at = ?
				WHERE id = ? AND state = 'pending'`,
				nowStr, nowStr, item.ID)
		}
		return
	}

	kind, code := ClassifyPushError(sendErr)
	nextAttempts := item.Attempts + 1
	switch kind {
	case PushErrorUnregistered:
		removed, casErr := d.store.ClearDevicePushIfMatches(ctx, dev.ID, dev.PushRegisteredAt, dev.PushTarget)
		if casErr == nil && removed && d.observer != nil {
			d.observer.OnPushStateChanged(dev.OwnerID, dev.ID, PushStatusStateUnreachable, "")
		}
		d.markFailedAndMaybeFallback(ctx, dev.OwnerID, item, code, nowStr)
	case PushErrorTransient:
		if nextAttempts < maxPushDeliveryAttempts {
			backoffIdx := nextAttempts - 1
			if backoffIdx >= len(pushRetryBackoffs) {
				backoffIdx = len(pushRetryBackoffs) - 1
			}
			notBefore := formatUTCNano(now.Add(pushRetryBackoffs[backoffIdx]))
			_, _ = dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
				UPDATE app_push_delivery
				SET attempts = ?, not_before = ?, last_error_code = ?, updated_at = ?
				WHERE id = ? AND state = 'pending'`,
				nextAttempts, notBefore, code, nowStr, item.ID)
			return
		}
		d.markFailedAndMaybeFallback(ctx, dev.OwnerID, item, code, nowStr)
	default:
		d.markFailedAndMaybeFallback(ctx, dev.OwnerID, item, code, nowStr)
	}
}

func (d *PushDispatcher) hasAnyForegroundPushDevice(ctx context.Context, ownerID string) bool {
	if d.foreground == nil || d.store == nil || ownerID == "" {
		return false
	}
	devs, err := d.store.ListDevices(ctx, ownerID)
	if err != nil {
		return false
	}
	now := d.clock().UTC()
	for i := range devs {
		dev := &devs[i]
		if dev.Active() && now.Before(dev.IdleExpiresAt) && dev.HasCapability(CapabilityNotifications) && dev.PushProvider != "" && dev.PushTarget != "" && d.foreground.IsDeviceForeground(dev.ID) {
			return true
		}
	}
	return false
}

func (d *PushDispatcher) markFailedAndMaybeFallback(ctx context.Context, ownerID string, item *PushDelivery, errCode, nowStr string) {
	savedTitle := item.Title
	savedText := item.Text
	res, err := dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
		UPDATE app_push_delivery
		SET state = 'failed', attempts = attempts + 1, last_error_code = ?,
		    title = '', text = '', fallback_after = '', updated_at = ?
		WHERE id = ? AND state = 'pending'`,
		errCode, nowStr, item.ID)
	if err != nil {
		return
	}
	affected, err := res.RowsAffected()
	if err != nil || affected == 0 {
		return
	}
	if d.fallback == nil || !isFallbackEligibleEvent(item.EventType) {
		return
	}
	var otherActiveOrHandled bool
	err = dbsqlite.Conn(ctx, d.db).QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM app_push_delivery
			WHERE event_type = ? AND ref_id = ?
			  AND state IN ('pending', 'held', 'sent', 'shown', 'superseded', 'fallback_sent')
		)`, item.EventType, item.RefID).Scan(&otherActiveOrHandled)
	if err != nil || otherActiveOrHandled {
		return
	}
	if d.fallbackGuard != nil && !d.fallbackGuard.ShouldSendFallback(ctx, item.EventType, item.RefID) {
		return
	}
	if d.hasAnyForegroundPushDevice(ctx, ownerID) {
		return
	}
	if fbErr := d.fallback.NotifyOwnerFallback(ctx, &FallbackMessage{
		EventType: item.EventType,
		RefID:     item.RefID,
		Priority:  item.Priority,
		Title:     savedTitle,
		Text:      savedText,
	}); fbErr == nil {
		_, _ = dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
			UPDATE app_push_delivery
			SET state = 'fallback_sent', title = '', text = '', fallback_after = '', updated_at = ?
			WHERE id = ? AND state = 'failed'`, nowStr, item.ID)
	}
}

func (d *PushDispatcher) sweepDueFallbacks(ctx context.Context, nowStr string) error {
	type dueFallback struct {
		id        string
		eventType string
		refID     string
		priority  string
		title     string
		text      string
		ownerID   string
	}
	list, err := func() ([]dueFallback, error) {
		rows, qErr := dbsqlite.Conn(ctx, d.db).QueryContext(ctx, `
			SELECT dl.id, dl.event_type, dl.ref_id, dl.priority, dl.title, dl.text, dev.owner_id
			FROM app_push_delivery dl
			JOIN app_device dev ON dev.id = dl.device_id
			WHERE dl.state = 'sent' AND dl.fallback_after <> '' AND dl.fallback_after <= ?
			ORDER BY dl.fallback_after ASC
			LIMIT 50`, nowStr)
		if qErr != nil {
			return nil, fmt.Errorf("list due push fallbacks: %w", qErr)
		}
		defer func() { _ = rows.Close() }()
		var items []dueFallback
		for rows.Next() {
			var item dueFallback
			if scanErr := rows.Scan(&item.id, &item.eventType, &item.refID, &item.priority, &item.title, &item.text, &item.ownerID); scanErr != nil {
				return nil, fmt.Errorf("scan due push fallback: %w", scanErr)
			}
			items = append(items, item)
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			return nil, rowsErr
		}
		return items, nil
	}()
	if err != nil {
		return err
	}

	seen := map[string]bool{}
	for _, item := range list {
		key := item.eventType + ":" + item.refID
		if seen[key] {
			continue
		}
		seen[key] = true

		clearAll := func() {
			_, _ = dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
				UPDATE app_push_delivery
				SET fallback_after = '',
				    title = CASE WHEN state = 'sent' THEN '' ELSE title END,
				    text = CASE WHEN state = 'sent' THEN '' ELSE text END,
				    updated_at = ?
				WHERE event_type = ? AND ref_id = ?
				  AND (fallback_after <> '' OR (state = 'sent' AND (title <> '' OR text <> '')))`,
				nowStr, item.eventType, item.refID)
		}

		var alreadyHandled bool
		qErr := dbsqlite.Conn(ctx, d.db).QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM app_push_delivery
				WHERE event_type = ? AND ref_id = ?
				  AND state IN ('shown', 'fallback_sent', 'superseded')
			)`, item.eventType, item.refID).Scan(&alreadyHandled)
		if qErr != nil || alreadyHandled {
			clearAll()
			continue
		}
		if d.fallback == nil || !isFallbackEligibleEvent(item.eventType) {
			clearAll()
			continue
		}
		if d.fallbackGuard != nil && !d.fallbackGuard.ShouldSendFallback(ctx, item.eventType, item.refID) {
			clearAll()
			continue
		}
		if d.hasAnyForegroundPushDevice(ctx, item.ownerID) {
			clearAll()
			continue
		}
		if fbErr := d.fallback.NotifyOwnerFallback(ctx, &FallbackMessage{
			EventType: item.eventType,
			RefID:     item.refID,
			Priority:  item.priority,
			Title:     item.title,
			Text:      item.text,
		}); fbErr == nil {
			_, _ = dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
				UPDATE app_push_delivery
				SET state = 'fallback_sent', fallback_after = '', title = '', text = '', updated_at = ?
				WHERE id = ? AND state = 'sent'`, nowStr, item.id)
			clearAll()
		}
	}
	return nil
}

func (d *PushDispatcher) Run(ctx context.Context) error {
	if d == nil {
		return invalidArg("app push dispatcher is not initialized")
	}
	pollTicker := time.NewTicker(pushPollInterval)
	defer pollTicker.Stop()
	scrubTicker := time.NewTicker(pushScrubInterval)
	defer scrubTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-d.wakeCh:
			if err := d.ProcessOnce(ctx); err != nil && ctx.Err() == nil {
				d.logger.WarnContext(ctx, "app push dispatch failed", "error", err)
			}
		case <-pollTicker.C:
			if err := d.ProcessOnce(ctx); err != nil && ctx.Err() == nil {
				d.logger.WarnContext(ctx, "app push poll failed", "error", err)
			}
		case <-scrubTicker.C:
			if d.store != nil {
				if _, err := d.store.ScrubExpired(ctx); err != nil && ctx.Err() == nil {
					d.logger.WarnContext(ctx, "app device expiry scrub failed", "error", err)
				}
			}
		}
	}
}
