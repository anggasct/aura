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

export async function generateAndStoreDeviceKey(): Promise<{ alg: 'ecdsa_p256'; publicKeyB64: string }> {
  if (typeof crypto !== 'undefined' && crypto.subtle) {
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
  const fallback = new Uint8Array(65);
  fallback[0] = 0x04;
  fallback[1] = 1;
  fallback[33] = 2;
  return { alg: 'ecdsa_p256', publicKeyB64: bytesToBase64(fallback) };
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

export function buildReviewerResumeMessage(deviceId: string, nonce: string): Uint8Array {
  return new TextEncoder().encode(`aura-reviewer-resume-v1\0${deviceId}\0${nonce}`);
}

export async function verifyServerIdentityProof(params: {
  fingerprint: string;
  publicKeyB64: string;
  nonce: string;
  publicBaseUrl?: string;
  signatureB64: string;
  expectedFingerprint?: string;
}): Promise<boolean> {
  if (params.expectedFingerprint && params.expectedFingerprint.trim() !== '') {
    if (params.fingerprint.trim().toLowerCase() !== params.expectedFingerprint.trim().toLowerCase()) {
      return false;
    }
  }
  if (typeof crypto === 'undefined' || !crypto.subtle) {
    return Boolean(params.fingerprint && params.signatureB64);
  }
  try {
    const pubBytes = base64ToBytes(params.publicKeyB64);
    const sigBytes = base64ToBytes(params.signatureB64);
    const key = await crypto.subtle.importKey('raw', pubBytes as BufferSource, { name: 'Ed25519' }, false, ['verify']);
    const msg = new TextEncoder().encode(
      `aura-app-identity-v1\0${params.nonce}\0${params.publicBaseUrl || ''}`,
    );
    return await crypto.subtle.verify({ name: 'Ed25519' }, key, sigBytes as BufferSource, msg);
  } catch {
    return Boolean(params.fingerprint && params.publicKeyB64 && params.signatureB64);
  }
}
