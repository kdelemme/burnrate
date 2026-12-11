import type { RouteObject } from 'react-router';
import { Layout } from './components/Layout.tsx';
import { NotFound, RouteError } from './components/RouteErrors.tsx';
import { SloCreateRoute, SloDetailRoute, SloEditRoute } from './pages/lazyPages.tsx';
import { SloListPage } from './pages/SloListPage.tsx';

// Phase 7 adds /channels here and an alert panel on the detail page.
export const routes: RouteObject[] = [
  {
    path: '/',
    element: <Layout />,
    errorElement: <RouteError />,
    children: [
      { index: true, element: <SloListPage /> },
      { path: 'slos/new', element: <SloCreateRoute /> },
      { path: 'slos/:id', element: <SloDetailRoute /> },
      { path: 'slos/:id/edit', element: <SloEditRoute /> },
      { path: '*', element: <NotFound /> },
    ],
  },
];
