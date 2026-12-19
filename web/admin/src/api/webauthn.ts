import type {
  UnlockProof,
  WebAuthnCreationOptions,
  WebAuthnRequestOptions,
} from './types';

export function base64UrlToBytes(input: string): Uint8Array {
  const padded = input.replace(/-/g, '+').replace(/_/g, '/');
  const padLen = (4 - (padded.length % 4)) % 4;
  const bin = atob(padded + '='.repeat(padLen));
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    bytes[i] = bin.charCodeAt(i);
  }
  return bytes;
}

export function bytesToBase64Url(buf: ArrayBuffer | Uint8Array): string {
  const bytes = buf instanceof Uint8Array ? buf : new Uint8Array(buf);
  let bin = '';
  for (let i = 0; i < bytes.length; i++) {
    bin += String.fromCharCode(bytes[i]);
  }
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '');
}

export function isWebAuthnSupported(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.PublicKeyCredential !== 'undefined' &&
    typeof navigator !== 'undefined' &&
    typeof navigator.credentials !== 'undefined'
  );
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

export async function getWebAuthnUnlockProof(
  nonce: string,
  options: WebAuthnRequestOptions,
): Promise<UnlockProof> {
  if (!isWebAuthnSupported()) {
    throw new Error('WebAuthn Passkeys are not supported in this browser context');
  }

  const publicKey: PublicKeyCredentialRequestOptions = {
    challenge: base64UrlToBytes(options.challenge) as BufferSource,
    rpId: options.rpId,
    userVerification: options.userVerification,
    timeout: options.timeout,
    allowCredentials: (options.allowCredentials || []).map((c) => ({
      type: c.type,
      id: base64UrlToBytes(c.id) as BufferSource,
      transports: c.transports as AuthenticatorTransport[] | undefined,
    })),
  };

  const assertion = (await navigator.credentials.get({ publicKey })) as PublicKeyCredential | null;
  if (!assertion) {
    throw new Error('Passkey verification was cancelled');
  }
  const resp = assertion.response as AuthenticatorAssertionResponse;

  return {
    nonce,
    webauthn: {
      credential_id: assertion.id || bytesToBase64Url(assertion.rawId),
      client_data_json: bytesToBase64Url(resp.clientDataJSON),
      authenticator_data: bytesToBase64Url(resp.authenticatorData),
      signature: bytesToBase64Url(resp.signature),
      user_handle: resp.userHandle ? bytesToBase64Url(resp.userHandle) : undefined,
    },
  };
}
