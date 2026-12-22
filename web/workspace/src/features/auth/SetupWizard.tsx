import { useEffect, useState } from 'react';
import { AuraApiError, type AuraWorkspaceClient } from '../../api/client';
import type {
  DiscoveredModel,
  SetupStatusResponse,
  TestConnectionResponse,
} from '../../api/types';
import { AuraBrandMark, CheckCircleIcon, FingerprintIcon, RefreshIcon, ShieldLockIcon } from '../../components/Icons';
import { formatContextTokens } from '../../components/ModelDiscoveryPicker';
import { PhaseProgress } from '../../components/PhaseProgress';
import { canonicalJson, generateAndStoreDeviceKey, sha256Hex } from '../../platform/crypto';
import { computeProbeUnlockPayloadSha256 } from '../../platform/probeDigest';
import { createWebAuthnCredential, isWebAuthnSupported } from '../../platform/webauthn';
import { formatPricingPill, slugifyModelKey } from '../settings/ModelsScreen';

interface SetupWizardProps {
  client: AuraWorkspaceClient;
  onComplete: () => Promise<void>;
  onAlreadyClaimed: () => void;
}

const PROVIDER_PRESETS = [
  {
    id: 'anthropic',
    label: 'Anthropic',
    protocol: 'anthropic_messages',
    defaultModel: 'claude-sonnet-4-5',
    secretName: 'anthropic_api_key',
    defaultBaseUrl: 'https://api.anthropic.com',
    sessionBehavior: 'none',
  },
  {
    id: 'openai',
    label: 'OpenAI',
    protocol: 'openai_responses',
    defaultModel: 'gpt-4.1',
    secretName: 'openai_api_key',
    defaultBaseUrl: 'https://api.openai.com/v1',
    sessionBehavior: 'none',
  },
  {
    id: 'gemini',
    label: 'Google Gemini',
    protocol: 'gemini_native',
    defaultModel: 'gemini-2.5-pro',
    secretName: 'gemini_api_key',
    defaultBaseUrl: 'https://generativelanguage.googleapis.com',
    sessionBehavior: 'none',
  },
  {
    id: 'openrouter',
    label: 'OpenRouter',
    protocol: 'openai_chat_compat',
    defaultModel: 'anthropic/claude-sonnet-4-5',
    secretName: 'openrouter_api_key',
    defaultBaseUrl: 'https://openrouter.ai/api/v1',
    sessionBehavior: 'none',
  },
  {
    id: 'opencode-go',
    label: 'OpenCode Go',
    protocol: 'openai_responses',
    defaultModel: 'claude-sonnet-4-5',
    secretName: 'opencode_api_key',
    defaultBaseUrl: 'https://opencode.ai/zen/go',
    sessionBehavior: 'opencode-session',
  },
  {
    id: 'custom',
    label: 'Custom OpenAI-Compatible / Gateway',
    protocol: 'openai_chat_compat',
    defaultModel: '',
    secretName: 'custom_provider_api_key',
    defaultBaseUrl: '',
    sessionBehavior: 'none',
  },
  {
    id: 'ollama',
    label: 'Local Ollama',
    protocol: 'openai_chat_compat',
    defaultModel: 'llama3.3',
    secretName: '',
    defaultBaseUrl: 'http://127.0.0.1:11434/v1',
    sessionBehavior: 'none',
  },
];

const CUSTOM_PROTOCOLS = [
  { id: 'openai_chat_compat', label: 'OpenAI Chat Compat' },
  { id: 'openai_responses', label: 'OpenAI Responses' },
  { id: 'anthropic_messages', label: 'Anthropic Messages' },
  { id: 'gemini_native', label: 'Gemini Native' },
];

export function SetupWizard({ client, onComplete, onAlreadyClaimed }: SetupWizardProps) {
  const [step, setStep] = useState<1 | 2 | 3 | 4>(1);
  const [status, setStatus] = useState<SetupStatusResponse | null>(null);
  const [claimed, setClaimed] = useState(false);
  const [token, setToken] = useState('');
  const [deviceName, setDeviceName] = useState('Operator Browser');
  const [passkeyRegistered, setPasskeyRegistered] = useState(false);
  const [passkeyWarning, setPasskeyWarning] = useState<string | null>(null);

  const [provider, setProvider] = useState('anthropic');
  const [customProtocol, setCustomProtocol] = useState('openai_chat_compat');
  const [customBaseUrl, setCustomBaseUrl] = useState('');
  const [primaryModel, setPrimaryModel] = useState<DiscoveredModel>({ id: 'claude-sonnet-4-5', context_tokens: 200000 });
  const [fastModel, setFastModel] = useState<DiscoveredModel | null>(null);
  const [apiKey, setApiKey] = useState('');
  const [probeResult, setProbeResult] = useState<TestConnectionResponse | null>(null);
  const [discoveredModels, setDiscoveredModels] = useState<DiscoveredModel[]>([]);
  const [discoverySupported, setDiscoverySupported] = useState<boolean | null>(null);
  const [showCustomModelInput, setShowCustomModelInput] = useState(false);
  const [modelSearch, setModelSearch] = useState('');

  const [personaName, setPersonaName] = useState('Aura');
  const [personaSoul, setPersonaSoul] = useState('You are Aura, a calm, direct personal AI assistant.');
  const [budgetTokens, setBudgetTokens] = useState('16000');
  const [safetyPreset, setSafetyPreset] = useState<'auto_safe' | 'strict'>('auto_safe');
  const [enabledCapabilities, setEnabledCapabilities] = useState<string[]>(['provider-search', 'public-web']);

  const normalizedCapsKey = [...enabledCapabilities].sort().join(',');
  const activeCapabilityPreset: 'research' | 'assistant' | 'chat_only' | null =
    normalizedCapsKey === 'provider-search,public-web'
      ? 'research'
      : normalizedCapsKey === 'exec-linux,provider-search,public-web,workspace-read,workspace-write'
        ? 'assistant'
        : normalizedCapsKey === ''
          ? 'chat_only'
          : null;

  const applyCapabilityPreset = (next: 'research' | 'assistant' | 'chat_only') => {
    if (next === 'research') {
      setEnabledCapabilities(['provider-search', 'public-web']);
    } else if (next === 'assistant') {
      setEnabledCapabilities(['provider-search', 'public-web', 'workspace-read', 'workspace-write', 'exec-linux']);
    } else {
      setEnabledCapabilities([]);
    }
  };

  const toggleSetupCapability = (capId: string) => {
    setEnabledCapabilities((prev) =>
      prev.includes(capId) ? prev.filter((c) => c !== capId) : [...prev, capId],
    );
  };

  const [telegramToken, setTelegramToken] = useState('');
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const urlToken = params.get('token');
    if (urlToken) {
      setToken(urlToken);
      window.history.replaceState({}, '', '/setup');
    }

    client
      .getSetupStatus()
      .then((res) => {
        setStatus(res);
        if (!res.unclaimed) {
          setClaimed(true);
        }
      })
      .catch((err) => {
        if (err instanceof AuraApiError && (err.status === 410 || err.code === 'setup_already_claimed')) {
          setClaimed(true);
        } else {
          setError(err instanceof Error ? err.message : 'Unable to reach setup status endpoint');
        }
      });
  }, [client]);

  const handleClaimAndEnroll = async () => {
    setError(null);
    setPasskeyWarning(null);
    setPhase('Generating non-extractable device key & claiming owner device');
    try {
      const key = await generateAndStoreDeviceKey();
      const claimRes = await client.claimSetup({
        setup_token: token.trim(),
        device_name: deviceName.trim() || 'Operator Browser',
        platform: 'web',
        public_key_alg: key.alg,
        public_key_b64: key.publicKeyB64,
      });

      setPhase('Exchanging one-time credential for HttpOnly session cookie');
      await client.exchangeWebSession(claimRes.credential);

      if (isWebAuthnSupported()) {
        setPhase('Enrolling WebAuthn Passkey');
        try {
          const creationOpts = await client.beginWebAuthnRegistration();
          const attestation = await createWebAuthnCredential(creationOpts);
          await client.finishWebAuthnRegistration(attestation);
          setPasskeyRegistered(true);
        } catch (pkErr) {
          setPasskeyRegistered(false);
          const detail = pkErr instanceof Error ? pkErr.message : 'Passkey prompt was cancelled or unavailable';
          setPasskeyWarning(
            `Owner device paired, but optional Passkey enrollment did not complete (${detail}). You can finish setup now and register a Passkey later in Settings → Security.`,
          );
        }
      }
      setPhase(null);
      setStep(2);
    } catch (err) {
      setPhase(null);
      setError(err instanceof Error ? err.message : 'Setup claim failed');
    }
  };

  const handleConnectAndDiscover = async () => {
    setError(null);
    setProbeResult(null);
    setPhase('Connecting to provider & discovering available models');
    try {
      let res: TestConnectionResponse;
      if (provider === 'ollama') {
        const baseUrl = 'http://127.0.0.1:11434/api/tags';
        let baseRevision = 0;
        try {
          const liveDoc = await client.getConfig();
          if (typeof liveDoc?.active_revision === 'number') {
            baseRevision = liveDoc.active_revision;
          }
        } catch {
        }
        const payloadSHA = await computeProbeUnlockPayloadSha256({
          action: 'test_connection',
          baseUrl,
          credentialRef: '',
          allowPrivateEndpoint: true,
        });
        const ch = await client.issueChallenge('config_apply', baseRevision, payloadSHA);
        const proof = await client.bridge.signUnlockChallenge({
          domain: 'config',
          nonce: ch.nonce,
          deviceId: ch.device_id,
          baseRevision: ch.base_revision,
          payloadSha256: ch.payload_sha256,
          webauthnOptions: ch.webauthn_options,
        });
        res = await client.testConnection({
          kind: 'model',
          provider,
          baseUrl,
          allowPrivateEndpoint: true,
          unlockProof: proof,
        });
      } else if (provider === 'custom') {
        const trimmedBase = customBaseUrl.trim();
        res = await client.testConnection({
          kind: 'model',
          provider: 'custom',
          protocol: customProtocol,
          baseUrl: trimmedBase || undefined,
          transientCredential: apiKey.trim() || undefined,
        });
      } else {
        res = await client.testConnection({
          kind: 'model',
          provider,
          transientCredential: apiKey.trim() || undefined,
        });
      }
      setProbeResult(res);

      let models = res.discovered_models || [];
      let supported = res.discovery_supported;

      if (res.ok && models.length === 0 && supported !== false) {
        try {
          const disc = await client.discoverModels(
            provider === 'custom'
              ? {
                  provider: 'custom',
                  protocol: customProtocol,
                  base_url: customBaseUrl.trim() || undefined,
                  transient_credential: apiKey.trim() || undefined,
                }
              : {
                  provider,
                  transient_credential: apiKey.trim() || undefined,
                },
          );
          if (disc.ok) {
            models = disc.models || [];
            supported = disc.discovery_supported ?? true;
          }
        } catch {
          supported = false;
        }
      }

      setDiscoveredModels(models);
      setDiscoverySupported(supported ?? (models.length > 0));
      if (models.length > 0) {
        setPrimaryModel(models[0]);
      } else if (supported === false || !res.ok) {
        setShowCustomModelInput(true);
      }
    } catch (err) {
      setDiscoverySupported(false);
      setShowCustomModelInput(true);
      setError(err instanceof Error ? err.message : 'Provider connection failed');
    } finally {
      setPhase(null);
    }
  };

  const handleFinishSetup = async () => {
    setError(null);
    setPhase('Validating → Applying initial configuration → Reloading subsystems');
    try {
      let baseRevision = 0;
      let existingConfig: Record<string, unknown> = {};
      let existingProvenance: Record<string, { locked?: boolean }> = {};
      try {
        const liveDoc = await client.getConfig();
        if (typeof liveDoc?.active_revision === 'number') {
          baseRevision = liveDoc.active_revision;
        }
        if (liveDoc?.config && typeof liveDoc.config === 'object') {
          existingConfig = liveDoc.config;
        }
        if (liveDoc?.provenance && typeof liveDoc.provenance === 'object') {
          existingProvenance = liveDoc.provenance;
        }
      } catch {
      }

      const preset = PROVIDER_PRESETS.find((p) => p.id === provider) || PROVIDER_PRESETS[0];
      const effectiveProtocol = preset.id === 'custom' ? customProtocol : preset.protocol;
      const effectiveBaseUrl = preset.id === 'custom' ? customBaseUrl.trim() : preset.defaultBaseUrl;
      const effectiveModelId = primaryModel.id.trim() || preset.defaultModel;
      if (preset.id === 'custom' && !effectiveBaseUrl) {
        setError('Custom provider requires a Base URL (e.g. https://api.example.com/v1).');
        setPhase(null);
        return;
      }
      if (!effectiveModelId) {
        setError('Please enter or select a primary model ID.');
        setPhase(null);
        return;
      }
      let apiKeyRef: string | undefined;

      if (apiKey.trim() && preset.secretName) {
        const payloadSHA = await sha256Hex(canonicalJson({ name: preset.secretName, mesh_scope: 'global' }));
        const ch = await client.issueChallenge('secret_write', baseRevision, payloadSHA);
        const proof = await client.bridge.signUnlockChallenge({
          domain: 'config',
          nonce: ch.nonce,
          deviceId: ch.device_id,
          baseRevision: ch.base_revision,
          payloadSha256: ch.payload_sha256,
          webauthnOptions: ch.webauthn_options,
        });
        await client.putSecret({
          name: preset.secretName,
          value: apiKey.trim(),
          meshScope: 'global',
          unlockProof: proof,
        });
        apiKeyRef = `vault://${preset.secretName}`;
      }

      let telegramSecretStored = false;
      if (telegramToken.trim()) {
        const tgSHA = await sha256Hex(canonicalJson({ name: 'telegram_bot_token', mesh_scope: 'global' }));
        const tgCh = await client.issueChallenge('secret_write', baseRevision, tgSHA);
        const tgProof = await client.bridge.signUnlockChallenge({
          domain: 'config',
          nonce: tgCh.nonce,
          deviceId: tgCh.device_id,
          baseRevision: tgCh.base_revision,
          payloadSha256: tgCh.payload_sha256,
          webauthnOptions: tgCh.webauthn_options,
        });
        await client.putSecret({
          name: 'telegram_bot_token',
          value: telegramToken.trim(),
          meshScope: 'global',
          unlockProof: tgProof,
        });
        telegramSecretStored = true;
      }

      const defaultTokenizer =
        effectiveProtocol === 'openai_responses' || effectiveProtocol === 'openai_chat_compat'
          ? 'o200k_base'
          : 'heuristic';
      const buildDef = (m: DiscoveredModel) => {
        if (preset.id === 'ollama') {
          return {
            protocol: 'openai_chat_compat',
            model: m.id.trim() || preset.defaultModel,
            base_url: 'http://127.0.0.1:11434/v1',
            capabilities: {
              egress_zone: 'local',
              context_tokens: m.context_tokens && m.context_tokens > 0 ? m.context_tokens : 131072,
              tokenizer: 'heuristic',
            },
          };
        }
        const caps: Record<string, unknown> = {
          context_tokens: m.context_tokens && m.context_tokens > 0 ? m.context_tokens : 128000,
          tokenizer: defaultTokenizer,
        };
        const pricing = m.pricing;
        const hasRates =
          Boolean(pricing) &&
          ((pricing?.micros_per_input_token || 0) > 0 || (pricing?.micros_per_output_token || 0) > 0);
        if (hasRates && pricing) {
          caps.micros_per_input_token = pricing.micros_per_input_token;
          caps.micros_per_output_token = pricing.micros_per_output_token;
        } else {
          caps.unmetered = true;
        }
        return {
          provider: preset.id,
          model: m.id.trim() || preset.defaultModel,
          ...(apiKeyRef ? { api_key_ref: apiKeyRef } : {}),
          capabilities: caps,
        };
      };

      const primaryKey = slugifyModelKey(preset.id, primaryModel.id || preset.defaultModel);
      const definitions: Record<string, unknown> = {
        [primaryKey]: buildDef(primaryModel),
      };
      let auxKey = primaryKey;
      if (fastModel && fastModel.id !== primaryModel.id) {
        auxKey = slugifyModelKey(preset.id, fastModel.id, new Set([primaryKey]));
        definitions[auxKey] = buildDef(fastModel);
      }

      const patch: Record<string, unknown> = {
        models: {
          ...(preset.id !== 'ollama' && effectiveBaseUrl
            ? {
                providers: {
                  [preset.id]: {
                    protocol: effectiveProtocol,
                    base_url: effectiveBaseUrl,
                    auth_scheme: 'bearer',
                    session_behavior: preset.sessionBehavior,
                    ...(apiKeyRef ? { api_key_ref: apiKeyRef } : {}),
                  },
                },
              }
            : {}),
          definitions,
          routing: {
            agent: 'primary',
            summarize: 'auxiliary',
            title: 'auxiliary',
            curation: 'auxiliary',
            compression: 'auxiliary',
            profiling: 'auxiliary',
          },
          ...(fastModel
            ? {
                adaptive: {
                  enabled: true,
                  fast_route: auxKey,
                  deep_route: primaryKey,
                },
              }
            : {}),
        },
        model_routes: {
          default: { candidates: [primaryKey] },
          primary: { candidates: [primaryKey] },
          auxiliary: { candidates: [auxKey] },
        },
        agents: {
          definitions: [
            {
              id: 'main',
              name: personaName.trim() || 'Aura',
              soul: personaSoul.trim(),
              limits: { budget_tokens: Number(budgetTokens) || 16000 },
            },
          ],
        },
        security: {
          approval_mode: safetyPreset,
        },
        ...(enabledCapabilities.length > 0
          ? {
              capabilities: {
                enabled: [...enabledCapabilities].sort(),
              },
            }
          : {}),
      };

      const channelsPatch: Record<string, unknown> = {};
      const existingChannels = (existingConfig.channels as Record<string, unknown> | undefined) || {};
      const existingAppChannel = (existingChannels.app as Record<string, unknown> | undefined) || {};
      const appAlreadyEnabled = existingAppChannel.enabled === true;
      const existingPublicBaseUrl =
        typeof existingAppChannel.public_base_url === 'string' ? existingAppChannel.public_base_url.trim() : '';
      const browserOrigin =
        typeof window !== 'undefined' && window.location?.origin && /^https?:\/\//i.test(window.location.origin)
          ? window.location.origin.replace(/\/+$/, '')
          : '';
      const resolvedPublicBaseUrl = existingPublicBaseUrl || browserOrigin || 'http://localhost:8285';
      const appEnabledLocked = Boolean(
        existingProvenance['/channels/app/enabled']?.locked || existingProvenance['channels.app.enabled']?.locked,
      );
      const appUrlLocked = Boolean(
        existingProvenance['/channels/app/public_base_url']?.locked ||
          existingProvenance['channels.app.public_base_url']?.locked,
      );
      if (!appAlreadyEnabled && !appEnabledLocked) {
        const appPatch: Record<string, unknown> = { enabled: true };
        if (!existingPublicBaseUrl && !appUrlLocked && resolvedPublicBaseUrl) {
          appPatch.public_base_url = resolvedPublicBaseUrl;
        }
        channelsPatch.app = appPatch;
      }

      if (telegramSecretStored) {
        channelsPatch.telegram = {
          enabled: true,
          accounts: [{ name: 'primary', bot_token_ref: 'vault://telegram_bot_token' }],
        };
      }

      if (Object.keys(channelsPatch).length > 0) {
        patch.channels = channelsPatch;
      }

      const plan = await client.validatePatch(baseRevision, patch);
      if (!plan.valid) {
        const msg =
          (plan.errors || []).map((e) => `${e.path}: ${e.message}`).join('; ') ||
          'Initial configuration failed validation';
        setPhase(null);
        setError(msg);
        return;
      }

      const restartAfterApply = Boolean(plan.restart_required);
      let proof;
      if (plan.biometric_required || restartAfterApply) {
        const ch = await client.issueChallenge('config_apply', baseRevision, plan.canonical_patch_sha256);
        proof = await client.bridge.signUnlockChallenge({
          domain: 'config',
          nonce: ch.nonce,
          deviceId: ch.device_id,
          baseRevision: ch.base_revision,
          payloadSha256: ch.payload_sha256,
          webauthnOptions: ch.webauthn_options,
        });
      }

      const applied = await client.applyPatch({
        baseRevision,
        patch,
        reason: 'initial setup wizard',
        unlockProof: proof,
        restartAfterApply,
      });

      if (applied.restarting) {
        setPhase('Activating capabilities & restarting Aura…');
        for (let attempt = 0; attempt < 12; attempt += 1) {
          await new Promise((resolve) => setTimeout(resolve, 600));
          try {
            await client.getMe();
            break;
          } catch {
            // Daemon is mid-restart; retry until back online.
          }
        }
      }

      setPhase(null);
      await onComplete();
    } catch (err) {
      setPhase(null);
      setError(err instanceof Error ? err.message : 'Failed to commit initial configuration');
    }
  };

  if (claimed) {
    return (
      <div className="wizard-shell">
        <div className="card wizard-card">
          <div className="trusted-chrome-tag">
            <ShieldLockIcon size={14} />
            <span>Setup Permanently Locked</span>
          </div>
          <h1 className="card-title">This Aura instance is already claimed</h1>
          <p className="card-subtitle">
            Unclaimed Setup Mode disables permanently after the first owner device pairs. Sign in with your Passkey or
            pair this browser.
          </p>
          <div className="row-actions">
            <button type="button" className="btn btn-primary" onClick={onAlreadyClaimed}>
              Open Passkey Sign-In
            </button>
          </div>
        </div>
      </div>
    );
  }

  const filteredDiscovered = modelSearch.trim()
    ? discoveredModels.filter(
        (m) =>
          m.id.toLowerCase().includes(modelSearch.trim().toLowerCase()) ||
          (m.display_name || '').toLowerCase().includes(modelSearch.trim().toLowerCase()),
      )
    : discoveredModels;

  return (
    <div className="wizard-shell">
      <div className="card wizard-card">
        <div className="brand-mark">
          <div className="brand-glyph">
            <AuraBrandMark size={32} />
          </div>
          <div>
            <div className="brand-title">Set Up Aura</div>
            <div className="brand-sub">First-run setup for your private Aura assistant</div>
            {status?.server_fingerprint && (
              <details className="field-hint" style={{ marginTop: 4 }}>
                <summary style={{ cursor: 'pointer' }}>Station fingerprint</summary>
                <span className="mono">{status.server_fingerprint}</span>
              </details>
            )}
          </div>
        </div>

        <div className="stepper" aria-label="Setup steps">
          <div className={`step-pill ${step === 1 ? 'active' : step > 1 ? 'done' : ''}`}>1. Claim &amp; Passkey</div>
          <div className={`step-pill ${step === 2 ? 'active' : step > 2 ? 'done' : ''}`}>2. LLM Provider</div>
          <div className={`step-pill ${step === 3 ? 'active' : step > 3 ? 'done' : ''}`}>3. Persona &amp; Safety</div>
          <div className={`step-pill ${step === 4 ? 'active' : ''}`}>4. Channels &amp; Finish</div>
        </div>

        {phase && <PhaseProgress label={phase} />}
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        {step === 1 && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
            <div className="field">
              <label className="field-label" htmlFor="setup-token">
                Single-Use Setup Token
              </label>
              <input
                id="setup-token"
                className="input mono"
                value={token}
                onChange={(e) => setToken(e.target.value)}
                placeholder="Paste setup token from terminal"
                autoComplete="off"
              />
            </div>
            <div className="field">
              <label className="field-label" htmlFor="setup-device-name">
                Browser Device Name
              </label>
              <input
                id="setup-device-name"
                className="input"
                value={deviceName}
                onChange={(e) => setDeviceName(e.target.value)}
              />
            </div>
            <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
              <button
                type="button"
                className="btn btn-primary"
                onClick={() => void handleClaimAndEnroll()}
                disabled={!token.trim() || phase !== null}
              >
                <FingerprintIcon size={18} />
                <span>Claim Owner Device &amp; Enroll Passkey</span>
              </button>
            </div>
          </div>
        )}

        {step === 2 && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
            {passkeyRegistered && (
              <div className="banner banner-success">
                <span className="row-actions">
                  <CheckCircleIcon size={18} />
                  <span>Owner device paired via HttpOnly cookie and Passkey enrolled.</span>
                </span>
              </div>
            )}
            {passkeyWarning && (
              <div className="banner banner-warn" role="status" data-testid="setup-passkey-warning">
                <span>{passkeyWarning}</span>
              </div>
            )}
            <div className="grid-2">
              <div className="field">
                <label className="field-label" htmlFor="wizard-provider">
                  Provider Preset
                </label>
                <select
                  id="wizard-provider"
                  className="select"
                  value={provider}
                  onChange={(e) => {
                    const next = PROVIDER_PRESETS.find((p) => p.id === e.target.value);
                    setProvider(e.target.value);
                    setProbeResult(null);
                    setDiscoveredModels([]);
                    setDiscoverySupported(null);
                    setShowCustomModelInput(false);
                    setFastModel(null);
                    if (next) {
                      setPrimaryModel({ id: next.defaultModel });
                      if (next.id === 'custom') setShowCustomModelInput(true);
                    }
                  }}
                >
                  {PROVIDER_PRESETS.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.label}
                    </option>
                  ))}
                </select>
              </div>
              {provider !== 'ollama' && (
                <div className="field">
                  <label className="field-label" htmlFor="wizard-api-key">
                    API Key (stored encrypted in vault://)
                  </label>
                  <input
                    id="wizard-api-key"
                    type="password"
                    className="input mono"
                    value={apiKey}
                    onChange={(e) => setApiKey(e.target.value)}
                    placeholder="sk-..."
                    autoComplete="off"
                  />
                </div>
              )}
            </div>
            {provider === 'custom' && (
              <div className="grid-2">
                <div className="field">
                  <label className="field-label" htmlFor="wizard-custom-protocol">
                    Protocol
                  </label>
                  <select
                    id="wizard-custom-protocol"
                    className="select"
                    value={customProtocol}
                    onChange={(e) => setCustomProtocol(e.target.value)}
                  >
                    {CUSTOM_PROTOCOLS.map((proto) => (
                      <option key={proto.id} value={proto.id}>
                        {proto.label}
                      </option>
                    ))}
                  </select>
                </div>
                <div className="field">
                  <label className="field-label" htmlFor="wizard-custom-base-url">
                    Base URL
                  </label>
                  <input
                    id="wizard-custom-base-url"
                    type="url"
                    className="input mono"
                    value={customBaseUrl}
                    onChange={(e) => setCustomBaseUrl(e.target.value)}
                    placeholder="https://api.example.com/v1"
                    autoComplete="off"
                  />
                </div>
              </div>
            )}

            <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
              <button
                type="button"
                className="btn"
                onClick={() => void handleConnectAndDiscover()}
                disabled={phase !== null}
                data-testid="wizard-connect-discover"
              >
                <RefreshIcon size={14} />
                <span>Connect &amp; Discover</span>
              </button>
              <span className="badge badge-global mono">
                Primary: {primaryModel.id}
                {fastModel ? ` · Fast: ${fastModel.id}` : ''}
              </span>
            </div>

            {probeResult && (
              <div className={`banner ${probeResult.ok ? 'banner-success' : 'banner-danger'}`}>
                <span>
                  {probeResult.ok ? 'Connection verified' : 'Probe failed'} · HTTP {probeResult.status || 0} ·{' '}
                  <span className="mono">{probeResult.latency_ms}ms</span>
                </span>
              </div>
            )}

            {discoveredModels.length > 0 && (
              <div
                className="card card-compact"
                style={{ background: 'var(--bg-subtle)' }}
                data-testid="wizard-discovered-models"
              >
                {discoveredModels.length > 4 && (
                  <input
                    type="search"
                    className="input input-sm mono"
                    placeholder="Filter discovered models..."
                    aria-label="Filter discovered models"
                    value={modelSearch}
                    onChange={(e) => setModelSearch(e.target.value)}
                  />
                )}
                <div style={{ display: 'flex', flexDirection: 'column', gap: 6, maxHeight: 240, overflowY: 'auto' }}>
                  {filteredDiscovered.map((m) => {
                    const isPrimary = primaryModel.id === m.id;
                    const isFast = fastModel?.id === m.id;
                    const ctxLabel = formatContextTokens(m.context_tokens);
                    const priceLabel = formatPricingPill(m.pricing);
                    return (
                      <div
                        key={m.id}
                        className="card card-compact"
                        style={{ background: 'var(--bg-surface)' }}
                        data-testid={`discovered-model-${m.id}`}
                      >
                        <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
                          <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
                            <strong className="mono" style={{ fontSize: 12.5 }}>
                              {m.id}
                            </strong>
                            <div className="row-actions" style={{ gap: 4, flexWrap: 'wrap' }}>
                              {ctxLabel && <span className="badge mono">{ctxLabel}</span>}
                              {m.capabilities?.vision && <span className="badge">Vision</span>}
                              {m.capabilities?.tools && <span className="badge">Tools</span>}
                              {m.capabilities?.reasoning && <span className="badge badge-global">Reasoning</span>}
                              {priceLabel && <span className="badge mono">{priceLabel}</span>}
                            </div>
                          </div>
                          <div className="row-actions" style={{ gap: 6 }}>
                            <button
                              type="button"
                              className={`btn btn-sm ${isPrimary ? 'btn-primary' : ''}`}
                              onClick={() => setPrimaryModel(m)}
                            >
                              Primary
                            </button>
                            <button
                              type="button"
                              className={`btn btn-sm ${isFast ? 'btn-primary' : ''}`}
                              onClick={() => setFastModel((prev) => (prev?.id === m.id ? null : m))}
                            >
                              Fast
                            </button>
                          </div>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>
            )}

            {showCustomModelInput || discoverySupported === false ? (
              <div className="field" data-testid="wizard-custom-model-fallback">
                <label className="field-label" htmlFor="wizard-model">
                  Custom Primary Model ID
                </label>
                <input
                  id="wizard-model"
                  className="input mono"
                  value={primaryModel.id}
                  onChange={(e) => setPrimaryModel({ ...primaryModel, id: e.target.value })}
                />
              </div>
            ) : (
              <div>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={() => setShowCustomModelInput(true)}
                >
                  + Custom Model ID…
                </button>
              </div>
            )}

            <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
              <button type="button" className="btn btn-primary" onClick={() => setStep(3)}>
                Continue to Persona
              </button>
            </div>
          </div>
        )}

        {step === 3 && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
            <div className="grid-2">
              <div className="field">
                <label className="field-label" htmlFor="wizard-persona-name">
                  Persona Name
                </label>
                <input
                  id="wizard-persona-name"
                  className="input"
                  value={personaName}
                  onChange={(e) => setPersonaName(e.target.value)}
                />
              </div>
              <div className="field">
                <label className="field-label" htmlFor="wizard-budget">
                  Default Budget Tokens
                </label>
                <input
                  id="wizard-budget"
                  type="number"
                  className="input mono"
                  value={budgetTokens}
                  onChange={(e) => setBudgetTokens(e.target.value)}
                />
              </div>
            </div>
            <div className="field">
              <label className="field-label" htmlFor="wizard-soul">
                Inline Persona Soul
              </label>
              <textarea
                id="wizard-soul"
                className="textarea"
                value={personaSoul}
                onChange={(e) => setPersonaSoul(e.target.value)}
              />
            </div>
            <div className="field">
              <label className="field-label" htmlFor="wizard-safety">
                Approval &amp; Safety Mode
              </label>
              <select
                id="wizard-safety"
                className="select"
                value={safetyPreset}
                onChange={(e) => setSafetyPreset(e.target.value as 'auto_safe' | 'strict')}
              >
                <option value="auto_safe">Auto Safe (Ask before risky actions)</option>
                <option value="strict">Strict (Confirm every external or write action)</option>
              </select>
            </div>
            <div className="field" data-testid="setup-capabilities-picker">
              <span className="field-label">What can Aura do on this Station?</span>
              <span className="field-hint">
                Choose which built-in capabilities to turn on right away. You can change these anytime in Settings → Security &amp; Reviewer.
              </span>
              <div className="segmented" role="group" aria-label="Capability presets">
                <button
                  type="button"
                  className="segmented-btn"
                  aria-pressed={activeCapabilityPreset === 'research'}
                  onClick={() => applyCapabilityPreset('research')}
                >
                  Chat &amp; Research (Recommended)
                </button>
                <button
                  type="button"
                  className="segmented-btn"
                  aria-pressed={activeCapabilityPreset === 'assistant'}
                  onClick={() => applyCapabilityPreset('assistant')}
                >
                  Coding &amp; Files
                </button>
                <button
                  type="button"
                  className="segmented-btn"
                  aria-pressed={activeCapabilityPreset === 'chat_only'}
                  onClick={() => applyCapabilityPreset('chat_only')}
                >
                  Chat Only
                </button>
              </div>
              <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6, marginTop: 6 }}>
                {[
                  { id: 'provider-search', label: 'Web Search (DuckDuckGo)' },
                  { id: 'public-web', label: 'Web Reading' },
                  { id: 'workspace-read', label: 'Read Project Files' },
                  { id: 'workspace-write', label: 'Edit Project Files' },
                  { id: 'exec-linux', label: 'Run Sandboxed Commands' },
                ].map((cap) => {
                  const active = enabledCapabilities.includes(cap.id);
                  return (
                    <button
                      key={cap.id}
                      type="button"
                      className={`btn btn-sm ${active ? 'btn-primary' : ''}`}
                      aria-pressed={active}
                      data-testid={`setup-cap-${cap.id}`}
                      onClick={() => toggleSetupCapability(cap.id)}
                    >
                      {cap.label}
                    </button>
                  );
                })}
              </div>
            </div>
            <div className="row-actions" style={{ justifyContent: 'space-between' }}>
              <button type="button" className="btn" onClick={() => setStep(2)}>
                Back
              </button>
              <button type="button" className="btn btn-primary" onClick={() => setStep(4)}>
                Continue to Channels
              </button>
            </div>
          </div>
        )}

        {step === 4 && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
            <div className="field">
              <label className="field-label" htmlFor="wizard-telegram">
                Optional Telegram Bot Token (skip to configure later)
              </label>
              <input
                id="wizard-telegram"
                type="password"
                className="input mono"
                value={telegramToken}
                onChange={(e) => setTelegramToken(e.target.value)}
                placeholder="Leave blank to skip"
                autoComplete="off"
              />
            </div>
            <div className="row-actions" style={{ justifyContent: 'space-between' }}>
              <button type="button" className="btn" onClick={() => setStep(3)}>
                Back
              </button>
              <button
                type="button"
                className="btn btn-primary"
                onClick={() => void handleFinishSetup()}
                disabled={phase !== null}
              >
                Finish Setup &amp; Open Aura
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
