use serde::{Deserialize, Serialize};
use url::Url;

use crate::error::{DesktopError, ErrorCode};
use crate::profiles::canonicalize_base_url;

pub const MESH_ENVELOPE_VERSION: &str = "mesh-envelope.v1";
pub const MESH_ROLE_STANDBY: &str = "standby";

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct HybridMeshConfig {
    pub enabled: bool,
    pub role: String,
    pub remote_primary_url: String,
    pub envelope_version: String,
    pub node_name: String,
    pub group_id: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct FencingInvariant {
    pub role: String,
    pub can_acquire_leader_lease: bool,
    pub can_fire_cron: bool,
    pub can_fire_proactive: bool,
    pub can_fire_external_effects: bool,
    pub fencing_epoch: u64,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct MeshSyncStatus {
    pub enabled: bool,
    pub role: String,
    pub remote_primary_host: String,
    pub is_leader: bool,
    pub fencing_epoch: u64,
    pub pending_queue_count: u64,
    pub header_label: String,
    pub fencing: FencingInvariant,
}

impl HybridMeshConfig {
    pub fn new_standby(
        remote_primary_url: &str,
        node_name: &str,
        group_id: &str,
        allow_loopback_http: bool,
    ) -> Result<Self, DesktopError> {
        let canonical = canonicalize_base_url(remote_primary_url, allow_loopback_http)?;
        let node = node_name.trim();
        let group = group_id.trim();
        if node.is_empty() || node.len() > 64 {
            return Err(DesktopError::invalid_argument(
                "mesh node_name must be 1..=64 characters",
            ));
        }
        if group.is_empty() || group.len() > 64 {
            return Err(DesktopError::invalid_argument(
                "mesh group_id must be 1..=64 characters",
            ));
        }
        let cfg = Self {
            enabled: true,
            role: MESH_ROLE_STANDBY.to_string(),
            remote_primary_url: canonical,
            envelope_version: MESH_ENVELOPE_VERSION.to_string(),
            node_name: node.to_string(),
            group_id: group.to_string(),
        };
        cfg.validate_standby()?;
        Ok(cfg)
    }

    pub fn validate_standby(&self) -> Result<(), DesktopError> {
        if !self.enabled {
            return Err(DesktopError::new(
                ErrorCode::MeshFencingViolation,
                "hybrid sync mode requires mesh.enabled = true",
            ));
        }
        if self.role != MESH_ROLE_STANDBY {
            return Err(DesktopError::new(
                ErrorCode::MeshFencingViolation,
                "desktop hybrid sync node must run strictly in standby role",
            ));
        }
        if self.envelope_version != MESH_ENVELOPE_VERSION {
            return Err(DesktopError::new(
                ErrorCode::MeshFencingViolation,
                "hybrid sync requires mesh-envelope.v1",
            ));
        }
        if self.remote_primary_url.trim().is_empty() {
            return Err(DesktopError::invalid_argument(
                "remote_primary_url is required for hybrid sync",
            ));
        }
        Ok(())
    }

    pub fn fencing_invariant(&self, fencing_epoch: u64) -> Result<FencingInvariant, DesktopError> {
        self.validate_standby()?;
        Ok(FencingInvariant {
            role: MESH_ROLE_STANDBY.to_string(),
            can_acquire_leader_lease: false,
            can_fire_cron: false,
            can_fire_proactive: false,
            can_fire_external_effects: false,
            fencing_epoch,
        })
    }

    pub fn render_yaml_section(&self) -> Result<String, DesktopError> {
        self.validate_standby()?;
        let url_json = serde_json::to_string(&self.remote_primary_url)
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "failed to encode mesh url"))?;
        let node_json = serde_json::to_string(&self.node_name)
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "failed to encode node name"))?;
        let group_json = serde_json::to_string(&self.group_id)
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "failed to encode group id"))?;
        Ok(format!(
            "mesh:\n  enabled: true\n  role: \"standby\"\n  envelope_version: \"mesh-envelope.v1\"\n  node_name: {node_json}\n  group_id: {group_json}\n  primary_url: {url_json}\n  allow_leader_lease: false\n"
        ))
    }

    pub fn status_summary(
        &self,
        fencing_epoch: u64,
        pending_queue_count: u64,
    ) -> Result<MeshSyncStatus, DesktopError> {
        let fencing = self.fencing_invariant(fencing_epoch)?;
        fencing.validate_standby()?;
        let host = Url::parse(&self.remote_primary_url)
            .ok()
            .and_then(|u| u.host_str().map(str::to_string))
            .unwrap_or_else(|| self.remote_primary_url.clone());
        let header_label = if pending_queue_count == 0 {
            format!("Local Standby · Synced with {host}")
        } else {
            format!("Local Standby · Syncing ({pending_queue_count} queued) with {host}")
        };
        Ok(MeshSyncStatus {
            enabled: true,
            role: MESH_ROLE_STANDBY.to_string(),
            remote_primary_host: host,
            is_leader: false,
            fencing_epoch,
            pending_queue_count,
            header_label,
            fencing,
        })
    }
}

impl FencingInvariant {
    pub fn validate_standby(&self) -> Result<(), DesktopError> {
        if self.role != MESH_ROLE_STANDBY
            || self.can_acquire_leader_lease
            || self.can_fire_cron
            || self.can_fire_proactive
            || self.can_fire_external_effects
        {
            return Err(DesktopError::new(
                ErrorCode::MeshFencingViolation,
                "standby node violates single-leader fencing invariant",
            ));
        }
        Ok(())
    }

    pub fn advance_epoch(&mut self, next_epoch: u64) -> Result<(), DesktopError> {
        self.validate_standby()?;
        if next_epoch < self.fencing_epoch {
            return Err(DesktopError::new(
                ErrorCode::MeshFencingViolation,
                "fencing epoch must be monotonic",
            ));
        }
        self.fencing_epoch = next_epoch;
        Ok(())
    }
}
