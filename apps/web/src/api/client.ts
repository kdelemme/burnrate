import type { FieldError } from './types.ts';

export const API_PREFIX = '/api/v1';

/**
 * An API failure. `status` is the HTTP status (0 for network errors), `code`
 * the server's error code (e.g. validation_failed, bad_request, not_found) and
 * `fieldErrors` the parsed `details` when they are field errors.
 */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly fieldErrors: FieldError[];

  constructor(status: number, code: string, message: string, fieldErrors: FieldError[] = []) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.fieldErrors = fieldErrors;
  }

  /** Field errors for one path (or its children, e.g. "indicator" matches "indicator.good"). */
  errorsFor(field: string): FieldError[] {
    return this.fieldErrors.filter((e) => e.field === field || e.field.startsWith(field + '.'));
  }
}

export function isApiError(err: unknown): err is ApiError {
  return err instanceof ApiError;
}

function isFieldError(v: unknown): v is FieldError {
  if (typeof v !== 'object' || v === null) return false;
  const o = v as Record<string, unknown>;
  return typeof o.field === 'string' && typeof o.code === 'string' && typeof o.message === 'string';
}

/**
 * Builds an ApiError from a non-2xx response. The body is the uniform
 * `{error:{code,message,details}}` envelope; anything else (a proxy error page,
 * an empty body) falls back to the status text.
 */
export async function parseErrorResponse(res: Response): Promise<ApiError> {
  let body: unknown;
  try {
    const text = await res.text();
    body = text ? JSON.parse(text) : undefined;
  } catch {
    body = undefined;
  }
  const env =
    typeof body === 'object' && body !== null && 'error' in body
      ? (body as { error: unknown }).error
      : undefined;
  if (typeof env === 'object' && env !== null) {
    const e = env as Record<string, unknown>;
    const code = typeof e.code === 'string' ? e.code : 'http_' + res.status;
    const message =
      typeof e.message === 'string' && e.message ? e.message : fallbackMessage(res.status);
    const details = Array.isArray(e.details) ? e.details.filter(isFieldError) : [];
    return new ApiError(res.status, code, message, details);
  }
  return new ApiError(res.status, 'http_' + res.status, fallbackMessage(res.status));
}

function fallbackMessage(status: number): string {
  if (status === 502 || status === 503 || status === 504) {
    return `The API is unreachable (HTTP ${status}). Check that the api service is running.`;
  }
  return `Request failed with HTTP ${status}.`;
}

export type QueryParams = Record<string, string | undefined>;

export interface RequestOptions {
  method?: 'GET' | 'POST' | 'PUT' | 'DELETE';
  query?: QueryParams;
  body?: unknown;
  signal?: AbortSignal;
}

/** Builds `/api/v1<path>?<query>`, dropping undefined and empty params. */
export function apiUrl(path: string, query?: QueryParams): string {
  const qs = new URLSearchParams();
  for (const [k, v] of Object.entries(query ?? {})) {
    if (v !== undefined && v !== '') qs.set(k, v);
  }
  const s = qs.toString();
  return API_PREFIX + path + (s ? '?' + s : '');
}

/**
 * Calls the API and returns the parsed JSON body (undefined for 204). Non-2xx
 * responses throw an ApiError; network failures throw an ApiError with status 0.
 */
export async function apiRequest<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const init: RequestInit = { method: opts.method ?? 'GET', signal: opts.signal, headers: {} };
  if (opts.body !== undefined) {
    init.body = JSON.stringify(opts.body);
    init.headers = { 'Content-Type': 'application/json' };
  }
  let res: Response;
  try {
    res = await fetch(apiUrl(path, opts.query), init);
  } catch (err) {
    if (err instanceof DOMException && err.name === 'AbortError') throw err;
    throw new ApiError(0, 'network_error', 'The API could not be reached. Check your connection.');
  }
  if (!res.ok) throw await parseErrorResponse(res);
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  return (text ? JSON.parse(text) : undefined) as T;
}
