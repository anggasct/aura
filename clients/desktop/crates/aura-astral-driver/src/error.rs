use serde::{Deserialize, Serialize};
use thiserror::Error;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum AstralErrorCode {
    InvalidArgument,
    #[serde(rename = "astral_ipc_unauthorized")]
    IpcUnauthorized,
    #[serde(rename = "astral_driver_unavailable")]
    DriverUnavailable,
    #[serde(rename = "astral_permission_denied")]
    PermissionDenied,
    #[serde(rename = "astral_device_locked")]
    DeviceLocked,
    #[serde(rename = "astral_overlay_exclusion_failed")]
    OverlayExclusionFailed,
    #[serde(rename = "astral_privacy_mask_failed")]
    PrivacyMaskFailed,
    #[serde(rename = "astral_session_not_found")]
    SessionNotFound,
    #[serde(rename = "astral_session_aborted")]
    SessionAborted,
    #[serde(rename = "astral_guide_mode_readonly")]
    GuideModeReadonly,
    #[serde(rename = "astral_not_password_field")]
    NotPasswordField,
    #[serde(rename = "astral_input_failed")]
    InputFailed,
    #[serde(rename = "astral_overlay_failed")]
    OverlayFailed,
    #[serde(rename = "astral_internal")]
    Internal,
}

impl AstralErrorCode {
    #[must_use]
    pub const fn as_str(self) -> &'static str {
        match self {
            Self::InvalidArgument => "invalid_argument",
            Self::IpcUnauthorized => "astral_ipc_unauthorized",
            Self::DriverUnavailable => "astral_driver_unavailable",
            Self::PermissionDenied => "astral_permission_denied",
            Self::DeviceLocked => "astral_device_locked",
            Self::OverlayExclusionFailed => "astral_overlay_exclusion_failed",
            Self::PrivacyMaskFailed => "astral_privacy_mask_failed",
            Self::SessionNotFound => "astral_session_not_found",
            Self::SessionAborted => "astral_session_aborted",
            Self::GuideModeReadonly => "astral_guide_mode_readonly",
            Self::NotPasswordField => "astral_not_password_field",
            Self::InputFailed => "astral_input_failed",
            Self::OverlayFailed => "astral_overlay_failed",
            Self::Internal => "astral_internal",
        }
    }
}

#[derive(Debug, Clone, Error, PartialEq, Eq)]
#[error("{message}")]
pub struct AstralError {
    code: AstralErrorCode,
    message: String,
}

impl AstralError {
    #[must_use]
    pub fn new(code: AstralErrorCode, message: impl Into<String>) -> Self {
        Self {
            code,
            message: message.into(),
        }
    }

    #[must_use]
    pub const fn code(&self) -> AstralErrorCode {
        self.code
    }

    #[must_use]
    pub fn message(&self) -> &str {
        &self.message
    }

    #[must_use]
    pub fn invalid_argument(message: impl Into<String>) -> Self {
        Self::new(AstralErrorCode::InvalidArgument, message)
    }

    #[must_use]
    pub fn permission_denied(message: impl Into<String>) -> Self {
        Self::new(AstralErrorCode::PermissionDenied, message)
    }

    #[must_use]
    pub fn device_locked(message: impl Into<String>) -> Self {
        Self::new(AstralErrorCode::DeviceLocked, message)
    }

    #[must_use]
    pub fn overlay_exclusion_failed(message: impl Into<String>) -> Self {
        Self::new(AstralErrorCode::OverlayExclusionFailed, message)
    }

    #[must_use]
    pub fn privacy_mask_failed(message: impl Into<String>) -> Self {
        Self::new(AstralErrorCode::PrivacyMaskFailed, message)
    }

    #[must_use]
    pub fn session_not_found(message: impl Into<String>) -> Self {
        Self::new(AstralErrorCode::SessionNotFound, message)
    }

    #[must_use]
    pub fn session_aborted(message: impl Into<String>) -> Self {
        Self::new(AstralErrorCode::SessionAborted, message)
    }

    #[must_use]
    pub fn guide_mode_readonly(message: impl Into<String>) -> Self {
        Self::new(AstralErrorCode::GuideModeReadonly, message)
    }

    #[must_use]
    pub fn not_password_field(message: impl Into<String>) -> Self {
        Self::new(AstralErrorCode::NotPasswordField, message)
    }

    #[must_use]
    pub fn input_failed(message: impl Into<String>) -> Self {
        Self::new(AstralErrorCode::InputFailed, message)
    }

    #[must_use]
    pub fn driver_unavailable(message: impl Into<String>) -> Self {
        Self::new(AstralErrorCode::DriverUnavailable, message)
    }

    #[must_use]
    pub fn overlay_failed(message: impl Into<String>) -> Self {
        Self::new(AstralErrorCode::OverlayFailed, message)
    }

    #[must_use]
    pub fn internal(message: impl Into<String>) -> Self {
        Self::new(AstralErrorCode::Internal, message)
    }
}
