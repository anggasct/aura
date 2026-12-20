import { useState } from 'react';
import type { ConfigDocumentResponse } from '../../api/types';
import { PhaseProgress } from '../../components/PhaseProgress';

interface BroadcastScreenProps {
  doc: ConfigDocumentResponse;
  onApplyPatch: (patch: Record<string, unknown>, reason: string) => Promise<boolean | void>;
}

export function BroadcastScreen({ doc, onApplyPatch }: BroadcastScreenProps) {
  const bcCfg = (doc.config.broadcast as Record<string, unknown> | undefined) || {};
  const quiet = (bcCfg.quiet_hours as Record<string, unknown> | undefined) || {};

  const [timezone, setTimezone] = useState(String(bcCfg.timezone || 'UTC'));
  const [quietEnabled, setQuietEnabled] = useState(Boolean(quiet.enabled));
  const [quietStart, setQuietStart] = useState(String(quiet.start || '22:00'));
  const [quietEnd, setQuietEnd] = useState(String(quiet.end || '07:00'));
  const [minDispatchGap, setMinDispatchGap] = useState(String(bcCfg.min_dispatch_gap || '5m'));
  const [maxDigestItems, setMaxDigestItems] = useState(String(bcCfg.max_digest_items ?? '10'));
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const handleSave = async () => {
    setError(null);
    setPhase('Validating → Applying quiet hours → Reloading broadcast policy');
    try {
      await onApplyPatch(
        {
          broadcast: {
            timezone: timezone.trim() || 'UTC',
            min_dispatch_gap: minDispatchGap.trim() || '5m',
            max_digest_items: Number(maxDigestItems) || 10,
            quiet_hours: {
              enabled: quietEnabled,
              start: quietStart,
              end: quietEnd,
            },
          },
        },
        'update broadcast and quiet hours',
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to save broadcast policy');
    } finally {
      setPhase(null);
    }
  };

  return (
    <div className="card">
      <div className="card-header">
        <div>
          <h1 className="card-title">Broadcast &amp; Quiet Hours</h1>
          <p className="card-subtitle">
            Hot-reloads timezone, quiet-hours delivery windows, and digest cadence via atomic snapshot swap.
          </p>
        </div>
        <span className="badge badge-global">Global Scope · Tier 1 Hot Reload</span>
      </div>

      {phase && <PhaseProgress label={phase} />}
      {error && (
        <div className="banner banner-danger" role="alert">
          <span>{error}</span>
        </div>
      )}

      <div className="grid-2">
        <div className="field">
          <label className="field-label" htmlFor="bc-timezone">
            IANA Timezone
          </label>
          <input
            id="bc-timezone"
            className="input mono"
            value={timezone}
            onChange={(e) => setTimezone(e.target.value)}
            placeholder="Asia/Jakarta"
          />
        </div>
        <div className="field">
          <label className="field-label" htmlFor="bc-dispatch-gap">
            Min Dispatch Gap (<code className="mono">min_dispatch_gap</code>)
          </label>
          <input
            id="bc-dispatch-gap"
            className="input mono"
            value={minDispatchGap}
            onChange={(e) => setMinDispatchGap(e.target.value)}
            placeholder="5m"
          />
        </div>
        <div className="field">
          <label className="field-label" htmlFor="bc-digest-items">
            Max Digest Items (<code className="mono">max_digest_items</code>)
          </label>
          <input
            id="bc-digest-items"
            type="number"
            className="input mono"
            value={maxDigestItems}
            onChange={(e) => setMaxDigestItems(e.target.value)}
          />
        </div>
      </div>

      <div className="toggle-row">
        <div>
          <strong>Quiet Hours</strong>
          <div className="field-hint">Defer non-urgent proactive notifications during rest windows.</div>
        </div>
        <button
          type="button"
          role="switch"
          aria-checked={quietEnabled}
          aria-label="Enable Quiet Hours"
          className="switch"
          onClick={() => setQuietEnabled((v) => !v)}
        >
          <span className="switch-thumb" />
        </button>
      </div>

      <div className="grid-2">
        <div className="field">
          <label className="field-label" htmlFor="bc-quiet-start">
            Quiet Start (HH:MM)
          </label>
          <input
            id="bc-quiet-start"
            className="input mono"
            value={quietStart}
            onChange={(e) => setQuietStart(e.target.value)}
            disabled={!quietEnabled}
          />
        </div>
        <div className="field">
          <label className="field-label" htmlFor="bc-quiet-end">
            Quiet End (HH:MM)
          </label>
          <input
            id="bc-quiet-end"
            className="input mono"
            value={quietEnd}
            onChange={(e) => setQuietEnd(e.target.value)}
            disabled={!quietEnabled}
          />
        </div>
      </div>

      <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
        <button type="button" className="btn btn-primary" onClick={() => void handleSave()} disabled={phase !== null}>
          Save Broadcast Policy
        </button>
      </div>
    </div>
  );
}
