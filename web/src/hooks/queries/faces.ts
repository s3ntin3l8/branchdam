import {
  keepPreviousData,
  type QueryClient,
  useMutation,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { api } from "../../api/client";

export function useAssetPeople(id: number) {
 return useQuery({ queryKey: ["asset-people", id], queryFn: () => api.getAssetPeople(id), enabled: id > 0 });
}
export function useDeleteAssetPerson(id: number) {
 const queryClient = useQueryClient();
 return useMutation({ mutationFn: (name: string) => api.deleteAssetPerson(id, name), onSuccess: () => {
  for (const key of ["people", "asset-people", "assets"]) void queryClient.invalidateQueries({ queryKey: [key] });
 } });
}

// --- Face recognition (docs/people.md) ------------------------------------
// Every query key a face write (or a background face scan, via the SSE
// nudge in useEventStream) can change. A face write also moves the
// face-derived people tags, so the people chips, the people facet and the
// asset list's person filter refresh with it.
export const FACE_QUERY_KEYS = ["face-status", "face-clusters", "face-cluster", "face-same-person", "face-review", "face-name-suggestions", "asset-faces"] as const;

function invalidateFaceQueries(queryClient: QueryClient) {
  for (const key of [...FACE_QUERY_KEYS, "people", "asset-people", "assets"]) {
    void queryClient.invalidateQueries({ queryKey: [key] });
  }
}

export function useFaceStatus(options: { enabled?: boolean; refetchInterval?: number } = {}) {
  return useQuery({
    queryKey: ["face-status"],
    queryFn: api.getFaceStatus,
    enabled: options.enabled ?? true,
    refetchInterval: options.refetchInterval,
  });
}

export function useFaceClusters(params: import("../../api/types").FaceClusterQuery = {}, options: { enabled?: boolean; keepPrevious?: boolean } = {}) {
  return useQuery({
    queryKey: ["face-clusters", params],
    queryFn: () => api.listFaceClusters(params),
    enabled: options.enabled ?? true,
    placeholderData: options.keepPrevious ? keepPreviousData : undefined,
  });
}

// usePeopleNavVisible: the People nav entry shows when face recognition is
// on, or when any face data exists (it was switched off after a scan).
// Hidden people count too, so visible and hidden clusters are both asked
// for, or a library whose only people
// are hidden would lose the only way back to them.
export function usePeopleNavVisible(enabled: boolean): boolean {
  const status = useFaceStatus({ enabled });
  const any = useFaceClusters({ minAppearances: 0, limit: 1 }, { enabled });
  const anyHidden = useFaceClusters({ hidden: true, minAppearances: 0, limit: 1 }, { enabled });
  return (
    status.data?.enabled === true ||
    (any.data?.clusters?.length ?? 0) > 0 ||
    (anyHidden.data?.clusters?.length ?? 0) > 0
  );
}

export function useFaceCluster(id: number, limit = 100, offset = 0) {
  return useQuery({
    queryKey: ["face-cluster", id, { limit, offset }],
    queryFn: () => api.getFaceCluster(id, limit, offset),
    enabled: id > 0,
    placeholderData: keepPreviousData,
  });
}

export function useFaceSamePerson(limit: number, offset: number) {
  return useQuery({
    queryKey: ["face-same-person", { limit, offset }],
    queryFn: () => api.listFaceSamePerson(limit, offset),
    placeholderData: keepPreviousData,
  });
}

export function useFaceReview(limit: number, offset: number) {
  return useQuery({
    queryKey: ["face-review", { limit, offset }],
    queryFn: () => api.listFaceReview(limit, offset),
    placeholderData: keepPreviousData,
  });
}

export function useFaceNameSuggestions(limit: number, offset: number) {
  return useQuery({
    queryKey: ["face-name-suggestions", { limit, offset }],
    queryFn: () => api.listFaceNameSuggestions(limit, offset),
    placeholderData: keepPreviousData,
  });
}

export function useAssetFaces(id: number) {
  return useQuery({ queryKey: ["asset-faces", id], queryFn: () => api.getAssetFaces(id), enabled: id > 0 });
}

function useFaceMutation<TVars, TResult>(fn: (vars: TVars) => Promise<TResult>) {
  const queryClient = useQueryClient();
  return useMutation({ mutationFn: fn, onSuccess: () => invalidateFaceQueries(queryClient) });
}

export const useNameFaceCluster = () =>
  useFaceMutation(({ id, name }: { id: number; name: string }) => api.nameFaceCluster(id, name));
export const useMergeFaceCluster = () =>
  useFaceMutation(({ id, into }: { id: number; into: number }) => api.mergeFaceCluster(id, into));
export const useDismissFaceSamePerson = () =>
  useFaceMutation(({ clusterId, otherClusterId }: { clusterId: number; otherClusterId: number }) =>
    api.dismissFaceSamePerson(clusterId, otherClusterId));
export const useSetFaceClusterHidden = () =>
  useFaceMutation(({ id, hidden }: { id: number; hidden: boolean }): Promise<{ ok: boolean; collected?: number }> =>
    hidden ? api.hideFaceCluster(id) : api.unhideFaceCluster(id));
export const useForgetFaceCluster = () => useFaceMutation((id: number) => api.forgetFaceCluster(id));
export const useConfirmFace = () => useFaceMutation((id: number) => api.confirmFace(id));
export const useRejectFace = () => useFaceMutation((id: number) => api.rejectFace(id));
export const useMoveFace = () =>
  useFaceMutation(({ id, clusterId }: { id: number; clusterId: number }) => api.moveFace(id, clusterId));
export const useReviewFacesBulk = () =>
  useFaceMutation(({ ids, action }: { ids: number[]; action: "confirm" | "reject" }) => api.reviewFacesBulk(ids, action));
export const useReviewFaceNameSuggestion = () =>
  useFaceMutation(({ id, action }: { id: number; action: "accept" | "dismiss" }) => api.reviewFaceNameSuggestion(id, action));
export const useRescanFaces = () => useFaceMutation(() => api.rescanFaces());
export const useRematchFaces = () => useFaceMutation(() => api.rematchFaces());
export const useWipeFaces = () => useFaceMutation(() => api.wipeFaces());
