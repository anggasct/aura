import { useMemo, useRef, useState } from 'react';
import type {
  AttachmentUploadResponse,
  CommandCatalogResponse,
  DeliveryMode,
} from '../../api/types';
import {
  HistoryIcon,
  MicIcon,
  PaperclipIcon,
  SendIcon,
  SlidersIcon,
  StopCircleIcon,
  XIcon,
} from '../../components/Icons';

export interface ComposerSubmitPayload {
  text: string;
  tierHint: '' | 'fast' | 'deep';
  effortHint: '' | 'low' | 'medium' | 'high';
  skill: string;
  attachmentIds: string[];
}

interface ComposerProps {
  sessionId: string;
  turnActive: boolean;
  deliveryMode: DeliveryMode;
  catalog: CommandCatalogResponse;
  onChangeDeliveryMode: (mode: DeliveryMode) => Promise<void>;
  onUploadAttachment: (file: File) => Promise<AttachmentUploadResponse>;
  onSubmit: (payload: ComposerSubmitPayload) => Promise<void>;
  onCancelTurn: () => Promise<void>;
  onOpenRewind: () => void;
  onToggleTalk: () => void;
}

export function Composer({
  turnActive,
  deliveryMode,
  catalog,
  onChangeDeliveryMode,
  onUploadAttachment,
  onSubmit,
  onCancelTurn,
  onOpenRewind,
  onToggleTalk,
}: ComposerProps) {
  const [text, setText] = useState('');
  const [tierHint, setTierHint] = useState<'' | 'fast' | 'deep'>('');
  const [effortHint, setEffortHint] = useState<'' | 'low' | 'medium' | 'high'>('');
  const [skill, setSkill] = useState('');
  const [attachments, setAttachments] = useState<AttachmentUploadResponse[]>([]);
  const [tuneOpen, setTuneOpen] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [sending, setSending] = useState(false);
  const [slashIndex, setSlashIndex] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const slashSuggestions = useMemo(() => {
    if (!text.startsWith('/') || text.includes('\n')) return [];
    const query = text.slice(1).toLowerCase();
    const items: Array<{ command: string; usage?: string; summary: string }> = [];
    for (const c of catalog.commands || []) {
      items.push({ command: `/${c.name}`, usage: c.usage, summary: c.summary });
    }
    for (const g of catalog.groups || []) {
      for (const op of g.operations || []) {
        items.push({
          command: `/${g.name} ${op.name}`,
          usage: op.usage,
          summary: op.summary,
        });
      }
      if (!g.operations || g.operations.length === 0) {
        items.push({ command: `/${g.name}`, summary: g.summary || 'Operations group' });
      }
    }
    return items
      .filter((item) => item.command.slice(1).toLowerCase().includes(query) || item.summary.toLowerCase().includes(query))
      .slice(0, 8);
  }, [text, catalog]);

  const hasOverrides = Boolean(tierHint || effortHint || skill.trim() || attachments.length > 0);

  const handleFileChange = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setError(null);
    setUploading(true);
    try {
      const uploaded = await onUploadAttachment(file);
      setAttachments((prev) => [...prev, uploaded]);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Attachment upload failed');
    } finally {
      setUploading(false);
    }
  };

  const handleSend = async () => {
    if ((!text.trim() && attachments.length === 0) || sending) return;
    setError(null);
    setSending(true);
    const payload: ComposerSubmitPayload = {
      text: text.trim(),
      tierHint,
      effortHint,
      skill: skill.trim(),
      attachmentIds: attachments.map((a) => a.primary_artifact_id),
    };
    try {
      await onSubmit(payload);
      setText('');
      setAttachments([]);
      setTuneOpen(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to send message');
    } finally {
      setSending(false);
    }
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (slashSuggestions.length > 0) {
      if (e.key === 'ArrowDown') {
        e.preventDefault();
        setSlashIndex((i) => (i + 1) % slashSuggestions.length);
        return;
      }
      if (e.key === 'ArrowUp') {
        e.preventDefault();
        setSlashIndex((i) => (i - 1 + slashSuggestions.length) % slashSuggestions.length);
        return;
      }
      if (e.key === 'Tab') {
        e.preventDefault();
        const picked = slashSuggestions[slashIndex] || slashSuggestions[0];
        if (picked) setText(`${picked.command} `);
        return;
      }
    }
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      void handleSend();
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 6, position: 'relative' }}>
      {error && (
        <div className="banner banner-danger" role="alert">
          <span>{error}</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setError(null)}>
            Dismiss
          </button>
        </div>
      )}

      {slashSuggestions.length > 0 && (
        <div className="slash-popover" role="listbox" aria-label="Slash command suggestions" data-testid="slash-autocomplete">
          {slashSuggestions.map((item, idx) => (
            <button
              key={item.command}
              type="button"
              role="option"
              aria-selected={idx === slashIndex}
              className={`slash-item ${idx === slashIndex ? 'selected' : ''}`}
              onClick={() => setText(`${item.command} `)}
            >
              <span className="mono" style={{ fontWeight: 600, fontSize: 13 }}>
                {item.command}
              </span>
              <span className="field-hint">{item.summary}</span>
            </button>
          ))}
        </div>
      )}

      {tuneOpen && (
        <div className="tune-popover" role="dialog" aria-label="Tune turn overrides" data-testid="tune-popover">
          <div className="card-header">
            <strong style={{ fontSize: 13.5 }}>Tune Turn</strong>
            <button
              type="button"
              className="btn btn-ghost btn-icon"
              aria-label="Close Tune"
              onClick={() => setTuneOpen(false)}
            >
              <XIcon size={15} />
            </button>
          </div>

          <div className="field">
            <span className="field-label">Model Speed</span>
            <div className="segmented" role="group" aria-label="Model Speed">
              {(
                [
                  { id: 'fast', label: 'Fast' },
                  { id: '', label: 'Auto' },
                  { id: 'deep', label: 'Deep' },
                ] as const
              ).map((opt) => (
                <button
                  key={opt.label}
                  type="button"
                  className="segmented-btn"
                  aria-pressed={tierHint === opt.id}
                  onClick={() => setTierHint(opt.id)}
                >
                  {opt.label}
                </button>
              ))}
            </div>
          </div>

          <div className="field">
            <span className="field-label">Reasoning Effort</span>
            <div className="segmented" role="group" aria-label="Reasoning Effort">
              {(
                [
                  { id: '', label: 'Default' },
                  { id: 'low', label: 'Low' },
                  { id: 'medium', label: 'Medium' },
                  { id: 'high', label: 'High' },
                ] as const
              ).map((opt) => (
                <button
                  key={opt.label}
                  type="button"
                  className="segmented-btn"
                  aria-pressed={effortHint === opt.id}
                  onClick={() => setEffortHint(opt.id)}
                >
                  {opt.label}
                </button>
              ))}
            </div>
          </div>

          <div className="field">
            <span className="field-label">Follow-up Delivery</span>
            <div className="segmented" role="group" aria-label="Follow-up Delivery">
              {(['steer', 'queue', 'interrupt'] as const).map((m) => (
                <button
                  key={m}
                  type="button"
                  className="segmented-btn"
                  aria-pressed={deliveryMode === m}
                  onClick={() => void onChangeDeliveryMode(m)}
                >
                  {m.charAt(0).toUpperCase() + m.slice(1)}
                </button>
              ))}
            </div>
          </div>

          <div className="field">
            <label className="field-label" htmlFor="tune-skill-input">
              Pinned Skill
            </label>
            <input
              id="tune-skill-input"
              className="input input-sm mono"
              value={skill}
              onChange={(e) => setSkill(e.target.value)}
              placeholder="e.g. code-review"
            />
          </div>

          <div className="row-actions" style={{ justifyContent: 'space-between' }}>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => {
                setTuneOpen(false);
                onOpenRewind();
              }}
            >
              <HistoryIcon size={14} />
              <span>Checkpoints (/rewind)</span>
            </button>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => {
                setTierHint('');
                setEffortHint('');
                setSkill('');
              }}
            >
              Reset
            </button>
          </div>
        </div>
      )}

      {turnActive && (
        <div className="active-turn-bar" data-testid="active-turn-controls">
          <div className="row-actions">
            <span className="badge badge-accent">Turn Running</span>
            <div className="segmented" role="group" aria-label="Active delivery mode">
              {(['steer', 'queue', 'interrupt'] as const).map((m) => (
                <button
                  key={m}
                  type="button"
                  className="segmented-btn"
                  aria-pressed={deliveryMode === m}
                  onClick={() => void onChangeDeliveryMode(m)}
                >
                  {m.charAt(0).toUpperCase() + m.slice(1)}
                </button>
              ))}
            </div>
          </div>
          <button type="button" className="btn btn-danger btn-sm" onClick={() => void onCancelTurn()}>
            <StopCircleIcon size={15} />
            <span>Stop</span>
          </button>
        </div>
      )}

      {hasOverrides && (
        <div className="override-chips-row" data-testid="active-override-chips">
          {tierHint && (
            <span className="override-chip">
              <span>Speed: {tierHint}</span>
              <button type="button" aria-label="Remove speed override" onClick={() => setTierHint('')}>
                <XIcon size={12} />
              </button>
            </span>
          )}
          {effortHint && (
            <span className="override-chip">
              <span>Effort: {effortHint}</span>
              <button type="button" aria-label="Remove effort override" onClick={() => setEffortHint('')}>
                <XIcon size={12} />
              </button>
            </span>
          )}
          {skill.trim() && (
            <span className="override-chip mono">
              <span>skill:{skill.trim()}</span>
              <button type="button" aria-label="Remove pinned skill" onClick={() => setSkill('')}>
                <XIcon size={12} />
              </button>
            </span>
          )}
          {attachments.map((att) => (
            <span key={att.primary_artifact_id} className="override-chip mono">
              <span>{att.filename || att.primary_artifact_id}</span>
              <button
                type="button"
                aria-label={`Remove attachment ${att.filename || att.primary_artifact_id}`}
                onClick={() =>
                  setAttachments((prev) => prev.filter((a) => a.primary_artifact_id !== att.primary_artifact_id))
                }
              >
                <XIcon size={12} />
              </button>
            </span>
          ))}
        </div>
      )}

      <div className="composer-capsule" data-testid="composer-capsule">
        <input
          ref={fileInputRef}
          type="file"
          aria-label="Attach file"
          style={{ display: 'none' }}
          onChange={(e) => void handleFileChange(e)}
        />
        <button
          type="button"
          className="btn btn-ghost btn-icon"
          aria-label="Attach file"
          disabled={uploading}
          onClick={() => fileInputRef.current?.click()}
        >
          <PaperclipIcon size={17} />
        </button>

        <textarea
          className="composer-input"
          rows={1}
          aria-label="Message Aura"
          placeholder="Message Aura or type / for commands..."
          value={text}
          onChange={(e) => {
            setText(e.target.value);
            setSlashIndex(0);
          }}
          onKeyDown={handleKeyDown}
        />

        <button
          type="button"
          className="btn btn-ghost btn-sm"
          aria-label="Tune"
          aria-expanded={tuneOpen}
          onClick={() => setTuneOpen((v) => !v)}
        >
          <SlidersIcon size={15} />
          <span>Tune</span>
        </button>

        <button
          type="button"
          className="btn btn-ghost btn-icon"
          aria-label="Toggle Talk Mode"
          onClick={onToggleTalk}
        >
          <MicIcon size={17} />
        </button>

        <button
          type="button"
          className="btn btn-primary btn-icon"
          aria-label="Send message"
          disabled={sending || (!text.trim() && attachments.length === 0)}
          onClick={() => void handleSend()}
        >
          <SendIcon size={16} />
        </button>
      </div>
    </div>
  );
}
