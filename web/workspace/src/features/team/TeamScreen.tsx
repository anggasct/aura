import { useEffect, useMemo, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type { ApprovalCard, ApprovalResolveAction, TeamGroup } from '../../api/types';
import { StopCircleIcon } from '../../components/Icons';
import { Button, EmptyState, LoadError, Skeleton, ViewTabs } from '../../components/ui';
import { TeamTaskDetail } from './TeamTaskDetail';
import { WorkCard } from './WorkCard';
import { stopAllTeamWork } from './teamActions';
import {
  TEAM_FINISHED_COLLAPSED_LIMIT,
  TEAM_RECENT_SERVER_LIMIT,
  calendarDateKeyInTimeZone,
  formatTeamActionError,
  formatTeamClockTime,
  isActiveTeamGroup,
  isSettledTeamGroup,
  isTeamGroupFinishedToday,
  msUntilNextOwnerMidnight,
  resolveOwnerTimeZone,
  sortFinishedTeamGroups,
  type FormattedTeamActionError,
} from './teamUtils';

export interface TeamScreenProps {
  client: AuraWorkspaceClient;
  groups: readonly TeamGroup[];
  loading: boolean;
  loadError: string | null;
  disconnected?: boolean;
  lastUpdatedAt?: string | null;
  ownerTimezone?: string | null;
  recentCapped?: boolean;
  deviceId?: string;
  approvals?: readonly ApprovalCard[];
  selectedTask?: { groupId: string; position: number } | null;
  sessionFilterId?: string;
  onSelectTask: (groupId: string, position: number) => void;
  onClearSelectedTask: () => void;
  onOpenChat: (sessionId: string) => void;
  onStartChat: () => void;
  onOpenPersonas: () => void;
  onInspectWorktreeDiff?: (branch: string, sessionId?: string) => void;
  onResolveApproval?: (card: ApprovalCard, action: ApprovalResolveAction) => Promise<void>;
  onReload: () => Promise<void> | void;
}

type TeamTabId = 'working' | 'personas';

export function TeamScreen({
  client,
  groups,
  loading,
  loadError,
  disconnected = false,
  lastUpdatedAt,
  ownerTimezone,
  recentCapped = false,
  deviceId,
  approvals = [],
  selectedTask,
  sessionFilterId,
  onSelectTask,
  onClearSelectedTask,
  onOpenChat,
  onStartChat,
  onOpenPersonas,
  onInspectWorktreeDiff,
  onResolveApproval,
  onReload,
}: TeamScreenProps) {
  const [stoppingAll, setStoppingAll] = useState(false);
  const [stopAllError, setStopAllError] = useState<FormattedTeamActionError | null>(null);
  const [showAllFinished, setShowAllFinished] = useState(false);
  const effectiveTimezone = useMemo(() => resolveOwnerTimeZone(ownerTimezone), [ownerTimezone]);
  const [todayDateKey, setTodayDateKey] = useState(() =>
    calendarDateKeyInTimeZone(Date.now(), effectiveTimezone),
  );

  useEffect(() => {
    setShowAllFinished(false);
  }, [sessionFilterId]);

  useEffect(() => {
    let cancelled = false;
    let timer: number | undefined;

    const scheduleNextMidnight = () => {
      if (cancelled || typeof window === 'undefined') return;
      const delayMs = msUntilNextOwnerMidnight(Date.now(), effectiveTimezone);
      timer = window.setTimeout(() => {
        if (cancelled) return;
        const nextKey = calendarDateKeyInTimeZone(Date.now(), effectiveTimezone);
        if (nextKey !== todayDateKey) {
          setTodayDateKey(nextKey);
        } else {
          scheduleNextMidnight();
        }
      }, delayMs);
    };

    const syncDateKey = () => {
      const nextKey = calendarDateKeyInTimeZone(Date.now(), effectiveTimezone);
      setTodayDateKey((prev) => (prev === nextKey ? prev : nextKey));
    };

    syncDateKey();
    scheduleNextMidnight();

    const onVisibility = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'visible') {
        syncDateKey();
      }
    };
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
      document.removeEventListener('visibilitychange', onVisibility);
    };
  }, [effectiveTimezone, todayDateKey]);

  if (selectedTask) {
    return (
      <TeamTaskDetail
        groupId={selectedTask.groupId}
        position={selectedTask.position}
        groups={groups}
        client={client}
        deviceId={deviceId}
        approvals={approvals}
        disconnected={disconnected}
        lastUpdatedAt={lastUpdatedAt}
        ownerTimezone={effectiveTimezone}
        onBack={onClearSelectedTask}
        onOpenChat={onOpenChat}
        onInspectWorktreeDiff={onInspectWorktreeDiff}
        onResolveApproval={onResolveApproval}
        onGroupMutated={onReload}
      />
    );
  }

  const scopedGroups = sessionFilterId
    ? groups.filter((g) => g.session_id === sessionFilterId)
    : groups;
  const nowMs = Date.now();
  const activeGroups = scopedGroups.filter((g) => isActiveTeamGroup(g));
  const needsYouGroups = scopedGroups.filter((g) => g.needs_you);
  const workingGroups = scopedGroups.filter((g) => isActiveTeamGroup(g) && !g.needs_you);
  const finishedTodayGroups = sortFinishedTeamGroups(
    scopedGroups.filter(
      (g) =>
        isSettledTeamGroup(g) &&
        !g.needs_you &&
        isTeamGroupFinishedToday(g, effectiveTimezone, nowMs),
    ),
  );
  const visibleGroupCount =
    needsYouGroups.length + workingGroups.length + finishedTodayGroups.length;
  const hasMoreFinished = finishedTodayGroups.length > TEAM_FINISHED_COLLAPSED_LIMIT;
  const visibleFinishedGroups = showAllFinished
    ? finishedTodayGroups
    : finishedTodayGroups.slice(0, TEAM_FINISHED_COLLAPSED_LIMIT);
  const isFinishedCountCapped =
    (!sessionFilterId && Boolean(recentCapped)) ||
    finishedTodayGroups.length >= TEAM_RECENT_SERVER_LIMIT;
  const finishedToggleLabel = showAllFinished
    ? 'Show fewer'
    : isFinishedCountCapped
      ? 'Show all'
      : `Show all ${finishedTodayGroups.length}`;
  const lastUpdatedLabel = formatTeamClockTime(
    lastUpdatedAt || scopedGroups[0]?.updated_at,
    effectiveTimezone,
  );

  const handleStopEverything = async () => {
    setStoppingAll(true);
    setStopAllError(null);
    try {
      await stopAllTeamWork(client, sessionFilterId);
      await onReload();
    } catch (err) {
      setStopAllError(formatTeamActionError(err));
    } finally {
      setStoppingAll(false);
    }
  };

  const handleTabChange = (tab: TeamTabId) => {
    if (tab === 'personas') {
      onOpenPersonas();
    }
  };

  return (
    <section className="team-page" data-testid="team-screen">
      <header className="team-page-header">
        <h1 className="team-page-title">Team</h1>
        {activeGroups.length > 0 ? (
          <Button
            variant="line"
            size="sm"
            icon={<StopCircleIcon size={15} />}
            busy={stoppingAll}
            testId="team-stop-everything"
            onClick={handleStopEverything}
          >
            {sessionFilterId ? 'Stop all in this chat' : 'Stop everything'}
          </Button>
        ) : null}
      </header>

      <ViewTabs<TeamTabId>
        ariaLabel="Team sections"
        activeId="working"
        tabs={[
          {
            id: 'working',
            label: 'Working now',
            count: activeGroups.length > 0 ? activeGroups.length : undefined,
          },
          { id: 'personas', label: 'Personas' },
        ]}
        onChange={handleTabChange}
        testId="team-view-tabs"
      />

      {stopAllError ? (
        <div className="team-action-error" role="alert">
          {stopAllError.userMessage}
        </div>
      ) : null}

      {loadError && visibleGroupCount > 0 && !disconnected ? (
        <div className="team-reload-banner" role="alert" data-testid="team-reload-error">
          <span>Couldn't refresh the work list.</span>
          <Button variant="line" size="sm" onClick={onReload}>
            Try again
          </Button>
        </div>
      ) : null}

      {disconnected ? (
        <LoadError
          variant="offline"
          title="Can't reach Aura"
          description="Work on your Aura server continues."
          lastUpdated={lastUpdatedLabel || undefined}
          retryLabel="Try again"
          onRetry={onReload}
          testId="team-offline-banner"
        />
      ) : null}

      {loading && visibleGroupCount === 0 ? (
        <Skeleton rows={3} label="Loading" testId="team-loading-skeleton" />
      ) : loadError && visibleGroupCount === 0 ? (
        <LoadError
          variant="failed"
          title="Couldn't load the work"
          description="The work itself is not affected. This is only the list."
          retryLabel="Try again"
          onRetry={onReload}
          testId="team-load-error"
        />
      ) : visibleGroupCount === 0 ? (
        <EmptyState
          title="Nobody is working right now"
          description="Give Aura a big job in any chat. It splits the work, and you can follow it here."
          action={{
            label: 'Start a chat',
            onClick: onStartChat,
          }}
          testId="team-empty-state"
        />
      ) : (
        <div className="team-sections">
          {needsYouGroups.length > 0 ? (
            <section className="team-section" aria-label="Needs you" data-testid="team-section-needs-you">
              <h2 className="team-section-heading">Needs you</h2>
              <div className="team-card-stack">
                {needsYouGroups.map((group) => (
                  <WorkCard
                    key={group.id}
                    group={group}
                    client={client}
                    deviceId={deviceId}
                    approvals={approvals}
                    showSessionName
                    onOpenTask={onSelectTask}
                    onOpenChat={onOpenChat}
                    onInspectWorktreeDiff={onInspectWorktreeDiff}
                    onResolveApproval={onResolveApproval}
                    onGroupMutated={onReload}
                  />
                ))}
              </div>
            </section>
          ) : null}

          {workingGroups.length > 0 ? (
            <section className="team-section" aria-label="Working" data-testid="team-section-working">
              <h2 className="team-section-heading">Working</h2>
              <div className="team-card-stack">
                {workingGroups.map((group) => (
                  <WorkCard
                    key={group.id}
                    group={group}
                    client={client}
                    deviceId={deviceId}
                    approvals={approvals}
                    showSessionName
                    onOpenTask={onSelectTask}
                    onOpenChat={onOpenChat}
                    onInspectWorktreeDiff={onInspectWorktreeDiff}
                    onResolveApproval={onResolveApproval}
                    onGroupMutated={onReload}
                  />
                ))}
              </div>
            </section>
          ) : null}

          {finishedTodayGroups.length > 0 ? (
            <section className="team-section" aria-label="Finished today" data-testid="team-section-finished">
              <h2 className="team-section-heading">Finished today</h2>
              <div className="team-card-stack">
                {visibleFinishedGroups.map((group) => (
                  <WorkCard
                    key={group.id}
                    group={group}
                    client={client}
                    deviceId={deviceId}
                    approvals={approvals}
                    showSessionName
                    onOpenTask={onSelectTask}
                    onOpenChat={onOpenChat}
                    onInspectWorktreeDiff={onInspectWorktreeDiff}
                    onResolveApproval={onResolveApproval}
                    onGroupMutated={onReload}
                  />
                ))}
              </div>
              {hasMoreFinished ? (
                <Button
                  variant="line"
                  size="md"
                  className="team-finished-toggle"
                  ariaExpanded={showAllFinished}
                  testId="team-finished-toggle"
                  onClick={() => setShowAllFinished((prev) => !prev)}
                >
                  {finishedToggleLabel}
                </Button>
              ) : null}
            </section>
          ) : null}
        </div>
      )}
    </section>
  );
}
