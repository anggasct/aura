import { useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  InstalledPluginItem,
  PluginOAuthStartResponse,
  PluginSecretRequirement,
} from '../../api/types';
import { CheckCircleIcon, KeyVaultIcon, XIcon } from '../../components/Icons';
import { signAndStoreVaultSecret } from './pluginConfigHelpers';

interface PluginConnectModalProps {
  client: AuraWorkspaceClient;
  plugin: InstalledPluginItem | null;
  googleSetupOnly?: boolean;
  onClose: () => void;
  onConnected: (message: string) => Promise<void> | void;
  onSecretsSaved?: () => Promise<void> | void;
}

const GOOGLE_SHARED_SECRETS: PluginSecretRequirement[] = [
  {
    name: 'client_id',
    label: 'Google OAuth Client ID',
    ref: 'env://AURA_GOOGLE_CLIENT_ID',
    vault_name: 'aura_google_client_id',
    configured: false,
    secret: false,
    placeholder: '1234567890-xxxx.apps.googleusercontent.com',
    help_text: 'From Google Cloud Console → APIs & Services → Credentials → OAuth 2.0 Client ID (Desktop or Web).',
  },
  {
    name: 'client_secret',
    label: 'Google OAuth Client Secret',
    ref: 'env://AURA_GOOGLE_CLIENT_SECRET',
    vault_name: 'aura_google_client_secret',
    configured: false,
    secret: true,
    placeholder: 'GOCSPX-...',
    help_text: 'Stored encrypted in Aura Vault and shared across Gmail, Drive, Calendar, Sheets, Contacts, and Tasks.',
  },
];

export function PluginConnectModal({
  client,
  plugin,
  googleSetupOnly = false,
  onClose,
  onConnected,
  onSecretsSaved,
}: PluginConnectModalProps) {
  const [secretValues, setSecretValues] = useState<Record<string, string>>({});
  const [oauthState, setOAuthState] = useState<PluginOAuthStartResponse | null>(null);
  const [pasteUrl, setPasteUrl] = useState('');
  const [showPasteFallback, setShowPasteFallback] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const isOAuth = !googleSetupOnly && plugin?.auth_kind === 'oauth2';
  const requirements: PluginSecretRequirement[] = googleSetupOnly
    ? GOOGLE_SHARED_SECRETS
    : oauthState?.status === 'credentials_missing' && oauthState.required_secrets?.length
      ? oauthState.required_secrets
      : plugin?.required_secrets || [];

  const needsSecretSetup =
    googleSetupOnly ||
    !isOAuth ||
    (oauthState?.status !== 'ready' &&
      (oauthState?.status === 'credentials_missing' || requirements.some((req) => !req.configured)));

  useEffect(() => {
    setSecretValues({});
    setOAuthState(null);
    setPasteUrl('');
    setShowPasteFallback(false);
    setError(null);
    return () => {
      setSecretValues({});
      setPasteUrl('');
    };
  }, [plugin?.id, googleSetupOnly]);

  useEffect(() => {
    if (!plugin || !isOAuth) return;
    const handleMessage = (event: MessageEvent) => {
      if (typeof window !== 'undefined' && event.origin !== window.location.origin) {
        return;
      }
      const data = event.data as { type?: string; plugin_id?: string; ok?: boolean } | null;
      if (!data || data.type !== 'aura-plugin-oauth-complete' || data.plugin_id !== plugin.id) {
        return;
      }
      if (data.ok) {
        void Promise.resolve(onConnected(`Connected ${plugin.name}.`)).then(() => onClose());
      } else {
        setError(`Authorization for ${plugin.name} did not complete. Please try again.`);
      }
    };
    window.addEventListener('message', handleMessage);
    return () => window.removeEventListener('message', handleMessage);
  }, [isOAuth, onClose, onConnected, plugin]);

  const handleClose = () => {
    setSecretValues({});
    setPasteUrl('');
    onClose();
  };

  const handleSaveSecrets = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    const toStore = requirements.filter((req) => {
      const val = (secretValues[req.vault_name] || '').trim();
      return val.length > 0;
    });
    const missingRequired = requirements.filter(
      (req) => !req.configured && !(secretValues[req.vault_name] || '').trim(),
    );
    if (missingRequired.length > 0) {
      setError(`Please enter ${missingRequired.map((r) => r.label).join(' and ')}.`);
      return;
    }
    if (toStore.length === 0) {
      setError('Enter at least one credential value to save.');
      return;
    }
    setBusy(true);
    try {
      for (const req of toStore) {
        const val = (secretValues[req.vault_name] || '').trim();
        await signAndStoreVaultSecret(client, req.vault_name, val, 'global');
      }
      setSecretValues({});
      if (googleSetupOnly) {
        await onConnected('Saved shared Google Workspace OAuth credentials in Aura Vault.');
        onClose();
        return;
      }
      if (plugin && isOAuth) {
        if (onSecretsSaved) {
          await onSecretsSaved();
        }
        const started = await client.startPluginOAuth(plugin.id);
        setOAuthState(started);
        if (started.status === 'ready' && started.authorize_url) {
          if (started.mode === 'paste') {
            setShowPasteFallback(true);
          }
          window.open(started.authorize_url, 'aura_plugin_oauth', 'width=560,height=720');
        }
        return;
      }
      await client.executeOperation('plugin.reload', { input: {} }).catch(() => null);
      await onConnected(`Connected ${plugin?.name || 'plugin'} securely.`);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to store credentials.');
    } finally {
      setBusy(false);
    }
  };

  const handleStartOAuth = async (preferPaste = false) => {
    if (!plugin) return;
    setError(null);
    setBusy(true);
    try {
      const started = await client.startPluginOAuth(plugin.id, preferPaste);
      setOAuthState(started);
      if (started.status === 'ready' && started.authorize_url) {
        if (started.mode === 'paste' || preferPaste) {
          setShowPasteFallback(true);
        }
        window.open(started.authorize_url, 'aura_plugin_oauth', 'width=560,height=720');
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not start OAuth authorization.');
    } finally {
      setBusy(false);
    }
  };

  const handleCompletePaste = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!plugin || !oauthState?.state) return;
    const trimmed = pasteUrl.trim();
    if (!trimmed) {
      setError('Paste the redirected URL from your browser address bar.');
      return;
    }
    setError(null);
    setBusy(true);
    try {
      await client.completePluginOAuth(plugin.id, {
        state: oauthState.state,
        callback_url: trimmed,
      });
      setPasteUrl('');
      await onConnected(`Connected ${plugin.name}.`);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not complete authorization from callback URL.');
    } finally {
      setBusy(false);
    }
  };

  if (!googleSetupOnly && !plugin) return null;

  const title = googleSetupOnly
    ? 'Set Up Google Workspace OAuth (Once)'
    : `Connect ${plugin?.name || ''}`;

  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-label={title} data-testid="plugin-connect-modal">
      <div className="modal-card" style={{ maxWidth: 520 }}>
        <div className="modal-header">
          <div className="row-actions" style={{ gap: 8 }}>
            <KeyVaultIcon size={18} />
            <h3 className="modal-title">{title}</h3>
          </div>
          <button type="button" className="btn btn-ghost btn-icon" aria-label="Close" onClick={handleClose}>
            <XIcon size={15} />
          </button>
        </div>

        <div className="modal-body" style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
          {error && (
            <div className="banner banner-danger" role="alert" data-testid="plugin-connect-error">
              <span>{error}</span>
            </div>
          )}

          {needsSecretSetup ? (
            <form onSubmit={(e) => void handleSaveSecrets(e)} style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
              <p className="field-hint" style={{ margin: 0 }}>
                {googleSetupOnly
                  ? 'Enter your self-hosted Google Cloud OAuth Client ID and Secret once. Aura encrypts them in your local Secret Vault and shares them across Gmail, Drive, Calendar, Sheets, Contacts, and Tasks.'
                  : isOAuth
                    ? `Before signing in with ${plugin?.name}, save your OAuth client credentials securely in Aura Vault.`
                    : `Enter your ${plugin?.name} credentials below. They are encrypted in Aura Vault and never stored in plaintext config.`}
              </p>

              {requirements.map((req) => (
                <label key={req.vault_name || req.name} className="field">
                  <span className="field-label">
                    {req.label}{' '}
                    {req.configured && (
                      <span className="badge badge-success" style={{ marginLeft: 6 }}>
                        Saved
                      </span>
                    )}
                  </span>
                  <input
                    className="input"
                    type={req.secret ? 'password' : 'text'}
                    autoComplete="off"
                    placeholder={req.configured ? 'Leave blank to keep current value' : req.placeholder || ''}
                    value={secretValues[req.vault_name] || ''}
                    data-testid={`plugin-secret-input-${req.vault_name}`}
                    onChange={(e) =>
                      setSecretValues((prev) => ({
                        ...prev,
                        [req.vault_name]: e.target.value,
                      }))
                    }
                  />
                  {req.help_text && <span className="field-hint">{req.help_text}</span>}
                </label>
              ))}

              <div className="row-actions" style={{ justifyContent: 'flex-end', gap: 8, marginTop: 4 }}>
                <button type="button" className="btn" onClick={handleClose} disabled={busy}>
                  Cancel
                </button>
                <button
                  type="submit"
                  className="btn btn-primary"
                  disabled={busy}
                  data-testid="plugin-connect-save-secrets-btn"
                >
                  {busy ? 'Saving…' : googleSetupOnly ? 'Save Google Credentials' : isOAuth ? 'Save & Continue to Sign In' : 'Save & Connect'}
                </button>
              </div>
            </form>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
              <p className="field-hint" style={{ margin: 0 }}>
                Authorize <strong>{plugin?.name}</strong> in your browser using PKCE OAuth2. Tokens stay isolated inside your Aura station.
              </p>

              {oauthState?.status === 'ready' && oauthState.authorize_url ? (
                <div className="card card-compact" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                  <div className="row-actions" style={{ gap: 8 }}>
                    <CheckCircleIcon size={16} />
                    <strong>Browser authorization started</strong>
                  </div>
                  <p className="field-hint" style={{ margin: 0 }}>
                    Complete sign-in in the browser window. If it didn&apos;t open automatically, open it manually below.
                  </p>
                  {oauthState.redirect_uri && (
                    <div className="field-hint mono" style={{ fontSize: 11.5, wordBreak: 'break-all' }}>
                      Redirect URI: {oauthState.redirect_uri}
                    </div>
                  )}
                  <div className="row-actions" style={{ gap: 8, flexWrap: 'wrap' }}>
                    <a
                      href={oauthState.authorize_url}
                      target="_blank"
                      className="btn btn-primary btn-sm"
                      data-testid="plugin-oauth-open-link"
                    >
                      Open Sign-In Page
                    </a>
                    {oauthState.mode === 'callback' && (
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        disabled={busy}
                        data-testid="plugin-oauth-prefer-paste-btn"
                        onClick={() => void handleStartOAuth(true)}
                      >
                        Use Desktop Loopback Paste
                      </button>
                    )}
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      onClick={() => setShowPasteFallback((v) => !v)}
                      data-testid="plugin-oauth-toggle-paste"
                    >
                      {showPasteFallback ? 'Hide Paste Callback URL' : 'Paste Callback URL Instead'}
                    </button>
                  </div>

                  {showPasteFallback && (
                    <form onSubmit={(e) => void handleCompletePaste(e)} style={{ display: 'flex', flexDirection: 'column', gap: 8, marginTop: 4 }}>
                      <label className="field">
                        <span className="field-label">Redirected Callback URL</span>
                        <input
                          className="input input-sm"
                          type="url"
                          placeholder={oauthState.redirect_uri ? `${oauthState.redirect_uri}?code=...&state=...` : 'http://127.0.0.1:.../callback?code=...'}
                          value={pasteUrl}
                          data-testid="plugin-oauth-paste-input"
                          onChange={(e) => setPasteUrl(e.target.value)}
                        />
                        <span className="field-hint">
                          After approving in the browser, copy the full URL from the address bar and paste it here.
                        </span>
                      </label>
                      <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
                        <button
                          type="submit"
                          className="btn btn-primary btn-sm"
                          disabled={busy}
                          data-testid="plugin-oauth-complete-btn"
                        >
                          {busy ? 'Verifying…' : 'Complete Connection'}
                        </button>
                      </div>
                    </form>
                  )}
                </div>
              ) : (
                <div className="row-actions" style={{ justifyContent: 'flex-end', gap: 8 }}>
                  <button type="button" className="btn" onClick={handleClose} disabled={busy}>
                    Cancel
                  </button>
                  <button
                    type="button"
                    className="btn btn-primary"
                    disabled={busy}
                    data-testid="plugin-oauth-start-btn"
                    onClick={() => void handleStartOAuth()}
                  >
                    {busy ? 'Starting…' : `Continue to ${plugin?.name}`}
                  </button>
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
