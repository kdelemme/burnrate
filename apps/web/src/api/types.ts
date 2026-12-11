// Hand-written mirrors of the Go API's JSON (internal/slo/model.go,
// internal/query/{summary,timeseries}.go, internal/httpapi/respond.go).
// Times are RFC 3339 UTC strings; ratios are numbers or null, never NaN.

export type TimeWindowType = 'rolling' | 'calendarAligned';
export type BudgetingMethod = 'occurrences' | 'timeslices';
export type SummaryStatus = 'NO_DATA' | 'VIOLATED' | 'DEGRADING' | 'HEALTHY';

export interface Source {
  /** db.table; db must be in the server's source-database allowlist. */
  table: string;
  /** DateTime or DateTime64 column of the table. */
  timestampField: string;
}

export interface Indicator {
  source: Source;
  /** Optional boolean SQL fragment; empty string for none. */
  filter: string;
  good: string;
  total: string;
}

/** Timeslices budgeting settings (Phase 6). */
export interface Timeslice {
  /** Share of good events for a slice to be good, in (0, 1]. */
  target: number;
  /** Slice length: 1m, 2m, 5m, 10m, 15m, 30m or 1h. */
  window: string;
}

export interface Objective {
  /** Share of good events (or good slices), in (0, 1). */
  target: number;
  timeslice?: Timeslice;
}

export interface TimeWindow {
  type: TimeWindowType;
  /** Rolling: Nd (1–90) or Nw; calendar-aligned: 1w or 1M. */
  duration: string;
}

export interface RollupStatus {
  revision: number;
  /** Exclusive end of the rolled-up range; null until the worker starts the backfill. */
  processedUntil: string | null;
  backfillComplete: boolean;
}

export interface SloRuntimeStatus {
  rollup?: RollupStatus;
}

/** The writable part of an SLO definition (POST/PUT body). */
export interface SloInput {
  name: string;
  description: string;
  indicator: Indicator;
  objective: Objective;
  timeWindow: TimeWindow;
  budgetingMethod: BudgetingMethod;
}

export interface Slo extends SloInput {
  id: string;
  revision: number;
  createdAt: string;
  updatedAt: string;
  /** Read-only runtime state; ignored by the server on input. */
  status?: SloRuntimeStatus;
}

export interface SloList {
  items: Slo[];
}

/** POST /slos/validate response: last-hour preview. */
export interface PreviewResult {
  good: number;
  total: number;
  sli: number | null;
}

/** Burn-rate windows, in display order. The API sends the keys alphabetically. */
export const BURN_WINDOWS = ['5m', '1h', '6h', '24h'] as const;
export type BurnWindow = (typeof BURN_WINDOWS)[number];

export interface Summary {
  sloId: string;
  /** Serving revision; lower than the SLO's revision while a switch-over is pending. */
  revision: number;
  /** True when the current revision is served while still backfilling (partial numbers). */
  backfilling: boolean;
  /** Effective (capped) end of the window. */
  asOf: string;
  dataUntil: string | null;
  windowStart: string;
  objective: number;
  good: number;
  total: number;
  sli: number | null;
  budgetRemaining: number | null;
  burnRates: Partial<Record<BurnWindow, number | null>>;
  status: SummaryStatus;
}

export interface SummaryList {
  /** Requested time (clamped, truncated to the minute). */
  asOf: string;
  items: Summary[];
}

export const STEPS = ['1m', '5m', '15m', '1h', '6h', '1d'] as const;
export type Step = (typeof STEPS)[number];

export interface TimeseriesPoint {
  /** Bucket start. */
  t: string;
  good: number;
  total: number;
  /** null marks a bucket without events (a gap). */
  bucketSli: number | null;
  rollingSli: number | null;
  budgetRemaining: number | null;
}

export interface Timeseries {
  sloId: string;
  revision: number;
  backfilling: boolean;
  dataUntil: string | null;
  /** Effective range: from aligned down to the step, to capped at dataUntil. */
  from: string;
  to: string;
  step: Step;
  stepSeconds: number;
  objective: number;
  points: TimeseriesPoint[];
}

/** One field error of a 422 validation failure or a 400 bad request. */
export interface FieldError {
  /** JSON path into the definition (e.g. indicator.good) or a query parameter name. */
  field: string;
  code: string;
  message: string;
}

/** Uniform error body: {"error":{"code","message","details"}}. */
export interface ErrorBody {
  error: {
    code: string;
    message: string;
    details?: unknown;
  };
}
