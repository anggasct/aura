import { useEffect, useMemo, useState } from 'react';
import type { ConfigDocumentResponse } from '../../api/types';
import { FingerprintIcon } from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';

export interface AvatarProfileRecord {
  agent_id: string;
  preset_id?: string;
  display_scope?: string;
  render_quality?: string;
  accent_token?: string;
}

interface AvatarFields {
  preset_id: string;
  display_scope: string;
  render_quality: string;
  accent_token: string;
}

const DEFAULT_AVATAR_FIELDS: AvatarFields = {
  preset_id: 'obsidian_orb',
  display_scope: 'talk_and_home',
  render_quality: 'auto',
  accent_token: 'electric_cyan',
};

const KNOWN_AVATAR_PRESETS = new Set([
  'obsidian_orb',
  'cyan_prism',
  'tactical_halo',
  'geometric_glyph',
  'minimal_waveform',
  'none',
]);

function resolveAvatarFields(agentId: string, profiles: AvatarProfileRecord[]): AvatarFields {
  const match = profiles.find((p) => p.agent_id === agentId);
  return {
    preset_id: match?.preset_id || DEFAULT_AVATAR_FIELDS.preset_id,
    display_scope: match?.display_scope || DEFAULT_AVATAR_FIELDS.display_scope,
    render_quality: match?.render_quality || DEFAULT_AVATAR_FIELDS.render_quality,
    accent_token: match?.accent_token || DEFAULT_AVATAR_FIELDS.accent_token,
  };
}

interface PersonasScreenProps {
  doc: ConfigDocumentResponse;
  avatarProfiles?: AvatarProfileRecord[];
  onApplyPatch: (
    patch: Record<string, unknown>,
    reason: string,
    onCommitted?: () => Promise<void>,
  ) => Promise<boolean | void>;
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
  instructions?: string;
  model_route?: string;
  audience?: string;
  tools?: string[];
  limits?: { budget_tokens?: number };
}

function initialInlineSoul(persona: PersonaRecord): string {
  if (typeof persona.soul_file === 'string' && persona.soul_file.trim() !== '') {
    return '';
  }
  return persona.soul || '';
}

export function PersonasScreen({
  doc,
  avatarProfiles = [],
  onApplyPatch,
  onSaveAvatar,
}: PersonasScreenProps) {
  const agentsCfg = (doc.config.agents as Record<string, unknown> | undefined) || {};
  const defs = ((agentsCfg.definitions as PersonaRecord[] | undefined) || []).length
    ? (agentsCfg.definitions as PersonaRecord[])
    : [{ id: 'aura', name: 'Aura', soul: '', model_route: 'default', audience: 'owner', limits: { budget_tokens: 16000 } }];

  const [selectedId, setSelectedId] = useState(defs[0].id);
  const active = defs.find((d) => d.id === selectedId) || defs[0];

  const baselineAvatar = useMemo(
    () => resolveAvatarFields(active.id, avatarProfiles),
    [active.id, avatarProfiles],
  );

  const [name, setName] = useState(active.name || active.id);
  const [soul, setSoul] = useState(() => initialInlineSoul(active));
  const [modelRoute, setModelRoute] = useState(active.model_route || 'default');
  const [budgetTokens, setBudgetTokens] = useState(String(active.limits?.budget_tokens ?? 16000));
  const [audience, setAudience] = useState(active.audience || 'owner');
  const [toolsCSV, setToolsCSV] = useState((active.tools || []).join(', '));
  const [avatarPreset, setAvatarPreset] = useState(baselineAvatar.preset_id);
  const [avatarScope, setAvatarScope] = useState(baselineAvatar.display_scope);
  const [avatarQuality, setAvatarQuality] = useState(baselineAvatar.render_quality);
  const [avatarAccent, setAvatarAccent] = useState(baselineAvatar.accent_token);
  const [avatarDirty, setAvatarDirty] = useState(false);
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!avatarDirty) {
      setAvatarPreset(baselineAvatar.preset_id);
      setAvatarScope(baselineAvatar.display_scope);
      setAvatarQuality(baselineAvatar.render_quality);
      setAvatarAccent(baselineAvatar.accent_token);
    }
  }, [baselineAvatar, avatarDirty]);

  const selectPersona = (p: PersonaRecord) => {
    setError(null);
    setSelectedId(p.id);
    setName(p.name || p.id);
    setSoul(initialInlineSoul(p));
    setModelRoute(p.model_route || 'default');
    setBudgetTokens(String(p.limits?.budget_tokens ?? 16000));
    setAudience(p.audience || 'owner');
    setToolsCSV((p.tools || []).join(', '));
    const nextAvatar = resolveAvatarFields(p.id, avatarProfiles);
    setAvatarPreset(nextAvatar.preset_id);
    setAvatarScope(nextAvatar.display_scope);
    setAvatarQuality(nextAvatar.render_quality);
    setAvatarAccent(nextAvatar.accent_token);
    setAvatarDirty(false);
  };

  const handleSave = async () => {
    setError(null);
    setPhase('Validating inline soul → Applying persona update → Reloading agent.Registry');
    try {
      const parsedTools = toolsCSV
        .split(',')
        .map((t) => t.trim())
        .filter(Boolean);
      const nextName = name.trim() || active.id;
      const nextRoute = modelRoute.trim() || 'default';
      const nextBudget = Number(budgetTokens) || 16000;

      const avatarChanged =
        avatarPreset !== baselineAvatar.preset_id ||
        avatarScope !== baselineAvatar.display_scope ||
        avatarQuality !== baselineAvatar.render_quality ||
        avatarAccent !== baselineAvatar.accent_token;

      const prevTools = active.tools || [];
      const toolsChanged =
        parsedTools.length !== prevTools.length || parsedTools.some((t, idx) => t !== prevTools[idx]);
      const configChanged =
        nextName !== (active.name || active.id) ||
        soul !== initialInlineSoul(active) ||
        nextRoute !== (active.model_route || 'default') ||
        audience !== (active.audience || 'owner') ||
        nextBudget !== (active.limits?.budget_tokens ?? 16000) ||
        toolsChanged;

      const avatarPayload = {
        preset_id: avatarPreset,
        display_scope: avatarScope,
        render_quality: avatarQuality,
        accent_token: avatarAccent,
      };

      if (!configChanged && avatarChanged && onSaveAvatar) {
        await onSaveAvatar(active.id, avatarPayload);
        setAvatarDirty(false);
        return;
      }

      const trimmedSoul = soul.trim();
      const nextDefs = defs.map((d) => {
        if (d.id === active.id) {
          if (trimmedSoul) {
            return {
              ...d,
              name: nextName,
              soul: trimmedSoul,
              soul_file: '',
              instructions: '',
              model_route: nextRoute,
              audience,
              tools: parsedTools,
              limits: { ...(d.limits || {}), budget_tokens: nextBudget },
            };
          }
          return {
            ...d,
            name: nextName,
            soul: '',
            ...(d.soul_file !== undefined ? { soul_file: d.soul_file } : {}),
            ...(d.instructions !== undefined ? { instructions: d.instructions } : {}),
            model_route: nextRoute,
            audience,
            tools: parsedTools,
            limits: { ...(d.limits || {}), budget_tokens: nextBudget },
          };
        }
        if (typeof d.soul_file === 'string' && d.soul_file.trim() !== '') {
          const { soul: _droppedSoul, ...rest } = d;
          return rest;
        }
        return d;
      });

      let avatarAttempted = false;
      const persistAvatarAfterCommit = async () => {
        if (!avatarChanged || !onSaveAvatar || avatarAttempted) return;
        avatarAttempted = true;
        await onSaveAvatar(active.id, avatarPayload);
        setAvatarDirty(false);
      };

      const committed = await onApplyPatch(
        { agents: { definitions: nextDefs } },
        `update persona ${active.id}`,
        avatarChanged && onSaveAvatar ? persistAvatarAfterCommit : undefined,
      );
      if (committed !== false && avatarChanged && onSaveAvatar && !avatarAttempted) {
        await persistAvatarAfterCommit();
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to save persona');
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
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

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
              onChange={(e) => {
                setAvatarPreset(e.target.value);
                setAvatarDirty(true);
              }}
            >
              <option value="obsidian_orb">Obsidian Orb</option>
              <option value="cyan_prism">Cyan Prism</option>
              <option value="tactical_halo">Tactical Halo</option>
              <option value="geometric_glyph">Geometric Glyph</option>
              <option value="minimal_waveform">Minimal Waveform</option>
              <option value="none">Off</option>
              {!KNOWN_AVATAR_PRESETS.has(avatarPreset) && (
                <option value={avatarPreset}>{avatarPreset}</option>
              )}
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
              onChange={(e) => {
                setAvatarScope(e.target.value);
                setAvatarDirty(true);
              }}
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
              onChange={(e) => {
                setAvatarQuality(e.target.value);
                setAvatarDirty(true);
              }}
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
              onChange={(e) => {
                setAvatarAccent(e.target.value);
                setAvatarDirty(true);
              }}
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
