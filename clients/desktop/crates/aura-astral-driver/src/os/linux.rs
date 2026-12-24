use std::env;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::thread::{self, JoinHandle};
use std::time::{Duration, Instant};

use x11rb::connection::Connection;
use x11rb::protocol::xproto::{AtomEnum, ConnectionExt, ImageFormat, Window};
use x11rb::protocol::xtest::ConnectionExt as XTestExt;
use x11rb::rust_connection::RustConnection;
use zeroize::Zeroize;

use crate::driver::{AstralOsDriver, OverrideEventSink};
use crate::error::AstralError;
use crate::model::{
    AccessibilityNode, AccessibilitySnapshot, ActionKind, ActionRequest, OsPermissionStatus,
    OverlayState, PermissionStep, RawBgraFrame, RectI32, RunningApp, SecretInjectionRequest,
    SessionMode, SessionStartConfig, SnapshotOptions, AURA_SYNTHETIC_EVENT_TAG,
};

struct MonitorHandle {
    stop: Arc<AtomicBool>,
    join: Option<JoinHandle<()>>,
}

impl Drop for MonitorHandle {
    fn drop(&mut self) {
        self.stop.store(true, Ordering::SeqCst);
        if let Some(handle) = self.join.take() {
            let _ = handle.join();
        }
    }
}

struct SyntheticPointerExpectation {
    x: i32,
    y: i32,
    until: Instant,
}

pub struct LinuxAstralDriver {
    override_sink: Mutex<Option<OverrideEventSink>>,
    monitor: Mutex<Option<MonitorHandle>>,
    overlay_window_id: Mutex<Option<u32>>,
    synthetic_pointer: Arc<Mutex<Option<SyntheticPointerExpectation>>>,
}

impl Default for LinuxAstralDriver {
    fn default() -> Self {
        Self::new()
    }
}

impl LinuxAstralDriver {
    #[must_use]
    pub fn new() -> Self {
        Self {
            override_sink: Mutex::new(None),
            monitor: Mutex::new(None),
            overlay_window_id: Mutex::new(None),
            synthetic_pointer: Arc::new(Mutex::new(None)),
        }
    }

    pub fn set_overlay_window_id(&self, window_id: Option<u32>) {
        if let Ok(mut guard) = self.overlay_window_id.lock() {
            *guard = window_id;
        }
    }

    fn record_synthetic_move(&self, x: i32, y: i32) {
        if let Ok(mut guard) = self.synthetic_pointer.lock() {
            *guard = Some(SyntheticPointerExpectation {
                x,
                y,
                until: Instant::now() + Duration::from_millis(120),
            });
        }
        if let Ok(guard) = self.override_sink.lock() {
            if let Some(gate) = guard.as_ref() {
                let _ = gate.record_pointer_event(x, y, AURA_SYNTHETIC_EVENT_TAG);
            }
        }
    }

    fn is_wayland() -> bool {
        env::var("WAYLAND_DISPLAY")
            .map(|v| !v.trim().is_empty())
            .unwrap_or(false)
    }

    fn has_x11() -> bool {
        env::var("DISPLAY")
            .map(|v| !v.trim().is_empty())
            .unwrap_or(false)
    }

    fn connect_x11() -> Result<(RustConnection, usize), AstralError> {
        RustConnection::connect(None).map_err(|err| {
            AstralError::driver_unavailable(format!("X11 display connection failed: {err}"))
        })
    }

    fn query_window_string(
        conn: &RustConnection,
        win: Window,
        atom: u32,
        utf8_atom: u32,
    ) -> String {
        if let Ok(cookie) = conn.get_property(false, win, atom, utf8_atom, 0, 1024) {
            if let Ok(reply) = cookie.reply() {
                if !reply.value.is_empty() {
                    if let Ok(text) = String::from_utf8(reply.value) {
                        return text.trim_matches('\0').to_string();
                    }
                }
            }
        }
        if let Ok(cookie) = conn.get_property(false, win, atom, AtomEnum::STRING, 0, 1024) {
            if let Ok(reply) = cookie.reply() {
                return String::from_utf8_lossy(&reply.value)
                    .trim_matches('\0')
                    .to_string();
            }
        }
        String::new()
    }

    fn query_wm_class(conn: &RustConnection, win: Window) -> String {
        if let Ok(cookie) =
            conn.get_property(false, win, AtomEnum::WM_CLASS, AtomEnum::STRING, 0, 256)
        {
            if let Ok(reply) = cookie.reply() {
                let parts: Vec<&[u8]> = reply
                    .value
                    .split(|b| *b == 0)
                    .filter(|p| !p.is_empty())
                    .collect();
                if let Some(last) = parts.last() {
                    return String::from_utf8_lossy(last).to_string();
                }
            }
        }
        String::new()
    }

    fn stop_monitor(&self) {
        if let Ok(mut guard) = self.monitor.lock() {
            guard.take();
        }
    }

    fn start_x11_pointer_monitor(&self) {
        self.stop_monitor();
        let sink = self
            .override_sink
            .lock()
            .ok()
            .and_then(|guard| guard.as_ref().map(Arc::clone));
        let Some(gate) = sink else {
            return;
        };
        if !Self::has_x11() {
            return;
        }
        let stop = Arc::new(AtomicBool::new(false));
        let stop_thread = Arc::clone(&stop);
        let synthetic_ptr = Arc::clone(&self.synthetic_pointer);
        let handle = thread::spawn(move || {
            let Ok((conn, screen_num)) = Self::connect_x11() else {
                return;
            };
            let Some(screen) = conn.setup().roots.get(screen_num) else {
                return;
            };
            let root = screen.root;
            while !stop_thread.load(Ordering::SeqCst) && !gate.is_tripped() {
                if let Ok(cookie) = conn.query_pointer(root) {
                    if let Ok(reply) = cookie.reply() {
                        let px = i32::from(reply.root_x);
                        let py = i32::from(reply.root_y);
                        let is_synthetic = synthetic_ptr
                            .lock()
                            .ok()
                            .and_then(|g| {
                                g.as_ref().map(|exp| {
                                    Instant::now() <= exp.until
                                        && (px - exp.x).abs() <= 2
                                        && (py - exp.y).abs() <= 2
                                })
                            })
                            .unwrap_or(false);
                        let tag = if is_synthetic {
                            AURA_SYNTHETIC_EVENT_TAG
                        } else {
                            0
                        };
                        let _ = gate.record_pointer_event(px, py, tag);
                    }
                }
                thread::sleep(Duration::from_millis(2));
            }
        });
        if let Ok(mut guard) = self.monitor.lock() {
            *guard = Some(MonitorHandle {
                stop,
                join: Some(handle),
            });
        }
    }
}

impl Drop for LinuxAstralDriver {
    fn drop(&mut self) {
        self.stop_monitor();
    }
}

impl AstralOsDriver for LinuxAstralDriver {
    fn os_status(&self) -> Result<OsPermissionStatus, AstralError> {
        let wayland = Self::is_wayland();
        let x11 = Self::has_x11();
        let display_ready = wayland || x11;
        let os_label = if wayland {
            "linux_wayland".to_string()
        } else {
            "linux_x11".to_string()
        };

        let overlay_exclusion_supported = !wayland && x11;
        let physical_mouse_hook_supported = !wayland && x11;

        let remediation_steps = vec![
            PermissionStep {
                permission: "screen_recording".to_string(),
                title: "See your screen".to_string(),
                description: if wayland {
                    "Approve the desktop ScreenCast portal prompt when starting Aura Astral."
                        .to_string()
                } else {
                    "Ensure an active X11 graphical session is running.".to_string()
                },
                granted: display_ready,
                settings_target: "screen_recording".to_string(),
            },
            PermissionStep {
                permission: "accessibility".to_string(),
                title: "Read app buttons".to_string(),
                description: "Enable desktop toolkit accessibility (AT-SPI2).".to_string(),
                granted: display_ready,
                settings_target: "accessibility".to_string(),
            },
            PermissionStep {
                permission: "input_monitoring".to_string(),
                title: "Control mouse & keyboard".to_string(),
                description: if wayland {
                    "Approve RemoteDesktop portal access; press Ctrl+Alt+Esc to stop at any time."
                        .to_string()
                } else {
                    "Allow XTest synthetic input and pointer override monitoring.".to_string()
                },
                granted: display_ready,
                settings_target: "input_monitoring".to_string(),
            },
        ];

        Ok(OsPermissionStatus {
            os: os_label,
            accessibility_granted: display_ready,
            screen_recording_granted: display_ready,
            input_monitoring_granted: display_ready,
            screen_unlocked: display_ready,
            overlay_exclusion_supported,
            physical_mouse_hook_supported,
            remediation_steps,
        })
    }

    fn list_running_apps(&self) -> Result<Vec<RunningApp>, AstralError> {
        if !Self::has_x11() {
            return Ok(Vec::new());
        }
        let (conn, screen_num) = Self::connect_x11()?;
        let Some(screen) = conn.setup().roots.get(screen_num) else {
            return Ok(Vec::new());
        };
        let tree = conn
            .query_tree(screen.root)
            .map_err(|err| {
                AstralError::driver_unavailable(format!("X11 query_tree failed: {err}"))
            })?
            .reply()
            .map_err(|err| {
                AstralError::driver_unavailable(format!("X11 query_tree reply failed: {err}"))
            })?;

        let mut seen = std::collections::HashSet::new();
        let mut apps = Vec::new();
        for win in tree.children {
            let class_name = Self::query_wm_class(&conn, win);
            if class_name.is_empty() {
                continue;
            }
            let key = class_name.to_ascii_lowercase();
            if seen.insert(key) {
                apps.push(RunningApp {
                    app_id: class_name.clone(),
                    display_name: class_name,
                });
            }
            if apps.len() >= 128 {
                break;
            }
        }
        Ok(apps)
    }

    fn start_session(&self, cfg: &SessionStartConfig) -> Result<(), AstralError> {
        if !Self::is_wayland() && !Self::has_x11() {
            return Err(AstralError::driver_unavailable(
                "no active Wayland or X11 display session detected",
            ));
        }
        if cfg.mode == SessionMode::Copilot && Self::has_x11() && !Self::is_wayland() {
            self.start_x11_pointer_monitor();
        }
        Ok(())
    }

    fn stop_session(&self, _session_id: &str, _reason: &str) -> Result<(), AstralError> {
        self.stop_monitor();
        Ok(())
    }

    fn snapshot(
        &self,
        _session_id: &str,
        opts: SnapshotOptions,
    ) -> Result<AccessibilitySnapshot, AstralError> {
        if !Self::has_x11() {
            return Err(AstralError::driver_unavailable(
                "Wayland AT-SPI2 desktop bridge requires an active graphical session",
            ));
        }
        let (conn, screen_num) = Self::connect_x11()?;
        let Some(screen) = conn.setup().roots.get(screen_num) else {
            return Err(AstralError::driver_unavailable(
                "X11 root screen unavailable",
            ));
        };
        let utf8_atom = conn
            .intern_atom(false, b"UTF8_STRING")
            .ok()
            .and_then(|c| c.reply().ok())
            .map(|r| r.atom)
            .unwrap_or(0);
        let net_wm_name = conn
            .intern_atom(false, b"_NET_WM_NAME")
            .ok()
            .and_then(|c| c.reply().ok())
            .map(|r| r.atom)
            .unwrap_or(u32::from(AtomEnum::WM_NAME));
        let tree = conn
            .query_tree(screen.root)
            .map_err(|err| {
                AstralError::driver_unavailable(format!("X11 query_tree failed: {err}"))
            })?
            .reply()
            .map_err(|err| {
                AstralError::driver_unavailable(format!("X11 query_tree reply failed: {err}"))
            })?;

        let max_nodes = usize::try_from(opts.max_nodes).unwrap_or(500);
        let mut elements = Vec::new();
        let mut truncated = false;
        let overlay_id = self.overlay_window_id.lock().ok().and_then(|g| *g);

        for (idx, win) in tree.children.into_iter().enumerate() {
            if Some(win) == overlay_id {
                continue;
            }
            let Ok(geom) = conn.get_geometry(win).map(|c| c.reply()) else {
                continue;
            };
            let Ok(geom) = geom else {
                continue;
            };
            if geom.width == 0 || geom.height == 0 {
                continue;
            }
            let (root_x, root_y) = conn
                .translate_coordinates(win, screen.root, 0, 0)
                .ok()
                .and_then(|c| c.reply().ok())
                .map(|r| (i32::from(r.dst_x), i32::from(r.dst_y)))
                .unwrap_or((i32::from(geom.x), i32::from(geom.y)));
            let app_id = Self::query_wm_class(&conn, win);
            let title = Self::query_window_string(&conn, win, net_wm_name, utf8_atom);
            if app_id.is_empty() && title.is_empty() {
                continue;
            }
            if elements.len() >= max_nodes {
                truncated = true;
                break;
            }
            elements.push(AccessibilityNode {
                ref_id: format!("x11:{idx}:{win}"),
                role: "window".to_string(),
                name: title.clone(),
                app_id,
                window_title: title,
                bounds: RectI32::new(
                    root_x,
                    root_y,
                    i32::from(geom.width),
                    i32::from(geom.height),
                ),
                editable: false,
                password_field: false,
                depth: 1,
            });
        }

        let focused_app = elements
            .first()
            .map(|el| el.app_id.clone())
            .unwrap_or_default();
        let focused_ref = elements
            .first()
            .map(|el| el.ref_id.clone())
            .unwrap_or_default();

        Ok(AccessibilitySnapshot {
            focused_app,
            focused_ref,
            elements,
            truncated,
        })
    }

    fn capture_raw_frame(&self, _session_id: &str) -> Result<RawBgraFrame, AstralError> {
        if Self::is_wayland() && !Self::has_x11() {
            return Err(AstralError::overlay_exclusion_failed(
                "Wayland full-monitor capture requires compositor overlay exclusion or window-scoped portal selection",
            ));
        }
        let (conn, screen_num) = Self::connect_x11()?;
        let Some(screen) = conn.setup().roots.get(screen_num) else {
            return Err(AstralError::driver_unavailable(
                "X11 root screen unavailable",
            ));
        };
        let width = u32::from(screen.width_in_pixels);
        let height = u32::from(screen.height_in_pixels);
        let reply = conn
            .get_image(
                ImageFormat::Z_PIXMAP,
                screen.root,
                0,
                0,
                screen.width_in_pixels,
                screen.height_in_pixels,
                u32::MAX,
            )
            .map_err(|err| AstralError::driver_unavailable(format!("X11 get_image failed: {err}")))?
            .reply()
            .map_err(|err| {
                AstralError::driver_unavailable(format!("X11 get_image reply failed: {err}"))
            })?;

        let expected = usize::try_from(width)
            .ok()
            .and_then(|w| usize::try_from(height).ok().and_then(|h| w.checked_mul(h)))
            .and_then(|px| px.checked_mul(4))
            .ok_or_else(|| AstralError::privacy_mask_failed("X11 image size overflow"))?;
        if reply.data.len() < expected {
            return Err(AstralError::privacy_mask_failed(
                "X11 image buffer shorter than expected BGRA frame",
            ));
        }
        let mut pixels = reply.data[..expected].to_vec();
        for px in pixels.chunks_exact_mut(4) {
            px[3] = 255;
        }
        let overlay_excluded = self
            .overlay_window_id
            .lock()
            .ok()
            .map(|id| id.is_none())
            .unwrap_or(false);

        Ok(RawBgraFrame {
            width,
            height,
            scale_factor: 1.0,
            overlay_excluded,
            pixels_bgra: pixels,
        })
    }

    fn perform_action(&self, req: &ActionRequest) -> Result<(), AstralError> {
        if !Self::has_x11() {
            return Err(AstralError::input_failed(
                "Linux synthetic input requires an active X11 or RemoteDesktop portal session",
            ));
        }
        let (conn, screen_num) = Self::connect_x11()?;
        let Some(screen) = conn.setup().roots.get(screen_num) else {
            return Err(AstralError::input_failed("X11 root screen unavailable"));
        };
        let root = screen.root;
        let x = i16::try_from(req.x)
            .map_err(|_| AstralError::invalid_argument("x coordinate out of X11 range"))?;
        let y = i16::try_from(req.y)
            .map_err(|_| AstralError::invalid_argument("y coordinate out of X11 range"))?;

        match req.action_kind {
            ActionKind::Move => {
                self.record_synthetic_move(req.x, req.y);
                conn.xtest_fake_input(6, 0, 0, root, x, y, 0)
                    .map_err(|err| {
                        AstralError::input_failed(format!("XTest move failed: {err}"))
                    })?;
            }
            ActionKind::Click | ActionKind::DoubleClick | ActionKind::RightClick => {
                let button = if req.action_kind == ActionKind::RightClick {
                    3u8
                } else {
                    1u8
                };
                let clicks = if req.action_kind == ActionKind::DoubleClick {
                    2
                } else {
                    1
                };
                self.record_synthetic_move(req.x, req.y);
                conn.xtest_fake_input(6, 0, 0, root, x, y, 0)
                    .map_err(|err| {
                        AstralError::input_failed(format!("XTest move failed: {err}"))
                    })?;
                for _ in 0..clicks {
                    conn.xtest_fake_input(4, button, 0, root, 0, 0, 0)
                        .map_err(|err| {
                            AstralError::input_failed(format!("XTest press failed: {err}"))
                        })?;
                    conn.xtest_fake_input(5, button, 0, root, 0, 0, 0)
                        .map_err(|err| {
                            AstralError::input_failed(format!("XTest release failed: {err}"))
                        })?;
                }
            }
            ActionKind::Scroll => {
                let button = if req.scroll_dy < 0 { 5u8 } else { 4u8 };
                let steps = req.scroll_dy.unsigned_abs().clamp(1, 20);
                for _ in 0..steps {
                    conn.xtest_fake_input(4, button, 0, root, 0, 0, 0)
                        .map_err(|err| {
                            AstralError::input_failed(format!("XTest scroll press failed: {err}"))
                        })?;
                    conn.xtest_fake_input(5, button, 0, root, 0, 0, 0)
                        .map_err(|err| {
                            AstralError::input_failed(format!("XTest scroll release failed: {err}"))
                        })?;
                }
            }
            ActionKind::Drag | ActionKind::Type | ActionKind::KeyCombo | ActionKind::Focus => {
                return Err(AstralError::input_failed(format!(
                    "Linux X11 action {:?} requires active window focus binding",
                    req.action_kind
                )));
            }
        }
        conn.flush()
            .map_err(|err| AstralError::input_failed(format!("X11 flush failed: {err}")))?;
        Ok(())
    }

    fn inject_secret(&self, req: &mut SecretInjectionRequest) -> Result<(), AstralError> {
        req.secret_bytes.zeroize();
        Err(AstralError::input_failed(
            "Linux secret injection requires active AT-SPI2 password field binding",
        ))
    }

    fn update_overlay(&self, _state: &OverlayState) -> Result<(), AstralError> {
        Ok(())
    }

    fn set_override_sink(&self, sink: Option<OverrideEventSink>) {
        if let Ok(mut guard) = self.override_sink.lock() {
            *guard = sink;
        }
    }
}
