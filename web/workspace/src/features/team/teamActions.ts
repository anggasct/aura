import { AuraApiError, type AuraWorkspaceClient } from '../../api/client';
import type { ApprovalCard, ApprovalResolveAction, TeamGroup, TeamTask } from '../../api/types';
import { extractChildIdFromSyntheticGroup } from './teamUtils';

export const DEFAULT_EXTEND_MICROS = 1_000_000;

function isStaffUnavailableError(err: unknown): boolean {
  if (!(err instanceof AuraApiError)) return false;
  const code = (err.code || '').toLowerCase();
  return (
    code === 'staff_unavailable' ||
    code === 'operation_not_exposed' ||
    code === 'operation_not_found' ||
    err.status === 503 ||
    err.status === 403
  );
}

export async function stopTeamGroup(client: AuraWorkspaceClient, group: TeamGroup): Promise<void> {
  const synthChildId = extractChildIdFromSyntheticGroup(group.id);
  if (synthChildId) {
    try {
      await client.executeOperation('staff.cancel', {
        input: { child_id: synthChildId },
        session_id: group.session_id || undefined,
      });
    } catch (err) {
      if (!isStaffUnavailableError(err)) throw err;
      await client.executeOperation('children.cancel', {
        input: { id: synthChildId },
        session_id: group.session_id || undefined,
      });
    }
    return;
  }
  await client.executeOperation('staff.cancel', {
    input: { group_id: group.id },
    session_id: group.session_id || undefined,
  });
}

export async function stopTeamTask(
  client: AuraWorkspaceClient,
  group: TeamGroup,
  task: TeamTask,
): Promise<void> {
  if (task.child_id) {
    try {
      await client.executeOperation('staff.cancel', {
        input: { child_id: task.child_id },
        session_id: group.session_id || undefined,
      });
    } catch (err) {
      if (!extractChildIdFromSyntheticGroup(group.id) || !isStaffUnavailableError(err)) throw err;
      await client.executeOperation('children.cancel', {
        input: { id: task.child_id },
        session_id: group.session_id || undefined,
      });
    }
    return;
  }
  await stopTeamGroup(client, group);
}

export async function stopAllTeamWork(
  client: AuraWorkspaceClient,
  sessionId?: string,
): Promise<void> {
  if (sessionId) {
    await client.executeOperation('staff.cancel', {
      input: { all: true },
      session_id: sessionId,
    });
    return;
  }
  await client.executeOperation('staff.cancel', {
    input: { all: true, everywhere: true },
  });
}

export async function finishTeamGroup(client: AuraWorkspaceClient, group: TeamGroup): Promise<void> {
  await client.executeOperation('staff.finish', {
    input: { group_id: group.id },
    session_id: group.session_id || undefined,
  });
}

export async function extendTeamGroup(
  client: AuraWorkspaceClient,
  group: TeamGroup,
  amountMicros = DEFAULT_EXTEND_MICROS,
): Promise<void> {
  await client.executeOperation('staff.extend', {
    input: { group_id: group.id, amount_micros: amountMicros },
    session_id: group.session_id || undefined,
  });
}

export async function retryTeamGroup(
  client: AuraWorkspaceClient,
  group: TeamGroup,
  positions?: number[],
): Promise<void> {
  if (positions && positions.length > 0) {
    await client.executeOperation('staff.retry', {
      input: { group_id: group.id, positions },
      session_id: group.session_id || undefined,
    });
    return;
  }
  await client.executeOperation('staff.retry', {
    input: { group_id: group.id },
    session_id: group.session_id || undefined,
  });
}

export async function messageTeamTask(
  client: AuraWorkspaceClient,
  group: TeamGroup,
  childId: string,
  message: string,
  interrupt: boolean,
): Promise<void> {
  await client.executeOperation('staff.message', {
    input: { child_id: childId, message, interrupt, background: true },
    session_id: group.session_id || undefined,
  });
}

export async function answerTeamQuestion(
  client: AuraWorkspaceClient,
  tokenId: string,
  freeText: string,
): Promise<void> {
  await client.answerClarification(tokenId, { status: 'free_text', free_text: freeText });
}

export async function resolveTeamApproval(
  client: AuraWorkspaceClient,
  tokenId: string,
  action: ApprovalResolveAction,
  approvals: readonly ApprovalCard[],
  onResolveApproval?: (card: ApprovalCard, action: ApprovalResolveAction) => Promise<void>,
): Promise<void> {
  let card = approvals.find((a) => a.token_id === tokenId);
  if (!card) {
    card = await client.getApproval(tokenId);
  }
  if (onResolveApproval) {
    await onResolveApproval(card, action);
    return;
  }
  await client.resolveApproval(card.token_id, {
    action,
    arguments_digest: card.arguments_digest,
    preview_digest: card.preview_digest,
  });
}

export async function mergeTeamChanges(
  client: AuraWorkspaceClient,
  group: TeamGroup,
  childId: string,
  strategy: 'squash' | 'merge' | 'ff' | 'cherry-pick' = 'squash',
  deviceId?: string,
): Promise<void> {
  await client.executeUnlockedOperation(
    'children.merge',
    { id: childId, strategy, cleanup: true },
    { sessionId: group.session_id || undefined, deviceId },
  );
}

export async function discardTeamChanges(
  client: AuraWorkspaceClient,
  group: TeamGroup,
  childId: string,
  deviceId?: string,
): Promise<void> {
  await client.executeUnlockedOperation(
    'children.discard',
    { id: childId, force: true },
    { sessionId: group.session_id || undefined, deviceId },
  );
}
