import { useEffect, useMemo, useRef, useState } from 'react';
import type {
  ConfigDocumentResponse,
  FieldProvenance,
  JsonSchemaNode,
  PatchPlan,
  SecretMeta,
} from '../api/types';
import { ChevronDownIcon, ChevronRightIcon, LockIcon, PlusIcon, TrashIcon, XIcon } from './Icons';
import { PhaseProgress } from './PhaseProgress';

const MAX_SCHEMA_DEPTH = 10;
const DURATION_PATTERN = /^(0|(\d+(?:\.\d+)?(ns|us|µs|ms|s|m|h))+)$/;
const DURATION_PRESETS = ['30s', '5m', '30m', '6h', '24h'];
const BYTE_SIZE_PRESETS = ['64 MiB', '256 MiB', '1 GiB'];

export function humanizeFieldName(raw: string): string {
  return raw
    .replace(/[_-]+/g, ' ')
    .replace(/\b\w/g, (ch) => ch.toUpperCase())
    .replace(/\bUrl\b/g, 'URL')
    .replace(/\bId\b/g, 'ID')
    .replace(/\bIds\b/g, 'IDs')
    .replace(/\bApi\b/g, 'API')
    .replace(/\bTls\b/g, 'TLS')
    .replace(/\bTtl\b/g, 'TTL')
    .replace(/\bMcp\b/g, 'MCP')
    .replace(/\bLsp\b/g, 'LSP')
    .replace(/\bImap\b/g, 'IMAP')
    .replace(/\bSmtp\b/g, 'SMTP');
}

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return v !== null && typeof v === 'object' && !Array.isArray(v);
}

export function deepEqual(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (typeof a !== typeof b || a === null || b === null) return false;
  if (Array.isArray(a) && Array.isArray(b)) {
    if (a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
      if (!deepEqual(a[i], b[i])) return false;
    }
    return true;
  }
  if (isPlainObject(a) && isPlainObject(b)) {
    const keysA = Object.keys(a);
    const keysB = Object.keys(b);
    if (keysA.length !== keysB.length) return false;
    for (const k of keysA) {
      if (!(k in b) || !deepEqual(a[k], b[k])) return false;
    }
    return true;
  }
  return false;
}

export function buildMinimalMergePatch(before: unknown, after: unknown): unknown {
  if (deepEqual(before, after)) {
    return undefined;
  }
  if (isPlainObject(before) && isPlainObject(after)) {
    const out: Record<string, unknown> = {};
    let hasChanges = false;
    for (const key of Object.keys(after)) {
      const sub = buildMinimalMergePatch(before[key], after[key]);
      if (sub !== undefined) {
        out[key] = sub;
        hasChanges = true;
      }
    }
    for (const key of Object.keys(before)) {
      if (!(key in after)) {
        out[key] = null;
        hasChanges = true;
      }
    }
    return hasChanges ? out : undefined;
  }
  return after;
}

export function extractModelRouteOptions(config: Record<string, unknown>): string[] {
  const routes = new Set<string>();
  const modelRoutes = config.model_routes;
  if (isPlainObject(modelRoutes)) {
    for (const k of Object.keys(modelRoutes)) {
      if (k.trim()) routes.add(k);
    }
  }
  const models = config.models;
  if (isPlainObject(models) && isPlainObject(models.definitions)) {
    for (const k of Object.keys(models.definitions)) {
      if (k.trim()) routes.add(k);
    }
  }
  return Array.from(routes).sort();
}

export function extractBroadcastAliasOptions(config: Record<string, unknown>): string[] {
  const aliases = new Set<string>();
  const broadcast = config.broadcast;
  if (isPlainObject(broadcast) && isPlainObject(broadcast.destinations)) {
    for (const k of Object.keys(broadcast.destinations)) {
      if (k.trim()) aliases.add(k);
    }
  }
  return Array.from(aliases).sort();
}

function defaultForSchema(node: JsonSchemaNode): unknown {
  if (node.enum && node.enum.length > 0) return node.enum[0];
  switch (node.type) {
    case 'boolean':
      return false;
    case 'integer':
    case 'number':
      return typeof node.minimum === 'number' ? node.minimum : 0;
    case 'array':
      return [];
    case 'object': {
      const obj: Record<string, unknown> = {};
      if (node.properties) {
        for (const [k, child] of Object.entries(node.properties)) {
          if (child.type !== 'object' && child.type !== 'array') {
            obj[k] = defaultForSchema(child);
          }
        }
      }
      return obj;
    }
    default:
      return '';
  }
}

function resolveWidgetKind(node: JsonSchemaNode): string {
  if (node['x-aura-secret-ref']) return 'secret_ref';
  if (node['x-aura-widget']) return node['x-aura-widget'];
  if (Array.isArray(node.enum) && node.enum.length > 0) {
    return node.enum.length <= 4 ? 'segmented' : 'select';
  }
  if (node.type === 'boolean') return 'toggle';
  if (node.type === 'integer' || node.type === 'number') {
    if (node['x-aura-unit'] === 'usd_micros') return 'usd_micros';
    return 'number';
  }
  if (node.type === 'array') {
    if (node.items?.type === 'object' || node.items?.properties) return 'object_list';
    return 'string_list';
  }
  if (node.type === 'object' || node.properties || node.additionalProperties) {
    if (node.properties && Object.keys(node.properties).length > 0) return 'section';
    if (node.additionalProperties) return 'kv_map';
    return 'section';
  }
  return 'text';
}

function escapeJsonPointerSegment(seg: string): string {
  return seg.replace(/~/g, '~0').replace(/\//g, '~1');
}

function formatUsdMicros(value: unknown): string {
  const micros = typeof value === 'number' && Number.isFinite(value) ? value : 0;
  return String(Number((micros / 1_000_000).toFixed(6)));
}

function UsdMicrosFieldInput({
  id,
  value,
  disabled,
  onChange,
}: {
  id: string;
  value: unknown;
  disabled: boolean;
  onChange: (nextValue: number) => void;
}) {
  const [draft, setDraft] = useState<string>(() => formatUsdMicros(value));
  const focusedRef = useRef(false);
  const lastEmittedRef = useRef<number | undefined>(undefined);

  useEffect(() => {
    if (!focusedRef.current && value !== lastEmittedRef.current) {
      setDraft(formatUsdMicros(value));
    }
  }, [value]);

  return (
    <input
      id={id}
      type="text"
      inputMode="decimal"
      className="input mono"
      value={draft}
      disabled={disabled}
      onFocus={() => {
        focusedRef.current = true;
      }}
      onChange={(e) => {
        const raw = e.target.value;
        setDraft(raw);
        const trimmed = raw.trim();
        if (trimmed === '' || trimmed === '.' || trimmed === '-' || trimmed === '-.') {
          return;
        }
        const parsed = Number(trimmed);
        if (Number.isFinite(parsed) && parsed >= 0) {
          const nextMicros = Math.max(0, Math.round(parsed * 1_000_000));
          lastEmittedRef.current = nextMicros;
          onChange(nextMicros);
        }
      }}
      onBlur={() => {
        focusedRef.current = false;
        lastEmittedRef.current = undefined;
        const trimmed = draft.trim();
        if (trimmed === '') {
          onChange(0);
          setDraft('0');
          return;
        }
        const parsed = Number(trimmed);
        if (Number.isFinite(parsed) && parsed >= 0) {
          const nextMicros = Math.max(0, Math.round(parsed * 1_000_000));
          onChange(nextMicros);
          setDraft(formatUsdMicros(nextMicros));
        } else {
          setDraft(formatUsdMicros(value));
        }
      }}
    />
  );
}

function formatNumberDraft(value: unknown): string {
  return typeof value === 'number' && Number.isFinite(value) ? String(value) : '';
}

function NumberFieldInput({
  id,
  value,
  isInt,
  disabled,
  onChange,
}: {
  id: string;
  value: unknown;
  isInt: boolean;
  disabled: boolean;
  onChange: (nextValue: number) => void;
}) {
  const [draft, setDraft] = useState<string>(() => formatNumberDraft(value));
  const focusedRef = useRef(false);
  const lastEmittedRef = useRef<number | undefined>(undefined);

  useEffect(() => {
    if (!focusedRef.current && value !== lastEmittedRef.current) {
      setDraft(formatNumberDraft(value));
    }
  }, [value]);

  return (
    <input
      id={id}
      type="text"
      inputMode={isInt ? 'numeric' : 'decimal'}
      className="input mono"
      value={draft}
      disabled={disabled}
      onFocus={() => {
        focusedRef.current = true;
      }}
      onChange={(e) => {
        const raw = e.target.value;
        setDraft(raw);
        const trimmed = raw.trim();
        if (trimmed === '' || trimmed === '-' || trimmed === '.' || trimmed === '-.') {
          return;
        }
        const parsed = isInt
          ? /^-?\d+$/.test(trimmed)
            ? Number.parseInt(trimmed, 10)
            : Number.NaN
          : Number(trimmed);
        if (Number.isFinite(parsed)) {
          lastEmittedRef.current = parsed;
          onChange(parsed);
        }
      }}
      onBlur={() => {
        focusedRef.current = false;
        lastEmittedRef.current = undefined;
        const trimmed = draft.trim();
        if (trimmed === '') {
          onChange(0);
          setDraft('0');
          return;
        }
        const parsed = isInt
          ? /^-?\d+$/.test(trimmed)
            ? Number.parseInt(trimmed, 10)
            : Number.NaN
          : Number(trimmed);
        if (Number.isFinite(parsed)) {
          onChange(parsed);
          setDraft(String(parsed));
        } else {
          setDraft(formatNumberDraft(value));
        }
      }}
    />
  );
}

export interface SchemaFormRendererProps {
  schema: JsonSchemaNode;
  value: unknown;
  pointerPrefix: string;
  provenance?: Record<string, FieldProvenance>;
  secrets: SecretMeta[];
  modelRoutes?: string[];
  broadcastAliases?: string[];
  readOnly?: boolean;
  depth?: number;
  label?: string;
  onChange: (nextValue: unknown) => void;
  onOpenSecretMigration?: () => void;
}

export function SchemaFormRenderer({
  schema,
  value,
  pointerPrefix,
  provenance = {},
  secrets,
  modelRoutes = [],
  broadcastAliases = [],
  readOnly = false,
  depth = 0,
  label,
  onChange,
  onOpenSecretMigration,
}: SchemaFormRendererProps) {
  const [expanded, setExpanded] = useState(depth < 2);
  const [newListItem, setNewListItem] = useState('');
  const [newMapKey, setNewMapKey] = useState('');

  const prov = provenance[pointerPrefix];
  const isTier3 = schema['x-aura-tier'] === 3;
  const isLocked = readOnly || isTier3 || Boolean(prov?.locked);
  const lockBadgeText = isTier3
    ? 'Tier 3 Bootstrap'
    : prov?.locked
      ? prov.source === 'env'
        ? 'Locked by ENV'
        : prov.source === 'yaml'
          ? 'Locked by YAML'
          : 'Locked'
      : null;

  const fieldLabel = label || schema['x-aura-label'] || humanizeFieldName(pointerPrefix.split('/').pop() || 'Setting');
  const helpText = schema['x-aura-help'] || schema.description;
  const widget = resolveWidgetKind(schema);
  const inputId = `sf-${pointerPrefix.replace(/[^a-zA-Z0-9_-]/g, '_')}`;

  if (depth > MAX_SCHEMA_DEPTH) {
    return (
      <div className="field-hint mono" data-testid={`schema-depth-cap-${pointerPrefix}`}>
        Max nesting depth reached at {pointerPrefix}
      </div>
    );
  }

  const renderLabelRow = (forId?: string) => (
    <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 6 }}>
      {forId ? (
        <label className="field-label" htmlFor={forId} style={{ margin: 0 }}>
          {fieldLabel}
        </label>
      ) : (
        <span className="field-label" style={{ margin: 0 }}>
          {fieldLabel}
        </span>
      )}
      <div className="row-actions" style={{ gap: 4 }}>
        {schema['x-aura-biometric'] && schema['x-aura-biometric'] !== 'never' && (
          <span className="badge badge-warn" style={{ fontSize: 10.5 }}>
            Passkey ({schema['x-aura-biometric']})
          </span>
        )}
        {lockBadgeText && (
          <span className="badge badge-danger" style={{ fontSize: 10.5 }} data-testid={`lock-badge-${pointerPrefix}`}>
            <LockIcon size={11} />
            <span>{lockBadgeText}</span>
          </span>
        )}
      </div>
    </div>
  );

  if (widget === 'toggle') {
    const checked = Boolean(value);
    return (
      <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="toggle">
        <div className="toggle-row">
          <div>
            {renderLabelRow()}
            {helpText && <div className="field-hint">{helpText}</div>}
          </div>
          <button
            type="button"
            role="switch"
            aria-checked={checked}
            aria-label={fieldLabel}
            className="switch"
            disabled={isLocked}
            onClick={() => onChange(!checked)}
          >
            <span className="switch-thumb" />
          </button>
        </div>
      </div>
    );
  }

  if (widget === 'segmented' && Array.isArray(schema.enum) && schema.enum.length > 0) {
    const strVal = String(value ?? '');
    return (
      <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="segmented">
        {renderLabelRow()}
        <div className="row-actions" role="group" aria-label={fieldLabel} style={{ flexWrap: 'wrap', gap: 6 }}>
          {schema.enum.map((opt) => {
            const optStr = String(opt);
            const active = strVal === optStr;
            return (
              <button
                key={optStr}
                type="button"
                aria-pressed={active}
                disabled={isLocked}
                className={`btn btn-sm ${active ? 'btn-primary' : ''}`}
                onClick={() => onChange(opt)}
              >
                {humanizeFieldName(optStr)}
              </button>
            );
          })}
        </div>
        {helpText && <div className="field-hint">{helpText}</div>}
      </div>
    );
  }

  if (widget === 'select' && Array.isArray(schema.enum) && schema.enum.length > 0) {
    const strVal = String(value ?? '');
    return (
      <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="select">
        {renderLabelRow(inputId)}
        <select
          id={inputId}
          className="select"
          value={strVal}
          disabled={isLocked}
          onChange={(e) => onChange(e.target.value)}
        >
          {!schema.enum.map(String).includes(strVal) && <option value={strVal}>{strVal || 'Select...'}</option>}
          {schema.enum.map((opt) => {
            const optStr = String(opt);
            return (
              <option key={optStr} value={optStr}>
                {optStr}
              </option>
            );
          })}
        </select>
        {helpText && <div className="field-hint">{helpText}</div>}
      </div>
    );
  }

  if (widget === 'secret_ref') {
    const strVal = String(value ?? '');
    const isLegacyFile = strVal.startsWith('file://');
    const vaultOptions = secrets.map((s) => `vault://${s.name}`);
    return (
      <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="secret_ref">
        {renderLabelRow(inputId)}
        <div className="row-actions" style={{ gap: 8, flexWrap: 'wrap' }}>
          <select
            id={inputId}
            className="select mono"
            style={{ flex: 1, minWidth: 200 }}
            value={isLegacyFile ? '' : strVal}
            disabled={isLocked}
            onChange={(e) => onChange(e.target.value)}
          >
            <option value="">{isLegacyFile ? 'Replace legacy file:// with vault:// secret...' : 'None (vault:// secret)'}</option>
            {strVal && !isLegacyFile && !vaultOptions.includes(strVal) && (
              <option value={strVal}>{strVal}</option>
            )}
            {secrets.map((s) => (
              <option key={s.name} value={`vault://${s.name}`}>
                vault://{s.name} ({s.mesh_scope})
              </option>
            ))}
          </select>
          {isLegacyFile && (
            <button
              type="button"
              className="btn btn-sm badge-warn"
              onClick={onOpenSecretMigration}
              data-testid={`legacy-file-badge-${pointerPrefix}`}
            >
              Legacy file:// · Migrate
            </button>
          )}
        </div>
        {helpText && <div className="field-hint">{helpText}</div>}
      </div>
    );
  }

  if (widget === 'model_route') {
    const strVal = String(value ?? '');
    const options = Array.from(new Set([...modelRoutes, ...(strVal ? [strVal] : [])])).sort();
    return (
      <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="model_route">
        {renderLabelRow(inputId)}
        <select
          id={inputId}
          className="select mono"
          value={strVal}
          disabled={isLocked}
          onChange={(e) => onChange(e.target.value)}
        >
          <option value="">Default route</option>
          {options.map((routeName) => (
            <option key={routeName} value={routeName}>
              {routeName}
            </option>
          ))}
        </select>
        {helpText && <div className="field-hint">{helpText}</div>}
      </div>
    );
  }

  if (widget === 'broadcast_alias') {
    const strVal = String(value ?? '');
    const options = Array.from(new Set([...broadcastAliases, ...(strVal ? [strVal] : [])])).sort();
    return (
      <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="broadcast_alias">
        {renderLabelRow(inputId)}
        {options.length > 0 ? (
          <select
            id={inputId}
            className="select mono"
            value={strVal}
            disabled={isLocked}
            onChange={(e) => onChange(e.target.value)}
          >
            <option value="">None / Default broadcast destination</option>
            {options.map((alias) => (
              <option key={alias} value={alias}>
                {alias}
              </option>
            ))}
          </select>
        ) : (
          <input
            id={inputId}
            className="input mono"
            value={strVal}
            disabled={isLocked}
            onChange={(e) => onChange(e.target.value)}
            placeholder="primary_chat"
          />
        )}
        {helpText && <div className="field-hint">{helpText}</div>}
      </div>
    );
  }

  if (widget === 'usd_micros') {
    const minUsd = typeof schema.minimum === 'number' ? schema.minimum / 1_000_000 : 0;
    const maxUsd = typeof schema.maximum === 'number' ? schema.maximum / 1_000_000 : undefined;
    return (
      <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="usd_micros">
        {renderLabelRow(inputId)}
        <div className="row-actions" style={{ gap: 6 }}>
          <span className="mono" style={{ fontWeight: 600 }}>
            $
          </span>
          <UsdMicrosFieldInput
            id={inputId}
            value={value}
            disabled={isLocked}
            onChange={onChange}
          />
          <span className="field-hint mono" style={{ whiteSpace: 'nowrap' }}>
            USD
          </span>
        </div>
        {(typeof schema.minimum === 'number' || typeof schema.maximum === 'number') && (
          <div className="field-hint mono">
            Range: ${minUsd.toFixed(2)}
            {maxUsd !== undefined ? ` .. $${maxUsd.toFixed(2)}` : '+'}
          </div>
        )}
        {helpText && <div className="field-hint">{helpText}</div>}
      </div>
    );
  }

  if (widget === 'duration') {
    const strVal = String(value ?? '');
    const valid = strVal === '' || DURATION_PATTERN.test(strVal.trim());
    return (
      <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="duration">
        {renderLabelRow(inputId)}
        <input
          id={inputId}
          className="input mono"
          value={strVal}
          disabled={isLocked}
          aria-invalid={!valid}
          onChange={(e) => onChange(e.target.value)}
          placeholder="30m"
        />
        {!isLocked && (
          <div className="row-actions" style={{ gap: 4, flexWrap: 'wrap' }}>
            {DURATION_PRESETS.map((preset) => (
              <button
                key={preset}
                type="button"
                className={`btn btn-sm ${strVal === preset ? 'btn-primary' : ''}`}
                style={{ padding: '2px 8px', fontSize: 11.5 }}
                onClick={() => onChange(preset)}
              >
                {preset}
              </button>
            ))}
          </div>
        )}
        {!valid && <div className="field-hint" style={{ color: 'var(--danger-ink)' }}>Use Go duration syntax (e.g. 30s, 5m, 6h, 24h).</div>}
        {helpText && <div className="field-hint">{helpText}</div>}
      </div>
    );
  }

  if (widget === 'byte_size') {
    const strVal = String(value ?? '');
    return (
      <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="byte_size">
        {renderLabelRow(inputId)}
        <input
          id={inputId}
          className="input mono"
          value={strVal}
          disabled={isLocked}
          onChange={(e) => onChange(e.target.value)}
          placeholder="256 MiB"
        />
        {!isLocked && (
          <div className="row-actions" style={{ gap: 4, flexWrap: 'wrap' }}>
            {BYTE_SIZE_PRESETS.map((preset) => (
              <button
                key={preset}
                type="button"
                className={`btn btn-sm ${strVal === preset ? 'btn-primary' : ''}`}
                style={{ padding: '2px 8px', fontSize: 11.5 }}
                onClick={() => onChange(preset)}
              >
                {preset}
              </button>
            ))}
          </div>
        )}
        {helpText && <div className="field-hint">{helpText}</div>}
      </div>
    );
  }

  if (widget === 'number') {
    const isInt = schema.type === 'integer';
    return (
      <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="number">
        {renderLabelRow(inputId)}
        <div className="row-actions" style={{ gap: 6 }}>
          <NumberFieldInput
            id={inputId}
            value={value}
            isInt={isInt}
            disabled={isLocked}
            onChange={onChange}
          />
          {schema['x-aura-unit'] && (
            <span className="field-hint mono" style={{ whiteSpace: 'nowrap' }}>
              {schema['x-aura-unit']}
            </span>
          )}
        </div>
        {(typeof schema.minimum === 'number' || typeof schema.maximum === 'number') && (
          <div className="field-hint mono">
            Bounds: {schema.minimum ?? '−∞'} .. {schema.maximum ?? '+∞'}
          </div>
        )}
        {helpText && <div className="field-hint">{helpText}</div>}
      </div>
    );
  }

  if (widget === 'string_list') {
    const items = Array.isArray(value) ? value.map((x) => String(x)) : [];
    const enumChoices = Array.isArray(schema.items?.enum)
      ? schema.items.enum.map((x) => String(x))
      : [];

    if (enumChoices.length > 0) {
      const toggleChoice = (choice: string) => {
        if (isLocked) return;
        if (items.includes(choice)) {
          onChange(items.filter((x) => x !== choice));
        } else {
          onChange([...items, choice]);
        }
      };
      return (
        <div
          className="field"
          data-testid={`schema-field-${pointerPrefix}`}
          data-widget="string_list_enum"
        >
          {renderLabelRow(inputId)}
          <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }}>
            {enumChoices.map((choice) => {
              const selected = items.includes(choice);
              const friendlyLabel = humanizeFieldName(choice);
              return (
                <button
                  key={choice}
                  type="button"
                  className={`btn btn-sm ${selected ? 'btn-primary' : ''}`}
                  aria-pressed={selected}
                  disabled={isLocked}
                  data-testid={`enum-chip-${pointerPrefix}-${choice}`}
                  onClick={() => toggleChoice(choice)}
                >
                  <span>{friendlyLabel}</span>
                </button>
              );
            })}
          </div>
          {helpText && <div className="field-hint">{helpText}</div>}
        </div>
      );
    }

    const addItem = () => {
      const clean = newListItem.trim();
      if (!clean) return;
      onChange([...items, clean]);
      setNewListItem('');
    };
    return (
      <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="string_list">
        {renderLabelRow(inputId)}
        <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }}>
          {items.length === 0 ? (
            <span className="field-hint">No entries configured.</span>
          ) : (
            items.map((item, idx) => (
              <span key={`${item}-${idx}`} className="badge mono" style={{ gap: 4 }}>
                <span>{item}</span>
                {!isLocked && (
                  <button
                    type="button"
                    className="btn btn-ghost btn-icon"
                    style={{ minWidth: 18, minHeight: 18, padding: 0 }}
                    aria-label={`Remove ${item}`}
                    onClick={() => onChange(items.filter((_, i) => i !== idx))}
                  >
                    <XIcon size={11} />
                  </button>
                )}
              </span>
            ))
          )}
        </div>
        {!isLocked && (
          <div className="row-actions" style={{ gap: 6 }}>
            <input
              id={inputId}
              className="input input-sm mono"
              value={newListItem}
              onChange={(e) => setNewListItem(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault();
                  addItem();
                }
              }}
              placeholder="Add item..."
            />
            <button type="button" className="btn btn-sm" onClick={addItem} disabled={!newListItem.trim()}>
              <PlusIcon size={13} />
              <span>Add</span>
            </button>
          </div>
        )}
        {helpText && <div className="field-hint">{helpText}</div>}
      </div>
    );
  }

  if (widget === 'object_list') {
    const items = Array.isArray(value) ? value : [];
    const itemSchema: JsonSchemaNode = schema.items || { type: 'object', properties: {} };
    return (
      <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="object_list">
        <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
          {renderLabelRow()}
          {!isLocked && (
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => onChange([...items, defaultForSchema(itemSchema)])}
            >
              <PlusIcon size={13} />
              <span>Add Item</span>
            </button>
          )}
        </div>
        {helpText && <div className="field-hint">{helpText}</div>}
        {items.length === 0 ? (
          <div className="field-hint">No items configured.</div>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
            {items.map((entry, idx) => (
              <div key={`${pointerPrefix}-${idx}`} className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
                <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                  <strong className="mono" style={{ fontSize: 12.5 }}>
                    #{idx + 1}
                    {isPlainObject(entry) && typeof entry.name === 'string' && entry.name ? ` · ${entry.name}` : ''}
                  </strong>
                  {!isLocked && (
                    <button
                      type="button"
                      className="btn btn-ghost btn-icon"
                      aria-label={`Remove ${fieldLabel} #${idx + 1}`}
                      onClick={() => onChange(items.filter((_, i) => i !== idx))}
                    >
                      <TrashIcon size={14} />
                    </button>
                  )}
                </div>
                <SchemaFormRenderer
                  schema={itemSchema}
                  value={entry}
                  pointerPrefix={`${pointerPrefix}/${idx}`}
                  provenance={provenance}
                  secrets={secrets}
                  modelRoutes={modelRoutes}
                  broadcastAliases={broadcastAliases}
                  readOnly={isLocked}
                  depth={depth + 1}
                  label={`Item #${idx + 1}`}
                  onChange={(updatedEntry) => {
                    const next = items.slice();
                    next[idx] = updatedEntry;
                    onChange(next);
                  }}
                  onOpenSecretMigration={onOpenSecretMigration}
                />
              </div>
            ))}
          </div>
        )}
      </div>
    );
  }

  if (widget === 'kv_map') {
    const obj = isPlainObject(value) ? value : {};
    const entries = Object.entries(obj).sort(([a], [b]) => a.localeCompare(b));
    const valSchema: JsonSchemaNode =
      schema.additionalProperties && typeof schema.additionalProperties === 'object'
        ? schema.additionalProperties
        : { type: 'string' };

    const addMapEntry = () => {
      const key = newMapKey.trim();
      if (!key || key in obj) return;
      onChange({ ...obj, [key]: defaultForSchema(valSchema) });
      setNewMapKey('');
    };

    return (
      <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="kv_map">
        {renderLabelRow()}
        {helpText && <div className="field-hint">{helpText}</div>}
        {entries.length === 0 ? (
          <div className="field-hint">No entries defined.</div>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
            {entries.map(([k, v]) => (
              <div key={k} className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
                <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                  <code className="mono" style={{ fontWeight: 600 }}>
                    {k}
                  </code>
                  {!isLocked && (
                    <button
                      type="button"
                      className="btn btn-ghost btn-icon"
                      aria-label={`Remove map entry ${k}`}
                      onClick={() => {
                        const next = { ...obj };
                        delete next[k];
                        onChange(next);
                      }}
                    >
                      <TrashIcon size={14} />
                    </button>
                  )}
                </div>
                <SchemaFormRenderer
                  schema={valSchema}
                  value={v}
                  pointerPrefix={`${pointerPrefix}/${escapeJsonPointerSegment(k)}`}
                  provenance={provenance}
                  secrets={secrets}
                  modelRoutes={modelRoutes}
                  broadcastAliases={broadcastAliases}
                  readOnly={isLocked}
                  depth={depth + 1}
                  label={k}
                  onChange={(nextVal) => onChange({ ...obj, [k]: nextVal })}
                  onOpenSecretMigration={onOpenSecretMigration}
                />
              </div>
            ))}
          </div>
        )}
        {!isLocked && (
          <div className="row-actions" style={{ gap: 6 }}>
            <input
              id={inputId}
              className="input input-sm mono"
              value={newMapKey}
              onChange={(e) => setNewMapKey(e.target.value)}
              placeholder="New key name..."
            />
            <button type="button" className="btn btn-sm" onClick={addMapEntry} disabled={!newMapKey.trim()}>
              <PlusIcon size={13} />
              <span>Add Entry</span>
            </button>
          </div>
        )}
      </div>
    );
  }

  if (widget === 'section' && schema.properties && Object.keys(schema.properties).length > 0) {
    const obj = isPlainObject(value) ? value : {};
    const orderedProps = Object.entries(schema.properties).sort(([aKey, aNode], [bKey, bNode]) => {
      const ao = typeof aNode['x-aura-order'] === 'number' ? aNode['x-aura-order'] : 9999;
      const bo = typeof bNode['x-aura-order'] === 'number' ? bNode['x-aura-order'] : 9999;
      if (ao !== bo) return ao - bo;
      return aKey.localeCompare(bKey);
    });

    if (depth === 0) {
      return (
        <div
          style={{ display: 'flex', flexDirection: 'column', gap: 14 }}
          data-testid={`schema-section-${pointerPrefix}`}
          data-widget="section"
        >
          {orderedProps.map(([propKey, propSchema]) => (
            <SchemaFormRenderer
              key={propKey}
              schema={propSchema}
              value={obj[propKey]}
              pointerPrefix={`${pointerPrefix}/${escapeJsonPointerSegment(propKey)}`}
              provenance={provenance}
              secrets={secrets}
              modelRoutes={modelRoutes}
              broadcastAliases={broadcastAliases}
              readOnly={isLocked}
              depth={depth + 1}
              onChange={(nextChildVal) => onChange({ ...obj, [propKey]: nextChildVal })}
              onOpenSecretMigration={onOpenSecretMigration}
            />
          ))}
        </div>
      );
    }

    return (
      <div
        className="card card-compact"
        style={{ background: depth % 2 === 1 ? 'var(--bg-subtle)' : 'var(--bg-surface)' }}
        data-testid={`schema-section-${pointerPrefix}`}
        data-widget="section"
      >
        <button
          type="button"
          className="row-actions"
          style={{
            justifyContent: 'space-between',
            width: '100%',
            background: 'transparent',
            border: 'none',
            padding: 0,
            cursor: 'pointer',
            textAlign: 'left',
          }}
          aria-expanded={expanded}
          onClick={() => setExpanded((prev) => !prev)}
        >
          <span className="row-actions" style={{ gap: 6 }}>
            {expanded ? <ChevronDownIcon size={14} /> : <ChevronRightIcon size={14} />}
            <strong style={{ fontSize: 13.5 }}>{fieldLabel}</strong>
            <span className="badge mono" style={{ fontSize: 10.5 }}>
              {orderedProps.length}
            </span>
          </span>
          {lockBadgeText && (
            <span className="badge badge-danger" style={{ fontSize: 10.5 }}>
              <LockIcon size={11} />
              <span>{lockBadgeText}</span>
            </span>
          )}
        </button>
        {helpText && <div className="field-hint">{helpText}</div>}
        {expanded && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12, marginTop: 8 }}>
            {orderedProps.map(([propKey, propSchema]) => (
              <SchemaFormRenderer
                key={propKey}
                schema={propSchema}
                value={obj[propKey]}
                pointerPrefix={`${pointerPrefix}/${escapeJsonPointerSegment(propKey)}`}
                provenance={provenance}
                secrets={secrets}
                modelRoutes={modelRoutes}
                broadcastAliases={broadcastAliases}
                readOnly={isLocked}
                depth={depth + 1}
                onChange={(nextChildVal) => onChange({ ...obj, [propKey]: nextChildVal })}
                onOpenSecretMigration={onOpenSecretMigration}
              />
            ))}
          </div>
        )}
      </div>
    );
  }

  const textVal = value === undefined || value === null ? '' : String(value);
  return (
    <div className="field" data-testid={`schema-field-${pointerPrefix}`} data-widget="text">
      {renderLabelRow(inputId)}
      <input
        id={inputId}
        className="input mono"
        value={textVal}
        disabled={isLocked}
        onChange={(e) => onChange(e.target.value)}
      />
      {helpText && <div className="field-hint">{helpText}</div>}
    </div>
  );
}

interface SchemaDomainPanelProps {
  title: string;
  subtitle: string;
  sectionNames: string[];
  doc: ConfigDocumentResponse;
  schema: JsonSchemaNode | null;
  secrets: SecretMeta[];
  onValidatePatch: (patch: Record<string, unknown>, meshScope?: 'global' | 'node_local') => Promise<PatchPlan>;
  onApplyPatch: (
    patch: Record<string, unknown>,
    reason: string,
    meshScope?: 'global' | 'node_local',
  ) => Promise<boolean | void>;
  onOpenSecretMigration?: () => void;
  onDirtyChange?: (dirty: boolean) => void;
}

export function SchemaDomainPanel({
  title,
  subtitle,
  sectionNames,
  doc,
  schema,
  secrets,
  onValidatePatch,
  onApplyPatch,
  onOpenSecretMigration,
  onDirtyChange,
}: SchemaDomainPanelProps) {
  const [selected, setSelected] = useState<string>(sectionNames[0] || '');
  const [drafts, setDrafts] = useState<Record<string, unknown>>({});
  const [plan, setPlan] = useState<PatchPlan | null>(null);
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const activeName = sectionNames.includes(selected) ? selected : sectionNames[0] || '';
  const activeSchema: JsonSchemaNode = schema?.properties?.[activeName] || {
    type: 'object',
    properties: {},
  };
  const baseValue = doc.config[activeName] ?? {};
  const currentValue = activeName in drafts ? drafts[activeName] : baseValue;

  const modelRoutes = useMemo(() => extractModelRouteOptions(doc.config), [doc.config]);
  const broadcastAliases = useMemo(() => extractBroadcastAliasOptions(doc.config), [doc.config]);

  const minimalDiff = useMemo(() => {
    const diff = buildMinimalMergePatch(baseValue, currentValue);
    return diff === undefined ? null : { [activeName]: diff };
  }, [activeName, baseValue, currentValue]);

  const anySectionDirty = useMemo(
    () =>
      sectionNames.some(
        (secName) => secName in drafts && !deepEqual(doc.config[secName] ?? {}, drafts[secName]),
      ),
    [sectionNames, drafts, doc.config],
  );

  useEffect(() => {
    onDirtyChange?.(anySectionDirty);
  }, [anySectionDirty, onDirtyChange]);

  useEffect(() => {
    return () => {
      onDirtyChange?.(false);
    };
  }, [onDirtyChange]);

  const handleDryRun = async () => {
    if (!minimalDiff) return;
    setError(null);
    setPlan(null);
    setPhase(`Validating /${activeName} changes`);
    try {
      const res = await onValidatePatch(minimalDiff);
      setPlan(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Validation failed');
    } finally {
      setPhase(null);
    }
  };

  const handleApply = async () => {
    if (!minimalDiff) return;
    setError(null);
    setPhase(`Applying /${activeName} configuration`);
    try {
      const ok = await onApplyPatch(minimalDiff, `update ${activeName} configuration`);
      if (ok !== false) {
        setDrafts((prev) => {
          const next = { ...prev };
          delete next[activeName];
          return next;
        });
        setPlan(null);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to apply configuration');
    } finally {
      setPhase(null);
    }
  };

  return (
    <div className="card" data-testid={`schema-domain-panel-${activeName}`} data-schema-panel="true">
      <div className="card-header">
        <div>
          <h2 className="card-title">{title}</h2>
          <p className="card-subtitle">{subtitle}</p>
        </div>
        {activeSchema['x-aura-reload'] && (
          <span
            className={`badge ${activeSchema['x-aura-reload'] === 'hot' ? 'badge-success' : 'badge-warn'} mono`}
          >
            {activeSchema['x-aura-reload'] === 'hot' ? 'Live Hot-Reload' : 'Restart on Change'}
          </span>
        )}
      </div>

      {sectionNames.length > 1 && (
        <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }}>
          {sectionNames.map((secName) => {
            const node = schema?.properties?.[secName];
            const isDirty = secName in drafts && !deepEqual(doc.config[secName] ?? {}, drafts[secName]);
            return (
              <button
                key={secName}
                type="button"
                className={`btn btn-sm ${secName === activeName ? 'btn-primary' : ''}`}
                onClick={() => {
                  setSelected(secName);
                  setPlan(null);
                  setError(null);
                }}
              >
                <span>{node?.['x-aura-label'] || humanizeFieldName(secName)}</span>
                {isDirty && <span className="badge badge-warn">Edited</span>}
              </button>
            );
          })}
        </div>
      )}

      {phase && <PhaseProgress label={phase} />}
      {error && (
        <div className="banner banner-danger" role="alert">
          <span>{error}</span>
        </div>
      )}

      {activeSchema.properties || activeSchema.additionalProperties || activeSchema.type ? (
        <SchemaFormRenderer
          schema={activeSchema}
          value={currentValue}
          pointerPrefix={`/${activeName}`}
          provenance={doc.provenance}
          secrets={secrets}
          modelRoutes={modelRoutes}
          broadcastAliases={broadcastAliases}
          onChange={(nextVal) => {
            setDrafts((prev) => ({ ...prev, [activeName]: nextVal }));
            setPlan(null);
          }}
          onOpenSecretMigration={onOpenSecretMigration}
        />
      ) : (
        <p className="card-subtitle">
          Schema metadata for <code className="mono">/{activeName}</code> is not loaded yet. Refresh Control Plane to
          load typed controls.
        </p>
      )}

      <div className="row-actions" style={{ justifyContent: 'flex-end', flexWrap: 'wrap' }}>
        <button
          type="button"
          className="btn btn-sm"
          disabled={!minimalDiff || phase !== null}
          onClick={() => void handleDryRun()}
        >
          Dry-Run Diff Preview
        </button>
        <button
          type="button"
          className="btn btn-primary btn-sm"
          disabled={!minimalDiff || phase !== null}
          onClick={() => void handleApply()}
        >
          Save {activeSchema['x-aura-label'] || humanizeFieldName(activeName)}
        </button>
      </div>

      {plan && (
        <div className="diff-list" aria-label="Dry-run diff preview">
          <div className="row-actions">
            <span className={`badge ${plan.valid ? 'badge-success' : 'badge-danger'}`}>
              {plan.valid ? 'Valid' : 'Validation Failed'}
            </span>
            <span className="badge">Tier {plan.tier_required}</span>
            {plan.biometric_required && <span className="badge badge-warn">Passkey Required</span>}
            {plan.restart_required && <span className="badge badge-warn">Restart Required</span>}
          </div>
          {plan.diff.map((d) => (
            <div key={d.path} className="diff-row">
              <code className="mono" style={{ fontWeight: 600 }}>
                {d.path}
              </code>
              <span className="mono" style={{ fontSize: 12 }}>
                {JSON.stringify(d.before)} → {JSON.stringify(d.after)}
              </span>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
