// App hooks for visual-kit (CONTRACT.md "visual/scenes.json"). They run inside the visual-kit image and reach the
// demo over HTTP only.
//
// The demo's server runs in forward-auth mode, so there is no login: the browser sends the headers an auth proxy
// would. The theme needs no hook either: the app follows `prefers-color-scheme` until a stored choice says
// otherwise, and visual-kit emulates the scheme of each shot.
import { DEMO_HEADERS } from "../scripts/demo/headers.mjs";
import { cannedRetireList, cannedRetireTrash } from "../scripts/demo/retire.mjs";
import { DEMO_TAG_RULE, cannedTagRulePreview } from "../scripts/demo/tagrules.mjs";

const BLANK_TILE_PNG = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=",
  "base64",
);

// The demo photo DSC01101.ARW carries a GPS altitude so asset-detail shows the altitude line. Other scenes that
// render that asset (a full-page shot, or its metadata table) must stay identical, so they see it without one.
const ALTITUDE_KEYS = new Set(["Composite:GPSAltitude", "DJI:RelativeAltitude", "DJI:AbsoluteAltitude"]);
async function hideAltitude(context, { metadata = true } = {}) {
  await context.route(/\/api\/v1\/assets\/\d+\/location$/, async (route) => {
    const response = await route.fetch();
    if (!response.ok()) return route.fulfill({ response });
    // The endpoint wraps the point: {location: {lat, lon, altitudeM, ...}}.
    const body = await response.json();
    if (!body.location) return route.fulfill({ response, json: body });
    const { altitudeM, relativeAltitudeM, ...location } = body.location;
    await route.fulfill({ response, json: { ...body, location } });
  });
  if (!metadata) return;
  await context.route(/\/api\/v1\/assets\/\d+\/metadata$/, async (route) => {
    const response = await route.fetch();
    const body = await response.json();
    await route.fulfill({ response, json: { ...body, metadata: body.metadata.filter((m) => !ALTITUDE_KEYS.has(m.key)) } });
  });
}

// Scenes that switch map.renderer to vector, and the document path whose Content-Security-Policy gets the blob worker.
const VECTOR_SCENE_PAGES = {
  "map-vector": "/map",
  "asset-flight-path-vector": "/assets",
  "asset-flight-path-terrain": "/assets",
  "settings-map-vector": "/settings",
};

// A 256 px Terrarium elevation tile that is flat at 0 m (R=128, G=0, B=0), so the terrain scene has no real
// relief to drift: the render is the same on every run and nothing leaves the machine.
const FLAT_DEM_TILE_PNG = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAQAAAAEACAIAAADTED8xAAAB+0lEQVR42u3TQQkAAAjAwEU3un8reHAJBmsK3pIAA4ABwABgADAAGAAMAAYAA4ABwABgADAAGAAMAAYAA4ABwABgADAAGAAMAAYAA4ABwABgADAAGAAMAAYAA4ABwABgADAAGAAMAAYAA4ABwABgADAAGAAMAAYAA4ABwAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgAJMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAyAASTAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAYAAwABgADgAHAAGAAMAAGAAOAAcAAYAAwABgADAAGAAOAAcAAYAAwABgADAAGAAOAAcAAYAAwABgADAAGAAOAAcAAYAAwABgADAAGAAOAAcAAYAAwABgADAAGAAOAAcAAYAAwABgADADHAnGpB4FDLHHvAAAAAElFTkSuQmCC",
  "base64",
);

// Playwright's own words for a closed page or context, so a dropped connection to the demo is not taken for one.
const CLOSED_ERROR = /(Target (page, context or browser has been )?|Page has been )closed|Request context disposed|[Rr]esponse has been disposed/;

/**
 * Guards every route handler added to the context from here on. A request can still be in flight when the scene's shot
 * is done and its context closes; the handler then rejects, and an unhandled rejection kills the whole capture. Any
 * other error still does, as it is a real one.
 */
function guardRoutes(context) {
  const addRoute = context.route.bind(context);
  context.route = (url, handler, options) =>
    addRoute(
      url,
      async (route, request) => {
        try {
          await handler(route, request);
        } catch (err) {
          if (!CLOSED_ERROR.test(String(err?.message))) throw err;
          // Ends the request should the context still be there: one that is never answered would hang.
          await route.abort().catch(() => {});
        }
      },
      options,
    );
}

export async function beforeScene({ context, page, scene }) {
  guardRoutes(context);
  if (scene.name === "asset-duplicate-copies") await hideAltitude(context);
  if (scene.name === "settings-publishing-active") {
    // Publishing stays off in the demo (activation would change every other scene), so only the status says it
    // is on. Its counts and problems are the demo's seeded copies.
    await context.route("**/api/v1/publish/status", async (route) => {
      const response = await route.fetch();
      if (!response.ok()) return route.fulfill({ response });
      await route.fulfill({ response, json: { ...(await response.json()), enabled: true } });
    });
  }
  if (scene.name.startsWith("review-")) {
    // The demo keeps publishing off, so only these scenes see it on, with a canned review list over the demo's own
    // assets (scripts/demo/retire.mjs). Only the dry run is ever posted, so nothing is written to the demo.
    const answer = async (route, body) => route.fulfill({ json: await body() });
    await context.route("**/api/v1/publish/status", (route) =>
      answer(route, async () => ({ ...(await (await route.fetch()).json()), enabled: true })),
    );
    await context.route(/\/api\/v1\/retire(\?.*)?$/, (route) =>
      answer(route, async () => {
        const origin = new URL(route.request().url()).origin;
        const res = await context.request.get(`${origin}/api/v1/assets?limit=500&stack=false&includeCompanions=true`, { headers: DEMO_HEADERS });
        return cannedRetireList((await res.json()).assets);
      }),
    );
    await context.route("**/api/v1/retire/actions", (route) =>
      answer(route, async () => cannedRetireTrash(route.request().postDataJSON().ids)),
    );
  }
  if (scene.name === "inbox-empty") {
    // The demo has an inbox with one file per state; only this scene sees an install without one.
    await context.route("**/api/v1/inbox", (route) => route.fulfill({ json: { items: [], configured: false } }));
  }
  if (scene.name === "ingest-leave-uploads") {
    // Never answered, so the run stays in flight and nothing is written to the demo.
    await context.route("**/api/v1/upload", () => {});
    // The demo's only Tier-3 location is read-only, which disables Start Upload.
    await context.route("**/api/v1/storage-locations", async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      const locations = body.locations.map((l) => (l.tier === "TIER3_MASTER_ARCHIVE" ? { ...l, readOnly: false } : l));
      await route.fulfill({ response, json: { ...body, locations } });
    });
  }
  if (scene.name.startsWith("assets-grid")) {
    // The grid's day boundaries follow the browser's zone; the demo's clock (DEMO_NOW) decides the rest.
    const session = await context.newCDPSession(page);
    await session.send("Emulation.setTimezoneOverride", { timezoneId: "UTC" });
  }
  if (scene.name === "assets-grid-selected") {
    // Problem markers on narrow tiles, next to their selection checkboxes. The demo's one portrait photo sorts below
    // the rows the grid mounts for the shot, so give the first two tiles (the ones the scene selects) its shape.
    await context.route(/\/api\/v1\/assets\?/, async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      const assets = body.assets.map((a, i) =>
        i < 2
          ? { ...a, displayWidth: 800, displayHeight: 1200, graphStatus: "NEEDS_REVIEW", hasMetadataConflicts: true }
          : a,
      );
      await route.fulfill({ response, json: { ...body, assets } });
    });
  }
  if (scene.name === "storage-health") {
    // Exercise the watcher warnings without making the demo's filesystem watcher fail.
    await context.route("**/api/v1/storage-health", async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      const locations = body.locations.map((loc) => loc.tier === "TIER3_MASTER_ARCHIVE" ? {
        ...loc,
        watch: true,
        watcherBacklog: 12,
        watcherDroppedEvents: 4,
        watcherRestartCount: 2,
        watcherLastError: `watch ${loc.rootPath}: too many open files`,
        unwatchedDirectories: 37,
      } : loc);
      await route.fulfill({ response, json: { ...body, locations } });
    });
  }
  if (scene.name === "account-non-admin") {
    // The demo only signs in an admin, so report that user as a plain one.
    await context.route("**/api/v1/me", async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), isAdmin: false } });
    });
  }
  if (scene.name === "asset-location-estimated") {
    // Confirming the demo's suggestion would take it away from the scenes that review it, so only this scene
    // sees it as confirmed.
    await context.route(/\/api\/v1\/assets\/\d+\/location$/, async (route) => {
      const response = await route.fetch({ url: `${route.request().url()}-suggestion` });
      const s = await response.json();
      if (!s) return route.continue();
      await route.fulfill({
        response,
        json: {
          location: {
            lat: s.lat, lon: s.lon, source: "user", setByUserId: 1, updatedAt: 1792058400, places: [],
            countryCode: s.countryCode, country: s.country, admin1: "", city: s.city,
            estimated: true, estimatedFromNodeIds: [s.basisNodeId, ...(s.basisAfterNode ? [s.basisAfterNode.id] : [])],
          },
        },
      });
    });
  }
  if (scene.name === "asset-quality-disabled") {
    // Keep the seeded scores available while simulating a disabled worker in the SPA.
    await context.route("**/api/v1/smart-search/status", async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), enabled: false } });
    });
  }
  if (scene.name === "asset-capture-clock") {
    await context.route(/\/api\/v1\/assets\/\d+$/, async (route) => {
      const response = await route.fetch();
      await route.fulfill({
        response,
        json: {
          ...await response.json(),
          cameraSerial: "CAM-1101",
          capturedAtUnix: 1792058400,
          capturedAtRawUnix: 1792054800,
        },
      });
    });
  }
  if (scene.name === "asset-duplicate-copies") {
    await context.route(/\/api\/v1\/assets\/\d+$/, async (route) => {
      const response = await route.fetch();
      await route.fulfill({
        response,
        json: {
          ...await response.json(),
          duplicateCopies: [
            { storageLocation: "Backup", path: "/media/backup/DSC01101.ARW", lastSeen: 1792058400 },
          ],
        },
      });
    });
  }
  if (scene.name === "asset-metadata-conflicts") {
    await hideAltitude(context, { metadata: false });
    const conflicts = [
      { key: "rating", embedded: "1", sidecar: "2" },
      { key: "keywords", embedded: '["dolomites"]', sidecar: '["hiking trail","mountains"]' },
      { key: "captureTime", embedded: "2025-01-02T11:30:00", sidecar: "2025-01-02T11:45:00" },
    ];
    await context.route(/\/api\/v1\/assets\/\d+$/, async (route) => {
      const response = await route.fetch();
      await route.fulfill({
        response,
        json: {
          ...await response.json(),
          metadataConflicts: conflicts,
        },
      });
    });
    await context.route(/\/api\/v1\/assets\/(\d+)\/metadata$/, async (route) => {
      const response = await route.fetch();
      const metadata = (await response.json()).metadata.filter((m) => !ALTITUDE_KEYS.has(m.key));
      const nodeId = Number(new URL(route.request().url()).pathname.split("/").at(-2));
      const conflictRows = conflicts.flatMap(({ key, embedded, sidecar }) => [
        { nodeId, source: "internal", key: `internal:conflict:${key}`, value: embedded },
        { nodeId, source: "internal", key: `internal:conflict-sidecar:${key}`, value: sidecar },
      ]);
      await route.fulfill({ response, json: { metadata: [...conflictRows, ...metadata] } });
    });
  }
  if (scene.name === "assets-with-metadata-conflicts") {
    await context.route((url) => url.pathname === "/api/v1/assets" && url.searchParams.has("hasMetadataConflicts"), async (route) => {
      // The detail scene supplies a conflict for this demo asset.
      const url = new URL(route.request().url());
      url.searchParams.delete("hasMetadataConflicts");
      url.searchParams.set("q", "DSC01101.ARW");
      // The ARW folds under its JPEG in a stacked list; keep the scene on the ARW row.
      url.searchParams.set("stack", "false");
      const response = await route.fetch({ url: url.href });
      const body = await response.json();
      const assets = body.assets.filter((asset) => asset.fileName === "DSC01101.ARW");
      await route.fulfill({ response, json: { ...body, assets, total: assets.length } });
    });
  }
  // The Camera names section needs two raw models under one name. Merging them in the demo config would rename
  // every demo asset's camera and shift unrelated scenes, so only this scene sees the merge: its camera list and
  // stored cameraNames setting are rewritten on the way through.
  if (scene.name === "settings-camera-names") {
    const MERGED = "Studio bodies";
    const demoModels = ["ILCE-7RM5", "X-T5"];
    await context.route("**/api/v1/cameras", async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      const cameras = body.cameras.map((c) =>
        demoModels.includes(c.rawModel) ? { ...c, name: MERGED, source: "user" } : c,
      );
      await route.fulfill({ response, json: { ...body, cameras } });
    });
    await context.route(/\/api\/v1\/settings$/, async (route) => {
      if (route.request().method() !== "GET") return route.fallback();
      const response = await route.fetch();
      const body = await response.json();
      const fields = body.fields.map((f) =>
        f.key === "cameraNames" ? { ...f, value: demoModels.map((camera) => ({ camera, name: MERGED })) } : f,
      );
      await route.fulfill({ response, json: { ...body, fields } });
    });
  }
  // The Thumbnail LUTs card needs a camera row with its own LUT under D-Log M. The demo has no footage with a
  // colour profile, and seeding some would put a camera and a D-Log M badge on a shared asset and shift other
  // scenes, so only this scene sees the camera: its LUT list is rewritten on the way through.
  if (scene.name === "settings-thumbnail-luts") {
    const CAMERA = "Osmo Pocket 3";
    await context.route(/\/api\/v1\/settings\/luts$/, async (route) => {
      if (route.request().method() !== "GET") return route.fallback();
      const response = await route.fetch();
      const body = await response.json();
      const dlog = body.luts.find((l) => l.profile === "dlog_m" && !l.camera);
      const luts = [
        ...body.luts,
        {
          profile: "dlog_m",
          label: dlog?.label ?? "D-Log M",
          camera: CAMERA,
          configured: true,
          fileName: "osmo-pocket-3-dlog-m.cube",
          sizeBytes: 232,
          updatedAt: 1792058400,
        },
      ];
      const footage = body.footage.some((f) => f.profile === "dlog_m")
        ? body.footage.map((f) =>
            f.profile === "dlog_m" ? { ...f, cameras: [{ camera: CAMERA, count: 1, configured: true }] } : f,
          )
        : [...body.footage, { profile: "dlog_m", cameras: [{ camera: CAMERA, count: 1, configured: true }] }];
      await route.fulfill({ response, json: { ...body, luts, footage } });
    });
  }
  // Graded playback needs a log clip with a LUT. The demo has no footage with a colour profile or LUT, and seeding
  // them would put a D-Log M badge on a shared asset (DJI_0001.mp4) in other scenes, so only this scene sees it:
  // that asset's detail read gains the LUT hint and the LUT request is answered with a small cube.
  if (scene.name === "asset-detail-graded-playback") {
    const cube = [
      'TITLE "demo dlog_m"',
      "LUT_3D_SIZE 2",
      "0.00 0.00 0.00",
      "0.90 0.05 0.00",
      "0.05 0.90 0.05",
      "1.00 0.95 0.05",
      "0.00 0.05 0.90",
      "0.95 0.05 1.00",
      "0.05 0.95 0.95",
      "1.00 1.00 1.00",
      "",
    ].join("\n");
    await context.route(/\/api\/v1\/assets\/\d+$/, async (route) => {
      if (route.request().method() !== "GET") return route.fallback();
      const response = await route.fetch();
      const body = await response.json();
      if (body.fileName !== "DJI_0001.mp4") return route.fulfill({ response, json: body });
      await route.fulfill({
        response,
        json: { ...body, colorProfile: "dlog_m", displayLut: { profile: "dlog_m", etag: "demo" } },
      });
    });
    await context.route(/\/api\/v1\/luts\/dlog_m/, (route) =>
      route.fulfill({ status: 200, contentType: "text/plain", body: cube }),
    );
  }
  // People are fetched from Immich in production; keep this UI fixture offline and deterministic.
  if (scene.name === "asset-people") {
    await context.route("**/api/v1/assets/*/people", (route) => route.fulfill({
      json: { people: [
        { name: "Alice Moreno", source: "immich", immichPersonId: "alice", createdAt: 1792058400 },
        { name: "Nóra O’Connor", source: "lineage", sourceNodeId: 1, createdAt: 1792058400 },
      ] },
    }));
  }
  // Scoring a tag rule needs the CLIP model, which the demo does not run: answer both preview endpoints (unsaved
  // values, and a saved rule's match count on the Settings page) with canned scores over the demo's own assets
  // (scripts/demo/tagrules.mjs). Every scene, not only `tag-rules`: any shot of /settings lists the seeded rule.
  await context.route(/\/api\/v1\/tag-rules\/(\d+\/)?preview$/, async (route) => {
    const request = route.request();
    const origin = new URL(request.url()).origin;
    const res = await context.request.get(`${origin}/api/v1/assets?limit=500&stack=false`, { headers: DEMO_HEADERS });
    const body = await res.json();
    const assets = Array.isArray(body) ? body : (body?.assets ?? body?.items ?? []);
    const threshold = request.postDataJSON()?.threshold ?? DEMO_TAG_RULE.threshold;
    await route.fulfill({ json: cannedTagRulePreview(assets, threshold) });
  });
  // The vector maps are opt-in (map.renderer), and the demo shares one config across every scene, so only these
  // scenes see it switched on: /api/v1/config says `vector` with a style served from the demo's own origin, and the
  // page's Content-Security-Policy gets the blob worker the server adds for the same setting (and the terrain
  // scene gets a flat elevation tile from the same origin, so its CSP needs nothing more). The style is a
  // background layer only, so nothing leaves the machine, as with the raster tiles below.
  const vectorPage = VECTOR_SCENE_PAGES[scene.name];
  if (vectorPage) {
    // Keep a drawn WebGL frame readable after it was shown, so holdMapStill can check and copy it.
    await context.addInitScript(() => {
      const getContext = HTMLCanvasElement.prototype.getContext;
      HTMLCanvasElement.prototype.getContext = function (type, options) {
        return getContext.call(this, type, /^webgl/.test(type) ? { ...options, preserveDrawingBuffer: true } : options);
      };
    });
    const STYLE_PATH = "/__visual/map-style.json";
    // Not a /z/x/y.png path: the raster-tile stub below answers those with a 1 px blank.
    const DEM_PREFIX = "/__visual/dem-";
    const DEM_PATH = `${DEM_PREFIX}{z}-{x}-{y}.png`;
    await context.route(/\/api\/v1\/config$/, async (route) => {
      const response = await route.fetch();
      const body = await response.json();
      await route.fulfill({
        response,
        json: {
          ...body,
          map: {
            ...body.map,
            renderer: "vector",
            styleUrl: new URL(STYLE_PATH, route.request().url()).href,
            // Only the terrain scene has terrain (and the "3D" toggle on the flight path map that comes with it).
            terrainUrl: scene.name === "asset-flight-path-terrain" ? `${new URL(route.request().url()).origin}${DEM_PATH}` : "",
          },
        },
      });
    });
    if (scene.name === "settings-map-vector") {
      // The Map settings read the saved provider from /api/v1/settings; show MapLibre selected.
      await context.route(/\/api\/v1\/settings$/, async (route) => {
        if (route.request().method() !== "GET") return route.fallback();
        const response = await route.fetch();
        const body = await response.json();
        await route.fulfill({
          response,
          json: {
            ...body,
            fields: body.fields.map((f) => (f.key === "map.renderer" ? { ...f, value: "vector" } : f)),
          },
        });
      });
    }
    await context.route((url) => url.pathname.startsWith(DEM_PREFIX), (route) =>
      route.fulfill({ status: 200, contentType: "image/png", body: FLAT_DEM_TILE_PNG }),
    );
    await context.route((url) => url.pathname === STYLE_PATH, (route) =>
      route.fulfill({
        json: { version: 8, name: "visual-stub", sources: {}, layers: [{ id: "background", type: "background", paint: { "background-color": "#d6dde5" } }] },
      }),
    );
    await context.route((url) => url.pathname === vectorPage, async (route) => {
      if (route.request().resourceType() !== "document") return route.fallback();
      const response = await route.fetch();
      const headers = { ...response.headers() };
      headers["content-security-policy"] = `${headers["content-security-policy"]}; worker-src 'self' blob:; child-src blob:`;
      await route.fulfill({ response, headers });
    });
  }
  await context.setExtraHTTPHeaders(DEMO_HEADERS);
  await context.route(
    (url) =>
      /\/\d+\/\d+\/\d+\.(png|jpg|jpeg|webp)$/i.test(url.pathname) ||
      url.hostname === "tile.openstreetmap.org",
    (route) =>
      route.fulfill({
        status: 200,
        contentType: "image/png",
        body: BLANK_TILE_PNG,
      }),
  );
}

// How long a page's images may take to load. With `workers` > 1 the demo generates thumbnails for three pages at once,
// and on a 2-CPU CI runner the audit queue's 33 tiles once took longer than 30 s.
const IMAGE_WAIT_MS = 60_000;

/** Waits until <main> has held its position for half a second, and fails like the layout check rather than shoot mid-scroll. */
async function holdScroll(page, scene, where) {
  const settled = await page.evaluate(async () => {
    const main = document.querySelector("main");
    let last = -1;
    let steady = 0;
    for (let i = 0; i < 40 && steady < 5; i++) {
      await new Promise((resolve) => setTimeout(resolve, 100));
      const top = main ? main.scrollTop : window.scrollY;
      steady = top === last ? steady + 1 : 0;
      last = top;
    }
    return steady >= 5;
  });
  if (!settled) throw new Error(`${scene.name}: the page keeps scrolling ${where}`);
}

// What a vector map scene must show before its shot: `data-map-drawn` is set by web/src/lib/mapDrawnSignal.ts,
// `data-map-points` by VectorMap, `data-map-track` by VectorTrackCanvas and `data-track3d` by useTerrainTrack. A map that never gets there
// fails the capture instead of being shot empty. The flight path scenes name their map: without a track the panel shows a pin-only Location map.
const FLIGHT_PATH_DRAWN = '[aria-label="Flight path map"][data-map-track="true"][data-map-drawn="true"]';
const MAP_READY = {
  "map-vector": '[data-map-drawn="true"][data-map-points="true"]',
  "asset-flight-path-vector": FLIGHT_PATH_DRAWN,
  // Without `data-map-track`: 3D hides the flat line, so a map rebuilt after a lost WebGL context cannot set it again.
  "asset-flight-path-terrain": '[aria-label="Flight path map"][data-map-drawn="true"][data-track3d="true"]',
};
// The demo renders WebGL in software, several pages at once.
const MAP_WAIT_MS = 30_000;

async function waitForMap(page, scene) {
  // settle also runs right after goto, on the asset list: the Location panel (and its map) exists only after the click step.
  if (scene.name.startsWith("asset-") && (await page.getByText("From DJI flight log").count()) === 0) return;
  const wait = async (selector) => {
    await page
      .locator(selector)
      .first()
      .waitFor({ state: "attached", timeout: MAP_WAIT_MS })
      .catch(() => {
        throw new Error(`${scene.name}: no ${selector} after ${MAP_WAIT_MS / 1000}s, the map is not drawn`);
      });
  };
  if (scene.name === "asset-flight-path-terrain" && (await page.locator('button:text-is("3D")[aria-pressed="true"]').count()) === 0) {
    // Turn 3D on here, not in a scene step: the button enables only once the style has loaded.
    // The flat track first: 3D hides its line, so `data-map-track` could not be set after the click.
    await wait(FLIGHT_PATH_DRAWN);
    await wait('button:text-is("3D"):not([disabled])');
    await page.locator('button:text-is("3D")').click();
  }
  await wait(MAP_READY[scene.name]);
  await holdMapStill(page, scene);
}

const MAP_STILL_TRIES = 3;
const MAP_REDRAW_MS = 10_000;

/**
 * Checks the map's own pixels and lays a copy of them over the live canvas. The signals above only say that MapLibre
 * drew a frame: on a busy runner the shot still showed an empty canvas now and then. The shot itself also resizes the
 * page after this hook, so a check alone could pass and the canvas be lost afterwards; a plain 2D copy cannot be.
 * A blank canvas is redrawn (MapLibre does so when its container changes size), and one that stays blank fails.
 */
async function holdMapStill(page, scene) {
  let state;
  for (let i = 1; i <= MAP_STILL_TRIES; i++) {
    state = await page
      .locator("[data-map-drawn] canvas.maplibregl-canvas")
      .first()
      .evaluate((map) => {
        // settle can run twice: drop the copy of the first run.
        map.parentElement.querySelector("[data-map-still]")?.remove();
        const lost = `context lost: ${map.getContext("webgl2")?.isContextLost()}`;
        if (!map.width || !map.height) return `zero-sized canvas, ${lost}`;
        const still = document.createElement("canvas");
        still.width = map.width;
        still.height = map.height;
        // Read often: keeps the copy in main memory, not on the GPU.
        const ctx = still.getContext("2d", { willReadFrequently: true });
        ctx.drawImage(map, 0, 0);
        const px = new Uint32Array(ctx.getImageData(0, 0, still.width, still.height).data.buffer);
        // Drawn: the style's background covers every pixel, and there is something on top of it.
        if (!px.every((p) => p >>> 24 === 255)) return `blank canvas, ${lost}`;
        if (px.every((p) => p === px[0])) return `only the background, ${lost}`;
        still.dataset.mapStill = "";
        still.setAttribute("aria-hidden", "true");
        still.style.cssText = `position:absolute;left:0;top:0;width:${map.style.width};height:${map.style.height};pointer-events:none`;
        map.after(still);
        // Not both: two layers would blend at the map's rounded corners.
        map.style.opacity = "0";
        return "drawn";
      });
    if (state === "drawn") return;
    console.log(`  ${scene.name}: the map is not on its canvas (${state}), try ${i} of ${MAP_STILL_TRIES}`);
    if (i === MAP_STILL_TRIES) break;
    await page.locator("[data-map-drawn]").first().evaluate(async (box) => {
      const { width } = box.style;
      box.style.width = `${box.clientWidth - 1}px`;
      await new Promise((resolve) => setTimeout(resolve, 500));
      // A resize alone does not reset the signal: clear it, so the wait below is for the redraw's own idle.
      box.dataset.mapDrawn = "false";
      box.style.width = width;
    });
    await page
      .locator(MAP_READY[scene.name])
      .first()
      .waitFor({ state: "attached", timeout: MAP_REDRAW_MS })
      .catch(() => {});
  }
  throw new Error(`${scene.name}: the map reports drawn but its canvas does not show it (${state})`);
}

export async function settle({ page, scene }) {
  // The first call, before the click steps: queue one file for them to start.
  if (scene.name === "ingest-leave-uploads" && (await page.getByText("Upload Queue").count()) === 0) {
    await page.locator('select#upload-target-location option[value]:not([value=""])').first().waitFor({ state: "attached" });
    await page
      .locator('input[type="file"]:not([webkitdirectory])')
      .setInputFiles({ name: "IMG_0001.JPG", mimeType: "image/jpeg", buffer: Buffer.alloc(1024) });
  }
  if (scene.name === "settings-filter") {
    // Type once the field rows are in (so the filter has registry fields to search); a repeat call refills the same text.
    await page.locator('[data-testid="settings-page"] [data-testid^="field-row-"]').first().waitFor({ timeout: 10000 });
    await page.getByRole("searchbox", { name: "Filter settings" }).fill("log");
  }
  if (scene.name === "asset-capture-clock") {
    const disclosure = page.getByText("Set offset from a reference", { exact: true });
    if (await disclosure.isVisible()) await disclosure.click();
  }

  // visual-kit settles once right after goto, before the scene's click step, and again after the steps: on the first
  // call the asset list is showing and there is no player yet.
  if (
    scene.name === "asset-detail-graded-playback" &&
    (await page.locator("[data-testid=asset-video-player]").count()) > 0
  ) {
    // Play to a fixed frame and pause once the canvas has drawn it: the shot must show the graded canvas, not the
    // poster or the plain fallback video.
    const graded = page.locator("[data-testid=graded-video][data-graded=true]");
    await graded.waitFor();
    await page.evaluate(async () => {
      const video = document.querySelector("[data-testid=asset-video-player]");
      video.muted = true;
      await new Promise((resolve) => {
        if (video.readyState >= 2) return resolve();
        video.addEventListener("loadeddata", resolve, { once: true });
        video.load();
      });
      await new Promise((resolve) => {
        video.addEventListener("seeked", resolve, { once: true });
        video.currentTime = 0.5;
      });
      video.pause();
    });
    await page.waitForFunction(() => {
      const canvas = document.querySelector("[data-testid=graded-video-canvas]");
      return canvas && canvas.style.visibility === "visible" && canvas.dataset.drawn === "true";
    });
  }

  if (scene.name === "asset-metadata-conflicts") {
    // The merge base has no conflict disclosure.
    const chip = page.getByText("3 metadata conflicts", { exact: true });
    if (await chip.isVisible()) await chip.click();
  }

  // The asset grid sits below the filter panel inside <main>: bring it (or the bulk bar above it) into the frame.
  // Its rows are windowed, so this happens before the wait for the images.
  if (scene.name.startsWith("assets-grid")) {
    const tile = page.locator('[data-testid="asset-tile"]').first();
    await tile.waitFor();
    const bar = page.locator('[aria-label="Bulk selection actions"]');
    const top = (await bar.count()) ? bar : tile.locator("xpath=..");
    await top.evaluate((el) => el.scrollIntoView({ block: "start" }));
    if (scene.name === "assets-grid-scrolled") {
      await page.evaluate(() => {
        const main = document.querySelector("main");
        if (main) main.scrollTop += 320;
      });
      await page.locator('[aria-label="Filter toolbar"]').waitFor();
    }
  }

  // The phone filter sheet covers the grid: wait for the tiles so its Show N results footer has its count.
  if (scene.name === "assets-mobile-filter-sheet") {
    await page.locator('[data-testid="asset-tile"]').first().waitFor();
  }

  // The toolbar scene scrolls past the filter card and opens the sticky toolbar's Filters dropdown.
  if (scene.name === "assets-toolbar-filters") {
    const row = page.locator("tbody tr").first();
    await row.waitFor();
    await page.evaluate(() => {
      const main = document.querySelector("main");
      if (main) main.scrollTop += Math.max(main.clientHeight, 400);
    });
    const toolbar = page.locator('[aria-label="Filter toolbar"]');
    await toolbar.waitFor();
    if ((await page.locator("#toolbar-filters").count()) === 0) {
      await toolbar.getByRole("button", { name: /^Filters/ }).click();
    }
    await page.locator("#toolbar-filters").waitFor();
  }

  // Thumbnails are lazy (`loading="lazy"`) and fade in. A full-page shot would catch the ones below the fold unloaded,
  // so scroll the whole page once, then wait until every image is in.
  await page.evaluate(async () => {
    const step = Math.max(window.innerHeight / 2, 200);
    for (let y = 0; y < document.documentElement.scrollHeight; y += step) {
      window.scrollTo(0, y);
      await new Promise((resolve) => setTimeout(resolve, 150));
    }
    window.scrollTo(0, 0);
  });
  await page.evaluate(() => document.fonts.ready);
  // A lazy image outside the viewport (in an inner scroll area, or a variant hidden at this width) never starts
  // loading, so it would never be complete: load them all.
  await page.evaluate(() => {
    for (const img of document.querySelectorAll('img[loading="lazy"]')) img.loading = "eager";
  });
  // An image that finished with an error is settled too: assets with no thumbnail answer 404, and the app shows
  // its fallback. Only one that is still loading has to be waited for.
  await page
    .waitForFunction(() => [...document.images].every((img) => img.complete), null, {
      timeout: IMAGE_WAIT_MS,
      polling: 250,
    })
    .catch(async () => {
      const loading = await page.evaluate(() =>
        [...document.images].filter((img) => !img.complete).map((img) => img.currentSrc || img.src),
      );
      throw new Error(
        `${scene.name}: ${loading.length} image(s) still loading after ${IMAGE_WAIT_MS / 1000}s (${loading.slice(0, 2).join(", ")})`,
      );
    });

  // The thumbnails fade in, the version graph lays itself out, and the lists refetch on an interval: wait until every
  // element has held its box for 1.5 s.
  await page
    .evaluate(async () => {
      const boxes = () =>
        [...document.querySelectorAll("body *")]
          .map((e) => {
            const r = e.getBoundingClientRect();
            return [r.x, r.y, r.width, r.height].map((n) => n.toFixed(2)).join(",");
          })
          .join("|");
      let last = boxes();
      let steady = 0;
      for (let i = 0; i < 80; i++) {
        await new Promise((resolve) => setTimeout(resolve, 250));
        const now = boxes();
        steady = now === last ? steady + 1 : 0;
        if (steady >= 6) return;
        last = now;
      }
      throw new Error("the page keeps moving");
    })
    .catch((err) => {
      throw new Error(`${scene.name}: ${err.message.split("\n")[0]}`);
    });

  // The asset preview is opened here rather than by scene steps: the table's popover, or the grid's tile expanded in
  // place. A still keeps the render deterministic (a frame set flips), and it is named so that the markers on other
  // tiles don't change which one opens; a demo without it fails the scene. Last, as a scroll closes the popover.
  const expands = [
    "assets-grid-peek",
    "assets-grid-expanded-edge",
    "assets-grid-expanded-switch",
    "assets-grid-mobile-expanded",
  ];
  if (scene.name === "assets-peek" || expands.includes(scene.name)) {
    const info = 'button[aria-label="Preview DSC01103.jpg"]';
    if (!(await page.locator(info).count())) throw new Error(`${scene.name}: no ${info} to open the peek with`);
    let target =
      scene.name === "assets-peek"
        ? page.locator(`[data-peek-anchor]:has(${info})`).first()
        : page.locator(`[data-testid="asset-tile"]:has(${info}) a`).first();
    await target.scrollIntoViewIfNeeded();
    // That scroll can bring the filter toolbar in, which scrolls again to hold the rows still: a late one closes the
    // popover. Click once the page has held its position.
    await page.evaluate(async () => {
      let last = -1;
      for (let i = 0, steady = 0; i < 40 && steady < 5; i++) {
        await new Promise((resolve) => setTimeout(resolve, 100));
        const top = document.querySelector("main")?.scrollTop;
        steady = top === last ? steady + 1 : 0;
        last = top;
      }
    });
    const stills = /\.(jpe?g|arw|dng|png)$/i;
    // Waits for the preview image, then for the tiles to slide and the grid to scroll.
    const settled = async () => {
      await page.locator('[data-testid="asset-expanded"] img').first().waitFor();
      await page.waitForFunction(() =>
        [...document.querySelectorAll('[data-testid="asset-expanded"] img')].every((img) => img.complete),
      );
      await page.waitForLoadState("networkidle");
      await page.evaluate(async () => {
        const state = () =>
          [document.querySelector("main")?.scrollTop, ...document.getAnimations().map((a) => a.playState)].join();
        let last = "";
        for (let i = 0, steady = 0; i < 40 && steady < 4; i++) {
          await new Promise((resolve) => setTimeout(resolve, 100));
          steady = state() === last ? steady + 1 : 0;
          last = state();
        }
      });
    };
    if (scene.name === "assets-grid-expanded-switch") {
      // Expand a still in the first visible row, then switch to a still that is two or more tiles along a row below
      // its band: the new preview opens under where that tile was, not where the closed grid had it.
      const first = await page.evaluate((stills) => {
        const grid = document.querySelector('[role="grid"]');
        const tiles = [...grid.querySelectorAll('[data-testid="asset-tile"]')]
          .map((tile) => ({ r: tile.getBoundingClientRect(), label: tile.querySelector("a")?.getAttribute("aria-label") }))
          .filter(({ r, label }) => r.top >= 0 && r.bottom <= window.innerHeight && new RegExp(stills, "i").test(label ?? ""));
        const top = Math.min(...tiles.map(({ r }) => r.top));
        return tiles.find(({ r }) => Math.abs(r.top - top) < 1)?.label;
      }, stills.source);
      if (!first) throw new Error(`${scene.name}: no still in the first row to expand`);
      await page.locator(`[data-testid="asset-tile"] a[aria-label="${first}"]`).click();
      await settled();
      const name = await page.evaluate((stills) => {
        const grid = document.querySelector('[role="grid"]');
        const open = grid.querySelector('[data-testid="asset-tile"][data-expanded]').getBoundingClientRect();
        const rows = new Map();
        for (const tile of grid.querySelectorAll('[data-testid="asset-tile"]')) {
          const r = tile.getBoundingClientRect();
          if (r.top < open.bottom || r.bottom > window.innerHeight) continue;
          rows.set(Math.round(r.top), [...(rows.get(Math.round(r.top)) ?? []), { r, tile }]);
        }
        for (const [, row] of [...rows].sort((a, b) => a[0] - b[0])) {
          const along = row.sort((a, b) => a.r.left - b.r.left)[2];
          const label = along?.tile.querySelector("a")?.getAttribute("aria-label");
          if (label && new RegExp(stills, "i").test(label)) return label;
        }
        // Version stacks fold stills away, so the grid may have no still two tiles along a row: any other still below
        // the band will do.
        for (const [, row] of [...rows].sort((a, b) => a[0] - b[0])) {
          for (const { tile } of row.sort((a, b) => a.r.left - b.r.left).slice(1)) {
            const label = tile.querySelector("a")?.getAttribute("aria-label");
            if (label && new RegExp(stills, "i").test(label)) return label;
          }
        }
      }, stills.source);
      if (!name) throw new Error(`${scene.name}: no still below the band to switch to`);
      target = page.locator(`[data-testid="asset-tile"] a[aria-label="${name}"]`);
    } else if (scene.name !== "assets-peek") {
      // A still in the middle of a row, or the last one of a row that ends at the grid's right edge, which expands
      // leftwards. On the phone's square grid the named one does.
      const name = await page.evaluate(({ scene, stills }) => {
        if (scene === "assets-grid-mobile-expanded") return "DSC01103.jpg";
        const grid = document.querySelector('[role="grid"]');
        const box = grid.getBoundingClientRect();
        const found = [...grid.querySelectorAll('[data-testid="asset-tile"]')]
          .filter((tile) => {
            const r = tile.getBoundingClientRect();
            const atRight = Math.abs(r.right - box.right) < 1;
            if (r.top < 0 || r.bottom > window.innerHeight) return false;
            return scene === "assets-grid-expanded-edge" ? atRight : !atRight && r.left > box.left + 1;
          })
          .map((tile) => tile.querySelector("a")?.getAttribute("aria-label"))
          .filter((label) => new RegExp(stills, "i").test(label ?? ""));
        // Version stacks fold stills away: with fewer than three, take the last one.
        return found[2] ?? found[found.length - 1];
      }, { scene: scene.name, stills: stills.source });
      if (!name) throw new Error(`${scene.name}: no still to expand`);
      target = page.locator(`[data-testid="asset-tile"] a[aria-label="${name}"]`);
    }
    await target.click();
    // The merge base opens its popover from the same click.
    const preview = page.locator('[data-testid="asset-peek"], [data-testid="asset-expanded"]');
    await preview.locator("img").first().waitFor();
    await page.waitForFunction(() =>
      [...document.querySelectorAll('[data-testid="asset-peek"] img, [data-testid="asset-expanded"] img')].every(
        (img) => img.complete,
      ),
    );
    await page.waitForLoadState("networkidle");
    // The tiles slide to their places and the grid scrolls smoothly: wait for both to end. The table's popover does
    // neither, and closes on any scroll, so it is shot at once.
    if (scene.name !== "assets-peek") await page.evaluate(async () => {
      const state = () =>
        [document.querySelector("main")?.scrollTop, ...document.getAnimations().map((a) => a.playState)].join();
      let last = "";
      for (let i = 0, steady = 0; i < 40 && steady < 4; i++) {
        await new Promise((resolve) => setTimeout(resolve, 100));
        steady = state() === last ? steady + 1 : 0;
        last = state();
      }
    });
  }

  if (scene.name === "settings-places") {
    // A viewport shot (it is also a README image, so the page around the section stays in frame). The `#places` hash
    // scrolls <main> on mount, while the settings above are still loading, so where it landed varied between captures.
    // Once the page is still, go there again the app's own way: its nav link (desktop) scrolls and marks Places active;
    // the phone layout has no settings nav, so scroll the section to the top there.
    const link = page.locator('a[href="#places"]:visible');
    if (await link.count()) await link.first().click();
    else {
      const places = page.locator("section#places");
      if (await places.count()) await places.evaluate((el) => el.scrollIntoView({ block: "start" }));
    }
    // The app scrolls smoothly.
    await holdScroll(page, scene, "to #places");
  }

  // Where the list stands after the click depends on the toolbar that the click's own scroll brings in, and the row
  // under the still pointer highlights whenever the browser gets to it. Park the pointer and centre the expanded stack.
  // settle also runs before the click, when there is no version row yet.
  if (scene.name === "assets-stack-expanded" && (await page.locator("tr[data-version]").count())) {
    await page.mouse.move(0, 0);
    const row = page.locator('tbody tr:has(button[aria-expanded="true"])').first();
    // Twice: the first scroll can show or hide the sticky toolbar, which moves the rows.
    for (let i = 0; i < 2; i++) {
      await row.evaluate((el) => el.scrollIntoView({ block: "center" }));
      await holdScroll(page, scene, "to the expanded stack");
    }
  }

  if (Object.hasOwn(MAP_READY, scene.name)) await waitForMap(page, scene);
  if (scene.name === "asset-capture-clock" || scene.name === "asset-capture-edit") {
    // The app scrolls inside <main>, so the document is only as tall as the viewport and visual-kit clamps the
    // target's padding to it. Left to scrollIntoViewIfNeeded, this tall card can end flush with the viewport's
    // bottom (padding cut) or not, depending on where <main> happened to be scrolled. Centre it so the padding always
    // fits (s3ntin3l8/visual-kit#56). asset-capture-edit is the same card: without this its bottom padding came and
    // went between two renders (1216x383 vs 364) and drift-check flagged it on main.
    // settle also runs before the scene's click opens the asset, when there is no card yet.
    const card = page.locator(scene.target).first();
    if (await card.count()) await card.evaluate((el) => el.scrollIntoView({ block: "center" }));
  }
}
