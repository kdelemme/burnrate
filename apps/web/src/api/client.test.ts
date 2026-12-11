import { describe, expect, test } from 'vitest';
import { json, mockApi } from '../test/fetchMock.ts';
import { ApiError, apiRequest, apiUrl, parseErrorResponse } from './client.ts';

describe('parseErrorResponse', () => {
  test('parses a 422 validation envelope with field errors', async () => {
    const err = await parseErrorResponse(
      json(422, {
        error: {
          code: 'validation_failed',
          message: 'the SLO definition is invalid',
          details: [
            { field: 'indicator.good', code: 'column_not_found', message: 'Unknown column nope' },
            { field: 'objective.target', code: 'out_of_range', message: 'must be in (0,1)' },
          ],
        },
      }),
    );
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(422);
    expect(err.code).toBe('validation_failed');
    expect(err.message).toBe('the SLO definition is invalid');
    expect(err.fieldErrors).toHaveLength(2);
    expect(err.errorsFor('indicator').map((e) => e.field)).toEqual(['indicator.good']);
  });

  test('parses a 400 bad_request with query parameter details', async () => {
    const err = await parseErrorResponse(
      json(400, {
        error: {
          code: 'bad_request',
          message: 'from must be before to',
          details: [{ field: 'from', code: 'invalid_range', message: 'from must be before to' }],
        },
      }),
    );
    expect(err.code).toBe('bad_request');
    expect(err.errorsFor('from')).toHaveLength(1);
  });

  test('drops malformed details and keeps the message', async () => {
    const err = await parseErrorResponse(
      json(404, { error: { code: 'not_found', message: 'SLO not found', details: [{ nope: 1 }] } }),
    );
    expect(err.code).toBe('not_found');
    expect(err.fieldErrors).toEqual([]);
  });

  test('falls back for non-JSON bodies (proxy errors)', async () => {
    const err = await parseErrorResponse(new Response('<html>Bad Gateway</html>', { status: 502 }));
    expect(err.code).toBe('http_502');
    expect(err.message).toMatch(/unreachable/);
  });
});

describe('apiRequest', () => {
  test('prefixes /api/v1, drops empty params and sends JSON', async () => {
    const { calls } = mockApi({
      'POST /api/v1/slos/validate': () => ({ body: { good: 1, total: 2, sli: 0.5 } }),
    });
    const out = await apiRequest('/slos/validate', {
      method: 'POST',
      body: { good: 'x' },
      query: { a: '1', b: undefined, c: '' },
    });
    expect(out).toEqual({ good: 1, total: 2, sli: 0.5 });
    expect(calls[0]?.query.toString()).toBe('a=1');
    expect(calls[0]?.body).toEqual({ good: 'x' });
  });

  test('throws ApiError on non-2xx and returns undefined on 204', async () => {
    mockApi({
      'DELETE /api/v1/slos/x': () => ({ status: 204 }),
      'GET /api/v1/slos/y': () => ({
        status: 404,
        body: { error: { code: 'not_found', message: 'SLO not found' } },
      }),
    });
    await expect(apiRequest('/slos/x', { method: 'DELETE' })).resolves.toBeUndefined();
    await expect(apiRequest('/slos/y')).rejects.toMatchObject({ status: 404, code: 'not_found' });
  });

  test('apiUrl', () => {
    expect(apiUrl('/slos/summary', { asOf: '2026-12-11T00:00:00.000Z' })).toBe(
      '/api/v1/slos/summary?asOf=2026-12-11T00%3A00%3A00.000Z',
    );
  });
});
