// Entry point of the mcp-dsagent console: theme, query client and the file-based router.
import ReactDOM from "react-dom/client";
import { createRouter, RouterProvider } from "@tanstack/react-router";
import { MutationCache, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { toast } from "sonner";
import { GeneralErrorComponent, ThemeContextProvider } from "@eunomia/ui";
import { routeTree } from "./routeTree.gen";
import "./index.css";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 1500,
      retry: (n, err) => n < 2 && (err as { status?: number }).status !== 401,
    },
  },
  mutationCache: new MutationCache({
    onError: (error, _v, _c, mutation) => {
      if (!mutation.options.onError) toast.error(error.message);
    },
  }),
});

const router = createRouter({
  routeTree,
  context: { queryClient },
  basepath: import.meta.env.BASE_URL.replace(/\/$/, "") || "/",
  defaultPendingMs: Infinity,
  defaultPreload: "intent",
  defaultErrorComponent: GeneralErrorComponent,
});

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}

ReactDOM.createRoot(document.getElementById("root")!).render(
  <ThemeContextProvider>
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </ThemeContextProvider>,
);
