const IDB_NAME = 'aura_workspace_keystore';
const IDB_STORE = 'keys';
const DEVICE_KEY_ID = 'device_signing_key';

interface StoredDeviceKey {
  id: string;
  alg: 'ecdsa_p256';
  privateKey: CryptoKey;
  publicKeyB64: string;
  createdAt: string;
}

let inMemoryFallbackKey: StoredDeviceKey | null = null;

export function bytesToBase64(buf: ArrayBuffer | Uint8Array): string {
  const bytes = buf instanceof Uint8Array ? buf : new Uint8Array(buf);
  let bin = '';
  for (let i = 0; i < bytes.length; i++) {
    bin += String.fromCharCode(bytes[i]);
  }
  return btoa(bin);
}

export function base64ToBytes(input: string): Uint8Array {
  const bin = atob(input.trim());
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    out[i] = bin.charCodeAt(i);
  }
  return out;
}

export function base64UrlToBytes(input: string): Uint8Array {
  const padded = input.replace(/-/g, '+').replace(/_/g, '/');
  const padLen = (4 - (padded.length % 4)) % 4;
  return base64ToBytes(padded + '='.repeat(padLen));
}

export function bytesToBase64Url(buf: ArrayBuffer | Uint8Array): string {
  return bytesToBase64(buf).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
}

export function canonicalJson(value: unknown): string {
  if (value === null || typeof value !== 'object') {
    return JSON.stringify(value);
  }
  if (Array.isArray(value)) {
    return '[' + value.map((item) => canonicalJson(item)).join(',') + ']';
  }
  const entries = Object.entries(value as Record<string, unknown>)
    .filter(([, v]) => v !== undefined)
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
  return '{' + entries.map(([k, v]) => `${JSON.stringify(k)}:${canonicalJson(v)}`).join(',') + '}';
}

export async function sha256Hex(input: string | Uint8Array): Promise<string> {
  const bytes = typeof input === 'string' ? new TextEncoder().encode(input) : input;
  const digest = await crypto.subtle.digest('SHA-256', bytes as BufferSource);
  return Array.from(new Uint8Array(digest))
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('');
}

export function generateRandomHex(byteLen = 16): string {
  const buf = new Uint8Array(byteLen);
  crypto.getRandomValues(buf);
  return Array.from(buf)
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('');
}

export function generateIdempotencyKey(prefix = 'web'): string {
  return `${prefix}_${generateRandomHex(12)}`;
}

const BASE32_ALPHABET = 'abcdefghijklmnopqrstuvwxyz234567';

export function generateNativeSessionId(agentId: string): string {
  const cleanAgent = agentId.toLowerCase().replace(/[^a-z0-9_-]/g, '') || 'main';
  const rand = new Uint8Array(26);
  crypto.getRandomValues(rand);
  let token = '';
  for (let i = 0; i < 26; i++) {
    token += BASE32_ALPHABET[rand[i] % BASE32_ALPHABET.length];
  }
  return `${cleanAgent}/app/${token}`;
}

function openKeystoreDB(): Promise<IDBDatabase | null> {
  if (typeof indexedDB === 'undefined') {
    return Promise.resolve(null);
  }
  return new Promise((resolve) => {
    try {
      const req = indexedDB.open(IDB_NAME, 1);
      req.onupgradeneeded = () => {
        const db = req.result;
        if (!db.objectStoreNames.contains(IDB_STORE)) {
          db.createObjectStore(IDB_STORE, { keyPath: 'id' });
        }
      };
      req.onsuccess = () => resolve(req.result);
      req.onerror = () => resolve(null);
    } catch {
      resolve(null);
    }
  });
}

async function putStoredKey(record: StoredDeviceKey): Promise<void> {
  inMemoryFallbackKey = record;
  const db = await openKeystoreDB();
  if (!db) return;
  await new Promise<void>((resolve) => {
    try {
      const tx = db.transaction(IDB_STORE, 'readwrite');
      tx.objectStore(IDB_STORE).put(record);
      tx.oncomplete = () => resolve();
      tx.onerror = () => resolve();
    } catch {
      resolve();
    }
  });
}

async function getStoredKey(): Promise<StoredDeviceKey | null> {
  if (inMemoryFallbackKey) return inMemoryFallbackKey;
  const db = await openKeystoreDB();
  if (!db) return null;
  return new Promise((resolve) => {
    try {
      const tx = db.transaction(IDB_STORE, 'readonly');
      const req = tx.objectStore(IDB_STORE).get(DEVICE_KEY_ID);
      req.onsuccess = () => {
        const rec = (req.result as StoredDeviceKey | undefined) || null;
        if (rec) inMemoryFallbackKey = rec;
        resolve(rec);
      };
      req.onerror = () => resolve(null);
    } catch {
      resolve(null);
    }
  });
}

export function hexToBytes(hex: string): Uint8Array {
  const clean = hex.trim().toLowerCase();
  if (clean.length === 0 || clean.length % 2 !== 0 || !/^[0-9a-f]+$/.test(clean)) {
    throw new Error('invalid hex input');
  }
  const out = new Uint8Array(clean.length / 2);
  for (let i = 0; i < out.length; i++) {
    out[i] = parseInt(clean.slice(i * 2, i * 2 + 2), 16);
  }
  return out;
}

export async function generateAndStoreDeviceKey(): Promise<{ alg: 'ecdsa_p256'; publicKeyB64: string }> {
  if (typeof crypto === 'undefined' || !crypto.subtle) {
    throw new Error('WebCrypto is unavailable. HTTPS or localhost secure context is required to generate device keys.');
  }
  const keyPair = await crypto.subtle.generateKey(
    { name: 'ECDSA', namedCurve: 'P-256' },
    false,
    ['sign', 'verify'],
  );
  const rawPub = await crypto.subtle.exportKey('raw', keyPair.publicKey);
  const publicKeyB64 = bytesToBase64(rawPub);
  const record: StoredDeviceKey = {
    id: DEVICE_KEY_ID,
    alg: 'ecdsa_p256',
    privateKey: keyPair.privateKey,
    publicKeyB64,
    createdAt: new Date().toISOString(),
  };
  await putStoredKey(record);
  return { alg: 'ecdsa_p256', publicKeyB64 };
}

export async function hasDeviceSigningKey(): Promise<boolean> {
  const rec = await getStoredKey();
  return rec !== null;
}

export async function signPayloadP256(message: Uint8Array): Promise<{ sig_format: 'p1363'; signature_b64: string }> {
  const rec = await getStoredKey();
  if (!rec) {
    throw new Error('No browser device signing key found. Pair this browser or enroll a Passkey.');
  }
  const sigBuf = await crypto.subtle.sign(
    { name: 'ECDSA', hash: 'SHA-256' },
    rec.privateKey,
    message as BufferSource,
  );
  return {
    sig_format: 'p1363',
    signature_b64: bytesToBase64(sigBuf),
  };
}

export function buildApprovalUnlockMessage(params: {
  tokenId: string;
  deviceId: string;
  argumentsDigest: string;
  previewDigest?: string;
  nonce: string;
  action: string;
}): Uint8Array {
  const payload = [
    'aura-approval-unlock-v1',
    params.tokenId,
    params.deviceId,
    params.argumentsDigest,
    params.previewDigest || '',
    params.nonce,
    params.action,
  ].join('\0');
  return new TextEncoder().encode(payload);
}

export function buildOperationUnlockMessage(params: {
  operationId: string;
  deviceId: string;
  requestDigest: string;
  previewDigest: string;
  nonce: string;
}): Uint8Array {
  const payload = [
    'aura-operation-unlock-v1',
    params.operationId,
    params.deviceId,
    params.requestDigest,
    params.previewDigest,
    params.nonce,
  ].join('\0');
  return new TextEncoder().encode(payload);
}

export function buildConfigApplyMessage(params: {
  deviceId: string;
  nonce: string;
  baseRevision: number;
  payloadSha256: string;
}): Uint8Array {
  const payload = [
    'aura-config-apply-v1',
    params.deviceId,
    params.nonce,
    String(params.baseRevision),
    params.payloadSha256.toLowerCase(),
  ].join('\0');
  return new TextEncoder().encode(payload);
}

export function buildReviewerResumeMessage(deviceId: string, nonce: string): Uint8Array {
  return new TextEncoder().encode(`aura-reviewer-resume-v1\0${deviceId}\0${nonce}`);
}

export function buildSystemUpdateMessage(params: {
  deviceId: string;
  nonce: string;
  action: 'apply' | 'rollback';
  targetVersion: string;
  targetSha256: string;
}): Uint8Array {
  const payload = [
    'aura-system-update-v1',
    params.deviceId,
    params.nonce,
    params.action,
    params.targetVersion,
    params.targetSha256.trim().toLowerCase(),
  ].join('\0');
  return new TextEncoder().encode(payload);
}

export const PAIR_MATCH_MIN_API_LEVEL = 2;

const ED25519_SPKI_PREFIX = new Uint8Array([
  0x30, 0x2a, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x03, 0x21, 0x00,
]);

const P256_SPKI_PREFIX = new Uint8Array([
  0x30, 0x59, 0x30, 0x13, 0x06, 0x07, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x02, 0x01, 0x06, 0x08, 0x2a,
  0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07, 0x03, 0x42, 0x00,
]);

function hasBytePrefix(buf: Uint8Array, prefix: Uint8Array): boolean {
  if (buf.byteLength < prefix.byteLength) return false;
  for (let i = 0; i < prefix.byteLength; i++) {
    if (buf[i] !== prefix[i]) return false;
  }
  return true;
}

export function normalizePairRawPublicKey(keyAlg: string, keyBytes: Uint8Array): Uint8Array {
  const alg = keyAlg.trim().toLowerCase();
  if (alg === 'ed25519') {
    if (keyBytes.byteLength === 32) {
      return keyBytes;
    }
    if (keyBytes.byteLength === 44 && hasBytePrefix(keyBytes, ED25519_SPKI_PREFIX)) {
      return keyBytes.slice(ED25519_SPKI_PREFIX.byteLength);
    }
    throw new Error('invalid ed25519 public key encoding');
  }
  if (alg === 'ecdsa_p256') {
    if (keyBytes.byteLength === 65 && keyBytes[0] === 0x04) {
      return keyBytes;
    }
    if (
      keyBytes.byteLength === 91 &&
      hasBytePrefix(keyBytes, P256_SPKI_PREFIX) &&
      keyBytes[P256_SPKI_PREFIX.byteLength] === 0x04
    ) {
      return keyBytes.slice(P256_SPKI_PREFIX.byteLength);
    }
    throw new Error('invalid ecdsa_p256 public key encoding');
  }
  throw new Error(`unsupported key_alg for pair match number: ${keyAlg}`);
}

export async function computePairMatchNumber(params: {
  requestId: string;
  keyAlg: string;
  publicKeyB64: string;
  serverFingerprint: string;
}): Promise<string> {
  const reqId = params.requestId.trim();
  const alg = params.keyAlg.trim().toLowerCase();
  const fp = params.serverFingerprint.trim().toLowerCase();
  if (!reqId || reqId.includes('\0')) {
    throw new Error('invalid request_id');
  }
  if (!fp || fp.includes('\0')) {
    throw new Error('invalid server_fingerprint');
  }
  const decoded = base64ToBytes(params.publicKeyB64);
  const rawKey = normalizePairRawPublicKey(alg, decoded);

  const enc = new TextEncoder();
  const domainBytes = enc.encode('aura-pair-match-v1');
  const reqBytes = enc.encode(reqId);
  const algBytes = enc.encode(alg);
  const fpBytes = enc.encode(fp);

  const input = new Uint8Array(
    domainBytes.byteLength +
      1 +
      reqBytes.byteLength +
      1 +
      algBytes.byteLength +
      1 +
      rawKey.byteLength +
      1 +
      fpBytes.byteLength,
  );
  let offset = 0;
  input.set(domainBytes, offset);
  offset += domainBytes.byteLength;
  input[offset++] = 0;
  input.set(reqBytes, offset);
  offset += reqBytes.byteLength;
  input[offset++] = 0;
  input.set(algBytes, offset);
  offset += algBytes.byteLength;
  input[offset++] = 0;
  input.set(rawKey, offset);
  offset += rawKey.byteLength;
  input[offset++] = 0;
  input.set(fpBytes, offset);

  const digest = await crypto.subtle.digest('SHA-256', input as BufferSource);
  const view = new DataView(digest);
  const num = (view.getBigUint64(0, false) % 90n) + 10n;
  return num.toString(10);
}

export async function verifyServerIdentityProof(params: {
  fingerprint: string;
  publicKeyEd25519: string;
  nonce: string;
  publicBaseUrl: string;
  signature: string;
  expectedFingerprint?: string;
}): Promise<boolean> {
  if (typeof crypto === 'undefined' || !crypto.subtle) {
    return false;
  }
  const claimedFp = params.fingerprint.trim().toLowerCase();
  if (!claimedFp) {
    return false;
  }
  if (params.expectedFingerprint && params.expectedFingerprint.trim() !== '') {
    if (claimedFp !== params.expectedFingerprint.trim().toLowerCase()) {
      return false;
    }
  }
  try {
    const pubBytes = base64ToBytes(params.publicKeyEd25519);
    if (pubBytes.byteLength !== 32) {
      return false;
    }
    const computedFp = `sha256:${await sha256Hex(pubBytes)}`;
    if (computedFp !== claimedFp) {
      return false;
    }
    const nonceBytes = hexToBytes(params.nonce);
    const sigBytes = base64ToBytes(params.signature);
    if (sigBytes.byteLength !== 64) {
      return false;
    }
    const prefix = new TextEncoder().encode('aura-app-identity-v1');
    const urlBytes = new TextEncoder().encode(params.publicBaseUrl);
    const msg = new Uint8Array(prefix.byteLength + 1 + nonceBytes.byteLength + 1 + urlBytes.byteLength);
    let offset = 0;
    msg.set(prefix, offset);
    offset += prefix.byteLength;
    msg[offset++] = 0;
    msg.set(nonceBytes, offset);
    offset += nonceBytes.byteLength;
    msg[offset++] = 0;
    msg.set(urlBytes, offset);

    const key = await crypto.subtle.importKey('raw', pubBytes as BufferSource, { name: 'Ed25519' }, false, ['verify']);
    return await crypto.subtle.verify({ name: 'Ed25519' }, key, sigBytes as BufferSource, msg);
  } catch {
    return false;
  }
}
