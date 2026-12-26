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
