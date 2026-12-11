import { Link, useRouteError } from 'react-router';

export function NotFound() {
  return (
    <section className="py-10">
      <h1 className="text-xl font-semibold">Page not found</h1>
      <p className="mt-2 text-ink-2">
        This address does not match any page.{' '}
        <Link className="text-accent underline" to="/">
          Go to the SLO list
        </Link>
        .
      </p>
    </section>
  );
}

export function RouteError() {
  const error = useRouteError();
  return (
    <section className="mx-auto max-w-3xl py-10">
      <h1 className="text-xl font-semibold">Something broke while rendering this page</h1>
      <pre className="mt-3 overflow-auto rounded bg-surface p-3 text-[12px] text-bad">
        {error instanceof Error ? error.message : String(error)}
      </pre>
      <Link className="mt-3 inline-block text-accent underline" to="/">
        Go to the SLO list
      </Link>
    </section>
  );
}
