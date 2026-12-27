"use client";

import { useState } from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import {
  Activity,
  AlertOctagon,
  BarChart3,
  BookOpen,
  FlaskConical,
  History,
  Network,
  Orbit, Menu, X, GitCompare, Route,
} from "lucide-react";
import type { OperatingMode } from "@/lib/mode";

const NAV_GROUPS = [
  {
    label: "Monitor",
    items: [
      { href: "/", label: "Operations", icon: Activity },
      { href: "/monitor", label: "Read telemetry", icon: BarChart3 },
      { href: "/incidents", label: "Incidents", icon: AlertOctagon },
      { href: "/reliability", label: "Reliability reports", icon: BarChart3 },
    ],
  },
  {
    label: "Experiment",
    items: [
      { href: "/playground", label: "Chaos Playground", icon: FlaskConical },
      { href: "/experiments", label: "Experiment Library", icon: History },
      { href: "/compare", label: "Compare runs", icon: GitCompare },
    ],
  },
  {
    label: "Learn",
    items: [
      { href: "/academy", label: "Reliability Academy", icon: BookOpen },
      { href: "/architecture", label: "Architecture", icon: Network },
    ],
  },
];

export function NavSidebar({ mode }: { mode: OperatingMode }) {
  const pathname = usePathname();
  const isDemo = mode === "demo";

  const [open, setOpen] = useState(false);
  const investigate = { label: "Investigate", items: [{ href: "/investigate", label: "Recovery walkthrough", icon: Route }] };
  const groups = isDemo ? [
    { label: "Start", items: [{ href: "/", label: "Lab overview", icon: Activity }] },
    NAV_GROUPS[2]!, NAV_GROUPS[1]!,
    { label: "Monitor", items: [{ href: "/monitor", label: "Read telemetry", icon: BarChart3 }] },
    investigate,
  ] : [...NAV_GROUPS, investigate];

  return (
    <aside className="rail md:sticky md:top-0 md:h-screen md:w-60 md:shrink-0 md:overflow-y-auto">
      <div className="flex items-center justify-between md:block">
        <Link href="/" className="flex items-center gap-2 text-xl font-semibold tracking-tight" onClick={() => setOpen(false)}>
          <Orbit className="text-amber-300" size={29} />ChaosPilot
        </Link>
        <span className="mode">{isDemo ? "Demo · Offline" : "Lab · Read-only"}</span>
        <button className="md:hidden" aria-label="Navigation" aria-controls="routes" aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? <X /> : <Menu />}
        </button>
      </div>
      <nav id="routes" aria-label="Primary navigation" className={open ? "block" : "hidden md:block"}>
        {groups.map(({label, items}) => (
          <div key={label} className="mt-6 space-y-1">
            <div className="kicker px-3 pb-1">{label}</div>
            {items.map(({href, icon: Icon, label}) => (
              <Link key={href} href={href} onClick={() => setOpen(false)}
                aria-current={pathname === href || pathname.startsWith(href + "/") ? "page" : undefined}>
                <Icon size={17} aria-hidden />{label}
              </Link>
            ))}
          </div>
        ))}
      </nav>
    </aside>
  );
}
