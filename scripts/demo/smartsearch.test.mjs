import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { after, before, describe, it } from "node:test";
import {
  CLIP_DIM,
  DEMO_CLIP_FRAMES,
  DEMO_CLIP_SAMPLING,
  DEMO_CLIP_VERSION,
  DEMO_QUALITY_VERSION,
  DEMO_QUERIES,
  encodeVec,
  frameVector,
  imageVector,
  predict,
  startMlStub,
  textVector,
} from "./smartsearch.mjs";

const dot = (a, b) => a.reduce((sum, x, i) => sum + x * b[i], 0);
const norm = (v) => Math.sqrt(dot(v, v));
// smartSearch.minScorePercent's default (internal/config).
const MIN_SCORE = 0.18;

describe("demo smart search vectors", () => {
  it("are seeded with the server's current embed and quality versions", () => {
    const goConst = (file, name) => {
      const source = readFileSync(new URL(`../../${file}`, import.meta.url), "utf8");
      const value = source.match(new RegExp(`^\\s*(?:const\\s+)?${name}\\s*=\\s*"([^"]*)"`, "m"))?.[1];
      assert.ok(value !== undefined, `constant ${name} not found in ${file}`);
      return value;
    };
    assert.equal(DEMO_CLIP_VERSION, goConst("internal/smartsearch/worker.go", "EmbedVersion"));
    assert.equal(DEMO_QUALITY_VERSION, goConst("internal/quality/quality.go", "Version"));
  });

  it("are seeded with the server's default frame sampling", () => {
    const source = readFileSync(new URL("../../internal/config/config.go", import.meta.url), "utf8");
    const block = source.match(/SmartSearch: SmartSearch\{([\s\S]*?)\n\t\t\},/)?.[1] ?? "";
    const interval = block.match(/FrameIntervalSec:\s*(\d+)/)?.[1];
    const cap = block.match(/MaxFramesPerClip:\s*(\d+)/)?.[1];
    assert.ok(interval && cap, "smartSearch sampling defaults not found in config.go");
    assert.equal(DEMO_CLIP_SAMPLING, `${interval}:${cap}`);
  });

  it("are unit length and CLIP_DIM wide", () => {
    for (const { frames } of DEMO_CLIP_FRAMES)
      for (const frame of frames) {
        const v = frameVector(frame);
        assert.equal(v.length, CLIP_DIM);
        assert.ok(Math.abs(norm(v) - 1) < 1e-6);
      }
    for (const v of [textVector("sunset"), textVector("anything"), imageVector()]) {
      assert.equal(v.length, CLIP_DIM);
      assert.ok(Math.abs(norm(v) - 1) < 1e-6);
    }
  });

  it("score a seeded frame by exactly its seeded similarity", () => {
    const frame = DEMO_CLIP_FRAMES.find((f) => f.file === "DSC01103.ARW").frames[0];
    assert.ok(Math.abs(dot(frameVector(frame), textVector("mountains")) - 0.24) < 1e-6);
    assert.ok(Math.abs(dot(frameVector(frame), textVector(" Sunset ")) - 0.19) < 1e-6);
  });

  it("let every demo phrase match something, and unknown phrases and unseeded images nothing", () => {
    for (const phrase of Object.keys(DEMO_QUERIES)) {
      const q = textVector(phrase);
      const best = Math.max(...DEMO_CLIP_FRAMES.flatMap((f) => f.frames.map((fr) => dot(frameVector(fr), q))));
      assert.ok(best >= MIN_SCORE, `${phrase} matches nothing`);
      assert.ok(Math.abs(dot(imageVector(), q)) < 1e-9, `${phrase} matches an unseeded image`);
    }
    const unknown = textVector("a red car on a bridge");
    for (const { frames } of DEMO_CLIP_FRAMES)
      for (const frame of frames) assert.ok(dot(frameVector(frame), unknown) < MIN_SCORE);
  });

  it("encode as little-endian float32 (internal/smartsearch.EncodeVec)", () => {
    const buf = encodeVec(new Float32Array([1, -0.5]));
    assert.equal(buf.length, 8);
    assert.equal(buf.readFloatLE(0), 1);
    assert.equal(buf.readFloatLE(4), -0.5);
  });

  it("give each seeded video a best frame other than its first", () => {
    for (const { file, frames } of DEMO_CLIP_FRAMES.filter((f) => f.file.endsWith(".mp4"))) {
      assert.ok(frames.length > 1, file);
      const q = textVector(Object.keys(DEMO_QUERIES).find((p) => dot(frameVector(frames[0]), textVector(p)) > 0));
      const best = frames.reduce((a, b) => (dot(frameVector(b), q) > dot(frameVector(a), q) ? b : a));
      assert.ok(best.ms > 0, file);
    }
  });
});

const form = (entries, extra) => {
  const fd = new FormData();
  fd.set("entries", JSON.stringify(entries));
  for (const [k, v] of Object.entries(extra)) fd.set(k, v);
  return new Request("http://127.0.0.1/predict", { method: "POST", body: fd });
};

describe("demo ML stub /predict", () => {
  it("answers a text query with its canned vector", async () => {
    const { status, body } = await predict(form({ clip: { textual: { modelName: "m" } } }, { text: "Mountains" }));
    assert.equal(status, 200);
    assert.deepEqual(JSON.parse(body.clip), Array.from(textVector("mountains")));
  });

  it("answers an image with the background vector", async () => {
    const image = new Blob([Buffer.from([0xff, 0xd8, 0xff])], { type: "image/jpeg" });
    const { status, body } = await predict(form({ clip: { visual: { modelName: "m" } } }, { image }));
    assert.equal(status, 200);
    assert.deepEqual(JSON.parse(body.clip), Array.from(imageVector()));
  });

  it("refuses anything but CLIP", async () => {
    const { status } = await predict(form({ "facial-recognition": {} }, {}));
    assert.equal(status, 422);
  });
});

describe("demo ML stub server", () => {
  let stub;
  before(async () => {
    stub = await startMlStub(0);
  });
  after(async () => stub.close());

  it("answers /ping and /predict over HTTP", async () => {
    const ping = await fetch(`${stub.url}/ping`);
    assert.equal(await ping.text(), "pong");
    const fd = new FormData();
    fd.set("entries", JSON.stringify({ clip: { textual: { modelName: "m" } } }));
    fd.set("text", "sunset");
    const res = await fetch(`${stub.url}/predict`, { method: "POST", body: fd });
    assert.equal(res.status, 200);
    assert.deepEqual(JSON.parse((await res.json()).clip), Array.from(textVector("sunset")));
  });
});
