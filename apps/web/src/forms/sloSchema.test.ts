import { describe, expect, test } from 'vitest';
import {
  DEFAULT_FORM_VALUES,
  formValuesToInput,
  indicatorChanged,
  mapServerErrors,
  percentToTarget,
  sloFormSchema,
  sloToFormValues,
  targetToPercent,
  windowDurationError,
  type SloFormValues,
} from './sloSchema.ts';
import { makeSlo } from '../test/fixtures.ts';

const valid: SloFormValues = {
  ...DEFAULT_FORM_VALUES,
  name: 'Checkout errors',
  indicator: { ...DEFAULT_FORM_VALUES.indicator, good: 'status < 500' },
};

function issues(v: SloFormValues): Record<string, string> {
  const r = sloFormSchema.safeParse(v);
  if (r.success) return {};
  return Object.fromEntries(r.error.issues.map((i) => [i.path.join('.'), i.message]));
}

describe('sloFormSchema mirrors internal/slo/validate.go', () => {
  test('accepts a valid definition', () => {
    expect(issues(valid)).toEqual({});
  });

  test('name: required after trimming, at most 256 code points', () => {
    expect(issues({ ...valid, name: '   ' })).toHaveProperty('name', 'Name is required');
    expect(issues({ ...valid, name: 'é'.repeat(256) })).toEqual({});
    expect(issues({ ...valid, name: 'é'.repeat(257) })).toHaveProperty('name');
  });

  test('description: optional, at most 4096', () => {
    expect(issues({ ...valid, description: '' })).toEqual({});
    expect(issues({ ...valid, description: 'x'.repeat(4097) })).toHaveProperty('description');
  });

  test('indicator: table, timestamp, good and total required; filter optional; length limits', () => {
    const ind = valid.indicator;
    const out = issues({
      ...valid,
      indicator: { source: { table: '', timestampField: ' ' }, filter: '', good: '', total: '' },
    });
    expect(Object.keys(out).sort()).toEqual([
      'indicator.good',
      'indicator.source.table',
      'indicator.source.timestampField',
      'indicator.total',
    ]);
    expect(
      issues({
        ...valid,
        indicator: { ...ind, source: { ...ind.source, table: 'x'.repeat(257) } },
      }),
    ).toHaveProperty('indicator.source.table');
    expect(issues({ ...valid, indicator: { ...ind, filter: 'x'.repeat(4097) } })).toHaveProperty(
      'indicator.filter',
    );
    expect(issues({ ...valid, indicator: { ...ind, good: 'x'.repeat(4097) } })).toHaveProperty(
      'indicator.good',
    );
    expect(issues({ ...valid, indicator: { ...ind, good: 'x'.repeat(4096) } })).toEqual({});
  });

  test('objective: strictly between 0% and 100%', () => {
    for (const bad of [0, 100, -1, 101, Number.NaN]) {
      expect(issues({ ...valid, objective: { targetPercent: bad } })).toHaveProperty(
        'objective.targetPercent',
      );
    }
    for (const ok of [0.001, 50, 99.9, 99.999]) {
      expect(issues({ ...valid, objective: { targetPercent: ok } })).toEqual({});
    }
  });

  test('window: rolling Nd/Nw within 1–90 days (ParseWindow)', () => {
    for (const ok of ['1d', '7d', '30d', '90d', '1w', '4w', '12w']) {
      expect(windowDurationError('rolling', ok)).toBeUndefined();
    }
    for (const bad of ['', '0d', '91d', '13w', '30', 'd', '030d', '+3d', '1M', '1h', '1.5d']) {
      expect(windowDurationError('rolling', bad)).toBeDefined();
    }
    expect(windowDurationError('calendarAligned', '1M')).toBeUndefined();
    expect(windowDurationError('calendarAligned', '1w')).toBeUndefined();
    expect(windowDurationError('calendarAligned', '2w')).toBeDefined();
    expect(issues({ ...valid, timeWindow: { type: 'rolling', duration: '91d' } })).toHaveProperty(
      'timeWindow.duration',
    );
  });

  test('not supported yet: calendar-aligned windows and timeslices (Phase 6 lifts)', () => {
    expect(
      issues({ ...valid, timeWindow: { type: 'calendarAligned', duration: '1M' } }),
    ).toHaveProperty('timeWindow.type');
    expect(issues({ ...valid, budgetingMethod: 'timeslices' })).toHaveProperty('budgetingMethod');
  });
});

describe('conversions', () => {
  test('percent <-> ratio without binary noise', () => {
    expect(percentToTarget(99.9)).toBe(0.999);
    expect(percentToTarget(99.95)).toBe(0.9995);
    expect(targetToPercent(0.999)).toBe(99.9);
    expect(targetToPercent(0.9999)).toBe(99.99);
  });

  test('round-trips an SLO and trims strings', () => {
    const slo = makeSlo();
    const v = sloToFormValues(slo);
    expect(v.objective.targetPercent).toBe(99.9);
    const input = formValuesToInput({ ...v, name: '  API availability  ' });
    expect(input).toEqual({
      name: slo.name,
      description: slo.description,
      indicator: slo.indicator,
      objective: { target: 0.999 },
      timeWindow: slo.timeWindow,
      budgetingMethod: 'occurrences',
    });
  });

  test('indicatorChanged ignores surrounding whitespace', () => {
    const a = valid.indicator;
    expect(indicatorChanged(a, { ...a, good: ` ${a.good} ` })).toBe(false);
    expect(indicatorChanged(a, { ...a, good: 'status < 400' })).toBe(true);
  });

  test('maps server field errors onto form fields', () => {
    const { fields, other } = mapServerErrors([
      { field: 'indicator.good', code: 'column_not_found', message: 'Unknown column nope' },
      { field: 'objective.target', code: 'out_of_range', message: 'out of range' },
      { field: 'indicator', code: 'query_failed', message: 'preview failed' },
    ]);
    expect(fields).toEqual({
      'indicator.good': 'Unknown column nope',
      'objective.targetPercent': 'out of range',
    });
    expect(other.map((o) => o.field)).toEqual(['indicator']);
  });
});
