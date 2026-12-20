import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AuraApiError, AuraWorkspaceClient } from './api/client';
import type {
  ApprovalCard,
  CanvasInteractResponse,
  CanvasPanel,
  ClarificationItem,
  CommandCatalogResponse,
  DeliveryMode,
  ExecutionTarget,
  HubFrame,
  NodePresenceChangedPayload,
  NodeTarget,
  OperationPreviewResponse,
  PersonaSummary,
  SessionEvent,
  SessionListItem,
  SettingsSection,
  WebMeResponse,
  WorkspaceCheckpoint,
  WorkspaceNav,
} from './api/types';
import {
  ActivityIcon,
  AuraBrandMark,
  EditIcon,
  GitBranchIcon,
  InboxIcon,
  LayoutIcon,
  LogOutIcon,
  MessageSquareIcon,
  MicIcon,
  MoonIcon,
  PanelRightIcon,
  PlusIcon,
  ServerNodeIcon,
  SettingsIcon,
  ShieldAlertIcon,
  SidebarIcon,
  SunIcon,
  TrashIcon,
} from './components/Icons';
import { PasskeyModal } from './components/PasskeyModal';
import { CardSkeleton } from './components/PhaseProgress';
import type { TalkTranscriptEntry } from './components/TalkDrawer';
import { LoginScreen } from './features/auth/LoginScreen';
import { PairScreen } from './features/auth/PairScreen';
import { SetupWizard } from './features/auth/SetupWizard';
import { ChatWorkspace, type ChatTimelineItem } from './features/chat/ChatWorkspace';
import type { ComposerSubmitPayload } from './features/chat/Composer';
import type { OpsTab } from './features/ops/OperationsHubScreen';
import type { WorkbenchTab } from './features/workbench/CodingWorkbench';
import { generateNativeSessionId } from './platform/crypto';
import type { BinaryAudioFrame, RealtimeStatus, RealtimeTransport } from './platform/ws';

const CommandCenterScreen = lazy(() =>
  import('./features/agents/CommandCenterScreen').then((m) => ({ default: m.CommandCenterScreen })),
);
const CanvasSurface = lazy(() =>
  import('./features/canvas/CanvasSurface').then((m) => ({ default: m.CanvasSurface })),
);
const CodingWorkbench = lazy(() =>
  import('./features/workbench/CodingWorkbench').then((m) => ({ default: m.CodingWorkbench })),
);
const SettingsHub = lazy(() =>
  import('./features/settings/SettingsHub').then((m) => ({ default: m.SettingsHub })),
);
const OperationsHubScreen = lazy(() =>
  import('./features/ops/OperationsHubScreen').then((m) => ({ default: m.OperationsHubScreen })),
);

type AuthRoute = 'login' | 'pair' | 'setup' | null;
type DrawerTab = 'workbench' | 'canvas' | 'trace';

function parsePath(pathname: string): {
  authRoute: AuthRoute;
  nav: WorkspaceNav;
  sessionIdFromUrl?: string;
  settingsSection: SettingsSection;
  opsTab: OpsTab;
} {
  let clean = pathname || '/';
  if (clean === '/admin' || clean.startsWith('/admin/')) {
    clean = clean.replace(/^\/admin/, '/settings');
    if (typeof window !== 'undefined') {
      window.history.replaceState({}, '', clean);
    }
  }
  if (clean.startsWith('/setup')) {
    return { authRoute: 'setup', nav: 'chat', settingsSection: 'models', opsTab: 'inbox' };
  }
  if (clean.startsWith('/pair')) {
    return { authRoute: 'pair', nav: 'chat', settingsSection: 'models', opsTab: 'inbox' };
  }
  if (clean.startsWith('/login')) {
    return { authRoute: 'login', nav: 'chat', settingsSection: 'models', opsTab: 'inbox' };
  }
  if (clean.startsWith('/agents')) {
    return { authRoute: null, nav: 'agents', settingsSection: 'models', opsTab: 'inbox' };
  }
  if (clean.startsWith('/canvas')) {
    return { authRoute: null, nav: 'canvas', settingsSection: 'models', opsTab: 'inbox' };
  }
  if (clean.startsWith('/ops')) {
    const sub = clean.replace(/^\/ops\/?/, '').split('/')[0] as OpsTab;
    const validOps: OpsTab[] = ['inbox', 'nodes', 'reviewer', 'schedules', 'goals', 'panic'];
    return {
      authRoute: null,
      nav: sub === 'inbox' ? 'inbox' : 'ops',
      settingsSection: 'models',
      opsTab: validOps.includes(sub) ? sub : 'inbox',
    };
  }
  if (clean.startsWith('/settings')) {
    const sub = clean.replace(/^\/settings\/?/, '').split('/')[0] as SettingsSection;
    const validSettings: SettingsSection[] = [
      'models',
      'personas',
      'nodes',
      'mesh',
      'secrets',
      'channels',
      'security',
      'broadcast',
      'advanced',
      'revisions',
    ];
    return {
      authRoute: null,
      nav: 'settings',
      settingsSection: validSettings.includes(sub) ? sub : 'models',
      opsTab: 'inbox',
    };
  }
  const chatMatch = /^\/chat\/(.+)$/.exec(clean);
  return {
    authRoute: null,
    nav: 'chat',
    sessionIdFromUrl: chatMatch ? decodeURIComponent(chatMatch[1]) : undefined,
    settingsSection: 'models',
    opsTab: 'inbox',
  };
}

function extractEventText(payload?: Record<string, unknown>, directText?: string): string {
  if (directText) return directText;
  if (!payload || typeof payload !== 'object') return '';
  if (typeof payload.text === 'string' && payload.text) return payload.text;
  const content = payload.content as { parts?: Array<{ text?: string }> } | undefined;
  if (content && Array.isArray(content.parts)) {
    const joined = content.parts
      .map((p) => (typeof p?.text === 'string' ? p.text : ''))
      .filter(Boolean)
      .join('\n');
    if (joined) return joined;
  }
  if (Array.isArray(payload.parts)) {
    const joined = (payload.parts as Array<{ text?: string }>)
      .map((p) => (typeof p?.text === 'string' ? p.text : ''))
      .filter(Boolean)
      .join('\n');
    if (joined) return joined;
  }
  if (typeof payload.summary === 'string' && payload.summary) return payload.summary;
  if (typeof payload.output === 'string' && payload.output) return payload.output;
  if (typeof payload.error === 'string' && payload.error) return payload.error;
  return '';
}

function mapSessionEventsToTimeline(events: SessionEvent[]): ChatTimelineItem[] {
  const out: ChatTimelineItem[] = [];
  for (const ev of events) {
    const seq = ev.Sequence ?? ev.sequence ?? 0;
    const kind = String(ev.Kind ?? ev.kind ?? '');
    const author = String(ev.Author ?? ev.role ?? '').toLowerCase();
    const turnId = ev.TurnID ?? ev.turn_id;
    const createdAt = ev.CreatedAt ?? ev.created_at;
    const payload = (ev.Payload ?? ev.payload) as Record<string, unknown> | undefined;
    const text = extractEventText(payload, ev.text);
    const contentRole =
      typeof (payload?.content as { role?: unknown } | undefined)?.role === 'string'
        ? String((payload?.content as { role?: string }).role).toLowerCase()
        : '';
    const effectiveRole = author || contentRole;

    if (kind === 'user.message' || (kind === 'turn.message' && effectiveRole === 'user') || (!kind && effectiveRole === 'user')) {
      if (!text) continue;
      out.push({
        id: `ev-${seq}`,
        role: 'user',
        content: text,
        sequence: seq,
        turnId,
        createdAt,
      });
    } else if (
      kind === 'assistant.message' ||
      kind === 'message.completed' ||
      (kind === 'turn.message' && (effectiveRole === 'assistant' || effectiveRole === 'model' || effectiveRole !== 'user'))
    ) {
      if (!text) continue;
      out.push({
        id: `ev-${seq}`,
        role: 'assistant',
        content: text,
        sequence: seq,
        turnId,
        createdAt,
      });
    } else if (kind.startsWith('tool.') || ev.tool_name || typeof payload?.tool_name === 'string') {
      out.push({
        id: `ev-${seq}`,
        role: 'tool',
        toolName: ev.tool_name || (typeof payload?.tool_name === 'string' ? payload.tool_name : kind),
        content: text || JSON.stringify(payload || {}),
        isError: ev.is_error || Boolean(payload?.is_error) || kind === 'tool.failed',
        sequence: seq,
        turnId,
        createdAt,
      });
    }
  }
  return out;
}

interface TrustedUnlockModalState {
  title: string;
  description: string;
  domainLabel: string;
  previewLines?: string[];
  confirmLabel?: string;
  execute: () => Promise<void>;
}

export function App({ initialClient }: { initialClient?: AuraWorkspaceClient }) {
  const client = useMemo(() => initialClient || new AuraWorkspaceClient(), [initialClient]);

  const initialRoute = useMemo(
    () => parsePath(typeof window !== 'undefined' ? window.location.pathname : '/'),
    [],
  );

  const [authRoute, setAuthRoute] = useState<AuthRoute>(initialRoute.authRoute);
  const [nav, setNav] = useState<WorkspaceNav>(initialRoute.nav);
  const [settingsSection, setSettingsSection] = useState<SettingsSection>(initialRoute.settingsSection);
  const [opsTab, setOpsTab] = useState<OpsTab>(initialRoute.opsTab);
  const [theme, setTheme] = useState<'light' | 'dark'>('light');
  const [railCollapsed, setRailCollapsed] = useState(false);
  const [drawerOpen, setDrawerOpen] = useState(true);
  const [drawerTab, setDrawerTab] = useState<DrawerTab>('workbench');
  const [workbenchTab, setWorkbenchTab] = useState<WorkbenchTab>('files');
  const [workbenchWorktree, setWorkbenchWorktree] = useState('');

  const [booting, setBooting] = useState(true);
  const [me, setMe] = useState<WebMeResponse | null>(null);
  const [wsStatus, setWsStatus] = useState<RealtimeStatus>('closed');
  const [personas, setPersonas] = useState<PersonaSummary[]>([]);
  const [defaultAgentId, setDefaultAgentId] = useState('main');
  const [personaFilter, setPersonaFilter] = useState('');
  const [sessionSearch, setSessionSearch] = useState('');
  const [sessions, setSessions] = useState<SessionListItem[]>([]);
  const [activeSessionId, setActiveSessionId] = useState(initialRoute.sessionIdFromUrl || '');
  const [renamingSessionId, setRenamingSessionId] = useState<string | null>(null);
  const [renameDraft, setRenameDraft] = useState('');

  const [timeline, setTimeline] = useState<ChatTimelineItem[]>([]);
  const [latestSeq, setLatestSeq] = useState(0);
  const [activeTurnSessionId, setActiveTurnSessionId] = useState<string | null>(null);
  const [catalog, setCatalog] = useState<CommandCatalogResponse>({ commands: [], groups: [] });
  const [approvals, setApprovals] = useState<ApprovalCard[]>([]);
  const [clarifications, setClarifications] = useState<ClarificationItem[]>([]);
  const [canvasPanels, setCanvasPanels] = useState<CanvasPanel[]>([]);
  const [nodeTargets, setNodeTargets] = useState<NodeTarget[]>([]);
  const [executionTarget, setExecutionTarget] = useState<ExecutionTarget>({ mode: 'station' });
  const [latestActivityFrame, setLatestActivityFrame] = useState<HubFrame | null>(null);

  const [talkOpen, setTalkOpen] = useState(false);
  const [talkTranscripts, setTalkTranscripts] = useState<TalkTranscriptEntry[]>([]);
  const [inboundAudioFrame, setInboundAudioFrame] = useState<BinaryAudioFrame | null>(null);
  const [trustedModal, setTrustedModal] = useState<TrustedUnlockModalState | null>(null);
  const [globalNotice, setGlobalNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);

  const transportRef = useRef<RealtimeTransport | null>(null);
  const activeSessionRef = useRef(activeSessionId);
  activeSessionRef.current = activeSessionId;
  const latestSeqRef = useRef(latestSeq);
  latestSeqRef.current = latestSeq;

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme);
  }, [theme]);

  const navigate = useCallback((path: string) => {
    if (typeof window !== 'undefined' && window.location.pathname !== path) {
      window.history.pushState({}, '', path);
    }
    const parsed = parsePath(path);
    setAuthRoute(parsed.authRoute);
    setNav(parsed.nav);
    setSettingsSection(parsed.settingsSection);
    setOpsTab(parsed.opsTab);
    if (parsed.sessionIdFromUrl) {
      setActiveSessionId(parsed.sessionIdFromUrl);
    }
  }, []);

  const loadSessionEvents = useCallback(
    async (sid: string, afterSeq?: number) => {
      if (!sid) return;
      try {
        const page = await client.listSessionEvents(sid, afterSeq ? { afterSeq, limit: 200 } : { tail: true, limit: 100 });
        const mapped = mapSessionEventsToTimeline(page.events || []);
        setLatestSeq(page.latest_seq || 0);
        if (afterSeq) {
          setTimeline((prev) => {
            const existing = new Set(prev.map((i) => i.id));
            return [...prev, ...mapped.filter((m) => !existing.has(m.id))];
          });
        } else {
          setTimeline(mapped);
        }
      } catch {
        if (!afterSeq) {
          setTimeline([]);
          setLatestSeq(0);
        }
      }
    },
    [client],
  );

  useEffect(() => {
    const onPopState = () => {
      const parsed = parsePath(window.location.pathname);
      setAuthRoute(parsed.authRoute);
      setNav(parsed.nav);
      setSettingsSection(parsed.settingsSection);
      setOpsTab(parsed.opsTab);
      if (parsed.sessionIdFromUrl && parsed.sessionIdFromUrl !== activeSessionRef.current) {
        setActiveSessionId(parsed.sessionIdFromUrl);
        void loadSessionEvents(parsed.sessionIdFromUrl);
      }
    };
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, [loadSessionEvents]);

  const loadWorkspaceData = useCallback(async () => {
    const [personaRes, sessRes, appList, clarList, cmdCatalog, panelList, targetList] = await Promise.all([
      client.listPersonas().catch(() => ({ default_agent_id: 'main', personas: [] })),
      client.listSessions({ limit: 50 }).catch(() => ({ sessions: [], has_more: false })),
      client.listApprovals().catch(() => []),
      client.listClarifications().catch(() => []),
      client.getCommandCatalog().catch(() => ({ commands: [], groups: [] })),
      client.listCanvasPanels().catch(() => []),
      client.listNodeTargets().catch(() => []),
    ]);
    setDefaultAgentId(personaRes.default_agent_id || 'main');
    setPersonas(personaRes.personas || []);
    setSessions(sessRes.sessions || []);
    setApprovals(appList);
    setClarifications(clarList);
    setCatalog(cmdCatalog);
    setCanvasPanels(panelList);
    setNodeTargets(targetList);

    if (!activeSessionRef.current) {
      const firstSession = sessRes.sessions?.[0];
      const firstId = firstSession?.id || generateNativeSessionId(personaRes.default_agent_id || 'main');
      setActiveSessionId(firstId);
      setExecutionTarget(firstSession?.execution_target || { mode: 'station' });
      if (firstSession?.id) {
        await loadSessionEvents(firstId);
      }
    } else {
      const currentSession = sessRes.sessions?.find((s) => s.id === activeSessionRef.current);
      if (currentSession?.execution_target) {
        setExecutionTarget(currentSession.execution_target);
      }
      await loadSessionEvents(activeSessionRef.current);
    }
  }, [client, loadSessionEvents]);

  const hydrateSession = useCallback(async () => {
    setBooting(true);
    try {
      const profile = await client.getMe();
      setMe(profile);
      setAuthRoute(null);
      await loadWorkspaceData();
    } catch (err) {
      setMe(null);
      if (authRoute === null) {
        if (err instanceof AuraApiError && err.status === 401) {
          const setup = await client.getSetupStatus().catch(() => ({ unclaimed: false }));
          navigate(setup.unclaimed ? '/setup' : '/login');
        } else {
          navigate('/login');
        }
      }
    } finally {
      setBooting(false);
    }
  }, [client, authRoute, loadWorkspaceData, navigate]);

  useEffect(() => {
    if (authRoute === 'setup' || authRoute === 'pair' || authRoute === 'login') {
      setBooting(false);
      return;
    }
    void hydrateSession();
  }, [authRoute, hydrateSession]);

  useEffect(() => {
    if (!me) return;
    const transport = client.bridge.connectRealtime({
      onStatusChange: (st) => {
        setWsStatus(st);
        if (st === 'revoked') {
          setMe(null);
          navigate('/login');
        }
      },
      onSyncRequired: () => {
        if (activeSessionRef.current) {
          void loadSessionEvents(activeSessionRef.current, latestSeqRef.current || undefined);
        }
        void client.listApprovals().then(setApprovals).catch(() => undefined);
        void client.listClarifications().then(setClarifications).catch(() => undefined);
        void client.listCanvasPanels().then(setCanvasPanels).catch(() => undefined);
        void client.listNodeTargets().then(setNodeTargets).catch(() => undefined);
      },
      onAudio: (audioFrame) => {
        setInboundAudioFrame(audioFrame);
      },
      onFrame: (frame) => {
        const payload = (frame.payload || {}) as Record<string, unknown>;
        if (frame.stream === 'chat') {
          const sid = frame.session_id || String(payload.session_id || '');
          if (frame.type === 'session.updated' && sid) {
            setSessions((prev) =>
              prev.map((s) => (s.id === sid ? { ...s, title: String(payload.title || s.title || '') } : s)),
            );
            return;
          }
          if (frame.type === 'session.deleted' && sid) {
            setSessions((prev) => prev.filter((s) => s.id !== sid));
            return;
          }
          if (sid && sid !== activeSessionRef.current) return;

          if (frame.type === 'turn.accepted' || frame.type === 'turn.started' || frame.type === 'model.started') {
            setActiveTurnSessionId(sid);
          } else if (frame.type === 'model.delta' || frame.type === 'assistant.delta') {
            const delta = String(payload.text ?? payload.delta ?? '');
            const turnId = frame.turn_id || 'stream';
            setActiveTurnSessionId(sid);
            setTimeline((prev) => {
              const streamId = `stream-${turnId}`;
              const idx = prev.findIndex((i) => i.id === streamId);
              if (idx >= 0) {
                const next = [...prev];
                next[idx] = { ...next[idx], content: next[idx].content + delta, streaming: true };
                return next;
              }
              return [...prev, { id: streamId, role: 'assistant', content: delta, turnId, streaming: true }];
            });
          } else if (frame.type === 'message.completed' || frame.type === 'assistant.message') {
            const text = extractEventText(payload);
            const turnId = frame.turn_id || '';
            setTimeline((prev) => {
              const withoutStream = prev.filter((i) => i.id !== `stream-${turnId}`);
              return [
                ...withoutStream,
                {
                  id: `msg-${frame.session_seq || Date.now()}`,
                  role: 'assistant',
                  content: text,
                  turnId,
                  sequence: frame.session_seq,
                },
              ];
            });
          } else if (
            frame.type === 'tool.requested' ||
            frame.type === 'tool.started' ||
            frame.type === 'tool.completed' ||
            frame.type === 'tool.failed'
          ) {
            setTimeline((prev) => [
              ...prev,
              {
                id: `tool-${frame.ws_seq || Date.now()}-${Math.random()}`,
                role: 'tool',
                toolName: String(payload.tool_name || frame.type),
                content: extractEventText(payload) || frame.type,
                isError: frame.type === 'tool.failed' || Boolean(payload.is_error),
              },
            ]);
          } else if (frame.type === 'command.result' || frame.type === 'command.progress') {
            const lines = Array.isArray(payload.lines)
              ? (payload.lines as string[]).join('\n')
              : String(payload.message || '');
            setTimeline((prev) => [
              ...prev,
              {
                id: `cmd-${frame.ws_seq || Date.now()}`,
                role: 'system',
                content: lines || frame.type,
              },
            ]);
          } else if (frame.type === 'turn.completed' || frame.type === 'turn.failed' || frame.type === 'turn.cancelled') {
            setActiveTurnSessionId(null);
            setTimeline((prev) => prev.map((i) => (i.streaming ? { ...i, streaming: false } : i)));
            if (typeof frame.session_seq === 'number' && frame.session_seq > latestSeqRef.current) {
              setLatestSeq(frame.session_seq);
            }
          }
        } else if (frame.stream === 'approval') {
          if (frame.type === 'approval.opened' || frame.type === 'approval.created' || frame.type === 'approval.updated') {
            const card = payload as unknown as ApprovalCard;
            if (card.token_id) {
              setApprovals((prev) => {
                const rest = prev.filter((a) => a.token_id !== card.token_id);
                return card.state === 'pending' || card.state === 'opening' || !card.state ? [card, ...rest] : rest;
              });
              client.bridge.notify('Aura Approval Required', `${card.tool_name}: ${card.card_text}`);
            }
          } else if (frame.type === 'approval.settled' || frame.type === 'approval.resolved') {
            const tokenId = String(payload.token_id || '');
            setApprovals((prev) => prev.filter((a) => a.token_id !== tokenId));
          } else if (
            frame.type === 'clarification.opened' ||
            frame.type === 'clarification.created' ||
            frame.type === 'clarification.updated'
          ) {
            const item = payload as unknown as ClarificationItem;
            if (item.token_id) {
              setClarifications((prev) => [item, ...prev.filter((c) => c.token_id !== item.token_id)]);
            }
          } else if (frame.type === 'clarification.settled' || frame.type === 'clarification.resolved') {
            const tokenId = String(payload.token_id || '');
            setClarifications((prev) => prev.filter((c) => c.token_id !== tokenId));
          }
        } else if (frame.stream === 'canvas') {
          if (
            frame.type === 'canvas.panel.upserted' ||
            frame.type === 'panel.upserted' ||
            frame.type === 'panel.updated'
          ) {
            const panel = (payload.panel || payload) as unknown as CanvasPanel;
            if (panel && panel.id) {
              setCanvasPanels((prev) => [panel, ...prev.filter((p) => p.id !== panel.id)]);
            }
          } else if (frame.type === 'canvas.panel.dismissed' || frame.type === 'panel.dismissed') {
            const id = String(payload.panel_id || payload.id || '');
            setCanvasPanels((prev) => prev.filter((p) => p.id !== id));
          }
        } else if (frame.stream === 'activity') {
          setLatestActivityFrame(frame);
        } else if (frame.stream === 'system' && frame.type === 'node.presence.changed') {
          const presence = payload as unknown as NodePresenceChangedPayload;
          if (presence.device_id) {
            setNodeTargets((prev) => {
              const idx = prev.findIndex((n) => n.device_id === presence.device_id);
              if (idx >= 0) {
                const next = [...prev];
                next[idx] = {
                  ...next[idx],
                  name: presence.name ?? next[idx].name,
                  device_role: presence.device_role ?? next[idx].device_role,
                  os_platform: presence.os_platform ?? next[idx].os_platform,
                  online: presence.online,
                  remote_exec_enabled: presence.remote_exec_enabled ?? next[idx].remote_exec_enabled,
                  panic_halted: presence.panic_halted ?? next[idx].panic_halted,
                  sandbox_posture: presence.sandbox_posture ?? next[idx].sandbox_posture,
                  manifest_drift: presence.manifest_drift ?? next[idx].manifest_drift,
                  workspaces: presence.workspaces ?? next[idx].workspaces,
                };
                return next;
              }
              return [
                ...prev,
                {
                  device_id: presence.device_id,
                  name: presence.name || presence.device_id,
                  device_role: presence.device_role || 'executor',
                  os_platform: presence.os_platform || 'linux',
                  online: presence.online,
                  remote_exec_enabled: presence.remote_exec_enabled ?? true,
                  panic_halted: presence.panic_halted ?? false,
                  sandbox_posture: presence.sandbox_posture || 'host_os_core',
                  manifest_drift: presence.manifest_drift,
                  workspaces: presence.workspaces || [],
                },
              ];
            });
          }
        } else if (frame.stream === 'audio') {
          if (frame.type === 'transcript' || frame.type === 'talk.transcript') {
            const text = String(payload.text || '');
            if (text) {
              setTalkTranscripts((prev) => [
                ...prev,
                {
                  id: `tr-${Date.now()}-${Math.random()}`,
                  role: payload.role === 'assistant' ? 'assistant' : 'user',
                  text,
                },
              ]);
            }
          }
        }
      },
    });
    transportRef.current = transport;
    return () => {
      transport.close();
      transportRef.current = null;
    };
  }, [me, client, loadSessionEvents, navigate]);

  const activeSession = sessions.find((s) => s.id === activeSessionId) || null;
  const activePersona =
    personas.find((p) => p.id === (activeSession?.agent_id || defaultAgentId)) ||
    personas[0] || { id: defaultAgentId, name: 'Aura', is_default: true };

  const filteredSessions = useMemo(() => {
    const q = sessionSearch.trim().toLowerCase();
    return sessions.filter((s) => {
      if (personaFilter && s.agent_id !== personaFilter) return false;
      if (!q) return true;
      return (
        (s.title || '').toLowerCase().includes(q) ||
        (s.preview || '').toLowerCase().includes(q) ||
        s.id.toLowerCase().includes(q)
      );
    });
  }, [sessions, personaFilter, sessionSearch]);

  const handleSelectSession = async (sid: string) => {
    setActiveSessionId(sid);
    const chosen = sessions.find((s) => s.id === sid);
    setExecutionTarget(chosen?.execution_target || { mode: 'station' });
    setNav('chat');
    if (typeof window !== 'undefined') {
      window.history.pushState({}, '', `/chat/${encodeURIComponent(sid)}`);
    }
    await loadSessionEvents(sid);
  };

  const handleNewChat = () => {
    const agent = personaFilter || defaultAgentId || 'main';
    const nextId = generateNativeSessionId(agent);
    setActiveSessionId(nextId);
    setExecutionTarget({ mode: 'station' });
    setTimeline([]);
    setLatestSeq(0);
    setNav('chat');
    if (typeof window !== 'undefined') {
      window.history.pushState({}, '', `/chat/${encodeURIComponent(nextId)}`);
    }
  };

  const handleChangeExecutionTarget = async (target: ExecutionTarget) => {
    setExecutionTarget(target);
    if (!activeSessionId) return;
    setSessions((prev) =>
      prev.map((s) => (s.id === activeSessionId ? { ...s, execution_target: target } : s)),
    );
    await client.updateSessionTarget(activeSessionId, target).catch(() => undefined);
  };

  const handleChatOnNode = (node: NodeTarget) => {
    const enabledWorkspaces = (node.workspaces || []).filter((w) => w.owner_enabled);
    const workspaceAlias = enabledWorkspaces.length === 1 ? enabledWorkspaces[0].workspace_alias : undefined;
    const nextTarget: ExecutionTarget = {
      mode: 'node',
      device_id: node.device_id,
      workspace_alias: workspaceAlias,
    };
    void handleChangeExecutionTarget(nextTarget);
    navigate('/chat');
  };

  const handleRenameSession = async (sid: string) => {
    const nextTitle = renameDraft.trim();
    setRenamingSessionId(null);
    if (!nextTitle) return;
    await client.setSessionTitle(sid, nextTitle);
    setSessions((prev) => prev.map((s) => (s.id === sid ? { ...s, title: nextTitle, title_locked: true } : s)));
  };

  const handleForkSession = async (sid: string) => {
    const forked = await client.forkSession(sid);
    const list = await client.listSessions({ limit: 50 });
    setSessions(list.sessions || []);
    await handleSelectSession(forked.session_id);
  };

  const handleDeleteSession = async (sid: string) => {
    await client.deleteSession(sid, false);
    const remaining = sessions.filter((s) => s.id !== sid);
    setSessions(remaining);
    if (activeSessionId === sid) {
      if (remaining[0]) {
        await handleSelectSession(remaining[0].id);
      } else {
        handleNewChat();
      }
    }
  };

  const handleSendMessage = async (payload: ComposerSubmitPayload) => {
    const sid = activeSessionId || generateNativeSessionId(defaultAgentId);
    if (!activeSessionId) setActiveSessionId(sid);

    const localId = `local-${Date.now()}`;
    if (payload.text) {
      setTimeline((prev) => [
        ...prev,
        { id: localId, role: 'user', content: payload.text },
      ]);
    }
    setActiveTurnSessionId(sid);
    try {
      const res = await client.sendMessage(sid, {
        text: payload.text,
        attachment_ids: payload.attachmentIds.length ? payload.attachmentIds : undefined,
        tier_hint: payload.tierHint || undefined,
        effort_hint: payload.effortHint || undefined,
        skill: payload.skill || undefined,
        execution_target: payload.executionTarget,
      });
      if (res.kind === 'command') {
        setActiveTurnSessionId(null);
        setTimeline((prev) => [
          ...prev,
          { id: `cmd-res-${Date.now()}`, role: 'system', content: (res.lines || []).join('\n') },
        ]);
        if (res.switch_session_id) {
          await handleSelectSession(res.switch_session_id);
        }
      }
      if (!sessions.some((s) => s.id === sid)) {
        const list = await client.listSessions({ limit: 50 }).catch(() => ({ sessions: [] }));
        if (list.sessions.length > 0) setSessions(list.sessions);
      }
    } catch (err) {
      setActiveTurnSessionId(null);
      setTimeline((prev) => prev.filter((item) => item.id !== localId));
      if (
        err instanceof AuraApiError &&
        err.status === 409 &&
        payload.executionTarget.mode === 'node' &&
        (err.code === 'remote_node_offline' || err.code === 'remote_node_halted')
      ) {
        const targetId = payload.executionTarget.device_id;
        setNodeTargets((prev) =>
          prev.map((n) =>
            n.device_id === targetId
              ? {
                  ...n,
                  online: err.code === 'remote_node_offline' ? false : n.online,
                  panic_halted: err.code === 'remote_node_halted' ? true : n.panic_halted,
                }
              : n,
          ),
        );
      }
      throw err;
    }
  };

  const handleResolveApproval = async (
    card: ApprovalCard,
    action: 'approve' | 'deny' | 'allow_standing' | 'allow_scoped',
  ) => {
    if (action === 'deny' || !card.unlock_required) {
      await client.resolveApproval(card.token_id, {
        action,
        arguments_digest: card.arguments_digest,
        preview_digest: card.preview_digest,
      });
      setApprovals((prev) => prev.filter((a) => a.token_id !== card.token_id));
      return;
    }
    const ch = await client.challengeApproval(card.token_id, action);
    const proof = await client.bridge.signUnlockChallenge({
      domain: 'approval',
      nonce: ch.nonce,
      deviceId: ch.device_id || me?.device_id || '',
      tokenId: card.token_id,
      action,
      argumentsDigest: card.arguments_digest,
      previewDigest: card.preview_digest,
      webauthnOptions: ch.webauthn_options,
    });
    await client.resolveApproval(card.token_id, {
      action,
      arguments_digest: card.arguments_digest,
      preview_digest: card.preview_digest,
      unlock_proof: proof,
    });
    setApprovals((prev) => prev.filter((a) => a.token_id !== card.token_id));
  };

  const handleAnswerClarification = async (item: ClarificationItem, freeText: string) => {
    await client.answerClarification(item.token_id, { free_text: freeText, status: 'answered' });
    setClarifications((prev) => prev.filter((c) => c.token_id !== item.token_id));
  };

  const handleConfirmRewind = async (checkpoint: WorkspaceCheckpoint, preview: OperationPreviewResponse) => {
    setTrustedModal({
      title: `Confirm /rewind to ${checkpoint.id}`,
      description: 'Hardware Passkey or device key verification is required to rewind workspace state.',
      domainLabel: 'aura-operation-unlock-v1',
      previewLines: preview.lines,
      confirmLabel: 'Unlock & Rewind',
      execute: async () => {
        const challenge =
          preview.unlock_challenge ||
          (await client.challengeOperation('sessions.rewind', preview.request_digest, preview.preview_digest));
        const proof = await client.bridge.signUnlockChallenge({
          domain: 'operation',
          nonce: challenge.nonce,
          deviceId: challenge.device_id || me?.device_id || '',
          operationId: 'sessions.rewind',
          requestDigest: preview.request_digest,
          previewDigest: preview.preview_digest,
          webauthnOptions: challenge.webauthn_options || preview.webauthn_options,
        });
        await client.executeOperation('sessions.rewind', {
          input: preview.input || { target: checkpoint.id },
          session_id: activeSessionId,
          preview_digest: preview.preview_digest,
          unlock_proof: proof,
        });
        setTrustedModal(null);
        setGlobalNotice({ kind: 'success', text: `Workspace rewound to checkpoint ${checkpoint.id}.` });
      },
    });
  };

  const handleCanvasUnlockRequired = (res: CanvasInteractResponse) => {
    if (!res.operation_id) return;
    const opId = res.operation_id;
    setTrustedModal({
      title: `Confirm Panel Operation: ${opId}`,
      description: 'Agent panel requested a privileged operation. Confirm in trusted operator chrome to execute.',
      domainLabel: 'aura-operation-unlock-v1',
      confirmLabel: 'Verify & Execute Operation',
      execute: async () => {
        const preview = await client.previewOperation(opId, res.operation_input || {}, res.session_id || activeSessionId);
        const challenge =
          preview.unlock_challenge ||
          (await client.challengeOperation(opId, preview.request_digest, preview.preview_digest));
        const proof = await client.bridge.signUnlockChallenge({
          domain: 'operation',
          nonce: challenge.nonce,
          deviceId: challenge.device_id || me?.device_id || '',
          operationId: opId,
          requestDigest: preview.request_digest,
          previewDigest: preview.preview_digest,
          webauthnOptions: challenge.webauthn_options || preview.webauthn_options,
        });
        await client.executeOperation(opId, {
          input: preview.input,
          session_id: res.session_id || activeSessionId,
          preview_digest: preview.preview_digest,
          unlock_proof: proof,
        });
        setTrustedModal(null);
        setGlobalNotice({ kind: 'success', text: `Executed operation ${opId}.` });
      },
    });
  };

  const handleDesktopPanic = async (sessionId: string) => {
    transportRef.current?.sendFrame({
      stream: 'desktop',
      type: 'desktop.control.abort',
      session_id: sessionId,
      payload: { reason: 'operator_panic' },
    });
    await client.abortDesktopSession(sessionId, 'operator_panic').catch(() => undefined);
    if (activeSessionId) {
      await client.cancelSession(activeSessionId).catch(() => undefined);
    }
    if (client.bridge.triggerPanicKillSwitch) {
      await client.bridge.triggerPanicKillSwitch();
    }
  };

  if (authRoute === 'setup') {
    return (
      <SetupWizard
        client={client}
        onComplete={async () => {
          navigate('/');
          await hydrateSession();
        }}
        onAlreadyClaimed={() => navigate('/login')}
      />
    );
  }

  if (authRoute === 'pair') {
    return (
      <PairScreen
        client={client}
        onAuthenticated={async () => {
          navigate('/');
          await hydrateSession();
        }}
        onNavigate={navigate}
      />
    );
  }

  if (authRoute === 'login') {
    return (
      <LoginScreen
        client={client}
        onAuthenticated={async () => {
          navigate('/');
          await hydrateSession();
        }}
        onNavigate={navigate}
      />
    );
  }

  if (booting || !me) {
    return (
      <div className="wizard-shell">
        <div className="wizard-card">
          <CardSkeleton label="Connecting to Aura Workspace" />
        </div>
      </div>
    );
  }

  const inboxCount = approvals.length + clarifications.length;
  const toolLogs = timeline.filter((i) => i.role === 'tool');
  const shellClasses = [
    'workspace-shell',
    railCollapsed ? 'rail-collapsed' : '',
    drawerOpen && nav === 'chat' ? 'workbench-open' : '',
  ]
    .filter(Boolean)
    .join(' ');

  return (
    <div className={shellClasses} data-testid="workspace-shell">
      <aside className="left-rail" aria-label="Workspace Navigation">
        <div className="rail-header">
          <div className="brand-mark">
            <div className="brand-glyph">
              <AuraBrandMark size={32} />
            </div>
            {!railCollapsed && (
              <div>
                <div className="brand-title">Aura</div>
                <div className="brand-sub">{me.device_name}</div>
              </div>
            )}
          </div>
          <button
            type="button"
            className="btn btn-ghost btn-icon"
            aria-label={railCollapsed ? 'Expand sidebar' : 'Collapse sidebar'}
            onClick={() => setRailCollapsed((v) => !v)}
          >
            <SidebarIcon size={16} />
          </button>
        </div>

        {!railCollapsed && (
          <div className="connection-pill" data-testid="connection-status-pill">
            <span
              className={`status-dot ${
                wsStatus === 'connected' ? 'online' : wsStatus === 'reconnecting' ? 'warn' : 'danger'
              }`}
            />
            <span style={{ flex: 1, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
              {me.mesh_status?.enabled
                ? `${me.mesh_status.role === 'standby' ? 'Standby' : 'Primary'} · Mesh`
                : client.bridge.mode === 'tauri'
                  ? 'Desktop · Local'
                  : 'Web · Secure'}
            </span>
            {me.profile && <span className="badge mono">{me.profile}</span>}
          </div>
        )}

        <nav className="rail-primary-nav" aria-label="Primary sections">
          {(
            [
              { id: 'chat', label: 'Chat', path: '/chat', icon: <MessageSquareIcon size={16} /> },
              { id: 'agents', label: 'Live Agents', path: '/agents', icon: <ActivityIcon size={16} /> },
              { id: 'canvas', label: 'Canvas', path: '/canvas', icon: <LayoutIcon size={16} /> },
              { id: 'inbox', label: 'Inbox & Approvals', path: '/ops/inbox', icon: <InboxIcon size={16} />, badge: inboxCount },
              { id: 'ops', label: 'Operations', path: '/ops/nodes', icon: <ShieldAlertIcon size={16} /> },
              { id: 'settings', label: 'Settings', path: '/settings/models', icon: <SettingsIcon size={16} /> },
            ] as const
          ).map((item) => (
            <button
              key={item.id}
              type="button"
              className="nav-item"
              aria-current={nav === item.id ? 'page' : undefined}
              onClick={() => navigate(item.path)}
            >
              <span className="nav-item-left">
                {item.icon}
                {!railCollapsed && <span>{item.label}</span>}
              </span>
              {!railCollapsed && 'badge' in item && item.badge > 0 && (
                <span className="badge badge-warn mono" data-testid="inbox-badge">
                  {item.badge}
                </span>
              )}
            </button>
          ))}
        </nav>

        {!railCollapsed && (
          <div className="sessions-pane" aria-label="Session history">
            <div className="sessions-controls">
              <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                <button type="button" className="btn btn-primary btn-sm" style={{ flex: 1 }} onClick={handleNewChat}>
                  <PlusIcon size={14} />
                  <span>New Chat</span>
                </button>
              </div>
              <input
                className="input input-sm"
                aria-label="Search sessions"
                placeholder="Search sessions..."
                value={sessionSearch}
                onChange={(e) => setSessionSearch(e.target.value)}
              />
              {personas.length > 1 && (
                <select
                  className="select select-sm"
                  aria-label="Filter by persona"
                  value={personaFilter}
                  onChange={(e) => setPersonaFilter(e.target.value)}
                >
                  <option value="">All Personas</option>
                  {personas.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </select>
              )}
            </div>

            <div className="sessions-list" data-testid="sessions-list">
              {filteredSessions.map((s) => (
                <div
                  key={s.id}
                  className={`session-row ${s.id === activeSessionId ? 'active' : ''}`}
                  data-testid={`session-item-${s.id}`}
                >
                  {renamingSessionId === s.id ? (
                    <input
                      className="input input-sm"
                      aria-label="Rename session title"
                      value={renameDraft}
                      autoFocus
                      onChange={(e) => setRenameDraft(e.target.value)}
                      onBlur={() => void handleRenameSession(s.id)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter') void handleRenameSession(s.id);
                        if (e.key === 'Escape') setRenamingSessionId(null);
                      }}
                    />
                  ) : (
                    <>
                      <button type="button" className="session-row-btn" onClick={() => void handleSelectSession(s.id)}>
                        <span className="session-row-title">{s.title || s.preview || 'Untitled Session'}</span>
                        <span className="session-row-meta mono">
                          <span>{s.agent_id}</span>
                        </span>
                      </button>
                      <div className="session-row-actions">
                        <button
                          type="button"
                          className="btn btn-ghost btn-icon"
                          style={{ minWidth: 26, minHeight: 26 }}
                          aria-label={`Rename ${s.title || s.id}`}
                          onClick={() => {
                            setRenamingSessionId(s.id);
                            setRenameDraft(s.title || '');
                          }}
                        >
                          <EditIcon size={13} />
                        </button>
                        <button
                          type="button"
                          className="btn btn-ghost btn-icon"
                          style={{ minWidth: 26, minHeight: 26 }}
                          aria-label={`Fork ${s.title || s.id}`}
                          onClick={() => void handleForkSession(s.id)}
                        >
                          <GitBranchIcon size={13} />
                        </button>
                        <button
                          type="button"
                          className="btn btn-ghost btn-icon"
                          style={{ minWidth: 26, minHeight: 26 }}
                          aria-label={`Delete ${s.title || s.id}`}
                          onClick={() => void handleDeleteSession(s.id)}
                        >
                          <TrashIcon size={13} />
                        </button>
                      </div>
                    </>
                  )}
                </div>
              ))}
            </div>
          </div>
        )}

        <div className="rail-footer">
          <button
            type="button"
            className="btn btn-ghost btn-icon"
            aria-label={theme === 'light' ? 'Switch to dark theme' : 'Switch to light theme'}
            onClick={() => setTheme((t) => (t === 'light' ? 'dark' : 'light'))}
          >
            {theme === 'light' ? <MoonIcon size={16} /> : <SunIcon size={16} />}
          </button>
          {!railCollapsed && (
            <>
              <button
                type="button"
                className="btn btn-ghost btn-icon"
                aria-label="Toggle Talk Mode"
                onClick={() => {
                  setNav('chat');
                  setTalkOpen((v) => !v);
                }}
              >
                <MicIcon size={16} />
              </button>
              <button
                type="button"
                className="btn btn-ghost btn-icon"
                aria-label="Sign out"
                onClick={() => {
                  void client.logout().finally(() => {
                    setMe(null);
                    navigate('/login');
                  });
                }}
              >
                <LogOutIcon size={16} />
              </button>
            </>
          )}
        </div>
      </aside>

      <div className="center-stage">
        <header className="stage-topbar">
          <div className="topbar-meta">
            <strong>
              {nav === 'chat'
                ? activeSession?.title || `Chat · ${activePersona.name}`
                : nav === 'agents'
                  ? 'Command Center'
                  : nav === 'canvas'
                    ? 'Interactive Canvas'
                    : nav === 'inbox' || nav === 'ops'
                      ? 'Operations Hub'
                      : 'Control Plane Settings'}
            </strong>
            {me.safe_mode && <span className="badge badge-danger">SAFE MODE</span>}
            {me.mesh_status?.enabled && (
              <span className="badge badge-global mono">
                <ServerNodeIcon size={11} /> {me.mesh_status.node_name} ({me.mesh_status.role})
              </span>
            )}
          </div>
          <div className="row-actions">
            {nav === 'chat' && (
              <button
                type="button"
                className="btn btn-sm"
                aria-label="Toggle Workbench Drawer"
                onClick={() => setDrawerOpen((v) => !v)}
              >
                <PanelRightIcon size={15} />
                <span>{drawerOpen ? 'Hide Workbench' : 'Workbench'}</span>
              </button>
            )}
          </div>
        </header>

        {globalNotice && (
          <div style={{ padding: '10px 24px 0' }}>
            <div className={`banner ${globalNotice.kind === 'success' ? 'banner-success' : 'banner-danger'}`} role="status">
              <span>{globalNotice.text}</span>
              <button type="button" className="btn btn-ghost btn-sm" onClick={() => setGlobalNotice(null)}>
                Dismiss
              </button>
            </div>
          </div>
        )}

        {nav === 'chat' ? (
          <ChatWorkspace
            sessionId={activeSessionId}
            sessionTitle={activeSession?.title || ''}
            personaName={activePersona.name}
            items={timeline}
            turnActive={activeTurnSessionId === activeSessionId && activeSessionId !== ''}
            deliveryMode={activeSession?.delivery_mode || 'queue'}
            catalog={catalog}
            nodeTargets={nodeTargets}
            executionTarget={executionTarget}
            onChangeExecutionTarget={handleChangeExecutionTarget}
            onCheckNode={() => navigate('/ops/nodes')}
            approvals={approvals}
            clarifications={clarifications}
            talkOpen={talkOpen}
            talkTranscripts={talkTranscripts}
            inboundAudioFrame={inboundAudioFrame}
            transport={transportRef.current}
            onChangeDeliveryMode={async (mode: DeliveryMode) => {
              if (!activeSessionId) return;
              await client.setSessionMode(activeSessionId, mode);
              setSessions((prev) => prev.map((s) => (s.id === activeSessionId ? { ...s, delivery_mode: mode } : s)));
            }}
            onUploadAttachment={(file) => client.uploadAttachment(activeSessionId, file)}
            onSubmit={handleSendMessage}
            onCancelTurn={async () => {
              if (!activeSessionId) return;
              await client.cancelSession(activeSessionId);
              setActiveTurnSessionId(null);
            }}
            onResolveApproval={handleResolveApproval}
            onAnswerClarification={handleAnswerClarification}
            onOpenRewind={() => {
              setDrawerOpen(true);
              setDrawerTab('workbench');
              setWorkbenchTab('checkpoints');
            }}
            onToggleTalk={() => setTalkOpen((v) => !v)}
            onCloseTalk={() => setTalkOpen(false)}
          />
        ) : (
          <main className="stage-scroll">
            <div className="content-body">
              <Suspense fallback={<CardSkeleton />}>
                {nav === 'agents' && (
                  <CommandCenterScreen
                    client={client}
                    latestActivityFrame={latestActivityFrame}
                    onInspectWorktreeDiff={(branch) => {
                      setWorkbenchWorktree(branch);
                      setWorkbenchTab('diff');
                      setDrawerTab('workbench');
                      setDrawerOpen(true);
                      navigate('/chat');
                    }}
                  />
                )}
                {nav === 'canvas' && (
                  <CanvasSurface
                    client={client}
                    panels={canvasPanels}
                    activeSessionId={activeSessionId}
                    onPanelUpdated={(panel) =>
                      setCanvasPanels((prev) => [panel, ...prev.filter((p) => p.id !== panel.id)])
                    }
                    onPanelDismissed={(panelId) => setCanvasPanels((prev) => prev.filter((p) => p.id !== panelId))}
                    onUnlockRequired={handleCanvasUnlockRequired}
                  />
                )}
                {(nav === 'inbox' || nav === 'ops') && (
                  <OperationsHubScreen
                    client={client}
                    me={me}
                    initialTab={nav === 'inbox' ? 'inbox' : opsTab}
                    approvals={approvals}
                    clarifications={clarifications}
                    nodeTargets={nodeTargets}
                    activeSessionId={activeSessionId}
                    onResolveApproval={handleResolveApproval}
                    onAnswerClarification={handleAnswerClarification}
                    onDesktopPanic={handleDesktopPanic}
                    onChatOnNode={handleChatOnNode}
                    onTargetsUpdated={setNodeTargets}
                    onOpenNodesSettings={() => navigate('/settings/nodes')}
                  />
                )}
                {nav === 'settings' && (
                  <SettingsHub
                    client={client}
                    initialSection={settingsSection}
                    meshStatus={me.mesh_status}
                    nodeTargets={nodeTargets}
                    onTargetsUpdated={setNodeTargets}
                    onSectionChange={(sec) => {
                      setSettingsSection(sec);
                      if (typeof window !== 'undefined') {
                        window.history.replaceState({}, '', `/settings/${sec}`);
                      }
                    }}
                  />
                )}
              </Suspense>
            </div>
          </main>
        )}
      </div>

      {drawerOpen && nav === 'chat' && (
        <aside className="workbench-drawer" aria-label="Right Workbench Drawer" data-testid="right-workbench-drawer">
          <div className="workbench-tabs" role="tablist">
            {(
              [
                { id: 'workbench', label: 'Coding Workbench' },
                { id: 'canvas', label: `Canvas (${canvasPanels.length})` },
                { id: 'trace', label: 'Live Agents' },
              ] as const
            ).map((t) => (
              <button
                key={t.id}
                type="button"
                role="tab"
                aria-selected={drawerTab === t.id}
                className={`btn btn-sm ${drawerTab === t.id ? 'btn-primary' : 'btn-ghost'}`}
                onClick={() => setDrawerTab(t.id)}
              >
                {t.label}
              </button>
            ))}
          </div>
          <div className="workbench-body">
            <Suspense fallback={<CardSkeleton label="Loading drawer" />}>
              {drawerTab === 'workbench' && (
                <CodingWorkbench
                  client={client}
                  sessionId={activeSessionId}
                  initialTab={workbenchTab}
                  initialWorktreeBranch={workbenchWorktree}
                  toolLogs={toolLogs}
                  onConfirmRewind={handleConfirmRewind}
                />
              )}
              {drawerTab === 'canvas' && (
                <CanvasSurface
                  client={client}
                  panels={canvasPanels}
                  activeSessionId={activeSessionId}
                  onPanelUpdated={(panel) =>
                    setCanvasPanels((prev) => [panel, ...prev.filter((p) => p.id !== panel.id)])
                  }
                  onPanelDismissed={(panelId) => setCanvasPanels((prev) => prev.filter((p) => p.id !== panelId))}
                  onUnlockRequired={handleCanvasUnlockRequired}
                />
              )}
              {drawerTab === 'trace' && (
                <CommandCenterScreen
                  client={client}
                  latestActivityFrame={latestActivityFrame}
                  onInspectWorktreeDiff={(branch) => {
                    setWorkbenchWorktree(branch);
                    setWorkbenchTab('diff');
                    setDrawerTab('workbench');
                  }}
                />
              )}
            </Suspense>
          </div>
        </aside>
      )}

      <PasskeyModal
        open={trustedModal !== null}
        title={trustedModal?.title || ''}
        description={trustedModal?.description || ''}
        domainLabel={trustedModal?.domainLabel}
        previewLines={trustedModal?.previewLines}
        confirmLabel={trustedModal?.confirmLabel}
        onConfirm={async () => {
          if (trustedModal) {
            await trustedModal.execute();
          }
        }}
        onCancel={() => setTrustedModal(null)}
      />
    </div>
  );
}
