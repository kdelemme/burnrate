import type { Timeseries, TimeseriesPoint } from '../api/types.ts';
import { formatCount, formatPercent, formatSli, formatUtcShort } from '../components/formatters.ts';

const esc = (s: string) => s.replace(/[&<>"]/g, (c) => `&#${c.charCodeAt(0)};`);

function row(label: string, value: string, color?: string): string {
  const dot = color
    ? `<span style="display:inline-block;width:8px;height:8px;border-radius:50%;background:${color};margin-right:6px"></span>`
    : '';
  return `<div style="display:flex;justify-content:space-between;gap:16px"><span>${dot}${esc(label)}</span><span style="font-variant-numeric:tabular-nums;font-weight:600">${esc(value)}</span></div>`;
}

/**
 * Shared tooltip for both charts: bucket range, bucket good/total and SLI,
 * rolling SLI and budget remaining at the hovered bucket.
 */
export function makeTooltipFormatter(
  ts: Timeseries,
  colors: { rolling: string; bucket: string; budget: string },
) {
  const byT = new Map<number, TimeseriesPoint>(ts.points.map((p) => [Date.parse(p.t), p]));
  return (params: unknown): string => {
    const first = (Array.isArray(params) ? params[0] : params) as
      { axisValue?: number; value?: unknown } | undefined;
    const t =
      typeof first?.axisValue === 'number'
        ? first.axisValue
        : Array.isArray(first?.value)
          ? Number(first.value[0])
          : NaN;
    const p = byT.get(t);
    if (!p) return '';
    const end = Math.min(t + ts.stepSeconds * 1000, Date.parse(ts.to));
    return [
      `<div style="font-weight:600;margin-bottom:4px">${formatUtcShort(t)} to ${formatUtcShort(end).slice(6)} UTC</div>`,
      row('Good / total', `${formatCount(p.good)} / ${formatCount(p.total)}`),
      row(
        'Bucket SLI',
        p.bucketSli == null ? 'no events' : formatSli(p.bucketSli, ts.objective),
        colors.bucket,
      ),
      row('Rolling SLI', formatSli(p.rollingSli, ts.objective), colors.rolling),
      row('Budget remaining', formatPercent(p.budgetRemaining, 1), colors.budget),
    ].join('');
  };
}
