use std::collections::HashMap;
use std::sync::{Arc, Mutex};

use base64::engine::general_purpose::STANDARD as BASE64;
use base64::Engine;
use ed25519_dalek::{Signer, SigningKey};
use rand::rngs::OsRng;
use serde::{Deserialize, Serialize};
use zeroize::Zeroizing;

use crate::error::{DesktopError, ErrorCode};

const KEYRING_SERVICE: &str = "dev.kirana.aura.desktop";
const APPROVAL_UNLOCK_PREFIX: &str = "aura-approval-unlock-v1";
const OPERATION_UNLOCK_PREFIX: &str = "aura-operation-unlock-v1";
const CONFIG_APPLY_PREFIX: &str = "aura-config-apply-v1";
const REVIEWER_RESUME_PREFIX: &str = "aura-reviewer-resume-v1";
const SYSTEM_UPDATE_PREFIX: &str = "aura-system-update-v1";

pub trait SecretStore: Send + Sync {
    fn get(&self, account: &str) -> Result<Option<Zeroizing<String>>, DesktopError>;
    fn set(&self, account: &str, secret: &str) -> Result<(), DesktopError>;
    fn delete(&self, account: &str) -> Result<(), DesktopError>;
}

pub struct OsKeyringStore {
    service: String,
}

impl Default for OsKeyringStore {
    fn default() -> Self {
        Self {
            service: KEYRING_SERVICE.to_string(),
        }
    }
}

impl SecretStore for OsKeyringStore {
    fn get(&self, account: &str) -> Result<Option<Zeroizing<String>>, DesktopError> {
        let entry = keyring::Entry::new(&self.service, account).map_err(|_| {
            DesktopError::new(
                ErrorCode::KeychainUnavailable,
                "failed to open OS keychain entry",
            )
        })?;
        match entry.get_password() {
            Ok(secret) => Ok(Some(Zeroizing::new(secret))),
            Err(keyring::Error::NoEntry) => Ok(None),
            Err(_) => Err(DesktopError::new(
                ErrorCode::KeychainUnavailable,
                "failed to read secret from OS keychain",
            )),
        }
    }

    fn set(&self, account: &str, secret: &str) -> Result<(), DesktopError> {
        let entry = keyring::Entry::new(&self.service, account).map_err(|_| {
            DesktopError::new(
                ErrorCode::KeychainUnavailable,
                "failed to open OS keychain entry",
            )
        })?;
        entry.set_password(secret).map_err(|_| {
            DesktopError::new(
                ErrorCode::KeychainUnavailable,
                "failed to store secret in OS keychain",
            )
        })
    }

    fn delete(&self, account: &str) -> Result<(), DesktopError> {
        let entry = keyring::Entry::new(&self.service, account).map_err(|_| {
            DesktopError::new(
                ErrorCode::KeychainUnavailable,
                "failed to open OS keychain entry",
            )
        })?;
        match entry.delete_credential() {
            Ok(()) | Err(keyring::Error::NoEntry) => Ok(()),
            Err(_) => Err(DesktopError::new(
                ErrorCode::KeychainUnavailable,
                "failed to delete secret from OS keychain",
            )),
        }
    }
}

#[derive(Default)]
pub struct MemorySecretStore {
    entries: Mutex<HashMap<String, Zeroizing<String>>>,
}

impl MemorySecretStore {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn snapshot_keys(&self) -> Vec<String> {
        let guard = self.entries.lock().expect("memory secret store poisoned");
        let mut keys: Vec<String> = guard.keys().cloned().collect();
        keys.sort();
        keys
    }
}

impl SecretStore for MemorySecretStore {
    fn get(&self, account: &str) -> Result<Option<Zeroizing<String>>, DesktopError> {
        let guard = self.entries.lock().map_err(|_| {
            DesktopError::new(ErrorCode::KeychainUnavailable, "secret store lock poisoned")
        })?;
        Ok(guard.get(account).cloned())
    }

    fn set(&self, account: &str, secret: &str) -> Result<(), DesktopError> {
        let mut guard = self.entries.lock().map_err(|_| {
            DesktopError::new(ErrorCode::KeychainUnavailable, "secret store lock poisoned")
        })?;
        guard.insert(account.to_string(), Zeroizing::new(secret.to_string()));
        Ok(())
    }

    fn delete(&self, account: &str) -> Result<(), DesktopError> {
        let mut guard = self.entries.lock().map_err(|_| {
            DesktopError::new(ErrorCode::KeychainUnavailable, "secret store lock poisoned")
        })?;
        guard.remove(account);
        Ok(())
    }
}

#[derive(Debug, Clone, Deserialize, Serialize)]
#[serde(tag = "domain", rename_all = "snake_case")]
pub enum UnlockChallenge {
    #[serde(rename = "aura-approval-unlock-v1")]
    Approval {
        token_id: String,
        device_id: String,
        arguments_digest: String,
        #[serde(default)]
        preview_digest: String,
        nonce: String,
        action: String,
    },
    #[serde(rename = "aura-operation-unlock-v1")]
    Operation {
        operation_id: String,
        device_id: String,
        request_digest: String,
        #[serde(default)]
        preview_digest: String,
        nonce: String,
    },
    #[serde(rename = "aura-config-apply-v1")]
    ConfigApply {
        device_id: String,
        nonce: String,
        base_revision: i64,
        payload_sha256: String,
    },
    #[serde(rename = "aura-reviewer-resume-v1")]
    ReviewerResume { device_id: String, nonce: String },
    #[serde(rename = "aura-system-update-v1")]
    SystemUpdate {
        device_id: String,
        nonce: String,
        action: String,
        target_version: String,
        target_sha256: String,
    },
}

pub trait UserPresencePrompter: Send + Sync {
    fn confirm(&self, summary: &str) -> Result<bool, DesktopError>;
}

pub fn format_unlock_confirmation_summary(challenge: &UnlockChallenge) -> String {
    match challenge {
        UnlockChallenge::Approval {
            token_id,
            action,
            arguments_digest,
            ..
        } => {
            let prefix = &arguments_digest[..arguments_digest.len().min(12)];
            format!(
                "Confirm Aura approval unlock\nAction: {action}\nToken: {token_id}\nDigest: {prefix}..."
            )
        }
        UnlockChallenge::Operation {
            operation_id,
            request_digest,
            ..
        } => {
            let prefix = &request_digest[..request_digest.len().min(12)];
            format!(
                "Confirm Aura privileged operation\nOperation: {operation_id}\nDigest: {prefix}..."
            )
        }
        UnlockChallenge::ConfigApply {
            base_revision,
            payload_sha256,
            ..
        } => {
            let prefix = &payload_sha256[..payload_sha256.len().min(12)];
            format!(
                "Confirm Aura configuration change\nBase revision: {base_revision}\nDigest: {prefix}..."
            )
        }
        UnlockChallenge::ReviewerResume { device_id, .. } => {
            format!("Confirm Aura action reviewer resume\nDevice: {device_id}")
        }
        UnlockChallenge::SystemUpdate {
            action,
            target_version,
            target_sha256,
            ..
        } => {
            let prefix = &target_sha256[..target_sha256.len().min(12)];
            let verb = if action == "rollback" {
                "server rollback"
            } else {
                "server update"
            };
            format!("Confirm Aura {verb}\nTarget version: {target_version}\nDigest: {prefix}...")
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct UnlockSignature {
    pub nonce: String,
    pub sig_format: String,
    pub signature_b64: String,
}

#[derive(Clone)]
pub struct KeychainService {
    store: Arc<dyn SecretStore>,
}

impl KeychainService {
    pub fn new(store: Arc<dyn SecretStore>) -> Self {
        Self { store }
    }

    fn slot_key(profile_id: &str, slot: &str) -> Result<String, DesktopError> {
        validate_profile_id(profile_id)?;
        Ok(format!("aura.desktop.{profile_id}.{slot}"))
    }

    pub fn store_bearer_token(&self, profile_id: &str, token: &str) -> Result<(), DesktopError> {
        let trimmed = token.trim();
        if trimmed.is_empty() {
            return Err(DesktopError::invalid_argument("bearer token is required"));
        }
        let key = Self::slot_key(profile_id, "bearer_token")?;
        self.store.set(&key, trimmed)
    }

    pub fn load_bearer_token(&self, profile_id: &str) -> Result<Zeroizing<String>, DesktopError> {
        let key = Self::slot_key(profile_id, "bearer_token")?;
        self.store.get(&key)?.ok_or_else(|| {
            DesktopError::new(
                ErrorCode::KeychainNotFound,
                "no bearer token stored for profile",
            )
        })
    }

    pub fn store_pinned_fingerprint(
        &self,
        profile_id: &str,
        fingerprint: &str,
    ) -> Result<(), DesktopError> {
        let normalized = fingerprint.trim().to_ascii_lowercase();
        if !is_valid_fingerprint(&normalized) {
            return Err(DesktopError::invalid_argument(
                "server fingerprint must be sha256:<64-hex>",
            ));
        }
        let key = Self::slot_key(profile_id, "server_fingerprint")?;
        self.store.set(&key, &normalized)
    }

    pub fn load_pinned_fingerprint(
        &self,
        profile_id: &str,
    ) -> Result<Option<String>, DesktopError> {
        let key = Self::slot_key(profile_id, "server_fingerprint")?;
        Ok(self.store.get(&key)?.map(|v| v.to_string()))
    }

    pub fn store_device_id(&self, profile_id: &str, device_id: &str) -> Result<(), DesktopError> {
        let trimmed = device_id.trim();
        if trimmed.is_empty() {
            return Err(DesktopError::invalid_argument("device_id is required"));
        }
        let key = Self::slot_key(profile_id, "device_id")?;
        self.store.set(&key, trimmed)
    }

    pub fn load_device_id(&self, profile_id: &str) -> Result<Option<String>, DesktopError> {
        let key = Self::slot_key(profile_id, "device_id")?;
        Ok(self.store.get(&key)?.map(|v| v.to_string()))
    }

    pub fn store_server_pubkey_b64(
        &self,
        profile_id: &str,
        pubkey_b64: &str,
    ) -> Result<(), DesktopError> {
        let trimmed = pubkey_b64.trim();
        let raw = BASE64.decode(trimmed).map_err(|_| {
            DesktopError::invalid_argument("server_pubkey_b64 must be valid base64")
        })?;
        if raw.len() != 32 {
            return Err(DesktopError::invalid_argument(
                "server_pubkey_b64 must decode to 32 bytes",
            ));
        }
        let key = Self::slot_key(profile_id, "server_pubkey_b64")?;
        self.store.set(&key, trimmed)
    }

    pub fn load_server_pubkey_b64(&self, profile_id: &str) -> Result<Option<String>, DesktopError> {
        let key = Self::slot_key(profile_id, "server_pubkey_b64")?;
        Ok(self.store.get(&key)?.map(|v| v.to_string()))
    }

    pub fn load_ed25519_keypair_b64(
        &self,
        profile_id: &str,
    ) -> Result<Option<(String, Zeroizing<String>)>, DesktopError> {
        let key = Self::slot_key(profile_id, "ed25519_seed")?;
        let Some(seed_hex) = self.store.get(&key)? else {
            return Ok(None);
        };
        let signing = signing_key_from_hex(&seed_hex)?;
        let pub_b64 = BASE64.encode(signing.verifying_key().to_bytes());
        let keypair_bytes = Zeroizing::new(signing.to_keypair_bytes());
        let priv_b64 = Zeroizing::new(BASE64.encode(keypair_bytes.as_slice()));
        Ok(Some((pub_b64, priv_b64)))
    }

    pub fn generate_or_load_ed25519_pubkey(
        &self,
        profile_id: &str,
    ) -> Result<String, DesktopError> {
        let key = Self::slot_key(profile_id, "ed25519_seed")?;
        if let Some(seed_hex) = self.store.get(&key)? {
            let signing = signing_key_from_hex(&seed_hex)?;
            return Ok(BASE64.encode(signing.verifying_key().to_bytes()));
        }
        let signing = SigningKey::generate(&mut OsRng);
        let seed_hex = Zeroizing::new(hex::encode(signing.to_bytes()));
        self.store.set(&key, &seed_hex)?;
        Ok(BASE64.encode(signing.verifying_key().to_bytes()))
    }

    pub fn sign_unlock_challenge_with_prompter(
        &self,
        profile_id: &str,
        challenge: &UnlockChallenge,
        prompter: &dyn UserPresencePrompter,
    ) -> Result<UnlockSignature, DesktopError> {
        let message = build_unlock_message(challenge)?;
        let summary = format_unlock_confirmation_summary(challenge);
        if !prompter.confirm(&summary)? {
            return Err(DesktopError::new(
                ErrorCode::UserPresenceRequired,
                "explicit user presence confirmation is required to sign unlock challenge",
            ));
        }
        let key = Self::slot_key(profile_id, "ed25519_seed")?;
        let seed_hex = self.store.get(&key)?.ok_or_else(|| {
            DesktopError::new(
                ErrorCode::KeychainNotFound,
                "no Ed25519 device key stored for profile",
            )
        })?;
        let signing = signing_key_from_hex(&seed_hex)?;
        let sig = signing.sign(&message);
        let nonce = match challenge {
            UnlockChallenge::Approval { nonce, .. }
            | UnlockChallenge::Operation { nonce, .. }
            | UnlockChallenge::ConfigApply { nonce, .. }
            | UnlockChallenge::ReviewerResume { nonce, .. }
            | UnlockChallenge::SystemUpdate { nonce, .. } => nonce.clone(),
        };
        Ok(UnlockSignature {
            nonce,
            sig_format: "ed25519".to_string(),
            signature_b64: BASE64.encode(sig.to_bytes()),
        })
    }

    pub fn purge_profile_secrets(&self, profile_id: &str) -> Result<(), DesktopError> {
        for slot in [
            "bearer_token",
            "ed25519_seed",
            "server_fingerprint",
            "server_pubkey_b64",
            "device_id",
        ] {
            let key = Self::slot_key(profile_id, slot)?;
            self.store.delete(&key)?;
        }
        Ok(())
    }
}

pub fn validate_profile_id(profile_id: &str) -> Result<(), DesktopError> {
    let bytes = profile_id.as_bytes();
    if bytes.is_empty() || bytes.len() > 64 {
        return Err(DesktopError::invalid_argument(
            "profile_id must be 1..=64 characters",
        ));
    }
    if !(bytes[0].is_ascii_lowercase() || bytes[0].is_ascii_digit()) {
        return Err(DesktopError::invalid_argument(
            "profile_id must start with lowercase alphanumeric",
        ));
    }
    if !bytes
        .iter()
        .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || *b == b'_' || *b == b'-')
    {
        return Err(DesktopError::invalid_argument(
            "profile_id contains invalid characters",
        ));
    }
    Ok(())
}

pub fn is_valid_fingerprint(fp: &str) -> bool {
    let Some(hex_part) = fp.strip_prefix("sha256:") else {
        return false;
    };
    hex_part.len() == 64
        && hex_part
            .bytes()
            .all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'))
}

fn signing_key_from_hex(seed_hex: &str) -> Result<SigningKey, DesktopError> {
    let raw = Zeroizing::new(hex::decode(seed_hex.trim()).map_err(|_| {
        DesktopError::new(
            ErrorCode::KeychainUnavailable,
            "corrupted Ed25519 seed in OS keychain",
        )
    })?);
    let seed: [u8; 32] = raw.as_slice().try_into().map_err(|_| {
        DesktopError::new(
            ErrorCode::KeychainUnavailable,
            "invalid Ed25519 seed length in OS keychain",
        )
    })?;
    Ok(SigningKey::from_bytes(&seed))
}

pub fn build_unlock_message(challenge: &UnlockChallenge) -> Result<Vec<u8>, DesktopError> {
    match challenge {
        UnlockChallenge::Approval {
            token_id,
            device_id,
            arguments_digest,
            preview_digest,
            nonce,
            action,
        } => {
            if !matches!(
                action.as_str(),
                "approve" | "allow_standing" | "allow_scoped"
            ) {
                return Err(DesktopError::invalid_argument(
                    "approval unlock action must be approve, allow_standing, or allow_scoped",
                ));
            }
            if token_id.is_empty()
                || device_id.is_empty()
                || arguments_digest.len() != 64
                || nonce.len() < 32
                || (!preview_digest.is_empty() && preview_digest.len() != 64)
            {
                return Err(DesktopError::invalid_argument(
                    "approval unlock challenge fields are incomplete",
                ));
            }
            join_nul_fields(
                APPROVAL_UNLOCK_PREFIX,
                &[
                    token_id.as_str(),
                    device_id.as_str(),
                    arguments_digest.as_str(),
                    preview_digest.as_str(),
                    nonce.as_str(),
                    action.as_str(),
                ],
            )
        }
        UnlockChallenge::Operation {
            operation_id,
            device_id,
            request_digest,
            preview_digest,
            nonce,
        } => {
            if operation_id.trim().is_empty()
                || device_id.is_empty()
                || request_digest.len() != 64
                || nonce.len() < 32
                || (!preview_digest.is_empty() && preview_digest.len() != 64)
            {
                return Err(DesktopError::invalid_argument(
                    "operation unlock challenge fields are incomplete",
                ));
            }
            join_nul_fields(
                OPERATION_UNLOCK_PREFIX,
                &[
                    operation_id.as_str(),
                    device_id.as_str(),
                    request_digest.as_str(),
                    preview_digest.as_str(),
                    nonce.as_str(),
                ],
            )
        }
        UnlockChallenge::ConfigApply {
            device_id,
            nonce,
            base_revision,
            payload_sha256,
        } => {
            if device_id.trim().is_empty()
                || nonce.len() < 32
                || *base_revision < 0
                || payload_sha256.len() != 64
            {
                return Err(DesktopError::invalid_argument(
                    "config apply unlock challenge fields are incomplete",
                ));
            }
            let rev = base_revision.to_string();
            let digest_lower = payload_sha256.to_ascii_lowercase();
            join_nul_fields(
                CONFIG_APPLY_PREFIX,
                &[
                    device_id.as_str(),
                    nonce.as_str(),
                    rev.as_str(),
                    digest_lower.as_str(),
                ],
            )
        }
        UnlockChallenge::ReviewerResume { device_id, nonce } => {
            if device_id.trim().is_empty() || nonce.len() < 32 {
                return Err(DesktopError::invalid_argument(
                    "reviewer resume unlock challenge fields are incomplete",
                ));
            }
            join_nul_fields(
                REVIEWER_RESUME_PREFIX,
                &[device_id.as_str(), nonce.as_str()],
            )
        }
        UnlockChallenge::SystemUpdate {
            device_id,
            nonce,
            action,
            target_version,
            target_sha256,
        } => {
            if !matches!(action.as_str(), "apply" | "rollback") {
                return Err(DesktopError::invalid_argument(
                    "system update action must be apply or rollback",
                ));
            }
            let digest_lower = target_sha256.trim().to_ascii_lowercase();
            let valid_hex = digest_lower.len() == 64
                && digest_lower
                    .bytes()
                    .all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'));
            if device_id.trim().is_empty()
                || nonce.len() < 32
                || target_version.trim().is_empty()
                || !valid_hex
            {
                return Err(DesktopError::invalid_argument(
                    "system update unlock challenge fields are incomplete",
                ));
            }
            join_nul_fields(
                SYSTEM_UPDATE_PREFIX,
                &[
                    device_id.as_str(),
                    nonce.as_str(),
                    action.as_str(),
                    target_version.as_str(),
                    digest_lower.as_str(),
                ],
            )
        }
    }
}

fn join_nul_fields(prefix: &str, fields: &[&str]) -> Result<Vec<u8>, DesktopError> {
    for field in fields {
        if field.contains('\0') {
            return Err(DesktopError::invalid_argument(
                "unlock challenge fields must not contain NUL bytes",
            ));
        }
    }
    let cap = prefix.len() + fields.iter().map(|f| f.len() + 1).sum::<usize>();
    let mut out = Vec::with_capacity(cap);
    out.extend_from_slice(prefix.as_bytes());
    for field in fields {
        out.push(0);
        out.extend_from_slice(field.as_bytes());
    }
    Ok(out)
}

#[cfg(test)]
mod tests {
    use ed25519_dalek::{Signature, VerifyingKey};

    use super::*;

    struct AllowPrompter;

    impl UserPresencePrompter for AllowPrompter {
        fn confirm(&self, _summary: &str) -> Result<bool, DesktopError> {
            Ok(true)
        }
    }

    #[test]
    fn reviewer_resume_unlock_challenge_deserializes_and_signs_canonical_payload() {
        let json = r#"{
            "domain": "aura-reviewer-resume-v1",
            "device_id": "dev-42",
            "nonce": "0123456789abcdef0123456789abcdef"
        }"#;
        let challenge: UnlockChallenge = serde_json::from_str(json).unwrap();
        let msg = build_unlock_message(&challenge).unwrap();
        assert_eq!(
            msg,
            b"aura-reviewer-resume-v1\x00dev-42\x000123456789abcdef0123456789abcdef"
        );

        let keychain = KeychainService::new(Arc::new(MemorySecretStore::new()));
        let pub_b64 = keychain
            .generate_or_load_ed25519_pubkey("reviewer")
            .unwrap();
        let pub_bytes: [u8; 32] = BASE64.decode(&pub_b64).unwrap().try_into().unwrap();
        let vk = VerifyingKey::from_bytes(&pub_bytes).unwrap();

        let signed = keychain
            .sign_unlock_challenge_with_prompter("reviewer", &challenge, &AllowPrompter)
            .unwrap();
        assert_eq!(signed.nonce, "0123456789abcdef0123456789abcdef");
        assert_eq!(signed.sig_format, "ed25519");
        let sig_bytes: [u8; 64] = BASE64
            .decode(&signed.signature_b64)
            .unwrap()
            .try_into()
            .unwrap();
        let sig = Signature::from_bytes(&sig_bytes);
        vk.verify_strict(&msg, &sig).unwrap();

        let short_nonce = UnlockChallenge::ReviewerResume {
            device_id: "dev-42".to_string(),
            nonce: "short".to_string(),
        };
        assert_eq!(
            build_unlock_message(&short_nonce).unwrap_err().code,
            ErrorCode::InvalidArgument
        );

        let empty_device = UnlockChallenge::ReviewerResume {
            device_id: "   ".to_string(),
            nonce: "0123456789abcdef0123456789abcdef".to_string(),
        };
        assert_eq!(
            build_unlock_message(&empty_device).unwrap_err().code,
            ErrorCode::InvalidArgument
        );
    }

    #[test]
    fn system_update_unlock_challenge_matches_canonical_go_message_and_signs() {
        let digest_upper = "ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789";
        let digest_lower = digest_upper.to_ascii_lowercase();
        let json = format!(
            r#"{{
                "domain": "aura-system-update-v1",
                "device_id": "dev-owner-1",
                "nonce": "0123456789abcdef0123456789abcdef",
                "action": "apply",
                "target_version": "v0.5.0",
                "target_sha256": "{digest_upper}"
            }}"#
        );
        let challenge: UnlockChallenge = serde_json::from_str(&json).unwrap();
        let msg = build_unlock_message(&challenge).unwrap();
        let expected = format!(
            "aura-system-update-v1\x00dev-owner-1\x000123456789abcdef0123456789abcdef\x00apply\x00v0.5.0\x00{digest_lower}"
        );
        assert_eq!(msg, expected.as_bytes());

        let keychain = KeychainService::new(Arc::new(MemorySecretStore::new()));
        let pub_b64 = keychain
            .generate_or_load_ed25519_pubkey("sysupdate")
            .unwrap();
        let pub_bytes: [u8; 32] = BASE64.decode(&pub_b64).unwrap().try_into().unwrap();
        let vk = VerifyingKey::from_bytes(&pub_bytes).unwrap();

        let signed = keychain
            .sign_unlock_challenge_with_prompter("sysupdate", &challenge, &AllowPrompter)
            .unwrap();
        assert_eq!(signed.nonce, "0123456789abcdef0123456789abcdef");
        assert_eq!(signed.sig_format, "ed25519");
        let sig_bytes: [u8; 64] = BASE64
            .decode(&signed.signature_b64)
            .unwrap()
            .try_into()
            .unwrap();
        vk.verify_strict(&msg, &Signature::from_bytes(&sig_bytes))
            .unwrap();

        let bad_action = UnlockChallenge::SystemUpdate {
            device_id: "dev-owner-1".to_string(),
            nonce: "0123456789abcdef0123456789abcdef".to_string(),
            action: "restart".to_string(),
            target_version: "v0.5.0".to_string(),
            target_sha256: digest_lower.clone(),
        };
        assert_eq!(
            build_unlock_message(&bad_action).unwrap_err().code,
            ErrorCode::InvalidArgument
        );

        let bad_hex = UnlockChallenge::SystemUpdate {
            device_id: "dev-owner-1".to_string(),
            nonce: "0123456789abcdef0123456789abcdef".to_string(),
            action: "rollback".to_string(),
            target_version: "v0.4.0".to_string(),
            target_sha256: "z".repeat(64),
        };
        assert_eq!(
            build_unlock_message(&bad_hex).unwrap_err().code,
            ErrorCode::InvalidArgument
        );

        let nul_version = UnlockChallenge::SystemUpdate {
            device_id: "dev-owner-1".to_string(),
            nonce: "0123456789abcdef0123456789abcdef".to_string(),
            action: "rollback".to_string(),
            target_version: "v0.4.0\0extra".to_string(),
            target_sha256: digest_lower,
        };
        assert_eq!(
            build_unlock_message(&nul_version).unwrap_err().code,
            ErrorCode::InvalidArgument
        );
    }
}
