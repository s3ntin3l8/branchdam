import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import GradedVideo, { GRADED_STORAGE_KEY } from "./GradedVideo";
import type { DisplayLut } from "../api/types";

const CUBE = [
  "LUT_3D_SIZE 2",
  "0 0 0", "1 0 0", "0 1 0", "1 1 0", "0 0 1", "1 0 1", "0 1 1", "1 1 1",
].join("\n");

const lut: DisplayLut = { profile: "dlog_m", camera: "Osmo Pocket 3", etag: "abc" };

// A WebGL2 context whose every method is a spy and whose constants are
// distinct numbers.
function mockGl() {
  const calls: Record<string, ReturnType<typeof vi.fn>> = {};
  const gl = new Proxy({} as Record<string, unknown>, {
    get(target, prop: string) {
      if (prop in target) return target[prop];
      if (/^[A-Z0-9_]+$/.test(prop)) return prop;
      return (calls[prop] ??= vi.fn((...args: unknown[]) => {
        if (prop === "getError") return "NO_ERROR";
        if (prop === "getShaderParameter" || prop === "getProgramParameter") return true;
        if (prop.startsWith("create")) return {};
        return args.length ? undefined : undefined;
      }));
    },
  });
  return { gl, calls };
}

let contexts: ReturnType<typeof mockGl>;
let uniq = 0;

function stubFetch(body: string | Error = CUBE) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => {
      if (body instanceof Error) throw body;
      return new Response(body, { status: 200 });
    }),
  );
}

function uniqueLut(): DisplayLut {
  // The parsed LUT is memoised per URL; a fresh etag keeps tests apart.
  return { ...lut, etag: `etag-${uniq++}` };
}

beforeEach(() => {
  localStorage.clear();
  contexts = mockGl();
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
    (() => contexts.gl) as unknown as HTMLCanvasElement["getContext"],
  );
  vi.spyOn(console, "debug").mockImplementation(() => {});
  // jsdom has no video frame callbacks; the component falls back to rAF.
  vi.stubGlobal("requestAnimationFrame", vi.fn(() => 1));
  vi.stubGlobal("cancelAnimationFrame", vi.fn());
  stubFetch();
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("GradedVideo", () => {
  it("uploads the LUT as a 3D texture and shows the grade by default", async () => {
    render(
      <GradedVideo lut={uniqueLut()} controls data-testid="player">
        <source src="/v.mp4" type="video/mp4" />
      </GradedVideo>,
    );
    await waitFor(() => expect(screen.getByTestId("graded-video")).toHaveAttribute("data-graded", "true"));

    const url = vi.mocked(fetch).mock.calls[0][0] as string;
    expect(url).toMatch(/^\/api\/v1\/luts\/dlog_m\?camera=Osmo\+Pocket\+3&v=etag-/);
    expect(contexts.calls.texImage3D).toHaveBeenCalledTimes(1);
    const args = contexts.calls.texImage3D.mock.calls[0];
    expect(args.slice(0, 1)).toEqual(["TEXTURE_3D"]);
    expect(args.slice(3, 6)).toEqual([2, 2, 2]);
    expect((args[9] as Float32Array).length).toBe(2 * 2 * 2 * 4);
    expect(contexts.calls.texParameteri).toHaveBeenCalledWith("TEXTURE_3D", "TEXTURE_MIN_FILTER", "LINEAR");
    expect(screen.getByTestId("player")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Graded" })).toHaveAttribute("aria-pressed", "true");
  });

  it("toggles back to log and remembers the choice", async () => {
    const user = userEvent.setup();
    const { unmount } = render(<GradedVideo lut={uniqueLut()} controls />);
    await waitFor(() => expect(screen.getByRole("button", { name: "Log" })).toBeInTheDocument());

    await user.click(screen.getByRole("button", { name: "Log" }));
    expect(screen.getByTestId("graded-video")).toHaveAttribute("data-graded", "false");
    expect(screen.getByTestId("graded-video-canvas")).toHaveStyle({ visibility: "hidden" });
    expect(localStorage.getItem(GRADED_STORAGE_KEY)).toBe("0");
    unmount();

    render(<GradedVideo lut={uniqueLut()} controls />);
    await waitFor(() => expect(screen.getByRole("button", { name: "Log" })).toBeInTheDocument());
    expect(screen.getByTestId("graded-video")).toHaveAttribute("data-graded", "false");

    await user.click(screen.getByRole("button", { name: "Graded" }));
    expect(screen.getByTestId("graded-video")).toHaveAttribute("data-graded", "true");
    expect(localStorage.getItem(GRADED_STORAGE_KEY)).toBe("1");
  });

  it("falls back to the plain video without WebGL2, logging once", async () => {
    vi.mocked(HTMLCanvasElement.prototype.getContext).mockImplementation((() => null) as never);
    const first = render(<GradedVideo lut={uniqueLut()} data-testid="player" />);
    await waitFor(() => expect(screen.getByTestId("graded-video")).toBeInTheDocument());
    await waitFor(() => expect(screen.queryByTestId("graded-video-canvas")).not.toBeInTheDocument());
    expect(screen.getByTestId("player")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Log" })).not.toBeInTheDocument();
    first.unmount();
    expect(console.debug).toHaveBeenCalledTimes(1);
    expect(vi.mocked(console.debug).mock.calls[0][0]).toContain("GradedVideo");
  });

  it("falls back when the LUT does not parse", async () => {
    stubFetch("not a cube");
    render(<GradedVideo lut={uniqueLut()} data-testid="player" />);
    await waitFor(() => expect(screen.queryByTestId("graded-video-canvas")).not.toBeInTheDocument());
    expect(screen.getByTestId("player")).toBeInTheDocument();
    expect(contexts.calls.texImage3D).toBeUndefined();
  });

  it("falls back when the LUT cannot be fetched", async () => {
    stubFetch(new Error("offline"));
    render(<GradedVideo lut={uniqueLut()} />);
    await waitFor(() => expect(screen.queryByTestId("graded-video-canvas")).not.toBeInTheDocument());
  });

  it("draws the video's frame through the grader", async () => {
    let paint: (() => void) | undefined;
    vi.stubGlobal("requestAnimationFrame", vi.fn((cb: () => void) => ((paint = cb), 1)));
    render(<GradedVideo lut={uniqueLut()} data-testid="player" />);
    const video = screen.getByTestId("player") as HTMLVideoElement;
    Object.defineProperty(video, "videoWidth", { value: 1920 });
    Object.defineProperty(video, "videoHeight", { value: 1080 });
    Object.defineProperty(video, "readyState", { value: 2 });
    expect(screen.getByTestId("graded-video-canvas")).toHaveStyle({ visibility: "hidden" });
    await waitFor(() => expect(paint).toBeDefined());
    await act(async () => paint?.());
    expect(contexts.calls.drawArrays).toHaveBeenCalled();
    expect(contexts.calls.texImage2D).toHaveBeenCalledWith("TEXTURE_2D", 0, "RGBA", "RGBA", "UNSIGNED_BYTE", video);
    await waitFor(() => expect(screen.getByTestId("graded-video-canvas")).toHaveStyle({ visibility: "visible" }));
  });

  it("keeps the canvas hidden until the video has a frame", async () => {
    render(<GradedVideo lut={uniqueLut()} data-testid="player" />);
    await waitFor(() => expect(screen.getByTestId("graded-video")).toHaveAttribute("data-graded", "true"));
    // jsdom's readyState is HAVE_NOTHING: nothing to draw, so the poster stays visible.
    expect(contexts.calls.drawArrays).toBeUndefined();
    expect(screen.getByTestId("graded-video-canvas")).toHaveStyle({ visibility: "hidden" });
  });
});
