import { Suspense, lazy, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AuraApiError, AuraWorkspaceClient } from './api/client';
import type {
  ApprovalCard,
  ApprovalResolveAction,
  AskAboutContext,
  CanvasInteractResponse,
  CanvasPanel,
  ClarificationItem,
  CommandCatalogResponse,
  DeliveryMode,
  HubFrame,
  InboxChangedPayload,
  InboxItem,
  NodePresenceChangedPayload,
  NodeTarget,
  OperationChallenge,
  OperationPreviewResponse,
  PersonaSummary,
  ProjectChangedPayload,
  ProjectView,
  SessionEvent,
  SessionListItem,
  SessionRevokedPayload,
  SettingsSection,
  SetupProgressResponse,
  TeamGroup,
  UnlockProof,
  WebAuthnRequestOptions,
  WebBrowserLoginPendingPayload,
  WebMeResponse,
  WorkspaceCheckpoint,
  WorkspaceNav,
} from './api/types';
import { AddProjectModal } from './components/AddProjectModal';
import {
  ArrowRightLeftIcon,
  AuraBrandMark,
  ChevronDownIcon,
  ChevronRightIcon,
  EditIcon,
  FingerprintIcon,
  FolderPlusIcon,
  GitBranchIcon,
  InboxIcon,
  LayoutIcon,
  LogOutIcon,
  MessageSquareIcon,
  MicIcon,
  MoonIcon,
  PanelRightIcon,
  PinIcon,
  PlusIcon,
  PuzzleIcon,
  ServerNodeIcon,
  SettingsIcon,
  ShieldAlertIcon,
  SidebarIcon,
  SunIcon,
  TrashIcon,
  UsersIcon,
  XIcon,
} from './components/Icons';
import { PasskeyModal } from './components/PasskeyModal';
import { ConfirmDialog } from './components/ConfirmDialog';
import { CardSkeleton } from './components/PhaseProgress';
import { SplitPaneHandle } from './components/SplitPaneHandle';
import type { TalkSpeakTextEvent, TalkStartedEvent, TalkTranscriptEntry } from './components/TalkDrawer';
import { CLARIFICATION_MULTI_DONE_SENTINEL } from './components/TrustedApprovalOverlay';
import { BrowserLoginApprovalModal } from './features/auth/BrowserLoginModal';
import { DesktopProfileConnectScreen } from './features/auth/DesktopProfileConnectScreen';
import { LoginScreen } from './features/auth/LoginScreen';
import { SetupWizard, type SetupInitialMode, type SetupReadyTarget } from './features/auth/SetupWizard';
import {
  clearAllEncryptedDrafts,
  clearInMemoryDraftKey,
  setInMemoryDraftKey,
} from './features/auth/draftStorage';
import {
  captureReturnUrlFromWindow,
  clearAuthNotice,
  dismissPasskeyPrompt,
  isPasskeyPromptDismissed,
  readAuthNotice,
  sanitizeAuthError,
  sanitizeReturnUrl,
  saveAuthNotice,
  setPasskeyHint,
} from './features/auth/returnUrl';
import type { BudgetFailureInfo } from './features/chat/BudgetLimitCard';
import {
  ChatWorkspace,
  isSafeRasterImageMime,
  normalizeMimeType,
  type ChatAttachmentItem,
  type ChatTimelineItem,
} from './features/chat/ChatWorkspace';
import type { ComposerSkillOption, ComposerSubmitPayload } from './features/chat/Composer';
import { normalizeOpsTab, type OpsTab } from './features/ops/operationParsers';
import {
  ProjectGlyph,
  formatProjectHostBadge,
  formatProjectPillSubtitle,
  getProjectAvailability,
  groupSessionsByProject,
  sortProjects,
} from './features/projects/projectUtils';
import { normalizeSettingsSection } from './features/settings/configDomains';
import { filterVisibleChatPersonas } from './features/settings/personaUtils';
import {
  TEAM_RECENT_SERVER_LIMIT,
  compareRfc3339,
  computeSessionTeamCounts,
  extractDelegatedGroupId,
  isActiveTeamGroup,
  mergeTeamGroup,
  mergeTeamGroups,
  reconcileTeamGroups,
} from './features/team/teamUtils';
import type { WorkbenchTab } from './features/workbench/CodingWorkbench';
import { generateNativeSessionId } from './platform/crypto';
import type { ServerVersionDriftEvent } from './platform/bridge';
import { probeServerBootId } from './platform/restartWait';
import { addTelemetryBreadcrumb, attachTelemetryClient, installGlobalTelemetry } from './platform/telemetry';
import { createWebAuthnCredential, isWebAuthnSupported } from './platform/webauthn';
import type { BinaryAudioFrame, RealtimeStatus, RealtimeTransport } from './platform/ws';

const TeamScreen = lazy(() =>
  import('./features/team/TeamScreen').then((m) => ({ default: m.TeamScreen })),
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
const InboxScreen = lazy(() =>
  import('./features/inbox/InboxScreen').then((m) => ({ default: m.InboxScreen })),
);
import type { InboxTabId } from './features/inbox/InboxScreen';
const PluginsHubScreen = lazy(() =>
  import('./features/plugins/PluginsHubScreen').then((m) => ({ default: m.PluginsHubScreen })),
);

type AuthRoute = 'login' | 'setup' | null;
type DrawerTab = 'workbench' | 'canvas' | 'trace';
type AuraPalette = 'graphite' | 'stone' | 'pine';
type AuraThemeMode = 'system' | 'dark' | 'light';

const AURA_THEME_STORAGE_KEY = 'aura_ui_theme';
const AURA_PALETTE_STORAGE_KEY = 'aura_ui_palette';

const PALETTE_SWATCHES: ReadonlyArray<{ id: AuraPalette; label: string; light: string; dark: string }> = [
  { id: 'graphite', label: 'Graphite', light: '#111113', dark: '#f5f5f7' },
  { id: 'stone', label: 'Stone', light: '#a38f78', dark: '#d6c7b2' },
  { id: 'pine', label: 'Pine', light: '#2f6f4e', dark: '#6eb88d' },
];

function resolveEffectiveTheme(mode: AuraThemeMode): 'light' | 'dark' {
  if (mode === 'light' || mode === 'dark') return mode;
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    return window.matchMedia('(prefers-color-scheme: dark)')?.matches ? 'dark' : 'light';
  }
  return 'light';
}

function readInitialThemeMode(): AuraThemeMode {
  if (typeof window === 'undefined') return 'system';
  try {
    const stored = window.localStorage?.getItem(AURA_THEME_STORAGE_KEY);
    if (stored === 'light' || stored === 'dark' || stored === 'system') return stored;
  } catch {
  }
  return 'system';
}

function readInitialPalette(): AuraPalette {
  if (typeof window === 'undefined') return 'graphite';
  try {
    const stored = window.localStorage?.getItem(AURA_PALETTE_STORAGE_KEY);
    if (stored === 'graphite' || stored === 'monochrome') return 'graphite';
    if (stored === 'stone' || stored === 'pine') return stored;
  } catch {
  }
  return 'graphite';
}

function safeDecodePathSegment(raw: string): string {
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

function extractCommandDelegatedGroupId(obj?: Record<string, unknown> | null): string | undefined {
  if (!obj || typeof obj !== 'object') return undefined;
  if (Boolean(obj.diagnostic)) return undefined;
  const opId = typeof obj.operation_id === 'string' ? obj.operation_id.trim() : '';
  const cmd = typeof obj.command === 'string' ? obj.command.trim().toLowerCase() : '';
  if (opId !== 'staff.delegate' && cmd !== 'staff delegate') {
    return undefined;
  }
  return extractDelegatedGroupId(obj);
}

function isStaffCommandPayload(obj?: Record<string, unknown> | null): boolean {
  if (!obj || typeof obj !== 'object') return false;
  const opId = typeof obj.operation_id === 'string' ? obj.operation_id.trim() : '';
  const cmd = typeof obj.command === 'string' ? obj.command.trim().toLowerCase() : '';
  return opId.startsWith('staff.') || cmd === 'staff' || cmd.startsWith('staff ');
}

function parsePath(pathname: string): {
  authRoute: AuthRoute;
  nav: WorkspaceNav;
  sessionIdFromUrl?: string;
  settingsSection: SettingsSection;
  opsTab: OpsTab;
  inboxTab?: InboxTabId;
  inboxItem?: { kind: string; id: string } | null;
  teamTask?: { groupId: string; position: number } | null;
  redirectPath?: string;
} {
  let clean = (pathname || '/').split(/[?#]/)[0] || '/';
  if (clean === '/admin' || clean.startsWith('/admin/')) {
    clean = clean.replace(/^\/admin/, '/settings');
    if (typeof window !== 'undefined') {
      window.history.replaceState({}, '', clean);
    }
  }
  if (clean.startsWith('/setup')) {
    return { authRoute: 'setup', nav: 'chat', settingsSection: 'models', opsTab: 'schedules' };
  }
  if (clean.startsWith('/pair')) {
    if (typeof window !== 'undefined') {
      window.history.replaceState({}, '', '/login');
    }
    return { authRoute: 'login', nav: 'chat', settingsSection: 'models', opsTab: 'schedules' };
  }
  if (clean.startsWith('/login')) {
    return { authRoute: 'login', nav: 'chat', settingsSection: 'models', opsTab: 'schedules' };
  }
  if (clean === '/agents' || clean.startsWith('/agents/')) {
    return {
      authRoute: null,
      nav: 'team',
      settingsSection: 'models',
      opsTab: 'schedules',
      teamTask: null,
      redirectPath: '/team',
    };
  }
  if (clean === '/team' || clean.startsWith('/team/')) {
    const rest = clean.replace(/^\/team\/?/, '').split('/').filter(Boolean);
    if (rest.length >= 2) {
      const parsedPos = Number.parseInt(safeDecodePathSegment(rest[1]), 10);
      return {
        authRoute: null,
        nav: 'team',
        settingsSection: 'models',
        opsTab: 'schedules',
        teamTask: {
          groupId: safeDecodePathSegment(rest[0]),
          position: Number.isFinite(parsedPos) && parsedPos >= 0 ? parsedPos : 1,
        },
      };
    }
    if (rest.length === 1) {
      return {
        authRoute: null,
        nav: 'team',
        settingsSection: 'models',
        opsTab: 'schedules',
        teamTask: {
          groupId: safeDecodePathSegment(rest[0]),
          position: 1,
        },
      };
    }
    return { authRoute: null, nav: 'team', settingsSection: 'models', opsTab: 'schedules', teamTask: null };
  }
  if (clean.startsWith('/plugins')) {
    return { authRoute: null, nav: 'plugins', settingsSection: 'models', opsTab: 'schedules' };
  }
  if (clean.startsWith('/canvas')) {
    return { authRoute: null, nav: 'canvas', settingsSection: 'models', opsTab: 'schedules' };
  }
  if (clean.startsWith('/inbox')) {
    const rest = clean.replace(/^\/inbox\/?/, '').split('/').filter(Boolean);
    if (rest.length === 0) {
      return { authRoute: null, nav: 'inbox', settingsSection: 'models', opsTab: 'schedules', inboxTab: 'needs_you', inboxItem: null };
    }
    if (rest.length === 1 && rest[0] === 'updates') {
      return { authRoute: null, nav: 'inbox', settingsSection: 'models', opsTab: 'schedules', inboxTab: 'updates', inboxItem: null };
    }
    if (rest.length === 1 && (rest[0] === 'done' || rest[0] === 'history')) {
      return { authRoute: null, nav: 'inbox', settingsSection: 'models', opsTab: 'schedules', inboxTab: 'done', inboxItem: null };
    }
    if (rest.length >= 2) {
      return {
        authRoute: null,
        nav: 'inbox',
        settingsSection: 'models',
        opsTab: 'schedules',
        inboxTab: 'needs_you',
        inboxItem: { kind: decodeURIComponent(rest[0]), id: decodeURIComponent(rest[1]) },
      };
    }
    return { authRoute: null, nav: 'inbox', settingsSection: 'models', opsTab: 'schedules', inboxTab: 'needs_you', inboxItem: null };
  }
  if (clean.startsWith('/operations') || clean.startsWith('/ops')) {
    const sub = clean.replace(/^\/(?:operations|ops)\/?/, '').split('/')[0];
    if (sub === 'inbox') {
      return { authRoute: null, nav: 'inbox', settingsSection: 'models', opsTab: 'schedules' };
    }
    if (sub === 'reviewer') {
      return { authRoute: null, nav: 'settings', settingsSection: 'security_reviewer', opsTab: 'schedules' };
    }
    return {
      authRoute: null,
      nav: 'ops',
      settingsSection: 'models',
      opsTab: normalizeOpsTab(sub),
    };
  }
  if (clean.startsWith('/settings')) {
    const sub = clean.replace(/^\/settings\/?/, '').split('/')[0];
    return {
      authRoute: null,
      nav: 'settings',
      settingsSection: normalizeSettingsSection(sub),
      opsTab: 'schedules',
    };
  }
  const chatMatch = /^\/chat\/(.+)$/.exec(clean);
  return {
    authRoute: null,
    nav: 'chat',
    sessionIdFromUrl: chatMatch ? decodeURIComponent(chatMatch[1]) : undefined,
    settingsSection: 'models',
    opsTab: 'schedules',
  };
}

const MAX_SETTLED_CACHE_SIZE = 200;
const TERMINAL_CLARIFICATION_STATES = new Set(['answered', 'free_text', 'cancelled', 'expired']);

function recordBoundedToken(cache: Set<string>, tokenId: string) {
  if (!tokenId) return;
  cache.add(tokenId);
  if (cache.size > MAX_SETTLED_CACHE_SIZE) {
    const oldest = cache.values().next().value;
    if (oldest !== undefined) {
      cache.delete(oldest);
    }
  }
}

interface TurnContentPart {
  text?: string;
  thought?: boolean;
  functionCall?: {
    id?: string;
    name?: string;
    args?: Record<string, unknown>;
  };
  functionResponse?: {
    id?: string;
    name?: string;
    response?: Record<string, unknown>;
  };
  fileData?: {
    fileUri?: string;
    file_uri?: string;
    mimeType?: string;
    mime_type?: string;
  };
  inlineData?: {
    mimeType?: string;
    mime_type?: string;
    data?: string;
  };
  image?: {
    id?: string;
    artifact_id?: string;
    mime?: string;
    width?: number;
    height?: number;
    operation?: string;
  };
  source?: string;
  detail?: string;
  partMetadata?: Record<string, unknown>;
}

const EXTRACTED_CONTENT_START = '--- extracted_content ---';
const EXTRACTED_CONTENT_END = '--- end_extracted_content ---';
const ATTACHED_FILE_LINE_RE = /^\[attached file:\s*(.+?)\s*\(([^()]+)\)\s+artifact_id=([^\s\]]+)\]\s*$/;
const MEDIA_TYPE_WITH_SIZE_RE = /^(.+?),\s*(\d+)\s*bytes$/i;

function parseArtifactIdFromUri(uri?: string): string | undefined {
  if (!uri || typeof uri !== 'string') return undefined;
  const trimmed = uri.trim();
  if (!trimmed) return undefined;
  if (trimmed.startsWith('artifact://')) {
    return trimmed.slice('artifact://'.length).trim() || undefined;
  }
  const marker = '/v1/app/attachments/';
  const idx = trimmed.indexOf(marker);
  if (idx >= 0) {
    const tail = trimmed.slice(idx + marker.length).split(/[?#]/)[0];
    return tail ? decodeURIComponent(tail) : undefined;
  }
  return undefined;
}

function extensionForMime(mimeType: string): string {
  const lower = mimeType.toLowerCase();
  if (lower === 'image/png') return 'png';
  if (lower === 'image/jpeg') return 'jpg';
  if (lower === 'image/webp') return 'webp';
  if (lower === 'image/gif') return 'gif';
  if (lower === 'image/avif') return 'avif';
  if (lower === 'application/pdf') return 'pdf';
  return 'bin';
}

function parseAttachedFileBlock(raw: string): { cleanText: string; attachments: ChatAttachmentItem[] } {
  if (!raw || (!raw.includes('[attached file:') && !raw.includes(EXTRACTED_CONTENT_START))) {
    return { cleanText: raw, attachments: [] };
  }
  const kept: string[] = [];
  const attachments: ChatAttachmentItem[] = [];
  let inExtracted = false;
  let strippedAny = false;
  for (const line of raw.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (inExtracted) {
      if (trimmed === EXTRACTED_CONTENT_END) {
        inExtracted = false;
      }
      strippedAny = true;
      continue;
    }
    if (trimmed === EXTRACTED_CONTENT_START) {
      inExtracted = true;
      strippedAny = true;
      continue;
    }
    const match = ATTACHED_FILE_LINE_RE.exec(trimmed);
    if (match) {
      strippedAny = true;
      const filename = match[1].trim();
      const meta = match[2].trim();
      const artifactId = match[3].trim();
      if (filename && artifactId) {
        const sizeMatch = MEDIA_TYPE_WITH_SIZE_RE.exec(meta);
        const mediaType = sizeMatch
          ? sizeMatch[1].trim() || 'application/octet-stream'
          : meta || 'application/octet-stream';
        const sizeBytes = sizeMatch ? Number.parseInt(sizeMatch[2], 10) : undefined;
        attachments.push({
          id: artifactId,
          artifactId,
          filename,
          mediaType,
          sizeBytes: Number.isFinite(sizeBytes) ? sizeBytes : undefined,
          isImage: isSafeRasterImageMime(mediaType),
        });
      }
      continue;
    }
    kept.push(line);
  }
  if (!strippedAny) {
    return { cleanText: raw, attachments: [] };
  }
  return {
    cleanText: kept.join('\n').replace(/\n{3,}/g, '\n\n').trim(),
    attachments,
  };
}

function parseVisionImageMeta(partMetadata?: Record<string, unknown>): {
  artifactId?: string;
  filename?: string;
  mime?: string;
  width?: number;
  height?: number;
} | null {
  if (!partMetadata || typeof partMetadata !== 'object') return null;
  const raw = partMetadata['aura.vision.image_ref'];
  if (typeof raw !== 'string' || !raw.trim()) return null;
  try {
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    return {
      artifactId: typeof parsed.artifact_id === 'string' ? parsed.artifact_id : undefined,
      filename: typeof parsed.filename === 'string' ? parsed.filename : undefined,
      mime: typeof parsed.mime === 'string' ? parsed.mime : undefined,
      width: typeof parsed.width === 'number' ? parsed.width : undefined,
      height: typeof parsed.height === 'number' ? parsed.height : undefined,
    };
  } catch {
    return null;
  }
}

function extractImageCardAttachment(
  imageObj?: Record<string, unknown>,
  fallbackId = 'generated-image',
): ChatAttachmentItem | null {
  if (!imageObj || typeof imageObj !== 'object') return null;
  const artifactId = typeof imageObj.artifact_id === 'string' ? imageObj.artifact_id.trim() : '';
  if (!artifactId) return null;
  const mediaType = typeof imageObj.mime === 'string' && imageObj.mime.trim() ? imageObj.mime.trim() : 'image/png';
  const id = typeof imageObj.id === 'string' && imageObj.id.trim() ? imageObj.id.trim() : artifactId || fallbackId;
  const filename =
    typeof imageObj.filename === 'string' && imageObj.filename.trim()
      ? imageObj.filename.trim()
      : `${id}.${extensionForMime(mediaType)}`;
  return {
    id,
    artifactId,
    filename,
    mediaType,
    isImage: isSafeRasterImageMime(mediaType),
    width: typeof imageObj.width === 'number' ? imageObj.width : undefined,
    height: typeof imageObj.height === 'number' ? imageObj.height : undefined,
    operation: typeof imageObj.operation === 'string' ? imageObj.operation : undefined,
  };
}

function extractTurnAttachments(
  payload?: Record<string, unknown>,
  parts: TurnContentPart[] = [],
  directText?: string,
  fallbackPrefix = 'att',
): ChatAttachmentItem[] {
  const out: ChatAttachmentItem[] = [];
  const seen = new Set<string>();
  const pushUnique = (item: ChatAttachmentItem) => {
    const key = item.artifactId || item.inlineDataUrl || item.id;
    if (seen.has(key)) return;
    seen.add(key);
    out.push(item);
  };

  if (payload?.image && typeof payload.image === 'object') {
    const card = extractImageCardAttachment(payload.image as Record<string, unknown>, `${fallbackPrefix}-img`);
    if (card) pushUnique(card);
  }

  parts.forEach((part, idx) => {
    if (!part || part.thought) return;

    if (part.fileData) {
      const visionMeta = parseVisionImageMeta(part.partMetadata);
      const fileUri = part.fileData.fileUri || part.fileData.file_uri || '';
      const artifactId = parseArtifactIdFromUri(fileUri) || visionMeta?.artifactId;
      const mediaType =
        part.fileData.mimeType ||
        part.fileData.mime_type ||
        visionMeta?.mime ||
        'application/octet-stream';
      const isImage = isSafeRasterImageMime(mediaType);
      const uriBasename = fileUri ? fileUri.split('/').pop() || '' : '';
      const filename =
        visionMeta?.filename ||
        (uriBasename && uriBasename !== artifactId ? uriBasename : '') ||
        (artifactId ? `${artifactId}.${extensionForMime(mediaType)}` : `attachment-${idx + 1}`);
      if (artifactId || fileUri) {
        pushUnique({
          id: artifactId || `${fallbackPrefix}-file-${idx}`,
          artifactId,
          filename,
          mediaType,
          isImage,
          width: visionMeta?.width,
          height: visionMeta?.height,
        });
      }
    }

    if (part.inlineData) {
      const mediaType = (part.inlineData.mimeType || part.inlineData.mime_type || 'application/octet-stream').trim();
      const mimeLower = normalizeMimeType(mediaType);
      const rawData = typeof part.inlineData.data === 'string' ? part.inlineData.data.trim() : '';
      const isSafeImage = isSafeRasterImageMime(mimeLower) && rawData.length > 0;
      pushUnique({
        id: `${fallbackPrefix}-inline-${idx}`,
        filename: `inline-${idx + 1}.${extensionForMime(mediaType)}`,
        mediaType,
        isImage: isSafeImage,
        inlineDataUrl: isSafeImage ? `data:${mimeLower};base64,${rawData}` : undefined,
      });
    }

    if (part.image && typeof part.image === 'object') {
      const card = extractImageCardAttachment(
        part.image as unknown as Record<string, unknown>,
        `${fallbackPrefix}-part-img-${idx}`,
      );
      if (card) {
        pushUnique(card);
      } else if (part.source === 'attachment' && typeof part.detail === 'string' && part.detail.trim()) {
        pushUnique({
          id: part.detail.trim(),
          artifactId: part.detail.trim(),
          filename: `${part.detail.trim()}.png`,
          mediaType: 'image/png',
          isImage: true,
        });
      }
    } else if (part.source === 'attachment' && part.image && typeof part.detail === 'string' && part.detail.trim()) {
      pushUnique({
        id: part.detail.trim(),
        artifactId: part.detail.trim(),
        filename: `${part.detail.trim()}.png`,
        mediaType: 'image/png',
        isImage: true,
      });
    }

    if (typeof part.text === 'string' && part.text) {
      const parsed = parseAttachedFileBlock(part.text);
      for (const att of parsed.attachments) {
        pushUnique(att);
      }
    }
  });

  if (out.length === 0) {
    const rawFallback =
      directText ||
      (typeof payload?.text === 'string' ? payload.text : '') ||
      (typeof payload?.message === 'string' ? payload.message : '');
    if (rawFallback) {
      const parsed = parseAttachedFileBlock(rawFallback);
      for (const att of parsed.attachments) {
        pushUnique(att);
      }
    }
  }

  return out;
}

function extractFileSharedItem(params: {
  id: string;
  seq?: number;
  turnId?: string;
  createdAt?: string;
  payload?: Record<string, unknown>;
}): ChatTimelineItem | null {
  const { id, seq, turnId, createdAt, payload } = params;
  if (!payload || typeof payload !== 'object') return null;
  const artifactId = typeof payload.artifact_id === 'string' ? payload.artifact_id.trim() : '';
  if (!artifactId) return null;
  const filename =
    typeof payload.filename === 'string' && payload.filename.trim() ? payload.filename.trim() : artifactId;
  const mediaType =
    typeof payload.media_type === 'string' && payload.media_type.trim()
      ? payload.media_type.trim()
      : 'application/octet-stream';
  const sizeBytes = typeof payload.size_bytes === 'number' && payload.size_bytes > 0 ? payload.size_bytes : undefined;
  const caption = typeof payload.caption === 'string' ? payload.caption.trim() : '';
  return {
    id,
    role: 'assistant',
    content: caption,
    attachments: [
      {
        id: artifactId,
        artifactId,
        filename,
        mediaType,
        sizeBytes,
        isImage: isSafeRasterImageMime(mediaType),
      },
    ],
    sequence: seq && seq > 0 ? seq : undefined,
    turnId,
    createdAt,
  };
}

function formatTurnFailure(payload?: Record<string, unknown>): string {
  if (!payload || typeof payload !== 'object') return 'Turn failed.';
  const detail =
    (typeof payload.detail === 'string' && payload.detail.trim()) ||
    (typeof payload.error === 'string' && payload.error.trim()) ||
    (typeof payload.message === 'string' && payload.message.trim()) ||
    '';
  const code = typeof payload.code === 'string' ? payload.code.trim() : '';
  if (detail && code && !detail.includes(code)) {
    return `${detail} (${code})`;
  }
  return detail || (code ? `Turn failed (${code}).` : 'Turn failed.');
}

function parseBudgetFailure(
  payload?: Record<string, unknown>,
  keptMessageText?: string,
): BudgetFailureInfo | undefined {
  if (!payload || typeof payload !== 'object') return undefined;
  const code = typeof payload.code === 'string' ? payload.code.trim() : '';
  if (code !== 'budget_exhausted' && code !== 'scope_budget_exhausted') {
    return undefined;
  }
  const rawReason = typeof payload.reason === 'string' ? payload.reason.trim().toLowerCase() : '';
  const reason = rawReason || (code === 'scope_budget_exhausted' ? 'scope' : 'daily');
  const limitMicros =
    typeof payload.limit_micros === 'number' && Number.isFinite(payload.limit_micros)
      ? payload.limit_micros
      : 0;
  const resetsAt = typeof payload.resets_at === 'string' ? payload.resets_at.trim() : undefined;
  const provider = typeof payload.provider === 'string' ? payload.provider.trim() : undefined;
  return {
    code,
    reason,
    limitMicros,
    ...(resetsAt ? { resetsAt } : {}),
    ...(provider ? { provider } : {}),
    ...(keptMessageText ? { keptMessageText } : {}),
  };
}

function extractHostPortFromUrl(rawUrl?: string | null): string | undefined {
  if (!rawUrl) return undefined;
  try {
    const parsed = new URL(rawUrl);
    if (parsed.hostname && parsed.port) {
      return `${parsed.hostname}:${parsed.port}`;
    }
  } catch {
  }
  return undefined;
}

function extractEventText(payload?: Record<string, unknown>, directText?: string): string {
  if (directText) return parseAttachedFileBlock(directText).cleanText;
  if (!payload || typeof payload !== 'object') return '';
  if (typeof payload.text === 'string' && payload.text) return parseAttachedFileBlock(payload.text).cleanText;
  const content = payload.content as { parts?: TurnContentPart[] } | undefined;
  if (content && Array.isArray(content.parts)) {
    const joined = content.parts
      .filter((p) => !p?.thought)
      .map((p) => (typeof p?.text === 'string' ? parseAttachedFileBlock(p.text).cleanText : ''))
      .filter(Boolean)
      .join('\n');
    if (joined) return joined;
  }
  if (Array.isArray(payload.parts)) {
    const joined = (payload.parts as TurnContentPart[])
      .filter((p) => !p?.thought)
      .map((p) => (typeof p?.text === 'string' ? parseAttachedFileBlock(p.text).cleanText : ''))
      .filter(Boolean)
      .join('\n');
    if (joined) return joined;
  }
  if (typeof payload.summary === 'string' && payload.summary) return payload.summary;
  if (typeof payload.output === 'string' && payload.output) return payload.output;
  if (typeof payload.error === 'string' && payload.error) return payload.error;
  return '';
}

interface WakeupPayloadMeta {
  source: string;
  child_id?: string;
  specialist_id?: string;
  specialist_name?: string;
  child_state?: string;
  token_id?: string;
  job_id?: string;
  job_state?: string;
  group_id?: string;
  group_title?: string;
  group_state?: string;
}

function extractWakeupPayload(payload?: Record<string, unknown>): WakeupPayloadMeta | null {
  if (!payload || typeof payload.wakeup !== 'object' || payload.wakeup === null) return null;
  const raw = payload.wakeup as Record<string, unknown>;
  const source = typeof raw.source === 'string' ? raw.source.trim() : '';
  if (!source) return null;
  return {
    source,
    child_id: typeof raw.child_id === 'string' && raw.child_id.trim() ? raw.child_id.trim() : undefined,
    specialist_id:
      typeof raw.specialist_id === 'string' && raw.specialist_id.trim() ? raw.specialist_id.trim() : undefined,
    specialist_name:
      typeof raw.specialist_name === 'string' && raw.specialist_name.trim() ? raw.specialist_name.trim() : undefined,
    child_state: typeof raw.child_state === 'string' && raw.child_state.trim() ? raw.child_state.trim() : undefined,
    token_id: typeof raw.token_id === 'string' && raw.token_id.trim() ? raw.token_id.trim() : undefined,
    job_id: typeof raw.job_id === 'string' && raw.job_id.trim() ? raw.job_id.trim() : undefined,
    job_state: typeof raw.job_state === 'string' && raw.job_state.trim() ? raw.job_state.trim() : undefined,
    group_id: typeof raw.group_id === 'string' && raw.group_id.trim() ? raw.group_id.trim() : undefined,
    group_title: typeof raw.group_title === 'string' && raw.group_title.trim() ? raw.group_title.trim() : undefined,
    group_state: typeof raw.group_state === 'string' && raw.group_state.trim() ? raw.group_state.trim() : undefined,
  };
}

function formatWakeupNotice(wakeup: WakeupPayloadMeta): { label: string; text: string; isError: boolean } {
  if (wakeup.source === 'group_result') {
    const title = wakeup.group_title || 'Team work';
    const state = (wakeup.group_state || '').toLowerCase();
    if (!state || state === 'done') {
      return { label: 'Team', text: `${title} finished`, isError: false };
    }
    if (state === 'partial') {
      return { label: 'Team', text: `${title} finished with some issues`, isError: false };
    }
    if (state === 'failed') {
      return { label: 'Team', text: `${title} didn't finish`, isError: true };
    }
    if (state === 'cancelled') {
      return { label: 'Team', text: `${title} stopped`, isError: false };
    }
    return { label: 'Team', text: `${title} updated`, isError: false };
  }
  const specialistLabel = wakeup.specialist_name || wakeup.specialist_id || 'Specialist';
  if (wakeup.source === 'staff_clarification') {
    return {
      label: 'Specialist',
      text: `${specialistLabel} has a question`,
      isError: false,
    };
  }
  if (wakeup.source === 'child_result') {
    const state = (wakeup.child_state || '').toLowerCase();
    if (!state || state === 'succeeded') {
      return { label: 'Specialist', text: `${specialistLabel} finished`, isError: false };
    }
    if (state === 'failed') {
      return { label: 'Specialist', text: `${specialistLabel} failed`, isError: true };
    }
    if (state === 'cancelled') {
      return { label: 'Specialist', text: `${specialistLabel} was cancelled`, isError: false };
    }
    if (state === 'deadline_exceeded') {
      return { label: 'Specialist', text: `${specialistLabel} timed out`, isError: true };
    }
    if (state === 'interrupted') {
      return { label: 'Specialist', text: `${specialistLabel} was interrupted`, isError: false };
    }
    return { label: 'Specialist', text: `${specialistLabel} finished (${wakeup.child_state})`, isError: false };
  }
  if (wakeup.source === 'exec_result') {
    const state = (wakeup.job_state || '').toLowerCase();
    if (!state || state === 'succeeded') {
      return { label: 'Background', text: 'Background command finished', isError: false };
    }
    if (state === 'failed') {
      return { label: 'Background', text: 'Background command failed', isError: true };
    }
    if (state === 'cancelled') {
      return { label: 'Background', text: 'Background command was cancelled', isError: false };
    }
    if (state === 'deadline_exceeded') {
      return { label: 'Background', text: 'Background command timed out', isError: true };
    }
    return { label: 'Background', text: `Background command finished (${wakeup.job_state})`, isError: false };
  }
  return { label: 'Background', text: 'Background update', isError: false };
}

function extractTurnMessageItems(params: {
  seq: number;
  turnId?: string;
  createdAt?: string;
  author: string;
  payload?: Record<string, unknown>;
  directText?: string;
  fallbackId: string;
}): ChatTimelineItem[] {
  const { seq, turnId, createdAt, author, payload, directText, fallbackId } = params;
  const sequence = seq > 0 ? seq : undefined;
  const wakeup = extractWakeupPayload(payload);
  if (wakeup) {
    const notice = formatWakeupNotice(wakeup);
    return [
      {
        id: seq > 0 ? `ev-${seq}` : fallbackId,
        role: 'system',
        metaLabel: notice.label,
        content: notice.text,
        isError: notice.isError,
        sequence,
        turnId,
        createdAt,
      },
    ];
  }
  const items: ChatTimelineItem[] = [];
  const content = payload?.content as { role?: unknown; parts?: TurnContentPart[] } | undefined;
  const parts: TurnContentPart[] = Array.isArray(content?.parts)
    ? content.parts
    : Array.isArray(payload?.parts)
      ? (payload.parts as TurnContentPart[])
      : [];
  const contentRole = typeof content?.role === 'string' ? content.role.toLowerCase() : '';
  const effectiveRole = author || contentRole;

  const text = extractEventText(payload, directText);
  const attachments = extractTurnAttachments(payload, parts, directText, seq > 0 ? `ev-${seq}` : fallbackId);
  if (text || attachments.length > 0) {
    items.push({
      id: seq > 0 ? `ev-${seq}` : fallbackId,
      role: effectiveRole === 'user' ? 'user' : 'assistant',
      content: text,
      attachments: attachments.length > 0 ? attachments : undefined,
      sequence,
      turnId,
      createdAt,
    });
  }

  parts.forEach((part, idx) => {
    if (part?.functionCall) {
      const fc = part.functionCall;
      const toolName = fc.name || 'tool_call';
      const argsContent =
        fc.args && Object.keys(fc.args).length > 0 ? JSON.stringify(fc.args, null, 2) : `Called ${toolName}`;
      items.push({
        id: seq > 0 ? `ev-${seq}-tool-${idx}` : `${fallbackId}-tool-${idx}`,
        role: 'tool',
        toolName,
        toolCallId: typeof fc.id === 'string' && fc.id ? fc.id : undefined,
        toolKind: 'call',
        content: argsContent,
        isError: false,
        sequence,
        turnId,
        createdAt,
      });
    }
    if (part?.functionResponse) {
      const fr = part.functionResponse;
      const toolName = fr.name || 'tool_response';
      const resp = fr.response || {};
      const errText = typeof resp.error === 'string' && resp.error.trim() ? resp.error : '';
      const isError = Boolean(errText || resp.is_error);
      const delegatedGroupId =
        toolName === 'aura_staff_delegate' && !isError ? extractDelegatedGroupId(resp) : undefined;
      if (delegatedGroupId) {
        items.push({
          id: seq > 0 ? `ev-${seq}-team-${idx}` : `${fallbackId}-team-${idx}`,
          role: 'team_work',
          teamGroupId: delegatedGroupId,
          toolCallId: typeof fr.id === 'string' && fr.id ? fr.id : undefined,
          content: '',
          sequence,
          turnId,
          createdAt,
        });
        return;
      }
      const respContent =
        errText ||
        (typeof resp.output === 'string'
          ? resp.output
          : typeof resp.result === 'string'
            ? resp.result
            : JSON.stringify(resp, null, 2));
      items.push({
        id: seq > 0 ? `ev-${seq}-tool-${idx}` : `${fallbackId}-tool-${idx}`,
        role: 'tool',
        toolName,
        toolCallId: typeof fr.id === 'string' && fr.id ? fr.id : undefined,
        toolKind: 'response',
        content: respContent,
        isError,
        sequence,
        turnId,
        createdAt,
      });
    }
  });

  return items;
}

function attachmentsOverlap(a?: ChatAttachmentItem[], b?: ChatAttachmentItem[]): boolean {
  const aIds = (a || []).map((x) => x.artifactId || x.id).filter(Boolean);
  const bIds = (b || []).map((x) => x.artifactId || x.id).filter(Boolean);
  if (aIds.length === 0 && bIds.length === 0) return true;
  if (aIds.length === 0 || bIds.length === 0) return false;
  const bSet = new Set(bIds);
  return aIds.some((id) => bSet.has(id));
}

function mergeTimelineItems(
  prev: ChatTimelineItem[],
  incoming: ChatTimelineItem[],
  clearStreamTurnId?: string,
  pruneAllStreams?: boolean,
): ChatTimelineItem[] {
  const next = pruneAllStreams
    ? prev.filter((i) => !i.id.startsWith('stream-'))
    : clearStreamTurnId
      ? prev.filter((i) => i.id !== `stream-${clearStreamTurnId}` && i.id !== 'stream-stream')
      : [...prev];
  for (const item of incoming) {
    const existingIdx = next.findIndex((i) => i.id === item.id);
    if (existingIdx >= 0) {
      next[existingIdx] = item;
      continue;
    }
    if (item.role === 'user' && item.id.startsWith('ev-')) {
      const localIdx = next.findIndex(
        (i) =>
          i.role === 'user' &&
          i.id.startsWith('local-') &&
          i.content === item.content &&
          attachmentsOverlap(i.attachments, item.attachments),
      );
      if (localIdx >= 0) {
        next[localIdx] = item;
        continue;
      }
    }
    if (item.role === 'assistant' && item.id.startsWith('ev-') && item.attachments?.length) {
      const liveImgIdx = next.findIndex(
        (i) => i.role === 'assistant' && i.id.startsWith('img-') && attachmentsOverlap(i.attachments, item.attachments),
      );
      if (liveImgIdx >= 0) {
        next[liveImgIdx] = item;
        continue;
      }
    }
    next.push(item);
  }
  return next;
}

function analyzeTurnLifecycle(events: SessionEvent[]): {
  terminalAfterLastStart: boolean;
  hasActiveStart: boolean;
} {
  let sawTerminal = false;
  let activeAfterLast = false;
  const ordered = [...events].sort((a, b) => (a.Sequence ?? a.sequence ?? 0) - (b.Sequence ?? b.sequence ?? 0));
  for (const ev of ordered) {
    const kind = String(ev.Kind ?? ev.kind ?? '');
    if (kind === 'turn.completed' || kind === 'turn.failed' || kind === 'turn.cancelled') {
      sawTerminal = true;
      activeAfterLast = false;
      continue;
    }
    if (kind === 'turn.accepted' || kind === 'turn.started' || kind === 'user.message') {
      activeAfterLast = true;
      continue;
    }
    if (kind === 'turn.message' || !kind) {
      const payload = (ev.Payload ?? ev.payload) as Record<string, unknown> | undefined;
      const author = String(ev.Author ?? ev.role ?? '').toLowerCase();
      const content = payload?.content as { role?: unknown; parts?: TurnContentPart[] } | undefined;
      const contentRole = typeof content?.role === 'string' ? content.role.toLowerCase() : '';
      const effectiveRole = author || contentRole;
      if (effectiveRole === 'user') {
        const parts: TurnContentPart[] = Array.isArray(content?.parts)
          ? content.parts
          : Array.isArray(payload?.parts)
            ? (payload.parts as TurnContentPart[])
            : [];
        const text = extractEventText(payload, ev.text);
        const attachments = extractTurnAttachments(payload, parts, ev.text);
        if (text || attachments.length > 0) {
          activeAfterLast = true;
        }
      }
    }
  }
  return {
    terminalAfterLastStart: sawTerminal && !activeAfterLast,
    hasActiveStart: activeAfterLast,
  };
}

function upsertCommandTimelineItem(
  prev: ChatTimelineItem[],
  id: string,
  content: string,
  opts?: { isError?: boolean; removeProgressId?: string; teamGroupId?: string },
): ChatTimelineItem[] {
  const base = opts?.removeProgressId ? prev.filter((i) => i.id !== opts.removeProgressId) : [...prev];
  const item: ChatTimelineItem = opts?.teamGroupId
    ? {
        id,
        role: 'team_work',
        teamGroupId: opts.teamGroupId,
        content: '',
      }
    : {
        id,
        role: 'system',
        content,
        isError: opts?.isError,
      };
  const idx = base.findIndex((i) => i.id === id);
  if (idx >= 0) {
    base[idx] = item;
    return base;
  }
  base.push(item);
  return base;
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

    if (kind === 'turn.message') {
      if (Boolean(payload?.partial)) continue;
      out.push(
        ...extractTurnMessageItems({
          seq,
          turnId,
          createdAt,
          author,
          payload,
          directText: ev.text,
          fallbackId: `ev-${seq}`,
        }),
      );
    } else if (kind === 'user.message' || (!kind && effectiveRole === 'user')) {
      const parts = Array.isArray((payload?.content as { parts?: TurnContentPart[] } | undefined)?.parts)
        ? ((payload?.content as { parts?: TurnContentPart[] }).parts as TurnContentPart[])
        : Array.isArray(payload?.parts)
          ? (payload.parts as TurnContentPart[])
          : [];
      const attachments = extractTurnAttachments(payload, parts, ev.text, `ev-${seq}`);
      if (!text && attachments.length === 0) continue;
      out.push({
        id: `ev-${seq}`,
        role: 'user',
        content: text,
        attachments: attachments.length > 0 ? attachments : undefined,
        sequence: seq,
        turnId,
        createdAt,
      });
    } else if (kind === 'assistant.message' || kind === 'message.completed') {
      const parts = Array.isArray((payload?.content as { parts?: TurnContentPart[] } | undefined)?.parts)
        ? ((payload?.content as { parts?: TurnContentPart[] }).parts as TurnContentPart[])
        : Array.isArray(payload?.parts)
          ? (payload.parts as TurnContentPart[])
          : [];
      const attachments = extractTurnAttachments(payload, parts, ev.text, `ev-${seq}`);
      if (!text && attachments.length === 0) continue;
      out.push({
        id: `ev-${seq}`,
        role: 'assistant',
        content: text,
        attachments: attachments.length > 0 ? attachments : undefined,
        sequence: seq,
        turnId,
        createdAt,
      });
    } else if (kind === 'file.shared') {
      const shared = extractFileSharedItem({
        id: `ev-${seq}`,
        seq,
        turnId,
        createdAt,
        payload,
      });
      if (shared) out.push(shared);
    } else if (kind === 'image.generated') {
      const imgObj =
        payload?.image && typeof payload.image === 'object'
          ? (payload.image as Record<string, unknown>)
          : payload;
      const card = extractImageCardAttachment(imgObj, `ev-${seq}`);
      if (card) {
        out.push({
          id: `ev-${seq}`,
          role: 'assistant',
          content: typeof payload?.caption === 'string' ? payload.caption.trim() : '',
          attachments: [card],
          sequence: seq,
          turnId,
          createdAt,
        });
      }
    } else if (kind === 'turn.failed') {
      let lastUserText: string | undefined;
      for (let i = out.length - 1; i >= 0; i -= 1) {
        if (out[i].role === 'user' && out[i].content.trim().length > 0) {
          lastUserText = out[i].content.trim();
          break;
        }
      }
      const budgetFailure = parseBudgetFailure(payload, lastUserText);
      out.push({
        id: `ev-${seq}`,
        role: 'system',
        content: formatTurnFailure(payload),
        isError: true,
        budgetFailure,
        sequence: seq,
        turnId,
        createdAt,
      });
    } else if (kind === 'command.result') {
      const groupId = extractCommandDelegatedGroupId(payload);
      if (groupId) {
        out.push({
          id: `ev-${seq}`,
          role: 'team_work',
          teamGroupId: groupId,
          content: '',
          sequence: seq,
          turnId,
          createdAt,
        });
      }
    } else if (kind.startsWith('tool.') || ev.tool_name || typeof payload?.tool_name === 'string') {
      const toolKind: 'call' | 'response' =
        kind === 'tool.completed' || kind === 'tool.failed' ? 'response' : 'call';
      const toolCallId =
        typeof payload?.tool_call_id === 'string' && payload.tool_call_id
          ? payload.tool_call_id
          : typeof payload?.call_id === 'string' && payload.call_id
            ? payload.call_id
            : undefined;
      out.push({
        id: `ev-${seq}`,
        role: 'tool',
        toolName: ev.tool_name || (typeof payload?.tool_name === 'string' ? payload.tool_name : kind),
        toolCallId,
        toolKind,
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

const RAIL_WIDTH_DEFAULT = 256;
const RAIL_WIDTH_MIN = 200;
const RAIL_WIDTH_MAX = 420;
const WORKBENCH_WIDTH_DEFAULT = 416;
const WORKBENCH_WIDTH_MIN = 300;
const WORKBENCH_WIDTH_MAX = 760;
const CENTER_STAGE_MIN_WIDTH = 380;

function readPersistedWidth(key: string, fallback: number, min: number, max: number): number {
  try {
    if (typeof window === 'undefined') return fallback;
    const raw = window.localStorage?.getItem(key);
    if (!raw) return fallback;
    const parsed = Number.parseInt(raw, 10);
    if (!Number.isFinite(parsed)) return fallback;
    return Math.min(max, Math.max(min, parsed));
  } catch {
    return fallback;
  }
}

function formatRelativeTimeShort(iso?: string): string {
  if (!iso) return '';
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return '';
  const diffSec = Math.max(0, Math.floor((Date.now() - ts) / 1000));
  if (diffSec < 60) return 'now';
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin}m`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr}h`;
  const diffDay = Math.floor(diffHr / 24);
  if (diffDay < 30) return `${diffDay}d`;
  const diffMo = Math.floor(diffDay / 30);
  return `${diffMo}mo`;
}

function sessionDateBucketLabel(iso?: string): 'Today' | 'Yesterday' | 'Previous 7 days' | 'Older' {
  if (!iso) return 'Older';
  const ts = Date.parse(iso);
  if (!Number.isFinite(ts)) return 'Older';
  const now = new Date();
  const startOfToday = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  const startOfYesterday = startOfToday - 86_400_000;
  const sevenDaysAgo = startOfToday - 7 * 86_400_000;
  if (ts >= startOfToday) return 'Today';
  if (ts >= startOfYesterday) return 'Yesterday';
  if (ts >= sevenDaysAgo) return 'Previous 7 days';
  return 'Older';
}

function deleteFailureMessage(err: unknown, cascade: boolean): string {
  if (!(err instanceof AuraApiError)) {
    return 'This chat could not be deleted. Check that Aura is running, then try again.';
  }
  if (err.code === 'session_busy') {
    const where = cascade ? 'in this chat or one of its forks' : 'in this chat';
    return `Aura is still replying ${where}. Stop the reply or wait for it to finish, then delete.`;
  }
  return 'Aura could not delete this chat. Try again.';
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
  const [inboxTab, setInboxTab] = useState<InboxTabId>(initialRoute.inboxTab || 'needs_you');
  const [inboxItem, setInboxItem] = useState<{ kind: string; id: string } | null>(initialRoute.inboxItem || null);
  const [teamTask, setTeamTask] = useState<{ groupId: string; position: number } | null>(initialRoute.teamTask || null);
  const [teamGroups, setTeamGroups] = useState<TeamGroup[]>([]);
  const [teamGroupsLoading, setTeamGroupsLoading] = useState(false);
  const [teamGroupsError, setTeamGroupsError] = useState<string | null>(null);
  const [teamLastUpdatedAt, setTeamLastUpdatedAt] = useState<string | null>(null);
  const [teamRecentCapped, setTeamRecentCapped] = useState(false);
  const [ownerTimezone, setOwnerTimezone] = useState<string | null>(null);
  const ownerTimezoneLoadedRef = useRef(false);
  const ownerTimezoneReqIdRef = useRef(0);
  const [highlightedTeamGroupId, setHighlightedTeamGroupId] = useState<string | null>(null);
  const highlightTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const fetchedTeamGroupIdsRef = useRef<Set<string>>(new Set());
  const missingTeamGroupIdsRef = useRef<Set<string>>(new Set());
  const teamLoadReqIdRef = useRef(0);
  const teamGroupsRef = useRef<TeamGroup[]>(teamGroups);
  teamGroupsRef.current = teamGroups;
  const [inboxNeedsCount, setInboxNeedsCount] = useState<number | null>(null);
  const [inboxUpdatesUnseen, setInboxUpdatesUnseen] = useState<number>(0);
  // Counts alone do not say the Inbox changed: an update can leave both as they are.
  const [inboxChangeSeq, setInboxChangeSeq] = useState(0);
  const [pendingAskAbout, setPendingAskAbout] = useState<AskAboutContext | null>(null);
  const [sessionInboxItems, setSessionInboxItems] = useState<InboxItem[]>([]);
  const [decidedElsewhereMap, setDecidedElsewhereMap] = useState<Record<string, string>>({});
  const [themeMode, setThemeMode] = useState<AuraThemeMode>(readInitialThemeMode);
  const [theme, setTheme] = useState<'light' | 'dark'>(() => resolveEffectiveTheme(readInitialThemeMode()));
  const [palette, setPalette] = useState<AuraPalette>(readInitialPalette);
  const [railCollapsed, setRailCollapsed] = useState(false);
  const [viewportWidth, setViewportWidth] = useState(() =>
    typeof window !== 'undefined' && window.innerWidth ? window.innerWidth : 1440,
  );
  const [railWidth, setRailWidth] = useState(() =>
    readPersistedWidth('aura.ui.railWidth', RAIL_WIDTH_DEFAULT, RAIL_WIDTH_MIN, RAIL_WIDTH_MAX),
  );
  const [workbenchWidth, setWorkbenchWidth] = useState(() =>
    readPersistedWidth('aura.ui.workbenchWidth', WORKBENCH_WIDTH_DEFAULT, WORKBENCH_WIDTH_MIN, WORKBENCH_WIDTH_MAX),
  );
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [drawerTab, setDrawerTab] = useState<DrawerTab>('workbench');
  const [workbenchTab, setWorkbenchTab] = useState<WorkbenchTab>('files');
  const [workbenchWorktree, setWorkbenchWorktree] = useState('');
  const [personaSwitcherOpen, setPersonaSwitcherOpen] = useState(false);
  const [personaSearchQuery, setPersonaSearchQuery] = useState('');
  const personaSwitcherRef = useRef<HTMLDivElement | null>(null);
  const [availableSkills, setAvailableSkills] = useState<ComposerSkillOption[]>([]);

  const [booting, setBooting] = useState(true);
  const [desktopStartingLocal, setDesktopStartingLocal] = useState(false);
  const [setupInitialMode, setSetupInitialMode] = useState<SetupInitialMode>('auto');
  const [setupResumeProgress, setSetupResumeProgress] = useState<SetupProgressResponse | null>(null);
  const [me, setMe] = useState<WebMeResponse | null>(null);
  const [desktopDisconnectNotice, setDesktopDisconnectNotice] = useState<string | null>(null);
  const [desktopRevoked, setDesktopRevoked] = useState(false);
  const [desktopAutoRetry, setDesktopAutoRetry] = useState(false);
  const [pendingBrowserLogin, setPendingBrowserLogin] = useState<WebBrowserLoginPendingPayload | null>(null);
  const [draftKeyReady, setDraftKeyReady] = useState(false);
  const authSessionGenRef = useRef(0);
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
  const timelineRef = useRef<ChatTimelineItem[]>(timeline);
  timelineRef.current = timeline;
  const [latestSeq, setLatestSeq] = useState(0);
  const [activeTurnSessionId, setActiveTurnSessionId] = useState<string | null>(null);
  const [catalog, setCatalog] = useState<CommandCatalogResponse>({ commands: [], groups: [] });
  const [approvals, setApprovals] = useState<ApprovalCard[]>([]);
  const [, setSettledApprovals] = useState<ApprovalCard[]>([]);
  const [clarifications, setClarifications] = useState<ClarificationItem[]>([]);
  const [, setSettledClarifications] = useState<ClarificationItem[]>([]);
  const approvalsRef = useRef<ApprovalCard[]>([]);
  const clarificationsRef = useRef<ClarificationItem[]>([]);
  approvalsRef.current = approvals;
  clarificationsRef.current = clarifications;
  const [canvasPanels, setCanvasPanels] = useState<CanvasPanel[]>([]);
  const [nodeTargets, setNodeTargets] = useState<NodeTarget[]>([]);
  const [projects, setProjects] = useState<ProjectView[]>([]);
  const [activeProjectId, setActiveProjectId] = useState<string | null>(null);
  const [sessionViewPref, setSessionViewPref] = useState<'all' | 'by_project' | null>(() => {
    try {
      const saved = typeof window !== 'undefined' ? window.localStorage?.getItem('aura.sidebar.session_view') : null;
      return saved === 'all' || saved === 'by_project' ? saved : null;
    } catch {
      return null;
    }
  });
  const [projectFilter, setProjectFilter] = useState<string>('all');
  const [collapsedGroups, setCollapsedGroups] = useState<Record<string, boolean>>({});
  const [movingSessionId, setMovingSessionId] = useState<string | null>(null);
  const [pendingDelete, setPendingDelete] = useState<{ id: string; title: string; cascade: boolean } | null>(null);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const newChatButtonRef = useRef<HTMLButtonElement>(null);
  const [addProjectOpen, setAddProjectOpen] = useState(false);
  const [addProjectInitialNodeId, setAddProjectInitialNodeId] = useState<string | undefined>(undefined);
  const [projectSwitcherOpen, setProjectSwitcherOpen] = useState(false);
  const [, setLatestActivityFrame] = useState<HubFrame | null>(null);
  const [latestDiagnosticsFrame, setLatestDiagnosticsFrame] = useState<HubFrame | null>(null);
  const [, setLatestBroadcastFrame] = useState<HubFrame | null>(null);
  const [latestSecurityFrame, setLatestSecurityFrame] = useState<HubFrame | null>(null);
  const [latestConfigFrame, setLatestConfigFrame] = useState<HubFrame | null>(null);
  const [latestSystemUpdateFrame, setLatestSystemUpdateFrame] = useState<HubFrame | null>(null);
  const [latestPushFrame, setLatestPushFrame] = useState<HubFrame | null>(null);
  const [serverDriftEvent, setServerDriftEvent] = useState<ServerVersionDriftEvent | null>(null);
  const [securityNowMs, setSecurityNowMs] = useState(() => Date.now());

  useEffect(() => {
    return client.onServerVersionDrift((event) => {
      if (client.bridge.mode === 'tauri' && event.reason !== 'upgrade_required') {
        return;
      }
      setServerDriftEvent(event);
    });
  }, [client]);

  const [talkOpen, setTalkOpen] = useState(false);
  const [talkTranscripts, setTalkTranscripts] = useState<TalkTranscriptEntry[]>([]);
  const [latestTalkStarted, setLatestTalkStarted] = useState<TalkStartedEvent | null>(null);
  const [latestTalkSpeakText, setLatestTalkSpeakText] = useState<TalkSpeakTextEvent | null>(null);
  const [inboundAudioFrame, setInboundAudioFrame] = useState<BinaryAudioFrame | null>(null);
  const [trustedModal, setTrustedModal] = useState<TrustedUnlockModalState | null>(null);
  const [globalNotice, setGlobalNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);
  const [passkeyBannerDismissed, setPasskeyBannerDismissed] = useState(() => isPasskeyPromptDismissed());
  const [enrollingWorkspacePasskey, setEnrollingWorkspacePasskey] = useState(false);

  const transportRef = useRef<RealtimeTransport | null>(null);
  const activeSessionRef = useRef(activeSessionId);
  activeSessionRef.current = activeSessionId;
  const sessionsRef = useRef(sessions);
  sessionsRef.current = sessions;
  const projectsRef = useRef(projects);
  projectsRef.current = projects;
  const latestSeqRef = useRef(latestSeq);
  latestSeqRef.current = latestSeq;
  const meRef = useRef<WebMeResponse | null>(me);
  meRef.current = me;
  const settledApprovalsRef = useRef<Set<string>>(new Set());
  const settledClarificationsRef = useRef<Set<string>>(new Set());
  const handledCommandModalsRef = useRef<Set<string>>(new Set());
  const pendingDeltasRef = useRef<Map<string, { sessionId: string; turnId: string; delta: string }>>(new Map());
  const deltaFlushRafRef = useRef<number | null>(null);

  const applyDeltaBatch = useCallback((entries: Array<{ sessionId: string; turnId: string; delta: string }>) => {
    const activeSid = activeSessionRef.current;
    const filtered = entries.filter((e) => e.delta && (!e.sessionId || e.sessionId === activeSid));
    if (filtered.length === 0) return;
    setTimeline((prev) => {
      let next = prev;
      for (const { turnId, delta } of filtered) {
        const streamId = `stream-${turnId}`;
        const idx = next.findIndex((i) => i.id === streamId);
        if (idx >= 0) {
          if (next === prev) next = [...prev];
          next[idx] = { ...next[idx], content: next[idx].content + delta, streaming: true };
        } else {
          if (next === prev) next = [...prev];
          next.push({ id: streamId, role: 'assistant', content: delta, turnId, streaming: true });
        }
      }
      return next;
    });
  }, []);

  const cancelPendingDeltaFrame = useCallback(() => {
    if (deltaFlushRafRef.current !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(deltaFlushRafRef.current);
    }
    deltaFlushRafRef.current = null;
  }, []);

  const clearPendingDeltas = useCallback(() => {
    cancelPendingDeltaFrame();
    pendingDeltasRef.current.clear();
  }, [cancelPendingDeltaFrame]);

  const scheduleDeltaCooldown = useCallback(() => {
    if (typeof requestAnimationFrame !== 'function') return;
    deltaFlushRafRef.current = requestAnimationFrame(() => {
      deltaFlushRafRef.current = null;
      if (pendingDeltasRef.current.size > 0) {
        const batch = Array.from(pendingDeltasRef.current.values());
        pendingDeltasRef.current.clear();
        applyDeltaBatch(batch);
        scheduleDeltaCooldown();
      }
    });
  }, [applyDeltaBatch]);

  const flushPendingDeltas = useCallback(() => {
    cancelPendingDeltaFrame();
    if (pendingDeltasRef.current.size === 0) return;
    const batch = Array.from(pendingDeltasRef.current.values());
    pendingDeltasRef.current.clear();
    applyDeltaBatch(batch);
  }, [applyDeltaBatch, cancelPendingDeltaFrame]);

  const enqueueModelDelta = useCallback(
    (sessionIdForDelta: string, turnId: string, delta: string) => {
      if (!delta) return;
      if (sessionIdForDelta && sessionIdForDelta !== activeSessionRef.current) return;
      if (deltaFlushRafRef.current === null) {
        applyDeltaBatch([{ sessionId: sessionIdForDelta, turnId, delta }]);
        scheduleDeltaCooldown();
        return;
      }
      const key = `${sessionIdForDelta}::${turnId}`;
      const existing = pendingDeltasRef.current.get(key);
      if (existing) {
        existing.delta += delta;
      } else {
        pendingDeltasRef.current.set(key, { sessionId: sessionIdForDelta, turnId, delta });
      }
    },
    [applyDeltaBatch, scheduleDeltaCooldown],
  );

  useEffect(() => {
    clearPendingDeltas();
  }, [activeSessionId, clearPendingDeltas]);

  useEffect(() => {
    return () => {
      clearPendingDeltas();
    };
  }, [clearPendingDeltas]);

  const openCommandConfirmationModal = useCallback(
    (
      opId: string,
      sessionIdForOp: string,
      opts: {
        unlockRequired?: boolean;
        requestDigest?: string;
        previewDigest?: string;
        operationInput?: unknown;
        lines?: string[];
      },
    ) => {
      setTrustedModal({
        title: `Confirm Operation: ${opId}`,
        description: opts.unlockRequired
          ? 'Hardware Passkey or device key verification is required to execute this operation.'
          : 'Review the operation preview and confirm execution.',
        domainLabel: 'aura-operation-unlock-v1',
        previewLines: opts.lines,
        confirmLabel: opts.unlockRequired ? 'Unlock & Execute' : 'Confirm & Execute',
        execute: async () => {
          let requestDigest = opts.requestDigest || '';
          let previewDigest = opts.previewDigest || '';
          let input = opts.operationInput;
          let unlockChallenge: OperationChallenge | undefined;
          let webauthnOptions: WebAuthnRequestOptions | undefined;

          if (!previewDigest || (opts.unlockRequired && !requestDigest)) {
            const preview = await client.previewOperation(opId, input ?? {}, sessionIdForOp);
            requestDigest = preview.request_digest;
            previewDigest = preview.preview_digest;
            input = preview.input;
            unlockChallenge = preview.unlock_challenge;
            webauthnOptions = preview.webauthn_options;
          }

          let unlockProof: UnlockProof | undefined;
          if (opts.unlockRequired) {
            const challenge =
              unlockChallenge || (await client.challengeOperation(opId, requestDigest, previewDigest));
            unlockProof = await client.bridge.signUnlockChallenge({
              domain: 'operation',
              nonce: challenge.nonce,
              deviceId: challenge.device_id || meRef.current?.device_id || '',
              operationId: opId,
              requestDigest,
              previewDigest,
              webauthnOptions: challenge.webauthn_options || webauthnOptions,
            });
          }

          const execRes = await client.executeOperation(opId, {
            input,
            session_id: sessionIdForOp,
            preview_digest: previewDigest || undefined,
            ...(unlockProof ? { unlock_proof: unlockProof } : {}),
          });
          setTrustedModal(null);
          if (execRes.lines && execRes.lines.length > 0) {
            setTimeline((prev) => [
              ...prev,
              {
                id: `op-res-${opId}-${Date.now()}`,
                role: 'system',
                content: execRes.lines.join('\n'),
              },
            ]);
          }
          setGlobalNotice({ kind: 'success', text: `Executed operation ${opId}.` });
        },
      });
    },
    [client],
  );

  useEffect(() => {
    setTheme(resolveEffectiveTheme(themeMode));
    if (themeMode !== 'system' || typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
      return;
    }
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const onChange = () => setTheme(mq.matches ? 'dark' : 'light');
    if (typeof mq.addEventListener === 'function') {
      mq.addEventListener('change', onChange);
      return () => mq.removeEventListener('change', onChange);
    }
    return undefined;
  }, [themeMode]);

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme);
    document.documentElement.setAttribute('data-palette', palette);
    const metaTheme = document.querySelector('meta[name="theme-color"]');
    if (metaTheme) {
      const bgMap: Record<AuraPalette, { light: string; dark: string }> = {
        graphite: { light: '#ffffff', dark: '#0a0a0b' },
        stone: { light: '#faf8f4', dark: '#11100f' },
        pine: { light: '#fbfcfb', dark: '#0b0d0c' },
      };
      metaTheme.setAttribute('content', bgMap[palette][theme]);
    }
  }, [theme, palette]);

  const handleChangeThemeMode = useCallback((next: AuraThemeMode) => {
    setThemeMode(next);
    setTheme(resolveEffectiveTheme(next));
    try {
      window.localStorage?.setItem(AURA_THEME_STORAGE_KEY, next);
    } catch {
    }
  }, []);

  const handleToggleTheme = useCallback(() => {
    const next: 'light' | 'dark' = theme === 'light' ? 'dark' : 'light';
    handleChangeThemeMode(next);
  }, [theme, handleChangeThemeMode]);

  const handleSelectPalette = useCallback((next: AuraPalette) => {
    setPalette(next);
    try {
      window.localStorage?.setItem(AURA_PALETTE_STORAGE_KEY, next);
    } catch {
    }
  }, []);

  useEffect(() => {
    if (!me) return;
    return installGlobalTelemetry(client);
  }, [me, client]);

  useEffect(() => {
    if (initialRoute.redirectPath && typeof window !== 'undefined' && window.location.pathname !== initialRoute.redirectPath) {
      window.history.replaceState({}, '', initialRoute.redirectPath);
    }
  }, [initialRoute.redirectPath]);

  useEffect(() => {
    return () => {
      if (highlightTimerRef.current) clearTimeout(highlightTimerRef.current);
    };
  }, []);

  const highlightTeamGroup = useCallback((groupId: string | null) => {
    if (highlightTimerRef.current) {
      clearTimeout(highlightTimerRef.current);
      highlightTimerRef.current = null;
    }
    setHighlightedTeamGroupId(groupId);
    if (groupId) {
      highlightTimerRef.current = setTimeout(() => {
        setHighlightedTeamGroupId(null);
        highlightTimerRef.current = null;
      }, 2500);
    }
  }, []);

  const navigate = useCallback((path: string) => {
    const parsed = parsePath(path);
    const targetPath = parsed.redirectPath || path;
    if (typeof window !== 'undefined') {
      const currentFull = `${window.location.pathname}${window.location.search}${window.location.hash}`;
      if (currentFull !== targetPath) {
        if (parsed.redirectPath) {
          window.history.replaceState({}, '', targetPath);
        } else {
          window.history.pushState({}, '', targetPath);
        }
      }
    }
    addTelemetryBreadcrumb('navigation', targetPath);
    setAuthRoute(parsed.authRoute);
    setNav(parsed.nav);
    setSettingsSection(parsed.settingsSection);
    setOpsTab(parsed.opsTab);
    if (parsed.inboxTab) setInboxTab(parsed.inboxTab);
    setInboxItem(parsed.inboxItem ?? null);
    setTeamTask(parsed.teamTask ?? null);
    if (parsed.sessionIdFromUrl) {
      setActiveSessionId(parsed.sessionIdFromUrl);
    }
  }, []);

  const loadSessionEvents = useCallback(
    async (sid: string, afterSeq?: number, isResync = false) => {
      if (!sid) return;
      try {
        const page = await client.listSessionEvents(sid, afterSeq ? { afterSeq, limit: 200 } : { tail: true, limit: 100 });
        if (activeSessionRef.current && activeSessionRef.current !== sid) {
          return;
        }
        const events = page.events || [];
        const mapped = mapSessionEventsToTimeline(events);
        const lifecycle = analyzeTurnLifecycle(events);
        const nextLatestSeq = afterSeq || isResync
          ? Math.max(latestSeqRef.current, page.latest_seq || 0)
          : (page.latest_seq || 0);
        latestSeqRef.current = nextLatestSeq;
        setLatestSeq(nextLatestSeq);
        if (lifecycle.terminalAfterLastStart) {
          setActiveTurnSessionId((curr) => (curr === sid ? null : curr));
        }
        if (afterSeq || isResync) {
          if (mapped.length === 0 && !lifecycle.terminalAfterLastStart) {
            return;
          }
          const shouldPruneStreams =
            lifecycle.terminalAfterLastStart || mapped.some((i) => i.role === 'assistant');
          if (shouldPruneStreams) {
            clearPendingDeltas();
          }
          setTimeline((prev) => mergeTimelineItems(prev, mapped, undefined, shouldPruneStreams));
        } else {
          clearPendingDeltas();
          setTimeline(mapped);
        }
      } catch {
        if (!afterSeq && !isResync) {
          clearPendingDeltas();
          setTimeline([]);
          setLatestSeq(0);
        }
      }
    },
    [client, clearPendingDeltas],
  );

  useEffect(() => {
    const onPopState = () => {
      const parsed = parsePath(window.location.pathname);
      if (parsed.redirectPath && window.location.pathname !== parsed.redirectPath) {
        window.history.replaceState({}, '', parsed.redirectPath);
      }
      setAuthRoute(parsed.authRoute);
      setNav(parsed.nav);
      setSettingsSection(parsed.settingsSection);
      setOpsTab(parsed.opsTab);
      if (parsed.inboxTab) setInboxTab(parsed.inboxTab);
      setInboxItem(parsed.inboxItem ?? null);
      setTeamTask(parsed.teamTask ?? null);
      if (parsed.sessionIdFromUrl && parsed.sessionIdFromUrl !== activeSessionRef.current) {
        clearPendingDeltas();
        setActiveSessionId(parsed.sessionIdFromUrl);
        void loadSessionEvents(parsed.sessionIdFromUrl);
      }
    };
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, [loadSessionEvents]);

  const refreshProjectsList = useCallback(async () => {
    const res = await client.listProjects(true).catch(() => ({ projects: [], general_session_count: 0 }));
    setProjects(res.projects || []);
  }, [client]);

  const teamSurfaceVisible = nav === 'team' || (nav === 'chat' && drawerOpen && drawerTab === 'trace');
  const teamSurfaceVisibleRef = useRef(teamSurfaceVisible);
  teamSurfaceVisibleRef.current = teamSurfaceVisible;
  const activeDeviceId = me?.device_id || '';

  const refreshOwnerTimezone = useCallback(async () => {
    const reqId = ++ownerTimezoneReqIdRef.current;
    const caps = Array.isArray(meRef.current?.capabilities) ? meRef.current.capabilities : [];
    const hasConfigAdmin = caps.includes('config_admin');

    const loadFromMemory = async (): Promise<void> => {
      const tz = await client.getMemoryAboutTimezone();
      if (reqId !== ownerTimezoneReqIdRef.current) return;
      setOwnerTimezone(tz || null);
      ownerTimezoneLoadedRef.current = true;
    };

    try {
      if (hasConfigAdmin) {
        try {
          const doc = await client.getConfig();
          if (reqId !== ownerTimezoneReqIdRef.current) return;
          const cfg = doc?.config as { owner?: { timezone?: unknown } } | undefined;
          const tz = typeof cfg?.owner?.timezone === 'string' ? cfg.owner.timezone.trim() : '';
          setOwnerTimezone(tz || null);
          ownerTimezoneLoadedRef.current = true;
          return;
        } catch (err) {
          if (reqId !== ownerTimezoneReqIdRef.current) return;
          if (!(err instanceof AuraApiError && err.status === 403)) {
            throw err;
          }
        }
      }
      await loadFromMemory();
    } catch (err) {
      if (reqId !== ownerTimezoneReqIdRef.current) return;
      if (err instanceof AuraApiError && (err.status === 401 || err.status === 403 || err.status === 404)) {
        ownerTimezoneLoadedRef.current = true;
      } else {
        ownerTimezoneLoadedRef.current = false;
      }
    }
  }, [client]);

  useEffect(() => {
    ownerTimezoneReqIdRef.current += 1;
    ownerTimezoneLoadedRef.current = false;
    setOwnerTimezone(null);
  }, [activeDeviceId]);

  useEffect(() => {
    if (!me || !teamSurfaceVisible || ownerTimezoneLoadedRef.current) return;
    ownerTimezoneLoadedRef.current = true;
    void refreshOwnerTimezone();
  }, [me, teamSurfaceVisible, refreshOwnerTimezone]);

  const loadTeamGroups = useCallback(async () => {
    const reqId = ++teamLoadReqIdRef.current;
    setTeamGroupsLoading(true);
    setTeamGroupsError(null);
    if (meRef.current && teamSurfaceVisibleRef.current && !ownerTimezoneLoadedRef.current) {
      ownerTimezoneLoadedRef.current = true;
      void refreshOwnerTimezone();
    }
    try {
      const [activeRes, recentRes] = await Promise.all([
        client.listTeamGroups({ view: 'active', limit: TEAM_RECENT_SERVER_LIMIT }),
        client.listTeamGroups({ view: 'recent', limit: TEAM_RECENT_SERVER_LIMIT }),
      ]);
      if (reqId !== teamLoadReqIdRef.current) return;
      const recentGroups = recentRes.groups || [];
      setTeamRecentCapped(recentGroups.length >= TEAM_RECENT_SERVER_LIMIT);
      const combined = mergeTeamGroups(activeRes.groups || [], recentGroups);
      const retainedAnchored = new Set<string>();
      for (const item of timelineRef.current) {
        if (item.role === 'team_work' && item.teamGroupId) {
          retainedAnchored.add(item.teamGroupId);
        }
      }
      setTeamGroups((prev) => reconcileTeamGroups(prev, combined, retainedAnchored));
      const latestGeneratedAt =
        compareRfc3339(recentRes.generated_at, activeRes.generated_at) >= 0
          ? recentRes.generated_at || activeRes.generated_at
          : activeRes.generated_at || recentRes.generated_at;
      setTeamLastUpdatedAt(latestGeneratedAt || new Date().toISOString());
    } catch (err) {
      if (reqId !== teamLoadReqIdRef.current) return;
      if (err instanceof AuraApiError && err.status === 503) {
        setTeamGroupsError(null);
      } else {
        setTeamGroupsError(err instanceof Error ? err.message : 'Failed to load team work');
      }
    } finally {
      if (reqId === teamLoadReqIdRef.current) {
        setTeamGroupsLoading(false);
      }
    }
  }, [client, refreshOwnerTimezone]);

  useEffect(() => {
    const missingIds: string[] = [];
    for (const item of timeline) {
      if (item.role !== 'team_work' || !item.teamGroupId) continue;
      const gid = item.teamGroupId;
      if (teamGroupsRef.current.some((g) => g.id === gid)) continue;
      if (missingTeamGroupIdsRef.current.has(gid)) continue;
      if (fetchedTeamGroupIdsRef.current.has(gid)) continue;
      fetchedTeamGroupIdsRef.current.add(gid);
      missingIds.push(gid);
    }
    if (missingIds.length === 0) return;
    for (const gid of missingIds) {
      void client
        .getTeamGroup(gid)
        .then((group) => {
          if (group && group.id) {
            missingTeamGroupIdsRef.current.delete(gid);
            setTeamGroups((prev) => mergeTeamGroup(prev, group));
            setTeamLastUpdatedAt(new Date().toISOString());
          }
        })
        .catch((err) => {
          if (err instanceof AuraApiError && err.status === 404) {
            missingTeamGroupIdsRef.current.add(gid);
            return;
          }
          fetchedTeamGroupIdsRef.current.delete(gid);
        });
    }
  }, [timeline, client]);

  useEffect(() => {
    if (!activeSessionId) {
      setSessionInboxItems([]);
      return;
    }
    let cancelled = false;
    void client
      .getInbox({ sessionId: activeSessionId, limit: 50 })
      .then((res) => {
        if (!cancelled) setSessionInboxItems(res.items || []);
      })
      .catch(() => {
        if (!cancelled) setSessionInboxItems([]);
      });
    return () => {
      cancelled = true;
    };
  }, [activeSessionId, client]);

  const handleFetchAttachmentBytes = useCallback(
    (artifactId: string) => client.fetchAttachmentBytes(artifactId),
    [client],
  );

  const fallbackInboxItems = useMemo<InboxItem[]>(() => {
    const items: InboxItem[] = [];
    for (const c of clarifications) {
      const legacy = c as ClarificationItem & { question?: string; persona_id?: string };
      const firstQ = c.questions?.[0] as { question?: string; prompt?: string } | undefined;
      const prompt = legacy.question || firstQ?.question || firstQ?.prompt || 'Question';
      items.push({
        id: c.token_id,
        token_id: c.token_id,
        kind: 'question',
        group: 'waits',
        status: 'open',
        title: prompt,
        actor_name: c.specialist_name || legacy.persona_id,
        session_id: c.session_id || c.parent_session_id,
        created_at: c.created_at || new Date().toISOString(),
        question: {
          kind: c.specialist_name ? 'staff' : 'turn',
          token_id: c.token_id,
          prompt,
        },
      });
    }
    for (const a of approvals) {
      items.push({
        id: a.token_id,
        token_id: a.token_id,
        kind: a.kind === 'purchase' ? 'purchase' : a.kind === 'pairing' ? 'device' : 'permission',
        group: 'waits',
        status: 'open',
        title: a.ask?.title || a.card_text || 'Approval needed',
        summary: a.ask?.detail || a.card_text,
        why: a.ask?.says,
        full_view_required: Boolean(a.full_view_required || a.ask?.detail_truncated),
        full_arguments: a.full_arguments,
        unlock_required: a.unlock_required,
        can_allow_standing: a.standing_allowed,
        session_id: a.session_id,
        request_digest: a.arguments_digest,
        preview_digest: a.preview_digest,
        created_at: a.created_at || new Date().toISOString(),
      });
    }
    return items;
  }, [approvals, clarifications]);

  const loadWorkspaceData = useCallback(async () => {
    const [personaRes, sessRes, appList, clarList, cmdCatalog, panelList, targetList, projRes] = await Promise.all([
      client.listPersonas().catch(() => ({ default_agent_id: 'main', personas: [] })),
      client.listSessions({ limit: 50 }).catch(() => ({ sessions: [], has_more: false })),
      client.listApprovals().catch(() => []),
      client.listClarifications().catch(() => []),
      client.getCommandCatalog().catch(() => ({ commands: [], groups: [] })),
      client.listCanvasPanels().catch(() => []),
      client.listNodeTargets().catch(() => []),
      client.listProjects(true).catch(() => ({ projects: [], general_session_count: 0 })),
    ]);
    setDefaultAgentId(personaRes.default_agent_id || 'main');
    setPersonas(personaRes.personas || []);
    setSessions(sessRes.sessions || []);
    setApprovals(appList);
    setClarifications(clarList);
    setCatalog(cmdCatalog);
    setCanvasPanels(panelList);
    setNodeTargets(targetList);
    setProjects(projRes.projects || []);
    void loadTeamGroups();
    void client
      .getInbox({ view: 'needs', limit: 1 })
      .then((res) => {
        if (typeof res?.needs === 'number') setInboxNeedsCount(res.needs);
        if (typeof res?.updates_unseen === 'number') setInboxUpdatesUnseen(res.updates_unseen);
      })
      .catch(() =>
        client
          .getInbox({ view: 'updates', limit: 1 })
          .then((res) => {
            if (typeof res?.updates_unseen === 'number') setInboxUpdatesUnseen(res.updates_unseen);
          })
          .catch(() => undefined),
      );
    void client
      .executeOperation('skills.list', { input: { state: 'active' } })
      .then((res) => {
        const data = res.data as
          | {
              rows?: Array<{ id?: string; name?: string; description?: string; origin?: string }>;
              skills?: Array<{ id?: string; name?: string; description?: string }>;
            }
          | undefined;
        const raw = Array.isArray(data?.rows) ? data.rows : Array.isArray(data?.skills) ? data.skills : [];
        if (raw.length > 0) {
          setAvailableSkills(
            raw
              .map((s) => {
                const label = String(s?.name || s?.id || '').trim();
                const desc = s && 'description' in s && s.description
                  ? String(s.description)
                  : s && 'origin' in s && s.origin
                    ? String(s.origin)
                    : undefined;
                return { name: label, description: desc };
              })
              .filter((s) => s.name.length > 0),
          );
        }
      })
      .catch(() => undefined);

    if (!activeSessionRef.current) {
      const firstSession = sessRes.sessions?.[0];
      const firstId = firstSession?.id || generateNativeSessionId(personaRes.default_agent_id || 'main');
      setActiveSessionId(firstId);
      setActiveProjectId(firstSession?.project_id || null);
      if (firstSession?.id) {
        await loadSessionEvents(firstId);
      }
    } else {
      const currentSession = sessRes.sessions?.find((s) => s.id === activeSessionRef.current);
      if (currentSession) {
        setActiveProjectId(currentSession.project_id || null);
      }
      await loadSessionEvents(activeSessionRef.current);
    }
  }, [client, loadSessionEvents]);

  const refreshPersonasList = useCallback(async () => {
    try {
      const personaRes = await client.listPersonas();
      setDefaultAgentId(personaRes.default_agent_id || 'main');
      setPersonas(personaRes.personas || []);
    } catch {
    }
  }, [client]);

  const hydrateInFlightRef = useRef<Promise<void> | null>(null);

  const hydrateSession = useCallback(async () => {
    if (hydrateInFlightRef.current) {
      return hydrateInFlightRef.current;
    }
    const run = (async () => {
      setBooting(true);
      setDesktopStartingLocal(false);
      try {
        if (client.bridge.mode === 'tauri' && client.bridge.listProfiles) {
          const desktopProfiles = await client.bridge.listProfiles().catch(() => null);
          if (desktopProfiles && desktopProfiles.length === 0) {
            setSetupResumeProgress(null);
            setSetupInitialMode('desktop_choice');
            setAuthRoute('setup');
            return;
          }
          const activeDesktopProfile =
            (await client.bridge.getActiveProfile?.().catch(() => null)) ?? desktopProfiles?.[0] ?? null;
          if (
            activeDesktopProfile &&
            activeDesktopProfile.mode === 'local' &&
            client.bridge.startLocalDaemon
          ) {
            const daemonStatus = await client.bridge.getDaemonStatus?.().catch(() => null);
            if (!daemonStatus?.local_server_running) {
              setDesktopStartingLocal(true);
              await client.bridge.startLocalDaemon({
                profile_id: activeDesktopProfile.id,
                bind_address: extractHostPortFromUrl(activeDesktopProfile.base_url) || '127.0.0.1:0',
              });
              const readyDeadline = Date.now() + 15_000;
              while (Date.now() < readyDeadline) {
                const probe = await probeServerBootId(client);
                if (probe.reachable) {
                  break;
                }
                const liveStatus = await client.bridge.getDaemonStatus?.().catch(() => null);
                if (liveStatus && !liveStatus.local_server_running) {
                  break;
                }
                await new Promise<void>((resolve) => {
                  setTimeout(resolve, 200);
                });
              }
            }
          }
        }
        const profile = await client.getMe();
        const sessionGen = ++authSessionGenRef.current;
        setMe(profile);
        setDesktopDisconnectNotice(null);
        setDesktopRevoked(false);
        setDesktopAutoRetry(false);
        setPasskeyBannerDismissed(isPasskeyPromptDismissed());
        clearAuthNotice();
        if (profile.platform === 'web' && profile.passkey_enrolled) {
          setPasskeyHint();
        }
        if (client.bridge.mode === 'web' && profile.owner_id) {
          void client
            .getWebDraftKey()
            .then(async (dk) => {
              if (authSessionGenRef.current !== sessionGen) {
                return false;
              }
              return setInMemoryDraftKey(profile.owner_id, dk.key_b64, dk.key_version);
            })
            .then((ready) => {
              if (authSessionGenRef.current === sessionGen) {
                setDraftKeyReady(ready);
              }
            })
            .catch(() => {
              if (authSessionGenRef.current === sessionGen) {
                setDraftKeyReady(false);
              }
            });
        } else {
          setDraftKeyReady(false);
        }
        const hasConfigAdmin =
          Array.isArray(profile.capabilities) && profile.capabilities.includes('config_admin');
        if (hasConfigAdmin) {
          const setupProgress = await client.getSetupProgress().catch(() => null);
          if (setupProgress?.needs_ai) {
            setSetupResumeProgress(setupProgress);
            setSetupInitialMode('resume_ai');
            setAuthRoute('setup');
            return;
          }
        }
        setSetupResumeProgress(null);
        setSetupInitialMode('auto');
        setAuthRoute(null);
        await loadWorkspaceData();
      } catch (err) {
        authSessionGenRef.current += 1;
        setMe(null);
        clearInMemoryDraftKey();
        setDraftKeyReady(false);
        if (client.bridge.mode === 'tauri') {
          if (err instanceof AuraApiError && err.status === 401) {
            if (err.code === 'device_revoked') {
              saveAuthNotice({ kind: 'revoked' });
              setDesktopRevoked(true);
              setDesktopAutoRetry(false);
              setDesktopDisconnectNotice(null);
              setAuthRoute('login');
              return;
            }
            const setup = await client.getSetupStatus().catch(() => ({ unclaimed: false }));
            if (setup.unclaimed) {
              navigate('/setup');
              return;
            }
          }
          setDesktopRevoked(false);
          setDesktopAutoRetry(true);
          setDesktopDisconnectNotice(
            sanitizeAuthError(err, 'Could not reach your Aura. Try again or pick another Aura.'),
          );
          setAuthRoute('login');
        } else if (authRoute === null) {
          captureReturnUrlFromWindow();
          if (err instanceof AuraApiError && err.status === 401) {
            if (err.code === 'device_revoked') {
              saveAuthNotice({ kind: 'revoked' });
            } else if (
              err.code === 'device_idle_expired' ||
              err.code === 'session_expired' ||
              err.code === 'session_idle_expired'
            ) {
              saveAuthNotice({ kind: 'expired' });
            }
            const setup = await client.getSetupStatus().catch(() => ({ unclaimed: false }));
            navigate(setup.unclaimed ? '/setup' : '/login');
          } else {
            navigate('/login');
          }
        }
      } finally {
        setDesktopStartingLocal(false);
        setBooting(false);
        hydrateInFlightRef.current = null;
      }
    })();
    hydrateInFlightRef.current = run;
    return run;
  }, [client, authRoute, loadWorkspaceData, navigate]);

  const handleDesktopDisconnect = useCallback(async () => {
    authSessionGenRef.current += 1;
    transportRef.current?.close();
    transportRef.current = null;
    let disconnectMessage = 'Disconnected from Aura. Pick an Aura below or reconnect.';
    try {
      await client.bridge.disconnectProfile?.({ clearCredentials: false });
    } catch (err) {
      disconnectMessage = sanitizeAuthError(
        err,
        'Disconnected from Aura. Pick an Aura below or reconnect.',
      );
    } finally {
      client.bridge.setCsrfToken(null);
      attachTelemetryClient(null);
      clearAuthNotice();
      setDesktopRevoked(false);
      setDesktopAutoRetry(false);
      setMe(null);
      setDesktopDisconnectNotice(disconnectMessage);
      setAuthRoute('login');
    }
  }, [client]);

  const prepareExplicitWebSignOut = useCallback(() => {
    authSessionGenRef.current += 1;
    transportRef.current?.close();
    transportRef.current = null;
    attachTelemetryClient(null);
    clearAllEncryptedDrafts();
    clearAuthNotice();
    setDraftKeyReady(false);
    setPendingBrowserLogin(null);
  }, []);

  const handleExplicitWebSignOut = useCallback(async () => {
    prepareExplicitWebSignOut();
    try {
      await client.logout();
    } catch {
    } finally {
      clearAllEncryptedDrafts();
      clearAuthNotice();
      setMe(null);
      navigate('/login');
    }
  }, [client, navigate, prepareExplicitWebSignOut]);

  useEffect(() => {
    if (authRoute === 'setup' || authRoute === 'login') {
      setBooting(false);
      return;
    }
    void hydrateSession();
  }, [authRoute, hydrateSession]);

  useEffect(() => {
    if (!me) return;
    const wsGen = authSessionGenRef.current;
    const transport = client.bridge.connectRealtime({
      onStatusChange: (st, closeReason) => {
        if (authSessionGenRef.current !== wsGen) return;
        setWsStatus(st);
        if (st === 'revoked') {
          authSessionGenRef.current += 1;
          const isIdleOrMaxEnded =
            closeReason === 'web_session_ended' || closeReason === 'device_session_ended';
          if (!readAuthNotice()) {
            saveAuthNotice({ kind: isIdleOrMaxEnded ? 'expired' : 'revoked' });
          }
          clearInMemoryDraftKey();
          setDraftKeyReady(false);
          setPendingBrowserLogin(null);
          setMe(null);
          if (client.bridge.mode === 'tauri') {
            if (isIdleOrMaxEnded) {
              setDesktopRevoked(false);
              setDesktopAutoRetry(false);
              setDesktopDisconnectNotice('Your connection ended. Try again or pick another Aura.');
            } else {
              setDesktopRevoked(true);
              setDesktopAutoRetry(false);
              setDesktopDisconnectNotice(null);
            }
            setAuthRoute('login');
          } else {
            captureReturnUrlFromWindow();
            navigate('/login');
          }
        }
      },
      onSyncRequired: () => {
        setInboxChangeSeq((n) => n + 1);
        if (activeSessionRef.current) {
          void loadSessionEvents(activeSessionRef.current, latestSeqRef.current || undefined, true);
        }
        void client
          .listSessions({ limit: 50 })
          .then((res) => {
            if (Array.isArray(res.sessions)) {
              setSessions(res.sessions);
            }
          })
          .catch(() => undefined);
        void client.listApprovals().then(setApprovals).catch(() => undefined);
        void client.listClarifications().then(setClarifications).catch(() => undefined);
        void client
          .getInbox({ view: 'needs', limit: 1 })
          .then((res) => {
            if (typeof res?.needs === 'number') setInboxNeedsCount(res.needs);
            if (typeof res?.updates_unseen === 'number') setInboxUpdatesUnseen(res.updates_unseen);
          })
          .catch(() =>
            client
              .getInbox({ view: 'updates', limit: 1 })
              .then((res) => {
                if (typeof res?.updates_unseen === 'number') setInboxUpdatesUnseen(res.updates_unseen);
              })
              .catch(() => undefined),
          );
        if (activeSessionRef.current) {
          void client
            .getInbox({ sessionId: activeSessionRef.current, limit: 50 })
            .then((res) => setSessionInboxItems(res.items || []))
            .catch(() => undefined);
        }
        void client.listCanvasPanels().then(setCanvasPanels).catch(() => undefined);
        void client.listNodeTargets().then(setNodeTargets).catch(() => undefined);
        void refreshProjectsList();
        void loadTeamGroups();
      },
      onAudio: (audioFrame) => {
        setInboundAudioFrame(audioFrame);
      },
      onFrame: (frame) => {
        if (authSessionGenRef.current !== wsGen) return;
        const payload = (frame.payload || {}) as Record<string, unknown>;
        if (frame.stream === 'chat') {
          const sid = frame.session_id || String(payload.session_id || '');
          if (frame.type === 'session.updated' && sid) {
            const hasSecurityPayload = payload.approval_mode !== undefined || payload.sandbox_mode !== undefined;
            const hasProjectPayload = payload.project_id !== undefined;
            const nextProjectId = hasProjectPayload
              ? payload.project_id === null
                ? null
                : String(payload.project_id)
              : undefined;
            const matchedProject =
              nextProjectId ? projectsRef.current.find((p) => p.id === nextProjectId) || null : null;
            setSessions((prev) =>
              prev.map((s) =>
                s.id === sid
                  ? {
                      ...s,
                      title: payload.title !== undefined ? String(payload.title || '') : s.title,
                      project_id: hasProjectPayload ? nextProjectId : s.project_id,
                      project_slug: hasProjectPayload
                        ? nextProjectId
                          ? payload.project_slug !== undefined
                            ? String(payload.project_slug || '')
                            : matchedProject?.slug
                          : undefined
                        : s.project_slug,
                      project_name: hasProjectPayload
                        ? nextProjectId
                          ? payload.project_name !== undefined
                            ? String(payload.project_name || '')
                            : matchedProject?.name
                          : undefined
                        : s.project_name,
                      project_host_kind: hasProjectPayload
                        ? nextProjectId
                          ? ((payload.project_host_kind as SessionListItem['project_host_kind'] | undefined) ??
                            matchedProject?.host_kind)
                          : undefined
                        : s.project_host_kind,
                      project_folder_count: hasProjectPayload
                        ? nextProjectId
                          ? typeof payload.project_folder_count === 'number'
                            ? payload.project_folder_count
                            : matchedProject?.folders.length
                          : undefined
                        : s.project_folder_count,
                      approval_mode:
                        payload.approval_mode !== undefined ? String(payload.approval_mode || '') : s.approval_mode,
                      approval_source:
                        payload.approval_source !== undefined
                          ? String(payload.approval_source || '')
                          : s.approval_source,
                      approval_mode_override: hasSecurityPayload
                        ? ((payload.approval_mode_override ? String(payload.approval_mode_override) : '') as SessionListItem['approval_mode_override'])
                        : s.approval_mode_override,
                      sandbox_mode:
                        payload.sandbox_mode !== undefined ? String(payload.sandbox_mode || '') : s.sandbox_mode,
                      sandbox_source:
                        payload.sandbox_source !== undefined ? String(payload.sandbox_source || '') : s.sandbox_source,
                      sandbox_mode_override: hasSecurityPayload
                        ? ((payload.sandbox_mode_override ? String(payload.sandbox_mode_override) : '') as SessionListItem['sandbox_mode_override'])
                        : s.sandbox_mode_override,
                      sandbox_expires_at: hasSecurityPayload
                        ? (payload.sandbox_expires_at ? String(payload.sandbox_expires_at) : '')
                        : s.sandbox_expires_at,
                    }
                  : s,
              ),
            );
            if (hasProjectPayload && sid === activeSessionRef.current) {
              setActiveProjectId(nextProjectId ?? null);
            }
            return;
          }
          if (frame.type === 'session.deleted' && sid) {
            const deleted = (frame.payload as { deleted_session_ids?: string[] } | undefined)?.deleted_session_ids;
            const removedIds = new Set([sid, ...(deleted ?? [])]);
            const remaining = sessionsRef.current.filter((s) => !removedIds.has(s.id));
            setSessions((prev) => prev.filter((s) => !removedIds.has(s.id)));
            setTeamGroups((prev) => prev.filter((g) => !removedIds.has(g.session_id)));
            if (activeSessionRef.current && removedIds.has(activeSessionRef.current)) {
              clearPendingDeltas();
              setActiveTurnSessionId((curr) => (curr && removedIds.has(curr) ? null : curr));
              if (remaining[0]) {
                const nextSession = remaining[0];
                setActiveSessionId(nextSession.id);
                setActiveProjectId(nextSession.project_id || null);
                setTimeline([]);
                setLatestSeq(0);
                if (typeof window !== 'undefined' && window.location.pathname.startsWith('/chat')) {
                  window.history.replaceState({}, '', `/chat/${encodeURIComponent(nextSession.id)}`);
                }
                void loadSessionEvents(nextSession.id);
              } else {
                setActiveSessionId('');
                setActiveProjectId(null);
                setTimeline([]);
                setLatestSeq(0);
                if (typeof window !== 'undefined' && window.location.pathname.startsWith('/chat')) {
                  window.history.replaceState({}, '', '/chat');
                }
              }
            }
            return;
          }
          if (
            frame.type === 'turn.completed' ||
            frame.type === 'turn.failed' ||
            frame.type === 'turn.cancelled' ||
            frame.type === 'command.result'
          ) {
            if (!sid || sid === activeSessionRef.current) {
              flushPendingDeltas();
            }
            setActiveTurnSessionId((curr) => (!sid || curr === sid ? null : curr));
          }
          if (sid && sid !== activeSessionRef.current) return;

          if (typeof frame.session_seq === 'number' && frame.session_seq > latestSeqRef.current) {
            latestSeqRef.current = frame.session_seq;
            setLatestSeq(frame.session_seq);
          }

          if (frame.type === 'turn.accepted' || frame.type === 'turn.started' || frame.type === 'model.started') {
            setActiveTurnSessionId(sid);
          } else if (frame.type === 'model.delta' || frame.type === 'assistant.delta') {
            const delta = String(payload.text ?? payload.delta ?? '');
            const turnId = frame.turn_id || 'stream';
            setActiveTurnSessionId(sid);
            enqueueModelDelta(sid || activeSessionRef.current, turnId, delta);
          } else if (frame.type === 'turn.message') {
            flushPendingDeltas();
            const turnId = frame.turn_id || '';
            if (Boolean(payload.partial)) {
              const partialText = extractEventText(payload);
              if (partialText) {
                const streamTurnId = turnId || 'stream';
                setTimeline((prev) => {
                  const streamId = `stream-${streamTurnId}`;
                  const idx = prev.findIndex((i) => i.id === streamId);
                  if (idx >= 0) {
                    const next = [...prev];
                    next[idx] = { ...next[idx], content: partialText, streaming: true };
                    return next;
                  }
                  return [
                    ...prev,
                    { id: streamId, role: 'assistant', content: partialText, turnId: streamTurnId, streaming: true },
                  ];
                });
              }
            } else {
              const seq = typeof frame.session_seq === 'number' ? frame.session_seq : 0;
              const items = extractTurnMessageItems({
                seq,
                turnId: turnId || undefined,
                author: '',
                payload,
                fallbackId: `ev-live-${frame.ws_seq || Date.now()}`,
              });
              if (items.length > 0) {
                const clearTurn = items.some((i) => i.role === 'assistant') ? (turnId || 'stream') : undefined;
                setTimeline((prev) => mergeTimelineItems(prev, items, clearTurn));
              }
            }
          } else if (frame.type === 'message.completed' || frame.type === 'assistant.message') {
            flushPendingDeltas();
            const text = extractEventText(payload);
            const parts = Array.isArray((payload?.content as { parts?: TurnContentPart[] } | undefined)?.parts)
              ? ((payload?.content as { parts?: TurnContentPart[] }).parts as TurnContentPart[])
              : Array.isArray(payload?.parts)
                ? (payload.parts as TurnContentPart[])
                : [];
            const turnId = frame.turn_id || '';
            const itemId =
              typeof frame.session_seq === 'number' && frame.session_seq > 0
                ? `ev-${frame.session_seq}`
                : `ev-live-${frame.ws_seq || Date.now()}`;
            const attachments = extractTurnAttachments(payload, parts, undefined, itemId);
            if (text || attachments.length > 0) {
              setTimeline((prev) =>
                mergeTimelineItems(
                  prev,
                  [
                    {
                      id: itemId,
                      role: 'assistant',
                      content: text,
                      attachments: attachments.length > 0 ? attachments : undefined,
                      turnId: turnId || undefined,
                      sequence: frame.session_seq,
                    },
                  ],
                  turnId || 'stream',
                ),
              );
            }
          } else if (frame.type === 'image.generated') {
            flushPendingDeltas();
            const imgObj =
              payload.image && typeof payload.image === 'object'
                ? (payload.image as Record<string, unknown>)
                : payload;
            const card = extractImageCardAttachment(imgObj, `img-${frame.ws_seq || Date.now()}`);
            if (card) {
              const itemId =
                typeof frame.session_seq === 'number' && frame.session_seq > 0
                  ? `ev-${frame.session_seq}`
                  : `img-${card.artifactId || card.id}`;
              const turnId =
                frame.turn_id || (typeof payload.turn_id === 'string' && payload.turn_id ? payload.turn_id : undefined);
              setTimeline((prev) =>
                mergeTimelineItems(prev, [
                  {
                    id: itemId,
                    role: 'assistant',
                    content: typeof payload.caption === 'string' ? payload.caption.trim() : '',
                    attachments: [card],
                    turnId,
                    sequence: frame.session_seq,
                  },
                ]),
              );
            }
          } else if (frame.type === 'file.shared') {
            const itemId =
              typeof frame.session_seq === 'number' && frame.session_seq > 0
                ? `ev-${frame.session_seq}`
                : `file-${String(payload.artifact_id || frame.ws_seq || Date.now())}`;
            const shared = extractFileSharedItem({
              id: itemId,
              seq: frame.session_seq,
              turnId: frame.turn_id,
              payload,
            });
            if (shared) {
              flushPendingDeltas();
              setTimeline((prev) => mergeTimelineItems(prev, [shared]));
            }
          } else if (
            frame.type === 'tool.requested' ||
            frame.type === 'tool.started' ||
            frame.type === 'tool.completed' ||
            frame.type === 'tool.failed'
          ) {
            flushPendingDeltas();
            const toolId =
              typeof frame.session_seq === 'number' && frame.session_seq > 0
                ? `ev-${frame.session_seq}`
                : `tool-${frame.ws_seq || Date.now()}-${Math.random()}`;
            const toolKind: 'call' | 'response' =
              frame.type === 'tool.completed' || frame.type === 'tool.failed' ? 'response' : 'call';
            const toolCallId =
              typeof payload.tool_call_id === 'string' && payload.tool_call_id
                ? payload.tool_call_id
                : typeof payload.call_id === 'string' && payload.call_id
                  ? payload.call_id
                  : undefined;
            setTimeline((prev) =>
              mergeTimelineItems(prev, [
                {
                  id: toolId,
                  role: 'tool',
                  toolName: String(payload.tool_name || frame.type),
                  toolCallId,
                  toolKind,
                  content: extractEventText(payload) || frame.type,
                  isError: frame.type === 'tool.failed' || Boolean(payload.is_error),
                  sequence: frame.session_seq,
                  turnId: frame.turn_id,
                },
              ]),
            );
          } else if (frame.type === 'command.progress') {
            const commandId = typeof payload.command_id === 'string' ? payload.command_id : '';
            const progressId = commandId ? `cmd-progress-${commandId}` : `cmd-progress-${frame.ws_seq || Date.now()}`;
            const finalId = commandId ? `cmd-${commandId}` : '';
            const msg = typeof payload.message === 'string' && payload.message ? payload.message : 'Running command...';
            setTimeline((prev) => {
              if (finalId && prev.some((i) => i.id === finalId)) return prev;
              return upsertCommandTimelineItem(prev, progressId, msg);
            });
          } else if (frame.type === 'command.result') {
            const commandId = typeof payload.command_id === 'string' ? payload.command_id : '';
            const cmdId = commandId ? `cmd-${commandId}` : `cmd-${frame.ws_seq || Date.now()}`;
            const lines = Array.isArray(payload.lines)
              ? (payload.lines as string[]).join('\n')
              : String(payload.message || '');
            const delegatedGroupId = extractCommandDelegatedGroupId(payload);
            setTimeline((prev) =>
              upsertCommandTimelineItem(prev, cmdId, lines || frame.type, {
                isError: Boolean(payload.diagnostic),
                removeProgressId: commandId ? `cmd-progress-${commandId}` : undefined,
                teamGroupId: delegatedGroupId,
              }),
            );
            if (delegatedGroupId || isStaffCommandPayload(payload)) {
              void loadTeamGroups();
            }
            if (payload.confirmation_required && typeof payload.operation_id === 'string') {
              const alreadyHandled = commandId && handledCommandModalsRef.current.has(commandId);
              if (!alreadyHandled) {
                if (commandId) {
                  recordBoundedToken(handledCommandModalsRef.current, commandId);
                }
                openCommandConfirmationModal(payload.operation_id, sid || activeSessionRef.current, {
                  unlockRequired: Boolean(payload.unlock_required),
                  requestDigest: typeof payload.request_digest === 'string' ? payload.request_digest : undefined,
                  previewDigest: typeof payload.preview_digest === 'string' ? payload.preview_digest : undefined,
                  operationInput: payload.operation_input,
                  lines: Array.isArray(payload.lines) ? (payload.lines as string[]) : undefined,
                });
              }
            }
          } else if (frame.type === 'turn.completed' || frame.type === 'turn.failed' || frame.type === 'turn.cancelled') {
            setTimeline((prev) => {
              const settled = prev.map((i) => (i.streaming ? { ...i, streaming: false } : i));
              if (frame.type !== 'turn.failed') return settled;
              const failId =
                typeof frame.session_seq === 'number' && frame.session_seq > 0
                  ? `ev-${frame.session_seq}`
                  : `turn-failed-${frame.turn_id || frame.ws_seq || Date.now()}`;
              let lastUserText: string | undefined;
              for (let idx = settled.length - 1; idx >= 0; idx -= 1) {
                if (settled[idx].role === 'user' && settled[idx].content.trim().length > 0) {
                  lastUserText = settled[idx].content.trim();
                  break;
                }
              }
              const budgetFailure = parseBudgetFailure(payload, lastUserText);
              return mergeTimelineItems(settled, [
                {
                  id: failId,
                  role: 'system',
                  content: formatTurnFailure(payload),
                  isError: true,
                  budgetFailure,
                  turnId: frame.turn_id,
                  sequence: frame.session_seq,
                },
              ]);
            });
          }
        } else if (frame.stream === 'approval') {
          if (frame.type === 'approval.opened' || frame.type === 'approval.created' || frame.type === 'approval.updated') {
            const tokenId = String(payload.token_id || '');
            if (tokenId) {
              void (async () => {
                let hydrated: ApprovalCard | null = null;
                try {
                  const fetched = await client.getApproval(tokenId);
                  if (fetched && fetched.token_id) {
                    hydrated = fetched;
                  }
                } catch {
                  hydrated = null;
                }
                if (!hydrated) {
                  try {
                    const list = await client.listApprovals();
                    hydrated = list.find((a) => a.token_id === tokenId) || null;
                  } catch {
                    hydrated = null;
                  }
                }
                if (!hydrated && typeof payload.card_text === 'string' && payload.card_text) {
                  hydrated = {
                    ...(payload as unknown as ApprovalCard),
                    session_id: String(payload.session_id || frame.session_id || ''),
                  };
                }
                if (!hydrated || settledApprovalsRef.current.has(tokenId)) {
                  return;
                }
                const card = hydrated;
                const isOpen = card.state === 'pending' || card.state === 'opening' || !card.state;
                setApprovals((prev) => {
                  const rest = prev.filter((a) => a.token_id !== card.token_id);
                  return isOpen ? [card, ...rest] : rest;
                });
                if (isOpen) {
                  client.bridge.notify(
                    'Aura Approval Required',
                    card.ask?.title || (card.card_text ? `${card.tool_name}: ${card.card_text}` : card.tool_name),
                  );
                }
              })();
            }
          } else if (frame.type === 'approval.settled' || frame.type === 'approval.resolved') {
            const tokenId = String(payload.token_id || '');
            const decision = String(payload.decision || payload.state || 'settled');
            recordBoundedToken(settledApprovalsRef.current, tokenId);
            const foundApproval = approvalsRef.current.find((a) => a.token_id === tokenId);
            if (foundApproval) {
              setSettledApprovals((hist) => [
                { ...foundApproval, state: decision === 'reject' || decision === 'rejected' ? 'denied' : decision },
                ...hist.filter((h) => h.token_id !== tokenId),
              ].slice(0, 50));
            }
            setApprovals((prev) => prev.filter((a) => a.token_id !== tokenId));
            const byDevice = String(payload.resolved_by_device_label || payload.device_label || '');
            if (tokenId && byDevice && byDevice !== meRef.current?.device_name) {
              const key = `permission:${tokenId}`;
              setDecidedElsewhereMap((prev) => ({
                ...prev,
                [key]: `Already allowed on ${byDevice}`,
              }));
              window.setTimeout(() => {
                setDecidedElsewhereMap((prev) => {
                  const next = { ...prev };
                  delete next[key];
                  return next;
                });
              }, 4000);
            }
          } else if (
            frame.type === 'clarification.opened' ||
            frame.type === 'clarification.created' ||
            frame.type === 'clarification.updated'
          ) {
            const tokenId = String(payload.token_id || '');
            if (tokenId) {
              void (async () => {
                let hydrated: ClarificationItem | null = null;
                try {
                  const fetched = await client.getClarification(tokenId);
                  if (fetched && fetched.token_id) {
                    hydrated = fetched;
                  }
                } catch {
                  hydrated = null;
                }
                if (!hydrated) {
                  try {
                    const list = await client.listClarifications();
                    hydrated = list.find((c) => c.token_id === tokenId) || null;
                  } catch {
                    hydrated = null;
                  }
                }
                if (!hydrated && Array.isArray(payload.questions) && payload.questions.length > 0) {
                  hydrated = {
                    ...(payload as unknown as ClarificationItem),
                    session_id: String(payload.session_id || frame.session_id || ''),
                  };
                }
                if (!hydrated || settledClarificationsRef.current.has(tokenId)) {
                  return;
                }
                const item = hydrated;
                setClarifications((prev) => {
                  const rest = prev.filter((c) => c.token_id !== item.token_id);
                  if (item.state && TERMINAL_CLARIFICATION_STATES.has(item.state)) {
                    return rest;
                  }
                  return [item, ...rest];
                });
              })();
            }
          } else if (frame.type === 'clarification.settled' || frame.type === 'clarification.resolved') {
            const tokenId = String(payload.token_id || '');
            const stateLabel = String(payload.state || 'answered');
            recordBoundedToken(settledClarificationsRef.current, tokenId);
            const foundClarification = clarificationsRef.current.find((c) => c.token_id === tokenId);
            if (foundClarification) {
              setSettledClarifications((hist) => [
                { ...foundClarification, state: stateLabel },
                ...hist.filter((h) => h.token_id !== tokenId),
              ].slice(0, 50));
            }
            setClarifications((prev) => prev.filter((c) => c.token_id !== tokenId));
          } else if (frame.type === 'broadcast.delivered') {
            setLatestBroadcastFrame(frame);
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
          if (frame.type === 'team.group.updated') {
            const incoming = payload as unknown as TeamGroup;
            if (incoming && typeof incoming.id === 'string' && incoming.id) {
              missingTeamGroupIdsRef.current.delete(incoming.id);
              setTeamGroups((prev) => mergeTeamGroup(prev, incoming));
              setTeamLastUpdatedAt(new Date().toISOString());
              setTeamGroupsError(null);
            }
          } else if (frame.type === 'activity.staff.clarification') {
            const tokenId = String(payload.token_id || '');
            const state = String(payload.state || '').toLowerCase();
            if (tokenId) {
              if (state && state !== 'pending') {
                recordBoundedToken(settledClarificationsRef.current, tokenId);
                const foundClarification = clarificationsRef.current.find((c) => c.token_id === tokenId);
                if (foundClarification) {
                  setSettledClarifications((hist) => [
                    { ...foundClarification, state },
                    ...hist.filter((h) => h.token_id !== tokenId),
                  ].slice(0, 50));
                }
                setClarifications((prev) => prev.filter((c) => c.token_id !== tokenId));
              } else {
                void (async () => {
                  let hydrated: ClarificationItem | null = null;
                  try {
                    const fetched = await client.getClarification(tokenId);
                    if (fetched && fetched.token_id) {
                      hydrated = fetched;
                    }
                  } catch {
                    hydrated = null;
                  }
                  if (!hydrated) {
                    try {
                      const list = await client.listClarifications();
                      hydrated = list.find((c) => c.token_id === tokenId) || null;
                    } catch {
                      hydrated = null;
                    }
                  }
                  if (!hydrated) {
                    const questionText = typeof payload.question === 'string' ? payload.question.trim() : '';
                    if (questionText) {
                      const parentSessionId = String(payload.parent_session_id || frame.session_id || '');
                      const contextSummary =
                        typeof payload.context_summary === 'string' ? payload.context_summary.trim() : '';
                      hydrated = {
                        kind: 'staff',
                        token_id: tokenId,
                        clarification_id: tokenId,
                        session_id: parentSessionId,
                        parent_session_id: parentSessionId || undefined,
                        child_id: typeof payload.child_id === 'string' ? payload.child_id : undefined,
                        specialist_id:
                          typeof payload.specialist_id === 'string' ? payload.specialist_id : undefined,
                        specialist_name:
                          typeof payload.specialist_name === 'string' ? payload.specialist_name : undefined,
                        questions: [
                          {
                            question: contextSummary ? `${questionText}\n\n${contextSummary}` : questionText,
                            options: [],
                            allow_other: true,
                          },
                        ],
                        current_index: 0,
                        awaiting_free_text: true,
                        state: 'pending',
                        created_at: new Date().toISOString(),
                        expires_at: typeof payload.expires_at === 'string' ? payload.expires_at : '',
                      };
                    }
                  }
                  if (!hydrated || settledClarificationsRef.current.has(tokenId)) {
                    return;
                  }
                  const item = hydrated;
                  const isOpen = !item.state || item.state === 'pending';
                  setClarifications((prev) => {
                    const rest = prev.filter((c) => c.token_id !== item.token_id);
                    return isOpen ? [item, ...rest] : rest;
                  });
                  if (isOpen) {
                    const specialistLabel = item.specialist_name || item.specialist_id || 'Specialist';
                    const questionText =
                      item.questions?.[0]?.question ||
                      (typeof payload.question === 'string' ? payload.question : 'Needs your input');
                    client.bridge.notify('Aura Question from Specialist', `${specialistLabel}: ${questionText}`);
                  }
                })();
              }
            }
          }
        } else if (frame.stream === 'system' && frame.type === 'session.revoked') {
          const revokedPayload = payload as unknown as SessionRevokedPayload;
          saveAuthNotice({
            kind: 'revoked',
            by_device_label:
              typeof revokedPayload.by_device_label === 'string'
                ? revokedPayload.by_device_label
                : undefined,
            revoked_at:
              typeof revokedPayload.revoked_at === 'string'
                ? revokedPayload.revoked_at
                : undefined,
          });
          if (client.bridge.mode === 'tauri') {
            setDesktopRevoked(true);
          }
        } else if (frame.stream === 'system' && frame.type === 'web.browser_login.pending') {
          const pending = payload as unknown as WebBrowserLoginPendingPayload;
          if (pending.login_id && Array.isArray(pending.choices)) {
            setPendingBrowserLogin(pending);
          }
        } else if (frame.stream === 'system' && frame.type === 'inbox.changed') {
          const changed = payload as unknown as InboxChangedPayload;
          setInboxChangeSeq((n) => n + 1);
          if (typeof changed.needs === 'number') {
            setInboxNeedsCount(changed.needs);
          }
          if (typeof changed.updates_unseen === 'number') {
            setInboxUpdatesUnseen(changed.updates_unseen);
          }
          if (activeSessionRef.current) {
            void client
              .getInbox({ sessionId: activeSessionRef.current, limit: 50 })
              .then((res) => setSessionInboxItems(res.items || []))
              .catch(() => undefined);
          }
          void client
            .listSessions({ limit: 50 })
            .then((res) => {
              if (Array.isArray(res.sessions)) {
                setSessions(res.sessions);
              }
            })
            .catch(() => undefined);
        } else if (frame.stream === 'system' && frame.type === 'security.changed') {
          setLatestSecurityFrame(frame);
          void client.listSessions({ limit: 50 }).then((res) => {
            if (Array.isArray(res.sessions)) {
              setSessions(res.sessions);
            }
          }).catch(() => {});
        } else if (frame.stream === 'system' && frame.type === 'config.updated') {
          setLatestConfigFrame(frame);
          ownerTimezoneLoadedRef.current = false;
          if (meRef.current && teamSurfaceVisibleRef.current) {
            ownerTimezoneLoadedRef.current = true;
            void refreshOwnerTimezone();
          }
          void refreshPersonasList();
        } else if (
          frame.stream === 'system' &&
          (frame.type === 'system.update.progress' || frame.type === 'system.update.completed')
        ) {
          setLatestSystemUpdateFrame(frame);
          if (frame.type === 'system.update.completed' && client.bridge.mode === 'web') {
            const completed = payload as { state?: string; current_version?: string };
            if (completed?.state === 'succeeded') {
              setServerDriftEvent({
                reason: 'server_updated',
                currentVersion: completed.current_version,
                message: 'Aura Server has updated. Reload to load the matching workspace.',
              });
            }
          }
        } else if (
          frame.stream === 'system' &&
          (frame.type === 'device.push.changed' || frame.type === 'push.result')
        ) {
          setLatestPushFrame(frame);
        } else if (frame.stream === 'system' && frame.type === 'project.changed') {
          const changed = payload as unknown as ProjectChangedPayload;
          if (changed.project_id) {
            if (changed.action === 'deleted') {
              const existing = projectsRef.current.find((p) => p.id === changed.project_id);
              const deletedHadSecurityDefaults = Boolean(
                existing?.default_approval_mode || existing?.default_sandbox_mode,
              );
              setProjects((prev) => prev.filter((p) => p.id !== changed.project_id));
              setSessions((prev) =>
                prev.map((s) =>
                  s.project_id === changed.project_id
                    ? {
                        ...s,
                        project_id: null,
                        project_slug: undefined,
                        project_name: undefined,
                        project_host_kind: undefined,
                        project_folder_count: undefined,
                      }
                    : s,
                ),
              );
              setActiveProjectId((curr) => (curr === changed.project_id ? null : curr));
              setProjectFilter((curr) => (curr === changed.project_id ? 'all' : curr));
              if (deletedHadSecurityDefaults) {
                void client
                  .listSessions({ limit: 50 })
                  .then((res) => {
                    if (Array.isArray(res.sessions)) {
                      setSessions(res.sessions);
                    }
                  })
                  .catch(() => {});
              }
            } else if (changed.project) {
              const nextProject = changed.project;
              const prevProj = projectsRef.current.find((p) => p.id === nextProject.id);
              const securityDefaultsChanged = prevProj
                ? (prevProj.default_approval_mode || '') !== (nextProject.default_approval_mode || '') ||
                  (prevProj.default_sandbox_mode || '') !== (nextProject.default_sandbox_mode || '')
                : Boolean(nextProject.default_approval_mode || nextProject.default_sandbox_mode);
              setProjects((prev) => {
                const idx = prev.findIndex((p) => p.id === nextProject.id);
                if (idx >= 0) {
                  const copy = [...prev];
                  copy[idx] = nextProject;
                  return copy;
                }
                return [nextProject, ...prev];
              });
              setSessions((prev) =>
                prev.map((s) =>
                  s.project_id === nextProject.id
                    ? {
                        ...s,
                        project_slug: nextProject.slug,
                        project_name: nextProject.name,
                        project_host_kind: nextProject.host_kind,
                        project_folder_count: nextProject.folders.length,
                      }
                    : s,
                ),
              );
              if (securityDefaultsChanged) {
                void client
                  .listSessions({ limit: 50 })
                  .then((res) => {
                    if (Array.isArray(res.sessions)) {
                      setSessions(res.sessions);
                    }
                  })
                  .catch(() => {});
              }
            } else {
              void refreshProjectsList();
              void client
                .listSessions({ limit: 50 })
                .then((res) => {
                  if (Array.isArray(res.sessions)) {
                    setSessions(res.sessions);
                  }
                })
                .catch(() => {});
            }
          }
        } else if (frame.stream === 'system' && frame.type === 'diagnostics.client_error') {
          setLatestDiagnosticsFrame(frame);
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
            setProjects((prev) =>
              prev.map((p) =>
                p.host_kind === 'node' && p.device_id === presence.device_id
                  ? {
                      ...p,
                      online: presence.online && !presence.panic_halted,
                      manifest_drift: presence.manifest_drift ?? p.manifest_drift,
                      folders: p.folders.map((f) => ({
                        ...f,
                        online: presence.online && !presence.panic_halted,
                        manifest_drift: presence.manifest_drift ?? f.manifest_drift,
                      })),
                    }
                  : p,
              ),
            );
          }
        } else if (frame.stream === 'audio') {
          if (frame.type === 'talk.started') {
            const talkId = typeof payload.talk_id === 'string' ? payload.talk_id : '';
            const startedSessionId =
              typeof payload.session_id === 'string' ? payload.session_id : frame.session_id || '';
            const mode = typeof payload.mode === 'string' ? payload.mode : 'auto';
            const effectiveStt = typeof payload.effective_stt === 'string' ? payload.effective_stt : 'device';
            const effectiveTts = typeof payload.effective_tts === 'string' ? payload.effective_tts : 'device';
            const generationId = typeof payload.generation_id === 'number' ? payload.generation_id : undefined;
            setLatestTalkStarted({
              id: `talk-started-${frame.ws_seq || Date.now()}-${Math.random()}`,
              talkId,
              sessionId: startedSessionId,
              mode,
              effectiveStt,
              effectiveTts,
              generationId,
            });
          } else if (frame.type === 'talk.speak_text') {
            const text = typeof payload.text === 'string' ? payload.text : '';
            const final = Boolean(payload.final);
            const talkId = typeof payload.talk_id === 'string' ? payload.talk_id : '';
            const generationId = typeof payload.generation_id === 'number' ? payload.generation_id : undefined;
            const seq = typeof payload.seq === 'number' ? payload.seq : undefined;
            if (text || final) {
              setLatestTalkSpeakText({
                id: `talk-speak-${frame.ws_seq || Date.now()}-${Math.random()}`,
                talkId,
                generationId,
                seq,
                text,
                final,
              });
            }
          } else if (frame.type === 'transcript' || frame.type === 'talk.transcript') {
            const text = String(payload.text || '');
            if (text) {
              setTalkTranscripts((prev) => [
                ...prev,
                {
                  id: `tr-${Date.now()}-${Math.random()}`,
                  role: payload.role === 'assistant' ? 'assistant' : 'user',
                  text,
                  kind: 'transcript',
                },
              ]);
            }
          } else if (frame.type === 'talk.error') {
            const msg = String(payload.message || payload.code || 'Talk Mode error');
            const code = typeof payload.code === 'string' ? payload.code : undefined;
            const fallback = typeof payload.fallback === 'string' && payload.fallback.trim() ? payload.fallback.trim() : undefined;
            const talkId = typeof payload.talk_id === 'string' ? payload.talk_id : undefined;
            setTalkTranscripts((prev) => [
              ...prev,
              {
                id: `talk-err-${frame.ws_seq || Date.now()}-${Math.random()}`,
                role: 'system',
                text: msg,
                kind: 'error',
                code,
                fallback,
                talkId,
              },
            ]);
          } else if (frame.type === 'talk.terminated') {
            const reason = String(payload.reason || '').replace(/_/g, ' ');
            const detail = String(payload.message || '');
            const msg = detail || (reason ? `Talk session ended: ${reason}` : 'Talk session ended.');
            setTalkTranscripts((prev) => [
              ...prev,
              {
                id: `talk-term-${frame.ws_seq || Date.now()}-${Math.random()}`,
                role: 'system',
                text: msg,
                kind: 'terminated',
              },
            ]);
          }
        }
      },
    });
    transportRef.current = transport;
    return () => {
      transport.close();
      transportRef.current = null;
    };
  }, [
    me,
    client,
    loadSessionEvents,
    loadTeamGroups,
    refreshOwnerTimezone,
    navigate,
    openCommandConfirmationModal,
    refreshProjectsList,
    enqueueModelDelta,
    flushPendingDeltas,
    clearPendingDeltas,
  ]);

  useEffect(() => {
    if (!me || !client.bridge.onAstralFocusApproval) return;
    return client.bridge.onAstralFocusApproval((event) => {
      navigate('/inbox');
      const targetId = (event.approval_id || '').trim();
      void client
        .listApprovals()
        .then((list) => {
          if (!targetId) {
            setApprovals(list);
            return;
          }
          const matched = list.find(
            (card) => card.approval_id === targetId || card.token_id === targetId,
          );
          if (matched) {
            setApprovals([matched, ...list.filter((card) => card.token_id !== matched.token_id)]);
          } else {
            setApprovals(list);
          }
        })
        .catch(() => undefined);
    });
  }, [me, client, navigate]);

  const activeProjects = useMemo(
    () => sortProjects(projects.filter((p) => !p.archived)),
    [projects],
  );
  const effectiveSessionView: 'all' | 'by_project' =
    sessionViewPref ?? (activeProjects.length >= 1 ? 'by_project' : 'all');

  const handleSetSessionView = (mode: 'all' | 'by_project') => {
    setSessionViewPref(mode);
    try {
      if (typeof window !== 'undefined') {
        window.localStorage?.setItem('aura.sidebar.session_view', mode);
      }
    } catch {
      return;
    }
  };

  const activeSession = sessions.find((s) => s.id === activeSessionId) || null;
  const activeSandboxExpiresAt = activeSession?.sandbox_expires_at || '';

  useEffect(() => {
    if (!activeSandboxExpiresAt) return;
    const now = Date.now();
    setSecurityNowMs(now);
    const expiresAtMs = new Date(activeSandboxExpiresAt).getTime();
    let refreshedOnExpiry = false;
    const triggerExpiryRefresh = () => {
      if (refreshedOnExpiry) return;
      refreshedOnExpiry = true;
      void client
        .listSessions({ limit: 50 })
        .then((res) => {
          if (Array.isArray(res.sessions)) {
            setSessions(res.sessions);
          }
        })
        .catch(() => {});
    };

    const intervalId = setInterval(() => {
      const tickNow = Date.now();
      setSecurityNowMs(tickNow);
      if (Number.isFinite(expiresAtMs) && tickNow >= expiresAtMs) {
        triggerExpiryRefresh();
      }
    }, 15_000);

    let expiryTimeoutId: ReturnType<typeof setTimeout> | null = null;
    if (Number.isFinite(expiresAtMs)) {
      const remainingMs = Math.max(0, expiresAtMs - now);
      if (remainingMs === 0) {
        triggerExpiryRefresh();
      } else if (remainingMs < 2_147_483_000) {
        expiryTimeoutId = setTimeout(() => {
          setSecurityNowMs(Date.now());
          triggerExpiryRefresh();
        }, remainingMs + 50);
      }
    }

    return () => {
      clearInterval(intervalId);
      if (expiryTimeoutId !== null) {
        clearTimeout(expiryTimeoutId);
      }
    };
  }, [activeSandboxExpiresAt, client]);
  const resolvedProjectId = activeSession ? (activeSession.project_id ?? null) : activeProjectId;
  const activeProject = useMemo(
    () => (resolvedProjectId ? projects.find((p) => p.id === resolvedProjectId) || null : null),
    [projects, resolvedProjectId],
  );
  const activeProjectAvailability = useMemo(
    () => getProjectAvailability(activeProject, nodeTargets),
    [activeProject, nodeTargets],
  );
  const activePersona =
    personas.find((p) => p.id === (activeSession?.agent_id || activeProject?.default_persona_id || defaultAgentId)) ||
    personas[0] || { id: defaultAgentId, name: 'Aura', is_default: true };

  const visibleChatPersonas = useMemo(() => {
    const sessionPersonaIds = new Set(sessions.map((s) => s.agent_id).filter(Boolean));
    return filterVisibleChatPersonas(personas, activePersona.id, sessionPersonaIds);
  }, [personas, activePersona.id, sessions]);

  const enabledPersonas = useMemo(
    () => personas.filter((p) => p.enabled !== false),
    [personas],
  );

  const effectivePersonaFilter = useMemo(
    () => (personaFilter && visibleChatPersonas.some((p) => p.id === personaFilter) ? personaFilter : ''),
    [personaFilter, visibleChatPersonas],
  );

  const filteredSessions = useMemo(() => {
    const q = sessionSearch.trim().toLowerCase();
    return sessions.filter((s) => {
      if (effectivePersonaFilter && s.agent_id !== effectivePersonaFilter) return false;
      if (projectFilter === 'general' && s.project_id) return false;
      if (projectFilter !== 'all' && projectFilter !== 'general' && s.project_id !== projectFilter) return false;
      if (!q) return true;
      return (
        (s.title || '').toLowerCase().includes(q) ||
        (s.preview || '').toLowerCase().includes(q) ||
        (s.project_name || '').toLowerCase().includes(q) ||
        s.id.toLowerCase().includes(q)
      );
    });
  }, [sessions, effectivePersonaFilter, projectFilter, sessionSearch]);

  const groupedSessions = useMemo(
    () => groupSessionsByProject(filteredSessions, projects),
    [filteredSessions, projects],
  );

  const openAddProjectModal = (initialNodeId?: string) => {
    setAddProjectInitialNodeId(initialNodeId);
    setAddProjectOpen(true);
    setProjectSwitcherOpen(false);
  };

  const handleSelectSession = async (sid: string, keepTeamHighlight = false) => {
    clearPendingDeltas();
    setPendingAskAbout(null);
    if (!keepTeamHighlight) {
      highlightTeamGroup(null);
    }
    setActiveSessionId(sid);
    const chosen = sessions.find((s) => s.id === sid);
    setActiveProjectId(chosen?.project_id || null);
    setProjectSwitcherOpen(false);
    setNav('chat');
    if (typeof window !== 'undefined') {
      window.history.pushState({}, '', `/chat/${encodeURIComponent(sid)}`);
    }
    await loadSessionEvents(sid);
  };

  const handleNewChat = async (
    explicitProjectId?: string | null,
    initialAskAbout?: AskAboutContext | null,
  ) => {
    const targetProjectId =
      explicitProjectId !== undefined
        ? explicitProjectId
        : projectFilter !== 'all' && projectFilter !== 'general'
          ? projectFilter
          : null;
    const targetProject = targetProjectId ? projects.find((p) => p.id === targetProjectId) || null : null;
    const agent = targetProject?.default_persona_id || effectivePersonaFilter || defaultAgentId || 'main';
    setProjectSwitcherOpen(false);
    setPendingAskAbout(null);

    if (targetProjectId) {
      try {
        const res = await client.createSession({
          project_id: targetProjectId,
          agent_id: agent,
        });
        const created = res.session;
        setSessions((prev) => [created, ...prev.filter((s) => s.id !== created.id)]);
        clearPendingDeltas();
        setActiveSessionId(created.id);
        setActiveProjectId(created.project_id || targetProjectId);
        setPendingAskAbout(initialAskAbout ?? null);
        setTimeline([]);
        setLatestSeq(0);
        setNav('chat');
        if (typeof window !== 'undefined') {
          window.history.pushState({}, '', `/chat/${encodeURIComponent(created.id)}`);
        }
        return;
      } catch (err) {
        setGlobalNotice({
          kind: 'danger',
          text: err instanceof Error ? err.message : 'Failed to create session in project',
        });
        return;
      }
    }

    const nextId = generateNativeSessionId(agent);
    clearPendingDeltas();
    setActiveSessionId(nextId);
    setActiveProjectId(null);
    setPendingAskAbout(initialAskAbout ?? null);
    setTimeline([]);
    setLatestSeq(0);
    setNav('chat');
    if (typeof window !== 'undefined') {
      window.history.pushState({}, '', `/chat/${encodeURIComponent(nextId)}`);
    }
  };

  const handleChangeSessionProject = async (sid: string, nextProjectId: string | null) => {
    const targetProject = nextProjectId ? projects.find((p) => p.id === nextProjectId) || null : null;
    const previousActiveProjectId = activeProjectId;
    const previousSession = sessions.find((s) => s.id === sid);
    if (sid === activeSessionId) {
      setActiveProjectId(nextProjectId);
    }
    setProjectSwitcherOpen(false);
    setMovingSessionId(null);
    if (!previousSession) return;
    setSessions((prev) =>
      prev.map((s) =>
        s.id === sid
          ? {
              ...s,
              project_id: nextProjectId,
              project_slug: targetProject?.slug,
              project_name: targetProject?.name,
              project_host_kind: targetProject?.host_kind,
              project_folder_count: targetProject?.folders.length,
            }
          : s,
      ),
    );
    try {
      const updated = await client.updateSessionProject(sid, nextProjectId);
      if (updated && (updated.approval_mode !== undefined || updated.sandbox_mode !== undefined)) {
        setSessions((prev) =>
          prev.map((s) =>
            s.id === sid
              ? {
                  ...s,
                  approval_mode: updated.approval_mode !== undefined ? updated.approval_mode : s.approval_mode,
                  approval_source: updated.approval_source !== undefined ? updated.approval_source : s.approval_source,
                  approval_mode_override:
                    updated.approval_mode_override !== undefined
                      ? updated.approval_mode_override
                      : s.approval_mode_override,
                  sandbox_mode: updated.sandbox_mode !== undefined ? updated.sandbox_mode : s.sandbox_mode,
                  sandbox_source: updated.sandbox_source !== undefined ? updated.sandbox_source : s.sandbox_source,
                  sandbox_mode_override:
                    updated.sandbox_mode_override !== undefined
                      ? updated.sandbox_mode_override
                      : s.sandbox_mode_override,
                  sandbox_expires_at:
                    updated.sandbox_expires_at !== undefined ? updated.sandbox_expires_at : s.sandbox_expires_at,
                }
              : s,
          ),
        );
      }
    } catch (err) {
      if (sid === activeSessionId) {
        setActiveProjectId(previousActiveProjectId);
      }
      setSessions((prev) =>
        prev.map((s) =>
          s.id === sid
            ? {
                ...s,
                project_id: previousSession.project_id,
                project_slug: previousSession.project_slug,
                project_name: previousSession.project_name,
                project_host_kind: previousSession.project_host_kind,
                project_folder_count: previousSession.project_folder_count,
              }
            : s,
        ),
      );
      setGlobalNotice({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to update session project',
      });
    }
  };

  const handleChatOnNode = (node: NodeTarget) => {
    const existing = activeProjects.find(
      (p) => p.host_kind === 'node' && p.device_id === node.device_id,
    );
    if (existing) {
      void handleNewChat(existing.id);
      return;
    }
    openAddProjectModal(node.device_id);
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

  const closeDeletePrompt = () => {
    setPendingDelete(null);
    setDeleteError(null);
  };

  const handleConfirmDelete = async () => {
    if (!pendingDelete) return;
    const { id, cascade } = pendingDelete;
    setDeleteBusy(true);
    setDeleteError(null);
    let removed: Set<string>;
    try {
      const result = await client.deleteSession(id, cascade);
      removed = new Set(result.deleted_session_ids?.length ? result.deleted_session_ids : [id]);
    } catch (err) {
      if (err instanceof AuraApiError && err.code === 'not_found') {
        removed = new Set([id]);
      } else {
        if (!cascade && err instanceof AuraApiError && err.code === 'session_has_forks') {
          setPendingDelete({ ...pendingDelete, cascade: true });
        } else {
          setDeleteError(deleteFailureMessage(err, cascade));
        }
        return;
      }
    } finally {
      setDeleteBusy(false);
    }
    const remaining = sessions.filter((s) => !removed.has(s.id));
    setSessions(remaining);
    setTeamGroups((prev) => prev.filter((g) => !removed.has(g.session_id)));
    closeDeletePrompt();
    if (activeSessionId && removed.has(activeSessionId)) {
      if (remaining[0]) {
        await handleSelectSession(remaining[0].id);
      } else {
        await handleNewChat(null);
      }
    }
  };

  const handleSendMessage = async (payload: ComposerSubmitPayload, targetSessionId?: string) => {
    const sid = targetSessionId || activeSessionId || generateNativeSessionId(defaultAgentId);
    if (sid !== activeSessionId) setActiveSessionId(sid);

    const localId = `local-${Date.now()}`;
    const optimisticAttachments: ChatAttachmentItem[] =
      payload.attachments && payload.attachments.length > 0
        ? payload.attachments.map((att) => {
            const mediaType = att.media_type || (att.kind === 'image' ? 'image/png' : 'application/octet-stream');
            return {
              id: att.primary_artifact_id,
              artifactId: att.primary_artifact_id,
              filename: att.filename || att.primary_artifact_id,
              mediaType,
              sizeBytes: att.size_bytes,
              isImage: isSafeRasterImageMime(mediaType),
            };
          })
        : payload.attachmentIds.map((id) => ({
            id,
            artifactId: id,
            filename: id,
            mediaType: 'application/octet-stream',
            isImage: false,
          }));
    if (payload.text || optimisticAttachments.length > 0) {
      setTimeline((prev) => [
        ...prev,
        {
          id: localId,
          role: 'user',
          content: payload.text,
          attachments: optimisticAttachments.length > 0 ? optimisticAttachments : undefined,
        },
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
        project_id: payload.projectId || undefined,
        about: payload.about,
      });
      if (payload.about) {
        setPendingAskAbout(null);
      }
      if (res.kind === 'command') {
        setActiveTurnSessionId((curr) => (curr === sid ? null : curr));
        const cmdId = res.command_id ? `cmd-${res.command_id}` : `cmd-res-${Date.now()}`;
        const cmdObj = res as unknown as Record<string, unknown>;
        const delegatedGroupId = extractCommandDelegatedGroupId(cmdObj);
        setTimeline((prev) =>
          upsertCommandTimelineItem(prev, cmdId, (res.lines || []).join('\n'), {
            isError: Boolean(res.diagnostic),
            removeProgressId: res.command_id ? `cmd-progress-${res.command_id}` : undefined,
            teamGroupId: delegatedGroupId,
          }),
        );
        if (delegatedGroupId || isStaffCommandPayload(cmdObj)) {
          void loadTeamGroups();
        }
        if (res.confirmation_required && res.operation_id) {
          const alreadyHandled = res.command_id && handledCommandModalsRef.current.has(res.command_id);
          if (!alreadyHandled) {
            if (res.command_id) {
              recordBoundedToken(handledCommandModalsRef.current, res.command_id);
            }
            openCommandConfirmationModal(res.operation_id, res.session_id || sid, {
              unlockRequired: Boolean(res.unlock_required),
              requestDigest: res.request_digest,
              previewDigest: res.preview_digest,
              operationInput: res.operation_input,
              lines: res.lines,
            });
          }
        }
        if (res.switch_session_id && res.switch_session_id !== activeSessionRef.current) {
          await handleSelectSession(res.switch_session_id);
        }
      } else if (res.kind === 'command_async' || res.kind === 'operation_async') {
        setActiveTurnSessionId((curr) => (curr === sid ? null : curr));
        if (res.command_id) {
          const finalId = `cmd-${res.command_id}`;
          const progressId = `cmd-progress-${res.command_id}`;
          const label = res.command ? `/${res.command}` : res.operation_id || 'command';
          setTimeline((prev) =>
            prev.some((i) => i.id === finalId)
              ? prev
              : upsertCommandTimelineItem(prev, progressId, `Running ${label}...`),
          );
        }
      }
      if (!sessions.some((s) => s.id === sid)) {
        const list = await client.listSessions({ limit: 50 }).catch(() => ({ sessions: [] }));
        if (list.sessions.length > 0) setSessions(list.sessions);
      } else if (payload.projectId) {
        const matched = projects.find((p) => p.id === payload.projectId) || null;
        setSessions((prev) =>
          prev.map((s) =>
            s.id === sid && !s.project_id
              ? {
                  ...s,
                  project_id: payload.projectId,
                  project_slug: matched?.slug,
                  project_name: matched?.name,
                  project_host_kind: matched?.host_kind,
                  project_folder_count: matched?.folders.length,
                }
              : s,
          ),
        );
      }
    } catch (err) {
      setActiveTurnSessionId(null);
      setTimeline((prev) => prev.filter((item) => item.id !== localId));
      if (err instanceof AuraApiError && err.status === 409 && payload.projectId) {
        const failedProject = projects.find((p) => p.id === payload.projectId);
        if (err.code === 'project_archived') {
          setProjects((prev) =>
            prev.map((p) => (p.id === payload.projectId ? { ...p, archived: true } : p)),
          );
        } else if (
          err.code === 'remote_node_offline' ||
          err.code === 'remote_node_halted' ||
          err.code === 'remote_node_manifest_drift'
        ) {
          setProjects((prev) =>
            prev.map((p) =>
              p.id === payload.projectId
                ? {
                    ...p,
                    online: err.code === 'remote_node_offline' || err.code === 'remote_node_halted' ? false : p.online,
                    manifest_drift: err.code === 'remote_node_manifest_drift' ? true : p.manifest_drift,
                  }
                : p,
            ),
          );
          if (failedProject?.device_id) {
            setNodeTargets((prev) =>
              prev.map((n) =>
                n.device_id === failedProject.device_id
                  ? {
                      ...n,
                      online: err.code === 'remote_node_offline' ? false : n.online,
                      panic_halted: err.code === 'remote_node_halted' ? true : n.panic_halted,
                      manifest_drift: err.code === 'remote_node_manifest_drift' ? true : n.manifest_drift,
                    }
                  : n,
              ),
            );
          }
        }
      }
      throw err;
    }
  };

  const handleLoadFullApproval = async (card: ApprovalCard) => {
    const full = await client.getApproval(card.token_id);
    if (full && full.token_id) {
      setApprovals((prev) =>
        prev.map((item) => (item.token_id === full.token_id ? { ...item, ...full } : item)),
      );
    }
  };

  const handleResolveApproval = async (
    card: ApprovalCard,
    action: ApprovalResolveAction,
  ) => {
    if (action === 'reject' || !card.unlock_required) {
      await client.resolveApproval(card.token_id, {
        action,
        arguments_digest: card.arguments_digest,
        preview_digest: card.preview_digest,
      });
      recordBoundedToken(settledApprovalsRef.current, card.token_id);
      setSettledApprovals((hist) => [
        { ...card, state: action === 'reject' ? 'denied' : 'approved' },
        ...hist.filter((h) => h.token_id !== card.token_id),
      ].slice(0, 50));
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
    recordBoundedToken(settledApprovalsRef.current, card.token_id);
    setSettledApprovals((hist) => [
      { ...card, state: 'approved' },
      ...hist.filter((h) => h.token_id !== card.token_id),
    ].slice(0, 50));
    setApprovals((prev) => prev.filter((a) => a.token_id !== card.token_id));
  };

  const handleAnswerClarification = async (
    item: ClarificationItem,
    freeText: string,
    selectedOption?: string,
  ) => {
    const questions = item.questions || [];
    const questionIndex =
      typeof item.current_index === 'number' &&
      item.current_index >= 0 &&
      item.current_index < questions.length
        ? item.current_index
        : 0;
    const currentQuestion = questions[questionIndex];

    let body: Parameters<AuraWorkspaceClient['answerClarification']>[1];
    if (item.kind === 'staff') {
      body = { status: 'free_text', free_text: freeText };
    } else if (selectedOption === CLARIFICATION_MULTI_DONE_SENTINEL) {
      body = { op: 'done', question_index: questionIndex };
    } else if (selectedOption !== undefined) {
      const optionIndex = (currentQuestion?.options || []).findIndex((opt) => {
        const label = typeof opt === 'string' ? opt : opt.label;
        const val = typeof opt === 'string' ? opt : opt.value || opt.label;
        return val === selectedOption || label === selectedOption;
      });
      if (optionIndex >= 0) {
        body = {
          op: currentQuestion?.multi_select ? 'toggle' : 'select',
          question_index: questionIndex,
          option_index: optionIndex,
        };
      } else if (currentQuestion && questions.length <= 1) {
        body = {
          status: 'answered',
          answers: [
            {
              id: currentQuestion.id || 'q1',
              prompt: currentQuestion.prompt || currentQuestion.question || '',
              selected: [selectedOption],
              other_text: '',
            },
          ],
        };
      } else {
        body = { status: 'free_text', free_text: freeText };
      }
    } else {
      body = { status: 'free_text', free_text: freeText };
    }

    const res = await client.answerClarification(item.token_id, body);
    if (res.terminal === true) {
      recordBoundedToken(settledClarificationsRef.current, item.token_id);
      setSettledClarifications((hist) => [
        { ...item, state: 'answered' },
        ...hist.filter((h) => h.token_id !== item.token_id),
      ].slice(0, 50));
      setClarifications((prev) => prev.filter((c) => c.token_id !== item.token_id));
    } else if (res.clarification) {
      setClarifications((prev) =>
        prev.map((c) => (c.token_id === item.token_id ? res.clarification : c)),
      );
    }
  };

  const handleConfirmRewind = async (checkpoint: WorkspaceCheckpoint, preview: OperationPreviewResponse) => {
    setTrustedModal({
      title: `Restore Checkpoint${checkpoint.label ? `: ${checkpoint.label}` : ''}`,
      description: 'Verify your identity to restore workspace files to this checkpoint.',
      domainLabel: 'aura-operation-unlock-v1',
      previewLines: preview.lines,
      confirmLabel: 'Restore Checkpoint',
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

  const handleEnrollWorkspacePasskey = async () => {
    setEnrollingWorkspacePasskey(true);
    try {
      const creation = await client.beginWebAuthnRegistration();
      const attestation = await createWebAuthnCredential(creation);
      await client.finishWebAuthnRegistration(attestation);
      setPasskeyHint();
      setMe((prev) => (prev ? { ...prev, passkey_enrolled: true } : prev));
      setGlobalNotice({
        kind: 'success',
        text: 'Fingerprint sign-in is ready on this browser.',
      });
    } catch (err) {
      setGlobalNotice({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Passkey enrollment failed',
      });
    } finally {
      setEnrollingWorkspacePasskey(false);
    }
  };

  const personaDisplayNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const p of personas) {
      map.set(p.id, p.name || p.id);
    }
    return map;
  }, [personas]);

  const bucketedFlatSessions = useMemo(() => {
    const groups: Array<{ label: string; items: SessionListItem[] }> = [];
    for (const s of filteredSessions) {
      const label = sessionDateBucketLabel(s.updated_at || s.created_at);
      const last = groups[groups.length - 1];
      if (last && last.label === label) {
        last.items.push(s);
      } else {
        groups.push({ label, items: [s] });
      }
    }
    return groups;
  }, [filteredSessions]);

  useEffect(() => {
    if (typeof window === 'undefined') return;
    const onResize = () => {
      if (window.innerWidth > 0) {
        setViewportWidth(window.innerWidth);
      }
    };
    window.addEventListener('resize', onResize);
    return () => window.removeEventListener('resize', onResize);
  }, []);

  useEffect(() => {
    if (!personaSwitcherOpen) return;
    const onPointerDown = (e: MouseEvent) => {
      if (personaSwitcherRef.current && !personaSwitcherRef.current.contains(e.target as Node)) {
        setPersonaSwitcherOpen(false);
        setPersonaSearchQuery('');
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setPersonaSwitcherOpen(false);
        setPersonaSearchQuery('');
      }
    };
    document.addEventListener('mousedown', onPointerDown);
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('mousedown', onPointerDown);
      document.removeEventListener('keydown', onKeyDown);
    };
  }, [personaSwitcherOpen]);

  const { renderedRailWidth, renderedWorkbenchWidth, effectiveRailMax, effectiveWorkbenchMax } = useMemo(() => {
    const showWorkbench = drawerOpen && nav === 'chat';
    if (viewportWidth <= 1199) {
      return {
        renderedRailWidth: railWidth,
        renderedWorkbenchWidth: workbenchWidth,
        effectiveRailMax: RAIL_WIDTH_MAX,
        effectiveWorkbenchMax: WORKBENCH_WIDTH_MAX,
      };
    }
    const leftBase = railCollapsed ? 56 : Math.min(RAIL_WIDTH_MAX, Math.max(RAIL_WIDTH_MIN, railWidth));
    let nextRail = leftBase;
    let nextWb = showWorkbench ? Math.min(WORKBENCH_WIDTH_MAX, Math.max(WORKBENCH_WIDTH_MIN, workbenchWidth)) : 0;
    const availableForSides = Math.max(0, viewportWidth - CENTER_STAGE_MIN_WIDTH);
    if (showWorkbench && nextRail + nextWb > availableForSides) {
      if (!railCollapsed) {
        const overflow = nextRail + nextWb - availableForSides;
        const wbTrim = Math.min(overflow, Math.max(0, nextWb - WORKBENCH_WIDTH_MIN));
        nextWb -= wbTrim;
        const remOverflow = overflow - wbTrim;
        if (remOverflow > 0) {
          nextRail = Math.max(RAIL_WIDTH_MIN, nextRail - remOverflow);
        }
      } else {
        nextWb = Math.max(WORKBENCH_WIDTH_MIN, availableForSides - 56);
      }
    } else if (!showWorkbench && !railCollapsed && nextRail > availableForSides) {
      nextRail = Math.max(RAIL_WIDTH_MIN, availableForSides);
    }
    const railMax = Math.max(
      RAIL_WIDTH_MIN,
      Math.min(RAIL_WIDTH_MAX, viewportWidth - (showWorkbench ? nextWb : 0) - CENTER_STAGE_MIN_WIDTH),
    );
    const wbMax = Math.max(
      WORKBENCH_WIDTH_MIN,
      Math.min(WORKBENCH_WIDTH_MAX, viewportWidth - (railCollapsed ? 56 : nextRail) - CENTER_STAGE_MIN_WIDTH),
    );
    return {
      renderedRailWidth: railCollapsed ? railWidth : nextRail,
      renderedWorkbenchWidth: showWorkbench ? nextWb : workbenchWidth,
      effectiveRailMax: railMax,
      effectiveWorkbenchMax: wbMax,
    };
  }, [viewportWidth, railCollapsed, railWidth, workbenchWidth, drawerOpen, nav]);

  const handleRaiseBudgetLimit = useCallback(
    async (params: {
      period: 'daily' | 'monthly';
      nextLimitMicros: number;
      keptMessageText?: string;
    }) => {
      const liveDoc = await client.getConfig();
      const baseRevision = typeof liveDoc?.active_revision === 'number' ? liveDoc.active_revision : 0;
      const patchField = params.period === 'daily' ? 'daily_budget_micros' : 'monthly_budget_micros';
      const patch: Record<string, unknown> = {
        usage: {
          [patchField]: params.nextLimitMicros,
        },
      };
      const plan = await client.validatePatch(baseRevision, patch);
      if (!plan.valid) {
        const msg =
          (plan.errors || []).map((e) => e.message).join('; ') || 'Unable to update spending limit';
        throw new Error(msg);
      }
      let unlockProof: UnlockProof | undefined;
      if (plan.biometric_required) {
        const challenge = await client.issueChallenge(
          'config_apply',
          baseRevision,
          plan.canonical_patch_sha256,
        );
        unlockProof = await client.bridge.signUnlockChallenge({
          domain: 'config',
          nonce: challenge.nonce,
          deviceId: challenge.device_id,
          baseRevision: challenge.base_revision,
          payloadSha256: challenge.payload_sha256,
          webauthnOptions: challenge.webauthn_options,
        });
      }
      await client.applyPatch({
        baseRevision,
        patch,
        reason: `raise ${params.period} spending limit`,
        unlockProof,
      });
      const textToResend = params.keptMessageText?.trim();
      if (textToResend) {
        await handleSendMessage({
          text: textToResend,
          tierHint: '',
          effortHint: '',
          skill: '',
          attachmentIds: [],
          projectId: activeProject?.id || null,
        });
      }
    },
    [client, handleSendMessage, activeProject?.id],
  );

  const handleRetryLastTurn = useCallback(async () => {
    if (activeTurnSessionId === activeSessionId) return;
    if (activeSession?.origin && activeSession.origin !== 'app') return;
    for (let i = timeline.length - 1; i >= 0; i--) {
      const item = timeline[i];
      if (item.role === 'user' && item.content.trim().length > 0) {
        await handleSendMessage({
          text: item.content.trim(),
          tierHint: '',
          effortHint: '',
          skill: '',
          attachmentIds: [],
          projectId: activeProject?.id || null,
        });
        return;
      }
    }
  }, [timeline, handleSendMessage, activeProject?.id, activeTurnSessionId, activeSessionId, activeSession?.origin]);

  const handleSwitchPersona = useCallback(
    async (personaId: string) => {
      setPersonaSwitcherOpen(false);
      setPersonaSearchQuery('');
      if (personaId === activePersona.id && timeline.length > 0) {
        return;
      }
      setDefaultAgentId(personaId);
      const freshId = generateNativeSessionId(personaId);
      clearPendingDeltas();
      setActiveSessionId(freshId);
      setTimeline([]);
      setLatestSeq(0);
      setNav('chat');
      navigate(`/chat/${freshId}`);
    },
    [activePersona.id, timeline.length, clearPendingDeltas, navigate],
  );

  if (authRoute === 'setup') {
    const handleReadyTarget = async (target: SetupReadyTarget) => {
      setSetupInitialMode('auto');
      setSetupResumeProgress(null);
      if (target === 'devices') {
        navigate('/settings/remote_access');
      } else if (target === 'plugins') {
        navigate('/plugins');
      } else if (target === 'projects') {
        navigate('/settings/projects');
      } else {
        navigate('/settings/security_reviewer');
      }
    };
    return (
      <SetupWizard
        client={client}
        initialMode={setupInitialMode}
        initialProgress={setupResumeProgress}
        passkeyEnrolled={Boolean(me?.passkey_enrolled)}
        onComplete={async () => {
          setSetupInitialMode('auto');
          setSetupResumeProgress(null);
          navigate('/');
        }}
        onAlreadyClaimed={() => {
          setSetupInitialMode('auto');
          setSetupResumeProgress(null);
          navigate('/login');
        }}
        onOpenDesktopConnect={() => {
          setSetupInitialMode('auto');
          setSetupResumeProgress(null);
          setAuthRoute('login');
        }}
        onNavigateToTarget={handleReadyTarget}
      />
    );
  }

  if (authRoute === 'login') {
    if (client.bridge.mode === 'tauri') {
      return (
        <DesktopProfileConnectScreen
          client={client}
          reason={desktopDisconnectNotice}
          revoked={desktopRevoked}
          autoRetry={desktopAutoRetry}
          onConnected={async () => {
            setDesktopDisconnectNotice(null);
            setDesktopRevoked(false);
            setDesktopAutoRetry(false);
            navigate('/');
          }}
        />
      );
    }
    return (
      <LoginScreen
        client={client}
        onAuthenticated={async (returnTo) => {
          setPasskeyBannerDismissed(isPasskeyPromptDismissed());
          navigate(sanitizeReturnUrl(returnTo));
        }}
        onNavigate={navigate}
      />
    );
  }

  if (booting || !me) {
    return (
      <div className="wizard-shell">
        <div className="wizard-card">
          <CardSkeleton
            label={desktopStartingLocal ? 'Aura is starting' : 'Connecting to Aura Workspace'}
          />
        </div>
      </div>
    );
  }

  const inboxCount = inboxNeedsCount ?? approvals.length + clarifications.length;
  const activeTeamWorkingCount = teamGroups.filter((g) => isActiveTeamGroup(g)).length;
  const toolLogs = timeline.filter((i) => i.role === 'tool');
  const shellClasses = [
    'workspace-shell',
    railCollapsed ? 'rail-collapsed' : '',
    drawerOpen && nav === 'chat' ? 'workbench-open' : '',
  ]
    .filter(Boolean)
    .join(' ');

  const movingSession = movingSessionId ? sessions.find((s) => s.id === movingSessionId) || null : null;

  const renderSessionRow = (s: SessionListItem, showProjectTag: boolean) => {
    const personaLabel = personaDisplayNameById.get(s.agent_id) || s.agent_id;
    const relTime = formatRelativeTimeShort(s.updated_at || s.created_at);
    const isRunning = activeTurnSessionId === s.id;
    const teamCounts = computeSessionTeamCounts(teamGroups, s.id, s.team);
    const hasNeedsYou = Boolean(s.needs_you) || teamCounts.needs_you > 0;
    return (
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
              <div className="row-actions" style={{ gap: 6, width: '100%', minWidth: 0 }}>
                {isRunning && <span className="status-dot online" aria-label="Running" />}
                <span className="session-row-title" style={{ flex: 1 }}>
                  {s.title || s.preview || 'Untitled Session'}
                </span>
                {relTime && <span className="session-row-time">{relTime}</span>}
              </div>
              <span className="session-row-meta">
                <span>{personaLabel}</span>
                {hasNeedsYou && (
                  <span
                    className="team-rail-mark team-rail-mark-needs"
                    data-testid={
                      teamCounts.needs_you > 0 ? `session-team-mark-${s.id}` : `session-needs-you-${s.id}`
                    }
                  >
                    Needs you
                  </span>
                )}
                {!hasNeedsYou && teamCounts.working > 0 && (
                  <span
                    className="team-rail-mark team-rail-mark-working"
                    data-testid={`session-team-mark-${s.id}`}
                  >
                    <span className="ui-status-dot" aria-hidden="true" />
                    <span>{teamCounts.working === 1 ? 'Working' : `${teamCounts.working} working`}</span>
                  </span>
                )}
                {showProjectTag && (s.project_name || s.project_id) && (
                  <span className="badge" style={{ padding: '0 6px', fontSize: 10.5 }}>
                    {s.project_name || projects.find((p) => p.id === s.project_id)?.name || 'Project'}
                  </span>
                )}
              </span>
            </button>
          <div className="session-row-actions">
            <button
              type="button"
              className="btn btn-ghost btn-icon"
              style={{ minWidth: 26, minHeight: 26 }}
              aria-label={`Move ${s.title || s.id} to project`}
              title="Move to Project…"
              data-testid={`move-session-btn-${s.id}`}
              onClick={() => setMovingSessionId(s.id)}
            >
              <ArrowRightLeftIcon size={13} />
            </button>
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
              onClick={() => setPendingDelete({ id: s.id, title: s.title || 'Untitled chat', cascade: false })}
            >
              <TrashIcon size={13} />
            </button>
          </div>
        </>
      )}
    </div>
    );
  };

  const shellStyle = {
    '--rail-width': `${renderedRailWidth}px`,
    '--workbench-width': `${renderedWorkbenchWidth}px`,
  } as React.CSSProperties;

  return (
    <div className={shellClasses} style={shellStyle} data-testid="workspace-shell">
      <aside className="left-rail" aria-label="Workspace Navigation">
        <div className="rail-header">
          <div className="brand-mark">
            <div className="brand-glyph">
              <AuraBrandMark size={26} />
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
            <SidebarIcon size={15} />
          </button>
        </div>

        <nav className="rail-primary-nav" aria-label="Primary sections">
          {(
            [
              { id: 'chat', label: 'Chat', path: '/chat', icon: <MessageSquareIcon size={16} /> },
              { id: 'inbox', label: 'Inbox', path: '/inbox', icon: <InboxIcon size={16} />, badge: inboxCount },
              { id: 'team', label: 'Team', path: '/team', icon: <UsersIcon size={16} /> },
              { id: 'plugins', label: 'Plugins', path: '/plugins', icon: <PuzzleIcon size={16} /> },
              { id: 'canvas', label: 'Canvas', path: '/canvas', icon: <LayoutIcon size={16} /> },
              { id: 'ops', label: 'Operations', path: '/operations', icon: <ShieldAlertIcon size={16} /> },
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
                <span className="badge badge-warn mono" data-testid="inbox-badge" aria-live="polite">
                  {item.badge}
                </span>
              )}
              {!railCollapsed && item.id === 'team' && activeTeamWorkingCount > 0 && (
                <span className="team-nav-count" data-testid="team-nav-working-count">
                  {activeTeamWorkingCount} working
                </span>
              )}
              {!railCollapsed && item.id === 'inbox' && inboxCount === 0 && inboxUpdatesUnseen > 0 && (
                <span className="inbox-nav-dot" data-testid="inbox-updates-dot" aria-label="Unread updates" />
              )}
            </button>
          ))}
        </nav>

        {!railCollapsed && (
          <div className="sessions-pane" aria-label="Session history">
            <div className="sessions-controls">
              <div className="row-actions" style={{ justifyContent: 'space-between', gap: 6 }}>
                <button
                  type="button"
                  ref={newChatButtonRef}
                  className="btn btn-primary btn-sm"
                  style={{ flex: 1 }}
                  onClick={() => void handleNewChat()}
                >
                  <PlusIcon size={14} />
                  <span>New Chat</span>
                </button>
                <button
                  type="button"
                  className="btn btn-sm"
                  aria-label="New Project"
                  data-testid="sidebar-new-project-btn"
                  onClick={() => openAddProjectModal()}
                >
                  <FolderPlusIcon size={14} />
                  <span>Project</span>
                </button>
              </div>
              <input
                className="input input-sm"
                aria-label="Search sessions"
                placeholder="Search sessions..."
                value={sessionSearch}
                onChange={(e) => setSessionSearch(e.target.value)}
              />
              <div className="row-actions" style={{ justifyContent: 'space-between', gap: 6 }}>
                <div
                  className="segmented"
                  role="group"
                  aria-label="Session grouping mode"
                  data-testid="sidebar-view-toggle"
                  style={{ width: '100%' }}
                >
                  <button
                    type="button"
                    className="segmented-btn"
                    style={{ flex: 1, height: 28 }}
                    aria-pressed={effectiveSessionView === 'all'}
                    onClick={() => handleSetSessionView('all')}
                  >
                    All
                  </button>
                  <button
                    type="button"
                    className="segmented-btn"
                    style={{ flex: 1, height: 28 }}
                    aria-pressed={effectiveSessionView === 'by_project'}
                    onClick={() => handleSetSessionView('by_project')}
                  >
                    By Project
                  </button>
                </div>
              </div>

              <div className="project-chips-strip" role="tablist" aria-label="Filter sessions by project" data-testid="project-filter-chips">
                <button
                  type="button"
                  role="tab"
                  aria-selected={projectFilter === 'all'}
                  className={`project-chip ${projectFilter === 'all' ? 'active' : ''}`}
                  data-testid="project-chip-all"
                  onClick={() => setProjectFilter('all')}
                >
                  All
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={projectFilter === 'general'}
                  className={`project-chip ${projectFilter === 'general' ? 'active' : ''}`}
                  data-testid="project-chip-general"
                  onClick={() => setProjectFilter('general')}
                >
                  General
                </button>
                {activeProjects.map((proj) => (
                  <button
                    key={proj.id}
                    type="button"
                    role="tab"
                    aria-selected={projectFilter === proj.id}
                    className={`project-chip ${projectFilter === proj.id ? 'active' : ''}`}
                    data-testid={`project-chip-${proj.id}`}
                    onClick={() => setProjectFilter(proj.id)}
                  >
                    <ProjectGlyph icon={proj.icon} color={proj.color} size={12} />
                    <span>{proj.name}</span>
                  </button>
                ))}
                <button
                  type="button"
                  className="project-chip"
                  aria-label="Create New Project"
                  data-testid="project-filter-add-chip"
                  onClick={() => openAddProjectModal()}
                >
                  <PlusIcon size={12} />
                </button>
              </div>

              {visibleChatPersonas.length > 1 && (
                <select
                  className="select select-sm"
                  aria-label="Filter by persona"
                  value={effectivePersonaFilter}
                  onChange={(e) => setPersonaFilter(e.target.value)}
                >
                  <option value="">All Personas</option>
                  {visibleChatPersonas.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </select>
              )}
            </div>

            <div className="sessions-list" data-testid="sessions-list">
              {effectiveSessionView === 'by_project' && projectFilter === 'all' ? (
                <>
                  {groupedSessions.projectGroups.map(({ project, sessions: groupSessions }) => {
                    const isCollapsed = Boolean(collapsedGroups[project.id]);
                    const hostBadge = formatProjectHostBadge(project);
                    const avail = getProjectAvailability(project, nodeTargets);
                    return (
                      <div key={project.id} className="project-group" data-testid={`project-group-${project.id}`}>
                        <div className="project-group-header">
                          <button
                            type="button"
                            className="project-group-toggle"
                            aria-expanded={!isCollapsed}
                            onClick={() =>
                              setCollapsedGroups((prev) => ({ ...prev, [project.id]: !prev[project.id] }))
                            }
                          >
                            {isCollapsed ? <ChevronRightIcon size={13} /> : <ChevronDownIcon size={13} />}
                            {project.host_kind === 'node' && (
                              <span
                                className={`status-dot ${
                                  avail.reason === 'ok'
                                    ? 'online'
                                    : avail.reason === 'halted' || avail.reason === 'drift'
                                      ? 'danger'
                                      : ''
                                }`}
                              />
                            )}
                            <ProjectGlyph icon={project.icon} color={project.color} size={14} />
                            <span className="project-group-name">{project.name}</span>
                            {project.pinned && <PinIcon size={11} style={{ color: 'var(--ink-muted)', flexShrink: 0 }} />}
                            <span className="badge mono" style={{ padding: '0 6px', fontSize: 10.5 }}>
                              {groupSessions.length}
                            </span>
                          </button>
                          <button
                            type="button"
                            className="btn btn-ghost btn-icon"
                            style={{ minWidth: 26, minHeight: 26 }}
                            aria-label={`New chat in ${project.name}`}
                            title={`New chat in ${project.name}`}
                            data-testid={`new-chat-in-project-${project.id}`}
                            onClick={() => void handleNewChat(project.id)}
                          >
                            <PlusIcon size={13} />
                          </button>
                        </div>
                        {!isCollapsed && hostBadge && (
                          <div className="field-hint mono" style={{ padding: '0 8px 2px 24px', fontSize: 11 }}>
                            {hostBadge}
                          </div>
                        )}
                        {!isCollapsed &&
                          (groupSessions.length === 0 ? (
                            <div className="field-hint" style={{ padding: '2px 8px 4px 24px', fontSize: 11.5 }}>
                              No chats yet
                            </div>
                          ) : (
                            groupSessions.map((s) => renderSessionRow(s, false))
                          ))}
                      </div>
                    );
                  })}

                  <div className="project-group" data-testid="project-group-general">
                    <div className="project-group-header">
                      <button
                        type="button"
                        className="project-group-toggle"
                        aria-expanded={!collapsedGroups.general}
                        onClick={() =>
                          setCollapsedGroups((prev) => ({ ...prev, general: !prev.general }))
                        }
                      >
                        {collapsedGroups.general ? <ChevronRightIcon size={13} /> : <ChevronDownIcon size={13} />}
                        <MessageSquareIcon size={13} />
                        <span className="project-group-name">General</span>
                        <span className="badge mono" style={{ padding: '0 6px', fontSize: 10.5 }}>
                          {groupedSessions.generalSessions.length}
                        </span>
                      </button>
                      <button
                        type="button"
                        className="btn btn-ghost btn-icon"
                        style={{ minWidth: 26, minHeight: 26 }}
                        aria-label="New General chat"
                        title="New General chat"
                        onClick={() => void handleNewChat(null)}
                      >
                        <PlusIcon size={13} />
                      </button>
                    </div>
                    {!collapsedGroups.general &&
                      groupedSessions.generalSessions.map((s) => renderSessionRow(s, false))}
                  </div>
                </>
              ) : (
                bucketedFlatSessions.map((bucket) => (
                  <div key={bucket.label} data-testid={`session-bucket-${bucket.label.toLowerCase().replace(/\s+/g, '-')}`}>
                    <div className="session-date-bucket">{bucket.label}</div>
                    {bucket.items.map((s) => renderSessionRow(s, true))}
                  </div>
                ))
              )}
            </div>
          </div>
        )}

        <div className="rail-footer">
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
              {me.profile && (
                <span className="mono" style={{ fontSize: 10.5 }}>
                  {me.profile}
                </span>
              )}
            </div>
          )}
          <div className="rail-footer-actions">
            <div className="row-actions" style={{ gap: 2 }}>
              <button
                type="button"
                className="btn btn-ghost btn-icon"
                aria-label={theme === 'light' ? 'Switch to dark theme' : 'Switch to light theme'}
                title={theme === 'light' ? 'Dark mode' : 'Light mode'}
                onClick={handleToggleTheme}
              >
                {theme === 'light' ? <MoonIcon size={15} /> : <SunIcon size={15} />}
              </button>
              {!railCollapsed && (
                <div className="palette-dots" role="group" aria-label="Color palette" data-testid="palette-switcher">
                  {PALETTE_SWATCHES.map((sw) => (
                    <button
                      key={sw.id}
                      type="button"
                      className="palette-dot-btn"
                      aria-label={`${sw.label} palette`}
                      aria-pressed={palette === sw.id}
                      title={`${sw.label} palette`}
                      data-testid={`palette-btn-${sw.id}`}
                      onClick={() => handleSelectPalette(sw.id)}
                    >
                      <span
                        className="palette-dot-swatch"
                        style={{ background: theme === 'dark' ? sw.dark : sw.light }}
                      />
                    </button>
                  ))}
                </div>
              )}
            </div>
            {!railCollapsed && (
              <div className="row-actions" style={{ gap: 2 }}>
                <button
                  type="button"
                  className="btn btn-ghost btn-icon"
                  aria-label="Toggle Talk Mode"
                  title="Talk Mode"
                  onClick={() => {
                    setNav('chat');
                    setTalkOpen((v) => !v);
                  }}
                >
                  <MicIcon size={15} />
                </button>
                {client.bridge.mode === 'tauri' ? (
                  <button
                    type="button"
                    className="btn btn-ghost btn-icon"
                    aria-label="Switch profile or disconnect"
                    title="Switch profile or disconnect"
                    data-testid="desktop-disconnect-btn"
                    onClick={() => {
                      void handleDesktopDisconnect();
                    }}
                  >
                    <ArrowRightLeftIcon size={15} />
                  </button>
                ) : (
                  <button
                    type="button"
                    className="btn btn-ghost btn-icon"
                    aria-label="Sign out"
                    title="Sign out"
                    onClick={() => {
                      void handleExplicitWebSignOut();
                    }}
                  >
                    <LogOutIcon size={15} />
                  </button>
                )}
              </div>
            )}
          </div>
        </div>
      </aside>

      {!railCollapsed && (
        <SplitPaneHandle
          side="left"
          label="Resize navigation sidebar"
          value={renderedRailWidth}
          min={RAIL_WIDTH_MIN}
          max={effectiveRailMax}
          defaultValue={RAIL_WIDTH_DEFAULT}
          testId="left-rail-resizer"
          onChange={setRailWidth}
          onCommit={(w) => {
            try {
              window.localStorage?.setItem('aura.ui.railWidth', String(w));
            } catch {
              /* ignore storage errors */
            }
          }}
        />
      )}

      <div className="center-stage">
        {me.safe_mode && (
          <div className="safety-banner safety-banner-danger" role="alert" data-testid="global-safe-mode-banner">
            <span className="row-actions" style={{ gap: 8 }}>
              <ShieldAlertIcon size={15} />
              <span>
                <strong>Safe Mode Active:</strong> Autonomous tools and elevated capabilities are paused.
              </span>
            </span>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => navigate('/settings/security_reviewer')}
            >
              Review Security
            </button>
          </div>
        )}
        <header className="stage-topbar">
          <div className="topbar-meta">
            {nav === 'chat' ? (
              visibleChatPersonas.length > 1 ? (
                <div className="persona-switcher-wrap" ref={personaSwitcherRef}>
                  <button
                    type="button"
                    className="persona-switcher-trigger"
                    aria-haspopup="menu"
                    aria-expanded={personaSwitcherOpen}
                    data-testid="chat-persona-switcher-btn"
                    onClick={() => setPersonaSwitcherOpen((v) => !v)}
                  >
                    <span className={`status-dot ${wsStatus === 'connected' ? 'online' : ''}`} />
                    <span>{activeSession?.title || activePersona.name}</span>
                    <ChevronDownIcon size={13} />
                  </button>
                  {personaSwitcherOpen && (
                    <div
                      className="persona-switcher-popover"
                      role="menu"
                      aria-label="Switch persona"
                      data-testid="persona-switcher-popover"
                    >
                      <input
                        className="input input-sm"
                        placeholder="Search personas..."
                        aria-label="Search personas"
                        value={personaSearchQuery}
                        onChange={(e) => setPersonaSearchQuery(e.target.value)}
                      />
                      {visibleChatPersonas
                        .filter((p) => {
                          const q = personaSearchQuery.trim().toLowerCase();
                          if (!q) return true;
                          return p.name.toLowerCase().includes(q) || p.id.toLowerCase().includes(q);
                        })
                        .map((p) => (
                          <button
                            key={p.id}
                            type="button"
                            role="menuitemradio"
                            aria-checked={p.id === activePersona.id}
                            className={`persona-option-btn ${p.id === activePersona.id ? 'selected' : ''}`}
                            data-testid={`persona-option-${p.id}`}
                            onClick={() => void handleSwitchPersona(p.id)}
                          >
                            <div style={{ minWidth: 0 }}>
                              <div style={{ fontWeight: 600, fontSize: 13 }}>{p.name}</div>
                              {p.description && (
                                <div className="field-hint" style={{ fontSize: 11.5 }}>
                                  {p.description}
                                </div>
                              )}
                            </div>
                            {p.id === activePersona.id && <span className="badge badge-accent">Active</span>}
                          </button>
                        ))}
                    </div>
                  )}
                </div>
              ) : (
                <span className="topbar-title">{activeSession?.title || activePersona.name}</span>
              )
            ) : (
              <span className="topbar-title">
                {nav === 'team'
                  ? 'Team'
                  : nav === 'canvas'
                    ? 'Canvas'
                    : nav === 'inbox'
                      ? 'Inbox'
                      : nav === 'ops'
                        ? 'Operations'
                        : 'Settings'}
              </span>
            )}
            {nav === 'chat' && (
              <div className="project-pill-wrap">
                <button
                  type="button"
                  className={`active-project-pill ${activeProjectAvailability.blocked ? 'blocked' : ''}`}
                  aria-haspopup="menu"
                  aria-expanded={projectSwitcherOpen}
                  data-testid="active-project-pill"
                  onClick={() => setProjectSwitcherOpen((v) => !v)}
                >
                  {activeProject ? (
                    <>
                      {activeProject.host_kind === 'node' && (
                        <span
                          className={`status-dot ${
                            activeProjectAvailability.reason === 'ok'
                              ? 'online'
                              : activeProjectAvailability.reason === 'halted' ||
                                  activeProjectAvailability.reason === 'drift'
                                ? 'danger'
                                : ''
                          }`}
                        />
                      )}
                      <ProjectGlyph icon={activeProject.icon} color={activeProject.color} size={14} />
                      <span>{activeProject.name}</span>
                      {formatProjectPillSubtitle(activeProject) && (
                        <span className="field-hint mono" style={{ fontSize: 11.5 }}>
                          · {formatProjectPillSubtitle(activeProject)}
                        </span>
                      )}
                      {activeProjectAvailability.blocked && (
                        <span className="badge badge-danger">{activeProjectAvailability.label}</span>
                      )}
                    </>
                  ) : (
                    <>
                      <MessageSquareIcon size={13} />
                      <span>General</span>
                    </>
                  )}
                  <ChevronDownIcon size={13} />
                </button>

                {projectSwitcherOpen && (
                  <div
                    className="project-switcher-popover"
                    role="menu"
                    aria-label="Switch active project"
                    data-testid="project-switcher-popover"
                  >
                    <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                      <span className="field-label">Active Project</span>
                      <button
                        type="button"
                        className="btn btn-ghost btn-icon"
                        style={{ minWidth: 26, minHeight: 26 }}
                        aria-label="Close project switcher"
                        onClick={() => setProjectSwitcherOpen(false)}
                      >
                        <XIcon size={14} />
                      </button>
                    </div>
                    <div className="target-picker-list">
                      <button
                        type="button"
                        role="menuitemradio"
                        aria-checked={activeProject === null}
                        className={`target-picker-item ${activeProject === null ? 'selected' : ''}`}
                        onClick={() => void handleChangeSessionProject(activeSessionId, null)}
                      >
                        <span className="row-actions" style={{ gap: 6 }}>
                          <MessageSquareIcon size={14} />
                          <span>General</span>
                        </span>
                        <span className="badge mono">No Folder</span>
                      </button>
                      {activeProjects.map((proj) => {
                        const subtitle = formatProjectPillSubtitle(proj);
                        const avail = getProjectAvailability(proj, nodeTargets);
                        return (
                          <button
                            key={proj.id}
                            type="button"
                            role="menuitemradio"
                            aria-checked={activeProject?.id === proj.id}
                            className={`target-picker-item ${activeProject?.id === proj.id ? 'selected' : ''}`}
                            onClick={() => void handleChangeSessionProject(activeSessionId, proj.id)}
                          >
                            <span className="row-actions" style={{ gap: 6, minWidth: 0 }}>
                              {proj.host_kind === 'node' && (
                                <span className={`status-dot ${avail.reason === 'ok' ? 'online' : 'danger'}`} />
                              )}
                              <ProjectGlyph icon={proj.icon} color={proj.color} size={14} />
                              <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                                {proj.name}
                              </span>
                            </span>
                            {subtitle && <span className="badge mono">{subtitle}</span>}
                          </button>
                        );
                      })}
                    </div>
                    <div className="row-actions" style={{ justifyContent: 'space-between', paddingTop: 4 }}>
                      <button
                        type="button"
                        className="btn btn-sm"
                        onClick={() => openAddProjectModal()}
                      >
                        <PlusIcon size={13} />
                        <span>New Project</span>
                      </button>
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        onClick={() => {
                          setProjectSwitcherOpen(false);
                          navigate('/settings/projects');
                        }}
                      >
                        Manage Projects
                      </button>
                    </div>
                  </div>
                )}
              </div>
            )}
            {nav === 'chat' &&
              activeSession?.sandbox_mode === 'none' &&
              (!activeSession.sandbox_expires_at ||
                new Date(activeSession.sandbox_expires_at).getTime() > securityNowMs) && (
              <button
                type="button"
                className="badge badge-danger"
                style={{ cursor: 'pointer', border: 'none' }}
                data-testid="header-admin-mode-badge"
                title="Click to lock sandbox back to enforce"
                onClick={() => {
                  if (!activeSessionId) return;
                  if (activeSession.sandbox_source === 'override' || activeSession.sandbox_source === 'config') {
                    void client
                      .executeUnlockedOperation('security.sandbox', { mode: 'enforce' }, { deviceId: meRef.current?.device_id })
                      .then(() => client.listSessions({ limit: 50 }))
                      .then((res) => {
                        if (Array.isArray(res.sessions)) setSessions(res.sessions);
                        setGlobalNotice({ kind: 'success', text: 'Admin Mode locked back to enforce.' });
                      })
                      .catch((err) => {
                        setGlobalNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to lock sandbox' });
                      });
                    return;
                  }
                  void client
                    .updateSessionSecurity(activeSessionId, { sandbox_mode: 'enforce' })
                    .then((updated) => {
                      setSessions((prev) =>
                        prev.map((s) =>
                          s.id === activeSessionId
                            ? {
                                ...s,
                                sandbox_mode: updated.sandbox_mode,
                                sandbox_source: updated.sandbox_source,
                                sandbox_mode_override: updated.sandbox_mode_override,
                                sandbox_expires_at: updated.sandbox_expires_at,
                              }
                            : s,
                        ),
                      );
                      setGlobalNotice({ kind: 'success', text: 'Sandbox locked to enforce for this chat.' });
                    })
                    .catch((err) => {
                      setGlobalNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to lock sandbox' });
                    });
                }}
              >
                Admin ·{' '}
                {activeSession.sandbox_expires_at
                  ? `${Math.max(1, Math.ceil((new Date(activeSession.sandbox_expires_at).getTime() - securityNowMs) / 60000))}m`
                  : activeSession.sandbox_source === 'project'
                    ? 'Project'
                    : activeSession.sandbox_source === 'override' || activeSession.sandbox_source === 'config'
                      ? 'Global'
                      : 'Chat'}{' '}
                · Lock
              </button>
            )}
            {nav === 'chat' && activeSession?.approval_mode === 'bypass' && (
              <button
                type="button"
                className="badge badge-warn"
                style={{ cursor: 'pointer', border: 'none' }}
                data-testid="header-bypass-mode-badge"
                title="Click to restore Auto Safe approval for this chat"
                onClick={() => {
                  if (!activeSessionId) return;
                  void client
                    .updateSessionSecurity(activeSessionId, { approval_mode: 'auto_safe' })
                    .then((updated) => {
                      setSessions((prev) =>
                        prev.map((s) =>
                          s.id === activeSessionId
                            ? {
                                ...s,
                                approval_mode: updated.approval_mode,
                                approval_source: updated.approval_source,
                                approval_mode_override: updated.approval_mode_override,
                              }
                            : s,
                        ),
                      );
                    })
                    .catch((err) => {
                      setGlobalNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to update approval mode' });
                    });
                }}
              >
                Bypass ·{' '}
                {activeSession.approval_source === 'project'
                  ? 'Project'
                  : activeSession.approval_source === 'override' || activeSession.approval_source === 'config'
                    ? 'Global'
                    : 'Chat'}
              </button>
            )}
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

        {me.platform === 'web' &&
          me.passkey_enrolled === false &&
          me.stay === true &&
          isWebAuthnSupported() &&
          (typeof window === 'undefined' || window.isSecureContext !== false) &&
          !passkeyBannerDismissed &&
          !isPasskeyPromptDismissed() && (
            <div style={{ padding: '10px 24px 0' }}>
              <div className="passkey-prompt-banner" role="region" aria-label="Fingerprint sign-in" data-testid="workspace-passkey-prompt-banner">
                <span className="row-actions" style={{ gap: 8 }}>
                  <FingerprintIcon size={16} />
                  <span>
                    <strong>Next time with your fingerprint?</strong> Sign in with one tap on this browser next time.
                  </span>
                </span>
                <div className="row-actions" style={{ gap: 8 }}>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    disabled={enrollingWorkspacePasskey}
                    onClick={() => void handleEnrollWorkspacePasskey()}
                    data-testid="workspace-enable-passkey-btn"
                  >
                    <FingerprintIcon size={14} />
                    <span>{enrollingWorkspacePasskey ? 'Setting up…' : 'Use my fingerprint'}</span>
                  </button>
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    onClick={() => {
                      dismissPasskeyPrompt();
                      setPasskeyBannerDismissed(true);
                    }}
                  >
                    Not now
                  </button>
                </div>
              </div>
            </div>
          )}

        {serverDriftEvent && (
          <div style={{ padding: '10px 24px 0' }}>
            <div
              className="banner banner-warn"
              role="alert"
              data-testid="web-server-version-drift-banner"
            >
              <span>
                {client.bridge.mode === 'web'
                  ? 'Aura Server has been updated. Reload to load the matching Web Workspace.'
                  : serverDriftEvent.message || 'A newer version of Aura Desktop is required for this server.'}
              </span>
              <div className="row-actions" style={{ gap: 8 }}>
                {client.bridge.mode === 'web' ? (
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    onClick={() => window.location.reload()}
                    data-testid="reload-web-workspace-btn"
                  >
                    Reload Web Workspace
                  </button>
                ) : serverDriftEvent.downloadUrl ? (
                  <>
                    <a
                      href={serverDriftEvent.downloadUrl}
                      target="_blank"
                      rel="noreferrer"
                      className="btn btn-primary btn-sm"
                    >
                      Download Update
                    </a>
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      onClick={() => setServerDriftEvent(null)}
                      data-testid="dismiss-desktop-drift-btn"
                    >
                      Dismiss
                    </button>
                  </>
                ) : (
                  <>
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      onClick={() => navigate('/settings/operations_runtime')}
                    >
                      Open Updates
                    </button>
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      onClick={() => setServerDriftEvent(null)}
                      data-testid="dismiss-desktop-drift-btn"
                    >
                      Dismiss
                    </button>
                  </>
                )}
              </div>
            </div>
          </div>
        )}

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
            deliveryModeOverride={activeSession?.delivery_mode_override}
            catalog={catalog}
            availableSkills={availableSkills}
            projects={projects}
            activeProject={activeProject}
            nodeTargets={nodeTargets}
            onChangeProject={(projectId) => handleChangeSessionProject(activeSessionId, projectId)}
            onOpenNewProject={() => openAddProjectModal()}
            onCheckNode={() => navigate('/operations/active_nodes')}
            approvals={approvals}
            clarifications={clarifications}
            talkOpen={talkOpen}
            talkTranscripts={talkTranscripts}
            talkStartedEvent={latestTalkStarted}
            talkSpeakTextEvent={latestTalkSpeakText}
            inboundAudioFrame={inboundAudioFrame}
            wsStatus={wsStatus}
            transport={transportRef.current}
            onChangeDeliveryMode={async (mode: DeliveryMode | 'default') => {
              if (!activeSessionId) return;
              const res = await client.setSessionMode(activeSessionId, mode);
              const nextEffective = res?.effective_mode || (mode === 'default' ? 'queue' : mode);
              const nextOverride = mode === 'default' ? undefined : mode;
              setSessions((prev) =>
                prev.map((s) =>
                  s.id === activeSessionId
                    ? { ...s, delivery_mode: nextEffective, delivery_mode_override: nextOverride }
                    : s,
                ),
              );
            }}
            onRetryLastTurn={handleRetryLastTurn}
            onOpenCapabilitiesSettings={() => navigate('/settings/security_reviewer')}
            onRaiseBudgetLimit={handleRaiseBudgetLimit}
            onOpenBudgetSettings={() => navigate('/settings/models')}
            isCrossChannelReadOnly={Boolean(activeSession?.origin && activeSession.origin !== 'app')}
            onContinueInApp={() => handleForkSession(activeSessionId)}
            isTainted={Boolean(activeSession?.tainted)}
            sessionApprovalMode={activeSession?.approval_mode}
            sessionApprovalSource={activeSession?.approval_source}
            sessionApprovalOverride={activeSession?.approval_mode_override}
            sessionSandboxMode={activeSession?.sandbox_mode}
            sessionSandboxSource={activeSession?.sandbox_source}
            sessionSandboxOverride={activeSession?.sandbox_mode_override}
            sessionSandboxExpiresAt={activeSession?.sandbox_expires_at}
            onChangeSessionSecurity={async (patch) => {
              if (!activeSessionId) return;
              try {
                const updated = await client.updateSessionSecurity(activeSessionId, patch);
                setSessions((prev) =>
                  prev.map((s) =>
                    s.id === activeSessionId
                      ? {
                          ...s,
                          approval_mode: updated.approval_mode,
                          approval_source: updated.approval_source,
                          approval_mode_override: updated.approval_mode_override,
                          sandbox_mode: updated.sandbox_mode,
                          sandbox_source: updated.sandbox_source,
                          sandbox_mode_override: updated.sandbox_mode_override,
                          sandbox_expires_at: updated.sandbox_expires_at,
                        }
                      : s,
                  ),
                );
              } catch (err) {
                setGlobalNotice({
                  kind: 'danger',
                  text: err instanceof Error ? err.message : 'Failed to update chat security settings',
                });
              }
            }}
            onUploadAttachment={(file) => client.uploadAttachment(activeSessionId, file)}
            authMode={client.bridge.mode}
            onFetchAttachmentBytes={handleFetchAttachmentBytes}
            askAbout={pendingAskAbout}
            onClearAskAbout={() => setPendingAskAbout(null)}
            onSubmit={handleSendMessage}
            onCancelTurn={async () => {
              if (!activeSessionId) return;
              await client.cancelSession(activeSessionId);
              setActiveTurnSessionId(null);
            }}
            onResolveApproval={handleResolveApproval}
            onLoadFullArguments={handleLoadFullApproval}
            onAnswerClarification={handleAnswerClarification}
            onOpenRewind={() => {
              setDrawerOpen(true);
              setDrawerTab('workbench');
              setWorkbenchTab('checkpoints');
            }}
            onToggleTalk={() => setTalkOpen((v) => !v)}
            onCloseTalk={() => setTalkOpen(false)}
            client={client}
            deviceId={me?.device_id}
            draftOwnerId={client.bridge.mode === 'web' ? me?.owner_id : undefined}
            draftStay={Boolean(me?.stay)}
            draftKeyReady={draftKeyReady}
            sessionInboxItems={sessionInboxItems}
            onInboxItemResolved={(it) => {
              setSessionInboxItems((prev) =>
                prev.filter((x) => `${x.kind}:${x.id}` !== `${it.kind}:${it.id}`),
              );
              setInboxNeedsCount((prev) => (prev !== null ? Math.max(0, prev - 1) : prev));
            }}
            teamGroups={teamGroups}
            sessions={sessions}
            highlightedTeamGroupId={highlightedTeamGroupId}
            onOpenTeamTask={(gid, pos) => {
              navigate(`/team/${encodeURIComponent(gid)}/${pos}`);
            }}
            onJumpToTeamChat={(sid, gid) => {
              highlightTeamGroup(gid);
              void handleSelectSession(sid, true);
            }}
            onInspectWorktreeDiff={(branch, sid) => {
              if (sid && sid !== activeSessionId) {
                void handleSelectSession(sid);
              }
              setWorkbenchWorktree(branch);
              setWorkbenchTab('diff');
              setDrawerTab('workbench');
              setDrawerOpen(true);
            }}
            onTeamMutated={loadTeamGroups}
          />
        ) : (
          <main className="stage-scroll">
            <div className="content-body">
              <Suspense fallback={<CardSkeleton />}>
                {nav === 'team' && (
                  <TeamScreen
                    client={client}
                    groups={teamGroups}
                    loading={teamGroupsLoading}
                    loadError={teamGroupsError}
                    disconnected={wsStatus !== 'connected' && wsStatus !== 'connecting'}
                    lastUpdatedAt={teamLastUpdatedAt}
                    ownerTimezone={ownerTimezone}
                    recentCapped={teamRecentCapped}
                    deviceId={me.device_id}
                    approvals={approvals}
                    selectedTask={teamTask}
                    onSelectTask={(gid, pos) => {
                      navigate(`/team/${encodeURIComponent(gid)}/${pos}`);
                    }}
                    onClearSelectedTask={() => {
                      navigate('/team');
                    }}
                    onOpenChat={(sessionId) => {
                      void handleSelectSession(sessionId);
                    }}
                    onStartChat={() => navigate('/chat')}
                    onOpenPersonas={() => navigate('/settings/personas')}
                    onInspectWorktreeDiff={(branch, sid) => {
                      setWorkbenchWorktree(branch);
                      setWorkbenchTab('diff');
                      setDrawerTab('workbench');
                      setDrawerOpen(true);
                      if (sid) {
                        void handleSelectSession(sid);
                      } else {
                        navigate('/chat');
                      }
                    }}
                    onResolveApproval={handleResolveApproval}
                    onReload={loadTeamGroups}
                  />
                )}
                {nav === 'plugins' && (
                  <PluginsHubScreen
                    client={client}
                    personas={personas}
                    deviceId={me.device_id}
                    onPersonasChanged={refreshPersonasList}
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
                {nav === 'inbox' && (
                  <InboxScreen
                    client={client}
                    activeTab={inboxTab}
                    onSelectTab={(t) => {
                      setInboxTab(t);
                      setInboxItem(null);
                      navigate(t === 'needs_you' ? '/inbox' : `/inbox/${t}`);
                    }}
                    singleItem={inboxItem}
                    onBackToInbox={() => {
                      setInboxItem(null);
                      navigate('/inbox');
                    }}
                    deviceId={me?.device_id}
                    disconnected={wsStatus !== 'connected'}
                    liveNeedsCount={inboxNeedsCount ?? undefined}
                    liveUpdatesUnseen={inboxUpdatesUnseen}
                    changeSeq={inboxChangeSeq}
                    externalDecidedElsewhere={decidedElsewhereMap}
                    fallbackItems={fallbackInboxItems}
                    onCountsChanged={(needs, unseen) => {
                      setInboxNeedsCount(needs);
                      if (typeof unseen === 'number') setInboxUpdatesUnseen(unseen);
                    }}
                    onStartChat={() => navigate('/chat')}
                    onOpenSession={(sid) => {
                      void handleSelectSession(sid);
                      navigate('/chat');
                    }}
                    onOpenAutomation={() => navigate('/operations')}
                    onAskAbout={(ctx) => {
                      setInboxItem(null);
                      void handleNewChat(undefined, ctx);
                    }}
                  />
                )}
                {nav === 'ops' && (
                  <OperationsHubScreen
                    client={client}
                    me={me}
                    initialTab={opsTab}
                    nodeTargets={nodeTargets}
                    sessions={sessions}
                    activeSessionId={activeSessionId}
                    latestDiagnosticsFrame={latestDiagnosticsFrame}
                    onDesktopPanic={handleDesktopPanic}
                    onChatOnNode={handleChatOnNode}
                    onContinueInChat={(prompt) => {
                      navigate('/chat');
                      void handleSendMessage({
                        text: prompt,
                        tierHint: '',
                        effortHint: '',
                        skill: '',
                        attachmentIds: [],
                        projectId: activeProject?.id || null,
                      });
                    }}
                    onTargetsUpdated={setNodeTargets}
                    onOpenNodesSettings={() => navigate('/settings/nodes')}
                  />
                )}
                {nav === 'settings' && (
                  <SettingsHub
                    client={client}
                    initialSection={settingsSection}
                    deviceId={me.device_id}
                    canLetBrowserIn={Boolean(
                      client.bridge.mode === 'web' &&
                        Array.isArray(me.capabilities) &&
                        me.capabilities.includes('config_admin'),
                    )}
                    browserLoginPendingActive={pendingBrowserLogin !== null}
                    meshStatus={me.mesh_status}
                    personas={personas}
                    nodeTargets={nodeTargets}
                    projects={projects}
                    approvals={approvals}
                    onResolveApproval={handleResolveApproval}
                    latestConfigFrame={latestConfigFrame}
                    latestSecurityFrame={latestSecurityFrame}
                    latestSystemUpdateFrame={latestSystemUpdateFrame}
                    latestPushFrame={latestPushFrame}
                    themeMode={themeMode}
                    palette={palette}
                    onChangeThemeMode={handleChangeThemeMode}
                    onChangePalette={handleSelectPalette}
                    onPersonasChanged={refreshPersonasList}
                    onProjectsChanged={refreshProjectsList}
                    onOpenNewProject={() => openAddProjectModal()}
                    onTargetsUpdated={setNodeTargets}
                    onSectionChange={(sec) => {
                      setSettingsSection(sec);
                      if (typeof window !== 'undefined') {
                        window.history.replaceState({}, '', `/settings/${sec}`);
                      }
                    }}
                    onBeforeSignOutCurrent={() => {
                      if (client.bridge.mode !== 'tauri') {
                        prepareExplicitWebSignOut();
                      }
                    }}
                    onSignedOutCurrent={() => {
                      if (client.bridge.mode === 'tauri') {
                        void handleDesktopDisconnect();
                        return;
                      }
                      prepareExplicitWebSignOut();
                      setMe(null);
                      navigate('/login');
                    }}
                  />
                )}
              </Suspense>
            </div>
          </main>
        )}
      </div>

      {drawerOpen && nav === 'chat' && (
        <>
          <SplitPaneHandle
            side="right"
            label="Resize workbench panel"
            value={renderedWorkbenchWidth}
            min={WORKBENCH_WIDTH_MIN}
            max={effectiveWorkbenchMax}
            defaultValue={WORKBENCH_WIDTH_DEFAULT}
            testId="right-workbench-resizer"
            onChange={setWorkbenchWidth}
            onCommit={(w) => {
              try {
                window.localStorage?.setItem('aura.ui.workbenchWidth', String(w));
              } catch {
                /* ignore storage errors */
              }
            }}
          />
          <aside className="workbench-drawer" aria-label="Right Workbench Drawer" data-testid="right-workbench-drawer">
          <div className="workbench-tabs" role="tablist">
            {(
              [
                { id: 'workbench', label: 'Coding Workbench' },
                { id: 'canvas', label: `Canvas (${canvasPanels.length})` },
                { id: 'trace', label: 'Team' },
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
                  activeProject={activeProject}
                  initialTab={workbenchTab}
                  initialWorktreeBranch={workbenchWorktree}
                  toolLogs={toolLogs}
                  onConfirmRewind={handleConfirmRewind}
                  onAttachFolder={() => navigate('/settings/projects')}
                  onCreateProject={() => openAddProjectModal()}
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
                <TeamScreen
                  client={client}
                  groups={teamGroups}
                  loading={teamGroupsLoading}
                  loadError={teamGroupsError}
                  disconnected={wsStatus !== 'connected' && wsStatus !== 'connecting'}
                  lastUpdatedAt={teamLastUpdatedAt}
                  ownerTimezone={ownerTimezone}
                  recentCapped={teamRecentCapped}
                  deviceId={me.device_id}
                  approvals={approvals}
                  sessionFilterId={activeSessionId}
                  onSelectTask={(gid, pos) => {
                    navigate(`/team/${encodeURIComponent(gid)}/${pos}`);
                  }}
                  onClearSelectedTask={() => {
                    navigate('/team');
                  }}
                  onOpenChat={(sessionId) => {
                    void handleSelectSession(sessionId);
                  }}
                  onStartChat={() => setDrawerOpen(false)}
                  onOpenPersonas={() => navigate('/settings/personas')}
                  onInspectWorktreeDiff={(branch, sid) => {
                    if (sid && sid !== activeSessionId) {
                      void handleSelectSession(sid);
                    }
                    setWorkbenchWorktree(branch);
                    setWorkbenchTab('diff');
                    setDrawerTab('workbench');
                  }}
                  onResolveApproval={handleResolveApproval}
                  onReload={loadTeamGroups}
                />
              )}
            </Suspense>
          </div>
        </aside>
        </>
      )}

      <AddProjectModal
        open={addProjectOpen}
        client={client}
        deviceId={me.device_id}
        personas={enabledPersonas}
        nodeTargets={nodeTargets}
        initialNodeDeviceId={addProjectInitialNodeId}
        onCreated={(created) => {
          setProjects((prev) => [created, ...prev.filter((p) => p.id !== created.id)]);
          setGlobalNotice({ kind: 'success', text: `Created project "${created.name}".` });
        }}
        onOpenPairNode={() => {
          setAddProjectOpen(false);
          navigate('/settings/nodes');
        }}
        onClose={() => {
          setAddProjectOpen(false);
          setAddProjectInitialNodeId(undefined);
        }}
      />

      {movingSession && (
        <div
          className="modal-backdrop"
          role="dialog"
          aria-modal="true"
          aria-labelledby="move-session-modal-title"
          data-testid="move-session-modal"
        >
          <div className="modal-panel" style={{ maxWidth: 420 }}>
            <div className="card-header">
              <div>
                <h2 id="move-session-modal-title" className="card-title">
                  Move to Project
                </h2>
                <p className="card-subtitle">
                  Reassign <strong>{movingSession.title || movingSession.id}</strong> to another project or General.
                </p>
              </div>
              <button
                type="button"
                className="btn btn-ghost btn-icon"
                aria-label="Close move modal"
                onClick={() => setMovingSessionId(null)}
              >
                <XIcon size={16} />
              </button>
            </div>
            <div className="target-picker-list">
              <button
                type="button"
                className={`target-picker-item ${!movingSession.project_id ? 'selected' : ''}`}
                data-testid="move-target-general"
                onClick={() => void handleChangeSessionProject(movingSession.id, null)}
              >
                <span className="row-actions" style={{ gap: 6 }}>
                  <MessageSquareIcon size={14} />
                  <span>General (No Project)</span>
                </span>
              </button>
              {activeProjects.map((proj) => (
                <button
                  key={proj.id}
                  type="button"
                  className={`target-picker-item ${movingSession.project_id === proj.id ? 'selected' : ''}`}
                  data-testid={`move-target-${proj.id}`}
                  onClick={() => void handleChangeSessionProject(movingSession.id, proj.id)}
                >
                  <span className="row-actions" style={{ gap: 6 }}>
                    <ProjectGlyph icon={proj.icon} color={proj.color} size={14} />
                    <span>{proj.name}</span>
                  </span>
                  {formatProjectHostBadge(proj) && (
                    <span className="badge mono">{formatProjectHostBadge(proj)}</span>
                  )}
                </button>
              ))}
            </div>
          </div>
        </div>
      )}

      {pendingDelete && (
        <ConfirmDialog
          key={pendingDelete.cascade ? 'forks' : 'single'}
          title={pendingDelete.cascade ? 'Session has forked chats' : 'Delete session?'}
          body={
            pendingDelete.cascade
              ? `Other sessions were forked from "${pendingDelete.title}". Delete this session and all of its forked chats?`
              : `This permanently removes "${pendingDelete.title}" and its messages across your devices.`
          }
          confirmLabel={pendingDelete.cascade ? 'Delete session and forked chats' : 'Delete'}
          busy={deleteBusy}
          error={deleteError}
          onConfirm={() => void handleConfirmDelete()}
          onCancel={closeDeletePrompt}
          fallbackFocus={() => newChatButtonRef.current}
        />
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
      {pendingBrowserLogin && (
        <BrowserLoginApprovalModal
          key={pendingBrowserLogin.login_id}
          client={client}
          pending={pendingBrowserLogin}
          onClose={() => setPendingBrowserLogin(null)}
        />
      )}
    </div>
  );
}
