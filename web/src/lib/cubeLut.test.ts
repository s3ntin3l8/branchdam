import { describe, expect, it } from "vitest";
import { parseCube } from "./cubeLut";

// A size-2 cube whose output is distinguishable per entry: red varies fastest.
const rows = [
  [0, 0, 0], [1, 0, 0], [0, 1, 0], [1, 1, 0],
  [0, 0, 1], [1, 0, 1], [0, 1, 1], [1, 1, 1],
].map((r) => r.join(" "));

describe("parseCube", () => {
  it("reads the size, the default domain and RGBA texels", () => {
    const lut = parseCube(["# comment", 'TITLE "x"', "LUT_3D_SIZE 2", ...rows, ""].join("\n"));
    expect(lut.size).toBe(2);
    expect(lut.domainMin).toEqual([0, 0, 0]);
    expect(lut.domainMax).toEqual([1, 1, 1]);
    expect(lut.data).toHaveLength(2 * 2 * 2 * 4);
    expect(lut.data[3]).toBe(1);
  });

  it("keeps the file's order: red fastest, then green, then blue", () => {
    const lut = parseCube(["LUT_3D_SIZE 2", ...rows].join("\r\n"));
    const texel = (r: number, g: number, b: number) => {
      const at = (r + g * 2 + b * 4) * 4;
      return Array.from(lut.data.slice(at, at + 3));
    };
    expect(texel(1, 0, 0)).toEqual([1, 0, 0]);
    expect(texel(0, 1, 0)).toEqual([0, 1, 0]);
    expect(texel(0, 0, 1)).toEqual([0, 0, 1]);
    expect(texel(1, 1, 1)).toEqual([1, 1, 1]);
  });

  it("reads DOMAIN_MIN and DOMAIN_MAX", () => {
    const lut = parseCube(["DOMAIN_MIN 0.1 0.2 0.3", "DOMAIN_MAX 2 3 4", "LUT_3D_SIZE 2", ...rows].join("\n"));
    expect(lut.domainMin).toEqual([0.1, 0.2, 0.3]);
    expect(lut.domainMax).toEqual([2, 3, 4]);
  });

  it.each([
    ["no size", rows.join("\n")],
    ["too few rows", ["LUT_3D_SIZE 2", ...rows.slice(1)].join("\n")],
    ["too many rows", ["LUT_3D_SIZE 2", ...rows, "0 0 0"].join("\n")],
    ["a 1D LUT", "LUT_1D_SIZE 4\n0 0 0"],
    ["a size out of range", ["LUT_3D_SIZE 1", "0 0 0"].join("\n")],
    ["a non-numeric row", ["LUT_3D_SIZE 2", "a b c", ...rows.slice(1)].join("\n")],
    ["an empty domain", ["DOMAIN_MIN 1 1 1", "DOMAIN_MAX 1 1 1", "LUT_3D_SIZE 2", ...rows].join("\n")],
  ])("rejects %s", (_, text) => {
    expect(() => parseCube(text)).toThrow();
  });
});
