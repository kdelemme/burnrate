import { zodResolver } from '@hookform/resolvers/zod';
import { useId, type ReactNode } from 'react';
import { useForm, useWatch, type FieldErrors } from 'react-hook-form';
import { Link, useNavigate, useParams } from 'react-router';
import { isApiError } from '../api/client.ts';
import { useCreateSlo, useSlo, useUpdateSlo } from '../api/queries.ts';
import type { Slo } from '../api/types.ts';
import { ErrorNotice } from '../components/ErrorNotice.tsx';
import { IndicatorPreview } from '../forms/IndicatorPreview.tsx';
import {
  DEFAULT_FORM_VALUES,
  formValuesToInput,
  indicatorChanged,
  mapServerErrors,
  percentToTarget,
  sloFormSchema,
  sloToFormValues,
  type FormPath,
  type SloFormValues,
} from '../forms/sloSchema.ts';
import { useLinkTo } from '../lib/urlState.ts';

type Errors = FieldErrors<SloFormValues>;

function errorAt(errors: Errors, path: FormPath): string | undefined {
  let cur: unknown = errors;
  for (const part of path.split('.')) {
    if (typeof cur !== 'object' || cur === null) return undefined;
    cur = (cur as Record<string, unknown>)[part];
  }
  const msg = (cur as { message?: unknown } | undefined)?.message;
  return typeof msg === 'string' ? msg : undefined;
}

function Field({
  label,
  hint,
  error,
  children,
  id,
  className = '',
}: {
  label: string;
  hint?: ReactNode;
  error?: string;
  children: ReactNode;
  id: string;
  className?: string;
}) {
  return (
    <div className={className}>
      <label htmlFor={id} className="mb-1 block text-[13px] font-medium">
        {label}
      </label>
      {children}
      {error ? (
        <p id={`${id}-error`} className="mt-1 text-[13px] break-words text-bad">
          {error}
        </p>
      ) : hint ? (
        <p id={`${id}-hint`} className="mt-1 text-[12px] text-ink-2">
          {hint}
        </p>
      ) : null}
    </div>
  );
}

function SectionHeading({ children, note }: { children: ReactNode; note?: ReactNode }) {
  return (
    <div className="mb-3 border-b border-rule-2 pb-2">
      <h2 className="font-semibold">{children}</h2>
      {note && <p className="mt-0.5 text-[13px] text-ink-2">{note}</p>}
    </div>
  );
}

function SloForm({ slo }: { slo?: Slo }) {
  const navigate = useNavigate();
  const linkTo = useLinkTo();
  const uid = useId();
  const fid = (name: string) => `${uid}-${name}`;
  const initial = slo ? sloToFormValues(slo) : DEFAULT_FORM_VALUES;
  const create = useCreateSlo();
  const update = useUpdateSlo(slo?.id ?? '');
  const mutation = slo ? update : create;

  const {
    register,
    handleSubmit,
    setError,
    control,
    formState: { errors, isSubmitting, isDirty },
  } = useForm<SloFormValues>({
    resolver: zodResolver(sloFormSchema),
    defaultValues: initial,
    mode: 'onTouched',
  });

  const indicator = useWatch({ control, name: 'indicator' });
  const targetPercent = useWatch({ control, name: 'objective.targetPercent' });
  const objective =
    typeof targetPercent === 'number' && targetPercent > 0 && targetPercent < 100
      ? percentToTarget(targetPercent)
      : undefined;
  const willBackfill = slo !== undefined && indicatorChanged(initial.indicator, indicator);

  const onSubmit = async (values: SloFormValues) => {
    try {
      const saved = await mutation.mutateAsync(formValuesToInput(values));
      void navigate(linkTo(`/slos/${saved.id}`));
    } catch (err) {
      if (isApiError(err) && err.fieldErrors.length > 0) {
        const { fields, other } = mapServerErrors(err.fieldErrors);
        let first = true;
        for (const [path, message] of Object.entries(fields)) {
          setError(path as FormPath, { type: 'server', message }, { shouldFocus: first });
          first = false;
        }
        if (other.length > 0) {
          setError('root.server', {
            type: 'server',
            message: other.map((o) => `${o.field}: ${o.message}`).join('\n'),
          });
        }
      } else {
        setError('root.server', {
          type: 'server',
          message: err instanceof Error ? err.message : 'Saving failed.',
        });
      }
    }
  };

  const inputProps = (path: FormPath) => {
    const err = errorAt(errors, path);
    const id = fid(path);
    return {
      id,
      'aria-invalid': err ? ('true' as const) : undefined,
      'aria-describedby': err ? `${id}-error` : `${id}-hint`,
    };
  };

  const rootError = errors.root?.server?.message;

  return (
    <form
      onSubmit={handleSubmit(onSubmit)}
      noValidate
      className="grid grid-cols-1 gap-6 lg:grid-cols-[minmax(0,1fr)_380px]"
    >
      <div className="space-y-6">
        <section className="panel p-4">
          <SectionHeading>About</SectionHeading>
          <div className="grid gap-4">
            <Field label="Name" id={fid('name')} error={errorAt(errors, 'name')}>
              <input
                className="field"
                autoComplete="off"
                {...inputProps('name')}
                {...register('name')}
              />
            </Field>
            <Field
              label="Description"
              id={fid('description')}
              error={errorAt(errors, 'description')}
              hint="Optional. Who relies on this and what it protects."
            >
              <textarea
                rows={2}
                className="field !font-sans !text-sm"
                {...inputProps('description')}
                {...register('description')}
              />
            </Field>
          </div>
        </section>

        <section className="panel p-4">
          <SectionHeading
            note={
              <>
                SQL boolean expressions over one source table. Good events are counted only among
                total events; the filter applies to both.
              </>
            }
          >
            Indicator
          </SectionHeading>
          {willBackfill && (
            <p
              role="status"
              className="mb-4 rounded border border-accent/30 bg-accent-tint px-3 py-2 text-[13px] text-accent-strong"
            >
              Changing the indicator creates revision {(slo?.revision ?? 0) + 1} and backfills the
              whole window from source data. Until that finishes, the SLO keeps showing revision{' '}
              {slo?.revision}.
            </p>
          )}
          <div className="grid gap-4 sm:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]">
            <Field
              label="Source table"
              id={fid('indicator.source.table')}
              error={errorAt(errors, 'indicator.source.table')}
              hint="database.table, in an allowed source database"
            >
              <input
                className="field font-mono text-[13px]"
                autoComplete="off"
                spellCheck={false}
                {...inputProps('indicator.source.table')}
                {...register('indicator.source.table')}
              />
            </Field>
            <Field
              label="Timestamp column"
              id={fid('indicator.source.timestampField')}
              error={errorAt(errors, 'indicator.source.timestampField')}
              hint="DateTime or DateTime64"
            >
              <input
                className="field font-mono text-[13px]"
                autoComplete="off"
                spellCheck={false}
                {...inputProps('indicator.source.timestampField')}
                {...register('indicator.source.timestampField')}
              />
            </Field>
          </div>
          <div className="mt-4 grid gap-4">
            <Field
              label="Filter"
              id={fid('indicator.filter')}
              error={errorAt(errors, 'indicator.filter')}
              hint={
                <>
                  Optional, e.g. <code className="font-mono">service = &apos;checkout&apos;</code>
                </>
              }
            >
              <textarea
                rows={2}
                spellCheck={false}
                className="field"
                {...inputProps('indicator.filter')}
                {...register('indicator.filter')}
              />
            </Field>
            <Field
              label="Good events"
              id={fid('indicator.good')}
              error={errorAt(errors, 'indicator.good')}
              hint={
                <>
                  e.g. <code className="font-mono">status &lt; 500</code>
                </>
              }
            >
              <textarea
                rows={2}
                spellCheck={false}
                className="field"
                {...inputProps('indicator.good')}
                {...register('indicator.good')}
              />
            </Field>
            <Field
              label="Total events"
              id={fid('indicator.total')}
              error={errorAt(errors, 'indicator.total')}
              hint={
                <>
                  Use <code className="font-mono">1</code> to count every row that passes the filter
                </>
              }
            >
              <textarea
                rows={2}
                spellCheck={false}
                className="field"
                {...inputProps('indicator.total')}
                {...register('indicator.total')}
              />
            </Field>
          </div>
        </section>

        <section className="panel p-4">
          <SectionHeading
            note={
              slo
                ? 'Objective, window and budgeting changes apply immediately, without a backfill.'
                : undefined
            }
          >
            Objective and window
          </SectionHeading>
          <div className="grid gap-4 sm:grid-cols-4">
            <Field
              label="Objective"
              id={fid('objective.targetPercent')}
              error={errorAt(errors, 'objective.targetPercent')}
              hint="Share of good events"
            >
              <div className="relative">
                <input
                  type="number"
                  inputMode="decimal"
                  step="any"
                  min={0}
                  max={100}
                  className="field pr-7"
                  {...inputProps('objective.targetPercent')}
                  {...register('objective.targetPercent', { valueAsNumber: true })}
                />
                <span
                  aria-hidden
                  className="pointer-events-none absolute top-1/2 right-2 -translate-y-1/2 text-ink-2"
                >
                  %
                </span>
              </div>
            </Field>
            <Field
              label="Window type"
              id={fid('timeWindow.type')}
              error={errorAt(errors, 'timeWindow.type')}
            >
              <select
                className="field"
                {...inputProps('timeWindow.type')}
                {...register('timeWindow.type')}
              >
                <option value="rolling">Rolling</option>
                <option value="calendarAligned" disabled>
                  Calendar-aligned (not available yet)
                </option>
              </select>
            </Field>
            <Field
              label="Window"
              id={fid('timeWindow.duration')}
              error={errorAt(errors, 'timeWindow.duration')}
              hint="1d to 90d, or weeks such as 4w"
            >
              <input
                className="field"
                list={fid('durations')}
                autoComplete="off"
                {...inputProps('timeWindow.duration')}
                {...register('timeWindow.duration')}
              />
              <datalist id={fid('durations')}>
                <option value="7d" />
                <option value="28d" />
                <option value="30d" />
                <option value="90d" />
              </datalist>
            </Field>
            <Field
              label="Budgeting"
              id={fid('budgetingMethod')}
              error={errorAt(errors, 'budgetingMethod')}
            >
              <select
                className="field"
                {...inputProps('budgetingMethod')}
                {...register('budgetingMethod')}
              >
                <option value="occurrences">Occurrences</option>
                <option value="timeslices" disabled>
                  Timeslices (not available yet)
                </option>
              </select>
            </Field>
          </div>
        </section>

        {rootError && (
          <div
            role="alert"
            className="rounded-md border border-bad/40 bg-bad-tint px-4 py-3 whitespace-pre-line text-bad"
          >
            <p className="font-semibold">The SLO was not saved</p>
            {rootError}
          </div>
        )}

        <div className="flex items-center gap-3">
          <button
            type="submit"
            className="btn btn-primary"
            disabled={isSubmitting || (slo && !isDirty)}
          >
            {isSubmitting ? 'Saving…' : slo ? 'Save changes' : 'Create SLO'}
          </button>
          <Link to={linkTo(slo ? `/slos/${slo.id}` : '/')} className="btn">
            Cancel
          </Link>
          {willBackfill && (
            <span className="text-[13px] text-accent-strong">Saving starts a backfill.</span>
          )}
        </div>
      </div>

      <aside className="space-y-4 lg:sticky lg:top-4 lg:self-start">
        <IndicatorPreview indicator={indicator} objective={objective} />
        <section className="panel p-4">
          <h2 className="mb-2 font-semibold">Query per minute</h2>
          <pre className="overflow-x-auto font-mono text-[12px] leading-relaxed whitespace-pre-wrap text-ink-2">
            {`SELECT
  countIf(${indicator.good.trim() || '<good>'}) AS good,
  count() AS total
FROM ${indicator.source.table.trim() || '<table>'}
WHERE ${indicator.source.timestampField.trim() || '<timestamp>'} in the minute
  AND (${indicator.filter.trim() || '1'})
  AND (${indicator.total.trim() || '<total>'})`}
          </pre>
        </section>
      </aside>
    </form>
  );
}

export function SloFormPage({ mode }: { mode: 'create' | 'edit' }) {
  const { id = '' } = useParams();
  const linkTo = useLinkTo();
  const slo = useSlo(mode === 'edit' ? id : '');

  if (mode === 'create') {
    return (
      <section>
        <div className="mb-4">
          <h1 className="text-xl font-semibold tracking-tight">Create SLO</h1>
          <p className="text-ink-2">
            The worker backfills the window from source data; numbers appear within about two
            minutes.
          </p>
        </div>
        <SloForm />
      </section>
    );
  }

  if (slo.isPending) return <p className="py-10 text-ink-2">Loading SLO…</p>;
  if (slo.isError) {
    return (
      <div className="space-y-3">
        <ErrorNotice title="This SLO could not be loaded" error={slo.error} />
        <Link to={linkTo('/')} className="text-accent underline">
          Back to the SLO list
        </Link>
      </div>
    );
  }
  return (
    <section>
      <div className="mb-4">
        <p className="text-[13px] text-ink-2">
          <Link to={linkTo(`/slos/${slo.data.id}`)} className="text-accent hover:underline">
            {slo.data.name}
          </Link>
        </p>
        <h1 className="text-xl font-semibold tracking-tight">Edit SLO</h1>
      </div>
      <SloForm key={`${slo.data.id}-${slo.data.updatedAt}`} slo={slo.data} />
    </section>
  );
}
