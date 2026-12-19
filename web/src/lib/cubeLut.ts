// Parser for the Adobe .cube 3D LUT the server serves (GET /api/v1/luts/...).
// The server validated the file on upload; this parser is strict anyway, since
// a failed parse only means the plain video plays.

export interface CubeLut {
  // size is LUT_3D_SIZE: the cube has size^3 entries.
  size: number;
  domainMin: [number, number, number];
  domainMax: [number, number, number];
  // data holds size^3 RGBA texels (alpha 1), red varying fastest, then green,
  // then blue: the order of the file, and of a TEXTURE_3D's x, y, z.
  data: Float32Array;
}

const MAX_SIZE = 65;

function triple(parts: string[], what: string): [number, number, number] {
  if (parts.length !== 3) throw new Error(`${what} needs three numbers`);
  const v = parts.map(Number);
  if (v.some((n) => !Number.isFinite(n))) throw new Error(`${what} is not numeric`);
  return [v[0], v[1], v[2]];
}

export function parseCube(text: string): CubeLut {
  let size = 0;
  let domainMin: [number, number, number] = [0, 0, 0];
  let domainMax: [number, number, number] = [1, 1, 1];
  let data: Float32Array | null = null;
  let rows = 0;

  for (const raw of text.split(/\r?\n/)) {
    const line = raw.trim();
    if (line === "" || line.startsWith("#")) continue;
    const parts = line.split(/\s+/);
    const keyword = parts[0];
    if (/^[A-Za-z_]/.test(keyword)) {
      switch (keyword) {
        case "LUT_3D_SIZE": {
          size = Number(parts[1]);
          if (!Number.isInteger(size) || size < 2 || size > MAX_SIZE) throw new Error("bad LUT_3D_SIZE");
          data = new Float32Array(size * size * size * 4);
          break;
        }
        case "LUT_1D_SIZE":
          throw new Error("1D LUTs are not supported");
        case "DOMAIN_MIN":
          domainMin = triple(parts.slice(1), "DOMAIN_MIN");
          break;
        case "DOMAIN_MAX":
          domainMax = triple(parts.slice(1), "DOMAIN_MAX");
          break;
        default:
          // TITLE and any other keyword carry nothing the grade needs.
          break;
      }
      continue;
    }
    if (!data) throw new Error("LUT data before LUT_3D_SIZE");
    if (rows >= size * size * size) throw new Error("too many LUT rows");
    const [r, g, b] = triple(parts, "LUT row");
    const at = rows * 4;
    data[at] = r;
    data[at + 1] = g;
    data[at + 2] = b;
    data[at + 3] = 1;
    rows++;
  }
  if (!data) throw new Error("missing LUT_3D_SIZE");
  if (rows !== size * size * size) throw new Error(`expected ${size * size * size} rows, got ${rows}`);
  for (let i = 0; i < 3; i++) {
    if (!(domainMax[i] > domainMin[i])) throw new Error("empty LUT domain");
  }
  return { size, domainMin, domainMax, data };
}
