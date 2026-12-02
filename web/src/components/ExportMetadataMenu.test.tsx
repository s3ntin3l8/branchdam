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
