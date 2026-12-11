import { useState } from 'react';
import type { Step } from '../api/types.ts';
import {
  allowedSteps,
  rangeSeconds,
  RANGE_PRESETS,
  type RangePreset,
  type RangeSpec,
} from '../lib/range.ts';
import { fromUtcInputValue, toUtcInputValue } from './formatters.ts';

function presetLabel(p: RangePreset, windowDuration: string): string {
  return p === 'window' ? `Window (${windowDuration})` : p;
}

/**
 * Chart range presets (relative to the as-of time), a custom absolute range
 * and the bucket step. State lives in the URL (see useRange / useStep).
 */
export function RangePicker({
  range,
  onRangeChange,
  windowDuration,
  step,
  onStepChange,
  effective,
}: {
  range: RangeSpec;
  onRangeChange: (r: RangeSpec) => void;
  windowDuration: string;
  step: Step | undefined;
  onStepChange: (s: Step | undefined) => void;
  /** Effective range of the last response, used to seed the custom inputs. */
  effective?: { from: string; to: string };
}) {
  const [custom, setCustom] = useState<{ from: string; to: string } | null>(null);
  const [customError, setCustomError] = useState<string | null>(null);
  // Hide the 30d preset when it equals the window.
  const presets = RANGE_PRESETS.filter((p) => !(p === '30d' && windowDuration === '30d'));
  const steps = allowedSteps(rangeSeconds(range, windowDuration), windowDuration);
  const customOpen = custom !== null;

  const openCustom = () => {
    const seed =
      range.kind === 'custom'
        ? range
        : (effective ?? { from: new Date().toISOString(), to: new Date().toISOString() });
    setCustom({ from: toUtcInputValue(seed.from), to: toUtcInputValue(seed.to) });
    setCustomError(null);
  };

  const applyCustom = () => {
    if (!custom) return;
    const from = fromUtcInputValue(custom.from);
    const to = fromUtcInputValue(custom.to);
    if (!from || !to) {
      setCustomError('Enter both start and end.');
      return;
    }
    if (Date.parse(from) >= Date.parse(to)) {
      setCustomError('Start must be before end.');
      return;
    }
    setCustom(null);
    onRangeChange({ kind: 'custom', from, to });
  };

  const segBtn = (active: boolean) =>
    `h-7 px-2.5 text-[13px] border-r border-rule last:border-r-0 ${
      active ? 'bg-ink text-white font-medium' : 'bg-surface text-ink-2 hover:bg-canvas'
    }`;

  return (
    <div className="flex flex-wrap items-center gap-3">
      <div
        className="inline-flex overflow-hidden rounded border border-rule"
        role="group"
        aria-label="Chart range"
      >
        {presets.map((p) => (
          <button
            key={p}
            type="button"
            className={segBtn(range.kind === 'preset' && range.preset === p)}
            aria-pressed={range.kind === 'preset' && range.preset === p}
            onClick={() => {
              setCustom(null);
              onRangeChange({ kind: 'preset', preset: p });
            }}
          >
            {presetLabel(p, windowDuration)}
          </button>
        ))}
        <button
          type="button"
          className={segBtn(range.kind === 'custom' || customOpen)}
          aria-pressed={range.kind === 'custom'}
          aria-expanded={customOpen}
          onClick={() => (customOpen ? setCustom(null) : openCustom())}
        >
          Custom
        </button>
      </div>

      <label className="flex items-center gap-1.5 text-[13px] text-ink-2">
        Step
        <select
          className="h-7 rounded border border-rule bg-surface px-1.5 text-[13px] text-ink"
          value={step ?? ''}
          onChange={(e) => onStepChange((e.target.value || undefined) as Step | undefined)}
        >
          <option value="">Auto</option>
          {steps.map((s) => (
            <option key={s} value={s}>
              {s}
            </option>
          ))}
        </select>
      </label>

      {customOpen && (
        <form
          className="flex basis-full flex-wrap items-center gap-2 text-[13px]"
          onSubmit={(e) => {
            e.preventDefault();
            applyCustom();
          }}
        >
          <label className="flex items-center gap-1.5 text-ink-2">
            From
            <input
              type="datetime-local"
              className="field h-7 w-auto"
              value={custom.from}
              onChange={(e) => setCustom({ ...custom, from: e.target.value })}
            />
          </label>
          <label className="flex items-center gap-1.5 text-ink-2">
            To
            <input
              type="datetime-local"
              className="field h-7 w-auto"
              value={custom.to}
              onChange={(e) => setCustom({ ...custom, to: e.target.value })}
            />
          </label>
          <span className="text-ink-3">UTC</span>
          <button type="submit" className="btn btn-sm btn-primary">
            Apply range
          </button>
          <button type="button" className="btn btn-sm" onClick={() => setCustom(null)}>
            Cancel
          </button>
          {customError && (
            <span role="alert" className="text-bad">
              {customError}
            </span>
          )}
        </form>
      )}
    </div>
  );
}
