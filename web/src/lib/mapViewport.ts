// The bbox/zoom pair the Map page asks the server for points with.
export interface Viewport {
  bbox: string;
  zoom: number;
}

// The bounds API Leaflet and MapLibre both expose.
export interface BoundsLike {
  getSouth(): number;
  getNorth(): number;
  getWest(): number;
  getEast(): number;
}

function wrapLon(lon: number): number {
  if (lon === 180) return 180;
  return ((((lon + 180) % 360) + 360) % 360) - 180;
}

export function formatBoundsBBox(bounds: BoundsLike): string {
  const south = Math.max(-90, bounds.getSouth());
  const north = Math.min(90, bounds.getNorth());
  const west = bounds.getWest();
  const east = bounds.getEast();
  const minLon = east - west >= 360 ? -180 : wrapLon(west);
  const maxLon = east - west >= 360 ? 180 : wrapLon(east);
  return `${minLon.toFixed(5)},${south.toFixed(5)},${maxLon.toFixed(5)},${north.toFixed(5)}`;
}
