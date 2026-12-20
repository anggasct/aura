import { useMemo, useState } from 'react';
import type { DiscoveredModel, DiscoverModelsResponse } from '../api/types';
import { CheckCircleIcon, RefreshIcon } from './Icons';

interface ModelDiscoveryPickerProps {
  loading: boolean;
  result: DiscoverModelsResponse | null;
  error: string | null;
  selectedModelId: string;
  disabled?: boolean;
  onFetch: () => void;
  onSelect: (model: DiscoveredModel) => void;
}

export function formatContextTokens(tokens?: number): string | null {
  if (!tokens || tokens <= 0) return null;
  if (tokens >= 1_000_000) {
    const m = tokens / 1_000_000;
    return `${Number.isInteger(m) ? m : m.toFixed(1)}M ctx`;
  }
  if (tokens >= 1_000) {
    return `${Math.round(tokens / 1_000)}k ctx`;
  }
  return `${tokens} ctx`;
}

export function ModelDiscoveryPicker({
  loading,
  result,
  error,
  selectedModelId,
  disabled,
  onFetch,
  onSelect,
}: ModelDiscoveryPickerProps) {
  const [query, setQuery] = useState('');

  const filteredModels = useMemo(() => {
    const models = result?.ok ? result.models || [] : [];
    const q = query.trim().toLowerCase();
    if (!q) return models;
    return models.filter(
      (m) =>
        m.id.toLowerCase().includes(q) ||
        (m.display_name || '').toLowerCase().includes(q) ||
        (m.owned_by || '').toLowerCase().includes(q),
    );
  }, [result, query]);

  const effectiveError = error || (result && !result.ok ? result.error || `Discovery failed (HTTP ${result.status || 0})` : null);

  return (
    <div
      style={{ display: 'flex', flexDirection: 'column', gap: 10 }}
      data-testid="model-discovery-picker"
    >
      <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}>
        <button
          type="button"
          className="btn btn-sm"
          onClick={onFetch}
          disabled={disabled || loading}
          data-testid="fetch-models-button"
        >
          <RefreshIcon size={14} />
          <span>{loading ? 'Fetching Models...' : 'Fetch Models'}</span>
        </button>
        {result?.ok && (
          <span className="mono" style={{ fontSize: 12, color: 'var(--text-muted)' }}>
            {result.models.length} {result.models.length === 1 ? 'model' : 'models'} · {result.latency_ms}ms
          </span>
        )}
      </div>

      {effectiveError && (
        <div className="banner banner-danger" role="alert" data-testid="discover-models-error">
          <span>{effectiveError}</span>
        </div>
      )}

      {result?.ok && (
        <div
          style={{
            display: 'flex',
            flexDirection: 'column',
            gap: 8,
            padding: 10,
            borderRadius: 8,
            border: '1px solid var(--border)',
            background: 'var(--bg-elevated, var(--bg))',
          }}
          data-testid="discovered-models-list"
        >
          {result.models.length === 0 ? (
            <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
              Provider returned an empty model list.
            </span>
          ) : (
            <>
              <input
                type="search"
                className="input mono"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="Filter discovered models..."
                aria-label="Filter discovered models"
              />
              <div
                style={{
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 6,
                  maxHeight: 220,
                  overflowY: 'auto',
                }}
              >
                {filteredModels.length === 0 ? (
                  <span style={{ fontSize: 12, color: 'var(--text-muted)' }}>
                    No models match &ldquo;{query}&rdquo;.
                  </span>
                ) : (
                  filteredModels.map((m) => {
                    const isSelected = selectedModelId.trim() === m.id;
                    const ctxLabel = formatContextTokens(m.context_tokens);
                    return (
                      <button
                        key={m.id}
                        type="button"
                        onClick={() => onSelect(m)}
                        data-testid={`discovered-model-${m.id}`}
                        style={{
                          display: 'flex',
                          alignItems: 'center',
                          justifyContent: 'space-between',
                          gap: 8,
                          width: '100%',
                          textAlign: 'left',
                          padding: '8px 10px',
                          borderRadius: 6,
                          border: `1px solid ${isSelected ? 'var(--accent)' : 'var(--border)'}`,
                          background: isSelected ? 'var(--bg-subtle)' : 'transparent',
                          color: 'inherit',
                          cursor: 'pointer',
                        }}
                      >
                        <span style={{ display: 'flex', flexDirection: 'column', gap: 2, minWidth: 0 }}>
                          <span
                            className="mono"
                            style={{
                              fontSize: 12.5,
                              fontWeight: 600,
                              overflow: 'hidden',
                              textOverflow: 'ellipsis',
                              whiteSpace: 'nowrap',
                            }}
                          >
                            {m.id}
                          </span>
                          {(m.display_name && m.display_name !== m.id) || m.owned_by ? (
                            <span style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                              {[m.display_name && m.display_name !== m.id ? m.display_name : null, m.owned_by || null]
                                .filter(Boolean)
                                .join(' · ')}
                            </span>
                          ) : null}
                        </span>
                        <span className="row-actions" style={{ gap: 6, flexShrink: 0 }}>
                          {ctxLabel && <span className="badge">{ctxLabel}</span>}
                          {isSelected && <CheckCircleIcon size={14} />}
                        </span>
                      </button>
                    );
                  })
                )}
              </div>
            </>
          )}
        </div>
      )}
    </div>
  );
}
