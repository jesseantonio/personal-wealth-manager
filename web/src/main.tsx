import "./index.css";

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router";

import { App } from "./App";
import { ApiError } from "./lib/api";
import { ClaudeProvider } from "./lib/claude";
import { FreshnessProvider } from "./lib/freshness";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // Um erro de validação (4xx) não melhora tentando de novo.
      retry: (failures, error) =>
        failures < 2 && !(error instanceof ApiError && error.status >= 400 && error.status < 500),
      staleTime: 2_000,
    },
  },
});

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <FreshnessProvider>
        <ClaudeProvider>
          <BrowserRouter>
            <App />
          </BrowserRouter>
        </ClaudeProvider>
      </FreshnessProvider>
    </QueryClientProvider>
  </StrictMode>,
);
