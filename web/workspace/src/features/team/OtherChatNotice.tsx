import type { SessionListItem, TeamGroup } from '../../api/types';
import { MessageSquareIcon, ShieldAlertIcon } from '../../components/Icons';
import { Button } from '../../components/ui';
import { findGroupAttention, resolveSessionTitle } from './teamUtils';

export interface OtherChatNoticeProps {
  groups: readonly TeamGroup[];
  activeSessionId: string;
  sessions: readonly SessionListItem[];
  onJumpToChat: (sessionId: string, groupId: string) => void;
}

export function OtherChatNotice({
  groups,
  activeSessionId,
  sessions,
  onJumpToChat,
}: OtherChatNoticeProps) {
  if (!activeSessionId) return null;
  const waitingGroups = groups.filter(
    (g) => Boolean(g.session_id) && g.session_id !== activeSessionId && g.needs_you,
  );
  if (waitingGroups.length === 0) return null;

  const first = waitingGroups[0];
  const attention = findGroupAttention(first);
  const chatTitle = resolveSessionTitle(first.session_id, first.session_title, sessions);
  const extraCount = waitingGroups.length - 1;
  const heading = attention?.personaName
    ? `${attention.personaName}: ${attention.prompt}`
    : attention?.prompt || `${first.title || 'Work'} needs you`;
  const subline =
    extraCount > 0 ? `In ${chatTitle} · ${extraCount} more waiting` : `In ${chatTitle}`;
  const actionLabel = attention?.kind === 'limit' || attention?.kind === 'approval' ? 'Review' : 'Answer';

  return (
    <div
      className="team-other-chat-notice"
      role="region"
      aria-label="Needs you in another chat"
      data-testid="other-chat-notice"
    >
      <span className="team-other-chat-icon" aria-hidden="true">
        {attention?.kind === 'approval' || attention?.kind === 'limit' ? (
          <ShieldAlertIcon size={16} />
        ) : (
          <MessageSquareIcon size={16} />
        )}
      </span>
      <div className="team-other-chat-copy">
        <span className="team-other-chat-title">{heading}</span>
        <span className="team-other-chat-sub">{subline}</span>
      </div>
      <Button
        variant="solid"
        size="sm"
        testId="other-chat-answer-btn"
        onClick={() => onJumpToChat(first.session_id, first.id)}
      >
        {actionLabel}
      </Button>
    </div>
  );
}
