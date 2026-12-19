import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import Pagination from "./Pagination";

const labels = () =>
  Array.from(screen.getByRole("navigation", { name: "Pagination" }).children).map((c) => c.textContent);

describe("Pagination", () => {
  it("windows the numbers on the first page", () => {
    render(<Pagination page={1} pageCount={103} onPage={() => {}} />);
    expect(labels()).toEqual(["Previous", "1", "2", "3", "…", "103", "Next"]);
    expect(screen.getByText("Page 1 of 103")).toBeInTheDocument();
  });

  it("windows the numbers in the middle", () => {
    render(<Pagination page={6} pageCount={103} onPage={() => {}} />);
    expect(labels()).toEqual(["Previous", "1", "…", "4", "5", "6", "7", "8", "…", "103", "Next"]);
  });

  it("windows the numbers on the last page", () => {
    render(<Pagination page={103} pageCount={103} onPage={() => {}} />);
    expect(labels()).toEqual(["Previous", "1", "…", "101", "102", "103", "Next"]);
  });

  it("renders nothing for a single page", () => {
    const { container } = render(<Pagination page={1} pageCount={1} onPage={() => {}} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("marks the current page", () => {
    render(<Pagination page={6} pageCount={103} onPage={() => {}} />);
    expect(screen.getByRole("button", { name: "Page 6" })).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("button", { name: "Page 5" })).not.toHaveAttribute("aria-current");
  });

  it("calls onPage with the clicked number", async () => {
    const onPage = vi.fn();
    render(<Pagination page={6} pageCount={103} onPage={onPage} />);
    await userEvent.click(screen.getByRole("button", { name: "Page 7" }));
    expect(onPage).toHaveBeenCalledWith(7);
  });

  it("disables Previous on page 1, Next on the last page and all when disabled", () => {
    const { rerender } = render(<Pagination page={1} pageCount={5} onPage={() => {}} />);
    expect(screen.getByRole("button", { name: "Previous page" })).toBeDisabled();
    rerender(<Pagination page={5} pageCount={5} onPage={() => {}} />);
    expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();
    rerender(<Pagination page={3} pageCount={5} onPage={() => {}} disabled />);
    expect(screen.getByRole("button", { name: "Page 2" })).toBeDisabled();
  });
});
