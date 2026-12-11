import { useCallback } from 'react';
import { useSearchParams } from 'react-router';
import { STEPS, type Step } from '../api/types.ts';
import { RANGE_PRESETS, type RangePreset, type RangeSpec } from './range.ts';

// URL query parameters are the single source of truth for view state, so every
// view is shareable: ?asOf= (global), ?range= or ?from=&to=, ?step= (detail).

/** Parameters carried across pages (detail -> list -> detail). */
export const GLOBAL_PARAMS = ['asOf'] as const;

function validTime(v: string | null): string | undefined {
  if (!v) return undefined;
  const t = Date.parse(v);
  return Number.isNaN(t) ? undefined : new Date(t).toISOString();
}

/** Builds `path?<global params>` from the current search params. */
export function withGlobalParams(path: string, params: URLSearchParams): string {
  const keep = new URLSearchParams();
  for (const k of GLOBAL_PARAMS) {
    const v = params.get(k);
    if (v) keep.set(k, v);
  }
  const s = keep.toString();
  return s ? `${path}?${s}` : path;
}

/** Returns a function that appends the global params to a path. */
export function useLinkTo(): (path: string) => string {
  const [params] = useSearchParams();
  return useCallback((path: string) => withGlobalParams(path, params), [params]);
}

/** `?asOf=`: undefined means live (now). Invalid values are ignored. */
export function useAsOf(): [string | undefined, (v: string | undefined) => void] {
  const [params, setParams] = useSearchParams();
  const asOf = validTime(params.get('asOf'));
  const set = useCallback(
    (v: string | undefined) =>
      setParams((prev) => {
        const next = new URLSearchParams(prev);
        if (v) next.set('asOf', v);
        else next.delete('asOf');
        return next;
      }),
    [setParams],
  );
  return [asOf, set];
}

export function parseRange(params: URLSearchParams): RangeSpec {
  const from = validTime(params.get('from'));
  const to = validTime(params.get('to'));
  if (from && to && Date.parse(from) < Date.parse(to)) return { kind: 'custom', from, to };
  const r = params.get('range');
  if (r && (RANGE_PRESETS as readonly string[]).includes(r)) {
    return { kind: 'preset', preset: r as RangePreset };
  }
  return { kind: 'preset', preset: 'window' };
}

/** Chart range: `?range=<preset>` or `?from=&to=`; default = the SLO window. */
export function useRange(): [RangeSpec, (r: RangeSpec) => void] {
  const [params, setParams] = useSearchParams();
  const range = parseRange(params);
  const set = useCallback(
    (r: RangeSpec) =>
      setParams((prev) => {
        const next = new URLSearchParams(prev);
        next.delete('range');
        next.delete('from');
        next.delete('to');
        next.delete('step'); // a step valid for one range may not fit another
        if (r.kind === 'custom') {
          next.set('from', r.from);
          next.set('to', r.to);
        } else if (r.preset !== 'window') {
          next.set('range', r.preset);
        }
        return next;
      }),
    [setParams],
  );
  return [range, set];
}

/** `?step=`: undefined lets the server pick. */
export function useStep(): [Step | undefined, (s: Step | undefined) => void] {
  const [params, setParams] = useSearchParams();
  const raw = params.get('step');
  const step = raw && (STEPS as readonly string[]).includes(raw) ? (raw as Step) : undefined;
  const set = useCallback(
    (s: Step | undefined) =>
      setParams((prev) => {
        const next = new URLSearchParams(prev);
        if (s) next.set('step', s);
        else next.delete('step');
        return next;
      }),
    [setParams],
  );
  return [step, set];
}
