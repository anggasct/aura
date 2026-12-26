import { canonicalJson, sha256Hex } from './crypto';

export async function computeRelayEnablePayloadSha256(params: {
  mode: 'official' | 'custom' | 'address';
  url?: string;
  address?: string;
}): Promise<string> {
  return sha256Hex(
    canonicalJson({
      action: 'relay_enable',
      mode: params.mode,
      url: params.url ?? '',
      address: params.address ?? '',
    }),
  );
}
