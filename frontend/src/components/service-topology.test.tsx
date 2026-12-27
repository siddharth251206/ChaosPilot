import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ServiceTopology } from "./service-topology";

describe("ServiceTopology", () => {
  it("renders static configured topology without fabricating live health", () => {
    render(<ServiceTopology orderActiveAnomalies={1} paymentActiveAnomalies={0} />);
    expect(screen.getByText("order-service")).toBeInTheDocument();
    expect(screen.getByText("toxiproxy")).toBeInTheDocument();
    expect(screen.getAllByText("payment-service")).toHaveLength(2);
    expect(screen.getByText("1 active")).toBeInTheDocument();
    expect(screen.getByText("0 active")).toBeInTheDocument();
    expect(screen.getAllByText(/Unavailable via current read-only API/i)).toHaveLength(2);
    expect(screen.getByText(/Unavailable via Go control-plane API/i)).toBeInTheDocument();
  });
});
