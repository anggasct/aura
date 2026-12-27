import type {
  ApprovalCard,
  DevicePushChangedPayload,
  PairCodeResponse,
  PairedAppDeviceItem,
  PairingApprovalPayload,
  PushResultPayload,
  PushTestResponse,
  RelayCheckAddressResponse,
  RelayConnectionState,
  RelayStatusResponse,
} from './types';

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function asString(value: unknown, fallback = ''): string {
  return typeof value === 'string' ? value : fallback;
}

function asBoolean(value: unknown, fallback = false): boolean {
  return typeof value === 'boolean' ? value : fallback;
}

function asNumber(value: unknown, fallback = 0): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : fallback;
}

function normalizeRelayState(raw: string): RelayConnectionState {
  switch (raw.trim().toLowerCase()) {
    case 'connected':
      return 'connected';
    case 'reconnecting':
      return 'reconnecting';
    case 'paused':
      return 'paused';
    default:
      return 'disabled';
  }
}

export function parseRelayStatusResponse(raw: unknown): RelayStatusResponse {
  if (!isRecord(raw)) {
    throw new Error('Malformed relay status response');
  }
  const relayUrl = asString(raw.relay_url, '').trim();
  const routeId = asString(raw.route_id, '').trim();
  const lastConnectedAt = asString(raw.last_connected_at, '').trim();
  const lastError = asString(raw.last_error, '').trim();
  const mode = asString(raw.mode, '').trim();
  const officialUrl = asString(raw.official_url, '').trim();

  return {
    enabled: asBoolean(raw.enabled, false),
    ...(mode ? { mode } : {}),
    official_url: officialUrl,
    state: normalizeRelayState(asString(raw.state, 'disabled')),
    ...(relayUrl ? { relay_url: relayUrl } : {}),
    ...(routeId ? { route_id: routeId } : {}),
    active_clients: asNumber(raw.active_clients, 0),
    ...(lastConnectedAt ? { last_connected_at: lastConnectedAt } : {}),
    ...(lastError ? { last_error: lastError } : {}),
  };
}

export function parseRelayCheckAddressResponse(raw: unknown): RelayCheckAddressResponse {
  if (!isRecord(raw)) {
    throw new Error('Malformed address check response');
  }
  const result = asString(raw.result, '').trim();
  if (!result) {
    throw new Error('Missing address check result');
  }
  return { result };
}

export function parsePairCodeResponse(raw: unknown): PairCodeResponse {
  if (!isRecord(raw)) {
    throw new Error('Malformed pairing code response');
  }
  const codeId = asString(raw.code_id, '').trim();
  const link = asString(raw.link, '').trim();
  const relayUrl = asString(raw.relay_url, '').trim();
  const relayRouteId = asString(raw.relay_route_id, '').trim();
  const transportMode = asString(raw.transport_mode, '').trim();
  const requestedRoleRaw = asString(raw.requested_role, 'companion').trim();
  const requestedRole =
    requestedRoleRaw === 'executor' || requestedRoleRaw === 'standalone'
      ? requestedRoleRaw
      : 'companion';

  return {
    ...(codeId ? { code_id: codeId } : {}),
    code: asString(raw.code, ''),
    ...(link ? { link } : {}),
    uri: asString(raw.uri, ''),
    ...(typeof raw.phone_ready === 'boolean' ? { phone_ready: raw.phone_ready } : {}),
    cli_command: asString(raw.cli_command, ''),
    requested_role: requestedRole,
    include_mesh: asBoolean(raw.include_mesh, false),
    fingerprint: asString(raw.fingerprint, ''),
    expires_at: asString(raw.expires_at, ''),
    ...(relayUrl ? { relay_url: relayUrl } : {}),
    ...(relayRouteId ? { relay_route_id: relayRouteId } : {}),
    ...(transportMode === 'direct' || transportMode === 'relay' || transportMode === 'hybrid'
      ? { transport_mode: transportMode }
      : {}),
  };
}

export function parsePairedDeviceRows(data: unknown): PairedAppDeviceItem[] {
  if (!isRecord(data)) {
    return [];
  }
  const rows = Array.isArray(data.rows) ? data.rows : [];
  const parsed: PairedAppDeviceItem[] = [];
  for (const row of rows) {
    if (!isRecord(row)) continue;
    const id = asString(row.id, '').trim();
    const platform = asString(row.platform, '').trim();
    if (!id || !platform) continue;
    const via = asString(row.via, '').trim();
    const pushRaw = isRecord(row.push) ? row.push : null;
    parsed.push({
      id,
      name: asString(row.name, ''),
      platform,
      ...(via ? { via } : {}),
      ...(pushRaw
        ? {
            push: {
              state: asString(pushRaw.state, 'off'),
              ...(asString(pushRaw.provider, '') ? { provider: asString(pushRaw.provider, '') } : {}),
              ...(asString(pushRaw.checked_at, '') ? { checked_at: asString(pushRaw.checked_at, '') } : {}),
              ...(asString(pushRaw.check_result, '') ? { check_result: asString(pushRaw.check_result, '') } : {}),
            },
          }
        : {}),
      capabilities: asString(row.capabilities, ''),
      paired_at: asString(row.paired_at, ''),
      last_seen_at: asString(row.last_seen_at, ''),
      status: asString(row.status, 'active'),
    });
  }
  return parsed;
}

export function parsePairingApprovalPayload(raw: unknown): PairingApprovalPayload | undefined {
  if (!isRecord(raw)) return undefined;
  const codeId = asString(raw.code_id, '').trim();
  const deviceName = asString(raw.device_name, '').trim();
  if (!codeId && !deviceName) return undefined;
  const abilitiesRaw = Array.isArray(raw.abilities) ? raw.abilities : [];
  const abilities = abilitiesRaw.filter((entry): entry is string => typeof entry === 'string');
  const meshRaw = isRecord(raw.mesh) ? raw.mesh : undefined;
  const roleLabel = asString(raw.role_label, '').trim();
  return {
    code_id: codeId,
    device_name: deviceName || 'Phone',
    platform: asString(raw.platform, 'android'),
    role: asString(raw.role, 'companion'),
    ...(roleLabel ? { role_label: roleLabel } : {}),
    match_number: asString(raw.match_number, ''),
    via: asString(raw.via, 'local'),
    abilities,
    ...(meshRaw
      ? {
          mesh: {
            node_id: asString(meshRaw.node_id, ''),
            mesh_role: asString(meshRaw.mesh_role, ''),
            sig_alg: asString(meshRaw.sig_alg, ''),
            sig_key_prefix: asString(meshRaw.sig_key_prefix, ''),
            kem_alg: asString(meshRaw.kem_alg, ''),
            kem_key_prefix: asString(meshRaw.kem_key_prefix, ''),
            leader_notice: asString(meshRaw.leader_notice, ''),
          },
        }
      : {}),
  };
}

export function parseApprovalCardResponse(raw: unknown): ApprovalCard {
  if (!isRecord(raw)) {
    throw new Error('Malformed approval card response');
  }
  const pairing = parsePairingApprovalPayload(raw.pairing);
  const base = raw as unknown as ApprovalCard;
  return {
    ...base,
    ...(pairing ? { pairing } : {}),
  };
}

export function parsePushTestResponse(raw: unknown): PushTestResponse {
  if (!isRecord(raw)) {
    throw new Error('Malformed push test response');
  }
  return {
    delivery_id: asString(raw.delivery_id, '').trim(),
  };
}

export function parseDevicePushChangedPayload(raw: unknown): DevicePushChangedPayload | null {
  if (!isRecord(raw)) return null;
  const deviceId = asString(raw.device_id, '').trim();
  const state = asString(raw.state, '').trim();
  if (!deviceId || !state) return null;
  const provider = asString(raw.provider, '').trim();
  return {
    device_id: deviceId,
    state,
    ...(provider ? { provider } : {}),
  };
}

export function parsePushResultPayload(raw: unknown): PushResultPayload | null {
  if (!isRecord(raw)) return null;
  const deviceId = asString(raw.device_id, '').trim();
  const deliveryId = asString(raw.delivery_id, '').trim();
  const result = asString(raw.result, '').trim();
  if (!deviceId || !result) return null;
  return {
    device_id: deviceId,
    delivery_id: deliveryId,
    result,
    after_ms: asNumber(raw.after_ms, 0),
  };
}
