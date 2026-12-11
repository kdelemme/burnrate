import type { Timeseries, TimeseriesPoint } from '../api/types.ts';

/** [time ms, value]; null breaks the line (ECharts treats it as missing). */
export type XY = [number, number | null];

export interface ChartSeries {
  /** Budget remaining in percent (1 = 100%). */
  budgetPct: XY[];
  /** Rolling SLI ratio over the window ending at each bucket. */
  rolling: XY[];
  /** Per-bucket SLI ratio; null for buckets without events (gaps). */
  bucket: XY[];
  /** Shared x range: effective from/to of the response. */
  xMin: number;
  xMax: number;
}

const finite = (v: number | null): number | null => (v != null && Number.isFinite(v) ? v : null);

/**
 * Maps timeseries points to chart series. Points stay at their bucket start;
 * nulls are kept so gaps render as breaks instead of being interpolated.
 */
export function toChartSeries(ts: Timeseries): ChartSeries {
  const budgetPct: XY[] = [];
  const rolling: XY[] = [];
  const bucket: XY[] = [];
  for (const p of ts.points) {
    const t = Date.parse(p.t);
    const b = finite(p.budgetRemaining);
    budgetPct.push([t, b == null ? null : b * 100]);
    rolling.push([t, finite(p.rollingSli)]);
    bucket.push([t, finite(p.bucketSli)]);
  }
  return { budgetPct, rolling, bucket, xMin: Date.parse(ts.from), xMax: Date.parse(ts.to) };
}

function minOf(xs: XY[]): number | undefined {
  let m: number | undefined;
  for (const [, v] of xs) if (v != null && (m === undefined || v < m)) m = v;
  return m;
}

/**
 * SLI axis bounds. By default the axis focuses on the rolling SLI and the
 * objective, so dips of single buckets do not flatten the rolling line; with
 * `includeBuckets` it fits every bucket. `clipped` counts buckets below the
 * focused axis.
 */
export function sliAxis(
  s: ChartSeries,
  objective: number,
  includeBuckets: boolean,
): { min: number; max: number; clipped: number } {
  const rollMin = minOf(s.rolling) ?? objective;
  let lo = Math.min(rollMin, objective);
  if (includeBuckets) lo = Math.min(lo, minOf(s.bucket) ?? lo);
  const pad = Math.max((1 - lo) * 0.25, (1 - objective) * 0.5);
  const min = Math.max(0, lo - pad);
  const clipped = s.bucket.filter(([, v]) => v != null && v < min).length;
  return { min, max: 1, clipped };
}

/** Axis label precision for an SLI axis span. */
export function sliAxisDigits(min: number): number {
  const span = 1 - min;
  if (span < 0.005) return 3;
  if (span < 0.05) return 2;
  if (span < 0.5) return 1;
  return 0;
}

/** Index of the point at time t (for tooltips). */
export function pointAt(points: TimeseriesPoint[], t: number): TimeseriesPoint | undefined {
  return points.find((p) => Date.parse(p.t) === t);
}
