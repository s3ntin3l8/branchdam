import { describe, expect, it } from "vitest";
import { collectionHref, collectionQueryFromParams } from "./collectionParams";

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

describe("collectionHref", () => {
  it("round-trips through the list page URL", () => {
    const query = { location: "Lisbon", uploadedByUserId: 2, unlinkedOnly: true };
    const href = collectionHref(12, query);
    expect(href.startsWith("/assets?")).toBe(true);
    const params = new URLSearchParams(href.slice("/assets?".length));
    expect(params.get("collection")).toBe("12");
    expect(collectionQueryFromParams(params, 99)).toEqual(query);
  });
});
