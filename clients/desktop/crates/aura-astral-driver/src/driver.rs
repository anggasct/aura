use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};

use tokio::sync::broadcast;
use zeroize::Zeroize;

use crate::differ::FrameDiffer;
use crate::error::{AstralError, AstralErrorCode};
use crate::mask::{encode_bgra_image, prepare_masked_buffer, PrivacyShield};
use crate::model::{
    AccessibilitySnapshot, ActionRequest, CaptureOptions, CapturedFrame, CapturedFrameOutput,
    DriverEvent, OsPermissionStatus, OverlayState, RawBgraFrame, RunningApp,
    SecretInjectionRequest, SessionMode, SessionStartConfig, SnapshotOptions,
    MAX_SNAPSHOT_DEPTH_MAX, MAX_SNAPSHOT_NODES_MAX,
};
use crate::override_gate::PhysicalOverrideGate;

pub type OverrideEventSink = Arc<PhysicalOverrideGate>;

pub trait AstralOsDriver: Send + Sync {
    fn os_status(&self) -> Result<OsPermissionStatus, AstralError>;
    fn list_running_apps(&self) -> Result<Vec<RunningApp>, AstralError>;
    fn start_session(&self, cfg: &SessionStartConfig) -> Result<(), AstralError>;
    fn stop_session(&self, session_id: &str, reason: &str) -> Result<(), AstralError>;
    fn snapshot(
        &self,
        session_id: &str,
        opts: SnapshotOptions,
    ) -> Result<AccessibilitySnapshot, AstralError>;
    fn capture_raw_frame(&self, session_id: &str) -> Result<RawBgraFrame, AstralError>;
    fn perform_action(&self, req: &ActionRequest) -> Result<(), AstralError>;
    fn inject_secret(&self, req: &mut SecretInjectionRequest) -> Result<(), AstralError>;
    fn update_overlay(&self, state: &OverlayState) -> Result<(), AstralError>;
    fn set_override_sink(&self, sink: Option<OverrideEventSink>);
}

struct ActiveSession {
    cfg: SessionStartConfig,
    gate: Arc<PhysicalOverrideGate>,
    differ: FrameDiffer,
    seq: AtomicU64,
    overlay_visible: bool,
}

pub struct AstralRuntime<D: AstralOsDriver + ?Sized> {
    driver: Arc<D>,
    active: Mutex<Option<ActiveSession>>,
    events_tx: broadcast::Sender<DriverEvent>,
}

impl<D: AstralOsDriver + ?Sized> AstralRuntime<D> {
    #[must_use]
    pub fn new(driver: Arc<D>) -> Self {
        let (events_tx, _) = broadcast::channel(64);
        Self {
            driver,
            active: Mutex::new(None),
            events_tx,
        }
    }

    #[must_use]
    pub fn driver(&self) -> &Arc<D> {
        &self.driver
    }

    #[must_use]
    pub fn subscribe_events(&self) -> broadcast::Receiver<DriverEvent> {
        self.events_tx.subscribe()
    }

    pub fn emit_event(&self, event: DriverEvent) {
        let _ = self.events_tx.send(event);
    }

    pub fn os_status(&self) -> Result<OsPermissionStatus, AstralError> {
        self.driver.os_status()
    }

    pub fn list_running_apps(&self) -> Result<Vec<RunningApp>, AstralError> {
        self.driver.list_running_apps()
    }

    pub fn start_session(&self, cfg: SessionStartConfig) -> Result<(), AstralError> {
        cfg.validate()?;
        let status = self.driver.os_status()?;
        if !status.screen_unlocked {
            return Err(AstralError::device_locked("desktop screen is locked"));
        }
        if !status.screen_recording_granted || !status.accessibility_granted {
            return Err(AstralError::permission_denied(
                "screen recording and accessibility permissions are required",
            ));
        }
        if cfg.mode == SessionMode::Copilot && !status.input_monitoring_granted {
            return Err(AstralError::permission_denied(
                "input monitoring permission is required for co-pilot mode",
            ));
        }

        let previous = {
            let mut guard = self
                .active
                .lock()
                .map_err(|_| AstralError::internal("session state lock poisoned"))?;
            guard.take()
        };
        if let Some(existing) = previous {
            self.driver.set_override_sink(None);
            let _ = self
                .driver
                .stop_session(&existing.cfg.session_id, "superseded");
        }

        let gate = PhysicalOverrideGate::new(
            cfg.session_id.clone(),
            cfg.panic_hotkey.clone(),
            cfg.physical_override_px,
            self.events_tx.clone(),
        );
        self.driver.set_override_sink(Some(Arc::clone(&gate)));
        if let Err(err) = self.driver.start_session(&cfg) {
            self.driver.set_override_sink(None);
            return Err(err);
        }

        let mut guard = self
            .active
            .lock()
            .map_err(|_| AstralError::internal("session state lock poisoned"))?;
        *guard = Some(ActiveSession {
            cfg,
            gate,
            differ: FrameDiffer::new(),
            seq: AtomicU64::new(0),
            overlay_visible: false,
        });
        Ok(())
    }

    pub fn stop_session(&self, session_id: &str, reason: &str) -> Result<(), AstralError> {
        let mut guard = self
            .active
            .lock()
            .map_err(|_| AstralError::internal("session state lock poisoned"))?;
        let Some(existing) = guard.as_ref() else {
            return Err(AstralError::session_not_found(format!(
                "session {session_id} is not active"
            )));
        };
        if existing.cfg.session_id != session_id {
            return Err(AstralError::session_not_found(format!(
                "session {session_id} does not match active session"
            )));
        }
        let stopped = guard.take();
        drop(guard);

        self.driver.set_override_sink(None);
        if let Some(session) = stopped {
            self.driver.stop_session(&session.cfg.session_id, reason)?;
        }
        Ok(())
    }

    pub fn snapshot(
        &self,
        session_id: &str,
        opts: SnapshotOptions,
    ) -> Result<AccessibilitySnapshot, AstralError> {
        opts.validate()?;
        let gate = self.session_gate(session_id)?;
        gate.check_active()?;

        let mut snap = self.driver.snapshot(session_id, opts)?;
        enforce_snapshot_bounds(&mut snap, opts);
        Ok(snap)
    }

    pub fn capture_masked_frame(
        &self,
        session_id: &str,
        opts: CaptureOptions,
    ) -> Result<CapturedFrameOutput, AstralError> {
        opts.validate()?;
        let (cfg, gate, overlay_visible) = {
            let guard = self
                .active
                .lock()
                .map_err(|_| AstralError::internal("session state lock poisoned"))?;
            let Some(session) = guard.as_ref() else {
                return Err(AstralError::session_not_found(format!(
                    "session {session_id} is not active"
                )));
            };
            if session.cfg.session_id != session_id {
                return Err(AstralError::session_not_found(format!(
                    "session {session_id} does not match active session"
                )));
            }
            (
                session.cfg.clone(),
                Arc::clone(&session.gate),
                session.overlay_visible,
            )
        };
        gate.check_active()?;

        let snap = self
            .driver
            .snapshot(
                session_id,
                SnapshotOptions {
                    max_nodes: MAX_SNAPSHOT_NODES_MAX,
                    max_depth: MAX_SNAPSHOT_DEPTH_MAX,
                },
            )
            .map_err(|err| match err.code() {
                AstralErrorCode::SessionAborted
                | AstralErrorCode::DeviceLocked
                | AstralErrorCode::PermissionDenied => err,
                _ => AstralError::privacy_mask_failed(format!(
                    "window geometry enumeration failed: {}",
                    err.message()
                )),
            })?;
        let raw = self.driver.capture_raw_frame(session_id)?;
        raw.validate()?;
        if overlay_visible && !raw.overlay_excluded {
            return Err(AstralError::overlay_exclusion_failed(
                "captured frame did not confirm overlay exclusion",
            ));
        }

        let logical_width =
            ((f64::from(raw.width) / f64::from(raw.scale_factor)).ceil() as u32).max(1);
        let logical_height =
            ((f64::from(raw.height) / f64::from(raw.scale_factor)).ceil() as u32).max(1);
        let shield = PrivacyShield::new(
            cfg.allowed_apps.clone(),
            cfg.sensitive_apps.clone(),
            cfg.builtin_denylist_enabled,
            cfg.mask_padding_px,
        );
        let mask_rects =
            shield.collect_snapshot_mask_rects(&snap, logical_width, logical_height)?;
        let prepared = prepare_masked_buffer(&raw, &mask_rects, opts.max_width)?;

        let (seq, diff) = {
            let mut guard = self
                .active
                .lock()
                .map_err(|_| AstralError::internal("session state lock poisoned"))?;
            let Some(session) = guard.as_mut() else {
                return Err(AstralError::session_not_found(format!(
                    "session {session_id} ended during capture"
                )));
            };
            if session.cfg.session_id != session_id {
                return Err(AstralError::session_not_found(format!(
                    "session {session_id} was superseded during capture"
                )));
            }
            session.gate.check_active()?;
            if (overlay_visible || session.overlay_visible) && !raw.overlay_excluded {
                return Err(AstralError::overlay_exclusion_failed(
                    "captured frame did not confirm overlay exclusion",
                ));
            }
            let next_seq = session.seq.fetch_add(1, Ordering::SeqCst) + 1;
            let diff = session.differ.diff_bgra(
                prepared.width,
                prepared.height,
                prepared.scale_factor,
                prepared.downscale_ratio,
                &prepared.bgra,
                opts.force_keyframe,
            )?;
            (next_seq, diff)
        };

        let image_bytes = if diff.changed {
            encode_bgra_image(
                prepared.width,
                prepared.height,
                &prepared.bgra,
                opts.format,
                opts.jpeg_quality,
            )?
        } else {
            Vec::new()
        };

        Ok(CapturedFrameOutput {
            frame: CapturedFrame {
                seq,
                width: prepared.width,
                height: prepared.height,
                scale_factor: prepared.scale_factor,
                downscale_ratio: prepared.downscale_ratio,
                changed: diff.changed,
                dirty_rects: diff.dirty_rects,
                masked_rects: mask_rects,
                masked_count: prepared.masked_count,
                perceptual_hash: diff.perceptual_hash,
                overlay_excluded: raw.overlay_excluded,
                format: opts.format.as_str().to_string(),
            },
            image_bytes,
        })
    }

    pub fn perform_action(&self, req: &ActionRequest) -> Result<(), AstralError> {
        let (mode, gate) = self.session_mode_and_gate(&req.session_id)?;
        if mode == SessionMode::Guide {
            return Err(AstralError::guide_mode_readonly(
                "synthetic input actions are forbidden in guide mode",
            ));
        }
        gate.check_active()?;
        self.driver.perform_action(req)
    }

    pub fn inject_secret(&self, req: &mut SecretInjectionRequest) -> Result<(), AstralError> {
        let result = (|| -> Result<(), AstralError> {
            if req.secret_bytes.is_empty() {
                return Err(AstralError::invalid_argument(
                    "secret_bytes must not be empty",
                ));
            }
            let (mode, gate) = self.session_mode_and_gate(&req.session_id)?;
            if mode == SessionMode::Guide {
                return Err(AstralError::guide_mode_readonly(
                    "secret injection is forbidden in guide mode",
                ));
            }
            gate.check_active()?;

            let snap = self.driver.snapshot(
                &req.session_id,
                SnapshotOptions {
                    max_nodes: MAX_SNAPSHOT_NODES_MAX,
                    max_depth: MAX_SNAPSHOT_DEPTH_MAX,
                },
            )?;
            let target = snap.elements.iter().find(|el| el.ref_id == req.node_ref_id);
            match target {
                Some(node) if node.password_field => {}
                _ => {
                    return Err(AstralError::not_password_field(
                        "target element is not a verified password field",
                    ));
                }
            }
            gate.check_active()?;
            self.driver.inject_secret(req)
        })();

        req.secret_bytes.zeroize();
        result
    }

    pub fn update_overlay(&self, state: &OverlayState) -> Result<(), AstralError> {
        {
            let mut guard = self
                .active
                .lock()
                .map_err(|_| AstralError::internal("session state lock poisoned"))?;
            if let Some(session) = guard.as_mut() {
                if session.cfg.session_id == state.session_id {
                    session.overlay_visible = state.visible;
                }
            }
        }
        self.driver.update_overlay(state)
    }

    pub fn active_gate(&self, session_id: &str) -> Result<Arc<PhysicalOverrideGate>, AstralError> {
        self.session_gate(session_id)
    }

    fn session_gate(&self, session_id: &str) -> Result<Arc<PhysicalOverrideGate>, AstralError> {
        let (_, gate) = self.session_mode_and_gate(session_id)?;
        Ok(gate)
    }

    fn session_mode_and_gate(
        &self,
        session_id: &str,
    ) -> Result<(SessionMode, Arc<PhysicalOverrideGate>), AstralError> {
        let guard = self
            .active
            .lock()
            .map_err(|_| AstralError::internal("session state lock poisoned"))?;
        let Some(session) = guard.as_ref() else {
            return Err(AstralError::session_not_found(format!(
                "session {session_id} is not active"
            )));
        };
        if session.cfg.session_id != session_id {
            return Err(AstralError::session_not_found(format!(
                "session {session_id} does not match active session"
            )));
        }
        Ok((session.cfg.mode, Arc::clone(&session.gate)))
    }
}

pub fn enforce_snapshot_bounds(snap: &mut AccessibilitySnapshot, opts: SnapshotOptions) {
    let max_nodes = usize::try_from(opts.max_nodes).unwrap_or(1000);
    let original_len = snap.elements.len();
    snap.elements.retain(|el| el.depth <= opts.max_depth);
    if snap.elements.len() < original_len {
        snap.truncated = true;
    }
    if snap.elements.len() > max_nodes {
        snap.elements.truncate(max_nodes);
        snap.truncated = true;
    }
}

#[cfg(test)]
mod tests {
    use std::sync::Arc;

    use crate::driver::{AstralOsDriver, AstralRuntime, OverrideEventSink};
    use crate::error::{AstralError, AstralErrorCode};
    use crate::model::{
        AccessibilitySnapshot, ActionRequest, CaptureOptions, OsPermissionStatus, OverlayState,
        RawBgraFrame, RunningApp, SecretInjectionRequest, SessionMode, SessionStartConfig,
        SnapshotOptions,
    };

    struct FailingSnapshotDriver;

    impl AstralOsDriver for FailingSnapshotDriver {
        fn os_status(&self) -> Result<OsPermissionStatus, AstralError> {
            Ok(OsPermissionStatus {
                os: "linux".to_string(),
                accessibility_granted: true,
                screen_recording_granted: true,
                input_monitoring_granted: true,
                screen_unlocked: true,
                overlay_exclusion_supported: true,
                physical_mouse_hook_supported: true,
                remediation_steps: Vec::new(),
            })
        }

        fn list_running_apps(&self) -> Result<Vec<RunningApp>, AstralError> {
            Ok(Vec::new())
        }

        fn start_session(&self, _cfg: &SessionStartConfig) -> Result<(), AstralError> {
            Ok(())
        }

        fn stop_session(&self, _session_id: &str, _reason: &str) -> Result<(), AstralError> {
            Ok(())
        }

        fn snapshot(
            &self,
            _session_id: &str,
            _opts: SnapshotOptions,
        ) -> Result<AccessibilitySnapshot, AstralError> {
            Err(AstralError::internal("window enumeration backend error"))
        }

        fn capture_raw_frame(&self, _session_id: &str) -> Result<RawBgraFrame, AstralError> {
            Ok(RawBgraFrame {
                width: 100,
                height: 100,
                scale_factor: 1.0,
                overlay_excluded: true,
                pixels_bgra: vec![255u8; 100 * 100 * 4],
            })
        }

        fn perform_action(&self, _req: &ActionRequest) -> Result<(), AstralError> {
            Ok(())
        }

        fn inject_secret(&self, _req: &mut SecretInjectionRequest) -> Result<(), AstralError> {
            Ok(())
        }

        fn update_overlay(&self, _state: &OverlayState) -> Result<(), AstralError> {
            Ok(())
        }

        fn set_override_sink(&self, _sink: Option<OverrideEventSink>) {}
    }

    #[test]
    fn capture_masked_frame_fails_closed_with_privacy_mask_failed_on_geometry_error() {
        let rt = AstralRuntime::new(Arc::new(FailingSnapshotDriver));
        let bad_cfg = SessionStartConfig {
            session_id: "sess_bad".to_string(),
            mode: SessionMode::Guide,
            allowed_apps: vec!["com.example.app".to_string()],
            sensitive_apps: vec!["com.bank.*".to_string()],
            builtin_denylist_enabled: true,
            mask_padding_px: 4,
            panic_hotkey: "Ctrl+Alt+Esc".to_string(),
            physical_override_px: 16,
        };
        assert_eq!(
            bad_cfg.validate().err().map(|e| e.code()),
            Some(AstralErrorCode::InvalidArgument)
        );

        let cfg = SessionStartConfig {
            session_id: "sess_fail_closed".to_string(),
            mode: SessionMode::Guide,
            allowed_apps: vec!["com.example.app".to_string()],
            sensitive_apps: vec!["com.mybank.app".to_string()],
            builtin_denylist_enabled: true,
            mask_padding_px: 4,
            panic_hotkey: "Ctrl+Alt+Esc".to_string(),
            physical_override_px: 16,
        };
        assert!(rt.start_session(cfg).is_ok());

        let err = rt.capture_masked_frame("sess_fail_closed", CaptureOptions::default());
        assert_eq!(
            err.err().map(|e| e.code()),
            Some(AstralErrorCode::PrivacyMaskFailed)
        );
    }
}
