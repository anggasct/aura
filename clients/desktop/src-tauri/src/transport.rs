use std::collections::HashMap;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use base64::engine::general_purpose::STANDARD as BASE64;
use base64::Engine;
use ed25519_dalek::{Signature, VerifyingKey};
use futures_util::{SinkExt, StreamExt};
use rand::RngCore;
use reqwest::header::{HeaderMap, HeaderName, HeaderValue, AUTHORIZATION};
use reqwest::{Client, Method, Response};
use serde::de::DeserializeOwned;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use subtle::ConstantTimeEq;
use tokio::sync::{mpsc, oneshot};
use tokio::task::JoinHandle;
use tokio_tungstenite::connect_async;
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::protocol::CloseFrame;
use tokio_tungstenite::tungstenite::Message;
use url::Url;

use crate::error::{DesktopError, ErrorCode};
use crate::keychain::{is_valid_fingerprint, KeychainService};
use crate::profiles::{
    canonicalize_base_url, is_loopback_host, is_loopback_url, DesktopProfile, ProfileStore,
};

const IDENTITY_CHALLENGE_PREFIX: &str = "aura-app-identity-v1";
const PAIR_MATCH_DOMAIN: &str = "aura-pair-match-v1";
const PAIR_MATCH_MIN_API_LEVEL: i32 = 2;
const MAX_PENDING_PAIRINGS: usize = 16;
const PENDING_PAIRING_TTL: Duration = Duration::from_secs(600);
const MAX_PAIR_REQUEST_ID_LEN: usize = 128;
const ED25519_SPKI_PREFIX: [u8; 12] = [
    0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00,
];
const P256_SPKI_PREFIX: [u8; 26] = [
    0x30, 0x59, 0x30, 0x13, 0x06, 0x07, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x02, 0x01, 0x06, 0x08, 0x2a,
    0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07, 0x03, 0x42, 0x00,
];
const HEADER_CLIENT_PLATFORM: &str = "x-aura-client-platform";
const HEADER_CLIENT_VERSION: &str = "x-aura-client-version";
const DESKTOP_CLIENT_PLATFORM: &str = "desktop";
const DESKTOP_CLIENT_VERSION: &str = env!("CARGO_PKG_VERSION");
const MAX_API_RESPONSE_BYTES: usize = 4 * 1024 * 1024;
pub const MAX_CONTROL_JSON_BYTES: usize = 64 * 1024;
const WS_OUTBOUND_CHANNEL_CAP: usize = 256;
const WS_CLOSE_DEVICE_REVOKED: u16 = 4001;
const WS_CLOSE_TOO_MANY_SOCKETS: u16 = 4008;
const IDENTITY_CACHE_TTL: Duration = Duration::from_secs(300);
const DEFAULT_API_REQUEST_TIMEOUT_MS: u64 = 30_000;
const MIN_API_REQUEST_TIMEOUT_MS: u64 = 1_000;
const MAX_API_REQUEST_TIMEOUT_MS: u64 = 300_000;
const MAX_API_REQUEST_ID_LEN: usize = 128;

const ED25519_SMALL_ORDER_POINTS: [[u8; 32]; 8] = [
    [
        0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
        0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
        0x00, 0x00,
    ],
    [
        0xec, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
        0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
        0xff, 0x7f,
    ],
    [
        0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
        0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
        0x00, 0x00,
    ],
    [
        0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
        0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
        0x00, 0x80,
    ],
    [
        0x26, 0xe8, 0x95, 0x8f, 0xc2, 0xb2, 0x27, 0xb0, 0x45, 0xc3, 0xf4, 0x89, 0xf2, 0xef, 0x98,
        0xf0, 0xd5, 0xdf, 0xac, 0x05, 0xd3, 0xc6, 0x33, 0x39, 0xb1, 0x38, 0x02, 0x88, 0x6d, 0x53,
        0xfc, 0x05,
    ],
    [
        0x26, 0xe8, 0x95, 0x8f, 0xc2, 0xb2, 0x27, 0xb0, 0x45, 0xc3, 0xf4, 0x89, 0xf2, 0xef, 0x98,
        0xf0, 0xd5, 0xdf, 0xac, 0x05, 0xd3, 0xc6, 0x33, 0x39, 0xb1, 0x38, 0x02, 0x88, 0x6d, 0x53,
        0xfc, 0x85,
    ],
    [
        0xc7, 0x17, 0x6a, 0x70, 0x3d, 0x4d, 0xd8, 0x4f, 0xba, 0x3c, 0x0b, 0x76, 0x0d, 0x10, 0x67,
        0x0f, 0x2a, 0x20, 0x53, 0xfa, 0x2c, 0x39, 0xcc, 0xc6, 0x4e, 0xc7, 0xfd, 0x77, 0x92, 0xac,
        0x03, 0x7a,
    ],
    [
        0xc7, 0x17, 0x6a, 0x70, 0x3d, 0x4d, 0xd8, 0x4f, 0xba, 0x3c, 0x0b, 0x76, 0x0d, 0x10, 0x67,
        0x0f, 0x2a, 0x20, 0x53, 0xfa, 0x2c, 0x39, 0xcc, 0xc6, 0x4e, 0xc7, 0xfd, 0x77, 0x92, 0xac,
        0x03, 0xfa,
    ],
];

pub fn is_small_order_ed25519(raw: &[u8; 32]) -> bool {
    ED25519_SMALL_ORDER_POINTS.iter().any(|p| p == raw)
}

pub async fn read_bounded_json<T: DeserializeOwned>(
    mut resp: Response,
    max_bytes: usize,
    parse_err_code: ErrorCode,
    parse_err_msg: &'static str,
) -> Result<T, DesktopError> {
    let mut buf = Vec::new();
    while let Some(chunk) = resp.chunk().await.map_err(|_| {
        DesktopError::new(
            ErrorCode::TransportFailed,
            "failed reading HTTP response body",
        )
    })? {
        if buf.len().saturating_add(chunk.len()) > max_bytes {
            return Err(DesktopError::new(
                ErrorCode::TransportFailed,
                "HTTP response body exceeded maximum allowed size",
            ));
        }
        buf.extend_from_slice(&chunk);
    }
    serde_json::from_slice(&buf).map_err(|_| DesktopError::new(parse_err_code, parse_err_msg))
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct IdentityProof {
    pub protocol_version: i32,
    pub fingerprint: String,
    pub public_key_ed25519: String,
    pub public_base_url: String,
    pub nonce: String,
    pub signature: String,
    #[serde(default)]
    pub api_level: i32,
    #[serde(default)]
    pub boot_id: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct VerifiedServerIdentity {
    pub protocol_version: i32,
    pub fingerprint: String,
    pub public_key_ed25519: String,
    pub public_base_url: String,
    #[serde(default)]
    pub api_level: i32,
    #[serde(default)]
    pub boot_id: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct PairRemoteStartRequest {
    pub profile_id: String,
    pub base_url: String,
    pub setup_code: String,
    pub device_name: String,
    #[serde(default)]
    pub expected_fingerprint: Option<String>,
    #[serde(default)]
    pub requested_capabilities: Vec<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct PairRemoteStarted {
    pub profile_id: String,
    pub request_id: String,
    pub server_fingerprint: String,
    pub match_number: String,
    pub expires_at: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct PairRemoteWaitRequest {
    pub request_id: String,
    #[serde(default = "default_pair_timeout_secs")]
    pub poll_timeout_secs: u64,
    #[serde(default = "default_pair_interval_ms")]
    pub poll_interval_ms: u64,
}

#[derive(Debug, Clone)]
struct PendingRemotePairing {
    profile_id: String,
    canonical_base_url: String,
    poll_token: String,
    server_fingerprint: String,
    server_pubkey_ed25519: String,
    expires_at: Instant,
}

struct PendingPairingGuard<'a> {
    map: &'a Mutex<HashMap<String, PendingRemotePairing>>,
    request_id: String,
}

impl Drop for PendingPairingGuard<'_> {
    fn drop(&mut self) {
        if let Ok(mut guard) = self.map.lock() {
            guard.remove(&self.request_id);
        }
    }
}

pub fn validate_pair_request_id(raw: &str) -> Result<String, DesktopError> {
    let trimmed = raw.trim();
    if trimmed.is_empty()
        || trimmed.len() > MAX_PAIR_REQUEST_ID_LEN
        || !trimmed
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
    {
        return Err(DesktopError::invalid_argument(
            "pairing request_id must be 1..=128 ASCII alphanumeric, hyphen, or underscore characters",
        ));
    }
    Ok(trimmed.to_string())
}

#[derive(Debug, Clone, Deserialize)]
pub struct PairRemoteRequest {
    pub profile_id: String,
    pub base_url: String,
    pub setup_code: String,
    pub device_name: String,
    #[serde(default)]
    pub expected_fingerprint: Option<String>,
    #[serde(default)]
    pub requested_capabilities: Vec<String>,
    #[serde(default = "default_pair_timeout_secs")]
    pub poll_timeout_secs: u64,
    #[serde(default = "default_pair_interval_ms")]
    pub poll_interval_ms: u64,
}

fn default_pair_timeout_secs() -> u64 {
    60
}

fn default_pair_interval_ms() -> u64 {
    500
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct PairRemoteResult {
    pub profile_id: String,
    pub device_id: String,
    pub server_fingerprint: String,
    pub paired: bool,
}

#[derive(Debug, Clone, Deserialize)]
pub struct ApiRequestInput {
    pub profile_id: String,
    pub method: String,
    pub path: String,
    #[serde(default)]
    pub headers: HashMap<String, String>,
    #[serde(default)]
    pub body: Option<String>,
    #[serde(default)]
    pub body_base64: Option<String>,
    #[serde(default)]
    pub response_encoding: Option<String>,
    #[serde(default)]
    pub skip_identity_cache: bool,
    #[serde(default)]
    pub timeout_ms: Option<u64>,
    #[serde(default)]
    pub request_id: Option<String>,
}

pub fn validate_api_request_id(raw: &str) -> Result<String, DesktopError> {
    let trimmed = raw.trim();
    if trimmed.is_empty()
        || trimmed.len() > MAX_API_REQUEST_ID_LEN
        || !trimmed
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
    {
        return Err(DesktopError::invalid_argument(
            "request_id must be 1..=128 ASCII alphanumeric, hyphen, or underscore characters",
        ));
    }
    Ok(trimmed.to_string())
}

struct InflightRequestGuard<'a> {
    map: &'a Mutex<HashMap<String, (u64, oneshot::Sender<()>)>>,
    request_id: Option<(String, u64)>,
}

impl Drop for InflightRequestGuard<'_> {
    fn drop(&mut self) {
        if let Some((ref id, generation)) = self.request_id {
            if let Ok(mut guard) = self.map.lock() {
                if matches!(guard.get(id), Some((stored_gen, _)) if *stored_gen == generation) {
                    guard.remove(id);
                }
            }
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum ResponseEncoding {
    Utf8,
    Base64,
}

fn parse_response_encoding(raw: Option<&str>) -> Result<ResponseEncoding, DesktopError> {
    match raw.map(str::trim) {
        None | Some("") | Some("utf8") => Ok(ResponseEncoding::Utf8),
        Some("base64") => Ok(ResponseEncoding::Base64),
        Some(_) => Err(DesktopError::invalid_argument(
            "unsupported response_encoding; expected utf8 or base64",
        )),
    }
}

pub fn decode_api_request_body(
    body: Option<String>,
    body_base64: Option<String>,
) -> Result<Option<Vec<u8>>, DesktopError> {
    match (body, body_base64) {
        (Some(_), Some(_)) => Err(DesktopError::invalid_argument(
            "API request cannot specify both body and body_base64",
        )),
        (None, Some(encoded)) => BASE64.decode(encoded.trim()).map(Some).map_err(|_| {
            DesktopError::invalid_argument("API request body_base64 is not valid base64")
        }),
        (Some(text), None) => Ok(Some(text.into_bytes())),
        (None, None) => Ok(None),
    }
}

pub fn classify_ws_close_reason(frame: Option<&CloseFrame>) -> &'static str {
    match frame {
        Some(f) if u16::from(f.code) == WS_CLOSE_DEVICE_REVOKED => "device_revoked",
        Some(f) if u16::from(f.code) == WS_CLOSE_TOO_MANY_SOCKETS => "too_many_sockets",
        _ => "closed",
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ApiResponseOutput {
    pub status: u16,
    pub headers: HashMap<String, String>,
    pub body: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub body_base64: Option<String>,
}

#[derive(Debug, Serialize)]
struct PairRedeemPayload<'a> {
    setup_code: &'a str,
    device_name: &'a str,
    platform: &'a str,
    public_key_alg: &'a str,
    public_key_b64: &'a str,
    requested_capabilities: &'a [String],
    #[serde(rename = "match", skip_serializing_if = "Option::is_none")]
    match_version: Option<u8>,
}

#[derive(Debug, Deserialize)]
struct PairRedeemResponse {
    request_id: String,
    poll_token: String,
    #[serde(default)]
    expires_at: String,
}

pub fn normalize_pair_raw_public_key(
    key_alg: &str,
    key_bytes: &[u8],
) -> Result<Vec<u8>, DesktopError> {
    let alg = key_alg.trim().to_ascii_lowercase();
    match alg.as_str() {
        "ed25519" => {
            if key_bytes.len() == 32 {
                return Ok(key_bytes.to_vec());
            }
            if key_bytes.len() == 44 && key_bytes.starts_with(&ED25519_SPKI_PREFIX) {
                return Ok(key_bytes[ED25519_SPKI_PREFIX.len()..].to_vec());
            }
            Err(DesktopError::invalid_argument(
                "invalid ed25519 public key encoding",
            ))
        }
        "ecdsa_p256" => {
            if key_bytes.len() == 65 && key_bytes[0] == 0x04 {
                return Ok(key_bytes.to_vec());
            }
            if key_bytes.len() == 91
                && key_bytes.starts_with(&P256_SPKI_PREFIX)
                && key_bytes[P256_SPKI_PREFIX.len()] == 0x04
            {
                return Ok(key_bytes[P256_SPKI_PREFIX.len()..].to_vec());
            }
            Err(DesktopError::invalid_argument(
                "invalid ecdsa_p256 public key encoding",
            ))
        }
        _ => Err(DesktopError::invalid_argument(
            "unsupported public key algorithm for pair match number",
        )),
    }
}

pub fn compute_pair_match_number(
    request_id: &str,
    key_alg: &str,
    public_key_b64: &str,
    server_fingerprint: &str,
) -> Result<String, DesktopError> {
    let req_id = request_id.trim();
    let alg = key_alg.trim().to_ascii_lowercase();
    let fp = server_fingerprint.trim().to_ascii_lowercase();
    if req_id.is_empty() || req_id.contains('\0') {
        return Err(DesktopError::invalid_argument("invalid request_id"));
    }
    if fp.is_empty() || fp.contains('\0') {
        return Err(DesktopError::invalid_argument("invalid server_fingerprint"));
    }
    let decoded = BASE64
        .decode(public_key_b64.trim())
        .map_err(|_| DesktopError::invalid_argument("public_key_b64 must be valid base64"))?;
    let raw_key = normalize_pair_raw_public_key(&alg, &decoded)?;
    let mut hasher = Sha256::new();
    hasher.update(PAIR_MATCH_DOMAIN.as_bytes());
    hasher.update([0u8]);
    hasher.update(req_id.as_bytes());
    hasher.update([0u8]);
    hasher.update(alg.as_bytes());
    hasher.update([0u8]);
    hasher.update(&raw_key);
    hasher.update([0u8]);
    hasher.update(fp.as_bytes());
    let digest = hasher.finalize();
    let prefix: [u8; 8] = digest[..8]
        .try_into()
        .map_err(|_| DesktopError::new(ErrorCode::Internal, "sha256 digest length mismatch"))?;
    let num = (u64::from_be_bytes(prefix) % 90) + 10;
    Ok(num.to_string())
}

#[derive(Debug, Deserialize)]
struct PairStatusResponse {
    state: String,
    #[serde(default)]
    device_id: String,
    #[serde(default)]
    credential: String,
}

pub fn desktop_platform_name() -> &'static str {
    match std::env::consts::OS {
        "macos" => "macos",
        "windows" => "windows",
        _ => "linux",
    }
}

pub fn generate_identity_nonce_hex() -> String {
    let mut raw = [0u8; 16];
    rand::rngs::OsRng.fill_bytes(&mut raw);
    hex::encode(raw)
}

pub fn verify_server_identity_proof(
    proof: &IdentityProof,
    expected_nonce_hex: &str,
    expected_base_url: &str,
    pinned_fingerprint: Option<&str>,
) -> Result<VerifiedServerIdentity, DesktopError> {
    if proof.nonce != expected_nonce_hex {
        return Err(DesktopError::new(
            ErrorCode::IdentityMismatch,
            "server identity nonce mismatch",
        ));
    }
    let nonce_bytes = decode_identity_nonce(expected_nonce_hex)?;
    let allow_loopback = is_loopback_url(expected_base_url)?;
    let expected_canonical = canonicalize_base_url(expected_base_url, allow_loopback)?;
    let proof_canonical = canonicalize_base_url(&proof.public_base_url, allow_loopback)?;
    if expected_canonical != proof_canonical {
        return Err(DesktopError::new(
            ErrorCode::IdentityMismatch,
            "server identity public_base_url mismatch",
        ));
    }

    let pub_bytes = BASE64
        .decode(proof.public_key_ed25519.trim())
        .map_err(|_| {
            DesktopError::new(
                ErrorCode::IdentityMismatch,
                "invalid server Ed25519 public key encoding",
            )
        })?;
    let pub_arr: [u8; 32] = pub_bytes.as_slice().try_into().map_err(|_| {
        DesktopError::new(
            ErrorCode::IdentityMismatch,
            "server Ed25519 public key must be 32 bytes",
        )
    })?;
    if is_small_order_ed25519(&pub_arr) {
        return Err(DesktopError::new(
            ErrorCode::IdentityMismatch,
            "server Ed25519 public key is a small-order point",
        ));
    }

    let computed_fp = format!("sha256:{}", hex::encode(Sha256::digest(pub_arr)));
    let proof_fp = proof.fingerprint.trim().to_ascii_lowercase();
    if !is_valid_fingerprint(&proof_fp)
        || computed_fp
            .as_bytes()
            .ct_eq(proof_fp.as_bytes())
            .unwrap_u8()
            != 1
    {
        return Err(DesktopError::new(
            ErrorCode::FingerprintMismatch,
            "server identity fingerprint does not match public key",
        ));
    }

    if let Some(pinned) = pinned_fingerprint {
        let pinned_norm = pinned.trim().to_ascii_lowercase();
        if !is_valid_fingerprint(&pinned_norm)
            || pinned_norm
                .as_bytes()
                .ct_eq(computed_fp.as_bytes())
                .unwrap_u8()
                != 1
        {
            return Err(DesktopError::new(
                ErrorCode::FingerprintMismatch,
                "pinned server fingerprint mismatch",
            ));
        }
    }

    let sig_bytes = BASE64.decode(proof.signature.trim()).map_err(|_| {
        DesktopError::new(
            ErrorCode::SignatureInvalid,
            "invalid server identity signature encoding",
        )
    })?;
    let sig_arr: [u8; 64] = sig_bytes.as_slice().try_into().map_err(|_| {
        DesktopError::new(
            ErrorCode::SignatureInvalid,
            "server identity signature must be 64 bytes",
        )
    })?;
    let verifying_key = VerifyingKey::from_bytes(&pub_arr).map_err(|_| {
        DesktopError::new(
            ErrorCode::IdentityMismatch,
            "invalid server Ed25519 public key",
        )
    })?;
    let signature = Signature::from_bytes(&sig_arr);
    let mut msg = Vec::with_capacity(
        IDENTITY_CHALLENGE_PREFIX.len() + 2 + nonce_bytes.len() + expected_canonical.len(),
    );
    msg.extend_from_slice(IDENTITY_CHALLENGE_PREFIX.as_bytes());
    msg.push(0);
    msg.extend_from_slice(&nonce_bytes);
    msg.push(0);
    msg.extend_from_slice(expected_canonical.as_bytes());
    verifying_key.verify_strict(&msg, &signature).map_err(|_| {
        DesktopError::new(
            ErrorCode::SignatureInvalid,
            "server Ed25519 identity signature verification failed",
        )
    })?;

    Ok(VerifiedServerIdentity {
        protocol_version: proof.protocol_version,
        fingerprint: computed_fp,
        public_key_ed25519: BASE64.encode(pub_arr),
        public_base_url: expected_canonical,
        api_level: proof.api_level,
        boot_id: proof.boot_id.clone(),
    })
}

fn decode_identity_nonce(nonce_hex: &str) -> Result<Vec<u8>, DesktopError> {
    if nonce_hex.len() < 16
        || nonce_hex.len() > 64
        || nonce_hex.len() % 2 != 0
        || !nonce_hex
            .bytes()
            .all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'))
    {
        return Err(DesktopError::invalid_argument(
            "identity nonce must be 16..=64 lowercase hex chars",
        ));
    }
    hex::decode(nonce_hex)
        .map_err(|_| DesktopError::invalid_argument("identity nonce is not valid hex"))
}

fn is_forbidden_request_header(name: &str) -> bool {
    let lower = name.to_ascii_lowercase();
    matches!(
        lower.as_str(),
        "authorization"
            | "cookie"
            | "host"
            | "origin"
            | "content-length"
            | "transfer-encoding"
            | "connection"
            | "upgrade"
            | "x-aura-client-platform"
            | "x-aura-client-version"
    ) || lower.starts_with("x-forwarded-")
        || lower.starts_with("sec-fetch-")
        || lower.starts_with("proxy-")
}

fn desktop_client_headers() -> Result<[(HeaderName, HeaderValue); 2], DesktopError> {
    let platform_name = HeaderName::from_static(HEADER_CLIENT_PLATFORM);
    let platform_val = HeaderValue::from_static(DESKTOP_CLIENT_PLATFORM);
    let version_name = HeaderName::from_static(HEADER_CLIENT_VERSION);
    let version_val = HeaderValue::from_str(DESKTOP_CLIENT_VERSION).map_err(|_| {
        DesktopError::new(ErrorCode::Internal, "invalid desktop client version header")
    })?;
    Ok([(platform_name, platform_val), (version_name, version_val)])
}

struct CachedVerification {
    fingerprint: String,
    verified_at: Instant,
}

pub struct TransportService {
    client: Client,
    api_client: Client,
    keychain: KeychainService,
    verified_cache: Mutex<HashMap<String, CachedVerification>>,
    pending_pairings: Mutex<HashMap<String, PendingRemotePairing>>,
    inflight_requests: Mutex<HashMap<String, (u64, oneshot::Sender<()>)>>,
    next_request_gen: AtomicU64,
}

impl TransportService {
    pub fn new(keychain: KeychainService) -> Result<Self, DesktopError> {
        let client = Client::builder()
            .redirect(reqwest::redirect::Policy::none())
            .connect_timeout(Duration::from_secs(10))
            .timeout(Duration::from_secs(30))
            .build()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "failed to build HTTP client"))?;
        let api_client = Client::builder()
            .redirect(reqwest::redirect::Policy::none())
            .connect_timeout(Duration::from_secs(10))
            .build()
            .map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "failed to build API HTTP client")
            })?;
        Ok(Self {
            client,
            api_client,
            keychain,
            verified_cache: Mutex::new(HashMap::new()),
            pending_pairings: Mutex::new(HashMap::new()),
            inflight_requests: Mutex::new(HashMap::new()),
            next_request_gen: AtomicU64::new(1),
        })
    }

    pub fn cancel_api_request(&self, request_id: &str) -> Result<bool, DesktopError> {
        let validated = validate_api_request_id(request_id)?;
        let tx = self
            .inflight_requests
            .lock()
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "inflight requests lock poisoned"))?
            .remove(&validated);
        if let Some((_, sender)) = tx {
            let _ = sender.send(());
            return Ok(true);
        }
        Ok(false)
    }

    pub fn invalidate_profile(&self, profile_id: &str) {
        let prefix = format!("{profile_id}|");
        if let Ok(mut guard) = self.verified_cache.lock() {
            guard.retain(|k, _| !k.starts_with(&prefix));
        }
    }

    pub fn disconnect_profile(
        &self,
        profile_id: &str,
        clear_credentials: bool,
    ) -> Result<(), DesktopError> {
        self.invalidate_profile(profile_id);
        if clear_credentials {
            self.keychain.purge_profile_secrets(profile_id)?;
        }
        Ok(())
    }

    pub fn resolve_authoritative_fingerprint(
        &self,
        profile: &DesktopProfile,
    ) -> Result<String, DesktopError> {
        let kc = self.keychain.load_pinned_fingerprint(&profile.id)?;
        let prof = profile
            .pinned_fingerprint
            .as_deref()
            .map(|s| s.trim().to_ascii_lowercase())
            .filter(|s| !s.is_empty());
        match (kc, prof) {
            (Some(k), Some(p)) => {
                if k.as_bytes().ct_eq(p.as_bytes()).unwrap_u8() != 1 {
                    return Err(DesktopError::new(
                        ErrorCode::FingerprintMismatch,
                        "keychain pinned fingerprint disagrees with profile metadata",
                    ));
                }
                Ok(k)
            }
            (Some(k), None) => Ok(k),
            (None, Some(p)) => Ok(p),
            (None, None) => Err(DesktopError::new(
                ErrorCode::FingerprintMismatch,
                "profile has no pinned server fingerprint",
            )),
        }
    }

    pub async fn verify_server_identity(
        &self,
        base_url: &str,
        pinned_fingerprint: Option<&str>,
    ) -> Result<VerifiedServerIdentity, DesktopError> {
        let allow_loopback = is_loopback_url(base_url)?;
        let canonical = canonicalize_base_url(base_url, allow_loopback)?;
        let nonce = generate_identity_nonce_hex();
        let url = format!("{canonical}/v1/app/identity?nonce={nonce}");
        let resp = self.client.get(&url).send().await.map_err(|_| {
            DesktopError::new(
                ErrorCode::TransportFailed,
                "failed to fetch server identity proof",
            )
        })?;
        if !resp.status().is_success() {
            return Err(DesktopError::new(
                ErrorCode::IdentityMismatch,
                format!(
                    "server identity endpoint returned status {}",
                    resp.status().as_u16()
                ),
            ));
        }
        let proof: IdentityProof = read_bounded_json(
            resp,
            MAX_CONTROL_JSON_BYTES,
            ErrorCode::IdentityMismatch,
            "malformed server identity response",
        )
        .await?;
        verify_server_identity_proof(&proof, &nonce, &canonical, pinned_fingerprint)
    }

    pub async fn pair_remote_start(
        &self,
        req: PairRemoteStartRequest,
    ) -> Result<PairRemoteStarted, DesktopError> {
        let allow_loopback = is_loopback_url(&req.base_url)?;
        let canonical = canonicalize_base_url(&req.base_url, allow_loopback)?;
        let setup_code = req.setup_code.trim();
        let device_name = req.device_name.trim();
        if setup_code.is_empty() || device_name.is_empty() {
            return Err(DesktopError::invalid_argument(
                "setup_code and device_name are required",
            ));
        }

        let verified = self
            .verify_server_identity(&canonical, req.expected_fingerprint.as_deref())
            .await?;

        let pubkey_b64 = self
            .keychain
            .generate_or_load_ed25519_pubkey(&req.profile_id)?;
        let caps = if req.requested_capabilities.is_empty() {
            vec![
                "chat".to_string(),
                "approvals".to_string(),
                "canvas".to_string(),
                "voice".to_string(),
                "config_admin".to_string(),
            ]
        } else {
            req.requested_capabilities.clone()
        };

        let match_version = if verified.api_level >= PAIR_MATCH_MIN_API_LEVEL {
            Some(1u8)
        } else {
            None
        };

        let redeem_resp = self
            .client
            .post(format!("{canonical}/v1/app/pair/redeem"))
            .json(&PairRedeemPayload {
                setup_code,
                device_name,
                platform: desktop_platform_name(),
                public_key_alg: "ed25519",
                public_key_b64: &pubkey_b64,
                requested_capabilities: &caps,
                match_version,
            })
            .send()
            .await
            .map_err(|_| {
                DesktopError::new(ErrorCode::TransportFailed, "pairing redeem request failed")
            })?;
        if !redeem_resp.status().is_success() {
            return Err(DesktopError::new(
                ErrorCode::TransportFailed,
                format!(
                    "pairing redeem rejected with status {}",
                    redeem_resp.status().as_u16()
                ),
            ));
        }
        let redeem: PairRedeemResponse = read_bounded_json(
            redeem_resp,
            MAX_CONTROL_JSON_BYTES,
            ErrorCode::TransportFailed,
            "malformed pairing redeem response",
        )
        .await?;
        if redeem.poll_token.trim().is_empty() {
            return Err(DesktopError::new(
                ErrorCode::TransportFailed,
                "incomplete pairing redeem response",
            ));
        }
        let request_id = validate_pair_request_id(&redeem.request_id)?;

        let match_number =
            compute_pair_match_number(&request_id, "ed25519", &pubkey_b64, &verified.fingerprint)?;

        {
            let now = Instant::now();
            let mut guard = self.pending_pairings.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "pending pairings lock poisoned")
            })?;
            guard.retain(|_, entry| entry.expires_at > now);
            if !guard.contains_key(&request_id) && guard.len() >= MAX_PENDING_PAIRINGS {
                if let Some(oldest_key) = guard
                    .iter()
                    .min_by_key(|(_, entry)| entry.expires_at)
                    .map(|(k, _)| k.clone())
                {
                    guard.remove(&oldest_key);
                }
            }
            guard.insert(
                request_id.clone(),
                PendingRemotePairing {
                    profile_id: req.profile_id.clone(),
                    canonical_base_url: canonical,
                    poll_token: redeem.poll_token,
                    server_fingerprint: verified.fingerprint.clone(),
                    server_pubkey_ed25519: verified.public_key_ed25519,
                    expires_at: now + PENDING_PAIRING_TTL,
                },
            );
        }

        Ok(PairRemoteStarted {
            profile_id: req.profile_id,
            request_id,
            server_fingerprint: verified.fingerprint,
            match_number,
            expires_at: redeem.expires_at,
        })
    }

    pub async fn pair_remote_wait(
        &self,
        req: PairRemoteWaitRequest,
        profiles: Option<&ProfileStore>,
    ) -> Result<PairRemoteResult, DesktopError> {
        let request_id = validate_pair_request_id(&req.request_id)?;
        let pending = {
            let now = Instant::now();
            let mut guard = self.pending_pairings.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "pending pairings lock poisoned")
            })?;
            guard.retain(|_, entry| entry.expires_at > now);
            guard.get(&request_id).cloned().ok_or_else(|| {
                DesktopError::invalid_argument("unknown or cancelled pairing request_id")
            })?
        };
        let _cleanup_guard = PendingPairingGuard {
            map: &self.pending_pairings,
            request_id: request_id.clone(),
        };

        let deadline = Instant::now() + Duration::from_secs(req.poll_timeout_secs.clamp(1, 600));
        let interval = Duration::from_millis(req.poll_interval_ms.clamp(25, 5000));
        let status_url = format!(
            "{}/v1/app/pair/status/{request_id}",
            pending.canonical_base_url
        );

        loop {
            let still_pending = self
                .pending_pairings
                .lock()
                .map(|g| g.contains_key(&request_id))
                .unwrap_or(false);
            if !still_pending {
                return Err(DesktopError::new(
                    ErrorCode::TransportFailed,
                    "pairing request was cancelled",
                ));
            }
            let poll_resp = self
                .client
                .get(&status_url)
                .header(AUTHORIZATION, format!("Bearer {}", pending.poll_token))
                .send()
                .await
                .map_err(|_| {
                    DesktopError::new(ErrorCode::TransportFailed, "pairing status poll failed")
                })?;
            if !poll_resp.status().is_success() {
                return Err(DesktopError::new(
                    ErrorCode::TransportFailed,
                    format!(
                        "pairing status poll failed with status {}",
                        poll_resp.status().as_u16()
                    ),
                ));
            }
            let status: PairStatusResponse = read_bounded_json(
                poll_resp,
                MAX_CONTROL_JSON_BYTES,
                ErrorCode::TransportFailed,
                "malformed pairing status response",
            )
            .await?;
            match status.state.as_str() {
                "approved" => {
                    if status.credential.trim().is_empty() || status.device_id.trim().is_empty() {
                        return Err(DesktopError::new(
                            ErrorCode::TransportFailed,
                            "approved pairing response missing credential or device_id",
                        ));
                    }
                    self.keychain
                        .store_bearer_token(&pending.profile_id, &status.credential)?;
                    self.keychain.store_pinned_fingerprint(
                        &pending.profile_id,
                        &pending.server_fingerprint,
                    )?;
                    self.keychain.store_server_pubkey_b64(
                        &pending.profile_id,
                        &pending.server_pubkey_ed25519,
                    )?;
                    self.keychain
                        .store_device_id(&pending.profile_id, &status.device_id)?;
                    if let Some(store) = profiles {
                        let _ = store.update_pairing_metadata(
                            &pending.profile_id,
                            &status.device_id,
                            &pending.server_fingerprint,
                        );
                    }
                    self.record_verified(
                        &pending.profile_id,
                        &pending.canonical_base_url,
                        &pending.server_fingerprint,
                    );
                    return Ok(PairRemoteResult {
                        profile_id: pending.profile_id,
                        device_id: status.device_id,
                        server_fingerprint: pending.server_fingerprint,
                        paired: true,
                    });
                }
                "pending" => {
                    if Instant::now() >= deadline {
                        let _ = self.pair_remote_cancel(&request_id).await;
                        return Err(DesktopError::new(
                            ErrorCode::TransportFailed,
                            "pairing approval timed out",
                        ));
                    }
                    tokio::time::sleep(interval).await;
                }
                other => {
                    return Err(DesktopError::new(
                        ErrorCode::TransportFailed,
                        format!("pairing ended in state {other}"),
                    ));
                }
            }
        }
    }

    pub async fn pair_remote_cancel(&self, request_id: &str) -> Result<(), DesktopError> {
        if request_id.trim().is_empty() {
            return Ok(());
        }
        let validated = validate_pair_request_id(request_id)?;
        let pending = self
            .pending_pairings
            .lock()
            .ok()
            .and_then(|mut g| g.remove(&validated));
        if let Some(p) = pending {
            let cancel_url = format!("{}/v1/app/pair/{validated}/cancel", p.canonical_base_url);
            let _ = self
                .client
                .post(&cancel_url)
                .header(AUTHORIZATION, format!("Bearer {}", p.poll_token))
                .send()
                .await;
        }
        Ok(())
    }

    pub async fn pair_remote(
        &self,
        req: PairRemoteRequest,
        profiles: Option<&ProfileStore>,
    ) -> Result<PairRemoteResult, DesktopError> {
        let started = self
            .pair_remote_start(PairRemoteStartRequest {
                profile_id: req.profile_id,
                base_url: req.base_url,
                setup_code: req.setup_code,
                device_name: req.device_name,
                expected_fingerprint: req.expected_fingerprint,
                requested_capabilities: req.requested_capabilities,
            })
            .await?;
        self.pair_remote_wait(
            PairRemoteWaitRequest {
                request_id: started.request_id,
                poll_timeout_secs: req.poll_timeout_secs,
                poll_interval_ms: req.poll_interval_ms,
            },
            profiles,
        )
        .await
    }

    pub async fn dispatch_node_panic(
        &self,
        profile: &DesktopProfile,
        device_id: &str,
        reason: &str,
    ) -> Result<ApiResponseOutput, DesktopError> {
        let trimmed_id = device_id.trim();
        if trimmed_id.is_empty()
            || trimmed_id.len() > 64
            || !trimmed_id
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
        {
            return Err(DesktopError::invalid_argument(
                "device_id must be 1..=64 ASCII alphanumeric, hyphen, or underscore characters",
            ));
        }
        let target_base = profile
            .primary_station_url
            .as_deref()
            .or(profile.mesh_remote_url.as_deref())
            .unwrap_or(profile.base_url.as_str());
        let mut target_profile = profile.clone();
        target_profile.base_url = target_base.to_string();

        let mut headers = HashMap::new();
        headers.insert("Content-Type".to_string(), "application/json".to_string());
        let body = serde_json::json!({
            "reason": reason,
        })
        .to_string();
        self.api_request(
            &target_profile,
            ApiRequestInput {
                profile_id: profile.id.clone(),
                method: "POST".to_string(),
                path: format!("/v1/app/node/{trimmed_id}/panic"),
                headers,
                body: Some(body),
                body_base64: None,
                response_encoding: None,
                skip_identity_cache: false,
                timeout_ms: None,
                request_id: None,
            },
        )
        .await
    }

    pub async fn dispatch_relay_disconnect(
        &self,
        profile: &DesktopProfile,
    ) -> Result<ApiResponseOutput, DesktopError> {
        self.api_request(
            profile,
            ApiRequestInput {
                profile_id: profile.id.clone(),
                method: "POST".to_string(),
                path: "/v1/app/relay/disconnect".to_string(),
                headers: HashMap::new(),
                body: None,
                body_base64: None,
                response_encoding: None,
                skip_identity_cache: false,
                timeout_ms: None,
                request_id: None,
            },
        )
        .await
    }

    pub async fn api_request(
        &self,
        profile: &DesktopProfile,
        input: ApiRequestInput,
    ) -> Result<ApiResponseOutput, DesktopError> {
        validate_relative_api_path(&input.path)?;
        let path_without_query = input.path.split('?').next().unwrap_or(&input.path);
        if path_without_query == "/v1/app/web/logout" {
            return Err(DesktopError::invalid_argument(
                "desktop runtime uses profile_disconnect instead of cookie-only web logout",
            ));
        }
        let method = Method::from_bytes(input.method.trim().to_ascii_uppercase().as_bytes())
            .map_err(|_| DesktopError::invalid_argument("invalid HTTP method"))?;
        let request_body = decode_api_request_body(input.body, input.body_base64)?;
        let response_encoding = parse_response_encoding(input.response_encoding.as_deref())?;
        let effective_timeout_ms = input
            .timeout_ms
            .unwrap_or(DEFAULT_API_REQUEST_TIMEOUT_MS)
            .clamp(MIN_API_REQUEST_TIMEOUT_MS, MAX_API_REQUEST_TIMEOUT_MS);
        let validated_request_id = match input.request_id.as_deref() {
            Some(raw) if !raw.trim().is_empty() => Some(validate_api_request_id(raw)?),
            _ => None,
        };
        let (cancel_rx, guard_entry) = if let Some(req_id) = validated_request_id {
            let generation = self.next_request_gen.fetch_add(1, Ordering::Relaxed);
            let (tx, rx) = oneshot::channel();
            let mut guard = self.inflight_requests.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "inflight requests lock poisoned")
            })?;
            if let Some((_, prev)) = guard.insert(req_id.clone(), (generation, tx)) {
                let _ = prev.send(());
            }
            (Some(rx), Some((req_id, generation)))
        } else {
            (None, None)
        };
        let _inflight_guard = InflightRequestGuard {
            map: &self.inflight_requests,
            request_id: guard_entry,
        };

        let pinned = self.resolve_authoritative_fingerprint(profile)?;

        self.ensure_identity_verified(
            &profile.id,
            &profile.base_url,
            &pinned,
            input.skip_identity_cache,
        )
        .await?;

        let bearer = self.keychain.load_bearer_token(&profile.id)?;
        let url = join_same_origin_url(&profile.base_url, &input.path)?;
        let mut headers = HeaderMap::new();
        for (k, v) in &input.headers {
            if is_forbidden_request_header(k) {
                continue;
            }
            let name = HeaderName::from_bytes(k.as_bytes())
                .map_err(|_| DesktopError::invalid_argument("invalid header name"))?;
            let val = HeaderValue::from_str(v)
                .map_err(|_| DesktopError::invalid_argument("invalid header value"))?;
            headers.insert(name, val);
        }
        let auth_val = HeaderValue::from_str(&format!("Bearer {}", bearer.as_str()))
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "invalid bearer token header"))?;
        headers.insert(AUTHORIZATION, auth_val);
        for (name, val) in desktop_client_headers()? {
            headers.insert(name, val);
        }

        let mut req_builder = self
            .api_client
            .request(method, &url)
            .headers(headers)
            .timeout(Duration::from_millis(effective_timeout_ms));
        if let Some(bytes) = request_body {
            req_builder = req_builder.body(bytes);
        }

        let execute = async move {
            let mut resp = req_builder.send().await.map_err(|err| {
                if err.is_timeout() {
                    DesktopError::new(ErrorCode::TransportFailed, "proxied API request timed out")
                } else {
                    DesktopError::new(ErrorCode::TransportFailed, "proxied API request failed")
                }
            })?;
            let status = resp.status().as_u16();
            let mut resp_headers = HashMap::new();
            for (k, v) in resp.headers() {
                let key = k.as_str().to_ascii_lowercase();
                if key == "authorization" || key == "set-cookie" {
                    continue;
                }
                if let Ok(val) = v.to_str() {
                    resp_headers.insert(key, val.to_string());
                }
            }

            let mut buf = Vec::new();
            while let Some(chunk) = resp.chunk().await.map_err(|_| {
                DesktopError::new(
                    ErrorCode::TransportFailed,
                    "failed reading API response body",
                )
            })? {
                if buf.len().saturating_add(chunk.len()) > MAX_API_RESPONSE_BYTES {
                    return Err(DesktopError::new(
                        ErrorCode::TransportFailed,
                        "API response exceeded maximum allowed size",
                    ));
                }
                buf.extend_from_slice(&chunk);
            }
            let (body, body_base64) = match response_encoding {
                ResponseEncoding::Utf8 => (String::from_utf8_lossy(&buf).into_owned(), None),
                ResponseEncoding::Base64 => (String::new(), Some(BASE64.encode(&buf))),
            };
            Ok(ApiResponseOutput {
                status,
                headers: resp_headers,
                body,
                body_base64,
            })
        };

        let timed = tokio::time::timeout(Duration::from_millis(effective_timeout_ms), execute);
        match cancel_rx {
            Some(rx) => {
                tokio::select! {
                    _ = rx => Err(DesktopError::new(ErrorCode::TransportFailed, "API request cancelled")),
                    res = timed => match res {
                        Ok(inner) => inner,
                        Err(_) => Err(DesktopError::new(ErrorCode::TransportFailed, "proxied API request timed out")),
                    },
                }
            }
            None => match timed.await {
                Ok(inner) => inner,
                Err(_) => Err(DesktopError::new(
                    ErrorCode::TransportFailed,
                    "proxied API request timed out",
                )),
            },
        }
    }

    pub async fn ensure_identity_verified(
        &self,
        profile_id: &str,
        base_url: &str,
        pinned_fingerprint: &str,
        force_refresh: bool,
    ) -> Result<(), DesktopError> {
        let cache_key = format!("{profile_id}|{base_url}");
        if !force_refresh {
            if let Ok(guard) = self.verified_cache.lock() {
                if let Some(cached) = guard.get(&cache_key) {
                    if cached.verified_at.elapsed() <= IDENTITY_CACHE_TTL
                        && cached
                            .fingerprint
                            .as_bytes()
                            .ct_eq(pinned_fingerprint.as_bytes())
                            .unwrap_u8()
                            == 1
                    {
                        return Ok(());
                    }
                }
            }
        }
        let verified = self
            .verify_server_identity(base_url, Some(pinned_fingerprint))
            .await?;
        let _ = self
            .keychain
            .store_server_pubkey_b64(profile_id, &verified.public_key_ed25519);
        self.record_verified(profile_id, base_url, &verified.fingerprint);
        Ok(())
    }

    fn record_verified(&self, profile_id: &str, base_url: &str, fingerprint: &str) {
        if let Ok(mut guard) = self.verified_cache.lock() {
            guard.insert(
                format!("{profile_id}|{base_url}"),
                CachedVerification {
                    fingerprint: fingerprint.to_string(),
                    verified_at: Instant::now(),
                },
            );
        }
    }
}

pub fn validate_relative_api_path(path: &str) -> Result<(), DesktopError> {
    if !path.starts_with('/') || path.starts_with("//") {
        return Err(DesktopError::invalid_argument(
            "API path must be a relative path starting with /",
        ));
    }
    if path.contains("..") || path.contains('\0') || path.contains('\\') {
        return Err(DesktopError::invalid_argument(
            "API path contains forbidden traversal or control characters",
        ));
    }
    if let Some((_, query)) = path.split_once('?') {
        for pair in query.split('&') {
            let key = pair.split('=').next().unwrap_or("");
            if key.eq_ignore_ascii_case("token") || key.eq_ignore_ascii_case("access_token") {
                return Err(DesktopError::invalid_argument(
                    "query-string token authentication is forbidden",
                ));
            }
        }
    }
    Ok(())
}

pub fn join_same_origin_url(base_url: &str, path: &str) -> Result<String, DesktopError> {
    let base = Url::parse(base_url)
        .map_err(|_| DesktopError::invalid_argument("invalid profile base_url"))?;
    let joined = Url::parse(&format!("{base_url}{path}"))
        .map_err(|_| DesktopError::invalid_argument("invalid joined request URL"))?;
    if base.scheme() != joined.scheme()
        || base.host_str() != joined.host_str()
        || base.port_or_known_default() != joined.port_or_known_default()
    {
        return Err(DesktopError::invalid_argument(
            "API path escaped configured profile origin",
        ));
    }
    Ok(joined.to_string())
}

pub trait WsFrameSink: Send + Sync {
    fn on_text(&self, connection_id: &str, text: String);
    fn on_binary(&self, connection_id: &str, bytes: Vec<u8>);
    fn on_closed(&self, connection_id: &str, reason: String);
}

struct ActiveWsConnection {
    generation: u64,
    tx: mpsc::Sender<Message>,
    task: JoinHandle<()>,
}

pub struct WsManager {
    keychain: KeychainService,
    connections: Arc<Mutex<HashMap<String, ActiveWsConnection>>>,
    next_gen: AtomicU64,
}

impl WsManager {
    pub fn new(keychain: KeychainService) -> Self {
        Self {
            keychain,
            connections: Arc::new(Mutex::new(HashMap::new())),
            next_gen: AtomicU64::new(1),
        }
    }

    pub async fn connect(
        &self,
        connection_id: &str,
        profile: &DesktopProfile,
        transport: &TransportService,
        path: &str,
        sink: Arc<dyn WsFrameSink>,
    ) -> Result<(), DesktopError> {
        validate_relative_api_path(path)?;
        let pinned = transport.resolve_authoritative_fingerprint(profile)?;
        transport
            .ensure_identity_verified(&profile.id, &profile.base_url, &pinned, false)
            .await?;

        let bearer = self.keychain.load_bearer_token(&profile.id)?;
        let ws_url = build_ws_url(&profile.base_url, path)?;
        let mut req = ws_url
            .into_client_request()
            .map_err(|_| DesktopError::new(ErrorCode::TransportFailed, "invalid WebSocket URL"))?;
        let auth = HeaderValue::from_str(&format!("Bearer {}", bearer.as_str()))
            .map_err(|_| DesktopError::new(ErrorCode::Internal, "invalid WS bearer header"))?;
        req.headers_mut().insert(AUTHORIZATION, auth);
        for (name, val) in desktop_client_headers()? {
            req.headers_mut().insert(name, val);
        }

        let (ws_stream, _) = connect_async(req).await.map_err(|_| {
            DesktopError::new(ErrorCode::TransportFailed, "WebSocket handshake failed")
        })?;
        let (mut writer, mut reader) = ws_stream.split();
        let (tx, mut rx) = mpsc::channel::<Message>(WS_OUTBOUND_CHANNEL_CAP);
        let conn_id = connection_id.to_string();
        let generation = self.next_gen.fetch_add(1, Ordering::Relaxed);
        let registry = Arc::clone(&self.connections);

        let task = tokio::spawn(async move {
            loop {
                tokio::select! {
                    maybe_out = rx.recv() => {
                        match maybe_out {
                            Some(msg) => {
                                let is_close = matches!(msg, Message::Close(_));
                                if writer.send(msg).await.is_err() || is_close {
                                    break;
                                }
                            }
                            None => {
                                let _ = writer.send(Message::Close(None)).await;
                                break;
                            }
                        }
                    }
                    maybe_in = reader.next() => {
                        match maybe_in {
                            Some(Ok(Message::Text(txt))) => {
                                sink.on_text(&conn_id, txt.to_string());
                            }
                            Some(Ok(Message::Binary(bin))) => {
                                sink.on_binary(&conn_id, bin.to_vec());
                            }
                            Some(Ok(Message::Close(frame))) => {
                                let reason = classify_ws_close_reason(frame.as_ref());
                                sink.on_closed(&conn_id, reason.to_string());
                                break;
                            }
                            None => {
                                sink.on_closed(&conn_id, "closed".to_string());
                                break;
                            }
                            Some(Ok(_)) => {}
                            Some(Err(_)) => {
                                sink.on_closed(&conn_id, "transport_error".to_string());
                                break;
                            }
                        }
                    }
                }
            }
            if let Ok(mut guard) = registry.lock() {
                if guard
                    .get(&conn_id)
                    .map(|c| c.generation == generation)
                    .unwrap_or(false)
                {
                    guard.remove(&conn_id);
                }
            }
        });

        let prev = {
            let mut guard = self.connections.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "WebSocket registry lock poisoned")
            })?;
            guard.insert(
                connection_id.to_string(),
                ActiveWsConnection {
                    generation,
                    tx,
                    task,
                },
            )
        };
        if let Some(old) = prev {
            old.task.abort();
        }
        Ok(())
    }

    pub async fn send_text(&self, connection_id: &str, text: String) -> Result<(), DesktopError> {
        let tx = {
            let guard = self.connections.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "WebSocket registry lock poisoned")
            })?;
            guard
                .get(connection_id)
                .map(|c| c.tx.clone())
                .ok_or_else(|| {
                    DesktopError::new(ErrorCode::TransportFailed, "WebSocket connection not found")
                })?
        };
        tx.send(Message::Text(text.into())).await.map_err(|_| {
            DesktopError::new(ErrorCode::TransportFailed, "WebSocket connection is closed")
        })
    }

    pub async fn send_binary(
        &self,
        connection_id: &str,
        bytes: Vec<u8>,
    ) -> Result<(), DesktopError> {
        let tx = {
            let guard = self.connections.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "WebSocket registry lock poisoned")
            })?;
            guard
                .get(connection_id)
                .map(|c| c.tx.clone())
                .ok_or_else(|| {
                    DesktopError::new(ErrorCode::TransportFailed, "WebSocket connection not found")
                })?
        };
        tx.send(Message::Binary(bytes.into())).await.map_err(|_| {
            DesktopError::new(ErrorCode::TransportFailed, "WebSocket connection is closed")
        })
    }

    pub async fn broadcast_text(&self, text: &str) -> usize {
        let senders: Vec<mpsc::Sender<Message>> = {
            let Ok(guard) = self.connections.lock() else {
                return 0;
            };
            guard.values().map(|c| c.tx.clone()).collect()
        };
        let mut sent = 0;
        for tx in senders {
            if tx
                .send(Message::Text(text.to_string().into()))
                .await
                .is_ok()
            {
                sent += 1;
            }
        }
        sent
    }

    pub async fn close(&self, connection_id: &str) -> Result<(), DesktopError> {
        let removed = {
            let mut guard = self.connections.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "WebSocket registry lock poisoned")
            })?;
            guard.remove(connection_id)
        };
        if let Some(conn) = removed {
            let _ = conn.tx.send(Message::Close(None)).await;
            conn.task.abort();
        }
        Ok(())
    }

    pub async fn close_all(&self) -> Result<usize, DesktopError> {
        let drained: Vec<ActiveWsConnection> = {
            let mut guard = self.connections.lock().map_err(|_| {
                DesktopError::new(ErrorCode::Internal, "WebSocket registry lock poisoned")
            })?;
            guard.drain().map(|(_, conn)| conn).collect()
        };
        let count = drained.len();
        for conn in drained {
            let _ = conn.tx.send(Message::Close(None)).await;
            conn.task.abort();
        }
        Ok(count)
    }

    pub fn active_count(&self) -> usize {
        self.connections.lock().map(|g| g.len()).unwrap_or(0)
    }
}

pub fn build_ws_url(base_url: &str, path: &str) -> Result<String, DesktopError> {
    let mut parsed = Url::parse(base_url)
        .map_err(|_| DesktopError::invalid_argument("invalid base_url for WebSocket"))?;
    let host = parsed
        .host_str()
        .ok_or_else(|| DesktopError::invalid_argument("WebSocket base_url missing host"))?
        .to_string();
    let ws_scheme = match parsed.scheme() {
        "https" => "wss",
        "http" => {
            if !is_loopback_host(&host) {
                return Err(DesktopError::invalid_argument(
                    "wss:// is required for non-loopback WebSocket endpoints",
                ));
            }
            "ws"
        }
        _ => {
            return Err(DesktopError::invalid_argument(
                "unsupported URL scheme for WebSocket",
            ))
        }
    };
    parsed
        .set_scheme(ws_scheme)
        .map_err(|_| DesktopError::invalid_argument("failed to derive WebSocket scheme"))?;
    let base = parsed.as_str().trim_end_matches('/');
    let joined = Url::parse(&format!("{base}{path}"))
        .map_err(|_| DesktopError::invalid_argument("invalid joined WebSocket URL"))?;
    if joined.scheme() != ws_scheme
        || joined.host_str() != parsed.host_str()
        || joined.port_or_known_default() != parsed.port_or_known_default()
    {
        return Err(DesktopError::invalid_argument(
            "WebSocket path escaped configured profile origin",
        ));
    }
    Ok(joined.to_string())
}

#[cfg(test)]
mod tests {
    use tokio_tungstenite::tungstenite::protocol::frame::coding::CloseCode;

    use super::*;

    #[test]
    fn decode_api_request_body_decodes_base64_preserving_exact_sha256() {
        let raw = vec![
            0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff, 0xfe, 0xed,
        ];
        let encoded = BASE64.encode(&raw);
        let decoded = decode_api_request_body(None, Some(encoded)).unwrap();
        let decoded = decoded.unwrap();
        assert_eq!(decoded, raw);
        assert_eq!(
            hex::encode(Sha256::digest(&decoded)),
            hex::encode(Sha256::digest(&raw))
        );
    }

    #[test]
    fn decode_api_request_body_rejects_invalid_base64_and_conflicting_bodies() {
        let bad = Some("!!!invalid-base64!!!".to_string());
        let invalid = decode_api_request_body(None, bad).unwrap_err();
        assert_eq!(invalid.code, ErrorCode::InvalidArgument);

        let text = Some("hello".to_string());
        let encoded = Some(BASE64.encode(b"world"));
        let conflict = decode_api_request_body(text, encoded).unwrap_err();
        assert_eq!(conflict.code, ErrorCode::InvalidArgument);

        let plain = decode_api_request_body(Some("hello".to_string()), None).unwrap();
        assert_eq!(plain, Some(b"hello".to_vec()));
        assert_eq!(decode_api_request_body(None, None).unwrap(), None);
    }

    #[test]
    fn classify_ws_close_reason_maps_4001_to_device_revoked() {
        let revoked = CloseFrame {
            code: CloseCode::from(4001u16),
            reason: String::from("revoked").into(),
        };
        assert_eq!(classify_ws_close_reason(Some(&revoked)), "device_revoked");

        let normal = CloseFrame {
            code: CloseCode::Normal,
            reason: String::from("done").into(),
        };
        assert_eq!(classify_ws_close_reason(Some(&normal)), "closed");
        assert_eq!(classify_ws_close_reason(None), "closed");
    }

    #[tokio::test]
    async fn api_request_rejects_cookie_only_web_logout_path() {
        let mem = Arc::new(crate::keychain::MemorySecretStore::new());
        let keychain = KeychainService::new(mem);
        let transport = TransportService::new(keychain).unwrap();
        let profile = DesktopProfile {
            id: "desktop_1".to_string(),
            name: "Desktop".to_string(),
            mode: crate::profiles::ConnectionMode::Local,
            base_url: "http://127.0.0.1:8285".to_string(),
            workspace_path: None,
            mesh_remote_url: None,
            device_id: Some("dev_1".to_string()),
            pinned_fingerprint: Some(format!("sha256:{}", "a".repeat(64))),
            device_role: crate::profiles::DeviceRole::Companion,
            remote_exec_enabled: false,
            workspaces: Vec::new(),
            primary_station_url: None,
            created_at: "2026-12-21T00:00:00Z".to_string(),
            updated_at: "2026-12-21T00:00:00Z".to_string(),
        };

        let err = transport
            .api_request(
                &profile,
                ApiRequestInput {
                    profile_id: "desktop_1".to_string(),
                    method: "POST".to_string(),
                    path: "/v1/app/web/logout".to_string(),
                    headers: HashMap::new(),
                    body: None,
                    body_base64: None,
                    response_encoding: None,
                    skip_identity_cache: false,
                    timeout_ms: None,
                    request_id: None,
                },
            )
            .await
            .unwrap_err();
        assert_eq!(err.code, ErrorCode::InvalidArgument);
    }

    #[test]
    fn disconnect_profile_invalidates_cache_and_optionally_purges_credentials() {
        let mem = Arc::new(crate::keychain::MemorySecretStore::new());
        let keychain = KeychainService::new(mem.clone());
        let transport = TransportService::new(keychain.clone()).unwrap();
        let fp = format!("sha256:{}", "b".repeat(64));

        keychain
            .store_bearer_token("prof_a", "aura_dev_tok")
            .unwrap();
        keychain.store_pinned_fingerprint("prof_a", &fp).unwrap();
        transport.record_verified("prof_a", "https://aura.example", &fp);

        transport.disconnect_profile("prof_a", false).unwrap();
        assert!(transport.verified_cache.lock().unwrap().is_empty());
        assert_eq!(
            keychain.load_bearer_token("prof_a").unwrap().as_str(),
            "aura_dev_tok"
        );

        transport.disconnect_profile("prof_a", true).unwrap();
        assert!(mem.snapshot_keys().is_empty());
    }

    #[tokio::test]
    async fn api_request_base64_response_preserves_binary_sha256() {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        use tokio::net::TcpListener;

        let png_bytes = vec![
            0x89u8, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff, 0xfe, 0xed, 0x80, 0x81,
        ];
        let expected_sha = hex::encode(Sha256::digest(&png_bytes));

        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let serve_bytes = png_bytes.clone();
        let server_task = tokio::spawn(async move {
            let (mut stream, _) = listener.accept().await.unwrap();
            let mut req_buf = [0u8; 2048];
            let _ = stream.read(&mut req_buf).await;
            let len = serve_bytes.len();
            let header = format!(
                "HTTP/1.1 200 OK\r\n\
                 Content-Type: image/png\r\n\
                 Content-Length: {len}\r\n\
                 Connection: close\r\n\r\n"
            );
            stream.write_all(header.as_bytes()).await.unwrap();
            stream.write_all(&serve_bytes).await.unwrap();
            stream.shutdown().await.unwrap();
        });

        let base_url = format!("http://{addr}");
        let fp = format!("sha256:{}", "c".repeat(64));
        let mem = Arc::new(crate::keychain::MemorySecretStore::new());
        let keychain = KeychainService::new(mem);
        keychain
            .store_bearer_token("prof_bin", "aura_dev_bin")
            .unwrap();
        keychain.store_pinned_fingerprint("prof_bin", &fp).unwrap();
        let transport = TransportService::new(keychain).unwrap();
        transport.record_verified("prof_bin", &base_url, &fp);

        let profile = DesktopProfile {
            id: "prof_bin".to_string(),
            name: "Binary Test".to_string(),
            mode: crate::profiles::ConnectionMode::Local,
            base_url,
            workspace_path: None,
            mesh_remote_url: None,
            device_id: Some("dev_bin".to_string()),
            pinned_fingerprint: Some(fp),
            device_role: crate::profiles::DeviceRole::Companion,
            remote_exec_enabled: false,
            workspaces: Vec::new(),
            primary_station_url: None,
            created_at: "2026-12-21T00:00:00Z".to_string(),
            updated_at: "2026-12-21T00:00:00Z".to_string(),
        };

        let invalid = transport
            .api_request(
                &profile,
                ApiRequestInput {
                    profile_id: "prof_bin".to_string(),
                    method: "GET".to_string(),
                    path: "/v1/app/attachments/art_1".to_string(),
                    headers: HashMap::new(),
                    body: None,
                    body_base64: None,
                    response_encoding: Some("hex".to_string()),
                    skip_identity_cache: false,
                    timeout_ms: None,
                    request_id: None,
                },
            )
            .await
            .unwrap_err();
        assert_eq!(invalid.code, ErrorCode::InvalidArgument);

        let resp = transport
            .api_request(
                &profile,
                ApiRequestInput {
                    profile_id: "prof_bin".to_string(),
                    method: "GET".to_string(),
                    path: "/v1/app/attachments/art_1".to_string(),
                    headers: HashMap::new(),
                    body: None,
                    body_base64: None,
                    response_encoding: Some("base64".to_string()),
                    skip_identity_cache: false,
                    timeout_ms: None,
                    request_id: None,
                },
            )
            .await
            .unwrap();

        server_task.await.unwrap();
        assert_eq!(resp.status, 200);
        assert_eq!(resp.body, "");
        let ct = resp.headers.get("content-type").map(String::as_str);
        assert_eq!(ct, Some("image/png"));
        let decoded = BASE64.decode(resp.body_base64.unwrap()).unwrap();
        assert_eq!(decoded, png_bytes);
        let actual_sha = hex::encode(Sha256::digest(&decoded));
        assert_eq!(actual_sha, expected_sha);
    }

    #[tokio::test]
    async fn api_request_injects_desktop_client_platform_and_version_headers() {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        use tokio::net::TcpListener;

        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let (tx, rx) = tokio::sync::oneshot::channel::<String>();

        let server_task = tokio::spawn(async move {
            let (mut stream, _) = listener.accept().await.unwrap();
            let mut req_buf = [0u8; 4096];
            let n = stream.read(&mut req_buf).await.unwrap();
            let raw_req = String::from_utf8_lossy(&req_buf[..n]).into_owned();
            let _ = tx.send(raw_req);
            let body = r#"{"ok":true}"#;
            let resp = format!(
                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                body.len(),
                body
            );
            stream.write_all(resp.as_bytes()).await.unwrap();
            stream.shutdown().await.unwrap();
        });

        let base_url = format!("http://{addr}");
        let fp = format!("sha256:{}", "d".repeat(64));
        let mem = Arc::new(crate::keychain::MemorySecretStore::new());
        let keychain = KeychainService::new(mem);
        keychain
            .store_bearer_token("prof_hdr", "aura_dev_hdr")
            .unwrap();
        keychain.store_pinned_fingerprint("prof_hdr", &fp).unwrap();
        let transport = TransportService::new(keychain).unwrap();
        transport.record_verified("prof_hdr", &base_url, &fp);

        let profile = DesktopProfile {
            id: "prof_hdr".to_string(),
            name: "Headers Test".to_string(),
            mode: crate::profiles::ConnectionMode::Local,
            base_url,
            workspace_path: None,
            mesh_remote_url: None,
            device_id: Some("dev_hdr".to_string()),
            pinned_fingerprint: Some(fp),
            device_role: crate::profiles::DeviceRole::Companion,
            remote_exec_enabled: false,
            workspaces: Vec::new(),
            primary_station_url: None,
            created_at: "2026-12-24T00:00:00Z".to_string(),
            updated_at: "2026-12-24T00:00:00Z".to_string(),
        };

        let mut spoofed_headers = HashMap::new();
        spoofed_headers.insert("X-Aura-Client-Platform".to_string(), "web".to_string());
        spoofed_headers.insert("X-Aura-Client-Version".to_string(), "0.0.1".to_string());

        let resp = transport
            .api_request(
                &profile,
                ApiRequestInput {
                    profile_id: "prof_hdr".to_string(),
                    method: "GET".to_string(),
                    path: "/v1/app/system/capabilities".to_string(),
                    headers: spoofed_headers,
                    body: None,
                    body_base64: None,
                    response_encoding: None,
                    skip_identity_cache: false,
                    timeout_ms: None,
                    request_id: None,
                },
            )
            .await
            .unwrap();
        assert_eq!(resp.status, 200);
        server_task.await.unwrap();

        let captured = rx.await.unwrap().to_ascii_lowercase();
        assert!(captured.contains("x-aura-client-platform: desktop\r\n"));
        assert!(captured.contains(&format!(
            "x-aura-client-version: {}\r\n",
            env!("CARGO_PKG_VERSION").to_ascii_lowercase()
        )));
    }

    #[tokio::test]
    async fn ws_connect_injects_desktop_client_platform_and_version_headers() {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        use tokio::net::TcpListener;

        struct NoopSink;
        impl WsFrameSink for NoopSink {
            fn on_text(&self, _connection_id: &str, _text: String) {}
            fn on_binary(&self, _connection_id: &str, _bytes: Vec<u8>) {}
            fn on_closed(&self, _connection_id: &str, _reason: String) {}
        }

        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let (tx, rx) = tokio::sync::oneshot::channel::<String>();

        let server_task = tokio::spawn(async move {
            let (mut stream, _) = listener.accept().await.unwrap();
            let mut req_buf = [0u8; 4096];
            let n = stream.read(&mut req_buf).await.unwrap();
            let raw_req = String::from_utf8_lossy(&req_buf[..n]).into_owned();
            let _ = tx.send(raw_req);
            let resp =
                "HTTP/1.1 426 Upgrade Required\r\nContent-Length: 0\r\nConnection: close\r\n\r\n";
            let _ = stream.write_all(resp.as_bytes()).await;
            let _ = stream.shutdown().await;
        });

        let base_url = format!("http://{addr}");
        let fp = format!("sha256:{}", "e".repeat(64));
        let mem = Arc::new(crate::keychain::MemorySecretStore::new());
        let keychain = KeychainService::new(mem);
        keychain
            .store_bearer_token("prof_ws", "aura_dev_ws")
            .unwrap();
        keychain.store_pinned_fingerprint("prof_ws", &fp).unwrap();
        let transport = TransportService::new(keychain.clone()).unwrap();
        transport.record_verified("prof_ws", &base_url, &fp);
        let ws = WsManager::new(keychain);

        let profile = DesktopProfile {
            id: "prof_ws".to_string(),
            name: "WS Headers Test".to_string(),
            mode: crate::profiles::ConnectionMode::Local,
            base_url,
            workspace_path: None,
            mesh_remote_url: None,
            device_id: Some("dev_ws".to_string()),
            pinned_fingerprint: Some(fp),
            device_role: crate::profiles::DeviceRole::Companion,
            remote_exec_enabled: false,
            workspaces: Vec::new(),
            primary_station_url: None,
            created_at: "2026-12-24T00:00:00Z".to_string(),
            updated_at: "2026-12-24T00:00:00Z".to_string(),
        };

        let _ = ws
            .connect(
                "conn_hdr",
                &profile,
                &transport,
                "/v1/app/realtime",
                Arc::new(NoopSink),
            )
            .await;
        server_task.await.unwrap();

        let captured = rx.await.unwrap().to_ascii_lowercase();
        assert!(captured.contains("x-aura-client-platform: desktop\r\n"));
        assert!(captured.contains(&format!(
            "x-aura-client-version: {}\r\n",
            env!("CARGO_PKG_VERSION").to_ascii_lowercase()
        )));
    }

    #[test]
    fn pair_match_number_matches_shared_golden_vectors() {
        #[derive(Deserialize)]
        struct VectorFile {
            version: i32,
            domain: String,
            vectors: Vec<Vector>,
        }
        #[derive(Deserialize)]
        struct Vector {
            name: String,
            request_id: String,
            key_alg: String,
            public_key_b64: String,
            server_fingerprint: String,
            expected_number: String,
        }

        let raw = include_str!("../../../../testdata/golden/pair-match-vectors.json");
        let parsed: VectorFile = serde_json::from_str(raw).unwrap();
        assert_eq!(parsed.version, 1);
        assert_eq!(parsed.domain, PAIR_MATCH_DOMAIN);
        assert!(parsed.vectors.len() >= 6);
        for v in parsed.vectors {
            let got = compute_pair_match_number(
                &v.request_id,
                &v.key_alg,
                &v.public_key_b64,
                &v.server_fingerprint,
            )
            .unwrap();
            assert_eq!(got, v.expected_number, "mismatch on vector {}", v.name);
        }
    }

    #[tokio::test]
    async fn pair_remote_split_start_wait_plumbs_api_level_and_computes_match_number() {
        use ed25519_dalek::{Signer, SigningKey};
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        use tokio::net::TcpListener;

        for (api_level, expect_match) in [(1, false), (2, true)] {
            let signing_key = SigningKey::from_bytes(&[7u8; 32]);
            let verifying_key = signing_key.verifying_key();
            let pub_b64 = BASE64.encode(verifying_key.to_bytes());
            let fp = format!(
                "sha256:{}",
                hex::encode(Sha256::digest(verifying_key.to_bytes()))
            );

            let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
            let addr = listener.local_addr().unwrap();
            let base_url = format!("http://{addr}");
            let base_url_srv = base_url.clone();
            let fp_srv = fp.clone();
            let pub_srv = pub_b64.clone();

            let (redeem_tx, redeem_rx) = tokio::sync::oneshot::channel::<serde_json::Value>();
            let server_task = tokio::spawn(async move {
                let mut redeem_tx = Some(redeem_tx);
                for _ in 0..3 {
                    let (mut stream, _) = listener.accept().await.unwrap();
                    let mut buf = vec![0u8; 8192];
                    let n = stream.read(&mut buf).await.unwrap();
                    let req = String::from_utf8_lossy(&buf[..n]);
                    let first_line = req.lines().next().unwrap_or("");
                    let path = first_line.split_whitespace().nth(1).unwrap_or("");
                    let (status, body) =
                        if let Some(q) = path.strip_prefix("/v1/app/identity?nonce=") {
                            let nonce_bytes = hex::decode(q).unwrap();
                            let mut msg = Vec::new();
                            msg.extend_from_slice(IDENTITY_CHALLENGE_PREFIX.as_bytes());
                            msg.push(0);
                            msg.extend_from_slice(&nonce_bytes);
                            msg.push(0);
                            msg.extend_from_slice(base_url_srv.as_bytes());
                            let sig = signing_key.sign(&msg);
                            (
                                "200 OK",
                                serde_json::json!({
                                    "protocol_version": 1,
                                    "fingerprint": fp_srv,
                                    "public_key_ed25519": pub_srv,
                                    "public_base_url": base_url_srv,
                                    "nonce": q,
                                    "signature": BASE64.encode(sig.to_bytes()),
                                    "api_level": api_level,
                                })
                                .to_string(),
                            )
                        } else if path == "/v1/app/pair/redeem" {
                            let body_part = req.split("\r\n\r\n").nth(1).unwrap_or("{}");
                            let parsed_body: serde_json::Value =
                                serde_json::from_str(body_part).unwrap_or(serde_json::Value::Null);
                            if let Some(tx) = redeem_tx.take() {
                                let _ = tx.send(parsed_body);
                            }
                            (
                                "202 Accepted",
                                serde_json::json!({
                                    "request_id": "pair_rust_req_1",
                                    "poll_token": "poll_rust_secret",
                                    "expires_at": "2026-12-26T00:00:00Z",
                                })
                                .to_string(),
                            )
                        } else {
                            (
                                "200 OK",
                                serde_json::json!({
                                    "request_id": "pair_rust_req_1",
                                    "state": "approved",
                                    "device_id": "dev_rust_1",
                                    "credential": "aura_dev_rust_secret",
                                })
                                .to_string(),
                            )
                        };
                    let resp = format!(
                        "HTTP/1.1 {status}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                        body.len()
                    );
                    let _ = stream.write_all(resp.as_bytes()).await;
                    let _ = stream.shutdown().await;
                }
            });

            let mem = Arc::new(crate::keychain::MemorySecretStore::new());
            let keychain = KeychainService::new(mem);
            let transport = TransportService::new(keychain.clone()).unwrap();

            let started = transport
                .pair_remote_start(PairRemoteStartRequest {
                    profile_id: format!("prof_split_{api_level}"),
                    base_url: base_url.clone(),
                    setup_code: "abcd1234-efgh5678ijkl9012".to_string(),
                    device_name: "Aura Desktop".to_string(),
                    expected_fingerprint: Some(fp.clone()),
                    requested_capabilities: vec!["chat".to_string()],
                })
                .await
                .unwrap();

            let device_pub = keychain
                .generate_or_load_ed25519_pubkey(&format!("prof_split_{api_level}"))
                .unwrap();
            let want_num =
                compute_pair_match_number("pair_rust_req_1", "ed25519", &device_pub, &fp).unwrap();
            assert_eq!(started.match_number, want_num);
            assert_eq!(started.request_id, "pair_rust_req_1");

            let waited = transport
                .pair_remote_wait(
                    PairRemoteWaitRequest {
                        request_id: started.request_id,
                        poll_timeout_secs: 5,
                        poll_interval_ms: 25,
                    },
                    None,
                )
                .await
                .unwrap();
            assert!(waited.paired);
            assert_eq!(waited.device_id, "dev_rust_1");

            server_task.await.unwrap();
            let redeem_json = redeem_rx.await.unwrap();
            if expect_match {
                assert_eq!(redeem_json.get("match"), Some(&serde_json::json!(1)));
            } else {
                assert_eq!(redeem_json.get("match"), None);
            }
        }
    }

    #[test]
    fn validate_pair_request_id_rejects_unsafe_paths_and_oversized_values() {
        assert_eq!(
            validate_pair_request_id("pair_abc-123").unwrap(),
            "pair_abc-123"
        );
        assert!(validate_pair_request_id("").is_err());
        assert!(validate_pair_request_id("../admin").is_err());
        assert!(validate_pair_request_id("pair/status").is_err());
        assert!(validate_pair_request_id("pair?x=1").is_err());
        assert!(validate_pair_request_id(&"a".repeat(MAX_PAIR_REQUEST_ID_LEN + 1)).is_err());
    }
}
