use std::sync::Mutex;

use base64::engine::general_purpose::STANDARD as BASE64;
use base64::Engine;
use ed25519_dalek::{Signature, VerifyingKey};
use semver::Version;
use serde::{Deserialize, Serialize};
use url::Url;

use crate::error::{DesktopError, ErrorCode};
use crate::transport::is_small_order_ed25519;

const UPDATE_MANIFEST_DOMAIN: &str = "aura-desktop-update-v1";

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct UpdateManifest {
    pub version: String,
    pub url: String,
    pub pub_date: String,
    #[serde(default)]
    pub notes: String,
    pub signature_b64: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct VerifiedUpdate {
    pub version: String,
    pub url: String,
    pub pub_date: String,
    pub notes: String,
    pub verified: bool,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct UpdateInstallResult {
    pub version: String,
    pub url: String,
    pub installed: bool,
}

pub fn validate_https_update_url(raw: &str) -> Result<String, DesktopError> {
    let trimmed = raw.trim();
    let parsed = Url::parse(trimmed)
        .map_err(|_| DesktopError::new(ErrorCode::UpdateRejected, "update URL is malformed"))?;
    if !parsed.scheme().eq_ignore_ascii_case("https") {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "updater endpoints and artifacts must use HTTPS exclusively",
        ));
    }
    if !parsed.username().is_empty() || parsed.password().is_some() {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "update URL must not contain credentials",
        ));
    }
    if parsed.host_str().is_none() {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "update URL must include a host",
        ));
    }
    Ok(parsed.to_string())
}

pub fn ensure_strictly_newer_version(
    candidate: &str,
    current: &str,
) -> Result<Version, DesktopError> {
    let next = Version::parse(candidate.trim().trim_start_matches('v')).map_err(|_| {
        DesktopError::new(
            ErrorCode::UpdateRejected,
            "update manifest version is not valid semver",
        )
    })?;
    let curr = Version::parse(current.trim().trim_start_matches('v')).map_err(|_| {
        DesktopError::new(
            ErrorCode::UpdateRejected,
            "current desktop version is not valid semver",
        )
    })?;
    if next <= curr {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "update version must be strictly greater than current version",
        ));
    }
    Ok(next)
}

pub fn build_update_manifest_payload(
    version: &str,
    url: &str,
    pub_date: &str,
) -> Result<Vec<u8>, DesktopError> {
    if version.trim().is_empty()
        || url.trim().is_empty()
        || pub_date.trim().is_empty()
        || version.contains('\0')
        || url.contains('\0')
        || pub_date.contains('\0')
    {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "update manifest fields are incomplete or invalid",
        ));
    }
    let mut out = Vec::with_capacity(
        UPDATE_MANIFEST_DOMAIN.len() + 3 + version.len() + url.len() + pub_date.len(),
    );
    out.extend_from_slice(UPDATE_MANIFEST_DOMAIN.as_bytes());
    out.push(0);
    out.extend_from_slice(version.as_bytes());
    out.push(0);
    out.extend_from_slice(url.as_bytes());
    out.push(0);
    out.extend_from_slice(pub_date.as_bytes());
    Ok(out)
}

pub fn verify_update_manifest(
    manifest: &UpdateManifest,
    pinned_pubkey: &[u8; 32],
    current_version: &str,
) -> Result<VerifiedUpdate, DesktopError> {
    let url = validate_https_update_url(&manifest.url)?;
    let _ = ensure_strictly_newer_version(&manifest.version, current_version)?;
    if is_small_order_ed25519(pinned_pubkey) {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "pinned updater Ed25519 public key is a small-order point",
        ));
    }
    let verifying_key = VerifyingKey::from_bytes(pinned_pubkey).map_err(|_| {
        DesktopError::new(
            ErrorCode::UpdateRejected,
            "pinned updater Ed25519 public key is invalid",
        )
    })?;
    let sig_bytes = BASE64.decode(manifest.signature_b64.trim()).map_err(|_| {
        DesktopError::new(
            ErrorCode::UpdateRejected,
            "update manifest signature encoding is invalid",
        )
    })?;
    let sig_arr: [u8; 64] = sig_bytes.as_slice().try_into().map_err(|_| {
        DesktopError::new(
            ErrorCode::UpdateRejected,
            "update manifest signature must be 64 bytes",
        )
    })?;
    let sig = Signature::from_bytes(&sig_arr);
    let payload = build_update_manifest_payload(&manifest.version, &url, &manifest.pub_date)?;
    verifying_key.verify_strict(&payload, &sig).map_err(|_| {
        DesktopError::new(
            ErrorCode::UpdateRejected,
            "update manifest Ed25519 signature verification failed",
        )
    })?;
    Ok(VerifiedUpdate {
        version: manifest.version.clone(),
        url,
        pub_date: manifest.pub_date.clone(),
        notes: manifest.notes.clone(),
        verified: true,
    })
}

pub fn parse_minisign_pubkey(minisign_b64: &str) -> Result<[u8; 32], DesktopError> {
    let decoded = BASE64.decode(minisign_b64.trim()).map_err(|_| {
        DesktopError::new(
            ErrorCode::UpdateRejected,
            "minisign public key is not valid base64",
        )
    })?;
    let text = String::from_utf8(decoded).map_err(|_| {
        DesktopError::new(
            ErrorCode::UpdateRejected,
            "minisign public key payload is not UTF-8",
        )
    })?;
    let key_line = text
        .lines()
        .nth(1)
        .map(str::trim)
        .filter(|l| !l.is_empty())
        .ok_or_else(|| {
            DesktopError::new(
                ErrorCode::UpdateRejected,
                "minisign public key missing key line",
            )
        })?;
    let raw = BASE64.decode(key_line).map_err(|_| {
        DesktopError::new(
            ErrorCode::UpdateRejected,
            "minisign public key line is not valid base64",
        )
    })?;
    if raw.len() != 42 || &raw[0..2] != b"Ed" {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "minisign public key must be 42-byte Ed25519 Ed format",
        ));
    }
    let key: [u8; 32] = raw[10..42].try_into().map_err(|_| {
        DesktopError::new(
            ErrorCode::UpdateRejected,
            "invalid minisign Ed25519 key slice",
        )
    })?;
    if is_small_order_ed25519(&key) || VerifyingKey::from_bytes(&key).is_err() {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "minisign Ed25519 public key is invalid or small-order",
        ));
    }
    Ok(key)
}

pub struct UpdaterService {
    pinned_pubkey: [u8; 32],
    current_version: String,
    staged: Mutex<Option<VerifiedUpdate>>,
}

impl UpdaterService {
    pub fn new(pinned_pubkey: [u8; 32], current_version: impl Into<String>) -> Self {
        Self {
            pinned_pubkey,
            current_version: current_version.into(),
            staged: Mutex::new(None),
        }
    }

    pub fn current_version(&self) -> &str {
        &self.current_version
    }

    pub fn stage_verified_manifest(
        &self,
        manifest: &UpdateManifest,
    ) -> Result<VerifiedUpdate, DesktopError> {
        let verified =
            verify_update_manifest(manifest, &self.pinned_pubkey, &self.current_version)?;
        let mut guard = self
            .staged
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "updater lock poisoned"))?;
        *guard = Some(verified.clone());
        Ok(verified)
    }

    pub fn install_staged(
        &self,
        confirmed_by_operator: bool,
    ) -> Result<UpdateInstallResult, DesktopError> {
        if !confirmed_by_operator {
            return Err(DesktopError::new(
                ErrorCode::UserPresenceRequired,
                "explicit operator confirmation is required before installing an update",
            ));
        }
        let mut guard = self
            .staged
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "updater lock poisoned"))?;
        let update = guard.take().ok_or_else(|| {
            DesktopError::new(
                ErrorCode::UpdateRejected,
                "no verified update staged for installation",
            )
        })?;
        Ok(UpdateInstallResult {
            version: update.version,
            url: update.url,
            installed: true,
        })
    }
}

#[derive(Debug, Deserialize)]
struct CapabilityDoc {
    permissions: Vec<serde_json::Value>,
}

pub fn audit_capabilities_json(raw_json: &str) -> Result<Vec<String>, DesktopError> {
    let doc: CapabilityDoc = serde_json::from_str(raw_json).map_err(|_| {
        DesktopError::new(
            ErrorCode::CapabilityViolation,
            "capabilities JSON is malformed",
        )
    })?;
    let mut granted = Vec::with_capacity(doc.permissions.len());
    for entry in doc.permissions {
        let perm = match entry {
            serde_json::Value::String(s) => s,
            serde_json::Value::Object(map) => map
                .get("identifier")
                .and_then(|v| v.as_str())
                .unwrap_or("")
                .to_string(),
            _ => {
                return Err(DesktopError::new(
                    ErrorCode::CapabilityViolation,
                    "unsupported capability entry format",
                ))
            }
        };
        let lower = perm.to_ascii_lowercase();
        if lower.is_empty()
            || lower.contains('*')
            || lower.starts_with("shell:")
            || lower.starts_with("fs:")
            || lower.starts_with("http:")
        {
            return Err(DesktopError::new(
                ErrorCode::CapabilityViolation,
                format!("forbidden capability permission detected: {perm}"),
            ));
        }
        granted.push(perm);
    }
    Ok(granted)
}
