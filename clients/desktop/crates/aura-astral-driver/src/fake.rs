use std::sync::{Arc, Mutex};

use zeroize::Zeroize;

use crate::driver::{AstralOsDriver, OverrideEventSink};
use crate::error::AstralError;
use crate::model::{
    AccessibilitySnapshot, ActionRequest, OsPermissionStatus, OverlayState, PermissionStep,
    RawBgraFrame, RunningApp, SecretInjectionRequest, SessionStartConfig, SnapshotOptions,
};

#[derive(Debug)]
struct FakeState {
    status: OsPermissionStatus,
    running_apps: Vec<RunningApp>,
    snapshot: AccessibilitySnapshot,
    raw_frame: RawBgraFrame,
    active_session: Option<String>,
    recorded_actions: Vec<ActionRequest>,
    injected_secret_lengths: Vec<(String, usize)>,
    overlay_updates: Vec<OverlayState>,
    fail_overlay_exclusion: bool,
    override_sink: Option<OverrideEventSink>,
}

pub struct FakeAstralDriver {
    state: Mutex<FakeState>,
}

impl Default for FakeAstralDriver {
    fn default() -> Self {
        Self::new()
    }
}

impl FakeAstralDriver {
    #[must_use]
    pub fn new() -> Self {
        let width = 1280u32;
        let height = 720u32;
        let pixels = vec![240u8; (width * height * 4) as usize];
        Self {
            state: Mutex::new(FakeState {
                status: OsPermissionStatus {
                    os: "macos".to_string(),
                    accessibility_granted: true,
                    screen_recording_granted: true,
                    input_monitoring_granted: true,
                    screen_unlocked: true,
                    overlay_exclusion_supported: true,
                    physical_mouse_hook_supported: true,
                    remediation_steps: vec![
                        PermissionStep {
                            permission: "screen_recording".to_string(),
                            title: "See your screen".to_string(),
                            description: "Allow Aura to capture your screen locally.".to_string(),
                            granted: true,
                            settings_target: "screen_recording".to_string(),
                        },
                        PermissionStep {
                            permission: "accessibility".to_string(),
                            title: "Read app buttons".to_string(),
                            description: "Allow Aura to inspect app controls.".to_string(),
                            granted: true,
                            settings_target: "accessibility".to_string(),
                        },
                        PermissionStep {
                            permission: "input_monitoring".to_string(),
                            title: "Control mouse & keyboard".to_string(),
                            description: "Allow Co-Pilot actions and instant physical override."
                                .to_string(),
                            granted: true,
                            settings_target: "input_monitoring".to_string(),
                        },
                    ],
                },
                running_apps: vec![
                    RunningApp {
                        app_id: "com.example.browser".to_string(),
                        display_name: "Browser".to_string(),
                    },
                    RunningApp {
                        app_id: "com.example.editor".to_string(),
                        display_name: "Code Editor".to_string(),
                    },
                ],
                snapshot: AccessibilitySnapshot {
                    focused_app: "com.example.browser".to_string(),
                    focused_ref: "n1".to_string(),
                    elements: Vec::new(),
                    truncated: false,
                },
                raw_frame: RawBgraFrame {
                    width,
                    height,
                    scale_factor: 1.0,
                    overlay_excluded: true,
                    pixels_bgra: pixels,
                },
                active_session: None,
                recorded_actions: Vec::new(),
                injected_secret_lengths: Vec::new(),
                overlay_updates: Vec::new(),
                fail_overlay_exclusion: false,
                override_sink: None,
            }),
        }
    }

    pub fn set_status(&self, status: OsPermissionStatus) {
        if let Ok(mut guard) = self.state.lock() {
            guard.status = status;
        }
    }

    pub fn set_running_apps(&self, apps: Vec<RunningApp>) {
        if let Ok(mut guard) = self.state.lock() {
            guard.running_apps = apps;
        }
    }

    pub fn set_snapshot(&self, snapshot: AccessibilitySnapshot) {
        if let Ok(mut guard) = self.state.lock() {
            guard.snapshot = snapshot;
        }
    }

    pub fn set_raw_frame(&self, frame: RawBgraFrame) {
        if let Ok(mut guard) = self.state.lock() {
            guard.raw_frame = frame;
        }
    }

    pub fn set_fail_overlay_exclusion(&self, fail: bool) {
        if let Ok(mut guard) = self.state.lock() {
            guard.fail_overlay_exclusion = fail;
        }
    }

    pub fn simulate_pointer(&self, x: i32, y: i32, event_tag: u64) {
        let sink = self
            .state
            .lock()
            .ok()
            .and_then(|guard| guard.override_sink.as_ref().map(Arc::clone));
        if let Some(gate) = sink {
            let _ = gate.record_pointer_event(x, y, event_tag);
        }
    }

    pub fn simulate_key(&self, is_panic_hotkey: bool, event_tag: u64) {
        let sink = self
            .state
            .lock()
            .ok()
            .and_then(|guard| guard.override_sink.as_ref().map(Arc::clone));
        if let Some(gate) = sink {
            let _ = gate.record_key_event(is_panic_hotkey, event_tag);
        }
    }

    #[must_use]
    pub fn recorded_actions(&self) -> Vec<ActionRequest> {
        self.state
            .lock()
            .map(|guard| guard.recorded_actions.clone())
            .unwrap_or_default()
    }

    #[must_use]
    pub fn injected_secret_lengths(&self) -> Vec<(String, usize)> {
        self.state
            .lock()
            .map(|guard| guard.injected_secret_lengths.clone())
            .unwrap_or_default()
    }

    #[must_use]
    pub fn overlay_updates(&self) -> Vec<OverlayState> {
        self.state
            .lock()
            .map(|guard| guard.overlay_updates.clone())
            .unwrap_or_default()
    }
}

impl AstralOsDriver for FakeAstralDriver {
    fn os_status(&self) -> Result<OsPermissionStatus, AstralError> {
        let guard = self
            .state
            .lock()
            .map_err(|_| AstralError::internal("fake driver state poisoned"))?;
        Ok(guard.status.clone())
    }

    fn list_running_apps(&self) -> Result<Vec<RunningApp>, AstralError> {
        let guard = self
            .state
            .lock()
            .map_err(|_| AstralError::internal("fake driver state poisoned"))?;
        Ok(guard.running_apps.clone())
    }

    fn start_session(&self, cfg: &SessionStartConfig) -> Result<(), AstralError> {
        let mut guard = self
            .state
            .lock()
            .map_err(|_| AstralError::internal("fake driver state poisoned"))?;
        guard.active_session = Some(cfg.session_id.clone());
        Ok(())
    }

    fn stop_session(&self, session_id: &str, _reason: &str) -> Result<(), AstralError> {
        let mut guard = self
            .state
            .lock()
            .map_err(|_| AstralError::internal("fake driver state poisoned"))?;
        if guard.active_session.as_deref() == Some(session_id) {
            guard.active_session = None;
        }
        Ok(())
    }

    fn snapshot(
        &self,
        _session_id: &str,
        _opts: SnapshotOptions,
    ) -> Result<AccessibilitySnapshot, AstralError> {
        let guard = self
            .state
            .lock()
            .map_err(|_| AstralError::internal("fake driver state poisoned"))?;
        Ok(guard.snapshot.clone())
    }

    fn capture_raw_frame(&self, _session_id: &str) -> Result<RawBgraFrame, AstralError> {
        let guard = self
            .state
            .lock()
            .map_err(|_| AstralError::internal("fake driver state poisoned"))?;
        let mut frame = guard.raw_frame.clone();
        if guard.fail_overlay_exclusion {
            frame.overlay_excluded = false;
        }
        Ok(frame)
    }

    fn perform_action(&self, req: &ActionRequest) -> Result<(), AstralError> {
        let mut guard = self
            .state
            .lock()
            .map_err(|_| AstralError::internal("fake driver state poisoned"))?;
        guard.recorded_actions.push(req.clone());
        Ok(())
    }

    fn inject_secret(&self, req: &mut SecretInjectionRequest) -> Result<(), AstralError> {
        let mut guard = self
            .state
            .lock()
            .map_err(|_| AstralError::internal("fake driver state poisoned"))?;
        guard
            .injected_secret_lengths
            .push((req.node_ref_id.clone(), req.secret_bytes.len()));
        req.secret_bytes.zeroize();
        Ok(())
    }

    fn update_overlay(&self, state: &OverlayState) -> Result<(), AstralError> {
        let mut guard = self
            .state
            .lock()
            .map_err(|_| AstralError::internal("fake driver state poisoned"))?;
        guard.overlay_updates.push(state.clone());
        Ok(())
    }

    fn set_override_sink(&self, sink: Option<OverrideEventSink>) {
        if let Ok(mut guard) = self.state.lock() {
            guard.override_sink = sink;
        }
    }
}

#[cfg(test)]
mod tests {
    use std::sync::Arc;
    use std::thread;

    use super::*;
    use crate::driver::AstralRuntime;
    use crate::error::AstralErrorCode;
    use crate::model::{
        AccessibilityNode, ActionKind, CaptureFormat, CaptureOptions, DriverEvent, RectI32,
        SessionMode, AURA_SYNTHETIC_EVENT_TAG,
    };

    fn copilot_cfg(session_id: &str) -> SessionStartConfig {
        SessionStartConfig {
            session_id: session_id.to_string(),
            mode: SessionMode::Copilot,
            allowed_apps: vec!["com.example.browser".to_string()],
            sensitive_apps: Vec::new(),
            builtin_denylist_enabled: true,
            mask_padding_px: 4,
            panic_hotkey: "Ctrl+Alt+Esc".to_string(),
            physical_override_px: 16,
        }
    }

    #[test]
    fn guide_mode_starts_without_input_monitoring_and_rejects_actions_and_secrets() {
        let fake = Arc::new(FakeAstralDriver::new());
        let mut status = match fake.os_status() {
            Ok(s) => s,
            Err(err) => panic!("os_status failed: {err}"),
        };
        status.input_monitoring_granted = false;
        fake.set_status(status);

        let runtime = AstralRuntime::new(Arc::clone(&fake));

        let copilot_err = match runtime.start_session(copilot_cfg("s-cop")) {
            Ok(()) => panic!("copilot without input monitoring must fail"),
            Err(err) => err,
        };
        assert_eq!(copilot_err.code(), AstralErrorCode::PermissionDenied);

        let mut guide_cfg = copilot_cfg("s-guide");
        guide_cfg.mode = SessionMode::Guide;
        assert!(runtime.start_session(guide_cfg).is_ok());

        let act_err = match runtime.perform_action(&ActionRequest {
            session_id: "s-guide".to_string(),
            action_kind: ActionKind::Click,
            node_ref_id: "n1".to_string(),
            x: 10,
            y: 10,
            text: String::new(),
            key_combo: String::new(),
            scroll_dx: 0,
            scroll_dy: 0,
        }) {
            Ok(()) => panic!("guide mode must reject perform_action"),
            Err(err) => err,
        };
        assert_eq!(act_err.code(), AstralErrorCode::GuideModeReadonly);

        let mut secret_req = SecretInjectionRequest {
            session_id: "s-guide".to_string(),
            node_ref_id: "pw1".to_string(),
            secret_bytes: b"super-secret-value".to_vec(),
        };
        let sec_err = match runtime.inject_secret(&mut secret_req) {
            Ok(()) => panic!("guide mode must reject inject_secret"),
            Err(err) => err,
        };
        assert_eq!(sec_err.code(), AstralErrorCode::GuideModeReadonly);
        assert!(secret_req.secret_bytes.iter().all(|b| *b == 0));
    }

    #[test]
    fn bounded_snapshot_truncates_over_max_nodes_and_max_depth() {
        let fake = Arc::new(FakeAstralDriver::new());
        let mut elements = Vec::with_capacity(1200);
        for i in 0..1200u32 {
            elements.push(AccessibilityNode {
                ref_id: format!("n{i}"),
                role: "button".to_string(),
                name: format!("Button {i}"),
                app_id: "com.example.browser".to_string(),
                window_title: "Browser".to_string(),
                bounds: RectI32::new(10, 10, 40, 20),
                editable: false,
                password_field: false,
                depth: i % 30,
            });
        }
        fake.set_snapshot(AccessibilitySnapshot {
            focused_app: "com.example.browser".to_string(),
            focused_ref: "n0".to_string(),
            elements,
            truncated: false,
        });

        let runtime = AstralRuntime::new(Arc::clone(&fake));
        assert!(runtime.start_session(copilot_cfg("s-snap")).is_ok());

        let snap = match runtime.snapshot(
            "s-snap",
            SnapshotOptions {
                max_nodes: 250,
                max_depth: 12,
            },
        ) {
            Ok(s) => s,
            Err(err) => panic!("snapshot failed: {err}"),
        };
        assert!(snap.truncated);
        assert_eq!(snap.elements.len(), 250);
        assert!(snap.elements.iter().all(|el| el.depth <= 12));
    }

    #[test]
    fn concurrent_physical_override_aborts_under_5ms_and_blocks_subsequent_actions() {
        let fake = Arc::new(FakeAstralDriver::new());
        let runtime = Arc::new(AstralRuntime::new(Arc::clone(&fake)));
        let mut events_rx = runtime.subscribe_events();
        assert!(runtime.start_session(copilot_cfg("s-ovr")).is_ok());

        fake.simulate_pointer(100, 100, AURA_SYNTHETIC_EVENT_TAG);
        fake.simulate_pointer(500, 500, AURA_SYNTHETIC_EVENT_TAG);
        fake.simulate_key(true, AURA_SYNTHETIC_EVENT_TAG);
        assert!(runtime
            .perform_action(&ActionRequest {
                session_id: "s-ovr".to_string(),
                action_kind: ActionKind::Scroll,
                node_ref_id: String::new(),
                x: 200,
                y: 200,
                text: String::new(),
                key_combo: String::new(),
                scroll_dx: 0,
                scroll_dy: -120,
            })
            .is_ok());

        let fake_thread = Arc::clone(&fake);
        let handle = thread::spawn(move || {
            fake_thread.simulate_pointer(100, 100, 0);
            fake_thread.simulate_pointer(140, 100, 0);
        });
        assert!(handle.join().is_ok());

        let pushed = match events_rx.try_recv() {
            Ok(ev) => ev,
            Err(err) => panic!("expected physical_override event: {err}"),
        };
        match pushed {
            DriverEvent::PhysicalOverride(ev) => {
                assert_eq!(ev.session_id, "s-ovr");
                assert!(ev.detected_latency_ms <= 5);
            }
            DriverEvent::OverlayUserAction(_) => panic!("unexpected event variant"),
        }

        let err = match runtime.perform_action(&ActionRequest {
            session_id: "s-ovr".to_string(),
            action_kind: ActionKind::Click,
            node_ref_id: "n1".to_string(),
            x: 10,
            y: 10,
            text: String::new(),
            key_combo: String::new(),
            scroll_dx: 0,
            scroll_dy: 0,
        }) {
            Ok(()) => panic!("action after physical override must fail"),
            Err(err) => err,
        };
        assert_eq!(err.code(), AstralErrorCode::SessionAborted);
    }

    #[test]
    fn capture_fails_closed_when_overlay_not_excluded_and_diffs_and_zeroizes_secrets() {
        let fake = Arc::new(FakeAstralDriver::new());
        fake.set_snapshot(AccessibilitySnapshot {
            focused_app: "com.example.browser".to_string(),
            focused_ref: "pw1".to_string(),
            elements: vec![
                AccessibilityNode {
                    ref_id: "pw1".to_string(),
                    role: "textfield".to_string(),
                    name: "Password".to_string(),
                    app_id: "com.example.browser".to_string(),
                    window_title: "Sign In".to_string(),
                    bounds: RectI32::new(50, 50, 100, 24),
                    editable: true,
                    password_field: true,
                    depth: 1,
                },
                AccessibilityNode {
                    ref_id: "txt1".to_string(),
                    role: "textfield".to_string(),
                    name: "Username".to_string(),
                    app_id: "com.example.browser".to_string(),
                    window_title: "Sign In".to_string(),
                    bounds: RectI32::new(50, 10, 100, 24),
                    editable: true,
                    password_field: false,
                    depth: 1,
                },
            ],
            truncated: false,
        });

        let runtime = AstralRuntime::new(Arc::clone(&fake));
        assert!(runtime.start_session(copilot_cfg("s-cap")).is_ok());

        let first = match runtime.capture_masked_frame(
            "s-cap",
            CaptureOptions {
                force_keyframe: false,
                format: CaptureFormat::Png,
                max_width: Some(1280),
                jpeg_quality: None,
            },
        ) {
            Ok(out) => out,
            Err(err) => panic!("first capture failed: {err}"),
        };
        assert!(first.frame.changed);
        assert!(!first.image_bytes.is_empty());
        assert_eq!(first.frame.masked_count, 1);

        let second = match runtime.capture_masked_frame("s-cap", CaptureOptions::default()) {
            Ok(out) => out,
            Err(err) => panic!("second capture failed: {err}"),
        };
        assert!(!second.frame.changed);
        assert!(second.image_bytes.is_empty());

        assert!(runtime
            .update_overlay(&OverlayState {
                session_id: "s-cap".to_string(),
                mode: SessionMode::Copilot,
                visible: true,
                cursor: None,
                highlights: Vec::new(),
                banner_text: "Active".to_string(),
                pending_approval_id: None,
                pending_approval_summary: None,
                pending_target_rect: None,
            })
            .is_ok());
        fake.set_fail_overlay_exclusion(true);
        let excl_err = match runtime.capture_masked_frame("s-cap", CaptureOptions::default()) {
            Ok(_) => panic!("unverified overlay exclusion must fail closed"),
            Err(err) => err,
        };
        assert_eq!(excl_err.code(), AstralErrorCode::OverlayExclusionFailed);

        let mut bad_target = SecretInjectionRequest {
            session_id: "s-cap".to_string(),
            node_ref_id: "txt1".to_string(),
            secret_bytes: b"secret-123".to_vec(),
        };
        let target_err = match runtime.inject_secret(&mut bad_target) {
            Ok(()) => panic!("non-password field must be rejected"),
            Err(err) => err,
        };
        assert_eq!(target_err.code(), AstralErrorCode::NotPasswordField);
        assert!(bad_target.secret_bytes.iter().all(|b| *b == 0));

        let mut good_secret = SecretInjectionRequest {
            session_id: "s-cap".to_string(),
            node_ref_id: "pw1".to_string(),
            secret_bytes: b"secret-123".to_vec(),
        };
        assert!(runtime.inject_secret(&mut good_secret).is_ok());
        assert!(good_secret.secret_bytes.iter().all(|b| *b == 0));
        assert_eq!(
            fake.injected_secret_lengths(),
            vec![("pw1".to_string(), 10)]
        );
    }

    #[test]
    fn screen_locked_fails_closed_and_1x_jpeg_and_wire_contracts_roundtrip() {
        let fake = Arc::new(FakeAstralDriver::new());
        let mut status = match fake.os_status() {
            Ok(s) => s,
            Err(err) => panic!("os_status failed: {err}"),
        };
        status.screen_unlocked = false;
        fake.set_status(status.clone());
        let runtime = AstralRuntime::new(Arc::clone(&fake));

        let locked_err = match runtime.start_session(copilot_cfg("s-locked")) {
            Ok(()) => panic!("locked screen must fail closed"),
            Err(err) => err,
        };
        assert_eq!(locked_err.code(), AstralErrorCode::DeviceLocked);

        status.screen_unlocked = true;
        fake.set_status(status);
        assert!(runtime.start_session(copilot_cfg("s-jpeg")).is_ok());

        let out = match runtime.capture_masked_frame(
            "s-jpeg",
            CaptureOptions {
                force_keyframe: true,
                format: CaptureFormat::Jpeg,
                max_width: Some(640),
                jpeg_quality: Some(80),
            },
        ) {
            Ok(o) => o,
            Err(err) => panic!("jpeg capture failed: {err}"),
        };
        assert_eq!(out.frame.format, "jpeg");
        assert_eq!(out.frame.width, 640);
        assert!(!out.image_bytes.is_empty());

        let serialized = match serde_json::to_string(&out.frame) {
            Ok(s) => s,
            Err(err) => panic!("serialize CapturedFrame failed: {err}"),
        };
        let parsed: crate::model::CapturedFrame = match serde_json::from_str(&serialized) {
            Ok(p) => p,
            Err(err) => panic!("deserialize CapturedFrame failed: {err}"),
        };
        assert_eq!(parsed.perceptual_hash, out.frame.perceptual_hash);
        assert_eq!(parsed.format, "jpeg");

        let unknown_cfg: Result<SessionStartConfig, _> = serde_json::from_str(
            r#"{"session_id":"s1","mode":"guide","allowed_apps":["app"],"unknown_field":1}"#,
        );
        assert!(unknown_cfg.is_err());

        let os_runtime = AstralRuntime::new(crate::default_os_driver());
        assert!(os_runtime.os_status().is_ok());
    }
}
