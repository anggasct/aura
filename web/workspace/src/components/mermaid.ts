export type FlowchartDirection = 'TD' | 'TB' | 'BT' | 'LR' | 'RL';
export type FlowchartNodeShape = 'rect' | 'round' | 'diamond' | 'circle' | 'stadium';
export type EdgeStyle = 'solid' | 'dashed' | 'thick';

export interface FlowchartNode {
  id: string;
  label: string;
  shape: FlowchartNodeShape;
}

export interface FlowchartEdge {
  from: string;
  to: string;
  label?: string;
  style: EdgeStyle;
}

export interface FlowchartDiagram {
  kind: 'flowchart';
  direction: FlowchartDirection;
  nodes: FlowchartNode[];
  edges: FlowchartEdge[];
}

export interface SequenceParticipant {
  id: string;
  label: string;
}

export interface SequenceMessage {
  from: string;
  to: string;
  label: string;
  dashed: boolean;
}

export interface SequenceNote {
  afterMessageIndex: number;
  participants: string[];
  text: string;
}

export interface SequenceDiagram {
  kind: 'sequence';
  participants: SequenceParticipant[];
  messages: SequenceMessage[];
  notes: SequenceNote[];
}

export interface StateNode {
  id: string;
  label: string;
  isStart: boolean;
  isEnd: boolean;
}

export interface StateTransition {
  from: string;
  to: string;
  label?: string;
}

export interface StateDiagram {
  kind: 'state';
  nodes: StateNode[];
  transitions: StateTransition[];
}

export interface PieSlice {
  label: string;
  value: number;
}

export interface PieDiagram {
  kind: 'pie';
  title?: string;
  showData: boolean;
  slices: PieSlice[];
}

export type ParsedMermaidDiagram =
  | FlowchartDiagram
  | SequenceDiagram
  | StateDiagram
  | PieDiagram;

export type MermaidParseResult =
  | { ok: true; diagram: ParsedMermaidDiagram }
  | { ok: false; reason: string };

const MAX_LINES = 250;
const MAX_NODES = 80;
const MAX_EDGES = 160;

function unquote(raw: string): string {
  const trimmed = raw.trim();
  if (
    (trimmed.startsWith('"') && trimmed.endsWith('"')) ||
    (trimmed.startsWith("'") && trimmed.endsWith("'"))
  ) {
    return trimmed.slice(1, -1).trim();
  }
  return trimmed;
}

function parseNodeToken(token: string): FlowchartNode | null {
  const trimmed = token.trim();
  if (!trimmed) return null;

  const stadium = /^([A-Za-z0-9_.-]+)\(\[([^\]]+)\]\)$/.exec(trimmed);
  if (stadium) return { id: stadium[1], label: unquote(stadium[2]), shape: 'stadium' };

  const circle = /^([A-Za-z0-9_.-]+)\(\(([^)]+)\)\)$/.exec(trimmed);
  if (circle) return { id: circle[1], label: unquote(circle[2]), shape: 'circle' };

  const diamond = /^([A-Za-z0-9_.-]+)\{([^}]+)\}$/.exec(trimmed);
  if (diamond) return { id: diamond[1], label: unquote(diamond[2]), shape: 'diamond' };

  const round = /^([A-Za-z0-9_.-]+)\(([^)]+)\)$/.exec(trimmed);
  if (round) return { id: round[1], label: unquote(round[2]), shape: 'round' };

  const rect = /^([A-Za-z0-9_.-]+)\[([^\]]+)\]$/.exec(trimmed);
  if (rect) return { id: rect[1], label: unquote(rect[2]), shape: 'rect' };

  const bare = /^([A-Za-z0-9_.-]+)$/.exec(trimmed);
  if (bare) return { id: bare[1], label: bare[1], shape: 'rect' };

  return null;
}

function parseFlowchart(headerLine: string, bodyLines: string[]): MermaidParseResult {
  const dirMatch = /^(?:flowchart|graph)\s+(TD|TB|BT|LR|RL)\b/i.exec(headerLine);
  const direction = ((dirMatch?.[1] || 'TD').toUpperCase() as FlowchartDirection);
  const nodeMap = new Map<string, FlowchartNode>();
  const edges: FlowchartEdge[] = [];

  const upsertNode = (node: FlowchartNode) => {
    const existing = nodeMap.get(node.id);
    if (!existing) {
      if (nodeMap.size < MAX_NODES) nodeMap.set(node.id, node);
      return;
    }
    if (existing.label === existing.id && node.label !== node.id) {
      existing.label = node.label;
      existing.shape = node.shape;
    } else if (existing.shape === 'rect' && node.shape !== 'rect') {
      existing.shape = node.shape;
    }
  };

  for (const rawLine of bodyLines) {
    const line = rawLine.trim();
    if (!line || line.startsWith('%%')) continue;
    if (/^(?:subgraph\b|end\b|classDef\b|class\b|style\b|linkStyle\b|click\b|direction\b)/i.test(line)) {
      continue;
    }

    const statements = line.split(';').map((s) => s.trim()).filter(Boolean);
    for (const stmt of statements) {
      const labeledEdge = /^(.+?)\s*(-->|-\.->|==>)\s*\|([^|]+)\|\s*(.+)$/.exec(stmt);
      const inlineLabelEdge = /^(.+?)\s*--\s+([^->=]+?)\s+(-->|==>)\s*(.+)$/.exec(stmt);
      const plainEdge = /^(.+?)\s*(-->|-\.->|==>|---)\s*(.+)$/.exec(stmt);

      if (labeledEdge || inlineLabelEdge || plainEdge) {
        let lhs = '';
        let op = '-->';
        let label: string | undefined;
        let rhs = '';
        if (labeledEdge) {
          lhs = labeledEdge[1];
          op = labeledEdge[2];
          label = unquote(labeledEdge[3]);
          rhs = labeledEdge[4];
        } else if (inlineLabelEdge) {
          lhs = inlineLabelEdge[1];
          label = unquote(inlineLabelEdge[2]);
          op = inlineLabelEdge[3];
          rhs = inlineLabelEdge[4];
        } else if (plainEdge) {
          lhs = plainEdge[1];
          op = plainEdge[2];
          rhs = plainEdge[3];
        }

        const fromNode = parseNodeToken(lhs);
        const toNode = parseNodeToken(rhs);
        if (fromNode && toNode && edges.length < MAX_EDGES) {
          upsertNode(fromNode);
          upsertNode(toNode);
          const style: EdgeStyle = op === '-.->' ? 'dashed' : op === '==>' ? 'thick' : 'solid';
          edges.push({ from: fromNode.id, to: toNode.id, label, style });
          continue;
        }
      }

      const standalone = parseNodeToken(stmt);
      if (standalone) {
        upsertNode(standalone);
      }
    }
  }

  const nodes = Array.from(nodeMap.values());
  if (nodes.length === 0) {
    return { ok: false, reason: 'No flowchart nodes found' };
  }

  return { ok: true, diagram: { kind: 'flowchart', direction, nodes, edges } };
}

function parseSequence(bodyLines: string[]): MermaidParseResult {
  const participants: SequenceParticipant[] = [];
  const participantSet = new Set<string>();
  const messages: SequenceMessage[] = [];
  const notes: SequenceNote[] = [];

  const ensureParticipant = (id: string, label?: string) => {
    const cleanId = id.trim();
    if (!cleanId) return;
    if (!participantSet.has(cleanId)) {
      if (participants.length >= MAX_NODES) return;
      participantSet.add(cleanId);
      participants.push({ id: cleanId, label: (label || cleanId).trim() });
    } else if (label) {
      const existing = participants.find((p) => p.id === cleanId);
      if (existing && existing.label === existing.id) {
        existing.label = label.trim();
      }
    }
  };

  for (const rawLine of bodyLines) {
    const line = rawLine.trim();
    if (!line || line.startsWith('%%')) continue;
    if (/^(?:autonumber|activate\b|deactivate\b|loop\b|alt\b|else\b|opt\b|par\b|and\b|end\b|rect\b|title\b)/i.test(line)) {
      continue;
    }

    const partDecl = /^(?:participant|actor)\s+([A-Za-z0-9_.-]+)(?:\s+as\s+(.+))?$/i.exec(line);
    if (partDecl) {
      ensureParticipant(partDecl[1], partDecl[2] ? unquote(partDecl[2]) : partDecl[1]);
      continue;
    }

    const noteDecl = /^Note\s+(?:over|left of|right of)\s+([^:]+):\s*(.+)$/i.exec(line);
    if (noteDecl) {
      const targets = noteDecl[1].split(',').map((s) => s.trim()).filter(Boolean);
      targets.forEach((t) => ensureParticipant(t));
      notes.push({
        afterMessageIndex: messages.length - 1,
        participants: targets,
        text: noteDecl[2].trim(),
      });
      continue;
    }

    const msgMatch = /^([A-Za-z0-9_.-]+)\s*(-->>|->>|-->|->|--x|-x)\s*([A-Za-z0-9_.-]+)\s*:\s*(.*)$/.exec(line);
    if (msgMatch && messages.length < MAX_EDGES) {
      const from = msgMatch[1];
      const arrow = msgMatch[2];
      const to = msgMatch[3];
      const label = msgMatch[4].trim();
      ensureParticipant(from);
      ensureParticipant(to);
      messages.push({ from, to, label, dashed: arrow.startsWith('--') });
    }
  }

  if (participants.length === 0 || messages.length === 0) {
    return { ok: false, reason: 'No sequence messages found' };
  }

  return { ok: true, diagram: { kind: 'sequence', participants, messages, notes } };
}

function parseState(bodyLines: string[]): MermaidParseResult {
  const nodeMap = new Map<string, StateNode>();
  const transitions: StateTransition[] = [];

  const ensureState = (rawId: string, isStartEndpoint: boolean): string => {
    if (rawId === '[*]') {
      const id = isStartEndpoint ? '__start__' : '__end__';
      if (!nodeMap.has(id)) {
        nodeMap.set(id, { id, label: '', isStart: isStartEndpoint, isEnd: !isStartEndpoint });
      }
      return id;
    }
    const clean = rawId.trim();
    if (!nodeMap.has(clean) && nodeMap.size < MAX_NODES) {
      nodeMap.set(clean, { id: clean, label: clean, isStart: false, isEnd: false });
    }
    return clean;
  };

  for (const rawLine of bodyLines) {
    const line = rawLine.trim();
    if (!line || line.startsWith('%%')) continue;
    if (/^(?:direction\b|note\b|end note\b|classDef\b|class\b)/i.test(line)) continue;

    const aliasDecl = /^state\s+"([^"]+)"\s+as\s+([A-Za-z0-9_.-]+)$/i.exec(line);
    if (aliasDecl) {
      nodeMap.set(aliasDecl[2], {
        id: aliasDecl[2],
        label: aliasDecl[1],
        isStart: false,
        isEnd: false,
      });
      continue;
    }

    const trans = /^(\[\*\]|[A-Za-z0-9_.-]+)\s*-->\s*(\[\*\]|[A-Za-z0-9_.-]+)(?:\s*:\s*(.+))?$/.exec(line);
    if (trans && transitions.length < MAX_EDGES) {
      const from = ensureState(trans[1], true);
      const to = ensureState(trans[2], false);
      transitions.push({ from, to, label: trans[3]?.trim() || undefined });
    }
  }

  const nodes = Array.from(nodeMap.values());
  if (nodes.length === 0 || transitions.length === 0) {
    return { ok: false, reason: 'No state transitions found' };
  }

  return { ok: true, diagram: { kind: 'state', nodes, transitions } };
}

function parsePie(headerLine: string, bodyLines: string[]): MermaidParseResult {
  const showData = /\bshowData\b/i.test(headerLine);
  let title: string | undefined;
  const headerTitle = /\btitle\s+(.+)$/i.exec(headerLine);
  if (headerTitle) title = headerTitle[1].trim();

  const slices: PieSlice[] = [];
  for (const rawLine of bodyLines) {
    const line = rawLine.trim();
    if (!line || line.startsWith('%%')) continue;
    const titleMatch = /^title\s+(.+)$/i.exec(line);
    if (titleMatch) {
      title = titleMatch[1].trim();
      continue;
    }
    const sliceMatch = /^"([^"]+)"\s*:\s*([0-9]+(?:\.[0-9]+)?)$/.exec(line);
    if (sliceMatch && slices.length < 24) {
      const value = Number(sliceMatch[2]);
      if (Number.isFinite(value) && value > 0) {
        slices.push({ label: sliceMatch[1].trim(), value });
      }
    }
  }

  if (slices.length === 0) {
    return { ok: false, reason: 'No pie slices found' };
  }

  return { ok: true, diagram: { kind: 'pie', title, showData, slices } };
}

export function parseMermaidDiagram(source: string): MermaidParseResult {
  const rawLines = source.replace(/\r\n/g, '\n').split('\n');
  if (rawLines.length > MAX_LINES) {
    return { ok: false, reason: 'Diagram exceeds line limit' };
  }

  let headerIdx = -1;
  for (let i = 0; i < rawLines.length; i += 1) {
    const trimmed = rawLines[i].trim();
    if (!trimmed || trimmed.startsWith('%%')) continue;
    headerIdx = i;
    break;
  }

  if (headerIdx < 0) {
    return { ok: false, reason: 'Empty diagram' };
  }

  const header = rawLines[headerIdx].trim();
  const body = rawLines.slice(headerIdx + 1);

  if (/^(?:flowchart|graph)\b/i.test(header)) {
    return parseFlowchart(header, body);
  }
  if (/^sequenceDiagram\b/i.test(header)) {
    return parseSequence(body);
  }
  if (/^stateDiagram(?:-v2)?\b/i.test(header)) {
    return parseState(body);
  }
  if (/^pie\b/i.test(header)) {
    return parsePie(header, body);
  }

  return { ok: false, reason: 'Unsupported diagram type' };
}

export function mermaidKindLabel(diagram: ParsedMermaidDiagram): string {
  switch (diagram.kind) {
    case 'flowchart':
      return 'Flowchart';
    case 'sequence':
      return 'Sequence Diagram';
    case 'state':
      return 'State Diagram';
    case 'pie':
      return 'Pie Chart';
  }
}
