import { useMemo, useState } from 'react';
import type {
  ConfigDocumentResponse,
  DiscoveredModel,
  DiscoverModelsRequest,
  DiscoverModelsResponse,
  SecretMeta,
  TestConnectionResponse,
} from '../../api/types';
import { CheckCircleIcon, FingerprintIcon, PlusIcon, RefreshIcon } from '../../components/Icons';
import { formatContextTokens } from '../../components/ModelDiscoveryPicker';
import { PhaseProgress } from '../../components/PhaseProgress';

interface ModelsScreenProps {
  doc: ConfigDocumentResponse;
  secrets: SecretMeta[];
  onApplyPatch: (patch: Record<string, unknown>, reason: string) => Promise<boolean | void>;
  onTestConnection: (params: {
    kind: string;
    provider: string;
    protocol?: string;
    baseUrl?: string;
    credentialRef?: string;
    allowPrivateEndpoint?: boolean;
  }) => Promise<TestConnectionResponse>;
  onDiscoverModels?: (params: DiscoverModelsRequest) => Promise<DiscoverModelsResponse>;
  onPutSecret?: (name: string, value: string, meshScope: 'global' | 'node_local') => Promise<boolean | void>;
  onOpenSecretMigration?: () => void;
}

const BUILTIN_PROVIDERS = [
  {
    id: 'anthropic',
    label: 'Anthropic',
    protocol: 'anthropic_messages',
    defaultBaseUrl: 'https://api.anthropic.com/v1',
    suggestedSecret: 'anthropic_api_key',
    requiresKey: true,
  },
  {
    id: 'openai',
    label: 'OpenAI',
    protocol: 'openai_responses',
    defaultBaseUrl: 'https://api.openai.com/v1',
    suggestedSecret: 'openai_api_key',
    requiresKey: true,
  },
  {
    id: 'gemini',
    label: 'Google Gemini',
    protocol: 'gemini_native',
    defaultBaseUrl: 'https://generativelanguage.googleapis.com/v1beta',
    suggestedSecret: 'gemini_api_key',
    requiresKey: true,
  },
  {
    id: 'openrouter',
    label: 'OpenRouter',
    protocol: 'openai_chat_compat',
    defaultBaseUrl: 'https://openrouter.ai/api/v1',
    suggestedSecret: 'openrouter_api_key',
    requiresKey: true,
  },
  {
    id: 'opencode-go',
    label: 'OpenCode Go',
    protocol: 'openai_responses',
    defaultBaseUrl: 'https://opencode.ai/zen/go/v1',
    suggestedSecret: 'opencode_api_key',
    requiresKey: true,
  },
  {
    id: 'ollama',
    label: 'Local Ollama',
    protocol: 'openai_chat_compat',
    defaultBaseUrl: 'http://127.0.0.1:11434/v1',
    suggestedSecret: '',
    requiresKey: false,
  },
] as const;

const PROTOCOL_OPTIONS = [
  { id: 'openai_chat_compat', label: 'OpenAI Chat Compat' },
  { id: 'openai_responses', label: 'OpenAI Responses' },
  { id: 'anthropic_messages', label: 'Anthropic Messages' },
  { id: 'gemini_native', label: 'Gemini Native' },
];

function isPrivateOrLoopbackUrl(rawUrl: string): boolean {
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

export function slugifyModelKey(providerId: string, modelId: string, existingKeys?: Set<string>): string {
  const raw = `${providerId}_${modelId}`
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '_')
    .replace(/_+/g, '_')
    .replace(/^_+|_+$/g, '');
  let base = raw || 'model';
  if (!/^[a-z]/.test(base)) {
    base = `m_${base}`;
  }
  base = base.slice(0, 44);
  if (base.length < 2) {
    base = `${base}_m`;
  }
  if (!existingKeys || !existingKeys.has(base)) {
    return base;
  }
  for (let i = 2; i < 100; i++) {
    const candidate = `${base.slice(0, 44)}_${i}`;
    if (!existingKeys.has(candidate)) {
      return candidate;
    }
  }
  return `${base.slice(0, 40)}_${Date.now() % 10000}`;
}

export function formatPricingPill(pricing?: {
  micros_per_million_input_tokens: number;
  micros_per_million_output_tokens: number;
}): string | null {
  if (!pricing) return null;
  if (pricing.micros_per_million_input_tokens <= 0 && pricing.micros_per_million_output_tokens <= 0) return null;
  const inPer1M = pricing.micros_per_million_input_tokens / 1_000_000;
  const outPer1M = pricing.micros_per_million_output_tokens / 1_000_000;
  const fmt = (val: number) => (val >= 1 ? `$${val.toFixed(2)}` : `$${val.toFixed(3)}`);
  return `${fmt(inPer1M)}/${fmt(outPer1M)} / 1M`;
}

interface ProviderCardState {
  id: string;
  label: string;
  isBuiltin: boolean;
  protocol: string;
  baseUrl: string;
  apiKeyRef: string;
  isCustomStored: boolean;
}

interface ProviderDiscoveryState {
  loading: boolean;
  ok?: boolean;
  status?: number;
  latencyMs?: number;
  message?: string;
  discoverySupported?: boolean;
  discoveryNote?: string;
  models: DiscoveredModel[];
  error?: string;
}

function inferProviderIdForDef(def: Record<string, unknown>): string {
  const provider = String(def.provider || '').trim();
  if (provider) return provider;
  const baseUrl = String(def.base_url || '');
  const caps = (def.capabilities as Record<string, unknown> | undefined) || {};
  if (caps.egress_zone === 'local' || baseUrl.includes('11434')) {
    return 'ollama';
  }
  return 'custom';
}

function buildDefinitionObject(
  card: ProviderCardState,
  model: DiscoveredModel,
): Record<string, unknown> {
  const caps = model.capabilities;
  const ctx = model.context_tokens && model.context_tokens > 0 ? model.context_tokens : card.id === 'ollama' ? 131072 : 128000;
  const normalizedCaps: Record<string, unknown> = {
    context_tokens: ctx,
    streaming: caps?.streaming ?? true,
    tools: caps?.tools ?? true,
    structured_output: caps?.structured_output ?? true,
    vision: caps?.vision ?? false,
    reasoning: caps?.reasoning ?? false,
    tokenizer: caps?.tokenizer || (card.id === 'ollama' ? 'heuristic' : 'cl100k_base'),
    egress_zone: caps?.egress_zone || (card.id === 'ollama' ? 'local' : 'cloud'),
  };
  const pricing = model.pricing;
  const hasRates =
    Boolean(pricing) &&
    ((pricing?.micros_per_million_input_tokens || 0) > 0 || (pricing?.micros_per_million_output_tokens || 0) > 0);
  if (hasRates && pricing) {
    normalizedCaps.micros_per_million_input_tokens = pricing.micros_per_million_input_tokens;
    normalizedCaps.micros_per_million_output_tokens = pricing.micros_per_million_output_tokens;
    if ((pricing.micros_per_million_cache_tokens || 0) > 0) {
      normalizedCaps.micros_per_million_cache_tokens = pricing.micros_per_million_cache_tokens;
    }
    if ((pricing.micros_per_million_cache_write_tokens || 0) > 0) {
      normalizedCaps.micros_per_million_cache_write_tokens = pricing.micros_per_million_cache_write_tokens;
    }
    if ((pricing.micros_per_million_reasoning_tokens || 0) > 0) {
      normalizedCaps.micros_per_million_reasoning_tokens = pricing.micros_per_million_reasoning_tokens;
    }
  } else if (normalizedCaps.egress_zone !== 'local') {
    normalizedCaps.unmetered = true;
  }
  if (card.id === 'ollama') {
    return {
      protocol: 'openai_chat_compat',
      model: model.id,
      base_url: card.baseUrl.trim() || 'http://127.0.0.1:11434/v1',
      capabilities: normalizedCaps,
    };
  }
  const base: Record<string, unknown> = {
    model: model.id,
    capabilities: normalizedCaps,
  };
  if (card.isBuiltin || card.isCustomStored) {
    base.provider = card.id;
  } else {
    base.protocol = model.recommended_protocol || card.protocol || 'openai_chat_compat';
  }
  if (card.baseUrl.trim() && !card.isBuiltin && !card.isCustomStored) {
    base.base_url = card.baseUrl.trim();
  }
  if (card.apiKeyRef.trim() && !card.isCustomStored) {
    base.api_key_ref = card.apiKeyRef.trim();
  }
  return base;
}

export function collectReferencedModelKeys(
  config: Record<string, unknown>,
  nextDefault: string[],
  nextAux: string[],
  nextAdaptive: Record<string, unknown>,
  nextRouting: Record<string, string | null>,
): Set<string> {
  const referenced = new Set<string>([...nextDefault, ...nextAux]);
  const addStr = (val: unknown) => {
    if (typeof val === 'string' && val.trim()) {
      referenced.add(val.trim());
    }
  };
  const asRecord = (val: unknown): Record<string, unknown> | null =>
    val !== null && typeof val === 'object' && !Array.isArray(val) ? (val as Record<string, unknown>) : null;

  addStr(nextAdaptive.fast_route);
  addStr(nextAdaptive.deep_route);
  addStr(nextAdaptive.edge_route);
  for (const roleVal of Object.values(nextRouting)) {
    addStr(roleVal);
  }

  const routesCfg = asRecord(config.model_routes);
  if (routesCfg) {
    for (const [routeName, routeRaw] of Object.entries(routesCfg)) {
      if (routeName === 'default' || routeName === 'primary' || routeName === 'auxiliary') continue;
      const routeObj = asRecord(routeRaw);
      if (routeObj && Array.isArray(routeObj.candidates)) {
        for (const candidate of routeObj.candidates) {
          addStr(candidate);
        }
      }
    }
  }

  const reviewerCfg = asRecord(config.reviewer);
  if (reviewerCfg) {
    addStr(reviewerCfg.model_route);
  }

  const imageGenCfg = asRecord(config.image_generation);
  const imageGenRoute = asRecord(imageGenCfg?.route);
  if (imageGenRoute) {
    addStr(imageGenRoute.primary);
    if (Array.isArray(imageGenRoute.fallbacks)) {
      for (const fb of imageGenRoute.fallbacks) {
        addStr(fb);
      }
    }
  }

  const limitationsCfg = asRecord(config.limitations);
  const limitationsEval = asRecord(limitationsCfg?.eval);
  if (limitationsEval) {
    addStr(limitationsEval.judge_route);
  }

  const knowledgeCfg = asRecord(config.knowledge);
  if (knowledgeCfg) {
    if (typeof knowledgeCfg.embedding === 'string') {
      addStr(knowledgeCfg.embedding);
    } else {
      const emb = asRecord(knowledgeCfg.embedding);
      if (emb) {
        addStr(emb.model);
        addStr(emb.route);
        addStr(emb.model_route);
      }
    }
    const rerank = asRecord(knowledgeCfg.rerank);
    if (rerank) {
      addStr(rerank.model);
      addStr(rerank.route);
      addStr(rerank.model_route);
    }
  }

  const selfImprovementCfg = asRecord(config.self_improvement);
  if (selfImprovementCfg) {
    for (const [key, val] of Object.entries(selfImprovementCfg)) {
      if (key.endsWith('_model_route')) {
        addStr(val);
      }
    }
  }

  const agentsCfg = asRecord(config.agents);
  if (agentsCfg && Array.isArray(agentsCfg.definitions)) {
    for (const rawDef of agentsCfg.definitions) {
      const def = asRecord(rawDef);
      if (!def) continue;
      addStr(def.model_route);
      const ar = asRecord(def.adaptive_routing);
      if (ar) {
        addStr(ar.fast_route);
        addStr(ar.deep_route);
        addStr(ar.edge_route);
      }
    }
  }

  return referenced;
}

export function ModelsScreen({
  doc,
  secrets,
  onApplyPatch,
  onTestConnection,
  onDiscoverModels,
  onPutSecret,
  onOpenSecretMigration,
}: ModelsScreenProps) {
  const modelsCfg = (doc.config.models as Record<string, unknown> | undefined) || {};
  const configuredProviders = (modelsCfg.providers as Record<string, Record<string, unknown>> | undefined) || {};
  const configuredDefs = (modelsCfg.definitions as Record<string, Record<string, unknown>> | undefined) || {};
  const routesCfg = (doc.config.model_routes as Record<string, { candidates?: string[] }> | undefined) || {};
  const routingCfg = (modelsCfg.routing as Record<string, string> | undefined) || {};
  const adaptiveCfg = (modelsCfg.adaptive as Record<string, unknown> | undefined) || {};
  const usageCfg = (doc.config.usage as Record<string, unknown> | undefined) || {};

  const defaultCandidates = routesCfg.default?.candidates || routesCfg.primary?.candidates || [];
  const auxCandidates = routesCfg.auxiliary?.candidates || [];
  const primaryKey = defaultCandidates[0] || '';
  const fallbackKeys = defaultCandidates.slice(1, 4);
  const fastKey = String(adaptiveCfg.fast_route || auxCandidates[0] || '');

  const initialProviderCards = useMemo<ProviderCardState[]>(() => {
    const map = new Map<string, ProviderCardState>();
    for (const [provId, preset] of Object.entries(configuredProviders)) {
      const builtin = BUILTIN_PROVIDERS.find((b) => b.id === provId);
      map.set(provId, {
        id: provId,
        label: builtin ? builtin.label : provId,
        isBuiltin: Boolean(builtin),
        protocol: String(preset.protocol || builtin?.protocol || 'openai_chat_compat'),
        baseUrl: String(preset.base_url || builtin?.defaultBaseUrl || ''),
        apiKeyRef: String(preset.api_key_ref || ''),
        isCustomStored: true,
      });
    }
    for (const def of Object.values(configuredDefs)) {
      const provId = inferProviderIdForDef(def);
      if (!map.has(provId)) {
        const builtin = BUILTIN_PROVIDERS.find((b) => b.id === provId);
        map.set(provId, {
          id: provId,
          label: builtin ? builtin.label : provId === 'custom' ? 'Custom Endpoint' : provId,
          isBuiltin: Boolean(builtin),
          protocol: String(def.protocol || builtin?.protocol || 'openai_chat_compat'),
          baseUrl: String(def.base_url || builtin?.defaultBaseUrl || ''),
          apiKeyRef: String(def.api_key_ref || ''),
          isCustomStored: false,
        });
      } else {
        const existing = map.get(provId);
        if (existing && !existing.apiKeyRef && typeof def.api_key_ref === 'string' && def.api_key_ref) {
          existing.apiKeyRef = def.api_key_ref;
        }
      }
    }
    return Array.from(map.values());
  }, [configuredProviders, configuredDefs]);

  const [addedCards, setAddedCards] = useState<ProviderCardState[]>([]);
  const [cardEdits, setCardEdits] = useState<Record<string, Partial<ProviderCardState>>>({});
  const [discoveryByProvider, setDiscoveryByProvider] = useState<Record<string, ProviderDiscoveryState>>({});
  const [searchByProvider, setSearchByProvider] = useState<Record<string, string>>({});
  const [showCustomModelFor, setShowCustomModelFor] = useState<Record<string, boolean>>({});
  const [customModelIdByProvider, setCustomModelIdByProvider] = useState<Record<string, string>>({});
  const [customCtxByProvider, setCustomCtxByProvider] = useState<Record<string, string>>({});

  const [connectOpen, setConnectOpen] = useState(false);
  const [connectPreset, setConnectPreset] = useState<string>('openrouter');
  const [connectCustomId, setConnectCustomId] = useState('');
  const [connectProtocol, setConnectProtocol] = useState('openai_chat_compat');
  const [connectBaseUrl, setConnectBaseUrl] = useState('https://openrouter.ai/api/v1');
  const [connectKeyRef, setConnectKeyRef] = useState('');
  const [inlineSecretMode, setInlineSecretMode] = useState(false);
  const [inlineSecretName, setInlineSecretName] = useState('openrouter_api_key');
  const [inlineSecretValue, setInlineSecretValue] = useState('');

  const [dailyCap, setDailyCap] = useState(
    String(typeof usageCfg.daily_budget_micros === 'number' ? usageCfg.daily_budget_micros / 1_000_000 : 10),
  );
  const [monthlyCap, setMonthlyCap] = useState(
    String(typeof usageCfg.monthly_budget_micros === 'number' ? usageCfg.monthly_budget_micros / 1_000_000 : 100),
  );

  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const providerCards = useMemo<ProviderCardState[]>(() => {
    const combined = [...initialProviderCards];
    for (const added of addedCards) {
      if (!combined.some((c) => c.id === added.id)) {
        combined.push(added);
      }
    }
    return combined.map((c) => ({
      ...c,
      ...(cardEdits[c.id] || {}),
    }));
  }, [initialProviderCards, addedCards, cardEdits]);

  const findDefinitionKeyForModel = (providerId: string, modelId: string): string | null => {
    for (const [defKey, def] of Object.entries(configuredDefs)) {
      const defProv = inferProviderIdForDef(def);
      if (defProv === providerId && String(def.model || '') === modelId) {
        return defKey;
      }
    }
    return null;
  };

  const getModelsForCard = (card: ProviderCardState): DiscoveredModel[] => {
    const discovered = discoveryByProvider[card.id]?.models || [];
    const seen = new Set(discovered.map((m) => m.id));
    const configuredForCard: DiscoveredModel[] = [];
    for (const def of Object.values(configuredDefs)) {
      if (inferProviderIdForDef(def) === card.id) {
        const modelId = String(def.model || '').trim();
        if (modelId && !seen.has(modelId)) {
          seen.add(modelId);
          const caps = (def.capabilities as Record<string, unknown> | undefined) || {};
          configuredForCard.push({
            id: modelId,
            context_tokens: typeof caps.context_tokens === 'number' ? caps.context_tokens : undefined,
            capabilities: {
              streaming: Boolean(caps.streaming ?? true),
              tools: Boolean(caps.tools ?? true),
              structured_output: Boolean(caps.structured_output ?? true),
              vision: Boolean(caps.vision ?? false),
              reasoning: Boolean(caps.reasoning ?? false),
              tokenizer: String(caps.tokenizer || 'cl100k_base'),
              egress_zone: String(caps.egress_zone || (card.id === 'ollama' ? 'local' : 'cloud')),
            },
          });
        }
      }
    }
    return [...configuredForCard, ...discovered];
  };

  const probeAndDiscoverCard = async (card: ProviderCardState) => {
    setError(null);
    setDiscoveryByProvider((prev) => ({
      ...prev,
      [card.id]: { ...(prev[card.id] || { models: [] }), loading: true, error: undefined },
    }));
    const resolvedBaseUrl =
      card.baseUrl.trim() || (card.id === 'ollama' ? 'http://127.0.0.1:11434/v1' : '');
    const allowPrivate =
      card.id === 'ollama' || (resolvedBaseUrl ? isPrivateOrLoopbackUrl(resolvedBaseUrl) : false);

    try {
      const res = await onTestConnection({
        kind: 'model',
        provider: card.id,
        protocol: card.isBuiltin ? undefined : card.protocol,
        baseUrl: resolvedBaseUrl || undefined,
        credentialRef: card.apiKeyRef.trim() || undefined,
        allowPrivateEndpoint: allowPrivate || undefined,
      });

      let models = res.discovered_models || [];
      let discoverySupported = res.discovery_supported;
      let discoveryNote = res.discovery_note;

      if (res.ok && models.length === 0 && discoverySupported !== false && onDiscoverModels) {
        try {
          const disc = await onDiscoverModels({
            provider: card.isBuiltin || card.isCustomStored ? card.id : undefined,
            protocol: card.isBuiltin ? undefined : card.protocol,
            base_url: resolvedBaseUrl || undefined,
            credential_ref: card.apiKeyRef.trim() || undefined,
            allow_private_endpoint: allowPrivate || undefined,
          });
          if (disc.ok) {
            models = disc.models || [];
            discoverySupported = disc.discovery_supported ?? true;
            discoveryNote = disc.discovery_note || discoveryNote;
          } else if (disc.error) {
            discoveryNote = disc.error;
          }
        } catch {
          discoverySupported = false;
        }
      }

      setDiscoveryByProvider((prev) => ({
        ...prev,
        [card.id]: {
          loading: false,
          ok: res.ok,
          status: res.status,
          latencyMs: res.latency_ms,
          message: res.message,
          discoverySupported: discoverySupported ?? (models.length > 0),
          discoveryNote,
          models,
          error: res.ok ? undefined : res.message || `Probe failed (HTTP ${res.status || 0})`,
        },
      }));
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Provider connection failed';
      setDiscoveryByProvider((prev) => ({
        ...prev,
        [card.id]: {
          loading: false,
          ok: false,
          models: prev[card.id]?.models || [],
          discoverySupported: false,
          error: msg,
        },
      }));
    }
  };

  const handleToggleRole = async (
    card: ProviderCardState,
    model: DiscoveredModel,
    role: 'primary' | 'fallback' | 'fast',
  ) => {
    setError(null);
    setPhase(`Wiring ${model.id} as ${role} → Reloading model.Registry`);
    try {
      const existingDefKeys = new Set(Object.keys(configuredDefs));
      let defKey = findDefinitionKeyForModel(card.id, model.id);
      const defsPatch: Record<string, unknown> = {};

      if (!defKey) {
        defKey = slugifyModelKey(card.id, model.id, existingDefKeys);
        defsPatch[defKey] = buildDefinitionObject(card, model);
      }

      let nextDefault = [...defaultCandidates];
      let nextAux = [...auxCandidates];
      const nextRouting: Record<string, string | null> = { ...routingCfg };
      if (nextRouting.agent === 'default') {
        nextRouting.agent = 'primary';
      }
      const nextAdaptive: Record<string, unknown> = { ...adaptiveCfg };

      if (role === 'primary') {
        nextDefault = [defKey, ...nextDefault.filter((k) => k !== defKey)].slice(0, 4);
        nextRouting.agent = 'primary';
        if (nextAdaptive.enabled) {
          nextAdaptive.deep_route = defKey;
        }
      } else if (role === 'fallback') {
        if (nextDefault.length === 0) {
          nextDefault = [defKey];
        } else {
          const head = nextDefault[0];
          const tail = nextDefault.slice(1);
          if (tail.includes(defKey)) {
            nextDefault = [head, ...tail.filter((k) => k !== defKey)];
          } else if (head !== defKey) {
            nextDefault = [head, ...tail, defKey].slice(0, 4);
          }
        }
      } else if (role === 'fast') {
        if (fastKey === defKey) {
          nextAux = nextAux.filter((k) => k !== defKey);
          if (nextAux.length > 0) {
            nextAdaptive.enabled = true;
            nextAdaptive.fast_route = nextAux[0];
          } else {
            nextAdaptive.enabled = false;
            nextAdaptive.fast_route = '';
            for (const task of ['summarize', 'title', 'curation', 'compression', 'profiling']) {
              if (nextRouting[task] === 'auxiliary') {
                nextRouting[task] = null;
              }
            }
          }
        } else {
          nextAux = [defKey, ...nextAux.filter((k) => k !== defKey)].slice(0, 4);
          nextRouting.summarize = 'auxiliary';
          nextRouting.title = 'auxiliary';
          nextRouting.curation = 'auxiliary';
          nextRouting.compression = 'auxiliary';
          nextRouting.profiling = 'auxiliary';
          nextAdaptive.enabled = true;
          nextAdaptive.fast_route = defKey;
          if (!nextAdaptive.deep_route && nextDefault[0]) {
            nextAdaptive.deep_route = nextDefault[0];
          }
        }
      }

      const referencedKeys = collectReferencedModelKeys(
        doc.config,
        nextDefault,
        nextAux,
        nextAdaptive,
        nextRouting,
      );

      for (const existingKey of Object.keys(configuredDefs)) {
        if (!referencedKeys.has(existingKey) && existingKey !== defKey) {
          const def = configuredDefs[existingKey];
          const autoKey = slugifyModelKey(inferProviderIdForDef(def), String(def.model || ''));
          if (existingKey === autoKey || existingKey.startsWith(`${autoKey}_`)) {
            defsPatch[existingKey] = null;
          }
        }
      }

      const providersPatch: Record<string, unknown> = {};
      if (card.id !== 'ollama' && card.id !== 'custom') {
        const existingProvider = configuredProviders[card.id] || {};
        const providerEntry: Record<string, unknown> = {
          ...existingProvider,
          protocol: card.protocol,
          auth_scheme: existingProvider.auth_scheme || 'bearer',
          session_behavior:
            existingProvider.session_behavior || (card.id === 'opencode-go' ? 'opencode-session' : 'none'),
          ...(card.baseUrl.trim() ? { base_url: card.baseUrl.trim() } : {}),
          ...(card.apiKeyRef.trim() ? { api_key_ref: card.apiKeyRef.trim() } : {}),
        };
        providersPatch[card.id] = providerEntry;
      }

      const modelRoutesPatch: Record<string, unknown> = {};
      if (nextDefault.length > 0) {
        modelRoutesPatch.default = { candidates: nextDefault };
        modelRoutesPatch.primary = { candidates: nextDefault };
      }
      const routingNeedsAuxiliary = Object.values(nextRouting).some((role) => role === 'auxiliary');
      if (nextAux.length > 0) {
        modelRoutesPatch.auxiliary = { candidates: nextAux };
      } else if (routingNeedsAuxiliary && nextDefault.length > 0) {
        modelRoutesPatch.auxiliary = { candidates: nextDefault };
      } else if ('auxiliary' in routesCfg) {
        modelRoutesPatch.auxiliary = null;
      }

      const patch: Record<string, unknown> = {
        models: {
          ...(Object.keys(providersPatch).length > 0 ? { providers: providersPatch } : {}),
          ...(Object.keys(defsPatch).length > 0 ? { definitions: defsPatch } : {}),
          routing: nextRouting,
          adaptive: nextAdaptive,
        },
        ...(Object.keys(modelRoutesPatch).length > 0 ? { model_routes: modelRoutesPatch } : {}),
      };

      await onApplyPatch(patch, `set ${model.id} as ${role} model`);
    } catch (err) {
      setError(err instanceof Error ? err.message : `Failed to assign ${role} role`);
    } finally {
      setPhase(null);
    }
  };

  const handleConnectNewProvider = async () => {
    setError(null);
    const isCustom = connectPreset === 'custom';
    const provId = isCustom
      ? connectCustomId.trim().toLowerCase().replace(/[^a-z0-9_-]/g, '')
      : connectPreset;
    if (!provId) {
      setError('Enter a provider identifier (lowercase letters, digits, _ or -).');
      return;
    }
    const presetMeta = BUILTIN_PROVIDERS.find((b) => b.id === connectPreset);
    let finalKeyRef = connectKeyRef.trim();

    if (inlineSecretMode && inlineSecretName.trim() && inlineSecretValue.trim() && onPutSecret) {
      const stored = await onPutSecret(inlineSecretName.trim(), inlineSecretValue.trim(), 'global');
      if (stored === false) return;
      finalKeyRef = `vault://${inlineSecretName.trim()}`;
      setInlineSecretValue('');
      setInlineSecretMode(false);
    }

    const newCard: ProviderCardState = {
      id: provId,
      label: presetMeta ? presetMeta.label : provId,
      isBuiltin: Boolean(presetMeta),
      protocol: presetMeta ? presetMeta.protocol : connectProtocol,
      baseUrl: connectBaseUrl.trim() || presetMeta?.defaultBaseUrl || '',
      apiKeyRef: finalKeyRef,
      isCustomStored: isCustom,
    };

    setAddedCards((prev) => [...prev.filter((c) => c.id !== newCard.id), newCard]);
    setCardEdits((prev) => ({ ...prev, [newCard.id]: newCard }));
    setConnectOpen(false);
    await probeAndDiscoverCard(newCard);
  };

  const handleSaveSpendCaps = async () => {
    setError(null);
    setPhase('Updating spend caps → Reloading usage.Ledger');
    try {
      await onApplyPatch(
        {
          usage: {
            daily_budget_micros: Math.max(0, Math.round((Number(dailyCap) || 0) * 1_000_000)),
            monthly_budget_micros: Math.max(0, Math.round((Number(monthlyCap) || 0) * 1_000_000)),
          },
        },
        'update model spend caps',
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to save spend caps');
    } finally {
      setPhase(null);
    }
  };

  const describeDefKey = (defKey: string): string => {
    if (!defKey) return 'Not set';
    const def = configuredDefs[defKey];
    if (!def) return defKey;
    return `${String(def.model || defKey)} (${inferProviderIdForDef(def)})`;
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }} data-testid="models-screen">
      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Models &amp; Providers</h1>
            <p className="card-subtitle">
              Connect each provider once with <code className="mono">vault://</code> credentials, auto-discover
              capabilities, and assign <strong>Primary</strong>, <strong>Fallback</strong>, and <strong>Fast</strong>{' '}
              roles in 1 tap.
            </p>
          </div>
          <div className="row-actions">
            <span className="badge badge-global">Global Scope · Tier 1</span>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => setConnectOpen((v) => !v)}
              data-testid="connect-provider-toggle"
            >
              <PlusIcon size={15} />
              <span>Connect Provider</span>
            </button>
          </div>
        </div>

        {phase && <PhaseProgress label={phase} />}
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        <div className="roles-summary-grid" data-testid="active-roles-strip">
          <div className="role-summary-cell">
            <span className="role-summary-value mono" title={`Primary: ${describeDefKey(primaryKey)}`}>
              Primary: {describeDefKey(primaryKey)}
            </span>
          </div>
          <div className="role-summary-cell">
            <span
              className="role-summary-value mono"
              title={`Fallback: ${fallbackKeys.length > 0 ? fallbackKeys.map((k) => describeDefKey(k)).join(' → ') : 'None'}`}
            >
              Fallback:{' '}
              {fallbackKeys.length > 0 ? fallbackKeys.map((k) => describeDefKey(k)).join(' → ') : 'None'}
            </span>
          </div>
          <div className="role-summary-cell">
            <span className="role-summary-value mono" title={`Fast: ${describeDefKey(fastKey)}`}>
              Fast: {describeDefKey(fastKey)}
            </span>
          </div>
          <span className="badge mono">
            Adaptive: {adaptiveCfg.enabled ? 'Enabled' : 'Manual'}
          </span>
        </div>

        {connectOpen && (
          <div
            className="card card-compact"
            style={{ background: 'var(--bg-subtle)' }}
            data-testid="connect-provider-form"
          >
            <strong style={{ fontSize: 14 }}>Connect LLM Provider</strong>
            <div className="grid-2">
              <div className="field">
                <label className="field-label" htmlFor="connect-provider-preset">
                  Provider Preset
                </label>
                <select
                  id="connect-provider-preset"
                  className="select"
                  value={connectPreset}
                  onChange={(e) => {
                    const nextId = e.target.value;
                    setConnectPreset(nextId);
                    const meta = BUILTIN_PROVIDERS.find((b) => b.id === nextId);
                    setConnectBaseUrl(meta?.defaultBaseUrl || '');
                    setInlineSecretName(meta?.suggestedSecret || 'custom_provider_api_key');
                  }}
                >
                  {BUILTIN_PROVIDERS.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.label}
                    </option>
                  ))}
                  <option value="custom">Custom OpenAI-Compatible / Gateway</option>
                </select>
              </div>
              {connectPreset === 'custom' && (
                <>
                  <div className="field">
                    <label className="field-label" htmlFor="connect-provider-id">
                      Provider Name
                    </label>
                    <input
                      id="connect-provider-id"
                      className="input mono"
                      value={connectCustomId}
                      onChange={(e) => setConnectCustomId(e.target.value)}
                      placeholder="router9"
                    />
                  </div>
                  <div className="field">
                    <label className="field-label" htmlFor="connect-provider-protocol">
                      Protocol
                    </label>
                    <select
                      id="connect-provider-protocol"
                      className="select"
                      value={connectProtocol}
                      onChange={(e) => setConnectProtocol(e.target.value)}
                    >
                      {PROTOCOL_OPTIONS.map((p) => (
                        <option key={p.id} value={p.id}>
                          {p.label}
                        </option>
                      ))}
                    </select>
                  </div>
                </>
              )}
              <div className="field">
                <label className="field-label" htmlFor="connect-provider-url">
                  <span>Base URL</span>
                  {connectPreset === 'custom' && (
                    <span className="badge badge-warn">
                      <FingerprintIcon size={11} /> Passkey on Custom Host
                    </span>
                  )}
                </label>
                <input
                  id="connect-provider-url"
                  className="input mono"
                  value={connectBaseUrl}
                  onChange={(e) => setConnectBaseUrl(e.target.value)}
                  placeholder="https://api.example.com/v1"
                />
              </div>
              {connectPreset !== 'ollama' && (
                <div className="field">
                  <label className="field-label" htmlFor="connect-provider-secret">
                    API Key (<code className="mono">vault://</code>)
                  </label>
                  <div className="row-actions" style={{ gap: 6 }}>
                    <select
                      id="connect-provider-secret"
                      className="select mono"
                      style={{ flex: 1 }}
                      value={connectKeyRef}
                      onChange={(e) => setConnectKeyRef(e.target.value)}
                    >
                      <option value="">Select vault:// secret</option>
                      {secrets.map((s) => (
                        <option key={s.name} value={`vault://${s.name}`}>
                          vault://{s.name}
                        </option>
                      ))}
                    </select>
                    {onPutSecret && (
                      <button
                        type="button"
                        className="btn btn-sm"
                        onClick={() => setInlineSecretMode((v) => !v)}
                      >
                        + Add to Vault
                      </button>
                    )}
                  </div>
                </div>
              )}
            </div>

            {inlineSecretMode && onPutSecret && (
              <div className="grid-2">
                <div className="field">
                  <label className="field-label" htmlFor="inline-vault-name">
                    New Vault Secret Name
                  </label>
                  <input
                    id="inline-vault-name"
                    className="input mono"
                    value={inlineSecretName}
                    onChange={(e) => setInlineSecretName(e.target.value)}
                  />
                </div>
                <div className="field">
                  <label className="field-label" htmlFor="inline-vault-value">
                    API Key (Write-Only)
                  </label>
                  <input
                    id="inline-vault-value"
                    type="password"
                    className="input mono"
                    value={inlineSecretValue}
                    onChange={(e) => setInlineSecretValue(e.target.value)}
                    autoComplete="off"
                  />
                </div>
              </div>
            )}

            <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
              <button type="button" className="btn btn-sm" onClick={() => setConnectOpen(false)}>
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                onClick={() => void handleConnectNewProvider()}
                data-testid="connect-provider-submit"
              >
                Connect &amp; Discover Models
              </button>
            </div>
          </div>
        )}
      </div>

      {providerCards.map((card) => {
        const disc = discoveryByProvider[card.id];
        const allModels = getModelsForCard(card);
        const searchQ = (searchByProvider[card.id] || '').trim().toLowerCase();
        const filteredModels = searchQ
          ? allModels.filter(
              (m) =>
                m.id.toLowerCase().includes(searchQ) ||
                (m.display_name || '').toLowerCase().includes(searchQ) ||
                (m.owned_by || '').toLowerCase().includes(searchQ),
            )
          : allModels;
        const isLegacyKey = card.apiKeyRef.startsWith('file://');
        const shouldShowCustomFallback =
          Boolean(showCustomModelFor[card.id]) ||
          disc?.discoverySupported === false ||
          Boolean(disc?.error) ||
          (disc && disc.ok && disc.models.length === 0);

        return (
          <div key={card.id} className="card" data-testid={`provider-card-${card.id}`}>
            <div className="card-header">
              <div>
                <div className="row-actions" style={{ gap: 8, flexWrap: 'wrap' }}>
                  <h2 className="card-title">{card.label}</h2>
                  <span className="badge mono">{card.protocol}</span>
                  {disc?.ok && (
                    <span className="badge badge-success mono">
                      <CheckCircleIcon size={12} /> Connected · {disc.latencyMs ?? 0}ms
                    </span>
                  )}
                </div>
                {card.baseUrl && (
                  <p className="card-subtitle mono" style={{ fontSize: 12 }}>
                    {card.baseUrl}
                  </p>
                )}
              </div>
              <div className="row-actions">
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={disc?.loading || phase !== null}
                  onClick={() => void probeAndDiscoverCard(card)}
                  data-testid={`connect-discover-${card.id}`}
                >
                  <RefreshIcon size={14} />
                  <span>{disc?.loading ? 'Discovering...' : 'Connect & Discover'}</span>
                </button>
              </div>
            </div>

            {card.id !== 'ollama' && (
              <div className="row-actions" style={{ gap: 8, flexWrap: 'wrap' }}>
                <label className="field-label" htmlFor={`provider-key-${card.id}`} style={{ margin: 0 }}>
                  Provider API Key:
                </label>
                <select
                  id={`provider-key-${card.id}`}
                  className="select select-sm mono"
                  style={{ width: 'auto', minWidth: 220 }}
                  value={isLegacyKey ? '' : card.apiKeyRef}
                  onChange={(e) =>
                    setCardEdits((prev) => ({
                      ...prev,
                      [card.id]: { ...(prev[card.id] || {}), apiKeyRef: e.target.value },
                    }))
                  }
                >
                  <option value="">
                    {isLegacyKey ? 'Replace legacy file:// with vault://' : 'Select vault:// secret'}
                  </option>
                  {secrets.map((s) => (
                    <option key={s.name} value={`vault://${s.name}`}>
                      vault://{s.name}
                    </option>
                  ))}
                </select>
                {isLegacyKey && (
                  <button
                    type="button"
                    className="btn btn-sm badge-warn"
                    onClick={onOpenSecretMigration}
                    data-testid={`provider-legacy-badge-${card.id}`}
                  >
                    Legacy file:// · Migrate
                  </button>
                )}
              </div>
            )}

            {disc?.error && (
              <div className="banner banner-danger" role="alert" data-testid={`provider-error-${card.id}`}>
                <span>{disc.error}</span>
              </div>
            )}

            {disc?.discoveryNote && (
              <div className="banner banner-warn" role="status">
                <span>{disc.discoveryNote}</span>
              </div>
            )}

            {allModels.length > 0 && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                {allModels.length > 3 && (
                  <input
                    type="search"
                    className="input input-sm mono"
                    aria-label={`Search ${card.label} models`}
                    placeholder={`Search ${allModels.length} models...`}
                    value={searchByProvider[card.id] || ''}
                    onChange={(e) =>
                      setSearchByProvider((prev) => ({ ...prev, [card.id]: e.target.value }))
                    }
                  />
                )}
                <div
                  style={{ display: 'flex', flexDirection: 'column', gap: 8 }}
                  data-testid={`provider-models-${card.id}`}
                >
                  {filteredModels.map((m) => {
                    const defKey = findDefinitionKeyForModel(card.id, m.id);
                    const isPrimary = Boolean(defKey && primaryKey === defKey);
                    const fallbackIdx = defKey ? fallbackKeys.indexOf(defKey) : -1;
                    const isFallback = fallbackIdx >= 0;
                    const isFast = Boolean(defKey && fastKey === defKey);
                    const ctxLabel = formatContextTokens(m.context_tokens);
                    const priceLabel = formatPricingPill(m.pricing);

                    return (
                      <div
                        key={m.id}
                        className="card card-compact"
                        style={{
                          background: isPrimary || isFast ? 'var(--bg-subtle)' : 'var(--bg-surface)',
                          borderColor: isPrimary ? 'var(--accent-bg)' : undefined,
                        }}
                        data-testid={`provider-model-row-${m.id}`}
                      >
                        <div
                          className="row-actions"
                          style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}
                        >
                          <div style={{ display: 'flex', flexDirection: 'column', gap: 3, minWidth: 0 }}>
                            <strong className="mono" style={{ fontSize: 13 }}>
                              {m.id}
                            </strong>
                            <div className="row-actions" style={{ flexWrap: 'wrap', gap: 4 }}>
                              {m.display_name && m.display_name !== m.id && (
                                <span className="field-hint">{m.display_name}</span>
                              )}
                              {ctxLabel && <span className="badge mono">{ctxLabel}</span>}
                              {m.capabilities?.vision && <span className="badge">Vision</span>}
                              {m.capabilities?.tools && <span className="badge">Tools</span>}
                              {m.capabilities?.reasoning && <span className="badge badge-global">Reasoning</span>}
                              {m.capabilities?.egress_zone === 'local' && (
                                <span className="badge badge-success">Local</span>
                              )}
                              {priceLabel && <span className="badge mono">{priceLabel}</span>}
                            </div>
                          </div>

                          <div className="row-actions" style={{ gap: 6, flexShrink: 0 }}>
                            <button
                              type="button"
                              aria-pressed={isPrimary}
                              disabled={phase !== null}
                              className={`btn btn-sm ${isPrimary ? 'btn-primary' : ''}`}
                              onClick={() => void handleToggleRole(card, m, 'primary')}
                              data-testid={`role-primary-${m.id}`}
                            >
                              Primary
                            </button>
                            <button
                              type="button"
                              aria-pressed={isFallback}
                              disabled={phase !== null || isPrimary}
                              className={`btn btn-sm ${isFallback ? 'btn-primary' : ''}`}
                              onClick={() => void handleToggleRole(card, m, 'fallback')}
                              data-testid={`role-fallback-${m.id}`}
                            >
                              {isFallback ? `Fallback #${fallbackIdx + 1}` : 'Fallback'}
                            </button>
                            <button
                              type="button"
                              aria-pressed={isFast}
                              disabled={phase !== null}
                              className={`btn btn-sm ${isFast ? 'btn-primary' : ''}`}
                              onClick={() => void handleToggleRole(card, m, 'fast')}
                              data-testid={`role-fast-${m.id}`}
                            >
                              Fast
                            </button>
                          </div>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>
            )}

            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              {!shouldShowCustomFallback ? (
                <div>
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    onClick={() => setShowCustomModelFor((prev) => ({ ...prev, [card.id]: true }))}
                    data-testid={`show-custom-model-${card.id}`}
                  >
                    + Custom Model ID…
                  </button>
                </div>
              ) : (
                <div
                  className="card card-compact"
                  style={{ background: 'var(--bg-subtle)' }}
                  data-testid={`custom-model-fallback-${card.id}`}
                >
                  <span className="field-label">Custom Model Fallback</span>
                  <div className="row-actions" style={{ flexWrap: 'wrap', gap: 8 }}>
                    <input
                      aria-label={`Custom Model ID for ${card.label}`}
                      className="input input-sm mono"
                      style={{ flex: 2, minWidth: 200 }}
                      placeholder="provider/custom-model-id"
                      value={customModelIdByProvider[card.id] || ''}
                      onChange={(e) =>
                        setCustomModelIdByProvider((prev) => ({ ...prev, [card.id]: e.target.value }))
                      }
                    />
                    <input
                      aria-label={`Context tokens for ${card.label}`}
                      type="number"
                      className="input input-sm mono"
                      style={{ width: 130 }}
                      placeholder="128000 ctx"
                      value={customCtxByProvider[card.id] || ''}
                      onChange={(e) =>
                        setCustomCtxByProvider((prev) => ({ ...prev, [card.id]: e.target.value }))
                      }
                    />
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={!(customModelIdByProvider[card.id] || '').trim() || phase !== null}
                      onClick={() => {
                        const modelId = (customModelIdByProvider[card.id] || '').trim();
                        if (!modelId) return;
                        const ctx = Number.parseInt(customCtxByProvider[card.id] || '', 10);
                        void handleToggleRole(
                          card,
                          {
                            id: modelId,
                            context_tokens: Number.isFinite(ctx) && ctx > 0 ? ctx : 128000,
                          },
                          'primary',
                        );
                        setCustomModelIdByProvider((prev) => ({ ...prev, [card.id]: '' }));
                      }}
                    >
                      Use as Primary
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={!(customModelIdByProvider[card.id] || '').trim() || phase !== null}
                      onClick={() => {
                        const modelId = (customModelIdByProvider[card.id] || '').trim();
                        if (!modelId) return;
                        const ctx = Number.parseInt(customCtxByProvider[card.id] || '', 10);
                        void handleToggleRole(
                          card,
                          {
                            id: modelId,
                            context_tokens: Number.isFinite(ctx) && ctx > 0 ? ctx : 128000,
                          },
                          'fallback',
                        );
                        setCustomModelIdByProvider((prev) => ({ ...prev, [card.id]: '' }));
                      }}
                    >
                      Use as Fallback
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={!(customModelIdByProvider[card.id] || '').trim() || phase !== null}
                      onClick={() => {
                        const modelId = (customModelIdByProvider[card.id] || '').trim();
                        if (!modelId) return;
                        const ctx = Number.parseInt(customCtxByProvider[card.id] || '', 10);
                        void handleToggleRole(
                          card,
                          {
                            id: modelId,
                            context_tokens: Number.isFinite(ctx) && ctx > 0 ? ctx : 128000,
                          },
                          'fast',
                        );
                        setCustomModelIdByProvider((prev) => ({ ...prev, [card.id]: '' }));
                      }}
                    >
                      Use as Fast
                    </button>
                  </div>
                </div>
              )}
            </div>
          </div>
        );
      })}

      <div className="card">
        <h2 className="card-title">Spend Caps</h2>
        <div className="grid-2">
          <div className="field">
            <label className="field-label" htmlFor="usage-daily-cap">
              Daily Spend Cap (USD)
            </label>
            <input
              id="usage-daily-cap"
              type="number"
              className="input mono"
              value={dailyCap}
              onChange={(e) => setDailyCap(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="usage-monthly-cap">
              Monthly Spend Cap (USD)
            </label>
            <input
              id="usage-monthly-cap"
              type="number"
              className="input mono"
              value={monthlyCap}
              onChange={(e) => setMonthlyCap(e.target.value)}
            />
          </div>
        </div>
        <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            onClick={() => void handleSaveSpendCaps()}
            disabled={phase !== null}
          >
            Save Spend Caps
          </button>
        </div>
      </div>
    </div>
  );
}
