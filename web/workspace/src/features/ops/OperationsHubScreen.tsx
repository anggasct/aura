import { useCallback, useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  ApprovalCard,
  ClarificationItem,
  ClientErrorBreadcrumb,
  ClientErrorDetailResponse,
  ClientErrorGroupView,
  ClientErrorsListResponse,
  ClientErrorStatus,
  HubFrame,
  NodeTarget,
  WebMeResponse,
} from '../../api/types';
import {
  AlertTriangleIcon,
  CheckCircleIcon,
  ClockBellIcon,
  FingerprintIcon,
  HeartPulseIcon,
  InboxIcon,
  MessageSquareIcon,
  RefreshIcon,
  ServerNodeIcon,
  ShieldAlertIcon,
  TrashIcon,
  XIcon,
} from '../../components/Icons';
import { PasskeyModal } from '../../components/PasskeyModal';
import { TrustedApprovalOverlay } from '../../components/TrustedApprovalOverlay';

export type OpsTab = 'inbox' | 'nodes' | 'health' | 'reviewer' | 'schedules' | 'goals' | 'panic';

interface OperationsHubScreenProps {
  client: AuraWorkspaceClient;
  me: WebMeResponse;
  initialTab?: OpsTab;
  approvals: ApprovalCard[];
  clarifications: ClarificationItem[];
  nodeTargets?: NodeTarget[];
  activeSessionId: string;
  latestDiagnosticsFrame?: HubFrame | null;
  onResolveApproval: (
    card: ApprovalCard,
    action: 'approve' | 'deny' | 'allow_standing' | 'allow_scoped',
  ) => Promise<void>;
  onAnswerClarification: (item: ClarificationItem, freeText: string, selectedOption?: string) => Promise<void>;
  onDesktopPanic: (sessionId: string) => Promise<void>;
  onChatOnNode?: (node: NodeTarget) => void;
  onTargetsUpdated?: (targets: NodeTarget[]) => void;
  onOpenNodesSettings?: () => void;
}

function parseBreadcrumbs(event: {
  breadcrumbs?: ClientErrorBreadcrumb[];
  breadcrumbs_json?: string;
}): ClientErrorBreadcrumb[] {
  if (Array.isArray(event.breadcrumbs)) return event.breadcrumbs;
  if (event.breadcrumbs_json) {
    try {
      const parsed = JSON.parse(event.breadcrumbs_json);
      if (Array.isArray(parsed)) return parsed as ClientErrorBreadcrumb[];
    } catch {
      return [];
    }
  }
  return [];
}

function isComputeNodeTarget(node: NodeTarget): boolean {
  const platform = (node.os_platform || '').trim().toLowerCase();
  if (platform === 'web') {
    return false;
  }
  const role = (node.device_role || '').trim().toLowerCase();
  return role !== 'companion';
}

export function OperationsHubScreen({
  client,
  me,
  initialTab = 'inbox',
  approvals,
  clarifications,
  nodeTargets,
  activeSessionId,
  latestDiagnosticsFrame,
  onResolveApproval,
  onAnswerClarification,
  onDesktopPanic,
  onChatOnNode,
  onTargetsUpdated,
  onOpenNodesSettings,
}: OperationsHubScreenProps) {
  const [tab, setTab] = useState<OpsTab>(initialTab);
  const [reviewerPaused, setReviewerPaused] = useState(false);
  const [undoRuleId, setUndoRuleId] = useState('');
  const [schedulesLines, setSchedulesLines] = useState<string[]>([]);
  const [goalsLines, setGoalsLines] = useState<string[]>([]);
  const [targets, setTargets] = useState<NodeTarget[]>(() => (nodeTargets || []).filter(isComputeNodeTarget));
  const [loadingNodes, setLoadingNodes] = useState(false);
  const [busyNodeId, setBusyNodeId] = useState<string | null>(null);
  const [resumeTarget, setResumeTarget] = useState<NodeTarget | null>(null);
  const [panicSessionId, setPanicSessionId] = useState(() =>
    activeSessionId && !activeSessionId.includes('/') ? activeSessionId : 'desktop_active',
  );
  const [diagData, setDiagData] = useState<ClientErrorsListResponse | null>(null);
  const [diagLoading, setDiagLoading] = useState(false);
  const [diagStatusFilter, setDiagStatusFilter] = useState<'open' | 'resolved' | 'ignored' | 'all'>('open');
  const [diagPlatformFilter, setDiagPlatformFilter] = useState<string>('all');
  const [diagSeverityFilter, setDiagSeverityFilter] = useState<string>('all');
  const [selectedDiagDetail, setSelectedDiagDetail] = useState<ClientErrorDetailResponse | null>(null);
  const [diagDetailLoading, setDiagDetailLoading] = useState(false);
  const [diagBusyId, setDiagBusyId] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);

  useEffect(() => {
    setTab(initialTab);
  }, [initialTab]);

  useEffect(() => {
    if (nodeTargets) {
      setTargets(nodeTargets.filter(isComputeNodeTarget));
    }
  }, [nodeTargets]);

  const refreshNodes = useCallback(async () => {
    setLoadingNodes(true);
    try {
      const list = (await client.listNodeTargets()).filter(isComputeNodeTarget);
      setTargets(list);
      onTargetsUpdated?.(list);
    } catch {
      setTargets((prev) => prev);
    } finally {
      setLoadingNodes(false);
    }
  }, [client, onTargetsUpdated]);

  const refreshReviewerStatus = useCallback(async () => {
    try {
      const res = await client.executeOperation('reviewer.status', { input: {} });
      const data = res.data as { paused?: boolean } | undefined;
      if (typeof data?.paused === 'boolean') {
        setReviewerPaused(data.paused);
      }
    } catch {
      return;
    }
  }, [client]);

  const refreshDiagnostics = useCallback(async () => {
    setDiagLoading(true);
    try {
      const res = await client.listClientErrors({
        status: diagStatusFilter,
        platform: diagPlatformFilter !== 'all' ? diagPlatformFilter : undefined,
        severity: diagSeverityFilter !== 'all' ? diagSeverityFilter : undefined,
        limit: 50,
      });
      setDiagData(res);
    } catch (err) {
      setNotice({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to load health and diagnostics',
      });
    } finally {
      setDiagLoading(false);
    }
  }, [client, diagStatusFilter, diagPlatformFilter, diagSeverityFilter]);

  useEffect(() => {
    void refreshReviewerStatus();
  }, [refreshReviewerStatus]);

  useEffect(() => {
    if (tab === 'reviewer') {
      void refreshReviewerStatus();
    } else if (tab === 'health') {
      void refreshDiagnostics();
    } else if (tab === 'schedules') {
      void Promise.all([
        client.executeOperation('cron.list', { input: {} }).catch(() => ({ lines: [] })),
        client.executeOperation('workflow.runs', { input: {} }).catch(() => ({ lines: [] })),
      ]).then(([cronRes, wfRes]) => {
        setSchedulesLines([...(cronRes.lines || []), ...(wfRes.lines || [])]);
      });
    } else if (tab === 'goals') {
      void client
        .executeOperation('goals.list', { input: {} })
        .then((res) => setGoalsLines(res.lines || []))
        .catch(() => setGoalsLines([]));
    } else if (tab === 'nodes') {
      void refreshNodes();
    }
  }, [client, tab, refreshNodes, refreshReviewerStatus, refreshDiagnostics]);

  useEffect(() => {
    if (latestDiagnosticsFrame && tab === 'health') {
      void refreshDiagnostics();
    }
  }, [latestDiagnosticsFrame, tab, refreshDiagnostics]);

  const handleInspectDiagGroup = async (group: ClientErrorGroupView) => {
    setDiagDetailLoading(true);
    setNotice(null);
    try {
      const detail = await client.getClientErrorDetail(group.id);
      setSelectedDiagDetail(detail);
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to load error group detail' });
    } finally {
      setDiagDetailLoading(false);
    }
  };

  const handleUpdateDiagStatus = async (groupId: string, status: ClientErrorStatus) => {
    setDiagBusyId(groupId);
    setNotice(null);
    try {
      const res = await client.updateClientErrorStatus(groupId, status);
      setNotice({ kind: 'success', text: `Marked error group as ${status}.` });
      if (selectedDiagDetail?.group.id === groupId) {
        setSelectedDiagDetail({ ...selectedDiagDetail, group: res.group });
      }
      await refreshDiagnostics();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to update error status' });
    } finally {
      setDiagBusyId(null);
    }
  };

  const handlePromoteDiagToLimitation = async (groupId: string) => {
    setDiagBusyId(groupId);
    setNotice(null);
    try {
      const res = await client.promoteClientErrorToLimitation(groupId);
      setNotice({ kind: 'success', text: `Promoted to Limitation Journal (${res.limitation_entry_id}).` });
      if (selectedDiagDetail?.group.id === groupId) {
        setSelectedDiagDetail({ ...selectedDiagDetail, group: res.group });
      }
      await refreshDiagnostics();
    } catch (err) {
      setNotice({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to promote error to Limitation Journal',
      });
    } finally {
      setDiagBusyId(null);
    }
  };

  const handleDeleteDiagGroup = async (groupId: string) => {
    setDiagBusyId(groupId);
    setNotice(null);
    try {
      await client.deleteClientError(groupId);
      if (selectedDiagDetail?.group.id === groupId) {
        setSelectedDiagDetail(null);
      }
      setNotice({ kind: 'success', text: 'Deleted client error group.' });
      await refreshDiagnostics();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to delete error group' });
    } finally {
      setDiagBusyId(null);
    }
  };

  const handlePauseReviewer = async () => {
    setNotice(null);
    try {
      const res = await client.pauseReviewer();
      setReviewerPaused(res.paused);
      setNotice({ kind: 'success', text: 'Action Reviewer paused.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to pause reviewer' });
    }
  };

  const handleResumeReviewer = async () => {
    setNotice(null);
    try {
      const ch = await client.challengeReviewerResume();
      const proof = await client.bridge.signUnlockChallenge({
        domain: 'reviewer_resume',
        nonce: ch.nonce,
        deviceId: ch.device_id || me.device_id,
      });
      const res = await client.resumeReviewer(proof);
      setReviewerPaused(res.paused);
      setNotice({ kind: 'success', text: 'Action Reviewer resumed.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to resume reviewer' });
    }
  };

  const handleUndoRule = async () => {
    if (!undoRuleId.trim()) return;
    setNotice(null);
    try {
      await client.undoReviewerRule(undoRuleId.trim(), 'operator_revoked_from_ops_hub');
      setUndoRuleId('');
      setNotice({ kind: 'success', text: 'Reviewer rule revoked.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to undo reviewer rule' });
    }
  };

  const handleNodePanic = async (node: NodeTarget) => {
    setNotice(null);
    setBusyNodeId(node.device_id);
    try {
      await client.panicNode(node.device_id, 'operator_panic_halt');
      const next = targets.map((t) =>
        t.device_id === node.device_id ? { ...t, panic_halted: true } : t,
      );
      setTargets(next);
      onTargetsUpdated?.(next);
      setNotice({ kind: 'success', text: `Panic Halt dispatched to ${node.name}.` });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Node panic halt failed' });
    } finally {
      setBusyNodeId(null);
    }
  };

  const handleConfirmResumeNode = async () => {
    if (!resumeTarget) return;
    const node = resumeTarget;
    setNotice(null);
    const preview = await client.previewOperation('nodes.resume', { device_id: node.device_id });
    const challenge =
      preview.unlock_challenge ||
      (await client.challengeOperation('nodes.resume', preview.request_digest, preview.preview_digest));
    const proof = await client.bridge.signUnlockChallenge({
      domain: 'operation',
      nonce: challenge.nonce,
      deviceId: challenge.device_id || me.device_id,
      operationId: 'nodes.resume',
      requestDigest: preview.request_digest,
      previewDigest: preview.preview_digest,
      webauthnOptions: challenge.webauthn_options || preview.webauthn_options,
    });
    await client.resumeNode(node.device_id, {
      request_digest: preview.request_digest,
      preview_digest: preview.preview_digest,
      unlock_proof: proof,
    });
    const next = targets.map((t) =>
      t.device_id === node.device_id ? { ...t, panic_halted: false } : t,
    );
    setTargets(next);
    onTargetsUpdated?.(next);
    setResumeTarget(null);
    setNotice({ kind: 'success', text: `Resumed remote execution on ${node.name}.` });
  };

  const resolveValidDesktopSessionId = (): string | null => {
    const trimmed = panicSessionId.trim();
    if (!trimmed || trimmed.includes('/')) {
      setNotice({
        kind: 'danger',
        text: 'Enter a valid desktop session ID (must be non-empty and must not contain "/").',
      });
      return null;
    }
    return trimmed;
  };

  const handlePanic = async () => {
    setNotice(null);
    const targetId = resolveValidDesktopSessionId();
    if (!targetId) return;
    try {
      await onDesktopPanic(targetId);
      setNotice({ kind: 'success', text: 'Emergency Panic Abort dispatched.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Panic abort failed' });
    }
  };

  const handlePauseDesktopSession = async () => {
    setNotice(null);
    const targetId = resolveValidDesktopSessionId();
    if (!targetId) return;
    try {
      await client.pauseDesktopSession(targetId);
      setNotice({ kind: 'success', text: `Desktop session ${targetId} paused.` });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to pause desktop session' });
    }
  };

  const handleResumeDesktopSession = async () => {
    setNotice(null);
    const targetId = resolveValidDesktopSessionId();
    if (!targetId) return;
    try {
      await client.resumeDesktopSession(targetId);
      setNotice({ kind: 'success', text: `Desktop session ${targetId} resumed.` });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to resume desktop session' });
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="operations-hub">
      <div className="card-header">
        <div>
          <h1 className="card-title">Operations Hub</h1>
          <p className="card-subtitle">
            Live operational controls: Approvals &amp; Clarifications Inbox, Active Nodes, Action Reviewer, Schedules
            &amp; Workflows, Goals, and Desktop Panic Controls.
          </p>
        </div>
      </div>

      <nav className="settings-tabs" aria-label="Operations Hub tabs">
        {(
          [
            { id: 'inbox', label: `Inbox (${approvals.length + clarifications.length})` },
            { id: 'nodes', label: `Active Nodes (${targets.filter((t) => t.online && !t.panic_halted).length})` },
            {
              id: 'health',
              label:
                diagData && diagData.summary.open_groups > 0
                  ? `Health & Diagnostics (${diagData.summary.open_groups})`
                  : 'Health & Diagnostics',
            },
            { id: 'reviewer', label: 'Action Reviewer' },
            { id: 'schedules', label: 'Schedules & Workflows' },
            { id: 'goals', label: 'Goals' },
            { id: 'panic', label: 'Desktop Panic' },
          ] as const
        ).map((item) => (
          <button
            key={item.id}
            type="button"
            className={`btn btn-sm ${tab === item.id ? 'btn-primary' : ''}`}
            aria-current={tab === item.id ? 'page' : undefined}
            onClick={() => setTab(item.id)}
          >
            {item.label}
          </button>
        ))}
      </nav>

      {notice && (
        <div className={`banner ${notice.kind === 'success' ? 'banner-success' : 'banner-danger'}`} role="status">
          <span>{notice.text}</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setNotice(null)}>
            Dismiss
          </button>
        </div>
      )}

      {tab === 'inbox' && (
        <div className="card" data-testid="ops-inbox-tab">
          <div className="row-actions">
            <InboxIcon size={16} />
            <h2 className="card-title">Approvals &amp; Clarifications Inbox</h2>
          </div>
          {approvals.length === 0 && clarifications.length === 0 ? (
            <p className="card-subtitle">All caught up — no pending approvals or clarifications.</p>
          ) : (
            <TrustedApprovalOverlay
              approvals={approvals}
              clarifications={clarifications}
              onResolveApproval={onResolveApproval}
              onAnswerClarification={onAnswerClarification}
            />
          )}
        </div>
      )}

      {tab === 'nodes' && (
        <div className="card" data-testid="ops-nodes-tab">
          <div className="card-header">
            <div>
              <h2 className="card-title">Active Nodes</h2>
              <p className="card-subtitle">
                Live remote execution targets connected over outbound tunnels. Jump into chat on any node or trigger a
                zero-friction Panic Halt.
              </p>
            </div>
            <div className="row-actions">
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => void refreshNodes()}
                disabled={loadingNodes}
              >
                <RefreshIcon size={14} />
                <span>Refresh</span>
              </button>
              {onOpenNodesSettings && (
                <button type="button" className="btn btn-sm" onClick={onOpenNodesSettings}>
                  Manage in Settings
                </button>
              )}
            </div>
          </div>

          {targets.length === 0 ? (
            <p className="card-subtitle">
              No active remote nodes connected yet. Pair a machine under Settings → Devices &amp; Nodes.
            </p>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              {targets.map((node) => {
                const avail = node.panic_halted ? 'halted' : node.online ? 'online' : 'offline';
                const enabledWorkspaces = (node.workspaces || []).filter((w) => w.owner_enabled);
                return (
                  <div
                    key={node.device_id}
                    className="card card-compact"
                    data-testid={`active-node-card-${node.device_id}`}
                  >
                    <div className="card-header">
                      <div className="row-actions">
                        <span
                          className={`status-dot ${
                            avail === 'online' ? 'online' : avail === 'halted' ? 'danger' : ''
                          }`}
                        />
                        <ServerNodeIcon size={15} />
                        <strong>{node.name}</strong>
                        <span className="badge badge-node mono">{node.device_role}</span>
                        <span
                          className={`badge mono ${
                            node.sandbox_posture === 'linux_landlock' ? 'badge-success' : 'badge-warn'
                          }`}
                        >
                          {node.sandbox_posture}
                        </span>
                      </div>

                      <div className="row-actions">
                        {onChatOnNode && (
                          <button
                            type="button"
                            className="btn btn-primary btn-sm"
                            disabled={!node.online || node.panic_halted}
                            onClick={() => onChatOnNode(node)}
                            data-testid={`chat-on-node-${node.device_id}`}
                          >
                            <MessageSquareIcon size={14} />
                            <span>Chat on Node</span>
                          </button>
                        )}
                        {node.panic_halted ? (
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => setResumeTarget(node)}
                            data-testid={`resume-node-${node.device_id}`}
                          >
                            <FingerprintIcon size={14} />
                            <span>Resume</span>
                          </button>
                        ) : (
                          <button
                            type="button"
                            className="btn btn-danger btn-sm"
                            disabled={busyNodeId === node.device_id}
                            onClick={() => void handleNodePanic(node)}
                            data-testid={`panic-halt-node-${node.device_id}`}
                          >
                            <AlertTriangleIcon size={14} />
                            <span>Panic Halt</span>
                          </button>
                        )}
                      </div>
                    </div>

                    <div className="row-actions" style={{ gap: 10 }}>
                      <span className="mono field-hint">{node.device_id}</span>
                      <span className="field-hint">OS: {node.os_platform}</span>
                      <span
                        className={`badge ${
                          avail === 'online' ? 'badge-success' : avail === 'halted' ? 'badge-danger' : ''
                        }`}
                      >
                        {avail === 'online' ? 'Online' : avail === 'halted' ? 'Panic Halted' : 'Offline'}
                      </span>
                      {enabledWorkspaces.length > 0 && (
                        <span className="mono field-hint">
                          Folders: {enabledWorkspaces.map((w) => w.workspace_alias).join(', ')}
                        </span>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      )}

      {tab === 'health' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="ops-health-tab">
          <div className="card">
            <div className="card-header">
              <div className="row-actions">
                <HeartPulseIcon size={18} />
                <div>
                  <h2 className="card-title">Health &amp; Diagnostics</h2>
                  <p className="card-subtitle">
                    Station health findings and scrubbed Web, Desktop, Android, and iOS crash/error triage queue.
                  </p>
                </div>
              </div>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => void refreshDiagnostics()}
                disabled={diagLoading}
              >
                <RefreshIcon size={14} />
                <span>Refresh</span>
              </button>
            </div>

            {diagData && (
              <div className="row-actions" style={{ flexWrap: 'wrap', gap: 8 }}>
                <span className={`badge ${diagData.summary.open_groups > 0 ? 'badge-warn' : 'badge-success'} mono`}>
                  Open Groups: {diagData.summary.open_groups}
                </span>
                <span className={`badge ${diagData.summary.fatal_groups_24h > 0 ? 'badge-danger' : 'badge-success'} mono`}>
                  Fatal (24h): {diagData.summary.fatal_groups_24h}
                </span>
                <span className="badge mono">Events (24h): {diagData.summary.events_24h}</span>
                <span className="badge mono">
                  Sentry Forwarder: {diagData.summary.sentry_forwarding_enabled ? 'Enabled' : 'Off (Local-Only)'}
                </span>
              </div>
            )}

            {diagData?.health_findings && diagData.health_findings.length > 0 && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }} data-testid="station-health-findings">
                <span className="field-label">Station Health Findings</span>
                {diagData.health_findings.map((finding, idx) => (
                  <div key={`${finding.code || finding.name || idx}`} className="card card-compact">
                    <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
                      <div className="row-actions">
                        <span
                          className={`badge ${
                            finding.status === 'down'
                              ? 'badge-danger'
                              : finding.status === 'degraded'
                                ? 'badge-warn'
                                : 'badge-success'
                          }`}
                        >
                          {finding.status}
                        </span>
                        <strong className="mono">{finding.code || finding.name || finding.component || 'health'}</strong>
                      </div>
                      <span className="field-hint">{finding.message || finding.detail || ''}</span>
                    </div>
                  </div>
                ))}
              </div>
            )}

            <div className="row-actions" style={{ flexWrap: 'wrap', gap: 8 }}>
              <select
                aria-label="Filter diagnostics by status"
                className="select select-sm"
                style={{ width: 'auto' }}
                value={diagStatusFilter}
                onChange={(e) => setDiagStatusFilter(e.target.value as 'open' | 'resolved' | 'ignored' | 'all')}
              >
                <option value="open">Status: Open</option>
                <option value="resolved">Status: Resolved</option>
                <option value="ignored">Status: Ignored</option>
                <option value="all">Status: All</option>
              </select>
              <select
                aria-label="Filter diagnostics by platform"
                className="select select-sm"
                style={{ width: 'auto' }}
                value={diagPlatformFilter}
                onChange={(e) => setDiagPlatformFilter(e.target.value)}
              >
                <option value="all">Platform: All</option>
                <option value="web">Web</option>
                <option value="desktop">Desktop</option>
                <option value="android">Android</option>
                <option value="ios">iOS</option>
              </select>
              <select
                aria-label="Filter diagnostics by severity"
                className="select select-sm"
                style={{ width: 'auto' }}
                value={diagSeverityFilter}
                onChange={(e) => setDiagSeverityFilter(e.target.value)}
              >
                <option value="all">Severity: All</option>
                <option value="fatal">Fatal</option>
                <option value="error">Error</option>
                <option value="warn">Warn</option>
              </select>
            </div>

            {!diagData || diagData.groups.length === 0 ? (
              <p className="card-subtitle">No client error groups match the current filters.</p>
            ) : (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                {diagData.groups.map((grp) => (
                  <div
                    key={grp.id}
                    className="card card-compact"
                    data-testid={`client-error-group-${grp.id}`}
                  >
                    <div className="card-header">
                      <div style={{ display: 'flex', flexDirection: 'column', gap: 4, minWidth: 0 }}>
                        <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }}>
                          <span
                            className={`badge ${
                              grp.severity === 'fatal'
                                ? 'badge-danger'
                                : grp.severity === 'error'
                                  ? 'badge-warn'
                                  : ''
                            }`}
                          >
                            {grp.severity}
                          </span>
                          <span className="badge badge-node mono">{grp.client_platform}</span>
                          <span className="badge mono">{grp.kind}</span>
                          <span className={`badge ${grp.status === 'resolved' ? 'badge-success' : ''}`}>
                            {grp.status}
                          </span>
                          {grp.limitation_entry_id && (
                            <span className="badge badge-global mono">Limitation {grp.limitation_entry_id}</span>
                          )}
                        </div>
                        <strong style={{ fontSize: 13.5 }}>{grp.title}</strong>
                        <span className="field-hint mono" style={{ fontSize: 11.5 }}>
                          {[grp.component, grp.route_or_screen, grp.error_code].filter(Boolean).join(' · ')} ·{' '}
                          {grp.occurrence_count}x across {grp.affected_devices} device(s)
                        </span>
                      </div>
                      <div className="row-actions" style={{ flexWrap: 'wrap', justifyContent: 'flex-end' }}>
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => void handleInspectDiagGroup(grp)}
                          disabled={diagDetailLoading}
                        >
                          Inspect
                        </button>
                        {grp.status !== 'resolved' ? (
                          <button
                            type="button"
                            className="btn btn-primary btn-sm"
                            onClick={() => void handleUpdateDiagStatus(grp.id, 'resolved')}
                            disabled={diagBusyId === grp.id}
                          >
                            <CheckCircleIcon size={13} />
                            <span>Resolve</span>
                          </button>
                        ) : (
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => void handleUpdateDiagStatus(grp.id, 'open')}
                            disabled={diagBusyId === grp.id}
                          >
                            Reopen
                          </button>
                        )}
                        {grp.status !== 'ignored' && (
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => void handleUpdateDiagStatus(grp.id, 'ignored')}
                            disabled={diagBusyId === grp.id}
                          >
                            Ignore
                          </button>
                        )}
                        {!grp.limitation_entry_id && (
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => void handlePromoteDiagToLimitation(grp.id)}
                            disabled={diagBusyId === grp.id}
                          >
                            Promote to Limitation
                          </button>
                        )}
                        <button
                          type="button"
                          className="btn btn-ghost btn-icon"
                          aria-label={`Delete error group ${grp.id}`}
                          onClick={() => void handleDeleteDiagGroup(grp.id)}
                          disabled={diagBusyId === grp.id}
                        >
                          <TrashIcon size={14} />
                        </button>
                      </div>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </div>

          {selectedDiagDetail && (
            <div className="card" data-testid="client-error-detail-drawer">
              <div className="card-header">
                <div>
                  <h3 className="card-title">{selectedDiagDetail.group.title}</h3>
                  <p className="card-subtitle mono">
                    {selectedDiagDetail.group.client_platform} · {selectedDiagDetail.group.kind} · fingerprint{' '}
                    {selectedDiagDetail.group.fingerprint.slice(0, 12)}
                  </p>
                </div>
                <button
                  type="button"
                  className="btn btn-ghost btn-icon"
                  aria-label="Close error detail drawer"
                  onClick={() => setSelectedDiagDetail(null)}
                >
                  <XIcon size={16} />
                </button>
              </div>

              {selectedDiagDetail.group.sample_message && (
                <div className="banner banner-danger">
                  <span className="mono" style={{ fontSize: 12.5 }}>
                    {selectedDiagDetail.group.sample_message}
                  </span>
                </div>
              )}

              {selectedDiagDetail.group.sample_stack && (
                <div className="field">
                  <span className="field-label">Scrubbed Stack Trace</span>
                  <pre
                    className="mono"
                    style={{
                      margin: 0,
                      padding: 12,
                      borderRadius: 'var(--radius-sm)',
                      background: 'var(--bg-subtle)',
                      fontSize: 11.5,
                      overflowX: 'auto',
                      maxHeight: 260,
                    }}
                  >
                    {selectedDiagDetail.group.sample_stack}
                  </pre>
                </div>
              )}

              {selectedDiagDetail.events.length > 0 && (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                  <span className="field-label">
                    Recent Events &amp; Breadcrumbs ({selectedDiagDetail.events.length})
                  </span>
                  {selectedDiagDetail.events.map((ev) => {
                    const crumbs = parseBreadcrumbs(ev);
                    return (
                      <div key={ev.id} className="card card-compact">
                        <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
                          <span className="mono" style={{ fontSize: 12, fontWeight: 600 }}>
                            {ev.created_at.slice(0, 19).replace('T', ' ')} · device {ev.device_id}
                          </span>
                          <span className="mono field-hint">
                            {[ev.app_version, ev.os_version, ev.http_status ? `HTTP ${ev.http_status}` : null]
                              .filter(Boolean)
                              .join(' · ')}
                          </span>
                        </div>
                        {ev.message && (
                          <div className="mono" style={{ fontSize: 12 }}>
                            {ev.message}
                          </div>
                        )}
                        {crumbs.length > 0 && (
                          <div className="diff-list" aria-label="Event breadcrumbs">
                            {crumbs.map((c, cIdx) => (
                              <div key={`${ev.id}-crumb-${cIdx}`} className="mono" style={{ fontSize: 11.5 }}>
                                [{c.category}] {c.message}
                              </div>
                            ))}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          )}
        </div>
      )}

      {tab === 'reviewer' && (
        <div className="card" data-testid="ops-reviewer-tab">
          <div className="card-header">
            <div>
              <h2 className="card-title">Action Reviewer Control</h2>
              <p className="card-subtitle">
                Pause or hardware-verified resume the autonomous Action Reviewer, or undo an auto-learned rule.
              </p>
            </div>
            <span className={`badge ${reviewerPaused ? 'badge-warn' : 'badge-success'}`}>
              {reviewerPaused ? 'Paused' : 'Active'}
            </span>
          </div>

          <div className="row-actions">
            <button type="button" className="btn" onClick={() => void handlePauseReviewer()}>
              Pause Action Reviewer
            </button>
            <button type="button" className="btn btn-primary" onClick={() => void handleResumeReviewer()}>
              <FingerprintIcon size={15} />
              <span>Unlock &amp; Resume Reviewer</span>
            </button>
          </div>

          <div className="row-actions">
            <input
              className="input input-sm mono"
              aria-label="Reviewer Rule ID to Undo"
              placeholder="Rule ID (e.g. rule_123)"
              value={undoRuleId}
              onChange={(e) => setUndoRuleId(e.target.value)}
            />
            <button type="button" className="btn btn-sm" onClick={() => void handleUndoRule()} disabled={!undoRuleId.trim()}>
              Undo Rule
            </button>
          </div>
        </div>
      )}

      {tab === 'schedules' && (
        <div className="card" data-testid="ops-schedules-tab">
          <div className="row-actions">
            <ClockBellIcon size={16} />
            <h2 className="card-title">Schedules &amp; Workflows</h2>
          </div>
          {schedulesLines.length === 0 ? (
            <p className="card-subtitle">No active schedules or workflows reported by this node.</p>
          ) : (
            <div className="diff-list">
              {schedulesLines.map((line, i) => (
                <div key={i} className="mono" style={{ fontSize: 12.5 }}>
                  {line}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {tab === 'goals' && (
        <div className="card" data-testid="ops-goals-tab">
          <h2 className="card-title">Operator Goals</h2>
          {goalsLines.length === 0 ? (
            <p className="card-subtitle">No durable operator goals active.</p>
          ) : (
            <div className="diff-list">
              {goalsLines.map((line, i) => (
                <div key={i} className="mono" style={{ fontSize: 12.5 }}>
                  {line}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {tab === 'panic' && (
        <div className="card" style={{ borderColor: 'var(--danger-border)' }} data-testid="ops-panic-tab">
          <div className="row-actions">
            <ShieldAlertIcon size={18} />
            <h2 className="card-title">Desktop &amp; Automation Panic Control</h2>
          </div>
          <p className="card-subtitle">
            Immediately broadcasts <code className="mono">desktop.control.abort</code>, cancels active turns, and halts
            computer-use automation.
          </p>
          <div className="field">
            <label className="field-label" htmlFor="panic-session-id">
              Target Desktop Session ID
            </label>
            <input
              id="panic-session-id"
              className="input mono"
              value={panicSessionId}
              onChange={(e) => setPanicSessionId(e.target.value)}
            />
          </div>
          <div className="row-actions">
            <button type="button" className="btn btn-danger" onClick={() => void handlePanic()}>
              <AlertTriangleIcon size={16} />
              <span>Emergency Panic Abort</span>
            </button>
            <button
              type="button"
              className="btn"
              onClick={() => void handlePauseDesktopSession()}
            >
              Pause Desktop Session
            </button>
            <button
              type="button"
              className="btn"
              onClick={() => void handleResumeDesktopSession()}
            >
              Resume Desktop Session
            </button>
          </div>
        </div>
      )}

      <PasskeyModal
        open={resumeTarget !== null}
        title={resumeTarget ? `Resume Remote Execution on ${resumeTarget.name}` : ''}
        description="Fresh Passkey or hardware device verification is required before clearing Panic Halt."
        domainLabel="aura-operation-unlock-v1"
        confirmLabel="Verify & Resume Node"
        onConfirm={handleConfirmResumeNode}
        onCancel={() => setResumeTarget(null)}
      />
    </div>
  );
}
