import ReactEChartsCore from 'echarts-for-react/lib/core';
import type { EChartsOption } from 'echarts';
import { DETAIL_CHART_GROUP, echarts } from './echarts.ts';

/**
 * ECharts canvas for one time-series chart. Charts in the detail group share
 * the tooltip and axis pointer. `summary` is the accessible description.
 */
export function TimeChart({
  option,
  summary,
  height = 240,
}: {
  option: EChartsOption;
  summary: string;
  height?: number;
}) {
  return (
    <div role="img" aria-label={summary}>
      <ReactEChartsCore
        echarts={echarts}
        option={option}
        notMerge
        style={{ height, width: '100%' }}
        onChartReady={(inst) => {
          inst.group = DETAIL_CHART_GROUP;
          echarts.connect(DETAIL_CHART_GROUP);
        }}
      />
    </div>
  );
}
