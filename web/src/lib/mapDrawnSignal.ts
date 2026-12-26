import type { Map as MapLibreMap } from "maplibre-gl";

/**
 * Keeps `data-map-drawn` on the map container: "true" once MapLibre is idle (every tile loaded, the camera still and
 * the last frame painted), "false" from the moment it has something new to load or move. The visual capture waits
 * on it before a shot; the app itself does not read it.
 */
export function signalMapDrawn(m: MapLibreMap, container: HTMLElement): void {
  const set = (drawn: boolean) => () => {
    container.dataset.mapDrawn = String(drawn);
  };
  set(false)();
  m.on("movestart", set(false));
  m.on("dataloading", set(false));
  m.on("idle", set(true));
}
