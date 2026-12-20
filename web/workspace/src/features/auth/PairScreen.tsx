import { useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import { AuraBrandMark, CheckCircleIcon, FingerprintIcon, QrCodeIcon, ShieldLockIcon } from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';
import {
  generateAndStoreDeviceKey,
  generateRandomHex,
  verifyServerIdentityProof,
} from '../../platform/crypto';
import { createWebAuthnCredential, isWebAuthnSupported } from '../../platform/webauthn';

interface PairScreenProps {
  client: AuraWorkspaceClient;
  onAuthenticated: () => Promise<void>;
  onNavigate: (path: string) => void;
}

const DEFAULT_WEB_CAPABILITIES = ['chat', 'approvals', 'canvas', 'voice', 'config_admin'];

export function PairScreen({ client, onAuthenticated, onNavigate }: PairScreenProps) {
  const [setupCode, setSetupCode] = useState('');
  const [expectedFingerprint, setExpectedFingerprint] = useState('');
  const [deviceName, setDeviceName] = useState('Operator Browser');
  const [verifiedFingerprint, setVerifiedFingerprint] = useState<string | null>(null);
  const [pairedWaitingPasskey, setPairedWaitingPasskey] = useState(false);
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const handleParseQRPayload = (raw: string) => {
    setSetupCode(raw);
    const trimmed = raw.trim();
    if (trimmed.toLowerCase().startsWith('aura://pair')) {
      try {
        const parsed = new URL(trimmed);
        if (parsed.protocol === 'aura:' && parsed.hostname.toLowerCase() === 'pair') {
          const code = (parsed.searchParams.get('code') || parsed.searchParams.get('setup_code') || '').trim();
          const fp = (parsed.searchParams.get('fp') || parsed.searchParams.get('fingerprint') || '').trim();
          if (code) {
            setSetupCode(code);
          }
          if (fp) {
            setExpectedFingerprint(fp);
          }
          return;
        }
      } catch {
        return;
      }
    }
    if (trimmed.startsWith('{')) {
      try {
        const parsed = JSON.parse(trimmed) as {
          setup_code?: string;
          code?: string;
          fingerprint?: string;
          fp?: string;
        };
        if (parsed.setup_code || parsed.code) {
          setSetupCode(parsed.setup_code || parsed.code || '');
        }
        if (parsed.fingerprint || parsed.fp) {
          setExpectedFingerprint(parsed.fingerprint || parsed.fp || '');
        }
      } catch {
        return;
      }
    }
  };

  const handlePair = async () => {
    setError(null);
    setPhase('Verifying server Ed25519 identity proof');
    try {
      const nonce = generateRandomHex(16);
      const proof = await client.getIdentity(nonce);
      const valid = await verifyServerIdentityProof({
        fingerprint: proof.fingerprint,
        publicKeyEd25519: proof.public_key_ed25519,
        nonce,
        publicBaseUrl: proof.public_base_url,
        signature: proof.signature,
        expectedFingerprint: expectedFingerprint.trim() || undefined,
      });
      if (!valid) {
        throw new Error('Server identity verification failed or fingerprint mismatch');
      }
      setVerifiedFingerprint(proof.fingerprint);

      setPhase('Generating non-extractable WebCrypto ECDSA P-256 device key');
      const key = await generateAndStoreDeviceKey();

      setPhase('Redeeming pairing code — waiting for owner approval');
      const redeemed = await client.redeemPairing({
        setup_code: setupCode.trim(),
        device_name: deviceName.trim() || 'Operator Browser',
        platform: 'web',
        public_key_alg: key.alg,
        public_key_b64: key.publicKeyB64,
        requested_capabilities: DEFAULT_WEB_CAPABILITIES,
      });

      let credential = '';
      for (let attempt = 0; attempt < 30; attempt++) {
        const status = await client.pollPairingStatus(redeemed.request_id, redeemed.poll_token);
        if (status.state === 'approved' && status.credential) {
          credential = status.credential;
          break;
        }
        if (status.state === 'rejected' || status.state === 'expired') {
          throw new Error(`Pairing request was ${status.state}`);
        }
        await new Promise((r) => setTimeout(r, 400));
      }
      if (!credential) {
        throw new Error('Pairing approval timed out');
      }

      setPhase('Exchanging one-time credential for HttpOnly session cookie');
      await client.exchangeWebSession(credential);
      credential = '';

      setPhase(null);
      setPairedWaitingPasskey(true);
    } catch (err) {
      setPhase(null);
      setError(err instanceof Error ? err.message : 'Browser pairing failed');
    }
  };

  const handleEnrollPasskey = async () => {
    setError(null);
    setPhase('Enrolling hardware Passkey for instant future login');
    try {
      const creation = await client.beginWebAuthnRegistration();
      const attestation = await createWebAuthnCredential(creation);
      await client.finishWebAuthnRegistration(attestation);
      await onAuthenticated();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Passkey enrollment failed');
    } finally {
      setPhase(null);
    }
  };

  return (
    <div className="wizard-shell">
      <div className="card wizard-card" style={{ maxWidth: 520 }}>
        <div className="trusted-chrome-tag">
          <ShieldLockIcon size={14} />
          <span>Browser Device Pairing · Non-Extractable WebCrypto P-256</span>
        </div>

        <div className="brand-mark">
          <div className="brand-glyph">
            <AuraBrandMark size={32} />
          </div>
          <div>
            <div className="brand-title">Pair This Browser</div>
            <div className="brand-sub">Run aura app pair or use your Mobile App to generate a code</div>
          </div>
        </div>

        {phase && <PhaseProgress label={phase} />}
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        {verifiedFingerprint && (
          <div className="banner banner-success">
            <span className="row-actions">
              <CheckCircleIcon size={16} />
              <span className="mono" style={{ fontSize: 12 }}>
                Verified Server: {verifiedFingerprint.slice(0, 28)}...
              </span>
            </span>
          </div>
        )}

        {pairedWaitingPasskey ? (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
            <div className="banner banner-success">
              <span>Browser paired cleanly with HttpOnly cookie session.</span>
            </div>
            <p className="card-subtitle">
              Enroll a WebAuthn Passkey now for 1-tap logins and hardware step-up approval unlocks.
            </p>
            <div className="row-actions" style={{ justifyContent: 'space-between' }}>
              <button type="button" className="btn" onClick={() => void onAuthenticated()}>
                Skip for Now &amp; Open Workspace
              </button>
              {isWebAuthnSupported() && (
                <button
                  type="button"
                  className="btn btn-primary"
                  onClick={() => void handleEnrollPasskey()}
                  disabled={phase !== null}
                >
                  <FingerprintIcon size={16} />
                  <span>Enroll Passkey</span>
                </button>
              )}
            </div>
          </div>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
            <div className="field">
              <label className="field-label" htmlFor="pair-setup-code">
                Pairing Setup Code, aura://pair URI, or QR JSON Payload
              </label>
              <input
                id="pair-setup-code"
                className="input mono"
                value={setupCode}
                onChange={(e) => handleParseQRPayload(e.target.value)}
                placeholder="Paste setup code, aura://pair?..., or QR JSON"
                autoComplete="off"
              />
            </div>

            <div className="grid-2">
              <div className="field">
                <label className="field-label" htmlFor="pair-device-name">
                  Browser Label
                </label>
                <input
                  id="pair-device-name"
                  className="input"
                  value={deviceName}
                  onChange={(e) => setDeviceName(e.target.value)}
                />
              </div>
              <div className="field">
                <label className="field-label" htmlFor="pair-fingerprint">
                  Expected Fingerprint (Optional)
                </label>
                <input
                  id="pair-fingerprint"
                  className="input mono"
                  value={expectedFingerprint}
                  onChange={(e) => setExpectedFingerprint(e.target.value)}
                  placeholder="sha256:..."
                />
              </div>
            </div>

            <div className="row-actions" style={{ justifyContent: 'space-between' }}>
              <button type="button" className="btn btn-ghost" onClick={() => onNavigate('/login')}>
                Back to Passkey Login
              </button>
              <button
                type="button"
                className="btn btn-primary"
                onClick={() => void handlePair()}
                disabled={!setupCode.trim() || phase !== null}
              >
                <QrCodeIcon size={16} />
                <span>Verify Identity &amp; Pair</span>
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
