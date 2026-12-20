import type {
  NodeTarget,
  ProjectColor,
  ProjectFolderView,
  ProjectIcon,
  ProjectView,
  SessionListItem,
} from '../../api/types';
import {
  BookOpenIcon,
  CodeIcon,
  CpuIcon,
  FolderIcon,
  GlobeIcon,
  LayersIcon,
  TerminalIcon,
} from '../../components/Icons';

export const PROJECT_COLORS: ReadonlyArray<{ id: Exclude<ProjectColor, ''>; label: string }> = [
  { id: 'cobalt', label: 'Cobalt' },
  { id: 'emerald', label: 'Emerald' },
  { id: 'amber', label: 'Amber' },
  { id: 'violet', label: 'Violet' },
  { id: 'rose', label: 'Rose' },
  { id: 'slate', label: 'Slate' },
];

export const PROJECT_ICONS: ReadonlyArray<{ id: Exclude<ProjectIcon, ''>; label: string }> = [
  { id: 'folder', label: 'Folder' },
  { id: 'code', label: 'Code' },
  { id: 'terminal', label: 'Terminal' },
  { id: 'globe', label: 'Globe' },
  { id: 'cpu', label: 'Compute' },
  { id: 'book', label: 'Book' },
  { id: 'layers', label: 'Layers' },
];

export function projectColorVar(color?: ProjectColor | string): string {
  switch (color) {
    case 'cobalt':
      return 'var(--proj-cobalt)';
    case 'emerald':
      return 'var(--proj-emerald)';
    case 'amber':
      return 'var(--proj-amber)';
    case 'violet':
      return 'var(--proj-violet)';
    case 'rose':
      return 'var(--proj-rose)';
    case 'slate':
      return 'var(--proj-slate)';
    default:
      return 'var(--accent-bg)';
  }
}

export function ProjectGlyph({
  icon,
  color,
  size = 15,
}: {
  icon?: ProjectIcon | string;
  color?: ProjectColor | string;
  size?: number;
}) {
  const style = color ? { color: projectColorVar(color), flexShrink: 0 } : { flexShrink: 0 };
  switch (icon) {
    case 'code':
      return <CodeIcon size={size} style={style} />;
    case 'terminal':
      return <TerminalIcon size={size} style={style} />;
    case 'globe':
      return <GlobeIcon size={size} style={style} />;
    case 'cpu':
      return <CpuIcon size={size} style={style} />;
    case 'book':
      return <BookOpenIcon size={size} style={style} />;
    case 'layers':
      return <LayersIcon size={size} style={style} />;
    default:
      return <FolderIcon size={size} style={style} />;
  }
}

export function sortProjects(projects: ProjectView[]): ProjectView[] {
  return [...projects].sort((a, b) => {
    if (a.pinned !== b.pinned) return a.pinned ? -1 : 1;
    const aTime = a.last_session_at || a.updated_at || '';
    const bTime = b.last_session_at || b.updated_at || '';
    if (aTime !== bTime) return bTime.localeCompare(aTime);
    return a.name.localeCompare(b.name);
  });
}

export function sortProjectFolders(folders: ProjectFolderView[]): ProjectFolderView[] {
  return [...(folders || [])].sort((a, b) => {
    if (a.is_primary !== b.is_primary) return a.is_primary ? -1 : 1;
    if (a.sort_order !== b.sort_order) return a.sort_order - b.sort_order;
    return a.id.localeCompare(b.id);
  });
}

export function getPrimaryProjectFolder(project: ProjectView | null | undefined): ProjectFolderView | undefined {
  if (!project || !project.folders || project.folders.length === 0) return undefined;
  return sortProjectFolders(project.folders)[0];
}

export function formatProjectHostBadge(project: ProjectView): string {
  const count = project.folders?.length || 0;
  if (count === 0) return '';
  if (project.host_kind === 'node') {
    const host = project.device_name || project.device_id || 'Remote Node';
    return count === 1 ? host : `${host} · ${count} folders`;
  }
  return count === 1 ? 'Station · 1 folder' : `Station · ${count} folders`;
}

export function formatProjectPillSubtitle(project: ProjectView): string {
  const count = project.folders?.length || 0;
  if (count === 0) return '';
  if (project.host_kind === 'node') {
    const host = project.device_name || project.device_id || 'Node';
    return count === 1 ? host : `${host} · ${count} folders`;
  }
  return count === 1 ? '1 folder' : `${count} folders`;
}

export interface ProjectAvailability {
  blocked: boolean;
  reason: 'ok' | 'archived' | 'offline' | 'halted' | 'drift';
  label: string;
}

export function getProjectAvailability(
  project: ProjectView | null | undefined,
  nodeTargets: NodeTarget[],
): ProjectAvailability {
  if (!project) {
    return { blocked: false, reason: 'ok', label: 'General' };
  }
  if (project.archived) {
    return { blocked: true, reason: 'archived', label: 'Archived' };
  }
  if (project.host_kind === 'node') {
    const backingNode = project.device_id
      ? nodeTargets.find((n) => n.device_id === project.device_id)
      : undefined;
    if (backingNode?.panic_halted) {
      return { blocked: true, reason: 'halted', label: 'Panic Halted' };
    }
    if (project.manifest_drift || backingNode?.manifest_drift) {
      return { blocked: true, reason: 'drift', label: 'Manifest Drift' };
    }
    const isOnline = backingNode ? backingNode.online : project.online;
    if (!isOnline) {
      return { blocked: true, reason: 'offline', label: 'Offline' };
    }
    return { blocked: false, reason: 'ok', label: 'Online' };
  }
  return { blocked: false, reason: 'ok', label: project.host_kind === 'station' ? 'Station' : 'Active' };
}

export interface ProjectSessionGroup {
  project: ProjectView;
  sessions: SessionListItem[];
}

export function groupSessionsByProject(
  sessions: SessionListItem[],
  projects: ProjectView[],
): {
  projectGroups: ProjectSessionGroup[];
  generalSessions: SessionListItem[];
} {
  const activeOrdered = sortProjects(projects.filter((p) => !p.archived));
  const byProject = new Map<string, SessionListItem[]>();
  const generalSessions: SessionListItem[] = [];

  for (const p of activeOrdered) {
    byProject.set(p.id, []);
  }

  for (const s of sessions) {
    if (s.project_id && byProject.has(s.project_id)) {
      byProject.get(s.project_id)!.push(s);
    } else if (!s.project_id) {
      generalSessions.push(s);
    } else {
      const archivedMatch = projects.find((p) => p.id === s.project_id);
      if (archivedMatch) {
        if (!byProject.has(archivedMatch.id)) {
          byProject.set(archivedMatch.id, []);
          activeOrdered.push(archivedMatch);
        }
        byProject.get(archivedMatch.id)!.push(s);
      } else {
        generalSessions.push(s);
      }
    }
  }

  return {
    projectGroups: activeOrdered.map((project) => ({
      project,
      sessions: byProject.get(project.id) || [],
    })),
    generalSessions,
  };
}
