import { ModalDialog } from './ModalDialog';

interface ConfirmDialogProps {
  title: string;
  body: string;
  confirmLabel: string;
  busy?: boolean;
  error?: string | null;
  onConfirm: () => void;
  onCancel: () => void;
}

export function ConfirmDialog({ title, body, confirmLabel, busy, error, onConfirm, onCancel }: ConfirmDialogProps) {
  const cancel = () => {
    if (!busy) onCancel();
  };

  return (
    <ModalDialog label={title} testId="confirm-dialog" style={{ maxWidth: 440 }} onDismiss={cancel}>
      <h3 className="modal-title">{title}</h3>
      <p className="modal-text">{body}</p>
      {error && (
        <div className="banner banner-danger" role="alert">
          <span>{error}</span>
        </div>
      )}
      <div className="modal-actions">
        <button type="button" className="btn" data-autofocus onClick={cancel} disabled={busy}>
          Cancel
        </button>
        <button type="button" className="btn btn-danger" onClick={onConfirm} disabled={busy}>
          {busy ? 'Deleting…' : confirmLabel}
        </button>
      </div>
    </ModalDialog>
  );
}
