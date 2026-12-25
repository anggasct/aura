import { canonicalJson, sha256Hex } from './crypto';

export async function computeAICheckUnlockPayloadSha256(params: {
  provider: string;
  protocol?: string;
  baseUrl?: string;
  allowPrivateEndpoint: boolean;
}): Promise<string> {
  return sha256Hex(
    canonicalJson({
      action: 'ai_check',
      allow_private_endpoint: Boolean(params.allowPrivateEndpoint),
      base_url: (params.baseUrl ?? '').trim().replace(/\/+$/, ''),
      protocol: (params.protocol ?? '').trim().toLowerCase(),
      provider: params.provider.trim().toLowerCase(),
    }),
  );
}

export async function computeSetupFinishUnlockPayloadSha256(params: {
  provider: string;
  protocol?: string;
  baseUrl?: string;
  model: string;
  apiKey?: string;
  allowPrivateEndpoint?: boolean;
  dailyLimitMicros?: number;
  ownerName: string;
  timeZone: string;
  approvalMode: string;
  baseRevision: number;
}): Promise<string> {
  const apiKeySha256 = params.apiKey ? await sha256Hex(params.apiKey) : '';
  const body: Record<string, unknown> = {
    action: 'setup_finish',
    api_key_sha256: apiKeySha256,
    provider: params.provider,
    model: params.model,
    owner_name: params.ownerName,
    time_zone: params.timeZone,
    approval_mode: params.approvalMode,
    base_revision: params.baseRevision,
  };
  if (params.protocol) {
    body.protocol = params.protocol;
  }
  if (params.baseUrl) {
    body.base_url = params.baseUrl;
  }
  if (params.allowPrivateEndpoint) {
    body.allow_private_endpoint = true;
  }
  if (typeof params.dailyLimitMicros === 'number') {
    body.daily_limit_micros = params.dailyLimitMicros;
  }
  return sha256Hex(canonicalJson(body));
}
