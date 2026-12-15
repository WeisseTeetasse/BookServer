export function ProgressBar({ value, tone }: { value: number; tone?: "ok" | "bad" | "muted" }) {
  return (
    <div className={`bar ${tone ? `bar-${tone}` : ""}`} role="progressbar" aria-valuenow={Math.round(value * 100)}>
      <div className="bar-fill" style={{ transform: `scaleX(${Math.min(Math.max(value, 0), 1)})` }} />
    </div>
  );
}
