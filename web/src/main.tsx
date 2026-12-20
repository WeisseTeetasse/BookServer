import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "react-router";
import { router } from "./router";
import { createQueryClient } from "./api/queryClient";
import { startEventStream } from "./api/events";
import "./styles.css";

const queryClient = createQueryClient({
  queries: {
    // Show cached data at once, refresh quietly in the background.
    staleTime: 30_000,
    gcTime: 30 * 60_000,
    refetchOnWindowFocus: false,
    retry: 2,
  },
});

startEventStream(queryClient);

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </StrictMode>,
);
