import { formatDistanceStrict } from 'date-fns';
import type { BudgetingMethod, SummaryStatus, TimeWindow } from '../api/types.ts';

// All times are shown in UTC, like the server (calendar windows are UTC too).

const DAY = 86400;

/** Truncates a date to the minute (the API's time resolution). */
export function floorToMinute(d: Date): Date {
  return new Date(Math.floor(d.getTime() / 60000) * 60000);
}

/** "2026-12-11 17:45 UTC" */
export function formatUtc(iso: string | Date | null | undefined, withZone = true): string {
  if (iso == null) return 'n/a';
  const d = typeof iso === 'string' ? new Date(iso) : iso;
  if (Number.isNaN(d.getTime())) return 'n/a';
  const s = d.toISOString().slice(0, 16).replace('T', ' ');
  return withZone ? s + ' UTC' : s;
}

/** "12-11 17:45" for chart tooltips and axes. */
export function formatUtcShort(ms: number): string {
  return new Date(ms).toISOString().slice(5, 16).replace('T', ' ');
}

/** Value for <input type="datetime-local"> interpreted as UTC. */
export function toUtcInputValue(iso: string): string {
  return new Date(iso).toISOString().slice(0, 16);
}

/** Parses a datetime-local value as UTC; undefined when incomplete. */
export function fromUtcInputValue(v: string): string | undefined {
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}/.test(v)) return undefined;
  const d = new Date(v.slice(0, 16) + ':00Z');
  return Number.isNaN(d.getTime()) ? undefined : d.toISOString();
}

/** Relative age, e.g. "2 minutes". */
export function formatAge(iso: string, now: Date): string {
  return formatDistanceStrict(new Date(iso), now);
}

/** Trims trailing zeros: 99.900 -> "99.9", 99.0 -> "99". */
function trimZeros(s: string): string {
  return s.includes('.') ? s.replace(/\.?0+$/, '') : s;
}

/** Objective as a percentage without trailing zeros: 0.999 -> "99.9%". */
export function formatObjective(target: number): string {
  return trimZeros((target * 100).toFixed(4)) + '%';
}

/**
 * A ratio as a percentage; null -> "n/a". `digits` decimals are kept (trailing
 * zeros included, so columns line up).
 */
export function formatPercent(v: number | null | undefined, digits = 1): string {
  if (v == null || !Number.isFinite(v)) return 'n/a';
  return (v * 100).toFixed(digits) + '%';
}

/** SLI with enough precision to compare against the objective. */
export function formatSli(v: number | null | undefined, objective: number): string {
  if (v == null) return 'n/a';
  // Two more decimals than the objective has (99.9% -> 99.931%).
  const objDigits = (trimZeros((objective * 100).toFixed(4)).split('.')[1] ?? '').length;
  return formatPercent(v, objDigits + 2);
}

/** Burn rate: null -> "n/a"; 2 decimals below 10, 1 below 1000, else integer. */
export function formatBurnRate(v: number | null | undefined): string {
  if (v == null || !Number.isFinite(v)) return 'n/a';
  if (v === 0) return '0';
  if (v < 10) return v.toFixed(2);
  if (v < 1000) return v.toFixed(1);
  return Math.round(v).toLocaleString('en-US');
}

export function formatCount(n: number): string {
  return n.toLocaleString('en-US');
}

/** Window length in seconds; 0 for calendar months or unparsable input. */
export function parseWindowSeconds(duration: string): number {
  const m = /^([1-9]\d*)([dw])$/.exec(duration);
  if (m) return Number(m[1]) * (m[2] === 'w' ? 7 : 1) * DAY;
  if (duration === '1w') return 7 * DAY;
  return 0;
}

export function formatWindow(w: TimeWindow): string {
  if (w.type === 'calendarAligned') {
    return w.duration === '1M'
      ? 'Calendar month'
      : w.duration === '1w'
        ? 'Calendar week'
        : w.duration;
  }
  return `Rolling ${w.duration}`;
}

export function formatMethod(m: BudgetingMethod): string {
  return m === 'occurrences' ? 'Occurrences' : 'Timeslices';
}

export const STATUS_LABEL: Record<SummaryStatus, string> = {
  VIOLATED: 'Violated',
  DEGRADING: 'Degrading',
  NO_DATA: 'No data',
  HEALTHY: 'Healthy',
};

/** Sort rank: most urgent first. */
export const STATUS_SEVERITY: Record<SummaryStatus, number> = {
  VIOLATED: 0,
  DEGRADING: 1,
  NO_DATA: 2,
  HEALTHY: 3,
};
