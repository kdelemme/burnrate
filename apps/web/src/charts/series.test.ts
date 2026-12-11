import { describe, expect, test } from 'vitest';
import { makeTimeseries } from '../test/fixtures.ts';
import { sliAxis, sliAxisDigits, toChartSeries } from './series.ts';

describe('toChartSeries', () => {
  test('maps points to [t, value] pairs and keeps null gaps', () => {
    const s = toChartSeries(makeTimeseries());
    const t0 = Date.parse('2026-12-11T15:00:00Z');
    const t1 = Date.parse('2026-12-11T16:00:00Z');
    const t2 = Date.parse('2026-12-11T17:00:00Z');
    expect(s.bucket).toEqual([
      [t0, 0.999],
      [t1, null],
      [t2, 0.9],
    ]);
    // Rolling values and budget continue through a bucket gap.
    expect(s.rolling).toEqual([
      [t0, 0.9995],
      [t1, 0.9995],
      [t2, 0.998],
    ]);
    expect(s.budgetPct).toEqual([
      [t0, 50],
      [t1, 50],
      [t2, -100],
    ]);
    expect(s.xMin).toBe(Date.parse('2026-12-11T15:00:00Z'));
    expect(s.xMax).toBe(Date.parse('2026-12-11T17:45:00Z'));
  });

  test('null rolling values (no events in the whole window) stay null', () => {
    const s = toChartSeries(
      makeTimeseries({
        points: [
          {
            t: '2026-12-11T15:00:00Z',
            good: 0,
            total: 0,
            bucketSli: null,
            rollingSli: null,
            budgetRemaining: null,
          },
        ],
      }),
    );
    expect(s.rolling[0]?.[1]).toBeNull();
    expect(s.budgetPct[0]?.[1]).toBeNull();
  });
});

describe('sliAxis', () => {
  test('focuses on rolling SLI and objective, counting clipped bucket dips', () => {
    const s = toChartSeries(makeTimeseries());
    const focused = sliAxis(s, 0.999, false);
    expect(focused.max).toBe(1);
    expect(focused.min).toBeLessThan(0.998);
    expect(focused.min).toBeGreaterThan(0.99);
    expect(focused.clipped).toBe(1); // the 0.9 bucket
    const full = sliAxis(s, 0.999, true);
    expect(full.min).toBeLessThan(0.9);
    expect(full.clipped).toBe(0);
  });

  test('axis label digits grow as the span shrinks', () => {
    expect(sliAxisDigits(0.998)).toBe(3);
    expect(sliAxisDigits(0.99)).toBe(2);
    expect(sliAxisDigits(0.8)).toBe(1);
    expect(sliAxisDigits(0)).toBe(0);
  });
});
