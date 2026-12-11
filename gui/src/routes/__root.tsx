// Root layout: admin-token gate, then the ds-agent style shell (sidebar, header, toasts).
import { useEffect, useState } from "react";
import type { QueryClient } from "@tanstack/react-query";
import { createRootRouteWithContext, Link, Outlet, useRouterState } from "@tanstack/react-router";
import { Loader2 } from "lucide-react";
import {
  AppShellHeader,
  GeneralErrorComponent,
  GlobalLoadingIndicator,
  NavigationProvider,
  SidebarInset,
  SidebarProvider,
  Toaster,
} from "@eunomia/ui";
import { Sidebar } from "@/components/Sidebar";
import { TokenSignIn } from "@/components/TokenSignIn";
import { adminToken, api, ApiError, UNAUTHORIZED } from "@/lib/api";

export const Route = createRootRouteWithContext<{ queryClient: QueryClient }>()({
  component: RootComponent,
  errorComponent: GeneralErrorComponent,
});

type Gate = "checking" | "open" | "signin";

const ROUTE_LABELS = { invocations: "Invocations", operations: "Operations", tools: "Tools", connector: "Connection", server: "Server" };

function RootComponent() {
  const [gate, setGate] = useState<Gate>("checking");
  const [reason, setReason] = useState<string>();
  const pathname = useRouterState({ select: (s) => s.location.pathname });

  useEffect(() => {
    // The admin API may run without a token (admin.token empty): probe before asking for one.
    api
      .info()
      .then(() => setGate("open"))
      .catch((e) => {
        setGate(e instanceof ApiError && e.status === 401 ? "signin" : "open");
      });
    const onUnauthorized = () => {
      // Only a token that worked before can "end"; a first visit just asks for one.
      if (adminToken.get()) setReason("The session ended: the admin token was rejected.");
      adminToken.clear();
      setGate("signin");
    };
    window.addEventListener(UNAUTHORIZED, onUnauthorized);
    return () => window.removeEventListener(UNAUTHORIZED, onUnauthorized);
  }, []);

  if (gate === "checking") {
    return (
      <div className="flex h-screen w-full items-center justify-center">
        <Loader2 className="h-8 w-8 animate-spin text-brand-sky" />
      </div>
    );
  }
  if (gate === "signin") return <TokenSignIn reason={reason} onSignedIn={() => setGate("open")} />;

  const signedIn = adminToken.get() !== "";
  return (
    <NavigationProvider link={Link as never} activePath={pathname}>
      <SidebarProvider>
        <Sidebar />
        <SidebarInset>
          <AppShellHeader
            activePath={pathname}
            routeLabels={ROUTE_LABELS}
            rootBreadcrumb={{ label: "Console", href: "/" }}
            user={signedIn ? { userId: "admin", username: "Admin token", role: "/admin", root: true } : null}
            onSignOut={() => {
              adminToken.clear();
              setReason(undefined);
              setGate("signin");
            }}
          />
          <div className="flex h-full w-full min-w-0 flex-1 flex-col items-start justify-start gap-4 px-3 pb-4 pt-1">
            <Outlet />
          </div>
        </SidebarInset>
      </SidebarProvider>
      <Toaster richColors />
      <GlobalLoadingIndicator />
    </NavigationProvider>
  );
}
