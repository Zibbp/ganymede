"use client";

import { useEffect } from "react";
import { usePathname, useRouter } from "next/navigation";
import useAuthStore from "@/app/store/useAuthStore";
import { envBool } from "@/app/lib/runtimeEnv";

// ForceLogin performs the UI-only FORCE_LOGIN gate (and documents that server
// enforcement is required for security-sensitive private content).
export default function ForceLogin({ children }: { children: React.ReactNode }) {
  const router = useRouter();
  const pathname = usePathname();
  const { isLoggedIn, isLoading, hasHydrated } = useAuthStore();

  const isAuthPage =
    pathname === "/login" || pathname === "/register" || pathname === "/oauth";

  const isForceLoginEnabled =
    envBool("NEXT_PUBLIC_FORCE_LOGIN") ||
    envBool("NEXT_PUBLIC_REQUIRE_LOGIN");

  useEffect(() => {
    if (
      isForceLoginEnabled &&
      hasHydrated &&
      !isLoading &&
      !isLoggedIn &&
      !isAuthPage
    ) {
      router.replace("/login");
    }
  }, [isLoggedIn, isLoading, hasHydrated, isAuthPage, isForceLoginEnabled, router]);

  if (isForceLoginEnabled && !isAuthPage) {
    if (!hasHydrated || isLoading || !isLoggedIn) return <div></div>;
  }

  return <>{children}</>;
}
