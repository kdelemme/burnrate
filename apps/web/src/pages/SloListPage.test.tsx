import { render, screen, within } from '@testing-library/react';
import { describe, expect, test } from 'vitest';
import App from '../App.tsx';
import { mockApi } from '../test/fetchMock.ts';
import { makeSlo, makeSummary, NOW } from '../test/fixtures.ts';

const healthy = makeSlo();
const violated = makeSlo({
  id: '0193a000-0000-7000-8000-000000000002',
  name: 'Checkout errors',
  description: '',
  revision: 2,
  status: {
    rollup: { revision: 2, processedUntil: '2026-12-01T00:00:00Z', backfillComplete: false },
  },
});
const noData = makeSlo({ id: '0193a000-0000-7000-8000-000000000003', name: 'Search availability' });

function mockList() {
  return mockApi({
    'GET /api/v1/slos': () => ({ body: { items: [healthy, violated, noData] } }),
    'GET /api/v1/slos/summary': (c) => ({
      body: {
        asOf: c.query.get('asOf') ?? '2026-12-11T17:47:00Z',
        items: [
          makeSummary({ asOf: c.query.get('asOf') ?? NOW }),
          makeSummary({
            sloId: violated.id,
            revision: 1, // serving the previous revision: switch-over pending
            sli: 0.98,
            budgetRemaining: -19,
            burnRates: { '1h': 30, '24h': null, '5m': 120.5, '6h': 2 },
            status: 'VIOLATED',
          }),
          makeSummary({
            sloId: noData.id,
            sli: null,
            budgetRemaining: null,
            good: 0,
            total: 0,
            burnRates: { '1h': null, '24h': null, '5m': null, '6h': null },
            status: 'NO_DATA',
          }),
        ],
      },
    }),
  });
}

function bodyRows() {
  const [, tbody] = screen.getAllByRole('rowgroup');
  return within(tbody!).getAllByRole('row');
}

describe('SloListPage', () => {
  test('shows SLOs sorted by severity with status, SLI, budget and burn rates', async () => {
    mockList();
    render(<App initialEntries={['/']} />);

    expect(await screen.findByRole('link', { name: 'Checkout errors' })).toBeTruthy();
    await screen.findByText('Violated');
    expect(screen.getByText('3 SLOs')).toBeTruthy();

    const rows = bodyRows();
    expect(rows.map((r) => within(r).getAllByRole('link')[0]?.textContent)).toEqual([
      'Checkout errors',
      'Search availability',
      'API availability',
    ]);

    const [checkout, search, api] = rows as [HTMLElement, HTMLElement, HTMLElement];
    // Burn rates in fixed 5m, 1h, 6h, 24h order although the API sends them alphabetically.
    const cells = within(checkout).getAllByRole('cell');
    expect(cells.slice(4, 8).map((c) => c.textContent)).toEqual(['120.5', '30.0', '2.00', 'n/a']);
    expect(within(checkout).getByText('98.000%')).toBeTruthy();
    expect(
      within(checkout).getByRole('img', { name: 'Error budget remaining -1900.0%' }),
    ).toBeTruthy();
    expect(within(checkout).getByText('Switch-over pending')).toBeTruthy();

    expect(within(search).getByText('No data')).toBeTruthy();
    expect(within(search).getByRole('img', { name: 'Error budget remaining n/a' })).toBeTruthy();

    expect(within(api).getByText('Healthy')).toBeTruthy();
    expect(within(api).getByText('99.931%')).toBeTruthy();
    expect(within(api).getByText('30.6%')).toBeTruthy();
    expect(within(api).getByText('Rolling 30d')).toBeTruthy();
    expect(within(api).getByRole('link', { name: 'API availability' }).getAttribute('href')).toBe(
      `/slos/${healthy.id}`,
    );
  });

  test('passes ?asOf= to the summaries request and keeps it in links', async () => {
    const asOf = '2026-12-04T17:45:00.000Z';
    const { calls } = mockList();
    render(<App initialEntries={[`/?asOf=${asOf}`]} />);
    await screen.findByText('Violated');
    const summaryCall = calls.find((c) => c.path === '/api/v1/slos/summary');
    expect(summaryCall?.query.get('asOf')).toBe(asOf);
    expect(screen.getByRole('link', { name: 'API availability' }).getAttribute('href')).toBe(
      `/slos/${healthy.id}?asOf=${encodeURIComponent(asOf)}`,
    );
    expect(screen.getByText(/Showing SLO state as of/)).toBeTruthy();
    // A week back on an SLO created today: the window predates the rolled-up history.
    expect(screen.getAllByText('Partial window').length).toBeGreaterThan(0);
  });

  test('shows an empty state with a create call to action', async () => {
    mockApi({
      'GET /api/v1/slos': () => ({ body: { items: [] } }),
      'GET /api/v1/slos/summary': () => ({ body: { asOf: '2026-12-11T17:47:00Z', items: [] } }),
    });
    render(<App initialEntries={['/']} />);
    expect(await screen.findByRole('heading', { name: 'No SLOs yet' })).toBeTruthy();
    // Header navigation and the call to action.
    expect(screen.getAllByRole('link', { name: 'Create SLO' })).toHaveLength(2);
  });

  test('shows the API error when the list fails', async () => {
    mockApi({
      'GET /api/v1/slos': () => ({
        status: 500,
        body: { error: { code: 'internal', message: 'internal error' } },
      }),
    });
    render(<App initialEntries={['/']} />);
    expect(
      await screen.findByText('The SLO list could not be loaded', {}, { timeout: 5000 }),
    ).toBeTruthy();
  });
});
