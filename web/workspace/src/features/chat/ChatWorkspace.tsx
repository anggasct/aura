import { useEffect, useRef } from 'react';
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
import { TerminalIcon } from '../../components/Icons';
import { MarkdownRenderer } from '../../components/MarkdownRenderer';
import { PhaseProgress } from '../../components/PhaseProgress';
import {
  TalkDrawer,
  type TalkSpeakTextEvent,
  type TalkStartedEvent,
  type TalkTranscriptEntry,
} from '../../components/TalkDrawer';
import { TrustedApprovalOverlay } from '../../components/TrustedApprovalOverlay';
import type { BinaryAudioFrame, RealtimeStatus, RealtimeTransport } from '../../platform/ws';
import { Composer, type ComposerSubmitPayload } from './Composer';

export interface ChatTimelineItem {
  id: string;
  role: 'user' | 'assistant' | 'tool' | 'system';
  content: string;
  turnId?: string;
  sequence?: number;
  toolName?: string;
  isError?: boolean;
  streaming?: boolean;
  createdAt?: string;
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
          <div className="card" style={{ marginTop: 24 }}>
            <h1 className="card-title">{sessionTitle || `Chat with ${personaName}`}</h1>
            <p className="card-subtitle">
              Start a conversation, attach files, run <code className="mono">/</code> slash commands, or open the
              Coding Workbench to inspect workspace files, diffs, and <code className="mono">/rewind</code> checkpoints.
            </p>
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
                  <div className="row-actions" style={{ alignItems: 'flex-start' }}>
                    <TerminalIcon size={15} />
                    <pre className="mono" style={{ margin: 0, whiteSpace: 'pre-wrap', fontSize: 12.5 }}>
                      {item.content}
                    </pre>
                  </div>
                ) : (
                  <MarkdownRenderer content={item.content} />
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
