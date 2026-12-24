"use client";

import { useEffect } from "react";
import { useRouter } from "next/navigation";
import useAuthStore from "@/app/store/useAuthStore";
import { UserRole } from "@/app/hooks/useAuthentication";

export default function AdminLayout({ children }: { children: React.ReactNode }) {
  const router = useRouter();
  const { hasHydrated, isLoading, isLoggedIn, user } = useAuthStore();
  const isAdmin = isLoggedIn && user?.role === UserRole.Admin;

  useEffect(() => {
    if (hasHydrated && !isLoading && !isAdmin) {
      router.replace("/");
    }
  }, [hasHydrated, isLoading, isAdmin, router]);

  if (!hasHydrated || isLoading || !isAdmin) {
    return null;
  }

  return <>{children}</>;
}
