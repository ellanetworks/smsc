import { apiDownload, apiFetch, withQuery } from "@/queries/utils";

export type EmergencyOutcome = "pending" | "delivered" | "bounced" | "failed";

export type EmergencyReason = "no_esme" | "suspended" | "refused" | "timeout";

export interface EmergencyBounceBack {
  enabled: boolean;
  text: string;
  sender: string;
}

export interface EmergencyServiceParams {
  name: string;
  aml: boolean;
  numbers: string[];
  esmes: string[];
  deadline_seconds: number;
  bounce_back: EmergencyBounceBack;
}

export interface EmergencyESME {
  system_id: string;
  bound: boolean;
}

export interface EmergencySuspension {
  at: string;
  by: string;
  reason: string;
}

export interface EmergencyService {
  name: string;
  aml: boolean;
  numbers: string[];
  esmes: EmergencyESME[];
  deadline_seconds: number;
  bounce_back: EmergencyBounceBack;
  suspension: EmergencySuspension | null;
  available: boolean;
  created_at: string;
}

export interface EmergencyText {
  id: number;
  message_id: number;
  service: string;
  aml: boolean;
  imsi: string;
  from: string;
  number: string;
  received_at: string;
  esme: string;
  failovers: number;
  acknowledged_at?: string;
  closed_at?: string;
  outcome: EmergencyOutcome;
  reason?: EmergencyReason;
  bounce_back_message_id?: number;
}

export interface EmergencyTextsPage {
  items: EmergencyText[];
  next_before?: number;
}

export interface EmergencyTextFilter {
  service?: string;
  outcome?: string;
  from?: string;
  start?: string;
  end?: string;
}

export const EMERGENCY_OUTCOMES: EmergencyOutcome[] = [
  "pending",
  "delivered",
  "bounced",
  "failed",
];

export const reasonLabels: Record<EmergencyReason, string> = {
  no_esme: "No ESME",
  suspended: "Suspended",
  refused: "Refused",
  timeout: "Timeout",
};

export const MIN_DEADLINE_SECONDS = 5;
export const MAX_DEADLINE_SECONDS = 300;
export const DEFAULT_DEADLINE_SECONDS = 30;
export const MAX_NUMBERS = 8;
export const MAX_ESMES = 8;

const servicesPath = "/api/v1/emergency/services";

const servicePath = (name: string) =>
  `${servicesPath}/${encodeURIComponent(name)}`;

export const listEmergencyServices = (): Promise<EmergencyService[]> =>
  apiFetch<{ items: EmergencyService[] }>(servicesPath).then((r) => r.items);

export const createEmergencyService = (
  params: EmergencyServiceParams,
): Promise<EmergencyService> =>
  apiFetch<EmergencyService>(servicesPath, { method: "POST", body: params });

export const updateEmergencyService = (
  name: string,
  params: EmergencyServiceParams,
): Promise<EmergencyService> =>
  apiFetch<EmergencyService>(servicePath(name), {
    method: "PUT",
    body: params,
  });

export const deleteEmergencyService = (name: string): Promise<void> =>
  apiFetch<void>(servicePath(name), { method: "DELETE" });

export const suspendEmergencyService = (
  name: string,
  reason: string,
): Promise<void> =>
  apiFetch<void>(`${servicePath(name)}/suspend`, {
    method: "POST",
    body: { reason },
  });

export const resumeEmergencyService = (name: string): Promise<void> =>
  apiFetch<void>(`${servicePath(name)}/resume`, { method: "POST" });

export const listEmergencyTexts = (
  filter: EmergencyTextFilter,
  before?: number,
): Promise<EmergencyTextsPage> =>
  apiFetch<EmergencyTextsPage>(
    withQuery("/api/v1/emergency/texts", { ...filter, before }),
  );

export const emergencyExportPath = (filter: EmergencyTextFilter): string =>
  withQuery("/api/v1/emergency/texts/export", { ...filter });

export const exportEmergencyTexts = (
  filter: EmergencyTextFilter,
): Promise<Blob> => apiDownload(emergencyExportPath(filter));
