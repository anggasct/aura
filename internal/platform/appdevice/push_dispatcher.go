package appdevice

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"

	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	maxPushDeliveryAttempts = 3
	pushPollInterval        = 5 * time.Second
	pushScrubInterval       = 5 * time.Minute
)

var pushRetryBackoffs = [...]time.Duration{
	15 * time.Second,
	60 * time.Second,
}

type PushDispatcherOptions struct {
	DB         *sql.DB
	Store      *Store
	Sender     PushSender
	QuietHours QuietHoursPolicy
	Fallback   FallbackNotifier
	Clock      func() time.Time
	Logger     *slog.Logger
}

type PushDispatcher struct {
	db         *sql.DB
	store      *Store
	sender     PushSender
	quietHours QuietHoursPolicy
	fallback   FallbackNotifier
	clock      func() time.Time
	logger     *slog.Logger
	wakeCh     chan struct{}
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
		db:         opts.DB,
		store:      opts.Store,
		sender:     opts.Sender,
		quietHours: opts.QuietHours,
		fallback:   opts.Fallback,
		clock:      clock,
		logger:     logger,
		wakeCh:     make(chan struct{}, 1),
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

func (d *PushDispatcher) EnqueueForOwner(ctx context.Context, ownerID, eventType, refID, priority, collapseKey string) error {
	return d.enqueueForOwner(ctx, ownerID, eventType, refID, priority, collapseKey, true)
}

func (d *PushDispatcher) EnqueueForOwnerDirect(ctx context.Context, ownerID, eventType, refID, priority, collapseKey string) error {
	return d.enqueueForOwner(ctx, ownerID, eventType, refID, priority, collapseKey, false)
}

func (d *PushDispatcher) enqueueForOwner(ctx context.Context, ownerID, eventType, refID, priority, collapseKey string, allowFallback bool) error {
	if d == nil || d.db == nil || d.store == nil {
		return invalidArg("push dispatcher requires a database and store")
	}
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(refID) == "" {
		return invalidArg("owner_id and ref_id are required")
	}
	if priority == "" {
		priority = PushPriorityNormal
	}
	now := d.clock().UTC()
	nowStr := formatUTCNano(now)

	devices, err := d.store.ListDevices(ctx, ownerID)
	if err != nil {
		return err
	}
	var targets []Device
	for i := range devices {
		dev := devices[i]
		if dev.Active() && now.Before(dev.IdleExpiresAt) && dev.HasCapability(CapabilityNotifications) && dev.PushProvider != "" && dev.PushTarget != "" {
			targets = append(targets, dev)
		}
	}
	if len(targets) == 0 {
		if allowFallback && d.fallback != nil {
			return d.fallback.NotifyOwnerFallback(ctx, eventType, refID, priority)
		}
		return nil
	}

	state := PushStatePending
	notBefore := ""
	if priority != PushPriorityUrgent && d.quietHours != nil {
		if quiet, resumeAt := d.quietHours.InQuietHours(now); quiet {
			state = PushStateHeld
			if !resumeAt.IsZero() && resumeAt.After(now) {
				notBefore = formatUTCNano(resumeAt)
			} else {
				notBefore = formatUTCNano(now.Add(time.Minute))
			}
		}
	}

	err = dbsqlite.RunInTx(ctx, d.db, func(txCtx context.Context) error {
		conn := dbsqlite.Conn(txCtx, d.db)
		for i := range targets {
			dev := targets[i]
			if collapseKey != "" {
				if _, execErr := conn.ExecContext(txCtx, `
					UPDATE app_push_delivery
					SET state = 'superseded', updated_at = ?
					WHERE device_id = ? AND collapse_key = ? AND state IN ('pending', 'held')`,
					nowStr, dev.ID, collapseKey); execErr != nil {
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
					state, attempts, not_before, last_error_code, created_at, updated_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, '', ?, ?)`,
				"push_"+tok, dev.ID, eventType, refID, priority, collapseKey,
				state, notBefore, nowStr, nowStr,
			); execErr != nil {
				return fmt.Errorf("enqueue push delivery: %w", execErr)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if state == PushStatePending {
		d.wake()
	}
	return nil
}

func (d *PushDispatcher) SupersedeByRef(ctx context.Context, eventType, refID string) error {
	if d == nil || d.db == nil {
		return invalidArg("push dispatcher requires a database")
	}
	nowStr := formatUTCNano(d.clock())
	_, err := dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
		UPDATE app_push_delivery
		SET state = 'superseded', updated_at = ?
		WHERE event_type = ? AND ref_id = ? AND state IN ('pending', 'held')`,
		nowStr, eventType, refID)
	if err != nil {
		return fmt.Errorf("supersede push deliveries: %w", err)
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
		SET state = 'pending', updated_at = ?
		WHERE state = 'held' AND not_before <> '' AND not_before <= ?`,
		nowStr, nowStr); err != nil {
		return fmt.Errorf("release held push deliveries: %w", err)
	}
	inQuiet := false
	if d.quietHours != nil {
		inQuiet, _ = d.quietHours.InQuietHours(now)
	}
	if !inQuiet {
		if _, err := dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
			UPDATE app_push_delivery
			SET state = 'pending', updated_at = ?
			WHERE state = 'held' AND not_before = ''`,
			nowStr); err != nil {
			return fmt.Errorf("release undated held push deliveries: %w", err)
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
	return nil
}

func (d *PushDispatcher) listDuePushDeliveries(ctx context.Context, nowStr string) ([]PushDelivery, error) {
	rows, err := dbsqlite.Conn(ctx, d.db).QueryContext(ctx, `
		SELECT id, device_id, event_type, ref_id, priority, collapse_key, attempts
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
		if scanErr := rows.Scan(&item.ID, &item.DeviceID, &item.EventType, &item.RefID, &item.Priority, &item.CollapseKey, &item.Attempts); scanErr != nil {
			return nil, fmt.Errorf("scan push delivery: %w", scanErr)
		}
		due = append(due, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return due, nil
}

func (d *PushDispatcher) dispatchOne(ctx context.Context, item *PushDelivery) {
	now := d.clock().UTC()
	nowStr := formatUTCNano(now)
	dev, found, err := d.store.GetDevice(ctx, item.DeviceID)
	if err != nil || !found || !dev.Active() || dev.PushProvider == "" || dev.PushTarget == "" {
		_, _ = dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
			UPDATE app_push_delivery SET state = 'superseded', updated_at = ? WHERE id = ? AND state = 'pending'`,
			nowStr, item.ID)
		return
	}
	if d.sender == nil {
		d.markFailedAndMaybeFallback(ctx, item, "push_not_configured", nowStr)
		return
	}
	payload := &PushWakeupPayload{
		V:           ProtocolVersion,
		EventType:   item.EventType,
		RefID:       item.RefID,
		Priority:    item.Priority,
		CollapseKey: item.CollapseKey,
		SentAt:      now.Format(time.RFC3339),
	}
	sendErr := d.sender.Send(ctx, dev, payload)
	if sendErr == nil {
		_, _ = dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
			UPDATE app_push_delivery
			SET state = 'delivered', attempts = attempts + 1, last_error_code = '', updated_at = ?
			WHERE id = ? AND state = 'pending'`,
			nowStr, item.ID)
		return
	}

	kind, code := ClassifyPushError(sendErr)
	nextAttempts := item.Attempts + 1
	switch kind {
	case PushErrorUnregistered:
		_ = d.store.ClearDevicePush(ctx, dev.ID)
		d.markFailedAndMaybeFallback(ctx, item, code, nowStr)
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
		d.markFailedAndMaybeFallback(ctx, item, code, nowStr)
	default:
		d.markFailedAndMaybeFallback(ctx, item, code, nowStr)
	}
}

func (d *PushDispatcher) markFailedAndMaybeFallback(ctx context.Context, item *PushDelivery, errCode, nowStr string) {
	res, err := dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
		UPDATE app_push_delivery
		SET state = 'failed', attempts = attempts + 1, last_error_code = ?, updated_at = ?
		WHERE id = ? AND state = 'pending'`,
		errCode, nowStr, item.ID)
	if err != nil {
		return
	}
	affected, err := res.RowsAffected()
	if err != nil || affected == 0 {
		return
	}
	if d.fallback == nil {
		return
	}
	var otherActiveOrSent bool
	err = dbsqlite.Conn(ctx, d.db).QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM app_push_delivery
			WHERE event_type = ? AND ref_id = ?
			  AND state IN ('pending', 'held', 'delivered', 'fallback_sent')
		)`, item.EventType, item.RefID).Scan(&otherActiveOrSent)
	if err != nil || otherActiveOrSent {
		return
	}
	if fbErr := d.fallback.NotifyOwnerFallback(ctx, item.EventType, item.RefID, item.Priority); fbErr == nil {
		_, _ = dbsqlite.Conn(ctx, d.db).ExecContext(ctx, `
			UPDATE app_push_delivery
			SET state = 'fallback_sent', updated_at = ?
			WHERE id = ? AND state = 'failed'`, nowStr, item.ID)
	}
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
