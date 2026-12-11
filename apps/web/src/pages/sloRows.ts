import type { Slo, Summary } from '../api/types.ts';
import { STATUS_SEVERITY } from '../components/formatters.ts';

export interface SloRow {
  slo: Slo;
  summary: Summary | undefined;
}

/** Most urgent first: status severity, then least budget left, then name. */
export function sortRows(rows: SloRow[]): SloRow[] {
  const rank = (r: SloRow) => (r.summary ? STATUS_SEVERITY[r.summary.status] : 9);
  const budget = (r: SloRow) => r.summary?.budgetRemaining ?? Number.POSITIVE_INFINITY;
  return [...rows].sort(
    (a, b) => rank(a) - rank(b) || budget(a) - budget(b) || a.slo.name.localeCompare(b.slo.name),
  );
}
