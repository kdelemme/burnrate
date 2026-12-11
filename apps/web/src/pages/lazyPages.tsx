import { lazy, Suspense, type ReactNode } from 'react';

// The list is the landing page; the detail (charts) and form (validation)
// pages load on first use to keep the initial bundle small.
const SloDetailPage = lazy(() =>
  import('./SloDetailPage.tsx').then((m) => ({ default: m.SloDetailPage })),
);
const SloFormPage = lazy(() =>
  import('./SloFormPage.tsx').then((m) => ({ default: m.SloFormPage })),
);

function Page({ children }: { children: ReactNode }) {
  return <Suspense fallback={<p className="py-10 text-ink-2">Loading…</p>}>{children}</Suspense>;
}

export function SloDetailRoute() {
  return (
    <Page>
      <SloDetailPage />
    </Page>
  );
}

export function SloCreateRoute() {
  return (
    <Page>
      <SloFormPage mode="create" />
    </Page>
  );
}

export function SloEditRoute() {
  return (
    <Page>
      <SloFormPage mode="edit" />
    </Page>
  );
}
