import { STEPS, type Step } from '../api/types.ts';
import { floorToMinute, parseWindowSeconds } from '../components/formatters.ts';

/** Chart range presets; `window` is the SLO window (the server default). */
export const RANGE_PRESETS = ['1h', '24h', '7d', '30d', 'window'] as const;
export type RangePreset = (typeof RANGE_PRESETS)[number];

/**
 * The chart range as stored in the URL. Presets are relative to the as-of
 * time (or now when live) and stored as `?range=`, so a shared live link keeps
 * moving; custom ranges are absolute and stored as `?from=&to=`.
 */
export type RangeSpec =
  { kind: 'preset'; preset: RangePreset } | { kind: 'custom'; from: string; to: string };

const PRESET_SECONDS: Record<Exclude<RangePreset, 'window'>, number> = {
  '1h': 3600,
  '24h': 86400,
  '7d': 7 * 86400,
  '30d': 30 * 86400,
};

export function presetSeconds(preset: RangePreset, windowSeconds: number): number {
  return preset === 'window' ? windowSeconds : PRESET_SECONDS[preset];
}

/**
 * Resolves a range to the timeseries query parameters. The window preset sends
 * no `from` so the server picks `to − window`; live ranges send no `to` so the
 * server uses now (capped at its data edge).
 */
export function resolveRange(
  spec: RangeSpec,
  asOf: string | undefined,
  now: Date,
): { from?: string; to?: string } {
  if (spec.kind === 'custom') return { from: spec.from, to: spec.to };
  if (spec.preset === 'window') return { to: asOf };
  const end = asOf ? new Date(asOf) : floorToMinute(now);
  const from = new Date(end.getTime() - PRESET_SECONDS[spec.preset] * 1000);
  return { from: from.toISOString(), to: asOf };
}

const STEP_SECONDS: Record<Step, number> = {
  '1m': 60,
  '5m': 300,
  '15m': 900,
  '1h': 3600,
  '6h': 21600,
  '1d': 86400,
};

export function stepSeconds(step: Step): number {
  return STEP_SECONDS[step];
}

/** Mirrors the server's MaxPoints. */
export const MAX_POINTS = 1000;

/**
 * Steps the server accepts for a range of `rangeSeconds` and an SLO window:
 * the step must divide the window and give at most MAX_POINTS buckets (one
 * extra bucket is allowed for an unaligned start).
 */
export function allowedSteps(rangeSeconds: number, windowDuration: string): Step[] {
  const windowSec = parseWindowSeconds(windowDuration);
  return STEPS.filter((s) => {
    const sec = STEP_SECONDS[s];
    if (windowSec > 0 && windowSec % sec !== 0) return false;
    return Math.ceil(rangeSeconds / sec) + 1 <= MAX_POINTS;
  });
}

/** Seconds covered by a range spec (custom ranges use their bounds). */
export function rangeSeconds(spec: RangeSpec, windowDuration: string): number {
  if (spec.kind === 'custom') {
    return Math.max(0, (Date.parse(spec.to) - Date.parse(spec.from)) / 1000);
  }
  return presetSeconds(spec.preset, parseWindowSeconds(windowDuration));
}
