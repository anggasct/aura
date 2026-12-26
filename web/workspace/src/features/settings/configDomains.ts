import type { SettingsSection } from '../../api/types';

export type SettingsDomainGroup =
  | 'This Device'
  | 'Workspace'
  | 'Connectivity'
  | 'Governance & Safety'
  | 'Fleet & Devices'
  | 'System';

export const SETTINGS_DOMAIN_GROUPS: readonly SettingsDomainGroup[] = [
  'This Device',
  'Workspace',
  'Connectivity',
  'Governance & Safety',
  'Fleet & Devices',
  'System',
];

export interface SettingsDomainEntry {
  id: SettingsSection;
  label: string;
  group: SettingsDomainGroup;
  scope: 'local' | 'server';
  description: string;
  configSections: string[];
  schemaPanelSections?: string[];
}

export const TIER3_BOOTSTRAP_SECTIONS = [
  'bootstrap_listen',
  'config_mode',
  'master_key_ref',
  'version',
] as const;

export const SETTINGS_DOMAINS: SettingsDomainEntry[] = [
  {
    id: 'appearance',
    label: 'Appearance & Chat',
    group: 'This Device',
    scope: 'local',
    description: 'Color palette, theme mode, and local browser or desktop preferences.',
    configSections: [],
  },
  {
    id: 'aura_astral',
    label: 'Aura Astral',
    group: 'This Device',
    scope: 'local',
    description: 'Live screen guidance, app permissions, and privacy overlay on this computer.',
    configSections: [],
  },
  {
    id: 'remote_access',
    label: 'Phones and computers',
    group: 'This Device',
    scope: 'local',
    description: 'Connect your phone, manage connected devices, and control how Aura reaches your phone outside your home.',
    configSections: [],
  },
  {
    id: 'projects',
    label: 'Projects',
    group: 'Workspace',
    scope: 'server',
    description: 'Organize chats with standing instructions, default personas, and attached folders.',
    configSections: [],
  },
  {
    id: 'models',
    label: 'Models & Budget',
    group: 'Workspace',
    scope: 'server',
    description: 'Connected AI providers, Primary/Fallback/Fast roles, adaptive routing, and spend caps.',
    configSections: ['models', 'model_routes', 'usage'],
    schemaPanelSections: ['usage'],
  },
  {
    id: 'personas',
    label: 'Personas',
    group: 'Workspace',
    scope: 'server',
    description: 'Assistant personas, chat visibility, avatar presence, channel bindings, delegation, and Command Center.',
    configSections: ['agents', 'bindings', 'staff', 'children', 'command_center'],
    schemaPanelSections: ['bindings', 'staff', 'children', 'command_center'],
  },
  {
    id: 'memory',
    label: 'Memory & Knowledge',
    group: 'Workspace',
    scope: 'server',
    description: 'Owner profile, long-term memory, context limits, knowledge base, skills, and planning.',
    configSections: ['owner', 'memory', 'profile', 'context', 'knowledge', 'skills', 'plan'],
    schemaPanelSections: ['owner', 'memory', 'profile', 'context', 'knowledge', 'skills', 'plan'],
  },
  {
    id: 'channels',
    label: 'Channels',
    group: 'Connectivity',
    scope: 'server',
    description: 'Connect Telegram, Discord, Slack, Matrix, Email, App Push, and HTTP chat.',
    configSections: ['channels'],
  },
  {
    id: 'voice_media',
    label: 'Voice & Media',
    group: 'Connectivity',
    scope: 'server',
    description: 'Speech recognition & voice output, Talk mode, vision, image generation, meetings, and calls.',
    configSections: ['speech', 'talk', 'vision', 'image_generation', 'meetings', 'telephony'],
    schemaPanelSections: ['speech', 'talk', 'vision', 'image_generation', 'meetings', 'telephony'],
  },
  {
    id: 'tools_extensions',
    label: 'Tools & Extensions',
    group: 'Connectivity',
    scope: 'server',
    description: 'Web search, workflows, MCP integrations, plugins, browser, code interpreter, and developer tools.',
    configSections: [
      'tools',
      'workflows',
      'mcp',
      'mcp_server',
      'federation',
      'plugins',
      'registry',
      'interpreter',
      'browser',
      'desktop',
      'lsp',
      'code_mode',
    ],
    schemaPanelSections: [
      'tools',
      'workflows',
      'mcp',
      'mcp_server',
      'federation',
      'plugins',
      'registry',
      'interpreter',
      'browser',
      'desktop',
      'lsp',
      'code_mode',
    ],
  },
  {
    id: 'proactive_broadcast',
    label: 'Proactive & Broadcast',
    group: 'Connectivity',
    scope: 'server',
    description: 'Notification delivery, quiet hours, morning/evening briefs, schedules, and goals.',
    configSections: ['broadcast', 'proactive', 'scheduler', 'goals'],
    schemaPanelSections: ['proactive', 'scheduler', 'goals'],
  },
  {
    id: 'secrets',
    label: 'Secrets Vault',
    group: 'Governance & Safety',
    scope: 'server',
    description: 'Encrypted API keys, bot tokens, and guided legacy secret migration.',
    configSections: [],
  },
  {
    id: 'security_reviewer',
    label: 'Security & Reviewer',
    group: 'Governance & Safety',
    scope: 'server',
    description: 'Host capabilities (Web Search, Files, Tools), approval policy, sandbox, passkeys, and action reviewer.',
    configSections: ['security', 'reviewer', 'access', 'capabilities', 'hooks', 'purchases'],
    schemaPanelSections: ['hooks', 'purchases'],
  },
  {
    id: 'fiduciary_privacy',
    label: 'Fiduciary & Privacy',
    group: 'Governance & Safety',
    scope: 'server',
    description: 'Owner constitution, scoped delegation, cloud PII scrubbing, and privacy controls.',
    configSections: ['constitution', 'delegation', 'privacy'],
    schemaPanelSections: ['constitution', 'delegation', 'privacy'],
  },
  {
    id: 'self_improvement',
    label: 'Self-Improvement',
    group: 'Governance & Safety',
    scope: 'server',
    description: 'Autonomous improvement cycles, autonomy zones, benchmark gates, and limitations.',
    configSections: ['self_improvement', 'limitations'],
    schemaPanelSections: ['limitations'],
  },
  {
    id: 'sessions_devices',
    label: 'Active Sessions & Apps',
    group: 'Fleet & Devices',
    scope: 'server',
    description: 'Active browser sessions, Passkey status, and paired Mobile & Desktop apps.',
    configSections: [],
  },
  {
    id: 'nodes',
    label: 'Nodes',
    group: 'Fleet & Devices',
    scope: 'server',
    description: 'Compute nodes, shared folders, ambient sensors, canvas, and smart home integrations.',
    configSections: ['nodes', 'ambient', 'canvas', 'smarthome'],
    schemaPanelSections: ['nodes', 'ambient', 'canvas', 'smarthome'],
  },
  {
    id: 'mesh_sync',
    label: 'Mesh & Sync',
    group: 'Fleet & Devices',
    scope: 'server',
    description: 'Multi-device encrypted sync, peer management, encrypted archives, and Git sync.',
    configSections: ['mesh', 'archive', 'sync'],
    schemaPanelSections: ['mesh', 'archive', 'sync'],
  },
  {
    id: 'operations_runtime',
    label: 'Operations & Runtime',
    group: 'System',
    scope: 'server',
    description: 'Diagnostics, logging, resilience, health checks, telemetry, webhooks, runtime, and storage.',
    configSections: [
      'diagnostics',
      'logging',
      'resilience',
      'terminal',
      'health',
      'telemetry',
      'server',
      'webhook',
      'runtime',
      'replay',
      'storage',
    ],
    schemaPanelSections: [
      'diagnostics',
      'logging',
      'resilience',
      'terminal',
      'health',
      'telemetry',
      'server',
      'webhook',
      'runtime',
      'replay',
      'storage',
    ],
  },
  {
    id: 'all_settings',
    label: 'All Settings',
    group: 'System',
    scope: 'server',
    description: 'Searchable inspector for every configuration option, plus safe YAML import & export.',
    configSections: [],
  },
  {
    id: 'revisions',
    label: 'Revisions',
    group: 'System',
    scope: 'server',
    description: 'Configuration history timeline and safe rollback to any previous revision.',
    configSections: [],
  },
];

const LEGACY_SECTION_ALIASES: Record<string, SettingsSection> = {
  cognition: 'memory',
  media: 'voice_media',
  tools: 'tools_extensions',
  broadcast: 'proactive_broadcast',
  security: 'security_reviewer',
  sessions: 'sessions_devices',
  phones: 'remote_access',
  mesh: 'mesh_sync',
  operations: 'operations_runtime',
  advanced: 'all_settings',
};

const VALID_SECTION_SET = new Set<string>(SETTINGS_DOMAINS.map((d) => d.id));

export function normalizeSettingsSection(raw?: string | null): SettingsSection {
  const clean = (raw || '').trim();
  if (VALID_SECTION_SET.has(clean)) return clean as SettingsSection;
  if (LEGACY_SECTION_ALIASES[clean]) return LEGACY_SECTION_ALIASES[clean];
  return 'models';
}

export const CONFIG_SECTION_TO_DOMAIN: Record<string, SettingsSection> = (() => {
  const mapping: Record<string, SettingsSection> = {};
  for (const domain of SETTINGS_DOMAINS) {
    for (const sec of domain.configSections) {
      mapping[sec] = domain.id;
    }
  }
  return mapping;
})();

export function getMutableMappedSections(): string[] {
  return Object.keys(CONFIG_SECTION_TO_DOMAIN).sort();
}

export function isTier3BootstrapSection(sectionName: string): boolean {
  return (TIER3_BOOTSTRAP_SECTIONS as readonly string[]).includes(sectionName);
}
