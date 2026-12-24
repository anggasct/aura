use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Instant, SystemTime, UNIX_EPOCH};

use tokio::sync::broadcast;

use crate::error::AstralError;
use crate::model::{DriverEvent, PhysicalOverrideEvent, AURA_SYNTHETIC_EVENT_TAG};

#[derive(Debug)]
pub struct PhysicalOverrideGate {
    session_id: String,
    panic_hotkey: String,
    threshold_px: i32,
    tripped: AtomicBool,
    anchor: Mutex<Option<(i32, i32)>>,
    tripped_reason: Mutex<Option<String>>,
    events_tx: broadcast::Sender<DriverEvent>,
}

impl PhysicalOverrideGate {
    #[must_use]
    pub fn new(
        session_id: String,
        panic_hotkey: String,
        threshold_px: i32,
        events_tx: broadcast::Sender<DriverEvent>,
    ) -> Arc<Self> {
        Arc::new(Self {
            session_id,
            panic_hotkey,
            threshold_px: threshold_px.max(1),
            tripped: AtomicBool::new(false),
            anchor: Mutex::new(None),
            tripped_reason: Mutex::new(None),
            events_tx,
        })
    }

    #[must_use]
    pub fn session_id(&self) -> &str {
        &self.session_id
    }

    #[must_use]
    pub fn panic_hotkey(&self) -> &str {
        &self.panic_hotkey
    }

    #[must_use]
    pub fn is_tripped(&self) -> bool {
        self.tripped.load(Ordering::SeqCst)
    }

    pub fn check_active(&self) -> Result<(), AstralError> {
        if !self.is_tripped() {
            return Ok(());
        }
        let reason = self
            .tripped_reason
            .lock()
            .ok()
            .and_then(|guard| guard.clone())
            .unwrap_or_else(|| "physical_override".to_string());
        Err(AstralError::session_aborted(format!(
            "astral session aborted due to {reason}"
        )))
    }

    pub fn record_pointer_event(
        &self,
        x: i32,
        y: i32,
        event_tag: u64,
    ) -> Option<PhysicalOverrideEvent> {
        if event_tag == AURA_SYNTHETIC_EVENT_TAG {
            if let Ok(mut guard) = self.anchor.lock() {
                *guard = Some((x, y));
            }
            return None;
        }
        if self.tripped.load(Ordering::SeqCst) {
            return None;
        }
        let detected_start = Instant::now();
        let prev = {
            let Ok(mut guard) = self.anchor.lock() else {
                return self.trip_with_latency("physical_mouse_movement", detected_start);
            };
            match *guard {
                None => {
                    *guard = Some((x, y));
                    return None;
                }
                Some(coords) => coords,
            }
        };
        let dx = i64::from(x) - i64::from(prev.0);
        let dy = i64::from(y) - i64::from(prev.1);
        let threshold = i64::from(self.threshold_px);
        let dist_sq = dx.saturating_mul(dx).saturating_add(dy.saturating_mul(dy));
        let limit_sq = threshold.saturating_mul(threshold);
        if dist_sq > limit_sq {
            return self.trip_with_latency("physical_mouse_movement", detected_start);
        }
        None
    }

    pub fn record_key_event(
        &self,
        is_panic_hotkey: bool,
        event_tag: u64,
    ) -> Option<PhysicalOverrideEvent> {
        if event_tag == AURA_SYNTHETIC_EVENT_TAG {
            return None;
        }
        let detected_start = Instant::now();
        let reason = if is_panic_hotkey {
            "panic_hotkey"
        } else {
            "physical_keyboard"
        };
        self.trip_with_latency(reason, detected_start)
    }

    pub fn trip(&self, reason: &str) -> Option<PhysicalOverrideEvent> {
        self.trip_with_latency(reason, Instant::now())
    }

    fn trip_with_latency(
        &self,
        reason: &str,
        detected_start: Instant,
    ) -> Option<PhysicalOverrideEvent> {
        if self.tripped.swap(true, Ordering::SeqCst) {
            return None;
        }
        if let Ok(mut guard) = self.tripped_reason.lock() {
            *guard = Some(reason.to_string());
        }
        let elapsed_ms = u64::try_from(detected_start.elapsed().as_millis()).unwrap_or(0);
        let timestamp_unix_ms = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| i64::try_from(d.as_millis()).unwrap_or(i64::MAX))
            .unwrap_or(0);
        let ev = PhysicalOverrideEvent {
            session_id: self.session_id.clone(),
            reason: reason.to_string(),
            detected_latency_ms: elapsed_ms,
            timestamp_unix_ms,
        };
        let _ = self
            .events_tx
            .send(DriverEvent::PhysicalOverride(ev.clone()));
        Some(ev)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::error::AstralErrorCode;

    #[test]
    fn synthetic_tagged_events_refresh_anchor_without_tripping_while_physical_displacement_trips_under_5ms(
    ) {
        let (tx, mut rx) = broadcast::channel(16);
        let gate =
            PhysicalOverrideGate::new("sess-1".to_string(), "Ctrl+Alt+Esc".to_string(), 16, tx);

        assert!(gate
            .record_pointer_event(100, 100, AURA_SYNTHETIC_EVENT_TAG)
            .is_none());
        assert!(gate
            .record_pointer_event(400, 400, AURA_SYNTHETIC_EVENT_TAG)
            .is_none());
        assert!(gate
            .record_key_event(true, AURA_SYNTHETIC_EVENT_TAG)
            .is_none());
        assert!(!gate.is_tripped());
        assert!(gate.check_active().is_ok());

        assert!(gate.record_pointer_event(401, 400, 0).is_none());
        assert!(gate.record_pointer_event(410, 400, 0).is_none());
        assert!(!gate.is_tripped());

        let ev = gate.record_pointer_event(430, 400, 0);
        let ev = match ev {
            Some(ev) => ev,
            None => panic!("expected physical pointer movement > 16px to trip override"),
        };
        assert_eq!(ev.session_id, "sess-1");
        assert_eq!(ev.reason, "physical_mouse_movement");
        assert!(ev.detected_latency_ms <= 5);
        assert!(gate.is_tripped());

        let err = match gate.check_active() {
            Ok(()) => panic!("expected session_aborted after trip"),
            Err(err) => err,
        };
        assert_eq!(err.code(), AstralErrorCode::SessionAborted);

        let pushed = match rx.try_recv() {
            Ok(ev) => ev,
            Err(err) => panic!("expected broadcast event: {err}"),
        };
        assert_eq!(pushed, DriverEvent::PhysicalOverride(ev));
    }
}
