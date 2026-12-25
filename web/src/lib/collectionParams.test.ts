import { describe, expect, it } from "vitest";
import type { CollectionQuery } from "../api/types";
import { collectionHref, collectionMapHref, collectionQueryFromParams, collectionSearchParams } from "./collectionParams";

describe("collectionQueryFromParams", () => {
  it("keeps filters, drops view state and types the values", () => {
    const params = new URLSearchParams(
      "q=%20tram%20&person=Anna&storageLocationId=3&unlinkedOnly=true&page=4&sort=name_asc&collection=9&lifecycleState=",
    );
    expect(collectionQueryFromParams(params, 0)).toEqual({
      q: "tram",
      person: "Anna",
      storageLocationId: 3,
      unlinkedOnly: true,
    });
  });

  it("stores My uploads as the caller's literal user id", () => {
    expect(collectionQueryFromParams(new URLSearchParams("myUploads=true"), 7)).toEqual({ uploadedByUserId: 7 });
    expect(collectionQueryFromParams(new URLSearchParams("myUploads=true"), 0)).toEqual({});
    expect(collectionQueryFromParams(new URLSearchParams("uploadedByUserId=5"), 7)).toEqual({ uploadedByUserId: 5 });
    expect(collectionQueryFromParams(new URLSearchParams("uploadedByUserId=abc&storageLocationId=1.5"), 7)).toEqual({});
  });
});

describe("collectionMapHref", () => {
  it("is /map? plus the same params as the asset list URL", () => {
    const query = { location: "Lisbon", mediaType: "video" as const, minRating: 3 };
    const href = collectionMapHref(12, query);
    expect(href.startsWith("/map?")).toBe(true);
    expect(href.slice("/map?".length)).toBe(collectionHref(12, query).slice("/assets?".length));
    expect(href.slice("/map?".length)).toBe(collectionSearchParams(12, query).toString());
    expect(new URLSearchParams(href.slice("/map?".length)).get("collection")).toBe("12");
  });
});

describe("collectionHref", () => {
  it("round-trips through the list page URL", () => {
    const query = { smart: "sunset over the sea", location: "Lisbon", uploadedByUserId: 2, unlinkedOnly: true };
    const href = collectionHref(12, query);
    expect(href.startsWith("/assets?")).toBe(true);
    expect(href).toBe("/assets?smart=sunset+over+the+sea&location=Lisbon&unlinkedOnly=true&uploadedByUserId=2&collection=12");
    const params = new URLSearchParams(href.slice("/assets?".length));
    expect(params.get("collection")).toBe("12");
    expect(collectionQueryFromParams(params, 99)).toEqual(query);
  });

  // keepStoredValues relies on this. Required<> makes the typecheck fail here
  // when CollectionQuery gains a key.
  it("round-trips every stored key", () => {
    const query: Required<CollectionQuery> = {
      q: "tram",
      smart: "sunset",
      tag: "boat",
      person: "Anna",
      location: "Lisbon",
      label: "Red",
      cameraMake: "Sony",
      cameraModel: "A7",
      graphStatus: "linked",
      lifecycleState: "ACTIVE",
      storageLocationId: 3,
      unlinkedOnly: true,
      includeCompanions: true,
      mediaType: "video",
      minDuration: 0,
      maxDuration: 90,
      undescribed: true,
      uploadedByUserId: 2,
      capturedFrom: new Date(2025, 5, 1).toISOString(),
      capturedTo: new Date(2025, 6, 1).toISOString(),
      addedFrom: "2025-06-15T10:00:00.000Z",
      addedTo: "2025-06-15T12:00:00.000Z",
      minRating: 4,
      pick: "pick",
      origin: "mobile",
      published: "yes",
      device: "pixel-9",
      minQuality: 73,
      hasMetadataConflicts: true,
      editedNotExported: true,
      final: true,
      editOutdated: true,
      minAltitude: "15.5",
      maxAltitude: "120",
      hdr: "hlg",
      colorProfile: "log",
      orientation: "portrait",
      fps: "29.97",
    };
    const params = new URLSearchParams(collectionHref(1, query).slice("/assets?".length));
    expect(collectionQueryFromParams(params, 0)).toEqual(query);
  });

  it("round-trips the undescribed filter", () => {
    const query = collectionQueryFromParams(new URLSearchParams("undescribed=true&tag=boat"), 0);
    expect(query).toEqual({ tag: "boat", undescribed: true });
    const back = new URLSearchParams(collectionHref(5, query).slice("/assets?".length));
    expect(back.get("undescribed")).toBe("true");
    expect(collectionQueryFromParams(back, 0)).toEqual(query);
  });

  it("round-trips repeated pick filter values", () => {
    const query = collectionQueryFromParams(new URLSearchParams("pick=pick&pick=reject&pick=pick&pick=invalid"), 0);
    expect(query).toEqual({ pick: ["pick", "reject"] });
    const back = new URLSearchParams(collectionHref(5, query).slice("/assets?".length));
    expect(back.getAll("pick")).toEqual(["pick", "reject"]);
    expect(collectionQueryFromParams(back, 0)).toEqual(query);
    expect(collectionQueryFromParams(new URLSearchParams("undescribed=false"), 0)).toEqual({});
  });

  it("round-trips the edited-not-exported filter", () => {
    const query = collectionQueryFromParams(new URLSearchParams("editedNotExported=true&tag=boat"), 0);
    expect(query).toEqual({ tag: "boat", editedNotExported: true });
    const back = new URLSearchParams(collectionHref(5, query).slice("/assets?".length));
    expect(back.get("editedNotExported")).toBe("true");
    expect(collectionQueryFromParams(back, 0)).toEqual(query);
    expect(collectionQueryFromParams(new URLSearchParams("editedNotExported=false"), 0)).toEqual({});
  });

  it("round-trips capture days, rating, label, minimum quality and altitude", () => {
    const params = new URLSearchParams("capturedFrom=2025-06-01&capturedTo=2025-06-30&minRating=4&label=Red&minQuality=73&minAltitude=15.5&maxAltitude=120");
    const query = collectionQueryFromParams(params, 0);
    expect(query).toEqual({
      capturedFrom: new Date(2025, 5, 1).toISOString(),
      capturedTo: new Date(2025, 6, 1).toISOString(),
      minRating: 4,
      label: "Red",
      minQuality: 73,
      minAltitude: "15.5",
      maxAltitude: "120",
    });
    const back = new URLSearchParams(collectionHref(3, query).slice("/assets?".length));
    expect(back.get("capturedFrom")).toBe("2025-06-01");
    expect(back.get("capturedTo")).toBe("2025-06-30");
    expect(back.get("minRating")).toBe("4");
    expect(back.get("label")).toBe("Red");
    expect(back.get("minQuality")).toBe("73");
    expect(back.get("minAltitude")).toBe("15.5");
    expect(back.get("maxAltitude")).toBe("120");
  });

  it("drops malformed capture days, out-of-range ratings and non-numeric altitudes", () => {
    expect(collectionQueryFromParams(new URLSearchParams("capturedFrom=2025-13-01&minRating=9&minAltitude=abc&maxAltitude=NaN"), 0)).toEqual({});
  });

  it("round-trips the hdr and fps filters and drops values the server rejects", () => {
    const query = collectionQueryFromParams(new URLSearchParams("hdr=hlg&fps=29.97"), 0);
    expect(query).toEqual({ hdr: "hlg", fps: "29.97" });
    const back = new URLSearchParams(collectionHref(4, query).slice("/assets?".length));
    expect(back.get("hdr")).toBe("hlg");
    expect(back.get("fps")).toBe("29.97");
    expect(collectionQueryFromParams(new URLSearchParams("hdr=dolby&fps=0"), 0)).toEqual({});
    expect(collectionQueryFromParams(new URLSearchParams("hdr=HLG&fps=abc"), 0)).toEqual({});
    expect(collectionQueryFromParams(new URLSearchParams("fps=0x18"), 0)).toEqual({});
    expect(collectionQueryFromParams(new URLSearchParams("fps=29.97000000000000000"), 0)).toEqual({});
  });

  it("round-trips multi-value filters as repeated params and collapses single values", () => {
    const query: CollectionQuery = {
      person: ["Anna", "Ben"],
      location: ["Lisbon", "Porto"],
      label: ["Red", "Blue"],
      cameraMake: ["DJI", "Sony"],
      cameraModel: ["A7", "Mavic 3"],
      graphStatus: ["linked", "unlinked"],
      lifecycleState: ["ACTIVE", "HIDDEN"],
      storageLocationId: [1, 3],
      mediaType: ["photo", "video"],
      hdr: ["hlg", "pq"],
      colorProfile: ["log", "normal"],
      fps: ["24", "29.97"],
    };
    const params = new URLSearchParams(collectionHref(7, query).slice("/assets?".length));
    expect(params.getAll("cameraMake")).toEqual(["DJI", "Sony"]);
    expect(params.getAll("storageLocationId")).toEqual(["1", "3"]);
    expect(collectionQueryFromParams(params, 0)).toEqual(query);

    const mixed = new URLSearchParams("mediaType=photo&mediaType=bogus&fps=0&fps=24&hdr=HLG&hdr=pq&storageLocationId=bad&storageLocationId=2&q=first&q=second");
    expect(collectionQueryFromParams(mixed, 0)).toEqual({
      q: "first",
      mediaType: "photo",
      fps: "24",
      hdr: "pq",
      storageLocationId: 2,
    });
  });
});
