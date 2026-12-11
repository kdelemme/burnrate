import type { SummaryStatus } from '../api/types.ts';
import { STATUS_LABEL } from './formatters.ts';

const STYLE: Record<SummaryStatus, string> = {
  HEALTHY: 'bg-ok-tint text-ok',
  DEGRADING: 'bg-warn-tint text-warn',
  VIOLATED: 'bg-bad-tint text-bad',
  NO_DATA: 'bg-nodata-tint text-nodata',
};

const DOT: Record<SummaryStatus, string> = {
  HEALTHY: 'bg-ok',
  DEGRADING: 'bg-warn-fill',
  VIOLATED: 'bg-bad',
  NO_DATA: 'border-[1.5px] border-nodata bg-transparent',
};

/** Status chip. The label is always present, so colour is never the only cue. */
export function StatusBadge({
  status,
  size = 'md',
}: {
  status: SummaryStatus | undefined;
  size?: 'md' | 'lg';
}) {
  if (!status) {
    return <span className="text-ink-3">n/a</span>;
  }
  const pad = size === 'lg' ? 'px-2.5 py-1 text-sm' : 'px-2 py-0.5 text-xs';
  return (
    <span
      className={`inline-flex items-center gap-1.5 rounded-sm font-semibold ${pad} ${STYLE[status]}`}
    >
      <span aria-hidden className={`inline-block size-2 rounded-full ${DOT[status]}`} />
      {STATUS_LABEL[status]}
    </span>
  );
}
