import { formatPercent } from './formatters.ts';

/** Budget remaining below this share is DEGRADING (slo.DegradingBudgetThreshold). */
export const DEGRADING_THRESHOLD = 0.2;

/**
 * Error budget remaining as a zero-centred bar: the right half is the budget
 * left (0 to 100%), the left half the overspend (0 to −100%). Values are
 * clamped to [−100%, 100%]; an arrow marks clamped overspend. A tick marks
 * the 20% DEGRADING threshold.
 */
export function BudgetBar({
  value,
  width = 'w-32',
  showLabel = true,
}: {
  value: number | null | undefined;
  width?: string;
  showLabel?: boolean;
}) {
  const label = formatPercent(value, 1);
  const v = value == null ? null : Math.max(-1, Math.min(1, value));
  const clamped = value != null && value < -1;
  const fill =
    v == null ? '' : v <= 0 ? 'bg-bad' : v < DEGRADING_THRESHOLD ? 'bg-warn-fill' : 'bg-ok';
  const textCls =
    value == null
      ? 'text-ink-3'
      : value <= 0
        ? 'text-bad font-semibold'
        : value < DEGRADING_THRESHOLD
          ? 'text-warn font-semibold'
          : 'text-ink';

  return (
    <span className="inline-flex items-center gap-2">
      <span
        role="img"
        aria-label={`Error budget remaining ${label}`}
        className={`relative inline-block h-2.5 ${width} shrink-0 rounded-[2px] bg-rule-2`}
      >
        {v != null && v !== 0 && (
          <span
            className={`absolute top-0 h-full ${fill}`}
            style={
              v > 0 ? { left: '50%', width: `${v * 50}%` } : { right: '50%', width: `${-v * 50}%` }
            }
          />
        )}
        {/* 20% threshold tick */}
        <span
          aria-hidden
          className="absolute -top-0.5 h-3.5 w-px bg-warn"
          style={{ left: `${50 + DEGRADING_THRESHOLD * 50}%` }}
        />
        {/* zero line */}
        <span aria-hidden className="absolute -top-1 left-1/2 h-4.5 w-px bg-ink" />
        {clamped && (
          <span
            aria-hidden
            className="absolute top-1/2 -left-1.5 size-0 -translate-y-1/2 border-y-[5px] border-r-[6px] border-y-transparent border-r-bad"
          />
        )}
      </span>
      {showLabel && <span className={`w-16 text-right tabular-nums ${textCls}`}>{label}</span>}
    </span>
  );
}
