import { formatBurnRate } from './formatters.ts';

/** Burn rate at which the default page alert fires (1h/5m windows). */
export const PAGE_BURN_RATE = 14.4;

/**
 * A burn rate. ≥ 1 spends the budget faster than the window allows and is
 * highlighted; ≥ 14.4 (the fast-burn page threshold) is marked strongly.
 */
export function BurnRate({ value, label }: { value: number | null | undefined; label?: string }) {
  const text = formatBurnRate(value);
  let cls = 'text-ink';
  let hint = 'Burning the budget slower than the window allows';
  if (value == null) {
    cls = 'text-ink-3';
    hint = 'No events in this window';
  } else if (value >= PAGE_BURN_RATE) {
    cls = 'bg-bad-tint text-bad font-semibold';
    hint = `At or above ${PAGE_BURN_RATE}, the fast-burn page threshold`;
  } else if (value >= 1) {
    cls = 'text-warn font-semibold';
    hint = 'Burning the budget faster than the window allows';
  }
  return (
    <span
      className={`inline-block rounded-sm px-1 tabular-nums ${cls}`}
      title={label ? `${label} burn rate: ${hint}` : hint}
    >
      {text}
    </span>
  );
}
