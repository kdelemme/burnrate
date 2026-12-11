import {
  keepPreviousData,
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient,
} from '@tanstack/react-query';
import { resolveRange, type RangeSpec } from '../lib/range.ts';
import { apiRequest } from './client.ts';
import type {
  Indicator,
  PreviewResult,
  Slo,
  SloInput,
  SloList,
  Step,
  Summary,
  SummaryList,
  Timeseries,
} from './types.ts';

/** Live views refresh at the worker's cadence. */
export const LIVE_REFETCH_MS = 60_000;

/** Views of a revision that is still backfilling change every worker cycle. */
export const BACKFILL_REFETCH_MS = 10_000;

const isBackfilling = (v: { backfilling: boolean; dataUntil: string | null }) =>
  v.backfilling || v.dataUntil === null;

export const queryKeys = {
  slos: ['slos'] as const,
  slo: (id: string) => ['slos', id] as const,
  summaries: (asOf?: string) => ['summaries', asOf ?? 'live'] as const,
  summary: (id: string, asOf?: string) => ['summary', id, asOf ?? 'live'] as const,
  timeseries: (id: string, range: RangeSpec, asOf?: string, step?: Step) =>
    ['timeseries', id, range, asOf ?? 'live', step ?? 'auto'] as const,
  validate: (ind: Indicator) => ['validate', ind] as const,
};

export function useSlos() {
  return useQuery({
    queryKey: queryKeys.slos,
    queryFn: ({ signal }) => apiRequest<SloList>('/slos', { signal }),
    select: (d) => d.items,
  });
}

export function useSlo(id: string) {
  return useQuery({
    queryKey: queryKeys.slo(id),
    queryFn: ({ signal }) => apiRequest<Slo>(`/slos/${encodeURIComponent(id)}`, { signal }),
    enabled: id !== '',
    // Rollup status moves while a backfill runs.
    refetchInterval: (q) =>
      q.state.data?.status?.rollup && !q.state.data.status.rollup.backfillComplete ? 10_000 : false,
  });
}

/** All summaries; refetched every minute when live (asOf unset). */
export function useSummaries(asOf?: string) {
  return useQuery({
    queryKey: queryKeys.summaries(asOf),
    queryFn: ({ signal }) => apiRequest<SummaryList>('/slos/summary', { query: { asOf }, signal }),
    refetchInterval: (q) =>
      q.state.data?.items.some(isBackfilling)
        ? BACKFILL_REFETCH_MS
        : asOf
          ? false
          : LIVE_REFETCH_MS,
    placeholderData: keepPreviousData,
  });
}

export function useSummary(id: string, asOf?: string) {
  return useQuery({
    queryKey: queryKeys.summary(id, asOf),
    queryFn: ({ signal }) =>
      apiRequest<Summary>(`/slos/${encodeURIComponent(id)}/summary`, { query: { asOf }, signal }),
    refetchInterval: (q) =>
      q.state.data && isBackfilling(q.state.data)
        ? BACKFILL_REFETCH_MS
        : asOf
          ? false
          : LIVE_REFETCH_MS,
    placeholderData: keepPreviousData,
  });
}

/**
 * Chart data. Preset ranges are resolved at fetch time, so a live view keeps
 * moving on refetch; `step` undefined lets the server pick.
 */
export function useTimeseries(id: string, range: RangeSpec, asOf?: string, step?: Step) {
  const live = !asOf && range.kind === 'preset';
  return useQuery({
    queryKey: queryKeys.timeseries(id, range, asOf, step),
    queryFn: ({ signal }) =>
      apiRequest<Timeseries>(`/slos/${encodeURIComponent(id)}/timeseries`, {
        query: { ...resolveRange(range, asOf, new Date()), step },
        signal,
      }),
    refetchInterval: (q) =>
      q.state.data && isBackfilling(q.state.data)
        ? BACKFILL_REFETCH_MS
        : live
          ? LIVE_REFETCH_MS
          : false,
    placeholderData: keepPreviousData,
  });
}

/**
 * Validates an indicator and previews its last-hour counts. Pass null to
 * disable (e.g. while required fields are empty). Errors are ApiErrors whose
 * fieldErrors point at the failing fragment.
 */
export function useValidateIndicator(indicator: Indicator | null) {
  return useQuery({
    queryKey: queryKeys.validate(indicator ?? emptyIndicator),
    queryFn: ({ signal }) =>
      apiRequest<PreviewResult>('/slos/validate', { method: 'POST', body: indicator, signal }),
    enabled: indicator !== null,
    retry: false,
    staleTime: 30_000,
  });
}

const emptyIndicator: Indicator = {
  source: { table: '', timestampField: '' },
  filter: '',
  good: '',
  total: '',
};

/** Drops every cached view of an SLO (or of all SLOs) after a write. */
export function invalidateSloViews(qc: QueryClient, id?: string) {
  void qc.invalidateQueries({ queryKey: queryKeys.slos });
  void qc.invalidateQueries({ queryKey: ['summaries'] });
  void qc.invalidateQueries({ queryKey: id ? ['summary', id] : ['summary'] });
  void qc.invalidateQueries({ queryKey: id ? ['timeseries', id] : ['timeseries'] });
}

export function useCreateSlo() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: SloInput) => apiRequest<Slo>('/slos', { method: 'POST', body: input }),
    onSuccess: (slo) => {
      qc.setQueryData(queryKeys.slo(slo.id), slo);
      invalidateSloViews(qc);
    },
  });
}

export function useUpdateSlo(id: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: SloInput) =>
      apiRequest<Slo>(`/slos/${encodeURIComponent(id)}`, { method: 'PUT', body: input }),
    onSuccess: (slo) => {
      qc.setQueryData(queryKeys.slo(id), slo);
      invalidateSloViews(qc, id);
    },
  });
}

export function useDeleteSlo() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      apiRequest<void>(`/slos/${encodeURIComponent(id)}`, { method: 'DELETE' }),
    // Only the list views are refreshed: the deleted SLO's own queries may
    // still be mounted until the page navigates away and would refetch a 404.
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: queryKeys.slos, exact: true });
      void qc.invalidateQueries({ queryKey: ['summaries'] });
    },
  });
}

/** POST /slos/{id}/backfill: 202 with the SLO and its reset rollup status. */
export function useForceBackfill(id: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () =>
      apiRequest<Slo>(`/slos/${encodeURIComponent(id)}/backfill`, { method: 'POST' }),
    onSuccess: (slo) => {
      qc.setQueryData(queryKeys.slo(id), slo);
      invalidateSloViews(qc, id);
    },
  });
}
