import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { AssetDetail } from "../api/types";
import AssetCatalogEdits from "./AssetCatalogEdits";

const asset = (catalogEdits: AssetDetail["catalogEdits"]) => ({ catalogEdits }) as AssetDetail;

describe("AssetCatalogEdits", () => {
  it("shows a line per catalog with the app, the day and the readable tools", () => {
    const editedAt = Date.UTC(2026, 11, 19, 12) / 1000;
    render(
      <AssetCatalogEdits
        asset={asset([
          { app: "luminar-neo", editedAt, tools: ["DefaultEffectsRAW", "AIEnhanceAdjustmentLayer", "AIStructureEffect", "DenoiseAIRaw"] },
        ])}
      />,
    );
    const day = new Date(editedAt * 1000).toLocaleString(undefined, { dateStyle: "medium" });
    expect(screen.getByRole("list", { name: "Catalog edits" }).textContent).toBe(
      `Edited in Luminar Neo · ${day} · AI Enhance, Structure AI, Denoise AI`,
    );
  });

  it("omits the tools when only defaults were recorded and renders nothing without edits", () => {
    const { container, rerender } = render(
      <AssetCatalogEdits asset={asset([{ app: "luminar-neo", editedAt: 1766102400, tools: ["DefaultEffects"] }])} />,
    );
    expect(container.textContent).toMatch(/^Edited in Luminar Neo · [^·]+$/);
    rerender(<AssetCatalogEdits asset={asset([])} />);
    expect(container).toBeEmptyDOMElement();
  });
});
