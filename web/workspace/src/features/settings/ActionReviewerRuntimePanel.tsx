import { useCallback, useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import { RefreshIcon, ShieldLockIcon } from '../../components/Icons';
import {
  parseReviewerDecisions,
  parseReviewerRules,
  parseReviewerSuggestions,
  type ReviewerDecisionView,
  type ReviewerRuleView,
  type ReviewerSuggestionView,
} from '../ops/operationParsers';

interface ActionReviewerRuntimePanelProps {
  client: AuraWorkspaceClient;
  deviceId?: string;
}

type ReviewerSubTab = 'rules' | 'suggestions' | 'decisions' | 'digest';

export function ActionReviewerRuntimePanel({ client, deviceId }: ActionReviewerRuntimePanelProps) {
  const [subTab, setSubTab] = useState<ReviewerSubTab>('rules');
  const [paused, setPaused] = useState(false);
  const [rules, setRules] = useState<ReviewerRuleView[]>([]);
  const [suggestions, setSuggestions] = useState<ReviewerSuggestionView[]>([]);
  const [decisions, setDecisions] = useState<ReviewerDecisionView[]>([]);
  const [digestLines, setDigestLines] = useState<string[]>([]);
  const [loading, setLoading] = useState(true);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);

  const loadAll = useCallback(async () => {
    setLoading(true);
    try {
      const [statusRes, rulesRes, sugRes, decRes, digRes] = await Promise.all([
        client.executeOperation('reviewer.status', { input: {} }).catch(() => null),
        client.executeOperation('reviewer.rule.list', { input: {} }).catch(() => null),
        client.executeOperation('reviewer.suggestions', { input: {} }).catch(() => null),
        client.executeOperation('reviewer.decisions', { input: {} }).catch(() => null),
        client.executeOperation('reviewer.digest.show', { input: {} }).catch(() => null),
      ]);
      const stData = statusRes?.data as { paused?: boolean } | undefined;
      if (typeof stData?.paused === 'boolean') {
        setPaused(stData.paused);
      }
      setRules(parseReviewerRules(rulesRes?.data));
      setSuggestions(parseReviewerSuggestions(sugRes?.data));
      setDecisions(parseReviewerDecisions(decRes?.data));
      const digData = (digRes?.data as Record<string, unknown> | undefined) || {};
      const digestText = typeof digData.text === 'string' && digData.text.trim() ? digData.text.trim().split('\n') : [];
      setDigestLines(digestText.length > 0 ? digestText : digRes?.lines || []);
    } finally {
      setLoading(false);
    }
  }, [client]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const handlePause = async () => {
    setNotice(null);
    setBusyKey('pause');
    try {
      const res = await client.pauseReviewer();
      setPaused(res.paused);
      setNotice({ kind: 'success', text: 'Action Reviewer paused.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to pause Action Reviewer.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleResume = async () => {
    setNotice(null);
    setBusyKey('resume');
    try {
      const ch = await client.challengeReviewerResume();
      const proof = await client.bridge.signUnlockChallenge({
        domain: 'reviewer_resume',
        nonce: ch.nonce,
        deviceId: ch.device_id || deviceId || '',
      });
      const res = await client.resumeReviewer(proof);
      setPaused(res.paused);
      setNotice({ kind: 'success', text: 'Action Reviewer resumed.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to resume Action Reviewer.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleRevokeRule = async (rule: ReviewerRuleView) => {
    setNotice(null);
    setBusyKey(`rule:${rule.id}`);
    try {
      await client.undoReviewerRule(rule.id, 'owner_revoked_from_settings');
      setNotice({ kind: 'success', text: `Revoked reviewer rule "${rule.name}".` });
      await loadAll();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to revoke rule.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleDismissSuggestion = async (item: ReviewerSuggestionView) => {
    setNotice(null);
    setBusyKey(`sug:${item.id}`);
    try {
      await client.executeOperation('reviewer.suggestion.dismiss', { input: { id: item.id } });
      setNotice({ kind: 'success', text: `Dismissed suggestion "${item.title}".` });
      await loadAll();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to dismiss suggestion.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleSendDigest = async () => {
    setNotice(null);
    setBusyKey('digest-send');
    try {
      await client.executeOperation('reviewer.digest.send', { input: {} });
      setNotice({ kind: 'success', text: 'Action Reviewer digest sent.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to send digest.' });
    } finally {
      setBusyKey(null);
    }
  };

  return (
    <div className="card" data-testid="action-reviewer-runtime-panel">
      <div className="card-header">
        <div>
          <h2 className="card-title">Action Reviewer Runtime</h2>
          <p className="card-subtitle">
            Pause or resume live safety checks, revoke standing rules in one click, and inspect reviewer decisions.
          </p>
        </div>
        <div className="row-actions">
          <span className={`badge ${paused ? 'badge-warn' : 'badge-success'}`}>
            <ShieldLockIcon size={12} /> {paused ? 'Paused' : 'Active'}
          </span>
          {!paused ? (
            <button
              type="button"
              className="btn btn-danger btn-sm"
              disabled={busyKey !== null}
              onClick={() => void handlePause()}
              data-testid="reviewer-pause-btn"
            >
              Pause Reviewer
            </button>
          ) : (
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={busyKey !== null}
              onClick={() => void handleResume()}
              data-testid="reviewer-resume-btn"
            >
              Resume Reviewer
            </button>
          )}
          <button type="button" className="btn btn-sm" onClick={() => void loadAll()} disabled={loading}>
            <RefreshIcon size={14} />
            <span>Refresh</span>
          </button>
        </div>
      </div>

      <div className="segmented" role="tablist" aria-label="Action reviewer tabs">
        <button type="button" role="tab" className="segmented-btn" aria-selected={subTab === 'rules'} onClick={() => setSubTab('rules')}>
          Rules ({rules.length})
        </button>
        <button type="button" role="tab" className="segmented-btn" aria-selected={subTab === 'suggestions'} onClick={() => setSubTab('suggestions')}>
          Suggestions ({suggestions.length})
        </button>
        <button type="button" role="tab" className="segmented-btn" aria-selected={subTab === 'decisions'} onClick={() => setSubTab('decisions')}>
          Decisions ({decisions.length})
        </button>
        <button type="button" role="tab" className="segmented-btn" aria-selected={subTab === 'digest'} onClick={() => setSubTab('digest')}>
          Digest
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

      {subTab === 'rules' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          {rules.length === 0 ? (
            <p className="card-subtitle">No standing Action Reviewer rules configured yet.</p>
          ) : (
            rules.map((rule) => (
              <div key={rule.id} className="card card-compact" data-testid={`reviewer-rule-${rule.id}`}>
                <div className="card-header">
                  <div>
                    <strong>{rule.name}</strong>
                    {rule.description && <div className="field-hint">{rule.description}</div>}
                  </div>
                  <div className="row-actions">
                    <span className="badge">{rule.effect}</span>
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      disabled={busyKey !== null}
                      onClick={() => void handleRevokeRule(rule)}
                    >
                      Revoke Rule
                    </button>
                  </div>
                </div>
              </div>
            ))
          )}
        </div>
      )}

      {subTab === 'suggestions' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          {suggestions.length === 0 ? (
            <p className="card-subtitle">No pending rule suggestions from the Action Reviewer.</p>
          ) : (
            suggestions.map((sug) => (
              <div key={sug.id} className="card card-compact" data-testid={`reviewer-suggestion-${sug.id}`}>
                <div className="card-header">
                  <div>
                    <strong>{sug.title}</strong>
                    {sug.summary && <div className="field-hint">{sug.summary}</div>}
                  </div>
                  <div className="row-actions">
                    <span className="badge">{sug.effect}</span>
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={busyKey !== null}
                      onClick={() => void handleDismissSuggestion(sug)}
                    >
                      Dismiss
                    </button>
                  </div>
                </div>
              </div>
            ))
          )}
        </div>
      )}

      {subTab === 'decisions' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
          {decisions.length === 0 ? (
            <p className="card-subtitle">No recent Action Reviewer decisions recorded yet.</p>
          ) : (
            decisions.slice(0, 20).map((dec) => (
              <div key={dec.id} className="card card-compact">
                <div className="card-header">
                  <div>
                    <strong>{dec.toolName}</strong>
                    {dec.reason && <div className="field-hint">{dec.reason}</div>}
                  </div>
                  <span className="badge">{dec.verdict}</span>
                </div>
              </div>
            ))
          )}
        </div>
      )}

      {subTab === 'digest' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          <div className="row-actions">
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={busyKey !== null}
              onClick={() => void handleSendDigest()}
            >
              Send Digest Now
            </button>
          </div>
          {digestLines.length === 0 ? (
            <p className="card-subtitle">No Action Reviewer digest entries ready yet.</p>
          ) : (
            <div className="card card-compact">
              {digestLines.map((line, i) => (
                <div key={i} style={{ fontSize: 13 }}>
                  {line}
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
