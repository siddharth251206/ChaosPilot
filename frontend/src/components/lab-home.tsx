import Link from "next/link";
import { Route, BarChart3, ArrowRight, BookOpen, FlaskConical, Play, WifiOff } from "lucide-react";
import { CURATED_EXPERIMENTS } from "@/lib/curated-experiments";

const paths = [
  { href: "/playground", icon: FlaskConical, title: "Experiment with faults", hint: "Simulate delays, timeouts and disconnects" },
  { href: "/academy", icon: BookOpen, title: "Learn reliability engineering", hint: "9 modules with interactive exercises" },
  { href: "/monitor", icon: BarChart3, title: "Monitor service behavior", hint: "Read telemetry across the payment path" },
  { href: "/investigate", icon: Route, title: "Investigate an incident", hint: "Follow the evidence through verification" },
];

const archive = [
  ["experiment-020", "Automatic AI investigation", "5.964 s workflow"],
  ["experiment-022", "Automated latency run", "Runner evidence"],
  ["exp-023-timeout-01", "Baseline check failed", "No fault injected"],
] as const;

export function LabOnly({ title }: { title: string }) {
  return <section className="space-y-4">
    <h1>{title}</h1>
    <p className="text-muted">Local incident records require Lab mode. Demo uses archived experiments only.</p>
    <Link className="primary" href="/experiments/experiment-019">Replay an incident <ArrowRight size={16} /></Link>
  </section>;
}

function DependencyPath() {
  return (
    <svg viewBox="0 0 440 232" role="img" aria-label="Order calls Payment through Toxiproxy. The proxy adds one second to the response.">
      <g fill="none" stroke="#83cffa" strokeWidth="1.8">
        <path d="M66 110V45H374V110" strokeDasharray="5 5" />
        <path d="M365 72l9 9 9-9" />
        <path d="M374 116H260M175 116H66" stroke="#ffc766" />
        <path d="M145 109l-8 7 8 7m174-14-8 7 8 7" stroke="#ffc766" />
      </g>
      <g textAnchor="middle" fontFamily="ui-monospace, monospace" fontSize="14">
        <text x="220" y="32" fill="#a5dfff">HTTP request →</text>
        {["Order", "Toxiproxy", "Payment"].map((name, i) => (
          <g key={name} transform={`translate(${66 + i * 154} 106)`} stroke={i === 1 ? "#ffbf52" : "#82cffa"}>
            {[22, 11, 0].map(y => (
              <path key={y} transform={`translate(0 ${y})`} d="M-47 0L0-23 47 0V7L0 30-47 7Z" fill={i === 1 ? "#45321b" : "#163149"} />
            ))}
            <path d="M-47 0L0 23 47 0M0 23V30" fill="none" />
            {i === 1 ? <g fill="none" strokeWidth="2"><ellipse rx="14" ry="8"/><path d="M0-5V0L7 2" /></g>
              : <path d="M-17 0L0-8 17 0 0 8Z" fill="#72c9fc" />}
            <text y="81" fill="#ecf6ff" stroke="none" fontSize="16">{name}</text>
          </g>
        ))}
        <text x="220" y="214" fill="#ffd17c">+1,000 ms</text>
      </g>
    </svg>
  );
}

export function LabHome({ offline = false }: { offline?: boolean }) {
  return (
    <div className="home">
      <header className="flex flex-wrap items-center justify-between gap-3">
        <h1>{offline ? "Operations Center" : "Reliability lab"}</h1>
        <Link className="text-sm text-sky-300 hover:underline" href="/experiments">All experiments ({CURATED_EXPERIMENTS.length}) →</Link>
      </header>
      {offline && <div role="status" className="my-5 flex flex-wrap items-center gap-3 rounded-lg border border-amber-300/30 p-4 text-sm text-amber-200">
        <WifiOff size={18} /> Local data unavailable. Check the control plane and Prometheus.
        <form action="/" className="ml-auto"><button className="underline">Retry connection</button></form>
      </div>}
      <section className="feature">
        <div>
          <div className="kicker text-amber-300">Historical replay · Exp 019</div>
          <h2>What happens when payments slow down?</h2>
          <p>Follow a one-second delay from the first slow order to operator approval and verified recovery.</p>
          <Link className="primary" href="/experiments/experiment-019"><Play size={16} fill="currentColor" />Start guided replay</Link>
          <span className="ml-3 inline-block text-sm text-muted">5 steps</span>
        </div>
        <DependencyPath />
      </section>
      <div className="grid gap-8 xl:grid-cols-2">
        <section>
          <h2>Explore the lab</h2>
          {paths.map(({href, title, hint, icon: Icon}) => (
            <Link className="path" key={href} href={href}>
              <Icon size={21} className="text-sky-300" />
              <span>{title}<small>{hint}</small></span><ArrowRight size={16} />
            </Link>
          ))}
        </section>
        <section>
          <h2>More historical replays</h2>
          {archive.map(([id, title, hint]) => (
            <Link className="path" key={id} href={`/experiments/${id}`}>
              <code className="text-sm text-sky-300">{id.slice(0,4) === "exp-" ? "023" : id.slice(-3)}</code>
              <span>{title}<small>{hint}</small></span><Play size={16} />
            </Link>
          ))}
          <Link href="/compare" className="path text-sky-300">Compare measured runs <ArrowRight size={16} /></Link>
        </section>
      </div>
    </div>
  );
}
