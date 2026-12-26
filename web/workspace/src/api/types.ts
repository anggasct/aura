export interface FieldProvenance {
  source: 'default' | 'yaml' | 'sqlite' | 'domain_table' | 'env';
  locked: boolean;
  pending_restart: boolean;
  tier: 1 | 2 | 3;
  mesh_scope: 'global' | 'node_local';
  node_override?: boolean;
}

export interface HostCapabilityStatus {
  id: string;
  label: string;
  description: string;
  category: 'web' | 'workspace' | 'advanced' | string;
  compiled: boolean;
  available: boolean;
  enabled: boolean;
  active: boolean;
  effectful: boolean;
  missing_dependency?: string;
  unavailable_reason?: string;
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
  host_capabilities?: HostCapabilityStatus[];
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

export type ApprovalResolveAction = 'approve' | 'reject' | 'allow_standing' | 'allow_scoped';

export interface ApprovalUnlockProof {
  nonce: string;
  sig_format?: string;
  signature_b64?: string;
  webauthn?: WebAuthnAssertion;
}

export interface ConfigUnlockProof {
  nonce: string;
  sig_format?: string;
  signature?: string;
  webauthn?: WebAuthnAssertion;
}

export type UnlockProof = ApprovalUnlockProof | ConfigUnlockProof;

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
  restarting?: boolean;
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
  discovery_supported?: boolean;
  discovery_note?: string;
  discovered_models?: DiscoveredModel[];
}

export interface DiscoverModelsRequest {
  provider?: string;
  protocol?: string;
  base_url?: string;
  credential_ref?: string;
  transient_credential?: string;
  allow_private_endpoint?: boolean;
  unlock_proof?: UnlockProof;
}

export interface DiscoveredModelCapabilities {
  streaming: boolean;
  tools: boolean;
  structured_output: boolean;
  vision: boolean;
  reasoning: boolean;
  tokenizer: string;
  egress_zone: string;
}

export interface DiscoveredModelPricing {
  micros_per_million_input_tokens: number;
  micros_per_million_output_tokens: number;
  micros_per_million_cache_tokens?: number;
  micros_per_million_cache_write_tokens?: number;
  micros_per_million_reasoning_tokens?: number;
}

export interface DiscoveredModel {
  id: string;
  display_name?: string;
  context_tokens?: number;
  max_output_tokens?: number;
  owned_by?: string;
  recommended_protocol?: string;
  capabilities?: DiscoveredModelCapabilities;
  pricing?: DiscoveredModelPricing;
  price_known?: boolean;
}

export interface DiscoverModelsResponse {
  ok: boolean;
  discovery_supported?: boolean;
  discovery_note?: string;
  models: DiscoveredModel[];
  latency_ms: number;
  status?: number;
  error?: string;
}

export type LegacyFileSecretStatus =
  | 'ready'
  | 'missing'
  | 'unreadable'
  | 'empty'
  | 'symlink_denied'
  | 'too_large'
  | 'locked_by_yaml'
  | 'locked_by_env'
  | string;

export interface LegacyFileSecretItem {
  source_id: string;
  display_path: string;
  basename: string;
  config_paths: string[];
  suggested_vault_name: string;
  already_in_vault: boolean;
  status: LegacyFileSecretStatus;
  file_fingerprint?: string;
  content_sha256?: string;
  source_layer: 'yaml' | 'sqlite' | 'env' | string;
  locked: boolean;
  test_kind?: string;
  test_provider?: string;
}

export interface LegacySecretsResponse {
  count: number;
  items: LegacyFileSecretItem[];
}

export interface SecretMigrateItemRequest {
  source_id: string;
  target_vault_name: string;
  mesh_scope: 'global' | 'node_local';
  expected_content_sha256: string;
}

export interface SecretMigrateRequest {
  base_revision: number;
  items: SecretMigrateItemRequest[];
  verify_connectivity?: boolean;
  unlock_proof: UnlockProof;
}

export interface SecretMigrateConnectivity {
  tested: boolean;
  ok: boolean;
  status?: number;
  latency_ms?: number;
  message?: string;
}

export interface SecretShredGuidance {
  display_path: string;
  linux_cmd: string;
  macos_cmd: string;
  cli_cmd: string;
  yaml_cleanup_required: boolean;
}

export interface SecretMigrateItemResult {
  source_id: string;
  target_vault_name: string;
  fingerprint: string;
  mesh_scope: 'global' | 'node_local' | string;
  config_paths: string[];
  connectivity?: SecretMigrateConnectivity;
  shred_guidance: SecretShredGuidance;
}

export interface SecretMigrateResponse {
  revision: number;
  active_revision: number;
  global_revision: number;
  node_local_revision: number;
  reloaded_subsystems?: string[];
  migrated: SecretMigrateItemResult[];
}

export type ClientErrorPlatform = 'web' | 'desktop' | 'android' | 'ios';

export type ClientErrorKind =
  | 'uncaught_exception'
  | 'render_crash'
  | 'api_error'
  | 'operation_error'
  | 'ws_error'
  | 'rust_panic';

export type ClientErrorSeverity = 'warn' | 'error' | 'fatal';

export type ClientErrorStatus = 'open' | 'resolved' | 'ignored';

export interface ClientErrorBreadcrumb {
  ts: string;
  category: string;
  message: string;
}

export interface ClientErrorReport {
  client_platform: ClientErrorPlatform;
  kind: ClientErrorKind;
  severity: ClientErrorSeverity;
  title: string;
  message: string;
  component?: string;
  error_code?: string;
  route_or_screen?: string;
  app_version?: string;
  os_version?: string;
  http_status?: number;
  operation_id?: string;
  stack_trace?: string;
  breadcrumbs?: ClientErrorBreadcrumb[];
  request_id?: string;
}

export interface PendingDesktopCrash {
  client_platform?: string;
  kind?: string;
  severity?: string;
  title: string;
  message: string;
  component?: string;
  app_version?: string;
  os_version?: string;
  stack_trace?: string;
  occurred_at?: string;
}

export interface ClientErrorIntakeResponse {
  accepted: number;
  deduplicated: number;
  group_ids: string[];
}

export interface ClientErrorGroupView {
  id: string;
  fingerprint: string;
  client_platform: ClientErrorPlatform;
  kind: ClientErrorKind;
  severity: ClientErrorSeverity;
  status: ClientErrorStatus;
  title: string;
  component?: string;
  error_code?: string;
  route_or_screen?: string;
  sample_message?: string;
  sample_stack?: string;
  sample_app_version?: string;
  occurrence_count: number;
  affected_devices: number;
  last_device_id?: string;
  limitation_entry_id?: string;
  first_seen_at: string;
  last_seen_at: string;
  resolved_at?: string;
  updated_at: string;
}

export interface ClientErrorEventView {
  id: string;
  group_id: string;
  device_id: string;
  client_platform: ClientErrorPlatform;
  app_version?: string;
  os_version?: string;
  route_or_screen?: string;
  kind: ClientErrorKind;
  severity: ClientErrorSeverity;
  error_code?: string;
  http_status?: number;
  operation_id?: string;
  message: string;
  stack_trace?: string;
  breadcrumbs?: ClientErrorBreadcrumb[];
  breadcrumbs_json?: string;
  request_id?: string;
  created_at: string;
}

export interface ClientErrorSummary {
  open_groups: number;
  fatal_groups_24h: number;
  events_24h: number;
  by_platform?: Record<string, number>;
  sentry_forwarding_enabled?: boolean;
}

export interface HealthFindingView {
  name?: string;
  component?: string;
  code?: string;
  status: 'ok' | 'degraded' | 'down' | string;
  message?: string;
  detail?: string;
}

export interface ClientErrorsListResponse {
  summary: ClientErrorSummary;
  health_findings?: HealthFindingView[];
  groups: ClientErrorGroupView[];
  next_cursor?: string;
}

export interface ClientErrorDetailResponse {
  group: ClientErrorGroupView;
  events: ClientErrorEventView[];
}

export interface ClientErrorWsEvent {
  action: 'recorded' | 'reopened' | 'status_changed' | 'deleted' | string;
  group_id: string;
  client_platform?: ClientErrorPlatform;
  kind?: ClientErrorKind;
  severity?: ClientErrorSeverity;
  status?: ClientErrorStatus;
  title?: string;
  occurrence_count?: number;
  open_groups_count?: number;
}

export interface SetupStatusResponse {
  unclaimed: boolean;
  server_fingerprint?: string;
  server_public_key_b64?: string;
  protocol_version?: number;
  listen_address?: string;
  public_base_url?: string;
}

export interface SetupClaimResponse {
  device_id: string;
  owner_id: string;
  credential: string;
  capabilities?: string[];
  server_fingerprint?: string;
  protocol_version?: number;
}

export interface SetupProgressResponse {
  needs_ai: boolean;
  owner_name: string;
  time_zone: string;
  approval_mode: string;
  config_file: string;
  locked: string[];
}

export type AILocalState = 'running' | 'installed' | 'absent';

export interface AILocalModel {
  id: string;
  size_bytes: number;
  tools: boolean;
  vision: boolean;
  context_max: number;
}

export interface AILocalResponse {
  state: AILocalState | string;
  recommended: string;
  models: AILocalModel[];
}

export type AICheckProblem =
  | ''
  | 'key_rejected'
  | 'no_credit'
  | 'busy'
  | 'unreachable'
  | 'bad_address'
  | 'address_not_allowed'
  | 'local_not_running'
  | 'local_no_model'
  | 'choose_model'
  | 'model_missing'
  | 'no_tools'
  | 'little_room'
  | 'no_answer'
  | 'provider_error';

export interface AICheckRequest {
  provider: string;
  protocol?: string;
  base_url?: string;
  api_key?: string;
  model?: string;
  give_more_room?: boolean;
  allow_private_endpoint?: boolean;
  unlock_proof?: UnlockProof;
}

export interface AICheckModelItem {
  id: string;
  display_name?: string;
  recommended: boolean;
  price_known: boolean;
}

export interface AICheckResponse {
  ok: boolean;
  problem: AICheckProblem | string;
  provider_message: string;
  model: string;
  models: AICheckModelItem[];
  reply: string;
  first_reply_ms: number;
  tools_ok: boolean;
  price_known: boolean;
  context_tokens: number;
  context_needed?: number;
  can_give_more_room?: boolean;
  local: boolean;
}

export interface SetupFinishRequest {
  provider: string;
  protocol?: string;
  base_url?: string;
  model: string;
  api_key?: string;
  allow_private_endpoint?: boolean;
  daily_limit_micros?: number;
  owner_name: string;
  time_zone: string;
  approval_mode: string;
  base_revision: number;
  unlock_proof?: UnlockProof;
}

export interface SetupFinishResponse {
  revision: number;
  model: string;
  restarting: boolean;
}

export interface DesktopDaemonStatus {
  state: string;
  runtime_mode?: string;
  device_role?: string;
  local_server_running: boolean;
  remote_exec_enabled?: boolean;
  pid?: number | null;
  bind_address?: string | null;
  workspace_root?: string | null;
  safe_mode?: boolean;
  crashes_in_window?: number;
}

export interface DesktopSetupLocalResult {
  device_id: string;
  owner_id: string;
  server_fingerprint: string;
  capabilities: string[];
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
  minimum?: number;
  maximum?: number;
  pattern?: string;
  properties?: Record<string, JsonSchemaNode>;
  additionalProperties?: JsonSchemaNode | boolean;
  items?: JsonSchemaNode;
  'x-aura-tier'?: number;
  'x-aura-reload'?: string;
  'x-aura-reload-tier'?: string;
  'x-aura-biometric'?: string;
  'x-aura-mesh-scope'?: string;
  'x-aura-group'?: string;
  'x-aura-widget'?: string;
  'x-aura-label'?: string;
  'x-aura-help'?: string;
  'x-aura-unit'?: string;
  'x-aura-order'?: number;
  'x-aura-secret-ref'?: boolean;
}

export interface MeshStatusSummary {
  enabled: boolean;
  role: string;
  node_name: string;
  is_leader: boolean;
  fencing_epoch: number;
  peer_count: number;
  remote_url?: string;
  pending_queue?: number;
}

export interface WebMeResponse {
  session_id?: string;
  device_id: string;
  owner_id: string;
  device_name: string;
  platform: string;
  capabilities: string[];
  csrf_token?: string;
  expires_at?: string;
  profile?: string;
  safe_mode?: boolean;
  passkey_enrolled?: boolean;
  stay?: boolean;
  browser_label?: string;
  client_ip_prefix?: string;
  mesh_status?: MeshStatusSummary;
}

export interface WebLoginOptionsResponse {
  initialized: boolean;
  fingerprint_possible: boolean;
  stay_days: number;
  max_days: number;
  server_time: string;
}

export interface WebDraftKeyResponse {
  key_b64: string;
  key_version: number;
}

export interface WebSessionResponse {
  session_id?: string;
  device_id: string;
  owner_id: string;
  device_name: string;
  platform: string;
  capabilities: string[];
  csrf_token: string;
  stay?: boolean;
  expires_at: string;
  passkey_enrolled?: boolean;
}

export interface WebQrLoginStartResponse {
  login_id: string;
  poll_token: string;
  qr_uri: string;
  verification_code: string;
  stay?: boolean;
  expires_at: string;
  expires_in_seconds?: number;
  server_time?: string;
}

export type WebQrLoginState =
  | 'pending'
  | 'approved'
  | 'claimed'
  | 'rejected'
  | 'cancelled'
  | 'expired';

export interface WebQrLoginStatusResponse {
  login_id: string;
  state: WebQrLoginState | string;
  expires_at?: string;
  expires_in_seconds?: number;
  server_time?: string;
  session?: WebSessionResponse;
}

export interface WebQrLoginCancelResponse {
  login_id: string;
  state: WebQrLoginState | string;
}

export interface WebCliLoginRedeemResponse {
  kind?: 'cli_session' | 'browser_pending' | string;
  session?: WebSessionResponse;
  login_id?: string;
  poll_token?: string;
  verification_code?: string;
  stay?: boolean;
  expires_at?: string;
  expires_in_seconds?: number;
  server_time?: string;
}

export interface WebBrowserLoginChallengeResponse {
  challenge: string;
  expires_at: string;
  expires_in_seconds: number;
  server_time: string;
  webauthn_options?: WebAuthnRequestOptions;
}

export interface WebBrowserLoginStartResponse {
  code_id: string;
  code: string;
  expires_at: string;
  expires_in_seconds: number;
  server_time: string;
}

export interface WebBrowserLoginPendingPayload {
  login_id: string;
  browser_label: string;
  where_kind: 'home' | 'outside' | 'unknown' | string;
  client_ip_prefix?: string;
  stay: boolean;
  choices: string[];
  expires_at: string;
  expires_in_seconds: number;
  server_time: string;
}

export interface SessionRevokedPayload {
  by_device_label?: string;
  revoked_at?: string;
}

export type WebLoginMethod = 'passkey' | 'qr' | 'cli' | 'pair' | 'browser';

export interface ActiveWebSessionItem {
  session_id: string;
  device_id: string;
  browser_label: string;
  client_ip_prefix: string;
  login_method: WebLoginMethod | string;
  stay?: boolean;
  passkey_enrolled: boolean;
  created_at: string;
  last_seen_at: string;
  expires_at: string;
  is_current: boolean;
}

export interface ListWebSessionsResponse {
  sessions: ActiveWebSessionItem[];
}

export interface RevokeWebSessionResponse {
  revoked: boolean;
  session_id: string;
}

export interface RevokeAllWebSessionsResponse {
  revoked_count: number;
  revoked_session_ids: string[];
}

export interface PairedAppDevicePushStatus {
  state: string;
  provider?: string;
  checked_at?: string;
  check_result?: string;
}

export interface PushTestResponse {
  delivery_id: string;
}

export interface DevicePushChangedPayload {
  device_id: string;
  state: string;
  provider?: string;
}

export interface PushResultPayload {
  device_id: string;
  delivery_id: string;
  result: string;
  after_ms: number;
}

export type PairingVia = 'relay' | 'address' | 'local';

export interface PairedAppDeviceItem {
  id: string;
  name: string;
  platform: string;
  via?: PairingVia | string;
  push?: PairedAppDevicePushStatus;
  capabilities: string;
  paired_at: string;
  last_seen_at: string;
  status: string;
}

export interface WebAuthLoginBeginResponse {
  challenge: string;
  rpId: string;
  userVerification: 'required' | 'preferred' | 'discouraged';
  timeout: number;
  allowCredentials?: WebAuthnCredentialDescriptor[];
  expires_at?: string;
}

export interface IdentityProofResponse {
  protocol_version?: number;
  fingerprint: string;
  public_key_ed25519: string;
  public_base_url: string;
  nonce: string;
  signature: string;
  relay_route_id?: string;
  relay_static_x25519_b64?: string;
  relay_binding_signature_b64?: string;
  server_version?: string;
  api_level?: number;
  min_client_version?: Record<string, string>;
  boot_id?: string;
}

export type ServerUpdateMode = 'systemd_binary' | 'desktop_sidecar' | 'container' | 'unsupported' | string;

export type ClientCompatStatus = 'ok' | 'unknown' | 'client_upgrade_required' | string;

export interface ClientCompatInfo {
  status: ClientCompatStatus;
  platform?: string;
  current_version?: string;
  min_version?: string;
  download_url: string;
}

export interface SystemCapabilitiesResponse {
  server_version: string;
  server_commit: string;
  server_built: string;
  server_profile: string;
  api_level: number;
  min_client_version: Record<string, string>;
  update_mode: ServerUpdateMode;
  update_supported: boolean;
  update_guidance: string;
  features: string[];
  client_compat: ClientCompatInfo;
}

export interface SystemUpdateBackupItem {
  version: string;
  commit?: string;
  sha256: string;
}

export interface SystemUpdateCheckResponse {
  update_mode: ServerUpdateMode;
  update_supported: boolean;
  update_guidance: string;
  current_version: string;
  current_commit: string;
  latest_version: string;
  latest_commit: string;
  target_tag: string;
  asset_name: string;
  sha256: string;
  release_notes: string;
  published_at?: string;
  update_available: boolean;
  signature_verified: boolean;
  rollback_available: boolean;
  rollback_target_version?: string;
  rollback_target_sha256?: string;
  available_backups?: SystemUpdateBackupItem[];
}

export type SystemUpdateAction = 'apply' | 'rollback';

export interface SystemUpdateChallengeRequest {
  action: SystemUpdateAction;
  target_version: string;
  sha256: string;
}

export interface SystemUpdateChallengeResponse {
  nonce: string;
  domain: string;
  device_id: string;
  action: SystemUpdateAction;
  target_version: string;
  target_sha256: string;
  expires_at: string;
  webauthn_options?: WebAuthnRequestOptions;
}

export interface SystemUpdateApplyRequest {
  target_version: string;
  target_tag?: string;
  sha256: string;
  channel?: 'stable' | 'preview';
  unlock_proof: ConfigUnlockProof;
}

export interface SystemUpdateRollbackRequest {
  target_version: string;
  sha256: string;
  unlock_proof: ConfigUnlockProof;
}

export interface SystemUpdateJobAcceptedResponse {
  job_id: string;
  action: SystemUpdateAction | string;
  state: SystemUpdatePhase;
  target_version: string;
  started_at: string;
}

export type SystemUpdatePhase =
  | 'idle'
  | 'downloading'
  | 'verifying'
  | 'backing_up'
  | 'swapping'
  | 'restarting'
  | 'verifying_ready'
  | 'succeeded'
  | 'rolled_back'
  | 'failed'
  | string;

export interface SystemUpdateStatusResponse {
  job_id?: string;
  action?: SystemUpdateAction | string;
  state: SystemUpdatePhase;
  previous_version?: string;
  target_version?: string;
  target_commit?: string;
  expected_version?: string;
  expected_commit?: string;
  backup_dir?: string;
  binary_backup_path?: string;
  progress_pct: number;
  failure_code?: string;
  failure_reason?: string;
  started_at?: string;
  updated_at?: string;
  completed_at?: string;
  notified_at?: string;
  rollback_available: boolean;
  rollback_target_version?: string;
  rollback_target_sha256?: string;
}

export interface SystemUpdateProgressPayload {
  job_id: string;
  action: SystemUpdateAction | string;
  state: SystemUpdatePhase;
  previous_version: string;
  target_version: string;
  progress_pct: number;
  message: string;
}

export interface SystemUpdateCompletedPayload {
  job_id: string;
  action: SystemUpdateAction | string;
  state: 'succeeded' | 'rolled_back' | 'failed' | string;
  previous_version: string;
  current_version: string;
  failure_code?: string;
  failure_reason?: string;
}

export interface PairRedeemResponse {
  request_id: string;
  poll_token: string;
  expires_at: string;
}

export interface PairStatusResponse {
  state: 'pending' | 'approved' | 'rejected' | 'expired' | string;
  device_id?: string;
  owner_id?: string;
  credential?: string;
  capabilities?: string[];
}

export interface AvatarSummary {
  preset_id: string;
  display_scope: string;
  accent_token: string;
  version: number;
}

export interface PersonaSummary {
  id: string;
  name: string;
  description?: string;
  instructions?: string;
  is_default: boolean;
  is_builtin?: boolean;
  is_customized?: boolean;
  enabled?: boolean;
  show_in_chat?: boolean;
  tools_inherited?: boolean;
  model_route?: string;
  audience?: string;
  budget_tokens?: number;
  tools?: string[];
  plugins?: string[];
  knowledge?: string[];
  principal_tools?: string[];
  public_tools?: string[];
  avatar?: AvatarSummary;
}

export interface CatalogToolEntry {
  name: string;
  label: string;
  description: string;
  category: string;
  category_label: string;
  risk: 'read' | 'effect' | 'destructive' | string;
  opt_in: boolean;
  owner_only: boolean;
  required_capabilities: string[];
  missing_capabilities: string[];
  available: boolean;
  allow_trusted: boolean;
  allow_public: boolean;
}

export interface CatalogPluginEntry {
  id: string;
  name: string;
  description: string;
  state: string;
  enabled: boolean;
  tools: string[];
}

export interface CatalogMCPServerEntry {
  name: string;
  entry: string;
  transport: string;
  trusted: boolean;
  tools: string[];
}

export interface CatalogKnowledgeCollectionEntry {
  id: string;
  name: string;
  trusted: boolean;
}

export interface PersonaCapabilitiesCatalog {
  tools: CatalogToolEntry[];
  plugins: CatalogPluginEntry[];
  mcp_servers: CatalogMCPServerEntry[];
  knowledge_collections: CatalogKnowledgeCollectionEntry[];
}

export interface PluginSecretRequirement {
  name: string;
  label: string;
  ref: string;
  vault_name: string;
  configured: boolean;
  secret: boolean;
  placeholder?: string;
  help_text?: string;
}

export interface PluginToolSummary {
  id: string;
  name: string;
  label: string;
  description: string;
  tier: 'read' | 'effect' | string;
}

export interface InstalledPluginItem {
  id: string;
  name: string;
  version: string;
  description: string;
  state: string;
  enabled: boolean;
  pending_approval: boolean;
  digest: string;
  auth_kind: string;
  auth_status: 'connected' | 'needs_login' | 'needs_credentials' | 'none' | 'error' | string;
  built_in?: boolean;
  manual_override?: boolean;
  account_label?: string;
  grant_status?: 'full' | 'partial' | string;
  missing_scopes?: string[];
  test_mode_suspected?: boolean;
  required_secrets: PluginSecretRequirement[];
  egress: string[];
  tools: PluginToolSummary[];
  enabled_personas: string[];
}

export interface InstalledMCPServerItem {
  name: string;
  entry: string;
  transport: string;
  target_summary: string;
  trust_state: string;
  trusted: boolean;
  pinned_tool_count: number;
  tools: string[];
  enabled_personas: string[];
}

export interface InstalledSkillItem {
  id: string;
  name: string;
  description: string;
  origin: string;
  state: string;
  enabled: boolean;
}

export interface MCPPresetEnvPlaceholder {
  key: string;
  label: string;
  vault_name: string;
  placeholder?: string;
  required: boolean;
}

export interface MCPPresetTemplate {
  name: string;
  transport: 'stdio' | 'streamable_http' | 'sse' | string;
  command?: string;
  args?: string[];
  url?: string;
  requires_local_runtime: boolean;
  env_placeholders?: MCPPresetEnvPlaceholder[];
}

export interface DiscoverPluginItem {
  id: string;
  kind: 'connector' | 'mcp_preset' | 'skill' | string;
  category: string;
  category_label: string;
  name: string;
  description: string;
  icon_key: string;
  auth_kind: string;
  install_source: string;
  registry_ref?: string;
  version?: string;
  installed: boolean;
  built_in?: boolean;
  available?: boolean;
  unavailable_reason?: string;
  requires_managed_node?: boolean;
  helper_runtime_mb?: number;
  unconfined?: boolean;
  unconfined_warning?: string;
  mcp_preset?: MCPPresetTemplate;
  required_secrets: PluginSecretRequirement[];
  egress: string[];
  tools_preview: string[];
}

export interface PluginRegistryStatus {
  enabled: boolean;
  reachable: boolean;
  error_hint?: string;
}

export interface PluginsCatalogResponse {
  installed: {
    plugins: InstalledPluginItem[];
    mcp_servers: InstalledMCPServerItem[];
    skills: InstalledSkillItem[];
  };
  discover: DiscoverPluginItem[];
  registry_status: PluginRegistryStatus;
  google_oauth_configured: boolean;
}

export interface PluginOAuthStartResponse {
  status: 'ready' | 'credentials_missing' | string;
  authorize_url?: string;
  state?: string;
  redirect_uri?: string;
  mode?: 'callback' | 'paste' | string;
  expires_at?: string;
  required_secrets?: PluginSecretRequirement[];
}

export interface PluginOAuthCompleteResponse {
  plugin_id: string;
  connected: boolean;
  reloaded: boolean;
  grant_status?: 'full' | 'partial' | string;
  missing_scopes?: string[];
  account_label?: string;
}

export interface AppConnectRequest {
  app_id: string;
  kind: 'builtin' | 'mcp_preset' | 'custom_mcp' | string;
  preset_id?: string;
  credentials?: Record<string, string>;
  initial_rules?: Record<string, string>;
  enable_personas?: string[];
  install_runtime?: boolean;
  use_builtin?: boolean;
  requested_scopes?: string[];
  unlock_proof?: UnlockProof;
}

export interface AppConnectResponse {
  app: AppsListResponse['apps'][number];
  oauth_start?: PluginOAuthStartResponse;
  state: {
    app_id: string;
    state: string;
    reason_code?: string;
    account_label?: string;
    grant_status?: string;
    granted_scopes: string[];
    missing_scopes?: string[];
    disabled_functions?: string[];
  };
}

export interface AppsListResponse {
  apps: Array<{
    id: string;
    kind: string;
    name: string;
    description: string;
    category: string;
    category_label: string;
    icon_key: string;
    auth_kind: string;
    installed: boolean;
    built_in: boolean;
    manual_override: boolean;
    available: boolean;
    unavailable_reason?: string;
    state: string;
    account_label?: string;
    egress_hosts: string[];
    required_secrets: PluginSecretRequirement[];
    enabled_personas: string[];
    tools_preview: string[];
  }>;
  presets: Array<{
    id: string;
    name: string;
    description: string;
    category: string;
    category_label: string;
    icon_key: string;
    transport: string;
    auth_kind: string;
    url?: string;
    installed: boolean;
    available: boolean;
    unavailable_reason?: string;
    requires_managed_node: boolean;
    helper_runtime_mb?: number;
    unconfined: boolean;
    unconfined_warning?: string;
    egress_hosts: string[];
    secrets: MCPPresetEnvPlaceholder[];
    tools_preview: string[];
  }>;
  host: {
    os: string;
    arch: string;
    linux_sandbox: boolean;
    browser_linux: boolean;
    managed_node_supported: boolean;
  };
}

export type DeliveryMode = 'queue' | 'steer' | 'interrupt';

export type DeviceRole = 'companion' | 'executor' | 'standalone';

export type SandboxPosture = 'linux_landlock' | 'host_os_core';

export type ProjectHostKind = 'none' | 'station' | 'node';

export type ProjectFolderLocation = 'station' | 'node';

export type ProjectColor = '' | 'cobalt' | 'emerald' | 'amber' | 'violet' | 'rose' | 'slate';

export type ProjectIcon = '' | 'folder' | 'code' | 'terminal' | 'globe' | 'cpu' | 'book' | 'layers';

export interface ProjectFolderView {
  id: string;
  alias: string;
  location: ProjectFolderLocation;
  device_id?: string;
  root_path?: string;
  workspace_alias?: string;
  read_only: boolean;
  is_primary: boolean;
  sandbox_posture: SandboxPosture;
  online: boolean;
  manifest_drift: boolean;
  sort_order: number;
  created_at: string;
  updated_at: string;
}

export type ApprovalModeValue = 'strict' | 'auto_safe' | 'bypass';
export type SandboxModeValue = 'enforce' | 'none';
export type SecurityModeSource = 'session' | 'project' | 'override' | 'config' | string;

export interface SecurityStatusResponse {
  approval_mode: ApprovalModeValue | string;
  approval_source: SecurityModeSource;
  configured_approval_mode?: ApprovalModeValue | string;
  sandbox_mode: SandboxModeValue | string;
  sandbox_source: SecurityModeSource;
  configured_sandbox_mode?: SandboxModeValue | string;
  sandbox_expires_at?: string;
  updated_at?: string;
  updated_by?: string;
}

export interface ProjectView {
  id: string;
  slug: string;
  name: string;
  instructions: string;
  default_persona_id?: string;
  default_model_route?: string;
  default_approval_mode?: ApprovalModeValue | '';
  default_sandbox_mode?: SandboxModeValue | '';
  color: ProjectColor;
  icon: ProjectIcon;
  pinned: boolean;
  archived: boolean;
  host_kind: ProjectHostKind;
  device_id?: string;
  device_name?: string;
  online: boolean;
  manifest_drift: boolean;
  folders: ProjectFolderView[];
  session_count: number;
  last_session_at?: string;
  created_at: string;
  updated_at: string;
}

export interface ListProjectsResponse {
  projects: ProjectView[];
  general_session_count: number;
}

export type StationGrantAction = 'create_project' | 'add_folder' | 'update_folder';

export interface StationGrantFolderTarget {
  root_path: string;
  read_only?: boolean;
}

export interface StationGrantChallengeRequest {
  action: StationGrantAction;
  project_id?: string;
  folder_id?: string;
  folders?: StationGrantFolderTarget[];
}

export interface StationGrantChallengeResponse {
  request_digest: string;
  preview_digest: string;
  unlock_challenge: OperationUnlockChallenge;
}

export interface ValidatePathResponse {
  valid: boolean;
  canonical_path?: string;
  suggested_alias?: string;
  suggested_name?: string;
  suggested_slug?: string;
  is_git_repo: boolean;
  sandbox_posture?: SandboxPosture;
  request_digest?: string;
  root_digest_sha256?: string;
  unlock_challenge?: OperationChallenge;
  error_code?: string;
  reason?: string;
}

export interface ProjectFolderInput {
  alias?: string;
  location: ProjectFolderLocation;
  root_path?: string;
  device_id?: string;
  workspace_alias?: string;
  read_only?: boolean;
  is_primary?: boolean;
}

export interface AddFolderInput extends ProjectFolderInput {
  request_digest?: string;
  preview_digest?: string;
  unlock_proof?: UnlockProof;
}

export interface CreateProjectInput {
  name: string;
  slug?: string;
  instructions?: string;
  default_persona_id?: string;
  default_model_route?: string;
  default_approval_mode?: ApprovalModeValue | '';
  default_sandbox_mode?: SandboxModeValue | '';
  color?: ProjectColor;
  icon?: ProjectIcon;
  pinned?: boolean;
  folders?: ProjectFolderInput[];
  request_digest?: string;
  preview_digest?: string;
  unlock_proof?: UnlockProof;
}

export interface UpdateProjectInput {
  name?: string;
  slug?: string;
  instructions?: string;
  default_persona_id?: string;
  default_model_route?: string;
  default_approval_mode?: ApprovalModeValue | '';
  default_sandbox_mode?: SandboxModeValue | '';
  color?: ProjectColor;
  icon?: ProjectIcon;
  pinned?: boolean;
}

export interface UpdateFolderInput {
  alias?: string;
  root_path?: string;
  read_only?: boolean;
  is_primary?: boolean;
  sort_order?: number;
  request_digest?: string;
  preview_digest?: string;
  unlock_proof?: UnlockProof;
}

export interface ProjectChangedPayload {
  action: 'created' | 'updated' | 'archived' | 'deleted' | 'folders_changed';
  project_id: string;
  project?: ProjectView;
}

export interface NodeWorkspaceInfo {
  workspace_alias: string;
  label: string;
  root_path: string;
  read_only: boolean;
  sandbox_posture: SandboxPosture;
  owner_enabled: boolean;
  manifest_sha256?: string;
}

export interface NodeTarget {
  device_id: string;
  name: string;
  device_role: DeviceRole;
  os_platform: string;
  online: boolean;
  remote_exec_enabled: boolean;
  panic_halted: boolean;
  sandbox_posture: SandboxPosture;
  manifest_drift?: boolean;
  last_heartbeat_at?: string;
  mesh_node_id?: string;
  mesh_status?: string;
  approved_capabilities?: string[];
  workspaces: NodeWorkspaceInfo[];
}

export interface PairCodeRequest {
  for?: 'phone' | '';
  requested_role: DeviceRole;
  include_mesh?: boolean;
  suggested_name?: string;
}

export type PairTransportMode = 'direct' | 'relay' | 'hybrid';

export interface PairCodeResponse {
  code_id?: string;
  code: string;
  link?: string;
  uri: string;
  phone_ready?: boolean;
  cli_command: string;
  requested_role: DeviceRole;
  include_mesh: boolean;
  fingerprint: string;
  expires_at: string;
  relay_url?: string;
  relay_route_id?: string;
  transport_mode?: PairTransportMode;
}

export type RelayConnectionState = 'connected' | 'reconnecting' | 'paused' | 'disabled';

export type RelayMode = 'off' | 'official' | 'custom' | 'address';

export interface RelayStatusResponse {
  enabled: boolean;
  mode?: RelayMode | string;
  official_url?: string;
  state: RelayConnectionState;
  relay_url?: string;
  route_id?: string;
  active_clients: number;
  last_connected_at?: string;
  last_error?: string;
}

export type RelayCheckAddressResult = 'ok' | 'no_answer' | 'other_server' | 'private';

export interface RelayCheckAddressResponse {
  result: RelayCheckAddressResult | string;
}

export interface RelayEnableRequest {
  mode: 'official' | 'custom' | 'address';
  url?: string;
  address?: string;
  base_revision: number;
  unlock_proof?: UnlockProof;
}

export interface RelayDisconnectResponse {
  disconnected: boolean;
  state: RelayConnectionState;
  closed_sessions: number;
}

export interface RelayReconnectResponse {
  reconnecting: boolean;
  state: RelayConnectionState;
}

export interface NodePresenceChangedPayload {
  device_id: string;
  name?: string;
  device_role?: DeviceRole;
  os_platform?: string;
  online: boolean;
  remote_exec_enabled?: boolean;
  panic_halted?: boolean;
  sandbox_posture?: SandboxPosture;
  manifest_drift?: boolean;
  workspaces?: NodeWorkspaceInfo[];
}

export interface DesktopWorkspaceEntry {
  alias: string;
  path: string;
  read_only: boolean;
  label: string;
}

export interface DesktopDeviceRoleSnapshot {
  profile_id: string;
  device_role: 'companion' | 'executor_node' | 'standalone_mesh';
  remote_exec_enabled: boolean;
  workspaces: DesktopWorkspaceEntry[];
  primary_station_url?: string;
  sandbox_posture: SandboxPosture;
  mesh_standby_enforced: boolean;
}

export interface SessionListItem {
  id: string;
  agent_id: string;
  origin: string;
  title?: string;
  title_locked?: boolean;
  preview?: string;
  event_count?: number;
  created_at: string;
  updated_at: string;
  delivery_mode: DeliveryMode;
  delivery_mode_override?: DeliveryMode | '';
  project_id?: string | null;
  project_slug?: string;
  project_name?: string;
  project_host_kind?: ProjectHostKind;
  project_folder_count?: number;
  approval_mode?: ApprovalModeValue | string;
  approval_source?: SecurityModeSource;
  approval_mode_override?: ApprovalModeValue | '';
  sandbox_mode?: SandboxModeValue | string;
  sandbox_source?: SecurityModeSource;
  sandbox_mode_override?: SandboxModeValue | '';
  sandbox_expires_at?: string;
  tainted?: boolean;
  needs_you?: number;
  team?: SessionTeamCounts;
}

export interface SessionPatchResponse {
  session_id: string;
  project_id: string | null;
  approval_mode?: ApprovalModeValue | string;
  approval_source?: SecurityModeSource;
  approval_mode_override?: ApprovalModeValue | '';
  sandbox_mode?: SandboxModeValue | string;
  sandbox_source?: SecurityModeSource;
  sandbox_mode_override?: SandboxModeValue | '';
  sandbox_expires_at?: string;
  tainted?: boolean;
  needs_you?: number;
  team?: SessionTeamCounts;
}

export interface SessionEvent {
  ID?: string;
  SessionID?: string;
  Sequence?: number;
  TurnID?: string;
  Author?: string;
  Kind?: string;
  Payload?: Record<string, unknown>;
  CreatedAt?: string;
  sequence?: number;
  session_id?: string;
  turn_id?: string;
  kind?: string;
  role?: string;
  text?: string;
  tool_name?: string;
  tool_call_id?: string;
  is_error?: boolean;
  payload?: Record<string, unknown>;
  created_at?: string;
}

export interface SessionEventsPage {
  session_id: string;
  events: SessionEvent[];
  has_more_before: boolean;
  oldest_seq: number;
  latest_seq: number;
}

export interface SendMessageAbout {
  inbox_update?: string;
  automation?: string;
}

export interface AskAboutContext {
  about: SendMessageAbout;
  title: string;
  preview?: string;
  outside?: boolean;
}

export interface SendMessageRequest {
  text: string;
  attachment_ids?: string[];
  tier_hint?: '' | 'fast' | 'deep';
  effort_hint?: '' | 'off' | 'low' | 'medium' | 'high' | 'max';
  skill?: string;
  project_id?: string;
  about?: SendMessageAbout;
}

export interface SendMessageResponse {
  kind: 'turn' | 'command' | 'command_async' | 'operation_async' | string;
  turn_id?: string;
  session_id: string;
  state?: string;
  steered?: boolean;
  steer_id?: string;
  command_id?: string;
  command?: string;
  operation_id?: string;
  lines?: string[];
  diagnostic?: boolean;
  switch_session_id?: string;
  confirmation_required?: boolean;
  unlock_required?: boolean;
  request_digest?: string;
  preview_digest?: string;
  operation_input?: unknown;
  data?: Record<string, unknown>;
}

export interface CatalogCommand {
  name: string;
  usage?: string;
  summary: string;
  turn_starting: boolean;
}

export interface OperationChatItem {
  id: string;
  name: string;
  summary: string;
  usage?: string;
  risk?: string;
}

export interface OperationChatGroup {
  name: string;
  summary?: string;
  operations?: OperationChatItem[];
}

export interface CommandCatalogResponse {
  commands: CatalogCommand[];
  groups: OperationChatGroup[];
}

export interface AttachmentUploadResponse {
  session_id?: string;
  upload_key?: string;
  sha256?: string;
  kind?: string;
  primary_artifact_id: string;
  companion_artifact_ids?: string[];
  filename?: string;
  media_type?: string;
  size_bytes?: number;
}

export interface PairingApprovalMesh {
  node_id: string;
  mesh_role: string;
  sig_alg: string;
  sig_key_prefix: string;
  kem_alg: string;
  kem_key_prefix: string;
  leader_notice: string;
}

export interface PairingApprovalPayload {
  code_id: string;
  device_name: string;
  platform: string;
  role: string;
  role_label?: string;
  match_number: string;
  via: 'relay' | 'address' | 'local' | string;
  abilities: string[];
  mesh?: PairingApprovalMesh;
}

export interface ApprovalAsk {
  title: string;
  detail: string;
  more?: string;
  says?: string;
  from?: string;
  outside?: boolean;
  every?: string;
  detail_truncated?: boolean;
}

export interface ApprovalCard {
  token_id: string;
  approval_id: string;
  kind: string;
  risk_class: string;
  fresh_approval: boolean;
  unlock_required: boolean;
  session_id: string;
  turn_id: string;
  tool_name: string;
  tool_version: string;
  arguments_digest: string;
  preview_digest?: string;
  card_text: string;
  full_arguments?: string;
  full_view_required?: boolean;
  ask?: ApprovalAsk;
  reason_code?: string;
  taint_source?: string;
  standing_allowed: boolean;
  scoped_grant_label?: string;
  state: string;
  decision?: string;
  resolved_surface?: string;
  resolved_device_label?: string;
  target_device_id?: string;
  target_device_name?: string;
  target_os_platform?: string;
  workspace_alias?: string;
  workspace_root_path?: string;
  sandbox_posture?: SandboxPosture;
  requested_role?: DeviceRole;
  mesh_node_id?: string;
  mesh_role?: string;
  mesh_sig_fingerprint?: string;
  mesh_kem_fingerprint?: string;
  pairing?: PairingApprovalPayload;
  reviewer_assessment?: {
    signal?: string;
    summary?: string;
    matched_rule_ids?: string[];
  };
  created_at: string;
  expires_at: string;
}

export interface ApprovalChallengeResponse {
  token_id: string;
  device_id: string;
  nonce: string;
  arguments_digest: string;
  preview_digest?: string;
  expires_at: string;
  webauthn_options?: WebAuthnRequestOptions;
}

export interface ClarificationOption {
  label: string;
  value?: string;
  description?: string;
  recommended?: boolean;
}

export interface ClarificationQuestion {
  id?: string;
  prompt?: string;
  question?: string;
  context?: string;
  multi_select?: boolean;
  options?: Array<ClarificationOption | string>;
  allow_other?: boolean;
}

export interface ClarificationAnswerInput {
  id: string;
  prompt: string;
  selected: string[];
  other_text?: string;
}

export interface ClarificationItem {
  kind?: 'durable' | 'staff' | string;
  token_id: string;
  clarification_id: string;
  session_id: string;
  parent_session_id?: string;
  turn_id?: string;
  child_id?: string;
  specialist_id?: string;
  specialist_name?: string;
  questions: ClarificationQuestion[];
  draft_answers?: Record<string, unknown>;
  current_index: number;
  awaiting_free_text: boolean;
  state: string;
  created_at: string;
  expires_at: string;
}

export interface RunStep {
  position: number;
  title: string;
  status: 'pending' | 'in_progress' | 'done' | 'skipped' | 'failed';
  owner_worker?: string;
  updated_at: string;
}

export interface WorkerSummary {
  name: string;
  role: 'specialist' | 'verifier' | string;
  child_id: string;
  child_session_id?: string;
  agent_id: string;
  state: string;
  tainted: boolean;
  tokens_used: number;
  cost_micros: number;
  workspace_root?: string;
  worktree_branch?: string;
  error_code?: string;
  error_message?: string;
  failed_tool?: string;
  updated_at: string;
}

export interface VerificationFinding {
  severity: 'P0' | 'P1' | 'P2' | string;
  location?: string;
  issue: string;
  suggestion?: string;
}

export interface VerificationVerdict {
  round: number;
  status: string;
  summary: string;
  findings?: VerificationFinding[];
  verifier_id?: string;
  completed_at?: string;
}

export interface WorktreeSummary {
  branch: string;
  commits_ahead: number;
  dirty: boolean;
  harvest_state?: string;
}

export interface ActivityRunItem {
  kind: 'center' | 'staff' | 'child' | string;
  id: string;
  child_session_id?: string;
  parent_session_id?: string;
  parent_turn_id?: string;
  parent_run_id?: string;
  agent_id?: string;
  name?: string;
  title?: string;
  task_summary?: string;
  state: string;
  focus?: string;
  focus_tool?: string;
  background: boolean;
  tokens_used: number;
  budget_tokens?: number;
  cost_micros: number;
  tainted: boolean;
  error_code?: string;
  error_message?: string;
  failed_tool?: string;
  steps?: RunStep[];
  workers?: WorkerSummary[];
  verification?: VerificationVerdict;
  pending_action?: { kind: string; action_id: string; summary: string; expires_at?: string };
  worktree_summary?: WorktreeSummary;
  created_at: string;
  updated_at: string;
  completed_at?: string;
}

export interface StaffClarificationItem {
  token_id: string;
  child_id: string;
  parent_session_id?: string;
  specialist_id: string;
  specialist_name: string;
  question: string;
  context_summary?: string;
  state: string;
  created_at: string;
  expires_at: string;
}

export interface ActivityRunsResponse {
  generated_at: string;
  runs: ActivityRunItem[];
  pending_staff_clarifications: StaffClarificationItem[];
}

export interface ActivityTraceEvent {
  sequence: number;
  kind: string;
  phase?: string;
  tool_name?: string;
  is_error?: boolean;
  summary: string;
  untrusted?: boolean;
  created_at: string;
}

export interface BoardMessage {
  run_id: string;
  seq: number;
  sender_role: string;
  sender_name: string;
  mentions?: string[];
  body: string;
  tainted: boolean;
  taint_source?: string;
  created_at: string;
}

export interface ActivityTraceResponse {
  kind: string;
  id: string;
  child_session_id?: string;
  parent_session_id?: string;
  state: string;
  error_code?: string;
  error_message?: string;
  failed_tool?: string;
  worktree_summary?: WorktreeSummary;
  events: ActivityTraceEvent[];
  board_messages?: BoardMessage[];
}

export interface A2UISelectOption {
  value: string;
  label: string;
}

export interface A2UIChartPoint {
  label: string;
  value: number;
}

export interface A2UIChartSeries {
  name: string;
  points: A2UIChartPoint[];
}

export interface A2UINode {
  type: 'container' | 'text' | 'badge' | 'table' | 'chart' | 'form' | 'input' | 'action_button';
  id?: string;
  title?: string;
  direction?: 'vertical' | 'horizontal' | string;
  text?: string;
  markdown?: string;
  label?: string;
  tone?: 'neutral' | 'ok' | 'warn' | 'danger' | '';
  caption?: string;
  headers?: string[];
  rows?: string[][];
  sortable?: boolean;
  filterable?: boolean;
  chart_type?: 'bar' | 'line' | 'pie';
  series?: A2UIChartSeries[];
  action_id?: string;
  submit_label?: string;
  operation_id?: string;
  name?: string;
  input_kind?: 'text' | 'number' | 'date' | 'toggle' | 'select' | 'slider';
  placeholder?: string;
  default_value?: unknown;
  required?: boolean;
  min?: number;
  max?: number;
  step?: number;
  options?: A2UISelectOption[];
  style?: 'primary' | 'secondary' | 'danger' | '';
  prompt?: string;
  children?: A2UINode[];
}

export interface A2UIBlueprint {
  schema_version: 'a2ui.v1' | string;
  root?: A2UINode;
  nodes?: A2UINode[];
}

export interface MCPAppDescriptor {
  server: string;
  resource_uri: string;
  html: string;
  sandbox: string;
  csp: string;
  csp_nonce: string;
  bridge_nonce: string;
  allowed_actions?: string[];
}

export type CanvasTone = '' | 'neutral' | 'ok' | 'warn' | 'danger';
export type CanvasButtonStyle = '' | 'primary' | 'secondary' | 'danger';
export type CanvasChecklistItemStatus = '' | 'todo' | 'running' | 'done' | 'blocked';

export interface CanvasMetricItem {
  label: string;
  value: string;
  delta?: string;
  tone?: CanvasTone;
}

export interface CanvasChecklistItem {
  id: string;
  label: string;
  checked: boolean;
  status?: CanvasChecklistItemStatus;
  detail?: string;
}

export interface CanvasKeyValueRow {
  key: string;
  value: string;
  mono?: boolean;
  tone?: CanvasTone;
}

export interface CanvasActionButton {
  id: string;
  label: string;
  style?: CanvasButtonStyle;
  action_type: 'prompt' | 'open_url' | 'dismiss';
  prompt?: string;
  url?: string;
}

export type CanvasComponent =
  | { type: 'metric_row'; items: CanvasMetricItem[] }
  | {
      type: 'progress';
      label: string;
      current?: number;
      total?: number;
      percent?: number;
      indeterminate?: boolean;
      detail?: string;
      tone?: CanvasTone;
    }
  | {
      type: 'checklist';
      id: string;
      title?: string;
      interactive?: boolean;
      items: CanvasChecklistItem[];
    }
  | { type: 'key_value'; rows: CanvasKeyValueRow[] }
  | { type: 'table'; caption?: string; headers: string[]; rows: string[][] }
  | { type: 'callout'; title?: string; body: string; tone?: CanvasTone }
  | { type: 'text'; markdown: string }
  | { type: 'divider' }
  | { type: 'actions'; buttons: CanvasActionButton[] };

export interface CanvasPanel {
  id: string;
  owner_id?: string;
  session_id?: string;
  agent_id?: string;
  schema_version: 'legacy' | 'a2ui.v1' | 'mcp_app.v1' | string;
  kind?: string;
  title: string;
  subtitle?: string;
  status: string;
  pinned?: boolean;
  tainted?: boolean;
  mcp_server?: string;
  resource_uri?: string;
  version: number;
  components?: CanvasComponent[];
  blueprint?: A2UIBlueprint;
  mcp_app?: MCPAppDescriptor;
  created_at?: string;
  updated_at?: string;
}

export interface CanvasActionInput {
  action_type: 'toggle_checklist' | 'prompt' | 'dismiss' | string;
  checklist_id?: string;
  item_id?: string;
  checked?: boolean;
  button_id?: string;
  session_id?: string;
}

export interface CanvasInteractInput {
  panel_version: number;
  action_id: string;
  payload?: Record<string, unknown>;
  session_id?: string;
  idempotency_key?: string;
  bridge_nonce?: string;
  operation_id?: string;
}

export interface CanvasInteractResponse {
  interaction_id: string;
  panel: CanvasPanel;
  panel_version: number;
  action_id: string;
  submitted_turn: boolean;
  session_id: string;
  tainted: boolean;
  taint_source?: string;
  unlock_required?: boolean;
  operation_id?: string;
  operation_input?: Record<string, unknown>;
  operation_result?: unknown;
  created_at: string;
}

export interface WorkspaceTreeEntry {
  name: string;
  path: string;
  kind: 'file' | 'dir';
  size_bytes?: number;
  modified_at?: string;
}

export interface WorkspaceTreeResponse {
  root_label: string;
  path: string;
  entries: WorkspaceTreeEntry[];
  truncated: boolean;
}

export interface WorkspaceFileResponse {
  path: string;
  content?: string;
  size_bytes: number;
  truncated?: boolean;
  binary?: boolean;
  mime_hint?: string;
  redacted?: boolean;
}

export interface WorkspaceDiffFile {
  path: string;
  additions: number;
  deletions: number;
}

export interface WorkspaceDiffResponse {
  diff: string;
  truncated?: boolean;
  redacted?: boolean;
  files?: WorkspaceDiffFile[];
}

export interface WorkspaceCheckpoint {
  id: string;
  kind: string;
  turn_seq?: number;
  label?: string;
  files_changed?: number;
  diff_stat?: string;
  project_id?: string;
  folder_id?: string;
  folder_alias?: string;
  created_at: string;
}

export interface OperationChallenge {
  operation_id: string;
  device_id: string;
  nonce: string;
  request_digest: string;
  preview_digest: string;
  expires_at: string;
  webauthn_options?: WebAuthnRequestOptions;
}

export type OperationUnlockChallenge = OperationChallenge;

export interface OperationPreviewResponse {
  operation_id: string;
  request_digest: string;
  preview_digest: string;
  lines: string[];
  empty: boolean;
  unlock_required: boolean;
  risk: string;
  summary: string;
  input: unknown;
  unlock_challenge?: OperationChallenge;
  webauthn_options?: WebAuthnRequestOptions;
}

export interface OperationExecuteResponse {
  kind: string;
  operation_id: string;
  data?: unknown;
  lines: string[];
  untrusted_output: boolean;
  request_digest: string;
  performed: boolean;
}

export type HubStream =
  | 'chat'
  | 'approval'
  | 'canvas'
  | 'node'
  | 'desktop'
  | 'audio'
  | 'meeting'
  | 'activity'
  | 'system';

export interface HubFrame<T = Record<string, unknown>> {
  ws_seq?: number;
  hub_epoch?: string;
  stream: HubStream | string;
  type: string;
  session_id?: string;
  session_seq?: number;
  turn_id?: string;
  payload?: T;
}

export interface DesktopProfile {
  id: string;
  name: string;
  mode: 'local' | 'remote' | 'hybrid';
  base_url: string;
  workspace_path?: string;
  mesh_remote_url?: string;
  containment_profile?: string;
  device_role?: 'companion' | 'executor_node' | 'standalone_mesh';
  remote_exec_enabled?: boolean;
  workspaces?: DesktopWorkspaceEntry[];
  primary_station_url?: string;
}

export type AstralPermissionKind = 'screen_recording' | 'accessibility' | 'input_monitoring';

export interface AstralPermissionStep {
  permission: AstralPermissionKind | string;
  title: string;
  description: string;
  granted: boolean;
  settings_target: string;
}

export interface AstralPermissionStatus {
  os: string;
  accessibility_granted: boolean;
  screen_recording_granted: boolean;
  input_monitoring_granted: boolean;
  screen_unlocked: boolean;
  overlay_exclusion_supported: boolean;
  physical_mouse_hook_supported: boolean;
  remediation_steps: AstralPermissionStep[];
}

export interface AstralRunningApp {
  app_id: string;
  display_name: string;
}

export interface AstralOverlayExclusionResult {
  os: string;
  overlay_exclusion_supported: boolean;
  overlay_excluded: boolean;
  physical_mouse_hook_supported: boolean;
  detail: string;
}

export interface AstralFocusApprovalEvent {
  session_id: string;
  action: string;
  approval_id?: string;
}

export interface DesktopPolicyUpdateRequest {
  allowed_apps: string[];
  sensitive_apps?: string[];
  builtin_denylist_enabled?: boolean;
  manifest_sha256?: string;
  require_screen_unlocked?: boolean;
  panic_hotkey?: string;
}

export interface DesktopPolicyPendingResponse {
  state?: string;
  device_id?: string;
  allowed_apps?: string[];
  sensitive_apps?: string[];
  builtin_denylist_enabled?: boolean;
  owner_enabled?: boolean;
  approval_id?: string;
  token_id?: string;
  expires_at?: string;
}

export type AstralGroundingPreset = 'cloud_live' | 'hybrid_turbo' | 'local_only';

export interface AstralDiscoveredModel {
  id: string;
  label: string;
  vision_capable: boolean;
}

export interface AstralGrounderProbeRequest {
  endpoint_url: string;
  allow_lan_local_http: boolean;
  api_key_ref?: string;
}

export interface AstralGrounderProbeResponse {
  reachable: boolean;
  latency_ms: number;
  discovered_models: AstralDiscoveredModel[];
  egress_zone: string;
}

export interface AstralProfileResponse {
  transport: 'gemini_live' | 'openai_realtime' | 'cascade' | 'unavailable';
  voice_mode: 'full_duplex' | 'cascade' | 'text_only';
  vision_mode: 'native_live' | 'on_demand' | 'adaptive_keyframe' | 'disabled';
  display_label: string;
  zero_gpu_ready: boolean;
  remediation?: string;
}

export interface DesktopSessionModeResponse {
  session_id: string;
  mode?: 'guide' | 'copilot' | 'background';
  state?: string;
  approval_token_id?: string;
  requested_mode?: 'guide' | 'copilot' | 'background';
}

export type WorkspaceNav = 'chat' | 'team' | 'agents' | 'plugins' | 'canvas' | 'inbox' | 'ops' | 'settings';

export type SettingsSection =
  | 'appearance'
  | 'aura_astral'
  | 'remote_access'
  | 'projects'
  | 'models'
  | 'personas'
  | 'memory'
  | 'channels'
  | 'voice_media'
  | 'tools_extensions'
  | 'proactive_broadcast'
  | 'secrets'
  | 'security_reviewer'
  | 'fiduciary_privacy'
  | 'self_improvement'
  | 'sessions_devices'
  | 'nodes'
  | 'mesh_sync'
  | 'operations_runtime'
  | 'all_settings'
  | 'revisions';

export type InboxKind =
  | 'permission'
  | 'device'
  | 'guest_pairing'
  | 'purchase'
  | 'question'
  | 'visitor'
  | 'team_limit'
  | 'workflow'
  | 'goal'
  | 'improvement'
  | 'unsure'
  | 'automation'
  | 'meeting_expiring'
  | 'update';

export type InboxGroup = 'waits' | 'decide' | 'problem' | 'update';
export type InboxView = 'needs' | 'done' | 'updates';

export interface InboxQuestionOption {
  label: string;
  description?: string;
}

export interface InboxQuestionStep {
  id?: string;
  header?: string;
  prompt: string;
  options?: InboxQuestionOption[];
  multi_select?: boolean;
  allow_free_text?: boolean;
  recommended_index?: number;
}

export interface InboxQuestionDetail {
  kind: 'turn' | 'staff' | string;
  token_id: string;
  prompt: string;
  questions?: InboxQuestionStep[];
  role?: string;
  delegation_id?: string;
  group_id?: string;
  answer?: string;
  timed_out?: boolean;
  delivery_status?: string;
}

export interface InboxVisitorDetail {
  session_id: string;
  channel?: string;
  account?: string;
  principal_id?: string;
  reason?: string;
  reply_channel_id?: string;
  reply_thread_id?: string;
}

export interface InboxTeamLimitDetail {
  group_id: string;
  title?: string;
  goal?: string;
  spent_micros?: number;
  budget_micros?: number;
  reason?: string;
  extend_prompt?: string;
  spent_usd?: number;
  cap_usd?: number;
}

export interface InboxWorkflowDetail {
  proposal_id?: string;
  run_id?: string;
  step_id?: string;
  definition_id?: string;
  version?: number;
  name?: string;
  plan_text?: string;
  goal?: string;
}

export interface InboxGoalDetail {
  goal_id: string;
  plan_revision?: number;
  plan_digest?: string;
  status: string;
  summary?: string;
  pause_reason?: string;
  budget_micros?: number;
}

export interface InboxImprovementDetail {
  proposal_id: string;
  kind?: string;
  zone?: string;
  target_key?: string;
  rationale?: string;
  approval_token?: string;
}

export interface InboxPurchaseDetail {
  merchant?: string;
  amount?: string;
  currency?: string;
  summary?: string;
  destination?: string;
}

export interface InboxDeviceDetail {
  device_id?: string;
  device_name?: string;
  device_class?: string;
  channel?: string;
  principal_id?: string;
  match_number?: string;
  abilities?: string[];
  code_required?: boolean;
}

export interface InboxUnsureDetail {
  intent_id: string;
  tool_name: string;
  target?: string;
  state: string;
  resolution?: string;
  reason?: string;
  stuck_since?: string;
}

export interface InboxAutomationDetail {
  job_id: string;
  name: string;
  prompt?: string;
  workflow_id?: string;
  consecutive_failures: number;
  last_error?: string;
  last_run_at?: string;
}

export interface InboxMeetingExpiringDetail {
  meeting_id: string;
  title: string;
  expires_at: string;
  confidential?: boolean;
}

export type InboxUpdateKind =
  | 'brief'
  | 'long_job'
  | 'changes_ready'
  | 'failed_work'
  | 'notice'
  | 'failed_update'
  | 'goal_done'
  | 'goal_failed'
  | 'improvement_done';

export interface InboxUpdateDetail {
  kind: InboxUpdateKind | string;
  ref?: string;
  text?: string;
  private?: boolean;
  seen_at?: string;
  unseen: boolean;
}

export interface InboxSeenRequest {
  ids?: string[];
  all_before?: string;
}

export interface InboxReviewerSummary {
  signal?: string;
  summary?: string;
  matched_rule_ids?: string[];
  flagged?: boolean;
}

export interface ReviewerDecisionRow {
  id: string;
  tool_name: string;
  verdict: string;
  rule_id?: string;
  effect_intent_id?: string;
  fallback_reason?: string;
  cost_micros?: number;
  created_at?: string;
}

export interface InboxRewindInfo {
  session_id: string;
  turn_id: string;
  checkpoint_id: string;
  event_sequence: number;
  workspace_root: string;
  label?: string;
  created_at: string;
}

export interface InboxTechnicalDetails {
  token_id?: string;
  tool_name?: string;
  effect_id?: string;
  digest?: string;
  preview_digest?: string;
  session_id?: string;
  turn_id?: string;
  checkpoint_id?: string;
  producer?: string;
  extra?: string;
}

export interface InboxItem {
  id: string;
  kind: InboxKind;
  group: InboxGroup;
  status: string;
  title: string;
  subtitle?: string;
  summary?: string;
  why?: string;
  risk?: string;
  impact?: string;
  note?: string;
  preview_lines?: string[];
  outside_content?: boolean;
  outside_label?: string;
  full_view_required?: boolean;
  full_arguments?: string;
  unlock_required?: boolean;
  can_allow_standing?: boolean;
  rule_label?: string;
  standing_rule_kind?: 'standing_grant' | 'exec_allow_rule' | string;
  actor_name?: string;
  project_id?: string;
  project_name?: string;
  session_id?: string;
  session_title?: string;
  session_missing?: boolean;
  turn_id?: string;
  created_at: string;
  expires_at?: string;
  decided_at?: string;
  decided_by_device?: string;
  token_id?: string;
  preview_digest?: string;
  request_digest?: string;
  question?: InboxQuestionDetail;
  visitor?: InboxVisitorDetail;
  team_limit?: InboxTeamLimitDetail;
  workflow?: InboxWorkflowDetail;
  goal?: InboxGoalDetail;
  improvement?: InboxImprovementDetail;
  purchase?: InboxPurchaseDetail;
  device?: InboxDeviceDetail;
  unsure?: InboxUnsureDetail;
  automation?: InboxAutomationDetail;
  meeting_expiring?: InboxMeetingExpiringDetail;
  update?: InboxUpdateDetail;
  reviewer?: InboxReviewerSummary;
  rewind?: InboxRewindInfo;
  technical?: InboxTechnicalDetails;
}

export interface InboxStandingRule {
  id: string;
  kind: 'standing_grant' | 'exec_allow_rule' | string;
  rule: string;
  scope?: string;
  label: string;
  project_id?: string;
  created_at: string;
  expires_at?: string;
  revocable: boolean;
  tool_name?: string;
  pattern?: string;
  grant_key_id?: string;
}

export interface InboxDoneSummary {
  standing_rules: InboxStandingRule[];
  reviewer_decisions_30d: number;
}

export interface InboxListResponse {
  view: InboxView | string;
  needs: number;
  updates_unseen: number;
  items: InboxItem[];
  next_cursor?: string;
  unavailable?: string[];
  done_summary?: InboxDoneSummary;
}

export interface InboxItemResponse {
  item: InboxItem;
  settled: boolean;
}

export interface InboxEffectChallengeResponse {
  nonce: string;
  operation_id: string;
  device_id: string;
  request_digest: string;
  preview_digest?: string;
  expires_at: string;
  webauthn_options?: WebAuthnRequestOptions;
}

export interface InboxEffectMarkResponse {
  resolved: boolean;
  intent_id: string;
  state: string;
  succeeded: boolean;
  reason: string;
}

export interface InboxChangedPayload {
  needs: number;
  updates_unseen: number;
}

export type TeamGroupState =
  | 'working'
  | 'checking'
  | 'paused_limit'
  | 'done'
  | 'partial'
  | 'failed'
  | 'cancelled';

export type TeamTaskState =
  | 'waiting'
  | 'starting'
  | 'running'
  | 'paused'
  | 'done'
  | 'failed'
  | 'cancelled'
  | 'skipped';

export type TeamCheckState =
  | 'none'
  | 'running'
  | 'approved'
  | 'passed'
  | 'changes_requested'
  | 'unavailable'
  | 'skipped';

export type TeamChangesState = 'none' | 'ready' | 'merged' | 'discarded';

export type TeamGroupsView = 'active' | 'recent' | 'all';

export interface SessionTeamCounts {
  working: number;
  needs_you: number;
}

export interface TeamGroupCounts {
  total: number;
  done: number;
  failed: number;
}

export interface TeamPersonaRef {
  id: string;
  name: string;
  is_builtin: boolean;
}

export interface TeamTaskError {
  code: string;
  message: string;
  retryable: boolean;
}

export interface TeamTaskChanges {
  state: TeamChangesState | string;
  branch: string;
  files: number;
}

export interface TeamTaskQuestion {
  token_id: string;
  text: string;
  expires_at: string;
}

export interface TeamTaskApproval {
  token_id: string;
  summary: string;
}

export interface TeamTask {
  position: number;
  title: string;
  state: TeamTaskState | string;
  attempt: number;
  after: number[];
  persona: TeamPersonaRef;
  child_id: string;
  focus_tool: string;
  started_at: string | null;
  completed_at: string | null;
  cost_micros: number;
  private: boolean;
  stale_input: boolean;
  preview: string;
  error: TeamTaskError | null;
  changes: TeamTaskChanges;
  question: TeamTaskQuestion | null;
  approval: TeamTaskApproval | null;
}

export interface TeamCheckFinding {
  severity: 'P0' | 'P1' | 'P2' | string;
  location: string;
  issue: string;
  suggestion: string;
}

export interface TeamCheck {
  state: TeamCheckState | string;
  summary: string;
  findings: TeamCheckFinding[];
}

export interface TeamGroup {
  id: string;
  session_id: string;
  session_title: string;
  title: string;
  state: TeamGroupState | string;
  round: number;
  queued: boolean;
  needs_you: boolean;
  tainted: boolean;
  counts: TeamGroupCounts;
  spent_micros: number;
  max_cost_micros: number;
  cost_known: boolean;
  tasks: TeamTask[];
  check: TeamCheck;
  created_at: string;
  updated_at: string;
  completed_at: string | null;
}

export interface TeamGroupsResponse {
  generated_at: string;
  groups: TeamGroup[];
}

export interface TeamTaskDetailResponse {
  group_id: string;
  task: TeamTask;
  asked: string;
  output: string;
  events: ActivityTraceEvent[];
}
