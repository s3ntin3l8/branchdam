import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, renameSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";

/**
 * Synthetic media for the demo: rendered landscapes (ffmpeg) with real camera
 * metadata (exiftool), laid out so branchDAM's own resolvers build a version
 * graph from it (internal/graph/resolvers.go, thresholds in engine.go):
 *
 *   camera JPEG next to its RAW (same stem, dir, day, body)   0.90 auto-accepted
 *   graded export carrying the RAW's XMP DocumentID           0.95 auto-accepted
 *   EDL project referencing the RAWs                          1.00 auto-accepted
 *   same-stem copy in another folder                          0.85 review queue
 *   renamed client export matched by serial + capture time    ~0.79 review queue
 *
 * "RAW" files are JPEG data with a camera-raw extension: any file can be a
 * graph root, and branchDAM detects the image format from content. Nothing here
 * is a real photo, person, place or device.
 */

// [top sky, horizon, sun, near hills, far hills] as RGB.
const PALETTES = {
  alpine: [[60, 110, 170], [200, 225, 240], [255, 255, 235], [70, 90, 110], [40, 55, 70]],
  ocean: [[10, 40, 70], [120, 190, 210], [255, 248, 220], [25, 70, 90], [10, 35, 50]],
  desert: [[90, 60, 110], [250, 170, 110], [255, 235, 190], [150, 80, 60], [90, 45, 40]],
  dusk: [[24, 30, 66], [255, 140, 90], [255, 226, 170], [70, 40, 70], [30, 18, 40]],
};

export const SHOOTS = [
  { slug: "dolomites", title: "Dolomites", palette: "alpine", date: "2026:09:14", first: 1101, frames: 6, body: 0, keywords: ["mountains", "hiking trail"], gps: { lat: 46.5405, lon: 12.1357, alt: 2312 } },
  { slug: "lisbon-coast", title: "Lisbon coast", palette: "ocean", date: "2026:08:02", first: 1201, frames: 5, body: 1, keywords: ["coast", "lighthouse"], gps: { lat: 38.7223, lon: -9.1393 } },
  { slug: "atacama", title: "Atacama", palette: "desert", date: "2026:07:19", first: 1301, frames: 5, body: 0, keywords: ["desert", "night sky"] },
  { slug: "midsummer", title: "Midsummer", palette: "dusk", date: "2026:06:28", first: 1401, frames: 6, body: 1, keywords: ["sunset", "festival"] },
];

// Shoots shifted back by seedIngestBatches (instance.mjs) so the demo has two
// distinct ingest bursts while dolomites stays in the newest batch.
export const OLDER_SHOOT_SLUGS = ["lisbon-coast", "atacama", "midsummer"];

// The original the demo trashes after the scan (instance.mjs): a leaf, with no camera JPEG,
// export, review copy, project reference, GPS, face or smart-search seed (media.test.mjs).
export const DEMO_TRASHED_FILE = "DSC01305.ARW";

// Edit state a desktop photo catalog (Luminar Neo) reports, seeded after the scan (instance.mjs)
// so asset-detail shows "Edited in Luminar Neo" and "Edited, not exported" lists two photos. The
// first original has a graded export (frame index < 2); the other two are leaves (frame index >= 4:
// no camera JPEG, export, review copy or client copy), so nothing links to them as an export.
export const DEMO_CATALOG_EDITS = [
  { file: "DSC01101.ARW", editedAt: Date.UTC(2026, 11, 19, 12) / 1000, tools: ["DefaultEffectsRAW", "AIEnhanceAdjustmentLayer", "AIStructureEffect", "DenoiseAIRaw"] },
  { file: "DSC01105.ARW", editedAt: Date.UTC(2026, 11, 11, 12) / 1000, tools: ["DefaultEffects", "LandscapeEnhancerAdjustmentLayer", "WaterAIEffect"] },
  { file: "DSC01106.ARW", editedAt: Date.UTC(2026, 10, 29, 12) / 1000, tools: ["DefaultEffectsRAW", "FaceEnhancer_vn0_EffectNew", "ColorEnhancerAdjustmentLayer", "SkyEnhancerAdjustmentLayer"] },
];

const BODIES = [
  { make: "SONY", model: "ILCE-7RM5", serial: "4521337", lens: "FE 24-70mm F2.8 GM II", ext: "ARW" },
  { make: "FUJIFILM", model: "X-T5", serial: "2KQ04117", lens: "XF16-55mmF2.8 R LM WR", ext: "RAF" },
];

function landscape(file, palette, seed, grade = "", size = "1200x800") {
  const [top, bot, sun, h1, h2] = PALETTES[palette];
  const sx = 0.25 + 0.5 * ((seed * 0.37) % 1);
  const sy = 0.34 + 0.14 * ((seed * 0.53) % 1);
  const p = seed * 1.7;
  const channel = (c) => {
    const sky = `(${top[c]}+(${bot[c]}-${top[c]})*min(Y/(H*0.68),1))`;
    const near = `gt(Y,H*(0.60+0.07*sin(2*PI*X/W*1.6+${p})+0.025*sin(2*PI*X/W*5.1+${p * 2})))`;
    const far = `gt(Y,H*(0.74+0.05*sin(2*PI*X/W*2.4+${p + 1.3})+0.02*sin(2*PI*X/W*7.0+${p})))`;
    const disc = `lt(hypot(X-W*${sx},Y-H*${sy}),H*0.06)`;
    const glow = `(${sun[c]}-${sky})*0.35*exp(-hypot(X-W*${sx},Y-H*${sy})/(H*0.18))`;
    return `if(${far},${h2[c]}+8*Y/H,if(${near},${h1[c]}+14*Y/H,if(${disc},${sun[c]},${sky}+${glow})))`;
  };
  const filters = [`geq=r='${channel(0)}':g='${channel(1)}':b='${channel(2)}'`, "noise=alls=3:allf=t"];
  if (grade) filters.push(grade);
  execFileSync("ffmpeg", [
    "-loglevel", "error", "-y", "-f", "lavfi", "-i", `color=s=${size}:c=black`,
    "-vf", filters.join(","), "-frames:v", "1", "-q:v", "4", file,
  ]);
}

// An array value writes a list tag (one -TAG=item per item).
function exif(file, tags) {
  const args = Object.entries(tags).flatMap(([k, v]) => (Array.isArray(v) ? v : [v]).map((item) => `-${k}=${item}`));
  execFileSync("exiftool", ["-q", "-overwrite_original", ...args, file]);
}

const pad = (n) => String(n).padStart(2, "0");

// A timelapse and a panorama in DJI card folders, which branchDAM groups into one card each. They sit in
// the last location the demo scans, in a folder that sorts after the shoots, so they are the newest assets
// and no other node's insert order changes. No camera, GPS or shared stem, like the grid shapes above.
export const FRAME_SETS_DIR = "zz-framesets";
export const FRAME_SETS = [
  { folder: "001_0023", prefix: "PANO", frames: 5, palette: "ocean" },
  { folder: "001_0189", prefix: "TIMELAPSE", frames: 12, palette: "dusk" },
];

function generateFrameSets(root) {
  for (const set of FRAME_SETS) {
    const dir = path.join(root, set.folder);
    mkdirSync(dir, { recursive: true });
    for (let i = 0; i < set.frames; i++) {
      const file = path.join(dir, `${set.prefix}_${String(i + 1).padStart(4, "0")}.JPG`);
      // A panorama turns, so each frame is another view; a timelapse holds one view while the light changes.
      const pano = set.prefix === "PANO";
      const grade = pano ? "" : `eq=brightness=${((i - set.frames / 2) * 0.025).toFixed(3)}`;
      landscape(file, set.palette, pano ? 1600 + i : 1700, grade, "480x320");
      exif(file, { "EXIF:DateTimeOriginal": `2026:09:20 18:${pad(i)}:00` });
    }
  }
}

/** Writes the whole dataset under the given storage roots; returns a summary. */
export function generateMedia(roots) {
  const counts = { raw: 0, cameraJpeg: 0, export: 0, review: 0, project: 0, proxy: 0 };
  for (const shoot of SHOOTS) {
    const body = BODIES[shoot.body];
    const year = shoot.date.slice(0, 4);
    const rawDir = path.join(roots.archive, year, shoot.slug);
    const exportDir = path.join(roots.exports, shoot.slug);
    mkdirSync(rawDir, { recursive: true });
    mkdirSync(exportDir, { recursive: true });
    const raws = [];

    for (let i = 0; i < shoot.frames; i++) {
      const stem = `DSC0${shoot.first + i}`;
      const seed = shoot.first + i;
      const time = `${shoot.date} ${pad(17 + Math.floor(i / 3))}:${pad((i * 7) % 60)}:${pad((i * 13) % 60)}`;
      const camera = {
        "EXIF:Make": body.make,
        "EXIF:Model": body.model,
        "EXIF:SerialNumber": body.serial,
        "EXIF:LensModel": body.lens,
        "EXIF:DateTimeOriginal": time,
        "EXIF:ISO": 100 + 100 * (i % 3),
        "EXIF:FNumber": [2.8, 4, 5.6, 8][i % 4],
        "EXIF:ExposureTime": ["1/250", "1/500", "1/125", "1/60"][i % 4],
        ...(shoot.gps
          ? {
              "EXIF:GPSLatitude": Math.abs(shoot.gps.lat),
              "EXIF:GPSLatitudeRef": shoot.gps.lat >= 0 ? "N" : "S",
              "EXIF:GPSLongitude": Math.abs(shoot.gps.lon),
              "EXIF:GPSLongitudeRef": shoot.gps.lon >= 0 ? "E" : "W",
              // Only the shoot's first frame states a height, so one asset (DSC01101.ARW,
              // the asset-detail scene) shows the altitude line and every other scene is unchanged.
              ...(i === 0 && shoot.gps.alt != null
                ? { "EXIF:GPSAltitude": Math.abs(shoot.gps.alt), "EXIF:GPSAltitudeRef#": shoot.gps.alt >= 0 ? 0 : 1 }
                : {}),
            }
          : {}),
      };
      const documentId = `xmp.did:demo-${shoot.slug}-${i + 1}`;

      // The original. Written as .jpg so exiftool knows the format, then renamed.
      const work = path.join(rawDir, `${stem}.jpg`);
      landscape(work, shoot.palette, seed);
      // The originals carry what a culling pass in Lightroom/Bridge leaves
      // behind: a star rating, a colour label on the pick, and keywords.
      exif(work, {
        ...camera,
        "XMP-xmpMM:DocumentID": documentId,
        "XMP-xmp:Rating": (seed % 5) + 1,
        ...(i === 0 ? { "XMP-xmp:Label": "Red" } : {}),
        "XMP-dc:Subject": shoot.keywords,
      });
      const raw = path.join(rawDir, `${stem}.${body.ext}`);
      renameSync(work, raw);
      raws.push(`${stem}.${body.ext}`);
      counts.raw++;
      if (`${stem}.${body.ext}` === DEMO_TRASHED_FILE) {
        // Companion .xmp sidecar whose parent is trashed after the scan (instance.mjs restores the
        // sidecar alone), so the asset list has an orphaned companion to flag without adding a map pin.
        writeFileSync(
          path.join(rawDir, `${stem}.${body.ext}.xmp`),
          `<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#"><rdf:Description rdf:about="" xmlns:xmp="http://ns.adobe.com/xap/1.0/"><xmp:Rating>4</xmp:Rating></rdf:Description></rdf:RDF></x:xmpmeta>\n`,
        );
      }

      // Camera JPEG beside it: same stem, folder, day and body (0.90).
      if (i < 3) {
        const jpeg = path.join(rawDir, `${stem}.JPG`);
        landscape(jpeg, shoot.palette, seed);
        exif(jpeg, camera);
        counts.cameraJpeg++;
      }
      // Graded export that knows its original by XMP DocumentID (0.95).
      if (i < 2) {
        const graded = path.join(exportDir, `${stem}_edit.jpg`);
        landscape(graded, shoot.palette, seed, "eq=contrast=1.12:saturation=1.25:gamma=0.95");
        exif(graded, { ...camera, "XMP-xmpMM:OriginalDocumentID": documentId });
        counts.export++;
      }
      // Same-stem web copy in a different folder: plausible but unproven (0.85).
      if (i === 2) {
        const web = path.join(roots.exports, "web", `${stem}.jpg`);
        mkdirSync(path.dirname(web), { recursive: true });
        landscape(web, shoot.palette, seed, "scale=800:-1");
        exif(web, { "EXIF:Model": body.model, "EXIF:DateTimeOriginal": time });
        counts.review++;
      }
      // A phone snapshot without GPS taken between two located frames of the Dolomites shoot
      // (17:07:13 and 17:14:26): the geotag pass proposes a point between them ("Estimated
      // between"), where the other GPS-less files share their frame's exact time and get a nearest one.
      if (shoot.slug === "dolomites" && i === 1) {
        const phone = path.join(roots.exports, "phone", "IMG_2041.jpg");
        mkdirSync(path.dirname(phone), { recursive: true });
        landscape(phone, shoot.palette, seed + 50, "scale=800:-1");
        // The explicit offset pins the instant: without it the capture zone is inferred from
        // geotagged neighbours, which depends on scan order and can land on UTC, two hours
        // from the frames the estimate needs.
        exif(phone, { "EXIF:Model": "Pixel 8", "EXIF:DateTimeOriginal": `${shoot.date} 17:10:00`, "EXIF:OffsetTimeOriginal": "+02:00" });
        counts.review++;
      }
      // Renamed client delivery: only the body's serial and the capture time
      // connect it to the original (~0.79).
      if (i === 3) {
        const client = path.join(roots.exports, "client", `${shoot.slug}-hero.jpg`);
        mkdirSync(path.dirname(client), { recursive: true });
        landscape(client, shoot.palette, seed);
        exif(client, camera);
        counts.review++;
      }
    }

    // An edit decision list referencing the first frames (1.00), plus a short
    // proxy clip of the lead frame.
    const projectDir = path.join(roots.projects, shoot.slug);
    mkdirSync(projectDir, { recursive: true });
    const edl = [`TITLE: ${shoot.title.toUpperCase()} SELECTS`, "FCM: NON-DROP FRAME", ""];
    raws.slice(0, 3).forEach((name, n) => {
      const tc = `00:00:${pad(n * 4)}:00 00:00:${pad(n * 4 + 4)}:00`;
      edl.push(`${String(n + 1).padStart(3, "0")}  AX       V     C        ${tc} 01:00:${pad(n * 4)}:00 01:00:${pad(n * 4 + 4)}:00`);
      edl.push(`* FROM CLIP NAME: ${name}`, `* SOURCE FILE: ${name}`, "");
    });
    writeFileSync(path.join(projectDir, `${shoot.slug}-selects.edl`), `${edl.join("\n")}\n`);
    counts.project++;

    const lead = raws[0].replace(/\.\w+$/, "");
    const still = path.join(projectDir, ".proxy-frame.jpg");
    copyFileSync(path.join(rawDir, raws[0]), still);
    execFileSync("ffmpeg", [
      "-loglevel", "error", "-y", "-loop", "1", "-t", "3", "-i", still,
      "-vf", "scale=640:-2,format=yuv420p", "-c:v", "libx264", "-r", "24",
      path.join(projectDir, `${lead}_proxy.mp4`),
    ]);
    rmSync(still, { force: true });
    counts.proxy++;
  }

  // Shapes the justified grid has to cope with: a portrait photo, a panorama wider than 3:1 and a 16:9
  // video. No camera metadata, GPS or shared stem, so none of them joins a version graph or the map.
  const socialDir = path.join(roots.exports, "social");
  mkdirSync(socialDir, { recursive: true });
  landscape(path.join(socialDir, "ridge-portrait.jpg"), "dusk", 1501, "", "800x1200");
  landscape(path.join(socialDir, "valley-panorama.jpg"), "alpine", 1502, "", "2400x600");
  const trailStill = path.join(socialDir, ".trail-frame.jpg");
  landscape(trailStill, "desert", 1503, "", "1280x720");
  execFileSync("ffmpeg", [
    "-loglevel", "error", "-y", "-loop", "1", "-t", "4", "-i", trailStill,
    "-vf", "format=yuv420p", "-c:v", "libx264", "-r", "24",
    path.join(socialDir, "trailhead-walkthrough.mp4"),
  ]);
  rmSync(trailStill, { force: true });

  generateFrameSets(path.join(roots.projects, FRAME_SETS_DIR));

  // A DJI drone clip + .srt flight telemetry sidecar at an isolated coordinate
  // so it renders as a single-asset marker on /map and carries a full flight track.
  const djiDir = path.join(roots.archive, "2026", "dolomites");
  const djiStill = path.join(djiDir, ".dji-frame.jpg");
  landscape(djiStill, "alpine", 1099);
  execFileSync("ffmpeg", [
    "-loglevel", "error", "-y", "-loop", "1", "-t", "5", "-i", djiStill,
    "-vf", "scale=640:-2,format=yuv420p", "-c:v", "libx264", "-r", "24",
    path.join(djiDir, "DJI_0001.mp4"),
  ]);
  rmSync(djiStill, { force: true });
  writeFileSync(
    path.join(djiDir, "DJI_0001.srt"),
    [
      "1\n00:00:00,000 --> 00:00:01,000\n[iso: 100] [shutter: 1/500.0] [fnum: 2.8] [latitude: 64.146600] [longitude: -21.942600] [rel_alt: 18.000 abs_alt: 45.000]",
      "2\n00:00:01,000 --> 00:00:02,000\n[iso: 100] [shutter: 1/500.0] [fnum: 2.8] [latitude: 64.146900] [longitude: -21.942000] [rel_alt: 28.500 abs_alt: 55.500]",
      "3\n00:00:02,000 --> 00:00:03,000\n[iso: 100] [shutter: 1/500.0] [fnum: 2.8] [latitude: 64.147200] [longitude: -21.941400] [rel_alt: 42.000 abs_alt: 69.000]",
      "4\n00:00:03,000 --> 00:00:04,000\n[iso: 100] [shutter: 1/500.0] [fnum: 2.8] [latitude: 64.147500] [longitude: -21.940800] [rel_alt: 36.000 abs_alt: 63.000]",
      "5\n00:00:04,000 --> 00:00:05,000\n[iso: 100] [shutter: 1/500.0] [fnum: 2.8] [latitude: 64.147800] [longitude: -21.940200] [rel_alt: 22.000 abs_alt: 49.000]",
    ].join("\n\n") + "\n",
  );
  return counts;
}
