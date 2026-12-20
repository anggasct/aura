import { useCallback, useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  ConfigDocumentResponse,
  ConfigRevision,
  FieldDiff,
  JsonSchemaNode,
  MeshStatusSummary,
  NodeTarget,
  PersonaSummary,
  ProjectView,
  SecretMeta,
  SettingsSection,
  WebAuthnCredentialInfo,
} from '../../api/types';
import {
  AlertTriangleIcon,
  ClockBellIcon,
  CpuIcon,
  FingerprintIcon,
  FolderIcon,
  GlobeIcon,
  HistoryIcon,
  KeyVaultIcon,
  RadioIcon,
  RefreshIcon,
  ServerNodeIcon,
  ShieldLockIcon,
  SlidersIcon,
  UsersIcon,
} from '../../components/Icons';
import { PasskeyModal } from '../../components/PasskeyModal';
import { CardSkeleton } from '../../components/PhaseProgress';
import { canonicalJson, sha256Hex } from '../../platform/crypto';
import { createWebAuthnCredential } from '../../platform/webauthn';
import { AdvancedInspectorScreen } from './AdvancedInspectorScreen';
import { BroadcastScreen } from './BroadcastScreen';
import { ChannelsScreen } from './ChannelsScreen';
import { MeshSettingsScreen } from './MeshSettingsScreen';
import { ModelsScreen } from './ModelsScreen';
import { NodesSettingsScreen } from './NodesSettingsScreen';
import { PersonasScreen } from './PersonasScreen';
import { ProjectsSettingsScreen } from './ProjectsSettingsScreen';
import { RevisionsScreen } from './RevisionsScreen';
import { SecretsScreen } from './SecretsScreen';
import { SecurityScreen } from './SecurityScreen';

interface SettingsHubProps {
  client: AuraWorkspaceClient;
  initialSection?: SettingsSection;
  deviceId?: string;
  meshStatus?: MeshStatusSummary;
  personas?: PersonaSummary[];
  nodeTargets?: NodeTarget[];
  projects?: ProjectView[];
  onProjectsChanged?: () => Promise<void>;
  onOpenNewProject?: () => void;
  onTargetsUpdated?: (targets: NodeTarget[]) => void;
  onSectionChange?: (section: SettingsSection) => void;
}

interface PendingPasskeyAction {
  title: string;
  description: string;
  reasons: string[];
  diffs: FieldDiff[];
  execute: () => Promise<void>;
}

const SECTIONS: Array<{ id: SettingsSection; label: string }> = [
  { id: 'projects', label: 'Projects' },
  { id: 'models', label: 'Models & Budget' },
  { id: 'personas', label: 'Personas & Staff' },
  { id: 'nodes', label: 'Devices & Nodes' },
  { id: 'mesh', label: 'Mesh & Sync' },
  { id: 'secrets', label: 'Secrets Vault' },
  { id: 'channels', label: 'Channels' },
  { id: 'security', label: 'Security & Approvals' },
  { id: 'broadcast', label: 'Broadcast' },
  { id: 'advanced', label: 'Advanced Inspector' },
  { id: 'revisions', label: 'Revisions' },
];

function SectionIcon({ id }: { id: SettingsSection }) {
  switch (id) {
    case 'projects':
      return <FolderIcon size={15} />;
    case 'models':
      return <CpuIcon size={15} />;
    case 'personas':
      return <UsersIcon size={15} />;
    case 'nodes':
      return <ServerNodeIcon size={15} />;
    case 'mesh':
      return <GlobeIcon size={15} />;
    case 'secrets':
      return <KeyVaultIcon size={15} />;
    case 'channels':
      return <RadioIcon size={15} />;
    case 'security':
      return <ShieldLockIcon size={15} />;
    case 'broadcast':
      return <ClockBellIcon size={15} />;
    case 'advanced':
      return <SlidersIcon size={15} />;
    case 'revisions':
      return <HistoryIcon size={15} />;
  }
}

export function SettingsHub({
  client,
  initialSection = 'models',
  deviceId = '',
  meshStatus,
  personas = [],
  nodeTargets,
  projects = [],
  onProjectsChanged,
  onOpenNewProject,
  onTargetsUpdated,
  onSectionChange,
}: SettingsHubProps) {
  const [section, setSection] = useState<SettingsSection>(initialSection);
  const [doc, setDoc] = useState<ConfigDocumentResponse | null>(null);
  const [schema, setSchema] = useState<JsonSchemaNode | null>(null);
  const [schemaETag, setSchemaETag] = useState<string | null>(null);
  const [secrets, setSecrets] = useState<SecretMeta[]>([]);
  const [revisions, setRevisions] = useState<ConfigRevision[]>([]);
  const [passkeys, setPasskeys] = useState<WebAuthnCredentialInfo[]>([]);
  const [loading, setLoading] = useState(true);
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);
  const [passkeyModal, setPasskeyModal] = useState<PendingPasskeyAction | null>(null);

  useEffect(() => {
    setSection(initialSection);
  }, [initialSection]);

  const refreshAll = useCallback(async () => {
    setLoading(true);
    try {
      const [cfgDoc, schemaRes, secList, revList, pkList] = await Promise.all([
        client.getConfig(),
        client.getSchema().catch(() => ({ schema: null, etag: null })),
        client.listSecrets().catch(() => []),
        client.listRevisions(50).catch(() => []),
        client.listWebAuthnCredentials().catch(() => []),
      ]);
      setDoc(cfgDoc);
      setSchema(schemaRes.schema);
      setSchemaETag(schemaRes.etag);
      setSecrets(secList);
      setRevisions(revList);
      setPasskeys(pkList);
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to load configuration' });
    } finally {
      setLoading(false);
    }
  }, [client]);

  useEffect(() => {
    void refreshAll();
  }, [refreshAll]);

  const selectSection = (next: SettingsSection) => {
    setSection(next);
    onSectionChange?.(next);
  };

  const applyWithOptionalPasskey = async (
    patch: Record<string, unknown>,
    reason: string,
    meshScope?: 'global' | 'node_local',
  ) => {
    if (!doc) return;
    setNotice(null);
    const plan = await client.validatePatch(doc.active_revision, patch, meshScope);
    if (!plan.valid) {
      const msg = (plan.errors || []).map((e) => `${e.path}: ${e.message}`).join('; ') || 'Validation failed';
      setNotice({ kind: 'danger', text: msg });
      return;
    }
    if (!plan.biometric_required) {
      const res = await client.applyPatch({
        baseRevision: doc.active_revision,
        patch,
        meshScope,
        reason,
      });
      setNotice({
        kind: 'success',
        text: `Committed revision #${res.revision} (${res.reloaded_subsystems?.join(', ') || 'applied'}).`,
      });
      await refreshAll();
      return;
    }

    setPasskeyModal({
      title: 'Confirm Protected Configuration Change',
      description: 'Verify with your WebAuthn Passkey to sign this revision under aura-config-apply-v1.',
      reasons: plan.biometric_reasons || [],
      diffs: plan.diff,
      execute: async () => {
        const ch = await client.issueChallenge('config_apply', doc.active_revision, plan.canonical_patch_sha256);
        const proof = await client.bridge.signUnlockChallenge({
          domain: 'config',
          nonce: ch.nonce,
          deviceId: ch.device_id,
          baseRevision: ch.base_revision,
          payloadSha256: ch.payload_sha256,
          webauthnOptions: ch.webauthn_options,
        });
        const res = await client.applyPatch({
          baseRevision: doc.active_revision,
          patch,
          meshScope,
          reason,
          unlockProof: proof,
        });
        setPasskeyModal(null);
        setNotice({ kind: 'success', text: `Verified revision #${res.revision} committed.` });
        await refreshAll();
      },
    });
  };

  const handlePutSecret = async (name: string, value: string, meshScope: 'global' | 'node_local') => {
    if (!doc) return;
    setNotice(null);
    const payloadSHA = await sha256Hex(canonicalJson({ name, mesh_scope: meshScope }));
    setPasskeyModal({
      title: `Write Vault Secret vault://${name}`,
      description: 'Every secret write or rotation requires WebAuthn Passkey verification.',
      reasons: ['secret_write'],
      diffs: [],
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
      },
    });
  };

  const handleDeleteSecret = async (name: string) => {
    if (!doc) return;
    setNotice(null);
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
  };

  const handleRollback = async (targetRevision: number) => {
    if (!doc) return;
    setNotice(null);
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
  };

  const handleImportYAML = async (yaml: string) => {
    if (!doc) return;
    setNotice(null);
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
  };

  const handleRestart = async () => {
    if (!doc) return;
    setNotice(null);
    const reason = 'activate pending tier 2 changes';
    const payloadSHA = await sha256Hex(canonicalJson({ action: 'system_restart', reason }));
    setPasskeyModal({
      title: 'Restart Aura Daemon',
      description: 'Gracefully drains active turns and restarts to activate pending Tier 2 changes.',
      reasons: ['system_restart'],
      diffs: [],
      execute: async () => {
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
        setPasskeyModal(null);
        setNotice({ kind: 'success', text: 'Graceful restart scheduled.' });
      },
    });
  };

  const handleRegisterPasskey = async () => {
    setNotice(null);
    try {
      const creationOpts = await client.beginWebAuthnRegistration();
      const attestation = await createWebAuthnCredential(creationOpts);
      await client.finishWebAuthnRegistration(attestation);
      setNotice({ kind: 'success', text: 'WebAuthn Passkey registered for this browser.' });
      await refreshAll();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Passkey registration failed' });
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="settings-hub">
      <div className="card-header">
        <div className="topbar-meta">
          {doc && (
            <>
              <span className="badge badge-accent mono">Rev #{doc.active_revision}</span>
              <span className="badge badge-global mono">Global #{doc.global_revision}</span>
              <span className="badge badge-node mono">Local #{doc.node_local_revision}</span>
              <span className="badge mono">{doc.config_mode}</span>
              {doc.safe_mode && <span className="badge badge-danger">SAFE MODE</span>}
            </>
          )}
        </div>
        <button type="button" className="btn btn-sm" onClick={() => void refreshAll()} disabled={loading}>
          <RefreshIcon size={14} />
          <span>Refresh</span>
        </button>
      </div>

      <nav className="settings-tabs" aria-label="Control Plane sections">
        {SECTIONS.map((s) => (
          <button
            key={s.id}
            type="button"
            className={`btn btn-sm ${section === s.id ? 'btn-primary' : ''}`}
            aria-current={section === s.id ? 'page' : undefined}
            onClick={() => selectSection(s.id)}
          >
            <SectionIcon id={s.id} />
            <span>{s.label}</span>
          </button>
        ))}
      </nav>

      {doc?.pending_restart && (
        <div className="banner" role="alert" data-testid="restart-required-banner">
          <div className="row-actions">
            <AlertTriangleIcon size={18} />
            <div>
              <strong>Restart Required</strong> — Pending Tier 2 changes:{' '}
              <code className="mono">{(doc.pending_restart_fields || []).join(', ') || 'runtime'}</code>
            </div>
          </div>
          <button type="button" className="btn btn-primary btn-sm" onClick={() => void handleRestart()}>
            <FingerprintIcon size={15} />
            <span>Restart Daemon</span>
          </button>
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

      {section === 'projects' ? (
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
      ) : section === 'nodes' ? (
        <NodesSettingsScreen
          client={client}
          initialTargets={nodeTargets}
          onTargetsUpdated={onTargetsUpdated}
          onNotice={setNotice}
        />
      ) : section === 'mesh' ? (
        <MeshSettingsScreen
          client={client}
          meshStatus={meshStatus}
          initialTargets={nodeTargets}
          onTargetsUpdated={onTargetsUpdated}
        />
      ) : loading && !doc ? (
        <CardSkeleton label="Loading Control Plane" />
      ) : doc ? (
        <>
          {section === 'models' && (
            <ModelsScreen
              key={`models-${doc.active_revision}`}
              doc={doc}
              secrets={secrets}
              onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
              onTestConnection={(params) => client.testConnection(params)}
              onDiscoverModels={(params) => client.discoverModels(params)}
            />
          )}
          {section === 'personas' && (
            <PersonasScreen
              key={`personas-${doc.active_revision}`}
              doc={doc}
              onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
              onSaveAvatar={async (agentId, payload) => {
                await client.setAvatarProfile(agentId, payload);
              }}
            />
          )}
          {section === 'secrets' && (
            <SecretsScreen
              key={`secrets-${doc.active_revision}`}
              secrets={secrets}
              onPutSecret={handlePutSecret}
              onDeleteSecret={handleDeleteSecret}
            />
          )}
          {section === 'channels' && (
            <ChannelsScreen
              key={`channels-${doc.active_revision}`}
              doc={doc}
              secrets={secrets}
              onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
              onTestConnection={(params) => client.testConnection(params)}
            />
          )}
          {section === 'security' && (
            <SecurityScreen
              key={`security-${doc.active_revision}`}
              doc={doc}
              passkeys={passkeys}
              onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
              onRegisterPasskey={handleRegisterPasskey}
            />
          )}
          {section === 'broadcast' && (
            <BroadcastScreen
              key={`broadcast-${doc.active_revision}`}
              doc={doc}
              onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
            />
          )}
          {section === 'advanced' && (
            <AdvancedInspectorScreen
              key={`advanced-${doc.active_revision}`}
              doc={doc}
              schema={schema}
              schemaETag={schemaETag}
              onValidatePatch={(patch, ms) => client.validatePatch(doc.active_revision, patch, ms)}
              onApplyPatch={(patch, reason, ms) => applyWithOptionalPasskey(patch, reason, ms)}
              onExportYAML={async () => (await client.exportYAML()).yaml}
              onImportYAML={handleImportYAML}
            />
          )}
          {section === 'revisions' && (
            <RevisionsScreen
              activeRevision={doc.active_revision}
              revisions={revisions}
              onRollback={handleRollback}
            />
          )}
        </>
      ) : null}

      <PasskeyModal
        open={passkeyModal !== null}
        title={passkeyModal?.title || ''}
        description={passkeyModal?.description || ''}
        reasons={passkeyModal?.reasons}
        diffs={passkeyModal?.diffs}
        onConfirm={async () => {
          if (passkeyModal) {
            await passkeyModal.execute();
          }
        }}
        onCancel={() => setPasskeyModal(null)}
      />
    </div>
  );
}
