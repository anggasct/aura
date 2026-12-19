import { useState } from 'react';
import type { ConfigDocumentResponse } from '../api/types';
import { FingerprintIcon } from '../components/Icons';
import { PhaseProgress } from '../components/PhaseProgress';

interface PersonasScreenProps {
  doc: ConfigDocumentResponse;
  onApplyPatch: (patch: Record<string, unknown>, reason: string) => Promise<void>;
}

interface PersonaRecord {
  id: string;
  name?: string;
  soul?: string;
  soul_file?: string;
  model_route?: string;
  audience?: string;
  tools?: string[];
  limits?: { budget_tokens?: number };
}

export function PersonasScreen({ doc, onApplyPatch }: PersonasScreenProps) {
  const agentsCfg = (doc.config.agents as Record<string, unknown> | undefined) || {};
  const defs = ((agentsCfg.definitions as PersonaRecord[] | undefined) || []).length
    ? (agentsCfg.definitions as PersonaRecord[])
    : [{ id: 'aura', name: 'Aura', soul: '', model_route: 'default', audience: 'owner', limits: { budget_tokens: 16000 } }];

  const [selectedId, setSelectedId] = useState(defs[0].id);
  const active = defs.find((d) => d.id === selectedId) || defs[0];

  const [name, setName] = useState(active.name || active.id);
  const [soul, setSoul] = useState(active.soul || '');
  const [modelRoute, setModelRoute] = useState(active.model_route || 'default');
  const [budgetTokens, setBudgetTokens] = useState(String(active.limits?.budget_tokens ?? 16000));
  const [audience, setAudience] = useState(active.audience || 'owner');
  const [toolsCSV, setToolsCSV] = useState((active.tools || []).join(', '));
  const [phase, setPhase] = useState<string | null>(null);

  const selectPersona = (p: PersonaRecord) => {
    setSelectedId(p.id);
    setName(p.name || p.id);
    setSoul(p.soul || '');
    setModelRoute(p.model_route || 'default');
    setBudgetTokens(String(p.limits?.budget_tokens ?? 16000));
    setAudience(p.audience || 'owner');
    setToolsCSV((p.tools || []).join(', '));
  };

  const handleSave = async () => {
    setPhase('Validating inline soul → Applying persona update → Reloading agent.Registry');
    try {
      const parsedTools = toolsCSV
        .split(',')
        .map((t) => t.trim())
        .filter(Boolean);
      const nextDefs = defs.map((d) =>
        d.id === active.id
          ? {
              ...d,
              name: name.trim() || d.id,
              soul: soul,
              soul_file: undefined,
              model_route: modelRoute.trim() || 'default',
              audience,
              tools: parsedTools,
              limits: { ...(d.limits || {}), budget_tokens: Number(budgetTokens) || 16000 },
            }
          : d,
      );
      await onApplyPatch({ agents: { definitions: nextDefs } }, `update persona ${active.id}`);
    } finally {
      setPhase(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 20 }}>
      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Personas &amp; Staff</h1>
            <p className="card-subtitle">
              Edit inline DB-stored persona souls, default <code className="mono">limits.budget_tokens</code>, and
              capability boundaries.
            </p>
          </div>
          <div className="row-actions">
            {defs.map((d) => (
              <button
                key={d.id}
                type="button"
                className={`btn ${d.id === active.id ? 'btn-primary' : ''}`}
                onClick={() => selectPersona(d)}
              >
                {d.name || d.id}
              </button>
            ))}
          </div>
        </div>

        {phase && <PhaseProgress label={phase} />}

        <div className="grid-2">
          <div className="field">
            <label className="field-label" htmlFor="persona-name">
              Display Name
            </label>
            <input id="persona-name" className="input" value={name} onChange={(e) => setName(e.target.value)} />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="persona-budget">
              Default Budget Tokens (<code className="mono">limits.budget_tokens</code>)
            </label>
            <input
              id="persona-budget"
              type="number"
              className="input mono"
              value={budgetTokens}
              onChange={(e) => setBudgetTokens(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="persona-route">
              Model Route
            </label>
            <input
              id="persona-route"
              className="input mono"
              value={modelRoute}
              onChange={(e) => setModelRoute(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="persona-audience">
              <span>Audience</span>
              <span className="badge badge-warn">
                <FingerprintIcon size={12} /> Sensitive · Passkey
              </span>
            </label>
            <select
              id="persona-audience"
              className="select"
              value={audience}
              onChange={(e) => setAudience(e.target.value)}
            >
              <option value="owner">Owner Only</option>
              <option value="trusted">Trusted Principals</option>
              <option value="public">Public</option>
            </select>
          </div>
        </div>

        <div className="field">
          <label className="field-label" htmlFor="persona-soul">
            Inline Persona Soul (screened against vault secrets)
          </label>
          <textarea
            id="persona-soul"
            className="textarea"
            value={soul}
            onChange={(e) => setSoul(e.target.value)}
            placeholder="Define persona voice, priorities, and operating style..."
          />
        </div>

        <div className="field">
          <label className="field-label" htmlFor="persona-tools">
            <span>Allowed Tools (comma-separated)</span>
            <span className="badge badge-warn">
              <FingerprintIcon size={12} /> Sensitive · Passkey
            </span>
          </label>
          <input
            id="persona-tools"
            className="input mono"
            value={toolsCSV}
            onChange={(e) => setToolsCSV(e.target.value)}
            placeholder="web_search, read_file"
          />
        </div>

        <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
          <button type="button" className="btn btn-primary" onClick={handleSave} disabled={phase !== null}>
            Save Persona
          </button>
        </div>
      </div>
    </div>
  );
}
