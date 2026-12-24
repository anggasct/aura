use serde::{Deserialize, Serialize};
use zeroize::Zeroize;

use crate::error::AstralError;

pub const AURA_SYNTHETIC_EVENT_TAG: u64 = 0x4155_5241;
pub const MAX_SNAPSHOT_NODES_MIN: u32 = 50;
pub const MAX_SNAPSHOT_NODES_MAX: u32 = 1000;
pub const MAX_SNAPSHOT_DEPTH_MIN: u32 = 4;
pub const MAX_SNAPSHOT_DEPTH_MAX: u32 = 24;
pub const MAX_MASK_PADDING_PX: u32 = 16;
pub const DEFAULT_MASK_PADDING_PX: u32 = 4;
pub const MIN_OVERRIDE_PX: i32 = 4;
pub const MAX_OVERRIDE_PX: i32 = 64;
pub const DEFAULT_OVERRIDE_PX: i32 = 16;
pub const MIN_CAPTURE_MAX_WIDTH: u32 = 640;
pub const MAX_CAPTURE_MAX_WIDTH: u32 = 1920;
pub const DEFAULT_JPEG_QUALITY: u8 = 82;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum SessionMode {
    Guide,
    Copilot,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum CaptureFormat {
    Png,
    Jpeg,
}

impl CaptureFormat {
    #[must_use]
    pub const fn as_str(self) -> &'static str {
        match self {
            Self::Png => "png",
            Self::Jpeg => "jpeg",
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ActionKind {
    Click,
    DoubleClick,
    RightClick,
    Move,
    Drag,
    Type,
    KeyCombo,
    Scroll,
    Focus,
}

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct RectI32 {
    pub x: i32,
    pub y: i32,
    pub width: i32,
    pub height: i32,
}

impl RectI32 {
    #[must_use]
    pub const fn new(x: i32, y: i32, width: i32, height: i32) -> Self {
        Self {
            x,
            y,
            width,
            height,
        }
    }

    #[must_use]
    pub const fn is_empty(self) -> bool {
        self.width <= 0 || self.height <= 0
    }

    #[must_use]
    pub fn expanded(self, padding: u32) -> Self {
        if self.is_empty() {
            return self;
        }
        let pad = i32::try_from(padding).unwrap_or(i32::MAX);
        let double_pad = pad.saturating_mul(2);
        Self {
            x: self.x.saturating_sub(pad),
            y: self.y.saturating_sub(pad),
            width: self.width.saturating_add(double_pad),
            height: self.height.saturating_add(double_pad),
        }
    }

    #[must_use]
    pub fn contains_point(self, px: i32, py: i32) -> bool {
        if self.is_empty() {
            return false;
        }
        let max_x = self.x.saturating_add(self.width);
        let max_y = self.y.saturating_add(self.height);
        px >= self.x && px < max_x && py >= self.y && py < max_y
    }
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct PermissionStep {
    pub permission: String,
    pub title: String,
    pub description: String,
    pub granted: bool,
    pub settings_target: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct OsPermissionStatus {
    pub os: String,
    pub accessibility_granted: bool,
    pub screen_recording_granted: bool,
    pub input_monitoring_granted: bool,
    pub screen_unlocked: bool,
    pub overlay_exclusion_supported: bool,
    pub physical_mouse_hook_supported: bool,
    pub remediation_steps: Vec<PermissionStep>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RunningApp {
    pub app_id: String,
    pub display_name: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SessionStartConfig {
    pub session_id: String,
    pub mode: SessionMode,
    pub allowed_apps: Vec<String>,
    #[serde(default)]
    pub sensitive_apps: Vec<String>,
    #[serde(default = "default_true")]
    pub builtin_denylist_enabled: bool,
    #[serde(default = "default_mask_padding")]
    pub mask_padding_px: u32,
    #[serde(default = "default_panic_hotkey")]
    pub panic_hotkey: String,
    #[serde(default = "default_override_px")]
    pub physical_override_px: i32,
}

const fn default_true() -> bool {
    true
}

const fn default_mask_padding() -> u32 {
    DEFAULT_MASK_PADDING_PX
}

fn default_panic_hotkey() -> String {
    "Ctrl+Alt+Esc".to_string()
}

const fn default_override_px() -> i32 {
    DEFAULT_OVERRIDE_PX
}

impl SessionStartConfig {
    pub fn validate(&self) -> Result<(), AstralError> {
        let session_id = self.session_id.trim();
        if session_id.is_empty() || session_id.len() > 128 {
            return Err(AstralError::invalid_argument(
                "session_id must be between 1 and 128 bytes",
            ));
        }
        if self.allowed_apps.is_empty() || self.allowed_apps.iter().any(|app| app.trim().is_empty())
        {
            return Err(AstralError::invalid_argument(
                "allowed_apps must contain at least one non-empty app id",
            ));
        }
        if self
            .sensitive_apps
            .iter()
            .any(|app| app.trim().is_empty() || app.contains('*'))
        {
            return Err(AstralError::invalid_argument(
                "sensitive_apps entries must be non-empty and must not contain wildcards",
            ));
        }
        if self.mask_padding_px > MAX_MASK_PADDING_PX {
            return Err(AstralError::invalid_argument(
                "mask_padding_px must be between 0 and 16",
            ));
        }
        if !(MIN_OVERRIDE_PX..=MAX_OVERRIDE_PX).contains(&self.physical_override_px) {
            return Err(AstralError::invalid_argument(
                "physical_override_px must be between 4 and 64",
            ));
        }
        let hotkey = self.panic_hotkey.trim();
        if hotkey.is_empty() || hotkey.len() > 64 {
            return Err(AstralError::invalid_argument(
                "panic_hotkey must be between 1 and 64 bytes",
            ));
        }
        Ok(())
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct SnapshotOptions {
    #[serde(default = "default_max_nodes")]
    pub max_nodes: u32,
    #[serde(default = "default_max_depth")]
    pub max_depth: u32,
}

const fn default_max_nodes() -> u32 {
    500
}

const fn default_max_depth() -> u32 {
    16
}

impl Default for SnapshotOptions {
    fn default() -> Self {
        Self {
            max_nodes: default_max_nodes(),
            max_depth: default_max_depth(),
        }
    }
}

impl SnapshotOptions {
    pub fn validate(self) -> Result<(), AstralError> {
        if !(MAX_SNAPSHOT_NODES_MIN..=MAX_SNAPSHOT_NODES_MAX).contains(&self.max_nodes) {
            return Err(AstralError::invalid_argument(
                "max_nodes must be between 50 and 1000",
            ));
        }
        if !(MAX_SNAPSHOT_DEPTH_MIN..=MAX_SNAPSHOT_DEPTH_MAX).contains(&self.max_depth) {
            return Err(AstralError::invalid_argument(
                "max_depth must be between 4 and 24",
            ));
        }
        Ok(())
    }
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct AccessibilityNode {
    pub ref_id: String,
    pub role: String,
    pub name: String,
    pub app_id: String,
    pub window_title: String,
    pub bounds: RectI32,
    pub editable: bool,
    pub password_field: bool,
    #[serde(default)]
    pub depth: u32,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct AccessibilitySnapshot {
    pub focused_app: String,
    pub focused_ref: String,
    pub elements: Vec<AccessibilityNode>,
    pub truncated: bool,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct CaptureOptions {
    #[serde(default)]
    pub force_keyframe: bool,
    #[serde(default = "default_capture_format")]
    pub format: CaptureFormat,
    #[serde(default)]
    pub max_width: Option<u32>,
    #[serde(default)]
    pub jpeg_quality: Option<u8>,
}

const fn default_capture_format() -> CaptureFormat {
    CaptureFormat::Png
}

impl Default for CaptureOptions {
    fn default() -> Self {
        Self {
            force_keyframe: false,
            format: CaptureFormat::Png,
            max_width: None,
            jpeg_quality: None,
        }
    }
}

impl CaptureOptions {
    pub fn validate(self) -> Result<(), AstralError> {
        if let Some(max_width) = self.max_width {
            if !(MIN_CAPTURE_MAX_WIDTH..=MAX_CAPTURE_MAX_WIDTH).contains(&max_width) {
                return Err(AstralError::invalid_argument(
                    "max_width must be between 640 and 1920",
                ));
            }
        }
        if let Some(quality) = self.jpeg_quality {
            if !(10..=100).contains(&quality) {
                return Err(AstralError::invalid_argument(
                    "jpeg_quality must be between 10 and 100",
                ));
            }
        }
        Ok(())
    }
}

#[derive(Debug, Clone)]
pub struct RawBgraFrame {
    pub width: u32,
    pub height: u32,
    pub scale_factor: f32,
    pub overlay_excluded: bool,
    pub pixels_bgra: Vec<u8>,
}

impl RawBgraFrame {
    pub fn validate(&self) -> Result<(), AstralError> {
        if self.width == 0 || self.height == 0 {
            return Err(AstralError::privacy_mask_failed(
                "captured frame dimensions must be positive",
            ));
        }
        if !self.scale_factor.is_finite() || self.scale_factor <= 0.0 || self.scale_factor > 8.0 {
            return Err(AstralError::privacy_mask_failed(
                "captured frame scale_factor is out of bounds",
            ));
        }
        let expected = usize::try_from(self.width)
            .ok()
            .and_then(|w| {
                usize::try_from(self.height)
                    .ok()
                    .and_then(|h| w.checked_mul(h))
            })
            .and_then(|px| px.checked_mul(4))
            .ok_or_else(|| {
                AstralError::privacy_mask_failed("captured frame buffer size overflow")
            })?;
        if self.pixels_bgra.len() != expected {
            return Err(AstralError::privacy_mask_failed(
                "captured frame BGRA byte length does not match dimensions",
            ));
        }
        Ok(())
    }
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct CapturedFrame {
    pub seq: u64,
    pub width: u32,
    pub height: u32,
    pub scale_factor: f32,
    pub downscale_ratio: f32,
    pub changed: bool,
    pub dirty_rects: Vec<RectI32>,
    pub masked_rects: Vec<RectI32>,
    pub masked_count: u32,
    pub perceptual_hash: String,
    pub overlay_excluded: bool,
    pub format: String,
}

#[derive(Debug, Clone)]
pub struct CapturedFrameOutput {
    pub frame: CapturedFrame,
    pub image_bytes: Vec<u8>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct ActionRequest {
    pub session_id: String,
    pub action_kind: ActionKind,
    #[serde(default)]
    pub node_ref_id: String,
    #[serde(default)]
    pub x: i32,
    #[serde(default)]
    pub y: i32,
    #[serde(default)]
    pub text: String,
    #[serde(default)]
    pub key_combo: String,
    #[serde(default)]
    pub scroll_dx: i32,
    #[serde(default)]
    pub scroll_dy: i32,
}

#[derive(Clone)]
pub struct SecretInjectionRequest {
    pub session_id: String,
    pub node_ref_id: String,
    pub secret_bytes: Vec<u8>,
}

impl std::fmt::Debug for SecretInjectionRequest {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("SecretInjectionRequest")
            .field("session_id", &self.session_id)
            .field("node_ref_id", &self.node_ref_id)
            .field("secret_bytes_len", &self.secret_bytes.len())
            .finish()
    }
}

impl Drop for SecretInjectionRequest {
    fn drop(&mut self) {
        self.secret_bytes.zeroize();
    }
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct OverlayCursor {
    pub x: i32,
    pub y: i32,
    pub visible: bool,
    #[serde(default)]
    pub clicking: bool,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct OverlayHighlight {
    pub rect: RectI32,
    #[serde(default)]
    pub label: String,
    #[serde(default)]
    pub step_index: Option<u32>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct OverlayState {
    pub session_id: String,
    pub mode: SessionMode,
    pub visible: bool,
    #[serde(default)]
    pub cursor: Option<OverlayCursor>,
    #[serde(default)]
    pub highlights: Vec<OverlayHighlight>,
    #[serde(default)]
    pub banner_text: String,
    #[serde(default)]
    pub pending_approval_id: Option<String>,
    #[serde(default)]
    pub pending_approval_summary: Option<String>,
    #[serde(default)]
    pub pending_target_rect: Option<RectI32>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct PhysicalOverrideEvent {
    pub session_id: String,
    pub reason: String,
    pub detected_latency_ms: u64,
    pub timestamp_unix_ms: i64,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct OverlayUserActionEvent {
    pub session_id: String,
    pub action: String,
    #[serde(default)]
    pub approval_id: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "event_type", rename_all = "snake_case")]
pub enum DriverEvent {
    PhysicalOverride(PhysicalOverrideEvent),
    OverlayUserAction(OverlayUserActionEvent),
}
