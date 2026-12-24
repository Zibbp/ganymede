"use client";

import { useEffect, useState } from "react";
import useAxios from "@/app/hooks/useAxios";

type LoadedVtt = {
  url: string;
  objectUrl: string;
};

// Track elements inherit the media element's crossOrigin mode. When a video is
// served anonymously from a CDN, fetch protected API VTT tracks with
// credentials separately and expose them through a same-origin blob URL.
export function useCredentialedVtt(url?: string): string | undefined {
  const [loaded, setLoaded] = useState<LoadedVtt>();

  useEffect(() => {
    if (!url) {
      return;
    }

    let cancelled = false;
    let createdUrl: string | undefined;

    const load = async () => {
      try {
        const response = await useAxios.get<string>(url, {
          responseType: "text",
        });
        if (cancelled) {
          return;
        }
        createdUrl = URL.createObjectURL(
          new Blob([response.data ?? ""], { type: "text/vtt;charset=utf-8" })
        );
        setLoaded({ url, objectUrl: createdUrl });
      } catch (error) {
        if (!cancelled) {
          console.error("Failed to load VTT track", url, error);
        }
      }
    };

    void load();
    return () => {
      cancelled = true;
      if (createdUrl) {
        URL.revokeObjectURL(createdUrl);
      }
    };
  }, [url]);

  return url && loaded?.url === url ? loaded.objectUrl : undefined;
}
