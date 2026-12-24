import { useEffect, useState } from 'react';
import type { FieldDiff } from '../api/types';
import { FingerprintIcon, ShieldLockIcon } from './Icons';
import { PhaseProgress } from './PhaseProgress';

export interface PasskeyModalProps {
  open: boolean;
  title: string;
  description: string;
  domainLabel?: string;
  reasons?: string[];
  diffs?: FieldDiff[];
  previewLines?: string[];
  confirmLabel?: string;
  secondaryConfirmLabel?: string;
  onConfirm: () => Promise<void>;
  onSecondaryConfirm?: () => Promise<void>;
  onCancel: () => void;
}

const REASON_PREFIXES = ['biometric_always:', 'sensitive_tier1_field:', 'guardrail_lowering:'] as const;

const REASON_LABELS: Record<string, string> = {
  'desktop.enabled': 'Enable Aura Astral',
  'desktop.live_node.enabled': 'Live screen control',
  'talk.realtime.vision_enabled': 'Live screen vision',
  'capabilities.enabled': 'Host capabilities',
  'channels.app.relay.enabled': 'Enable encrypted mobile relay',
  'channels.app.relay.url': 'Relay server address',
  'channels.app.relay.allowed_public_relay': 'Public relay setting',
  secret_write: 'Vault secret update',
  secret_delete: 'Vault secret removal',
  config_rollback: 'Configuration rollback',
  config_import: 'Configuration import',
  system_restart: 'Daemon restart',
  private_endpoint_probe: 'Local network endpoint check',
  custom_host_credential_probe: 'Custom host credential check',
};

function formatReasonLabel(raw: string): string {
  let stripped = raw.trim();
  for (const prefix of REASON_PREFIXES) {
    if (stripped.startsWith(prefix)) {
      stripped = stripped.slice(prefix.length);
      break;
    }
  }
  if (REASON_LABELS[stripped]) {
    return REASON_LABELS[stripped];
  }
  const humanized = stripped.replace(/[_.]/g, ' ').replace(/\s+/g, ' ').trim();
  if (!humanized) {
    return 'Protected setting';
  }
  return humanized.charAt(0).toUpperCase() + humanized.slice(1);
}

export function PasskeyModal({
  open,
  title,
  description,
  domainLabel = 'aura-config-apply-v1',
  reasons = [],
  diffs = [],
  previewLines = [],
  confirmLabel = 'Verify & Confirm',
  secondaryConfirmLabel,
  onConfirm,
  onSecondaryConfirm,
  onCancel,
}: PasskeyModalProps) {
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (open) {
      setError(null);
      setPhase(null);
    }
  }, [open]);

  if (!open) {
    return null;
  }

  const handleConfirm = async (fn: () => Promise<void>) => {
    setError(null);
    setPhase('Waiting for Passkey or biometric verification…');
    try {
      await fn();
      setPhase(null);
    } catch (err) {
      setPhase(null);
      setError(err instanceof Error ? err.message : 'Verification failed');
    }
  };

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-labelledby="passkey-modal-title"
      data-testid="trusted-passkey-modal"
    >
      <div className="modal-panel">
        <div className="trusted-chrome-tag">
          <ShieldLockIcon size={14} />
          <span>Confirm Change</span>
        </div>

        <div>
          <h2 id="passkey-modal-title" className="card-title">
            {title}
          </h2>
          <p className="card-subtitle">{description}</p>
        </div>

        {reasons.length > 0 && (
          <div className="row-actions" style={{ flexWrap: 'wrap' }}>
            {reasons.map((r) => (
              <span key={r} className="badge badge-warn">
                {formatReasonLabel(r)}
              </span>
            ))}
          </div>
        )}

        {(diffs.length > 0 || previewLines.length > 0) && (
          <details className="passkey-tech-details" data-testid="passkey-technical-details">
            <summary>
              Technical details ({diffs.length > 0 ? `${diffs.length} setting${diffs.length === 1 ? '' : 's'}` : `${previewLines.length} items`})
            </summary>
            <div className="field-hint mono" style={{ marginBottom: 6 }}>
              Domain: {domainLabel}
            </div>
            {previewLines.length > 0 && (
              <div className="diff-list">
                {previewLines.map((line, i) => (
                  <div key={`${i}-${line}`} className="mono" style={{ fontSize: 12.5 }}>
                    {line}
                  </div>
                ))}
              </div>
            )}
            {diffs.length > 0 && (
              <div className="diff-list">
                {diffs.map((d) => (
                  <div key={d.path} className="diff-row">
                    <div className="row-actions">
                      <code className="mono" style={{ fontWeight: 600 }}>
                        {d.path}
                      </code>
                      <span className="badge">{d.reload}</span>
                    </div>
                    <div className="mono" style={{ fontSize: 12.5, color: 'var(--ink-muted)' }}>
                      {JSON.stringify(d.before)} → {JSON.stringify(d.after)}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </details>
        )}

        {phase && <PhaseProgress label={phase} />}
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
          <button type="button" className="btn" onClick={onCancel} disabled={phase !== null}>
            Cancel
          </button>
          {secondaryConfirmLabel && onSecondaryConfirm && (
            <button
              type="button"
              className="btn"
              onClick={() => void handleConfirm(onSecondaryConfirm)}
              disabled={phase !== null}
            >
              <span>{secondaryConfirmLabel}</span>
            </button>
          )}
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => void handleConfirm(onConfirm)}
            disabled={phase !== null}
          >
            <FingerprintIcon size={18} />
            <span>{confirmLabel}</span>
          </button>
        </div>
      </div>
    </div>
  );
}
