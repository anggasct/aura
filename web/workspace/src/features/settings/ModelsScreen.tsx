import { useState } from 'react';
import type { ConfigDocumentResponse, SecretMeta, TestConnectionResponse } from '../../api/types';
import { CheckCircleIcon, EditIcon, FingerprintIcon, PlusIcon, TrashIcon } from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';

interface ModelsScreenProps {
  doc: ConfigDocumentResponse;
  secrets: SecretMeta[];
  onApplyPatch: (patch: Record<string, unknown>, reason: string) => Promise<void>;
  onTestConnection: (params: {
    kind: string;
    provider: string;
    baseUrl?: string;
    credentialRef?: string;
  }) => Promise<TestConnectionResponse>;
}

interface ModelDefDraft {
  key: string;
  provider: string;
  model: string;
  baseUrl: string;
  apiKeyRef: string;
}

function defToDraft(key: string, raw: Record<string, unknown>): ModelDefDraft {
  const isOllama = raw.protocol === 'openai_chat_compat' && !raw.provider;
  return {
    key,
    provider: isOllama ? 'ollama' : String(raw.provider || 'anthropic'),
    model: String(raw.model || ''),
    baseUrl: String(raw.base_url || ''),
    apiKeyRef: String(raw.api_key_ref || ''),
  };
}

function draftToConfigDef(draft: ModelDefDraft): Record<string, unknown> {
  if (draft.provider === 'ollama') {
    return {
      protocol: 'openai_chat_compat',
      model: draft.model.trim(),
      base_url: draft.baseUrl.trim() || 'http://127.0.0.1:11434/v1',
      capabilities: {
        egress_zone: 'local',
        context_tokens: 131072,
        tokenizer: 'heuristic',
      },
    };
  }
  return {
    provider: draft.provider,
    model: draft.model.trim(),
    ...(draft.baseUrl.trim() ? { base_url: draft.baseUrl.trim() } : {}),
    ...(draft.apiKeyRef.trim() ? { api_key_ref: draft.apiKeyRef.trim() } : {}),
  };
}

export function ModelsScreen({ doc, secrets, onApplyPatch, onTestConnection }: ModelsScreenProps) {
  const modelsCfg = (doc.config.models as Record<string, unknown> | undefined) || {};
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
    model: 'claude-sonnet-4-5',
    baseUrl: '',
    apiKeyRef: '',
  });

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

  const startAddModel = () => {
    setError(null);
    setAddingNew(true);
    setEditingKey(null);
    setDraft({
      key: '',
      provider: 'openai',
      model: 'gpt-4.1',
      baseUrl: '',
      apiKeyRef: '',
    });
  };

  const startEditModel = (key: string) => {
    setError(null);
    setAddingNew(false);
    setEditingKey(key);
    setDraft({ ...defsMap[key] });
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
    if (addingNew && !defaultCandidates.includes(cleanKey)) {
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
    } finally {
      setPhase(null);
    }
  };

  const handleProbe = async (target: ModelDefDraft) => {
    setProbe(null);
    setPhase(`Probing ${target.provider} (${target.model})`);
    try {
      const res = await onTestConnection({
        kind: 'model',
        provider: target.provider,
        baseUrl: target.baseUrl.trim() || undefined,
        credentialRef: target.apiKeyRef.trim() || undefined,
      });
      setProbe(res);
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
                  onChange={(e) => setDraft((d) => ({ ...d, provider: e.target.value }))}
                >
                  <option value="anthropic">Anthropic</option>
                  <option value="openai">OpenAI</option>
                  <option value="gemini">Google Gemini</option>
                  <option value="openrouter">OpenRouter</option>
                  <option value="ollama">Local Ollama</option>
                </select>
              </div>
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
