import { useCallback, useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  ClientErrorBreadcrumb,
  ClientErrorDetailResponse,
  ClientErrorGroupView,
  ClientErrorsListResponse,
  ClientErrorStatus,
  HubFrame,
} from '../../api/types';
import { CheckCircleIcon, HeartPulseIcon, RefreshIcon, TrashIcon, XIcon } from '../../components/Icons';
import {
  parseEvals,
  parseImproveProposals,
  parseLimitations,
  type EvalCaseView,
  type ImproveProposalView,
  type LimitationView,
} from './operationParsers';

type HealthSubTab = 'diagnostics' | 'limitations' | 'self_improvement' | 'evals';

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

interface BrowserRuntimeStatusView {
  capabilityActive: boolean;
  runtimeId: string;
  installedVersion: string;
  verified: boolean;
}

interface InterpreterRuntimeRowView {
  runtime: string;
  version: string;
  state: string;
}

function formatRuntimeLabel(id: string): string {
  switch (id.toLowerCase()) {
    case 'python':
      return 'Python';
    case 'javascript':
      return 'JavaScript';
    case 'go':
      return 'Go';
    default:
      return id ? id.charAt(0).toUpperCase() + id.slice(1) : 'Runtime';
  }
}

function formatRuntimeState(state: string): string {
  switch (state.toLowerCase()) {
    case 'installed':
      return 'Ready';
    case 'pending':
      return 'Checking…';
    case 'invalid':
      return 'Needs repair';
    default:
      return 'Not installed';
  }
}

interface HealthEvolutionOpsPanelProps {
  client: AuraWorkspaceClient;
  deviceId?: string;
  latestDiagnosticsFrame?: HubFrame | null;
}

export function HealthEvolutionOpsPanel({
  client,
  deviceId,
  latestDiagnosticsFrame,
}: HealthEvolutionOpsPanelProps) {
  const [subTab, setSubTab] = useState<HealthSubTab>('diagnostics');
  const [healthLines, setHealthLines] = useState<string[]>([]);
  const [diagData, setDiagData] = useState<ClientErrorsListResponse | null>(null);
  const [diagLoading, setDiagLoading] = useState(false);
  const [diagStatusFilter, setDiagStatusFilter] = useState<'open' | 'resolved' | 'ignored' | 'all'>('open');
  const [diagPlatformFilter, setDiagPlatformFilter] = useState<string>('all');
  const [diagSeverityFilter, setDiagSeverityFilter] = useState<string>('all');
  const [selectedDiagDetail, setSelectedDiagDetail] = useState<ClientErrorDetailResponse | null>(null);
  const [diagDetailLoading, setDiagDetailLoading] = useState(false);
  const [diagBusyId, setDiagBusyId] = useState<string | null>(null);
  const [browserRuntime, setBrowserRuntime] = useState<BrowserRuntimeStatusView | null>(null);
  const [interpreterRuntimes, setInterpreterRuntimes] = useState<InterpreterRuntimeRowView[]>([]);

  const [limitations, setLimitations] = useState<LimitationView[]>([]);
  const [newLimTitle, setNewLimTitle] = useState('');
  const [newLimDetail, setNewLimDetail] = useState('');

  const [improveStatusLines, setImproveStatusLines] = useState<string[]>([]);
  const [improveProposals, setImproveProposals] = useState<ImproveProposalView[]>([]);

  const [evals, setEvals] = useState<EvalCaseView[]>([]);
  const [evalRunIds, setEvalRunIds] = useState<string[]>([]);
  const [compareBaseline, setCompareBaseline] = useState('');
  const [compareCandidate, setCompareCandidate] = useState('');
  const [evalOutputLines, setEvalOutputLines] = useState<string[]>([]);

  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);

  const refreshDiagnostics = useCallback(async () => {
    setDiagLoading(true);
    try {
      const [errRes, healthRes, browserRes, interpreterRes] = await Promise.all([
        client.listClientErrors({
          status: diagStatusFilter,
          platform: diagPlatformFilter !== 'all' ? diagPlatformFilter : undefined,
          severity: diagSeverityFilter !== 'all' ? diagSeverityFilter : undefined,
          limit: 50,
        }),
        client.executeOperation('aura.doctor', { input: {} }).catch(() => null),
        client.executeOperation('browser.status', { input: {} }).catch(() => null),
        client.executeOperation('interpreter.list', { input: {} }).catch(() => null),
      ]);
      setDiagData(errRes);
      setHealthLines(healthRes?.lines || []);
      const browserData = (browserRes?.data as Record<string, unknown> | undefined) || null;
      if (browserData && typeof browserData === 'object') {
        setBrowserRuntime({
          capabilityActive: Boolean(browserData.capability_active),
          runtimeId: String(browserData.runtime_id || 'chrome-headless-shell'),
          installedVersion: String(browserData.installed_version || ''),
          verified: Boolean(browserData.verified),
        });
      } else {
        setBrowserRuntime(null);
      }
      const interpData = (interpreterRes?.data as { rows?: Array<Record<string, unknown>> } | undefined) || null;
      if (interpData && Array.isArray(interpData.rows)) {
        setInterpreterRuntimes(
          interpData.rows.map((row) => ({
            runtime: String(row.runtime || ''),
            version: String(row.version || ''),
            state: String(row.state || 'absent'),
          })),
        );
      } else {
        setInterpreterRuntimes([]);
      }
    } catch (err) {
      setNotice({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to load health and diagnostics',
      });
    } finally {
      setDiagLoading(false);
    }
  }, [client, diagStatusFilter, diagPlatformFilter, diagSeverityFilter]);

  const handleInstallBrowserRuntime = async () => {
    setNotice(null);
    setBusyKey('runtime.browser.install');
    try {
      const res = await client.executeOperation('browser.install', { input: {} });
      if (res.kind === 'operation_async') {
        setNotice({
          kind: 'success',
          text: 'Browser Automation runtime install started in background. Click Refresh in a moment to confirm Ready.',
        });
      } else {
        const data = (res.data as Record<string, unknown> | undefined) || {};
        const ver = String(data.version || '').trim();
        setNotice({
          kind: 'success',
          text: ver
            ? `Browser Automation runtime (${ver}) installed and verified.`
            : 'Browser Automation runtime installed and verified.',
        });
      }
      await refreshDiagnostics();
    } catch (err) {
      setNotice({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to install Browser Automation runtime.',
      });
    } finally {
      setBusyKey(null);
    }
  };

  const handleInstallCodeRuntimes = async () => {
    setNotice(null);
    setBusyKey('runtime.interpreter.install');
    try {
      const res = await client.executeOperation('interpreter.install', { input: { runtime: 'all' } });
      if (res.kind === 'operation_async') {
        setNotice({
          kind: 'success',
          text: 'Code Interpreter runtimes install started in background. Click Refresh in a moment to confirm Ready.',
        });
      } else {
        setNotice({
          kind: 'success',
          text: 'Code Interpreter runtimes (Python, JavaScript, Go) installed and verified.',
        });
      }
      await refreshDiagnostics();
    } catch (err) {
      setNotice({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to install Code Interpreter runtimes.',
      });
    } finally {
      setBusyKey(null);
    }
  };

  const handleCreateBackupNow = async () => {
    setNotice(null);
    setBusyKey('storage.backup');
    try {
      const res = await client.executeOperation('storage.backup', { input: {} });
      const data = (res.data as Record<string, unknown> | undefined) || {};
      const sessions = Number(data.sessions ?? 0);
      const blobs = Number(data.verified_blobs ?? data.blobs ?? 0);
      setNotice({
        kind: 'success',
        text: `Verified backup created (${sessions} sessions, ${blobs} files verified).`,
      });
      await refreshDiagnostics();
    } catch (err) {
      setNotice({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to create backup.',
      });
    } finally {
      setBusyKey(null);
    }
  };

  const refreshLimitations = useCallback(async () => {
    try {
      const res = await client.executeOperation('limitations.list', { input: {} });
      setLimitations(parseLimitations(res.data));
    } catch {
      setLimitations([]);
    }
  }, [client]);

  const refreshImprovement = useCallback(async () => {
    const [statusRes, listRes] = await Promise.all([
      client.executeOperation('improve.status', { input: {} }).catch(() => null),
      client.executeOperation('improve.list', { input: {} }).catch(() => null),
    ]);
    setImproveStatusLines(statusRes?.lines || []);
    setImproveProposals(parseImproveProposals(listRes?.data));
  }, [client]);

  const refreshEvals = useCallback(async () => {
    const [listRes, resultsRes] = await Promise.all([
      client.executeOperation('evals.list', { input: {} }).catch(() => null),
      client.executeOperation('evals.results', { input: {} }).catch(() => null),
    ]);
    setEvals(parseEvals(listRes?.data));
    const resData = (resultsRes?.data as { rows?: Array<Record<string, unknown>> } | undefined) || {};
    const ids = Array.isArray(resData.rows)
      ? resData.rows
          .map((r) => String(r.run_id || r.id || ''))
          .filter(Boolean)
      : [];
    setEvalRunIds(ids);
    if (ids.length >= 2) {
      setCompareBaseline((prev) => prev || ids[1]);
      setCompareCandidate((prev) => prev || ids[0]);
    }
  }, [client]);

  useEffect(() => {
    if (subTab === 'diagnostics') {
      void refreshDiagnostics();
    } else if (subTab === 'limitations') {
      void refreshLimitations();
    } else if (subTab === 'self_improvement') {
      void refreshImprovement();
    } else if (subTab === 'evals') {
      void refreshEvals();
    }
  }, [subTab, refreshDiagnostics, refreshLimitations, refreshImprovement, refreshEvals]);

  useEffect(() => {
    if (latestDiagnosticsFrame && subTab === 'diagnostics') {
      void refreshDiagnostics();
    }
  }, [latestDiagnosticsFrame, subTab, refreshDiagnostics]);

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

  const handleAddLimitation = async () => {
    if (!newLimTitle.trim()) return;
    setNotice(null);
    setBusyKey('lim-add');
    try {
      await client.executeOperation('limitations.add', {
        input: { summary: newLimTitle.trim(), detail: newLimDetail.trim() || newLimTitle.trim() },
      });
      setNewLimTitle('');
      setNewLimDetail('');
      setNotice({ kind: 'success', text: 'Logged new limitation entry.' });
      await refreshLimitations();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to log limitation.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleTriageLimitation = async (lim: LimitationView, status: string) => {
    setNotice(null);
    setBusyKey(`lim:${lim.id}`);
    try {
      await client.executeOperation('limitations.triage', { input: { id: lim.id, status } });
      setNotice({ kind: 'success', text: `Updated limitation "${lim.title}" to ${status}.` });
      await refreshLimitations();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to triage limitation.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handlePromoteLimitationToEval = async (lim: LimitationView) => {
    setNotice(null);
    setBusyKey(`lim-eval:${lim.id}`);
    try {
      const slug = lim.id.toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-|-$/g, '') || 'limitation-eval';
      await client.executeUnlockedOperation(
        'limitations.promote-eval',
        {
          id: lim.id,
          kind: 'rubric',
          slug,
          spec: {
            turns: [lim.summary || lim.title],
            rubric: 'Verify the assistant handles this scenario accurately without repeating the limitation.',
          },
          title: lim.title,
        },
        { deviceId },
      );
      setNotice({ kind: 'success', text: `Promoted "${lim.title}" to an evaluation case.` });
      await refreshLimitations();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to promote limitation.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleImproveAction = async (
    key: string,
    opId: string,
    input: Record<string, unknown>,
    successMsg: string,
    unlocked = false,
  ) => {
    setNotice(null);
    setBusyKey(key);
    try {
      if (unlocked) {
        await client.executeUnlockedOperation(opId, input, { deviceId });
      } else {
        await client.executeOperation(opId, { input });
      }
      setNotice({ kind: 'success', text: successMsg });
      await refreshImprovement();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Self-improvement action failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleEvalAction = async (
    key: string,
    opId: string,
    input: Record<string, unknown>,
    successMsg: string,
    unlocked = false,
  ) => {
    setNotice(null);
    setBusyKey(key);
    try {
      const res = unlocked
        ? await client.executeUnlockedOperation(opId, input, { deviceId })
        : await client.executeOperation(opId, { input });
      if (res.lines?.length) {
        setEvalOutputLines(res.lines);
      }
      setNotice({ kind: 'success', text: successMsg });
      await refreshEvals();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Eval action failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="ops-health-tab">
      <div className="segmented" role="tablist" aria-label="Health and Evolution views">
        <button type="button" role="tab" className="segmented-btn" aria-selected={subTab === 'diagnostics'} onClick={() => setSubTab('diagnostics')}>
          Diagnostics
        </button>
        <button type="button" role="tab" className="segmented-btn" aria-selected={subTab === 'limitations'} onClick={() => setSubTab('limitations')}>
          Limitations
        </button>
        <button type="button" role="tab" className="segmented-btn" aria-selected={subTab === 'self_improvement'} onClick={() => setSubTab('self_improvement')}>
          Self-Improvement
        </button>
        <button type="button" role="tab" className="segmented-btn" aria-selected={subTab === 'evals'} onClick={() => setSubTab('evals')}>
          Evals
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

      {subTab === 'diagnostics' && (
        <>
          <div className="card">
            <div className="card-header">
              <div className="row-actions">
                <HeartPulseIcon size={16} />
                <div>
                  <h2 className="card-title">Station Health &amp; Client Diagnostics</h2>
                  <p className="card-subtitle">
                    Inspect station health findings and triage scrubbed error reports across Web, Desktop, and Mobile.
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
                <span>{diagLoading ? 'Refreshing…' : 'Refresh'}</span>
              </button>
            </div>

            {diagData?.health_findings && diagData.health_findings.length > 0 && (
              <div className="banner" data-testid="station-health-findings">
                <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                  <strong>Station Health Findings</strong>
                  {diagData.health_findings.map((f, idx) => (
                    <span key={`${f.code || f.name || idx}-${idx}`} className="mono" style={{ fontSize: 12 }}>
                      [{f.status}] {f.code || f.name || f.component || 'finding'}: {f.message || f.detail || ''}
                    </span>
                  ))}
                </div>
              </div>
            )}

            {healthLines.length > 0 && (
              <div className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
                {healthLines.slice(0, 6).map((line, i) => (
                  <div key={i} style={{ fontSize: 12.5 }}>
                    {line}
                  </div>
                ))}
              </div>
            )}

            <div className="card card-compact" style={{ background: 'var(--bg-subtle)' }} data-testid="station-runtimes-backup-card">
              <div className="card-header" style={{ marginBottom: 8 }}>
                <div>
                  <h3 className="card-title" style={{ fontSize: 13.5 }}>Station Runtimes &amp; Backup</h3>
                  <p className="card-subtitle">
                    One-click SHA-256 verified runtime setup and automatic daily backups.
                  </p>
                </div>
              </div>
              <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
                  <div>
                    <div style={{ fontSize: 13, fontWeight: 600 }}>Browser Automation Runtime</div>
                    <div className="card-subtitle" style={{ fontSize: 12 }}>
                      {browserRuntime
                        ? browserRuntime.verified
                          ? `Ready (${browserRuntime.installedVersion || browserRuntime.runtimeId})`
                          : browserRuntime.capabilityActive
                            ? 'Not installed yet — required for interactive browser control'
                            : 'Not active on this host'
                        : 'Status unavailable or not enabled on this host'}
                    </div>
                  </div>
                  <button
                    type="button"
                    className="btn btn-sm"
                    data-testid="install-browser-runtime-btn"
                    disabled={busyKey !== null || (browserRuntime !== null && !browserRuntime.capabilityActive)}
                    onClick={() => void handleInstallBrowserRuntime()}
                  >
                    {busyKey === 'runtime.browser.install'
                      ? 'Installing…'
                      : browserRuntime?.verified
                        ? 'Re-verify Browser'
                        : 'Install Browser Runtime'}
                  </button>
                </div>

                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
                  <div>
                    <div style={{ fontSize: 13, fontWeight: 600 }}>Code Interpreter Runtimes</div>
                    <div className="card-subtitle" style={{ fontSize: 12 }}>
                      {interpreterRuntimes.length > 0
                        ? interpreterRuntimes
                            .map((rt) => `${formatRuntimeLabel(rt.runtime)}: ${formatRuntimeState(rt.state)}`)
                            .join(' · ')
                        : 'Python, JavaScript, and Go sandboxed runtimes'}
                    </div>
                  </div>
                  <button
                    type="button"
                    className="btn btn-sm"
                    data-testid="install-interpreter-runtimes-btn"
                    disabled={busyKey !== null}
                    onClick={() => void handleInstallCodeRuntimes()}
                  >
                    {busyKey === 'runtime.interpreter.install'
                      ? 'Installing…'
                      : interpreterRuntimes.length > 0 && interpreterRuntimes.every((rt) => rt.state === 'installed')
                        ? 'All Ready'
                        : 'Install Code Runtimes'}
                  </button>
                </div>

                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
                  <div>
                    <div style={{ fontSize: 13, fontWeight: 600 }}>Station Backup</div>
                    <div className="card-subtitle" style={{ fontSize: 12 }}>
                      {(diagData?.health_findings || []).some((f) => f.code === 'backup_missing' || f.code === 'backup_stale')
                        ? 'Backup attention needed — create a verified snapshot now'
                        : 'Automatic daily verified snapshots with retention enabled'}
                    </div>
                  </div>
                  <button
                    type="button"
                    className="btn btn-sm"
                    data-testid="create-station-backup-btn"
                    disabled={busyKey !== null}
                    onClick={() => void handleCreateBackupNow()}
                  >
                    {busyKey === 'storage.backup' ? 'Creating Backup…' : 'Create Backup Now'}
                  </button>
                </div>
              </div>
            </div>

            <div className="row-actions" style={{ flexWrap: 'wrap' }}>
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
                  <div key={grp.id} className="card card-compact" data-testid={`client-error-group-${grp.id}`}>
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
                    {selectedDiagDetail.group.client_platform} · {selectedDiagDetail.group.kind}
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
                            {ev.created_at.slice(0, 19).replace('T', ' ')}
                          </span>
                          <span className="mono field-hint">
                            {[ev.app_version, ev.os_version, ev.http_status ? `HTTP ${ev.http_status}` : null]
                              .filter(Boolean)
                              .join(' · ')}
                          </span>
                        </div>
                        {ev.message && <div className="mono" style={{ fontSize: 12 }}>{ev.message}</div>}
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
        </>
      )}

      {subTab === 'limitations' && (
        <div className="card" data-testid="ops-limitations-panel">
          <h3 className="card-title">Limitation Journal ({limitations.length})</h3>
          <p className="card-subtitle">Track recurring capability gaps and promote them into automated evaluations.</p>
          <div className="row-actions" style={{ flexWrap: 'wrap' }}>
            <input
              className="input input-sm"
              aria-label="New limitation title"
              placeholder="Describe a limitation or recurring issue..."
              value={newLimTitle}
              onChange={(e) => setNewLimTitle(e.target.value)}
            />
            <input
              className="input input-sm"
              aria-label="New limitation details"
              placeholder="Optional context or example"
              value={newLimDetail}
              onChange={(e) => setNewLimDetail(e.target.value)}
            />
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={busyKey !== null || !newLimTitle.trim()}
              onClick={() => void handleAddLimitation()}
            >
              Log Limitation
            </button>
          </div>
          {limitations.length === 0 ? (
            <p className="card-subtitle">No open limitations logged yet.</p>
          ) : (
            limitations.map((lim) => (
              <div key={lim.id} className="card card-compact">
                <div className="card-header">
                  <div>
                    <strong>{lim.title}</strong>
                    {lim.summary && <div className="field-hint">{lim.summary}</div>}
                  </div>
                  <div className="row-actions">
                    <span className="badge">{lim.status}</span>
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={busyKey !== null}
                      onClick={() => void handleTriageLimitation(lim, 'resolved')}
                    >
                      Resolve
                    </button>
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={busyKey !== null}
                      onClick={() => void handlePromoteLimitationToEval(lim)}
                    >
                      Promote to Eval
                    </button>
                  </div>
                </div>
              </div>
            ))
          )}
        </div>
      )}

      {subTab === 'self_improvement' && (
        <div className="card" data-testid="ops-self-improvement-panel">
          <div className="card-header">
            <div>
              <h3 className="card-title">Self-Improvement Loop</h3>
              <p className="card-subtitle">Review proposed prompt, skill, or workflow improvements and trigger a review pass.</p>
            </div>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={busyKey !== null}
              onClick={() => void handleImproveAction('improve-run', 'improve.run', {}, 'Self-improvement loop triggered.')}
            >
              Run Loop Now
            </button>
          </div>
          {improveStatusLines.length > 0 && (
            <div className="field-hint">{improveStatusLines.slice(0, 3).join(' · ')}</div>
          )}
          {improveProposals.length === 0 ? (
            <p className="card-subtitle">No pending self-improvement proposals.</p>
          ) : (
            improveProposals.map((prop) => (
              <div key={prop.id} className="card card-compact">
                <div className="card-header">
                  <div>
                    <strong>{prop.title}</strong>
                    {prop.summary && <div className="field-hint">{prop.summary}</div>}
                  </div>
                  <div className="row-actions">
                    <span className="badge">{prop.zone}</span>
                    <span className="badge">{prop.status}</span>
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={busyKey !== null}
                      onClick={() =>
                        void handleImproveAction(
                          `imp-approve:${prop.id}`,
                          'improve.decide',
                          { id: prop.id, decision: 'approve' },
                          `Approved proposal "${prop.title}".`,
                          true,
                        )
                      }
                    >
                      Approve
                    </button>
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={busyKey !== null}
                      onClick={() =>
                        void handleImproveAction(
                          `imp-reject:${prop.id}`,
                          'improve.decide',
                          { id: prop.id, decision: 'reject' },
                          `Rejected proposal "${prop.title}".`,
                          true,
                        )
                      }
                    >
                      Reject
                    </button>
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      disabled={busyKey !== null}
                      onClick={() =>
                        void handleImproveAction(
                          `imp-undo:${prop.id}`,
                          'improve.undo',
                          { id: prop.id, reason: 'owner_reverted_from_ops' },
                          `Reverted proposal "${prop.title}".`,
                          true,
                        )
                      }
                    >
                      Undo
                    </button>
                  </div>
                </div>
              </div>
            ))
          )}
        </div>
      )}

      {subTab === 'evals' && (
        <div className="card" data-testid="ops-evals-panel">
          <div className="card-header">
            <div>
              <h3 className="card-title">Capability Evals ({evals.length})</h3>
              <p className="card-subtitle">Run regression checks, activate proposed evals, and compare scores.</p>
            </div>
            {evalRunIds.length >= 2 && (
              <div className="row-actions" style={{ flexWrap: 'wrap' }}>
                <select
                  className="select select-sm"
                  aria-label="Baseline eval run"
                  value={compareBaseline}
                  onChange={(e) => setCompareBaseline(e.target.value)}
                >
                  {evalRunIds.map((id) => (
                    <option key={`base-${id}`} value={id}>
                      Baseline: {id}
                    </option>
                  ))}
                </select>
                <select
                  className="select select-sm"
                  aria-label="Candidate eval run"
                  value={compareCandidate}
                  onChange={(e) => setCompareCandidate(e.target.value)}
                >
                  {evalRunIds.map((id) => (
                    <option key={`cand-${id}`} value={id}>
                      Candidate: {id}
                    </option>
                  ))}
                </select>
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={busyKey !== null || !compareBaseline || !compareCandidate || compareBaseline === compareCandidate}
                  onClick={() =>
                    void handleEvalAction(
                      'eval-compare',
                      'evals.compare',
                      { baseline: compareBaseline, candidate: compareCandidate },
                      'Loaded eval comparison.',
                    )
                  }
                >
                  Compare Runs
                </button>
              </div>
            )}
          </div>
          {evalOutputLines.length > 0 && (
            <div className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
              {evalOutputLines.slice(0, 6).map((line, i) => (
                <div key={i} style={{ fontSize: 12.5 }}>
                  {line}
                </div>
              ))}
            </div>
          )}
          {evals.length === 0 ? (
            <p className="card-subtitle">No evaluation suites registered yet.</p>
          ) : (
            evals.map((ev) => (
              <div key={ev.id} className="card card-compact">
                <div className="card-header">
                  <div>
                    <strong>{ev.name}</strong>
                    {ev.summary && <div className="field-hint">{ev.summary}</div>}
                  </div>
                  <div className="row-actions">
                    <span className="badge">{ev.status}</span>
                    {ev.lastScore && <span className="badge badge-accent">{ev.lastScore}</span>}
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={busyKey !== null}
                      onClick={() =>
                        void handleEvalAction(`eval-run:${ev.id}`, 'evals.run', { case: [ev.id] }, `Ran eval "${ev.name}".`)
                      }
                    >
                      Run
                    </button>
                    {ev.status.toLowerCase() !== 'active' && (
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={busyKey !== null}
                        onClick={() =>
                          void handleEvalAction(
                            `eval-act:${ev.id}`,
                            'evals.activate',
                            { id: ev.id },
                            `Activated eval "${ev.name}".`,
                            true,
                          )
                        }
                      >
                        Activate
                      </button>
                    )}
                    {ev.status.toLowerCase() !== 'retired' && (
                      <button
                        type="button"
                        className="btn btn-danger btn-sm"
                        disabled={busyKey !== null}
                        onClick={() =>
                          void handleEvalAction(
                            `eval-ret:${ev.id}`,
                            'evals.retire',
                            { id: ev.id, reason: 'owner_retired_from_ops' },
                            `Retired eval "${ev.name}".`,
                            true,
                          )
                        }
                      >
                        Retire
                      </button>
                    )}
                  </div>
                </div>
              </div>
            ))
          )}
        </div>
      )}
    </div>
  );
}
