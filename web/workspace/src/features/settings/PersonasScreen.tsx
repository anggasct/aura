import { useState } from 'react';
import type { ConfigDocumentResponse } from '../../api/types';
import { FingerprintIcon } from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';

interface PersonasScreenProps {
  doc: ConfigDocumentResponse;
  onApplyPatch: (patch: Record<string, unknown>, reason: string) => Promise<void>;
  onSaveAvatar?: (
    agentId: string,
    payload: { preset_id: string; display_scope: string; render_quality: string; accent_token: string },
  ) => Promise<void>;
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

export function PersonasScreen({ doc, onApplyPatch, onSaveAvatar }: PersonasScreenProps) {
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
  const [avatarPreset, setAvatarPreset] = useState('obsidian_orb');
  const [avatarScope, setAvatarScope] = useState('talk_and_home');
  const [avatarQuality, setAvatarQuality] = useState('auto');
  const [avatarAccent, setAvatarAccent] = useState('electric_cyan');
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
              soul,
              soul_file: undefined,
              model_route: modelRoute.trim() || 'default',
              audience,
              tools: parsedTools,
              limits: { ...(d.limits || {}), budget_tokens: Number(budgetTokens) || 16000 },
            }
          : d,
      );
      await onApplyPatch({ agents: { definitions: nextDefs } }, `update persona ${active.id}`);
      if (onSaveAvatar) {
        await onSaveAvatar(active.id, {
          preset_id: avatarPreset,
          display_scope: avatarScope,
          render_quality: avatarQuality,
          accent_token: avatarAccent,
        }).catch(() => undefined);
      }
    } finally {
      setPhase(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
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
                className={`btn btn-sm ${d.id === active.id ? 'btn-primary' : ''}`}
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
                <FingerprintIcon size={12} /> Passkey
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
              <FingerprintIcon size={12} /> Passkey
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

        <div className="grid-2">
          <div className="field">
            <label className="field-label" htmlFor="persona-avatar-preset">
              Avatar Presence Preset
            </label>
            <select
              id="persona-avatar-preset"
              className="select"
              value={avatarPreset}
              onChange={(e) => setAvatarPreset(e.target.value)}
            >
              <option value="obsidian_orb">Obsidian Orb</option>
              <option value="cyan_prism">Cyan Prism</option>
              <option value="tactical_halo">Tactical Halo</option>
              <option value="geometric_glyph">Geometric Glyph</option>
              <option value="minimal_waveform">Minimal Waveform</option>
              <option value="none">Off</option>
            </select>
          </div>
          <div className="field">
            <label className="field-label" htmlFor="persona-avatar-scope">
              Avatar Surface Scope
            </label>
            <select
              id="persona-avatar-scope"
              className="select"
              value={avatarScope}
              onChange={(e) => setAvatarScope(e.target.value)}
            >
              <option value="talk_and_home">Talk &amp; Home</option>
              <option value="talk_only">Talk Only</option>
              <option value="off">Off</option>
            </select>
          </div>
          <div className="field">
            <label className="field-label" htmlFor="persona-avatar-quality">
              Avatar Render Quality
            </label>
            <select
              id="persona-avatar-quality"
              className="select"
              value={avatarQuality}
              onChange={(e) => setAvatarQuality(e.target.value)}
            >
              <option value="auto">Auto</option>
              <option value="standard">Standard</option>
              <option value="minimal">Minimal</option>
            </select>
          </div>
          <div className="field">
            <label className="field-label" htmlFor="persona-avatar-accent">
              Avatar Accent Token
            </label>
            <select
              id="persona-avatar-accent"
              className="select"
              value={avatarAccent}
              onChange={(e) => setAvatarAccent(e.target.value)}
            >
              <option value="electric_cyan">Electric Cyan</option>
              <option value="obsidian_silver">Obsidian Silver</option>
              <option value="emerald_pulse">Emerald Pulse</option>
              <option value="amber_signal">Amber Signal</option>
              <option value="violet_prism">Violet Prism</option>
            </select>
          </div>
        </div>

        <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
          <button type="button" className="btn btn-primary" onClick={() => void handleSave()} disabled={phase !== null}>
            Save Persona
          </button>
        </div>
      </div>
    </div>
  );
}
