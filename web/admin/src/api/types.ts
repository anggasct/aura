export interface FieldProvenance {
  source: 'default' | 'yaml' | 'sqlite' | 'domain_table' | 'env';
  locked: boolean;
  pending_restart: boolean;
  tier: 1 | 2 | 3;
  mesh_scope: 'global' | 'node_local';
  node_override?: boolean;
}

export interface ConfigDocumentResponse {
  active_revision: number;
  global_revision: number;
  node_local_revision: number;
  config_mode: 'ui' | 'gitops_locked' | string;
  safe_mode: boolean;
  pending_restart: boolean;
  pending_restart_fields: string[];
  etag: string;
  config: Record<string, unknown>;
  provenance: Record<string, FieldProvenance>;
}

export interface FieldDiff {
  path: string;
  pointer: string;
  before?: unknown;
  after?: unknown;
  tier: number;
  biometric: string;
  reload: string;
}

export interface ValidationFieldError {
  path: string;
  message: string;
  code?: string;
}

export interface PatchPlan {
  valid: boolean;
  errors?: ValidationFieldError[];
  tier_required: number;
  tier3_fields?: string[];
  locked_fields?: string[];
  biometric_required: boolean;
  biometric_reasons?: string[];
  restart_required: boolean;
  restart_fields?: string[];
  affected_subsystems?: string[];
  canonical_patch_sha256: string;
  diff: FieldDiff[];
}

export interface WebAuthnCredentialDescriptor {
  type: 'public-key';
  id: string;
  transports?: string[];
}

export interface WebAuthnRequestOptions {
  challenge: string;
  rpId: string;
  userVerification: 'required' | 'preferred' | 'discouraged';
  timeout: number;
  allowCredentials?: WebAuthnCredentialDescriptor[];
}

export interface WebAuthnCreationOptions {
  rp: { id: string; name: string };
  user: { id: string; name: string; displayName: string };
  challenge: string;
  pubKeyCredParams: Array<{ type: 'public-key'; alg: number }>;
  authenticatorSelection: { userVerification: string; residentKey?: string };
  attestation: string;
  timeout: number;
  excludeCredentials?: WebAuthnCredentialDescriptor[];
}

export interface WebAuthnAssertion {
  credential_id: string;
  client_data_json: string;
  authenticator_data: string;
  signature: string;
  user_handle?: string;
}

export interface UnlockProof {
  nonce: string;
  sig_format?: string;
  signature?: string;
  webauthn?: WebAuthnAssertion;
}

export interface ConfigChallengeResponse {
  nonce: string;
  domain: string;
  device_id: string;
  action_kind: string;
  base_revision: number;
  payload_sha256: string;
  expires_at: string;
  webauthn_options?: WebAuthnRequestOptions;
}

export interface ConfigApplyResponse {
  revision: number;
  active_revision: number;
  global_revision: number;
  node_local_revision: number;
  tier_applied: number;
  restart_required: boolean;
  pending_restart: boolean;
  pending_restart_fields: string[];
  biometric_verified: boolean;
  reloaded_subsystems?: string[];
}

export interface ConfigRevision {
  revision: number;
  parent_revision: number;
  mesh_scope: 'global' | 'node_local';
  patch_json: string;
  snapshot_sha256: string;
  tier_applied: number;
  restart_required: boolean;
  biometric_verified: boolean;
  reason: string;
  actor_principal_id: string;
  actor_device_id: string;
  rollback_from_revision: number;
  hlc_ts?: string;
  owner_sig_alg?: string;
  owner_sig_b64?: string;
  created_at: string;
}

export interface SecretMeta {
  name: string;
  configured: boolean;
  fingerprint: string;
  key_version: number;
  mesh_scope: 'global' | 'node_local';
  updated_at: string;
  updated_by: string;
}

export interface TestConnectionResponse {
  ok: boolean;
  status?: number;
  latency_ms: number;
  message?: string;
}

export interface SetupStatusResponse {
  unclaimed: boolean;
  server_fingerprint?: string;
  public_base_url?: string;
}

export interface SetupClaimResponse {
  device_id: string;
  owner_id: string;
  bearer_token: string;
}

export interface WebAuthnCredentialInfo {
  credential_id: string;
  device_id: string;
  alg: number;
  aaguid: string;
  sign_count: number;
  transports: string[];
  created_at: string;
  last_used_at?: string;
}

export interface JsonSchemaNode {
  type?: string;
  description?: string;
  enum?: unknown[];
  properties?: Record<string, JsonSchemaNode>;
  additionalProperties?: JsonSchemaNode | boolean;
  items?: JsonSchemaNode;
  'x-aura-tier'?: number;
  'x-aura-reload'?: string;
  'x-aura-biometric'?: string;
  'x-aura-mesh-scope'?: string;
  'x-aura-group'?: string;
  'x-aura-widget'?: string;
  'x-aura-secret-ref'?: boolean;
}

export type NavScreen =
  | 'models'
  | 'personas'
  | 'secrets'
  | 'channels'
  | 'security'
  | 'broadcast'
  | 'advanced'
  | 'revisions';
