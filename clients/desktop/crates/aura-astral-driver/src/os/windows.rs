use std::mem::{size_of, zeroed};
use std::ptr;
use std::sync::atomic::{compiler_fence, AtomicBool, AtomicU32, Ordering};
use std::sync::{mpsc, Arc, Mutex, OnceLock};
use std::thread::{self, JoinHandle};
use std::time::Duration;

use windows_sys::Win32::Foundation::{BOOL, HWND, LPARAM, LRESULT, RECT, WPARAM};
use windows_sys::Win32::Graphics::Gdi::{
    BitBlt, CreateCompatibleBitmap, CreateCompatibleDC, DeleteDC, DeleteObject, GetDC, GetDIBits,
    ReleaseDC, SelectObject, BITMAPINFO, BITMAPINFOHEADER, BI_RGB, DIB_RGB_COLORS, SRCCOPY,
};
use windows_sys::Win32::System::StationsAndDesktops::{CloseDesktop, OpenInputDesktop};
use windows_sys::Win32::System::Threading::GetCurrentThreadId;
use windows_sys::Win32::UI::HiDpi::GetDpiForSystem;
use windows_sys::Win32::UI::Input::KeyboardAndMouse::{
    SendInput, INPUT, INPUT_0, INPUT_KEYBOARD, INPUT_MOUSE, KEYBDINPUT, KEYEVENTF_KEYUP,
    KEYEVENTF_UNICODE, MOUSEEVENTF_ABSOLUTE, MOUSEEVENTF_HWHEEL, MOUSEEVENTF_LEFTDOWN,
    MOUSEEVENTF_LEFTUP, MOUSEEVENTF_MOVE, MOUSEEVENTF_RIGHTDOWN, MOUSEEVENTF_RIGHTUP,
    MOUSEEVENTF_WHEEL, MOUSEINPUT,
};
use windows_sys::Win32::UI::WindowsAndMessaging::{
    CallNextHookEx, EnumWindows, GetMessageW, GetSystemMetrics, GetWindowRect,
    GetWindowTextLengthW, GetWindowTextW, IsWindowVisible, PeekMessageW, PostThreadMessageW,
    SetWindowDisplayAffinity, SetWindowsHookExW, UnhookWindowsHookEx, KBDLLHOOKSTRUCT, MSG,
    MSLLHOOKSTRUCT, PM_NOREMOVE, SM_CXSCREEN, SM_CYSCREEN, WDA_EXCLUDEFROMCAPTURE, WH_KEYBOARD_LL,
    WH_MOUSE_LL, WM_KEYDOWN, WM_MOUSEMOVE, WM_QUIT, WM_SYSKEYDOWN,
};
use zeroize::Zeroize;

use crate::driver::{AstralOsDriver, OverrideEventSink};
use crate::error::AstralError;
use crate::model::{
    AccessibilityNode, AccessibilitySnapshot, ActionKind, ActionRequest, OsPermissionStatus,
    OverlayState, PermissionStep, RawBgraFrame, RectI32, RunningApp, SecretInjectionRequest,
    SessionMode, SessionStartConfig, SnapshotOptions, AURA_SYNTHETIC_EVENT_TAG,
};

static ACTIVE_HOOK_SINK: OnceLock<Mutex<Option<OverrideEventSink>>> = OnceLock::new();

fn hook_sink_slot() -> &'static Mutex<Option<OverrideEventSink>> {
    ACTIVE_HOOK_SINK.get_or_init(|| Mutex::new(None))
}

unsafe extern "system" fn mouse_hook_proc(code: i32, wparam: WPARAM, lparam: LPARAM) -> LRESULT {
    if code >= 0 && wparam as u32 == WM_MOUSEMOVE && lparam != 0 {
        let info = &*(lparam as *const MSLLHOOKSTRUCT);
        let tag = info.dwExtraInfo as u64;
        if let Ok(guard) = hook_sink_slot().try_lock() {
            if let Some(gate) = guard.as_ref() {
                let _ = gate.record_pointer_event(info.pt.x, info.pt.y, tag);
            }
        }
    }
    CallNextHookEx(ptr::null_mut(), code, wparam, lparam)
}

unsafe extern "system" fn keyboard_hook_proc(code: i32, wparam: WPARAM, lparam: LPARAM) -> LRESULT {
    if code >= 0 && (wparam as u32 == WM_KEYDOWN || wparam as u32 == WM_SYSKEYDOWN) && lparam != 0 {
        let info = &*(lparam as *const KBDLLHOOKSTRUCT);
        let tag = info.dwExtraInfo as u64;
        if let Ok(guard) = hook_sink_slot().try_lock() {
            if let Some(gate) = guard.as_ref() {
                let _ = gate.record_key_event(false, tag);
            }
        }
    }
    CallNextHookEx(ptr::null_mut(), code, wparam, lparam)
}

struct HookThread {
    stop: Arc<AtomicBool>,
    thread_id: Arc<AtomicU32>,
    join: Option<JoinHandle<()>>,
}

impl Drop for HookThread {
    fn drop(&mut self) {
        self.stop.store(true, Ordering::SeqCst);
        let tid = self.thread_id.load(Ordering::SeqCst);
        if tid != 0 {
            unsafe {
                let _ = PostThreadMessageW(tid, WM_QUIT, 0, 0);
            }
        }
        if let Some(handle) = self.join.take() {
            let _ = handle.join();
        }
    }
}

pub struct WindowsAstralDriver {
    override_sink: Mutex<Option<OverrideEventSink>>,
    hook: Mutex<Option<HookThread>>,
    overlay_excluded: AtomicBool,
}

impl Default for WindowsAstralDriver {
    fn default() -> Self {
        Self::new()
    }
}

impl WindowsAstralDriver {
    #[must_use]
    pub fn new() -> Self {
        Self {
            override_sink: Mutex::new(None),
            hook: Mutex::new(None),
            overlay_excluded: AtomicBool::new(false),
        }
    }

    pub fn apply_overlay_exclusion(&self, hwnd: isize) -> Result<(), AstralError> {
        let ok = unsafe { SetWindowDisplayAffinity(hwnd as HWND, WDA_EXCLUDEFROMCAPTURE) };
        if ok == 0 {
            self.overlay_excluded.store(false, Ordering::SeqCst);
            return Err(AstralError::overlay_exclusion_failed(
                "Windows SetWindowDisplayAffinity(WDA_EXCLUDEFROMCAPTURE) failed",
            ));
        }
        self.overlay_excluded.store(true, Ordering::SeqCst);
        Ok(())
    }

    fn is_screen_unlocked() -> bool {
        unsafe {
            let hdesk = OpenInputDesktop(0, 0, 0x0001);
            if hdesk.is_null() {
                return false;
            }
            let _ = CloseDesktop(hdesk);
            true
        }
    }

    fn stop_hooks(&self) {
        if let Ok(mut guard) = self.hook.lock() {
            guard.take();
        }
        if let Ok(mut slot) = hook_sink_slot().lock() {
            *slot = None;
        }
    }

    fn start_hooks(&self) {
        self.stop_hooks();
        let sink = self
            .override_sink
            .lock()
            .ok()
            .and_then(|guard| guard.as_ref().map(Arc::clone));
        if let Ok(mut slot) = hook_sink_slot().lock() {
            *slot = sink;
        }
        let stop = Arc::new(AtomicBool::new(false));
        let thread_id = Arc::new(AtomicU32::new(0));
        let stop_t = Arc::clone(&stop);
        let tid_t = Arc::clone(&thread_id);
        let (ready_tx, ready_rx) = mpsc::sync_channel::<()>(1);

        let join = thread::spawn(move || unsafe {
            let mut msg: MSG = zeroed();
            let _ = PeekMessageW(&mut msg, ptr::null_mut(), 0, 0, PM_NOREMOVE);
            tid_t.store(GetCurrentThreadId(), Ordering::SeqCst);
            let mouse_hook =
                SetWindowsHookExW(WH_MOUSE_LL, Some(mouse_hook_proc), ptr::null_mut(), 0);
            let kb_hook =
                SetWindowsHookExW(WH_KEYBOARD_LL, Some(keyboard_hook_proc), ptr::null_mut(), 0);
            let _ = ready_tx.send(());
            if !stop_t.load(Ordering::SeqCst) {
                while GetMessageW(&mut msg, ptr::null_mut(), 0, 0) > 0 {
                    if stop_t.load(Ordering::SeqCst) {
                        break;
                    }
                }
            }
            if !mouse_hook.is_null() {
                let _ = UnhookWindowsHookEx(mouse_hook);
            }
            if !kb_hook.is_null() {
                let _ = UnhookWindowsHookEx(kb_hook);
            }
            tid_t.store(0, Ordering::SeqCst);
        });

        let _ = ready_rx.recv_timeout(Duration::from_millis(500));

        if let Ok(mut guard) = self.hook.lock() {
            *guard = Some(HookThread {
                stop,
                thread_id,
                join: Some(join),
            });
        }
    }
}

impl Drop for WindowsAstralDriver {
    fn drop(&mut self) {
        self.stop_hooks();
    }
}

unsafe extern "system" fn enum_windows_collect(hwnd: HWND, lparam: LPARAM) -> BOOL {
    if IsWindowVisible(hwnd) == 0 || lparam == 0 {
        return 1;
    }
    let len = GetWindowTextLengthW(hwnd);
    if len <= 0 {
        return 1;
    }
    let mut buf = vec![0u16; (len as usize) + 1];
    let copied = GetWindowTextW(hwnd, buf.as_mut_ptr(), buf.len() as i32);
    if copied <= 0 {
        return 1;
    }
    let title = String::from_utf16_lossy(&buf[..copied as usize]);
    let mut rect: RECT = zeroed();
    if GetWindowRect(hwnd, &mut rect) == 0 {
        return 1;
    }
    let out = &mut *(lparam as *mut Vec<AccessibilityNode>);
    if out.len() >= 1000 {
        return 0;
    }
    out.push(AccessibilityNode {
        ref_id: format!("win:{}", hwnd as usize),
        role: "window".to_string(),
        name: title.clone(),
        app_id: title.clone(),
        window_title: title,
        bounds: RectI32::new(
            rect.left,
            rect.top,
            rect.right.saturating_sub(rect.left),
            rect.bottom.saturating_sub(rect.top),
        ),
        editable: false,
        password_field: false,
        depth: 1,
    });
    1
}

impl AstralOsDriver for WindowsAstralDriver {
    fn os_status(&self) -> Result<OsPermissionStatus, AstralError> {
        let unlocked = Self::is_screen_unlocked();
        Ok(OsPermissionStatus {
            os: "windows".to_string(),
            accessibility_granted: true,
            screen_recording_granted: true,
            input_monitoring_granted: true,
            screen_unlocked: unlocked,
            overlay_exclusion_supported: true,
            physical_mouse_hook_supported: true,
            remediation_steps: vec![
                PermissionStep {
                    permission: "screen_recording".to_string(),
                    title: "See your screen".to_string(),
                    description: "Ready on Windows desktop.".to_string(),
                    granted: true,
                    settings_target: "screen_recording".to_string(),
                },
                PermissionStep {
                    permission: "accessibility".to_string(),
                    title: "Read app buttons".to_string(),
                    description: "Ready via Windows UI Automation.".to_string(),
                    granted: true,
                    settings_target: "accessibility".to_string(),
                },
                PermissionStep {
                    permission: "input_monitoring".to_string(),
                    title: "Control mouse & keyboard".to_string(),
                    description: "Ready with instant physical override.".to_string(),
                    granted: true,
                    settings_target: "input_monitoring".to_string(),
                },
            ],
        })
    }

    fn list_running_apps(&self) -> Result<Vec<RunningApp>, AstralError> {
        let mut nodes: Vec<AccessibilityNode> = Vec::new();
        unsafe {
            let _ = EnumWindows(
                Some(enum_windows_collect),
                (&mut nodes as *mut Vec<AccessibilityNode>) as LPARAM,
            );
        }
        let mut seen = std::collections::HashSet::new();
        let mut apps = Vec::new();
        for node in nodes {
            if seen.insert(node.app_id.to_ascii_lowercase()) {
                apps.push(RunningApp {
                    app_id: node.app_id,
                    display_name: node.window_title,
                });
            }
        }
        Ok(apps)
    }

    fn start_session(&self, cfg: &SessionStartConfig) -> Result<(), AstralError> {
        if cfg.mode == SessionMode::Copilot {
            self.start_hooks();
        }
        Ok(())
    }

    fn stop_session(&self, _session_id: &str, _reason: &str) -> Result<(), AstralError> {
        self.stop_hooks();
        Ok(())
    }

    fn snapshot(
        &self,
        _session_id: &str,
        opts: SnapshotOptions,
    ) -> Result<AccessibilitySnapshot, AstralError> {
        let mut elements: Vec<AccessibilityNode> = Vec::new();
        unsafe {
            let _ = EnumWindows(
                Some(enum_windows_collect),
                (&mut elements as *mut Vec<AccessibilityNode>) as LPARAM,
            );
        }
        let max_nodes = usize::try_from(opts.max_nodes).unwrap_or(500);
        let truncated = elements.len() > max_nodes;
        if truncated {
            elements.truncate(max_nodes);
        }
        let focused_app = elements
            .first()
            .map(|e| e.app_id.clone())
            .unwrap_or_default();
        let focused_ref = elements
            .first()
            .map(|e| e.ref_id.clone())
            .unwrap_or_default();
        Ok(AccessibilitySnapshot {
            focused_app,
            focused_ref,
            elements,
            truncated,
        })
    }

    fn capture_raw_frame(&self, _session_id: &str) -> Result<RawBgraFrame, AstralError> {
        unsafe {
            let width = GetSystemMetrics(SM_CXSCREEN);
            let height = GetSystemMetrics(SM_CYSCREEN);
            if width <= 0 || height <= 0 {
                return Err(AstralError::driver_unavailable(
                    "Windows desktop dimensions unavailable",
                ));
            }
            let byte_len = (width as usize)
                .checked_mul(height as usize)
                .and_then(|px| px.checked_mul(4))
                .ok_or_else(|| AstralError::privacy_mask_failed("capture size overflow"))?;

            let screen_dc = GetDC(ptr::null_mut());
            if screen_dc.is_null() {
                return Err(AstralError::driver_unavailable("GetDC failed"));
            }
            let mem_dc = CreateCompatibleDC(screen_dc);
            let bitmap = CreateCompatibleBitmap(screen_dc, width, height);
            if mem_dc.is_null() || bitmap.is_null() {
                if !bitmap.is_null() {
                    DeleteObject(bitmap);
                }
                if !mem_dc.is_null() {
                    DeleteDC(mem_dc);
                }
                ReleaseDC(ptr::null_mut(), screen_dc);
                return Err(AstralError::driver_unavailable(
                    "failed to allocate Windows capture surface",
                ));
            }
            let prev = SelectObject(mem_dc, bitmap);
            let blit_ok = BitBlt(mem_dc, 0, 0, width, height, screen_dc, 0, 0, SRCCOPY);
            let mut bmi: BITMAPINFO = zeroed();
            bmi.bmiHeader.biSize = size_of::<BITMAPINFOHEADER>() as u32;
            bmi.bmiHeader.biWidth = width;
            bmi.bmiHeader.biHeight = -height;
            bmi.bmiHeader.biPlanes = 1;
            bmi.bmiHeader.biBitCount = 32;
            bmi.bmiHeader.biCompression = BI_RGB;

            let mut pixels = vec![0u8; byte_len];
            let lines = if blit_ok != 0 {
                GetDIBits(
                    mem_dc,
                    bitmap,
                    0,
                    height as u32,
                    pixels.as_mut_ptr().cast(),
                    &mut bmi,
                    DIB_RGB_COLORS,
                )
            } else {
                0
            };
            SelectObject(mem_dc, prev);
            DeleteObject(bitmap);
            DeleteDC(mem_dc);
            ReleaseDC(ptr::null_mut(), screen_dc);

            if lines == 0 {
                return Err(AstralError::privacy_mask_failed(
                    "Windows screen capture GetDIBits failed",
                ));
            }
            for px in pixels.chunks_exact_mut(4) {
                px[3] = 255;
            }
            let dpi = GetDpiForSystem().max(96);
            let scale_factor = (dpi as f32) / 96.0;
            Ok(RawBgraFrame {
                width: width as u32,
                height: height as u32,
                scale_factor,
                overlay_excluded: self.overlay_excluded.load(Ordering::SeqCst),
                pixels_bgra: pixels,
            })
        }
    }

    fn perform_action(&self, req: &ActionRequest) -> Result<(), AstralError> {
        unsafe {
            let sw = GetSystemMetrics(SM_CXSCREEN).max(1);
            let sh = GetSystemMetrics(SM_CYSCREEN).max(1);
            let dpi = GetDpiForSystem().max(96);
            let scale = f64::from(dpi) / 96.0;
            let phys_x = (f64::from(req.x) * scale).round() as i64;
            let phys_y = (f64::from(req.y) * scale).round() as i64;
            let abs_x = ((phys_x * 65535) / i64::from(sw)).clamp(0, 65535) as i32;
            let abs_y = ((phys_y * 65535) / i64::from(sh)).clamp(0, 65535) as i32;

            let make_mouse = |flags: u32, dx: i32, dy: i32, mouse_data: u32| INPUT {
                r#type: INPUT_MOUSE,
                Anonymous: INPUT_0 {
                    mi: MOUSEINPUT {
                        dx,
                        dy,
                        mouseData: mouse_data,
                        dwFlags: flags,
                        time: 0,
                        dwExtraInfo: AURA_SYNTHETIC_EVENT_TAG as usize,
                    },
                },
            };

            let mut inputs: Vec<INPUT> = Vec::new();
            match req.action_kind {
                ActionKind::Move => {
                    inputs.push(make_mouse(
                        MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE,
                        abs_x,
                        abs_y,
                        0,
                    ));
                }
                ActionKind::Click | ActionKind::DoubleClick => {
                    inputs.push(make_mouse(
                        MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE,
                        abs_x,
                        abs_y,
                        0,
                    ));
                    let reps = if req.action_kind == ActionKind::DoubleClick {
                        2
                    } else {
                        1
                    };
                    for _ in 0..reps {
                        inputs.push(make_mouse(MOUSEEVENTF_LEFTDOWN, 0, 0, 0));
                        inputs.push(make_mouse(MOUSEEVENTF_LEFTUP, 0, 0, 0));
                    }
                }
                ActionKind::RightClick => {
                    inputs.push(make_mouse(
                        MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE,
                        abs_x,
                        abs_y,
                        0,
                    ));
                    inputs.push(make_mouse(MOUSEEVENTF_RIGHTDOWN, 0, 0, 0));
                    inputs.push(make_mouse(MOUSEEVENTF_RIGHTUP, 0, 0, 0));
                }
                ActionKind::Scroll => {
                    if req.scroll_dy != 0 {
                        inputs.push(make_mouse(MOUSEEVENTF_WHEEL, 0, 0, req.scroll_dy as u32));
                    }
                    if req.scroll_dx != 0 {
                        inputs.push(make_mouse(MOUSEEVENTF_HWHEEL, 0, 0, req.scroll_dx as u32));
                    }
                }
                ActionKind::Type => {
                    for unit in req.text.encode_utf16() {
                        inputs.push(INPUT {
                            r#type: INPUT_KEYBOARD,
                            Anonymous: INPUT_0 {
                                ki: KEYBDINPUT {
                                    wVk: 0,
                                    wScan: unit,
                                    dwFlags: KEYEVENTF_UNICODE,
                                    time: 0,
                                    dwExtraInfo: AURA_SYNTHETIC_EVENT_TAG as usize,
                                },
                            },
                        });
                        inputs.push(INPUT {
                            r#type: INPUT_KEYBOARD,
                            Anonymous: INPUT_0 {
                                ki: KEYBDINPUT {
                                    wVk: 0,
                                    wScan: unit,
                                    dwFlags: KEYEVENTF_UNICODE | KEYEVENTF_KEYUP,
                                    time: 0,
                                    dwExtraInfo: AURA_SYNTHETIC_EVENT_TAG as usize,
                                },
                            },
                        });
                    }
                }
                ActionKind::Drag | ActionKind::KeyCombo | ActionKind::Focus => {
                    return Err(AstralError::input_failed(format!(
                        "Windows action {:?} requires UI Automation target binding",
                        req.action_kind
                    )));
                }
            }
            if !inputs.is_empty() {
                let sent = SendInput(
                    inputs.len() as u32,
                    inputs.as_ptr(),
                    size_of::<INPUT>() as i32,
                );
                if sent == 0 {
                    return Err(AstralError::input_failed("Windows SendInput failed"));
                }
            }
            Ok(())
        }
    }

    fn inject_secret(&self, req: &mut SecretInjectionRequest) -> Result<(), AstralError> {
        let res = match std::str::from_utf8(&req.secret_bytes) {
            Ok(text) => {
                let mut sent_any = false;
                let mut out = Ok(());
                for ch in text.chars() {
                    let mut buf = [0u16; 2];
                    let units = ch.encode_utf16(&mut buf);
                    for &unit in units.iter() {
                        let mut pair = [
                            INPUT {
                                r#type: INPUT_KEYBOARD,
                                Anonymous: INPUT_0 {
                                    ki: KEYBDINPUT {
                                        wVk: 0,
                                        wScan: unit,
                                        dwFlags: KEYEVENTF_UNICODE,
                                        time: 0,
                                        dwExtraInfo: AURA_SYNTHETIC_EVENT_TAG as usize,
                                    },
                                },
                            },
                            INPUT {
                                r#type: INPUT_KEYBOARD,
                                Anonymous: INPUT_0 {
                                    ki: KEYBDINPUT {
                                        wVk: 0,
                                        wScan: unit,
                                        dwFlags: KEYEVENTF_UNICODE | KEYEVENTF_KEYUP,
                                        time: 0,
                                        dwExtraInfo: AURA_SYNTHETIC_EVENT_TAG as usize,
                                    },
                                },
                            },
                        ];
                        let sent = unsafe {
                            SendInput(pair.len() as u32, pair.as_ptr(), size_of::<INPUT>() as i32)
                        };
                        unsafe {
                            ptr::write_volatile(&mut pair, zeroed());
                        }
                        compiler_fence(Ordering::SeqCst);
                        if sent == 0 {
                            out = Err(AstralError::input_failed("Windows secret SendInput failed"));
                            break;
                        }
                        sent_any = true;
                    }
                    buf.zeroize();
                    if out.is_err() {
                        break;
                    }
                }
                if out.is_ok() && !sent_any {
                    Err(AstralError::invalid_argument(
                        "secret_bytes must not be empty",
                    ))
                } else {
                    out
                }
            }
            Err(_) => Err(AstralError::invalid_argument(
                "secret_bytes must be valid UTF-8",
            )),
        };
        req.secret_bytes.zeroize();
        res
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
