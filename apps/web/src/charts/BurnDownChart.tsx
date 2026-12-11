import type { EChartsOption } from 'echarts';
import { useMemo } from 'react';
import type { Timeseries } from '../api/types.ts';
import { DEGRADING_THRESHOLD } from '../components/BudgetBar.tsx';
import { formatPercent, formatUtcShort } from '../components/formatters.ts';
import { AXIS_LABEL, CHART_COLORS, CHART_GRID } from './echarts.ts';
import { toChartSeries } from './series.ts';
import { TimeChart } from './TimeChart.tsx';
import { makeTooltipFormatter } from './tooltip.ts';

/**
 * Error budget remaining over time, in percent, with the zero line (budget
 * exhausted) and the DEGRADING band (below 20%). Buckets with no events in
 * the whole window are breaks. Phase 7 adds alert markers here.
 */
export function BurnDownChart({ ts }: { ts: Timeseries }) {
  const option = useMemo<EChartsOption>(() => {
    const s = toChartSeries(ts);
    return {
      animation: false,
      grid: CHART_GRID,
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
        // Always show 0..100%; grow beyond for overspend.
        min: (v: { min: number }) => Math.min(0, Math.floor(v.min / 10) * 10),
        max: (v: { max: number }) => Math.max(100, Math.ceil(v.max / 10) * 10),
        axisLabel: { ...AXIS_LABEL, formatter: (v: number) => `${v}%` },
        splitLine: { lineStyle: { color: CHART_COLORS.rule } },
      },
      series: [
        {
          name: 'Budget remaining',
          type: 'line',
          data: s.budgetPct,
          showSymbol: false,
          connectNulls: false,
          lineStyle: { width: 2, color: CHART_COLORS.ink },
          itemStyle: { color: CHART_COLORS.ink },
          markArea: {
            silent: true,
            data: [
              [
                {
                  yAxis: 0,
                  itemStyle: { color: CHART_COLORS.warnBand },
                  label: {
                    show: true,
                    position: 'insideTopLeft',
                    color: CHART_COLORS.warn,
                    fontSize: 11,
                    formatter: 'Degrading',
                  },
                },
                { yAxis: DEGRADING_THRESHOLD * 100 },
              ],
            ],
          },
          markLine: {
            silent: true,
            symbol: 'none',
            data: [{ yAxis: 0 }],
            lineStyle: { color: CHART_COLORS.bad, width: 1.5, type: 'solid' },
            label: {
              show: true,
              position: 'insideEndTop',
              formatter: 'Exhausted',
              color: CHART_COLORS.bad,
              fontSize: 11,
            },
          },
        },
      ],
    };
  }, [ts]);

  const last = [...ts.points].reverse().find((p) => p.budgetRemaining != null);
  const summary = `Error budget remaining from ${formatUtcShort(Date.parse(ts.from))} to ${formatUtcShort(
    Date.parse(ts.to),
  )} UTC; latest ${formatPercent(last?.budgetRemaining, 1)}.`;
  return <TimeChart option={option} summary={summary} />;
}
