import { isApiError } from '../api/client.ts';
import { useValidateIndicator } from '../api/queries.ts';
import type { Indicator } from '../api/types.ts';
import { formatCount, formatPercent } from '../components/formatters.ts';
import { useDebouncedValue } from '../hooks/useDebouncedValue.ts';
import type { SloFormValues } from './sloSchema.ts';

export const PREVIEW_DEBOUNCE_MS = 500;

const FIELD_LABELS: Record<string, string> = {
  indicator: 'Indicator',
  'indicator.source.table': 'Source table',
  'indicator.source.timestampField': 'Timestamp column',
  'indicator.filter': 'Filter',
  'indicator.good': 'Good events',
  'indicator.total': 'Total events',
};

function toIndicator(v: SloFormValues['indicator']): Indicator | null {
  const ind: Indicator = {
    source: { table: v.source.table.trim(), timestampField: v.source.timestampField.trim() },
    filter: v.filter.trim(),
    good: v.good.trim(),
    total: v.total.trim(),
  };
  if (!ind.source.table || !ind.source.timestampField || !ind.good || !ind.total) return null;
  return ind;
}

/**
 * Live preview of the indicator: debounced POST /slos/validate, showing the
 * last hour's good/total/SLI or the server's validation errors.
 */
export function IndicatorPreview({
  indicator,
  objective,
}: {
  indicator: SloFormValues['indicator'];
  /** Objective ratio, to compare the preview SLI against; undefined if invalid. */
  objective: number | undefined;
}) {
  const candidate = toIndicator(indicator);
  const debounced = useDebouncedValue(candidate, JSON.stringify(candidate), PREVIEW_DEBOUNCE_MS);
  const settled = JSON.stringify(debounced) === JSON.stringify(candidate);
  const q = useValidateIndicator(debounced);

  let body;
  if (!debounced) {
    body = (
      <p className="text-ink-2">
        Fill in the source table, timestamp column, good and total events to preview the last hour.
      </p>
    );
  } else if (q.isPending) {
    body = <p className="text-ink-2">Checking the indicator against ClickHouse…</p>;
  } else if (q.isError) {
    const err = q.error;
    const fields = isApiError(err) ? err.fieldErrors : [];
    body = (
      <div role="alert">
        <p className="font-semibold text-bad">
          {fields.length > 0 ? 'The indicator does not run as written' : 'The preview failed'}
        </p>
        {fields.length > 0 ? (
          <ul className="mt-1 space-y-1">
            {fields.map((f, i) => (
              <li key={i} className="text-[13px]">
                <span className="font-medium">{FIELD_LABELS[f.field] ?? f.field}:</span>{' '}
                <span className="break-words text-ink-2">{f.message}</span>
              </li>
            ))}
          </ul>
        ) : (
          <p className="mt-1 text-[13px] text-ink-2">{err.message}</p>
        )}
      </div>
    );
  } else {
    const r = q.data;
    const below = r.sli != null && objective != null && r.sli < objective;
    body = (
      <div>
        <dl className="grid grid-cols-3 gap-3">
          <div>
            <dt className="text-[12px] text-ink-2">Good events</dt>
            <dd className="text-lg font-semibold">{formatCount(r.good)}</dd>
          </div>
          <div>
            <dt className="text-[12px] text-ink-2">Total events</dt>
            <dd className="text-lg font-semibold">{formatCount(r.total)}</dd>
          </div>
          <div>
            <dt className="text-[12px] text-ink-2">SLI</dt>
            <dd className={`text-lg font-semibold ${below ? 'text-bad' : ''}`}>
              {formatPercent(r.sli, 3)}
            </dd>
          </div>
        </dl>
        {r.total === 0 ? (
          <p className="mt-2 text-[13px] text-warn">
            No events matched in the last hour. Check the filter and total; the SLO can still be
            saved.
          </p>
        ) : below ? (
          <p className="mt-2 text-[13px] text-ink-2">
            The last hour is below the objective, so this SLO would be burning budget now.
          </p>
        ) : null}
      </div>
    );
  }

  return (
    <section aria-label="Indicator preview" aria-live="polite" className="panel p-4">
      <div className="mb-2 flex items-baseline justify-between gap-2">
        <h2 className="font-semibold">Preview, last hour</h2>
        <span className="text-[12px] text-ink-3">
          {debounced && (!settled || q.isFetching) ? 'Updating…' : ''}
        </span>
      </div>
      <div className={!settled ? 'opacity-60' : ''}>{body}</div>
    </section>
  );
}
