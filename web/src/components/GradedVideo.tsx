// GradedVideo plays log footage graded with the camera's display LUT. The
// <video> stays the player (native controls, seeking, audio, #t= and the
// transcript seek keep working); a canvas over it shows each frame, graded
// by WebGL2. Without a usable LUT or WebGL2 it is the plain <video>.
import { useEffect, useImperativeHandle, useRef, useState, type Ref, type VideoHTMLAttributes } from "react";
import { api } from "../api/client";
import type { DisplayLut } from "../api/types";
import { parseCube, type CubeLut } from "../lib/cubeLut";
import { createLutGrader, type LutGrader } from "../lib/lutGrader";

export const GRADED_STORAGE_KEY = "branchdam.playback.graded";

function readGraded(): boolean {
  try {
    return localStorage.getItem(GRADED_STORAGE_KEY) !== "0";
  } catch {
    return true;
  }
}

let loggedFallback = false;
function logFallback(reason: unknown) {
  if (loggedFallback) return;
  loggedFallback = true;
  console.debug("GradedVideo: playing the plain video, not graded:", reason);
}

const luts = new Map<string, Promise<CubeLut>>();
// loadLut fetches and parses a LUT once per URL (the URL carries its etag).
function loadLut(lut: DisplayLut): Promise<CubeLut> {
  const url = api.lutUrl(lut);
  let hit = luts.get(url);
  if (!hit) {
    hit = fetch(url, { credentials: "same-origin" })
      .then((r) => {
        if (!r.ok) throw new Error(`LUT request failed: ${r.status}`);
        return r.text();
      })
      .then(parseCube);
    hit.catch(() => luts.delete(url));
    luts.set(url, hit);
  }
  return hit;
}

type Status = "loading" | "ready" | "failed";

// The native controls sit over the bottom of the video, where the canvas
// would cover them.
const CONTROLS_STRIP_PX = 48;

interface GradedVideoProps extends VideoHTMLAttributes<HTMLVideoElement> {
  lut: DisplayLut;
  videoRef?: Ref<HTMLVideoElement>;
  // className sizes the wrapper; videoClassName the <video> in it.
  className?: string;
  videoClassName?: string;
}

export default function GradedVideo({ lut, videoRef, className, videoClassName, children, ...videoProps }: GradedVideoProps) {
  const innerRef = useRef<HTMLVideoElement | null>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const [status, setStatus] = useState<Status>("loading");
  const [graded, setGraded] = useState(readGraded);
  const lutKey = api.lutUrl(lut);

  useImperativeHandle(videoRef, () => innerRef.current as HTMLVideoElement);

  // One grader per LUT; the canvas lives as long as this component does, so a
  // lost context ends in the plain video rather than a second try.
  const [grader, setGrader] = useState<LutGrader | null>(null);
  useEffect(() => {
    let cancelled = false;
    let made: LutGrader | null = null;
    loadLut(lut)
      .then((cube) => {
        if (cancelled) return;
        made = createLutGrader(canvasRef.current!, cube);
        setGrader(made);
        setStatus("ready");
      })
      .catch((err) => {
        if (cancelled) return;
        logFallback(err);
        setStatus("failed");
      });
    return () => {
      cancelled = true;
      made?.dispose();
      setGrader(null);
      setStatus("loading");
    };
    // lutKey stands for lut.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [lutKey]);

  const active = status === "ready" && graded && grader !== null;
  // The canvas stays hidden until a frame has been drawn on it: an undrawn
  // alpha-less WebGL canvas is opaque black and would cover the poster.
  const [drawn, setDrawn] = useState(false);
  useEffect(() => {
    const video = innerRef.current;
    if (!active || !video || !grader) return;
    let stopped = false;
    let handle = 0;
    const withCallback = typeof video.requestVideoFrameCallback === "function";
    const paintOnce = () => {
      if (stopped) return true;
      // HAVE_CURRENT_DATA (2): a frame to upload.
      if (video.readyState < 2) return true;
      try {
        if (grader.draw(video)) setDrawn(true);
      } catch (err) {
        logFallback(err);
        setStatus("failed");
        return false;
      }
      return true;
    };
    const paint = () => {
      if (!paintOnce()) return;
      handle = withCallback ? video.requestVideoFrameCallback(paint) : requestAnimationFrame(paint);
    };
    // A paused video presents no new frame callbacks until it plays; these
    // events cover the first frame and a seek while paused.
    const onFrameReady = () => {
      paintOnce();
    };
    video.addEventListener("loadeddata", onFrameReady);
    video.addEventListener("seeked", onFrameReady);
    paint();
    return () => {
      stopped = true;
      video.removeEventListener("loadeddata", onFrameReady);
      video.removeEventListener("seeked", onFrameReady);
      setDrawn(false);
      if (withCallback) video.cancelVideoFrameCallback(handle);
      else cancelAnimationFrame(handle);
    };
  }, [active, grader]);

  const toggle = (next: boolean) => {
    setGraded(next);
    try {
      localStorage.setItem(GRADED_STORAGE_KEY, next ? "1" : "0");
    } catch {
      // Not remembered; the choice still applies here.
    }
  };

  const controls = Boolean(videoProps.controls);
  return (
    <div className={`relative ${className ?? ""}`} data-testid="graded-video" data-graded={active ? "true" : "false"}>
      <video ref={innerRef} {...videoProps} className={videoClassName}>
        {children}
      </video>
      {status !== "failed" && (
        <canvas
          ref={canvasRef}
          aria-hidden="true"
          data-testid="graded-video-canvas"
          data-drawn={active && drawn ? "true" : "false"}
          className="pointer-events-none absolute inset-0 h-full w-full object-contain"
          style={{
            visibility: active && drawn ? "visible" : "hidden",
            clipPath: controls ? `inset(0 0 ${CONTROLS_STRIP_PX}px 0)` : undefined,
          }}
        />
      )}
      {status === "ready" && (
        <div
          role="group"
          aria-label="Colour"
          data-expanded-control
          className="absolute right-2 top-2 z-[1] inline-flex rounded-md border border-neutral-700 bg-neutral-900/80 p-0.5 text-[11px] backdrop-blur"
        >
          {([false, true] as const).map((value) => (
            <button
              key={String(value)}
              type="button"
              aria-pressed={graded === value}
              onClick={() => toggle(value)}
              className={`rounded px-2 py-0.5 font-medium ${
                graded === value ? "bg-neutral-600 text-neutral-100" : "text-neutral-400 hover:text-neutral-200"
              }`}
            >
              {value ? "Graded" : "Log"}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
