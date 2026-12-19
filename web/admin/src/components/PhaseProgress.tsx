export function PhaseProgress({ label }: { label: string }) {
  return (
    <div className="phase-strip" role="status" aria-live="polite">
      <div className="phase-bar" aria-hidden="true" />
      <span>{label}</span>
    </div>
  );
}

export function CardSkeleton() {
  return (
    <div className="card" aria-busy="true" aria-label="Loading configuration">
      <div className="skeleton-line" style={{ width: '36%', height: 22 }} />
      <div className="skeleton-line" style={{ width: '64%' }} />
      <div className="grid-2">
        <div className="skeleton-line" style={{ height: 48 }} />
        <div className="skeleton-line" style={{ height: 48 }} />
      </div>
      <div className="skeleton-line" style={{ width: '82%' }} />
    </div>
  );
}
