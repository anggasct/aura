import { useCallback, useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import { AlertTriangleIcon, CheckCircleIcon, RefreshIcon, ShieldAlertIcon, ShieldLockIcon } from '../../components/Icons';
import {
  parseDelegationGrants,
  parseDelegationReceipts,
  parseTrustStatusRows,
  type DelegationGrantView,
  type DelegationReceiptView,
  type TrustStatusRowView,
} from '../ops/operationParsers';

interface FiduciaryPrivacyPanelProps {
  client: AuraWorkspaceClient;
  deviceId?: string;
}

interface ConstitutionSummary {
  halted: boolean;
  haltEventId?: string;
  challengeNonce?: string;
  haltReason?: string;
  estateEnabled?: boolean;
  estateStatus?: string;
  rawLines: string[];
}

export function FiduciaryPrivacyPanel({ client, deviceId }: FiduciaryPrivacyPanelProps) {
  const [constitution, setConstitution] = useState<ConstitutionSummary | null>(null);
  const [trustRows, setTrustRows] = useState<TrustStatusRowView[]>([]);
  const [grants, setGrants] = useState<DelegationGrantView[]>([]);
  const [receipts, setReceipts] = useState<DelegationReceiptView[]>([]);
  const [privacyStatus, setPrivacyStatus] = useState<string[]>([]);
  const [haltReason, setHaltReason] = useState('');
  const [scrubSample, setScrubSample] = useState('');
  const [scrubResult, setScrubResult] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [busyAction, setBusyAction] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);

  const loadAll = useCallback(async () => {
    setLoading(true);
    try {
      const [constRes, trustRes, grantsRes, receiptsRes, privRes] = await Promise.all([
        client.executeOperation('constitution.show', { input: {} }).catch(() => null),
        client.executeOperation('constitution.trust-status', { input: {} }).catch(() => null),
        client.executeOperation('delegation.grants-list', { input: {} }).catch(() => null),
        client.executeOperation('delegation.receipts-list', { input: {} }).catch(() => null),
        client.executeOperation('privacy.status', { input: {} }).catch(() => null),
      ]);
      const cData = (constRes?.data as Record<string, unknown> | undefined) || {};
      const haltObj =
        cData.halt && typeof cData.halt === 'object' ? (cData.halt as Record<string, unknown>) : undefined;
      const estateObj =
        cData.estate && typeof cData.estate === 'object' ? (cData.estate as Record<string, unknown>) : undefined;
      setConstitution({
        halted: Boolean(cData.halted || cData.system_halted || haltObj?.halted),
        haltEventId:
          typeof cData.halt_event_id === 'string'
            ? cData.halt_event_id
            : typeof haltObj?.halt_event_id === 'string'
              ? haltObj.halt_event_id
              : typeof haltObj?.id === 'string'
                ? haltObj.id
                : undefined,
        challengeNonce:
          typeof cData.challenge_nonce === 'string'
            ? cData.challenge_nonce
            : typeof haltObj?.challenge_nonce === 'string'
              ? haltObj.challenge_nonce
              : undefined,
        haltReason:
          typeof cData.halt_reason === 'string'
            ? cData.halt_reason
            : typeof haltObj?.reason === 'string'
              ? haltObj.reason
              : undefined,
        estateEnabled: Boolean(cData.estate_enabled || estateObj?.enabled),
        estateStatus:
          typeof cData.estate_status === 'string'
            ? cData.estate_status
            : typeof estateObj?.status === 'string'
              ? estateObj.status
              : typeof estateObj?.state === 'string'
                ? estateObj.state
                : undefined,
        rawLines: constRes?.lines || [],
      });
      setTrustRows(parseTrustStatusRows(trustRes?.data));
      setGrants(parseDelegationGrants(grantsRes?.data));
      setReceipts(parseDelegationReceipts(receiptsRes?.data));
      setPrivacyStatus(privRes?.lines || []);
    } finally {
      setLoading(false);
    }
  }, [client]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const handleToggleHalt = async () => {
    setNotice(null);
    const halted = Boolean(constitution?.halted);
    setBusyAction(halted ? 'resume' : 'halt');
    try {
      if (halted) {
        if (!constitution?.haltEventId || !constitution?.challengeNonce) {
          setNotice({
            kind: 'danger',
            text: 'Missing halt challenge from station. Click Refresh to fetch the active halt challenge before resuming.',
          });
          return;
        }
        await client.executeUnlockedOperation(
          'constitution.resume',
          {
            challenge_nonce: constitution.challengeNonce,
            halt_event_id: constitution.haltEventId,
            reason: haltReason.trim() || 'owner_resumed',
          },
          { deviceId },
        );
        setNotice({ kind: 'success', text: 'System resumed from Emergency Halt.' });
      } else {
        await client.executeUnlockedOperation('constitution.halt', { reason: haltReason.trim() || 'owner_emergency_halt' }, { deviceId });
        setNotice({ kind: 'success', text: 'Emergency Halt activated. Autonomous actions are paused.' });
      }
      setHaltReason('');
      await loadAll();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to update Emergency Halt state.' });
    } finally {
      setBusyAction(null);
    }
  };

  const handleEstateCheckIn = async () => {
    setNotice(null);
    setBusyAction('estate');
    try {
      await client.executeUnlockedOperation('constitution.estate-checkin', {}, { deviceId });
      setNotice({ kind: 'success', text: 'Estate check-in recorded.' });
      await loadAll();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Estate check-in failed.' });
    } finally {
      setBusyAction(null);
    }
  };

  const handlePromoteTrust = async (row: TrustStatusRowView) => {
    if (!row.nextTargetLevel) return;
    setNotice(null);
    setBusyAction(`trust:${row.operationClass}`);
    try {
      await client.executeUnlockedOperation(
        'constitution.trust-promote',
        {
          operation_class: row.operationClass,
          target_level: row.nextTargetLevel,
          replay_passed: true,
        },
        { deviceId },
      );
      setNotice({ kind: 'success', text: `Evaluated promotion of ${row.operationClass} to ${row.nextTargetLevel}.` });
      await loadAll();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Trust promotion failed.' });
    } finally {
      setBusyAction(null);
    }
  };

  const handleRevokeGrant = async (grantId: string) => {
    setNotice(null);
    setBusyAction(`grant:${grantId}`);
    try {
      await client.executeUnlockedOperation('delegation.revoke', { grant_id: grantId }, { deviceId });
      setNotice({ kind: 'success', text: 'Delegation grant revoked.' });
      await loadAll();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to revoke delegation grant.' });
    } finally {
      setBusyAction(null);
    }
  };

  const handleTestScrub = async () => {
    const sample = scrubSample.trim();
    if (!sample) return;
    setNotice(null);
    setBusyAction('scrub');
    try {
      const res = await client.executeOperation('privacy.test-scrub', { input: { text: sample } });
      const data = (res.data as Record<string, unknown> | undefined) || {};
      const scrubbed =
        typeof data.scrubbed === 'string'
          ? data.scrubbed
          : typeof data.text === 'string'
            ? data.text
            : res.lines.join('\n') || 'No sensitive patterns detected.';
      setScrubResult(scrubbed);
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'PII scrub test failed.' });
    } finally {
      setBusyAction(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="fiduciary-privacy-panel">
      <div className="card">
        <div className="card-header">
          <div>
            <h2 className="card-title">Sovereign Safety &amp; Constitution</h2>
            <p className="card-subtitle">
              Emergency kill switch, trust ladder, estate check-in, delegation grants, and privacy redaction preview.
            </p>
          </div>
          <button type="button" className="btn btn-sm" onClick={() => void loadAll()} disabled={loading}>
            <RefreshIcon size={14} />
            <span>{loading ? 'Loading…' : 'Refresh'}</span>
          </button>
        </div>

        {notice && (
          <div className={`banner ${notice.kind === 'danger' ? 'banner-danger' : 'banner-success'}`} role="status">
            <span>{notice.text}</span>
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => setNotice(null)}>
              Dismiss
            </button>
          </div>
        )}

        <div className="grid-2">
          <div className="card card-compact">
            <div className="row-actions">
              {constitution?.halted ? <ShieldAlertIcon size={16} /> : <CheckCircleIcon size={16} />}
              <strong>{constitution?.halted ? 'System Halted' : 'Active & Guarded'}</strong>
            </div>
            <p className="field-hint" style={{ margin: 0 }}>
              {constitution?.halted
                ? constitution.haltReason || 'All autonomous tools and background tasks are suspended.'
                : 'Pause all autonomous tools, schedules, and delegations immediately if anything looks wrong.'}
            </p>
            <div className="row-actions">
              <input
                className="input input-sm"
                aria-label="Halt or resume reason"
                placeholder="Optional note (e.g., maintenance)"
                value={haltReason}
                onChange={(e) => setHaltReason(e.target.value)}
              />
              <button
                type="button"
                className={`btn btn-sm ${constitution?.halted ? 'btn-primary' : 'btn-danger'}`}
                disabled={busyAction !== null}
                onClick={() => void handleToggleHalt()}
                data-testid="constitution-halt-btn"
              >
                {constitution?.halted ? 'Resume System' : 'Emergency Halt'}
              </button>
            </div>
          </div>

          <div className="card card-compact">
            <div className="row-actions">
              <ShieldLockIcon size={16} />
              <strong>Trust Ladder &amp; Estate Check-In</strong>
            </div>
            <p className="field-hint" style={{ margin: 0 }}>
              {trustRows.length > 0
                ? `${trustRows.length} operation class(es) tracked`
                : 'No custom trust classes configured yet'}
              {constitution?.estateStatus ? ` · Estate: ${constitution.estateStatus}` : ''}
            </p>
            {trustRows.length > 0 && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                {trustRows.map((row) => (
                  <div
                    key={row.operationClass}
                    className="row-actions"
                    style={{ justifyContent: 'space-between', fontSize: 12.5 }}
                    data-testid={`trust-row-${row.operationClass}`}
                  >
                    <span>
                      <strong>{row.operationClass}</strong> · {row.effectiveLevel}
                    </span>
                    {row.nextTargetLevel && (
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={busyAction !== null}
                        onClick={() => void handlePromoteTrust(row)}
                      >
                        Promote to {row.nextTargetLevel}
                      </button>
                    )}
                  </div>
                ))}
              </div>
            )}
            <div className="row-actions">
              <button
                type="button"
                className="btn btn-sm"
                disabled={busyAction !== null}
                onClick={() => void handleEstateCheckIn()}
                data-testid="estate-checkin-btn"
              >
                Estate Check-In
              </button>
            </div>
          </div>
        </div>
      </div>

      <div className="card">
        <div className="card-header">
          <div>
            <h3 className="card-title">Delegation Grants &amp; Action Receipts</h3>
            <p className="card-subtitle">Active delegated scopes and cryptographic receipts of performed actions.</p>
          </div>
        </div>
        {grants.length === 0 ? (
          <p className="card-subtitle">No active delegation grants.</p>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
            {grants.map((grant) => (
              <div key={grant.id} className="card card-compact" data-testid={`delegation-grant-${grant.id}`}>
                <div className="card-header">
                  <div>
                    <strong>{grant.grantee}</strong>
                    {grant.scope && <div className="field-hint">{grant.scope}</div>}
                  </div>
                  <div className="row-actions">
                    <span className="badge">{grant.status}</span>
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      disabled={busyAction !== null}
                      onClick={() => void handleRevokeGrant(grant.id)}
                    >
                      Revoke
                    </button>
                  </div>
                </div>
              </div>
            ))}
          </div>
        )}
        {receipts.length > 0 && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginTop: 8 }}>
            <strong style={{ fontSize: 13 }}>Recent Action Receipts ({receipts.length})</strong>
            {receipts.slice(0, 8).map((r) => (
              <div key={r.id} className="row-actions" style={{ justifyContent: 'space-between', fontSize: 12.5 }}>
                <span>
                  <strong>{r.action}</strong> · {r.outcome}
                </span>
                <span className="field-hint">{r.createdAt}</span>
              </div>
            ))}
          </div>
        )}
      </div>

      <div className="card">
        <div className="card-header">
          <div>
            <h3 className="card-title">Privacy &amp; PII Scrub Tester</h3>
            <p className="card-subtitle">
              Test how Aura redacts personal details, account numbers, and secrets before sending prompts to cloud models.
            </p>
          </div>
        </div>
        {privacyStatus.length > 0 && (
          <div className="field-hint" style={{ fontSize: 12.5 }}>
            {privacyStatus.slice(0, 3).join(' · ')}
          </div>
        )}
        <div className="row-actions">
          <input
            className="input input-sm"
            aria-label="Sample text for PII scrub test"
            placeholder="Paste sample text (e.g., email, phone, API key) to preview redaction..."
            value={scrubSample}
            onChange={(e) => setScrubSample(e.target.value)}
            data-testid="pii-scrub-input"
          />
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={busyAction !== null || !scrubSample.trim()}
            onClick={() => void handleTestScrub()}
            data-testid="pii-scrub-btn"
          >
            Test Scrub
          </button>
        </div>
        {scrubResult !== null && (
          <div className="banner" role="note" data-testid="pii-scrub-result">
            <AlertTriangleIcon size={14} />
            <span style={{ whiteSpace: 'pre-wrap' }}>{scrubResult}</span>
          </div>
        )}
      </div>
    </div>
  );
}
