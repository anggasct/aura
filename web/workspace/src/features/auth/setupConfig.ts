import type { AICheckProblem } from '../../api/types';

export type SetupProviderId =
  | 'ollama'
  | 'openai'
  | 'anthropic'
  | 'gemini'
  | 'openrouter'
  | 'opencode-go'
  | 'custom';

export interface ProviderMeta {
  id: SetupProviderId;
  label: string;
  paidBy: string;
  keyUrl: string;
  billingUrl: string;
  limitsUrl: string;
  secondary?: boolean;
}

export const SETUP_PROVIDERS: readonly ProviderMeta[] = [
  {
    id: 'openai',
    label: 'OpenAI',
    paidBy: 'OpenAI',
    keyUrl: 'https://platform.openai.com/api-keys',
    billingUrl: 'https://platform.openai.com/settings/organization/billing/overview',
    limitsUrl: 'https://platform.openai.com/settings/organization/limits',
  },
  {
    id: 'anthropic',
    label: 'Anthropic',
    paidBy: 'Anthropic',
    keyUrl: 'https://console.anthropic.com/settings/keys',
    billingUrl: 'https://console.anthropic.com/settings/billing',
    limitsUrl: 'https://console.anthropic.com/settings/limits',
  },
  {
    id: 'gemini',
    label: 'Google Gemini',
    paidBy: 'Google',
    keyUrl: 'https://aistudio.google.com/apikey',
    billingUrl: 'https://aistudio.google.com/billing',
    limitsUrl: 'https://console.cloud.google.com/billing',
  },
  {
    id: 'openrouter',
    label: 'OpenRouter',
    paidBy: 'OpenRouter',
    keyUrl: 'https://openrouter.ai/keys',
    billingUrl: 'https://openrouter.ai/credits',
    limitsUrl: 'https://openrouter.ai/settings/keys',
    secondary: true,
  },
  {
    id: 'opencode-go',
    label: 'OpenCode Go',
    paidBy: 'OpenCode',
    keyUrl: 'https://opencode.ai',
    billingUrl: 'https://opencode.ai',
    limitsUrl: 'https://opencode.ai',
    secondary: true,
  },
  {
    id: 'custom',
    label: 'Custom address',
    paidBy: 'your provider',
    keyUrl: '',
    billingUrl: '',
    limitsUrl: '',
    secondary: true,
  },
];

export const CUSTOM_PROTOCOL_OPTIONS = [
  { id: 'openai_chat_compat', label: 'OpenAI Chat Compat' },
  { id: 'openai_responses', label: 'OpenAI Responses' },
  { id: 'anthropic_messages', label: 'Anthropic Messages' },
  { id: 'gemini_native', label: 'Gemini Native' },
] as const;

export const OLLAMA_LIBRARY_URL = 'https://ollama.com/library';

export const DEFAULT_DAILY_LIMIT_DOLLARS = 10;
export const MIN_DAILY_LIMIT_DOLLARS = 1;
export const MAX_DAILY_LIMIT_DOLLARS = 1000;
export const MICROS_PER_DOLLAR = 1_000_000;

export function getProviderMeta(providerId: string): ProviderMeta {
  if (providerId === 'ollama') {
    return {
      id: 'ollama',
      label: 'Ollama',
      paidBy: 'Ollama',
      keyUrl: '',
      billingUrl: '',
      limitsUrl: '',
    };
  }
  const found = SETUP_PROVIDERS.find((p) => p.id === providerId);
  if (found) return found;
  return {
    id: 'custom',
    label: providerId || 'your provider',
    paidBy: providerId || 'your provider',
    keyUrl: '',
    billingUrl: '',
    limitsUrl: '',
  };
}

export function providerDisplayName(providerId: string): string {
  const normalized = providerId.trim().toLowerCase();
  if (!normalized) return 'your AI provider';
  if (normalized === 'ollama') return 'Ollama';
  if (normalized === 'openai') return 'OpenAI';
  if (normalized === 'anthropic') return 'Anthropic';
  if (normalized === 'gemini' || normalized === 'google') return 'Google Gemini';
  if (normalized === 'openrouter') return 'OpenRouter';
  if (normalized === 'opencode-go' || normalized === 'opencode') return 'OpenCode Go';
  if (normalized === 'custom') return 'this provider';
  return providerId;
}

export type ProblemActionKind =
  | 'focus_key'
  | 'open_key_url'
  | 'open_billing_url'
  | 'check_again'
  | 'change_address'
  | 'use_another_ai'
  | 'open_ollama_library'
  | 'pick_another_model'
  | 'give_more_room';

export interface ProblemAction {
  label: string;
  kind: ProblemActionKind;
  href?: string;
}

export interface ProblemPresentation {
  severity: 'danger' | 'warn';
  title: string;
  body: string;
  primary: ProblemAction;
  secondary?: ProblemAction;
  technicalDetail?: string;
  keepKeyFocus?: boolean;
}

export function describeAICheckProblem(params: {
  problem: AICheckProblem | string;
  provider: string;
  model?: string;
  providerMessage?: string;
  canGiveMoreRoom?: boolean;
  isDesktop?: boolean;
}): ProblemPresentation | null {
  const providerMeta = getProviderMeta(params.provider);
  const providerName = providerMeta.id === 'custom' ? 'This provider' : providerMeta.label;
  const modelName = params.model?.trim() || 'This model';
  const computerLabel = params.isDesktop ? 'this computer' : 'your computer';

  switch (params.problem) {
    case '':
    case 'choose_model':
      return null;
    case 'key_rejected':
      return {
        severity: 'danger',
        title: `${providerName} didn't accept this key`,
        body: `It may be incomplete or already deleted. Copy it again from your ${providerName} account, then paste it here.`,
        primary: { label: 'Paste a new key', kind: 'focus_key' },
        secondary: providerMeta.keyUrl
          ? { label: 'Where do I find it?', kind: 'open_key_url', href: providerMeta.keyUrl }
          : undefined,
        keepKeyFocus: true,
      };
    case 'no_credit':
      return {
        severity: 'warn',
        title: `Your ${providerName} account has no credit`,
        body: `The key is right, but ${providerName} won't answer until you add credit.`,
        primary: providerMeta.billingUrl
          ? { label: 'Open billing', kind: 'open_billing_url', href: providerMeta.billingUrl }
          : { label: 'Check again', kind: 'check_again' },
        secondary: providerMeta.billingUrl
          ? { label: 'Check again', kind: 'check_again' }
          : undefined,
        keepKeyFocus: true,
      };
    case 'busy':
      return {
        severity: 'warn',
        title: `${providerName} is busy right now`,
        body: 'Wait a moment and try checking again.',
        primary: { label: 'Check again', kind: 'check_again' },
      };
    case 'unreachable':
      return {
        severity: 'warn',
        title: `Aura can't reach ${providerName}. Check the internet connection of the computer running Aura.`,
        body: 'Once the connection is back, try checking again.',
        primary: { label: 'Check again', kind: 'check_again' },
      };
    case 'bad_address':
      return {
        severity: 'danger',
        title: 'There is no AI service at this address',
        body: 'Check the web address and try again.',
        primary: { label: 'Change the address', kind: 'change_address' },
      };
    case 'address_not_allowed':
      return {
        severity: 'danger',
        title:
          "Aura can't use this address. It works with https addresses, and with addresses that start with 192.168, 10 or 172.16 to 172.31.",
        body: 'Enter an allowed address to continue.',
        primary: { label: 'Change the address', kind: 'change_address' },
      };
    case 'local_not_running':
      return {
        severity: 'warn',
        title: "Ollama isn't running",
        body: `It is installed on ${computerLabel}, but not started. Open Ollama and Aura will notice by itself.`,
        primary: { label: 'Check again', kind: 'check_again' },
        secondary: { label: 'Use another AI', kind: 'use_another_ai' },
      };
    case 'local_no_model':
      return {
        severity: 'warn',
        title: 'Ollama has no model yet',
        body: 'Download a model in Ollama first, or pick an online AI instead.',
        primary: { label: 'Show me how', kind: 'open_ollama_library', href: OLLAMA_LIBRARY_URL },
        secondary: { label: 'Use another AI', kind: 'use_another_ai' },
      };
    case 'model_missing':
      return {
        severity: 'warn',
        title: `${providerName} doesn't know this model`,
        body: 'Choose a different model from the list.',
        primary: { label: 'Pick another model', kind: 'pick_another_model' },
      };
    case 'no_tools':
      return {
        severity: 'warn',
        title: "This model can chat, but can't do tasks",
        body: "It can't search, open files, or use apps, so it isn't enough for Aura.",
        primary: { label: 'Pick another model', kind: 'pick_another_model' },
        secondary: { label: 'Use another AI', kind: 'use_another_ai' },
      };
    case 'little_room':
      return {
        severity: 'warn',
        title: 'This model would forget quickly',
        body:
          params.canGiveMoreRoom !== false
            ? 'Ollama lets it remember too little at once for Aura. Aura can make a copy with more room. Your own model stays as it is.'
            : 'This model has too little memory for Aura. Pick a model with more room.',
        primary:
          params.canGiveMoreRoom !== false
            ? { label: 'Give it more room', kind: 'give_more_room' }
            : { label: 'Pick another model', kind: 'pick_another_model' },
        secondary:
          params.canGiveMoreRoom !== false
            ? { label: 'Pick another model', kind: 'pick_another_model' }
            : { label: 'Use another AI', kind: 'use_another_ai' },
      };
    case 'no_answer':
      return {
        severity: 'warn',
        title: `${modelName} didn't answer in time`,
        body: 'Try checking again, or pick a faster model.',
        primary: { label: 'Check again', kind: 'check_again' },
        secondary: { label: 'Pick another model', kind: 'pick_another_model' },
      };
    default:
      return {
        severity: 'danger',
        title: `${providerName} answered with an error`,
        body: 'Try checking again, or use another AI.',
        primary: { label: 'Check again', kind: 'check_again' },
        secondary: { label: 'Use another AI', kind: 'use_another_ai' },
        technicalDetail: params.providerMessage?.trim() || undefined,
      };
  }
}

export function detectBrowserDeviceName(isDesktop: boolean): string {
  if (typeof navigator === 'undefined') {
    return isDesktop ? 'Aura Desktop' : 'Web Browser';
  }
  const ua = navigator.userAgent || '';
  const os = /Mac OS X|Macintosh/i.test(ua)
    ? 'macOS'
    : /Windows/i.test(ua)
      ? 'Windows'
      : /Android/i.test(ua)
        ? 'Android'
        : /iPhone|iPad/i.test(ua)
          ? 'iOS'
          : 'Linux';
  if (isDesktop) {
    return `Aura Desktop on ${os}`;
  }
  const browser = /Edg\//i.test(ua)
    ? 'Edge'
    : /Firefox\//i.test(ua)
      ? 'Firefox'
      : /Chrome\//i.test(ua)
        ? 'Chrome'
        : /Safari\//i.test(ua)
          ? 'Safari'
          : 'Browser';
  return `${browser} on ${os}`;
}

export function extractSetupSecretFromInput(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return '';
  if (trimmed.includes('://') || trimmed.includes('?')) {
    try {
      const normalized = trimmed.startsWith('?') ? `http://localhost/setup${trimmed}` : trimmed;
      const parsed = new URL(normalized);
      const fromQuery = parsed.searchParams.get('token');
      if (fromQuery && fromQuery.trim()) {
        return fromQuery.trim();
      }
      if (parsed.hash) {
        const hashParams = new URLSearchParams(parsed.hash.replace(/^#/, ''));
        const fromHash = hashParams.get('token');
        if (fromHash && fromHash.trim()) {
          return fromHash.trim();
        }
      }
    } catch {
      const match = /[?&#]token=([^&#\s]+)/i.exec(trimmed);
      if (match && match[1]) {
        try {
          return decodeURIComponent(match[1]).trim();
        } catch {
          return match[1].trim();
        }
      }
    }
  }
  return trimmed;
}

export function detectDeviceTimeZone(): string {
  try {
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone;
    if (typeof tz === 'string' && tz.trim().length > 0) {
      return tz.trim();
    }
  } catch {
  }
  return 'UTC';
}

export function formatTimeZoneSummary(timeZone: string, now: Date = new Date()): string {
  const cleanTz = timeZone.trim() || 'UTC';
  const rawCity = cleanTz.includes('/') ? cleanTz.split('/').pop() || cleanTz : cleanTz;
  const city = rawCity.replace(/_/g, ' ');
  try {
    const formatted = new Intl.DateTimeFormat('en-GB', {
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
      timeZone: cleanTz,
    }).format(now);
    return `${city} time, ${formatted} now`;
  } catch {
    return `${city} time`;
  }
}

export function getCommonTimeZones(currentTz: string): string[] {
  const defaults = [
    'UTC',
    'America/New_York',
    'America/Chicago',
    'America/Denver',
    'America/Los_Angeles',
    'Europe/London',
    'Europe/Berlin',
    'Europe/Paris',
    'Asia/Dubai',
    'Asia/Kolkata',
    'Asia/Bangkok',
    'Asia/Jakarta',
    'Asia/Singapore',
    'Asia/Tokyo',
    'Asia/Seoul',
    'Australia/Sydney',
  ];
  const merged = new Set<string>([currentTz, ...defaults].filter((tz) => tz.trim().length > 0));
  return [...merged];
}

export function isFieldLocked(locked: readonly string[], fieldPath: string): boolean {
  const target = fieldPath.trim().toLowerCase();
  return locked.some((entry) => {
    const norm = entry.trim().toLowerCase().replace(/^\/+/, '').replace(/\//g, '.');
    return norm === target || norm.startsWith(`${target}.`);
  });
}

export function isModelSettingLocked(locked: readonly string[]): boolean {
  return locked.some((entry) => {
    const norm = entry.trim().toLowerCase().replace(/^\/+/, '').replace(/\//g, '.');
    return norm === 'models' || norm.startsWith('models.') || norm === 'model_routes' || norm.startsWith('model_routes.');
  });
}

export function formatDollarAmountFromMicros(micros: number): string {
  const dollars = micros / MICROS_PER_DOLLAR;
  if (!Number.isFinite(dollars) || dollars <= 0) return '$0';
  if (Math.abs(dollars - Math.round(dollars)) < 0.005) {
    return `$${Math.round(dollars)}`;
  }
  return `$${dollars.toFixed(2)}`;
}
