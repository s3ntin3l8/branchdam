import { describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Link, RouterProvider, createMemoryRouter } from "react-router";
import ManualUploadZone from "./ManualUploadZone";
import { api } from "../api/client";
import type { StorageLocation, WebUploadResponse } from "../api/types";

vi.mock("../api/client", () => ({
  api: {
    listStorageLocations: vi.fn(),
    uploadFile: vi.fn(),
  },
}));

function renderWithClient(ui: React.ReactElement) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  // A data router, because the upload guard uses useBlocker.
  const router = createMemoryRouter(
    [
      {
        path: "/ingest",
        element: (
          <>
            <Link to="/assets">Assets</Link>
            {ui}
          </>
        ),
      },
      { path: "/assets", element: <p>Assets page</p> },
    ],
    { initialEntries: ["/ingest"] }
  );
  return render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  );
}

const mockLocations: StorageLocation[] = [
  { id: 1, name: "exports", rootPath: "/storage/exports", tier: "TIER2_EXPORTS", readOnly: false, prunable: false },
  { id: 2, name: "archive", rootPath: "/storage/archive", tier: "TIER3_MASTER_ARCHIVE", readOnly: false, prunable: false },
  { id: 3, name: "ro_archive", rootPath: "/storage/ro", tier: "TIER3_MASTER_ARCHIVE", readOnly: true, prunable: false },
];

describe("ManualUploadZone", () => {
  it("renders writable master archive storage locations only", async () => {
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: mockLocations });
    renderWithClient(<ManualUploadZone />);

    expect(await screen.findByRole("option", { name: /archive \(TIER3_MASTER_ARCHIVE\)/ })).toBeInTheDocument();
    // Non-TIER3 locations and read-only locations must not be in the upload options
    expect(screen.queryByRole("option", { name: /exports/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("option", { name: /ro_archive/ })).not.toBeInTheDocument();
  });

  it("allows switching to custom subfolder mode and typing a subdirectory", async () => {
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: mockLocations });
    renderWithClient(<ManualUploadZone />);

    const customRadio = await screen.findByRole("radio", { name: /preserve folder hierarchy/i });
    await userEvent.click(customRadio);

    const subdirInput = screen.getByPlaceholderText(/optional subfolder/i);
    expect(subdirInput).toBeInTheDocument();
    await userEvent.type(subdirInput, "2026/OldFootage");
    expect(subdirInput).toHaveValue("2026/OldFootage");
  });

  it("queues and uploads files successfully", async () => {
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: mockLocations });

    const mockResponse: WebUploadResponse = {
      asset: {
        id: 42,
        nodeUuid: "018f-uuid-42",
        filePath: "/storage/archive/2026/08/Pixel/IMG_001.JPG",
        fileName: "IMG_001.JPG",
        fileExt: ".JPG",
        sizeBytes: 1024,
        indexingStatus: "INDEXED_FULL",
        graphStatus: "UNLINKED",
        lifecycleState: "ACTIVE",
        storageLocationId: 2,
        thumbState: "PENDING",
        orphanedCompanion: false,
      },
      nodeUuid: "018f-uuid-42",
      status: "UPLOADED",
      bytesWritten: 1024,
      blake3Hash: "blake3hash123",
      relativePath: "2026/08/Pixel/IMG_001.JPG",
    };

    vi.mocked(api.uploadFile).mockImplementation(async (_file, _opts, onProgress) => {
      onProgress?.({ loaded: 512, total: 1024, percent: 50 });
      onProgress?.({ loaded: 1024, total: 1024, percent: 100 });
      return mockResponse;
    });

    renderWithClient(<ManualUploadZone />);

    await screen.findByRole("combobox");

    const file = new File(["dummy raw image bytes"], "IMG_001.JPG", { type: "image/jpeg" });
    const chooseFilesButton = screen.getByRole("button", { name: /choose files/i });
    expect(chooseFilesButton).toBeInTheDocument();

    // Trigger file selection via hidden input
    const hiddenFileInput = document.querySelector('input[type="file"]:not([webkitdirectory])') as HTMLInputElement;
    expect(hiddenFileInput).toBeInTheDocument();
    await userEvent.upload(hiddenFileInput, file);

    expect(await screen.findByText("Upload Queue (1 files)")).toBeInTheDocument();
    expect(screen.getByText("IMG_001.JPG")).toBeInTheDocument();
    expect(screen.getByText("Queued")).toBeInTheDocument();

    // Click Start Upload
    const startButton = screen.getByRole("button", { name: /start upload/i });
    await userEvent.click(startButton);

    await waitFor(() => {
      expect(api.uploadFile).toHaveBeenCalledWith(
        file,
        expect.objectContaining({
          storageLocationId: 2,
          applyNamingTemplate: true,
        }),
        expect.any(Function),
        expect.any(AbortSignal)
      );
    });

    expect(await screen.findByText("Ready")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /view asset/i })).toHaveAttribute("href", "/assets/42");

    // Clear completed items
    const clearButton = screen.getByRole("button", { name: /clear completed/i });
    await userEvent.click(clearButton);
    expect(screen.queryByText("Upload Queue")).not.toBeInTheDocument();
  });

  it("handles upload errors and allows retrying", async () => {
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: mockLocations });
    vi.mocked(api.uploadFile).mockRejectedValueOnce(new Error("Disk quota exceeded"));

    renderWithClient(<ManualUploadZone />);
    await screen.findByRole("combobox");

    const file = new File(["clip"], "clip.mp4", { type: "video/mp4" });
    const hiddenFileInput = document.querySelector('input[type="file"]:not([webkitdirectory])') as HTMLInputElement;
    await userEvent.upload(hiddenFileInput, file);

    const startButton = await screen.findByRole("button", { name: /start upload/i });
    await userEvent.click(startButton);

    expect(await screen.findByText("Failed")).toBeInTheDocument();
    expect(screen.getByText("Disk quota exceeded")).toBeInTheDocument();
  });

  it("surfaces 'already in library' dedup notice and row badge when upload returns an existing node", async () => {
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: mockLocations });

    const mockDedupResponse: WebUploadResponse = {
      asset: {
        id: 77,
        nodeUuid: "018f-uuid-77",
        filePath: "/storage/archive/2026/08/Pixel/IMG_EXISTING.JPG",
        fileName: "IMG_EXISTING.JPG",
        fileExt: ".JPG",
        sizeBytes: 2048,
        indexingStatus: "INDEXED_FULL",
        graphStatus: "UNLINKED",
        lifecycleState: "ACTIVE",
        storageLocationId: 2,
        thumbState: "READY",
        orphanedCompanion: false,
      },
      nodeUuid: "018f-uuid-77",
      status: "DEDUPLICATED",
      isDedup: true,
      bytesWritten: 2048,
      blake3Hash: "blake3hash77",
      relativePath: "2026/08/Pixel/IMG_EXISTING.JPG",
    };

    vi.mocked(api.uploadFile).mockResolvedValueOnce(mockDedupResponse);

    renderWithClient(<ManualUploadZone />);
    await screen.findByRole("combobox");

    const file = new File(["duplicate content"], "IMG_EXISTING.JPG", { type: "image/jpeg" });
    const hiddenFileInput = document.querySelector('input[type="file"]:not([webkitdirectory])') as HTMLInputElement;
    await userEvent.upload(hiddenFileInput, file);

    const startButton = await screen.findByRole("button", { name: /start upload/i });
    await userEvent.click(startButton);

    // Dedup notice banner appears with link to existing node
    expect(await screen.findAllByText(/IMG_EXISTING\.JPG/)).toHaveLength(2);
    expect(screen.getByText(/already in your library/i)).toBeInTheDocument();

    // Queue item row shows 'Already in library' badge rather than 'Ready' or 'Failed'
    expect(screen.getByText("Already in library")).toBeInTheDocument();
    expect(screen.queryByText("Failed")).not.toBeInTheDocument();

    // Link in banner/row points to /assets/77
    const links = screen.getAllByRole("link", { name: /view existing node/i });
    expect(links.length).toBeGreaterThanOrEqual(1);
    expect(links[0]).toHaveAttribute("href", "/assets/77");

    // Dismiss notice
    const dismissBtn = screen.getByRole("button", { name: /dismiss notice/i });
    await userEvent.click(dismissBtn);
    expect(screen.queryByText("This file is already in your library.")).not.toBeInTheDocument();
  });

  it("does not link a node UUID as an asset id when the dedup response has no asset", async () => {
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: mockLocations });

    const mockDedupResponse: WebUploadResponse = {
      asset: undefined as unknown as WebUploadResponse["asset"],
      nodeUuid: "018f-uuid-fallback",
      status: "DEDUPLICATED",
      isDedup: true,
      bytesWritten: 1024,
      blake3Hash: "blake3hash-fallback",
      relativePath: "fallback.JPG",
    };

    vi.mocked(api.uploadFile).mockResolvedValueOnce(mockDedupResponse);

    renderWithClient(<ManualUploadZone />);
    await screen.findByRole("combobox");

    const file = new File(["duplicate content"], "fallback.JPG", { type: "image/jpeg" });
    const hiddenFileInput = document.querySelector('input[type="file"]:not([webkitdirectory])') as HTMLInputElement;
    await userEvent.upload(hiddenFileInput, file);

    const startButton = await screen.findByRole("button", { name: /start upload/i });
    await userEvent.click(startButton);

    expect(await screen.findAllByText(/fallback\.JPG/)).toHaveLength(2);
    expect(screen.getByText("Already in library")).toBeInTheDocument();

    // /assets/:id takes a numeric id; a UUID link would land on "Invalid
    // asset id", so the notice shows the UUID as text instead.
    expect(screen.queryByRole("link", { name: /view existing node/i })).not.toBeInTheDocument();
    expect(screen.getByText("018f-uuid-fallback")).toBeInTheDocument();
  });

  it("does not upload a queued file that was removed after Start was clicked", async () => {
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: mockLocations });
    vi.mocked(api.uploadFile).mockReset();
    let releaseFirst: (v: WebUploadResponse) => void = () => {};
    vi.mocked(api.uploadFile).mockImplementationOnce(
      () => new Promise<WebUploadResponse>((resolve) => (releaseFirst = resolve))
    );
    vi.mocked(api.uploadFile).mockResolvedValue({ status: "UPLOADED" } as WebUploadResponse);

    renderWithClient(<ManualUploadZone />);
    await screen.findByRole("combobox");
    const input = document.querySelector('input[type="file"]:not([webkitdirectory])') as HTMLInputElement;
    await userEvent.upload(input, [
      new File(["a"], "first.jpg", { type: "image/jpeg" }),
      new File(["b"], "second.jpg", { type: "image/jpeg" }),
    ]);
    await userEvent.click(await screen.findByRole("button", { name: /start upload/i }));
    await waitFor(() => expect(api.uploadFile).toHaveBeenCalledTimes(1));

    // Remove the still-queued second file while the first is in flight.
    await userEvent.click(screen.getByRole("button", { name: "Remove second.jpg from upload queue" }));
    releaseFirst({ status: "UPLOADED" } as WebUploadResponse);

    await waitFor(() => expect(screen.queryByText("Uploading…")).not.toBeInTheDocument());
    expect(api.uploadFile).toHaveBeenCalledTimes(1);
  });

  it("aborts the in-flight upload and stops the queue when unmounted", async () => {
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: mockLocations });
    vi.mocked(api.uploadFile).mockReset();
    let signal: AbortSignal | undefined;
    vi.mocked(api.uploadFile).mockImplementation(
      (_f, _o, _p, sig) =>
        new Promise<WebUploadResponse>((_resolve, reject) => {
          signal = sig;
          sig?.addEventListener("abort", () => reject(Object.assign(new Error("aborted"), { name: "AbortError" })));
        })
    );

    const view = renderWithClient(<ManualUploadZone />);
    await screen.findByRole("combobox");
    const input = document.querySelector('input[type="file"]:not([webkitdirectory])') as HTMLInputElement;
    await userEvent.upload(input, [
      new File(["a"], "a.jpg", { type: "image/jpeg" }),
      new File(["b"], "b.jpg", { type: "image/jpeg" }),
    ]);
    await userEvent.click(await screen.findByRole("button", { name: /start upload/i }));
    await waitFor(() => expect(api.uploadFile).toHaveBeenCalledTimes(1));

    view.unmount();
    expect(signal?.aborted).toBe(true);
    await new Promise((r) => setTimeout(r, 20));
    expect(api.uploadFile).toHaveBeenCalledTimes(1);
  });

  it("cancels one in-flight upload and carries on with the next file", async () => {
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: mockLocations });
    vi.mocked(api.uploadFile).mockReset();
    const signals: AbortSignal[] = [];
    vi.mocked(api.uploadFile).mockImplementation(
      (file, _o, _p, sig) =>
        new Promise<WebUploadResponse>((resolve, reject) => {
          if (sig) signals.push(sig);
          if (file.name === "b.jpg") {
            resolve({ status: "UPLOADED" } as WebUploadResponse);
            return;
          }
          sig?.addEventListener("abort", () => reject(new DOMException("Upload aborted", "AbortError")));
        })
    );

    renderWithClient(<ManualUploadZone />);
    await screen.findByRole("combobox");
    const input = document.querySelector('input[type="file"]:not([webkitdirectory])') as HTMLInputElement;
    await userEvent.upload(input, [
      new File(["a"], "a.jpg", { type: "image/jpeg" }),
      new File(["b"], "b.jpg", { type: "image/jpeg" }),
    ]);
    await userEvent.click(await screen.findByRole("button", { name: /start upload/i }));

    await userEvent.click(await screen.findByRole("button", { name: "Cancel upload of a.jpg" }));

    expect(signals[0].aborted).toBe(true);
    expect(await screen.findByText("Cancelled")).toBeInTheDocument();
    // The run moves on to b.jpg rather than stopping.
    expect(await screen.findByText("Ready")).toBeInTheDocument();
    expect(api.uploadFile).toHaveBeenCalledTimes(2);
    // The cancelled file stays queued for retry and can be removed again.
    expect(screen.getByRole("button", { name: "Remove a.jpg from upload queue" })).toBeInTheDocument();
    await waitFor(() => expect(screen.getByRole("button", { name: /start upload/i })).toBeEnabled());
  });

  it("Cancel All aborts the in-flight upload and leaves the rest queued", async () => {
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: mockLocations });
    vi.mocked(api.uploadFile).mockReset();
    let signal: AbortSignal | undefined;
    vi.mocked(api.uploadFile).mockImplementation(
      (_f, _o, _p, sig) =>
        new Promise<WebUploadResponse>((_resolve, reject) => {
          signal = sig;
          sig?.addEventListener("abort", () => reject(new DOMException("Upload aborted", "AbortError")));
        })
    );

    renderWithClient(<ManualUploadZone />);
    await screen.findByRole("combobox");
    const input = document.querySelector('input[type="file"]:not([webkitdirectory])') as HTMLInputElement;
    await userEvent.upload(input, [
      new File(["a"], "a.jpg", { type: "image/jpeg" }),
      new File(["b"], "b.jpg", { type: "image/jpeg" }),
    ]);
    await userEvent.click(await screen.findByRole("button", { name: /start upload/i }));
    await waitFor(() => expect(api.uploadFile).toHaveBeenCalledTimes(1));

    await userEvent.click(screen.getByRole("button", { name: "Cancel All" }));

    expect(signal?.aborted).toBe(true);
    await waitFor(() => expect(screen.getByRole("button", { name: /start upload/i })).toBeEnabled());
    expect(screen.queryByRole("button", { name: "Cancel All" })).not.toBeInTheDocument();
    expect(screen.getByText("Cancelled")).toBeInTheDocument();
    expect(screen.getByText("Queued")).toBeInTheDocument();
    expect(api.uploadFile).toHaveBeenCalledTimes(1);
  });

  it("filters housekeeping files on drop and shows a dismissible skipped-files notice", async () => {
    vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: mockLocations });
    renderWithClient(<ManualUploadZone />);
    await screen.findByRole("combobox");

    const dropPrompt = screen.getByText(/drag and drop media files or folders here/i);
    const dropZone = dropPrompt.closest("div") as HTMLElement;

    const files = [
      new File(["video"], "A.MP4", { type: "video/mp4" }),
      new File(["scr"], "A.SCR", { type: "image/jpeg" }),
      new File(["thm"], "A.THM", { type: "image/jpeg" }),
      new File(["db"], "PP-101.db", { type: "application/octet-stream" }),
    ];

    fireEvent.drop(dropZone, {
      dataTransfer: {
        files,
      },
    });

    expect(await screen.findByText("Upload Queue (1 files)")).toBeInTheDocument();
    expect(screen.getByText("A.MP4")).toBeInTheDocument();
    expect(screen.queryByText("A.SCR")).not.toBeInTheDocument();
    expect(screen.queryByText("A.THM")).not.toBeInTheDocument();
    expect(screen.queryByText("PP-101.db")).not.toBeInTheDocument();

    const notice = screen.getByText(/Skipped 3 camera preview\/index files/i);
    expect(notice).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: /dismiss skipped files notice/i }));
    expect(screen.queryByText(/Skipped 3 camera preview\/index files/i)).not.toBeInTheDocument();
  });

  describe("leaving while a run is active", () => {
    // Uploads stay pending until aborted or explicitly resolved.
    function mockPendingUploads() {
      const uploads: { signal?: AbortSignal; resolve: () => void; reject: () => void }[] = [];
      vi.mocked(api.listStorageLocations).mockResolvedValue({ locations: mockLocations });
      vi.mocked(api.uploadFile).mockReset();
      vi.mocked(api.uploadFile).mockImplementation(
        (_f, _o, _p, signal) =>
          new Promise<WebUploadResponse>((resolve, reject) => {
            uploads.push({
              signal,
              resolve: () => resolve({ status: "UPLOADED" } as WebUploadResponse),
              reject: () => reject(new Error("boom")),
            });
            signal?.addEventListener("abort", () => reject(new DOMException("Upload aborted", "AbortError")));
          })
      );
      return uploads;
    }

    async function queueFiles(...names: string[]) {
      await screen.findByRole("option", { name: /archive/ });
      const input = document.querySelector('input[type="file"]:not([webkitdirectory])') as HTMLInputElement;
      await userEvent.upload(
        input,
        names.map((n) => new File([n], n, { type: "image/jpeg" }))
      );
    }

    const start = () => userEvent.click(screen.getByRole("button", { name: /start upload/i }));
    const leaveViaLink = () => userEvent.click(screen.getByRole("link", { name: "Assets" }));

    function unloadPrevented() {
      const event = new Event("beforeunload", { cancelable: true });
      window.dispatchEvent(event);
      return event.defaultPrevented;
    }

    it("asks first, and Stay keeps the route and the upload", async () => {
      const uploads = mockPendingUploads();
      renderWithClient(<ManualUploadZone />);
      await queueFiles("a.jpg", "b.jpg");
      await start();
      await leaveViaLink();

      const dialog = await screen.findByRole("dialog", { name: "Leave this page?" });
      expect(dialog).toHaveTextContent("2 uploads will be cancelled.");
      expect(uploads[0].signal?.aborted).toBe(false);
      expect(screen.getByText("Upload Queue (2 files)")).toBeInTheDocument();

      await userEvent.click(within(dialog).getByRole("button", { name: "Stay" }));
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(screen.queryByText("Assets page")).not.toBeInTheDocument();
      expect(uploads[0].signal?.aborted).toBe(false);
    });

    it("Leave navigates away and aborts the in-flight upload", async () => {
      const uploads = mockPendingUploads();
      renderWithClient(<ManualUploadZone />);
      await queueFiles("a.jpg");
      await start();
      await leaveViaLink();

      const dialog = await screen.findByRole("dialog");
      expect(dialog).toHaveTextContent("1 upload will be cancelled.");
      await userEvent.click(within(dialog).getByRole("button", { name: "Leave" }));

      expect(await screen.findByText("Assets page")).toBeInTheDocument();
      expect(uploads[0].signal?.aborted).toBe(true);
    });

    it("guards tab close only while a run is active", async () => {
      const uploads = mockPendingUploads();
      renderWithClient(<ManualUploadZone />);
      await queueFiles("a.jpg");
      expect(unloadPrevented()).toBe(false);

      await start();
      expect(unloadPrevented()).toBe(true);

      await act(async () => uploads[0].resolve());
      expect(unloadPrevented()).toBe(false);
    });

    it("does not block with a queue that was never started", async () => {
      mockPendingUploads();
      renderWithClient(<ManualUploadZone />);
      await queueFiles("a.jpg");
      await leaveViaLink();

      expect(await screen.findByText("Assets page")).toBeInTheDocument();
    });

    it("does not block once only done and failed items are left", async () => {
      const uploads = mockPendingUploads();
      renderWithClient(<ManualUploadZone />);
      await queueFiles("a.jpg", "b.jpg");
      await start();
      await act(async () => uploads[0].resolve());
      await act(async () => uploads[1].reject());
      await leaveViaLink();

      expect(await screen.findByText("Assets page")).toBeInTheDocument();
    });

    it("counts failed files still awaiting their retry", async () => {
      const uploads = mockPendingUploads();
      renderWithClient(<ManualUploadZone />);
      await queueFiles("a.jpg", "b.jpg");
      await start();
      await act(async () => uploads[0].reject());
      await act(async () => uploads[1].reject());

      await start();
      await leaveViaLink();

      expect(await screen.findByRole("dialog")).toHaveTextContent("2 uploads will be cancelled.");
    });

    it("continues to the destination if the run finishes while asking", async () => {
      const uploads = mockPendingUploads();
      renderWithClient(<ManualUploadZone />);
      await queueFiles("a.jpg");
      await start();
      await leaveViaLink();
      await screen.findByRole("dialog");

      await act(async () => uploads[0].resolve());

      expect(await screen.findByText("Assets page")).toBeInTheDocument();
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    });
  });
});
