use std::future::Future;
use std::sync::{Arc, Mutex};

use base64::engine::general_purpose::STANDARD as BASE64;
use base64::Engine;
use ed25519_dalek::{Signature, VerifyingKey};
use semver::Version;
use serde::{Deserialize, Serialize};
use url::Url;

use crate::error::{DesktopError, ErrorCode};
use crate::transport::is_small_order_ed25519;

pub const STABLE_UPDATER_ENDPOINT: &str =
    "https://github.com/anggasct/aura/releases/latest/download/latest.json";
pub const PREVIEW_UPDATER_ENDPOINT: &str =
    "https://github.com/anggasct/aura/releases/download/desktop-latest/latest.json";
pub const UPDATE_PROGRESS_EVENT: &str = "aura://update-progress";

const UPDATE_MANIFEST_DOMAIN: &str = "aura-desktop-update-v1";
const TAURI_CONFIG_JSON: &str = include_str!("../tauri.conf.json");
const GITHUB_RELEASE_DOWNLOAD_PREFIX: &str = "/anggasct/aura/releases/download/";

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum UpdateChannel {
    #[default]
    Stable,
    Preview,
}

impl UpdateChannel {
    pub fn parse(raw: Option<&str>) -> Result<Self, DesktopError> {
        match raw.map(str::trim) {
            None | Some("") => Ok(Self::Stable),
            Some(value) if value.eq_ignore_ascii_case("stable") => Ok(Self::Stable),
            Some(value) if value.eq_ignore_ascii_case("preview") => Ok(Self::Preview),
            Some(_) => Err(DesktopError::new(
                ErrorCode::UpdateRejected,
                "unsupported update channel; expected stable or preview",
            )),
        }
    }

    pub fn endpoint_url(self) -> &'static str {
        match self {
            Self::Stable => STABLE_UPDATER_ENDPOINT,
            Self::Preview => PREVIEW_UPDATER_ENDPOINT,
        }
    }

    pub fn as_str(self) -> &'static str {
        match self {
            Self::Stable => "stable",
            Self::Preview => "preview",
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum UpdateProgressPhase {
    Downloading,
    Installing,
    StoppingSidecar,
    Restarting,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct UpdateProgressEvent {
    pub downloaded_bytes: u64,
    pub total_bytes: Option<u64>,
    pub phase: UpdateProgressPhase,
}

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
    #[serde(default)]
    pub channel: UpdateChannel,
    pub verified: bool,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct UpdateInstallResult {
    pub version: String,
    pub url: String,
    pub installed: bool,
}

#[derive(Debug, Deserialize)]
struct TauriUpdaterPluginConfig {
    #[serde(default)]
    endpoints: Vec<String>,
    pubkey: String,
}

#[derive(Debug, Deserialize)]
struct TauriPluginsConfig {
    updater: TauriUpdaterPluginConfig,
}

#[derive(Debug, Deserialize)]
struct TauriConfigEnvelope {
    plugins: TauriPluginsConfig,
}

pub fn embedded_tauri_config_json() -> &'static str {
    TAURI_CONFIG_JSON
}

pub fn extract_updater_pubkey_b64_from_config(raw_json: &str) -> Result<String, DesktopError> {
    let doc: TauriConfigEnvelope = serde_json::from_str(raw_json).map_err(|_| {
        DesktopError::new(
            ErrorCode::UpdateRejected,
            "embedded tauri.conf.json updater configuration is malformed",
        )
    })?;
    let key = doc.plugins.updater.pubkey.trim();
    if key.is_empty() {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "embedded tauri.conf.json updater pubkey is empty",
        ));
    }
    Ok(key.to_string())
}

pub fn extract_updater_endpoints_from_config(raw_json: &str) -> Result<Vec<String>, DesktopError> {
    let doc: TauriConfigEnvelope = serde_json::from_str(raw_json).map_err(|_| {
        DesktopError::new(
            ErrorCode::UpdateRejected,
            "embedded tauri.conf.json updater configuration is malformed",
        )
    })?;
    if doc.plugins.updater.endpoints.is_empty() {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "embedded tauri.conf.json updater endpoints are empty",
        ));
    }
    Ok(doc.plugins.updater.endpoints)
}

pub fn pinned_updater_pubkey_b64() -> Result<String, DesktopError> {
    extract_updater_pubkey_b64_from_config(TAURI_CONFIG_JSON)
}

pub fn pinned_updater_pubkey() -> Result<[u8; 32], DesktopError> {
    let b64 = pinned_updater_pubkey_b64()?;
    parse_minisign_pubkey(&b64)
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

pub fn validate_pinned_endpoint_url(raw: &str) -> Result<Url, DesktopError> {
    let normalized = validate_https_update_url(raw)?;
    if normalized != STABLE_UPDATER_ENDPOINT && normalized != PREVIEW_UPDATER_ENDPOINT {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "updater endpoint is not a pinned release manifest URL",
        ));
    }
    Url::parse(&normalized)
        .map_err(|_| DesktopError::new(ErrorCode::UpdateRejected, "update URL is malformed"))
}

pub fn validate_pinned_download_url(raw: &str) -> Result<String, DesktopError> {
    let normalized = validate_https_update_url(raw)?;
    let parsed = Url::parse(&normalized)
        .map_err(|_| DesktopError::new(ErrorCode::UpdateRejected, "update URL is malformed"))?;
    if parsed.port().is_some_and(|p| p != 443) {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "update download URL must not use a non-standard port",
        ));
    }
    let host = parsed.host_str().unwrap_or_default().to_ascii_lowercase();
    let allowed = match host.as_str() {
        "github.com" => {
            let path = parsed.path();
            path.starts_with(GITHUB_RELEASE_DOWNLOAD_PREFIX)
                && path.len() > GITHUB_RELEASE_DOWNLOAD_PREFIX.len()
                && !path.ends_with('/')
        }
        "objects.githubusercontent.com"
        | "release-assets.githubusercontent.com"
        | "github-releases.githubusercontent.com" => parsed.path().len() > 1,
        _ => false,
    };
    if !allowed {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "update download URL is not a pinned GitHub release asset",
        ));
    }
    Ok(normalized)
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
        channel: UpdateChannel::Stable,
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

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DownloadedUpdatePayload {
    pub bytes: Vec<u8>,
    pub downloaded_bytes: u64,
    pub total_bytes: Option<u64>,
}

pub async fn run_staged_install_with_restore<T, MatchFn, InstallFn, InstallFut, R>(
    slot: &tokio::sync::Mutex<Option<Arc<T>>>,
    validate_staged: MatchFn,
    install_fn: InstallFn,
) -> Result<R, DesktopError>
where
    MatchFn: FnOnce(&T) -> Result<(), DesktopError>,
    InstallFn: FnOnce(Arc<T>) -> InstallFut,
    InstallFut: Future<Output = Result<R, DesktopError>>,
{
    let staged = {
        let mut guard = slot.lock().await;
        if let Some(entry) = guard.as_ref() {
            validate_staged(entry.as_ref())?;
        }
        guard.take()
    };
    let Some(staged) = staged else {
        return Err(DesktopError::new(
            ErrorCode::UpdateRejected,
            "no verified update staged for installation",
        ));
    };
    match install_fn(Arc::clone(&staged)).await {
        Ok(result) => Ok(result),
        Err(err) => {
            let mut guard = slot.lock().await;
            if guard.is_none() {
                *guard = Some(staged);
            }
            Err(err)
        }
    }
}

pub async fn execute_verified_install_sequence<
    DownloadFut,
    StopFut,
    InstallFut,
    DownloadFn,
    EmitFn,
    StopFn,
    InstallFn,
    RestartFn,
>(
    confirmed_by_operator: bool,
    staged: Option<VerifiedUpdate>,
    download_and_verify: DownloadFn,
    mut emit_progress: EmitFn,
    stop_sidecar: StopFn,
    install_verified: InstallFn,
    restart_app: RestartFn,
) -> Result<UpdateInstallResult, DesktopError>
where
    DownloadFut: Future<Output = Result<DownloadedUpdatePayload, DesktopError>>,
    StopFut: Future<Output = Result<(), DesktopError>>,
    InstallFut: Future<Output = Result<(), DesktopError>>,
    DownloadFn: FnOnce() -> DownloadFut,
    EmitFn: FnMut(UpdateProgressEvent),
    StopFn: FnOnce() -> StopFut,
    InstallFn: FnOnce(Vec<u8>) -> InstallFut,
    RestartFn: FnOnce(),
{
    if !confirmed_by_operator {
        return Err(DesktopError::new(
            ErrorCode::UserPresenceRequired,
            "explicit operator confirmation is required before installing an update",
        ));
    }
    let update = staged.ok_or_else(|| {
        DesktopError::new(
            ErrorCode::UpdateRejected,
            "no verified update staged for installation",
        )
    })?;
    let payload = download_and_verify().await?;
    emit_progress(UpdateProgressEvent {
        downloaded_bytes: payload.downloaded_bytes,
        total_bytes: payload.total_bytes,
        phase: UpdateProgressPhase::StoppingSidecar,
    });
    stop_sidecar().await?;
    emit_progress(UpdateProgressEvent {
        downloaded_bytes: payload.downloaded_bytes,
        total_bytes: payload.total_bytes,
        phase: UpdateProgressPhase::Installing,
    });
    install_verified(payload.bytes).await?;
    emit_progress(UpdateProgressEvent {
        downloaded_bytes: payload.downloaded_bytes,
        total_bytes: payload.total_bytes,
        phase: UpdateProgressPhase::Restarting,
    });
    restart_app();
    Ok(UpdateInstallResult {
        version: update.version,
        url: update.url,
        installed: true,
    })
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

    pub fn pinned_pubkey(&self) -> &[u8; 32] {
        &self.pinned_pubkey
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

#[cfg(test)]
mod tests {
    use std::sync::atomic::{AtomicBool, Ordering};

    use super::*;

    const TEST_ASSET_URL: &str =
        "https://github.com/anggasct/aura/releases/download/v0.2.0/aura.AppImage";

    #[test]
    fn embedded_tauri_config_provides_single_source_pubkey_and_pinned_endpoint() {
        let raw_json = embedded_tauri_config_json();
        let config_value: serde_json::Value = serde_json::from_str(raw_json).unwrap();
        let expected_pubkey = config_value["plugins"]["updater"]["pubkey"]
            .as_str()
            .unwrap()
            .trim();
        let extracted_pubkey = pinned_updater_pubkey_b64().unwrap();
        assert_eq!(extracted_pubkey, expected_pubkey);

        let parsed_from_helper = pinned_updater_pubkey().unwrap();
        let parsed_direct = parse_minisign_pubkey(expected_pubkey).unwrap();
        assert_eq!(parsed_from_helper, parsed_direct);

        let endpoints = extract_updater_endpoints_from_config(raw_json).unwrap();
        assert_eq!(endpoints, vec![STABLE_UPDATER_ENDPOINT.to_string()]);
        for ep in &endpoints {
            let validated = validate_pinned_endpoint_url(ep).unwrap();
            assert_eq!(validated.as_str(), STABLE_UPDATER_ENDPOINT);
        }
    }

    #[test]
    fn update_channel_pins_endpoints_and_rejects_arbitrary_values() {
        assert_eq!(UpdateChannel::parse(None).unwrap(), UpdateChannel::Stable);
        let empty = UpdateChannel::parse(Some("")).unwrap();
        assert_eq!(empty, UpdateChannel::Stable);
        let stable = UpdateChannel::parse(Some("stable")).unwrap();
        assert_eq!(stable, UpdateChannel::Stable);
        let preview = UpdateChannel::parse(Some("PREVIEW")).unwrap();
        assert_eq!(preview, UpdateChannel::Preview);
        assert_eq!(stable.endpoint_url(), STABLE_UPDATER_ENDPOINT);
        assert_eq!(preview.endpoint_url(), PREVIEW_UPDATER_ENDPOINT);
        assert_eq!(stable.as_str(), "stable");
        assert_eq!(preview.as_str(), "preview");

        for bad in [
            "nightly",
            "https://evil.example/latest.json",
            "http://github.com/anggasct/aura/releases/latest/download/latest.json",
        ] {
            let err = UpdateChannel::parse(Some(bad)).unwrap_err();
            assert_eq!(err.code, ErrorCode::UpdateRejected);
        }
    }

    #[test]
    fn pinned_endpoint_and_download_validators_fail_closed() {
        assert!(validate_pinned_endpoint_url(STABLE_UPDATER_ENDPOINT).is_ok());
        assert!(validate_pinned_endpoint_url(PREVIEW_UPDATER_ENDPOINT).is_ok());

        for bad_endpoint in [
            "http://github.com/anggasct/aura/releases/latest/download/latest.json",
            "https://releases.aura.kirana.dev/desktop/latest.json",
            "https://github.com/attacker/aura/releases/latest/download/latest.json",
            "https://user:pass@github.com/anggasct/aura/releases/latest/download/latest.json",
        ] {
            let err = validate_pinned_endpoint_url(bad_endpoint).unwrap_err();
            assert_eq!(err.code, ErrorCode::UpdateRejected);
        }

        for ok_download in [
            TEST_ASSET_URL,
            "https://objects.githubusercontent.com/github-production-release-asset/a.tar.gz",
            "https://release-assets.githubusercontent.com/release-asset-123/setup.exe",
        ] {
            assert!(validate_pinned_download_url(ok_download).is_ok());
        }

        for bad_download in [
            "http://github.com/anggasct/aura/releases/download/v0.2.0/aura.AppImage",
            "https://github.com:8443/anggasct/aura/releases/download/v0.2.0/aura.AppImage",
            "https://evil.example/aura-desktop-linux-x64.AppImage",
            "https://github.com/other/repo/releases/download/v0.2.0/asset.exe",
            "https://github.com/anggasct/aura/releases/download/",
        ] {
            let err = validate_pinned_download_url(bad_download).unwrap_err();
            assert_eq!(err.code, ErrorCode::UpdateRejected);
        }
    }

    #[test]
    fn version_check_enforces_strict_monotonicity() {
        assert!(ensure_strictly_newer_version("0.2.0", "0.1.0").is_ok());
        assert!(ensure_strictly_newer_version("v0.2.0", "0.1.0").is_ok());
        assert!(ensure_strictly_newer_version("0.1.1-preview.1", "0.1.0").is_ok());

        for rejected in ["0.1.0", "0.0.9", "not-a-semver", ""] {
            let err = ensure_strictly_newer_version(rejected, "0.1.0").unwrap_err();
            assert_eq!(err.code, ErrorCode::UpdateRejected);
        }
    }

    #[tokio::test]
    async fn install_sequence_stops_sidecar_before_install_and_restart_with_ordered_progress() {
        let events = Arc::new(Mutex::new(Vec::<String>::new()));
        let progress = Arc::new(Mutex::new(Vec::<UpdateProgressEvent>::new()));

        let staged = VerifiedUpdate {
            version: "0.2.0".to_string(),
            url: TEST_ASSET_URL.to_string(),
            pub_date: "2026-12-21T00:00:00Z".to_string(),
            notes: "Signed release".to_string(),
            channel: UpdateChannel::Stable,
            verified: true,
        };

        let unconfirmed_err = execute_verified_install_sequence(
            false,
            Some(staged.clone()),
            || async {
                Ok(DownloadedUpdatePayload {
                    bytes: Vec::new(),
                    downloaded_bytes: 0,
                    total_bytes: None,
                })
            },
            |_| {},
            || async { Ok(()) },
            |_| async { Ok(()) },
            || {},
        )
        .await
        .unwrap_err();
        assert_eq!(unconfirmed_err.code, ErrorCode::UserPresenceRequired);

        let missing_err = execute_verified_install_sequence(
            true,
            None,
            || async {
                Ok(DownloadedUpdatePayload {
                    bytes: Vec::new(),
                    downloaded_bytes: 0,
                    total_bytes: None,
                })
            },
            |_| {},
            || async { Ok(()) },
            |_| async { Ok(()) },
            || {},
        )
        .await
        .unwrap_err();
        assert_eq!(missing_err.code, ErrorCode::UpdateRejected);

        let e_dl = Arc::clone(&events);
        let e_emit = Arc::clone(&events);
        let p_emit = Arc::clone(&progress);
        let e_stop = Arc::clone(&events);
        let e_install = Arc::clone(&events);
        let e_restart = Arc::clone(&events);

        let result = execute_verified_install_sequence(
            true,
            Some(staged),
            move || async move {
                e_dl.lock().unwrap().push("download_and_verify".to_string());
                Ok(DownloadedUpdatePayload {
                    bytes: vec![1, 2, 3, 4],
                    downloaded_bytes: 4096,
                    total_bytes: Some(4096),
                })
            },
            move |evt| {
                e_emit.lock().unwrap().push(format!("emit:{:?}", evt.phase));
                p_emit.lock().unwrap().push(evt);
            },
            move || async move {
                e_stop.lock().unwrap().push("stop_sidecar".to_string());
                Ok(())
            },
            move |bytes| async move {
                assert_eq!(bytes, vec![1, 2, 3, 4]);
                e_install
                    .lock()
                    .unwrap()
                    .push("install_verified".to_string());
                Ok(())
            },
            move || {
                e_restart.lock().unwrap().push("restart_app".to_string());
            },
        )
        .await
        .unwrap();

        assert!(result.installed);
        assert_eq!(result.version, "0.2.0");
        assert_eq!(
            *events.lock().unwrap(),
            vec![
                "download_and_verify",
                "emit:StoppingSidecar",
                "stop_sidecar",
                "emit:Installing",
                "install_verified",
                "emit:Restarting",
                "restart_app",
            ]
        );
        let recorded = progress.lock().unwrap();
        assert_eq!(recorded.len(), 3);
        assert_eq!(recorded[0].downloaded_bytes, 4096);
        assert_eq!(recorded[0].total_bytes, Some(4096));
        assert_eq!(recorded[0].phase, UpdateProgressPhase::StoppingSidecar);
        assert_eq!(recorded[1].phase, UpdateProgressPhase::Installing);
        assert_eq!(recorded[2].phase, UpdateProgressPhase::Restarting);
    }

    #[tokio::test]
    async fn install_sequence_aborts_install_and_restart_if_sidecar_stop_fails() {
        let installed = Arc::new(AtomicBool::new(false));
        let installed_flag = Arc::clone(&installed);
        let restarted = Arc::new(AtomicBool::new(false));
        let restarted_flag = Arc::clone(&restarted);
        let staged = VerifiedUpdate {
            version: "0.2.0".to_string(),
            url: TEST_ASSET_URL.to_string(),
            pub_date: "2026-12-21T00:00:00Z".to_string(),
            notes: String::new(),
            channel: UpdateChannel::Preview,
            verified: true,
        };

        let err = execute_verified_install_sequence(
            true,
            Some(staged),
            || async {
                Ok(DownloadedUpdatePayload {
                    bytes: vec![9, 9],
                    downloaded_bytes: 1024,
                    total_bytes: Some(1024),
                })
            },
            |_| {},
            || async { Err(DesktopError::new(ErrorCode::DaemonFailed, "stop failed")) },
            move |_| {
                installed_flag.store(true, Ordering::SeqCst);
                async { Ok(()) }
            },
            move || {
                restarted_flag.store(true, Ordering::SeqCst);
            },
        )
        .await
        .unwrap_err();
        assert_eq!(err.code, ErrorCode::DaemonFailed);
        assert!(!installed.load(Ordering::SeqCst));
        assert!(!restarted.load(Ordering::SeqCst));
    }

    #[tokio::test]
    async fn staged_install_restores_staged_update_on_transient_download_failure_for_retry() {
        let staged = VerifiedUpdate {
            version: "0.2.0".to_string(),
            url: TEST_ASSET_URL.to_string(),
            pub_date: "2026-12-21T00:00:00Z".to_string(),
            notes: "Signed release".to_string(),
            channel: UpdateChannel::Stable,
            verified: true,
        };
        let slot = tokio::sync::Mutex::new(Some(Arc::new(staged.clone())));

        let mismatch_err = run_staged_install_with_restore(
            &slot,
            |entry| {
                if entry.channel != UpdateChannel::Preview {
                    return Err(DesktopError::new(
                        ErrorCode::UpdateRejected,
                        "staged update does not match requested release channel",
                    ));
                }
                Ok(())
            },
            |_| async { Ok(()) },
        )
        .await
        .unwrap_err();
        assert_eq!(mismatch_err.code, ErrorCode::UpdateRejected);
        assert!(slot.lock().await.is_some());

        let first_err = run_staged_install_with_restore(
            &slot,
            |_| Ok(()),
            |entry| async move {
                execute_verified_install_sequence(
                    true,
                    Some(entry.as_ref().clone()),
                    || async {
                        Err(DesktopError::new(
                            ErrorCode::UpdateRejected,
                            "transient network reset",
                        ))
                    },
                    |_| {},
                    || async { Ok(()) },
                    |_| async { Ok(()) },
                    || {},
                )
                .await
            },
        )
        .await
        .unwrap_err();
        assert_eq!(first_err.code, ErrorCode::UpdateRejected);
        assert_eq!(slot.lock().await.as_deref(), Some(&staged));

        let retried = run_staged_install_with_restore(
            &slot,
            |_| Ok(()),
            |entry| async move {
                execute_verified_install_sequence(
                    true,
                    Some(entry.as_ref().clone()),
                    || async {
                        Ok(DownloadedUpdatePayload {
                            bytes: vec![7, 8],
                            downloaded_bytes: 2048,
                            total_bytes: Some(2048),
                        })
                    },
                    |_| {},
                    || async { Ok(()) },
                    |_| async { Ok(()) },
                    || {},
                )
                .await
            },
        )
        .await
        .unwrap();
        assert!(retried.installed);
        assert_eq!(retried.version, "0.2.0");
        assert!(slot.lock().await.is_none());
    }
}
