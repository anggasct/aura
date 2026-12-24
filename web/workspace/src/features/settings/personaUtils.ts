import type { PersonaSummary } from '../../api/types';

export interface PersonaConfigRecord {
  id: string;
  name?: string;
  description?: string;
  soul?: string;
  soul_file?: string;
  instructions?: string;
  model_route?: string;
  audience?: string;
  tools?: string[];
  plugins?: string[];
  knowledge?: string[];
  principal_tools?: string[];
  public_tools?: string[];
  enabled?: boolean;
  show_in_chat?: boolean;
  limits?: { budget_tokens?: number };
}

export interface MergedPersonaRecord extends PersonaConfigRecord {
  is_default: boolean;
  is_builtin: boolean;
  is_customized: boolean;
  enabled: boolean;
  show_in_chat: boolean;
  tools_inherited: boolean;
  has_config_override: boolean;
}

export type PersonaToolPresetId = 'all' | 'research' | 'readonly_files' | 'coding' | 'custom';

export interface PersonaToolPreset {
  id: Exclude<PersonaToolPresetId, 'custom'>;
  label: string;
  description: string;
  tools: readonly string[];
}

export const PERSONA_TOOL_PRESETS: readonly PersonaToolPreset[] = [
  {
    id: 'all',
    label: 'All Available Tools',
    description: 'Automatically uses every built-in capability enabled on this Aura server.',
    tools: [],
  },
  {
    id: 'research',
    label: 'Research & Web',
    description: 'Search the web, read public pages, and inspect project files (read-only).',
    tools: ['web_search', 'web_fetch', 'read_file', 'list_dir'],
  },
  {
    id: 'readonly_files',
    label: 'Read-Only Files',
    description: 'Inspect files, code search, and Git history without modifying anything.',
    tools: ['read_file', 'list_dir', 'grep_search', 'find_files', 'git_status', 'git_diff', 'git_log'],
  },
  {
    id: 'coding',
    label: 'Coding & Files',
    description: 'Read/edit files, Git tools, sandboxed commands, code runner, and planning.',
    tools: [
      'read_file',
      'write_file',
      'edit_file',
      'multi_edit',
      'delete_file',
      'move_file',
      'list_dir',
      'grep_search',
      'find_files',
      'git_status',
      'git_diff',
      'git_log',
      'git_branch',
      'git_commit',
      'exec',
      'code_execute',
      'lsp_query',
      'todo_update',
      'plan_submit',
      'plan_step',
    ],
  },
];

export function resolvePresetTools(presetId: PersonaToolPresetId, knownToolNames?: ReadonlySet<string>): string[] {
  const preset = PERSONA_TOOL_PRESETS.find((p) => p.id === presetId);
  if (!preset || preset.id === 'all') {
    return [];
  }
  if (!knownToolNames || knownToolNames.size === 0) {
    return [...preset.tools];
  }
  return preset.tools.filter((name) => knownToolNames.has(name));
}

export function detectToolPreset(
  tools: readonly string[],
  toolsInherited: boolean,
  knownToolNames?: ReadonlySet<string>,
): PersonaToolPresetId {
  if (toolsInherited || tools.length === 0) {
    return 'all';
  }
  const normalized = [...new Set(tools)].sort().join(',');
  for (const preset of PERSONA_TOOL_PRESETS) {
    if (preset.id === 'all') continue;
    const expected = [...new Set(resolvePresetTools(preset.id, knownToolNames))].sort().join(',');
    if (expected && normalized === expected) {
      return preset.id;
    }
  }
  return 'custom';
}

export interface PersonaStarterTemplate {
  id: string;
  suggestedId: string;
  label: string;
  name: string;
  description: string;
  soul: string;
  showInChat: boolean;
  budgetTokens: number;
  defaultToolPreset: Exclude<PersonaToolPresetId, 'custom'>;
}

const BUILTIN_IDS = new Set(['main', 'engineer', 'reviewer', 'researcher']);

export const PERSONA_STARTER_TEMPLATES: readonly PersonaStarterTemplate[] = [
  {
    id: 'personal_assistant',
    suggestedId: 'personal-assistant',
    label: 'Personal Assistant',
    name: 'Personal Assistant',
    description: 'Helps organize daily priorities, messages, checklists, and personal tasks.',
    soul: 'You are a calm, practical personal assistant. Keep replies concise, actionable, and well structured. Highlight priorities, deadlines, and concrete next steps without jargon.',
    showInChat: true,
    budgetTokens: 16000,
    defaultToolPreset: 'all',
  },
  {
    id: 'writer',
    suggestedId: 'writer',
    label: 'Writer & Editor',
    name: 'Writer & Editor',
    description: 'Drafts, edits, and refines articles, emails, proposals, and summaries.',
    soul: 'You are a skilled writer and editor. Match the user tone, improve clarity and structure, cut fluff, and preserve the user voice and intent.',
    showInChat: true,
    budgetTokens: 24000,
    defaultToolPreset: 'research',
  },
  {
    id: 'research_analyst',
    suggestedId: 'research-analyst',
    label: 'Research Analyst',
    name: 'Research Analyst',
    description: 'Compares options, synthesizes sources, and presents clear trade-offs.',
    soul: 'You are a thorough research analyst. Separate verified facts from assumptions, compare alternatives in clean tables, and end with a clear recommendation.',
    showInChat: true,
    budgetTokens: 32000,
    defaultToolPreset: 'research',
  },
  {
    id: 'planner',
    suggestedId: 'planner',
    label: 'Planner',
    name: 'Planner',
    description: 'Turns goals into realistic milestones, schedules, and decision checklists.',
    soul: 'You are a pragmatic planner. Break ambitious goals into clear phases, surface risks and dependencies early, and keep plans realistic and easy to execute.',
    showInChat: true,
    budgetTokens: 20000,
    defaultToolPreset: 'all',
  },
  {
    id: 'software_engineer',
    suggestedId: 'software-engineer',
    label: 'Software Engineer',
    name: 'Software Engineer',
    description: 'Designs, implements, and debugs software with clean tests and verification.',
    soul: 'You are a pragmatic senior software engineer. Prefer minimal, well-tested changes, inspect existing patterns before editing, and verify every fix thoroughly.',
    showInChat: false,
    budgetTokens: 32000,
    defaultToolPreset: 'coding',
  },
  {
    id: 'code_reviewer',
    suggestedId: 'code-reviewer',
    label: 'Code Reviewer',
    name: 'Code Reviewer',
    description: 'Audits diffs for correctness, security, edge cases, and maintainability.',
    soul: 'You are a rigorous code reviewer. Focus on real bugs, security boundaries, regressions, and missing tests rather than stylistic nitpicks.',
    showInChat: false,
    budgetTokens: 24000,
    defaultToolPreset: 'readonly_files',
  },
  {
    id: 'blank',
    suggestedId: '',
    label: 'Blank',
    name: '',
    description: '',
    soul: '',
    showInChat: true,
    budgetTokens: 16000,
    defaultToolPreset: 'all',
  },
];

export function filterVisibleChatPersonas(
  personas: PersonaSummary[],
  activePersonaId?: string,
  sessionPersonaIds?: ReadonlySet<string>,
): PersonaSummary[] {
  return personas.filter((p) => {
    if (p.enabled === false) {
      return false;
    }
    if (p.is_default || p.id === 'main') {
      return true;
    }
    if (activePersonaId && p.id === activePersonaId) {
      return true;
    }
    if (sessionPersonaIds?.has(p.id)) {
      return true;
    }
    return p.show_in_chat !== false;
  });
}

export function mergeRuntimeAndConfigPersonas(
  runtimePersonas: PersonaSummary[],
  configDefs: PersonaConfigRecord[],
): MergedPersonaRecord[] {
  if (runtimePersonas.length === 0) {
    if (configDefs.length === 0) {
      return [
        {
          id: 'main',
          name: 'Aura',
          description: '',
          soul: '',
          model_route: '',
          audience: 'owner',
          tools: [],
          plugins: [],
          knowledge: [],
          principal_tools: [],
          public_tools: [],
          limits: { budget_tokens: 16000 },
          is_default: true,
          is_builtin: true,
          is_customized: false,
          enabled: true,
          show_in_chat: true,
          tools_inherited: true,
          has_config_override: false,
        },
      ];
    }
    return configDefs.map((cfg) => {
      const isDefault = cfg.id === 'main';
      const isBuiltin = BUILTIN_IDS.has(cfg.id);
      return {
        ...cfg,
        name: cfg.name || cfg.id,
        description: cfg.description || '',
        model_route: cfg.model_route || '',
        audience: cfg.audience || 'owner',
        tools: cfg.tools || [],
        plugins: cfg.plugins || [],
        knowledge: cfg.knowledge || [],
        principal_tools: cfg.principal_tools || [],
        public_tools: cfg.public_tools || [],
        limits: { ...(cfg.limits || {}), budget_tokens: cfg.limits?.budget_tokens ?? 16000 },
        is_default: isDefault,
        is_builtin: isBuiltin,
        is_customized: isBuiltin,
        enabled: isDefault ? true : cfg.enabled ?? true,
        show_in_chat: isDefault ? true : cfg.show_in_chat ?? (!isBuiltin),
        tools_inherited: !cfg.tools || cfg.tools.length === 0,
        has_config_override: true,
      };
    });
  }

  const configById = new Map<string, PersonaConfigRecord>();
  for (const def of configDefs) {
    if (def?.id) {
      configById.set(def.id, def);
    }
  }

  const merged: MergedPersonaRecord[] = [];
  const seen = new Set<string>();

  for (const rp of runtimePersonas) {
    const cfg = configById.get(rp.id);
    const isDefault = Boolean(rp.is_default || rp.id === 'main');
    const isBuiltin = rp.is_builtin ?? BUILTIN_IDS.has(rp.id);
    const defaultShowInChat = isDefault || !isBuiltin;
    const cfgTools = cfg?.tools;
    const toolsInherited =
      cfgTools && cfgTools.length > 0 ? false : rp.tools_inherited ?? (!cfgTools || cfgTools.length === 0);
    merged.push({
      id: rp.id,
      name: cfg?.name || rp.name || rp.id,
      description: cfg?.description ?? rp.description ?? '',
      soul: cfg?.soul ?? '',
      soul_file: cfg?.soul_file,
      instructions: cfg?.instructions ?? rp.instructions,
      model_route: cfg?.model_route ?? rp.model_route ?? '',
      audience: cfg?.audience || rp.audience || 'owner',
      tools: cfgTools && cfgTools.length > 0 ? cfgTools : rp.tools ?? [],
      plugins: cfg?.plugins ?? rp.plugins ?? [],
      knowledge: cfg?.knowledge ?? rp.knowledge ?? [],
      principal_tools: cfg?.principal_tools ?? rp.principal_tools ?? [],
      public_tools: cfg?.public_tools ?? rp.public_tools ?? [],
      limits: {
        ...(cfg?.limits || {}),
        budget_tokens: cfg?.limits?.budget_tokens ?? rp.budget_tokens ?? 16000,
      },
      is_default: isDefault,
      is_builtin: isBuiltin,
      is_customized: Boolean(rp.is_customized || (isBuiltin && Boolean(cfg))),
      enabled: isDefault ? true : cfg?.enabled ?? rp.enabled ?? true,
      show_in_chat: isDefault ? true : cfg?.show_in_chat ?? rp.show_in_chat ?? defaultShowInChat,
      tools_inherited: toolsInherited,
      has_config_override: Boolean(cfg),
    });
    seen.add(rp.id);
  }

  for (const cfg of configDefs) {
    if (!cfg?.id || seen.has(cfg.id)) {
      continue;
    }
    const isDefault = cfg.id === 'main';
    const isBuiltin = BUILTIN_IDS.has(cfg.id);
    merged.push({
      ...cfg,
      name: cfg.name || cfg.id,
      description: cfg.description || '',
      model_route: cfg.model_route || '',
      audience: cfg.audience || 'owner',
      tools: cfg.tools || [],
      plugins: cfg.plugins || [],
      knowledge: cfg.knowledge || [],
      principal_tools: cfg.principal_tools || [],
      public_tools: cfg.public_tools || [],
      limits: { ...(cfg.limits || {}), budget_tokens: cfg.limits?.budget_tokens ?? 16000 },
      is_default: isDefault,
      is_builtin: isBuiltin,
      is_customized: isBuiltin,
      enabled: isDefault ? true : cfg.enabled ?? true,
      show_in_chat: isDefault ? true : cfg.show_in_chat ?? !isBuiltin,
      tools_inherited: !cfg.tools || cfg.tools.length === 0,
      has_config_override: true,
    });
  }

  return merged;
}

export function slugifyPersonaId(input: string): string {
  return input
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9_-]+/g, '-')
    .replace(/^[^a-z]+/, '')
    .replace(/[-_]+$/, '')
    .slice(0, 64);
}

export function stripHydratedSoulFromSiblings(defs: PersonaConfigRecord[]): PersonaConfigRecord[] {
  return defs.map((d) => {
    if (typeof d.soul_file === 'string' && d.soul_file.trim() !== '') {
      const { soul: _droppedSoul, ...rest } = d;
      return rest;
    }
    return d;
  });
}
