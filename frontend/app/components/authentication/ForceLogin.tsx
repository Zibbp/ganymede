"use client";

import { useEffect } from "react";
import { usePathname, useRouter } from "next/navigation";
import useAuthStore from "@/app/store/useAuthStore";
import { env } from "@/app/lib/runtimeEnv";

// ForceLogin performs the UI-only FORCE_LOGIN gate (and documents that server
// enforcement is required for security-sensitive private content).
export default function ForceLogin({ children }: { children: React.ReactNode }) {
  const router = useRouter();
  const pathname = usePathname();
  const { isLoggedIn, isLoading, hasHydrated } = useAuthStore();

  const isAuthPage =
    pathname === "/login" || pathname === "/register" || pathname === "/oauth";

  const isForceLoginEnabled =
    env("NEXT_PUBLIC_FORCE_LOGIN") === "true" ||
    env("NEXT_PUBLIC_REQUIRE_LOGIN") === "true";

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
