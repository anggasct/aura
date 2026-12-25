import { useEffect, useRef, useState } from 'react';
import { AuraApiError, type AuraWorkspaceClient } from '../../api/client';
import { AuraBrandMark, CheckCircleIcon, FingerprintIcon, QrCodeIcon, ShieldLockIcon } from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';
import {
  PAIR_MATCH_MIN_API_LEVEL,
  computePairMatchNumber,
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
const DEFAULT_PAIR_APPROVAL_WAIT_MS = 180_000;
const MAX_PAIR_APPROVAL_WAIT_MS = 600_000;
const PAIR_POLL_INTERVAL_MS = 1_000;

function resolveApprovalDeadline(expiresAt: string | undefined, nowMs: number): number {
  const fallbackDeadline = nowMs + DEFAULT_PAIR_APPROVAL_WAIT_MS;
  if (!expiresAt) {
    return fallbackDeadline;
  }
  const parsedMs = Date.parse(expiresAt);
  if (!Number.isFinite(parsedMs) || parsedMs <= nowMs) {
    return fallbackDeadline;
  }
  return Math.min(nowMs + MAX_PAIR_APPROVAL_WAIT_MS, parsedMs);
}

function formatRemainingTime(remainingMs: number): string {
  const totalSeconds = Math.max(0, Math.ceil(remainingMs / 1000));
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  return `${minutes}:${String(seconds).padStart(2, '0')}`;
}

function buildApprovalWaitPhase(remainingMs: number): string {
  return `Waiting for owner approval on your phone or terminal (${formatRemainingTime(remainingMs)} remaining)...`;
}

export function PairScreen({ client, onAuthenticated, onNavigate }: PairScreenProps) {
  const [setupCode, setSetupCode] = useState('');
  const [expectedFingerprint, setExpectedFingerprint] = useState('');
  const [deviceName, setDeviceName] = useState('Operator Browser');
  const [verifiedFingerprint, setVerifiedFingerprint] = useState<string | null>(null);
  const [matchNumber, setMatchNumber] = useState<string | null>(null);
  const [pairedWaitingPasskey, setPairedWaitingPasskey] = useState(false);
  const [waitingApproval, setWaitingApproval] = useState(false);
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const cancelledRef = useRef(false);
  const activeAttemptRef = useRef(0);
  const sleepTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const sleepResolveRef = useRef<(() => void) | null>(null);
  const pendingRequestRef = useRef<{ requestId: string; pollToken: string } | null>(null);

  const clearPendingSleep = () => {
    if (sleepTimerRef.current !== null) {
      clearTimeout(sleepTimerRef.current);
      sleepTimerRef.current = null;
    }
    if (sleepResolveRef.current !== null) {
      const resolve = sleepResolveRef.current;
      sleepResolveRef.current = null;
      resolve();
    }
  };

  const cancelPendingPairing = (options?: { keepalive?: boolean }) => {
    const pending = pendingRequestRef.current;
    if (!pending) {
      return;
    }
    pendingRequestRef.current = null;
    void client.cancelPairing(pending.requestId, pending.pollToken, options).catch(() => undefined);
  };

  const waitForTick = (ms: number): Promise<void> =>
    new Promise((resolve) => {
      clearPendingSleep();
      sleepResolveRef.current = resolve;
      sleepTimerRef.current = setTimeout(() => {
        sleepTimerRef.current = null;
        sleepResolveRef.current = null;
        resolve();
      }, ms);
    });

  useEffect(() => {
    const handlePageHide = () => {
      cancelledRef.current = true;
      activeAttemptRef.current += 1;
      clearPendingSleep();
      cancelPendingPairing({ keepalive: true });
    };
    window.addEventListener('pagehide', handlePageHide);
    return () => {
      window.removeEventListener('pagehide', handlePageHide);
      cancelledRef.current = true;
      activeAttemptRef.current += 1;
      clearPendingSleep();
      cancelPendingPairing({ keepalive: true });
    };
  }, [client]);

  const handleCancelPairing = () => {
    cancelledRef.current = true;
    activeAttemptRef.current += 1;
    clearPendingSleep();
    cancelPendingPairing({ keepalive: true });
    setWaitingApproval(false);
    setMatchNumber(null);
    setPhase(null);
    setError(null);
  };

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
    const attemptId = activeAttemptRef.current + 1;
    activeAttemptRef.current = attemptId;
    cancelledRef.current = false;
    const isCancelled = () => cancelledRef.current || activeAttemptRef.current !== attemptId;

    setError(null);
    setWaitingApproval(false);
    setMatchNumber(null);
    setPhase('Verifying server Ed25519 identity proof');
    try {
      const nonce = generateRandomHex(16);
      const proof = await client.getIdentity(nonce);
      if (isCancelled()) {
        return;
      }
      const valid = await verifyServerIdentityProof({
        fingerprint: proof.fingerprint,
        publicKeyEd25519: proof.public_key_ed25519,
        nonce,
        publicBaseUrl: proof.public_base_url,
        signature: proof.signature,
        expectedFingerprint: expectedFingerprint.trim() || undefined,
      });
      if (isCancelled()) {
        return;
      }
      if (!valid) {
        throw new Error('Server identity verification failed or fingerprint mismatch');
      }
      setVerifiedFingerprint(proof.fingerprint);

      setPhase('Generating non-extractable WebCrypto ECDSA P-256 device key');
      const key = await generateAndStoreDeviceKey();
      if (isCancelled()) {
        return;
      }

      setPhase('Redeeming pairing code...');
      const redeemPayload: Parameters<AuraWorkspaceClient['redeemPairing']>[0] = {
        setup_code: setupCode.trim(),
        device_name: deviceName.trim() || 'Operator Browser',
        platform: 'web',
        public_key_alg: key.alg,
        public_key_b64: key.publicKeyB64,
        requested_capabilities: DEFAULT_WEB_CAPABILITIES,
      };
      if ((proof.api_level ?? 0) >= PAIR_MATCH_MIN_API_LEVEL) {
        redeemPayload.match = 1;
      }
      const redeemed = await client.redeemPairing(redeemPayload);
      if (isCancelled()) {
        void client.cancelPairing(redeemed.request_id, redeemed.poll_token, { keepalive: true }).catch(() => undefined);
        return;
      }

      const computedMatchNumber = await computePairMatchNumber({
        requestId: redeemed.request_id,
        keyAlg: key.alg,
        publicKeyB64: key.publicKeyB64,
        serverFingerprint: proof.fingerprint,
      });
      if (isCancelled()) {
        void client.cancelPairing(redeemed.request_id, redeemed.poll_token, { keepalive: true }).catch(() => undefined);
        return;
      }
      setMatchNumber(computedMatchNumber);

      pendingRequestRef.current = {
        requestId: redeemed.request_id,
        pollToken: redeemed.poll_token,
      };
      const startMs = Date.now();
      const deadlineMs = resolveApprovalDeadline(redeemed.expires_at, startMs);
      setWaitingApproval(true);
      setPhase(buildApprovalWaitPhase(deadlineMs - startMs));

      let credential = '';
      while (!isCancelled()) {
        const remainingMs = deadlineMs - Date.now();
        setPhase(buildApprovalWaitPhase(remainingMs));

        let status: Awaited<ReturnType<AuraWorkspaceClient['pollPairingStatus']>> | null = null;
        try {
          status = await client.pollPairingStatus(redeemed.request_id, redeemed.poll_token);
        } catch (pollErr) {
          if (isCancelled()) {
            return;
          }
          if (pollErr instanceof AuraApiError && pollErr.status === 429) {
            status = null;
          } else {
            cancelPendingPairing({ keepalive: true });
            throw pollErr;
          }
        }
        if (isCancelled()) {
          return;
        }
        if (status) {
          if (status.state === 'approved' && status.credential) {
            pendingRequestRef.current = null;
            credential = status.credential;
            break;
          }
          if (status.state === 'rejected' || status.state === 'expired') {
            pendingRequestRef.current = null;
            throw new Error(`Pairing request was ${status.state}`);
          }
        }

        const remainingAfterPollMs = deadlineMs - Date.now();
        if (remainingAfterPollMs <= 0) {
          break;
        }
        await waitForTick(Math.min(PAIR_POLL_INTERVAL_MS, remainingAfterPollMs));
      }

      if (isCancelled()) {
        return;
      }
      setWaitingApproval(false);
      setMatchNumber(null);
      if (!credential) {
        cancelPendingPairing({ keepalive: true });
        throw new Error('Pairing approval timed out');
      }

      setPhase('Exchanging one-time credential for HttpOnly session cookie');
      await client.exchangeWebSession(credential);
      credential = '';
      if (isCancelled()) {
        return;
      }

      setPhase(null);
      setPairedWaitingPasskey(true);
    } catch (err) {
      if (isCancelled()) {
        return;
      }
      setWaitingApproval(false);
      setMatchNumber(null);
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
            <div className="brand-sub" style={{ whiteSpace: 'normal' }}>
              Generate a pairing code in Mobile Settings → Devices &amp; Nodes (Companion) or run aura devices pair
            </div>
          </div>
        </div>

        {waitingApproval && matchNumber && (
          <div
            className="banner"
            style={{
              display: 'flex',
              flexDirection: 'column',
              alignItems: 'center',
              gap: 6,
              padding: '16px 14px',
              textAlign: 'center',
            }}
            data-testid="pair-match-banner"
          >
            <span className="field-hint">Compare this number on your other device</span>
            <strong
              className="mono"
              style={{ fontSize: 36, lineHeight: 1.1, letterSpacing: '0.08em' }}
              data-testid="pair-match-number"
            >
              {matchNumber}
            </strong>
            <span className="field-hint">The other device must show the same number.</span>
          </div>
        )}

        {phase && (
          <div className="row-actions" style={{ justifyContent: 'space-between', alignItems: 'center' }}>
            <div style={{ flex: 1 }}>
              <PhaseProgress label={phase} />
            </div>
            {waitingApproval && (
              <button type="button" className="btn btn-ghost" onClick={handleCancelPairing}>
                Cancel
              </button>
            )}
          </div>
        )}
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
