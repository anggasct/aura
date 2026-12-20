use serde::Serialize;
use thiserror::Error;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum ErrorCode {
    InvalidArgument,
    KeychainUnavailable,
    KeychainNotFound,
    IdentityMismatch,
    FingerprintMismatch,
    SignatureInvalid,
    UserPresenceRequired,
    TransportFailed,
    SidecarHashMismatch,
    SidecarInvalid,
    DaemonSafeModeRequired,
    DaemonFailed,
    MeshFencingViolation,
    UpdateRejected,
    ProfileNotFound,
    CapabilityViolation,
    Internal,
}

#[derive(Debug, Error)]
#[error("{message}")]
pub struct DesktopError {
    pub code: ErrorCode,
    pub message: String,
}

#[derive(Debug, Serialize)]
struct SerializedError<'a> {
    code: ErrorCode,
    message: &'a str,
}

impl Serialize for DesktopError {
    fn serialize<S>(&self, serializer: S) -> Result<S::Ok, S::Error>
    where
        S: serde::Serializer,
    {
        SerializedError {
            code: self.code,
            message: &self.message,
        }
        .serialize(serializer)
    }
}

impl DesktopError {
    pub fn new(code: ErrorCode, message: impl Into<String>) -> Self {
        Self {
            code,
            message: message.into(),
        }
    }

    pub fn invalid_argument(message: impl Into<String>) -> Self {
        Self::new(ErrorCode::InvalidArgument, message)
    }
}
