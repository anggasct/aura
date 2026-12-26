import { useCallback, useEffect, useRef, useState } from 'react';
import { AuraApiError, type AuraWorkspaceClient } from '../../api/client';
import type {
  ApprovalCard,
  ApprovalResolveAction,
  ConfigDocumentResponse,
  ConfigRevision,
  DiscoverModelsRequest,
  DiscoverModelsResponse,
  FieldDiff,
  HubFrame,
  JsonSchemaNode,
  LegacySecretsResponse,
  MeshStatusSummary,
  NodeTarget,
  PersonaSummary,
  ProjectView,
  SecretMeta,
  SecretMigrateItemRequest,
  SecretMigrateResponse,
  SettingsSection,
  TestConnectionResponse,
  WebAuthnCredentialInfo,
} from '../../api/types';
import {
  ActivityIcon,
  AlertTriangleIcon,
  BookOpenIcon,
  ClockBellIcon,
  CpuIcon,
  FingerprintIcon,
  FolderIcon,
  GlobeIcon,
  HistoryIcon,
  KeyVaultIcon,
  MonitorSmartphoneIcon,
  RadioIcon,
  RefreshIcon,
  ServerNodeIcon,
  ShieldLockIcon,
  SlidersIcon,
  SmartphoneIcon,
  SparklesIcon,
  UsersIcon,
  VolumeIcon,
  WrenchIcon,
} from '../../components/Icons';
import { PasskeyModal } from '../../components/PasskeyModal';
import { CardSkeleton } from '../../components/PhaseProgress';
import { SchemaDomainPanel } from '../../components/SchemaFormRenderer';
import { canonicalJson, sha256Hex } from '../../platform/crypto';
import {
  computeProbeUnlockPayloadSha256,
  normalizeProbeBaseUrl,
  resolveCanonicalProbeTarget,
} from '../../platform/probeDigest';
import {
  RESTART_LATE_MESSAGE,
  fetchCurrentBootId,
  probeServerBootId,
  waitForServerRestart,
} from '../../platform/restartWait';
import { createWebAuthnCredential } from '../../platform/webauthn';
import { AdvancedInspectorScreen } from './AdvancedInspectorScreen';
import { AuraAstralSettingsScreen } from './AuraAstralSettingsScreen';
import { BroadcastScreen } from './BroadcastScreen';
import { ChannelsScreen } from './ChannelsScreen';
import {
  SETTINGS_DOMAIN_GROUPS,
  SETTINGS_DOMAINS,
  normalizeSettingsSection,
} from './configDomains';
import { DesktopUpdatePanel } from './DesktopUpdatePanel';
import { FiduciaryPrivacyPanel } from './FiduciaryPrivacyPanel';
import { IntegrationsTrustPanel } from './IntegrationsTrustPanel';
import { MeshSettingsScreen } from './MeshSettingsScreen';
import { ModelsScreen } from './ModelsScreen';
import { NodesSettingsScreen } from './NodesSettingsScreen';
import { PersonasScreen } from './PersonasScreen';
import { ProjectsSettingsScreen } from './ProjectsSettingsScreen';
import { RemoteAccessSettingsPanel } from './RemoteAccessSettingsPanel';
import { RevisionsScreen } from './RevisionsScreen';
import { SecretsScreen } from './SecretsScreen';
import { SecurityScreen } from './SecurityScreen';
import { SelfImprovementScreen } from './SelfImprovementScreen';
import { ServerUpdatePanel } from './ServerUpdatePanel';
import { SessionsSettingsScreen } from './SessionsSettingsScreen';
import { setPasskeyHint } from '../auth/returnUrl';

interface SettingsHubProps {
  client: AuraWorkspaceClient;
  initialSection?: SettingsSection | string;
  deviceId?: string;
  canLetBrowserIn?: boolean;
  browserLoginPendingActive?: boolean;
  meshStatus?: MeshStatusSummary;
  personas?: PersonaSummary[];
  nodeTargets?: NodeTarget[];
  projects?: ProjectView[];
  approvals?: ApprovalCard[];
  onResolveApproval?: (card: ApprovalCard, action: ApprovalResolveAction) => Promise<void>;
  latestConfigFrame?: HubFrame | null;
  latestSecurityFrame?: HubFrame | null;
  latestSystemUpdateFrame?: HubFrame | null;
  latestPushFrame?: HubFrame | null;
  themeMode?: 'system' | 'dark' | 'light';
  palette?: 'graphite' | 'stone' | 'pine';
  onChangeThemeMode?: (mode: 'system' | 'dark' | 'light') => void;
  onChangePalette?: (palette: 'graphite' | 'stone' | 'pine') => void;
  onPersonasChanged?: () => Promise<void>;
  onProjectsChanged?: () => Promise<void>;
  onOpenNewProject?: () => void;
  onTargetsUpdated?: (targets: NodeTarget[]) => void;
  onSectionChange?: (section: SettingsSection) => void;
  onBeforeSignOutCurrent?: () => void;
  onSignedOutCurrent?: () => void;
}

interface PendingPasskeyAction {
  title: string;
  description: string;
  reasons: string[];
  diffs: FieldDiff[];
  confirmLabel?: string;
  secondaryConfirmLabel?: string;
  execute: () => Promise<void>;
  executeSecondary?: () => Promise<void>;
  onCancel?: () => void;
}

interface RestartWaitState {
  status: 'waiting' | 'late';
  previousBootId: string | null;
  revision?: number;
  onCommitted?: () => Promise<void>;
}

interface AvatarProfileRecord {
  agent_id: string;
  preset_id?: string;
  display_scope?: string;
  render_quality?: string;
  accent_token?: string;
}

function SectionIcon({ id }: { id: SettingsSection }) {
  switch (id) {
    case 'appearance':
      return <SlidersIcon size={15} />;
    case 'aura_astral':
      return <MonitorSmartphoneIcon size={15} />;
    case 'remote_access':
      return <SmartphoneIcon size={15} />;
    case 'projects':
      return <FolderIcon size={15} />;
    case 'models':
      return <CpuIcon size={15} />;
    case 'personas':
      return <UsersIcon size={15} />;
    case 'memory':
      return <BookOpenIcon size={15} />;
    case 'channels':
      return <RadioIcon size={15} />;
    case 'voice_media':
      return <VolumeIcon size={15} />;
    case 'tools_extensions':
      return <WrenchIcon size={15} />;
    case 'proactive_broadcast':
      return <ClockBellIcon size={15} />;
    case 'secrets':
      return <KeyVaultIcon size={15} />;
    case 'security_reviewer':
      return <ShieldLockIcon size={15} />;
    case 'fiduciary_privacy':
      return <ShieldLockIcon size={15} />;
    case 'self_improvement':
      return <SparklesIcon size={15} />;
    case 'sessions_devices':
      return <MonitorSmartphoneIcon size={15} />;
    case 'nodes':
      return <ServerNodeIcon size={15} />;
    case 'mesh_sync':
      return <GlobeIcon size={15} />;
    case 'operations_runtime':
      return <ActivityIcon size={15} />;
    case 'all_settings':
      return <SlidersIcon size={15} />;
    case 'revisions':
      return <HistoryIcon size={15} />;
  }
}

export function SettingsHub({
  client,
  initialSection = 'models',
  deviceId = '',
  canLetBrowserIn,
  browserLoginPendingActive = false,
  meshStatus,
  personas = [],
  nodeTargets,
  projects = [],
  approvals,
  onResolveApproval,
  latestConfigFrame = null,
  latestSecurityFrame = null,
  latestSystemUpdateFrame = null,
  latestPushFrame = null,
  themeMode = 'system',
  palette = 'graphite',
  onChangeThemeMode,
  onChangePalette,
  onPersonasChanged,
  onProjectsChanged,
  onOpenNewProject,
  onTargetsUpdated,
  onSectionChange,
  onBeforeSignOutCurrent,
  onSignedOutCurrent,
}: SettingsHubProps) {
  const [section, setSection] = useState<SettingsSection>(() => normalizeSettingsSection(initialSection));
  const [doc, setDoc] = useState<ConfigDocumentResponse | null>(null);
  const [schema, setSchema] = useState<JsonSchemaNode | null>(null);
  const [schemaETag, setSchemaETag] = useState<string | null>(null);
  const [secrets, setSecrets] = useState<SecretMeta[]>([]);
  const [legacySecrets, setLegacySecrets] = useState<LegacySecretsResponse>({ count: 0, items: [] });
  const [revisions, setRevisions] = useState<ConfigRevision[]>([]);
  const [passkeys, setPasskeys] = useState<WebAuthnCredentialInfo[]>([]);
  const [avatarProfiles, setAvatarProfiles] = useState<AvatarProfileRecord[]>([]);
  const [loading, setLoading] = useState(true);
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);
  const [passkeyModal, setPasskeyModal] = useState<PendingPasskeyAction | null>(null);
  const [formDirty, setFormDirty] = useState(false);
  const [schemaDirty, setSchemaDirty] = useState(false);
  const [remoteConfigStale, setRemoteConfigStale] = useState(false);
  const [reloadNonce, setReloadNonce] = useState(0);
  const [restartWait, setRestartWait] = useState<RestartWaitState | null>(null);

  const dirtyRef = useRef(false);
  dirtyRef.current = formDirty || schemaDirty || passkeyModal !== null;
  const activeRevisionRef = useRef<number | null>(null);
  activeRevisionRef.current = doc?.active_revision ?? null;
  const lastHandledConfigFrameRef = useRef<HubFrame | null>(null);
  const restartingRef = useRef(false);
  const restartAbortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    return () => {
      restartAbortRef.current?.abort();
      restartAbortRef.current = null;
    };
  }, []);

  useEffect(() => {
    setSection(normalizeSettingsSection(initialSection));
    setFormDirty(false);
    setSchemaDirty(false);
  }, [initialSection]);

  const sectionRef = useRef<SettingsSection>(section);
  sectionRef.current = section;
  const loadedAuxRef = useRef({
    schema: false,
    secrets: false,
    revisions: false,
    passkeys: false,
    avatars: false,
  });
  const inFlightAuxRef = useRef({
    schema: false,
    secrets: false,
    revisions: false,
    passkeys: false,
    avatars: false,
  });

  const needsSchemaForSection = (s: SettingsSection): boolean =>
    s !== 'appearance' &&
    s !== 'aura_astral' &&
    s !== 'remote_access' &&
    s !== 'projects' &&
    s !== 'sessions_devices' &&
    s !== 'revisions' &&
    s !== 'secrets';
  const needsSecretsForSection = (s: SettingsSection): boolean =>
    s !== 'appearance' &&
    s !== 'aura_astral' &&
    s !== 'remote_access' &&
    s !== 'projects' &&
    s !== 'sessions_devices' &&
    s !== 'revisions';
  const needsRevisionsForSection = (s: SettingsSection): boolean => s === 'revisions' || s === 'all_settings';
  const needsPasskeysForSection = (s: SettingsSection): boolean => s === 'security_reviewer';
  const needsAvatarsForSection = (s: SettingsSection): boolean => s === 'personas';

  const refreshAll = useCallback(async () => {
    const activeSec = sectionRef.current;
    setLoading(true);
    loadedAuxRef.current.secrets = false;
    loadedAuxRef.current.revisions = false;
    loadedAuxRef.current.passkeys = false;
    loadedAuxRef.current.avatars = false;

    const fetchSchema = !loadedAuxRef.current.schema && !inFlightAuxRef.current.schema && needsSchemaForSection(activeSec);
    const fetchSecrets = needsSecretsForSection(activeSec);
    const fetchRevisions = needsRevisionsForSection(activeSec);
    const fetchPasskeys = needsPasskeysForSection(activeSec);
    const fetchAvatars = needsAvatarsForSection(activeSec);

    if (fetchSchema) inFlightAuxRef.current.schema = true;
    if (fetchSecrets) inFlightAuxRef.current.secrets = true;
    if (fetchRevisions) inFlightAuxRef.current.revisions = true;
    if (fetchPasskeys) inFlightAuxRef.current.passkeys = true;
    if (fetchAvatars) inFlightAuxRef.current.avatars = true;

    try {
      const [cfgDoc, schemaRes, secList, legacyRes, revList, pkList, avatarList] = await Promise.all([
        client.getConfig(),
        fetchSchema ? client.getSchema().catch(() => null) : Promise.resolve(null),
        fetchSecrets ? client.listSecrets().catch(() => null) : Promise.resolve(null),
        fetchSecrets ? client.listLegacySecrets().catch(() => null) : Promise.resolve(null),
        fetchRevisions ? client.listRevisions(50).catch(() => null) : Promise.resolve(null),
        fetchPasskeys ? client.listWebAuthnCredentials().catch(() => null) : Promise.resolve(null),
        fetchAvatars
          ? client.bridge
              .request<{ profiles?: AvatarProfileRecord[] }>('/v1/app/avatars/profiles', { method: 'GET' })
              .then((res) => res.profiles || [])
              .catch(() => null)
          : Promise.resolve(null),
      ]);
      setDoc(cfgDoc);
      if (schemaRes) {
        loadedAuxRef.current.schema = true;
        if (schemaRes.schema) setSchema(schemaRes.schema);
        if (schemaRes.etag) setSchemaETag(schemaRes.etag);
      }
      if (secList !== null) {
        loadedAuxRef.current.secrets = true;
        setSecrets(secList);
      }
      if (legacyRes !== null) setLegacySecrets(legacyRes);
      if (revList !== null) {
        loadedAuxRef.current.revisions = true;
        setRevisions(revList);
      }
      if (pkList !== null) {
        loadedAuxRef.current.passkeys = true;
        setPasskeys(pkList);
      }
      if (avatarList !== null) {
        loadedAuxRef.current.avatars = true;
        setAvatarProfiles(avatarList);
      }
      setRemoteConfigStale(false);
      setFormDirty(false);
      restartingRef.current = false;
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to load configuration' });
    } finally {
      if (fetchSchema) inFlightAuxRef.current.schema = false;
      if (fetchSecrets) inFlightAuxRef.current.secrets = false;
      if (fetchRevisions) inFlightAuxRef.current.revisions = false;
      if (fetchPasskeys) inFlightAuxRef.current.passkeys = false;
      if (fetchAvatars) inFlightAuxRef.current.avatars = false;
      setLoading(false);
    }
  }, [client]);

  useEffect(() => {
    void refreshAll();
  }, [refreshAll]);

  useEffect(() => {
    let cancelled = false;
    const tasks: Array<Promise<void>> = [];
    if (needsSchemaForSection(section) && !loadedAuxRef.current.schema && !inFlightAuxRef.current.schema) {
      inFlightAuxRef.current.schema = true;
      tasks.push(
        client
          .getSchema()
          .then((res) => {
            if (cancelled) return;
            loadedAuxRef.current.schema = true;
            if (res.schema) setSchema(res.schema);
            if (res.etag) setSchemaETag(res.etag);
          })
          .catch(() => undefined)
          .finally(() => {
            inFlightAuxRef.current.schema = false;
          }),
      );
    }
    if (needsSecretsForSection(section) && !loadedAuxRef.current.secrets && !inFlightAuxRef.current.secrets) {
      inFlightAuxRef.current.secrets = true;
      tasks.push(
        Promise.all([
          client.listSecrets().catch(() => null),
          client.listLegacySecrets().catch(() => null),
        ])
          .then(([secList, legacyRes]) => {
            if (cancelled) return;
            if (secList !== null) {
              loadedAuxRef.current.secrets = true;
              setSecrets(secList);
            }
            if (legacyRes !== null) setLegacySecrets(legacyRes);
          })
          .finally(() => {
            inFlightAuxRef.current.secrets = false;
          }),
      );
    }
    if (needsRevisionsForSection(section) && !loadedAuxRef.current.revisions && !inFlightAuxRef.current.revisions) {
      inFlightAuxRef.current.revisions = true;
      tasks.push(
        client
          .listRevisions(50)
          .then((revList) => {
            if (cancelled) return;
            loadedAuxRef.current.revisions = true;
            setRevisions(revList);
          })
          .catch(() => undefined)
          .finally(() => {
            inFlightAuxRef.current.revisions = false;
          }),
      );
    }
    if (needsPasskeysForSection(section) && !loadedAuxRef.current.passkeys && !inFlightAuxRef.current.passkeys) {
      inFlightAuxRef.current.passkeys = true;
      tasks.push(
        client
          .listWebAuthnCredentials()
          .then((pkList) => {
            if (cancelled) return;
            loadedAuxRef.current.passkeys = true;
            setPasskeys(pkList);
          })
          .catch(() => undefined)
          .finally(() => {
            inFlightAuxRef.current.passkeys = false;
          }),
      );
    }
    if (needsAvatarsForSection(section) && !loadedAuxRef.current.avatars && !inFlightAuxRef.current.avatars) {
      inFlightAuxRef.current.avatars = true;
      tasks.push(
        client.bridge
          .request<{ profiles?: AvatarProfileRecord[] }>('/v1/app/avatars/profiles', { method: 'GET' })
          .then((res) => {
            if (cancelled) return;
            loadedAuxRef.current.avatars = true;
            setAvatarProfiles(res.profiles || []);
          })
          .catch(() => undefined)
          .finally(() => {
            inFlightAuxRef.current.avatars = false;
          }),
      );
    }
    if (tasks.length > 0) {
      void Promise.all(tasks);
    }
    return () => {
      cancelled = true;
    };
  }, [client, section]);

  useEffect(() => {
    if (!latestConfigFrame || latestConfigFrame === lastHandledConfigFrameRef.current) return;
    lastHandledConfigFrameRef.current = latestConfigFrame;
    const payload = latestConfigFrame.payload as { revision?: unknown; restarting?: unknown } | undefined;
    if (restartingRef.current || payload?.restarting === true) {
      return;
    }
    const frameRev = payload?.revision;
    if (typeof frameRev === 'number' && activeRevisionRef.current !== null && frameRev === activeRevisionRef.current) {
      return;
    }
    if (dirtyRef.current) {
      setRemoteConfigStale(true);
      return;
    }
    void refreshAll();
  }, [latestConfigFrame, refreshAll]);

  const selectSection = (next: SettingsSection) => {
    setSection(next);
    setFormDirty(false);
    setSchemaDirty(false);
    onSectionChange?.(next);
  };

  const handleSettingsContentEdit = (target: EventTarget | null) => {
    if (!(target instanceof HTMLElement)) return;
    if (target.closest('[data-schema-panel="true"]')) return;
    if (target instanceof HTMLInputElement && target.type === 'search') return;
    if (
      target instanceof HTMLInputElement ||
      target instanceof HTMLTextAreaElement ||
      target instanceof HTMLSelectElement
    ) {
      setFormDirty(true);
    }
  };

  const handleSettingsContentSwitchClick = (target: EventTarget | null) => {
    if (!(target instanceof HTMLElement)) return;
    if (target.closest('[data-schema-panel="true"]')) return;
    if (target.closest('[role="switch"]')) {
      setFormDirty(true);
    }
  };

  const applyWithOptionalPasskey = async (
    patch: Record<string, unknown>,
    reason: string,
    meshScope?: 'global' | 'node_local',
    onCommitted?: () => Promise<void>,
  ): Promise<boolean> => {
    if (!doc) return false;
    setNotice(null);
    try {
      const plan = await client.validatePatch(doc.active_revision, patch, meshScope);
      if (!plan.valid) {
        const msg = (plan.errors || []).map((e) => `${e.path}: ${e.message}`).join('; ') || 'Validation failed';
        setNotice({ kind: 'danger', text: msg });
        return false;
      }
      if (!plan.biometric_required && !plan.restart_required) {
        const res = await client.applyPatch({
          baseRevision: doc.active_revision,
          patch,
          meshScope,
          reason,
        });
        let postCommitError: string | null = null;
        if (onCommitted) {
          try {
            await onCommitted();
          } catch (postErr) {
            postCommitError = postErr instanceof Error ? postErr.message : 'Post-commit update failed';
          }
        }
        setNotice(
          postCommitError
            ? {
                kind: 'danger',
                text: `Committed revision #${res.revision}, but follow-up update failed: ${postCommitError}`,
              }
            : {
                kind: 'success',
                text: `Committed revision #${res.revision} (${res.reloaded_subsystems?.join(', ') || 'applied'}).`,
              },
        );
        await refreshAll();
        return true;
      }

      const commitProtected = async (restartAfterApply: boolean, resolve: (ok: boolean) => void) => {
        let proof;
        if (plan.biometric_required || restartAfterApply) {
          const ch = await client.issueChallenge('config_apply', doc.active_revision, plan.canonical_patch_sha256);
          proof = await client.bridge.signUnlockChallenge({
            domain: 'config',
            nonce: ch.nonce,
            deviceId: ch.device_id,
            baseRevision: ch.base_revision,
            payloadSha256: ch.payload_sha256,
            webauthnOptions: ch.webauthn_options,
          });
        }
        const previousBootId = restartAfterApply ? await fetchCurrentBootId(client) : null;
        const res = await client.applyPatch({
          baseRevision: doc.active_revision,
          patch,
          meshScope,
          reason,
          unlockProof: proof,
          restartAfterApply,
        });
        if (res.restarting) {
          restartingRef.current = true;
        }
        setPasskeyModal(null);
        let postCommitError: string | null = null;
        if (onCommitted && !res.restarting) {
          try {
            await onCommitted();
          } catch (postErr) {
            postCommitError = postErr instanceof Error ? postErr.message : 'Post-commit update failed';
          }
        }
        setNotice(
          postCommitError
            ? {
                kind: 'danger',
                text: `Saved revision #${res.revision}, but follow-up update failed: ${postCommitError}`,
              }
            : res.restarting
              ? {
                  kind: 'success',
                  text: `Changes saved (rev #${res.revision}). Aura is restarting and will reconnect automatically.`,
                }
              : { kind: 'success', text: `Saved revision #${res.revision}.` },
        );
        if (res.restarting) {
          void beginRestartWait({
            previousBootId,
            revision: res.revision,
            onCommitted,
          });
        } else {
          await refreshAll();
        }
        resolve(true);
      };

      const needsRestart = Boolean(plan.restart_required);
      return await new Promise<boolean>((resolve) => {
        setPasskeyModal({
          title: needsRestart ? 'Save & Restart Aura' : 'Confirm Protected Configuration Change',
          description: needsRestart
            ? 'Verify once to save your changes and restart Aura smoothly so they take effect immediately.'
            : 'Verify with your Passkey or device key to apply this protected change.',
          reasons: plan.biometric_reasons || [],
          diffs: plan.diff,
          confirmLabel: needsRestart ? 'Save & Restart' : 'Verify & Confirm',
          secondaryConfirmLabel: needsRestart ? 'Save Only' : undefined,
          onCancel: () => resolve(false),
          execute: () => commitProtected(needsRestart, resolve),
          executeSecondary: needsRestart ? () => commitProtected(false, resolve) : undefined,
        });
      });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to apply configuration patch' });
      return false;
    }
  };

  const handleTestConnection = async (params: {
    kind: string;
    provider?: string;
    protocol?: string;
    baseUrl?: string;
    credentialRef?: string;
    transientCredential?: string;
    allowPrivateEndpoint?: boolean;
  }): Promise<TestConnectionResponse> => {
    const target = resolveCanonicalProbeTarget(
      {
        action: 'test_connection',
        kind: params.kind,
        provider: params.provider,
        protocol: params.protocol,
        baseUrl: params.baseUrl,
        credentialRef: params.credentialRef,
        transientCredential: params.transientCredential,
        allowPrivateEndpoint: params.allowPrivateEndpoint,
      },
      doc?.config,
    );
    const explicitCredRef = (params.credentialRef || '').trim();
    const requestBaseUrl = normalizeProbeBaseUrl(params.baseUrl) || (target.baseUrl || undefined);
    const requiresUnlock =
      target.allowPrivateEndpoint || (Boolean(target.credentialRef) && !target.isCanonicalHost);

    const runWithPasskey = async (): Promise<TestConnectionResponse> => {
      const baseRevision = doc?.active_revision ?? 0;
      const payloadSHA = await computeProbeUnlockPayloadSha256({
        action: 'test_connection',
        baseUrl: target.baseUrl,
        credentialRef: target.credentialRef,
        allowPrivateEndpoint: target.allowPrivateEndpoint,
      });
      return await new Promise<TestConnectionResponse>((resolve, reject) => {
        setPasskeyModal({
          title: 'Confirm Connection Probe',
          description:
            'Passkey verification is required to probe private/local endpoints or send vault:// credentials to a custom host.',
          reasons: [target.allowPrivateEndpoint ? 'private_endpoint_probe' : 'custom_host_credential_probe'],
          diffs: [],
          onCancel: () => reject(new Error('Passkey verification cancelled.')),
          execute: async () => {
            const ch = await client.issueChallenge('config_apply', baseRevision, payloadSHA);
            const proof = await client.bridge.signUnlockChallenge({
              domain: 'config',
              nonce: ch.nonce,
              deviceId: ch.device_id,
              baseRevision: ch.base_revision,
              payloadSha256: ch.payload_sha256,
              webauthnOptions: ch.webauthn_options,
            });
            const res = await client.testConnection({
              kind: params.kind,
              provider: params.provider,
              protocol: params.protocol,
              baseUrl: requestBaseUrl,
              credentialRef: explicitCredRef || undefined,
              transientCredential: params.transientCredential,
              allowPrivateEndpoint: target.allowPrivateEndpoint || undefined,
              unlockProof: proof,
            });
            setPasskeyModal(null);
            resolve(res);
          },
        });
      });
    };

    if (requiresUnlock) {
      return await runWithPasskey();
    }

    try {
      return await client.testConnection({
        kind: params.kind,
        provider: params.provider,
        protocol: params.protocol,
        baseUrl: requestBaseUrl,
        credentialRef: explicitCredRef || undefined,
        transientCredential: params.transientCredential,
        allowPrivateEndpoint: target.allowPrivateEndpoint || undefined,
      });
    } catch (err) {
      if (err instanceof AuraApiError && err.code === 'config_unlock_required') {
        return await runWithPasskey();
      }
      throw err;
    }
  };

  const handleDiscoverModels = async (params: DiscoverModelsRequest): Promise<DiscoverModelsResponse> => {
    const target = resolveCanonicalProbeTarget(
      {
        action: 'discover_models',
        provider: params.provider,
        protocol: params.protocol,
        baseUrl: params.base_url,
        credentialRef: params.credential_ref,
        transientCredential: params.transient_credential,
        allowPrivateEndpoint: params.allow_private_endpoint,
      },
      doc?.config,
    );
    const requestBaseUrl = normalizeProbeBaseUrl(params.base_url) || undefined;
    const basePayload: DiscoverModelsRequest = {
      ...params,
      base_url: requestBaseUrl,
      allow_private_endpoint: target.allowPrivateEndpoint || undefined,
    };

    const runWithPasskey = async (): Promise<DiscoverModelsResponse> => {
      const baseRevision = doc?.active_revision ?? 0;
      const payloadSHA = await computeProbeUnlockPayloadSha256({
        action: 'discover_models',
        baseUrl: target.baseUrl,
        credentialRef: target.credentialRef,
        allowPrivateEndpoint: target.allowPrivateEndpoint,
      });
      return await new Promise<DiscoverModelsResponse>((resolve, reject) => {
        setPasskeyModal({
          title: 'Confirm Model Discovery',
          description:
            'Passkey verification is required to discover models on private/local endpoints or custom hosts using stored credentials.',
          reasons: [target.allowPrivateEndpoint ? 'private_endpoint_probe' : 'custom_host_credential_probe'],
          diffs: [],
          onCancel: () => reject(new Error('Passkey verification cancelled.')),
          execute: async () => {
            const ch = await client.issueChallenge('config_apply', baseRevision, payloadSHA);
            const proof = await client.bridge.signUnlockChallenge({
              domain: 'config',
              nonce: ch.nonce,
              deviceId: ch.device_id,
              baseRevision: ch.base_revision,
              payloadSha256: ch.payload_sha256,
              webauthnOptions: ch.webauthn_options,
            });
            const res = await client.discoverModels({
              ...basePayload,
              unlock_proof: proof,
            });
            setPasskeyModal(null);
            resolve(res);
          },
        });
      });
    };

    try {
      return await client.discoverModels(basePayload);
    } catch (err) {
      if (err instanceof AuraApiError && err.code === 'config_unlock_required') {
        return await runWithPasskey();
      }
      throw err;
    }
  };

  const handlePutSecret = async (
    name: string,
    value: string,
    meshScope: 'global' | 'node_local',
  ): Promise<boolean> => {
    if (!doc) return false;
    setNotice(null);
    try {
      const payloadSHA = await sha256Hex(canonicalJson({ name, mesh_scope: meshScope }));
      return await new Promise<boolean>((resolve) => {
        setPasskeyModal({
          title: `Write Vault Secret vault://${name}`,
          description: 'Every secret write or rotation requires WebAuthn Passkey verification.',
          reasons: ['secret_write'],
          diffs: [],
          onCancel: () => resolve(false),
          execute: async () => {
            const ch = await client.issueChallenge('secret_write', doc.active_revision, payloadSHA);
            const proof = await client.bridge.signUnlockChallenge({
              domain: 'config',
              nonce: ch.nonce,
              deviceId: ch.device_id,
              baseRevision: ch.base_revision,
              payloadSha256: ch.payload_sha256,
              webauthnOptions: ch.webauthn_options,
            });
            await client.putSecret({ name, value, meshScope, unlockProof: proof });
            setPasskeyModal(null);
            setNotice({ kind: 'success', text: `Stored vault://${name} securely.` });
            await refreshAll();
            resolve(true);
          },
        });
      });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to store secret' });
      return false;
    }
  };

  const handleMigrateLegacySecrets = async (
    items: SecretMigrateItemRequest[],
    verifyConnectivity: boolean,
  ): Promise<SecretMigrateResponse | null> => {
    if (!doc || items.length === 0) return null;
    setNotice(null);
    const sorted = [...items].sort((a, b) => {
      if (a.source_id !== b.source_id) return a.source_id < b.source_id ? -1 : 1;
      return a.target_vault_name < b.target_vault_name ? -1 : a.target_vault_name > b.target_vault_name ? 1 : 0;
    });
    const canonicalItems = sorted.map((it) => ({
      expected_content_sha256: it.expected_content_sha256.trim().toLowerCase(),
      mesh_scope: it.mesh_scope || 'global',
      source_id: it.source_id.trim(),
      target_vault_name: it.target_vault_name.trim(),
    }));
    const payloadSHA = await sha256Hex(
      canonicalJson({
        action: 'secret_migrate',
        base_revision: doc.active_revision,
        items: canonicalItems,
      }),
    );
    const ch = await client.issueChallenge('secret_write', doc.active_revision, payloadSHA);
    const proof = await client.bridge.signUnlockChallenge({
      domain: 'config',
      nonce: ch.nonce,
      deviceId: ch.device_id,
      baseRevision: ch.base_revision,
      payloadSha256: ch.payload_sha256,
      webauthnOptions: ch.webauthn_options,
    });
    const res = await client.migrateLegacySecrets({
      base_revision: doc.active_revision,
      items: sorted,
      verify_connectivity: verifyConnectivity,
      unlock_proof: proof,
    });
    setNotice({
      kind: 'success',
      text: `Migrated ${res.migrated.length} legacy secret(s) in revision #${res.revision}.`,
    });
    await refreshAll();
    return res;
  };

  const handleDeleteSecret = async (name: string) => {
    if (!doc) return;
    setNotice(null);
    try {
      const payloadSHA = await sha256Hex(canonicalJson({ name, force: false }));
      setPasskeyModal({
        title: `Delete Vault Secret vault://${name}`,
        description: 'Confirm deletion with your WebAuthn Passkey.',
        reasons: ['secret_delete'],
        diffs: [],
        execute: async () => {
          const ch = await client.issueChallenge('secret_delete', doc.active_revision, payloadSHA);
          const proof = await client.bridge.signUnlockChallenge({
            domain: 'config',
            nonce: ch.nonce,
            deviceId: ch.device_id,
            baseRevision: ch.base_revision,
            payloadSha256: ch.payload_sha256,
            webauthnOptions: ch.webauthn_options,
          });
          await client.deleteSecret(name, false, proof);
          setPasskeyModal(null);
          setNotice({ kind: 'success', text: `Deleted vault://${name}.` });
          await refreshAll();
        },
      });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to delete secret' });
    }
  };

  const handleRollback = async (targetRevision: number) => {
    if (!doc) return;
    setNotice(null);
    try {
      const reason = `rollback to revision ${targetRevision}`;
      const payloadSHA = await sha256Hex(
        canonicalJson({ action: 'config_rollback', target_revision: targetRevision, reason }),
      );
      setPasskeyModal({
        title: `Forward Rollback to Revision #${targetRevision}`,
        description: 'Creates a new forward revision restoring the selected snapshot.',
        reasons: ['config_rollback'],
        diffs: [],
        execute: async () => {
          const ch = await client.issueChallenge('config_rollback', doc.active_revision, payloadSHA);
          const proof = await client.bridge.signUnlockChallenge({
            domain: 'config',
            nonce: ch.nonce,
            deviceId: ch.device_id,
            baseRevision: ch.base_revision,
            payloadSha256: ch.payload_sha256,
            webauthnOptions: ch.webauthn_options,
          });
          const res = await client.rollback({
            baseRevision: doc.active_revision,
            targetRevision,
            reason,
            unlockProof: proof,
          });
          setPasskeyModal(null);
          setNotice({ kind: 'success', text: `Rolled back via forward revision #${res.revision}.` });
          await refreshAll();
        },
      });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to prepare rollback' });
    }
  };

  const handleImportYAML = async (yaml: string) => {
    if (!doc) return;
    setNotice(null);
    try {
      const payloadSHA = await sha256Hex(canonicalJson({ action: 'config_import', yaml }));
      setPasskeyModal({
        title: 'Import Configuration YAML',
        description: 'Validates all fields and commits an atomic revision.',
        reasons: ['config_import'],
        diffs: [],
        execute: async () => {
          const ch = await client.issueChallenge('config_import', doc.active_revision, payloadSHA);
          const proof = await client.bridge.signUnlockChallenge({
            domain: 'config',
            nonce: ch.nonce,
            deviceId: ch.device_id,
            baseRevision: ch.base_revision,
            payloadSha256: ch.payload_sha256,
            webauthnOptions: ch.webauthn_options,
          });
          const res = await client.importYAML({ baseRevision: doc.active_revision, yaml, unlockProof: proof });
          setPasskeyModal(null);
          setNotice({ kind: 'success', text: `Imported YAML as revision #${res.revision}.` });
          await refreshAll();
        },
      });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to prepare YAML import' });
    }
  };

  const beginRestartWait = async (params: {
    previousBootId: string | null;
    revision?: number;
    onCommitted?: () => Promise<void>;
  }) => {
    restartAbortRef.current?.abort();
    const controller = new AbortController();
    restartAbortRef.current = controller;
    setRestartWait({
      status: 'waiting',
      previousBootId: params.previousBootId,
      revision: params.revision,
      onCommitted: params.onCommitted,
    });
    const outcome = await waitForServerRestart({
      previousBootId: params.previousBootId,
      probe: () => probeServerBootId(client),
      signal: controller.signal,
    });
    if (controller.signal.aborted || outcome.status === 'cancelled') {
      return;
    }
    if (outcome.status === 'timed_out') {
      setRestartWait({
        status: 'late',
        previousBootId: params.previousBootId,
        revision: params.revision,
        onCommitted: params.onCommitted,
      });
      return;
    }
    restartingRef.current = false;
    setRestartWait(null);
    let postCommitError: string | null = null;
    if (params.onCommitted) {
      try {
        await params.onCommitted();
      } catch (postErr) {
        postCommitError = postErr instanceof Error ? postErr.message : 'Post-commit update failed';
      }
    }
    setNotice(
      postCommitError
        ? {
            kind: 'danger',
            text: `Aura is back, but follow-up update failed: ${postCommitError}`,
          }
        : params.revision
          ? { kind: 'success', text: `Changes saved (rev #${params.revision}). Aura is back.` }
          : { kind: 'success', text: 'Aura is back.' },
    );
    await refreshAll();
  };

  const handleRestart = async () => {
    if (!doc) return;
    setNotice(null);
    try {
      const reason = 'activate pending tier 2 changes';
      const payloadSHA = await sha256Hex(canonicalJson({ action: 'system_restart', reason }));
      setPasskeyModal({
        title: 'Restart Aura Daemon',
        description: 'Gracefully drains active turns and restarts to activate pending Tier 2 changes.',
        reasons: ['system_restart'],
        diffs: [],
        execute: async () => {
          const previousBootId = await fetchCurrentBootId(client);
          const ch = await client.issueChallenge('system_restart', doc.active_revision, payloadSHA);
          const proof = await client.bridge.signUnlockChallenge({
            domain: 'config',
            nonce: ch.nonce,
            deviceId: ch.device_id,
            baseRevision: ch.base_revision,
            payloadSha256: ch.payload_sha256,
            webauthnOptions: ch.webauthn_options,
          });
          await client.restartSystem(reason, proof);
          restartingRef.current = true;
          setPasskeyModal(null);
          setNotice({ kind: 'success', text: 'Aura is restarting and will reconnect automatically.' });
          void beginRestartWait({ previousBootId });
        },
      });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to prepare restart' });
    }
  };

  const handleRegisterPasskey = async () => {
    setNotice(null);
    try {
      const creationOpts = await client.beginWebAuthnRegistration();
      const attestation = await createWebAuthnCredential(creationOpts);
      await client.finishWebAuthnRegistration(attestation);
      setPasskeyHint();
      setNotice({ kind: 'success', text: 'WebAuthn Passkey registered for this browser.' });
      await refreshAll();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Passkey registration failed' });
    }
  };

  const activeDomain = SETTINGS_DOMAINS.find((d) => d.id === section);
  const openSecretsSection = () => selectSection('secrets');

  return (
    <div className="settings-layout" data-testid="settings-hub">
      <aside className="settings-sidebar">
        <nav className="settings-nav" aria-label="Control Plane sections">
          {SETTINGS_DOMAIN_GROUPS.map((groupName) => {
            const entries = SETTINGS_DOMAINS.filter((d) => d.group === groupName);
            if (entries.length === 0) return null;
            return (
              <div key={groupName} className="settings-nav-group">
                <div className="settings-nav-group-label">{groupName}</div>
                {entries.map((s) => (
                  <button
                    key={s.id}
                    type="button"
                    className="settings-nav-item"
                    aria-current={section === s.id ? 'page' : undefined}
                    onClick={() => selectSection(s.id)}
                  >
                    <span className="settings-nav-item-left">
                      <SectionIcon id={s.id} />
                      <span>{s.label}</span>
                    </span>
                    {s.id === 'secrets' && legacySecrets.count > 0 && (
                      <span className="badge badge-warn mono">{legacySecrets.count}</span>
                    )}
                  </button>
                ))}
              </div>
            );
          })}
        </nav>

        {doc && (
          <div className="settings-meta-footer mono" data-testid="settings-revision-meta">
            <div className="settings-meta-row">
              <span>Rev #{doc.active_revision}</span>
              <span>·</span>
              <span>Global #{doc.global_revision}</span>
              <span>·</span>
              <span>Local #{doc.node_local_revision}</span>
            </div>
            <div className="settings-meta-row">
              <span>Mode: {doc.config_mode}</span>
            </div>
          </div>
        )}
      </aside>

      <div className="settings-main">
        <div className="settings-page-header">
          <div>
            <div className="row-actions" style={{ gap: 8 }}>
              <h1 className="settings-page-title">{activeDomain?.label || 'Settings'}</h1>
              {doc?.safe_mode && (
                <span className="badge badge-danger" data-testid="settings-safe-mode-badge">
                  SAFE MODE
                </span>
              )}
            </div>
            {activeDomain?.description && <p className="settings-page-desc">{activeDomain.description}</p>}
          </div>
          <button type="button" className="btn btn-sm" onClick={() => void refreshAll()} disabled={loading}>
            <RefreshIcon size={14} />
            <span>Refresh</span>
          </button>
        </div>

        <DesktopUpdatePanel bridge={client.bridge} />

      {restartWait?.status === 'late' && (
        <div className="banner banner-warn" role="alert" data-testid="restart-late-banner">
          <div className="row-actions">
            <AlertTriangleIcon size={18} />
            <span>{RESTART_LATE_MESSAGE}</span>
          </div>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            onClick={() =>
              void beginRestartWait({
                previousBootId: restartWait.previousBootId,
                revision: restartWait.revision,
                onCommitted: restartWait.onCommitted,
              })
            }
          >
            <RefreshIcon size={14} />
            <span>Try again</span>
          </button>
        </div>
      )}

      {doc?.pending_restart && (
        <div className="banner" role="alert" data-testid="restart-required-banner">
          <div className="row-actions">
            <AlertTriangleIcon size={18} />
            <div>
              <strong>Restart Required</strong> — Restart Aura to activate recent changes:{' '}
              <code className="mono">{(doc.pending_restart_fields || []).join(', ') || 'runtime'}</code>
            </div>
          </div>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={restartWait?.status === 'waiting'}
            onClick={() => void handleRestart()}
          >
            <FingerprintIcon size={15} />
            <span>Restart Daemon</span>
          </button>
        </div>
      )}

      {remoteConfigStale && (
        <div className="banner banner-warn" role="status" data-testid="remote-config-stale-banner">
          <span>Settings updated elsewhere — Reload</span>
          <div className="row-actions" style={{ gap: 6 }}>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => {
                setRemoteConfigStale(false);
                setFormDirty(false);
                setSchemaDirty(false);
                void refreshAll().then(() => {
                  setReloadNonce((n) => n + 1);
                  setFormDirty(false);
                  setSchemaDirty(false);
                });
              }}
            >
              Reload
            </button>
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => setRemoteConfigStale(false)}>
              Dismiss
            </button>
          </div>
        </div>
      )}

      {notice && (
        <div className={`banner ${notice.kind === 'success' ? 'banner-success' : 'banner-danger'}`} role="status">
          <span>{notice.text}</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setNotice(null)}>
            Dismiss
          </button>
        </div>
      )}

      <div
        key={reloadNonce}
        style={{ display: 'flex', flexDirection: 'column', gap: 16 }}
        onChangeCapture={(e) => handleSettingsContentEdit(e.target)}
        onInputCapture={(e) => handleSettingsContentEdit(e.target)}
        onClickCapture={(e) => handleSettingsContentSwitchClick(e.target)}
      >
      {section === 'appearance' ? (
        <div className="card" data-testid="settings-appearance-screen">
          <div className="card-header">
            <div>
              <h2 className="card-title">Appearance &amp; Theme</h2>
              <p className="card-subtitle">
                Customize how Aura looks on this browser or desktop app. These preferences stay local to this device.
              </p>
            </div>
          </div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
            <div className="field">
              <span className="field-label">Color Palette</span>
              <div className="segmented" role="group" aria-label="Color Palette">
                {(
                  [
                    { id: 'graphite', label: 'Graphite' },
                    { id: 'stone', label: 'Stone' },
                    { id: 'pine', label: 'Pine' },
                  ] as const
                ).map((p) => (
                  <button
                    key={p.id}
                    type="button"
                    className="segmented-btn"
                    aria-pressed={palette === p.id}
                    data-testid={`appearance-palette-${p.id}`}
                    onClick={() => onChangePalette?.(p.id)}
                  >
                    {p.label}
                  </button>
                ))}
              </div>
            </div>
            <div className="field">
              <span className="field-label">Theme Mode</span>
              <div className="segmented" role="group" aria-label="Theme Mode">
                {(
                  [
                    { id: 'system', label: 'System' },
                    { id: 'light', label: 'Light' },
                    { id: 'dark', label: 'Dark' },
                  ] as const
                ).map((m) => (
                  <button
                    key={m.id}
                    type="button"
                    className="segmented-btn"
                    aria-pressed={themeMode === m.id}
                    data-testid={`appearance-theme-${m.id}`}
                    onClick={() => onChangeThemeMode?.(m.id)}
                  >
                    {m.label}
                  </button>
                ))}
              </div>
            </div>
          </div>
        </div>
      ) : section === 'aura_astral' ? (
        <AuraAstralSettingsScreen
          client={client}
          doc={doc}
          deviceId={deviceId}
          onApplyPatch={(patch, reason, onCommitted) =>
            applyWithOptionalPasskey(patch, reason, undefined, onCommitted)
          }
          onOpenModels={() => selectSection('models')}
          onNotice={setNotice}
        />
      ) : section === 'remote_access' ? (
        <RemoteAccessSettingsPanel
          client={client}
          doc={doc}
          approvals={approvals}
          latestPushFrame={latestPushFrame}
          onResolveApproval={onResolveApproval}
          onApplyPatch={(patch, reason, onCommitted) => {
            const channels = patch.channels as Record<string, Record<string, unknown>> | undefined;
            const isPushGlobal = Boolean(channels?.app?.push) && !channels?.app?.relay && channels?.app?.phone_address === undefined;
            return applyWithOptionalPasskey(patch, reason, isPushGlobal ? 'global' : 'node_local', onCommitted);
          }}
          onRefreshConfig={refreshAll}
          onNotice={setNotice}
        />
      ) : section === 'projects' ? (
        <ProjectsSettingsScreen
          client={client}
          deviceId={deviceId}
          personas={personas}
          nodeTargets={nodeTargets || []}
          projects={projects}
          onProjectsChanged={onProjectsChanged || (async () => undefined)}
          onOpenNewProject={onOpenNewProject || (() => undefined)}
          onOpenPairNode={() => selectSection('nodes')}
          onNotice={setNotice}
        />
      ) : section === 'sessions_devices' ? (
        <SessionsSettingsScreen
          client={client}
          currentDeviceId={deviceId}
          canLetBrowserIn={canLetBrowserIn}
          browserLoginPendingActive={browserLoginPendingActive}
          nodeTargets={nodeTargets}
          onBeforeSignOutCurrent={onBeforeSignOutCurrent}
          onSignedOutCurrent={onSignedOutCurrent}
          onOpenConnectPhone={() => selectSection('remote_access')}
          onNotice={setNotice}
        />
      ) : section === 'nodes' ? (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
          <NodesSettingsScreen
            client={client}
            initialTargets={nodeTargets}
            onTargetsUpdated={onTargetsUpdated}
            onNotice={setNotice}
          />
          {doc && activeDomain?.schemaPanelSections && (
            <SchemaDomainPanel
              title="Nodes, Smart Home, Ambient & Canvas Config"
              subtitle="Schema-driven configuration for node execution, ambient sensors, canvas, and smart home integrations."
              sectionNames={activeDomain.schemaPanelSections}
              doc={doc}
              schema={schema}
              secrets={secrets}
              onValidatePatch={(patch, ms) => client.validatePatch(doc.active_revision, patch, ms)}
              onApplyPatch={(patch, reason, ms) => applyWithOptionalPasskey(patch, reason, ms)}
              onOpenSecretMigration={openSecretsSection}
              onDirtyChange={setSchemaDirty}
            />
          )}
        </div>
      ) : section === 'mesh_sync' ? (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
          <MeshSettingsScreen
            client={client}
            deviceId={deviceId}
            meshStatus={meshStatus}
            initialTargets={nodeTargets}
            onTargetsUpdated={onTargetsUpdated}
          />
          {doc && activeDomain?.schemaPanelSections && (
            <SchemaDomainPanel
              title="Mesh, Archive & Sync Config"
              subtitle="Configure multi-device sync, archive retention, and Git/object sync."
              sectionNames={activeDomain.schemaPanelSections}
              doc={doc}
              schema={schema}
              secrets={secrets}
              onValidatePatch={(patch, ms) => client.validatePatch(doc.active_revision, patch, ms)}
              onApplyPatch={(patch, reason, ms) => applyWithOptionalPasskey(patch, reason, ms)}
              onOpenSecretMigration={openSecretsSection}
              onDirtyChange={setSchemaDirty}
            />
          )}
        </div>
      ) : loading && !doc ? (
        <CardSkeleton label="Loading Control Plane" />
      ) : (
        <>

          {doc && section === 'models' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
              <ModelsScreen
                key={`models-${doc.active_revision}`}
                doc={doc}
                secrets={secrets}
                onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
                onTestConnection={handleTestConnection}
                onDiscoverModels={handleDiscoverModels}
                onPutSecret={handlePutSecret}
                onOpenSecretMigration={openSecretsSection}
              />
              {schema?.properties?.usage && (
                <SchemaDomainPanel
                  title="Advanced Usage & Pool Caps"
                  subtitle="Fine-grained per-pool budgets and ledger limits."
                  sectionNames={['usage']}
                  doc={doc}
                  schema={schema}
                  secrets={secrets}
                  onValidatePatch={(patch, ms) => client.validatePatch(doc.active_revision, patch, ms)}
                  onApplyPatch={(patch, reason, ms) => applyWithOptionalPasskey(patch, reason, ms)}
                  onOpenSecretMigration={openSecretsSection}
                  onDirtyChange={setSchemaDirty}
                />
              )}
            </div>
          )}

          {doc && section === 'personas' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
              <PersonasScreen
                doc={doc}
                personas={personas}
                avatarProfiles={avatarProfiles}
                loadCapabilitiesCatalog={() => client.getPersonaCapabilitiesCatalog()}
                onApplyPatch={(patch, reason, onCommitted) =>
                  applyWithOptionalPasskey(patch, reason, undefined, async () => {
                    if (onCommitted) {
                      await onCommitted();
                    }
                    if (onPersonasChanged) {
                      await onPersonasChanged();
                    }
                  })
                }
                onSaveAvatar={async (agentId, payload) => {
                  try {
                    const res = await client.setAvatarProfile(agentId, payload);
                    const saved = (res.profile || {}) as Partial<AvatarProfileRecord>;
                    setAvatarProfiles((prev) => [
                      ...prev.filter((p) => p.agent_id !== agentId),
                      {
                        agent_id: agentId,
                        preset_id: String(saved.preset_id || payload.preset_id),
                        display_scope: String(saved.display_scope || payload.display_scope),
                        render_quality: String(saved.render_quality || payload.render_quality),
                        accent_token: String(saved.accent_token || payload.accent_token),
                      },
                    ]);
                    if (onPersonasChanged) {
                      await onPersonasChanged();
                    }
                    setNotice({ kind: 'success', text: `Updated avatar profile for ${agentId}.` });
                  } catch (err) {
                    const msg = err instanceof Error ? err.message : 'Failed to save avatar profile';
                    setNotice({ kind: 'danger', text: msg });
                    throw err;
                  }
                }}
              />
              {activeDomain?.schemaPanelSections && (
                <SchemaDomainPanel
                  title="Channel Bindings, Delegation & Command Center"
                  subtitle="Configure persona channel bindings, delegation fan-out limits, background worker budgets, and Command Center."
                  sectionNames={activeDomain.schemaPanelSections}
                  doc={doc}
                  schema={schema}
                  secrets={secrets}
                  onValidatePatch={(patch, ms) => client.validatePatch(doc.active_revision, patch, ms)}
                  onApplyPatch={(patch, reason, ms) => applyWithOptionalPasskey(patch, reason, ms)}
                  onOpenSecretMigration={openSecretsSection}
                  onDirtyChange={setSchemaDirty}
                />
              )}
            </div>
          )}

          {doc && section === 'secrets' && (
            <SecretsScreen
              key={`secrets-${doc.active_revision}`}
              secrets={secrets}
              legacySecrets={legacySecrets}
              onPutSecret={handlePutSecret}
              onDeleteSecret={handleDeleteSecret}
              onMigrateLegacySecrets={handleMigrateLegacySecrets}
              onRefreshLegacy={refreshAll}
            />
          )}

          {doc && section === 'channels' && (
            <ChannelsScreen
              key={`channels-${doc.active_revision}`}
              doc={doc}
              schema={schema}
              secrets={secrets}
              personas={personas}
              onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
              onPutSecret={async (name, value) => {
                const ok = await handlePutSecret(name, value, 'global');
                if (!ok) {
                  throw new Error('Secret save was cancelled.');
                }
              }}
              onTestConnection={handleTestConnection}
              onOpenSecretMigration={openSecretsSection}
            />
          )}

          {doc && section === 'self_improvement' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
              <SelfImprovementScreen
                key={`si-${doc.active_revision}`}
                doc={doc}
                schema={schema}
                secrets={secrets}
                onValidatePatch={(patch) => client.validatePatch(doc.active_revision, patch)}
                onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
                onOpenSecretMigration={openSecretsSection}
              />
              {activeDomain?.schemaPanelSections && (
                <SchemaDomainPanel
                  title="Limitations Journal"
                  subtitle="Configure limitation tracking and evaluation promotion settings."
                  sectionNames={activeDomain.schemaPanelSections}
                  doc={doc}
                  schema={schema}
                  secrets={secrets}
                  onValidatePatch={(patch, ms) => client.validatePatch(doc.active_revision, patch, ms)}
                  onApplyPatch={(patch, reason, ms) => applyWithOptionalPasskey(patch, reason, ms)}
                  onOpenSecretMigration={openSecretsSection}
                  onDirtyChange={setSchemaDirty}
                />
              )}
            </div>
          )}

          {doc &&
            (section === 'memory' ||
              section === 'voice_media' ||
              section === 'tools_extensions' ||
              section === 'fiduciary_privacy' ||
              section === 'operations_runtime') && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
                {section === 'tools_extensions' && (
                  <IntegrationsTrustPanel client={client} deviceId={deviceId} />
                )}
                {section === 'fiduciary_privacy' && (
                  <FiduciaryPrivacyPanel client={client} deviceId={deviceId} />
                )}
                {section === 'operations_runtime' && (
                  <ServerUpdatePanel
                    client={client}
                    deviceId={deviceId}
                    latestSystemUpdateFrame={latestSystemUpdateFrame}
                  />
                )}
                {activeDomain?.schemaPanelSections && (
                  <SchemaDomainPanel
                    key={`${section}-${doc.active_revision}`}
                    title={activeDomain.label}
                    subtitle={activeDomain.description}
                    sectionNames={activeDomain.schemaPanelSections}
                    doc={doc}
                    schema={schema}
                    secrets={secrets}
                    onValidatePatch={(patch, ms) => client.validatePatch(doc.active_revision, patch, ms)}
                    onApplyPatch={(patch, reason, ms) => applyWithOptionalPasskey(patch, reason, ms)}
                    onOpenSecretMigration={openSecretsSection}
                    onDirtyChange={setSchemaDirty}
                  />
                )}
              </div>
            )}

          {doc && section === 'security_reviewer' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
              <SecurityScreen
                key={`security-${doc.active_revision}`}
                client={client}
                deviceId={deviceId}
                doc={doc}
                passkeys={passkeys}
                latestSecurityFrame={latestSecurityFrame}
                onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
                onRegisterPasskey={handleRegisterPasskey}
              />
              {activeDomain?.schemaPanelSections && (
                <SchemaDomainPanel
                  title="Policy Hooks & Purchases"
                  subtitle="Advanced guardrail hooks and spending purchase limits."
                  sectionNames={activeDomain.schemaPanelSections}
                  doc={doc}
                  schema={schema}
                  secrets={secrets}
                  onValidatePatch={(patch, ms) => client.validatePatch(doc.active_revision, patch, ms)}
                  onApplyPatch={(patch, reason, ms) => applyWithOptionalPasskey(patch, reason, ms)}
                  onOpenSecretMigration={openSecretsSection}
                  onDirtyChange={setSchemaDirty}
                />
              )}
            </div>
          )}

          {doc && section === 'proactive_broadcast' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
              <BroadcastScreen
                key={`broadcast-${doc.active_revision}`}
                doc={doc}
                onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
              />
              {activeDomain?.schemaPanelSections && (
                <SchemaDomainPanel
                  title="Proactive Briefs, Scheduler & Goals"
                  subtitle="Configure morning/evening brief times, proactive sources, scheduler limits, and durable goals."
                  sectionNames={activeDomain.schemaPanelSections}
                  doc={doc}
                  schema={schema}
                  secrets={secrets}
                  onValidatePatch={(patch, ms) => client.validatePatch(doc.active_revision, patch, ms)}
                  onApplyPatch={(patch, reason, ms) => applyWithOptionalPasskey(patch, reason, ms)}
                  onOpenSecretMigration={openSecretsSection}
                  onDirtyChange={setSchemaDirty}
                />
              )}
            </div>
          )}

          {doc && section === 'all_settings' && (
            <AdvancedInspectorScreen
              key={`advanced-${doc.active_revision}`}
              doc={doc}
              schema={schema}
              schemaETag={schemaETag}
              secrets={secrets}
              onValidatePatch={(patch, ms) => client.validatePatch(doc.active_revision, patch, ms)}
              onApplyPatch={(patch, reason, ms) => applyWithOptionalPasskey(patch, reason, ms)}
              onExportYAML={async () => (await client.exportYAML()).yaml}
              onImportYAML={handleImportYAML}
              onOpenSecretMigration={openSecretsSection}
            />
          )}

          {doc && section === 'revisions' && (
            <RevisionsScreen
              activeRevision={doc.active_revision}
              revisions={revisions}
              onRollback={handleRollback}
            />
          )}
        </>
      )}
      </div>
      </div>

      <PasskeyModal
        open={passkeyModal !== null}
        title={passkeyModal?.title || ''}
        description={passkeyModal?.description || ''}
        reasons={passkeyModal?.reasons}
        diffs={passkeyModal?.diffs}
        confirmLabel={passkeyModal?.confirmLabel}
        secondaryConfirmLabel={passkeyModal?.secondaryConfirmLabel}
        onConfirm={async () => {
          if (passkeyModal) {
            await passkeyModal.execute();
          }
        }}
        onSecondaryConfirm={
          passkeyModal?.executeSecondary
            ? async () => {
                await passkeyModal.executeSecondary?.();
              }
            : undefined
        }
        onCancel={() => {
          const pending = passkeyModal;
          setPasskeyModal(null);
          pending?.onCancel?.();
        }}
      />
    </div>
  );
}
