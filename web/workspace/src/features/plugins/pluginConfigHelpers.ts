import type { AuraWorkspaceClient } from '../../api/client';
import type {
  AppConnectRequest,
  AppConnectResponse,
  ConfigDocumentResponse,
  PersonaSummary,
  UnlockProof,
} from '../../api/types';
import { canonicalJson, sha256Hex } from '../../platform/crypto';

export async function signAndConnectApp(
  client: AuraWorkspaceClient,
  payload: Omit<AppConnectRequest, 'unlock_proof'>,
  opts?: { deviceId?: string },
): Promise<AppConnectResponse> {
  const digest = await sha256Hex(canonicalJson(payload));
  const challenge = await client.challengeAppConnect(digest);
  const unlockProof: UnlockProof = await client.bridge.signUnlockChallenge({
    domain: 'operation',
    nonce: challenge.nonce,
    deviceId: challenge.device_id || opts?.deviceId || '',
    operationId: 'apps.connect',
    requestDigest: digest,
    previewDigest: digest,
    webauthnOptions: challenge.webauthn_options,
  });
  return client.connectApp({
    ...payload,
    unlock_proof: unlockProof,
  });
}

export async function signAndStoreVaultSecret(
  client: AuraWorkspaceClient,
  name: string,
  value: string,
  meshScope: 'global' | 'node_local' = 'global',
): Promise<void> {
  const doc = await client.getConfig();
  const payloadSHA = await sha256Hex(canonicalJson({ name, mesh_scope: meshScope }));
  const ch = await client.issueChallenge('secret_write', doc.active_revision, payloadSHA);
  const proof: UnlockProof = await client.bridge.signUnlockChallenge({
    domain: 'config',
    nonce: ch.nonce,
    deviceId: ch.device_id,
    baseRevision: ch.base_revision,
    payloadSha256: ch.payload_sha256,
    webauthnOptions: ch.webauthn_options,
  });
  await client.putSecret({ name, value, meshScope, unlockProof: proof });
}

export async function applySignedConfigPatch(
  client: AuraWorkspaceClient,
  patch: Record<string, unknown>,
  reason: string,
  docOverride?: ConfigDocumentResponse,
): Promise<{ restartRequired: boolean }> {
  const doc = docOverride ?? (await client.getConfig());
  const plan = await client.validatePatch(doc.active_revision, patch, 'global');
  if (!plan.valid) {
    const firstMsg = plan.errors?.[0]?.message || 'Configuration validation failed.';
    throw new Error(firstMsg);
  }
  let unlockProof: UnlockProof | undefined;
  if (plan.biometric_required) {
    const ch = await client.issueChallenge('config_patch', doc.active_revision, plan.canonical_patch_sha256);
    unlockProof = await client.bridge.signUnlockChallenge({
      domain: 'config',
      nonce: ch.nonce,
      deviceId: ch.device_id,
      baseRevision: ch.base_revision,
      payloadSha256: ch.payload_sha256,
      webauthnOptions: ch.webauthn_options,
    });
  }
  const applied = await client.applyPatch({
    baseRevision: doc.active_revision,
    patch,
    reason,
    meshScope: 'global',
    unlockProof,
  });
  return {
    restartRequired: Boolean(plan.restart_required || applied?.restart_required),
  };
}

function readAgentDefinitions(doc: ConfigDocumentResponse): Array<Record<string, unknown>> {
  const agents = (doc.config?.agents as Record<string, unknown> | undefined) || {};
  const rawDefs = Array.isArray(agents.definitions) ? agents.definitions : [];
  return rawDefs
    .filter((item): item is Record<string, unknown> => Boolean(item) && typeof item === 'object')
    .map((item) => ({ ...item }));
}

export function buildPersonaPluginBindingPatch(
  doc: ConfigDocumentResponse,
  personaIds: string[],
  pluginId: string,
  enable: boolean,
): Record<string, unknown> {
  const defs = readAgentDefinitions(doc);
  const targets = Array.from(new Set(personaIds.map((id) => id.trim()).filter(Boolean)));
  for (const personaId of targets) {
    const idx = defs.findIndex((d) => String(d.id || '') === personaId);
    const existing: Record<string, unknown> = idx >= 0 ? { ...defs[idx] } : { id: personaId };
    const currentPlugins = Array.isArray(existing.plugins)
      ? existing.plugins.map((p: unknown) => String(p)).filter(Boolean)
      : [];
    const nextPlugins = enable
      ? Array.from(new Set([...currentPlugins, pluginId])).sort()
      : currentPlugins.filter((p: string) => p !== pluginId);
    existing.plugins = nextPlugins;
    if (idx >= 0) {
      defs[idx] = existing;
    } else {
      defs.push(existing);
    }
  }
  return { agents: { definitions: defs } };
}

export function buildPersonaMcpBindingPatch(
  doc: ConfigDocumentResponse,
  personaIds: string[],
  mcpEntry: string,
  enable: boolean,
  personas: PersonaSummary[],
): Record<string, unknown> {
  const defs = readAgentDefinitions(doc);
  const targets = Array.from(new Set(personaIds.map((id) => id.trim()).filter(Boolean)));
  for (const personaId of targets) {
    const idx = defs.findIndex((d) => String(d.id || '') === personaId);
    const summary = personas.find((p) => p.id === personaId);
    const existing: Record<string, unknown> = idx >= 0 ? { ...defs[idx] } : { id: personaId };
    const baseTools = Array.isArray(existing.tools)
      ? existing.tools.map((t: unknown) => String(t)).filter(Boolean)
      : Array.isArray(summary?.tools)
        ? summary.tools.filter(Boolean)
        : [];
    const nextTools = enable
      ? Array.from(new Set([...baseTools, mcpEntry]))
      : baseTools.filter((t: string) => t !== mcpEntry);
    existing.tools = nextTools;
    if (idx >= 0) {
      defs[idx] = existing;
    } else {
      defs.push(existing);
    }
  }
  return { agents: { definitions: defs } };
}

export interface NewMcpServerInput {
  name: string;
  transport: 'stdio' | 'streamable_http' | 'legacy_sse' | string;
  command?: string;
  args?: string[];
  url?: string;
  staticCredentialVaultName?: string;
  environmentSecrets?: Record<string, string>;
  compatibilityAck?: boolean;
  enableForPersonas?: string[];
}

export function buildAddMcpServerPatch(
  doc: ConfigDocumentResponse,
  input: NewMcpServerInput,
  personas: PersonaSummary[],
): Record<string, unknown> {
  const mcpObj = (doc.config?.mcp as Record<string, unknown> | undefined) || {};
  const existingServers = Array.isArray(mcpObj.servers)
    ? mcpObj.servers
        .filter((item): item is Record<string, unknown> => Boolean(item) && typeof item === 'object')
        .map((item) => ({ ...item }))
    : [];
  const cleanName = input.name.trim().toLowerCase().replace(/[^a-z0-9_-]+/g, '-');
  const entry: Record<string, unknown> = {
    name: cleanName,
    transport: input.transport,
  };
  if (input.transport === 'stdio') {
    entry.command = (input.command || '').trim();
    const cleanedArgs = (input.args || []).map((a) => a.trim()).filter(Boolean);
    if (cleanedArgs.length > 0) {
      entry.args = cleanedArgs;
    }
    if (input.environmentSecrets && Object.keys(input.environmentSecrets).length > 0) {
      entry.environment = { ...input.environmentSecrets };
    }
  } else {
    entry.url = (input.url || '').trim();
    if (input.transport === 'legacy_sse' && input.compatibilityAck) {
      entry.compatibility_ack = true;
    }
    if (input.staticCredentialVaultName) {
      entry.auth = {
        static: {
          header: 'Authorization',
          credential_ref: `vault://${input.staticCredentialVaultName}`,
        },
      };
    }
  }
  const existingIdx = existingServers.findIndex((s) => String(s.name || '').toLowerCase() === cleanName);
  if (existingIdx >= 0) {
    existingServers[existingIdx] = entry;
  } else {
    existingServers.push(entry);
  }
  const patch: Record<string, unknown> = {
    mcp: {
      servers: existingServers,
    },
  };
  if (input.enableForPersonas && input.enableForPersonas.length > 0) {
    const binding = buildPersonaMcpBindingPatch(doc, input.enableForPersonas, `mcp_${cleanName}`, true, personas);
    patch.agents = binding.agents;
  }
  return patch;
}
