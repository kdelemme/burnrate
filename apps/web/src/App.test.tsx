import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, test } from 'vitest';
import App from './App.tsx';

afterEach(cleanup);

test('renders the layout shell with the placeholder route', async () => {
  render(<App />);
  expect(await screen.findByRole('link', { name: 'SLO Manager' })).toBeTruthy();
  expect(screen.getByRole('heading', { name: 'Service level objectives' })).toBeTruthy();
});
