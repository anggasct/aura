import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import { AuraApiError, type AuraWorkspaceClient } from '../../api/client';
import type { WebAuthnRequestOptions, WebQrLoginStartResponse, WebSessionResponse } from '../../api/types';
import {
  AuraBrandMark,
  CheckCircleIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  CopyIcon,
  FingerprintIcon,
  QrCodeIcon,
  RefreshIcon,
  ShieldLockIcon,
  TerminalIcon,
} from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';
import { encodeQrMatrix } from '../../platform/qrcode';
import {
  createWebAuthnCredential,
  getWebAuthnAssertion,
  isConditionalMediationAvailable,
  isWebAuthnSupported,
} from '../../platform/webauthn';

interface LoginScreenProps {
  client: AuraWorkspaceClient;
  onAuthenticated: () => Promise<void>;
  onNavigate: (path: string) => void;
}

type QrUiState = 'loading' | 'pending' | 'expired' | 'rejected' | 'cancelled' | 'error';

const QR_QUIET_ZONE = 4;
const DEFAULT_QR_TTL_MS = 180_000;
const QR_POLL_INTERVAL_MS = 1_500;

function hasRecoveryQueryMode(): boolean {
  if (typeof window === 'undefined') {
    return false;
  }
  return new URLSearchParams(window.location.search).get('mode') === 'recovery';
}

function resolveQrDeadline(expiresAt: string | undefined, nowMs: number): number {
  const fallback = nowMs + DEFAULT_QR_TTL_MS;
  if (!expiresAt) {
    return fallback;
  }
  const parsed = Date.parse(expiresAt);
  if (!Number.isFinite(parsed) || parsed <= nowMs) {
    return fallback;
  }
  return parsed;
}

function formatCountdown(remainingMs: number): string {
  const totalSeconds = Math.max(0, Math.ceil(remainingMs / 1000));
  const minutes = Math.floor(totalSeconds / 60);
  const seconds = totalSeconds % 60;
  return `${minutes}:${String(seconds).padStart(2, '0')}`;
}

function formatRecoveryError(err: unknown): string {
  if (err instanceof AuraApiError) {
    if (err.status === 429 || err.code === 'cli_login_locked' || err.code === 'rate_limited') {
      return 'Too many failed recovery attempts. Wait 10 minutes before trying another code.';
    }
    if (err.code === 'cli_login_expired') {
      return 'This recovery code has expired. Run aura web login on your Primary Station for a new code.';
    }
    if (err.code === 'cli_login_invalid') {
      return 'Invalid recovery code. Check the code printed by aura web login and try again.';
    }
    return err.message;
  }
  return err instanceof Error ? err.message : 'Recovery code sign-in failed';
}

export function LoginScreen({ client, onAuthenticated, onNavigate }: LoginScreenProps) {
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const [qrState, setQrState] = useState<QrUiState>('loading');
  const [qrSession, setQrSession] = useState<WebQrLoginStartResponse | null>(null);
  const [qrDeadlineMs, setQrDeadlineMs] = useState<number>(0);
  const [nowMs, setNowMs] = useState<number>(() => Date.now());
  const [qrError, setQrError] = useState<string | null>(null);
  const [qrUriCopied, setQrUriCopied] = useState(false);
  const [showQrUriFallback, setShowQrUriFallback] = useState(false);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const [recoveryOpen, setRecoveryOpen] = useState<boolean>(hasRecoveryQueryMode);
  const [recoveryCode, setRecoveryCode] = useState('');
  const [recoveryBusy, setRecoveryBusy] = useState(false);
  const [recoveryError, setRecoveryError] = useState<string | null>(null);

  const [pendingPasskeySession, setPendingPasskeySession] = useState<WebSessionResponse | null>(null);
  const [enrollingPasskey, setEnrollingPasskey] = useState(false);

  const onAuthenticatedRef = useRef(onAuthenticated);
  onAuthenticatedRef.current = onAuthenticated;
  const unmountedRef = useRef(false);
  const qrAttemptRef = useRef(0);
  const pendingQrRef = useRef<{ loginId: string; pollToken: string } | null>(null);
  const pollTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const pollResolveRef = useRef<(() => void) | null>(null);
  const conditionalAbortRef = useRef<AbortController | null>(null);

  const clearCopyTimer = useCallback(() => {
    if (copyTimerRef.current !== null) {
      clearTimeout(copyTimerRef.current);
      copyTimerRef.current = null;
    }
  }, []);

  const clearPollSleep = useCallback(() => {
    if (pollTimerRef.current !== null) {
      clearTimeout(pollTimerRef.current);
      pollTimerRef.current = null;
    }
    if (pollResolveRef.current !== null) {
      const resolve = pollResolveRef.current;
      pollResolveRef.current = null;
      resolve();
    }
  }, []);

  const cancelPendingQr = useCallback(
    (options?: { keepalive?: boolean }) => {
      const pending = pendingQrRef.current;
      if (!pending) {
        return;
      }
      pendingQrRef.current = null;
      void client.cancelWebQrLogin(pending.loginId, pending.pollToken, options).catch(() => undefined);
    },
    [client],
  );

  const abortConditionalPasskey = useCallback(() => {
    if (conditionalAbortRef.current) {
      conditionalAbortRef.current.abort();
      conditionalAbortRef.current = null;
    }
  }, []);

  const waitForPollTick = useCallback(
    (ms: number): Promise<void> =>
      new Promise((resolve) => {
        clearPollSleep();
        pollResolveRef.current = resolve;
        pollTimerRef.current = setTimeout(() => {
          pollTimerRef.current = null;
          pollResolveRef.current = null;
          resolve();
        }, ms);
      }),
    [clearPollSleep],
  );

  const handleSessionEstablished = useCallback(
    async (session: WebSessionResponse) => {
      abortConditionalPasskey();
      qrAttemptRef.current += 1;
      clearPollSleep();
      cancelPendingQr({ keepalive: true });
      if (!session.passkey_enrolled && isWebAuthnSupported()) {
        setPendingPasskeySession(session);
        setPhase(null);
        return;
      }
      await onAuthenticatedRef.current();
    },
    [abortConditionalPasskey, cancelPendingQr, clearPollSleep],
  );

  const startQrSession = useCallback(async () => {
    const attemptId = qrAttemptRef.current + 1;
    qrAttemptRef.current = attemptId;
    const isStale = () => unmountedRef.current || qrAttemptRef.current !== attemptId;

    clearPollSleep();
    clearCopyTimer();
    cancelPendingQr({ keepalive: true });
    setQrError(null);
    setQrUriCopied(false);
    setShowQrUriFallback(false);
    setQrState('loading');

    try {
      const started = await client.startWebQrLogin();
      if (isStale()) {
        void client
          .cancelWebQrLogin(started.login_id, started.poll_token, { keepalive: true })
          .catch(() => undefined);
        return;
      }

      const startedAtMs = Date.now();
      const deadlineMs = resolveQrDeadline(started.expires_at, startedAtMs);
      pendingQrRef.current = { loginId: started.login_id, pollToken: started.poll_token };
      setQrSession(started);
      setQrUriCopied(false);
      setShowQrUriFallback(false);
      setQrDeadlineMs(deadlineMs);
      setNowMs(startedAtMs);
      setQrState('pending');

      while (!isStale()) {
        const remainingBeforeSleep = deadlineMs - Date.now();
        if (remainingBeforeSleep <= 0) {
          break;
        }
        await waitForPollTick(Math.min(QR_POLL_INTERVAL_MS, remainingBeforeSleep));
        if (isStale()) {
          return;
        }
        if (Date.now() >= deadlineMs) {
          break;
        }

        let status: Awaited<ReturnType<AuraWorkspaceClient['pollWebQrLoginStatus']>> | null = null;
        try {
          status = await client.pollWebQrLoginStatus(started.login_id, started.poll_token);
        } catch (pollErr) {
          if (isStale()) {
            return;
          }
          if (pollErr instanceof AuraApiError && pollErr.status === 429) {
            continue;
          }
          pendingQrRef.current = null;
          if (pollErr instanceof AuraApiError && (pollErr.status === 404 || pollErr.status === 410)) {
            setQrState('expired');
          } else {
            setQrState('error');
          }
          setQrError(pollErr instanceof Error ? pollErr.message : 'QR login session ended. Refresh to try again.');
          return;
        }

        if (isStale()) {
          return;
        }

        if (status.state === 'claimed' || (status.state === 'approved' && status.session)) {
          pendingQrRef.current = null;
          if (status.session) {
            await handleSessionEstablished(status.session);
          } else {
            await onAuthenticatedRef.current();
          }
          return;
        }

        if (status.state === 'rejected' || status.state === 'cancelled' || status.state === 'expired') {
          pendingQrRef.current = null;
          setQrState(status.state);
          return;
        }
      }

      if (isStale()) {
        return;
      }
      cancelPendingQr({ keepalive: true });
      setQrState('expired');
    } catch (err) {
      if (isStale()) {
        return;
      }
      pendingQrRef.current = null;
      setQrState('error');
      setQrError(err instanceof Error ? err.message : 'Unable to start QR sign-in');
    }
  }, [cancelPendingQr, clearCopyTimer, clearPollSleep, client, handleSessionEstablished, waitForPollTick]);

  useEffect(() => {
    unmountedRef.current = false;
    void startQrSession();

    const handlePageHide = () => {
      unmountedRef.current = true;
      qrAttemptRef.current += 1;
      clearPollSleep();
      abortConditionalPasskey();
      cancelPendingQr({ keepalive: true });
    };
    window.addEventListener('pagehide', handlePageHide);

    return () => {
      window.removeEventListener('pagehide', handlePageHide);
      unmountedRef.current = true;
      qrAttemptRef.current += 1;
      clearPollSleep();
      clearCopyTimer();
      abortConditionalPasskey();
      cancelPendingQr({ keepalive: true });
    };
  }, [abortConditionalPasskey, cancelPendingQr, clearCopyTimer, clearPollSleep, startQrSession]);

  useEffect(() => {
    if (pendingPasskeySession || qrState !== 'pending' || qrDeadlineMs <= 0) {
      return;
    }
    const timer = setInterval(() => {
      const current = Date.now();
      setNowMs(current);
      if (current >= qrDeadlineMs && pendingQrRef.current) {
        qrAttemptRef.current += 1;
        clearPollSleep();
        cancelPendingQr({ keepalive: true });
        setQrState('expired');
      }
    }, 1000);
    return () => clearInterval(timer);
  }, [cancelPendingQr, clearPollSleep, pendingPasskeySession, qrDeadlineMs, qrState]);

  useEffect(() => {
    if (pendingPasskeySession || !isWebAuthnSupported()) {
      return;
    }
    let active = true;
    const runConditionalUi = async () => {
      const available = await isConditionalMediationAvailable();
      if (!active || !available) {
        return;
      }
      const controller = new AbortController();
      conditionalAbortRef.current = controller;
      try {
        const begin = await client.beginPasskeyLogin();
        if (!active || controller.signal.aborted) {
          return;
        }
        const opts: WebAuthnRequestOptions = {
          challenge: begin.challenge || '',
          rpId: begin.rpId || window.location.hostname,
          userVerification: begin.userVerification || 'required',
          timeout: begin.timeout || 120000,
          allowCredentials: begin.allowCredentials,
        };
        const assertion = await getWebAuthnAssertion(opts, {
          mediation: 'conditional',
          signal: controller.signal,
        });
        if (!active || controller.signal.aborted) {
          return;
        }
        const session = await client.finishPasskeyLogin(assertion, begin.challenge);
        await handleSessionEstablished(session);
      } catch {
        return;
      } finally {
        if (conditionalAbortRef.current === controller) {
          conditionalAbortRef.current = null;
        }
      }
    };
    void runConditionalUi();
    return () => {
      active = false;
      abortConditionalPasskey();
    };
  }, [abortConditionalPasskey, client, handleSessionEstablished, pendingPasskeySession]);

  const qrMatrix = useMemo(() => {
    if (!qrSession?.qr_uri) {
      return null;
    }
    try {
      return encodeQrMatrix(qrSession.qr_uri);
    } catch {
      return null;
    }
  }, [qrSession]);

  const handlePasskeyLogin = async () => {
    setError(null);
    if (!isWebAuthnSupported()) {
      setError('WebAuthn Passkeys are unavailable in this browser context. Scan the QR code or use a recovery code.');
      return;
    }
    abortConditionalPasskey();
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
      const session = await client.finishPasskeyLogin(assertion, begin.challenge);
      await handleSessionEstablished(session);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Passkey sign-in failed');
    } finally {
      setPhase(null);
    }
  };

  const handleCancelQr = () => {
    qrAttemptRef.current += 1;
    clearPollSleep();
    clearCopyTimer();
    cancelPendingQr({ keepalive: true });
    setQrState('cancelled');
    setQrUriCopied(false);
    setShowQrUriFallback(false);
    setQrError(null);
  };

  const handleRedeemRecoveryCode = async (event: FormEvent) => {
    event.preventDefault();
    const trimmed = recoveryCode.trim();
    if (!trimmed) {
      return;
    }
    setRecoveryError(null);
    setRecoveryBusy(true);
    try {
      const session = await client.redeemWebCliLogin(trimmed);
      setRecoveryCode('');
      await handleSessionEstablished(session);
    } catch (err) {
      setRecoveryError(formatRecoveryError(err));
    } finally {
      setRecoveryBusy(false);
    }
  };

  const handleEnrollPasskey = async () => {
    setError(null);
    setEnrollingPasskey(true);
    setPhase('Enrolling hardware Passkey on this browser');
    try {
      const creation = await client.beginWebAuthnRegistration();
      const attestation = await createWebAuthnCredential(creation);
      await client.finishWebAuthnRegistration(attestation);
      await onAuthenticatedRef.current();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Passkey enrollment failed');
    } finally {
      setEnrollingPasskey(false);
      setPhase(null);
    }
  };

  const remainingMs = Math.max(0, qrDeadlineMs - nowMs);
  const countdownText = formatCountdown(remainingMs);

  if (pendingPasskeySession) {
    return (
      <div className="wizard-shell">
        <div className="card wizard-card" style={{ maxWidth: 480 }} data-testid="post-login-passkey-prompt">
          <div className="trusted-chrome-tag">
            <ShieldLockIcon size={14} />
            <span>HttpOnly Session Active · Passkey Recommended</span>
          </div>

          <div className="brand-mark">
            <div className="brand-glyph">
              <AuraBrandMark size={32} />
            </div>
            <div>
              <div className="brand-title">Enable Passkey on this device</div>
              <div className="brand-sub">1-tap future sign-ins and hardware approval unlocks</div>
            </div>
          </div>

          <div className="banner banner-success" role="status">
            <span className="row-actions">
              <CheckCircleIcon size={16} />
              <span>Signed in cleanly as {pendingPasskeySession.device_name || 'Web Browser'}.</span>
            </span>
          </div>

          <p className="card-subtitle">
            Register a platform Passkey (Touch ID, Face ID, Windows Hello, or security key) so you can sign back into
            Aura Workspace in one tap without scanning a QR code again.
          </p>

          {phase && <PhaseProgress label={phase} />}
          {error && (
            <div className="banner banner-danger" role="alert">
              <span>{error}</span>
            </div>
          )}

          <div className="row-actions" style={{ justifyContent: 'space-between', paddingTop: 4 }}>
            <button
              type="button"
              className="btn"
              style={{ minHeight: 44 }}
              onClick={() => void onAuthenticatedRef.current()}
              disabled={enrollingPasskey}
            >
              Skip &amp; Open Workspace
            </button>
            <button
              type="button"
              className="btn btn-primary"
              style={{ minHeight: 44 }}
              onClick={() => void handleEnrollPasskey()}
              disabled={enrollingPasskey}
              data-testid="enable-passkey-btn"
            >
              <FingerprintIcon size={18} />
              <span>Enable Passkey</span>
            </button>
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="wizard-shell">
      <div className="card wizard-card" style={{ maxWidth: 540 }} data-testid="login-screen">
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
            <div className="brand-sub">Sign in with Passkey or scan QR with Aura Mobile</div>
          </div>
        </div>

        {phase && <PhaseProgress label={phase} />}
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        <input
          type="text"
          name="username"
          autoComplete="username webauthn"
          aria-hidden="true"
          tabIndex={-1}
          style={{ position: 'absolute', opacity: 0, width: 1, height: 1, pointerEvents: 'none' }}
          readOnly
          value=""
        />

        <button
          type="button"
          className="btn btn-primary"
          style={{ minHeight: 44, width: '100%' }}
          onClick={() => void handlePasskeyLogin()}
          disabled={phase !== null || recoveryBusy}
        >
          <FingerprintIcon size={18} />
          <span>Sign In with Passkey</span>
        </button>

        <div className="login-divider">
          <span>or sign in with Aura Mobile</span>
        </div>

        <section className="login-qr-panel" aria-label="QR code sign-in" data-testid="login-qr-panel">
          <div className="row-actions" style={{ justifyContent: 'space-between' }}>
            <span className="row-actions" style={{ gap: 6 }}>
              <QrCodeIcon size={16} />
              <strong>Sign in with Aura Mobile</strong>
            </span>
            {qrState === 'pending' && (
              <span className="badge badge-accent mono" data-testid="qr-login-countdown">
                {countdownText}
              </span>
            )}
            {qrState === 'expired' && <span className="badge badge-warn">Expired</span>}
            {qrState === 'error' && <span className="badge badge-danger">Error</span>}
            {qrState === 'rejected' && <span className="badge badge-danger">Rejected</span>}
            {qrState === 'cancelled' && <span className="badge">Cancelled</span>}
          </div>

          {qrState === 'loading' ? (
            <PhaseProgress label="Preparing QR sign-in challenge..." />
          ) : qrState === 'pending' && qrSession && qrMatrix ? (
            <div className="login-qr-layout">
              <div className="login-qr-box">
                <svg
                  viewBox={`0 0 ${qrMatrix.size + QR_QUIET_ZONE * 2} ${qrMatrix.size + QR_QUIET_ZONE * 2}`}
                  width={148}
                  height={148}
                  shapeRendering="crispEdges"
                  role="img"
                  aria-label="QR code to sign in with Aura Mobile"
                  data-testid="login-qr-svg"
                  data-qr-version={qrMatrix.version}
                  data-qr-size={qrMatrix.size}
                >
                  <rect
                    width={qrMatrix.size + QR_QUIET_ZONE * 2}
                    height={qrMatrix.size + QR_QUIET_ZONE * 2}
                    fill="#ffffff"
                  />
                  {qrMatrix.modules.map((row, r) =>
                    row.map((cell, c) =>
                      cell ? (
                        <rect
                          key={`${r}-${c}`}
                          x={c + QR_QUIET_ZONE}
                          y={r + QR_QUIET_ZONE}
                          width={1}
                          height={1}
                          fill="#111113"
                        />
                      ) : null,
                    ),
                  )}
                </svg>
              </div>

              <div style={{ display: 'flex', flexDirection: 'column', gap: 10, minWidth: 0 }}>
                <div>
                  <div className="field-label">Verification Code</div>
                  <div
                    className="qr-verification-digits"
                    data-testid="qr-verification-code"
                    aria-label={`Verification code ${qrSession.verification_code}`}
                  >
                    {qrSession.verification_code.split('').map((digit, idx) => (
                      <span key={`${idx}-${digit}`} className="qr-digit-box">
                        {digit}
                      </span>
                    ))}
                  </div>
                </div>

                <p className="field-hint" style={{ margin: 0 }}>
                  Open <strong>Aura Mobile → Link Web Session</strong>, scan the QR code, and confirm this code
                  matches on Aura Mobile.
                </p>

                <div className="row-actions" style={{ gap: 8 }}>
                  {qrSession.qr_uri && (
                    <button
                      type="button"
                      className="btn btn-sm"
                      data-testid="copy-qr-uri-btn"
                      aria-label="Copy QR login URI"
                      onClick={() => {
                        const uri = qrSession.qr_uri;
                        const attemptId = qrAttemptRef.current;
                        if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
                          void navigator.clipboard
                            .writeText(uri)
                            .then(() => {
                              if (unmountedRef.current || qrAttemptRef.current !== attemptId) return;
                              setShowQrUriFallback(false);
                              setQrUriCopied(true);
                              clearCopyTimer();
                              copyTimerRef.current = setTimeout(() => {
                                copyTimerRef.current = null;
                                if (unmountedRef.current || qrAttemptRef.current !== attemptId) return;
                                setQrUriCopied(false);
                              }, 1800);
                            })
                            .catch(() => {
                              if (unmountedRef.current || qrAttemptRef.current !== attemptId) return;
                              setShowQrUriFallback(true);
                            });
                        } else {
                          setShowQrUriFallback(true);
                        }
                      }}
                    >
                      <CopyIcon size={14} />
                      <span>{qrUriCopied ? 'Copied URI' : 'Copy QR URI'}</span>
                    </button>
                  )}
                  <button type="button" className="btn btn-sm" onClick={() => void startQrSession()}>
                    <RefreshIcon size={14} />
                    <span>Refresh QR</span>
                  </button>
                  <button type="button" className="btn btn-ghost btn-sm" onClick={handleCancelQr}>
                    Cancel
                  </button>
                </div>

                {showQrUriFallback && qrSession.qr_uri && (
                  <input
                    type="text"
                    readOnly
                    className="input input-sm mono"
                    aria-label="Web login QR URI"
                    data-testid="qr-uri-fallback-input"
                    value={qrSession.qr_uri}
                    onFocus={(e) => e.currentTarget.select()}
                  />
                )}
              </div>
            </div>
          ) : (
            <div className="row-actions" style={{ justifyContent: 'space-between', alignItems: 'center' }}>
              <span className="field-hint" role={qrState === 'error' || qrState === 'rejected' ? 'alert' : 'status'}>
                {qrError ||
                  (qrState === 'rejected'
                    ? 'Sign-in request was rejected on Aura Mobile.'
                    : qrState === 'cancelled'
                      ? 'QR sign-in cancelled.'
                      : 'QR code expired. Generate a fresh code to sign in.')}
              </span>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                onClick={() => void startQrSession()}
                data-testid="refresh-qr-btn"
              >
                <RefreshIcon size={14} />
                <span>Refresh QR</span>
              </button>
            </div>
          )}
        </section>

        <div>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            aria-expanded={recoveryOpen}
            aria-controls="recovery-code-drawer"
            data-testid="toggle-recovery-drawer-btn"
            onClick={() => setRecoveryOpen((prev) => !prev)}
          >
            {recoveryOpen ? <ChevronDownIcon size={15} /> : <ChevronRightIcon size={15} />}
            <TerminalIcon size={15} />
            <span>Use recovery code from Station CLI</span>
          </button>

          {recoveryOpen && (
            <form
              id="recovery-code-drawer"
              className="recovery-drawer"
              style={{ marginTop: 8 }}
              onSubmit={(e) => void handleRedeemRecoveryCode(e)}
              data-testid="recovery-code-drawer"
            >
              <div className="field">
                <label className="field-label" htmlFor="recovery-code-input">
                  Station CLI Recovery Code
                </label>
                <input
                  id="recovery-code-input"
                  className="input mono"
                  value={recoveryCode}
                  onChange={(e) => setRecoveryCode(e.target.value)}
                  placeholder="XXXXXXXX-XXXXXXXX"
                  autoComplete="one-time-code"
                  aria-invalid={Boolean(recoveryError)}
                  aria-describedby={recoveryError ? 'recovery-code-error' : 'recovery-code-hint'}
                  disabled={recoveryBusy}
                />
                <span id="recovery-code-hint" className="field-hint">
                  Run <code className="mono">aura web login</code> on your Primary Station to mint a 2-minute
                  single-use recovery code.
                </span>
              </div>

              {recoveryError && (
                <div id="recovery-code-error" className="banner banner-danger" role="alert">
                  <span>{recoveryError}</span>
                </div>
              )}

              <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
                <button
                  type="submit"
                  className="btn btn-primary btn-sm"
                  style={{ minHeight: 38 }}
                  disabled={!recoveryCode.trim() || recoveryBusy}
                  data-testid="redeem-recovery-btn"
                >
                  <span>{recoveryBusy ? 'Verifying...' : 'Sign In with Recovery Code'}</span>
                </button>
              </div>
            </form>
          )}
        </div>

        <div className="row-actions" style={{ justifyContent: 'space-between', paddingTop: 4 }}>
          <span className="field-hint">
            Sessions use <code className="mono">HttpOnly; SameSite=Strict</code> cookies only.
          </span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => onNavigate('/setup')}>
            First-Run Setup
          </button>
        </div>
      </div>
    </div>
  );
}
