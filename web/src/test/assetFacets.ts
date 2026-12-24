import type { AssetFacets } from "../api/types";

export function mockAssetFacets(overrides: Partial<AssetFacets> = {}): AssetFacets {
  return {
    cameraMakes: [],
    cameraModels: [],
    hasAltitude: false,
    cameraMake: [],
    cameraModel: [],
    person: [],
    location: [],
    label: [],
    rating: [],
    flag: [],
    origin: [],
    device: [],
    fps: [],
    hdr: [],
    colorProfile: [],
    storageLocation: [],
    lifecycleState: [],
    graphStatus: [],
    mediaType: [],
    ...overrides,
  };
}
