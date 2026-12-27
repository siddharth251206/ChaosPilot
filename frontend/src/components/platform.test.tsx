import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { MonitorRefresh } from "./monitor-refresh";
import { FaultSandbox } from "./fault-sandbox";
import { InvestigationGuide } from "./investigation-guide";
import { RunComparison } from "./run-comparison";
import { SignalExercise } from "./signal-exercise";
import { AcademyLab } from "./academy-lab";

it("changes the simulated outcome without a request", () => {
  const spy = vi.spyOn(globalThis, "fetch");
  try {
    render(<FaultSandbox scenario="latency_1000ms" />);
    fireEvent.change(screen.getByLabelText("Response delay"), { target: { value: "3000" } });
    expect(screen.getByText(/HTTP 504/)).toBeVisible();
    fireEvent.click(screen.getByText("Jump to removal"));
    fireEvent.click(screen.getByText("Skip to end"));
    expect(screen.getByText(/Incident resolution still requires/)).toBeVisible();
    fireEvent.click(screen.getByLabelText("Reset simulation"));
    expect(screen.getByText(/HTTP 201/)).toBeVisible();
    expect(spy).not.toHaveBeenCalled();
  } finally { spy.mockRestore(); }
});

it("shows comparable trials without filling missing times", () => {
  render(<RunComparison initial="experiment-019" />);
  expect(screen.getByText("19.847 ms")).toBeVisible();
  expect(screen.getByText("70.275 s")).toBeVisible();
  expect(screen.getAllByText("Unavailable").length).toBeGreaterThan(0);
  fireEvent.change(screen.getAllByRole("combobox")[0]!, { target: { value: "1" } });
  expect(screen.getByText("5.964 s")).toBeVisible();
  expect(screen.queryByText("Post-action verification")).toBeNull();
});

it("separates the historical approval and verification stages", () => {
  render(<InvestigationGuide />);
  fireEvent.click(screen.getByText("Operator approval"));
  expect(screen.getByText(/A human operator/)).toBeVisible();
  fireEvent.click(screen.getByText(/Next · Execution/));
  expect(screen.getByText(/still needs verification/)).toBeVisible();
  fireEvent.click(screen.getByText(/Next · Verification/));
  expect(screen.getByText(/12 early observations/)).toBeVisible();
});

it("gives feedback without claiming a diagnosis", () => {
  render(<SignalExercise />);
  fireEvent.click(screen.getByText("The dependency path"));
  expect(screen.getByRole("status")).toHaveTextContent(/still need evidence/);
});

it("opens the requested Academy lesson and rejects reversed times", () => {
  render(<AcademyLab initial="slis" />);
  fireEvent.change(screen.getByLabelText("Resolved (s)"), { target: { value: "5" } });
  expect(screen.getByRole("alert")).toHaveTextContent(/nonnegative/);
});

it("keeps timed reload opt-in and restores the choice in this tab", () => {
  sessionStorage.clear();
  const view = render(<MonitorRefresh />);
  expect(screen.getByRole("checkbox")).not.toBeChecked();
  fireEvent.click(screen.getByRole("checkbox"));
  view.unmount();
  render(<MonitorRefresh />);
  expect(screen.getByRole("checkbox")).toBeChecked();
  fireEvent.click(screen.getByRole("checkbox"));
  expect(screen.getByRole("checkbox")).not.toBeChecked();
});
