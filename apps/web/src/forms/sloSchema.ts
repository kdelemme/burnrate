import { z } from 'zod';
import type { FieldError, Slo, SloInput } from '../api/types.ts';

// Client-side mirror of internal/slo/validate.go (static rules only). The
// server remains the source of truth: it also checks SQL fragments, the source
// table and the database allowlist, and its 422 field errors are mapped onto
// the form (see serverFieldToFormPath).

export const MAX_NAME_LENGTH = 256;
export const MAX_DESCRIPTION_LENGTH = 4096;
export const MAX_FRAGMENT_LENGTH = 4096;
export const MAX_IDENTIFIER_LENGTH = 256;
export const MIN_ROLLING_DAYS = 1;
export const MAX_ROLLING_DAYS = 90;

/** Variants the server accepts today. Phase 6 adds timeslices and calendarAligned. */
export const SUPPORTED_WINDOW_TYPES = ['rolling'] as const;
export const SUPPORTED_BUDGETING_METHODS = ['occurrences'] as const;

/** Unicode code points, like Go's utf8.RuneCountInString. */
const runeCount = (s: string) => [...s].length;

const required = (label: string, max: number) =>
  z
    .string()
    .trim()
    .min(1, `${label} is required`)
    .refine((s) => runeCount(s) <= max, `${label} must be at most ${max} characters`);

const optional = (label: string, max: number) =>
  z
    .string()
    .trim()
    .refine((s) => runeCount(s) <= max, `${label} must be at most ${max} characters`);

/** Mirrors slo.ParseWindow: rolling Nd/Nw within 1–90 days; calendar 1w or 1M. */
export function windowDurationError(type: string, duration: string): string | undefined {
  const d = duration.trim();
  if (d === '') return 'Window is required';
  if (type === 'calendarAligned') {
    return d === '1w' || d === '1M' ? undefined : 'Calendar-aligned window must be 1w or 1M';
  }
  if (type !== 'rolling') return undefined;
  const m = /^([1-9]\d*)([dw])$/.exec(d);
  if (!m) return 'Rolling window must look like 30d or 4w';
  const days = Number(m[1]) * (m[2] === 'w' ? 7 : 1);
  if (days < MIN_ROLLING_DAYS || days > MAX_ROLLING_DAYS) {
    return `Rolling window must be between ${MIN_ROLLING_DAYS} and ${MAX_ROLLING_DAYS} days`;
  }
  return undefined;
}

/** Objective percentage -> ratio, rounded to avoid binary noise (99.9 -> 0.999). */
export function percentToTarget(pct: number): number {
  return Number((pct / 100).toPrecision(12));
}

export function targetToPercent(target: number): number {
  return Number((target * 100).toPrecision(12));
}

export const indicatorSchema = z.object({
  source: z.object({
    table: required('Source table', MAX_IDENTIFIER_LENGTH),
    timestampField: required('Timestamp column', MAX_IDENTIFIER_LENGTH),
  }),
  filter: optional('Filter', MAX_FRAGMENT_LENGTH),
  good: required('Good events', MAX_FRAGMENT_LENGTH),
  total: required('Total events', MAX_FRAGMENT_LENGTH),
});

export const sloFormSchema = z
  .object({
    name: required('Name', MAX_NAME_LENGTH),
    description: optional('Description', MAX_DESCRIPTION_LENGTH),
    indicator: indicatorSchema,
    objective: z.object({
      // Entered as a percentage; the API takes a ratio in (0, 1).
      targetPercent: z
        .number({ error: 'Objective is required' })
        .refine((v) => Number.isFinite(v), 'Objective is required')
        .refine(
          (v) => v > 0 && v < 100 && percentToTarget(v) > 0 && percentToTarget(v) < 1,
          'Objective must be greater than 0% and less than 100%',
        ),
    }),
    timeWindow: z.object({
      type: z.enum(['rolling', 'calendarAligned'], { error: 'Window type is required' }),
      duration: z.string(),
    }),
    budgetingMethod: z.enum(['occurrences', 'timeslices'], {
      error: 'Budgeting method is required',
    }),
  })
  .superRefine((v, ctx) => {
    const durErr = windowDurationError(v.timeWindow.type, v.timeWindow.duration);
    if (durErr) ctx.addIssue({ code: 'custom', path: ['timeWindow', 'duration'], message: durErr });
    // Phase 2 gate (validate.go notSupportedYet); Phase 6 removes these two checks.
    if (!(SUPPORTED_WINDOW_TYPES as readonly string[]).includes(v.timeWindow.type)) {
      ctx.addIssue({
        code: 'custom',
        path: ['timeWindow', 'type'],
        message: 'Calendar-aligned windows are not supported yet',
      });
    }
    if (!(SUPPORTED_BUDGETING_METHODS as readonly string[]).includes(v.budgetingMethod)) {
      ctx.addIssue({
        code: 'custom',
        path: ['budgetingMethod'],
        message: 'Timeslices budgeting is not supported yet',
      });
    }
  });

export type SloFormValues = z.input<typeof sloFormSchema>;

export const DEFAULT_FORM_VALUES: SloFormValues = {
  name: '',
  description: '',
  indicator: {
    source: { table: 'logs.http_requests', timestampField: 'timestamp' },
    filter: '',
    good: '',
    total: '1',
  },
  objective: { targetPercent: 99.9 },
  timeWindow: { type: 'rolling', duration: '30d' },
  budgetingMethod: 'occurrences',
};

export function sloToFormValues(slo: Slo): SloFormValues {
  return {
    name: slo.name,
    description: slo.description,
    indicator: {
      source: { ...slo.indicator.source },
      filter: slo.indicator.filter,
      good: slo.indicator.good,
      total: slo.indicator.total,
    },
    objective: { targetPercent: targetToPercent(slo.objective.target) },
    timeWindow: { ...slo.timeWindow },
    budgetingMethod: slo.budgetingMethod,
  };
}

/** Form values -> API body. Strings are trimmed like slo.Normalize. */
export function formValuesToInput(v: SloFormValues): SloInput {
  return {
    name: v.name.trim(),
    description: v.description.trim(),
    indicator: {
      source: {
        table: v.indicator.source.table.trim(),
        timestampField: v.indicator.source.timestampField.trim(),
      },
      filter: v.indicator.filter.trim(),
      good: v.indicator.good.trim(),
      total: v.indicator.total.trim(),
    },
    objective: { target: percentToTarget(v.objective.targetPercent) },
    timeWindow: { type: v.timeWindow.type, duration: v.timeWindow.duration.trim() },
    budgetingMethod: v.budgetingMethod,
  };
}

/** Indicator fields that create a new revision (and a backfill) when changed. */
export function indicatorChanged(
  a: SloFormValues['indicator'],
  b: SloFormValues['indicator'],
): boolean {
  const n = (i: SloFormValues['indicator']) =>
    [i.source.table, i.source.timestampField, i.filter, i.good, i.total]
      .map((s) => s.trim())
      .join('\u0000');
  return n(a) !== n(b);
}

/** Form field paths a server error can be shown on. */
export type FormPath =
  | 'name'
  | 'description'
  | 'indicator.source.table'
  | 'indicator.source.timestampField'
  | 'indicator.filter'
  | 'indicator.good'
  | 'indicator.total'
  | 'objective.targetPercent'
  | 'timeWindow.type'
  | 'timeWindow.duration'
  | 'budgetingMethod';

const DIRECT: ReadonlySet<string> = new Set<FormPath>([
  'name',
  'description',
  'indicator.source.table',
  'indicator.source.timestampField',
  'indicator.filter',
  'indicator.good',
  'indicator.total',
  'timeWindow.type',
  'timeWindow.duration',
  'budgetingMethod',
]);

/**
 * Maps a server field path (validate.go Field* constants) to a form field, or
 * undefined for errors that belong to no single field (e.g. "indicator" for a
 * failed preview query, "objective.timeslice").
 */
export function serverFieldToFormPath(field: string): FormPath | undefined {
  if (field === 'objective.target') return 'objective.targetPercent';
  if (DIRECT.has(field)) return field as FormPath;
  return undefined;
}

/** Splits server field errors into per-field messages and the rest. */
export function mapServerErrors(errors: FieldError[]): {
  fields: Partial<Record<FormPath, string>>;
  other: FieldError[];
} {
  const fields: Partial<Record<FormPath, string>> = {};
  const other: FieldError[] = [];
  for (const e of errors) {
    const path = serverFieldToFormPath(e.field);
    if (path) fields[path] = fields[path] ? `${fields[path]}; ${e.message}` : e.message;
    else other.push(e);
  }
  return { fields, other };
}
