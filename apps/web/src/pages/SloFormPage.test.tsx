import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, test } from 'vitest';
import App from '../App.tsx';
import { mockApi } from '../test/fetchMock.ts';

describe('SloFormPage', () => {
  test('previews the indicator and maps a server 422 onto the right field', async () => {
    const user = userEvent.setup();
    const { calls } = mockApi({
      'POST /api/v1/slos/validate': (c) => {
        const good = (c.body as { good: string }).good;
        return good === 'nope = 1'
          ? {
              status: 422,
              body: {
                error: {
                  code: 'validation_failed',
                  message: 'the SLO definition is invalid',
                  details: [
                    {
                      field: 'indicator.good',
                      code: 'column_not_found',
                      message: 'Unknown column nope',
                    },
                  ],
                },
              },
            }
          : { body: { good: 990, total: 1000, sli: 0.99 } };
      },
      'POST /api/v1/slos': () => ({
        status: 422,
        body: {
          error: {
            code: 'validation_failed',
            message: 'the SLO definition is invalid',
            details: [
              { field: 'indicator.good', code: 'column_not_found', message: 'Unknown column nope' },
            ],
          },
        },
      }),
    });
    render(<App initialEntries={['/slos/new']} />);

    await user.type(await screen.findByLabelText('Name'), 'Checkout errors');
    await user.type(screen.getByLabelText('Good events'), 'status < 500');
    // Debounced preview shows last-hour counts.
    expect(await screen.findByText('990', {}, { timeout: 3000 })).toBeTruthy();
    expect(screen.getByText('99.000%')).toBeTruthy();

    await user.clear(screen.getByLabelText('Good events'));
    await user.type(screen.getByLabelText('Good events'), 'nope = 1');
    expect(await screen.findByText('Unknown column nope', {}, { timeout: 3000 })).toBeTruthy();

    await user.click(screen.getByRole('button', { name: 'Create SLO' }));
    await waitFor(() =>
      expect(calls.some((c) => c.method === 'POST' && c.path === '/api/v1/slos')).toBe(true),
    );
    const post = calls.find((c) => c.method === 'POST' && c.path === '/api/v1/slos');
    expect(post?.body).toMatchObject({ name: 'Checkout errors', objective: { target: 0.999 } });

    const good = screen.getByLabelText('Good events');
    await waitFor(() => expect(good.getAttribute('aria-invalid')).toBe('true'));
    expect(document.getElementById(good.getAttribute('aria-describedby')!)?.textContent).toBe(
      'Unknown column nope',
    );
  });

  test('blocks submit on client-side rules', async () => {
    const user = userEvent.setup();
    const { calls } = mockApi({});
    render(<App initialEntries={['/slos/new']} />);
    const pct = await screen.findByLabelText('Objective');
    await user.clear(pct);
    await user.type(pct, '100');
    await user.click(screen.getByRole('button', { name: 'Create SLO' }));
    expect(await screen.findByText('Name is required')).toBeTruthy();
    expect(screen.getByText('Objective must be greater than 0% and less than 100%')).toBeTruthy();
    expect(calls.some((c) => c.path === '/api/v1/slos')).toBe(false);
  });
});
