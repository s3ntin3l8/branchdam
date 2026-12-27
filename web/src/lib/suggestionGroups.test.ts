import { describe, expect, it } from "vitest";
import type { LocationSuggestion } from "../api/types";
import { groupPoints, groupSuggestions } from "./suggestionGroups";

const NOON = 1755432000; // 2025-08-17T12:00:00Z

function s(id: number, over: Partial<LocationSuggestion> = {}, capturedAtUnix: number | undefined = NOON, offset = 0) {
  return {
    id, nodeId: id, lat: 22.28, lon: 114.16, city: "Hong Kong", country: "China", countryCode: "HK",
    captureDeltaSeconds: 60,
    node: { id, fileName: `${id}.jpg`, filePath: "", thumbState: "READY", capturedAtUnix, captureUtcOffsetMin: offset },
    basisNode: { id: 900, fileName: "b.jpg", filePath: "", thumbState: "READY" },
    ...over,
  } as LocationSuggestion;
}
const ids = (list: LocationSuggestion[]) => groupSuggestions(list).map((g) => g.suggestions.map((x) => x.id));

describe("groupSuggestions", () => {
  it("groups by day and place, latest day first, larger shoot first", () => {
    const lisbon = { city: "Lisbon", countryCode: "PT" };
    expect(ids([s(1, {}, NOON - 86400), s(2, lisbon), s(3, {}, NOON + 60), s(4)])).toEqual([[4, 3], [2], [1]]);
  });

  it("takes the day at the place of capture", () => {
    // 17:00 UTC is already the next day in Hong Kong.
    const groups = groupSuggestions([s(1, {}, NOON + 5 * 3600, 480), s(2, {}, NOON + 5 * 3600, 0)]);
    expect(groups.map((g) => g.day)).toEqual(["2025-08-18", "2025-08-17"]);
  });

  it("falls back to the offset of the GPS clip", () => {
    const list = s(1, {}, NOON + 5 * 3600);
    list.node.captureUtcOffsetMin = undefined;
    list.basisNode.captureUtcOffsetMin = 480;
    expect(groupSuggestions([list])[0].day).toBe("2025-08-18");
  });

  it("keeps remote points without a city apart", () => {
    const remote = { city: "", country: "Iceland" };
    expect(ids([s(1, { ...remote, lat: 64.1, lon: -21 }), s(2, { ...remote, lat: 65.7, lon: -18 })])).toHaveLength(2);
  });

  it("keeps same-named cities of two countries apart", () => {
    expect(ids([s(1, { city: "Santiago", countryCode: "CL" }), s(2, { city: "Santiago", countryCode: "ES" })])).toHaveLength(2);
  });

  it("reports the largest gap, or none when one is unknown", () => {
    expect(groupSuggestions([s(1), s(2, { captureDeltaSeconds: 900 })])[0].largestGapSeconds).toBe(900);
    expect(groupSuggestions([s(1), s(2, { captureDeltaSeconds: undefined })])[0].largestGapSeconds).toBeUndefined();
  });

  it("puts undated files last", () => {
    const undated = s(1);
    undated.node.capturedAtUnix = undefined;
    expect(groupSuggestions([undated, s(2)]).map((g) => g.day)).toEqual(["2025-08-17", ""]);
  });
});

describe("groupPoints", () => {
  it("lists distinct points, the most common first", () => {
    const list = [s(1, { lat: 1 }), s(2, { lat: 2 }), s(3, { lat: 2.00001 }), s(4, { lat: 3 })];
    expect(groupPoints(list).map((p) => p.lat)).toEqual([2, 1, 3]);
  });

  it("keeps the outermost points of a long shoot", () => {
    const list = Array.from({ length: 300 }, (_, i) => s(i, { lat: i / 100, lon: 5 }));
    list.push(s(300, { lat: 1, lon: 90 }));
    const points = groupPoints(list, 60);
    expect(points.length).toBeLessThanOrEqual(60);
    expect(points.length).toBeGreaterThan(50);
    expect(Math.max(...points.map((p) => p.lat))).toBe(2.99);
    expect(Math.max(...points.map((p) => p.lon))).toBe(90);
  });
});
