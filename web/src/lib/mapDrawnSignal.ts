import type { Map as MapLibreMap } from "maplibre-gl";

/**
 * Keeps `data-map-drawn` on the map container: "true" once MapLibre is idle (every tile loaded, the camera still and
 * the last frame painted), "false" from the moment it has something new to load or move. A lost WebGL context blanks
 * the canvas without either, so it is "false" until the context is back and the map is idle again; the 3D path's
 * `data-track3d` goes too, to be set again only by a new paint. The visual capture waits on these before a shot;
 * the app itself does not read them.
 */
export function signalMapDrawn(m: MapLibreMap, container: HTMLElement): void {
  const set = (drawn: boolean) => () => {
    container.dataset.mapDrawn = String(drawn);
  };
  set(false)();
  let lost = false;
  m.on("webglcontextlost", () => {
    lost = true;
    set(false)();
    delete container.dataset.track3d;
  });
  m.on("webglcontextrestored", () => {
    lost = false;
    set(false)();
  });
  m.on("movestart", set(false));
  m.on("dataloading", set(false));
  m.on("idle", () => {
    if (!lost) set(true)();
  });
}

/**
 * Sets `data-<key>` on the map container at the first idle where every group of layers has a rendered feature. Handing
 * data to a source is not enough: MapLibre counts a source that failed to load it as loaded, and still goes idle.
 * A lost WebGL context takes the flag with it: MapLibre rebuilds the sources on restore, so they are checked again.
 * Call it again for new data; the returned function stops waiting.
 */
export function signalRendered(
  m: MapLibreMap,
  container: HTMLElement,
  key: "mapPoints" | "mapTrack",
  layerGroups: string[][],
): () => void {
  const check = () => {
    if (!layerGroups.every((layers) => m.queryRenderedFeatures({ layers }).length > 0)) return;
    container.dataset[key] = "true";
    m.off("idle", check);
  };
  const lose = () => {
    m.off("idle", check);
    delete container.dataset[key];
  };
  const arm = () => {
    lose();
    m.on("idle", check);
  };
  arm();
  m.on("webglcontextlost", lose);
  m.on("webglcontextrestored", arm);
  return () => {
    m.off("idle", check);
    m.off("webglcontextlost", lose);
    m.off("webglcontextrestored", arm);
  };
}
