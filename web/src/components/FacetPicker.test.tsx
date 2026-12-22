import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { FacetPicker, formatFacetValues, type FacetPickerOption } from "./FacetPicker";

describe("formatFacetValues", () => {
  it("shows up to 2 values and summarizes the rest as +N", () => {
    expect(formatFacetValues(["DJI"])).toBe("DJI");
    expect(formatFacetValues(["DJI", "Sony"])).toBe("DJI, Sony");
    expect(formatFacetValues(["Anna", "Ben", "Cara"])).toBe("Anna, Ben +1");
    expect(formatFacetValues(["Anna", "Ben", "Cara", "Dan"])).toBe("Anna, Ben +2");
    expect(
      formatFacetValues(["a", "b"], (v) => (v === "a" ? "Alpha" : "Beta")),
    ).toBe("Alpha, Beta");
  });
});

describe("FacetPicker", () => {
  const sampleOptions: FacetPickerOption[] = [
    { value: "Sony ILCE-7M4", label: "Sony ILCE-7M4", count: 1203 },
    { value: "DJI", label: "DJI", count: 42 },
    { value: "ZeroCount", label: "ZeroCount", count: 0 },
    { value: "Canon", label: "Canon", count: 7 },
  ];

  it("formats options with count and hides 0-count options unless selected", async () => {
    render(
      <FacetPicker
        id="camera"
        label="Camera"
        options={sampleOptions}
        selected={[]}
        onChange={vi.fn()}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: /Camera/ }));
    const listbox = screen.getByRole("listbox", { name: "Camera" });
    expect(within(listbox).getByText("Sony ILCE-7M4")).toBeInTheDocument();
    expect(within(listbox).getByText("· 1,203")).toBeInTheDocument();
    expect(within(listbox).queryByText("ZeroCount")).not.toBeInTheDocument();
  });

  it("keeps a selected 0-count option visible at the top", async () => {
    render(
      <FacetPicker
        id="camera"
        label="Camera"
        options={sampleOptions}
        selected={["ZeroCount"]}
        onChange={vi.fn()}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: /Camera/ }));
    const options = screen.getAllByRole("option");
    expect(options[0]).toHaveAttribute("aria-selected", "true");
    expect(options[0]).toHaveTextContent("ZeroCount");
    expect(options[0]).toHaveTextContent("· 0");
  });

  it("typing filters the options", async () => {
    render(
      <FacetPicker
        id="camera"
        label="Camera"
        options={sampleOptions}
        selected={[]}
        onChange={vi.fn()}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: /Camera/ }));
    await userEvent.type(screen.getByRole("combobox"), "dji");
    const options = screen.getAllByRole("option");
    expect(options).toHaveLength(1);
    expect(options[0]).toHaveTextContent("DJI");
  });

  it("supports keyboard navigation, Enter/Space toggling, and Esc closing with focus return", async () => {
    function Controlled() {
      const [selected, setSelected] = useState<string[]>([]);
      return (
        <FacetPicker
          id="make"
          label="Camera make"
          options={sampleOptions}
          selected={selected}
          onChange={setSelected}
        />
      );
    }
    render(<Controlled />);
    const trigger = screen.getByRole("button", { name: /Camera make/ });
    await userEvent.click(trigger);

    const search = screen.getByRole("combobox");
    expect(search).toHaveFocus();

    await userEvent.keyboard("{ArrowDown}{Enter}");
    expect(screen.getAllByRole("option")[0]).toHaveAttribute("aria-selected", "true");

    const secondOption = screen.getAllByRole("option")[1];
    secondOption.focus();
    await userEvent.keyboard(" ");
    expect(screen.getAllByRole("option")[1]).toHaveAttribute("aria-selected", "true");

    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("listbox")).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("virtualizes lists above 200 options", async () => {
    const manyOptions: FacetPickerOption[] = Array.from({ length: 300 }, (_, i) => ({
      value: `opt-${i}`,
      label: `Option ${i}`,
      count: 300 - i,
    }));
    render(
      <FacetPicker
        id="many"
        label="Many"
        options={manyOptions}
        selected={[]}
        onChange={vi.fn()}
      />,
    );
    await userEvent.click(screen.getByRole("button", { name: /Many/ }));
    const rendered = screen.getAllByRole("option");
    expect(rendered.length).toBeLessThan(50);
    expect(rendered[0]).toHaveAttribute("aria-setsize", "300");
    expect(rendered[0]).toHaveAttribute("aria-posinset", "1");
  });

  it("calls onClose(true) on Esc in inline mode", async () => {
    const onClose = vi.fn();
    render(
      <FacetPicker
        id="inline-make"
        label="Camera make"
        options={sampleOptions}
        selected={[]}
        onChange={vi.fn()}
        inline
        onClose={onClose}
      />,
    );
    const search = screen.getByRole("combobox");
    expect(search).toHaveFocus();
    await userEvent.keyboard("{Escape}");
    expect(onClose).toHaveBeenCalledWith(true);
  });

  it("keeps 0-count options visible when showZeroCounts is set", () => {
    render(
      <FacetPicker
        id="lifecycle"
        label="Lifecycle state"
        options={sampleOptions}
        selected={[]}
        onChange={vi.fn()}
        inline
        showZeroCounts
      />,
    );
    expect(screen.getByRole("option", { name: /ZeroCount/ })).toBeInTheDocument();
  });

  it("shows options with an omitted count without rendering a count suffix", () => {
    render(
      <FacetPicker
        id="lifecycle-omitted"
        label="Lifecycle state"
        options={[
          { value: "ACTIVE", label: "ACTIVE", count: 3 },
          { value: "ARCHIVED", label: "ARCHIVED" },
        ]}
        selected={[]}
        onChange={vi.fn()}
        inline
      />,
    );
    expect(screen.getByRole("option", { name: /ACTIVE/ })).toHaveTextContent("· 3");
    const archived = screen.getByRole("option", { name: /ARCHIVED/ });
    expect(archived).toBeInTheDocument();
    expect(archived).not.toHaveTextContent("·");
  });

  it("lets Escape bubble in inline mode when no onClose is provided", async () => {
    const onParentKeyDown = vi.fn();
    render(
      <div onKeyDown={onParentKeyDown}>
        <FacetPicker
          id="sheet-person"
          label="Person"
          options={sampleOptions}
          selected={[]}
          onChange={vi.fn()}
          inline
          autoFocus={false}
        />
      </div>,
    );
    const search = screen.getByRole("combobox");
    search.focus();
    await userEvent.keyboard("{Escape}");
    expect(onParentKeyDown).toHaveBeenCalledTimes(1);
    expect(onParentKeyDown.mock.calls[0][0].defaultPrevented).toBe(false);
  });

  it("renders the empty label outside the listbox when there are no visible options", () => {
    render(
      <FacetPicker
        id="empty-picker"
        label="Empty"
        options={[]}
        selected={[]}
        onChange={vi.fn()}
        inline
        autoFocus={false}
      />,
    );
    const listbox = screen.getByRole("listbox", { name: "Empty" });
    expect(listbox.children).toHaveLength(0);
    expect(screen.getByText("No matches")).toBeInTheDocument();
    expect(listbox).not.toContainElement(screen.getByText("No matches"));
  });

  it("marks the virtualized scroll spacer with role=none inside the listbox", async () => {
    const manyOptions: FacetPickerOption[] = Array.from({ length: 300 }, (_, i) => ({
      value: `opt-${i}`,
      label: `Option ${i}`,
      count: 300 - i,
    }));
    render(
      <FacetPicker
        id="many-roles"
        label="Many roles"
        options={manyOptions}
        selected={[]}
        onChange={vi.fn()}
        inline
        autoFocus={false}
      />,
    );
    const listbox = screen.getByRole("listbox", { name: "Many roles" });
    expect(listbox.children).toHaveLength(1);
    expect(listbox.children[0]).toHaveAttribute("role", "none");
  });
});
