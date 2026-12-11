import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, test, vi } from 'vitest';
import App from '../App.tsx';
import { mockApi } from '../test/fetchMock.ts';
import { makeSlo, makeSummary, makeTimeseries } from '../test/fixtures.ts';

// ECharts needs a canvas; chart transforms are covered in charts/series.test.ts.
vi.mock('../charts/BurnDownChart.tsx', () => ({
  BurnDownChart: ({ ts }: { ts: { points: unknown[] } }) => (
    <div>burn-down chart, {ts.points.length} points</div>
  ),
}));
vi.mock('../charts/SliHistoryChart.tsx', () => ({
  SliHistoryChart: () => <div>sli history chart</div>,
}));

const slo = makeSlo({
  revision: 2,
  status: {
    rollup: { revision: 2, processedUntil: '2026-12-01T00:00:00Z', backfillComplete: false },
  },
});

function mockDetail() {
  return mockApi({
    [`GET /api/v1/slos/${slo.id}`]: () => ({ body: slo }),
    [`GET /api/v1/slos/${slo.id}/summary`]: () => ({ body: makeSummary({ revision: 1 }) }),
    [`GET /api/v1/slos/${slo.id}/timeseries`]: () => ({ body: makeTimeseries() }),
    [`DELETE /api/v1/slos/${slo.id}`]: () => ({ status: 204 }),
    [`POST /api/v1/slos/${slo.id}/backfill`]: () => ({ status: 202, body: slo }),
    'GET /api/v1/slos': () => ({ body: { items: [] } }),
    'GET /api/v1/slos/summary': () => ({ body: { asOf: '2026-12-11T17:47:00Z', items: [] } }),
  });
}

describe('SloDetailPage', () => {
  test('renders header, summary, switch-over state and charts', async () => {
    const { calls } = mockDetail();
    render(<App initialEntries={[`/slos/${slo.id}?range=24h`]} />);

    expect(await screen.findByRole('heading', { level: 1, name: 'API availability' })).toBeTruthy();
    expect(await screen.findByText('Healthy')).toBeTruthy();
    expect(
      screen.getByText(/Switch-over pending: showing revision 1 while revision 2/),
    ).toBeTruthy();
    expect(screen.getByText('99.931%')).toBeTruthy();
    const burn = screen.getByText('Burn rate').closest('div')!.parentElement!;
    expect(
      within(burn)
        .getAllByRole('term')
        .map((t) => t.textContent),
    ).toEqual(['5m', '1h', '6h', '24h']);
    expect(
      within(burn)
        .getAllByRole('definition')
        .map((d) => d.textContent),
    ).toEqual(['0', '15.9', '3.08', '1.85']);
    expect(await screen.findByText('burn-down chart, 3 points')).toBeTruthy();
    expect(screen.getByText('sli history chart')).toBeTruthy();

    // 24h preset: from = now - 24h, no `to` (live).
    const ts = calls.find((c) => c.path.endsWith('/timeseries'));
    expect(ts?.query.get('from')).toBeTruthy();
    expect(ts?.query.get('to')).toBeNull();
    expect(screen.getByRole('button', { name: '24h', pressed: true })).toBeTruthy();
  });

  test('deletes only after the in-page confirmation', async () => {
    const user = userEvent.setup();
    const { calls } = mockDetail();
    render(<App initialEntries={[`/slos/${slo.id}`]} />);

    await user.click(await screen.findByRole('button', { name: 'Delete' }));
    const dialog = screen.getByRole('alertdialog', { name: 'Delete “API availability”?' });
    expect(calls.some((c) => c.method === 'DELETE')).toBe(false);

    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByRole('alertdialog')).toBeNull();

    await user.click(screen.getByRole('button', { name: 'Delete' }));
    await user.click(screen.getByRole('button', { name: 'Delete SLO' }));
    await waitFor(() => expect(calls.some((c) => c.method === 'DELETE')).toBe(true));
    expect(await screen.findByText('Deleted “API availability”.')).toBeTruthy();
  });

  test('force backfill asks for confirmation first', async () => {
    const user = userEvent.setup();
    const { calls } = mockDetail();
    render(<App initialEntries={[`/slos/${slo.id}`]} />);
    await user.click(await screen.findByRole('button', { name: 'Force backfill' }));
    expect(
      screen.getByRole('alertdialog', { name: 'Recompute this SLO from source data?' }),
    ).toBeTruthy();
    await user.click(screen.getByRole('button', { name: 'Start backfill' }));
    await waitFor(() => expect(calls.some((c) => c.path.endsWith('/backfill'))).toBe(true));
    expect(await screen.findByText(/Backfill queued/)).toBeTruthy();
  });
});
