import { afterEach, describe, expect, it, vi } from "vitest";
import { api, ApiError, API_AUTH_ERROR_EVENT, API_AUTH_SUCCESS_EVENT } from "./client";

function mockFetchOnce(status: number, body: unknown, ok = status >= 200 && status < 300) {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue({
      ok,
      status,
      statusText: "test-status",
      json: async () => body,
    }),
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("api client", () => {
  it("returns parsed JSON on success", async () => {
    mockFetchOnce(200, { version: "1.2.3" });
    const result = await api.config();
    expect(result).toEqual({ version: "1.2.3" });
  });

  it("throws ApiError with the response detail on failure", async () => {
    mockFetchOnce(404, { detail: "asset not found" }, false);
    await expect(api.getAsset(999)).rejects.toMatchObject(
      new ApiError(404, "asset not found"),
    );
  });

  it("falls back to statusText when the error body isn't JSON", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue({
        ok: false,
        status: 500,
        statusText: "Internal Server Error",
        json: async () => {
          throw new Error("not json");
        },
      }),
    );
    await expect(api.config()).rejects.toMatchObject({ status: 500, message: "Internal Server Error" });
  });

  it("listAssets builds query params only for provided values", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({ assets: [] }),
    });
    vi.stubGlobal("fetch", fetchMock);

    await api.listAssets({ limit: 25, tag: "Zebra" });
    const calledUrl = fetchMock.mock.calls[0][0] as string;
    expect(calledUrl).toContain("limit=25");
    expect(calledUrl).toContain("tag=Zebra");
    expect(calledUrl).not.toContain("offset");
  });

  it("listAssets sends smart, and an explicit newest sort only alongside it", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({ assets: [] }),
    });
    vi.stubGlobal("fetch", fetchMock);

    await api.listAssets({ smart: " red car ", sort: "newest" });
    const smartUrl = fetchMock.mock.calls[0][0] as string;
    expect(smartUrl).toContain("smart=red+car");
    expect(smartUrl).toContain("sort=newest");
    await api.listAssets({ sort: "newest" });
    expect(fetchMock.mock.calls[1][0] as string).not.toContain("sort=");
  });

  it("listAssets sends undescribed only when set", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({ assets: [] }),
    });
    vi.stubGlobal("fetch", fetchMock);

    await api.listAssets({ undescribed: true });
    expect(fetchMock.mock.calls[0][0] as string).toContain("undescribed=true");
    await api.listAssets({ undescribed: false });
    expect(fetchMock.mock.calls[1][0] as string).not.toContain("undescribed");
  });

  it("getSimilarAssets sends mode only when given", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({ assets: [] }),
    });
    vi.stubGlobal("fetch", fetchMock);

    await api.getSimilarAssets(7);
    expect(fetchMock.mock.calls[0][0] as string).toBe("/api/v1/assets/7/similar");
    await api.getSimilarAssets(7, "semantic");
    expect(fetchMock.mock.calls[1][0] as string).toBe("/api/v1/assets/7/similar?mode=semantic");
  });

  it("startScan sends the storageLocationId as a JSON body", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 202,
      json: async () => ({ jobId: 7 }),
    });
    vi.stubGlobal("fetch", fetchMock);

    const result = await api.startScan({ storageLocationId: 3 });
    expect(result).toEqual({ jobId: 7 });
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(JSON.parse(init.body as string)).toEqual({ storageLocationId: 3 });
    expect(init.method).toBe("POST");
  });

  it("startScan sends differential:true when set (#226)", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 202,
      json: async () => ({ jobId: 9 }),
    });
    vi.stubGlobal("fetch", fetchMock);

    await api.startScan({ storageLocationId: 4, differential: true });
    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(JSON.parse(init.body as string)).toEqual({ storageLocationId: 4, differential: true });
  });

  it("checkContent builds correct query parameters", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({ found: true, nodeUuid: "u1" }),
    });
    vi.stubGlobal("fetch", fetchMock);

    const result = await api.checkContent("fast123", "full456");
    expect(result).toEqual({ found: true, nodeUuid: "u1" });
    const calledUrl = fetchMock.mock.calls[0][0] as string;
    expect(calledUrl).toContain("/api/v1/agent/check-content?");
    expect(calledUrl).toContain("fastHash=fast123");
    expect(calledUrl).toContain("fullHash=full456");
  });

  it("getSourceStatus builds correct query parameter", async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => ({ tracked: true, nodeUuid: "u2" }),
    });
    vi.stubGlobal("fetch", fetchMock);

    const result = await api.getSourceStatus("hash789");
    expect(result).toEqual({ tracked: true, nodeUuid: "u2" });
    const calledUrl = fetchMock.mock.calls[0][0] as string;
    expect(calledUrl).toContain("/api/v1/agent/source-status?");
    expect(calledUrl).toContain("sourcePathHash=hash789");
  });

  it("uploadFile detects X-Dedup header and marks isDedup: true", async () => {
    const mockXHR = {
      open: vi.fn(),
      send: vi.fn(),
      status: 200,
      responseText: JSON.stringify({
        asset: { id: 99, nodeUuid: "u-99" },
        nodeUuid: "u-99",
        status: "DEDUPLICATED",
        bytesWritten: 1234,
        blake3Hash: "hash123",
        relativePath: "foo.jpg",
      }),
      getResponseHeader: vi.fn((header: string) => (header.toLowerCase() === "x-dedup" ? "true" : null)),
      onload: null as (() => void) | null,
      onerror: null as (() => void) | null,
      upload: {},
    };

    vi.stubGlobal("XMLHttpRequest", vi.fn(function () {
      setTimeout(() => {
        if (mockXHR.onload) mockXHR.onload();
      }, 0);
      return mockXHR;
    }));

    const file = new File(["test data"], "test.jpg", { type: "image/jpeg" });
    const res = await api.uploadFile(file);
    expect(res.isDedup).toBe(true);
    expect(res.nodeUuid).toBe("u-99");
    expect(res.status).toBe("DEDUPLICATED");
  });

  it("uploadFile detects case-insensitive X-Dedup header value (e.g. True)", async () => {
    const mockXHR = {
      open: vi.fn(),
      send: vi.fn(),
      status: 200,
      responseText: JSON.stringify({
        asset: { id: 100, nodeUuid: "u-100" },
        nodeUuid: "u-100",
        status: "OK",
        bytesWritten: 500,
        blake3Hash: "hash100",
        relativePath: "test2.jpg",
      }),
      getResponseHeader: vi.fn((header: string) => (header === "X-Dedup" ? "True" : null)),
      onload: null as (() => void) | null,
      onerror: null as (() => void) | null,
      upload: {},
    };

    vi.stubGlobal("XMLHttpRequest", vi.fn(function () {
      setTimeout(() => {
        if (mockXHR.onload) mockXHR.onload();
      }, 0);
      return mockXHR;
    }));

    const file = new File(["test data"], "test2.jpg", { type: "image/jpeg" });
    const res = await api.uploadFile(file);
    expect(res.isDedup).toBe(true);
    expect(res.nodeUuid).toBe("u-100");
  });

  it("uploadFile cleans up signal abort listener on success", async () => {
    let xhrInstance: {
      open: ReturnType<typeof vi.fn>;
      send: ReturnType<typeof vi.fn>;
      status: number;
      responseText: string;
      getResponseHeader: ReturnType<typeof vi.fn>;
      onload: (() => void) | null;
      onerror: (() => void) | null;
      upload: Record<string, unknown>;
    };

    vi.stubGlobal("XMLHttpRequest", vi.fn(function () {
      xhrInstance = {
        open: vi.fn(),
        send: vi.fn(() => {
          setTimeout(() => {
            if (xhrInstance.onload) xhrInstance.onload();
          }, 0);
        }),
        status: 200,
        responseText: JSON.stringify({
          asset: { id: 1, nodeUuid: "u-1" },
          nodeUuid: "u-1",
          status: "OK",
          bytesWritten: 100,
          blake3Hash: "hash1",
          relativePath: "test.jpg",
        }),
        getResponseHeader: vi.fn(() => null),
        onload: null,
        onerror: null,
        upload: {},
      };
      return xhrInstance;
    }));

    const controller = new AbortController();
    const origRemove = controller.signal.removeEventListener.bind(controller.signal);
    const removeSpy = vi.fn(origRemove);
    controller.signal.removeEventListener = removeSpy;

    const file = new File(["test data"], "test.jpg", { type: "image/jpeg" });
    await api.uploadFile(file, {}, undefined, controller.signal);

    expect(removeSpy).toHaveBeenCalledWith("abort", expect.any(Function));
  });

  it("uploadFile cleans up signal abort listener on error", async () => {
    let xhrInstance: {
      open: ReturnType<typeof vi.fn>;
      send: ReturnType<typeof vi.fn>;
      status: number;
      responseText: string;
      getResponseHeader: ReturnType<typeof vi.fn>;
      onload: (() => void) | null;
      onerror: (() => void) | null;
      upload: Record<string, unknown>;
    };

    vi.stubGlobal("XMLHttpRequest", vi.fn(function () {
      xhrInstance = {
        open: vi.fn(),
        send: vi.fn(() => {
          setTimeout(() => {
            if (xhrInstance.onerror) xhrInstance.onerror();
          }, 0);
        }),
        status: 500,
        responseText: JSON.stringify({ detail: "server error" }),
        getResponseHeader: vi.fn(() => null),
        onload: null,
        onerror: null,
        upload: {},
      };
      return xhrInstance;
    }));

    const controller = new AbortController();
    const origRemove = controller.signal.removeEventListener.bind(controller.signal);
    const removeSpy = vi.fn(origRemove);
    controller.signal.removeEventListener = removeSpy;

    const file = new File(["test data"], "test.jpg", { type: "image/jpeg" });
    await expect(api.uploadFile(file, {}, undefined, controller.signal)).rejects.toThrow();

    expect(removeSpy).toHaveBeenCalledWith("abort", expect.any(Function));
  });

  it("uploadFile aborts XHR and cleans up listener when signal aborts", async () => {
    const abortSpy = vi.fn();
    let xhrInstance: {
      open: ReturnType<typeof vi.fn>;
      send: ReturnType<typeof vi.fn>;
      abort: ReturnType<typeof vi.fn>;
      status: number;
      responseText: string;
      getResponseHeader: ReturnType<typeof vi.fn>;
      onload: (() => void) | null;
      onerror: (() => void) | null;
      upload: Record<string, unknown>;
    };

    vi.stubGlobal("XMLHttpRequest", vi.fn(function () {
      xhrInstance = {
        open: vi.fn(),
        send: vi.fn(),
        abort: abortSpy,
        status: 0,
        responseText: "",
        getResponseHeader: vi.fn(() => null),
        onload: null,
        onerror: null,
        upload: {},
      };
      return xhrInstance;
    }));

    const controller = new AbortController();
    const origRemove = controller.signal.removeEventListener.bind(controller.signal);
    const removeSpy = vi.fn(origRemove);
    controller.signal.removeEventListener = removeSpy;

    const file = new File(["test data"], "test.jpg", { type: "image/jpeg" });
    const uploadPromise = api.uploadFile(file, {}, undefined, controller.signal);

    controller.abort();

    await expect(uploadPromise).rejects.toThrow("Upload aborted");
    expect(abortSpy).toHaveBeenCalled();
    expect(removeSpy).toHaveBeenCalledWith("abort", expect.any(Function));
  });

  it("uploadFile rejects immediately when signal is already aborted", async () => {
    const controller = new AbortController();
    controller.abort();

    const file = new File(["test data"], "test.jpg", { type: "image/jpeg" });
    await expect(api.uploadFile(file, {}, undefined, controller.signal)).rejects.toThrow("Upload aborted");
  });
});

describe("asset media URLs", () => {
  it("append an encoded cache-buster only when a version is given", async () => {
    const { api } = await import("./client");
    expect(api.thumbnailUrl(3)).toBe("/api/v1/assets/3/thumbnail");
    expect(api.thumbnailUrl(3, "ab/cd")).toBe("/api/v1/assets/3/thumbnail?v=ab%2Fcd");
    expect(api.streamUrl(3, "h")).toBe("/api/v1/assets/3/stream?v=h");
  });

  describe("auth events", () => {
    function listen(name: string) {
      const events: Array<unknown> = [];
      const handler = (e: Event) => events.push((e as CustomEvent).detail);
      window.addEventListener(name, handler);
      return { events, stop: () => window.removeEventListener(name, handler) };
    }

    it("reports 401 and 403 with the failing path", async () => {
      const errors = listen(API_AUTH_ERROR_EVENT);
      try {
        mockFetchOnce(401, { detail: "session expired" }, false);
        await expect(api.config()).rejects.toBeInstanceOf(ApiError);
        mockFetchOnce(403, { detail: "admin authorization required" }, false);
        await expect(api.listUsers()).rejects.toBeInstanceOf(ApiError);
        mockFetchOnce(404, { detail: "nope" }, false);
        await expect(api.getAsset(1)).rejects.toBeInstanceOf(ApiError);
      } finally {
        errors.stop();
      }
      expect(errors.events).toEqual([
        { status: 401, message: "session expired", path: "/api/v1/config" },
        { status: 403, message: "admin authorization required", path: "/api/v1/users" },
      ]);
    });

    it("signals auth success only for a signed-in /me, not for any 2xx", async () => {
      const successes = listen(API_AUTH_SUCCESS_EVENT);
      try {
        mockFetchOnce(200, { version: "1.2.3" });
        await api.config();
        expect(successes.events).toHaveLength(0);

        mockFetchOnce(200, { kind: "user", authenticated: false, isAdmin: false });
        await api.me();
        expect(successes.events).toHaveLength(0);

        mockFetchOnce(200, { kind: "user", authenticated: true, isAdmin: false });
        await api.me();
        expect(successes.events).toHaveLength(1);
      } finally {
        successes.stop();
      }
    });

    it("dispatches API_AUTH_ERROR_EVENT when uploadFile receives 401 or 403", async () => {
      const errors = listen(API_AUTH_ERROR_EVENT);
      const stubUploadStatus = (status: number, body: unknown) => {
        const mockXHR = {
          open: vi.fn(),
          send: vi.fn(() => {
            setTimeout(() => {
              if (mockXHR.onload) mockXHR.onload();
            }, 0);
          }),
          status,
          statusText: `HTTP ${status}`,
          responseText: JSON.stringify(body),
          getResponseHeader: vi.fn(() => null),
          onload: null as (() => void) | null,
          onerror: null as (() => void) | null,
          upload: {},
        };
        vi.stubGlobal("XMLHttpRequest", vi.fn(function () {
          return mockXHR;
        }));
      };

      try {
        const file = new File(["data"], "clip.mp4", { type: "video/mp4" });
        stubUploadStatus(401, { detail: "session expired" });
        await expect(api.uploadFile(file)).rejects.toMatchObject({ status: 401, message: "session expired" });

        stubUploadStatus(403, { error: "forbidden" });
        await expect(api.uploadFile(file)).rejects.toMatchObject({ status: 403, message: "forbidden" });
      } finally {
        errors.stop();
      }

      expect(errors.events).toEqual([
        { status: 401, message: "session expired", path: "/api/v1/upload" },
        { status: 403, message: "forbidden", path: "/api/v1/upload" },
      ]);
    });
  });
});
