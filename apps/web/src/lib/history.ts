import type { Slo } from '../api/types.ts';
import { parseWindowSeconds } from '../components/formatters.ts';

const BURN_LOOKBACK_MS = 24 * 3600 * 1000;

/**
 * Estimated start of the rolled-up history for a revision. The API exposes no
 * field for it, so this mirrors the worker: a revision's backfill starts at
 * `revision start − window − 24h` (also bounded by raw retention, which the UI
 * does not know). Revision 1 starts at createdAt; for later revisions the
 * exact switch time is unknown, so updatedAt is used as a conservative
 * (late) bound.
 */
export function estimatedHistoryStart(slo: Slo, servingRevision: number): Date | undefined {
  const windowSec = parseWindowSeconds(slo.timeWindow.duration);
  if (windowSec === 0) return undefined;
  const revStart = Date.parse(servingRevision <= 1 ? slo.createdAt : slo.updatedAt);
  if (Number.isNaN(revStart)) return undefined;
  return new Date(revStart - windowSec * 1000 - BURN_LOOKBACK_MS);
}

/**
 * True when the SLO window ending at `asOf` starts before the estimated
 * history start, i.e. the numbers cover only part of the window.
 */
export function isWindowPartial(slo: Slo, servingRevision: number, asOf: string): boolean {
  const start = estimatedHistoryStart(slo, servingRevision);
  const windowSec = parseWindowSeconds(slo.timeWindow.duration);
  if (!start || windowSec === 0) return false;
  return Date.parse(asOf) - windowSec * 1000 < start.getTime();
}
