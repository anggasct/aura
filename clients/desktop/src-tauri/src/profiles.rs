use std::fs::{self, OpenOptions};
use std::io::Write;
use std::net::IpAddr;
use std::path::{Path, PathBuf};
use std::sync::Mutex;

use chrono::Utc;
use serde::{Deserialize, Serialize};
use url::Url;

use crate::error::{DesktopError, ErrorCode};
use crate::keychain::{is_valid_fingerprint, validate_profile_id, KeychainService};

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ConnectionMode {
    Local,
    Remote,
    Hybrid,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct DesktopProfile {
    pub id: String,
    pub name: String,
    pub mode: ConnectionMode,
    pub base_url: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub workspace_path: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub mesh_remote_url: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub device_id: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub pinned_fingerprint: Option<String>,
    pub created_at: String,
    pub updated_at: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct ProfileUpsertInput {
    pub id: String,
    pub name: String,
    pub mode: ConnectionMode,
    pub base_url: String,
    #[serde(default)]
    pub workspace_path: Option<String>,
    #[serde(default)]
    pub mesh_remote_url: Option<String>,
    #[serde(default)]
    pub device_id: Option<String>,
    #[serde(default)]
    pub pinned_fingerprint: Option<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
struct PersistedProfiles {
    active_profile_id: Option<String>,
    profiles: Vec<DesktopProfile>,
}

#[derive(Debug, Clone, Serialize)]
pub struct ProfilesSnapshot {
    pub active_profile_id: Option<String>,
    pub profiles: Vec<DesktopProfile>,
}

pub struct ProfileStore {
    path: PathBuf,
    state: Mutex<PersistedProfiles>,
}

impl ProfileStore {
    pub fn open(config_dir: &Path) -> Result<Self, DesktopError> {
        fs::create_dir_all(config_dir).map_err(|_| {
            DesktopError::new(
                ErrorCode::Internal,
                "failed to create desktop config directory",
            )
        })?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let _ = fs::set_permissions(config_dir, fs::Permissions::from_mode(0o700));
        }
        let path = config_dir.join("profiles.json");
        let persisted = if path.exists() {
            let raw = fs::read_to_string(&path).map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "failed to read profiles.json")
            })?;
            serde_json::from_str(&raw)
                .map_err(|_| DesktopError::new(ErrorCode::Internal, "profiles.json is malformed"))?
        } else {
            PersistedProfiles::default()
        };
        Ok(Self {
            path,
            state: Mutex::new(persisted),
        })
    }

    pub fn list(&self) -> Result<ProfilesSnapshot, DesktopError> {
        let guard = self
            .state
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "profile store lock poisoned"))?;
        Ok(ProfilesSnapshot {
            active_profile_id: guard.active_profile_id.clone(),
            profiles: guard.profiles.clone(),
        })
    }

    pub fn get(&self, profile_id: &str) -> Result<DesktopProfile, DesktopError> {
        let guard = self
            .state
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "profile store lock poisoned"))?;
        guard
            .profiles
            .iter()
            .find(|p| p.id == profile_id)
            .cloned()
            .ok_or_else(|| DesktopError::new(ErrorCode::ProfileNotFound, "profile does not exist"))
    }

    pub fn active(&self) -> Result<Option<DesktopProfile>, DesktopError> {
        let guard = self
            .state
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "profile store lock poisoned"))?;
        let Some(ref id) = guard.active_profile_id else {
            return Ok(None);
        };
        Ok(guard.profiles.iter().find(|p| &p.id == id).cloned())
    }

    pub fn upsert(&self, input: ProfileUpsertInput) -> Result<DesktopProfile, DesktopError> {
        validate_profile_id(&input.id)?;
        let name = input.name.trim();
        if name.is_empty() || name.len() > 120 {
            return Err(DesktopError::invalid_argument(
                "profile name must be 1..=120 characters",
            ));
        }
        let base_url =
            canonicalize_base_url(&input.base_url, input.mode != ConnectionMode::Remote)?;
        if matches!(input.mode, ConnectionMode::Local | ConnectionMode::Hybrid)
            && !is_loopback_url(&base_url)?
        {
            return Err(DesktopError::invalid_argument(
                "local and hybrid mode profiles must bind to a loopback base_url",
            ));
        }
        let mesh_remote_url = match (input.mode, input.mesh_remote_url) {
            (ConnectionMode::Hybrid, Some(raw)) => Some(canonicalize_base_url(&raw, false)?),
            (ConnectionMode::Hybrid, None) => {
                return Err(DesktopError::invalid_argument(
                    "hybrid mode requires mesh_remote_url",
                ));
            }
            (_, Some(raw)) if !raw.trim().is_empty() => Some(canonicalize_base_url(&raw, false)?),
            _ => None,
        };
        let pinned_fingerprint = match input.pinned_fingerprint {
            Some(fp) if !fp.trim().is_empty() => {
                let norm = fp.trim().to_ascii_lowercase();
                if !is_valid_fingerprint(&norm) {
                    return Err(DesktopError::invalid_argument(
                        "pinned_fingerprint must be sha256:<64-hex>",
                    ));
                }
                Some(norm)
            }
            _ => None,
        };

        let now = Utc::now().to_rfc3339();
        let mut guard = self
            .state
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "profile store lock poisoned"))?;
        let existing_created = guard
            .profiles
            .iter()
            .find(|p| p.id == input.id)
            .map(|p| p.created_at.clone());
        let profile = DesktopProfile {
            id: input.id.clone(),
            name: name.to_string(),
            mode: input.mode,
            base_url,
            workspace_path: input.workspace_path.filter(|p| !p.trim().is_empty()),
            mesh_remote_url,
            device_id: input.device_id.filter(|d| !d.trim().is_empty()),
            pinned_fingerprint,
            created_at: existing_created.unwrap_or_else(|| now.clone()),
            updated_at: now,
        };

        if let Some(slot) = guard.profiles.iter_mut().find(|p| p.id == profile.id) {
            *slot = profile.clone();
        } else {
            guard.profiles.push(profile.clone());
        }
        if guard.active_profile_id.is_none() {
            guard.active_profile_id = Some(profile.id.clone());
        }
        persist_atomic(&self.path, &guard)?;
        Ok(profile)
    }

    pub fn update_pairing_metadata(
        &self,
        profile_id: &str,
        device_id: &str,
        pinned_fingerprint: &str,
    ) -> Result<DesktopProfile, DesktopError> {
        let mut guard = self
            .state
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "profile store lock poisoned"))?;
        let profile = guard
            .profiles
            .iter_mut()
            .find(|p| p.id == profile_id)
            .ok_or_else(|| {
                DesktopError::new(ErrorCode::ProfileNotFound, "profile does not exist")
            })?;
        profile.device_id = Some(device_id.to_string());
        profile.pinned_fingerprint = Some(pinned_fingerprint.to_ascii_lowercase());
        profile.updated_at = Utc::now().to_rfc3339();
        let updated = profile.clone();
        persist_atomic(&self.path, &guard)?;
        Ok(updated)
    }

    pub fn switch(&self, profile_id: &str) -> Result<DesktopProfile, DesktopError> {
        let mut guard = self
            .state
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "profile store lock poisoned"))?;
        let target = guard
            .profiles
            .iter()
            .find(|p| p.id == profile_id)
            .cloned()
            .ok_or_else(|| {
                DesktopError::new(ErrorCode::ProfileNotFound, "profile does not exist")
            })?;
        guard.active_profile_id = Some(target.id.clone());
        persist_atomic(&self.path, &guard)?;
        Ok(target)
    }

    pub fn delete(
        &self,
        profile_id: &str,
        keychain: &KeychainService,
    ) -> Result<ProfilesSnapshot, DesktopError> {
        let mut guard = self
            .state
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "profile store lock poisoned"))?;
        let before = guard.profiles.len();
        guard.profiles.retain(|p| p.id != profile_id);
        if guard.profiles.len() == before {
            return Err(DesktopError::new(
                ErrorCode::ProfileNotFound,
                "profile does not exist",
            ));
        }
        if guard.active_profile_id.as_deref() == Some(profile_id) {
            guard.active_profile_id = guard.profiles.first().map(|p| p.id.clone());
        }
        keychain.purge_profile_secrets(profile_id)?;
        persist_atomic(&self.path, &guard)?;
        Ok(ProfilesSnapshot {
            active_profile_id: guard.active_profile_id.clone(),
            profiles: guard.profiles.clone(),
        })
    }
}

pub fn canonicalize_base_url(raw: &str, allow_loopback_http: bool) -> Result<String, DesktopError> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Err(DesktopError::invalid_argument("base_url is required"));
    }
    let parsed = Url::parse(trimmed)
        .map_err(|_| DesktopError::invalid_argument("base_url is not a valid URL"))?;
    let scheme = parsed.scheme().to_ascii_lowercase();
    if scheme != "https" && scheme != "http" {
        return Err(DesktopError::invalid_argument(
            "base_url must use https or http",
        ));
    }
    if !parsed.username().is_empty() || parsed.password().is_some() {
        return Err(DesktopError::invalid_argument(
            "base_url must not contain credentials",
        ));
    }
    if parsed.query().is_some() || parsed.fragment().is_some() {
        return Err(DesktopError::invalid_argument(
            "base_url must not contain query or fragment",
        ));
    }
    let Some(host_str) = parsed.host_str() else {
        return Err(DesktopError::invalid_argument(
            "base_url must include a host",
        ));
    };
    let loopback = is_loopback_host(host_str);
    if scheme == "http" && (!allow_loopback_http || !loopback) {
        return Err(DesktopError::invalid_argument(
            "HTTPS is required for all non-loopback endpoints",
        ));
    }
    let host_lower = host_str.to_ascii_lowercase();
    let host_formatted = if host_lower.contains(':') && !host_lower.starts_with('[') {
        format!("[{host_lower}]")
    } else {
        host_lower
    };
    let port_suffix = match (scheme.as_str(), parsed.port()) {
        ("https", Some(443)) | ("http", Some(80)) | (_, None) => String::new(),
        (_, Some(p)) => format!(":{p}"),
    };
    let path = parsed.path().trim_end_matches('/');
    Ok(format!("{scheme}://{host_formatted}{port_suffix}{path}"))
}

pub fn is_loopback_url(raw: &str) -> Result<bool, DesktopError> {
    let parsed = Url::parse(raw).map_err(|_| DesktopError::invalid_argument("invalid URL"))?;
    Ok(parsed.host_str().map(is_loopback_host).unwrap_or(false))
}

pub fn is_loopback_host(host: &str) -> bool {
    let stripped = host.trim_start_matches('[').trim_end_matches(']');
    if stripped.eq_ignore_ascii_case("localhost") {
        return true;
    }
    stripped
        .parse::<IpAddr>()
        .map(|ip| ip.is_loopback())
        .unwrap_or(false)
}

fn persist_atomic(path: &Path, data: &PersistedProfiles) -> Result<(), DesktopError> {
    let parent = path
        .parent()
        .ok_or_else(|| DesktopError::new(ErrorCode::Internal, "invalid profiles path"))?;
    let serialized = serde_json::to_vec_pretty(data)
        .map_err(|_| DesktopError::new(ErrorCode::Internal, "failed to serialize profiles"))?;
    let tmp_path = parent.join(format!(
        "profiles.json.tmp-{}",
        hex::encode(rand::random::<[u8; 8]>())
    ));
    let mut opts = OpenOptions::new();
    opts.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        opts.mode(0o600);
    }
    let mut file = opts.open(&tmp_path).map_err(|_| {
        DesktopError::new(ErrorCode::Internal, "failed to create temp profiles file")
    })?;
    if file
        .write_all(&serialized)
        .and_then(|()| file.sync_all())
        .is_err()
    {
        drop(file);
        let _ = fs::remove_file(&tmp_path);
        return Err(DesktopError::new(
            ErrorCode::Internal,
            "failed to write profiles file",
        ));
    }
    drop(file);
    if fs::rename(&tmp_path, path).is_err() {
        let _ = fs::remove_file(&tmp_path);
        return Err(DesktopError::new(
            ErrorCode::Internal,
            "failed to replace profiles file",
        ));
    }
    #[cfg(unix)]
    if let Ok(dir) = fs::File::open(parent) {
        let _ = dir.sync_all();
    }
    Ok(())
}
