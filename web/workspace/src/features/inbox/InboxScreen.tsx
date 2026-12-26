import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  InboxDoneSummary,
  InboxItem,
  InboxStandingRule,
  ReviewerDecisionRow,
} from '../../api/types';

function humanizeDecisionTool(rawName?: string): string {
  const cleaned = (rawName || '').trim();
  if (!cleaned) return 'Safety decision';
  const known: Record<string, string> = {
    'files.read': 'Read file',
    'files.write': 'Write file',
    'files.edit': 'Edit file',
    multi_edit: 'Edit multiple files',
    exec: 'Run command',
    shell_exec: 'Run command',
    code_execute: 'Run code',
    browser_navigate: 'Open webpage',
    'email.send': 'Send email',
  };
  if (known[cleaned]) return known[cleaned];
  const stripped = cleaned.replace(/^(?:mcp|plugin)_[a-z0-9]+_/i, '');
  const words = stripped.split(/[_\-./]+/).filter(Boolean);
  if (words.length === 0) return 'Safety decision';
  return words.map((w, i) => (i === 0 ? w.charAt(0).toUpperCase() + w.slice(1) : w)).join(' ');
}

function formatReviewerVerdict(verdict?: string): string {
  switch ((verdict || '').toLowerCase()) {
    case 'approve':
      return 'Allowed';
    case 'escalate':
      return 'Asked you';
    case 'deny':
      return 'Blocked';
    case 'advisory':
      return 'Flagged';
    case 'error_fallback':
      return 'Checked manually';
    default:
      return 'Checked';
  }
}

interface BroadcastUpdateRow {
  id: string;
  title?: string;
  body?: string;
  summary?: string;
  created_at: string;
}
import {
  Button,
  EmptyState,
  ListRow,
  LoadError,
  Skeleton,
  ViewTabs,
} from '../../components/ui';
import { AuraApiError } from '../../platform/bridge';
import { InboxItemCard } from './InboxItemCard';
import './InboxScreen.css';

export type InboxTabId = 'needs_you' | 'updates' | 'done';

export const INBOX_TABS: ReadonlyArray<{ id: InboxTabId; label: string }> = [
  { id: 'needs_you', label: 'Needs you' },
  { id: 'updates', label: 'Updates' },
  { id: 'done', label: 'Done' },
];

export interface RewindPreviewState {
  item: InboxItem;
  sessionId: string;
  checkpointId: string;
  previewDigest?: string;
  requestDigest?: string;
  unlockChallenge?: {
    nonce: string;
    device_id: string;
    expires_at: string;
    webauthn_options?: import('../../api/types').WebAuthnRequestOptions;
  };
  webauthnOptions?: import('../../api/types').WebAuthnRequestOptions;
  unlockRequired?: boolean;
  added: string[];
  modified: string[];
  deleted: string[];
  diffStat?: string;
  loading: boolean;
  confirming: boolean;
  blockedReason?: string;
  staleMessage?: string;
  error?: string;
}

export interface RewindUndoState {
  sessionId: string;
  safetyCheckpointId: string;
  restoredCount: number;
  deletedCount: number;
  busy?: boolean;
  error?: string;
}

export interface InboxScreenProps {
  client: AuraWorkspaceClient;
  activeTab: InboxTabId;
  onSelectTab: (tab: InboxTabId) => void;
  singleItem?: { kind: string; id: string } | null;
  onBackToInbox?: () => void;
  deviceId?: string;
  disconnected?: boolean;
  liveNeedsCount?: number;
  externalDecidedElsewhere?: Record<string, string>;
  fallbackItems?: InboxItem[];
  onCountsChanged?: (needs: number, updatesUnseen?: number) => void;
  onStartChat?: () => void;
  onOpenSession?: (sessionId: string) => void;
  onOpenAutomation?: (jobId: string) => void;
  onContinueInChat?: (prompt: string) => void;
}

export function InboxScreen({
  client,
  activeTab,
  onSelectTab,
  singleItem = null,
  onBackToInbox,
  deviceId,
  disconnected = false,
  liveNeedsCount,
  externalDecidedElsewhere,
  fallbackItems,
  onCountsChanged,
  onStartChat,
  onOpenSession,
  onOpenAutomation,
  onContinueInChat,
}: InboxScreenProps) {
  const [needsItems, setNeedsItems] = useState<InboxItem[]>([]);
  const [usesFallback, setUsesFallback] = useState(false);
  const [needsTotal, setNeedsTotal] = useState(0);
  const [needsCursor, setNeedsCursor] = useState<string | undefined>(undefined);
  const [needsLoading, setNeedsLoading] = useState(false);
  const [needsError, setNeedsError] = useState<string | null>(null);
  const [noPermission, setNoPermission] = useState(false);
  const [unavailableSources, setUnavailableSources] = useState<string[]>([]);
  const [expandedIds, setExpandedIds] = useState<Record<string, boolean>>({});
  const [decidedElsewhere, setDecidedElsewhere] = useState<Record<string, string>>({});

  const [doneItems, setDoneItems] = useState<InboxItem[]>([]);
  const [doneCursor, setDoneCursor] = useState<string | undefined>(undefined);
  const [doneSummary, setDoneSummary] = useState<InboxDoneSummary | null>(null);
  const [doneLoading, setDoneLoading] = useState(false);
  const [doneError, setDoneError] = useState<string | null>(null);
  const [revokingRuleId, setRevokingRuleId] = useState<string | null>(null);
  const [reviewerDecisions, setReviewerDecisions] = useState<ReviewerDecisionRow[] | null>(null);
  const [reviewerLoading, setReviewerLoading] = useState(false);

  const [rewindPreview, setRewindPreview] = useState<RewindPreviewState | null>(null);
  const [rewindUndo, setRewindUndo] = useState<RewindUndoState | null>(null);

  const [singleLoaded, setSingleLoaded] = useState<{ item: InboxItem; settled: boolean } | null>(
    null,
  );
  const [singleLoading, setSingleLoading] = useState(false);
  const [singleError, setSingleError] = useState<string | null>(null);

  const [broadcastItems, setBroadcastItems] = useState<BroadcastUpdateRow[]>([]);
  const [broadcastLoading, setBroadcastLoading] = useState(false);
  const [broadcastError, setBroadcastError] = useState<string | null>(null);

  const [liveAnnouncement, setLiveAnnouncement] = useState('');
  const itemHeadingRefs = useRef<Record<string, HTMLHeadingElement | null>>({});
  const emptyHeadingRef = useRef<HTMLDivElement | null>(null);
  const pendingFocusIndexRef = useRef<number | null>(null);
  const prevNeedsRef = useRef<number | null>(null);

  const mergedDecidedElsewhere = useMemo(
    () => ({ ...(externalDecidedElsewhere || {}), ...decidedElsewhere }),
    [externalDecidedElsewhere, decidedElsewhere],
  );

  const loadNeeds = useCallback(
    async (cursor?: string) => {
      setNeedsLoading(true);
      if (!cursor) {
        setNeedsError(null);
        setNoPermission(false);
      }
      try {
        const res = await client.getInbox({ view: 'needs', cursor, limit: 50 });
        if (typeof res?.view !== 'string' && !Array.isArray(res?.items) && fallbackItems) {
          setUsesFallback(true);
          setNeedsItems(fallbackItems);
          setNeedsTotal(fallbackItems.length);
          setNeedsCursor(undefined);
          return;
        }
        setUsesFallback(false);
        setNeedsItems((prev) => (cursor ? [...prev, ...(res.items || [])] : res.items || []));
        setNeedsTotal(res.needs ?? 0);
        setNeedsCursor(res.next_cursor || undefined);
        setUnavailableSources(res.unavailable || []);
        onCountsChanged?.(res.needs ?? 0, res.updates_unseen ?? 0);
      } catch (err) {
        if (err instanceof AuraApiError && err.status === 403 && err.code === 'capability_denied') {
          setNoPermission(true);
        } else {
          setNeedsError(err instanceof Error ? err.message : 'Could not load your inbox.');
        }
      } finally {
        setNeedsLoading(false);
      }
    },
    [client, onCountsChanged, fallbackItems],
  );

  useEffect(() => {
    if (usesFallback && fallbackItems) {
      setNeedsItems(fallbackItems);
      setNeedsTotal(fallbackItems.length);
    }
  }, [usesFallback, fallbackItems]);

  const loadDone = useCallback(
    async (cursor?: string) => {
      setDoneLoading(true);
      if (!cursor) setDoneError(null);
      try {
        const res = await client.getInbox({ view: 'done', cursor, limit: 50 });
        setDoneItems((prev) => (cursor ? [...prev, ...(res.items || [])] : res.items || []));
        setDoneCursor(res.next_cursor || undefined);
        if (res.done_summary) setDoneSummary(res.done_summary);
        setUnavailableSources(res.unavailable || []);
        onCountsChanged?.(res.needs ?? 0, res.updates_unseen ?? 0);
      } catch (err) {
        if (err instanceof AuraApiError && err.status === 403 && err.code === 'capability_denied') {
          setNoPermission(true);
        } else {
          setDoneError(err instanceof Error ? err.message : 'Could not load completed items.');
        }
      } finally {
        setDoneLoading(false);
      }
    },
    [client, onCountsChanged, fallbackItems],
  );

  useEffect(() => {
    if (usesFallback && fallbackItems) {
      setNeedsItems(fallbackItems);
      setNeedsTotal(fallbackItems.length);
    }
  }, [usesFallback, fallbackItems]);

  const loadUpdates = useCallback(async () => {
    setBroadcastLoading(true);
    setBroadcastError(null);
    try {
      const res = await client.executeOperation('broadcast.status', {
        input: { show_content: true },
      });
      const data = (res.data || {}) as {
        items?: BroadcastUpdateRow[];
        rows?: Array<{
          id?: string;
          producer?: string;
          priority?: string;
          state?: string;
          content?: string;
          age?: string;
          created_at?: string;
        }>;
      };
      if (Array.isArray(data.items)) {
        setBroadcastItems(data.items);
      } else if (Array.isArray(data.rows)) {
        setBroadcastItems(
          data.rows.map((r, idx) => {
            let text = r.content || '';
            if (text.trim().startsWith('{')) {
              try {
                const parsed = JSON.parse(text) as { text?: string; summary?: string };
                text = parsed.text || parsed.summary || text;
              } catch {
              }
            }
            return {
              id: r.id || `bc-${idx}`,
              title: r.producer || 'Update',
              body: text,
              summary: text,
              created_at: r.age || r.created_at || '',
            };
          }),
        );
      } else {
        setBroadcastItems([]);
      }
    } catch (err) {
      setBroadcastError(err instanceof Error ? err.message : 'Could not load updates.');
    } finally {
      setBroadcastLoading(false);
    }
  }, [client]);

  const loadSingleItem = useCallback(
    async (kind: string, id: string) => {
      setSingleLoading(true);
      setSingleError(null);
      try {
        const res = await client.getInboxItem(kind, id);
        setSingleLoaded({ item: res.item, settled: res.settled });
      } catch (err) {
        if (err instanceof AuraApiError && err.status === 404) {
          setSingleError('This request is no longer in your inbox.');
        } else {
          setSingleError(err instanceof Error ? err.message : 'Could not load that request.');
        }
      } finally {
        setSingleLoading(false);
      }
    },
    [client],
  );

  useEffect(() => {
    if (singleItem) {
      void loadSingleItem(singleItem.kind, singleItem.id);
      return;
    }
    if (activeTab === 'needs_you') {
      void loadNeeds();
    } else if (activeTab === 'done') {
      void loadDone();
    } else if (activeTab === 'updates') {
      void loadUpdates();
    }
  }, [activeTab, singleItem, loadNeeds, loadDone, loadUpdates, loadSingleItem]);

  useEffect(() => {
    if (typeof liveNeedsCount === 'number' && !singleItem && activeTab === 'needs_you') {
      if (prevNeedsRef.current !== null && prevNeedsRef.current !== liveNeedsCount) {
        void loadNeeds();
      }
      setNeedsTotal(liveNeedsCount);
    }
  }, [liveNeedsCount, activeTab, singleItem, loadNeeds]);

  useEffect(() => {
    const count = activeTab === 'needs_you' ? needsTotal : needsItems.length;
    if (prevNeedsRef.current === null) {
      prevNeedsRef.current = count;
      return;
    }
    if (prevNeedsRef.current !== count) {
      prevNeedsRef.current = count;
      if (count === 0) {
        setLiveAnnouncement('Nothing needs you');
      } else if (count === 1) {
        setLiveAnnouncement('1 item needs you');
      } else {
        setLiveAnnouncement(`${count} items need you`);
      }
    }
  }, [needsTotal, needsItems.length, activeTab]);

  useEffect(() => {
    const targetIdx = pendingFocusIndexRef.current;
    if (targetIdx === null) return;
    if (needsItems.length === 0) {
      pendingFocusIndexRef.current = null;
      emptyHeadingRef.current?.focus();
      return;
    }
    const next = needsItems[Math.min(targetIdx, needsItems.length - 1)];
    if (!next) {
      pendingFocusIndexRef.current = null;
      return;
    }
    const key = `${next.kind}:${next.id}`;
    const targetEl = itemHeadingRefs.current[key];
    if (targetEl) {
      pendingFocusIndexRef.current = null;
      targetEl.focus();
    } else {
      setExpandedIds((prev) => (prev[key] ? prev : { ...prev, [key]: true }));
    }
  }, [needsItems, expandedIds]);

  const handleResolvedItem = useCallback(
    (item: InboxItem, index: number, elsewhereMsg?: string) => {
      const key = `${item.kind}:${item.id}`;
      if (elsewhereMsg) {
        setDecidedElsewhere((prev) => ({ ...prev, [key]: elsewhereMsg }));
        window.setTimeout(() => {
          setNeedsItems((prev) => prev.filter((x) => `${x.kind}:${x.id}` !== key));
          setDecidedElsewhere((prev) => {
            const next = { ...prev };
            delete next[key];
            return next;
          });
        }, 4000);
        return;
      }
      pendingFocusIndexRef.current = index;
      setNeedsItems((prev) => {
        const remaining = prev.filter((x) => `${x.kind}:${x.id}` !== key);
        const nextItem = remaining[Math.min(index, Math.max(0, remaining.length - 1))];
        if (nextItem) {
          const nextKey = `${nextItem.kind}:${nextItem.id}`;
          setExpandedIds((exp) => (exp[nextKey] ? exp : { ...exp, [nextKey]: true }));
        }
        return remaining;
      });
      setNeedsTotal((prev) => {
        const next = Math.max(0, prev - 1);
        onCountsChanged?.(next);
        return next;
      });
    },
    [onCountsChanged],
  );

  async function revokeStandingRule(rule: InboxStandingRule) {
    setRevokingRuleId(rule.id);
    try {
      if (rule.kind === 'exec_allow_rule') {
        await client.executeOperation('exec.allow-revoke', {
          input: { target: rule.pattern || rule.rule },
        });
      } else {
        await client.executeOperation('grants.revoke', { input: { id: rule.id } });
      }
      setDoneSummary((prev) =>
        prev
          ? {
              ...prev,
              standing_rules: prev.standing_rules.filter((r) => r.id !== rule.id),
            }
          : prev,
      );
    } finally {
      setRevokingRuleId(null);
    }
  }

  async function toggleReviewerDecisions() {
    if (reviewerDecisions !== null) {
      setReviewerDecisions(null);
      return;
    }
    setReviewerLoading(true);
    try {
      const res = await client.executeOperation('reviewer.decisions', { input: { limit: 25 } });
      const data = (res.data || {}) as { rows?: ReviewerDecisionRow[] };
      setReviewerDecisions(Array.isArray(data.rows) ? data.rows : []);
    } finally {
      setReviewerLoading(false);
    }
  }

  async function startRewind(item: InboxItem) {
    const rw = item.rewind;
    if (!rw) return;
    setRewindUndo(null);
    setRewindPreview({
      item,
      sessionId: rw.session_id,
      checkpointId: rw.checkpoint_id,
      added: [],
      modified: [],
      deleted: [],
      loading: true,
      confirming: false,
    });
    try {
      const [dryRes, prev] = await Promise.all([
        client.executeOperation('sessions.rewind', {
          input: {
            session: rw.session_id,
            target: rw.checkpoint_id,
            mode: 'workspace',
            dry_run: true,
          },
        }),
        client.previewOperation(
          'sessions.rewind',
          { session: rw.session_id, target: rw.checkpoint_id, mode: 'workspace' },
          rw.session_id,
        ),
      ]);
      const data = (dryRes.data || {}) as {
        workspace_diff?: {
          added?: string[];
          modified?: string[];
          deleted?: string[];
          diff_stat?: string;
        };
      };
      const diff = data.workspace_diff || {};
      setRewindPreview((curr) =>
        curr
          ? {
              ...curr,
              loading: false,
              previewDigest: prev.preview_digest,
              requestDigest: prev.request_digest,
              unlockChallenge: prev.unlock_challenge,
              webauthnOptions: prev.webauthn_options,
              unlockRequired: prev.unlock_required,
              added: diff.added || [],
              modified: diff.modified || [],
              deleted: diff.deleted || [],
              diffStat: diff.diff_stat,
            }
          : null,
      );
    } catch (err) {
      setRewindPreview((curr) =>
        curr
          ? {
              ...curr,
              loading: false,
              error: err instanceof Error ? err.message : 'Could not inspect file changes.',
            }
          : null,
      );
    }
  }

  async function confirmRewind() {
    if (!rewindPreview) return;
    setRewindPreview((curr) =>
      curr
        ? { ...curr, confirming: true, blockedReason: undefined, staleMessage: undefined, error: undefined }
        : null,
    );
    try {
      const input = {
        session: rewindPreview.sessionId,
        target: rewindPreview.checkpointId,
        mode: 'workspace',
      };
      let unlockProof: import('../../api/types').UnlockProof | undefined;
      if (rewindPreview.unlockRequired !== false && rewindPreview.previewDigest && rewindPreview.requestDigest) {
        const challenge =
          rewindPreview.unlockChallenge ||
          (await client.challengeOperation(
            'sessions.rewind',
            rewindPreview.requestDigest,
            rewindPreview.previewDigest,
          ));
        unlockProof = await client.bridge.signUnlockChallenge({
          domain: 'operation',
          nonce: challenge.nonce,
          deviceId: challenge.device_id || deviceId || '',
          operationId: 'sessions.rewind',
          requestDigest: rewindPreview.requestDigest,
          previewDigest: rewindPreview.previewDigest,
          webauthnOptions: challenge.webauthn_options || rewindPreview.webauthnOptions,
        });
      }
      const res = await client.executeOperation('sessions.rewind', {
        input,
        session_id: rewindPreview.sessionId,
        preview_digest: rewindPreview.previewDigest,
        ...(unlockProof ? { unlock_proof: unlockProof } : {}),
      });
      const data = (res.data || {}) as {
        session_id?: string;
        safety_checkpoint_id?: string;
        restored_files?: string[];
        deleted_files?: string[];
      };
      setRewindPreview(null);
      if (data.safety_checkpoint_id) {
        setRewindUndo({
          sessionId: data.session_id || rewindPreview.sessionId,
          safetyCheckpointId: data.safety_checkpoint_id,
          restoredCount: data.restored_files?.length || 0,
          deletedCount: data.deleted_files?.length || 0,
        });
      }
      await loadDone();
    } catch (err) {
      if (err instanceof AuraApiError && err.status === 409 && err.code === 'rewind_conflict') {
        setRewindPreview((curr) =>
          curr
            ? {
                ...curr,
                confirming: false,
                blockedReason: 'Finish or stop the current run before going back.',
              }
            : null,
        );
        return;
      }
      if (err instanceof AuraApiError && err.status === 409 && err.code === 'preview_stale') {
        const [dryRes, prev] = await Promise.all([
          client
            .executeOperation('sessions.rewind', {
              input: {
                session: rewindPreview.sessionId,
                target: rewindPreview.checkpointId,
                mode: 'workspace',
                dry_run: true,
              },
            })
            .catch(() => null),
          client
            .previewOperation(
              'sessions.rewind',
              {
                session: rewindPreview.sessionId,
                target: rewindPreview.checkpointId,
                mode: 'workspace',
              },
              rewindPreview.sessionId,
            )
            .catch(() => null),
        ]);
        const diff = ((dryRes?.data || {}) as {
          workspace_diff?: { added?: string[]; modified?: string[]; deleted?: string[]; diff_stat?: string };
        }).workspace_diff;
        setRewindPreview((curr) =>
          curr
            ? {
                ...curr,
                confirming: false,
                previewDigest: prev?.preview_digest || curr.previewDigest,
                requestDigest: prev?.request_digest || curr.requestDigest,
                unlockChallenge: prev?.unlock_challenge || curr.unlockChallenge,
                webauthnOptions: prev?.webauthn_options || curr.webauthnOptions,
                added: diff?.added || curr.added,
                modified: diff?.modified || curr.modified,
                deleted: diff?.deleted || curr.deleted,
                diffStat: diff?.diff_stat || curr.diffStat,
                staleMessage: 'Files changed since you checked — review the new list before continuing.',
              }
            : null,
        );
        return;
      }
      setRewindPreview((curr) =>
        curr
          ? {
              ...curr,
              confirming: false,
              error: err instanceof Error ? err.message : 'Could not go back to that state.',
            }
          : null,
      );
    }
  }

  async function runUndoRewind() {
    if (!rewindUndo) return;
    setRewindUndo((curr) => (curr ? { ...curr, busy: true, error: undefined } : null));
    try {
      await client.executeUnlockedOperation(
        'sessions.rewind',
        {
          session: rewindUndo.sessionId,
          target: rewindUndo.safetyCheckpointId,
          mode: 'workspace',
        },
        { sessionId: rewindUndo.sessionId, deviceId },
      );
      setRewindUndo(null);
      await loadDone();
    } catch (err) {
      setRewindUndo((curr) =>
        curr
          ? {
              ...curr,
              busy: false,
              error: err instanceof Error ? err.message : 'Could not undo.',
            }
          : null,
      );
    }
  }

  const tabs = useMemo(
    () =>
      INBOX_TABS.map((t) => ({
        id: t.id,
        label: t.label,
        badge: t.id === 'needs_you' && needsTotal > 0 ? needsTotal : undefined,
      })),
    [needsTotal],
  );

  return (
    <div className="inbox-shell" data-testid="inbox-screen">
      <div className="inbox-sr-only" aria-live="polite" role="status">
        {liveAnnouncement}
      </div>

      <header className="inbox-header">
        <div className="inbox-header-top">
          <h1 className="inbox-title">Inbox</h1>
          {singleItem && onBackToInbox && (
            <Button variant="ghost" size="sm" onClick={onBackToInbox}>
              Back to Inbox
            </Button>
          )}
        </div>
        {!singleItem && (
          <ViewTabs
            tabs={tabs}
            activeId={activeTab}
            onChange={(id) => onSelectTab(id as InboxTabId)}
            ariaLabel="Inbox views"
            testId="inbox-tabs"
          />
        )}
      </header>

      {disconnected && (
        <div className="inbox-banner inbox-banner-warn" role="status" data-testid="inbox-disconnected">
          Disconnected — waiting to reconnect. Decisions are paused until Aura reconnects.
        </div>
      )}

      {unavailableSources.length > 0 && (
        <div className="inbox-banner inbox-banner-warn" role="status" data-testid="inbox-unavailable">
          Some items could not be checked right now ({unavailableSources.join(', ')}).
        </div>
      )}

      {rewindUndo && (
        <div className="inbox-banner inbox-banner-success" role="status" data-testid="inbox-rewind-undo">
          <span>
            Went back cleanly ({rewindUndo.restoredCount} restored, {rewindUndo.deletedCount} removed).
            {rewindUndo.error ? ` ${rewindUndo.error}` : ''}
          </span>
          <Button variant="line" size="sm" disabled={rewindUndo.busy} onClick={runUndoRewind}>
            {rewindUndo.busy ? 'Undoing...' : 'Undo'}
          </Button>
        </div>
      )}

      {rewindPreview && (
        <section className="inbox-card inbox-card-problem" data-testid="inbox-rewind-preview">
          <div className="inbox-card-header">
            <h2 className="inbox-card-title">Go back to before &ldquo;{rewindPreview.item.title}&rdquo;</h2>
          </div>
          {rewindPreview.loading && <Skeleton rows={2} />}
          {rewindPreview.blockedReason && (
            <div className="inbox-banner inbox-banner-warn" role="alert">
              {rewindPreview.blockedReason}
            </div>
          )}
          {rewindPreview.staleMessage && (
            <div className="inbox-banner inbox-banner-warn" role="alert">
              {rewindPreview.staleMessage}
            </div>
          )}
          {rewindPreview.error && (
            <div className="inbox-banner inbox-banner-danger" role="alert">
              {rewindPreview.error}
            </div>
          )}
          {!rewindPreview.loading && (
            <div className="inbox-card-body">
              <p className="inbox-card-summary">
                This restores your workspace files to how they were right before that turn.
              </p>
              <ul className="inbox-diff-list">
                {rewindPreview.modified.map((f) => (
                  <li key={`m-${f}`}>Restore previous version: {f}</li>
                ))}
                {rewindPreview.added.map((f) => (
                  <li key={`a-${f}`}>Remove file created since then: {f}</li>
                ))}
                {rewindPreview.deleted.map((f) => (
                  <li key={`d-${f}`}>Restore deleted file: {f}</li>
                ))}
                {rewindPreview.modified.length === 0 &&
                  rewindPreview.added.length === 0 &&
                  rewindPreview.deleted.length === 0 && <li>No workspace file changes — chat history only.</li>}
              </ul>
              <div className="inbox-actions">
                <Button
                  variant="solid"
                  size="sm"
                  disabled={rewindPreview.confirming}
                  onClick={confirmRewind}
                >
                  {rewindPreview.confirming ? 'Going back...' : 'Confirm go back'}
                </Button>
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={rewindPreview.confirming}
                  onClick={() => setRewindPreview(null)}
                >
                  Cancel
                </Button>
              </div>
            </div>
          )}
        </section>
      )}

      {singleItem ? (
        <section className="inbox-section">
          {singleLoading && <Skeleton rows={2} />}
          {!singleLoading && singleError && (
            <LoadError
              title="Request unavailable"
              description={singleError}
              onRetry={() => loadSingleItem(singleItem.kind, singleItem.id)}
            />
          )}
          {!singleLoading && !singleError && singleLoaded && (
            <InboxItemCard
              item={singleLoaded.item}
              client={client}
              deviceId={deviceId}
              disconnected={disconnected}
              settled={singleLoaded.settled}
              onResolved={() => {
                void loadSingleItem(singleItem.kind, singleItem.id);
              }}
              onOpenSession={onOpenSession}
              onOpenAutomation={onOpenAutomation}
              onStartRewind={startRewind}
            />
          )}
        </section>
      ) : activeTab === 'needs_you' ? (
        <section className="inbox-section" data-testid="inbox-needs-you-panel">
          {noPermission ? (
            <EmptyState
              title="This device isn't allowed to approve requests"
              description="Pair this device with approval permission or use a trusted device."
            />
          ) : needsLoading && needsItems.length === 0 ? (
            <Skeleton rows={3} />
          ) : needsError ? (
            <LoadError
              title="Could not load your inbox"
              description={needsError}
              onRetry={() => loadNeeds()}
            />
          ) : needsItems.length === 0 ? (
            <div ref={emptyHeadingRef} tabIndex={-1}>
              <EmptyState
                title="Nothing needs you"
                description="All caught up. When Aura needs a hand or finishes a routine, it shows up here."
                action={onStartChat ? { label: 'Chat with Aura', onClick: onStartChat } : undefined}
              />
            </div>
          ) : (
            <div className="inbox-list">
              {needsItems.map((item, idx) => {
                const key = `${item.kind}:${item.id}`;
                const expanded = idx === 0 || Boolean(expandedIds[key]);
                return (
                  <div key={key}>
                    {!expanded ? (
                      <div className="inbox-card">
                        <button
                          type="button"
                          className="inbox-compact-toggle"
                          aria-expanded="false"
                          onClick={() => setExpandedIds((prev) => ({ ...prev, [key]: true }))}
                        >
                          <span>
                            <strong>{item.title}</strong>
                            {item.summary ? ` — ${item.summary}` : ''}
                          </span>
                          <span className="inbox-chip">Open</span>
                        </button>
                      </div>
                    ) : (
                      <InboxItemCard
                        item={item}
                        client={client}
                        deviceId={deviceId}
                        disconnected={disconnected}
                        decidedElsewhereText={mergedDecidedElsewhere[key]}
                        onResolved={(it, msg) => handleResolvedItem(it, idx, msg)}
                        onOpenSession={onOpenSession}
                        onOpenAutomation={onOpenAutomation}
                        headingRef={(el) => {
                          itemHeadingRefs.current[key] = el;
                        }}
                      />
                    )}
                  </div>
                );
              })}
              {needsCursor && (
                <div className="inbox-actions">
                  <Button
                    variant="line"
                    size="sm"
                    disabled={needsLoading}
                    onClick={() => loadNeeds(needsCursor)}
                  >
                    {needsLoading ? 'Loading...' : 'Load more'}
                  </Button>
                </div>
              )}
            </div>
          )}
        </section>
      ) : activeTab === 'updates' ? (
        <section className="inbox-section" data-testid="inbox-updates-panel">
          {broadcastLoading && broadcastItems.length === 0 ? (
            <Skeleton rows={3} />
          ) : broadcastError ? (
            <LoadError
              title="Could not load updates"
              description={broadcastError}
              onRetry={loadUpdates}
            />
          ) : broadcastItems.length === 0 ? (
            <EmptyState
              title="No updates yet"
              description="Updates from schedules, background goals, and routines appear here."
            />
          ) : (
            <div className="inbox-list">
              {broadcastItems.map((b) => (
                <div key={b.id} className="inbox-card">
                  <div className="inbox-card-header">
                    <h3 className="inbox-card-title">{b.title || b.summary || 'Update'}</h3>
                    <span className="inbox-chip">{b.created_at}</span>
                  </div>
                  {(b.body || b.summary) && (
                    <p className="inbox-card-summary">{b.body || b.summary}</p>
                  )}
                  {onContinueInChat && (
                    <div className="inbox-actions">
                      <Button
                        variant="ghost"
                        size="sm"
                        testId={`broadcast-continue-${b.id}`}
                        onClick={() => onContinueInChat(b.body || b.summary || b.title || '')}
                      >
                        Continue in chat
                      </Button>
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}
        </section>
      ) : (
        <section className="inbox-section" data-testid="inbox-done-panel">
          {doneLoading && doneItems.length === 0 && !doneSummary ? (
            <Skeleton rows={3} />
          ) : doneError ? (
            <LoadError
              title="Could not load completed items"
              description={doneError}
              onRetry={() => loadDone()}
            />
          ) : (
            <>
              {doneSummary && doneSummary.standing_rules.length > 0 && (
                <div className="inbox-section" data-testid="inbox-standing-rules">
                  <h2 className="inbox-section-title">Standing permissions</h2>
                  {doneSummary.standing_rules.map((rule) => (
                    <ListRow
                      key={`${rule.kind}-${rule.id}`}
                      title={rule.label}
                      meta={rule.expires_at ? `Ends ${new Date(rule.expires_at).toLocaleDateString()}` : 'Active'}
                      action={
                        rule.revocable ? (
                          <Button
                            variant="line"
                            size="sm"
                            disabled={revokingRuleId === rule.id}
                            onClick={() => void revokeStandingRule(rule)}
                          >
                            {revokingRuleId === rule.id ? 'Stopping...' : 'Stop allowing'}
                          </Button>
                        ) : undefined
                      }
                    />
                  ))}
                </div>
              )}

              {doneSummary && (
                <div className="inbox-banner" data-testid="inbox-reviewer-summary">
                  <span>
                    Aura&apos;s safety check handled {doneSummary.reviewer_decisions_30d} small{' '}
                    {doneSummary.reviewer_decisions_30d === 1 ? 'decision' : 'decisions'} in the last 30 days.
                  </span>
                  <Button
                    variant="ghost"
                    size="sm"
                    disabled={reviewerLoading}
                    onClick={toggleReviewerDecisions}
                  >
                    {reviewerLoading ? 'Loading...' : reviewerDecisions ? 'Hide' : 'Show those'}
                  </Button>
                </div>
              )}

              {reviewerDecisions && (
                <div className="inbox-card" data-testid="inbox-reviewer-decisions">
                  {reviewerDecisions.length === 0 ? (
                    <p className="inbox-card-note">No automatic safety check decisions recorded yet.</p>
                  ) : (
                    reviewerDecisions.map((d, i) => (
                      <ListRow
                        key={d.id || String(i)}
                        title={humanizeDecisionTool(d.tool_name)}
                        meta={[
                          formatReviewerVerdict(d.verdict),
                          d.created_at ? d.created_at.slice(0, 10) : '',
                        ]
                          .filter(Boolean)
                          .join(' · ')}
                      />
                    ))
                  )}
                </div>
              )}

              {doneItems.length === 0 ? (
                <EmptyState
                  title="Nothing finished in the last 30 days"
                  description="Decisions you make, answers you send, and checks you mark appear here for 30 days."
                />
              ) : (
                <div className="inbox-list">
                  {doneItems.map((item) => (
                    <InboxItemCard
                      key={`${item.kind}:${item.id}`}
                      item={item}
                      client={client}
                      deviceId={deviceId}
                      disconnected={disconnected}
                      settled
                      onResolved={() => {}}
                      onOpenSession={onOpenSession}
                      onStartRewind={startRewind}
                    />
                  ))}
                  {doneCursor && (
                    <div className="inbox-actions">
                      <Button
                        variant="line"
                        size="sm"
                        disabled={doneLoading}
                        onClick={() => loadDone(doneCursor)}
                      >
                        {doneLoading ? 'Loading...' : 'Load more'}
                      </Button>
                    </div>
                  )}
                </div>
              )}
            </>
          )}
        </section>
      )}
    </div>
  );
}
