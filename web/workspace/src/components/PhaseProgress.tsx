export function PhaseProgress({ label, elapsedLabel }: { label: string; elapsedLabel?: string }) {
  return (
    <div className="phase-strip" role="status">
      <div className="phase-bar" aria-hidden="true" />
      <span aria-live="polite">{label}</span>
      {elapsedLabel && (
        <span className="mono" aria-hidden="true" style={{ opacity: 0.72 }}>
          {elapsedLabel}
        </span>
      )}
    </div>
  );
}

export function CardSkeleton({ label = 'Loading workspace' }: { label?: string }) {
  return (
    <div className="card" aria-busy="true" aria-label={label}>
      <div className="skeleton-line" style={{ width: '36%', height: 22 }} />
      <div className="skeleton-line" style={{ width: '64%' }} />
      <div className="grid-2">
        <div className="skeleton-line" style={{ height: 44 }} />
        <div className="skeleton-line" style={{ height: 44 }} />
      </div>
      <div className="skeleton-line" style={{ width: '82%' }} />
    </div>
  );
}
