import type { Slo, Summary, Timeseries } from '../api/types.ts';

export const NOW = '2026-12-11T17:45:00Z';

export function makeSlo(over: Partial<Slo> = {}): Slo {
  return {
    id: '01a2661d-4f6d-7180-a1ce-899542044d34',
    revision: 1,
    name: 'API availability',
    description: '99.9% of api requests are not 5xx over 30 days',
    indicator: {
      source: { table: 'logs.http_requests', timestampField: 'timestamp' },
      filter: "service = 'api'",
      good: 'status < 500',
      total: '1',
    },
    objective: { target: 0.999 },
    timeWindow: { type: 'rolling', duration: '30d' },
    budgetingMethod: 'occurrences',
    createdAt: '2026-12-11T17:18:46.637Z',
    updatedAt: '2026-12-11T17:18:46.637Z',
    status: { rollup: { revision: 1, processedUntil: NOW, backfillComplete: true } },
    ...over,
  };
}

export function makeSummary(over: Partial<Summary> = {}): Summary {
  return {
    sloId: '01a2661d-4f6d-7180-a1ce-899542044d34',
    revision: 1,
    backfilling: false,
    asOf: NOW,
    dataUntil: NOW,
    windowStart: '2026-11-11T17:45:00Z',
    objective: 0.999,
    good: 8633851,
    total: 8639846,
    sli: 0.9993061218915245,
    budgetRemaining: 0.3061218915244577,
    // Alphabetical, as the API sends them.
    burnRates: {
      '1h': 15.873015873015914,
      '24h': 1.8495428096425555,
      '5m': 0,
      '6h': 3.080919025711168,
    },
    status: 'HEALTHY',
    ...over,
  };
}

export function makeTimeseries(over: Partial<Timeseries> = {}): Timeseries {
  return {
    sloId: '01a2661d-4f6d-7180-a1ce-899542044d34',
    revision: 1,
    backfilling: false,
    dataUntil: NOW,
    from: '2026-12-11T15:00:00Z',
    to: '2026-12-11T17:45:00Z',
    step: '1h',
    stepSeconds: 3600,
    objective: 0.999,
    points: [
      {
        t: '2026-12-11T15:00:00Z',
        good: 999,
        total: 1000,
        bucketSli: 0.999,
        rollingSli: 0.9995,
        budgetRemaining: 0.5,
      },
      {
        t: '2026-12-11T16:00:00Z',
        good: 0,
        total: 0,
        bucketSli: null,
        rollingSli: 0.9995,
        budgetRemaining: 0.5,
      },
      {
        t: '2026-12-11T17:00:00Z',
        good: 900,
        total: 1000,
        bucketSli: 0.9,
        rollingSli: 0.998,
        budgetRemaining: -1,
      },
    ],
    ...over,
  };
}
