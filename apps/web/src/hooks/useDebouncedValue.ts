import { useEffect, useState } from 'react';

/**
 * Returns `value` once it has not changed for `delayMs`. `key` identifies the
 * value (e.g. a JSON string), so objects rebuilt on every render do not reset
 * the timer.
 */
export function useDebouncedValue<T>(value: T, key: string, delayMs: number): T {
  const [state, setState] = useState<{ key: string; value: T }>({ key, value });
  useEffect(() => {
    if (key === state.key) return;
    const t = setTimeout(() => setState({ key, value }), delayMs);
    return () => clearTimeout(t);
    // value is identified by key
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, delayMs, state.key]);
  return state.value;
}
