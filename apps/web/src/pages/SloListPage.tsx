import { useMemo, useState } from 'react';
import { Link, useLocation } from 'react-router';
import { useSlos, useSummaries } from '../api/queries.ts';
import { BURN_WINDOWS, type SummaryStatus } from '../api/types.ts';
import { BudgetBar } from '../components/BudgetBar.tsx';
import { BurnRate } from '../components/BurnRate.tsx';
import { ErrorNotice } from '../components/ErrorNotice.tsx';
import {
  formatObjective,
  formatSli,
  formatUtc,
  formatWindow,
  STATUS_LABEL,
} from '../components/formatters.ts';
import { StatusBadge } from '../components/StatusBadge.tsx';
import { isWindowPartial } from '../lib/history.ts';
import { useAsOf, useLinkTo } from '../lib/urlState.ts';
import { sortRows, type SloRow } from './sloRows.ts';

function RowFlags({ slo, summary }: SloRow) {
  const flags: { text: string; title: string; cls: string }[] = [];
  const rollup = slo.status?.rollup;
  if (summary && summary.revision < slo.revision) {
    flags.push({
      text: `Switch-over pending`,
      title: `Serving revision ${summary.revision} while revision ${slo.revision} backfills`,
      cls: 'bg-accent-tint text-accent-strong',
    });
  }
  if (summary?.backfilling) {
    flags.push({
      text: 'Backfilling',
      title: 'Numbers are partial until the backfill completes',
      cls: 'bg-accent-tint text-accent-strong',
    });
  } else if (rollup && rollup.processedUntil === null) {
    flags.push({
      text: 'Waiting for worker',
      title: 'The worker has not started this revision yet',
      cls: 'bg-nodata-tint text-nodata',
    });
  }
  if (summary && isWindowPartial(slo, summary.revision, summary.asOf)) {
    flags.push({
      text: 'Partial window',
      title: 'History before the SLO was created is not rolled up, so this window is partly empty',
      cls: 'bg-warn-tint text-warn',
    });
  }
  if (flags.length === 0) return null;
  return (
    <span className="flex flex-wrap gap-1">
      {flags.map((f) => (
        <span
          key={f.text}
          title={f.title}
          className={`rounded-sm px-1.5 py-px text-[12px] font-medium ${f.cls}`}
        >
          {f.text}
        </span>
      ))}
    </span>
  );
}

function StatusCounts({ rows }: { rows: SloRow[] }) {
  const counts = new Map<SummaryStatus, number>();
  for (const r of rows) {
    if (r.summary) counts.set(r.summary.status, (counts.get(r.summary.status) ?? 0) + 1);
  }
  const order: SummaryStatus[] = ['VIOLATED', 'DEGRADING', 'NO_DATA', 'HEALTHY'];
  return (
    <p className="text-ink-2">
      {rows.length} {rows.length === 1 ? 'SLO' : 'SLOs'}
      {order
        .filter((s) => counts.get(s))
        .map((s) => (
          <span key={s}>
            , {counts.get(s)} {STATUS_LABEL[s].toLowerCase()}
          </span>
        ))}
    </p>
  );
}

export function SloListPage() {
  const [asOf] = useAsOf();
  const linkTo = useLinkTo();
  const slos = useSlos();
  const summaries = useSummaries(asOf);
  const [filter, setFilter] = useState('');
  const location = useLocation();
  const deleted = (location.state as { deleted?: string } | null)?.deleted;

  const rows = useMemo(() => {
    const byId = new Map((summaries.data?.items ?? []).map((s) => [s.sloId, s]));
    return sortRows((slos.data ?? []).map((slo) => ({ slo, summary: byId.get(slo.id) })));
  }, [slos.data, summaries.data]);

  const q = filter.trim().toLowerCase();
  const visible = q ? rows.filter((r) => r.slo.name.toLowerCase().includes(q)) : rows;

  const deletedNotice = deleted ? (
    <p
      role="status"
      className="mb-3 rounded border border-rule bg-surface px-3 py-2 text-left text-[13px]"
    >
      Deleted “{deleted}”.
    </p>
  ) : null;

  if (slos.isPending) {
    return <p className="py-10 text-ink-2">Loading SLOs…</p>;
  }
  if (slos.isError) {
    return <ErrorNotice title="The SLO list could not be loaded" error={slos.error} />;
  }

  if (rows.length === 0) {
    return (
      <section className="mx-auto max-w-xl py-16 text-center">
        {deletedNotice}
        <h1 className="text-xl font-semibold">No SLOs yet</h1>
        <p className="mt-2 text-ink-2">
          Define an SLO from SQL over a ClickHouse table: which events count, and which of them are
          good. Status, error budget and burn rates appear here once the first backfill finishes,
          usually within two minutes.
        </p>
        <Link to={linkTo('/slos/new')} className="btn btn-primary mt-5">
          Create SLO
        </Link>
      </section>
    );
  }

  return (
    <section>
      <div className="mb-3 flex flex-wrap items-end gap-4">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">Service level objectives</h1>
          <StatusCounts rows={rows} />
        </div>
        <div className="ml-auto flex items-center gap-2">
          <input
            type="search"
            placeholder="Filter by name"
            aria-label="Filter by name"
            className="field w-56"
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
          />
          <Link to={linkTo('/slos/new')} className="btn btn-primary">
            Create SLO
          </Link>
        </div>
      </div>

      {deletedNotice}

      {summaries.isError && (
        <div className="mb-3">
          <ErrorNotice title="Status could not be loaded" error={summaries.error} />
        </div>
      )}

      <div className="panel overflow-x-auto">
        <table className="w-full border-collapse text-left">
          <thead className="text-[12px] text-ink-2">
            <tr className="border-b border-rule">
              <th scope="col" rowSpan={2} className="px-3 py-2 font-medium">
                SLO
              </th>
              <th scope="col" rowSpan={2} className="px-3 py-2 font-medium">
                Status
              </th>
              <th scope="col" rowSpan={2} className="px-3 py-2 text-right font-medium">
                SLI / objective
              </th>
              <th scope="col" rowSpan={2} className="px-3 py-2 font-medium">
                Error budget remaining
              </th>
              <th
                scope="colgroup"
                colSpan={4}
                className="border-l border-rule-2 px-3 pt-2 pb-0.5 text-center font-medium"
              >
                Burn rate
              </th>
              <th scope="col" rowSpan={2} className="border-l border-rule-2 px-3 py-2 font-medium">
                Window
              </th>
            </tr>
            <tr className="border-b border-rule">
              {BURN_WINDOWS.map((w, i) => (
                <th
                  key={w}
                  scope="col"
                  className={`px-2 pb-2 text-right font-medium ${i === 0 ? 'border-l border-rule-2' : ''}`}
                >
                  {w}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {visible.map(({ slo, summary }) => {
              const below = summary?.sli != null && summary.sli < slo.objective.target;
              return (
                <tr
                  key={slo.id}
                  className="border-b border-rule-2 last:border-b-0 hover:bg-canvas/70"
                >
                  <td className="max-w-[22rem] px-3 py-2">
                    <Link
                      to={linkTo(`/slos/${slo.id}`)}
                      className="font-semibold text-ink hover:text-accent hover:underline"
                    >
                      {slo.name}
                    </Link>
                    <div className="mt-0.5 flex flex-wrap items-center gap-2">
                      {slo.description && (
                        <span className="truncate text-[12px] text-ink-2" title={slo.description}>
                          {slo.description}
                        </span>
                      )}
                      <RowFlags slo={slo} summary={summary} />
                    </div>
                  </td>
                  <td className="px-3 py-2">
                    <StatusBadge status={summary?.status} />
                  </td>
                  <td className="px-3 py-2 text-right whitespace-nowrap">
                    <span className={below ? 'font-semibold text-bad' : ''}>
                      {formatSli(summary?.sli, slo.objective.target)}
                    </span>
                    <span className="text-ink-3"> / {formatObjective(slo.objective.target)}</span>
                  </td>
                  <td className="px-3 py-2">
                    <BudgetBar value={summary?.budgetRemaining} />
                  </td>
                  {BURN_WINDOWS.map((w, i) => (
                    <td
                      key={w}
                      className={`px-2 py-2 text-right ${i === 0 ? 'border-l border-rule-2' : ''}`}
                    >
                      <BurnRate value={summary?.burnRates[w]} label={w} />
                    </td>
                  ))}
                  <td className="border-l border-rule-2 px-3 py-2 whitespace-nowrap text-ink-2">
                    {formatWindow(slo.timeWindow)}
                  </td>
                </tr>
              );
            })}
            {visible.length === 0 && (
              <tr>
                <td colSpan={9} className="px-3 py-6 text-center text-ink-2">
                  No SLO name contains “{filter.trim()}”.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
      <p className="mt-2 text-[12px] text-ink-3">
        {summaries.data
          ? `Evaluated at ${formatUtc(summaries.data.asOf)}. Each SLO's data trails real time by 1 to 2 minutes.`
          : summaries.isPending
            ? 'Loading status…'
            : ''}
        {!asOf && summaries.data ? ' Refreshes every minute.' : ''}
      </p>
    </section>
  );
}
