// Navigation of the console, grouped like the ds-agent admin.
import { ArrowLeftRight, Gauge, Info, Plug, ScrollText, Wrench } from "lucide-react";
import { AppShellSidebar, type NavGroup } from "@eunomia/ui";

export const NAV_GROUPS: NavGroup[] = [
  {
    title: "Mediation",
    items: [
      { title: "Overview", url: "/", icon: Gauge },
      { title: "Invocations", url: "/invocations", section: "/invocations", icon: ScrollText },
      { title: "Operations", url: "/operations", icon: ArrowLeftRight },
    ],
  },
  {
    title: "MCP",
    items: [{ title: "Tools", url: "/tools", section: "/tools", icon: Wrench }],
  },
  {
    title: "Connector",
    items: [
      { title: "Connection", url: "/connector", icon: Plug },
      { title: "Server", url: "/server", icon: Info },
    ],
  },
];

export function Sidebar() {
  return <AppShellSidebar productName="MCP Mediator" homeTo="/" navGroups={NAV_GROUPS} />;
}
