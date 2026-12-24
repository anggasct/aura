import { useCallback, useEffect, useMemo, useState } from 'react';
import type { ConfigDocumentResponse, PersonaCapabilitiesCatalog, PersonaSummary } from '../../api/types';
import { FingerprintIcon, PlusIcon, RefreshIcon, TrashIcon } from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';
import { PersonaCapabilitiesPicker } from './PersonaCapabilitiesPicker';
import {
  PERSONA_STARTER_TEMPLATES,
  mergeRuntimeAndConfigPersonas,
  resolvePresetTools,
  slugifyPersonaId,
  stripHydratedSoulFromSiblings,
  type MergedPersonaRecord,
  type PersonaConfigRecord,
  type PersonaStarterTemplate,
} from './personaUtils';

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

const VALID_PERSONA_ID_RE = /^[a-z][a-z0-9_-]{0,63}$/;

function resolveAvatarFields(agentId: string, profiles: AvatarProfileRecord[]): AvatarFields {
  const match = profiles.find((p) => p.agent_id === agentId);
  return {
    preset_id: match?.preset_id || DEFAULT_AVATAR_FIELDS.preset_id,
    display_scope: match?.display_scope || DEFAULT_AVATAR_FIELDS.display_scope,
    render_quality: match?.render_quality || DEFAULT_AVATAR_FIELDS.render_quality,
    accent_token: match?.accent_token || DEFAULT_AVATAR_FIELDS.accent_token,
  };
}

function initialInlineSoul(persona: PersonaConfigRecord): string {
  if (typeof persona.soul_file === 'string' && persona.soul_file.trim() !== '') {
    return '';
  }
  return persona.soul || '';
}

interface PersonasScreenProps {
  doc: ConfigDocumentResponse;
  personas?: PersonaSummary[];
  avatarProfiles?: AvatarProfileRecord[];
  loadCapabilitiesCatalog?: () => Promise<PersonaCapabilitiesCatalog>;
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

function sameStringList(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((item, idx) => item === b[idx]);
}

function stripOperationTools(list: readonly string[]): string[] {
  return list.filter((name) => !name.startsWith('aura_'));
}

function syncTrustedToolsAndPrincipalCeiling(
  baseTools: readonly string[],
  toolsInherited: boolean,
  rawPrincipalTools: readonly string[],
  plugins: readonly string[],
): { tools: string[]; principalTools: string[]; forceWriteTools: boolean } {
  const pluginEntries = plugins.map((id) => `plugin_${id}`);
  const cleanPrincipal = stripOperationTools(rawPrincipalTools).filter((t) => !t.startsWith('plugin_'));
  const nextPrincipal = Array.from(new Set([...cleanPrincipal, ...pluginEntries]));
  const nonPluginPrincipal = nextPrincipal.filter((t) => !t.startsWith('plugin_'));
  const hasMcpInPrincipal = nonPluginPrincipal.some((t) => t.startsWith('mcp_'));
  const cleanBase = stripOperationTools(baseTools);
  const hadOpTool = baseTools.length !== cleanBase.length;
  if (toolsInherited && !hasMcpInPrincipal && !hadOpTool) {
    return { tools: [], principalTools: nextPrincipal, forceWriteTools: false };
  }
  const mergedTools = Array.from(new Set([...cleanBase, ...nonPluginPrincipal]));
  return { tools: mergedTools, principalTools: nextPrincipal, forceWriteTools: true };
}

export function PersonasScreen({
  doc,
  personas = [],
  avatarProfiles = [],
  loadCapabilitiesCatalog,
  onApplyPatch,
  onSaveAvatar,
}: PersonasScreenProps) {
  const agentsCfg = (doc.config.agents as Record<string, unknown> | undefined) || {};
  const configDefs = useMemo(
    () => (agentsCfg.definitions as PersonaConfigRecord[] | undefined) || [],
    [agentsCfg.definitions],
  );
  const defs = useMemo(
    () => mergeRuntimeAndConfigPersonas(personas, configDefs),
    [personas, configDefs],
  );

  const [selectedId, setSelectedId] = useState(defs[0].id);
  const active = defs.find((d) => d.id === selectedId) || defs[0];

  const baselineAvatar = useMemo(
    () => resolveAvatarFields(active.id, avatarProfiles),
    [active.id, avatarProfiles],
  );

  const [catalog, setCatalog] = useState<PersonaCapabilitiesCatalog | null>(null);
  const [catalogLoading, setCatalogLoading] = useState(false);
  const [catalogError, setCatalogError] = useState<string | null>(null);

  const refreshCatalog = useCallback(async () => {
    if (!loadCapabilitiesCatalog) return;
    setCatalogLoading(true);
    setCatalogError(null);
    try {
      const next = await loadCapabilitiesCatalog();
      setCatalog(next);
    } catch (err) {
      setCatalogError(err instanceof Error ? err.message : 'Failed to load available capabilities.');
    } finally {
      setCatalogLoading(false);
    }
  }, [loadCapabilitiesCatalog]);

  useEffect(() => {
    void refreshCatalog();
  }, [refreshCatalog]);

  const knownCatalogToolNames = useMemo(
    () => new Set((catalog?.tools || []).map((t) => t.name)),
    [catalog],
  );

  const [name, setName] = useState(active.name || active.id);
  const [description, setDescription] = useState(active.description || '');
  const [soul, setSoul] = useState(() => initialInlineSoul(active));
  const [modelRoute, setModelRoute] = useState(active.model_route || '');
  const [budgetTokens, setBudgetTokens] = useState(String(active.limits?.budget_tokens ?? 16000));
  const [audience, setAudience] = useState(active.audience || 'owner');
  const [toolsInherited, setToolsInherited] = useState(active.tools_inherited);
  const [selectedTools, setSelectedTools] = useState<string[]>(active.tools || []);
  const [principalTools, setPrincipalTools] = useState<string[]>(active.principal_tools || []);
  const [publicTools, setPublicTools] = useState<string[]>(active.public_tools || []);
  const [selectedPlugins, setSelectedPlugins] = useState<string[]>(active.plugins || []);
  const [selectedKnowledge, setSelectedKnowledge] = useState<string[]>(active.knowledge || []);
  const [enabled, setEnabled] = useState(active.enabled);
  const [showInChat, setShowInChat] = useState(active.show_in_chat);
  const [avatarPreset, setAvatarPreset] = useState(baselineAvatar.preset_id);
  const [avatarScope, setAvatarScope] = useState(baselineAvatar.display_scope);
  const [avatarQuality, setAvatarQuality] = useState(baselineAvatar.render_quality);
  const [avatarAccent, setAvatarAccent] = useState(baselineAvatar.accent_token);
  const [avatarDirty, setAvatarDirty] = useState(false);
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);

  const [creating, setCreating] = useState(false);
  const [newId, setNewId] = useState('');
  const [newName, setNewName] = useState('');
  const [newDescription, setNewDescription] = useState('');
  const [newSoul, setNewSoul] = useState('');
  const [newShowInChat, setNewShowInChat] = useState(true);
  const [newBudgetTokens, setNewBudgetTokens] = useState('16000');
  const [newToolsInherited, setNewToolsInherited] = useState(true);
  const [newTools, setNewTools] = useState<string[]>([]);
  const [newPlugins, setNewPlugins] = useState<string[]>([]);
  const [newKnowledge, setNewKnowledge] = useState<string[]>([]);

  const activeToolsKey = (active.tools || []).join(', ');
  const activePrincipalToolsKey = (active.principal_tools || []).join(', ');
  const activePublicToolsKey = (active.public_tools || []).join(', ');
  const activePluginsKey = (active.plugins || []).join(', ');
  const activeKnowledgeKey = (active.knowledge || []).join(', ');
  const activeBudget = active.limits?.budget_tokens ?? 16000;
  const activeInitialSoul = initialInlineSoul(active);

  useEffect(() => {
    setName(active.name || active.id);
    setDescription(active.description || '');
    setSoul(activeInitialSoul);
    setModelRoute(active.model_route || '');
    setBudgetTokens(String(activeBudget));
    setAudience(active.audience || 'owner');
    setToolsInherited(active.tools_inherited);
    setSelectedTools(active.tools || []);
    setPrincipalTools(active.principal_tools || []);
    setPublicTools(active.public_tools || []);
    setSelectedPlugins(active.plugins || []);
    setSelectedKnowledge(active.knowledge || []);
    setEnabled(active.is_default ? true : active.enabled);
    setShowInChat(active.is_default ? true : active.show_in_chat);
  }, [
    active.id,
    active.name,
    active.description,
    activeInitialSoul,
    active.model_route,
    activeBudget,
    active.audience,
    active.tools_inherited,
    activeToolsKey,
    activePrincipalToolsKey,
    activePublicToolsKey,
    activePluginsKey,
    activeKnowledgeKey,
    active.is_default,
    active.enabled,
    active.show_in_chat,
  ]);

  useEffect(() => {
    if (!avatarDirty) {
      setAvatarPreset(baselineAvatar.preset_id);
      setAvatarScope(baselineAvatar.display_scope);
      setAvatarQuality(baselineAvatar.render_quality);
      setAvatarAccent(baselineAvatar.accent_token);
    }
  }, [baselineAvatar, avatarDirty]);

  const selectPersona = (p: MergedPersonaRecord) => {
    setError(null);
    setCreating(false);
    setConfirmDeleteId(null);
    setSelectedId(p.id);
    setName(p.name || p.id);
    setDescription(p.description || '');
    setSoul(initialInlineSoul(p));
    setModelRoute(p.model_route || '');
    setBudgetTokens(String(p.limits?.budget_tokens ?? 16000));
    setAudience(p.audience || 'owner');
    setToolsInherited(p.tools_inherited);
    setSelectedTools(p.tools || []);
    setPrincipalTools(p.principal_tools || []);
    setPublicTools(p.public_tools || []);
    setSelectedPlugins(p.plugins || []);
    setSelectedKnowledge(p.knowledge || []);
    setEnabled(p.is_default ? true : p.enabled);
    setShowInChat(p.is_default ? true : p.show_in_chat);
    const nextAvatar = resolveAvatarFields(p.id, avatarProfiles);
    setAvatarPreset(nextAvatar.preset_id);
    setAvatarScope(nextAvatar.display_scope);
    setAvatarQuality(nextAvatar.render_quality);
    setAvatarAccent(nextAvatar.accent_token);
    setAvatarDirty(false);
  };

  const applyStarterTemplate = (tpl: PersonaStarterTemplate) => {
    setError(null);
    const existingIds = new Set(defs.map((d) => d.id));
    let candidateId = tpl.suggestedId;
    if (candidateId && existingIds.has(candidateId)) {
      let suffix = 2;
      while (existingIds.has(`${candidateId}-${suffix}`)) {
        suffix += 1;
      }
      candidateId = `${candidateId}-${suffix}`;
    }
    setNewId(candidateId);
    setNewName(tpl.name);
    setNewDescription(tpl.description);
    setNewSoul(tpl.soul);
    setNewShowInChat(tpl.showInChat);
    setNewBudgetTokens(String(tpl.budgetTokens));
    if (tpl.defaultToolPreset === 'all') {
      setNewToolsInherited(true);
      setNewTools([]);
    } else {
      setNewToolsInherited(false);
      setNewTools(resolvePresetTools(tpl.defaultToolPreset, knownCatalogToolNames));
    }
    setNewPlugins([]);
    setNewKnowledge([]);
  };

  const openCreateForm = () => {
    setError(null);
    setConfirmDeleteId(null);
    setCreating(true);
    applyStarterTemplate(PERSONA_STARTER_TEMPLATES[0]);
  };

  const handleCreatePersona = async () => {
    setError(null);
    const rawCandidate = newId.trim() ? newId.trim().toLowerCase() : slugifyPersonaId(newName);
    if (!rawCandidate || !VALID_PERSONA_ID_RE.test(rawCandidate)) {
      setError('Persona ID must start with a lowercase letter and use only lowercase letters, digits, hyphens, or underscores.');
      return;
    }
    const cleanId = rawCandidate;
    if (defs.some((d) => d.id === cleanId)) {
      setError(`Persona "${cleanId}" already exists. Choose a different ID.`);
      return;
    }
    const cleanName = newName.trim() || cleanId;
    const cleanDesc = newDescription.trim();
    const cleanSoul = newSoul.trim();
    if (!cleanDesc || !cleanSoul) {
      setError('Please enter both a short description and instructions for your new persona.');
      return;
    }
    const parsedBudget = Number(newBudgetTokens) || 16000;

    setPhase('Validating new persona → Saving configuration → Updating active personas');
    try {
      const baseDefs = stripHydratedSoulFromSiblings(configDefs);
      const created: PersonaConfigRecord = {
        id: cleanId,
        name: cleanName,
        description: cleanDesc,
        soul: cleanSoul,
        audience: 'owner',
        enabled: true,
        show_in_chat: newShowInChat,
        limits: { budget_tokens: parsedBudget },
        ...(!newToolsInherited && newTools.length > 0 ? { tools: newTools } : {}),
        ...(newPlugins.length > 0 ? { plugins: newPlugins } : {}),
        ...(newKnowledge.length > 0 ? { knowledge: newKnowledge } : {}),
      };
      const committed = await onApplyPatch(
        { agents: { definitions: [...baseDefs, created] } },
        `create persona ${cleanId}`,
      );
      if (committed !== false) {
        setCreating(false);
        setSelectedId(cleanId);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to create persona');
    } finally {
      setPhase(null);
    }
  };

  const handleSave = async () => {
    setError(null);
    setPhase('Validating persona → Saving changes → Updating active personas');
    try {
      const isBuiltinSpecialist = active.is_builtin && !active.is_default;
      const parsedPlugins = audience === 'public' ? [] : selectedPlugins;
      let parsedTools = toolsInherited && !isBuiltinSpecialist ? [] : [...selectedTools];
      let nextPrincipalTools = [...principalTools];
      let nextPublicTools = [...publicTools];
      let forceWriteTools = false;
      if (audience === 'trusted') {
        const synced = syncTrustedToolsAndPrincipalCeiling(
          selectedTools,
          toolsInherited && !isBuiltinSpecialist,
          principalTools,
          parsedPlugins,
        );
        parsedTools = synced.tools;
        nextPrincipalTools = synced.principalTools;
        forceWriteTools = synced.forceWriteTools;
      } else if (audience === 'public') {
        nextPublicTools = stripOperationTools(publicTools).filter(
          (t) => !t.startsWith('mcp_') && !t.startsWith('plugin_'),
        );
        const cleanBase = stripOperationTools(selectedTools);
        const hadOpTool = selectedTools.length !== cleanBase.length;
        if (!toolsInherited || isBuiltinSpecialist || hadOpTool) {
          parsedTools = Array.from(new Set([...cleanBase, ...nextPublicTools]));
          forceWriteTools = true;
        } else {
          parsedTools = [];
        }
      }
      const nextName = name.trim() || active.id;
      const nextDescription = description.trim();
      const nextRoute = modelRoute.trim();
      const nextBudget = Number(budgetTokens) || 16000;
      const nextEnabled = active.is_default ? true : enabled;
      const nextShowInChat = active.is_default ? true : showInChat;

      const avatarChanged =
        avatarPreset !== baselineAvatar.preset_id ||
        avatarScope !== baselineAvatar.display_scope ||
        avatarQuality !== baselineAvatar.render_quality ||
        avatarAccent !== baselineAvatar.accent_token;

      const prevTools = active.tools || [];
      const toolsChanged =
        forceWriteTools ||
        toolsInherited !== active.tools_inherited ||
        ((!toolsInherited || isBuiltinSpecialist) && !sameStringList(parsedTools, prevTools));
      const principalToolsChanged = !sameStringList(nextPrincipalTools, active.principal_tools || []);
      const publicToolsChanged = !sameStringList(nextPublicTools, active.public_tools || []);
      const pluginsChanged = !sameStringList(parsedPlugins, active.plugins || []);
      const knowledgeChanged = !sameStringList(selectedKnowledge, active.knowledge || []);
      const configChanged =
        nextName !== (active.name || active.id) ||
        nextDescription !== (active.description || '') ||
        soul !== initialInlineSoul(active) ||
        nextRoute !== (active.model_route || '') ||
        audience !== (active.audience || 'owner') ||
        nextBudget !== (active.limits?.budget_tokens ?? 16000) ||
        nextEnabled !== active.enabled ||
        nextShowInChat !== active.show_in_chat ||
        toolsChanged ||
        principalToolsChanged ||
        publicToolsChanged ||
        pluginsChanged ||
        knowledgeChanged;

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
      const defaultShowInChat = active.is_default || !active.is_builtin;
      const buildExistingRecord = (base: PersonaConfigRecord): PersonaConfigRecord => {
        const record: PersonaConfigRecord = trimmedSoul
          ? {
              ...base,
              id: active.id,
              name: nextName,
              ...(nextDescription ? { description: nextDescription } : base.description !== undefined ? { description: '' } : {}),
              soul: trimmedSoul,
              soul_file: '',
              instructions: '',
              ...(nextRoute || base.model_route !== undefined ? { model_route: nextRoute } : {}),
              audience,
              tools: parsedTools,
              plugins: parsedPlugins,
              knowledge: selectedKnowledge,
              ...(audience === 'trusted' || (base.principal_tools && base.principal_tools.length > 0)
                ? { principal_tools: nextPrincipalTools }
                : {}),
              ...(audience === 'public' || (base.public_tools && base.public_tools.length > 0)
                ? { public_tools: nextPublicTools }
                : {}),
              limits: { ...(base.limits || {}), budget_tokens: nextBudget },
            }
          : {
              ...base,
              id: active.id,
              name: nextName,
              ...(nextDescription ? { description: nextDescription } : base.description !== undefined ? { description: '' } : {}),
              soul: '',
              ...(base.soul_file !== undefined ? { soul_file: base.soul_file } : {}),
              ...(base.instructions !== undefined ? { instructions: base.instructions } : {}),
              ...(nextRoute || base.model_route !== undefined ? { model_route: nextRoute } : {}),
              audience,
              tools: parsedTools,
              plugins: parsedPlugins,
              knowledge: selectedKnowledge,
              ...(audience === 'trusted' || (base.principal_tools && base.principal_tools.length > 0)
                ? { principal_tools: nextPrincipalTools }
                : {}),
              ...(audience === 'public' || (base.public_tools && base.public_tools.length > 0)
                ? { public_tools: nextPublicTools }
                : {}),
              limits: { ...(base.limits || {}), budget_tokens: nextBudget },
            };

        if (!active.is_default) {
          if (nextEnabled !== true || base.enabled !== undefined) {
            record.enabled = nextEnabled;
          }
          if (nextShowInChat !== defaultShowInChat || base.show_in_chat !== undefined) {
            record.show_in_chat = nextShowInChat;
          }
        }
        return record;
      };

      const buildMinimalBuiltinOverride = (): PersonaConfigRecord => {
        const record: PersonaConfigRecord = {
          id: active.id,
          name: nextName,
        };
        if (nextDescription !== (active.description || '')) {
          record.description = nextDescription;
        }
        if (trimmedSoul) {
          record.soul = trimmedSoul;
        }
        if (nextRoute !== (active.model_route || '')) {
          record.model_route = nextRoute;
        }
        if (audience !== (active.audience || 'owner')) {
          record.audience = audience;
        }
        if (toolsChanged) {
          record.tools = parsedTools;
        }
        if (principalToolsChanged) {
          record.principal_tools = nextPrincipalTools;
        }
        if (publicToolsChanged) {
          record.public_tools = nextPublicTools;
        }
        if (pluginsChanged) {
          record.plugins = parsedPlugins;
        }
        if (knowledgeChanged) {
          record.knowledge = selectedKnowledge;
        }
        if (nextBudget !== (active.limits?.budget_tokens ?? 16000)) {
          record.limits = { budget_tokens: nextBudget };
        }
        if (!active.is_default) {
          if (nextEnabled !== true) {
            record.enabled = nextEnabled;
          }
          if (nextShowInChat !== defaultShowInChat) {
            record.show_in_chat = nextShowInChat;
          }
        }
        return record;
      };

      const existingIdx = configDefs.findIndex((d) => d.id === active.id);
      const nextDefs: PersonaConfigRecord[] =
        existingIdx >= 0
          ? configDefs.map((d) => {
              if (d.id === active.id) {
                return buildExistingRecord(d);
              }
              if (typeof d.soul_file === 'string' && d.soul_file.trim() !== '') {
                const { soul: _droppedSoul, ...rest } = d;
                return rest;
              }
              return d;
            })
          : [
              ...stripHydratedSoulFromSiblings(configDefs),
              active.is_builtin
                ? buildMinimalBuiltinOverride()
                : buildExistingRecord({
                    id: active.id,
                    name: active.name,
                    description: active.description,
                    model_route: active.model_route,
                    audience: active.audience,
                    tools: active.tools,
                    limits: active.limits,
                  }),
            ];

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

  const handleResetToDefault = async () => {
    if (!active.is_builtin) return;
    setError(null);
    setPhase(`Resetting ${active.name || active.id} to built-in defaults`);
    try {
      const nextDefs = stripHydratedSoulFromSiblings(configDefs.filter((d) => d.id !== active.id));
      await onApplyPatch({ agents: { definitions: nextDefs } }, `reset persona ${active.id} to default`);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to reset persona');
    } finally {
      setPhase(null);
    }
  };

  const handleDeletePersona = async () => {
    if (active.is_builtin || active.is_default) return;
    setError(null);
    setPhase(`Deleting persona ${active.name || active.id}`);
    try {
      const nextDefs = stripHydratedSoulFromSiblings(configDefs.filter((d) => d.id !== active.id));
      const committed = await onApplyPatch({ agents: { definitions: nextDefs } }, `delete persona ${active.id}`);
      if (committed !== false) {
        setConfirmDeleteId(null);
        setSelectedId('main');
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to delete persona');
    } finally {
      setPhase(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Personas</h1>
            <p className="card-subtitle">
              Manage built-in and custom personas, choose which ones appear in Chat, customize instructions, and set
              capability boundaries.
            </p>
          </div>
          <div className="row-actions" style={{ flexWrap: 'wrap' }}>
            {defs.map((d) => (
              <button
                key={d.id}
                type="button"
                className={`btn btn-sm ${!creating && d.id === active.id ? 'btn-primary' : ''}`}
                onClick={() => selectPersona(d)}
                data-testid={`persona-tab-${d.id}`}
                style={!d.enabled ? { opacity: 0.65 } : undefined}
              >
                {d.name || d.id}
              </button>
            ))}
            <button
              type="button"
              className={`btn btn-sm ${creating ? 'btn-primary' : ''}`}
              onClick={openCreateForm}
              data-testid="new-persona-btn"
            >
              <PlusIcon size={14} />
              <span>New Persona</span>
            </button>
          </div>
        </div>

        {phase && <PhaseProgress label={phase} />}
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        {creating ? (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="new-persona-form">
            <div className="field">
              <span className="field-label">Start from a Template</span>
              <div className="row-actions" style={{ flexWrap: 'wrap' }}>
                {PERSONA_STARTER_TEMPLATES.map((tpl) => (
                  <button
                    key={tpl.id}
                    type="button"
                    className="btn btn-sm"
                    onClick={() => applyStarterTemplate(tpl)}
                    data-testid={`persona-template-${tpl.id}`}
                  >
                    {tpl.label}
                  </button>
                ))}
              </div>
            </div>

            <div className="grid-2">
              <div className="field">
                <label className="field-label" htmlFor="new-persona-name">
                  Display Name
                </label>
                <input
                  id="new-persona-name"
                  className="input"
                  value={newName}
                  placeholder="e.g. Writer & Editor"
                  onChange={(e) => {
                    const val = e.target.value;
                    setNewName(val);
                    if (!newId) {
                      setNewId(slugifyPersonaId(val));
                    }
                  }}
                />
              </div>
              <div className="field">
                <label className="field-label" htmlFor="new-persona-id">
                  Persona ID
                </label>
                <input
                  id="new-persona-id"
                  className="input mono"
                  value={newId}
                  placeholder="e.g. writer"
                  onChange={(e) => setNewId(e.target.value)}
                />
              </div>
            </div>

            <div className="grid-2">
              <div className="field">
                <label className="field-label" htmlFor="new-persona-description">
                  Short Description
                </label>
                <input
                  id="new-persona-description"
                  className="input"
                  value={newDescription}
                  placeholder="What this persona helps with..."
                  onChange={(e) => setNewDescription(e.target.value)}
                />
              </div>
              <div className="field">
                <label className="field-label" htmlFor="new-persona-budget">
                  Default Budget Tokens
                </label>
                <input
                  id="new-persona-budget"
                  type="number"
                  className="input mono"
                  value={newBudgetTokens}
                  onChange={(e) => setNewBudgetTokens(e.target.value)}
                />
              </div>
            </div>

            <div className="row-actions" style={{ justifyContent: 'space-between' }}>
              <div>
                <div style={{ fontWeight: 600, fontSize: 13.5 }}>Show in Chat Switcher</div>
                <div className="field-hint">
                  Include this persona directly in Chat dropdowns, or keep it delegation-only.
                </div>
              </div>
              <button
                type="button"
                role="switch"
                aria-checked={newShowInChat}
                aria-label="New persona show in chat"
                className={`btn btn-sm ${newShowInChat ? 'btn-primary' : ''}`}
                onClick={() => setNewShowInChat((v) => !v)}
                data-testid="new-persona-show-in-chat"
              >
                {newShowInChat ? 'Shown in Chat' : 'Delegation Only'}
              </button>
            </div>

            <div className="field">
              <label className="field-label" htmlFor="new-persona-soul">
                Instructions &amp; Personality
              </label>
              <textarea
                id="new-persona-soul"
                className="textarea"
                value={newSoul}
                onChange={(e) => setNewSoul(e.target.value)}
                placeholder="Describe voice, priorities, and how this persona should work..."
              />
            </div>

            <PersonaCapabilitiesPicker
              catalog={catalog}
              loading={catalogLoading}
              error={catalogError}
              onRetry={loadCapabilitiesCatalog ? () => void refreshCatalog() : undefined}
              audience="owner"
              toolsInherited={newToolsInherited}
              selectedTools={newTools}
              selectedPlugins={newPlugins}
              selectedKnowledge={newKnowledge}
              onChangeTools={(nextTools, inherited) => {
                setNewTools(nextTools);
                setNewToolsInherited(inherited);
              }}
              onChangePlugins={setNewPlugins}
              onChangeKnowledge={setNewKnowledge}
              testIdPrefix="new-persona-cap"
            />

            <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
              <button type="button" className="btn" onClick={() => setCreating(false)} disabled={phase !== null}>
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-primary"
                onClick={() => void handleCreatePersona()}
                disabled={phase !== null}
                data-testid="create-persona-submit"
              >
                Create Persona
              </button>
            </div>
          </div>
        ) : (
          <>
            <div
              className="row-actions"
              style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}
              data-testid="persona-status-strip"
            >
              <div className="row-actions" style={{ flexWrap: 'wrap' }}>
                <code className="mono" style={{ fontSize: 12.5 }}>
                  {active.id}
                </code>
                {active.is_default && <span className="badge badge-accent">Default</span>}
                {active.is_builtin ? (
                  <span className="badge">Built-in</span>
                ) : (
                  <span className="badge">Custom</span>
                )}
                {active.is_builtin && (active.is_customized || active.has_config_override) && (
                  <span className="badge badge-warn">Customized</span>
                )}
                {!active.enabled && <span className="badge badge-danger">Disabled</span>}
                {active.enabled && !active.show_in_chat && (
                  <span className="badge">Delegation Only</span>
                )}
              </div>
              <div className="row-actions">
                {active.is_builtin && (active.is_customized || active.has_config_override) && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => void handleResetToDefault()}
                    disabled={phase !== null}
                    data-testid="reset-persona-btn"
                  >
                    <RefreshIcon size={13} />
                    <span>Reset to Default</span>
                  </button>
                )}
                {!active.is_builtin && !active.is_default && (
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    onClick={() => setConfirmDeleteId(active.id)}
                    disabled={phase !== null}
                    data-testid="delete-persona-btn"
                  >
                    <TrashIcon size={13} />
                    <span>Delete</span>
                  </button>
                )}
              </div>
            </div>

            {confirmDeleteId === active.id && (
              <div className="banner banner-danger" role="alert" data-testid="confirm-delete-persona-bar">
                <span>
                  Delete custom persona <strong>{active.name || active.id}</strong>? Past chat history remains intact.
                </span>
                <div className="row-actions">
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => setConfirmDeleteId(null)}
                    disabled={phase !== null}
                  >
                    Cancel
                  </button>
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    onClick={() => void handleDeletePersona()}
                    disabled={phase !== null}
                    data-testid="confirm-delete-persona-btn"
                  >
                    Confirm Delete
                  </button>
                </div>
              </div>
            )}

            <div className="grid-2">
              <div className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
                <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                  <div>
                    <div style={{ fontWeight: 600, fontSize: 13.5 }}>Enabled</div>
                    <div className="field-hint">
                      {active.is_default
                        ? 'Default persona Aura is always enabled.'
                        : 'Disable to exclude this persona from both Chat and delegation.'}
                    </div>
                  </div>
                  <button
                    type="button"
                    role="switch"
                    aria-checked={enabled}
                    aria-label="Enable persona"
                    disabled={active.is_default || phase !== null}
                    className={`btn btn-sm ${enabled ? 'btn-primary' : ''}`}
                    onClick={() => setEnabled((v) => !v)}
                    data-testid="persona-enabled-switch"
                  >
                    {enabled ? 'Enabled' : 'Disabled'}
                  </button>
                </div>
              </div>

              <div className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
                <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                  <div>
                    <div style={{ fontWeight: 600, fontSize: 13.5 }}>Show in Chat</div>
                    <div className="field-hint">
                      {active.is_default
                        ? 'Default persona Aura always appears in Chat.'
                        : 'Turn off to keep this persona available for delegation without cluttering Chat.'}
                    </div>
                  </div>
                  <button
                    type="button"
                    role="switch"
                    aria-checked={showInChat}
                    aria-label="Show persona in chat"
                    disabled={active.is_default || !enabled || phase !== null}
                    className={`btn btn-sm ${showInChat ? 'btn-primary' : ''}`}
                    onClick={() => setShowInChat((v) => !v)}
                    data-testid="persona-show-in-chat-switch"
                  >
                    {showInChat ? 'Shown' : 'Hidden'}
                  </button>
                </div>
              </div>
            </div>

            <div className="grid-2">
              <div className="field">
                <label className="field-label" htmlFor="persona-name">
                  Display Name
                </label>
                <input id="persona-name" className="input" value={name} onChange={(e) => setName(e.target.value)} />
              </div>
              <div className="field">
                <label className="field-label" htmlFor="persona-budget">
                  Token Budget per Turn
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
                  placeholder="Default (primary)"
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
              <label className="field-label" htmlFor="persona-description">
                Short Description
              </label>
              <input
                id="persona-description"
                className="input"
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                placeholder="Summarize what this persona specializes in..."
              />
            </div>

            <div className="field">
              <label className="field-label" htmlFor="persona-soul">
                Instructions &amp; Personality (Inline Persona Soul)
              </label>
              <textarea
                id="persona-soul"
                className="textarea"
                value={soul}
                onChange={(e) => setSoul(e.target.value)}
                placeholder="Define persona voice, priorities, and operating style..."
              />
            </div>

            <PersonaCapabilitiesPicker
              catalog={catalog}
              loading={catalogLoading}
              error={catalogError}
              onRetry={loadCapabilitiesCatalog ? () => void refreshCatalog() : undefined}
              audience={audience}
              isMainBuiltin={active.is_default}
              isBuiltinSpecialist={active.is_builtin && !active.is_default}
              toolsInherited={audience === 'owner' ? toolsInherited : false}
              selectedTools={
                audience === 'trusted' ? principalTools : audience === 'public' ? publicTools : selectedTools
              }
              selectedPlugins={selectedPlugins}
              selectedKnowledge={selectedKnowledge}
              onChangeTools={(nextTools, inherited) => {
                if (audience === 'trusted') {
                  setPrincipalTools(nextTools);
                } else if (audience === 'public') {
                  setPublicTools(nextTools);
                } else {
                  setSelectedTools(nextTools);
                  setToolsInherited(inherited);
                }
              }}
              onChangePlugins={setSelectedPlugins}
              onChangeKnowledge={setSelectedKnowledge}
              testIdPrefix="edit-persona-cap"
            />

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
              <button
                type="button"
                className="btn btn-primary"
                onClick={() => void handleSave()}
                disabled={phase !== null}
              >
                Save Persona
              </button>
            </div>
          </>
        )}
      </div>
    </div>
  );
}
