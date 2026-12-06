import { ApiError, apiFetch } from "@/queries/utils";

export interface Formation {
  state: "forming" | "joining" | "member" | "removed";
  expected?: number;
  found?: number;
  detail?: string;
}

export interface Status {
  version: string;
  revision: string;
  initialized: boolean;
  clustered: boolean;
  node_id: string;
  display_name: string;
  diameter_label: string;
  diameter_host: string;
  label_generated: boolean;
  formation?: Formation;
  encryption_key?: "file" | "pkcs11";
}

export const getStatus = (): Promise<Status> =>
  apiFetch<Status>("/api/v1/status");

export interface ReadinessCheck {
  name: string;
  ok: boolean;
  detail: string;
}

export interface Readiness {
  ready: boolean;
  checks: ReadinessCheck[];
}

export const getReadiness = async (): Promise<Readiness> => {
  let response: Response;
  try {
    response = await fetch("/api/v1/readyz");
  } catch {
    throw new ApiError("network", "Cannot reach the server.");
  }
  const data = (await response.json().catch(() => undefined)) as
    { result?: Readiness } | undefined;
  if (!data?.result) {
    throw new ApiError("http", "Failed to read readiness.", response.status);
  }
  return data.result;
};
