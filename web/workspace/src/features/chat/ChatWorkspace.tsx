import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  ApprovalCard,
  ApprovalResolveAction,
  AskAboutContext,
  AttachmentUploadResponse,
  ClarificationItem,
  CommandCatalogResponse,
  DeliveryMode,
  InboxItem,
  NodeTarget,
  ProjectView,
  SessionListItem,
  TeamGroup,
} from '../../api/types';
import {
  AlertTriangleIcon,
  AuraBrandMark,
  ChevronDownIcon,
  ChevronRightIcon,
  CopyIcon,
  PaperclipIcon,
  RefreshIcon,
  SlidersIcon,
  TerminalIcon,
} from '../../components/Icons';
import { MarkdownRenderer } from '../../components/MarkdownRenderer';
import { PhaseProgress } from '../../components/PhaseProgress';
import {
  TalkDrawer,
  type TalkSpeakTextEvent,
  type TalkStartedEvent,
  type TalkTranscriptEntry,
} from '../../components/TalkDrawer';
import { TrustedApprovalOverlay } from '../../components/TrustedApprovalOverlay';
import { InboxItemCard } from '../inbox/InboxItemCard';
import { bytesToBase64 } from '../../platform/crypto';
import type { BinaryAudioFrame, RealtimeStatus, RealtimeTransport } from '../../platform/ws';
import { BudgetLimitCard, type BudgetFailureInfo } from './BudgetLimitCard';
import { Composer, type ComposerSkillOption, type ComposerSubmitPayload } from './Composer';
import { OtherChatNotice } from '../team/OtherChatNotice';
import { WorkCard } from '../team/WorkCard';
import { TEAM_FOCUS_TOOL_LABELS } from '../team/teamUtils';

const SAFE_RASTER_IMAGE_MIMES = new Set([
  'image/png',
  'image/jpeg',
  'image/webp',
  'image/gif',
  'image/avif',
]);

const SAFE_INLINE_DATA_URL_RE = /^data:image\/(?:png|jpeg|webp|gif|avif);base64,/i;

const TOOL_PREVIEW_MAX_LINES = 16;
const TOOL_PREVIEW_MAX_CHARS = 1200;

const HUMAN_TOOL_NAMES: Record<string, string> = {
  ...TEAM_FOCUS_TOOL_LABELS,
  spawn_child: 'Start team work',
  aura_staff_delegate: 'Start team work',
  aura_staff_message: 'Message worker',
};

export function formatHumanToolName(rawName?: string): string {
  const cleaned = (rawName || '').trim();
  if (!cleaned) return 'Tool activity';
  if (HUMAN_TOOL_NAMES[cleaned]) return HUMAN_TOOL_NAMES[cleaned];
  const stripped = cleaned.replace(/^(?:mcp|plugin)_[a-z0-9]+_/i, '');
  const words = stripped.split(/[_\-./]+/).filter(Boolean);
  if (words.length === 0) return 'Tool activity';
  return words
    .map((w, idx) => (idx === 0 ? w.charAt(0).toUpperCase() + w.slice(1) : w))
    .join(' ');
}

export function normalizeMimeType(mime?: string): string {
  if (!mime || typeof mime !== 'string') return '';
  return mime.split(';')[0].trim().toLowerCase();
}

export function isSafeRasterImageMime(mime?: string): boolean {
  return SAFE_RASTER_IMAGE_MIMES.has(normalizeMimeType(mime));
}

export interface ChatAttachmentItem {
  id: string;
  artifactId?: string;
  filename: string;
  mediaType: string;
  sizeBytes?: number;
  isImage: boolean;
  inlineDataUrl?: string;
  width?: number;
  height?: number;
  operation?: string;
}

export interface ChatTimelineItem {
  id: string;
  role: 'user' | 'assistant' | 'tool' | 'system' | 'team_work';
  metaLabel?: string;
  content: string;
  attachments?: ChatAttachmentItem[];
  turnId?: string;
  sequence?: number;
  toolName?: string;
  toolCallId?: string;
  toolKind?: 'call' | 'response';
  teamGroupId?: string;
  isError?: boolean;
  budgetFailure?: BudgetFailureInfo;
  streaming?: boolean;
  createdAt?: string;
}

interface PairedToolStep {
  id: string;
  toolName: string;
  toolCallId?: string;
  humanName: string;
  argsContent?: string;
  outputContent?: string;
  isError: boolean;
}

type TimelineRenderEntry =
  | { kind: 'message'; item: ChatTimelineItem }
  | { kind: 'tool_group'; id: string; turnId?: string; steps: PairedToolStep[] }
  | { kind: 'team_work'; id: string; groupId: string };

function pairToolItems(toolItems: ChatTimelineItem[]): PairedToolStep[] {
  const steps: PairedToolStep[] = [];
  for (const item of toolItems) {
    const rawName = item.toolName || 'tool';
    const humanName = formatHumanToolName(rawName);
    const isResponse = item.toolKind === 'response';
    if (isResponse) {
      let target: PairedToolStep | undefined;
      if (item.toolCallId) {
        target = steps.find((s) => s.toolCallId === item.toolCallId && s.outputContent === undefined);
      }
      if (!target) {
        target = steps.find((s) => s.toolName === rawName && s.outputContent === undefined);
      }
      if (target) {
        target.outputContent = item.content;
        target.isError = target.isError || Boolean(item.isError);
        continue;
      }
      steps.push({
        id: item.id,
        toolName: rawName,
        toolCallId: item.toolCallId,
        humanName,
        outputContent: item.content,
        isError: Boolean(item.isError),
      });
    } else {
      steps.push({
        id: item.id,
        toolName: rawName,
        toolCallId: item.toolCallId,
        humanName,
        argsContent: item.content,
        isError: Boolean(item.isError),
      });
    }
  }
  return steps;
}

function groupTimelineEntries(items: ChatTimelineItem[]): TimelineRenderEntry[] {
  const entries: TimelineRenderEntry[] = [];
  let toolBuffer: ChatTimelineItem[] = [];
  let bufferTurnId: string | undefined;
  const seenTeamGroups = new Set<string>();

  const flushTools = () => {
    if (toolBuffer.length === 0) return;
    const steps = pairToolItems(toolBuffer);
    entries.push({
      kind: 'tool_group',
      id: `tools-${toolBuffer[0].id}`,
      turnId: bufferTurnId,
      steps,
    });
    toolBuffer = [];
    bufferTurnId = undefined;
  };

  for (const item of items) {
    if (item.role === 'tool') {
      if (toolBuffer.length > 0 && item.turnId && bufferTurnId && item.turnId !== bufferTurnId) {
        flushTools();
      }
      if (toolBuffer.length === 0) {
        bufferTurnId = item.turnId;
      }
      toolBuffer.push(item);
    } else if (item.role === 'team_work' && item.teamGroupId) {
      if (toolBuffer.length > 0) {
        const matchIdx = item.toolCallId
          ? toolBuffer.findIndex(
              (t) =>
                t.toolKind === 'call' &&
                t.toolName === 'aura_staff_delegate' &&
                t.toolCallId === item.toolCallId,
            )
          : (() => {
              for (let i = toolBuffer.length - 1; i >= 0; i -= 1) {
                if (toolBuffer[i].toolKind === 'call' && toolBuffer[i].toolName === 'aura_staff_delegate') {
                  return i;
                }
              }
              return -1;
            })();
        if (matchIdx >= 0) {
          toolBuffer.splice(matchIdx, 1);
        }
      }
      flushTools();
      if (!seenTeamGroups.has(item.teamGroupId)) {
        seenTeamGroups.add(item.teamGroupId);
        entries.push({ kind: 'team_work', id: item.id, groupId: item.teamGroupId });
      }
    } else {
      flushTools();
      entries.push({ kind: 'message', item });
    }
  }
  flushTools();
  return entries;
}

async function copyTextToClipboard(text: string): Promise<boolean> {
  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
  }
  try {
    if (typeof document !== 'undefined' && typeof document.execCommand === 'function') {
      const textarea = document.createElement('textarea');
      textarea.value = text;
      textarea.setAttribute('readonly', '');
      textarea.style.position = 'fixed';
      textarea.style.opacity = '0';
      document.body.appendChild(textarea);
      textarea.select();
      const ok = document.execCommand('copy');
      document.body.removeChild(textarea);
      return ok;
    }
  } catch {
  }
  return false;
}

function truncateToolPayload(raw: string): { text: string; truncated: boolean; totalLines: number } {
  const lines = raw.split('\n');
  if (lines.length <= TOOL_PREVIEW_MAX_LINES && raw.length <= TOOL_PREVIEW_MAX_CHARS) {
    return { text: raw, truncated: false, totalLines: lines.length };
  }
  let sliced = lines.slice(0, TOOL_PREVIEW_MAX_LINES).join('\n');
  if (sliced.length > TOOL_PREVIEW_MAX_CHARS) {
    sliced = sliced.slice(0, TOOL_PREVIEW_MAX_CHARS);
  }
  return { text: sliced, truncated: true, totalLines: lines.length };
}

function formatAttachmentBytes(sizeBytes?: number): string {
  if (!sizeBytes || sizeBytes <= 0) return '';
  if (sizeBytes < 1024) return `${sizeBytes} B`;
  if (sizeBytes < 1024 * 1024) return `${(sizeBytes / 1024).toFixed(1)} KB`;
  return `${(sizeBytes / (1024 * 1024)).toFixed(1)} MB`;
}

function ChatAttachmentPreview({
  attachment,
  authMode,
  onFetchAttachmentBytes,
}: {
  attachment: ChatAttachmentItem;
  authMode: 'web' | 'tauri';
  onFetchAttachmentBytes?: (artifactId: string) => Promise<{ bytes: Uint8Array; mediaType: string }>;
}) {
  const safeInlineUrl =
    attachment.inlineDataUrl && SAFE_INLINE_DATA_URL_RE.test(attachment.inlineDataUrl)
      ? attachment.inlineDataUrl
      : null;
  const canPreviewImage =
    attachment.isImage && (safeInlineUrl !== null || isSafeRasterImageMime(attachment.mediaType));

  const [resolvedUrl, setResolvedUrl] = useState<string | null>(() => {
    if (!canPreviewImage) return null;
    if (safeInlineUrl) return safeInlineUrl;
    if (attachment.artifactId && authMode === 'web') {
      return `/v1/app/attachments/${encodeURIComponent(attachment.artifactId)}`;
    }
    return null;
  });
  const [loadingImage, setLoadingImage] = useState(
    () => Boolean(canPreviewImage && !safeInlineUrl && attachment.artifactId && authMode === 'tauri'),
  );
  const [imgFailed, setImgFailed] = useState(false);
  const fetchBytesRef = useRef(onFetchAttachmentBytes);
  fetchBytesRef.current = onFetchAttachmentBytes;
  const hasFetcher = Boolean(onFetchAttachmentBytes);

  useEffect(() => {
    setImgFailed(false);
    if (!canPreviewImage) {
      setResolvedUrl(null);
      setLoadingImage(false);
      return;
    }
    if (safeInlineUrl) {
      setResolvedUrl(safeInlineUrl);
      setLoadingImage(false);
      return;
    }
    if (!attachment.artifactId) {
      setResolvedUrl(null);
      setLoadingImage(false);
      return;
    }
    if (authMode !== 'tauri' || !hasFetcher || !fetchBytesRef.current) {
      setResolvedUrl(`/v1/app/attachments/${encodeURIComponent(attachment.artifactId)}`);
      setLoadingImage(false);
      return;
    }

    let cancelled = false;
    let objectUrl: string | null = null;
    setLoadingImage(true);
    void fetchBytesRef.current(attachment.artifactId)
      .then(({ bytes, mediaType }) => {
        if (cancelled) return;
        const normalizedServer = normalizeMimeType(mediaType);
        if (normalizedServer && normalizedServer !== 'application/octet-stream' && !isSafeRasterImageMime(normalizedServer)) {
          setImgFailed(true);
          setLoadingImage(false);
          return;
        }
        const previewMime = isSafeRasterImageMime(normalizedServer)
          ? normalizedServer
          : normalizeMimeType(attachment.mediaType);
        if (!isSafeRasterImageMime(previewMime)) {
          setImgFailed(true);
          setLoadingImage(false);
          return;
        }
        if (typeof URL !== 'undefined' && typeof URL.createObjectURL === 'function') {
          objectUrl = URL.createObjectURL(new Blob([new Uint8Array(bytes)], { type: previewMime }));
          setResolvedUrl(objectUrl);
        } else {
          setResolvedUrl(`data:${previewMime};base64,${bytesToBase64(bytes)}`);
        }
        setLoadingImage(false);
      })
      .catch(() => {
        if (cancelled) return;
        setImgFailed(true);
        setLoadingImage(false);
      });

    return () => {
      cancelled = true;
      if (objectUrl && typeof URL !== 'undefined' && typeof URL.revokeObjectURL === 'function') {
        URL.revokeObjectURL(objectUrl);
      }
    };
  }, [attachment.artifactId, attachment.mediaType, authMode, canPreviewImage, hasFetcher, safeInlineUrl]);

  const handleAuthenticatedDownload = async () => {
    if (!attachment.artifactId || !onFetchAttachmentBytes) return;
    try {
      const { bytes } = await onFetchAttachmentBytes(attachment.artifactId);
      if (typeof URL !== 'undefined' && typeof URL.createObjectURL === 'function') {
        const url = URL.createObjectURL(new Blob([new Uint8Array(bytes)], { type: 'application/octet-stream' }));
        const a = document.createElement('a');
        a.href = url;
        a.download = attachment.filename || attachment.artifactId;
        a.click();
        setTimeout(() => {
          URL.revokeObjectURL(url);
        }, 1000);
      }
    } catch {
      return;
    }
  };

  const sizeLabel = formatAttachmentBytes(attachment.sizeBytes);
  const testKey = attachment.artifactId || attachment.id;

  if (canPreviewImage && !imgFailed) {
    if (loadingImage) {
      return (
        <div className="chat-attachment-chip" data-testid={`chat-attachment-loading-${testKey}`}>
          <PaperclipIcon size={13} />
          <span>Loading {attachment.filename}...</span>
        </div>
      );
    }
    if (resolvedUrl) {
      const dimLabel =
        attachment.width && attachment.height ? `${attachment.width}×${attachment.height}` : '';
      return (
        <figure className="chat-attachment-figure" data-testid={`chat-attachment-image-${testKey}`}>
          <img
            src={resolvedUrl}
            alt={attachment.filename}
            loading="lazy"
            className="chat-attachment-img"
            onError={() => setImgFailed(true)}
          />
          <figcaption className="chat-attachment-caption">
            <span className="mono">{attachment.filename}</span>
            {dimLabel && <span className="badge mono">{dimLabel}</span>}
            {attachment.operation && <span className="badge">{attachment.operation}</span>}
          </figcaption>
        </figure>
      );
    }
  }

  if (attachment.artifactId && authMode === 'tauri' && onFetchAttachmentBytes) {
    return (
      <button
        type="button"
        className="chat-attachment-chip"
        data-testid={`chat-attachment-chip-${testKey}`}
        onClick={() => void handleAuthenticatedDownload()}
      >
        <PaperclipIcon size={13} />
        <span className="mono">{attachment.filename}</span>
        {sizeLabel && <span className="field-hint mono">{sizeLabel}</span>}
      </button>
    );
  }

  if (attachment.artifactId) {
    return (
      <a
        href={`/v1/app/attachments/${encodeURIComponent(attachment.artifactId)}`}
        download={attachment.filename}
        className="chat-attachment-chip"
        data-testid={`chat-attachment-chip-${testKey}`}
      >
        <PaperclipIcon size={13} />
        <span className="mono">{attachment.filename}</span>
        {sizeLabel && <span className="field-hint mono">{sizeLabel}</span>}
      </a>
    );
  }

  return (
    <span className="chat-attachment-chip" data-testid={`chat-attachment-chip-${testKey}`}>
      <PaperclipIcon size={13} />
      <span className="mono">{attachment.filename}</span>
      {sizeLabel && <span className="field-hint mono">{sizeLabel}</span>}
    </span>
  );
}

function ToolPayloadSection({ label, content }: { label: string; content: string }) {
  const [showFull, setShowFull] = useState(false);
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'failed'>('idle');
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  const preview = useMemo(() => truncateToolPayload(content), [content]);
  const displayed = showFull ? content : preview.text;

  const handleCopy = () => {
    void copyTextToClipboard(content).then((ok) => {
      setCopyState(ok ? 'copied' : 'failed');
      if (timerRef.current) clearTimeout(timerRef.current);
      timerRef.current = setTimeout(() => setCopyState('idle'), 1500);
    });
  };

  return (
    <div className="tool-payload-section">
      <div className="tool-payload-bar">
        <span className="tool-payload-label">{label}</span>
        <div className="tool-payload-actions">
          {preview.truncated && (
            <button
              type="button"
              className="btn btn-ghost btn-sm tool-inline-btn"
              onClick={() => setShowFull((v) => !v)}
            >
              {showFull ? 'Show less' : `Show full (${preview.totalLines} lines)`}
            </button>
          )}
          <button
            type="button"
            className="btn btn-ghost btn-sm tool-inline-btn"
            onClick={handleCopy}
          >
            <CopyIcon size={12} />
            <span>{copyState === 'copied' ? 'Copied' : copyState === 'failed' ? 'Copy failed' : 'Copy'}</span>
          </button>
        </div>
      </div>
      <pre className="mono tool-payload-pre">{displayed}</pre>
    </div>
  );
}

const ToolActivityGroup = memo(function ToolActivityGroup({
  groupId,
  steps,
}: {
  groupId: string;
  steps: PairedToolStep[];
}) {
  const [expanded, setExpanded] = useState(false);
  const [openStepIds, setOpenStepIds] = useState<Record<string, boolean>>({});

  const hasError = steps.some((s) => s.isError);
  const summaryNames = useMemo(() => {
    const unique: string[] = [];
    for (const step of steps) {
      if (!unique.includes(step.humanName)) unique.push(step.humanName);
    }
    if (unique.length <= 3) return unique.join(', ');
    return `${unique.slice(0, 3).join(', ')} +${unique.length - 3}`;
  }, [steps]);

  const toggleStep = (stepId: string) => {
    setOpenStepIds((prev) => ({ ...prev, [stepId]: !prev[stepId] }));
  };

  const countLabel = steps.length === 1 ? 'Used 1 tool' : `Used ${steps.length} tools`;

  return (
    <div className="tool-activity-group" data-testid="tool-activity-group">
      <button
        type="button"
        className="tool-activity-pill"
        aria-expanded={expanded}
        aria-controls={`${groupId}-panel`}
        data-testid="tool-activity-toggle"
        onClick={() => setExpanded((v) => !v)}
      >
        <TerminalIcon size={13} />
        <span className="tool-activity-summary">
          <strong>{countLabel}</strong>
          <span className="tool-activity-names"> · {summaryNames}</span>
        </span>
        {hasError && <span className="badge badge-danger">Error</span>}
        <span className="tool-activity-chevron" aria-hidden="true">
          {expanded ? <ChevronDownIcon size={13} /> : <ChevronRightIcon size={13} />}
        </span>
      </button>

      {expanded && (
        <div className="tool-step-list" id={`${groupId}-panel`} data-testid="tool-activity-panel">
          {steps.map((step) => {
            const stepOpen = Boolean(openStepIds[step.id]);
            const hasPayload = Boolean(step.argsContent || step.outputContent);
            return (
              <div key={step.id} className="tool-step-item" data-testid={`tool-step-${step.toolName}`}>
                <button
                  type="button"
                  className="tool-step-head"
                  aria-expanded={stepOpen}
                  disabled={!hasPayload}
                  onClick={() => toggleStep(step.id)}
                >
                  <span className="tool-step-title">
                    <span>{step.humanName}</span>
                    <span className="mono tool-step-raw">{step.toolName}</span>
                    {step.isError && <span className="badge badge-danger">Error</span>}
                  </span>
                  {hasPayload && (
                    <span className="tool-step-inspect">
                      <span>{stepOpen ? 'Hide details' : 'Details'}</span>
                      {stepOpen ? <ChevronDownIcon size={12} /> : <ChevronRightIcon size={12} />}
                    </span>
                  )}
                </button>

                {stepOpen && hasPayload && (
                  <div className="tool-step-body">
                    {step.argsContent && <ToolPayloadSection label="Input" content={step.argsContent} />}
                    {step.outputContent && (
                      <ToolPayloadSection label={step.isError ? 'Error Output' : 'Output'} content={step.outputContent} />
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
});

const CAPABILITY_BLOCK_RE =
  /\b(?:capability_denied|unavailable_tools|requires\s+(?:provider-search|public-web|workspace-read|workspace-write|exec-linux|code-interpreter|browser-headless|matrix-native|voice-native|desktop-gui|mcp-outbound)|host capability.*not enabled)\b/i;

const CAPABILITY_PLAIN_LABELS: Record<string, string> = {
  'provider-search': 'Web Search',
  'public-web': 'Public Web Access',
  'workspace-read': 'Project File Reading',
  'workspace-write': 'Project File Editing',
  'exec-linux': 'Terminal & Command Execution',
  'code-interpreter': 'Code Execution',
  'browser-headless': 'Browser Automation',
  'matrix-native': 'Matrix Messaging',
  'voice-native': 'Discord Voice Channel',
  'desktop-gui': 'Desktop Control',
  'mcp-outbound': 'External Integrations',
};

function detectMissingCapabilityLabel(content: string, isError?: boolean): string | null {
  if (!isError && !CAPABILITY_BLOCK_RE.test(content)) {
    return null;
  }
  const match = content.match(
    /\b(provider-search|public-web|workspace-read|workspace-write|exec-linux|code-interpreter|browser-headless|matrix-native|voice-native|desktop-gui|mcp-outbound)\b/i,
  );
  if (match) {
    const id = match[1].toLowerCase();
    return CAPABILITY_PLAIN_LABELS[id] || 'this capability';
  }
  if (CAPABILITY_BLOCK_RE.test(content)) {
    return 'this capability';
  }
  return null;
}

const ChatMessageRow = memo(function ChatMessageRow({
  item,
  personaName,
  authMode,
  isLatestAssistant,
  onRetry,
  onOpenCapabilitiesSettings,
  onRaiseBudgetLimit,
  onOpenBudgetSettings,
  onFetchAttachmentBytes,
}: {
  item: ChatTimelineItem;
  personaName: string;
  authMode: 'web' | 'tauri';
  isLatestAssistant?: boolean;
  onRetry?: () => void;
  onOpenCapabilitiesSettings?: () => void;
  onRaiseBudgetLimit?: (params: {
    period: 'daily' | 'monthly';
    nextLimitMicros: number;
    keptMessageText?: string;
  }) => Promise<void>;
  onOpenBudgetSettings?: () => void;
  onFetchAttachmentBytes?: (artifactId: string) => Promise<{ bytes: Uint8Array; mediaType: string }>;
}) {
  const [copyState, setCopyState] = useState<'idle' | 'copied' | 'failed'>('idle');
  const [budgetDismissed, setBudgetDismissed] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  const canCopy = !item.streaming && item.content.trim().length > 0 && (item.role === 'assistant' || item.role === 'user');
  const canRetry = Boolean(
    !item.streaming && onRetry && ((item.role === 'assistant' && isLatestAssistant) || item.isError),
  );
  const missingCapHint =
    !item.streaming && (item.role === 'assistant' || item.role === 'system' || item.isError)
      ? detectMissingCapabilityLabel(item.content, item.isError)
      : null;

  const handleCopy = () => {
    if (!item.content.trim()) return;
    void copyTextToClipboard(item.content).then((ok) => {
      setCopyState(ok ? 'copied' : 'failed');
      if (timerRef.current) clearTimeout(timerRef.current);
      timerRef.current = setTimeout(() => setCopyState('idle'), 1500);
    });
  };

  if (item.budgetFailure) {
    if (budgetDismissed) return null;
    return (
      <div className="msg-row system">
        <BudgetLimitCard
          failure={item.budgetFailure}
          onRaiseLimit={onRaiseBudgetLimit}
          onOpenBudgetSettings={onOpenBudgetSettings}
          onDismiss={() => setBudgetDismissed(true)}
        />
      </div>
    );
  }

  return (
    <div className={`msg-row ${item.role}`}>
      <div className="msg-meta">
        <span>
          {item.role === 'user'
            ? 'You'
            : item.role === 'system'
              ? (item.metaLabel || 'Command')
              : personaName}
        </span>
        {item.streaming && <span className="badge badge-accent">Streaming</span>}
        {item.isError && <span className="badge badge-danger">Error</span>}
      </div>

      <div className="msg-bubble">
        {item.attachments && item.attachments.length > 0 && (
          <div className="chat-attachments" data-testid={`msg-attachments-${item.id}`}>
            {item.attachments.map((att) => (
              <ChatAttachmentPreview
                key={att.artifactId || att.id}
                attachment={att}
                authMode={authMode}
                onFetchAttachmentBytes={onFetchAttachmentBytes}
              />
            ))}
          </div>
        )}
        {item.content.trim().length > 0 && (
          <MarkdownRenderer content={item.content} streaming={Boolean(item.streaming)} />
        )}
        {missingCapHint && onOpenCapabilitiesSettings && (
          <div className="capability-cta-card" data-testid="missing-capability-cta">
            <div className="row-actions" style={{ gap: 8 }}>
              <SlidersIcon size={15} />
              <span>
                This action needs the <strong>{missingCapHint}</strong> capability enabled on your Aura station.
              </span>
            </div>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={onOpenCapabilitiesSettings}
            >
              Open Capabilities Settings
            </button>
          </div>
        )}
      </div>

      {(canCopy || canRetry) && (
        <div className="msg-footer-actions">
          {canCopy && (
            <button
              type="button"
              className="btn btn-ghost btn-sm msg-action-btn"
              data-testid={`copy-msg-${item.id}`}
              aria-label={item.role === 'user' ? 'Copy message' : 'Copy reply'}
              onClick={handleCopy}
            >
              <CopyIcon size={12} />
              <span>{copyState === 'copied' ? 'Copied' : copyState === 'failed' ? 'Copy failed' : 'Copy'}</span>
            </button>
          )}
          {canRetry && (
            <button
              type="button"
              className="btn btn-ghost btn-sm msg-action-btn"
              data-testid={`retry-msg-${item.id}`}
              aria-label="Retry reply"
              onClick={onRetry}
            >
              <RefreshIcon size={12} />
              <span>Retry</span>
            </button>
          )}
        </div>
      )}
    </div>
  );
});

function WorkingActivityIndicator({ activeToolName }: { activeToolName?: string }) {
  const [elapsedSec, setElapsedSec] = useState(0);

  useEffect(() => {
    setElapsedSec(0);
    const interval = setInterval(() => {
      setElapsedSec((prev) => prev + 1);
    }, 1000);
    return () => clearInterval(interval);
  }, []);

  const verb = activeToolName ? `Using ${formatHumanToolName(activeToolName)}...` : 'Working on your reply...';
  const elapsedLabel = elapsedSec > 0 ? `· ${elapsedSec}s` : undefined;

  return <PhaseProgress label={verb} elapsedLabel={elapsedLabel} />;
}

interface ChatWorkspaceProps {
  sessionId: string;
  sessionTitle: string;
  personaName: string;
  items: ChatTimelineItem[];
  turnActive: boolean;
  deliveryMode: DeliveryMode;
  deliveryModeOverride?: string;
  catalog: CommandCatalogResponse;
  availableSkills?: ComposerSkillOption[];
  projects: ProjectView[];
  activeProject: ProjectView | null;
  nodeTargets: NodeTarget[];
  onChangeProject: (projectId: string | null) => Promise<void> | void;
  onOpenNewProject: () => void;
  onCheckNode: (deviceId: string) => void;
  approvals: ApprovalCard[];
  clarifications: ClarificationItem[];
  talkOpen: boolean;
  talkTranscripts: TalkTranscriptEntry[];
  talkStartedEvent?: TalkStartedEvent | null;
  talkSpeakTextEvent?: TalkSpeakTextEvent | null;
  inboundAudioFrame: BinaryAudioFrame | null;
  wsStatus?: RealtimeStatus;
  transport: RealtimeTransport | null;
  onChangeDeliveryMode: (mode: DeliveryMode | 'default') => Promise<void>;
  sessionApprovalMode?: string;
  sessionApprovalSource?: string;
  sessionApprovalOverride?: string;
  sessionSandboxMode?: string;
  sessionSandboxSource?: string;
  sessionSandboxOverride?: string;
  sessionSandboxExpiresAt?: string;
  onChangeSessionSecurity?: (patch: {
    approval_mode?: string | null;
    sandbox_mode?: string | null;
    sandbox_ttl?: string;
  }) => Promise<void> | void;
  onUploadAttachment: (file: File) => Promise<AttachmentUploadResponse>;
  authMode?: 'web' | 'tauri';
  onFetchAttachmentBytes?: (artifactId: string) => Promise<{ bytes: Uint8Array; mediaType: string }>;
  onSubmit: (payload: ComposerSubmitPayload) => Promise<void>;
  onRetryLastTurn?: () => Promise<void> | void;
  onOpenCapabilitiesSettings?: () => void;
  onRaiseBudgetLimit?: (params: {
    period: 'daily' | 'monthly';
    nextLimitMicros: number;
    keptMessageText?: string;
  }) => Promise<void>;
  onOpenBudgetSettings?: () => void;
  isCrossChannelReadOnly?: boolean;
  onContinueInApp?: () => Promise<void> | void;
  isTainted?: boolean;
  onCancelTurn: () => Promise<void>;
  onResolveApproval: (
    card: ApprovalCard,
    action: ApprovalResolveAction,
  ) => Promise<void>;
  onLoadFullArguments?: (card: ApprovalCard) => Promise<void>;
  onAnswerClarification: (item: ClarificationItem, freeText: string, selectedOption?: string) => Promise<void>;
  onOpenRewind: () => void;
  onToggleTalk: () => void;
  onCloseTalk: () => void;
  client?: AuraWorkspaceClient;
  deviceId?: string;
  draftOwnerId?: string;
  draftStay?: boolean;
  draftKeyReady?: boolean;
  sessionInboxItems?: InboxItem[];
  onInboxItemResolved?: (item: InboxItem, note?: string) => void;
  askAbout?: AskAboutContext | null;
  onClearAskAbout?: () => void;
  teamGroups?: readonly TeamGroup[];
  sessions?: readonly SessionListItem[];
  highlightedTeamGroupId?: string | null;
  onOpenTeamTask?: (groupId: string, position: number) => void;
  onJumpToTeamChat?: (sessionId: string, groupId: string) => void;
  onInspectWorktreeDiff?: (branch: string, sessionId?: string) => void;
  onTeamMutated?: () => Promise<void> | void;
}

const GENERAL_STARTERS = [
  { label: 'Summarize a topic', prompt: 'Give me a clear summary of ' },
  { label: 'Draft a message', prompt: 'Help me write a clear, concise message about ' },
  { label: 'Plan my week', prompt: 'Help me organize my priorities for this week: ' },
];

const PROJECT_STARTERS = [
  { label: 'Explain this project', prompt: 'Give me a quick overview of the structure and key files in this project.' },
  { label: 'Review recent changes', prompt: 'Review the latest changes in this project and flag any risks.' },
  { label: 'Fix an issue', prompt: 'Help me investigate and fix this issue: ' },
];

export function ChatWorkspace({
  sessionId,
  sessionTitle,
  personaName,
  items,
  turnActive,
  deliveryMode,
  deliveryModeOverride,
  catalog,
  availableSkills = [],
  projects,
  activeProject,
  nodeTargets,
  onChangeProject,
  onOpenNewProject,
  onCheckNode,
  approvals,
  clarifications,
  talkOpen,
  talkTranscripts,
  talkStartedEvent,
  talkSpeakTextEvent,
  inboundAudioFrame,
  wsStatus,
  transport,
  onChangeDeliveryMode,
  sessionApprovalMode,
  sessionApprovalSource,
  sessionApprovalOverride,
  sessionSandboxMode,
  sessionSandboxSource,
  sessionSandboxOverride,
  sessionSandboxExpiresAt,
  onChangeSessionSecurity,
  onUploadAttachment,
  authMode = 'web',
  onFetchAttachmentBytes,
  onSubmit,
  onRetryLastTurn,
  onOpenCapabilitiesSettings,
  onRaiseBudgetLimit,
  onOpenBudgetSettings,
  isCrossChannelReadOnly = false,
  onContinueInApp,
  isTainted = false,
  onCancelTurn,
  onResolveApproval,
  onLoadFullArguments,
  onAnswerClarification,
  onOpenRewind,
  onToggleTalk,
  onCloseTalk,
  client,
  deviceId,
  draftOwnerId,
  draftStay = false,
  draftKeyReady = false,
  sessionInboxItems,
  onInboxItemResolved,
  askAbout,
  onClearAskAbout,
  teamGroups = [],
  sessions = [],
  highlightedTeamGroupId,
  onOpenTeamTask,
  onJumpToTeamChat,
  onInspectWorktreeDiff,
  onTeamMutated,
}: ChatWorkspaceProps) {
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const endRef = useRef<HTMLDivElement | null>(null);
  const isNearBottomRef = useRef(true);
  const programmaticScrollRef = useRef(false);
  const highlightedTeamGroupIdRef = useRef(highlightedTeamGroupId);
  highlightedTeamGroupIdRef.current = highlightedTeamGroupId;
  const [showScrollBottom, setShowScrollBottom] = useState(false);
  const [draftInjection, setDraftInjection] = useState<{ id: number; text: string } | null>(null);

  const cancelProgrammaticScroll = useCallback(() => {
    programmaticScrollRef.current = false;
  }, []);

  const handleScroll = useCallback(() => {
    const el = scrollRef.current;
    if (!el) return;
    const distanceFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
    const nearBottom = distanceFromBottom <= 120;
    if (programmaticScrollRef.current) {
      if (nearBottom) {
        programmaticScrollRef.current = false;
        isNearBottomRef.current = true;
        setShowScrollBottom(false);
      }
      return;
    }
    isNearBottomRef.current = nearBottom;
    setShowScrollBottom(!nearBottom && el.scrollHeight > el.clientHeight + 160);
  }, []);

  const scrollToBottom = useCallback((requestedBehavior: ScrollBehavior = 'smooth') => {
    isNearBottomRef.current = true;
    setShowScrollBottom(false);
    const prefersReduced =
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    const behavior: ScrollBehavior = prefersReduced ? 'auto' : requestedBehavior;
    const el = scrollRef.current;
    if (el && typeof el.scrollTo === 'function') {
      programmaticScrollRef.current = behavior === 'smooth';
      el.scrollTo({ top: el.scrollHeight, behavior });
    } else {
      endRef.current?.scrollIntoView?.({ behavior });
    }
  }, []);

  useEffect(() => {
    if (highlightedTeamGroupId) {
      isNearBottomRef.current = false;
    }
  }, [highlightedTeamGroupId]);

  useEffect(() => {
    if (highlightedTeamGroupIdRef.current) {
      isNearBottomRef.current = false;
      return;
    }
    isNearBottomRef.current = true;
    programmaticScrollRef.current = false;
    setShowScrollBottom(false);
    const el = scrollRef.current;
    if (el && typeof el.scrollTo === 'function') {
      el.scrollTo({ top: el.scrollHeight, behavior: 'auto' });
    }
  }, [sessionId]);

  const lastItemContentLen = items.length > 0 ? items[items.length - 1].content.length : 0;

  useEffect(() => {
    if (highlightedTeamGroupIdRef.current) {
      isNearBottomRef.current = false;
      return;
    }
    if (!isNearBottomRef.current) return;
    scrollToBottom(turnActive ? 'auto' : 'smooth');
  }, [sessionId, items.length, lastItemContentLen, turnActive, scrollToBottom]);

  const entries = useMemo(() => groupTimelineEntries(items), [items]);

  const activeToolName = useMemo(() => {
    if (!turnActive || entries.length === 0) return undefined;
    for (let i = entries.length - 1; i >= 0; i -= 1) {
      const entry = entries[i];
      if (entry.kind === 'message') {
        if (entry.item.role === 'user') break;
        if (entry.item.role === 'assistant' && entry.item.content.trim().length > 0) return undefined;
        continue;
      }
      if (entry.kind === 'team_work') {
        continue;
      }
      for (let j = entry.steps.length - 1; j >= 0; j -= 1) {
        if (entry.steps[j].outputContent === undefined) {
          return entry.steps[j].toolName;
        }
      }
      return undefined;
    }
    return undefined;
  }, [entries, turnActive]);

  const teamGroupsById = useMemo(
    () => new Map(teamGroups.map((g) => [g.id, g])),
    [teamGroups],
  );
  const anchoredTeamGroupIds = useMemo(() => {
    const ids = new Set<string>();
    for (const entry of entries) {
      if (entry.kind === 'team_work') ids.add(entry.groupId);
    }
    return ids;
  }, [entries]);
  const unanchoredSessionGroups = useMemo(
    () =>
      teamGroups.filter(
        (g) => g.session_id === sessionId && !anchoredTeamGroupIds.has(g.id),
      ),
    [teamGroups, sessionId, anchoredTeamGroupIds],
  );
  const renderedSessionGroups = useMemo(() => {
    const out: TeamGroup[] = [];
    for (const id of anchoredTeamGroupIds) {
      const g = teamGroupsById.get(id);
      if (g) out.push(g);
    }
    out.push(...unanchoredSessionGroups);
    return out;
  }, [anchoredTeamGroupIds, teamGroupsById, unanchoredSessionGroups]);
  const coveredTeamTokens = useMemo(() => {
    const tokens = new Set<string>();
    if (!client) return tokens;
    for (const g of renderedSessionGroups) {
      for (const task of g.tasks || []) {
        if (task.question?.token_id) tokens.add(task.question.token_id);
        if (task.approval?.token_id) tokens.add(task.approval.token_id);
      }
    }
    return tokens;
  }, [client, renderedSessionGroups]);
  const coveredTeamLimitGroups = useMemo(() => {
    const ids = new Set<string>();
    if (!client) return ids;
    for (const g of renderedSessionGroups) {
      if ((g.state || '').toLowerCase() === 'paused_limit') ids.add(g.id);
    }
    return ids;
  }, [client, renderedSessionGroups]);
  const visibleSessionInboxItems = useMemo(
    () =>
      (sessionInboxItems || []).filter((it) => {
        const tok = it.token_id || it.id;
        if (tok && coveredTeamTokens.has(tok)) return false;
        if (it.kind === 'team_limit') {
          const gid = it.team_limit?.group_id || it.id;
          if (gid && coveredTeamLimitGroups.has(gid)) return false;
        }
        return true;
      }),
    [sessionInboxItems, coveredTeamTokens, coveredTeamLimitGroups],
  );
  const coveredInboxTokens = useMemo(
    () => new Set(visibleSessionInboxItems.map((it) => it.token_id || it.id).filter(Boolean)),
    [visibleSessionInboxItems],
  );
  const sessionApprovals = useMemo(
    () =>
      approvals.filter(
        (a) =>
          (!a.session_id || a.session_id === sessionId) &&
          !coveredInboxTokens.has(a.token_id) &&
          !coveredTeamTokens.has(a.token_id),
      ),
    [approvals, sessionId, coveredInboxTokens, coveredTeamTokens],
  );
  const sessionClarifications = useMemo(
    () =>
      clarifications.filter(
        (c) =>
          (!c.session_id || c.session_id === sessionId || c.parent_session_id === sessionId) &&
          !coveredInboxTokens.has(c.token_id) &&
          !coveredTeamTokens.has(c.token_id),
      ),
    [clarifications, sessionId, coveredInboxTokens, coveredTeamTokens],
  );

  const starters = activeProject && activeProject.folders.length > 0 ? PROJECT_STARTERS : GENERAL_STARTERS;
  const latestAssistantId = useMemo(() => {
    for (let i = entries.length - 1; i >= 0; i--) {
      const entry = entries[i];
      if (entry.kind === 'message' && entry.item.role === 'assistant') {
        return entry.item.id;
      }
    }
    return null;
  }, [entries]);

  return (
    <div className="chat-stage" data-testid="chat-workspace">
      <div className="chat-scroll-wrap">
        <div
          ref={scrollRef}
          className="chat-scroll"
          data-testid="chat-scroll-container"
          onScroll={handleScroll}
          onWheel={cancelProgrammaticScroll}
          onTouchStart={cancelProgrammaticScroll}
          onPointerDown={cancelProgrammaticScroll}
        >
          <div className="chat-stream" role="log" aria-label="Conversation transcript">
            {onJumpToTeamChat && teamGroups.length > 0 && (
              <OtherChatNotice
                groups={teamGroups}
                activeSessionId={sessionId}
                sessions={sessions}
                onJumpToChat={onJumpToTeamChat}
              />
            )}
            {isCrossChannelReadOnly && (
              <div className="banner" role="status" data-testid="cross-channel-readonly-banner">
                <span>This conversation started in another channel and is shown read-only here.</span>
                {onContinueInApp && (
                  <button type="button" className="btn btn-primary btn-sm" onClick={() => void onContinueInApp()}>
                    Continue in App
                  </button>
                )}
              </div>
            )}
            {isTainted && (
              <div className="banner banner-warn" role="status" data-testid="external-content-notice">
                <span className="row-actions" style={{ gap: 6 }}>
                  <AlertTriangleIcon size={14} />
                  <span>
                    External content is in this conversation. Sensitive actions require your explicit approval.
                  </span>
                </span>
              </div>
            )}
            {entries.length === 0 && unanchoredSessionGroups.length === 0 ? (
              <div className="chat-empty-hero">
                <div className="chat-empty-mark" aria-hidden="true">
                  <AuraBrandMark size={38} />
                </div>
                <h1 className="chat-empty-title">{sessionTitle || `Chat with ${personaName}`}</h1>
                <p className="chat-empty-sub">
                  {activeProject
                    ? `Ask questions, attach files, or work inside ${activeProject.name}.`
                    : 'Ask anything, attach files or images, or pick a quick starter below.'}
                </p>
                <div className="chat-empty-hints">
                  {starters.map((starter) => (
                    <button
                      key={starter.label}
                      type="button"
                      className="chat-hint-pill chat-starter-btn"
                      data-testid="chat-starter-btn"
                      onClick={() => setDraftInjection({ id: Date.now(), text: starter.prompt })}
                    >
                      {starter.label}
                    </button>
                  ))}
                </div>
              </div>
            ) : (
              <>
                {entries.map((entry) => {
                  if (entry.kind === 'tool_group') {
                    return <ToolActivityGroup key={entry.id} groupId={entry.id} steps={entry.steps} />;
                  }
                  if (entry.kind === 'team_work') {
                    const group = teamGroupsById.get(entry.groupId);
                    if (!group || !client) return null;
                    return (
                      <WorkCard
                        key={entry.id}
                        group={group}
                        client={client}
                        deviceId={deviceId}
                        approvals={approvals}
                        highlighted={highlightedTeamGroupId === group.id}
                        onOpenTask={onOpenTeamTask}
                        onInspectWorktreeDiff={onInspectWorktreeDiff}
                        onResolveApproval={onResolveApproval}
                        onGroupMutated={onTeamMutated}
                      />
                    );
                  }
                  return (
                    <ChatMessageRow
                      key={entry.item.id}
                      item={entry.item}
                      personaName={personaName}
                      authMode={authMode}
                      isLatestAssistant={entry.item.id === latestAssistantId}
                      onRetry={onRetryLastTurn ? () => void onRetryLastTurn() : undefined}
                      onOpenCapabilitiesSettings={onOpenCapabilitiesSettings}
                      onRaiseBudgetLimit={onRaiseBudgetLimit}
                      onOpenBudgetSettings={onOpenBudgetSettings}
                      onFetchAttachmentBytes={onFetchAttachmentBytes}
                    />
                  );
                })}
                {client &&
                  unanchoredSessionGroups.map((group) => (
                    <WorkCard
                      key={`team-unanchored-${group.id}`}
                      group={group}
                      client={client}
                      deviceId={deviceId}
                      approvals={approvals}
                      highlighted={highlightedTeamGroupId === group.id}
                      onOpenTask={onOpenTeamTask}
                      onInspectWorktreeDiff={onInspectWorktreeDiff}
                      onResolveApproval={onResolveApproval}
                      onGroupMutated={onTeamMutated}
                    />
                  ))}
              </>
            )}

            {turnActive && <WorkingActivityIndicator activeToolName={activeToolName} />}
            <div ref={endRef} />
          </div>
        </div>

        {showScrollBottom && (
          <button
            type="button"
            className="scroll-bottom-fab"
            data-testid="scroll-to-bottom-btn"
            aria-label="Scroll to latest message"
            onClick={() => scrollToBottom('smooth')}
          >
            <ChevronDownIcon size={14} />
            <span>Latest</span>
          </button>
        )}
      </div>

      <div className="composer-dock">
        <TalkDrawer
          open={talkOpen}
          sessionId={sessionId}
          projectId={activeProject?.id}
          wsStatus={wsStatus}
          transport={transport}
          transcripts={talkTranscripts}
          inboundAudioFrame={inboundAudioFrame}
          talkStartedEvent={talkStartedEvent}
          talkSpeakTextEvent={talkSpeakTextEvent}
          onClose={onCloseTalk}
        />

        {client && visibleSessionInboxItems.length > 0 && (
          <div className="inbox-list" data-testid="chat-inbox-cards">
            {visibleSessionInboxItems.map((item) => (
              <InboxItemCard
                key={`${item.kind}:${item.id}`}
                item={item}
                client={client}
                deviceId={deviceId}
                disconnected={wsStatus !== 'connected'}
                onResolved={(it, note) => onInboxItemResolved?.(it, note)}
              />
            ))}
          </div>
        )}

        <TrustedApprovalOverlay
          approvals={sessionApprovals}
          clarifications={sessionClarifications}
          onResolveApproval={onResolveApproval}
          onLoadFullArguments={onLoadFullArguments}
          onAnswerClarification={onAnswerClarification}
        />

        {isCrossChannelReadOnly ? (
          <div className="banner" role="region" aria-label="Read-only conversation notice" data-testid="cross-channel-composer-lock">
            <span>Continue this conversation in Aura to send follow-up messages.</span>
            {onContinueInApp && (
              <button type="button" className="btn btn-primary btn-sm" onClick={() => void onContinueInApp()}>
                Continue in App
              </button>
            )}
          </div>
        ) : (
          <Composer
            sessionId={sessionId}
            turnActive={turnActive}
            deliveryMode={deliveryMode}
            deliveryModeOverride={deliveryModeOverride}
            catalog={catalog}
            availableSkills={availableSkills}
            projects={projects}
            activeProject={activeProject}
            nodeTargets={nodeTargets}
            onChangeProject={onChangeProject}
            onOpenNewProject={onOpenNewProject}
            onCheckNode={onCheckNode}
            onChangeDeliveryMode={onChangeDeliveryMode}
            sessionApprovalMode={sessionApprovalMode}
            sessionApprovalSource={sessionApprovalSource}
            sessionApprovalOverride={sessionApprovalOverride}
            sessionSandboxMode={sessionSandboxMode}
            sessionSandboxSource={sessionSandboxSource}
            sessionSandboxOverride={sessionSandboxOverride}
            sessionSandboxExpiresAt={sessionSandboxExpiresAt}
            onChangeSessionSecurity={onChangeSessionSecurity}
            onUploadAttachment={onUploadAttachment}
            onSubmit={onSubmit}
            onCancelTurn={onCancelTurn}
            onOpenRewind={onOpenRewind}
            onToggleTalk={onToggleTalk}
            draftInjection={draftInjection}
            askAbout={askAbout}
            onClearAskAbout={onClearAskAbout}
            draftOwnerId={draftOwnerId}
            draftStay={draftStay}
            draftKeyReady={draftKeyReady}
          />
        )}
      </div>
    </div>
  );
}
