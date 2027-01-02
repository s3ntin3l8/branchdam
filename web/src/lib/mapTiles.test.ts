import L from "leaflet";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { addTileLayer } from "./mapTiles";

const mockAddTo = vi.fn();
const mockLayer = { addTo: mockAddTo };

vi.mock("leaflet", () => ({
  default: {
    tileLayer: vi.fn(() => mockLayer),
  },
}));

describe("addTileLayer", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockAddTo.mockReturnValue(mockLayer);
  });

  it("escapes HTML entities in attribution before calling L.tileLayer", () => {
    const map = {} as L.Map;
    const url = "https://tile.openstreetmap.org/{z}/{x}/{y}.png";
    const payload = `<img src=x onerror="alert('xss')"> & more`;

    const result = addTileLayer(map, url, payload);

    expect(L.tileLayer).toHaveBeenCalledWith(url, {
      attribution: "&lt;img src=x onerror=&quot;alert(&#39;xss&#39;)&quot;&gt; &amp; more",
      maxZoom: 19,
      referrerPolicy: "origin",
    });
    expect(mockAddTo).toHaveBeenCalledWith(map);
    expect(result).toBe(mockLayer);
  });

  it("passes plain-text attribution through unchanged", () => {
    const map = {} as L.Map;
    const url = "https://tile.openstreetmap.org/{z}/{x}/{y}.png";

    addTileLayer(map, url, "© OpenStreetMap contributors");

    expect(L.tileLayer).toHaveBeenCalledWith(
      url,
      expect.objectContaining({ attribution: "© OpenStreetMap contributors" }),
    );
  });

  it("preserves undefined attribution", () => {
    const map = {} as L.Map;
    const url = "https://tile.openstreetmap.org/{z}/{x}/{y}.png";

    addTileLayer(map, url);

    expect(L.tileLayer).toHaveBeenCalledWith(
      url,
      expect.objectContaining({ attribution: undefined }),
    );
  });
});
