import { memo, useEffect, useId, useMemo, useRef, useState } from 'react';
import { CodeIcon, CopyIcon } from './Icons';
import { copyTextSafely } from './markdownPreprocess';
import {
  mermaidKindLabel,
  parseMermaidDiagram,
  type FlowchartDiagram,
  type PieDiagram,
  type SequenceDiagram,
  type StateDiagram,
} from './mermaid';

interface PositionedBox {
  id: string;
  label: string;
  shape: 'rect' | 'round' | 'diamond' | 'circle' | 'stadium' | 'start' | 'end';
  x: number;
  y: number;
  w: number;
  h: number;
}

function assignLayers(nodeIds: string[], edges: Array<{ from: string; to: string }>): Map<string, number> {
  const layers = new Map<string, number>();
  for (const id of nodeIds) layers.set(id, 0);
  const inDegree = new Map<string, number>();
  for (const id of nodeIds) inDegree.set(id, 0);
  for (const e of edges) {
    if (e.from !== e.to && inDegree.has(e.to)) {
      inDegree.set(e.to, (inDegree.get(e.to) || 0) + 1);
    }
  }
  const queue = nodeIds.filter((id) => (inDegree.get(id) || 0) === 0);
  const visited = new Set<string>();
  const order: string[] = [];

  while (queue.length > 0) {
    const curr = queue.shift();
    if (!curr || visited.has(curr)) continue;
    visited.add(curr);
    order.push(curr);
    for (const e of edges) {
      if (e.from !== curr || e.to === curr) continue;
      const nextLayer = (layers.get(curr) || 0) + 1;
      if (nextLayer > (layers.get(e.to) || 0)) {
        layers.set(e.to, nextLayer);
      }
      const deg = (inDegree.get(e.to) || 1) - 1;
      inDegree.set(e.to, deg);
      if (deg <= 0) queue.push(e.to);
    }
  }

  for (const id of nodeIds) {
    if (!visited.has(id)) order.push(id);
  }
  for (let pass = 0; pass < 2; pass += 1) {
    for (const e of edges) {
      if (e.from === e.to) continue;
      const fromIdx = order.indexOf(e.from);
      const toIdx = order.indexOf(e.to);
      if (fromIdx < toIdx) {
        const candidate = (layers.get(e.from) || 0) + 1;
        if (candidate > (layers.get(e.to) || 0)) {
          layers.set(e.to, candidate);
        }
      }
    }
  }
  return layers;
}

function FlowchartSvg({
  diagram,
  markerId,
}: {
  diagram: FlowchartDiagram;
  markerId: string;
}) {
  const isHorizontal = diagram.direction === 'LR' || diagram.direction === 'RL';
  const reversed = diagram.direction === 'BT' || diagram.direction === 'RL';

  const layout = useMemo(() => {
    const layers = assignLayers(
      diagram.nodes.map((n) => n.id),
      diagram.edges,
    );
    const maxLayer = Math.max(0, ...Array.from(layers.values()));
    const groups = new Map<number, typeof diagram.nodes>();
    for (const node of diagram.nodes) {
      const rawL = layers.get(node.id) || 0;
      const l = reversed ? maxLayer - rawL : rawL;
      const list = groups.get(l) || [];
      list.push(node);
      groups.set(l, list);
    }

    const padX = 28;
    const padY = 24;
    const gapMain = isHorizontal ? 66 : 54;
    const gapCross = 26;
    const boxes = new Map<string, PositionedBox>();

    const layerKeys = Array.from(groups.keys()).sort((a, b) => a - b);
    const layerSizes = layerKeys.map((l) => {
      const members = groups.get(l) || [];
      const dims = members.map((m) => {
        const textW = Math.min(200, Math.max(82, m.label.length * 7.6 + 28));
        const w = m.shape === 'diamond' ? textW + 24 : m.shape === 'circle' ? Math.max(54, textW * 0.72) : textW;
        const h = m.shape === 'diamond' ? 52 : m.shape === 'circle' ? Math.max(54, w) : 40;
        return { node: m, w, h };
      });
      const maxMain = Math.max(...dims.map((d) => (isHorizontal ? d.w : d.h)));
      const totalCross =
        dims.reduce((sum, d) => sum + (isHorizontal ? d.h : d.w), 0) +
        Math.max(0, dims.length - 1) * gapCross;
      return { l, dims, maxMain, totalCross };
    });

    const maxCross = Math.max(120, ...layerSizes.map((s) => s.totalCross));
    let cursorMain = isHorizontal ? padX : padY;

    for (const layer of layerSizes) {
      let cursorCross = (isHorizontal ? padY : padX) + (maxCross - layer.totalCross) / 2;
      for (const item of layer.dims) {
        const x = isHorizontal
          ? cursorMain + (layer.maxMain - item.w) / 2
          : cursorCross;
        const y = isHorizontal
          ? cursorCross
          : cursorMain + (layer.maxMain - item.h) / 2;
        boxes.set(item.node.id, {
          id: item.node.id,
          label: item.node.label,
          shape: item.node.shape,
          x,
          y,
          w: item.w,
          h: item.h,
        });
        cursorCross += (isHorizontal ? item.h : item.w) + gapCross;
      }
      cursorMain += layer.maxMain + gapMain;
    }

    const width = isHorizontal ? cursorMain - gapMain + padX : maxCross + padX * 2;
    const height = isHorizontal ? maxCross + padY * 2 : cursorMain - gapMain + padY;
    return { boxes, width: Math.max(240, width), height: Math.max(110, height) };
  }, [diagram, isHorizontal, reversed]);

  return (
    <svg
      className="mermaid-svg"
      viewBox={`0 0 ${layout.width} ${layout.height}`}
      width={layout.width}
      height={layout.height}
      role="img"
      aria-label="Flowchart diagram"
    >
      <defs>
        <marker
          id={markerId}
          viewBox="0 0 10 10"
          refX="8.5"
          refY="5"
          markerWidth="7"
          markerHeight="7"
          orient="auto-start-reverse"
        >
          <path d="M 0 1.5 L 9 5 L 0 8.5 z" fill="var(--ink-secondary)" />
        </marker>
      </defs>

      {diagram.edges.map((edge, idx) => {
        const from = layout.boxes.get(edge.from);
        const to = layout.boxes.get(edge.to);
        if (!from || !to) return null;

        let x1 = from.x + from.w / 2;
        let y1 = from.y + from.h;
        let x2 = to.x + to.w / 2;
        let y2 = to.y;

        if (isHorizontal) {
          const forward = to.x >= from.x;
          x1 = forward ? from.x + from.w : from.x;
          y1 = from.y + from.h / 2;
          x2 = forward ? to.x : to.x + to.w;
          y2 = to.y + to.h / 2;
        } else if (to.y < from.y) {
          y1 = from.y;
          y2 = to.y + to.h;
        }

        const mx = (x1 + x2) / 2;
        const my = (y1 + y2) / 2;
        const d = isHorizontal
          ? `M ${x1} ${y1} C ${mx} ${y1}, ${mx} ${y2}, ${x2} ${y2}`
          : `M ${x1} ${y1} C ${x1} ${my}, ${x2} ${my}, ${x2} ${y2}`;

        return (
          <g key={`e-${idx}`}>
            <path
              d={d}
              fill="none"
              stroke="var(--ink-secondary)"
              strokeWidth={edge.style === 'thick' ? 2.4 : 1.5}
              strokeDasharray={edge.style === 'dashed' ? '5 4' : undefined}
              markerEnd={`url(#${markerId})`}
            />
            {edge.label && (
              <g>
                <rect
                  x={mx - Math.min(72, edge.label.length * 3.6 + 8)}
                  y={my - 10}
                  width={Math.min(144, edge.label.length * 7.2 + 16)}
                  height={20}
                  rx={5}
                  fill="var(--bg-surface)"
                  stroke="var(--border-subtle)"
                  strokeWidth={1}
                />
                <text
                  x={mx}
                  y={my + 4}
                  textAnchor="middle"
                  className="mermaid-edge-label"
                >
                  {edge.label}
                </text>
              </g>
            )}
          </g>
        );
      })}

      {Array.from(layout.boxes.values()).map((box) => {
        const cx = box.x + box.w / 2;
        const cy = box.y + box.h / 2;
        return (
          <g key={box.id}>
            {box.shape === 'diamond' ? (
              <polygon
                points={`${cx},${box.y} ${box.x + box.w},${cy} ${cx},${box.y + box.h} ${box.x},${cy}`}
                fill="var(--bg-elevated)"
                stroke="var(--border-strong)"
                strokeWidth={1.4}
              />
            ) : box.shape === 'circle' ? (
              <circle
                cx={cx}
                cy={cy}
                r={Math.min(box.w, box.h) / 2}
                fill="var(--bg-elevated)"
                stroke="var(--border-strong)"
                strokeWidth={1.4}
              />
            ) : (
              <rect
                x={box.x}
                y={box.y}
                width={box.w}
                height={box.h}
                rx={box.shape === 'stadium' ? box.h / 2 : box.shape === 'round' ? 12 : 6}
                fill="var(--bg-elevated)"
                stroke="var(--border-strong)"
                strokeWidth={1.4}
              />
            )}
            <text x={cx} y={cy + 4} textAnchor="middle" className="mermaid-node-label">
              {box.label}
            </text>
          </g>
        );
      })}
    </svg>
  );
}

function SequenceSvg({
  diagram,
  markerId,
}: {
  diagram: SequenceDiagram;
  markerId: string;
}) {
  const colSpacing = 152;
  const padX = 36;
  const topBoxH = 34;
  const rowH = 44;
  const width = Math.max(280, padX * 2 + (diagram.participants.length - 1) * colSpacing + 116);
  const msgAreaTop = topBoxH + 34;
  const totalRows = diagram.messages.length + diagram.notes.length;
  const height = msgAreaTop + Math.max(1, totalRows) * rowH + 34;

  const participantX = new Map<string, number>();
  diagram.participants.forEach((p, idx) => {
    participantX.set(p.id, padX + 58 + idx * colSpacing);
  });

  let currentY = msgAreaTop;
  const items: Array<
    | { kind: 'msg'; y: number; msg: SequenceDiagram['messages'][number] }
    | { kind: 'note'; y: number; note: SequenceDiagram['notes'][number] }
  > = [];

  diagram.notes
    .filter((n) => n.afterMessageIndex < 0)
    .forEach((note) => {
      items.push({ kind: 'note', y: currentY, note });
      currentY += rowH;
    });

  diagram.messages.forEach((msg, idx) => {
    items.push({ kind: 'msg', y: currentY, msg });
    currentY += rowH;
    diagram.notes
      .filter((n) => n.afterMessageIndex === idx)
      .forEach((note) => {
        items.push({ kind: 'note', y: currentY, note });
        currentY += rowH;
      });
  });

  return (
    <svg
      className="mermaid-svg"
      viewBox={`0 0 ${width} ${height}`}
      width={width}
      height={height}
      role="img"
      aria-label="Sequence diagram"
    >
      <defs>
        <marker
          id={markerId}
          viewBox="0 0 10 10"
          refX="8.5"
          refY="5"
          markerWidth="7"
          markerHeight="7"
          orient="auto-start-reverse"
        >
          <path d="M 0 1.5 L 9 5 L 0 8.5 z" fill="var(--ink-secondary)" />
        </marker>
      </defs>

      {diagram.participants.map((p) => {
        const cx = participantX.get(p.id) || padX;
        const boxW = Math.min(132, Math.max(76, p.label.length * 7.4 + 24));
        return (
          <g key={p.id}>
            <line
              x1={cx}
              y1={14 + topBoxH}
              x2={cx}
              y2={height - 16}
              stroke="var(--border-subtle)"
              strokeDasharray="4 4"
              strokeWidth={1.2}
            />
            <rect
              x={cx - boxW / 2}
              y={14}
              width={boxW}
              height={topBoxH}
              rx={7}
              fill="var(--bg-elevated)"
              stroke="var(--border-strong)"
              strokeWidth={1.3}
            />
            <text x={cx} y={35} textAnchor="middle" className="mermaid-node-label">
              {p.label}
            </text>
          </g>
        );
      })}

      {items.map((entry, idx) => {
        if (entry.kind === 'note') {
          const xs = entry.note.participants
            .map((id) => participantX.get(id))
            .filter((x): x is number => x !== undefined);
          const minX = xs.length > 0 ? Math.min(...xs) : padX + 58;
          const maxX = xs.length > 0 ? Math.max(...xs) : padX + 58;
          const noteW = Math.max(maxX - minX + 90, entry.note.text.length * 6.8 + 24);
          const cx = (minX + maxX) / 2;
          return (
            <g key={`note-${idx}`}>
              <rect
                x={cx - noteW / 2}
                y={entry.y - 14}
                width={noteW}
                height={26}
                rx={6}
                fill="var(--bg-subtle)"
                stroke="var(--border-subtle)"
                strokeWidth={1}
              />
              <text x={cx} y={entry.y + 3} textAnchor="middle" className="mermaid-edge-label">
                {entry.note.text}
              </text>
            </g>
          );
        }

        const x1 = participantX.get(entry.msg.from) || padX;
        const x2 = participantX.get(entry.msg.to) || padX;
        if (x1 === x2) {
          const loopD = `M ${x1} ${entry.y - 8} H ${x1 + 42} V ${entry.y + 12} H ${x1}`;
          return (
            <g key={`msg-${idx}`}>
              <path
                d={loopD}
                fill="none"
                stroke="var(--ink-secondary)"
                strokeWidth={1.5}
                strokeDasharray={entry.msg.dashed ? '5 4' : undefined}
                markerEnd={`url(#${markerId})`}
              />
              <text x={x1 + 48} y={entry.y + 5} textAnchor="start" className="mermaid-edge-label">
                {entry.msg.label}
              </text>
            </g>
          );
        }
        const midX = (x1 + x2) / 2;
        return (
          <g key={`msg-${idx}`}>
            <line
              x1={x1}
              y1={entry.y}
              x2={x2}
              y2={entry.y}
              stroke="var(--ink-secondary)"
              strokeWidth={1.5}
              strokeDasharray={entry.msg.dashed ? '5 4' : undefined}
              markerEnd={`url(#${markerId})`}
            />
            {entry.msg.label && (
              <text x={midX} y={entry.y - 7} textAnchor="middle" className="mermaid-edge-label">
                {entry.msg.label}
              </text>
            )}
          </g>
        );
      })}
    </svg>
  );
}

function StateSvg({
  diagram,
  markerId,
}: {
  diagram: StateDiagram;
  markerId: string;
}) {
  const flowEquivalent: FlowchartDiagram = useMemo(
    () => ({
      kind: 'flowchart',
      direction: 'TD',
      nodes: diagram.nodes.map((n) => ({
        id: n.id,
        label: n.isStart ? 'Start' : n.isEnd ? 'End' : n.label,
        shape: n.isStart || n.isEnd ? 'circle' : 'round',
      })),
      edges: diagram.transitions.map((t) => ({
        from: t.from,
        to: t.to,
        label: t.label,
        style: 'solid',
      })),
    }),
    [diagram],
  );
  return <FlowchartSvg diagram={flowEquivalent} markerId={markerId} />;
}

const PIE_PALETTE = [
  'var(--proj-cobalt)',
  'var(--proj-emerald)',
  'var(--proj-amber)',
  'var(--proj-violet)',
  'var(--proj-rose)',
  'var(--proj-slate)',
];

function PieSvg({ diagram }: { diagram: PieDiagram }) {
  const total = diagram.slices.reduce((sum, s) => sum + s.value, 0) || 1;
  const radius = 64;
  const cx = 92;
  const cy = diagram.title ? 104 : 84;
  const legendX = 186;
  const height = Math.max(cy + radius + 24, (diagram.title ? 46 : 24) + diagram.slices.length * 24 + 16);
  const width = 410;

  let startAngle = -Math.PI / 2;
  const arcs = diagram.slices.map((slice, idx) => {
    const fraction = slice.value / total;
    const sweep = fraction * Math.PI * 2;
    const endAngle = startAngle + sweep;
    const x1 = cx + radius * Math.cos(startAngle);
    const y1 = cy + radius * Math.sin(startAngle);
    const x2 = cx + radius * Math.cos(endAngle);
    const y2 = cy + radius * Math.sin(endAngle);
    const largeArc = sweep > Math.PI ? 1 : 0;
    const d =
      diagram.slices.length === 1
        ? `M ${cx} ${cy - radius} A ${radius} ${radius} 0 1 1 ${cx - 0.01} ${cy - radius} Z`
        : `M ${cx} ${cy} L ${x1} ${y1} A ${radius} ${radius} 0 ${largeArc} 1 ${x2} ${y2} Z`;
    startAngle = endAngle;
    return {
      d,
      color: PIE_PALETTE[idx % PIE_PALETTE.length],
      pct: Math.round(fraction * 100),
      slice,
    };
  });

  return (
    <svg
      className="mermaid-svg"
      viewBox={`0 0 ${width} ${height}`}
      width={width}
      height={height}
      role="img"
      aria-label={diagram.title || 'Pie chart'}
    >
      {diagram.title && (
        <text x={20} y={24} className="mermaid-title">
          {diagram.title}
        </text>
      )}
      {arcs.map((arc, idx) => (
        <path
          key={`slice-${idx}`}
          d={arc.d}
          fill={arc.color}
          fillOpacity={0.82}
          stroke="var(--bg-surface)"
          strokeWidth={1.5}
        />
      ))}
      {arcs.map((arc, idx) => {
        const ly = (diagram.title ? 48 : 28) + idx * 24;
        const suffix = diagram.showData ? `${arc.slice.value} (${arc.pct}%)` : `${arc.pct}%`;
        return (
          <g key={`leg-${idx}`}>
            <rect x={legendX} y={ly - 9} width={11} height={11} rx={3} fill={arc.color} fillOpacity={0.82} />
            <text x={legendX + 18} y={ly + 1} className="mermaid-edge-label">
              {`${arc.slice.label} · ${suffix}`}
            </text>
          </g>
        );
      })}
    </svg>
  );
}

export const MermaidDiagram = memo(function MermaidDiagram({
  code,
  deferred = false,
}: {
  code: string;
  deferred?: boolean;
}) {
  const [showSource, setShowSource] = useState(false);
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const markerId = useId().replace(/:/g, '');

  useEffect(() => {
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  const parsed = useMemo(() => {
    if (deferred) return { ok: false as const, reason: 'Streaming diagram...' };
    return parseMermaidDiagram(code);
  }, [code, deferred]);

  const handleCopy = () => {
    void copyTextSafely(code).then((ok) => {
      if (!ok) return;
      setCopied(true);
      if (timerRef.current) clearTimeout(timerRef.current);
      timerRef.current = setTimeout(() => setCopied(false), 1500);
    });
  };

  const title = parsed.ok ? mermaidKindLabel(parsed.diagram) : 'Mermaid';

  return (
    <div className="mermaid-card" data-testid="mermaid-card">
      <div className="code-block-header">
        <span className="mono">{title}</span>
        <div className="code-block-actions">
          {parsed.ok && (
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              style={{ minHeight: 24 }}
              onClick={() => setShowSource((v) => !v)}
            >
              <CodeIcon size={12} />
              <span>{showSource ? 'Diagram' : 'Source'}</span>
            </button>
          )}
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            style={{ minHeight: 24 }}
            onClick={handleCopy}
          >
            <CopyIcon size={12} />
            <span>{copied ? 'Copied' : 'Copy'}</span>
          </button>
        </div>
      </div>

      {!parsed.ok || showSource ? (
        <pre className="mermaid-source-pre">
          <code>{code}</code>
        </pre>
      ) : (
        <div className="mermaid-viewport" data-testid="mermaid-svg-viewport">
          {parsed.diagram.kind === 'flowchart' && (
            <FlowchartSvg diagram={parsed.diagram} markerId={`arr-${markerId}`} />
          )}
          {parsed.diagram.kind === 'sequence' && (
            <SequenceSvg diagram={parsed.diagram} markerId={`arr-${markerId}`} />
          )}
          {parsed.diagram.kind === 'state' && (
            <StateSvg diagram={parsed.diagram} markerId={`arr-${markerId}`} />
          )}
          {parsed.diagram.kind === 'pie' && <PieSvg diagram={parsed.diagram} />}
        </div>
      )}
    </div>
  );
});
