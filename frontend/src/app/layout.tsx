import type { Metadata } from "next";
import type { ReactNode } from "react";
import "./globals.css";
import { NavSidebar } from "@/components/nav-sidebar";
import { getOperatingMode } from "@/lib/mode";

export const dynamic = "force-dynamic";

export const metadata: Metadata = {
  icons: { icon: "/orbit.svg" },
  title: "ChaosPilot — Reliability Engineering Lab",
  description: "Read-only operations center, historical experiment replays, explainable AI workflows, and interactive SRE academy for ChaosPilot.",
};

export default function RootLayout({ children }: { children: ReactNode }) {
  const mode = getOperatingMode();
  return (
    <html lang="en" className="dark">
      <body className="min-h-screen bg-canvas font-sans text-slate-100 antialiased">
        <div className="flex min-h-screen flex-col md:flex-row">
          <a className="skip" href="#content">Skip to content</a>
          <NavSidebar mode={mode} />
          <main id="content" tabIndex={-1} className="mx-auto w-full max-w-[1440px] min-w-0 flex-1 px-4 py-5 md:px-6 lg:px-8">{children}</main>
        </div>
      </body>
    </html>
  );
}
