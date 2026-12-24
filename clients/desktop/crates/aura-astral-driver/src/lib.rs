pub mod differ;
pub mod driver;
pub mod error;
pub mod fake;
pub mod ipc;
pub mod mask;
pub mod model;
pub mod os;
pub mod override_gate;

pub use driver::{AstralOsDriver, AstralRuntime, OverrideEventSink};
pub use error::{AstralError, AstralErrorCode};
pub use fake::FakeAstralDriver;
pub use mask::PrivacyShield;
pub use model::{
    AccessibilityNode, AccessibilitySnapshot, ActionKind, ActionRequest, CaptureFormat,
    CaptureOptions, CapturedFrame, CapturedFrameOutput, DriverEvent, OsPermissionStatus,
    OverlayCursor, OverlayHighlight, OverlayState, OverlayUserActionEvent, PermissionStep,
    PhysicalOverrideEvent, RawBgraFrame, RectI32, RunningApp, SecretInjectionRequest, SessionMode,
    SessionStartConfig, SnapshotOptions, AURA_SYNTHETIC_EVENT_TAG, DEFAULT_MASK_PADDING_PX,
    DEFAULT_OVERRIDE_PX, MAX_CAPTURE_MAX_WIDTH, MAX_MASK_PADDING_PX, MAX_OVERRIDE_PX,
    MAX_SNAPSHOT_DEPTH_MAX, MAX_SNAPSHOT_DEPTH_MIN, MAX_SNAPSHOT_NODES_MAX, MAX_SNAPSHOT_NODES_MIN,
    MIN_CAPTURE_MAX_WIDTH, MIN_OVERRIDE_PX,
};
pub use os::default_os_driver;
pub use override_gate::PhysicalOverrideGate;
