import type {
  UnlockProof,
  WebAuthnAssertion,
  WebAuthnCreationOptions,
  WebAuthnRequestOptions,
} from '../api/types';
import { base64UrlToBytes, bytesToBase64Url } from './crypto';

export function isWebAuthnSupported(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.PublicKeyCredential !== 'undefined' &&
    typeof navigator !== 'undefined' &&
    typeof navigator.credentials !== 'undefined'
  );
}

export async function isConditionalMediationAvailable(): Promise<boolean> {
  if (!isWebAuthnSupported()) {
    return false;
  }
  const pkc = window.PublicKeyCredential as typeof PublicKeyCredential & {
    isConditionalMediationAvailable?: () => Promise<boolean>;
  };
  if (typeof pkc.isConditionalMediationAvailable !== 'function') {
    return false;
  }
  try {
    return Boolean(await pkc.isConditionalMediationAvailable());
  } catch {
    return false;
  }
}

export async function createWebAuthnCredential(options: WebAuthnCreationOptions): Promise<{
  id: string;
  rawId: string;
  type: 'public-key';
  response: {
    clientDataJSON: string;
    attestationObject: string;
    transports?: string[];
  };
}> {
  if (!isWebAuthnSupported()) {
    throw new Error('WebAuthn Passkeys are not supported in this browser context');
  }

  const publicKey: PublicKeyCredentialCreationOptions = {
    rp: options.rp,
    user: {
      id: base64UrlToBytes(options.user.id) as BufferSource,
      name: options.user.name,
      displayName: options.user.displayName,
    },
    challenge: base64UrlToBytes(options.challenge) as BufferSource,
    pubKeyCredParams: options.pubKeyCredParams,
    authenticatorSelection: {
      userVerification: options.authenticatorSelection.userVerification as UserVerificationRequirement,
      residentKey: (options.authenticatorSelection.residentKey || 'preferred') as ResidentKeyRequirement,
    },
    attestation: (options.attestation || 'none') as AttestationConveyancePreference,
    timeout: options.timeout,
    excludeCredentials: (options.excludeCredentials || []).map((c) => ({
      type: c.type,
      id: base64UrlToBytes(c.id) as BufferSource,
      transports: c.transports as AuthenticatorTransport[] | undefined,
    })),
  };

  const cred = (await navigator.credentials.create({ publicKey })) as PublicKeyCredential | null;
  if (!cred) {
    throw new Error('Passkey creation was cancelled');
  }
  const resp = cred.response as AuthenticatorAttestationResponse;
  const transports = typeof resp.getTransports === 'function' ? resp.getTransports() : undefined;

  return {
    id: cred.id,
    rawId: bytesToBase64Url(cred.rawId),
    type: 'public-key',
    response: {
      clientDataJSON: bytesToBase64Url(resp.clientDataJSON),
      attestationObject: bytesToBase64Url(resp.attestationObject),
      transports,
    },
  };
}

export async function getWebAuthnAssertion(
  options: WebAuthnRequestOptions,
  requestOptions?: {
    mediation?: CredentialMediationRequirement;
    signal?: AbortSignal;
  },
): Promise<WebAuthnAssertion> {
  if (!isWebAuthnSupported()) {
    throw new Error('WebAuthn Passkeys are not supported in this browser context');
  }

  const publicKey: PublicKeyCredentialRequestOptions = {
    challenge: base64UrlToBytes(options.challenge) as BufferSource,
    rpId: options.rpId,
    userVerification: options.userVerification || 'required',
    timeout: options.timeout || 120000,
    allowCredentials: (options.allowCredentials || []).map((c) => ({
      type: c.type,
      id: base64UrlToBytes(c.id) as BufferSource,
      transports: c.transports as AuthenticatorTransport[] | undefined,
    })),
  };

  const getOptions: CredentialRequestOptions = { publicKey };
  if (requestOptions?.mediation) {
    getOptions.mediation = requestOptions.mediation;
  }
  if (requestOptions?.signal) {
    getOptions.signal = requestOptions.signal;
  }

  const assertion = (await navigator.credentials.get(getOptions)) as PublicKeyCredential | null;
  if (!assertion) {
    throw new Error('Passkey verification was cancelled');
  }
  const resp = assertion.response as AuthenticatorAssertionResponse;

  return {
    credential_id: assertion.id || bytesToBase64Url(assertion.rawId),
    client_data_json: bytesToBase64Url(resp.clientDataJSON),
    authenticator_data: bytesToBase64Url(resp.authenticatorData),
    signature: bytesToBase64Url(resp.signature),
    user_handle: resp.userHandle ? bytesToBase64Url(resp.userHandle) : undefined,
  };
}

export async function getWebAuthnUnlockProof(
  nonce: string,
  options: WebAuthnRequestOptions,
): Promise<UnlockProof> {
  const webauthn = await getWebAuthnAssertion(options);
  return { nonce, webauthn };
}
