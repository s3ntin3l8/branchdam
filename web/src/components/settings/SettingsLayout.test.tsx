import { describe, expect, it } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter, RouterProvider } from "react-router";
import { SettingsLayout } from "./SettingsLayout";
import { CATEGORIES, SETTINGS_SECTIONS } from "./settingsPages";

function renderAt(path: string, categories = CATEGORIES) {
  const router = createMemoryRouter(
    [
      {
        path: "/settings",
        element: <SettingsLayout categories={categories}>content</SettingsLayout>,
        children: [{ path: "*", element: null }],
      },
    ],
    { initialEntries: [path] },
  );
  render(<RouterProvider router={router} />);
  return router;
}

describe("SettingsLayout", () => {
  it("lists the five sidebar groups in order with their pages", () => {
    renderAt("/settings/appearance");
    const nav = screen.getByRole("navigation", { name: "Settings" });
    const headings = within(nav).getAllByRole("heading").map((h) => h.textContent);
    expect(headings).toEqual([...SETTINGS_SECTIONS]);
    const links = within(nav).getAllByRole("link").map((a) => a.textContent);
    expect(links).toEqual(CATEGORIES.map((c) => c.label));
  });

  it("marks only the current page with aria-current=page", () => {
    renderAt("/settings/cameras");
    const nav = screen.getByRole("navigation", { name: "Settings" });
    const current = within(nav).getAllByRole("link").filter((a) => a.getAttribute("aria-current") === "page");
    expect(current.map((a) => a.textContent)).toEqual(["Cameras & time"]);
    expect(within(nav).getByRole("link", { name: "Cameras & time" })).toHaveAttribute("href", "/settings/cameras");
  });

  it("offers the same pages in a select for small screens and navigates on change", async () => {
    const router = renderAt("/settings/appearance");
    const select = screen.getByRole("combobox", { name: "Settings page" });
    expect(select).toHaveValue("appearance");
    expect(within(select).getAllByRole("option")).toHaveLength(CATEGORIES.length);
    await userEvent.selectOptions(select, "server");
    expect(router.state.location.pathname).toBe("/settings/server");
    expect(select).toHaveValue("server");
  });

  it("shows only the pages it is given", () => {
    renderAt("/settings/appearance", CATEGORIES.filter((c) => c.id === "appearance"));
    const nav = screen.getByRole("navigation", { name: "Settings" });
    expect(within(nav).getAllByRole("link")).toHaveLength(1);
    expect(within(nav).getAllByRole("heading").map((h) => h.textContent)).toEqual(["Personal"]);
  });
});
