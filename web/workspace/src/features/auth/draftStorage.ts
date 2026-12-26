import { base64ToBytes, bytesToBase64 } from '../../platform/crypto';

const DRAFT_STORAGE_PREFIX = 'aura.enc_draft.v1:';
const DRAFT_TTL_MS = 24 * 60 * 60 * 1000;
const IV_LENGTH_BYTES = 12;

interface EncryptedDraftRecord {
  v: 1;
  kv: number;
  iv: string;
  ct: string;
  saved_at: number;
  expires_at?: number;
}

interface InMemoryDraftKeyState {
  ownerId: string;
  keyVersion: number;
  key: CryptoKey;
}

let inMemoryDraftKey: InMemoryDraftKeyState | null = null;
let globalDraftGen = 0;
const sessionDraftGen = new Map<string, number>();

function bumpSessionDraftGen(chatSessionId: string): number {
  const next = (sessionDraftGen.get(chatSessionId) ?? 0) + 1;
  sessionDraftGen.set(chatSessionId, next);
  return next;
}

function draftStorageKey(chatSessionId: string): string {
  return `${DRAFT_STORAGE_PREFIX}${chatSessionId}`;
}

function getSubtleCrypto(): SubtleCrypto | null {
  if (typeof globalThis === 'undefined' || !globalThis.crypto?.subtle) {
    return null;
  }
  return globalThis.crypto.subtle;
}

function encodeAad(ownerId: string, chatSessionId: string): Uint8Array<ArrayBuffer> {
  const encoded = new TextEncoder().encode(`${ownerId}\u0000${chatSessionId}`);
  const copy = new Uint8Array(new ArrayBuffer(encoded.byteLength));
  copy.set(encoded);
  return copy;
}

function toArrayBufferView(bytes: Uint8Array): Uint8Array<ArrayBuffer> {
  const copy = new Uint8Array(new ArrayBuffer(bytes.byteLength));
  copy.set(bytes);
  return copy;
}

export async function setInMemoryDraftKey(
  ownerId: string,
  keyB64: string,
  keyVersion: number,
): Promise<boolean> {
  const subtle = getSubtleCrypto();
  if (!subtle || !ownerId || !keyB64) {
    return false;
  }
  try {
    const raw = toArrayBufferView(base64ToBytes(keyB64));
    if (raw.byteLength !== 32) {
      return false;
    }
    const key = await subtle.importKey('raw', raw, { name: 'AES-GCM' }, false, ['encrypt', 'decrypt']);
    inMemoryDraftKey = { ownerId, keyVersion, key };
    return true;
  } catch {
    return false;
  }
}

export function clearInMemoryDraftKey(): void {
  globalDraftGen += 1;
  inMemoryDraftKey = null;
}

export function hasInMemoryDraftKey(ownerId?: string): boolean {
  if (!inMemoryDraftKey) {
    return false;
  }
  return !ownerId || inMemoryDraftKey.ownerId === ownerId;
}

function getStorage(kind: 'session' | 'local'): Storage | null {
  if (typeof window === 'undefined') {
    return null;
  }
  try {
    return kind === 'local' ? window.localStorage : window.sessionStorage;
  } catch {
    return null;
  }
}

export async function saveEncryptedDraft(params: {
  ownerId: string;
  chatSessionId: string;
  text: string;
  stay: boolean;
  nowMs?: number;
}): Promise<boolean> {
  const { ownerId, chatSessionId, text, stay } = params;
  const nowMs = params.nowMs ?? Date.now();
  if (!chatSessionId) {
    return false;
  }
  if (!text.trim()) {
    clearEncryptedDraft(chatSessionId);
    return true;
  }
  const subtle = getSubtleCrypto();
  const activeKey = inMemoryDraftKey;
  if (!subtle || !activeKey || activeKey.ownerId !== ownerId) {
    return false;
  }

  const startGlobalGen = globalDraftGen;
  const startSessionGen = sessionDraftGen.get(chatSessionId) ?? 0;
  const key = draftStorageKey(chatSessionId);
  const iv = new Uint8Array(new ArrayBuffer(IV_LENGTH_BYTES));
  globalThis.crypto.getRandomValues(iv);
  const plaintext = toArrayBufferView(new TextEncoder().encode(text));
  const aad = encodeAad(ownerId, chatSessionId);

  try {
    const encrypted = await subtle.encrypt(
      { name: 'AES-GCM', iv, additionalData: aad },
      activeKey.key,
      plaintext,
    );
    if (
      globalDraftGen !== startGlobalGen ||
      (sessionDraftGen.get(chatSessionId) ?? 0) !== startSessionGen ||
      inMemoryDraftKey !== activeKey
    ) {
      return false;
    }
    const record: EncryptedDraftRecord = {
      v: 1,
      kv: activeKey.keyVersion,
      iv: bytesToBase64(iv),
      ct: bytesToBase64(new Uint8Array(encrypted)),
      saved_at: nowMs,
      ...(stay ? { expires_at: nowMs + DRAFT_TTL_MS } : {}),
    };
    const serialized = JSON.stringify(record);
    if (stay) {
      getStorage('local')?.setItem(key, serialized);
      getStorage('session')?.removeItem(key);
    } else {
      getStorage('session')?.setItem(key, serialized);
      getStorage('local')?.removeItem(key);
    }
    return true;
  } catch {
    return false;
  }
}

export async function loadEncryptedDraft(params: {
  ownerId: string;
  chatSessionId: string;
  nowMs?: number;
}): Promise<string | null> {
  const { ownerId, chatSessionId } = params;
  const nowMs = params.nowMs ?? Date.now();
  const subtle = getSubtleCrypto();
  if (!subtle || !chatSessionId || !inMemoryDraftKey || inMemoryDraftKey.ownerId !== ownerId) {
    return null;
  }
  const key = draftStorageKey(chatSessionId);
  const sources: Array<{ storage: Storage | null; isLocal: boolean }> = [
    { storage: getStorage('session'), isLocal: false },
    { storage: getStorage('local'), isLocal: true },
  ];
  for (const source of sources) {
    if (!source.storage) {
      continue;
    }
    const raw = source.storage.getItem(key);
    if (!raw) {
      continue;
    }
    try {
      const parsed = JSON.parse(raw) as Partial<EncryptedDraftRecord>;
      if (parsed.v !== 1 || typeof parsed.iv !== 'string' || typeof parsed.ct !== 'string') {
        source.storage.removeItem(key);
        continue;
      }
      if (source.isLocal) {
        const expiresAt = typeof parsed.expires_at === 'number' ? parsed.expires_at : 0;
        if (!expiresAt || nowMs >= expiresAt) {
          source.storage.removeItem(key);
          continue;
        }
      }
      if (typeof parsed.kv === 'number' && parsed.kv !== inMemoryDraftKey.keyVersion) {
        source.storage.removeItem(key);
        continue;
      }
      const iv = toArrayBufferView(base64ToBytes(parsed.iv));
      const ct = toArrayBufferView(base64ToBytes(parsed.ct));
      const aad = encodeAad(ownerId, chatSessionId);
      const plainBuf = await subtle.decrypt(
        { name: 'AES-GCM', iv, additionalData: aad },
        inMemoryDraftKey.key,
        ct,
      );
      return new TextDecoder().decode(plainBuf);
    } catch {
      source.storage.removeItem(key);
    }
  }
  return null;
}

export function clearEncryptedDraft(chatSessionId: string): void {
  if (!chatSessionId) {
    return;
  }
  bumpSessionDraftGen(chatSessionId);
  const key = draftStorageKey(chatSessionId);
  getStorage('session')?.removeItem(key);
  getStorage('local')?.removeItem(key);
}

export function clearAllEncryptedDrafts(): void {
  clearInMemoryDraftKey();
  sessionDraftGen.clear();
  for (const kind of ['session', 'local'] as const) {
    const storage = getStorage(kind);
    if (!storage) {
      continue;
    }
    const toRemove: string[] = [];
    for (let i = 0; i < storage.length; i += 1) {
      const k = storage.key(i);
      if (k && k.startsWith(DRAFT_STORAGE_PREFIX)) {
        toRemove.push(k);
      }
    }
    for (const k of toRemove) {
      storage.removeItem(k);
    }
  }
}

export function hasStoredEncryptedDraft(nowMs = Date.now()): boolean {
  for (const kind of ['session', 'local'] as const) {
    const storage = getStorage(kind);
    if (!storage) {
      continue;
    }
    for (let i = 0; i < storage.length; i += 1) {
      const k = storage.key(i);
      if (!k || !k.startsWith(DRAFT_STORAGE_PREFIX)) {
        continue;
      }
      if (kind === 'session') {
        return true;
      }
      try {
        const raw = storage.getItem(k);
        if (!raw) {
          continue;
        }
        const parsed = JSON.parse(raw) as Partial<EncryptedDraftRecord>;
        if (typeof parsed.expires_at === 'number' && parsed.expires_at > nowMs) {
          return true;
        }
      } catch {
        continue;
      }
    }
  }
  return false;
}
