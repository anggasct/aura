import { useCallback, useEffect, useState } from 'react';
import { AuraApiError, type AuraWorkspaceClient } from '../../api/client';
import type {
  WebBrowserLoginPendingPayload,
  WebBrowserLoginStartResponse,
} from '../../api/types';
import {
  CheckCircleIcon,
  CopyIcon,
  FingerprintIcon,
  GlobeIcon,
  ShieldLockIcon,
} from '../../components/Icons';
import { getWebAuthnUnlockProof, isWebAuthnSupported } from '../../platform/webauthn';
import {
  computeSkewSafeDurationSeconds,
  formatPlainWhere,
  formatTechnicalWhereNote,
} from './returnUrl';

function formatTimer(seconds: number): string {
  const s = Math.max(0, Math.ceil(seconds));
  const mins = Math.floor(s / 60);
  const rem = s % 60;
  return `${mins}:${String(rem).padStart(2, '0')}`;
}

interface LetAnotherBrowserInModalProps {
  client: AuraWorkspaceClient;
  onClose: () => void;
}

export function LetAnotherBrowserInModal({ client, onClose }: LetAnotherBrowserInModalProps) {
  const [step, setStep] = useState<'confirm' | 'code'>('confirm');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [codeResp, setCodeResp] = useState<WebBrowserLoginStartResponse | null>(null);
  const [remainingSeconds, setRemainingSeconds] = useState(0);
  const [copied, setCopied] = useState(false);

  const handleMintCode = useCallback(async () => {
    setError(null);
    if (!isWebAuthnSupported()) {
      setError('Fingerprint confirmation is not available in this browser. Use your phone instead.');
      return;
    }
    setBusy(true);
    try {
      const challenge = await client.challengeWebBrowserLogin();
      if (!challenge.webauthn_options) {
        setError('Set up fingerprint sign-in on this browser first, or use your phone.');
        return;
      }
      const proof = await getWebAuthnUnlockProof(challenge.challenge, challenge.webauthn_options);
      const started = await client.startWebBrowserLogin(challenge.challenge, proof);
      const dur = computeSkewSafeDurationSeconds(
        started.expires_in_seconds,
        started.expires_at,
        started.server_time,
        120,
      );
      setCodeResp(started);
      setRemainingSeconds(dur);
      setCopied(false);
      setStep('code');
    } catch (err) {
      if (err instanceof AuraApiError && err.code === 'unlock_proof_required') {
        setError('Set up fingerprint sign-in on this browser first, or use your phone.');
      } else {
        setError(err instanceof Error ? err.message : 'Could not confirm with fingerprint.');
      }
    } finally {
      setBusy(false);
    }
  }, [client]);

  useEffect(() => {
    if (step !== 'code' || !codeResp) {
      return;
    }
    const baseSeconds = computeSkewSafeDurationSeconds(
      codeResp.expires_in_seconds,
      codeResp.expires_at,
      codeResp.server_time,
      120,
    );
    const capturedAt = Date.now();
    const timer = setInterval(() => {
      const elapsed = Math.floor((Date.now() - capturedAt) / 1000);
      setRemainingSeconds(Math.max(0, baseSeconds - elapsed));
    }, 1000);
    return () => clearInterval(timer);
  }, [codeResp, step]);

  const handleCopyCode = async () => {
    if (!codeResp?.code || typeof navigator === 'undefined' || !navigator.clipboard?.writeText) {
      return;
    }
    try {
      await navigator.clipboard.writeText(codeResp.code);
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } catch {
    }
  };

  return (
    <div
      className="signin-modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-labelledby="let-browser-in-title"
      data-testid="let-another-browser-in-modal"
    >
      <div className="signin-modal-card">
        <div className="signin-header">
          <ShieldLockIcon size={22} />
          <div>
            <h2 id="let-browser-in-title" className="signin-section-title">
              Let another browser in
            </h2>
            <p className="signin-subtitle">
              {step === 'confirm'
                ? 'Confirm with your fingerprint to get a short one-time code.'
                : 'Type this code on the other browser under "I can\'t sign in", then match the number here.'}
            </p>
          </div>
        </div>

        {error && (
          <div className="signin-banner signin-banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        {step === 'confirm' ? (
          <div className="signin-row-end">
            <button type="button" className="btn btn-ghost" onClick={onClose} disabled={busy}>
              Cancel
            </button>
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => void handleMintCode()}
              disabled={busy}
              data-testid="browser-login-confirm-btn"
            >
              <FingerprintIcon size={16} />
              <span>{busy ? 'Confirming…' : 'Continue with fingerprint'}</span>
            </button>
          </div>
        ) : (
          <div className="signin-stack">
            <div className="signin-code-display" data-testid="browser-login-minted-code">
              {codeResp?.code}
            </div>
            <div className="signin-row">
              <span className="signin-stay-hint" data-testid="browser-login-code-countdown">
                {remainingSeconds > 0
                  ? `Valid for ${formatTimer(remainingSeconds)}`
                  : 'This code expired. Create a new one to try again.'}
              </span>
              <div className="signin-row-tight">
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => void handleCopyCode()}
                  data-testid="browser-login-copy-code-btn"
                >
                  <CopyIcon size={14} />
                  <span>{copied ? 'Copied' : 'Copy code'}</span>
                </button>
                {remainingSeconds === 0 && (
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    onClick={() => void handleMintCode()}
                    disabled={busy}
                  >
                    New code
                  </button>
                )}
              </div>
            </div>
            <p className="signin-stay-hint">
              Keep this window open. Once the other browser enters the code, three numbers will appear here to confirm.
            </p>
            <div className="signin-row-end">
              <button type="button" className="btn btn-ghost" onClick={onClose}>
                Done
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

interface BrowserLoginApprovalModalProps {
  client: AuraWorkspaceClient;
  pending: WebBrowserLoginPendingPayload;
  onClose: () => void;
}

export function BrowserLoginApprovalModal({
  client,
  pending,
  onClose,
}: BrowserLoginApprovalModalProps) {
  const [busy, setBusy] = useState(false);
  const [outcome, setOutcome] = useState<'pending' | 'approved' | 'wrong_choice' | 'rejected' | 'expired'>('pending');
  const [error, setError] = useState<string | null>(null);
  const [remainingSeconds, setRemainingSeconds] = useState(() =>
    computeSkewSafeDurationSeconds(
      pending.expires_in_seconds,
      pending.expires_at,
      pending.server_time,
      120,
    ),
  );

  useEffect(() => {
    const baseSeconds = computeSkewSafeDurationSeconds(
      pending.expires_in_seconds,
      pending.expires_at,
      pending.server_time,
      120,
    );
    const capturedAt = Date.now();
    setRemainingSeconds(baseSeconds);
    const timer = setInterval(() => {
      const next = Math.max(0, baseSeconds - Math.floor((Date.now() - capturedAt) / 1000));
      setRemainingSeconds(next);
      if (next === 0) {
        setOutcome((curr) => (curr === 'pending' ? 'expired' : curr));
      }
    }, 1000);
    return () => clearInterval(timer);
  }, [pending]);

  const handleChoose = async (choice: string) => {
    setBusy(true);
    setError(null);
    try {
      await client.approveWebBrowserLogin(pending.login_id, choice);
      setOutcome('approved');
    } catch (err) {
      if (err instanceof AuraApiError && err.code === 'wrong_choice') {
        setOutcome('wrong_choice');
      } else if (err instanceof AuraApiError && (err.code === 'qr_login_not_pending' || err.status === 410)) {
        setOutcome('expired');
      } else {
        setError(err instanceof Error ? err.message : 'Could not complete approval.');
      }
    } finally {
      setBusy(false);
    }
  };

  const handleReject = async () => {
    setBusy(true);
    setError(null);
    try {
      await client.rejectWebBrowserLogin(pending.login_id);
      setOutcome('rejected');
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Could not refuse sign-in.');
    } finally {
      setBusy(false);
    }
  };

  const whereText = formatPlainWhere(pending.where_kind);
  const stayText = pending.stay
    ? 'Asked to stay signed in on its own computer.'
    : 'Will sign out when that browser closes.';

  return (
    <div
      className="signin-modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-labelledby="browser-approve-title"
      data-testid="browser-login-approval-modal"
    >
      <div className="signin-modal-card">
        <div className="signin-header">
          <GlobeIcon size={22} />
          <div>
            <h2 id="browser-approve-title" className="signin-section-title">
              A browser wants to sign in
            </h2>
            <p className="signin-subtitle">
              {pending.browser_label || 'Another browser'}, {whereText}
            </p>
          </div>
        </div>

        {outcome === 'pending' && (
          <div className="signin-stack">
            <div className="signin-row">
              <span className="signin-stay-hint">{stayText}</span>
              <span className="badge mono" data-testid="browser-approve-countdown">
                {formatTimer(remainingSeconds)}
              </span>
            </div>

            <p className="signin-subtitle">Tap the number shown on the other browser:</p>

            <div className="signin-choices-grid" role="group" aria-label="Matching numbers">
              {(pending.choices || []).slice(0, 3).map((num) => (
                <button
                  key={num}
                  type="button"
                  className="btn signin-choice-btn"
                  disabled={busy}
                  onClick={() => void handleChoose(num)}
                  data-testid={`browser-approve-choice-${num}`}
                >
                  {num}
                </button>
              ))}
            </div>

            {error && (
              <div className="signin-banner signin-banner-danger" role="alert">
                <span>{error}</span>
              </div>
            )}

            <details className="signin-details">
              <summary className="signin-details-summary">Technical details</summary>
              <div className="signin-details-body">
                <span>{formatTechnicalWhereNote(pending.where_kind)}</span>
                {pending.client_ip_prefix && <span className="mono">Network prefix: {pending.client_ip_prefix}</span>}
                <span className="mono">Request: {pending.login_id}</span>
              </div>
            </details>

            <div className="signin-row">
              <button
                type="button"
                className="btn btn-danger"
                disabled={busy}
                onClick={() => void handleReject()}
                data-testid="browser-approve-reject-btn"
              >
                It&apos;s not me
              </button>
              <button type="button" className="btn btn-ghost" disabled={busy} onClick={onClose}>
                Close
              </button>
            </div>
          </div>
        )}

        {outcome === 'approved' && (
          <div className="signin-stack">
            <div className="signin-banner signin-banner-success" role="status">
              <span className="signin-row-tight">
                <CheckCircleIcon size={16} />
                <span>That browser is signed in.</span>
              </span>
            </div>
            <div className="signin-row-end">
              <button type="button" className="btn btn-primary" onClick={onClose}>
                Done
              </button>
            </div>
          </div>
        )}

        {outcome === 'wrong_choice' && (
          <div className="signin-stack">
            <div className="signin-banner signin-banner-danger" role="alert" data-testid="browser-approve-wrong-choice">
              <span>Wrong number. Nobody was let in, and that request has ended.</span>
            </div>
            <div className="signin-row-end">
              <button type="button" className="btn btn-primary" onClick={onClose}>
                Close
              </button>
            </div>
          </div>
        )}

        {outcome === 'rejected' && (
          <div className="signin-stack">
            <div className="signin-banner signin-banner-warn" role="status" data-testid="browser-approve-rejected">
              <span>Nobody was let in.</span>
            </div>
            <div className="signin-row-end">
              <button type="button" className="btn btn-primary" onClick={onClose}>
                Close
              </button>
            </div>
          </div>
        )}

        {outcome === 'expired' && (
          <div className="signin-stack">
            <div className="signin-banner" role="status">
              <span>This sign-in request expired before it was confirmed.</span>
            </div>
            <div className="signin-row-end">
              <button type="button" className="btn btn-primary" onClick={onClose}>
                Close
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
