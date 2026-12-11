import { render, screen } from '@testing-library/react';
import { expect, test } from 'vitest';
import App from './App.tsx';
import { mockApi } from './test/fetchMock.ts';

test('renders the layout shell with the list route', async () => {
  mockApi({
    'GET /api/v1/slos': () => ({ body: { items: [] } }),
    'GET /api/v1/slos/summary': () => ({ body: { asOf: '2026-12-11T17:47:00Z', items: [] } }),
  });
  render(<App initialEntries={['/']} />);
  expect(await screen.findByRole('link', { name: 'SLO Manager' })).toBeTruthy();
  expect(screen.getByRole('group', { name: 'View as of' })).toBeTruthy();
  expect(await screen.findByRole('heading', { name: 'No SLOs yet' })).toBeTruthy();
});
