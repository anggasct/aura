import { useCallback, useEffect, useMemo, useState } from 'react';
import { AuraControlClient, canonicalJson, sha256Hex } from './api/client';
import type {
  ConfigDocumentResponse,
  ConfigRevision,
  FieldDiff,
  JsonSchemaNode,
  NavScreen,
  SecretMeta,
  WebAuthnCredentialInfo,
} from './api/types';
import { createWebAuthnCredential, getWebAuthnUnlockProof } from './api/webauthn';
import {
  AlertTriangleIcon,
  ClockBellIcon,
  CpuIcon,
  FingerprintIcon,
  HistoryIcon,
  KeyVaultIcon,
  MoonIcon,
  RadioIcon,
  RefreshIcon,
  ShieldLockIcon,
  SlidersIcon,
  SunIcon,
  UsersIcon,
} from './components/Icons';
import { PasskeyModal } from './components/PasskeyModal';
import { CardSkeleton } from './components/PhaseProgress';
import { SetupWizard } from './components/SetupWizard';
import { AdvancedInspectorScreen } from './screens/AdvancedInspectorScreen';
import { BroadcastScreen } from './screens/BroadcastScreen';
import { ChannelsScreen } from './screens/ChannelsScreen';
import { ModelsScreen } from './screens/ModelsScreen';
import { PersonasScreen } from './screens/PersonasScreen';
import { RevisionsScreen } from './screens/RevisionsScreen';
import { SecretsScreen } from './screens/SecretsScreen';
import { SecurityScreen } from './screens/SecurityScreen';

const SESSION_TOKEN_KEY = 'aura_admin_bearer_token';

interface PendingPasskeyAction {
  title: string;
  description: string;
  reasons: string[];
  diffs: FieldDiff[];
  execute: () => Promise<void>;
}

const NAV_ITEMS: Array<{ id: NavScreen; label: string; group: 'curated' | 'advanced' }> = [
  { id: 'models', label: 'Models & Budget', group: 'curated' },
  { id: 'personas', label: 'Personas & Staff', group: 'curated' },
  { id: 'secrets', label: 'Secrets Vault', group: 'curated' },
  { id: 'channels', label: 'Channels', group: 'curated' },
  { id: 'security', label: 'Security & Approvals', group: 'curated' },
  { id: 'broadcast', label: 'Broadcast & Quiet Hours', group: 'curated' },
  { id: 'advanced', label: 'Advanced Inspector', group: 'advanced' },
  { id: 'revisions', label: 'Revision History', group: 'advanced' },
];

function NavIcon({ id }: { id: NavScreen }) {
  switch (id) {
    case 'models':
      return <CpuIcon />;
    case 'personas':
      return <UsersIcon />;
    case 'secrets':
      return <KeyVaultIcon />;
    case 'channels':
      return <RadioIcon />;
    case 'security':
      return <ShieldLockIcon />;
    case 'broadcast':
      return <ClockBellIcon />;
    case 'advanced':
      return <SlidersIcon />;
    case 'revisions':
      return <HistoryIcon />;
  }
}

export function App({ initialClient }: { initialClient?: AuraControlClient }) {
  const client = useMemo(() => {
    if (initialClient) return initialClient;
    const saved = typeof sessionStorage !== 'undefined' ? sessionStorage.getItem(SESSION_TOKEN_KEY) || '' : '';
    return new AuraControlClient(saved);
  }, [initialClient]);

  const [isSetupRoute, setIsSetupRoute] = useState(() =>
    typeof window !== 'undefined' && window.location.pathname.startsWith('/setup'),
  );
  const [token, setToken] = useState(() => client.getToken());
  const [tokenInput, setTokenInput] = useState('');
  const [theme, setTheme] = useState<'light' | 'dark'>('light');
  const [screen, setScreen] = useState<NavScreen>('models');

  const [doc, setDoc] = useState<ConfigDocumentResponse | null>(null);
  const [schema, setSchema] = useState<JsonSchemaNode | null>(null);
  const [schemaETag, setSchemaETag] = useState<string | null>(null);
  const [secrets, setSecrets] = useState<SecretMeta[]>([]);
  const [revisions, setRevisions] = useState<ConfigRevision[]>([]);
  const [passkeys, setPasskeys] = useState<WebAuthnCredentialInfo[]>([]);
  const [loading, setLoading] = useState(false);
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);
  const [passkeyModal, setPasskeyModal] = useState<PendingPasskeyAction | null>(null);

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme);
  }, [theme]);

  const refreshAll = useCallback(async () => {
    if (!client.getToken()) return;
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
    if (!isSetupRoute && token) {
      void refreshAll();
    }
  }, [isSetupRoute, token, refreshAll]);

  const handleSignIn = (newToken: string) => {
    const trimmed = newToken.trim();
    if (!trimmed) return;
    client.setToken(trimmed);
    setToken(trimmed);
    if (typeof sessionStorage !== 'undefined') {
      sessionStorage.setItem(SESSION_TOKEN_KEY, trimmed);
    }
    setIsSetupRoute(false);
    if (window.location.pathname.startsWith('/setup')) {
      window.history.replaceState({}, '', '/');
    }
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
      setNotice({ kind: 'success', text: `Committed revision #${res.revision} (${res.reloaded_subsystems?.join(', ') || 'applied'}).` });
      await refreshAll();
      return;
    }

    setPasskeyModal({
      title: 'Confirm Protected Configuration Change',
      description: 'Touch your WebAuthn Passkey to sign this revision under aura-config-apply-v1.',
      reasons: plan.biometric_reasons || [],
      diffs: plan.diff,
      execute: async () => {
        const ch = await client.issueChallenge('config_apply', doc.active_revision, plan.canonical_patch_sha256);
        if (!ch.webauthn_options) {
          throw new Error('No WebAuthn Passkey registered on this browser. Register one under Security & Approvals.');
        }
        const proof = await getWebAuthnUnlockProof(ch.nonce, ch.webauthn_options);
        const res = await client.applyPatch({
          baseRevision: doc.active_revision,
          patch,
          meshScope,
          reason,
          unlockProof: proof,
        });
        setPasskeyModal(null);
        setNotice({ kind: 'success', text: `Passkey-verified revision #${res.revision} committed.` });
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
        if (!ch.webauthn_options) {
          throw new Error('No WebAuthn Passkey registered on this browser.');
        }
        const proof = await getWebAuthnUnlockProof(ch.nonce, ch.webauthn_options);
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
        if (!ch.webauthn_options) {
          throw new Error('No WebAuthn Passkey registered on this browser.');
        }
        const proof = await getWebAuthnUnlockProof(ch.nonce, ch.webauthn_options);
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
        const proof = ch.webauthn_options ? await getWebAuthnUnlockProof(ch.nonce, ch.webauthn_options) : undefined;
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
        const proof = ch.webauthn_options ? await getWebAuthnUnlockProof(ch.nonce, ch.webauthn_options) : undefined;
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
        if (!ch.webauthn_options) {
          throw new Error('WebAuthn Passkey is required to restart the daemon.');
        }
        const proof = await getWebAuthnUnlockProof(ch.nonce, ch.webauthn_options);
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

  if (isSetupRoute) {
    return (
      <SetupWizard
        client={client}
        onComplete={(newToken) => handleSignIn(newToken)}
        onAlreadyClaimed={() => {
          setIsSetupRoute(false);
          window.history.replaceState({}, '', '/');
        }}
      />
    );
  }

  if (!token) {
    return (
      <div className="wizard-shell">
        <div className="card wizard-card" style={{ maxWidth: 480 }}>
          <div className="brand-mark">
            <div className="brand-glyph">A</div>
            <div>
              <div className="brand-title">Aura Control Plane</div>
              <div className="brand-sub">Owner Device Authentication (:8285)</div>
            </div>
          </div>
          <p className="card-subtitle">
            Enter your paired owner device bearer token (<code className="mono">config_admin</code> capability) or open
            the first-run Setup Wizard.
          </p>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              handleSignIn(tokenInput);
            }}
            style={{ display: 'flex', flexDirection: 'column', gap: 14 }}
          >
            <div className="field">
              <label className="field-label" htmlFor="operator-token">
                Owner Device Bearer Token
              </label>
              <input
                id="operator-token"
                type="password"
                className="input mono"
                value={tokenInput}
                onChange={(e) => setTokenInput(e.target.value)}
                placeholder="Paste bearer token"
                autoComplete="off"
              />
            </div>
            <div className="row-actions" style={{ justifyContent: 'space-between' }}>
              <button type="button" className="btn" onClick={() => setIsSetupRoute(true)}>
                First-Run Setup Wizard
              </button>
              <button type="submit" className="btn btn-primary" disabled={!tokenInput.trim()}>
                Connect
              </button>
            </div>
          </form>
        </div>
      </div>
    );
  }

  return (
    <div className="app-shell">
      <aside className="sidebar" aria-label="Control Plane Navigation">
        <div className="brand-header">
          <div className="brand-mark">
            <div className="brand-glyph">A</div>
            <div>
              <div className="brand-title">Aura</div>
              <div className="brand-sub">Control Plane</div>
            </div>
          </div>
          <button
            type="button"
            className="btn btn-ghost"
            style={{ padding: '0 12px' }}
            aria-label={theme === 'light' ? 'Switch to dark theme' : 'Switch to light theme'}
            onClick={() => setTheme((t) => (t === 'light' ? 'dark' : 'light'))}
          >
            {theme === 'light' ? <MoonIcon /> : <SunIcon />}
          </button>
        </div>

        <div>
          <div className="nav-group-label">Configuration</div>
          <nav className="nav-list">
            {NAV_ITEMS.filter((i) => i.group === 'curated').map((item) => (
              <button
                key={item.id}
                type="button"
                className="nav-item"
                aria-current={screen === item.id ? 'page' : undefined}
                onClick={() => setScreen(item.id)}
              >
                <NavIcon id={item.id} />
                <span>{item.label}</span>
              </button>
            ))}
          </nav>
        </div>

        <div>
          <div className="nav-group-label">Inspector &amp; Audit</div>
          <nav className="nav-list">
            {NAV_ITEMS.filter((i) => i.group === 'advanced').map((item) => (
              <button
                key={item.id}
                type="button"
                className="nav-item"
                aria-current={screen === item.id ? 'page' : undefined}
                onClick={() => setScreen(item.id)}
              >
                <NavIcon id={item.id} />
                <span>{item.label}</span>
              </button>
            ))}
          </nav>
        </div>
      </aside>

      <div className="main-area">
        <header className="topbar">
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
          <div className="row-actions">
            <button type="button" className="btn" onClick={() => void refreshAll()} disabled={loading}>
              <RefreshIcon size={16} />
              <span>Refresh</span>
            </button>
          </div>
        </header>

        <main className="content-body">
          {doc?.pending_restart && (
            <div className="banner" role="alert" data-testid="restart-required-banner">
              <div className="row-actions">
                <AlertTriangleIcon size={18} />
                <div>
                  <strong>Restart Required</strong> — Pending Tier 2 changes:{' '}
                  <code className="mono">{(doc.pending_restart_fields || []).join(', ') || 'runtime'}</code>
                </div>
              </div>
              <button type="button" className="btn btn-primary" onClick={handleRestart}>
                <FingerprintIcon size={16} />
                <span>Restart Daemon</span>
              </button>
            </div>
          )}

          {notice && (
            <div className={`banner ${notice.kind === 'success' ? 'banner-success' : 'banner-danger'}`} role="status">
              <span>{notice.text}</span>
              <button type="button" className="btn btn-ghost" onClick={() => setNotice(null)}>
                Dismiss
              </button>
            </div>
          )}

          {loading && !doc ? (
            <CardSkeleton />
          ) : doc ? (
            <>
              {screen === 'models' && (
                <ModelsScreen
                  key={`models-${doc.active_revision}`}
                  doc={doc}
                  secrets={secrets}
                  onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
                  onTestConnection={(params) => client.testConnection(params)}
                />
              )}
              {screen === 'personas' && (
                <PersonasScreen
                  key={`personas-${doc.active_revision}`}
                  doc={doc}
                  onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
                />
              )}
              {screen === 'secrets' && (
                <SecretsScreen
                  key={`secrets-${doc.active_revision}`}
                  secrets={secrets}
                  onPutSecret={handlePutSecret}
                  onDeleteSecret={handleDeleteSecret}
                />
              )}
              {screen === 'channels' && (
                <ChannelsScreen
                  key={`channels-${doc.active_revision}`}
                  doc={doc}
                  secrets={secrets}
                  onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
                  onTestConnection={(params) => client.testConnection(params)}
                />
              )}
              {screen === 'security' && (
                <SecurityScreen
                  key={`security-${doc.active_revision}`}
                  doc={doc}
                  passkeys={passkeys}
                  onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
                  onRegisterPasskey={handleRegisterPasskey}
                />
              )}
              {screen === 'broadcast' && (
                <BroadcastScreen
                  key={`broadcast-${doc.active_revision}`}
                  doc={doc}
                  onApplyPatch={(patch, reason) => applyWithOptionalPasskey(patch, reason)}
                />
              )}
              {screen === 'advanced' && (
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
              {screen === 'revisions' && (
                <RevisionsScreen
                  activeRevision={doc.active_revision}
                  revisions={revisions}
                  onRollback={handleRollback}
                />
              )}
            </>
          ) : null}
        </main>
      </div>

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
