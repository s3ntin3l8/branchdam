import type { ReactNode } from "react";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useMapRenderer } from "./useMapRenderer";

vi.mock("../api/client", () => ({ api: { config: vi.fn() } }));
import { api } from "../api/client";

function wrapper({ children }: { children: ReactNode }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
}

function setup(map: Record<string, unknown>, webgl: boolean) {
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation((() => (webgl ? {} : null)) as never);
  vi.mocked(api.config).mockResolvedValue({ map } as never);
  return renderHook(() => useMapRenderer(), { wrapper });
}

describe("useMapRenderer", () => {
  afterEach(() => vi.restoreAllMocks());

  it("returns the style when the renderer is vector and WebGL works", async () => {
    const { result } = setup({ enabled: true, renderer: "vector", styleUrl: "https://s/style.json" }, true);
    await waitFor(() => expect(result.current.vectorStyleUrl).toBe("https://s/style.json"));
  });

  it("returns nothing for the raster renderer", async () => {
    const { result } = setup({ enabled: true, renderer: "raster", styleUrl: "https://s/style.json" }, true);
    await waitFor(() => expect(api.config).toHaveBeenCalled());
    // Let the mocked config resolve and render before asserting the absence.
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
    expect(result.current.vectorStyleUrl).toBeUndefined();
  });

  it("returns nothing without WebGL", async () => {
    const { result } = setup({ enabled: true, renderer: "vector", styleUrl: "https://s/style.json" }, false);
    await waitFor(() => expect(api.config).toHaveBeenCalled());
    // Let the mocked config resolve and render before asserting the absence.
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
    expect(result.current.vectorStyleUrl).toBeUndefined();
  });
});
