import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { BranchSwitcher } from "./BranchSwitcher";

afterEach(cleanup);

describe("BranchSwitcher", () => {
  it("renders nothing for a single branch", () => {
    const { container } = render(
      <BranchSwitcher branch={{ index: 0, count: 1, ids: ["a"] }} onActivate={vi.fn()} />,
    );
    expect(container).toBeEmptyDOMElement();
  });

  it("exposes the position as a labelled group and navigates", async () => {
    const onActivate = vi.fn();
    render(<BranchSwitcher branch={{ index: 1, count: 3, ids: ["a", "b", "c"] }} onActivate={onActivate} />);
    expect(screen.getByRole("group", { name: "Branch 2 of 3" })).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Next branch" }));
    expect(onActivate).toHaveBeenCalledWith("c");
    await userEvent.click(screen.getByRole("button", { name: "Previous branch" }));
    expect(onActivate).toHaveBeenCalledWith("a");
  });

  it("disables previous at the first branch", () => {
    render(<BranchSwitcher branch={{ index: 0, count: 2, ids: ["a", "b"] }} onActivate={vi.fn()} />);
    expect(screen.getByRole("button", { name: "Previous branch" })).toBeDisabled();
  });
});
