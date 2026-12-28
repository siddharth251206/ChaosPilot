import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { AcademyLab } from "./academy-lab";

describe("AcademyLab", () => {
  it("switches between Exp 005 coarse and Exp 006 refined histogram buckets", () => {
    render(<AcademyLab />);
    expect(screen.getByText("2.095 s")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Exp 005 Coarse/i }));
    expect(screen.getByText("2.950 s")).toBeInTheDocument();
    expect(screen.getByText("2.001 s")).toBeVisible();
    expect(screen.getByText("0.949 s")).toBeVisible();
  });

  it("evaluates fail-closed policy simulator deterministically", () => {
    render(<AcademyLab />);
    fireEvent.click(screen.getByRole("button", { name: /Policy-Controlled Recovery/i }));
    expect(screen.getByText("DENY")).toBeInTheDocument();
    expect(screen.getByText("recovery_disabled_by_default")).toBeInTheDocument();

    fireEvent.click(screen.getByLabelText(/CHAOSPILOT_RECOVERY_ENABLED=true/i));
    expect(screen.getByText("ALLOW")).toBeInTheDocument();
  });
});
