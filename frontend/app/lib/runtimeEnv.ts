type RuntimeEnv = Record<string, string | undefined>;

declare global {
  interface Window {
    __GANYMEDE_ENV__?: RuntimeEnv;
  }
}

function serverEnv(unprefixed: string, publicName: string): string | undefined {
  if (typeof process === "undefined" || !process.env) {
    return undefined;
  }
  return process.env[unprefixed] ?? process.env[publicName];
}

const SERVER_ENV_MAP: Record<string, string | undefined> = {
  NEXT_PUBLIC_API_URL: serverEnv("API_URL", "NEXT_PUBLIC_API_URL"),
  NEXT_PUBLIC_CDN_URL: serverEnv("CDN_URL", "NEXT_PUBLIC_CDN_URL"),
  NEXT_PUBLIC_SHOW_SSO_LOGIN_BUTTON: serverEnv(
    "SHOW_SSO_LOGIN_BUTTON",
    "NEXT_PUBLIC_SHOW_SSO_LOGIN_BUTTON"
  ),
  NEXT_PUBLIC_FORCE_SSO_AUTH: serverEnv(
    "FORCE_SSO_AUTH",
    "NEXT_PUBLIC_FORCE_SSO_AUTH"
  ),
  NEXT_PUBLIC_REQUIRE_LOGIN: serverEnv(
    "REQUIRE_LOGIN",
    "NEXT_PUBLIC_REQUIRE_LOGIN"
  ),
  NEXT_PUBLIC_SHOW_LOCALE_BUTTON: serverEnv(
    "SHOW_LOCALE_BUTTON",
    "NEXT_PUBLIC_SHOW_LOCALE_BUTTON"
  ),
  NEXT_PUBLIC_DEFAULT_LOCALE: serverEnv(
    "DEFAULT_LOCALE",
    "NEXT_PUBLIC_DEFAULT_LOCALE"
  ),
  NEXT_PUBLIC_FORCE_LOGIN: serverEnv(
    "FORCE_LOGIN",
    "NEXT_PUBLIC_FORCE_LOGIN"
  ),
};

const TRUE_ENV_VALUES = new Set(["1", "t", "T", "TRUE", "true", "True"]);

export function envBool(name: string): boolean {
  const value = env(name);
  return value !== undefined && TRUE_ENV_VALUES.has(value);
}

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
  return { ...SERVER_ENV_MAP };
}

export function serializeRuntimeEnv(): string {
  return JSON.stringify(buildRuntimeEnv())
    .replace(/</g, "\\u003c")
    .replace(/>/g, "\\u003e")
    .replace(/&/g, "\\u0026")
    .replace(/\u2028/g, "\\u2028")
    .replace(/\u2029/g, "\\u2029");
}
