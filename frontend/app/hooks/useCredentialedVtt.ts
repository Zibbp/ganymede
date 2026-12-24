"use client";

import { useEffect, useState } from "react";
import useAxios from "@/app/hooks/useAxios";

type LoadedVtt = {
  url: string;
  resolveCueUrls: boolean;
  objectUrl: string;
};

// Resolve relative cue payload URLs against the endpoint they were fetched from.
// Thumbnail cues contain sprite image paths that Vidstack resolves against the
// track URL; a blob: track URL cannot be used as a base for relative URLs.
function resolveVttCueUrls(vtt: string, baseUrl: string): string {
  const lines = vtt.replace(/\r\n?/g, "\n").split("\n");
  const resolved: string[] = [];
  let inCue = false;

  for (const line of lines) {
    if (line.includes("-->")) {
      inCue = true;
      resolved.push(line);
      continue;
    }
    if (line.trim() === "") {
      inCue = false;
      resolved.push(line);
      continue;
    }
    if (!inCue) {
      resolved.push(line);
      continue;
    }
    try {
      resolved.push(new URL(line.trim(), baseUrl).href);
    } catch {
      resolved.push(line);
    }
  }

  return resolved.join("\n");
}

// Track elements inherit the media element's crossOrigin mode. When a video is
// served anonymously from a CDN, fetch protected API VTT tracks with
// credentials separately and expose them through a same-origin blob URL.
export function useCredentialedVtt(
  url?: string,
  resolveCueUrls = false
): string | undefined {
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
        let content = response.data ?? "";
        if (resolveCueUrls) {
          const baseUrl = new URL(url, window.location.href).href;
          content = resolveVttCueUrls(content, baseUrl);
        }
        createdUrl = URL.createObjectURL(
          new Blob([content], { type: "text/vtt;charset=utf-8" })
        );
        setLoaded({ url, resolveCueUrls, objectUrl: createdUrl });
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
  }, [url, resolveCueUrls]);

  return url && loaded?.url === url && loaded.resolveCueUrls === resolveCueUrls
    ? loaded.objectUrl
    : undefined;
}
