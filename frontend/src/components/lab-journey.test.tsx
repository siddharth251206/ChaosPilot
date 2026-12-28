import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import Playground from "@/app/playground/page";
import { getOperatingMode } from "@/lib/mode";
import Overview from "@/app/page";
import Incidents from "@/app/incidents/page";
import Incident from "@/app/incidents/[incident_id]/page";
import Reliability from "@/app/reliability/page";
import { getCuratedExperiment } from "@/lib/curated-experiments";
import { TimelineReplay } from "./timeline-replay";
import { ServiceTopology } from "./service-topology";
import { ArchitectureExplorer } from "./architecture-explorer";
import { ExperimentLibrary } from "./experiment-library";

vi.mock("server-only", () => ({}));

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

it("keeps Demo offline even on deep links to local records", async () => {
  vi.stubEnv("CHAOSPILOT_MODE", "demo");
  const fetchSpy = vi.fn();
  vi.stubGlobal("fetch", fetchSpy);
  const searchParams = Promise.resolve({});
  render(await Overview());
  render(Playground());
  expect(screen.queryByText(/Local runner command/)).toBeNull();
  render(await Incidents({ searchParams }));
  render(await Incident({ params: Promise.resolve({ incident_id: "inc-test" }), searchParams }));
  render(await Reliability());
  expect(fetchSpy).not.toHaveBeenCalled();
  expect(screen.getAllByText(/require Lab mode/)).toHaveLength(3);
  expect(screen.getByText("Start guided replay")).toHaveAttribute("href", "/experiments/experiment-019");
});

it("distinguishes unknown anomaly counts from zero", () => {
  render(<ServiceTopology orderActiveAnomalies={null} paymentActiveAnomalies={0} />);
  expect(screen.getByText("Count unavailable")).toBeVisible();
  expect(screen.getByText("0 active")).toBeVisible();
});

it("separates approval from verification and compares with clearance", () => {
  render(<TimelineReplay experiment={getCuratedExperiment("experiment-019")!} />);
  expect(screen.getByText("997.55 ms")).toBeVisible();
  for (let i = 0; i < 3; i++) fireEvent.click(screen.getByText(/Next step/));
  expect(screen.getByText(/still needed verification/)).toBeVisible();
  fireEvent.click(screen.getByText(/Next step/));
  expect(screen.getByText(/three healthy ones/)).toBeVisible();
  expect(screen.getByText(/Compare with anomaly/)).toHaveAttribute("href", "/experiments/experiment-022");
  fireEvent.click(screen.getByLabelText("Reset replay"));
  expect(screen.getByText(/Compare Order/)).toBeVisible();
});

it("offers a way back from empty archive filters", () => {
  render(<ExperimentLibrary experiments={[getCuratedExperiment("experiment-019")!]} />);
  fireEvent.change(screen.getByLabelText("Filter by scenario"), { target: { value: "disconnect" } });
  fireEvent.click(screen.getByText("Clear filters"));
  expect(screen.getByLabelText("Filter by scenario")).toHaveValue("all");
});

it("selects an architecture component with the keyboard", () => {
  render(<ArchitectureExplorer />);
  const node = screen.getByRole("button", { name: "Order Service" });
  fireEvent.keyDown(node, { key: " " });
  expect(node).toHaveAttribute("aria-pressed", "true");
});

it("does not claim an empty incident list when the Lab API fails", async () => {
  vi.stubEnv("CHAOSPILOT_MODE", "lab");
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("offline")));
  render(await Incidents({ searchParams: Promise.resolve({}) }));
  expect(screen.getByText("Unable to load incidents")).toBeVisible();
  expect(screen.queryByText("No matching incidents")).toBeNull();
});

it("identifies missing reports after an episode request fails", async () => {
  vi.stubEnv("CHAOSPILOT_MODE", "lab");
  vi.stubGlobal("fetch", vi.fn()
    .mockResolvedValueOnce(Response.json({ items: [{ incident_id: "inc-test" }] }))
    .mockRejectedValueOnce(new Error("offline")));
  render(await Reliability());
  expect(screen.getByText(/Could not load episodes/)).toBeVisible();
  expect(screen.queryByText(/No anomaly episodes were found/)).toBeNull();
});

it("defaults to offline mode and requires a deliberate lab selection", () => {
  for (const mode of [undefined, "", "production", "deom", "demo"]) {
    vi.stubEnv("CHAOSPILOT_MODE", mode);
    expect(getOperatingMode()).toBe("demo");
  }
  vi.stubEnv("CHAOSPILOT_MODE", "lab");
  expect(getOperatingMode()).toBe("lab");
});

it("keeps disconnected Lab distinct from the historical archive", async () => {
  vi.stubEnv("CHAOSPILOT_MODE", "lab");
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("offline")));
  render(await Overview());
  expect(screen.getByText(/Local data unavailable/)).toBeVisible();
  expect(screen.getByText(/Historical replay · Exp 019/)).toBeVisible();
  expect(screen.queryByText("0 active")).toBeNull();
});
