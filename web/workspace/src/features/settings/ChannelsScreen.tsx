import { useState } from 'react';
import type { ConfigDocumentResponse, JsonSchemaNode, PersonaSummary, SecretMeta, TestConnectionResponse } from '../../api/types';
import { CheckCircleIcon, PlusIcon, TrashIcon } from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';
import { SchemaFormRenderer, buildMinimalMergePatch } from '../../components/SchemaFormRenderer';

interface ChannelsScreenProps {
  doc: ConfigDocumentResponse;
  schema?: JsonSchemaNode | null;
  secrets: SecretMeta[];
  personas?: PersonaSummary[];
  onApplyPatch: (patch: Record<string, unknown>, reason: string) => Promise<boolean | void>;
  onPutSecret?: (name: string, value: string) => Promise<void>;
  onTestConnection: (params: {
    kind: string;
    provider: string;
    credentialRef?: string;
  }) => Promise<TestConnectionResponse>;
  onOpenSecretMigration?: () => void;
}

type ChannelTab = 'discord' | 'telegram' | 'slack' | 'matrix' | 'email' | 'advanced';

interface DiscordAccountDraft {
  raw: Record<string, unknown>;
  name: string;
  bot_token_ref: string;
  persona: string;
  accept_dms: boolean;
  link_previews: boolean;
}

interface TelegramAccountDraft {
  raw: Record<string, unknown>;
  name: string;
  bot_token_ref: string;
  mode: 'polling' | 'webhook';
  webhook_secret_ref: string;
  persona: string;
  accept_private_chats: boolean;
}

interface EmailAccountDraft {
  raw: Record<string, unknown>;
  name: string;
  address: string;
  persona: string;
  imap_host: string;
  imap_port: string;
  imap_username: string;
  imap_password_ref: string;
  imap_folder: string;
  imap_poll_interval: string;
  smtp_host: string;
  smtp_port: string;
  smtp_username: string;
  smtp_password_ref: string;
}

function VaultSecretSelect({
  id,
  label,
  value,
  secrets,
  suggestedName,
  onChange,
  onPutSecret,
  onOpenSecretMigration,
}: {
  id: string;
  label: string;
  value: string;
  secrets: SecretMeta[];
  suggestedName?: string;
  onChange: (next: string) => void;
  onPutSecret?: (name: string, value: string) => Promise<void>;
  onOpenSecretMigration?: () => void;
}) {
  const [creating, setCreating] = useState(false);
  const [newName, setNewName] = useState(suggestedName || '');
  const [newValue, setNewValue] = useState('');
  const [savingSecret, setSavingSecret] = useState(false);
  const [secretError, setSecretError] = useState<string | null>(null);

  const isLegacyFile = value.startsWith('file://');
  const vaultNames = secrets.map((s) => `vault://${s.name}`);

  const handleSaveInlineSecret = async () => {
    if (!onPutSecret) return;
    const cleanName = newName.trim().replace(/^vault:\/\//, '');
    if (!cleanName || !newValue.trim()) {
      setSecretError('Enter both a secret name and value.');
      return;
    }
    setSecretError(null);
    setSavingSecret(true);
    try {
      await onPutSecret(cleanName, newValue.trim());
      onChange(`vault://${cleanName}`);
      setNewValue('');
      setCreating(false);
    } catch (err) {
      setSecretError(err instanceof Error ? err.message : 'Failed to save secret');
    } finally {
      setSavingSecret(false);
    }
  };

  return (
    <div className="field">
      <div className="row-actions" style={{ justifyContent: 'space-between' }}>
        <label className="field-label" htmlFor={id}>
          {label}
        </label>
        {onPutSecret && (
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            style={{ minHeight: 22, padding: '0 6px' }}
            data-testid={`${id}-new-secret-toggle`}
            onClick={() => {
              setCreating((v) => !v);
              setSecretError(null);
            }}
          >
            <PlusIcon size={12} />
            <span>{creating ? 'Cancel' : 'New secret'}</span>
          </button>
        )}
      </div>
      <div className="row-actions" style={{ gap: 6, flexWrap: 'wrap' }}>
        <select
          id={id}
          className="select mono"
          style={{ flex: 1, minWidth: 180 }}
          value={isLegacyFile ? '' : value}
          onChange={(e) => onChange(e.target.value)}
        >
          <option value="">{isLegacyFile ? 'Select stored secret replacement' : 'Select stored secret'}</option>
          {value && !isLegacyFile && !vaultNames.includes(value) && <option value={value}>{value}</option>}
          {secrets.map((s) => (
            <option key={s.name} value={`vault://${s.name}`}>
              {s.name}
            </option>
          ))}
        </select>
        {isLegacyFile && (
          <button type="button" className="btn btn-sm badge-warn" onClick={onOpenSecretMigration}>
            Legacy file · Migrate
          </button>
        )}
      </div>
      {creating && onPutSecret && (
        <div
          className="card card-compact"
          style={{ marginTop: 6, display: 'flex', flexDirection: 'column', gap: 6 }}
          data-testid={`${id}-inline-secret-form`}
        >
          <input
            className="input input-sm mono"
            aria-label={`${label} secret name`}
            placeholder="Secret name (e.g. discord_bot_token)"
            value={newName}
            onChange={(e) => setNewName(e.target.value)}
          />
          <input
            type="password"
            className="input input-sm mono"
            aria-label={`${label} secret value`}
            placeholder="Paste token or password"
            autoComplete="off"
            value={newValue}
            onChange={(e) => setNewValue(e.target.value)}
          />
          {secretError && <span className="field-hint" style={{ color: 'var(--danger)' }}>{secretError}</span>}
          <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={savingSecret}
              onClick={() => void handleSaveInlineSecret()}
            >
              {savingSecret ? 'Saving...' : 'Save to Vault'}
            </button>
          </div>
        </div>
      )}
    </div>
  );
}

export function ChannelsScreen({
  doc,
  schema,
  secrets,
  personas = [],
  onApplyPatch,
  onPutSecret,
  onTestConnection,
  onOpenSecretMigration,
}: ChannelsScreenProps) {
  const chCfg = (doc.config.channels as Record<string, Record<string, unknown>> | undefined) || {};
  const discord = chCfg.discord || {};
  const telegram = chCfg.telegram || {};
  const slack = chCfg.slack || {};
  const matrix = chCfg.matrix || {};
  const email = chCfg.email || {};
  const appCh = chCfg.app || {};
  const httpCh = chCfg.http || {};

  const initialDiscordAccounts = (discord.accounts as Array<Record<string, unknown>> | undefined) || [];
  const initialTelegramAccounts = (telegram.accounts as Array<Record<string, unknown>> | undefined) || [];
  const initialEmailAccounts = (email.accounts as Array<Record<string, unknown>> | undefined) || [];

  const [activeTab, setActiveTab] = useState<ChannelTab>('discord');

  const [discordEnabled, setDiscordEnabled] = useState(Boolean(discord.enabled));
  const [discordAccounts, setDiscordAccounts] = useState<DiscordAccountDraft[]>(() =>
    initialDiscordAccounts.length > 0
      ? initialDiscordAccounts.map((acc) => ({
          raw: acc,
          name: String(acc.name || 'primary'),
          bot_token_ref: String(acc.bot_token_ref || ''),
          persona: String(acc.persona || ''),
          accept_dms: Boolean(acc.accept_dms ?? true),
          link_previews: Boolean(acc.link_previews ?? true),
        }))
      : [
          {
            raw: {},
            name: 'primary',
            bot_token_ref: '',
            persona: '',
            accept_dms: true,
            link_previews: true,
          },
        ],
  );

  const [telegramEnabled, setTelegramEnabled] = useState(Boolean(telegram.enabled));
  const [telegramAccounts, setTelegramAccounts] = useState<TelegramAccountDraft[]>(() =>
    initialTelegramAccounts.length > 0
      ? initialTelegramAccounts.map((acc) => ({
          raw: acc,
          name: String(acc.name || 'primary'),
          bot_token_ref: String(acc.bot_token_ref || ''),
          mode: acc.mode === 'webhook' ? 'webhook' : 'polling',
          webhook_secret_ref: String(acc.webhook_secret_ref || ''),
          persona: String(acc.persona || ''),
          accept_private_chats: Boolean(acc.accept_private_chats ?? true),
        }))
      : [
          {
            raw: {},
            name: 'primary',
            bot_token_ref: '',
            mode: 'polling',
            webhook_secret_ref: '',
            persona: '',
            accept_private_chats: true,
          },
        ],
  );

  const [slackEnabled, setSlackEnabled] = useState(Boolean(slack.enabled));
  const [slackInstance, setSlackInstance] = useState(String(slack.instance || ''));
  const [slackMode, setSlackMode] = useState<'socket' | 'http'>(slack.mode === 'http' ? 'http' : 'socket');
  const [slackTeamId, setSlackTeamId] = useState(String(slack.team_id || ''));
  const [slackBotTokenRef, setSlackBotTokenRef] = useState(String(slack.bot_token_ref || ''));
  const [slackAppTokenRef, setSlackAppTokenRef] = useState(String(slack.app_token_ref || ''));
  const [slackSigningSecretRef, setSlackSigningSecretRef] = useState(String(slack.signing_secret_ref || ''));
  const [slackPersona, setSlackPersona] = useState(String(slack.persona || ''));

  const [matrixEnabled, setMatrixEnabled] = useState(Boolean(matrix.enabled));
  const [matrixInstance, setMatrixInstance] = useState(String(matrix.instance || ''));
  const [matrixHomeserver, setMatrixHomeserver] = useState(String(matrix.homeserver || ''));
  const [matrixUserId, setMatrixUserId] = useState(String(matrix.user_id || ''));
  const [matrixDeviceId, setMatrixDeviceId] = useState(String(matrix.device_id || ''));
  const [matrixAccessTokenRef, setMatrixAccessTokenRef] = useState(String(matrix.access_token_ref || ''));
  const [matrixRefreshTokenRef, setMatrixRefreshTokenRef] = useState(String(matrix.refresh_token_ref || ''));
  const [matrixRecoveryKeyRef, setMatrixRecoveryKeyRef] = useState(String(matrix.recovery_key_ref || ''));
  const [matrixRequireVerified, setMatrixRequireVerified] = useState(Boolean(matrix.require_verified_devices));

  const [emailEnabled, setEmailEnabled] = useState(Boolean(email.enabled));
  const [emailAccounts, setEmailAccounts] = useState<EmailAccountDraft[]>(() =>
    initialEmailAccounts.map((acc) => {
      const imap = (acc.imap as Record<string, unknown> | undefined) || {};
      const smtp = (acc.smtp as Record<string, unknown> | undefined) || {};
      return {
        raw: acc,
        name: String(acc.name || 'primary'),
        address: String(acc.address || ''),
        persona: String(acc.persona || ''),
        imap_host: String(imap.host || ''),
        imap_port: imap.port ? String(imap.port) : '993',
        imap_username: String(imap.username || ''),
        imap_password_ref: String(imap.password_ref || ''),
        imap_folder: String(imap.folder || 'INBOX'),
        imap_poll_interval: String(imap.poll_interval || '1m'),
        smtp_host: String(smtp.host || ''),
        smtp_port: smtp.port ? String(smtp.port) : '587',
        smtp_username: String(smtp.username || ''),
        smtp_password_ref: String(smtp.password_ref || ''),
      };
    }),
  );

  const [appChannelDraft, setAppChannelDraft] = useState<unknown>(appCh);
  const [httpChannelDraft, setHttpChannelDraft] = useState<unknown>(httpCh);

  const [phase, setPhase] = useState<string | null>(null);
  const [probe, setProbe] = useState<TestConnectionResponse | null>(null);
  const [error, setError] = useState<string | null>(null);

  const channelsSchemaProps = schema?.properties?.channels?.properties;

  const handleSave = async () => {
    setError(null);
    setPhase('Validating → Applying channel adapters → Reconnecting channels');
    try {
      const nextDiscordAccounts = discordAccounts
        .filter((a) => a.bot_token_ref.trim() || Object.keys(a.raw).length > 0)
        .map((a) => {
          const base = { ...a.raw };
          base.name = a.name.trim() || 'primary';
          if (a.bot_token_ref.trim()) base.bot_token_ref = a.bot_token_ref.trim();
          if (a.persona.trim()) base.persona = a.persona.trim();
          if (a.raw.accept_dms !== undefined || !a.accept_dms) base.accept_dms = a.accept_dms;
          if (a.raw.link_previews !== undefined || !a.link_previews) base.link_previews = a.link_previews;
          return base;
        });

      const nextTelegramAccounts = telegramAccounts
        .filter((a) => a.bot_token_ref.trim() || Object.keys(a.raw).length > 0)
        .map((a) => {
          const base = { ...a.raw };
          base.name = a.name.trim() || 'primary';
          if (a.bot_token_ref.trim()) base.bot_token_ref = a.bot_token_ref.trim();
          if (a.mode !== 'polling' || a.raw.mode !== undefined) base.mode = a.mode;
          if (a.webhook_secret_ref.trim()) base.webhook_secret_ref = a.webhook_secret_ref.trim();
          if (a.persona.trim()) base.persona = a.persona.trim();
          if (a.raw.accept_private_chats !== undefined || !a.accept_private_chats) {
            base.accept_private_chats = a.accept_private_chats;
          }
          return base;
        });

      const channelsPatch: Record<string, unknown> = {
        discord: {
          enabled: discordEnabled,
          ...(nextDiscordAccounts.length > 0 ? { accounts: nextDiscordAccounts } : {}),
        },
        telegram: {
          enabled: telegramEnabled,
          ...(nextTelegramAccounts.length > 0 ? { accounts: nextTelegramAccounts } : {}),
        },
        email: {
          enabled: emailEnabled,
          ...(emailAccounts.length > 0
            ? {
                accounts: emailAccounts.map((acc) => ({
                  ...acc.raw,
                  name: acc.name.trim() || 'primary',
                  address: acc.address.trim(),
                  ...(acc.persona.trim() ? { persona: acc.persona.trim() } : {}),
                  imap: {
                    ...((acc.raw.imap as Record<string, unknown> | undefined) || {}),
                    host: acc.imap_host.trim(),
                    port: Number.parseInt(acc.imap_port, 10) || 993,
                    username: acc.imap_username.trim(),
                    ...(acc.imap_password_ref.trim() ? { password_ref: acc.imap_password_ref.trim() } : {}),
                    folder: acc.imap_folder.trim() || 'INBOX',
                    poll_interval: acc.imap_poll_interval.trim() || '1m',
                  },
                  smtp: {
                    ...((acc.raw.smtp as Record<string, unknown> | undefined) || {}),
                    host: acc.smtp_host.trim(),
                    port: Number.parseInt(acc.smtp_port, 10) || 587,
                    username: acc.smtp_username.trim(),
                    ...(acc.smtp_password_ref.trim() ? { password_ref: acc.smtp_password_ref.trim() } : {}),
                  },
                })),
              }
            : {}),
        },
      };

      const proposedSlack: Record<string, unknown> = {
        enabled: slackEnabled,
        ...(slackInstance.trim() ? { instance: slackInstance.trim() } : {}),
        mode: slackMode,
        ...(slackTeamId.trim() ? { team_id: slackTeamId.trim() } : {}),
        ...(slackBotTokenRef.trim() ? { bot_token_ref: slackBotTokenRef.trim() } : {}),
        ...(slackAppTokenRef.trim() ? { app_token_ref: slackAppTokenRef.trim() } : {}),
        ...(slackSigningSecretRef.trim() ? { signing_secret_ref: slackSigningSecretRef.trim() } : {}),
        ...(slackPersona.trim() ? { persona: slackPersona.trim() } : {}),
      };
      const slackDiff = buildMinimalMergePatch(slack, proposedSlack);
      if (slackDiff !== undefined && (slackEnabled || Object.keys(slack).length > 0 || slackBotTokenRef.trim())) {
        channelsPatch.slack = slackDiff;
      }

      const proposedMatrix: Record<string, unknown> = {
        enabled: matrixEnabled,
        ...(matrixInstance.trim() ? { instance: matrixInstance.trim() } : {}),
        ...(matrixHomeserver.trim() ? { homeserver: matrixHomeserver.trim() } : {}),
        ...(matrixUserId.trim() ? { user_id: matrixUserId.trim() } : {}),
        ...(matrixDeviceId.trim() ? { device_id: matrixDeviceId.trim() } : {}),
        ...(matrixAccessTokenRef.trim() ? { access_token_ref: matrixAccessTokenRef.trim() } : {}),
        ...(matrixRefreshTokenRef.trim() ? { refresh_token_ref: matrixRefreshTokenRef.trim() } : {}),
        ...(matrixRecoveryKeyRef.trim() ? { recovery_key_ref: matrixRecoveryKeyRef.trim() } : {}),
        require_verified_devices: matrixRequireVerified,
      };
      const matrixDiff = buildMinimalMergePatch(matrix, proposedMatrix);
      if (matrixDiff !== undefined && (matrixEnabled || Object.keys(matrix).length > 0 || matrixHomeserver.trim())) {
        channelsPatch.matrix = matrixDiff;
      }

      const appDiff = buildMinimalMergePatch(appCh, appChannelDraft);
      if (appDiff !== undefined) channelsPatch.app = appDiff;
      const httpDiff = buildMinimalMergePatch(httpCh, httpChannelDraft);
      if (httpDiff !== undefined) channelsPatch.http = httpDiff;

      const fullPatch: Record<string, unknown> = { channels: channelsPatch };
      if (matrixEnabled) {
        const capsCfg = (doc.config.capabilities as Record<string, unknown> | undefined) || {};
        const currentCaps = Array.isArray(capsCfg.enabled) ? capsCfg.enabled.map((c) => String(c)) : [];
        if (!currentCaps.includes('matrix-native')) {
          fullPatch.capabilities = { enabled: [...currentCaps, 'matrix-native'].sort() };
        }
      }

      await onApplyPatch(fullPatch, 'update channels configuration');
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to save channels configuration');
    } finally {
      setPhase(null);
    }
  };

  const handleProbe = async (provider: 'discord' | 'telegram', ref: string) => {
    setError(null);
    setProbe(null);
    setPhase(`Probing ${provider} bot token`);
    try {
      const res = await onTestConnection({ kind: 'channel', provider, credentialRef: ref || undefined });
      setProbe(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : `Failed to probe ${provider} connection`);
    } finally {
      setPhase(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }} data-testid="channels-screen">
      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Channels</h1>
            <p className="card-subtitle">
              Connect Discord, Telegram, Slack, Matrix, Email (IMAP/SMTP), App Push, and HTTP API using encrypted Vault credentials.
            </p>
          </div>
          <span className="badge badge-global">Encrypted Vault</span>
        </div>

        <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }} role="tablist" aria-label="Channel adapters">
          {(
            [
              { id: 'discord', label: `Discord (${discordAccounts.length})` },
              { id: 'telegram', label: `Telegram (${telegramAccounts.length})` },
              { id: 'slack', label: 'Slack' },
              { id: 'matrix', label: 'Matrix' },
              { id: 'email', label: `Email (${emailAccounts.length})` },
              { id: 'advanced', label: 'App & HTTP API' },
            ] as const
          ).map((t) => (
            <button
              key={t.id}
              type="button"
              role="tab"
              aria-selected={activeTab === t.id}
              className={`btn btn-sm ${activeTab === t.id ? 'btn-primary' : ''}`}
              onClick={() => setActiveTab(t.id)}
            >
              {t.label}
            </button>
          ))}
        </div>

        {phase && <PhaseProgress label={phase} />}
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}
        {probe && (
          <div className={`banner ${probe.ok ? 'banner-success' : 'banner-danger'}`}>
            <span className="row-actions">
              <CheckCircleIcon size={16} />
              <span>
                {probe.ok ? 'Channel reachable' : 'Channel probe failed'} · HTTP {probe.status || 0} ·{' '}
                <code className="mono">{probe.latency_ms}ms</code>
              </span>
            </span>
          </div>
        )}

        {activeTab === 'discord' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="channel-discord-panel">
            <div className="toggle-row">
              <strong>Enable Discord</strong>
              <button
                type="button"
                role="switch"
                aria-checked={discordEnabled}
                aria-label="Enable Discord"
                className="switch"
                onClick={() => setDiscordEnabled((v) => !v)}
              >
                <span className="switch-thumb" />
              </button>
            </div>

            {discordAccounts.map((acc, idx) => (
              <div key={`discord-${idx}`} className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
                <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                  <strong className="mono">Account #{idx + 1}</strong>
                  <div className="row-actions">
                    <button
                      type="button"
                      className="btn btn-sm"
                      onClick={() => void handleProbe('discord', acc.bot_token_ref)}
                      disabled={phase !== null}
                    >
                      Test Discord Connection
                    </button>
                    {discordAccounts.length > 1 && (
                      <button
                        type="button"
                        className="btn btn-ghost btn-icon"
                        aria-label={`Remove Discord account ${acc.name}`}
                        onClick={() => setDiscordAccounts((prev) => prev.filter((_, i) => i !== idx))}
                      >
                        <TrashIcon size={14} />
                      </button>
                    )}
                  </div>
                </div>
                <div className="grid-2">
                  <div className="field">
                    <label className="field-label" htmlFor={`discord-name-${idx}`}>
                      Account Name
                    </label>
                    <input
                      id={`discord-name-${idx}`}
                      className="input mono"
                      value={acc.name}
                      onChange={(e) =>
                        setDiscordAccounts((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)),
                        )
                      }
                    />
                  </div>
                  <VaultSecretSelect
                    id={idx === 0 ? 'discord-ref' : `discord-ref-${idx}`}
                    label="Bot Token"
                    value={acc.bot_token_ref}
                    secrets={secrets}
                    suggestedName={idx === 0 ? 'discord_bot_token' : `discord_bot_token_${idx + 1}`}
                    onChange={(nextVal) =>
                      setDiscordAccounts((prev) =>
                        prev.map((item, i) => (i === idx ? { ...item, bot_token_ref: nextVal } : item)),
                      )
                    }
                    onPutSecret={onPutSecret}
                    onOpenSecretMigration={onOpenSecretMigration}
                  />
                  <div className="field">
                    <label className="field-label" htmlFor={`discord-persona-${idx}`}>
                      Persona Override
                    </label>
                    {personas.length > 0 ? (
                      <select
                        id={`discord-persona-${idx}`}
                        className="select"
                        value={acc.persona}
                        onChange={(e) =>
                          setDiscordAccounts((prev) =>
                            prev.map((item, i) => (i === idx ? { ...item, persona: e.target.value } : item)),
                          )
                        }
                      >
                        <option value="">Default persona</option>
                        {acc.persona && !personas.some((p) => p.id === acc.persona) && (
                          <option value={acc.persona}>{acc.persona}</option>
                        )}
                        {personas.map((p) => (
                          <option key={p.id} value={p.id}>
                            {p.name}
                          </option>
                        ))}
                      </select>
                    ) : (
                      <input
                        id={`discord-persona-${idx}`}
                        className="input mono"
                        value={acc.persona}
                        placeholder="Default persona"
                        onChange={(e) =>
                          setDiscordAccounts((prev) =>
                            prev.map((item, i) => (i === idx ? { ...item, persona: e.target.value } : item)),
                          )
                        }
                      />
                    )}
                  </div>
                </div>
              </div>
            ))}

            <div>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() =>
                  setDiscordAccounts((prev) => [
                    ...prev,
                    {
                      raw: {},
                      name: `bot_${prev.length + 1}`,
                      bot_token_ref: '',
                      persona: '',
                      accept_dms: true,
                      link_previews: true,
                    },
                  ])
                }
              >
                <PlusIcon size={14} />
                <span>Add Discord Account</span>
              </button>
            </div>
          </div>
        )}

        {activeTab === 'telegram' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="channel-telegram-panel">
            <div className="toggle-row">
              <strong>Enable Telegram</strong>
              <button
                type="button"
                role="switch"
                aria-checked={telegramEnabled}
                aria-label="Enable Telegram"
                className="switch"
                onClick={() => setTelegramEnabled((v) => !v)}
              >
                <span className="switch-thumb" />
              </button>
            </div>

            {telegramAccounts.map((acc, idx) => (
              <div key={`tg-${idx}`} className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
                <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                  <strong className="mono">Account #{idx + 1}</strong>
                  <div className="row-actions">
                    <button
                      type="button"
                      className="btn btn-sm"
                      onClick={() => void handleProbe('telegram', acc.bot_token_ref)}
                      disabled={phase !== null}
                    >
                      Test Telegram Connection
                    </button>
                    {telegramAccounts.length > 1 && (
                      <button
                        type="button"
                        className="btn btn-ghost btn-icon"
                        aria-label={`Remove Telegram account ${acc.name}`}
                        onClick={() => setTelegramAccounts((prev) => prev.filter((_, i) => i !== idx))}
                      >
                        <TrashIcon size={14} />
                      </button>
                    )}
                  </div>
                </div>
                <div className="grid-2">
                  <div className="field">
                    <label className="field-label" htmlFor={`tg-name-${idx}`}>
                      Account Name
                    </label>
                    <input
                      id={`tg-name-${idx}`}
                      className="input mono"
                      value={acc.name}
                      onChange={(e) =>
                        setTelegramAccounts((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)),
                        )
                      }
                    />
                  </div>
                  <VaultSecretSelect
                    id={idx === 0 ? 'telegram-ref' : `telegram-ref-${idx}`}
                    label="Bot Token"
                    value={acc.bot_token_ref}
                    secrets={secrets}
                    suggestedName={idx === 0 ? 'telegram_bot_token' : `telegram_bot_token_${idx + 1}`}
                    onChange={(nextVal) =>
                      setTelegramAccounts((prev) =>
                        prev.map((item, i) => (i === idx ? { ...item, bot_token_ref: nextVal } : item)),
                      )
                    }
                    onPutSecret={onPutSecret}
                    onOpenSecretMigration={onOpenSecretMigration}
                  />
                  <div className="field">
                    <span className="field-label">Delivery Mode</span>
                    <div className="row-actions">
                      {(['polling', 'webhook'] as const).map((m) => (
                        <button
                          key={m}
                          type="button"
                          aria-pressed={acc.mode === m}
                          className={`btn btn-sm ${acc.mode === m ? 'btn-primary' : ''}`}
                          onClick={() =>
                            setTelegramAccounts((prev) =>
                              prev.map((item, i) => (i === idx ? { ...item, mode: m } : item)),
                            )
                          }
                        >
                          {m === 'polling' ? 'Polling' : 'Webhook'}
                        </button>
                      ))}
                    </div>
                  </div>
                  {acc.mode === 'webhook' && (
                    <VaultSecretSelect
                      id={`tg-webhook-ref-${idx}`}
                      label="Webhook Secret"
                      value={acc.webhook_secret_ref}
                      secrets={secrets}
                      suggestedName={idx === 0 ? 'telegram_webhook_secret' : `telegram_webhook_secret_${idx + 1}`}
                      onChange={(nextVal) =>
                        setTelegramAccounts((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, webhook_secret_ref: nextVal } : item)),
                        )
                      }
                      onPutSecret={onPutSecret}
                      onOpenSecretMigration={onOpenSecretMigration}
                    />
                  )}
                </div>
              </div>
            ))}

            <div>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() =>
                  setTelegramAccounts((prev) => [
                    ...prev,
                    {
                      raw: {},
                      name: `tg_${prev.length + 1}`,
                      bot_token_ref: '',
                      mode: 'polling',
                      webhook_secret_ref: '',
                      persona: '',
                      accept_private_chats: true,
                    },
                  ])
                }
              >
                <PlusIcon size={14} />
                <span>Add Telegram Account</span>
              </button>
            </div>
          </div>
        )}

        {activeTab === 'slack' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="channel-slack-panel">
            <div className="toggle-row">
              <div>
                <strong>Enable Slack</strong>
                <div className="field-hint">Socket Mode (outbound WebSocket) or HTTP Events API. Tier 2 · Restart.</div>
              </div>
              <button
                type="button"
                role="switch"
                aria-checked={slackEnabled}
                aria-label="Enable Slack"
                className="switch"
                onClick={() => setSlackEnabled((v) => !v)}
              >
                <span className="switch-thumb" />
              </button>
            </div>
            <div className="grid-2">
              <div className="field">
                <span className="field-label">Connection Mode</span>
                <div className="row-actions">
                  {(['socket', 'http'] as const).map((m) => (
                    <button
                      key={m}
                      type="button"
                      aria-pressed={slackMode === m}
                      className={`btn btn-sm ${slackMode === m ? 'btn-primary' : ''}`}
                      onClick={() => setSlackMode(m)}
                    >
                      {m === 'socket' ? 'Socket Mode' : 'HTTP Events'}
                    </button>
                  ))}
                </div>
              </div>
              <div className="field">
                <label className="field-label" htmlFor="slack-team-id">
                  Team ID
                </label>
                <input
                  id="slack-team-id"
                  className="input mono"
                  value={slackTeamId}
                  onChange={(e) => setSlackTeamId(e.target.value)}
                  placeholder="T01234567"
                />
              </div>
              <div className="field">
                <label className="field-label" htmlFor="slack-instance">
                  Instance Name
                </label>
                <input
                  id="slack-instance"
                  className="input mono"
                  value={slackInstance}
                  onChange={(e) => setSlackInstance(e.target.value)}
                  placeholder="workspace-main"
                />
              </div>
              <div className="field">
                <label className="field-label" htmlFor="slack-persona">
                  Persona Override
                </label>
                {personas.length > 0 ? (
                  <select
                    id="slack-persona"
                    className="select"
                    value={slackPersona}
                    onChange={(e) => setSlackPersona(e.target.value)}
                  >
                    <option value="">Default persona</option>
                    {slackPersona && !personas.some((p) => p.id === slackPersona) && (
                      <option value={slackPersona}>{slackPersona}</option>
                    )}
                    {personas.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name}
                      </option>
                    ))}
                  </select>
                ) : (
                  <input
                    id="slack-persona"
                    className="input mono"
                    value={slackPersona}
                    onChange={(e) => setSlackPersona(e.target.value)}
                  />
                )}
              </div>
              <VaultSecretSelect
                id="slack-bot-token-ref"
                label="Bot Token"
                value={slackBotTokenRef}
                secrets={secrets}
                suggestedName="slack_bot_token"
                onChange={setSlackBotTokenRef}
                onPutSecret={onPutSecret}
                onOpenSecretMigration={onOpenSecretMigration}
              />
              <VaultSecretSelect
                id="slack-app-token-ref"
                label="App Token (Socket Mode)"
                value={slackAppTokenRef}
                secrets={secrets}
                suggestedName="slack_app_token"
                onChange={setSlackAppTokenRef}
                onPutSecret={onPutSecret}
                onOpenSecretMigration={onOpenSecretMigration}
              />
              <VaultSecretSelect
                id="slack-signing-secret-ref"
                label="Signing Secret (HTTP Mode)"
                value={slackSigningSecretRef}
                secrets={secrets}
                suggestedName="slack_signing_secret"
                onChange={setSlackSigningSecretRef}
                onPutSecret={onPutSecret}
                onOpenSecretMigration={onOpenSecretMigration}
              />
            </div>
          </div>
        )}

        {activeTab === 'matrix' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="channel-matrix-panel">
            <div className="toggle-row">
              <div>
                <strong>Enable Matrix</strong>
                <div className="field-hint">
                  Turning on Matrix automatically includes the Matrix E2EE host capability and restarts Aura.
                </div>
              </div>
              <button
                type="button"
                role="switch"
                aria-checked={matrixEnabled}
                aria-label="Enable Matrix"
                className="switch"
                onClick={() => setMatrixEnabled((v) => !v)}
              >
                <span className="switch-thumb" />
              </button>
            </div>
            <div className="grid-2">
              <div className="field">
                <label className="field-label" htmlFor="matrix-homeserver">
                  Homeserver URL
                </label>
                <input
                  id="matrix-homeserver"
                  className="input mono"
                  value={matrixHomeserver}
                  onChange={(e) => setMatrixHomeserver(e.target.value)}
                  placeholder="https://matrix.example.org"
                />
              </div>
              <div className="field">
                <label className="field-label" htmlFor="matrix-user-id">
                  User ID
                </label>
                <input
                  id="matrix-user-id"
                  className="input mono"
                  value={matrixUserId}
                  onChange={(e) => setMatrixUserId(e.target.value)}
                  placeholder="@aura:example.org"
                />
              </div>
              <div className="field">
                <label className="field-label" htmlFor="matrix-instance">
                  Instance
                </label>
                <input
                  id="matrix-instance"
                  className="input mono"
                  value={matrixInstance}
                  onChange={(e) => setMatrixInstance(e.target.value)}
                />
              </div>
              <div className="field">
                <label className="field-label" htmlFor="matrix-device-id">
                  Device ID
                </label>
                <input
                  id="matrix-device-id"
                  className="input mono"
                  value={matrixDeviceId}
                  onChange={(e) => setMatrixDeviceId(e.target.value)}
                />
              </div>
              <VaultSecretSelect
                id="matrix-access-token-ref"
                label="Access Token"
                value={matrixAccessTokenRef}
                secrets={secrets}
                suggestedName="matrix_access_token"
                onChange={setMatrixAccessTokenRef}
                onPutSecret={onPutSecret}
                onOpenSecretMigration={onOpenSecretMigration}
              />
              <VaultSecretSelect
                id="matrix-refresh-token-ref"
                label="Refresh Token"
                value={matrixRefreshTokenRef}
                secrets={secrets}
                suggestedName="matrix_refresh_token"
                onChange={setMatrixRefreshTokenRef}
                onPutSecret={onPutSecret}
                onOpenSecretMigration={onOpenSecretMigration}
              />
              <VaultSecretSelect
                id="matrix-recovery-key-ref"
                label="Recovery Key"
                value={matrixRecoveryKeyRef}
                secrets={secrets}
                suggestedName="matrix_recovery_key"
                onChange={setMatrixRecoveryKeyRef}
                onPutSecret={onPutSecret}
                onOpenSecretMigration={onOpenSecretMigration}
              />
            </div>
            <div className="toggle-row">
              <span>Require Verified Devices</span>
              <button
                type="button"
                role="switch"
                aria-checked={matrixRequireVerified}
                aria-label="Require Verified Matrix Devices"
                className="switch"
                onClick={() => setMatrixRequireVerified((v) => !v)}
              >
                <span className="switch-thumb" />
              </button>
            </div>
          </div>
        )}

        {activeTab === 'email' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="channel-email-panel">
            <div className="toggle-row">
              <div>
                <strong>Enable Email Channel</strong>
                <div className="field-hint">IMAP ingress and SMTP outbound replies across one or more mailboxes.</div>
              </div>
              <button
                type="button"
                role="switch"
                aria-checked={emailEnabled}
                aria-label="Enable Email"
                className="switch"
                onClick={() => setEmailEnabled((v) => !v)}
              >
                <span className="switch-thumb" />
              </button>
            </div>

            {emailAccounts.map((acc, idx) => (
              <div key={`email-${idx}`} className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
                <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                  <strong className="mono">Mailbox #{idx + 1}</strong>
                  <button
                    type="button"
                    className="btn btn-ghost btn-icon"
                    aria-label={`Remove email account ${acc.name}`}
                    onClick={() => setEmailAccounts((prev) => prev.filter((_, i) => i !== idx))}
                  >
                    <TrashIcon size={14} />
                  </button>
                </div>
                <div className="grid-2">
                  <div className="field">
                    <label className="field-label" htmlFor={`email-name-${idx}`}>
                      Account Name
                    </label>
                    <input
                      id={`email-name-${idx}`}
                      className="input mono"
                      value={acc.name}
                      onChange={(e) =>
                        setEmailAccounts((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, name: e.target.value } : item)),
                        )
                      }
                    />
                  </div>
                  <div className="field">
                    <label className="field-label" htmlFor={`email-address-${idx}`}>
                      Email Address
                    </label>
                    <input
                      id={`email-address-${idx}`}
                      className="input mono"
                      value={acc.address}
                      placeholder="aura@example.com"
                      onChange={(e) =>
                        setEmailAccounts((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, address: e.target.value } : item)),
                        )
                      }
                    />
                  </div>
                  <div className="field">
                    <label className="field-label" htmlFor={`email-imap-host-${idx}`}>
                      IMAP Host
                    </label>
                    <input
                      id={`email-imap-host-${idx}`}
                      className="input mono"
                      value={acc.imap_host}
                      placeholder="imap.example.com"
                      onChange={(e) =>
                        setEmailAccounts((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, imap_host: e.target.value } : item)),
                        )
                      }
                    />
                  </div>
                  <div className="field">
                    <label className="field-label" htmlFor={`email-imap-port-${idx}`}>
                      IMAP Port
                    </label>
                    <input
                      id={`email-imap-port-${idx}`}
                      type="number"
                      className="input mono"
                      value={acc.imap_port}
                      onChange={(e) =>
                        setEmailAccounts((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, imap_port: e.target.value } : item)),
                        )
                      }
                    />
                  </div>
                  <div className="field">
                    <label className="field-label" htmlFor={`email-imap-user-${idx}`}>
                      IMAP Username
                    </label>
                    <input
                      id={`email-imap-user-${idx}`}
                      className="input mono"
                      value={acc.imap_username}
                      onChange={(e) =>
                        setEmailAccounts((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, imap_username: e.target.value } : item)),
                        )
                      }
                    />
                  </div>
                  <VaultSecretSelect
                    id={`email-imap-pass-${idx}`}
                    label="IMAP Password"
                    value={acc.imap_password_ref}
                    secrets={secrets}
                    suggestedName={`email_imap_password_${idx + 1}`}
                    onChange={(nextVal) =>
                      setEmailAccounts((prev) =>
                        prev.map((item, i) => (i === idx ? { ...item, imap_password_ref: nextVal } : item)),
                      )
                    }
                    onPutSecret={onPutSecret}
                    onOpenSecretMigration={onOpenSecretMigration}
                  />
                  <div className="field">
                    <label className="field-label" htmlFor={`email-smtp-host-${idx}`}>
                      SMTP Host
                    </label>
                    <input
                      id={`email-smtp-host-${idx}`}
                      className="input mono"
                      value={acc.smtp_host}
                      placeholder="smtp.example.com"
                      onChange={(e) =>
                        setEmailAccounts((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, smtp_host: e.target.value } : item)),
                        )
                      }
                    />
                  </div>
                  <div className="field">
                    <label className="field-label" htmlFor={`email-smtp-port-${idx}`}>
                      SMTP Port
                    </label>
                    <input
                      id={`email-smtp-port-${idx}`}
                      type="number"
                      className="input mono"
                      value={acc.smtp_port}
                      onChange={(e) =>
                        setEmailAccounts((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, smtp_port: e.target.value } : item)),
                        )
                      }
                    />
                  </div>
                  <div className="field">
                    <label className="field-label" htmlFor={`email-smtp-user-${idx}`}>
                      SMTP Username
                    </label>
                    <input
                      id={`email-smtp-user-${idx}`}
                      className="input mono"
                      value={acc.smtp_username}
                      onChange={(e) =>
                        setEmailAccounts((prev) =>
                          prev.map((item, i) => (i === idx ? { ...item, smtp_username: e.target.value } : item)),
                        )
                      }
                    />
                  </div>
                  <VaultSecretSelect
                    id={`email-smtp-pass-${idx}`}
                    label="SMTP Password"
                    value={acc.smtp_password_ref}
                    secrets={secrets}
                    suggestedName={`email_smtp_password_${idx + 1}`}
                    onChange={(nextVal) =>
                      setEmailAccounts((prev) =>
                        prev.map((item, i) => (i === idx ? { ...item, smtp_password_ref: nextVal } : item)),
                      )
                    }
                    onPutSecret={onPutSecret}
                    onOpenSecretMigration={onOpenSecretMigration}
                  />
                </div>
              </div>
            ))}

            <div>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() =>
                  setEmailAccounts((prev) => [
                    ...prev,
                    {
                      raw: {},
                      name: prev.length === 0 ? 'primary' : `mailbox_${prev.length + 1}`,
                      address: '',
                      persona: '',
                      imap_host: '',
                      imap_port: '993',
                      imap_username: '',
                      imap_password_ref: '',
                      imap_folder: 'INBOX',
                      imap_poll_interval: '1m',
                      smtp_host: '',
                      smtp_port: '587',
                      smtp_username: '',
                      smtp_password_ref: '',
                    },
                  ])
                }
              >
                <PlusIcon size={14} />
                <span>Add Email Account</span>
              </button>
            </div>
          </div>
        )}

        {activeTab === 'advanced' && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="channel-advanced-panel">
            {channelsSchemaProps?.app && (
              <div className="card card-compact">
                <h2 className="card-title">App Push &amp; Companion Channel</h2>
                <SchemaFormRenderer
                  schema={channelsSchemaProps.app}
                  value={appChannelDraft}
                  pointerPrefix="/channels/app"
                  provenance={doc.provenance}
                  secrets={secrets}
                  onChange={setAppChannelDraft}
                  onOpenSecretMigration={onOpenSecretMigration}
                />
              </div>
            )}
            {channelsSchemaProps?.http && (
              <div className="card card-compact">
                <h2 className="card-title">HTTP Chat API</h2>
                <SchemaFormRenderer
                  schema={channelsSchemaProps.http}
                  value={httpChannelDraft}
                  pointerPrefix="/channels/http"
                  provenance={doc.provenance}
                  secrets={secrets}
                  onChange={setHttpChannelDraft}
                  onOpenSecretMigration={onOpenSecretMigration}
                />
              </div>
            )}
            {!channelsSchemaProps?.app && !channelsSchemaProps?.http && (
              <p className="card-subtitle">App Push and HTTP API controls render automatically once schema loads.</p>
            )}
          </div>
        )}

        <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
          <button type="button" className="btn btn-primary" onClick={() => void handleSave()} disabled={phase !== null}>
            Save Channels
          </button>
        </div>
      </div>
    </div>
  );
}
