import { useAuth } from "@/stores/auth";
import type { User } from "@/lib/types";

const BASE = import.meta.env.VITE_API_URL ?? (import.meta.env.DEV ? "http://localhost:8080" : "");

/** Absolute URL for an API path, as an external caller (e.g. a webhook sender) would use it. */
export function apiUrl(path: string): string {
  const base = BASE || (typeof window !== "undefined" ? window.location.origin : "");
  return `${base}${path}`;
}

export class ApiError extends Error {
  status: number;
  code: string;
  details: Record<string, unknown>;
  constructor(status: number, code: string, message: string, details: Record<string, unknown> = {}) {
    super(message);
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

let refreshing: Promise<boolean> | null = null;

export async function tryRefresh(): Promise<boolean> {
  refreshing ??= fetch(`${BASE}/api/auth/refresh`, {
    method: "POST",
    credentials: "include",
  })
    .then(async (res) => {
      if (!res.ok) return false;
      const data = (await res.json()) as { accessToken: string; user?: User };
      const user = data.user ?? useAuth.getState().user;
      if (user) {
        useAuth.getState().setAuth(user, data.accessToken);
        return true;
      }
      return false;
    })
    .catch(() => false)
    .finally(() => {
      refreshing = null;
    });
  return refreshing;
}

export async function apiFetch<T>(path: string, opts: RequestInit & { json?: unknown } = {}): Promise<T> {
  const doFetch = () => {
    const headers = new Headers(opts.headers);
    if (opts.json !== undefined) headers.set("Content-Type", "application/json");
    const token = useAuth.getState().accessToken;
    if (token) headers.set("Authorization", `Bearer ${token}`);
    return fetch(`${BASE}${path}`, {
      ...opts,
      headers,
      body: opts.json !== undefined ? JSON.stringify(opts.json) : opts.body,
      credentials: "include",
    });
  };

  let res = await doFetch();
  if (res.status === 401 && (await tryRefresh())) {
    res = await doFetch();
  }
  if (!res.ok) {
    let code = "error", message = `request failed (${res.status})`;
    let details: Record<string, unknown> = {};
    try {
      const body = (await res.json()) as { error?: { code: string; message: string } & Record<string, unknown> };
      if (body.error) {
        const { code: c, message: m, ...extra } = body.error;
        code = c; message = m; details = extra;
      }
    } catch { /* non-JSON error body */ }
    if (res.status === 401) useAuth.getState().clear();
    throw new ApiError(res.status, code, message, details);
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

export async function apiFetchBlob(path: string, opts: RequestInit = {}): Promise<Blob> {
  const doFetch = () => {
    const headers = new Headers(opts.headers);
    const token = useAuth.getState().accessToken;
    if (token) headers.set("Authorization", `Bearer ${token}`);
    return fetch(`${BASE}${path}`, { ...opts, headers, credentials: "include" });
  };
  let res = await doFetch();
  if (res.status === 401 && (await tryRefresh())) {
    res = await doFetch();
  }
  if (!res.ok) {
    let code = "error", message = `request failed (${res.status})`;
    let details: Record<string, unknown> = {};
    try {
      const body = (await res.json()) as { error?: { code: string; message: string } & Record<string, unknown> };
      if (body.error) {
        const { code: c, message: m, ...extra } = body.error;
        code = c; message = m; details = extra;
      }
    } catch { /* non-JSON error body */ }
    if (res.status === 401) useAuth.getState().clear();
    throw new ApiError(res.status, code, message, details);
  }
  return res.blob();
}

export { BASE };
