import { useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type { DiscoverPluginItem, PersonaSummary } from '../../api/types';
import { XIcon } from '../../components/Icons';
import {
  applySignedConfigPatch,
  buildAddMcpServerPatch,
  signAndStoreVaultSecret,
} from './pluginConfigHelpers';

export type AddModalMode = 'mcp' | 'local_plugin';

interface AddMcpServerModalProps {
  client: AuraWorkspaceClient;
  mode: AddModalMode | null;
  preset?: DiscoverPluginItem | null;
  personas: PersonaSummary[];
  onClose: () => void;
  onAdded: (message: string) => Promise<void> | void;
}

export function AddMcpServerModal({
  client,
  mode,
  preset,
  personas,
  onClose,
  onAdded,
}: AddMcpServerModalProps) {
  const [name, setName] = useState('');
  const [transport, setTransport] = useState<'stdio' | 'streamable_http' | 'legacy_sse'>('streamable_http');
  const [command, setCommand] = useState('');
  const [argsText, setArgsText] = useState('');
  const [url, setUrl] = useState('');
  const [tokenValues, setTokenValues] = useState<Record<string, string>>({});
  const [compatibilityAck, setCompatibilityAck] = useState(false);
  const [enableForAura, setEnableForAura] = useState(true);
  const [localPluginRef, setLocalPluginRef] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    setError(null);
    setTokenValues({});
    setCompatibilityAck(false);
    setEnableForAura(true);
    setLocalPluginRef('');
    if (preset?.mcp_preset) {
      const tpl = preset.mcp_preset;
      setName(tpl.name);
      setTransport(
        tpl.transport === 'stdio'
          ? 'stdio'
          : tpl.transport === 'legacy_sse'
            ? 'legacy_sse'
            : 'streamable_http',
      );
      setCommand(tpl.command || '');
      setArgsText((tpl.args || []).join(' '));
      setUrl(tpl.url || '');
    } else {
      setName('');
      setTransport('streamable_http');
      setCommand('');
      setArgsText('');
      setUrl('');
    }
    return () => {
      setTokenValues({});
    };
  }, [mode, preset?.id]);

  if (!mode) return null;

  const envPlaceholders = preset?.mcp_preset?.env_placeholders || [];

  const handleSubmitMcp = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    const cleanName = name.trim().toLowerCase();
    if (!/^[a-z][a-z0-9_-]{0,62}$/.test(cleanName)) {
      setError('Server name must start with a lowercase letter and use only a-z, 0-9, -, or _.');
      return;
    }
    if (transport === 'stdio') {
      const trimmedCmd = command.trim();
      if (!trimmedCmd) {
        setError('Absolute executable path is required for stdio MCP servers (for example: /usr/local/bin/npx).');
        return;
      }
      if (!trimmedCmd.startsWith('/') && !/^[A-Za-z]:[\\/]/.test(trimmedCmd)) {
        setError('Command must be an absolute path on your Aura server (for example: /usr/local/bin/npx).');
        return;
      }
    }
    if (transport !== 'stdio' && !url.trim()) {
      setError('Server URL is required for HTTP/SSE MCP servers.');
      return;
    }
    if (transport === 'legacy_sse' && !compatibilityAck) {
      setError('Please acknowledge legacy SSE transport compatibility before adding this server.');
      return;
    }
    setBusy(true);
    try {
      let primaryVaultName: string | undefined;
      const environmentSecrets: Record<string, string> = {};
      for (const ph of envPlaceholders) {
        const val = (tokenValues[ph.vault_name] || '').trim();
        if (val) {
          await signAndStoreVaultSecret(client, ph.vault_name, val, 'global');
          if (!primaryVaultName) {
            primaryVaultName = ph.vault_name;
          }
          if (ph.key) {
            environmentSecrets[ph.key] = `vault://${ph.vault_name}`;
          }
        }
      }
      setTokenValues({});
      const doc = await client.getConfig();
      const args = argsText
        .trim()
        .split(/\s+/)
        .filter(Boolean);
      const patch = buildAddMcpServerPatch(
        doc,
        {
          name: cleanName,
          transport,
          command: command.trim(),
          args,
          url: url.trim(),
          staticCredentialVaultName: transport !== 'stdio' ? primaryVaultName : undefined,
          environmentSecrets: transport === 'stdio' ? environmentSecrets : undefined,
          compatibilityAck: transport === 'legacy_sse' ? compatibilityAck : undefined,
          enableForPersonas: enableForAura ? ['main'] : [],
        },
        personas,
      );
      const { restartRequired } = await applySignedConfigPatch(client, patch, `Add MCP server ${cleanName}`, doc);
      const restartSuffix = restartRequired
        ? ' Restart Aura from Settings to start the server, then approve trust to pin its tools.'
        : ' Approve trust in Details to pin its tools.';
      await onAdded(
        enableForAura
          ? `Added MCP server "${cleanName}" and enabled it for Aura.${restartSuffix}`
          : `Added MCP server "${cleanName}".${restartSuffix}`,
      );
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to add MCP server.');
    } finally {
      setBusy(false);
    }
  };

  const handleInstallPlugin = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);
    const ref = localPluginRef.trim();
    if (!ref) {
      setError('Enter a curated plugin ID (for example: gmail) or versioned ref (gmail@0.1.0).');
      return;
    }
    setBusy(true);
    try {
      await client.executeOperation('plugin.install', { input: { ref } });
      await onAdded(`Installed "${ref}" into quarantine. Open Details to review and approve it.`);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to install plugin.');
    } finally {
      setBusy(false);
    }
  };

  const title =
    mode === 'local_plugin'
      ? 'Install Plugin by ID'
      : preset
        ? `Add ${preset.name} MCP Server`
        : 'Add Custom MCP Server';

  return (
    <div className="modal-backdrop" role="dialog" aria-modal="true" aria-label={title} data-testid="add-mcp-modal">
      <div className="modal-card" style={{ maxWidth: 520 }}>
        <div className="modal-header">
          <h3 className="modal-title">{title}</h3>
          <button type="button" className="btn btn-ghost btn-icon" aria-label="Close" onClick={onClose}>
            <XIcon size={15} />
          </button>
        </div>

        <div className="modal-body" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          {error && (
            <div className="banner banner-danger" role="alert">
              <span>{error}</span>
            </div>
          )}

          {mode === 'local_plugin' ? (
            <form onSubmit={(e) => void handleInstallPlugin(e)} style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
              <label className="field">
                <span className="field-label">Plugin Registry Reference</span>
                <input
                  className="input"
                  placeholder="gmail or github@0.1.0"
                  value={localPluginRef}
                  data-testid="install-plugin-ref-input"
                  onChange={(e) => setLocalPluginRef(e.target.value)}
                />
                <span className="field-hint">
                  Installs from Aura&apos;s signed curated registry into quarantine. Nothing runs until you review and approve.
                </span>
              </label>
              <div className="row-actions" style={{ justifyContent: 'flex-end', gap: 8 }}>
                <button type="button" className="btn" onClick={onClose} disabled={busy}>
                  Cancel
                </button>
                <button type="submit" className="btn btn-primary" disabled={busy} data-testid="install-plugin-submit-btn">
                  {busy ? 'Installing…' : 'Install into Quarantine'}
                </button>
              </div>
            </form>
          ) : (
            <form onSubmit={(e) => void handleSubmitMcp(e)} style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
              {preset?.description && <p className="field-hint" style={{ margin: 0 }}>{preset.description}</p>}

              <label className="field">
                <span className="field-label">Server Name</span>
                <input
                  className="input"
                  placeholder="context7"
                  value={name}
                  data-testid="mcp-name-input"
                  onChange={(e) => setName(e.target.value)}
                />
              </label>

              <label className="field">
                <span className="field-label">Transport</span>
                <select
                  className="select"
                  value={transport}
                  data-testid="mcp-transport-select"
                  onChange={(e) =>
                    setTransport(e.target.value as 'stdio' | 'streamable_http' | 'legacy_sse')
                  }
                >
                  <option value="streamable_http">Remote HTTP (Streamable HTTP)</option>
                  <option value="stdio">Local Command (stdio)</option>
                  <option value="legacy_sse">Legacy SSE</option>
                </select>
              </label>

              {transport === 'stdio' ? (
                <>
                  <label className="field">
                    <span className="field-label">Executable Path (Absolute)</span>
                    <input
                      className="input mono"
                      placeholder="/usr/local/bin/npx"
                      value={command}
                      data-testid="mcp-command-input"
                      onChange={(e) => setCommand(e.target.value)}
                    />
                    {!command && (
                      <span className="field-hint">
                        Enter the absolute path to npx or your MCP binary on the Aura server (e.g. /usr/local/bin/npx).
                      </span>
                    )}
                  </label>
                  <label className="field">
                    <span className="field-label">Arguments (space-separated)</span>
                    <input
                      className="input mono"
                      placeholder="-y @upstash/context7-mcp"
                      value={argsText}
                      data-testid="mcp-args-input"
                      onChange={(e) => setArgsText(e.target.value)}
                    />
                  </label>
                </>
              ) : (
                <>
                  <label className="field">
                    <span className="field-label">Endpoint URL</span>
                    <input
                      className="input mono"
                      type="url"
                      placeholder="https://mcp.example.com/mcp"
                      value={url}
                      data-testid="mcp-url-input"
                      onChange={(e) => setUrl(e.target.value)}
                    />
                  </label>
                  {transport === 'legacy_sse' && (
                    <label className="row-actions" style={{ gap: 8, cursor: 'pointer', fontSize: 13 }}>
                      <input
                        type="checkbox"
                        checked={compatibilityAck}
                        data-testid="mcp-legacy-sse-ack-checkbox"
                        onChange={(e) => setCompatibilityAck(e.target.checked)}
                      />
                      <span>I acknowledge this server uses deprecated Legacy SSE transport</span>
                    </label>
                  )}
                </>
              )}

              {envPlaceholders.map((ph) => (
                <label key={ph.vault_name} className="field">
                  <span className="field-label">{ph.label}</span>
                  <input
                    className="input"
                    type="password"
                    autoComplete="off"
                    placeholder={ph.placeholder || 'Optional API token'}
                    value={tokenValues[ph.vault_name] || ''}
                    data-testid={`mcp-secret-input-${ph.vault_name}`}
                    onChange={(e) =>
                      setTokenValues((prev) => ({
                        ...prev,
                        [ph.vault_name]: e.target.value,
                      }))
                    }
                  />
                </label>
              ))}

              <label className="row-actions" style={{ gap: 8, cursor: 'pointer', fontSize: 13 }}>
                <input
                  type="checkbox"
                  checked={enableForAura}
                  data-testid="mcp-enable-for-aura-checkbox"
                  onChange={(e) => setEnableForAura(e.target.checked)}
                />
                <span>Enable for Aura (default assistant)</span>
              </label>

              <div className="row-actions" style={{ justifyContent: 'flex-end', gap: 8, marginTop: 4 }}>
                <button type="button" className="btn" onClick={onClose} disabled={busy}>
                  Cancel
                </button>
                <button type="submit" className="btn btn-primary" disabled={busy} data-testid="add-mcp-submit-btn">
                  {busy ? 'Adding…' : 'Add MCP Server'}
                </button>
              </div>
            </form>
          )}
        </div>
      </div>
    </div>
  );
}
