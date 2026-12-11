import { QueryClientProvider, type QueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { createBrowserRouter, createMemoryRouter } from 'react-router';
import { RouterProvider } from 'react-router/dom';
import { createQueryClient } from './lib/queryClient.ts';
import { routes } from './routes.tsx';

/**
 * The app. `initialEntries` switches to a memory router (tests); the browser
 * router is used otherwise.
 */
export default function App({
  initialEntries,
  queryClient,
}: {
  initialEntries?: string[];
  queryClient?: QueryClient;
}) {
  const [qc] = useState(() => queryClient ?? createQueryClient());
  const [router] = useState(() =>
    initialEntries ? createMemoryRouter(routes, { initialEntries }) : createBrowserRouter(routes),
  );
  return (
    <QueryClientProvider client={qc}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  );
}
