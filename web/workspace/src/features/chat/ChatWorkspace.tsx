import { useEffect, useRef, useState } from 'react';
import type {
  ApprovalCard,
  ApprovalResolveAction,
  AttachmentUploadResponse,
  ClarificationItem,
  CommandCatalogResponse,
  DeliveryMode,
  NodeTarget,
  ProjectView,
} from '../../api/types';
import { AuraBrandMark, PaperclipIcon, TerminalIcon } from '../../components/Icons';
import { MarkdownRenderer } from '../../components/MarkdownRenderer';
import { PhaseProgress } from '../../components/PhaseProgress';
import {
  TalkDrawer,
  type TalkSpeakTextEvent,
  type TalkStartedEvent,
  type TalkTranscriptEntry,
} from '../../components/TalkDrawer';
import { TrustedApprovalOverlay } from '../../components/TrustedApprovalOverlay';
import { bytesToBase64 } from '../../platform/crypto';
import type { BinaryAudioFrame, RealtimeStatus, RealtimeTransport } from '../../platform/ws';
import { Composer, type ComposerSubmitPayload } from './Composer';

const SAFE_RASTER_IMAGE_MIMES = new Set([
  'image/png',
  'image/jpeg',
  'image/webp',
  'image/gif',
  'image/avif',
]);

const SAFE_INLINE_DATA_URL_RE = /^data:image\/(?:png|jpeg|webp|gif|avif);base64,/i;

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
  role: 'user' | 'assistant' | 'tool' | 'system';
  content: string;
  attachments?: ChatAttachmentItem[];
  turnId?: string;
  sequence?: number;
  toolName?: string;
  isError?: boolean;
  streaming?: boolean;
  createdAt?: string;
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

interface ChatWorkspaceProps {
  sessionId: string;
  sessionTitle: string;
  personaName: string;
  items: ChatTimelineItem[];
  turnActive: boolean;
  deliveryMode: DeliveryMode;
  catalog: CommandCatalogResponse;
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
  onChangeDeliveryMode: (mode: DeliveryMode) => Promise<void>;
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
  onCancelTurn: () => Promise<void>;
  onResolveApproval: (
    card: ApprovalCard,
    action: ApprovalResolveAction,
  ) => Promise<void>;
  onAnswerClarification: (item: ClarificationItem, freeText: string, selectedOption?: string) => Promise<void>;
  onOpenRewind: () => void;
  onToggleTalk: () => void;
  onCloseTalk: () => void;
}

export function ChatWorkspace({
  sessionId,
  sessionTitle,
  personaName,
  items,
  turnActive,
  deliveryMode,
  catalog,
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
  onCancelTurn,
  onResolveApproval,
  onAnswerClarification,
  onOpenRewind,
  onToggleTalk,
  onCloseTalk,
}: ChatWorkspaceProps) {
  const endRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    endRef.current?.scrollIntoView?.({ behavior: 'smooth' });
  }, [items.length, turnActive]);

  const sessionApprovals = approvals.filter(
    (a) => !a.session_id || a.session_id === sessionId,
  );
  const sessionClarifications = clarifications.filter(
    (c) => !c.session_id || c.session_id === sessionId || c.parent_session_id === sessionId,
  );

  return (
    <div className="chat-stage" data-testid="chat-workspace">
      <div className="chat-stream" role="log" aria-label="Conversation transcript">
        {items.length === 0 ? (
          <div className="chat-empty-hero">
            <div className="chat-empty-mark" aria-hidden="true">
              <AuraBrandMark size={38} />
            </div>
            <h1 className="chat-empty-title">{sessionTitle || `Chat with ${personaName}`}</h1>
            <p className="chat-empty-sub">
              Ask a question, attach files, or inspect workspace diffs and checkpoints in the Workbench.
            </p>
            <div className="chat-empty-hints">
              <span className="chat-hint-pill">
                <code className="mono">/</code> slash commands
              </span>
              <span className="chat-hint-pill">
                <code className="mono">/rewind</code> checkpoints
              </span>
              <span className="chat-hint-pill">Drag or attach files</span>
            </div>
          </div>
        ) : (
          items.map((item) => (
            <div key={item.id} className={`msg-row ${item.role}`}>
              <div className="msg-meta">
                <span>
                  {item.role === 'user'
                    ? 'You'
                    : item.role === 'tool'
                      ? `Tool · ${item.toolName || 'execution'}`
                      : item.role === 'system'
                        ? 'Command'
                        : personaName}
                </span>
                {item.streaming && <span className="badge badge-accent">Streaming</span>}
                {item.isError && <span className="badge badge-danger">Error</span>}
              </div>

              <div className="msg-bubble">
                {item.role === 'tool' ? (
                  <div className="tool-trace-block">
                    <div className="tool-trace-head">
                      <TerminalIcon size={13} />
                      <span className="mono">{item.toolName || 'execution'}</span>
                    </div>
                    <pre className="mono tool-trace-pre">{item.content}</pre>
                  </div>
                ) : (
                  <>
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
                    {item.content.trim().length > 0 && <MarkdownRenderer content={item.content} />}
                  </>
                )}
              </div>
            </div>
          ))
        )}

        {turnActive && <PhaseProgress label="Aura is working on your turn..." />}
        <div ref={endRef} />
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

        <TrustedApprovalOverlay
          approvals={sessionApprovals}
          clarifications={sessionClarifications}
          onResolveApproval={onResolveApproval}
          onAnswerClarification={onAnswerClarification}
        />

        <Composer
          sessionId={sessionId}
          turnActive={turnActive}
          deliveryMode={deliveryMode}
          catalog={catalog}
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
        />
      </div>
    </div>
  );
}
