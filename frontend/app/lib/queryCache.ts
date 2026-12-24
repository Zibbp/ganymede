import { getQueryClient } from "@/app/get-query-client";

// Clear server-derived state after authentication changes while keeping
// mounted observers alive. resetQueries wipes cached data and refetches active
// queries instead of removing them from the cache.
export function resetServerCache() {
  if (typeof window === "undefined") {
    return;
  }
  const queryClient = getQueryClient();
  queryClient.getMutationCache().clear();
  void queryClient.resetQueries();
}
