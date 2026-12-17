import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import ExportMetadataMenu from "./ExportMetadataMenu";

describe("ExportMetadataMenu", () => {
  it("links the current filter as CSV and as an XMP ZIP", async () => {
    render(<ExportMetadataMenu filterQuery={{ tag: "seagull", minRating: 4 }} selectedIds={[]} />);

    await userEvent.click(screen.getByRole("button", { name: "Export metadata" }));

    const csv = screen.getByRole("menuitem", { name: "CSV — current filter" });
    expect(csv).toHaveAttribute("href", "/api/v1/export/metadata.csv?tag=seagull&minRating=4");
    expect(csv).toHaveAttribute("download");
    expect(screen.getByRole("menuitem", { name: "XMP ZIP — current filter" })).toHaveAttribute(
      "href",
      "/api/v1/export/metadata.zip?tag=seagull&minRating=4",
    );
  });

  it("disables the selection items when nothing is selected", async () => {
    render(<ExportMetadataMenu filterQuery={{}} selectedIds={[]} />);

    await userEvent.click(screen.getByRole("button", { name: "Export metadata" }));

    const items = screen.getAllByRole("menuitem");
    const disabled = items.filter((item) => item.getAttribute("aria-disabled") === "true");
    expect(disabled).toHaveLength(2);
    expect(disabled[0]).toHaveTextContent("CSV — selected");
  });

  it("links the selection, labelled with its size", async () => {
    render(<ExportMetadataMenu filterQuery={{ tag: "seagull" }} selectedIds={[7, 3]} />);

    await userEvent.click(screen.getByRole("button", { name: "Export metadata" }));

    const csv = screen.getByRole("menuitem", { name: "CSV — selected (2)" });
    expect(csv).toHaveAttribute("href", "/api/v1/export/metadata.csv?ids=7%2C3");
    expect(screen.getByRole("menuitem", { name: "XMP ZIP — selected (2)" })).toHaveAttribute(
      "href",
      "/api/v1/export/metadata.zip?ids=7%2C3",
    );
  });

  const open = async (ids: number[]) => {
    render(<ExportMetadataMenu filterQuery={{}} selectedIds={ids} />);
    await userEvent.click(screen.getByRole("button", { name: "Export metadata" }));
  };
  const reason = /At most 1000 selected assets can be exported at once/;

  it("links a selection of exactly 1000 ids that fits the URL limit", async () => {
    await open(Array.from({ length: 1000 }, (_, i) => i + 1));

    const csv = screen.getByRole("menuitem", { name: "CSV — selected (1000)" });
    expect(csv).toHaveAttribute("href");
    expect(screen.getByRole("menuitem", { name: "XMP ZIP — selected (1000)" })).toHaveAttribute("href");
    expect(screen.queryByText(reason)).not.toBeInTheDocument();
  });

  it("disables the selection items above 1000 ids and says why", async () => {
    await open(Array.from({ length: 1001 }, (_, i) => i + 1));

    for (const name of ["CSV — selected (1001)", "XMP ZIP — selected (1001)"]) {
      const item = screen.getByRole("menuitem", { name });
      expect(item).toHaveAttribute("aria-disabled", "true");
      expect(item).not.toHaveAttribute("href");
    }
    expect(screen.getByText(reason)).toBeVisible();
  });

  it("disables the selection items when the id list is longer than 8192 characters", async () => {
    // 900 ids of 9 digits: 900*9 + 899 commas = 8999 characters.
    await open(Array.from({ length: 900 }, (_, i) => 100000000 + i));

    const item = screen.getByRole("menuitem", { name: "CSV — selected (900)" });
    expect(item).toHaveAttribute("aria-disabled", "true");
    expect(item).not.toHaveAttribute("href");
    expect(screen.getByText(reason)).toBeVisible();
  });

  it("links a selection whose id list is exactly 8192 characters", async () => {
    // 818 nine-digit ids and commas make 8179 characters; a 12-digit id brings it to 8192.
    await open([...Array.from({ length: 818 }, (_, i) => 100000000 + i), 100000000000]);

    expect(screen.getByRole("menuitem", { name: "CSV — selected (819)" })).toHaveAttribute("href");
    expect(screen.queryByText(reason)).not.toBeInTheDocument();
  });

  it("disables the selection items when the id list is 8193 characters", async () => {
    await open([...Array.from({ length: 818 }, (_, i) => 100000000 + i), 1000000000000]);

    const item = screen.getByRole("menuitem", { name: "CSV — selected (819)" });
    expect(item).toHaveAttribute("aria-disabled", "true");
    expect(item).not.toHaveAttribute("href");
    expect(screen.getByText(reason)).toBeVisible();
  });

  it("closes on Escape and returns focus to the trigger", async () => {
    render(<ExportMetadataMenu filterQuery={{}} selectedIds={[]} />);
    const trigger = screen.getByRole("button", { name: "Export metadata" });

    await userEvent.click(trigger);
    expect(screen.getByRole("menu")).toBeInTheDocument();
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });
});
