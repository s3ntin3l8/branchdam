import { useState } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { FieldRow } from "../form/FieldRow";
import { SMART_SEARCH_MODELS, SmartSearchModelField, smartSearchModelError } from "./SmartSearchModelField";

function Harness({ initial, onChange = vi.fn() }: { initial: string; onChange?: (v: string) => void }) {
  const [value, setValue] = useState(initial);
  return (
    <>
      <FieldRow label="CLIP Model" doc="CLIP model name the service runs." source="config">
        <SmartSearchModelField
          value={value}
          onChange={(v) => {
            setValue(v);
            onChange(v);
          }}
        />
      </FieldRow>
      <button type="button" onClick={() => setValue(initial)}>
        Revert
      </button>
    </>
  );
}

describe("SmartSearchModelField", () => {
  it("offers the curated models with languages and RAM, plus custom", () => {
    render(<Harness initial="ViT-B-32__openai" />);
    const select = screen.getByLabelText("CLIP Model");
    expect(select).toHaveValue("ViT-B-32__openai");
    const options = screen.getAllByRole("option").map((o) => o.textContent);
    expect(options).toEqual([
      "ViT-B-32__openai: English only, fast, ~0.7 GB RAM (default)",
      "XLM-Roberta-Large-Vit-B-16Plus: German + English, ~2 GB RAM (recommended multilingual)",
      "Custom model name…",
    ]);
    expect(SMART_SEARCH_MODELS.map((m) => m.name)).toEqual(["ViT-B-32__openai", "XLM-Roberta-Large-Vit-B-16Plus"]);
    expect(select).toHaveAccessibleDescription(/CLIP model name the service runs\..*English queries only.*re-indexes every asset/);
    expect(screen.queryByLabelText("Custom CLIP model name")).not.toBeInTheDocument();
  });

  it("picks the multilingual model and says it re-indexes", async () => {
    const onChange = vi.fn();
    render(<Harness initial="ViT-B-32__openai" onChange={onChange} />);
    const select = screen.getByLabelText("CLIP Model");
    await userEvent.selectOptions(select, "XLM-Roberta-Large-Vit-B-16Plus");
    expect(onChange).toHaveBeenLastCalledWith("XLM-Roberta-Large-Vit-B-16Plus");
    expect(select).toHaveAccessibleDescription(/German, English and many more languages.*About 2 GB of RAM.*re-indexes every asset/);
  });

  it("custom keeps the current name, then takes any typed name", async () => {
    const onChange = vi.fn();
    render(<Harness initial="ViT-B-32__openai" onChange={onChange} />);
    await userEvent.selectOptions(screen.getByLabelText("CLIP Model"), "Custom model name…");
    expect(onChange).not.toHaveBeenCalled();
    const input = screen.getByLabelText("Custom CLIP model name");
    expect(input).toHaveValue("ViT-B-32__openai");
    expect(screen.getByLabelText("CLIP Model")).toHaveValue("__custom__");

    await userEvent.clear(input);
    await userEvent.type(input, "ViT-L-14__openai");
    expect(onChange).toHaveBeenLastCalledWith("ViT-L-14__openai");
    expect(screen.getByLabelText("CLIP Model")).toHaveAccessibleDescription(/Any CLIP model name.*re-indexes every asset/);
  });

  it("opens custom for a stored model outside the list and closes it on revert", async () => {
    const { unmount } = render(<Harness initial="ViT-L-14__openai" />);
    expect(screen.getByLabelText("CLIP Model")).toHaveValue("__custom__");
    expect(screen.getByLabelText("Custom CLIP model name")).toHaveValue("ViT-L-14__openai");
    unmount();

    render(<Harness initial="ViT-B-32__openai" />);
    await userEvent.selectOptions(screen.getByLabelText("CLIP Model"), "Custom model name…");
    await userEvent.type(screen.getByLabelText("Custom CLIP model name"), "x");
    await userEvent.click(screen.getByRole("button", { name: "Revert" }));
    expect(screen.getByLabelText("CLIP Model")).toHaveValue("ViT-B-32__openai");
    expect(screen.queryByLabelText("Custom CLIP model name")).not.toBeInTheDocument();
  });

  it("keeps custom open while the typed name passes through a curated one", async () => {
    const onChange = vi.fn();
    render(<Harness initial="ViT-B-32__openai" onChange={onChange} />);
    await userEvent.selectOptions(screen.getByLabelText("CLIP Model"), "Custom model name…");
    const input = screen.getByLabelText("Custom CLIP model name");
    await userEvent.clear(input);
    await userEvent.type(input, "ViT-B-32__openai-onnx");
    expect(screen.getByLabelText("Custom CLIP model name")).toBe(input);
    expect(input).toHaveFocus();
    expect(input).toHaveValue("ViT-B-32__openai-onnx");
    expect(onChange).toHaveBeenLastCalledWith("ViT-B-32__openai-onnx");
  });

  it("shows a curated option once remounted with a curated saved value", () => {
    const { rerender } = render(
      <SmartSearchModelField key="ViT-L-14__openai" value="ViT-L-14__openai" onChange={vi.fn()} />,
    );
    expect(screen.getByLabelText("Custom CLIP model name")).toBeInTheDocument();
    rerender(
      <SmartSearchModelField
        key="XLM-Roberta-Large-Vit-B-16Plus"
        value="XLM-Roberta-Large-Vit-B-16Plus"
        onChange={vi.fn()}
      />,
    );
    expect(screen.queryByLabelText("Custom CLIP model name")).not.toBeInTheDocument();
    expect(screen.getByRole("combobox")).toHaveValue("XLM-Roberta-Large-Vit-B-16Plus");
  });

  it("says why a custom name would be rejected, as the server does", async () => {
    render(<Harness initial="ViT-L-14__openai" />);
    const input = screen.getByLabelText("Custom CLIP model name");
    expect(input).not.toHaveAttribute("aria-invalid");
    await userEvent.type(input, "/x");
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(input).toHaveAccessibleDescription(/cannot contain whitespace or slashes/);

    expect(smartSearchModelError("ViT-L-14__openai")).toBeNull();
    expect(smartSearchModelError("")).toMatch(/Enter a model name/);
    for (const bad of ["my model", "a/b", "a\\b", "a\tb", "a\nb"]) {
      expect(smartSearchModelError(bad), bad).toMatch(/whitespace or slashes/);
    }
    expect(smartSearchModelError("x".repeat(64))).toBeNull();
    expect(smartSearchModelError("x".repeat(65))).toMatch(/at most 64/);
    expect(smartSearchModelError("ä".repeat(33))).toMatch(/at most 64/);
  });
});
