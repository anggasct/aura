import { useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type { WebAuthnRequestOptions } from '../../api/types';
import { AuraBrandMark, FingerprintIcon, QrCodeIcon, ShieldLockIcon } from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';
import { getWebAuthnAssertion, isWebAuthnSupported } from '../../platform/webauthn';

interface LoginScreenProps {
  client: AuraWorkspaceClient;
  onAuthenticated: () => Promise<void>;
  onNavigate: (path: string) => void;
}

export function LoginScreen({ client, onAuthenticated, onNavigate }: LoginScreenProps) {
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const handlePasskeyLogin = async () => {
    setError(null);
    if (!isWebAuthnSupported()) {
      setError('WebAuthn Passkeys are unavailable in this browser context. Use browser pairing instead.');
      return;
    }
    setPhase('Requesting Passkey challenge — verify user presence');
    try {
      const begin = await client.beginPasskeyLogin();
      const opts: WebAuthnRequestOptions = {
        challenge: begin.challenge || '',
        rpId: begin.rpId || window.location.hostname,
        userVerification: begin.userVerification || 'required',
        timeout: begin.timeout || 120000,
        allowCredentials: begin.allowCredentials,
      };
      const assertion = await getWebAuthnAssertion(opts);
      setPhase('Verifying Passkey assertion and establishing HttpOnly session');
      await client.finishPasskeyLogin(assertion, begin.challenge);
      await onAuthenticated();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Passkey sign-in failed');
    } finally {
      setPhase(null);
    }
  };

  return (
    <div className="wizard-shell">
      <div className="card wizard-card" style={{ maxWidth: 460 }}>
        <div className="trusted-chrome-tag">
          <ShieldLockIcon size={14} />
          <span>Passwordless Operator Session · HttpOnly Cookie</span>
        </div>

        <div className="brand-mark">
          <div className="brand-glyph">
            <AuraBrandMark size={32} />
          </div>
          <div>
            <div className="brand-title">Aura Workspace</div>
            <div className="brand-sub">Sign in with your hardware Passkey</div>
          </div>
        </div>

        <p className="card-subtitle">
          Sessions are stored exclusively in <code className="mono">HttpOnly; SameSite=Strict</code> cookies with zero
          credentials in browser storage.
        </p>

        {phase && <PhaseProgress label={phase} />}
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        <button
          type="button"
          className="btn btn-primary"
          style={{ minHeight: 44, width: '100%' }}
          onClick={() => void handlePasskeyLogin()}
          disabled={phase !== null}
        >
          <FingerprintIcon size={18} />
          <span>Sign In with Passkey</span>
        </button>

        <div className="row-actions" style={{ justifyContent: 'space-between', paddingTop: 4 }}>
          <button type="button" className="btn btn-sm" onClick={() => onNavigate('/pair')}>
            <QrCodeIcon size={15} />
            <span>Pair This Browser</span>
          </button>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => onNavigate('/setup')}>
            First-Run Setup
          </button>
        </div>
      </div>
    </div>
  );
}
