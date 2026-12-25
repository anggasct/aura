import { useCallback, useEffect, useMemo, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  ApprovalCard,
  ApprovalResolveAction,
  ClarificationItem,
  HubFrame,
} from '../../api/types';
import {
  CheckCircleIcon,
  ClockBellIcon,
  InboxIcon,
  MessageSquareIcon,
  RefreshIcon,
} from '../../components/Icons';
import { TrustedApprovalOverlay } from '../../components/TrustedApprovalOverlay';
import { parseBroadcastItems, type BroadcastItemView } from '../ops/operationParsers';

export type InboxTabId = 'pending' | 'updates' | 'history';

export const INBOX_TABS: ReadonlyArray<{ id: InboxTabId; label: string }> = [
  { id: 'pending', label: 'Pending' },
  { id: 'updates', label: 'Updates' },
  { id: 'history', label: 'History' },
];

interface InboxScreenProps {
  client: AuraWorkspaceClient;
  initialTab?: InboxTabId;
  approvals: ApprovalCard[];
  clarifications: ClarificationItem[];
  settledApprovals?: ApprovalCard[];
  settledClarifications?: ClarificationItem[];
  latestBroadcastFrame?: HubFrame | null;
  onResolveApproval: (card: ApprovalCard, action: ApprovalResolveAction) => Promise<void>;
  onLoadFullArguments?: (card: ApprovalCard) => Promise<void>;
  onAnswerClarification: (item: ClarificationItem, freeText: string, selectedOption?: string) => Promise<void>;
  onContinueInChat?: (prompt: string) => void;
}

export function InboxScreen({
  client,
  initialTab = 'pending',
  approvals,
  clarifications,
  settledApprovals: externalSettledApprovals = [],
  settledClarifications: externalSettledClarifications = [],
  latestBroadcastFrame,
  onResolveApproval,
  onLoadFullArguments,
  onAnswerClarification,
  onContinueInChat,
}: InboxScreenProps) {
  const [tab, setTab] = useState<InboxTabId>(initialTab);
  const [updates, setUpdates] = useState<BroadcastItemView[]>([]);
  const [loadingUpdates, setLoadingUpdates] = useState(false);
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);

  useEffect(() => {
    setTab(initialTab);
  }, [initialTab]);

  const pendingApprovals = useMemo(
    () => approvals.filter((card) => !card.state || card.state === 'pending'),
    [approvals],
  );
  const settledApprovals = useMemo(() => {
    const map = new Map<string, ApprovalCard>();
    for (const card of [...externalSettledApprovals, ...approvals.filter((c) => Boolean(c.state && c.state !== 'pending'))]) {
      map.set(card.token_id, card);
    }
    return Array.from(map.values());
  }, [approvals, externalSettledApprovals]);
  const openClarifications = useMemo(
    () => clarifications.filter((item) => !item.state || item.state === 'pending'),
    [clarifications],
  );
  const resolvedClarifications = useMemo(() => {
    const map = new Map<string, ClarificationItem>();
    for (const item of [...externalSettledClarifications, ...clarifications.filter((c) => Boolean(c.state && c.state !== 'pending'))]) {
      map.set(item.token_id, item);
    }
    return Array.from(map.values());
  }, [clarifications, externalSettledClarifications]);

  const pendingCount = pendingApprovals.length + openClarifications.length;
  const historyCount = settledApprovals.length + resolvedClarifications.length;

  const refreshUpdates = useCallback(async () => {
    setLoadingUpdates(true);
    try {
      const res = await client.executeOperation('broadcast.status', { input: { show_content: true } });
      setUpdates(parseBroadcastItems(res.data));
    } catch (err) {
      setNotice({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Unable to load broadcast updates.',
      });
    } finally {
      setLoadingUpdates(false);
    }
  }, [client]);

  useEffect(() => {
    if (tab === 'updates') {
      void refreshUpdates();
    }
  }, [tab, refreshUpdates]);

  useEffect(() => {
    if (latestBroadcastFrame && tab === 'updates') {
      void refreshUpdates();
    }
  }, [latestBroadcastFrame, tab, refreshUpdates]);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }} data-testid="inbox-screen">
      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Inbox</h1>
            <p className="card-subtitle">
              Approvals and questions waiting for your decision, proactive updates, and recent decision history.
            </p>
          </div>
          <div className="row-actions">
            {tab === 'updates' && (
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => void refreshUpdates()}
                disabled={loadingUpdates}
              >
                <RefreshIcon size={14} />
                <span>{loadingUpdates ? 'Refreshing…' : 'Refresh'}</span>
              </button>
            )}
          </div>
        </div>

        <div className="segmented" role="tablist" aria-label="Inbox sections">
          {INBOX_TABS.map((t) => {
            const count =
              t.id === 'pending' ? pendingCount : t.id === 'updates' ? updates.length : historyCount;
            return (
              <button
                key={t.id}
                type="button"
                role="tab"
                className="segmented-btn"
                aria-selected={tab === t.id}
                onClick={() => setTab(t.id)}
                data-testid={`inbox-tab-${t.id}`}
              >
                {t.label}
                {count > 0 ? ` (${count})` : ''}
              </button>
            );
          })}
        </div>
      </div>

      {notice && (
        <div className={`banner ${notice.kind === 'danger' ? 'banner-danger' : 'banner-success'}`} role="status">
          <span>{notice.text}</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setNotice(null)}>
            Dismiss
          </button>
        </div>
      )}

      {tab === 'pending' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="inbox-pending-panel">
          {pendingCount === 0 ? (
            <div className="card" style={{ alignItems: 'center', textAlign: 'center', padding: '32px 24px' }}>
              <InboxIcon size={28} />
              <h2 className="card-title">All caught up</h2>
              <p className="card-subtitle">
                No approvals or questions are waiting right now. Sensitive actions and agent clarifications appear here.
              </p>
            </div>
          ) : (
            <TrustedApprovalOverlay
              approvals={pendingApprovals}
              clarifications={openClarifications}
              onResolveApproval={onResolveApproval}
              onLoadFullArguments={onLoadFullArguments}
              onAnswerClarification={onAnswerClarification}
            />
          )}
        </div>
      )}

      {tab === 'updates' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }} data-testid="inbox-updates-panel">
          {loadingUpdates && updates.length === 0 ? (
            <div className="card">
              <p className="card-subtitle">Loading proactive updates…</p>
            </div>
          ) : updates.length === 0 ? (
            <div className="card" style={{ alignItems: 'center', textAlign: 'center', padding: '32px 24px' }}>
              <ClockBellIcon size={28} />
              <h2 className="card-title">No updates yet</h2>
              <p className="card-subtitle">
                Scheduled briefs, background run digests, and proactive alerts will appear here.
              </p>
            </div>
          ) : (
            updates.map((item) => (
              <div key={item.id} className="card card-compact" data-testid={`broadcast-item-${item.id}`}>
                <div className="card-header">
                  <div className="row-actions">
                    <strong>{item.producer || 'Aura Update'}</strong>
                    <span className={`badge ${item.priority === 'urgent' ? 'badge-danger' : 'badge-accent'}`}>
                      {item.priority}
                    </span>
                    {item.tainted && <span className="badge badge-warn">External content</span>}
                  </div>
                  <span className="field-hint">{item.age || item.createdAt || item.state}</span>
                </div>
                <p style={{ margin: 0, fontSize: 13.5, lineHeight: 1.55 }}>
                  {item.text || 'Update delivered.'}
                </p>
                {onContinueInChat && (
                  <div className="row-actions">
                    <button
                      type="button"
                      className="btn btn-sm"
                      onClick={() =>
                        onContinueInChat(
                          `Follow up on this update from ${item.producer || 'Aura'}:\n${item.text}`,
                        )
                      }
                      data-testid={`broadcast-continue-${item.id}`}
                    >
                      <MessageSquareIcon size={14} />
                      <span>Continue in Chat</span>
                    </button>
                  </div>
                )}
              </div>
            ))
          )}
        </div>
      )}

      {tab === 'history' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }} data-testid="inbox-history-panel">
          {historyCount === 0 ? (
            <div className="card" style={{ alignItems: 'center', textAlign: 'center', padding: '32px 24px' }}>
              <CheckCircleIcon size={28} />
              <h2 className="card-title">No settled decisions yet</h2>
              <p className="card-subtitle">
                Approved, denied, and answered items from this session appear here for review.
              </p>
            </div>
          ) : (
            <>
              {settledApprovals.map((card) => (
                <div key={card.token_id} className="card card-compact" data-testid={`history-approval-${card.token_id}`}>
                  <div className="card-header">
                    <strong>{card.ask?.title || card.tool_name || 'Action approval'}</strong>
                    <span
                      className={`badge ${
                        card.state === 'approved' ? 'badge-success' : card.state === 'denied' ? 'badge-danger' : ''
                      }`}
                    >
                      {card.state}
                    </span>
                  </div>
                  <p className="card-subtitle">{card.ask?.detail || card.card_text}</p>
                </div>
              ))}
              {resolvedClarifications.map((item) => {
                const q = item.questions?.[item.current_index] || item.questions?.[0];
                return (
                  <div key={item.token_id} className="card card-compact" data-testid={`history-clarification-${item.token_id}`}>
                    <div className="card-header">
                      <strong>{q?.prompt || q?.question || 'Clarification'}</strong>
                      <span className="badge badge-success">{item.state || 'answered'}</span>
                    </div>
                    {q?.context && <p className="card-subtitle">{q.context}</p>}
                  </div>
                );
              })}
            </>
          )}
        </div>
      )}
    </div>
  );
}
