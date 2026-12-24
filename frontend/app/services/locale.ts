"use server";

import { cookies } from "next/headers";

const COOKIE_NAME = "NEXT_LOCALE";

const SUPPORTED_LOCALES = new Set(["en", "de", "uk"]);

function normalizeLocale(locale: string | undefined | null): string {
  if (locale && SUPPORTED_LOCALES.has(locale)) {
    return locale;
  }
  return "en";
}

export async function getUserLocale() {
  // If the default locale is set in the environment, use it
  const configuredLocale =
    process.env.DEFAULT_LOCALE || process.env.NEXT_PUBLIC_DEFAULT_LOCALE;
  if (configuredLocale && configuredLocale !== "undefined") {
    return normalizeLocale(configuredLocale);
  }
  // Otherwise, use the locale from the cookie
  return normalizeLocale((await cookies()).get(COOKIE_NAME)?.value);
}

export async function setUserLocale(locale: string) {
  if (!SUPPORTED_LOCALES.has(locale)) {
    return;
  }
  return (await cookies()).set(COOKIE_NAME, locale, {
    path: "/",
    sameSite: "lax",
  });
}
