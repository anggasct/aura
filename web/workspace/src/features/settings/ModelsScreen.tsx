import { useState } from 'react';
import type {
  ConfigDocumentResponse,
  DiscoveredModel,
  DiscoverModelsRequest,
  DiscoverModelsResponse,
  SecretMeta,
  TestConnectionResponse,
} from '../../api/types';
import { CheckCircleIcon, EditIcon, FingerprintIcon, PlusIcon, TrashIcon } from '../../components/Icons';
import { ModelDiscoveryPicker } from '../../components/ModelDiscoveryPicker';
import { PhaseProgress } from '../../components/PhaseProgress';

interface ModelsScreenProps {
  doc: ConfigDocumentResponse;
  secrets: SecretMeta[];
  onApplyPatch: (patch: Record<string, unknown>, reason: string) => Promise<boolean | void>;
  onTestConnection: (params: {
    kind: string;
    provider: string;
    baseUrl?: string;
    credentialRef?: string;
    allowPrivateEndpoint?: boolean;
  }) => Promise<TestConnectionResponse>;
  onDiscoverModels?: (params: DiscoverModelsRequest) => Promise<DiscoverModelsResponse>;
}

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

const BUILTIN_PROVIDER_OPTIONS = [
  { id: 'anthropic', label: 'Anthropic' },
  { id: 'openai', label: 'OpenAI' },
  { id: 'gemini', label: 'Google Gemini' },
  { id: 'openrouter', label: 'OpenRouter' },
  { id: 'ollama', label: 'Local Ollama' },
];

const PROTOCOL_OPTIONS = [
  { id: 'openai_chat_compat', label: 'OpenAI Chat Compat' },
  { id: 'openai_responses', label: 'OpenAI Responses' },
  { id: 'anthropic_messages', label: 'Anthropic Messages' },
  { id: 'gemini_native', label: 'Gemini Native' },
  { id: 'ollama', label: 'Ollama' },
];

interface ModelDefDraft {
  key: string;
  provider: string;
  protocol: string;
  model: string;
  baseUrl: string;
  apiKeyRef: string;
  contextTokens: string;
}

function defToDraft(key: string, raw: Record<string, unknown>): ModelDefDraft {
  const caps = (raw.capabilities as Record<string, unknown> | undefined) || {};
  const rawBaseUrl = String(raw.base_url || '');
  const rawProvider = String(raw.provider || '');
  const rawProtocol = String(raw.protocol || '');
  const isOllama =
    !rawProvider &&
    rawProtocol === 'openai_chat_compat' &&
    (caps.egress_zone === 'local' || rawBaseUrl.includes('11434'));
  const isCustom = !rawProvider && !isOllama && Boolean(rawProtocol);
  return {
    key,
    provider: isOllama ? 'ollama' : isCustom ? 'custom' : rawProvider || 'anthropic',
    protocol: rawProtocol || 'openai_chat_compat',
    model: String(raw.model || ''),
    baseUrl: rawBaseUrl,
    apiKeyRef: String(raw.api_key_ref || ''),
    contextTokens: typeof caps.context_tokens === 'number' && caps.context_tokens > 0 ? String(caps.context_tokens) : '',
  };
}

function draftToConfigDef(draft: ModelDefDraft): Record<string, unknown> {
  const ctxTokens = Number.parseInt(draft.contextTokens.trim(), 10);
  const hasCtx = Number.isFinite(ctxTokens) && ctxTokens > 0;
  if (draft.provider === 'ollama') {
    return {
      protocol: 'openai_chat_compat',
      model: draft.model.trim(),
      base_url: draft.baseUrl.trim() || 'http://127.0.0.1:11434/v1',
      capabilities: {
        egress_zone: 'local',
        context_tokens: hasCtx ? ctxTokens : 131072,
        tokenizer: 'heuristic',
      },
    };
  }
  if (draft.provider === 'custom') {
    return {
      protocol: draft.protocol === 'ollama' ? 'openai_chat_compat' : draft.protocol || 'openai_chat_compat',
      model: draft.model.trim(),
      ...(draft.baseUrl.trim() ? { base_url: draft.baseUrl.trim() } : {}),
      ...(draft.apiKeyRef.trim() ? { api_key_ref: draft.apiKeyRef.trim() } : {}),
      ...(hasCtx ? { capabilities: { context_tokens: ctxTokens } } : {}),
    };
  }
  return {
    provider: draft.provider,
    model: draft.model.trim(),
    ...(draft.baseUrl.trim() ? { base_url: draft.baseUrl.trim() } : {}),
    ...(draft.apiKeyRef.trim() ? { api_key_ref: draft.apiKeyRef.trim() } : {}),
    ...(hasCtx ? { capabilities: { context_tokens: ctxTokens } } : {}),
  };
}

export function ModelsScreen({ doc, secrets, onApplyPatch, onTestConnection, onDiscoverModels }: ModelsScreenProps) {
  const modelsCfg = (doc.config.models as Record<string, unknown> | undefined) || {};
  const configuredProviders = (modelsCfg.providers as Record<string, Record<string, unknown>> | undefined) || {};
  const initialDefs = (modelsCfg.definitions as Record<string, Record<string, unknown>> | undefined) || {
    primary: { provider: 'anthropic', model: 'claude-sonnet-4-5' },
  };
  const initialRoutes = (doc.config.model_routes as Record<string, { candidates?: string[] }> | undefined) || {
    default: { candidates: [Object.keys(initialDefs)[0] || 'primary'] },
    auxiliary: { candidates: [Object.keys(initialDefs)[0] || 'primary'] },
  };
  const usageCfg = (doc.config.usage as Record<string, unknown> | undefined) || {};

  const [defsMap, setDefsMap] = useState<Record<string, ModelDefDraft>>(() => {
    const out: Record<string, ModelDefDraft> = {};
    for (const [k, v] of Object.entries(initialDefs)) {
      out[k] = defToDraft(k, v);
    }
    return out;
  });

  const [defaultCandidates, setDefaultCandidates] = useState<string[]>(
    initialRoutes.default?.candidates?.length ? initialRoutes.default.candidates : [Object.keys(initialDefs)[0] || 'primary'],
  );
  const [auxCandidates, setAuxCandidates] = useState<string[]>(
    initialRoutes.auxiliary?.candidates?.length
      ? initialRoutes.auxiliary.candidates
      : [Object.keys(initialDefs)[0] || 'primary'],
  );

  const [editingKey, setEditingKey] = useState<string | null>(null);
  const [addingNew, setAddingNew] = useState(false);
  const [draft, setDraft] = useState<ModelDefDraft>({
    key: '',
    provider: 'anthropic',
    protocol: 'openai_chat_compat',
    model: 'claude-sonnet-4-5',
    baseUrl: '',
    apiKeyRef: '',
    contextTokens: '',
  });
  const [discoverLoading, setDiscoverLoading] = useState(false);
  const [discoverResult, setDiscoverResult] = useState<DiscoverModelsResponse | null>(null);
  const [discoverError, setDiscoverError] = useState<string | null>(null);

  const [dailyCap, setDailyCap] = useState(
    String(typeof usageCfg.daily_budget_micros === 'number' ? usageCfg.daily_budget_micros / 1_000_000 : 10),
  );
  const [monthlyCap, setMonthlyCap] = useState(
    String(typeof usageCfg.monthly_budget_micros === 'number' ? usageCfg.monthly_budget_micros / 1_000_000 : 100),
  );
  const [phase, setPhase] = useState<string | null>(null);
  const [probe, setProbe] = useState<TestConnectionResponse | null>(null);
  const [error, setError] = useState<string | null>(null);

  const modelKeys = Object.keys(defsMap);
  const providerOptions = (() => {
    const seen = new Set<string>();
    const list: Array<{ id: string; label: string }> = [];
    for (const id of Object.keys(configuredProviders)) {
      if (!seen.has(id)) {
        seen.add(id);
        list.push({ id, label: `${id} (configured)` });
      }
    }
    for (const p of BUILTIN_PROVIDER_OPTIONS) {
      if (!seen.has(p.id)) {
        seen.add(p.id);
        list.push(p);
      }
    }
    list.push({ id: 'custom', label: 'Custom Protocol / Endpoint' });
    return list;
  })();

  const resetDiscovery = () => {
    setDiscoverResult(null);
    setDiscoverError(null);
  };

  const startAddModel = () => {
    setError(null);
    resetDiscovery();
    setAddingNew(true);
    setEditingKey(null);
    setDraft({
      key: '',
      provider: 'openai',
      protocol: 'openai_chat_compat',
      model: 'gpt-4.1',
      baseUrl: '',
      apiKeyRef: '',
      contextTokens: '',
    });
  };

  const startEditModel = (key: string) => {
    setError(null);
    resetDiscovery();
    setAddingNew(false);
    setEditingKey(key);
    setDraft({ ...defsMap[key] });
  };

  const handleDiscoverModels = async () => {
    if (!onDiscoverModels) return;
    setDiscoverLoading(true);
    setDiscoverError(null);
    try {
      const req: DiscoverModelsRequest =
        draft.provider === 'custom'
          ? {
              protocol: draft.protocol,
              base_url: draft.baseUrl.trim() || undefined,
              credential_ref: draft.apiKeyRef.trim() || undefined,
            }
          : {
              provider: draft.provider,
              base_url: draft.baseUrl.trim() || undefined,
              credential_ref: draft.apiKeyRef.trim() || undefined,
            };
      const res = await onDiscoverModels(req);
      setDiscoverResult(res);
    } catch (err) {
      setDiscoverResult(null);
      setDiscoverError(err instanceof Error ? err.message : 'Model discovery failed');
    } finally {
      setDiscoverLoading(false);
    }
  };

  const handleSelectDiscoveredModel = (m: DiscoveredModel) => {
    setDraft((prev) => ({
      ...prev,
      model: m.id,
      contextTokens: m.context_tokens && m.context_tokens > 0 ? String(m.context_tokens) : prev.contextTokens,
    }));
  };

  const commitDraftToLocal = () => {
    const cleanKey = draft.key.trim().toLowerCase().replace(/[^a-z0-9_-]/g, '');
    if (!cleanKey || !draft.model.trim()) {
      setError('Model definition key and model identifier are required.');
      return;
    }
    setError(null);
    setDefsMap((prev) => {
      const next = { ...prev };
      if (editingKey && editingKey !== cleanKey) {
        delete next[editingKey];
      }
      next[cleanKey] = { ...draft, key: cleanKey };
      return next;
    });
    if (editingKey && editingKey !== cleanKey) {
      const remapCandidates = (list: string[]) => {
        const out: string[] = [];
        for (const key of list) {
          const mapped = key === editingKey ? cleanKey : key;
          if (!out.includes(mapped)) {
            out.push(mapped);
          }
        }
        return out;
      };
      setDefaultCandidates(remapCandidates);
      setAuxCandidates(remapCandidates);
    } else if (addingNew && !defaultCandidates.includes(cleanKey)) {
      setDefaultCandidates((prev) => [...prev, cleanKey]);
    }
    setAddingNew(false);
    setEditingKey(null);
  };

  const handleDeleteModel = (key: string) => {
    if (modelKeys.length <= 1) {
      setError('At least one model definition must remain configured.');
      return;
    }
    setDefsMap((prev) => {
      const next = { ...prev };
      delete next[key];
      return next;
    });
    setDefaultCandidates((prev) => prev.filter((k) => k !== key));
    setAuxCandidates((prev) => prev.filter((k) => k !== key));
    if (editingKey === key) setEditingKey(null);
  };

  const toggleRouteCandidate = (
    list: string[],
    setter: (next: string[]) => void,
    key: string,
  ) => {
    if (list.includes(key)) {
      if (list.length <= 1) return;
      setter(list.filter((k) => k !== key));
    } else {
      setter([...list, key]);
    }
  };

  const handleSaveAll = async () => {
    setError(null);
    setPhase('Validating → Applying multi-model definitions, routes & spend caps → Reloading model.Registry');
    try {
      const definitionsPayload: Record<string, unknown> = {};
      for (const [k, d] of Object.entries(defsMap)) {
        definitionsPayload[k] = draftToConfigDef(d);
      }
      for (const oldKey of Object.keys(initialDefs)) {
        if (!(oldKey in defsMap)) {
          definitionsPayload[oldKey] = null;
        }
      }
      const fallbackKey = Object.keys(defsMap)[0];
      await onApplyPatch(
        {
          models: {
            definitions: definitionsPayload,
          },
          model_routes: {
            default: { candidates: defaultCandidates.length ? defaultCandidates : [fallbackKey] },
            auxiliary: { candidates: auxCandidates.length ? auxCandidates : [fallbackKey] },
          },
          usage: {
            daily_budget_micros: Math.max(0, Math.round((Number(dailyCap) || 0) * 1_000_000)),
            monthly_budget_micros: Math.max(0, Math.round((Number(monthlyCap) || 0) * 1_000_000)),
          },
        },
        'update multi-model definitions, fallback routes, and spend caps',
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to save models configuration');
    } finally {
      setPhase(null);
    }
  };

  const handleProbe = async (target: ModelDefDraft) => {
    setError(null);
    setProbe(null);
    const resolvedBaseUrl =
      target.baseUrl.trim() || (target.provider === 'ollama' ? 'http://127.0.0.1:11434/api/tags' : '');
    if (target.provider === 'custom' && !resolvedBaseUrl) {
      setError('Custom provider requires a Base URL to test connection.');
      return;
    }
    const allowPrivateEndpoint =
      target.provider === 'ollama' || (resolvedBaseUrl ? isPrivateOrLoopbackUrl(resolvedBaseUrl) : false);
    setPhase(`Probing ${target.provider} (${target.model})`);
    try {
      const res = await onTestConnection({
        kind: 'model',
        provider: target.provider,
        baseUrl: resolvedBaseUrl || undefined,
        credentialRef: target.apiKeyRef.trim() || undefined,
        allowPrivateEndpoint: allowPrivateEndpoint || undefined,
      });
      setProbe(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Connection probe failed');
    } finally {
      setPhase(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }} data-testid="models-screen">
      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Models, Fallbacks &amp; Budget</h1>
            <p className="card-subtitle">
              Full multi-model CRUD hot-reloaded atomically into <code className="mono">model.Registry</code> and{' '}
              <code className="mono">usage.Ledger</code>.
            </p>
          </div>
          <div className="row-actions">
            <span className="badge badge-global">Global Scope · Tier 1</span>
            <button type="button" className="btn btn-primary btn-sm" onClick={startAddModel}>
              <PlusIcon size={15} />
              <span>Add Model</span>
            </button>
          </div>
        </div>

        {phase && <PhaseProgress label={phase} />}
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}
        {probe && (
          <div className={`banner ${probe.ok ? 'banner-success' : 'banner-danger'}`}>
            <span className="row-actions">
              <CheckCircleIcon size={16} />
              <span>
                {probe.ok ? 'Provider reachable' : 'Probe failed'} · HTTP {probe.status || 0} ·{' '}
                <code className="mono">{probe.latency_ms}ms</code>
              </span>
            </span>
          </div>
        )}

        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th>Key</th>
                <th>Provider</th>
                <th>Model ID</th>
                <th>API Key Ref</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {modelKeys.map((key) => {
                const m = defsMap[key];
                return (
                  <tr key={key}>
                    <td className="mono" style={{ fontWeight: 700 }}>
                      {key}
                    </td>
                    <td>{m.provider}</td>
                    <td className="mono">{m.model}</td>
                    <td className="mono">{m.apiKeyRef || '—'}</td>
                    <td style={{ textAlign: 'right' }}>
                      <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
                        <button type="button" className="btn btn-sm" onClick={() => void handleProbe(m)}>
                          Test Connection
                        </button>
                        <button
                          type="button"
                          className="btn btn-ghost btn-icon"
                          aria-label={`Edit model ${key}`}
                          onClick={() => startEditModel(key)}
                        >
                          <EditIcon size={15} />
                        </button>
                        <button
                          type="button"
                          className="btn btn-ghost btn-icon"
                          aria-label={`Delete model ${key}`}
                          onClick={() => handleDeleteModel(key)}
                        >
                          <TrashIcon size={15} />
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>

        {(addingNew || editingKey !== null) && (
          <div className="card card-compact" style={{ background: 'var(--bg-subtle)' }} data-testid="model-editor-form">
            <strong style={{ fontSize: 14 }}>
              {addingNew ? 'Add Model Definition' : `Edit Model: ${editingKey}`}
            </strong>
            <div className="grid-2">
              <div className="field">
                <label className="field-label" htmlFor="model-def-name">
                  Definition Key
                </label>
                <input
                  id="model-def-name"
                  className="input mono"
                  value={draft.key}
                  onChange={(e) => setDraft((d) => ({ ...d, key: e.target.value }))}
                  placeholder="fast_fallback"
                />
              </div>
              <div className="field">
                <label className="field-label" htmlFor="model-provider">
                  Provider
                </label>
                <select
                  id="model-provider"
                  className="select"
                  value={draft.provider}
                  onChange={(e) => {
                    resetDiscovery();
                    setDraft((d) => ({ ...d, provider: e.target.value }));
                  }}
                >
                  {providerOptions.map((opt) => (
                    <option key={opt.id} value={opt.id}>
                      {opt.label}
                    </option>
                  ))}
                </select>
              </div>
              {draft.provider === 'custom' && (
                <div className="field">
                  <label className="field-label" htmlFor="model-protocol">
                    Protocol
                  </label>
                  <select
                    id="model-protocol"
                    className="select"
                    value={draft.protocol}
                    onChange={(e) => {
                      resetDiscovery();
                      setDraft((d) => ({ ...d, protocol: e.target.value }));
                    }}
                  >
                    {PROTOCOL_OPTIONS.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.label}
                      </option>
                    ))}
                  </select>
                </div>
              )}
              <div className="field">
                <label className="field-label" htmlFor="model-id">
                  Model Identifier
                </label>
                <input
                  id="model-id"
                  className="input mono"
                  value={draft.model}
                  onChange={(e) => setDraft((d) => ({ ...d, model: e.target.value }))}
                />
              </div>
              <div className="field">
                <label className="field-label" htmlFor="model-context-tokens">
                  Context Tokens (optional)
                </label>
                <input
                  id="model-context-tokens"
                  type="number"
                  className="input mono"
                  value={draft.contextTokens}
                  onChange={(e) => setDraft((d) => ({ ...d, contextTokens: e.target.value }))}
                  placeholder="Auto-filled from Fetch Models"
                />
              </div>
              <div className="field">
                <label className="field-label" htmlFor="model-secret-ref">
                  API Key Reference (<code className="mono">vault://</code>)
                </label>
                <select
                  id="model-secret-ref"
                  className="select mono"
                  value={draft.apiKeyRef}
                  onChange={(e) => setDraft((d) => ({ ...d, apiKeyRef: e.target.value }))}
                >
                  <option value="">None / Inherit provider</option>
                  {secrets.map((s) => (
                    <option key={s.name} value={`vault://${s.name}`}>
                      vault://{s.name} ({s.mesh_scope})
                    </option>
                  ))}
                </select>
              </div>
            </div>

            <div className="field">
              <label className="field-label" htmlFor="model-base-url">
                <span>Custom Base URL</span>
                <span className="badge badge-warn">
                  <FingerprintIcon size={12} /> Passkey Required on Change
                </span>
              </label>
              <input
                id="model-base-url"
                className="input mono"
                value={draft.baseUrl}
                onChange={(e) => setDraft((d) => ({ ...d, baseUrl: e.target.value }))}
                placeholder="Optional custom endpoint URL"
              />
            </div>

            {onDiscoverModels && (
              <ModelDiscoveryPicker
                loading={discoverLoading}
                result={discoverResult}
                error={discoverError}
                selectedModelId={draft.model}
                disabled={phase !== null}
                onFetch={() => void handleDiscoverModels()}
                onSelect={handleSelectDiscoveredModel}
              />
            )}

            <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => {
                  setAddingNew(false);
                  setEditingKey(null);
                }}
              >
                Cancel
              </button>
              <button type="button" className="btn btn-primary btn-sm" onClick={commitDraftToLocal}>
                Apply Model Draft
              </button>
            </div>
          </div>
        )}

        <div className="grid-2">
          <div className="field">
            <span className="field-label">Default Route Fallback Chain</span>
            <div className="row-actions">
              {modelKeys.map((k) => (
                <button
                  key={k}
                  type="button"
                  className={`btn btn-sm ${defaultCandidates.includes(k) ? 'btn-primary' : ''}`}
                  onClick={() => toggleRouteCandidate(defaultCandidates, setDefaultCandidates, k)}
                >
                  <span className="mono">{k}</span>
                  {defaultCandidates.includes(k) && (
                    <span className="mono">#{defaultCandidates.indexOf(k) + 1}</span>
                  )}
                </button>
              ))}
            </div>
          </div>

          <div className="field">
            <span className="field-label">Auxiliary Route Fallback Chain</span>
            <div className="row-actions">
              {modelKeys.map((k) => (
                <button
                  key={k}
                  type="button"
                  className={`btn btn-sm ${auxCandidates.includes(k) ? 'btn-primary' : ''}`}
                  onClick={() => toggleRouteCandidate(auxCandidates, setAuxCandidates, k)}
                >
                  <span className="mono">{k}</span>
                  {auxCandidates.includes(k) && (
                    <span className="mono">#{auxCandidates.indexOf(k) + 1}</span>
                  )}
                </button>
              ))}
            </div>
          </div>
        </div>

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
          <button type="button" className="btn btn-primary" onClick={() => void handleSaveAll()} disabled={phase !== null}>
            Save Models &amp; Budget
          </button>
        </div>
      </div>
    </div>
  );
}
