use std::collections::HashSet;
use std::fs::{self, OpenOptions};
use std::io::Write;
use std::net::IpAddr;
use std::path::{Component, Path, PathBuf};
use std::sync::Mutex;

use chrono::Utc;
use serde::{Deserialize, Serialize};
use url::Url;

use crate::daemon::honest_containment_profile;
use crate::error::{DesktopError, ErrorCode};
use crate::keychain::{is_valid_fingerprint, validate_profile_id, KeychainService};

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ConnectionMode {
    Local,
    Remote,
    Hybrid,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum DeviceRole {
    #[default]
    Companion,
    #[serde(alias = "executor")]
    ExecutorNode,
    #[serde(alias = "standalone")]
    StandaloneMesh,
}

impl DeviceRole {
    pub fn wire_role(self) -> &'static str {
        match self {
            DeviceRole::Companion => "companion",
            DeviceRole::ExecutorNode => "executor",
            DeviceRole::StandaloneMesh => "standalone",
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct WorkspaceAllowlistEntry {
    pub alias: String,
    pub path: String,
    #[serde(default)]
    pub read_only: bool,
    pub label: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct DeviceRoleUpdateInput {
    pub profile_id: String,
    pub device_role: DeviceRole,
    #[serde(default)]
    pub remote_exec_enabled: Option<bool>,
    #[serde(default)]
    pub workspaces: Vec<WorkspaceAllowlistEntry>,
    #[serde(default)]
    pub primary_station_url: Option<String>,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct DeviceRoleSnapshot {
    pub profile_id: String,
    pub device_role: DeviceRole,
    pub remote_exec_enabled: bool,
    pub workspaces: Vec<WorkspaceAllowlistEntry>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub primary_station_url: Option<String>,
    pub sandbox_posture: String,
    pub mesh_standby_enforced: bool,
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
    #[serde(default)]
    pub device_role: DeviceRole,
    #[serde(default)]
    pub remote_exec_enabled: bool,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub workspaces: Vec<WorkspaceAllowlistEntry>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub primary_station_url: Option<String>,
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
        let existing = guard.profiles.iter().find(|p| p.id == input.id).cloned();
        let existing_created = existing.as_ref().map(|p| p.created_at.clone());
        let default_role = match input.mode {
            ConnectionMode::Hybrid => DeviceRole::StandaloneMesh,
            ConnectionMode::Local | ConnectionMode::Remote => DeviceRole::Companion,
        };
        let profile = DesktopProfile {
            id: input.id.clone(),
            name: name.to_string(),
            mode: input.mode,
            base_url,
            workspace_path: input.workspace_path.filter(|p| !p.trim().is_empty()),
            mesh_remote_url: mesh_remote_url.clone(),
            device_id: input.device_id.filter(|d| !d.trim().is_empty()),
            pinned_fingerprint,
            device_role: existing
                .as_ref()
                .map(|p| p.device_role)
                .unwrap_or(default_role),
            remote_exec_enabled: existing
                .as_ref()
                .map(|p| p.remote_exec_enabled)
                .unwrap_or(false),
            workspaces: existing
                .as_ref()
                .map(|p| p.workspaces.clone())
                .unwrap_or_default(),
            primary_station_url: existing
                .as_ref()
                .and_then(|p| p.primary_station_url.clone())
                .or(mesh_remote_url),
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

    pub fn get_device_role_config(
        &self,
        profile_id: &str,
    ) -> Result<DeviceRoleSnapshot, DesktopError> {
        let profile = self.get(profile_id)?;
        Ok(build_role_snapshot(&profile))
    }

    pub fn update_device_role_config(
        &self,
        input: DeviceRoleUpdateInput,
    ) -> Result<DeviceRoleSnapshot, DesktopError> {
        validate_profile_id(&input.profile_id)?;
        let validated_workspaces = validate_workspace_allowlist(&input.workspaces)?;
        let primary_station_url = match input.primary_station_url {
            Some(raw) if !raw.trim().is_empty() => {
                let allow_loopback = is_loopback_url(&raw)?;
                Some(canonicalize_base_url(&raw, allow_loopback)?)
            }
            _ => None,
        };

        let remote_exec_enabled = match input.device_role {
            DeviceRole::ExecutorNode => {
                if validated_workspaces.is_empty() {
                    return Err(DesktopError::invalid_argument(
                        "executor_node role requires at least one validated workspace allowlist entry",
                    ));
                }
                input.remote_exec_enabled.unwrap_or(true)
            }
            DeviceRole::StandaloneMesh => input.remote_exec_enabled.unwrap_or(false),
            DeviceRole::Companion => false,
        };

        let mut guard = self
            .state
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "profile store lock poisoned"))?;
        let profile = guard
            .profiles
            .iter_mut()
            .find(|p| p.id == input.profile_id)
            .ok_or_else(|| {
                DesktopError::new(ErrorCode::ProfileNotFound, "profile does not exist")
            })?;

        profile.device_role = input.device_role;
        profile.remote_exec_enabled = remote_exec_enabled;
        profile.workspaces = validated_workspaces;
        if let Some(url) = primary_station_url {
            profile.primary_station_url = Some(url.clone());
            if input.device_role == DeviceRole::StandaloneMesh {
                profile.mesh_remote_url = Some(url);
            }
        }
        profile.updated_at = Utc::now().to_rfc3339();
        let snap = build_role_snapshot(profile);
        persist_atomic(&self.path, &guard)?;
        Ok(snap)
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

    pub fn update_base_url(
        &self,
        profile_id: &str,
        raw_base_url: &str,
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
        let allow_loopback = profile.mode != ConnectionMode::Remote;
        let canonical = canonicalize_base_url(raw_base_url, allow_loopback)?;
        if matches!(profile.mode, ConnectionMode::Local | ConnectionMode::Hybrid)
            && !is_loopback_url(&canonical)?
        {
            return Err(DesktopError::invalid_argument(
                "local and hybrid mode profiles must bind to a loopback base_url",
            ));
        }
        profile.base_url = canonical;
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

pub fn build_role_snapshot(profile: &DesktopProfile) -> DeviceRoleSnapshot {
    let containment = honest_containment_profile();
    DeviceRoleSnapshot {
        profile_id: profile.id.clone(),
        device_role: profile.device_role,
        remote_exec_enabled: profile.remote_exec_enabled,
        workspaces: profile.workspaces.clone(),
        primary_station_url: profile
            .primary_station_url
            .clone()
            .or_else(|| profile.mesh_remote_url.clone())
            .or_else(|| {
                if profile.mode == ConnectionMode::Remote {
                    Some(profile.base_url.clone())
                } else {
                    None
                }
            }),
        sandbox_posture: containment.sandbox_posture,
        mesh_standby_enforced: profile.device_role == DeviceRole::StandaloneMesh
            || profile.mode == ConnectionMode::Hybrid,
    }
}

fn is_forbidden_workspace_path(canonical: &Path) -> bool {
    if canonical.parent().is_none() {
        return true;
    }

    for env_key in ["HOME", "USERPROFILE"] {
        if let Ok(home_raw) = std::env::var(env_key) {
            let home_trimmed = home_raw.trim();
            if !home_trimmed.is_empty() {
                let home_path = PathBuf::from(home_trimmed);
                if let Ok(canon_home) = home_path.canonicalize() {
                    if canonical == canon_home {
                        return true;
                    }
                } else if canonical == home_path {
                    return true;
                }
            }
        }
    }

    let components: Vec<String> = canonical
        .components()
        .filter_map(|c| match c {
            Component::Normal(os) => Some(os.to_string_lossy().to_ascii_lowercase()),
            _ => None,
        })
        .collect();

    for comp in &components {
        if matches!(
            comp.as_str(),
            ".ssh" | ".gnupg" | ".aws" | ".kube" | ".docker" | ".aura"
        ) {
            return true;
        }
    }

    for pair in components.windows(2) {
        if pair[0] == ".config" && pair[1] == "aura" {
            return true;
        }
    }

    #[cfg(unix)]
    {
        let unix_forbidden = [
            "/etc",
            "/private/etc",
            "/proc",
            "/sys",
            "/dev",
            "/boot",
            "/root",
            "/var/run",
            "/private/var/run",
            "/run",
            "/sbin",
            "/usr/sbin",
        ];
        for root in unix_forbidden {
            let root_path = Path::new(root);
            if canonical == root_path || canonical.starts_with(root_path) {
                return true;
            }
        }
    }

    #[cfg(windows)]
    {
        if let Some(first) = components.first() {
            if matches!(
                first.as_str(),
                "windows" | "programdata" | "system volume information"
            ) {
                return true;
            }
        }
    }

    false
}

pub fn validate_workspace_allowlist(
    entries: &[WorkspaceAllowlistEntry],
) -> Result<Vec<WorkspaceAllowlistEntry>, DesktopError> {
    let mut seen_aliases = HashSet::new();
    let mut seen_paths = HashSet::new();
    let mut out = Vec::with_capacity(entries.len());
    for entry in entries {
        let alias = entry.alias.trim();
        if alias.is_empty()
            || alias.len() > 64
            || !alias
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
        {
            return Err(DesktopError::invalid_argument(
                "workspace alias must be 1..=64 ASCII alphanumeric, hyphen, or underscore characters",
            ));
        }
        if !seen_aliases.insert(alias.to_string()) {
            return Err(DesktopError::invalid_argument(
                "duplicate workspace alias in allowlist",
            ));
        }

        let label = entry.label.trim();
        if label.is_empty() || label.len() > 120 {
            return Err(DesktopError::invalid_argument(
                "workspace label must be 1..=120 characters",
            ));
        }

        let raw_path = entry.path.trim();
        if raw_path.is_empty() || raw_path.contains('\0') {
            return Err(DesktopError::invalid_argument(
                "workspace path must be a valid non-empty directory path",
            ));
        }
        if raw_path == "~" || raw_path.starts_with("~/") || raw_path.starts_with("~\\") {
            return Err(DesktopError::invalid_argument(
                "workspace path must be an explicit absolute directory path",
            ));
        }

        let path = Path::new(raw_path);
        if path.components().any(|c| matches!(c, Component::ParentDir)) {
            return Err(DesktopError::invalid_argument(
                "workspace path must not contain parent-directory traversal",
            ));
        }
        if !path.is_absolute() {
            return Err(DesktopError::invalid_argument(
                "workspace path must be absolute",
            ));
        }
        if path.parent().is_none() {
            return Err(DesktopError::invalid_argument(
                "filesystem root cannot be exposed as a workspace",
            ));
        }

        let symlink_meta = fs::symlink_metadata(path).map_err(|_| {
            DesktopError::invalid_argument("workspace path does not exist or cannot be resolved")
        })?;
        if symlink_meta.file_type().is_symlink() {
            return Err(DesktopError::invalid_argument(
                "workspace path must not be a symbolic link",
            ));
        }

        let canonical = path.canonicalize().map_err(|_| {
            DesktopError::invalid_argument("workspace path does not exist or cannot be resolved")
        })?;
        if !canonical.is_dir() {
            return Err(DesktopError::invalid_argument(
                "workspace path must be a directory",
            ));
        }
        if is_forbidden_workspace_path(&canonical) {
            return Err(DesktopError::invalid_argument(
                "workspace path targets a forbidden system, home, or sensitive directory",
            ));
        }
        if !seen_paths.insert(canonical.clone()) {
            return Err(DesktopError::invalid_argument(
                "duplicate canonical workspace path in allowlist",
            ));
        }

        out.push(WorkspaceAllowlistEntry {
            alias: alias.to_string(),
            path: canonical.to_string_lossy().into_owned(),
            read_only: entry.read_only,
            label: label.to_string(),
        });
    }
    Ok(out)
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
