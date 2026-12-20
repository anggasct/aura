import { useState } from 'react';
import type { ConfigDocumentResponse, SecretMeta, TestConnectionResponse } from '../../api/types';
import { CheckCircleIcon } from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';

interface ChannelsScreenProps {
  doc: ConfigDocumentResponse;
  secrets: SecretMeta[];
  onApplyPatch: (patch: Record<string, unknown>, reason: string) => Promise<boolean | void>;
  onTestConnection: (params: {
    kind: string;
    provider: string;
    credentialRef?: string;
  }) => Promise<TestConnectionResponse>;
}

export function ChannelsScreen({ doc, secrets, onApplyPatch, onTestConnection }: ChannelsScreenProps) {
  const chCfg = (doc.config.channels as Record<string, Record<string, unknown>> | undefined) || {};
  const discord = chCfg.discord || {};
  const telegram = chCfg.telegram || {};
  const email = chCfg.email || {};

  const discordAccounts = (discord.accounts as Array<Record<string, unknown>> | undefined) || [];
  const telegramAccounts = (telegram.accounts as Array<Record<string, unknown>> | undefined) || [];

  const [discordEnabled, setDiscordEnabled] = useState(Boolean(discord.enabled));
  const [discordTokenRef, setDiscordTokenRef] = useState(String(discordAccounts[0]?.bot_token_ref || ''));
  const [telegramEnabled, setTelegramEnabled] = useState(Boolean(telegram.enabled));
  const [telegramTokenRef, setTelegramTokenRef] = useState(String(telegramAccounts[0]?.bot_token_ref || ''));
  const [emailEnabled, setEmailEnabled] = useState(Boolean(email.enabled));
  const [phase, setPhase] = useState<string | null>(null);
  const [probe, setProbe] = useState<TestConnectionResponse | null>(null);
  const [error, setError] = useState<string | null>(null);

  const handleSave = async () => {
    setError(null);
    setPhase('Validating → Applying channel adapters → Reconnecting channels');
    try {
      await onApplyPatch(
        {
          channels: {
            discord: {
              enabled: discordEnabled,
              ...(discordTokenRef
                ? {
                    accounts: [
                      {
                        ...(discordAccounts[0] || {}),
                        name: String(discordAccounts[0]?.name || 'primary'),
                        bot_token_ref: discordTokenRef,
                      },
                      ...discordAccounts.slice(1),
                    ],
                  }
                : {}),
            },
            telegram: {
              enabled: telegramEnabled,
              ...(telegramTokenRef
                ? {
                    accounts: [
                      {
                        ...(telegramAccounts[0] || {}),
                        name: String(telegramAccounts[0]?.name || 'primary'),
                        bot_token_ref: telegramTokenRef,
                      },
                      ...telegramAccounts.slice(1),
                    ],
                  }
                : {}),
            },
            email: {
              enabled: emailEnabled,
            },
          },
        },
        'update channels configuration',
      );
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
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Channels</h1>
            <p className="card-subtitle">
              Configure Discord, Telegram, Email, and App push delivery using <code className="mono">vault://</code>{' '}
              credentials.
            </p>
          </div>
          <span className="badge badge-global">Tier 1 Hot Reload</span>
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

        <div className="grid-2">
          <div className="card card-compact">
            <div className="toggle-row">
              <strong>Discord</strong>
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
            <div className="field">
              <label className="field-label" htmlFor="discord-ref">
                Bot Token Ref
              </label>
              <select
                id="discord-ref"
                className="select mono"
                value={discordTokenRef}
                onChange={(e) => setDiscordTokenRef(e.target.value)}
              >
                <option value="">Select vault:// secret</option>
                {secrets.map((s) => (
                  <option key={s.name} value={`vault://${s.name}`}>
                    vault://{s.name}
                  </option>
                ))}
              </select>
            </div>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => void handleProbe('discord', discordTokenRef)}
              disabled={phase !== null}
            >
              Test Discord Connection
            </button>
          </div>

          <div className="card card-compact">
            <div className="toggle-row">
              <strong>Telegram</strong>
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
            <div className="field">
              <label className="field-label" htmlFor="telegram-ref">
                Bot Token Ref
              </label>
              <select
                id="telegram-ref"
                className="select mono"
                value={telegramTokenRef}
                onChange={(e) => setTelegramTokenRef(e.target.value)}
              >
                <option value="">Select vault:// secret</option>
                {secrets.map((s) => (
                  <option key={s.name} value={`vault://${s.name}`}>
                    vault://{s.name}
                  </option>
                ))}
              </select>
            </div>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => void handleProbe('telegram', telegramTokenRef)}
              disabled={phase !== null}
            >
              Test Telegram Connection
            </button>
          </div>
        </div>

        <div className="toggle-row">
          <div>
            <strong>Email Channel</strong>
            <div className="field-hint">Enable IMAP/SMTP email ingress and outbound replies.</div>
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

        <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
          <button type="button" className="btn btn-primary" onClick={() => void handleSave()} disabled={phase !== null}>
            Save Channels
          </button>
        </div>
      </div>
    </div>
  );
}
