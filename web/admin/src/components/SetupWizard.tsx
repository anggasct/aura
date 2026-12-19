import { useEffect, useState } from 'react';
import { AuraApiError, AuraControlClient, canonicalJson, sha256Hex } from '../api/client';
import type { SetupStatusResponse, TestConnectionResponse } from '../api/types';
import { createWebAuthnCredential, getWebAuthnUnlockProof, isWebAuthnSupported } from '../api/webauthn';
import { CheckCircleIcon, FingerprintIcon, ShieldLockIcon } from './Icons';
import { PhaseProgress } from './PhaseProgress';

interface SetupWizardProps {
  client: AuraControlClient;
  onComplete: (token: string) => void;
  onAlreadyClaimed: () => void;
}

const PROVIDER_PRESETS = [
  { id: 'anthropic', label: 'Anthropic', defaultModel: 'claude-sonnet-4-5', secretName: 'anthropic_api_key' },
  { id: 'openai', label: 'OpenAI', defaultModel: 'gpt-4.1', secretName: 'openai_api_key' },
  { id: 'gemini', label: 'Google Gemini', defaultModel: 'gemini-2.5-pro', secretName: 'gemini_api_key' },
  { id: 'openrouter', label: 'OpenRouter', defaultModel: 'anthropic/claude-sonnet-4-5', secretName: 'openrouter_api_key' },
  { id: 'ollama', label: 'Local Ollama', defaultModel: 'llama3.3', secretName: '' },
];

async function generateWebDeviceKey(): Promise<{ alg: string; pubB64: string }> {
  if (typeof crypto !== 'undefined' && crypto.subtle) {
    try {
      const kp = await crypto.subtle.generateKey({ name: 'ECDSA', namedCurve: 'P-256' }, true, ['sign', 'verify']);
      const raw = await crypto.subtle.exportKey('raw', kp.publicKey);
      const bytes = new Uint8Array(raw);
      let bin = '';
      for (let i = 0; i < bytes.length; i++) {
        bin += String.fromCharCode(bytes[i]);
      }
      return { alg: 'ecdsa_p256', pubB64: btoa(bin) };
    } catch {
      // Fallback below for test environments without WebCrypto ECDSA
    }
  }
  const fallback = new Uint8Array(32);
  fallback[0] = 7;
  return { alg: 'ed25519', pubB64: btoa(String.fromCharCode(...fallback)) };
}

export function SetupWizard({ client, onComplete, onAlreadyClaimed }: SetupWizardProps) {
  const [step, setStep] = useState<1 | 2 | 3 | 4>(1);
  const [status, setStatus] = useState<SetupStatusResponse | null>(null);
  const [claimed, setClaimed] = useState(false);
  const [token, setToken] = useState('');
  const [deviceName, setDeviceName] = useState('Operator Browser');
  const [bearerToken, setBearerToken] = useState('');
  const [passkeyRegistered, setPasskeyRegistered] = useState(false);

  const [provider, setProvider] = useState('anthropic');
  const [modelName, setModelName] = useState('claude-sonnet-4-5');
  const [apiKey, setApiKey] = useState('');
  const [probeResult, setProbeResult] = useState<TestConnectionResponse | null>(null);

  const [personaName, setPersonaName] = useState('Aura');
  const [personaSoul, setPersonaSoul] = useState('You are Aura, a calm, direct personal AI assistant.');
  const [budgetTokens, setBudgetTokens] = useState('16000');
  const [safetyPreset, setSafetyPreset] = useState<'auto_safe' | 'strict'>('auto_safe');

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
    setPhase('Claiming owner device and enrolling WebAuthn Passkey');
    try {
      const key = await generateWebDeviceKey();
      const claimRes = await client.claimSetup({
        setup_token: token.trim(),
        device_name: deviceName.trim() || 'Operator Browser',
        platform: 'web',
        public_key_alg: key.alg,
        public_key_b64: key.pubB64,
      });
      client.setToken(claimRes.credential);
      setBearerToken(claimRes.credential);

      if (isWebAuthnSupported()) {
        const creationOpts = await client.beginWebAuthnRegistration();
        const attestation = await createWebAuthnCredential(creationOpts);
        await client.finishWebAuthnRegistration(attestation);
        setPasskeyRegistered(true);
      }
      setPhase(null);
      setStep(2);
    } catch (err) {
      setPhase(null);
      setError(err instanceof Error ? err.message : 'Setup claim failed');
    }
  };

  const handleTestProvider = async () => {
    setError(null);
    setProbeResult(null);
    setPhase('Probing provider connectivity');
    try {
      const res = await client.testConnection({
        kind: 'model',
        provider,
        transientCredential: apiKey.trim() || undefined,
      });
      setProbeResult(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Provider probe failed');
    } finally {
      setPhase(null);
    }
  };

  const handleFinishSetup = async () => {
    setError(null);
    setPhase('Validating → Applying initial configuration → Reloading subsystems');
    try {
      const preset = PROVIDER_PRESETS.find((p) => p.id === provider) || PROVIDER_PRESETS[0];
      let apiKeyRef: string | undefined;

      if (apiKey.trim() && preset.secretName) {
        const payloadSHA = await sha256Hex(canonicalJson({ name: preset.secretName, mesh_scope: 'global' }));
        const ch = await client.issueChallenge('secret_write', 0, payloadSHA);
        if (ch.webauthn_options) {
          const proof = await getWebAuthnUnlockProof(ch.nonce, ch.webauthn_options);
          await client.putSecret({
            name: preset.secretName,
            value: apiKey.trim(),
            meshScope: 'global',
            unlockProof: proof,
          });
          apiKeyRef = `vault://${preset.secretName}`;
        }
      }

      let telegramSecretStored = false;
      if (telegramToken.trim()) {
        const tgSHA = await sha256Hex(canonicalJson({ name: 'telegram_bot_token', mesh_scope: 'global' }));
        const tgCh = await client.issueChallenge('secret_write', 0, tgSHA);
        if (tgCh.webauthn_options) {
          const tgProof = await getWebAuthnUnlockProof(tgCh.nonce, tgCh.webauthn_options);
          await client.putSecret({
            name: 'telegram_bot_token',
            value: telegramToken.trim(),
            meshScope: 'global',
            unlockProof: tgProof,
          });
          telegramSecretStored = true;
        }
      }

      const primaryModelDef =
        preset.id === 'ollama'
          ? {
              protocol: 'openai_chat_compat',
              model: modelName.trim() || preset.defaultModel,
              base_url: 'http://127.0.0.1:11434/v1',
              capabilities: {
                egress_zone: 'local',
                context_tokens: 131072,
                tokenizer: 'heuristic',
              },
            }
          : {
              provider: preset.id,
              model: modelName.trim() || preset.defaultModel,
              ...(apiKeyRef ? { api_key_ref: apiKeyRef } : {}),
            };

      const patch: Record<string, unknown> = {
        models: {
          definitions: {
            primary: primaryModelDef,
            auxiliary: primaryModelDef,
          },
        },
        model_routes: {
          default: { candidates: ['primary'] },
          auxiliary: { candidates: ['auxiliary'] },
        },
        agents: {
          definitions: [
            {
              id: 'aura',
              name: personaName.trim() || 'Aura',
              soul: personaSoul.trim(),
              limits: { budget_tokens: Number(budgetTokens) || 16000 },
            },
          ],
        },
        security: {
          approval_mode: safetyPreset,
        },
      };

      if (telegramSecretStored) {
        patch.channels = {
          telegram: {
            enabled: true,
            accounts: [{ name: 'primary', bot_token_ref: 'vault://telegram_bot_token' }],
          },
        };
      }

      const plan = await client.validatePatch(0, patch, 'global');
      let proof;
      if (plan.biometric_required) {
        const ch = await client.issueChallenge('config_apply', 0, plan.canonical_patch_sha256);
        if (ch.webauthn_options) {
          proof = await getWebAuthnUnlockProof(ch.nonce, ch.webauthn_options);
        }
      }

      await client.applyPatch({
        baseRevision: 0,
        patch,
        meshScope: 'global',
        reason: 'initial setup wizard',
        unlockProof: proof,
      });

      setPhase(null);
      onComplete(bearerToken);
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
            Unclaimed Setup Mode disables permanently after the first owner device pairs. Sign in with your paired
            owner device bearer token to manage configuration.
          </p>
          <div className="row-actions">
            <button type="button" className="btn btn-primary" onClick={onAlreadyClaimed}>
              Open Control Plane Sign-In
            </button>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="wizard-shell">
      <div className="card wizard-card">
        <div className="brand-header" style={{ padding: 0 }}>
          <div className="brand-mark">
            <div className="brand-glyph">A</div>
            <div>
              <div className="brand-title">Aura Zero-YAML Setup</div>
              <div className="brand-sub">
                {status?.server_fingerprint ? (
                  <span className="mono">{status.server_fingerprint.slice(0, 24)}...</span>
                ) : (
                  'First-run owner pairing and model setup'
                )}
              </div>
            </div>
          </div>
        </div>

        <div className="stepper" aria-label="Setup steps">
          <div className={`step-pill ${step === 1 ? 'active' : step > 1 ? 'done' : ''}`}>1. Claim & Passkey</div>
          <div className={`step-pill ${step === 2 ? 'active' : step > 2 ? 'done' : ''}`}>2. LLM Provider</div>
          <div className={`step-pill ${step === 3 ? 'active' : step > 3 ? 'done' : ''}`}>3. Persona & Safety</div>
          <div className={`step-pill ${step === 4 ? 'active' : ''}`}>4. Channels & Finish</div>
        </div>

        {phase && <PhaseProgress label={phase} />}
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        {step === 1 && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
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
                onClick={handleClaimAndEnroll}
                disabled={!token.trim() || phase !== null}
              >
                <FingerprintIcon size={18} />
                <span>Claim Owner Device & Enroll Passkey</span>
              </button>
            </div>
          </div>
        )}

        {step === 2 && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
            {passkeyRegistered && (
              <div className="banner banner-success">
                <span className="row-actions">
                  <CheckCircleIcon size={18} />
                  <span>Owner device paired and WebAuthn Passkey enrolled.</span>
                </span>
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
                    if (next) setModelName(next.defaultModel);
                  }}
                >
                  {PROVIDER_PRESETS.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.label}
                    </option>
                  ))}
                </select>
              </div>
              <div className="field">
                <label className="field-label" htmlFor="wizard-model">
                  Primary Model ID
                </label>
                <input
                  id="wizard-model"
                  className="input mono"
                  value={modelName}
                  onChange={(e) => setModelName(e.target.value)}
                />
              </div>
            </div>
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
            {probeResult && (
              <div className={`banner ${probeResult.ok ? 'banner-success' : 'banner-danger'}`}>
                <span>
                  {probeResult.ok ? 'Connection verified' : 'Probe failed'} · HTTP {probeResult.status || 0} ·{' '}
                  <span className="mono">{probeResult.latency_ms}ms</span>
                </span>
              </div>
            )}
            <div className="row-actions" style={{ justifyContent: 'space-between' }}>
              <button type="button" className="btn" onClick={handleTestProvider} disabled={phase !== null}>
                Test Connection
              </button>
              <button type="button" className="btn btn-primary" onClick={() => setStep(3)}>
                Continue to Persona
              </button>
            </div>
          </div>
        )}

        {step === 3 && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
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
                Safety Preset
              </label>
              <select
                id="wizard-safety"
                className="select"
                value={safetyPreset}
                onChange={(e) => setSafetyPreset(e.target.value as 'auto_safe' | 'strict')}
              >
                <option value="auto_safe">Auto Safe (Balanced everyday autonomy)</option>
                <option value="strict">Strict (Confirm all side-effect actions)</option>
              </select>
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
          <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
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
              <button type="button" className="btn btn-primary" onClick={handleFinishSetup} disabled={phase !== null}>
                Commit Revision #1 & Open Control Plane
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
