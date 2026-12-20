import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { CameraNamesSettings } from "./CameraNamesSettings";
import { api } from "../../api/client";
import type { CameraSummary, SettingsField } from "../../api/types";

vi.mock("../../api/client", () => ({
  api: { getCameras: vi.fn() },
}));

const CAMERAS: CameraSummary[] = [
  { make: "DJI", rawModel: "OsmoPocket3", name: "Osmo Pocket 3", source: "default", count: 4 },
  { make: "DJI", rawModel: "PP-101", name: "Osmo Pocket 3", source: "default", count: 7 },
  { make: "SONY", rawModel: "ILCE-7RM5", name: "Studio", source: "user", count: 12 },
  { make: "FUJIFILM", rawModel: "X-T5", name: "X-T5", source: "none", count: 3 },
];

function namesField(value: { camera: string; name: string }[]): SettingsField {
  return {
    key: "cameraNames",
    type: "cameraNameList",
    label: "Camera Names",
    group: "Cameras & time",
    value,
    source: "config",
    apply: "live",
    editable: true,
  } as unknown as SettingsField;
}

function renderIt(
  value: { camera: string; name: string }[],
  onSave = vi.fn(),
  cameras: CameraSummary[] = CAMERAS,
) {
  vi.mocked(api.getCameras).mockResolvedValue({ cameras });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <CameraNamesSettings field={namesField(value)} saving={false} loadFailed={false} onSave={onSave} />
    </QueryClientProvider>,
  );
  return onSave;
}

describe("CameraNamesSettings", () => {
  beforeEach(() => vi.clearAllMocks());

  it("renders default and user rows", async () => {
    renderIt([{ camera: "ILCE-7RM5", name: "Studio" }]);
    expect(await screen.findByLabelText("Show DJI PP-101 as")).toHaveValue("Osmo Pocket 3");
    expect(screen.getByLabelText("Show SONY ILCE-7RM5 as")).toHaveValue("Studio");
    expect(screen.getAllByText("Default")).toHaveLength(2);
    expect(screen.getByText("12")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Save camera names" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Reset SONY ILCE-7RM5" })).toBeEnabled();
  });

  it("merges two rows and saves only the entries that differ from the defaults", async () => {
    const user = userEvent.setup();
    const onSave = renderIt([{ camera: "ILCE-7RM5", name: "Studio" }]);
    const fuji = await screen.findByLabelText("Show FUJIFILM X-T5 as");
    await user.clear(fuji);
    await user.type(fuji, "Studio");
    await user.click(screen.getByRole("button", { name: "Save camera names" }));
    expect(onSave).toHaveBeenCalledWith(
      "cameraNames",
      [
        { camera: "ILCE-7RM5", name: "Studio" },
        { camera: "X-T5", name: "Studio" },
      ],
      expect.any(Object),
    );
  });

  it("offers the other rows' names in a datalist", async () => {
    renderIt([]);
    const input = await screen.findByLabelText("Show FUJIFILM X-T5 as");
    const list = document.getElementById(input.getAttribute("list")!)!;
    const values = within(list).queryAllByRole("option", { hidden: true }).map((o) => o.getAttribute("value"));
    expect(values).toContain("Osmo Pocket 3");
    expect(values).not.toContain("X-T5");
  });

  it("Reset removes the user entry", async () => {
    const user = userEvent.setup();
    const onSave = renderIt([{ camera: "ILCE-7RM5", name: "Studio" }]);
    await user.click(await screen.findByRole("button", { name: "Reset SONY ILCE-7RM5" }));
    await user.click(screen.getByRole("button", { name: "Save camera names" }));
    expect(onSave).toHaveBeenCalledWith("cameraNames", [], expect.any(Object));
  });

  it("keeps the Default badge once Reset restores a default row", async () => {
    const user = userEvent.setup();
    renderIt([]);
    const input = await screen.findByLabelText("Show DJI PP-101 as");
    await user.type(input, "X");
    expect(screen.getAllByText("Default")).toHaveLength(1);
    await user.click(screen.getByRole("button", { name: "Reset DJI PP-101" }));
    expect(input).toHaveValue("Osmo Pocket 3");
    expect(screen.getAllByText("Default")).toHaveLength(2);
    expect(screen.getByRole("button", { name: "Reset DJI PP-101" })).toBeDisabled();
  });

  it("keeps entries for cameras no asset reports", async () => {
    const user = userEvent.setup();
    const onSave = renderIt([{ camera: "Gone", name: "Old" }]);
    const fuji = await screen.findByLabelText("Show FUJIFILM X-T5 as");
    await user.type(fuji, "2");
    await user.click(screen.getByRole("button", { name: "Save camera names" }));
    expect(onSave).toHaveBeenCalledWith(
      "cameraNames",
      [
        { camera: "Gone", name: "Old" },
        { camera: "ILCE-7RM5", name: "Studio" },
        { camera: "X-T5", name: "X-T52" },
      ],
      expect.any(Object),
    );
  });

  it("shows a 422 on the row it names", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn((_k: string, _v: unknown, cb: { onError: (m: string) => void }) =>
      cb.onError('field "cameraNames": cameraNames[1]: name "Studio" is also another entry\'s camera (no chains)'),
    );
    renderIt([{ camera: "ILCE-7RM5", name: "Studio" }], onSave);
    const fuji = await screen.findByLabelText("Show FUJIFILM X-T5 as");
    await user.type(fuji, "!");
    await user.click(screen.getByRole("button", { name: "Save camera names" }));
    const row = fuji.closest("tr")!;
    expect(within(row).getByRole("alert")).toHaveTextContent("no chains");
    expect(screen.getAllByRole("alert")).toHaveLength(1);
  });
});
