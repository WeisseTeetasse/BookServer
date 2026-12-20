// Rendering helpers: a fresh QueryClient per test (no retries, so a failed
// request shows at once) and a memory router around the component.
import type { ReactElement, ReactNode } from "react";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { createQueryClient } from "../api/queryClient";
import { createMemoryRouter, RouterProvider, type RouteObject } from "react-router";
import { render, renderHook } from "@testing-library/react";

export function testQueryClient() {
  return createQueryClient({
    queries: { retry: false, gcTime: Infinity, refetchOnWindowFocus: false },
    mutations: { retry: false },
  });
}

export function withQuery(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

/**
 * Renders `ui` at `url` inside a memory router. `path` is the route pattern
 * the element is mounted at (default "*"); other paths render a marker with
 * the location, so navigation can be asserted by text.
 */
export function renderAt(ui: ReactElement, { url = "/", path = "*", qc = testQueryClient(), routes = [] as RouteObject[] } = {}) {
  const router = createMemoryRouter(
    [
      { path, element: ui },
      ...routes,
      ...(path === "*" ? [] : [{ path: "*", element: <Where /> }]),
    ],
    { initialEntries: [url] },
  );
  const view = render(
    <QueryClientProvider client={qc}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return { ...view, router, qc };
}

function Where() {
  return <p data-testid="elsewhere">elsewhere</p>;
}

export function renderHookWithQuery<T>(hook: () => T, qc = testQueryClient()) {
  return { ...renderHook(hook, { wrapper: withQuery(qc) }), qc };
}
