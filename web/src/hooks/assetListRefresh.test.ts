import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { createAssetListRefresh } from "./queries";

describe("createAssetListRefresh", () => {
  it("lets a running grid fetch finish, then refetches once more", async () => {
    const queryClient = new QueryClient();
    const resolvers: ((value: number) => void)[] = [];
    const queryFn = vi.fn(() => new Promise<number>((resolve) => resolvers.push(resolve)));
    const observer = new QueryObserver(queryClient, { queryKey: ["assets", "infinite", {}], queryFn });
    const unsubscribe = observer.subscribe(() => {});
    resolvers[0](1);
    await vi.waitFor(() => expect(observer.getCurrentResult().data).toBe(1));

    const refresh = createAssetListRefresh(queryClient);
    refresh();
    refresh();
    refresh();
    expect(queryFn).toHaveBeenCalledTimes(2);
    resolvers[1](2);
    await vi.waitFor(() => expect(queryFn).toHaveBeenCalledTimes(3));
    expect(observer.getCurrentResult().data).toBe(2);
    resolvers[2](3);
    await vi.waitFor(() => expect(observer.getCurrentResult().data).toBe(3));
    expect(queryFn).toHaveBeenCalledTimes(3);
    unsubscribe();
  });
});
