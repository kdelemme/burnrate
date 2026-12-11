// Tree-shaken ECharts build: only what the SLO charts use.
import { LineChart } from 'echarts/charts';
import {
  GridComponent,
  LegendComponent,
  MarkAreaComponent,
  MarkLineComponent,
  TooltipComponent,
} from 'echarts/components';
import * as echarts from 'echarts/core';
import { CanvasRenderer } from 'echarts/renderers';

echarts.use([
  LineChart,
  GridComponent,
  LegendComponent,
  MarkAreaComponent,
  MarkLineComponent,
  TooltipComponent,
  CanvasRenderer,
]);

export { echarts };

/** Charts on the detail page share a group, so tooltips and pointers move together. */
export const DETAIL_CHART_GROUP = 'slo-detail';

export const CHART_COLORS = {
  ink: '#172033',
  ink2: '#586274',
  ink3: '#8a93a3',
  rule: '#e8ebf0',
  accent: '#1d5c96',
  bucket: '#8a93a3',
  ok: '#17784a',
  warn: '#8f5507',
  warnBand: 'rgba(208, 138, 30, 0.14)',
  bad: '#b0251b',
};

export const AXIS_LABEL = { color: CHART_COLORS.ink2, fontSize: 11, fontFamily: 'inherit' };

/** Same plot-area insets for every chart, so stacked time axes line up. */
export const CHART_GRID = { left: 72, right: 16, top: 16, bottom: 28 };
