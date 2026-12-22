import type { SettingsSection } from '../../api/types';

export type SettingsDomainGroup = 'Workspace' | 'Connectivity' | 'Autonomy' | 'Security & Fleet' | 'System';

export const SETTINGS_DOMAIN_GROUPS: readonly SettingsDomainGroup[] = [
  'Workspace',
  'Connectivity',
  'Autonomy',
  'Security & Fleet',
  'System',
];

export interface SettingsDomainEntry {
  id: SettingsSection;
  label: string;
  group: SettingsDomainGroup;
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
    id: 'projects',
    label: 'Projects',
    group: 'Workspace',
    description: 'Multi-root workspaces, default personas, and host folder bindings.',
    configSections: [],
  },
  {
    id: 'models',
    label: 'Models & Budget',
    group: 'Workspace',
    description: 'Connected providers, 1-tap Primary/Fallback/Fast roles, adaptive routing, and spend caps.',
    configSections: ['models', 'model_routes', 'usage'],
    schemaPanelSections: ['usage'],
  },
  {
    id: 'personas',
    label: 'Personas & Staff',
    group: 'Workspace',
    description: 'Agent personas, avatar presence, routing bindings, staff, children, and command center.',
    configSections: ['agents', 'bindings', 'staff', 'children', 'command_center'],
    schemaPanelSections: ['bindings', 'staff', 'children', 'command_center'],
  },
  {
    id: 'secrets',
    label: 'Secrets Vault',
    group: 'Security & Fleet',
    description: 'Encrypted vault:// secret storage and guided legacy file:// migration.',
    configSections: [],
  },
  {
    id: 'channels',
    label: 'Channels',
    group: 'Connectivity',
    description: 'Discord, Telegram, Slack, Matrix, Email (IMAP/SMTP), App Push, and HTTP API channels.',
    configSections: ['channels'],
  },
  {
    id: 'self_improvement',
    label: 'Self-Improvement',
    group: 'Autonomy',
    description: 'Autonomous improvement cycles, per-zone autonomy levels, benchmark gate, and limitations.',
    configSections: ['self_improvement'],
  },
  {
    id: 'cognition',
    label: 'Memory & Knowledge',
    group: 'Workspace',
    description: 'Owner profile, memory, context budgeting, knowledge embeddings/reranking, skills, planning, and limitations.',
    configSections: ['owner', 'memory', 'profile', 'context', 'knowledge', 'skills', 'plan', 'limitations'],
    schemaPanelSections: ['owner', 'memory', 'profile', 'context', 'knowledge', 'skills', 'plan', 'limitations'],
  },
  {
    id: 'media',
    label: 'Voice & Media',
    group: 'Connectivity',
    description: 'Speech STT/TTS providers, Talk realtime/cascade mode, vision, image generation, meetings, and telephony.',
    configSections: ['speech', 'talk', 'vision', 'image_generation', 'meetings', 'telephony'],
    schemaPanelSections: ['speech', 'talk', 'vision', 'image_generation', 'meetings', 'telephony'],
  },
  {
    id: 'tools',
    label: 'Tools & Extensions',
    group: 'Connectivity',
    description: 'Built-in tools, workflows, MCP clients/server, federation, plugins, registry, browser, interpreter, desktop, LSP, and code mode.',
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
    id: 'broadcast',
    label: 'Broadcast & Proactive',
    group: 'Connectivity',
    description: 'Quiet hours, delivery aliases, morning/evening proactive briefs, scheduler, and goals.',
    configSections: ['broadcast', 'proactive', 'scheduler', 'goals'],
    schemaPanelSections: ['proactive', 'scheduler', 'goals'],
  },
  {
    id: 'security',
    label: 'Security & Governance',
    group: 'Security & Fleet',
    description: 'Approval mode, sandbox containment, passkeys, action reviewer, access, capabilities, delegation, constitution, hooks, and purchases.',
    configSections: ['security', 'reviewer', 'access', 'capabilities', 'delegation', 'constitution', 'hooks', 'purchases'],
    schemaPanelSections: ['capabilities', 'delegation', 'constitution', 'hooks', 'purchases'],
  },
  {
    id: 'sessions',
    label: 'Active Sessions & Apps',
    group: 'Security & Fleet',
    description: 'Active browser sessions, login methods, Passkey status, and paired Mobile & Desktop apps.',
    configSections: [],
  },
  {
    id: 'nodes',
    label: 'Nodes',
    group: 'Security & Fleet',
    description: 'Compute and Mesh nodes, workspace manifests, ambient sensors, canvas, and smart home integrations.',
    configSections: ['nodes', 'ambient', 'canvas', 'smarthome'],
    schemaPanelSections: ['nodes', 'ambient', 'canvas', 'smarthome'],
  },
  {
    id: 'mesh',
    label: 'Mesh & Sync',
    group: 'Security & Fleet',
    description: 'E2EE Mesh failover, privacy scrubbing defaults, archive retention, and Git/object sync.',
    configSections: ['privacy', 'mesh', 'archive', 'sync'],
    schemaPanelSections: ['privacy', 'mesh', 'archive', 'sync'],
  },
  {
    id: 'operations',
    label: 'Runtime & Ops',
    group: 'System',
    description: 'Client diagnostics, logging, resilience retries/circuits, terminal, health probes, telemetry, server, webhooks, runtime, replay, and storage.',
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
    id: 'advanced',
    label: 'Advanced Inspector',
    group: 'System',
    description: 'Recursive schema-driven form inspector across all configuration sections with dry-run diff and YAML import/export.',
    configSections: [],
  },
  {
    id: 'revisions',
    label: 'Revisions',
    group: 'System',
    description: 'Immutable revision timeline and hardware-verified forward rollback.',
    configSections: [],
  },
];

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
