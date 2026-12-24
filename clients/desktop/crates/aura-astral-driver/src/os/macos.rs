use std::ffi::{c_char, c_void, CStr};
use std::ptr;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::thread::{self, JoinHandle};

use zeroize::Zeroize;

use crate::driver::{AstralOsDriver, OverrideEventSink};
use crate::error::AstralError;
use crate::model::{
    AccessibilityNode, AccessibilitySnapshot, ActionKind, ActionRequest, OsPermissionStatus,
    OverlayState, PermissionStep, RawBgraFrame, RectI32, RunningApp, SecretInjectionRequest,
    SessionMode, SessionStartConfig, SnapshotOptions, AURA_SYNTHETIC_EVENT_TAG,
};

enum OpaqueCFDictionary {}
enum OpaqueCFArray {}
enum OpaqueCFString {}
enum OpaqueCFNumber {}
enum OpaqueCFAllocator {}
enum OpaqueCFMachPort {}
enum OpaqueCFRunLoopSource {}
enum OpaqueCFRunLoop {}
enum OpaqueCGEvent {}
enum OpaqueCGEventTapProxy {}
enum OpaqueCGEventSource {}
enum OpaqueCGImage {}
enum OpaqueCGDataProvider {}
enum OpaqueCFData {}

type CFTypeRef = *const c_void;
type CFDictionaryRef = *const OpaqueCFDictionary;
type CFArrayRef = *const OpaqueCFArray;
type CFStringRef = *const OpaqueCFString;
type CFNumberRef = *const OpaqueCFNumber;
type CFAllocatorRef = *const OpaqueCFAllocator;
type CFMachPortRef = *mut OpaqueCFMachPort;
type CFRunLoopSourceRef = *mut OpaqueCFRunLoopSource;
type CFRunLoopRef = *mut OpaqueCFRunLoop;
type CGEventRef = *mut OpaqueCGEvent;
type CGEventTapProxy = *mut OpaqueCGEventTapProxy;
type CGEventSourceRef = *mut OpaqueCGEventSource;
type CGImageRef = *mut OpaqueCGImage;
type CGDataProviderRef = *const OpaqueCGDataProvider;
type CFDataRef = *const OpaqueCFData;

#[repr(C)]
#[derive(Clone, Copy)]
struct CGPoint {
    x: f64,
    y: f64,
}

#[repr(C)]
#[derive(Clone, Copy)]
struct CGSize {
    width: f64,
    height: f64,
}

#[repr(C)]
#[derive(Clone, Copy)]
struct CGRect {
    origin: CGPoint,
    size: CGSize,
}

const K_CF_STRING_ENCODING_UTF8: u32 = 0x0800_0100;
const K_CG_WINDOW_LIST_OPTION_ON_SCREEN_ONLY: u32 = 1 << 0;
const K_CG_WINDOW_LIST_OPTION_ON_SCREEN_BELOW_WINDOW: u32 = 1 << 2;
const K_CG_WINDOW_LIST_EXCLUDE_DESKTOP_ELEMENTS: u32 = 1 << 4;
const K_CG_WINDOW_IMAGE_DEFAULT: u32 = 0;
const K_CG_HID_EVENT_TAP: u32 = 0;
const K_CG_HEAD_INSERT_EVENT_TAP: u32 = 0;
const K_CG_EVENT_TAP_OPTION_LISTEN_ONLY: u32 = 1;
const K_CG_EVENT_LEFT_MOUSE_DOWN: u32 = 1;
const K_CG_EVENT_LEFT_MOUSE_UP: u32 = 2;
const K_CG_EVENT_RIGHT_MOUSE_DOWN: u32 = 3;
const K_CG_EVENT_RIGHT_MOUSE_UP: u32 = 4;
const K_CG_EVENT_MOUSE_MOVED: u32 = 5;
const K_CG_EVENT_LEFT_MOUSE_DRAGGED: u32 = 6;
const K_CG_EVENT_RIGHT_MOUSE_DRAGGED: u32 = 7;
const K_CG_EVENT_KEY_DOWN: u32 = 10;
const K_CG_EVENT_TAP_DISABLED_BY_TIMEOUT: u32 = 0xFFFF_FFFE;
const K_CG_EVENT_SOURCE_USER_DATA: u32 = 42;
const K_CG_EVENT_SOURCE_STATE_HID_SYSTEM_STATE: i32 = 1;
const K_CG_SCROLL_EVENT_UNIT_PIXEL: u32 = 0;
const MAX_UNICODE_CHUNK_UNITS: usize = 16;

type CGEventTapCallBack = unsafe extern "C" fn(
    proxy: CGEventTapProxy,
    event_type: u32,
    event: CGEventRef,
    user_info: *mut c_void,
) -> CGEventRef;

#[link(name = "CoreFoundation", kind = "framework")]
extern "C" {
    static kCFRunLoopCommonModes: CFStringRef;
    static kCFRunLoopDefaultMode: CFStringRef;
    fn CFRelease(cf: CFTypeRef);
    fn CFArrayGetCount(the_array: CFArrayRef) -> isize;
    fn CFArrayGetValueAtIndex(the_array: CFArrayRef, idx: isize) -> *const c_void;
    fn CFDictionaryGetValue(the_dict: CFDictionaryRef, key: *const c_void) -> *const c_void;
    fn CFStringCreateWithCString(
        alloc: CFAllocatorRef,
        c_str: *const c_char,
        encoding: u32,
    ) -> CFStringRef;
    fn CFStringGetCString(
        the_string: CFStringRef,
        buffer: *mut c_char,
        buffer_size: isize,
        encoding: u32,
    ) -> bool;
    fn CFBooleanGetValue(boolean: CFTypeRef) -> bool;
    fn CFNumberGetValue(number: CFNumberRef, the_type: isize, value_ptr: *mut c_void) -> bool;
    fn CFDataGetLength(the_data: CFDataRef) -> isize;
    fn CFDataGetBytePtr(the_data: CFDataRef) -> *const u8;
    fn CFMachPortCreateRunLoopSource(
        allocator: CFAllocatorRef,
        port: CFMachPortRef,
        order: isize,
    ) -> CFRunLoopSourceRef;
    fn CFMachPortInvalidate(port: CFMachPortRef);
    fn CFRunLoopGetCurrent() -> CFRunLoopRef;
    fn CFRunLoopAddSource(rl: CFRunLoopRef, source: CFRunLoopSourceRef, mode: CFStringRef);
    fn CFRunLoopRemoveSource(rl: CFRunLoopRef, source: CFRunLoopSourceRef, mode: CFStringRef);
    fn CFRunLoopRunInMode(
        mode: CFStringRef,
        seconds: f64,
        return_after_source_handled: bool,
    ) -> i32;
    fn CFRunLoopStop(rl: CFRunLoopRef);
}

#[link(name = "CoreGraphics", kind = "framework")]
extern "C" {
    static CGRectInfinite: CGRect;
    fn CGPreflightScreenCaptureAccess() -> bool;
    fn CGPreflightListenEventAccess() -> bool;
    fn CGSessionCopyCurrentDictionary() -> CFDictionaryRef;
    fn CGWindowListCopyWindowInfo(option: u32, relative_to_window: u32) -> CFArrayRef;
    fn CGRectMakeWithDictionaryRepresentation(dict: CFDictionaryRef, rect: *mut CGRect) -> bool;
    fn CGMainDisplayID() -> u32;
    fn CGDisplayPixelsWide(display: u32) -> usize;
    fn CGDisplayCreateImage(display: u32) -> CGImageRef;
    fn CGWindowListCreateImage(
        screen_bounds: CGRect,
        list_option: u32,
        window_id: u32,
        image_option: u32,
    ) -> CGImageRef;
    fn CGImageGetWidth(image: CGImageRef) -> usize;
    fn CGImageGetHeight(image: CGImageRef) -> usize;
    fn CGImageGetBitsPerPixel(image: CGImageRef) -> usize;
    fn CGImageGetBytesPerRow(image: CGImageRef) -> usize;
    fn CGImageGetDataProvider(image: CGImageRef) -> CGDataProviderRef;
    fn CGDataProviderCopyData(provider: CGDataProviderRef) -> CFDataRef;
    fn CGImageRelease(image: CGImageRef);
    fn CGEventSourceCreate(state_id: i32) -> CGEventSourceRef;
    fn CGEventCreateMouseEvent(
        source: CGEventSourceRef,
        mouse_type: u32,
        mouse_cursor_position: CGPoint,
        mouse_button: u32,
    ) -> CGEventRef;
    fn CGEventCreateScrollWheelEvent2(
        source: CGEventSourceRef,
        units: u32,
        wheel_count: u32,
        wheel1: i32,
        wheel2: i32,
        wheel3: i32,
    ) -> CGEventRef;
    fn CGEventCreateKeyboardEvent(
        source: CGEventSourceRef,
        virtual_key: u16,
        key_down: bool,
    ) -> CGEventRef;
    fn CGEventKeyboardSetUnicodeString(
        event: CGEventRef,
        string_length: usize,
        unicode_string: *const u16,
    );
    fn CGEventSetIntegerValueField(event: CGEventRef, field: u32, value: i64);
    fn CGEventGetIntegerValueField(event: CGEventRef, field: u32) -> i64;
    fn CGEventGetLocation(event: CGEventRef) -> CGPoint;
    fn CGEventPost(tap: u32, event: CGEventRef);
    fn CGEventTapCreate(
        tap: u32,
        place: u32,
        options: u32,
        events_of_interest: u64,
        callback: CGEventTapCallBack,
        user_info: *mut c_void,
    ) -> CFMachPortRef;
    fn CGEventTapEnable(tap: CFMachPortRef, enable: bool);
}

#[link(name = "ApplicationServices", kind = "framework")]
extern "C" {
    fn AXIsProcessTrusted() -> bool;
}

struct TapContext {
    gate: Arc<crate::override_gate::PhysicalOverrideGate>,
    port: Mutex<usize>,
}

struct TapThreadState {
    stop: Arc<AtomicBool>,
    run_loop: Arc<Mutex<usize>>,
    join: Option<JoinHandle<()>>,
}

impl Drop for TapThreadState {
    fn drop(&mut self) {
        self.stop.store(true, Ordering::SeqCst);
        if let Ok(guard) = self.run_loop.lock() {
            let ptr_val = *guard;
            if ptr_val != 0 {
                unsafe {
                    CFRunLoopStop(ptr_val as CFRunLoopRef);
                }
            }
        }
        if let Some(handle) = self.join.take() {
            let _ = handle.join();
        }
    }
}

unsafe extern "C" fn event_tap_callback(
    _proxy: CGEventTapProxy,
    event_type: u32,
    event: CGEventRef,
    user_info: *mut c_void,
) -> CGEventRef {
    if user_info.is_null() {
        return event;
    }
    let ctx = &*(user_info.cast::<TapContext>());
    if event_type == K_CG_EVENT_TAP_DISABLED_BY_TIMEOUT {
        if let Ok(guard) = ctx.port.lock() {
            let raw_port = *guard;
            if raw_port != 0 {
                CGEventTapEnable(raw_port as CFMachPortRef, true);
            }
        }
        return event;
    }
    if !event.is_null() {
        let tag = CGEventGetIntegerValueField(event, K_CG_EVENT_SOURCE_USER_DATA) as u64;
        if event_type == K_CG_EVENT_MOUSE_MOVED
            || event_type == K_CG_EVENT_LEFT_MOUSE_DRAGGED
            || event_type == K_CG_EVENT_RIGHT_MOUSE_DRAGGED
        {
            let pt = CGEventGetLocation(event);
            let _ = ctx
                .gate
                .record_pointer_event(pt.x.round() as i32, pt.y.round() as i32, tag);
        } else if event_type == K_CG_EVENT_KEY_DOWN {
            let _ = ctx.gate.record_key_event(false, tag);
        }
    }
    event
}

fn cf_string_from_cstr(key: &CStr) -> CFStringRef {
    unsafe { CFStringCreateWithCString(ptr::null(), key.as_ptr(), K_CF_STRING_ENCODING_UTF8) }
}

fn cf_string_to_rust(cf_str: CFStringRef) -> Option<String> {
    if cf_str.is_null() {
        return None;
    }
    let mut buf = [0u8; 512];
    let ok = unsafe {
        CFStringGetCString(
            cf_str,
            buf.as_mut_ptr().cast::<c_char>(),
            buf.len() as isize,
            K_CF_STRING_ENCODING_UTF8,
        )
    };
    if !ok {
        return None;
    }
    let nul = buf.iter().position(|&b| b == 0).unwrap_or(buf.len());
    String::from_utf8(buf[..nul].to_vec()).ok()
}

fn post_unicode_chunks(source: CGEventSourceRef, text: &str) -> Result<(), AstralError> {
    let mut chunk: Vec<u16> = Vec::with_capacity(MAX_UNICODE_CHUNK_UNITS);
    let flush_chunk = |units: &mut Vec<u16>| -> Result<(), AstralError> {
        if units.is_empty() {
            return Ok(());
        }
        let res = unsafe {
            let down = CGEventCreateKeyboardEvent(source, 0, true);
            if down.is_null() {
                Err(AstralError::input_failed(
                    "CGEvent key down creation failed",
                ))
            } else {
                CGEventKeyboardSetUnicodeString(down, units.len(), units.as_ptr());
                CGEventSetIntegerValueField(
                    down,
                    K_CG_EVENT_SOURCE_USER_DATA,
                    AURA_SYNTHETIC_EVENT_TAG as i64,
                );
                CGEventPost(K_CG_HID_EVENT_TAP, down);
                CFRelease(down.cast());

                let up = CGEventCreateKeyboardEvent(source, 0, false);
                if up.is_null() {
                    Err(AstralError::input_failed("CGEvent key up creation failed"))
                } else {
                    CGEventSetIntegerValueField(
                        up,
                        K_CG_EVENT_SOURCE_USER_DATA,
                        AURA_SYNTHETIC_EVENT_TAG as i64,
                    );
                    CGEventPost(K_CG_HID_EVENT_TAP, up);
                    CFRelease(up.cast());
                    Ok(())
                }
            }
        };
        units.zeroize();
        units.clear();
        res
    };

    for ch in text.chars() {
        let mut buf = [0u16; 2];
        let encoded = ch.encode_utf16(&mut buf);
        if chunk.len() + encoded.len() > MAX_UNICODE_CHUNK_UNITS {
            flush_chunk(&mut chunk)?;
        }
        chunk.extend_from_slice(encoded);
        buf.zeroize();
    }
    flush_chunk(&mut chunk)
}

pub struct MacOsAstralDriver {
    override_sink: Mutex<Option<OverrideEventSink>>,
    tap: Mutex<Option<TapThreadState>>,
    overlay_window_id: Mutex<Option<u32>>,
}

impl Default for MacOsAstralDriver {
    fn default() -> Self {
        Self::new()
    }
}

impl MacOsAstralDriver {
    #[must_use]
    pub fn new() -> Self {
        Self {
            override_sink: Mutex::new(None),
            tap: Mutex::new(None),
            overlay_window_id: Mutex::new(None),
        }
    }

    pub fn set_overlay_window_id(&self, cg_window_id: Option<u32>) {
        if let Ok(mut guard) = self.overlay_window_id.lock() {
            *guard = cg_window_id;
        }
    }

    fn is_screen_unlocked() -> bool {
        unsafe {
            let dict = CGSessionCopyCurrentDictionary();
            if dict.is_null() {
                return true;
            }
            let key = cf_string_from_cstr(c"CGSSessionScreenIsLocked");
            let val = CFDictionaryGetValue(dict, key.cast());
            let locked = !val.is_null() && CFBooleanGetValue(val);
            if !key.is_null() {
                CFRelease(key.cast());
            }
            CFRelease(dict.cast());
            !locked
        }
    }

    fn stop_event_tap(&self) {
        if let Ok(mut guard) = self.tap.lock() {
            guard.take();
        }
    }

    fn start_event_tap(&self) {
        self.stop_event_tap();
        let sink = self
            .override_sink
            .lock()
            .ok()
            .and_then(|guard| guard.as_ref().map(Arc::clone));
        let Some(gate) = sink else {
            return;
        };
        let stop = Arc::new(AtomicBool::new(false));
        let run_loop = Arc::new(Mutex::new(0usize));
        let run_loop_thread = Arc::clone(&run_loop);
        let stop_thread = Arc::clone(&stop);

        let join = thread::spawn(move || {
            let mask = (1u64 << K_CG_EVENT_MOUSE_MOVED)
                | (1u64 << K_CG_EVENT_LEFT_MOUSE_DRAGGED)
                | (1u64 << K_CG_EVENT_RIGHT_MOUSE_DRAGGED)
                | (1u64 << K_CG_EVENT_KEY_DOWN);
            let ctx = Box::new(TapContext {
                gate,
                port: Mutex::new(0),
            });
            let ctx_ptr = (&*ctx as *const TapContext).cast::<c_void>() as *mut c_void;
            unsafe {
                let port = CGEventTapCreate(
                    K_CG_HID_EVENT_TAP,
                    K_CG_HEAD_INSERT_EVENT_TAP,
                    K_CG_EVENT_TAP_OPTION_LISTEN_ONLY,
                    mask,
                    event_tap_callback,
                    ctx_ptr,
                );
                if port.is_null() {
                    return;
                }
                if let Ok(mut p) = ctx.port.lock() {
                    *p = port as usize;
                }
                let source = CFMachPortCreateRunLoopSource(ptr::null(), port, 0);
                if source.is_null() {
                    CFMachPortInvalidate(port);
                    CFRelease(port.cast());
                    return;
                }
                let rl = CFRunLoopGetCurrent();
                if let Ok(mut g) = run_loop_thread.lock() {
                    *g = rl as usize;
                }
                CFRunLoopAddSource(rl, source, kCFRunLoopCommonModes);
                CGEventTapEnable(port, true);
                while !stop_thread.load(Ordering::SeqCst) {
                    let _ = CFRunLoopRunInMode(kCFRunLoopDefaultMode, 0.05, false);
                }
                CGEventTapEnable(port, false);
                CFRunLoopRemoveSource(rl, source, kCFRunLoopCommonModes);
                CFMachPortInvalidate(port);
                if let Ok(mut g) = run_loop_thread.lock() {
                    *g = 0;
                }
                CFRelease(source.cast());
                CFRelease(port.cast());
            }
            drop(ctx);
        });

        if let Ok(mut guard) = self.tap.lock() {
            *guard = Some(TapThreadState {
                stop,
                run_loop,
                join: Some(join),
            });
        }
    }
}

impl Drop for MacOsAstralDriver {
    fn drop(&mut self) {
        self.stop_event_tap();
    }
}

impl AstralOsDriver for MacOsAstralDriver {
    fn os_status(&self) -> Result<OsPermissionStatus, AstralError> {
        let screen_recording = unsafe { CGPreflightScreenCaptureAccess() };
        let accessibility = unsafe { AXIsProcessTrusted() };
        let input_monitoring = unsafe { CGPreflightListenEventAccess() };
        let screen_unlocked = Self::is_screen_unlocked();

        Ok(OsPermissionStatus {
            os: "macos".to_string(),
            accessibility_granted: accessibility,
            screen_recording_granted: screen_recording,
            input_monitoring_granted: input_monitoring,
            screen_unlocked,
            overlay_exclusion_supported: true,
            physical_mouse_hook_supported: input_monitoring,
            remediation_steps: vec![
                PermissionStep {
                    permission: "screen_recording".to_string(),
                    title: "See your screen".to_string(),
                    description:
                        "Enable Aura in Privacy & Security → Screen & System Audio Recording."
                            .to_string(),
                    granted: screen_recording,
                    settings_target: "screen_recording".to_string(),
                },
                PermissionStep {
                    permission: "accessibility".to_string(),
                    title: "Read app buttons".to_string(),
                    description: "Enable Aura in Privacy & Security → Accessibility.".to_string(),
                    granted: accessibility,
                    settings_target: "accessibility".to_string(),
                },
                PermissionStep {
                    permission: "input_monitoring".to_string(),
                    title: "Control mouse & keyboard".to_string(),
                    description: "Enable Aura in Privacy & Security → Input Monitoring for Co-Pilot and instant physical override."
                        .to_string(),
                    granted: input_monitoring,
                    settings_target: "input_monitoring".to_string(),
                },
            ],
        })
    }

    fn list_running_apps(&self) -> Result<Vec<RunningApp>, AstralError> {
        let mut apps = Vec::new();
        let mut seen = std::collections::HashSet::new();
        unsafe {
            let list = CGWindowListCopyWindowInfo(
                K_CG_WINDOW_LIST_OPTION_ON_SCREEN_ONLY | K_CG_WINDOW_LIST_EXCLUDE_DESKTOP_ELEMENTS,
                0,
            );
            if list.is_null() {
                return Ok(apps);
            }
            let owner_key = cf_string_from_cstr(c"kCGWindowOwnerName");
            let count = CFArrayGetCount(list);
            for i in 0..count {
                let dict = CFArrayGetValueAtIndex(list, i).cast::<OpaqueCFDictionary>();
                if dict.is_null() {
                    continue;
                }
                let owner_val =
                    CFDictionaryGetValue(dict, owner_key.cast()).cast::<OpaqueCFString>();
                if let Some(name) = cf_string_to_rust(owner_val) {
                    if !name.is_empty() && seen.insert(name.to_ascii_lowercase()) {
                        apps.push(RunningApp {
                            app_id: name.clone(),
                            display_name: name,
                        });
                    }
                }
            }
            if !owner_key.is_null() {
                CFRelease(owner_key.cast());
            }
            CFRelease(list.cast());
        }
        Ok(apps)
    }

    fn start_session(&self, cfg: &SessionStartConfig) -> Result<(), AstralError> {
        if cfg.mode == SessionMode::Copilot {
            self.start_event_tap();
        }
        Ok(())
    }

    fn stop_session(&self, _session_id: &str, _reason: &str) -> Result<(), AstralError> {
        self.stop_event_tap();
        Ok(())
    }

    fn snapshot(
        &self,
        _session_id: &str,
        opts: SnapshotOptions,
    ) -> Result<AccessibilitySnapshot, AstralError> {
        let mut elements = Vec::new();
        let mut truncated = false;
        let max_nodes = usize::try_from(opts.max_nodes).unwrap_or(500);
        unsafe {
            let list = CGWindowListCopyWindowInfo(
                K_CG_WINDOW_LIST_OPTION_ON_SCREEN_ONLY | K_CG_WINDOW_LIST_EXCLUDE_DESKTOP_ELEMENTS,
                0,
            );
            if list.is_null() {
                return Ok(AccessibilitySnapshot {
                    focused_app: String::new(),
                    focused_ref: String::new(),
                    elements,
                    truncated: false,
                });
            }
            let owner_key = cf_string_from_cstr(c"kCGWindowOwnerName");
            let name_key = cf_string_from_cstr(c"kCGWindowName");
            let num_key = cf_string_from_cstr(c"kCGWindowNumber");
            let bounds_key = cf_string_from_cstr(c"kCGWindowBounds");
            let count = CFArrayGetCount(list);
            let overlay_id = self.overlay_window_id.lock().ok().and_then(|g| *g);
            for i in 0..count {
                let dict = CFArrayGetValueAtIndex(list, i).cast::<OpaqueCFDictionary>();
                if dict.is_null() {
                    continue;
                }
                let mut win_num: i32 = 0;
                let num_val = CFDictionaryGetValue(dict, num_key.cast()).cast::<OpaqueCFNumber>();
                if !num_val.is_null() {
                    let _ = CFNumberGetValue(num_val, 3, (&mut win_num as *mut i32).cast());
                }
                if win_num >= 0 && overlay_id == Some(win_num as u32) {
                    continue;
                }
                let owner = cf_string_to_rust(
                    CFDictionaryGetValue(dict, owner_key.cast()).cast::<OpaqueCFString>(),
                )
                .unwrap_or_default();
                let title = cf_string_to_rust(
                    CFDictionaryGetValue(dict, name_key.cast()).cast::<OpaqueCFString>(),
                )
                .unwrap_or_default();
                if owner.is_empty() && title.is_empty() {
                    continue;
                }
                let mut cg_rect = CGRect {
                    origin: CGPoint { x: 0.0, y: 0.0 },
                    size: CGSize {
                        width: 0.0,
                        height: 0.0,
                    },
                };
                let bounds_dict =
                    CFDictionaryGetValue(dict, bounds_key.cast()).cast::<OpaqueCFDictionary>();
                let bounds = if !bounds_dict.is_null()
                    && CGRectMakeWithDictionaryRepresentation(bounds_dict, &mut cg_rect)
                {
                    RectI32::new(
                        cg_rect.origin.x.round() as i32,
                        cg_rect.origin.y.round() as i32,
                        cg_rect.size.width.round() as i32,
                        cg_rect.size.height.round() as i32,
                    )
                } else {
                    RectI32::default()
                };
                if elements.len() >= max_nodes {
                    truncated = true;
                    break;
                }
                elements.push(AccessibilityNode {
                    ref_id: format!("macos:{win_num}"),
                    role: "window".to_string(),
                    name: title.clone(),
                    app_id: owner,
                    window_title: title,
                    bounds,
                    editable: false,
                    password_field: false,
                    depth: 1,
                });
            }
            if !owner_key.is_null() {
                CFRelease(owner_key.cast());
            }
            if !name_key.is_null() {
                CFRelease(name_key.cast());
            }
            if !num_key.is_null() {
                CFRelease(num_key.cast());
            }
            if !bounds_key.is_null() {
                CFRelease(bounds_key.cast());
            }
            CFRelease(list.cast());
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
            let display = CGMainDisplayID();
            let logical_w = CGDisplayPixelsWide(display).max(1);
            let overlay_id = self.overlay_window_id.lock().ok().and_then(|g| *g);
            let (image, overlay_excluded) = match overlay_id {
                Some(win_id) => {
                    let img = CGWindowListCreateImage(
                        CGRectInfinite,
                        K_CG_WINDOW_LIST_OPTION_ON_SCREEN_BELOW_WINDOW,
                        win_id,
                        K_CG_WINDOW_IMAGE_DEFAULT,
                    );
                    (img, !img.is_null())
                }
                None => (CGDisplayCreateImage(display), true),
            };
            if image.is_null() {
                return Err(AstralError::permission_denied(
                    "macOS ScreenCapture returned empty image; verify Screen Recording permission",
                ));
            }
            let bpp = CGImageGetBitsPerPixel(image);
            if bpp != 32 {
                CGImageRelease(image);
                return Err(AstralError::privacy_mask_failed(format!(
                    "unsupported macOS capture pixel format ({bpp} bpp)"
                )));
            }
            let width = CGImageGetWidth(image);
            let height = CGImageGetHeight(image);
            let bytes_per_row = CGImageGetBytesPerRow(image);
            let provider = CGImageGetDataProvider(image);
            if provider.is_null() {
                CGImageRelease(image);
                return Err(AstralError::privacy_mask_failed(
                    "macOS CGImage data provider was null",
                ));
            }
            let data = CGDataProviderCopyData(provider);
            if data.is_null() {
                CGImageRelease(image);
                return Err(AstralError::privacy_mask_failed(
                    "failed to copy macOS display image bytes",
                ));
            }
            let len = CFDataGetLength(data);
            let raw_ptr = CFDataGetBytePtr(data);
            if len <= 0 || raw_ptr.is_null() {
                CFRelease(data.cast());
                CGImageRelease(image);
                return Err(AstralError::privacy_mask_failed(
                    "macOS display image buffer was empty",
                ));
            }
            let raw_slice = std::slice::from_raw_parts(raw_ptr, len as usize);
            let row_bytes = width.saturating_mul(4);
            let mut pixels = Vec::with_capacity(row_bytes.saturating_mul(height));
            for y in 0..height {
                let start = y.saturating_mul(bytes_per_row);
                let end = start.saturating_add(row_bytes);
                if let Some(row) = raw_slice.get(start..end) {
                    pixels.extend_from_slice(row);
                } else {
                    CFRelease(data.cast());
                    CGImageRelease(image);
                    return Err(AstralError::privacy_mask_failed(
                        "macOS capture buffer truncated",
                    ));
                }
            }
            CFRelease(data.cast());
            CGImageRelease(image);

            let scale_factor = ((width as f64) / (logical_w as f64)).clamp(1.0, 4.0) as f32;
            Ok(RawBgraFrame {
                width: u32::try_from(width).unwrap_or(0),
                height: u32::try_from(height).unwrap_or(0),
                scale_factor,
                overlay_excluded,
                pixels_bgra: pixels,
            })
        }
    }

    fn perform_action(&self, req: &ActionRequest) -> Result<(), AstralError> {
        unsafe {
            let source = CGEventSourceCreate(K_CG_EVENT_SOURCE_STATE_HID_SYSTEM_STATE);
            if source.is_null() {
                return Err(AstralError::input_failed(
                    "failed to create macOS CGEventSource",
                ));
            }
            let pt = CGPoint {
                x: f64::from(req.x),
                y: f64::from(req.y),
            };
            let post_tagged = |ev: CGEventRef| -> Result<(), AstralError> {
                if ev.is_null() {
                    return Err(AstralError::input_failed("CGEvent creation returned null"));
                }
                CGEventSetIntegerValueField(
                    ev,
                    K_CG_EVENT_SOURCE_USER_DATA,
                    AURA_SYNTHETIC_EVENT_TAG as i64,
                );
                CGEventPost(K_CG_HID_EVENT_TAP, ev);
                CFRelease(ev.cast());
                Ok(())
            };

            let res = match req.action_kind {
                ActionKind::Move => post_tagged(CGEventCreateMouseEvent(
                    source,
                    K_CG_EVENT_MOUSE_MOVED,
                    pt,
                    0,
                )),
                ActionKind::Click | ActionKind::DoubleClick => {
                    let count = if req.action_kind == ActionKind::DoubleClick {
                        2
                    } else {
                        1
                    };
                    let mut out = Ok(());
                    for _ in 0..count {
                        out = post_tagged(CGEventCreateMouseEvent(
                            source,
                            K_CG_EVENT_LEFT_MOUSE_DOWN,
                            pt,
                            0,
                        ))
                        .and_then(|()| {
                            post_tagged(CGEventCreateMouseEvent(
                                source,
                                K_CG_EVENT_LEFT_MOUSE_UP,
                                pt,
                                0,
                            ))
                        });
                        if out.is_err() {
                            break;
                        }
                    }
                    out
                }
                ActionKind::RightClick => post_tagged(CGEventCreateMouseEvent(
                    source,
                    K_CG_EVENT_RIGHT_MOUSE_DOWN,
                    pt,
                    1,
                ))
                .and_then(|()| {
                    post_tagged(CGEventCreateMouseEvent(
                        source,
                        K_CG_EVENT_RIGHT_MOUSE_UP,
                        pt,
                        1,
                    ))
                }),
                ActionKind::Scroll => post_tagged(CGEventCreateScrollWheelEvent2(
                    source,
                    K_CG_SCROLL_EVENT_UNIT_PIXEL,
                    2,
                    req.scroll_dy,
                    req.scroll_dx,
                    0,
                )),
                ActionKind::Type => post_unicode_chunks(source, &req.text),
                ActionKind::Drag | ActionKind::KeyCombo | ActionKind::Focus => {
                    Err(AstralError::input_failed(format!(
                        "macOS action {:?} requires active accessibility element binding",
                        req.action_kind
                    )))
                }
            };
            CFRelease(source.cast());
            res
        }
    }

    fn inject_secret(&self, req: &mut SecretInjectionRequest) -> Result<(), AstralError> {
        let res = match std::str::from_utf8(&req.secret_bytes) {
            Ok(text) => unsafe {
                let source = CGEventSourceCreate(K_CG_EVENT_SOURCE_STATE_HID_SYSTEM_STATE);
                if source.is_null() {
                    Err(AstralError::input_failed(
                        "failed to create macOS CGEventSource",
                    ))
                } else {
                    let post_res = post_unicode_chunks(source, text);
                    CFRelease(source.cast());
                    post_res
                }
            },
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
