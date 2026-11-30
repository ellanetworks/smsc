export type ApiErrorKind = "network" | "auth" | "forbidden" | "http";

let accessToken: string | null = null;

export function setAccessToken(token: string | null) {
  accessToken = token;
}

let renewAccessToken: (() => Promise<boolean>) | null = null;

export function setAccessTokenRenewer(renew: (() => Promise<boolean>) | null) {
  renewAccessToken = renew;
}

export class ApiError extends Error {
  readonly kind: ApiErrorKind;
  readonly status?: number;
  readonly detail?: string;

  constructor(
    kind: ApiErrorKind,
    message: string,
    status?: number,
    detail?: string,
  ) {
    super(message);
    this.name = "ApiError";
    this.kind = kind;
    this.status = status;
    this.detail = detail;
  }
}

export interface Page<T> {
  items: T[];
  page: number;
  per_page: number;
  total_count: number;
}

export interface PageParams {
  page?: number;
  perPage?: number;
}

interface ApiFetchOptions {
  method?: string;
  body?: unknown;
  anonymous?: boolean;
}

export async function apiFetch<T>(
  url: string,
  options: ApiFetchOptions = {},
  retried = false,
): Promise<T> {
  const { method = "GET", body, anonymous = false } = options;

  const headers: Record<string, string> = {};
  const token = anonymous ? null : accessToken;
  if (token) headers.Authorization = `Bearer ${token}`;

  const init: RequestInit = { method };
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(body);
  }
  if (Object.keys(headers).length > 0) init.headers = headers;

  let response: Response;
  try {
    response = await fetch(url, init);
  } catch {
    throw new ApiError("network", "Cannot reach the server.");
  }

  if (response.status === 204) return undefined as T;

  let data: { result?: T; error?: string } | undefined;
  try {
    data = await response.json();
  } catch {
    data = undefined;
  }

  if (!response.ok) {
    const message =
      data?.error || response.statusText || `HTTP ${response.status}`;
    const detail =
      `HTTP ${response.status} ${response.statusText}`.trimEnd() +
      ` · ${method} ${url}`;
    if (response.status === 401 && token) {
      if (!retried && (await renewAccessToken?.())) {
        return apiFetch<T>(url, options, true);
      }
      throw new ApiError("auth", message, response.status, detail);
    }
    if (response.status === 403) {
      throw new ApiError("forbidden", message, response.status, detail);
    }
    throw new ApiError("http", message, response.status, detail);
  }

  if (data === undefined) {
    throw new ApiError(
      "http",
      "The server returned an invalid response.",
      response.status,
    );
  }

  return data.result as T;
}

export function withQuery(
  path: string,
  params: Record<string, string | number | undefined>,
): string {
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== "") {
      query.set(key, String(value));
    }
  }

  const qs = query.toString();
  return qs ? `${path}?${qs}` : path;
}

export async function apiDownload(url: string, retried = false): Promise<Blob> {
  const token = accessToken;
  const init: RequestInit = token
    ? { headers: { Authorization: `Bearer ${token}` } }
    : {};

  let response: Response;
  try {
    response = await fetch(url, init);
  } catch {
    throw new ApiError("network", "Cannot reach the server.");
  }

  if (response.ok) return response.blob();

  if (response.status === 401 && token && !retried) {
    if (await renewAccessToken?.()) return apiDownload(url, true);
  }

  let message = response.statusText || `HTTP ${response.status}`;
  try {
    const data = (await response.json()) as { error?: string };
    if (data.error) message = data.error;
  } catch {
    message = response.statusText || `HTTP ${response.status}`;
  }

  const kind: ApiErrorKind =
    response.status === 401
      ? "auth"
      : response.status === 403
        ? "forbidden"
        : "http";
  throw new ApiError(kind, message, response.status);
}
