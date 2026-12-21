import { useMemo, useState } from 'react';
import type { A2UIBlueprint, A2UINode, CanvasInteractResponse, CanvasPanel } from '../../api/types';
import { MarkdownRenderer } from '../../components/MarkdownRenderer';

interface A2UIRendererProps {
  panel: CanvasPanel;
  blueprint: A2UIBlueprint;
  onInteract: (
    panel: CanvasPanel,
    actionId: string,
    payload: Record<string, unknown>,
    operationId?: string,
  ) => Promise<CanvasInteractResponse>;
}

function A2UIChart({ node }: { node: A2UINode }) {
  const series = node.series?.[0];
  const points = series?.points || [];
  if (points.length === 0) {
    return <p className="field-hint">No chart data available.</p>;
  }
  const maxVal = Math.max(1, ...points.map((p) => Math.abs(p.value)));

  if (node.chart_type === 'line') {
    const width = 320;
    const height = 140;
    const stepX = points.length > 1 ? (width - 24) / (points.length - 1) : 0;
    const coords = points
      .map((p, i) => `${12 + i * stepX},${height - 16 - (Math.max(0, p.value) / maxVal) * (height - 32)}`)
      .join(' ');
    return (
      <figure style={{ margin: 0 }}>
        {node.title && <figcaption style={{ fontWeight: 600, fontSize: 13, marginBottom: 4 }}>{node.title}</figcaption>}
        <svg viewBox={`0 0 ${width} ${height}`} width="100%" height={140} role="img" aria-label={node.title || 'Line chart'}>
          <polyline fill="none" stroke="var(--accent-bg)" strokeWidth="2.5" points={coords} />
          {points.map((p, i) => {
            const cx = 12 + i * stepX;
            const cy = height - 16 - (Math.max(0, p.value) / maxVal) * (height - 32);
            return <circle key={p.label} cx={cx} cy={cy} r="3.5" fill="var(--accent-bg)" />;
          })}
        </svg>
      </figure>
    );
  }

  return (
    <figure style={{ margin: 0 }}>
      {node.title && <figcaption style={{ fontWeight: 600, fontSize: 13, marginBottom: 6 }}>{node.title}</figcaption>}
      <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }} role="img" aria-label={node.title || 'Bar chart'}>
        {points.map((p) => (
          <div key={p.label} style={{ display: 'grid', gridTemplateColumns: '96px 1fr 56px', alignItems: 'center', gap: 8 }}>
            <span style={{ fontSize: 12, color: 'var(--ink-secondary)' }}>{p.label}</span>
            <div style={{ height: 10, borderRadius: 999, background: 'var(--bg-subtle)', overflow: 'hidden' }}>
              <div
                style={{
                  height: '100%',
                  width: `${Math.min(100, Math.max(2, (Math.abs(p.value) / maxVal) * 100))}%`,
                  background: 'var(--accent-bg)',
                  borderRadius: 999,
                }}
              />
            </div>
            <span className="mono" style={{ fontSize: 12, textAlign: 'right' }}>
              {p.value}
            </span>
          </div>
        ))}
      </div>
    </figure>
  );
}

function A2UITable({ node }: { node: A2UINode }) {
  const [filter, setFilter] = useState('');
  const [sortCol, setSortCol] = useState<number | null>(null);
  const [sortAsc, setSortAsc] = useState(true);
  const headers = node.headers || [];
  const rows = node.rows || [];

  const visibleRows = useMemo(() => {
    const q = filter.trim().toLowerCase();
    let filtered = q ? rows.filter((r) => r.some((cell) => cell.toLowerCase().includes(q))) : rows;
    if (sortCol !== null) {
      filtered = [...filtered].sort((a, b) => {
        const av = a[sortCol] || '';
        const bv = b[sortCol] || '';
        return sortAsc ? av.localeCompare(bv) : bv.localeCompare(av);
      });
    }
    return filtered;
  }, [rows, filter, sortCol, sortAsc]);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
      {node.filterable && (
        <input
          className="input input-sm"
          aria-label={node.caption ? `Filter ${node.caption}` : 'Filter table'}
          placeholder="Filter rows..."
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        />
      )}
      <div className="table-wrap">
        <table className="table">
          {node.caption && <caption style={{ textAlign: 'left', padding: 8, fontWeight: 600 }}>{node.caption}</caption>}
          <thead>
            <tr>
              {headers.map((h, i) => (
                <th key={h}>
                  {node.sortable ? (
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      style={{ minHeight: 24, padding: '0 4px' }}
                      onClick={() => {
                        if (sortCol === i) setSortAsc((a) => !a);
                        else {
                          setSortCol(i);
                          setSortAsc(true);
                        }
                      }}
                    >
                      {h}
                    </button>
                  ) : (
                    h
                  )}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {visibleRows.map((row, idx) => (
              <tr key={idx}>
                {row.map((cell, ci) => (
                  <td key={ci}>{cell}</td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

function A2UIForm({
  node,
  onSubmit,
  busy,
}: {
  node: A2UINode;
  onSubmit: (actionId: string, values: Record<string, unknown>, operationId?: string) => Promise<void>;
  busy: boolean;
}) {
  const initialValues = useMemo(() => {
    const out: Record<string, unknown> = {};
    for (const child of node.children || []) {
      if (child.type === 'input' && child.name) {
        out[child.name] = child.default_value ?? (child.input_kind === 'toggle' ? false : '');
      }
    }
    return out;
  }, [node.children]);

  const [values, setValues] = useState<Record<string, unknown>>(initialValues);

  return (
    <form
      style={{ display: 'flex', flexDirection: 'column', gap: 10 }}
      onSubmit={(e) => {
        e.preventDefault();
        if (!node.action_id) return;
        void onSubmit(node.action_id, values, node.operation_id);
      }}
    >
      {node.title && <strong style={{ fontSize: 13.5 }}>{node.title}</strong>}
      {(node.children || []).map((child, idx) => {
        if (child.type !== 'input' || !child.name) return null;
        const fieldName = child.name;
        const val = values[fieldName];
        const fieldId = `a2ui-${node.id || 'form'}-${fieldName}-${idx}`;

        if (child.input_kind === 'toggle') {
          return (
            <div key={fieldId} className="toggle-row">
              <label htmlFor={fieldId} className="field-label">
                {child.label || fieldName}
              </label>
              <button
                id={fieldId}
                type="button"
                role="switch"
                aria-checked={Boolean(val)}
                className="switch"
                onClick={() => setValues((prev) => ({ ...prev, [fieldName]: !Boolean(prev[fieldName]) }))}
              >
                <span className="switch-thumb" />
              </button>
            </div>
          );
        }

        if (child.input_kind === 'select') {
          return (
            <div key={fieldId} className="field">
              <label htmlFor={fieldId} className="field-label">
                {child.label || fieldName}
              </label>
              <select
                id={fieldId}
                className="select select-sm"
                value={String(val ?? '')}
                required={child.required}
                onChange={(e) => setValues((prev) => ({ ...prev, [fieldName]: e.target.value }))}
              >
                <option value="">Select...</option>
                {(child.options || []).map((opt) => (
                  <option key={opt.value} value={opt.value}>
                    {opt.label}
                  </option>
                ))}
              </select>
            </div>
          );
        }

        return (
          <div key={fieldId} className="field">
            <label htmlFor={fieldId} className="field-label">
              {child.label || fieldName}
            </label>
            <input
              id={fieldId}
              className="input input-sm"
              type={
                child.input_kind === 'number'
                  ? 'number'
                  : child.input_kind === 'date'
                    ? 'date'
                    : child.input_kind === 'slider'
                      ? 'range'
                      : 'text'
              }
              min={child.min}
              max={child.max}
              step={child.step}
              required={child.required}
              placeholder={child.placeholder}
              value={String(val ?? '')}
              onChange={(e) => {
                const raw = e.target.value;
                const parsed =
                  child.input_kind === 'number' || child.input_kind === 'slider'
                    ? raw === ''
                      ? ''
                      : Number(raw)
                    : raw;
                setValues((prev) => ({ ...prev, [fieldName]: parsed }));
              }}
            />
          </div>
        );
      })}
      <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
        <button type="submit" className="btn btn-primary btn-sm" disabled={busy}>
          {node.submit_label || 'Submit'}
        </button>
      </div>
    </form>
  );
}

export function A2UIRenderer({ panel, blueprint, onInteract }: A2UIRendererProps) {
  const [busy, setBusy] = useState(false);
  const [statusMsg, setStatusMsg] = useState<string | null>(null);

  const handleAction = async (actionId: string, payload: Record<string, unknown>, operationId?: string) => {
    setBusy(true);
    setStatusMsg(null);
    try {
      const res = await onInteract(panel, actionId, payload, operationId);
      if (res.unlock_required) {
        setStatusMsg('Routed to Trusted Operator Confirmation');
      } else {
        setStatusMsg(`Action "${actionId}" completed`);
      }
    } catch (err) {
      setStatusMsg(err instanceof Error ? err.message : 'Interaction failed');
    } finally {
      setBusy(false);
    }
  };

  const renderNode = (node: A2UINode, key: string) => {
    switch (node.type) {
      case 'container': {
        const isHorizontal = (node.direction || '').toLowerCase() === 'horizontal';
        return (
          <div key={key} style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
            {node.title && <strong style={{ fontSize: 14 }}>{node.title}</strong>}
            <div
              data-a2ui-direction={isHorizontal ? 'horizontal' : 'vertical'}
              style={{
                display: 'flex',
                flexDirection: isHorizontal ? 'row' : 'column',
                gap: 10,
                flexWrap: isHorizontal ? 'wrap' : undefined,
                alignItems: isHorizontal ? 'center' : undefined,
              }}
            >
              {(node.children || []).map((c, idx) => renderNode(c, `${key}-${idx}`))}
            </div>
          </div>
        );
      }
      case 'text':
        return <MarkdownRenderer key={key} content={node.markdown || node.text || ''} />;
      case 'badge':
        return (
          <span
            key={key}
            className={`badge ${
              node.tone === 'ok'
                ? 'badge-success'
                : node.tone === 'warn'
                  ? 'badge-warn'
                  : node.tone === 'danger'
                    ? 'badge-danger'
                    : 'badge-accent'
            }`}
          >
            {node.label || node.text}
          </span>
        );
      case 'table':
        return <A2UITable key={key} node={node} />;
      case 'chart':
        return <A2UIChart key={key} node={node} />;
      case 'form':
        return <A2UIForm key={key} node={node} onSubmit={handleAction} busy={busy} />;
      case 'action_button':
        return (
          <button
            key={key}
            type="button"
            className={`btn btn-sm ${
              node.style === 'primary' ? 'btn-primary' : node.style === 'danger' ? 'btn-danger' : ''
            }`}
            disabled={busy}
            onClick={() =>
              void handleAction(
                node.action_id || node.id || 'action',
                {},
                node.operation_id,
              )
            }
          >
            {node.label || 'Run Action'}
          </button>
        );
      default:
        return null;
    }
  };

  const roots = blueprint.root ? [blueprint.root] : blueprint.nodes || [];

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }} data-testid={`a2ui-panel-${panel.id}`}>
      {roots.map((n, idx) => renderNode(n, `root-${idx}`))}
      {statusMsg && (
        <div className="field-hint mono" role="status">
          {statusMsg}
        </div>
      )}
    </div>
  );
}
