import { canonicalJson, sha256Hex } from './crypto';

export const CANONICAL_PROVIDER_HOSTS: Record<string, string> = {
  openai: 'api.openai.com',
  anthropic: 'api.anthropic.com',
  gemini: 'generativelanguage.googleapis.com',
  openrouter: 'openrouter.ai',
  discord: 'discord.com',
  telegram: 'api.telegram.org',
};

export const CANONICAL_MODEL_HOSTS = new Set<string>([
  'api.openai.com',
  'api.anthropic.com',
  'generativelanguage.googleapis.com',
  'openrouter.ai',
]);

export const CANONICAL_NON_MODEL_PROBE_URLS: Record<string, string> = {
  openai: 'https://api.openai.com/v1/models',
  anthropic: 'https://api.anthropic.com/v1/models',
  gemini: 'https://generativelanguage.googleapis.com/v1beta/models',
  openrouter: 'https://openrouter.ai/api/v1/models',
  discord: 'https://discord.com/api/v10/users/@me',
  telegram: 'https://api.telegram.org',
};

const BUILTIN_MODEL_PROVIDER_DEFAULTS: Record<string, { protocol: string; baseUrl: string }> = {
  openai: { protocol: 'openai_responses', baseUrl: 'https://api.openai.com/v1' },
  anthropic: { protocol: 'anthropic_messages', baseUrl: 'https://api.anthropic.com/v1' },
  gemini: { protocol: 'gemini_native', baseUrl: 'https://generativelanguage.googleapis.com/v1beta' },
  openrouter: { protocol: 'openai_chat_compat', baseUrl: 'https://openrouter.ai/api/v1' },
  'opencode-go': { protocol: 'openai_responses', baseUrl: 'https://opencode.ai/zen/go/v1' },
  ollama: { protocol: 'ollama', baseUrl: 'http://127.0.0.1:11434' },
};

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

export function normalizeProbeBaseUrl(rawUrl?: string | null): string {
  return (rawUrl || '').trim().replace(/\/+$/, '');
}

export function isLikelyOllamaUrl(rawUrl: string): boolean {
  const trimmed = rawUrl.trim();
  if (!trimmed) return false;
  try {
    const parsed = new URL(trimmed);
    if (parsed.port === '11434') return true;
    return parsed.pathname.replace(/\/+$/, '').endsWith('/api/tags');
  } catch {
    return false;
  }
}

export function isPrivateOrLoopbackUrl(rawUrl: string): boolean {
  try {
    const host = new URL(rawUrl).hostname.toLowerCase().replace(/^\[|\]$/g, '');
    if (!host) return false;
    if (host === 'localhost' || host === '::1' || host.endsWith('.local')) return true;
    if (/^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(host)) return true;
    if (/^10\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(host)) return true;
    if (/^192\.168\.\d{1,3}\.\d{1,3}$/.test(host)) return true;
    const match172 = /^172\.(\d{1,3})\.\d{1,3}\.\d{1,3}$/.exec(host);
    if (match172 && Number(match172[1]) >= 16 && Number(match172[1]) <= 31) return true;
    if (/^(fc|fd)[0-9a-f]{2}:/i.test(host)) return true;
    return false;
  } catch {
    return false;
  }
}

function defaultDiscoveryBaseUrl(protocol: string, providerLower: string): string {
  switch (protocol) {
    case 'openai_chat_compat':
    case 'openai_responses':
      if (providerLower === 'openrouter') return 'https://openrouter.ai/api/v1';
      if (providerLower === 'opencode-go') return 'https://opencode.ai/zen/go/v1';
      return 'https://api.openai.com/v1';
    case 'anthropic_messages':
      return 'https://api.anthropic.com/v1';
    case 'gemini_native':
      return 'https://generativelanguage.googleapis.com/v1beta';
    case 'ollama':
      return 'http://127.0.0.1:11434';
    default:
      return '';
  }
}

function lookupConfiguredProvider(
  config: Record<string, unknown> | undefined,
  providerName: string,
): { name: string; preset: Record<string, unknown> } | null {
  if (!config || !providerName) return null;
  const models = isPlainRecord(config.models) ? config.models : null;
  const providers = models && isPlainRecord(models.providers) ? models.providers : null;
  if (!providers) return null;
  if (isPlainRecord(providers[providerName])) {
    return { name: providerName, preset: providers[providerName] as Record<string, unknown> };
  }
  const sortedKeys = Object.keys(providers).sort();
  for (const key of sortedKeys) {
    if (key.toLowerCase() === providerName.toLowerCase() && isPlainRecord(providers[key])) {
      return { name: key, preset: providers[key] as Record<string, unknown> };
    }
  }
  return null;
}

export function lookupProviderCredentialRef(
  config: Record<string, unknown> | undefined,
  providerName: string,
): string {
  if (!config || !providerName.trim()) return '';
  const configured = lookupConfiguredProvider(config, providerName.trim());
  if (configured && typeof configured.preset.api_key_ref === 'string' && configured.preset.api_key_ref.trim()) {
    return configured.preset.api_key_ref.trim();
  }
  const models = isPlainRecord(config.models) ? config.models : null;
  const definitions = models && isPlainRecord(models.definitions) ? models.definitions : null;
  if (!definitions) return '';
  const sortedDefKeys = Object.keys(definitions).sort();
  for (const key of sortedDefKeys) {
    const def = definitions[key];
    if (!isPlainRecord(def)) continue;
    const defProvider = typeof def.provider === 'string' ? def.provider.trim() : '';
    const ref = typeof def.api_key_ref === 'string' ? def.api_key_ref.trim() : '';
    if (defProvider.toLowerCase() === providerName.trim().toLowerCase() && ref) {
      return ref;
    }
  }
  return '';
}

export interface CanonicalProbeTargetParams {
  action: 'test_connection' | 'discover_models';
  kind?: string;
  provider?: string;
  protocol?: string;
  baseUrl?: string;
  credentialRef?: string;
  transientCredential?: string;
  allowPrivateEndpoint?: boolean;
}

export interface CanonicalProbeTarget {
  baseUrl: string;
  credentialRef: string;
  allowPrivateEndpoint: boolean;
  isCanonicalHost: boolean;
}

export function resolveCanonicalProbeTarget(
  params: CanonicalProbeTargetParams,
  config?: Record<string, unknown>,
): CanonicalProbeTarget {
  const providerRaw = (params.provider || '').trim();
  const providerLower = providerRaw.toLowerCase();
  const kindLower = (params.kind || '').trim().toLowerCase();
  const isModelProbe = params.action === 'discover_models' || kindLower === 'model' || kindLower === 'models';
  const transientCred = (params.transientCredential || '').trim();
  let credRef = (params.credentialRef || '').trim();
  let protocol = (params.protocol || '').trim().toLowerCase();
  let baseUrl = normalizeProbeBaseUrl(params.baseUrl);

  if (isModelProbe) {
    if (providerRaw) {
      const configured = lookupConfiguredProvider(config, providerRaw);
      if (configured) {
        if (!protocol && typeof configured.preset.protocol === 'string') {
          protocol = configured.preset.protocol.trim().toLowerCase();
        }
        if (!baseUrl && typeof configured.preset.base_url === 'string') {
          baseUrl = normalizeProbeBaseUrl(configured.preset.base_url);
        }
        if (!credRef && !transientCred) {
          credRef = lookupProviderCredentialRef(config, configured.name);
        }
      } else if (providerLower === 'ollama') {
        if (!protocol) protocol = 'ollama';
        if (!baseUrl) baseUrl = 'http://127.0.0.1:11434';
      } else if (BUILTIN_MODEL_PROVIDER_DEFAULTS[providerLower]) {
        const builtin = BUILTIN_MODEL_PROVIDER_DEFAULTS[providerLower];
        if (!protocol) protocol = builtin.protocol;
        if (!baseUrl) baseUrl = builtin.baseUrl;
        if (!credRef && !transientCred) {
          credRef = lookupProviderCredentialRef(config, providerLower);
        }
      }
    }
    if (!protocol && baseUrl) {
      protocol = isLikelyOllamaUrl(baseUrl) ? 'ollama' : 'openai_chat_compat';
    }
    if (!baseUrl && protocol) {
      baseUrl = defaultDiscoveryBaseUrl(protocol, providerLower);
    }
    baseUrl = normalizeProbeBaseUrl(baseUrl);
  } else {
    if (!baseUrl) {
      baseUrl = normalizeProbeBaseUrl(CANONICAL_NON_MODEL_PROBE_URLS[providerLower] || '');
    }
  }

  const allowPrivateEndpoint =
    Boolean(params.allowPrivateEndpoint) ||
    providerLower === 'ollama' ||
    (baseUrl ? isPrivateOrLoopbackUrl(baseUrl) : false);

  let targetHost = '';
  if (baseUrl) {
    try {
      targetHost = new URL(baseUrl).hostname.toLowerCase();
    } catch {
      targetHost = '';
    }
  }
  const canonicalHost = CANONICAL_PROVIDER_HOSTS[providerLower] || '';
  const isCanonicalHost =
    Boolean(canonicalHost && targetHost === canonicalHost) ||
    (isModelProbe && CANONICAL_MODEL_HOSTS.has(targetHost));

  return {
    baseUrl,
    credentialRef: credRef,
    allowPrivateEndpoint,
    isCanonicalHost,
  };
}

export async function computeProbeUnlockPayloadSha256(params: {
  action: 'test_connection' | 'discover_models';
  baseUrl: string;
  credentialRef?: string;
  allowPrivateEndpoint: boolean;
}): Promise<string> {
  return sha256Hex(
    canonicalJson({
      action: params.action,
      allow_private_endpoint: Boolean(params.allowPrivateEndpoint),
      base_url: normalizeProbeBaseUrl(params.baseUrl),
      credential_ref: (params.credentialRef || '').trim(),
    }),
  );
}
