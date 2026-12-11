import { useState } from 'react';
import { useAsOf } from '../lib/urlState.ts';
import { floorToMinute, formatUtc, fromUtcInputValue, toUtcInputValue } from './formatters.ts';

const PRESETS: { label: string; ms: number }[] = [
  { label: '1h ago', ms: 3600_000 },
  { label: '24h ago', ms: 86400_000 },
  { label: '7d ago', ms: 7 * 86400_000 },
];

/**
 * Global "as of" control stored in `?asOf=` (UTC). Empty means live: views
 * follow now and refresh every minute.
 */
export function AsOfPicker() {
  const [asOf, setAsOf] = useAsOf();
  const [draft, setDraft] = useState<string | null>(null);
  const inputValue = draft ?? (asOf ? toUtcInputValue(asOf) : '');

  const apply = (v: string) => {
    const iso = fromUtcInputValue(v);
    setDraft(null);
    if (iso) setAsOf(iso);
  };

  return (
    <div className="flex items-center gap-1.5" role="group" aria-label="View as of">
      <button
        type="button"
        className={`h-7 rounded px-2.5 text-[13px] font-medium ${
          asOf ? 'text-white/75 hover:bg-white/10' : 'bg-white text-ink'
        }`}
        aria-pressed={!asOf}
        onClick={() => {
          setDraft(null);
          setAsOf(undefined);
        }}
      >
        Live
      </button>
      {PRESETS.map((p) => (
        <button
          key={p.label}
          type="button"
          className="h-7 rounded px-2 text-[13px] text-white/75 hover:bg-white/10 hover:text-white"
          onClick={() => {
            setDraft(null);
            setAsOf(new Date(floorToMinute(new Date()).getTime() - p.ms).toISOString());
          }}
        >
          {p.label}
        </button>
      ))}
      <label className="ml-1 flex items-center gap-1.5 text-[13px] text-white/75">
        <span>As of</span>
        <input
          type="datetime-local"
          aria-label="As of (UTC)"
          className={`h-7 rounded border px-1.5 text-[13px] [color-scheme:dark] ${
            asOf
              ? 'border-warn-fill bg-white/10 text-white'
              : 'border-white/25 bg-transparent text-white'
          }`}
          value={inputValue}
          max={toUtcInputValue(new Date().toISOString())}
          onChange={(e) => setDraft(e.target.value)}
          onBlur={(e) => {
            if (draft !== null) apply(e.target.value);
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') apply(e.currentTarget.value);
            if (e.key === 'Escape') setDraft(null);
          }}
        />
        <span>UTC</span>
      </label>
    </div>
  );
}

/** Strip under the header while viewing the past, so history is never mistaken for live. */
export function AsOfBanner() {
  const [asOf, setAsOf] = useAsOf();
  if (!asOf) return null;
  return (
    <div className="border-b border-warn-fill/40 bg-warn-tint">
      <div className="mx-auto flex max-w-[1320px] items-center gap-3 px-6 py-1.5 text-[13px] text-warn">
        <span>
          Showing SLO state as of <strong className="font-semibold">{formatUtc(asOf)}</strong>.
          Values do not refresh.
        </span>
        <button
          type="button"
          className="font-semibold underline underline-offset-2"
          onClick={() => setAsOf(undefined)}
        >
          Return to live
        </button>
      </div>
    </div>
  );
}
