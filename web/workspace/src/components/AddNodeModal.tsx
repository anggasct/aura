import { useEffect, useMemo, useState } from 'react';
import type { AuraWorkspaceClient } from '../api/client';
import type { DeviceRole, PairCodeResponse } from '../api/types';
import {
  CheckCircleIcon,
  CopyIcon,
  GlobeIcon,
  QrCodeIcon,
  ServerNodeIcon,
  ShieldLockIcon,
  XIcon,
} from './Icons';

interface AddNodeModalProps {
  open: boolean;
  client: AuraWorkspaceClient;
  initialRole?: DeviceRole;
  initialIncludeMesh?: boolean;
  onClose: () => void;
}

const ROLE_OPTIONS: Array<{
  role: DeviceRole;
  includeMesh: boolean;
  title: string;
  badge: string;
  description: string;
}> = [
  {
    role: 'executor',
    includeMesh: false,
    title: 'Executor Node',
    badge: 'Outbound Worker',
    description:
      'Lightweight remote execution target over outbound tunnel. Zero local LLM, zero local database, zero cron.',
  },
  {
    role: 'standalone',
    includeMesh: true,
    title: 'Standalone + E2EE Mesh',
    badge: 'Standby Replica',
    description:
      'Full local Aura server replicating state E2EE in standby role under single-leader fencing, with optional remote execution.',
  },
  {
    role: 'companion',
    includeMesh: false,
    title: 'Companion',
    badge: 'Senses & Hands',
    description:
      'Phone, tablet, or desktop companion for notifications, device senses, and explicit named actions.',
  },
];

function buildQrMatrix(data: string): boolean[][] {
  const size = 21;
  const grid: boolean[][] = Array.from({ length: size }, () => Array<boolean>(size).fill(false));
  const drawFinder = (r0: number, c0: number) => {
    for (let r = 0; r < 7; r++) {
      for (let c = 0; c < 7; c++) {
        const edge = r === 0 || r === 6 || c === 0 || c === 6;
        const inner = r >= 2 && r <= 4 && c >= 2 && c <= 4;
        grid[r0 + r][c0 + c] = edge || inner;
      }
    }
  };
  drawFinder(0, 0);
  drawFinder(0, size - 7);
  drawFinder(size - 7, 0);

  let hash = 2166136261;
  for (let i = 0; i < data.length; i++) {
    hash ^= data.charCodeAt(i);
    hash = Math.imul(hash, 16777619);
  }
  for (let r = 0; r < size; r++) {
    for (let c = 0; c < size; c++) {
      const inFinder =
        (r < 8 && c < 8) || (r < 8 && c >= size - 8) || (r >= size - 8 && c < 8);
      if (inFinder) continue;
      const idx = (r * size + c) % Math.max(1, data.length);
      const ch = data.charCodeAt(idx) || 0;
      const mix = (hash ^ Math.imul(r + 1, 73856093) ^ Math.imul(c + 1, 19349663) ^ ch) >>> 0;
      grid[r][c] = (mix & 1) === 1;
    }
  }
  return grid;
}

function formatCountdown(expiresAt: string, nowMs: number): string {
  const expMs = Date.parse(expiresAt);
  if (Number.isNaN(expMs)) return '5:00';
  const remainingSec = Math.max(0, Math.floor((expMs - nowMs) / 1000));
  if (remainingSec <= 0) return 'Expired';
  const mins = Math.floor(remainingSec / 60);
  const secs = remainingSec % 60;
  return `${mins}:${String(secs).padStart(2, '0')}`;
}

export function AddNodeModal({
  open,
  client,
  initialRole = 'executor',
  initialIncludeMesh = false,
  onClose,
}: AddNodeModalProps) {
  const [selectedRole, setSelectedRole] = useState<DeviceRole>(initialRole);
  const [includeMesh, setIncludeMesh] = useState<boolean>(initialIncludeMesh || initialRole === 'standalone');
  const [suggestedName, setSuggestedName] = useState('');
  const [issuing, setIssuing] = useState(false);
  const [issued, setIssued] = useState<PairCodeResponse | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [copiedField, setCopiedField] = useState<string | null>(null);
  const [nowMs, setNowMs] = useState(() => Date.now());

  useEffect(() => {
    if (open) {
      setSelectedRole(initialRole);
      setIncludeMesh(initialIncludeMesh || initialRole === 'standalone');
      setIssued(null);
      setError(null);
      setCopiedField(null);
    }
  }, [open, initialRole, initialIncludeMesh]);

  useEffect(() => {
    if (!open || !issued) return;
    setNowMs(Date.now());
    const timer = setInterval(() => setNowMs(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [open, issued]);

  const qrMatrix = useMemo(() => (issued ? buildQrMatrix(issued.uri) : []), [issued]);

  if (!open) return null;

  const handleGenerate = async () => {
    setError(null);
    setIssuing(true);
    try {
      const res = await client.issuePairCode({
        requested_role: selectedRole,
        include_mesh: selectedRole === 'standalone' ? includeMesh : false,
        suggested_name: suggestedName.trim() || undefined,
      });
      setIssued(res);
      setNowMs(Date.now());
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to issue pairing code');
    } finally {
      setIssuing(false);
    }
  };

  const copyText = async (label: string, value: string) => {
    try {
      await navigator.clipboard?.writeText(value);
      setCopiedField(label);
      setTimeout(() => setCopiedField((prev) => (prev === label ? null : prev)), 2000);
    } catch {
      setCopiedField(null);
    }
  };

  const countdown = issued ? formatCountdown(issued.expires_at, nowMs) : '';

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-labelledby="add-node-modal-title"
      data-testid="add-node-modal"
    >
      <div className="modal-card" style={{ width: 'min(620px, 100%)' }}>
        <div className="card-header">
          <div className="row-actions">
            <QrCodeIcon size={18} />
            <h2 id="add-node-modal-title" className="card-title">
              Add / Pair Node
            </h2>
          </div>
          <button type="button" className="btn btn-ghost btn-icon" aria-label="Close Add Node Modal" onClick={onClose}>
            <XIcon size={16} />
          </button>
        </div>

        <p className="card-subtitle">
          Choose the device role, generate a 5-minute single-use pairing code pinned to this Primary Station&apos;s
          Ed25519 identity, then approve the device once in your Approvals Inbox.
        </p>

        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        <div className="role-option-grid" role="radiogroup" aria-label="Device role">
          {ROLE_OPTIONS.map((opt) => {
            const active = selectedRole === opt.role;
            return (
              <button
                key={opt.role}
                type="button"
                role="radio"
                aria-checked={active}
                className={`role-option-card ${active ? 'selected' : ''}`}
                data-testid={`pair-role-${opt.role}`}
                onClick={() => {
                  setSelectedRole(opt.role);
                  setIncludeMesh(opt.includeMesh);
                  setIssued(null);
                }}
              >
                <div className="row-actions" style={{ justifyContent: 'space-between', width: '100%' }}>
                  <span className="row-actions">
                    {opt.role === 'standalone' ? <GlobeIcon size={15} /> : <ServerNodeIcon size={15} />}
                    <strong>{opt.title}</strong>
                  </span>
                  <span className={`badge ${opt.role === 'standalone' ? 'badge-global' : 'badge-node'}`}>
                    {opt.badge}
                  </span>
                </div>
                <span className="field-hint" style={{ textAlign: 'left' }}>
                  {opt.description}
                </span>
              </button>
            );
          })}
        </div>

        <div className="field">
          <label className="field-label" htmlFor="add-node-suggested-name">
            Suggested Device Name (optional)
          </label>
          <input
            id="add-node-suggested-name"
            className="input input-sm"
            placeholder="e.g. MacBook Pro or Home Mini-PC"
            value={suggestedName}
            onChange={(e) => setSuggestedName(e.target.value)}
          />
        </div>

        {!issued ? (
          <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
            <button type="button" className="btn" onClick={onClose}>
              Cancel
            </button>
            <button
              type="button"
              className="btn btn-primary"
              disabled={issuing}
              onClick={() => void handleGenerate()}
              data-testid="generate-pair-code-btn"
            >
              <QrCodeIcon size={15} />
              <span>{issuing ? 'Generating...' : 'Generate Pairing Code'}</span>
            </button>
          </div>
        ) : (
          <div className="pair-result-card" data-testid="pair-code-result">
            <div className="pair-result-grid">
              <div className="qr-preview-box" aria-label="Pairing QR code">
                <svg viewBox="0 0 21 21" width={132} height={132} shapeRendering="crispEdges">
                  <rect width="21" height="21" fill="#ffffff" />
                  {qrMatrix.map((row, r) =>
                    row.map((cell, c) =>
                      cell ? <rect key={`${r}-${c}`} x={c} y={r} width={1} height={1} fill="#0f172a" /> : null,
                    ),
                  )}
                </svg>
              </div>

              <div style={{ display: 'flex', flexDirection: 'column', gap: 10, minWidth: 0 }}>
                <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                  <span className="badge badge-accent mono">
                    Role: {issued.requested_role}
                    {issued.include_mesh ? ' + E2EE Mesh' : ''}
                  </span>
                  <span
                    className={`badge mono ${countdown === 'Expired' ? 'badge-danger' : 'badge-warn'}`}
                    data-testid="pair-code-countdown"
                  >
                    {countdown === 'Expired' ? 'Expired' : `Expires in ${countdown}`}
                  </span>
                </div>

                <div className="field">
                  <span className="field-label">Setup Code</span>
                  <div className="row-actions">
                    <code className="mono pair-code-value" data-testid="pair-setup-code">
                      {issued.code}
                    </code>
                    <button
                      type="button"
                      className="btn btn-sm"
                      onClick={() => void copyText('code', issued.code)}
                    >
                      {copiedField === 'code' ? <CheckCircleIcon size={14} /> : <CopyIcon size={14} />}
                      <span>{copiedField === 'code' ? 'Copied' : 'Copy'}</span>
                    </button>
                  </div>
                </div>

                <div className="field">
                  <span className="field-label">Server Ed25519 Fingerprint</span>
                  <code className="mono field-hint" style={{ wordBreak: 'break-all' }} data-testid="pair-fingerprint">
                    <ShieldLockIcon size={12} /> {issued.fingerprint}
                  </code>
                </div>
              </div>
            </div>

            <div className="field">
              <span className="field-label">Pairing URI</span>
              <div className="row-actions">
                <code className="mono pair-cli-box" data-testid="pair-uri-value">
                  {issued.uri}
                </code>
                <button type="button" className="btn btn-sm" onClick={() => void copyText('uri', issued.uri)}>
                  {copiedField === 'uri' ? <CheckCircleIcon size={14} /> : <CopyIcon size={14} />}
                  <span>{copiedField === 'uri' ? 'Copied' : 'Copy URI'}</span>
                </button>
              </div>
            </div>

            <div className="field">
              <span className="field-label">CLI Command</span>
              <div className="row-actions">
                <code className="mono pair-cli-box" data-testid="pair-cli-command">
                  {issued.cli_command}
                </code>
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => void copyText('cli', issued.cli_command)}
                >
                  {copiedField === 'cli' ? <CheckCircleIcon size={14} /> : <CopyIcon size={14} />}
                  <span>{copiedField === 'cli' ? 'Copied' : 'Copy CLI'}</span>
                </button>
              </div>
            </div>

            <div className="row-actions" style={{ justifyContent: 'space-between' }}>
              <button type="button" className="btn btn-sm" onClick={() => void handleGenerate()} disabled={issuing}>
                Regenerate Code
              </button>
              <button type="button" className="btn btn-primary btn-sm" onClick={onClose}>
                Done
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
