import type { EChartsOption } from 'echarts';
import { useMemo, useState } from 'react';
import type { Timeseries } from '../api/types.ts';
import { formatObjective, formatSli, formatUtcShort } from '../components/formatters.ts';
import { AXIS_LABEL, CHART_COLORS, CHART_GRID } from './echarts.ts';
import { sliAxis, sliAxisDigits, toChartSeries } from './series.ts';
import { TimeChart } from './TimeChart.tsx';
import { makeTooltipFormatter } from './tooltip.ts';

/**
 * SLI over time: the rolling SLI over the SLO window (solid), the per-bucket
 * SLI (thin, dotted; gaps where a bucket has no events) and the objective.
 */
export function SliHistoryChart({ ts }: { ts: Timeseries }) {
  const [fitBuckets, setFitBuckets] = useState(false);
  const s = useMemo(() => toChartSeries(ts), [ts]);
  const axis = sliAxis(s, ts.objective, fitBuckets);

  const option = useMemo<EChartsOption>(() => {
    const digits = sliAxisDigits(axis.min);
    return {
      animation: false,
      grid: { ...CHART_GRID, top: 28 },
      legend: {
        top: 0,
        left: CHART_GRID.left - 8,
        itemWidth: 18,
        itemHeight: 8,
        textStyle: { fontSize: 11, color: CHART_COLORS.ink2 },
        data: ['Rolling SLI', 'Per-bucket SLI'],
      },
      tooltip: {
        trigger: 'axis',
        axisPointer: { type: 'line', lineStyle: { color: CHART_COLORS.ink3 } },
        formatter: makeTooltipFormatter(ts, {
          rolling: CHART_COLORS.accent,
          bucket: CHART_COLORS.bucket,
          budget: CHART_COLORS.ink,
        }),
        textStyle: { fontSize: 12, color: CHART_COLORS.ink },
      },
      xAxis: {
        type: 'time',
        min: s.xMin,
        max: s.xMax,
        axisLabel: { ...AXIS_LABEL, formatter: (v: number) => formatUtcShort(v) },
        axisLine: { lineStyle: { color: CHART_COLORS.ink3 } },
        splitLine: { show: false },
      },
      yAxis: {
        type: 'value',
        min: axis.min,
        max: axis.max,
        axisLabel: { ...AXIS_LABEL, formatter: (v: number) => `${(v * 100).toFixed(digits)}%` },
        splitLine: { lineStyle: { color: CHART_COLORS.rule } },
      },
      series: [
        {
          name: 'Per-bucket SLI',
          type: 'line',
          data: s.bucket,
          showSymbol: false,
          connectNulls: false,
          clip: true,
          lineStyle: { width: 1, type: 'dotted', color: CHART_COLORS.bucket },
          itemStyle: { color: CHART_COLORS.bucket },
          z: 1,
        },
        {
          name: 'Rolling SLI',
          type: 'line',
          data: s.rolling,
          showSymbol: false,
          connectNulls: false,
          lineStyle: { width: 2, color: CHART_COLORS.accent },
          itemStyle: { color: CHART_COLORS.accent },
          z: 2,
          markLine: {
            silent: true,
            symbol: 'none',
            data: [{ yAxis: ts.objective }],
            lineStyle: { color: CHART_COLORS.bad, width: 1, type: 'dashed' },
            label: {
              show: true,
              position: 'insideEndTop',
              formatter: `Objective ${formatObjective(ts.objective)}`,
              color: CHART_COLORS.bad,
              fontSize: 11,
            },
          },
        },
      ],
    };
  }, [ts, s, axis.min, axis.max]);

  const last = [...ts.points].reverse().find((p) => p.rollingSli != null);
  const summary = `SLI history from ${formatUtcShort(s.xMin)} to ${formatUtcShort(
    s.xMax,
  )} UTC; latest rolling SLI ${formatSli(last?.rollingSli, ts.objective)} against an objective of ${formatObjective(
    ts.objective,
  )}.`;

  return (
    <div>
      <TimeChart option={option} summary={summary} />
      <div className="mt-1 flex items-center gap-3 text-[12px] text-ink-2">
        <label className="inline-flex items-center gap-1.5">
          <input
            type="checkbox"
            checked={fitBuckets}
            onChange={(e) => setFitBuckets(e.target.checked)}
          />
          Fit the axis to every bucket
        </label>
        {!fitBuckets && axis.clipped > 0 && (
          <span>
            {axis.clipped} {axis.clipped === 1 ? 'bucket dips' : 'buckets dip'} below the axis.
          </span>
        )}
      </div>
    </div>
  );
}
