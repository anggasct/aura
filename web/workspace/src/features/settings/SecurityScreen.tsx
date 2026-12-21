import { useCallback, useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  ConfigDocumentResponse,
  HubFrame,
  SecurityStatusResponse,
  WebAuthnCredentialInfo,
} from '../../api/types';
import { FingerprintIcon, LockIcon, PlusIcon, ShieldLockIcon } from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';
import { buildMinimalMergePatch } from '../../components/SchemaFormRenderer';

interface SecurityScreenProps {
  client?: AuraWorkspaceClient;
  deviceId?: string;
  doc: ConfigDocumentResponse;
  passkeys: WebAuthnCredentialInfo[];
  latestSecurityFrame?: HubFrame | null;
  onApplyPatch: (patch: Record<string, unknown>, reason: string) => Promise<boolean | void>;
  onRegisterPasskey: () => Promise<void>;
}

export function SecurityScreen({
  client,
  deviceId,
  doc,
  passkeys,
  latestSecurityFrame,
  onApplyPatch,
  onRegisterPasskey,
}: SecurityScreenProps) {
  const secCfg = (doc.config.security as Record<string, unknown> | undefined) || {};
  const reviewerCfg = (doc.config.reviewer as Record<string, unknown> | undefined) || {};
  const accessCfg = (doc.config.access as Record<string, unknown> | undefined) || {};

  const baseApprovalMode = String(secCfg.approval_mode || 'auto_safe');
  const baseSandboxMode = String(secCfg.sandbox_mode || 'enforce');
  const baseReviewerEnabled = Boolean(reviewerCfg.enabled);
  const baseStandingGrantTTL = String(accessCfg.standing_grant_ttl || '24h');

  const isLocked = (path: string): boolean => Boolean(doc.provenance?.[path]?.locked);
  const approvalModeLocked = isLocked('security.approval_mode');
  const sandboxModeLocked = isLocked('security.sandbox_mode');
  const reviewerEnabledLocked = isLocked('reviewer.enabled');
  const standingGrantTTLLocked = isLocked('access.standing_grant_ttl');

  const [approvalMode, setApprovalMode] = useState(baseApprovalMode);
  const [sandboxMode, setSandboxMode] = useState(baseSandboxMode);
  const [reviewerEnabled, setReviewerEnabled] = useState(baseReviewerEnabled);
  const [standingGrantTTL, setStandingGrantTTL] = useState(baseStandingGrantTTL);
  const [liveStatus, setLiveStatus] = useState<SecurityStatusResponse | null>(null);
  const [adminBusy, setAdminBusy] = useState(false);
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    setApprovalMode(baseApprovalMode);
    setSandboxMode(baseSandboxMode);
    setReviewerEnabled(baseReviewerEnabled);
    setStandingGrantTTL(baseStandingGrantTTL);
  }, [doc.active_revision, baseApprovalMode, baseSandboxMode, baseReviewerEnabled, baseStandingGrantTTL]);

  const loadLiveStatus = useCallback(async () => {
    if (!client) return;
    try {
      const res = await client.executeOperation('security.status', { input: {} });
      if (res.data && typeof res.data === 'object') {
        setLiveStatus(res.data as unknown as SecurityStatusResponse);
      }
    } catch {
    }
  }, [client]);

  useEffect(() => {
    void loadLiveStatus();
  }, [loadLiveStatus]);

  useEffect(() => {
    if (!latestSecurityFrame) return;
    void loadLiveStatus();
  }, [latestSecurityFrame, loadLiveStatus]);

  useEffect(() => {
    if (liveStatus?.sandbox_mode !== 'none' || !liveStatus.sandbox_expires_at) return;
    const expiresAtMs = new Date(liveStatus.sandbox_expires_at).getTime();
    if (!Number.isFinite(expiresAtMs)) return;
    const delayMs = Math.min(Math.max(0, expiresAtMs - Date.now()) + 50, 2_147_483_000);
    const timer = setTimeout(() => {
      void loadLiveStatus();
    }, delayMs);
    return () => clearTimeout(timer);
  }, [liveStatus?.sandbox_mode, liveStatus?.sandbox_expires_at, loadLiveStatus]);

  const handleAdminSandbox = async (mode: 'enforce' | 'none', ttl?: string) => {
    if (!client) return;
    setError(null);
    setAdminBusy(true);
    try {
      const input: Record<string, unknown> = { mode };
      if (mode === 'none' && ttl) {
        input.ttl = ttl;
      }
      const res = await client.executeUnlockedOperation('security.sandbox', input, { deviceId });
      if (res.data && typeof res.data === 'object') {
        setLiveStatus(res.data as unknown as SecurityStatusResponse);
      } else {
        await loadLiveStatus();
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to update runtime Admin Mode');
    } finally {
      setAdminBusy(false);
    }
  };

  const buildSecurityPatch = (): Record<string, unknown> => {
    const beforeSecurity: Record<string, unknown> = {};
    const afterSecurity: Record<string, unknown> = {};
    if (!approvalModeLocked) {
      beforeSecurity.approval_mode = baseApprovalMode;
      afterSecurity.approval_mode = approvalMode;
    }
    if (!sandboxModeLocked) {
      beforeSecurity.sandbox_mode = baseSandboxMode;
      afterSecurity.sandbox_mode = sandboxMode;
    }

    const beforeReviewer: Record<string, unknown> = {};
    const afterReviewer: Record<string, unknown> = {};
    if (!reviewerEnabledLocked) {
      beforeReviewer.enabled = baseReviewerEnabled;
      afterReviewer.enabled = reviewerEnabled;
    }

    const beforeAccess: Record<string, unknown> = {};
    const afterAccess: Record<string, unknown> = {};
    if (!standingGrantTTLLocked) {
      beforeAccess.standing_grant_ttl = baseStandingGrantTTL;
      afterAccess.standing_grant_ttl = standingGrantTTL;
    }

    const before: Record<string, unknown> = {};
    const after: Record<string, unknown> = {};
    if (Object.keys(beforeSecurity).length > 0) {
      before.security = beforeSecurity;
      after.security = afterSecurity;
    }
    if (Object.keys(beforeReviewer).length > 0) {
      before.reviewer = beforeReviewer;
      after.reviewer = afterReviewer;
    }
    if (Object.keys(beforeAccess).length > 0) {
      before.access = beforeAccess;
      after.access = afterAccess;
    }

    const diff = buildMinimalMergePatch(before, after);
    return diff && typeof diff === 'object' && !Array.isArray(diff) ? (diff as Record<string, unknown>) : {};
  };

  const handleSave = async () => {
    setError(null);
    const patch = buildSecurityPatch();
    if (Object.keys(patch).length === 0) {
      setError('No unlocked security settings have changed.');
      return;
    }
    setPhase('Validating security policy → Checking Passkey requirement');
    try {
      await onApplyPatch(patch, 'update security and approvals policy');
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to save security policy');
    } finally {
      setPhase(null);
    }
  };

  const handleRegisterPasskeyClick = async () => {
    setError(null);
    try {
      await onRegisterPasskey();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to register passkey');
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
      {client && (
        <div className="card" data-testid="runtime-admin-mode-card">
          <div className="card-header">
            <div>
              <h2 className="card-title">Runtime Admin Mode (Time-Boxed Sandbox)</h2>
              <p className="card-subtitle">
                Temporarily disable host sandbox confinement for interactive owner maintenance. Automatically reverts to{' '}
                <code className="mono">enforce</code> when the timer expires. Cron, webhook, and proactive turns stay{' '}
                <code className="mono">enforce</code>.
              </p>
            </div>
            <span className={`badge ${liveStatus?.sandbox_mode === 'none' ? 'badge-danger' : 'badge-success'}`}>
              {liveStatus?.sandbox_mode === 'none'
                ? liveStatus.sandbox_expires_at
                  ? `Admin · until ${new Date(liveStatus.sandbox_expires_at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}`
                  : 'Admin · Active'
                : 'Sandbox Enforced'}
            </span>
          </div>
          <div className="row-actions" style={{ flexWrap: 'wrap', gap: 8 }}>
            {(['15m', '30m', '1h'] as const).map((ttl) => (
              <button
                key={ttl}
                type="button"
                className="btn btn-sm"
                disabled={adminBusy}
                onClick={() => void handleAdminSandbox('none', ttl)}
              >
                Enable Admin ({ttl})
              </button>
            ))}
            {liveStatus?.sandbox_mode === 'none' && (
              <button
                type="button"
                className="btn btn-danger btn-sm"
                disabled={adminBusy}
                onClick={() => void handleAdminSandbox('enforce')}
              >
                Lock Now
              </button>
            )}
          </div>
        </div>
      )}

      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Security &amp; Approvals</h1>
            <p className="card-subtitle">
              Guardrail reductions and Tier 2 containment changes require hardware WebAuthn Passkey confirmation.
            </p>
          </div>
          <span className="badge badge-warn">
            <ShieldLockIcon size={12} /> Tier 2 Protected
          </span>
        </div>

        {phase && <PhaseProgress label={phase} />}
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        <div className="grid-2">
          <div className="field">
            <label className="field-label" htmlFor="sec-approval-mode">
              Approval Mode
              {approvalModeLocked && (
                <span className="badge" style={{ marginLeft: 6 }}>
                  <LockIcon size={11} /> Locked
                </span>
              )}
            </label>
            <select
              id="sec-approval-mode"
              className="select"
              disabled={approvalModeLocked}
              value={approvalMode}
              onChange={(e) => setApprovalMode(e.target.value)}
            >
              <option value="strict">Strict</option>
              <option value="auto_safe">Auto Safe</option>
              <option value="bypass">Bypass</option>
            </select>
          </div>

          <div className="field">
            <label className="field-label" htmlFor="sec-sandbox-mode">
              Sandbox Mode (Node Local · Restart)
              {sandboxModeLocked && (
                <span className="badge" style={{ marginLeft: 6 }}>
                  <LockIcon size={11} /> Locked
                </span>
              )}
            </label>
            <select
              id="sec-sandbox-mode"
              className="select"
              disabled={sandboxModeLocked}
              value={sandboxMode}
              onChange={(e) => setSandboxMode(e.target.value)}
            >
              <option value="enforce">Enforce</option>
              <option value="none">None</option>
            </select>
          </div>

          <div className="field">
            <label className="field-label" htmlFor="sec-grant-ttl">
              Standing Grant TTL (<code className="mono">access.standing_grant_ttl</code>)
              {standingGrantTTLLocked && (
                <span className="badge" style={{ marginLeft: 6 }}>
                  <LockIcon size={11} /> Locked
                </span>
              )}
            </label>
            <input
              id="sec-grant-ttl"
              className="input mono"
              disabled={standingGrantTTLLocked}
              value={standingGrantTTL}
              onChange={(e) => setStandingGrantTTL(e.target.value)}
            />
          </div>

          <div className="toggle-row" style={{ alignSelf: 'end' }}>
            <div>
              <strong>Action Reviewer</strong>
              {reviewerEnabledLocked && (
                <span className="badge" style={{ marginLeft: 6 }}>
                  <LockIcon size={11} /> Locked
                </span>
              )}
              <div className="field-hint">Secondary model review before executing risky actions.</div>
            </div>
            <button
              type="button"
              role="switch"
              aria-checked={reviewerEnabled}
              aria-label="Enable Action Reviewer"
              className="switch"
              disabled={reviewerEnabledLocked}
              onClick={() => setReviewerEnabled((v) => !v)}
            >
              <span className="switch-thumb" />
            </button>
          </div>
        </div>

        <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
          <button type="button" className="btn btn-primary" onClick={() => void handleSave()} disabled={phase !== null}>
            <FingerprintIcon size={16} />
            <span>Save Security Policy</span>
          </button>
        </div>
      </div>

      <div className="card">
        <div className="card-header">
          <div>
            <h2 className="card-title">Registered WebAuthn Passkeys ({passkeys.length})</h2>
            <p className="card-subtitle">
              Hardware-backed <code className="mono">ES256</code> / <code className="mono">EdDSA</code> credentials
              enforcing <code className="mono">userVerification: required</code>.
            </p>
          </div>
          <button type="button" className="btn btn-primary btn-sm" onClick={() => void handleRegisterPasskeyClick()}>
            <PlusIcon size={15} />
            <span>Register Passkey</span>
          </button>
        </div>

        {passkeys.length === 0 ? (
          <p className="card-subtitle">
            No Passkeys registered for this browser yet. Register a Passkey for 1-tap login and hardware step-up unlocks.
          </p>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>Credential ID</th>
                  <th>Algorithm</th>
                  <th>Sign Count</th>
                  <th>Transports</th>
                </tr>
              </thead>
              <tbody>
                {passkeys.map((pk) => (
                  <tr key={pk.credential_id}>
                    <td className="mono">{pk.credential_id.slice(0, 24)}...</td>
                    <td className="mono">{pk.alg === -7 ? 'ES256' : pk.alg === -8 ? 'EdDSA' : String(pk.alg)}</td>
                    <td className="mono">{pk.sign_count}</td>
                    <td className="mono">{pk.transports.join(', ') || 'internal'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  );
}
