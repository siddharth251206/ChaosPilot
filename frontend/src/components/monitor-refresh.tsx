"use client";

import { useEffect, useState } from "react";

const preference = "chaospilot:monitor:refresh";

export function MonitorRefresh() {
  const [auto, setAuto] = useState(false);
  const [storageBlocked, setStorageBlocked] = useState(false);

  useEffect(() => {
    try {
      setAuto(sessionStorage.getItem(preference) === "on");
    } catch {
      setStorageBlocked(true);
    }
  }, []);

  useEffect(() => {
    if (!auto) return;
    const timer = window.setInterval(() => {
      if (!document.hidden) window.location.reload();
    }, 30000);
    return () => window.clearInterval(timer);
  }, [auto]);

  return <div className="flex flex-wrap items-center gap-4 text-sm">
    <button className="primary" onClick={() => window.location.reload()}>Refresh snapshot</button>
    <label className="flex items-center gap-2 text-muted">
      <input type="checkbox" checked={auto} disabled={storageBlocked} onChange={event => {
        try {
          sessionStorage.setItem(preference, event.target.checked ? "on" : "off");
          setAuto(event.target.checked);
        } catch {
          setAuto(false);
          setStorageBlocked(true);
        }
      }} />
      {storageBlocked ? "Automatic refresh needs tab storage" : "Reload every 30 s in this tab"}
    </label>
  </div>;
}
