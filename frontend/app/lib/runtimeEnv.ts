type RuntimeEnv = Record<string, string | undefined>;

declare global {
  interface Window {
    __GANYMEDE_ENV__?: RuntimeEnv;
  }
}

const SERVER_ENV_MAP: Record<string, string | undefined> = {
  NEXT_PUBLIC_API_URL: process.env.API_URL,
  NEXT_PUBLIC_CDN_URL: process.env.CDN_URL,
  NEXT_PUBLIC_SHOW_SSO_LOGIN_BUTTON: process.env.SHOW_SSO_LOGIN_BUTTON,
  NEXT_PUBLIC_FORCE_SSO_AUTH: process.env.FORCE_SSO_AUTH,
  NEXT_PUBLIC_REQUIRE_LOGIN: process.env.REQUIRE_LOGIN,
  NEXT_PUBLIC_SHOW_LOCALE_BUTTON: process.env.SHOW_LOCALE_BUTTON,
  NEXT_PUBLIC_DEFAULT_LOCALE: process.env.DEFAULT_LOCALE,
  NEXT_PUBLIC_FORCE_LOGIN: process.env.FORCE_LOGIN,
};

export function env(name: string): string | undefined {
  if (typeof window !== "undefined") {
    const value = window.__GANYMEDE_ENV__?.[name];
    if (value !== undefined) {
      return value;
    }
  }
  if (name in SERVER_ENV_MAP) {
    return SERVER_ENV_MAP[name];
  }
  if (typeof process !== "undefined" && process.env) {
    return process.env[name];
  }
  return undefined;
}

export function buildRuntimeEnv(): Record<string, string | undefined> {
  return {
    NEXT_PUBLIC_API_URL: process.env.API_URL ?? process.env.NEXT_PUBLIC_API_URL,
    NEXT_PUBLIC_CDN_URL: process.env.CDN_URL ?? process.env.NEXT_PUBLIC_CDN_URL,
    NEXT_PUBLIC_SHOW_SSO_LOGIN_BUTTON:
      process.env.SHOW_SSO_LOGIN_BUTTON ?? process.env.NEXT_PUBLIC_SHOW_SSO_LOGIN_BUTTON,
    NEXT_PUBLIC_FORCE_SSO_AUTH:
      process.env.FORCE_SSO_AUTH ?? process.env.NEXT_PUBLIC_FORCE_SSO_AUTH,
    NEXT_PUBLIC_REQUIRE_LOGIN:
      process.env.REQUIRE_LOGIN ?? process.env.NEXT_PUBLIC_REQUIRE_LOGIN,
    NEXT_PUBLIC_SHOW_LOCALE_BUTTON:
      process.env.SHOW_LOCALE_BUTTON ?? process.env.NEXT_PUBLIC_SHOW_LOCALE_BUTTON,
    NEXT_PUBLIC_DEFAULT_LOCALE:
      process.env.DEFAULT_LOCALE ?? process.env.NEXT_PUBLIC_DEFAULT_LOCALE,
    NEXT_PUBLIC_FORCE_LOGIN:
      process.env.FORCE_LOGIN ?? process.env.NEXT_PUBLIC_FORCE_LOGIN,
  };
}

export function serializeRuntimeEnv(): string {
  return JSON.stringify(buildRuntimeEnv())
    .replace(/</g, "\\u003c")
    .replace(/>/g, "\\u003e")
    .replace(/&/g, "\\u0026")
    .replace(/\u2028/g, "\\u2028")
    .replace(/\u2029/g, "\\u2029");
}
