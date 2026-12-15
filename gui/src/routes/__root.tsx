import { AdminWorkspace } from "@eunomia/ui";
// Root layout: admin-token gate, then the ds-agent style shell (sidebar, header, toasts).
import { useEffect, useState } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { createRootRouteWithContext, Link, Outlet, useRouterState } from "@tanstack/react-router";
import { Loader2 } from "lucide-react";
import {
  AppShellHeader,
  QuickNavigation,
  GeneralErrorComponent,
  NavigationProvider,
  SidebarInset,
  SidebarProvider,
  Toaster,
} from "@eunomia/ui";
import { Sidebar, NAV_GROUPS } from "@/components/Sidebar";
import { TokenSignIn } from "@/components/TokenSignIn";
import { adminToken, api, ApiError, UNAUTHORIZED } from "@/lib/api";

export const Route = createRootRouteWithContext<{ queryClient: QueryClient }>()({
  component: RootComponent,
  errorComponent: GeneralErrorComponent,
});

type Gate = "checking" | "open" | "signin";

const ROUTE_LABELS = {
  invocations: "Invocations",
  operations: "Operations",
  tools: "Tools",
  connector: "Connection",
  server: "Server",
};

function RootComponent() {
  const client = useQueryClient();
  const [gate, setGate] = useState<Gate>("checking");
  const [reason, setReason] = useState<string>();
  const pathname = useRouterState({ select: (s) => s.location.pathname });

  useEffect(() => {
    document.title =
      (NAV_GROUPS.flatMap((group) => group.items).find(
        (item) => pathname === item.url || pathname.startsWith(item.url + "/"),
      )?.title ?? "Overview") + " · MCP Mediator";
  }, [pathname]);
  useEffect(() => {
    if (gate === "open") client.setQueryData(["console-ready"], true);
    else if (gate === "signin") client.clear();
  }, [client, gate]);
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
            rightActionsSlot={<QuickNavigation groups={NAV_GROUPS} />}
            rootBreadcrumb={{ label: "Console", href: "/" }}
            user={
              signedIn
                ? { userId: "admin", username: "Admin token", role: "/admin", root: true }
                : null
            }
            onSignOut={() => {
              adminToken.clear();
              setReason(undefined);
              setGate("signin");
            }}
          />
          <AdminWorkspace>
            <Outlet />
          </AdminWorkspace>
        </SidebarInset>
      </SidebarProvider>
      <Toaster richColors />
    </NavigationProvider>
  );
}
