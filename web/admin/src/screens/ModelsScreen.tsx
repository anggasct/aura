import { useState } from 'react';
import type { ConfigDocumentResponse, SecretMeta, TestConnectionResponse } from '../api/types';
import { CheckCircleIcon, FingerprintIcon } from '../components/Icons';
import { PhaseProgress } from '../components/PhaseProgress';

interface ModelsScreenProps {
  doc: ConfigDocumentResponse;
  secrets: SecretMeta[];
  onApplyPatch: (patch: Record<string, unknown>, reason: string) => Promise<void>;
  onTestConnection: (params: { kind: string; provider: string; baseUrl?: string; credentialRef?: string }) => Promise<TestConnectionResponse>;
}

export function ModelsScreen({ doc, secrets, onApplyPatch, onTestConnection }: ModelsScreenProps) {
  const modelsCfg = (doc.config.models as Record<string, unknown> | undefined) || {};
  const definitions = (modelsCfg.definitions as Record<string, Record<string, unknown>> | undefined) || {};
  const usageCfg = (doc.config.usage as Record<string, unknown> | undefined) || {};

  const [defName, setDefName] = useState(Object.keys(definitions)[0] || 'primary');
  const currentDef = definitions[defName] || {};
  const isOllamaDef = currentDef.protocol === 'openai_chat_compat' && !currentDef.provider;
  const [provider, setProvider] = useState(isOllamaDef ? 'ollama' : String(currentDef.provider || 'anthropic'));
  const [modelId, setModelId] = useState(String(currentDef.model || 'claude-sonnet-4-5'));
  const [baseUrl, setBaseUrl] = useState(String(currentDef.base_url || ''));
  const [apiKeyRef, setApiKeyRef] = useState(String(currentDef.api_key_ref || ''));
  const [dailyCap, setDailyCap] = useState(
    String(typeof usageCfg.daily_budget_micros === 'number' ? usageCfg.daily_budget_micros / 1_000_000 : 10),
  );
  const [monthlyCap, setMonthlyCap] = useState(
    String(typeof usageCfg.monthly_budget_micros === 'number' ? usageCfg.monthly_budget_micros / 1_000_000 : 100),
  );
  const [phase, setPhase] = useState<string | null>(null);
  const [probe, setProbe] = useState<TestConnectionResponse | null>(null);

  const handleSave = async () => {
    setPhase('Validating → Applying model & budget changes → Reloading model.Registry');
    try {
      const defPayload =
        provider === 'ollama'
          ? {
              protocol: 'openai_chat_compat',
              model: modelId.trim(),
              base_url: baseUrl.trim() || 'http://127.0.0.1:11434/v1',
              capabilities: {
                egress_zone: 'local',
                context_tokens: 131072,
                tokenizer: 'heuristic',
              },
            }
          : {
              provider,
              model: modelId.trim(),
              ...(baseUrl.trim() ? { base_url: baseUrl.trim() } : {}),
              ...(apiKeyRef.trim() ? { api_key_ref: apiKeyRef.trim() } : {}),
            };
      const key = defName.trim() || 'primary';
      const nextDefinitions: Record<string, unknown> = { [key]: defPayload };
      if (!definitions.auxiliary && key !== 'auxiliary') {
        nextDefinitions.auxiliary = defPayload;
      }
      await onApplyPatch(
        {
          models: {
            definitions: nextDefinitions,
          },
          model_routes: {
            default: { candidates: [key] },
            auxiliary: { candidates: [definitions.auxiliary ? 'auxiliary' : key] },
          },
          usage: {
            daily_budget_micros: Math.max(0, Math.round((Number(dailyCap) || 0) * 1_000_000)),
            monthly_budget_micros: Math.max(0, Math.round((Number(monthlyCap) || 0) * 1_000_000)),
          },
        },
        'update models and usage caps',
      );
    } finally {
      setPhase(null);
    }
  };

  const handleProbe = async () => {
    setProbe(null);
    setPhase('Probing provider endpoint');
    try {
      const res = await onTestConnection({
        kind: 'model',
        provider,
        baseUrl: baseUrl.trim() || undefined,
        credentialRef: apiKeyRef.trim() || undefined,
      });
      setProbe(res);
    } finally {
      setPhase(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 20 }}>
      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Models &amp; Budget</h1>
            <p className="card-subtitle">
              Hot-reloaded atomically into <code className="mono">model.Registry</code> and{' '}
              <code className="mono">usage.Ledger</code> with zero dropped turns.
            </p>
          </div>
          <span className="badge badge-global">Global Scope · Tier 1 Hot Reload</span>
        </div>

        {phase && <PhaseProgress label={phase} />}

        <div className="grid-2">
          <div className="field">
            <label className="field-label" htmlFor="model-def-name">
              Definition Key
            </label>
            <input
              id="model-def-name"
              className="input mono"
              value={defName}
              onChange={(e) => setDefName(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="model-provider">
              Provider
            </label>
            <select id="model-provider" className="select" value={provider} onChange={(e) => setProvider(e.target.value)}>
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
              value={modelId}
              onChange={(e) => setModelId(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="model-secret-ref">
              API Key Reference (<code className="mono">vault://</code>)
            </label>
            <select
              id="model-secret-ref"
              className="select mono"
              value={apiKeyRef}
              onChange={(e) => setApiKeyRef(e.target.value)}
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
            value={baseUrl}
            onChange={(e) => setBaseUrl(e.target.value)}
            placeholder="https://api.anthropic.com"
          />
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

        {probe && (
          <div className={`banner ${probe.ok ? 'banner-success' : 'banner-danger'}`}>
            <span className="row-actions">
              <CheckCircleIcon size={18} />
              <span>
                {probe.ok ? 'Provider reachable' : 'Probe failed'} · HTTP {probe.status || 0} ·{' '}
                <code className="mono">{probe.latency_ms}ms</code>
              </span>
            </span>
          </div>
        )}

        <div className="row-actions" style={{ justifyContent: 'space-between' }}>
          <button type="button" className="btn" onClick={handleProbe} disabled={phase !== null}>
            Test Connection
          </button>
          <button type="button" className="btn btn-primary" onClick={handleSave} disabled={phase !== null}>
            Save Models &amp; Budget
          </button>
        </div>
      </div>
    </div>
  );
}
