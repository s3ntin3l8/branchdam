import type { Asset, AssetGroup } from "../api/types";

// What the grids know about version stacks: which roots are open, which
// versions are loaded under them, and how to toggle one.
export interface StackView {
  // Roots whose versions are shown (or being loaded).
  open: ReadonlySet<number>;
  // A loaded version's root.
  versionOf: ReadonlyMap<number, number>;
  loading: ReadonlySet<number>;
  failed: ReadonlySet<number>;
  onToggle: (rootId: number) => void;
}

// spliceVersions puts each open root's loaded versions right after it. A
// version the list holds as a row itself stays where the list put it.
export function spliceVersions(assets: readonly Asset[], versions: ReadonlyMap<number, Asset[]>): Asset[] {
  if (versions.size === 0) return assets as Asset[];
  const listed = new Set(assets.map((a) => a.id));
  return assets.flatMap((a) => {
    const under = versions.get(a.id)?.filter((v) => !listed.has(v.id));
    return under && under.length > 0 ? [a, ...under] : [a];
  });
}

export interface FoldedSections {
  groups: AssetGroup[];
  assets: Map<number, Asset>;
  // The position a folded one has in the list the server answered.
  serverPosition: (position: number) => number;
  // The group as the server sent it.
  original: (key: string) => AssetGroup | undefined;
}

// foldVersionsIntoSections is spliceVersions for the sectioned grid, which
// places tiles by position: every group after an open stack moves down by the
// versions inserted before it, and its count grows by those inside it.
export function foldVersionsIntoSections(
  groups: readonly AssetGroup[],
  assets: ReadonlyMap<number, Asset>,
  versions: ReadonlyMap<number, Asset[]>,
): FoldedSections {
  const folded: AssetGroup[] = [];
  const placed = new Map<number, Asset>();
  // Positions (in the folded list) taken by an inserted version, ascending.
  const inserted: number[] = [];
  let shift = 0;
  for (const group of groups) {
    const listed = new Set<number>();
    for (let i = 0; i < group.count; i++) {
      const a = assets.get(group.offset + i);
      if (a) listed.add(a.id);
    }
    let added = 0;
    for (let i = 0; i < group.count; i++) {
      const a = assets.get(group.offset + i);
      const at = group.offset + i + shift + added;
      if (a) placed.set(at, a);
      const under = a && versions.get(a.id)?.filter((v) => !listed.has(v.id));
      if (!under) continue;
      for (const v of under) {
        added++;
        const position = group.offset + i + shift + added;
        placed.set(position, v);
        inserted.push(position);
      }
    }
    folded.push(added === 0 && shift === 0 ? group : { ...group, offset: group.offset + shift, count: group.count + added });
    shift += added;
  }
  const before = (position: number) => {
    let low = 0;
    let high = inserted.length;
    while (low < high) {
      const mid = (low + high) >> 1;
      if (inserted[mid] <= position) low = mid + 1;
      else high = mid;
    }
    return low;
  };
  const byKey = new Map(groups.map((g) => [g.key, g]));
  return {
    groups: folded,
    assets: placed,
    // An inserted version answers with its root.
    serverPosition: (position) => position - before(position),
    original: (key) => byKey.get(key),
  };
}
