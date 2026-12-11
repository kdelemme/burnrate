import { lazy, Suspense, useState, type ReactNode } from 'react';
import { Link, useNavigate, useParams } from 'react-router';
import { isApiError } from '../api/client.ts';
import {
  useDeleteSlo,
  useForceBackfill,
  useSlo,
  useSummary,
  useTimeseries,
} from '../api/queries.ts';
import { BURN_WINDOWS, type Slo, type Summary, type Timeseries } from '../api/types.ts';
import { BudgetBar } from '../components/BudgetBar.tsx';
import { BurnRate } from '../components/BurnRate.tsx';
import { ConfirmPanel } from '../components/ConfirmPanel.tsx';
import { ErrorNotice } from '../components/ErrorNotice.tsx';
import {
  formatCount,
  formatMethod,
  formatObjective,
  formatSli,
  formatUtc,
  formatWindow,
  parseWindowSeconds,
} from '../components/formatters.ts';
import { RangePicker } from '../components/RangePicker.tsx';
import { StatusBadge } from '../components/StatusBadge.tsx';
import { estimatedHistoryStart, isWindowPartial } from '../lib/history.ts';
import { useAsOf, useLinkTo, useRange, useStep } from '../lib/urlState.ts';

// ECharts is the bulk of the bundle; load it with the first chart.
const BurnDownChart = lazy(() =>
  import('../charts/BurnDownChart.tsx').then((m) => ({ default: m.BurnDownChart })),
);
const SliHistoryChart = lazy(() =>
  import('../charts/SliHistoryChart.tsx').then((m) => ({ default: m.SliHistoryChart })),
);

const chartFallback = <div className="h-[240px] animate-pulse rounded bg-canvas" />;

type PendingAction = 'delete' | 'backfill' | null;

function Notice({ tone, children }: { tone: 'info' | 'warn'; children: ReactNode }) {
  const cls =
    tone === 'warn'
      ? 'border-warn-fill/40 bg-warn-tint text-warn'
      : 'border-accent/30 bg-accent-tint text-accent-strong';
  return (
    <p role="status" className={`rounded border px-3 py-2 text-[13px] ${cls}`}>
      {children}
    </p>
  );
}

/** Revision / backfill / history-coverage notices for the summary being shown. */
function RollupNotices({ slo, summary }: { slo: Slo; summary: Summary | undefined }) {
  const rollup = slo.status?.rollup;
  const notes: ReactNode[] = [];
  const processed = rollup?.processedUntil ? formatUtc(rollup.processedUntil) : null;

  if (rollup && rollup.processedUntil === null) {
    notes.push(
      <Notice key="wait" tone="info">
        Waiting for the worker to start backfilling revision {rollup.revision}. Numbers appear about
        a minute after it starts.
      </Notice>,
    );
  }
  if (summary && summary.revision < slo.revision) {
    notes.push(
      <Notice key="switch" tone="info">
        Switch-over pending: showing revision {summary.revision} while revision {slo.revision} (the
        edited indicator) backfills{processed ? `, processed until ${processed}` : ''}. The view
        switches automatically when the backfill completes.
      </Notice>,
    );
  } else if (summary?.backfilling && rollup?.processedUntil !== null) {
    notes.push(
      <Notice key="backfill" tone="warn">
        Revision {summary.revision} is still backfilling
        {processed ? ` (processed until ${processed})` : ''}. Numbers cover only the part of the
        window processed so far.
      </Notice>,
    );
  }
  if (summary && isWindowPartial(slo, summary.revision, summary.asOf)) {
    const start = estimatedHistoryStart(slo, summary.revision);
    notes.push(
      <Notice key="partial" tone="warn">
        Partial window: rolled-up history starts around {formatUtc(start)}, but the{' '}
        {slo.timeWindow.duration} window ending {formatUtc(summary.asOf)} starts earlier, so these
        numbers cover only part of it. The start is estimated as creation time minus the window
        minus 24 hours.
      </Notice>,
    );
  }
  if (notes.length === 0) return null;
  return <div className="space-y-2">{notes}</div>;
}

function Stat({ label, children, sub }: { label: string; children: ReactNode; sub?: ReactNode }) {
  return (
    <div className="px-4 py-3">
      <div className="text-[12px] text-ink-2">{label}</div>
      <div className="mt-1">{children}</div>
      {sub && <div className="mt-1 text-[12px] text-ink-2">{sub}</div>}
    </div>
  );
}

function SummaryStrip({ slo, summary }: { slo: Slo; summary: Summary }) {
  const bad = summary.total - summary.good;
  const allowed = (1 - summary.objective) * summary.total;
  const below = summary.sli != null && summary.sli < summary.objective;
  return (
    <div className="panel grid grid-cols-1 divide-y divide-rule-2 md:grid-cols-[1fr_1.4fr_1.6fr_1.2fr] md:divide-x md:divide-y-0">
      <Stat label="SLI" sub={<>Objective {formatObjective(slo.objective.target)}</>}>
        <span className={`text-2xl font-semibold tracking-tight ${below ? 'text-bad' : ''}`}>
          {formatSli(summary.sli, summary.objective)}
        </span>
      </Stat>
      <Stat
        label="Error budget remaining"
        sub={
          summary.total > 0 ? (
            <>
              {formatCount(bad)} of {formatCount(Math.round(allowed))} allowed bad events used
            </>
          ) : (
            'No events in the window'
          )
        }
      >
        <BudgetBar value={summary.budgetRemaining} width="w-40" />
      </Stat>
      <Stat label="Burn rate" sub="1 spends exactly the budget over the window">
        <dl className="grid grid-cols-4 gap-2">
          {BURN_WINDOWS.map((w) => (
            <div key={w}>
              <dt className="text-[12px] text-ink-3">{w}</dt>
              <dd className="text-base">
                <BurnRate value={summary.burnRates[w]} label={w} />
              </dd>
            </div>
          ))}
        </dl>
      </Stat>
      <Stat
        label="Events in window"
        sub={
          <>
            {formatUtc(summary.windowStart, false)} to {formatUtc(summary.asOf)}
            <br />
            Data until {formatUtc(summary.dataUntil)}
          </>
        }
      >
        <span className="text-base font-semibold">
          {formatCount(summary.good)} / {formatCount(summary.total)}
        </span>
        <span className="text-[12px] text-ink-2"> good / total</span>
      </Stat>
    </div>
  );
}

function ChartsSection({ slo, asOf }: { slo: Slo; asOf: string | undefined }) {
  const [range, setRange] = useRange();
  const [step, setStep] = useStep();
  const ts = useTimeseries(slo.id, range, asOf, step);
  const data: Timeseries | undefined = ts.data;
  const start = estimatedHistoryStart(slo, data?.revision ?? slo.revision);
  const windowMs = parseWindowSeconds(slo.timeWindow.duration) * 1000;
  const partialFrom = data && start && Date.parse(data.from) - windowMs < start.getTime();

  return (
    <section className="panel" aria-labelledby="history-title">
      <div className="flex flex-wrap items-center gap-3 border-b border-rule-2 px-4 py-3">
        <h2 id="history-title" className="font-semibold">
          History
        </h2>
        <span className="text-[12px] text-ink-2">
          {data
            ? `${formatUtc(data.from, false)} to ${formatUtc(data.to)}, ${data.step} buckets`
            : ''}
          {ts.isFetching && data ? ', updating…' : ''}
        </span>
        <div className="ml-auto">
          <RangePicker
            range={range}
            onRangeChange={setRange}
            windowDuration={slo.timeWindow.duration}
            step={step}
            onStepChange={setStep}
            effective={data ? { from: data.from, to: data.to } : undefined}
          />
        </div>
      </div>
      <div className="space-y-5 px-4 py-4">
        {ts.isError && <ErrorNotice title="Chart data could not be loaded" error={ts.error} />}
        {ts.isPending && <p className="py-16 text-center text-ink-2">Loading chart data…</p>}
        {data && data.points.length === 0 && (
          <p className="py-16 text-center text-ink-2">
            No rolled-up data in this range yet
            {data.dataUntil ? `; data is available until ${formatUtc(data.dataUntil)}` : ''}.
          </p>
        )}
        {data && data.points.length > 0 && (
          <>
            {partialFrom && (
              <Notice tone="warn">
                Rolled-up history starts around {formatUtc(start)} (estimated), so rolling values
                before {formatUtc(new Date(start.getTime() + windowMs))} cover less than a full
                window.
              </Notice>
            )}
            <figure>
              <figcaption className="mb-1 text-[13px] font-medium">
                Error budget remaining
              </figcaption>
              <Suspense fallback={chartFallback}>
                <BurnDownChart ts={data} />
              </Suspense>
            </figure>
            <figure>
              <figcaption className="mb-1 text-[13px] font-medium">SLI</figcaption>
              <Suspense fallback={chartFallback}>
                <SliHistoryChart ts={data} />
              </Suspense>
            </figure>
          </>
        )}
      </div>
    </section>
  );
}

function DefinitionPanel({ slo }: { slo: Slo }) {
  const definition = {
    name: slo.name,
    description: slo.description,
    indicator: slo.indicator,
    objective: slo.objective,
    timeWindow: slo.timeWindow,
    budgetingMethod: slo.budgetingMethod,
  };
  const rows: [string, string][] = [
    ['Source table', slo.indicator.source.table],
    ['Timestamp column', slo.indicator.source.timestampField],
    ['Filter', slo.indicator.filter || '(none)'],
    ['Good events', slo.indicator.good],
    ['Total events', slo.indicator.total],
  ];
  return (
    <section className="panel" aria-labelledby="definition-title">
      <h2 id="definition-title" className="border-b border-rule-2 px-4 py-3 font-semibold">
        Definition
      </h2>
      <div className="grid gap-6 p-4 lg:grid-cols-2">
        <dl className="grid grid-cols-[9rem_minmax(0,1fr)] gap-x-4 gap-y-2 self-start">
          {rows.map(([k, v]) => (
            <div key={k} className="contents">
              <dt className="text-ink-2">{k}</dt>
              <dd className="font-mono text-[13px] break-words">{v}</dd>
            </div>
          ))}
          <dt className="text-ink-2">Revision</dt>
          <dd>
            {slo.revision}
            {slo.status?.rollup && (
              <span className="text-ink-2">
                {' '}
                ({slo.status.rollup.backfillComplete ? 'backfill complete' : 'backfilling'},
                processed until {formatUtc(slo.status.rollup.processedUntil)})
              </span>
            )}
          </dd>
          <dt className="text-ink-2">Created</dt>
          <dd>{formatUtc(slo.createdAt)}</dd>
          <dt className="text-ink-2">Updated</dt>
          <dd>{formatUtc(slo.updatedAt)}</dd>
        </dl>
        <div>
          <h3 className="mb-1 text-[12px] text-ink-2">As JSON (API body)</h3>
          <pre className="max-h-80 overflow-auto rounded border border-rule-2 bg-canvas p-3 font-mono text-[12px] leading-relaxed">
            {JSON.stringify(definition, null, 2)}
          </pre>
        </div>
      </div>
    </section>
  );
}

export function SloDetailPage() {
  const { id = '' } = useParams();
  const [asOf] = useAsOf();
  const linkTo = useLinkTo();
  const navigate = useNavigate();
  const slo = useSlo(id);
  const summary = useSummary(id, asOf);
  const del = useDeleteSlo();
  const backfill = useForceBackfill(id);
  const [pending, setPending] = useState<PendingAction>(null);
  const [backfillQueued, setBackfillQueued] = useState(false);

  if (slo.isPending) return <p className="py-10 text-ink-2">Loading SLO…</p>;
  if (slo.isError) {
    const notFound = isApiError(slo.error) && slo.error.status === 404;
    return (
      <div className="space-y-3 py-6">
        {notFound ? (
          <>
            <h1 className="text-xl font-semibold">SLO not found</h1>
            <p className="text-ink-2">It may have been deleted, or the link is wrong.</p>
          </>
        ) : (
          <ErrorNotice title="This SLO could not be loaded" error={slo.error} />
        )}
        <Link to={linkTo('/')} className="text-accent underline">
          Back to the SLO list
        </Link>
      </div>
    );
  }

  const s = slo.data;
  const rollup = s.status?.rollup;
  const mutationError = (e: unknown) =>
    e instanceof Error ? e.message : e ? 'The request failed.' : null;

  return (
    <article className="space-y-4">
      <nav aria-label="Breadcrumb" className="text-[13px] text-ink-2">
        <Link to={linkTo('/')} className="text-accent hover:underline">
          SLOs
        </Link>{' '}
        / {s.name}
      </nav>

      <header className="flex flex-wrap items-start gap-4">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-3">
            <h1 className="text-2xl font-semibold tracking-tight">{s.name}</h1>
            <StatusBadge status={summary.data?.status} size="lg" />
          </div>
          {s.description && <p className="mt-1 max-w-3xl text-ink-2">{s.description}</p>}
          <dl className="mt-2 flex flex-wrap gap-x-6 gap-y-1 text-[13px]">
            <div className="flex gap-1.5">
              <dt className="text-ink-2">Objective</dt>
              <dd className="font-semibold">{formatObjective(s.objective.target)}</dd>
            </div>
            <div className="flex gap-1.5">
              <dt className="text-ink-2">Window</dt>
              <dd className="font-semibold">{formatWindow(s.timeWindow)}</dd>
            </div>
            <div className="flex gap-1.5">
              <dt className="text-ink-2">Budgeting</dt>
              <dd className="font-semibold">{formatMethod(s.budgetingMethod)}</dd>
            </div>
            <div className="flex gap-1.5">
              <dt className="text-ink-2">Revision</dt>
              <dd className="font-semibold">
                {s.revision}
                {summary.data && summary.data.revision !== s.revision && (
                  <span className="font-normal text-ink-2"> (showing {summary.data.revision})</span>
                )}
                {rollup && !rollup.backfillComplete && (
                  <span className="font-normal text-accent-strong"> backfilling</span>
                )}
              </dd>
            </div>
          </dl>
        </div>
        <div className="flex gap-2">
          <Link to={linkTo(`/slos/${s.id}/edit`)} className="btn">
            Edit
          </Link>
          <button
            type="button"
            className="btn"
            aria-expanded={pending === 'backfill'}
            onClick={() => setPending(pending === 'backfill' ? null : 'backfill')}
          >
            Force backfill
          </button>
          <button
            type="button"
            className="btn border-bad/50 text-bad"
            aria-expanded={pending === 'delete'}
            onClick={() => setPending(pending === 'delete' ? null : 'delete')}
          >
            Delete
          </button>
        </div>
      </header>

      {pending === 'delete' && (
        <ConfirmPanel
          title={`Delete “${s.name}”?`}
          confirmLabel="Delete SLO"
          pendingLabel="Deleting…"
          pending={del.isPending}
          error={mutationError(del.error)}
          onCancel={() => {
            del.reset();
            setPending(null);
          }}
          onConfirm={() =>
            del.mutate(s.id, {
              onSuccess: () => void navigate(linkTo('/'), { state: { deleted: s.name } }),
            })
          }
        >
          The SLO disappears from the list and the API. Its rolled-up history stays in ClickHouse
          but is no longer shown.
        </ConfirmPanel>
      )}
      {pending === 'backfill' && (
        <ConfirmPanel
          title="Recompute this SLO from source data?"
          confirmLabel="Start backfill"
          pendingLabel="Starting…"
          tone="primary"
          pending={backfill.isPending}
          error={mutationError(backfill.error)}
          onCancel={() => {
            backfill.reset();
            setPending(null);
          }}
          onConfirm={() =>
            backfill.mutate(undefined, {
              onSuccess: () => {
                setPending(null);
                setBackfillQueued(true);
              },
            })
          }
        >
          The worker recomputes revision {s.revision} over the whole window on its next cycle. Until
          it finishes, numbers cover only the part processed so far. Use this after late-arriving
          data or a fix in the source table.
        </ConfirmPanel>
      )}
      {backfillQueued && rollup && !rollup.backfillComplete && (
        <Notice tone="info">Backfill queued. The worker picks it up within a minute.</Notice>
      )}

      <RollupNotices slo={s} summary={summary.data} />

      {summary.isError && <ErrorNotice title="Summary could not be loaded" error={summary.error} />}
      {summary.isPending && (
        <div className="panel px-4 py-8 text-center text-ink-2">Loading summary…</div>
      )}
      {summary.data && <SummaryStrip slo={s} summary={summary.data} />}

      <ChartsSection slo={s} asOf={asOf} />
      <DefinitionPanel slo={s} />
    </article>
  );
}
